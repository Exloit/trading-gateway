package testnet

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

// Keep execution snapshots short-lived even while the private stream appears healthy.
const maxExecutionPositionAge = 30 * time.Second

type PositionAccount struct {
	AccountID   string                    `json:"account_id"`
	Exchange    string                    `json:"exchange"`
	Environment string                    `json:"environment"`
	ReadOnly    bool                      `json:"read_only,omitempty"`
	Status      string                    `json:"status"`
	UpdatedAt   int64                     `json:"updated_at_ms"`
	Positions   []exchange.PositionDetail `json:"positions"`
}

type positionCache struct {
	mu        sync.Mutex
	rows      []exchange.PositionDetail
	updated   time.Time
	key       []byte
	epoch     uint64
	confirmed uint64
	connected bool
	status    string
	wake      chan struct{}
	sequences map[string]int64
}

type positionSource interface {
	ListPositions() ([]exchange.PositionDetail, error)
	WatchPositionChanges(context.Context, func(bool), func(exchange.PositionChange)) error
}

func (w *Worker) EnablePositionSync() bool {
	// OKX execution uses a fresh REST position read for each order. Do not
	// advertise console snapshots until the account has a position sync source.
	if w.market != "usdt_perpetual" || w.exchange == "okx" {
		return false
	}
	w.positions = &positionCache{status: "syncing", wake: make(chan struct{}, 1)}
	return true
}

func (p *positionCache) invalidate() {
	p.mu.Lock()
	p.epoch++
	p.mu.Unlock()
}

func (p *positionCache) orderStarting() {
	p.mu.Lock()
	p.epoch++
	clear(p.sequences)
	p.mu.Unlock()
}

func (p *positionCache) changed(change exchange.PositionChange) {
	p.mu.Lock()
	p.epoch++
	if !change.Verified || change.SymbolID == "" || change.Sequence < 0 {
		clear(p.sequences)
	} else {
		if p.sequences == nil {
			p.sequences = make(map[string]int64)
		}
		previous, exists := p.sequences[change.SymbolID]
		if !exists || change.Sequence > previous {
			p.sequences[change.SymbolID] = change.Sequence
		}
	}
	p.mu.Unlock()
	p.refreshSoon()
}

func (p *positionCache) refreshSoon() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *positionCache) streamState(connected bool) {
	p.mu.Lock()
	already := p.connected == connected
	if !already {
		p.connected = connected
		p.epoch++
		clear(p.sequences)
	}
	p.mu.Unlock()
	if !already {
		p.refreshSoon()
	}
}

func (p *positionCache) reset(key []byte, status string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.epoch++
	p.key, p.status = key, status
	clear(p.sequences)
	p.connected, p.rows, p.updated = false, nil, time.Time{}
}

func (p *positionCache) refresh(source positionSource) {
	p.mu.Lock()
	epoch := p.epoch
	started := time.Now()
	p.mu.Unlock()
	rows, err := source.ListPositions()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.status = "stale"
		p.epoch++
		return
	}
	p.rows, p.updated, p.status = rows, started, "ready"
	p.confirmed = epoch
}

func (w *Worker) PositionSnapshot(ctx context.Context) (PositionAccount, bool) {
	p := w.positions
	if p == nil {
		return PositionAccount{}, false
	}
	key, err := w.activeCredentials(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	environment := w.environment
	if w.network == "demo" {
		environment = "demo"
	}
	result := PositionAccount{AccountID: w.accountID, Exchange: w.exchange, Environment: environment,
		Status: p.status, Positions: []exchange.PositionDetail{}}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		result.Status = "disabled"
	case err != nil:
		result.Status = "stale"
	case !bytes.Equal(key, p.key):
		result.Status = "syncing"
	default:
		result.Positions = append(result.Positions, p.rows...)
		if !p.updated.IsZero() {
			result.UpdatedAt = p.updated.UnixMilli()
		}
	}
	return result, true
}

// RunPositionSync owns a separate exchange client so refreshes never take the order client's lock.
func (w *Worker) RunPositionSync(ctx context.Context) {
	p := w.positions
	refresh := time.NewTicker(time.Hour)
	defer refresh.Stop()
	check := time.NewTicker(5 * time.Second)
	defer check.Stop()
	changes := time.NewTicker(time.Second)
	defer changes.Stop()
	var key []byte
	var source positionSource
	var cancel context.CancelFunc
	var streamDone chan struct{}
	stopStream := func() {
		if cancel != nil {
			cancel()
			<-streamDone
			cancel = nil
		}
	}
	defer stopStream()
	syncAccount := func(full bool) {
		current, err := w.activeCredentials(ctx)
		if err != nil {
			stopStream()
			key, source = nil, nil
			status := "stale"
			if errors.Is(err, sql.ErrNoRows) {
				status = "disabled"
			}
			p.reset(nil, status)
			return
		}
		if source == nil || !bytes.Equal(current, key) {
			stopStream()
			p.reset(current, "syncing")
			key, source = current, nil
			venue, err := w.connect(current)
			if err != nil {
				p.reset(current, "stale")
				return
			}
			source, _ = venue.(positionSource)
			if source == nil {
				p.reset(current, "stale")
				return
			}
			var streamCtx context.Context
			streamCtx, cancel = context.WithCancel(ctx)
			streamDone = make(chan struct{})
			go watchPositions(streamCtx, source, p, streamDone)
			full = true
		}
		if full {
			p.refresh(source)
		}
	}
	syncAccount(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			syncAccount(false)
		case <-refresh.C:
			syncAccount(true)
		case <-changes.C:
			select {
			case <-p.wake:
				syncAccount(true)
			default:
			}
		}
	}
}

func watchPositions(ctx context.Context, source positionSource, p *positionCache, done chan<- struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		_ = source.WatchPositionChanges(ctx, p.streamState, p.changed)
		p.streamState(false)
		select {
		case <-ctx.Done():
		case <-time.After(15 * time.Second):
		}
	}
}

func (p *positionCache) position(symbol, action string, key []byte) (exchange.Position, uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.usable(key) {
		return exchange.Position{}, 0, false
	}
	for _, row := range p.rows {
		minimum, verified := p.sequences[row.SymbolID]
		if !verified || row.Sequence < minimum || row.Symbol != symbol || row.Mode != "one_way" ||
			(action == "close_long" && row.Side != "long") || (action == "close_short" && row.Side != "short") {
			continue
		}
		quantity, qErr := decimal.NewFromString(row.Quantity)
		leverage, lErr := decimal.NewFromString(row.Leverage)
		if qErr != nil || lErr != nil || !quantity.IsPositive() || !leverage.IsPositive() ||
			(row.MarginMode != "cross" && row.MarginMode != "isolated") {
			break
		}
		if row.Side == "short" {
			quantity = quantity.Neg()
		}
		return exchange.Position{BaseQuantity: quantity, Leverage: leverage, MarginMode: row.MarginMode}, p.epoch, true
	}
	return exchange.Position{}, 0, false
}

func (p *positionCache) usable(key []byte) bool {
	return p.connected && p.status == "ready" && p.confirmed == p.epoch &&
		time.Since(p.updated) <= maxExecutionPositionAge && bytes.Equal(key, p.key)
}

func (p *positionCache) valid(epoch uint64, key []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return epoch == p.epoch && p.usable(key)
}

type cachedPositionVenue struct {
	Venue
	position exchange.Position
}

func (v cachedPositionVenue) OneWay(string) (bool, error) { return true, nil }
func (v cachedPositionVenue) GetPosition(string) (exchange.Position, error) {
	return v.position, nil
}

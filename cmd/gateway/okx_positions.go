package main

import (
	"context"
	"os"
	"sync"
	"time"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/exchange/okxpositions"
	"trading-gateway/internal/testnet"
)

const okxPositionsInterval = 30 * time.Second

// The display source is separate from exchangeWorkers and liveAccounts. It
// has no account record, order methods, or task queue access.
type okxPositionSnapshot struct {
	mu       sync.RWMutex
	state    testnet.PositionAccount
	list     func(context.Context) ([]exchange.PositionDetail, error)
	listSpot func(context.Context) ([]exchange.SpotAsset, error)
}

func configuredOKXPositions() (*okxPositionSnapshot, error) {
	path := os.Getenv("TG_OKX_POSITIONS_CREDENTIALS_FILE")
	if path == "" {
		return nil, nil
	}
	client, err := okxpositions.NewFromFile(path)
	if err != nil {
		return nil, err
	}
	snapshot := newOKXPositionSnapshot(client.ListPositions)
	snapshot.listSpot = client.ListSpotAssets
	return snapshot, nil
}

func newOKXPositionSnapshot(list func(context.Context) ([]exchange.PositionDetail, error)) *okxPositionSnapshot {
	return &okxPositionSnapshot{
		state: testnet.PositionAccount{AccountID: "okx-positions", Exchange: "okx", Environment: "live", ReadOnly: true, Status: "syncing"},
		list:  list,
	}
}

func (s *okxPositionSnapshot) PositionSnapshot(context.Context) (testnet.PositionAccount, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state := s.state
	state.Positions = append([]exchange.PositionDetail{}, state.Positions...)
	return state, true
}

func (s *okxPositionSnapshot) refresh(parent context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	rows, err := s.list(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		// Preserve the last successful snapshot, but never label it current.
		s.state.Status = "stale"
		return
	}
	s.state.UpdatedAt, s.state.Status = now.UnixMilli(), "ready"
	s.state.Positions = rows
}

func (s *okxPositionSnapshot) run(ctx context.Context) {
	s.refresh(ctx, time.Now())
	timer := time.NewTicker(okxPositionsInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.refresh(ctx, time.Now())
		}
	}
}

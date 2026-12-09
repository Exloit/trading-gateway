package webhook

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type Binding struct {
	ID               string            `yaml:"id"`
	Account          string            `yaml:"account"`
	Market           string            `yaml:"market"`
	AutoBybitSymbol  bool              `yaml:"auto_bybit_symbol,omitempty" json:"auto_bybit_symbol,omitempty"`
	Symbols          map[string]string `yaml:"symbols,omitempty" json:"symbols,omitempty"`
	QuantityMode     string            `yaml:"quantity_mode,omitempty" json:"quantity_mode,omitempty"`
	QuantityValue    string            `yaml:"quantity_value,omitempty" json:"quantity_value,omitempty"`
	MaxOrderNotional string            `yaml:"max_order_notional,omitempty" json:"max_order_notional,omitempty"`
	MarginBudgetOnly bool              `yaml:"margin_budget_only,omitempty" json:"margin_budget_only,omitempty"`
	MaxPosition      string            `yaml:"max_position,omitempty" json:"max_position,omitempty"`
	MarginMode       string            `yaml:"margin_mode,omitempty" json:"margin_mode,omitempty"`
	Leverage         int64             `yaml:"leverage,omitempty" json:"leverage,omitempty"`
}

type Strategy struct {
	Secret   string
	Bindings []Binding
}

type signal struct {
	ID              string    `json:"signal_id"`
	Symbol          string    `json:"symbol"`
	Action          string    `json:"action"`
	OrderType       string    `json:"order_type,omitempty"`
	Quantity        string    `json:"quantity,omitempty"`
	QuantityPercent string    `json:"quantity_percent,omitempty"`
	Price           string    `json:"price,omitempty"`
	OrderID         string    `json:"order_id,omitempty"`
	Reason          string    `json:"reason,omitempty"`
	SourceTicker    string    `json:"source_ticker,omitempty"`
	SourceName      string    `json:"source_name,omitempty"`
	TriggerPrice    string    `json:"trigger_price,omitempty"`
	Timestamp       time.Time `json:"timestamp"`
}

type rate struct {
	until time.Time
	count int
}

type receiver struct {
	db          *sql.DB
	lookup      func(context.Context, string) ([32]byte, []Binding, bool, error)
	window      time.Duration
	now         func() time.Time
	mu          sync.Mutex
	rates       map[string]rate
	queueFeishu bool
}

const maxBody = 8 << 10

var identifier = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var symbolPattern = regexp.MustCompile(`^[A-Z0-9]{1,32}/[A-Z0-9]{1,32}(:[A-Z0-9]{1,32})?$`)
var sourceTickerPattern = regexp.MustCompile(`^[A-Za-z0-9_.!:/-]{1,80}$`)
var decimalPattern = regexp.MustCompile(`^[0-9]{1,30}(\.[0-9]{1,18})?$`)

func New(db *sql.DB, strategies map[string]Strategy, window time.Duration, now func() time.Time) http.Handler {
	lookup := func(_ context.Context, id string) ([32]byte, []Binding, bool, error) {
		strategy, ok := strategies[id]
		return sha256.Sum256([]byte(strategy.Secret)), strategy.Bindings, ok && strategy.Secret != "", nil
	}
	return &receiver{db: db, lookup: lookup, window: window, now: now, rates: make(map[string]rate)}
}

func NewPersistent(db *sql.DB, window time.Duration, now func() time.Time, queueFeishu bool) http.Handler {
	lookup := func(ctx context.Context, id string) ([32]byte, []Binding, bool, error) {
		var digest [32]byte
		var stored []byte
		var routes string
		err := db.QueryRowContext(ctx, "SELECT secret_digest,bindings FROM strategies WHERE id=? AND enabled=1", id).Scan(&stored, &routes)
		if errors.Is(err, sql.ErrNoRows) {
			return digest, nil, false, nil
		}
		if err != nil {
			return digest, nil, false, err
		}
		copy(digest[:], stored)
		var bindings []Binding
		err = json.Unmarshal([]byte(routes), &bindings)
		return digest, bindings, len(stored) == len(digest), err
	}
	return &receiver{db: db, lookup: lookup, window: window, now: now, rates: make(map[string]rate), queueFeishu: queueFeishu}
}

func (h *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	diagnostic := startDiagnostic(w, r, "trade")
	var body struct {
		Secret string `json:"secret"`
		signal
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		diagnostic.rejectJSON(w, err, decoder.InputOffset())
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		diagnostic.rejectJSON(w, err, decoder.InputOffset())
		return
	}

	id := r.PathValue("strategy_id")
	expected, bindings, exists, err := h.lookup(r.Context(), id)
	if err != nil {
		diagnostic.reject(w, http.StatusServiceUnavailable, "storage_unavailable", "strategy_lookup_failed", "", 0)
		return
	}
	supplied := sha256.Sum256([]byte(body.Secret))
	match := subtle.ConstantTimeCompare(supplied[:], expected[:])
	if match != 1 || !exists {
		diagnostic.reject(w, http.StatusUnauthorized, "unauthorized", "authentication_failed", "", 0)
		return
	}
	diagnostic.route = id
	now := h.now().UTC()
	if !h.allow(id, now) {
		w.Header().Set("Retry-After", "60")
		diagnostic.reject(w, http.StatusTooManyRequests, "rate_limited", "route_rate_limit", "", 0)
		return
	}
	if !body.signal.valid(bindings) {
		diagnostic.reject(w, http.StatusUnprocessableEntity, "invalid_signal", "signal_validation_failed", "", 0)
		return
	}
	body.Timestamp = body.Timestamp.UTC()
	duplicate, err := h.persist(r.Context(), id, body.signal, bindings, now)
	if err != nil {
		diagnostic.reject(w, http.StatusServiceUnavailable, "storage_unavailable", "alert_store_failed", "", 0)
		return
	}
	if duplicate {
		respond(w, http.StatusOK, "duplicate")
		return
	}
	respond(w, http.StatusAccepted, "accepted")
}

func respond(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code})
}

func (h *receiver) allow(id string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	current := h.rates[id]
	if !now.Before(current.until) {
		current = rate{until: now.Add(time.Minute)}
	}
	if current.count >= 120 {
		return false
	}
	current.count++
	h.rates[id] = current
	return true
}

func (s signal) valid(bindings []Binding) bool {
	if !identifier.MatchString(s.ID) || !validSymbol(s.Symbol, bindings) || s.Timestamp.IsZero() {
		return false
	}
	switch s.Reason {
	case "", "entry_breakout", "entry_breakdown", "protective_stop", "ma_exit":
	default:
		return false
	}
	if (s.SourceTicker != "" && !sourceTickerPattern.MatchString(s.SourceTicker)) ||
		(s.SourceName != "" && (s.SourceTicker == "" || len(s.SourceName) > 240 || strings.ContainsFunc(s.SourceName, unicode.IsControl))) {
		return false
	}
	if s.TriggerPrice != "" && !positive(s.TriggerPrice) {
		return false
	}
	if s.QuantityPercent != "" {
		value, err := decimal.NewFromString(s.QuantityPercent)
		if s.Quantity != "" || !positive(s.QuantityPercent) || err != nil || value.GreaterThan(decimal.NewFromInt(100)) {
			return false
		}
	}
	switch s.Action {
	case "cancel":
		return identifier.MatchString(s.OrderID) && s.OrderType == "" && s.Quantity == "" && s.QuantityPercent == "" && s.Price == ""
	case "buy", "sell", "open_long", "open_short", "close_long", "close_short", "reverse_long", "reverse_short":
	default:
		return false
	}
	return s.OrderID == "" && (s.Quantity == "" || positive(s.Quantity)) &&
		((s.OrderType == "market" && s.Price == "") || (s.OrderType == "limit" && positive(s.Price)))
}

func validSymbol(symbol string, bindings []Binding) bool {
	if symbolPattern.MatchString(symbol) {
		return true
	}
	if _, ok := exchange.NormalizeBybitPerpetualSymbol(symbol); !ok {
		return false
	}
	for _, binding := range bindings {
		if binding.AutoBybitSymbol && binding.Market == "usdt_perpetual" {
			return true
		}
	}
	return false
}

func positive(value string) bool {
	if !decimalPattern.MatchString(value) {
		return false
	}
	amount, err := decimal.NewFromString(value)
	return err == nil && amount.IsPositive()
}

type recoveryContextKey struct{}

type recoveryGuard struct {
	bindings   string
	receivedAt int64
	digest     [32]byte
	symbols    []string
}

// RecoveryContext checks the reviewed route and newest signal again inside the queue insertion.
func RecoveryContext(ctx context.Context, bindings string, receivedAt time.Time, digest [32]byte, symbols []string) context.Context {
	return context.WithValue(ctx, recoveryContextKey{}, recoveryGuard{bindings, receivedAt.UnixMilli(), digest, symbols})
}

func (h *receiver) persist(ctx context.Context, strategy string, s signal, bindings []Binding, now time.Time) (bool, error) {
	payload, err := json.Marshal(s)
	if err != nil {
		return false, err
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var id int64
	if guard, ok := ctx.Value(recoveryContextKey{}).(recoveryGuard); ok {
		symbols, marshalErr := json.Marshal(guard.symbols)
		if marshalErr != nil {
			return false, marshalErr
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO webhook_alerts (strategy_id, signal_id, payload, received_at_ms, expires_at_ms)
SELECT ?,?,?,?,? WHERE EXISTS (SELECT 1 FROM strategies s WHERE s.id=? AND s.enabled=1 AND s.bindings=? AND s.secret_digest=?
AND EXISTS (SELECT 1 FROM json_each(s.bindings) b WHERE
 EXISTS(SELECT 1 FROM exchange_accounts a WHERE a.id=json_extract(b.value,'$.Account') AND a.enabled=1)
 OR EXISTS(SELECT 1 FROM simulated_accounts a WHERE a.id=json_extract(b.value,'$.Account'))))
AND NOT EXISTS (SELECT 1 FROM settings WHERE key='paused' AND value='true')
AND NOT EXISTS (SELECT 1 FROM webhook_alerts WHERE strategy_id=? AND received_at_ms>=?
 AND json_extract(payload,'$.symbol') IN (SELECT value FROM json_each(?)))
ON CONFLICT(strategy_id,signal_id) DO NOTHING RETURNING id`,
			strategy, s.ID, string(payload), now.UnixMilli(), now.Add(h.window).UnixMilli(), strategy, guard.bindings, guard.digest[:], strategy, guard.receivedAt, string(symbols)).Scan(&id)
	} else {
		err = tx.QueryRowContext(ctx, `INSERT INTO webhook_alerts (strategy_id, signal_id, payload, received_at_ms, expires_at_ms)
VALUES (?, ?, ?, ?, ?) ON CONFLICT(strategy_id, signal_id) DO NOTHING RETURNING id`,
			strategy, s.ID, string(payload), now.UnixMilli(), now.Add(h.window).UnixMilli()).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for _, binding := range bindings {
		status, reason := "pending", ""
		if (binding.Market == "spot" && s.Action != "buy" && s.Action != "sell" && s.Action != "cancel") ||
			(binding.Market == "usdt_perpetual" && (s.Action == "buy" || s.Action == "sell")) {
			status, reason = "rejected", "incompatible_market_action"
		}
		route, err := json.Marshal(binding)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO execution_tasks (alert_id, binding_id, account_id, market, status, error_code, route)
    VALUES (?, ?, ?, ?, ?, ?, ?)`, id, binding.ID, binding.Account, binding.Market, status, reason, string(route)); err != nil {
			return false, err
		}
	}
	if h.queueFeishu {
		if _, err := tx.ExecContext(ctx, "INSERT INTO feishu_outbox (alert_id) VALUES (?)", id); err != nil {
			return false, err
		}
	}
	return false, tx.Commit()
}

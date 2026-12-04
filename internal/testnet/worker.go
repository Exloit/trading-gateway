package testnet

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/executor"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

type Venue interface {
	executor.Venue
	executor.MarketVenue
	CancelOrder(symbol, exchangeID string) (exchange.Order, error)
}

type Worker struct {
	db        *sql.DB
	accountID string
	exchange  string
	connect   func([]byte) (Venue, error)
	encrypted []byte
	venue     Venue
}

// New creates a worker for one explicitly configured testnet spot account. Tick is called serially.
func New(db *sql.DB, accountID, exchange string, connect func([]byte) (Venue, error)) *Worker {
	return &Worker{db: db, accountID: accountID, exchange: exchange, connect: connect}
}

func (w *Worker) client(ctx context.Context) (Venue, error) {
	var ciphertext []byte
	err := w.db.QueryRowContext(ctx, `SELECT encrypted_credentials FROM exchange_accounts
  WHERE id=? AND exchange=? AND environment='testnet' AND enabled=1`, w.accountID, w.exchange).Scan(&ciphertext)
	if err != nil {
		return nil, err
	}
	if w.venue != nil && bytes.Equal(ciphertext, w.encrypted) {
		return w.venue, nil
	}
	venue, err := w.connect(ciphertext)
	if err != nil {
		return nil, err
	}
	w.venue, w.encrypted = venue, ciphertext
	return venue, nil
}

func (w *Worker) Tick(ctx context.Context) error {
	var active int64
	err := w.db.QueryRowContext(ctx, `SELECT id FROM execution_tasks
   WHERE account_id=? AND market='spot' AND status='reconciling' ORDER BY id LIMIT 1`, w.accountID).Scan(&active)
	if err == nil {
		venue, err := w.client(ctx)
		if err != nil {
			return err
		}
		err = executor.Reconcile(ctx, w.db, venue, active, time.Now())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return w.cancelIfRequested(ctx, venue, active)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	lease, err := storage.ClaimTestnetSpot(ctx, w.db, time.Now(), time.Minute, w.accountID, w.exchange)
	if errors.Is(err, storage.ErrQueueEmpty) {
		return nil
	}
	if err != nil {
		return err
	}

	var payload, binding string
	if err := w.db.QueryRowContext(ctx, `SELECT a.payload,t.route FROM execution_tasks t
  JOIN webhook_alerts a ON a.id=t.alert_id WHERE t.id=?`, lease.ID).Scan(&payload, &binding); err != nil {
		return err
	}
	var input alert
	var route webhook.Binding
	if json.Unmarshal([]byte(payload), &input) != nil || json.Unmarshal([]byte(binding), &route) != nil {
		return storage.Finish(ctx, w.db, lease, time.Now(), "invalid_testnet_task")
	}
	venue, err := w.client(ctx)
	if err != nil {
		return err
	}
	req, err := prepare(venue, input, route)
	if err != nil {
		return storage.Finish(ctx, w.db, lease, time.Now(), "testnet_preparation_failed")
	}
	return executor.Submit(ctx, w.db, venue, lease, req, time.Now())
}

type alert struct {
	Symbol   string `json:"symbol"`
	Action   string `json:"action"`
	Type     string `json:"order_type"`
	Price    string `json:"price"`
	Quantity string `json:"quantity"`
}

func prepare(venue Venue, input alert, route webhook.Binding) (exchange.OrderRequest, error) {
	symbol, ok := route.Symbols[input.Symbol]
	if !ok {
		return exchange.OrderRequest{}, errors.New("no explicit spot symbol mapping")
	}
	limit, err := decimal.NewFromString(route.MaxOrderNotional)
	if err != nil || !limit.IsPositive() {
		return exchange.OrderRequest{}, errors.New("positive spot notional limit required")
	}
	mode := executor.Mode(route.QuantityMode)
	quantity := route.QuantityValue
	if mode == "" || mode == executor.SignalQuantity {
		mode, quantity = executor.SignalQuantity, input.Quantity
	}
	value, err := decimal.NewFromString(quantity)
	if err != nil {
		return exchange.OrderRequest{}, err
	}
	price := decimal.Zero
	if input.Type == "limit" {
		price, err = decimal.NewFromString(input.Price)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
	}
	maxPosition := decimal.Zero
	if route.MaxPosition != "" {
		maxPosition, err = decimal.NewFromString(route.MaxPosition)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
	}
	return executor.Prepare(venue, executor.Preparation{Symbol: symbol, Action: input.Action, Type: input.Type,
		Price: price, Mode: mode, Value: value, MaxNotional: limit, MaxPosition: maxPosition})
}

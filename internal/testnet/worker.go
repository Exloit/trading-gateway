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
	db              *sql.DB
	accountID       string
	exchange        string
	market          string
	network         string
	environment     string
	portfolioMargin bool
	maxLeverage     int64
	connect         func([]byte) (Venue, error)
	encrypted       []byte
	venue           Venue
	positions       *positionCache
}

// New creates a worker for one explicitly configured testnet spot account. Tick is called serially.
func New(db *sql.DB, accountID, exchange string, connect func([]byte) (Venue, error)) *Worker {
	return &Worker{db: db, accountID: accountID, exchange: exchange, market: "spot", network: "testnet", environment: "testnet", connect: connect}
}

func NewBybitPerpetual(db *sql.DB, accountID string, connect func([]byte) (Venue, error)) *Worker {
	return NewTestnetPerpetual(db, accountID, "bybit", connect)
}

func NewTestnetPerpetual(db *sql.DB, accountID, venue string, connect func([]byte) (Venue, error)) *Worker {
	w := New(db, accountID, venue, connect)
	w.market = "usdt_perpetual"
	return w
}

func NewBinanceDemo(db *sql.DB, accountID string, perpetual bool, connect func([]byte) (Venue, error)) *Worker {
	w := New(db, accountID, "binance", connect)
	w.network = "demo"
	if perpetual {
		w.market = "usdt_perpetual"
	}
	return w
}

func NewLive(db *sql.DB, accountID, venue string, perpetual, portfolioMargin bool, connect func([]byte) (Venue, error)) *Worker {
	w := New(db, accountID, venue, connect)
	w.environment = "live"
	w.portfolioMargin = portfolioMargin
	if perpetual {
		w.market = "usdt_perpetual"
	}
	return w
}

// EnableLeverageLimit applies the optional 5x gateway cap before a worker starts.
func (w *Worker) EnableLeverageLimit() {
	w.maxLeverage = 5
}

func (w *Worker) activeCredentials(ctx context.Context) ([]byte, error) {
	var ciphertext []byte
	err := w.db.QueryRowContext(ctx, `SELECT encrypted_credentials FROM exchange_accounts
  WHERE id=? AND exchange=? AND environment=? AND enabled=1 AND network=? AND portfolio_margin=?`, w.accountID, w.exchange, w.environment, w.network, w.portfolioMargin).Scan(&ciphertext)
	return ciphertext, err
}

func (w *Worker) client(ctx context.Context) (Venue, error) {
	ciphertext, err := w.activeCredentials(ctx)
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
   WHERE account_id=? AND market=? AND status='reconciling'
   AND EXISTS (SELECT 1 FROM exchange_accounts a WHERE a.id=execution_tasks.account_id
     AND a.exchange=? AND a.environment=? AND a.network=? AND a.portfolio_margin=?)
   ORDER BY id LIMIT 1`, w.accountID, w.market, w.exchange, w.environment, w.network, w.portfolioMargin).Scan(&active)
	if err == nil {
		venue, err := w.client(ctx)
		if err != nil {
			return err
		}
		if w.positions != nil {
			w.positions.invalidate()
			defer w.positions.refreshSoon()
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

	var lease storage.Lease
	if w.environment == "live" {
		lease, err = storage.ClaimLive(ctx, w.db, time.Now(), time.Minute, w.accountID, w.exchange, w.market, w.portfolioMargin)
	} else if w.network == "demo" {
		lease, err = storage.ClaimBinanceDemo(ctx, w.db, time.Now(), time.Minute, w.accountID, w.market)
	} else if w.market == "usdt_perpetual" {
		lease, err = storage.ClaimTestnetPerpetual(ctx, w.db, time.Now(), time.Minute, w.accountID, w.exchange)
	} else {
		lease, err = storage.ClaimTestnetSpot(ctx, w.db, time.Now(), time.Minute, w.accountID, w.exchange)
	}
	if errors.Is(err, storage.ErrQueueEmpty) {
		return nil
	}
	if err != nil {
		return err
	}

	var payload, binding, followup string
	if err := w.db.QueryRowContext(ctx, `SELECT a.payload,t.route,COALESCE(parent.reversal_open_action,'') FROM execution_tasks t
  JOIN webhook_alerts a ON a.id=t.alert_id LEFT JOIN execution_tasks parent ON parent.id=t.reversal_parent_id
 WHERE t.id=?`, lease.ID).Scan(&payload, &binding, &followup); err != nil {
		return err
	}
	var input alert
	var route webhook.Binding
	if json.Unmarshal([]byte(payload), &input) != nil || json.Unmarshal([]byte(binding), &route) != nil {
		return storage.Finish(ctx, w.db, lease, time.Now(), "invalid_testnet_task")
	}
	if route.Market != "" && route.Market != lease.Market {
		return storage.Finish(ctx, w.db, lease, time.Now(), "testnet_market_mismatch")
	}
	route.Market = lease.Market
	venue, err := w.client(ctx)
	if err != nil {
		return err
	}
	var openAction string
	if followup != "" {
		input.Action = followup
	} else if input.Action == "reverse_long" || input.Action == "reverse_short" {
		if lease.Market != "usdt_perpetual" || input.Type != "market" {
			return storage.Finish(ctx, w.db, lease, time.Now(), "unsupported_reversal_order")
		}
		if _, _, err := executor.ResolveQuantity(route.QuantityMode, route.QuantityValue, input.Quantity, input.QuantityPercent, false); err != nil {
			return storage.Finish(ctx, w.db, lease, time.Now(), "reversal_open_quantity_required")
		}
		if input.Action == "reverse_long" {
			openAction, input.Action = "open_long", "close_short"
		} else {
			openAction, input.Action = "open_short", "close_long"
		}
		input.Quantity, input.QuantityPercent = "", ""
		route.QuantityMode, route.QuantityValue = string(executor.SignalQuantity), ""
	}
	req, err := w.prepareWithPositionCache(venue, input, route, followup != "", openAction != "")
	if err != nil {
		return storage.Finish(ctx, w.db, lease, time.Now(), "testnet_preparation_failed")
	}
	if w.positions != nil {
		w.positions.orderStarting()
		defer w.positions.refreshSoon()
		defer w.positions.invalidate()
	}
	if openAction != "" {
		return executor.SubmitReversalClose(ctx, w.db, venue, lease, req, time.Now(), openAction)
	}
	return executor.Submit(ctx, w.db, venue, lease, req, time.Now())
}

type alert struct {
	Symbol          string `json:"symbol"`
	Action          string `json:"action"`
	Type            string `json:"order_type"`
	Price           string `json:"price"`
	Quantity        string `json:"quantity"`
	QuantityPercent string `json:"quantity_percent"`
}

func (w *Worker) routeSymbol(input alert, route webhook.Binding) (string, bool) {
	if route.AutoBybitSymbol {
		if w.environment != "live" || w.exchange != "bybit" || route.Market != "usdt_perpetual" {
			return "", false
		}
		return exchange.NormalizeBybitPerpetualSymbol(input.Symbol)
	}
	symbol, ok := route.Symbols[input.Symbol]
	return symbol, ok
}

func (w *Worker) prepareWithPositionCache(venue Venue, input alert, route webhook.Binding, requireFlat, reversal bool) (exchange.OrderRequest, error) {
	if w.positions != nil && route.Market == "usdt_perpetual" && !requireFlat && !reversal &&
		(input.Action == "close_long" || input.Action == "close_short") && input.Quantity == "" && input.QuantityPercent == "" {
		symbol, known := w.routeSymbol(input, route)
		if known {
			position, epoch, ok := w.positions.position(symbol, input.Action, w.encrypted)
			if ok {
				req, err := w.prepare(cachedPositionVenue{Venue: venue, position: position}, input, route, false)
				if err == nil && w.positions.valid(epoch, w.encrypted) {
					return req, nil
				}
			}
		}
	}
	return w.prepare(venue, input, route, requireFlat)
}

func (w *Worker) prepare(venue Venue, input alert, route webhook.Binding, requireFlat bool) (exchange.OrderRequest, error) {
	symbol, ok := w.routeSymbol(input, route)
	if !ok {
		return exchange.OrderRequest{}, errors.New("unrecognized route symbol")
	}
	marginBudgetOnly := route.MarginBudgetOnly
	binancePM := w.exchange == "binance" && w.portfolioMargin
	if marginBudgetOnly && (w.environment != "live" || route.Market != "usdt_perpetual" || (w.exchange != "bybit" && !binancePM)) {
		return exchange.OrderRequest{}, errors.New("margin budget only requires a Bybit or Binance Portfolio Margin live perpetual route")
	}
	limit := decimal.Zero
	if route.MaxOrderNotional != "" || !marginBudgetOnly {
		var err error
		limit, err = decimal.NewFromString(route.MaxOrderNotional)
		if err != nil || !limit.IsPositive() {
			return exchange.OrderRequest{}, errors.New("positive order notional limit required")
		}
	}
	reduceOnly := input.Action == "close_long" || input.Action == "close_short"
	mode, value, err := executor.ResolveQuantity(route.QuantityMode, route.QuantityValue, input.Quantity, input.QuantityPercent, reduceOnly)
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
		if err != nil || !maxPosition.IsPositive() {
			return exchange.OrderRequest{}, errors.New("invalid position limit")
		}
	}
	perpetual := route.Market == "usdt_perpetual"
	marginMode := route.MarginMode
	if perpetual && marginMode == "" {
		marginMode = "cross"
	}
	if perpetual && w.exchange == "okx" && marginMode != "cross" {
		return exchange.OrderRequest{}, errors.New("OKX Demo perpetual requires cross margin")
	}
	if perpetual && !marginBudgetOnly && !maxPosition.IsPositive() {
		return exchange.OrderRequest{}, errors.New("positive perpetual position limit required")
	}
	return executor.Prepare(venue, executor.Preparation{Symbol: symbol, Action: input.Action, Type: input.Type,
		Price: price, Mode: mode, Value: value, MaxNotional: limit, MaxPosition: maxPosition, MarginBudgetOnly: marginBudgetOnly,
		Perpetual: perpetual, Leverage: route.Leverage, MaxLeverage: w.maxLeverage, MarginMode: marginMode,
		VerifyPerpetualSettings: perpetual, RequireFlat: requireFlat, AllowHedgeMode: w.portfolioMargin})
}

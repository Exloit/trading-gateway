package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/security"
	"trading-gateway/internal/simulation"
	"trading-gateway/internal/testnet"
)

type PositionSnapshotSource interface {
	PositionSnapshot(context.Context) (testnet.PositionAccount, bool)
}

type SpotSnapshots func(context.Context) ([]exchange.SpotAccount, error)

func Register(mux *http.ServeMux, db *sql.DB, token string, vault *security.Vault, liveAccounts map[string]LiveAccount, notificationDigests map[string][32]byte, spotSnapshots SpotSnapshots, positionSources ...PositionSnapshotSource) {
	if token == "" {
		return
	}
	expected := sha256.Sum256([]byte(token))
	protected := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil || !net.ParseIP(host).IsLoopback() {
				output(w, http.StatusForbidden, map[string]string{"code": "local_only"})
				return
			}
			bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			actual := sha256.Sum256([]byte(bearer))
			if !ok || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
				output(w, http.StatusUnauthorized, map[string]string{"code": "unauthorized"})
				return
			}
			handler(w, r)
		})
	}
	protected("POST /api/v1/system/pause", setPaused(db, true))
	protected("POST /api/v1/system/resume", setPaused(db, false))
	protected("GET /api/v1/alerts", list(db, `SELECT id, strategy_id, signal_id, payload,
  received_at_ms, expires_at_ms FROM webhook_alerts WHERE id > ? ORDER BY id LIMIT ?`, scanAlert))
	protected("GET /api/v1/tasks", list(db, `SELECT id, alert_id, binding_id, account_id, market, status,
  error_code FROM execution_tasks WHERE id > ? ORDER BY id LIMIT ?`, scanTask))
	protected("GET /api/v1/strategies", list(db, `SELECT rowid,id,enabled,bindings,created_at,updated_at
  FROM strategies WHERE rowid > ? ORDER BY rowid LIMIT ?`, scanStrategy))
	protected("POST /api/v1/strategies", putStrategy(db, vault, expected, notificationDigests, false))
	protected("PUT /api/v1/strategies/{id}", putStrategy(db, vault, expected, notificationDigests, true))
	protected("GET /api/v1/accounts", list(db, `SELECT rowid, id, name, exchange, environment, network, portfolio_margin, enabled, created_at, updated_at
  FROM exchange_accounts WHERE rowid > ? ORDER BY rowid LIMIT ?`, scanAccount))
	protected("POST /api/v1/accounts", putAccount(db, vault, false, liveAccounts))
	protected("PUT /api/v1/accounts/{id}", putAccount(db, vault, true, liveAccounts))
	protected("PATCH /api/v1/accounts/{id}/status", setAccountStatus(db, liveAccounts))
	protected("GET /api/v1/orders", list(db, `SELECT id, task_id, account_id, client_order_id, symbol, side, order_type, status, quantity,
  filled_quantity, average_price, limit_price, created_at_ms, updated_at_ms FROM orders WHERE id > ? ORDER BY id LIMIT ?`, scanOrder))
	protected("POST /api/v1/orders/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_id"})
			return
		}
		cancelled, err := simulation.CancelLocalOrder(r.Context(), db, id, time.Now())
		if err != nil {
			unavailable(w)
			return
		}
		if !cancelled {
			output(w, http.StatusConflict, map[string]string{"code": "order_not_open"})
			return
		}
		output(w, http.StatusOK, map[string]string{"status": "cancelled"})
	})
	for _, environment := range []string{"testnet", "live"} {
		path := "/api/v1/" + environment + "-orders"
		protected("GET "+path, list(db, `SELECT i.task_id,t.account_id,i.client_order_id,i.exchange_order_id,i.status,
 i.cancel_requested_at_ms,i.cancel_attempted_at_ms FROM execution_intents i JOIN execution_tasks t ON t.id=i.task_id
 JOIN exchange_accounts a ON a.id=t.account_id
 WHERE a.environment='`+environment+`' AND i.task_id > ? ORDER BY i.task_id LIMIT ?`, scanTestnetOrder))
		protected("POST "+path+"/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if err != nil || id <= 0 {
				output(w, http.StatusBadRequest, map[string]string{"code": "invalid_id"})
				return
			}
			var matches bool
			err = db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM execution_tasks t
 JOIN exchange_accounts a ON a.id=t.account_id WHERE t.id=? AND a.environment=?)`, id, environment).Scan(&matches)
			if err != nil {
				unavailable(w)
				return
			}
			if !matches {
				output(w, http.StatusNotFound, map[string]string{"code": "order_not_found"})
				return
			}
			err = testnet.RequestCancellation(r.Context(), db, id, time.Now())
			if errors.Is(err, testnet.ErrOrderNotOpen) {
				output(w, http.StatusConflict, map[string]string{"code": "order_not_open"})
			} else if err != nil {
				unavailable(w)
			} else {
				output(w, http.StatusAccepted, map[string]string{"status": "cancel_requested"})
			}
		})
	}
	protected("GET /console-api/exchange-positions", func(w http.ResponseWriter, r *http.Request) {
		accounts := []testnet.PositionAccount{}
		for _, source := range positionSources {
			if snapshot, ok := source.PositionSnapshot(r.Context()); ok {
				accounts = append(accounts, snapshot)
			}
		}
		var assets []exchange.SpotAccount
		var err error
		if spotSnapshots != nil {
			assets, err = spotSnapshots(r.Context())
		}
		w.Header().Set("Cache-Control", "no-store")
		output(w, http.StatusOK, struct {
			Accounts        []testnet.PositionAccount `json:"accounts"`
			SpotAccounts    []exchange.SpotAccount    `json:"spot_accounts,omitempty"`
			SpotUnavailable bool                      `json:"spot_unavailable,omitempty"`
		}{Accounts: accounts, SpotAccounts: assets, SpotUnavailable: err != nil})
	})
	protected("GET /api/v1/positions", list(db, `SELECT rowid,account_id,symbol,quantity,entry_price,margin,leverage
  FROM simulated_positions WHERE rowid > ? AND quantity <> '0' ORDER BY rowid LIMIT ?`, scanPosition))
	protected("GET /api/v1/balances", list(db, `SELECT rowid, account_id, asset, amount FROM simulated_balances WHERE rowid > ? ORDER BY rowid LIMIT ?`, scanBalance))
	protected("GET /api/v1/alerts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_id"})
			return
		}
		row := db.QueryRowContext(r.Context(), `SELECT id, strategy_id, signal_id, payload,
   received_at_ms, expires_at_ms FROM webhook_alerts WHERE id = ?`, id)
		value, err := scanAlert(row)
		if errors.Is(err, sql.ErrNoRows) {
			output(w, http.StatusNotFound, map[string]string{"code": "alert_not_found"})
			return
		}
		if err != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, value)
	})
}

func setPaused(db *sql.DB, paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			unavailable(w)
			return
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('paused', ?)
    ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.FormatBool(paused)); err != nil {
			unavailable(w)
			return
		}
		event := "resume"
		if paused {
			event = "pause"
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO audit_logs (event) VALUES (?)", event); err != nil {
			unavailable(w)
			return
		}
		if err := tx.Commit(); err != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]bool{"paused": paused})
	}
}

type scanner interface{ Scan(...any) error }

type alert struct {
	ID         int64           `json:"id"`
	Strategy   string          `json:"strategy_id"`
	Signal     string          `json:"signal_id"`
	Payload    json.RawMessage `json:"payload"`
	ReceivedAt int64           `json:"received_at_ms"`
	ExpiresAt  int64           `json:"expires_at_ms"`
}

func scanAlert(s scanner) (alert, error) {
	var a alert
	var payload string
	err := s.Scan(&a.ID, &a.Strategy, &a.Signal, &payload, &a.ReceivedAt, &a.ExpiresAt)
	a.Payload = json.RawMessage(payload)
	return a, err
}

type task struct {
	ID        int64  `json:"id"`
	AlertID   int64  `json:"alert_id"`
	BindingID string `json:"binding_id"`
	AccountID string `json:"account_id"`
	Market    string `json:"market"`
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
}

func scanTask(s scanner) (task, error) {
	var t task
	err := s.Scan(&t.ID, &t.AlertID, &t.BindingID, &t.AccountID, &t.Market, &t.Status, &t.ErrorCode)
	return t, err
}

func list[T any](db *sql.DB, query string, scan func(scanner) (T, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		limit, after := int64(50), int64(0)
		var err error
		if values.Has("limit") {
			limit, err = strconv.ParseInt(values.Get("limit"), 10, 64)
		}
		if err == nil && values.Has("after") {
			after, err = strconv.ParseInt(values.Get("after"), 10, 64)
		}
		if err != nil || limit < 1 || limit > 100 || after < 0 {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_pagination"})
			return
		}
		rows, err := db.QueryContext(r.Context(), query, after, limit)
		if err != nil {
			unavailable(w)
			return
		}
		defer rows.Close()
		items := make([]T, 0)
		for rows.Next() {
			item, err := scan(rows)
			if err != nil {
				unavailable(w)
				return
			}
			items = append(items, item)
		}
		if rows.Err() != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string][]T{"items": items})
	}
}

func unavailable(w http.ResponseWriter) {
	output(w, http.StatusServiceUnavailable, map[string]string{"code": "storage_unavailable"})
}

func output(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

type order struct {
	ID            int64  `json:"id"`
	TaskID        int64  `json:"task_id"`
	AccountID     string `json:"account_id"`
	ClientOrderID string `json:"client_order_id"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Type          string `json:"order_type"`
	Status        string `json:"status"`
	Quantity      string `json:"quantity"`
	Filled        string `json:"filled_quantity"`
	Price         string `json:"average_price"`
	LimitPrice    string `json:"limit_price"`
	CreatedAt     int64  `json:"created_at_ms"`
	UpdatedAt     int64  `json:"updated_at_ms"`
}

func scanOrder(s scanner) (order, error) {
	var o order
	err := s.Scan(&o.ID, &o.TaskID, &o.AccountID, &o.ClientOrderID, &o.Symbol, &o.Side, &o.Type, &o.Status, &o.Quantity, &o.Filled, &o.Price, &o.LimitPrice, &o.CreatedAt, &o.UpdatedAt)
	return o, err
}

type balanceItem struct {
	ID        int64  `json:"id"`
	AccountID string `json:"account_id"`
	Asset     string `json:"asset"`
	Amount    string `json:"amount"`
}

func scanBalance(s scanner) (balanceItem, error) {
	var item balanceItem
	err := s.Scan(&item.ID, &item.AccountID, &item.Asset, &item.Amount)
	return item, err
}

type positionItem struct {
	ID         int64  `json:"id"`
	AccountID  string `json:"account_id"`
	Symbol     string `json:"symbol"`
	Quantity   string `json:"base_quantity"`
	EntryPrice string `json:"entry_price"`
	Margin     string `json:"margin"`
	Leverage   int64  `json:"leverage"`
}

func scanPosition(s scanner) (positionItem, error) {
	var p positionItem
	err := s.Scan(&p.ID, &p.AccountID, &p.Symbol, &p.Quantity, &p.EntryPrice, &p.Margin, &p.Leverage)
	return p, err
}

type testnetOrder struct {
	TaskID            int64  `json:"task_id"`
	AccountID         string `json:"account_id"`
	ClientOrderID     string `json:"client_order_id"`
	ExchangeOrderID   string `json:"exchange_order_id"`
	Status            string `json:"status"`
	CancelRequestedAt *int64 `json:"cancel_requested_at_ms,omitempty"`
	CancelAttemptedAt *int64 `json:"cancel_attempted_at_ms,omitempty"`
}

func scanTestnetOrder(s scanner) (testnetOrder, error) {
	var order testnetOrder
	err := s.Scan(&order.TaskID, &order.AccountID, &order.ClientOrderID, &order.ExchangeOrderID, &order.Status,
		&order.CancelRequestedAt, &order.CancelAttemptedAt)
	return order, err
}

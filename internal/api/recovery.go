package api

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"trading-gateway/internal/executor"
	"trading-gateway/internal/webhook"
)

// OrderRecovery presents complete, authenticated requests that were not queued.
type OrderRecovery struct {
	DB      *sql.DB
	LogDir  string
	Window  time.Duration
	Webhook http.Handler
	mu      sync.Mutex
}

type recoveryRequest struct {
	ID         string    `json:"request_id"`
	Path       string    `json:"path"`
	Method     string    `json:"method"`
	Body       string    `json:"body"`
	Status     int       `json:"status"`
	At         time.Time `json:"received_at"`
	DurationMS int64     `json:"duration_ms"`
	Truncated  bool      `json:"body_truncated"`
	ReadFailed bool      `json:"body_read_failed"`
}

type recoverySignal struct {
	Secret       string    `json:"secret"`
	ID           string    `json:"signal_id"`
	Symbol       string    `json:"symbol"`
	Action       string    `json:"action"`
	OrderType    string    `json:"order_type"`
	Quantity     string    `json:"quantity"`
	Percent      string    `json:"quantity_percent"`
	Price        string    `json:"price"`
	Timestamp    time.Time `json:"timestamp"`
	TriggerPrice string    `json:"trigger_price,omitempty"`
}

type recoveryPreview struct {
	ID            string    `json:"id"`
	Revision      string    `json:"revision"`
	Strategy      string    `json:"strategy"`
	Account       string    `json:"account"`
	Symbol        string    `json:"symbol"`
	Action        string    `json:"action"`
	OrderType     string    `json:"order_type"`
	Quantity      string    `json:"quantity"`
	Percent       string    `json:"quantity_percent"`
	Price         string    `json:"price"`
	At            time.Time `json:"received_at"`
	OpenBudgetCap int       `json:"open_budget_cap,omitempty"`
	bindings      string
	digest        [32]byte
	symbols       []string
}

type archivedSignal struct {
	row      recoveryRequest
	sig      recoverySignal
	strategy string
}

type rejectedSignal struct {
	RequestID    string           `json:"request_id"`
	Status       int              `json:"status"`
	Timestamp    *time.Time       `json:"timestamp,omitempty"`
	OrderType    string           `json:"order_type"`
	Quantity     string           `json:"quantity,omitempty"`
	Percent      string           `json:"quantity_percent,omitempty"`
	Price        string           `json:"price,omitempty"`
	At           int64            `json:"received_at_ms"`
	Strategy     string           `json:"strategy_id"`
	Symbol       string           `json:"symbol"`
	Action       string           `json:"action"`
	SignalID     string           `json:"signal_id"`
	Recovery     *recoveryPreview `json:"recovery,omitempty"`
	TriggerPrice string           `json:"trigger_price,omitempty"`
}

func (o *OrderRecovery) readRequests(r *http.Request, visit func(recoveryRequest)) error {
	entries, err := os.ReadDir(o.LogDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "webhook-") || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		file, err := os.Open(filepath.Join(o.LogDir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 4096), 128<<10)
		for scanner.Scan() {
			if err := r.Context().Err(); err != nil {
				file.Close()
				return err
			}
			var row recoveryRequest
			if json.Unmarshal(scanner.Bytes(), &row) == nil && row.Method == http.MethodPost &&
				row.Status != 401 && !row.Truncated && !row.ReadFailed && !row.At.IsZero() {
				visit(row)
			}
		}
		err = scanner.Err()
		file.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (o *OrderRecovery) archive(r *http.Request) ([]archivedSignal, error) {
	var records []archivedSignal
	err := o.readRequests(r, func(row recoveryRequest) {
		strategy, ok := strings.CutPrefix(row.Path, "/api/v1/webhook/")
		if !ok || strategy == "" || strings.Contains(strategy, "/") {
			return
		}
		var signal recoverySignal
		if json.Unmarshal([]byte(row.Body), &signal) == nil && signal.ID != "" && signal.Symbol != "" {
			records = append(records, archivedSignal{row, signal, strategy})
		}
	})
	slices.SortFunc(records, func(a, b archivedSignal) int { return b.row.At.Compare(a.row.At) })
	return records, err
}

func (o *OrderRecovery) inspect(r *http.Request, archived archivedSignal, records []archivedSignal) (*rejectedSignal, error) {
	row, sig, strategy := archived.row, archived.sig, archived.strategy
	if row.Status < 400 {
		return nil, nil
	}
	var bindings string
	var digest []byte
	var enabled bool
	ctx := r.Context()
	err := o.DB.QueryRowContext(ctx, `SELECT bindings,secret_digest,enabled FROM strategies WHERE id=?
AND NOT EXISTS (SELECT 1 FROM webhook_alerts WHERE strategy_id=? AND signal_id=?)`,
		strategy, strategy, sig.ID).Scan(&bindings, &digest, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	actual := sha256.Sum256([]byte(sig.Secret))
	if subtle.ConstantTimeCompare(actual[:], digest) != 1 {
		return nil, nil
	}
	item := &rejectedSignal{
		RequestID: row.ID, Status: row.Status, OrderType: sig.OrderType, Quantity: sig.Quantity, Percent: sig.Percent, Price: sig.Price, TriggerPrice: sig.TriggerPrice,
		At: row.At.UnixMilli(), Strategy: strategy, Symbol: sig.Symbol, Action: sig.Action, SignalID: sig.ID,
	}
	if !sig.Timestamp.IsZero() {
		item.Timestamp = &sig.Timestamp
	}
	if !enabled || (row.Status != 422 && row.Status != 503) || sig.Timestamp.IsZero() ||
		(row.Status == 422 && row.At.Sub(sig.Timestamp) <= o.Window) || sig.Action == "cancel" {
		return item, nil
	}
	var routes []webhook.Binding
	if json.Unmarshal([]byte(bindings), &routes) != nil || len(routes) != 1 {
		return item, nil
	}
	symbols := webhook.RecoverySymbols(routes[0], sig.Symbol)
	for _, newer := range records {
		if !newer.row.At.After(row.At) {
			break
		}
		if newer.strategy == strategy && slices.Contains(symbols, newer.sig.Symbol) && sha256.Sum256([]byte(newer.sig.Secret)) == actual {
			return item, nil
		}
	}
	aliases, err := json.Marshal(symbols)
	if err != nil {
		return nil, err
	}
	var ready bool
	err = o.DB.QueryRowContext(ctx, `SELECT
(EXISTS(SELECT 1 FROM exchange_accounts WHERE id=? AND enabled=1)
 OR EXISTS(SELECT 1 FROM simulated_accounts WHERE id=?))
AND NOT EXISTS (SELECT 1 FROM settings WHERE key='paused' AND value='true')
AND NOT EXISTS (SELECT 1 FROM webhook_alerts WHERE strategy_id=? AND received_at_ms>=?
 AND json_extract(payload,'$.symbol') IN (SELECT value FROM json_each(?)))`,
		routes[0].Account, routes[0].Account, strategy, row.At.UnixMilli(), string(aliases)).Scan(&ready)
	if err != nil || !ready {
		return item, err
	}
	revision := sha256.Sum256([]byte(row.ID + "\n" + bindings + "\n" + hex.EncodeToString(actual[:])))
	preview := &recoveryPreview{
		ID: row.ID, Revision: hex.EncodeToString(revision[:]), Strategy: strategy, Account: routes[0].Account,
		Symbol: sig.Symbol, Action: sig.Action, OrderType: sig.OrderType, Quantity: sig.Quantity,
		Percent: sig.Percent, Price: sig.Price, At: row.At, bindings: bindings, digest: actual, symbols: symbols,
	}
	if routes[0].MarginBudgetOnly {
		switch sig.Action {
		case "open_long", "open_short", "reverse_long", "reverse_short":
			preview.OpenBudgetCap = executor.MarginBudgetOpenLimit
		}
	}
	item.Recovery = preview
	return item, nil
}

var recoveryPrice = regexp.MustCompile(`^[0-9]{1,30}(\.[0-9]{1,18})?$`)

func recoveryBody(original string, preview recoveryPreview, orderType, price string) ([]byte, bool) {
	switch orderType {
	case "market":
		if price != "" {
			return nil, false
		}
	case "limit":
		if !recoveryPrice.MatchString(price) || strings.Trim(price, "0.") == "" ||
			preview.Action == "reverse_long" || preview.Action == "reverse_short" {
			return nil, false
		}
	default:
		return nil, false
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(original), &body); err != nil || body == nil {
		return nil, false
	}
	body["order_type"], _ = json.Marshal(orderType)
	if orderType == "limit" {
		body["price"], _ = json.Marshal(price)
	} else {
		delete(body, "price")
	}
	payload, err := json.Marshal(body)
	return payload, err == nil
}

type recoveryResponse struct {
	header http.Header
	status int
}

func (r *recoveryResponse) Header() http.Header            { return r.header }
func (r *recoveryResponse) WriteHeader(code int)           { r.status = code }
func (r *recoveryResponse) Write(body []byte) (int, error) { return len(body), nil }

func (o *OrderRecovery) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /console-api/order-recovery/{request_id}", func(w http.ResponseWriter, r *http.Request) {
		var payload json.RawMessage
		err := o.readRequests(r, func(row recoveryRequest) {
			if row.ID == r.PathValue("request_id") && row.Status >= 400 && strings.HasPrefix(row.Path, "/api/v1/webhook/") {
				payload = tradingViewPayload(row.Body)
			}
		})
		if err != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]string{"original_payload": formattedTradingViewPayload(payload)})
	})

	mux.HandleFunc("GET /console-api/order-recovery", func(w http.ResponseWriter, r *http.Request) {
		filter := r.URL.Query()
		var since int64
		if raw := filter.Get("since"); raw != "" {
			var err error
			since, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || since < 0 {
				consoleError(w, http.StatusBadRequest, "invalid_filter")
				return
			}
		}
		records, err := o.archive(r)
		if err != nil {
			unavailable(w)
			return
		}
		items := []rejectedSignal{}
		for _, record := range records {
			if record.row.At.UnixMilli() < since {
				break
			}
			if id := filter.Get("strategy"); id != "" && record.strategy != id {
				continue
			}
			if symbol := filter.Get("symbol"); symbol != "" && !strings.EqualFold(record.sig.Symbol, symbol) {
				continue
			}
			item, err := o.inspect(r, record, records)
			if err != nil {
				unavailable(w)
				return
			}
			if item != nil {
				items = append(items, *item)
			}
		}
		output(w, http.StatusOK, map[string]any{"items": items})
	})
	mux.HandleFunc("POST /console-api/order-recovery", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID        string `json:"id"`
			Revision  string `json:"revision"`
			OrderType string `json:"order_type"`
			Price     string `json:"price"`
		}
		if !consoleInput(w, r, &input) {
			return
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		records, err := o.archive(r)
		if err != nil {
			unavailable(w)
			return
		}
		var preview *recoveryPreview
		var row recoveryRequest
		for _, record := range records {
			if record.row.ID != input.ID {
				continue
			}
			item, err := o.inspect(r, record, records)
			if err != nil {
				unavailable(w)
				return
			}
			if item != nil {
				preview = item.Recovery
			}
			row = record.row
			break
		}
		if preview == nil || input.Revision != preview.Revision {
			consoleError(w, http.StatusConflict, "recovery_changed")
			return
		}
		payload, valid := recoveryBody(row.Body, *preview, input.OrderType, strings.TrimSpace(input.Price))
		if !valid {
			consoleError(w, http.StatusUnprocessableEntity, "invalid_recovery_order")
			return
		}
		actor := r.Context().Value(consoleActorKey{}).(string)
		result, err := o.DB.ExecContext(r.Context(), "INSERT INTO console_audit(actor,operation,target,result) VALUES (?,'order_recovery',?,'requested')", actor, preview.ID)
		if err != nil {
			unavailable(w)
			return
		}
		id, err := result.LastInsertId()
		if err != nil {
			unavailable(w)
			return
		}
		req, err := http.NewRequestWithContext(webhook.RecoveryContext(r.Context(), preview.bindings, row.At, preview.digest, preview.symbols), http.MethodPost, row.Path, bytes.NewReader(payload))
		if err != nil {
			consoleError(w, http.StatusConflict, "recovery_changed")
			return
		}
		req.Header.Set("Content-Type", "application/json")
		res := &recoveryResponse{header: make(http.Header)}
		o.Webhook.ServeHTTP(res, req)
		status := "rejected"
		if res.status == http.StatusAccepted {
			status = "success"
		}
		_, err = o.DB.ExecContext(r.Context(), "UPDATE console_audit SET result=? WHERE id=?", status, id)
		if err != nil {
			unavailable(w)
			return
		}
		if res.status != http.StatusAccepted {
			consoleError(w, http.StatusConflict, "recovery_rejected")
			return
		}
		output(w, http.StatusAccepted, map[string]string{"code": "recovery_queued"})
	})
}

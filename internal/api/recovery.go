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
	Truncated  bool      `json:"body_truncated"`
	ReadFailed bool      `json:"body_read_failed"`
}

type recoverySignal struct {
	Secret    string    `json:"secret"`
	ID        string    `json:"signal_id"`
	Symbol    string    `json:"symbol"`
	Action    string    `json:"action"`
	OrderType string    `json:"order_type"`
	Quantity  string    `json:"quantity"`
	Percent   string    `json:"quantity_percent"`
	Price     string    `json:"price"`
	Timestamp time.Time `json:"timestamp"`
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
}

func (o *OrderRecovery) latest(ctxDone <-chan struct{}) (recoveryRequest, error) {
	entries, err := os.ReadDir(o.LogDir)
	if errors.Is(err, os.ErrNotExist) {
		return recoveryRequest{}, nil
	}
	if err != nil {
		return recoveryRequest{}, err
	}
	var latest recoveryRequest
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "webhook-") || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		file, err := os.Open(filepath.Join(o.LogDir, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return latest, err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 4096), 128<<10)
		for scanner.Scan() {
			select {
			case <-ctxDone:
				file.Close()
				return latest, errors.New("request cancelled")
			default:
			}
			var row recoveryRequest
			if json.Unmarshal(scanner.Bytes(), &row) == nil && row.Method == http.MethodPost &&
				strings.HasPrefix(row.Path, "/api/v1/webhook/") && row.Status != 401 && row.At.After(latest.At) {
				latest = row
			}
		}
		err = scanner.Err()
		file.Close()
		if err != nil {
			return latest, err
		}
	}
	return latest, nil
}

func (o *OrderRecovery) preview(r *http.Request) (recoveryPreview, recoveryRequest, error) {
	row, err := o.latest(r.Context().Done())
	if err != nil || (row.Status != 422 && row.Status != 503) || row.Truncated || row.ReadFailed || row.Body == "" {
		return recoveryPreview{}, row, err
	}
	strategy := strings.TrimPrefix(row.Path, "/api/v1/webhook/")
	if strategy == "" || strings.Contains(strategy, "/") {
		return recoveryPreview{}, row, nil
	}
	var sig recoverySignal
	if json.Unmarshal([]byte(row.Body), &sig) != nil || sig.ID == "" || sig.Symbol == "" || sig.Timestamp.IsZero() ||
		(row.Status == 422 && row.At.Sub(sig.Timestamp) <= o.Window) || sig.Action == "cancel" {
		return recoveryPreview{}, row, nil
	}
	var bindings string
	var digest []byte
	ctx := r.Context()
	err = o.DB.QueryRowContext(ctx, `SELECT bindings,secret_digest FROM strategies WHERE id=? AND enabled=1
AND NOT EXISTS (SELECT 1 FROM webhook_alerts WHERE strategy_id=? AND (signal_id=? OR received_at_ms>=?))
AND NOT EXISTS (SELECT 1 FROM settings WHERE key='paused' AND value='true')`,
		strategy, strategy, sig.ID, row.At.UnixMilli()).Scan(&bindings, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return recoveryPreview{}, row, nil
	}
	if err != nil {
		return recoveryPreview{}, row, err
	}
	actual := sha256.Sum256([]byte(sig.Secret))
	var routes []webhook.Binding
	if subtle.ConstantTimeCompare(actual[:], digest) != 1 || json.Unmarshal([]byte(bindings), &routes) != nil || len(routes) != 1 {
		return recoveryPreview{}, row, nil
	}
	var accountReady bool
	err = o.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM exchange_accounts WHERE id=? AND enabled=1)
OR EXISTS(SELECT 1 FROM simulated_accounts WHERE id=?)`, routes[0].Account, routes[0].Account).Scan(&accountReady)
	if err != nil || !accountReady {
		return recoveryPreview{}, row, err
	}
	revision := sha256.Sum256([]byte(row.ID + "\n" + bindings + "\n" + hex.EncodeToString(actual[:])))
	preview := recoveryPreview{
		ID: row.ID, Revision: hex.EncodeToString(revision[:]), Strategy: strategy, Account: routes[0].Account,
		Symbol: sig.Symbol, Action: sig.Action, OrderType: sig.OrderType, Quantity: sig.Quantity,
		Percent: sig.Percent, Price: sig.Price, At: row.At, bindings: bindings, digest: actual,
	}
	if routes[0].MarginBudgetOnly {
		switch sig.Action {
		case "open_long", "open_short", "reverse_long", "reverse_short":
			preview.OpenBudgetCap = executor.MarginBudgetOpenLimit
		}
	}
	return preview, row, nil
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
	mux.HandleFunc("GET /console-api/order-recovery", func(w http.ResponseWriter, r *http.Request) {
		preview, _, err := o.preview(r)
		if err != nil {
			unavailable(w)
			return
		}
		if preview.ID == "" {
			output(w, http.StatusOK, map[string]any{"candidate": nil})
			return
		}
		output(w, http.StatusOK, map[string]any{"candidate": preview})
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
		preview, row, err := o.preview(r)
		if err != nil {
			unavailable(w)
			return
		}
		if preview.ID == "" || input.ID != preview.ID || input.Revision != preview.Revision {
			consoleError(w, http.StatusConflict, "recovery_changed")
			return
		}
		payload, valid := recoveryBody(row.Body, preview, input.OrderType, strings.TrimSpace(input.Price))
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
		req, err := http.NewRequestWithContext(webhook.RecoveryContext(r.Context(), preview.bindings, row.At, preview.digest), http.MethodPost, row.Path, bytes.NewReader(payload))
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

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func TestOrderRecoveryQueuesLatestRejectionOnlyOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO simulated_accounts(id) VALUES ('local')"); err != nil {
		t.Fatal(err)
	}
	const secret = "recovery-test-fixture-secret-at-least-32"
	if err := webhook.Seed(ctx, db, map[string]webhook.Strategy{"example": {Secret: secret, Bindings: []webhook.Binding{{ID: "b", Account: "local", Market: "spot"}}}}, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	trades := http.NewServeMux()
	trades.Handle("POST /api/v1/webhook/{strategy_id}", webhook.NewPersistent(db, time.Minute, func() time.Time { return now }, false))
	original, _ := json.Marshal(map[string]string{"secret": secret, "signal_id": "old-signal", "symbol": "BTC/USDT",
		"action": "buy", "quantity": "0.001", "order_type": "market", "trigger_price": "49999.25", "reason": "entry_breakout", "timestamp": now.Add(-3 * time.Hour).Format(time.RFC3339)})
	record, _ := json.Marshal(recoveryRequest{ID: "original", Path: "/api/v1/webhook/example", Method: "POST", Body: string(original), Status: 422, At: now.Add(-time.Minute)})
	if err := os.WriteFile(filepath.Join(dir, "webhook-fixture.jsonl"), append(record, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO webhook_alerts(strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
VALUES ('example','new-other','{"symbol":"ETH/USDT"}',?,?)`, now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	order := &OrderRecovery{DB: db, LogDir: dir, Window: time.Minute, Webhook: trades}
	mux := http.NewServeMux()
	order.register(mux)
	call := func(method string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/console-api/order-recovery", bytes.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), consoleActorKey{}, "owner"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	preview := call("GET", nil)
	if preview.Code != 200 || strings.Contains(preview.Body.String(), secret) {
		t.Fatalf("invalid preview %d", preview.Code)
	}
	var candidates struct{ Items []rejectedSignal }
	if err := json.Unmarshal(preview.Body.Bytes(), &candidates); err != nil || len(candidates.Items) != 1 ||
		candidates.Items[0].Recovery == nil || candidates.Items[0].Recovery.ID != "original" {
		t.Fatalf("missing candidate: %v", err)
	}
	item := candidates.Items[0]
	if item.Status != 422 || item.RequestID != "original" || item.OrderType != "market" ||
		item.Quantity != "0.001" || item.TriggerPrice != "49999.25" || item.Price != "" || item.Timestamp == nil {
		t.Fatal("rejected row is missing diagnostic details")
	}
	detail := httptest.NewRecorder()
	mux.ServeHTTP(detail, httptest.NewRequest("GET", "/console-api/order-recovery/original", nil))
	var detailBody map[string]string
	if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &detailBody) != nil ||
		!strings.Contains(detailBody["original_payload"], "entry_breakout") || strings.Contains(detail.Body.String(), secret) {
		t.Fatal("rejected signal detail lost an original field or exposed its secret")
	}
	candidate := candidates.Items[0].Recovery
	selection := map[string]string{"id": candidate.ID, "revision": candidate.Revision, "order_type": "limit"}
	for _, price := range []string{"", "0", "-1", "1e3"} {
		selection["price"] = price
		payload, _ := json.Marshal(selection)
		if w := call("POST", payload); w.Code != 422 {
			t.Fatalf("invalid limit price accepted: %d", w.Code)
		}
	}
	selection["price"] = "50000.01"
	payload, _ := json.Marshal(selection)
	if w := call("POST", payload); w.Code != 202 {
		t.Fatalf("recovery: %d %s", w.Code, w.Body)
	}
	if w := call("POST", payload); w.Code != 409 {
		t.Fatalf("duplicate recovery: %d", w.Code)
	}
	var tasks int
	if err := db.QueryRow("SELECT count(*) FROM execution_tasks").Scan(&tasks); err != nil || tasks != 1 {
		t.Fatalf("task count %d: %v", tasks, err)
	}
	var orderType, price, quantity string
	if err := db.QueryRow(`SELECT json_extract(payload,'$.order_type'),json_extract(payload,'$.price'),
json_extract(payload,'$.quantity') FROM webhook_alerts WHERE signal_id='old-signal'`).Scan(&orderType, &price, &quantity); err != nil ||
		orderType != "limit" || price != "50000.01" || quantity != "0.001" {
		t.Fatalf("unexpected recovery order: %q %q %q %v", orderType, price, quantity, err)
	}

}

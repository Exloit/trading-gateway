package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"trading-gateway/internal/storage"
)

func TestFeishuOutboxDeduplicatesAndRetries(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "feishu.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	const secret = "feishu-webhook-fixture-secret-00000"
	if err := Seed(ctx, db, map[string]Strategy{
		"btc": {Secret: secret, Bindings: []Binding{{ID: "spot", Account: "spot", Market: "spot"}}},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := NewPersistent(db, time.Minute, func() time.Time { return now }, true)
	body, err := json.Marshal(map[string]string{"secret": secret, "signal_id": "feishu-1", "symbol": "BTC/USDT", "action": "buy",
		"order_type": "market", "timestamp": now.Format(time.RFC3339Nano), "reason": "entry_breakout", "trigger_price": "53000", "source_ticker": "SSE:600000", "source_name": "TradingView 描述"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{http.StatusAccepted, http.StatusOK} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhook/btc", strings.NewReader(string(body)))
		req.SetPathValue("strategy_id", "btc")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("status = %d, want %d", res.Code, want)
		}
	}
	assertCount(t, db, "SELECT count(*) FROM feishu_outbox", 1)
	assertCount(t, db, "SELECT count(*) FROM execution_tasks", 1)

	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message struct {
			Type    string            `json:"msg_type"`
			Content map[string]string `json:"content"`
		}
		err := json.NewDecoder(r.Body).Decode(&message)
		if err != nil || message.Type != "text" || !strings.Contains(message.Content["text"], "entry_breakout") ||
			!strings.Contains(message.Content["text"], "53000") || strings.Contains(message.Content["text"], secret) ||
			!strings.Contains(message.Content["text"], "股票名称：测试中文名") ||
			!strings.Contains(message.Content["text"], "来源代码：SSE:600000") ||
			strings.Contains(message.Content["text"], "TradingView 描述") {
			t.Error("unexpected notification payload")
		}
		if attempts.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"code":19024}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer server.Close()
	sender := FeishuSender{db: db, url: server.URL, client: server.Client(), symbolNames: map[string]string{"SSE:600000": "测试中文名"}}
	if err := sender.Tick(ctx, now); err == nil {
		t.Fatal("expected Feishu business error")
	}
	if err := sender.Tick(ctx, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := sender.Tick(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := sender.Tick(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d", attempts.Load())
	}
	assertCount(t, db, "SELECT count(*) FROM feishu_outbox WHERE sent_at_ms IS NOT NULL", 1)
}

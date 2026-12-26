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

func TestFeishuSymbolNameAliases(t *testing.T) {
	sender := FeishuSender{symbolNames: map[string]string{
		"SSE:600000":      "沪市",
		"SSE:600001":      "沪市实时专名",
		"SSE_DLY:600001":  "沪市延时专名",
		"SZSE_DLY:000001": "深市",
		"SZSE:2":          "不能补零的深市代码",
		"HKEX:700":        "港股实时短码",
		"HKEX_DLY:00700":  "港股延时五码",
		"HKEX_DLY:386":    "港股延时短码",
		"HKEX:00386":      "港股实时五码",
		"HKEX:01810":      "港股只配五码",
		"HKEX:9988":       "港股短码专名",
		"HKEX:09988":      "港股五码专名",
		"HKEX:0":          "全零对照",
		"HKEX:A":          "非数字对照",
		"OTHER:700":       "其他市场",
	}}
	const fallback = "来源描述"
	for _, tt := range []struct {
		label, ticker, want string
	}{
		{"Shanghai delayed to regular", "SSE_DLY:600000", "沪市"},
		{"Shenzhen regular to delayed", "SZSE:000001", "深市"},
		{"Shanghai exact overrides feed alias", "SSE_DLY:600001", "沪市延时专名"},
		{"exact regular kept", "SSE:600001", "沪市实时专名"},
		{"HKEX exact overrides padding alias", "HKEX:09988", "港股五码专名"},
		{"HKEX same feed first", "HKEX_DLY:700", "港股延时五码"},
		{"HKEX trim before cross-feed exact", "HKEX_DLY:00386", "港股延时短码"},
		{"HKEX accepts four-digit padding", "HKEX:0700", "港股实时短码"},
		{"HKEX combines padding and alternate feed", "HKEX_DLY:1810", "港股只配五码"},
		{"do not change mainland padding", "SZSE:000002", fallback},
		{"do not normalize nonnumeric HKEX code", "HKEX:0000A", fallback},
		{"do not normalize overlong HKEX code", "HKEX:000700", fallback},
		{"do not normalize all-zero HKEX code", "HKEX:00000", fallback},
		{"other markets exact match", "OTHER:700", "其他市场"},
		{"other markets do not alias", "OTHER_DLY:700", fallback},
		{"bare ticker does not infer market", "700", fallback},
	} {
		t.Run(tt.label, func(t *testing.T) {
			if got := sender.symbolName(tt.ticker, fallback); got != tt.want {
				t.Errorf("symbolName(%q) = %q, want %q", tt.ticker, got, tt.want)
			}
		})
	}
}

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
	}, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := NewPersistent(db, time.Minute, func() time.Time { return now }, true)
	body, err := json.Marshal(map[string]string{"secret": secret, "signal_id": "feishu-1", "symbol": "BTC/USDT", "action": "buy",
		"order_type": "market", "timestamp": now.Format(time.RFC3339Nano), "reason": "entry_breakout", "trigger_price": "53000", "source_ticker": "SSE_DLY:600000", "source_name": "TradingView 描述"})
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
			!strings.Contains(message.Content["text"], "来源代码：SSE_DLY:600000") ||
			!strings.Contains(message.Content["text"], "标的：BTC/USDT") ||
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

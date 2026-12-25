package webhook

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading-gateway/internal/storage"
)

func TestNotificationDoesNotCreateExecutionTasks(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "notification.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	const notificationSecret = "notification-fixture-secret-00000"
	const tradeSecret = "trading-strategy-fixture-secret-00"
	if err := Seed(ctx, db, map[string]Strategy{
		"trade": {Secret: tradeSecret, Bindings: []Binding{{ID: "venue", Account: "account", Market: "usdt_perpetual"}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := NewNotifications(ctx, db, map[string][32]byte{"market": sha256.Sum256([]byte(tradeSecret))}, time.Minute, func() time.Time { return now }); err == nil {
		t.Fatal("existing trading secret was accepted for notifications")
	}
	handler, err := NewNotifications(ctx, db, map[string][32]byte{"market": sha256.Sum256([]byte(notificationSecret))}, time.Minute, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	send := func(secret string, addAction bool, want int) {
		body := map[string]string{"secret": secret, "title": "open_long", "symbol": "HKEX_DLY:700",
			"message": "Price crossed", "timestamp": now.Format(time.RFC3339Nano)}
		if addAction {
			body["action"] = "open_long"
		}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/notify/market", strings.NewReader(string(data)))
		r.SetPathValue("channel_id", "market")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("notification status = %d, want %d", w.Code, want)
		}
	}
	send(tradeSecret, false, 401)
	send(notificationSecret, true, 400)
	send(notificationSecret, false, 202)
	send(notificationSecret, false, 200)
	assertCount(t, db, "SELECT count(*) FROM webhook_alerts WHERE strategy_id='notify:market'", 1)
	assertCount(t, db, "SELECT count(*) FROM execution_tasks", 0)
	assertCount(t, db, "SELECT count(*) FROM feishu_outbox", 1)

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var envelope struct{ Content map[string]string }
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Error(err)
		}
		msg := envelope.Content["text"]
		if !strings.Contains(msg, "TradingView 普通告警") || !strings.Contains(msg, "品种名称：预期名称") ||
			!strings.Contains(msg, "标的：HKEX_DLY:700") || !strings.Contains(msg, "open_long") ||
			strings.Contains(msg, notificationSecret) {
			t.Error("unexpected notification format")
		}
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer mock.Close()
	sender := FeishuSender{db: db, url: mock.URL, client: mock.Client(), symbolNames: map[string]string{"HKEX:00700": "预期名称"}}
	if err := sender.Tick(ctx, now); err != nil {
		t.Fatal(err)
	}
	assertCount(t, db, "SELECT count(*) FROM feishu_outbox WHERE sent_at_ms IS NOT NULL", 1)
}

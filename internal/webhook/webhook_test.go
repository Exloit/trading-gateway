package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"trading-gateway/internal/storage"
)

func TestIngestion(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := New(db, map[string]Strategy{"btc": {Secret: "a-long-test-secret-00000000000000", Bindings: []Binding{
		{ID: "route-1", Account: "account-1", Market: "spot"},
		{ID: "route-2", Account: "account-2", Market: "usdt_perpetual"},
	}}}, time.Minute, func() time.Time { return now })
	send := func(secret, id, action string, at time.Time) int {
		payload, _ := json.Marshal(map[string]string{"secret": secret, "signal_id": id, "symbol": "BTC/USDT", "action": action, "order_type": "market", "quantity": "0.01", "timestamp": at.Format(time.RFC3339Nano)})
		req := httptest.NewRequest("POST", "/api/v1/webhook/btc", strings.NewReader(string(payload)))
		req.SetPathValue("strategy_id", "btc")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res.Code
	}
	const secret = "a-long-test-secret-00000000000000"
	if got := send("wrong", "bad", "buy", now); got != 401 {
		t.Fatalf("invalid secret returned %d", got)
	}
	for id, timestamp := range map[string]time.Time{
		"old":    now.Add(-3 * time.Hour),
		"future": now.Add(time.Hour),
	} {
		if got := send(secret, id, "buy", timestamp); got != 202 {
			t.Fatalf("%s signal returned %d", id, got)
		}
		var received, expires int64
		if err := db.QueryRow("SELECT received_at_ms, expires_at_ms FROM webhook_alerts WHERE signal_id=?", id).
			Scan(&received, &expires); err != nil {
			t.Fatal(err)
		}
		if received != now.UnixMilli() || expires != now.Add(time.Minute).UnixMilli() {
			t.Fatalf("%s signal used the wrong queue lifetime: %d to %d", id, received, expires)
		}
	}
	if got := send(secret, "old", "buy", now); got != 200 {
		t.Fatalf("duplicate old signal returned %d", got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := send(secret, "single", "buy", now); got != 202 && got != 200 {
				t.Errorf("valid signal returned %d", got)
			}
		})
	}
	wg.Wait()
	assertCount(t, db, "SELECT COUNT(*) FROM webhook_alerts", 3)
	assertCount(t, db, "SELECT COUNT(*) FROM execution_tasks", 6)
	assertCount(t, db, "SELECT COUNT(*) FROM webhook_alerts WHERE instr(payload, 'secret') > 0", 0)
	if _, err := db.Exec("CREATE TRIGGER reject_task BEFORE INSERT ON execution_tasks BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	if got := send(secret, "rollback", "buy", now); got != 503 {
		t.Fatalf("write failure returned %d", got)
	}
	assertCount(t, db, "SELECT COUNT(*) FROM webhook_alerts", 3)
}

func assertCount(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, want %d, err %v", query, got, want, err)
	}
}

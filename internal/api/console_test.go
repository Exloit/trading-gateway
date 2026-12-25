package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"trading-gateway/internal/storage"
)

func TestConsoleBoundary(t *testing.T) {
	admin := http.NewServeMux()
	admin.HandleFunc("GET /api/v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing internal authorization")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := Console(admin, nil, "private", nil, nil)
	for _, test := range []struct {
		method, host, path, origin, marker string
		status                             int
	}{
		{"GET", "127.0.0.1:8081", "/", "", "", 200},
		{"GET", "example.com:8081", "/", "", "", 403},
		{"GET", "127.0.0.1:8081", "/api/v1/accounts", "", "1", 204},
		{"GET", "127.0.0.1:8081", "/api/v1/accounts", "", "", 403},
		{"POST", "127.0.0.1:8081", "/api/v1/strategies", "https://evil.example", "1", 403},
		{"POST", "127.0.0.1:8081", "/api/v1/webhook/live", "", "1", 404},
	} {
		request := httptest.NewRequest(test.method, "http://"+test.host+test.path, nil)
		request.RemoteAddr = "127.0.0.1:1234"
		request.Header.Set("Origin", test.origin)
		request.Header.Set("X-Gateway-Console", test.marker)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != test.status {
			t.Errorf("%s %s: got %d, want %d", test.method, test.path, recorder.Code, test.status)
		}
	}
}

func TestConsoleNotificationTrace(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "console.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO webhook_alerts (id,strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
VALUES (1,'notify:market','first','{"symbol":"SOLUSDT"}',1000,2000),
       (2,'trade','second','{"symbol":"BTCUSDT"}',1100,2100)`,
		`INSERT INTO feishu_outbox (alert_id,attempts,sent_at_ms) VALUES (1,1,1200)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	handler := Console(http.NewServeMux(), db, "private", nil, nil)
	query := func(path string, target any) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8081"+path, nil)
		request.RemoteAddr = "127.0.0.1:1234"
		request.Header.Set("X-Gateway-Console", "1")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, request)
		if reply.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, reply.Code, reply.Body.String())
		}
		if err := json.Unmarshal(reply.Body.Bytes(), target); err != nil {
			t.Fatal(err)
		}
	}

	var list struct{ Items []alert }
	query("/console-api/signals?kind=notify&symbol=solusdt&since=1000", &list)
	if len(list.Items) != 1 || list.Items[0].ID != 1 {
		t.Fatalf("unexpected list: %+v", list.Items)
	}
	var trace struct {
		Notification struct{ Status string }
		Tasks        []task
	}
	query("/console-api/signals/1", &trace)
	if trace.Notification.Status != "sent" || trace.Tasks == nil || len(trace.Tasks) != 0 {
		t.Fatalf("unexpected trace: %+v", trace)
	}
}

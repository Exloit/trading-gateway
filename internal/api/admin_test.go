package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"trading-gateway/internal/storage"
)

func TestPauseRequiresLocalAdminAndPersists(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, "example-admin-token", nil, nil, nil, nil)
	send := func(path, addr, token string) int {
		req := httptest.NewRequest("POST", path, nil)
		req.RemoteAddr = addr
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res.Code
	}
	const pause = "/api/v1/system/pause"
	if code := send(pause, "127.0.0.1:1001", ""); code != 401 {
		t.Fatalf("unauthenticated = %d", code)
	}
	if code := send(pause, "192.0.2.1:1001", "example-admin-token"); code != 403 {
		t.Fatalf("remote = %d", code)
	}
	if code := send(pause, "127.0.0.1:1001", "example-admin-token"); code != 200 {
		t.Fatalf("pause = %d", code)
	}
	var value string
	if err := db.QueryRow("SELECT value FROM settings WHERE key='paused'").Scan(&value); err != nil || value != "true" {
		t.Fatalf("paused=%q, %v", value, err)
	}
	if code := send("/api/v1/system/resume", "[::1]:1001", "example-admin-token"); code != 200 {
		t.Fatalf("resume = %d", code)
	}
	if err := db.QueryRow("SELECT value FROM settings WHERE key='paused'").Scan(&value); err != nil || value != "false" {
		t.Fatalf("paused=%q, %v", value, err)
	}
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/security"
	"trading-gateway/internal/storage"
)

func TestWebConsoleAuthentication(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := InitConsoleAdmin(ctx, db, "owner", "fixture-password-123"); err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewVault("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	admin := http.NewServeMux()
	spotReads := 0
	Register(admin, db, "private", vault, nil, nil, func(context.Context) ([]exchange.SpotAccount, error) {
		spotReads++
		return []exchange.SpotAccount{{AccountID: "fixture-demo", Exchange: "binance", Environment: "demo", Status: "ready",
			Assets: []exchange.SpotAsset{{Asset: "USDT", Total: "5", Available: "0"}}}}, nil
	})
	handler, err := WebConsole(admin, db, "private", nil, vault, "https://admin.example")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, origin, csrf, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://admin.example"+path, bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Gateway-Console", "1")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("X-Forwarded-Proto", "https")
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	navigation := httptest.NewRequest("GET", "https://admin.example/", nil)
	navigation.RemoteAddr = "127.0.0.1:1234"
	navigation.Header.Set("Sec-Fetch-Site", "cross-site")
	navigation.Header.Set("X-Forwarded-Proto", "https")
	shell := httptest.NewRecorder()
	handler.ServeHTTP(shell, navigation)
	if shell.Code != 200 {
		t.Fatalf("opening a link to the login page: %d", shell.Code)
	}

	const origin = "https://admin.example"
	if response := request("GET", "/api/v1/accounts", "", "", "", nil); response.Code != 401 {
		t.Fatalf("unauthenticated: %d", response.Code)
	}
	if response := request("GET", "/console-api/exchange-positions", "", "", "", nil); response.Code != 401 {
		t.Fatalf("unauthenticated positions: %d", response.Code)
	}
	login := request("POST", "/console-api/login", origin, "", `{"username":"owner","password":"fixture-password-123"}`, nil)
	if login.Code != 200 {
		t.Fatalf("login: %d %s", login.Code, login.Body)
	}
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("missing secure session cookie")
	}
	if spotReads != 0 {
		t.Fatal("unauthenticated requests reached the spot snapshot source")
	}
	result := request("GET", "/console-api/exchange-positions", origin, "", "", cookies)
	if result.Code != 200 {
		t.Fatalf("authenticated positions: %d %s", result.Code, result.Body)
	}
	var positions struct {
		Accounts     []json.RawMessage      `json:"accounts"`
		SpotAccounts []exchange.SpotAccount `json:"spot_accounts"`
	}
	if err := json.NewDecoder(result.Body).Decode(&positions); err != nil {
		t.Fatalf("decode authenticated positions: %v", err)
	}
	if spotReads != 1 || positions.Accounts == nil || len(positions.Accounts) != 0 || len(positions.SpotAccounts) != 1 {
		t.Fatalf("unexpected authenticated positions: %+v, spot reads: %d", positions, spotReads)
	}
	wallet := positions.SpotAccounts[0]
	if wallet.AccountID != "fixture-demo" || wallet.Status != "ready" || len(wallet.Assets) != 1 ||
		wallet.Assets[0] != (exchange.SpotAsset{Asset: "USDT", Total: "5", Available: "0"}) {
		t.Fatalf("unexpected authenticated spot wallet: %+v", wallet)
	}
	if result := request("POST", "/console-api/logout", origin, "", "", cookies); result.Code != 403 {
		t.Fatalf("without CSRF: %d", result.Code)
	}
	csrf := consoleCSRF(cookies[0].Value)
	if result := request("POST", "/console-api/users", origin, csrf,
		`{"username":"owner","operation":"disable"}`, cookies); result.Code != 409 {
		t.Fatalf("last administrator: %d %s", result.Code, result.Body)
	}
	if result := request("POST", "/console-api/users", origin, csrf,
		`{"username":"other","operation":"create","password":"fixture-password-456"}`, cookies); result.Code != 204 {
		t.Fatalf("create administrator: %d %s", result.Code, result.Body)
	}
	other := request("POST", "/console-api/login", origin, "",
		`{"username":"other","password":"fixture-password-456"}`, nil)
	if other.Code != 200 {
		t.Fatalf("second administrator login: %d %s", other.Code, other.Body)
	}
	if result := request("POST", "/console-api/users", origin, csrf,
		`{"username":"other","operation":"disable"}`, cookies); result.Code != 204 {
		t.Fatalf("disable administrator: %d %s", result.Code, result.Body)
	}
	if result := request("GET", "/api/v1/accounts", "", "", "", other.Result().Cookies()); result.Code != 401 {
		t.Fatalf("disabled administrator retained a session: %d", result.Code)
	}
	if result := request("POST", "/api/v1/strategies", origin, csrf,
		`{"id":"audit-test","secret":"public-test-fixture-with-32-characters","bindings":[{"ID":"primary","Account":"local","Market":"spot"}]}`,
		cookies); result.Code != 201 {
		t.Fatalf("create strategy: %d %s", result.Code, result.Body)
	}
	var audited int
	if err := db.QueryRow("SELECT count(*) FROM console_audit WHERE actor='owner' AND operation='strategy_create' AND target='audit-test'").Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit count=%d, error=%v", audited, err)
	}

	const copyPath = "/console-api/strategies/audit-test/copy-secret"
	if result := request("POST", copyPath, origin, "", "", nil); result.Code != 401 {
		t.Fatalf("anonymous strategy secret copy: %d", result.Code)
	}
	if result := request("POST", copyPath, origin, "", "", cookies); result.Code != 403 {
		t.Fatalf("strategy secret copy without CSRF: %d", result.Code)
	}
	if result := request("POST", copyPath, "https://other.example", csrf, "", cookies); result.Code != 403 {
		t.Fatalf("cross-origin strategy secret copy: %d", result.Code)
	}
	copied := request("POST", copyPath, origin, csrf, "", cookies)
	var payload map[string]string
	if err := json.NewDecoder(copied.Body).Decode(&payload); err != nil || copied.Code != 200 ||
		copied.Header().Get("Cache-Control") != "no-store" || payload["secret"] != "public-test-fixture-with-32-characters" {
		t.Fatalf("authenticated strategy Secret response did not verify: %d, %v", copied.Code, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM console_audit WHERE actor='owner' AND operation='strategy_secret_read' AND target='audit-test'").Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("Secret read audit count=%d, error=%v", audited, err)
	}
	if result := request("POST", "/console-api/logout", origin, csrf, "", cookies); result.Code != 204 {
		t.Fatalf("logout: %d %s", result.Code, result.Body)
	}
	if result := request("GET", "/api/v1/accounts", "", "", "", cookies); result.Code != 401 {
		t.Fatalf("revoked session: %d", result.Code)
	}
}

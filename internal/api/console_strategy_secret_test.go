package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"trading-gateway/internal/security"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func TestConsoleStrategySecretLifecycle(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "strategy-secret.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewVault("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	admin := http.NewServeMux()
	Register(admin, db, "fixture-token", vault, nil, nil, nil)
	console := Console(admin, db, "fixture-token", nil, vault)
	withoutVault := Console(admin, db, "fixture-token", nil, nil)
	const original = "fixture-original-webhook-secret-32"
	const rotated = "fixture-rotated-webhook-secret-32"
	seed := map[string]webhook.Strategy{
		"legacy": {Secret: original, Bindings: []webhook.Binding{{ID: "binding", Account: "test", Market: "spot"}}},
		"seeded": {Secret: original, Bindings: []webhook.Binding{{ID: "binding", Account: "test", Market: "spot"}}},
	}
	if err := webhook.Seed(ctx, db, seed, nil); err != nil {
		t.Fatal(err)
	}
	request := func(handler http.Handler, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:8081"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("X-Gateway-Console", "1")
		req.Header.Set("Authorization", "Bearer fixture-token")
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: expected %d, got %d", method, path, want, res.Code)
		}
		return res
	}
	copyPath := func(id string) string { return "/console-api/strategies/" + id + "/copy-secret" }
	assertSecret := func(res *httptest.ResponseRecorder, secret string) {
		t.Helper()
		var result map[string]string
		if err := json.NewDecoder(res.Body).Decode(&result); err != nil || result["secret"] != secret || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected the saved Secret in a no-store response: %v", err)
		}
	}
	path := copyPath("legacy")
	request(admin, "POST", path, "", 404)
	request(console, "GET", path, "", 405)
	request(withoutVault, "POST", path, "", 503)
	request(console, "POST", path, "", 409)
	request(console, "POST", path, `{"secret":"`+rotated+`"}`, 422)
	request(console, "POST", path, "", 409)
	assertSecret(request(console, "POST", path, `{"secret":"`+original+`"}`, 200), original)
	var encrypted, digest []byte
	if err := db.QueryRow(`SELECT encrypted_webhook_secret,secret_digest FROM strategies WHERE id='legacy'`).Scan(&encrypted, &digest); err != nil {
		t.Fatal(err)
	}
	goldenDigest := sha256.Sum256([]byte(original))
	if len(encrypted) == 0 || bytes.Contains(encrypted, []byte(original)) || !bytes.Equal(digest, goldenDigest[:]) {
		t.Fatal("expected ciphertext and an unchanged digest after restoring the original")
	}
	if _, err := vault.OpenStrategySecret("seeded", encrypted); err == nil {
		t.Fatal("strategy ciphertext was accepted under another strategy ID")
	}
	const bindings = `,"bindings":[{"ID":"binding","Account":"test","Market":"spot"}]}`
	request(console, "PUT", "/api/v1/strategies/legacy", `{"enabled":false`+bindings, 200)
	assertSecret(request(console, "POST", path, "", 200), original)
	request(console, "PUT", "/api/v1/strategies/legacy", `{"enabled":false,"secret":"`+rotated+`"`+bindings, 200)
	if err := webhook.Seed(ctx, db, seed, vault); err != nil {
		t.Fatal(err)
	}
	assertSecret(request(console, "POST", path, "", 200), rotated)
	assertSecret(request(console, "POST", copyPath("seeded"), "", 200), original)
	list := request(console, "GET", "/api/v1/strategies", "", 200).Body.String()
	if strings.Contains(list, original) || strings.Contains(list, rotated) || strings.Contains(list, `"encrypted_webhook_secret"`) {
		t.Fatal("strategy list disclosed secret material")
	}
	if _, err := db.Exec(`UPDATE strategies SET secret_digest=? WHERE id='legacy'`, goldenDigest[:]); err != nil {
		t.Fatal(err)
	}
	request(console, "POST", path, "", 409) // Never expose the obsolete copy after a digest-only rotation.
}

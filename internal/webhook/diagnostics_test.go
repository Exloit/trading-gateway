package webhook

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebhookRejectionDiagnosticsRedactUntrustedValues(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	handler := &notificationReceiver{now: time.Now}
	for _, test := range []struct {
		body, reason, field string
	}{
		{`{"secret":"credential-fixture","timestamp":"{{timenow}}"}`, "invalid_timestamp", "timestamp"},
		{`{"secret":"credential-fixture","signal_id":"payload-fixture"}`, "unknown_field", "signal_id"},
		{`{"secret":"credential-fixture","private-fixture":"payload-fixture"}`, "unknown_field", ""},
		{`{"secret":"credential-fixture"} {}`, "extra_json_value", ""},
	} {
		logs.Reset()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/notify/private-route", strings.NewReader(test.body))
		r.SetPathValue("channel_id", "private-route")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unexpected response: %d", w.Code)
		}
		var entry map[string]any
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		if entry["reason"] != test.reason || (test.field != "" && entry["field"] != test.field) {
			t.Fatalf("unexpected diagnostic: %s", logs.String())
		}
		if entry["request_id"] != w.Header().Get("X-Request-ID") || w.Header().Get("X-Request-ID") == "" {
			t.Fatal("missing request correlation")
		}
		for _, private := range []string{"credential-fixture", "payload-fixture", "private-fixture", "private-route", "{{timenow}}"} {
			if strings.Contains(logs.String(), private) {
				t.Fatal("log contains untrusted value")
			}
		}
	}
}

package webhook

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRequestLogPreservesMalformedAndTruncatedBodies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "requests")
	log := NewRequestLog(dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer log.Close()
	for _, body := range [][]byte{
		[]byte("{\"secret\":\"fixture\nbody\"}"),
		{0xff, 0xfe},
		bytes.Repeat([]byte("x"), maxBody+10),
	} {
		handler := log.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			read, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(read, body) {
				t.Fatal("downstream handler did not receive the original body")
			}
			w.Header().Set("X-Request-ID", "fixture-id")
			w.WriteHeader(http.StatusBadRequest)
		}))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notify/fixture", bytes.NewReader(body))
		req.Header.Set("Authorization", "private-header")
		req.Header.Set("Cookie", "private-cookie")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, req)
		if reply.Code != 400 {
			t.Fatalf("status %d", reply.Code)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("log files: %v %v", files, err)
	}
	info, err := files[0].Info()
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("insecure log permissions")
	}
	raw, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("private-header")) || bytes.Contains(raw, []byte("private-cookie")) {
		t.Fatal("unexpected sensitive headers")
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("records: %d", len(lines))
	}
	for i, line := range lines {
		var record requestRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.RequestID != "fixture-id" || record.Status != 400 {
			t.Fatal("incorrect metadata")
		}
		switch i {
		case 0:
			if record.Body != "{\"secret\":\"fixture\nbody\"}" || record.Truncated {
				t.Fatal("incorrect malformed body")
			}
		case 1:
			if record.BodyBase64 != base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe}) {
				t.Fatal("incorrect raw bytes")
			}
		case 2:
			if len(record.Body) != maxBody || !record.Truncated {
				t.Fatal("incorrect truncation")
			}
		}
	}
	old := filepath.Join(dir, "webhook-obsolete.jsonl")
	if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(old, now.Add(-8*24*time.Hour), now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	log.Prune(now)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expired log retained: %v", err)
	}
}

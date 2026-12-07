package webhook

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	requestLogRetention = 7 * 24 * time.Hour
	requestLogSegment   = 10 << 20
	requestLogCapacity  = 100 << 20
)

type requestRecord struct {
	RequestID     string    `json:"request_id"`
	ReceivedAt    time.Time `json:"received_at"`
	Method        string    `json:"method"`
	Path          string    `json:"path"`
	ContentType   string    `json:"content_type,omitempty"`
	ContentLength int64     `json:"content_length"`
	Status        int       `json:"status"`
	DurationMS    int64     `json:"duration_ms"`
	Body          string    `json:"body"`
	BodyBase64    string    `json:"body_base64,omitempty"`
	Truncated     bool      `json:"body_truncated,omitempty"`
	ReadFailed    bool      `json:"body_read_failed,omitempty"`
}

type RequestLog struct {
	dir     string
	logger  *slog.Logger
	mu      sync.Mutex
	file    *os.File
	size    int64
	day     string
	lastErr time.Time
}

func NewRequestLog(dir string, logger *slog.Logger) *RequestLog {
	return &RequestLog{dir: dir, logger: logger}
}

type requestLogResponse struct {
	http.ResponseWriter
	status int
}

func (w *requestLogResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *requestLogResponse) Write(payload []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(payload)
}

type requestReplay struct {
	io.Reader
	io.Closer
}

type requestReadError struct{ error }

func (e requestReadError) Read([]byte) (int, error) { return 0, e.error }

// Wrap records the original bytes, including malformed JSON, before any decoding.
func (l *RequestLog) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now().UTC()
		original := r.Body
		captured, readErr := io.ReadAll(io.LimitReader(original, maxBody+1))
		var remainder io.Reader = original
		if readErr != nil {
			remainder = requestReadError{readErr}
		}
		r.Body = requestReplay{io.MultiReader(bytes.NewReader(captured), remainder), original}
		response := &requestLogResponse{ResponseWriter: w}
		next.ServeHTTP(response, r)

		record := requestRecord{
			RequestID: w.Header().Get("X-Request-ID"), ReceivedAt: started,
			Method: r.Method, Path: r.URL.EscapedPath(), ContentType: r.Header.Get("Content-Type"),
			ContentLength: r.ContentLength, Status: response.status, DurationMS: time.Since(started).Milliseconds(),
			Truncated: len(captured) > maxBody, ReadFailed: readErr != nil,
		}
		if record.Truncated {
			captured = captured[:maxBody]
		}
		if utf8.Valid(captured) {
			record.Body = string(captured)
		} else {
			record.BodyBase64 = base64.StdEncoding.EncodeToString(captured)
		}
		l.write(record)
	})
}

func (l *RequestLog) write(record requestRecord) {
	raw, err := json.Marshal(record)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now().UTC()
	day := now.Format("2006-01-02")
	if l.file == nil || l.size+int64(len(raw)) > requestLogSegment || l.day != day {
		l.close()
		if err := os.MkdirAll(l.dir, 0700); err != nil {
			l.report(now, err)
			return
		}
		info, err := os.Lstat(l.dir)
		if err != nil {
			l.report(now, err)
			return
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			l.report(now, errors.New("webhook request log directory must be private"))
			return
		}
		if err := l.prune(now, requestLogCapacity-requestLogSegment); err != nil {
			l.report(now, err)
			return
		}
		file, err := os.CreateTemp(l.dir, "webhook-"+day+"-*.jsonl")
		if err != nil {
			l.report(now, err)
			return
		}
		l.file, l.day, l.size = file, day, 0
	}
	n, err := l.file.Write(raw)
	l.size += int64(n)
	if err != nil {
		l.report(now, err)
		l.close()
	}
}

func (l *RequestLog) report(now time.Time, err error) {
	if now.Sub(l.lastErr) >= time.Minute {
		l.lastErr = now
		l.logger.Error("webhook request log unavailable", "error", err)
	}
}

func (l *RequestLog) Prune(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil && l.day != now.UTC().Format("2006-01-02") {
		l.close()
	}
	if err := l.prune(now, requestLogCapacity); err != nil && !os.IsNotExist(err) {
		l.report(now, err)
	}
}

func (l *RequestLog) prune(now time.Time, capacity int64) error {
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	var total int64
	files := []os.FileInfo{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "webhook-") || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		files = append(files, info)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, file := range files {
		path := filepath.Join(l.dir, file.Name())
		if l.file != nil && path == l.file.Name() {
			continue
		}
		bucketStart := file.ModTime()
		if name := strings.TrimPrefix(file.Name(), "webhook-"); len(name) >= len(time.DateOnly) {
			if date, err := time.Parse(time.DateOnly, name[:len(time.DateOnly)]); err == nil {
				bucketStart = date
			}
		}
		if now.Sub(bucketStart) >= requestLogRetention || total > capacity {
			if err := os.Remove(path); err != nil {
				return err
			}
			total -= file.Size()
		}
	}
	return nil
}

func (l *RequestLog) close() {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

func (l *RequestLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.close()
}

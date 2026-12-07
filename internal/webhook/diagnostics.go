package webhook

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type webhookDiagnostic struct {
	request *http.Request
	id      string
	kind    string
	route   string
}

func startDiagnostic(w http.ResponseWriter, r *http.Request, kind string) webhookDiagnostic {
	id := rand.Text()
	w.Header().Set("X-Request-ID", id)
	return webhookDiagnostic{request: r, id: id, kind: kind}
}

func (d webhookDiagnostic) reject(w http.ResponseWriter, status int, code, reason, field string, offset int64) {
	media, _, _ := mime.ParseMediaType(d.request.Header.Get("Content-Type"))
	switch media {
	case "application/json", "text/plain", "":
	default:
		media = "other"
	}
	fields := []slog.Attr{
		slog.String("request_id", d.id), slog.String("endpoint", d.kind),
		slog.Int("status", status), slog.String("code", code), slog.String("reason", reason),
		slog.String("content_type", media), slog.Int64("content_length", d.request.ContentLength),
	}
	if d.route != "" {
		fields = append(fields, slog.String("route", d.route))
	}
	if field != "" {
		fields = append(fields, slog.String("field", field))
	}
	if offset > 0 {
		fields = append(fields, slog.Int64("json_offset", offset))
	}
	slog.LogAttrs(d.request.Context(), slog.LevelWarn, "webhook rejected", fields...)
	respond(w, status, code)
}

func (d webhookDiagnostic) rejectJSON(w http.ResponseWriter, err error, offset int64) {
	var tooLarge *http.MaxBytesError
	var syntax *json.SyntaxError
	var wrongType *json.UnmarshalTypeError
	var timestamp *time.ParseError
	switch {
	case errors.As(err, &tooLarge):
		d.reject(w, http.StatusRequestEntityTooLarge, "body_too_large", "body_limit_exceeded", "", 0)
	case err == nil:
		d.reject(w, http.StatusBadRequest, "invalid_json", "extra_json_value", "", offset)
	case errors.Is(err, io.EOF):
		d.reject(w, http.StatusBadRequest, "invalid_json", "empty_body", "", 0)
	case errors.Is(err, io.ErrUnexpectedEOF):
		d.reject(w, http.StatusBadRequest, "invalid_json", "truncated_json", "", offset)
	case errors.As(err, &syntax):
		d.reject(w, http.StatusBadRequest, "invalid_json", "json_syntax", "", syntax.Offset)
	case errors.As(err, &wrongType):
		d.reject(w, http.StatusBadRequest, "invalid_json", "wrong_field_type", safeField(wrongType.Field), wrongType.Offset)
	case errors.As(err, &timestamp):
		d.reject(w, http.StatusBadRequest, "invalid_json", "invalid_timestamp", "timestamp", offset)
	default:
		if unknown, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			field, _ := strconv.Unquote(unknown)
			d.reject(w, http.StatusBadRequest, "invalid_json", "unknown_field", safeField(field), 0)
			return
		}
		d.reject(w, http.StatusBadRequest, "invalid_json", "decode_error", "", offset)
	}
}

func safeField(field string) string {
	switch field {
	case "secret", "timestamp", "alert_id", "title", "message", "symbol", "source_name",
		"signal_id", "action", "order_type", "quantity", "quantity_percent", "price",
		"order_id", "reason", "source_ticker", "trigger_price":
		return field
	default:
		return ""
	}
}

func timestampIssue(timestamp, now time.Time, window time.Duration) string {
	switch {
	case timestamp.IsZero():
		return "missing_timestamp"
	case now.Sub(timestamp) > window:
		return "expired_timestamp"
	case timestamp.Sub(now) > 30*time.Second:
		return "future_timestamp"
	default:
		return ""
	}
}

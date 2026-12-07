package webhook

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const notificationPrefix = "notify:"

type notification struct {
	ID         string    `json:"alert_id,omitempty"`
	Title      string    `json:"title"`
	Symbol     string    `json:"symbol,omitempty"`
	SourceName string    `json:"source_name,omitempty"`
	Message    string    `json:"message"`
	Timestamp  time.Time `json:"timestamp"`
}

type notificationReceiver struct {
	db       *sql.DB
	channels map[string][32]byte
	window   time.Duration
	now      func() time.Time
	limiter  receiver
}

// NewNotifications ensures notification credentials are distinct from persisted trading credentials.
func NewNotifications(ctx context.Context, db *sql.DB, channels map[string][32]byte, window time.Duration, now func() time.Time) (http.Handler, error) {
	for _, digest := range channels {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM strategies WHERE secret_digest=?)", digest[:]).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, errors.New("notification secret matches an existing trading strategy")
		}
	}
	return &notificationReceiver{db: db, channels: channels, window: window, now: now,
		limiter: receiver{rates: make(map[string]rate)}}, nil
}

func (h *notificationReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	diagnostic := startDiagnostic(w, r, "notification")
	channel := r.PathValue("channel_id")
	expected, exists := h.channels[channel]
	if exists {
		diagnostic.route = channel
	}
	var body struct {
		Secret string `json:"secret"`
		notification
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		diagnostic.rejectJSON(w, err, decoder.InputOffset())
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		diagnostic.rejectJSON(w, err, decoder.InputOffset())
		return
	}
	supplied := sha256.Sum256([]byte(body.Secret))
	if subtle.ConstantTimeCompare(supplied[:], expected[:]) != 1 || !exists {
		diagnostic.reject(w, http.StatusUnauthorized, "unauthorized", "authentication_failed", "", 0)
		return
	}
	now := h.now().UTC()
	if !h.limiter.allow(channel, now) {
		w.Header().Set("Retry-After", "60")
		diagnostic.reject(w, http.StatusTooManyRequests, "rate_limited", "route_rate_limit", "", 0)
		return
	}
	n := body.notification
	n.Title, n.Message, n.SourceName = strings.TrimSpace(n.Title), strings.TrimSpace(n.Message), strings.TrimSpace(n.SourceName)
	if reason := timestampIssue(n.Timestamp, now, h.window); reason != "" {
		diagnostic.reject(w, http.StatusUnprocessableEntity, "invalid_notification", reason, "timestamp", 0)
		return
	}
	field := ""
	switch {
	case n.Title == "" || len(n.Title) > 240:
		field = "title"
	case n.Message == "" || len(n.Message) > 2000:
		field = "message"
	case len(n.SourceName) > 240:
		field = "source_name"
	case n.Symbol != "" && !sourceTickerPattern.MatchString(n.Symbol):
		field = "symbol"
	case n.ID != "" && !identifier.MatchString(n.ID):
		field = "alert_id"
	}
	if field != "" {
		diagnostic.reject(w, http.StatusUnprocessableEntity, "invalid_notification", "invalid_field", field, 0)
		return
	}
	n.Timestamp = n.Timestamp.UTC()
	duplicate, err := h.persist(r.Context(), channel, n, now)
	if err != nil {
		diagnostic.reject(w, http.StatusServiceUnavailable, "storage_unavailable", "alert_store_failed", "", 0)
		return
	}
	if duplicate {
		respond(w, http.StatusOK, "duplicate")
		return
	}
	respond(w, http.StatusAccepted, "accepted")
}

func (h *notificationReceiver) persist(ctx context.Context, channel string, n notification, now time.Time) (bool, error) {
	payload, err := json.Marshal(n)
	if err != nil {
		return false, err
	}
	id := n.ID
	if id == "" {
		hash := sha256.Sum256(payload)
		id = hex.EncodeToString(hash[:])
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var alertID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO webhook_alerts (strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
 VALUES (?,?,?,?,?) ON CONFLICT(strategy_id,signal_id) DO NOTHING RETURNING id`,
		notificationPrefix+channel, id, string(payload), now.UnixMilli(), n.Timestamp.Add(h.window).UnixMilli()).Scan(&alertID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO feishu_outbox (alert_id) VALUES (?)", alertID); err != nil {
		return false, err
	}
	return false, tx.Commit()
}

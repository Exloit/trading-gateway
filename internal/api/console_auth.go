package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"trading-gateway/internal/security"
)

const consoleCookie = "__Host-tg-console"
const sessionDuration = 8 * time.Hour

var consoleUsername = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

type consoleActorKey struct{}

type consoleAuth struct {
	db     *sql.DB
	origin string
	host   string
	dummy  []byte
	mu     sync.Mutex
	window time.Time
	total  int
	logins map[string]int
	hashes chan struct{}
}

func WebConsole(admin http.Handler, db *sql.DB, token string, channels map[string][32]byte, vault *security.Vault, origin string, recovery ...*OrderRecovery) (http.Handler, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || origin != "https://"+u.Host || token == "" {
		return nil, errors.New("console origin must be an HTTPS origin and admin token must be set")
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("unused console password hash"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	auth := &consoleAuth{db: db, origin: origin, host: u.Host, dummy: dummy, logins: make(map[string]int), hashes: make(chan struct{}, 2)}
	var orders *OrderRecovery
	if len(recovery) > 0 {
		orders = recovery[0]
	}
	return consoleHandler(admin, db, token, channels, vault, auth, orders), nil
}

func InitConsoleAdmin(ctx context.Context, db *sql.DB, username, password string) error {
	hash, err := consolePassword(username, password)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO console_admins(username,password_hash)
SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM console_admins)`, username, hash)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("a console administrator already exists")
	}
	return nil
}

func consolePassword(username, password string) ([]byte, error) {
	if !consoleUsername.MatchString(username) || len(password) < 12 || len(password) > 72 {
		return nil, errors.New("use a valid lowercase username and a password of 12–72 bytes")
	}
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

func consoleCSRF(value string) string {
	hash := sha256.Sum256([]byte("console csrf:" + value))
	return hex.EncodeToString(hash[:])
}

func consoleError(w http.ResponseWriter, status int, code string) {
	output(w, status, map[string]string{"code": code})
}

func consoleInput(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(any)) != io.EOF {
		consoleError(w, http.StatusBadRequest, "invalid_json")
		return false
	}
	return true
}

func (a *consoleAuth) allowLogin(username, ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if now.After(a.window) {
		a.window = now.Add(time.Minute)
		a.total = 0
		clear(a.logins)
	}
	userKey, ipKey := "user:"+username, "ip:"+ip
	if a.total >= 30 || a.logins[userKey] >= 6 || a.logins[ipKey] >= 10 {
		return false
	}
	a.total++
	a.logins[userKey]++
	a.logins[ipKey]++
	return true
}

func (a *consoleAuth) login(w http.ResponseWriter, r *http.Request) {
	var input struct{ Username, Password string }
	if !consoleInput(w, r, &input) {
		return
	}
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !consoleUsername.MatchString(username) || len(input.Password) > 72 {
		consoleError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	if real := net.ParseIP(r.Header.Get("X-Real-IP")); real != nil {
		peer = real.String()
	}
	if !a.allowLogin(username, peer) {
		w.Header().Set("Retry-After", "60")
		consoleError(w, http.StatusTooManyRequests, "login_rate_limited")
		return
	}
	select {
	case a.hashes <- struct{}{}:
		defer func() { <-a.hashes }()
	default:
		consoleError(w, http.StatusTooManyRequests, "login_busy")
		return
	}
	ctx := r.Context()
	hash := a.dummy
	var enabled bool
	err := a.db.QueryRowContext(ctx, "SELECT password_hash,enabled FROM console_admins WHERE username=?", username).Scan(&hash, &enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		unavailable(w)
		return
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) != nil || !enabled {
		consoleError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	value := hex.EncodeToString(randBytes())
	digest := sha256.Sum256([]byte(value))
	now := time.Now()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM console_sessions WHERE expires_at<=?", now.Unix()); err != nil {
		unavailable(w)
		return
	}
	// Recheck that the account remained active and its password did not change during verification.
	result, err := tx.ExecContext(ctx, `INSERT INTO console_sessions(digest,username,expires_at)
SELECT ?,username,? FROM console_admins WHERE username=? AND enabled=1 AND password_hash=?`,
		digest[:], now.Add(sessionDuration).Unix(), username, hash)
	if err != nil {
		unavailable(w)
		return
	}
	n, err := result.RowsAffected()
	if err != nil || tx.Commit() != nil {
		unavailable(w)
		return
	}
	if n != 1 {
		consoleError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	http.SetCookie(w, consoleSessionCookie(value, int(sessionDuration.Seconds())))
	output(w, http.StatusOK, map[string]string{"username": username, "csrf": consoleCSRF(value)})
}

func randBytes() []byte {
	value := make([]byte, 32)
	rand.Read(value)
	return value
}

func consoleSessionCookie(value string, ttl int) *http.Cookie {
	return &http.Cookie{Name: consoleCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: ttl}
}

func (a *consoleAuth) serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	mutating := r.Method != http.MethodGet && r.Method != http.MethodHead
	if mutating && r.Header.Get("Origin") != a.origin {
		consoleError(w, http.StatusForbidden, "invalid_origin")
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/console-api/login" {
		a.login(w, r)
		return
	}
	cookie, err := r.Cookie(consoleCookie)
	if err != nil || len(cookie.Value) != 64 {
		consoleError(w, http.StatusUnauthorized, "login_required")
		return
	}
	digest := sha256.Sum256([]byte(cookie.Value))
	var username string
	err = a.db.QueryRowContext(r.Context(), `SELECT s.username FROM console_sessions s
JOIN console_admins u ON u.username=s.username WHERE s.digest=? AND s.expires_at>? AND u.enabled=1`,
		digest[:], time.Now().Unix()).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		consoleError(w, http.StatusUnauthorized, "login_required")
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	csrf := consoleCSRF(cookie.Value)
	if mutating && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) != 1 {
		consoleError(w, http.StatusForbidden, "invalid_csrf")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/console-api/session":
		output(w, http.StatusOK, map[string]string{"username": username, "csrf": csrf})
	case r.Method == http.MethodPost && r.URL.Path == "/console-api/logout":
		if _, err := a.db.ExecContext(r.Context(), "DELETE FROM console_sessions WHERE digest=?", digest[:]); err != nil {
			unavailable(w)
			return
		}
		http.SetCookie(w, consoleSessionCookie("", -1))
		w.WriteHeader(http.StatusNoContent)
	default:
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), consoleActorKey{}, username)))
	}
}

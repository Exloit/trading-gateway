package api

import (
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strconv"

	"trading-gateway/internal/security"
)

//go:embed console/*
var consoleAssets embed.FS

// Console is intended for a separate opt-in IPv4 loopback listener.
func Console(admin http.Handler, db *sql.DB, token string, channels map[string][32]byte, vault *security.Vault) http.Handler {
	return consoleHandler(admin, db, token, channels, vault, nil, nil)
}

func consoleHandler(admin http.Handler, db *sql.DB, token string, channels map[string][32]byte, vault *security.Vault, auth *consoleAuth, recovery *OrderRecovery) http.Handler {
	assets, err := fs.Sub(consoleAssets, "console")
	if err != nil {
		panic(err)
	}
	static := http.FileServerFS(assets)
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /console.js", static)
	mux.Handle("GET /console.css", static)
	if auth != nil {
		auth.register(mux)
		if recovery != nil {
			recovery.register(mux)
		}
	}

	forward := func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+token)
		admin.ServeHTTP(w, r)
	}
	mux.HandleFunc("GET /api/v1/accounts", forward)
	mux.HandleFunc("PATCH /api/v1/accounts/{id}/status", forward)
	mux.HandleFunc("GET /api/v1/strategies", forward)
	mux.HandleFunc("POST /api/v1/strategies", forward)
	mux.HandleFunc("PUT /api/v1/strategies/{id}", forward)
	mux.HandleFunc("POST /console-api/strategies/{id}/copy-secret", copyStrategySecret(db, vault))
	mux.HandleFunc("GET /console-api/local-accounts", list(db, `SELECT rowid,id,id,'local','simulation','',0,1,'',''
FROM simulated_accounts WHERE rowid > ? ORDER BY rowid LIMIT ?`, scanAccount))
	mux.HandleFunc("GET /console-api/exchange-positions", forward)
	mux.HandleFunc("GET /console-api/overview", consoleOverview(db, channels))
	mux.HandleFunc("GET /console-api/signals", consoleSignals(db))
	mux.HandleFunc("GET /console-api/signals/{id}", consoleTrace(db, recovery))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		peer, _, peerErr := net.SplitHostPort(r.RemoteAddr)
		host, port, hostErr := net.SplitHostPort(r.Host)
		portNumber, portErr := strconv.ParseUint(port, 10, 16)
		origin := r.Header.Get("Origin")
		validHost := hostErr == nil && host == "127.0.0.1" && portErr == nil && portNumber != 0
		expectedOrigin := "http://" + r.Host
		if auth != nil {
			validHost = r.Host == auth.host && r.Header.Get("X-Forwarded-Proto") == "https"
			expectedOrigin = auth.origin
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		if token == "" || peerErr != nil || !net.ParseIP(peer).IsLoopback() ||
			!validHost ||
			(origin != "" && origin != expectedOrigin) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/", "/console.js", "/console.css":
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				mux.ServeHTTP(w, r)
				return
			}
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		default:
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("X-Gateway-Console") != "1" {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodGet && r.URL.Path == "/console-api/mode" {
			output(w, http.StatusOK, map[string]bool{"login_required": auth != nil, "order_recovery": auth != nil && recovery != nil})
			return
		}
		if auth != nil {
			auth.serve(w, r, mux)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func consoleOverview(db *sql.DB, channels map[string][32]byte) http.HandlerFunc {
	names := make([]string, 0, len(channels))
	for name := range channels {
		names = append(names, name)
	}
	sort.Strings(names)
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var paused string
		if err := db.QueryRowContext(ctx, "SELECT COALESCE((SELECT value FROM settings WHERE key='paused'),'false')").Scan(&paused); err != nil {
			unavailable(w)
			return
		}
		rows, err := db.QueryContext(ctx, `SELECT COALESCE(a.environment,CASE WHEN s.id IS NOT NULL THEN 'simulation' ELSE 'unknown' END), t.status, COUNT(*)
FROM execution_tasks t LEFT JOIN exchange_accounts a ON a.id=t.account_id
LEFT JOIN simulated_accounts s ON s.id=t.account_id
WHERE t.status IN ('pending','processing','reconciling') OR
(t.status IN ('failed','expired','rejected') AND t.alert_id IN
(SELECT id FROM webhook_alerts WHERE received_at_ms >= unixepoch('now','-1 day')*1000))
GROUP BY 1,2`)
		if err != nil {
			unavailable(w)
			return
		}
		defer rows.Close()
		counts := map[string]map[string]int{}
		for rows.Next() {
			var environment, status string
			var count int
			if err := rows.Scan(&environment, &status, &count); err != nil {
				unavailable(w)
				return
			}
			if counts[environment] == nil {
				counts[environment] = map[string]int{}
			}
			counts[environment][status] = count
		}
		if rows.Err() != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]any{"status": "ok", "paused": paused == "true", "tasks": counts, "channels": names})
	}
}

func consoleSignals(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := r.URL.Query()
		before, since := int64(0), int64(0)
		for name, dst := range map[string]*int64{"before": &before, "since": &since} {
			if value := params.Get(name); value != "" {
				var err error
				*dst, err = strconv.ParseInt(value, 10, 64)
				if err != nil || *dst < 0 {
					output(w, http.StatusBadRequest, map[string]string{"code": "invalid_filter"})
					return
				}
			}
		}
		rows, err := db.QueryContext(r.Context(), `SELECT a.id,a.strategy_id,a.signal_id,a.payload,a.received_at_ms,a.expires_at_ms
FROM webhook_alerts a WHERE (?=0 OR a.id<?) AND a.received_at_ms>=?
AND (?='' OR a.strategy_id=?) AND (?='' OR upper(json_extract(a.payload,'$.symbol'))=upper(?))
AND CASE ? WHEN 'notify' THEN a.strategy_id LIKE 'notify:%' WHEN 'trade' THEN a.strategy_id NOT LIKE 'notify:%' ELSE 1 END
ORDER BY a.id DESC LIMIT 50`, before, before, since, params.Get("strategy"), params.Get("strategy"), params.Get("symbol"), params.Get("symbol"), params.Get("kind"))
		if err != nil {
			unavailable(w)
			return
		}
		defer rows.Close()
		items := []alert{}
		for rows.Next() {
			item, err := scanAlert(rows)
			if err != nil {
				unavailable(w)
				return
			}
			items = append(items, item)
		}
		if rows.Err() != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]any{"items": items})
	}
}

func consoleTrace(db *sql.DB, recovery *OrderRecovery) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_id"})
			return
		}
		var trace string
		err = db.QueryRowContext(r.Context(), `SELECT json_object(
  'id',a.id,'strategy_id',a.strategy_id,'signal_id',a.signal_id,'received_at_ms',a.received_at_ms,'payload',json(a.payload),
  'notification',json(CASE WHEN f.alert_id IS NOT NULL THEN json_object(
    'attempts',f.attempts,'sent_at_ms',f.sent_at_ms,'status',CASE
      WHEN f.sent_at_ms IS NOT NULL THEN 'sent'
      WHEN f.attempts>=5 AND f.available_at_ms<=unixepoch()*1000 THEN 'failed'
      ELSE 'pending' END) END),
  'tasks',json((SELECT json_group_array(json_object(
    'id',t.id,'parent_task_id',t.reversal_parent_id,'account_id',t.account_id,'environment',coalesce(e.environment,CASE WHEN s.id IS NOT NULL THEN 'simulation' END),'market',t.market,
    'status',t.status,'error_code',t.error_code,'order_status',coalesce(i.status,o.status),
    'order_id',coalesce(nullif(i.exchange_order_id,''),o.client_order_id),
    'client_order_id',coalesce(i.client_order_id,o.client_order_id),
    'filled_quantity',coalesce(i.filled_quantity,o.filled_quantity),'average_price',coalesce(i.average_price,o.average_price)))
    FROM execution_tasks t LEFT JOIN exchange_accounts e ON e.id=t.account_id
    LEFT JOIN simulated_accounts s ON s.id=t.account_id
    LEFT JOIN execution_intents i ON i.task_id=t.id LEFT JOIN orders o ON o.task_id=t.id
    WHERE t.alert_id=a.id)))
FROM webhook_alerts a LEFT JOIN feishu_outbox f ON f.alert_id=a.id WHERE a.id=?`, id).Scan(&trace)
		if err == sql.ErrNoRows {
			output(w, http.StatusNotFound, map[string]string{"code": "alert_not_found"})
			return
		}
		if err != nil {
			unavailable(w)
			return
		}
		if recovery == nil {
			output(w, http.StatusOK, json.RawMessage(trace))
			return
		}
		var result struct {
			Strategy string          `json:"strategy_id"`
			SignalID string          `json:"signal_id"`
			At       int64           `json:"received_at_ms"`
			Payload  json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(trace), &result); err != nil {
			unavailable(w)
			return
		}
		original, err := recovery.originalSignalPayload(r, result.Strategy, result.SignalID, result.At, result.Payload)
		if err != nil {
			unavailable(w)
			return
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trace), &fields); err != nil {
			unavailable(w)
			return
		}
		fields["original_payload"], _ = json.Marshal(formattedTradingViewPayload(original))
		output(w, http.StatusOK, fields)
	}
}

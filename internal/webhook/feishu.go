package webhook

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var (
	feishuHook    = regexp.MustCompile(`^/open-apis/bot/v2/hook/[0-9A-Fa-f-]{36}$`)
	hkexShareCode = regexp.MustCompile(`^[0-9]{1,5}$`)
)

type FeishuSender struct {
	db          *sql.DB
	url         string
	client      *http.Client
	symbolNames map[string]string
}

func NewFeishuSender(db *sql.DB, endpoint, names string) (*FeishuSender, error) {
	if endpoint == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "open.feishu.cn" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !feishuHook.MatchString(u.EscapedPath()) {
		return nil, errors.New("invalid TG_FEISHU_WEBHOOK_URL")
	}
	var symbolNames map[string]string
	if names != "" {
		if err := json.Unmarshal([]byte(names), &symbolNames); err != nil || symbolNames == nil {
			return nil, errors.New("invalid TG_FEISHU_SYMBOL_NAMES")
		}
		for ticker, name := range symbolNames {
			if !sourceTickerPattern.MatchString(ticker) || name == "" || len(name) > 240 || strings.ContainsFunc(name, unicode.IsControl) {
				return nil, errors.New("invalid TG_FEISHU_SYMBOL_NAMES entry")
			}
		}
	}
	return &FeishuSender{db: db, url: u.String(), symbolNames: symbolNames, client: &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (f *FeishuSender) Tick(ctx context.Context, now time.Time) error {
	var alertID int64
	err := f.db.QueryRowContext(ctx, `UPDATE feishu_outbox
 SET attempts=attempts+1, available_at_ms=?
 WHERE alert_id=(SELECT alert_id FROM feishu_outbox
   WHERE sent_at_ms IS NULL AND attempts<5 AND available_at_ms<=? ORDER BY alert_id LIMIT 1)
 RETURNING alert_id`, now.Add(time.Minute).UnixMilli(), now.UnixMilli()).Scan(&alertID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var strategy, payload string
	if err := f.db.QueryRowContext(ctx, "SELECT strategy_id,payload FROM webhook_alerts WHERE id=?", alertID).Scan(&strategy, &payload); err != nil {
		return err
	}
	msg, err := f.formatAlert(strategy, payload)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": msg}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not prepare Feishu notification")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return errors.New("Feishu notification transport failed")
	}
	defer resp.Body.Close()
	var result struct {
		Code *int `json:"code"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 ||
		json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&result) != nil || result.Code == nil || *result.Code != 0 {
		return errors.New("Feishu notification rejected")
	}
	_, err = f.db.ExecContext(ctx, "UPDATE feishu_outbox SET sent_at_ms=? WHERE alert_id=?", time.Now().UnixMilli(), alertID)
	return err
}

func (f *FeishuSender) symbolName(ticker, fallback string) string {
	if name := f.symbolNames[ticker]; name != "" {
		return name
	}
	exchange, code, ok := strings.Cut(ticker, ":")
	if !ok || code == "" {
		return fallback
	}
	base, delayed := strings.CutSuffix(exchange, "_DLY")
	if base != "SSE" && base != "SZSE" && base != "HKEX" {
		return fallback
	}
	otherFeed := base
	if !delayed {
		otherFeed += "_DLY"
	}

	digits := ""
	if base == "HKEX" && hkexShareCode.MatchString(code) {
		digits = strings.TrimLeft(code, "0")
	}
	// Prefer aliases on the incoming feed before crossing to the other feed.
	for _, feed := range [2]string{exchange, otherFeed} {
		prefix := feed + ":"
		if feed != exchange {
			if name := f.symbolNames[prefix+code]; name != "" {
				return name
			}
		}
		if digits != "" {
			for alias := digits; len(alias) <= 5; alias = "0" + alias {
				if alias == code {
					continue
				}
				if name := f.symbolNames[prefix+alias]; name != "" {
					return name
				}
			}
		}
	}
	return fallback
}

func (f *FeishuSender) formatAlert(strategy, payload string) (string, error) {
	if channel, ok := strings.CutPrefix(strategy, notificationPrefix); ok {
		var n notification
		if err := json.Unmarshal([]byte(payload), &n); err != nil {
			return "", err
		}
		msg := fmt.Sprintf("TradingView 普通告警\n频道：%s\n%s\n%s\n时间：%s", channel, n.Title, n.Message, n.Timestamp.Format(time.RFC3339))
		if n.Symbol != "" {
			msg += "\n标的：" + n.Symbol
			if name := f.symbolName(n.Symbol, n.SourceName); name != "" {
				msg += "\n品种名称：" + name
			}
		}
		return msg, nil
	}
	var sig signal
	if err := json.Unmarshal([]byte(payload), &sig); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("TradingGateway 已接收信号\n策略：%s\n标的：%s\n操作：%s\n信号：%s\n时间：%s",
		strategy, sig.Symbol, sig.Action, sig.ID, sig.Timestamp.UTC().Format(time.RFC3339))
	if sig.SourceTicker != "" {
		if name := f.symbolName(sig.SourceTicker, sig.SourceName); name != "" {
			msg += "\n股票名称：" + name
		}
		msg += "\n来源代码：" + sig.SourceTicker
	}
	if sig.Reason != "" {
		msg += "\n来源：" + sig.Reason
	}
	if sig.TriggerPrice != "" {
		msg += "\n触发价格：" + sig.TriggerPrice
	}
	return msg, nil
}

// Package okxpositions reads OKX positions and trading wallet balances for display only.
package okxpositions

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

const (
	origin          = "https://www.okx.com"
	positionsPath   = "/api/v5/account/positions?instType=SWAP"
	instrumentsPath = "/api/v5/public/instruments?instType=SWAP"
	balancePath     = "/api/v5/account/balance"
	credentialLimit = 4 << 10
	responseLimit   = 4 << 20
	requestTimeout  = 8 * time.Second
)

// Client is a read-only source for open USDT perpetual positions. A Client
// returned by NewFromFile can be used concurrently.
type Client struct {
	http      *http.Client
	authorize func(*http.Request)
}

func privateCredentialFile(path, systemdDir string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	if info.Mode().Perm()&0o077 == 0 {
		return true
	}
	// systemd can grant its service user access via an ACL. The ACL mask
	// appears as group read in stat even when the owning group is root.
	systemdDir = filepath.Clean(systemdDir)
	if info.Mode().Perm() != 0o440 || !strings.HasPrefix(systemdDir, "/run/credentials/") ||
		filepath.Dir(filepath.Clean(path)) != systemdDir {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0 && stat.Gid == 0
}

// NewFromFile loads the API key, secret, and passphrase in that order from a
// private credential file. It does not make network requests.
func NewFromFile(path string) (*Client, error) {
	systemdDir := os.Getenv("CREDENTIALS_DIRECTORY")
	before, err := os.Lstat(path)
	if err != nil || !privateCredentialFile(path, systemdDir, before) {
		return nil, errors.New("OKX credential file must be a private regular file")
	}
	// Refuse a symlink or a file replaced between Lstat and OpenFile. Nonblocking
	// open avoids getting stuck if a FIFO was substituted in that interval.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("could not open OKX credential file")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !privateCredentialFile(path, systemdDir, info) || !os.SameFile(before, info) {
		return nil, errors.New("OKX credential file must be a private regular file")
	}
	if info.Size() > credentialLimit {
		return nil, errors.New("OKX credential file is too large")
	}
	data, err := io.ReadAll(io.LimitReader(file, credentialLimit+1))
	defer clear(data)
	if err != nil || len(data) > credentialLimit {
		return nil, errors.New("could not read bounded OKX credential file")
	}
	contents := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	lines := bytes.Split(bytes.TrimSuffix(contents, []byte("\n")), []byte("\n"))
	if len(lines) != 3 || !utf8.Valid(contents) {
		return nil, errors.New("OKX credential file must contain three non-empty UTF-8 lines")
	}
	for i, line := range lines {
		line = bytes.Trim(bytes.TrimSuffix(line, []byte("\r")), " \t")
		if len(line) >= 2 && line[0] == '"' && line[len(line)-1] == '"' {
			line = line[1 : len(line)-1]
		} else if len(line) > 0 && (line[0] == '"' || line[len(line)-1] == '"') {
			return nil, errors.New("invalid OKX credential quoting")
		}
		if len(line) == 0 || !bytes.Equal(line, bytes.TrimSpace(line)) || bytes.IndexFunc(line, unicode.IsControl) >= 0 {
			return nil, errors.New("invalid OKX credential line")
		}
		lines[i] = line
	}
	return newClient(string(lines[0]), bytes.Clone(lines[1]), string(lines[2]), false), nil
}

// NewDemo provides only the fixed read endpoints using OKX Demo credentials.
// There is no fallback to a production request.
func NewDemo(key, secret, passphrase string) (*Client, error) {
	for _, value := range []string{key, secret, passphrase} {
		if value == "" || len(value) > credentialLimit || strings.TrimSpace(value) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, errors.New("invalid OKX Demo credentials")
		}
	}
	return newClient(key, []byte(secret), passphrase, true), nil
}

func newClient(key string, secret []byte, passphrase string, simulated bool) *Client {
	// Keep credentials in the signing closure, not printable Client fields.
	authorize := func(req *http.Request) {
		timestamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		mac := hmac.New(sha256.New, secret)
		_, _ = io.WriteString(mac, timestamp+req.Method+req.URL.RequestURI())
		req.Header.Set("OK-ACCESS-KEY", key)
		req.Header.Set("OK-ACCESS-SIGN", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		req.Header.Set("OK-ACCESS-TIMESTAMP", timestamp)
		req.Header.Set("OK-ACCESS-PASSPHRASE", passphrase)
		if simulated {
			req.Header.Set("x-simulated-trading", "1")
		}
	}
	return &Client{authorize: authorize, http: &http.Client{
		Timeout: requestTimeout,
		// A dedicated transport does not consult proxy environment variables.
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:      true,
			MaxIdleConnsPerHost:    2,
			IdleConnTimeout:        30 * time.Second,
			TLSHandshakeTimeout:    5 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// ListPositions returns a complete display snapshot or an error, never partial
// positions. It signs the private positions read but not the public metadata read.
func (c *Client) ListPositions(ctx context.Context) ([]exchange.PositionDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	rows, err := c.get(ctx, positionsPath)
	if err != nil {
		return nil, fmt.Errorf("OKX positions: %w", err)
	}
	openRows := make([]openPosition, 0, len(rows))
	for _, row := range rows {
		fields, ok := decodeObject(row)
		if !ok {
			return nil, errors.New("invalid OKX position row")
		}
		contracts, ok := number(fields.text("pos"))
		if !ok {
			return nil, errors.New("invalid OKX position size")
		}
		if contracts.IsZero() {
			continue
		}
		if fields.text("instType") != "SWAP" || fields.text("instId") == "" {
			return nil, errors.New("invalid OKX position instrument")
		}
		openRows = append(openRows, openPosition{fields: fields, contracts: contracts})
	}
	positions := []exchange.PositionDetail{}
	if len(openRows) == 0 {
		return positions, nil
	}

	rows, err = c.get(ctx, instrumentsPath)
	if err != nil {
		return nil, fmt.Errorf("OKX swap instruments: %w", err)
	}
	markets := make(map[string]object, len(rows))
	for _, row := range rows {
		fields, ok := decodeObject(row)
		id := fields.text("instId")
		if !ok || fields.text("instType") != "SWAP" || id == "" {
			return nil, errors.New("invalid OKX swap instrument")
		}
		if _, duplicate := markets[id]; duplicate {
			return nil, errors.New("duplicate OKX swap instrument")
		}
		markets[id] = fields
	}
	for _, row := range openRows {
		position, err := row.detail(markets[row.fields.text("instId")])
		if err != nil {
			return nil, err
		}
		if position.Symbol != "" {
			positions = append(positions, position)
		}
	}
	slices.SortFunc(positions, func(a, b exchange.PositionDetail) int {
		if order := cmp.Compare(a.Symbol, b.Symbol); order != 0 {
			return order
		}
		return cmp.Compare(a.Side, b.Side)
	})
	for i := 1; i < len(positions); i++ {
		previous, current := positions[i-1], positions[i]
		if previous.Symbol == current.Symbol && (previous.Side == current.Side || previous.Mode != "hedge" || current.Mode != "hedge") {
			return nil, errors.New("duplicate or inconsistent OKX position rows")
		}
	}
	return positions, nil
}

func (c *Client) get(ctx context.Context, path string) ([]json.RawMessage, error) {
	if path != positionsPath && path != instrumentsPath && path != balancePath {
		return nil, errors.New("unsupported OKX endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
	if err != nil {
		return nil, errors.New("could not create request")
	}
	if path == positionsPath || path == balancePath {
		c.authorize(req)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil || len(body) > responseLimit {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not read bounded response")
	}
	fields, ok := decodeObject(body)
	if !ok || fields.text("code") != "0" {
		return nil, errors.New("unsuccessful or invalid API response")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(fields["data"], &rows); err != nil || rows == nil {
		return nil, errors.New("invalid API response data")
	}
	return rows, nil
}

type openPosition struct {
	fields    object
	contracts decimal.Decimal
}

func (p openPosition) detail(market object) (exchange.PositionDetail, error) {
	if market == nil {
		return exchange.PositionDetail{}, errors.New("unrecognized open OKX position instrument")
	}
	id := p.fields.text("instId")
	base, pair, ok := strings.Cut(id, "-")
	quote, swap := strings.CutSuffix(pair, "-SWAP")
	settle, kind := market.text("settleCcy"), market.text("ctType")
	if !ok || !swap || !currency(base) || !currency(quote) || !currency(settle) || (kind != "linear" && kind != "inverse") {
		return exchange.PositionDetail{}, errors.New("invalid OKX swap metadata")
	}
	if quote != "USDT" && settle != "USDT" {
		return exchange.PositionDetail{}, nil
	}
	size, ok := number(market.text("ctVal"))
	if quote != "USDT" || settle != "USDT" || kind != "linear" || market.text("ctValCcy") != base || !ok || !size.IsPositive() {
		return exchange.PositionDetail{}, errors.New("invalid OKX USDT swap contract size or currency")
	}

	side, mode := p.fields.text("posSide"), "hedge"
	switch side {
	case "net":
		side, mode = "long", "one_way"
		if p.contracts.IsNegative() {
			side = "short"
		}
	case "long", "short":
		if p.contracts.IsNegative() {
			return exchange.PositionDetail{}, errors.New("inconsistent OKX hedge position size")
		}
	default:
		return exchange.PositionDetail{}, errors.New("invalid OKX position side")
	}
	margin := p.fields.text("mgnMode")
	if margin != "cross" && margin != "isolated" {
		return exchange.PositionDetail{}, errors.New("invalid OKX position margin mode")
	}
	position := exchange.PositionDetail{
		Symbol: base + "/USDT:USDT", SymbolID: id, Side: side, Mode: mode, MarginMode: margin,
		Quantity: p.contracts.Abs().Mul(size).String(), Sequence: -1,
	}
	for _, field := range []struct {
		key      string
		target   *string
		positive bool
	}{
		{"avgPx", &position.EntryPrice, true}, {"markPx", &position.MarkPrice, true},
		{"upl", &position.UnrealizedPnL, false}, {"lever", &position.Leverage, true},
	} {
		raw, exists := p.fields[field.key]
		if !exists {
			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return exchange.PositionDetail{}, errors.New("invalid OKX optional position value")
		}
		if text == "" {
			continue
		}
		value, ok := number(text)
		if !ok || (field.positive && !value.IsPositive()) {
			return exchange.PositionDetail{}, errors.New("invalid OKX optional position value")
		}
		*field.target = text
	}
	return position, nil
}

func currency(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
	}) == -1
}

func number(text string) (decimal.Decimal, bool) {
	if len(text) > 128 {
		return decimal.Zero, false
	}
	n, err := decimal.NewFromString(text)
	// Bound exponents before multiplication and formatting, even when the input
	// is short enough to encode an enormous number in scientific notation.
	return n, err == nil && n.Exponent() >= -128 && n.Exponent() <= 128
}

type object map[string]json.RawMessage

func (fields object) text(key string) string {
	var text string
	if err := json.Unmarshal(fields[key], &text); err != nil {
		return ""
	}
	return text
}

// decodeObject rejects ambiguous duplicate fields instead of letting the last
// value override earlier fields such as code, instId, or pos.
func decodeObject(raw []byte) (object, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make(object)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, duplicate := fields[key]; duplicate {
			return nil, false
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, false
		}
		fields[key] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	_, err := d.Token()
	return fields, err == io.EOF
}

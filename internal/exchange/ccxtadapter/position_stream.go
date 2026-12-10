package ccxtadapter

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
	"trading-gateway/internal/exchange"
)

// ErrPositionStreamUnsupported denotes an account without a private position stream.
var ErrPositionStreamUnsupported = errors.New("private position stream is unsupported")

const (
	streamPingInterval  = 20 * time.Second
	streamReadTimeout   = 45 * time.Second
	streamWriteTimeout  = 5 * time.Second
	streamRenewInterval = 30 * time.Minute
)

type positionStreamEndpoints struct {
	socket    string
	listenKey string
}

func positionStreamURL(venue, environment string) (positionStreamEndpoints, error) {
	switch venue + "/" + environment {
	case "bybit/live":
		return positionStreamEndpoints{socket: "wss://stream.bybit.com/v5/private"}, nil
	case "bybit/testnet":
		return positionStreamEndpoints{socket: "wss://stream-testnet.bybit.com/v5/private"}, nil
	case "binance/live":
		return positionStreamEndpoints{"wss://fstream.binance.com/private/ws/", "https://fapi.binance.com/fapi/v1/listenKey"}, nil
	case "binance/live_pm":
		return positionStreamEndpoints{"wss://fstream.binance.com/pm/ws/", "https://papi.binance.com/papi/v1/listenKey"}, nil
	case "binance/demo":
		return positionStreamEndpoints{"wss://fstream.binancefuture.com/ws/", "https://demo-fapi.binance.com/fapi/v1/listenKey"}, nil
	default:
		return positionStreamEndpoints{}, ErrPositionStreamUnsupported
	}
}

// WatchPositionChanges runs a single authenticated connection until canceled or disconnected.
// Callbacks are synchronous and must return promptly. A change indicates the need for
// reconciliation. It does not certify the ordering or completeness of a REST snapshot.
func (a *Adapter) WatchPositionChanges(ctx context.Context, state func(bool), changed func(exchange.PositionChange)) error {
	if !a.authenticated || !a.perpetual {
		return ErrPositionStreamUnsupported
	}
	endpoints, err := positionStreamURL(a.venue, a.streamEnvironment)
	if err != nil {
		return err
	}
	if a.venue == "bybit" {
		return watchBybitPositions(ctx, endpoints.socket, a.streamKey, a.streamSecret, state, changed)
	}
	return watchBinancePositions(ctx, endpoints, a.streamKey, state, changed)
}

func dialPositionStream(ctx context.Context, socket string) (*websocket.Conn, error) {
	dialer := websocket.Dialer{HandshakeTimeout: streamWriteTimeout}
	conn, response, err := dialer.DialContext(ctx, socket, nil)
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		// Transport errors can include Binance's listen key in the URL.
		return nil, errors.New("could not connect to private position stream")
	}
	conn.SetReadLimit(4 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(streamReadTimeout))
	return conn, nil
}

type bybitStreamMessage struct {
	Op      string `json:"op"`
	Topic   string `json:"topic"`
	Success bool   `json:"success"`
	Message string `json:"ret_msg"`
	Data    []struct {
		Symbol   string      `json:"symbol"`
		Sequence json.Number `json:"seq"`
	} `json:"data"`
}

func watchBybitPositions(ctx context.Context, socket, key, secret string, state func(bool), changed func(exchange.PositionChange)) error {
	conn, err := dialPositionStream(ctx, socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	expiry := time.Now().Add(10 * time.Second).UnixMilli()
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET/realtime" + strconv.FormatInt(expiry, 10)))
	if err := bybitStreamHandshake(conn, "auth", []any{key, expiry, hex.EncodeToString(mac.Sum(nil))}); err != nil {
		return err
	}
	if err := bybitStreamHandshake(conn, "subscribe", []any{"position.linear", "order.linear", "execution.linear"}); err != nil {
		return err
	}

	state(true)
	defer state(false)
	stopHeartbeat := runStreamHeartbeat(ctx, conn, func() error {
		_ = conn.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		return conn.WriteJSON(map[string]string{"op": "ping"})
	}, nil)
	defer stopHeartbeat()
	for {
		var msg bybitStreamMessage
		if err := conn.ReadJSON(&msg); err != nil {
			return errors.New("Bybit private position stream disconnected")
		}
		switch {
		case msg.Op == "pong" || msg.Op == "ping" && msg.Success && msg.Message == "pong":
			_ = conn.SetReadDeadline(time.Now().Add(streamReadTimeout))
		case msg.Topic == "position.linear", msg.Topic == "order.linear", msg.Topic == "execution.linear":
			for _, change := range bybitPositionChanges(msg) {
				changed(change)
			}
		}
	}
}

func bybitPositionChanges(msg bybitStreamMessage) []exchange.PositionChange {
	if len(msg.Data) == 0 {
		return []exchange.PositionChange{{}}
	}
	bySymbol := make(map[string]exchange.PositionChange, len(msg.Data))
	for _, row := range msg.Data {
		if row.Symbol == "" {
			return []exchange.PositionChange{{}}
		}
		seq, err := row.Sequence.Int64()
		change := exchange.PositionChange{SymbolID: row.Symbol, Sequence: seq, Verified: msg.Topic == "position.linear" && err == nil && seq >= 0}
		if previous, exists := bySymbol[row.Symbol]; exists {
			change.Verified = change.Verified && previous.Verified
			change.Sequence = max(change.Sequence, previous.Sequence)
		}
		bySymbol[row.Symbol] = change
	}
	changes := make([]exchange.PositionChange, 0, len(bySymbol))
	for _, change := range bySymbol {
		changes = append(changes, change)
	}
	return changes
}

func bybitStreamHandshake(conn *websocket.Conn, op string, args []any) error {
	_ = conn.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
	if err := conn.WriteJSON(map[string]any{"op": op, "args": args}); err != nil {
		return errors.New("Bybit private stream handshake failed")
	}
	_ = conn.SetReadDeadline(time.Now().Add(streamWriteTimeout))
	for {
		var msg bybitStreamMessage
		if err := conn.ReadJSON(&msg); err != nil {
			return errors.New("Bybit private stream handshake failed")
		}
		if msg.Op != op {
			continue
		}
		if !msg.Success {
			return errors.New("Bybit private stream handshake rejected")
		}
		_ = conn.SetReadDeadline(time.Now().Add(streamReadTimeout))
		return nil
	}
}

var validListenKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,256}$`)

func binanceListenKey(ctx context.Context, client *http.Client, method, endpoint, apiKey string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return "", errors.New("invalid Binance listen-key request")
	}
	req.Header.Set("X-MBX-APIKEY", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("Binance listen-key request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Binance listen-key request failed with status %d", resp.StatusCode)
	}
	var result struct {
		Key  string `json:"listenKey"`
		Code int    `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result); err != nil || result.Code != 0 {
		return "", errors.New("invalid Binance listen-key response")
	}
	if method == http.MethodPost && !validListenKey.MatchString(result.Key) {
		return "", errors.New("invalid Binance listen key")
	}
	return result.Key, nil
}

func watchBinancePositions(ctx context.Context, endpoints positionStreamEndpoints, key string, state func(bool), changed func(exchange.PositionChange)) error {
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	listenKey, err := binanceListenKey(ctx, client, http.MethodPost, endpoints.listenKey, key)
	if err != nil {
		return err
	}
	conn, err := dialPositionStream(ctx, endpoints.socket+listenKey)
	if err != nil {
		return err
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(streamReadTimeout))
	})

	state(true)
	defer state(false)
	stopHeartbeat := runStreamHeartbeat(ctx, conn, func() error {
		return conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(streamWriteTimeout))
	}, func(ctx context.Context) error {
		got, err := binanceListenKey(ctx, client, http.MethodPut, endpoints.listenKey, key)
		if err == nil && got != "" && got != listenKey {
			return errors.New("Binance listen key changed")
		}
		return err
	})
	defer stopHeartbeat()
	for {
		var msg struct {
			Event string `json:"e"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return errors.New("Binance private position stream disconnected")
		}
		switch msg.Event {
		case "listenKeyExpired", "eventStreamTerminated":
			return errors.New("Binance private position stream expired")
		case "ACCOUNT_UPDATE", "ACCOUNT_CONFIG_UPDATE", "ORDER_TRADE_UPDATE", "TRADE_LITE",
			"CONDITIONAL_ORDER_TRADE_UPDATE", "ALGO_UPDATE", "CONDITIONAL_ORDER_TRIGGER_REJECT",
			"MARGIN_CALL":
			changed(exchange.PositionChange{})
		}
	}
}

func runStreamHeartbeat(parent context.Context, conn *websocket.Conn, ping func() error, renew func(context.Context) error) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pinger := time.NewTicker(streamPingInterval)
		defer pinger.Stop()
		var renewAt <-chan time.Time
		if renew != nil {
			ticker := time.NewTicker(streamRenewInterval)
			defer ticker.Stop()
			renewAt = ticker.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-pinger.C:
				if ping() != nil {
					_ = conn.Close()
					return
				}
			case <-renewAt:
				if renew(ctx) != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

package ccxtadapter

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"trading-gateway/internal/exchange"
)

func TestBybitPositionStreamRequiresSubscriptionBeforeReadiness(t *testing.T) {
	serverErrors := make(chan string, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverErrors <- "upgrade failed"
			return
		}
		defer conn.Close()
		var auth struct {
			Op   string            `json:"op"`
			Args []json.RawMessage `json:"args"`
		}
		if conn.ReadJSON(&auth) != nil || auth.Op != "auth" || len(auth.Args) != 3 {
			serverErrors <- "invalid auth request"
			return
		}
		var key, signature string
		var expiry int64
		_ = json.Unmarshal(auth.Args[0], &key)
		_ = json.Unmarshal(auth.Args[1], &expiry)
		_ = json.Unmarshal(auth.Args[2], &signature)
		mac := hmac.New(sha256.New, []byte("fixture-secret"))
		_, _ = mac.Write([]byte("GET/realtime" + strconv.FormatInt(expiry, 10)))
		if key != "fixture-key" || expiry <= time.Now().UnixMilli() || signature != hex.EncodeToString(mac.Sum(nil)) {
			serverErrors <- "invalid authentication signature"
			return
		}
		if conn.WriteJSON(bybitStreamMessage{Op: "auth", Success: true}) != nil {
			serverErrors <- "could not acknowledge auth"
			return
		}
		var sub struct {
			Op   string   `json:"op"`
			Args []string `json:"args"`
		}
		if conn.ReadJSON(&sub) != nil || sub.Op != "subscribe" || strings.Join(sub.Args, ",") != "position.linear,order.linear,execution.linear" {
			serverErrors <- "wrong subscriptions"
			return
		}
		if conn.WriteJSON(bybitStreamMessage{Op: "subscribe", Success: true}) != nil ||
			conn.WriteJSON(bybitStreamMessage{Topic: "execution.linear"}) != nil {
			serverErrors <- "could not send subscription acknowledgement and update"
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var events []string
	err := watchBybitPositions(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), "fixture-key", "fixture-secret", func(connected bool) {
		events = append(events, strconv.FormatBool(connected))
	}, func(exchange.PositionChange) {
		events = append(events, "change")
	})
	select {
	case msg := <-serverErrors:
		t.Fatal(msg)
	default:
	}
	if err == nil || strings.Join(events, ",") != "true,change,false" {
		t.Fatalf("stream readiness or change callbacks: %v, error = %v", events, err)
	}
}

func TestBinancePositionStreamExpiresAndDoesNotLogListenKey(t *testing.T) {
	const listenKey = "private-listen-key-fixture"
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/listenKey":
			if r.Method != http.MethodPost || r.Header.Get("X-MBX-APIKEY") != "fixture-key" {
				http.Error(w, "authentication missing", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"listenKey": listenKey})
		case "/ws/" + listenKey:
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(map[string]string{"e": "ACCOUNT_UPDATE"})
			_ = conn.WriteJSON(map[string]string{"e": "listenKeyExpired"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var events []string
	endpoints := positionStreamEndpoints{"ws" + strings.TrimPrefix(server.URL, "http") + "/ws/", server.URL + "/listenKey"}
	err := watchBinancePositions(ctx, endpoints, "fixture-key", func(connected bool) {
		events = append(events, strconv.FormatBool(connected))
	}, func(exchange.PositionChange) {
		events = append(events, "change")
	})
	if err == nil || !strings.Contains(err.Error(), "expired") || strings.Contains(err.Error(), listenKey) ||
		strings.Join(events, ",") != "true,change,false" {
		t.Fatalf("unrecognized expiration or change callbacks: %v", events)
	}
}

func TestBybitPositionChangeTrustsOnlyPositionSequence(t *testing.T) {
	var msg bybitStreamMessage
	if err := json.Unmarshal([]byte(`{"topic":"position.linear","data":[{"symbol":"BTCUSDT","seq":"150"},{"symbol":"BTCUSDT","seq":200},{"symbol":"ETHUSDT","seq":-1}]}`), &msg); err != nil {
		t.Fatal(err)
	}
	changes := bybitPositionChanges(msg)
	got := make(map[string]exchange.PositionChange)
	for _, change := range changes {
		got[change.SymbolID] = change
	}
	if len(got) != 2 || !got["BTCUSDT"].Verified || got["BTCUSDT"].Sequence != 200 || got["ETHUSDT"].Verified {
		t.Fatalf("Bybit position change sequence = %+v", got)
	}
	msg.Topic = "execution.linear"
	for _, change := range bybitPositionChanges(msg) {
		if change.Verified {
			t.Fatal("execution event cannot attest position quantity")
		}
	}
}

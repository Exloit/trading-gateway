package okxpositions

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"reflect"
	"testing"

	"trading-gateway/internal/exchange"
)

func TestListSpotAssetsWire(t *testing.T) {
	for _, env := range []struct{ name, simulatedHeader string }{{"live", ""}, {"demo", "1"}} {
		t.Run(env.name, func(t *testing.T) {
			client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Host != "www.okx.com" || r.RequestURI != "/api/v5/account/balance" || r.ContentLength != 0 ||
					r.Header.Get("x-simulated-trading") != env.simulatedHeader || r.Header.Get("OK-ACCESS-KEY") != fixtureKey ||
					r.Header.Get("OK-ACCESS-PASSPHRASE") != fixturePassphrase {
					t.Error("unexpected wallet request or credential environment")
				}
				mac := hmac.New(sha256.New, []byte(fixtureSecret))
				_, _ = mac.Write([]byte(r.Header.Get("OK-ACCESS-TIMESTAMP") + "GET/api/v5/account/balance"))
				if r.Header.Get("OK-ACCESS-SIGN") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
					t.Error("incorrect wallet request signature")
				}
				writeRows(w, `{"totalEq":"98765","details":[
					{"ccy":"BTC","cashBal":"0.000000000000001","availBal":"0","availEq":"99","eq":"11"},
					{"ccy":"USDT","cashBal":"11.5","availBal":"","liab":"1.25"},
					{"ccy":"ETH","cashBal":"0","availBal":"0"}]}`)
			})
			if env.name == "demo" {
				demo, err := NewDemo(fixtureKey, fixtureSecret, fixturePassphrase)
				if err != nil {
					t.Fatal(err)
				}
				client.authorize = demo.authorize // fixture's transport; real Demo signing closure
			}
			rows, err := client.ListSpotAssets(context.Background())
			want := []exchange.SpotAsset{{Asset: "BTC", Total: "0.000000000000001", Available: "0"}, {Asset: "USDT", Total: "11.5", SkipEstimate: true}}
			if err != nil || !reflect.DeepEqual(rows, want) {
				t.Fatalf("wallet response: %+v; err=%v", rows, err)
			}
		})
	}
}

func TestListSpotAssetsEmptyVersusInvalid(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"emptyDetails", `{"code":"0","data":[{"details":[]}]}`, true},
		{"noWallet", `{"code":"0","data":[]}`, false},
		{"nullDetails", `{"code":"0","data":[{"details":null}]}`, false},
		{"noCash", `{"code":"0","data":[{"details":[{"ccy":"BTC","eq":"2"}]}]}`, false},
		{"denied", `{"code":"50120","data":[]}`, false},
		{"duplicateCoin", `{"code":"0","data":[{"details":[{"ccy":"BTC","cashBal":"0"},{"ccy":"BTC","cashBal":"1"}]}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := localClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(tc.body)) })
			rows, err := client.ListSpotAssets(context.Background())
			if tc.valid && (err != nil || rows == nil || len(rows) != 0) || !tc.valid && (err == nil || rows != nil) {
				t.Fatalf("wallet response: %+v; err=%v", rows, err)
			}
		})
	}
}

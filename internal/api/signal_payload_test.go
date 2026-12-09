package api

import (
	"encoding/json"
	"testing"
)

func TestTradingViewPayloadOmitsSecretAndPreservesOtherFields(t *testing.T) {
	got := tradingViewPayload(`{"secret":"hidden","SeCrEt":"also hidden","trigger_price":"61.12","extra":{"secret":"nested hidden","entries":[null,{"SECRET":"hidden","counter":9007199254740993}]}}`)
	var compact json.RawMessage
	if err := json.Unmarshal(got, &compact); err != nil {
		t.Fatal(err)
	}
	if string(compact) != `{"extra":{"entries":[null,{"counter":9007199254740993}]},"trigger_price":"61.12"}` {
		t.Fatal("request fields were lost or a secret was retained")
	}
	if tradingViewPayload(`{"secret":"incomplete"`) != nil {
		t.Fatal("incomplete JSON must not be returned")
	}
}

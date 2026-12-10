package executor

import (
	"testing"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type preparedMarket struct {
	hedged   bool
	position string
}

func (m preparedMarket) GetInstrument(symbol string) (exchange.Instrument, error) {
	return exchange.Instrument{Symbol: symbol, Base: "BTC", Quote: "USDT", Perpetual: true,
		PriceStep: n("0.1"), AmountStep: n("0.01"), ContractSize: n("0.01")}, nil
}

func (m preparedMarket) GetTicker(string) (decimal.Decimal, decimal.Decimal, error) {
	return n("50000"), n("50001"), nil
}

func (m preparedMarket) GetBalance(string) (decimal.Decimal, error) {
	return n("1000"), nil
}

func (m preparedMarket) GetPosition(string) (exchange.Position, error) {
	position := m.position
	if position == "" {
		position = "0.02"
	}
	return exchange.Position{BaseQuantity: n(position), MarginMode: "cross", Hedged: m.hedged}, nil
}

func (m preparedMarket) OneWay(string) (bool, error) { return !m.hedged, nil }

func TestPrepareRequiresVerifiedOneWayMode(t *testing.T) {
	in := Preparation{Symbol: "BTC/USDT:USDT", Action: "close_long", Type: "market", Perpetual: true,
		Mode: SignalQuantity, Leverage: 3, MaxLeverage: 5, MarginMode: "cross", MaxNotional: n("2000")}
	req, err := Prepare(preparedMarket{}, in)
	if err != nil || !req.ReduceOnly || req.Side != "sell" || !req.Amount.Equal(n("2")) {
		t.Fatalf("request %+v, err %v", req, err)
	}
	if _, err := Prepare(preparedMarket{hedged: true}, in); err == nil {
		t.Fatal("hedged order accepted")
	}
}

func TestPrepareGatewayQuantityPercent(t *testing.T) {
	base := Preparation{Symbol: "BTC/USDT:USDT", Type: "market", Perpetual: true,
		Leverage: 2, MarginMode: "cross", MaxNotional: n("2000")}
	for _, tc := range []struct {
		action, percentage, want string
		reduce                   bool
	}{
		{"open_long", "25", "0.99", false},
		{"close_long", "50", "2", true},
		{"close_long", "100", "2", true},
	} {
		in := base
		in.Action = tc.action
		mode, value, err := ResolveQuantity("", "", "", tc.percentage, tc.reduce)
		if err != nil {
			t.Fatal(err)
		}
		in.Mode, in.Value = mode, value
		req, err := Prepare(preparedMarket{}, in)
		if err != nil || !req.Amount.Equal(n(tc.want)) || req.ReduceOnly != tc.reduce {
			t.Fatalf("%s %s%%: request=%+v err=%v", tc.action, tc.percentage, req, err)
		}
	}
	if _, _, err := ResolveQuantity("fixed_base", "0.1", "", "100", false); err == nil {
		t.Fatal("percentage bypassed fixed route sizing")
	}
}

func TestPreparePerpetualCloseUsesRemainingPosition(t *testing.T) {
	for _, tc := range []struct {
		name, routeMode, routeValue, qty, percent, action, position, side string
	}{
		{"smaller signal quantity", "", "", "0.01", "", "close_long", "0.02", "sell"},
		{"larger signal quantity", "", "", "0.2", "", "close_short", "-0.02", "buy"},
		{"fixed route and limit order", "fixed_base", "0.03", "", "", "close_long", "0.02", "sell"},
		{"omitted quantity", "balance_percent", "95", "", "", "close_short", "-0.02", "buy"},
		{"wrong side", "", "", "0.02", "", "close_short", "0.02", ""},
		{"flat", "", "", "0.02", "", "close_long", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, value, err := ResolveQuantity(tc.routeMode, tc.routeValue, tc.qty, tc.percent, true)
			if err != nil {
				t.Fatal(err)
			}
			in := Preparation{Symbol: "BTC/USDT:USDT", Action: tc.action, Type: "limit", Price: n("50000"),
				Perpetual: true, Mode: mode, Value: value, Leverage: 1, MarginMode: "cross", MaxNotional: n("500")}
			req, err := Prepare(preparedMarket{position: tc.position}, in)
			if tc.side == "" {
				if err == nil {
					t.Fatal("close accepted for a flat or opposite position")
				}
				return
			}
			if err != nil || !req.ReduceOnly || req.Side != tc.side || !req.Amount.Equal(n("2")) || !req.Price.Equal(in.Price) {
				t.Fatalf("request=%+v err=%v", req, err)
			}
		})
	}
}

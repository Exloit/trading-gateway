package executor

import (
	"testing"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type preparedMarket struct {
	hedged bool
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
	return exchange.Position{BaseQuantity: n("0.02"), MarginMode: "cross", Hedged: m.hedged}, nil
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

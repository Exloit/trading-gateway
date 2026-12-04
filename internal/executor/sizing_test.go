package executor

import (
	"testing"

	"github.com/shopspring/decimal"
)

func n(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestSizeConvertsLinearContracts(t *testing.T) {
	plan, err := Size(Sizing{
		Mode: FixedNotional, Value: n("1000"), Price: n("50000"),
		ContractSize: n("0.01"), AmountStep: n("0.01"), MinimumAmount: n("0.01"),
		MinimumNotional: n("10"), MaximumNotional: n("1200"),
		Available: n("300"), Leverage: n("5"), Perpetual: true, Side: "buy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Amount.Equal(n("2")) || !plan.Base.Equal(n("0.02")) {
		t.Fatalf("sizing = %+v", plan)
	}
}

func TestSizeClosesOnlyAvailablePosition(t *testing.T) {
	input := Sizing{Mode: SignalQuantity, Value: n("0.05"), Price: n("50000"), ContractSize: n("0.01"),
		AmountStep: n("0.01"), MaximumNotional: n("5000"), Position: n("0.02"), Perpetual: true, Side: "sell", ReduceOnly: true}
	if _, err := Size(input); err == nil {
		t.Fatal("accepted a close larger than the position")
	}
	input.Value = n("0.02")
	plan, err := Size(input)
	if err != nil || !plan.Amount.Equal(n("2")) {
		t.Fatalf("size=%+v err=%v", plan, err)
	}
}

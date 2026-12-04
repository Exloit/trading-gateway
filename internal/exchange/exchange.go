package exchange

import "github.com/shopspring/decimal"

type Instrument struct {
	Symbol          string
	Base            string
	Quote           string
	Perpetual       bool
	ContractSize    decimal.Decimal
	AmountStep      decimal.Decimal
	PriceStep       decimal.Decimal
	MinimumAmount   decimal.Decimal
	MaximumAmount   decimal.Decimal
	MinimumNotional decimal.Decimal
}

type Position struct {
	BaseQuantity decimal.Decimal
	MarginMode   string
	Hedged       bool
	HedgeMode    bool
	Leverage     decimal.Decimal
}

type OrderRequest struct {
	Symbol       string
	Side         string
	Type         string
	ClientID     string
	Amount       decimal.Decimal
	Price        decimal.Decimal
	QuoteCost    decimal.Decimal
	ReduceOnly   bool
	PositionSide string
	MarginMode   string
}

type Order struct {
	ID       string
	ClientID string
	Status   string
	Filled   decimal.Decimal
	Average  decimal.Decimal
}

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

// PositionDetail is an open venue position in base asset units.
type PositionDetail struct {
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Quantity      string `json:"quantity"`
	EntryPrice    string `json:"entry_price,omitempty"`
	MarkPrice     string `json:"mark_price,omitempty"`
	UnrealizedPnL string `json:"unrealized_pnl,omitempty"`
	Leverage      string `json:"leverage,omitempty"`
	MarginMode    string `json:"margin_mode,omitempty"`
	Mode          string `json:"-"`
	SymbolID      string `json:"-"`
	Sequence      int64  `json:"-"`
}

// PositionChange carries an exchange event sequence when it can be compared with a REST position.
type PositionChange struct {
	SymbolID string
	Sequence int64
	Verified bool
}

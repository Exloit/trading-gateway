package ccxtadapter

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

// ListPositions returns all open USDT perpetual positions on the authenticated account.
func (a *Adapter) ListPositions() ([]exchange.PositionDetail, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.authenticated || !a.perpetual || len(a.markets) == 0 {
		return nil, errors.New("position listing requires an authenticated, loaded perpetual account")
	}

	var positions []exchange.PositionDetail
	var err error
	switch client := a.client.(type) {
	case *ccxt.Bybit:
		positions, err = a.listBybitPositions(client)
	case *ccxt.Binanceusdm:
		positions, err = a.listBinancePositions(client)
	default:
		return nil, errors.New("unsupported exchange position listing")
	}
	if err != nil {
		return nil, err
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
			return nil, errors.New("inconsistent exchange position rows")
		}
	}
	return positions, nil
}

func (a *Adapter) listBybitPositions(client *ccxt.Bybit) ([]exchange.PositionDetail, error) {
	positions := []exchange.PositionDetail{}
	markets := a.positionMarkets()
	params := map[string]any{"category": "linear", "settleCoin": "USDT", "limit": 200}
	seen := map[string]bool{}
	for {
		response := <-client.PrivateGetV5PositionList(params)
		if response.Err != nil {
			return nil, response.Err
		}
		result, _ := response.Value["result"].(map[string]any)
		rows, validRows := result["list"].([]any)
		cursor, validCursor := result["nextPageCursor"].(string)
		if !validRows || !validCursor {
			return nil, errors.New("malformed Bybit position page")
		}
		for _, row := range rows {
			position, err := parseBybitPositionDetail(row, markets)
			if err != nil {
				return nil, err
			}
			if position.Symbol != "" {
				positions = append(positions, position)
			}
		}
		if cursor == "" {
			break
		}
		if seen[cursor] {
			return nil, errors.New("repeated Bybit position page cursor")
		}
		seen[cursor] = true
		params["cursor"] = cursor
	}
	if len(positions) == 0 {
		return positions, nil
	}
	account := <-client.PrivateGetV5AccountInfo()
	if account.Err == nil {
		info, _ := account.Value["result"].(map[string]any)
		var marginMode string
		switch info["marginMode"] {
		case "REGULAR_MARGIN":
			marginMode = "cross"
		case "ISOLATED_MARGIN":
			marginMode = "isolated"
		case "PORTFOLIO_MARGIN":
			marginMode = "portfolio"
		}
		for i := range positions {
			positions[i].MarginMode = marginMode
		}
	}
	return positions, nil
}

type positionMarket struct {
	symbol string
	size   decimal.Decimal
}

// positionMarkets indexes derivative identifiers. Known derivatives outside the
// supported scope have an empty symbol, so an unrelated balance cannot mask an
// unrecognized open position in the account response.
func (a *Adapter) positionMarkets() map[string]positionMarket {
	markets := make(map[string]positionMarket)
	for symbol, market := range a.markets {
		id := text(market.Id)
		if id == "" || (!market.Swap && !market.Future) {
			continue
		}
		if market.Swap && market.Linear != nil && *market.Linear && text(market.Settle) == "USDT" {
			markets[id] = positionMarket{symbol: symbol, size: number(market.ContractSize)}
		} else if _, exists := markets[id]; !exists {
			markets[id] = positionMarket{}
		}
	}
	return markets
}

func parseBybitPositionDetail(row any, markets map[string]positionMarket) (exchange.PositionDetail, error) {
	data, ok := row.(map[string]any)
	if !ok {
		return exchange.PositionDetail{}, errors.New("invalid Bybit position row")
	}
	qty, err := decimal.NewFromString(fmt.Sprint(data["size"]))
	if err != nil || qty.IsNegative() {
		return exchange.PositionDetail{}, errors.New("invalid Bybit position quantity")
	}
	if qty.IsZero() {
		return exchange.PositionDetail{}, nil
	}
	id, _ := data["symbol"].(string)
	market, found := markets[id]
	if !found {
		return exchange.PositionDetail{}, errors.New("unrecognized open Bybit position market")
	}
	if market.symbol == "" {
		return exchange.PositionDetail{}, nil
	}
	if !market.size.IsPositive() {
		return exchange.PositionDetail{}, errors.New("invalid Bybit position contract size")
	}
	var side string
	switch data["side"] {
	case "Buy":
		side = "long"
	case "Sell":
		side = "short"
	default:
		return exchange.PositionDetail{}, errors.New("invalid Bybit position side")
	}
	mode := "hedge"
	switch fmt.Sprint(data["positionIdx"]) {
	case "0":
		mode = "one_way"
	case "1":
		if side != "long" {
			return exchange.PositionDetail{}, errors.New("inconsistent Bybit long position")
		}
	case "2":
		if side != "short" {
			return exchange.PositionDetail{}, errors.New("inconsistent Bybit short position")
		}
	default:
		return exchange.PositionDetail{}, errors.New("invalid Bybit position mode")
	}
	return exchange.PositionDetail{Symbol: market.symbol, SymbolID: id, Side: side, Mode: mode, Quantity: qty.Mul(market.size).String(),
		Sequence:   positionSequence(data["seq"]),
		EntryPrice: positionNumber(data["avgPrice"]), MarkPrice: positionNumber(data["markPrice"]),
		UnrealizedPnL: positionNumber(data["unrealisedPnl"]), Leverage: positionNumber(data["leverage"])}, nil
}

func (a *Adapter) listBinancePositions(client *ccxt.Binanceusdm) ([]exchange.PositionDetail, error) {
	var risk ccxt.EndpointResult[[]any]
	if a.portfolioMargin {
		risk = <-client.PapiGetUmPositionRisk()
	} else {
		risk = <-client.FapiPrivateV3GetPositionRisk()
	}
	if risk.Err != nil {
		return nil, risk.Err
	}
	if risk.Value == nil {
		return nil, errors.New("malformed Binance position list")
	}
	positions := []exchange.PositionDetail{}
	if len(risk.Value) == 0 {
		return positions, nil
	}

	var config ccxt.EndpointResult[[]any]
	if a.portfolioMargin {
		config = <-client.PapiGetUmSymbolConfig()
	} else {
		config = <-client.FapiPrivateGetSymbolConfig()
	}
	settings := make(map[string]map[string]any)
	if config.Err == nil {
		for _, row := range config.Value {
			item, _ := row.(map[string]any)
			id, _ := item["symbol"].(string)
			if id == "" {
				continue
			}
			if _, duplicate := settings[id]; duplicate {
				settings[id] = nil
			} else {
				settings[id] = item
			}
		}
	}
	markets := a.positionMarkets()
	for _, row := range risk.Value {
		position, err := parseBinancePositionDetail(row, markets, settings)
		if err != nil {
			return nil, err
		}
		if position.Symbol != "" {
			positions = append(positions, position)
		}
	}
	return positions, nil
}

func parseBinancePositionDetail(row any, markets map[string]positionMarket, config map[string]map[string]any) (exchange.PositionDetail, error) {
	data, ok := row.(map[string]any)
	if !ok {
		return exchange.PositionDetail{}, errors.New("invalid Binance position row")
	}
	qty, err := decimal.NewFromString(fmt.Sprint(data["positionAmt"]))
	if err != nil {
		return exchange.PositionDetail{}, errors.New("invalid Binance position quantity")
	}
	if qty.IsZero() {
		return exchange.PositionDetail{}, nil
	}
	id, _ := data["symbol"].(string)
	market, found := markets[id]
	if !found {
		return exchange.PositionDetail{}, errors.New("unrecognized open Binance position market")
	}
	if market.symbol == "" {
		return exchange.PositionDetail{}, nil
	}
	side, mode := "long", "hedge"
	if qty.IsNegative() {
		side = "short"
	}
	switch data["positionSide"] {
	case "BOTH":
		mode = "one_way"
	case "LONG":
		if side != "long" {
			return exchange.PositionDetail{}, errors.New("inconsistent Binance long position")
		}
	case "SHORT":
		if side != "short" {
			return exchange.PositionDetail{}, errors.New("inconsistent Binance short position")
		}
	default:
		return exchange.PositionDetail{}, errors.New("invalid Binance position mode")
	}
	settings := config[id]
	var marginMode string
	switch settings["marginType"] {
	case "CROSSED":
		marginMode = "cross"
	case "ISOLATED":
		marginMode = "isolated"
	}
	return exchange.PositionDetail{Symbol: market.symbol, SymbolID: id, Side: side, Quantity: qty.Abs().String(), Mode: mode, Sequence: -1,
		EntryPrice: positionNumber(data["entryPrice"]), MarkPrice: positionNumber(data["markPrice"]),
		UnrealizedPnL: positionNumber(data["unRealizedProfit"]), Leverage: positionNumber(settings["leverage"]),
		MarginMode: marginMode}, nil
}

func positionNumber(value any) string {
	str := fmt.Sprint(value)
	if _, err := decimal.NewFromString(str); err != nil {
		return ""
	}
	return str
}

// SDK responses may carry sequence numbers as floats. Beyond the exact
// integer range they cannot establish read-after-event ordering.
func positionSequence(value any) int64 {
	if n, ok := value.(float64); ok {
		if n >= 0 && n < 1<<53 && n == float64(int64(n)) {
			return int64(n)
		}
		return -1
	}
	seq, err := strconv.ParseInt(fmt.Sprint(value), 10, 64)
	if err != nil || seq < 0 {
		return -1
	}
	return seq
}

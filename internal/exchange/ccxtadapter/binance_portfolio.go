package ccxtadapter

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

func (a *Adapter) portfolioSymbol(symbol string) (string, error) {
	m, ok := a.markets[symbol]
	if !ok || m.Id == nil || !m.Swap || m.Linear == nil || !*m.Linear || text(m.Settle) != "USDT" {
		return "", errors.New("portfolio margin requires a loaded USDT perpetual market")
	}
	return *m.Id, nil
}

func portfolioBalance(client *ccxt.Binanceusdm, asset string) (decimal.Decimal, error) {
	if asset != "USDT" {
		return decimal.Zero, errors.New("portfolio margin executor only supports USDT collateral checks")
	}
	account := <-client.PapiGetAccount()
	if account.Err != nil {
		return decimal.Zero, account.Err
	}
	if account.Value["accountStatus"] != "NORMAL" {
		return decimal.Zero, errors.New("portfolio account is not in normal trading status")
	}
	portfolioAvailable, err := decimal.NewFromString(fmt.Sprint(account.Value["totalAvailableBalance"]))
	if err != nil {
		return decimal.Zero, errors.New("portfolio available balance unavailable")
	}
	balances := <-client.PapiGetBalance()
	if balances.Err != nil {
		return decimal.Zero, balances.Err
	}
	for _, row := range balances.Value {
		b, ok := row.(map[string]any)
		if !ok || b["asset"] != asset {
			continue
		}
		cross, crossErr := decimal.NewFromString(fmt.Sprint(b["crossMarginFree"]))
		um, umErr := decimal.NewFromString(fmt.Sprint(b["umWalletBalance"]))
		if crossErr != nil || umErr != nil {
			return decimal.Zero, errors.New("portfolio USDT balances unavailable")
		}
		return decimal.Max(decimal.Zero, decimal.Min(portfolioAvailable, cross.Add(um))), nil
	}
	return decimal.Zero, nil
}

func (a *Adapter) portfolioPosition(client *ccxt.Binanceusdm, symbol string) (exchange.Position, error) {
	id, err := a.portfolioSymbol(symbol)
	if err != nil {
		return exchange.Position{}, err
	}
	mode := <-client.PapiGetUmPositionSideDual()
	if mode.Err != nil {
		return exchange.Position{}, mode.Err
	}
	hedge, ok := mode.Value["dualSidePosition"].(bool)
	if !ok {
		return exchange.Position{}, errors.New("portfolio position mode was not returned")
	}
	params := map[string]any{"symbol": id}
	config := <-client.PapiGetUmSymbolConfig(params)
	if config.Err != nil {
		return exchange.Position{}, config.Err
	}
	if len(config.Value) != 1 {
		return exchange.Position{}, errors.New("missing portfolio symbol configuration")
	}
	cfg, ok := config.Value[0].(map[string]any)
	if !ok || cfg["symbol"] != id || cfg["marginType"] != "CROSSED" {
		return exchange.Position{}, errors.New("portfolio margin requires cross margin")
	}
	leverage, err := decimal.NewFromString(fmt.Sprint(cfg["leverage"]))
	if err != nil || !leverage.IsPositive() {
		return exchange.Position{}, errors.New("portfolio symbol leverage unavailable")
	}
	risk := <-client.PapiGetUmPositionRisk(params)
	if risk.Err != nil {
		return exchange.Position{}, risk.Err
	}
	return portfolioPositionRows(id, hedge, leverage, risk.Value)
}

func portfolioPositionRows(id string, hedge bool, leverage decimal.Decimal, rows []any) (exchange.Position, error) {
	out := exchange.Position{MarginMode: "cross", Leverage: leverage, HedgeMode: hedge}
	seen := make(map[string]bool)
	for _, row := range rows {
		r, ok := row.(map[string]any)
		if !ok {
			return exchange.Position{}, errors.New("invalid portfolio position row")
		}
		if r["symbol"] != id {
			continue
		}
		side, _ := r["positionSide"].(string)
		qty, err := decimal.NewFromString(fmt.Sprint(r["positionAmt"]))
		if err != nil || seen[side] || (!hedge && side != "BOTH") ||
			(hedge && side != "LONG" && side != "SHORT") ||
			(side == "LONG" && qty.IsNegative()) || (side == "SHORT" && qty.IsPositive()) {
			return exchange.Position{}, errors.New("unverified portfolio position side or quantity")
		}
		seen[side] = true
		if !qty.IsZero() && !out.BaseQuantity.IsZero() {
			out.Hedged = true
		}
		out.BaseQuantity = out.BaseQuantity.Add(qty)
	}
	return out, nil
}

func portfolioOrderParams(id string, request exchange.OrderRequest) (map[string]any, error) {
	if request.MarginMode != "cross" || !request.Amount.IsPositive() {
		return nil, errors.New("invalid portfolio order amount or margin")
	}
	params := map[string]any{"symbol": id, "side": strings.ToUpper(request.Side),
		"type": strings.ToUpper(request.Type), "quantity": request.Amount.String(), "newClientOrderId": request.ClientID}
	switch request.PositionSide {
	case "":
		params["positionSide"] = "BOTH"
		if request.ReduceOnly {
			params["reduceOnly"] = "true"
		}
	case "LONG", "SHORT":
		expected := "SHORT"
		if (request.Side == "buy") != request.ReduceOnly {
			expected = "LONG"
		}
		if request.PositionSide != expected {
			return nil, errors.New("portfolio order direction does not match position side")
		}
		params["positionSide"] = request.PositionSide
	default:
		return nil, errors.New("invalid portfolio position side")
	}
	if request.Type == "limit" {
		if !request.Price.IsPositive() {
			return nil, errors.New("invalid portfolio limit price")
		}
		params["timeInForce"], params["price"] = "GTC", request.Price.String()
	}
	return params, nil
}

func (a *Adapter) placePortfolioOrder(request exchange.OrderRequest) (exchange.Order, error) {
	id, err := a.portfolioSymbol(request.Symbol)
	if err != nil {
		return exchange.Order{}, err
	}
	params, err := portfolioOrderParams(id, request)
	if err != nil {
		return exchange.Order{}, err
	}
	result := <-a.client.(*ccxt.Binanceusdm).PapiPostUmOrder(params)
	if result.Err != nil {
		return exchange.Order{}, result.Err
	}
	return portfolioOrderResult(id, result.Value)
}

func (a *Adapter) portfolioOrder(symbol, orderID, clientID string, cancel bool) (exchange.Order, error) {
	id, err := a.portfolioSymbol(symbol)
	if err != nil {
		return exchange.Order{}, err
	}
	params := map[string]any{"symbol": id}
	if orderID != "" {
		if n, err := strconv.ParseUint(orderID, 10, 64); err != nil || n == 0 {
			return exchange.Order{}, errors.New("invalid portfolio order ID")
		}
		params["orderId"] = orderID
	} else {
		if cancel || !validID.MatchString(clientID) {
			return exchange.Order{}, errors.New("invalid portfolio client order ID")
		}
		params["origClientOrderId"] = clientID
	}
	client := a.client.(*ccxt.Binanceusdm)
	endpoint := client.PapiGetUmOrder
	if cancel {
		endpoint = client.PapiDeleteUmOrder
	}
	result := <-endpoint(params)
	if result.Err != nil {
		return exchange.Order{}, result.Err
	}
	return portfolioOrderResult(id, result.Value)
}

func portfolioOrderResult(symbol string, r map[string]any) (exchange.Order, error) {
	if r["symbol"] != symbol {
		return exchange.Order{}, errors.New("portfolio response symbol mismatch")
	}
	var result exchange.Order
	orderID, err := decimal.NewFromString(fmt.Sprint(r["orderId"]))
	if err != nil || !orderID.IsPositive() || !orderID.IsInteger() ||
		(orderID.GreaterThanOrEqual(decimal.NewFromInt(1<<53)) && isFloat(r["orderId"])) {
		return exchange.Order{}, errors.New("invalid portfolio order identifier")
	}
	result.ID = orderID.String()
	result.ClientID, _ = r["clientOrderId"].(string)
	switch r["status"] {
	case "NEW":
		result.Status = "submitted"
	case "PARTIALLY_FILLED":
		result.Status = "partially_filled"
	case "FILLED":
		result.Status = "filled"
	case "CANCELED", "EXPIRED", "EXPIRED_IN_MATCH":
		result.Status = "cancelled"
	case "REJECTED":
		result.Status = "rejected"
	default:
		result.Status = "unknown"
	}
	if value, exists := r["executedQty"]; exists {
		result.Filled, err = decimal.NewFromString(fmt.Sprint(value))
		if err != nil {
			return exchange.Order{}, err
		}
	}
	if value, exists := r["avgPrice"]; exists {
		result.Average, err = decimal.NewFromString(fmt.Sprint(value))
		if err != nil {
			return exchange.Order{}, err
		}
	}
	return result, nil
}

func isFloat(value any) bool {
	_, ok := value.(float64)
	return ok
}

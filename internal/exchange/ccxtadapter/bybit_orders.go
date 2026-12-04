package ccxtadapter

import (
	"errors"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"trading-gateway/internal/exchange"
)

// Bybit unified orders can be read from the realtime or history endpoint.
// The generic SDK FetchOrder requires an exchange ID and does not recover by link ID.
func bybitOrder(client *ccxt.Bybit, category, marketID, exchangeID, clientID string) (exchange.Order, error) {
	params := map[string]any{"category": category, "symbol": marketID}
	if exchangeID != "" {
		params["orderId"] = exchangeID
	} else if validID.MatchString(clientID) {
		params["orderLinkId"] = clientID
	} else {
		return exchange.Order{}, errors.New("order identifier required")
	}
	for _, fetch := range []func(...any) <-chan ccxt.EndpointResult[map[string]any]{
		client.PrivateGetV5OrderRealtime, client.PrivateGetV5OrderHistory,
	} {
		response := <-fetch(params)
		if response.Err != nil {
			return exchange.Order{}, response.Err
		}
		result, ok := response.Value["result"].(map[string]any)
		if !ok {
			continue
		}
		rows, _ := result["list"].([]any)
		for _, row := range rows {
			item, ok := row.(map[string]any)
			if !ok {
				continue
			}
			remote, _ := item["orderId"].(string)
			link, _ := item["orderLinkId"].(string)
			symbol, _ := item["symbol"].(string)
			if symbol != marketID || (exchangeID != "" && remote != exchangeID) || (clientID != "" && link != clientID) {
				continue
			}
			return normalizedOrder(client.ParseOrder(item)), nil
		}
	}
	return exchange.Order{}, errors.New("Bybit order not confirmed")
}

package ccxtadapter

import (
	"errors"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type okxSignedHeaders struct{ *ccxt.Okx }

func (o *okxSignedHeaders) Sign(path string, args ...any) map[string]any {
	return normalizeSignedHeaders(o.Okx.Sign(path, args...))
}

// Keep account amounts as decimal strings and fail closed on malformed or
// ambiguous account data rather than treating it as an empty account.
func okxDemoRows(result ccxt.EndpointResult[map[string]any]) ([]any, error) {
	if result.Err != nil {
		return nil, result.Err
	}
	rows, ok := result.Value["data"].([]any)
	if result.Value["code"] != "0" || !ok {
		return nil, errors.New("invalid OKX Demo account response")
	}
	return rows, nil
}

func okxDemoOneWay(client *ccxt.Okx) (bool, error) {
	rows, err := okxDemoRows(<-client.PrivateGetAccountConfig())
	if err != nil {
		return false, err
	}
	if len(rows) != 1 {
		return false, errors.New("missing OKX Demo account configuration")
	}
	account, _ := rows[0].(map[string]any)
	if account["acctLv"] != "2" {
		return false, errors.New("OKX Demo perpetual requires Futures account mode")
	}
	return account["posMode"] == "net_mode", nil
}

func okxDemoPosition(client *ccxt.Okx, id string, size decimal.Decimal) (exchange.Position, error) {
	rows, err := okxDemoRows(<-client.PrivateGetAccountPositions(map[string]any{"instType": "SWAP", "instId": id}))
	if err != nil {
		return exchange.Position{}, err
	}
	p, err := parseOKXDemoPosition(rows, id, size)
	if err != nil || !p.BaseQuantity.IsZero() || p.Hedged {
		return p, err
	}

	// A flat position has no position row to confirm leverage. Read the
	// instrument's cross setting without changing the exchange account.
	rows, err = okxDemoRows(<-client.PrivateGetAccountLeverageInfo(map[string]any{"instId": id, "mgnMode": "cross"}))
	if err != nil {
		return exchange.Position{}, err
	}
	if len(rows) != 1 {
		return exchange.Position{}, errors.New("could not verify OKX Demo cross leverage")
	}
	setting, _ := rows[0].(map[string]any)
	if setting["instId"] != id || setting["mgnMode"] != "cross" || (setting["posSide"] != "net" && setting["posSide"] != "") {
		return exchange.Position{}, errors.New("unexpected OKX Demo leverage setting")
	}
	leverage, err := okxDecimal(setting["lever"])
	if err != nil || !leverage.IsPositive() {
		return exchange.Position{}, errors.New("invalid OKX Demo leverage")
	}
	return exchange.Position{MarginMode: "cross", Leverage: leverage}, nil
}

func parseOKXDemoPosition(rows []any, id string, size decimal.Decimal) (exchange.Position, error) {
	var position exchange.Position
	for _, row := range rows {
		fields, _ := row.(map[string]any)
		if fields["instId"] != id {
			return exchange.Position{}, errors.New("unexpected OKX Demo position instrument")
		}
		switch fields["posSide"] {
		case "long", "short":
			return exchange.Position{Hedged: true}, nil
		case "net":
		default:
			return exchange.Position{}, errors.New("unknown OKX Demo position mode")
		}
		qty, err := okxDecimal(fields["pos"])
		if err != nil {
			return exchange.Position{}, errors.New("invalid OKX Demo position size")
		}
		if qty.IsZero() {
			continue
		}
		leverage, err := okxDecimal(fields["lever"])
		if !position.BaseQuantity.IsZero() || !size.IsPositive() || fields["mgnMode"] != "cross" || err != nil || !leverage.IsPositive() {
			return exchange.Position{}, errors.New("could not verify OKX Demo cross position")
		}
		position = exchange.Position{BaseQuantity: qty.Mul(size), MarginMode: "cross", Leverage: leverage}
	}
	return position, nil
}

func okxDemoBalance(client *ccxt.Okx, asset string, perpetual bool) (decimal.Decimal, error) {
	rows, err := okxDemoRows(<-client.PrivateGetAccountBalance(map[string]any{"ccy": asset}))
	if err != nil {
		return decimal.Zero, err
	}
	if len(rows) != 1 {
		return decimal.Zero, errors.New("invalid OKX Demo trading balance")
	}
	account, _ := rows[0].(map[string]any)
	details, ok := account["details"].([]any)
	if !ok || len(details) > 1 {
		return decimal.Zero, errors.New("invalid OKX Demo currency balance")
	}
	if len(details) == 0 {
		return decimal.Zero, nil
	}
	currency, _ := details[0].(map[string]any)
	if currency["ccy"] != asset {
		return decimal.Zero, errors.New("unexpected OKX Demo balance currency")
	}
	field := "availBal"
	if perpetual {
		field = "availEq"
	}
	return okxDecimal(currency[field])
}

func okxDecimal(value any) (decimal.Decimal, error) {
	v, ok := value.(string)
	if !ok {
		return decimal.Zero, errors.New("invalid OKX Demo decimal")
	}
	d, err := decimal.NewFromString(v)
	if err != nil {
		return decimal.Zero, errors.New("invalid OKX Demo decimal")
	}
	return d, nil
}

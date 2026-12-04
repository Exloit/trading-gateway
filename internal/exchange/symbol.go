package exchange

import "regexp"

var bybitPerpetualSymbol = regexp.MustCompile(`^(?:(?:BYBIT|BINANCE):)?([A-Z0-9]{1,32})USDT(?:\.P)?$`)
var usdtPerpetualSymbol = regexp.MustCompile(`^[A-Z0-9]{1,32}/USDT:USDT$`)

// NormalizeBybitPerpetualSymbol accepts canonical symbols and supported TradingView tickers.
// The adapter still needs to confirm the resulting instrument is a tradable USDT swap.
func NormalizeBybitPerpetualSymbol(symbol string) (string, bool) {
	if usdtPerpetualSymbol.MatchString(symbol) {
		return symbol, true
	}
	match := bybitPerpetualSymbol.FindStringSubmatch(symbol)
	if len(match) != 2 {
		return "", false
	}
	return match[1] + "/USDT:USDT", true
}

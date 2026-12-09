package webhook

import (
	"strings"

	"trading-gateway/internal/exchange"
)

// RecoverySymbols returns the source tickers that resolve to the same market instrument.
func RecoverySymbols(binding Binding, raw string) []string {
	if binding.AutoBybitSymbol {
		symbol, ok := exchange.NormalizeBybitPerpetualSymbol(raw)
		if ok {
			base := strings.TrimSuffix(symbol, "/USDT:USDT")
			tv := base + "USDT"
			return []string{symbol, tv, tv + ".P", "BYBIT:" + tv, "BYBIT:" + tv + ".P", "BINANCE:" + tv, "BINANCE:" + tv + ".P"}
		}
	}
	target, mapped := binding.Symbols[raw]
	if !mapped {
		return []string{raw}
	}
	symbols := []string{}
	for source, destination := range binding.Symbols {
		if destination == target {
			symbols = append(symbols, source)
		}
	}
	return symbols
}

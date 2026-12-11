package ccxtadapter

import ccxt "github.com/ccxt/ccxt/go/v4"

type bybitSignedHeaders struct {
	*ccxt.Bybit
}

func (b *bybitSignedHeaders) Sign(path string, args ...any) map[string]any {
	return normalizeSignedHeaders(b.Bybit.Sign(path, args...))
}

func normalizeSignedHeaders(request map[string]any) map[string]any {
	// CCXT Go v4.5.95 formats signed header values with fmt.Sprint,
	// which serializes string pointers as addresses instead of their values.
	if headers, ok := request["headers"].(map[string]any); ok {
		for key, value := range headers {
			if str, ok := value.(*string); ok && str != nil {
				headers[key] = *str
			}
		}
	}
	return request
}

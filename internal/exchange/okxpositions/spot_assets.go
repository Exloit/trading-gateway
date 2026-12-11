package okxpositions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"trading-gateway/internal/exchange"
)

// ListSpotAssets reads cash balances from the trading wallet (not the funding
// wallet). In unified margin modes these cash assets can also be collateral.
// Do not substitute equity or margin availability for cash balance fields.
func (c *Client) ListSpotAssets(ctx context.Context) ([]exchange.SpotAsset, error) {
	rows, err := c.get(ctx, balancePath)
	if err != nil {
		return nil, fmt.Errorf("OKX trading wallet: %w", err)
	}
	if len(rows) != 1 {
		return nil, errors.New("invalid OKX trading wallet response")
	}
	wallet, ok := decodeObject(rows[0])
	var details []json.RawMessage
	if !ok || json.Unmarshal(wallet["details"], &details) != nil || details == nil || len(details) > 2048 {
		return nil, errors.New("invalid OKX trading wallet details")
	}
	assets := make([]exchange.SpotAsset, 0, len(details))
	seen := make(map[string]bool, len(details))
	for _, raw := range details {
		fields, ok := decodeObject(raw)
		code := fields.text("ccy")
		total, valid := number(fields.text("cashBal"))
		if !ok || !currency(code) || len(code) > 32 || seen[code] || !valid {
			return nil, errors.New("invalid OKX trading wallet asset")
		}
		seen[code] = true
		if total.IsZero() {
			continue
		}
		asset := exchange.SpotAsset{Asset: code, Total: total.String(), SkipEstimate: total.IsNegative()}
		if liability := fields.text("liab"); liability != "" {
			amount, valid := number(liability)
			if !valid {
				return nil, errors.New("invalid OKX trading wallet liability")
			}
			asset.SkipEstimate = asset.SkipEstimate || !amount.IsZero()
		}
		if value, exists := fields["availBal"]; exists {
			var text string
			if json.Unmarshal(value, &text) != nil {
				return nil, errors.New("invalid OKX trading wallet availability")
			}
			if text != "" {
				available, valid := number(text)
				if !valid || available.IsNegative() {
					return nil, errors.New("invalid OKX trading wallet availability")
				}
				asset.Available = available.String()
			}
		}
		assets = append(assets, asset)
	}
	return assets, nil
}

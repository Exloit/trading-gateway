package main

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

func newSpotPriceClient() *http.Client {
	return &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:      true,
			IdleConnTimeout:        45 * time.Second,
			TLSHandshakeTimeout:    4 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// spotPrices reads one public, unauthenticated batch per venue per cycle.
// Live public spot quotes are used for Demo/Testnet as reference prices too.
// Any failure leaves the corresponding estimates absent, not zero.
func spotPrices(ctx context.Context, client *http.Client, venue string) map[string]decimal.Decimal {
	var endpoint string
	switch venue {
	case "binance":
		endpoint = "https://data-api.binance.vision/api/v3/ticker/price"
	case "bybit":
		endpoint = "https://api.bybit.com/v5/market/tickers?category=spot"
	case "okx":
		endpoint = "https://www.okx.com/api/v5/market/tickers?instType=SPOT"
	default:
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	response, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	const maxBody = 4 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil
	}
	return parseSpotPrices(venue, body)
}

type publicSpotQuote struct {
	Symbol    string `json:"symbol"`
	Price     string `json:"price"`
	LastPrice string `json:"lastPrice"`
	InstID    string `json:"instId"`
	Last      string `json:"last"`
}

func parseSpotPrices(venue string, body []byte) map[string]decimal.Decimal {
	var rows []publicSpotQuote
	switch venue {
	case "binance":
		if json.Unmarshal(body, &rows) != nil {
			return nil
		}
	case "bybit":
		var payload struct {
			Code   *int `json:"retCode"`
			Result struct {
				Category string            `json:"category"`
				List     []publicSpotQuote `json:"list"`
			} `json:"result"`
		}
		if json.Unmarshal(body, &payload) != nil || payload.Code == nil || *payload.Code != 0 || payload.Result.Category != "spot" {
			return nil
		}
		rows = payload.Result.List
	case "okx":
		var payload struct {
			Code string            `json:"code"`
			Data []publicSpotQuote `json:"data"`
		}
		if json.Unmarshal(body, &payload) != nil || payload.Code != "0" {
			return nil
		}
		rows = payload.Data
	default:
		return nil
	}
	prices := make(map[string]decimal.Decimal)
	for _, row := range rows {
		pair, price, suffix := row.Symbol, row.Price, "USDT"
		if venue == "bybit" {
			price = row.LastPrice
		} else if venue == "okx" {
			pair, price, suffix = row.InstID, row.Last, "-USDT"
		}
		asset, matched := strings.CutSuffix(pair, suffix)
		if !matched || asset == "" || len(asset) > 32 {
			continue
		}
		value, ok := boundedSpotDecimal(price)
		if !ok || !value.IsPositive() {
			continue
		}
		if _, duplicate := prices[asset]; duplicate {
			return nil
		}
		prices[asset] = value
	}
	return prices
}

func boundedSpotDecimal(s string) (decimal.Decimal, bool) {
	if len(s) == 0 || len(s) > 128 {
		return decimal.Zero, false
	}
	value, err := decimal.NewFromString(s)
	return value, err == nil && value.Exponent() >= -128 && value.Exponent() <= 128
}

func estimateSpotAssets(rows []exchange.SpotAsset, prices map[string]decimal.Decimal) []exchange.SpotAsset {
	rows = append([]exchange.SpotAsset{}, rows...)
	for i := range rows {
		row := &rows[i]
		row.EstimatedValueUSDT = ""
		if row.SkipEstimate {
			continue
		}
		if row.Asset == "USDT" {
			row.EstimatedValueUSDT = row.Total
		} else if price, ok := prices[row.Asset]; ok {
			if amount, valid := boundedSpotDecimal(row.Total); valid {
				row.EstimatedValueUSDT = amount.Mul(price).String()
			}
		}
	}
	slices.SortFunc(rows, func(a, b exchange.SpotAsset) int { return cmp.Compare(a.Asset, b.Asset) })
	return rows
}

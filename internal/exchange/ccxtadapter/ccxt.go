package ccxtadapter

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sync"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type sdk interface {
	LoadMarkets(...any) (map[string]ccxt.MarketInterface, error)
	FetchTicker(string, ...ccxt.FetchTickerOptions) (ccxt.Ticker, error)
	FetchBalance(...any) (ccxt.Balances, error)
	FetchPositions(...ccxt.FetchPositionsOptions) ([]ccxt.Position, error)
	FetchPositionMode(...ccxt.FetchPositionModeOptions) (ccxt.PositionModeInfo, error)
	SetLeverage(int64, ...ccxt.SetLeverageOptions) (map[string]any, error)
	CreateOrder(string, string, string, float64, ...ccxt.CreateOrderOptions) (ccxt.Order, error)
	CreateMarketBuyOrderWithCost(string, float64, ...ccxt.CreateMarketBuyOrderWithCostOptions) (ccxt.Order, error)
	FetchOrder(string, ...ccxt.FetchOrderOptions) (ccxt.Order, error)
	CancelOrder(string, ...ccxt.CancelOrderOptions) (ccxt.Order, error)
	SetSandboxMode(bool)
}

type Credentials struct {
	Key        string
	Secret     string
	Passphrase string
}

type Adapter struct {
	client            sdk
	venue             string
	perpetual         bool
	authenticated     bool
	streamEnvironment string
	streamKey         string
	streamSecret      string
	portfolioMargin   bool
	mu                sync.Mutex
	markets           map[string]ccxt.MarketInterface
}

func New(venue string, perpetual bool, environment string, creds Credentials) (*Adapter, error) {
	switch environment {
	case "public", "testnet":
	case "demo":
		if venue != "binance" {
			return nil, errors.New("unsupported exchange demo environment")
		}
	case "live_pm":
		if venue != "binance" || !perpetual {
			return nil, errors.New("portfolio margin requires Binance USDT perpetual")
		}
	case "live":
		if venue != "binance" && venue != "bybit" {
			return nil, errors.New("unsupported live exchange")
		}
	default:
		return nil, errors.New("unsupported exchange environment")
	}
	if venue == "binance" && environment == "testnet" {
		return nil, errors.New("Binance sandbox accounts require Demo Trading")
	}
	demo := environment == "demo"
	authenticated := environment != "public"
	if authenticated && (creds.Key == "" || creds.Secret == "" || (venue == "okx" && creds.Passphrase == "")) {
		return nil, errors.New("missing exchange credentials")
	}
	marketType := "spot"
	if perpetual {
		marketType = "swap"
	}
	fetchType := marketType
	if perpetual && venue != "okx" {
		fetchType = "linear"
	}
	config := map[string]any{
		"timeout": 10000, "enableRateLimit": true,
		"has": map[string]any{"fetchCurrencies": false},
		"options": map[string]any{
			"defaultType": marketType, "fetchCurrencies": false,
			"fetchMarkets": map[string]any{"types": []any{fetchType}},
			"builderFee":   false, "maxRetriesOnFailure": 0,
		},
	}
	options := config["options"].(map[string]any)
	if perpetual {
		options["defaultSubType"] = "linear"
	}
	if authenticated {
		config["apiKey"], config["secret"], config["password"] = creds.Key, creds.Secret, creds.Passphrase
	}
	var client sdk
	switch venue {
	case "binance":
		if perpetual {
			client = ccxt.NewBinanceusdm(config)
		} else {
			client = ccxt.NewBinance(config)
		}
	case "bybit":
		bybit := ccxt.NewBybit(config)
		if authenticated {
			bybit.DerivedExchange = &bybitSignedHeaders{Bybit: bybit}
		}
		client = bybit
	case "okx":
		okx := ccxt.NewOkx(config)
		if authenticated {
			okx.DerivedExchange = &okxSignedHeaders{Okx: okx}
		}
		client = okx
	default:
		return nil, errors.New("unsupported exchange")
	}
	if environment == "live_pm" {
		if err := validateAPIURLs(client.(*ccxt.Binanceusdm).Urls, map[string]string{
			"papi":       "https://papi.binance.com/papi/v1",
			"fapiPublic": "https://fapi.binance.com/fapi/v1",
		}); err != nil {
			return nil, err
		}
	} else if environment == "live" {
		if err := validateLiveURLs(client); err != nil {
			return nil, err
		}
	} else if authenticated {
		if err := sandbox(client, demo); err != nil {
			return nil, err
		}
		if okx, ok := client.(*ccxt.Okx); ok {
			headers, _ := okx.Headers.(map[string]any)
			if okx.Hostname != "www.okx.com" || headers["x-simulated-trading"] != "1" {
				return nil, errors.New("unexpected OKX Demo endpoint or missing demo header")
			}
			if err := validateAPIURLs(okx.Urls, map[string]string{"rest": "https://{hostname}"}); err != nil {
				return nil, err
			}
		}
	}
	return &Adapter{client: client, venue: venue, perpetual: perpetual, authenticated: authenticated,
		portfolioMargin: environment == "live_pm", streamEnvironment: environment, streamKey: creds.Key, streamSecret: creds.Secret}, nil
}

func sandbox(client sdk, demo bool) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("could not enable exchange sandbox")
		}
	}()
	if demo {
		switch venue := client.(type) {
		case *ccxt.Binance:
			venue.EnableDemoTrading(true)
			return validateBinanceDemoURLs(venue.Urls, false)
		case *ccxt.Binanceusdm:
			venue.EnableDemoTrading(true)
			return validateBinanceDemoURLs(venue.Urls, true)
		default:
			return errors.New("unsupported Binance demo client")
		}
	}
	client.SetSandboxMode(true)
	return nil
}

func validateLiveURLs(client sdk) error {
	switch venue := client.(type) {
	case *ccxt.Binance:
		return validateAPIURLs(venue.Urls, map[string]string{
			"public":  "https://api.binance.com/api/v3",
			"private": "https://api.binance.com/api/v3",
		})
	case *ccxt.Binanceusdm:
		return validateAPIURLs(venue.Urls, map[string]string{
			"fapiPublic":    "https://fapi.binance.com/fapi/v1",
			"fapiPrivate":   "https://fapi.binance.com/fapi/v1",
			"fapiPrivateV3": "https://fapi.binance.com/fapi/v3",
		})
	case *ccxt.Bybit:
		if venue.Hostname != "bybit.com" {
			return errors.New("unexpected Bybit live host")
		}
		return validateAPIURLs(venue.Urls, map[string]string{
			"public":  "https://api.{hostname}",
			"private": "https://api.{hostname}",
		})
	default:
		return errors.New("unsupported live client")
	}
}

func (a *Adapter) LoadMarkets() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	markets, err := a.client.LoadMarkets()
	if err != nil {
		return fmt.Errorf("load markets: %w", err)
	}
	a.markets = markets
	return nil
}

func (a *Adapter) GetInstrument(symbol string) (exchange.Instrument, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	market, ok := a.markets[symbol]
	if !ok || market.Active == nil || !*market.Active || a.perpetual != (market.Swap && market.Linear != nil && *market.Linear) ||
		(!a.perpetual && !market.Spot) || (a.perpetual && text(market.Settle) != "USDT") {
		return exchange.Instrument{}, errors.New("unsupported or inactive instrument")
	}
	contract := decimal.NewFromInt(1)
	if a.perpetual {
		contract = number(market.ContractSize)
	}
	amountStep, priceStep := number(market.Precision.Amount), number(market.Precision.Price)
	if !contract.IsPositive() || !amountStep.IsPositive() || !priceStep.IsPositive() {
		return exchange.Instrument{}, errors.New("exchange instrument does not provide positive size and precision")
	}
	return exchange.Instrument{Symbol: symbol, Base: text(market.BaseCurrency), Quote: text(market.QuoteCurrency),
		Perpetual: a.perpetual, ContractSize: contract, AmountStep: amountStep, PriceStep: priceStep,
		MinimumAmount: number(market.Limits.Amount.Min), MaximumAmount: number(market.Limits.Amount.Max),
		MinimumNotional: number(market.Limits.Cost.Min)}, nil
}

func (a *Adapter) GetTicker(symbol string) (decimal.Decimal, decimal.Decimal, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ticker ccxt.Ticker
	var err error
	if client, ok := a.client.(*ccxt.Binanceusdm); ok && a.authenticated {
		// The Binance futures 24-hour ticker does not include bid or ask.
		var quotes ccxt.Tickers
		quotes, err = client.FetchBidsAsks(ccxt.WithFetchBidsAsksSymbols([]string{symbol}))
		ticker = quotes.Tickers[symbol]
	} else {
		ticker, err = a.client.FetchTicker(symbol)
	}
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	bid, ask := number(ticker.Bid), number(ticker.Ask)
	if !bid.IsPositive() || !ask.IsPositive() || bid.GreaterThan(ask) {
		return decimal.Zero, decimal.Zero, errors.New("invalid market quote")
	}
	return bid, ask, nil
}

func (a *Adapter) GetBalance(asset string) (decimal.Decimal, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.portfolioMargin {
		return portfolioBalance(a.client.(*ccxt.Binanceusdm), asset)
	}
	if client, ok := a.client.(*ccxt.Okx); ok && a.authenticated {
		return okxDemoBalance(client, asset, a.perpetual)
	}
	balances, err := a.client.FetchBalance()
	if err != nil {
		return decimal.Zero, err
	}
	return number(balances.Free[asset]), nil
}

func (a *Adapter) GetPosition(symbol string) (exchange.Position, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if client, ok := a.client.(*ccxt.Binanceusdm); ok && a.authenticated {
		if a.portfolioMargin {
			return a.portfolioPosition(client, symbol)
		}
		return a.binanceLinearPosition(client, symbol)
	}
	if client, ok := a.client.(*ccxt.Bybit); ok && a.authenticated && a.perpetual {
		return a.bybitLinearPosition(client, symbol)
	}
	if client, ok := a.client.(*ccxt.Okx); ok && a.authenticated && a.perpetual {
		market := a.markets[symbol]
		id, size := text(market.Id), number(market.ContractSize)
		if id == "" || !market.Swap || market.Linear == nil || !*market.Linear || text(market.Settle) != "USDT" || !size.IsPositive() {
			return exchange.Position{}, errors.New("OKX USDT perpetual instrument not loaded")
		}
		return okxDemoPosition(client, id, size)
	}
	positions, err := a.client.FetchPositions(ccxt.WithFetchPositionsSymbols([]string{symbol}))
	if err != nil {
		return exchange.Position{}, err
	}
	var result exchange.Position
	for _, p := range positions {
		if text(p.Symbol) != symbol {
			continue
		}
		if p.Hedged != nil && *p.Hedged {
			result.Hedged = true
		}
		contracts := number(p.Contracts)
		if contracts.IsZero() {
			continue
		}
		size := number(p.ContractSize)
		if !size.IsPositive() {
			return exchange.Position{}, errors.New("missing position contract size")
		}
		q := contracts.Abs().Mul(size)
		switch text(p.Side) {
		case "short":
			q = q.Neg()
		case "long":
		default:
			return exchange.Position{}, errors.New("unrecognized position side")
		}
		result.BaseQuantity = result.BaseQuantity.Add(q)
		mode := text(p.MarginMode)
		if result.MarginMode != "" && mode != result.MarginMode {
			return exchange.Position{}, errors.New("inconsistent position margin mode")
		}
		result.MarginMode = mode
	}
	return result, nil
}

func (a *Adapter) OneWay(symbol string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if client, ok := a.client.(*ccxt.Bybit); ok && a.authenticated && a.perpetual {
		p, err := a.bybitLinearPosition(client, symbol)
		return err == nil && !p.Hedged, err
	}
	if client, ok := a.client.(*ccxt.Okx); ok && a.authenticated && a.perpetual {
		return okxDemoOneWay(client)
	}
	if a.venue == "bybit" {
		positions, err := a.client.FetchPositions(ccxt.WithFetchPositionsSymbols([]string{symbol}))
		if err != nil {
			return false, err
		}
		verified := false
		for _, p := range positions {
			if text(p.Symbol) != symbol || p.Hedged == nil {
				continue
			}
			if *p.Hedged {
				return false, nil
			}
			verified = true
		}
		if !verified {
			return false, errors.New("could not verify Bybit position mode")
		}
		return true, nil
	}
	mode, err := a.client.FetchPositionMode(ccxt.WithFetchPositionModeSymbol(symbol))
	if err != nil {
		return false, err
	}
	if mode.Hedged == nil {
		return false, errors.New("could not verify exchange position mode")
	}
	return !*mode.Hedged, nil
}

func (a *Adapter) SetLeverage(symbol, marginMode string, leverage int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.authenticated || !a.perpetual || a.portfolioMargin || leverage < 1 || (marginMode != "cross" && marginMode != "isolated") {
		return errors.New("invalid leverage request")
	}
	_, err := a.client.SetLeverage(leverage, ccxt.WithSetLeverageSymbol(symbol), ccxt.WithSetLeverageParams(map[string]any{"marginMode": marginMode}))
	return err
}

var validID = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

func (a *Adapter) PlaceOrder(r exchange.OrderRequest) (exchange.Order, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.authenticated || !validID.MatchString(r.ClientID) || (r.Side != "buy" && r.Side != "sell") ||
		(r.Type != "market" && r.Type != "limit") || (!a.perpetual && r.ReduceOnly) {
		return exchange.Order{}, errors.New("invalid exchange order request")
	}
	if a.portfolioMargin {
		return a.placePortfolioOrder(r)
	}
	if r.PositionSide != "" {
		return exchange.Order{}, errors.New("explicit position side requires portfolio margin")
	}
	params := map[string]any{"clientOrderId": r.ClientID}
	if a.perpetual {
		if r.MarginMode != "cross" && r.MarginMode != "isolated" {
			return exchange.Order{}, errors.New("margin mode required")
		}
		params["reduceOnly"] = r.ReduceOnly
		params["hedged"] = false
		if a.venue == "okx" {
			if r.MarginMode != "cross" {
				return exchange.Order{}, errors.New("OKX Demo perpetual requires cross margin")
			}
			params["tdMode"] = "cross"
			params["posSide"] = "net"
		}
		if a.venue == "bybit" {
			params["positionIdx"] = 0
		}
	}
	if !a.perpetual && r.Type == "market" && r.Side == "buy" {
		cost, err := sdkAmount(r.QuoteCost)
		if err != nil {
			return exchange.Order{}, err
		}
		o, err := a.client.CreateMarketBuyOrderWithCost(r.Symbol, cost, ccxt.WithCreateMarketBuyOrderWithCostParams(params))
		return normalizedOrder(o), err
	}
	amount, err := sdkAmount(r.Amount)
	if err != nil {
		return exchange.Order{}, err
	}
	options := []ccxt.CreateOrderOptions{ccxt.WithCreateOrderParams(params)}
	if r.Type == "limit" {
		price, err := sdkAmount(r.Price)
		if err != nil {
			return exchange.Order{}, err
		}
		options = append(options, ccxt.WithCreateOrderPrice(price))
	}
	o, err := a.client.CreateOrder(r.Symbol, r.Type, r.Side, amount, options...)
	return normalizedOrder(o), err
}

func (a *Adapter) GetOrder(symbol, exchangeID, clientID string) (exchange.Order, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if client, ok := a.client.(*ccxt.Bybit); ok && a.authenticated {
		market, exists := a.markets[symbol]
		if !exists || market.Id == nil || (!a.perpetual && !market.Spot) ||
			(a.perpetual && (!market.Swap || market.Linear == nil || !*market.Linear || text(market.Settle) != "USDT")) {
			return exchange.Order{}, errors.New("Bybit instrument not loaded")
		}
		category := "spot"
		if a.perpetual {
			category = "linear"
		}
		return bybitOrder(client, category, *market.Id, exchangeID, clientID)
	}
	if a.portfolioMargin {
		return a.portfolioOrder(symbol, exchangeID, clientID, false)
	}
	options := []ccxt.FetchOrderOptions{ccxt.WithFetchOrderSymbol(symbol)}
	if exchangeID == "" {
		if !validID.MatchString(clientID) {
			return exchange.Order{}, errors.New("invalid exchange order ID")
		}
		options = append(options, ccxt.WithFetchOrderParams(map[string]any{"clientOrderId": clientID}))
	}
	o, err := a.client.FetchOrder(exchangeID, options...)
	return normalizedOrder(o), err
}

func (a *Adapter) CancelOrder(symbol, exchangeID string) (exchange.Order, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.authenticated || exchangeID == "" {
		return exchange.Order{}, errors.New("exchange order ID required")
	}
	if a.portfolioMargin {
		return a.portfolioOrder(symbol, exchangeID, "", true)
	}
	o, err := a.client.CancelOrder(exchangeID, ccxt.WithCancelOrderSymbol(symbol))
	return normalizedOrder(o), err
}

func normalizedOrder(o ccxt.Order) exchange.Order {
	status := "unknown"
	switch text(o.Status) {
	case "closed":
		status = "filled"
	case "canceled", "expired":
		status = "cancelled"
	case "rejected":
		status = "rejected"
	case "open":
		status = "submitted"
		if number(o.Filled).IsPositive() {
			status = "partially_filled"
		}
	}
	return exchange.Order{ID: text(o.Id), ClientID: text(o.ClientOrderId), Status: status, Filled: number(o.Filled), Average: number(o.Average)}
}

func sdkAmount(d decimal.Decimal) (float64, error) {
	value, _ := d.Float64()
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || !decimal.NewFromFloat(value).Equal(d) {
		return 0, errors.New("exchange amount loses precision at SDK boundary")
	}
	return value, nil
}

func text(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func number(v *float64) decimal.Decimal {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return decimal.Zero
	}
	return decimal.NewFromFloat(*v)
}

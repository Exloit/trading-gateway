package exchange

// SpotAsset describes a trading wallet balance, not a derivative position.
// An empty Available or EstimatedValueUSDT means the venue did not supply
// a usable value, not a confirmed zero.
type SpotAsset struct {
	Asset              string `json:"asset"`
	Total              string `json:"total"`
	Available          string `json:"available,omitempty"`
	EstimatedValueUSDT string `json:"estimated_value_usdt,omitempty"`
	SkipEstimate       bool   `json:"-"` // e.g. a unified wallet with a reported liability
}

// SpotAccount is an administrative snapshot, never an input to trading.
type SpotAccount struct {
	AccountID           string      `json:"account_id"`
	Exchange            string      `json:"exchange"`
	Environment         string      `json:"environment"`
	ReadOnly            bool        `json:"read_only,omitempty"`
	Status              string      `json:"status"`
	UpdatedAt           int64       `json:"updated_at_ms"`
	Assets              []SpotAsset `json:"assets"`
	SharedWithAccountID string      `json:"shared_with_account_id,omitempty"`
}

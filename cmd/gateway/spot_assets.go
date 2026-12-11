package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/exchange/ccxtadapter"
	"trading-gateway/internal/exchange/okxpositions"
	"trading-gateway/internal/security"
)

const spotAssetsInterval = time.Minute

type spotInventoryAccount struct {
	id, venue, environment, network string
	enabled                         bool
	ciphertext                      []byte
}

func (a spotInventoryAccount) displayEnvironment() string {
	if a.environment == "testnet" && a.network == "demo" {
		return "demo"
	}
	return a.environment
}

func (a spotInventoryAccount) supported() bool {
	switch a.venue {
	case "binance":
		return a.environment == "testnet" && a.network == "demo" || a.environment == "live" && a.network == "testnet"
	case "bybit":
		return a.network == "testnet" && (a.environment == "live" || a.environment == "testnet")
	case "okx":
		return a.network == "testnet" && a.environment == "testnet" // OKX live is a separate file credential.
	default:
		return false
	}
}

// Use only in-memory credential digests to detect alias accounts. Different
// keys on the same exchange can point at different wallets, so do not infer
// shared balances from account names or sum them across account cards.
type spotWalletID struct {
	venue, environment string
	credential         [32]byte
}

type spotCacheRef struct {
	revision [32]byte
	wallet   spotWalletID
}

type spotResult struct {
	status    string
	updatedAt int64
	rows      []exchange.SpotAsset
}

type spotState struct {
	refs    map[string]spotCacheRef
	wallets map[spotWalletID]spotResult
	file    spotResult
}

type spotMonitor struct {
	db     *sql.DB
	vault  *security.Vault
	file   func(context.Context) ([]exchange.SpotAsset, error)
	query  func(context.Context, string, string, ccxtadapter.Credentials) ([]exchange.SpotAsset, error)
	prices func(context.Context, string) map[string]decimal.Decimal
	mu     sync.RWMutex
	state  spotState
}

func newSpotMonitor(db *sql.DB, vault *security.Vault, file func(context.Context) ([]exchange.SpotAsset, error)) *spotMonitor {
	public := newSpotPriceClient()
	return &spotMonitor{
		db: db, vault: vault, file: file,
		query: readSpotWallet,
		prices: func(ctx context.Context, venue string) map[string]decimal.Decimal {
			return spotPrices(ctx, public, venue)
		},
	}
}

func readSpotWallet(ctx context.Context, venue, env string, creds ccxtadapter.Credentials) ([]exchange.SpotAsset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if venue != "okx" {
		return ccxtadapter.SpotAssets(ctx, venue, env, creds)
	}
	if env != "testnet" {
		return nil, errors.New("OKX account does not have a registered Demo wallet")
	}
	client, err := okxpositions.NewDemo(creds.Key, creds.Secret, creds.Passphrase)
	if err != nil {
		return nil, err
	}
	return client.ListSpotAssets(ctx)
}

func (m *spotMonitor) inventory(ctx context.Context) ([]spotInventoryAccount, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, exchange, environment, network, enabled, encrypted_credentials
FROM exchange_accounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []spotInventoryAccount
	for rows.Next() {
		var a spotInventoryAccount
		if err := rows.Scan(&a.id, &a.venue, &a.environment, &a.network, &a.enabled, &a.ciphertext); err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

func readWalletCredential(vault *security.Vault, a spotInventoryAccount) (ccxtadapter.Credentials, [32]byte, error) {
	plain, err := vault.Open(a.id, a.ciphertext)
	if err != nil {
		return ccxtadapter.Credentials{}, [32]byte{}, err
	}
	defer clear(plain)
	var decoded struct {
		Key        string `json:"api_key"`
		Secret     string `json:"api_secret"`
		Passphrase string `json:"passphrase,omitempty"`
	}
	if err := json.Unmarshal(plain, &decoded); err != nil || decoded.Key == "" || decoded.Secret == "" {
		return ccxtadapter.Credentials{}, [32]byte{}, errors.New("invalid registered wallet credential")
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		return ccxtadapter.Credentials{}, [32]byte{}, err
	}
	defer clear(canonical)
	return ccxtadapter.Credentials{Key: decoded.Key, Secret: decoded.Secret, Passphrase: decoded.Passphrase}, sha256.Sum256(canonical), nil
}

// refresh owns read-only venue clients, never the order or position cache
// clients. One cycle is serial and shares public quote batches by exchange.
func (m *spotMonitor) refresh(ctx context.Context) {
	m.mu.RLock()
	prev := m.state
	m.mu.RUnlock()
	next := prev
	quotes := make(map[string]map[string]decimal.Decimal)
	result := func(venue string, last spotResult, rows []exchange.SpotAsset, err error, started time.Time) spotResult {
		if err != nil {
			last.status = "stale"
			return last
		}
		prices, requested := quotes[venue]
		if !requested {
			for _, row := range rows {
				if row.Asset != "USDT" && !row.SkipEstimate {
					prices = m.prices(ctx, venue)
					quotes[venue] = prices
					break
				}
			}
		}
		return spotResult{status: "ready", updatedAt: started.UnixMilli(), rows: estimateSpotAssets(rows, prices)}
	}
	if m.file != nil {
		started := time.Now()
		rows, err := m.file(ctx)
		next.file = result("okx", prev.file, rows, err, started)
	}
	if m.vault != nil {
		accounts, err := m.inventory(ctx)
		if err == nil {
			next.refs = make(map[string]spotCacheRef)
			next.wallets = make(map[spotWalletID]spotResult)
			for _, a := range accounts {
				if ctx.Err() != nil {
					return
				}
				if !a.enabled || !a.supported() {
					continue
				}
				creds, digest, err := readWalletCredential(m.vault, a)
				revision := sha256.Sum256(a.ciphertext)
				wallet := spotWalletID{venue: a.venue, environment: a.displayEnvironment(), credential: digest}
				if err != nil {
					// Invalid ciphertext must not inherit another wallet's last value.
					wallet.credential = revision
					next.wallets[wallet] = spotResult{status: "stale"}
				} else if _, queried := next.wallets[wallet]; !queried {
					started := time.Now()
					rows, err := m.query(ctx, wallet.venue, wallet.environment, creds)
					next.wallets[wallet] = result(wallet.venue, prev.wallets[wallet], rows, err, started)
				}
				next.refs[a.id] = spotCacheRef{revision: revision, wallet: wallet}
			}
		}
	}
	m.mu.Lock()
	m.state = next
	m.mu.Unlock()
}

func (m *spotMonitor) run(ctx context.Context) {
	m.refresh(ctx)
	tick := time.NewTicker(spotAssetsInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.refresh(ctx)
		}
	}
}

func (m *spotMonitor) snapshots(ctx context.Context) ([]exchange.SpotAccount, error) {
	// Re-read metadata and ciphertext before serving so a disable or rotation
	// immediately hides an old snapshot, without waiting for the next poll.
	accounts, err := m.inventory(ctx)
	m.mu.RLock()
	state := m.state
	m.mu.RUnlock()
	out := make([]exchange.SpotAccount, 0, len(accounts)+1)
	now := time.Now()
	if m.file != nil {
		a := exchange.SpotAccount{AccountID: "okx-positions", Exchange: "okx", Environment: "live", ReadOnly: true}
		applySpotResult(&a, state.file, now)
		out = append(out, a)
	}
	primary := make(map[spotWalletID]string)
	for _, a := range accounts {
		snapshot := exchange.SpotAccount{AccountID: a.id, Exchange: a.venue, Environment: a.displayEnvironment(), Assets: []exchange.SpotAsset{}}
		ref, cached := state.refs[a.id]
		switch {
		case !a.enabled:
			snapshot.Status = "disabled"
		case !a.supported() || m.vault == nil:
			snapshot.Status = "unsupported"
		case !cached || ref.revision != sha256.Sum256(a.ciphertext):
			snapshot.Status = "syncing"
		default:
			applySpotResult(&snapshot, state.wallets[ref.wallet], now)
			if id, alias := primary[ref.wallet]; alias {
				snapshot.SharedWithAccountID = id
				snapshot.Assets = []exchange.SpotAsset{}
			} else {
				primary[ref.wallet] = a.id
			}
		}
		out = append(out, snapshot)
	}
	return out, err
}

func applySpotResult(out *exchange.SpotAccount, result spotResult, now time.Time) {
	out.UpdatedAt, out.Status = result.updatedAt, result.status
	if out.Status == "" {
		out.Status = "syncing"
	} else if out.Status == "ready" && now.Sub(time.UnixMilli(out.UpdatedAt)) > 3*spotAssetsInterval {
		out.Status = "stale"
	}
	out.Assets = append([]exchange.SpotAsset{}, result.rows...)
}

package webhook

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"trading-gateway/internal/executor"
	"trading-gateway/internal/security"
)

func ValidateStrategy(id string, secret string, bindings []Binding, keepSecret bool) error {
	if !identifier.MatchString(id) || (len(secret) < 32 && !(keepSecret && secret == "")) || len(secret) > 1024 ||
		len(bindings) == 0 || len(bindings) > 100 {
		return errors.New("invalid strategy identifier, secret or binding count")
	}
	seen := make(map[string]bool, len(bindings))
	for _, b := range bindings {
		if !identifier.MatchString(b.ID) || !identifier.MatchString(b.Account) || seen[b.ID] ||
			(b.Market != "spot" && b.Market != "usdt_perpetual") {
			return fmt.Errorf("invalid or duplicate binding %q", b.ID)
		}
		seen[b.ID] = true
		if b.AutoBybitSymbol && (b.Market != "usdt_perpetual" || len(b.Symbols) != 0) {
			return errors.New("automatic Bybit symbols require a perpetual route without explicit mappings")
		}
		if b.MarginBudgetOnly && b.Market != "usdt_perpetual" {
			return errors.New("margin budget only requires a USDT perpetual route")
		}
		if b.MarginMode != "" && (b.Market != "usdt_perpetual" || (b.MarginMode != "cross" && b.MarginMode != "isolated")) {
			return errors.New("invalid binding margin mode")
		}
		if b.Leverage < 0 || b.Leverage > 125 || (b.Market == "spot" && b.Leverage != 0) {
			return errors.New("invalid binding leverage")
		}
		for src, dst := range b.Symbols {
			if !symbolPattern.MatchString(src) || !symbolPattern.MatchString(dst) {
				return errors.New("invalid binding symbol mapping")
			}
		}
		for _, value := range []string{b.MaxOrderNotional, b.MaxPosition} {
			if value != "" && !positive(value) {
				return errors.New("invalid binding maximum")
			}
		}
		switch executor.Mode(b.QuantityMode) {
		case "", executor.SignalQuantity:
			if b.QuantityValue != "" {
				return errors.New("signal quantity must come from the alert")
			}
		case executor.FixedQuantity, executor.FixedNotional, executor.FixedMargin, executor.BalancePercent:
			if !positive(b.QuantityValue) {
				return errors.New("invalid binding quantity")
			}
		case executor.TargetPosition:
			raw := b.QuantityValue
			if len(raw) > 0 && raw[0] == '-' {
				raw = raw[1:]
			}
			if !decimalPattern.MatchString(raw) {
				return errors.New("invalid target position")
			}
		default:
			return errors.New("unsupported binding quantity mode")
		}
	}
	return nil
}

// Seed inserts configured strategies on first creation. For existing strategies it only
// backfills missing ciphertext when the configured Secret still matches the stored digest.
func Seed(ctx context.Context, db *sql.DB, strategies map[string]Strategy, vault *security.Vault) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, strategy := range strategies {
		if err := ValidateStrategy(id, strategy.Secret, strategy.Bindings, false); err != nil {
			return fmt.Errorf("validate strategy %q: %w", id, err)
		}
		routes, err := json.Marshal(strategy.Bindings)
		if err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(strategy.Secret))
		var encrypted []byte
		if vault != nil {
			encrypted, err = vault.SealStrategySecret(id, strategy.Secret)
			if err != nil {
				return fmt.Errorf("encrypt configured strategy %q: %w", id, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO strategies (id,enabled,secret_digest,bindings,encrypted_webhook_secret)
VALUES (?,1,?,?,?) ON CONFLICT(id) DO UPDATE SET encrypted_webhook_secret=excluded.encrypted_webhook_secret
WHERE excluded.encrypted_webhook_secret IS NOT NULL AND strategies.encrypted_webhook_secret IS NULL
AND strategies.secret_digest=excluded.secret_digest`, id, digest[:], string(routes), encrypted); err != nil {
			return err
		}
	}
	return tx.Commit()
}

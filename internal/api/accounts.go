package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"trading-gateway/internal/security"
)

var accountID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

type LiveAccount struct {
	Exchange        string
	PortfolioMargin bool
}

type account struct {
	Cursor          int64  `json:"cursor"`
	ID              string `json:"id"`
	Name            string `json:"name"`
	Exchange        string `json:"exchange"`
	Environment     string `json:"environment"`
	Network         string `json:"network"`
	PortfolioMargin bool   `json:"portfolio_margin"`
	Enabled         bool   `json:"enabled"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type credentials struct {
	APIKey     string `json:"api_key"`
	APISecret  string `json:"api_secret"`
	Passphrase string `json:"passphrase,omitempty"`
}

func scanAccount(s scanner) (account, error) {
	var a account
	err := s.Scan(&a.Cursor, &a.ID, &a.Name, &a.Exchange, &a.Environment, &a.Network, &a.PortfolioMargin, &a.Enabled, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func putAccount(db *sql.DB, vault *security.Vault, update bool, liveAccounts map[string]LiveAccount) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if vault == nil {
			output(w, http.StatusServiceUnavailable, map[string]string{"code": "master_key_unavailable"})
			return
		}
		var input struct {
			ID              string `json:"id"`
			Name            string `json:"name"`
			Exchange        string `json:"exchange"`
			Environment     string `json:"environment"`
			Network         string `json:"network"`
			PortfolioMargin bool   `json:"portfolio_margin"`
			Enabled         bool   `json:"enabled"`
			credentials
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_json"})
			return
		}
		if update {
			id := r.PathValue("id")
			if input.ID != "" && input.ID != id {
				output(w, http.StatusUnprocessableEntity, map[string]string{"code": "account_id_mismatch"})
				return
			}
			input.ID = id
		}
		if input.Network == "" {
			input.Network = "testnet"
		}
		if (input.Network != "testnet" && (input.Network != "demo" || input.Exchange != "binance" || input.Environment != "testnet")) ||
			!accountID.MatchString(input.ID) || strings.TrimSpace(input.Name) == "" || len(input.Name) > 128 ||
			(input.Exchange != "binance" && input.Exchange != "bybit" && input.Exchange != "okx") ||
			(input.Environment != "testnet" && input.Environment != "live") ||
			(input.PortfolioMargin && (input.Exchange != "binance" || input.Environment != "live")) ||
			(input.Environment == "live" && (input.Exchange == "okx" ||
				(input.Enabled && liveAccounts[input.ID] != (LiveAccount{Exchange: input.Exchange, PortfolioMargin: input.PortfolioMargin})))) ||
			input.APIKey == "" || input.APISecret == "" || (input.Exchange == "okx" && input.Passphrase == "") {
			output(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_account"})
			return
		}
		plaintext, err := json.Marshal(input.credentials)
		if err != nil {
			unavailable(w)
			return
		}
		defer clear(plaintext)
		encrypted, err := vault.Seal(input.ID, plaintext)
		if err != nil {
			unavailable(w)
			return
		}
		ctx := r.Context()
		var result sql.Result
		if update {
			result, err = db.ExecContext(ctx, `UPDATE exchange_accounts SET name=?,enabled=?,
    encrypted_credentials=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND network=? AND exchange=? AND environment=? AND portfolio_margin=?
      AND NOT EXISTS (SELECT 1 FROM execution_tasks
        WHERE account_id=exchange_accounts.id AND status IN ('processing','reconciling'))`, input.Name, input.Enabled, encrypted, input.ID, input.Network, input.Exchange, input.Environment, input.PortfolioMargin)
		} else {
			result, err = db.ExecContext(ctx, `INSERT INTO exchange_accounts (id,name,exchange,environment,network,portfolio_margin,enabled,encrypted_credentials)
    VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, input.ID, input.Name, input.Exchange, input.Environment, input.Network, input.PortfolioMargin, input.Enabled, encrypted)
		}
		if err != nil {
			unavailable(w)
			return
		}
		affected, err := result.RowsAffected()
		if err != nil {
			unavailable(w)
			return
		}
		if affected == 0 {
			if update {
				var existingNetwork, existingExchange, existingEnvironment string
				var existingPortfolioMargin bool
				err := db.QueryRowContext(ctx, "SELECT network,exchange,environment,portfolio_margin FROM exchange_accounts WHERE id=?", input.ID).Scan(&existingNetwork, &existingExchange, &existingEnvironment, &existingPortfolioMargin)
				if err == sql.ErrNoRows {
					output(w, http.StatusNotFound, map[string]string{"code": "account_not_found"})
				} else if err != nil {
					unavailable(w)
				} else if existingNetwork != input.Network {
					output(w, http.StatusConflict, map[string]string{"code": "account_network_is_immutable"})
				} else if existingExchange != input.Exchange || existingEnvironment != input.Environment || existingPortfolioMargin != input.PortfolioMargin {
					output(w, http.StatusConflict, map[string]string{"code": "account_venue_is_immutable"})
				} else {
					output(w, http.StatusConflict, map[string]string{"code": "account_has_active_tasks"})
				}
			} else {
				output(w, http.StatusConflict, map[string]string{"code": "account_exists"})
			}
			return
		}
		status := http.StatusCreated
		if update {
			status = http.StatusOK
		}
		output(w, status, map[string]string{"id": input.ID})
	}
}

// setAccountStatus changes eligibility without re-reading or replacing credentials.
func setAccountStatus(db *sql.DB, liveAccounts map[string]LiveAccount) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if !consoleInput(w, r, &input) {
			return
		}
		id := r.PathValue("id")
		if input.Enabled == nil || !accountID.MatchString(id) {
			consoleError(w, http.StatusUnprocessableEntity, "invalid_account_status")
			return
		}
		ctx := r.Context()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			unavailable(w)
			return
		}
		defer tx.Rollback()
		live := liveAccounts[id]
		// The conditional update serializes the check with task claims and other writers.
		result, err := tx.ExecContext(ctx, `UPDATE exchange_accounts SET enabled=?,updated_at=CURRENT_TIMESTAMP
WHERE id=? AND enabled<>?
  AND (NOT ? OR environment<>'live' OR (exchange=? AND portfolio_margin=?))
  AND NOT EXISTS (SELECT 1 FROM execution_tasks WHERE account_id=exchange_accounts.id
     AND status IN ('processing','reconciling'))`, *input.Enabled, id, *input.Enabled, *input.Enabled, live.Exchange, live.PortfolioMargin)
		if err != nil {
			unavailable(w)
			return
		}
		affected, err := result.RowsAffected()
		if err != nil {
			unavailable(w)
			return
		}
		if affected == 0 {
			var enabled, pm bool
			var environment, exchange string
			err := tx.QueryRowContext(ctx, "SELECT enabled,environment,exchange,portfolio_margin FROM exchange_accounts WHERE id=?", id).
				Scan(&enabled, &environment, &exchange, &pm)
			switch {
			case err == sql.ErrNoRows:
				consoleError(w, http.StatusNotFound, "account_not_found")
			case err != nil:
				unavailable(w)
			case enabled == *input.Enabled:
				output(w, http.StatusOK, map[string]bool{"enabled": enabled})
			case *input.Enabled && environment == "live" && live != (LiveAccount{Exchange: exchange, PortfolioMargin: pm}):
				consoleError(w, http.StatusConflict, "account_worker_not_configured")
			default:
				consoleError(w, http.StatusConflict, "account_has_active_tasks")
			}
			return
		}
		if actor, _ := ctx.Value(consoleActorKey{}).(string); actor != "" {
			operation := "account_disable"
			if *input.Enabled {
				operation = "account_enable"
			}
			if err := logConsoleChange(ctx, tx, actor, operation, id); err != nil {
				unavailable(w)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]bool{"enabled": *input.Enabled})
	}
}

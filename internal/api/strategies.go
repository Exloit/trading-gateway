package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"

	"trading-gateway/internal/security"
	"trading-gateway/internal/webhook"
)

type strategyEntry struct {
	Cursor    int64           `json:"cursor"`
	ID        string          `json:"id"`
	Enabled   bool            `json:"enabled"`
	Bindings  json.RawMessage `json:"bindings"`
	CreatedAt string          `json:"created_at"`
	UpdatedAt string          `json:"updated_at"`
}

func scanStrategy(s scanner) (strategyEntry, error) {
	var entry strategyEntry
	var bindings string
	err := s.Scan(&entry.Cursor, &entry.ID, &entry.Enabled, &bindings, &entry.CreatedAt, &entry.UpdatedAt)
	entry.Bindings = json.RawMessage(bindings)
	return entry, err
}

func putStrategy(db *sql.DB, vault *security.Vault, adminDigest [32]byte, notificationDigests map[string][32]byte, update bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID       string            `json:"id"`
			Secret   string            `json:"secret"`
			Enabled  *bool             `json:"enabled"`
			Bindings []webhook.Binding `json:"bindings"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			output(w, http.StatusBadRequest, map[string]string{"code": "invalid_json"})
			return
		}
		if update {
			id := r.PathValue("id")
			if input.ID != "" && input.ID != id {
				output(w, http.StatusUnprocessableEntity, map[string]string{"code": "strategy_id_mismatch"})
				return
			}
			input.ID = id
		}
		digest := sha256.Sum256([]byte(input.Secret))
		if webhook.ValidateStrategy(input.ID, input.Secret, input.Bindings, update) != nil || digest == adminDigest ||
			(update && input.Enabled == nil) {
			output(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_strategy"})
			return
		}
		for _, notificationDigest := range notificationDigests {
			if digest == notificationDigest {
				output(w, http.StatusUnprocessableEntity, map[string]string{"code": "invalid_strategy"})
				return
			}
		}
		routes, err := json.Marshal(input.Bindings)
		if err != nil {
			unavailable(w)
			return
		}
		var encrypted []byte
		if input.Secret != "" && vault != nil {
			encrypted, err = vault.SealStrategySecret(input.ID, input.Secret)
			if err != nil {
				unavailable(w)
				return
			}
		}
		enabled := input.Enabled == nil || *input.Enabled
		ctx := r.Context()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			unavailable(w)
			return
		}
		defer tx.Rollback()
		const allowBinding = `(NOT ? OR NOT EXISTS (
SELECT 1 FROM json_each(?) route JOIN exchange_accounts a ON a.id=json_extract(route.value,'$.Account')
WHERE a.enabled=0))`
		var result sql.Result
		if update {
			result, err = tx.ExecContext(ctx, `UPDATE strategies
SET enabled=?,bindings=?,secret_digest=CASE WHEN ? THEN ? ELSE secret_digest END,
    encrypted_webhook_secret=CASE WHEN ? THEN ? ELSE encrypted_webhook_secret END,updated_at=CURRENT_TIMESTAMP
WHERE id=? AND `+allowBinding, enabled, string(routes), input.Secret != "", digest[:], input.Secret != "", encrypted, input.ID, enabled, string(routes))
		} else {
			result, err = tx.ExecContext(ctx, `INSERT INTO strategies (id,enabled,secret_digest,bindings,encrypted_webhook_secret)
SELECT ?,?,?,?,? WHERE `+allowBinding+` ON CONFLICT(id) DO NOTHING`, input.ID, enabled, digest[:], string(routes), encrypted, enabled, string(routes))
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
		status := http.StatusCreated
		if update {
			status = http.StatusOK
		}
		response := map[string]string{"id": input.ID}
		if affected == 0 {
			var strategyExists, allowed bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM strategies WHERE id=?), `+allowBinding,
				input.ID, enabled, string(routes)).Scan(&strategyExists, &allowed)
			if err != nil {
				unavailable(w)
				return
			}
			switch {
			case update && !strategyExists:
				status = http.StatusNotFound
			case !allowed:
				status = http.StatusConflict
				response["code"] = "strategy_account_disabled"
			default:
				status = http.StatusConflict
			}
		}
		if actor, _ := ctx.Value(consoleActorKey{}).(string); actor != "" {
			operation := "strategy_create"
			if update {
				operation = "strategy_update"
				if input.Secret != "" {
					operation = "strategy_update_and_rotate_secret"
				}
			}
			if affected == 0 {
				_, err = tx.ExecContext(ctx, "INSERT INTO console_audit (actor,operation,target,result) VALUES (?,?,?,'rejected')",
					actor, operation, input.ID)
			} else {
				err = logConsoleChange(ctx, tx, actor, operation, input.ID)
			}
			if err != nil {
				unavailable(w)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			unavailable(w)
			return
		}
		output(w, status, response)
	}
}

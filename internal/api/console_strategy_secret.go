package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"

	"trading-gateway/internal/security"
)

// This endpoint is only registered on the console listener, not on the admin or Webhook API.
func copyStrategySecret(db *sql.DB, vault *security.Vault) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !accountID.MatchString(id) {
			consoleError(w, http.StatusBadRequest, "invalid_id")
			return
		}
		if vault == nil {
			consoleError(w, http.StatusServiceUnavailable, "master_key_unavailable")
			return
		}
		var input struct {
			Secret string `json:"secret"`
		}
		restore := r.ContentLength != 0
		if restore {
			if !consoleInput(w, r, &input) {
				return
			}
			if len(input.Secret) < 32 || len(input.Secret) > 1024 {
				consoleError(w, http.StatusUnprocessableEntity, "strategy_secret_mismatch")
				return
			}
		}
		ctx := r.Context()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			unavailable(w)
			return
		}
		defer tx.Rollback()
		var encrypted, storedDigest []byte
		err = tx.QueryRowContext(ctx, `SELECT encrypted_webhook_secret,secret_digest FROM strategies WHERE id=?`, id).
			Scan(&encrypted, &storedDigest)
		if errors.Is(err, sql.ErrNoRows) {
			consoleError(w, http.StatusNotFound, "strategy_not_found")
			return
		}
		if err != nil {
			unavailable(w)
			return
		}
		var secret []byte
		operation := "strategy_secret_read"
		if restore {
			// Verify the current Secret before storing a copy. Do not change routing or authentication.
			secret = []byte(input.Secret)
			defer clear(secret)
			digest := sha256.Sum256(secret)
			if subtle.ConstantTimeCompare(digest[:], storedDigest) != 1 {
				consoleError(w, http.StatusUnprocessableEntity, "strategy_secret_mismatch")
				return
			}
			encrypted, err = vault.SealStrategySecret(id, input.Secret)
			if err != nil {
				unavailable(w)
				return
			}
			if _, err := tx.ExecContext(ctx, `UPDATE strategies SET encrypted_webhook_secret=? WHERE id=?`, encrypted, id); err != nil {
				unavailable(w)
				return
			}
			operation = "strategy_secret_restore"
		} else {
			if len(encrypted) == 0 {
				consoleError(w, http.StatusConflict, "strategy_secret_not_saved")
				return
			}
			secret, err = vault.OpenStrategySecret(id, encrypted)
			if err != nil {
				consoleError(w, http.StatusConflict, "strategy_secret_not_saved")
				return
			}
			defer clear(secret)
			// An older gateway can rotate the digest without updating the ciphertext.
			digest := sha256.Sum256(secret)
			if subtle.ConstantTimeCompare(digest[:], storedDigest) != 1 {
				consoleError(w, http.StatusConflict, "strategy_secret_not_saved")
				return
			}
		}
		actor, _ := ctx.Value(consoleActorKey{}).(string)
		if actor == "" {
			actor = "local-console"
		}
		if err := logConsoleChange(ctx, tx, actor, operation, id); err != nil {
			unavailable(w)
			return
		}
		if err := tx.Commit(); err != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string]string{"secret": string(secret)})
	}
}

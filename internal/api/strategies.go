package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"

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

func putStrategy(db *sql.DB, adminDigest [32]byte, notificationDigests map[string][32]byte, update bool) http.HandlerFunc {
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
		enabled := input.Enabled == nil || *input.Enabled
		ctx := r.Context()
		var dbWriter interface {
			ExecContext(context.Context, string, ...any) (sql.Result, error)
		} = db
		var tx *sql.Tx
		actor, _ := ctx.Value(consoleActorKey{}).(string)
		if actor != "" {
			tx, err = db.BeginTx(ctx, nil)
			if err != nil {
				unavailable(w)
				return
			}
			defer tx.Rollback()
			dbWriter = tx
		}
		var result sql.Result
		if update {
			result, err = dbWriter.ExecContext(ctx, `UPDATE strategies
    SET enabled=?,bindings=?,secret_digest=CASE WHEN ? THEN ? ELSE secret_digest END,updated_at=CURRENT_TIMESTAMP
    WHERE id=?`, enabled, string(routes), input.Secret != "", digest[:], input.ID)
		} else {
			result, err = dbWriter.ExecContext(ctx, `INSERT INTO strategies (id,enabled,secret_digest,bindings)
     VALUES (?,?,?,?) ON CONFLICT(id) DO NOTHING`, input.ID, enabled, digest[:], string(routes))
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
		if affected == 0 {
			if update {
				status = http.StatusNotFound
			} else {
				status = http.StatusConflict
			}
		}
		if tx != nil {
			operation := "strategy_create"
			if update {
				operation = "strategy_update"
				if input.Secret != "" {
					operation = "strategy_update_and_rotate_secret"
				}
			}
			if affected == 0 {
				_ = tx.Rollback()
				_, _ = db.ExecContext(ctx, "INSERT INTO console_audit (actor,operation,target,result) VALUES (?,?,?,'rejected')",
					actor, operation, input.ID)
			} else if err := logConsoleChange(ctx, tx, actor, operation, input.ID); err != nil || tx.Commit() != nil {
				unavailable(w)
				return
			}
		}
		output(w, status, map[string]string{"id": input.ID})
	}
}

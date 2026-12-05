package api

import (
	"context"
	"database/sql"
	"net/http"
)

func logConsoleChange(ctx context.Context, tx *sql.Tx, actor, operation, target string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO console_audit (actor,operation,target,result) VALUES (?,?,?,'success')", actor, operation, target)
	return err
}

func (a *consoleAuth) register(mux *http.ServeMux) {
	type user struct {
		Username string `json:"username"`
		Enabled  bool   `json:"enabled"`
	}
	mux.HandleFunc("GET /console-api/users", func(w http.ResponseWriter, r *http.Request) {
		rows, err := a.db.QueryContext(r.Context(), "SELECT username,enabled FROM console_admins ORDER BY username")
		if err != nil {
			unavailable(w)
			return
		}
		defer rows.Close()
		items := []user{}
		for rows.Next() {
			var item user
			if err := rows.Scan(&item.Username, &item.Enabled); err != nil {
				unavailable(w)
				return
			}
			items = append(items, item)
		}
		if rows.Err() != nil {
			unavailable(w)
			return
		}
		output(w, http.StatusOK, map[string][]user{"items": items})
	})
	mux.HandleFunc("POST /console-api/users", a.changeUser)
	type audit struct {
		Cursor    int64  `json:"cursor"`
		Actor     string `json:"actor"`
		Operation string `json:"operation"`
		Target    string `json:"target"`
		Result    string `json:"result"`
		CreatedAt string `json:"created_at"`
	}
	mux.HandleFunc("GET /console-api/audit", list(a.db, `SELECT id,actor,operation,target,result,created_at FROM
(SELECT * FROM console_audit ORDER BY id DESC LIMIT 500) WHERE id>? ORDER BY id LIMIT ?`, func(s scanner) (audit, error) {
		var item audit
		err := s.Scan(&item.Cursor, &item.Actor, &item.Operation, &item.Target, &item.Result, &item.CreatedAt)
		return item, err
	}))
}

func (a *consoleAuth) changeUser(w http.ResponseWriter, r *http.Request) {
	var input struct{ Username, Password, Operation string }
	if !consoleInput(w, r, &input) {
		return
	}
	if !consoleUsername.MatchString(input.Username) {
		consoleError(w, http.StatusUnprocessableEntity, "invalid_username")
		return
	}
	var hash []byte
	if input.Operation == "create" || input.Operation == "reset" {
		var err error
		hash, err = consolePassword(input.Username, input.Password)
		if err != nil {
			consoleError(w, http.StatusUnprocessableEntity, "invalid_password")
			return
		}
	}
	ctx := r.Context()
	actor := ctx.Value(consoleActorKey{}).(string)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	var affected sql.Result
	switch input.Operation {
	case "create":
		affected, err = tx.ExecContext(ctx, "INSERT INTO console_admins(username,password_hash) VALUES (?,?) ON CONFLICT(username) DO NOTHING", input.Username, hash)
	case "reset":
		affected, err = tx.ExecContext(ctx, "UPDATE console_admins SET password_hash=? WHERE username=?", hash, input.Username)
	case "enable":
		affected, err = tx.ExecContext(ctx, "UPDATE console_admins SET enabled=1 WHERE username=? AND enabled=0", input.Username)
	case "disable":
		affected, err = tx.ExecContext(ctx, `UPDATE console_admins SET enabled=0 WHERE username=? AND enabled=1
AND (SELECT COUNT(*) FROM console_admins WHERE enabled=1)>1`, input.Username)
	default:
		consoleError(w, http.StatusUnprocessableEntity, "invalid_operation")
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	n, err := affected.RowsAffected()
	if err != nil {
		unavailable(w)
		return
	}
	if n != 1 {
		_ = tx.Rollback()
		_, _ = a.db.ExecContext(ctx, "INSERT INTO console_audit (actor,operation,target,result) VALUES (?,?,?,'rejected')",
			actor, "admin_"+input.Operation, input.Username)
		consoleError(w, http.StatusConflict, "admin_change_rejected")
		return
	}
	if input.Operation == "reset" || input.Operation == "disable" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM console_sessions WHERE username=?", input.Username); err != nil {
			unavailable(w)
			return
		}
	}
	if err := logConsoleChange(ctx, tx, actor, "admin_"+input.Operation, input.Username); err != nil || tx.Commit() != nil {
		unavailable(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

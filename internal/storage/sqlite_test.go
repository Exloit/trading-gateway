package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenConfiguresEachConnection(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	first, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, query := range []struct{ pragma, want string }{
		{"journal_mode", "wal"}, {"synchronous", "2"}, {"busy_timeout", "5000"}, {"foreign_keys", "1"},
	} {
		var a, b string
		if err := first.QueryRowContext(ctx, "PRAGMA "+query.pragma).Scan(&a); err != nil {
			t.Fatal(err)
		}
		if err := second.QueryRowContext(ctx, "PRAGMA "+query.pragma).Scan(&b); err != nil {
			t.Fatal(err)
		}
		if a != query.want || b != query.want {
			t.Errorf("%s = (%s, %s), want %s on both", query.pragma, a, b, query.want)
		}
	}
}

func TestMigratePersistsSchemaAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "gateway.db")
	for i := 0; i < 2; i++ {
		db, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := Migrate(ctx, db); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var count int
		err = db.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations WHERE version = 1").Scan(&count)
		if err != nil || count != 1 {
			db.Close()
			t.Fatalf("migration records = %d, err = %v", count, err)
		}
		if i == 0 {
			_, err = db.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?)", "paused", "true")
		} else {
			var paused string
			err = db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", "paused").Scan(&paused)
			if err == nil && paused != "true" {
				t.Errorf("paused setting = %q, want true", paused)
			}
		}
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

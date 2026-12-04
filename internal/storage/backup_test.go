package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestBackupIncludesCommittedWALAndProtectsDestination(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	db, err := Open(ctx, filepath.Join(folder, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO settings VALUES ('paused','true')"); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(folder, "snapshot.sqlite")
	if err := Backup(ctx, db, destination); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, db, destination); err == nil {
		t.Fatal("overwrote an existing backup")
	}
	copyDB, err := Open(ctx, destination)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var paused string
	if err := copyDB.QueryRow("SELECT value FROM settings WHERE key='paused'").Scan(&paused); err != nil || paused != "true" {
		t.Fatalf("restored paused = %q, %v", paused, err)
	}
}

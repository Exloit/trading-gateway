package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

// Backup writes a consistent SQLite snapshot and publishes it without replacing an existing file.
func Backup(ctx context.Context, db *sql.DB, destination string) error {
	absolute, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(absolute); err == nil {
		return fmt.Errorf("backup path already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(absolute), ".sqlite-backup-")
	if err != nil {
		return err
	}
	path := temp.Name()
	defer os.Remove(path)
	if err := temp.Close(); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return fmt.Errorf("write SQLite snapshot: %w", err)
	}
	temp, err = os.Open(path)
	if err != nil {
		return err
	}
	defer temp.Close()
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := os.Link(path, absolute); err != nil {
		return fmt.Errorf("publish SQLite snapshot: %w", err)
	}
	return nil
}

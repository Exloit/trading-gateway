package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClaimLeaseRecovery(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if _, err := db.Exec(`INSERT INTO webhook_alerts (id, strategy_id, signal_id, payload, received_at_ms, expires_at_ms)
  VALUES (1, 's', 'signal', '{}', ?, ?)`, now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks (alert_id, binding_id, account_id, market, status)
  VALUES (1, 'route', 'account', 'spot', 'pending')`); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	var wait sync.WaitGroup
	var first Lease
	for range 6 {
		wait.Go(func() {
			lease, err := Claim(ctx, db, now, 10*time.Second)
			if errors.Is(err, ErrQueueEmpty) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			if count.Add(1) == 1 {
				first = lease
			}
		})
	}
	wait.Wait()
	if count.Load() != 1 {
		t.Fatalf("claims = %d", count.Load())
	}
	renewed, err := Claim(ctx, db, now.Add(11*time.Second), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.ID != first.ID || renewed.Token == first.Token {
		t.Fatalf("invalid recovery lease %+v", renewed)
	}
	if err := Finish(ctx, db, first, now.Add(12*time.Second), ""); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale finish = %v", err)
	}
	if err := Finish(ctx, db, renewed, now.Add(12*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Claim(ctx, db, now.Add(13*time.Second), 10*time.Second); !errors.Is(err, ErrQueueEmpty) {
		t.Fatalf("completed task reappeared: %v", err)
	}
}

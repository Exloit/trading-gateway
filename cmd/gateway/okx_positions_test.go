package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"trading-gateway/internal/exchange"
)

func TestOKXPositionSnapshotReadOnlyAndStale(t *testing.T) {
	ctx := context.Background()
	var rows []exchange.PositionDetail
	var fetchErr error
	s := newOKXPositionSnapshot(func(ctx context.Context) ([]exchange.PositionDetail, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			t.Fatal("position query has no deadline")
		}
		return rows, fetchErr
	})
	before, ok := s.PositionSnapshot(ctx)
	if !ok || before.Status != "syncing" || before.UpdatedAt != 0 || before.Positions == nil || len(before.Positions) != 0 ||
		!before.ReadOnly || before.Exchange != "okx" || before.Environment != "live" || before.AccountID != "okx-positions" {
		t.Fatalf("initial snapshot: %+v", before)
	}
	first := time.Unix(1700000000, 0)
	rows = []exchange.PositionDetail{{Symbol: "BTC/USDT:USDT", Quantity: "0.01"}}
	s.refresh(ctx, first)
	ready, _ := s.PositionSnapshot(ctx)
	if ready.Status != "ready" || ready.UpdatedAt != first.UnixMilli() || len(ready.Positions) != 1 {
		t.Fatalf("first successful snapshot: %+v", ready)
	}
	ready.Positions[0].Quantity = "100"
	fetchErr = errors.New("fixture connection failure")
	s.refresh(ctx, first.Add(time.Minute))
	stale, _ := s.PositionSnapshot(ctx)
	if stale.Status != "stale" || stale.UpdatedAt != first.UnixMilli() || len(stale.Positions) != 1 || stale.Positions[0].Quantity != "0.01" {
		t.Fatalf("last known snapshot not preserved: %+v", stale)
	}
	rows, fetchErr = nil, nil
	next := first.Add(2 * time.Minute)
	s.refresh(ctx, next)
	flat, _ := s.PositionSnapshot(ctx)
	if flat.Status != "ready" || flat.UpdatedAt != next.UnixMilli() || flat.Positions == nil || len(flat.Positions) != 0 {
		t.Fatalf("successful empty snapshot: %+v", flat)
	}
}

func TestOKXPositionSnapshotIsOptIn(t *testing.T) {
	t.Setenv("TG_OKX_POSITIONS_CREDENTIALS_FILE", "")
	if s, err := configuredOKXPositions(); s != nil || err != nil {
		t.Fatal("OKX position reader was enabled without a credential file")
	}
}

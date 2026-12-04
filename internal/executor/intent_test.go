package executor

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/storage"
)

type ambiguousVenue struct {
	calls int
	db    *sql.DB
}

func (v *ambiguousVenue) PlaceOrder(req exchange.OrderRequest) (exchange.Order, error) {
	v.calls++
	var state string
	err := v.db.QueryRow("SELECT status FROM execution_intents WHERE client_order_id=?", req.ClientID).Scan(&state)
	if err != nil || state != "submitting" {
		return exchange.Order{}, errors.New("intent missing before submission")
	}
	return exchange.Order{}, errors.New("ambiguous network timeout")
}
func (v *ambiguousVenue) GetOrder(symbol, id, client string) (exchange.Order, error) {
	return exchange.Order{ID: "existing", ClientID: client, Status: "filled", Filled: n("0.1"), Average: n("100")}, nil
}

func TestAmbiguousSubmissionReconcilesWithoutResending(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "intents.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := db.Exec(`INSERT INTO webhook_alerts VALUES(1,'strategy','signal','{}',?,?)`, now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks (id,alert_id,binding_id,account_id,market,status)
  VALUES(1,1,'route','account','spot','pending')`); err != nil {
		t.Fatal(err)
	}
	lease, err := storage.Claim(ctx, db, now, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	venue := &ambiguousVenue{db: db}
	req := exchange.OrderRequest{Symbol: "BTC/USDT", Side: "buy", Type: "limit", Amount: n("0.1"), Price: n("100")}
	if err := Submit(ctx, db, venue, lease, req, now); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRow("SELECT status FROM execution_intents").Scan(&state); err != nil || state != "unknown" {
		t.Fatalf("ambiguous order = %q, %v", state, err)
	}
	if err := Submit(ctx, db, venue, lease, req, now); err == nil {
		t.Fatal("duplicate submit accepted")
	}
	if _, err := storage.Claim(ctx, db, now.Add(11*time.Second), time.Second); !errors.Is(err, storage.ErrQueueEmpty) {
		t.Fatalf("reconciliation task reappeared: %v", err)
	}
	if err := Reconcile(ctx, db, venue, lease.ID, now.Add(12*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT status FROM execution_intents").Scan(&state); err != nil || state != "filled" || venue.calls != 1 {
		t.Fatalf("reconciled order = %q, calls=%d, err=%v", state, venue.calls, err)
	}
}

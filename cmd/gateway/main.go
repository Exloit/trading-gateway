package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"trading-gateway/internal/api"
	"trading-gateway/internal/config"
	"trading-gateway/internal/security"
	"trading-gateway/internal/simulation"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func main() {
	backup := flag.String("backup", "", "write a SQLite snapshot to a new file and exit")
	flag.Parse()
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, *backup); err != nil {
		logger.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, backup string) error {
	cfg, strategies, err := config.Load()
	if err != nil {
		return err
	}
	path := cfg.Database
	if backup != "" {
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("open backup source: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create SQLite directory: %w", err)
	}
	db, err := storage.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	if backup != "" {
		return storage.Backup(ctx, db, backup)
	}
	if err := storage.Migrate(ctx, db); err != nil {
		return err
	}

	if err := simulation.Initialize(ctx, db, cfg.SimulatedAccounts); err != nil {
		return fmt.Errorf("initialize simulator: %w", err)
	}
	if err := webhook.Seed(ctx, db, strategies); err != nil {
		return fmt.Errorf("seed strategies: %w", err)
	}
	mux := http.NewServeMux()
	var vault *security.Vault
	if key := os.Getenv("TG_MASTER_KEY"); key != "" {
		vault, err = security.NewVault(key)
		if err != nil {
			return err
		}
	}
	api.Register(mux, db, cfg.AdminToken, vault)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := db.PingContext(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, `{"status":"unavailable"}`)
			return
		}
		fmt.Fprintln(w, `{"status":"ok"}`)
	})
	mux.Handle("POST /api/v1/webhook/{strategy_id}", webhook.NewPersistent(db, cfg.SignalWindow(), time.Now))
	addr := cfg.Listen
	server := &http.Server{
		Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	var workers sync.WaitGroup
	for id, account := range cfg.SimulatedAccounts {
		workers.Go(func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			syncTicker := time.NewTicker(time.Second)
			defer syncTicker.Stop()
			accounts := map[string]simulation.Account{id: account}
			for {
				select {
				case <-workerCtx.Done():
					return
				case <-syncTicker.C:
					if err := simulation.Sync(workerCtx, db, id, account, time.Now()); err != nil && workerCtx.Err() == nil {
						logger.Error("simulation order sync failed", "account", id)
					}
				case <-ticker.C:
					err := simulation.ProcessOne(workerCtx, db, accounts, time.Now())
					if err != nil && !errors.Is(err, storage.ErrQueueEmpty) && workerCtx.Err() == nil {
						logger.Error("simulation task failed", "account", id)
					}
				}
			}
		})
	}
	defer func() {
		stopWorker()
		workers.Wait()
	}()
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.ListenAndServe() }()
	logger.Info("gateway starting", "address", addr)
	select {
	case err := <-serverErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

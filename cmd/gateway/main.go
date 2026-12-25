package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"trading-gateway/internal/api"
	"trading-gateway/internal/config"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/exchange/ccxtadapter"
	"trading-gateway/internal/security"
	"trading-gateway/internal/simulation"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/testnet"
	"trading-gateway/internal/webhook"
)

func main() {
	backup := flag.String("backup", "", "write a SQLite snapshot to a new file and exit")
	initAdmin := flag.String("console-init-admin", "", "create the first console administrator with a password from stdin")
	flag.Parse()
	if *backup != "" && *initAdmin != "" {
		fmt.Fprintln(os.Stderr, "choose either a backup or console administrator initialization")
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger, *backup, *initAdmin); err != nil {
		logger.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger, backup, initAdmin string) error {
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

	if initAdmin != "" {
		password, err := io.ReadAll(io.LimitReader(os.Stdin, 74))
		if err != nil {
			return err
		}
		return api.InitConsoleAdmin(ctx, db, initAdmin, strings.TrimSuffix(string(password), "\n"))
	}
	feishu, err := webhook.NewFeishuSender(db, os.Getenv("TG_FEISHU_WEBHOOK_URL"), os.Getenv("TG_FEISHU_SYMBOL_NAMES"))
	if err != nil {
		return err
	}
	if err := simulation.Initialize(ctx, db, cfg.SimulatedAccounts); err != nil {
		return fmt.Errorf("initialize simulator: %w", err)
	}
	var vault *security.Vault
	if key := os.Getenv("TG_MASTER_KEY"); key != "" {
		vault, err = security.NewVault(key)
		if err != nil {
			return err
		}
	}
	if err := webhook.Seed(ctx, db, strategies, vault); err != nil {
		return fmt.Errorf("seed strategies: %w", err)
	}
	mux := http.NewServeMux()
	wrapWebhook := func(handler http.Handler) http.Handler { return handler }
	var requestLog *webhook.RequestLog
	if os.Getenv("TG_WEBHOOK_REQUEST_LOG") == "1" {
		requestLog = webhook.NewRequestLog(filepath.Join(filepath.Dir(path), "webhook-requests"), logger)
		defer requestLog.Close()
		requestLog.Prune(time.Now())
		wrapWebhook = requestLog.Wrap
	}
	if len(cfg.NotificationDigests) > 0 {
		if feishu == nil {
			return errors.New("notification channels require a Feishu webhook")
		}
		notifications, err := webhook.NewNotifications(ctx, db, cfg.NotificationDigests, cfg.SignalWindow(), time.Now)
		if err != nil {
			return err
		}
		mux.Handle("POST /api/v1/notify/{channel_id}", wrapWebhook(notifications))
	}
	var exchangeWorkers, positionWorkers []*testnet.Worker
	var positionSources []api.PositionSnapshotSource
	selected := make(map[string]string)
	liveAccounts := make(map[string]api.LiveAccount)
	liveEnabled := os.Getenv("TG_ENABLE_LIVE_TRADING") == "true"
	for _, entry := range []struct {
		venue, variable, environment string
		perpetual                    bool
		portfolioMargin              bool
	}{
		{"okx", "TG_OKX_SPOT_TESTNET_ACCOUNT", "testnet", false, false},
		{"okx", "TG_OKX_PERPETUAL_TESTNET_ACCOUNT", "testnet", true, false},
		{"bybit", "TG_BYBIT_SPOT_TESTNET_ACCOUNT", "testnet", false, false},
		{"bybit", "TG_BYBIT_PERPETUAL_TESTNET_ACCOUNT", "testnet", true, false},
		{"binance", "TG_BINANCE_SPOT_DEMO_ACCOUNT", "demo", false, false},
		{"binance", "TG_BINANCE_PERPETUAL_DEMO_ACCOUNT", "demo", true, false},
		{"binance", "TG_BINANCE_SPOT_LIVE_ACCOUNT", "live", false, false},
		{"binance", "TG_BINANCE_PERPETUAL_LIVE_ACCOUNT", "live", true, false},
		{"binance", "TG_BINANCE_PERPETUAL_PM_LIVE_ACCOUNT", "live", true, true},
		{"bybit", "TG_BYBIT_SPOT_LIVE_ACCOUNT", "live", false, false},
		{"bybit", "TG_BYBIT_PERPETUAL_LIVE_ACCOUNT", "live", true, false},
	} {
		account := os.Getenv(entry.variable)
		if account == "" {
			continue
		}
		if entry.environment == "live" && !liveEnabled {
			return errors.New("live account configured without TG_ENABLE_LIVE_TRADING=true")
		}
		if vault == nil || cfg.AdminToken == "" || !regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`).MatchString(account) {
			return errors.New("exchange worker requires valid account ID, admin token and master key")
		}
		if _, exists := cfg.SimulatedAccounts[account]; exists {
			return errors.New("exchange account ID conflicts with a simulated account")
		}
		// OKX Demo uses one trading account for both markets. Route by market
		// but keep the same account ID so the queue serializes its orders.
		if previous := selected[account]; previous != "" &&
			!(previous == "TG_OKX_SPOT_TESTNET_ACCOUNT" && entry.variable == "TG_OKX_PERPETUAL_TESTNET_ACCOUNT") {
			return errors.New("account configured for multiple workers")
		}
		selected[account] = entry.variable
		connect := func(encrypted []byte) (testnet.Venue, error) {
			cleartext, err := vault.Open(account, encrypted)
			if err != nil {
				return nil, errors.New("could not decrypt exchange credentials")
			}
			defer clear(cleartext)
			var credentials struct {
				Key        string `json:"api_key"`
				Secret     string `json:"api_secret"`
				Passphrase string `json:"passphrase"`
			}
			if err := json.Unmarshal(cleartext, &credentials); err != nil {
				return nil, errors.New("invalid stored exchange credentials")
			}
			adapterEnvironment := entry.environment
			if entry.portfolioMargin {
				adapterEnvironment = "live_pm"
			}
			venue, err := ccxtadapter.New(entry.venue, entry.perpetual, adapterEnvironment, ccxtadapter.Credentials{Key: credentials.Key, Secret: credentials.Secret, Passphrase: credentials.Passphrase})
			if err != nil {
				return nil, err
			}
			if err := venue.LoadMarkets(); err != nil {
				return nil, err
			}
			return venue, nil
		}
		var worker *testnet.Worker
		if entry.environment == "live" {
			liveAccounts[account] = api.LiveAccount{Exchange: entry.venue, PortfolioMargin: entry.portfolioMargin}
			worker = testnet.NewLive(db, account, entry.venue, entry.perpetual, entry.portfolioMargin, connect)
		} else if entry.environment == "demo" {
			worker = testnet.NewBinanceDemo(db, account, entry.perpetual, connect)
		} else if entry.perpetual {
			worker = testnet.NewTestnetPerpetual(db, account, entry.venue, connect)
		} else {
			worker = testnet.New(db, account, entry.venue, connect)
		}
		if entry.perpetual && cfg.RemoteLeverageLimit {
			worker.EnableLeverageLimit()
		}
		if worker.EnablePositionSync() {
			positionWorkers = append(positionWorkers, worker)
			positionSources = append(positionSources, worker)
		}
		exchangeWorkers = append(exchangeWorkers, worker)
	}
	okxPositions, err := configuredOKXPositions()
	if err != nil {
		return err
	}
	if okxPositions != nil {
		if cfg.AdminToken == "" {
			return errors.New("OKX position monitoring requires the gateway admin token")
		}
		positionSources = append(positionSources, okxPositions)
	}
	var monitor *spotMonitor
	var spotSnapshots api.SpotSnapshots
	if cfg.AdminToken != "" {
		var okxWallet func(context.Context) ([]exchange.SpotAsset, error)
		if okxPositions != nil {
			okxWallet = okxPositions.listSpot
		}
		monitor = newSpotMonitor(db, vault, okxWallet)
		spotSnapshots = monitor.snapshots
	}
	api.Register(mux, db, cfg.AdminToken, vault, liveAccounts, cfg.NotificationDigests, spotSnapshots, positionSources...)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := db.PingContext(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, `{"status":"unavailable"}`)
			return
		}
		fmt.Fprintln(w, `{"status":"ok"}`)
	})
	mux.Handle("POST /api/v1/webhook/{strategy_id}", wrapWebhook(webhook.NewPersistent(db, cfg.SignalWindow(), time.Now, feishu != nil)))
	addr := cfg.Listen
	server := &http.Server{
		Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	var workers sync.WaitGroup
	if requestLog != nil {
		workers.Go(func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-workerCtx.Done():
					return
				case now := <-ticker.C:
					requestLog.Prune(now)
				}
			}
		})
	}
	if feishu != nil {
		workers.Go(func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-workerCtx.Done():
					return
				case <-ticker.C:
					if err := feishu.Tick(workerCtx, time.Now()); err != nil && workerCtx.Err() == nil {
						logger.Warn("Feishu notification attempt failed")
					}
				}
			}
		})
	}
	for _, worker := range positionWorkers {
		workers.Go(func() { worker.RunPositionSync(workerCtx) })
	}
	if okxPositions != nil {
		workers.Go(func() { okxPositions.run(workerCtx) })
	}
	if monitor != nil && (vault != nil || okxPositions != nil) {
		workers.Go(func() { monitor.run(workerCtx) })
	}
	for _, exchangeWorker := range exchangeWorkers {
		workers.Go(func() {
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-workerCtx.Done():
					return
				case <-ticker.C:
					if err := exchangeWorker.Tick(workerCtx); err != nil && workerCtx.Err() == nil {
						logger.Error("exchange worker could not advance")
					}
				}
			}
		})
	}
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
	serverErr := make(chan error, 2)
	if os.Getenv("TG_CONSOLE_ENABLED") == "1" {
		if cfg.AdminToken == "" {
			return errors.New("console requires the gateway admin token")
		}
		handler := api.Console(mux, db, cfg.AdminToken, cfg.NotificationDigests, vault)
		if origin := os.Getenv("TG_CONSOLE_ORIGIN"); origin != "" {
			var recovery *api.OrderRecovery
			if requestLog != nil {
				recovery = &api.OrderRecovery{DB: db, LogDir: filepath.Join(filepath.Dir(path), "webhook-requests"),
					Window: cfg.SignalWindow(), Webhook: mux}
			}
			handler, err = api.WebConsole(mux, db, cfg.AdminToken, cfg.NotificationDigests, vault, origin, recovery)
			if err != nil {
				return err
			}
		}
		listener, err := net.Listen("tcp4", "127.0.0.1:8081")
		if err != nil {
			return fmt.Errorf("listen for console: %w", err)
		}
		console := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
			WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
		}
		defer console.Close()
		go func() { serverErr <- console.Serve(listener) }()
	}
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

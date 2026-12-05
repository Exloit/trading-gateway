package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"
	"trading-gateway/internal/simulation"
	"trading-gateway/internal/webhook"
)

type Config struct {
	NotificationChannels map[string]NotificationChannel `yaml:"notification_channels"`
	NotificationDigests  map[string][32]byte            `yaml:"-"`
	SimulatedAccounts    map[string]simulation.Account  `yaml:"simulated_accounts"`
	RemoteLeverageLimit  bool                           `yaml:"-"`
	AdminToken           string                         `yaml:"-"`
	Listen               string                         `yaml:"listen"`
	Database             string                         `yaml:"database"`
	SignalWindowSeconds  int                            `yaml:"signal_window_seconds"`
	Strategies           map[string]Strategy            `yaml:"strategies"`
}

type NotificationChannel struct {
	SecretEnv string `yaml:"secret_env"`
}

type Strategy struct {
	SecretEnv string            `yaml:"secret_env"`
	Bindings  []webhook.Binding `yaml:"bindings"`
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func Load() (Config, map[string]webhook.Strategy, error) {
	cfg := Config{Listen: "127.0.0.1:8080", Database: "data/trading.db", SignalWindowSeconds: 120}
	path := os.Getenv("TG_CONFIG")
	if path == "" {
		path = "config.yaml"
	}
	file, err := os.Open(path)
	if err == nil {
		defer file.Close()
		decoder := yaml.NewDecoder(file)
		decoder.KnownFields(true)
		if err := decoder.Decode(&cfg); err != nil {
			return cfg, nil, fmt.Errorf("read YAML configuration: %w", err)
		}
		if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
			return cfg, nil, errors.New("configuration must contain exactly one YAML document")
		}
	} else if os.Getenv("TG_CONFIG") != "" || !errors.Is(err, os.ErrNotExist) {
		return cfg, nil, fmt.Errorf("open configuration: %w", err)
	}
	if addr := os.Getenv("TG_LISTEN"); addr != "" {
		cfg.Listen = addr
	}
	if database := os.Getenv("TG_DATABASE"); database != "" {
		cfg.Database = database
	}
	if cfg.Listen == "" || cfg.Database == "" || cfg.SignalWindowSeconds < 1 || cfg.SignalWindowSeconds > 3600 {
		return cfg, nil, errors.New("listen and database must be set and signal_window_seconds must be between 1 and 3600")
	}

	switch os.Getenv("TG_ENABLE_LEVERAGE_LIMIT") {
	case "", "false":
	case "true":
		cfg.RemoteLeverageLimit = true
	default:
		return cfg, nil, errors.New("TG_ENABLE_LEVERAGE_LIMIT must be true or false")
	}

	cfg.AdminToken = os.Getenv("TG_ADMIN_TOKEN")
	if cfg.AdminToken != "" && len(cfg.AdminToken) < 32 {
		return cfg, nil, errors.New("TG_ADMIN_TOKEN must contain at least 32 bytes")
	}
	for id := range cfg.SimulatedAccounts {
		if !identifier.MatchString(id) {
			return cfg, nil, fmt.Errorf("invalid simulated account ID %q", id)
		}
	}
	strategies := make(map[string]webhook.Strategy, len(cfg.Strategies))
	for id, strategy := range cfg.Strategies {
		if !identifier.MatchString(id) || len(strategy.Bindings) == 0 {
			return cfg, nil, fmt.Errorf("invalid strategy ID or no bindings for strategy %q", id)
		}
		secret := os.Getenv(strategy.SecretEnv)
		if len(secret) < 32 {
			return cfg, nil, fmt.Errorf("strategy %q requires a secret of at least 32 bytes in its configured environment variable", id)
		}
		if secret == cfg.AdminToken {
			return cfg, nil, fmt.Errorf("strategy %q requires a secret distinct from the admin token", id)
		}
		seen := make(map[string]bool, len(strategy.Bindings))
		for _, binding := range strategy.Bindings {
			if !identifier.MatchString(binding.ID) || !identifier.MatchString(binding.Account) || seen[binding.ID] ||
				(binding.Market != "spot" && binding.Market != "usdt_perpetual") {
				return cfg, nil, fmt.Errorf("invalid or duplicate binding %q for strategy %q", binding.ID, id)
			}
			seen[binding.ID] = true
		}
		strategies[id] = webhook.Strategy{Secret: secret, Bindings: strategy.Bindings}
	}
	cfg.NotificationDigests = make(map[string][32]byte, len(cfg.NotificationChannels))
	seenNotificationSecrets := make(map[[32]byte]bool)
	for id, ch := range cfg.NotificationChannels {
		secret := os.Getenv(ch.SecretEnv)
		if !identifier.MatchString(id) || len(secret) < 32 || len(secret) > 1024 || secret == cfg.AdminToken {
			return cfg, nil, fmt.Errorf("notification channel %q requires a valid ID and its own secret", id)
		}
		digest := sha256.Sum256([]byte(secret))
		if seenNotificationSecrets[digest] {
			return cfg, nil, errors.New("notification channels must use separate secrets")
		}
		seenNotificationSecrets[digest] = true
		cfg.NotificationDigests[id] = digest
	}
	return cfg, strategies, nil
}

func (c Config) SignalWindow() time.Duration {
	return time.Duration(c.SignalWindowSeconds) * time.Second
}

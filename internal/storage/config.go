package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
)

type Config struct {
	CaptureFailures  bool   `json:"capture_failures"`
	SilentStart      bool   `json:"silent_start"`
	CloseToTray      bool   `json:"close_to_tray"`
	Port             int    `json:"port"`
	APIKey           string `json:"api_key"`
	BrowserMode      string `json:"browser_mode"`
	MaxConcurrency   int    `json:"max_concurrency"`
	MaxQueued        int    `json:"max_queued"`
	MinWarmTabs      int    `json:"min_warm_tabs"`
	MaxWarmTabs      int    `json:"max_warm_tabs"`
	IdleTabTimeoutMs int    `json:"idle_tab_timeout_ms"`
	QueueTimeoutMs   int    `json:"queue_timeout_ms"`
	RunTimeoutMs     int    `json:"run_timeout_ms"`
	DefaultModel     string `json:"default_model"`
	DefaultEffort    string `json:"default_effort"`
}

func LoadOrCreateConfig(e env.Env) (Config, error) {
	cfg := Config{
		CaptureFailures:  e.Mode == env.ModeDev,
		CloseToTray:      true,
		Port:             e.DefaultPort,
		BrowserMode:      "hidden",
		MaxConcurrency:   6,
		MaxQueued:        6,
		MinWarmTabs:      1,
		MaxWarmTabs:      8,
		IdleTabTimeoutMs: 300000,
		QueueTimeoutMs:   30000,
		RunTimeoutMs:     330000,
		DefaultModel:     "gemini-4-neon",
		DefaultEffort:    "high",
	}
	data, err := os.ReadFile(e.ConfigPath)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("decode config: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return Config{}, err
	}
	if cfg.APIKey != "" {
		return cfg, nil
	}
	key, err := GenerateAPIKey()
	if err != nil {
		return Config{}, err
	}
	cfg.APIKey = key
	if err := cfg.Save(e.ConfigPath); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) Save(path string) error {
	return writeJSON(path, cfg)
}

func GenerateAPIKey() (string, error) {
	key, err := randomHex(24)
	if err != nil {
		return "", err
	}
	return "gt2a_" + key, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(value)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

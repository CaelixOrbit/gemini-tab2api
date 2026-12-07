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
	SchemaVersion           int    `json:"schema_version"`
	ListenHost              string `json:"listen_host"`
	Port                    int    `json:"port"`
	APIKey                  string `json:"api_key"`
	Browser                 string `json:"browser"`
	BrowserPath             string `json:"browser_path"`
	BrowserMode             string `json:"browser_mode"`
	StartOnLogin            bool   `json:"start_on_login"`
	MaxConcurrency          int    `json:"max_concurrency"`
	MaxQueued               int    `json:"max_queued"`
	MaxWarmTabs             int    `json:"max_warm_tabs"`
	QueueTimeoutMs          int    `json:"queue_timeout_ms"`
	RunTimeoutMs            int    `json:"run_timeout_ms"`
	DefaultModel            string `json:"default_model"`
	DefaultEffort           string `json:"default_effort"`
	MaxInlinePromptBytes    int    `json:"max_inline_prompt_bytes"`
	MaxContextSize          int    `json:"max_context_size"`
	RequestLogRetentionDays int    `json:"request_log_retention_days"`
}

func LoadOrCreateConfig(e env.Env) (Config, error) {
	cfg := Config{
		SchemaVersion:           1,
		ListenHost:              "127.0.0.1",
		Port:                    e.DefaultPort,
		Browser:                 "auto",
		BrowserMode:             "visible",
		MaxConcurrency:          6,
		MaxQueued:               6,
		MaxWarmTabs:             8,
		QueueTimeoutMs:          30000,
		RunTimeoutMs:            330000,
		DefaultModel:            "gemini-4-neon",
		DefaultEffort:           "high",
		MaxInlinePromptBytes:    128000,
		MaxContextSize:          800000,
		RequestLogRetentionDays: 30,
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
	key, err := randomHex(24)
	if err != nil {
		return Config{}, err
	}
	cfg.APIKey = "gt2a_" + key
	if err := writeJSON(e.ConfigPath, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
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

//go:build (windows || darwin || linux) && !ios && !android

package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/platform"
	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
	"github.com/CaelixOrbit/gemini-tab2api/internal/updater"
)

//go:embed all:extension/.output/chrome-mv3
var extensionAssets embed.FS

func main() {
	var dev bool
	if !productionBuild {
		flag.BoolVar(&dev, "dev", false, "use the isolated development environment")
	}
	browser := flag.String("browser", "", "browser to use (auto, edge or chrome; default is from config)")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(updater.Version)
		return
	}
	switch *browser {
	case "", "auto", "edge", "chrome":
	default:
		log.Fatalf("invalid --browser %q: expected auto, edge or chrome", *browser)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runApp(ctx, dev, *browser); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dev bool, browserOverride string, session *desktop.Session) error {
	e, err := env.Resolve(dev)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(e.DataDir, 0700); err != nil {
			return err
		}
	}
	lock, err := env.AcquireLock(e)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := e.EnsureDirs(); err != nil {
		return err
	}

	cfg, err := storage.LoadOrCreateConfig(e)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	if browserOverride != "" {
		cfg.Browser = browserOverride
	}
	session.BrowserConfigured(cfg.Browser)
	browser, err := platform.DetectBrowser(cfg.Browser, cfg.BrowserPath)
	if err != nil {
		return err
	}
	if browserOverride != "" && browserOverride != "auto" && string(browser.Kind) != browserOverride {
		return fmt.Errorf("--browser %s conflicts with browser_path for %s", browserOverride, browser.Kind)
	}
	db, err := storage.OpenDB(e.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	kind := string(browser.Kind)
	instanceID, profileID, err := db.EnsureIdentity(kind)
	if err != nil {
		return fmt.Errorf("load browser identity: %w", err)
	}
	pairingKey, err := storage.NewPairingKey()
	if err != nil {
		return err
	}
	assets, err := fs.Sub(extensionAssets, "extension/.output/chrome-mv3")
	if err != nil {
		return err
	}
	extensionID, err := embeddedExtensionID(assets)
	if err != nil {
		return fmt.Errorf("read embedded extension identity: %w", err)
	}

	server := gateway.New(gateway.Options{
		DB:              db,
		Env:             e.Mode,
		InstanceID:      instanceID,
		ProfileID:       profileID,
		PairingKey:      pairingKey,
		ExtensionOrigin: "chrome-extension://" + extensionID,
		ListenHost:      "127.0.0.1",
		Port:            cfg.Port,
		APIKey:          cfg.APIKey,
		DefaultModel:    cfg.DefaultModel,
		DefaultEffort:   cfg.DefaultEffort,
		QueueTimeout:    time.Duration(cfg.QueueTimeoutMs) * time.Millisecond,
		RunTimeout:      time.Duration(cfg.RunTimeoutMs) * time.Millisecond,
		MaxConcurrency:  cfg.MaxConcurrency,
		MaxQueued:       cfg.MaxQueued,
		MaxWarmTabs:     cfg.MaxWarmTabs,
	})
	addr, err := server.Start()
	if err != nil {
		return fmt.Errorf("start gateway: %w", err)
	}
	log.Printf("gateway event=started env=%s browser=%s", e.Mode, kind)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	bootstrap := storage.BridgeBootstrap{
		Protocol: 1, Env: e.Mode, InstanceID: instanceID, ProfileID: profileID,
		WSURL: "ws://" + addr.String() + "/ws", PairingKey: pairingKey,
	}
	e.ExtensionDir, err = filepath.Abs(e.ExtensionDir)
	if err != nil {
		return err
	}
	if err := storage.SyncExtension(e.ExtensionDir, assets, bootstrap); err != nil {
		return fmt.Errorf("unpack extension: %w", err)
	}
	session.GatewayStarted(server, "http://"+addr.String()+"/v1", cfg.APIKey, e.ExtensionDir)
	managed, err := platform.LaunchBrowser(ctx, browser, e.ProfileDir(kind), platform.GeminiAppURL)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	session.BrowserStarted(managed)
	log.Printf("gateway event=managed_browser_started browser=%s", kind)
	if browserWindowControls && (cfg.BrowserMode == "hidden" || cfg.BrowserMode == "visible") {
		hidden := cfg.BrowserMode == "hidden"
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-managed.Done():
					return
				case <-time.After(500 * time.Millisecond):
				}
				_, resumable, access := server.ExtensionStatus()
				if access != "ready" || !resumable {
					continue
				}
				session.BrowserReady(hidden)
				return
			}
		}()
	}
	reason := "shutdown"
	select {
	case <-ctx.Done():
	case <-managed.Done():
		reason = "browser_exit"
		server.NotifyBrowserStopped()
	}
	closeErr := managed.Close()
	log.Printf("gateway event=managed_browser_ended browser=%s reason=%s", kind, reason)

	<-ctx.Done()
	return closeErr
}

func embeddedExtensionID(assets fs.FS) (string, error) {
	data, err := fs.ReadFile(assets, "manifest.json")
	if err != nil {
		return "", err
	}
	var manifest struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", err
	}
	key, err := base64.StdEncoding.DecodeString(manifest.Key)
	if err != nil || len(key) == 0 {
		return "", errors.New("manifest key must be a Base64 public key")
	}
	hash := sha256.Sum256(key)
	var id [32]byte
	for i, b := range hash[:16] {
		id[2*i] = 'a' + (b >> 4)
		id[2*i+1] = 'a' + (b & 15)
	}
	return string(id[:]), nil
}

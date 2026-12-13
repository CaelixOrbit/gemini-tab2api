package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/browser"
	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

func run(ctx context.Context, dev bool, session *desktop.Session, assets fs.FS) (err error) {
	e, err := env.Resolve(dev)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.DataDir, 0700); err != nil {
		return err
	}
	lock, err := env.AcquireLock(e)
	if err != nil {
		return err
	}
	defer lock.Release()

	journal := logs.Open(e.DataDir)
	defer journal.Close()
	session.SetLogs(journal)
	logger := journal.Logger
	logger.Printf("app event=starting env=%s", e.Mode)
	phase := "configuration"
	defer func() {
		if err != nil {
			logger.Printf("app event=runtime_failed phase=%s", phase)
		}
		logger.Print("app event=stopped")
	}()

	cfg, err := storage.LoadOrCreateConfig(e)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	phase = "chromium"
	executable, err := session.EnsureChromium(ctx, e.DataDir)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	if browser.ChromiumSystem && executable == "/snap/bin/chromium" {
		if err := e.UseSnapDirs(); err != nil {
			return err
		}
	}

	phase = "database"
	db, err := storage.OpenDB(e.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	instanceID, err := db.EnsureInstanceID()
	if err != nil {
		return fmt.Errorf("load instance ID: %w", err)
	}
	phase = "pairing"
	pairingKey, err := storage.NewPairingKey()
	if err != nil {
		return err
	}
	extensionID, err := embeddedExtensionID(assets)
	if err != nil {
		return fmt.Errorf("read embedded extension identity: %w", err)
	}

	phase = "gateway"
	server := gateway.New(gateway.Options{
		Logger:          logger,
		DB:              db,
		Env:             e.Mode,
		InstanceID:      instanceID,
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
	logger.Printf("gateway event=started env=%s browser=chromium", e.Mode)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(shutdownCtx) != nil {
			logger.Print("gateway event=shutdown_failed")
		} else {
			logger.Print("gateway event=stopped")
		}
	}()

	phase = "extension"
	bootstrap := storage.BridgeBootstrap{
		Protocol: 1, Env: e.Mode, InstanceID: instanceID,
		WSURL: "ws://" + addr.String() + "/ws", PairingKey: pairingKey,
	}
	if err := storage.SyncExtension(e.ExtensionDir, assets, bootstrap); err != nil {
		return fmt.Errorf("unpack extension: %w", err)
	}
	session.GatewayStarted(server, "http://"+addr.String()+"/v1", cfg.APIKey, e.ExtensionDir)

	phase = "launch"
	managed, err := browser.LaunchBrowser(ctx, executable, e.ProfileDir, e.ExtensionDir, browser.GeminiAppURL)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	session.BrowserStarted(managed)
	logger.Printf("gateway event=managed_browser_started browser=chromium")
	if browserWindowControls {
		go waitForLogin(ctx, managed, server, session, cfg.BrowserMode == "hidden")
	}

	reason := "shutdown"
	select {
	case <-ctx.Done():
	case <-managed.Done():
		reason = "browser_exit"
		server.NotifyBrowserStopped()
	}
	phase = "close"
	closeErr := managed.Close()
	logger.Printf("gateway event=managed_browser_ended browser=chromium reason=%s", reason)

	<-ctx.Done()
	return closeErr
}

func waitForLogin(ctx context.Context, managed *browser.ManagedBrowser, server *gateway.Server, session *desktop.Session, hidden bool) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-managed.Done():
			return
		case <-ticker.C:
			_, resumable, access := server.ExtensionStatus()
			if access == "ready" && resumable {
				session.BrowserReady(hidden)
				return
			}
		}
	}
}

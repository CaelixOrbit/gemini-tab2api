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

func prepareRuntime(dev bool) (e env.Env, cfg storage.Config, lock *env.Lock, err error) {
	e, err = env.Resolve(dev)
	if err != nil {
		return
	}
	if err = os.MkdirAll(e.DataDir, 0700); err != nil {
		return
	}
	lock, err = env.AcquireLock(e)
	if err != nil {
		return
	}
	cfg, err = storage.LoadOrCreateConfig(e)
	return
}

func run(ctx context.Context, e env.Env, cfg storage.Config, session *desktop.Session, assets fs.FS) (err error) {
	journal := logs.Open(e.DataDir)
	defer journal.Close()
	session.SetLogs(journal)
	journal.Record(logs.Info, "app.starting", "正在启动应用", logs.Details{"env": e.Mode})
	phase := "chromium"
	defer func() {
		if err != nil {
			stage := map[string]string{
				"chromium": "准备 Chromium", "database": "打开数据库", "pairing": "准备扩展配对",
				"gateway": "启动本地网关", "extension": "解包扩展", "close": "关闭 Chromium",
			}
			journal.Record(logs.Error, "app.runtime_failed", stage[phase]+"失败", logs.Details{"phase": phase})
		}
		journal.Record(logs.Info, "app.stopped", "应用后台服务已停止", nil)
	}()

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
		Logger:          journal,
		CaptureDir:      session.CaptureDir(),
		CaptureFailures: cfg.CaptureFailures,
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
		MinWarmTabs:     cfg.MinWarmTabs,
		MaxWarmTabs:     cfg.MaxWarmTabs,
		IdleTabTimeout:  time.Duration(cfg.IdleTabTimeoutMs) * time.Millisecond,
	})
	addr, err := server.Start()
	if err != nil {
		return fmt.Errorf("start gateway: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if server.Shutdown(shutdownCtx) != nil {
			journal.Record(logs.Error, "gateway.shutdown_failed", "网关未能正常关闭", nil)
		} else {
			journal.Record(logs.Info, "gateway.stopped", "本地网关已关闭", nil)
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
	session.GatewayStarted(server, "http://"+addr.String()+"/v1", e.ExtensionDir, cfg.BrowserMode == "hidden")

	phase = "close"
	return superviseBrowser(ctx, executable, e, server, session, journal)
}

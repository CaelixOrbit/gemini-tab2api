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
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/platform"
	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
	"github.com/CaelixOrbit/gemini-tab2api/internal/updater"
)

//go:embed all:extension/.output/chrome-mv3
var extensionAssets embed.FS

func main() {
	dev := flag.Bool("dev", false, "use the isolated development environment")
	login := flag.Bool("login", false, "open the Windows login browser before starting the bridge")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(updater.Version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *dev, *login); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dev, login bool) error {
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
	browser, err := platform.DetectBrowser(cfg.Browser, cfg.BrowserPath)
	if err != nil {
		return err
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
		MaxWarmTabs:     cfg.MaxWarmTabs,
	})
	addr, err := server.Start()
	if err != nil {
		return fmt.Errorf("start gateway: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	bootstrap := storage.BridgeBootstrap{
		Protocol: 1, Env: e.Mode, InstanceID: instanceID, ProfileID: profileID,
		WSURL: "ws://" + addr.String() + "/ws", PairingKey: pairingKey,
	}
	if err := storage.SyncExtension(e.ExtensionDir, assets, bootstrap); err != nil {
		return fmt.Errorf("unpack extension: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	profileDir := e.ProfileDir(kind)
	if runtime.GOOS == "windows" {
		ready := filepath.Join(e.DataDir, "profile_ready")
		if login {
			if err := os.Remove(ready); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("reset profile_ready: %w", err)
			}
		}
		if _, err := os.Stat(ready); errors.Is(err, os.ErrNotExist) {
			fmt.Println("请在弹出的浏览器中登录 Google 账号，看到聊天界面后直接关闭浏览器窗口即可自动接入扩展")
			err := platform.LaunchLogin(ctx, browser, profileDir)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return fmt.Errorf("login browser: %w", err)
			}
			if err := os.WriteFile(ready, nil, 0600); err != nil {
				return fmt.Errorf("write profile_ready: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("check profile_ready: %w", err)
		}
	}
	managed, err := platform.LaunchBrowser(ctx, browser, profileDir, e.ExtensionDir, extensionID, platform.GeminiAppURL)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("Gateway: http://%s\nConfig: %s\nUnpacked extension: %s\n", addr, e.ConfigPath, e.ExtensionDir)
	fmt.Println("Keep the managed Gemini tab active.")

	select {
	case <-ctx.Done():
	case <-managed.Done():
	}
	return managed.Close()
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

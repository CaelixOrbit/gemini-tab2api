package main

import (
	"bytes"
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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"
	"unicode/utf16"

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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *dev, *browser); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dev bool, browserOverride string) error {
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
	e.ExtensionDir, err = filepath.Abs(e.ExtensionDir)
	if err != nil {
		return err
	}
	if err := storage.SyncExtension(e.ExtensionDir, assets, bootstrap); err != nil {
		return fmt.Errorf("unpack extension: %w", err)
	}
	managed, err := platform.LaunchBrowser(ctx, browser, e.ProfileDir(kind), e.ExtensionDir, platform.GeminiAppURL)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return err
	}

	connectTimeout := 15 * time.Second
	if browser.Kind == platform.BrowserChrome {
		connectTimeout = 3 * time.Second
	}
	deadline := time.NewTimer(connectTimeout)
	defer deadline.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for !server.IsExtensionConnected() {
		select {
		case <-ctx.Done():
			return managed.Close()
		case <-managed.Done():
			return managed.Close()
		case <-poll.C:
		case <-deadline.C:
			if server.IsExtensionConnected() {
				continue
			}
			if browser.Kind == platform.BrowserEdge {
				return errors.Join(errors.New("Edge extension did not connect within 15 seconds"), managed.Close())
			}
			clipboard := make([]byte, 0, 2*len(e.ExtensionDir))
			for _, unit := range utf16.Encode([]rune(e.ExtensionDir)) {
				clipboard = append(clipboard, byte(unit), byte(unit>>8))
			}
			clip := exec.Command("clip.exe")
			clip.Stdin = bytes.NewReader(clipboard)
			if clip.Run() != nil {
				fmt.Println(e.ExtensionDir)
			} else {
				fmt.Println("首次使用 Chrome 请在浏览器打开 chrome://extensions，开启右上角【开发者模式】，点击【加载已解压的扩展程序】并 Ctrl+V 粘贴路径（路径已自动复制，仅首次需要，后续启动将自动加载）")
				fmt.Println("加载后请刷新 Gemini 标签页。")
			}
			poll.Reset(500 * time.Millisecond)
		}
	}
	poll.Stop()
	deadline.Stop()
	fmt.Printf("Gateway: http://%s\nConfig: %s\nUnpacked extension: %s\n", addr, e.ConfigPath, e.ExtensionDir)
	fmt.Println("Sign in on the managed Gemini tab and keep it active.")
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

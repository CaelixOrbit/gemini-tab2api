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
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(updater.Version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *dev); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dev bool) error {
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
	profileDir := e.ProfileDir(kind)
	registered := filepath.Join(e.DataDir, "ext_registered")
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return nil
		}
		if _, err := os.Stat(registered); errors.Is(err, os.ErrNotExist) {
			if err := storage.SyncExtension(e.ExtensionDir, assets, bootstrap); err != nil {
				return fmt.Errorf("unpack extension: %w", err)
			}
			if err := platform.RegisterExtension(ctx, browser, profileDir, e.ExtensionDir, extensionID); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("register extension: %w", err)
			}
			if err := os.WriteFile(registered, nil, 0600); err != nil {
				return fmt.Errorf("write ext_registered: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("check ext_registered: %w", err)
		} else {
			f, err := os.CreateTemp(e.DataDir, ".bridge-bootstrap-*")
			if err != nil {
				return fmt.Errorf("prepare bridge bootstrap: %w", err)
			}
			defer os.Remove(f.Name())
			if err := errors.Join(json.NewEncoder(f).Encode(bootstrap), f.Close()); err != nil {
				return fmt.Errorf("write bridge bootstrap: %w", err)
			}
			if err := os.Rename(f.Name(), filepath.Join(e.ExtensionDir, "bridge-bootstrap.json")); err != nil {
				return fmt.Errorf("replace bridge bootstrap: %w", err)
			}
		}
		server.NotifyBrowserStopped()
		managed, err := platform.LaunchBrowser(ctx, browser, profileDir, platform.GeminiAppURL)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		if err != nil {
			return err
		}

		deadline := time.NewTimer(5 * time.Second)
		poll := time.NewTicker(100 * time.Millisecond)
		connected := false
	waitForExtension:
		for {
			select {
			case <-poll.C:
				if server.IsExtensionConnected() {
					connected = true
					break waitForExtension
				}
			case <-deadline.C:
				break waitForExtension
			case <-ctx.Done():
				break waitForExtension
			case <-managed.Done():
				break waitForExtension
			}
		}
		poll.Stop()
		deadline.Stop()
		if ctx.Err() != nil {
			return managed.Close()
		}
		if connected {
			fmt.Printf("Gateway: http://%s\nConfig: %s\nUnpacked extension: %s\n", addr, e.ConfigPath, e.ExtensionDir)
			fmt.Println("Sign in on the managed Gemini tab and keep it active.")
			select {
			case <-ctx.Done():
			case <-managed.Done():
			}
			return managed.Close()
		}
		if err := os.Remove(registered); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.Join(fmt.Errorf("reset ext_registered: %w", err), managed.Close())
		}
		if err := managed.Close(); err != nil {
			return err
		}
	}
	return errors.New("extension did not connect within 5 seconds after re-registration")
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

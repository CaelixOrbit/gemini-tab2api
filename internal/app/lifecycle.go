package app

import (
	"context"
	"errors"
	"io/fs"
	"runtime"
	"sync"

	"github.com/CaelixOrbit/gemini-tab2api/internal/browser"
	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/upgrade"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	appName               = "Gemini Tab2API"
	browserWindowControls = runtime.GOOS == "windows"
	traySupported         = browserWindowControls || runtime.GOOS == "darwin"
)

type Assets struct {
	Production bool
	Frontend   fs.FS
	Extension  fs.FS
	Icon       []byte
	Tray       TrayIcons
}

func Run(ctx context.Context, dev bool, assets Assets) error {
	if assets.Production && !dev {
		upgrade.Cleanup()
	}
	mode := env.ModeProd
	if dev {
		mode = env.ModeDev
	}
	session := desktop.NewSession(mode, Version, browserWindowControls, traySupported)
	e, cfg, lock, setupErr := prepareRuntime(dev)
	hidden := false
	if setupErr == nil {
		session.Configure(e.ConfigPath, cfg)
		// Installation requires the panel even if a previous launch was silent.
		if traySupported && cfg.SilentStart {
			exe, err := browser.ChromiumPath(e.DataDir)
			hidden = err == nil && exe != ""
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if assets.Production && !dev && setupErr == nil && lock != nil {
		session.EnableUpdates(ctx)
	}

	var startGateway sync.Once
	gatewayDone := make(chan struct{})
	// Native termination may not return from app.Run. Finalize exactly once,
	// and never start the replacement while we still own the gateway or lock.
	var restartErr error
	shutdown := sync.OnceFunc(func() {
		cancel()
		startGateway.Do(func() { close(gatewayDone) })
		<-gatewayDone
		installed := session.FinishUpdates()
		if lock != nil {
			restartErr = lock.Release()
		}
		if installed != nil && restartErr == nil {
			restartErr = installed.Restart()
		}
	})

	app := application.New(application.Options{
		Name: appName,
		Icon: assets.Icon,
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(assets.Frontend),
		},
		Windows:                     application.WindowsOptions{DisableQuitOnLastWindowClosed: traySupported},
		Linux:                       application.LinuxOptions{ApplicationID: "com.caelix.geminitab2api"},
		DisableDefaultSignalHandler: true,
	})
	// Finish gateway cleanup before native termination, including AppKit's quit path.
	app.OnShutdown(shutdown)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		startGateway.Do(func() {
			go func() {
				defer close(gatewayDone)
				if setupErr != nil {
					session.Finish(setupErr)
					return
				}
				session.Finish(run(ctx, e, cfg, session, assets.Extension))
			}()
		})
		go func() {
			select {
			case <-ctx.Done():
				if app.Context().Err() == nil {
					app.Quit()
				}
			case <-app.Context().Done():
			}
		}()
	})

	service := desktop.NewService(session, func(text string) bool {
		return application.InvokeSyncWithResult(func() bool { return app.Clipboard.SetText(text) })
	}, func(dir string) error {
		return app.Env.OpenFileManager(dir, false)
	}, cancel)
	app.RegisterService(application.NewService(service))

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            appName,
		Width:            820,
		Height:           540,
		MinWidth:         680,
		MinHeight:        460,
		Frameless:        true,
		Hidden:           hidden,
		BackgroundColour: application.NewRGB(255, 255, 255),
	})
	if traySupported {
		window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			if ctx.Err() != nil {
				return
			}
			event.Cancel()
			if service.Status().CloseToTray {
				window.Hide()
			} else {
				cancel()
			}
		})
		setupTray(ctx, app, window, service, assets.Tray)
	}

	err := app.Run()
	shutdown()
	return errors.Join(err, restartErr)
}

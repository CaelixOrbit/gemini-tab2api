//go:build (windows || darwin || linux) && !ios && !android

package main

import (
	"context"
	"embed"
	"io/fs"
	"runtime"
	"sync"

	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/updater"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	browserWindowControls = runtime.GOOS == "windows"
	closeToTray           = browserWindowControls || runtime.GOOS == "darwin"
)

//go:embed all:frontend/dist
var desktopAssets embed.FS

//go:embed extension/public/icon/48.png
var desktopIcon []byte

func runApp(ctx context.Context, dev bool, browserOverride string) error {
	assets, err := fs.Sub(desktopAssets, "frontend/dist")
	if err != nil {
		return err
	}
	mode := env.ModeProd
	if dev {
		mode = env.ModeDev
	}
	session := desktop.NewSession(mode, updater.CurrentVersion(), browserWindowControls, closeToTray)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var startGateway sync.Once
	gatewayDone := make(chan struct{})
	shutdown := func() {
		cancel()
		startGateway.Do(func() { close(gatewayDone) })
		<-gatewayDone
	}

	app := application.New(application.Options{
		Name: "Gemini Tab2API",
		Icon: desktopIcon,
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(assets),
		},
		Windows:                     application.WindowsOptions{DisableQuitOnLastWindowClosed: closeToTray},
		DisableDefaultSignalHandler: true,
	})
	// Finish gateway cleanup before native termination, including AppKit's quit path.
	app.OnShutdown(shutdown)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		startGateway.Do(func() {
			go func() {
				defer close(gatewayDone)
				session.Finish(run(ctx, dev, browserOverride, session))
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
	}, cancel)
	app.RegisterService(application.NewService(service))

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Gemini Tab2API",
		Width:            820,
		Height:           540,
		MinWidth:         680,
		MinHeight:        460,
		Frameless:        true,
		BackgroundColour: application.NewRGB(255, 255, 255),
	})
	if closeToTray {
		window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			if ctx.Err() == nil {
				event.Cancel()
				window.Hide()
			}
		})
		setupTray(app, window, service)
	}

	err = app.Run()
	shutdown()
	return err
}

func setupTray(app *application.App, window *application.WebviewWindow, service *desktop.Service) {
	showWindow := func() {
		window.Show()
		if window.IsMinimised() {
			window.Restore()
		}
		window.Focus()
	}

	menu := app.Menu.New()
	menu.Add("打开控制面板").OnClick(func(*application.Context) { showWindow() })
	menu.Add("复制 API 地址").OnClick(func(*application.Context) {
		if err := service.CopyAddress(); err != nil {
			showWindow()
		}
	})
	if browserWindowControls {
		menu.AddSeparator()
		menu.Add("显示受管浏览器").OnClick(func(*application.Context) {
			if err := service.SetBrowserVisible(true); err != nil {
				showWindow()
			}
		})
		menu.Add("收起受管浏览器").OnClick(func(*application.Context) {
			if err := service.SetBrowserVisible(false); err != nil {
				showWindow()
			}
		})
	}
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { service.Quit() })

	tray := app.SystemTray.New()
	tray.SetIcon(desktopIcon)
	tray.SetMenu(menu)
	tray.SetTooltip("Gemini Tab2API")
	tray.OnClick(showWindow)
}

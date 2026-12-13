//go:build (windows || darwin || linux) && !ios && !android

package main

import (
	"context"
	"embed"
	"io/fs"
	"runtime"
	"sync"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/updater"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	appName               = "Gemini Tab2API"
	browserWindowControls = runtime.GOOS == "windows"
	closeToTray           = browserWindowControls || runtime.GOOS == "darwin"
)

//go:embed all:frontend/dist
var desktopAssets embed.FS

//go:embed build/appicon.png
var desktopIcon []byte

//go:embed assets/tray/default.png
var trayDefaultIcon []byte

//go:embed assets/tray/ready.png
var trayReadyIcon []byte

//go:embed assets/tray/warning.png
var trayWarningIcon []byte

//go:embed assets/tray/error.png
var trayErrorIcon []byte

const (
	trayBadgeDefault = iota
	trayBadgeReady
	trayBadgeWarning
	trayBadgeError
)

var trayIcons = [...][]byte{
	trayBadgeDefault: trayDefaultIcon,
	trayBadgeReady:   trayReadyIcon,
	trayBadgeWarning: trayWarningIcon,
	trayBadgeError:   trayErrorIcon,
}

type trayPresentation struct {
	badge int
	label string
}

var trayPresentations = map[string]trayPresentation{
	"starting":                  {trayBadgeDefault, "正在启动"},
	"chromium_required":         {trayBadgeWarning, "等待安装 Chromium"},
	"chromium_installing":       {trayBadgeDefault, "正在安装 Chromium"},
	"chromium_failed":           {trayBadgeError, "Chromium 安装失败"},
	"extension_disconnected":    {trayBadgeWarning, "扩展未连接"},
	"extension_update_required": {trayBadgeWarning, "扩展需要重载"},
	"browser_stopped":           {trayBadgeWarning, "受管浏览器已关闭"},
	"waiting_for_gemini":        {trayBadgeDefault, "正在检测 Gemini"},
	"login_required":            {trayBadgeWarning, "Gemini 待登录"},
	"restricted":                {trayBadgeError, "Gemini 账号受限"},
	"ready":                     {trayBadgeReady, "服务就绪"},
	"stopped":                   {trayBadgeDefault, "网关已停止"},
	"error":                     {trayBadgeError, "网关启动失败"},
}

func runApp(ctx context.Context, dev bool) error {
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
		Name: appName,
		Icon: desktopIcon,
		Assets: application.AssetOptions{
			Handler: application.BundledAssetFileServer(assets),
		},
		Windows:                     application.WindowsOptions{DisableQuitOnLastWindowClosed: closeToTray},
		Linux:                       application.LinuxOptions{ApplicationID: "com.caelix.geminitab2api"},
		DisableDefaultSignalHandler: true,
	})
	// Finish gateway cleanup before native termination, including AppKit's quit path.
	app.OnShutdown(shutdown)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		startGateway.Do(func() {
			go func() {
				defer close(gatewayDone)
				session.Finish(run(ctx, dev, session))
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
		Title:            appName,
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
		setupTray(ctx, app, window, service)
	}

	err = app.Run()
	shutdown()
	return err
}

func setupTray(ctx context.Context, app *application.App, window *application.WebviewWindow, service *desktop.Service) {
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
	tray.SetIcon(trayDefaultIcon)
	tray.SetMenu(menu)
	tray.SetTooltip(appName + " · " + trayPresentations["starting"].label)
	tray.OnClick(showWindow)

	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go watchTrayStatus(ctx, app.Context(), tray, service)
	})
}

func watchTrayStatus(ctx, appCtx context.Context, tray *application.SystemTray, service *desktop.Service) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	state := "starting"
	badge := trayBadgeDefault
	for {
		select {
		case <-ctx.Done():
			return
		case <-appCtx.Done():
			return
		case <-ticker.C:
		}

		status := service.Status()
		next := status.State
		if status.ChromiumInstall != "" {
			next = "chromium_" + status.ChromiumInstall
		}
		if next == state {
			continue
		}
		state = next
		presentation := trayPresentations[state]
		badgeChanged := badge != presentation.badge
		badge = presentation.badge
		tooltip := appName
		if presentation.label != "" {
			tooltip += " · " + presentation.label
		}

		if ctx.Err() != nil || appCtx.Err() != nil {
			return
		}
		// Posting keeps the watcher independent of the native shutdown loop.
		application.InvokeAsync(func() {
			if ctx.Err() != nil || appCtx.Err() != nil {
				return
			}
			if badgeChanged {
				tray.SetIcon(trayIcons[presentation.badge])
			}
			tray.SetTooltip(tooltip)
		})
	}
}

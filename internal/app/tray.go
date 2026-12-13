package app

import (
	"context"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type TrayIcons struct {
	Default, Ready, Warning, Error []byte
}

const (
	trayBadgeDefault = iota
	trayBadgeReady
	trayBadgeWarning
	trayBadgeError
)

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
	"browser_restarting":        {trayBadgeWarning, "正在重启 Chromium"},
	"browser_start_failed":      {trayBadgeError, "Chromium 启动失败，等待重试"},
	"waiting_for_gemini":        {trayBadgeDefault, "正在检测 Gemini"},
	"login_required":            {trayBadgeWarning, "Gemini 待登录"},
	"restricted":                {trayBadgeError, "Gemini 账号受限"},
	"ready":                     {trayBadgeReady, "服务就绪"},
	"stopped":                   {trayBadgeDefault, "网关已停止"},
	"error":                     {trayBadgeError, "网关启动失败"},
}

func setupTray(ctx context.Context, app *application.App, window *application.WebviewWindow, service *desktop.Service, icons TrayIcons) {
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
	tray.SetIcon(icons.Default)
	tray.SetMenu(menu)
	tray.SetTooltip(appName + " · " + trayPresentations["starting"].label)
	tray.OnClick(showWindow)

	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go watchTrayStatus(ctx, app.Context(), tray, service, icons)
	})
}

func watchTrayStatus(ctx, appCtx context.Context, tray *application.SystemTray, service *desktop.Service, icons TrayIcons) {
	trayIcons := [...][]byte{
		trayBadgeDefault: icons.Default,
		trayBadgeReady:   icons.Ready,
		trayBadgeWarning: icons.Warning,
		trayBadgeError:   icons.Error,
	}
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

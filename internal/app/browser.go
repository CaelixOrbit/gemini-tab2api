package app

import (
	"context"
	"fmt"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/browser"
	"github.com/CaelixOrbit/gemini-tab2api/internal/desktop"
	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
	"github.com/CaelixOrbit/gemini-tab2api/internal/gateway"
	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

// The gateway outlives individual Chromium processes. Never replay requests
// from an old extension connection when a new browser takes its place.
func superviseBrowser(ctx context.Context, executable string, e env.Env, server *gateway.Server, session *desktop.Session, journal *logs.Store) error {
	const maxDelay = 30 * time.Second
	delay := time.Second
	for ctx.Err() == nil {
		managed, err := browser.LaunchBrowser(ctx, executable, e.ProfileDir, e.ExtensionDir, browser.GeminiAppURL)
		failure := ""
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			failure = fmt.Sprintf("无法启动 Chromium，程序会自动重试。%v", err)
		} else {
			started := time.Now()
			session.BrowserStarted(managed)
			journal.Record(logs.Info, "gateway.managed_browser_started", "Chromium 已启动，正在连接扩展", logs.Details{"browser": "chromium"})
			clear := waitForBrowserExit(ctx, managed, server, session)
			if clear != nil {
				// A single owner closes the old process, removes its profile and
				// starts the replacement. No other launch can race this operation.
				session.BrowserRestarting("")
				server.NotifyBrowserStopped()
				if err := managed.Close(); err != nil {
					clear <- fmt.Errorf("无法停止 Chromium，未清除登录数据：%w", err)
					return err
				}
				err := clearStoppedProfile(ctx, managed, e)
				if err != nil {
					journal.Record(logs.Error, "app.profile_clear_failed", "清除浏览器登录数据失败", nil)
				} else {
					journal.Record(logs.Info, "app.profile_cleared", "已清除受管浏览器数据，正在重新启动 Chromium", nil)
				}
				clear <- err
				delay = time.Second
				continue
			}
			if ctx.Err() != nil {
				err := managed.Close()
				if err == nil {
					journal.Record(logs.Info, "gateway.managed_browser_ended", "Chromium 已关闭", logs.Details{"browser": "chromium", "reason": "shutdown"})
				}
				return err
			}

			server.NotifyBrowserStopped()
			// Release the old window hooks before tracking the next process.
			if err := managed.Close(); err != nil {
				return err
			}
			if time.Since(started) >= maxDelay {
				delay = time.Second
			} else if delay > time.Second {
				failure = "Chromium 启动后连续退出，程序将延长重试间隔。请检查浏览器安装及运行权限。"
			}
		}

		session.BrowserRestarting(failure)
		details := logs.Details{"browser": "chromium", "retry_after_ms": delay.Milliseconds()}
		if failure != "" {
			journal.Record(logs.Error, "gateway.managed_browser_restart_failed", fmt.Sprintf("Chromium 启动异常，将在 %d 秒后重试", delay/time.Second), details)
		} else {
			details["reason"] = "browser_exit"
			journal.Record(logs.Warn, "gateway.managed_browser_ended", "Chromium 已退出，正在自动重新启动", details)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
			delay = min(delay*2, maxDelay)
		}
	}
	return nil
}

func waitForBrowserExit(ctx context.Context, managed *browser.ManagedBrowser, server *gateway.Server, session *desktop.Session) chan error {
	var checkLogin <-chan time.Time
	var ticker *time.Ticker
	if browserWindowControls {
		ticker = time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		checkLogin = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-managed.Done():
			return nil
		case result := <-session.ProfileClearRequests():
			return result
		case <-checkLogin:
			_, resumable, access := server.ExtensionStatus()
			if access == "ready" && resumable && session.BrowserReady() {
				ticker.Stop()
				checkLogin = nil
			}
		}
	}
}

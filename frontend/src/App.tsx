import { useState } from "react";
import { ChromiumInstaller } from "./components/ChromiumInstaller";
import { BrowserButton, StatusDot } from "./components/Controls";
import { BrandLogo, Icon } from "./components/DesktopIcons";
import { useUpdate } from "./hooks/useUpdate";
import { useDesktop } from "./hooks/useDesktop";
import { useTheme } from "./hooks/useTheme";
import { BrowserPage } from "./pages/BrowserPage";
import { OverviewPage } from "./pages/OverviewPage";
import { LogsPage } from "./pages/LogsPage";
import { SettingsPage } from "./pages/SettingsPage";
import { copyTargets } from "./services/desktop";
import { linkStages, overallHealth } from "./status";

const routes = {
  overview: { label: "概览", description: "查看本地网关、浏览器扩展与 Gemini 登录状态", icon: "activity" },
  browser: { label: "浏览器与扩展", description: "查看 Chromium 运行状态与扩展目录", icon: "globe" },
  logs: { label: "运行日志", description: "最近 500 条记录，点击展开详情", icon: "logs" },
  settings: { label: "接入与设置", description: "管理密钥、窗口行为与应用更新", icon: "settings" },
} as const;

type Route = keyof typeof routes;

export default function App() {
  const [route, setRoute] = useState<Route>("overview");
  const { theme, toggleTheme } = useTheme();
  const { status, actions, failure, quit, minimise, close } = useDesktop();
  const { busy, copied, unavailable } = actions;
  const stages = linkStages(status, unavailable);
  const health = overallHealth(status, unavailable);
  const activeRoute = routes[route];
  const update = useUpdate(status.version, status.mode);
  function showUpdates() {
    setRoute("settings");
    requestAnimationFrame(() => {
      const card = document.getElementById("updates");
      card?.focus({ preventScroll: true });
      card?.scrollIntoView({ block: "nearest" });
    });
  }

  const themeLabel = theme === "dark" ? "切换到浅色" : "切换到深色";
  const closeLabel = status.closeToTray ? "收起到托盘" : "退出程序";

  return (
    <div className="app-shell" data-theme={theme}>
      <aside className="sidebar">
        <div className="brandbar">
          <BrandLogo />
          <span className="brand-name">Tab2API</span>
          {status.mode === "dev" && <span className="version">开发</span>}
        </div>
        <nav className="sidebar-nav" aria-label="主导航">
          {(Object.keys(routes) as Route[]).map((id) => {
            const item = routes[id];
            return (
              <button type="button" key={id} title={item.label} aria-label={item.label} aria-current={id === route ? "page" : undefined} onClick={() => setRoute(id)}>
                <Icon name={item.icon} />
                <span>{item.label}</span>
                {id === "overview" && (health.tone === "warning" || health.tone === "error") && <StatusDot tone={health.tone} />}
              </button>
            );
          })}
        </nav>
        <footer className="sidebar-footer">
          <button type="button" className="health-pill" data-tone={health.tone} title={health.text + "，查看概览"} aria-label={health.text + "，查看概览"} onClick={() => setRoute("overview")}>
            <StatusDot tone={health.tone} />
            <span>{health.text}</span>
          </button>
          <button type="button" className="quit-button" disabled={busy} title="退出程序" aria-label="退出程序" onClick={quit}>
            <Icon name="power" size={14} />
            <span>退出程序</span>
          </button>
          <button type="button" className="update-link" onClick={showUpdates} title="前往版本与更新" aria-label="前往版本与更新">
            <code>{update.current || "开发版"}</code>
            <span data-available={update.available}>{update.label}</span>
            <Icon name="refresh" size={14} />
          </button>
        </footer>
      </aside>
      <div className="main-panel">
        <header className="titlebar">
          <div className="title-text">
            <h1>{activeRoute.label}</h1>
            <p>{activeRoute.description}</p>
          </div>
          <div className="title-actions">
            <BrowserButton status={status} actions={actions} />
            <button type="button" className="window-button theme-button" title={themeLabel} aria-label={themeLabel} onClick={toggleTheme}>
              <Icon name={theme === "dark" ? "sun" : "moon"} />
            </button>
            <span className="title-separator" aria-hidden="true" />
            <button type="button" className="window-button" disabled={busy} title="最小化" aria-label="最小化" onClick={minimise}>
              <Icon name="minus" />
            </button>
            <button type="button" className="window-button close-button" disabled={busy} title={closeLabel} aria-label={closeLabel} onClick={close}>
              <Icon name="close" />
            </button>
          </div>
        </header>
        {failure && <p className="action-failure" role="alert">{failure}</p>}
        <p className="sr-only" role="status">{copied && "已复制 " + copyTargets[copied].label}</p>
        <main className="content" key={route}>
          <ChromiumInstaller status={status} actions={actions} />
          {route === "overview" && <OverviewPage status={status} actions={actions} stages={stages} openSettings={() => setRoute("settings")} />}
          {route === "browser" && <BrowserPage status={status} actions={actions} extension={stages.extension} />}
          {route === "logs" && <LogsPage />}
          {route === "settings" && <SettingsPage status={status} actions={actions} update={update} />}
        </main>
      </div>
    </div>
  );
}

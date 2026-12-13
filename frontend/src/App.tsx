import { useEffect, useRef, useState, type ReactNode } from "react";
import { Call, Window } from "@wailsio/runtime";
import { BrandLogo, ChromiumLogo, Icon } from "./DesktopIcons";

const desktopService = "github.com/CaelixOrbit/gemini-tab2api/internal/desktop.Service.";
const themeStorageKey = "tab2api-theme";
const maskedKey = "••••••••••••";
const restartBrowserHint = "退出程序后重新打开，即可恢复受管浏览器。";

const healthByState = {
  starting: { text: "正在启动", tone: "loading" },
  extension_disconnected: { text: "扩展未连接", tone: "warning" },
  browser_stopped: { text: "受管浏览器已关闭", tone: "warning" },
  extension_update_required: { text: "扩展需要重载", tone: "warning" },
  waiting_for_gemini: { text: "正在检测 Gemini", tone: "loading" },
  login_required: { text: "Gemini 待登录", tone: "warning" },
  restricted: { text: "Gemini 账号受限", tone: "error" },
  ready: { text: "服务就绪", tone: "ready" },
  stopped: { text: "网关已停止", tone: "muted" },
  error: { text: "网关启动失败", tone: "error" },
} as const;

type ConnectionState = keyof typeof healthByState;
type Tone = "ready" | "loading" | "warning" | "error" | "muted";
type Stage = { text: string; tone: Tone };

interface DesktopStatus {
  state: ConnectionState;
  mode: "" | "prod" | "dev";
  version: string;
  address: string;
  chromiumSystem: boolean;
  chromiumInstall: "" | "required" | "installing" | "failed";
  chromiumProgress: number;
  chromiumError: string;
  browserVisible: boolean;
  browserAvailable: boolean;
  browserWindowControls: boolean;
  closeToTray: boolean;
  extensionPath: string;
  error: string;
}

const initialStatus: DesktopStatus = {
  state: "starting",
  mode: "",
  version: "",
  address: "",
  chromiumSystem: false,
  chromiumInstall: "",
  chromiumProgress: 0,
  chromiumError: "",
  browserVisible: false,
  browserAvailable: false,
  browserWindowControls: false,
  closeToTray: false,
  extensionPath: "",
  error: "",
};

const routes = {
  overview: { label: "概览", description: "查看本地网关、浏览器扩展与 Gemini 登录状态", icon: "activity" },
  browser: { label: "浏览器与扩展", description: "查看 Chromium 运行状态与扩展目录", icon: "globe" },
  settings: { label: "接入与设置", description: "复制 API 接入信息，查看窗口后台行为", icon: "settings" },
} as const;

type Route = keyof typeof routes;
type Theme = "dark" | "light";
type CopyTarget = "address" | "key" | "extension";

const installStages = {
  required: { text: "待安装 Chromium", tone: "warning" },
  installing: { text: "正在安装 Chromium", tone: "loading" },
  failed: { text: "Chromium 安装失败", tone: "error" },
} as const;
const copyTargets = {
  address: { method: "CopyAddress", label: "API 地址" },
  key: { method: "CopyAPIKey", label: "API Key" },
  extension: { method: "CopyExtensionPath", label: "扩展路径" },
} as const;

interface Actions {
  busy: boolean;
  unavailable: boolean;
  copied: CopyTarget | null;
  copy: (target: CopyTarget) => void;
  installChromium: () => void;
  setBrowserVisible: (visible: boolean) => void;
}

function invoke(method: string, ...args: unknown[]) {
  return Call.ByName(desktopService + method, ...args);
}

function initialTheme(): Theme {
  try {
    return localStorage.getItem(themeStorageKey) === "dark" ? "dark" : "light";
  } catch {
    return "light";
  }
}

function linkStages(status: DesktopStatus, unavailable: boolean): Record<"gateway" | "extension" | "gemini", Stage> {
  const waitingForGateway: Stage = { text: "等待网关", tone: "muted" };
  const waitingForExtension: Stage = { text: "等待扩展连接", tone: "muted" };
  let gateway: Stage;

  if (unavailable) {
    gateway = { text: "状态不可用", tone: "error" };
  } else if (status.state === "error" || status.state === "stopped") {
    gateway = healthByState[status.state];
  } else if (status.address) {
    const label = status.state === "browser_stopped" ? "运行中" : "可用";
    gateway = { text: label + "（" + new URL(status.address).host + "）", tone: "ready" };
  } else {
    gateway = healthByState.starting;
  }

  if (status.chromiumInstall && !unavailable && !status.address) {
    gateway = { text: "等待浏览器安装", tone: "muted" };
  }
  if (gateway.tone !== "ready") {
    return { gateway, extension: waitingForGateway, gemini: waitingForGateway };
  }

  switch (status.state) {
    case "starting":
      return { gateway, extension: { text: "等待浏览器启动", tone: "loading" }, gemini: waitingForExtension };
    case "extension_disconnected":
      return { gateway, extension: { text: "未连接", tone: "warning" }, gemini: waitingForExtension };
    case "extension_update_required":
      return { gateway, extension: { text: "需重新加载", tone: "warning" }, gemini: waitingForExtension };
    case "browser_stopped":
      return { gateway, extension: { text: "已断开", tone: "warning" }, gemini: { text: "不可用", tone: "muted" } };
  }

  const extension: Stage = { text: "已连接", tone: "ready" };
  switch (status.state) {
    case "ready":
      return { gateway, extension, gemini: { text: "已登录", tone: "ready" } };
    case "restricted":
      return { gateway, extension, gemini: { text: "账号受限", tone: "error" } };
    case "login_required":
      return { gateway, extension, gemini: { text: "未登录", tone: "warning" } };
    default:
      return { gateway, extension, gemini: { text: "检测中", tone: "loading" } };
  }
}

function Card({ title, detail, right, children }: { title: string; detail?: string; right?: ReactNode; children: ReactNode }) {
  return (
    <section className="card">
      <header className="card-header">
        <div>
          <h2>{title}</h2>
          {detail && <p>{detail}</p>}
        </div>
        {right}
      </header>
      <div className="card-body">{children}</div>
    </section>
  );
}

function StatusDot({ tone }: { tone: Tone }) {
  return <span className="status-dot" data-tone={tone} aria-hidden="true" />;
}

function CopyButton({ target, enabled, actions, compact = false, label = "复制" }: {
  target: CopyTarget; enabled: boolean; actions: Actions; compact?: boolean; label?: string;
}) {
  const copied = actions.copied === target;
  const title = "复制 " + copyTargets[target].label;
  return (
    <button
      type="button"
      className={compact ? "button button-icon" : "button"}
      data-copied={copied || undefined}
      disabled={!enabled || actions.busy || actions.unavailable}
      onClick={() => actions.copy(target)}
      title={title}
      aria-label={title}
    >
      <Icon name={copied ? "check" : "copy"} size={14} />
      {!compact && (copied ? "已复制" : label)}
    </button>
  );
}

function BrowserButton({ status, actions, reveal = false }: { status: DesktopStatus; actions: Actions; reveal?: boolean }) {
  if (!status.browserWindowControls) return null;
  const visible = reveal || !status.browserVisible;
  const label = visible ? "显示浏览器" : "收起浏览器";
  return (
    <button
      type="button"
      className={visible && !reveal ? "button browser-action" : "button button-primary browser-action"}
      disabled={!status.browserAvailable || actions.busy || actions.unavailable}
      onClick={() => actions.setBrowserVisible(visible)}
      title={label}
      aria-label={label}
    >
      <Icon name={visible ? "window" : "hide"} size={14} />
      <span className="action-label">{label}</span>
    </button>
  );
}

function ChainRow({ label, stage, children }: { label: string; stage: Stage; children?: ReactNode }) {
  return (
    <div className="chain-row" data-tone={stage.tone}>
      <div className="chain-label">
        <StatusDot tone={stage.tone} />
        <strong>{label}</strong>
        <span className="chain-value">{stage.text}</span>
      </div>
      {children}
    </div>
  );
}

function ChromiumInstaller({ status, actions }: { status: DesktopStatus; actions: Actions }) {
  const state = status.chromiumInstall;
  if (!state || actions.unavailable) return null;
  const stage = installStages[state];
  const system = status.chromiumSystem;
  const title = system ? "安装系统版 Chromium" : "安装独立 Chromium";
  return (
    <aside className="notice" data-tone={stage.tone}>
      <Icon name={state === "failed" ? "alert" : "globe"} size={16} />
      <div style={{ flex: 1, minWidth: 0 }}>
        <h2 aria-live="polite">{state === "required" ? title : stage.text}</h2>
        {state === "installing" ? (
          <>
            <p>{system ? "请在系统提示中完成管理员授权，等待安装完成。"
              : `进度 ${status.chromiumProgress}% · 安装完成后会自动打开 Gemini。`}</p>
            <progress aria-label="Chromium 安装进度" value={system ? undefined : status.chromiumProgress} max={100}
              style={{ width: "100%", accentColor: "var(--blue)" }} />
          </>
        ) : (
          <>
            {state === "failed" && <p role="alert">{status.chromiumError || "安装未完成，请重试。"}</p>}
            <p>{system
              ? "Linux ARM64 使用系统版 Chromium。安装需要管理员授权，卸载 Tab2API 后 Chromium 仍会保留。"
              : "点击后将下载专用浏览器，使用独立的用户数据目录。安装完成后，请在 Gemini 网页登录 Google 账号。"}</p>
            <div className="notice-actions">
              <button type="button" className="button button-primary" disabled={actions.busy} onClick={actions.installChromium}>
                {state === "failed" ? "重试安装" : system ? "授权并安装 Chromium" : "下载并安装 Chromium"}
              </button>
            </div>
          </>
        )}
      </div>
    </aside>
  );
}

function OverviewNotice({ status, actions }: { status: DesktopStatus; actions: Actions }) {
  let title: string;
  let detail: ReactNode;
  let tone: "warning" | "error" | "muted";
  let showBrowser = status.browserAvailable;

  if (actions.unavailable) {
    title = "无法读取桌面状态";
    detail = "界面会自动重新连接桌面服务。";
    tone = "error";
    showBrowser = false;
  } else {
    switch (status.state) {
      case "extension_disconnected":
        title = "等待扩展连接";
        detail = "Chromium 启动时会自动加载扩展。若长时间未连接，请退出程序后重新打开。";
        tone = "muted";
        break;
      case "extension_update_required":
        title = "扩展需要重新加载";
        detail = "退出程序后重新打开，Chromium 会自动加载新版扩展。";
        tone = "warning";
        break;
      case "browser_stopped":
        title = "受管浏览器已关闭";
        detail = restartBrowserHint;
        tone = "warning";
        break;
      case "login_required":
        title = "登录 Gemini";
        detail = "在受管浏览器中登录 Google 账号，网关会自动检测登录状态。";
        tone = "warning";
        break;
      case "restricted":
        title = "Gemini 账号受限";
        detail = "在受管浏览器中查看并处理 Gemini 的账号提示。";
        tone = "error";
        break;
      case "error":
        title = "网关启动失败";
        detail = status.error || "请重新启动程序。";
        tone = "error";
        showBrowser = false;
        break;
      case "stopped":
        title = "网关已停止";
        detail = "重新启动程序可恢复连接。";
        tone = "muted";
        showBrowser = false;
        break;
      default:
        return null;
    }
  }

  return (
    <aside className="notice" data-tone={tone}>
      <Icon name={tone === "muted" ? "info" : "alert"} size={16} />
      <div>
        <h2>{title}</h2>
        <p>{detail}</p>
        {showBrowser && status.browserWindowControls && (
          <div className="notice-actions">
            <BrowserButton status={status} actions={actions} reveal />
          </div>
        )}
      </div>
    </aside>
  );
}

function Overview({ status, actions, stages, openSettings }: {
  status: DesktopStatus; actions: Actions; stages: ReturnType<typeof linkStages>; openSettings: () => void;
}) {
  return (
    <>
      <Card title="链路状态" right={<span className="chain-summary">本地网关 → 浏览器扩展 → Gemini 网页端</span>}>
        <ChainRow label="本地网关" stage={stages.gateway} />
        <ChainRow label="浏览器扩展" stage={stages.extension}>
          <CopyButton target="extension" enabled={Boolean(status.extensionPath)} actions={actions} label="复制路径" />
        </ChainRow>
        <ChainRow label="Gemini 网页端" stage={stages.gemini} />
      </Card>
      <OverviewNotice status={status} actions={actions} />
      <Card title="快速接入" right={<button type="button" className="link-button" onClick={openSettings}>接入与设置 <Icon name="arrow" size={13} /></button>}>
        <div className="quick-access">
          <div className="quick-item">
            <div><span>API 地址</span><code title={status.address || undefined}>{status.address || "等待网关启动"}</code></div>
            <CopyButton target="address" enabled={Boolean(status.address)} actions={actions} compact />
          </div>
          <div className="quick-item">
            <div><span>API Key</span><code>{status.address ? maskedKey : "等待网关启动"}</code></div>
            <CopyButton target="key" enabled={Boolean(status.address)} actions={actions} compact />
          </div>
        </div>
      </Card>
    </>
  );
}

function Readout({ id, label, value, placeholder, children, showFolder = false }: {
  id: string; label: string; value: string; placeholder: string; children: ReactNode; showFolder?: boolean;
}) {
  return (
    <div className="readout">
      <label htmlFor={id}>{showFolder && <Icon name="folder" size={14} />}{label}</label>
      <div className="readout-row">
        <input id={id} value={value} placeholder={placeholder} readOnly spellCheck={false} onFocus={(event) => event.currentTarget.select()} />
        {children}
      </div>
    </div>
  );
}

function BrowserPage({ status, actions, extension }: { status: DesktopStatus; actions: Actions; extension: Stage }) {
  const browserStopped = status.state === "browser_stopped";
  const browserName = status.chromiumSystem ? "系统版 Chromium" : "独立 Chromium";
  return (
    <>
      <Card title="受管浏览器">
        <div className="browser-instance">
          <div className="browser-identity">
            <div className="browser-symbol"><ChromiumLogo /></div>
            <div className="browser-label">
              <strong>{browserName}</strong>
              {!status.browserAvailable && <span className="pill" data-tone="muted">{browserStopped ? "已关闭" : "未启动"}</span>}
              {status.browserAvailable && status.browserWindowControls && (
                <span className="pill" data-tone={status.browserVisible ? "loading" : "muted"}>
                  {status.browserVisible ? "窗口已显示" : "后台运行中"}
                </span>
              )}
            </div>
          </div>
          <BrowserButton status={status} actions={actions} />
        </div>
        <p className="inline-note">Tab2API 使用独立的浏览器数据目录。</p>
      </Card>
      <Card title="浏览器扩展" right={<span className="pill" data-tone={extension.tone}><StatusDot tone={extension.tone} />{extension.text}</span>}>
        <Readout id="extension-path" label="扩展目录路径" value={status.extensionPath} placeholder="等待扩展解包" showFolder>
          <CopyButton target="extension" enabled={Boolean(status.extensionPath)} actions={actions} label="复制扩展路径" />
        </Readout>
        <p className="inline-note">{browserStopped
          ? restartBrowserHint
          : "Chromium 启动时会自动加载扩展。首次使用时，请在 Gemini 网页登录 Google 账号。"}
        </p>
      </Card>
    </>
  );
}

function SettingsPage({ status, actions }: { status: DesktopStatus; actions: Actions }) {
  return (
    <>
      <Card title="API 配置" detail="将地址与密钥填入支持 OpenAI Chat Completions 的客户端">
        <div className="settings-fields">
          <Readout id="api-address" label="API 地址" value={status.address} placeholder="等待网关启动">
            <CopyButton target="address" enabled={Boolean(status.address)} actions={actions} />
          </Readout>
          <Readout id="api-key" label="API Key" value={status.address ? maskedKey : ""} placeholder="等待网关启动">
            <CopyButton target="key" enabled={Boolean(status.address)} actions={actions} />
          </Readout>
        </div>
      </Card>
      {status.mode && (
        <Card title="后台行为">
          <div className="window-help">
            <Icon name="info" size={16} />
            <p>{status.closeToTray
              ? "启动程序时会启动网关。最小化或关闭面板后，网关继续运行，可通过托盘或菜单栏重新打开面板。退出程序时网关停止。"
              : "启动程序时会启动网关。最小化面板后，网关继续运行。关闭面板或点击「退出程序」将退出程序并停止网关。"}
            </p>
          </div>
        </Card>
      )}
    </>
  );
}

function App() {
  const [route, setRoute] = useState<Route>("overview");
  const [theme, setTheme] = useState(initialTheme);
  const [status, setStatus] = useState(initialStatus);
  const [statusUnavailable, setStatusUnavailable] = useState(false);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState<CopyTarget | null>(null);
  const [failure, setFailure] = useState("");
  const copyTimer = useRef(0);
  const statusRevision = useRef(0);

  useEffect(() => {
    let mounted = true;
    let refreshing = false;

    async function refresh() {
      if (refreshing || document.visibilityState === "hidden") return;
      refreshing = true;
      const revision = statusRevision.current;
      try {
        const nextStatus: DesktopStatus = await invoke("Status");
        if (mounted && revision === statusRevision.current) {
          setStatus(nextStatus);
          setStatusUnavailable(false);
        }
      } catch {
        if (mounted && revision === statusRevision.current) setStatusUnavailable(true);
      } finally {
        refreshing = false;
      }
    }

    void refresh();
    const timer = window.setInterval(refresh, 1000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      mounted = false;
      window.clearInterval(timer);
      window.clearTimeout(copyTimer.current);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);

  function toggleTheme() {
    const next = theme === "dark" ? "light" : "dark";
    setTheme(next);
    try {
      localStorage.setItem(themeStorageKey, next);
    } catch {
      // The current window still uses the selected theme when storage is unavailable.
    }
  }

  async function perform(action: () => Promise<unknown>, message: string) {
    setBusy(true);
    setFailure("");
    try {
      await action();
      return true;
    } catch {
      setFailure(message);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function copy(target: CopyTarget) {
    const { method, label } = copyTargets[target];
    window.clearTimeout(copyTimer.current);
    setCopied(null);
    if (await perform(() => invoke(method), "无法复制 " + label + "。")) {
      setCopied(target);
      copyTimer.current = window.setTimeout(() => setCopied(null), 1600);
    }
  }

  async function setBrowserVisible(visible: boolean) {
    const changed = await perform(() => invoke("SetBrowserVisible", visible), visible ? "无法显示受管浏览器。" : "无法收起受管浏览器。");
    if (changed) {
      statusRevision.current += 1;
      setStatus((current) => ({ ...current, browserVisible: visible }));
    }
  }

  async function installChromium() {
    if (await perform(() => invoke("InstallChromium"), "无法启动 Chromium 安装，请重试。")) {
      statusRevision.current += 1;
      setStatus((current) => ({ ...current, chromiumInstall: "installing", chromiumProgress: 0, chromiumError: "" }));
    }
  }

  const actions = { busy, unavailable: statusUnavailable, copied, copy, setBrowserVisible, installChromium };
  const stages = linkStages(status, statusUnavailable);
  const health: Stage = statusUnavailable ? { text: "状态不可用", tone: "error" }
    : status.chromiumInstall ? installStages[status.chromiumInstall] : healthByState[status.state];
  const activeRoute = routes[route];
  const version = status.version && status.version !== "dev"
    ? (status.version.startsWith("v") ? status.version : "v" + status.version)
    : "";
  const themeLabel = theme === "dark" ? "切换到浅色" : "切换到深色";
  const closeLabel = status.closeToTray ? "收起到托盘" : "关闭窗口";

  return (
    <div className="app-shell" data-theme={theme}>
      <aside className="sidebar">
        <div className="brandbar">
          <BrandLogo />
          <span className="brand-name">Tab2API</span>
          {(version || status.mode === "dev") && <span className="version" title={version || "开发环境"}>{version || "开发"}</span>}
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
          <button type="button" className="quit-button" disabled={busy} title="退出程序" aria-label="退出程序" onClick={() => void perform(() => invoke("Quit"), "无法退出程序。")}>
            <Icon name="power" size={14} />
            <span>退出程序</span>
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
            <button type="button" className="window-button" disabled={busy} title="最小化" aria-label="最小化" onClick={() => void perform(() => Window.Minimise(), "无法最小化窗口。")}>
              <Icon name="minus" />
            </button>
            <button type="button" className="window-button close-button" disabled={busy} title={closeLabel} aria-label={closeLabel} onClick={() => void perform(() => status.closeToTray ? Window.Hide() : Window.Close(), "无法关闭窗口。")}>
              <Icon name="close" />
            </button>
          </div>
        </header>
        {failure && <p className="action-failure" role="alert">{failure}</p>}
        <p className="sr-only" role="status">{copied && "已复制 " + copyTargets[copied].label}</p>
        <main className="content" key={route}>
          <ChromiumInstaller status={status} actions={actions} />
          {route === "overview" && <Overview status={status} actions={actions} stages={stages} openSettings={() => setRoute("settings")} />}
          {route === "browser" && <BrowserPage status={status} actions={actions} extension={stages.extension} />}
          {route === "settings" && <SettingsPage status={status} actions={actions} />}
        </main>
      </div>
    </div>
  );
}

export default App;

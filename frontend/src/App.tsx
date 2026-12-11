import { useEffect, useState } from "react";
import { Call } from "@wailsio/runtime";

const desktopService = "github.com/CaelixOrbit/gemini-tab2api/internal/desktop.Service.";

const connectionStates = {
  starting: { title: "正在启动", detail: "正在启动网关和受管浏览器。", tone: "pending" },
  extension_disconnected: { title: "等待扩展连接", detail: "开启开发人员模式，加载已解压的扩展，然后刷新 Gemini。", tone: "pending" },
  extension_update_required: { title: "扩展需要重新加载", detail: "重新加载 Gemini Tab2API 扩展，然后刷新 Gemini。", tone: "pending" },
  waiting_for_gemini: { title: "等待 Gemini", detail: "在受管浏览器中打开 Gemini。", tone: "pending" },
  login_required: { title: "等待登录", detail: "在受管浏览器中登录 Google 账号。", tone: "pending" },
  restricted: { title: "账号受限", detail: "在受管浏览器中查看 Gemini 的账号提示。", tone: "error" },
  ready: { title: "网关已就绪", detail: "Gemini 已登录，网关可以接收请求。", tone: "ready" },
  stopped: { title: "网关已停止", detail: "重新启动程序可恢复连接。", tone: "idle" },
  error: { title: "网关不可用", detail: "请重新启动程序。", tone: "error" },
} as const;

interface DesktopStatus {
  state: keyof typeof connectionStates;
  mode: "" | "prod" | "dev";
  address: string;
  browser: "" | "edge" | "chrome";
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
  address: "",
  browser: "",
  browserVisible: false,
  browserAvailable: false,
  browserWindowControls: false,
  closeToTray: false,
  extensionPath: "",
  error: "",
};

const browserNames = { edge: "Microsoft Edge", chrome: "Google Chrome" };

function invoke(method: string, ...args: unknown[]) {
  return Call.ByName(desktopService + method, ...args);
}

function connectionDetail(status: DesktopStatus) {
  const detail = connectionStates[status.state].detail;

  if (status.state === "extension_disconnected" || status.state === "extension_update_required") {
    const page = status.browser === "edge" ? "edge://extensions" : "chrome://extensions";
    return <>在受管浏览器中打开 <code>{page}</code>，{detail}</>;
  }

  return status.error || detail;
}

function App() {
  const [status, setStatus] = useState<DesktopStatus>(initialStatus);
  const [statusUnavailable, setStatusUnavailable] = useState(false);
  const [busy, setBusy] = useState(false);
  const [feedback, setFeedback] = useState<{ message: string; error?: boolean }>();

  useEffect(() => {
    let mounted = true;
    let refreshing = false;

    async function refresh() {
      if (refreshing || document.visibilityState === "hidden") return;
      refreshing = true;

      try {
        const nextStatus: DesktopStatus = await invoke("Status");
        if (mounted) {
          setStatus(nextStatus);
          setStatusUnavailable(false);
        }
      } catch {
        if (mounted) setStatusUnavailable(true);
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
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);

  async function perform(method: string, success: string, failure: string, ...args: unknown[]) {
    setBusy(true);

    try {
      await invoke(method, ...args);
      setFeedback({ message: success });
    } catch {
      setFeedback({ message: failure, error: true });
    } finally {
      setBusy(false);
    }
  }

  const state = statusUnavailable ? connectionStates.error : connectionStates[status.state];
  const browserName = status.browser ? browserNames[status.browser] : "";
  const canControlBrowser = status.browserAvailable && !statusUnavailable && !busy;
  const windowHint = status.closeToTray
    ? "关闭窗口后，可通过托盘或菜单栏的应用图标重新打开。"
    : "最小化窗口后网关会继续运行，关闭窗口会退出程序。";
  const quitFailure = status.closeToTray ? "无法退出，请通过托盘或菜单栏退出。" : "无法退出，请关闭窗口。";
  const canCopyCredentials = Boolean(status.address) && !statusUnavailable && !busy;
  const showExtensionCopy = status.state === "extension_disconnected" && Boolean(status.extensionPath) && !statusUnavailable;

  return (
    <main className="desktop-shell">
      <header className="page-header">
        <div>
          <h1>Gemini Tab2API</h1>
          <p>本地 OpenAI 兼容网关</p>
        </div>
        {status.mode && (
          <span className="environment" data-mode={status.mode}>
            {status.mode === "dev" ? "开发环境" : "正式环境"}
          </span>
        )}
      </header>

      <section className="connection-panel" aria-labelledby="connection-title" data-tone={state.tone}>
        <div className="connection-content">
          <div role="status">
            <div className="connection-label">
              <span className="status-lamp" aria-hidden="true" />
              <span>连接状态</span>
            </div>
            <h2 id="connection-title">{state.title}</h2>
            <p>{statusUnavailable ? "无法读取桌面状态，正在尝试重新连接。" : connectionDetail(status)}</p>
          </div>
          {showExtensionCopy && (
            <button
              className="button button-extension"
              type="button"
              disabled={busy}
              onClick={() => void perform("CopyExtensionPath", "已复制扩展路径。", "无法复制扩展路径。")}
            >
              复制扩展路径
            </button>
          )}
        </div>
        {(browserName || status.browserWindowControls) && (
          <div className="browser-controls">
            {browserName && <span className="browser-name">{browserName}</span>}
            {status.browserWindowControls && (
              <>
                <button
                  className="button button-show"
                  type="button"
                  disabled={!canControlBrowser}
                  onClick={() => void perform("SetBrowserVisible", "已显示浏览器。", "无法显示浏览器。", true)}
                >
                  显示浏览器
                </button>
                <button
                  className="button button-hide"
                  type="button"
                  disabled={!canControlBrowser || !status.browserVisible}
                  onClick={() => void perform("SetBrowserVisible", "已收起浏览器。", "无法收起浏览器。", false)}
                >
                  收起浏览器
                </button>
              </>
            )}
          </div>
        )}
      </section>

      <section className="credentials-section" aria-labelledby="credentials-title">
        <h2 id="credentials-title">客户端接入</h2>
        <dl className="credentials">
          <div className="credential">
            <dt>API 地址</dt>
            <dd>
              <span className="credential-value">{status.address ? <code>{status.address}</code> : "等待网关启动"}</span>
              <button
                className="button button-copy"
                type="button"
                disabled={!canCopyCredentials}
                onClick={() => void perform("CopyAddress", "已复制 API 地址。", "无法复制 API 地址。")}
              >
                复制地址
              </button>
            </dd>
          </div>
          <div className="credential">
            <dt>API 密钥</dt>
            <dd>
              <span className="credential-value">{status.address ? "已配置" : "等待网关启动"}</span>
              <button
                className="button button-copy"
                type="button"
                disabled={!canCopyCredentials}
                onClick={() => void perform("CopyAPIKey", "已复制 API 密钥。", "无法复制 API 密钥。")}
              >
                复制密钥
              </button>
            </dd>
          </div>
        </dl>
      </section>

      <footer className="page-footer">
        <p className="feedback" data-error={feedback?.error || undefined} role="status">
          {feedback?.message || (status.mode && windowHint)}
        </p>
        <button
          className="button button-quit"
          type="button"
          disabled={busy}
          onClick={() => void perform("Quit", "正在退出。", quitFailure)}
        >
          退出程序
        </button>
      </footer>
    </main>
  );
}

export default App;

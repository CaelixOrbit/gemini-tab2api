import { Icon } from "./DesktopIcons";
import { installStages } from "../status";
import type { Actions, DesktopStatus } from "../types";

export function ChromiumInstaller({ status, actions }: { status: DesktopStatus; actions: Actions }) {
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

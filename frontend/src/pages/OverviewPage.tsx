import type { ReactNode } from "react";
import { BrowserButton, Card, CopyButton, StatusDot } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { type linkStages, maskedKey, restartBrowserHint } from "../status";
import type { Actions, DesktopStatus, Stage } from "../types";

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
        detail = "Chromium 启动时会自动加载扩展。若长时间未连接，请查看日志。";
        tone = "muted";
        break;
      case "extension_update_required":
        title = "扩展需要重新加载";
        detail = "关闭受管浏览器的所有窗口，Chromium 会自动重启并加载新版扩展。";
        tone = "warning";
        break;
      case "browser_restarting":
        title = "正在重启 Chromium";
        detail = restartBrowserHint;
        tone = "muted";
        break;
      case "browser_start_failed":
        title = "Chromium 启动失败";
        detail = status.error;
        tone = "error";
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

export function OverviewPage({ status, actions, stages, openSettings }: {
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

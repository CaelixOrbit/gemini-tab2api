import { BrowserButton, Card, CopyButton, Readout, StatusDot } from "../components/Controls";
import { ClearProfile } from "../components/ClearProfile";
import { ChromiumLogo } from "../components/DesktopIcons";
import { restartBrowserHint } from "../status";
import type { Actions, DesktopStatus, Stage } from "../types";

export function BrowserPage({ status, actions, extension }: { status: DesktopStatus; actions: Actions; extension: Stage }) {
  const restarting = status.state === "browser_restarting";
  const failed = status.state === "browser_start_failed";
  const browserName = status.chromiumSystem ? "系统版 Chromium" : "独立 Chromium";
  return (
    <>
      <Card title="受管浏览器">
        <div className="browser-instance">
          <div className="browser-identity">
            <div className="browser-symbol"><ChromiumLogo /></div>
            <div className="browser-label">
              <strong>{browserName}</strong>
              {!status.browserAvailable && <span className="pill" data-tone={failed ? "error" : restarting ? "loading" : "muted"}>{failed ? "启动失败" : restarting ? "重启中" : "未启动"}</span>}
              {status.browserAvailable && status.browserWindowControls && (
                <span className="pill" data-tone={status.browserVisible ? "loading" : "muted"}>
                  {status.browserVisible ? "窗口已显示" : "后台运行中"}
                </span>
              )}
            </div>
          </div>
          <BrowserButton status={status} actions={actions} />
        </div>
        <p className="inline-note">Chromium 使用独立的数据目录。程序运行期间，浏览器退出后会自动重启。</p>
      </Card>
      <Card title="浏览器扩展" right={<span className="pill" data-tone={extension.tone}><StatusDot tone={extension.tone} />{extension.text}</span>}>
        <Readout id="extension-path" label="扩展目录路径" value={status.extensionPath} placeholder="等待扩展解包" showFolder>
          <CopyButton target="extension" enabled={Boolean(status.extensionPath)} actions={actions} label="复制扩展路径" />
        </Readout>
        <p className="inline-note">{failed ? status.error : restarting
          ? restartBrowserHint
          : "Chromium 启动时会自动加载扩展。首次使用时，请在 Gemini 网页登录 Google 账号。"}
        </p>
      </Card>
      <ClearProfile disabled={actions.busy || actions.unavailable || !status.address || !status.browserAvailable} />
    </>
  );
}

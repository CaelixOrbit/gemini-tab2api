import { Card, CopyButton, Readout } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { maskedKey } from "../status";
import type { Actions, DesktopStatus } from "../types";

export function SettingsPage({ status, actions }: { status: DesktopStatus; actions: Actions }) {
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

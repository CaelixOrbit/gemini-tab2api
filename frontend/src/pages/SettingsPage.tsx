import { APIKeyField } from "../components/APIKeyField";
import { Card, CopyButton, Readout } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { UpdateCard } from "../components/UpdateCard";
import type { UpdateState } from "../hooks/useUpdate";
import type { Actions, DesktopStatus } from "../types";

interface Props {
  status: DesktopStatus;
  actions: Actions;
  update: UpdateState;
}

function StartupSettings({ status, actions }: Pick<Props, "status" | "actions">) {
  const disabled = !status.mode || actions.busy || actions.unavailable;
  const tray = status.traySupported;
  const switches = [
    { name: "autoStart", label: "开机自启", note: "登录系统时自动启动 Tab2API。" },
    { name: "silentStart", label: "静默启动", note: tray ? "启动后隐藏主面板，可从托盘或菜单栏打开。" : "当前系统不支持托盘，无法静默启动。" },
  ] as const;
  return (
    <Card title="启动与窗口行为">
      {switches.map(({ name, label, note }) => (
        <div key={name} className="setting-row">
          <div><h3>{label}</h3><p>{note}</p></div>
          <button type="button" role="switch" className="setting-switch" aria-label={label}
            aria-checked={status[name]} disabled={disabled || (name === "silentStart" && !tray)}
            onClick={() => actions.setPreference(name, !status[name])} />
        </div>
      ))}
      <div className="setting-row">
        <div>
          <h3>点击关闭按钮时</h3>
          <p>{status.closeToTray ? "收起面板后网关继续运行。" : "退出应用并停止网关。"}</p>
        </div>
        <div className="close-choice" role="group" aria-label="点击关闭按钮时">
          {[true, false].map(toTray => (
            <button key={String(toTray)} type="button" aria-pressed={status.closeToTray === toTray}
              disabled={disabled || (!tray && toTray)}
              onClick={() => { if (status.closeToTray !== toTray) actions.setPreference("closeToTray", toTray); }}>
              {toTray ? "最小化到托盘" : "直接退出"}
            </button>
          ))}
        </div>
      </div>
    </Card>
  );
}

export function SettingsPage({ status, actions, update }: Props) {
  return (
    <>
      <Card title="API 接入配置" detail="将地址与密钥填入支持 OpenAI Chat Completions 的客户端">
        <div className="settings-fields">
          <Readout id="api-address" label="API 地址" value={status.address} placeholder="等待网关启动">
            <CopyButton target="address" enabled={Boolean(status.address)} actions={actions} />
          </Readout>
          <APIKeyField enabled={Boolean(status.address)} actions={actions} />
        </div>
      </Card>
      <StartupSettings status={status} actions={actions} />
      <Card title="异常诊断" right={
        <button type="button" className="button" disabled={!status.mode || actions.busy || actions.unavailable}
          onClick={actions.openCaptureDir}>
          <Icon name="folder" size={14} />打开留存目录
        </button>
      }>
        <div className="setting-row">
          <div>
            <h3>异常响应留存</h3>
            <p id="capture-note">发送、接收或解析异常时保存响应。主动取消时，仅在已确认发送、已缓存原始响应且从未解码出正文时保存。若正文已解码但被丢弃，取消时不保存。样本可能包含对话和代码，以明文保存在本机，请妥善保管。关闭后不会删除已有样本。</p>
          </div>
          <button type="button" role="switch" className="setting-switch" aria-label="异常响应留存"
            aria-describedby="capture-note" disabled={!status.mode || actions.busy || actions.unavailable}
            aria-checked={status.captureFailures} onClick={() => actions.setPreference("captureFailures", !status.captureFailures)} />
        </div>
      </Card>
      <UpdateCard update={update} />
    </>
  );
}

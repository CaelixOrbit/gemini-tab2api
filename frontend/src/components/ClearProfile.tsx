import { useRef, useState } from "react";
import { desktop } from "../services/desktop";
import { Card } from "./Controls";
import { Icon } from "./DesktopIcons";

export function ClearProfile({ disabled }: { disabled: boolean }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [clearing, setClearing] = useState(false);
  const [result, setResult] = useState<"success" | "failed">();

  async function clear() {
    setClearing(true);
    try {
      await desktop.clearBrowserProfile();
      setResult("success");
    } catch {
      setResult("failed");
    } finally {
      setClearing(false);
      dialog.current?.close();
    }
  }

  return (
    <Card title="数据管理">
      <div className="setting-row">
        <div>
          <h3>清除浏览器 Profile</h3>
          <p>删除受管浏览器的登录状态、Cookie 和缓存。</p>
        </div>
        <button type="button" className="button danger-button" disabled={disabled || clearing}
          onClick={() => { setResult(undefined); dialog.current?.showModal(); }}>
          <Icon name="trash" size={14} />清除浏览器 Profile
        </button>
      </div>
      {result === "success" && <p role="status" className="setting-note">浏览器 Profile 已清除，请重新登录 Gemini。</p>}
      {result === "failed" && <p role="alert" className="setting-note">未能完成清除操作，请检查受管浏览器状态后重试。</p>}
      <dialog className="clear-dialog" ref={dialog} aria-labelledby="clear-title" aria-describedby="clear-description"
        onCancel={event => { if (clearing) event.preventDefault(); }}>
        <div className="clear-description">
          <span><Icon name="alert" size={18} /></span>
          <div>
            <h3 id="clear-title">确认清除浏览器 Profile？</h3>
            <p id="clear-description">此操作会关闭受管浏览器，中断当前请求并删除登录状态、Cookie 和缓存。清除后需重新登录 Gemini。网关配置和日志会保留。</p>
          </div>
        </div>
        <div className="setting-actions">
          <button type="button" className="button" disabled={clearing} onClick={() => dialog.current?.close()}>取消</button>
          <button type="button" className="button danger-confirm" disabled={clearing || disabled} onClick={clear}>
            {clearing ? "正在清除…" : "确认清除"}
          </button>
        </div>
      </dialog>
    </Card>
  );
}

import { useEffect, useRef, useState } from "react";
import { desktop } from "../services/desktop";
import { maskedKey } from "../status";
import type { Actions } from "../types";
import { CopyButton, Readout } from "./Controls";
import { Icon } from "./DesktopIcons";

export function APIKeyField({ enabled, actions }: { enabled: boolean; actions: Actions }) {
  const [mode, setMode] = useState<"hidden" | "visible" | "editing">("hidden");
  const [value, setValue] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const editing = mode === "editing";
  const visible = mode === "visible";
  const disabled = !enabled || actions.busy || actions.unavailable || pending;
  const valid = /^[!-~]+$/.test(value);

  useEffect(() => {
    if (editing) input.current?.select();
  }, [editing, pending]);

  function hide() {
    setValue("");
    setMode("hidden");
    setError("");
  }

  async function reveal(next: "visible" | "editing") {
    setPending(true);
    setError("");
    setSaved(false);
    try {
      setValue(await desktop.getAPIKey());
      setMode(next);
    } catch {
      setError("无法读取密钥，请稍后重试。");
    } finally {
      setPending(false);
    }
  }

  async function generate() {
    setPending(true);
    setError("");
    try {
      setValue(await desktop.generateAPIKey());
    } catch {
      setError("无法生成密钥，请重试。");
    } finally {
      setPending(false);
    }
  }

  async function save() {
    if (disabled || !valid) return;
    setPending(true);
    try {
      await desktop.saveAPIKey(value);
      hide();
      setSaved(true);
    } catch {
      setError("密钥保存失败，请检查后重试。");
    } finally {
      setPending(false);
    }
  }

  const toggleLabel = visible ? "隐藏密钥" : "显示密钥";
  return (
    <div>
      {editing ? (
        <form className="readout" onSubmit={event => { event.preventDefault(); void save(); }}>
          <label htmlFor="api-key">API Key</label>
          <div className="readout-row">
            <input id="api-key" ref={input} value={value} placeholder="输入自定义 API Key"
              autoComplete="off" spellCheck={false} disabled={pending} aria-invalid={!valid}
              aria-describedby="key-format" onChange={e => { setValue(e.target.value); setError(""); }}
              onKeyDown={e => { if (e.key === "Escape" && !e.nativeEvent.isComposing) hide(); }} />
            <button type="button" className="button" disabled={disabled} onClick={generate}>
              <Icon name="shuffle" size={14} />随机生成
            </button>
            <button type="submit" className="button button-primary" disabled={disabled || !valid}>保存</button>
            <button type="button" className="button" disabled={pending} onClick={hide}>取消</button>
          </div>
          <p id="key-format" className="setting-note" data-warn={!valid}>
            密钥不能为空，仅支持可见 ASCII 字符，不含空格。保存后立即生效。
          </p>
        </form>
      ) : (
        <Readout id="api-key" label="API Key" value={enabled ? visible ? value : maskedKey : ""} placeholder="等待网关启动">
          <button type="button" className="button button-icon" disabled={disabled} onClick={() => visible ? hide() : reveal("visible")}
            title={toggleLabel} aria-label={toggleLabel}>
            <Icon name={visible ? "eyeOff" : "eye"} size={14} />
          </button>
          <CopyButton target="key" enabled={enabled && !pending} compact actions={actions} />
          <button type="button" className="button" disabled={disabled} onClick={() => reveal("editing")}>
            <Icon name="pencil" size={14} />编辑
          </button>
        </Readout>
      )}
      {saved && <p className="setting-note" role="status">密钥已生效，请同步更新客户端配置。</p>}
      {error && <p className="setting-note" role="alert">{error}</p>}
    </div>
  );
}

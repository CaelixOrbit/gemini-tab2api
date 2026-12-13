import type { ReactNode } from "react";
import { Icon } from "./DesktopIcons";
import { copyTargets } from "../services/desktop";
import type { Actions, CopyTarget, DesktopStatus, Tone } from "../types";

export function Card({ title, detail, right, children }: { title: string; detail?: string; right?: ReactNode; children: ReactNode }) {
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

export function StatusDot({ tone }: { tone: Tone }) {
  return <span className="status-dot" data-tone={tone} aria-hidden="true" />;
}

export function CopyButton({ target, enabled, actions, compact = false, label = "复制" }: {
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

export function BrowserButton({ status, actions, reveal = false }: { status: DesktopStatus; actions: Actions; reveal?: boolean }) {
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

export function Readout({ id, label, value, placeholder, children, showFolder = false }: {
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

import type { UpdateState } from "../hooks/useUpdate";
import { Card, StatusDot } from "./Controls";
import { Icon } from "./DesktopIcons";

function UpdateSummary({ update }: { update: UpdateState }) {
  const { current, latest, release, checkedAt, canInstall, checking, available, status } = update;
  switch (status.state) {
    case "downloading":
      return <h3>正在下载更新 {latest}</h3>;
    case "verifying":
      return <h3>正在校验更新包 {latest}</h3>;
    case "ready":
      return <>
        <h3>更新已就绪 {latest}</h3>
        <p>重启会中断正在处理的请求，请在任务完成后操作。</p>
      </>;
    case "installing":
      return <h3>正在安装 {latest}，请等待应用重新启动…</h3>;
    case "failed":
      return <h3>未能完成更新 {latest}</h3>;
  }

  if (checking) return <p>正在检查新版本…</p>;
  if (!release) return <p>从 GitHub Releases 获取最新版本信息。</p>;
  return <>
    <h3>{!canInstall ? "最新发布版本 " + latest : available ? "发现新版本 " + latest : "当前已是最新版本 " + current}</h3>
    <p>上次检查 {checkedAt}</p>
  </>;
}

export function UpdateCard({ update }: { update: UpdateState }) {
  const { current, checking, release, available, latest, error, status, pending, watch } = update;
  const active = status.state === "downloading" || status.state === "verifying" || status.state === "installing";
  const ready = status.state === "ready";
  const failed = status.state === "failed";
  const busy = checking || pending || watch;

  return (
    <div id="updates" tabIndex={-1}>
      <Card title="版本与更新" right={<span className="version">{current ? "当前版本 " + current : "开发版"}</span>}>
        <div className="setting-row update-row">
          <div className="update-summary" aria-live="polite">
            {(active || checking || ready) && <StatusDot tone={ready ? "ready" : "loading"} />}
            <div><UpdateSummary update={update} /></div>
          </div>
          <div className="setting-actions">
            {active ? (
              watch ? status.state === "downloading" && <span>{status.percent}%</span>
                : <button type="button" className="button" onClick={update.refresh}>刷新状态</button>
            ) : ready ? (
              <button type="button" className="button update-ready" disabled={busy} onClick={update.restart}>
                <Icon name="restart" size={14} />{pending ? "正在重启…" : "重启并完成更新"}
              </button>
            ) : (
              <>
                {(!available || failed) && <button type="button" className="button" onClick={update.check} disabled={busy}>
                  <Icon name="refresh" size={14} />{checking ? "检查中…" : release || error || failed ? "重新检查" : "检查更新"}
                </button>}
                {available && <button type="button" className="button button-primary" onClick={update.start} disabled={busy}>
                  <Icon name="download" size={14} />{pending ? "正在启动…" : failed || error ? "重试更新" : "立即更新"}
                </button>}
              </>
            )}
            {!active && (release || error || failed) &&
              <button type="button" className="button" onClick={update.open} title="在默认浏览器中打开 GitHub Releases">
                <Icon name="external" size={14} />打开发布页
              </button>}
          </div>
        </div>
        {active && status.state !== "installing" && <progress className="update-progress" max={100}
          aria-label={status.state === "verifying" ? "校验更新包" : "下载更新"}
          value={status.state === "downloading" ? status.percent : undefined} />}
        {error && <p role="alert" className="setting-note">{error}</p>}
        {release?.notes && <details className="release-notes" open={available && !active && !ready}>
          <summary>{latest} 更新说明</summary>
          <p>{release.notes}</p>
        </details>}
      </Card>
    </div>
  );
}

import { memo, useMemo, useRef, useState } from "react";
import { Card } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { useRecentLogs } from "../hooks/useRecentLogs";
import { levels, logFields, matchesLog } from "../logFormat";
import { desktop } from "../services/desktop";
import type { LogEntry } from "../types";

const timeFormat = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
});

const LogRow = memo(function LogRow({ entry, pause }: { entry: LogEntry; pause: () => void }) {
  const [open, setOpen] = useState(false);
  const level = levels[entry.level];
  return (
    <li>
      <details onToggle={(event) => {
        setOpen(event.currentTarget.open);
        if (event.currentTarget.open) pause();
      }}>
        <summary>
          <time dateTime={entry.time} title={entry.time}>{timeFormat.format(new Date(entry.time))}</time>
          <strong data-tone={level.tone}>{level.text}</strong>
          <span>{entry.message}</span>
          <Icon name="arrow" size={13} />
        </summary>
        {open && (
          <dl>
            {logFields(entry).map(({ key, label, description, raw }) => (
              <div key={key}>
                <dt title={key}>{label}</dt>
                <dd>
                  {description && <span>{description}</span>}
                  {!description?.startsWith(raw + " ") && <code>{raw}</code>}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </details>
    </li>
  );
});

export const LogsPage = memo(function LogsPage() {
  const logs = useRecentLogs();
  const list = useRef<HTMLOListElement>(null);
  const [level, setLevel] = useState("");
  const [keyword, setKeyword] = useState("");
  const [directoryError, setDirectoryError] = useState("");

  async function openDirectory() {
    setDirectoryError("");
    try {
      await desktop.openLogDir();
    } catch {
      setDirectoryError("无法打开日志目录。");
    }
  }

  function follow() {
    if (list.current) list.current.scrollTop = 0;
    logs.follow();
  }

  const query = keyword.trim().toLowerCase();
  const filtered = useMemo(() => logs.entries.filter((entry) =>
    (!level || entry.level === level) && matchesLog(entry, query)), [logs.entries, level, query]);
  const failure = logs.failure || directoryError;

  return (
    <Card title="最近日志" right={
      <div className="log-actions">
        <button type="button" className="button" disabled={logs.loading} onClick={logs.paused ? follow : logs.pause}>
          {logs.paused ? (logs.hasUpdates ? "查看新日志" : "跟随最新") : "暂停滚动"}
        </button>
        <button type="button" className="button" onClick={logs.refresh} disabled={logs.loading}>
          <Icon name="refresh" size={14} />{logs.loading ? "刷新中" : "刷新"}
        </button>
        <button type="button" className="button" onClick={openDirectory}>
          <Icon name="folder" size={14} />打开目录
        </button>
      </div>
    }>
      <div className="log-filters">
        <select aria-label="日志级别" value={level} onChange={(event) => setLevel(event.target.value)}>
          <option value="">全部级别</option>
          {Object.entries(levels).map(([key, item]) => <option key={key} value={key}>{item.text}</option>)}
        </select>
        <input type="search" aria-label="搜索日志" placeholder="搜索摘要、事件或详情" value={keyword}
          onChange={(event) => setKeyword(event.target.value)} />
        <span role="status">{filtered.length} / {logs.entries.length} 条</span>
      </div>
      {failure && <p className="log-failure" role="alert">{failure}</p>}
      {filtered.length > 0 ? (
        <ol ref={list} className="log-list" aria-label="日志记录" tabIndex={0}
          onScroll={(event) => { if (event.currentTarget.scrollTop > 1) logs.pause(); }}
          onPointerDown={logs.pause}>
          {filtered.map((entry, index) => (
            <LogRow key={entry.time + "-" + (filtered.length - index)} entry={entry} pause={logs.pause} />
          ))}
        </ol>
      ) : !logs.loading && !failure && (
        <p className="log-empty">{logs.entries.length ? "没有符合筛选条件的日志。" : "暂无日志。"}</p>
      )}
    </Card>
  );
});

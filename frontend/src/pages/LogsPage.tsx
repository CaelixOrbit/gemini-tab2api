import { memo, useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Card } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { useRecentLogs } from "../hooks/useRecentLogs";
import { levels, logFields, matchesLog } from "../logFormat";
import { desktop } from "../services/desktop";
import { networkReport } from "../networkLog";
import type { LogEntry } from "../types";

const timeFormat = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
});

function NetworkDetails({ entry }: { entry: LogEntry }) {
  const report = networkReport(entry);
  if (!report) return null;
  return (
    <section className="network-report">
      <h3>{report.title}</h3>
      {report.note && <p>{report.note}</p>}
      {report.groups.map(group => (
        <div key={group.title}>
          <h4>{group.title}</h4>
          <dl>
            {group.rows.map(row => (
              <div key={row.key} className={row.wide ? "wide" : undefined}>
                <dt title={row.key}>{row.label}</dt>
                <dd>{row.value}</dd>
              </div>
            ))}
          </dl>
        </div>
      ))}
    </section>
  );
}

const LogRow = memo(function LogRow({ entry }: { entry: LogEntry }) {
  const [open, setOpen] = useState(false);
  const level = levels[entry.level];
  return (
    <li>
      <details onToggle={(event) => setOpen(event.currentTarget.open)}>
        <summary>
          <time dateTime={entry.time} title={entry.time}>{timeFormat.format(new Date(entry.time))}</time>
          <strong data-tone={level.tone}>{level.text}</strong>
          <span>{entry.message}</span>
          <Icon name="arrow" size={13} />
        </summary>
        {open && <NetworkDetails entry={entry} />}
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
  const list = useRef<HTMLOListElement>(null);
  const anchor = useRef<{ row: Element; offset: number } | null>(null);
  const [paused, setPaused] = useState(false);
  const [lastSeen, setLastSeen] = useState<string | null>(null);
  const beforeUpdate = useCallback(() => {
    const el = list.current;
    if (!el) return;
    // Expanded details and wrapped summaries have variable heights.
    const top = el.getBoundingClientRect().top + el.clientTop;
    const row = Array.from(el.children).find(item => item.getBoundingClientRect().bottom > top);
    anchor.current = row ? { row, offset: row.getBoundingClientRect().top - top } : null;
  }, []);
  const logs = useRecentLogs(beforeUpdate);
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

  function jumpToLatest(keepPaused: boolean) {
    if (list.current) list.current.scrollTop = 0;
    anchor.current = null;
    setPaused(keepPaused);
    setLastSeen(keepPaused ? newest : null);
  }

  function pause() {
    setPaused(true);
    setLastSeen(previous => previous ?? newest);
  }

  const query = keyword.trim().toLowerCase();
  const filtered = useMemo(() => logs.entries.filter((entry) =>
    (!level || entry.level === level) && matchesLog(entry, query)), [logs.entries, level, query]);
  const failure = logs.failure || directoryError;
  const newest = logs.entries[0]?.key ?? "";

  function trackScroll() {
    if (paused) return;
    if (!list.current || list.current.scrollTop <= 1) setLastSeen(null);
    else setLastSeen(previous => previous ?? newest);
  }

  useLayoutEffect(() => {
    const el = list.current;
    const saved = anchor.current;
    anchor.current = null;
    if (!el || !saved || lastSeen === null) return;
    if (el.contains(saved.row)) {
      el.scrollTop += saved.row.getBoundingClientRect().top - el.getBoundingClientRect().top - el.clientTop - saved.offset;
    } else {
      // The previous anchor aged out of the 500-entry window.
      el.scrollTop = el.scrollHeight;
    }
  }, [logs.entries, lastSeen]);

  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = 0;
    if (!paused) setLastSeen(null);
  }, [level, query]);

  // The marker is unfiltered, so unrelated log levels do not inflate the badge.
  const newCount = useMemo(() => {
    if (lastSeen === null) return 0;
    const index = logs.entries.findIndex(entry => entry.key === lastSeen);
    const unseen = new Set(index < 0 ? logs.entries : logs.entries.slice(0, index));
    return filtered.filter(entry => unseen.has(entry)).length;
  }, [logs.entries, filtered, lastSeen]);

  return (
    <Card title="最近日志" right={
      <div className="log-actions">
        <button type="button" className="button" disabled={logs.loading} onClick={paused ? () => jumpToLatest(false) : pause}>
          {paused ? "恢复跟随" : "暂停跟随"}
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
        {newCount > 0 ? (
          <button type="button" className="link-button" onClick={() => jumpToLatest(paused)}>↑ {newCount} 条新日志</button>
        ) : <span role="status">{filtered.length} / {logs.entries.length} 条</span>}
      </div>
      {failure && <p className="log-failure" role="alert">{failure}</p>}
      {filtered.length > 0 ? (
        <ol ref={list} className="log-list" aria-label="日志记录" tabIndex={0}
          onScroll={trackScroll}>
          {filtered.map(entry => (
            <LogRow key={entry.key} entry={entry} />
          ))}
        </ol>
      ) : !logs.loading && !failure && (
        <p className="log-empty">{logs.entries.length ? "没有符合筛选条件的日志。" : "暂无日志。"}</p>
      )}
    </Card>
  );
});

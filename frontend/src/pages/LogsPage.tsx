import { memo, useEffect, useState } from "react";
import { Card } from "../components/Controls";
import { Icon } from "../components/DesktopIcons";
import { desktop } from "../services/desktop";
import type { LogEntry } from "../types";

const timeFormat = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
});

const tones = { INFO: "muted", WARN: "warning", ERROR: "error" } as const;

// Keep the current snapshot stable while the user scrolls or selects log text.
export const LogsPage = memo(function LogsPage() {
  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [level, setLevel] = useState("");
  const [keyword, setKeyword] = useState("");
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState("");

  async function refresh() {
    setLoading(true);
    setFailure("");
    try {
      const logs = await desktop.recentLogs();
      setEntries(logs.slice().reverse());
    } catch {
      setFailure("无法读取日志，请刷新重试。");
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => { void refresh(); }, []);

  async function openDirectory() {
    setFailure("");
    try {
      await desktop.openLogDir();
    } catch {
      setFailure("无法打开日志目录。");
    }
  }

  const query = keyword.trim().toLowerCase();
  const filtered = entries.filter((entry) =>
    (!level || entry.level === level) && entry.message.toLowerCase().includes(query));

  return (
    <Card title="最近日志" right={
      <div className="log-actions">
        <button type="button" className="button" onClick={refresh} disabled={loading}>
          <Icon name="refresh" size={14} />{loading ? "刷新中" : "刷新"}
        </button>
        <button type="button" className="button" onClick={openDirectory}>
          <Icon name="folder" size={14} />打开目录
        </button>
      </div>
    }>
      <div className="log-filters">
        <select aria-label="日志级别" value={level} onChange={(event) => setLevel(event.target.value)}>
          <option value="">全部级别</option>
          <option value="INFO">信息</option>
          <option value="WARN">警告</option>
          <option value="ERROR">错误</option>
        </select>
        <input type="search" aria-label="搜索日志" placeholder="搜索日志内容" value={keyword}
          onChange={(event) => setKeyword(event.target.value)} />
        <span role="status">{filtered.length} / {entries.length} 条</span>
      </div>
      {failure && <p className="log-failure" role="alert">{failure}</p>}
      {filtered.length > 0 ? (
        <ol className="log-list" aria-label="日志记录" tabIndex={0}>
          {filtered.map((entry, index) => (
            <li key={entry.time + "-" + index}>
              <time dateTime={entry.time} title={entry.time}>{timeFormat.format(new Date(entry.time))}</time>
              <strong data-tone={tones[entry.level]}>{entry.level}</strong>
              <code>{entry.message}</code>
            </li>
          ))}
        </ol>
      ) : !loading && !failure && (
        <p className="log-empty">{entries.length ? "没有符合筛选条件的日志。" : "暂无日志。"}</p>
      )}
    </Card>
  );
});

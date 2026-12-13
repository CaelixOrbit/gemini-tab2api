import { useCallback, useEffect, useRef, useState } from "react";
import { desktop } from "../services/desktop";
import type { LogEntry } from "../types";

// A dispatch can advance without appending a new row. Even when scrolling is
// paused, refresh its details without inserting, removing or reordering rows.
function updateProgress(current: LogEntry[], next: LogEntry[]) {
  const live = new Map(next.filter(entry => entry.event === "gateway.chat_dispatched" && entry.details?.last_stage)
    .map(entry => [entry.details.request_id, entry] as const));
  if (!live.size) return current;
  return current.map(entry => entry.event === "gateway.chat_dispatched"
    ? live.get(entry.details?.request_id) ?? entry : entry);
}

export function useRecentLogs() {
  const [latest, setLatest] = useState<LogEntry[]>([]);
  const [snapshot, setSnapshot] = useState<LogEntry[] | null>(null);
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState("");
  const reading = useRef(false);

  const refresh = useCallback(async (manual = false) => {
    if (reading.current) return;
    reading.current = true;
    if (manual) setLoading(true);
    try {
      const logs = await desktop.recentLogs();
      const next = logs.slice().reverse();
      setLatest(current => !manual && next.length === current.length && next[0]?.time === current[0]?.time
        ? updateProgress(current, next) : next);
      setSnapshot(current => current && (manual ? next : updateProgress(current, next)));
      setFailure("");
    } catch {
      setFailure("无法读取日志，请刷新重试。");
    } finally {
      reading.current = false;
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    const poll = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    poll();
    const timer = window.setInterval(poll, 2000);
    document.addEventListener("visibilitychange", poll);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [refresh]);

  // Hold the displayed records, even if they leave the backend's rolling window.
  const pause = useCallback(() => setSnapshot(current => current ?? latest), [latest]);
  return {
    entries: snapshot ?? latest, loading, failure,
    paused: snapshot !== null,
    hasUpdates: snapshot !== null && snapshot[0]?.time !== latest[0]?.time,
    pause,
    follow: () => setSnapshot(null),
    refresh: () => refresh(true),
  };
}

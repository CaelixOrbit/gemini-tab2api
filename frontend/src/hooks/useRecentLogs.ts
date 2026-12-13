import { useCallback, useEffect, useRef, useState } from "react";
import { desktop } from "../services/desktop";
import type { LogEntry } from "../types";

type Row = LogEntry & { key: string };

// Assign keys before filtering. Dispatch progress changes details in place.
function rows(entries: LogEntry[]): Row[] {
  const occurrences = new Map<string, number>();
  return entries.map(entry => {
    const id = [entry.time, entry.event, entry.details?.request_id, entry.details?.connection_id].join("/");
    const occurrence = occurrences.get(id) ?? 0;
    occurrences.set(id, occurrence + 1);
    return { ...entry, key: id + "/" + occurrence };
  }).reverse();
}

export function useRecentLogs(beforeUpdate: () => void) {
  const [entries, setEntries] = useState<Row[]>([]);
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState("");
  const reading = useRef(false);

  const refresh = useCallback(async (manual = false) => {
    if (reading.current) return;
    reading.current = true;
    if (manual) setLoading(true);
    try {
      const logs = await desktop.recentLogs();
      beforeUpdate();
      setEntries(rows(logs));
      setFailure("");
    } catch {
      setFailure("无法读取日志，请刷新重试。");
    } finally {
      reading.current = false;
      setLoading(false);
    }
  }, [beforeUpdate]);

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

  return { entries, loading, failure, refresh: () => refresh(true) };
}

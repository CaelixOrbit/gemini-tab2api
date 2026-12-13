import { useEffect, useState } from "react";
import { desktop, serviceMessage } from "../services/desktop";
import type { DesktopStatus, Release, UpdateStatus } from "../types";

const idle: UpdateStatus = { state: "idle", version: "", percent: 0, error: "" };

function versionTag(value: string) {
  return value && !value.startsWith("v") ? "v" + value : value;
}

export function useUpdate(version: string, mode: DesktopStatus["mode"]) {
  const [release, setRelease] = useState<Release>();
  const [checkedAt, setCheckedAt] = useState("");
  const [checking, setChecking] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [status, setStatus] = useState(idle);
  const [watch, setWatch] = useState(true);
  const current = version === "dev" ? "" : versionTag(version);
  const canInstall = mode === "prod" && !!current;
  const available = canInstall && !!release?.available;
  const latest = versionTag(status.version || release?.version || "");

  // Only read local updater state on mount. Network checks and downloads require a click.
  useEffect(() => {
    if (!canInstall || !watch) return;
    let stopped = false;
    let timer: number;
    async function poll() {
      try {
        const next = await desktop.updateStatus();
        if (stopped) return;
        setStatus(next);
        if (next.state === "downloading" || next.state === "verifying" || next.state === "installing") {
          timer = window.setTimeout(poll, 500);
        } else {
          setWatch(false);
        }
      } catch {
        if (stopped) return;
        setWatch(false);
        setError("暂时无法读取更新进度，请刷新状态。");
      }
    }
    void poll();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [canInstall, watch]);

  async function check() {
    setChecking(true);
    setError("");
    setRelease(undefined);
    setStatus(idle);
    try {
      setRelease(await desktop.checkUpdate());
      setCheckedAt(new Date().toLocaleString("zh-CN", { hour12: false }));
    } catch (err) {
      setError(serviceMessage(err, "无法检查更新，请检查网络连接后重试。"));
    } finally {
      setChecking(false);
    }
  }

  async function apply(restart: boolean) {
    if (!canInstall || pending || watch) return;
    setError("");
    setPending(true);
    try {
      if (restart) await desktop.restartToUpdate();
      else await desktop.startUpdate();
      setWatch(true);
    } catch (err) {
      setError(serviceMessage(err, restart ? "无法重启安装，请重试。" : "无法开始更新，请重试。"));
    } finally {
      setPending(false);
    }
  }

  async function open() {
    try {
      await desktop.openRelease();
    } catch {
      setError("无法打开 GitHub 发布页，请检查默认浏览器设置。");
    }
  }

  const label = {
    idle: checking ? "检查中…" : available ? "有新版本" : "检查更新",
    downloading: "下载中 " + status.percent + "%",
    verifying: "正在校验",
    ready: "重启更新",
    installing: "正在安装",
    failed: "更新失败",
  }[status.state];

  return {
    current, canInstall, available, latest, release, checkedAt, checking, pending, status, label,
    error: error || (status.state === "failed" ? serviceMessage(status.error, "更新失败，请重试或到发布页下载。") : ""),
    watch: canInstall && watch,
    refresh: () => { setError(""); setWatch(true); },
    check, open, start: () => apply(false), restart: () => apply(true),
  };
}

export type UpdateState = ReturnType<typeof useUpdate>;

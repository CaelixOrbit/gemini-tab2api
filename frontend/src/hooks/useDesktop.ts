import { useEffect, useRef, useState } from "react";
import { copyTargets, desktop } from "../services/desktop";
import type { CopyTarget, DesktopStatus } from "../types";

const initialStatus: DesktopStatus = {
  state: "starting",
  mode: "",
  version: "",
  address: "",
  chromiumSystem: false,
  chromiumInstall: "",
  chromiumProgress: 0,
  chromiumError: "",
  browserVisible: false,
  browserAvailable: false,
  browserWindowControls: false,
  closeToTray: false,
  extensionPath: "",
  error: "",
};

export function useDesktop() {
  const [status, setStatus] = useState(initialStatus);
  const [statusUnavailable, setStatusUnavailable] = useState(false);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState<CopyTarget | null>(null);
  const [failure, setFailure] = useState("");
  const copyTimer = useRef(0);
  const statusRevision = useRef(0);

  useEffect(() => {
    let mounted = true;
    let refreshing = false;

    async function refresh() {
      if (refreshing || document.visibilityState === "hidden") return;
      refreshing = true;
      const revision = statusRevision.current;
      try {
        const nextStatus = await desktop.status();
        if (mounted && revision === statusRevision.current) {
          setStatus(nextStatus);
          setStatusUnavailable(false);
        }
      } catch {
        if (mounted && revision === statusRevision.current) setStatusUnavailable(true);
      } finally {
        refreshing = false;
      }
    }

    void refresh();
    const timer = window.setInterval(refresh, 1000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      mounted = false;
      window.clearInterval(timer);
      window.clearTimeout(copyTimer.current);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);

  async function perform(action: () => Promise<unknown>, message: string) {
    setBusy(true);
    setFailure("");
    try {
      await action();
      return true;
    } catch {
      setFailure(message);
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function copy(target: CopyTarget) {
    const { label } = copyTargets[target];
    window.clearTimeout(copyTimer.current);
    setCopied(null);
    if (await perform(() => desktop.copy(target), "无法复制 " + label + "。")) {
      setCopied(target);
      copyTimer.current = window.setTimeout(() => setCopied(null), 1600);
    }
  }

  async function setBrowserVisible(visible: boolean) {
    const changed = await perform(() => desktop.setBrowserVisible(visible), visible ? "无法显示受管浏览器。" : "无法收起受管浏览器。");
    if (changed) {
      statusRevision.current += 1;
      setStatus((current) => ({ ...current, browserVisible: visible }));
    }
  }

  async function installChromium() {
    if (await perform(desktop.installChromium, "无法启动 Chromium 安装，请重试。")) {
      statusRevision.current += 1;
      setStatus((current) => ({ ...current, chromiumInstall: "installing", chromiumProgress: 0, chromiumError: "" }));
    }
  }

  const actions = { busy, unavailable: statusUnavailable, copied, copy, setBrowserVisible, installChromium };
  return {
    status, actions, failure,
    quit: () => perform(desktop.quit, "无法退出程序。"),
    minimise: () => perform(desktop.minimise, "无法最小化窗口。"),
    close: () => perform(() => desktop.close(status.closeToTray), "无法关闭窗口。"),
  };
}

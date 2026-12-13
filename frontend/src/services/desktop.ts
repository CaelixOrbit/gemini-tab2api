import { Call, Window } from "@wailsio/runtime";
import type { CopyTarget, DesktopStatus, LogEntry } from "../types";

const desktopService = "github.com/CaelixOrbit/gemini-tab2api/internal/desktop.Service.";

export const copyTargets = {
  address: { method: "CopyAddress", label: "API 地址" },
  key: { method: "CopyAPIKey", label: "API Key" },
  extension: { method: "CopyExtensionPath", label: "扩展路径" },
} as const;

function invoke(method: string, ...args: unknown[]) {
  return Call.ByName(desktopService + method, ...args);
}

export const desktop = {
  status: (): Promise<DesktopStatus> => invoke("Status"),
  copy: (target: CopyTarget) => invoke(copyTargets[target].method),
  setBrowserVisible: (visible: boolean) => invoke("SetBrowserVisible", visible),
  installChromium: () => invoke("InstallChromium"),
  recentLogs: (): Promise<LogEntry[]> => invoke("RecentLogs"),
  openLogDir: () => invoke("OpenLogDir"),
  quit: () => invoke("Quit"),
  minimise: () => Window.Minimise(),
  close: (toTray: boolean) => toTray ? Window.Hide() : Window.Close(),
};

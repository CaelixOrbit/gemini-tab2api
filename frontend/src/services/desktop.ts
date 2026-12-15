import { Call, Window } from "@wailsio/runtime";
import type { CopyTarget, DesktopStatus, LogEntry, Release, UpdateStatus } from "../types";

const desktopService = "github.com/CaelixOrbit/gemini-tab2api/internal/desktop.Service.";

export const copyTargets = {
  address: { method: "CopyAddress", label: "API 地址" },
  key: { method: "CopyAPIKey", label: "API Key" },
  extension: { method: "CopyExtensionPath", label: "扩展路径" },
} as const;

function invoke(method: string, ...args: unknown[]) {
  return Call.ByName(desktopService + method, ...args);
}

// Display only the service's user-facing sentence, never the underlying OS or HTTP error.
export function serviceMessage(error: unknown, fallback: string) {
  const message = error instanceof Error ? error.message : typeof error === "string" ? error : "";
  const text = message.split(/[：:\r\n]/, 1)[0].trim();
  return /^[\u4e00-\u9fff]/.test(text) && !/token|bearer|password|api[_ -]?key|gt2a_|[\\/=?]/i.test(text)
    ? text : fallback;
}

export const desktop = {
  status: (): Promise<DesktopStatus> => invoke("Status"),
  copy: (target: CopyTarget) => invoke(copyTargets[target].method),
  setBrowserVisible: (visible: boolean) => invoke("SetBrowserVisible", visible),
  installChromium: () => invoke("InstallChromium"),
  recentLogs: (): Promise<LogEntry[]> => invoke("RecentLogs"),
  openLogDir: () => invoke("OpenLogDir"),
  openCaptureDir: () => invoke("OpenCaptureDir"),
  captureFailures: (value: boolean) => invoke("SetCaptureFailures", value),
  quit: () => invoke("Quit"),
  minimise: () => Window.Minimise(),
  close: () => Window.Close(),
  autoStart: (value: boolean) => invoke("SetAutoStart", value),
  silentStart: (value: boolean) => invoke("SetSilentStart", value),
  closeToTray: (value: boolean) => invoke("SetCloseToTray", value),
  getAPIKey: (): Promise<string> => invoke("GetAPIKey"),
  generateAPIKey: (): Promise<string> => invoke("GenerateAPIKey"),
  saveAPIKey: (key: string) => invoke("SaveAPIKey", key),
  checkUpdate: (): Promise<Release> => invoke("CheckUpdate"),
  startUpdate: () => invoke("StartUpdate"),
  updateStatus: (): Promise<UpdateStatus> => invoke("UpdateStatus"),
  restartToUpdate: () => invoke("RestartToUpdate"),
  openRelease: () => invoke("OpenRelease"),
  clearBrowserProfile: () => invoke("ClearBrowserProfile"),
};

export type ConnectionState =
  | "starting" | "extension_disconnected" | "browser_restarting" | "browser_start_failed" | "extension_update_required"
  | "waiting_for_gemini" | "login_required" | "restricted" | "ready" | "stopped" | "error";
export type Tone = "ready" | "loading" | "warning" | "error" | "muted";
export type Stage = { text: string; tone: Tone };
export type CopyTarget = "address" | "key" | "extension";

export interface DesktopStatus {
  state: ConnectionState;
  mode: "" | "prod" | "dev";
  version: string;
  address: string;
  chromiumSystem: boolean;
  chromiumInstall: "" | "required" | "installing" | "failed";
  chromiumProgress: number;
  chromiumError: string;
  browserVisible: boolean;
  browserAvailable: boolean;
  browserWindowControls: boolean;
  closeToTray: boolean;
  extensionPath: string;
  error: string;
}

export interface Actions {
  busy: boolean;
  unavailable: boolean;
  copied: CopyTarget | null;
  copy: (target: CopyTarget) => void;
  installChromium: () => void;
  setBrowserVisible: (visible: boolean) => void;
}

export interface LogEntry {
  time: string;
  level: "INFO" | "WARN" | "ERROR";
  event: string;
  message: string;
  details: Record<string, string | number | boolean>;
}

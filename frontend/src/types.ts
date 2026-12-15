export type ConnectionState =
  | "starting" | "extension_disconnected" | "browser_restarting" | "browser_start_failed" | "extension_update_required"
  | "waiting_for_gemini" | "login_required" | "restricted" | "ready" | "stopped" | "error";
export type Tone = "ready" | "loading" | "warning" | "error" | "muted";
export type Stage = { text: string; tone: Tone };
export type CopyTarget = "address" | "key" | "extension";

export interface Release {
  version: string;
  available: boolean;
  notes: string;
  url: string;
}

export interface UpdateStatus {
  state: "idle" | "downloading" | "verifying" | "ready" | "installing" | "failed";
  version: string;
  percent: number;
  error: string;
}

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
  autoStart: boolean;
  silentStart: boolean;
  captureFailures: boolean;
  traySupported: boolean;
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
  openCaptureDir: () => void;
  setPreference: (name: "autoStart" | "silentStart" | "closeToTray" | "captureFailures", value: boolean) => void;
  setBrowserVisible: (visible: boolean) => void;
}

export interface NetworkEnd {
  id: number;
  transport: "fetch" | "xhr";
  reason: "load" | "abort" | "error" | "timeout";
  status?: number;
  skip?: "urlMismatch" | "nonTextResponseType";
  bytes: number;
  matched: number;
}

export interface NetworkTiming {
  before_click_seq?: number;
  click_seq?: number;
  after_click_seq?: number;
  stream_id?: number;
  request_seq?: number;
  post_init_seq?: number;
  post_prompt_seq?: number;
  post_close_seq?: number;
  post_unknown_seq?: number;
  channel_matched?: boolean;
  ack_seq?: number;
  done_seq?: number;
  main_offset_ms?: number;
  clock_gap_ms?: number;
  delivery_ms?: number;
  first_chunk_ms?: number;
  first_text_ms?: number;
  truncated?: boolean;
}

export interface NetworkStats {
  requests?: number;
  fetch_requests?: number;
  xhr_requests?: number;
  chunks?: number;
  bytes?: number;
  tokens?: number;
  too_long?: number;
  bad_base64?: number;
  no_leaf?: number;
  bad_utf8?: number;
  empty_text?: number;
  filtered_control?: number;
  matched?: number;
  early?: number;
  accepted?: number;
  snapshots?: number;
  dropped_snapshots?: number;
  rejected_texts?: number;
  texts?: number;
  deltas?: number;
  output_bytes?: number;
  rewrites?: number;
  emitted_rewrite?: boolean;
  last_rewrite_start?: number;
  last_rewrite_length?: number;
  gateway_deltas?: number;
  gateway_bytes?: number;
  saw_stop?: boolean;
  selected_id?: number;
  first_text_ms?: number;
  offsets_ms?: number[];
  ends?: NetworkEnd[];
}

export interface LogEntry {
  time: string;
  level: "INFO" | "WARN" | "ERROR";
  event: string;
  message: string;
  details: {
    network?: NetworkStats;
    timing?: NetworkTiming;
    [key: string]: string | number | boolean | NetworkStats | NetworkTiming | undefined;
  };
}

export const NET_SOURCE = '__GEMINI_TAB2API_NET__';
export const CAPTURE_CONTROL = '__GEMINI_TAB2API_CAPTURE__';
export const TAB_PORT = 'gemini-tab2api-tab';
export const GEMINI_PREFIX = 'https://gemini.google.com/';
export const GEMINI_APP = `${GEMINI_PREFIX}app`;
export const GEMINI_CONVERSATION = /^https:\/\/gemini\.google\.com\/app\/[a-zA-Z\d_-]+$/;
export const RESUME_CONVERSATIONS = 'resumeConversations';
export const EARLY_REQUEST_GRACE_MS = 30;
export const isGeminiApp = (url = '') => url === GEMINI_APP || GEMINI_CONVERSATION.test(url);

export type Transport = 'fetch' | 'xhr';
export type UplinkStage = 'init' | 'prompt' | 'close' | 'unknown';
export type EndReason = 'load' | 'abort' | 'timeout' | 'error';
export type SkipReason = 'urlMismatch' | 'nonTextResponseType';
export type StreamTotals = {
  chunks: number; bytes: number; tokens: number; too_long: number; bad_base64: number;
  no_leaf: number; bad_utf8: number; empty_text: number; filtered_control: number; matched: number;
};
export type NetworkStats = StreamTotals & {
  requests: number; fetch_requests: number; xhr_requests: number;
  early: number; accepted: number; snapshots: number; dropped_snapshots: number; rejected_texts: number;
  texts: number; deltas: number; output_bytes: number; saw_stop: boolean;
  rewrites: number; emitted_rewrite: boolean; last_rewrite_start?: number; last_rewrite_length?: number;
  selected_id?: number; first_text_ms?: number; offsets_ms: number[];
  ends: { id: number; transport: Transport; reason: EndReason; status?: number; skip?: SkipReason;
    bytes: number; matched: number }[];
};

export type ClockSample = { origin: number; now: number; wall: number };
export type MainStamp = { seq: number; main: ClockSample };
export type Timing = MainStamp & {
  kind: 'input_start' | 'input_end' | 'button_ready' | 'before_click' | 'click' | 'after_click'
    | 'xhr_open' | 'xhr_send' | 'fetch' | 'first_chunk' | 'first_text' | 'end'
    | 'post_init' | 'post_prompt' | 'post_close' | 'post_unknown' | 'ack' | 'done';
  matched?: boolean;
  streamId?: number;
  transport?: Transport;
  isolated?: ClockSample;
  received?: ClockSample;
};

export type NetMessage = {
  source: typeof NET_SOURCE;
  endpoint: 'process_session';
  id: number;
  transport: Transport;
} & (
  | { phase: 'request'; startedAt: number; channelId?: number; captureId?: string; opened?: MainStamp; sent?: MainStamp }
  | { phase: 'uplink'; channelId?: number; stage: UplinkStage; sent: MainStamp }
  | { phase: 'raw'; data: string }
  | { phase: 'truncated' }
  | { phase: 'snapshot'; text: string }
  | { phase: 'stats'; totals: StreamTotals; generationStarted?: boolean; generationDone?: boolean;
      firstChunk?: MainStamp; firstText?: MainStamp; ack?: MainStamp; done?: MainStamp }
  | { phase: 'end'; ended?: MainStamp; complete?: boolean; reason: EndReason; httpStatus?: number; skip?: SkipReason; totals: StreamTotals }
);

export type Attachment = { filename: string; mime_type: string; base64: string };

export type RunChat = {
  type: 'run_chat';
  requestId: string;
  model: string;
  reasoningEffort: string;
  stream?: boolean;
  captureFailures?: boolean;
  prompt: string;
  attachments?: Attachment[];
  conversationUrl: string;
  env?: 'prod' | 'dev';
};
export type ToTab = RunChat
  | { type: 'check_idle'; nonce: string }
  | { type: 'wake'; id: number; active: boolean }
  | { type: 'abort_chat'; requestId: string } | { type: 'check_quota'; requestId: string };

export type QuotaStatus = { reached: boolean; resetAt?: number };
export const QUOTA_MESSAGE = 'The managed Gemini profile has reached its usage limit.';

export type StreamError = {
  type: 'ext:stream_error';
  requestId: string;
  code: string;
  message: string;
  httpStatus: number;
  retryAfterSec?: number;
  quota?: QuotaStatus;
};
export type Terminal = (StreamError
  | { type: 'ext:stream_done'; requestId: string; source: 'network'; conversationUrl?: string }
  | { type: 'ext:request_cancelled'; requestId: string; recycle?: 'closed' | 'failed' }) & { quota?: QuotaStatus };

export function quotaStreamError(requestId: string, quota: QuotaStatus): StreamError {
  const remaining = (quota.resetAt ?? 0) - Date.now();
  return {
    type: 'ext:stream_error', requestId, code: 'rate_limit_exceeded', message: QUOTA_MESSAGE, httpStatus: 429,
    retryAfterSec: remaining > 0 && remaining <= 48 * 60 * 60_000 ? Math.ceil(remaining / 1000) : 60,
    quota,
  };
}
export type ChatStage = 'page_ready' | 'editor' | 'model' | 'effort' | 'attachments' | 'input'
  | 'send_button' | 'click' | 'confirm_submit' | 'wait_response' | 'receiving';

export type CaptureFrame = {
  type: 'ext:capture'; requestId: string; streamId: number; transport: Transport;
  kind: 'raw' | 'text' | 'truncated'; data: string;
};
export type TabEvent = Terminal | CaptureFrame
  | { type: 'ext:timing'; requestId: string; timing: Timing }
  | { type: 'ext:network_stats'; requestId: string; network: NetworkStats }
  | { type: 'ext:chat_progress'; requestId: string; stage: ChatStage; visibility: DocumentVisibilityState; focused: boolean }
  | { type: 'ext:stream_delta'; requestId: string; channel: 'text'; delta: string };
export type TabReady = {
  type: 'tab:ready';
  url: string;
  resumeConversations: true;
  loggedIn: boolean;
  pageReady: boolean;
  safeToReuse: boolean;
  loginRequired?: boolean;
  quota?: QuotaStatus;
  availableModels?: string[];
};
export type FromTab = TabReady
  | { type: 'tab:idle'; nonce: string; safe: boolean; url: string }
  | { type: 'tab:recycle'; requestId: string }
  | { type: 'tab:wait'; id: number; ms: number; requestId?: string }
  | { type: 'tab:event'; event: TabEvent } | { type: 'tab:quota'; requestId: string; quota?: QuotaStatus };

export const isSuccess = (status: number) => status >= 200 && status < 300;

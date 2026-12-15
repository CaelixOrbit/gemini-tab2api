import type { Browser } from 'wxt/browser';
import * as dom from './gemini-dom';
import type { FailureCapture } from './failure-capture';
import { sample, type RequestTiming } from './timing';
import { NetworkDiagnostic } from './network-stats';
import { isReplyText } from './process-session';
import { ReplyBuffer, ReplyInconsistentError } from './reply-buffer';
import { EARLY_REQUEST_GRACE_MS, isSuccess, NET_SOURCE, type EndReason, type NetMessage, type RunChat, type Transport } from './protocol';

type Port = Browser.runtime.Port;
type Capture = { transport: Transport; startedAt: number; channelId?: number; doneAt?: number; ended?: boolean };
export type Run = {
  requestId: string;
  port: Port;
  controller: AbortController;
  reply: ReplyBuffer;
  inconsistency?: ReplyInconsistentError;
  network: NetworkDiagnostic;
  timing?: RequestTiming;
  recording?: FailureCapture;
  submittedAt?: number;
  submittedEpoch?: number;
  snapshotAt?: number;
  loadedAt?: number;
  generationStarted?: boolean;
  lastNetworkId: number;
  candidates: Map<number, Capture>;
  pending: Map<number, Capture>;
  promptChannel?: number;
  channelMatched?: boolean;
  slowAbort: boolean;
  capture?: Capture;
  failure?: dom.GeminiError;
  interrupted: number;
  stats: {
    requests: number;
    early: number;
    accepted: number;
    snapshots: number;
    texts: number;
    sent: number;
    sawStop: boolean;
    earlyOffsetsMs: number[];
    droppedSnapshots: number;
    rejectedTexts: number;
    ends: { reason: EndReason; httpStatus?: number }[];
    pending: number;
    pendingOffsets: number[];
    createdAt: number;
  };
};

export function createRun(message: RunChat, connection: Port): Run {
  return {
    requestId: message.requestId, port: connection, controller: new AbortController(),
    network: new NetworkDiagnostic(), reply: new ReplyBuffer(message.stream ?? true), lastNetworkId: 0, candidates: new Map(), pending: new Map(),
    slowAbort: message.env === 'dev', interrupted: 0,
    stats: {
      requests: 0, early: 0, accepted: 0, snapshots: 0, texts: 0, sent: 0,
      sawStop: false, earlyOffsetsMs: [], droppedSnapshots: 0, rejectedTexts: 0, ends: [],
      pending: 0, pendingOffsets: [], createdAt: performance.now(),
    },
  };
}

export function markSubmitted(run: Run, submittedAt: number) {
  const submittedEpoch = performance.timeOrigin + submittedAt;
  run.submittedAt = submittedAt;
  run.submittedEpoch = submittedEpoch;
  for (const [id, entry] of run.pending) {
    if (entry.startedAt >= submittedEpoch - EARLY_REQUEST_GRACE_MS) admit(run, id, entry);
    else if (entry.channelId === undefined) run.pending.delete(id);
  }
}

function admit(run: Run, id: number, entry: Capture) {
  run.pending.delete(id);
  run.candidates.set(id, entry);
  run.lastNetworkId = Math.max(run.lastNetworkId, id);
  run.stats.accepted++;
  run.failure = undefined;
}

function channel(value?: number) {
  return value !== undefined && Number.isSafeInteger(value) && value > 0 ? value : undefined;
}

// A prompt after this click supersedes time-only admission. Only live GETs
// observed during this run can be promoted, never the previous turn's text.
function observePrompt(run: Run, data: Extract<NetMessage, { phase: 'uplink' }>): number | undefined {
  const id = channel(data.channelId);
  if (data.stage !== 'prompt' || id === undefined || run.promptChannel !== undefined || run.capture ||
      run.submittedAt === undefined || !run.timing?.afterClickMarker(data.sent, run.submittedAt)) return;
  run.promptChannel = id;
  for (const [streamId, entry] of run.candidates) {
    if (entry.channelId !== id) run.candidates.delete(streamId);
  }
  // Closed or unrelated provisional streams must not skew all-interrupted detection.
  run.stats.accepted = run.candidates.size;
  run.interrupted = 0;
  run.generationStarted = false;
  for (const [streamId, entry] of run.pending) {
    if (entry.channelId === id) admit(run, streamId, entry);
  }
  run.pending.clear();
  if (run.candidates.size) {
    run.channelMatched = true;
    return Math.max(...run.candidates.keys());
  }
}

function observeRequest(run: Run, data: Extract<NetMessage, { phase: 'request' }>): number | undefined {
  const { id, transport, startedAt } = data;
  if (!Number.isFinite(startedAt) || run.capture || run.candidates.has(id) || run.pending.has(id)) return;
  const entry = { transport, startedAt, channelId: channel(data.channelId) };
  if (run.submittedAt === undefined || run.submittedEpoch === undefined) {
    run.stats.pending++;
    if (run.stats.pendingOffsets.length < 5) run.stats.pendingOffsets.push(Math.round(performance.now() - run.stats.createdAt));
    run.pending.set(id, entry);
    return;
  }
  run.stats.requests++;
  const earliest = run.submittedEpoch - EARLY_REQUEST_GRACE_MS;
  if (startedAt < earliest) {
    run.stats.early++;
    if (run.stats.earlyOffsetsMs.length < 5) run.stats.earlyOffsetsMs.push(Math.round(startedAt - run.submittedEpoch));
  }
  if (run.promptChannel !== undefined) {
    if (entry.channelId !== run.promptChannel) return;
    admit(run, id, entry);
    run.channelMatched = true;
    return id;
  }
  if (id > run.lastNetworkId && (startedAt >= earliest || run.timing?.confirmEarlyRequest(data, run.submittedAt))) {
    admit(run, id, entry);
  } else if (entry.channelId !== undefined) {
    run.pending.set(id, entry);
  }
}

function transportError({ reason, httpStatus }: Extract<NetMessage, { phase: 'end' }>): dom.GeminiError {
  if (httpStatus !== undefined && !isSuccess(httpStatus)) {
    if (httpStatus === 401) return dom.loginError();
    if (httpStatus === 403) return new dom.GeminiError('gemini_access_denied', 'Gemini denied the request.', 403);
    if (httpStatus === 429) return new dom.GeminiError('rate_limit_exceeded', 'Gemini is rate limiting requests.', 429);
    return new dom.GeminiError('gemini_rpc_error', 'Gemini returned an unsuccessful response.', 502);
  }
  if (reason === 'timeout') return new dom.GeminiError('gemini_reply_timeout', 'The Gemini network response timed out.', 504);
  return new dom.GeminiError('gemini_rpc_error', 'The Gemini reply transport was interrupted.', 502);
}

export function observeReplies(
  current: () => Run | undefined, delta: (run: Run, text: string) => void, firstReply: (run: Run) => void,
) {
  window.addEventListener('message', (event: MessageEvent<NetMessage | null>) => {
    if (event.source !== window || event.origin !== location.origin) return;
    const data = event.data;
    const received = data?.phase === 'request' ? sample() : undefined;
    const run = current();
    if (data?.source !== NET_SOURCE || data.endpoint !== 'process_session' || !run ||
        !Number.isSafeInteger(data.id) || data.id <= 0 || (data.transport !== 'fetch' && data.transport !== 'xhr')) return;
    let matched: number | undefined;
    if (!run.controller.signal.aborted && !run.inconsistency) {
      if (data.phase === 'uplink') matched = observePrompt(run, data);
      else if (data.phase === 'request') matched = observeRequest(run, data);
    }
    try { run.timing?.observe(data, received, matched); } catch { /* Tracing is advisory. */ }
    if (data.phase === 'uplink') return;
    if (run.controller.signal.aborted) {
      // Include in-flight decoder totals in the final cancellation report,
      // without forwarding any more text or recording unrelated new requests.
      if (data.phase === 'stats' || data.phase === 'end') {
        run.network.observe(data, run.submittedAt !== undefined);
      }
      return;
    }
    try {
      run.recording?.observe(data);
    } catch {
      run.recording?.close();
      run.recording = undefined;
    }
    if (data.phase === 'raw' || data.phase === 'truncated') return;
    run.network.observe(data, run.submittedAt !== undefined);
    if (data.phase === 'request') return;
    if (run.pending.get(data.id)?.transport === data.transport &&
        (data.phase === 'end' || (data.phase === 'stats' && data.totals.matched > 0) ||
         (data.phase === 'snapshot' && typeof data.text === 'string' && isReplyText(data.text)))) {
      run.pending.delete(data.id);
    }
    if (run.submittedAt === undefined) return;
    // A rewrite of emitted text is terminal. Later frames can only add diagnostics.
    if (run.inconsistency) {
      if (data.phase === 'snapshot') run.stats.droppedSnapshots++;
      return;
    }
    const capture = run.candidates.get(data.id);
    if (!capture || capture.transport !== data.transport || capture.ended || (run.capture && run.capture !== capture)) {
      if (data.phase === 'snapshot') run.stats.droppedSnapshots++;
      return;
    }
    if (data.phase === 'stats') {
      // A pre-click text notification can still be queued when the button is clicked.
      if (!run.capture && data.firstText && run.timing?.afterClickMarker(data.firstText, run.submittedAt) === false) {
        run.candidates.delete(data.id);
        run.stats.accepted--;
        return;
      }
      if (data.generationStarted === true) run.generationStarted = true;
      if (data.generationDone === true) capture.doneAt ??= performance.now();
      else if (data.generationDone === false) capture.doneAt = undefined;
      return;
    }
    if (data.phase === 'snapshot' && typeof data.text === 'string') {
      run.stats.snapshots++;
      if (isReplyText(data.text)) {
        run.stats.texts++;
        if (!run.capture) {
          run.network.firstText(data.id, run.submittedAt);
          firstReply(run);
        }
        run.capture = capture;
        run.failure = undefined;
        const previous = run.reply.text;
        let chunk: string;
        try {
          chunk = run.reply.push(data.text);
        } catch (error) {
          if (!(error instanceof ReplyInconsistentError)) throw error;
          // The window message callback cannot throw into the chat promise.
          run.inconsistency = error;
          return;
        }
        delta(run, chunk);
        if (run.reply.text !== previous) run.snapshotAt = performance.now();
      } else run.stats.rejectedTexts++;
    } else if (data.phase === 'end') {
      capture.ended = true;
      run.candidates.delete(data.id);
      const { reason, httpStatus } = data;
      if (run.stats.ends.length < 5 && (reason === 'load' || reason === 'error' || reason === 'abort' || reason === 'timeout')) {
        run.stats.ends.push({ reason, httpStatus: Number.isInteger(httpStatus) ? httpStatus : undefined });
      }
      if (!run.capture) {
        // An ordinary load, even with no decoded text, isn't an interruption.
        if (data.reason === 'abort' || data.reason === 'error' || data.reason === 'timeout') run.interrupted++;
        return;
      }
      if (data.httpStatus === undefined || isSuccess(data.httpStatus)) {
        // Gemini may abort after a Done text frame or the ordered terminal pair.
        // The selected capture and an explicit successful HTTP status are required.
        if (data.reason === 'load' || (data.reason === 'abort' && data.httpStatus !== undefined &&
            (data.complete === true || capture.doneAt !== undefined) && !data.skip && run.capture === capture)) {
          run.loadedAt = performance.now();
          return;
        }
        if (data.reason === 'abort') return;
      }
      run.failure = transportError(data);
    }
  });
}

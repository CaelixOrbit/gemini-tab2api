import type { Browser } from 'wxt/browser';
import * as dom from './gemini-dom';
import type { FailureCapture } from './failure-capture';
import { sample, type RequestTiming } from './timing';
import { NetworkDiagnostic } from './network-stats';
import { isReplyText } from './process-session';
import { ReplyBuffer, ReplyInconsistentError } from './reply-buffer';
import { EARLY_REQUEST_GRACE_MS, isSuccess, NET_SOURCE, type EndReason, type NetMessage, type RunChat, type Transport } from './protocol';

type Port = Browser.runtime.Port;
type Capture = { transport: Transport; ended?: boolean };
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
  pending: Map<number, { transport: Transport; startedAt: number }>;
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
    if (entry.startedAt >= submittedEpoch - EARLY_REQUEST_GRACE_MS) {
      run.candidates.set(id, { transport: entry.transport });
      if (id > run.lastNetworkId) run.lastNetworkId = id;
      run.stats.accepted++;
    }
  }
  run.pending.clear();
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
    try { run.timing?.observe(data, received); } catch { /* Tracing is advisory. */ }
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
    if (data.phase === 'stats') {
      // Only live candidates admitted by this run can confirm the click.
      // This observation never locks the response stream or marks it complete.
      if (data.generationStarted === true && run.submittedAt !== undefined &&
          run.candidates.get(data.id)?.transport === data.transport) run.generationStarted = true;
      return;
    }
    // A rewrite of emitted text is terminal. Later frames can only add diagnostics.
    if (run.inconsistency) {
      if (data.phase === 'snapshot') run.stats.droppedSnapshots++;
      return;
    }
    if (run.submittedAt === undefined || run.submittedEpoch === undefined) {
      if (data.phase === 'request') {
        run.stats.pending++;
        if (run.stats.pendingOffsets.length < 5) run.stats.pendingOffsets.push(Math.round(performance.now() - run.stats.createdAt));
        if (Number.isFinite(data.startedAt)) run.pending.set(data.id, { transport: data.transport, startedAt: data.startedAt });
      } else if (data.phase === 'end' && run.pending.get(data.id)?.transport === data.transport) {
        run.pending.delete(data.id);
      }
      return;
    }
    if (data.phase === 'request') {
      run.stats.requests++;
      const earliest = run.submittedEpoch - EARLY_REQUEST_GRACE_MS;
      if (Number.isFinite(data.startedAt) && data.startedAt < earliest) {
        run.stats.early++;
        if (run.stats.earlyOffsetsMs.length < 5) run.stats.earlyOffsetsMs.push(Math.round(data.startedAt - run.submittedEpoch));
      }
      if (!run.capture && Number.isFinite(data.startedAt) && data.startedAt >= earliest && data.id > run.lastNetworkId) {
        run.lastNetworkId = data.id;
        run.candidates.set(data.id, { transport: data.transport });
        run.stats.accepted++;
        run.failure = undefined;
      }
      return;
    }
    const capture = run.candidates.get(data.id);
    if (!capture || capture.transport !== data.transport || capture.ended || (run.capture && run.capture !== capture)) {
      if (data.phase === 'snapshot') run.stats.droppedSnapshots++;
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
        // Gemini may abort a completed stream after its ordered terminal pair.
        // The selected capture and an explicit successful HTTP status are required.
        if (data.reason === 'load' || (data.reason === 'abort' && data.httpStatus !== undefined &&
            data.complete === true && !data.skip && run.capture === capture)) {
          run.loadedAt = performance.now();
          return;
        }
        if (data.reason === 'abort') return;
      }
      run.failure = transportError(data);
    }
  });
}

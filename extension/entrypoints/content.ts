import type { Browser } from 'wxt/browser';
import * as dom from '../lib/gemini-dom';
import { isReplyText } from '../lib/process-session';
import { ReplyBuffer } from '../lib/reply-buffer';
import {
  GEMINI_APP, GEMINI_CONVERSATION, isGeminiApp, isSuccess, NET_SOURCE, quotaStreamError, TAB_PORT,
  type EndReason, type FromTab, type NetMessage, type QuotaStatus, type RunChat, type Terminal, type ToTab, type Transport,
} from '../lib/protocol';

type Port = Browser.runtime.Port;
type Capture = { transport: Transport; ended?: boolean };
type Run = {
  requestId: string;
  port: Port;
  controller: AbortController;
  reply: ReplyBuffer;
  submittedAt?: number;
  snapshotAt?: number;
  loadedAt?: number;
  lastNetworkId: number;
  candidates: Map<number, Capture>;
  pending: Map<number, { transport: Transport; startedAt: number }>;
  slowAbort: boolean;
  capture?: Capture;
  failure?: { error: dom.GeminiError; at: number };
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

const REPLY_TIMEOUT = 300_000;
const IDLE_STABILITY = 120;
const UNCONFIRMED_FAILURE_GRACE = 1_000;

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

function requireAppPage(expected: string) {
  if (dom.hasLoginPrompt()) throw dom.loginError();
  if (!isGeminiApp(expected) || location.href !== expected) {
    throw new dom.GeminiError('gemini_conversation_changed', 'The Gemini page no longer matches the prepared conversation.', 503);
  }
}

async function waitForReply(run: Run, deadline: number, conversationUrl?: string): Promise<void> {
  const signal = run.controller.signal;
  let idleSince: number | undefined;
  while (performance.now() < deadline) {
    signal.throwIfAborted();
    if (conversationUrl !== undefined) requireAppPage(conversationUrl);
    else if (dom.hasLoginPrompt()) throw dom.loginError();
    const now = performance.now();
    const generating = dom.isGenerating();
    if (generating) run.stats.sawStop = true;
    if (run.failure && (run.capture || (!generating && now - run.failure.at >= UNCONFIRMED_FAILURE_GRACE))) {
      throw run.failure.error;
    }
    if (generating) {
      idleSince = undefined;
    } else if (dom.isLoggedIn()) {
      idleSince ??= now;
    } else {
      idleSince = undefined;
    }
    const completionAt = run.stats.sawStop ? idleSince : run.loadedAt;
    if (idleSince !== undefined && run.snapshotAt !== undefined && completionAt !== undefined &&
        now - Math.max(idleSince, run.snapshotAt, completionAt) >= IDLE_STABILITY) return;
    await dom.delay(100);
  }
  signal.throwIfAborted();
  if (run.snapshotAt === undefined) {
    throw new dom.GeminiError('gemini_reply_unavailable', 'No Gemini reply was received from the network.', 504);
  }
  throw new dom.GeminiError('gemini_reply_timeout', 'Gemini did not finish the reply in time.', 504);
}

export default defineContentScript({
  matches: ['https://gemini.google.com/*'],
  runAt: 'document_start',
  allFrames: false,
  world: 'ISOLATED',
  noScriptStartedPostMessage: true,
  main() {
    let port: Port | undefined;
    let retryDelay = 250;
    let active: Run | undefined;
    let lastReport = '';
    let clearQuota: { url: string; confirmed: boolean } | undefined;
    let availableModels: string[] | undefined;
    let probed = false;
    let probe: { controller: AbortController; done: Promise<void> } | undefined;

    function send(message: FromTab, target = port) {
      if (!target || target !== port) return;
      try {
        target.postMessage(message);
      } catch {
        // The disconnect listener handles a Port lost between the check and this send.
      }
    }

    function quotaForStatus(url: string): QuotaStatus | undefined {
      const quota = isGeminiApp(url) ? dom.quotaStatus() : undefined;
      if (quota?.reached !== false) {
        clearQuota = undefined;
        return quota;
      }
      if (clearQuota?.url !== url) {
        const candidate = clearQuota = { url, confirmed: false };
        setTimeout(() => {
          if (clearQuota !== candidate) return;
          clearQuota = { url, confirmed: true };
          reportReady();
        }, 250);
      }
      if (clearQuota.confirmed) return quota;
    }

    function reportReady() {
      if (document.readyState === 'loading') return;
      const url = location.href;
      const quota = quotaForStatus(url);
      const loggedIn = dom.isLoggedIn();
      const loginRequired = !loggedIn && dom.hasLoginPrompt();
      if (!loggedIn && (active || probe) && !loginRequired) return;
      if (!loggedIn) {
        availableModels = undefined;
        probed = false;
        probe?.controller.abort();
      }
      const message = {
        type: 'tab:ready', url, loggedIn, resumeConversations: true,
        ...(loginRequired ? { loginRequired } : {}),
        ...(quota ? { quota } : {}),
        ...(availableModels !== undefined ? { availableModels } : {}),
      } as const;
      const report = JSON.stringify(message);
      if (port && report !== lastReport) {
        send(message);
        lastReport = report;
      }
      if (port && loggedIn && !quota?.reached && isGeminiApp(url) && !active && !probe && !probed && dom.canProbeModels()) {
        probed = true;
        const controller = new AbortController();
        const done = dom.availableModels(controller.signal).then((models) => {
          if (!controller.signal.aborted) availableModels = models;
        }).catch(() => {}).finally(() => {
          probe = undefined;
          reportReady();
        });
        probe = { controller, done };
      }
    }

    function delta(run: Run, text: string) {
      if (text) {
        run.stats.sent += text.length;
        send({ type: 'tab:event', event: {
          type: 'ext:stream_delta', requestId: run.requestId, channel: 'text', delta: text,
        } }, run.port);
      }
    }

    function cancel(run: Run) {
      if (run.controller.signal.aborted) return;
      run.controller.abort();
      if (run.submittedAt !== undefined && dom.isGenerating()) dom.stop();
    }

    async function chat(run: Run, request: RunChat) {
      let deadline = performance.now() + REPLY_TIMEOUT;
      const { signal } = run.controller;
      const { requestId } = request;
      const attachments = request.attachments ?? [];
      let terminal: Terminal;
      try {
        signal.throwIfAborted();
        dom.requireQuotaAvailable();
        if (probe) {
          probe.controller.abort();
          await probe.done;
          probed = availableModels !== undefined;
        }
        signal.throwIfAborted();
        requireAppPage(request.conversationUrl);
        await dom.submit(request.prompt, request.model, request.reasoningEffort, signal, () => {
          requireAppPage(request.conversationUrl);
          const submittedAt = performance.now();
          run.submittedAt = submittedAt;
          for (const [id, entry] of run.pending) {
            if (entry.startedAt >= submittedAt - 2_000) {
              run.candidates.set(id, { transport: entry.transport });
              if (id > run.lastNetworkId) run.lastNetworkId = id;
              run.stats.accepted++;
            }
          }
          run.pending.clear();
          if (attachments.length) deadline = submittedAt + REPLY_TIMEOUT;
        }, attachments);
        const resumeUrl = request.conversationUrl === GEMINI_APP ? undefined : request.conversationUrl;
        await waitForReply(run, deadline, resumeUrl);
        signal.throwIfAborted();
        if (resumeUrl !== undefined) requireAppPage(resumeUrl);
        delta(run, run.reply.flush());
        const url = location.href;
        const quota = isGeminiApp(url) ? dom.quotaStatus() : undefined;
        terminal = {
          type: 'ext:stream_done', requestId, source: 'network',
          ...(GEMINI_CONVERSATION.test(url) ? { conversationUrl: url } : {}),
          ...(quota?.reached ? { quota } : {}),
        };
      } catch (error) {
        if (signal.aborted) terminal = { type: 'ext:request_cancelled', requestId };
        else {
          const failure = error instanceof dom.GeminiError ? error :
            new dom.GeminiError('gemini_ui_unavailable', 'Gemini page interaction failed.', 503);
          terminal = failure.quota?.reached ? quotaStreamError(requestId, failure.quota) : {
            type: 'ext:stream_error', requestId, code: failure.code, message: failure.message, httpStatus: failure.httpStatus,
          };
        }
      }
      active = undefined;
      console.info('[gt2a] chat', {
        id: requestId.slice(0, 8),
        ...run.stats,
        slowAbort: run.slowAbort,
        terminal: terminal.type,
        ...(terminal.type === 'ext:stream_error' ? { code: terminal.code } : {}),
        loggedIn: dom.isLoggedIn(),
        generating: dom.isGenerating(),
        urlPath: location.pathname,
      });
      send({ type: 'tab:event', event: terminal }, run.port);
      reportReady();
    }

    window.addEventListener('message', (event: MessageEvent<NetMessage | null>) => {
      if (event.source !== window || event.origin !== location.origin) return;
      const data = event.data;
      const run = active;
      if (data?.source !== NET_SOURCE || data.endpoint !== 'process_session' || !run ||
          run.controller.signal.aborted ||
          !Number.isSafeInteger(data.id) || data.id <= 0 || (data.transport !== 'fetch' && data.transport !== 'xhr')) return;
      if (run.submittedAt === undefined) {
        if (data.phase === 'request') {
          run.stats.pending++;
          if (run.stats.pendingOffsets.length < 5) run.stats.pendingOffsets.push(Math.round(performance.now() - run.stats.createdAt));
          if (Number.isFinite(data.startedAt)) run.pending.set(data.id, { transport: data.transport, startedAt: data.startedAt });
        }
        return;
      }
      if (data.phase === 'request') {
        run.stats.requests++;
        if (Number.isFinite(data.startedAt) && data.startedAt < run.submittedAt) {
          run.stats.early++;
          if (run.stats.earlyOffsetsMs.length < 5) run.stats.earlyOffsetsMs.push(Math.round(data.startedAt - run.submittedAt));
        }
        if (!run.capture && Number.isFinite(data.startedAt) && data.startedAt >= run.submittedAt && data.id > run.lastNetworkId) {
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
          run.capture = capture;
          run.failure = undefined;
          const previous = run.reply.text;
          delta(run, run.reply.push(data.text));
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
          if (!run.slowAbort && data.reason === 'abort' && run.candidates.size === 0) {
            run.failure = {
              error: new dom.GeminiError('gemini_reply_unavailable', 'Gemini ended the reply stream before any text arrived.', 504),
              at: performance.now(),
            };
          }
          return;
        }
        if (data.httpStatus === undefined || isSuccess(data.httpStatus)) {
          if (data.reason === 'abort') return;
          if (data.reason === 'load') {
            run.loadedAt = performance.now();
            return;
          }
        }
        run.failure = { error: transportError(data), at: performance.now() };
      }
    });

    function retry() {
      setTimeout(connect, retryDelay);
      retryDelay = Math.min(retryDelay * 2, 5_000);
    }

    function connect() {
      let connection: Port;
      try {
        connection = browser.runtime.connect({ name: TAB_PORT });
      } catch {
        retry();
        return;
      }
      const connectedAt = performance.now();
      port = connection;
      lastReport = '';
      connection.onDisconnect.addListener(() => {
        void browser.runtime.lastError;
        if (port !== connection) return;
        port = undefined;
        if (active?.port === connection) cancel(active);
        if (performance.now() - connectedAt >= 1_000) retryDelay = 250;
        retry();
      });
      connection.onMessage.addListener((message: ToTab) => {
        if (port !== connection) return;
        if (message.type === 'check_quota') {
          send({ type: 'tab:quota', requestId: message.requestId, quota: dom.quotaStatus() }, connection);
        } else if (message.type === 'abort_chat') {
          if (active?.requestId === message.requestId) cancel(active);
        } else if (message.type === 'run_chat') {
          if (active) {
            if (active.requestId !== message.requestId) send({ type: 'tab:event', event: {
              type: 'ext:stream_error', requestId: message.requestId, code: 'bridge_busy',
              message: 'The Gemini tab is already handling a request.', httpStatus: 429,
            } }, connection);
            return;
          }
          active = {
            requestId: message.requestId, port: connection, controller: new AbortController(),
            reply: new ReplyBuffer(), lastNetworkId: 0, candidates: new Map(), pending: new Map(),
            slowAbort: message.env === 'dev',
            stats: {
              requests: 0, early: 0, accepted: 0, snapshots: 0, texts: 0, sent: 0,
              sawStop: false, earlyOffsetsMs: [], droppedSnapshots: 0, rejectedTexts: 0, ends: [],
              pending: 0, pendingOffsets: [], createdAt: performance.now(),
            },
          };
          void chat(active, message);
        }
      });
      reportReady();
    }

    let reportTimer: ReturnType<typeof setTimeout> | undefined;
    const observer = new MutationObserver(() => {
      reportTimer ??= setTimeout(() => {
        reportTimer = undefined;
        reportReady();
      }, 50);
    });
    observer.observe(document, {
      childList: true, subtree: true, characterData: true, attributes: true,
      attributeFilter: ['class', 'style', 'hidden', 'inert', 'aria-hidden', 'aria-expanded', 'aria-label', 'aria-disabled', 'aria-busy', 'disabled', 'readonly', 'contenteditable', 'role', 'href', 'data-test-id'],
    });
    document.addEventListener('DOMContentLoaded', reportReady, { once: true });
    window.addEventListener('popstate', reportReady);
    window.addEventListener('focus', reportReady);
    connect();
  },
});

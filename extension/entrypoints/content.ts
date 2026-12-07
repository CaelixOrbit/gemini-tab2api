import type { Browser } from 'wxt/browser';
import * as dom from '../lib/gemini-dom';
import { isReplyText } from '../lib/process-session';
import { ReplyBuffer } from '../lib/reply-buffer';
import {
  isSuccess, NET_SOURCE, TAB_PORT, type FromTab, type NetMessage, type RunChat, type Terminal, type ToTab, type Transport,
} from '../lib/protocol';

type Port = Browser.runtime.Port;
type Run = {
  requestId: string;
  port: Port;
  controller: AbortController;
  reply: ReplyBuffer;
  submittedAt?: number;
  snapshotAt?: number;
  loadedAt?: number;
  capture?: { id: number; transport: Transport; hasText: boolean; ended: boolean };
};

const REPLY_TIMEOUT = 300_000;
const IDLE_STABILITY = 120;

async function waitForReply(run: Run, deadline: number): Promise<void> {
  const signal = run.controller.signal;
  let sawStop = false;
  let idleSince: number | undefined;
  while (performance.now() < deadline) {
    signal.throwIfAborted();
    if (dom.hasLoginPrompt()) throw dom.loginError();
    const now = performance.now();
    if (dom.isGenerating()) {
      sawStop = true;
      idleSince = undefined;
    } else if (dom.isLoggedIn()) {
      idleSince ??= now;
    } else {
      idleSince = undefined;
    }
    const completionAt = sawStop ? idleSince : run.loadedAt;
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

    function reportReady() {
      if (document.readyState === 'loading') return;
      const loggedIn = dom.isLoggedIn();
      const loginRequired = !loggedIn && dom.hasLoginPrompt();
      if (!loggedIn && (active || probe) && !loginRequired) return;
      if (!loggedIn) {
        availableModels = undefined;
        probed = false;
        probe?.controller.abort();
      }
      const message = {
        type: 'tab:ready', url: location.href, loggedIn,
        ...(loginRequired ? { loginRequired } : {}),
        ...(availableModels !== undefined ? { availableModels } : {}),
      } as const;
      const report = JSON.stringify(message);
      if (port && report !== lastReport) {
        send(message);
        lastReport = report;
      }
      if (port && loggedIn && !active && !probe && !probed && dom.canProbeModels()) {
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
      if (text) send({ type: 'tab:event', event: {
        type: 'ext:stream_delta', requestId: run.requestId, channel: 'text', delta: text,
      } }, run.port);
    }

    function cancel(run: Run) {
      if (run.controller.signal.aborted) return;
      run.controller.abort();
      if (run.submittedAt !== undefined && dom.isGenerating()) dom.stop();
    }

    async function chat(run: Run, request: RunChat) {
      const deadline = performance.now() + REPLY_TIMEOUT;
      const { signal } = run.controller;
      const { requestId } = request;
      let terminal: Terminal;
      try {
        if (probe) {
          probe.controller.abort();
          await probe.done;
          probed = availableModels !== undefined;
        }
        signal.throwIfAborted();
        await dom.submit(request.prompt, request.model, request.reasoningEffort, signal, () => {
          run.submittedAt = performance.now();
        });
        await waitForReply(run, deadline);
        signal.throwIfAborted();
        delta(run, run.reply.flush());
        terminal = { type: 'ext:stream_done', requestId, source: 'network', conversationUrl: location.href };
      } catch (error) {
        if (signal.aborted) terminal = { type: 'ext:request_cancelled', requestId };
        else {
          const failure = error instanceof dom.GeminiError ? error :
            new dom.GeminiError('gemini_ui_unavailable', 'Gemini page interaction failed.', 503);
          terminal = {
            type: 'ext:stream_error', requestId, code: failure.code, message: failure.message, httpStatus: failure.httpStatus,
          };
        }
      }
      active = undefined;
      send({ type: 'tab:event', event: terminal }, run.port);
      reportReady();
    }

    window.addEventListener('message', (event: MessageEvent<NetMessage | null>) => {
      if (event.source !== window || event.origin !== location.origin) return;
      const data = event.data;
      const run = active;
      if (data?.source !== NET_SOURCE || data.endpoint !== 'process_session' || !run ||
          run.controller.signal.aborted || run.submittedAt === undefined ||
          !Number.isSafeInteger(data.id) || data.id <= 0 || (data.transport !== 'fetch' && data.transport !== 'xhr')) return;
      if (data.phase === 'request') {
        if (Number.isFinite(data.startedAt) && data.startedAt >= run.submittedAt && data.id > (run.capture?.id ?? 0)) {
          run.capture = { id: data.id, transport: data.transport, hasText: false, ended: false };
        }
        return;
      }
      const capture = run.capture;
      if (!capture || capture.id !== data.id || capture.transport !== data.transport || capture.ended) return;
      if (data.phase === 'snapshot' && typeof data.text === 'string' && isReplyText(data.text)) {
        const previous = run.reply.text;
        delta(run, run.reply.push(data.text));
        if (run.reply.text !== previous) {
          run.snapshotAt = performance.now();
          run.loadedAt = undefined;
        }
        if (run.reply.text === data.text) capture.hasText = true;
      } else if (data.phase === 'end') {
        capture.ended = true;
        if (capture.hasText && data.reason === 'load' && (data.httpStatus === undefined || isSuccess(data.httpStatus))) {
          run.loadedAt = performance.now();
        }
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
        if (message.type === 'abort_chat') {
          if (active?.requestId === message.requestId) cancel(active);
        } else if (message.type === 'run_chat') {
          if (active) {
            if (active.requestId !== message.requestId) send({ type: 'tab:event', event: {
              type: 'ext:stream_error', requestId: message.requestId, code: 'bridge_busy',
              message: 'The Gemini tab is already handling a request.', httpStatus: 429,
            } }, connection);
            return;
          }
          active = { requestId: message.requestId, port: connection, controller: new AbortController(), reply: new ReplyBuffer() };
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
      childList: true, subtree: true, attributes: true,
      attributeFilter: ['class', 'style', 'hidden', 'inert', 'aria-hidden', 'aria-expanded', 'aria-label', 'aria-disabled', 'disabled', 'contenteditable', 'role', 'href', 'data-test-id'],
    });
    document.addEventListener('DOMContentLoaded', reportReady, { once: true });
    window.addEventListener('popstate', reportReady);
    connect();
  },
});

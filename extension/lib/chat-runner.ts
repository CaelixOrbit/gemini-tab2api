import type { Browser } from 'wxt/browser';
import * as dom from './gemini-dom';
import { submit } from './gemini-submit';
import { createRun, markSubmitted, observeReplies, type Run } from './reply-capture';
import {
  GEMINI_APP, GEMINI_CONVERSATION, isGeminiApp, quotaStreamError, type FromTab, type RunChat, type Terminal,
} from './protocol';

type Port = Browser.runtime.Port;

const REPLY_TIMEOUT = 300_000;
const IDLE_STABILITY = 120;
const UNCONFIRMED_FAILURE_GRACE = 1_000;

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

export function createChatRunner(
  send: (message: FromTab, target: Port) => void,
  reportReady: () => void,
  interruptProbe: () => Promise<void> | undefined,
) {
  let active: Run | undefined;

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
      const interrupted = interruptProbe();
      if (interrupted) await interrupted;
      signal.throwIfAborted();
      requireAppPage(request.conversationUrl);
      await submit(request.prompt, request.model, request.reasoningEffort, signal, () => {
        requireAppPage(request.conversationUrl);
        const submittedAt = performance.now();
        markSubmitted(run, submittedAt);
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

  observeReplies(() => active, delta);

  function start(message: RunChat, connection: Port) {
    if (active) {
      if (active.requestId !== message.requestId) send({ type: 'tab:event', event: {
        type: 'ext:stream_error', requestId: message.requestId, code: 'bridge_busy',
        message: 'The Gemini tab is already handling a request.', httpStatus: 429,
      } }, connection);
      return;
    }
    active = createRun(message, connection);
    void chat(active, message);
  }

  return {
    start,
    get busy() { return !!active; },
    abort(requestId: string) {
      if (active?.requestId === requestId) cancel(active);
    },
    disconnect(port: Port) {
      if (active?.port === port) cancel(active);
    },
  };
}

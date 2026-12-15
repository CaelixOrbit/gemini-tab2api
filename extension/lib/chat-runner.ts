import { RequestTiming } from './timing';
import { FailureCapture } from './failure-capture';
import { confirmLease, delay } from './tab-clock';
import type { Browser } from 'wxt/browser';
import * as dom from './gemini-dom';
import { submit } from './gemini-submit';
import { ReplyInconsistentError } from './reply-buffer';
import { createRun, markSubmitted, observeReplies, type Run } from './reply-capture';
import {
  GEMINI_APP, GEMINI_CONVERSATION, isGeminiApp, NET_SOURCE, quotaStreamError,
  type ChatStage, type FromTab, type NetMessage, type RunChat, type Terminal, type Transport,
} from './protocol';

type Port = Browser.runtime.Port;

const REPLY_TIMEOUT = 300_000;
const SUBMIT_TIMEOUT = 12_000;
const IDLE_STABILITY = 120;
const INTERRUPTED_IDLE_TIMEOUT = 5_000;

function requireAppPage(expected: string) {
  if (dom.hasLoginPrompt()) throw dom.loginError();
  if (!isGeminiApp(expected) || location.href !== expected) {
    throw new dom.GeminiError('gemini_conversation_changed', 'The Gemini page no longer matches the prepared conversation.', 503);
  }
}

async function waitForReply(
  run: Run, deadline: number, report: () => void, draftCleared: () => boolean,
  progress: (stage: ChatStage) => void, conversationUrl?: string,
): Promise<void> {
  const signal = run.controller.signal;
  let idleSince: number | undefined;
  let clearedSince: number | undefined;
  let confirmed = false;
  let interruptedIdle: { editor: HTMLElement; accepted: number; since: number } | undefined;
  if (!run.capture) progress('confirm_submit');
  while (performance.now() < deadline) {
    signal.throwIfAborted();
    if (run.inconsistency) throw run.inconsistency;
    if (conversationUrl !== undefined) requireAppPage(conversationUrl);
    else if (dom.hasLoginPrompt()) throw dom.loginError();
    const now = performance.now();
    const generating = dom.isGenerating();
    if (generating) run.stats.sawStop = true;
    report();
    if (!confirmed) {
      // A candidate XHR can abort empty with the original draft still present.
      // Never retry the click: a delayed submission could otherwise post twice.
      const started = run.capture || generating || run.generationStarted || run.channelMatched;
      if (!started && draftCleared()) clearedSince ??= now;
      else clearedSince = undefined;
      if (started || (clearedSince !== undefined && now - clearedSince >= 300)) {
        confirmed = true;
        if (!run.capture) progress('wait_response');
      } else {
        dom.requireQuotaAvailable();
        if (run.submittedAt !== undefined && now - run.submittedAt >= SUBMIT_TIMEOUT) {
          throw new dom.GeminiError('gemini_submit_unconfirmed', 'Gemini did not confirm submission. The message was not sent again.', 503);
        }
      }
    }
    if (run.failure) throw run.failure;
    // In both environments, an empty abort alone is inconclusive. Require
    // every candidate to have been interrupted AND a continuously idle editor.
    const accepted = run.stats.accepted;
    const editor = confirmed && !generating && !run.capture && accepted > 0 &&
      run.interrupted === accepted && !run.candidates.size && isGeminiApp(location.href)
      ? dom.readyEditor() : undefined;
    if (!editor || dom.hasEditorDraft(editor)) {
      interruptedIdle = undefined;
    } else if (interruptedIdle?.editor !== editor || interruptedIdle.accepted !== accepted) {
      // A stream can open and close entirely between two polling ticks.
      interruptedIdle = { editor, accepted, since: now };
    } else if (now - interruptedIdle.since >= INTERRUPTED_IDLE_TIMEOUT) {
      dom.requireQuotaAvailable(editor);
      throw new dom.GeminiError('gemini_reply_unavailable', 'All response streams were interrupted without reply text.', 504);
    }
    if (generating) {
      idleSince = undefined;
    } else if (dom.isLoggedIn()) {
      idleSince ??= now;
    } else {
      idleSince = undefined;
    }
    // After end, only the transport's own success/abort checks can supply loadedAt.
    const doneAt = run.capture?.ended ? undefined : run.capture?.doneAt;
    const completionAt = run.stats.sawStop ? idleSince : (run.loadedAt ?? doneAt);
    if (idleSince !== undefined && run.snapshotAt !== undefined && completionAt !== undefined &&
        now - Math.max(idleSince, run.snapshotAt, completionAt) >= IDLE_STABILITY) return;
    await delay(100, signal);
  }
  signal.throwIfAborted();
  if (run.inconsistency) throw run.inconsistency;
  if (run.snapshotAt === undefined) {
    throw new dom.GeminiError('gemini_reply_unavailable', 'No Gemini reply was received from the network.', 504);
  }
  throw new dom.GeminiError('gemini_reply_timeout', 'Gemini did not finish the reply in time.', 504);
}

export function createChatRunner(
  send: (message: FromTab, target: Port) => void,
  reportReady: () => void,
) {
  let active: Run | undefined;
  let previous: { url: string; until: number; controller: AbortController } | undefined;

  // Gemini can hide Stop before the selected stream ends. Track only that
  // stream across the gap between leases, without keeping its reply or Run.
  function watchStream(url: string, id: number, transport: Transport) {
    previous?.controller.abort();
    const controller = new AbortController();
    const grace = 2_500;
    previous = { url, until: performance.now() + grace, controller };
    window.addEventListener('message', event => {
      if (event.source !== window || event.origin !== location.origin) return;
      const data = event.data as NetMessage;
      if (data?.source === NET_SOURCE && data.endpoint === 'process_session' && data.phase === 'end' &&
          data.id === id && data.transport === transport) controller.abort();
    }, { signal: controller.signal });
    void delay(grace, controller.signal).then(() => {
      controller.abort();
      if (previous?.controller === controller) previous = undefined;
    });
  }

  function progress(run: Run, stage: ChatStage) {
    send({ type: 'tab:event', event: {
      type: 'ext:chat_progress', requestId: run.requestId, stage,
      visibility: document.visibilityState, focused: document.hasFocus(),
    } }, run.port);
  }

  function reportNetwork(run: Run, final = false) {
    const network = run.network.snapshot(run, final);
    if (network) send({ type: 'tab:event', event: {
      type: 'ext:network_stats', requestId: run.requestId, network,
    } }, run.port);
  }

  function delta(run: Run, text: string) {
    if (text) {
      run.stats.sent += text.length;
      run.network.delta(text);
      send({ type: 'tab:event', event: {
        type: 'ext:stream_delta', requestId: run.requestId, channel: 'text', delta: text,
      } }, run.port);
    }
  }

  // Keep the lease until the Stop control has appeared, been clicked once,
  // and the editor has stayed idle. The worker bounds even a frozen document.
  async function stopSubmitted(run: Run, url: string): Promise<boolean> {
    const deadline = performance.now() + 3_000;
    let clicked = false;
    let idleSince: number | undefined;
    while (active === run && performance.now() < deadline) {
      if (url === GEMINI_APP && GEMINI_CONVERSATION.test(location.href)) url = location.href;
      if (location.href !== url) return false;
      if (!clicked) {
        clicked = dom.stop();
      } else if (!dom.isGenerating() && dom.readyEditor()) {
        idleSince ??= performance.now();
        if (performance.now() - idleSince >= 250) return true;
      } else {
        idleSince = undefined;
      }
      if (!await delay(100)) return false;
    }
    return false;
  }

  async function chat(run: Run, request: RunChat) {
    let deadline = performance.now() + REPLY_TIMEOUT;
    const { signal } = run.controller;
    const { requestId } = request;
    const attachments = request.attachments ?? [];
    let terminal: Terminal;
    try {
      signal.throwIfAborted();
      progress(run, 'page_ready');
      dom.requireQuotaAvailable();
      requireAppPage(request.conversationUrl);
      if (previous?.url === request.conversationUrl && performance.now() < previous.until) {
        const done = AbortSignal.any([signal, previous.controller.signal]);
        if (!done.aborted) await new Promise<void>(resolve => {
          done.addEventListener('abort', () => resolve(), { once: true });
        });
        signal.throwIfAborted();
        const leased = await confirmLease(requestId, signal);
        signal.throwIfAborted();
        if (!leased) throw dom.uiError('The Gemini request is no longer active.');
        dom.requireQuotaAvailable();
        requireAppPage(request.conversationUrl);
      }
      const draftCleared = await submit(requestId, request.prompt, request.model, request.reasoningEffort, signal, () => {
        requireAppPage(request.conversationUrl);
        const submittedAt = performance.now();
        markSubmitted(run, submittedAt);
        if (attachments.length) deadline = submittedAt + REPLY_TIMEOUT;
        return submittedAt;
      }, attachments, (stage) => progress(run, stage), run.timing);
      const resumeUrl = request.conversationUrl === GEMINI_APP ? undefined : request.conversationUrl;
      await waitForReply(run, deadline, () => reportNetwork(run), draftCleared, stage => progress(run, stage), resumeUrl);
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
      const id = run.network.selectedStreamId;
      if (terminal.conversationUrl && id !== undefined && run.capture && !run.capture.ended) {
        watchStream(terminal.conversationUrl, id, run.capture.transport);
      }
    } catch (error) {
      if (signal.aborted) {
        if (run.submittedAt !== undefined && !await stopSubmitted(run, request.conversationUrl).catch(() => false)) {
          reportNetwork(run, true);
          if (active === run) active = undefined;
          send({ type: 'tab:recycle', requestId }, run.port);
          return;
        }
        terminal = { type: 'ext:request_cancelled', requestId };
      } else {
        const failure = run.inconsistency || error instanceof ReplyInconsistentError
          ? new dom.GeminiError('gemini_network_reply_inconsistent', 'Gemini rewrote previously emitted reply text. The request was not retried.', 502)
          : error instanceof dom.GeminiError ? error :
          new dom.GeminiError('gemini_ui_unavailable', 'Gemini page interaction failed.', 503);
        terminal = failure.quota?.reached ? quotaStreamError(requestId, failure.quota) : {
          type: 'ext:stream_error', requestId, code: failure.code, message: failure.message, httpStatus: failure.httpStatus,
        };
      }
    }
    try {
      run.recording?.finish();
    } catch {
      run.recording?.close();
    }
    reportNetwork(run, true);
    if (active === run) active = undefined;
    console.info('[gt2a] chat', {
      id: requestId.slice(0, 8),
      ...run.stats,
      slowAbort: run.slowAbort,
      terminal: terminal.type,
      ...(terminal.type === 'ext:stream_error' ? { code: terminal.code } : {}),
      loggedIn: dom.isLoggedIn(),
      generating: dom.isGenerating(),
    });
    send({ type: 'tab:event', event: terminal }, run.port);
    reportReady();
  }

  observeReplies(() => active, delta, (run) => progress(run, 'receiving'));

  function start(message: RunChat, connection: Port) {
    if (active) {
      if (active.requestId !== message.requestId) send({ type: 'tab:event', event: {
        type: 'ext:stream_error', requestId: message.requestId, code: 'bridge_busy',
        message: 'The Gemini tab is already handling a request.', httpStatus: 429,
      } }, connection);
      return;
    }
    active = createRun(message, connection);
    active.timing = new RequestTiming(timing => send({ type: 'tab:event', event: {
      type: 'ext:timing', requestId: message.requestId, timing,
    } }, connection));
    if (message.captureFailures === true) {
      try {
        const recording = new FailureCapture(message.requestId, event => send({ type: 'tab:event', event }, connection));
        active.recording = recording;
        active.controller.signal.addEventListener('abort', () => recording.close(), { once: true });
      } catch {
        // Optional capture must never prevent submission.
      }
    }
    void chat(active, message);
  }

  return {
    start,
    get busy() { return !!active; },
    abort(requestId: string) {
      if (active?.requestId !== requestId) return;
      // Flush before attempting to stop the page: the worker may have to
      // recycle a non-responsive tab before the usual terminal report.
      reportNetwork(active, true);
      active.controller.abort();
    },
    disconnect(port: Port) {
      if (active?.port === port) {
        active.controller.abort();
        active = undefined;
      }
    },
  };
}

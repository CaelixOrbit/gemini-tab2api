import type { Browser } from 'wxt/browser';
import { createChatRunner } from '../lib/chat-runner';
import * as dom from '../lib/gemini-dom';
import { visibleModels, modelPickerReady } from '../lib/gemini-models';
import { bindClock, delay } from '../lib/tab-clock';
import { isGeminiApp, TAB_PORT, type FromTab, type QuotaStatus, type ToTab } from '../lib/protocol';

type Port = Browser.runtime.Port;

export default defineContentScript({
  matches: ['https://gemini.google.com/*'],
  runAt: 'document_start',
  allFrames: false,
  world: 'ISOLATED',
  noScriptStartedPostMessage: true,
  main() {
    let port: Port | undefined;
    let retryDelay = 250;
    let lastReport = '';
    let clearQuota: { url: string; confirmed: boolean } | undefined;
    let availableModels: string[] | undefined;
    let readinessTimer: Promise<void> | undefined;
    const readinessDeadline = performance.now() + 15_000;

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
        void delay(250).then(() => {
          if (clearQuota !== candidate) return;
          clearQuota = { url, confirmed: true };
          reportReady();
        });
      }
      if (clearQuota.confirmed) return quota;
    }

    function reportReady() {
      if (document.readyState === 'loading') return;
      const url = location.href;
      const quota = quotaForStatus(url);
      const loggedIn = dom.isLoggedIn();
      const loginRequired = !loggedIn && dom.hasLoginPrompt();
      if (!loggedIn && runner.busy && !loginRequired) return;
      if (!loggedIn) availableModels = undefined;
      else availableModels = visibleModels() ?? availableModels;
      // A new conversation can render the editor before the picker becomes interactive.
      const pageReady = loggedIn && !!dom.readyEditor() && modelPickerReady();
      if (!pageReady && !loginRequired && !runner.busy && performance.now() < readinessDeadline) {
        readinessTimer ??= delay(250).then(() => {
          readinessTimer = undefined;
          reportReady();
        });
      }
      const message = {
        type: 'tab:ready', url, loggedIn, pageReady, resumeConversations: true,
        ...(loginRequired ? { loginRequired } : {}),
        ...(quota ? { quota } : {}),
        ...(availableModels !== undefined ? { availableModels } : {}),
      } as const;
      const report = JSON.stringify(message);
      if (port && report !== lastReport) {
        send(message);
        lastReport = report;
      }
    }

    const runner = createChatRunner(send, reportReady);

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
        runner.disconnect(connection);
        if (performance.now() - connectedAt >= 1_000) retryDelay = 250;
        retry();
      });
      bindClock(connection);
      connection.onMessage.addListener((message: ToTab) => {
        if (port !== connection) return;
        if (message.type === 'check_quota') {
          send({ type: 'tab:quota', requestId: message.requestId, quota: dom.quotaStatus() }, connection);
        } else if (message.type === 'abort_chat') {
          runner.abort(message.requestId);
        } else if (message.type === 'run_chat') {
          runner.start(message, connection);
        }
      });
      reportReady();
    }

    let reportTimer: Promise<void> | undefined;
    const observer = new MutationObserver(() => {
      reportTimer ??= delay(50).then(() => {
        reportTimer = undefined;
        reportReady();
      });
    });
    observer.observe(document, {
      childList: true, subtree: true, characterData: true, attributes: true,
      attributeFilter: ['class', 'style', 'hidden', 'inert', 'aria-hidden', 'aria-expanded', 'aria-label', 'aria-disabled', 'aria-readonly', 'aria-busy', 'disabled', 'readonly', 'contenteditable', 'role', 'href', 'data-test-id'],
    });
    document.addEventListener('DOMContentLoaded', reportReady, { once: true });
    document.addEventListener('visibilitychange', reportReady);
    window.addEventListener('load', reportReady, { once: true });
    window.addEventListener('popstate', reportReady);
    window.addEventListener('focus', reportReady);
    connect();
  },
});

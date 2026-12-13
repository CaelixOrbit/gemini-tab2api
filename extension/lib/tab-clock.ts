import type { Browser } from 'wxt/browser';
import type { FromTab, ToTab } from './protocol';

// Offscreen Chromium can suspend document timers even while reporting "visible".
// The extension service worker keeps the short waits for this document instead.
let port: Browser.runtime.Port | undefined;
let sequence = 0;
const pending = new Map<number, (active: boolean) => void>();

export function bindClock(connection: Browser.runtime.Port) {
  port = connection;
  connection.onMessage.addListener((message: ToTab) => {
    if (connection === port && message.type === 'wake') pending.get(message.id)?.(message.active);
  });
  connection.onDisconnect.addListener(() => {
    if (connection === port) unbindClock();
  });
}

function unbindClock() {
  port = undefined;
  for (const finish of pending.values()) finish(false);
}

export function delay(ms: number, signal?: AbortSignal) {
  return wait(ms, signal);
}

export function confirmLease(requestId: string, signal: AbortSignal) {
  return wait(0, signal, requestId);
}

function wait(ms: number, signal?: AbortSignal, requestId?: string): Promise<boolean> {
  return new Promise((resolve) => {
    if (signal?.aborted) return resolve(false);
    if (!port) {
      if (requestId) return resolve(false);
      setTimeout(() => resolve(false), ms);
      return;
    }
    const id = ++sequence;
    const cancel = () => finish(false);
    function finish(active: boolean) {
      pending.delete(id);
      signal?.removeEventListener('abort', cancel);
      resolve(active);
    }
    pending.set(id, finish);
    signal?.addEventListener('abort', cancel, { once: true });
    try {
      port.postMessage({ type: 'tab:wait', id, ms, requestId } satisfies FromTab);
    } catch {
      unbindClock();
    }
  });
}

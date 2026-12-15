import type { Browser } from 'wxt/browser';
import {
  GEMINI_APP, GEMINI_CONVERSATION, GEMINI_PREFIX, isGeminiApp, quotaStreamError, TAB_PORT,
  type FromTab, type QuotaStatus, type StreamError, type ToTab,
} from './protocol';
import { transmit, transmitStatus, type ChatRequest, type Connection, type Limits, type Prepare } from './gateway';
import { TabPool, type PoolTab } from './tab-pool';

type Access = 'unknown' | 'ready' | 'login_required' | 'restricted';
type Chat = {
  requestId: string;
  connection: Connection;
  tab?: PoolTab;
  port?: Browser.runtime.Port;
  running?: boolean;
  captureFailures?: boolean;
  blockedRaw?: Set<number>;
  cancelling?: boolean;
  recycling?: boolean;
  timedOut?: boolean;
  restricted?: boolean;
  submitted?: boolean;
  target?: string;
  timer?: ReturnType<typeof setTimeout>;
};

const NAVIGATION_TIMEOUT = 15_000;
const STOP_GRACE = 4_000;
const RECYCLE_GRACE = 1_000;
const RUN_TIMEOUT = 330_000;
const DEFAULT_MAX_CONCURRENCY = 6;
const DEFAULT_MAX_WARM_TABS = 8;

function isRestriction(url?: string) {
  if (!url) return false;
  try {
    const page = new URL(url);
    return page.origin === 'https://myaccount.google.com' && !page.username && !page.password &&
      /^\/restrictions\/[^/]+(?:\/|$)/.test(page.pathname);
  } catch {
    return false;
  }
}

function accessError(requestId: string, access: Access): StreamError {
  const type = 'ext:stream_error';
  if (access === 'login_required') return {
    type, requestId, code: 'gemini_login_required', message: 'Sign in to Gemini first.', httpStatus: 401,
  };
  if (access === 'restricted') return {
    type, requestId, code: 'gemini_account_restricted', message: 'The Google account is restricted.', httpStatus: 403,
  };
  return { type, requestId, code: 'gemini_tab_unavailable', message: 'No Gemini tab is ready.', httpStatus: 503 };
}

function toTab(port: Browser.runtime.Port, message: ToTab): boolean {
  try {
    port.postMessage(message);
    return true;
  } catch {
    return false;
  }
}

export function createChatScheduler() {
  const pool = new TabPool();
  const chats = new Map<string, Chat>();
  let quota: QuotaStatus | undefined;
  let maxConcurrency = DEFAULT_MAX_CONCURRENCY;
  let maxWarmTabs = DEFAULT_MAX_WARM_TABS;
  let connection: Connection | undefined;
  let minWarmTabs = 1;
  let idleTabTimeoutMs = 300_000;
  let maintenanceTimer: ReturnType<typeof setTimeout> | undefined;
  let maintaining = false;
  let retryWarmAt = 0;
  const restricted = new Set<number>();

  function observeAccess(id: number, url?: string) {
    if (!url) return;
    if (isRestriction(url)) {
      if (restricted.has(id)) return;
      restricted.add(id);
      if (restricted.size !== 1) return;
      publishStatus();
      for (const chat of chats.values()) {
        if (chat.cancelling) continue;
        // Notify the gateway immediately, but keep the lease until cancellation settles.
        chat.restricted = true;
        transmit(chat.connection, accessError(chat.requestId, 'restricted'));
        abort(chat.requestId);
      }
    } else if (restricted.delete(id)) {
      publishStatus();
      maintain();
    }
  }

  // Reconstruct on service-worker start without persisting account state.
  const initialScan = browser.tabs.query({}).catch(() => []).then(tabs => {
    for (const tab of tabs) {
      if (tab.id !== undefined && isRestriction(tab.url)) observeAccess(tab.id, tab.url);
    }
  });

  browser.tabs.onUpdated.addListener((id, change, tab) => {
    if (isRestriction(tab.pendingUrl)) observeAccess(id, tab.pendingUrl);
    else observeAccess(id, change.url ?? (change.status === 'complete' ? tab.url : undefined));
  });
  browser.tabs.onCreated.addListener(tab => {
    if (tab.id !== undefined) observeAccess(tab.id, tab.url);
  });

  function maintain() {
    if (!connection || maintenanceTimer !== undefined) return;
    // Coalesce tab/port churn. Foreground requests always get first choice.
    maintenanceTimer = setTimeout(() => {
      maintenanceTimer = undefined;
      if (maintaining || !connection) return;
      maintaining = true;
      void balance(connection).catch(() => {
        retryWarmAt = Date.now() + 60_000;
      }).finally(() => { maintaining = false; });
    }, 500);
  }

  async function balance(current: Connection) {
    const allowed = () => current === connection && current.acknowledged && current.socket.readyState === WebSocket.OPEN &&
      !chats.size && !quota?.reached && poolAccess() === 'ready';
    await initialScan;
    if (!allowed()) return;
    await pool.trimIdle(minWarmTabs, idleTabTimeoutMs, allowed);
    if (!allowed() || Date.now() < retryWarmAt || pool.idle.length >= minWarmTabs || pool.size >= maxWarmTabs) return;

    // Count loading and restored Gemini pages even before their ports connect.
    const tabs = await browser.tabs.query({});
    const existing = tabs.filter(t => isGeminiApp(t.pendingUrl) || isGeminiApp(t.url)).length;
    const missing = Math.min(minWarmTabs - pool.idle.length, maxWarmTabs - Math.max(pool.size, existing));
    for (let i = 0; i < missing && allowed() && pool.size < maxWarmTabs && pool.idle.length < minWarmTabs; i++) {
      const lease = crypto.randomUUID();
      const tab = await pool.create(GEMINI_APP, lease, NAVIGATION_TIMEOUT, allowed);
      pool.release(tab, lease);
      publishStatus();
      if (!tab.ready?.safeToReuse) {
        retryWarmAt = Date.now() + 60_000;
        return;
      }
    }
  }

  function ready(current: Connection, limits?: Limits) {
    connection = current;
    if (Number.isInteger(limits?.maxConcurrency) && limits!.maxConcurrency! > 0) {
      maxConcurrency = Math.min(limits!.maxConcurrency!, 32);
    }
    if (Number.isInteger(limits?.maxWarmTabs) && limits!.maxWarmTabs! > 0) {
      maxWarmTabs = Math.min(limits!.maxWarmTabs!, 32);
    }
    minWarmTabs = Math.min(maxWarmTabs, Math.max(0, limits?.minWarmTabs ?? 1));
    idleTabTimeoutMs = limits?.idleTabTimeoutMs ?? 300_000;
    publishStatus(true);
    maintain();
  }

  function disconnect(current: Connection) {
    connection = undefined;
    for (const chat of [...chats.values()]) {
      if (chat.connection !== current) continue;
      abort(chat.requestId);
    }
  }

  function poolAccess(): Access {
    if (restricted.size) return 'restricted';
    let access: Access = 'unknown';
    for (const tab of pool.all) {
      const ready = tab.ready;
      if (!ready) continue;
      if (ready.loginRequired) return 'login_required';
      if (ready.loggedIn && isGeminiApp(tab.url)) access = 'ready';
    }
    return access;
  }

  function poolModels(): string[] {
    for (const tab of pool.all) {
      if (tab.ready?.loggedIn && tab.ready.availableModels) return tab.ready.availableModels;
    }
    return [];
  }

  function publishStatus(force = false): void {
    const current = connection;
    if (!current?.acknowledged) return;
    const status = {
      type: 'ext:status', access: poolAccess(), availableModels: poolModels(),
      ...(quota ? { quota } : {}),
      tabs: pool.all.map((tab) => ({
        id: tab.id,
        state: tab.lease ? 'leased' as const : tab.ready?.safeToReuse && tab.ready.pageReady ? 'idle' as const : 'opening' as const,
        ...(tab.url && GEMINI_CONVERSATION.test(tab.url) ? { conversationUrl: tab.url } : {}),
      })),
    };
    transmitStatus(current, status, force);
  }

  function rememberQuota(observed?: QuotaStatus, ready = false): void {
    if (!observed) return;
    if (observed.reached) {
      quota = observed;
    } else if (ready) {
      quota = undefined;
    }
  }

  function discard(chat: Chat): boolean {
    if (chats.get(chat.requestId) !== chat) return false;
    chats.delete(chat.requestId);
    if (chat.timer !== undefined) clearTimeout(chat.timer);
    if (chat.tab) pool.release(chat.tab, chat.requestId);
    publishStatus();
    maintain();
    return true;
  }

  function fail(chat: Chat, error: StreamError): void {
    if (!discard(chat) || chat.restricted) return;
    transmit(chat.connection, error);
  }

  function failClosedTab(chat: Chat): void {
    fail(chat, {
      type: 'ext:stream_error', requestId: chat.requestId, code: 'gemini_tab_unavailable',
      message: 'The Gemini tab closed.', httpStatus: 503,
    });
  }

  async function pageDisconnected(chat: Chat, tabId: number) {
    // A redirect can tear down the Gemini port before tabs.onUpdated runs.
    const tab = await browser.tabs.get(tabId).catch(() => undefined);
    if (chats.get(chat.requestId) !== chat) return;
    if (tab && (isRestriction(tab.pendingUrl) || isRestriction(tab.url))) {
      observeAccess(tabId, isRestriction(tab.pendingUrl) ? tab.pendingUrl : tab.url);
    }
    if (chat.cancelling) cancelled(chat, 'failed');
    else failClosedTab(chat);
  }

  async function prepare(current: Connection, request: Prepare): Promise<void> {
    const { requestId } = request;
    await initialScan;
    if (connection !== current || chats.has(requestId)) return;
    const access = poolAccess();
    if (access === 'restricted' || access === 'login_required') {
      transmit(current, accessError(requestId, access));
      return;
    }
    if (chats.size >= maxConcurrency) {
      transmit(current, {
        type: 'ext:stream_error', requestId, code: 'bridge_busy',
        message: 'The managed Gemini profile is busy.', httpStatus: 429,
      });
      return;
    }
    if (quota?.reached) {
      transmit(current, quotaStreamError(requestId, quota));
      return;
    }
    const target = request.conversationUrl ?? GEMINI_APP;
    if (!current.resumeConversations || !isGeminiApp(target)) {
      transmit(current, accessError(requestId, 'unknown'));
      return;
    }
    const chat: Chat = { requestId, connection: current };
    chats.set(requestId, chat);
    let tab: PoolTab | undefined;
    try {
      tab = pool.reserveIdle(target, requestId);
      if (tab) {
        if (tab.url !== target) {
          if (!await pool.confirmIdle(tab) || chats.get(requestId) !== chat) throw new Error('The tab changed.');
          await pool.navigate(tab, target, NAVIGATION_TIMEOUT);
        }
      } else {
        if (pool.size >= maxWarmTabs) throw new Error('The managed Gemini tab pool is full.');
        tab = await pool.create(target, requestId, NAVIGATION_TIMEOUT, () => chats.get(requestId) === chat);
      }
      if (chats.get(requestId) !== chat || chat.cancelling) return;
      if (quota?.reached) {
        fail(chat, quotaStreamError(requestId, quota));
        return;
      }
      if (!tab.ready?.loggedIn) {
        fail(chat, accessError(requestId, tab.ready?.loginRequired ? 'login_required' : 'unknown'));
        return;
      }
      if (tab.url !== target && target !== GEMINI_APP) {
        if (!await pool.confirmIdle(tab) || chats.get(requestId) !== chat) throw new Error('The tab changed.');
        await pool.navigate(tab, GEMINI_APP, NAVIGATION_TIMEOUT);
        if (chats.get(requestId) !== chat) return;
        if (!tab.ready?.loggedIn) {
          fail(chat, accessError(requestId, tab.ready?.loginRequired ? 'login_required' : 'unknown'));
          return;
        }
      }
      if (tab.ready?.quota?.reached) {
        rememberQuota(tab.ready.quota, true);
        fail(chat, quotaStreamError(requestId, tab.ready.quota));
        return;
      }
      if (!tab.port || !tab.ready?.safeToReuse) throw new Error('The Gemini tab is unavailable.');
      chat.tab = tab;
      chat.port = tab.port;
      transmit(current, { type: 'ext:chat_ready', requestId, conversationUrl: tab.url });
      void publishStatus();
    } catch {
      fail(chat, accessError(requestId, 'unknown'));
    } finally {
      if (tab && !chat.tab) {
        pool.release(tab, requestId);
        void publishStatus();
      }
    }
  }

  function dispatch(current: Connection, request: ChatRequest): void {
    const chat = chats.get(request.requestId);
    if (!chat || chat.connection !== current) {
      transmit(current, accessError(request.requestId, 'unknown'));
      return;
    }
    if (chat.running || chat.cancelling) return;
    const { tab, port } = chat;
    if (!tab || !port || tab.lease !== request.requestId || tab.port !== port || !tab.ready?.safeToReuse || tab.ready.url !== request.conversationUrl) {
      fail(chat, accessError(request.requestId, 'unknown'));
      return;
    }
    if (quota?.reached) {
      fail(chat, quotaStreamError(request.requestId, quota));
      return;
    }
    chat.running = true;
    chat.captureFailures = request.captureFailures === true;
    chat.target = request.conversationUrl;
    if (!toTab(port, { ...request, type: 'run_chat', env: current.env })) {
      fail(chat, accessError(request.requestId, 'unknown'));
      return;
    }
    chat.timer = setTimeout(() => {
      if (chats.get(chat.requestId) !== chat || chat.cancelling) return;
      chat.timedOut = true;
      abort(chat.requestId);
    }, RUN_TIMEOUT);
  }

  function cancelled(chat: Chat, recycle?: 'closed' | 'failed') {
    if (!discard(chat) || chat.restricted) return;
    const requestId = chat.requestId;
    if (chat.timedOut) {
      transmit(chat.connection, {
        type: 'ext:stream_error', requestId, code: 'gemini_reply_timeout',
        message: 'Gemini did not finish the reply in time.', httpStatus: 504,
      });
    } else {
      transmit(chat.connection, { type: 'ext:request_cancelled', requestId, recycle });
    }
  }

  async function recycle(chat: Chat) {
    const { requestId, tab, port } = chat;
    if (!chat.cancelling || chat.recycling || chats.get(requestId) !== chat) return;
    chat.recycling = true;
    clearTimeout(chat.timer);
    if (!tab || !port || tab.lease !== requestId || tab.port !== port) {
      cancelled(chat, 'failed');
      return;
    }

    // Keep a failed close quarantined. Only removal or a new document may
    // make the tab available again, not the ordinary release on cancellation.
    pool.quarantine(tab);
    chat.timer = setTimeout(() => cancelled(chat, 'failed'), RECYCLE_GRACE);
    try {
      const current = await browser.tabs.get(tab.id);
      if (chats.get(requestId) !== chat || tab.lease !== requestId || tab.port !== port ||
          current.pendingUrl || !current.url || current.url !== chat.target) {
        cancelled(chat, 'failed');
        return;
      }
      await browser.tabs.remove(tab.id);
      cancelled(chat, 'closed');
    } catch {
      cancelled(chat, 'failed');
    }
  }

  function abort(requestId: string): void {
    const chat = chats.get(requestId);
    if (!chat || chat.cancelling) return;
    chat.cancelling = true;
    clearTimeout(chat.timer);
    if (!chat.running || !chat.port) {
      cancelled(chat);
      return;
    }
    chat.timer = setTimeout(() => void recycle(chat), STOP_GRACE);
    if (!toTab(chat.port, { type: 'abort_chat', requestId })) void recycle(chat);
  }

  browser.runtime.onConnect.addListener((port) => {
    if (port.name !== TAB_PORT) return;
    const sender = port.sender;
    const tabId = sender?.tab?.id;
    const windowId = sender?.tab?.windowId;
    if (tabId === undefined || windowId === undefined || sender?.frameId !== 0 || !sender.url?.startsWith(GEMINI_PREFIX)) {
      port.disconnect();
      return;
    }
    const tab = pool.attach(port, tabId, windowId);
    port.onDisconnect.addListener(() => {
      void browser.runtime.lastError;
      const chat = tab.lease ? chats.get(tab.lease) : undefined;
      if (chat?.port === port && chat.cancelling && tab.port === port) pool.quarantine(tab);
      pool.disconnect(tab, port);
      if (chat?.port === port && !chat.recycling) void pageDisconnected(chat, tabId);
      void publishStatus();
    });
    port.onMessage.addListener((message: FromTab) => {
      if (message.type === 'tab:wait') {
        const { id, ms, requestId } = message;
        if (requestId) {
          const chat = chats.get(requestId);
          const active = !!chat?.running && !chat.cancelling && chat.port === port &&
            tab.port === port && tab.lease === requestId;
          toTab(port, { type: 'wake', id, active });
        } else {
          setTimeout(() => toTab(port, { type: 'wake', id, active: true }), ms);
        }
        return;
      }
      if (tab.port !== port) return;
      if (message.type === 'tab:ready' && message.url.startsWith(GEMINI_PREFIX)) {
        // A new chat acquires its permalink without changing documents.
        const chat = tab.lease ? chats.get(tab.lease) : undefined;
        if (chat?.port === port && chat.submitted && chat.target === GEMINI_APP && GEMINI_CONVERSATION.test(message.url)) {
          chat.target = message.url;
        }
        pool.update(tab, message);
        rememberQuota(message.quota, message.loggedIn);
        publishStatus();
        maintain();
      } else if (message.type === 'tab:recycle') {
        const chat = chats.get(message.requestId);
        if (chat?.port === port) void recycle(chat);
      } else if (message.type === 'tab:event') {
        const chat = chats.get(message.event.requestId);
        if (!chat || chat.port !== port) return;
        const { event } = message;
        if (event.type === 'ext:timing') {
          transmit(chat.connection, event);
          return;
        }
        if (chat.recycling && event.type !== 'ext:network_stats') return;
        if (event.type === 'ext:capture') {
          if (!chat.captureFailures || chat.cancelling) return;
          if (event.kind === 'raw') {
            // Keep deltas and terminal messages moving even if the gateway stalls.
            if (chat.blockedRaw?.has(event.streamId)) return;
            if (chat.connection.socket.bufferedAmount > 8 * 1024 * 1024) {
              (chat.blockedRaw ??= new Set()).add(event.streamId);
              transmit(chat.connection, { ...event, kind: 'truncated', data: '' });
              return;
            }
          }
          transmit(chat.connection, event);
          return;
        }
        if (event.type === 'ext:chat_progress' && event.stage === 'click') chat.submitted = true;
        if (event.type === 'ext:stream_delta' || event.type === 'ext:chat_progress' || event.type === 'ext:network_stats') {
          if (!chat.cancelling || event.type === 'ext:network_stats') transmit(chat.connection, event);
        } else if (chat.cancelling) {
          // Completion may have crossed the abort in transit.
          if (event.type === 'ext:stream_error' && chat.submitted) void recycle(chat);
          else cancelled(chat);
        } else {
          rememberQuota(event.quota);
          discard(chat);
          transmit(chat.connection, event);
        }
      }
    });
  });
  browser.tabs.onRemoved.addListener((tabId) => {
    restricted.delete(tabId);
    const tab = pool.closed(tabId);
    const chat = tab?.lease ? chats.get(tab.lease) : undefined;
    if (chat && chat.tab === tab) {
      if (chat.cancelling) cancelled(chat, 'closed');
      else failClosedTab(chat);
    }
    publishStatus();
    maintain();
  });
  browser.windows.onRemoved.addListener(maintain);

  return { ready, disconnect, publishStatus, prepare, dispatch, abort, maintain };
}

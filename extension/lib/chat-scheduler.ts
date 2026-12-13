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
  cancelling?: boolean;
  timer?: ReturnType<typeof setTimeout>;
};

const NAVIGATION_TIMEOUT = 15_000;
const ABORT_GRACE = 5_000;
const RUN_TIMEOUT = 330_000;
const DEFAULT_MAX_CONCURRENCY = 6;
const DEFAULT_MAX_WARM_TABS = 8;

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

  function ready(current: Connection, limits?: Limits) {
    connection = current;
    if (Number.isInteger(limits?.maxConcurrency) && limits!.maxConcurrency! > 0) {
      maxConcurrency = Math.min(limits!.maxConcurrency!, 32);
    }
    if (Number.isInteger(limits?.maxWarmTabs) && limits!.maxWarmTabs! > 0) {
      maxWarmTabs = Math.min(limits!.maxWarmTabs!, 32);
    }
    publishStatus(true);
  }

  function disconnect(current: Connection) {
    connection = undefined;
    for (const chat of [...chats.values()]) {
      if (chat.connection !== current) continue;
      if (chat.running && chat.port) toTab(chat.port, { type: 'abort_chat', requestId: chat.requestId });
      discard(chat);
    }
  }

  function poolAccess(): Access {
    let access: Access = 'unknown';
    for (const tab of pool.all) {
      const ready = tab.ready;
      if (!ready) continue;
      if (ready.loggedIn) return 'ready';
      if (ready.loginRequired) access = 'login_required';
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
        state: tab.lease ? 'leased' as const : tab.ready?.pageReady ? 'idle' as const : 'opening' as const,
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
    void publishStatus();
    return true;
  }

  function fail(chat: Chat, error: StreamError): void {
    if (!discard(chat)) return;
    transmit(chat.connection, error);
  }

  function failClosedTab(chat: Chat): void {
    fail(chat, {
      type: 'ext:stream_error', requestId: chat.requestId, code: 'gemini_tab_unavailable',
      message: 'The Gemini tab closed.', httpStatus: 503,
    });
  }

  async function prepare(current: Connection, request: Prepare): Promise<void> {
    const { requestId } = request;
    if (chats.has(requestId)) return;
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
        if (tab.url !== target) await pool.navigate(tab, target, NAVIGATION_TIMEOUT);
      } else {
        if (pool.size >= maxWarmTabs) await pool.evictIdle();
        if (chats.get(requestId) !== chat) return;
        if (pool.size >= maxWarmTabs) throw new Error('The managed Gemini tab pool is full.');
        tab = await pool.create(target, requestId, NAVIGATION_TIMEOUT);
      }
      if (chats.get(requestId) !== chat) return;
      if (quota?.reached) {
        fail(chat, quotaStreamError(requestId, quota));
        return;
      }
      if (!tab.ready?.loggedIn) {
        fail(chat, accessError(requestId, tab.ready?.loginRequired ? 'login_required' : 'unknown'));
        return;
      }
      if (tab.url !== target && target !== GEMINI_APP) {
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
      if (!tab.port) throw new Error('The Gemini tab is disconnected.');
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
    if (chat.running) return;
    const { tab, port } = chat;
    if (!tab || !port || tab.lease !== request.requestId || tab.port !== port || tab.ready?.url !== request.conversationUrl) {
      fail(chat, accessError(request.requestId, 'unknown'));
      return;
    }
    if (quota?.reached) {
      fail(chat, quotaStreamError(request.requestId, quota));
      return;
    }
    chat.running = true;
    if (!toTab(port, { ...request, type: 'run_chat', env: current.env })) {
      fail(chat, accessError(request.requestId, 'unknown'));
      return;
    }
    chat.timer = setTimeout(() => fail(chat, {
      type: 'ext:stream_error', requestId: chat.requestId,
      code: 'gemini_reply_timeout', message: 'Gemini did not finish the reply in time.', httpStatus: 504,
    }), RUN_TIMEOUT);
  }

  function abort(requestId: string): void {
    const chat = chats.get(requestId);
    if (!chat) return;
    chat.cancelling = true;
    if (chat.running && chat.port && toTab(chat.port, { type: 'abort_chat', requestId })) {
      setTimeout(() => {
        if (!discard(chat)) return;
        transmit(chat.connection, { type: 'ext:request_cancelled', requestId });
      }, ABORT_GRACE);
      return;
    }
    if (!discard(chat)) return;
    transmit(chat.connection, { type: 'ext:request_cancelled', requestId });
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
      pool.disconnect(tab, port);
      if (chat?.port === port) failClosedTab(chat);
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
        pool.update(tab, message);
        rememberQuota(message.quota, message.loggedIn);
        void publishStatus();
      } else if (message.type === 'tab:event') {
        const chat = chats.get(message.event.requestId);
        if (!chat || chat.port !== port) return;
        const { event } = message;
        if (event.type === 'ext:stream_delta' || event.type === 'ext:chat_progress' || event.type === 'ext:network_stats') {
          transmit(chat.connection, event);
        } else {
          rememberQuota(event.quota);
          discard(chat);
          transmit(chat.connection, event);
        }
      }
    });
  });
  browser.tabs.onRemoved.addListener((tabId) => {
    const tab = pool.remove(tabId);
    const chat = tab?.lease ? chats.get(tab.lease) : undefined;
    if (chat && chat.tab === tab) failClosedTab(chat);
    void publishStatus();
  });

  return { ready, disconnect, publishStatus, prepare, dispatch, abort };
}

import type { Browser, PublicPath } from 'wxt/browser';
import {
  GEMINI_APP, GEMINI_CONVERSATION, GEMINI_PREFIX, isGeminiApp, quotaStreamError, RESUME_CONVERSATIONS, TAB_PORT,
  type FromTab, type QuotaStatus, type RunChat, type StreamError, type TabReady, type ToTab,
} from '../lib/protocol';
import { TabPool, type PoolTab } from '../lib/tab-pool';

type Bootstrap = {
  protocol: 1;
  env: 'prod' | 'dev';
  instanceId: string;
  profileId: string;
  wsUrl: string;
  pairingKey: string;
};
type Limits = { maxConcurrency?: number; maxQueued?: number; maxWarmTabs?: number };
type GatewayMessage =
  | { type: 'gw:hello_ack'; capabilities?: string[]; limits?: Limits }
  | { type: 'gw:ping'; nonce: number }
  | { type: 'gw:get_status' }
  | { type: 'gw:abort_request'; requestId: string }
  | { type: 'gw:prepare_chat'; requestId: string; conversationUrl?: string }
  | ({ type: 'gw:chat_request' } & Omit<RunChat, 'type'>);
type Prepare = Extract<GatewayMessage, { type: 'gw:prepare_chat' }>;
type ChatRequest = Extract<GatewayMessage, { type: 'gw:chat_request' }>;
type Access = 'unknown' | 'ready' | 'login_required' | 'restricted';
type Connection = { socket: WebSocket; acknowledged: boolean; resumeConversations: boolean; lastStatus?: string };
type Chat = {
  requestId: string;
  connection: Connection;
  tab?: PoolTab;
  port?: Browser.runtime.Port;
  running?: boolean;
  timer?: ReturnType<typeof setTimeout>;
};

const CONNECT_ALARM = 'gemini-tab2api-connect';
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

function transmit(connection: Connection, message: object): void {
  if (connection.socket.readyState === WebSocket.OPEN) connection.socket.send(JSON.stringify(message));
}

export default defineBackground(() => {
  const pool = new TabPool();
  const chats = new Map<string, Chat>();
  let quota: QuotaStatus | undefined;
  let maxConcurrency = DEFAULT_MAX_CONCURRENCY;
  let maxWarmTabs = DEFAULT_MAX_WARM_TABS;
  let connection: Connection | undefined;
  let bootstrapEnv: Bootstrap['env'] | undefined;
  let connecting = false;
  let retryMs = 1_000;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;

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
        state: tab.lease ? 'leased' as const : tab.ready?.loggedIn ? 'idle' as const : 'opening' as const,
        ...(tab.url && GEMINI_CONVERSATION.test(tab.url) ? { conversationUrl: tab.url } : {}),
      })),
    };
    const frame = JSON.stringify(status);
    if ((force || frame !== current.lastStatus) && current.socket.readyState === WebSocket.OPEN) {
      current.lastStatus = frame;
      current.socket.send(frame);
    }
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
    if (!toTab(port, { ...request, type: 'run_chat', env: bootstrapEnv })) {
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

  function retry(): void {
    const wait = Math.max(1_000, Math.min(60_000, retryMs * (0.8 + Math.random() * 0.4)));
    retryMs = Math.min(retryMs * 2, 60_000);
    retryTimer = setTimeout(() => {
      retryTimer = undefined;
      void connect();
    }, wait);
  }

  async function connect(): Promise<void> {
    if (connection || connecting || retryTimer !== undefined) return;
    connecting = true;
    try {
      const response = await fetch(`${browser.runtime.getURL('bridge-bootstrap.json' as PublicPath)}?v=${Date.now()}`, { cache: 'no-store' });
      if (!response.ok) throw new Error('Bridge bootstrap is unavailable.');
      const { protocol, env, instanceId, profileId, wsUrl, pairingKey } = await response.json() as Bootstrap;
      const url = new URL(wsUrl);
      if (protocol !== 1 || url.protocol !== 'ws:' || url.hostname !== '127.0.0.1') {
        throw new Error('Unsupported bridge bootstrap.');
      }
      bootstrapEnv = env;
      const socket = new WebSocket(url);
      const current: Connection = { socket, acknowledged: false, resumeConversations: false };
      connection = current;
      const helloTimeout = setTimeout(() => socket.close(), 5_000);

      socket.addEventListener('open', () => {
        transmit(current, {
          type: 'ext:hello', protocol, env, instanceId, profileId, pairingKey, capabilities: ['singleTabText', RESUME_CONVERSATIONS],
        });
      });
      socket.addEventListener('message', (event: MessageEvent<unknown>) => {
        if (connection !== current || typeof event.data !== 'string') return;
        let message: GatewayMessage | null;
        try {
          message = JSON.parse(event.data);
        } catch {
          return;
        }
        if (message?.type === 'gw:hello_ack' && !current.acknowledged) {
          clearTimeout(helloTimeout);
          current.acknowledged = true;
          current.resumeConversations = message.capabilities?.includes(RESUME_CONVERSATIONS) === true;
          if (Number.isInteger(message.limits?.maxConcurrency) && message.limits!.maxConcurrency! > 0) {
            maxConcurrency = Math.min(message.limits!.maxConcurrency!, 32);
          }
          if (Number.isInteger(message.limits?.maxWarmTabs) && message.limits!.maxWarmTabs! > 0) {
            maxWarmTabs = Math.min(message.limits!.maxWarmTabs!, 32);
          }
          retryMs = 1_000;
          void publishStatus(true);
        } else if (message?.type === 'gw:ping') {
          transmit(current, { type: 'ext:pong', nonce: message.nonce });
        } else if (current.acknowledged) {
          if (message?.type === 'gw:get_status') void publishStatus(true);
          else if (message?.type === 'gw:prepare_chat') void prepare(current, message);
          else if (message?.type === 'gw:chat_request') dispatch(current, message);
          else if (message?.type === 'gw:abort_request') abort(message.requestId);
        }
      });
      socket.addEventListener('error', () => socket.close());
      socket.addEventListener('close', () => {
        clearTimeout(helloTimeout);
        if (connection !== current) return;
        connection = undefined;
        for (const chat of [...chats.values()]) {
          if (chat.connection !== current) continue;
          if (chat.running && chat.port) toTab(chat.port, { type: 'abort_chat', requestId: chat.requestId });
          discard(chat);
        }
        retry();
      });
    } catch {
      retry();
    } finally {
      connecting = false;
    }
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
      if (tab.port !== port) return;
      if (message.type === 'tab:ready' && message.url.startsWith(GEMINI_PREFIX)) {
        pool.update(tab, message);
        rememberQuota(message.quota, message.loggedIn);
        void publishStatus();
      } else if (message.type === 'tab:event') {
        const chat = chats.get(message.event.requestId);
        if (!chat || chat.port !== port) return;
        const { event } = message;
        if (event.type === 'ext:stream_delta') {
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
  browser.alarms.onAlarm.addListener((alarm) => {
    if (alarm.name === CONNECT_ALARM) void connect();
  });
  void browser.alarms.create(CONNECT_ALARM, { periodInMinutes: 1 });
  void connect();
});

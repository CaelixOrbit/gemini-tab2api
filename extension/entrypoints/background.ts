import type { Browser, PublicPath } from 'wxt/browser';
import {
  GEMINI_APP, GEMINI_CONVERSATION, GEMINI_PREFIX, isGeminiApp, quotaStreamError, RESUME_CONVERSATIONS, TAB_PORT,
  type FromTab, type QuotaStatus, type RunChat, type StreamError, type TabReady, type ToTab,
} from '../lib/protocol';

type Bootstrap = {
  protocol: 1;
  env: 'prod' | 'dev';
  instanceId: string;
  profileId: string;
  wsUrl: string;
  pairingKey: string;
};
type GatewayMessage =
  | { type: 'gw:hello_ack'; capabilities?: string[] }
  | { type: 'gw:ping'; nonce: number }
  | { type: 'gw:get_status' }
  | { type: 'gw:abort_request'; requestId: string }
  | { type: 'gw:prepare_chat'; requestId: string; conversationUrl?: string }
  | ({ type: 'gw:chat_request' } & Omit<RunChat, 'type'>);
type Port = Browser.runtime.Port;
type Access = 'unknown' | 'ready' | 'login_required' | 'restricted';
type TabDocument = { id: number; documentId: string; port: Port; ready?: TabReady };
type Selection = { access: Access; tab?: Browser.tabs.Tab; document?: TabDocument };
type Connection = { socket: WebSocket; acknowledged: boolean; resumeConversations: boolean; lastStatus?: string };
type Chat = { requestId: string; connection: Connection; document?: TabDocument; conversationUrl?: string; running?: boolean };

const CONNECT_ALARM = 'gemini-tab2api-connect';
const NAVIGATION_TIMEOUT = 8_000;

function blockedAccess(url: string): 'login_required' | 'restricted' | undefined {
  if (url.startsWith('https://accounts.google.com/')) return 'login_required';
  if (!url.startsWith('https://myaccount.google.com/')) return;
  const { pathname } = new URL(url);
  if (/^\/restrictions\/[^/]+(?:\/|$)/.test(pathname)) return 'restricted';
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

function toTab(port: Port, message: ToTab): boolean {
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
  const documents = new Map<number, TabDocument>();
  let active: Chat | undefined;
  let quota: QuotaStatus | undefined;
  let quotaTabId: number | undefined;
  let lastCompletionAt = 0;
  const quotaRequests = new Map<string, (quota?: QuotaStatus) => void>();
  let connection: Connection | undefined;
  let connecting = false;
  let retryMs = 1_000;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;

  function inspectTab(tab?: Browser.tabs.Tab): Selection {
    if (tab?.id === undefined) return { access: 'unknown' };
    const url = tab.pendingUrl ?? tab.url ?? '';
    const blocked = blockedAccess(url);
    if (blocked) return { access: blocked, tab };
    if (!isGeminiApp(url)) return { access: 'unknown' };

    const document = tab.pendingUrl || tab.status !== 'complete' ? undefined : documents.get(tab.id);
    const ready = document?.ready;
    if (!ready || ready.url !== url) return { access: 'unknown', tab };
    const access = ready.loggedIn ? 'ready' : ready.loginRequired ? 'login_required' : 'unknown';
    return { access, tab, document };
  }

  async function selectTab(): Promise<Selection> {
    const [tab] = await browser.tabs.query({ active: true, lastFocusedWindow: true });
    return inspectTab(tab);
  }

  async function publishStatus(force = false): Promise<void> {
    const current = connection;
    if (!current?.acknowledged) return;
    const { access, tab, document } = await selectTab();
    if (connection !== current) return;
    const url = tab?.url ?? document?.ready?.url;
    const status = {
      type: 'ext:status', access, availableModels: document?.ready?.availableModels ?? [],
      ...(quota ? { quota } : {}),
      tabs: tab ? [{
        id: tab.id, state: document && active?.document === document ? 'leased' : access === 'ready' ? 'idle' : 'opening',
        ...(url && GEMINI_CONVERSATION.test(url) ? { conversationUrl: url } : {}),
      }] : [],
    };
    const frame = JSON.stringify(status);
    if ((force || frame !== current.lastStatus) && current.socket.readyState === WebSocket.OPEN) {
      current.lastStatus = frame;
      current.socket.send(frame);
    }
  }

  function rememberQuota(tabId: number, observed?: QuotaStatus) {
    if (!observed?.reached) return;
    quota = observed;
    quotaTabId = tabId;
  }

  function queryQuota(tab: TabDocument, requestId: string): Promise<QuotaStatus | undefined> {
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        quotaRequests.delete(requestId);
        resolve(undefined);
      }, 500);
      quotaRequests.set(requestId, (observed) => {
        clearTimeout(timer);
        resolve(observed);
      });
      if (!toTab(tab.port, { type: 'check_quota', requestId })) {
        clearTimeout(timer);
        quotaRequests.delete(requestId);
        resolve(undefined);
      }
    });
  }

  async function updateTabReady(document: TabDocument, ready: TabReady) {
    document.ready = ready;
    const observed = ready.quota;
    if (observed && isGeminiApp(ready.url)) {
      if (observed.reached) {
        rememberQuota(document.id, observed);
      } else if (quotaTabId === undefined || quotaTabId === document.id) {
        const previous = quota;
        try {
          const page = inspectTab(await browser.tabs.get(document.id));
          if (quota === previous && page.access === 'ready' && page.document === document && document.ready === ready) {
            quota = observed;
            quotaTabId = undefined;
          }
        } catch {}
      }
    }
    void publishStatus();
  }

  function fail(chat: Chat, error: StreamError) {
    if (active !== chat) return;
    active = undefined;
    transmit(chat.connection, error);
    void publishStatus();
  }

  async function preparePage(chat: Chat, tabId: number, url: string): Promise<Selection> {
    const startedAt = performance.now();
    let navigate = false;
    let result: Selection = { access: 'unknown' };
    try {
      const tab = await browser.tabs.get(tabId);
      if (active !== chat || quota?.reached) return result;
      const initial = inspectTab(tab);
      if (initial.access === 'login_required' || initial.access === 'restricted') return result = initial;
      const currentUrl = tab.pendingUrl ?? tab.url ?? '';
      if (!currentUrl.startsWith(GEMINI_PREFIX)) return result;

      navigate = currentUrl !== url;
      const previous = documents.get(tabId)?.documentId;
      const deadline = performance.now() + NAVIGATION_TIMEOUT;
      if (navigate) {
        try {
          await browser.tabs.update(tabId, { url });
        } catch {
          return result;
        }
      }
      while (active === chat && !quota?.reached && performance.now() < deadline) {
        const page = inspectTab(await browser.tabs.get(tabId));
        if (active !== chat || quota?.reached) return result;
        if (page.access === 'login_required' || page.access === 'restricted') return result = page;
        const document = page.document;
        if (page.access === 'ready' && document?.ready && document.ready.url === url && document.ready.resumeConversations === true &&
            (!navigate || document.documentId !== previous)) {
          if (navigate || Date.now() - lastCompletionAt < 5_000) {
            await new Promise<void>((resolve) => setTimeout(resolve, 2_000));
            if (active !== chat) return result;
            const observed = await queryQuota(document, chat.requestId);
            if (observed?.reached) {
              rememberQuota(document.id, observed);
              return result;
            }
          }
          return result = page;
        }
        await new Promise<void>((resolve) => setTimeout(resolve, 150));
      }
      return result;
    } finally {
      console.info('[gt2a:bg] prepare', {
        requestId: chat.requestId.slice(0, 8), tabId, navigate, isConversation: GEMINI_CONVERSATION.test(url),
        access: result.access, elapsedMs: Math.round(performance.now() - startedAt),
      });
    }
  }

  async function prepare(current: Connection, request: Extract<GatewayMessage, { type: 'gw:prepare_chat' }>) {
    const { requestId } = request;
    if (active) {
      if (active.requestId !== requestId) transmit(current, {
        type: 'ext:stream_error', requestId, code: 'bridge_busy', message: 'The Gemini tab is busy.', httpStatus: 429,
      });
      return;
    }
    if (quota?.reached) {
      transmit(current, quotaStreamError(requestId, quota));
      return;
    }
    let url = request.conversationUrl ?? GEMINI_APP;
    if (!current.resumeConversations || !isGeminiApp(url)) {
      transmit(current, accessError(requestId, 'unknown'));
      return;
    }
    const chat: Chat = { requestId, connection: current };
    active = chat;
    try {
      const { access, tab, document } = await selectTab();
      if (active !== chat) return;
      if (quota?.reached) return fail(chat, quotaStreamError(requestId, quota));
      if (tab?.id === undefined || access === 'login_required' || access === 'restricted') {
        return fail(chat, accessError(requestId, access));
      }
      if (document) {
        const observed = await queryQuota(document, requestId);
        if (active !== chat) return;
        if (observed?.reached) {
          rememberQuota(document.id, observed);
          return fail(chat, quotaStreamError(requestId, observed));
        }
      }
      let page = await preparePage(chat, tab.id, url);
      if (active !== chat) return;
      if (quota?.reached) return fail(chat, quotaStreamError(requestId, quota));
      if (page.access === 'unknown' && url !== GEMINI_APP) {
        url = GEMINI_APP;
        page = await preparePage(chat, tab.id, url);
      }
      if (active !== chat) return;
      if (quota?.reached) return fail(chat, quotaStreamError(requestId, quota));
      if (page.access !== 'ready' || !page.document) return fail(chat, accessError(requestId, page.access));
      chat.document = page.document;
      chat.conversationUrl = url;
      transmit(current, { type: 'ext:chat_ready', requestId, conversationUrl: url });
      void publishStatus();
    } catch {
      fail(chat, accessError(requestId, 'unknown'));
    }
  }

  async function dispatch(current: Connection, request: Extract<GatewayMessage, { type: 'gw:chat_request' }>) {
    const { requestId, conversationUrl } = request;
    const chat = active;
    if (!chat || chat.connection !== current || chat.requestId !== requestId) {
      transmit(current, accessError(requestId, 'unknown'));
      return;
    }
    if (chat.running) return;
    if (quota?.reached) return fail(chat, quotaStreamError(requestId, quota));
    const document = chat.document;
    if (!document || conversationUrl !== chat.conversationUrl) return fail(chat, accessError(requestId, 'unknown'));
    try {
      const page = inspectTab(await browser.tabs.get(document.id));
      if (active !== chat || chat.running) return;
      if (quota?.reached) return fail(chat, quotaStreamError(requestId, quota));
      if (page.access !== 'ready' || page.document !== document || document.ready?.url !== conversationUrl) {
        return fail(chat, accessError(requestId, page.access));
      }
      chat.running = true;
      if (!toTab(document.port, { ...request, type: 'run_chat' })) fail(chat, accessError(requestId, 'unknown'));
    } catch {
      fail(chat, accessError(requestId, 'unknown'));
    }
  }

  function abort(requestId: string) {
    const chat = active;
    if (chat?.requestId !== requestId) return;
    if (chat.running && chat.document && toTab(chat.document.port, { type: 'abort_chat', requestId })) return;
    active = undefined;
    transmit(chat.connection, { type: 'ext:request_cancelled', requestId });
    void publishStatus();
  }

  function retry() {
    const wait = Math.max(1_000, Math.min(60_000, retryMs * (0.8 + Math.random() * 0.4)));
    retryMs = Math.min(retryMs * 2, 60_000);
    retryTimer = setTimeout(() => {
      retryTimer = undefined;
      void connect();
    }, wait);
  }

  async function connect() {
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
          retryMs = 1_000;
          void publishStatus(true);
        } else if (message?.type === 'gw:ping') {
          transmit(current, { type: 'ext:pong', nonce: message.nonce });
        } else if (current.acknowledged) {
          if (message?.type === 'gw:get_status') void publishStatus(true);
          else if (message?.type === 'gw:prepare_chat') void prepare(current, message);
          else if (message?.type === 'gw:chat_request') void dispatch(current, message);
          else if (message?.type === 'gw:abort_request') abort(message.requestId);
        }
      });
      socket.addEventListener('error', () => socket.close());
      socket.addEventListener('close', () => {
        clearTimeout(helloTimeout);
        if (connection !== current) return;
        connection = undefined;
        const chat = active;
        active = undefined;
        if (chat?.running && chat.document) toTab(chat.document.port, { type: 'abort_chat', requestId: chat.requestId });
        retry();
      });
    } catch {
      retry();
    } finally {
      connecting = false;
    }
  }

  function removeDocument(document: TabDocument) {
    if (documents.get(document.id) !== document) return;
    documents.delete(document.id);
    if (active?.document === document) fail(active, accessError(active.requestId, 'unknown'));
    else void publishStatus();
  }

  browser.runtime.onConnect.addListener((port) => {
    if (port.name !== TAB_PORT) return;
    const sender = port.sender;
    const id = sender?.tab?.id;
    if (id === undefined || sender?.frameId !== 0 || !sender.documentId || !sender.url?.startsWith(GEMINI_PREFIX)) {
      port.disconnect();
      return;
    }
    const document: TabDocument = { id, documentId: sender.documentId, port };
    const previous = documents.get(id);
    if (previous) {
      removeDocument(previous);
      previous.port.disconnect();
    }
    documents.set(id, document);
    port.onDisconnect.addListener(() => {
      void browser.runtime.lastError;
      removeDocument(document);
    });
    port.onMessage.addListener((message: FromTab) => {
      if (documents.get(id) !== document) return;
      if (message.type === 'tab:ready' && message.url.startsWith(GEMINI_PREFIX)) {
        void updateTabReady(document, message);
      } else if (message.type === 'tab:quota') {
        const resolve = quotaRequests.get(message.requestId);
        if (resolve) {
          quotaRequests.delete(message.requestId);
          resolve(message.quota);
        }
      } else if (message.type === 'tab:event' && active?.running && active.document === document && active.requestId === message.event.requestId) {
        const { event } = message;
        if (event.type === 'ext:stream_delta') {
          transmit(active.connection, event);
        } else {
          rememberQuota(id, event.quota);
          transmit(active.connection, quota?.reached ? { ...event, quota } : event);
          active = undefined;
          lastCompletionAt = Date.now();
          void publishStatus();
        }
      }
    });
  });
  browser.tabs.onUpdated.addListener((_id, change) => {
    if (change.url || change.status) void publishStatus();
  });
  browser.tabs.onRemoved.addListener((id) => {
    if (quotaTabId === id) quotaTabId = undefined;
    const document = documents.get(id);
    if (document) removeDocument(document);
    else void publishStatus();
  });
  browser.tabs.onActivated.addListener(() => void publishStatus());
  browser.windows.onFocusChanged.addListener(() => void publishStatus());
  browser.alarms.onAlarm.addListener((alarm) => {
    if (alarm.name === CONNECT_ALARM) void connect();
  });
  void browser.alarms.create(CONNECT_ALARM, { periodInMinutes: 1 });
  void connect();
});

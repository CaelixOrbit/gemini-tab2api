import type { Browser, PublicPath } from 'wxt/browser';
import { GEMINI_PREFIX, TAB_PORT, type FromTab, type StreamError, type TabReady, type ToTab } from '../lib/protocol';

type Bootstrap = {
  protocol: 1;
  env: 'prod' | 'dev';
  instanceId: string;
  profileId: string;
  wsUrl: string;
  pairingKey: string;
};
type GatewayMessage =
  | { type: 'gw:hello_ack' }
  | { type: 'gw:ping'; nonce: number }
  | { type: 'gw:get_status' }
  | { type: 'gw:abort_request'; requestId: string }
  | { type: 'gw:chat_request'; requestId: string; model: string; reasoningEffort: string; prompt: string; attachments?: unknown[] };
type Port = Browser.runtime.Port;
type Access = 'unknown' | 'ready' | 'login_required' | 'restricted';
type TabDocument = { id: number; port: Port; ready?: TabReady };
type Selection = { access: Access; tab?: Browser.tabs.Tab; document?: TabDocument };
type Connection = { socket: WebSocket; acknowledged: boolean; lastStatus?: string };
type Chat = { requestId: string; connection: Connection; document?: TabDocument };

const CONNECT_ALARM = 'gemini-tab2api-connect';
const CONVERSATION = /^https:\/\/gemini\.google\.com\/app\/[a-z\d_-]+$/i;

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
  let connection: Connection | undefined;
  let connecting = false;
  let retryMs = 1_000;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;

  async function selectTab(): Promise<Selection> {
    const [tabs, [focused]] = await Promise.all([
      browser.tabs.query({}),
      browser.tabs.query({ active: true, lastFocusedWindow: true }),
    ]);
    const ordered = tabs.sort((a, b) =>
      Number(b.id === focused?.id) - Number(a.id === focused?.id) || Number(b.active) - Number(a.active));
    let fallback: Selection = { access: 'unknown' };
    let blocked: Selection | undefined;
    for (const tab of ordered) {
      if (tab.id === undefined) continue;
      const url = tab.pendingUrl ?? tab.url ?? '';
      const access = blockedAccess(url);
      if (access) blocked ??= { access, tab };
      if (!url.startsWith(GEMINI_PREFIX)) continue;
      const document = tab.pendingUrl && tab.pendingUrl !== tab.url ? undefined : documents.get(tab.id);
      if (document?.ready?.loggedIn) return { access: 'ready', tab, document };
      if (document?.ready?.loginRequired) blocked ??= { access: 'login_required', tab, document };
      if (!fallback.tab) fallback = { access: 'unknown', tab, document };
    }
    return blocked ?? fallback;
  }

  async function publishStatus(force = false): Promise<void> {
    const current = connection;
    if (!current?.acknowledged) return;
    const { access, tab, document } = await selectTab();
    if (connection !== current) return;
    const url = tab?.url ?? document?.ready?.url;
    const status = {
      type: 'ext:status', access, availableModels: document?.ready?.availableModels ?? [],
      tabs: tab ? [{
        id: tab.id, state: document && active?.document === document ? 'leased' : access === 'ready' ? 'idle' : 'opening',
        ...(url && CONVERSATION.test(url) ? { conversationUrl: url } : {}),
      }] : [],
    };
    const frame = JSON.stringify(status);
    if ((force || frame !== current.lastStatus) && current.socket.readyState === WebSocket.OPEN) {
      current.lastStatus = frame;
      current.socket.send(frame);
    }
  }

  function fail(chat: Chat, error: StreamError) {
    if (active !== chat) return;
    active = undefined;
    transmit(chat.connection, error);
    void publishStatus();
  }

  async function dispatch(current: Connection, request: Extract<GatewayMessage, { type: 'gw:chat_request' }>) {
    const { requestId, model, reasoningEffort, prompt } = request;
    if (active) {
      if (active.requestId !== requestId) transmit(current, {
        type: 'ext:stream_error', requestId, code: 'bridge_busy', message: 'The Gemini tab is busy.', httpStatus: 429,
      });
      return;
    }
    if (request.attachments?.length) {
      transmit(current, {
        type: 'ext:stream_error', requestId, code: 'invalid_attachment', message: 'Only text requests are supported.', httpStatus: 400,
      });
      return;
    }
    const chat: Chat = { requestId, connection: current };
    active = chat;
    try {
      const { access, document } = await selectTab();
      if (active !== chat) return;
      if (access !== 'ready' || !document) return fail(chat, accessError(requestId, access));
      chat.document = document;
      if (!toTab(document.port, { type: 'run_chat', requestId, model, reasoningEffort, prompt })) {
        return fail(chat, accessError(requestId, 'unknown'));
      }
      void publishStatus();
    } catch {
      fail(chat, accessError(requestId, 'unknown'));
    }
  }

  function abort(requestId: string) {
    const chat = active;
    if (chat?.requestId !== requestId) return;
    if (chat.document && toTab(chat.document.port, { type: 'abort_chat', requestId })) return;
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
      const response = await fetch(browser.runtime.getURL('bridge-bootstrap.json' as PublicPath));
      if (!response.ok) throw new Error('Bridge bootstrap is unavailable.');
      const { protocol, env, instanceId, profileId, wsUrl, pairingKey } = await response.json() as Bootstrap;
      const url = new URL(wsUrl);
      if (protocol !== 1 || url.protocol !== 'ws:' || url.hostname !== '127.0.0.1') {
        throw new Error('Unsupported bridge bootstrap.');
      }
      const socket = new WebSocket(url);
      const current: Connection = { socket, acknowledged: false };
      connection = current;
      const helloTimeout = setTimeout(() => socket.close(), 5_000);

      socket.addEventListener('open', () => {
        transmit(current, {
          type: 'ext:hello', protocol, env, instanceId, profileId, pairingKey, capabilities: ['singleTabText'],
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
          retryMs = 1_000;
          void publishStatus(true);
        } else if (message?.type === 'gw:ping') {
          transmit(current, { type: 'ext:pong', nonce: message.nonce });
        } else if (current.acknowledged) {
          if (message?.type === 'gw:get_status') void publishStatus(true);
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
        if (chat?.document) toTab(chat.document.port, { type: 'abort_chat', requestId: chat.requestId });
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
    const document: TabDocument = { id, port };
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
        document.ready = message;
        void publishStatus();
      } else if (message.type === 'tab:event' && active?.document === document && active.requestId === message.event.requestId) {
        const { event } = message;
        transmit(active.connection, event);
        if (event.type !== 'ext:stream_delta') {
          active = undefined;
          void publishStatus();
        }
      }
    });
  });
  browser.tabs.onUpdated.addListener((_id, change) => {
    if (change.url || change.status) void publishStatus();
  });
  browser.tabs.onRemoved.addListener((id) => {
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

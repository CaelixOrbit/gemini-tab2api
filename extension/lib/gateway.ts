import type { PublicPath } from 'wxt/browser';
import { RESUME_CONVERSATIONS, type RunChat } from './protocol';

type Bootstrap = {
  protocol: 1;
  env: 'prod' | 'dev';
  instanceId: string;
  wsUrl: string;
  pairingKey: string;
};
export type Limits = { maxConcurrency?: number; maxQueued?: number; maxWarmTabs?: number; minWarmTabs?: number; idleTabTimeoutMs?: number };
type GatewayMessage =
  | { type: 'gw:hello_ack'; capabilities?: string[]; limits?: Limits }
  | { type: 'gw:ping'; nonce: number }
  | { type: 'gw:get_status' }
  | { type: 'gw:abort_request'; requestId: string }
  | { type: 'gw:prepare_chat'; requestId: string; conversationUrl?: string }
  | ({ type: 'gw:chat_request' } & Omit<RunChat, 'type'>);
export type Prepare = Extract<GatewayMessage, { type: 'gw:prepare_chat' }>;
export type ChatRequest = Extract<GatewayMessage, { type: 'gw:chat_request' }>;
export type Connection = {
  socket: WebSocket;
  env: Bootstrap['env'];
  acknowledged: boolean;
  resumeConversations: boolean;
  lastStatus?: string;
};

type GatewayHandlers = {
  ready(connection: Connection, limits?: Limits): void;
  disconnect(connection: Connection): void;
  publishStatus(force: boolean): void;
  prepare(connection: Connection, request: Prepare): Promise<void>;
  dispatch(connection: Connection, request: ChatRequest): void;
  abort(requestId: string): void;
  maintain(): void;
};

const CONNECT_ALARM = 'gemini-tab2api-connect';

export function transmit(connection: Connection, message: object): void {
  if (connection.socket.readyState === WebSocket.OPEN) connection.socket.send(JSON.stringify(message));
}

export function transmitStatus(current: Connection, status: object, force: boolean) {
  const frame = JSON.stringify(status);
  if ((force || frame !== current.lastStatus) && current.socket.readyState === WebSocket.OPEN) {
    current.lastStatus = frame;
    current.socket.send(frame);
  }
}

export function startGateway(handlers: GatewayHandlers) {
  let connection: Connection | undefined;
  let connecting = false;
  let retryMs = 1_000;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;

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
      const { protocol, env, instanceId, wsUrl, pairingKey } = await response.json() as Bootstrap;
      const url = new URL(wsUrl);
      if (protocol !== 1 || url.protocol !== 'ws:' || url.hostname !== '127.0.0.1') {
        throw new Error('Unsupported bridge bootstrap.');
      }
      const socket = new WebSocket(url);
      const current: Connection = { socket, env, acknowledged: false, resumeConversations: false };
      connection = current;
      const helloTimeout = setTimeout(() => socket.close(), 5_000);

      socket.addEventListener('open', () => {
        transmit(current, {
          type: 'ext:hello', protocol, env, instanceId, pairingKey, capabilities: ['singleTabText', RESUME_CONVERSATIONS],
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
          handlers.ready(current, message.limits);
        } else if (message?.type === 'gw:ping') {
          transmit(current, { type: 'ext:pong', nonce: message.nonce });
        } else if (current.acknowledged) {
          if (message?.type === 'gw:get_status') handlers.publishStatus(true);
          else if (message?.type === 'gw:prepare_chat') void handlers.prepare(current, message);
          else if (message?.type === 'gw:chat_request') handlers.dispatch(current, message);
          else if (message?.type === 'gw:abort_request') handlers.abort(message.requestId);
        }
      });
      socket.addEventListener('error', () => socket.close());
      socket.addEventListener('close', () => {
        clearTimeout(helloTimeout);
        if (connection !== current) return;
        connection = undefined;
        handlers.disconnect(current);
        retry();
      });
    } catch {
      retry();
    } finally {
      connecting = false;
    }
  }

  browser.alarms.onAlarm.addListener((alarm) => {
    if (alarm.name !== CONNECT_ALARM) return;
    if (connection?.acknowledged) handlers.maintain();
    else void connect();
  });
  void browser.alarms.create(CONNECT_ALARM, { periodInMinutes: 1 });
  void connect();
}

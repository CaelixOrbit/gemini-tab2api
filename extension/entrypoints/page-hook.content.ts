import { processSessionUrl, ProcessSessionDecoder } from '../lib/process-session';
import { isSuccess, NET_SOURCE, type EndReason, type NetMessage, type Transport } from '../lib/protocol';

function errorReason(error: unknown): EndReason {
  return error instanceof DOMException && error.name === 'AbortError' ? 'abort' : 'error';
}

async function watchResponse(response: Response, capture: Capture) {
  const { status } = response;
  try {
    if (response.url && !processSessionUrl(response.url)) {
      capture.end('error', status);
      return;
    }
    if (isSuccess(status)) {
      const reader = response.clone().body?.getReader();
      if (reader) {
        const decoder = new TextDecoder();
        try {
          for (;;) {
            const { value, done } = await reader.read();
            const chunk = decoder.decode(value, { stream: !done });
            if (chunk) capture.push(chunk);
            if (done) break;
          }
        } finally {
          reader.releaseLock();
        }
      }
    }
    capture.end('load', status);
  } catch (error) {
    capture.end(errorReason(error), status);
  }
}

type Capture = {
  push(chunk: string): void;
  end(reason: EndReason, httpStatus?: number): void;
};

export default defineContentScript({
  matches: ['https://gemini.google.com/*'],
  runAt: 'document_start',
  allFrames: false,
  world: 'MAIN',
  noScriptStartedPostMessage: true,
  main() {
    let sequence = 0;
    const post = (message: NetMessage) => window.postMessage(message, location.origin);
    function track(transport: Transport): Capture {
      const base = { source: NET_SOURCE, endpoint: 'process_session', id: ++sequence, transport } as const;
      const decoder = new ProcessSessionDecoder();
      post({ ...base, phase: 'request', startedAt: performance.now() });
      return {
        push(chunk) {
          for (const text of decoder.push(chunk)) post({ ...base, phase: 'snapshot', text });
        },
        end(reason, httpStatus) {
          post({ ...base, phase: 'end', reason, ...(httpStatus === undefined ? {} : { httpStatus }) });
        },
      };
    }

    const fetch = window.fetch;
    window.fetch = function (...args: Parameters<typeof fetch>): Promise<Response> {
      const result = Reflect.apply(fetch, this, args);
      const [input, init] = args;
      const request = input instanceof Request ? input : undefined;
      const method = init?.method ?? request?.method ?? 'GET';
      if (typeof method === 'string' && method.toUpperCase() === 'GET' &&
          processSessionUrl(request ? request.url : input as string | URL)) {
        const capture = track('fetch');
        void result.then(
          (response) => watchResponse(response, capture),
          (error: unknown) => capture.end(errorReason(error)),
        );
      }
      return result;
    };

    const xhr = XMLHttpRequest.prototype;
    const open = xhr.open;
    const send = xhr.send;
    const matches = new WeakMap<XMLHttpRequest, { url: URL; cancel?: () => void }>();
    xhr.open = function (method, url, ...rest: [boolean?, (string | null)?, (string | null)?]) {
      Reflect.apply(open, this, [method, url, ...rest]);
      matches.get(this)?.cancel?.();
      const match = method.toUpperCase() === 'GET' && processSessionUrl(url);
      if (match) matches.set(this, { url: match });
      else matches.delete(this);
    };
    xhr.send = function (...args: Parameters<typeof send>) {
      const match = matches.get(this);
      if (!match || match.cancel) return Reflect.apply(send, this, args);
      const capture = track('xhr');
      let offset = 0;
      const read = () => {
        if (!isSuccess(this.status) || (this.responseType !== '' && this.responseType !== 'text')) return;
        if (this.responseURL && !processSessionUrl(this.responseURL)) return;
        const text = this.responseText;
        capture.push(text.slice(offset));
        offset = text.length;
      };
      const finish = (reason: EndReason) => {
        this.removeEventListener('progress', read);
        for (const event of ends) this.removeEventListener(event, end);
        match.cancel = undefined;
        capture.end(reason, this.status || undefined);
      };
      const ends = ['load', 'error', 'abort', 'timeout'] as const;
      const end = (event: Event) => {
        if (event.type === 'load') read();
        finish(event.type as EndReason);
      };
      match.cancel = () => finish('abort');
      this.addEventListener('progress', read);
      for (const event of ends) this.addEventListener(event, end);
      try {
        return Reflect.apply(send, this, args);
      } catch (error) {
        finish(errorReason(error));
        throw error;
      }
    };
  },
});

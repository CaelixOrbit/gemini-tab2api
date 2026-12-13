import { processSessionUrl, ProcessSessionDecoder } from '../lib/process-session';
import { isSuccess, NET_SOURCE, type EndReason, type NetMessage, type SkipReason, type StreamTotals, type Transport } from '../lib/protocol';

const utf8 = new TextEncoder();
type SkippedRpc = { method: string };

function skippedRpc(method: string, input: string | URL): SkippedRpc | undefined {
  try {
    const url = new URL(input, location.href);
    if ((url.protocol === 'https:' || url.protocol === 'http:') && /processSession|StreamGenerate|BardFrontendService/i.test(url.href)) {
      return { method: String(method).toUpperCase() };
    }
  } catch {}
}

function errorReason(error: unknown): EndReason {
  return error instanceof DOMException && error.name === 'AbortError' ? 'abort' : 'error';
}

async function watchResponse(response: Response, capture: Capture) {
  const { status } = response;
  try {
    if (response.url && !processSessionUrl(response.url)) {
      capture.end('error', status, 'urlMismatch');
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
            capture.push(chunk, value?.byteLength ?? 0);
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
  push(chunk: string, byteLength?: number): void;
  end(reason: EndReason, httpStatus?: number, skipReason?: SkipReason): void;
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
      let chunks = 0;
      let bytes = 0;
      let snapshots = 0;
      let lastReport = -Infinity;
      let splitSurrogate = false;
      function totals(): StreamTotals {
        const stats = decoder.stats;
        return {
          chunks, bytes, tokens: stats.tokens, too_long: stats.tooLong, bad_base64: stats.badBase64,
          no_leaf: stats.noLeaf, bad_utf8: stats.badUtf8, empty_text: stats.emptyText,
          filtered_control: stats.filteredControl, matched: stats.matched,
        };
      }
      post({ ...base, phase: 'request', startedAt: performance.now() });
      return {
        push(chunk, byteLength) {
          if (byteLength || (byteLength === undefined && chunk)) {
            chunks++;
            if (byteLength !== undefined) bytes += byteLength;
            else {
              bytes += utf8.encode(chunk).byteLength;
              // A surrogate pair split across XHR events encodes to 4 bytes, not 2 × 3.
              if (splitSurrogate && /^[\uDC00-\uDFFF]/.test(chunk)) bytes -= 2;
              splitSurrogate = /[\uD800-\uDBFF]$/.test(chunk);
            }
          }
          if (chunk) {
            for (const text of decoder.push(chunk)) {
              post({ ...base, phase: 'snapshot', text });
              snapshots++;
            }
          }
          const now = performance.now();
          if (now - lastReport >= 250) {
            post({ ...base, phase: 'stats', totals: totals() });
            lastReport = now;
          }
        },
        end(reason, httpStatus, skipReason) {
          post({ ...base, phase: 'end', reason, totals: totals(), skip: skipReason, ...(httpStatus === undefined ? {} : { httpStatus }) });
          console.info('[gt2a:hook] stream_end', {
            id: base.id, transport, reason, httpStatus, chunks, bytes, snapshots, decodeStats: decoder.stats,
            ...(skipReason ? { skipReason } : {}),
          });
        },
      };
    }

    const fetch = window.fetch;
    window.fetch = function (...args: Parameters<typeof fetch>): Promise<Response> {
      const result = Reflect.apply(fetch, this, args);
      const [input, init] = args;
      const request = input instanceof Request ? input : undefined;
      const method = init?.method ?? request?.method ?? 'GET';
      const url = request ? request.url : input as string | URL;
      if (typeof method === 'string' && method.toUpperCase() === 'GET' && processSessionUrl(url)) {
        const capture = track('fetch');
        void result.then(
          (response) => watchResponse(response, capture),
          (error: unknown) => capture.end(errorReason(error)),
        );
      } else {
        const skipped = skippedRpc(method, url);
        if (skipped) console.info('[gt2a:hook] skipped', { transport: 'fetch', ...skipped });
      }
      return result;
    };

    const xhr = XMLHttpRequest.prototype;
    const open = xhr.open;
    const send = xhr.send;
    const requests = new WeakMap<XMLHttpRequest, { skipped?: SkippedRpc; cancel?: () => void }>();
    xhr.open = function (method, url, ...rest: [boolean?, (string | null)?, (string | null)?]) {
      Reflect.apply(open, this, [method, url, ...rest]);
      requests.get(this)?.cancel?.();
      if (method.toUpperCase() === 'GET' && processSessionUrl(url)) requests.set(this, {});
      else {
        const skipped = skippedRpc(method, url);
        if (skipped) requests.set(this, { skipped });
        else requests.delete(this);
      }
    };
    xhr.send = function (...args: Parameters<typeof send>) {
      const request = requests.get(this);
      if (!request || request.skipped || request.cancel) {
        const result = Reflect.apply(send, this, args);
        if (request?.skipped) console.info('[gt2a:hook] skipped', { transport: 'xhr', ...request.skipped });
        return result;
      }
      const capture = track('xhr');
      let offset = 0;
      let skipReason: SkipReason | undefined;
      const read = () => {
        if (!isSuccess(this.status)) return;
        if (this.responseType !== '' && this.responseType !== 'text') {
          skipReason = 'nonTextResponseType';
          return;
        }
        if (this.responseURL && !processSessionUrl(this.responseURL)) {
          skipReason = 'urlMismatch';
          return;
        }
        const text = this.responseText;
        capture.push(text.slice(offset));
        offset = text.length;
      };
      const finish = (reason: EndReason) => {
        this.removeEventListener('progress', read);
        for (const event of ends) this.removeEventListener(event, end);
        request.cancel = undefined;
        capture.end(reason, this.status || undefined, skipReason);
      };
      const ends = ['load', 'error', 'abort', 'timeout'] as const;
      const end = (event: Event) => {
        if (event.type === 'load') read();
        finish(event.type as EndReason);
      };
      request.cancel = () => finish('abort');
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

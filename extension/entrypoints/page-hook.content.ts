import { installMarkers, stamp } from '../lib/timing';
import { ProcessChannels, uplinkStage } from '../lib/process-channel';
import { processSessionUrl, ProcessSessionDecoder } from '../lib/process-session';
import { MAX_STREAMS, RAW_BYTES, splitCapture } from '../lib/failure-capture';
import { CAPTURE_CONTROL, isSuccess, NET_SOURCE, type EndReason, type MainStamp, type NetMessage, type SkipReason, type StreamTotals, type Transport, type UplinkStage } from '../lib/protocol';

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
    const success = isSuccess(status);
    if (success || capture.recording()) {
      const reader = response.clone().body?.getReader();
      if (reader) {
        const decoder = new TextDecoder();
        try {
          for (;;) {
            const { value, done } = await reader.read();
            const chunk = decoder.decode(value, { stream: !done });
            if (success) capture.push(chunk, value?.byteLength ?? 0);
            else capture.raw(chunk);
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
  recording(): boolean;
  raw(chunk: string): void;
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
    try { installMarkers(); } catch { /* Network capture works without markers. */ }
    const channels = new ProcessChannels();
    let sequence = 0;
    let uplinkSequence = 0;
    let recording: { id: string; remaining: number; streams: number } | undefined;
    // Scope response copying to a single run. A late stream from the previous
    // chat cannot attach itself to the next chat's budget.
    window.addEventListener(CAPTURE_CONTROL, event => {
      const id = (event as CustomEvent<string>).detail;
      if (typeof id !== 'string') return;
      if (!id.startsWith('-')) recording = { id, remaining: RAW_BYTES, streams: 0 };
      else if (recording?.id === id.slice(1)) recording = undefined;
    });
    const post = (message: NetMessage) => window.postMessage(message, location.origin);
    function uplink(transport: Transport, channelId: number | undefined, sent: MainStamp | undefined, stage: UplinkStage) {
      if (!sent) return;
      try {
        post({ source: NET_SOURCE, endpoint: 'process_session', phase: 'uplink', id: ++uplinkSequence, transport, channelId, sent, stage });
      } catch {
        // A missed observation must not change the native send result.
      }
    }
    function track(transport: Transport, channelId?: number, opened?: MainStamp): Capture {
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
      const session = recording;
      let clipped = false;
      let carry = '';
      const enabled = !!session && ++session.streams <= MAX_STREAMS;
      function raw(chunk: string, final = false) {
        if (!session || !enabled || session !== recording || clipped) return;
        let value = carry + chunk;
        carry = '';
        if (!final && /[\uD800-\uDBFF]$/.test(value)) {
          carry = value.slice(-1);
          value = value.slice(0, -1);
        }
        try {
          const result = splitCapture(value, session.remaining, data => post({ ...base, phase: 'raw', data }));
          session.remaining = result.remaining;
          if (result.truncated) {
            clipped = true;
            post({ ...base, phase: 'truncated' });
          }
        } catch {
          // Losing diagnostic data must not interrupt normal network decoding.
          clipped = true;
        }
      }

      const now = performance.now();
      const startedAt = performance.timeOrigin + now;
      post({ ...base, phase: 'request', startedAt, channelId, captureId: session?.id, opened, sent: stamp(now) });
      return {
        recording: () => enabled && session === recording && !clipped,
        raw,
        push(chunk, byteLength) {
          let firstChunk: MainStamp | undefined;
          if (byteLength || (byteLength === undefined && chunk)) {
            if (!chunks) firstChunk = stamp();
            chunks++;
            if (byteLength !== undefined) bytes += byteLength;
            else {
              bytes += utf8.encode(chunk).byteLength;
              // A surrogate pair split across XHR events encodes to 4 bytes, not 2 × 3.
              if (splitSurrogate && /^[\uDC00-\uDFFF]/.test(chunk)) bytes -= 2;
              splitSurrogate = /[\uD800-\uDBFF]$/.test(chunk);
            }
          }
          if (chunk && enabled) raw(chunk);
          const wasGenerating = decoder.generationStarted;
          const wasAcknowledged = decoder.acknowledged;
          const wasDone = decoder.done;
          const texts = chunk ? decoder.push(chunk) : [];
          const generationStarted = !wasGenerating && decoder.generationStarted;
          const acknowledged = !wasAcknowledged && decoder.acknowledged;
          const ack = acknowledged ? stamp() : undefined;
          const firstText = !snapshots && texts.length ? stamp() : undefined;
          const generationDone = decoder.done;
          const done = !wasDone && generationDone ? stamp() : undefined;
          const now = performance.now();
          // The run can complete before stream end. Publish this batch's totals
          // before its snapshots, even inside the normal stats throttle window.
          if (generationStarted || acknowledged || generationDone !== wasDone || firstChunk || texts.length || now - lastReport >= 250) {
            post({ ...base, phase: 'stats', totals: totals(), firstChunk, firstText, generationStarted, generationDone, ack, done });
            lastReport = now;
          }
          for (const text of texts) {
            post({ ...base, phase: 'snapshot', text });
            snapshots++;
          }
        },
        end(reason, httpStatus, skipReason) {
          if (carry) raw('', true);
          post({ ...base, phase: 'end', ended: stamp(), complete: decoder.complete, reason, totals: totals(), skip: skipReason, ...(httpStatus === undefined ? {} : { httpStatus }) });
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
      const endpoint = processSessionUrl(url);
      const verb = typeof method === 'string' ? method.toUpperCase() : undefined;
      if (endpoint && verb === 'POST') {
        const sent = stamp();
        try {
          const signal = init?.signal === undefined ? request?.signal : init.signal;
          if (!signal?.aborted) uplink('fetch', channels.identify(endpoint), sent, uplinkStage(init?.body));
        } catch { /* Observation must not affect the returned promise. */ }
      } else if (endpoint && verb === 'GET') {
        const capture = track('fetch', channels.identify(endpoint));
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
    const abort = xhr.abort;
    type Observation = { read(): void; finish(reason: EndReason): void };
    type RequestState = { opened?: MainStamp; channelId?: number; uplink?: boolean; skipped?: SkippedRpc; observation?: Observation };
    const requests = new WeakMap<XMLHttpRequest, RequestState>();
    xhr.open = function (method, url, ...rest: [boolean?, (string | null)?, (string | null)?]) {
      const previous = requests.get(this);
      previous?.observation?.read();
      // open() resets the previous response and may synchronously dispatch
      // OPENED, whose handler can call send() on the new request immediately.
      const endpoint = processSessionUrl(url);
      const verb = typeof method === 'string' ? method.toUpperCase() : undefined;
      if (endpoint && (verb === 'GET' || verb === 'POST')) {
        const channelId = channels.identify(endpoint);
        requests.set(this, verb === 'GET' ? { channelId, opened: stamp() } : { channelId, uplink: true });
      } else {
        const skipped = skippedRpc(method, url);
        if (skipped) requests.set(this, { skipped });
        else requests.delete(this);
      }
      try {
        Reflect.apply(open, this, [method, url, ...rest]);
      } catch (error) {
        if (previous) requests.set(this, previous);
        else requests.delete(this);
        throw error;
      }
      previous?.observation?.finish('abort');
    };
    xhr.abort = function (...args: Parameters<typeof abort>) {
      // An earlier page listener may call abort before our readystatechange
      // handler. Drain now, then let native events finish the old observation.
      // Never look up the request after abort: a handler may have reopened it.
      requests.get(this)?.observation?.read();
      return Reflect.apply(abort, this, args);
    };
    xhr.send = function (...args: Parameters<typeof send>) {
      const request = requests.get(this);
      if (!request || request.skipped || request.observation || this.readyState !== XMLHttpRequest.OPENED) {
        const result = Reflect.apply(send, this, args);
        if (request?.skipped) console.info('[gt2a:hook] skipped', { transport: 'xhr', ...request.skipped });
        return result;
      }
      if (request.uplink) {
        const stage = uplinkStage(args[0]);
        const sent = stamp();
        const result = Reflect.apply(send, this, args);
        uplink('xhr', request.channelId, sent, stage);
        return result;
      }
      const capture = track('xhr', request.channelId, request.opened);
      let offset = 0;
      let status: number | undefined;
      let skipReason: SkipReason | undefined;
      const read = () => {
        if (requests.get(this) !== request || request.observation?.read !== read) return;
        try {
          // abort() clears status and responseText before dispatching abort.
          if (this.status) status = this.status;
          if (this.readyState < XMLHttpRequest.LOADING || (!isSuccess(this.status) && !capture.recording())) return;
          if (this.responseType !== '' && this.responseType !== 'text') {
            skipReason = 'nonTextResponseType';
            return;
          }
          if (this.responseURL && !processSessionUrl(this.responseURL)) {
            skipReason = 'urlMismatch';
            return;
          }
          const text = this.responseText;
          if (text.length <= offset) return;
          const chunk = text.slice(offset);
          offset = text.length;
          if (isSuccess(this.status)) capture.push(chunk);
          else capture.raw(chunk);
        } catch {
          // An unreadable response must not interfere with native XHR or reuse.
        }
      };
      const ends = ['load', 'error', 'abort', 'timeout'] as const;
      const finish = (reason: EndReason) => {
        if (request.observation?.read !== read) return;
        request.observation = undefined;
        this.removeEventListener('readystatechange', read, true);
        this.removeEventListener('progress', read, true);
        for (const event of ends) this.removeEventListener(event, end, true);
        capture.end(reason, status, skipReason);
      };
      const end = (event: Event) => {
        if (requests.get(this) !== request) return;
        if (this.readyState !== XMLHttpRequest.DONE && this.readyState !== XMLHttpRequest.UNSENT) return;
        read();
        finish(event.type as EndReason);
      };
      request.observation = { read, finish };
      // Capture at the target before page handlers can consume and abort the stream.
      this.addEventListener('readystatechange', read, true);
      this.addEventListener('progress', read, true);
      for (const event of ends) this.addEventListener(event, end, true);
      try {
        return Reflect.apply(send, this, args);
      } catch (error) {
        finish(errorReason(error));
        throw error;
      }
    };
  },
});

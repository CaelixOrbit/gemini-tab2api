import type { ClockSample, MainStamp, NetMessage, Timing, Transport } from './protocol';

const MARK = '__GT2A_TIMING_MARK__';
const STAMP = '__GT2A_TIMING_STAMP__';
// The gateway keeps 128 events and needs one more valid event to flag truncation.
const MAX_FORWARDED_EVENTS = 128 + 1;
type Mark = 'input_start' | 'input_end' | 'button_ready' | 'before_click' | 'after_click';

export function sample(now?: number): ClockSample | undefined {
  try {
    return clock({ origin: performance.timeOrigin, now: now ?? performance.now(), wall: Date.now() });
  } catch {
    return;
  }
}

let sequence = 0;

// MAIN assigns one order to both network activity and synchronous page markers.
export function stamp(now?: number): MainStamp | undefined {
  const main = sample(now);
  if (main) return { seq: ++sequence, main };
}

export function installMarkers() {
  let target: EventTarget | null = null;
  let click: MainStamp | undefined;
  function capture(event: MouseEvent) {
    if (event.target === target && !event.isTrusted && !click) click = stamp();
  }
  window.addEventListener(MARK, event => {
    try {
      const marker = stamp();
      const kind = (event as CustomEvent).detail;
      if (kind === 'before_click' && event.target instanceof HTMLButtonElement) {
        click = undefined;
        target = event.target;
        window.addEventListener('click', capture, true);
      } else if (kind === 'after_click') {
        window.removeEventListener('click', capture, true);
        target = null;
      }
      // Only primitive values cross the world boundary. No DOM data is serialized.
      const detail = JSON.stringify({ marker, click: kind === 'after_click' ? click : undefined });
      window.dispatchEvent(new CustomEvent(STAMP, { detail }));
    } catch {
      // Observation is optional even if the page patches the event APIs.
    }
  }, true);
}

function clock(value?: ClockSample) {
  if (value && Number.isFinite(value.origin) && value.origin > 0 && Number.isFinite(value.now) && value.now >= 0 &&
      Number.isFinite(value.wall) && value.wall > 0) {
    return { origin: value.origin, now: value.now, wall: value.wall };
  }
}

function readStamp(tick?: MainStamp): MainStamp | undefined {
  if (!tick || !Number.isSafeInteger(tick.seq) || tick.seq <= 0) return;
  const main = clock(tick.main);
  if (main) return { seq: tick.seq, main };
}

// ISOLATED forwards only numeric fields and known event kinds, not arbitrary page data.
export class RequestTiming {
  private beforeClick?: { submittedAt: number; marker: MainStamp; lastSeq: number };
  private readonly seen = new Set<number>();
  private readonly streams = new Map<number, Transport>();
  private readonly emit: (timing: Timing) => void;

  constructor(emit: (timing: Timing) => void) {
    this.emit = emit;
  }

  private record(kind: Timing['kind'], tick?: MainStamp, extra?: Omit<Timing, keyof MainStamp | 'kind'>) {
    if (this.seen.size >= MAX_FORWARDED_EVENTS) return;
    const valid = readStamp(tick);
    if (!valid || this.seen.has(valid.seq)) return;
    this.seen.add(valid.seq);
    this.emit({ kind, ...valid, ...extra });
  }

  mark(kind: Mark, button?: HTMLButtonElement, submittedAt?: number) {
    if (kind === 'before_click') this.beforeClick = undefined;
    const receive = (event: Event) => {
      try {
        const { marker, click } = JSON.parse((event as CustomEvent).detail);
        // Keep the synchronous marker even if diagnostic forwarding is capped or fails.
        if (kind === 'before_click' && submittedAt !== undefined && isolated) {
          const tick = readStamp(marker);
          if (tick) this.beforeClick = { submittedAt, marker: tick, lastSeq: tick.seq };
        }
        if (kind === 'after_click') this.record('click', click);
        this.record(kind, marker, { isolated });
      } catch {
        // Ignore a missing or malformed MAIN response.
      }
    };
    const isolated = sample(submittedAt);
    try {
      window.addEventListener(STAMP, receive, { once: true });
      try {
        (button ?? window).dispatchEvent(new CustomEvent(MARK, { detail: kind, bubbles: true, composed: true }));
      } finally {
        window.removeEventListener(STAMP, receive);
      }
    } catch {
      // Failure to trace a click must not change the submission path.
    }
  }

  afterClickMarker(tick: MainStamp, submittedAt: number): boolean | undefined {
    const before = this.beforeClick;
    const sent = readStamp(tick);
    if (!before || before.submittedAt !== submittedAt || !sent || sent.main.origin !== before.marker.main.origin) return;
    return sent.seq > before.marker.seq && sent.main.now >= before.marker.main.now;
  }

  confirmEarlyRequest(data: Extract<NetMessage, { phase: 'request' }>, submittedAt: number): boolean {
    const before = this.beforeClick;
    if (!before || before.submittedAt !== submittedAt) return false;
    const sent = readStamp(data.sent);
    if (!sent || sent.seq <= before.lastSeq || sent.main.origin !== before.marker.main.origin ||
        sent.main.now < before.marker.main.now || data.startedAt !== sent.main.origin + sent.main.now) return false;
    before.lastSeq = sent.seq;
    return true;
  }

  observe(data: NetMessage, received?: ClockSample, matchedId?: number) {
    if (this.seen.size >= MAX_FORWARDED_EVENTS) return;
    const { id: streamId, transport } = data;
    if (data.phase === 'uplink') {
      const kind = data.stage === 'prompt' ? 'post_prompt' : data.stage === 'init' ? 'post_init' :
        data.stage === 'close' ? 'post_close' : 'post_unknown';
      this.record(kind, data.sent, matchedId === undefined ? undefined : { streamId: matchedId, matched: true });
    } else if (data.phase === 'request') {
      if (this.streams.size >= MAX_FORWARDED_EVENTS || this.streams.has(streamId)) return;
      this.streams.set(streamId, transport);
      if (transport === 'xhr') this.record('xhr_open', data.opened, { streamId, transport });
      this.record(transport === 'xhr' ? 'xhr_send' : 'fetch', data.sent, {
        streamId, transport, received, ...(matchedId === streamId ? { matched: true } : {}),
      });
    } else if (this.streams.get(streamId) === transport) {
      if (data.phase === 'stats') {
        this.record('first_chunk', data.firstChunk, { streamId, transport });
        this.record('first_text', data.firstText, { streamId, transport });
        this.record('ack', data.ack, { streamId, transport });
        this.record('done', data.done, { streamId, transport });
      } else if (data.phase === 'end') {
        this.record('end', data.ended, { streamId, transport });
        this.streams.delete(streamId);
      }
    }
  }
}

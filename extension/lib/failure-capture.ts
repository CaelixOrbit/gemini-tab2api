import { CAPTURE_CONTROL, type CaptureFrame, type NetMessage, type Transport } from './protocol';

export const MAX_STREAMS = 16;
export const RAW_BYTES = 32 * 1024 * 1024;
const TEXT_BYTES = 8 * 1024 * 1024;
const FRAME_UNITS = 64 * 1024;
const encoder = new TextEncoder();
let scratch: Uint8Array | undefined;

// Cut frames at UTF-16 boundaries, but charge the budget in UTF-8 bytes.
export function splitCapture(value: string, budget: number, emit?: (chunk: string) => void) {
  let offset = 0;
  scratch ??= new Uint8Array(3 * FRAME_UNITS);
  while (offset < value.length && budget > 0) {
    let end = Math.min(value.length, offset + FRAME_UNITS);
    if (end < value.length && /[\uD800-\uDBFF]/.test(value.charAt(end - 1))) end--;
    const chunk = value.slice(offset, end);
    const { read, written } = encoder.encodeInto(chunk, scratch.subarray(0, budget));
    if (read) emit?.(chunk.slice(0, read));
    budget -= written;
    offset += read;
    if (read !== chunk.length) break;
  }
  return { remaining: budget, offset, truncated: offset < value.length };
}

type Stream = { transport: Transport; last: string; bytes: number; clipped: boolean; truncated?: boolean; ended?: boolean };

// Observe every stream started by this run, before candidate/selection filtering.
// Raw chunks go straight to the gateway, only the latest decoded text is retained.
export class FailureCapture {
  private readonly id = crypto.randomUUID();
  private readonly streams = new Map<number, Stream>();
  private overflow = false;
  private textLeft = TEXT_BYTES;
  private rawLeft = RAW_BYTES;

  constructor(private requestId: string, private send: (frame: CaptureFrame) => void) {
    window.dispatchEvent(new CustomEvent(CAPTURE_CONTROL, { detail: this.id }));
  }

  private frame(streamId: number, transport: Transport, kind: CaptureFrame['kind'], data = '') {
    this.send({ type: 'ext:capture', requestId: this.requestId, streamId, transport, kind, data });
  }

  observe(data: NetMessage) {
    const { id, transport } = data;
    const stream = this.streams.get(id);
    if (data.phase === 'request') {
      if (stream || data.captureId !== this.id) return;
      if (this.streams.size >= MAX_STREAMS) {
        if (!this.overflow) this.frame(id, transport, 'truncated');
        this.overflow = true;
        return;
      }
      this.streams.set(id, { transport, last: '', bytes: 0, clipped: false });
      return;
    }
    if (!stream || stream.ended || stream.transport !== transport) return;
    if (data.phase === 'end') {
      this.flush(id, stream);
      return;
    }
    if (data.phase === 'raw' && typeof data.data === 'string') {
      const result = splitCapture(data.data, this.rawLeft, chunk => this.frame(id, transport, 'raw', chunk));
      this.rawLeft = result.remaining;
      if (!result.truncated) return;
    } else if (data.phase === 'snapshot' && typeof data.text === 'string') {
      this.textLeft += stream.bytes;
      const result = splitCapture(data.text, this.textLeft);
      stream.bytes = this.textLeft - result.remaining;
      this.textLeft = result.remaining;
      stream.clipped = result.truncated;
      stream.last = data.text.slice(0, result.offset);
      return;
    } else if (data.phase !== 'truncated') return;

    if (!stream.truncated) this.frame(id, transport, 'truncated');
    stream.truncated = true;
  }

  private flush(id: number, stream: Stream) {
    if (stream.ended) return;
    stream.ended = true;
    splitCapture(stream.last, stream.bytes, chunk => this.frame(id, stream.transport, 'text', chunk));
    stream.last = '';
    if (stream.clipped && !stream.truncated) this.frame(id, stream.transport, 'truncated');
  }

  finish() {
    for (const [id, stream] of this.streams) this.flush(id, stream);
    this.close();
  }

  close() {
    this.streams.clear();
    try {
      window.dispatchEvent(new CustomEvent(CAPTURE_CONTROL, { detail: '-' + this.id }));
    } catch {
      // The original document may already have gone away.
    }
  }
}

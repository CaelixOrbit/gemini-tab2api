import type { Run } from './reply-capture';
import { EARLY_REQUEST_GRACE_MS, type NetMessage, type NetworkStats, type StreamTotals, type Transport } from './protocol';

const utf8 = new TextEncoder();
const emptyTotals: StreamTotals = {
  chunks: 0, bytes: 0, tokens: 0, too_long: 0, bad_base64: 0, no_leaf: 0,
  bad_utf8: 0, empty_text: 0, filtered_control: 0, matched: 0,
};
const counters = Object.keys(emptyTotals) as (keyof StreamTotals)[];
type Stream = { transport: Transport; startedAt: number; totals: StreamTotals; ended?: boolean };

// Independent of the candidate set: even an early, discarded or empty stream
// needs to be visible without changing which response the request consumes.
export class NetworkDiagnostic {
  private readonly streams = new Map<number, Stream>();
  private readonly totals = { ...emptyTotals };
  private readonly ends: NetworkStats['ends'] = [];
  private selectedId?: number;
  private firstTextMs?: number;
  private deltas = 0;
  private outputBytes = 0;
  private earlySnapshots = 0;
  private dirty = true;
  private sawStop = false;
  private lastReport = -Infinity;

  observe(data: NetMessage, submitted: boolean) {
    if (data.phase === 'uplink' || data.phase === 'raw' || data.phase === 'truncated') return;
    if (data.phase === 'request') {
      if (!this.streams.has(data.id) && Number.isFinite(data.startedAt)) {
        this.streams.set(data.id, { transport: data.transport, startedAt: data.startedAt, totals: { ...emptyTotals } });
        this.dirty = true;
      }
      return;
    }
    if (data.phase === 'snapshot') {
      if (!submitted) this.earlySnapshots++;
      this.dirty = true;
      return;
    }
    const stream = this.streams.get(data.id);
    if (!stream || stream.transport !== data.transport || stream.ended || !data.totals) return;
    // Reports are cumulative per stream. Merge only increments, including on end.
    for (const key of counters) {
      const next = data.totals[key];
      if (Number.isSafeInteger(next) && next > stream.totals[key]) {
        this.totals[key] += next - stream.totals[key];
        stream.totals[key] = next;
      }
    }
    this.dirty = true;
    if (data.phase !== 'end') return;
    stream.ended = true;
    if (this.ends.length >= 5 || !['load', 'error', 'abort', 'timeout'].includes(data.reason)) return;
    const status = data.httpStatus;
    this.ends.push({
      id: data.id, transport: stream.transport, reason: data.reason,
      ...(status !== undefined && Number.isInteger(status) && status >= 100 && status <= 599 ? { status } : {}),
      ...(data.skip === 'urlMismatch' || data.skip === 'nonTextResponseType' ? { skip: data.skip } : {}),
      bytes: stream.totals.bytes, matched: stream.totals.matched,
    });
  }

  get selectedStreamId() { return this.selectedId; }

  firstText(id: number, submittedAt: number) {
    this.selectedId = id;
    this.firstTextMs = Math.max(0, Math.round(performance.now() - submittedAt));
  }

  delta(text: string) {
    this.deltas++;
    this.outputBytes += utf8.encode(text).byteLength;
    this.dirty = true;
  }

  snapshot(run: Run, final: boolean): NetworkStats | undefined {
    const now = performance.now();
    const { stats, submittedEpoch, reply } = run;
    if (!final && (now - this.lastReport < 250 || (!this.dirty && this.sawStop === stats.sawStop))) return;
    this.lastReport = now;
    this.dirty = false;
    this.sawStop = stats.sawStop;
    let fetchRequests = 0;
    let early = 0;
    const offsets: number[] = [];
    for (const stream of this.streams.values()) {
      if (stream.transport === 'fetch') fetchRequests++;
      if (submittedEpoch === undefined || stream.startedAt < submittedEpoch - EARLY_REQUEST_GRACE_MS) early++;
      if (submittedEpoch !== undefined && offsets.length < 5) offsets.push(Math.round(stream.startedAt - submittedEpoch));
    }
    return {
      ...this.totals, requests: this.streams.size, fetch_requests: fetchRequests, xhr_requests: this.streams.size - fetchRequests,
      early, accepted: stats.accepted, snapshots: stats.snapshots, dropped_snapshots: stats.droppedSnapshots + this.earlySnapshots,
      rejected_texts: stats.rejectedTexts, texts: stats.texts, deltas: this.deltas, output_bytes: this.outputBytes,
      saw_stop: stats.sawStop, selected_id: this.selectedId, first_text_ms: this.firstTextMs, offsets_ms: offsets,
      rewrites: reply.rewrites, emitted_rewrite: reply.emittedRewrite,
      last_rewrite_start: reply.lastRewriteStart, last_rewrite_length: reply.lastRewriteLength,
      ends: this.ends.slice(),
    };
  }
}

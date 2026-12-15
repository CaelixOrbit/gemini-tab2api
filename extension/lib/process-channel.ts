import type { UplinkStage } from './protocol';

const MAX_CHANNELS = 128;

// One table per MAIN document. Keep both opaque identifiers local and export
// only a fresh integer. Evicting a pair never allows its number to be reused.
export class ProcessChannels {
  private readonly ids = new Map<string, number>();
  private sequence = 0;

  identify(url: URL): number | undefined {
    const sid = url.searchParams.getAll('SID');
    const session = url.searchParams.getAll('gsessionid');
    if (sid.length !== 1 || session.length !== 1 || !sid[0] || !session[0]) return;
    const key = JSON.stringify([sid[0], session[0]]);
    const known = this.ids.get(key);
    if (known !== undefined) return known;
    if (this.ids.size >= MAX_CHANNELS) this.ids.delete(this.ids.keys().next().value!);
    const id = ++this.sequence;
    this.ids.set(key, id);
    return id;
  }
}

export function uplinkStage(body: unknown): UplinkStage {
  try {
    // Avoid parsing or decoding any reqN_* values. An opaque Request body
    // cannot be inspected synchronously and must never be cloned or read.
    let form: URLSearchParams | FormData;
    if (typeof body === 'string') {
      form = new URLSearchParams();
      for (const [, key, value] of body.matchAll(/(?:^|&)(ofs|count)=([^&]*)/g)) form.append(key!, value!);
    } else if (body instanceof URLSearchParams || body instanceof FormData) form = body;
    else return 'unknown';

    const offsets = form.getAll('ofs');
    const counts = form.getAll('count');
    const count = counts[0] ?? '1';
    if (offsets.length !== 1 || counts.length > 1 || typeof count !== 'string' || !/^[1-9]\d*$/.test(count)) return 'unknown';
    if (offsets[0] === '0') return count === '1' ? 'init' : 'prompt';
    if (offsets[0] === '1') return 'prompt';
    if (offsets[0] === '2') return 'close';
  } catch {
    // A metadata read failure must not affect the native send.
  }
  return 'unknown';
}

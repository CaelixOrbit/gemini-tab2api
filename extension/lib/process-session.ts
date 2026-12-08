const ENDPOINT = 'https://geminiweb-pa.clients6.google.com/v1/processSession';
const MAX_TOKEN = 4 * 1024 * 1024;
const TEXT_PATH = [2, 7, 1, 4, 4, 5, 2, 1];
const utf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });

type Cursor = { offset: number };
type DecodeStats = {
  tokens: number;
  tooLong: number;
  badBase64: number;
  noLeaf: number;
  badUtf8: number;
  emptyText: number;
  filteredControl: number;
  matched: number;
};

export function processSessionUrl(input: string | URL): URL | undefined {
  try {
    const url = new URL(input, location.href);
    if (url.origin + url.pathname === ENDPOINT) return url;
  } catch {
    return undefined;
  }
}

function replyTextRejection(text: string): 'emptyText' | 'filteredControl' | undefined {
  if (!/\S/u.test(text)) return 'emptyText';
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(text)) return 'filteredControl';
}

export function isReplyText(text: string): boolean {
  return replyTextRejection(text) === undefined;
}

function uint32(bytes: Uint8Array, cursor: Cursor): number | undefined {
  let value = 0;
  for (let shift = 0; shift <= 28; shift += 7) {
    const byte = bytes[cursor.offset++];
    if (byte === undefined || (shift === 28 && byte > 15)) return;
    value += (byte & 127) * 2 ** shift;
    if (byte < 128) return value;
  }
}

function skipVarint(bytes: Uint8Array, cursor: Cursor): boolean {
  for (let i = 0; i < 10; i++) {
    const byte = bytes[cursor.offset++];
    if (byte === undefined || (i === 9 && byte > 1)) return false;
    if (byte < 128) return true;
  }
  return false;
}

function fields(bytes: Uint8Array, field: number): Uint8Array[] {
  const cursor = { offset: 0 };
  const matches: Uint8Array[] = [];
  while (cursor.offset < bytes.length) {
    const tag = uint32(bytes, cursor);
    if (tag === undefined || tag < 8) return [];
    const wire = tag & 7;
    if (wire === 0) {
      if (!skipVarint(bytes, cursor)) return [];
      continue;
    }
    const length = wire === 2 ? uint32(bytes, cursor) : wire === 1 ? 8 : wire === 5 ? 4 : undefined;
    if (length === undefined || length > bytes.length - cursor.offset) return [];
    if (wire === 2 && (tag >>> 3) === field) matches.push(bytes.subarray(cursor.offset, cursor.offset + length));
    cursor.offset += length;
  }
  return matches;
}

function snapshots(token: string, stats: DecodeStats): string[] {
  let bytes: Uint8Array;
  try {
    if (token.includes('\\')) token = JSON.parse(`"${token}"`);
    if (!/^[A-Za-z0-9+/_-]+={0,2}$/.test(token)) {
      stats.badBase64++;
      return [];
    }
    const binary = atob(token.replaceAll('-', '+').replaceAll('_', '/'));
    bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
  } catch {
    stats.badBase64++;
    return [];
  }
  const leaves = TEXT_PATH.reduce((level, field) => level.flatMap((parent) => fields(parent, field)), [bytes]);
  if (leaves.length === 0) stats.noLeaf++;
  return leaves.flatMap((leaf) => {
    try {
      const text = utf8.decode(leaf);
      const rejection = replyTextRejection(text);
      if (rejection) {
        stats[rejection]++;
        return [];
      }
      stats.matched++;
      return [text];
    } catch {
      stats.badUtf8++;
      return [];
    }
  });
}

export class ProcessSessionDecoder {
  #quoted = false;
  #escaped = false;
  #size = 0;
  #pieces: string[] = [];
  #stats: DecodeStats = {
    tokens: 0, tooLong: 0, badBase64: 0, noLeaf: 0, badUtf8: 0, emptyText: 0, filteredControl: 0, matched: 0,
  };

  get stats(): Readonly<DecodeStats> {
    return { ...this.#stats };
  }

  push(chunk: string): string[] {
    const texts: string[] = [];
    let start = 0;
    for (let i = 0; i < chunk.length; i++) {
      const char = chunk[i];
      if (!this.#quoted) {
        if (char === '"') {
          this.#quoted = true;
          start = i + 1;
        }
      } else if (this.#escaped) {
        this.#escaped = false;
      } else if (char === '\\') {
        this.#escaped = true;
      } else if (char === '"') {
        this.#append(chunk, start, i);
        this.#stats.tokens++;
        if (this.#size <= MAX_TOKEN) {
          for (const text of snapshots(this.#pieces.join(''), this.#stats)) texts.push(text);
        }
        this.#quoted = false;
        this.#size = 0;
        this.#pieces = [];
      }
    }
    if (this.#quoted) this.#append(chunk, start, chunk.length);
    return texts;
  }

  #append(chunk: string, start: number, end: number) {
    if (start === end || this.#size > MAX_TOKEN) return;
    this.#size += end - start;
    if (this.#size > MAX_TOKEN) {
      this.#stats.tooLong++;
      this.#pieces = [];
    } else this.#pieces.push(chunk.slice(start, end));
  }
}

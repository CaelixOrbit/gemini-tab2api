const TAIL = 64;
const MIN_DELTA = 16;
// An isolated '[' is only a guess. Once '](' is seen, the target has no cap.
const LABEL_LOOKAHEAD = 512;
const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' });

export class ReplyInconsistentError extends Error {
  constructor() {
    super('Gemini revised text that was already streamed.');
    this.name = 'ReplyInconsistentError';
  }
}

function escaped(text: string, index: number): boolean {
  let start = index;
  while (start > 0 && text[start - 1] === '\\') start--;
  return (index - start) % 2 !== 0;
}

// Resume scanning a growing target across append-only snapshots. No reply
// fragments are retained here. A rewrite invalidates the cursor.
class LinkGuard {
  private pending?: { start: number; cursor: number; depth: number; wrapped: boolean; end?: number };

  reset() {
    this.pending = undefined;
  }

  private end(text: string, start: number, markdown: boolean, inLabel: boolean): number | undefined {
    const scan = this.pending?.start === start ? this.pending :
      { start, cursor: start, depth: 0, wrapped: false, end: undefined };
    while (scan.end === undefined && scan.cursor < text.length) {
      const i = scan.cursor;
      const char = text.charAt(i);
      if (char === '\\') {
        if (i + 1 === text.length) break;
        scan.cursor += 2;
        continue;
      }
      if (!markdown && (/[\s<>]/u.test(char) || (inLabel && char === ']'))) {
        scan.end = i;
      } else if (char === '(') {
        // Gemini sometimes wraps a second Markdown link inside the destination.
        // Even its outer ')' is provisional until a rewrite or the final flush.
        if (markdown && text[start] === '[' && text[i - 1] === ']' && !escaped(text, i - 1)) scan.wrapped = true;
        scan.depth++;
      } else if (char === ')') {
        if (scan.depth) scan.depth--;
        else scan.end = markdown ? i + 1 : i;
      }
      scan.cursor++;
    }
    this.pending = scan;
    return scan.wrapped ? undefined : scan.end;
  }

  boundary(text: string, from: number, cutoff: number, stable: number): number {
    const markers = /\[|\]|\bhttps?:\/\//gi;
    markers.lastIndex = from;
    const labels: number[] = [];
    for (let match; (match = markers.exec(text));) {
      const index = match.index;
      if (index >= cutoff && !labels.length) break;
      if (escaped(text, index)) continue;
      if (match[0] === '[') {
        labels.push(index);
        continue;
      }
      const markdown = match[0] === ']';
      let start = index;
      if (markdown) {
        if (!labels.length) continue;
        if (index + 1 === text.length) break;
        start = labels.pop()!;
        if (text[index + 1] !== '(') continue;
      }
      const end = this.end(text, markdown ? index + 2 : markers.lastIndex, markdown, labels.length > 0);
      // For bare URLs the delimiter itself must also have been seen twice.
      if (end === undefined || end > cutoff || end + (markdown ? 0 : 1) > stable) {
        cutoff = Math.min(cutoff, start);
        break;
      }
      markers.lastIndex = end;
    }
    while (labels.length) {
      const label = labels.pop()!;
      if (text.length - label > LABEL_LOOKAHEAD) break;
      cutoff = Math.min(cutoff, label);
    }
    return cutoff;
  }
}

export class ReplyBuffer {
  #text: string | undefined;
  #offset = 0;
  #links = new LinkGuard();
  #rewrites = 0;
  #lastRewriteStart?: number;
  #lastRewriteLength?: number;
  #emittedRewrite = false;

  private readonly stream: boolean;

  constructor(stream = true) {
    this.stream = stream;
  }

  get text(): string | undefined { return this.#text; }
  get rewrites(): number { return this.#rewrites; }
  get lastRewriteStart(): number | undefined { return this.#lastRewriteStart; }
  get lastRewriteLength(): number | undefined { return this.#lastRewriteLength; }
  get emittedRewrite(): boolean { return this.#emittedRewrite; }

  push(text: string): string {
    if (this.#emittedRewrite) throw new ReplyInconsistentError();
    const previous = this.#text;
    this.#text = text;
    let stable = previous?.length ?? 0;
    if (previous !== undefined && !text.startsWith(previous)) {
      this.#links.reset();
      const limit = Math.min(previous.length, text.length);
      stable = 0;
      while (stable < limit && previous[stable] === text[stable]) stable++;
      let suffix = 0;
      while (suffix < limit - stable && previous[previous.length - 1 - suffix] === text[text.length - 1 - suffix]) suffix++;
      this.#rewrites++;
      this.#lastRewriteStart = stable;
      this.#lastRewriteLength = previous.length - stable - suffix;
      if (stable < this.#offset) {
        this.#emittedRewrite = true;
        throw new ReplyInconsistentError();
      }
    }
    if (!this.stream) return '';
    const limit = Math.min(text.length - TAIL, previous === undefined ? text.length : stable);
    if (limit - this.#offset < MIN_DELTA) return '';
    const segments = graphemes.segment(text);
    const cutoff = segments.containing(limit)?.index ?? limit;
    const boundary = this.#links.boundary(text, this.#offset, cutoff, stable);
    const end = segments.containing(boundary)?.index ?? boundary;
    if (end - this.#offset < MIN_DELTA) return '';
    const start = this.#offset;
    this.#offset = end;
    return text.slice(start, end);
  }

  flush(): string {
    if (this.#emittedRewrite) throw new ReplyInconsistentError();
    const text = this.#text ?? '';
    const start = this.#offset;
    this.#offset = text.length;
    return text.slice(start);
  }
}

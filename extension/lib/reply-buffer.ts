const TAIL = 64;
const MIN_DELTA = 16;
const MAX_LINK = 512;
const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
const markers = /\[|\bhttps?:\/\//gi;

function markdownEnd(text: string, start: number): number | undefined {
  const limit = Math.min(start + MAX_LINK, text.length);
  let depth = 1;
  let closing = ']';
  for (let i = start + 1; i < limit; i++) {
    const char = text[i];
    if (char === '\\') i++;
    else if (char === (closing === ']' ? '[' : '(')) depth++;
    else if (char === closing && --depth === 0) {
      if (closing === ')') return i + 1;
      if (i + 1 === text.length) return text.length;
      if (text[++i] !== '(') return;
      closing = ')';
      depth = 1;
    }
  }
  if (text.length - start <= MAX_LINK) return text.length;
}

function urlEnd(text: string, start: number, afterScheme: number): number | undefined {
  const limit = Math.min(start + MAX_LINK, text.length);
  let parens = 0;
  for (let i = afterScheme; i <= limit; i++) {
    const char = text.charAt(i);
    if (!char || /[\s<>]/u.test(char) || (char === ')' && !parens)) return i;
    if (char === '(') parens++;
    else if (char === ')') parens--;
  }
}

function escaped(text: string, index: number): boolean {
  let start = index;
  while (start > 0 && text[start - 1] === '\\') start--;
  return (index - start) % 2 !== 0;
}

function linkBoundary(text: string, from: number, cutoff: number): number {
  markers.lastIndex = from;
  for (let match; (match = markers.exec(text)) && match.index < cutoff;) {
    const start = match.index;
    const end = match[0] === '['
      ? (escaped(text, start) ? undefined : markdownEnd(text, start))
      : urlEnd(text, start, markers.lastIndex);
    if (end === undefined) continue;
    if (end > cutoff) return start;
    markers.lastIndex = end;
  }
  return cutoff;
}

export class ReplyBuffer {
  #text: string | undefined;
  #offset = 0;

  get text(): string | undefined {
    return this.#text;
  }

  push(text: string): string {
    const previous = this.#text;
    if (text === previous || (text.length < this.#offset && previous?.startsWith(text))) return '';
    this.#text = text;

    const limit = text.length - TAIL;
    if (limit - this.#offset < MIN_DELTA) return '';
    let boundary = limit;
    if (previous !== undefined) {
      boundary = this.#offset;
      while (boundary < limit && text[boundary] === previous[boundary]) boundary++;
    }
    boundary = linkBoundary(text, this.#offset, boundary);
    const segments = graphemes.segment(text);
    const start = this.#alignedStart(segments);
    const end = segments.containing(boundary)?.index ?? boundary;
    if (end - start < MIN_DELTA) return '';
    this.#offset = end;
    return text.slice(start, end);
  }

  flush(): string {
    const text = this.#text ?? '';
    if (text.length <= this.#offset) return '';
    const start = this.#alignedStart(graphemes.segment(text));
    this.#offset = text.length;
    return text.slice(start);
  }

  #alignedStart(segments: Intl.Segments): number {
    const segment = segments.containing(this.#offset);
    return segment && segment.index < this.#offset ? segment.index + segment.segment.length : this.#offset;
  }
}

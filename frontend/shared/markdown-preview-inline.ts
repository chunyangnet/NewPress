// The previews intentionally support a small Markdown subset. Scan delimiters
// once instead of retrying an unbounded regexp at every unmatched opener.
export type PreviewInline =
  | { kind: 'text'; text: string }
  | { kind: 'code'; text: string }
  | { kind: 'escape'; text: string }
  | { kind: 'link'; raw: string; text: string; href: string; title: string; image: boolean }
  | { kind: 'marker'; text: string; marker: string; before: string; after: string };

export function scanPreviewInline(text: string, markers: readonly string[], escapes = true): PreviewInline[] {
  const tokens: PreviewInline[] = [];
  // Callers advance monotonically. Cache both the next delimiter and a failed
  // suffix scan so repeated incomplete links/emphasis cannot rescan that suffix.
  const forward = (find: (from: number) => number) => {
    let next = -1, exhausted = false;
    return (from: number) => {
      if (next >= from) return next;
      if (exhausted) return -1;
      next = find(from);
      exhausted = next < 0;
      return next;
    };
  };
  const character = (value: string) => forward(from => text.indexOf(value, from));
  const pattern = (regex: RegExp) => forward(from => { regex.lastIndex = from; return regex.exec(text)?.index ?? -1; });
  const bracket = character(']'), newline = character('\n'), quote = character(String.fromCharCode(34));
  const destinationEnd = pattern(/[ \t\n)]/g), titleStart = pattern(/[^ \t]/g);
  const closers = new Map(markers.map(marker => [marker, character(marker)]));
  const failedUntil = new Map<string, number>();
  const closingMarker = (marker: string, from: number, lineEnd: number) => {
    if (from <= (failedUntil.get(marker) ?? -1)) return -1;
    const next = closers.get(marker)!;
    let end = next(from);
    while (end >= 0 && end < lineEnd) {
      if (end > from && !/\s/.test(text[end - 1]!)) return end;
      end = next(end + 1);
    }
    failedUntil.set(marker, lineEnd);
    return -1;
  };
  // Code spans close only at a complete run of the same length. Indexing runs
  // keeps long unmatched runs out of regexp backreference searches.
  const nextCode = new Map<number, number>(), previousCode = new Map<number, number>();
  const runs = /`+/g;
  let run;
  while ((run = runs.exec(text))) {
    const length = run[0].length, previous = previousCode.get(length);
    if (previous !== undefined) nextCode.set(previous, run.index);
    previousCode.set(length, run.index);
  }
  let last = 0, position = 0;
  const emit = (token: PreviewInline, end: number) => {
    if (last < position) tokens.push({ kind: 'text', text: text.slice(last, position) });
    tokens.push(token);
    last = position = end;
  };
  const special = escapes ? /[\\`!\[*_~]/g : /[`!\[*_~]/g;
  while (position < text.length) {
    special.lastIndex = position;
    const candidate = special.exec(text);
    if (!candidate) break;
    position = candidate.index;
    const char = text[position]!;
    if (escapes && char === '\\' && /[\\`*{}\[\]()#+\-.!_>|~]/.test(text[position + 1] || '')) {
      emit({ kind: 'escape', text: text[position + 1]! }, position + 2);
      continue;
    }
    if (char === '`') {
      let end = position + 1;
      while (text[end] === '`') end++;
      const close = nextCode.get(position);
      if (close !== undefined) emit({ kind: 'code', text: text.slice(end, close).replace(/\n/g, ' ') }, close + end - position);
      else position = end;
      continue;
    }
    const lineEnd = newline(position);
    const boundary = lineEnd < 0 ? text.length : lineEnd;
    if (char === '[' || (char === '!' && text[position + 1] === '[')) {
      const image = char === '!', start = position + (image ? 2 : 1), labelEnd = bracket(start);
      if (labelEnd >= 0 && labelEnd < boundary && text[labelEnd + 1] === '(') {
        const startURL = labelEnd + 2, endURL = destinationEnd(startURL);
        let close = endURL, title = '';
        if (endURL >= 0 && endURL < boundary && text[endURL] !== ')') {
          const startTitle = titleStart(endURL);
          const endTitle = startTitle >= 0 && text.charCodeAt(startTitle) === 34 ? quote(startTitle + 1) : -1;
          if (endTitle >= 0 && endTitle < boundary && text[endTitle + 1] === ')') {
            close = endTitle + 1;
            title = text.slice(startTitle + 1, endTitle);
          } else close = -1;
        }
        if (close >= 0 && close < boundary && text[close] === ')') {
          emit({ kind: 'link', raw: text.slice(position, close + 1), text: text.slice(start, labelEnd),
            href: text.slice(startURL, endURL), title, image }, close + 1);
          continue;
        }
      }
    }
    let matched = false;
    for (const marker of markers) {
      if (marker[0] !== char || !text.startsWith(marker, position)) continue;
      const start = position + marker.length;
      if (start >= boundary || /\s/.test(text[start]!)) continue;
      const close = closingMarker(marker, start, boundary);
      if (close < 0) continue;
      const end = close + marker.length;
      emit({ kind: 'marker', marker, text: text.slice(start, close),
        before: text[position - 1] || '', after: text[end] || '' }, end);
      matched = true;
      break;
    }
    if (!matched) position++;
  }
  if (last < text.length) tokens.push({ kind: 'text', text: text.slice(last) });
  return tokens;
}

// Parses a gitlab-runner job log: sections into foldable steps, ANSI colors into GitLab's xterm classes.

export interface Line { n: number; time: string; text: string }
export interface Step { name: string; start: number; end: number; lines: Line[] }
export interface Segment { text: string; cls: string }

export type FlatRow = { kind: 'header'; step: Step } | { kind: 'line'; line: Line }

// flattenSteps produces a flat array for virtual scrolling. Folded sections collapse to their header.
export function flattenSteps(steps: Step[], folded: Set<string>): FlatRow[] {
  const rows: FlatRow[] = [];
  for (const s of steps) {
    if (s.name) {
      rows.push({ kind: 'header', step: s });
      if (!folded.has(s.name)) {
        for (const line of s.lines.slice(1)) rows.push({ kind: 'line', line });
      }
    } else {
      for (const line of s.lines) rows.push({ kind: 'line', line });
    }
  }
  return rows;
}

const tsPrefix = /\d{4}-\d\d-\d\dT(\d\d:\d\d:\d\d)\S*Z \d\d[OE][ +]?/; // runner timestamp and stream prefix
const sectionRe = /section_(start|end):(\d+):([A-Za-z0-9_.\-]+)(\[[^\]]*\])?/g;
const ansiRe = /\x1b\[[0-9;]*[A-Za-z]/g;
const colors = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];

// parseSteps splits a log into numbered lines grouped by section. Lines outside any section
// form steps without a name.
export function parseSteps(log: string): Step[] {
  const out: Step[] = [];
  let cur: Step = { name: '', start: 0, end: 0, lines: [] };
  let n = 0;
  const flush = () => {
    if (cur.name || cur.lines.length) out.push(cur);
  };
  for (let text of log.split('\n')) {
    const time = text.match(tsPrefix)?.[1] ?? '';
    text = text.replace(new RegExp(tsPrefix, 'g'), '');
    for (const m of text.matchAll(sectionRe)) {
      const ts = Number(m[2]);
      if (m[1] === 'start') {
        flush();
        cur = { name: m[3], start: ts, end: 0, lines: [] };
      } else if (m[3] === cur.name) {
        cur.end = ts;
        flush();
        cur = { name: '', start: 0, end: 0, lines: [] };
      }
    }
    text = text.replaceAll('\r', '').replace(sectionRe, '');
    if (text.replace(ansiRe, '').trim()) cur.lines.push({ n: ++n, time, text });
  }
  flush();
  return out;
}

// ansi splits text into segments styled by its SGR colors. Other escape sequences are dropped.
export function ansi(s: string): Segment[] {
  const out: Segment[] = [];
  let fg = 0;
  let bold = false;
  let last = 0;
  const cls = () =>
    [fg >= 90 ? `term-fg-l-${colors[fg - 90]}` : fg ? `term-fg-${colors[fg - 30]}` : '', bold ? 'term-bold' : '']
      .filter(Boolean)
      .join(' ');
  for (const m of s.matchAll(ansiRe)) {
    if (m.index > last) out.push({ text: s.slice(last, m.index), cls: cls() });
    last = m.index + m[0].length;
    if (!m[0].endsWith('m')) continue;
    for (const c of m[0].slice(2, -1).split(';')) {
      const n = Number(c); // empty means 0, a reset
      if (n === 0) [fg, bold] = [0, false];
      else if (n === 1) bold = true;
      else if (n === 22) bold = false;
      else if (n === 39) fg = 0;
      else if ((n >= 30 && n <= 37) || (n >= 90 && n <= 97)) fg = n;
    }
  }
  if (last < s.length) out.push({ text: s.slice(last), cls: cls() });
  return out;
}

// base64Bytes decodes a base64 chunk of the log to its bytes; atob alone gives one character per
// byte, which turns UTF-8 such as box drawing into mojibake.
export function base64Bytes(b64: string): Uint8Array {
  return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
}

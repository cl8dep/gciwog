export type Inline =
  | { t: 'text' | 'code' | 'b' | 'i'; v: string }
  | { t: 'a'; v: string; href: string };
export type Block =
  | { t: 'p'; c: Inline[] }
  | { t: 'pre'; v: string }
  | { t: 'ul' | 'ol'; items: Inline[][] };

const safe = (u: string) => /^https?:\/\//i.test(u);
// Link targets may hold one level of balanced parentheses; italics need non-word boundaries so "*.c and *.h" stays text.
const token = /`([^`]+)`|\*\*(.+?)\*\*|(?<![\w*])\*([^*\s](?:[^*]*?[^*\s])?)\*(?![\w*])|\[([^\]]+)\]\(((?:[^()\s]|\([^()\s]*\))+)\)|(https?:\/\/[^\s<>]+)/g;
const trailing = /[.,;:!?]+$/;

// Output is a plain tree, never HTML: the text comes from untrusted scanner output.
export function inline(s: string): Inline[] {
  const out: Inline[] = [];
  let last = 0;
  for (const m of s.matchAll(token)) {
    if (m.index > last) out.push({ t: 'text', v: s.slice(last, m.index) });
    if (m[1] !== undefined) out.push({ t: 'code', v: m[1] });
    else if (m[2] !== undefined) out.push({ t: 'b', v: m[2] });
    else if (m[3] !== undefined) out.push({ t: 'i', v: m[3] });
    else if (m[4] !== undefined) out.push(safe(m[5]) ? { t: 'a', v: m[4], href: m[5] } : { t: 'text', v: m[4] });
    else {
      let url = m[6].replace(trailing, '');
      // an unbalanced closing paren belongs to the surrounding text
      while (url.endsWith(')') && url.split(')').length > url.split('(').length) url = url.slice(0, -1).replace(trailing, '');
      out.push({ t: 'a', v: url, href: url });
      m[0] = url;
    }
    last = m.index + m[0].length;
  }
  if (last < s.length) out.push({ t: 'text', v: s.slice(last) });
  return out;
}

export function markdown(src: string): Block[] {
  const blocks: Block[] = [];
  let para: string[] = [];
  const flush = () => {
    if (para.length) blocks.push({ t: 'p', c: inline(para.join('\n')) });
    para = [];
  };
  const lines = src.replace(/\r\n?/g, '\n').split('\n');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.trimStart().startsWith('```')) {
      flush();
      const code: string[] = [];
      for (i++; i < lines.length && !lines[i].trimStart().startsWith('```'); i++) code.push(lines[i]);
      blocks.push({ t: 'pre', v: code.join('\n') });
      continue;
    }
    const li = /^\s*(?:([-*+])|\d+[.)])\s+(.*)$/.exec(line);
    if (li) {
      flush();
      const t = li[1] ? 'ul' : 'ol';
      const last = blocks[blocks.length - 1];
      if (last?.t === t) last.items.push(inline(li[2]));
      else blocks.push({ t, items: [inline(li[2])] });
    } else if (!line.trim()) flush();
    else para.push(line);
  }
  flush();
  return blocks;
}

import type { Vulnerability } from './api.ts';

// One-line location: image, file:line, or "METHOD path (param)" for DAST.
export function vulnLocation(v: Vulnerability): string {
  if (v.image) return v.image;
  if (v.file) return v.line ? `${v.file}:${v.line}` : v.file;
  const ep = [v.http_method, v.path].filter(Boolean).join(' ');
  if (!ep) return v.host ?? '';
  return v.param ? `${ep} (${v.param})` : ep;
}

// file:line, or file:line-end_line when the finding spans lines.
export function fileRange(v: Vulnerability): string {
  if (!v.file || !v.line) return v.file ?? '';
  return v.end_line && v.end_line > v.line ? `${v.file}:${v.line}-${v.end_line}` : `${v.file}:${v.line}`;
}

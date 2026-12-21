import type { Vulnerability } from './api.ts';

// One-line location: image, file:line, or "METHOD path (param)" for DAST.
export function vulnLocation(v: Vulnerability): string {
  if (v.image) return v.image;
  if (v.file) return v.line ? `${v.file}:${v.line}` : v.file;
  const ep = [v.http_method, v.path].filter(Boolean).join(' ');
  return v.param ? `${ep} (${v.param})` : ep;
}

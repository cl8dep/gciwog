import { words } from './format.ts';

export const kind = (type: string) => (type === 'archive' ? 'Archive' : `${words(type).replace(/^./, (c) => c.toUpperCase())} report`);

export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ['KiB', 'MiB', 'GiB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return `${n.toFixed(1)} ${units[i]}`;
}

// Percent of lines covered, one decimal; a file or report without lines counts as 0.
export const pct = (covered: number, valid: number) => (valid ? Math.round((covered / valid) * 1000) / 10 : 0);

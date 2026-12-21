import { words } from './format.ts';
import type { PerformanceSubject } from './api.ts';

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

// The plugin's overall score leads each subject.
export const scoreFirst = (s: PerformanceSubject) => [...(s.metrics ?? [])].sort((a, b) => Number(b.name === 'Total Score') - Number(a.name === 'Total Score'));

// The first report wins when a job declares the same subject under both artifact types.
export const uniqueSubjects = (subjects: PerformanceSubject[]) => subjects.filter((s, i) => subjects.findIndex((o) => o.subject === s.subject) === i);

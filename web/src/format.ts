import { now } from './now.ts';

const plural = (n: number, unit: string) => (n === 1 ? `1 ${unit}` : `${n} ${unit}s`);
const pad = (n: number) => String(n).padStart(2, '0');

export const active = (status: string) => ['pending', 'running', 'canceling', 'scheduled'].includes(status);

// human formats seconds like "5 seconds" or "2 minutes".
export function human(sec: number): string {
  if (sec < 60) return plural(Math.floor(sec), 'second');
  if (sec < 3600) return plural(Math.floor(sec / 60), 'minute');
  if (sec < 86400) return plural(Math.floor(sec / 3600), 'hour');
  return plural(Math.floor(sec / 86400), 'day');
}

export function ago(iso: string): string {
  void now.value; // makes templates re-render on each tick
  const sec = (Date.now() - Date.parse(iso)) / 1000;
  return sec < 5 ? 'just now' : `${human(sec)} ago`;
}

// live is the duration a running job or pipeline has reached since it was loaded; a finished one keeps its own.
export function live(duration: number, loadedAt: number, running: boolean): number {
  return running ? duration + Math.max(0, now.value - loadedAt) / 1000 : duration;
}

export const fromNow = (iso: string) => human(Math.max(0, (Date.parse(iso) - Date.now()) / 1000));

// remaining spells the time left before a scheduled job starts; it never goes below zero.
export const remaining = (sec: number) => long(Math.max(0, Math.ceil(sec)));

// startsIn is remaining for an ISO time, re-evaluated on each tick of the shared ticker.
export function startsIn(iso: string): string {
  void now.value;
  return remaining((Date.parse(iso) - Date.now()) / 1000);
}

export const stamp = (iso: string) => new Date(iso).toLocaleString();

// hms is hh:mm:ss, like GitLab's job and pipeline lists.
export function hms(sec: number): string {
  const s = Math.round(sec);
  return `${pad(Math.floor(s / 3600))}:${pad(Math.floor(s / 60) % 60)}:${pad(s % 60)}`;
}

// clock is mm:ss, or hh:mm:ss from one hour.
export function clock(sec: number): string {
  const s = Math.round(sec);
  return s >= 3600 ? hms(s) : `${pad(Math.floor(s / 60))}:${pad(s % 60)}`;
}

// long spells a duration out like GitLab's sidebar: "1 minute 5 seconds".
export function long(sec: number): string {
  const s = Math.round(sec);
  const parts = ([[Math.floor(s / 3600), 'hour'], [Math.floor(s / 60) % 60, 'minute'], [s % 60, 'second']] as const)
    .filter(([n]) => n > 0)
    .map(([n, unit]) => plural(n, unit));
  return parts.length ? parts.join(' ') : '0 seconds';
}


export const label = (status: string) => (status === 'success' ? 'Passed' : status[0].toUpperCase() + status.slice(1));
export const short = (sha: string) => sha.slice(0, 8);
export const words = (s: string) => s.replaceAll('_', ' ');

// The message comes from a YAML file that can be a fork's: only its display is capped.
export function clip(s: string, max = 500): string {
  const chars = Array.from(s);
  return chars.length > max ? `${chars.slice(0, max).join('')}…` : s;
}

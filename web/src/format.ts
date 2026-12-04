const plural = (n: number, unit: string) => (n === 1 ? `1 ${unit}` : `${n} ${unit}s`);
const pad = (n: number) => String(n).padStart(2, '0');

export const active = (status: string) => ['pending', 'running', 'canceling'].includes(status);

// human formats seconds like "5 seconds" or "2 minutes".
export function human(sec: number): string {
  if (sec < 60) return plural(Math.floor(sec), 'second');
  if (sec < 3600) return plural(Math.floor(sec / 60), 'minute');
  if (sec < 86400) return plural(Math.floor(sec / 3600), 'hour');
  return plural(Math.floor(sec / 86400), 'day');
}

export function ago(iso: string): string {
  const sec = (Date.now() - Date.parse(iso)) / 1000;
  return sec < 5 ? 'just now' : `${human(sec)} ago`;
}

export const fromNow = (iso: string) => human(Math.max(0, (Date.parse(iso) - Date.now()) / 1000));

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

// forgeIcon names the sprite icon of a forge; local pipelines and forges without one get a generic repository.
export const forgeIcon = (forge?: string) => (forge && ['github', 'gitea', 'bitbucket'].includes(forge) ? forge : 'repository');

export const label = (status: string) => (status === 'success' ? 'Passed' : status[0].toUpperCase() + status.slice(1));
export const short = (sha: string) => sha.slice(0, 8);
export const words = (s: string) => s.replaceAll('_', ' ');

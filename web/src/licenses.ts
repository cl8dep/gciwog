import type { Component, LicenseReport } from './api.ts';

export type LicenseRow = Component & { job: string; jobId: number };

// Not a possible license name, so a license called "Unknown" stays a separate row.
export const UNKNOWN = '\0unknown';
export const licenseLabel = (l: string) => (l === UNKNOWN ? 'Unknown' : l);

// Merges the SBOMs of several jobs: components with no license come first, then they are ordered by license and name.
export function mergeLicenses(reports: { job: string; jobId: number; report: LicenseReport }[]) {
  const counts: Record<string, number> = {};
  let total = 0;
  let unlicensed = 0;
  let truncated = false;
  const components: LicenseRow[] = [];
  for (const { job, jobId, report } of reports) {
    total += report.total ?? 0;
    truncated ||= !!report.truncated;
    unlicensed += report.unlicensed ?? 0;
    for (const [k, n] of Object.entries(report.licenses ?? {})) counts[k] = (counts[k] ?? 0) + n;
    for (const c of report.components ?? []) components.push({ ...c, job, jobId });
  }
  const key = (c: Component) => (c.licenses ?? []).map((l) => l.name).join(', ');
  components.sort((a, b) => Number(!!key(a)) - Number(!!key(b)) || key(a).localeCompare(key(b)) || a.name.localeCompare(b.name));
  const summary = Object.entries(counts).map(([license, n]) => ({ license, count: n }));
  if (unlicensed) summary.push({ license: UNKNOWN, count: unlicensed });
  summary.sort((a, b) => b.count - a.count || a.license.localeCompare(b.license));
  return { total, truncated, unlicensed, distinct: Object.keys(counts).length, summary, components };
}

export const byLicense = (rows: LicenseRow[], license: string) =>
  !license ? rows : rows.filter((c) => (license === UNKNOWN ? !c.licenses?.length : c.licenses?.some((l) => l.name === license)));

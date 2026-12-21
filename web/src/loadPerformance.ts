import type { LoadPerformance } from './api.ts';

const num = (n: number | undefined, digits = 1) => (n === undefined ? undefined : Number(n.toFixed(digits)).toLocaleString('en-US'));
const ms = (n: number | undefined) => (n === undefined ? undefined : `${num(n)} ms`);
const pct = (n: number | undefined) => (n === undefined ? undefined : `${num(n * 100, 2)}%`);

// A Rate metric: the ratio is `value` in --summary-export and `rate` in handleSummary; passes and fails work in both.
function ratio(m: Record<string, number> | undefined): number | undefined {
  if (!m) return undefined;
  if (m.value !== undefined) return m.value;
  if (m.rate !== undefined) return m.rate;
  const total = (m.passes ?? 0) + (m.fails ?? 0);
  return m.passes !== undefined && total > 0 ? m.passes / total : undefined;
}

// The k6 numbers worth a glance on the job page, in reading order; metrics the run did not produce are left out.
export function loadSummary(r: LoadPerformance): { label: string; value: string }[] {
  const m = r.metrics ?? {};
  const d = m.http_req_duration ?? {};
  const w = m.http_req_waiting ?? {};
  const rows: [string, string | undefined][] = [
    ['Requests per second', num(m.http_reqs?.rate)],
    ['Total requests', num(m.http_reqs?.count, 0)],
    ['Error rate', pct(ratio(m.http_req_failed))],
    ['Latency p95', ms(d['p(95)'])],
    ['Latency p90', ms(d['p(90)'])],
    ['Latency median', ms(d.med)],
    ['Latency average', ms(d.avg)],
    ['Latency max', ms(d.max)],
    ['TTFB p95', ms(w['p(95)'])],
    ['TTFB p90', ms(w['p(90)'])],
    ['Checks passed', pct(ratio(m.checks))],
    ['Iterations', num(m.iterations?.count, 0)],
    ['Virtual users', num(m.vus_max?.value ?? m.vus?.max, 0)],
  ];
  return rows.flatMap(([label, value]) => (value === undefined ? [] : [{ label, value }]));
}

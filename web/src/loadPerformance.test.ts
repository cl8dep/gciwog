import { test } from 'node:test';
import assert from 'node:assert/strict';
import { loadSummary } from './loadPerformance.ts';

test('loadSummary formats the k6 metrics', () => {
  const rows = loadSummary({ metrics: {
    http_reqs: { count: 1200, rate: 39.84 },
    http_req_failed: { value: 0.0083 },
    http_req_duration: { avg: 112.44, med: 98.7, max: 901.5, 'p(90)': 187.3, 'p(95)': 241.9 },
    checks: { value: 0.9917 },
    vus: { value: 10, min: 10, max: 10 },
  } });
  const by = Object.fromEntries(rows.map((r) => [r.label, r.value]));
  assert.equal(by['Requests per second'], '39.8');
  assert.equal(by['Total requests'], '1,200');
  assert.equal(by['Error rate'], '0.83%');
  assert.equal(by['Latency p95'], '241.9 ms');
  assert.equal(by['Checks passed'], '99.17%');
  assert.equal(by['Virtual users'], '10');
  assert.equal(by['TTFB p95'], undefined);
});

test('loadSummary of an empty report has no rows', () => {
  assert.deepEqual(loadSummary({ metrics: {} }), []);
});

test('loadSummary reads the handleSummary rate shape and passes/fails', () => {
  const by = Object.fromEntries(loadSummary({ metrics: {
    http_req_failed: { rate: 0.25, passes: 1, fails: 3 },
    checks: { passes: 9, fails: 1 },
  } }).map((r) => [r.label, r.value]));
  assert.equal(by['Error rate'], '25%');
  assert.equal(by['Checks passed'], '90%');
});

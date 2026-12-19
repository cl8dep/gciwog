import { test } from 'node:test';
import assert from 'node:assert/strict';
import { byLicense, mergeLicenses, UNKNOWN } from './licenses.ts';

const a = { job: 'a', jobId: 1, report: { total: 3, unlicensed: 1, licenses: { MIT: 2 }, components: [
  { name: 'z', licenses: ['MIT'] }, { name: 'y' }, { name: 'x', licenses: ['Apache-2.0', 'MIT'] },
] } };
const b = { job: 'b', jobId: 2, report: { total: 1, unlicensed: 1, licenses: {}, components: [{ name: 'w' }] } };

test('mergeLicenses totals and summary', () => {
  const m = mergeLicenses([a, b]);
  assert.equal(m.total, 4);
  assert.equal(m.unlicensed, 2);
  assert.equal(m.distinct, 1);
  assert.deepEqual(m.summary, [{ license: 'MIT', count: 2 }, { license: UNKNOWN, count: 2 }]);
});

test('mergeLicenses sorts unlicensed first and keeps the job', () => {
  const m = mergeLicenses([a, b]);
  assert.deepEqual(m.components.map((c) => c.name), ['w', 'y', 'x', 'z']);
  assert.equal(m.components[0].job, 'b');
});

test('byLicense', () => {
  const rows = mergeLicenses([a, b]).components;
  assert.equal(byLicense(rows, '').length, 4);
  assert.deepEqual(byLicense(rows, 'MIT').map((c) => c.name), ['x', 'z']);
  assert.deepEqual(byLicense(rows, UNKNOWN).map((c) => c.name), ['w', 'y']);
});

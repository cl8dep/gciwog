import { test } from 'node:test';
import assert from 'node:assert/strict';
import { bytes, kind, pct, scoreFirst } from './artifacts.ts';

test('kind', () => {
  assert.equal(kind('archive'), 'Archive');
  assert.equal(kind('cobertura'), 'Cobertura report');
  assert.equal(kind('container_scanning'), 'Container scanning report');
});

test('bytes', () => {
  assert.equal(bytes(512), '512 B');
  assert.equal(bytes(1536), '1.5 KiB');
  assert.equal(bytes(5 * 1024 * 1024), '5.0 MiB');
});

test('pct', () => {
  assert.equal(pct(1, 3), 33.3);
  assert.equal(pct(0, 0), 0);
});

test('scoreFirst puts Total Score first and keeps the rest in order', () => {
  const s = { subject: '/', metrics: [{ name: 'A', value: 1 }, { name: 'Total Score', value: 72 }, { name: 'B', value: '2' }] };
  assert.deepEqual(scoreFirst(s).map((m) => m.name), ['Total Score', 'A', 'B']);
  assert.equal(s.metrics[0].name, 'A');
});

test('scoreFirst tolerates null metrics', () => {
  assert.deepEqual(scoreFirst({ subject: '/', metrics: null as never }), []);
});

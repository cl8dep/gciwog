import { test } from 'node:test';
import assert from 'node:assert/strict';
import { live } from './format.ts';
import { now } from './now.ts';

test('live', () => {
  now.value = 10_000;
  assert.equal(live(5, 7_000, true), 8);
  assert.equal(live(5, 7_000, false), 5);
  assert.equal(live(5, 20_000, true), 5);
});

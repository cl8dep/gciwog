import { test } from 'node:test';
import assert from 'node:assert/strict';
import { clip, live, remaining } from './format.ts';
import { now } from './now.ts';

test('live', () => {
  now.value = 10_000;
  assert.equal(live(5, 7_000, true), 8);
  assert.equal(live(5, 7_000, false), 5);
  assert.equal(live(5, 20_000, true), 5);
});

test('remaining', () => {
  assert.equal(remaining(90.2), '1 minute 31 seconds');
  assert.equal(remaining(59.01), '1 minute');
  assert.equal(remaining(3600), '1 hour');
  assert.equal(remaining(0.4), '1 second');
  assert.equal(remaining(-5), '0 seconds');
});

test('clip', () => {
  assert.equal(clip('short'), 'short');
  assert.equal(clip('a'.repeat(500)), 'a'.repeat(500));
  assert.equal(clip('a'.repeat(501)), `${'a'.repeat(500)}…`);
  assert.equal(clip('😀'.repeat(501)), `${'😀'.repeat(500)}…`);
  assert.equal(clip('😀'.repeat(500)), '😀'.repeat(500));
});

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fileRange, vulnLocation } from './vulnerabilities.ts';

const base = { severity: 'low', name: 'x' };

test('vulnLocation shows file:line for SAST and the file alone without a line', () => {
  assert.equal(vulnLocation({ ...base, file: 'a.go', line: 4 }), 'a.go:4');
  assert.equal(vulnLocation({ ...base, file: 'a.go' }), 'a.go');
});

test('vulnLocation shows the image for container scanning', () => {
  assert.equal(vulnLocation({ ...base, image: 'alpine:3' }), 'alpine:3');
});

test('vulnLocation shows method, path and param for DAST', () => {
  assert.equal(vulnLocation({ ...base, http_method: 'GET', path: '/login', param: 'q' }), 'GET /login (q)');
  assert.equal(vulnLocation(base), '');
});

test('vulnLocation falls back to the host', () => {
  assert.equal(vulnLocation({ ...base, host: 'https://app.test' }), 'https://app.test');
});

test('fileRange adds the end line only for a multi-line finding', () => {
  assert.equal(fileRange({ ...base, file: 'a.go', line: 4, end_line: 9 }), 'a.go:4-9');
  assert.equal(fileRange({ ...base, file: 'a.go', line: 4, end_line: 4 }), 'a.go:4');
  assert.equal(fileRange({ ...base, file: 'a.go' }), 'a.go');
});

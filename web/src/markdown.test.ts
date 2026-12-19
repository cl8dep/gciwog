import { test } from 'node:test';
import assert from 'node:assert/strict';
import { markdown } from './markdown.ts';

test('renders paragraphs, lists, code and links', () => {
  const b = markdown('Uses `curl` and **bold**.\n\n- one\n- two\n\n```\nx < y\n```\nsee https://a.test/x');
  assert.deepEqual(b[0], { t: 'p', c: [
    { t: 'text', v: 'Uses ' }, { t: 'code', v: 'curl' }, { t: 'text', v: ' and ' }, { t: 'b', v: 'bold' }, { t: 'text', v: '.' },
  ] });
  assert.equal(b[1].t, 'ul');
  assert.deepEqual(b[2], { t: 'pre', v: 'x < y' });
  assert.deepEqual((b[3] as { c: unknown[] }).c[1], { t: 'a', v: 'https://a.test/x', href: 'https://a.test/x' });
});

test('keeps html and unsafe links inert', () => {
  const [p] = markdown('<script>alert(1)</script> [x](javascript:alert(1))');
  const c = (p as { c: { t: string; v: string }[] }).c;
  assert.ok(c.every((i) => i.t === 'text'));
  assert.equal(c[0].v, '<script>alert(1)</script> ');
  assert.equal(c[1].v, 'x');
});

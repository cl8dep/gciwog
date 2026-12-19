import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ansi, base64Bytes, parseSteps } from './log.ts';

test('ansi', () => {
  assert.deepEqual(ansi('plain <b>'), [{ text: 'plain <b>', cls: '' }]);
  assert.deepEqual(ansi('\x1b[32;1mok\x1b[0;m done'), [{ text: 'ok', cls: 'term-fg-green term-bold' }, { text: ' done', cls: '' }]);
  assert.deepEqual(ansi('\x1b[0K\x1b[31merr'), [{ text: 'err', cls: 'term-fg-red' }]);
  assert.deepEqual(ansi('\x1b[1mbold\x1b[22m \x1b[91mx'), [
    { text: 'bold', cls: 'term-bold' },
    { text: ' ', cls: '' },
    { text: 'x', cls: 'term-fg-l-red' },
  ]);
});

test('parseSteps', () => {
  const log =
    '2026-12-04T17:15:59.5Z 00O Running with gitlab-runner\n' +
    '2026-12-04T17:15:59.5Z 00O section_start:100:get_sources\r\x1b[0K\x1b[32;1mFetching changes\x1b[0;m\n' +
    '2026-12-04T17:16:01.0Z 00O section_end:103:get_sources\r\x1b[0K\n' +
    '2026-12-04T17:16:01.1Z 00O+section_start:103:step_script\r\x1b[0K\n' +
    '2026-12-04T17:16:01.2Z 01O hello\n';
  const steps = parseSteps(log);
  assert.equal(steps.length, 3);
  assert.equal(steps[0].name, '');
  assert.equal(steps[0].lines[0].text, 'Running with gitlab-runner');
  assert.equal(steps[1].name, 'get_sources');
  assert.equal(steps[1].end - steps[1].start, 3);
  assert.deepEqual(ansi(steps[1].lines[0].text), [{ text: 'Fetching changes', cls: 'term-fg-green term-bold' }]);
  assert.equal(steps[2].name, 'step_script');
  assert.equal(steps[2].end, 0);
  assert.deepEqual(steps[2].lines[0], { n: 3, time: '17:16:01', text: 'hello' });
});

test('base64Bytes', () => {
  const text = '╭ Warning ─╮ ✔';
  const b64 = Buffer.from(text).toString('base64');
  assert.equal(new TextDecoder().decode(base64Bytes(b64)), text);
  // A character split between two chunks comes out whole with a streaming decoder.
  const bytes = Buffer.from(text);
  const dec = new TextDecoder();
  const a = dec.decode(base64Bytes(bytes.subarray(0, 1).toString('base64')), { stream: true });
  const b = dec.decode(base64Bytes(bytes.subarray(1).toString('base64')), { stream: true });
  assert.equal(a + b, text);
});

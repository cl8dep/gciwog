import { test } from 'node:test';
import assert from 'node:assert/strict';
import { a11yBadge } from './accessibility.ts';

test('a11yBadge maps each pa11y type to a badge variant and falls back to neutral', () => {
  assert.equal(a11yBadge('error'), 'badge-danger');
  assert.equal(a11yBadge('warning'), 'badge-warning');
  assert.equal(a11yBadge('notice'), 'badge-info');
  assert.equal(a11yBadge('unknown'), 'badge-neutral');
});

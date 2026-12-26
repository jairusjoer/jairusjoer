import assert from 'node:assert/strict';
import { test } from 'node:test';
import { dashboardSupported } from '../src/tui/support.ts';

test('the dashboard needs a TTY stdin with raw-mode support', () => {
  assert.equal(dashboardSupported({ isTTY: true, setRawMode: () => {} }), true);
  assert.equal(dashboardSupported({ isTTY: false, setRawMode: () => {} }), false); // piped stdout
  assert.equal(dashboardSupported({ isTTY: true }), false); // stdin redirected; nx captures it
});

import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { FormatFnArguments } from 'style-dictionary/types';
import { stylexTokensFormat } from '../src/tokens/formatters/stylex-tokens.ts';

const run = (allTokens: unknown[]) =>
  stylexTokensFormat({ dictionary: { allTokens } } as unknown as FormatFnArguments) as string;

test('formats dimensions, numbers and strings into defineVars sets', () => {
  const output = run([
    { path: ['space', 'sm'], $value: { value: 4, unit: 'px' } },
    { path: ['space', 'md'], $value: 32 },
    { path: ['color', 'red'], $value: '#f00' },
  ]);

  assert.match(output, /export const space = stylex.defineVars\(/);
  assert.match(output, /"sm": "4px"/);
  assert.match(output, /"md": "2rem"/);
  assert.match(output, /"red": "#f00"/);
});

test('skips figma boolean tokens', () => {
  const output = run([{ path: ['flag', 'on'], $value: 'true', $extensions: { 'com.figma.type': 'boolean' } }]);

  assert.doesNotMatch(output, /flag/);
});

import assert from 'node:assert/strict';
import { rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { NodeServices } from '@effect/platform-node';
import { ConfigProvider, Effect } from 'effect';
import { AppConfig } from '../src/config/config.ts';
import { load, record, summarize, type Call, type Entry, type Outcome } from '../src/lib/stats.ts';

const call = (role: Call['role'], input = 100): Call => ({
  role,
  input,
  output: 10,
  cacheRead: 0,
  cacheWrite: 0,
  costUsd: 0.5,
  durationMs: 1,
  turns: 1,
});
const entry = (outcome: Outcome, reviews: number): Entry => ({
  at: '',
  project: 'g/p',
  iid: 1,
  mode: 'implement',
  model: 'm',
  outcome,
  durationMs: 60_000,
  calls: [call('implementer'), ...Array.from({ length: reviews }, () => call('reviewer'))],
});

test('summarize computes rates, ignoring aborted runs', () => {
  const s = summarize([entry('approved', 1), entry('approved', 2), entry('failed', 0), entry('aborted', 0)]);
  assert.equal(s.runs, 4);
  assert.equal(s.outcomes.approved, 2);
  assert.equal(s.successRate, 2 / 3);
  assert.equal(s.firstPassRate, 1 / 3);
  assert.equal(s.totalCostUsd, 0.5 * (2 + 3 + 1 + 1));
});

test('summarize handles no runs', () => {
  assert.equal(summarize([]).successRate, 0);
});

const provideStats =
  (statsFile: string) =>
  <A, E, R>(self: Effect.Effect<A, E, R>) =>
    self.pipe(
      Effect.provide(NodeServices.layer),
      Effect.provide(AppConfig.layer),
      Effect.provide(
        ConfigProvider.layer(
          ConfigProvider.fromEnv({ env: { GITLAB_GROUP: 'g', ASSIGNEE: 'me', STATS_FILE: statsFile } }),
        ),
      ),
    );

test('record appends JSON lines and load reads them back', async () => {
  const statsFile = join(tmpdir(), `jjjunior-stats-${Date.now()}.jsonl`);
  try {
    await Effect.runPromise(record(entry('approved', 1)).pipe(provideStats(statsFile)));
    await Effect.runPromise(record(entry('failed', 0)).pipe(provideStats(statsFile)));
    const loaded = await Effect.runPromise(load.pipe(provideStats(statsFile)));
    assert.deepEqual(
      loaded.map((e) => e.outcome),
      ['approved', 'failed'],
    );
  } finally {
    await rm(statsFile, { force: true });
  }
});

test('load returns no entries when the stats file is missing', async () => {
  const statsFile = join(tmpdir(), `jjjunior-stats-${Date.now()}.jsonl`);
  assert.deepEqual(await Effect.runPromise(load.pipe(provideStats(statsFile))), []);
});

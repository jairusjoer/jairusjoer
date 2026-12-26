import assert from 'node:assert/strict';
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { NodeServices } from '@effect/platform-node';
import { ConfigProvider, Effect, Exit, Layer } from 'effect';
import { AgentRuns, classify, make } from '../src/agent/runs.ts';
import { AppConfig } from '../src/config/config.ts';
import { lineFeeder, run } from '../src/lib/exec.ts';

const enc = new TextEncoder();

const layer = (dir: string) =>
  Layer.mergeAll(AgentRuns.layer).pipe(
    Layer.provideMerge(AppConfig.layer),
    Layer.provideMerge(
      ConfigProvider.layer(ConfigProvider.fromEnv({ env: { GITLAB_GROUP: 'g', ASSIGNEE: 'me', LOGS_DIR: dir } })),
    ),
  );

test('lineFeeder emits complete lines and flushes the trailing partial', () => {
  const lines: string[] = [];
  const feed = lineFeeder((line) => lines.push(line));
  feed.push(enc.encode('one\ntwo\r\nthr'));
  feed.push(enc.encode('ee\n'));
  feed.push(enc.encode('last'));
  feed.flush();
  assert.deepEqual(lines, ['one', 'two', 'three', 'last']);
  feed.flush(); // a second flush is a no-op
  assert.deepEqual(lines, ['one', 'two', 'three', 'last']);
});

test('runs capture lines to the tail, the file and listeners', () => {
  const dir = mkdtempSync(join(tmpdir(), 'jjjunior-runs-'));
  try {
    const runs = make(dir);
    let pings = 0;
    const stop = runs.subscribe(() => pings++);
    const live = runs.begin({ project: 'g/web/app', iid: 7, phase: 'implement', detail: 'round 1' });
    live.line('out', 'step 1');
    live.line('err', 'warn');
    const [view] = runs.list();
    assert.match(view.file.replaceAll('\\', '/'), /g\/web\/app\/7-implement-round-1-/);
    assert.deepEqual(view.lines, ['step 1', '[err] warn']);
    assert.equal(view.lastLine, '[err] warn');
    assert.equal(view.status, 'running');
    live.line('out', '');
    assert.equal(view.lastLine, '[err] warn'); // blank lines never become the headline
    live.end('done');
    assert.equal(runs.list()[0].status, 'done');
    assert.ok(runs.list()[0].endedAt);
    stop();
    live.end('failed'); // after the listener left, and ending twice is a no-op anyway
    assert.equal(pings, 5); // begin, three lines, end
    assert.equal(readdirSync(join(dir, 'g', 'web', 'app')).length, 1);
    const file = readFileSync(join(dir, 'g', 'web', 'app', readdirSync(join(dir, 'g', 'web', 'app'))[0]), 'utf8');
    assert.deepEqual(file.split('\n'), ['step 1', '[err] warn', '', '[run done after 0.0 min]', '']);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('runs resolve LOGS_DIR through the config layer', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'jjjunior-layer-'));
  try {
    const views = await Effect.runPromise(
      Effect.gen(function* () {
        const service = yield* AgentRuns;
        const live = service.begin({ project: 'g/app', iid: 1, phase: 'review', detail: 'round 2' });
        live.line('out', 'reading files');
        live.end('timeout');
        return service.list();
      }).pipe(Effect.provide(layer(dir))),
    );
    const [view] = views;
    assert.equal(view.status, 'timeout');
    assert.match(view.file.replaceAll('\\', '/'), /1-review-round-2-/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('classify maps exits to run statuses', () => {
  assert.equal(classify(Exit.succeed(1)), 'done');
  assert.equal(classify(Exit.die('x')), 'failed');
  assert.equal(classify(Exit.fail(new Error('Agent timed out after 60 min'))), 'timeout');
});

test('run tees both streams line by line while collecting stdout', async () => {
  const out = await Effect.runPromise(
    Effect.gen(function* () {
      const lines: Array<['out' | 'err', string]> = [];
      const result = yield* run('node', ['-e', "console.log('a');setTimeout(()=>console.error('b'),50)"], {
        onLine: (stream, line) => lines.push([stream, line]),
      });
      return [result, lines] as const;
    }).pipe(Effect.provide(NodeServices.layer)),
  );
  const [stdout, lines] = out;
  assert.equal(stdout, 'a\n');
  assert.deepEqual(lines, [
    ['out', 'a'],
    ['err', 'b'],
  ]);
});

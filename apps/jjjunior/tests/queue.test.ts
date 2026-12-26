import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ConfigProvider, Deferred, Effect, Fiber, Layer, Ref, Schema, Sink, Stream } from 'effect';
import { ChildProcessSpawner } from 'effect/process';
import { AgentQueue } from '../src/agent/queue.ts';
import { runAgent } from '../src/agent/run.ts';
import { AgentRuns } from '../src/agent/runs.ts';
import { type AgentOptions } from '../src/agent/types.ts';
import { AppConfig } from '../src/config/config.ts';

const enc = new TextEncoder();
const Implementation = Schema.Struct({
  status: Schema.Literals(['done', 'blocked']),
  summary: Schema.String,
});
const opts: AgentOptions<typeof Implementation> = {
  cwd: '.',
  prompt: 'task',
  schema: Implementation,
  systemPrompt: 'sys',
};

const stream = (events: object[]) => events.map((e) => JSON.stringify(e)).join('\n');
const success = stream([
  { type: 'step_start', timestamp: 1000, sessionID: 'ses_1', part: { type: 'step-start' } },
  {
    type: 'text',
    timestamp: 2000,
    sessionID: 'ses_1',
    part: { type: 'text', text: '{"status": "done", "summary": "ok"}' },
  },
  {
    type: 'step_finish',
    timestamp: 3000,
    sessionID: 'ses_1',
    part: { type: 'step-finish', cost: 0, tokens: { input: 1, output: 1, reasoning: 0, cache: { read: 0, write: 0 } } },
  },
]);

/**
 * A fake spawner whose processes stay running (their exit waits on a gate) until released, so a
 * test can hold agents open and observe how many run at the same time. No real process spawns.
 */
const gated = (stdout: string) =>
  Effect.gen(function* () {
    const gate = yield* Deferred.make<void>();
    const spawned = yield* Ref.make<Array<readonly [string, readonly string[]]>>([]);
    const running = yield* Ref.make(0);
    const overlap = yield* Ref.make(0);
    const exit = ChildProcessSpawner.ExitCode(0);
    const handle = () =>
      ChildProcessSpawner.makeHandle({
        pid: ChildProcessSpawner.ProcessId(1),
        exitCode: Effect.as(
          Effect.andThen(
            Deferred.await(gate),
            Ref.update(running, (n) => n - 1),
          ),
          exit,
        ),
        exitStatus: Effect.map(Deferred.await(gate), () => ({ _tag: 'Exited' as const, code: exit })),
        isRunning: Effect.succeed(true),
        kill: () => Effect.void,
        stdin: Sink.drain,
        stdout: Stream.fromArray(stdout ? [enc.encode(stdout)] : []),
        stderr: Stream.empty,
        all: Stream.empty,
        getInputFd: () => Sink.drain,
        getOutputFd: () => Stream.empty,
        unref: Effect.succeed(Effect.void),
      });
    const layer = Layer.succeed(
      ChildProcessSpawner.ChildProcessSpawner,
      ChildProcessSpawner.make((command) => {
        if (command._tag === 'StandardCommand') {
          return Effect.gen(function* () {
            yield* Ref.update(spawned, (xs) => [...xs, [command.command, command.args as readonly string[]] as const]);
            const now = yield* Ref.modify(running, (n) => [n + 1, n + 1]);
            yield* Ref.update(overlap, (m) => Math.max(m, now));
            return handle();
          });
        }
        return Effect.succeed(handle());
      }),
    );
    return {
      layer,
      release: Deferred.succeed(gate, undefined),
      spawnArgs: Ref.get(spawned),
      maxOverlap: Ref.get(overlap),
    };
  });

/** AppConfig + AgentQueue + AgentRuns + the gated spawner, with env-based config, wired like main.ts. */
const live = (env: Record<string, string>, spawner: Layer.Layer<ChildProcessSpawner.ChildProcessSpawner>) =>
  Layer.mergeAll(AgentQueue.layer, AgentRuns.layer, spawner).pipe(
    Layer.provideMerge(AppConfig.layer),
    Layer.provideMerge(ConfigProvider.layer(ConfigProvider.fromEnv({ env }))),
  );

const llamacpp = {
  GITLAB_GROUP: 'g',
  ASSIGNEE: 'me',
  AGENT_SERVICE: 'llamacpp',
  OPENCODE_MODEL: 'ternary-bonsai-2.5-27b',
};
const startTwo = Effect.all([runAgent(opts), runAgent(opts)], { concurrency: 'unbounded' });

test('serial agents run after each other through the llamacpp service', async () => {
  await Effect.runPromise(
    Effect.gen(function* () {
      const spawner = yield* gated(success);
      const fiber = yield* Effect.forkChild(startTwo.pipe(Effect.provide(live(llamacpp, spawner.layer))));
      yield* Effect.sleep(100);
      // The gate is still closed, so the first agent holds the single permit while the second waits.
      assert.equal((yield* spawner.spawnArgs).length, 1);
      yield* spawner.release;
      const [a, b] = yield* Fiber.join(fiber);
      assert.equal(yield* spawner.maxOverlap, 1);
      assert.deepEqual(yield* spawner.spawnArgs, [
        ['opencode', ['run', '--format', 'json', '--model', 'llamacpp/ternary-bonsai-2.5-27b', '--auto']],
        ['opencode', ['run', '--format', 'json', '--model', 'llamacpp/ternary-bonsai-2.5-27b', '--auto']],
      ]);
      assert.equal(a.output.status, 'done');
      assert.equal(b.sessionId, 'ses_1');
    }),
  );
});

test('SERIAL_AGENTS=false lets agent processes run at the same time', async () => {
  await Effect.runPromise(
    Effect.gen(function* () {
      const spawner = yield* gated(success);
      const fiber = yield* Effect.forkChild(
        startTwo.pipe(Effect.provide(live({ ...llamacpp, SERIAL_AGENTS: 'false' }, spawner.layer))),
      );
      yield* Effect.sleep(100);
      // Both agents spawned while the gate is still closed, so they run concurrently.
      assert.equal((yield* spawner.spawnArgs).length, 2);
      yield* spawner.release;
      yield* Fiber.join(fiber);
      assert.equal(yield* spawner.maxOverlap, 2);
    }),
  );
});

const envelope = JSON.stringify({
  session_id: 'claude_1',
  structured_output: { status: 'done', summary: 'ok' },
  usage: { input_tokens: 10, output_tokens: 2, cache_read_input_tokens: 1, cache_creation_input_tokens: 2 },
  total_cost_usd: 0.01,
  duration_ms: 5,
  num_turns: 1,
});

test('runAgent dispatches claude with its flags', async () => {
  await Effect.runPromise(
    Effect.gen(function* () {
      const spawner = yield* gated(envelope);
      yield* spawner.release; // processes may exit as soon as they spawn
      const resume: AgentOptions<typeof Implementation> = { ...opts, resume: 'ses_prev', readOnly: true };
      const [result] = yield* Effect.all([runAgent(resume), runAgent(opts)], { concurrency: 'unbounded' }).pipe(
        Effect.provide(live({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' }, spawner.layer)),
      );
      const schema = JSON.stringify(Schema.toJsonSchemaDocument(Implementation).schema);
      assert.deepEqual(yield* spawner.spawnArgs, [
        [
          'claude',
          [
            '-p',
            '--output-format',
            'json',
            '--json-schema',
            schema,
            '--append-system-prompt',
            'sys',
            '--permission-mode',
            'auto',
            '--model',
            'claude-sonnet-5-5',
            '--autocompact',
            '100k',
            '--resume',
            'ses_prev',
            '--disallowedTools',
            'Edit',
            'Write',
            'NotebookEdit',
          ],
        ],
        [
          'claude',
          [
            '-p',
            '--output-format',
            'json',
            '--json-schema',
            schema,
            '--append-system-prompt',
            'sys',
            '--permission-mode',
            'auto',
            '--model',
            'claude-sonnet-5-5',
            '--autocompact',
            '100k',
          ],
        ],
      ]);
      assert.deepEqual(result.output, { status: 'done', summary: 'ok' });
      assert.equal(result.sessionId, 'claude_1');
      assert.equal(result.usage.input, 10);
      assert.equal(result.usage.cacheWrite, 2);
      assert.equal(result.usage.costUsd, 0.01);
    }),
  );
});

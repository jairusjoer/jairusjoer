import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ConfigProvider, Effect, Layer, Schema, Sink, Stream } from 'effect';
import { ChildProcessSpawner } from 'effect/process';
import {
  buildPrompt,
  extractJson,
  extractText,
  parseEvents,
  parseRun,
  parseUsage,
  runOpencode,
} from '../src/agent/opencode.ts';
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

/** Build a handle that reports a fixed stdout/stderr and exit code. */
const makeHandle = (stdout: string, stderr = '', code = 0) =>
  ChildProcessSpawner.makeHandle({
    pid: ChildProcessSpawner.ProcessId(1),
    exitCode: Effect.succeed(ChildProcessSpawner.ExitCode(code)),
    exitStatus: Effect.succeed({ _tag: 'Exited', code: ChildProcessSpawner.ExitCode(code) }),
    isRunning: Effect.succeed(false),
    kill: () => Effect.void,
    stdin: Sink.drain,
    stdout: Stream.fromArray(stdout ? [enc.encode(stdout)] : []),
    stderr: Stream.fromArray(stderr ? [enc.encode(stderr)] : []),
    all: Stream.empty,
    getInputFd: () => Sink.drain,
    getOutputFd: () => Stream.empty,
    unref: Effect.succeed(Effect.void),
  });

const load = (env: Record<string, string>) =>
  Effect.runPromise(
    Effect.gen(function* () {
      return yield* AppConfig;
    }).pipe(Effect.provide(AppConfig.layer), Effect.provide(ConfigProvider.layer(ConfigProvider.fromEnv({ env })))),
  );

const stream = (events: object[]) => events.map((e) => JSON.stringify(e)).join('\n');

test('parseEvents ignores blank lines and parses every event', () => {
  const events = parseEvents(
    JSON.stringify({ type: 'text', sessionID: 'ses_1', part: { text: 'a' } }) +
      '\n\n  \n' +
      JSON.stringify({ type: 'step_finish' }),
  );
  assert.equal(events.length, 2);
  assert.equal(events[0].sessionID, 'ses_1');
  assert.equal(events[1].type, 'step_finish');
});

test('extractText joins text parts in order', () => {
  const events = [
    { type: 'tool_use', part: {} },
    { type: 'text', part: { text: 'ab' } },
    { type: 'text', part: { text: 'cd' } },
  ];
  assert.equal(extractText(events), 'abcd');
});

test('extractJson parses the text or falls back to the first balanced object', () => {
  assert.deepEqual(extractJson('{"a": 1}'), { a: 1 });
  assert.deepEqual(extractJson('done: {"a": 1}'), { a: 1 });
  assert.throws(() => extractJson('no json here'));
});

test('parseUsage reads the final step_finish', () => {
  const events = [
    { type: 'step_start', timestamp: 1000, sessionID: 'ses_1' },
    {
      type: 'step_finish',
      timestamp: 2000,
      sessionID: 'ses_1',
      part: { cost: 0.01, tokens: { input: 100, output: 10, reasoning: 0, cache: { read: 5, write: 5 } } },
    },
    { type: 'step_start', timestamp: 3000, sessionID: 'ses_1' },
    {
      type: 'step_finish',
      timestamp: 4000,
      sessionID: 'ses_1',
      part: { cost: 0.02, tokens: { input: 200, output: 20, reasoning: 0, cache: { read: 0, write: 0 } } },
    },
  ];
  const usage = parseUsage(events);
  assert.equal(usage.input, 200);
  assert.equal(usage.output, 20);
  assert.equal(usage.cacheRead, 0);
  assert.equal(usage.cacheWrite, 0);
  assert.equal(usage.costUsd, 0.02);
  assert.equal(usage.durationMs, 3000);
  assert.equal(usage.turns, 2);
});

test('buildPrompt carries the system prompt, task, schema and read-only mode', () => {
  const prompt = buildPrompt(opts);
  assert.ok(prompt.includes('sys'));
  assert.ok(prompt.includes('task'));
  assert.ok(prompt.includes('{"type":"object"'));
  assert.ok(!prompt.includes('read-only'));
  const readOnly = buildPrompt({ ...opts, readOnly: true });
  assert.ok(readOnly.includes('read-only mode'));
});

test('parseRun validates the output against the schema', async () => {
  const out = stream([
    { type: 'step_start', timestamp: 1000, sessionID: 'ses_abc', part: { type: 'step-start' } },
    {
      type: 'text',
      timestamp: 2000,
      sessionID: 'ses_abc',
      part: { type: 'text', text: '{"status": "done", "summary": "fixed the bug"}' },
    },
    {
      type: 'step_finish',
      timestamp: 3000,
      sessionID: 'ses_abc',
      part: {
        type: 'step-finish',
        cost: 0.01,
        tokens: { input: 100, output: 10, reasoning: 0, cache: { read: 5, write: 5 } },
      },
    },
  ]);
  const result = await Effect.runPromise(parseRun(out, opts));
  assert.equal(result.sessionId, 'ses_abc');
  assert.deepEqual(result.output, { status: 'done', summary: 'fixed the bug' });
  assert.equal(result.usage.input, 100);
  assert.equal(result.usage.turns, 1);
});

test('parseRun fails on invalid JSON, missing object, or schema mismatch', async () => {
  await assert.rejects(Effect.runPromise(parseRun('not json', opts)), /invalid JSON/);
  await assert.rejects(
    Effect.runPromise(parseRun(stream([{ type: 'text', sessionID: 'ses_1', part: { text: 'no json' } }]), opts)),
    /no JSON object/,
  );
  await assert.rejects(
    Effect.runPromise(
      parseRun(stream([{ type: 'text', sessionID: 'ses_1', part: { text: '{"status": "nope"}' } }]), opts),
    ),
    /does not match the schema/,
  );
});

test('runOpencode passes the model, session and --auto flags and returns the parsed result', async () => {
  const config = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    AGENT_SERVICE: 'opencode',
    OPENCODE_MODEL: 'llamacpp/ternary-bonsai-2.5-27b',
  });
  let spawned: { command: string; args: readonly string[] } | undefined;
  const handle = makeHandle(
    stream([
      { type: 'step_start', timestamp: 1000, sessionID: 'ses_abc', part: { type: 'step-start' } },
      {
        type: 'text',
        timestamp: 2000,
        sessionID: 'ses_abc',
        part: { type: 'text', text: '{"status": "done", "summary": "fixed the bug"}' },
      },
      {
        type: 'step_finish',
        timestamp: 3000,
        sessionID: 'ses_abc',
        part: {
          type: 'step-finish',
          cost: 0,
          tokens: { input: 100, output: 10, reasoning: 0, cache: { read: 0, write: 0 } },
        },
      },
    ]),
  );
  const layer = Layer.succeed(
    ChildProcessSpawner.ChildProcessSpawner,
    ChildProcessSpawner.make((command) => {
      if (command._tag === 'StandardCommand')
        spawned = { command: command.command, args: command.args as readonly string[] };
      return Effect.succeed(handle);
    }),
  );
  const result = await Effect.runPromise(
    runOpencode({ ...opts, resume: 'ses_prev' }, config).pipe(Effect.provide(layer)),
  );
  assert.equal(result.sessionId, 'ses_abc');
  assert.equal(result.output.status, 'done');
  assert.deepEqual(spawned, {
    command: 'opencode',
    args: ['run', '--format', 'json', '--model', 'llamacpp/ternary-bonsai-2.5-27b', '--session', 'ses_prev', '--auto'],
  });
});

test('runOpencode times out a hanging agent', async () => {
  const config = {
    service: 'opencode',
    serviceName: 'OpenCode',
    model: '',
    gitlabUrl: 'https://gitlab.com',
    permissionMode: 'auto',
    agentTimeoutMs: 100,
  } as unknown as AppConfig['Service'];
  const handle = ChildProcessSpawner.makeHandle({
    pid: ChildProcessSpawner.ProcessId(1),
    exitCode: Effect.never,
    exitStatus: Effect.never,
    isRunning: Effect.succeed(true),
    kill: () => Effect.void,
    stdin: Sink.drain,
    stdout: Stream.empty,
    stderr: Stream.empty,
    all: Stream.empty,
    getInputFd: () => Sink.drain,
    getOutputFd: () => Stream.empty,
    unref: Effect.succeed(Effect.void),
  });
  const layer = Layer.succeed(
    ChildProcessSpawner.ChildProcessSpawner,
    ChildProcessSpawner.make(() => Effect.succeed(handle)),
  );
  await assert.rejects(Effect.runPromise(runOpencode(opts, config).pipe(Effect.provide(layer))), /timed out/);
});

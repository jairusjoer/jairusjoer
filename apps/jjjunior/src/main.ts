import { NodeRuntime, NodeServices } from '@effect/platform-node';
import { Effect, Layer } from 'effect';
import { AgentQueue } from './agent/queue.ts';
import { AgentRuns } from './agent/runs.ts';
import { AppConfig } from './config/config.ts';
import { banner, logError } from './lib/log.ts';
import { poll } from './loop/poll.ts';
import { Prompts } from './loop/prompts.ts';
import { State } from './loop/state.ts';
import { startDashboard } from './tui/app.ts';

const program = Effect.gen(function* () {
  const { pollIntervalMs, tui } = yield* AppConfig;
  yield* banner;
  if (tui) {
    const runs = yield* AgentRuns;
    yield* Effect.try(() => startDashboard(runs)).pipe(Effect.catch((e) => logError('START', e)));
  }
  let first = true;
  yield* Effect.gen(function* () {
    yield* poll(first).pipe(Effect.catch((e) => logError('POLL', e)));
    first = false;
    yield* Effect.sleep(pollIntervalMs);
  }).pipe(Effect.forever);
});

const config = AppConfig.layer;
const live = Layer.mergeAll(State.layer, Prompts.layer, AgentQueue.layer, AgentRuns.layer).pipe(
  Layer.provideMerge(config),
  Layer.provideMerge(NodeServices.layer),
);

NodeRuntime.runMain(program.pipe(Effect.scoped, Effect.provide(live)));

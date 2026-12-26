import { Effect, Schema } from 'effect';
import { AppConfig } from '../config/config.ts';
import { runClaude } from './claude.ts';
import { runOpencode } from './opencode.ts';
import { AgentQueue } from './queue.ts';
import { AgentRuns, classify } from './runs.ts';
import type { AgentOptions } from './types.ts';

export { AgentError } from './types.ts';
export type { AgentOptions, AgentResult, Usage } from './types.ts';

/**
 * Run an agent with the configured service (`claude`, `opencode` or `llamacpp`) and return its
 * schema-validated output. Interrupting the effect kills the process. Serial services hold the
 * agent queue's single permit, so processes run after each other. A `label` on the options makes
 * the process's logs visible: every output line is tee'd to a log file and the agent dashboard
 * (when enabled); without it nothing is captured, as before.
 */
export const runAgent = <S extends Schema.Top>(opts: AgentOptions<S>) =>
  Effect.gen(function* () {
    const config = yield* AppConfig;
    const queue = yield* AgentQueue;
    const runs = yield* AgentRuns;
    const live = opts.label ? runs.begin(opts.label) : undefined;
    const tapped: AgentOptions<S> = live ? { ...opts, onLine: (stream, line) => live.line(stream, line) } : opts;
    const agent = config.service === 'claude' ? runClaude(tapped, config) : runOpencode(tapped, config);
    return yield* queue.slot
      .withPermits(1)(agent)
      .pipe(Effect.onExit((exit) => Effect.sync(() => live?.end(classify(exit)))));
  });

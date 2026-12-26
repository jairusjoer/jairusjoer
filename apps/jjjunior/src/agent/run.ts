import { Effect, Schema } from 'effect';
import { AppConfig } from '../config/config.ts';
import { runClaude } from './claude.ts';
import { runOpencode } from './opencode.ts';
import { AgentQueue } from './queue.ts';
import type { AgentOptions } from './types.ts';

export { AgentError } from './types.ts';
export type { AgentOptions, AgentResult, Usage } from './types.ts';

/**
 * Run an agent with the configured service (`claude`, `opencode` or `llamacpp`) and return its
 * schema-validated output. Interrupting the effect kills the process. Serial services hold the
 * agent queue's single permit, so processes run after each other.
 */
export const runAgent = <S extends Schema.Top>(opts: AgentOptions<S>) =>
  Effect.gen(function* () {
    const config = yield* AppConfig;
    const queue = yield* AgentQueue;
    const agent = config.service === 'claude' ? runClaude(opts, config) : runOpencode(opts, config);
    return yield* queue.slot.withPermits(1)(agent);
  });

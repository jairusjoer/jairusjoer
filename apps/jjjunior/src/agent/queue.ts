import { Context, Effect, Layer, Semaphore } from 'effect';
import { AppConfig } from '../config/config.ts';

/**
 * Gates agent CLI processes. With `SERIAL_AGENTS` it holds a single permit, so processes run
 * after each other — needed when the backend (a llama.cpp server) serves one model instance at
 * a time. Runs still overlap for everything else (git, GitLab, CI waits), only the agent
 * process itself holds a permit. Without it every run may hold a permit at once, which changes
 * nothing, so no run ever waits for another.
 */
export class AgentQueue extends Context.Service<AgentQueue, { readonly slot: Semaphore.Semaphore }>()(
  'jjjunior/AgentQueue',
) {
  static readonly layer = Layer.effect(
    AgentQueue,
    Effect.gen(function* () {
      const { serialAgents } = yield* AppConfig;
      return { slot: yield* Semaphore.make(serialAgents ? 1 : Number.MAX_SAFE_INTEGER) };
    }),
  );
}

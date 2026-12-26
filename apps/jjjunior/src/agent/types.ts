import { Schema } from 'effect';
import type { LineSink } from '../lib/exec.ts';
import type { RunLabel } from './runs.ts';

export class AgentError extends Schema.TaggedError<AgentError>()('AgentError', { message: Schema.String }) {}

export type Usage = {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  costUsd: number;
  durationMs: number;
  turns: number;
};

export type AgentOptions<S extends Schema.Top> = {
  cwd: string;
  prompt: string;
  schema: S;
  systemPrompt: string;
  resume?: string;
  readOnly?: boolean;
  /** Attributes the process logs to a board issue and loop step; unset = no log capture. */
  label?: RunLabel;
  /** Set by runAgent from the run registry; callers go through runAgent instead. */
  onLine?: LineSink;
};

export type AgentResult<S extends Schema.Top> = {
  sessionId: string;
  output: S['Type'];
  usage: Usage;
};

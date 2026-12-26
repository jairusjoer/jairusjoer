import { Schema } from 'effect';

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
};

export type AgentResult<S extends Schema.Top> = {
  sessionId: string;
  output: S['Type'];
  usage: Usage;
};

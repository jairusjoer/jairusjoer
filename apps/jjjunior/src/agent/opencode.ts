import { Effect, Schema } from 'effect';
import type { AppConfig } from '../config/config.ts';
import { run } from '../lib/exec.ts';
import { AgentError, type AgentOptions, type Usage } from './types.ts';

/** One line of the `opencode run --format json` stream. */
type Event = {
  type?: string;
  sessionID?: string;
  timestamp?: number;
  part?: {
    type?: string;
    text?: string;
    cost?: number;
    tokens?: {
      input?: number;
      output?: number;
      reasoning?: number;
      cache?: { read?: number; write?: number };
    };
  };
};

/** Parse the `--format json` stream into events; blank lines are ignored. */
export const parseEvents = (out: string): Event[] =>
  out
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => JSON.parse(line) as Event);

/** The assistant's text, accumulated from every `text` event in order. */
export const extractText = (events: Event[]): string =>
  events
    .filter((e) => e.type === 'text')
    .map((e) => e.part?.text ?? '')
    .join('');

/** Parse the final answer as JSON, falling back to the first balanced object in the text. */
export const extractJson = (text: string): unknown => {
  const trimmed = text.trim();
  try {
    return JSON.parse(trimmed);
  } catch {
    const start = trimmed.indexOf('{');
    const end = trimmed.lastIndexOf('}');
    if (start !== -1 && end > start) return JSON.parse(trimmed.slice(start, end + 1));
    throw new Error('no JSON object in agent output');
  }
};

/** Map opencode's final step_finish tokens to the shared Usage shape. */
export const parseUsage = (events: Event[]): Usage => {
  const finish = [...events].reverse().find((e) => e.type === 'step_finish');
  const tokens = finish?.part?.tokens ?? {};
  const timestamps = events.map((e) => e.timestamp).filter((t): t is number => typeof t === 'number');
  return {
    input: tokens.input ?? 0,
    output: tokens.output ?? 0,
    cacheRead: tokens.cache?.read ?? 0,
    cacheWrite: tokens.cache?.write ?? 0,
    costUsd: finish?.part?.cost ?? 0,
    durationMs: timestamps.length ? Math.max(...timestamps) - Math.min(...timestamps) : 0,
    turns: events.filter((e) => e.type === 'step_start').length,
  };
};

/** Combine the system prompt, task and the JSON-schema instruction into one message. */
export const buildPrompt = <S extends Schema.Top>(opts: AgentOptions<S>): string => {
  const schema = JSON.stringify(Schema.toJsonSchemaDocument(opts.schema).schema);
  // opencode has no `--append-system-prompt` or `--json-schema` flag, so the role and the
  // output contract are carried in the message itself.
  const readOnly = opts.readOnly
    ? '\nYou are in read-only mode: do not create, edit, or delete any files — only read files and report.'
    : '';
  return [
    opts.systemPrompt + readOnly,
    opts.prompt,
    '',
    `Return your final answer as a single JSON object that matches this schema. Output only the JSON object, with no markdown, no code fences, and no surrounding text:\n${schema}`,
  ].join('\n');
};

/** Parse an `opencode run --format json` stream into the schema-validated result. */
export const parseRun = <S extends Schema.Top>(out: string, opts: AgentOptions<S>) =>
  Effect.gen(function* () {
    let events: Event[];
    try {
      events = parseEvents(out);
    } catch {
      return yield* new AgentError({ message: `Agent printed invalid JSON: ${out.slice(0, 500)}` });
    }
    const text = extractText(events);
    let raw: unknown;
    try {
      raw = extractJson(text);
    } catch (e) {
      const message = e instanceof Error ? e.message : String(e);
      return yield* new AgentError({
        message: `Agent output does not match the schema: ${message} — ${text.slice(0, 500)}`,
      });
    }
    const output = yield* Schema.decodeUnknownEffect(opts.schema)(raw).pipe(
      Effect.mapError((e) => new AgentError({ message: `Agent output does not match the schema: ${e.message}` })),
    );
    return {
      sessionId: events.map((e) => e.sessionID).find(Boolean) ?? '',
      output,
      usage: parseUsage(events),
    };
  });

/** Run a headless OpenCode instance and return its schema-validated output. Interrupting kills it. */
export const runOpencode = <S extends Schema.Top>(opts: AgentOptions<S>, config: AppConfig['Service']) =>
  Effect.gen(function* () {
    const args = ['run', '--format', 'json'];
    if (config.model) args.push('--model', config.model);
    if (opts.resume) args.push('--session', opts.resume);
    if (config.permissionMode === 'auto') args.push('--auto');

    const out = yield* run('opencode', args, { cwd: opts.cwd, input: buildPrompt(opts), onLine: opts.onLine }).pipe(
      Effect.timeoutOrElse({
        duration: config.agentTimeoutMs,
        orElse: () =>
          Effect.fail(new AgentError({ message: `Agent timed out after ${config.agentTimeoutMs / 60_000} min` })),
      }),
    );
    return yield* parseRun(out, opts);
  });

import { closeSync, mkdirSync, openSync, writeSync } from 'node:fs';
import { join } from 'node:path';
import { Cause, Context, Effect, Exit, Layer } from 'effect';
import { AppConfig } from '../config/config.ts';

/** Which loop step spawned the process. */
export type RunPhase = 'implement' | 'review';
/** How a process ended; 'running' only while it is alive. */
export type RunStatus = 'running' | 'done' | 'failed' | 'timeout' | 'aborted';

/** Board issue and loop step a process is attributed to. */
export type RunLabel = { project: string; iid: number; phase: RunPhase; detail: string };

/** One run as stored; mutable, since lines and status accumulate in place. */
type Run = {
  id: number;
  label: RunLabel;
  file: string;
  startedAt: number;
  endedAt?: number;
  status: RunStatus;
  lines: string[];
  lastLine: string;
};

/** Immutable snapshot of a run, for display. */
export type RunView = {
  readonly id: number;
  readonly label: RunLabel;
  readonly file: string;
  readonly startedAt: number;
  readonly endedAt?: number;
  readonly status: RunStatus;
  /** Most recent output lines, capped; stderr lines carry an `[err] ` prefix. */
  readonly lines: readonly string[];
  readonly lastLine: string;
};

/** One live run: append-only line tap plus a status marker when it ends. */
export type RunHandle = {
  readonly view: RunView;
  line: (stream: 'out' | 'err', text: string) => void;
  end: (status: Exclude<RunStatus, 'running'>) => void;
};

/** Map how an agent effect ended to a run status. Exported for tests. */
export const classify = (exit: Exit.Exit<unknown, unknown>): Exclude<RunStatus, 'running'> => {
  if (Exit.isSuccess(exit)) return 'done';
  if (Cause.hasInterrupts(exit.cause)) return 'aborted';
  const error = Cause.squash(exit.cause);
  return error instanceof Error && /timed out/.test(error.message) ? 'timeout' : 'failed';
};

/** The registry's interface, factored out so `make` can build it without the Context machinery. */
export type AgentRunsService = {
  begin: (label: RunLabel) => RunHandle;
  /** Snapshots of every run, oldest first. */
  list: () => readonly RunView[];
  /** Register a change listener; returns its unsubscribe. */
  subscribe: (listener: () => void) => () => void;
  /** Notify listeners without a state change (used by the log sink). */
  ping: () => void;
};

export class AgentRuns extends Context.Service<AgentRuns, AgentRunsService>()('jjjunior/AgentRuns') {
  static readonly layer = Layer.effect(
    AgentRuns,
    Effect.gen(function* () {
      const { logsDir } = yield* AppConfig;
      return make(logsDir);
    }),
  );
}

/** Cap for the in-memory tail; the log file always has everything. */
const tail = 500;
const mins = (view: RunView) => `${(((view.endedAt ?? Date.now()) - view.startedAt) / 60_000).toFixed(1)} min`;
const stamp = () => new Date().toISOString().replaceAll(/[:.]/g, '-');

export const make = (logsDir: string): AgentRunsService => {
  let seq = 0;
  const runs: Run[] = [];
  const listeners = new Set<() => void>();
  const fds = new Map<number, number>();
  const ping = () => listeners.forEach((l) => l());

  return {
    begin: (label) => {
      const id = seq++;
      const dir = join(logsDir, label.project);
      const file = join(
        dir,
        `${label.iid}-${label.phase}-${label.detail.replaceAll(/\s+/g, '-').replaceAll(/\//g, '_')}-${stamp()}.log`,
      );
      mkdirSync(dir, { recursive: true });
      fds.set(id, openSync(file, 'a'));
      const view: Run = { id, label, file, startedAt: Date.now(), status: 'running', lines: [], lastLine: '' };
      runs.push(view);
      ping();
      return {
        view,
        line: (stream, text) => {
          const line = stream === 'err' ? `[err] ${text}` : text;
          if (view.lines.length >= tail) view.lines.splice(0, view.lines.length - tail + 1);
          view.lines.push(line);
          if (text.trim()) view.lastLine = line;
          writeSync(fds.get(id)!, `${line}\n`);
          ping();
        },
        end: (status) => {
          if (view.status !== 'running') return;
          view.status = status;
          view.endedAt = Date.now();
          const fd = fds.get(id);
          if (fd !== undefined) {
            try {
              writeSync(fd, `[run ${status} after ${mins(view)}]\n`);
              closeSync(fd);
            } catch {
              // File handle already gone; the run's status is recorded regardless.
            }
            fds.delete(id);
          }
          ping();
        },
      };
    },
    list: () => runs.map((r) => ({ ...r, lines: [...r.lines] })),
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    ping,
  };
};

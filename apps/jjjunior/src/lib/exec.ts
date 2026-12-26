import { Effect, Schema, Stream } from 'effect';
import { ChildProcess, ChildProcessSpawner } from 'effect/process';

export class ExecError extends Schema.TaggedError<ExecError>()('ExecError', { message: Schema.String }) {}

/** Receives complete lines as they arrive; the first argument names the stream they came from. */
export type LineSink = (stream: 'out' | 'err', line: string) => void;

/**
 * Feed raw output chunks to a sink line by line as they arrive, buffering partial lines; `flush`
 * emits the trailing partial (if any) so the sink ends up with the complete output. Decoding is
 * streaming, so chunks may split multi-byte characters or lines anywhere.
 */
export const lineFeeder = (sink: (line: string) => void) => {
  const decoder = new TextDecoder();
  let rest = '';
  return {
    push: (chunk: Uint8Array) => {
      rest += decoder.decode(chunk, { stream: true });
      const parts = rest.split('\n');
      rest = parts.pop() ?? '';
      for (const line of parts) sink(line.replace(/\r$/, ''));
    },
    flush: () => {
      rest += decoder.decode();
      if (rest) sink(rest.replace(/\r$/, ''));
      rest = '';
    },
  };
};

/** Collect a stream into a string, handing every raw chunk to the feeder before that. */
const collect = <E>(stream: Stream.Stream<Uint8Array, E>, feed?: (chunk: Uint8Array) => void) =>
  stream.pipe(
    Stream.map((chunk) => {
      feed?.(chunk);
      return chunk;
    }),
    Stream.decodeText(),
    Stream.mkString,
  );

/** Run a command and return stdout; fails with stderr on a non-zero exit. Interrupting kills the process. */
export const run = (
  cmd: string,
  args: string[],
  opts: { cwd?: string; input?: string; env?: Record<string, string>; onLine?: LineSink } = {},
) =>
  Effect.gen(function* () {
    const spawner = yield* ChildProcessSpawner.ChildProcessSpawner;
    const outFeed = opts.onLine ? lineFeeder((line) => opts.onLine!('out', line)) : undefined;
    const errFeed = opts.onLine ? lineFeeder((line) => opts.onLine!('err', line)) : undefined;
    const handle = yield* spawner.spawn(
      ChildProcess.make(cmd, args, {
        cwd: opts.cwd,
        stdin: opts.input === undefined ? 'ignore' : Stream.make(new TextEncoder().encode(opts.input)),
        env: opts.env,
        extendEnv: true,
      }),
    );
    const [out, err, code] = yield* Effect.all(
      [collect(handle.stdout, outFeed?.push), collect(handle.stderr, errFeed?.push), handle.exitCode],
      { concurrency: 'unbounded' },
    );
    outFeed?.flush();
    errFeed?.flush();
    return [out, err, code] as const;
  }).pipe(
    Effect.scoped,
    Effect.mapError((e) => new ExecError({ message: `${cmd} ${args[0]}: ${e.message}` })),
    Effect.flatMap(([out, err, code]) =>
      code === 0
        ? Effect.succeed(out)
        : Effect.fail(
            new ExecError({ message: `${cmd} ${args[0]} exited ${code}: ${err.trim() || out.trim()}`.slice(0, 2000) }),
          ),
    ),
  );

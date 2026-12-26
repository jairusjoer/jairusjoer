import { Effect, Schema } from 'effect';
import { AppConfig } from '../config/config.ts';
import { run } from '../lib/exec.ts';

export class GitlabError extends Schema.TaggedError<GitlabError>()('GitlabError', { message: Schema.String }) {}

/** `https://gitlab.example.com/` → `gitlab.example.com`, for glab's `--hostname`. */
const hostname = (url: string) => {
  try {
    return new URL(url).hostname;
  } catch {
    // Allow a bare host without a scheme.
    let host = url.replace(/^https?:\/\//, '');
    while (host.endsWith('/')) host = host.slice(0, -1);
    return host;
  }
};

const glab = <T>(args: string[], body?: object) =>
  Effect.gen(function* () {
    const { gitlabUrl } = yield* AppConfig;
    return yield* run('glab', ['api', '--hostname', hostname(gitlabUrl), ...args, ...(body ? ['--input', '-'] : [])], {
      input: body ? JSON.stringify(body) : undefined,
    }).pipe(
      Effect.flatMap((out) =>
        Effect.try({
          try: () => (out.trim() ? JSON.parse(out) : undefined) as T,
          catch: (e) => new GitlabError({ message: `Invalid JSON from glab: ${String(e)}` }),
        }),
      ),
    );
  });

export const rest = <T>(method: string, path: string, body?: object) =>
  glab<T>(['-X', method, path, ...(method === 'GET' ? ['--paginate'] : [])], body);

export const graphql = <T>(query: string, variables: object = {}) =>
  glab<{ data: T; errors?: { message: string }[] }>(['graphql', '-X', 'POST'], { query, variables }).pipe(
    Effect.flatMap((res) =>
      res.errors?.length
        ? Effect.fail(new GitlabError({ message: `GraphQL: ${res.errors.map((e) => e.message).join('; ')}` }))
        : Effect.succeed(res.data),
    ),
  );

export const enc = encodeURIComponent;

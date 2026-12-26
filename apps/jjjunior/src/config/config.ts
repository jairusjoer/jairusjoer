import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Config, Context, Effect, Layer, Option, Schema } from 'effect';

/** Monorepo root; clones and worktrees live there (gitignored). */
const root = fileURLToPath(new URL('../../../../', import.meta.url));

/** A directory location: absolute paths pass through; relative ones resolve against the monorepo root. */
const dir = (name: string, fallback: string) =>
  Config.String(name).pipe(
    Config.withDefault(fallback),
    Effect.map((value) => resolve(root, value)),
  );

const count = (name: string, fallback: number) =>
  Config.schema(Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 10_000 })), name).pipe(
    Config.withDefault(fallback),
  );

type Service = 'claude' | 'opencode' | 'llamacpp';

const serviceNames: Record<Service, string> = {
  claude: 'Claude Code',
  opencode: 'OpenCode',
  llamacpp: 'OpenCode (llama.cpp)',
};

/** The model depends on the service; opencode falls back to its own default when unset. */
const resolveModel = (service: Service) =>
  Effect.gen(function* () {
    if (service === 'claude') {
      return yield* Config.String('CLAUDE_MODEL').pipe(Config.withDefault('claude-sonnet-5-5'));
    }
    const raw = yield* Config.String('OPENCODE_MODEL').pipe(Config.withDefault(''));
    if (service === 'opencode') return raw;
    // llamacpp needs a model, because opencode's own default would be a cloud model.
    if (!raw) throw new Error('OPENCODE_MODEL is required with the llamacpp service (e.g. "llamacpp/qwen3.6-35b")');
    // A bare alias addresses the `llamacpp` provider of the OpenCode config.
    return raw.startsWith('llamacpp/') ? raw : `llamacpp/${raw}`;
  });

/** `auto` follows the terminal (on for TTYs, off in CI); `true`/`false` force it. Exported for tests. */
export const resolveTui = (raw: string, isTTY: boolean, ci: string | undefined) =>
  raw === 'auto' ? isTTY && ci === undefined : raw === 'true';

const settings = Effect.gen(function* () {
  const service = yield* Config.schema(Schema.Literals(['claude', 'opencode', 'llamacpp']), 'AGENT_SERVICE').pipe(
    Config.withDefault('claude'),
  );
  // The dashboard is a terminal feature like Nx's TUI: on unless piped or CI, forceable either
  // way. Raw-mode keyboard input needs BOTH streams to be a terminal, not just stdout.
  const tuiRaw = yield* Config.String('AGENT_TUI').pipe(Config.withDefault('auto'));
  if (!['auto', 'true', 'false'].includes(tuiRaw)) {
    throw new Error(`AGENT_TUI must be "auto", "true" or "false" (got "${tuiRaw}")`);
  }
  const tui = resolveTui(tuiRaw, Boolean(process.stdout.isTTY && process.stdin.isTTY), process.env.CI);
  const permissionMode = yield* Config.String('PERMISSION_MODE').pipe(Config.withDefault('auto'));
  // OpenCode has no plan or manual mode; anything but auto would hang headless runs.
  if (service !== 'claude' && permissionMode !== 'auto') {
    throw new Error(`PERMISSION_MODE must be "auto" with the ${service} service (got "${permissionMode}")`);
  }
  // A llama.cpp backend serves a single model instance, so its agent processes run after each other;
  // SERIAL_AGENTS overrides that default for any service.
  const serialAgents = yield* Config.option(Config.Boolean('SERIAL_AGENTS')).pipe(
    Effect.map(Option.getOrElse(() => service === 'llamacpp')),
  );
  // In-place mode: JJJunior works directly in this existing checkout instead of its own clones.
  const projectDir = yield* Config.option(Config.String('PROJECT_DIR')).pipe(Effect.map(Option.getOrNull));
  const maxParallel = yield* count('MAX_PARALLEL', 2);
  if (projectDir !== null && maxParallel > 1) {
    throw new Error('PROJECT_DIR requires MAX_PARALLEL=1: one working directory hosts one issue at a time');
  }
  return {
    group: yield* Config.String('GITLAB_GROUP'),
    assignee: yield* Config.String('ASSIGNEE'),
    /** Agent CLI that runs the agents (`claude`, `opencode` or `llamacpp`); `model` is resolved per service. */
    service,
    /** Human-readable name of the active service, used in board comments. */
    serviceName: serviceNames[service],
    model: yield* resolveModel(service),
    /** GitLab server the board lives on; defaults to gitlab.com, set for self-hosted instances. */
    gitlabUrl: yield* Config.String('GITLAB_URL').pipe(Config.withDefault('https://gitlab.com')),
    /** Whether git verifies TLS certificates for clone/push against the GitLab server. */
    gitSslVerify: yield* Config.Boolean('GIT_SSL_VERIFY').pipe(Config.withDefault(true)),
    /** Opt-in label; only issues carrying it are touched. Empty = every assigned issue. */
    triggerLabel: yield* Config.String('TRIGGER_LABEL').pipe(Config.withDefault('claude')),
    currentIterationOnly: yield* Config.Boolean('CURRENT_ITERATION_ONLY').pipe(Config.withDefault(true)),
    /** Board lists are work item statuses. */
    status: {
      todo: yield* Config.String('STATUS_TODO').pipe(Config.withDefault('To do')),
      doing: yield* Config.String('STATUS_DOING').pipe(Config.withDefault('In progress')),
      review: yield* Config.String('STATUS_REVIEW').pipe(Config.withDefault('In Review')),
    },
    promptsDir: yield* Config.String('PROMPTS_DIR').pipe(
      Config.withDefault(fileURLToPath(new URL('../../prompts', import.meta.url))),
    ),
    statsFile: yield* Config.String('STATS_FILE').pipe(
      Config.withDefault(fileURLToPath(new URL('../../stats.jsonl', import.meta.url))),
    ),
    /** Directory for agent process logs; one file per spawned agent CLI. */
    logsDir: yield* dir('LOGS_DIR', 'logs'),
    /** Interactive agent dashboard; `auto` means on for terminals, off in CI or piped output. */
    tui,
    pollIntervalMs: 60_000,
    /** Clone and worktree locations; REPOS_DIR / WORKTREES_DIR relocate them. */
    reposDir: yield* dir('REPOS_DIR', 'repos'),
    worktreesDir: yield* dir('WORKTREES_DIR', 'worktrees'),
    /** Existing checkout JJJunior works in directly (PROJECT_DIR); null = manage its own clones. */
    projectDir,
    /** Board lists are work item statuses (`status`) or labels (`label`); issues move between them. */
    boardLists: yield* Config.schema(Schema.Literals(['status', 'label']), 'BOARD_LISTS').pipe(
      Config.withDefault('status'),
    ),
    maxRounds: yield* count('MAX_ROUNDS', 3),
    maxParallel,
    /** When true, agent CLI processes run one after another instead of concurrently. */
    serialAgents,
    /** How long to wait for CI on a pushed commit. */
    pipelineTimeoutMs: 30 * 60_000,
    agentTimeoutMs: (yield* count('AGENT_TIMEOUT_MIN', 60)) * 60_000,
    permissionMode,
  };
});

export class AppConfig extends Context.Service<AppConfig, Effect.Success<typeof settings>>()('jjjunior/AppConfig') {
  static readonly layer = Layer.effect(AppConfig, settings);
}

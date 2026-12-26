import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ConfigProvider, Effect } from 'effect';
import { AppConfig, resolveTui } from '../src/config/config.ts';

const load = (env: Record<string, string>) =>
  Effect.runPromise(
    Effect.gen(function* () {
      return yield* AppConfig;
    }).pipe(Effect.provide(AppConfig.layer), Effect.provide(ConfigProvider.layer(ConfigProvider.fromEnv({ env })))),
  );

test('defaults apply when optional vars are unset', async () => {
  const c = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' });
  assert.equal(c.maxRounds, 3);
  assert.equal(c.triggerLabel, 'claude');
  assert.equal(c.status.review, 'In Review');
  assert.equal(c.agentTimeoutMs, 60 * 60_000);
  assert.equal(c.service, 'claude');
  assert.equal(c.serviceName, 'Claude Code');
  assert.equal(c.model, 'claude-sonnet-5-5');
  assert.equal(c.gitlabUrl, 'https://gitlab.com');
});

test('agent service is selectable and the model follows it', async () => {
  const claude = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    AGENT_SERVICE: 'claude',
    CLAUDE_MODEL: 'claude-opus-5-0',
  });
  assert.equal(claude.service, 'claude');
  assert.equal(claude.model, 'claude-opus-5-0');
  const opencode = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    AGENT_SERVICE: 'opencode',
    OPENCODE_MODEL: 'llamacpp/ternary-bonsai-2.5-27b',
  });
  assert.equal(opencode.service, 'opencode');
  assert.equal(opencode.serviceName, 'OpenCode');
  assert.equal(opencode.model, 'llamacpp/ternary-bonsai-2.5-27b');
  const opencodeDefault = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'opencode' });
  assert.equal(opencodeDefault.model, '');
});

test('llamacpp service runs opencode with a normalized llamacpp model', async () => {
  const bare = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    AGENT_SERVICE: 'llamacpp',
    OPENCODE_MODEL: 'ternary-bonsai-2.5-27b',
  });
  assert.equal(bare.service, 'llamacpp');
  assert.equal(bare.serviceName, 'OpenCode (llama.cpp)');
  assert.equal(bare.model, 'llamacpp/ternary-bonsai-2.5-27b');
  const prefixed = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    AGENT_SERVICE: 'llamacpp',
    OPENCODE_MODEL: 'llamacpp/qwen3.6-35b',
  });
  assert.equal(prefixed.model, 'llamacpp/qwen3.6-35b');
});

test('llamacpp service requires a model', async () => {
  await assert.rejects(
    load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'llamacpp' }),
    /OPENCODE_MODEL is required/,
  );
});

test('gitlab url defaults and accepts self-hosted servers', async () => {
  const c = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', GITLAB_URL: 'https://gitlab.example.com' });
  assert.equal(c.gitlabUrl, 'https://gitlab.example.com');
});

test('agent service is validated', async () => {
  await assert.rejects(load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'copilot' }), /AGENT_SERVICE/);
});

test('opencode requires permission mode auto', async () => {
  await assert.rejects(
    load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'opencode', PERMISSION_MODE: 'plan' }),
    /PERMISSION_MODE must be "auto"/,
  );
});

test('llamacpp requires permission mode auto too', async () => {
  await assert.rejects(
    load({
      GITLAB_GROUP: 'g',
      ASSIGNEE: 'me',
      AGENT_SERVICE: 'llamacpp',
      OPENCODE_MODEL: 'm',
      PERMISSION_MODE: 'plan',
    }),
    /PERMISSION_MODE must be "auto" with the llamacpp service/,
  );
});

test('agents run serially by default only for the llamacpp service', async () => {
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' })).serialAgents, false);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'opencode' })).serialAgents, false);
  assert.equal(
    (await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'llamacpp', OPENCODE_MODEL: 'm' })).serialAgents,
    true,
  );
});

test('SERIAL_AGENTS overrides the service default', async () => {
  const env = { GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_SERVICE: 'llamacpp', OPENCODE_MODEL: 'm' };
  assert.equal((await load({ ...env, SERIAL_AGENTS: 'false' })).serialAgents, false);
  assert.equal((await load({ ...env, SERIAL_AGENTS: 'true' })).serialAgents, true);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', SERIAL_AGENTS: 'true' })).serialAgents, true);
});

test('required vars are enforced', async () => {
  await assert.rejects(load({ ASSIGNEE: 'me' }), /GITLAB_GROUP/);
});

test('counts are validated', async () => {
  await assert.rejects(load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', MAX_ROUNDS: '0' }));
  await assert.rejects(load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', MAX_ROUNDS: '2.5' }));
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', MAX_ROUNDS: '4' })).maxRounds, 4);
});

test('board lists default to statuses and accept labels', async () => {
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' })).boardLists, 'status');
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', BOARD_LISTS: 'label' })).boardLists, 'label');
  await assert.rejects(load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', BOARD_LISTS: 'milestone' }));
});

test('git tls verification defaults to on and can be disabled', async () => {
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' })).gitSslVerify, true);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', GIT_SSL_VERIFY: 'false' })).gitSslVerify, false);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', GIT_SSL_VERIFY: 'true' })).gitSslVerify, true);
});

test('PROJECT_DIR enables in-place work and demands single flight', async () => {
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' })).projectDir, null);
  assert.equal(
    (await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', PROJECT_DIR: 'C:/src/depguard', MAX_PARALLEL: '1' })).projectDir,
    'C:/src/depguard',
  );
  await assert.rejects(
    load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', PROJECT_DIR: 'C:/src/depguard', MAX_PARALLEL: '2' }),
    /PROJECT_DIR requires MAX_PARALLEL=1/,
  );
});

test('clone and worktree locations can be relocated', async () => {
  const c = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' });
  assert.match(c.reposDir.replaceAll('\\', '/'), /jairusjoer\/repos$/);
  assert.match(c.worktreesDir.replaceAll('\\', '/'), /jairusjoer\/worktrees$/);
  const moved = await load({
    GITLAB_GROUP: 'g',
    ASSIGNEE: 'me',
    REPOS_DIR: 'D:/jj-data/repos',
    WORKTREES_DIR: 'store/worktrees',
  });
  assert.equal(moved.reposDir.replaceAll('\\', '/'), 'D:/jj-data/repos');
  assert.match(moved.worktreesDir.replaceAll('\\', '/'), /jairusjoer\/store\/worktrees$/);
});

test('agent logs live under LOGS_DIR and the dashboard follows AGENT_TUI', async () => {
  const c = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me' });
  assert.match(c.logsDir.replaceAll('\\', '/'), /jairusjoer\/logs$/);
  const moved = await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', LOGS_DIR: 'store/logs' });
  assert.match(moved.logsDir.replaceAll('\\', '/'), /jairusjoer\/store\/logs$/);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_TUI: 'true' })).tui, true);
  assert.equal((await load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_TUI: 'false' })).tui, false);
  // `auto` is resolved from the terminal, so only the forced values flow through config.
  assert.equal(resolveTui('auto', true, undefined), true);
  assert.equal(resolveTui('auto', false, undefined), false);
  assert.equal(resolveTui('auto', true, '1'), false);
  assert.equal(resolveTui('true', false, undefined), true);
  assert.equal(resolveTui('false', true, undefined), false);
  await assert.rejects(load({ GITLAB_GROUP: 'g', ASSIGNEE: 'me', AGENT_TUI: 'maybe' }), /AGENT_TUI/);
});

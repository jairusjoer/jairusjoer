import { readdirSync } from 'node:fs';
import { join } from 'node:path';
import { RuleConfigSeverity, type UserConfig } from '@commitlint/types';

const dirs = (path: string) =>
  readdirSync(join(import.meta.dirname, path), { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name);

export default {
  extends: ['@commitlint/config-conventional'],
  rules: {
    'scope-empty': [RuleConfigSeverity.Error, 'never'],
    'scope-enum': [RuleConfigSeverity.Error, 'always', ['repo', 'release', ...dirs('apps'), ...dirs('packages')]],
  },
} satisfies UserConfig;

import { readdirSync } from 'node:fs';
import { RuleConfigSeverity, type UserConfig } from '@commitlint/types';

const dirs = (path: string) =>
  readdirSync(path, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name);

export default {
  extends: ['@commitlint/config-conventional'],
  rules: {
    'scope-empty': [RuleConfigSeverity.Error, 'never'],
    'scope-enum': [RuleConfigSeverity.Error, 'always', ['repo', 'release', ...dirs('apps'), ...dirs('packages')]],
  },
} satisfies UserConfig;

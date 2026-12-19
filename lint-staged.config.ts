import { type Configuration } from 'lint-staged';

export default {
  '*': 'prettier --write --ignore-unknown',
  '*.{astro,css,js,json,jsx,md,mdx,mjs,ts,tsx}': 'eslint --fix --no-warn-ignored',
} satisfies Configuration;

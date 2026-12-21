import js from '@eslint/js';
import tseslint from 'typescript-eslint';
import globals from 'globals';

export default [
  {
    ignores: [
      'node_modules',
      '**/node_modules',
      'dist',
      '**/dist',
      '**/*.tsbuildinfo',
      '.worktrees',
    ],
  },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ['**/*.ts', '**/*.tsx'],
    languageOptions: {
      parser: tseslint.parser,
      parserOptions: {
        ecmaVersion: 'latest',
        sourceType: 'module',
      },
    },
  },
  {
    // Node scripts that record golden vectors for the Go port (api-go/**/gen_*.mjs).
    files: ['api-go/**/*.mjs'],
    languageOptions: { globals: globals.node },
  },
];

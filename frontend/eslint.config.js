import pluginVue from 'eslint-plugin-vue'
import { defineConfigWithVueTs, vueTsConfigs } from '@vue/eslint-config-typescript'
import skipFormatting from '@vue/eslint-config-prettier/skip-formatting'
import globals from 'globals'

// Catalog data, titles, tags and media must never be persisted in the
// browser: everything below writes to the client's disk.
const persistence =
  'Browser storage would persist cleartext on the client disk; keep data in memory.'

export default defineConfigWithVueTs(
  { ignores: ['node_modules', '../internal/web/dist'] },
  pluginVue.configs['flat/recommended'],
  vueTsConfigs.recommendedTypeChecked,
  {
    languageOptions: {
      globals: { ...globals.browser },
      parserOptions: {
        projectService: { allowDefaultProject: ['*.config.ts', '*.config.js'] },
        tsconfigRootDir: import.meta.dirname,
      },
    },
    rules: {
      'no-restricted-globals': [
        'error',
        { name: 'localStorage', message: persistence },
        { name: 'sessionStorage', message: persistence },
        { name: 'indexedDB', message: persistence },
        { name: 'caches', message: persistence },
      ],
      'no-restricted-properties': [
        'error',
        { property: 'localStorage', message: persistence },
        { property: 'sessionStorage', message: persistence },
        { property: 'indexedDB', message: persistence },
        { property: 'caches', message: persistence },
        {
          property: 'scrollRestoration',
          message: 'In manual mode, Vue Router saves visited paths in sessionStorage.',
        },
        {
          property: 'serviceWorker',
          message: 'Service workers persist caches on the client disk.',
        },
      ],
      'no-restricted-syntax': [
        'error',
        {
          selector: "Property[key.name='scrollBehavior']",
          message: 'With scrollBehavior, Vue Router saves visited paths in sessionStorage.',
        },
      ],
      'vue/multi-word-component-names': 'off',
      // Optional props are typed as possibly undefined, which is enough.
      'vue/require-default-prop': 'off',
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_' }],
    },
  },
  {
    files: ['*.config.{js,ts}'],
    languageOptions: { globals: { ...globals.node } },
  },
  skipFormatting,
)

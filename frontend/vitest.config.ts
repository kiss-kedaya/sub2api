import { defineConfig } from 'vitest/config'
import { resolve } from 'path'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'
import { searchForWorkspaceRoot } from 'vite'
import { nuxtUiOptions } from './nuxt-ui.config'

export default defineConfig({
  plugins: [
    vue(),
    // Same Nuxt UI theme options as vite.config.ts (shared module), so specs can mount U*
    // components and assert the real theme instead of a test-only copy. Disable icon
    // scanning during Vitest runs so each test invocation avoids scanning the whole repo.
    ui({
      ...nuxtUiOptions,
      icon: {
        ...nuxtUiOptions.icon,
        clientBundle: {
          ...nuxtUiOptions.icon.clientBundle,
          scan: false
        }
      }
    })
  ],
  resolve: {
    alias: {
      '@runtime/context': resolve(__dirname, 'src/runtime/context.ts'),
      '@': resolve(__dirname, 'src'),
      'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js'
    }
  },
  server: {
    fs: {
      allow: [searchForWorkspaceRoot(process.cwd()), resolve(__dirname, '..')],
    },
  },
  test: {
    globals: true,
    environment: 'jsdom',
    setupFiles: ['./src/__tests__/setup.ts'],
    include: ['src/**/*.{test,spec}.{js,ts,jsx,tsx}'],
    exclude: ['node_modules', 'dist'],
    coverage: {
      provider: 'v8',
      reporter: ['text', 'json', 'html'],
      include: ['src/**/*.{js,ts,vue}'],
      exclude: [
        'node_modules',
        'src/**/*.d.ts',
        'src/**/*.spec.ts',
        'src/**/*.test.ts',
        'src/main.ts'
      ],
      thresholds: {
        global: {
          statements: 80,
          branches: 80,
          functions: 80,
          lines: 80
        }
      }
    }
  }
})

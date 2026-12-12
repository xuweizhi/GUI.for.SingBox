import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'
import { build, defineConfig } from 'vite'

// https://vitejs.dev/config/
export default defineConfig(() => {
  return {
    base: './',
    plugins: [
      vue(),
      {
        name: 'taskworker-yaml',
        apply: 'build',
        async closeBundle() {
          await build({
            configFile: false,
            publicDir: false,
            build: {
              outDir: 'dist/taskworker',
              lib: {
                entry: fileURLToPath(
                  new URL('./node_modules/yaml/browser/index.js', import.meta.url),
                ),
                formats: ['es'],
                fileName: () => 'yaml.mjs',
              },
            },
          })
          const source = (path: string) => fileURLToPath(new URL('./src/' + path, import.meta.url))
          await build({
            configFile: false,
            publicDir: false,
            resolve: {
              alias: [
                { find: 'js-md5', replacement: source('worker/digest.ts') },
                { find: /^@\/(bridge|stores)$/, replacement: source('worker/noBrowser.ts') },
                { find: /^@\/utils$/, replacement: source('worker/imports.ts') },
                { find: '@', replacement: source('').replace(/\/$/, '') },
              ],
            },
            build: {
              outDir: 'dist/taskworker',
              emptyOutDir: false,
              rolldownOptions: { external: ['node:crypto'] },
              lib: {
                entry: source('worker/generation.ts'),
                formats: ['es'],
                fileName: () => 'generation.mjs',
              },
            },
          })
        },
      },
    ],
    server: {
      watch: {
        ignored: ['**/node_modules/**', '**/.git/**', '**/dist/**'],
      },
    },
    resolve: {
      extensions: ['.ts', '.js'],
      alias: {
        '@': fileURLToPath(new URL('./src', import.meta.url)),
        vue: 'vue/dist/vue.esm-bundler.js',
      },
    },
    build: {
      outDir: 'dist/webui',
      emptyOutDir: true,
      cssCodeSplit: false,
      chunkSizeWarningLimit: 4096, // 4MB
      rolldownOptions: {
        output: {
          strictExecutionOrder: true,
          codeSplitting: {
            groups: [
              { name: 'vue', test: /node_modules\/vue/ },
              { name: 'codemirror', test: /node_modules\/@codemirror/ },
              { name: 'prettier', test: /node_modules\/prettier/ },
              { name: 'vendor', test: /node_modules/ },
              { name: 'index' },
            ],
          },
        },
      },
    },
  }
})

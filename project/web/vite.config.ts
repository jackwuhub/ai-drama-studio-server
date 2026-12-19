import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig, loadEnv } from 'vite'

export default defineConfig(({ mode }) => ({
  plugins: [vue()],
  // Browser calls stay same-origin. In development forward only API requests
  // to the Go server (HTTP_ADDR defaults to 127.0.0.1:8080).
  server: {
    proxy: {
      '/api/v1': {
        target: loadEnv(mode, process.cwd(), 'VITE_').VITE_API_PROXY_TARGET || 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
      '^/v1(?:beta)?/': {
        target: loadEnv(mode, process.cwd(), 'VITE_').VITE_API_PROXY_TARGET || 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
      '/model-test-fixtures/': {
        target: loadEnv(mode, process.cwd(), 'VITE_').VITE_API_PROXY_TARGET || 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
    },
  },
  build: {
    rollupOptions: {
      input: {
        user: fileURLToPath(new URL('./index.html', import.meta.url)),
        admin: fileURLToPath(new URL('./admin/index.html', import.meta.url)),
        playground: fileURLToPath(new URL('./api-playground/index.html', import.meta.url)),
      },
    },
  },
}))

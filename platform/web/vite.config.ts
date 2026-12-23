import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The SPA is served from the same origin as the API, so no CORS or proxy is needed in
// production. In dev, /api and /healthz proxy to the Go server.
export default defineConfig({
  plugins: [react()],
  build: { outDir: 'dist', sourcemap: false },
  server: {
    port: 5173,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true },
      '/healthz': 'http://127.0.0.1:8080',
      '/readyz': 'http://127.0.0.1:8080',
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test-setup.ts'],
    // Playwright owns ./e2e; Vitest must not try to run those browser specs.
    include: ['src/**/*.{test,spec}.{ts,tsx}'],
  },
})

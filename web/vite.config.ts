import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

// In dev, the Go server on :8080 answers the API and sign in. It checks the Origin of writes,
// so the proxy sends its own.
const target = 'http://localhost:8080';
const proxy = { target, changeOrigin: true, headers: { origin: target } };

export default defineConfig({
  plugins: [vue()],
  server: { proxy: { '/api': proxy, '/auth': proxy } },
  build: { emptyOutDir: true },
});

import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// In production the Go binary (api-go, LEARN_WEB_DIR) serves dist/ and the API
// on one origin. `npm run dev` proxies the server-side paths to a local API.
const api = process.env.LEARN_API_URL ?? 'http://127.0.0.1:3001';

export default defineConfig({
  plugins: [react()],
  build: { outDir: 'dist', assetsDir: 'assets', sourcemap: false },
  server: {
    port: 3000,
    proxy: Object.fromEntries(
      ['/api', '/auth/sso', '/avatars', '/invite/', '/settings/account/export'].map((p) => [p, api]),
    ),
  },
});

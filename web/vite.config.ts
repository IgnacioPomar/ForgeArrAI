import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// Ports come from the environment (.devcontainer/.env): SERVER_WEB_PORT for
// this dev server, SERVER_API_PORT for the Go API it proxies /api to.
// `npm run build` produces web/dist, which the server serves on /.
const webPort = Number(process.env.SERVER_WEB_PORT ?? 5173)
const apiPort = process.env.SERVER_API_PORT ?? '8080'

export default defineConfig({
  plugins: [vue()],
  server: {
    host: true,
    port: webPort,
    strictPort: true,
    proxy: {
      '/api': `http://localhost:${apiPort}`,
    },
  },
})

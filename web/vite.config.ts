import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// In development the API runs on :8080 (go run ./cmd/server); `npm run build`
// produces web/dist, which the server serves on /.
export default defineConfig({
  plugins: [vue()],
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://localhost:8080',
    },
  },
})

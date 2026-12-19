import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 开发时 npm run dev：/api 转给本机 8090 的网关
export default defineConfig({
  plugins: [react()],
  server: { proxy: { '/api': 'http://127.0.0.1:8090' } },
  build: { chunkSizeWarningLimit: 2500 },
})

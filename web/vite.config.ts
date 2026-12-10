import {defineConfig} from 'vite'
import vue from '@vitejs/plugin-vue'

const backend = process.env.MANGAGOPHER_BACKEND || 'http://127.0.0.1:18082'

export default defineConfig({
  plugins: [vue()],
  server: {
    host: '127.0.0.1',
    proxy: {
      '/api': backend,
      '/opds/': backend,
      '/koreader/': backend
    }
  }
})

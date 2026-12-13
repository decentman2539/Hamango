import {defineConfig} from 'vite'
import vue from '@vitejs/plugin-vue'
import {writeFileSync} from 'node:fs'
import {join} from 'node:path'
import {brotliCompressSync, gzipSync} from 'node:zlib'

const backend = process.env.MANGAGOPHER_BACKEND || 'http://127.0.0.1:18082'

export default defineConfig({
  plugins: [vue(), {
    name: 'precompress-assets',
    apply: 'build',
    enforce: 'post',
    // Vite resolves dynamic-import preload lists at the end of generateBundle.
    writeBundle({dir}, bundle) {
      if (!dir) throw new Error('Missing build directory')
      for (const asset of Object.values(bundle)) {
        if (!/\.(js|css)$/.test(asset.fileName)) continue
        const data = asset.type === 'chunk' ? asset.code : asset.source
        const file = join(dir, asset.fileName)
        writeFileSync(file+'.gz', gzipSync(data, {level:9}))
        writeFileSync(file+'.br', brotliCompressSync(data))
      }
    }
  }],
  server: {
    host: '127.0.0.1',
    proxy: {
      '/api': backend,
      '/opds/': backend,
      '/koreader/': backend
    }
  }
})

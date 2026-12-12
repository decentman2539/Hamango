import {defineConfig} from 'vite'
import vue from '@vitejs/plugin-vue'
import {brotliCompressSync, gzipSync} from 'node:zlib'

const backend = process.env.MANGAGOPHER_BACKEND || 'http://127.0.0.1:18082'

export default defineConfig({
  plugins: [vue(), {
    name: 'precompress-assets',
    apply: 'build',
    enforce: 'post',
    generateBundle(_, bundle) {
      for (const asset of Object.values(bundle)) {
        if (!/\.(js|css)$/.test(asset.fileName)) continue
        const data = asset.type === 'chunk' ? asset.code : asset.source
        this.emitFile({type:'asset', fileName:asset.fileName+'.gz', source:gzipSync(data, {level:9})})
        this.emitFile({type:'asset', fileName:asset.fileName+'.br', source:brotliCompressSync(data)})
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

import {defineConfig} from 'vite'
import vue from '@vitejs/plugin-vue'
import {writeFileSync} from 'node:fs'
import {join} from 'node:path'
import {fileURLToPath} from 'node:url'
import {brotliCompressSync, gzipSync} from 'node:zlib'

const backend = process.env.HAMANGO_BACKEND || 'http://127.0.0.1:18082'

export default defineConfig({
  build: {
    rollupOptions: {
      input: ['index.html','docs.html'].map(file => fileURLToPath(new URL(file, import.meta.url)))
    }
  },
  plugins: [vue(), {
    name: 'initial-appearance',
    // Both HTML entries need the user's override before the first paint.
    transformIndexHtml() {
      return [{tag:'script', injectTo:'head-prepend', children:`
        const root = document.documentElement
        const system = matchMedia('(prefers-color-scheme: dark)')
        const follow = () => root.toggleAttribute('data-system-dark', system.matches)
        follow()
        system.addEventListener('change', follow)
        try {
          const mode = localStorage.getItem('hamango.theme')
          if (mode === 'light' || mode === 'dark') root.dataset.theme = mode
        } catch {}
      `}]
    }
  }, {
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
      '/version': backend,
      '/api': {
        target: backend,
        bypass(req) {
          if (req.method === 'GET' && req.url?.split('?',1)[0] === '/api/docs') return '/docs.html'
        }
      },
      '/opds/': backend,
      '/koreader/': backend
    }
  }
})

import {onUnmounted, ref} from 'vue'
import {message} from './library'

// Both modes use the document: promoting F to session mode must not stack
// fullscreen elements or leave a detached reader underneath the book shelf.
export const fullscreenMode = ref<'reader' | 'session' | null>(null)

export async function enterFullscreen(mode: 'reader' | 'session') {
  fullscreenMode.value = mode
  if (document.fullscreenElement === document.documentElement) return
  try {
    await document.documentElement.requestFullscreen()
    // Focus or the reader may have gone away while the browser was entering.
    if (!fullscreenMode.value) exitFullscreen()
  } catch {
    fullscreenMode.value = null
    message.value = '当前浏览器无法切换全屏'
  }
}

export function exitFullscreen() {
  fullscreenMode.value = null
  if (document.fullscreenElement === document.documentElement) {
    document.exitFullscreen().catch(() => {
      if (document.fullscreenElement) message.value = '请使用浏览器退出全屏'
    })
  }
}

export function useFullscreenSession() {
  const events = new AbortController()
  const {signal} = events
  function endSession() {
    if (fullscreenMode.value === 'session') exitFullscreen()
  }
  document.addEventListener('fullscreenchange', () => {
    if (document.fullscreenElement !== document.documentElement) fullscreenMode.value = null
  }, {signal})
  window.addEventListener('blur', endSession, {signal})
  window.addEventListener('pagehide', endSession, {signal})
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) endSession()
  }, {signal})
  onUnmounted(() => {
    events.abort()
    exitFullscreen()
  })
}

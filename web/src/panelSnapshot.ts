import {ref, shallowRef, watch} from 'vue'
import {accountError, connectionError} from './session'

// Poll only the open panel in a visible tab. Stop any outstanding read
// before saving so a delayed response can't revert the new configuration.
export function usePanelSnapshot<T>(active:()=>boolean, read:(signal:AbortSignal)=>Promise<T>) {
  const snapshot = shallowRef<T>()
  const loadError = ref('')
  const retry = ref(0)
  watch([active, retry], ([open], _, cleanup) => {
    if (!open) return
    const controller = new AbortController()
    const {signal} = controller
    let timer: ReturnType<typeof setTimeout> | undefined
    let fetching = false
    async function refresh() {
      clearTimeout(timer)
      if (document.hidden || fetching || signal.aborted) return
      fetching = true
      try {
        const next = await read(signal)
        if (signal.aborted) return
        snapshot.value = next
        loadError.value = ''
      } catch (cause) {
        if (signal.aborted) return
        const message = cause instanceof Response ? await accountError(cause) : connectionError
        if (signal.aborted) return
        loadError.value = message
        if (cause instanceof Response && (cause.status === 401 || cause.status === 403)) snapshot.value = undefined
      } finally {
        fetching = false
        if (!signal.aborted && !document.hidden && snapshot.value) timer = setTimeout(refresh, 5000)
      }
    }
    document.addEventListener('visibilitychange', refresh)
    cleanup(() => {
      controller.abort()
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
    })
    void refresh()
  }, {immediate:true})
  return {snapshot, loadError, retry}
}

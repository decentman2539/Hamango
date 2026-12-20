import {computed, nextTick, ref, watch, type Ref} from 'vue'
import {user} from './session'

type Point = {clientX:number; clientY:number}
const minZoom = 0.5, maxZoom = 4

function fingers(touches:TouchList) {
  const [a,b] = [touches[0],touches[1]]
  return {
    clientX:(a.clientX+b.clientX)/2, clientY:(a.clientY+b.clientY)/2,
    distance:Math.hypot(a.clientX-b.clientX,a.clientY-b.clientY)
  }
}

export function useReaderZoom(stage:Ref<HTMLElement|undefined>, book:Ref<string|undefined>,
  strip:Ref<boolean>, afterResize:()=>void) {
  const scale = ref(1)
  const percent = computed(() => Math.round(scale.value*100))
  const storageKey = computed(() => strip.value && user.value ? 'reader.stripZoom.'+user.value.id : '')
  let pinch: {center:Point; factor:number} | undefined

  watch([book,storageKey], ([,key]) => {
    pinch = undefined
    scale.value = 1
    if (!key) return
    try {
      const saved = Number(localStorage.getItem(key))
      if (saved >= minZoom && saved <= maxZoom) scale.value = saved
    } catch { /* Browser storage is optional. */ }
  }, {immediate:true})

  function remember() {
    const key = storageKey.value
    if (!key) return
    try {
      if (scale.value === 1) localStorage.removeItem(key)
      else localStorage.setItem(key,String(scale.value))
    } catch { /* Keep the current scale until the book closes. */ }
  }

  // Anchor a point on the actual page. The strip may be thousands of pages
  // tall, and its fixed gaps and end padding don't scale with the images.
  function resize(value:number, from:Point, to:Point = from) {
    const el = stage.value
    if (!el) return
    const next = Math.min(maxZoom,Math.max(minZoom,value))
    const hit = document.elementFromPoint(from.clientX,from.clientY)
    const pointed = hit && el.contains(hit) ? hit.closest('.strip-page, .page-surface img') : null
    const target = pointed ?? el.querySelector('.strip-page.current, .page-surface')
    if (!target) return
    const box = target.getBoundingClientRect()
    if (!box.width || !box.height) return
    const x = (from.clientX-box.left)/box.width
    const y = (from.clientY-box.top)/box.height
    scale.value = next
    void nextTick(() => {
      if (!target.isConnected || stage.value !== el) return
      const rect = target.getBoundingClientRect()
      el.scrollBy(rect.left + rect.width*x - to.clientX, rect.top + rect.height*y - to.clientY)
      afterResize()
    })
  }

  function wheel(event:WheelEvent) {
    if (event.altKey || event.shiftKey || !event.deltaY || !event.cancelable) return
    if (!(event.target as Element).closest('.strip-page, .page-surface') && !event.ctrlKey && !event.metaKey) return
    event.preventDefault()
    const unit = event.deltaMode === 1 ? 32 : event.deltaMode === 2 ? 120 : 1
    const delta = Math.min(200,Math.max(-200,event.deltaY*unit))
    resize(scale.value * Math.exp(-delta*0.0015),event)
    remember()
  }

  function startPinch(event:TouchEvent) {
    pinch = undefined
    if (event.touches.length !== 2) return
    const center = fingers(event.touches)
    if (center.distance > 0) pinch = {center, factor:scale.value/center.distance}
    if (event.cancelable) event.preventDefault()
  }
  function movePinch(event:TouchEvent) {
    if (!pinch || event.touches.length !== 2) return
    if (event.cancelable) event.preventDefault()
    const center = fingers(event.touches)
    resize(pinch.factor*center.distance,pinch.center,center)
    pinch.center = center
  }
  function endPinch() {
    if (pinch) remember()
    pinch = undefined
  }
  function reset() {
    const box = stage.value?.getBoundingClientRect()
    if (box) resize(1,{clientX:box.left+box.width/2,clientY:box.top+box.height/2})
    remember()
  }
  return {scale,percent,wheel,startPinch,movePinch,endPinch,reset}
}

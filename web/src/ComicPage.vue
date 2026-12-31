<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {computed, onBeforeUnmount, onMounted, ref, watch} from 'vue'
import {pageReady} from './diagnostics'
import {renderedImage} from './renderedImage'

const props = defineProps<{
  pages:number[]; count:number; url:(page:number, preload?:boolean)=>string; prefetch:boolean
  spread:boolean; pdf:boolean; direction:'ltr'|'rtl'|'vertical'; animate:boolean
}>()
const emit = defineEmits<{load:[]; error:[]}>()
const surface = ref<HTMLDivElement>()
const slow = ref(false)
let timer: number | undefined

function request(page:number, priority:'low'|'high') {
  const image = new Image()
  image.alt = page > 0 ? '第 '+page+' 页' : '跨页合成图'
  image.fetchPriority = priority
  image.draggable = false
  const url = props.url(page, priority === 'low')
  const started = performance.now()
  const controller = new AbortController()
  async function decode() {
    const src = props.pdf ? await renderedImage(url, controller.signal) : url
    try {
      controller.signal.throwIfAborted()
      image.src = src
      await image.decode()
    } finally {
      if (src !== url) URL.revokeObjectURL(src)
    }
  }
  const ready = decode().then(() => true, () => false).then(ok => ({ok, elapsed:performance.now()-started}))
  function cancel() {
    controller.abort()
    image.removeAttribute('src')
  }
  return {page, url, image, started, ready, cancel}
}

type Picture = ReturnType<typeof request>
const firstPage = computed(() => props.pages[0] || props.pages[1])
const frameKey = computed(() => props.pages.map(page => page ? props.url(page) : '').join('|'))
const direction = computed(() => props.direction === 'rtl' ? 'rtl' : 'ltr')
let displayed = 0
let pending: Picture[] = []
let speculative: Picture | undefined
let endTurn: (() => void) | undefined

function cancel() {
  window.clearTimeout(timer)
  for (const picture of pending) picture.cancel()
  pending = []
  slow.value = false
}

// Move the decoded nodes themselves. At most one outgoing frame survives,
// including when the next turn arrives during the animation.
function present(pictures: Picture[], page: number) {
  endTurn?.()
  const host = surface.value!
  const stage = host.parentElement!
  const old = host.firstElementChild as HTMLElement | null
  const frame = document.createElement('div')
  if (props.spread) {
    frame.className = props.pages.length === 2 ? 'spread two-slots' : 'spread'
    frame.dir = direction.value
    for (const number of props.pages) {
      const slot = document.createElement('div')
      slot.className = 'spread-slot'
      if (number) slot.append(pictures.find(p => p.page === number)!.image)
      frame.append(slot)
    }
  } else {
    frame.className = 'comic-frame'
    frame.append(pictures[0].image)
  }
  const delta = Math.sign(page - displayed)
  displayed = page
  const left = stage.scrollLeft, top = stage.scrollTop
  const enlarged = host.clientWidth > stage.clientWidth
  if (!old || !delta || enlarged || !props.animate || matchMedia('(prefers-reduced-motion: reduce)').matches) {
    host.replaceChildren(frame)
    // At high zoom a portrait's left letterbox can fill an entire screen.
    stage.scrollTo(enlarged ? (stage.scrollWidth-stage.clientWidth)/2 : 0, 0)
    return
  }
  stage.scrollTo(0,0)
  const x = props.direction === 'vertical' ? 0 : delta * host.clientWidth * (direction.value === 'rtl' ? -1 : 1)
  const y = props.direction === 'vertical' ? delta * host.clientHeight : 0
  const translate = (x:number, y:number) => 'translate3d('+x+'px,'+y+'px,0)'
  const timing = {duration:185, easing:'cubic-bezier(.22,.7,.22,1)'}
  old.inert = true
  old.setAttribute('aria-hidden','true')
  host.classList.add('turning')
  host.append(frame)
  const outgoing = old.animate({transform:[translate(-left,-top),translate(-x-left,-y-top)]},timing)
  const incoming = frame.animate({transform:[translate(x,y),translate(0,0)]},timing)
  endTurn = () => {
    incoming.onfinish = null
    outgoing.cancel()
    incoming.cancel()
    old.remove()
    host.classList.remove('turning')
    endTurn = undefined
  }
  incoming.onfinish = endTurn
}

async function show() {
  cancel()
  const key = frameKey.value
  const page = firstPage.value
  const previous = displayed
  const current = props.pages.filter(Boolean).map(number => {
    if (speculative?.url !== props.url(number)) return request(number, 'high')
    const picture = speculative
    speculative = undefined
    picture.image.fetchPriority = 'high'
    return picture
  })
  speculative?.cancel()
  speculative = undefined
  pending = current
  timer = window.setTimeout(() => { slow.value = true }, 400)
  try {
    await Promise.all(current.map(async picture => {
      const {ok,elapsed} = await picture.ready
      if (pending !== current) return
      pageReady(new URL(picture.url, location.origin).href,picture.started,elapsed,!ok)
      if (!ok) throw Error()
    }))
  } catch {
    if (pending === current) {
      cancel()
      emit('error')
    }
    return
  }
  if (pending !== current || key !== frameKey.value || !surface.value) return
  pending = []
  window.clearTimeout(timer)
  slow.value = false
  present(current, page)
  emit('load')
  const next = page > 0 ? page + (page < previous ? -1 : 1) : 0
  if (next >= 1 && next <= props.count && props.prefetch) speculative = request(next, 'low')
}

onMounted(show)
watch(frameKey, show)
watch(direction, dir => {
  endTurn?.()
  const frame = surface.value?.firstElementChild
  if (props.spread && frame instanceof HTMLElement) frame.dir = dir
})
watch(() => props.animate, () => endTurn?.())
watch(() => props.prefetch, enabled => {
  if (!enabled) {
    speculative?.cancel()
    speculative = undefined
  }
})
onBeforeUnmount(() => {
  cancel()
  speculative?.cancel()
  endTurn?.()
})
</script>

<template>
  <div ref="surface" class="page-surface"></div>
  <LoadingIndicator v-if="slow" immediate :label="firstPage > 0 ? '正在加载第 '+firstPage+' 页' : '正在加载跨页合成图'"/>
</template>

<style scoped>
.page-surface{height:calc(100% * var(--page-zoom));width:calc(100% * var(--page-zoom));margin-inline:auto;position:relative}
.page-surface.turning{overflow:clip}
.page-surface :deep([inert]){position:absolute;inset:0;pointer-events:none}
.page-surface :deep(img){vertical-align:top;user-select:none}
.page-surface :deep(.comic-frame){height:100%}
.scale-screen .page-surface :deep(.comic-frame img){width:100%;height:100%;object-fit:contain}
.scale-width .page-surface :deep(.comic-frame img){width:100%;height:auto}
.scale-original .page-surface :deep(img){max-width:none;zoom:var(--page-zoom)}
.scale-height .page-surface :deep(.comic-frame img){height:100%;width:auto;max-width:none}
.page-surface :deep(.spread){display:flex;justify-content:center;min-height:100%}
.page-surface :deep(.spread-slot){min-width:0;width:100%}
.page-surface :deep(.two-slots .spread-slot){width:50%}
.scale-screen .page-surface :deep(.spread){height:100%}
.scale-screen .page-surface :deep(.two-slots .spread-slot:first-child img),
.scale-screen .page-surface :deep(.two-slots[dir=rtl] .spread-slot:last-child img){object-position:right center}
.scale-screen .page-surface :deep(.two-slots .spread-slot:last-child img),
.scale-screen .page-surface :deep(.two-slots[dir=rtl] .spread-slot:first-child img){object-position:left center}
.scale-screen .page-surface :deep(.spread img){width:100%;height:100%;object-fit:contain}
.scale-width .page-surface :deep(.spread img){width:100%;height:auto}
.scale-original .page-surface :deep(.spread){width:max-content;min-width:100%}
.scale-original .page-surface :deep(.two-slots .spread-slot){width:auto;min-width:0;flex:1}
.scale-original .page-surface :deep(.two-slots .spread-slot:first-child){text-align:end}
.scale-original .page-surface :deep(.two-slots .spread-slot:last-child){text-align:start}
.scale-height .page-surface :deep(.spread){height:100%;width:max-content;min-width:100%}
.scale-height .page-surface :deep(.spread-slot img){height:100%;width:auto;max-width:none}
</style>

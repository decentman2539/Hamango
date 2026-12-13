<script setup lang="ts">
import {pageReady} from './diagnostics'
import {onBeforeUnmount, onMounted, ref, watch} from 'vue'

const props = defineProps<{page:number; count:number; url:(page:number)=>string; prefetch:boolean}>()
const emit = defineEmits<{load:[]; error:[]}>()
const frame = ref<HTMLDivElement>()
const slow = ref(false)
let timer: number | undefined

function request(page:number, priority:'low'|'high') {
  const image = new Image()
  image.alt = '第 '+page+' 页'
  image.fetchPriority = priority
  const url = props.url(page)
  const started = performance.now()
  image.src = url
  return {page, url, image, started, ready:image.decode().then(() => true, () => false)
    .then(ok => ({ok, elapsed:performance.now()-started}))}
}

// One pending image: promote the speculative request in place on a sequential turn.
let pending: ReturnType<typeof request> | undefined
function cancel() {
  window.clearTimeout(timer)
  pending?.image.removeAttribute('src')
  pending = undefined
  slow.value = false
}
async function show(page:number, previous:number) {
  if (pending?.url !== props.url(page)) {
    cancel()
    pending = request(page, 'high')
  }
  const current = pending
  current.image.fetchPriority = 'high'
  timer = window.setTimeout(() => { slow.value = true }, 400)
  const {ok:decoded,elapsed} = await current.ready
  if (pending !== current || props.url(props.page) !== current.url || !frame.value) return
  pageReady(current.image.src,current.started,elapsed,!decoded)
  pending = undefined
  window.clearTimeout(timer)
  slow.value = false
  if (!decoded) {
    emit('error')
    return
  }
  frame.value.replaceChildren(current.image)
  emit('load')
  const next = page + (page < previous ? -1 : 1)
  if (next >= 1 && next <= props.count && props.prefetch) {
    pending = request(next, 'low')
  }
}
onMounted(() => show(props.page, props.page))
watch([() => props.page, () => props.url(props.page)], ([page], [previous]) => show(page, previous))
watch(() => props.prefetch, enabled => {
  if (!enabled && pending && pending.page !== props.page) cancel()
})
onBeforeUnmount(cancel)
</script>

<template>
  <div ref="frame" class="comic-frame"></div>
  <span v-if="slow" role="status" class="comic-loading">正在加载第 {{page}} 页</span>
</template>

<style scoped>
.comic-frame{display:contents}
.comic-frame :deep(img){vertical-align:top}
.scale-screen .comic-frame :deep(img){width:100%;height:100%;object-fit:contain}
.scale-width .comic-frame :deep(img){width:100%;height:auto}
.scale-original .comic-frame :deep(img){max-width:none}
.comic-loading{position:absolute;top:50%;left:50%;transform:translate(-50%,-50%);pointer-events:none;background:#16181de8;color:white;padding:8px 14px;border-radius:8px}
</style>

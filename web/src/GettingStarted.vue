<script setup lang="ts">
import {computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch} from 'vue'
import {useRoute} from 'vue-router'
import {ArrowRight, Compass, X} from '@lucide/vue'
import {message} from './library'
import {stepsFor, type Tip} from './guideSteps'

const props = defineProps<{initial:string[]}>()
const sidebarOpen = defineModel<boolean>('sidebarOpen',{required:true})
const guidingReader = defineModel<boolean>('guidingReader',{required:true})
const route = useRoute()
const seen = ref(new Set(props.initial))
const page = computed(() => route.meta.guide === 'collections' && route.params.id ? '' : String(route.meta.guide ?? ''))
const section = computed(() => {
  if (seen.value.has('skip')) return ''
  if (page.value !== 'reader' && !seen.value.has('navigation')) return 'navigation'
  return seen.value.has(page.value) ? '' : page.value
})
const dialog = ref<HTMLDialogElement>()
const bubble = ref<HTMLElement>()
const frame = ref<HTMLElement>()
const steps = shallowRef<Tip[]>([])
const index = ref(0)
const tip = computed(() => steps.value[index.value])
const end = computed(() => index.value === steps.value.length-1)
let pending = Promise.resolve()
let disposed = false
onBeforeUnmount(() => { disposed = true; dialog.value?.close() })
function mark(step:string) {
  if (!step) return
  if (step === 'reset') seen.value.clear()
  else seen.value.add(step)
  pending = pending.then(async () => {
    if (disposed) return
    const response = await fetch('/api/me/guide', {method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify({step})})
    if (!response.ok) throw Error()
  }).catch(() => { if (!disposed) message.value = '引导进度未保存，刷新后可能再次显示' })
}
function next() {
  if (end.value) mark(section.value)
  else index.value++
}
defineExpose({restart:() => mark('reset')})

function anchor(selector:string) {
  const el = document.querySelector<HTMLElement>(selector)
  return el && el.offsetWidth && el.offsetHeight ? el : undefined
}
function position(target:HTMLElement) {
  const box = bubble.value, ring = frame.value
  if (!box || !ring || !dialog.value) return
  const w = dialog.value.clientWidth, h = dialog.value.clientHeight
  const bw = box.offsetWidth, bh = box.offsetHeight
  const rect = target.getBoundingClientRect()
  const left = Math.max(3,rect.left-5), right = Math.min(w-3,rect.right+5)
  const nav = target.closest('.sidebar-nav')?.getBoundingClientRect()
  const top = Math.max(3, nav?.top ?? 0, rect.top-5)
  const side = right+bw+30 <= w ? 'right' : left >= bw+30 ? 'left' : ''
  let bottom = Math.min(h-3, nav?.bottom ?? h, rect.bottom+5)
  // A long list of libraries can fill the sidebar. Leave room below the
  // highlighted rows for the explanation on phones.
  if (nav && !side && top < bh+30 && h-bottom < bh+30) {
    bottom = Math.max(top+1, h-bh-30)
    for (let row = target.querySelector('.nav-sub-row'); row; row = row.nextElementSibling) {
      const bounds = row.getBoundingClientRect()
      if (bounds.bottom > bottom) {
        if (bounds.top > top) bottom = bounds.top
        break
      }
    }
  }
  Object.assign(ring.style,{left:left+'px', top:top+'px', width:(right-left)+'px', height:(bottom-top)+'px'})
  const clamp = (n:number,max:number,pad=12) => Math.max(pad,Math.min(max-pad,n))
  const cx = (left+right)/2, cy = (top+bottom)/2
  let x = clamp(cx-bw/2,w-bw), y = clamp(cy-bh/2,h-bh)
  if (side && (section.value === 'navigation' || Math.max(h-bottom,top) < bh+30)) {
    x = side === 'right' ? right+18 : left-bw-18
    box.dataset.side = side
    box.style.setProperty('--arrow',clamp(cy-y,bh,18)+'px')
  } else {
    const below = h-bottom >= bh+30 || h-bottom >= top
    y = clamp(below ? bottom+18 : top-bh-18,h-bh)
    box.dataset.side = below ? 'bottom' : 'top'
    box.style.setProperty('--arrow',clamp(cx-x,bw,18)+'px')
  }
  box.style.left = x+'px'
  box.style.top = y+'px'
}

// Observe only the active page. Lazy routes and asynchronously loaded cards
// may not exist when the account snapshot arrives.
onMounted(() => watch([section,page], ([key], _, cleanup) => {
  steps.value = []
  index.value = 0
  if (!key) return
  const navigation = key === 'navigation'
  const desktop = matchMedia('(min-width:900px)')
  const wasOpen = sidebarOpen.value && desktop.matches
  const startY = window.scrollY
  const nav = document.querySelector('.sidebar-nav')
  const startNav = nav?.scrollTop ?? 0
  if (navigation) sidebarOpen.value = true
  if (key === 'reader') guidingReader.value = true
  const candidates = stepsFor(key)
  let raf = 0
  function collect() {
    if (navigation) sidebarOpen.value = true
    if (key === 'reader' && !document.querySelector('.reader-bottom')) return
    const visible = candidates.filter(([selector]) => anchor(selector))
    if (visible.length < 2) visible.length = 0
    const current = tip.value
    if (visible.length === steps.value.length && visible.every((s,i)=>s===steps.value[i])) {
      const el = current && anchor(current[0])
      if (el) position(el)
      return
    }
    steps.value = visible
    index.value = current && visible.includes(current) ? visible.indexOf(current) : 0
  }
  function schedule() {
    cancelAnimationFrame(raf)
    raf = requestAnimationFrame(collect)
  }
  const observer = new MutationObserver(schedule)
  observer.observe(document.querySelector('.app-shell')!, {subtree:true,childList:true,attributes:true,attributeFilter:['class']})
  window.addEventListener('resize',schedule)
  schedule()
  cleanup(() => {
    observer.disconnect()
    window.removeEventListener('resize',schedule)
    cancelAnimationFrame(raf)
    if (navigation) {
      sidebarOpen.value = wasOpen && desktop.matches
      if (nav) nav.scrollTop = startNav
    }
    if (!navigation && page.value === key && key !== 'reader') window.scrollTo({top:startY,behavior:'instant'})
    if (key === 'reader') guidingReader.value = false
  })
}, {immediate:true,flush:'post'}))

watch(tip, async (step, _, cleanup) => {
  if (!step) { dialog.value?.close(); return }
  let active = true, raf = 0
  const observer = new ResizeObserver(update)
  function update() {
    cancelAnimationFrame(raf)
    raf = requestAnimationFrame(() => {
      const target = step && anchor(step[0])
      if (target) position(target)
    })
  }
  cleanup(() => {
    active = false
    cancelAnimationFrame(raf)
    observer.disconnect()
    window.removeEventListener('resize',update)
    document.removeEventListener('scroll',update,true)
    document.removeEventListener('transitionend',update,true)
  })
  await nextTick()
  if (!active || !dialog.value || !bubble.value) return
  const el = anchor(step[0])
  if (!el) return
  if (!dialog.value.open) dialog.value.showModal()
  const rect = el.getBoundingClientRect()
  if (el.closest('.sidebar-nav') || rect.bottom > innerHeight-12 || rect.top < 72 && el.closest('main') && section.value !== 'reader') {
    const viewport = el.closest('.sidebar-nav')?.clientHeight ?? innerHeight
    el.scrollIntoView({block:rect.height>viewport ? 'start' : 'center',inline:'nearest',behavior:'instant'})
  }
  position(el)
  observer.observe(el)
  observer.observe(bubble.value)
  observer.observe(document.body)
  window.addEventListener('resize',update)
  document.addEventListener('scroll',update,true)
  document.addEventListener('transitionend',update,true)
}, {flush:'post'})
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" aria-label="新手引导" class="tour" @cancel.prevent="mark(section)"
      @keydown.stop @keydown.left.prevent="index && index--" @keydown.right.prevent="next" @wheel.prevent @touchmove.prevent>
      <template v-if="tip">
        <div ref="frame" class="spotlight" aria-hidden="true"/>
        <section ref="bubble" class="bubble">
          <header>
            <Compass :size="17" aria-hidden="true"/>
            {{ section === 'navigation' ? '侧栏导航' : '功能引导' }}
            <span>{{ index + 1 }} / {{ steps.length }}</span>
            <button type="button" :aria-label="section==='navigation'?'跳过侧栏介绍':'结束本页引导'" title="结束本段引导" @click="mark(section)"><X :size="17"/></button>
          </header>
          <div aria-live="polite" aria-atomic="true">
            <strong>{{ tip[1] }}</strong>
            <p>{{ tip[2] }}</p>
          </div>
          <footer>
            <button type="button" class="skip" @click="mark(section)">跳过</button>
            <button v-if="index" type="button" @click="index--">上一步</button>
            <button type="button" class="primary" autofocus @click="next">
              {{ end ? (section === 'navigation' && page && !seen.has(page) ? '了解当前页' : '完成') : '下一步' }}
              <ArrowRight v-if="!end" :size="15" aria-hidden="true"/>
            </button>
          </footer>
        </section>
      </template>
    </dialog>
  </Teleport>
</template>

<style scoped>
.tour {position:fixed; inset:0; width:100%; height:100%; max-width:none; max-height:none; padding:0; margin:0;
  overflow:hidden; border:none; background:transparent; color:var(--text-primary); overscroll-behavior:none; touch-action:none}
.tour[open], .tour[open]::backdrop {animation:none}
.tour::backdrop {background:transparent}
.spotlight {position:absolute; border-radius:10px; border:2px solid var(--brand); box-shadow:0 0 0 3px #f5a62335, 0 0 0 150vmax #080d1eb0}
.bubble {position:absolute; isolation:isolate; width:min(336px, 100% - 24px); padding:14px 18px 16px;
  border-radius:16px; background:var(--bg-elevated); box-shadow:0 10px 44px #070a1655}
.bubble::before {content:""; position:absolute; width:16px; height:16px; background:inherit; border-radius:3px;
  transform:translate(-50%,-50%) rotate(45deg); z-index:-1}
[data-side=bottom]::before {top:0; left:var(--arrow)}
[data-side=top]::before {top:100%; left:var(--arrow)}
[data-side=left]::before {left:100%; top:var(--arrow)}
[data-side=right]::before {left:0; top:var(--arrow)}
header,footer {position:static; padding:0; height:auto; border:0; background:none; backdrop-filter:none; display:flex; align-items:center; gap:7px}
header {color:var(--accent-hover); font-size:13px; margin-bottom:8px}
header span {font-variant-numeric:tabular-nums; margin-left:auto; color:var(--text-muted)}
header button {border:none; background:transparent; color:var(--text-secondary)}
header button {padding:5px; margin-right:-6px}
strong {font-size:17px}
p {margin:6px 0 14px; font-size:14px; line-height:1.65; color:var(--text-secondary)}
footer button {padding:7px 10px; font-size:13px; min-height:34px}
footer .skip {margin-right:auto; background:var(--bg-surface); border:1px solid var(--border-strong); color:var(--text-primary); padding-inline:16px; font-weight:600}
footer .skip:hover {color:var(--accent-hover); border-color:var(--accent)}
@media (max-height:460px), (max-width:350px) {
  .bubble {padding:10px 12px}
  header {margin-bottom:3px}
  p {font-size:13px; line-height:1.5; margin:4px 0 8px}
  footer button {padding:5px 7px}
  footer .skip {padding-inline:10px}
}
</style>

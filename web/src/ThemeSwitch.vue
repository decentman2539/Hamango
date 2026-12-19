<script setup lang="ts">
import {computed, onUnmounted, ref, useId} from 'vue'
import {Check, ChevronDown, Monitor, Moon, Sun} from '@lucide/vue'

const options = [
  {mode:'system',label:'跟随系统',icon:Monitor},
  {mode:'light',label:'亮色',icon:Sun},
  {mode:'dark',label:'深色',icon:Moon}
] as const
type Mode = typeof options[number]['mode']
const root = document.documentElement
const system = matchMedia('(prefers-color-scheme: dark)')
const mode = ref(root.dataset.theme || 'system')
const systemDark = ref(system.matches)
const dark = computed(() => mode.value === 'system' ? systemDark.value : mode.value === 'dark')
const label = computed(() => (dark.value ? '切换到亮色' : '切换到深色')+(mode.value==='system'?'（跟随系统）':''))
const panel = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const id = useId()
function follow() { systemDark.value = system.matches }
system.addEventListener('change',follow)
onUnmounted(() => system.removeEventListener('change',follow))

function position() {
  if (!panel.value?.matches(':popover-open')) return
  const rect = trigger.value!.getBoundingClientRect()
  panel.value.style.left = Math.max(8, rect.right-panel.value.offsetWidth)+'px'
  panel.value.style.top = rect.bottom+6+'px'
  panel.value.querySelector<HTMLElement>('[aria-pressed=true]')?.focus()
}

let transition: ViewTransition | undefined
function choose(next: Mode) {
  if (panel.value?.matches(':popover-open')) {
    panel.value.hidePopover()
    trigger.value?.focus()
  }
  if (next === mode.value) return
  const change = dark.value !== (next === 'system' ? system.matches : next === 'dark')
  mode.value = next
  try {
    if (next === 'system') localStorage.removeItem('hamango.theme')
    else localStorage.setItem('hamango.theme',next)
  } catch { /* Keep working without persistent storage. */ }
  function apply() {
    if (mode.value === 'system') delete root.dataset.theme
    else root.dataset.theme = mode.value
  }
  transition?.skipTransition()
  if (!change || !document.startViewTransition || matchMedia('(prefers-reduced-motion: reduce)').matches) {
    apply()
    return
  }
  const rect = trigger.value!.getBoundingClientRect()
  const x = rect.x+rect.width/2, y = rect.y+rect.height/2
  const radius = Math.hypot(Math.max(x,innerWidth-x),Math.max(y,innerHeight-y))
  const current = transition = document.startViewTransition(apply)
  current.ready.then(() => {
    root.animate({clipPath:[0,radius].map(r => 'circle('+r+'px at '+x+'px '+y+'px)')},{
      duration:410,easing:'cubic-bezier(.25,.7,.3,1)',pseudoElement:'::view-transition-new(root)'
    })
  }).catch(() => { /* Replaced by another transition. */ })
  current.finished.then(() => { if (transition === current) transition = undefined })
}
</script>

<template>
  <div class="appearance">
    <button ref="trigger" class="switch" :title="label" :aria-label="label" @click="choose(dark?'light':'dark')">
      <svg viewBox="0 0 24 24" width="23" height="23" aria-hidden="true" :class="{night:dark}">
        <defs><mask :id="id+'-cut'"><rect width="24" height="24" fill="white"/>
          <circle class="cut" cx="17" cy="7" r="7" fill="black"/>
        </mask></defs>
        <g :mask="'url(#'+id+'-cut)'"><circle class="disc" cx="12" cy="12" r="8.5" fill="currentColor"/></g>
        <g class="rays" stroke="currentColor" stroke-width="1.8" stroke-linecap="round">
          <path v-for="n in 8" :key="n" :transform="'rotate('+45*n+' 12 12)'" d="M12 1.5v2.3"/>
        </g>
        <path class="star" fill="currentColor" d="M17 3l1.1 2.9L21 7l-2.9 1.1L17 11l-1.1-2.9L13 7l2.9-1.1z"/>
      </svg>
    </button>
    <button class="choices" :popovertarget="id" aria-label="主题设置" title="主题设置"><ChevronDown :size="14"/></button>
    <div ref="panel" :id="id" popover="auto" class="themes" role="group" aria-label="显示主题" @toggle="position">
      <button v-for="item in options" :key="item.mode" :aria-pressed="item.mode===mode" @click="choose(item.mode)">
        <component :is="item.icon" :size="16"/>{{item.label}}<Check v-if="item.mode===mode" :size="16"/>
      </button>
    </div>
  </div>
</template>

<style scoped>
.appearance {display:flex;align-items:center;flex:none;margin-left:auto;border-radius:24px;background:var(--bg-input)}
.appearance button {display:grid;place-items:center;border:0;padding:0;height:36px;background:transparent}
.appearance button:is(:hover,:focus-visible) {background:var(--bg-hover)}
.switch {width:36px;border-radius:50%;color:light-dark(#b86000,#ffcb74)}
.choices {width:22px;border-radius:6px 20px 20px 6px;color:var(--text-secondary)}
.themes {position:fixed;inset:auto;margin:0;padding:5px;width:148px;background:var(--bg-elevated);border:1px solid var(--border-strong);border-radius:10px;box-shadow:var(--shadow-md)}
.themes button {width:100%;grid-template-columns:16px 1fr 16px;justify-items:start;padding-inline:10px;gap:8px;font-size:14px}
.themes button[aria-pressed=true] {color:var(--accent-hover);background:var(--accent-soft)}
.disc,.rays,.star {transform-origin:center}
.disc {transform:scale(.64)}
.cut {transform:translate(10px,-8px)}
.star {opacity:0;transform-origin:17px 7px;transform:scale(.25) rotate(-45deg)}
.night .rays {opacity:0;transform:rotate(45deg) scale(.55)}
.night :is(.cut,.disc,.star) {transform:none;opacity:1}
@media (prefers-reduced-motion:no-preference) {
  .switch svg {transition:transform .25s}
  .switch:hover svg {transform:rotate(-12deg)}
  .switch:active svg {transform:scale(.82)}
  .disc,.rays,.cut,.star {transition:transform .44s cubic-bezier(.2,.95,.35,1.3),opacity .23s}
  .night .cut,.night .star,.rays {transition-delay:90ms}
  .night .rays {transition-delay:0s}
}
@media (pointer:coarse) {
  .appearance button {height:42px}
  .switch {width:40px}
  .choices {width:28px}
}
</style>

<style>
html:active-view-transition *:not(.appearance *) {transition:none!important}
::view-transition-old(root), ::view-transition-new(root) {animation:none;mix-blend-mode:normal}
::view-transition {pointer-events:none}
</style>

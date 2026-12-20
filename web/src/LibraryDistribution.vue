<script setup lang="ts">
import {computed, ref} from 'vue'
import {ChevronRight} from '@lucide/vue'
import {formatBytes, libraryPath} from './library'
import {number, share, type LibraryStats} from './serverDashboard'

const props = defineProps<{libraries:LibraryStats[]; totalBytes:number}>()
const colors = ['var(--accent-hover)','var(--success)','var(--purple)','var(--info)','var(--favorite)','light-dark(#85661a,#f5dc79)','light-dark(#06778e,#72d5ef)']
const focus = ref('')
const rows = computed(() => {
  let offset = 0
  return [...props.libraries].sort((a,b)=>b.bytes-a.bytes).map((library, i) => {
    const percent = props.totalBytes ? 100 * library.bytes / props.totalBytes : 0
    const row = {library, percent, offset, color:colors[i % colors.length]}
    offset += percent
    return row
  })
})
const active = computed(() => rows.value.find(row => row.library.id === focus.value))
</script>

<template>
  <section class="panel distribution">
    <div class="panel-heading">
      <h2>
        <RouterLink to="/manage/libraries" title="管理书库">书库分布<ChevronRight :size="16" aria-hidden="true"/></RouterLink>
        <span class="muted">{{ libraries.length }} 个库</span>
      </h2>
    </div>
    <div class="distribution-body">
      <div class="ring" role="img" :aria-label="'占用合计 '+formatBytes(totalBytes)">
        <svg viewBox="0 0 120 120" aria-hidden="true" @mouseleave="focus=''">
          <circle cx="60" cy="60" r="50" stroke="var(--bg-hover)"/>
          <template v-for="row in rows" :key="row.library.id">
            <circle v-if="row.percent" cx="60" cy="60" r="50" pathLength="100" :stroke="row.color"
                    :stroke-dasharray="(row.percent - Math.min(row.percent*.13,row.percent===100 ? 0 : .55)) + ' 100'"
                    :stroke-dashoffset="-row.offset" :class="{dim:active && active !== row}"
                    @mouseenter="focus=row.library.id"/>
          </template>
        </svg>
        <div>
          <strong>{{ active ? share(active.percent) : formatBytes(totalBytes) }}</strong>
          <span>{{ active?.library.name ?? '全部书库' }}</span>
        </div>
      </div>
      <div class="libraries">
        <RouterLink v-for="{library:l, percent, color} in rows" :key="l.id" :to="libraryPath(l.id)"
                    :style="{'--color':color}" :class="{highlight:focus===l.id}"
                    @mouseenter="focus=l.id" @mouseleave="focus=''" @focus="focus=l.id" @blur="focus=''">
          <i/>
          <div class="library-title">
            <strong :title="l.name">{{ l.name }}</strong>
            <small class="path" :title="l.path"><span>{{ l.path }}</span></small>
          </div>
          <b>{{ formatBytes(l.bytes) }}</b>
          <span>{{ share(percent) }}</span>
          <small>{{ number(l.books) }} 本 · {{ number(l.series) }} 个系列 · {{ number(l.pages) }} 页</small>
        </RouterLink>
        <span v-if="!rows.length" class="muted">暂无书库</span>
      </div>
    </div>
  </section>
</template>

<style scoped>
.distribution {display:flex; flex-direction:column;}
.distribution-body {display:flex; align-items:center; flex:1; gap:clamp(16px,4cqi,48px); padding:4px 0 10px;}
.ring {width:clamp(146px,32cqi,212px); flex:none; display:grid; place-items:center; position:relative;}
.ring svg {width:100%; transform:rotate(-90deg); fill:none; stroke-width:12;}
.dim {opacity:.35;}
.ring div {position:absolute; pointer-events:none; width:68%; text-align:center;}
.ring strong {display:block; font-size:clamp(16px,3.5cqi,24px); letter-spacing:-.04em;}
.ring span {display:block; color:var(--muted); font-size:13px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;}
.libraries {flex:1; min-width:0; max-height:355px; overflow:auto;}
.libraries a {display:grid; grid-template-columns:9px minmax(0,1fr) auto 55px; align-items:center; padding:14px 6px; gap:5px 9px;}
.libraries a + a {border-top:1px solid var(--line);}
.libraries a.highlight {background:var(--bg-elevated);}
.libraries i {width:9px; height:9px; background:var(--color); border-radius:3px;}
.library-title {min-width:0; display:flex; align-items:baseline; gap:8px;}
.libraries strong {min-width:0; max-width:60%; flex:none; font-weight:600; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;}
.libraries b {font-size:14px; font-weight:600;}
.libraries a > span {color:var(--color); font-size:13px; text-align:right;}
.libraries small {grid-column:2/-1; color:var(--muted); font-size:12px;}
.libraries .path {
  min-width:0; flex:1; container-type:inline-size; overflow-x:auto; white-space:nowrap;
  color:var(--text-secondary); font-family:monospace;
}
.path span {display:block; width:max-content;}
@media (prefers-reduced-motion:no-preference) {
  .libraries .path {overflow:clip;}
  .path span {animation:pan-path 8s linear infinite alternate;}
  .path:hover span, a:focus-visible .path span {animation-play-state:paused;}
}
@keyframes pan-path {
  0%,15% {transform:translateX(0);}
  85%,100% {transform:translateX(min(0px, 100cqi - 100%));}
}
@container (max-width:480px) {
  .distribution-body {flex-direction:column; gap:8px;}
  .ring {width:154px;}
  .libraries {width:100%; flex:auto;}
  .libraries a {padding-inline:0;}
}
@container (max-width:360px) {
  .library-title {grid-column:2/-1;}
  .libraries b {grid-column:2; grid-row:2;}
  .libraries a>span {grid-column:3/-1; grid-row:2;}
}
</style>

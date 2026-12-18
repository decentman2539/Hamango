<script setup lang="ts">
import {computed, ref} from 'vue'
import {ChevronRight} from '@lucide/vue'
import {formatBytes, libraryPath} from './library'
import {number, type LibraryStats} from './serverDashboard'

const props = defineProps<{libraries:LibraryStats[]; totals:Omit<LibraryStats,'name'|'id'>}>()
const labels = {bytes:'占用', books:'卷册', series:'系列'}
const metric = ref<keyof typeof labels>('bytes')
const colors = ['#ffb454','#61d9bc','#a99bff','#70baff','#ff8597','#f5dc79','#72d5ef']
const focus = ref('')
const total = computed(() => props.totals[metric.value])
const format = (n:number) => metric.value === 'bytes' ? formatBytes(n) : number(n) + (metric.value === 'books' ? ' 本' : ' 个')
function share(n:number) {
  return n > 0 && n < .1 ? '<0.1%' : n < 100 && n > 99.9 ? '>99.9%' : Number(n.toFixed(1))+'%'
}
const rows = computed(() => {
  let offset = 0
  return [...props.libraries].sort((a,b)=>b.bytes-a.bytes).map((library, i) => {
    const percent = total.value ? 100 * library[metric.value] / total.value : 0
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
      <h2>书库分布 <span class="muted">{{ libraries.length }} 个库</span></h2>
      <div class="switch" role="group" aria-label="书库统计指标">
        <button v-for="(name,key) in labels" :key="key" type="button" :aria-pressed="metric === key"
                @click="metric = key">{{ name }}</button>
      </div>
    </div>
    <div class="distribution-body">
      <div class="ring" role="img" :aria-label="labels[metric]+'合计 '+format(total)">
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
          <strong>{{ active ? share(active.percent) : format(total) }}</strong>
          <span>{{ active?.library.name ?? (metric === 'series' ? '目录系列' : '全部书库') }}</span>
        </div>
      </div>
      <div class="libraries">
        <RouterLink v-for="{library:l, percent, color} in rows" :key="l.id" :to="libraryPath(l.id)"
                    :style="{'--color':color}" :class="{highlight:focus===l.id}"
                    @mouseenter="focus=l.id" @mouseleave="focus=''" @focus="focus=l.id" @blur="focus=''">
          <i/>
          <strong>{{ l.name }}</strong>
          <b>{{ format(l[metric]) }}</b>
          <span>{{ share(percent) }}</span>
          <small>
            <template v-if="metric !== 'bytes'">{{ formatBytes(l.bytes) }} · </template>
            <template v-if="metric !== 'books'">{{ number(l.books) }} 本 · </template>
            <template v-if="metric !== 'series'">{{ number(l.series) }} 个系列 · </template>
            {{ number(l.pages) }} 页
          </small>
        </RouterLink>
        <span v-if="!rows.length" class="muted">暂无书库</span>
      </div>
    </div>
    <div class="foot">
      <span>{{ metric === 'series' ? '目录系列不含散本' : '按已收录的文件统计' }}</span>
      <RouterLink class="more" to="/manage/libraries">管理书库 <ChevronRight :size="14"/></RouterLink>
    </div>
  </section>
</template>

<style scoped>
.distribution {display:flex; flex-direction:column;}
.switch {display:flex; padding:3px; border-radius:8px; background:var(--bg-canvas);}
.switch button {padding:4px 12px; background:none; color:var(--muted); border:0; border-radius:6px;}
.switch button[aria-pressed=true] {color:var(--accent-hover); background:var(--accent-soft);}
.distribution-body {display:flex; align-items:center; flex:1; gap:clamp(16px,4cqi,48px); padding:4px 0 10px;}
.ring {width:clamp(146px,32cqi,212px); flex:none; display:grid; place-items:center; position:relative;}
.ring svg {width:100%; transform:rotate(-90deg); fill:none; stroke-width:12;}
.dim {opacity:.35;}
.ring div {position:absolute; pointer-events:none; width:68%; text-align:center;}
.ring strong {display:block; font-size:clamp(16px,3.5cqi,24px); letter-spacing:-.04em;}
.ring span {display:block; color:var(--muted); font-size:13px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;}
.libraries {flex:1; min-width:0; max-height:290px; overflow:auto;}
.libraries a {display:grid; grid-template-columns:9px minmax(0,1fr) auto 55px; align-items:center; padding:10px 6px; gap:3px 9px;}
.libraries a + a {border-top:1px solid var(--line);}
.libraries a.highlight {background:var(--bg-elevated);}
.libraries i {width:9px; height:9px; background:var(--color); border-radius:3px;}
.libraries strong {font-weight:600; overflow-wrap:anywhere;}
.libraries b {font-size:14px; font-weight:600;}
.libraries span {color:var(--color); font-size:13px; text-align:right;}
.libraries small {grid-column:2/-1; color:var(--muted); font-size:12px;}
.foot {border-top:1px solid var(--line); padding-top:13px; margin-top:6px; display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:6px; color:var(--muted); font-size:12px;}
.more {font-size:13px; color:var(--text-secondary);}
@container (max-width:480px) {
  .distribution-body {flex-direction:column; gap:8px;}
  .ring {width:154px;}
  .libraries {width:100%; flex:auto;}
  .libraries a {padding-inline:0;}
  .switch button {padding:5px 10px;}
}
</style>

<script setup lang="ts">
import {computed} from 'vue'
import {formatBytes} from './library'
import {share} from './serverDashboard'
const props = defineProps<{items:{id:string;name:string;bytes:number;color:string}[]; total:number; label:string}>()
const focus = defineModel<string>('focus',{required:true})
const rows = computed(() => {
  let offset = 0
  return props.items.map(item => {
    const percent = props.total ? item.bytes * 100 / props.total : 0
    const row = {...item, percent, offset}
    offset += percent
    return row
  })
})
const active = computed(() => rows.value.find(r => r.id === focus.value))
</script>

<template>
  <div class="ring" role="img" :aria-label="label+' '+formatBytes(total)">
    <svg viewBox="0 0 120 120" aria-hidden="true" @mouseleave="focus=''">
      <circle cx="60" cy="60" r="50" stroke="var(--bg-hover)"/>
      <template v-for="row in rows" :key="row.id">
        <circle v-if="row.percent" cx="60" cy="60" r="50" pathLength="100" :stroke="row.color"
          :stroke-dasharray="(row.percent - Math.min(row.percent*.13,row.percent===100 ? 0 : .55)) + ' 100'"
          :stroke-dashoffset="-row.offset" :class="{dim:active && active !== row}" @mouseenter="focus=row.id"/>
      </template>
    </svg>
    <div>
      <strong>{{ active ? share(active.percent) : formatBytes(total) }}</strong>
      <span>{{ active?.name ?? label }}</span>
    </div>
  </div>
</template>

<style scoped>
.ring {flex:none; display:grid; place-items:center; position:relative}
svg {width:100%; transform:rotate(-90deg); fill:none; stroke-width:12}
circle {transition:opacity .18s}
.dim {opacity:.35}
.ring div {position:absolute; pointer-events:none; width:72%; text-align:center}
strong {display:block; font-size:var(--ring-font,clamp(16px,3.5cqi,24px)); letter-spacing:-.04em}
span {display:block; color:var(--text-secondary); font-size:12px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap}
</style>

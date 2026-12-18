<script setup lang="ts">
import {computed, ref} from 'vue'
import {Cpu, MemoryStick} from '@lucide/vue'
import {formatBytes, type CacheStatus} from './library'
import {clock, type ProcessStats, number} from './serverDashboard'

const props = defineProps<{process:ProcessStats; cache:CacheStatus}>()
const metrics = [
  {key:'cpuPercent', label:'进程 CPU', color:'#61d9bc', icon:Cpu},
  {key:'rssBytes', label:'常驻内存', color:'#a99bff', icon:MemoryStick},
] as const

const selected = ref<number>()
const sample = computed(() => props.process.samples.at(selected.value ?? -1))
const xAt = (index:number) => index / Math.max(1, props.process.samples.length-1) * 200

function inspect(event:PointerEvent) {
  const bounds = (event.currentTarget as SVGElement).getBoundingClientRect()
  const fraction = Math.min(1, Math.max(0, (event.clientX - bounds.left) / bounds.width))
  selected.value = Math.round(fraction * (props.process.samples.length-1))
}

const graphs = computed(() => metrics.map(metric => {
  const cpu = metric.key === 'cpuPercent'
  const values = props.process.samples.map(s => s[metric.key])
  const format = (n:number) => cpu ? (n > 0 && n < .1 ? '<0.1' : n.toFixed(1))+'%' : formatBytes(n)
  const max = Math.max(0,...values.map(n => n ?? 0))
  const scale = Math.max(1, max)
  // Keep gaps visible when a sample is unavailable.
  const lines:{start:number; end:number; points:string}[] = []
  values.forEach((v,i) => {
    if (v === undefined) return
    const x = xAt(i)
    const point = x + ',' + (50 - v / scale * 43)
    const line = lines.at(-1)
    if (!line || values[i-1] === undefined) lines.push({start:x, end:x, points:point})
    else {
      line.end = x
      line.points += ' ' + point
    }
  })
  return {...metric, format, peak:lines.length ? format(max) : '—', lines}
}))
const readings = computed(() => graphs.value.map(graph => {
  const reading = sample.value?.[graph.key]
  return {...graph, value:reading === undefined ? '—' : graph.format(reading)}
}))
</script>

<template>
  <section class="panel resources">
    <div class="panel-heading">
      <h2>进程资源</h2><span>{{ selected !== undefined && sample ? clock(sample.at) : '近 5 分钟' }}</span>
    </div>
    <div class="charts">
      <div v-for="graph in readings" :key="graph.key" class="metric" :style="{'--tone':graph.color}">
        <div>
          <span><component :is="graph.icon" :size="16" aria-hidden="true"/>{{ graph.label }}</span>
          <strong>{{ graph.value }}</strong>
          <small>{{ graph.key === 'cpuPercent' ? '单核 100%' : '峰值 '+graph.peak }}</small>
        </div>
        <svg v-if="graph.lines.some(line=>line.end>line.start)" viewBox="0 0 200 54" preserveAspectRatio="none"
             @pointermove="inspect" @pointerdown="inspect" @pointerleave="selected=undefined"
             role="img" :aria-label="graph.label + '，峰值 ' + graph.peak">
          <defs>
            <linearGradient :id="graph.key" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="currentColor" stop-opacity=".3"/>
              <stop offset="100%" stop-color="currentColor" stop-opacity=".02"/>
            </linearGradient>
          </defs>
          <template v-for="(line,i) in graph.lines" :key="i">
            <polygon :points="line.start+',54 '+line.points+' '+line.end+',54'"
                     :fill="'url(#'+graph.key+')'"/>
            <polyline :points="line.points" fill="none" stroke="currentColor" vector-effect="non-scaling-stroke" stroke-width="2" stroke-linejoin="round"/>
          </template>
          <line v-if="selected !== undefined" :x1="xAt(selected)" :x2="xAt(selected)" y1="0" y2="54"
                stroke="currentColor" stroke-dasharray="3 2" vector-effect="non-scaling-stroke"/>
        </svg>
        <small v-else>{{ process.samples.length < 3 ? '正在采样…' : '暂无数据' }}</small>
      </div>
    </div>
    <div class="details">
      <span>Go 堆 <b>{{ formatBytes(process.heapBytes) }}</b></span>
      <span>协程 <b>{{ number(process.goroutines) }}</b></span>
      <span>图片缓存 <b>{{ formatBytes(cache.fileBytes) }}</b></span>
    </div>
  </section>
</template>

<style scoped>
.resources,.charts {display:flex; flex-direction:column;}
.charts {flex:1; justify-content:space-around; gap:15px;}
.metric {display:grid; grid-template-columns:minmax(114px,36%) 1fr; gap:12px; align-items:center;}
.metric span {display:flex; gap:6px; align-items:center; font-size:13px; color:var(--muted);}
.metric svg {color:var(--tone);}
.metric strong {display:block; margin:2px 0; font-size:clamp(18px,5.5cqi,23px); line-height:1.3;}
small,.details {font-size:12px; color:var(--muted);}
svg[role=img] {width:100%; height:60px; cursor:crosshair; touch-action:pan-y; background:repeating-linear-gradient(to bottom, var(--line) 0 1px, transparent 1px 33%);}
.details {display:flex; flex-wrap:wrap; gap:8px; justify-content:space-between; border-top:1px solid var(--line); padding-top:13px; margin-top:18px;}
.details b {font-weight:500; color:var(--text-primary); margin-left:2px;}
@container (max-width:350px) {
  .details b {display:block; margin:2px 0 0; font-size:13px;}
}
</style>

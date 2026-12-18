<script setup lang="ts">
import {computed, ref} from 'vue'
import {ChevronDown, Cpu, MemoryStick} from '@lucide/vue'
import {formatBytes, type CacheStatus} from './library'
import {clock, number, share, type IndexMemory, type MemoryCache, type ProcessStats} from './serverDashboard'

const props = defineProps<{process:ProcessStats; cache:CacheStatus; indexes:IndexMemory; memoryCache:MemoryCache}>()
const latest = computed(() => props.process.samples.at(-1))
const resident = computed(() => {
  const memory = props.process.memory, rss = latest.value?.rssBytes
  if (memory.source !== 'smaps' || !rss) return []
  return [
    {label:'匿名内存', bytes:memory.anonymousBytes, color:'#a99bff'},
    {label:'代码映射', bytes:memory.executableBytes, color:'#61d9bc'},
    {label:'其他映射', bytes:memory.mappedBytes, color:'#72baff'},
  ].map(part => ({...part, percent:100 * part.bytes / rss}))
})
const heap = computed(() => {
  const {indexes, memoryCache, process} = props
  const groups = [
    {label:'索引', items:[
      {label:'书目', bytes:indexes.catalogBytes}, {label:'标签', bytes:indexes.tagBytes},
      {label:'推荐', bytes:indexes.recommendationBytes},
    ]},
    {label:'缓存', items:[
      {label:'封面', bytes:memoryCache.cardBytes}, {label:'阅读图片', bytes:memoryCache.pageBytes},
      {label:'空闲归档', bytes:memoryCache.archiveBytes},
    ]},
  ]
  return groups.map(group => {
    const bytes = group.items.reduce((n,item) => n+item.bytes,0)
    const percent = process.heapBytes && bytes <= process.heapBytes ? share(bytes/process.heapBytes*100) : '—'
    return {...group, bytes, percent}
  })
})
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
          <small v-if="graph.key === 'cpuPercent'">单核 100%</small>
          <small v-else-if="resident.length && latest && selected !== undefined">分布取自 {{ clock(latest.at) }}</small>
          <small v-else>峰值 {{ graph.peak }}</small>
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
    <div v-if="resident.length && latest" class="resident" :title="'常驻内存构成 · '+clock(latest.at)">
      <div class="bar" aria-hidden="true">
        <i v-for="part in resident" :key="part.label" :style="{background:part.color,width:part.percent+'%'}"/>
      </div>
      <div class="legend">
        <div v-for="part in resident" :key="part.label">
          <span><i :style="{background:part.color}"/>{{ part.label }}</span>
          <b>{{ formatBytes(part.bytes) }}</b> {{ share(part.percent) }}
        </div>
      </div>
    </div>
    <small v-else-if="latest?.rssBytes">仅可读取常驻总量{{ process.memory.source === 'statm' ? '（估算）' : '' }}</small>
    <details class="heap">
      <summary>
        <span>Go 堆 <b>{{ formatBytes(process.heapBytes) }}</b><ChevronDown :size="14" aria-hidden="true"/></span>
        <span v-for="group in heap" :key="group.label">{{ group.label }}约占 <b>{{ group.percent }}</b></span>
      </summary>
      <div class="breakdown" v-for="group in heap" :key="group.label">
        <b>{{ group.label }}约 {{ formatBytes(group.bytes) }}</b>
        <div><span v-for="item in group.items" :key="item.label">{{ item.label }} {{ formatBytes(item.bytes) }}</span></div>
      </div>
      <p>按索引结构、图片缓冲区和空闲归档目录估算占 Go 堆的比例。堆与常驻内存有重叠，不能相加。</p>
    </details>
    <div class="details">
      <span>协程 <b>{{ number(process.goroutines) }}</b></span>
      <span>图片缓存（磁盘）<b>{{ formatBytes(cache.fileBytes) }}</b></span>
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
small,.details,.resident,.heap {font-size:12px; color:var(--muted);}
svg[role=img] {width:100%; height:60px; cursor:crosshair; touch-action:pan-y; background:repeating-linear-gradient(to bottom, var(--line) 0 1px, transparent 1px 33%);}
.resident {margin:16px 0 2px;}
.bar {display:flex; height:7px; border-radius:4px; overflow:hidden; gap:2px; margin-bottom:8px;}
.legend,summary,.details,.breakdown div {display:flex; flex-wrap:wrap; gap:6px 10px; justify-content:space-between;}
.legend span {display:block; margin-bottom:1px;}
.legend i {display:inline-block; width:7px; height:7px; border-radius:2px; margin-right:5px;}
b {font-weight:550; color:var(--text-primary);}
.heap {border-block:1px solid var(--line); margin:13px 0 11px;}
summary {cursor:pointer; list-style:none; padding:11px 0; align-items:center;}
summary::-webkit-details-marker {display:none;}
summary span {display:inline-flex; gap:4px; align-items:center;}
summary svg {transform:rotate(-90deg);}
details[open] summary svg {transform:none;}
summary:hover,summary:hover b {color:var(--accent-hover);}
.breakdown {margin-bottom:9px;}
.breakdown div {margin-top:4px; justify-content:flex-start;}
.heap p {margin:0 0 12px; line-height:1.6;}
@container (max-width:350px) {
  .legend {gap:4px;}
  .legend b {display:block; margin:2px 0;}
  summary span:first-child {width:100%;}
}
</style>

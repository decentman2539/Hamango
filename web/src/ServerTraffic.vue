<script setup lang="ts">
import {computed, ref} from 'vue'
import {ChevronDown} from '@lucide/vue'
import {formatBytes} from './library'
import {clock, number, type Traffic} from './serverDashboard'

const props = defineProps<{traffic:Traffic}>()
const sort = ref<'count'|'avgMs'|'failed'|'slow'|'bytes'>('count')
const expanded = ref(false)
const selected = ref<number>()
const routes = computed(() => [...props.traffic.routes].sort((a,b)=>b[sort.value]-a[sort.value] || b.count-a.count))
const peak = computed(() => Math.max(1,...props.traffic.minutes.map(m=>m.count)))
const hovered = computed(() => props.traffic.minutes.find(m=>m.started === selected.value))
const totals = computed(() => {
  const sum = {count:0, time:0, bytes:0, failed:0, slow:0, rejected:0, canceled:0}
  for (const r of props.traffic.routes) {
    sum.time += r.avgMs*r.count
    sum.count += r.count
    sum.bytes += r.bytes
    sum.failed += r.failed
    sum.slow += r.slow
    sum.rejected += r.rejected
    sum.canceled += r.canceled
  }
  return sum
})
function ms(n:number) {
  return n >= 1000 ? (n/1000).toFixed(2)+' s' : (n > 0 && n < .1 ? '<0.1' : Number(n.toFixed(1)))+' ms'
}
</script>

<template>
  <section class="panel traffic">
    <div class="panel-heading">
      <h2>接口概况</h2>
      <span>{{ traffic.minutes.length < 30 ? '启动至今' : '近 30 分钟' }}</span>
    </div>
    <div class="stats">
      <div>请求数<strong>{{ number(totals.count) }}</strong></div>
      <div>平均耗时<strong>{{ totals.count ? ms(totals.time / totals.count) : '—' }}</strong></div>
      <div>响应流量<strong>{{ formatBytes(totals.bytes) }}</strong></div>
      <div>失败<strong :class="totals.failed ? 'bad' : 'good'">{{ number(totals.failed) }}</strong></div>
    </div>
    <template v-if="totals.count">
      <div class="trend" v-if="traffic.minutes.length > 1">
        <div class="bars" @mouseleave="selected=undefined">
          <div v-for="m in traffic.minutes" :key="m.started" :class="{selected:m.started===selected}"
               :title="clock(m.started)+' · '+number(m.count)+' 次请求 · '+m.failed+' 失败'"
               @pointerenter="selected=m.started" @click="selected=m.started">
            <i v-if="m.count" :style="{height:m.count/peak*100+'%'}">
              <b v-if="m.failed" :style="{height:m.failed/m.count*100+'%'}"/>
            </i>
          </div>
        </div>
        <div class="ticks">
          <span>{{ clock(traffic.minutes[0].started).slice(0,5) }}</span>
          <span v-if="hovered">{{ clock(hovered.started).slice(0,5) }} · {{ number(hovered.count) }} 次 · {{ hovered.failed }} 失败</span>
          <span v-else>每分钟请求 · 峰值 {{ number(peak) }}</span>
          <span>现在</span>
        </div>
      </div>
      <div class="route-toolbar">
        <div class="outcomes">
          <span :class="{warning:totals.slow}" title="耗时达到 500 毫秒的请求">慢请求 {{ totals.slow }}</span>
          <span>拒绝 {{ totals.rejected }}</span>
          <span>取消 {{ totals.canceled }}</span>
        </div>
        <select v-model="sort" aria-label="接口排序">
          <option value="count">请求最多</option>
          <option value="avgMs">平均最慢</option>
          <option value="slow">慢请求最多</option>
          <option value="failed">失败最多</option>
          <option value="bytes">流量最大</option>
        </select>
      </div>
      <div class="route heading"><span>接口</span><span>请求</span><span>平均耗时</span><span>失败</span></div>
      <div class="routes">
        <details v-for="r in routes.slice(0,expanded ? routes.length : 5)" :key="r.route">
          <summary class="route">
            <span class="endpoint"><ChevronDown :size="13" aria-hidden="true"/><code>{{ r.route }}</code></span>
            <span>{{ number(r.count) }}</span>
            <span>{{ ms(r.avgMs) }}</span>
            <span :class="{bad:r.failed}">{{ number(r.failed) }}</span>
          </summary>
          <div class="extra">
            <span>最长 {{ ms(r.maxMs) }}</span><span>响应 {{ formatBytes(r.bytes) }}</span>
            <span>慢请求 {{ r.slow }}</span><span>拒绝 {{ r.rejected }}</span><span>取消 {{ r.canceled }}</span>
          </div>
        </details>
      </div>
      <button v-if="routes.length>5" type="button" class="expand" :aria-expanded="expanded" @click="expanded=!expanded">
        {{ expanded ? '收起' : '查看全部 '+routes.length+' 个接口' }}
      </button>
    </template>
    <p class="empty-state" v-else>暂无接口请求</p>
  </section>
</template>

<style scoped>
.stats {display:grid; grid-template-columns:1fr 1.15fr 1.25fr .65fr; gap:10px; color:var(--muted); font-size:13px;}
.stats strong {display:block; color:var(--text-primary); font-size:clamp(16px,3.5cqi,22px); margin-top:3px; line-height:1.3;}
.stats .good {color:var(--good);}
.stats .bad {color:var(--bad);}
.trend {margin-top:18px;}
.bars {display:grid; grid-auto-flow:column; grid-auto-columns:1fr; align-items:end; height:65px; background:repeating-linear-gradient(to bottom, var(--line) 0 1px, transparent 1px 50%); border-bottom:1px solid var(--line);}
.bars div {height:100%; display:flex; align-items:end; justify-content:center;}
.bars i {display:flex; align-items:end; min-height:3px; width:72%; max-width:38px; border-radius:3px 3px 0 0; overflow:hidden; background:linear-gradient(#75baff,#507bd2);}
.bars b {display:block; width:100%; min-height:2px; background:var(--bad);}
.bars .selected {background:var(--bg-hover);}
.ticks,.route-toolbar,.outcomes,.extra {display:flex; align-items:center; gap:6px 12px; flex-wrap:wrap; font-size:12px; color:var(--muted);}
.ticks,.route-toolbar {justify-content:space-between;}
.ticks {margin-top:5px;}
.route-toolbar {margin:16px 0 10px;}
.warning {color:var(--accent-hover);}
select {font-size:12px; padding:4px 6px;}
.route {display:grid; align-items:center; gap:8px; grid-template-columns:minmax(0,1fr) minmax(50px,12%) minmax(73px,16%) minmax(40px,9%); text-align:right; font-size:13px; padding:8px 0;}
.route :first-child {text-align:left;}
.heading {color:var(--muted); font-size:12px;}
.routes {max-height:360px; overflow:auto;}
summary {cursor:pointer; list-style:none;}
summary::-webkit-details-marker {display:none;}
details {border-top:1px solid var(--line);}
details summary:hover {color:var(--accent-hover);}
.endpoint {min-width:0; display:flex; align-items:center; gap:6px;}
.endpoint svg {flex:none; color:var(--muted); transform:rotate(-90deg);}
details[open] .endpoint svg {transform:none;}
code {font-size:12px; overflow-wrap:anywhere;}
.extra {padding:0 0 10px 19px;}
.expand {background:transparent; border:none; color:var(--muted); margin:6px auto -6px; display:flex;}
@container (max-width:440px) {
  .stats {grid-template-columns:1fr 1fr;}
  .route {font-size:12px; gap:4px; grid-template-columns:minmax(0,1fr) minmax(28px,13%) minmax(54px,20%) minmax(25px,10%);}
  code {font-size:11px;}
  .endpoint {gap:2px;}
}
</style>

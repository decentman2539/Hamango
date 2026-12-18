<script setup lang="ts">
import {computed, ref} from 'vue'
import {ArrowDown, ArrowUp, ArrowUpDown, ChevronDown} from '@lucide/vue'
import {formatBytes} from './library'
import {clock, number, type Traffic} from './serverDashboard'

const props = defineProps<{traffic:Traffic}>()
const columns = [
  ['route','接口'], ['count','请求'], ['avgMs','平均耗时'], ['slow','慢请求'], ['failed','失败'], ['bytes','响应流量'],
] as const
type Column = typeof columns[number][0]
const sort = ref<Column>('count')
const ascending = ref(false)
const expanded = ref(new Set<string>())
const scroller = ref<HTMLDivElement>()
const selected = ref<number>()
const routes = computed(() => [...props.traffic.routes].sort((a,b) => {
  const key = sort.value
  const order = key === 'route' ? a.route.localeCompare(b.route) : a[key]-b[key]
  return (ascending.value ? order : -order) || b.count-a.count || a.route.localeCompare(b.route)
}))
function changeSort(key:Column) {
  ascending.value = sort.value === key ? !ascending.value : key === 'route'
  sort.value = key
  if (scroller.value) scroller.value.scrollTop = 0
}
function toggle(route:string) {
  if (expanded.value.has(route)) expanded.value.delete(route)
  else expanded.value.add(route)
}
const range = computed(() => {
  const start = props.traffic.minutes[0]?.started, end = props.traffic.ended
  if (!start || !end) return '暂无统计'
  const crossDay = new Date(start).toDateString() !== new Date(end).toDateString()
  const format = (at:number) => {
    const date = new Date(at)
    return (crossDay ? (date.getMonth()+1)+'/'+date.getDate()+' ' : '') + clock(at)
  }
  return format(start)+' – '+format(end)
})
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
      <span>{{ range }}</span>
    </div>
    <div class="stats">
      <div>请求数<strong>{{ number(totals.count) }}</strong></div>
      <div title="服务端从接收请求到处理器返回，含鉴权及写入响应的时间">平均耗时<strong>{{ totals.count ? ms(totals.time / totals.count) : '—' }}</strong></div>
      <div title="服务端写出的响应正文，不含响应头">响应流量<strong>{{ formatBytes(totals.bytes) }}</strong></div>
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
          <span>{{ clock(traffic.ended).slice(0,5) }}</span>
        </div>
      </div>
      <div class="outcomes">
        <span :class="{warning:totals.slow}" title="耗时达到 500 毫秒的请求">慢请求 {{ totals.slow }}</span>
        <span>拒绝 {{ totals.rejected }}</span>
        <span>取消 {{ totals.canceled }}</span>
      </div>
      <div class="routes" ref="scroller">
        <table aria-label="接口明细">
          <thead>
            <tr>
              <th v-for="[key,label] in columns" :key="key" scope="col"
                  :aria-sort="sort === key ? (ascending ? 'ascending' : 'descending') : undefined">
                <button type="button" @click="changeSort(key)">
                  {{ label }}<component :is="sort !== key ? ArrowUpDown : ascending ? ArrowUp : ArrowDown" :size="12" aria-hidden="true"/>
                </button>
              </th>
            </tr>
          </thead>
          <tbody>
            <template v-for="r in routes" :key="r.route">
              <tr class="route" @click="toggle(r.route)">
                <td>
                  <button type="button" class="endpoint" :aria-expanded="expanded.has(r.route)">
                    <ChevronDown :size="13" aria-hidden="true"/><code>{{ r.route }}</code>
                  </button>
                </td>
                <td>{{ number(r.count) }}</td>
                <td>{{ ms(r.avgMs) }}</td>
                <td :class="{warning:r.slow}">{{ number(r.slow) }}</td>
                <td :class="{bad:r.failed}">{{ number(r.failed) }}</td>
                <td>{{ formatBytes(r.bytes) }}</td>
              </tr>
              <tr v-if="expanded.has(r.route)">
                <td :colspan="columns.length">
                  <div class="extra">
                    <span>最长 {{ ms(r.maxMs) }}</span><span>拒绝 {{ number(r.rejected) }}</span><span>取消 {{ number(r.canceled) }}</span>
                  </div>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
      </div>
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
.ticks,.outcomes,.extra {display:flex; align-items:center; gap:6px 14px; flex-wrap:wrap; font-size:12px; color:var(--muted);}
.ticks {justify-content:space-between; margin-top:5px;}
.outcomes {margin:16px 0 8px;}
.warning {color:var(--accent-hover);}
.routes {max-height:268px; overflow:auto; scroll-padding-top:36px;}
table {width:100%; min-width:515px; border-collapse:separate; border-spacing:0; text-align:right; font-size:13px;}
th,td {padding:0 clamp(4px,1cqi,10px); white-space:nowrap;}
th:first-child,td:first-child {padding-left:0; text-align:left;}
th:last-child,td:last-child {padding-right:0;}
th:first-child {width:35%; min-width:148px;}
th {position:sticky; z-index:1; top:0; background:var(--bg-surface); color:var(--muted);}
th[aria-sort],th button:hover,.route:hover {color:var(--accent-hover);}
.traffic table button {background:none; padding:9px 0; border:0; color:inherit; gap:3px; font-size:12px;}
.traffic table button:focus-visible {outline-offset:-2px;}
th:not([aria-sort]) svg {opacity:.55;}
.route {cursor:pointer;}
.route td {border-top:1px solid var(--line);}
.endpoint {width:100%; justify-content:flex-start; text-align:left; white-space:normal;}
.endpoint svg {flex:none; color:var(--muted); transform:rotate(-90deg);}
.endpoint[aria-expanded=true] svg {transform:none;}
code {font-size:12px; overflow-wrap:anywhere;}
.extra {padding:0 0 10px 16px;}
@container (max-width:440px) {
  .stats {grid-template-columns:1fr 1fr;}
  table {font-size:12px;}
}
</style>

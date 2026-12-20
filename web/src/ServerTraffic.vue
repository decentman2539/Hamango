<script setup lang="ts">
import {computed, ref} from 'vue'
import {ArrowDown, ArrowUp, ArrowUpDown} from '@lucide/vue'
import {historyBounds, localDate} from './activityTime'
import {formatBytes} from './library'
import {clock, number, type Traffic} from './serverDashboard'

const props = defineProps<{traffic:Traffic; period:string; busy:boolean}>()
const emit = defineEmits<{period:[value:string]}>()
const isDay = computed(() => !['30m','24h'].includes(props.period))
function changePeriod(event:Event) {
  const el = event.target as HTMLSelectElement
  const next = el.value
  el.value = isDay.value ? 'day' : props.period
  emit('period',next === 'day' ? localDate() : next)
}
function changeDay(event:Event) {
  const el = event.target as HTMLInputElement
  const day = el.value
  const valid = el.validity.valid
  el.value = props.period
  if (valid && day) emit('period',day)
}
const columns = [
  [['route','接口','接口']],
  [['count','请求','请求']],
  [['avgMs','平均','平均耗时'], ['maxMs','最长','最长耗时'], ['p95Ms','P95','P95'], ['p99Ms','P99','P99']],
  [['bytes','流量','响应流量']],
] as const
const outcomes = [
  ['slow','慢请求','耗时达到 500 毫秒的请求，包含已取消的请求'], ['failed','失败','服务端处理失败'],
  ['rejected','拒绝','未通过请求检查'], ['canceled','取消','请求在完成前被取消'],
] as const
type Column = typeof columns[number][number][0] | typeof outcomes[number][0]
const sort = ref<Column>('count')
const ascending = ref(false)
const scroller = ref<HTMLDivElement>()
const selected = ref<number>()
const routes = computed(() => [...props.traffic.routes].sort((a,b) => {
  const key = sort.value
  if ((key === 'p95Ms' || key === 'p99Ms') && !!a.latencySamples !== !!b.latencySamples) return a.latencySamples ? -1 : 1
  const order = key === 'route' ? a.route.localeCompare(b.route) : a[key]-b[key]
  return (ascending.value ? order : -order) || b.count-a.count || a.route.localeCompare(b.route)
}))
function changeSort(key:Column) {
  ascending.value = sort.value === key ? !ascending.value : key === 'route'
  sort.value = key
  if (scroller.value) scroller.value.scrollTop = 0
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
const peak = computed(() => props.traffic.minutes.reduce((best,m) => m.count > best.count ? m : best))
const unit = computed(() => props.traffic.bucketMinutes === 60 ? '小时' : '分钟')
const latest = computed(() => props.traffic.minutes[props.traffic.minutes.length-1])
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
function slowDetail(r:Traffic['routes'][number]) {
  if (!r.slowCanceled) return ''
  if (r.slowCanceled === r.slow) return r.slow === 1 ? '（已取消）' : '（均已取消）'
  const prefix = r.canceledSamples < r.canceled ? '其中至少' : '其中'
  return '（'+prefix+' '+number(r.slowCanceled)+' 次已取消）'
}
</script>

<template>
  <section class="panel traffic">
    <div class="panel-heading">
      <h2>接口概况</h2>
      <div class="period">
        <span>{{ range }}</span>
        <select :value="isDay ? 'day' : period" aria-label="接口统计时段" :disabled="busy" @change="changePeriod">
          <option value="30m">近 30 分钟</option>
          <option value="24h">近 24 小时</option>
          <option value="day">按日期</option>
        </select>
        <input v-if="isDay" type="date" :value="period" v-bind="historyBounds()" :disabled="busy" aria-label="接口统计日期" @change="changeDay">
      </div>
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
            <i v-if="m.count" :style="{height:m.count/peak.count*100+'%'}">
              <b v-if="m.failed" :style="{height:m.failed/m.count*100+'%'}"/>
            </i>
          </div>
        </div>
        <div class="ticks">
          <span>{{ clock(traffic.minutes[0].started).slice(0,5) }}</span>
          <span v-if="hovered">{{ clock(hovered.started).slice(0,5) }} · {{ number(hovered.count) }} 次 · {{ hovered.failed }} 失败</span>
          <span v-else><template v-if="!isDay">本{{ unit }} {{ number(latest.count) }} 次 · </template>{{ unit }}峰值 {{ number(peak.count) }} 次（{{ clock(peak.started).slice(0,5) }}）</span>
          <span>{{ clock(traffic.ended).slice(0,5) }}</span>
        </div>
      </div>
      <div class="outcomes" role="group" aria-label="按请求结果排序">
        <button v-for="[key,label,hint] in outcomes" :key="key" type="button"
                :aria-label="label" :aria-pressed="sort===key" :title="hint+'，点击排序'"
                :class="{warning:key==='slow' && totals[key],bad:key==='failed' && totals[key]}"
                @click="changeSort(key)">
          {{ label }} {{ number(totals[key]) }}
          <component :is="sort !== key ? ArrowUpDown : ascending ? ArrowUp : ArrowDown" :size="12" aria-hidden="true"/>
        </button>
      </div>
      <div class="routes" ref="scroller">
        <table aria-label="接口明细">
          <thead>
            <tr>
              <th v-for="group in columns" :key="group[0][0]" scope="col"
                  :aria-sort="group.some(([key])=>key===sort) ? (ascending ? 'ascending' : 'descending') : undefined">
                <div :class="{'time-grid':group.length>1}">
                <button v-for="[key,label,full] in group" :key="key" type="button"
                        :title="key==='p95Ms'||key==='p99Ms' ? label+' 估计值，排除取消的请求' : full"
                        :aria-label="full" :aria-pressed="sort===key" @click="changeSort(key)">
                  {{ label }}<component :is="sort !== key ? ArrowUpDown : ascending ? ArrowUp : ArrowDown" :size="12" aria-hidden="true"/>
                </button>
                </div>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in routes" :key="r.route" class="route">
              <td><code>{{ r.route }}</code></td>
              <td>
                {{ number(r.count) }}
                <div class="counts">
                  <template v-for="[key,label] in outcomes" :key="key">
                    <span v-if="r[key]" :class="{warning:key==='slow',bad:key==='failed'}">
                      {{ label }} {{ number(r[key]) }}{{ key==='slow' ? slowDetail(r) : '' }}
                    </span>
                  </template>
                </div>
              </td>
              <td class="duration">
                <div class="time-grid">
                  <span title="平均耗时，包含取消请求">{{ ms(r.avgMs) }}</span>
                  <span title="最长耗时，包含取消请求" :class="{warning:r.slow}">{{ ms(r.maxMs) }}</span>
                  <span v-for="p in [95,99] as const" :key="p" class="quantile"
                        :title="'P'+p+' 估计值 · '+number(r.latencySamples ?? 0)+' 次未取消请求'">
                    {{ r.latencySamples ? ms(p===95?r.p95Ms:r.p99Ms) : '—' }}
                  </span>
                </div>
                <small v-if="r.latencySamples && r.latencySamples < r.count-r.canceled">分位样本 {{ number(r.latencySamples) }}</small>
              </td>
              <td>{{ formatBytes(r.bytes) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <p class="empty-state" v-else>暂无接口请求</p>
  </section>
</template>

<style scoped>
.period {display:flex;align-items:center;flex-wrap:wrap;justify-content:flex-end;gap:6px 10px;min-width:0}
.period select,.period input {width:auto;min-width:0;min-height:32px;padding:4px 8px;font-size:13px;border-radius:8px}
.period input {color-scheme:inherit}
@container (max-width:480px) {
  .traffic .panel-heading {flex-wrap:wrap}
  .period {justify-content:flex-start}
  .period span {display:none}
}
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
.ticks,.outcomes {display:flex; align-items:center; gap:6px 14px; flex-wrap:wrap; font-size:12px; color:var(--muted);}
.ticks {justify-content:space-between; margin-top:5px;}
.outcomes {margin:10px 0 2px; gap:0 16px;}
.warning {color:var(--accent-hover);}
.routes {max-height:320px; overflow:auto; scroll-padding-top:60px;}
table {width:100%; table-layout:fixed; border-collapse:separate; border-spacing:0; text-align:right; font-size:13px;}
th,td {padding:0 6px;}
th:first-child,td:first-child {padding-left:0; text-align:left;}
th:last-child,td:last-child {padding-right:0;}
th:nth-child(2) {width:22%;}
th:nth-child(3) {width:150px;}
th:last-child {width:82px;}
thead {position:sticky; z-index:1; top:0; background:var(--bg-surface); color:var(--muted);}
.traffic :is(th,.outcomes) button {background:none; padding:8px 0; border:0; gap:3px; font-size:12px;}
.traffic :is(th,.outcomes) button:not(.warning,.bad) {color:inherit;}
.traffic :is(th,.outcomes) button:is([aria-pressed=true],:hover) {color:var(--accent-hover);}
.traffic button:focus-visible {outline-offset:-2px;}
button[aria-pressed=false] svg {opacity:.55;}
.time-grid {display:grid;grid-template-columns:repeat(2,minmax(0,1fr));align-items:center;justify-items:end;gap:3px 6px;font-variant-numeric:tabular-nums;}
.traffic th .time-grid button {padding-block:4px;}
.route td {padding-block:8px; border-top:1px solid var(--line); overflow-wrap:anywhere;}
code {display:block; font-size:12px; line-height:1.45; overflow-wrap:anywhere;}
.counts {display:flex; justify-content:flex-end; gap:1px 7px; flex-wrap:wrap; font-size:11px; color:var(--muted);}
.duration span {white-space:nowrap;}
.duration .quantile,.duration small {color:var(--muted);font-size:12px;}
.duration span.warning {color:var(--accent-hover);}
@container (min-width:540px) {
  th:nth-child(3) {width:158px;}
}
@container (max-width:460px) {
  .stats {grid-template-columns:1fr 1fr;}
  .ticks {display:grid; grid-template-columns:1fr 1fr; row-gap:2px;}
  .ticks span:nth-child(2) {grid-area:2 / 1 / 3 / -1; text-align:center;}
  .ticks span:last-child {text-align:right;}
  .outcomes {gap:0 10px;}
  table,thead,tbody {display:block;}
  table {font-size:12px;}
  tr {display:grid; grid-template-columns:1fr 122px 1fr; align-items:start;}
  th,td,th:nth-child(n) {width:auto; padding:0;}
  th:first-child,td:first-child {grid-column:1/-1; text-align:left;}
  th:nth-child(2),td:nth-child(2) {text-align:left;}
  .counts {justify-content:flex-start;}
  .route {border-top:1px solid var(--line); padding:8px 0;}
  .route td {border-top:none; padding:0;}
  .route td:first-child {margin-bottom:5px; color:var(--muted);}
  .routes {scroll-padding-top:94px; max-height:360px;}
}
</style>

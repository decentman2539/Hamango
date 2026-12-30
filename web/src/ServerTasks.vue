<script setup lang="ts">
import {computed} from 'vue'
import {CircleCheck, CircleStop, CircleAlert, CircleX, LoaderCircle, ChevronRight} from '@lucide/vue'
import {scanStateLabels, taskTitle, taskProgress, type CacheStatus} from './library'
import {clock, elapsed, type ServerTask} from './serverDashboard'
const props = defineProps<{tasks:ServerTask[]; updated:number; warm:CacheStatus['warm']}>()
const icons = {done:CircleCheck, warning:CircleAlert, running:LoaderCircle, failed:CircleX, interrupted:CircleAlert, canceled:CircleStop}
const completed = computed(() => props.tasks.filter(t => t.state === 'done').length)
const running = computed(() => props.tasks.filter(t => t.state === 'running').length)
const issues = computed(() => props.tasks.filter(t => ['warning','failed','interrupted'].includes(t.state)).length)
const finishedTime = computed(() => props.tasks.reduce((sum,t) =>
  t.finished && t.state !== 'interrupted' ? sum + Math.max(0,t.finished - t.started) : sum, 0))
function duration(ms:number) {
  return ms < 1000 ? ms+' ms' : ms < 60000 ? (ms/1000).toFixed(1)+' 秒' : elapsed(ms/1000)
}
function started(at:number) {
  const date = new Date(at)
  return date.toDateString() === new Date(props.updated).toDateString() ? clock(at) :
    (date.getMonth()+1)+'/'+date.getDate()+' '+clock(at).slice(0,5)
}
</script>

<template>
  <section class="panel tasks">
    <div class="panel-heading">
      <h2><RouterLink to="/tasks" title="查看全部任务">后台任务<ChevronRight :size="16" aria-hidden="true"/></RouterLink></h2>
      <span v-if="tasks.length" title="最近已结束任务的累计耗时，不含中断任务">累计耗时 {{ duration(finishedTime) }}</span>
    </div>
    <div v-if="warm.running" class="warm">
      封面预热 · {{ warm.checked }} / {{ warm.total }} <span v-if="warm.failed" class="bad">失败 {{ warm.failed }}</span>
      <progress v-if="warm.total" :value="warm.checked" :max="warm.total" aria-label="封面预热"/>
    </div>
    <p v-if="!tasks.length" class="muted">暂无任务记录</p>
    <template v-else>
      <div class="summary">
        <span>最近 {{ tasks.length }} 项</span>
        <span class="good">{{ completed }} 完成</span>
        <span v-if="running" class="running">{{ running }} 运行中</span>
        <span :class="{warning:issues}">{{ issues }} 需关注</span>
      </div>
      <ul>
        <li v-for="task in tasks" :key="task.id" :class="{indexing:task.progress?.phase==='imageIndex' || task.progress?.discovered}">
          <component :is="icons[task.state]" :size="18" :class="task.state" aria-hidden="true"/>
          <div class="info">
            <strong :title="taskTitle(task)">{{ taskTitle(task) }}</strong>
            <div class="meta">
              <time :title="new Date(task.started).toLocaleString()">{{ started(task.started) }}</time>
              <span v-if="task.progress">{{ taskProgress(task.progress,!!task.libraryId) }}</span>
              <span v-else-if="task.issues">{{ task.issues }} 条异常</span>
              <span v-else-if="task.state !== 'interrupted'">{{ duration(Math.max(0,(task.finished || updated)-task.started)) }}</span>
            </div>
          </div>
          <span :class="task.state">{{ scanStateLabels[task.state] }}</span>
        </li>
      </ul>
    </template>
  </section>
</template>

<style scoped>
.summary,.warm {display:flex; align-items:center; gap:6px 14px; flex-wrap:wrap; font-size:13px; color:var(--muted); padding:10px 12px; background:var(--bg-input); border-radius:8px;}
.warm {margin-bottom:8px;}
progress {flex:1; accent-color:var(--accent); max-width:100%; height:6px;}
.summary span:first-child {margin-right:auto;}
.tasks {display:flex; flex-direction:column;}
ul {list-style:none; padding:0; margin:6px 0 0; overflow:auto; max-height:440px; flex:auto;}
li {display:grid; grid-template-columns:18px minmax(0,1fr) auto; align-items:center; gap:10px; padding:10px 0; font-size:13px;}
li:last-child {padding-bottom:0;}
li + li {border-top:1px solid var(--line);}
.info {min-width:0; display:flex; align-items:baseline; gap:10px;}
strong {min-width:0; font-size:14px; font-weight:550; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;}
.meta {min-width:0; flex:none; font-size:12px; color:var(--muted); display:flex; align-items:baseline; gap:10px; white-space:nowrap;}
.meta time {flex:none;}
li>span {white-space:nowrap;}
.done {color:var(--good);}
.warning,.interrupted {color:var(--accent-hover);}
.failed {color:var(--bad);}
.running {color:var(--info);}
.indexing .info {flex-wrap:wrap; row-gap:3px}
.indexing .meta {flex-wrap:wrap; white-space:normal; row-gap:2px; max-width:100%; overflow-wrap:anywhere}
@container (max-width:360px) {
  li {gap:7px; font-size:12px;}
  .info,.meta {gap:6px;}
  strong {font-size:13px;}
  .meta:not(.indexing .meta) {max-width:calc(100% - 36px);}
  .meta span {overflow:hidden; text-overflow:ellipsis;}
  .summary {gap:5px 10px; font-size:12px;}
}
</style>

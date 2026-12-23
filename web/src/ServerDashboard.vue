<script setup lang="ts">
import {computed, ref} from 'vue'
import {BookOpen, Files, HardDrive, LibraryBig, Pause, Play, RefreshCw} from '@lucide/vue'
import {user} from './session'
import {formatBytes} from './library'
import LoadingIndicator from './LoadingIndicator.vue'
import LibraryDistribution from './LibraryDistribution.vue'
import ImageCacheDialog from './ImageCacheDialog.vue'
import ServerResources from './ServerResources.vue'
import ServerTraffic from './ServerTraffic.vue'
import ServerTasks from './ServerTasks.vue'
import {clock, elapsed, number, useServerDashboard} from './serverDashboard'

const {data, busy, auto, error, refresh, toggle, period, loadSnapshot} = useServerDashboard()
const showCache = ref(false)
const totals = computed(() => {
  const sum = {bytes:0, books:0, series:0, pages:0}
  for (const library of data.value?.libraries ?? []) {
    sum.bytes += library.bytes
    sum.books += library.books
    sum.series += library.series
    sum.pages += library.pages
  }
  return sum
})
const cards = computed(() => [
  {label:'漫画占用', value:formatBytes(totals.value.bytes), icon:HardDrive, color:'var(--accent-hover)'},
  {label:'卷册总数', value:number(totals.value.books), icon:BookOpen, color:'var(--success)'},
  {label:'目录系列', value:number(totals.value.series), icon:LibraryBig, color:'var(--purple)'},
  {label:'收录页数', value:number(totals.value.pages), icon:Files, color:'var(--info)'},
])
</script>

<template>
  <div v-if="!user?.admin" class="empty-state">需要管理员权限</div>
  <section v-else class="wrap server-board">
    <div class="board-bar">
      <div class="board-title">
        <h1>服务器看板</h1>
        <span v-if="data && !error" class="uptime"><i/>已运行 {{ elapsed(data.process.uptimeSeconds) }}</span>
      </div>
      <div class="updates">
        <span v-if="data">{{ clock(data.updated) }} 更新</span>
        <button type="button" :aria-label="auto ? '暂停自动刷新' : '开启自动刷新'" @click="toggle">
          <component :is="auto ? Pause : Play" :size="13" aria-hidden="true"/>{{ auto ? '自动刷新 · 10 秒' : '已暂停' }}
        </button>
        <button type="button" class="refresh" aria-label="刷新看板" title="刷新看板" :disabled="busy" @click="refresh">
          <RefreshCw :size="16" aria-hidden="true"/>
        </button>
      </div>
    </div>
    <p v-if="error" role="alert">{{ error }}{{ data ? '，当前显示上次更新的数据' : '' }}</p>
    <LoadingIndicator v-else-if="!data" label="正在加载服务器看板"/>
    <template v-if="data">
      <div class="kpis">
        <div v-for="card in cards" :key="card.label" class="kpi" :style="{'--tint':card.color}">
          <span class="kpi-icon"><component :is="card.icon" :size="22" :stroke-width="1.8" aria-hidden="true"/></span>
          <div>{{ card.label }}<strong>{{ card.value }}</strong></div>
        </div>
      </div>
      <div class="board-grid">
        <LibraryDistribution :libraries="data.libraries" :total-bytes="totals.bytes" :cache-bytes="data.cache.fileBytes"
          @open-cache="showCache = true"/>
        <ServerResources :process="data.process" :indexes="data.indexes" :memory-cache="data.memoryCache"/>
      </div>
      <Teleport to="body">
        <ImageCacheDialog v-if="showCache" @dismiss="showCache = false" @changed="refresh"/>
      </Teleport>
      <div class="board-grid activity">
        <ServerTasks :tasks="data.tasks" :updated="data.updated" :warm="data.cache.warm"/>
        <ServerTraffic :traffic="data.traffic" :period="period" :busy="busy" @period="loadSnapshot"/>
      </div>
    </template>
  </section>
</template>

<style>
.server-board {
  --space: clamp(12px, 1.2vw, 20px);
  --pad: clamp(16px, 1.5vw, 24px);
  --muted: var(--text-secondary);
  --line: var(--border-subtle);
  --good: var(--success);
  --bad: var(--error);
  container-type: inline-size;
  font-variant-numeric: tabular-nums;
  margin: 0 auto;
  max-width: 1760px;
}
.server-board .panel, .server-board .kpi {
  min-width:0;
  padding:var(--pad);
  background:var(--bg-surface);
  border:1px solid var(--line);
  border-radius:var(--radius-lg);
}
.server-board .panel { container-type:inline-size; }
.server-board .panel-heading {
  display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;
  margin-bottom:18px; color:var(--muted); font-size:13px; min-height:30px;
}
.server-board h2 {
  display:flex; align-items:baseline; gap:9px; font-size:17px; line-height:1.4;
  color:var(--text-primary); margin:0; font-weight:650;
}
.server-board h2 a { display:inline-flex; align-items:center; gap:3px; }
.server-board h2 a svg { color:var(--muted); }
.server-board h2 a:hover svg { color:inherit; }
.server-board .panel button { font-size:13px; }
.server-board .muted { color:var(--muted); font-size:13px; }
.server-board .good { color:var(--good); }
.server-board .bad { color:var(--bad); }
</style>

<style scoped>
.board-bar,.board-title,.updates,.uptime { display:flex; align-items:center; flex-wrap:wrap; }
.board-bar { gap:12px; justify-content:space-between; margin:0 0 20px; }
.board-title { gap:14px; align-items:baseline; }
h1 { margin:0; font-size:clamp(22px,2.4cqi,28px); }
.uptime { gap:7px; font-size:13px; line-height:1.4; color:var(--muted); position:relative; padding-left:14px; }
.uptime i { position:absolute; left:0; width:7px; height:7px; border-radius:50%; background:var(--good); box-shadow:0 0 0 4px #61d9bc14; }
.updates { gap:8px; color:var(--muted); font-size:13px; }
.updates span { margin-right:5px; }
.updates button { padding:0 11px; height:34px; font-size:13px; }
.updates .refresh { width:34px; padding:0; }
[role=alert] {color:var(--bad); font-size:14px;}
.kpis,.board-grid {display:grid; gap:var(--space);}
.kpis {grid-template-columns:repeat(4,minmax(0,1fr)); margin-bottom:var(--space);}
.board-grid {grid-template-columns:minmax(0,1.55fr) minmax(340px,1fr);}
.activity {grid-template-columns:minmax(0,1fr) minmax(0,1.45fr); margin-top:var(--space);}
.server-board .kpi {
  display:flex; align-items:center; gap:clamp(12px,1.3cqi,22px); font-size:14px;
  color:var(--muted); background:linear-gradient(115deg,color-mix(in srgb, var(--tint) 5%, transparent),transparent 82%),var(--bg-surface);
}
.kpi-icon {
  display:grid; place-items:center; flex:none; width:44px; height:44px; border-radius:13px;
  color:var(--tint); background:color-mix(in srgb,var(--tint) 11%, transparent);
}
.kpi strong {display:block; font-size:clamp(22px,2.35cqi,32px); line-height:1.28; margin-top:4px; color:var(--text-primary); letter-spacing:-.03em;}
@container (max-width:930px) {
  .board-grid {grid-template-columns:minmax(0,1fr);}
  .server-board .kpi {padding:14px; gap:10px;}
  .kpi-icon {width:35px; height:35px; border-radius:10px;}
  .kpi strong {font-size:20px;}
}
@container (max-width:740px) {
  .kpis {grid-template-columns:repeat(2,minmax(0,1fr));}
  .board-bar {margin-bottom:14px;}
}
@container (max-width:420px) {
  .server-board .kpi {font-size:12px; padding:12px; gap:8px; position:relative;}
  .kpi-icon {position:absolute; right:10px; top:12px; width:18px; height:18px; background:none;}
  .kpi-icon svg {width:17px;}
  .kpi strong {font-size:clamp(18px,5.5cqi,23px); margin-top:7px;}
  .updates {width:100%; font-size:12px; gap:5px;}
  .updates span {margin-right:auto;}
  .updates button {padding:0 8px; font-size:12px;}
}
</style>

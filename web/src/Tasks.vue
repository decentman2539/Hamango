<script setup lang="ts">
import {computed,onMounted,onUnmounted,ref} from 'vue'
import {recentTasks,scan,scanning,scanStateLabels,type ScanJob} from './library'
import {user} from './session'

const reasonLabels: Record<string,string> = {
 unindexed:'尚无索引', changed:'文件变化', analyzer:'解析器更新', retry:'重试解析', forced:'强制重新分析', metadata:'刷新元数据', analysis:'分析卷册'
}
function openReasons(report: ScanJob['report']) {
 return Object.entries(report.openReasons ?? {}).map(([key,count]) => reasonLabels[key] + ' ' + count).join('、')
}
const tasks=ref<ScanJob[]>([])
const scanActive = computed(() => scanning.value || tasks.value.some(task => task.state === 'running'))
const error=ref('')
const loaded=ref(false)
let timer:ReturnType<typeof setTimeout>
const request = new AbortController()
async function refresh(){
 try{
  tasks.value=await recentTasks(false, request.signal)
  error.value=''
 }catch{
  if (!request.signal.aborted) error.value='无法读取后台任务'
 }
 finally{
  if (!request.signal.aborted) {
   loaded.value=true
   timer=setTimeout(refresh,2000)
  }
 }
}
onMounted(()=>{if(user.value?.admin)refresh()})
onUnmounted(()=>{
 request.abort()
 clearTimeout(timer)
})
</script>

<template>
<section class="wrap">
 <div class="row">
  <h1>后台任务</h1>
  <button v-if="user?.admin" :disabled="scanActive" @click="scan()">扫描全部书库</button>
 </div>
 <p v-if="!user?.admin">需要管理员权限</p>
 <p v-else-if="error" role="alert">{{error}}</p>
 <p v-else-if="loaded && !tasks.length">暂无扫描记录</p>
 <article v-for="task in tasks" :key="task.id" class="scan-job">
  <div class="row"><h2>{{task.libraryName ? task.libraryName + (task.kind === 'analysis' ? ' · 分析书库' : task.kind === 'metadata' ? ' · 刷新元数据' : task.kind === 'deep' ? ' · 深度扫描' : ' · 扫描') : '书库扫描'}} #{{task.id}}</h2><strong>{{scanStateLabels[task.state]}}</strong></div>
  <p><time>{{new Date(task.started).toLocaleString()}}</time>
   <span v-if="task.finished && task.state !== 'interrupted'"> · 耗时 {{((task.finished-task.started)/1000).toFixed(2)}} 秒</span></p>
  <p v-if="task.progress" class="scan-progress">
   <template v-if="task.progress.libraryName">{{task.progress.libraryName}} · </template>
   <template v-if="task.progress.phase === 'directories'">检查目录</template>
   <template v-else-if="task.progress.phase === 'archives'">
    归档 {{task.progress.processed}} / {{task.progress.total}}
    <progress :value="task.progress.processed" :max="task.progress.total" aria-label="归档处理进度"/>
   </template>
   <template v-else>更新书目</template>
  </p>
  <p v-if="task.state==='done'||task.state==='warning'">书库共 {{task.report.books}} 本，<template v-if="task.report.directories">检查 {{task.report.directories}} 个目录，</template>打开 {{task.report.opened}} 个归档<span v-if="task.report.openReasons">（{{openReasons(task.report)}}）</span></p>
  <ul v-if="task.report.errors?.length"><li v-for="(detail,i) in task.report.errors" :key="i">{{detail}}</li></ul>
  <p v-if="task.libraryRemoved">书库已移除</p>
  <button v-else-if="['warning','failed','interrupted'].includes(task.state)" :disabled="scanActive" @click="scan(true, task.libraryId, task.kind)">{{task.kind === 'analysis' ? '重试书库分析' : task.kind === 'metadata' ? '重试元数据刷新' : task.kind === 'deep' ? '重试深度扫描' : task.libraryId ? '重新扫描当前书库' : '重新扫描全部书库'}}</button>
 </article>
</section>
</template>
<style scoped>
.scan-job {padding: 16px 0; border-bottom: 1px solid #393939}
.scan-job h2 {font-size: 18px; margin: 0}
.scan-job li {overflow-wrap: anywhere}
.scan-progress {overflow-wrap: anywhere}
.scan-progress progress {display: block; width: min(100%, 24rem); margin-top: 6px}
@media (max-width: 600px) {
  .row {flex-wrap: wrap; gap: 8px}
  .scan-job h2 {overflow-wrap: anywhere}
}
</style>

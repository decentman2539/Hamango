<script setup lang="ts">
import {computed,onMounted,onUnmounted,ref} from 'vue'
import {recentTasks,scan,scanning,type ScanJob} from './library'
import {user} from './session'

const tasks=ref<ScanJob[]>([])
const scanActive = computed(() => scanning.value || tasks.value.some(task => task.state === 'running'))
const error=ref('')
const loaded=ref(false)
const labels:Record<ScanJob['state'],string>={
 running:'运行中',done:'已完成',warning:'部分文件失败',failed:'失败',interrupted:'服务重启时中断'
}
let timer:ReturnType<typeof setTimeout>
let disposed=false
async function refresh(){
 try{
  tasks.value=await recentTasks()
  error.value=''
 }catch{error.value='无法读取后台任务'}
 finally{
  loaded.value=true
  if(!disposed)timer=setTimeout(refresh,2000)
 }
}
onMounted(()=>{if(user.value?.admin)refresh()})
onUnmounted(()=>{disposed=true;clearTimeout(timer)})
</script>

<template>
<section class="wrap">
 <div class="row">
  <h1>后台任务</h1>
  <button v-if="user?.admin" :disabled="scanActive" @click="scan">扫描书库</button>
 </div>
 <p v-if="!user?.admin">需要管理员权限</p>
 <p v-else-if="error" role="alert">{{error}}</p>
 <p v-else-if="loaded && !tasks.length">暂无扫描记录</p>
 <article v-for="task in tasks" :key="task.id" class="scan-job">
  <div class="row"><h2>书库扫描 #{{task.id}}</h2><strong>{{labels[task.state]}}</strong></div>
  <p><time>{{new Date(task.started).toLocaleString()}}</time>
   <span v-if="task.finished"> · 耗时 {{((task.finished-task.started)/1000).toFixed(2)}} 秒</span></p>
  <p v-if="task.state==='done'||task.state==='warning'">书库共 {{task.report.books}} 本，本次打开 {{task.report.opened}} 个归档</p>
  <ul v-if="task.report.errors?.length"><li v-for="(detail,i) in task.report.errors" :key="i">{{detail}}</li></ul>
  <button v-if="['warning','failed','interrupted'].includes(task.state)" :disabled="scanActive" @click="scan">重新扫描</button>
 </article>
</section>
</template>
<style scoped>
.scan-job{padding:16px 0;border-bottom:1px solid #393939}.scan-job h2{font-size:18px;margin:0}.scan-job li{overflow-wrap:anywhere}
</style>

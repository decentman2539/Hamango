<script setup lang="ts">
import {computed, nextTick, onMounted, onUnmounted, ref, shallowRef, watch} from 'vue'
import {BookOpen, Download, ExternalLink, Search} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import CopyButton from './CopyButton.vue'

interface Parameter {
  name:string
  in:'path'|'query'
  required:boolean
  description:string
  example?:number|string
  schema:{type:string}
}
interface Operation {
  summary:string
  description?:string
  tags:string[]
  parameters:Parameter[]
  requestBody?:{content:Record<string,{example?:unknown}>}
  responses:Record<string,{description:string; content?:Record<string,{example?:unknown}>}>
  'x-order':number
  'x-access':string
  security?:Record<string,string[]>[]
}
interface Endpoint extends Operation {
  path:string
  method:string
  key:string
  group:string
  keywords:string
}

defineProps<{standalone?:boolean}>()
const url=location.origin+'/api/openapi.json'
const endpoints=shallowRef<Endpoint[]>([])
const failed=ref(false)
const filter=ref(''), group=ref(''), selected=ref('GET /api/libraries')
const list=ref<HTMLElement>(), detail=ref<HTMLElement>()
const controller=new AbortController()
async function load() {
  failed.value=false
  try {
    const response=await fetch(url,{signal:controller.signal,credentials:'omit'})
    if(!response.ok) throw Error()
    const doc:{paths:Record<string,Record<string,Operation>>}=await response.json()
    endpoints.value=Object.entries(doc.paths).flatMap(([path,methods])=>Object.entries(methods).map(([verb,op])=>{
      const method=verb.toUpperCase()
      const key=method+' '+path
      const group=op.tags[0]
      const keywords=[key,group,op.summary,op.description,op['x-access'],...op.parameters.map(p=>p.name+' '+p.description),
        ...Object.values(op.responses).map(r=>r.description), JSON.stringify(op.requestBody?.content)].join(' ').toLowerCase()
      return {...op,method,path,key,group,keywords}
    })).sort((a,b)=>a['x-order']-b['x-order'])
    if(!endpoints.value.length) throw Error()
  } catch {failed.value=true}
}
onMounted(load)
onUnmounted(()=>controller.abort())
const groups=computed(()=>[...new Set(endpoints.value.map(item=>item.group))])
// Match copied request URLs locally. Never send search terms or query values to the server.
function matches(item:Endpoint, word:string) {
  if (/^(get|post|put|patch|delete)$/.test(word)) return item.method.toLowerCase()===word
  if (!word.startsWith('/api/')) return item.keywords.includes(word)
  if (item.path.startsWith(word)) return true
  const request=word.split('/'), pattern=item.path.split('/')
  return pattern.length===request.length && pattern.every((part,i)=>
    part===request[i] || (part.startsWith('{') && request[i]))
}
const results=computed(()=>{
  const words=filter.value.trim().toLowerCase().split(/\s+/).map(word=>
    word.replace(/^https?:\/\/[^/]+/,'').split(/[?#]/,1)[0])
  return endpoints.value.filter(item=>(!group.value||item.group===group.value) &&
    words.every(word=>matches(item,word)))
})
const active=computed(()=>results.value.find(item=>item.key===selected.value)??results.value[0])
const responseExample=computed(()=>JSON.stringify(active.value?.responses['200']?.content?.['application/json']?.example,null,2))
watch([group,filter],()=>{selected.value=''; if(list.value) list.value.scrollTop=0})
watch(active,()=>{if(detail.value) detail.value.scrollTop=0})
async function select(key:string) {
  selected.value=key
  await nextTick()
  if(list.value && detail.value && detail.value.offsetTop>list.value.offsetTop+10) {
    detail.value.scrollIntoView({block:'start'})
  }
}

function curl(op:Endpoint) {
  const options=['curl -sS']
  if(op.method!=='GET') options.push('-X '+op.method)
  if(!op.security) options.push('-H "X-API-Key: $HAMANGO_API_KEY"')
  else if(op.security.length) options.push('-b "hamango_session=$HAMANGO_SESSION"')
  const body=op.requestBody?.content
  if(body) {
    const mime=body['application/json']?'application/json':Object.keys(body)[0]
    options.push("-H 'Content-Type: "+mime+"'")
    options.push(mime==='application/json'?"--data '"+JSON.stringify(body[mime].example)+"'":"--data-binary @FILE")
  }
  let path=op.path
  const params=new URLSearchParams()
  for(const p of op.parameters) {
    const value=String(p.example??(p.in==='query'&&p.schema.type==='integer'?1:p.name.toUpperCase()))
    if(p.in==='path') path=path.replace('{'+p.name+'}',encodeURIComponent(value))
    else if(p.required || p.example!=null) params.append(p.name,value)
  }
  options.push("'"+location.origin+path+(params.size?'?'+params:'')+"'")
  return options.join(' '+String.fromCharCode(92)+'\n  ')
}
</script>
<template>
  <section class="api-docs" :class="{standalone}">
    <div class="doc-heading">
      <template v-if="standalone">
        <img class="brand-logo" src="/logo.svg" alt=""><h1>Hamango API 文档</h1>
      </template>
      <template v-else><BookOpen :size="20"/><h2>API 文档</h2></template>
      <span v-if="endpoints.length" aria-live="polite">{{results.length}} 个接口</span>
      <div class="doc-actions">
        <a v-if="!standalone" href="/api/docs" target="_blank" rel="noopener"><ExternalLink :size="15"/>独立文档</a>
        <a :href="url" download="hamango-openapi.json"><Download :size="15"/>下载 OpenAPI</a>
      </div>
    </div>
    <div class="spec-link">
      <a :href="url">{{url}}</a>
      <CopyButton :text="url" label="复制 OpenAPI 地址" compact/>
    </div>
    <p v-if="failed" role="alert">无法加载接口文档 <button @click="load">重试加载文档</button></p>
    <LoadingIndicator v-else-if="!endpoints.length" label="正在加载接口文档"/>
    <template v-else>
      <div class="tools">
        <label><Search :size="17"/><input v-model="filter" type="search" aria-label="搜索接口" placeholder="搜索接口、路径或参数，如 GET 推荐"></label>
        <select v-model="group" aria-label="接口分组">
          <option value="">全部分组</option>
          <option v-for="name in groups" :key="name">{{name}}</option>
        </select>
      </div>
      <div v-if="!active" class="empty-state"><p>没有匹配的接口</p><button @click="filter='';group=''">清除筛选</button></div>
      <div v-else class="browser">
        <div ref="list" class="operation-list" role="group" aria-label="接口列表">
          <button v-for="op in results" :key="op.key" :aria-pressed="active.key===op.key" @click="select(op.key)">
            <span class="verb" :data-verb="op.method">{{op.method}}</span>
            <span>{{op.summary}}<code>{{op.path}}</code></span>
          </button>
        </div>
        <section ref="detail" class="operation" aria-label="接口详情">
          <div class="operation-title"><h3>{{active.summary}}</h3><span>{{active['x-access']}}</span></div>
          <div class="path"><span class="verb" :data-verb="active.method">{{active.method}}</span><code>{{active.path}}</code><CopyButton :text="active.path" label="复制路径" compact/></div>
          <p v-if="active.description">{{active.description}}</p>
          <p v-if="!active.security">将密钥设为环境变量 <code>HAMANGO_API_KEY</code>，通过 <code>X-API-Key</code> 请求头发送。</p>
          <p v-else-if="active.security.length">仅接受登录会话。示例中的 <code>HAMANGO_SESSION</code> 为会话 Cookie 的值。</p>
          <div class="example">
            <strong>请求示例</strong>
            <CopyButton :text="curl(active)" label="复制 cURL"/>
            <pre>{{curl(active)}}</pre>
          </div>
          <template v-if="active.parameters.length">
            <h4>请求参数</h4>
            <div v-for="p in active.parameters" :key="p.in+p.name" class="param">
              <code>{{p.name}}<b v-if="p.required" title="必填">*</b></code>
              <span>{{p.in==='path'?'路径':'查询'}}{{p.schema.type==='array'?' · 可重复':''}}{{p.required?' · 必填':''}}</span>
              <span>{{p.description}}</span>
            </div>
          </template>
          <template v-if="responseExample">
            <h4>响应示例</h4>
            <pre class="response-sample">{{responseExample}}</pre>
          </template>
          <h4>响应状态</h4>
          <div v-for="(result,status) in active.responses" :key="status" class="response">
            <code :class="{success:String(status).startsWith('2')}">{{status}}</code>{{result.description}}
          </div>
        </section>
      </div>
    </template>
  </section>
</template>
<style scoped>
.api-docs {min-width:0}
.standalone {max-width:1440px;margin:auto;padding:24px clamp(16px,3vw,40px)}
.doc-heading,.operation-title,.path,.tools {display:flex;align-items:center;gap:10px}
.doc-heading {color:var(--accent);flex-wrap:wrap;gap:8px}
.doc-heading h1,.doc-heading h2 {font-size:18px;margin:0;color:var(--text-primary)}
.doc-heading h1 {font-size:21px}
.doc-heading span,.doc-heading a {font-size:13px;color:var(--text-secondary)}
.doc-actions {display:flex;gap:16px;align-items:center;margin-left:auto}
.doc-heading a {display:flex;align-items:center;gap:5px}
.doc-heading a:hover {color:var(--accent)}
.spec-link {display:flex;align-items:center;color:var(--text-secondary);font:13px/1.5 monospace;overflow-wrap:anywhere;margin-top:4px}
.spec-link :deep(button) {flex-shrink:0}
.tools {margin:12px 0}
.tools label {position:relative;flex:1;min-width:0}
.tools label svg {position:absolute;left:12px;top:50%;transform:translateY(-50%);color:var(--text-secondary)}
.tools input,.tools select {font-size:14px;height:40px}
.tools input {width:100%;padding-left:38px}
.browser {display:grid;grid-template-columns:minmax(275px,34%) minmax(0,1fr);border:1px solid var(--border-subtle);background:var(--bg-surface);border-radius:var(--radius-lg);overflow:hidden}
.operation-list,.operation {min-width:0;height:clamp(440px,60vh,720px);overflow-y:auto;scrollbar-gutter:stable}
@media(min-width:851px) {
 .standalone .operation-list,.standalone .operation {height:max(400px,calc(100dvh - 180px))}
}
.operation-list {border-right:1px solid var(--border-subtle);padding:6px}
.operation-list button {display:grid;grid-template-columns:54px minmax(0,1fr);align-items:start;text-align:left;width:100%;font-size:14px;background:none;border:0;padding:10px 8px;gap:10px}
.operation-list button:hover {background:var(--bg-hover)}
.operation-list button[aria-pressed=true] {background:var(--accent-soft);box-shadow:inset 3px 0 var(--accent)}
.operation-list code {display:block;font-size:12px;color:var(--text-secondary);overflow-wrap:anywhere;margin-top:3px}
.verb {font:bold 11px/21px monospace;border-radius:5px;text-align:center;min-width:54px;color:var(--info);background:#7daaff18}
.verb[data-verb=GET] {color:var(--success);background:#42dba418}
.verb[data-verb=DELETE] {color:var(--error);background:#f871711a}
.verb[data-verb=PUT],.verb[data-verb=PATCH] {color:var(--accent-hover);background:var(--accent-soft)}
.operation {padding:20px;overflow-wrap:anywhere;font-size:13px}
.operation-title {justify-content:space-between}
.operation-title h3 {font-size:17px;margin:0}
.operation-title span {color:var(--text-secondary);white-space:nowrap}
.path {margin:10px 0;gap:8px;color:var(--text-primary);font-size:14px}
.path :deep(button) {margin-left:auto;flex-shrink:0}
.operation p {color:var(--text-secondary);margin:10px 0}
.operation p code {color:var(--text-primary)}
.example {display:grid;align-items:center;grid-template-columns:1fr auto;padding:7px 10px 12px 14px;background:var(--bg-canvas);border-radius:var(--radius-md)}
.response-sample {background:var(--bg-canvas);padding:12px 14px;border-radius:var(--radius-md)}
.example pre,.response-sample {grid-column:1/-1;white-space:pre-wrap;margin:8px 0 0;color:var(--text-secondary);min-width:0;line-height:1.65;user-select:all}
.operation h4 {margin:18px 0 6px;font-size:14px}
.param,.response {display:grid;gap:8px;grid-template-columns:minmax(108px,23%) 96px minmax(0,1fr);padding:7px 0;border-top:1px solid var(--border-subtle);color:var(--text-secondary)}
.param code,.response .success {color:var(--text-primary)}
.param b {color:var(--accent)}
.response {grid-template-columns:36px minmax(0,1fr)}
@media(max-width:850px) {
 .browser {grid-template-columns:minmax(0,1fr)}
 .operation-list {height:auto;max-height:32vh;border-right:0;border-bottom:1px solid var(--border-subtle)}
 .operation {padding:14px;height:auto;scroll-margin-top:12px;scrollbar-gutter:auto}
}
@media(max-width:600px) {
 .standalone {padding-block:16px}
 .doc-heading h1 {font-size:17px}
 .doc-actions {margin-left:0}
 .spec-link {font-size:12px}
 .tools {flex-wrap:wrap;gap:6px}
 .tools label {flex-basis:100%}
 .tools select {max-width:100%;width:100%}
 .param {grid-template-columns:1fr auto;row-gap:4px}
 .param span:last-child {grid-column:1/-1}
 .path {font-size:12px}
 .doc-heading a {font-size:12px}
}
</style>

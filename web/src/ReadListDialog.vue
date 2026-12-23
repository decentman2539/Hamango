<script setup lang="ts">
import {computed,onMounted,onUnmounted,ref} from 'vue'
import {BookPlus, LockKeyhole, Plus, Trash2, UsersRound} from '@lucide/vue'
import AdminDialog from './AdminDialog.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {message} from './library'
import {appendRequest,getSummaries,saveReadList,type ListSummary} from './readlists'

const props = defineProps<{list?:ListSummary; books?:string[]}>()
const emit = defineEmits<{dismiss:[]; saved:[id:number]; joined:[text:string]; deleted:[]; conflict:[]}>()
const name = ref(props.list?.name ?? '')
const shared = ref(props.list?.public ?? false)
const choosing = ref(!!props.books)
const options = ref<ListSummary[]>()
const busy = ref(false), removing = ref(false), error = ref('')
const title = computed(()=>choosing.value ? '加入书单' : props.list ? '书单设置' : '新建书单')
const controller = new AbortController()
onUnmounted(()=>controller.abort())
onMounted(async()=>{
  if (!choosing.value) return
  try {
    options.value = (await getSummaries(undefined,controller.signal)).filter(x=>x.owned)
    if (!options.value.length) choosing.value = false
  } catch {
    error.value = '读取书单失败，请重新打开'
  }
})
async function submit(target?:ListSummary) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  const {list,books} = props
  try {
    if (!list && !target) {
      const created = await saveReadList({id:0,revision:0,name:name.value.trim(),public:shared.value,books:books ?? []})
      if (controller.signal.aborted) return
      if (books) emit('joined','已加入「'+created.name+'」')
      else emit('saved',created.id)
      return
    }
    const response = list
      ? await fetch('/api/readlists/'+list.id+'?revision='+list.revision,removing.value ? {method:'DELETE'} : {
        method:'PATCH',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:name.value.trim(),public:shared.value})})
      : await appendRequest(target!,books!)
    if (controller.signal.aborted) return
    if (!response.ok) {
      if (response.status===409 || response.status===404) {
        message.value = '书单已变更，请重新操作'
        emit('conflict')
        emit('dismiss')
        return
      }
      throw Error((await response.text()).trim() || '保存失败，请重试')
    }
    if (removing.value) emit('deleted')
    else if (list) emit('saved',list.id)
    else {
      const {added} = await response.json()
      if (!controller.signal.aborted) emit('joined',added ? '已加入「'+target!.name+'」 · '+added+' 本' : '所选漫画已在这份书单中')
    }
  } catch(e) {
    error.value = e instanceof TypeError ? '连接失败，请重试' : (e as Error).message
  } finally { busy.value = false }
}
</script>

<template>
  <AdminDialog :title="title" :busy="busy" @dismiss="emit('dismiss')">
    <div class="editor">
      <template v-if="choosing">
        <LoadingIndicator v-if="!options && !error" label="正在加载书单"/>
        <button class="add" :disabled="busy" @click="choosing=false; error=''"><Plus :size="18"/>新建书单</button>
        <div class="targets">
          <button v-for="item in options" :key="item.id" :disabled="busy" @click="submit(item)">
            <component :is="item.public ? UsersRound : LockKeyhole" :size="16"/>
            <span>{{ item.name }}</span><small>{{item.count}} 本</small>
          </button>
        </div>
      </template>
      <template v-else-if="removing">
        <strong>删除「{{list?.name}}」？</strong>
        <p>书库中的漫画和阅读进度都会保留。</p>
        <div class="buttons">
          <button :disabled="busy" @click="removing=false;error=''">取消</button>
          <button :disabled="busy" class="danger" @click="submit()">确认删除</button>
        </div>
      </template>
      <form v-else @submit.prevent="submit()">
        <label>书单名称
          <input v-model="name" autofocus :disabled="busy" required placeholder="例如：周末想读的短篇">
        </label>
        <button type="button" class="privacy" role="switch" aria-label="公开给其他读者" :aria-checked="shared" :disabled="busy" @click="shared=!shared">
          <component :is="shared ? UsersRound : LockKeyhole" :size="20"/>
          <span>公开给其他读者<small>{{shared ? '本站读者只能看到有权阅读的漫画' : '仅自己可见，之后可以更改'}}</small></span>
          <i/>
        </button>
        <div class="buttons">
          <button v-if="list" type="button" :disabled="busy" class="delete" @click="removing=true;error=''"><Trash2 :size="16"/>删除书单</button>
          <button type="button" :disabled="busy" @click="options?.length ? choosing=true : emit('dismiss')">{{options?.length?'返回':'取消'}}</button>
          <button class="primary" :disabled="busy || !name.trim()">
            <BookPlus v-if="books" :size="16"/>{{list ? '保存' : books ? '创建并加入' : '创建书单'}}
          </button>
        </div>
      </form>
      <p role="alert" v-if="error">{{error}}</p>
    </div>
  </AdminDialog>
</template>

<style scoped>
.editor {padding:18px; font-size:14px}
input {width:100%; margin-top:6px}
.buttons {display:flex; justify-content:flex-end; flex-wrap:wrap; gap:8px}
.buttons button {padding:8px 12px}
.buttons .delete {color:var(--danger); margin-right:auto; padding-inline:0; background:none; border-color:transparent}
.danger {color:white; background:#bb2943}
.privacy,.targets button,.add {display:flex; text-align:left; width:100%; justify-content:flex-start; gap:12px; padding:12px; border:0}
.privacy {background:var(--bg-canvas); margin:16px 0 22px}
small {display:block; font-size:12px; color:var(--text-secondary); margin-top:2px}
button span {min-width:0; flex:1}
button svg {flex:none; color:var(--text-muted)}
.privacy i {flex:none; padding:3px; width:34px; border-radius:12px; background:var(--text-muted)}
.privacy i:before {display:block; content:''; width:14px; height:14px; background:white; border-radius:50%}
.privacy[aria-checked=true] i {background:var(--accent)}
.privacy[aria-checked=true] i:before {transform:translateX(14px)}
.add,.add svg {background:var(--accent-soft);color:var(--accent-hover)}
.targets {margin-top:8px; max-height:52dvh; overflow:auto}
[role=alert] {color:var(--danger); margin:12px 0 0}
@media(max-width:400px){.editor{padding:14px}.buttons button{padding-inline:8px}}
</style>

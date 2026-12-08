<script setup lang="ts">
import {nextTick,ref} from 'vue'
import LibraryPermissions from './LibraryPermissions.vue'
import {useRouter} from 'vue-router'
import {user} from './session'
import {libraries, type LibrarySource} from './library'

const name=ref('')
const path=ref('')
const error=ref('')
const saving=ref(false)
const router=useRouter()

const editing = ref<number>()
const draft = ref('')
const renameError = ref('')
const renaming = ref(false)
const nameInputs = ref<HTMLInputElement[]>([])

let renameButton: HTMLButtonElement | null = null

async function closeRename() {
  const button = renameButton
  const active = document.activeElement
  const restoreFocus = active === document.body || !!active?.closest('.rename')
  editing.value = undefined
  await nextTick()
  if (restoreFocus) button?.focus()
}

async function editName(library: LibrarySource, event: MouseEvent) {
  renameButton = event.currentTarget as HTMLButtonElement
  editing.value = library.id
  draft.value = library.name
  renameError.value = ''
  await nextTick()
  nameInputs.value[0]?.select()
}

async function saveName(id:number) {
  if (renaming.value) return
  const editor = user.value
  renaming.value = true
  renameError.value = ''
  try {
    const response = await fetch('/api/libraries/'+id, {
      method:'PATCH',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:draft.value})
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存书库名称，请重试')
    const updated = await response.json()
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? updated : source)
    renaming.value = false
    await closeRename()
  } catch (e) {
    renameError.value = e instanceof Error ? e.message : '无法保存书库名称'
  } finally {
    renaming.value = false
  }
}

async function addLibrary() {
  if (saving.value) return
  error.value=''
  saving.value=true
  const origin = router.currentRoute.value
  const creator = user.value
  try {
    const response=await fetch('/api/libraries',{
      method:'POST',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:name.value,path:path.value})
    })
    if(!response.ok) throw Error((await response.text()).trim() || '无法添加书库，请重试')
    const library: LibrarySource = await response.json()
    if (user.value !== creator) return
    libraries.value = [...libraries.value.filter(source => source.id !== library.id), library]
    if (router.currentRoute.value === origin) await router.push('/library/'+library.id)
  } catch(e) {
    error.value=e instanceof Error?e.message:'无法添加书库'
  } finally {
    saving.value=false
  }
}
</script>

<template>
<section class="wrap">
  <h1>管理书库</h1>
  <ul class="lists"><li v-for="library in libraries" :key="library.id">
    <form v-if="editing===library.id" class="rename" @submit.prevent="saveName(library.id)">
      <input ref="nameInputs" v-model="draft" aria-label="新书库名称" required :disabled="renaming" @keydown.esc="closeRename()">
      <button :disabled="renaming || !draft.trim()">保存</button>
      <button type="button" :disabled="renaming" @click="closeRename()">取消</button>
      <span v-if="renameError" role="alert">{{renameError}}</span>
    </form>
    <RouterLink v-if="editing!==library.id" :to="'/library/'+library.id">{{library.name}}</RouterLink>
      <button v-if="user?.admin" v-show="editing!==library.id" :disabled="renaming" @click="editName(library,$event)">重命名</button>
  </li></ul>
  <form v-if="user?.admin" class="library-form" @submit.prevent="addLibrary">
    <h2>添加书库</h2>
    <label>书库名称<input v-model="name" required></label>
    <label>服务器上的绝对目录<input v-model="path" required placeholder="/books/comics"></label>
    <button :disabled="saving">{{saving?'正在扫描…':'添加并扫描'}}</button>
    <p v-if="error" role="alert">{{error}}</p>
  </form><LibraryPermissions v-if="user?.admin"/>
</section>
</template>

<style scoped>
.lists a, .library-form [role="alert"] { overflow-wrap:anywhere }
.lists li,.rename { display:flex;align-items:center;gap:.6rem;flex-wrap:wrap }
.rename input { min-width:0;max-width:100% }
</style>

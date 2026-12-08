<script setup lang="ts">
import {computed, onMounted, ref} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {books,message,coverURL} from './library'
import {user} from './session'
import {getReadLists,saveReadList,type ReadList} from './readlists'

const route = useRoute()
const router = useRouter()
const lists = ref<ReadList[]>([])
const loaded = ref(false)
const busy = ref(false)
const newName = ref('')
const addition = ref('')
const selected = computed(() => lists.value.find(list => list.id === Number(route.params.id)))
const byID = computed(() => new Map(books.value.map(book => [book.id,book])))
const available = computed(() => books.value.filter(book => !selected.value?.books.includes(book.id)))

async function refresh() {
  lists.value = await getReadLists()
  loaded.value = true
}
onMounted(async () => {
  try { await refresh() } catch { message.value = '无法加载阅读列表' }
})

async function save(list: ReadList) {
  busy.value = true
  try {
    const saved = await saveReadList(list)
    await refresh()
    newName.value = ''
    addition.value = ''
    await router.push('/readlists/'+saved.id)
  } catch(e) {
    message.value = e instanceof Error ? e.message : '无法保存阅读列表'
    await refresh()
  } finally { busy.value = false }
}

function create() {
  return save({id:0,revision:0,name:newName.value,books:[]})
}

function reorder(index:number, offset:number) {
  const list = selected.value
  if (!list) return
  const updated = [...list.books]
  const target = index + offset
  if (target < 0 || target >= updated.length) return
  ;[updated[index], updated[target]] = [updated[target], updated[index]]
  return save({...list,books:updated})
}
</script>

<template>
<div class="wrap">
  <template v-if="!route.params.id">
    <h1>阅读列表</h1>
    <form v-if="user?.admin" class="actions" @submit.prevent="create">
      <label>列表名称 <input v-model="newName" required></label>
      <button :disabled="busy || !newName.trim()">创建列表</button>
    </form>
    <ul class="lists"><li v-for="list in lists" :key="list.id">
      <RouterLink :to="'/readlists/'+list.id">{{list.name}} · {{list.books.length}} 本书</RouterLink>
    </li></ul>
    <p v-if="loaded && !lists.length">暂无阅读列表</p>
  </template>
  <template v-else-if="selected">
    <RouterLink to="/readlists">← 阅读列表</RouterLink>
    <h1>{{selected.name}}</h1>
    <form v-if="user?.admin" class="actions" @submit.prevent="save({...selected,books:[...selected.books,addition]})">
      <label>卷册 <select v-model="addition" required><option value="" disabled>选择书籍</option>
        <option v-for="book in available" :key="book.id" :value="book.id">{{book.series}} · {{book.title}}</option>
      </select></label><button :disabled="busy || !addition">添加卷册</button>
    </form>
    <ol class="lists"><li v-for="(id,i) in selected.books" :key="id">
      <div class="actions"><template v-if="byID.has(id)">
        <img :src="coverURL(byID.get(id)!)" alt="" width="48">
        <RouterLink :to="'/book/'+id+'/read?list='+selected.id">{{byID.get(id)?.title}}</RouterLink>
      </template><span v-else>书籍已移出书库</span>
      <template v-if="user?.admin">
        <button :disabled="busy || i===0" @click="reorder(i,-1)">上移</button>
        <button :disabled="busy || i===selected.books.length-1" @click="reorder(i,1)">下移</button>
        <button :disabled="busy" @click="save({...selected,books:selected.books.filter(book=>book!==id)})">移出</button>
      </template></div>
    </li></ol>
    <p v-if="!selected.books.length">列表中暂无卷册</p>
  </template>
  <p v-else-if="loaded">阅读列表不存在</p>
</div>
</template>

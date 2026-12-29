<script setup lang="ts">
import {enterPanel, useDismissOutside} from './dismissOutside'
import {computed, defineAsyncComponent, nextTick, ref, shallowRef, watch} from 'vue'
import {useRoute, useRouter, type LocationQueryRaw} from 'vue-router'
import {ScanSearch, Search, Tag, X} from '@lucide/vue'
import {filterValues, loadTagPage, tagScope, toggleTag} from './shelfFilters'

const props = defineProps<{collections?:boolean; label?:string; placeholder?:string}>()
const optionId = props.collections ? 'collection-tag-' : 'tag-'
const route = useRoute(), router = useRouter()
const path = computed(() => props.collections || route.meta.shelfSearch ? route.path : '/search')
const query = computed(() => route.path === path.value ? route.query : {})
const scope = computed(() => route.meta.shelfSearch ? tagScope(route.params) : '')
const title = computed(() => typeof query.value.q === 'string' ? query.value.q : '')
const chips = computed(() => (['tag', 'excludeTag'] as const).flatMap(key =>
  filterValues(query.value, key).map(name => ({key, name}))))
const input = ref<HTMLInputElement>()
const chipList = ref<HTMLElement>()
const draft = ref('')
const editing = ref(false)
const composing = ref(false)
const term = computed(() => editing.value && !composing.value ? draft.value.trim() : '')
const active = ref(-1)
const failed = ref(false)
const choices = ref<{name:string; alias?:string; count:number}[]>([])
const options = computed(() => choices.value.filter(item => !chips.value.some(chip => chip.name === item.name)))
const match = ref('')
const remaining = ref('')
const ImageSearch = defineAsyncComponent(()=>import('./ImageSearch.vue'))
// undefined collapses the panel; null shows the picker without a query.
const picture = shallowRef<File | null>()
const pictureButton = ref<HTMLButtonElement>()
useDismissOutside(() => picture.value !== undefined,
  () => [pictureButton.value?.form, document.getElementById('image-search-panel')],
  () => dismissPicture(false))
let returnFocus:HTMLElement | undefined
let returnTop = 0
function showPicture(file:File | null) {
  if (picture.value === undefined) {
    returnFocus = file ? input.value : pictureButton.value
    returnTop = window.scrollY
  }
  editing.value = false
  picture.value = file
  window.scrollTo(0,0)
}
function dismissPicture(focus = true) {
  if (picture.value === undefined) return
  picture.value = undefined
  editing.value = false
  if (!focus) return
  returnFocus?.focus({preventScroll:true})
  // Let Vue remove the panel before the browser anchors the shelf.
  nextTick(()=>window.scrollTo(0,returnTop))
}
function paste(event:ClipboardEvent) {
  if (props.collections || !event.clipboardData) return
  const file = Array.from(event.clipboardData.files).find(file=>file.type.startsWith('image/'))
  if (!file) return
  event.preventDefault()
  showPicture(file)
}
watch(()=>route.fullPath,()=>{ picture.value = undefined })

watch([() => route.path, title], () => {
  if (props.collections && editing.value && draft.value.trim() === title.value) return
  draft.value = title.value
  editing.value = false
}, {immediate:true})

// Keep live collection filtering while suggestions are open. A selected
// tag replaces its typed token, even if the debounced search has already run.
watch([draft, composing, editing], ([value, ime, active], _, cleanup) => {
  if (!props.collections || ime || !active || value.trim() === title.value) return
  const timer = window.setTimeout(() => {
    router.replace({path:path.value, query:{...query.value, q:value.trim() || undefined, page:undefined}})
  }, 280)
  cleanup(() => clearTimeout(timer))
})
watch([term, scope], ([text, params], _, cleanup) => {
  active.value = -1
  choices.value = []
  failed.value = false
  if (!text) return
  const request = new AbortController()
  const timer = window.setTimeout(async () => {
    try {
      // Prefer a whole alias with spaces. A trailing token can also follow a title.
      let token = text
      let page = await loadTagPage(params, token, '', request.signal)
      const last = text.match(/\s+(\S+)$/)
      if (!page.items.length && last) {
        token = last[1]
        page = await loadTagPage(params, token, '', request.signal)
      }
      if (request.signal.aborted) return
      match.value = token
      remaining.value = token === text ? (props.collections ? '' : title.value) : text.slice(0,-token.length).trim()
      choices.value = page.items.map(name => ({name,alias:page.aliases?.[name],count:page.counts[name]}))
    } catch {
      if (!request.signal.aborted) failed.value = true
    }
  }, 140)
  cleanup(() => {
    window.clearTimeout(timer)
    request.abort()
  })
})

function parts(text: string) {
  const i = text.toLowerCase().replaceAll('_',' ').indexOf(match.value.toLowerCase().replaceAll('_',' '))
  const end = i + match.value.length
  return i < 0 ? [text] : [text.slice(0,i), text.slice(i,end), text.slice(end)]
}
function apply(next: LocationQueryRaw, text: string) {
  editing.value = false
  draft.value = text
  return router.push({path:path.value, query:{...next, q:text || undefined, page:undefined, seriesPage:undefined, volumePage:undefined}})
}
function submit() {
  if (composing.value) return
  dismissPicture(false)
  const text = draft.value.trim()
  if (text || title.value) return apply(query.value,text)
}
async function choose(name: string) {
  await apply(toggleTag(query.value,'tag',name),remaining.value)
  if (chipList.value) chipList.value.scrollLeft = chipList.value.scrollWidth
  input.value?.focus()
}
function remove(chip: typeof chips.value[number]) {
  editing.value = false
  router.push({path:path.value, query:toggleTag(query.value,chip.key,chip.name)})
  input.value?.focus()
}
function clear() {
  apply(query.value,'')
  input.value?.focus()
}
function onBlur() {
  // Switching windows can blur the page while the input still owns focus.
  if (document.activeElement !== input.value) editing.value = false
}
async function onKey(event: KeyboardEvent) {
  if (event.isComposing || composing.value) return
  const choice = options.value[active.value]
  if (event.key === 'Enter' && choice) {
    event.preventDefault()
    await choose(choice.name)
  } else if (event.key === 'Escape') {
    dismissPicture()
    editing.value = false
  } else if (event.key === 'Backspace' && !draft.value && chips.value.length && !event.repeat) {
    event.preventDefault()
    remove(chips.value[chips.value.length-1])
  } else if (options.value.length && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
    event.preventDefault()
    const count = options.value.length
    active.value = event.key === 'ArrowDown' ? (active.value + 1) % count : active.value <= 0 ? count - 1 : active.value - 1
    await nextTick()
    document.getElementById(optionId+'option-'+active.value)?.scrollIntoView({block:'nearest'})
  }
}
</script>

<template>
  <form class="mixed-search" :class="collections ? 'collection-search' : 'topbar-search'" role="search" @submit.prevent="submit" @paste="paste">
    <button type="submit" aria-label="搜索" title="搜索"><Search :size="17"/></button>
    <div v-if="chips.length" class="tokens" ref="chipList">
      <button v-for="chip in chips" :key="chip.key+chip.name" type="button" :title="chip.name"
        :class="{excluded:chip.key==='excludeTag'}" @click="remove(chip)"
        :aria-label="(chip.key==='tag' ? '移除标签 ' : '移除排除标签 ')+chip.name">
        <span>{{chip.key==='tag' ? '' : '排除 '}}{{chip.name}}</span><X :size="13"/>
      </button>
    </div>
    <input ref="input" v-model="draft" role="combobox" :aria-label="label ?? (collections ? '搜索合集' : '搜索书库')" aria-autocomplete="list" autocomplete="off"
      :placeholder="placeholder ?? (collections ? '合集名称或标签' : chips.length ? '标题或标签' : '书名、作者或标签')"
      :aria-expanded="!!options.length" :aria-controls="options.length ? optionId+'options' : undefined"
      :aria-activedescendant="options[active] ? optionId+'option-'+active : undefined"
      @input="dismissPicture(false); editing=true" @focus="editing=picture===undefined && draft!==title" @blur="onBlur" @keydown="onKey"
      @compositionstart="composing=true" @compositionend="composing=false; editing=true">
    <button v-if="draft || title" type="button" :aria-label="'清除搜索词 '+(draft || title)" @click="clear"><X :size="16"/></button>
    <button v-if="!collections" ref="pictureButton" type="button" aria-label="以图搜漫" title="以图搜漫 · 可直接粘贴截图"
      :aria-expanded="picture!==undefined" aria-controls="image-search-panel" @keydown.tab="enterPanel" @keydown.esc="dismissPicture()"
      @click="picture===undefined ? showPicture(null) : dismissPicture()">
      <ScanSearch :size="18"/>
    </button>
    <div v-if="options.length" :id="optionId+'options'" class="suggestions" role="listbox" aria-label="标签建议" @mousedown.prevent>
      <div v-for="(item,i) in options" :key="item.name" role="option" :id="optionId+'option-'+i" :aria-selected="i===active"
        @click="choose(item.name)">
        <Tag :size="15" aria-hidden="true"/>
        <span class="label">
          <span v-for="label in item.alias ? [item.name,item.alias] : [item.name]" :key="label">
            <template v-for="(part,j) in parts(label)" :key="j"><mark v-if="j===1">{{part}}</mark><template v-else>{{part}}</template></template>
          </span>
        </span>
        <span class="count">{{item.count}} 本</span>
      </div>
    </div>
    <div v-else-if="failed" class="suggestions error" role="status">标签建议加载失败</div>
  </form>
  <Teleport v-if="picture!==undefined" to="#image-search-panel">
    <ImageSearch :picture="picture" @paste="paste" @select="showPicture" @dismiss="dismissPicture()"/>
  </Teleport>
</template>

<style scoped>
.mixed-search {
  position:relative; flex:1 1 640px; min-width:0; max-width:640px;
  display:flex; align-items:center; gap:4px; padding:3px; border:1px solid var(--border-subtle);
  border-radius:10px; background:var(--bg-input); transition:border-color .16s,box-shadow .16s;
}
.mixed-search:focus-within {border-color:var(--accent); box-shadow:0 0 0 3px var(--accent-soft)}
.mixed-search input {min-width:0; flex:1; background:none; box-shadow:none; outline:none; border:0; padding:5px 2px}
.mixed-search button {flex:none; padding:0; background:none; border:none; color:var(--text-secondary); display:inline-flex; justify-content:center; align-items:center}
.mixed-search > button {height:30px; width:30px}
.mixed-search button:hover {background:var(--bg-hover); color:var(--text-primary)}
.mixed-search button[aria-expanded=true] {background:var(--accent-soft); color:var(--accent-hover)}
.tokens {display:flex; gap:4px; max-width:55%; overflow-x:auto; scrollbar-width:thin; scrollbar-color:var(--border-subtle) transparent}
.tokens button {padding:4px 7px; gap:4px; background:var(--accent-soft); color:var(--accent-hover); font-size:13px; border-radius:6px; max-width:100%}
.tokens button.excluded {background:rgb(239 68 68 / 14%); color:var(--error)}
.tokens span {white-space:nowrap; overflow:hidden; text-overflow:ellipsis}
.tokens svg {flex:none}
.collection-search {margin-left:auto; max-width:440px; flex:1 1 250px}
.collection-search .suggestions {left:auto; width:min(390px, calc(100vw - 48px))}
.suggestions {
  z-index:15; position:absolute; top:calc(100% + 7px); left:0; right:0; padding:5px;
  background:var(--bg-elevated); border:1px solid var(--border-subtle); border-radius:10px;
  max-height:min(45dvh,380px); overflow-y:auto; overscroll-behavior:contain;
  box-shadow:var(--shadow-lg); animation:slideDownFade .12s var(--ease-out);
}
.suggestions [role=option] {display:grid; grid-template-columns:auto 1fr auto; align-items:center; gap:10px; cursor:pointer; padding:6px 9px; min-height:34px; border-radius:6px; font-size:14px}
.suggestions [aria-selected=true], .suggestions [role=option]:hover {background:var(--bg-hover)}
.label {display:flex; align-items:baseline; flex-wrap:wrap; gap:2px 9px; overflow-wrap:anywhere; min-width:0}
.label span+span, .count, .suggestions svg, .error {font-size:12px; color:var(--text-secondary); font-variant-numeric:tabular-nums}
.error {padding:10px}
mark {color:var(--accent-hover); background:none; font-weight:700}
@media(pointer:coarse) { .suggestions [role=option] {min-height:40px} }
@media(max-width:600px) {
  .suggestions {left:-42px}
  .mixed-search input {font-size:16px}
  .tokens {max-width:47%}
  .topbar-search .tokens {max-width:min(47%, max(40px, 100% - 150px))}
}
</style>

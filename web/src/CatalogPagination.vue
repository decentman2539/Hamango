<script setup lang="ts">
import {Check, ChevronLeft, ChevronRight} from '@lucide/vue'
import {computed, nextTick, onMounted, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'

// null keeps the focused link in place while the server checks for another page.
const props = defineProps<{page:number; pages?:number; hasNext?:boolean|null; label:string}>()
const route = useRoute()
const router = useRouter()
const target = ref(String(props.page))
const editing = ref(false)
const trigger = ref<HTMLButtonElement>()
const input = ref<HTMLInputElement>()
const position = computed(() => '第 '+props.page+' / '+props.pages+' 页')
const more = computed(() => props.pages == null ? props.hasNext : props.page < props.pages)

watch(() => props.page, reset)
function reset() {
  editing.value = false
  target.value = String(props.page)
}
async function edit() {
  editing.value = true
  await nextTick()
  input.value?.focus({preventScroll:true})
}
async function cancel() {
  reset()
  await nextTick()
  trigger.value?.focus({preventScroll:true})
}
function link(page:number) {
  return {query:{...route.query, page:page === 1 ? undefined : String(page)}}
}
function jump() {
  const page = Number(target.value)
  if (!Number.isSafeInteger(page) || page < 1 || !props.pages || page > props.pages) return
  if (page === props.page) return cancel()
  router.push({...link(page), state:{jumpFocus:props.label}})
  reset()
}
// A jump can finish in this pager or after it has been remounted.
function restoreJumpFocus() {
  if (history.state?.jumpFocus !== props.label) return
  history.replaceState({...history.state, jumpFocus:null}, '')
  if (document.activeElement === document.body) trigger.value?.focus({preventScroll:true})
}
onMounted(restoreJumpFocus)
watch(() => props.page, restoreJumpFocus, {flush:'post'})
</script>

<template>
  <nav v-if="page > 1 || more" :aria-label="label" class="catalog-pagination"
    :style="pages ? {'--digits': String(pages).length} : undefined">
    <RouterLink v-if="page > 1" :to="link(page-1)" aria-current-value="false" aria-label="上一页" class="step" title="上一页"><ChevronLeft :size="18"/></RouterLink>
    <button v-else disabled aria-label="上一页" class="step" title="上一页"><ChevronLeft :size="18"/></button>
    <span v-if="!pages" class="current" aria-current="page" :aria-label="'第 '+page+' 页'">{{page}}</span>
    <button v-else-if="!editing" ref="trigger" type="button" class="position" :title="position"
      :aria-label="position+'，跳转到指定页'" @click="edit"><strong>{{ page }}</strong> / {{ pages }}</button>
    <form v-else :title="position" @submit.prevent="jump" @keydown.esc.prevent="cancel"
      @focusout="!($event.currentTarget as HTMLElement).contains($event.relatedTarget as Node) && reset()">
      <input ref="input" v-model="target" type="number" inputmode="numeric" aria-label="跳转页码"
        min="1" :max="pages" required @focus="($event.target as HTMLInputElement).select()">
      <button type="submit" aria-label="跳转" title="跳转" @mousedown.prevent><Check :size="17" aria-hidden="true"/></button>
    </form>
    <RouterLink v-if="more || more === null" :to="link(more ? page+1 : page)" :aria-disabled="more === null || undefined"
      @click.capture="more === null && $event.preventDefault()" aria-current-value="false" aria-label="下一页" class="step" title="下一页"><ChevronRight :size="18"/></RouterLink>
    <button v-else disabled aria-label="下一页" class="step" title="下一页"><ChevronRight :size="18"/></button>
  </nav>
</template>

<style scoped>
.catalog-pagination {
  --control-h:36px;
  height:auto; padding:0; border:0; background:none; gap:1px; align-self:center; flex:none;
  font-size:14px; font-variant-numeric:tabular-nums; color:var(--text-secondary);
}
.step, .current, button, input, form {
  display:inline-flex; align-items:center; justify-content:center; min-width:34px; height:var(--control-h);
  border:0; border-radius:8px; padding:0 4px; background:transparent; color:inherit; white-space:nowrap;
}
a[aria-disabled=true] {opacity:.45; cursor:not-allowed}
a:hover:not([aria-disabled=true]), button:hover:not(:disabled) {color:var(--accent); background:var(--accent-soft)}
.position, form {
  border:1px solid var(--border-subtle); background:var(--bg-surface); border-radius:var(--radius-md);
  width:max(74px, calc(2ch * var(--digits) + 36px)); gap:5px; font-weight:400; font-size:14px;
}
.position strong, .current {color:var(--accent); font-weight:600}
form {padding:0; gap:0; border-color:var(--accent)}
form button {color:var(--accent)}
input {flex:1; appearance:textfield; text-align:center; color:var(--text-primary); font-size:16px}
input::-webkit-inner-spin-button, input::-webkit-outer-spin-button {appearance:none; margin:0}
@media (pointer:coarse) {
  .catalog-pagination {--control-h:42px}
  .step {min-width:42px}
}
</style>

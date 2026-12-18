<script setup lang="ts">
import {ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight, Ellipsis} from '@lucide/vue'
import {computed, onMounted, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'

const props = defineProps<{page:number; pages?:number; hasNext?:boolean; label:string; top?:boolean}>()
const route = useRoute()
const router = useRouter()
const target = ref(String(props.page))
const pager = ref<HTMLElement>()
const more = computed(() => props.pages == null ? props.hasNext : props.page < props.pages)
const numbers = computed(() => {
  const {page, pages} = props
  if (!pages) return [page]
  if (pages <= 7) return Array.from({length:pages}, (_,i) => i+1)
  if (page <= 4) return [1,2,3,4,5,pages]
  if (page >= pages-3) return [1,pages-4,pages-3,pages-2,pages-1,pages]
  return [1,page-1,page,page+1,pages]
})
function skip(back:boolean) {
  return Math.min(props.pages ?? props.page, Math.max(1, props.page + (back ? -5 : 5)))
}
watch(() => props.page, reset)
function reset() { target.value = String(props.page) }
function link(page:number) {
  return {query:{...route.query, page:page === 1 ? undefined : String(page)}}
}
function jump() {
  const page = Number(target.value)
  if (Number.isSafeInteger(page) && page >= 1 && page <= (props.pages ?? props.page)) {
    router.push({...link(page), state:{jumpFocus:focusKey()}})
  }
  reset()
}
// The loading indicator can unmount both pagers between two pages.
function focusKey() { return props.label + (props.top ? ':top' : ':bottom') }
function restoreJumpFocus() {
  if (history.state?.jumpFocus !== focusKey()) return
  history.replaceState({...history.state, jumpFocus:null}, '')
  if (document.activeElement === document.body) pager.value?.querySelector('input')?.focus({preventScroll:true})
}
onMounted(restoreJumpFocus)
watch(() => props.page, restoreJumpFocus, {flush:'post'})
</script>

<template>
  <nav v-if="page > 1 || more" ref="pager" :aria-label="label + (top ? '（顶部）' : '')" class="catalog-pagination" :class="{top}">
    <div class="steps">
      <RouterLink aria-current-value="false" v-if="page > 1" :to="link(page-1)" aria-label="上一页" class="step" title="上一页"><ChevronLeft :size="18"/><span>上一页</span></RouterLink>
      <button v-else disabled aria-label="上一页" class="step" title="上一页"><ChevronLeft :size="18"/><span>上一页</span></button>
      <template v-for="(n,i) in numbers" :key="n">
        <RouterLink aria-current-value="false" v-if="i && n - numbers[i-1] > 1" class="gap" :to="link(skip(n <= page))"
          :aria-label="n <= page ? '向前 5 页' : '向后 5 页'" :title="'跳至第 '+skip(n <= page)+' 页'">
          <Ellipsis :size="17"/><component :is="n <= page ? ChevronsLeft : ChevronsRight" :size="17"/>
        </RouterLink>
        <span v-if="n===page" class="current" :class="{unknown:!pages}" aria-current="page" :aria-label="'第 '+page+' 页'">{{n}}</span>
        <RouterLink aria-current-value="false" v-else class="number" :to="link(n)" :aria-label="'第 '+n+' 页'">{{n}}</RouterLink>
      </template>
      <RouterLink aria-current-value="false" v-if="more" :to="link(page+1)" aria-label="下一页" class="step" title="下一页"><span>下一页</span><ChevronRight :size="18"/></RouterLink>
      <button v-else disabled aria-label="下一页" class="step" title="下一页"><span>下一页</span><ChevronRight :size="18"/></button>
    </div>
    <form v-if="pages" :title="'第 '+page+' / '+pages+' 页'" @submit.prevent="jump"
      @focusout="!($event.currentTarget as HTMLElement).contains($event.relatedTarget as Node) && reset()">
      <input v-model="target" type="number" inputmode="numeric" :aria-label="top?'顶部跳转页码':'跳转页码'"
        :style="{width:Math.max(4,String(pages).length+2)+'ch'}" min="1" :max="pages" required
        @focus="($event.target as HTMLInputElement).select()" @keydown.esc="reset">
      <span>/ {{pages}}</span>
      <button type="submit" aria-label="跳转" title="跳转">跳转</button>
    </form>
  </nav>
</template>

<style scoped>
.catalog-pagination {
  height:auto; margin:18px 0 0; padding:0; border:0; background:none; justify-content:center;
  flex-wrap:wrap; gap:10px; font-size:14px; font-variant-numeric:tabular-nums; color:var(--text-secondary);
}
.catalog-pagination.top { margin:12px 0; }
.steps, form {
  display:flex; align-items:center; gap:3px; padding:3px; background:var(--bg-surface);
  border:1px solid var(--border-subtle); border-radius:12px;
}
.steps > *, form button, input {
  display:inline-flex; align-items:center; justify-content:center; min-width:36px; height:36px;
  border:0; border-radius:8px; padding:0 6px; gap:3px; background:transparent; color:inherit; white-space:nowrap;
}
.step {padding:0 9px; font-size:13px}
.steps a:hover, form button:hover:not(:disabled) {color:var(--accent);background:var(--accent-soft)}
.steps .current {background:var(--accent); color:var(--accent-text); font-weight:700}
.gap svg:last-child, .gap:is(:hover,:focus-visible) svg:first-child {display:none}
.gap:is(:hover,:focus-visible) svg:last-child {display:block}
form {gap:6px}
form button {color:var(--accent);font-size:13px;font-weight:500}
input { appearance:textfield; text-align:center; background:var(--bg-input); color:var(--text-primary); }
input::-webkit-inner-spin-button, input::-webkit-outer-spin-button {appearance:none; margin:0}
form span {white-space:nowrap; font-size:13px}
@media (max-width:900px) {
  .step span {display:none}
}
@media (max-width:740px) {
  .catalog-pagination {gap:4px}
  .catalog-pagination.top {margin:8px 0}
  .steps {display:contents}
  .steps > :is(.number,.gap,.current:not(.unknown)) {display:none}
  .steps .step, form button, input {min-width:40px; height:40px}
  .steps .step {background:var(--bg-surface); border:1px solid var(--border-subtle)}
  .steps .step:last-child {order:1}
  form {display:flex; gap:4px; padding:0 2px}
  input {font-size:16px}
  form span {font-size:12px}
}
</style>

<script setup lang="ts">
import {ChevronLeft, ChevronRight} from '@lucide/vue'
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
  const first = Math.max(1, Math.min(page - 1, pages - 4))
  const last = Math.min(pages, Math.max(page + 1, 5))
  const range = Array.from({length:last - first + 1}, (_,i) => first + i)
  if (first > 1) range.unshift(1)
  if (last < pages) range.push(pages)
  return range
})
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
    <RouterLink v-if="page > 1" :to="link(page-1)" aria-label="上一页" title="上一页" data-page-step><ChevronLeft :size="19"/></RouterLink>
    <button v-else disabled aria-label="上一页" data-page-step><ChevronLeft :size="19"/></button>
    <template v-for="(n,i) in numbers" :key="n">
      <span v-if="i && n - numbers[i-1] > 1" class="gap" aria-hidden="true">…</span>
      <form v-if="n===page && pages" @submit.prevent="jump" aria-current="page">
        <input v-model="target" type="number" inputmode="numeric" :aria-label="top?'顶部跳转页码':'跳转页码'"
          :style="{width:Math.max(4,String(pages).length+2)+'ch'}" :title="'第 '+page+' / '+pages+' 页'"
          min="1" :max="pages" required @focus="($event.target as HTMLInputElement).select()" @blur="reset" @keydown.esc="reset">
      </form>
      <span v-else-if="n===page" aria-current="page">{{n}}</span>
      <RouterLink v-else class="number" :to="link(n)" :aria-label="'第 '+n+' 页'" aria-current="false">{{n}}</RouterLink>
    </template>
    <span v-if="pages" class="mobile-total">/ {{pages}}</span>
    <RouterLink v-if="more" :to="link(page+1)" aria-label="下一页" title="下一页" data-page-step><ChevronRight :size="19"/></RouterLink>
    <button v-else disabled aria-label="下一页" data-page-step><ChevronRight :size="19"/></button>
  </nav>
</template>

<style scoped>
.catalog-pagination {
  height:auto; padding:0; margin:18px 0 0; border:0; background:none; justify-content:center; gap:4px;
  font-size:14px; font-variant-numeric:tabular-nums; color:var(--text-secondary);
}
.catalog-pagination.top { margin:12px 0; }
button:disabled { background:none; border:0; }
.number, input, [aria-current=page] {
  display:grid; place-items:center; min-width:36px; height:36px; border-radius:6px;
}
.number:hover { color:var(--accent);background:var(--bg-hover); }
input { appearance:textfield; padding:0 4px; text-align:center; border:1px solid transparent; }
input::-webkit-inner-spin-button, input::-webkit-outer-spin-button { appearance:none; margin:0; }
input, [aria-current=page] { color:var(--accent); font-weight:600; background:var(--accent-soft); }
form[aria-current] { background:none; }
input:hover, input:focus { border-color:var(--accent); }
.gap { padding:0 4px; color:var(--text-muted); }
.mobile-total { display:none; }
@media(max-width:650px) {
  .number, .gap { display:none; }
  .mobile-total { display:inline; margin:0 6px; }
  .catalog-pagination.top {margin:8px 0}
}
</style>

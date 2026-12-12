<script setup lang="ts">
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import {ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'

const props = defineProps<{page: number; pages: number; label: string}>()
const route = useRoute()
const router = useRouter()
const target = ref(String(props.page))

watch(() => route.fullPath, () => { target.value = String(props.page) })

function pageQuery(page: number) {
  return {...route.query, page: String(page)}
}

function jump() {
  const page = Number(target.value)
  if (Number.isSafeInteger(page) && page >= 1 && page <= props.pages) {
    router.push({query: pageQuery(page)})
  }
}
</script>

<template>
  <nav v-if="pages > 1" :aria-label="label" class="catalog-pagination">
    <RouterLink v-if="page > 1" :to="{query: pageQuery(page - 1)}" aria-label="上一页" title="上一页" data-page-step><PageBack :size="19" aria-hidden="true"/></RouterLink>
    <span>第 {{page}} / {{pages}} 页</span>
    <RouterLink v-if="page < pages" :to="{query: pageQuery(page + 1)}" aria-label="下一页" title="下一页" data-page-step><PageNext :size="19" aria-hidden="true"/></RouterLink>
    <form @submit.prevent="jump">
      <input v-model="target" type="number" aria-label="跳转页码" min="1" :max="pages" required>
      <button>跳转</button>
    </form>
  </nav>
</template>

<style scoped>
.catalog-pagination, form {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.catalog-pagination {
  height: auto;
  min-height: 56px;
  margin-top: 28px;
  padding: 12px 18px;
  border-radius: var(--radius-md);
  border: 1px solid var(--border-subtle);
  background: var(--bg-surface);
  justify-content: center;
}
.catalog-pagination a {
  padding: 6px 12px;
  border-radius: var(--radius-sm);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  font-size: 14px;
}
.catalog-pagination a:hover {
  background: var(--bg-hover);
  border-color: var(--border-strong);
}
input { width: 5.2rem; text-align: center; }
</style>

<script setup lang="ts">
import {libraryPath, type Book} from './library'

defineProps<{book: Book; aliases?: Record<string, string>}>()
</script>

<template>
  <div v-if="book.tags.length" class="inline-tags" aria-label="标签">
    <RouterLink v-for="tag in book.tags" :key="tag" class="tag-pill"
      :title="aliases?.[tag]" :to="{path:libraryPath(book.libraryId),query:{tag}}">{{tag}}</RouterLink>
  </div>
</template>

<style scoped>
.inline-tags {display:flex;flex-wrap:wrap;gap:5px}
.tag-pill {
  max-width:100%;
  overflow-wrap:anywhere;
  padding:3px 9px;
  border-radius:7px;
  background:rgba(255,255,255,.075);
  border:1px solid rgba(255,255,255,.1);
  font-size:12.5px;
  color:var(--text-primary);
  line-height:1.5;
}
.tag-pill:hover,.tag-pill:focus-visible {
  color:var(--accent-hover);
  border-color:var(--accent);
  background:var(--accent-soft);
}
</style>

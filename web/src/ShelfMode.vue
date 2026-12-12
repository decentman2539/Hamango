<script setup lang="ts">
import type {RouteLocationRaw} from 'vue-router'
import {BookOpen, LibraryBig} from '@lucide/vue'
defineProps<{to:RouteLocationRaw; volumes?:boolean}>()
</script>
<template>
  <div class="modes" role="group" aria-label="浏览方式">
    <component v-for="mode in [false,true]" :key="String(mode)"
      :is="mode === !!volumes ? 'span' : 'RouterLink'" :to="mode !== !!volumes ? to : undefined"
      :aria-current="mode === !!volumes ? 'page' : undefined" :aria-label="mode ? '按卷册浏览' : '按系列浏览'">
      <component :is="mode ? BookOpen : LibraryBig" :size="16" aria-hidden="true"/>{{mode ? '卷册' : '系列'}}
    </component>
  </div>
</template>
<style scoped>
.modes {display:flex; padding:3px; background:var(--bg-input); border:1px solid var(--border-subtle); border-radius:8px}
.modes > * {display:flex; align-items:center; gap:6px; padding:0 10px; height:32px; font-size:14px; border-radius:5px; white-space:nowrap}
span {background:var(--accent-soft); color:var(--accent-hover)}
a:not(:hover) {color:var(--text-secondary)}
@media(max-width:600px) {
 .modes > * {padding:0 8px}
 .modes svg {display:none}
}
</style>

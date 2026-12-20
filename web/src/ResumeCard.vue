<script setup lang="ts">
import {useRoute, type RouteLocationRaw} from 'vue-router'
import type {ShelfCard} from './shelfPages'
import {coverURL} from './library'
import {vNearbyCover} from './nearbyCover'
import {rememberKeyboardLink} from './shelfScroll'
import ReadBadge from './ReadBadge.vue'

defineProps<{book:ShelfCard; page:number; read:RouteLocationRaw}>()
const route = useRoute()
</script>

<template>
  <div class="card resume">
    <RouterLink class="card-cover" :aria-label="'继续阅读 '+book.title" :to="read" @click.capture="rememberKeyboardLink">
      <img v-nearby-cover="coverURL(book)" alt="">
      <ReadBadge v-if="page>=book.pages"/>
      <progress v-else :value="page" :max="book.pages" :aria-label="book.title+' 阅读进度'"></progress>
    </RouterLink>
    <RouterLink class="info" :to="{path:'/book/'+book.id, query:{shelf:route.fullPath}}" @click.capture="rememberKeyboardLink">
      <strong class="card-title" :title="book.title">{{book.title}}</strong>
      <slot/>
    </RouterLink>
  </div>
</template>

<style scoped>
.resume {position:relative}
.card-cover {z-index:1;overflow:hidden;border-radius:var(--radius-sm);background:var(--bg-input)}
.info {display:grid;align-content:start;gap:3px;min-width:0}
.info::before {content:"";position:absolute;inset:0}
.card-cover progress {
  position: absolute;
  inset: auto 0 0;
  width: 100%;
  height: 4px;
  border: 0;
  border-radius: 0;
  overflow: hidden;
  background: rgba(15, 17, 23, 0.72);
}
progress::-webkit-progress-bar {background: rgba(15, 17, 23, 0.72)}
progress::-webkit-progress-value {background: var(--brand)}
progress::-moz-progress-bar {background: var(--brand)}
</style>

<script setup lang="ts">
import {vImagePlaceholder} from './nearbyCover'
defineProps<{
  candidates: {id: number; selected: boolean}[]
  busy: boolean
  imageUrl: (id: number) => string
  imageLabel: string
}>()
const emit = defineEmits<{change: [id: number, method: 'PUT' | 'DELETE']}>()
</script>

<template>
  <ul v-if="candidates.length" class="cover-candidates">
    <li v-for="(candidate, index) in candidates" :key="candidate.id">
      <img v-image-placeholder :src="imageUrl(candidate.id)" :alt="`${imageLabel} ${index + 1}`">
      <button type="button" :disabled="busy || candidate.selected" @click="emit('change', candidate.id, 'PUT')">
        {{ candidate.selected ? '当前封面' : '使用此图' }}
      </button>
      <button type="button" :disabled="busy" @click="emit('change', candidate.id, 'DELETE')">删除</button>
    </li>
  </ul>
</template>

<style scoped>
.cover-candidates { display:flex; flex-wrap:wrap; gap:12px; list-style:none; padding:0; margin:0 }
li { display:grid; gap:4px }
img { width:76px; height:106px; object-fit:contain }
</style>

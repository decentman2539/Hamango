<script setup lang="ts">
import {computed} from 'vue'
import {localMinute} from './activityTime'
import {formatBytes} from './library'
import type {ShelfCard,SeriesCard} from './shelfPages'

const props = defineProps<{sort:string;item?:ShelfCard|SeriesCard}>()
const note = computed(() => {
  const {sort,item} = props
  const value = item?.sortValue
  const field = sort.replace(/-(asc|desc)$/,'')
  if (field === 'file-name') return {text:'文件名 '+((item && 'source' in item && item.source?.split('/').pop()) || '未知')}
  if (field === 'file-size') return {text:'大小 '+(value ? formatBytes(Number(value)) : '未知'), title:value && value+' 字节'}
  if (field === 'release') return {text:'发行 '+(value || '未知')}
  const label = field === 'read' ? '阅读' : field === 'updated' ? '更新'
    : ['added','oldest','newest'].includes(field) ? '入库' : ''
  if (!label) return
  if (!value) return {text:field === 'read' ? '未阅读' : label+'时间未知'}
  const date = new Date(Number(value))
  const text = label+' '+localMinute(date)
  return {text,title:text+':'+String(date.getSeconds()).padStart(2,'0')}
})
</script>
<template>
  <small v-if="note && !item" class="sort-probe"><br></small>
  <small v-else-if="note" class="sort-note" :title="note.title || note.text">{{note.text}}</small>
</template>
<style scoped>
.card .sort-note, .card-probe .sort-probe {display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:11.5px;font-variant-numeric:tabular-nums;color:var(--text-secondary)}
</style>

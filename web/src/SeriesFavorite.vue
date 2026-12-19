<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {Heart, RotateCw} from '@lucide/vue'
import {completedScan, message, workRevision} from './library'
import {user} from './session'
import {favoriteURL, savingSeries, setSeriesFavorite, waitForSeries, type SeriesTarget} from './seriesFavorites'

const props = defineProps<{target:SeriesTarget; savedName?:string; removed?:boolean}>()
const emit = defineEmits<{change:[enabled:boolean]}>()
const url = computed(() => favoriteURL(props.target))
const active = ref<boolean>(), failed = ref(false), retry = ref(0)
const label = computed(() => failed.value ? '重试加载收藏状态' : active.value ? '取消收藏系列' : '收藏系列')
watch([url, () => user.value?.id, retry, completedScan, workRevision, () => props.removed], async ([key, account], previous, cleanup) => {
  failed.value = false
  if (props.savedName) { active.value = !props.removed; return }
  if (key !== previous[0] || account !== previous[1]) active.value = undefined
  if (!account) return
  const controller = new AbortController(), signal = controller.signal
  cleanup(() => controller.abort())
  try {
    await waitForSeries()
    signal.throwIfAborted()
    const response = await fetch(key,{signal})
    if (response.status === 404) { active.value = undefined; return }
    if (!response.ok) throw Error()
    const data = await response.json()
    if (!signal.aborted && !savingSeries.has(key)) active.value = data.favorite
  } catch { if (!signal.aborted) failed.value = true }
},{immediate:true})

async function toggle() {
  if (failed.value) { retry.value++; return }
  const key = url.value, account = user.value?.id, enabled = !active.value
  try {
    await setSeriesFavorite(key,enabled)
    if (key !== url.value || account !== user.value?.id) return
    if (props.savedName) emit('change',enabled)
    else active.value = enabled
  } catch { message.value = '无法更新系列收藏，请重试' }
}
</script>
<template>
  <button class="series-heart" :class="{saved:!!savedName}" :aria-pressed="active"
    :disabled="savingSeries.has(url) || (!failed && active === undefined)"
    :aria-label="savedName ? label+' '+savedName : label" :title="label" @click="toggle">
    <RotateCw v-if="failed" :size="18" aria-hidden="true"/>
    <Heart v-else :size="18" :fill="active?'currentColor':'none'" aria-hidden="true"/>
  </button>
</template>
<style scoped>
.series-heart {display:inline-grid;place-items:center;padding:0;width:36px;height:36px;flex:none;align-self:center}
.series-heart[aria-pressed=true] {color:var(--favorite)}
.saved {--favorite:#ff8999;color:white;position:absolute;top:12px;left:12px;background:#10131ddd;border:1px solid #ffffff26;border-radius:50%}
</style>

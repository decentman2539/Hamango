<script setup lang="ts">
import {useDismissOutside} from './dismissOutside'
import SizeRing from './SizeRing.vue'
import ImageCachePanel from './ImageCachePanel.vue'
import {computed, ref} from 'vue'
import {ChevronDown, ChevronRight, Images} from '@lucide/vue'
import {formatBytes, libraryPath, previewPauseReason, type CacheStatus} from './library'
import {number, share, type LibraryStats} from './serverDashboard'

const props = defineProps<{libraries:LibraryStats[]; totalBytes:number; cacheStatus:CacheStatus}>()
const paused = computed(() => previewPauseReason(props.cacheStatus.previewStorage))
defineEmits<{cacheChanged:[]}>()
const expanded = ref(false)
const cacheTrigger = ref<HTMLButtonElement>()
const cache = ref<InstanceType<typeof ImageCachePanel>>()
useDismissOutside(() => expanded.value, () => [cacheTrigger.value, document.getElementById('image-cache')],
  () => expanded.value = false)
function closeCache() {
  if (cache.value?.busy) return
  expanded.value = false
  cacheTrigger.value?.focus()
}
const colors = ['var(--accent-hover)','var(--success)','var(--purple)','var(--info)','var(--favorite)','var(--chart-gold)','var(--chart-cyan)']
const focus = ref('')
const rows = computed(() => {
  return [...props.libraries].sort((a,b)=>b.bytes-a.bytes).map((library, i) => ({
    ...library, color:colors[i % colors.length]
  }))
})
</script>

<template>
  <section class="panel distribution">
    <div class="panel-heading">
      <h2>
        <RouterLink to="/manage/libraries" title="管理书库">书库分布<ChevronRight :size="16" aria-hidden="true"/></RouterLink>
        <span class="muted">{{ libraries.length }} 个库</span>
      </h2>
    </div>
    <div class="distribution-body">
      <div class="storage">
        <SizeRing v-model:focus="focus" :items="rows" :total="totalBytes" label="全部书库" :aria-label="'占用合计 '+formatBytes(totalBytes)"/>
        <button type="button" ref="cacheTrigger" class="cache-link" aria-label="图片缓存" title="查看与管理图片缓存"
                aria-controls="image-cache" :aria-expanded="expanded" :disabled="cache?.busy"
                @click="expanded = !expanded" @keydown.esc="expanded && closeCache()">
          <Images :size="16" aria-hidden="true"/>图片缓存 <b>{{ formatBytes(cacheStatus.fileBytes) }}</b><ChevronDown :size="14" aria-hidden="true"/>
        </button>
        <small v-if="!expanded && paused" class="paused" role="status">{{ paused }}，已暂停新增内页缩略图。</small>
      </div>
      <ImageCachePanel v-if="expanded || cache?.busy" v-show="expanded" id="image-cache" ref="cache" @dismiss="closeCache" @changed="$emit('cacheChanged')"/>
      <div v-show="!expanded" class="libraries">
        <RouterLink v-for="l in rows" :key="l.id" :to="libraryPath(l.id)"
                    :style="{'--color':l.color}" :class="{highlight:focus===l.id}"
                    @mouseenter="focus=l.id" @mouseleave="focus=''" @focus="focus=l.id" @blur="focus=''">
          <i/>
          <div class="library-title">
            <strong :title="l.name">{{ l.name }}</strong>
            <small class="path" :title="l.path"><span>{{ l.path }}</span></small>
          </div>
          <b>{{ formatBytes(l.bytes) }}</b>
          <span>{{ share(totalBytes ? l.bytes*100/totalBytes : 0) }}</span>
          <small>{{ number(l.books) }} 本 · {{ number(l.series) }} 个系列 · {{ number(l.pages) }} 页</small>
        </RouterLink>
        <span v-if="!rows.length" class="muted">暂无书库</span>
      </div>
    </div>
  </section>
</template>

<style scoped>
.distribution {display:flex; flex-direction:column;}
.distribution-body {display:flex; align-items:center; flex:1; gap:clamp(16px,4cqi,48px); padding:4px 0 10px;}
.storage {flex:none; display:grid; justify-items:center; gap:14px; width:clamp(158px,32cqi,212px)}
.ring {width:100%}
.storage .cache-link {max-width:100%; flex-wrap:wrap; gap:4px 6px; padding:8px; font-size:12px; color:var(--accent-hover); background:var(--accent-soft); border:0}
.storage .cache-link b {color:var(--text-primary); white-space:nowrap}
.storage .cache-link:hover,.storage .cache-link[aria-expanded=true] {box-shadow:inset 0 0 0 1px var(--accent)}
.cache-link[aria-expanded=true] svg:last-child {transform:rotate(180deg)}
.paused {font-size:12px; line-height:1.5; text-align:center; color:var(--accent-hover)}
.libraries {flex:1; min-width:0; max-height:355px; overflow:auto;}
.libraries a {display:grid; grid-template-columns:9px minmax(0,1fr) auto 55px; align-items:center; padding:14px 6px; gap:5px 9px;}
.libraries a + a {border-top:1px solid var(--line);}
.libraries a.highlight {background:var(--bg-elevated);}
.libraries i {width:9px; height:9px; background:var(--color); border-radius:3px;}
.library-title {min-width:0; display:flex; align-items:baseline; gap:8px;}
.libraries strong {min-width:0; max-width:60%; flex:none; font-weight:600; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;}
.libraries b {font-size:14px; font-weight:600;}
.libraries a > span {color:var(--color); font-size:13px; text-align:right;}
.libraries small {grid-column:2/-1; color:var(--muted); font-size:12px;}
.libraries .path {
  min-width:0; flex:1; container-type:inline-size; overflow-x:auto; white-space:nowrap;
  color:var(--text-secondary); font-family:monospace;
}
.path span {display:block; width:max-content;}
@media (prefers-reduced-motion:no-preference) {
  .libraries .path {overflow:clip;}
  .path span {animation:pan-path 8s linear infinite alternate;}
  .path:hover span, a:focus-visible .path span {animation-play-state:paused;}
}
@keyframes pan-path {
  0%,15% {transform:translateX(0);}
  85%,100% {transform:translateX(min(0px, 100cqi - 100%));}
}
@container (max-width:480px) {
  .distribution-body {flex-direction:column; gap:8px;}
  .storage {width:168px; gap:8px}
  .ring {width:146px}
  .libraries {width:100%; flex:auto;}
  .libraries a {padding-inline:0;}
}
@container (max-width:360px) {
  .library-title {grid-column:2/-1;}
  .libraries b {grid-column:2; grid-row:2;}
  .libraries a>span {grid-column:3/-1; grid-row:2;}
}
</style>

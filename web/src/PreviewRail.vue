<script setup lang="ts">
import {computed} from 'vue'

const props = defineProps<{
  target?:HTMLElement; top:number; viewport:number; content:number
  label:string; range:string
}>()
const limit = computed(() => props.content - props.viewport)
function seek(event:Event) {
  if (props.target) props.target.scrollTop = (event.target as HTMLInputElement).valueAsNumber
}
</script>

<template>
  <input v-if="limit>0 && viewport>0" type="range" class="preview-rail"
    :aria-label="label" aria-orientation="vertical" :aria-valuetext="range"
    min="0" :max="limit" :value="top" @input="seek"
    :style="{'--thumb':Math.min(viewport/2,Math.max(44,viewport*viewport/content))+'px'}">
</template>

<style>
/* Keep the same gutter when the last row fits: changing the number of
   columns here would feed back into the virtual grid's height. */
.preview-viewport {display:grid;grid-template-columns:minmax(0,1fr) 24px;grid-template-rows:minmax(0,1fr);min-height:0}
.preview-viewport > :first-child {scrollbar-width:none;overflow-anchor:none}
.preview-viewport > :first-child::-webkit-scrollbar {display:none}
.preview-rail {
  writing-mode:vertical-lr;direction:ltr;appearance:none;
  width:24px;height:100%;min-height:0;margin:0;padding:0;border:0;
  touch-action:none;cursor:pointer;align-self:stretch;
  background:linear-gradient(var(--border-subtle),var(--border-subtle)) center/6px 100% no-repeat;
  color:var(--text-muted);
}
.preview-rail:is(:hover,:focus-visible,:active) {color:var(--accent)}
.preview-rail:focus {box-shadow:none}
.preview-rail:focus-visible {outline-offset:-2px}
.preview-rail::-webkit-slider-thumb {appearance:none;width:10px;height:var(--thumb);background:currentColor;border-radius:10px}
.preview-rail::-moz-range-thumb {width:10px;height:var(--thumb);background:currentColor;border:0;border-radius:10px}
</style>

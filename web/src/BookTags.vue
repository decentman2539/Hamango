<script setup lang="ts">
import {computed} from 'vue'
import type {LocationQueryRaw} from 'vue-router'

const props = defineProps<{tags:string[]; path:string; query?:LocationQueryRaw; aliases?: Record<string, string>}>()
const categories = [
  {label:'作者 / 团队', prefixes:['艺术家','作者','画师','团队','社团','artist','group']},
  {label:'角色 / 原作', prefixes:['角色','原作','character','parody']},
  {label:'女性', prefixes:['女性','female']},
  {label:'男性', prefixes:['男性','male']},
  {label:'其他', prefixes:['其他','其它','other','misc']},
]
const groups = computed(() => {
  const rows = categories.map(({label}) => ({label, items:[] as {tag:string; text:string; title:string}[]}))
  for (const tag of props.tags) {
    const separator = tag.search(/[:：]/)
    const prefix = separator > 0 ? tag.slice(0, separator).trim().toLowerCase() : ''
    const index = categories.findIndex(group => group.prefixes.includes(prefix))
    const row = rows[index < 0 ? rows.length - 1 : index]
    const text = index < 0 ? tag : tag.slice(separator + 1).trim() || tag
    const alias = props.aliases?.[tag]
    row.items.push({tag, text, title:alias ? tag+' · '+alias : tag})
  }
  return rows.filter(row => row.items.length)
})
</script>

<template>
  <dl v-if="groups.length" class="inline-tags" aria-label="标签">
    <div v-for="group in groups" :key="group.label">
      <dt>{{group.label}}</dt>
      <dd>
        <RouterLink v-for="{tag,text,title} in group.items" :key="tag" class="tag-pill" :title="title"
          :aria-label="tag" :to="{path,query:{...query,tag}}">{{text}}</RouterLink>
      </dd>
    </div>
  </dl>
</template>

<style scoped>
.inline-tags {
  display:grid;
  grid-template-columns:minmax(0,1fr);
  gap:5px;
  margin:0;
  padding:10px 0 0;
  border:0;
  border-top:1px solid var(--border-subtle);
  border-radius:0;
  background:transparent;
  font-size:12px;
}
.inline-tags > div {display:grid;grid-template-columns:5.5em minmax(0,1fr);gap:10px}
dt {line-height:22px;color:var(--text-secondary);white-space:nowrap}
dd {display:flex;flex-wrap:wrap;gap:4px 5px;margin:0}
.tag-pill {
  max-width:100%;
  overflow-wrap:anywhere;
  padding:1px 7px;
  border-radius:5px;
  background:rgba(255,255,255,.075);
  border:1px solid rgba(255,255,255,.1);
  color:var(--text-primary);
  line-height:18px;
}
.tag-pill:hover,.tag-pill:focus-visible {
  color:var(--accent-hover);
  border-color:var(--accent);
  background:var(--accent-soft);
}
</style>

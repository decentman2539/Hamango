<script setup lang="ts">
import {computed} from 'vue'
import {ExternalLink} from '@lucide/vue'

const props = defineProps<{releases:{version:string; notes:string}[]; project:string; current?:string}>()

// Release text is remote input. Recognize our headings and lists without rendering HTML.
function groups(notes:string) {
  const sections: {title:string; items:string[]}[] = []
  for (const raw of notes.split('\n')) {
    const line = raw.trim().replace(/`([^`]+)`/g, '$1')
    if (!line) continue
    const heading = line.match(/^#{1,6}\s+(.+)/)
    if (heading) {
      sections.push({title:heading[1], items:[]})
      continue
    }
    if (!sections.length) sections.push({title:'',items:[]})
    sections[sections.length - 1].items.push(line.replace(/^[-*+]\s+/, ''))
  }
  return sections
}
const history = computed(() => props.releases.map(r => ({version:r.version, sections:groups(r.notes)})))
</script>

<template>
  <section aria-label="更新内容" tabindex="0">
    <article v-for="(release,index) in history" :key="release.version">
      <div class="release">
        <h3><a :href="project+'/releases/tag/v'+release.version" target="_blank" rel="noopener noreferrer">
          {{release.version}}<ExternalLink :size="13" aria-label="在 GitHub 查看"/>
        </a></h3>
        <span v-if="release.version===current">当前版本</span>
        <span v-else-if="!index && !current">最新版</span>
      </div>
      <template v-for="(group,i) in release.sections" :key="i">
        <h4 v-if="group.title">{{group.title}}</h4>
        <ul v-if="group.items.length">
          <li v-for="(item,j) in group.items" :key="j">{{item}}</li>
        </ul>
      </template>
      <p v-if="!release.sections.length">此版本未提供更新说明。</p>
    </article>
  </section>
</template>

<style scoped>
section {
  overflow-y:auto;overscroll-behavior:contain;scrollbar-width:thin;
  padding:22px 26px 24px 30px;font-size:14px;color:var(--text-secondary);line-height:1.65;
}
article {position:relative;padding-left:24px}
article:not(:last-child) {padding-bottom:28px}
article:not(:last-child)::before {
  content:'';position:absolute;left:0;top:14px;height:100%;width:1px;background:var(--border-strong);
}
article::after {
  content:'';position:absolute;top:9px;left:-4px;width:9px;height:9px;border-radius:50%;
  background:var(--text-muted);box-shadow:0 0 0 4px var(--bg-surface);
}
article:first-child::after {background:var(--brand);box-shadow:0 0 0 4px var(--accent-soft)}
.release, a {display:flex;align-items:center;gap:10px}
.release span {font-weight:600;font-size:12px;color:var(--accent);background:var(--accent-soft);padding:1px 8px;border-radius:12px}
h3 {margin:0;font-size:18px;line-height:1.5}
a {gap:6px;color:var(--text-primary)}
a svg {color:var(--text-muted)}
a:hover, a:hover svg {color:var(--accent)}
h4 {margin:14px 0 0;color:var(--text-primary);font-size:14px}
ul {margin:6px 0 0;padding-left:1.25em}
li {padding-left:2px}
li + li {margin-top:6px}
li::marker {color:var(--text-muted)}
@media (max-width:520px) {
  section {padding:16px 16px 20px 20px}
  article {padding-left:17px}
}
</style>

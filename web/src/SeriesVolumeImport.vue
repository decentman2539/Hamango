<script setup lang="ts">
import {computed, ref} from 'vue'
import {useVolumeImport} from './volumeImport'

const props = defineProps<{library:number; series:string}>()
const {importing, results, activeFile, skippedUploads, retryBatch, retryUpload, serverImport, canStopServerImport, stopServerImport, resumeServerImport, importVolume, importServerVolume, uploadPercent, cancelUpload} = useVolumeImport()
const serverFile = ref('')
const destinationName = ref('')
const sources = computed(() => serverFile.value.split(/\r?\n/).map(path => path.trim()).filter(Boolean))

function submit(event: SubmitEvent) {
  const mode = event.submitter?.getAttribute('value') || 'copy'
  return importServerVolume(props.library, props.series, sources.value, mode, destinationName.value.trim())
}
</script>

<template>
  <label>导入到此系列 <input type="file" multiple accept=".cbz,.zip,.cbr,.rar,.pdf,.epub" :disabled="!!importing" @change="importVolume(library, $event, series)"></label>
  <details>
    <summary>从服务器导入</summary>
    <form @submit.prevent="submit">
      <label>服务器文件路径 <textarea v-model="serverFile" rows="2" placeholder="每行一个绝对路径" required :disabled="!!importing"></textarea></label>
      <label v-if="sources.length <= 1">目标文件名 <input v-model="destinationName" placeholder="留空沿用原名，不含扩展名" :disabled="!!importing"></label>
      <button :disabled="!!importing || !sources.length">复制并导入</button>
      <button value="move" :disabled="!!importing || !sources.length">移动并导入</button>
      <button value="hardlink" :disabled="!!importing || !sources.length">硬链接并导入</button>
    </form>
  </details>
  <span v-if="importing" role="status">{{activeFile ? activeFile + '：' : ''}}{{uploadPercent === 100 ? '正在检查并入库…' : '正在上传…'}}
    <progress v-if="uploadPercent !== 100" :value="uploadPercent" max="100" aria-label="上传进度"/>
  </span>
  <button v-if="importing && uploadPercent !== 100" type="button" @click="cancelUpload">取消上传</button>
  <button v-if="canStopServerImport" type="button" @click="stopServerImport">停止后续导入</button>
  <div v-for="(result, index) in results" :key="index" role="status">
    <span>{{result.name ? result.name + '：' : ''}}{{result.message}}</span>
    <RouterLink v-if="result.id" :to="'/book/'+result.id">打开卷册</RouterLink>
  </div>
  <p v-if="skippedUploads" role="status">另有 {{skippedUploads}} 卷未{{serverImport ? '导入' : '上传'}}</p>
  <button v-if="serverImport && skippedUploads && !importing" type="button" @click="resumeServerImport">继续导入</button>
  <button v-if="retryBatch && !importing" type="button" @click="retryUpload">重试未完成上传</button>
</template>

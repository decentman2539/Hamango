import {onScopeDispose, ref} from 'vue'
import {checkCatalogVersion} from './library'

function uploadVolume(url: string, file: File, signal: AbortSignal, report: (percent: number | undefined) => void) {
  return new Promise<{id:string}>((resolve, reject) => {
    const request = new XMLHttpRequest()
    request.open('POST', url)
    request.upload.onprogress = event => {
      if (event.lengthComputable && event.total > 0) {
        report(Math.min(100, Math.floor(event.loaded * 100 / event.total)))
      }
    }
    request.upload.onload = () => report(100)
    request.onabort = () => reject(signal.reason)
    signal.addEventListener('abort', () => request.abort(), {once:true})
    request.onerror = () => reject(Error('上传连接中断，请重试'))
    request.onload = () => {
      if (request.status !== 201) {
        reject(Error(request.status < 500 ? request.responseText.trim() || '无法导入卷册' : '无法导入卷册'))
        return
      }
      try {
        const book = JSON.parse(request.responseText)
        if (typeof book?.id !== 'string' || !book.id) throw Error()
        resolve(book)
      } catch {
        reject(Error('无法读取导入结果'))
      }
    }
    request.send(file)
  })
}

export function useVolumeImport() {
  const uploadPercent = ref<number>()
  const importing = ref<number>()
  const results = ref<{name?:string; id?:string; message:string}[]>([])
  const resultLibrary = ref<number>()
  const activeFile = ref<string>()
  const skippedUploads = ref(0)
  const serverImport = ref(false)
  const canStopServerImport = ref(false)
  let resumeServerBatch: (() => Promise<void>) | undefined
  function resumeServerImport() {
    return resumeServerBatch?.()
  }
  let serverQueue: AbortController | undefined
  function stopServerImport() {
    serverQueue?.abort()
    canStopServerImport.value = false
  }
  let upload: AbortController | undefined
  let disposed = false
  onScopeDispose(() => { disposed = true })

  function cancelUpload() {
    if (uploadPercent.value !== 100) upload?.abort(Error('已取消上传'))
  }

  type UploadBatch = {library:number; series?:string; files:File[]; showNames:boolean}
  const retryBatch = ref<UploadBatch>()

  async function importVolume(library: number, event: Event, series?: string) {
    const input = event.target as HTMLInputElement
    const files = Array.from(input.files ?? [])
    input.value = ''
    if (!files.length || importing.value) return
    await uploadFiles({library, series, files, showNames:files.length > 1})
  }

  async function retryUpload() {
    if (!retryBatch.value || importing.value) return
    await uploadFiles(retryBatch.value, true)
  }

  async function uploadFiles(batch: UploadBatch, retry = false) {
    const {library, series, files, showNames} = batch
    serverImport.value = false
    const controller = new AbortController()
    upload = controller
    const failed: File[] = []
    try {
      await runImport(library, files.map(file => ({
        name: showNames ? file.name : undefined,
        submit: async () => {
          uploadPercent.value = undefined
          const query = new URLSearchParams({name:file.name})
          if (series) query.set('series', series)
          try {
            return await uploadVolume(`/api/libraries/${library}/import?${query}`, file, controller.signal, percent => {
              uploadPercent.value = percent
            })
          } catch (error) {
            failed.push(file)
            throw error
          }
        },
      })), controller.signal, retry ? 'retry' : 'replace')
      failed.push(...files.slice(files.length - skippedUploads.value))
      if (failed.length) retryBatch.value = {...batch, files:failed}
    } finally {
      upload = undefined
    }
  }

  async function importServerVolume(library: number, series: string, sources: string[], mode: string, destinationName: string, resume = false) {
    if (importing.value || !sources.length) return
    serverImport.value = true
    const controller = new AbortController()
    serverQueue = controller
    let started = 0
    try {
      const query = new URLSearchParams({series})
      await runImport(library, sources.map(source => ({
        name: resume || sources.length > 1 ? source.split('/').pop() : undefined,
        submit: async () => {
          canStopServerImport.value = ++started < sources.length
          uploadPercent.value = 100
          const response = await fetch(`/api/libraries/${library}/import?${query}`, {
            method: 'POST',
            headers: {'Content-Type': 'application/json'},
            body: JSON.stringify({source, mode, destinationName: !resume && sources.length === 1 ? destinationName : ''}),
          })
          if (response.status !== 201) {
            throw Error(response.status < 500 ? (await response.text()).trim() || '无法导入卷册' : '无法导入卷册')
          }
          return response.json()
        },
      })), controller.signal, resume ? 'append' : 'replace')
      if (skippedUploads.value) {
        const remaining = sources.slice(started)
        resumeServerBatch = () => importServerVolume(library, series, remaining, mode, '', true)
      }
    } finally {
      serverQueue = undefined
      canStopServerImport.value = false
    }
  }

  async function runImport(library: number, entries: {name?:string; submit: () => Promise<{id:string}>}[], signal?: AbortSignal, resultMode: 'replace' | 'retry' | 'append' = 'replace') {
    if (importing.value) return
    importing.value = library
    resultLibrary.value = library
    retryBatch.value = undefined
    resumeServerBatch = undefined
    if (resultMode === 'replace') results.value = []
    if (resultMode === 'retry') results.value = results.value.filter(result => result.id)
    skippedUploads.value = 0
    let attempted = 0
    try {
      for (const {name, submit} of entries) {
        if (disposed || signal?.aborted) break
        attempted++
        activeFile.value = name
        try {
          const book = await submit()
          results.value.push({name, id:book.id, message:'导入完成'})
        } catch (cause) {
          results.value.push({name, message:cause instanceof Error ? cause.message : '无法导入卷册'})
        }
      }
    } finally {
      if (signal?.aborted) skippedUploads.value = entries.length - attempted
      importing.value = undefined
      activeFile.value = undefined
      if (results.value.some(result => result.id)) void checkCatalogVersion().catch(() => {})
    }
  }
  return {importing, results, resultLibrary, activeFile, skippedUploads, retryBatch, retryUpload, serverImport, canStopServerImport, stopServerImport, resumeServerImport, importVolume, cancelUpload, importServerVolume, uploadPercent}
}

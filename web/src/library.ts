import {ref, watch, type Ref} from 'vue'
import {user} from './session'
export const creatorFields = [
  {key: 'penciller', label: '铅笔稿'}, {key: 'inker', label: '描线'},
  {key: 'colorist', label: '上色'}, {key: 'letterer', label: '文字'},
  {key: 'coverArtist', label: '封面作者'}, {key: 'editor', label: '编辑'},
] as const
export function creatorLabel(role: string) {
  if (role === 'writer') return '作者'
  return creatorFields.find(field => field.key === (role === 'cover' ? 'coverArtist' : role))?.label ?? role
}
export interface VolumeMetadata extends Partial<Record<typeof creatorFields[number]['key'], string>> { title:string; number:string; writer:string; summary:string; releaseDate:string }
export interface Book extends VolumeMetadata {
  archiveMetadata: VolumeMetadata
  imported?: Partial<VolumeMetadata>
  edits: Partial<VolumeMetadata>
  id: string
  libraryId: string
  added: number
  updated?: string
  metadataUpdated?: string
  series: string
  pages: number
  source: string
  modified: string
  bytes: number
  tags: string[]
}
export type ScanSchedule =
  | {mode:'off'}
  | {mode:'interval'; minutes:number}
  | {mode:'daily'; time:string}
  | {mode:'weekly'; time:string; weekdays:number[]}
  | {mode:'monthly'; time:string; day:number}
  | {mode:'monthly'; time:string; week:number; weekday:number}
export interface LibrarySource { id:string; primary:boolean; name:string; autoCollections:boolean; imageSearch:boolean }
export interface CacheStatus {
 fileBytes: number
 warm: {running:boolean; total:number; checked:number; ready:number; failed:number}
 previewStorage: {
   limitMiB:number
   availableBytes:number | null
   state:'ready'|'limit'|'lowSpace'|'writeFull'|'unavailable'
 }
}
export type CacheGroup = {count:number; bytes:number; hits:number; misses:number}
export type ImageCacheStats = Record<'covers'|'previews'|'reading', CacheGroup> & CacheStatus & {
 previewWarm: Omit<CacheStatus['warm'], 'ready'> & {enabled:boolean; lowSpace:boolean}
}
export const imageCacheURL = '/api/admin/image-cache'
export async function readImageCache(signal:AbortSignal): Promise<ImageCacheStats> {
 const response = await fetch(imageCacheURL, {signal})
 if (!response.ok) throw response
 return response.json()
}
export function previewPauseReason(storage:CacheStatus['previewStorage']) {
 return {
  ready:'',
  limit:'已达到缓存上限',
  lowSpace:'磁盘空间不足',
  writeFull:'磁盘已满或写入配额已用尽',
  unavailable:'无法读取磁盘可用空间',
 }[storage.state]
}
export const libraries=ref<LibrarySource[]>([])
export function formatBytes(bytes: number) {
  if (bytes < 1024) return bytes + ' B'
  const unit = bytes >= 2**40 ? 4 : bytes >= 2**30 ? 3 : bytes >= 2**20 ? 2 : 1
  return (bytes / 1024**unit).toFixed(1) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][unit]
}
export function libraryPath(id: string) {
  return '/library/' + id
}

export function canOpenShelf(library: string | string[] | undefined) {
  return library === undefined || libraries.value.some(source => source.id === library)
}

export function isStandalone(book: {source?:string}) {
  return !!book.source && !book.source.includes('/')
}
export function cardSeries(book: Pick<Book, 'series' | 'title'> & {source?:string}) {
  return isStandalone(book) || book.series === book.title ? undefined : book.series
}
export function seriesVolumeTitle(book: Pick<Book, 'series' | 'title'>) {
  const series = book.series.replace(/^\[(.+)\]$/, '$1')
  const prefix = book.title.match(/^\[([^\]]+)\]\s*/)
  if (!prefix || prefix[1].toLowerCase() !== series.toLowerCase()) return book.title
  return book.title.slice(prefix[0].length) || book.title
}
export function cardSubtitles<T extends {title:string; libraryId?:string; source?:string}>(
  cards: T[], subtitle: (card:T) => string | undefined
) {
  const sameEdition = (card:T) => JSON.stringify([card.libraryId, card.title, subtitle(card)])
  const editions = new Map<string, {count:number; directory:string | null}>()
  const firstLibrary = new Map<string,string>()
  const ambiguous = new Set<string>()
  for (const card of cards) {
    if (card.libraryId === undefined) continue
    if (card.source) {
      const key = sameEdition(card)
      const directory = card.source.slice(0, card.source.lastIndexOf('/') + 1)
      const group = editions.get(key)
      if (group) {
        group.count++
        if (directory !== group.directory) group.directory = null
      } else {
        editions.set(key, {count:1, directory})
      }
    }
    const previous = firstLibrary.get(card.title)
    if (previous !== undefined && previous !== card.libraryId) ambiguous.add(card.title)
    firstLibrary.set(card.title, card.libraryId)
  }
  const names = new Map(libraries.value.map(source => [source.id, source.name]))
  return new Map(cards.map(card => {
    const library = card.libraryId && ambiguous.has(card.title) ? names.get(card.libraryId) : undefined
    const group = editions.get(sameEdition(card))
    let label = subtitle(card)
    if (card.source && group && group.count > 1) {
      label = card.source.slice(group.directory?.length ?? 0)
    }
    return [card, [library, label].filter(Boolean).join(' · ')]
  }))
}
export const seriesPath=(book:Pick<Book,'libraryId'|'series'>)=>libraryPath(book.libraryId)+'/series/'+encodeURIComponent(book.series)
export const message=ref('')
export const loading=ref(true)
export const libraryLoadFailed = ref(false)
export const scanning=ref(false)
export const shelfScanning = ref(false)
export const catalogCheck = ref(0)
export const completedScan = ref(0)
// Keep the current selection mounted until the action ends.
export function useShelfRevision(busy:Ref<boolean>) {
 const revision = ref(completedScan.value)
 watch([completedScan,busy], ([next,paused]) => {
  if (!paused) revision.value = next
 })
 return revision
}
const coverScanRevision = ref(0)
const coverRevisions = ref<Record<string, number>>({})
const seriesCoverRevision = ref(0)
export function seriesCoverURL(library: string, series: string) {
  return '/api/series/cover?' + new URLSearchParams({library,series,v:`${coverScanRevision.value}-${seriesCoverRevision.value}`})
}
export function refreshSeriesCover() { seriesCoverRevision.value++ }
export function coverURL(book: Pick<Book,"id"|"modified">) {
  const revision = coverRevisions.value[book.id] ?? 0
  return '/api/books/'+book.id+'/cover?v='+encodeURIComponent(book.modified)+'-'+coverScanRevision.value+'-'+revision
}
export function refreshCover(book: Book) {
  refreshSeriesCover()
  coverRevisions.value[book.id] = (coverRevisions.value[book.id] ?? 0) + 1
}

export async function load(signal?: AbortSignal){
 const owner = user.value
 loading.value=true
 try{
 const sources=await fetch('/api/libraries', {signal})
 if(!sources.ok)throw Error()
 const result = await sources.json()
 if (owner !== user.value || signal?.aborted) return false
 libraries.value=result
 libraryLoadFailed.value = false
 return true
 }catch{
  if (owner === user.value && !signal?.aborted) libraryLoadFailed.value = true
  return false
 }finally{if (owner === user.value) loading.value=false}
}
export type MaintenanceKind = 'full' | 'deep' | 'metadata' | 'analysis'
export interface ScanJob {
 kind?:MaintenanceKind
 directory?:string
 libraryId?:string
 libraryName?:string
 libraryRemoved?:boolean
 id:number
 state:'running'|'done'|'warning'|'failed'|'interrupted'|'canceled'
 progress?:{phase:'waitingScan'|'directories'|'archives'|'commit'|'waitingPages'|'imageIndex';pages?:number;libraryName?:string;processed:number;total:number;discovered?:number;published?:number}
 started:number
 finished:number
 report:{openReasons?:Record<string,number>;directories?:number;books:number;indexed?:number;pages?:number;opened:number;errors:string[]|null}
}

export const scanStateLabels:Record<ScanJob['state'],string>={
 running:'运行中',done:'已完成',warning:'部分文件失败',failed:'失败',interrupted:'已中断',canceled:'已停止'
}

export function taskTitle(task: Pick<ScanJob, 'kind' | 'libraryId' | 'libraryName' | 'directory'>) {
 const labels = {full:'全量扫描',analysis:'分析书库', metadata:'刷新元数据', deep:'深度扫描'}
 const name = task.libraryName || (task.libraryId ? libraries.value.find(lib => lib.id === task.libraryId)?.name || task.libraryId : '全部书库')
 if (task.directory) return name + ' · 扫描目录 ' + task.directory
 return name + ' · ' + (task.kind && labels[task.kind] || '增量扫描')
}

export function processingPages(progress: ScanJob['progress']) {
 return progress?.phase === 'waitingPages' || progress?.phase === 'imageIndex'
}

export function taskProgress(progress: NonNullable<ScanJob['progress']>, scoped=false) {
 if (progress.phase === 'waitingScan') return '等待检查目录'
 if (progress.phase === 'waitingPages') return '等待处理正文页'
 if (progress.phase === 'imageIndex') return '以图搜漫 · ' + progress.processed + '/' + progress.total + ' 卷 · 已读 ' + (progress.pages ?? 0) + ' 页'
 const prefix = !scoped && progress.libraryName ? progress.libraryName + ' · ' : ''
 if (progress.discovered || progress.published) {
  return prefix + '已发现 ' + (progress.discovered ?? 0) + ' 本 · 已处理 ' + progress.processed + ' 本 · 已上架 ' + (progress.published ?? 0) + ' 本'
 }
 if (progress.phase === 'archives') return prefix + '归档 ' + progress.processed + (progress.total ? '/' + progress.total : '')
 return prefix + (progress.phase === 'directories' ? '检查目录' : '更新书目')
}

export async function stopTask(id:number, signal:AbortSignal) {
 const response = await fetch('/api/tasks/cancel?jobId='+id,{method:'POST',signal})
 // Another administrator may already have finished or stopped this job.
 if (!response.ok && response.status!==409) throw response
}

export async function taskHistory({before, signal}: {
 before?:number; signal?:AbortSignal
} = {}): Promise<{items:ScanJob[];total:number}> {
 const response = await fetch(before ? '/api/tasks?before='+before : '/api/tasks', {signal})
 if (!response.ok) throw response
 const items:ScanJob[] = await response.json()
 return {items,total:Number(response.headers.get('X-Total-Count') ?? items.length)}
}

export type TaskStatus = Pick<ScanJob,'id'|'state'|'progress'|'kind'> & {
 running?:Record<number,ScanJob['progress'] | null>; scanRunning?:boolean
 books:number; opened:number; unindexed:number; activeLibraries?:Record<string,boolean>
}

// Remember only the job number, never the server directory. Reloading or
// switching shelf modes must follow this library even if another job starts.
const addedScans = new Map<string,number>()
const scanKey = (library:string) => 'hamango.scan.' + user.value?.id + '.' + library
export function trackLibraryScan(library:string, id?:number) {
 const key = scanKey(library)
 if (id && Number.isSafeInteger(id) && id>0) {
  addedScans.set(key,id)
  try { sessionStorage.setItem(key,String(id)) } catch { /* Tab memory only. */ }
 } else {
  addedScans.delete(key)
  try { sessionStorage.removeItem(key) } catch { /* Tab memory only. */ }
 }
}
export function libraryScanID(library:string) {
 const key = scanKey(library)
 let id = addedScans.get(key)
 if (id === undefined) {
  try { id = Number(sessionStorage.getItem(key)) } catch { return }
 }
 if (Number.isSafeInteger(id) && id>0) return id
}

export async function taskStatus({id, signal, retryTransient = false}: {
 id?:number; signal?:AbortSignal; retryTransient?:boolean
} = {}): Promise<TaskStatus | undefined> {
 const owner = user.value
 try {
  const response = await fetch('/api/tasks/status'+(id === undefined ? '' : '?jobId='+id), {signal})
  if (response.status === 204) return
  if (response.ok) return await response.json()
  if (!retryTransient || response.status < 500) throw response
 } catch (error) {
  if (!retryTransient || !(error instanceof TypeError)) throw error
 }
 await new Promise(resolve => setTimeout(resolve, 1000))
 if (owner !== user.value) throw Error('登录会话已切换')
 signal?.throwIfAborted()
 return taskStatus({id, signal})
}

interface CatalogVersion {version:string; workVersion:number}
let catalog: CatalogVersion | undefined
export const workRevision = ref(0)

export function initializeLibraries(sources: LibrarySource[], version: string, workVersion: number) {
 libraries.value=sources
 catalog={version, workVersion}
 libraryLoadFailed.value=false
 loading.value=false
}

async function readCatalogVersion(signal?: AbortSignal): Promise<CatalogVersion> {
 const response = await fetch('/api/library/version', {signal})
 if (!response.ok) throw Error('无法读取书目版本')
 const {version, workVersion} = await response.json()
 if (typeof version !== 'string' || !Number.isSafeInteger(workVersion)) throw Error('无效的书目版本')
 return {version, workVersion}
}

export async function checkCatalogVersion(signal?: AbortSignal) {
 if (!scanning.value) return refreshCatalogVersion(signal)
}

async function refreshCatalogVersion(signal?: AbortSignal) {
 // Both manual scans and idle checks can drive a queued library's status.
 catalogCheck.value++
 const adding = shelfScanning.value
 const owner = user.value
 const next = await readCatalogVersion(signal)
 if (signal?.aborted || owner !== user.value) return
 if (next.version === catalog?.version) {
  if (next.workVersion !== catalog.workVersion) {
   catalog = next
   workRevision.value++
   return true
  }
  return false
 }
 if (!await load(signal) || signal?.aborted || owner !== user.value) return
 catalog = next
 // Fresh batches append independent IDs. Keep the already visible covers.
 if (!adding) coverScanRevision.value++
 completedScan.value++
 return true
}

export async function initializeCatalogVersion() {
 const owner = user.value
 const version = await readCatalogVersion().catch(() => undefined)
 if (owner === user.value) catalog = version
}

watch(user, () => {
 scanning.value = false
 addedScans.clear()
 catalog = undefined
}, {flush:'sync'})

export async function scan(retryFailed = false, libraryId?: string, kind?: MaintenanceKind, directory?: string){
 const owner = user.value
 if(scanning.value)return
 scanning.value=true
 let jobID: number | undefined
 try{
  const query = new URLSearchParams()
  if (!kind && !libraryId && !retryFailed) kind = 'full'
  if (kind) query.set('kind', kind)
  if (retryFailed) query.set('retryFailed', 'true')
  if (libraryId !== undefined) query.set('library', libraryId)
  if (directory !== undefined) query.set('directory', directory)
  const res = await fetch('/api/library/scan' + (query.size ? '?' + query : ''), {method:'POST'})
  if (res.status === 409) {
   if (owner === user.value) message.value = '已有扫描任务，请稍后重试'
   return
  }
  if (res.status === 404 && libraryId !== undefined) {
   if (owner === user.value) message.value = '书库已移除'
   return
  }
  if(!res.ok)throw Error()
  const job=await res.json()
  if(!Number.isSafeInteger(job.id) || job.id<1)throw Error()
  if (owner !== user.value) return
  jobID=job.id
  if (libraryId && !directory) trackLibraryScan(libraryId)
  message.value='正在扫描书库，可在后台任务中查看结果'
  while (owner === user.value) {
   const task=await taskStatus({id:jobID,retryTransient:true})
   if (owner !== user.value) return
   if(!task || task.id!==jobID)throw Error()
   const pages = processingPages(task.progress)
   if(task.state!=='running' || pages){
    // The scan slot may have just passed to the new library on screen.
    catalogCheck.value++
    if (pages || task.opened > task.unindexed) coverScanRevision.value++
    await initializeCatalogVersion()
    if (owner !== user.value) return
    await load()
    if (owner !== user.value) return
    completedScan.value++
    if(pages){
     message.value='书目已更新，正文页处理进度可在后台任务查看'
    }else if(task.state==='done'){
     const scope = directory ? '目录 ' + directory + ' ' : libraries.value.find(lib => lib.id === libraryId)?.name || '书库'
     message.value='扫描完成，'+scope+'中有 '+task.books+' 本书'
    }else{
     message.value='书库扫描：'+scanStateLabels[task.state]+'，请在后台任务中查看详情'
    }
    return
   }
   await refreshCatalogVersion().catch(() => {})
   await new Promise(resolve=>setTimeout(resolve,1000))
  }
 }catch{
  if (owner !== user.value) return
  message.value=jobID===undefined
    ? '无法确认扫描是否启动，请查看后台任务'
    : '无法读取扫描任务 #'+jobID+' 的进度，请查看后台任务'
 }finally{if (owner === user.value) scanning.value=false}
}

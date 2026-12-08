import {ref, watch} from 'vue'
import {user} from './session'
export interface VolumeMetadata { title:string; number:string; writer:string; summary:string }
export interface Book extends VolumeMetadata { archiveMetadata:VolumeMetadata; edits:Partial<VolumeMetadata>;id:string; libraryId:number; added:number; title:string; series:string; pages:number; source:string; modified:string; bytes:number; tags:string[]}
export interface LibrarySource { id:number; name:string }
export const libraries=ref<LibrarySource[]>([])
export function cardSeries(book: Pick<Book, 'series' | 'title'>) {
  return book.series === book.title ? undefined : book.series
}
export function cardSubtitles<T extends {title:string; libraryId?:number; source?:string}>(
  cards: T[], subtitle: (card:T) => string | undefined
) {
  const sameEdition = (card:T) => JSON.stringify([card.libraryId, card.title, subtitle(card)])
  const editions = new Map<string, {count:number; directory:string | null}>()
  const firstLibrary = new Map<string,number>()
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
export const seriesPath=(book:Pick<Book,'libraryId'|'series'>)=>'/library/'+book.libraryId+'/series/'+encodeURIComponent(book.series)
export const message=ref('')
export const loading=ref(true)
export const libraryLoadFailed = ref(false)
export const scanning=ref(false)
export const completedScan = ref(0)
const coverScanRevision = ref(0)
const coverRevisions = ref<Record<string, number>>({})
export function coverURL(book: Pick<Book,"id"|"modified">) {
  const revision = coverRevisions.value[book.id] ?? 0
  return '/api/books/'+book.id+'/cover?v='+encodeURIComponent(book.modified)+'-'+coverScanRevision.value+'-'+revision
}
export function refreshCover(book: Book) {
  coverRevisions.value[book.id] = (coverRevisions.value[book.id] ?? 0) + 1
}
export function bookVersion(book: Book) {
  return encodeURIComponent(book.modified) + '-' + book.bytes
}
export function pageURL(book: Book, page = 1) {
  return '/api/books/' + book.id + '/pages/' + page + '?v=' + bookVersion(book)
}
export async function load(){
 const owner = user.value
 loading.value=true
 try{
 const sources=await fetch('/api/libraries')
 if(!sources.ok)throw Error()
 const result = await sources.json()
 if (owner !== user.value) return false
 libraries.value=result
 libraryLoadFailed.value = false
 return true
 }catch{
  if (owner === user.value) libraryLoadFailed.value = true
  return false
 }finally{if (owner === user.value) loading.value=false}
}
export interface ScanJob {
 id:number
 state:'running'|'done'|'warning'|'failed'|'interrupted'
 started:number
 finished:number
 report:{openReasons?:Record<string,number>;directories?:number;books:number;opened:number;errors:string[]|null}
}

export const scanStateLabels:Record<ScanJob['state'],string>={
 running:'运行中',done:'已完成',warning:'部分文件失败',failed:'失败',interrupted:'服务重启时中断'
}

export async function recentTasks(retryTransient = false): Promise<ScanJob[]> {
 let response: Response
 try {
  response = await fetch('/api/tasks')
 } catch (error) {
  if (!retryTransient || !(error instanceof TypeError)) throw error
  await new Promise(resolve => setTimeout(resolve, 1000))
  return recentTasks()
 }
 if (retryTransient && response.status >= 500) {
  await new Promise(resolve => setTimeout(resolve, 1000))
  return recentTasks()
 }
 if (!response.ok) throw Error('无法读取任务')
 return response.json()
}

watch(user, () => { scanning.value = false }, {flush:"sync"})

export async function scan(retryFailed = false){
 const owner = user.value
 if(scanning.value)return
 scanning.value=true
 let jobID: number | undefined
 try{
  const res=await fetch('/api/library/scan'+(retryFailed?'?retryFailed=true':''),{method:'POST'})
  if(!res.ok)throw Error()
  const job=await res.json()
  if(!Number.isSafeInteger(job.id) || job.id<1)throw Error()
  if (owner !== user.value) return
  jobID=job.id
  message.value='正在扫描书库，可在后台任务中查看结果'
  while (owner === user.value) {
   const task=(await recentTasks(true)).find(item=>item.id===jobID)
   if (owner !== user.value) return
   if(!task)throw Error()
   if(task.state!=='running'){
    const newArchives = task.report.openReasons?.unindexed ?? 0
    if (task.report.opened > newArchives) coverScanRevision.value = task.id
    await load()
    if (owner !== user.value) return
    completedScan.value = task.id
    if(task.state==='done'){
     message.value='扫描完成，书库中有 '+task.report.books+' 本书'
    }else{
     message.value='书库扫描：'+scanStateLabels[task.state]+'，请在后台任务中查看详情'
    }
    return
   }
   await new Promise(resolve=>setTimeout(resolve,1000))
  }
 }catch{
  if (owner !== user.value) return
  message.value=jobID===undefined
    ? '无法确认扫描是否启动，请查看后台任务'
    : '无法读取扫描任务 #'+jobID+' 的进度，请查看后台任务'
 }finally{if (owner === user.value) scanning.value=false}
}

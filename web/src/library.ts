import {ref} from 'vue'
export interface VolumeMetadata { title:string; number:string; writer:string; summary:string }
export interface Book extends VolumeMetadata { archiveMetadata:VolumeMetadata; edits:Partial<VolumeMetadata>;id:string; libraryId:number; added:number; title:string; series:string; pages:number; source:string; modified:string; bytes:number; tags:string[]}
export interface LibrarySource { id:number; name:string }
export const libraries=ref<LibrarySource[]>([])
export const seriesPath=(book:Pick<Book,'libraryId'|'series'>)=>'/library/'+book.libraryId+'/series/'+encodeURIComponent(book.series)
export const books=ref<Book[]>([])
export const message=ref('')
export const loading=ref(true)
export const scanning=ref(false)
const coverRevisions = ref<Record<string, number>>({})
export function coverURL(book: Pick<Book,"id"|"modified">) {
  const revision = coverRevisions.value[book.id] ?? 0
  return '/api/books/'+book.id+'/cover?v='+encodeURIComponent(book.modified)+'-'+revision
}
export function refreshCover(book: Book) {
  coverRevisions.value[book.id] = (coverRevisions.value[book.id] ?? 0) + 1
}
export const pageURL=(b:Book,n=1)=>'/api/books/'+b.id+'/pages/'+n
export const catalogLoaded=ref(false)
export async function load(includeBooks=catalogLoaded.value){
 loading.value=true
 try{
 const [res,sources]=await Promise.all([includeBooks?fetch('/api/books'):null,fetch('/api/libraries')])
 if((res && !res.ok) || !sources.ok)throw Error()
 libraries.value=await sources.json()
 if(res){books.value=await res.json();catalogLoaded.value=true}
 }catch{message.value='无法加载书库，请刷新重试'}finally{loading.value=false}
}
export interface ScanJob {
 id:number
 state:'running'|'done'|'warning'|'failed'|'interrupted'
 started:number
 finished:number
 report:{books:number;opened:number;errors:string[]|null}
}

export async function recentTasks():Promise<ScanJob[]> {
 const response=await fetch('/api/tasks')
 if(!response.ok)throw Error('无法读取任务')
 return response.json()
}

export async function scan(){
 if(scanning.value)return
 scanning.value=true
 try{
  const res=await fetch('/api/library/scan',{method:'POST'})
  if(!res.ok)throw Error()
  const {id}=await res.json()
  message.value='正在扫描书库，可在后台任务中查看结果'
  for(;;){
   const task=(await recentTasks()).find(item=>item.id===id)
   if(!task)throw Error()
   if(task.state!=='running'){
    await load()
    if(task.state==='done')message.value='扫描完成，书库中有 '+task.report.books+' 本书'
    else message.value='请在后台任务中查看扫描详情'
    return
   }
   await new Promise(resolve=>setTimeout(resolve,1000))
  }
 }catch{message.value='无法跟踪扫描，请查看后台任务'}finally{scanning.value=false}
}

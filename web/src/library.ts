import {ref} from 'vue'
export interface Book {id:string; libraryId:number; added:number; title:string; series:string; pages:number; source:string; modified:string; bytes:number; tags:string[]}
export interface LibrarySource { id:number; name:string }
export const libraries=ref<LibrarySource[]>([])
export const seriesPath=(book:Book)=>'/library/'+book.libraryId+'/series/'+encodeURIComponent(book.series)
export const books=ref<Book[]>([])
export const message=ref('')
export const loading=ref(true)
export const scanning=ref(false)
export const pageURL=(b:Book,n=1)=>'/api/books/'+b.id+'/pages/'+n
export async function load(){
 loading.value=true
 try{
 const [res,sources]=await Promise.all([fetch('/api/books'),fetch('/api/libraries')])
 if(!res.ok || !sources.ok)throw Error()
 libraries.value=await sources.json()
 books.value=await res.json()
 }catch{message.value='无法加载书库，请刷新重试'}finally{loading.value=false}
}
export async function scan(){
 scanning.value=true
 try{
 const res=await fetch('/api/library/scan',{method:'POST'})
 if(!res.ok)throw Error()
 const report=await res.json()
 message.value=[`已扫描，书库中有 ${report.books} 本书。本次分析 ${report.opened} 个文件。`,...report.errors].join(' ')
 await load()
 }catch{message.value='扫描失败，请重试'}finally{scanning.value=false}
}

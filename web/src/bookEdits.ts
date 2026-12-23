import {refreshCover, type Book, type VolumeMetadata} from './library'
import {waitForLibraryProgress} from './readStatus'
import type {FolderRef} from './CollectionData'

const pendingEdits = new Map<string, Set<Promise<Response>>>()

type Selection = {books:string[]; series:FolderRef[]}
export class RemovalChanged extends Error {}

async function removalRequest(url:string, body?:Selection & {revision?:string}, signal?:AbortSignal) {
  const response = await fetch(url, body ? {
    method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body), signal
  } : {method:'DELETE'}).catch(()=>{throw Error('无法连接服务器，请重试')})
  if (response.status===404) throw new RemovalChanged('部分漫画已不在书库中，请刷新后重选')
  if (response.status===409) throw new RemovalChanged('所选漫画已变化，请重新核对')
  if (!response.ok) throw Error(response.status===403 ? '需要管理员权限' : '无法处理所选漫画，请重试')
  return response
}

export async function previewRemoval(selection:Selection, signal:AbortSignal):Promise<{count:number; revision:string}> {
  return (await removalRequest('/api/books/removal-preview', selection, signal)).json()
}

export function removeBooks(selection:Selection, revision?:string) {
  const [id] = selection.books
  if (id && selection.books.length===1 && !selection.series.length) {
    return trackEdit(id, removalRequest('/api/books/'+encodeURIComponent(id)))
  }
  return trackEdit('', removalRequest('/api/books/remove', {...selection,revision}))
}

function saveEdit(id: string, field: 'tags' | 'metadata' | 'ad-pages', body: unknown) {
  return trackEdit(id, fetch('/api/books/' + encodeURIComponent(id) + '/' + field, {
    method: field === 'ad-pages' ? 'PUT' : 'PATCH',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body)
  }))
}

export async function setBookCover(book: Book, selection: number | File | 'auto', version?: string) {
  const upload = selection instanceof File
  const query = new URLSearchParams()
  if (typeof selection === 'number') {
    query.set('exact', 'true')
    if (version) query.set('fileVersion', version)
  }
  const url = '/api/books/' + encodeURIComponent(book.id) + '/cover'
  await trackEdit(book.id, fetch(query.size ? url+'?'+query : url, {
    method: upload ? 'POST' : 'PUT',
    headers: {'Content-Type': upload ? 'application/octet-stream' : 'application/json'},
    body: upload ? selection : JSON.stringify(selection === 'auto' ? 1 : selection)
  }))
  refreshCover(book)
}

async function trackEdit(id: string, write: Promise<Response>) {
  const writes = pendingEdits.get(id) ?? new Set<Promise<Response>>()
  writes.add(write)
  pendingEdits.set(id, writes)
  try {
    const response = await write
    if (!response.ok) throw Error((await response.text()).trim() || '卷册保存失败')
  } finally {
    writes.delete(write)
    if (!writes.size) pendingEdits.delete(id)
  }
}

export function updateAdPages(id:string, fileVersion:string, previous:number[], pages:number[]) {
  return saveEdit(id, 'ad-pages', {fileVersion, previous, pages})
}

export function updateBookTags(id: string, add: string[], remove: string[]) {
  if (!add.length && !remove.length) return Promise.resolve()
  return saveEdit(id, 'tags', {add, remove})
}

export function updateBookMetadata(id: string, edits: Partial<Record<keyof VolumeMetadata, string | null>>) {
  if (!Object.keys(edits).length) return Promise.resolve()
  return saveEdit(id, 'metadata', edits)
}

export function waitForBookEdits(id?: string) {
  if (id !== undefined) return Promise.allSettled(pendingEdits.get(id) ?? [])
  const writes = Array.from(pendingEdits.values()).flatMap(group => [...group])
  return Promise.allSettled(writes)
}

export function waitForLibraryWrites() {
  return Promise.all([waitForBookEdits(), waitForLibraryProgress()])
}

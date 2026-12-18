import type {VolumeMetadata} from './library'
import {waitForLibraryProgress} from './readStatus'

const pendingEdits = new Map<string, Set<Promise<Response>>>()

async function saveEdit(id: string, field: 'tags' | 'metadata' | 'ad-pages', body: unknown) {
  const writes = pendingEdits.get(id) ?? new Set<Promise<Response>>()
  const write = fetch('/api/books/' + encodeURIComponent(id) + '/' + field, {
    method: field === 'ad-pages' ? 'PUT' : 'PATCH',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body)
  })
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

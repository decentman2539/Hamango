const pendingWrites = new Map<string, Promise<void>>()

let pendingSeriesWrite = Promise.resolve()

export function waitForProgress(id: string) {
  return Promise.all([pendingSeriesWrite, pendingWrites.get(id)])
}

export async function recordedPage(id:string, signal?:AbortSignal):Promise<number> {
  await waitForProgress(id)
  const response = await fetch('/api/books/' + encodeURIComponent(id) + '/progress?recorded=true', {signal})
  if (!response.ok) throw Error('无法读取阅读状态')
  return response.json()
}

export function waitForLibraryProgress() {
  return Promise.all([pendingSeriesWrite, ...pendingWrites.values()])
}

export function setSeriesReadStatus(library: string, series: string, completed: boolean) {
  const write = waitForLibraryProgress().then(async () => {
    const query = new URLSearchParams({library, series})
    const response = await fetch('/api/series/reading?' + query, {
      method: 'PUT', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(completed)
    })
    if (!response.ok) throw Error('系列进度保存失败')
  })
  pendingSeriesWrite = write.catch(() => {})
  return write
}

export function writeProgress(id: string, request: RequestInit, query = '', after?: Promise<void>) {
  const write = Promise.all([waitForProgress(id), after]).then(async () => {
    const response = await fetch('/api/books/' + encodeURIComponent(id) + '/progress' + query, request)
    if (!response.ok) throw Error('无法保存阅读状态')
  })
  const settled = write.catch(() => {})
  pendingWrites.set(id, settled)
  return write.finally(() => {
    if (pendingWrites.get(id) === settled) pendingWrites.delete(id)
  })
}

export async function setReadStatus(id:string, pages:number, completed:boolean, after?:Promise<void>) {
  const request:RequestInit = completed ? {
    method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify(pages)
  } : {method:'DELETE'}
  await writeProgress(id, request, '', after)
}

export async function setVolumeReadStatuses(books: {id:string; pages:number}[], completed:boolean) {
  const failed:string[] = []
  let previous = Promise.resolve()
  // Register every volume before navigation can read its progress; send one write at a time.
  for (const book of books) {
    previous = setReadStatus(book.id, book.pages, completed, previous)
      .catch(() => { failed.push(book.id) })
  }
  await previous
  return failed
}

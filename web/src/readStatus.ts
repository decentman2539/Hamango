const pendingWrites = new Map<string, Promise<void>>()

export function waitForProgress(id: string) {
  return pendingWrites.get(id) ?? Promise.resolve()
}

export function waitForLibraryProgress() {
  return Promise.all(pendingWrites.values())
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

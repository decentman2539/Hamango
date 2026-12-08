const pendingWrites = new Map<string, Promise<void>>()

export function waitForProgress(id: string) {
  return pendingWrites.get(id) ?? Promise.resolve()
}

export function waitForLibraryProgress() {
  return Promise.all(pendingWrites.values())
}

export function writeProgress(id: string, request: RequestInit, query = '') {
  const write = waitForProgress(id).then(async () => {
    const response = await fetch('/api/books/' + encodeURIComponent(id) + '/progress' + query, request)
    if (!response.ok) throw Error('无法保存阅读状态')
  })
  const settled = write.catch(() => {})
  pendingWrites.set(id, settled)
  return write.finally(() => {
    if (pendingWrites.get(id) === settled) pendingWrites.delete(id)
  })
}

export async function setReadStatus(id:string, pages:number, completed:boolean) {
  const request:RequestInit = completed ? {
    method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify(pages)
  } : {method:'DELETE'}
  await writeProgress(id, request)
}

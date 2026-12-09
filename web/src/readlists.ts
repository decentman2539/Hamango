export interface ReadList {
  id: number
  revision: number
  name: string
  books: string[]
}

export interface ListSummary {id:number; revision:number; name:string; count:number}
export async function getSummaries(id?: string, signal?: AbortSignal): Promise<ListSummary[]> {
  const response = await fetch('/api/readlists/summaries' + (id ? '?' + new URLSearchParams({id}) : ''), {signal})
  if (!response.ok) throw Error('无法加载阅读列表')
  return response.json()
}

export async function saveReadList(list: ReadList): Promise<ReadList> {
  const response = await fetch('/api/readlists', {
    method: 'POST',
    headers: {'Content-Type':'application/json'},
    body: JSON.stringify(list)
  })
  if (!response.ok) throw Error((await response.text()).trim() || '无法保存阅读列表')
  return response.json()
}

export interface ReadList {
  id: number
  revision: number
  name: string
  books: string[]
  public?: boolean
}

export interface ListSummary {id:number; revision:number; name:string; count:number; owned:boolean; public:boolean; cover?:string}
export async function getSummaries(id?: string, signal?: AbortSignal): Promise<ListSummary[]> {
  const response = await fetch('/api/readlists/summaries' + (id ? '?' + new URLSearchParams({id}) : ''), {signal})
  if (!response.ok) throw Error('无法加载书单')
  return response.json()
}

export async function saveReadList(list: ReadList): Promise<ReadList> {
  const response = await fetch('/api/readlists', {
    method: 'POST',
    headers: {'Content-Type':'application/json'},
    body: JSON.stringify(list)
  })
  if (!response.ok) throw Error((await response.text()).trim() || '无法保存书单')
  return response.json()
}

export function appendRequest(list:ListSummary, books:string[]) {
  return fetch('/api/readlists/'+list.id+'/members', {
    method:'PATCH', headers:{'Content-Type':'application/json'},
    body:JSON.stringify({action:'append', revision:list.revision, books})
  })
}

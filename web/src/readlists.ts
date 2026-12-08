export interface ReadList {
  id: number
  revision: number
  name: string
  books: string[]
}

export async function getReadLists(availableOnly=false): Promise<ReadList[]> {
  const response = await fetch(availableOnly ? '/api/readlists?available=true' : '/api/readlists')
  if (!response.ok) throw Error('无法加载阅读列表')
  return response.json()
}

export async function saveReadList(list: ReadList): Promise<ReadList> {
  const response = await fetch('/api/readlists', {
    method: 'POST',
    headers: {'Content-Type':'application/json'},
    body: JSON.stringify(list)
  })
  if (!response.ok) throw Error((await response.text()).trim())
  return response.json()
}

export async function setReadStatus(id:string, pages:number, completed:boolean) {
  const request:RequestInit = completed ? {
    method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify(pages)
  } : {method:'DELETE'}
  const response = await fetch('/api/books/' + encodeURIComponent(id) + '/progress', request)
  if (!response.ok) throw Error('无法保存阅读状态')
}

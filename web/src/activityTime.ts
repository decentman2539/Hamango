// Date inputs use local calendar days. The next midnight need not be 24 h away.
export function localDate(at = Date.now()) {
  const d = new Date(at)
  return [d.getFullYear(),String(d.getMonth()+1).padStart(2,'0'),String(d.getDate()).padStart(2,'0')].join('-')
}
export function localMinute(date:Date) {
  const time = [date.getHours(),date.getMinutes()].map(n=>String(n).padStart(2,'0')).join(':')
  return localDate(date.getTime())+' '+time
}
export function historyBounds() {
  const now = Date.now()
  return {min:localDate(now-90*86400000), max:localDate(now)}
}
export function dayQuery(day:string) {
  const params = new URLSearchParams()
  if (day) {
    const d = new Date(day+'T00:00:00')
    params.set('from',String(d.getTime()))
    params.set('until',String(d.setDate(d.getDate()+1)))
  }
  return params
}

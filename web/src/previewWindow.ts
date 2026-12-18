// Page numbers are one-based. Render one extra row on either side of
// the visible area so scrolling doesn't allocate a node for every page.
export function previewWindow(count:number, columns:number, pitch:number, gap:number, top:number, height:number) {
  const firstRow = Math.max(0,Math.floor((top+gap)/pitch))
  const start = firstRow*columns+1
  const end = Math.min(count,Math.ceil((top+height)/pitch)*columns)
  const renderRow = Math.max(0,firstRow-1)
  const first = renderRow*columns+1
  const last = Math.min(count,end+columns)
  const pages = Array.from({length:last-first+1},(_,i)=>first+i)
  return {start,end,renderRow,pages}
}

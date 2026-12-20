import type {User} from './session'

export type PageSize = {width:number; height:number}

// One finished layout per login, in this tab only. Keep intrinsic sizes,
// never a reading position or a zoom-dependent scroll offset.
export const lastStrip = new WeakMap<User, {key:string; sizes:PageSize[]}>()

// CSS scroll extents are finite (33,554,432px in Chromium). Keep the full
// height in JS, but move distant pages out of the flow for very tall books.
// Leave room for a single pinch going from 50% to 400% before remeasuring.
const radius = 1_500_000

export class StripWindow {
  private tops:number[] = []
  private first = 0
  private last = 0
  private gap = 0
  private end = 0
  get base() { return this.tops[this.first] ?? 0 }
  get height() { return this.end }

  measure(strip:HTMLElement, gap:number, padding:number) {
    if (!this.tops.length && strip.clientHeight < 2*radius) return
    this.gap = gap
    let top = 0
    const pages = strip.children
    for (let i=0; i<pages.length; i++) {
      this.tops[i]=top
      top+=pages[i].getBoundingClientRect().height+gap
    }
    this.tops[pages.length]=top
    this.end=top-gap+padding
    if (!this.last) this.last=pages.length
  }

  // Return the zero-based page spanning the reading line, or the following
  // page in a gap. Ordinary strips need no prefix table.
  index(strip:HTMLElement, offset:number, inset:number) {
    if (offset<=0) return 0
    const pages=strip.children
    const line=offset+inset
    const top=this.tops.length ? 0 : strip.getBoundingClientRect().top
    let lo=0, hi=pages.length-1
    while (lo<hi) {
      const mid=(lo+hi)>>>1
      const bottom=this.tops.length ? this.tops[mid+1]-this.gap : pages[mid].getBoundingClientRect().bottom-top
      if (bottom<=line) lo=mid+1
      else hi=mid
    }
    return lo
  }

  top(strip:HTMLElement, index:number) {
    return this.tops[index] ?? strip.children[index].getBoundingClientRect().top-strip.getBoundingClientRect().top
  }

  // Only change the window near its edges. Off-flow pages retain their
  // measured dimensions but never enter the image observer's root margin.
  center(strip:HTMLElement, offset:number) {
    if (!this.tops.length) return
    const pages=strip.children
    const full=this.end<=2*radius
    if (!full && this.tops[this.last]-this.base<=2.5*radius &&
        (!this.first || offset-this.base>radius/3) &&
        (this.last===pages.length || this.tops[this.last]-offset>radius/3)) return
    const first=full ? 0 : this.index(strip,offset-radius,0)
    const last=full ? pages.length : this.index(strip,offset+radius,0)+1
    if (first!==this.first || last!==this.last) {
      for (let i=0;i<pages.length;i++) {
        pages[i].toggleAttribute('data-parked',i<first || i>=last)
      }
      this.first=first
      this.last=last
    }
    if (full) {
      this.tops=[]
      this.end=0
    }
  }
}

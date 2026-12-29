import {watch} from 'vue'

type Region = Element | null | undefined

// An inline panel may live away from its trigger (e.g. teleported search results).
export function useDismissOutside(open:()=>boolean, regions:()=>Region[], dismiss:()=>void) {
  watch(open, (visible, _, cleanup) => {
    if (!visible) return
    const events = new AbortController()
    const options = {capture:true, signal:events.signal}
    function outside(event:Event) {
      if (!regions().some(region => region?.contains(event.target as Node))) dismiss()
    }
    // Focus moves on mousedown. Wait for click before moving the layout under the pointer.
    let pressing = false
    document.addEventListener('mousedown', () => pressing = true, options)
    document.addEventListener('mouseup', () => pressing = false, options)
    document.addEventListener('keydown', () => pressing = false, options)
    document.addEventListener('focusin', event => { if (!pressing) outside(event) }, options)
    document.addEventListener('click', event => {
      // A render between click and change can reset a checkbox before v-model sees it.
      if (event.target instanceof HTMLInputElement && event.target.matches('[type=checkbox],[type=radio]')) {
        setTimeout(() => { if (!events.signal.aborted) outside(event) })
      } else outside(event)
    }, options)
    cleanup(() => events.abort())
  }, {immediate:true})
}

// Tab from an expanded trigger should reach its panel before unrelated toolbar buttons.
export function enterPanel(event:KeyboardEvent) {
  const trigger = event.target as HTMLElement
  if (event.shiftKey || trigger.getAttribute('aria-expanded') !== 'true') return
  const panel = document.getElementById(trigger.getAttribute('aria-controls') || '')
  const first = panel?.querySelector<HTMLElement>('button:enabled, input:enabled:not([type=hidden],[hidden]), select:enabled, a[href]')
  if (!first) return
  event.preventDefault()
  first.focus()
}

// Native popovers handle pointer dismissal and Escape, but stay open when tabbing away.
export function closePopoverOnFocusChange(event:FocusEvent) {
  const from = event.relatedTarget
  const to = event.target
  if (!(from instanceof Element) || !(to instanceof Element)) return
  const panel = from.closest('[popover]') ?? (from instanceof HTMLButtonElement && from.popoverTargetElement)
  if (!(panel instanceof HTMLElement) || !panel.matches(':popover-open')) return
  if (!panel.contains(to) && !(to instanceof HTMLButtonElement && to.popoverTargetElement === panel)) panel.hidePopover()
}

import type {ObjectDirective} from 'vue'
import {cancelImage} from './cancelImage'

function settled(event: Event) {
  const image = event.currentTarget as HTMLImageElement
  if (image.complete) image.classList.remove('image-pending')
}

// Mark only the initial wait. A replacement src keeps the decoded image
// visible until the new image arrives.
export const vImagePlaceholder: ObjectDirective<HTMLImageElement> = {
  beforeMount(image) {
    image.classList.add('image-pending')
    image.addEventListener('load', settled)
    image.addEventListener('error', settled)
  },
  beforeUnmount(image) {
    image.removeEventListener('load', settled)
    image.removeEventListener('error', settled)
  }
}

// Native lazy loading can fetch the entire overscan row of a nested
// scroller. Wait for the thumbnail to intersect both the strip and viewport.
const previews = new IntersectionObserver(entries => {
  for (const {target,isIntersecting} of entries) {
    const image = target as HTMLImageElement
    if (!isIntersecting || !image.isConnected) continue
    previews.unobserve(image)
    image.src = image.dataset.preview!
  }
})
export const vNearbyPreview: ObjectDirective<HTMLImageElement> = {
  mounted(image) { if (image.dataset.preview) previews.observe(image) },
  unmounted(image) { previews.unobserve(image) }
}

function setCover(image: HTMLImageElement, url: string) {
  const card = url + (url.includes('?') ? '&' : '?') + 'size=card'
  image.srcset = card + ' 224w, ' + url + ' 320w'
  image.src = url
}

// ResizeObserver runs before paint. Start on-screen covers at their actual
// slot size there, leaving offscreen cards to the intersection observer.
const coverSizes = new ResizeObserver(entries => {
  const visible: HTMLImageElement[] = []
  for (const entry of entries) {
    const image = entry.target as HTMLImageElement
    if (!image.isConnected || !entry.contentRect.width) continue
    if (!image.hasAttribute('src')) {
      const box = image.getBoundingClientRect()
      if (box.bottom <= 0 || box.top >= innerHeight || box.right <= 0 || box.left >= innerWidth) continue
      visible.push(image)
    }
    image.sizes = Math.ceil(entry.contentRect.width) + 'px'
  }
  // Reserve high priority for the first covers; the rest can share the
  // browser's normal queue without crowding navigation and page requests.
  for (const [i,image] of visible.entries()) {
    nearbyCovers.unobserve(image)
    if (i < 2 && !image.hasAttribute('fetchpriority')) image.fetchPriority = 'high'
    setCover(image, image.dataset.cover!)
  }
})
const nearbyCovers = new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting || !entry.target.isConnected) continue
    const image = entry.target as HTMLImageElement
    if (image.hasAttribute('src') || !entry.boundingClientRect.width) continue
    image.sizes = Math.ceil(entry.boundingClientRect.width) + 'px'
    const box = entry.boundingClientRect
    if (box.bottom <= 0 || box.top >= innerHeight) image.fetchPriority = 'low'
    setCover(image, image.dataset.cover!)
    nearbyCovers.unobserve(image)
  }
}, {rootMargin:'320px 0px'})
export const vNearbyCover: ObjectDirective<HTMLImageElement, string> = {
  ...vImagePlaceholder,
  mounted(image, {value}) {
    image.dataset.cover = value
    coverSizes.observe(image)
    nearbyCovers.observe(image)
  },
  updated(image, {value, oldValue}) {
    if (value === oldValue) return
    image.dataset.cover = value
    if (image.hasAttribute('src')) setCover(image, value)
  },
  unmounted(image) {
    nearbyCovers.unobserve(image)
    coverSizes.unobserve(image)
    cancelImage(image)
  }
}

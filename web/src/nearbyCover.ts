import type {ObjectDirective} from 'vue'

function setCover(image: HTMLImageElement, url: string) {
  const card = url + (url.includes('?') ? '&' : '?') + 'size=card'
  image.srcset = card + ' 224w, ' + url + ' 320w'
  image.src = url
}

// Give the browser the actual grid slot so it can select for pixel density
// and upgrade a card when a grid or sidebar resize makes it wider.
const coverSizes = new ResizeObserver(entries => {
  for (const entry of entries) {
    if (entry.contentRect.width) (entry.target as HTMLImageElement).sizes = Math.ceil(entry.contentRect.width) + 'px'
  }
})
const nearbyCovers = new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting || !entry.target.isConnected) continue
    const image = entry.target as HTMLImageElement
    image.sizes = Math.ceil(entry.boundingClientRect.width) + 'px'
    setCover(image, image.dataset.cover!)
    coverSizes.observe(image)
    nearbyCovers.unobserve(image)
  }
}, {rootMargin:'320px 0px'})
export const vNearbyCover: ObjectDirective<HTMLImageElement, string> = {
  mounted(image, {value}) {
    image.dataset.cover = value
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
  }
}

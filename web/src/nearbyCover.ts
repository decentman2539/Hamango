import type {ObjectDirective} from 'vue'

const nearbyCovers = new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting) continue
    const image = entry.target as HTMLImageElement
    image.src = image.dataset.cover!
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
    if (image.hasAttribute('src')) image.src = value
  },
  unmounted(image) { nearbyCovers.unobserve(image) }
}

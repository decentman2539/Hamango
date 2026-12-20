import type {ObjectDirective} from 'vue'

// A detached <img> can keep fetching its source after a jump or dialog close.
export function cancelImage(image:HTMLImageElement) {
  if (image.complete) return
  image.removeAttribute('src')
  image.removeAttribute('srcset')
}
export const vCancelImage: ObjectDirective<HTMLImageElement> = {beforeUnmount:cancelImage}

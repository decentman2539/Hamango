import type {ObjectDirective} from 'vue'

// A detached <img> can keep fetching its source after a jump or dialog close.
export const vCancelImage: ObjectDirective<HTMLImageElement> = {
  beforeUnmount(image) {
    if (!image.complete) image.removeAttribute('src')
  }
}

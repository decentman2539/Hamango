// PDF page requests must cancel the server renderer when the reader moves on.
export async function renderedImage(src: string, signal: AbortSignal) {
  const response = await fetch(src, {signal})
  if (!response.ok) throw Error()
  const data = await response.blob()
  signal.throwIfAborted()
  return URL.createObjectURL(data)
}

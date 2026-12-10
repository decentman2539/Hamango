const names = new Intl.DisplayNames(['zh-CN'], {type: 'language', fallback: 'none'})

export function languageLabel(value: string): string {
  try {
    return names.of(value) ?? value
  } catch {
    return value
  }
}

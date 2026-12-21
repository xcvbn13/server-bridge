// Copy helper with a synchronous fallback for browsers that reject the async
// Clipboard API during user gestures.
export function copyText(text: string): Promise<boolean> {
  const fallback = () => {
    const prev = document.activeElement as HTMLElement | null
    try {
      const el = document.createElement('textarea')
      el.value = text
      el.style.position = 'fixed'
      el.style.opacity = '0'
      document.body.appendChild(el)
      el.select()
      const ok = document.execCommand('copy')
      el.remove()
      prev?.focus?.({ preventScroll: true })
      return ok
    } catch {
      prev?.focus?.({ preventScroll: true })
      return false
    }
  }
  if (navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text).then(() => true).catch(() => fallback())
  }
  return Promise.resolve(fallback())
}

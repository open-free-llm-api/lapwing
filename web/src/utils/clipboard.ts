/**
 * Safely copies text to clipboard with fallback for restricted WebView environments.
 * Never throws; returns true if copy succeeded, false otherwise.
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false

  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fallback to execCommand below
    }
  }

  if (typeof document === 'undefined') return false

  const openDialogs = document.querySelectorAll('dialog[open]')
  const mountTarget =
    openDialogs.length > 0 ? openDialogs[openDialogs.length - 1] : document.body
  const prevActive = document.activeElement as HTMLElement | null

  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  textarea.style.position = 'fixed'
  textarea.style.top = '0'
  textarea.style.left = '-9999px'
  textarea.style.opacity = '0'
  textarea.style.pointerEvents = 'none'
  mountTarget.appendChild(textarea)

  let ok = false
  try {
    textarea.focus({ preventScroll: true })
    textarea.select()
    textarea.setSelectionRange(0, text.length)
    ok = document.execCommand('copy')
  } catch {
    ok = false
  } finally {
    mountTarget.removeChild(textarea)
    if (prevActive && typeof prevActive.focus === 'function') {
      try {
        prevActive.focus({ preventScroll: true })
      } catch {
        // ignore
      }
    }
  }
  if (ok) return true

  // Final fallback for desktop WebView after async operations expire browser user-gesture tokens.
  if (typeof fetch !== 'undefined') {
    try {
      const res = await fetch('/api/clipboard', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text }),
      })
      if (res.ok) return true
    } catch {
      // ignore
    }
  }
  return false
}

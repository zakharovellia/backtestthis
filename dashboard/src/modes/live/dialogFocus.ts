const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * Traps Tab / Shift+Tab keyboard navigation inside a modal dialog container.
 */
export function trapDialogTab(event: KeyboardEvent, root: HTMLElement | null): void {
  if (event.key !== 'Tab' || !root) return
  const candidates = Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (element) => !element.hasAttribute('hidden') && !element.closest('[hidden]'),
  )
  const visible = candidates.filter((element) => element.getClientRects().length > 0)
  const focusable = visible.length > 0 ? visible : candidates

  if (focusable.length === 0) {
    event.preventDefault()
    root.focus({ preventScroll: true })
    return
  }

  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  const active = document.activeElement
  if (event.shiftKey) {
    if (active === first || active === root || !root.contains(active)) {
      event.preventDefault()
      last.focus()
    }
  } else if (active === last || active === root || !root.contains(active)) {
    event.preventDefault()
    first.focus()
  }
}

import { useEffect, useId, useRef } from 'react'
import { createPortal } from 'react-dom'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import '@/styles/settings-misc.css'

interface HotkeysModalProps {
  open: boolean
  onClose: () => void
}

export function HotkeysModal({ open, onClose }: HotkeysModalProps) {
  const { t } = useI18n()
  const tr = (key: string, vars?: Record<string, string | number>) =>
    t(key as TranslationKey, vars)
  const titleId = useId()
  const okRef = useRef<HTMLButtonElement>(null)
  const restoreRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!open) return
    restoreRef.current = document.activeElement as HTMLElement | null
    const timer = window.setTimeout(() => okRef.current?.focus(), 50)
    return () => {
      window.clearTimeout(timer)
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus()
    }
  }, [open])

  useEffect(() => {
    if (!open) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      onClose()
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [open, onClose])

  if (!open) return null

  const rows: { label: string; keys: string[] }[] = [
    { label: 'set.hk.modes', keys: ['1', '2', '3'] },
    { label: 'set.hk.nav', keys: ['←', '→'] },
    { label: 'set.hk.tools', keys: ['V', 'L', 'T', 'Z', 'E'] },
    { label: 'set.hk.panel', keys: ['I'] },
    { label: 'set.hk.esc', keys: ['Esc'] },
    { label: 'set.hk.settings', keys: [','] },
  ]

  return createPortal(
    <div
      className="backdrop in alert-backdrop"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet alert-sheet">
        <div
          className="alert hotkeys-alert"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          style={{ width: 400, maxWidth: 'calc(100vw - 32px)', textAlign: 'left' }}
        >
          <h3 id={titleId} style={{ textAlign: 'center', marginBottom: 16 }}>
            {tr('settings.section.hotkeys')}
          </h3>
          <div className="kb-grid">
            {rows.map((row) => (
              <div className="kb-row" key={row.label}>
                <span>{t(row.label as TranslationKey)}</span>
                <span className="kb-keys">
                  {row.keys.map((key) => (
                    <span className="kbd" key={key}>
                      {key}
                    </span>
                  ))}
                </span>
              </div>
            ))}
          </div>
          <div className="a-btns" style={{ gridTemplateColumns: '1fr' }}>
            <button type="button" className="btn primary" ref={okRef} onClick={onClose}>
              {tr('set.hk.done')}
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
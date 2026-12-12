import { useEffect, useId, useRef } from 'react'
import { createPortal } from 'react-dom'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { LogoMark } from '@/components/Icons'
import '@/styles/settings-misc.css'

interface AboutModalProps {
  open: boolean
  onClose: () => void
}

export function AboutModal({ open, onClose }: AboutModalProps) {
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

  return createPortal(
    <div
      className="backdrop in alert-backdrop"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet alert-sheet">
        <div
          className="alert about-alert"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
          <div className="a-ico about-ico">
            <LogoMark size={46} className="about-mark" />
          </div>
          <h3 id={titleId}>{tr('set.about.title')}</h3>
          <p>{tr('set.about.text')}</p>
          <p className="faint about-charts">
            <a
              href="https://www.tradingview.com/lightweight-charts/"
              target="_blank"
              rel="noopener noreferrer"
            >
              {tr('set.about.charts')}
            </a>
          </p>
          <div className="a-btns" style={{ gridTemplateColumns: '1fr' }}>
            <button type="button" className="btn primary" ref={okRef} onClick={onClose}>
              {tr('set.about.close')}
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
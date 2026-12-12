import { useEffect, useRef, useState } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import { localeNames } from '@/i18n/translations'
import { CheckIcon, ChevronDownIcon, GlobeIcon } from './Icons'

export function LanguageSwitcher() {
  const { locale, setLocale, locales, t } = useI18n()
  const [open, setOpen] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const handlePointerDown = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false)
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [open])

  return (
    <div className="language-switcher" ref={rootRef}>
      <button
        type="button"
        className="language-trigger"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={t('language.label')}
        title={t('language.label')}
        onClick={() => setOpen((value) => !value)}
      >
        <GlobeIcon size={15} />
        <span>{locale.toUpperCase()}</span>
        <ChevronDownIcon size={12} className={open ? 'is-open' : undefined} />
      </button>
      {open ? (
        <div className="language-menu glass" role="menu" aria-label={t('language.label')}>
          {locales.map((code) => (
            <button
              key={code}
              type="button"
              role="menuitemradio"
              aria-checked={code === locale}
              className={`language-option${code === locale ? ' is-active' : ''}`}
              onClick={() => {
                setLocale(code)
                setOpen(false)
              }}
            >
              <span>{localeNames[code]}</span>
              <span className="language-option-meta">
                <span className="language-code">{code.toUpperCase()}</span>
                {code === locale ? <CheckIcon size={14} /> : null}
              </span>
            </button>
          ))}
        </div>
      ) : null}
    </div>
  )
}

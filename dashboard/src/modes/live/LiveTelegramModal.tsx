import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { apiErrorMessage } from '@/api/client'
import { requestTelegramLink, type TelegramLink } from '@/api/live'
import { CloseIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import './live.css'

export interface LiveTelegramModalProps {
  onClose: () => void
}

/**
 * Привязка Telegram: POST /api/TelegramLink отдаёт одноразовый код, deep link
 * и срок жизни. Сам код backend хранит в Redis, поэтому здесь он только
 * показывается и ссылка открывается в новой вкладке.
 */
export function LiveTelegramModal({ onClose }: LiveTelegramModalProps) {
  const { t } = useI18n()
  const titleId = useId()
  const restoreRef = useRef<HTMLElement | null>(null)
  const [link, setLink] = useState<TelegramLink | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    restoreRef.current = document.activeElement as HTMLElement | null
    let alive = true
    requestTelegramLink()
      .then((value) => {
        if (!alive) return
        setLink(value)
        setError(null)
      })
      .catch((err) => {
        if (alive) setError(apiErrorMessage(err))
      })
      .finally(() => {
        if (alive) setLoading(false)
      })
    return () => {
      alive = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      onClose()
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [onClose])

  const minutes = link ? Math.max(1, Math.round(link.expires_in / 60)) : 0

  return createPortal(
    <div
      className="backdrop in"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet lv-inst-sheet">
        <div className="lv-inst" role="dialog" aria-modal="true" aria-labelledby={titleId}>
          <div className="lv-inst-head">
            <div>
              <h3 id={titleId}>{t('live.tg.title')}</h3>
              <p className="lv-inst-sub">{t('live.tg.subtitle')}</p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              aria-label={t('live.tg.close')}
              title={t('live.tg.close')}
              onClick={onClose}
            >
              <CloseIcon size={14} />
            </button>
          </div>

          <div className="lv-inst-body">
            {loading ? (
              <p className="lv-inst-note">{t('auth.loading')}</p>
            ) : error ? (
              <p className="lv-inst-note err" role="alert">
                {t('live.tg.error')}: {error}
              </p>
            ) : link ? (
              <>
                <p className="lv-inst-note">{t('live.tg.hint', { minutes })}</p>
                <div className="lv-tg-code">
                  <span className="lv-tg-code-label">{t('live.tg.code')}</span>
                  <code className="lv-tg-code-value">{link.code}</code>
                </div>
                <a
                  className="btn primary lv-tg-link"
                  href={link.deep_link}
                  target="_blank"
                  rel="noreferrer"
                >
                  {t('live.tg.open')}
                </a>
                <p className="lv-inst-note lv-tg-deep">
                  <code>{link.deep_link}</code>
                </p>
              </>
            ) : null}
          </div>

          <div className="lv-inst-foot">
            <span className="lv-inst-count">{link ? t('live.tg.expires', { minutes }) : ''}</span>
            <div className="lv-inst-actions">
              <button type="button" className="btn" onClick={onClose}>
                {t('live.tg.close')}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}

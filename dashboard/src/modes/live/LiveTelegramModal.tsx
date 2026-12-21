import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { apiErrorMessage } from '@/api/client'
import { requestTelegramLink, type TelegramLink } from '@/api/live'
import { CloseIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import { trapDialogTab } from './dialogFocus'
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
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const restoreRef = useRef<HTMLElement | null>(null)
  const mountedRef = useRef(true)
  const requestSeqRef = useRef(0)
  const [link, setLink] = useState<TelegramLink | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)

  const loadLink = useCallback(async () => {
    const seq = ++requestSeqRef.current
    setLoading(true)
    setError(null)
    try {
      const value = await requestTelegramLink()
      if (!mountedRef.current || seq !== requestSeqRef.current) return
      setLink(value)
      setError(null)
    } catch (err) {
      if (!mountedRef.current || seq !== requestSeqRef.current) return
      setLink(null)
      setError(apiErrorMessage(err))
    } finally {
      if (mountedRef.current && seq === requestSeqRef.current) {
        setLoading(false)
      }
    }
  }, [])

  useEffect(() => {
    mountedRef.current = true
    restoreRef.current = document.activeElement as HTMLElement | null
    dialogRef.current?.focus({ preventScroll: true })
    void loadLink()
    return () => {
      mountedRef.current = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [loadLink])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        event.stopImmediatePropagation()
        onClose()
        return
      }
      trapDialogTab(event, dialogRef.current)
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [onClose])

  const hasExpiry = Boolean(link && Number.isFinite(link.expires_in) && link.expires_in > 0)
  const minutes = hasExpiry && link ? Math.max(1, Math.round(link.expires_in / 60)) : 0

  return createPortal(
    <div
      className="backdrop in"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet lv-inst-sheet">
        <div
          ref={dialogRef}
          tabIndex={-1}
          className="lv-inst"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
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
              <div className="lv-tg-loading" role="status" aria-live="polite">
                <span className="lv-spinner" aria-hidden="true" />
                <p className="lv-inst-note">{t('auth.loading')}</p>
              </div>
            ) : error ? (
              <p className="lv-inst-note err" role="alert">
                {t('live.tg.error')}: {error}
              </p>
            ) : link ? (
              <>
                <p className="lv-inst-note">{t('live.tg.hint')}</p>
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
            <span className="lv-inst-count">
              {hasExpiry ? t('live.tg.expires', { minutes }) : ''}
            </span>
            <div className="lv-inst-actions">
              {error && !loading ? (
                <button type="button" className="btn primary" onClick={() => void loadLink()}>
                  {t('error.retry')}
                </button>
              ) : null}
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

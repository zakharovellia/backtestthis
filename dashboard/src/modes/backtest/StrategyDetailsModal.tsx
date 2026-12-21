import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  activateStrategyVersion,
  fetchStrategyVersion,
  fetchStrategyVersions,
  type Strategy,
  type StrategyVersion,
  type StrategyVersionSummary,
} from '@/api/strategies'
import { apiErrorMessage } from '@/api/client'
import { CheckIcon, CloseIcon, LinkIcon, RefreshIcon, SparkIcon, TrashIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatVersionHash } from './backtestFormat'

interface StrategyDetailsModalProps {
  strategy: Strategy | null
  manageable: boolean
  onClose: () => void
  onRecalc: (strategy: Strategy) => void
  onEditVersion: (strategy: Strategy, baseVersion: StrategyVersion | null) => void
  onVersionActivated: (strategyId: string, versionHash: string) => void
  onTogglePublic: (strategy: Strategy) => void
  onDelete: (strategy: Strategy) => void
}

export function StrategyDetailsModal({
  strategy,
  manageable,
  onClose,
  onRecalc,
  onEditVersion,
  onVersionActivated,
  onTogglePublic,
  onDelete,
}: StrategyDetailsModalProps) {
  const { t } = useI18n()
  const [versions, setVersions] = useState<StrategyVersionSummary[]>([])
  const [selectedHash, setSelectedHash] = useState<string | null>(null)
  const [version, setVersion] = useState<StrategyVersion | null>(null)
  const [loading, setLoading] = useState(false)
  const [sourceLoading, setSourceLoading] = useState(false)
  const [activatingHash, setActivatingHash] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const isOpen = Boolean(strategy)

  useEffect(() => {
    if (!isOpen) return
    const previousFocus =
      document.activeElement instanceof HTMLElement ? document.activeElement : null
    dialogRef.current?.focus()
    return () => {
      previousFocus?.focus?.()
    }
  }, [isOpen])

  useEffect(() => {
    if (!strategy) return
    let cancelled = false
    setVersions([])
    setSelectedHash(null)
    setVersion(null)
    setError(null)
    if (strategy.generation_status && !strategy.active_version_hash) {
      setLoading(false)
      return
    }
    setLoading(true)
    fetchStrategyVersions(strategy.id)
      .then((list) => {
        if (cancelled) return
        setVersions(list)
        const preferred =
          list.find((item) => item.versionHash === strategy.active_version_hash) ??
          list.find((item) => item.isActive) ??
          list[0]
        setSelectedHash(preferred ? preferred.versionHash : null)
      })
      .catch((caught) => {
        if (!cancelled) setError(apiErrorMessage(caught))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [strategy?.id, strategy?.generation_status, strategy?.active_version_hash])

  useEffect(() => {
    if (!strategy || !selectedHash) {
      setVersion(null)
      setSourceLoading(false)
      return
    }
    let cancelled = false
    setSourceLoading(true)
    fetchStrategyVersion(selectedHash)
      .then((detail) => {
        if (!cancelled) setVersion(detail)
      })
      .catch((caught) => {
        if (!cancelled) setError(apiErrorMessage(caught))
      })
      .finally(() => {
        if (!cancelled) setSourceLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [strategy?.id, selectedHash])

  useEffect(() => {
    if (!strategy) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [strategy, onClose])

  if (!strategy) return null

  const copyLink = () => {
    const url = `${window.location.origin}${window.location.pathname}?strategy=${encodeURIComponent(strategy.id)}#backtest`
    const done = () => toast({ title: t('sd.linkCopied' as TranslationKey), type: 'success' })
    const fail = (caught?: unknown) =>
      toast({
        title: caught ? apiErrorMessage(caught) : t('bt.error' as TranslationKey),
        type: 'error',
      })
    if (navigator.clipboard?.writeText) {
      navigator.clipboard.writeText(url).then(done).catch(fail)
    } else {
      fail()
    }
  }

  const handleActivate = async (versionHash: string) => {
    if (activatingHash) return
    setActivatingHash(versionHash)
    try {
      await activateStrategyVersion(strategy.id, versionHash)
      setVersions((list) =>
        list.map((item) => ({ ...item, isActive: item.versionHash === versionHash })),
      )
      setSelectedHash(versionHash)
      onVersionActivated(strategy.id, versionHash)
      toast({ title: t('sd.activatedToast' as TranslationKey), type: 'success' })
    } catch (caught) {
      toast({ title: apiErrorMessage(caught), type: 'error' })
    } finally {
      setActivatingHash(null)
    }
  }

  const publicKey: TranslationKey = strategy.is_public ? 'bt.mine.shared' : 'bt.mine.private'
  const isPseudo = Boolean(strategy.generation_status && !strategy.active_version_hash)

  return createPortal(
    <div className="bt-modal-backdrop ns-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div
        className="bt-modal sd-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="sd-title"
        ref={dialogRef}
        tabIndex={-1}
      >
        <header className="bt-modal-head ns-head">
          <div className="bt-modal-title">
            <b id="sd-title">{strategy.name}</b>
            <small>
              {strategy.owner ? `@${strategy.owner}` : t('bt.bank.system' as TranslationKey)}
              {' · '}
              {t(publicKey)}
            </small>
          </div>
          <button type="button" className="btn plain icon" onClick={onClose} aria-label={t('ns.close')} title={t('ns.close')}>
            <CloseIcon size={15} />
          </button>
        </header>

        <div className="bt-modal-body sd-body">
          <section className="sd-sec">
            <h4>{t('sd.idea')}</h4>
            <blockquote className="sd-quote">
              {strategy.description || t('sd.none' as TranslationKey)}
            </blockquote>
          </section>

          <section className="sd-sec">
            <h4>{t('sd.params')}</h4>
            <dl className="sd-kv">
              <dt>{t('sd.version')}</dt>
              <dd>
                {strategy.active_version_hash
                  ? formatVersionHash(strategy.active_version_hash)
                  : t('sd.none' as TranslationKey)}
              </dd>
              <dt>{t('bt.bank.col.state')}</dt>
              <dd>
                {strategy.generation_status
                  ? `${t((
                      strategy.generation_status === 'implementing'
                        ? 'bt.gen.status.implementing'
                        : strategy.generation_status === 'implemented'
                          ? 'bt.gen.status.implemented'
                          : strategy.generation_status === 'cancelled'
                            ? 'bt.gen.status.cancelled'
                            : 'bt.gen.status.failed'
                    ) as TranslationKey)} · `
                  : ''}
                {strategy.islivetradingon ? `${t('bt.bank.badge.live' as TranslationKey)} · ` : ''}
                {strategy.isexecutionon ? `${t('bt.bank.badge.exec' as TranslationKey)} · ` : ''}
                {strategy.generation_status && !strategy.active_version_hash
                  ? ''
                  : strategy.isactive
                    ? t('bt.bank.state.active' as TranslationKey)
                    : t('bt.bank.badge.inactive' as TranslationKey)}
              </dd>
            </dl>
          </section>

          <section className="sd-sec sd-sec-wide">
            <h4>
              {t('sd.versions' as TranslationKey)}{' '}
              <span className="sd-count">{versions.length}</span>
            </h4>
            {loading ? (
              <p className="bt-note">{t('sd.loading' as TranslationKey)}</p>
            ) : error ? (
              <p className="bt-note">{error}</p>
            ) : versions.length ? (
              <ul className="sd-versions">
                {versions.map((item) => {
                  const isActive =
                    item.isActive || item.versionHash === strategy.active_version_hash
                  const isSelected = item.versionHash === selectedHash
                  return (
                    <li key={item.versionHash} className={isSelected ? 'is-selected' : undefined}>
                      <button
                        type="button"
                        className="sd-ver-btn"
                        aria-pressed={isSelected}
                        onClick={() => setSelectedHash(item.versionHash)}
                      >
                        <code>{formatVersionHash(item.versionHash)}</code>
                        <small>{item.createdAt}</small>
                      </button>
                      {isActive ? (
                        <span className="badge long sd-ver-badge">
                          {t('bt.launch.versionActive' as TranslationKey)}
                        </span>
                      ) : manageable ? (
                        <button
                          type="button"
                          className="btn sm plain sd-ver-activate"
                          disabled={activatingHash !== null}
                          onClick={() => void handleActivate(item.versionHash)}
                        >
                          <CheckIcon size={12} />
                          {t('sd.activateVersion' as TranslationKey)}
                        </button>
                      ) : null}
                    </li>
                  )
                })}
              </ul>
            ) : (
              <p className="bt-note">{t('sd.noVersions' as TranslationKey)}</p>
            )}
          </section>

          <section className="sd-sec sd-sec-wide">
            <h4>
              {t('sd.source' as TranslationKey)}
              {selectedHash ? (
                <code className="sd-source-ver">{formatVersionHash(selectedHash)}</code>
              ) : null}
            </h4>
            {sourceLoading ? (
              <p className="bt-note">{t('sd.loading' as TranslationKey)}</p>
            ) : version?.source ? (
              <pre className="sd-source">{version.source}</pre>
            ) : (
              <p className="bt-note">{t('sd.sourceHidden' as TranslationKey)}</p>
            )}
          </section>
        </div>

        <footer className="ns-foot">
          {strategy.active_version_hash ? (
            <button type="button" className="btn sm tinted" onClick={() => onRecalc(strategy)}>
              <RefreshIcon size={13} />
              {t('bt.bank.recalc' as TranslationKey)}
            </button>
          ) : null}
          {manageable && !isPseudo ? (
            <button
              type="button"
              className="btn sm primary"
              onClick={() => onEditVersion(strategy, version)}
            >
              <SparkIcon size={13} />
              {t('sd.newVersion' as TranslationKey)}
            </button>
          ) : null}
          {manageable ? (
            <>
              {!isPseudo ? (
                <label className="bt-mine-share-toggle" title={t(publicKey)}>
                  <span className="switch sm">
                    <input
                      type="checkbox"
                      checked={strategy.is_public}
                      onChange={() => onTogglePublic(strategy)}
                    />
                    <span />
                  </span>
                  <small>{t(publicKey)}</small>
                </label>
              ) : null}
              <button type="button" className="btn sm" onClick={() => onDelete(strategy)}>
                <TrashIcon size={13} />
                {t((isPseudo ? 'bt.gen.cancelTitle' : 'ns.deleteOk') as TranslationKey)}
              </button>
            </>
          ) : null}
          {!isPseudo ? (
            <button type="button" className="btn sm" onClick={copyLink}>
              <LinkIcon size={13} />
              {t('sd.copyLink' as TranslationKey)}
            </button>
          ) : null}
          <span className="bt-grow" />
          <button type="button" className="btn" onClick={onClose}>
            {t('ns.cancel' as TranslationKey)}
          </button>
        </footer>
      </div>
    </div>,
    document.body,
  )
}

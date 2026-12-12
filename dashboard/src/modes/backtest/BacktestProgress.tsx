import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatVersionHash } from './backtestFormat'
import { progressPercent, runInProgress, type BacktestRun } from './backtestResult'

interface BacktestProgressProps {
  run: BacktestRun
  cancelling: boolean
  errorText: string | null
  onCancel: () => void
  onRetry: () => void
}

export function BacktestProgress({
  run,
  cancelling,
  errorText,
  onCancel,
  onRetry,
}: BacktestProgressProps) {
  const { t } = useI18n()
  const percent = progressPercent(run)
  const inProgress = runInProgress(run.status)

  if (run.status === 'error') {
    return (
      <div className="bt-state glass" role="alert">
        <span className="bt-state-ico is-error" aria-hidden="true">
          !
        </span>
        <h3>{t('bt.state.error')}</h3>
        <p>{run.error || errorText || t('bt.error')}</p>
        <p className="bt-note">
          {run.strategyName || formatVersionHash(run.versionHash)} · {run.symbol} ·{' '}
          {formatVersionHash(run.versionHash)}
        </p>
        <div className="bt-state-actions">
          <button type="button" className="btn primary" onClick={onRetry}>
            {t('bt.state.retry')}
          </button>
        </div>
      </div>
    )
  }

  if (run.status === 'cancelled') {
    return (
      <div className="bt-state glass">
        <span className="bt-state-ico" aria-hidden="true">
          ■
        </span>
        <h3>{t('bt.state.cancelled')}</h3>
        <p className="bt-note">
          {run.strategyName || formatVersionHash(run.versionHash)} · {run.symbol}
        </p>
        <div className="bt-state-actions">
          <button type="button" className="btn primary" onClick={onRetry}>
            {t('bt.state.restart')}
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="bt-state glass">
      <span className="bt-spinner lg" aria-hidden="true" />
      <h3>{t('bt.progress.title')}</h3>
      <p>
        {run.strategyName || formatVersionHash(run.versionHash)} · {run.symbol} ·{' '}
        <span className="bt-faint">{formatVersionHash(run.versionHash)}</span>
      </p>
      {run.stage ? (
        <p className="bt-note">
          {t('bt.progress.stage')}: {run.stage}
        </p>
      ) : null}
      <div className="bt-bar">
        <i style={{ width: `${percent ?? 0}%` }} />
      </div>
      <p className="bt-note">
        {percent === null
          ? t('bt.progress.waiting')
          : t('bt.progress.bars', {
              completed: run.progressCompleted,
              total: run.progressTotal,
            })}
        {percent !== null ? ` · ${Math.round(percent)}%` : ''}
      </p>
      <div className="bt-state-actions">
        <button
          type="button"
          className="btn"
          disabled={cancelling || !inProgress}
          onClick={onCancel}
        >
          {cancelling ? t('bt.progress.cancelling') : t('bt.progress.cancel')}
        </button>
      </div>
      {errorText ? (
        <p className="bt-note" role="status">
          {t('bt.progress.pollError' as TranslationKey)}: {errorText}
        </p>
      ) : null}
    </div>
  )
}

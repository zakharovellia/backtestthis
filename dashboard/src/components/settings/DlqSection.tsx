import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  archiveDlqMessage,
  dlqPayloadExcerpt,
  dlqReason,
  fetchDlqMessage,
  fetchDlqMessages,
  formatDlqBytes,
  mergeDlqPage,
  prettyDlqPayload,
  requeueDlqMessage,
  sortDlqMessages,
  type DlqListState,
  type DlqMessageDetail,
  type DlqMessageSummary,
  type DlqStateFilter,
} from '@/api/dlq'
import { apiErrorMessage } from '@/api/client'
import { ArrowRightIcon, ChevronDownIcon, RefreshIcon, TrashIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { confirmDialog } from '@/components/ConfirmHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { useSettings } from '@/settings/SettingsContext'
import { timeZoneFor } from '@/utils/time'
import '@/styles/dlq.css'

const FILTERS: readonly { id: DlqStateFilter; key: TranslationKey }[] = [
  { id: 'all', key: 'dlq.filterAll' },
  { id: 'new', key: 'dlq.filterNew' },
  { id: 'archived', key: 'dlq.filterArchived' },
  { id: 'requeued', key: 'dlq.filterRequeued' },
]

const SKELETON_ROWS = 5

function stateLabelKey(state: DlqMessageSummary['state']): TranslationKey {
  return `dlq.state.${state}` as TranslationKey
}

export function DlqSection() {
  const { t, locale } = useI18n()
  const { settings } = useSettings()
  const [list, setList] = useState<DlqListState | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [appending, setAppending] = useState(false)
  const [stateFilter, setStateFilter] = useState<DlqStateFilter>('all')
  const [queueFilter, setQueueFilter] = useState('')
  const [expandedId, setExpandedId] = useState<number | null>(null)
  const [detail, setDetail] = useState<DlqMessageDetail | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState<string | null>(null)
  const [busy, setBusy] = useState<number | null>(null)
  const detailRequest = useRef(0)

  const timeFormat = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, {
        timeStyle: 'medium',
        timeZone: timeZoneFor(settings.timezone),
      }),
    [locale, settings.timezone],
  )
  const dateFormat = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, {
        dateStyle: 'short',
        timeZone: timeZoneFor(settings.timezone),
      }),
    [locale, settings.timezone],
  )
  const stampFormat = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, {
        dateStyle: 'short',
        timeStyle: 'medium',
        timeZone: timeZoneFor(settings.timezone),
      }),
    [locale, settings.timezone],
  )

  const load = useCallback(async () => {
    setLoading(true)
    setError(null)
    try {
      const page = await fetchDlqMessages({ state: stateFilter, dlq: queueFilter || null })
      setList(mergeDlqPage(null, page))
    } catch (caught) {
      setError(apiErrorMessage(caught))
    } finally {
      setLoading(false)
    }
  }, [stateFilter, queueFilter])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    detailRequest.current += 1
    setExpandedId(null)
    setDetail(null)
    setDetailError(null)
    setDetailLoading(false)
  }, [stateFilter, queueFilter])

  const refresh = useCallback(async () => {
    await load()
    if (expandedId !== null) {
      const token = ++detailRequest.current
      setDetailError(null)
      try {
        const fresh = await fetchDlqMessage(expandedId)
        if (detailRequest.current === token) setDetail(fresh)
      } catch (caught) {
        if (detailRequest.current === token) setDetailError(apiErrorMessage(caught))
      }
    }
  }, [load, expandedId])

  const loadMore = async () => {
    if (!list || !list.has_more || list.messages.length === 0 || appending) return
    setAppending(true)
    try {
      const page = await fetchDlqMessages({
        state: stateFilter,
        dlq: queueFilter || null,
        beforeId: list.messages[list.messages.length - 1].id,
      })
      setList((current) => mergeDlqPage(current, page))
    } catch (caught) {
      toast({ type: 'error', title: t('dlq.loadFail'), sub: apiErrorMessage(caught) })
    } finally {
      setAppending(false)
    }
  }

  const openMessage = async (id: number) => {
    const token = ++detailRequest.current
    setExpandedId(id)
    setDetail(null)
    setDetailError(null)
    setDetailLoading(true)
    try {
      const fresh = await fetchDlqMessage(id)
      if (detailRequest.current === token) setDetail(fresh)
    } catch (caught) {
      if (detailRequest.current === token) setDetailError(apiErrorMessage(caught))
    } finally {
      if (detailRequest.current === token) setDetailLoading(false)
    }
  }

  const toggleMessage = (message: DlqMessageSummary) => {
    if (expandedId === message.id) {
      detailRequest.current += 1
      setExpandedId(null)
      setDetail(null)
      setDetailError(null)
      setDetailLoading(false)
      return
    }
    void openMessage(message.id)
  }

  const applyUpdate = (updated: DlqMessageSummary) => {
    setList((current) =>
      current
        ? {
            ...current,
            messages: current.messages.map((item) => (item.id === updated.id ? updated : item)),
          }
        : current,
    )
    setDetail((current) => (current && current.id === updated.id ? { ...current, ...updated } : current))
  }

  const refreshRow = async (id: number) => {
    try {
      const fresh = await fetchDlqMessage(id)
      setList((current) =>
        current
          ? {
              ...current,
              messages: current.messages.map((item) =>
                item.id === fresh.id
                  ? {
                      ...item,
                      state: fresh.state,
                      requeued_at: fresh.requeued_at,
                      requeue_error: fresh.requeue_error,
                      archived_at: fresh.archived_at,
                    }
                  : item,
              ),
            }
          : current,
      )
      setDetail((current) => (current && current.id === fresh.id ? fresh : current))
    } catch {
      /* the row keeps its previous state until the next refresh */
    }
  }

  const archive = async (message: Pick<DlqMessageSummary, 'id' | 'dlq' | 'source_queue'>) => {
    if (busy !== null) return
    const ok = await confirmDialog({
      title: t('dlq.archiveTitle'),
      message: t('dlq.archiveConfirm', {
        dlq: message.dlq,
        days: list?.retention_days ?? 0,
      }),
      ok: t('dlq.archiveOk'),
      cancel: t('dlq.cancel'),
      danger: true,
      icon: 'trash',
    })
    if (!ok) return
    setBusy(message.id)
    try {
      const updated = await archiveDlqMessage(message.id)
      applyUpdate(updated)
      toast({ type: 'success', title: t('dlq.archived') })
    } catch (caught) {
      toast({ type: 'error', title: t('dlq.archiveFail'), sub: apiErrorMessage(caught) })
    } finally {
      setBusy(null)
    }
  }

  const requeue = async (message: Pick<DlqMessageSummary, 'id' | 'dlq' | 'source_queue'>) => {
    if (busy !== null) return
    const ok = await confirmDialog({
      title: t('dlq.requeueTitle'),
      message: t('dlq.requeueConfirm', { queue: message.source_queue }),
      ok: t('dlq.requeueOk'),
      cancel: t('dlq.cancel'),
    })
    if (!ok) return
    setBusy(message.id)
    try {
      const updated = await requeueDlqMessage(message.id)
      applyUpdate(updated)
      toast({ type: 'success', title: t('dlq.requeued'), sub: message.source_queue })
    } catch (caught) {
      toast({ type: 'error', title: t('dlq.requeueFail'), sub: apiErrorMessage(caught) })
      await refreshRow(message.id)
    } finally {
      setBusy(null)
    }
  }

  const copyPayload = async (payload: string) => {
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard is unavailable')
      await navigator.clipboard.writeText(prettyDlqPayload(payload))
      toast({ type: 'success', title: t('dlq.copied') })
    } catch {
      toast({ type: 'error', title: t('dlq.copyFail') })
    }
  }

  const fmt = (iso: string | null): string => (iso ? stampFormat.format(new Date(iso)) : '—')

  const counts = list?.counts ?? { new: 0, requeued: 0, archived: 0 }
  const routes = list?.routes ?? []
  const rows = useMemo(() => sortDlqMessages(list?.messages ?? []), [list])

  if (loading) {
    return (
      <div className="group dlq-skeleton" aria-busy="true" aria-label={t('dlq.loading')}>
        <div className="row dlq-toolbar">
          <span className="dlq-skel dlq-skel-chip" />
          <span className="dlq-skel dlq-skel-chip" />
          <span className="dlq-skel dlq-skel-chip" />
          <span className="dlq-skel dlq-skel-chip" />
          <span className="dlq-skel dlq-skel-select" />
        </div>
        {Array.from({ length: SKELETON_ROWS }).map((_, index) => (
          <div className="dlq-skel-row" key={index}>
            {Array.from({ length: 7 }).map((__, cell) => (
              <span className="dlq-skel" key={cell} />
            ))}
          </div>
        ))}
      </div>
    )
  }

  if (error) {
    return (
      <div className="group">
        <div className="row">
          <div className="t">
            <b>{t('dlq.error')}</b>
            <small>{error}</small>
          </div>
          <div className="ctl">
            <button type="button" className="btn sm" onClick={() => void load()}>
              <RefreshIcon size={13} />
              {t('dlq.retry')}
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <>
      <div className="group">
        <div className="row dlq-toolbar">
          <div className="set-seg" role="group" aria-label={t('dlq.f.state')}>
            {FILTERS.map((filter) => {
              const count =
                filter.id === 'all'
                  ? counts.new + counts.requeued + counts.archived
                  : counts[filter.id]
              return (
                <button
                  key={filter.id}
                  type="button"
                  className={stateFilter === filter.id ? 'on' : undefined}
                  aria-pressed={stateFilter === filter.id}
                  onClick={() => setStateFilter(filter.id)}
                >
                  {t(filter.key)}
                  {count > 0 ? ` · ${count}` : ''}
                </button>
              )
            })}
          </div>
          <select
            className="select dlq-queue"
            value={queueFilter}
            aria-label={t('dlq.f.dlq')}
            onChange={(event) => setQueueFilter(event.target.value)}
          >
            <option value="">{t('dlq.allQueues')}</option>
            {routes.map((route) => (
              <option key={route.dlq} value={route.dlq}>
                {route.dlq}
              </option>
            ))}
          </select>
          <div className="ctl">
            <button type="button" className="btn sm" onClick={() => void refresh()}>
              <RefreshIcon size={13} />
              {t('dlq.refresh')}
            </button>
          </div>
        </div>
      </div>

      <div className="group dlq-table-group">
        {rows.length === 0 ? (
          <div className="dlq-empty">
            <b>{t('dlq.empty')}</b>
            <small>{t('dlq.emptyHint')}</small>
          </div>
        ) : (
          <table className="dlq-table">
            <colgroup>
              <col className="dlq-col-time" />
              <col className="dlq-col-queue" />
              <col className="dlq-col-kind" />
              <col className="dlq-col-reason" />
              <col className="dlq-col-tries" />
              <col className="dlq-col-payload" />
              <col className="dlq-col-actions" />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t('dlq.col.time')}</th>
                <th scope="col">{t('dlq.col.queue')}</th>
                <th scope="col">{t('dlq.col.kind')}</th>
                <th scope="col">{t('dlq.col.reason')}</th>
                <th scope="col" className="dlq-num">
                  {t('dlq.col.deaths')}
                </th>
                <th scope="col">{t('dlq.col.payload')}</th>
                <th scope="col">{t('dlq.col.actions')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((message) => {
                const open = expandedId === message.id
                const reason = dlqReason(message)
                const excerpt = dlqPayloadExcerpt(message)
                const collected = new Date(message.collected_at)
                return (
                  <Fragment key={message.id}>
                    <tr className={open ? 'dlq-main-row is-open' : 'dlq-main-row'}>
                      <td data-label={t('dlq.col.time')}>
                        <div className="dlq-cell dlq-time">
                          <b>{timeFormat.format(collected)}</b>
                          <small>{dateFormat.format(collected)}</small>
                        </div>
                      </td>
                      <td data-label={t('dlq.col.queue')}>
                        <div className="dlq-cell">
                          <span className="dlq-q-name" title={message.source_queue}>
                            {message.source_queue}
                          </span>
                          <span className="dlq-q-sub">
                            <span className={`dlq-badge dlq-badge-${message.state}`}>
                              {t(stateLabelKey(message.state))}
                            </span>
                            <span className="dlq-q-dlq" title={message.dlq}>
                              {message.dlq}
                            </span>
                          </span>
                        </div>
                      </td>
                      <td data-label={t('dlq.col.kind')}>
                        <div className="dlq-cell dlq-kind" title={message.message_kind ?? undefined}>
                          {message.message_kind ?? '—'}
                        </div>
                      </td>
                      <td data-label={t('dlq.col.reason')}>
                        <div className="dlq-cell dlq-reason" title={reason || undefined}>
                          {reason || '—'}
                        </div>
                      </td>
                      <td data-label={t('dlq.col.deaths')}>
                        <div className="dlq-cell dlq-tries">{message.deaths}</div>
                      </td>
                      <td data-label={t('dlq.col.payload')}>
                        <div className="dlq-cell">
                          <button
                            type="button"
                            className="dlq-payload-toggle"
                            aria-expanded={open}
                            title={excerpt || t('dlq.col.payload')}
                            onClick={() => toggleMessage(message)}
                          >
                            <span className="dlq-payload-text">{excerpt || '—'}</span>
                            <ChevronDownIcon
                              size={12}
                              className={open ? 'dlq-chev is-open' : 'dlq-chev'}
                            />
                          </button>
                        </div>
                      </td>
                      <td data-label={t('dlq.col.actions')}>
                        <div className="dlq-cell dlq-row-actions">
                          <button
                            type="button"
                            className="btn sm icon"
                            title={t('dlq.requeueTitle')}
                            aria-label={t('dlq.requeueTitle')}
                            disabled={busy === message.id || message.state === 'requeued'}
                            onClick={() => void requeue(message)}
                          >
                            <ArrowRightIcon size={13} />
                          </button>
                          <button
                            type="button"
                            className="btn sm icon is-danger"
                            title={t('dlq.archiveTitle')}
                            aria-label={t('dlq.archiveTitle')}
                            disabled={busy === message.id || message.state === 'archived'}
                            onClick={() => void archive(message)}
                          >
                            <TrashIcon size={13} />
                          </button>
                        </div>
                      </td>
                    </tr>
                    {open ? (
                      <tr className="dlq-detail-row">
                        <td colSpan={7}>
                          {detailLoading ? (
                            <div className="dlq-detail-state">
                              <span className="spinner xs" />
                              {t('dlq.loading')}
                            </div>
                          ) : detailError ? (
                            <div className="dlq-detail-state is-error">
                              <span>{detailError}</span>
                              <button
                                type="button"
                                className="btn sm"
                                onClick={() => void openMessage(message.id)}
                              >
                                <RefreshIcon size={13} />
                                {t('dlq.retry')}
                              </button>
                            </div>
                          ) : detail ? (
                            <div className="dlq-detail">
                              <div className="dlq-detail-bar">
                                <b>{t('dlq.payload')}</b>
                                <button
                                  type="button"
                                  className="btn sm"
                                  onClick={() => void copyPayload(detail.payload)}
                                >
                                  {t('dlq.copy')}
                                </button>
                              </div>
                              <pre className="dlq-pre">{prettyDlqPayload(detail.payload)}</pre>
                              <div className="dlq-detail-bar">
                                <b>{t('dlq.headers')}</b>
                              </div>
                              <pre className="dlq-pre">{JSON.stringify(detail.headers, null, 2)}</pre>
                              <div className="dlq-facts">
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.collected')}</span>
                                  <span className="dlq-fact-v">{fmt(detail.collected_at)}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.dead')}</span>
                                  <span className="dlq-fact-v">{fmt(detail.dead_at)}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.dlq')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.dlq}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.source')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.source_queue}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.exchange')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.exchange ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.routing')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.routing_key ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.contentType')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.content_type ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.appId')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.app_id ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.messageId')}</span>
                                  <span className="dlq-fact-v dlq-mono">{detail.message_id ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.reason')}</span>
                                  <span className="dlq-fact-v">{detail.reason ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.deaths')}</span>
                                  <span className="dlq-fact-v">{detail.deaths}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.state')}</span>
                                  <span className="dlq-fact-v">{t(stateLabelKey(detail.state))}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.archived')}</span>
                                  <span className="dlq-fact-v">{fmt(detail.archived_at)}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.requeued')}</span>
                                  <span className="dlq-fact-v">{fmt(detail.requeued_at)}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.requeueError')}</span>
                                  <span className="dlq-fact-v">{detail.requeue_error ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.error')}</span>
                                  <span className="dlq-fact-v">{detail.error ?? '—'}</span>
                                </div>
                                <div className="dlq-fact">
                                  <span className="dlq-fact-k">{t('dlq.f.size')}</span>
                                  <span className="dlq-fact-v">
                                    {formatDlqBytes(detail.payload_bytes)}
                                  </span>
                                </div>
                              </div>
                            </div>
                          ) : null}
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        )}
      </div>

      {rows.length > 0 ? (
        <div className="dlq-foot">
          <span className="dlq-shown">{t('dlq.shown', { count: rows.length })}</span>
          {list?.has_more ? (
            <button
              type="button"
              className="btn sm"
              disabled={appending}
              onClick={() => void loadMore()}
            >
              {t('dlq.more')}
            </button>
          ) : null}
        </div>
      ) : null}
      <div className="g-note">{t('dlq.note')}</div>
    </>
  )
}
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { apiErrorMessage } from '@/api/client'
import { updateProviderAccount } from '@/api/providers'
import { RefreshIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import { useAccounts } from '@/settings/AccountsContext'
import { accountsView, providerInitial, toAccountView } from '@/settings/accounts'
import {
  accountRisk,
  accountRiskSection,
  applyRiskPatch,
  createAccountRiskWriter,
  markSaving,
  reconcileLossText,
  sameAccountRisk,
  type AccountRisk,
  type AccountRiskPatch,
} from '@/settings/accountRisk'
import type { ProviderAccount } from '@/settings/providerForms'
import { useSettings } from '@/settings/SettingsContext'
import '@/styles/settings-sections.css'

type RangeStyle = CSSProperties & { '--p': string }

function MinusIcon({ size = 13 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.2"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M5 12h14" />
    </svg>
  )
}

function PlusIcon({ size = 13 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.2"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M12 5v14M5 12h14" />
    </svg>
  )
}

export function AccountSection() {
  const { settings, update } = useSettings()
  const { t, locale } = useI18n()
  const { accounts, loading, error, reload, replaceAccount } = useAccounts()
  const state = accountsView({ accounts, loading, error }, settings.conn)

  const [committed, setCommitted] = useState<Record<string, AccountRisk>>({})
  const [preview, setPreview] = useState<Record<string, AccountRisk>>({})
  const [lossText, setLossText] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState<Record<string, boolean>>({})

  const writer = useMemo(
    () =>
      createAccountRiskWriter({
        save: updateProviderAccount,
        describeError: apiErrorMessage,
      }),
    [],
  )
  const focusedLoss = useRef<string | null>(null)
  const previousRisks = useRef<Record<string, AccountRisk>>({})
  const committedRef = useRef<Record<string, AccountRisk>>({})

  useEffect(() => {
    const next = Object.fromEntries(
      accountRiskSection(accounts).rows.map((row) => [row.account.id, row.risk]),
    )
    const prev = previousRisks.current
    setLossText((current) =>
      reconcileLossText({
        text: current,
        previous: prev,
        next,
        focused: focusedLoss.current,
      }),
    )
    previousRisks.current = next
    committedRef.current = next
    setCommitted(next)
    setPreview((current) => {
      const merged: Record<string, AccountRisk> = {}
      for (const [id, risk] of Object.entries(next)) {
        const before = prev[id]
        const unchanged = before !== undefined && sameAccountRisk(before, risk)
        if ((writer.isPending(id) || unchanged) && current[id]) {
          merged[id] = current[id]
        } else {
          merged[id] = risk
        }
      }
      return merged
    })
  }, [accounts, writer])

  const riskFormatter = new Intl.NumberFormat(locale, {
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  })

  const section = accountRiskSection(accounts)
  const committedOf = (account: ProviderAccount): AccountRisk =>
    committed[account.id] ?? accountRisk(account)
  const previewOf = (account: ProviderAccount): AccountRisk =>
    preview[account.id] ?? committedOf(account)

  const commit = async (account: ProviderAccount, patch: AccountRiskPatch) => {
    if (writer.isPending(account.id)) return
    const base = committedOf(account)
    const next = applyRiskPatch(base, patch)
    if (sameAccountRisk(base, next)) return
    setPreview((current) => ({ ...current, [account.id]: next }))
    setSaving((current) => markSaving(current, account.id, true))
    const outcome = await writer.save({ account, previous: base, patch })
    setSaving((current) => markSaving(current, account.id, false))
    if (!outcome) return
    if (outcome.status === 'saved') {
      committedRef.current = { ...committedRef.current, [account.id]: outcome.risk }
      setCommitted((current) => ({ ...current, [account.id]: outcome.risk }))
      setPreview((current) => ({ ...current, [account.id]: outcome.risk }))
      replaceAccount(outcome.account)
      toast({ type: 'success', title: t('set.acc.saved'), sub: account.label })
    } else {
      const fallback = committedRef.current[account.id] ?? accountRisk(account)
      setPreview((current) => ({ ...current, [account.id]: fallback }))
      toast({ type: 'error', title: t('set.acc.saveFail'), sub: outcome.message })
    }
  }

  const commitLoss = (account: ProviderAccount, raw: string) => {
    if (raw.trim() === '') return
    const parsed = Number(raw.trim().replace(',', '.'))
    if (!Number.isFinite(parsed)) return
    void commit(account, { maxDailyLossPct: parsed })
  }

  const patchPreview = (account: ProviderAccount, patch: AccountRiskPatch) => {
    setPreview((current) => ({
      ...current,
      [account.id]: applyRiskPatch(previewOf(account), patch),
    }))
  }

  return (
    <div className="account-section">
      <p className="set-desc acc-head">
        <span>{t('set.acc.desc')}</span>
      </p>

      <div className="g-title">{t('set.acc.accounts')}</div>

      {state.status === 'loading' ? (
        <div className="group">
          <div className="row">
            <div className="t faint">{t('acc.loading')}</div>
          </div>
        </div>
      ) : state.status === 'error' ? (
        <div className="group">
          <div className="row">
            <div className="t">
              <b>{t('acc.error')}</b>
              <small>{state.message}</small>
            </div>
            <div className="ctl">
              <button type="button" className="btn sm" onClick={() => void reload()}>
                <RefreshIcon size={13} />
                {t('acc.retry')}
              </button>
            </div>
          </div>
        </div>
      ) : section.empty ? (
        <div className="group">
          <div className="row">
            <div className="t faint">{t('set.acc.empty')}</div>
          </div>
        </div>
      ) : (
        section.rows.map(({ account }) => {
          const view = toAccountView(account, settings.conn)
          const risk = previewOf(account)
          const busy = saving[account.id] === true
          const pct = ((risk.riskPct - 0.1) / 4.9) * 100
          const lossValue =
            lossText[account.id] ??
            (risk.maxDailyLossPct === null ? '' : String(risk.maxDailyLossPct))
          const positions = risk.maxPositions
          return (
            <div className="group" key={account.id}>
              <div className="row">
                <span
                  className={`ex-ava${view.exchange ? ` ${view.exchange}` : ''}`}
                  aria-hidden="true"
                >
                  {providerInitial(view.provider)}
                  {view.connected === null ? null : (
                    <i className={`st${view.connected ? '' : ' off'}`} />
                  )}
                </span>
                <div className="t">
                  <b>{view.label}</b>
                  <small>
                    {view.provider} · {view.externalAccountId} · {view.currency}
                  </small>
                </div>
                <div className="v faint">
                  {view.active ? t('set.acc.active') : t('set.acc.inactive')}
                </div>
              </div>

              <div className="row col risk-row">
                <div className="risk-head">
                  <div className="t">
                    <b>{t('set.acc.risk', { name: view.label })}</b>
                    <small>{t('set.acc.riskHint')}</small>
                  </div>
                  <div className="risk-fig">
                    <div className="risk-big">
                      <b>{riskFormatter.format(risk.riskPct)}%</b>
                    </div>
                  </div>
                </div>
                <input
                  type="range"
                  min={0.1}
                  max={5}
                  step={0.1}
                  value={risk.riskPct}
                  disabled={busy}
                  aria-label={t('set.acc.risk', { name: view.label })}
                  style={{ '--p': `${pct}%` } as RangeStyle}
                  onChange={(event) =>
                    patchPreview(account, { riskPct: Number(event.target.value) })
                  }
                  onPointerUp={(event) =>
                    void commit(account, { riskPct: Number(event.currentTarget.value) })
                  }
                  onKeyUp={(event) =>
                    void commit(account, { riskPct: Number(event.currentTarget.value) })
                  }
                  onBlur={(event) =>
                    void commit(account, { riskPct: Number(event.currentTarget.value) })
                  }
                />
                <div className="risk-scale faint">
                  <span>{t('set.acc.riskMin')}</span>
                  <span>2%</span>
                  <span>{t('set.acc.riskMax')}</span>
                </div>
              </div>

              <div className="row">
                <div className="t">
                  <b>{t('set.acc.maxLoss')}</b>
                  <small>{t('set.acc.maxLossHint')}</small>
                </div>
                <div className="ctl">
                  <div className="input-wrap acc-loss-input">
                    <input
                      className="input"
                      type="number"
                      min={0.5}
                      max={20}
                      step={0.5}
                      value={lossValue}
                      disabled={busy}
                      placeholder={t('set.acc.noLimit')}
                      aria-label={t('set.acc.maxLoss')}
                      onChange={(event) =>
                        setLossText((current) => ({
                          ...current,
                          [account.id]: event.target.value,
                        }))
                      }
                      onFocus={() => {
                        focusedLoss.current = account.id
                      }}
                      onBlur={(event) => {
                        focusedLoss.current = null
                        if (writer.isPending(account.id)) return
                        commitLoss(account, event.target.value)
                        setLossText((current) => {
                          const next = { ...current }
                          delete next[account.id]
                          return next
                        })
                      }}
                    />
                    <span className="suffix">%</span>
                  </div>
                  {risk.maxDailyLossPct === null ? null : (
                    <button
                      type="button"
                      className="btn plain sm icon"
                      disabled={busy}
                      title={t('set.acc.clearLimit')}
                      aria-label={t('set.acc.clearLimit')}
                      onClick={() => void commit(account, { maxDailyLossPct: null })}
                    >
                      <MinusIcon size={12} />
                    </button>
                  )}
                </div>
              </div>

              <div className="row">
                <div className="t">
                  <b>{t('set.acc.maxPos')}</b>
                </div>
                <div className="ctl">
                  <span className="stepper-val tnum">
                    {positions === null ? t('set.acc.noLimit') : positions}
                  </span>
                  <div className="stepper">
                    <button
                      type="button"
                      disabled={busy || positions === null || positions <= 1}
                      aria-label={t('set.acc.maxPosDown')}
                      onClick={() =>
                        void commit(account, { maxPositions: (positions ?? 1) - 1 })
                      }
                    >
                      <MinusIcon />
                    </button>
                    <button
                      type="button"
                      disabled={busy || (positions !== null && positions >= 30)}
                      aria-label={t('set.acc.maxPosUp')}
                      onClick={() =>
                        void commit(account, { maxPositions: (positions ?? 0) + 1 })
                      }
                    >
                      <PlusIcon />
                    </button>
                  </div>
                  {positions === null ? null : (
                    <button
                      type="button"
                      className="btn plain sm icon"
                      disabled={busy}
                      title={t('set.acc.clearLimit')}
                      aria-label={t('set.acc.clearLimit')}
                      onClick={() => void commit(account, { maxPositions: null })}
                    >
                      <MinusIcon size={12} />
                    </button>
                  )}
                </div>
              </div>
            </div>
          )
        })
      )}

      {section.empty ? null : (
        <p className="set-desc faint">{t('set.acc.balancesNote')}</p>
      )}

      {section.toggleVisible ? (
        <div className="group">
          <div className="row">
            <div className="t">
              <b>{t('set.acc.toBacktest')}</b>
            </div>
            <div className="ctl">
              <label className="switch">
                <input
                  type="checkbox"
                  checked={settings.riskToBacktest}
                  aria-label={t('set.acc.toBacktest')}
                  onChange={(event) => update('riskToBacktest', event.target.checked)}
                />
                <span />
              </label>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  )
}

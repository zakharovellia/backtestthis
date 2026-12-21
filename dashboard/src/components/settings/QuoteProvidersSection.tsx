import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  fetchProviderSettings,
  saveProviderConnection,
  testProviderConnection,
} from '@/api/providers'
import { apiErrorMessage } from '@/api/client'
import { CheckIcon, RefreshIcon } from '@/components/Icons'
import { ProviderAvatar } from '@/components/settings/ProviderAvatar'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import {
  buildQuoteProbePayload,
  checkRecordFromTest,
  type ProviderCheckRecord,
  type ProviderConnection,
  type ProviderSpec,
} from '@/settings/providerForms'
import {
  checkAgoText,
  quoteCountText,
  quoteProviderMeta,
  quoteProbeStatus,
  sortQuoteProviders,
} from '@/settings/quoteProviders'
import '@/styles/settings-sections.css'

const TOKEN_FIELD = 'token'

interface Loaded {
  providers: readonly ProviderSpec[]
  connections: readonly ProviderConnection[]
}

function EyeIcon({ size = 14 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6Z" />
      <circle cx="12" cy="12" r="3" />
    </svg>
  )
}

function AlertIcon({ size = 13 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M12 3.5 2.5 20h19L12 3.5Z" />
      <path d="M12 10v4" />
      <path d="M12 17.2v.1" />
    </svg>
  )
}

export function QuoteProvidersSection() {
  const { t, locale } = useI18n()

  const [loaded, setLoaded] = useState<Loaded | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [checks, setChecks] = useState<Record<string, ProviderCheckRecord | null>>({})
  const [draftTokens, setDraftTokens] = useState<Record<string, string>>({})
  const [testedDraftTokens, setTestedDraftTokens] = useState<Record<string, string>>({})
  const [tokenVisible, setTokenVisible] = useState<Record<string, boolean>>({})
  const [probing, setProbing] = useState<string | null>(null)
  const [savingToken, setSavingToken] = useState<string | null>(null)

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      const settings = await fetchProviderSettings()
      setLoaded({ providers: settings.providers, connections: settings.connections })
    } catch (error) {
      setLoaded(null)
      setLoadError(apiErrorMessage(error))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const cards = useMemo(
    () => (loaded ? sortQuoteProviders(loaded.providers.filter((spec) => spec.quoteProbeSupported)) : []),
    [loaded],
  )

  const serviceTokenOf = (code: string): { connection: ProviderConnection | null; saved: boolean } => {
    const connection =
      loaded?.connections.find(
        (item) => item.provider === code && item.owner === null && item.isActive,
      ) ?? null
    const saved =
      connection?.secrets.some((secret) => secret.fieldKey === TOKEN_FIELD && secret.hasValue) ??
      false
    return { connection, saved }
  }

  const statusOf = (spec: ProviderSpec) => {
    const check =
      checks[spec.code] !== undefined
        ? checks[spec.code]
        : spec.lastCheck
    const draft = draftTokens[spec.code] ?? ''
    return quoteProbeStatus({
      testing: probing === spec.code,
      tokenRequired: spec.serviceConnectionRequired,
      hasToken: serviceTokenOf(spec.code).saved || draft.trim() !== '',
      lastCheck: check,
    })
  }

  const replaceConnection = (saved: ProviderConnection) => {
    setLoaded((prev) => {
      if (!prev) return prev
      const rest = prev.connections.filter(
        (item) => item.id !== saved.id && !(item.provider === saved.provider && item.owner === null),
      )
      return { ...prev, connections: [...rest, saved] }
    })
  }

  const handleSaveToken = async (spec: ProviderSpec) => {
    const draft = (draftTokens[spec.code] ?? '').trim()
    if (draft === '' || savingToken !== null) return
    const { connection } = serviceTokenOf(spec.code)
    setSavingToken(spec.code)
    try {
      const saved = await saveProviderConnection({
        ...(connection ? { id: connection.id } : {}),
        provider: spec.code,
        label: connection?.label ?? spec.name,
        is_service: true,
        settings: { ...(connection?.settings ?? {}) },
        secrets: { [TOKEN_FIELD]: draft },
      })
      replaceConnection(saved)
      setDraftTokens((prev) => ({ ...prev, [spec.code]: '' }))
      setTestedDraftTokens((prev) => {
        if (!(spec.code in prev)) return prev
        const next = { ...prev }
        delete next[spec.code]
        return next
      })
      setTokenVisible((prev) => ({ ...prev, [spec.code]: false }))
      toast({
        type: 'success',
        title: t('set.pr.tokenSaved'),
        sub: t('set.pr.tokenSavedSub', { name: spec.name }),
      })
    } catch (error) {
      toast({ type: 'error', title: t('set.pr.tokenSaveFail'), sub: apiErrorMessage(error) })
    } finally {
      setSavingToken(null)
    }
  }

  const handleProbe = async (spec: ProviderSpec) => {
    if (probing !== null) return
    const draft = draftTokens[spec.code] ?? ''
    const trimmedDraft = draft.trim()
    const { saved } = serviceTokenOf(spec.code)
    if (spec.serviceConnectionRequired && !saved && trimmedDraft === '') {
      toast({ type: 'error', title: t('set.pr.testFail'), sub: t('set.pr.probe.noToken') })
      return
    }
    setProbing(spec.code)
    try {
      const result = await testProviderConnection(buildQuoteProbePayload(spec.code, draft))
      setChecks((prev) => ({ ...prev, [spec.code]: checkRecordFromTest(result) }))
      setTestedDraftTokens((prev) => {
        const next = { ...prev }
        if (result.ok && trimmedDraft !== '') next[spec.code] = trimmedDraft
        else delete next[spec.code]
        return next
      })
      const latency = result.latencyMs === null ? '' : ` · ${t('set.ex.ms', { ms: result.latencyMs })}`
      toast({
        type: result.ok ? 'success' : 'error',
        title: result.ok ? t('set.ex.testOk') : t('set.pr.testFail'),
        sub: result.ok ? `${spec.name}${latency}` : `${spec.name} · ${result.error ?? ''}`,
      })
    } catch (error) {
      setTestedDraftTokens((prev) => {
        if (!(spec.code in prev)) return prev
        const next = { ...prev }
        delete next[spec.code]
        return next
      })
      setChecks((prev) => ({
        ...prev,
        [spec.code]: {
          ok: false,
          latencyMs: null,
          checkedAt: new Date().toISOString(),
          summary: null,
          error: apiErrorMessage(error),
        },
      }))
      toast({ type: 'error', title: t('set.pr.testFail'), sub: `${spec.name} · ${apiErrorMessage(error)}` })
    } finally {
      setProbing(null)
    }
  }

  if (loadError) {
    return (
      <div className="exchange-section">
        <p className="set-desc">{t('set.pr.desc')}</p>
        <p className="g-note">{loadError}</p>
        <div className="ex-actions">
          <button type="button" className="btn" onClick={() => void load()}>
            <RefreshIcon size={14} />
            {t('error.retry')}
          </button>
        </div>
      </div>
    )
  }

  if (!loaded) {
    return (
      <div className="exchange-section">
        <p className="set-desc">{t('set.pr.desc')}</p>
        <p className="g-note" aria-live="polite">
          <span className="spinner" /> {t('set.ex.loading')}
        </p>
      </div>
    )
  }

  return (
    <div className="exchange-section">
      <p className="set-desc">{t('set.pr.desc')}</p>

      {cards.map((spec) => {
        const check = checks[spec.code] !== undefined ? checks[spec.code] : spec.lastCheck
        const status = statusOf(spec)
        const meta = quoteProviderMeta(spec.code)
        const draftToken = draftTokens[spec.code] ?? ''
        const visible = tokenVisible[spec.code] ?? false
        const { saved: tokenSaved } = serviceTokenOf(spec.code)
        const testing = status === 'testing'
        const avatarState =
          status === 'ok' ? 'ok' : status === 'error' ? 'err' : status === 'testing' ? 'wait' : 'off'
        const countText = quoteCountText(spec.code, spec.instrumentsCount, locale)
        const channel = meta ? t(meta.channel, { count: countText ?? spec.instrumentsCount }) : spec.code
        const now = checkAgoText(check?.checkedAt ?? null, locale)
        const detail = check?.summary ?? (meta ? t(meta.okDetail) : '')
        const draftChecked =
          draftToken.trim() !== '' &&
          check?.ok === true &&
          testedDraftTokens[spec.code] === draftToken.trim()

        return (
          <section className="ex-sec prov-sec" id={`prov_${spec.code}`} key={spec.code}>
            <div className="g-title ex-g-title prov-head">
              <span className="ex-title">
                <ProviderAvatar provider={spec.code} state={avatarState} />
                {spec.name}
                <span className="prov-routes">
                  {spec.instrumentExchanges.map((exchange) => (
                    <span className="badge gray" key={exchange}>
                      {exchange}
                    </span>
                  ))}
                </span>
              </span>
              <span className="conn-status" data-pst={status} aria-live="polite">
                {status === 'testing' ? (
                  <>
                    <span className="dot orange" />
                    {t('set.pr.status.testing')}
                  </>
                ) : status === 'ok' ? (
                  <>
                    <span className="dot pulse" />
                    {t('set.pr.status.ok')}
                    {check?.latencyMs !== null && check?.latencyMs !== undefined
                      ? ` · ${t('set.ex.ms', { ms: check.latencyMs })}`
                      : ''}
                  </>
                ) : status === 'error' ? (
                  <>
                    <span className="dot red" />
                    {t('set.pr.status.error')}
                  </>
                ) : status === 'no-token' ? (
                  <>
                    <span className="dot gray" />
                    {t('set.pr.status.noToken')}
                  </>
                ) : (
                  <>
                    <span className="dot gray" />
                    {t('set.pr.status.idle')}
                  </>
                )}
              </span>
            </div>

            <div className="group">
              {spec.serviceConnectionRequired ? (
                <div className="row">
                  <div className="t">
                    <b>
                      {t('set.pr.token')}
                      <span className={`badge ${tokenSaved ? 'long' : 'orange'}`}>
                        {tokenSaved ? t('set.pr.token.saved') : t('set.pr.token.missing')}
                      </span>
                    </b>
                    <small>{t('set.pr.token.hint')}</small>
                  </div>
                  <div className="ctl prov-token-ctl">
                    <div className="input-wrap prov-token-inp">
                      <input
                        className="input"
                        id={`ptok_${spec.code}`}
                        type={visible ? 'text' : 'password'}
                        value={draftToken}
                        autoComplete="off"
                        spellCheck={false}
                        placeholder={t('set.pr.token.placeholder')}
                        aria-label={t('set.pr.token')}
                        onChange={(event) =>
                          setDraftTokens((prev) => ({ ...prev, [spec.code]: event.target.value }))
                        }
                        onKeyDown={(event) => {
                          if (event.key === 'Enter') void handleSaveToken(spec)
                        }}
                      />
                      <button
                        type="button"
                        className="btn plain sm icon eye"
                        aria-label={visible ? t('set.pr.token.hide') : t('set.pr.token.show')}
                        title={visible ? t('set.pr.token.hide') : t('set.pr.token.show')}
                        onClick={() => setTokenVisible((prev) => ({ ...prev, [spec.code]: !visible }))}
                      >
                        <EyeIcon />
                      </button>
                    </div>
                    <button
                      type="button"
                      className={`btn${draftToken.trim() !== '' ? ' primary' : ''}`}
                      disabled={draftToken.trim() === '' || savingToken !== null}
                      aria-busy={savingToken === spec.code}
                      onClick={() => void handleSaveToken(spec)}
                    >
                      {savingToken === spec.code ? (
                        <>
                          <span className="spinner" />
                          {t('set.ex.save')}
                        </>
                      ) : (
                        t('set.ex.save')
                      )}
                    </button>
                  </div>
                </div>
              ) : null}

              <div className="row prov-diag-row">
                <div className="t">
                  <b>{channel}</b>
                  <small className={testing ? 'prov-testing-txt' : undefined}>
                    {status === 'testing' ? (
                      t('set.pr.diag.testing', { target: meta?.target ?? spec.code })
                    ) : status === 'ok' ? (
                      <>
                        <CheckIcon size={12} />{' '}
                        {t('set.pr.diag.ok', {
                          ago: now,
                          detail: draftChecked ? t('set.pr.diag.draftOk') : detail,
                        })}
                      </>
                    ) : status === 'error' ? (
                      <>
                        <AlertIcon />{' '}
                        {t('set.pr.diag.error', {
                          detail: check?.error ?? t('set.pr.diag.errorDefault'),
                          ago: now,
                        })}
                      </>
                    ) : status === 'no-token' ? (
                      t('set.pr.diag.noToken')
                    ) : (
                      t('set.pr.diag.idle', { target: meta?.target ?? spec.code })
                    )}
                  </small>
                </div>
                <div className="ctl prov-test-ctl">
                  <button
                    type="button"
                    className="btn prov-test-btn"
                    disabled={probing !== null}
                    aria-busy={testing}
                    onClick={() => void handleProbe(spec)}
                  >
                    {testing ? (
                      <>
                        <span className="spinner xs" />
                        {t('set.pr.status.testing')}
                      </>
                    ) : (
                      <>
                        <RefreshIcon size={14} />
                        {t('set.pr.probe')}
                      </>
                    )}
                  </button>
                </div>
              </div>
            </div>
          </section>
        )
      })}
    </div>
  )
}

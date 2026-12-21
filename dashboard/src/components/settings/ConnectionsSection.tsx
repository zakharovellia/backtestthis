import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  createProviderAccount,
  deleteProviderAccount,
  deleteProviderConnection,
  fetchProviderAccounts,
  fetchProviderSettings,
  saveProviderConnection,
  testProviderConnection,
} from '@/api/providers'
import { apiErrorMessage } from '@/api/client'
import { confirmDialog } from '@/components/ConfirmHost'
import { ChevronDownIcon, RefreshIcon, TrashIcon } from '@/components/Icons'
import { exchangeIdOf, ProviderAvatar } from '@/components/settings/ProviderAvatar'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import { isTranslationKey, type TranslationKey } from '@/i18n/translations'
import {
  blankDraft,
  buildSavePayload,
  buildTestPayload,
  draftFromConnection,
  missingRequiredFields,
  type DiscoveredAccount,
  type ProviderAccount,
  type ProviderConnection,
  type ProviderDraft,
  type ProviderField,
  type ProviderFieldOption,
  type ProviderSecretState,
  type ProviderSpec,
  type ProviderTestResult,
} from '@/settings/providerForms'
import { useAccounts } from '@/settings/AccountsContext'
import { getSettingsSnapshot } from '@/settings/settings'
import { useSettings } from '@/settings/SettingsContext'
import '@/styles/settings-sections.css'

interface LoadedProviders {
  providers: readonly ProviderSpec[]
  connections: readonly ProviderConnection[]
  accounts: readonly ProviderAccount[]
}

interface ConnectionView {
  spec: ProviderSpec
  connection: ProviderConnection
}

type BusyAction = 'test' | 'save' | 'create' | 'delete' | 'account'

const NEW_CONNECTION = 'new'

interface BusyState {
  connectionId: string
  action: BusyAction
}

interface CreatingState {
  provider: ProviderSpec
  draft: ProviderDraft
}

function agoText(at: number | null, locale: string): string {
  if (!at) return '—'
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - at)
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  if (diff < 45) return rtf.format(0, 'second')
  if (diff < 3600) return rtf.format(-Math.floor(diff / 60), 'minute')
  if (diff < 86400) return rtf.format(-Math.floor(diff / 3600), 'hour')
  return rtf.format(-Math.floor(diff / 86400), 'day')
}

interface FieldRowsProps {
  spec: ProviderSpec
  draft: ProviderDraft
  savedSecrets: readonly ProviderSecretState[]
  translate: (key: TranslationKey, vars?: Record<string, string | number>) => string
  label: (key: string) => string
  onChange: (field: ProviderField, value: string) => void
}

function optionLabelOf(
  fieldKey: string,
  option: ProviderFieldOption,
  label: (key: string) => string,
): string {
  if (option.labelKey) return label(option.labelKey)
  const key = `prov.opt.${fieldKey}.${option.value}`
  const translated = isTranslationKey(key) ? label(key) : key
  return translated === key ? option.value : translated
}

function FieldRows({
  spec,
  draft,
  savedSecrets,
  translate,
  label,
  onChange,
}: FieldRowsProps) {
  return (
    <>
      {spec.fields.map((field) => {
        const fieldLabel = label(field.labelKey)
        if (field.kind === 'select') {
          return (
            <div className="row" key={field.key}>
              <div className="t">
                <b>{fieldLabel}</b>
              </div>
              <div className="ctl">
                <select
                  className="select"
                  value={draft.settings[field.key] ?? ''}
                  aria-label={fieldLabel}
                  onChange={(event) => onChange(field, event.target.value)}
                >
                  <option value="">{translate('set.ex.choose')}</option>
                  {field.options.map((option) => (
                    <option key={option.value} value={option.value}>
                      {optionLabelOf(field.key, option, label)}
                    </option>
                  ))}
                </select>
              </div>
            </div>
          )
        }
        if (field.kind === 'secret') {
          const saved = savedSecrets.find((secret) => secret.fieldKey === field.key)
          return (
            <div className="row" key={field.key}>
              <div className="t">
                <b>{fieldLabel}</b>
                <small>{translate('set.ex.secretHint')}</small>
              </div>
              <div className="ctl">
                <input
                  className="input ex-input"
                  type="password"
                  value={draft.secrets[field.key] ?? ''}
                  placeholder={
                    saved?.hasValue ? translate('set.ex.secretStored') : (field.placeholder ?? '')
                  }
                  autoComplete="off"
                  spellCheck={false}
                  aria-label={fieldLabel}
                  onChange={(event) => onChange(field, event.target.value)}
                />
              </div>
            </div>
          )
        }
        return (
          <div className="row" key={field.key}>
            <div className="t">
              <b>{fieldLabel}</b>
            </div>
            <div className="ctl">
              <input
                className="input ex-input"
                type="text"
                value={draft.settings[field.key] ?? ''}
                placeholder={field.placeholder ?? ''}
                autoComplete="off"
                spellCheck={false}
                aria-label={fieldLabel}
                onChange={(event) => onChange(field, event.target.value)}
              />
            </div>
          </div>
        )
      })}
    </>
  )
}

export function ConnectionsSection() {
  const { settings, update } = useSettings()
  const { reload: reloadAccounts } = useAccounts()
  const { t, locale } = useI18n()

  const [loaded, setLoaded] = useState<LoadedProviders | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [drafts, setDrafts] = useState<Record<string, ProviderDraft>>({})
  const [tests, setTests] = useState<Record<string, ProviderTestResult>>({})
  const [busy, setBusy] = useState<BusyState | null>(null)
  const [creating, setCreating] = useState<CreatingState | null>(null)

  const confirmingRef = useRef(false)
  const sectionRefs = useRef<Record<string, HTMLElement | null>>({})

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      const [providerSettings, accounts] = await Promise.all([
        fetchProviderSettings(),
        fetchProviderAccounts(),
      ])
      setLoaded({
        providers: providerSettings.providers,
        connections: providerSettings.connections,
        accounts,
      })
    } catch (error) {
      setLoaded(null)
      setLoadError(apiErrorMessage(error))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const views = useMemo<ConnectionView[]>(() => {
    if (!loaded) return []
    const specs = new Map(loaded.providers.map((spec) => [spec.code, spec]))
    return loaded.connections
      .filter((connection) => connection.owner !== null)
      .flatMap((connection) => {
        const spec = specs.get(connection.provider)
        return spec ? [{ spec, connection }] : []
      })
  }, [loaded])

  const creatable = useMemo(
    () => (loaded ? loaded.providers.filter((spec) => spec.tradingAuthSupported) : []),
    [loaded],
  )

  const label = useCallback(
    (key: string) => (isTranslationKey(key) ? t(key) : key),
    [t],
  )

  const draftOf = (connection: ProviderConnection) =>
    drafts[connection.id] ?? draftFromConnection(connection)

  const patchDraft = (
    connection: ProviderConnection,
    patch: Partial<ProviderDraft>,
  ) => {
    setDrafts((prev) => {
      const current = prev[connection.id] ?? draftFromConnection(connection)
      return { ...prev, [connection.id]: { ...current, ...patch } }
    })
  }

  const patchField = (
    connection: ProviderConnection,
    field: ProviderField,
    value: string,
  ) => {
    setDrafts((prev) => {
      const current = prev[connection.id] ?? draftFromConnection(connection)
      const next: ProviderDraft =
        field.kind === 'secret'
          ? { ...current, secrets: { ...current.secrets, [field.key]: value } }
          : { ...current, settings: { ...current.settings, [field.key]: value } }
      return { ...prev, [connection.id]: next }
    })
  }

  const rememberConnection = (saved: ProviderConnection) => {
    setLoaded((prev) =>
      prev
        ? {
            ...prev,
            connections: prev.connections.map((item) =>
              item.id === saved.id ? saved : item,
            ),
          }
        : prev,
    )
    setDrafts((prev) => {
      const next = { ...prev }
      delete next[saved.id]
      return next
    })
    setTests((prev) => {
      if (!(saved.id in prev)) return prev
      const next = { ...prev }
      delete next[saved.id]
      return next
    })
  }

  const markConn = (provider: string, ok: boolean) => {
    const exchange = exchangeIdOf(provider)
    if (!exchange) return
    update('conn', {
      ...getSettingsSnapshot().conn,
      [exchange]: { ok, at: Math.floor(Date.now() / 1000) },
    })
  }

  const reportMissing = (missing: ProviderField[]) => {
    toast({
      type: 'warn',
      title: t('set.ex.fill'),
      sub: missing.map((field) => label(field.labelKey)).join(', '),
    })
  }

  const handleTest = async (spec: ProviderSpec, connection: ProviderConnection) => {
    if (busy) return
    const draft = draftOf(connection)
    const missing = missingRequiredFields(spec, draft, connection.secrets)
    if (missing.length > 0) {
      reportMissing(missing)
      return
    }
    setBusy({ connectionId: connection.id, action: 'test' })
    try {
      const result = await testProviderConnection(
        buildTestPayload({ spec, connection, draft }),
      )
      setTests((prev) => ({ ...prev, [connection.id]: result }))
      markConn(connection.provider, result.ok)
      const latency =
        result.latencyMs === null ? '' : ` · ${t('set.ex.ms', { ms: result.latencyMs })}`
      toast({
        type: result.ok ? 'success' : 'error',
        title: result.ok ? t('set.ex.testOk') : t('set.ex.testFail'),
        sub: `${spec.name}${latency}`,
      })
    } catch (error) {
      markConn(connection.provider, false)
      toast({ type: 'error', title: t('set.ex.testFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(null)
    }
  }

  const handleSave = async (spec: ProviderSpec, connection: ProviderConnection) => {
    if (busy) return
    const draft = draftOf(connection)
    const missing = missingRequiredFields(spec, draft, connection.secrets)
    if (missing.length > 0) {
      reportMissing(missing)
      return
    }
    setBusy({ connectionId: connection.id, action: 'save' })
    try {
      const saved = await saveProviderConnection(
        buildSavePayload({ spec, connection, draft }),
      )
      rememberConnection(saved)
      toast({ type: 'success', title: t('set.ex.saved'), sub: saved.label })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.saveFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(null)
    }
  }

  const handleDeleteConnection = async (
    spec: ProviderSpec,
    connection: ProviderConnection,
  ) => {
    if (busy || confirmingRef.current) return
    confirmingRef.current = true
    setBusy({ connectionId: connection.id, action: 'delete' })
    try {
      const name = `${spec.name} · ${connection.label}`
      const confirmed = await confirmDialog({
        title: t('set.ex.delete.title'),
        message: t('set.ex.delete.msg', { name }),
        ok: t('set.ex.delete.ok'),
        cancel: t('set.ex.delete.cancel'),
        danger: true,
        icon: 'trash',
      })
      if (!confirmed) return
      await deleteProviderConnection(connection.id)
      setLoaded((prev) =>
        prev
          ? {
              ...prev,
              connections: prev.connections.filter((item) => item.id !== connection.id),
              accounts: prev.accounts.filter(
                (item) => item.connectionId !== connection.id,
              ),
            }
          : prev,
      )
      void reloadAccounts()
      toast({ type: 'success', title: t('set.ex.deleted'), sub: name })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.deleteFail'), sub: apiErrorMessage(error) })
    } finally {
      confirmingRef.current = false
      setBusy(null)
    }
  }

  const handleAddAccount = async (
    connection: ProviderConnection,
    account: DiscoveredAccount,
  ) => {
    if (busy) return
    setBusy({ connectionId: connection.id, action: 'account' })
    try {
      const created = await createProviderAccount({
        connection_id: connection.id,
        external_account_id: account.externalAccountId,
        label: account.label,
        currency: account.currency,
      })
      setLoaded((prev) =>
        prev
          ? {
              ...prev,
              accounts: prev.accounts.some((item) => item.id === created.id)
                ? prev.accounts
                : [...prev.accounts, created],
            }
          : prev,
      )
      void reloadAccounts()
      toast({
        type: 'success',
        title: t('set.ex.accounts.added'),
        sub: account.label,
      })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.writeFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(null)
    }
  }

  const handleDeleteAccount = async (
    connection: ProviderConnection,
    account: ProviderAccount,
  ) => {
    if (busy || confirmingRef.current) return
    confirmingRef.current = true
    setBusy({ connectionId: connection.id, action: 'account' })
    try {
      const confirmed = await confirmDialog({
        title: t('set.ex.accounts.delete.title'),
        message: t('set.ex.accounts.delete.msg', { name: account.label }),
        ok: t('set.ex.delete.ok'),
        cancel: t('set.ex.delete.cancel'),
        danger: true,
        icon: 'trash',
      })
      if (!confirmed) return
      await deleteProviderAccount(account.id)
      setLoaded((prev) =>
        prev
          ? { ...prev, accounts: prev.accounts.filter((item) => item.id !== account.id) }
          : prev,
      )
      void reloadAccounts()
      toast({ type: 'success', title: t('set.ex.deleted'), sub: account.label })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.writeFail'), sub: apiErrorMessage(error) })
    } finally {
      confirmingRef.current = false
      setBusy(null)
    }
  }

  const patchCreateDraft = (change: Partial<ProviderDraft>) =>
    setCreating((prev) => (prev ? { ...prev, draft: { ...prev.draft, ...change } } : prev))

  const patchCreateField = (field: ProviderField, value: string) =>
    setCreating((prev) => {
      if (!prev) return prev
      const draft: ProviderDraft =
        field.kind === 'secret'
          ? { ...prev.draft, secrets: { ...prev.draft.secrets, [field.key]: value } }
          : { ...prev.draft, settings: { ...prev.draft.settings, [field.key]: value } }
      return { ...prev, draft }
    })

  const startCreate = () => {
    const first = creatable[0]
    if (!first) return
    setCreating({ provider: first, draft: blankDraft(first) })
  }

  const changeCreateProvider = (code: string) => {
    const spec = creatable.find((item) => item.code === code)
    if (!spec) return
    setCreating({ provider: spec, draft: blankDraft(spec) })
  }

  const handleCreateTest = async () => {
    if (busy || !creating) return
    const { provider: spec, draft } = creating
    const missing = missingRequiredFields(spec, draft, [])
    if (missing.length > 0) {
      reportMissing(missing)
      return
    }
    setBusy({ connectionId: NEW_CONNECTION, action: 'test' })
    try {
      const result = await testProviderConnection(
        buildTestPayload({ spec, connection: null, draft }),
      )
      const latency =
        result.latencyMs === null ? '' : ` · ${t('set.ex.ms', { ms: result.latencyMs })}`
      toast({
        type: result.ok ? 'success' : 'error',
        title: result.ok ? t('set.ex.testOk') : t('set.ex.testFail'),
        sub: `${spec.name}${latency}`,
      })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.testFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(null)
    }
  }

  const handleCreate = async () => {
    if (busy || !creating) return
    const { provider: spec, draft } = creating
    const missing = missingRequiredFields(spec, draft, [])
    if (missing.length > 0) {
      reportMissing(missing)
      return
    }
    setBusy({ connectionId: NEW_CONNECTION, action: 'create' })
    try {
      const saved = await saveProviderConnection(
        buildSavePayload({
          spec,
          connection: null,
          draft,
        }),
      )
      setLoaded((prev) =>
        prev ? { ...prev, connections: [...prev.connections, saved] } : prev,
      )
      setCreating(null)
      toast({ type: 'success', title: t('set.ex.created'), sub: saved.label })
    } catch (error) {
      toast({ type: 'error', title: t('set.ex.createFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(null)
    }
  }

  if (loadError) {
    return (
      <div className="exchange-section">
        <p className="set-desc">{t('set.ex.desc')}</p>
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
        <p className="set-desc">{t('set.ex.desc')}</p>
        <p className="g-note" aria-live="polite">
          <span className="spinner" /> {t('set.ex.loading')}
        </p>
      </div>
    )
  }

  const createBusy = busy?.connectionId === NEW_CONNECTION ? busy.action : null

  const connectionOnline = (connection: ProviderConnection): boolean =>
    tests[connection.id]?.ok ?? connection.isActive

  return (
    <div className="exchange-section">
      <p className="set-desc">{t('set.ex.desc')}</p>

      {!creating && creatable.length > 0 ? (
        <div className="ex-actions">
          <button
            type="button"
            className="btn"
            disabled={busy !== null}
            onClick={startCreate}
          >
            {t('set.ex.new')}
          </button>
        </div>
      ) : null}

      {creating ? (
        <section className="ex-sec" id="exs_new">
          <div className="g-title ex-g-title">
            <span className="ex-title">
              <ProviderAvatar provider={creating.provider.code} ok={null} />
              {t('set.ex.new')}
            </span>
            <span className="conn-status" aria-live="polite">
              {createBusy === 'test' ? (
                <>
                  <span className="dot orange" />
                  {t('set.ex.testing')}
                </>
              ) : (
                <>
                  <span className="dot gray" />
                  {t('set.ex.off')}
                </>
              )}
            </span>
          </div>

          <div className="group">
            <div className="row">
              <div className="t">
                <b>{t('set.ex.provider')}</b>
              </div>
              <div className="ctl">
                <select
                  className="select"
                  value={creating.provider.code}
                  aria-label={t('set.ex.provider')}
                  onChange={(event) => changeCreateProvider(event.target.value)}
                >
                  {creatable.map((spec) => (
                    <option key={spec.code} value={spec.code}>
                      {spec.name}
                    </option>
                  ))}
                </select>
              </div>
            </div>
            <div className="row">
              <div className="t">
                <b>{t('set.ex.label')}</b>
              </div>
              <div className="ctl">
                <input
                  className="input ex-input"
                  type="text"
                  value={creating.draft.label}
                  spellCheck={false}
                  aria-label={t('set.ex.label')}
                  onChange={(event) => patchCreateDraft({ label: event.target.value })}
                />
              </div>
            </div>
            <FieldRows
              spec={creating.provider}
              draft={creating.draft}
              savedSecrets={[]}
              translate={t}
              label={label}
              onChange={patchCreateField}
            />
          </div>

          <div className="ex-actions">
            <button
              type="button"
              className="btn"
              disabled={busy !== null}
              aria-busy={createBusy === 'test'}
              onClick={() => void handleCreateTest()}
            >
              {createBusy === 'test' ? (
                <>
                  <span className="spinner" />
                  {t('set.ex.testing')}
                </>
              ) : (
                <>
                  <RefreshIcon size={14} />
                  {t('set.ex.test')}
                </>
              )}
            </button>
            <button
              type="button"
              className="btn primary"
              disabled={busy !== null}
              onClick={() => void handleCreate()}
            >
              {t('set.ex.create')}
            </button>
            <button
              type="button"
              className="btn plain"
              disabled={busy !== null}
              onClick={() => setCreating(null)}
            >
              {t('set.ex.cancel')}
            </button>
          </div>
        </section>
      ) : null}

      {views.length === 0 ? (
        <>
          <p className="g-note">{t('set.ex.empty')}</p>
          <div className="ex-actions">
            <button type="button" className="btn" onClick={() => void load()}>
              <RefreshIcon size={14} />
              {t('error.retry')}
            </button>
          </div>
        </>
      ) : (
        <div className="ex-cards">
          {views.map(({ spec, connection }) => {
            const connected = connectionOnline(connection)
            return (
              <button
                type="button"
                className="ex-card"
                key={connection.id}
                onClick={() =>
                  sectionRefs.current[connection.id]?.scrollIntoView({
                    behavior: settings.motion ? 'smooth' : 'auto',
                    block: 'start',
                  })
                }
              >
                <ProviderAvatar provider={connection.provider} ok={connected} />
                <span className="ex-card-txt">
                  <b>{spec.name}</b>
                  <small>{connection.label}</small>
                  <small className="ex-card-status">
                    {connected ? (
                      <span className="pos">● {t('set.ex.connected')}</span>
                    ) : (
                      <span className="faint">● {t('set.ex.off')}</span>
                    )}
                  </small>
                </span>
                <span className="ex-card-go">
                  <ChevronDownIcon size={14} strokeWidth={2.2} />
                </span>
              </button>
            )
          })}
        </div>
      )}

      {views.map(({ spec, connection }) => {
        const exchange = exchangeIdOf(connection.provider)
        const connAt = exchange ? settings.conn[exchange].at : null
        const connected = connectionOnline(connection)
        const draft = draftOf(connection)
        const busyAction =
          busy && busy.connectionId === connection.id ? busy.action : null
        const result = tests[connection.id]
        const connectionAccounts = loaded.accounts.filter(
          (account) => account.connectionId === connection.id,
        )
        const discovered = (result?.accounts ?? []).filter(
          (account) =>
            !connectionAccounts.some(
              (existing) => existing.externalAccountId === account.externalAccountId,
            ),
        )
        return (
          <section
            className="ex-sec"
            id={`exs_${connection.id}`}
            key={connection.id}
            ref={(element) => {
              sectionRefs.current[connection.id] = element
            }}
          >
            <div className="g-title ex-g-title">
              <span className="ex-title">
                <ProviderAvatar provider={connection.provider} ok={connected} />
                {spec.name} · {connection.label}
                <span className="chip xs static">
                  {connection.owner === null ? t('set.ex.service') : t('set.ex.personal')}
                </span>
              </span>
              <span className="conn-status" aria-live="polite">
                {busyAction === 'test' ? (
                  <>
                    <span className="dot orange" />
                    {t('set.ex.testing')}
                  </>
                ) : connected ? (
                  <>
                    <span className="dot pulse" />
                    {t('set.ex.connected')}
                  </>
                ) : (
                  <>
                    <span className="dot gray" />
                    {t('set.ex.off')}
                  </>
                )}
              </span>
            </div>

            <div className="group">
              <div className="row">
                <div className="t">
                  <b>{t('set.ex.label')}</b>
                  <small>{t('set.ex.checked', { ago: agoText(connAt, locale) })}</small>
                </div>
                <div className="ctl">
                  <input
                    className="input ex-input"
                    type="text"
                    value={draft.label}
                    spellCheck={false}
                    aria-label={t('set.ex.label')}
                    onChange={(event) =>
                      patchDraft(connection, { label: event.target.value })
                    }
                  />
                </div>
              </div>

              <FieldRows
                spec={spec}
                draft={draft}
                savedSecrets={connection.secrets}
                translate={t}
                label={label}
                onChange={(field, value) => patchField(connection, field, value)}
              />
            </div>

            <div className="ex-actions">
              <button
                type="button"
                className="btn"
                disabled={busy !== null}
                aria-busy={busyAction === 'test'}
                onClick={() => void handleTest(spec, connection)}
              >
                {busyAction === 'test' ? (
                  <>
                    <span className="spinner" />
                    {t('set.ex.testing')}
                  </>
                ) : (
                  <>
                    <RefreshIcon size={14} />
                    {t('set.ex.test')}
                  </>
                )}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={busy !== null}
                onClick={() => void handleSave(spec, connection)}
              >
                {t('set.ex.save')}
              </button>
              <button
                type="button"
                className="btn plain"
                disabled={busy !== null}
                onClick={() => void handleDeleteConnection(spec, connection)}
              >
                <TrashIcon size={14} />
                {t('set.ex.delete')}
              </button>
            </div>

            <>
              <>
                <div className="g-title">{t('set.ex.accounts')}</div>
                <div className="group">
                  {connectionAccounts.length === 0 && discovered.length === 0 ? (
                    <div className="row">
                      <div className="t">
                        <small>{t('set.ex.accounts.empty')}</small>
                      </div>
                    </div>
                  ) : null}
                  {connectionAccounts.map((account) => (
                    <div className="row" key={account.id}>
                      <div className="t">
                        <b>{account.label}</b>
                        <small>
                          {account.externalAccountId}
                          {account.currency ? ` · ${account.currency}` : ''}
                        </small>
                      </div>
                      <div className="ctl">
                        <button
                          type="button"
                          className="btn plain sm icon"
                          aria-label={t('set.ex.accounts.delete')}
                          title={t('set.ex.accounts.delete')}
                          disabled={busy !== null}
                          onClick={() => void handleDeleteAccount(connection, account)}
                        >
                          <TrashIcon size={13} />
                        </button>
                      </div>
                    </div>
                  ))}
                  {discovered.map((account) => (
                    <div className="row" key={`found_${account.externalAccountId}`}>
                      <div className="t">
                        <b>{account.label}</b>
                        <small>
                          {t('set.ex.accounts.found')}
                          {account.currency ? ` · ${account.currency}` : ''}
                        </small>
                      </div>
                      <div className="ctl">
                        <button
                          type="button"
                          className="btn plain sm"
                          disabled={busy !== null}
                          onClick={() => void handleAddAccount(connection, account)}
                        >
                          {t('set.ex.accounts.add')}
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              </>
            </>
          </section>
        )
      })}

    </div>
  )
}
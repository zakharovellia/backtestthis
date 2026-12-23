import { useEffect, useMemo, useRef, useState } from 'react'
import type { Strategy, StrategyIndicator, StrategyVersionSummary } from '@/api/strategies'
import type { SymbolInfo } from '@/api/symbolCatalog'
import { ChevronDownIcon, FlaskIcon, SearchIcon, SidebarIcon } from '@/components/Icons'
import { SymbolPicker } from '@/components/SymbolPicker'
import type { InstrumentMode, InstrumentTemplate } from '@/components/templates/templateModel'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatPercent, formatVersionHash, humanizeParamName } from './backtestFormat'
import {
  PERIOD_PRESETS,
  periodRange,
  runInProgress,
  type BacktestRunSummary,
  type PeriodPreset,
} from './backtestResult'

export const BACKTEST_TIMEFRAMES = [
  '',
  '1min',
  '5min',
  '15min',
  '30min',
  '1h',
  '4h',
  '1D',
] as const

export interface LaunchForm {
  strategyId: string
  versionHash: string
  instrumentMode: InstrumentMode
  templateId: string
  symbol: string
  exchange: string
  timeframe: string
  dateFrom: string
  dateTo: string
  capital: string
  positionSize: string
  riskPct: string
  commission: string
  slippage: string
}

export type ParamValues = Record<string, string>
export type IndicatorParamValues = Record<string, ParamValues>

interface LaunchPanelProps {
  strategies: Strategy[]
  onSelectStrategy: (id: string) => void
  versions: StrategyVersionSummary[]
  versionLoading: boolean
  onSelectVersion: (hash: string) => void
  symbols: SymbolInfo[]
  templates: InstrumentTemplate[]
  onOpenTemplates?: () => void
  showInactive: boolean
  onToggleInactive: () => void
  form: LaunchForm
  onFormChange: (patch: Partial<LaunchForm>) => void
  onPreset: (preset: PeriodPreset) => void
  strategySchema: StrategyParamSchemaView[]
  strategyParams: ParamValues
  strategyDefaults: ParamValues
  onStrategyParam: (name: string, value: string) => void
  onResetStrategy: () => void
  indicators: StrategyIndicator[]
  indicatorParams: IndicatorParamValues
  indicatorDefaults: IndicatorParamValues
  onIndicatorParam: (alias: string, name: string, value: string) => void
  onResetIndicators: () => void
  runs: BacktestRunSummary[]
  activeRunId: string | null
  onOpenRun: (run: BacktestRunSummary) => void
  onCancelRun: (run: BacktestRunSummary) => void
  onDeleteRun: (runId: string) => void
  cancellingRunIds?: ReadonlySet<string>
  deletingRunIds?: ReadonlySet<string>
  running: boolean
  launchError: string | null
  onRun: () => void
  today: string
  canRun: boolean
  runBlockReason: string | null
  onHideRail?: () => void
}

export interface StrategyParamSchemaView {
  name: string
  label: string | null
  kind: string
  options: Array<{ value: string; label: string }>
}

function fieldLabel(name: string): string {
  return humanizeParamName(name)
}

function NumberField({
  label,
  value,
  suffix,
  min,
  step,
  disabled,
  onChange,
}: {
  label: string
  value: string
  suffix: string
  min?: string
  step?: string
  disabled?: boolean
  onChange: (value: string) => void
}) {
  return (
    <label className="bt-field">
      <span className="bt-field-label">{label}</span>
      <span className="bt-input-wrap">
        <input
          type="number"
          className="input"
          value={value}
          min={min}
          step={step ?? 'any'}
          disabled={disabled}
          onChange={(event) => onChange(event.target.value)}
        />
        <span className="bt-suffix">{suffix}</span>
      </span>
    </label>
  )
}

function ParamEditor({
  name,
  label,
  options,
  value,
  base,
  disabled,
  onChange,
}: {
  name: string
  label: string
  options: Array<{ value: string; label: string }>
  value: string
  base: string | undefined
  disabled?: boolean
  onChange: (value: string) => void
}) {
  const changed = base !== undefined && value !== base
  return (
    <label className={`bt-param${changed ? ' is-changed' : ''}`} title={name}>
      <span className="bt-param-label">
        {label}
        {changed ? <span className="bt-was">← {base}</span> : null}
      </span>
      {options.length ? (
        <select className="select" value={value} disabled={disabled} onChange={(event) => onChange(event.target.value)}>
          <option value="">—</option>
          {options.map((option) => (
            <option key={option.value} value={option.value}>
              {option.label}
            </option>
          ))}
        </select>
      ) : (
        <input
          className="input"
          value={value}
          spellCheck={false}
          disabled={disabled}
          onChange={(event) => onChange(event.target.value)}
        />
      )}
    </label>
  )
}

export function LaunchPanel({
  strategies,
  onSelectStrategy,
  versions,
  versionLoading,
  onSelectVersion,
  symbols,
  templates,
  onOpenTemplates,
  showInactive,
  onToggleInactive,
  form,
  onFormChange,
  onPreset,
  strategySchema,
  strategyParams,
  strategyDefaults,
  onStrategyParam,
  onResetStrategy,
  indicators,
  indicatorParams,
  indicatorDefaults,
  onIndicatorParam,
  onResetIndicators,
  runs,
  activeRunId,
  onOpenRun,
  onCancelRun,
  onDeleteRun,
  cancellingRunIds,
  deletingRunIds,
  running,
  launchError,
  onRun,
  today,
  canRun,
  runBlockReason,
  onHideRail,
}: LaunchPanelProps) {
  const { t, locale } = useI18n()
  const [pickerOpen, setPickerOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [instrOpen, setInstrOpen] = useState(false)
  const strategyPickerRef = useRef<HTMLDivElement | null>(null)
  const symbolPickerRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (running) {
      setPickerOpen(false)
      setInstrOpen(false)
    }
  }, [running])

  useEffect(() => {
    setPickerOpen(false)
    setInstrOpen(false)
  }, [form.instrumentMode])

  useEffect(() => {
    if (!pickerOpen && !instrOpen) return
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target) return
      if (pickerOpen && strategyPickerRef.current && !strategyPickerRef.current.contains(target)) {
        setPickerOpen(false)
      }
      if (instrOpen && symbolPickerRef.current && !symbolPickerRef.current.contains(target)) {
        setInstrOpen(false)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setPickerOpen(false)
        setInstrOpen(false)
      }
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [pickerOpen, instrOpen])

  const options = useMemo(() => {
    const needle = query.trim().toLowerCase()
    if (!needle) return strategies
    return strategies.filter(
      (item) =>
        item.name.toLowerCase().includes(needle) ||
        item.description.toLowerCase().includes(needle),
    )
  }, [query, strategies])

  const selectedStrategy = strategies.find((item) => item.id === form.strategyId) ?? null
  const selectedTemplate = templates.find((item) => item.id === form.templateId) ?? null
  const templateMode = form.instrumentMode === 'template'
  const strategyPlaceholder = strategies.length
    ? t('bt.launch.strategyPick')
    : t('bt.launch.strategyEmpty')

  const changedStrategy = strategySchema.filter(
    (item) => (strategyParams[item.name] ?? '') !== (strategyDefaults[item.name] ?? ''),
  ).length

  const changedIndicators = indicators.reduce((total, indicator) => {
    const values = indicatorParams[indicator.alias] ?? {}
    const base = indicatorDefaults[indicator.alias] ?? {}
    return (
      total +
      Object.keys(values).filter((name) => (values[name] ?? '') !== (base[name] ?? '')).length
    )
  }, 0)

  return (
    <aside className="bt-rail glass">
      <div className="bt-rail-head">
        <span className="bt-rail-ico" aria-hidden="true">
          <FlaskIcon size={17} />
        </span>
        <div className="bt-rail-titles">
          <span className="bt-rail-title">{t('bt.launch.title')}</span>
          <span className="bt-rail-sub">{t('bt.launch.subtitle' as TranslationKey)}</span>
        </div>
        {runs.length ? <span className="bt-rail-count">{runs.length}</span> : null}
        {onHideRail ? (
          <button
            type="button"
            className="bt-rail-hide"
            aria-label={t('bt.rail.hide' as TranslationKey)}
            title={t('bt.rail.hide' as TranslationKey)}
            onClick={onHideRail}
          >
            <SidebarIcon size={15} />
          </button>
        ) : null}
      </div>

      <div className="bt-rail-scroll">
        <section className="bt-rail-block">
        <div className="bt-field">
          <span className="bt-field-label">{t('bt.launch.strategy')}</span>
          <div className="bt-pick-wrap" ref={strategyPickerRef}>
            <button
              type="button"
              className="bt-pick"
              aria-expanded={pickerOpen}
              disabled={running}
              onClick={() => {
                setInstrOpen(false)
                setPickerOpen((open) => !open)
              }}
            >
              <span className="bt-pick-ava" aria-hidden="true">
                {selectedStrategy ? selectedStrategy.name.trim().slice(0, 1).toUpperCase() : '—'}
              </span>
              <span className="bt-pick-text">
                <b>{selectedStrategy ? selectedStrategy.name : strategyPlaceholder}</b>
                <small>
                  {selectedStrategy
                    ? selectedStrategy.owner
                      ? `@${selectedStrategy.owner}`
                      : t('bt.launch.system')
                    : '—'}
                </small>
              </span>
              <ChevronDownIcon size={14} />
            </button>
            {pickerOpen ? (
              <div className="bt-picker">
                <div className="bt-picker-search">
                  <input
                    className="input"
                    autoFocus
                    value={query}
                    placeholder={t('bt.bank.search')}
                    aria-label={t('bt.bank.search')}
                    onChange={(event) => setQuery(event.target.value)}
                  />
                  <SearchIcon size={13} />
                </div>
                <div className="bt-picker-list">
                  {options.length ? (
                    options.map((option) => (
                      <button
                        key={option.id}
                        type="button"
                        className={`bt-picker-row${option.id === form.strategyId ? ' is-cur' : ''}`}
                        onClick={() => {
                          onSelectStrategy(option.id)
                          setPickerOpen(false)
                          setQuery('')
                        }}
                      >
                        <span className="bt-pick-ava sm" aria-hidden="true">
                          {option.name.trim().slice(0, 1).toUpperCase()}
                        </span>
                        <span className="bt-picker-t">
                          <b>{option.name}</b>
                          <small>{option.owner ? `@${option.owner}` : t('bt.launch.system')}</small>
                        </span>
                      </button>
                    ))
                  ) : (
                    <p className="bt-note">{t('bt.launch.strategyEmpty')}</p>
                  )}
                </div>
              </div>
            ) : null}
          </div>
        </div>

        <label className="bt-field">
          <span className="bt-field-label">{t('bt.launch.version')}</span>
          {versions.length ? (
            <select
              className="select"
              value={form.versionHash}
              disabled={running}
              onChange={(event) => onSelectVersion(event.target.value)}
            >
              {versions.map((version) => (
                <option key={version.versionHash} value={version.versionHash}>
                  {formatVersionHash(version.versionHash)}
                  {version.isActive ? ` · ${t('bt.launch.versionActive')}` : ''}
                </option>
              ))}
            </select>
          ) : (
            <span className="bt-empty-control">
              {versionLoading ? t('bt.launch.versionsLoading') : t('bt.launch.versionsEmpty')}
            </span>
          )}
        </label>
        </section>

        <section className="bt-rail-block">
        <div className="bt-field">
          <div className="bt-rail-label">
            <span className="bt-field-label">{t('bt.launch.instrument')}</span>
            <label className="bt-inactive-toggle">
              <input
                type="checkbox"
                checked={showInactive}
                disabled={running}
                onChange={onToggleInactive}
              />
              <span>{t('bt.launch.showInactive')}</span>
            </label>
          </div>
          <div className="segmented bt-inst-mode" role="group" aria-label={t('bt.launch.instrument')}>
            <button
              type="button"
              className={templateMode ? undefined : 'is-active'}
              aria-pressed={!templateMode}
              disabled={running}
              onClick={() => onFormChange({ instrumentMode: 'single' })}
            >
              {t('bt.launch.modeSingle')}
            </button>
            <button
              type="button"
              className={templateMode ? 'is-active' : undefined}
              aria-pressed={templateMode}
              disabled={running}
              onClick={() => onFormChange({ instrumentMode: 'template' })}
            >
              {t('bt.launch.modeTemplate')}
            </button>
          </div>

          {templateMode ? (
            <div className="bt-template">
              <select
                className="select"
                value={form.templateId}
                disabled={running || !templates.length}
                aria-label={t('bt.launch.template')}
                onChange={(event) => onFormChange({ templateId: event.target.value })}
              >
                <option value="">{t('bt.launch.templatePick')}</option>
                {templates.map((template) => (
                  <option key={template.id} value={template.id}>
                    {template.name} · {t('tpl.count', { count: template.instruments.length })}
                  </option>
                ))}
              </select>
              {selectedTemplate ? (
                selectedTemplate.instruments.length ? (
                  <div className="bt-template-chips">
                    {selectedTemplate.instruments.map((instrument) => (
                      <span
                        className="bt-chip"
                        key={`${instrument.exchange}:${instrument.symbol}`}
                        title={instrument.exchange}
                      >
                        {instrument.symbol}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="bt-note">{t('bt.launch.templateEmpty')}</p>
                )
              ) : (
                <p className="bt-note">{t('bt.launch.templateHint')}</p>
              )}
              {onOpenTemplates ? (
                <button type="button" className="bt-link" disabled={running} onClick={onOpenTemplates}>
                  {t('bt.launch.templatesManage')}
                </button>
              ) : null}
            </div>
          ) : (
            <div className="bt-pick-wrap" ref={symbolPickerRef}>
              <button
                type="button"
                className="bt-pick"
                aria-expanded={instrOpen}
                disabled={running}
                onClick={() => {
                  setPickerOpen(false)
                  setInstrOpen((open) => !open)
                }}
              >
                <span className="bt-pick-ava is-symbol" aria-hidden="true">
                  {form.symbol ? form.symbol.slice(0, 2).toUpperCase() : '·'}
                </span>
                <span className="bt-pick-text">
                  <b>{form.symbol || t('bt.launch.blockNoSymbol')}</b>
                  <small>{form.exchange || '—'}</small>
                </span>
                <ChevronDownIcon size={14} />
              </button>
              {instrOpen ? (
                <SymbolPicker
                  className="bt-picker"
                  items={symbols}
                  current={form.symbol}
                  onPick={(info) => {
                    onFormChange({ exchange: info.exchange, symbol: info.symbol })
                    setInstrOpen(false)
                  }}
                />
              ) : null}
            </div>
          )}
        </div>
        </section>

        <section className="bt-rail-block">
        <label className="bt-field">
          <span className="bt-field-label">{t('bt.launch.timeframe' as TranslationKey)}</span>
          <select
            className="select"
            value={form.timeframe}
            disabled={running}
            onChange={(event) => onFormChange({ timeframe: event.target.value })}
          >
            {BACKTEST_TIMEFRAMES.map((tf) => (
              <option key={tf || 'auto'} value={tf}>
                {tf || t('bt.launch.timeframeAuto' as TranslationKey)}
              </option>
            ))}
          </select>
        </label>
        <div className="bt-field">
          <span className="bt-field-label">{t('bt.period')}</span>
          <div className="segmented" role="group" aria-label={t('bt.period')}>
            {PERIOD_PRESETS.map((preset) => {
              const range = periodRange(preset, today)
              const active = form.dateFrom === range.from && form.dateTo === range.to
              return (
                <button
                  key={preset}
                  type="button"
                  className={active ? 'is-active' : undefined}
                  aria-pressed={active}
                  disabled={running}
                  onClick={() => onPreset(preset)}
                >
                  {t(`bt.bank.period.${preset}` as TranslationKey)}
                </button>
              )
            })}
          </div>
          <div className="bt-dates">
            <input
              type="date"
              className="input"
              value={form.dateFrom}
              max={form.dateTo}
              aria-label={t('bt.dateFrom')}
              disabled={running}
              onChange={(event) => onFormChange({ dateFrom: event.target.value })}
            />
            <input
              type="date"
              className="input"
              value={form.dateTo}
              max={today}
              aria-label={t('bt.dateTo')}
              disabled={running}
              onChange={(event) => onFormChange({ dateTo: event.target.value })}
            />
          </div>
        </div>
        </section>

        <div className="bt-account">
          <div className="bt-acc-head">
            <span className="bt-acc-ico" aria-hidden="true">
              ₽
            </span>
            <div>
              <b>{t('bt.section.capital')}</b>
              <small>{t('bt.section.capitalSub')}</small>
            </div>
          </div>
          <div className="bt-fields2">
            <NumberField
              label={t('bt.capital')}
              value={form.capital}
              suffix="₽"
              min="1"
              step="100"
              disabled={running}
              onChange={(capital) => onFormChange({ capital })}
            />
            <NumberField
              label={t('bt.positionSize')}
              value={form.positionSize}
              suffix="%"
              min="0.1"
              step="0.1"
              disabled={running}
              onChange={(positionSize) => onFormChange({ positionSize })}
            />
            <NumberField
              label={t('bt.riskPct' as TranslationKey)}
              value={form.riskPct}
              suffix="%"
              min="0"
              step="0.1"
              disabled={running}
              onChange={(riskPct) => onFormChange({ riskPct })}
            />
            <NumberField
              label={t('bt.commission')}
              value={form.commission}
              suffix="%"
              min="0"
              step="0.005"
              disabled={running}
              onChange={(commission) => onFormChange({ commission })}
            />
            <NumberField
              label={t('bt.slippage')}
              value={form.slippage}
              suffix="%"
              min="0"
              step="0.005"
              disabled={running}
              onChange={(slippage) => onFormChange({ slippage })}
            />
          </div>
        </div>

        <section className="bt-rail-block">
        <div className="bt-field">
          <div className="bt-rail-label">
            <span className="bt-field-label">
              {t('bt.launch.strategyParams')}
              <span className="bt-faint">
                {changedStrategy
                  ? ` · ${t('bt.launch.paramsChanged', { count: changedStrategy })}`
                  : ''}
              </span>
            </span>
            <button
              type="button"
              className="bt-link"
              disabled={!changedStrategy || running}
              onClick={onResetStrategy}
            >
              {t('bt.launch.paramsReset')}
            </button>
          </div>
          {strategySchema.length ? (
            <div className="bt-params">
              {strategySchema.map((item) => (
                <ParamEditor
                  key={item.name}
                  name={item.name}
                  label={item.label ?? fieldLabel(item.name)}
                  options={item.options}
                  value={strategyParams[item.name] ?? ''}
                  base={strategyDefaults[item.name]}
                  disabled={running}
                  onChange={(value) => onStrategyParam(item.name, value)}
                />
              ))}
            </div>
          ) : (
            <p className="bt-note">{t('bt.noParams')}</p>
          )}
        </div>
        </section>

        <section className="bt-rail-block">
        <div className="bt-field">
          <div className="bt-rail-label">
            <span className="bt-field-label">
              {t('bt.launch.indicatorParams')}
              <span className="bt-faint">
                {changedIndicators
                  ? ` · ${t('bt.launch.paramsChanged', { count: changedIndicators })}`
                  : ''}
              </span>
            </span>
            <button
              type="button"
              className="bt-link"
              disabled={!changedIndicators || running}
              onClick={onResetIndicators}
            >
              {t('bt.launch.paramsReset')}
            </button>
          </div>
          {indicators.length ? (
            <div className="bt-indicators">
              {indicators
                .slice()
                .sort((a, b) => a.ordinal - b.ordinal)
                .map((indicator) => {
                  const values = indicatorParams[indicator.alias] ?? {}
                  const base = indicatorDefaults[indicator.alias] ?? {}
                  const schema = indicator.paramsSchema.length
                    ? indicator.paramsSchema
                    : Object.keys(values).map((name) => ({
                        name,
                        label: null,
                        kind: 'number',
                        options: [] as Array<{ value: string; label: string }>,
                      }))
                  return (
                    <div key={indicator.alias} className="bt-indicator">
                      <div className="bt-indicator-head">
                        <b>{indicator.name || indicator.alias}</b>
                        <small>{indicator.indicator || indicator.alias}</small>
                      </div>
                      <div className="bt-params">
                        {schema.map((item) => {
                          const options = item.options.length
                            ? item.options.map((option) =>
                                typeof option === 'object' && option !== null
                                  ? {
                                      value: String((option as { value?: unknown }).value ?? ''),
                                      label: String(
                                        (option as { label?: unknown }).label ??
                                          (option as { value?: unknown }).value ??
                                          '',
                                      ),
                                    }
                                  : { value: String(option), label: String(option) },
                              )
                            : []
                          return (
                            <ParamEditor
                              key={item.name}
                              name={item.name}
                              label={item.label ?? fieldLabel(item.name)}
                              options={options}
                              value={values[item.name] ?? ''}
                              base={base[item.name]}
                              disabled={running}
                              onChange={(value) => onIndicatorParam(indicator.alias, item.name, value)}
                            />
                          )
                        })}
                      </div>
                    </div>
                  )
                })}
            </div>
          ) : (
            <p className="bt-note">{t('bt.launch.indicatorsEmpty')}</p>
          )}
        </div>
        </section>

        <section className="bt-rail-block">
        <div className="bt-history">
          <div className="bt-sec-title">
            {t('bt.history')}
            <span className="bt-faint">{runs.length ? runs.length : ''}</span>
          </div>
          {runs.length ? (
            <div className="bt-history-list">
              {runs.map((run) => {
                const terminal = !runInProgress(run.status)
                return (
                  <div
                    key={run.runId}
                    className={`bt-run-item${run.runId === activeRunId ? ' is-cur' : ''}`}
                  >
                    <button
                      type="button"
                      className="bt-run-open"
                      title={t('bt.loadRun')}
                      onClick={() => onOpenRun(run)}
                    >
                      <span className="bt-run-t">
                        <b>
                          {run.strategyName || formatVersionHash(run.versionHash)} · {run.symbol}
                        </b>
                        <small>
                          {run.dateFrom} — {run.dateTo} ·{' '}
                          {t(`bt.status.${run.status}` as TranslationKey)}
                        </small>
                      </span>
                      <span className="bt-run-r">
                        {run.netProfitPct !== null ? (
                          <span className={run.netProfitPct >= 0 ? 'pos' : 'neg'}>
                            {formatPercent(run.netProfitPct, locale, 1)}
                          </span>
                        ) : (
                          <span className="bt-faint">—</span>
                        )}
                        <small>{run.tradeCount ?? 0}</small>
                      </span>
                    </button>
                    {runInProgress(run.status) ? (
                      <button
                        type="button"
                        className="bt-run-del"
                        aria-label={t('bt.launch.cancel')}
                        title={t('bt.launch.cancel')}
                        disabled={Boolean(cancellingRunIds?.has(run.runId))}
                        onClick={() => onCancelRun(run)}
                      >
                        ■
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="bt-run-del"
                        aria-label={t('bt.deleteRun')}
                        title={t('bt.deleteRun')}
                        disabled={!terminal || Boolean(deletingRunIds?.has(run.runId))}
                        onClick={() => onDeleteRun(run.runId)}
                      >
                        ×
                      </button>
                    )}
                  </div>
                )
              })}
            </div>
          ) : (
            <p className="bt-note">{t('bt.historyEmpty')}</p>
          )}
        </div>
        </section>
      </div>

      <div className="bt-rail-foot">
        <button
          type="button"
          className="btn primary lg block bt-run"
          disabled={running || !canRun}
          onClick={onRun}
        >
          <span className="bt-play" aria-hidden="true">
            ▶
          </span>
          {running ? t('bt.launch.running') : t('bt.run')}
        </button>
        {!canRun && runBlockReason && !running ? (
          <p className="bt-api-note">{runBlockReason}</p>
        ) : null}
        {launchError ? (
          <p className="bt-launch-error" role="alert">
            {launchError}
          </p>
        ) : null}
      </div>
    </aside>
  )
}

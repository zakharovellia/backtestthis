import { useMemo, useState } from 'react'
import type { JSX } from 'react'
import type { IndicatorDefinition, IndicatorParameter } from '@/api/indicators'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import type { GraphIndicatorSetting, IndicatorTimeframe } from '@/settings/settings'
import { CHART_COLORS, minuteLabel } from './dayData'
import type { MinuteInterval } from './dayData'
import {
  CHART_INTERVAL_SECONDS,
  GRAPH_PALETTE,
  TIMEFRAME_SLOTS,
  type ChartInterval,
  type IndicatorStatus,
  filterDefinitions,
  groupDefinitions,
  indicatorTimeframe,
  isIntradayOnly,
  timeframeSlotLabel,
  timeframeOptions,
  warmupBars,
} from './graphIndicators'

export type DefinitionsState = 'loading' | 'ready' | 'error'

interface IndicatorsPopoverProps {
  definitions: IndicatorDefinition[]
  state: DefinitionsState
  error: string
  selections: GraphIndicatorSetting[]
  onAdd: (definition: IndicatorDefinition) => void
  onRemove: (instanceId: string) => void
  onParam: (
    definition: IndicatorDefinition,
    instanceId: string,
    name: string,
    value: unknown,
  ) => void
  onVisible: (instanceId: string, visible: boolean) => void
  levels: boolean
  onLevelsToggle: () => void
  volume: boolean
  onVolumeToggle: () => void
  minuteInterval: MinuteInterval
  statuses: Map<string, IndicatorStatus>
  seriesLoading: boolean
  onTimeframe: (instanceId: string, timeframe: IndicatorTimeframe) => void
}

function slotSeconds(slot: IndicatorTimeframe, minuteInterval: MinuteInterval): number | null {
  if (slot === '1D') return CHART_INTERVAL_SECONDS['1D']
  if (slot === '1h') return CHART_INTERVAL_SECONDS['1h']
  if (slot === 'third') return CHART_INTERVAL_SECONDS[minuteInterval]
  return null
}

function chartIntervalLabel(interval: ChartInterval): string {
  if (interval === '1D') return '1D'
  if (interval === '1h') return '1H'
  return minuteLabel(interval)
}

function ParameterInput({
  parameter,
  value,
  onChange,
}: {
  parameter: IndicatorParameter
  value: unknown
  onChange: (next: unknown) => void
}) {
  const [text, setText] = useState<string | null>(null)
  if (parameter.type === 'enum' || parameter.type === 'source') {
    const options = parameter.enum ?? []
    return (
      <select
        className="ind-param-input"
        value={String(value ?? '')}
        onChange={(event) => onChange(event.target.value)}
      >
        {options.map((option) => (
          <option key={option} value={option}>
            {option}
          </option>
        ))}
      </select>
    )
  }
  const shown = text ?? String(value ?? parameter.default ?? '')
  return (
    <input
      className="ind-param-input"
      type="number"
      min={parameter.min}
      max={parameter.max}
      step={parameter.type === 'int' ? 1 : 'any'}
      value={shown}
      onChange={(event) => {
        const next = event.target.value
        setText(next)
        if (next.trim() !== '') onChange(next)
      }}
      onBlur={() => {
        if (text !== null && text.trim() === '') onChange('')
        setText(null)
      }}
    />
  )
}

export interface IndicatorTfMenuProps {
  label: string
  timeframe: IndicatorTimeframe
  minuteInterval: MinuteInterval
  status: IndicatorStatus | undefined
  intradayOnly?: boolean
  visible: boolean
  chartInterval: ChartInterval
  onTimeframe: (timeframe: IndicatorTimeframe) => void
  onVisible: (visible: boolean) => void
  onRemove: () => void
}

export function IndicatorTfMenu({
  label,
  timeframe,
  minuteInterval,
  status,
  intradayOnly = false,
  visible,
  chartInterval,
  onTimeframe,
  onVisible,
  onRemove,
}: IndicatorTfMenuProps): JSX.Element {
  const { t } = useI18n()
  const chartSeconds = CHART_INTERVAL_SECONDS[chartInterval]
  const chartTfLabel = chartIntervalLabel(chartInterval)
  const slotHint = (slot: IndicatorTimeframe): string => {
    if (slot === 'auto') return t('day.ind.tf.auto.hint' as TranslationKey)
    if (slot === '1D' && (intradayOnly || status?.reason === 'intraday'))
      return t('day.ind.tf.intraday' as TranslationKey)
    const seconds = slotSeconds(slot, minuteInterval)
    if (seconds === chartSeconds) return t('day.ind.tf.this' as TranslationKey)
    if (seconds !== null && seconds < chartSeconds)
      return t('day.ind.tf.hiddenOn' as TranslationKey, { chart: chartTfLabel })
    return t('day.ind.tf.step' as TranslationKey)
  }
  return (
    <div className="day-popover tf-quick-pop" role="dialog" aria-label={label}>
      <div className="menu-label">{t('day.ind.tf.label' as TranslationKey)}</div>
      {timeframeOptions(minuteInterval).map((option) => {
        const on = option.slot === timeframe
        return (
          <button
            key={option.slot}
            type="button"
            className="menu-item"
            onClick={() => onTimeframe(option.slot)}
          >
            <span>
              {option.slot === 'auto'
                ? t('day.ind.tf.auto' as TranslationKey)
                : option.label}
            </span>
            <span className="r">{slotHint(option.slot)}</span>
            {on ? <span className="pos">✓</span> : null}
          </button>
        )
      })}
      <div className="menu-sep" />
      <button
        type="button"
        className="menu-item"
        onClick={() => onVisible(!visible)}
      >
        {visible
          ? t('day.ind.hide' as TranslationKey)
          : t('day.ind.show' as TranslationKey)}
      </button>
      <button type="button" className="menu-item danger" onClick={onRemove}>
        {t('day.ind.removeInstance' as TranslationKey)}
      </button>
    </div>
  )
}

export function IndicatorsPopover({
  definitions,
  state,
  error,
  selections,
  onAdd,
  onRemove,
  onParam,
  onVisible,
  levels,
  onLevelsToggle,
  volume,
  onVolumeToggle,
  minuteInterval,
  statuses,
  seriesLoading,
  onTimeframe,
}: IndicatorsPopoverProps) {
  const { t } = useI18n()
  const [query, setQuery] = useState('')
  const filtered = useMemo(() => filterDefinitions(definitions, query), [definitions, query])
  const groups = useMemo(() => groupDefinitions(filtered), [filtered])
  const orphaned = useMemo(() => {
    const known = new Set(definitions.map((definition) => definition.code))
    return selections.filter((entry) => !known.has(entry.code))
  }, [definitions, selections])

  const renderRow = (definition: IndicatorDefinition) => {
    const instances = selections.filter((entry) => entry.code === definition.code)
    const thirdLabel = timeframeSlotLabel('third', minuteInterval)
    const slotChipLabel = (slot: IndicatorTimeframe): string =>
      slot === 'auto'
        ? t('day.ind.tf.auto' as TranslationKey)
        : timeframeSlotLabel(slot, minuteInterval)
    return (
      <div className="ind-block" key={definition.code}>
        <div className="ind-row is-head">
          <span className="sw" style={{ background: instances.length ? CHART_COLORS.teal : 'rgba(120,120,128,0.5)' }} />
          <span className="t">
            {definition.name}
            <small>
              {definition.code}
              {definition.kind === 'user'
                ? ` · ${t(definition.is_published ? 'day.indicators.published' : 'day.indicators.private')}`
                : ''}
            </small>
          </span>
          <button
            type="button"
            className="btn plain sm icon ind-add"
            title={t('day.indicators.add')}
            aria-label={t('day.indicators.add')}
            onClick={() => onAdd(definition)}
          >
            +
          </button>
        </div>
        {instances.map((instance, index) => {
          const status = statuses.get(instance.instanceId)
          const slot = indicatorTimeframe(instance)
          const statusChip = seriesLoading ? (
            <span className="ind-st loading">
              <span className="spin-xs" />
              {t('day.ind.st.loading' as TranslationKey)}
            </span>
          ) : status?.state === 'empty' ? (
            <span className="ind-st warn">
              {t('day.ind.st.empty' as TranslationKey)}
            </span>
          ) : definition.scale === 'separate' ? (
            <span className="ind-st faint-st">
              {t('day.ind.st.panel' as TranslationKey)}
            </span>
          ) : null
          let note: JSX.Element | null = null
          if (status?.state === 'empty') {
            const reasonText =
              status.reason === 'intraday'
                ? t('day.ind.reason.intraday' as TranslationKey, { third: thirdLabel })
                : status.reason === 'warmup'
                  ? t('day.ind.reason.warmup' as TranslationKey, {
                      period: status.period ?? warmupBars(instance, definition),
                    })
                  : t('day.ind.reason.nodata' as TranslationKey, { tf: slotChipLabel(slot) })
            note = (
              <div className="ind-tf-note warn">
                {reasonText}
                {slot !== 'auto' ? (
                  <button
                    type="button"
                    className="ind-note-act"
                    onClick={() => onTimeframe(instance.instanceId, 'auto')}
                  >
                    {t('day.ind.tf.reset' as TranslationKey)}
                  </button>
                ) : null}
              </div>
            )
          } else if (slot === '1D') {
            note = (
              <div className="ind-tf-note">
                {t('day.ind.tf.note.pinned1d' as TranslationKey, { third: thirdLabel })}
              </div>
            )
          } else if (slot === '1h') {
            note = (
              <div className="ind-tf-note">
                {t('day.ind.tf.note.pinned1h' as TranslationKey, { third: thirdLabel })}
              </div>
            )
          } else if (slot === 'third') {
            note = (
              <div className="ind-tf-note">
                {t('day.ind.tf.note.pinned3' as TranslationKey, { third: thirdLabel })}
              </div>
            )
          } else if (isIntradayOnly(instance.code, instance.params)) {
            note = (
              <div className="ind-tf-note">
                {t('day.ind.tf.note.autoIntraday' as TranslationKey, { third: thirdLabel })}
              </div>
            )
          } else if (definition.scale === 'separate') {
            note = (
              <div className="ind-tf-note">
                {t('day.ind.tf.note.separate' as TranslationKey)}
              </div>
            )
          }
          return (
            <div className="ind-params" key={instance.instanceId}>
              <div className="ind-param-head">
                <span>
                  <i style={{ background: GRAPH_PALETTE[index % GRAPH_PALETTE.length] }} />
                  {instances.length > 1 ? `${definition.name} #${index + 1}` : definition.name}
                  {statusChip}
                </span>
                <span className="ind-actions">
                  <label className="ind-eye" title={t('day.indicators.visible')}>
                    <input
                      type="checkbox"
                      checked={instance.visible}
                      onChange={(event) => onVisible(instance.instanceId, event.target.checked)}
                    />
                  </label>
                  <button
                    type="button"
                    className="btn plain sm icon ind-remove"
                    title={t('day.indicators.remove')}
                    aria-label={t('day.indicators.remove')}
                    onClick={() => onRemove(instance.instanceId)}
                  >
                    ×
                  </button>
                </span>
              </div>
              <div className="ind-tf-strip">
                {TIMEFRAME_SLOTS.map((option) => {
                  const on = option === slot
                  const classes = ['ind-tf-chip']
                  if (on) classes.push('on')
                  if (on && option !== 'auto') classes.push('is-pinned')
                  if (on && status?.state === 'empty') classes.push('is-empty')
                  return (
                    <button
                      key={option}
                      type="button"
                      className={classes.join(' ')}
                      title={
                        option === 'auto'
                          ? t('day.ind.tf.auto.hint' as TranslationKey)
                          : timeframeSlotLabel(option, minuteInterval)
                      }
                      onClick={() => onTimeframe(instance.instanceId, option)}
                    >
                      {slotChipLabel(option)}
                    </button>
                  )
                })}
              </div>
              {note}
              {definition.parameters.map((parameter) => (
                <label className="ind-param" key={parameter.name}>
                  <span>{parameter.name}</span>
                  <ParameterInput
                    parameter={parameter}
                    value={instance.params[parameter.name]}
                    onChange={(next) =>
                      onParam(definition, instance.instanceId, parameter.name, next)
                    }
                  />
                </label>
              ))}
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <div className="day-popover ind-list" role="dialog" aria-label={t('day.indicators')}>
      <div className="ind-head-bar">
        <b>{t('day.indicators')}</b>
        <span className="ind-count">{selections.filter((entry) => entry.visible).length}</span>
      </div>
      <input
        className="ind-search"
        type="search"
        value={query}
        placeholder={t('day.indicators.search')}
        onChange={(event) => setQuery(event.target.value)}
      />
      {state === 'loading' ? <div className="ind-note">{t('day.indicators.loading')}</div> : null}
      {state === 'error' ? (
        <div className="ind-note is-error" title={error}>
          {t('day.indicators.error')}
        </div>
      ) : null}
      {state === 'ready' && !filtered.length ? (
        <div className="ind-note">{t('day.indicators.empty')}</div>
      ) : null}
      {groups.system.length ? (
        <>
          <div className="ind-group">{t('day.indicators.system')}</div>
          {groups.system.map(renderRow)}
        </>
      ) : null}
      {groups.user.length ? (
        <>
          <div className="ind-group">{t('day.indicators.user')}</div>
          {groups.user.map(renderRow)}
        </>
      ) : null}
      {state === 'ready' && orphaned.length ? (
        <>
          <div className="ind-group">{t('day.indicators.unavailable')}</div>
          {orphaned.map((instance) => (
            <div className="ind-block" key={instance.instanceId}>
              <div className="ind-row is-head">
                <span className="sw" style={{ background: 'rgba(255,69,58,0.7)' }} />
                <span className="t">
                  {instance.code}
                  <small>{t('day.indicators.unavailable.hint')}</small>
                </span>
                <button
                  type="button"
                  className="btn plain sm icon ind-remove"
                  title={t('day.indicators.remove')}
                  aria-label={t('day.indicators.remove')}
                  onClick={() => onRemove(instance.instanceId)}
                >
                  ×
                </button>
              </div>
            </div>
          ))}
        </>
      ) : null}
      <div className="ind-group">{t('day.indicators.overlays')}</div>
      <label className="ind-row">
        <span className="sw" style={{ background: CHART_COLORS.gray }} />
        <span className="t">
          {t('day.chip.levels')}
          <small>{t('day.indicator.levels')}</small>
        </span>
        <span className="switch sm">
          <input type="checkbox" checked={levels} onChange={onLevelsToggle} />
          <span />
        </span>
      </label>
      <label className="ind-row">
        <span className="sw" style={{ background: 'rgba(120,120,128,0.8)' }} />
        <span className="t">
          {t('day.chip.volume')}
          <small>{t('day.indicator.volume')}</small>
        </span>
        <span className="switch sm">
          <input type="checkbox" checked={volume} onChange={onVolumeToggle} />
          <span />
        </span>
      </label>
      <div className="ind-foot-hint">
        {t('day.ind.openCharts' as TranslationKey, {
          third: timeframeSlotLabel('third', minuteInterval),
        })}
      </div>
    </div>
  )
}

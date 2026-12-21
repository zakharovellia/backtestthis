import { useCallback, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import type { IndicatorDefinition } from '@/api/indicators'
import type { Quote } from '@/api/quotes'
import type { SymbolInfo } from '@/api/symbols'
import {
  ChevronDownIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CursorIcon,
  EraserIcon,
  LevelIcon,
  SidebarIcon,
  TrashIcon,
  TrendIcon,
  WaveIcon,
  ZoneIcon,
} from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { DayCalendar } from './DayCalendar'
import { DayPopover } from './DayPopover'
import { IndicatorsPopover, type DefinitionsState } from './IndicatorsPopover'
import { avatarToken, symbolSubtitle } from '@/api/symbolCatalog'
import { InstrumentAvatar, SymbolPicker } from '@/components/SymbolPicker'
import { formatSessionTitle, isoMonthOf, type MinuteInterval, type SessionSummary } from './dayData'
import type { IndicatorStatus } from './graphIndicators'
import type { GraphIndicatorSetting, IndicatorTimeframe } from '@/settings/settings'
import type { DrawingTool } from './drawings'

export type DayPopoverKind = 'instrument' | 'calendar' | 'indicators' | null

interface ToolDefinition {
  id: DrawingTool
  label: TranslationKey
  icon: ReactNode
}

const TOOLS: ToolDefinition[] = [
  { id: 'cursor', label: 'day.tool.cursor', icon: <CursorIcon size={15} /> },
  { id: 'level', label: 'day.tool.level', icon: <LevelIcon size={15} /> },
  { id: 'trend', label: 'day.tool.trend', icon: <TrendIcon size={15} /> },
  { id: 'zone', label: 'day.tool.zone', icon: <ZoneIcon size={15} /> },
  { id: 'eraser', label: 'day.tool.eraser', icon: <EraserIcon size={15} /> },
]

interface DayToolbarProps {
  symbols: SymbolInfo[]
  symbol: string
  symbolInfo: SymbolInfo | null
  onSelectSymbol: (symbol: string) => void
  sessions: string[]
  sessionIndex: number
  onSelectSession: (index: number) => void
  daily: Quote[]
  typicalReturn: number
  noteDates: Set<string>
  summary: SessionSummary | null
  formatPrice: (value: number) => string
  formatPercent: (value: number) => string
  formatVolume: (value: number) => string
  definitions: IndicatorDefinition[]
  definitionsState: DefinitionsState
  definitionsError: string
  selections: GraphIndicatorSetting[]
  onAddIndicator: (definition: IndicatorDefinition) => void
  onRemoveIndicator: (instanceId: string) => void
  onIndicatorParam: (
    definition: IndicatorDefinition,
    instanceId: string,
    name: string,
    value: unknown,
  ) => void
  onIndicatorVisible: (instanceId: string, visible: boolean) => void
  minuteInterval: MinuteInterval
  indicatorStatuses: Map<string, IndicatorStatus>
  seriesLoading: boolean
  onIndicatorTimeframe: (instanceId: string, timeframe: IndicatorTimeframe) => void
  levels: boolean
  onLevelsToggle: () => void
  volume: boolean
  onVolumeToggle: () => void
  tool: DrawingTool
  onSelectTool: (tool: DrawingTool) => void
  onClearDrawings: () => void
  inspectorOpen: boolean
  onToggleInspector: () => void
  popover: DayPopoverKind
  onPopoverChange: (popover: DayPopoverKind) => void
}

export function DayToolbar({
  symbols,
  symbol,
  symbolInfo,
  onSelectSymbol,
  sessions,
  sessionIndex,
  onSelectSession,
  daily,
  typicalReturn,
  noteDates,
  summary,
  formatPrice,
  formatPercent,
  formatVolume,
  definitions,
  definitionsState,
  definitionsError,
  selections,
  onAddIndicator,
  onRemoveIndicator,
  onIndicatorParam,
  onIndicatorVisible,
  minuteInterval,
  indicatorStatuses,
  seriesLoading,
  onIndicatorTimeframe,
  levels,
  onLevelsToggle,
  volume,
  onVolumeToggle,
  tool,
  onSelectTool,
  onClearDrawings,
  inspectorOpen,
  onToggleInspector,
  popover,
  onPopoverChange,
}: DayToolbarProps) {
  const { t, locale } = useI18n()
  const instrumentRef = useRef<HTMLButtonElement | null>(null)
  const dateRef = useRef<HTMLButtonElement | null>(null)
  const indicatorsRef = useRef<HTMLButtonElement | null>(null)
  const dateKey = sessionIndex >= 0 ? sessions[sessionIndex] : null
  const lastIndex = sessions.length - 1
  const [calendarMonth, setCalendarMonth] = useState(() => (dateKey ? isoMonthOf(dateKey) : ''))
  const closePopover = useCallback(() => onPopoverChange(null), [onPopoverChange])
  const toggle = (kind: Exclude<DayPopoverKind, null>) =>
    onPopoverChange(popover === kind ? null : kind)
  const sessionTitle = useMemo(
    () => (dateKey ? formatSessionTitle(dateKey, locale) : '—'),
    [dateKey, locale],
  )
  const exchange = symbolInfo?.exchange ?? ''
  const activeIndicators = selections.filter((entry) => entry.visible).length

  const quoteCells: { label: TranslationKey; value: string; tone?: string; optional?: boolean }[] =
    summary
      ? [
          { label: 'day.qs.open', value: formatPrice(summary.open) },
          { label: 'day.qs.high', value: formatPrice(summary.high) },
          { label: 'day.qs.low', value: formatPrice(summary.low) },
          { label: 'day.qs.close', value: formatPrice(summary.close) },
          {
            label: 'day.qs.change',
            value: formatPercent(summary.changePct),
            tone: summary.change > 0 ? 'pos' : summary.change < 0 ? 'neg' : '',
          },
          {
            label: 'day.qs.range',
            value: summary.rangePct === null ? '—' : formatPercent(summary.rangePct).replace(/^\+/, ''),
            optional: true,
          },
          { label: 'day.qs.volume', value: formatVolume(summary.volume), optional: true },
        ]
      : []

  return (
    <div className="day-toolbar glass">
      <button
        type="button"
        className="inst-btn"
        ref={instrumentRef}
        title={symbolInfo && !symbolInfo.is_active ? t('symbol.inactiveHint') : t('symbol.pick')}
        aria-haspopup="dialog"
        aria-expanded={popover === 'instrument'}
        disabled={!symbols.length}
        onClick={() => toggle('instrument')}
      >
        {symbol ? <InstrumentAvatar symbol={symbol} /> : null}
        <span className="inst-text">
          <b>
            {symbol || '—'}
            {exchange ? (
              <span
                className="ex-tag"
                title={exchange}
                style={{ '--ava': `var(--${avatarToken(exchange)})` } as CSSProperties}
              >
                {exchange.charAt(0)}
              </span>
            ) : null}
            {symbolInfo && !symbolInfo.is_active ? (
              <span className="inst-inactive">{t('symbol.inactive')}</span>
            ) : null}
          </b>
          <small>{symbolSubtitle(symbolInfo)}</small>
        </span>
        <ChevronDownIcon size={13} strokeWidth={2.2} />
      </button>
      {popover === 'instrument' ? (
        <DayPopover anchorRef={instrumentRef} align="start" onClose={closePopover}>
          <SymbolPicker
            className="day-popover"
            items={symbols}
            current={symbol}
            withAvatar
            onPick={(info) => {
              closePopover()
              if (info.symbol !== symbol) onSelectSymbol(info.symbol)
            }}
          />
        </DayPopover>
      ) : null}

      <span className="tb-sep" />

      <div className="sess-nav">
        <button
          type="button"
          className="btn plain icon"
          aria-label={t('day.prevSession')}
          title={`${t('day.prevSession')} · ←`}
          disabled={sessionIndex <= 0}
          onClick={() => onSelectSession(sessionIndex - 1)}
        >
          <ChevronLeftIcon size={17} strokeWidth={2.2} />
        </button>
        <button
          type="button"
          className="sess-date"
          ref={dateRef}
          aria-haspopup="dialog"
          aria-expanded={popover === 'calendar'}
          aria-label={t('day.pickDate')}
          title={t('day.pickDate')}
          disabled={!dateKey}
          onClick={() => {
            if (dateKey) setCalendarMonth(isoMonthOf(dateKey))
            toggle('calendar')
          }}
        >
          <b>
            {sessionTitle}
            {dateKey && noteDates.has(dateKey) ? (
              <i className="nd" title={t('day.calendar.hasNotes')} />
            ) : null}
          </b>
          <small>
            {dateKey
              ? t('day.sessionOf', {
                  n: sessionIndex + 1,
                  total: sessions.length,
                  exchange: exchange || '—',
                })
              : ' '}
          </small>
        </button>
        <button
          type="button"
          className="btn plain icon"
          aria-label={t('day.nextSession')}
          title={`${t('day.nextSession')} · →`}
          disabled={sessionIndex < 0 || sessionIndex >= lastIndex}
          onClick={() => onSelectSession(sessionIndex + 1)}
        >
          <ChevronRightIcon size={17} strokeWidth={2.2} />
        </button>
        {sessionIndex >= 0 && sessionIndex < lastIndex ? (
          <button
            type="button"
            className="btn sm plain"
            title={t('day.lastSession')}
            onClick={() => onSelectSession(lastIndex)}
          >
            {t('day.lastSession')}
          </button>
        ) : null}
      </div>
      {popover === 'calendar' && dateKey ? (
        <DayPopover anchorRef={dateRef} align="center" onClose={closePopover}>
          <DayCalendar
            sessions={sessions}
            daily={daily}
            typicalReturn={typicalReturn}
            selectedIndex={sessionIndex}
            noteDates={noteDates}
            monthKey={calendarMonth || isoMonthOf(dateKey)}
            onMonthChange={setCalendarMonth}
            onSelect={(index) => {
              closePopover()
              onSelectSession(index)
            }}
          />
        </DayPopover>
      ) : null}

      <span className="tb-sep" />

      <div className="quote-sum">
        {quoteCells.map((cell) => (
          <div className={`qs${cell.optional ? ' opt' : ''}`} key={cell.label}>
            <small>{t(cell.label)}</small>
            <b className={cell.tone}>{cell.value}</b>
          </div>
        ))}
      </div>

      <span className="grow" />

      <button
        type="button"
        className={`btn plain day-indicators-btn${popover === 'indicators' ? ' on' : ''}`}
        ref={indicatorsRef}
        aria-haspopup="dialog"
        aria-expanded={popover === 'indicators'}
        aria-label={
          activeIndicators ? `${t('day.indicators')} (${activeIndicators})` : t('day.indicators')
        }
        title={t('day.indicators.title')}
        onClick={() => toggle('indicators')}
      >
        <WaveIcon size={15} />
        <span>{t('day.indicators')}</span>
        {activeIndicators ? <span className="btn-badge">{activeIndicators}</span> : null}
      </button>
      {popover === 'indicators' ? (
        <DayPopover anchorRef={indicatorsRef} align="end" onClose={closePopover}>
          <IndicatorsPopover
            definitions={definitions}
            state={definitionsState}
            error={definitionsError}
            selections={selections}
            onAdd={onAddIndicator}
            onRemove={onRemoveIndicator}
            onParam={onIndicatorParam}
            onVisible={onIndicatorVisible}
            minuteInterval={minuteInterval}
            statuses={indicatorStatuses}
            seriesLoading={seriesLoading}
            onTimeframe={onIndicatorTimeframe}
            levels={levels}
            onLevelsToggle={onLevelsToggle}
            volume={volume}
            onVolumeToggle={onVolumeToggle}
          />
        </DayPopover>
      ) : null}

      <span className="tb-sep" />

      <div className="seg icons" role="group" aria-label={t('day.tools')}>
        {TOOLS.map((item) => (
          <button
            key={item.id}
            type="button"
            className={tool === item.id ? 'on' : undefined}
            aria-pressed={tool === item.id}
            aria-label={t(item.label)}
            title={t(item.label)}
            onClick={() => onSelectTool(item.id)}
          >
            {item.icon}
          </button>
        ))}
      </div>
      <button
        type="button"
        className="btn plain icon"
        aria-label={t('day.tool.clear')}
        title={t('day.tool.clear')}
        onClick={onClearDrawings}
      >
        <TrashIcon size={15} />
      </button>

      <span className="tb-sep" />

      <button
        type="button"
        className={`btn plain icon${inspectorOpen ? ' on' : ''}`}
        aria-pressed={inspectorOpen}
        aria-label={t('day.inspector')}
        title={t('day.inspector')}
        onClick={onToggleInspector}
      >
        <SidebarIcon size={16} />
      </button>
    </div>
  )
}

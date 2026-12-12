import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import type { SymbolInfo } from '@/api/symbolCatalog'
import { avatarText, avatarToken, filterSymbols, formatTurnover, sortSymbols, symbolPage } from '@/api/symbolCatalog'
import { useI18n } from '@/i18n/I18nContext'
import { ChevronLeftIcon, ChevronRightIcon, SearchIcon } from './Icons'
import './symbolPicker.css'

export function InstrumentAvatar({ symbol }: { symbol: string }) {
  const style = { '--ava': `var(--${avatarToken(symbol)})` } as CSSProperties
  return (
    <span className="inst-ava" style={style} aria-hidden="true">
      {avatarText(symbol)}
    </span>
  )
}

export interface SymbolPickerProps {
  items: SymbolInfo[]
  current: string
  onPick: (info: SymbolInfo) => void
  withAvatar?: boolean
  className?: string
}

export function SymbolPicker({ items, current, onPick, withAvatar, className }: SymbolPickerProps) {
  const { t, locale } = useI18n()
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const searchRef = useRef<HTMLInputElement | null>(null)
  const rowsRef = useRef<HTMLDivElement | null>(null)
  const view = useMemo(
    () => symbolPage(filterSymbols(sortSymbols(items), query), page),
    [items, query, page],
  )

  useEffect(() => {
    searchRef.current?.focus({ preventScroll: true })
  }, [])

  useEffect(() => {
    rowsRef.current?.scrollTo({ top: 0 })
  }, [view.page, query])

  return (
    <div
      className={className ? `sym-pick ${className}` : 'sym-pick'}
      role="dialog"
      aria-label={t('symbol.pick')}
    >
      <div className="sym-pick-search">
        <input
          ref={searchRef}
          className="input"
          value={query}
          placeholder={t('symbol.search')}
          aria-label={t('symbol.search')}
          spellCheck={false}
          onChange={(event) => {
            setQuery(event.target.value)
            setPage(1)
          }}
          onKeyDown={(event) => {
            if (event.key !== 'Enter') return
            const first = view.items[0]
            if (first) onPick(first)
          }}
        />
        <SearchIcon size={13} />
      </div>
      <div className="sym-pick-rows" ref={rowsRef}>
        {view.items.length ? (
          view.items.map((item) => (
            <button
              key={`${item.exchange}:${item.symbol}`}
              type="button"
              className={`sym-pick-row${item.symbol === current ? ' is-cur' : ''}${
                item.is_active ? '' : ' is-inactive'
              }`}
              title={item.is_active ? undefined : t('symbol.inactiveHint')}
              onClick={() => onPick(item)}
            >
              {withAvatar ? <InstrumentAvatar symbol={item.symbol} /> : null}
              <span className="sym-pick-t">
                <b>
                  {item.symbol}
                  {item.is_active ? null : (
                    <span className="sym-pick-inactive">{t('symbol.inactive')}</span>
                  )}
                </b>
                {item.type ? <small>{item.type}</small> : null}
              </span>
              {item.turnover_7d != null && item.turnover_7d > 0 ? (
                <span className="sym-pick-vol" title={t('symbol.turnoverHint')}>
                  {formatTurnover(item.turnover_7d, locale)}
                </span>
              ) : null}
              <span className="sym-pick-exch">{item.exchange}</span>
            </button>
          ))
        ) : (
          <p className="sym-pick-empty">{t('symbol.empty')}</p>
        )}
      </div>
      {view.total ? (
        <div className="sym-pick-pager">
          <span className="sym-pick-range">
            {t('symbol.range', { from: view.from, to: view.to, total: view.total })}
          </span>
          {view.pages > 1 ? (
            <button
              type="button"
              className="sym-pick-pg"
              aria-label={t('symbol.prev')}
              disabled={view.page <= 1}
              onClick={() => setPage(view.page - 1)}
            >
              <ChevronLeftIcon size={14} />
            </button>
          ) : null}
          {view.pages > 1 ? (
            <button
              type="button"
              className="sym-pick-pg"
              aria-label={t('symbol.next')}
              disabled={view.page >= view.pages}
              onClick={() => setPage(view.page + 1)}
            >
              <ChevronRightIcon size={14} />
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

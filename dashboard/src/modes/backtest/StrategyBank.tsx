import { useMemo, type CSSProperties } from 'react'
import type { Strategy } from '@/api/strategies'
import { ChartIcon, RefreshIcon, SearchIcon, TrashIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatVersionHash } from './backtestFormat'
import {
  bankOwners,
  bankScope,
  filterBankStrategies,
  type BankFilters,
  type BankTab,
} from './bankModel'

interface StrategyBankProps {
  strategies: Strategy[]
  loading: boolean
  error: string | null
  filters: BankFilters
  onFiltersChange: (patch: Partial<BankFilters>) => void
  tab: BankTab
  onTabChange: (tab: BankTab) => void
  login: string | null
  onOpen: (strategyId: string) => void
  onRecalc: (strategy: Strategy) => void
  onAdd: () => void
  onDelete: (strategy: Strategy) => void
  onTogglePublic: (strategy: Strategy) => void
  onRetry: () => void
}

function avatarStyle(name: string): CSSProperties {
  let hash = 0
  for (let index = 0; index < name.length; index += 1) {
    hash = (hash * 31 + name.charCodeAt(index)) >>> 0
  }
  const hue = hash % 360
  return {
    background: `linear-gradient(145deg, hsl(${hue} 74% 60%), hsl(${(hue + 44) % 360} 68% 42%))`,
  }
}

function avatarLetter(name: string): string {
  const trimmed = name.trim()
  return trimmed ? trimmed.slice(0, 1).toUpperCase() : '·'
}

function OwnerTag({ owner }: { owner: string | null }) {
  const { t } = useI18n()
  if (!owner) return <span className="bt-owner is-system">{t('bt.bank.system' as TranslationKey)}</span>
  return (
    <span className="bt-owner">
      <span className="bt-owner-dot" aria-hidden="true">
        {owner.slice(0, 1).toUpperCase()}
      </span>
      <span className="bt-u-handle" title={`@${owner}`}>
        @{owner}
      </span>
    </span>
  )
}

function isGenerationCard(strategy: Strategy): boolean {
  return Boolean(strategy.generation_status && !strategy.active_version_hash)
}

function StateBadges({ strategy }: { strategy: Strategy }) {
  const { t } = useI18n()
  const genStatus = strategy.generation_status
  const isPseudo = isGenerationCard(strategy)
  const genKey =
    genStatus === 'implementing'
      ? 'bt.gen.status.implementing'
      : genStatus === 'implemented'
        ? 'bt.gen.status.implemented'
        : genStatus === 'cancelled'
          ? 'bt.gen.status.cancelled'
          : genStatus === 'failed'
            ? 'bt.gen.status.failed'
            : null
  const genClass =
    genStatus === 'implementing'
      ? 'blue'
      : genStatus === 'implemented'
        ? 'long'
        : 'gray'
  return (
    <div className="bt-bank-badges">
      {genKey ? <span className={`badge ${genClass}`}>{t(genKey as TranslationKey)}</span> : null}
      {!isPseudo ? (
        <span className={`badge${strategy.is_public ? ' blue' : ' gray'}`}>
          {t((strategy.is_public ? 'bt.mine.shared' : 'bt.mine.private') as TranslationKey)}
        </span>
      ) : null}
      {strategy.islivetradingon ? (
        <span className="badge long">{t('bt.bank.badge.live' as TranslationKey)}</span>
      ) : null}
      {strategy.isexecutionon ? (
        <span className="badge long">{t('bt.bank.badge.exec' as TranslationKey)}</span>
      ) : null}
      {!strategy.isactive && !isPseudo ? (
        <span className="badge gray">{t('bt.bank.badge.inactive' as TranslationKey)}</span>
      ) : null}
    </div>
  )
}

export function StrategyBank({
  strategies,
  loading,
  error,
  filters,
  onFiltersChange,
  tab,
  onTabChange,
  login,
  onOpen,
  onRecalc,
  onAdd,
  onDelete,
  onTogglePublic,
  onRetry,
}: StrategyBankProps) {
  const { t } = useI18n()

  const owners = useMemo(() => bankOwners(strategies, tab, login), [strategies, tab, login])
  const effectiveOwner =
    filters.owner === 'all' || owners.includes(filters.owner) ? filters.owner : 'all'
  const effectiveFilters = useMemo(
    () => (effectiveOwner === filters.owner ? filters : { ...filters, owner: effectiveOwner }),
    [filters, effectiveOwner],
  )
  const rows = useMemo(
    () => filterBankStrategies(strategies, effectiveFilters, tab, login),
    [strategies, effectiveFilters, tab, login],
  )
  const publishedCount = useMemo(
    () => bankScope(strategies, 'rating', login).length,
    [strategies, login],
  )
  const mineCount = useMemo(() => bankScope(strategies, 'mine', login).length, [strategies, login])

  const handleTabChange = (nextTab: BankTab) => {
    if (nextTab === tab) return
    onFiltersChange({ owner: 'all' })
    onTabChange(nextTab)
  }

  const emptyText =
    tab === 'mine'
      ? t('bt.bank.emptyMine' as TranslationKey)
      : t('bt.bank.emptyPublished' as TranslationKey)

  return (
    <div className="bt-bank">
      <header className="bt-bank-head">
        <div className="bt-bank-heading">
          <span className="bt-page-ico" aria-hidden="true">
            <ChartIcon size={17} />
          </span>
          <div>
            <h1>{t('bt.bank.title' as TranslationKey)}</h1>
            <div className="bt-bank-sub">
              {t('bt.bank.subtitle' as TranslationKey, {
                count: publishedCount,
                authors: bankOwners(strategies, 'rating', login).length,
              })}
            </div>
          </div>
        </div>
        <button type="button" className="btn primary lg bt-add" onClick={onAdd}>
          <span className="bt-plus" aria-hidden="true">
            +
          </span>
          {t('bt.bank.add' as TranslationKey)}
        </button>
      </header>

      <section className="glass bt-toolbar">
        <div className="bt-tabs" role="tablist" aria-label={t('bt.bank.title' as TranslationKey)}>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'rating'}
            className={`bt-tab${tab === 'rating' ? ' is-active' : ''}`}
            onClick={() => handleTabChange('rating')}
          >
            {t('bt.bank.tab.rating' as TranslationKey)}
            <span className="bt-tab-count">{publishedCount}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'mine'}
            className={`bt-tab${tab === 'mine' ? ' is-active' : ''}`}
            onClick={() => handleTabChange('mine')}
          >
            {t('bt.bank.tab.mine' as TranslationKey, { count: mineCount })}
          </button>
        </div>

        <div className="bt-f-row">
          <div className="bt-search">
            <span className="bt-search-ico" aria-hidden="true">
              <SearchIcon size={14} />
            </span>
            <input
              className="input"
              value={filters.q}
              placeholder={t('bt.bank.search' as TranslationKey)}
              aria-label={t('bt.bank.search' as TranslationKey)}
              onChange={(event) => onFiltersChange({ q: event.target.value })}
            />
          </div>
          <div className="bt-f-item">
            <span className="bt-f-label">{t('bt.bank.author' as TranslationKey)}</span>
            <select
              className="select bt-select"
              value={effectiveOwner}
              aria-label={t('bt.bank.author' as TranslationKey)}
              onChange={(event) => onFiltersChange({ owner: event.target.value })}
            >
              <option value="all">{t('bt.bank.author.all' as TranslationKey)}</option>
              {owners.map((owner) => (
                <option key={owner} value={owner}>
                  @{owner}
                </option>
              ))}
            </select>
          </div>
        </div>
      </section>

      <section className="glass bt-bank-table-card">
        <div className="bt-list-head">
          <span className="bt-list-title">{t('bt.bank.ratingTitle' as TranslationKey)}</span>
          <span className="bt-list-sub">
            {t('bt.bank.rowCount' as TranslationKey, { count: rows.length })}
          </span>
        </div>
        <div className="bt-bank-table-wrap">
          <table className="bt-bank-table">
            <thead>
              <tr>
                <th className="bt-th">{t('bt.bank.col.strategy' as TranslationKey)}</th>
                <th className="bt-th">{t('bt.bank.col.author' as TranslationKey)}</th>
                <th className="bt-th">{t('bt.bank.col.version' as TranslationKey)}</th>
                <th className="bt-th">{t('bt.bank.col.state' as TranslationKey)}</th>
                <th className="bt-th" />
              </tr>
            </thead>
            <tbody>
              {error ? (
                <tr>
                  <td colSpan={5} className="bt-empty-row">
                    <span>{t('bt.bank.error' as TranslationKey)}</span>
                    <button type="button" className="btn sm" onClick={onRetry}>
                      {t('bt.bank.retry' as TranslationKey)}
                    </button>
                  </td>
                </tr>
              ) : loading ? (
                <tr>
                  <td colSpan={5} className="bt-empty-row">
                    <span className="bt-loading-inline">
                      <span className="bt-spinner" aria-hidden="true" />
                      <span>{t('bt.bank.loading' as TranslationKey)}</span>
                    </span>
                  </td>
                </tr>
              ) : rows.length ? (
                rows.map((strategy) => (
                  <tr key={strategy.id} className="is-clickable">
                    <td>
                      <div className="bt-st-cell">
                        <span
                          className="bt-bank-ava"
                          style={avatarStyle(strategy.name)}
                          aria-hidden="true"
                        >
                          {avatarLetter(strategy.name)}
                        </span>
                        <div className="bt-st-text">
                          <button
                            type="button"
                            className="bt-name"
                            onClick={() => onOpen(strategy.id)}
                          >
                            {strategy.name}
                          </button>
                          {strategy.description ? <small>{strategy.description}</small> : null}
                        </div>
                      </div>
                    </td>
                    <td>
                      <OwnerTag owner={strategy.owner} />
                    </td>
                    <td>
                      <code className="bt-ver">
                        {strategy.active_version_hash
                          ? formatVersionHash(strategy.active_version_hash)
                          : t('sd.none' as TranslationKey)}
                      </code>
                    </td>
                    <td>
                      <StateBadges strategy={strategy} />
                    </td>
                    <td className="r">
                      <div className="bt-bank-actions">
                        {!isGenerationCard(strategy) ? (
                          <button
                            type="button"
                            className="btn sm tinted bt-recalc"
                            onClick={() => onRecalc(strategy)}
                          >
                            <RefreshIcon size={12} />
                            {t('bt.bank.recalc' as TranslationKey)}
                          </button>
                        ) : null}
                        {tab === 'mine' && strategy.owner === login ? (
                          <>
                            {!isGenerationCard(strategy) ? (
                              <label
                                className="bt-mine-share-toggle"
                                title={t(
                                  (strategy.is_public
                                    ? 'bt.mine.shared'
                                    : 'bt.mine.private') as TranslationKey,
                                )}
                              >
                                <span className="switch sm">
                                  <input
                                    type="checkbox"
                                    aria-label={t(
                                      (strategy.is_public
                                        ? 'bt.mine.shared'
                                        : 'bt.mine.private') as TranslationKey,
                                    )}
                                    checked={strategy.is_public}
                                    onChange={() => onTogglePublic(strategy)}
                                  />
                                  <span />
                                </span>
                              </label>
                            ) : null}
                            <button
                              type="button"
                              className="btn plain icon bt-mine-del"
                              onClick={() => onDelete(strategy)}
                              title={t(
                                (isGenerationCard(strategy)
                                  ? 'bt.gen.cancelTitle'
                                  : 'ns.deleteTitle') as TranslationKey,
                                { name: strategy.name },
                              )}
                              aria-label={t(
                                (isGenerationCard(strategy)
                                  ? 'bt.gen.cancelTitle'
                                  : 'ns.deleteTitle') as TranslationKey,
                                { name: strategy.name },
                              )}
                            >
                              <TrashIcon size={14} />
                            </button>
                          </>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                ))
              ) : (
                <tr>
                  <td colSpan={5} className="bt-empty-row">
                    {emptyText}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>
      <div className="bt-bank-foot">
        <RefreshIcon size={12} /> {t('bt.bank.footNote' as TranslationKey)}
      </div>
    </div>
  )
}

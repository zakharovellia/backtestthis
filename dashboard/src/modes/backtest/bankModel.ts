import type { Strategy } from '@/api/strategies'
import type { RunGroup } from './batchResult'

export type BankTab = 'rating' | 'mine' | 'runs'

export interface BankFilters {
  q: string
  owner: string
}

export const DEFAULT_BANK_FILTERS: BankFilters = {
  q: '',
  owner: 'all',
}

export function bankScope(
  strategies: Strategy[],
  tab: BankTab,
  login: string | null,
): Strategy[] {
  if (tab === 'runs') return []
  if (tab === 'mine') {
    return login ? strategies.filter((strategy) => strategy.owner === login) : []
  }
  return strategies.filter(
    (strategy) =>
      strategy.is_public ||
      (login !== null && strategy.owner === login && Boolean(strategy.generation_status)),
  )
}

export function bankOwners(
  strategies: Strategy[],
  tab: BankTab,
  login: string | null,
): string[] {
  const owners = new Set<string>()
  for (const strategy of bankScope(strategies, tab, login)) {
    if (strategy.owner) owners.add(strategy.owner)
  }
  return [...owners].sort((left, right) => left.localeCompare(right))
}

export function filterBankStrategies(
  strategies: Strategy[],
  filters: BankFilters,
  tab: BankTab,
  login: string | null,
): Strategy[] {
  const needle = filters.q.trim().toLowerCase()
  return bankScope(strategies, tab, login)
    .filter((strategy) => filters.owner === 'all' || strategy.owner === filters.owner)
    .filter((strategy) => {
      if (!needle) return true
      return (
        strategy.name.toLowerCase().includes(needle) ||
        strategy.description.toLowerCase().includes(needle) ||
        (strategy.owner ?? '').toLowerCase().includes(needle)
      )
    })
    .sort((left, right) => left.name.localeCompare(right.name))
}

export function filterRunGroups(groups: RunGroup[], query: string): RunGroup[] {
  const needle = query.trim().toLowerCase()
  if (!needle) return groups
  return groups.filter((group) => {
    const { lead } = group
    if (lead.strategyName.toLowerCase().includes(needle)) return true
    if (lead.versionHash.toLowerCase().includes(needle)) return true
    if (lead.dateFrom.toLowerCase().includes(needle)) return true
    if (lead.dateTo.toLowerCase().includes(needle)) return true
    if (group.status.toLowerCase().includes(needle)) return true
    return group.runs.some(
      (run) =>
        run.symbol.toLowerCase().includes(needle) ||
        (run.exchange ?? '').toLowerCase().includes(needle),
    )
  })
}

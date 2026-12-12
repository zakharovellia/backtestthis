import type { AuthRole } from '@/types/auth'

export type DashboardMode = 'day' | 'backtest' | 'live'

export const DASHBOARD_MODES: DashboardMode[] = ['day', 'backtest', 'live']

export const DEFAULT_DASHBOARD_MODE: DashboardMode = 'day'

export function isDashboardMode(value: unknown): value is DashboardMode {
  return value === 'day' || value === 'backtest' || value === 'live'
}

export function parseHashMode(hash: string): DashboardMode | null {
  const value = hash.replace(/^#/, '').trim()
  return isDashboardMode(value) ? value : null
}

export function modeFromHotkey(key: string): DashboardMode | null {
  if (key === '1') return 'day'
  if (key === '2') return 'backtest'
  if (key === '3') return 'live'
  return null
}

export function modeHash(mode: DashboardMode): string {
  return `#${mode}`
}

export function modeNumber(mode: DashboardMode): number {
  return DASHBOARD_MODES.indexOf(mode) + 1
}

export function modesForRole(role: AuthRole): DashboardMode[] {
  if (role === 'researcher') return ['day', 'backtest']
  return ['day', 'backtest', 'live']
}

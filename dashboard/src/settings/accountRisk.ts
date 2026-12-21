import type {
  ProviderAccount,
  UpdateAccountPayload,
} from './providerForms'

export const RISK_MIN = 0.1
export const RISK_MAX = 5
export const MAX_DAILY_LOSS_MIN = 0.5
export const MAX_DAILY_LOSS_MAX = 20
export const MAX_POSITIONS_MIN = 1
export const MAX_POSITIONS_MAX = 30

export interface AccountRisk {
  readonly riskPct: number
  readonly maxDailyLossPct: number | null
  readonly maxPositions: number | null
}

export type AccountRiskPatch = Partial<AccountRisk>

export function clampRiskPct(value: number): number {
  if (!Number.isFinite(value)) return RISK_MIN
  return Math.round(Math.min(RISK_MAX, Math.max(RISK_MIN, value)) * 10) / 10
}

export function clampMaxDailyLossPct(value: number): number {
  if (!Number.isFinite(value)) return MAX_DAILY_LOSS_MIN
  return Math.round(Math.min(MAX_DAILY_LOSS_MAX, Math.max(MAX_DAILY_LOSS_MIN, value)) * 2) / 2
}

export function clampMaxPositions(value: number): number {
  if (!Number.isFinite(value)) return MAX_POSITIONS_MIN
  return Math.round(Math.min(MAX_POSITIONS_MAX, Math.max(MAX_POSITIONS_MIN, value)))
}

export interface AccountRiskRow {
  readonly account: ProviderAccount
  readonly risk: AccountRisk
}

export function accountRiskRows(accounts: readonly ProviderAccount[]): AccountRiskRow[] {
  return accounts.map((account) => ({ account, risk: accountRisk(account) }))
}

export interface AccountRiskSection {
  readonly rows: readonly AccountRiskRow[]
  readonly empty: boolean
  readonly toggleVisible: boolean
}

export function accountRiskSection(accounts: readonly ProviderAccount[]): AccountRiskSection {
  return {
    rows: accountRiskRows(accounts),
    empty: accounts.length === 0,
    toggleVisible: true,
  }
}

export function accountRisk(account: ProviderAccount): AccountRisk {
  return {
    riskPct: clampRiskPct(account.riskPct),
    maxDailyLossPct:
      account.maxDailyLossPct === null
        ? null
        : clampMaxDailyLossPct(account.maxDailyLossPct),
    maxPositions:
      account.maxPositions === null ? null : clampMaxPositions(account.maxPositions),
  }
}

export function applyRiskPatch(risk: AccountRisk, patch: AccountRiskPatch): AccountRisk {
  return {
    riskPct: patch.riskPct === undefined ? risk.riskPct : clampRiskPct(patch.riskPct),
    maxDailyLossPct:
      patch.maxDailyLossPct === undefined
        ? risk.maxDailyLossPct
        : patch.maxDailyLossPct === null
          ? null
          : clampMaxDailyLossPct(patch.maxDailyLossPct),
    maxPositions:
      patch.maxPositions === undefined
        ? risk.maxPositions
        : patch.maxPositions === null
          ? null
          : clampMaxPositions(patch.maxPositions),
  }
}

export function sameAccountRisk(left: AccountRisk, right: AccountRisk): boolean {
  return (
    left.riskPct === right.riskPct &&
    left.maxDailyLossPct === right.maxDailyLossPct &&
    left.maxPositions === right.maxPositions
  )
}

export function riskPayload(patch: AccountRiskPatch): Omit<UpdateAccountPayload, 'id'> {
  const payload: {
    risk_pct?: number
    max_daily_loss_pct?: number | null
    max_positions?: number | null
  } = {}
  if (patch.riskPct !== undefined) payload.risk_pct = clampRiskPct(patch.riskPct)
  if (patch.maxDailyLossPct !== undefined) {
    payload.max_daily_loss_pct =
      patch.maxDailyLossPct === null ? null : clampMaxDailyLossPct(patch.maxDailyLossPct)
  }
  if (patch.maxPositions !== undefined) {
    payload.max_positions =
      patch.maxPositions === null ? null : clampMaxPositions(patch.maxPositions)
  }
  return payload
}

export type AccountRiskSave =
  | { readonly status: 'saved'; readonly account: ProviderAccount; readonly risk: AccountRisk }
  | { readonly status: 'failed'; readonly risk: AccountRisk; readonly message: string }

export async function persistAccountRisk(options: {
  previous: AccountRisk
  input: UpdateAccountPayload
  save: (input: UpdateAccountPayload) => Promise<ProviderAccount>
  describeError: (error: unknown) => string
}): Promise<AccountRiskSave> {
  try {
    const account = await options.save(options.input)
    return { status: 'saved', account, risk: accountRisk(account) }
  } catch (error) {
    return {
      status: 'failed',
      risk: options.previous,
      message: options.describeError(error),
    }
  }
}

export function markSaving(
  saving: Readonly<Record<string, boolean>>,
  accountId: string,
  busy: boolean,
): Record<string, boolean> {
  return { ...saving, [accountId]: busy }
}

export function reconcileLossText(options: {
  text: Readonly<Record<string, string>>
  previous: Readonly<Record<string, AccountRisk>>
  next: Readonly<Record<string, AccountRisk>>
  focused: string | null
}): Record<string, string> {
  const updated: Record<string, string> = { ...options.text }
  for (const [id, risk] of Object.entries(options.next)) {
    const before = options.previous[id]
    if (!before || id === options.focused) continue
    if (!sameAccountRisk(before, risk)) delete updated[id]
  }
  return updated
}

export interface AccountRiskWriter {
  readonly isPending: (accountId: string) => boolean
  readonly save: (options: {
    account: ProviderAccount
    previous: AccountRisk
    patch: AccountRiskPatch
  }) => Promise<AccountRiskSave | null>
}

export function createAccountRiskWriter(options: {
  save: (input: UpdateAccountPayload) => Promise<ProviderAccount>
  describeError: (error: unknown) => string
}): AccountRiskWriter {
  const pending = new Set<string>()
  return {
    isPending: (accountId) => pending.has(accountId),
    save: async (request) => {
      if (pending.has(request.account.id)) return null
      pending.add(request.account.id)
      try {
        return await persistAccountRisk({
          previous: request.previous,
          input: { id: request.account.id, ...riskPayload(request.patch) },
          save: options.save,
          describeError: options.describeError,
        })
      } finally {
        pending.delete(request.account.id)
      }
    },
  }
}

export interface MenuRisk {
  readonly provider: string
  readonly label: string
  readonly riskPct: number
}

export function menuRisk(accounts: readonly ProviderAccount[]): MenuRisk | null {
  const account = accounts[0]
  if (!account) return null
  return {
    provider: account.provider,
    label: account.label,
    riskPct: clampRiskPct(account.riskPct),
  }
}

export function backtestRisk(
  accounts: readonly ProviderAccount[],
  riskToBacktest: boolean,
  localRisk: string,
): string {
  const account = accounts[0]
  if (!riskToBacktest || !account) return localRisk
  return String(clampRiskPct(account.riskPct))
}

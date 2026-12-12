import type { ProviderAccount } from './providerForms'
import type { ExchangeId } from './settings'

export type ConnState = Readonly<Record<ExchangeId, { readonly ok: boolean }>>

export interface AccountView {
  readonly id: string
  readonly provider: string
  readonly label: string
  readonly currency: string
  readonly externalAccountId: string
  readonly active: boolean
  readonly exchange: ExchangeId | null
  readonly connected: boolean | null
}

export function exchangeIdOf(provider: string): ExchangeId | null {
  return provider === 'finam' || provider === 'hyperliquid' ? provider : null
}

export function providerInitial(provider: string): string {
  return provider.slice(0, 1).toUpperCase()
}

export function toAccountView(account: ProviderAccount, conn: ConnState): AccountView {
  const exchange = exchangeIdOf(account.provider)
  return {
    id: account.id,
    provider: account.provider,
    label: account.label || account.externalAccountId,
    currency: account.currency,
    externalAccountId: account.externalAccountId,
    active: account.isActive,
    exchange,
    connected: exchange ? conn[exchange].ok : null,
  }
}

export function toAccountViews(
  accounts: readonly ProviderAccount[],
  conn: ConnState,
): AccountView[] {
  return accounts.map((account) => toAccountView(account, conn))
}

export interface AccountsInput {
  readonly accounts: readonly ProviderAccount[]
  readonly loading: boolean
  readonly error: string | null
}

export type AccountsView =
  | { readonly status: 'loading' }
  | { readonly status: 'error'; readonly message: string }
  | { readonly status: 'ready'; readonly views: readonly AccountView[] }

export function accountsView(input: AccountsInput, conn: ConnState): AccountsView {
  if (input.loading) return { status: 'loading' }
  if (input.error) return { status: 'error', message: input.error }
  return { status: 'ready', views: toAccountViews(input.accounts, conn) }
}

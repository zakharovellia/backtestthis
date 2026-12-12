import { apiClient } from './client'
import {
  normalizeProviderAccount,
  normalizeProviderAccounts,
  normalizeProviderConnection,
  normalizeProviderSettings,
  normalizeProviderTest,
  type CreateAccountPayload,
  type ProviderAccount,
  type ProviderConnection,
  type ProviderSettingsResponse,
  type ProviderTestResult,
  type SaveConnectionPayload,
  type TestConnectionPayload,
  type UpdateAccountPayload,
} from '@/settings/providerForms'

export async function fetchProviderSettings(): Promise<ProviderSettingsResponse> {
  const { data } = await apiClient.get<unknown>('/api/FetchProviderSettings')
  return normalizeProviderSettings(data)
}

export async function saveProviderConnection(
  payload: SaveConnectionPayload,
): Promise<ProviderConnection> {
  const { data } = await apiClient.post<unknown>('/api/SaveProviderConnection', payload)
  const connection = normalizeProviderConnection(data)
  if (!connection) throw new Error('SaveProviderConnection returned an unexpected body')
  return connection
}

export async function deleteProviderConnection(id: string): Promise<void> {
  await apiClient.post('/api/DeleteProviderConnection', { id })
}

export async function testProviderConnection(
  payload: TestConnectionPayload,
): Promise<ProviderTestResult> {
  const { data } = await apiClient.post<unknown>('/api/TestProviderConnection', payload)
  return normalizeProviderTest(data)
}

export async function fetchProviderAccounts(): Promise<ProviderAccount[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchProviderAccounts')
  return normalizeProviderAccounts(data)
}

export async function createProviderAccount(
  payload: CreateAccountPayload,
): Promise<ProviderAccount> {
  const { data } = await apiClient.post<unknown>('/api/CreateProviderAccount', payload)
  const account = normalizeProviderAccount(data)
  if (!account) throw new Error('CreateProviderAccount returned an unexpected body')
  return account
}

export async function updateProviderAccount(
  payload: UpdateAccountPayload,
): Promise<ProviderAccount> {
  const { data } = await apiClient.post<unknown>('/api/UpdateProviderAccount', payload)
  const account = normalizeProviderAccount(data)
  if (!account) throw new Error('UpdateProviderAccount returned an unexpected body')
  return account
}

export async function deleteProviderAccount(id: string): Promise<void> {
  await apiClient.post('/api/DeleteProviderAccount', { id })
}

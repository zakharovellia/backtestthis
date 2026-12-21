import type { AuthMeResponse, AuthProviderId } from '@/types/auth'
import { buildAuthLoginUrl } from '@/utils/auth'
import { getSettingsSnapshot } from '@/settings/settings'
import { apiClient, effectiveApiBaseUrl } from './client'

export { apiErrorMessage as authErrorMessage } from './client'

export async function fetchAuthMe(): Promise<AuthMeResponse> {
  const { data } = await apiClient.get<unknown>('/api/AuthMe')
  if (
    typeof data !== 'object' ||
    data === null ||
    typeof (data as { login?: unknown }).login !== 'string' ||
    !(data as { login: string }).login.trim()
  ) {
    throw new Error('Invalid auth response')
  }
  return data as AuthMeResponse
}

export async function logoutAuth(): Promise<void> {
  await apiClient.post('/api/AuthLogout')
}

export function authLoginUrl(provider: AuthProviderId, redirect: string): string {
  return buildAuthLoginUrl(
    provider,
    redirect,
    effectiveApiBaseUrl(getSettingsSnapshot().apiUrl),
  )
}

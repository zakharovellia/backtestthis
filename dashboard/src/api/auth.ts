import type { AuthMeResponse, AuthProviderId } from '@/types/auth'
import { buildAuthLoginUrl } from '@/utils/auth'
import { getSettingsSnapshot } from '@/settings/settings'
import { apiClient, effectiveApiBaseUrl } from './client'

export { apiErrorMessage as authErrorMessage } from './client'

export async function fetchAuthMe(): Promise<AuthMeResponse> {
  const { data } = await apiClient.get<AuthMeResponse>('/api/AuthMe')
  return data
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

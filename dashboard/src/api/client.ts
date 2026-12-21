import axios from 'axios'
import { getSettingsSnapshot } from '@/settings/settings'

export const API_HEALTH_INTERVAL_MS = 30000

export const apiClient = axios.create({
  withCredentials: true,
  timeout: 30000,
})

apiClient.interceptors.request.use((config) => {
  config.baseURL = effectiveApiBaseUrl(getSettingsSnapshot().apiUrl)
  return config
})

export function effectiveApiBaseUrl(override: string): string {
  const raw = override || import.meta.env.VITE_API_URL || ''
  return raw.trim().replace(/\/+$/, '')
}

export async function pingHealth(): Promise<number> {
  const started = performance.now()
  const { data } = await apiClient.get<{ status?: unknown }>('/health', { timeout: 10000 })
  if (typeof data !== 'object' || data === null || data.status !== 'healthy') {
    throw new Error('Unexpected health response')
  }
  return Math.round(performance.now() - started)
}

export function apiErrorMessage(error: unknown): string {
  if (axios.isAxiosError(error)) {
    const detail = (error.response?.data as { detail?: unknown } | undefined)?.detail
    if (typeof detail === 'string' && detail.trim()) return detail
    if (error.response?.status) return `HTTP ${error.response.status}`
  }
  return error instanceof Error ? error.message : 'API error'
}

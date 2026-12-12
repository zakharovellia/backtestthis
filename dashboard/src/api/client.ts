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
  if (override) return override
  return import.meta.env.VITE_API_URL || ''
}

export async function pingHealth(): Promise<number> {
  const started = performance.now()
  await apiClient.get('/health', { timeout: 10000 })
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

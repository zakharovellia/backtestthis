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

export interface HealthSnapshot {
  latencyMs: number
  version: string | null
  runtimeVersion: string | null
}

interface HealthPayload {
  status?: unknown
  version?: unknown
  runtime?: { status?: unknown; version?: unknown } | null
}

export async function fetchHealth(): Promise<HealthSnapshot> {
  const started = performance.now()
  const { data } = await apiClient.get<HealthPayload>('/health', { timeout: 10000 })
  if (typeof data !== 'object' || data === null || data.status !== 'healthy') {
    throw new Error('Unexpected health response')
  }
  const version = typeof data.version === 'string' && data.version.trim() ? data.version.trim() : null
  const runtimeVersion =
    data.runtime && typeof data.runtime.version === 'string' && data.runtime.version.trim()
      ? data.runtime.version.trim()
      : null
  return {
    latencyMs: Math.round(performance.now() - started),
    version,
    runtimeVersion,
  }
}

export async function pingHealth(): Promise<number> {
  const snapshot = await fetchHealth()
  return snapshot.latencyMs
}

export function apiErrorMessage(error: unknown): string {
  if (axios.isAxiosError(error)) {
    const detail = (error.response?.data as { detail?: unknown } | undefined)?.detail
    if (typeof detail === 'string' && detail.trim()) return detail
    if (error.response?.status) return `HTTP ${error.response.status}`
  }
  return error instanceof Error ? error.message : 'API error'
}

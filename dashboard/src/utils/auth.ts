import type { AuthProviderId } from '../types/auth'

const PLACEHOLDER_ORIGIN = 'https://placeholder.invalid'
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/

export function safeRedirectPath(path: string): string {
  if (!path.startsWith('/') || path.startsWith('//')) return '/'
  if (path.includes('\\') || CONTROL_CHARS.test(path)) return '/'
  try {
    const resolved = new URL(path, PLACEHOLDER_ORIGIN)
    if (resolved.origin !== PLACEHOLDER_ORIGIN) return '/'
  } catch {
    return '/'
  }
  return path
}

export function buildAuthLoginUrl(
  provider: AuthProviderId,
  redirect: string,
  baseUrl = '',
): string {
  const normalizedBase = baseUrl.replace(/\/+$/, '')
  const params = new URLSearchParams({
    provider,
    redirect: safeRedirectPath(redirect),
  })
  return `${normalizedBase}/api/AuthLogin?${params.toString()}`
}

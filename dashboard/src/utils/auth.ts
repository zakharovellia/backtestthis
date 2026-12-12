import type { AuthProviderId } from '../types/auth'

export function safeRedirectPath(path: string): string {
  if (!path.startsWith('/') || path.startsWith('//')) return '/'
  if (path.includes('\\') || path.includes('\n') || path.includes('\r')) return '/'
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

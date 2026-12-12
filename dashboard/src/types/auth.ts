export type AuthProviderId = 'x' | 'google' | 'github'

export type AuthRole = 'admin' | 'trader' | 'researcher'

export type AuthState = 'loading' | 'authenticated' | 'unauthenticated' | 'denied' | 'error'

export interface AuthUser {
  id?: string
  login: string
  name: string
  avatar_url: string
  provider?: AuthProviderId
  role?: AuthRole
}

export type AuthMeResponse = AuthUser

export const AUTH_PROVIDERS: AuthProviderId[] = ['x', 'google', 'github']

export const AUTH_ROLES: AuthRole[] = ['admin', 'trader', 'researcher']

export function isAuthRole(value: unknown): value is AuthRole {
  return value === 'admin' || value === 'trader' || value === 'researcher'
}

/** Roles decide which sections the interface shows; unknown values fall back to researcher. */
export function roleOf(user: AuthUser | null | undefined): AuthRole {
  return isAuthRole(user?.role) ? user.role : 'researcher'
}

export function isAdminUser(user: AuthUser | null | undefined): boolean {
  return roleOf(user) === 'admin'
}

export function isResearcher(user: AuthUser | null | undefined): boolean {
  return roleOf(user) === 'researcher'
}

export function canUseLive(user: AuthUser | null | undefined): boolean {
  return roleOf(user) !== 'researcher'
}

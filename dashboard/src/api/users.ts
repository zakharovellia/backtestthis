import type { AuthRole } from '@/types/auth'
import { apiClient } from './client'

export interface UserView {
  id: string
  login: string
  name: string | null
  avatar_url: string | null
  provider: string
  role: AuthRole
  created_at: string
  last_login_at: string | null
}

export async function fetchUsers(): Promise<UserView[]> {
  const { data } = await apiClient.get<{ users?: unknown }>('/api/FetchUsers')
  return Array.isArray(data?.users) ? (data.users as UserView[]) : []
}

export async function updateUserRole(userId: string, role: AuthRole): Promise<UserView> {
  const { data } = await apiClient.put<UserView>('/api/UpdateUserRole', {
    user_id: userId,
    role,
  })
  return data
}
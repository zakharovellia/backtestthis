import { useCallback, useEffect, useState } from 'react'
import { apiErrorMessage } from '@/api/client'
import { fetchUsers, updateUserRole, type UserView } from '@/api/users'
import { useAuth } from '@/auth/AuthContext'
import { Avatar } from '@/components/Avatar'
import { RefreshIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { AUTH_ROLES, type AuthRole } from '@/types/auth'
import '@/styles/settings-sections.css'

function roleLabelKey(role: AuthRole): TranslationKey {
  return `users.role.${role}` as TranslationKey
}

export function UsersSection() {
  const { user } = useAuth()
  const { t, locale } = useI18n()
  const [users, setUsers] = useState<UserView[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    setError(null)
    try {
      setUsers(await fetchUsers())
    } catch (caught) {
      setError(apiErrorMessage(caught))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const dateFormat = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })

  const formatLastSeen = (iso: string | null | undefined): string => {
    if (!iso) return ''
    const date = new Date(iso)
    if (Number.isNaN(date.getTime())) return ''
    return ` · ${t('users.lastSeen', { date: dateFormat.format(date) })}`
  }

  const change = async (view: UserView, role: AuthRole) => {
    if (busy || view.role === role) return
    setBusy(view.id)
    try {
      const updated = await updateUserRole(view.id, role)
      setUsers((current) => current.map((item) => (item.id === updated.id ? updated : item)))
      toast({
        type: 'success',
        title: t('users.saved', { login: updated.login }),
        sub: t(roleLabelKey(updated.role)),
      })
    } catch (caught) {
      toast({ type: 'error', title: t('users.saveFail'), sub: apiErrorMessage(caught) })
    } finally {
      setBusy(null)
    }
  }

  if (loading) {
    return (
      <div className="group">
        <div className="row">
          <div className="t">
            <small>{t('users.loading')}</small>
          </div>
        </div>
      </div>
    )
  }

  if (error) {
    return (
      <div className="group">
        <div className="row">
          <div className="t">
            <b>{t('users.error')}</b>
            <small>{error}</small>
          </div>
          <div className="ctl">
            <button type="button" className="btn sm" onClick={() => void load()}>
              <RefreshIcon size={13} />
              {t('users.retry')}
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <>
      <div className="group">
        {users.length === 0 ? (
          <div className="row">
            <div className="t">
              <small>{t('users.empty')}</small>
            </div>
          </div>
        ) : (
          users.map((view) => {
            const self = view.id === user?.id
            return (
              <div className="row" key={view.id}>
                <Avatar
                  user={{
                    login: view.login,
                    name: view.name ?? view.login,
                    avatar_url: view.avatar_url ?? '',
                  }}
                  size={26}
                />
                <div className="t">
                  <b>{view.name || view.login}</b>
                  <small>
                    {view.login} · {view.provider}
                    {formatLastSeen(view.last_login_at)}
                    {self ? ` · ${t('users.you')}` : ''}
                  </small>
                </div>
                <div className="ctl">
                  <div className="set-seg" role="group" aria-label={t('users.roleLabel')}>
                    {AUTH_ROLES.map((role) => (
                      <button
                        key={role}
                        type="button"
                        className={role === view.role ? 'on' : undefined}
                        aria-pressed={role === view.role}
                        disabled={self || busy !== null}
                        title={self ? t('users.selfHint') : t(roleLabelKey(role))}
                        onClick={() => void change(view, role)}
                      >
                        {t(roleLabelKey(role))}
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            )
          })
        )}
      </div>
      <div className="g-note">{t('users.note')}</div>
    </>
  )
}
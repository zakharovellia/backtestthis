import type { AuthUser } from '@/types/auth'

interface AvatarProps {
  user: AuthUser
  size?: number
  className?: string
}

function initials(user: AuthUser): string {
  const source = (user.name || user.login || '?').trim()
  const words = source.split(/\s+/).filter(Boolean)
  if (words.length >= 2) return `${words[0][0]}${words[1][0]}`.toUpperCase()
  return source.slice(0, 2).toUpperCase()
}

export function Avatar({ user, size = 28, className }: AvatarProps) {
  const source = user.avatar_url?.trim()

  return (
    <span
      className={`avatar${className ? ` ${className}` : ''}`}
      style={{ width: size, height: size, fontSize: Math.max(9, Math.round(size * 0.34)) }}
      title={user.name || user.login}
    >
      {source ? (
        <img src={source} alt={user.name || user.login} referrerPolicy="no-referrer" />
      ) : (
        <span aria-hidden="true">{initials(user)}</span>
      )}
    </span>
  )
}

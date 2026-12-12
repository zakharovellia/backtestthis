export function exchangeIdOf(provider: string): 'finam' | 'hyperliquid' | null {
  return provider === 'finam' || provider === 'hyperliquid' ? provider : null
}

export type ProviderAvatarState = 'ok' | 'off' | 'wait' | 'err'

const STATE_CLASS: Record<ProviderAvatarState, string> = {
  ok: '',
  off: ' off',
  wait: ' wait',
  err: ' err',
}

export function ProviderAvatar({
  provider,
  ok,
  state,
}: {
  provider: string
  ok?: boolean | null
  state?: ProviderAvatarState
}) {
  const known = exchangeIdOf(provider)
  const marker = state
    ? STATE_CLASS[state]
    : ok === null || ok === undefined
      ? null
      : ok
        ? ''
        : ' off'
  return (
    <span className={`ex-ava${known ? ` ${known}` : ''}`} aria-hidden="true">
      {provider.slice(0, 1).toUpperCase()}
      {marker === null ? null : <i className={`st${marker}`} />}
    </span>
  )
}

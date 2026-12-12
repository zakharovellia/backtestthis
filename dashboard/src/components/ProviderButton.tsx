import type { AuthProviderId } from '@/types/auth'
import { ProviderIcon } from './Icons'

interface ProviderButtonProps {
  provider: AuthProviderId
  label: string
  onClick: () => void
}

export function ProviderButton({ provider, label, onClick }: ProviderButtonProps) {
  return (
    <button
      type="button"
      className="provider-button"
      data-provider={provider}
      onClick={onClick}
    >
      <span className="provider-button-icon">
        <ProviderIcon provider={provider} size={18} />
      </span>
      <span>{label}</span>
    </button>
  )
}

import brandWordmark from '@/assets/brand/backtestthis-text-white.svg'
import { LogoMark } from './Icons'

interface BrandProps {
  size?: number
}

export function Brand({ size = 34 }: BrandProps) {
  return (
    <div className="brand">
      <LogoMark size={size} />
      <div className="brand-text">
        <img className="brand-wordmark" src={brandWordmark} alt="BacktestThis" />
      </div>
    </div>
  )
}

import { Component, type ErrorInfo, type ReactNode } from 'react'
import { useI18n } from '@/i18n/I18nContext'

interface ErrorBoundaryProps {
  children: ReactNode
  resetKey?: string
  className?: string
}

interface ErrorBoundaryState {
  error: Error | null
  resetKey: string | undefined
}

function BlockError({ className, onRetry }: { className?: string; onRetry: () => void }) {
  const { t } = useI18n()
  return (
    <div className={`block-error${className ? ` ${className}` : ''}`} role="alert">
      <span>{t('error.block')}</span>
      <button type="button" className="btn" onClick={onRetry}>
        {t('error.retry')}
      </button>
    </div>
  )
}

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  constructor(props: ErrorBoundaryProps) {
    super(props)
    this.state = { error: null, resetKey: props.resetKey }
  }

  static getDerivedStateFromError(error: Error): Partial<ErrorBoundaryState> {
    return { error }
  }

  static getDerivedStateFromProps(
    props: ErrorBoundaryProps,
    state: ErrorBoundaryState,
  ): Partial<ErrorBoundaryState> | null {
    if (props.resetKey !== state.resetKey) return { error: null, resetKey: props.resetKey }
    return null
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    console.error(error, info.componentStack)
  }

  render(): ReactNode {
    if (this.state.error) {
      return (
        <BlockError
          className={this.props.className}
          onRetry={() => this.setState({ error: null })}
        />
      )
    }
    return this.props.children
  }
}

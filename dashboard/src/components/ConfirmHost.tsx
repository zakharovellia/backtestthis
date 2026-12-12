import { useEffect, useRef, useSyncExternalStore } from 'react'
import { createPortal } from 'react-dom'
import { TrashIcon } from './Icons'
import '@/styles/settings-misc.css'

export interface ConfirmOptions {
  title: string
  message: string
  ok: string
  cancel: string
  danger?: boolean
  icon?: 'trash' | 'warn'
}

interface ConfirmRequest {
  id: number
  options: ConfirmOptions
  resolve: (value: boolean) => void
}

let nextId = 1
let queue: ConfirmRequest[] = []
const listeners = new Set<() => void>()

function emit(): void {
  listeners.forEach((listener) => listener())
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function getSnapshot(): ConfirmRequest | null {
  return queue[0] ?? null
}

export function hasOpenOverlay(): boolean {
  return queue.length > 0
}

function settle(result: boolean): void {
  const current = queue[0]
  if (!current) return
  queue = queue.slice(1)
  emit()
  current.resolve(result)
}

export function confirmDialog(options: ConfirmOptions): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    queue = [...queue, { id: nextId++, options, resolve }]
    emit()
  })
}

function WarnSheetIcon({ size = 24 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.9"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M12 3.5L21.3 20H2.7L12 3.5z" />
      <path d="M12 9v5" />
      <circle cx="12" cy="17" r="0.8" fill="currentColor" stroke="none" />
    </svg>
  )
}

export function ConfirmHost() {
  const request = useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
  const okRef = useRef<HTMLButtonElement>(null)
  const restoreRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    if (!request) return
    restoreRef.current = document.activeElement as HTMLElement | null
    const timer = window.setTimeout(() => okRef.current?.focus(), 50)
    return () => {
      window.clearTimeout(timer)
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus()
    }
  }, [request?.id])

  useEffect(() => {
    if (!request) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      settle(false)
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [request?.id])

  if (!request) return null

  const { options } = request
  const danger = options.danger === true
  const titleId = `confirm-title-${request.id}`
  const messageId = `confirm-message-${request.id}`
  const accent = danger ? 'var(--red)' : 'var(--blue)'
  const tint = danger ? 'rgba(255, 69, 58, .16)' : 'rgba(10, 132, 255, .16)'

  return createPortal(
    <div
      className="backdrop in confirm-backdrop"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) settle(false)
      }}
    >
      <div
        className="sheet alert-sheet"
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={messageId}
      >
        <div className="alert">
          <div className="a-ico" style={{ background: tint, color: accent }}>
            {options.icon === 'trash' ? <TrashIcon size={24} /> : <WarnSheetIcon size={24} />}
          </div>
          <h3 id={titleId}>{options.title}</h3>
          <p id={messageId}>{options.message}</p>
          <div className="a-btns">
            <button type="button" className="btn" onClick={() => settle(false)}>
              {options.cancel}
            </button>
            <button
              type="button"
              ref={okRef}
              className={`btn ${danger ? 'danger-filled' : 'primary'}`}
              onClick={() => settle(true)}
            >
              {options.ok}
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
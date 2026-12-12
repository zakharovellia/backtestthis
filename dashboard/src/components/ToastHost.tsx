import { useSyncExternalStore, type ComponentType } from 'react'
import { createPortal } from 'react-dom'
import { CheckIcon, CloseIcon, InfoIcon } from './Icons'
import '@/styles/settings-misc.css'

export type ToastType = 'success' | 'error' | 'info' | 'warn'

export interface ToastOptions {
  type?: ToastType
  title: string
  sub?: string
}

interface ToastItem extends ToastOptions {
  id: number
  type: ToastType
  leaving: boolean
}

const AUTO_DISMISS_MS = 2600
const EXIT_MS = 300

let nextId = 1
let items: ToastItem[] = []
const listeners = new Set<() => void>()

function emit(): void {
  listeners.forEach((listener) => listener())
}

function remove(id: number): void {
  items = items.filter((item) => item.id !== id)
  emit()
}

function beginExit(id: number): void {
  let changed = false
  items = items.map((item) => {
    if (item.id !== id || item.leaving) return item
    changed = true
    return { ...item, leaving: true }
  })
  if (!changed) return
  emit()
  window.setTimeout(() => remove(id), EXIT_MS)
}

export function toast(options: ToastOptions): void {
  const item: ToastItem = {
    id: nextId++,
    type: options.type ?? 'success',
    title: options.title,
    sub: options.sub,
    leaving: false,
  }
  items = [...items, item]
  emit()
  window.setTimeout(() => beginExit(item.id), AUTO_DISMISS_MS)
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function getSnapshot(): ToastItem[] {
  return items
}

function WarnIcon({ size = 14 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M12 3.6L21.2 20H2.8L12 3.6z" />
      <path d="M12 9.2v5.1" />
      <circle cx="12" cy="17.2" r="0.7" fill="currentColor" stroke="none" />
    </svg>
  )
}

const ICONS: Record<ToastType, ComponentType<{ size?: number }>> = {
  success: ({ size }) => <CheckIcon size={size} strokeWidth={2.6} />,
  error: ({ size }) => <CloseIcon size={size} strokeWidth={2.6} />,
  info: ({ size }) => <InfoIcon size={size} strokeWidth={2.4} />,
  warn: ({ size }) => <WarnIcon size={size} />,
}

const COLORS: Record<ToastType, string> = {
  success: 'var(--green)',
  error: 'var(--red)',
  info: 'var(--blue)',
  warn: 'var(--orange)',
}

export function ToastHost() {
  const list = useSyncExternalStore(subscribe, getSnapshot, getSnapshot)

  return createPortal(
    <div className="toasts toast-host" aria-live="polite" aria-atomic="false">
      {list.map((item) => {
        const Icon = ICONS[item.type]
        return (
          <div className={`toast${item.leaving ? ' out' : ''}`} key={item.id}>
            <span className="t-ico" style={{ background: COLORS[item.type] }}>
              <Icon size={13} />
            </span>
            <span>
              {item.title}
              {item.sub ? <small>{item.sub}</small> : null}
            </span>
          </div>
        )
      })}
    </div>,
    document.body,
  )
}
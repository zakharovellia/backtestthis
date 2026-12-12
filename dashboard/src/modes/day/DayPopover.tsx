import { useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { useDismiss } from './useDismiss'

export type PopoverAlign = 'start' | 'center' | 'end'

interface DayPopoverProps {
  anchorRef: RefObject<HTMLElement | null>
  align: PopoverAlign
  onClose: () => void
  children: ReactNode
}

const VIEWPORT_GAP = 10

export function DayPopover({ anchorRef, align, onClose, children }: DayPopoverProps) {
  const panelRef = useRef<HTMLDivElement | null>(null)
  const [position, setPosition] = useState<{ top: number; left: number } | null>(null)
  const refs = useMemo(() => [anchorRef, panelRef], [anchorRef])
  useDismiss(refs, true, onClose)

  useLayoutEffect(() => {
    const update = () => {
      const anchor = anchorRef.current
      const panel = panelRef.current
      if (!anchor || !panel) return
      const rect = anchor.getBoundingClientRect()
      const width = panel.offsetWidth
      let left = rect.left
      if (align === 'center') left = rect.left + rect.width / 2 - width / 2
      if (align === 'end') left = rect.right - width
      left = Math.max(VIEWPORT_GAP, Math.min(left, window.innerWidth - width - VIEWPORT_GAP))
      setPosition({ top: rect.bottom + 8, left })
    }
    update()
    window.addEventListener('resize', update)
    window.addEventListener('scroll', update, true)
    return () => {
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', update, true)
    }
  }, [anchorRef, align])

  return createPortal(
    <div
      ref={panelRef}
      className="day-popover-layer"
      style={{ top: position?.top ?? -9999, left: position?.left ?? -9999 }}
    >
      {children}
    </div>,
    document.body,
  )
}

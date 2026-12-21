import { useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { useDismiss } from './useDismiss'

export type PopoverAlign = 'start' | 'center' | 'end'

export interface PopoverRect {
  top: number
  left: number
  right: number
  bottom: number
  width: number
  height: number
}

interface DayPopoverProps {
  anchorRef: RefObject<HTMLElement | null>
  fallbackRect?: PopoverRect | null
  align: PopoverAlign
  onClose: () => void
  children: ReactNode
}

const VIEWPORT_GAP = 10
const ANCHOR_GAP = 8

export function DayPopover({
  anchorRef,
  fallbackRect = null,
  align,
  onClose,
  children,
}: DayPopoverProps) {
  const panelRef = useRef<HTMLDivElement | null>(null)
  const [position, setPosition] = useState<{ top: number; left: number } | null>(null)
  const refs = useMemo(() => [anchorRef, panelRef], [anchorRef])
  useDismiss(refs, true, onClose)

  useLayoutEffect(() => {
    const update = () => {
      const anchor = anchorRef.current
      const panel = panelRef.current
      if (!panel) return
      const rect = anchor && anchor.isConnected ? anchor.getBoundingClientRect() : fallbackRect
      if (!rect) return
      const width = panel.offsetWidth
      const height = panel.offsetHeight
      let left = rect.left
      if (align === 'center') left = rect.left + rect.width / 2 - width / 2
      if (align === 'end') left = rect.right - width
      left = Math.max(VIEWPORT_GAP, Math.min(left, window.innerWidth - width - VIEWPORT_GAP))

      const maxTop = window.innerHeight - height - VIEWPORT_GAP
      let top = rect.bottom + ANCHOR_GAP
      if (top > maxTop) {
        const above = rect.top - height - ANCHOR_GAP
        top = above >= VIEWPORT_GAP ? above : Math.max(VIEWPORT_GAP, maxTop)
      }
      top = Math.max(VIEWPORT_GAP, Math.min(top, Math.max(VIEWPORT_GAP, maxTop)))

      setPosition((current) =>
        current && current.top === top && current.left === left ? current : { top, left },
      )
    }
    const handleScroll = (event: Event) => {
      const panel = panelRef.current
      if (panel && event.target instanceof Node && panel.contains(event.target)) return
      update()
    }
    update()
    window.addEventListener('resize', update)
    window.addEventListener('scroll', handleScroll, true)
    return () => {
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', handleScroll, true)
    }
  }, [anchorRef, fallbackRect, align])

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

// Toast is a page's passing message at the bottom of the screen: it takes
// no room from the page above it (a tablet has little), closes by «✕»,
// and a plain one goes by itself after a while; an error stays.

import { X } from '@phosphor-icons/react'
import { useEffect, useRef, type ReactNode } from 'react'
import './shell.css'

const AUTO_HIDE_MS = 12_000

export function Toasts({ children }: { children: ReactNode }) {
  return (
    <div className="ctl-toasts" aria-live="polite">
      {children}
    </div>
  )
}

export function Toast({ children, onClose, err = false }: { children: ReactNode; onClose: () => void; err?: boolean }) {
  // The page re-renders every second: the timer counts from the message,
  // not from the last render.
  const close = useRef(onClose)
  useEffect(() => {
    close.current = onClose
  })
  useEffect(() => {
    if (err) return
    const t = window.setTimeout(() => close.current(), AUTO_HIDE_MS)
    return () => window.clearTimeout(t)
  }, [err, children])
  return (
    <div className={'ctl-toast' + (err ? ' err' : '')} role={err ? 'alert' : 'status'}>
      <span className="ctl-toast-text">{children}</span>
      <button type="button" className="ctl-toast-close" aria-label="Закрити повідомлення" title="Закрити" onClick={onClose}>
        <X size={14} weight="bold" aria-hidden="true" />
      </button>
    </div>
  )
}

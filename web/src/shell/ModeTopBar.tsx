// ModeTopBar is the app-wide strip above the analytics dashboard, the
// «Керування» view and the service pages (station passport, import):
// the single object picker + mode switch. Edge status chips live in the
// row under the bar («Система», «Керування»); service pages keep them here.

import { CaretDown, CaretUp, Sparkle } from '@phosphor-icons/react'
import { useEffect, useRef, useState } from 'react'
import { useAccess } from '../auth/authContext'
import { UserMenu } from '../auth/UserMenu'
import { useChat, useChatTarget } from '../chat/chatContext'
import type { EdgeSiteStatus } from '../control/controlClient'
import { formatOrganizationLabel } from '../dashboard/config'
import { ThemeToggle } from '../theme/ThemeToggle'
import { EdgeStatusChips } from './EdgeStatusChips'
import { navigateView } from './navigation'
import { useEdgeSiteStatus } from './useEdgeSiteStatus'
import './shell.css'

// 'none' is for the service pages (station, import): no mode is
// highlighted, every button navigates.
export type ConsoleMode = 'analytics' | 'economics' | 'control' | 'none'

// TopBarMenuItem is an entry of the «Сервіс» dropdown — rare admin
// actions (imports, exports, passport, alert settings) that don't
// deserve a permanent button row.
export type TopBarMenuItem = {
  id: string
  label: string
  onSelect: () => void
}

type Props = {
  mode: ConsoleMode
  organizationID: string
  options: string[]
  onOrganizationChange: (next: string) => void
  // title renders a page name next to the logo. The mode pages skip it
  // (the active mode button already names the section) so the bar stays
  // one compact line; service pages pass it as their only heading.
  title?: string
  menu?: TopBarMenuItem[]
  // status lets the control page share its own poll; when omitted the
  // bar quietly polls the fleet itself.
  status?: EdgeSiteStatus | null
}

// The bar can be put away for the room it takes — on an operator's tablet
// most of all; the choice stays in this browser.
const HIDDEN_KEY = 'ctl.topbar.hidden'

function readHidden(): boolean {
  try {
    return window.localStorage.getItem(HIDDEN_KEY) === '1'
  } catch {
    return false
  }
}

const MODES: { mode: Exclude<ConsoleMode, 'none'>; view: 'dashboard' | 'economics' | 'control'; label: string }[] = [
  { mode: 'analytics', view: 'dashboard', label: 'Система' },
  { mode: 'economics', view: 'economics', label: 'Економіка' },
  { mode: 'control', view: 'control', label: 'Керування' },
]

export function ModeTopBar({
  mode,
  organizationID,
  options,
  onOrganizationChange,
  title,
  menu,
  status,
}: Props) {
  const [menuOpen, setMenuOpen] = useState(false)
  const [hidden, setHiddenState] = useState(readHidden)
  const setHidden = (v: boolean) => {
    setHiddenState(v)
    try {
      window.localStorage.setItem(HIDDEN_KEY, v ? '1' : '0')
    } catch {
      // a private window keeps the choice for the page only
    }
  }
  const menuRef = useRef<HTMLDivElement | null>(null)
  const access = useAccess()
  // Only the modes the user may open; with just one there is nothing to
  // switch to, so the switch is left out.
  const modes = MODES.filter((m) => access.canView(m.view))
  const chat = useChat()
  useChatTarget(mode, organizationID)

  useEffect(() => {
    if (!menuOpen) return
    // pointerdown, not mousedown: iOS Safari sends no mouse events for a
    // tap on a non-clickable area, so the menu would never close there.
    const onDown = (e: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) setMenuOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMenuOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [menuOpen])

  // Economics is about money, not live hardware. «Керування» and
  // «Система» render the chips in their own row under the bar.
  const chipsInBar = mode !== 'economics' && mode !== 'control' && mode !== 'analytics'
  const ownStatus = useEdgeSiteStatus(organizationID, status === undefined && chipsInBar)
  const st = status !== undefined ? status : ownStatus

  if (hidden) {
    return (
      <div className="ctl-topbar-wrap is-hidden">
        <button type="button" className="ctl-topbar-show" aria-label="Показати верхню панель" title="Показати верхню панель" onClick={() => setHidden(false)}>
          <CaretDown size={14} weight="bold" aria-hidden="true" />
          {organizationID ? formatOrganizationLabel(organizationID) : 'Панель'}
        </button>
      </div>
    )
  }

  return (
    // The wrapper is a CSS container: compaction steps in shell.css key
    // on the bar's real width (the page caps at 1400px, so viewport
    // media queries would lie on wide monitors).
    <div className="ctl-topbar-wrap">
    <div className="ctl-topbar">
      <div className="ctl-topbar-brand">
        <img
          src="/logo_agroprosperis.png"
          alt="Агропросперіс"
          className="ctl-topbar-logo"
        />
        {title && <h1>{title}</h1>}
      </div>

      <label className="ctl-topbar-object">
        <span className="ctl-topbar-label">Об'єкт</span>
        <select
          aria-label="Об'єкт"
          value={organizationID}
          onChange={(e) => onOrganizationChange(e.target.value)}
        >
          {options.map((id) => (
            <option key={id} value={id}>
              {formatOrganizationLabel(id)} · {id.toUpperCase()}
            </option>
          ))}
        </select>
      </label>

      {modes.length > 1 && (
      <div className="ctl-topbar-mode">
        <div className="ctl-mode-switch" role="tablist" aria-label="Режим інтерфейсу">
          {modes.map((m) => (
            <button
              key={m.mode}
              type="button"
              role="tab"
              aria-selected={mode === m.mode}
              className={mode === m.mode ? 'active' : ''}
              onClick={() => mode !== m.mode && navigateView(m.view)}
            >
              {m.label}
            </button>
          ))}
        </div>
      </div>
      )}

      <div className="ctl-topbar-end">
      {chipsInBar && <EdgeStatusChips status={st} mode={mode} />}

      {menu && menu.length > 0 && (
        <div className="ctl-topbar-menu" ref={menuRef}>
          <button
            type="button"
            className="ctl-topbar-menu-btn"
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            aria-label="Сервіс"
            onClick={() => setMenuOpen((v) => !v)}
          >
            <svg
              aria-hidden="true"
              width="14"
              height="14"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            >
              <circle cx="12" cy="12" r="3" />
              <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
            </svg>
            <span className="ctl-topbar-menu-label">Сервіс</span>
            <svg
              className="ctl-topbar-menu-caret"
              aria-hidden="true"
              width="10"
              height="10"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.5"
              strokeLinecap="round"
              strokeLinejoin="round"
            >
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
          {menuOpen && (
            <div className="ctl-topbar-menu-list" role="menu">
              {menu.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false)
                    item.onSelect()
                  }}
                >
                  {item.label}
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      {chat?.available && organizationID && (
        <button
          type="button"
          className="ctl-topbar-menu-btn chat-toggle"
          aria-pressed={chat.open}
          title="ШІ-асистент"
          onClick={chat.toggle}
        >
          <Sparkle size={16} weight="fill" aria-hidden="true" />
          <span>ШІ-асистент</span>
        </button>
      )}

      <UserMenu />
      <ThemeToggle />
      <button type="button" className="ctl-topbar-menu-btn ctl-topbar-hide" aria-label="Сховати верхню панель" title="Сховати верхню панель" onClick={() => setHidden(true)}>
        <CaretUp size={14} weight="bold" aria-hidden="true" />
        <span className="ctl-topbar-menu-label">Сховати</span>
      </button>
      </div>
    </div>
    </div>
  )
}

import { UserCircle } from '@phosphor-icons/react'
import { useEffect, useRef, useState } from 'react'
import { setMotionSetting, useMotionSetting } from '../dispatch/energyMotion'
import { navigateView } from '../shell/navigation'
import { ThemeToggle } from '../theme/ThemeToggle'
import { useAuth } from './authContext'
import { PasswordDialog } from './PasswordDialog'
import { PhoneDialog } from './PhoneDialog'
import './auth.css'

// UserMenu is the signed-in user's dropdown in the top bar: who is
// signed in, user management for administrators of every organization,
// password change and sign-out. Renders nothing outside the signed-in app.
export function UserMenu() {
  const auth = useAuth()
  const [open, setOpen] = useState(false)
  const [passwordOpen, setPasswordOpen] = useState(false)
  const [phoneOpen, setPhoneOpen] = useState(false)
  const [signingOut, setSigningOut] = useState(false)
  const ref = useRef<HTMLDivElement | null>(null)
  const motion = useMotionSetting()

  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (!auth) return null
  const { me, logout } = auth
  const display = me.user.name || me.user.email

  return (
    <div className="ctl-topbar-menu" ref={ref}>
      <button
        type="button"
        className="ctl-topbar-menu-btn auth-user-btn"
        aria-haspopup="menu"
        aria-expanded={open}
        title={me.user.email}
        onClick={() => setOpen((v) => !v)}
      >
        <UserCircle size={16} aria-hidden="true" />
        <span>{display}</span>
      </button>
      {open && (
        <div className="ctl-topbar-menu-list" role="menu">
          <div className="auth-user-head">
            <strong>{display}</strong>
            {me.user.name ? me.user.email : null}
          </div>
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('users')
              }}
            >
              Користувачі
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('ai')
              }}
            >
              ШІ-асистент
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('pvplan')
              }}
            >
              Прогноз СЕС
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('fx')
              }}
            >
              Курси валют ERP
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('crm')
              }}
            >
              Звіти відключень у CRM
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('stand')
              }}
            >
              Стенд блоку «Без мережі»
            </button>
          )}
          {me.global_admin && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                navigateView('telegram')
              }}
            >
              Telegram-бот
            </button>
          )}
          <div className="auth-user-theme">
            <span>Тема</span>
            <ThemeToggle />
          </div>
          {/* ems_offgrid_block_ui.md §6, §13 п.33: the energy's motion on the scheme is the user's to stop. */}
          <label className="auth-user-theme">
            <span>Рух на схемі</span>
            <input type="checkbox" checked={motion} onChange={(e) => setMotionSetting(e.target.checked)} />
          </label>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpen(false)
              setPasswordOpen(true)
            }}
          >
            Змінити пароль
          </button>
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpen(false)
              setPhoneOpen(true)
            }}
          >
            Телефон
          </button>
          <button
            type="button"
            role="menuitem"
            disabled={signingOut}
            onClick={() => {
              setSigningOut(true)
              void logout()
            }}
          >
            Вийти
          </button>
        </div>
      )}
      {passwordOpen && <PasswordDialog onClose={() => setPasswordOpen(false)} />}
      {phoneOpen && <PhoneDialog onClose={() => setPhoneOpen(false)} />}
    </div>
  )
}

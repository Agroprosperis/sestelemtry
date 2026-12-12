import { useEffect, useState, type FormEvent } from 'react'
import { fetchPhone, savePhone, type UserPhone } from './authClient'
import './auth.css'

// PhoneDialog is the user menu's «Телефон» modal: the number the
// Telegram bot lets this user in by. Setting it needs the current
// password; clearing it does not. Changing or clearing the number
// drops the Telegram link.
export function PhoneDialog({ onClose }: { onClose: () => void }) {
  const [stored, setStored] = useState<UserPhone | null>(null)
  const [phone, setPhone] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  useEffect(() => {
    const ac = new AbortController()
    fetchPhone(ac.signal)
      .then((p) => {
        setStored(p)
        setPhone(p.phone)
      })
      .catch((e: unknown) => {
        if (e instanceof DOMException && e.name === 'AbortError') return
        setError(e instanceof Error ? e.message : 'Не вдалося завантажити номер телефону')
      })
    return () => ac.abort()
  }, [])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) onClose()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [busy, onClose])

  const trimmed = phone.trim()
  const changed = stored !== null && trimmed !== stored.phone
  const clearing = changed && trimmed === ''

  const run = async (next: string) => {
    setBusy(true)
    setError(null)
    setNotice(null)
    try {
      const saved = await savePhone(next, next === '' ? '' : password)
      setStored(saved)
      setPhone(saved.phone)
      setPassword('')
      setNotice(saved.phone ? 'Номер збережено.' : 'Номер стерто.')
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Не вдалося зберегти номер телефону')
    } finally {
      setBusy(false)
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (changed) void run(trimmed)
  }

  return (
    <div className="auth-modal-overlay" role="presentation" onClick={() => !busy && onClose()}>
      <form
        className="auth-card"
        role="dialog"
        aria-modal
        aria-label="Телефон"
        onClick={(e) => e.stopPropagation()}
        onSubmit={submit}
      >
        <h1>Телефон</h1>
        <p>
          Номер, за яким Telegram-бот впізнає вас. Після зміни чи стирання номера привʼязку до Telegram буде
          скинуто, і бот попросить контакт знову.
        </p>
        <label className="auth-field">
          <span>Номер телефону</span>
          <input
            type="tel"
            autoComplete="tel"
            placeholder="+380501234567"
            autoFocus
            disabled={stored === null}
            value={phone}
            onChange={(e) => {
              setPhone(e.target.value)
              setNotice(null)
            }}
          />
        </label>
        {stored ? (
          <p role="status">
            {stored.phone
              ? stored.telegram_linked
                ? 'Telegram привʼязано.'
                : 'Telegram ще не привʼязано: надішліть боту свій контакт.'
              : 'Номер не вказано.'}
          </p>
        ) : null}
        {changed && !clearing ? (
          <label className="auth-field">
            <span>Поточний пароль</span>
            <input
              type="password"
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
        ) : null}
        {error && (
          <div className="auth-error" role="alert">
            {error}
          </div>
        )}
        {notice && (
          <div className="auth-ok" role="status">
            {notice}
          </div>
        )}
        <div className="auth-actions">
          <button type="button" className="auth-secondary" onClick={onClose} disabled={busy}>
            Закрити
          </button>
          <button type="submit" className="auth-primary" disabled={busy || !changed}>
            {busy ? 'Збереження…' : clearing ? 'Стерти номер' : 'Зберегти'}
          </button>
        </div>
      </form>
    </div>
  )
}

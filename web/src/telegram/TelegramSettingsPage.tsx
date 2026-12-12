import { useEffect, useMemo, useState } from 'react'
import '../alerts/alerts.css'
import { useOrganizationParam } from '../dashboard/hooks/useOrganizationParam'
import { ModeTopBar } from '../shell/ModeTopBar'
import { fetchUsers, type UserAccount } from '../users/usersClient'
import '../users/users.css'
import {
  fetchTelegramSettings,
  saveTelegramSettings,
  type TelegramSettings,
  type TelegramSettingsInput,
} from './telegramClient'

const errorText = (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback)

type Form = { enabled: boolean; allow_user_ids: number[] }

function sameSettings(a: Form, b: Form): boolean {
  if (a.enabled !== b.enabled || a.allow_user_ids.length !== b.allow_user_ids.length) return false
  const ids = new Set(a.allow_user_ids)
  return b.allow_user_ids.every((id) => ids.has(id))
}

// TelegramSettingsPage is where an administrator of every organization
// switches the Telegram bot on and, for a pilot, limits it to chosen
// users. An empty list lets in everyone who has a phone number. The
// bot service picks a change up within half a minute.
export function TelegramSettingsPage() {
  const { organizationID, options, change } = useOrganizationParam('service')
  const [stored, setStored] = useState<TelegramSettings | null>(null)
  const [form, setForm] = useState<Form | null>(null)
  const [token, setToken] = useState('')
  const [users, setUsers] = useState<UserAccount[]>([])
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [search, setSearch] = useState('')

  useEffect(() => {
    const ac = new AbortController()
    fetchTelegramSettings(ac.signal)
      .then((s) => {
        setStored(s)
        setForm({ enabled: s.enabled, allow_user_ids: s.allow_user_ids })
      })
      .catch((e: unknown) => {
        if (e instanceof DOMException && e.name === 'AbortError') return
        setError(errorText(e, 'Не вдалося завантажити налаштування'))
      })
    // The list is a convenience: without it the pilot ids stay editable
    // as numbers.
    fetchUsers(ac.signal)
      .then(setUsers)
      .catch(() => undefined)
    return () => ac.abort()
  }, [])

  const known = useMemo(() => new Set(users.map((u) => u.id)), [users])
  const visible = useMemo(() => {
    const q = search.trim().toLocaleLowerCase('uk')
    return users
      .filter((u) => !q || u.name.toLocaleLowerCase('uk').includes(q) || u.email.toLocaleLowerCase('uk').includes(q))
      .sort((a, b) => (a.name || a.email).localeCompare(b.name || b.email, 'uk'))
  }, [users, search])

  const typedToken = token.trim() !== ''
  const dirty = (!!stored && !!form && !sameSettings(form, stored)) || typedToken
  const hasToken = !!stored?.bot_token_configured || typedToken

  const update = (patch: Partial<Form>) => {
    setForm((f) => (f ? { ...f, ...patch } : f))
    setSaved(false)
  }

  const toggleUser = (id: number, on: boolean) => {
    if (!form) return
    const rest = form.allow_user_ids.filter((x) => x !== id)
    update({ allow_user_ids: on ? [...rest, id].sort((a, b) => a - b) : rest })
  }

  const send = async (input: TelegramSettingsInput) => {
    setSaving(true)
    setError(null)
    try {
      const next = await saveTelegramSettings(input)
      setStored(next)
      setForm({ enabled: next.enabled, allow_user_ids: next.allow_user_ids })
      setToken('')
      setSaved(true)
    } catch (e: unknown) {
      setError(errorText(e, 'Не вдалося зберегти налаштування'))
    } finally {
      setSaving(false)
    }
  }

  // The token goes only when typed: otherwise the stored one is kept.
  const save = () => {
    if (form) void send({ ...form, ...(typedToken ? { bot_token: token.trim() } : {}) })
  }

  // Removing the token also switches the bot off: the API refuses a
  // bot that is on without one.
  const removeToken = () => {
    if (stored) void send({ enabled: false, allow_user_ids: stored.allow_user_ids, bot_token: '' })
  }

  const allowed = new Set(form?.allow_user_ids ?? [])
  // Ids on the list that no account carries (a deleted user): shown so they can be dropped.
  const orphans = (form?.allow_user_ids ?? []).filter((id) => users.length > 0 && !known.has(id))

  return (
    <main className="alerts-page">
      <ModeTopBar
        mode="none"
        organizationID={organizationID}
        options={options}
        onOrganizationChange={change}
        title="Telegram-бот"
      />

      <p className="alerts-subtitle">
        Бот впізнає користувача за номером телефону, який той вказав у меню «Телефон», і за контактом, який надіслав
        у Telegram. Налаштування спільні для всіх обʼєктів; сервіс бота підхоплює зміну за пів хвилини, без
        перезапуску.
      </p>

      {error ? <div className="alerts-banner alerts-banner-error">{error}</div> : null}
      {!form && !error ? <p className="alerts-muted">Завантаження…</p> : null}

      {form ? (
        <>
          <section className="alerts-card">
            <span className="alerts-card-accent" />
            <div className="alerts-card-head">
              <h2 className="alerts-section-title">Бот</h2>
              <label className="alerts-switch">
                <input
                  type="checkbox"
                  checked={form.enabled}
                  disabled={!hasToken}
                  onChange={(e) => update({ enabled: e.target.checked })}
                />
                <span>Увімкнено</span>
              </label>
            </div>
            <div className="alerts-grid">
              <label className="alerts-field alerts-field-wide">
                <span>Токен бота</span>
                <input
                  type="password"
                  className="alerts-input"
                  autoComplete="off"
                  value={token}
                  placeholder={stored?.bot_token_configured ? '••••••••' : '123456:ABC…'}
                  onChange={(e) => {
                    setToken(e.target.value)
                    setSaved(false)
                  }}
                />
              </label>
            </div>
            <p className="alerts-section-sub">
              {stored?.bot_token_configured
                ? `Токен збережено, бот @${stored.bot_username}. Щоб замінити його, введіть новий.`
                : 'Токен не задано. Його видає @BotFather; перед збереженням він перевіряється в Telegram.'}
            </p>
            {stored?.bot_token_configured ? (
              <div className="alerts-actions">
                <button type="button" className="alerts-secondary" disabled={saving} onClick={removeToken}>
                  Прибрати токен
                </button>
              </div>
            ) : null}
            <p className="alerts-section-sub">
              Вимкнений бот нікому не відповідає. Без токена його не можна ввімкнути.
            </p>
          </section>

          <section className="alerts-card">
            <span className="alerts-card-accent alerts-card-accent-violet" />
            <div className="alerts-card-head">
              <h2 className="alerts-section-title">
                Пілотна група
                <span className="users-count">{form.allow_user_ids.length}</span>
              </h2>
              {users.length > 0 ? (
                <input
                  type="search"
                  className="alerts-input users-search"
                  placeholder="Пошук за прізвищем або email…"
                  aria-label="Пошук користувача"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
              ) : null}
            </div>
            <p className="alerts-section-sub">
              {form.allow_user_ids.length === 0
                ? 'Список порожній: бот відкритий для всіх, хто вказав номер телефону.'
                : 'Бот відкритий лише для позначених користувачів. Щоб відкрити його всім, зніміть усі позначки.'}
            </p>
            <div className="alerts-table-scroll">
              <table className="alerts-orgs users-table">
                <thead>
                  <tr>
                    <th />
                    <th>Користувач</th>
                    <th>Телефон</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((u) => (
                    <tr key={u.id}>
                      <td>
                        <input
                          type="checkbox"
                          aria-label={`У пілотній групі: ${u.name || u.email}`}
                          checked={allowed.has(u.id)}
                          onChange={(e) => toggleUser(u.id, e.target.checked)}
                        />
                      </td>
                      <td>
                        <span className="alerts-org-name">{u.name || u.email}</span>
                        {u.name ? <span className="alerts-org-id">{u.email}</span> : null}
                      </td>
                      <td className="users-phone">
                        {u.phone ? (
                          <>
                            <span>{u.phone}</span>
                            <span className={u.telegram_linked ? 'users-status-ok' : 'users-muted'}>
                              {u.telegram_linked ? 'Telegram привʼязано' : 'Telegram не привʼязано'}
                            </span>
                          </>
                        ) : (
                          <span className="users-muted">номер не вказано</span>
                        )}
                      </td>
                    </tr>
                  ))}
                  {orphans.map((id) => (
                    <tr key={`orphan-${id}`}>
                      <td>
                        <input
                          type="checkbox"
                          aria-label={`У пілотній групі: невідомий користувач ${id}`}
                          checked
                          onChange={() => toggleUser(id, false)}
                        />
                      </td>
                      <td colSpan={2}>
                        <span className="users-muted">невідомий користувач №{id}</span>
                      </td>
                    </tr>
                  ))}
                  {visible.length === 0 && orphans.length === 0 ? (
                    <tr>
                      <td colSpan={3}>
                        <span className="alerts-muted">Нікого не знайдено.</span>
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          </section>

          <div className="alerts-actions">
            {dirty ? <span className="alerts-dirty-note">Є незбережені зміни.</span> : null}
            <button type="button" className="alerts-save" disabled={saving || !dirty} onClick={save}>
              {saving ? 'Збереження…' : 'Зберегти'}
            </button>
            {!dirty && saved ? <span className="alerts-saved-note">Збережено</span> : null}
          </div>
        </>
      ) : null}
    </main>
  )
}

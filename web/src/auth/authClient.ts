import { apiError, apiRequest, withBase } from '../api'
import type { AuthMe } from './permissions'

// fetchMe returns the signed-in user, or null without a session. It uses
// apiRequest, not apiFetch: a 401 here is an answer, not an expiry.
export async function fetchMe(signal?: AbortSignal): Promise<AuthMe | null> {
  const res = await apiRequest(withBase('/api/v1/auth/me'), { signal })
  if (res.status === 401) return null
  if (!res.ok) throw await apiError(res, 'auth/me request failed')
  return (await res.json()) as AuthMe
}

export async function login(email: string, password: string): Promise<AuthMe> {
  const res = await apiRequest(withBase('/api/v1/auth/login'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password }),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося увійти')
  return (await res.json()) as AuthMe
}

export async function logout(): Promise<void> {
  const res = await apiRequest(withBase('/api/v1/auth/logout'), { method: 'POST' })
  if (!res.ok) throw await apiError(res, 'logout failed')
}

export async function changePassword(currentPassword: string, newPassword: string): Promise<void> {
  const res = await apiRequest(withBase('/api/v1/auth/password'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося змінити пароль')
}

// UserPhone is the signed-in user's number for the Telegram bot
// (/api/v1/auth/phone): E.164 or empty, and whether a Telegram account
// has shared it with the bot.
export type UserPhone = { phone: string; telegram_linked: boolean }

export async function fetchPhone(signal?: AbortSignal): Promise<UserPhone> {
  const res = await apiRequest(withBase('/api/v1/auth/phone'), { signal })
  if (!res.ok) throw await apiError(res, 'Не вдалося завантажити номер телефону')
  return (await res.json()) as UserPhone
}

// savePhone sets the number (the API wants the current password then) or
// clears it with an empty phone. Errors carry the API's Ukrainian text:
// 400 a malformed number, 403 a wrong password, 409 a number that can't
// be used, 429 too many changes.
export async function savePhone(phone: string, currentPassword: string): Promise<UserPhone> {
  const res = await apiRequest(withBase('/api/v1/auth/phone'), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ phone, current_password: currentPassword }),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося зберегти номер телефону')
  return (await res.json()) as UserPhone
}

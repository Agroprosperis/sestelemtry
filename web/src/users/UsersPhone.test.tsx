import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthContext } from '../auth/authContext'
import { accessFor, type AuthMe } from '../auth/permissions'
import { UsersPage } from './UsersPage'

const root: AuthMe = {
  user: { id: 1, email: 'root@example.com', name: 'Root' },
  global_admin: true,
  must_change_password: false,
  grants: [{ role: 'admin', organization_id: null }],
  organizations: [{ id: 'ze', name: 'ZE', permissions: ['analytics.day', 'service'] }],
}

const base = {
  disabled: false,
  auth_provider: 'local',
  must_change_password: false,
  grants: [],
  last_seen_at: null,
  created_at: '2026-09-01T00:00:00Z',
}

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })

describe('UsersPage phone column', () => {
  let puts: { url: string; body: unknown }[]

  beforeEach(() => {
    puts = []
    vi.stubGlobal(
      'fetch',
      vi.fn<typeof fetch>(async (input, init) => {
        const url = String(input)
        if (url.includes('/api/v1/users') && init?.method === 'PUT') {
          puts.push({ url, body: JSON.parse(String(init.body)) })
          return json({ ...base, id: 2, email: 'a@example.com', name: 'Анна', phone: '', telegram_linked: false })
        }
        if (url.includes('/api/v1/users')) {
          return json({
            users: [
              { ...base, id: 2, email: 'a@example.com', name: 'Анна', phone: '+380501234567', telegram_linked: true },
              { ...base, id: 3, email: 'b@example.com', name: 'Борис', phone: '', telegram_linked: false },
            ],
          })
        }
        return json({ sites: [] })
      }),
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  it('shows the number and Telegram link and clears the number after a confirmation', async () => {
    render(
      <AuthContext.Provider value={{ me: root, access: accessFor(root), logout: vi.fn(async () => {}) }}>
        <UsersPage />
      </AuthContext.Provider>,
    )
    expect(await screen.findByText('+380501234567')).toBeTruthy()
    expect(screen.getByText('Telegram привʼязано')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Стерти номер Анна' }))
    expect(puts).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: 'Так, стерти' }))

    await waitFor(() => expect(puts).toHaveLength(1))
    expect(new URL(puts[0].url).searchParams.get('user_id')).toBe('2')
    expect(puts[0].body).toEqual({ phone: '' })
    await waitFor(() => expect(screen.queryByText('+380501234567')).toBeNull())
  })
})

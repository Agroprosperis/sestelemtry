import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TelegramSettingsPage } from './TelegramSettingsPage'

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })

const user = {
  disabled: false,
  auth_provider: 'local',
  must_change_password: false,
  grants: [],
  last_seen_at: null,
  created_at: '2026-09-01T00:00:00Z',
}

describe('TelegramSettingsPage', () => {
  let puts: unknown[]

  beforeEach(() => {
    puts = []
    vi.stubGlobal(
      'fetch',
      vi.fn<typeof fetch>(async (input, init) => {
        const url = String(input)
        if (url.includes('/api/v1/telegram-settings')) {
          if (init?.method === 'PUT') {
            const body = JSON.parse(String(init.body))
            puts.push(body)
            return json(body)
          }
          return json({ enabled: false, allow_user_ids: [] })
        }
        if (url.includes('/api/v1/users')) {
          return json({
            users: [
              { ...user, id: 2, email: 'a@example.com', name: 'Анна', phone: '+380501234567', telegram_linked: true },
              { ...user, id: 3, email: 'b@example.com', name: 'Борис' },
            ],
          })
        }
        return json({})
      }),
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  it('saves the switch and the pilot list', async () => {
    render(<TelegramSettingsPage />)
    const save = await screen.findByRole('button', { name: 'Зберегти' })
    expect((save as HTMLButtonElement).disabled).toBe(true)

    fireEvent.click(screen.getByRole('checkbox', { name: 'Бот відповідає користувачам' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'У пілотній групі: Анна' }))
    fireEvent.click(save)

    await waitFor(() => expect(puts).toEqual([{ enabled: true, allow_user_ids: [2] }]))
    expect(await screen.findByText('Збережено')).toBeTruthy()
  })
})

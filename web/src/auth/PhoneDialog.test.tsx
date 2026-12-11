import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PhoneDialog } from './PhoneDialog'

type Put = { phone: string; current_password: string }

describe('PhoneDialog', () => {
  let puts: Put[]
  let refusal: Response | null

  beforeEach(() => {
    puts = []
    refusal = null
    vi.stubGlobal(
      'fetch',
      vi.fn<typeof fetch>(async (_input, init) => {
        if (init?.method === 'PUT') {
          puts.push(JSON.parse(String(init.body)) as Put)
          if (refusal) return refusal
          const phone = puts[puts.length - 1].phone
          return new Response(JSON.stringify({ phone, telegram_linked: false }), { status: 200 })
        }
        return new Response(JSON.stringify({ phone: '+380501234567', telegram_linked: true }), { status: 200 })
      }),
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  it('asks for the password to set a number and shows the API refusal', async () => {
    refusal = new Response('поточний пароль невірний', { status: 403 })
    render(<PhoneDialog onClose={() => {}} />)
    const input = await screen.findByDisplayValue('+380501234567')
    expect(screen.getByText('Telegram привʼязано.')).toBeTruthy()

    fireEvent.change(input, { target: { value: '0671112233' } })
    fireEvent.change(screen.getByLabelText('Поточний пароль'), { target: { value: 'wrong' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))

    expect((await screen.findByRole('alert')).textContent).toBe('поточний пароль невірний')
    expect(puts).toEqual([{ phone: '0671112233', current_password: 'wrong' }])
  })

  it('clears the number without a password', async () => {
    render(<PhoneDialog onClose={() => {}} />)
    fireEvent.change(await screen.findByDisplayValue('+380501234567'), { target: { value: '' } })
    expect(screen.queryByLabelText('Поточний пароль')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Стерти номер' }))

    await waitFor(() => expect(puts).toEqual([{ phone: '', current_password: '' }]))
    expect(await screen.findByText('Номер стерто.')).toBeTruthy()
  })
})

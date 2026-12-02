import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ForensicsExport } from './JournalTab'

// ems_blackbox_offline_buffer.md §9.1: the interval to the minute, up to
// 24 h, one link to the file.
describe('ForensicsExport', () => {
  it('links the file of the interval picked', () => {
    render(<ForensicsExport site="ze" />)
    const [from, to] = screen.getAllByDisplayValue(/T/) as HTMLInputElement[]
    fireEvent.change(from, { target: { value: '2026-12-01T13:56' } })
    fireEvent.change(to, { target: { value: '2026-12-01T14:06' } })
    const link = screen.getByRole('link', { name: 'Вивантажити' })
    const url = new URL(link.getAttribute('href') ?? '')
    expect(url.pathname).toBe('/api/v1/edge/forensics')
    expect(url.searchParams.get('site_id')).toBe('ze')
    expect(url.searchParams.get('from')).toBe('2026-12-01T13:56')
    expect(url.searchParams.get('to')).toBe('2026-12-01T14:06')
    expect(url.searchParams.get('tz')).toBe('Europe/Kyiv')
  })

  it('refuses an interval over 24 h or backwards', () => {
    render(<ForensicsExport site="ze" />)
    const [from, to] = screen.getAllByDisplayValue(/T/) as HTMLInputElement[]
    fireEvent.change(from, { target: { value: '2026-12-01T00:00' } })
    fireEvent.change(to, { target: { value: '2026-12-02T00:01' } })
    expect(screen.getByRole('alert')).toHaveTextContent('Не довше 24 годин.')
    fireEvent.change(to, { target: { value: '2026-11-30T23:00' } })
    expect(screen.getByRole('alert')).toHaveTextContent('Кінець має бути пізніше за початок.')
    expect(screen.queryByRole('link', { name: 'Вивантажити' })).toBeNull()
  })
})

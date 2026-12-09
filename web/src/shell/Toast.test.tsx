import { act, fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Toast, Toasts } from './Toast'

describe('Toast', () => {
  // A plain message goes by itself, whatever re-renders the page meanwhile;
  // an error stays until closed.
  it('closes by «✕», a plain one by itself after 12 s', () => {
    vi.useFakeTimers()
    const plain = vi.fn()
    const err = vi.fn()
    const view = (tick: number) => (
      <Toasts>
        <Toast onClose={() => plain(tick)}>Відновлено незбережену чернетку з цього браузера.</Toast>
        <Toast err onClose={err}>
          Немає звʼязку
        </Toast>
      </Toasts>
    )
    const { rerender } = render(view(0))
    act(() => vi.advanceTimersByTime(6_000))
    rerender(view(1))
    act(() => vi.advanceTimersByTime(6_100))
    expect(plain).toHaveBeenCalledTimes(1)
    expect(err).not.toHaveBeenCalled()
    fireEvent.click(screen.getAllByRole('button', { name: 'Закрити повідомлення' })[1])
    expect(err).toHaveBeenCalledTimes(1)
    vi.useRealTimers()
  })
})

import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppliedBar } from './AppliedBar'
import type { DeskState } from './dispatchClient'

const state = (version: number) =>
  ({
    site_id: 'ze',
    timezone: 'Europe/Kyiv',
    now: '2026-12-02T18:00:00Z',
    start_hour: '2026-12-02T18:00:00Z',
    applied: { version, confirmed_at: version ? '2026-12-02T17:00:00Z' : null, confirmed_by: 'оператор', model: { loads: [], commands: [], cfg: {} } },
    result: { known_hours: 24, hours: [], issues: [] },
  }) as unknown as DeskState

const clock = { nowHour: 20, midnight: 4 }

describe('AppliedBar', () => {
  // ems_plan_block_client.md §12 п.9: one AUTO, no mode name of its own;
  // §3 row 15: who saved the load and when, in the unfolded bar.
  it('one AUTO, and who saved the load', () => {
    render(<AppliedBar state={state(3)} status={null} clock={clock} loadNote="споживання збережено 14:32 · О. Петренко" />)
    const bar = screen.getByLabelText('План на контролері')
    expect(bar.querySelector('summary')).toHaveTextContent('версія 3')
    expect(screen.queryByText(/Auto з відключеннями/)).toBeNull()
    expect(within(bar).getByText('споживання збережено 14:32 · О. Петренко')).toBeInTheDocument()
  })

  it('plain AUTO without the mode', () => {
    render(<AppliedBar state={state(0)} status={null} clock={clock} />)
    expect(screen.getByText('підтверджених версій немає: AUTO за замовчуванням')).toBeInTheDocument()
    expect(screen.queryByText(/Auto з відключеннями/)).toBeNull()
  })
})

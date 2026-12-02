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
  // ems_planner_offgrid.md §2.10: the site's AUTO is «Auto з відключеннями».
  it('names the mode the site plans in', () => {
    const { unmount } = render(<AppliedBar state={state(0)} status={null} clock={clock} autoOutages />)
    const bar = screen.getByLabelText('План на контролері')
    expect(within(bar).getAllByText('Auto з відключеннями').length).toBeGreaterThan(0)
    expect(within(bar).getByText('підтверджених версій немає: Auto з відключеннями за замовчуванням')).toBeInTheDocument()
    unmount()

    render(<AppliedBar state={state(3)} status={null} clock={clock} autoOutages />)
    const summary = screen.getByLabelText('План на контролері').querySelector('summary')
    expect(summary).toHaveTextContent('версія 3')
    expect(summary).toHaveTextContent('Auto з відключеннями')
  })

  it('plain AUTO without the mode', () => {
    render(<AppliedBar state={state(0)} status={null} clock={clock} />)
    expect(screen.getByText('підтверджених версій немає: AUTO за замовчуванням')).toBeInTheDocument()
    expect(screen.queryByText(/Auto з відключеннями/)).toBeNull()
  })
})

import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { EdgeSiteSettings } from './controlClient'
import { SettingsTab } from './SettingsTab'

const saved: EdgeSiteSettings[] = []
let loaded: Record<string, unknown> = {}

vi.mock('./controlClient', async (orig) => ({
  ...(await orig<typeof import('./controlClient')>()),
  fetchEdgeSettings: vi.fn(async () => ({ site_id: 'ze', saved: true, settings: loaded })),
  saveEdgeSettings: vi.fn(async (_site: string, s: EdgeSiteSettings) => {
    saved.push(s)
    return { site_id: 'ze', saved: true, settings: s }
  }),
  publishAutoManifest: vi.fn(),
}))

const card = () => screen.getByLabelText('Без мережі')

describe('SettingsTab', () => {
  beforeEach(() => {
    saved.length = 0
    loaded = { outage_reserve_apply: true, island_soc_floor_allowed_pct: 10, pv_alarm_low_pct: 40, grid_import_kw: 600 }
  })

  // The PUT replaces the settings whole: what the form does not show stays.
  it('keeps the settings the form does not show', async () => {
    render(<SettingsTab site="ze" onChanged={() => {}} />)
    await waitFor(() => expect(screen.getByDisplayValue('600')).toBeInTheDocument())
    fireEvent.change(screen.getByLabelText(/Сонце без днів факту/), { target: { value: '0,4' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Зберегти' })[1])
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({
      outage_reserve_apply: true,
      island_soc_floor_allowed_pct: 10,
      pv_alarm_low_pct: 40,
      grid_import_kw: 600,
      pv_outage_no_fact_share: 0.4,
    })
  })

  // ems_planner_offgrid.md §2.7 п. 6.
  it('marks the panels cleaned and takes the mark off', async () => {
    const { unmount } = render(<SettingsTab site="ze" onChanged={() => {}} />)
    await waitFor(() => expect(screen.getByDisplayValue('600')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Панелі почищено' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(Date.now() - Date.parse(saved[0].pv_cleaned_at ?? '')).toBeLessThan(60_000)
    expect(saved[0]).toMatchObject({ island_soc_floor_allowed_pct: 10 })
    expect(await screen.findByText(/^Позначено \d\d\.\d\d/)).toBeInTheDocument()
    unmount()

    loaded = { ...loaded, pv_cleaned_at: '2026-11-30T12:00:00Z' }
    render(<SettingsTab site="ze" onChanged={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Зняти позначку' }))
    await waitFor(() => expect(saved).toHaveLength(2))
    expect(saved[1].pv_cleaned_at).toBeUndefined()
    expect(card()).toHaveTextContent('Після очищення від снігу позначте')
  })
})

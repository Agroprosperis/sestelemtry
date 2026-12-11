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

  // ems_plan_block_client.md §12 п.9: one AUTO — its outage rules act with
  // «Без мережі»; the reserve and the target are the plan's now, so only
  // rule 2 is here, shown once the reserve is in the plan. A stored
  // «Auto з відключеннями» stays as it was.
  it('AUTO with outages: rule 2 with the reserve in the plan, the rest kept', async () => {
    loaded = { ...loaded, outage_reserve_apply: false, offgrid_auto: true, offgrid_auto_standing_reserve_pct: 50 }
    render(<SettingsTab site="ze" onChanged={() => {}} />)
    await waitFor(() => expect(screen.getByDisplayValue('600')).toBeInTheDocument())
    expect(screen.queryByLabelText(/Чекати дешевшої години/)).toBeNull()
    expect(screen.queryByLabelText(/Auto з відключеннями/)).toBeNull()
    fireEvent.click(screen.getByLabelText(/Враховувати запас під відключення/))
    expect(screen.queryByLabelText(/Сталий резерв, %/)).toBeNull()
    fireEvent.change(screen.getByLabelText(/Чекати дешевшої години/), { target: { value: '3' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Зберегти' })[1])
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ outage_reserve_apply: true, offgrid_auto: true, offgrid_auto_standing_reserve_pct: 50, offgrid_auto_wait_cheaper_max_h: 3 })
  })

  // ems_planner_offgrid.md §2.10 (09–10.12.2026): AUTO's charge at once,
  // the outages' extension, the target zone — 0 a value.
  it('AUTO with outages: the charge mode, the extension and the target zone', async () => {
    loaded = { ...loaded, planner_load_estimate: true, planner_target_deadband_pct: 0 }
    render(<SettingsTab site="ze" onChanged={() => {}} />)
    await waitFor(() => expect(screen.getByLabelText(/Заряд у AUTO/)).toBeInTheDocument())
    expect(screen.getByLabelText(/Зона цілі/)).toHaveValue('0')
    fireEvent.change(screen.getByLabelText(/Заряд у AUTO/), { target: { value: 'asap' } })
    fireEvent.change(screen.getByLabelText(/Подовження графіка/), { target: { value: '2' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Зберегти' })[1])
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ planner_auto_charge_mode: 'asap', planner_outage_extend_hours: 2, planner_target_deadband_pct: 0, planner_load_estimate: true })
  })

  // offgrid «Утримання після пуску УЗЕ» п.5: the IoT2050's value, shown only.
  it('shows the hold after a start the IoT2050 reports', async () => {
    render(<SettingsTab site="ze" onChanged={() => {}} initialHoldMin={1} />)
    expect(await screen.findByText('Утримання після пуску УЗЕ: 1 хв')).toBeInTheDocument()
    expect(screen.queryByLabelText(/Утримання після пуску УЗЕ, хв/)).toBeNull()
  })

  // ems_mvp_edge_shadow_spec.md §5.4.1: the target 0 is a value; the zone
  // under 3 kW is refused.
  it('the PCC regulator: the target 0 kept, the zone from 3 kW', async () => {
    loaded = { ...loaded, pcc_target_kw: 0 }
    render(<SettingsTab site="ze" onChanged={() => {}} />)
    const target = await screen.findByLabelText(/Ціль імпорту, кВт/)
    await waitFor(() => expect(target).toHaveValue('0'))
    const zone = screen.getByLabelText(/Зона спокою/)
    fireEvent.change(zone, { target: { value: '2' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Зберегти' })[0])
    expect(await screen.findByText('«Зона спокою, ± кВт»: від 3 до 50')).toBeInTheDocument()
    expect(saved).toHaveLength(0)
    fireEvent.change(zone, { target: { value: '5' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Зберегти' })[0])
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ pcc_target_kw: 0, pcc_deadband_kw: 5, grid_import_kw: 600 })
  })
})

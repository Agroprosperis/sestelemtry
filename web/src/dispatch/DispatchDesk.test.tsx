import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DeskState, SimResult } from './dispatchClient'

const api = vi.hoisted(() => ({
  fetchDeskState: vi.fn(),
  previewDraft: vi.fn(),
  confirmDraft: vi.fn(),
  fetchDeskDay: vi.fn(),
}))
vi.mock('./dispatchClient', () => api)
vi.mock('./offgridClient', () => ({
  fetchOffgridReserve: vi.fn().mockResolvedValue({ site_id: 'ze', now: '', timezone: 'Europe/Kyiv', settings: {}, reserves: [] }),
  fetchOffgridAdvice: vi.fn().mockResolvedValue({ site_id: 'ze', now: '', timezone: 'Europe/Kyiv', live: { online: true } }),
  fetchOffgridOutages: vi.fn(),
}))

import type { EdgeSiteStatus } from '../control/controlClient'
import { DispatchDesk } from './DispatchDesk'
import { fetchOffgridOutages, fetchOffgridReserve, type OffgridReserveResponse, type OutageReserve } from './offgridClient'
import { readDraft, writeDraft } from './deskDraft'

// txt finds the element whose whole text is s, times and durations set in
// their own spans (ems_offgrid_block_ui.md §12.1, the mockup's {…}).
const txt = (s: string) => (_: string, el: Element | null) => {
  const norm = (t: string | null) => (t ?? '').replace(/\s+/g, ' ').trim()
  return !!el && norm(el.textContent) === s && ![...el.children].some((c) => norm(c.textContent) === s)
}


const reserveResp = (reserves: OutageReserve[] = []) =>
  ({ site_id: 'ze', now: '', timezone: 'Europe/Kyiv', settings: {}, reserves }) as unknown as OffgridReserveResponse

const outage = (start: string, end: string, over: Partial<OutageReserve> = {}): OutageReserve => ({
  start, end, kind: 'schedule', hours: [], source: 'avg7d', error_margin_pct: 20, need_kwh: 206, target_pct: 32, short: false, ...over,
})

const cfg = { reserve_pct: 20, grid_charge: true, ess_sale: true, block_export: false, import_cap_kw: 1700, export_cap_kw: 850 }

function unknownResult(): SimResult {
  return {
    hours: Array.from({ length: 24 }, (_, i) => ({
      p_kw: null, wanted_kw: null, soc_pct: null, soc_before_pct: i === 0 ? 50 : null, import_kw: null, export_kw: null,
      curtailed_kw: null, charge_kw: 0, discharge_kw: 0, reasons: [], unknown: true,
    })),
    issues: [],
    known_hours: 0,
    end_soc_pct: null,
    min_soc_pct: null,
    peak_import_kw: null,
  }
}

function knownFirstHour(): SimResult {
  const r = unknownResult()
  r.hours[0] = {
    p_kw: 200, wanted_kw: 200, soc_pct: 38, soc_before_pct: 50, import_kw: 0, export_kw: 0,
    curtailed_kw: 0, charge_kw: 0, discharge_kw: 200, reasons: [], unknown: false,
  }
  r.known_hours = 1
  return r
}

function deskState(version = 0): DeskState {
  const start = Date.parse('2026-10-07T16:00:00Z')
  return {
    site_id: 'ze',
    timezone: 'Europe/Kyiv',
    now: '2026-10-07T16:20:00Z',
    start_hour: '2026-10-07T16:00:00Z',
    history_hours: 8,
    future_hours: 24,
    site: {
      capacity_kwh: 1720, charge_kw: 864, discharge_kw: 864, import_kw: 1700, import_set: true,
      soc_min_pct: 20, soc_max_pct: 90, eta: 0.9555, pv_rated_kw: 600, export_regime: 'self_production', export_ceiling_kw: 850,
    },
    tariffs: {
      distribution_uah_per_kwh: 2.75, transmission_uah_per_kwh: 0.74, supplier_margin_uah_per_kwh: 0, supplier_margin_mode: 'abs',
      supplier_margin_pct: 0, other_fees_uah_per_kwh: 0, export_discount: 0.05, degradation_uah_per_kwh: 0.6, include_vat: false,
      vat_rate: 0.2, roundtrip_efficiency: 0.913,
    },
    start_soc_pct: 50,
    start_soc_known: true,
    hours: Array.from({ length: 32 }, (_, k) => {
      const offset = k - 8
      return {
        ts: new Date(start + offset * 3_600_000).toISOString(),
        offset,
        rdn_uah_per_kwh: 6,
        buy_uah_per_kwh: 9.5,
        sell_uah_per_kwh: 5.7,
        pv_kw: 0,
        fact: offset < 0 ? { pv_kw: 10, load_kw: 300, grid_kw: 5, ess_kw: 285, soc_pct: 60 - k } : undefined,
        plan:
          offset === -1
            ? {
                ts: '', load_kw: 300, pv_kw: 10, ess_kw: 290, soc_pct: 52, import_kw: 0, export_kw: 0, curtailed_kw: 0,
                command: { type: 'cover' as const, value: 300, id: 'block-0-3-cover' },
              }
            : undefined,
      }
    }),
    defaults: cfg,
    applied: {
      version,
      confirmed_at: null,
      confirmed_by: '',
      model: { loads: Array(24).fill(null), commands: Array(24).fill(null), cfg },
    },
    result: unknownResult(),
  }
}

describe('DispatchDesk', () => {
  beforeEach(() => {
    window.localStorage.clear()
    api.fetchDeskState.mockReset()
    api.previewDraft.mockReset()
    api.confirmDraft.mockReset()
    api.fetchDeskState.mockResolvedValue(deskState())
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: knownFirstHour() })
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp())
  })

  it('stages load, reviews it and confirms the draft', async () => {
    render(<DispatchDesk site="ze" />)
    expect(await screen.findByText('Ручне керування УЗЕ')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    expect(screen.getByText(/Споживання 19:00–20:00 додано у чернетку/)).toBeInTheDocument()

    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    const review = screen.getByRole('button', { name: 'Переглянути чернетку →' })
    expect(review).toBeEnabled()
    fireEvent.click(review)
    expect(screen.getByText('Споживання: 200 кВт')).toBeInTheDocument()

    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1, publish: { manifest_id: 'ze-x', published: true, intervals: 1 } } })
    api.fetchDeskState.mockResolvedValue(deskState(1))
    const confirm = await screen.findByRole('button', { name: 'Підтвердити' })
    await waitFor(() => expect(confirm).toBeEnabled())
    fireEvent.click(confirm)
    await waitFor(() => expect(api.confirmDraft).toHaveBeenCalled())
    const body = api.confirmDraft.mock.calls[0][1]
    expect(body.base_version).toBe(0)
    expect(body.loads[0]).toBe(200)
    expect(body.start_hour).toBe('2026-10-07T16:00:00Z')
    expect(await screen.findByText(/Застосовано · версія 1/)).toBeInTheDocument()
  })

  // ems_planner_offgrid.md §2.2: load an island hour leaves uncovered is a
  // warning in the review, not a blocker of «Підтвердити». §2.3: one for
  // the outage, its own time in the text.
  it('shows uncovered island hours as warnings and still confirms', async () => {
    const warned = knownFirstHour()
    const outage =
      'Відключення 19:00–23:00: батареї вистачить до 22:10, не покрито 290 кВт·год. Тримайте навантаження в середньому до 240 кВт або запустіть генератор о 22:10'
    warned.issues = [
      { hour: 0, text: 'в острові не покрито 300 кВт', wanted_kw: 0, p_kw: 0, source: 'network', blocking: false },
      { hour: 3, text: outage, wanted_kw: null, p_kw: 0, source: 'network', blocking: false, outage: true },
    ]
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: warned })
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))
    const warnings = await screen.findByLabelText('Попередження')
    expect(warnings).toHaveTextContent('19:00–20:00: в острові не покрито 300 кВт')
    expect(within(warnings).getByText(outage)).toBeInTheDocument()
    expect(screen.queryByText('Перед застосуванням виправте позначені інтервали.')).toBeNull()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Підтвердити' })).toBeEnabled())
  })

  // ems_planner_offgrid.md §2.8: the estimate is a warning with «Ввести
  // споживання»; a later hour's blocker greys «Підтвердити», and the
  // current hour goes alone, the rest staying a draft.
  it('applies the current hour alone past a later blocker', async () => {
    const blocked = knownFirstHour()
    blocked.issues = [
      { hour: 1, text: '20:00–21:00: споживання — оцінка, середнє за 7 днів', wanted_kw: null, p_kw: 0, source: 'network', blocking: false, outage: true, kind: 'load_estimate' },
      { hour: 3, text: 'імпорт 964 кВт перевищує ліміт 500 кВт', wanted_kw: -864, p_kw: -864, source: 'manual', blocking: true },
    ]
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: blocked })
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))
    const warnings = await screen.findByLabelText('Попередження')
    expect(within(warnings).getByRole('button', { name: 'Ввести споживання' })).toBeInTheDocument()
    const current = await screen.findByRole('button', { name: 'Застосувати лише поточну годину' })
    expect(screen.getByRole('button', { name: 'Підтвердити' })).toBeDisabled()

    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1 } })
    api.fetchDeskState.mockResolvedValue(deskState(1))
    fireEvent.click(current)
    await waitFor(() => expect(api.confirmDraft).toHaveBeenCalled())
    const body = api.confirmDraft.mock.calls[0][1]
    expect(body.current_only).toBe(true)
    expect(body.loads[0]).toBe(200)
    expect(await screen.findByText(/Застосовано поточну годину · версія 1/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Переглянути чернетку →' })).toBeEnabled()
  })

  // §10.4 п. 4: the power block follows a new version at once.
  it('reloads the work without the grid after the plan is applied', async () => {
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))
    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1 } })
    api.fetchDeskState.mockResolvedValue(deskState(1))
    const calls = vi.mocked(fetchOffgridReserve).mock.calls.length
    const confirm = await screen.findByRole('button', { name: 'Підтвердити' })
    await waitFor(() => expect(confirm).toBeEnabled())
    fireEvent.click(confirm)
    await screen.findByText(/Застосовано · версія 1/)
    await waitFor(() => expect(vi.mocked(fetchOffgridReserve).mock.calls.length).toBe(calls + 1))
  })

  // §10.4 п. 1–2: the schedule's outages are banded on the chart and read
  // «без мережі» in the action row. «Інтервал» (рішення 03.12.2026): no
  // power command on their hours; a span over both goes on the grid's.
  it('bands the outages of the schedule; their hours take no power command', async () => {
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp([outage('2026-10-07T16:00:00Z', '2026-10-07T18:00:00Z')]))
    const { container } = render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    await waitFor(() => expect(container.querySelectorAll('[data-mark="outage-plan"]').length).toBe(2))
    expect(container.querySelector('[data-offgrid="true"]')).not.toBeNull()
    const why = 'на ці години заплановано відключення: в острові потужність УЗЕ не задається'
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт — недоступно: ' + why })).toBeDisabled()
    expect(screen.getByRole('option', { name: /Повернути в AUTO/ })).not.toBeDisabled()
    fireEvent.change(screen.getByLabelText('Що потрібно зробити'), { target: { value: 'hold' } })
    expect(screen.getByText('Недоступно: ' + why + '.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'У чернетку' })).toBeDisabled()

    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '4' } })
    expect(screen.getByText(txt('19:00–21:00 без мережі: команда діятиме з 21:00'))).toBeInTheDocument()
    expect(screen.queryByText(/^Недоступно:/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'У чернетку' }))
    await waitFor(() => expect(readDraft('ze')?.working.commands.slice(0, 4).map((c) => c?.type ?? null)).toEqual([null, null, 'hold', 'hold']))
  })

  // ems_planner_offgrid.md §6: a changed schedule took commands off the
  // applied plan; §4: an hour without the plan's load is drawn from the
  // estimate the plan used.
  it('says which commands a changed schedule took off, and draws the estimated load', async () => {
    const state = deskState(1)
    state.dropped = ['22:00–00:00: команду знято — відключення за графіком']
    state.result.hours[0] = { ...knownFirstHour().hours[0], load_kw: 80, load_estimated: true }
    state.result.known_hours = 1
    api.fetchDeskState.mockResolvedValue(state)
    const { container } = render(<DispatchDesk site="ze" />)
    expect(
      await screen.findByText(txt('Графік відключень змінився: 22:00–00:00: команду знято — відключення за графіком.')),
    ).toBeInTheDocument()
    // Eight history hours of fact, then the estimate at hour 0.
    expect(container.querySelector('[data-mark="load"]')?.getAttribute('d')?.match(/L/g)?.length).toBe(8)
  })

  // §10.4 п. 3: while a draft is on the chart the block counts from it.
  it('counts the power block from the draft on the chart, and says so', async () => {
    const ahead = outage('2099-01-01T08:00:00Z', '2099-01-01T10:00:00Z', { plan_soc_start_pct: 74 })
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp([ahead]))
    api.previewDraft.mockResolvedValue({
      start_hour: '2026-10-07T16:00:00Z',
      result: knownFirstHour(),
      offgrid: { reserves: [{ ...ahead, plan_soc_start_pct: 25 }] },
    })
    const status = {
      site_id: 'ze',
      heartbeat: { online: true, buffer_pending: 0 },
      manifest: { state: 'applied' },
      health: {
        ts: '', ok: true, checks: [], write: { enabled: false, writer: 'other', state: 'off', gate: {} },
        supply: {
          mode: 'grid', mode_label: 'Мережа', switch: 'pq', switch_label: 'PQ', ess_mode: 'pq', ess_mode_label: 'PQ', controller: 'encombi',
          controller_label: 'Encombi', gen_min_pct: 30, gen_best_pct: [60, 70], soc_floor_pct: 20, soc_percent: 80,
        },
      },
    } as unknown as EdgeSiteStatus
    render(<DispatchDesk site="ze" status={status} />)
    expect(await screen.findByText('Вистачить')).toBeInTheDocument()
    expect(screen.getByText(txt('Заряд на 10:00 за планом')).closest('.og-f')).toHaveTextContent('74 %')
    expect(screen.queryByText('за чернеткою, не застосовано')).toBeNull()
    fireEvent.change(screen.getByLabelText('Що потрібно зробити'), { target: { value: 'hold' } })
    expect(await screen.findByText('за чернеткою, не застосовано')).toBeInTheDocument()
    expect(screen.getByText('Не вистачить')).toBeInTheDocument()
    expect(screen.getByText(txt('Заряд на 10:00 за планом')).closest('.og-f')).toHaveTextContent('25 %')
  })

  // ems_offgrid_advice.md §10.5 п. 4: the margin is added by the plan, so
  // the load is entered without one — said by the field, with the site's.
  it('says by the load field that the margin is added for the hours without the grid', async () => {
    vi.mocked(fetchOffgridReserve).mockResolvedValue({ ...reserveResp(), settings: { apply: true, outage_error_margin_pct: 20 } } as unknown as OffgridReserveResponse)
    render(<DispatchDesk site="ze" />)
    expect(await screen.findByText('Вводьте очікуване споживання без запасу: на години без мережі система сама додає 20 %.')).toBeInTheDocument()
  })

  it('blocks «У чернетку» on an invalid command without a round trip', async () => {
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Що потрібно зробити'), { target: { value: 'cover' } })
    const param = screen.getByDisplayValue('300')
    fireEvent.change(param, { target: { value: '900' } })
    expect(screen.getByText('Паспортна межа розряду — 864 кВт.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'У чернетку' })).toBeDisabled()
  })

  it('shows the server shortfalls when confirm is refused', async () => {
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))
    api.confirmDraft.mockResolvedValue({ status: 409, body: { version: 0, conflict: true, message: 'План змінив інший користувач.' } })
    const confirm = await screen.findByRole('button', { name: 'Підтвердити' })
    await waitFor(() => expect(confirm).toBeEnabled())
    fireEvent.click(confirm)
    expect(await screen.findByText('План змінив інший користувач.')).toBeInTheDocument()
  })

  it('links the day report only when economics is readable', async () => {
    const open = vi.fn()
    const { unmount } = render(<DispatchDesk site="ze" onOpenReport={open} />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.click(screen.getByRole('button', { name: 'Звіт за день' }))
    expect(open).toHaveBeenCalledWith('2026-10-07')
    unmount()

    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    expect(screen.queryByRole('button', { name: 'Звіт за день' })).toBeNull()
  })

  it('draws the plan in force over the history hours', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    expect(container.querySelector('[data-mark="plan-ess"]')).not.toBeNull()
    expect(container.querySelector('[data-mark="plan-soc"]')).not.toBeNull()
  })

  it('opens a past day read-only and returns to the draft', async () => {
    api.fetchDeskDay.mockResolvedValue({ site_id: 'ze', timezone: 'Europe/Kyiv', date: '2026-10-06', site: deskState().site, hours: [] })
    render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))

    // The dashboard date picker: «‹» from today opens yesterday read-only.
    fireEvent.click(screen.getByRole('button', { name: 'Previous period' }))
    expect(await screen.findByText('За цей день немає даних.')).toBeInTheDocument()
    expect(api.fetchDeskDay.mock.calls[0][1]).toBe('2026-10-06')
    expect(screen.queryByRole('button', { name: 'У чернетку' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '← До пульта' }))
    expect(await screen.findByText('Ручне керування УЗЕ')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Переглянути чернетку →' })).toBeEnabled()
  })

  it('opens on the plan in force, without a preview of a default command', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    expect(screen.getByLabelText('Що потрібно зробити')).toHaveValue('none')
    expect(screen.getByText(/^Показано чинний план/)).toBeInTheDocument()
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(screen.getByRole('button', { name: 'У чернетку' })).toBeDisabled()
    await new Promise((r) => setTimeout(r, 400))
    expect(api.previewDraft).not.toHaveBeenCalled()
  })

  it('previews a command once one is chosen and returns to the plan after «У чернетку»', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    await screen.findByText('Ручне керування УЗЕ')
    const action = screen.getByLabelText('Що потрібно зробити')
    fireEvent.change(action, { target: { value: 'hold' } })
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    expect(screen.getByText('Попередній перегляд · ці зміни ще не додано у чернетку.')).toBeInTheDocument()
    expect(container.querySelector('[data-command-status="preview"]')).not.toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'У чернетку' }))
    expect(action).toHaveValue('none')
    expect(screen.getByText(/^У чернетці: 19:00–20:00/)).toBeInTheDocument()
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(container.querySelector('[data-command-status="draft"]')).not.toBeNull()
  })

  it('warns in the review about a command left in the fields', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    const changes = () => within(container.querySelector('.d-review-list') as HTMLElement)
    await screen.findByText('Ручне керування УЗЕ')
    fireEvent.change(screen.getByLabelText('Споживання для вибраних годин'), { target: { value: '200' } })
    fireEvent.click(screen.getByRole('button', { name: 'Задати споживання для вибраного інтервалу' }))
    fireEvent.change(screen.getByLabelText('Що потрібно зробити'), { target: { value: 'hold' } })
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))

    expect(screen.getByText(/лишилась дія, якої немає в чернетці/).closest('.d-warning')?.textContent).toContain(
      'Пауза · 0 кВт · 19:00–20:00',
    )
    expect(changes().queryByText('Пауза · 0 кВт')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Додати у чернетку' }))
    expect(screen.queryByText(/лишилась дія, якої немає в чернетці/)).toBeNull()
    expect(changes().getByText('Пауза · 0 кВт')).toBeInTheDocument()
    expect(screen.getByLabelText('Що потрібно зробити')).toHaveValue('none')
  })

  it('shows what the controller holds', async () => {
    const state = deskState(1)
    state.applied.confirmed_at = '2026-10-07T16:00:00Z'
    state.applied.confirmed_by = 'op@x'
    api.fetchDeskState.mockResolvedValue(state)
    const status = (over: { state?: string; note?: string; writing?: boolean } = {}) =>
      ({
        site_id: 'ze',
        heartbeat: { online: true, buffer_pending: 0 },
        manifest: {
          state: over.state ?? 'applied',
          manifest_id: 'ze-x',
          issued_at: '2026-10-07T16:04:00Z',
          applied_at: '2026-10-07T16:05:00Z',
          payload: {
            note: over.note ?? 'dispatch v1',
            plan: { granularity: '1h', intervals: [{ ts: '2026-10-07T16:00:00Z', ess_kw: 0 }, { ts: '2026-10-07T17:00:00Z', ess_kw: 100 }] },
            manual_commands: [{ command_id: 'b1', type: 'hold', from: '2026-10-07T16:00:00Z', until: '2026-10-07T17:00:00Z' }],
          },
        },
        health: { ts: '', ok: true, checks: [], write: { enabled: over.writing ?? false, writer: 'other', state: 'off', gate: {} } },
      }) as unknown as EdgeSiteStatus

    const { rerender } = render(<DispatchDesk site="ze" status={status()} />)
    expect(await screen.findByText(txt('версія 1 · підтверджено 19:00 · op@x'))).toBeInTheDocument()
    expect(screen.getByText(txt('контролер застосував о 19:05'))).toHaveClass('ok')
    expect(screen.getByText(txt('план до 21:00, далі самоспоживання'))).toBeInTheDocument()
    expect(screen.getByText('ручних блоків: 1')).toBeInTheDocument()
    expect(screen.getByText(/^запис вимкнено/)).toBeInTheDocument()

    rerender(<DispatchDesk site="ze" status={status({ state: 'pending' })} />)
    expect(screen.getByText(txt('в дорозі до контролера · опубліковано 19:04'))).toHaveClass('warn')

    rerender(<DispatchDesk site="ze" status={status({ note: 'dispatch v0' })} />)
    expect(screen.getByText('на контролері ще версія 0: нову не опубліковано')).toHaveClass('err')

    rerender(<DispatchDesk site="ze" status={status({ writing: true })} />)
    expect(screen.getByText(/^IoT2050 пише в SmartLogger/)).toHaveClass('err')

    // Someone else confirmed v2: the desk reloads its state at once.
    const calls = api.fetchDeskState.mock.calls.length
    rerender(<DispatchDesk site="ze" status={status({ note: 'dispatch v2' })} />)
    await waitFor(() => expect(api.fetchDeskState.mock.calls.length).toBe(calls + 1))
  })

  // ems_offgrid_advice.md §10.1, state 3: the outage is marked on the
  // chart; plan and fact opens from the heading; «На контролері» folds into
  // one line at the bottom. «Інтервал» (рішення 03.12.2026): the current
  // hour takes no power command while the island lasts, the hours after it
  // any, into the draft.
  it('off the grid: the current hour says why, the next ones take commands', async () => {
    const closed = { ok: false, reason: 'в острові потужність УЗЕ не задається' }
    const status = {
      site_id: 'ze',
      heartbeat: { online: true, buffer_pending: 0 },
      manifest: { state: 'applied' },
      health: {
        ts: '',
        ok: true,
        checks: [],
        write: { enabled: false, writer: 'other', state: 'off', gate: {} },
        supply: {
          mode: 'island', mode_label: 'Острів', mode_since: '2026-10-07T14:30:00Z', switch: 'vsg', switch_label: 'VSG', ess_mode: 'vsg',
          ess_mode_label: 'VSG', controller: 'encombi', controller_label: 'Encombi', restriction: closed.reason, gen_min_pct: 30,
          gen_best_pct: [60, 70], soc_floor_pct: 20,
          actions: { restriction: closed.reason, power: closed, plan: closed, manual: { cover: closed, hold: closed, target: closed }, buttons: {} },
        },
      },
    } as unknown as EdgeSiteStatus
    vi.mocked(fetchOffgridOutages).mockResolvedValue({
      site_id: 'ze', from: '2026-10-01', to: '2026-10-08', timezone: 'Europe/Kyiv', error_margin_pct: 20, records: [],
      summary: { outages: 0, unscheduled: 0, hours_offgrid: 0, fuel_l: 0, fuel_uah: 0, cost_fact_uah: 0, cost_advised_uah: 0, with_plan: 0 },
    })
    writeDraft('ze', {
      start_hour: '2026-10-07T16:00:00Z',
      base_version: 0,
      working: { loads: Array(24).fill(null), commands: [{ type: 'hold', value: 0, id: 'h0' }, ...Array(23).fill(null)], cfg },
      history: [],
    })
    const { container } = render(<DispatchDesk site="ze" status={status} />)
    await screen.findByText('Ручне керування УЗЕ')
    expect(screen.getByText(/не виконується: острів триває/)).toBeInTheDocument()
    expect(screen.getByLabelText('Споживання для вибраних годин')).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт — недоступно: зараз острів: потужність УЗЕ не задається' })).toBeDisabled()
    expect(container.querySelector('[data-mark="offgrid"]')).not.toBeNull()
    expect(container.innerHTML).toContain('без мережі · кінець невідомий')
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '2' } })
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт' })).not.toBeDisabled()
    fireEvent.change(screen.getByLabelText('Що потрібно зробити'), { target: { value: 'hold' } })
    fireEvent.click(screen.getByRole('button', { name: 'У чернетку' }))
    await waitFor(() => expect(readDraft('ze')?.working.commands[2]?.type).toBe('hold'))

    fireEvent.click(screen.getByRole('button', { name: 'План і факт без мережі' }))
    expect(await screen.findByText(/План і факт 2026-10-01 … 2026-10-08: відключень 0/)).toBeInTheDocument()
    const applied = screen.getByLabelText('План на контролері')
    expect(within(applied).getByText('тінь')).toBeInTheDocument()
    expect(within(applied).getByText('керує Encombi')).toBeInTheDocument()
  })

  it('shows the plan in force without the command panel when read-only', async () => {
    const draft = {
      start_hour: '2026-10-07T16:00:00Z',
      base_version: 0,
      working: { loads: [200, ...Array(23).fill(null)], commands: Array(24).fill(null), cfg },
      history: [],
    }
    writeDraft('ze', draft)
    const { container } = render(<DispatchDesk site="ze" readOnly />)
    expect(await screen.findByText('Ручне керування УЗЕ')).toBeInTheDocument()
    expect(screen.getByText(/^Лише перегляд/)).toBeInTheDocument()
    expect(container.querySelector('[data-mark="plan-ess"]')).not.toBeNull()
    for (const name of ['У чернетку', 'Переглянути чернетку →', 'Зараз на 1 год']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    // Someone else's draft in this browser stays as it was.
    expect(readDraft('ze')).toEqual(draft)
    // The viewer sees the plan in force, not a preview of anything.
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(screen.getByLabelText('План на контролері')).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 400))
    expect(api.previewDraft).not.toHaveBeenCalled()
  })
})

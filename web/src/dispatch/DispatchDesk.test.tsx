import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Command, DeskState, SimResult } from './dispatchClient'
import type { LoadPlan } from './loadPlanClient'

const api = vi.hoisted(() => ({
  fetchDeskState: vi.fn(),
  previewDraft: vi.fn(),
  confirmDraft: vi.fn(),
  fetchDeskDay: vi.fn(),
  fetchPlanView: vi.fn(),
  savePlanView: vi.fn(),
  saveDefaults: vi.fn(),
}))
vi.mock('./dispatchClient', () => api)
const loadApi = vi.hoisted(() => ({
  fetchLoadPlan: vi.fn(),
  saveLoadPlan: vi.fn(),
  previewLoadPlan: vi.fn(),
}))
vi.mock('./loadPlanClient', () => loadApi)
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

// Desk hour i starts at T0 + i h: 19:00 Kyiv for i = 0.
const T0 = Date.parse('2026-10-07T16:00:00Z')
const ts = (i: number) => new Date(T0 + i * 3_600_000).toISOString()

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
        ts: new Date(T0 + offset * 3_600_000).toISOString(),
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

// appliedWith: the state after «Підтвердити» put commands in force.
function appliedWith(version: number, commands: Record<number, Command>): DeskState {
  const st = deskState(version)
  for (const [i, c] of Object.entries(commands)) st.applied.model.commands[Number(i)] = c
  return st
}

// withLoads: the state after the load was saved — applied.model.loads are
// the saved loads.
function withLoads(loads: Record<number, number>, version = 0): DeskState {
  const st = deskState(version)
  for (const [i, kw] of Object.entries(loads)) st.applied.model.loads[Number(i)] = kw
  return st
}

const loadPlan = (over: Partial<LoadPlan> = {}): LoadPlan => ({ version: 1, loads: Array(24).fill(null), savedAt: '', by: '', ...over })

// opened waits for the desk and its saved load: no title any more (the
// proposal §3 п. 1), the heading row is there once the state is in.
async function opened() {
  await screen.findByLabelText('План на контролері')
  await act(async () => {})
}

const action = () => screen.getByLabelText('Що потрібно зробити')
const choose = (value: string) => fireEvent.change(action(), { target: { value } })
const loadField = () => screen.getByLabelText('Споживання для вибраних годин')
const typeLoad = (value: string) => fireEvent.change(loadField(), { target: { value } })
const save = () => fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))
const draftLine = () => screen.queryByText(/^Чернетка:/)
const undoDraft = () => fireEvent.click(screen.getByRole('button', { name: 'Скасувати останню зміну чернетки' }))
const openReview = () => fireEvent.click(screen.getByRole('button', { name: 'Переглянути чернетку →' }))
const TRY_NOTE = 'На графіку — як буде після «Зберегти».'

async function confirmWhenReady() {
  const confirm = await screen.findByRole('button', { name: 'Підтвердити' })
  await waitFor(() => expect(confirm).toBeEnabled())
  fireEvent.click(confirm)
}

describe('DispatchDesk', () => {
  beforeEach(() => {
    window.localStorage.clear()
    api.fetchDeskState.mockReset()
    api.previewDraft.mockReset()
    api.confirmDraft.mockReset()
    api.fetchDeskState.mockResolvedValue(deskState())
    api.fetchPlanView.mockReset()
    api.savePlanView.mockReset()
    api.fetchPlanView.mockResolvedValue([])
    api.savePlanView.mockResolvedValue(undefined)
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: knownFirstHour() })
    loadApi.fetchLoadPlan.mockReset()
    loadApi.saveLoadPlan.mockReset()
    loadApi.previewLoadPlan.mockReset()
    loadApi.fetchLoadPlan.mockResolvedValue(loadPlan())
    loadApi.previewLoadPlan.mockResolvedValue(knownFirstHour())
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp())
  })

  // --- engineer: actions go into the draft without «У чернетку» ----------

  it('opens on the plan in force: AUTO in the list, no draft, no preview', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    await opened()
    expect(screen.queryByText('Ручне керування УЗЕ')).toBeNull()
    expect(screen.queryByText(/^Тут ви задаєте/)).toBeNull()
    expect(screen.queryByText(/^Лише перегляд/)).toBeNull()
    expect(action()).toHaveValue('auto')
    expect(screen.queryByRole('option', { name: /Нічого не змінювати/ })).toBeNull()
    expect(screen.queryByRole('option', { name: /Повернути в AUTO/ })).toBeNull()
    expect(screen.queryByRole('option', { name: 'Експортувати в мережу' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'У чернетку' })).toBeNull()
    expect(draftLine()).toBeNull()
    expect(screen.queryByRole('button', { name: 'Переглянути чернетку →' })).toBeNull()
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(container.querySelector('[data-command-status="draft"]')).toBeNull()
    await new Promise((r) => setTimeout(r, 400))
    expect(api.previewDraft).not.toHaveBeenCalled()
  })

  // A draft of this browser from before the load stood apart: its loads are
  // not the draft's, so loads alone restore nothing.
  it('takes an old draft of loads alone for no draft', async () => {
    writeDraft('ze', {
      start_hour: '2026-10-07T16:00:00Z',
      base_version: 0,
      working: { loads: [200, ...Array(23).fill(null)], commands: Array(24).fill(null), cfg },
      history: [],
    })
    render(<DispatchDesk site="ze" />)
    await opened()
    expect(screen.queryByText('Відновлено незбережену чернетку з цього браузера.')).toBeNull()
    expect(draftLine()).toBeNull()
  })

  it('puts «Пауза · 0 кВт» into the draft at once; «Скасувати» takes it off', async () => {
    const { container } = render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(action()).toHaveValue('hold')
    expect(screen.getByText('УЗЕ не заряджається й не розряджається (0 кВт); це не AUTO.')).toBeInTheDocument()
    expect(container.querySelector('[data-command-status="draft"]')).not.toBeNull()
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(readDraft('ze')?.working.commands[0]?.type).toBe('hold')
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    expect(api.previewDraft.mock.calls[0][1].commands[0]?.type).toBe('hold')

    // The arrow is the prod icon, not the glyph «↶» (the proposal §3 п. 9).
    const undo = screen.getByRole('button', { name: 'Скасувати останню зміну чернетки' })
    expect(undo.querySelector('[data-ic="undo"]')).not.toBeNull()
    expect(undo).not.toHaveTextContent('↶')

    undoDraft()
    expect(draftLine()).toBeNull()
    expect(action()).toHaveValue('auto')
    expect(container.querySelector('[data-command-status="draft"]')).toBeNull()
    expect(readDraft('ze')).toBeNull()
  })

  // The proposal §12 п. 10: no export in the list; one already in the
  // hours chosen shows under its name with its figure, and only there.
  it('shows an export only in the hours that already hold it', async () => {
    api.fetchDeskState.mockResolvedValue(appliedWith(1, { 0: { type: 'export', value: 150, id: 'api-export' } }))
    render(<DispatchDesk site="ze" />)
    await opened()
    expect(action()).toHaveValue('export')
    expect(screen.getByRole('option', { name: 'Експортувати в мережу' })).toBeInTheDocument()
    expect(screen.getByPlaceholderText('напр. 150')).toHaveValue(150)
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '2' } })
    expect(action()).toHaveValue('auto')
    expect(screen.queryByRole('option', { name: 'Експортувати в мережу' })).toBeNull()
  })

  it('puts an action with a figure into the draft only on Enter, as one change', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('cover')
    const param = screen.getByPlaceholderText('напр. 300')
    expect(param).toHaveValue(null)
    expect(screen.getByText('до 864 кВт')).toBeInTheDocument()
    expect(screen.getByText('УЗЕ покриває дефіцит після СЕС у межах потужності та резерву.')).toBeInTheDocument()
    expect(draftLine()).toBeNull()

    // Typed with pauses: nothing goes in until Enter.
    fireEvent.change(param, { target: { value: '25' } })
    fireEvent.change(param, { target: { value: '250' } })
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()
    fireEvent.keyDown(param, { key: 'Enter' })
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(readDraft('ze')?.working.commands[0]).toMatchObject({ type: 'cover', value: 250 })
    expect(action()).toHaveValue('cover')

    undoDraft()
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()
  })

  it('takes a figure on leaving the field; its second field stays one step of «Скасувати»', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('target')
    const param = screen.getByPlaceholderText('напр. 80')
    fireEvent.change(param, { target: { value: '85' } })
    expect(draftLine()).toBeNull()
    fireEvent.blur(param)
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Коли заряджати'), { target: { value: 'asap' } })
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(readDraft('ze')?.working.commands[0]).toMatchObject({ type: 'target', value: 85, charge_pace: 'asap' })

    undoDraft()
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()
  })

  it('leaves no draft when the applied action’s second field is changed and changed back', async () => {
    api.fetchDeskState.mockResolvedValue(appliedWith(1, { 0: { type: 'target', value: 85, id: 'block-0-1-target' } }))
    const { container } = render(<DispatchDesk site="ze" />)
    await opened()
    expect(action()).toHaveValue('target')
    expect(screen.getByPlaceholderText('напр. 80')).toHaveValue(85)
    expect(screen.getByText('від 20 до 90%')).toBeInTheDocument()
    const pace = screen.getByLabelText('Коли заряджати')
    fireEvent.change(pace, { target: { value: 'asap' } })
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    fireEvent.change(pace, { target: { value: 'spread' } })
    expect(draftLine()).toBeNull()
    expect(container.querySelector('[data-command-status="draft"]')).toBeNull()
    expect(container.querySelector('[data-command-status="manual"]')).not.toBeNull()
  })

  // The proposal §3 п. 8: one card for the plan-wide limits; a figure goes
  // into the draft when its field is left.
  it('puts a new reserve from the limits card into the draft', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    expect(screen.getByText('Обмеження на всі години плану')).toBeInTheDocument()
    expect(screen.queryByText('змінено в чернетці')).toBeNull()
    // §15.2 п.3: a limit for this version alone goes into the draft.
    fireEvent.click(screen.getByRole('button', { name: 'Лише для цієї версії' }))
    const reserve = screen.getByLabelText('Резерв SOC на всі години плану')
    fireEvent.change(reserve, { target: { value: '30' } })
    expect(draftLine()).toBeNull()
    fireEvent.blur(reserve)
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(screen.getByText('резерв 30 %')).toBeInTheDocument()
    expect(screen.getByText('змінено в чернетці')).toBeInTheDocument()
    expect(readDraft('ze')?.working.cfg.reserve_pct).toBe(30)
    // The site's limits wait while the draft is there.
    fireEvent.click(screen.getByRole('button', { name: "Типові для об'єкта" }))
    expect(screen.getByText('Спершу застосуйте або скасуйте чернетку.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти типові' })).toBeDisabled()
  })

  // ems_plan_block_client.md §15.2 п.1–2, п.5: the site's limits saved out
  // of a draft — the plan published on them at once; a version's own limit
  // is named in the card's head and goes back with «як типово».
  it('saves the site limits without a draft; names a version’s own limits', async () => {
    api.saveDefaults.mockResolvedValue({ status: 200, body: { version: 2, publish: {} } })
    const saved = { ...deskState(2), defaults_saved: true }
    saved.defaults = { ...saved.defaults, import_cap_kw: 500 }
    saved.applied = { ...saved.applied, cfg_overrides: ['export_cap_kw'] }
    saved.applied.model = { ...saved.applied.model, cfg: { ...saved.defaults, export_cap_kw: 200 } }
    render(<DispatchDesk site="ze" />)
    await opened()
    const cap = screen.getByLabelText("Ліміт імпорту, кВт · типово для об'єкта")
    fireEvent.change(cap, { target: { value: '500' } })
    api.fetchDeskState.mockResolvedValue(saved)
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти типові' }))
    await screen.findByText(/Типові обмеження збережено · план перераховано й опубліковано, версія 2\./)
    expect(api.saveDefaults.mock.calls[0][1].import_cap_kw).toBe(500)
    expect(draftLine()).toBeNull()
    expect(screen.getByText('змінено для цієї версії: ліміт експорту 200 кВт')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Лише для цієї версії' }))
    fireEvent.click(screen.getByRole('button', { name: 'як типово' }))
    expect(readDraft('ze')?.working.cfg.export_cap_kw).toBe(saved.defaults.export_cap_kw)
  })

  // The proposal §3 п. 5: «До» right after an action stretches it.
  it('stretches the action just chosen over a new «До»', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '2' } })
    choose('hold')
    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '4' } })
    expect(readDraft('ze')?.working.commands.slice(0, 5).map((c) => c?.type ?? null)).toEqual([null, null, 'hold', 'hold', null])
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
  })

  it('keeps an invalid figure out of the draft without a round trip', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('cover')
    // The proposal §3 п.7: a new action's field is empty, with its hint —
    // no error before anything is typed.
    expect(screen.queryByRole('alert')).toBeNull()
    const param = screen.getByPlaceholderText('напр. 300')
    fireEvent.change(param, { target: { value: '900' } })
    expect(screen.getByText('Паспортна межа розряду — 864 кВт.')).toBeInTheDocument()
    fireEvent.keyDown(param, { key: 'Enter' })
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()
    await new Promise((r) => setTimeout(r, 400))
    expect(api.previewDraft).not.toHaveBeenCalled()
  })

  it('reviews the draft and confirms it without the typed load', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    // A figure typed in the load field and not saved is a try, not a change.
    typeLoad('600')
    expect(screen.getByText(TRY_NOTE)).toBeInTheDocument()
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    await waitFor(() => expect(api.previewDraft.mock.calls.some((c) => c[1].loads_try)).toBe(true))
    expect(api.previewDraft.mock.calls.find((c) => c[1].loads_try)?.[1].loads_try).toEqual([{ ts: ts(0), kw: 600 }])

    openReview()
    expect(loadField()).toHaveValue('')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    expect(within(screen.getByLabelText('Підтвердження чернетки')).getByText('Пауза · 0 кВт')).toBeInTheDocument()
    await waitFor(() => expect(api.previewDraft.mock.lastCall?.[1].loads_try).toBeUndefined())

    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1, publish: { manifest_id: 'ze-x', published: true, intervals: 1 } } })
    api.fetchDeskState.mockResolvedValue(appliedWith(1, { 0: { type: 'hold', value: 0, id: 'block-0-1-hold' } }))
    await confirmWhenReady()
    await waitFor(() => expect(api.confirmDraft).toHaveBeenCalled())
    const body = api.confirmDraft.mock.calls[0][1]
    expect(body.base_version).toBe(0)
    expect(body.start_hour).toBe('2026-10-07T16:00:00Z')
    expect(body.commands[0]?.type).toBe('hold')
    expect(body.loads_try).toBeUndefined()
    // Loads are not the draft's: at most the saved ones ride along unused.
    expect(body.loads ?? Array(24).fill(null)).toEqual(Array(24).fill(null))
    expect(await screen.findByText(/^Застосовано · версія 1\. На контролер — до хвилини/)).toBeInTheDocument()
    expect(draftLine()).toBeNull()
    expect(action()).toHaveValue('hold')
  })

  // ems_planner_offgrid.md §2.2: load an island hour leaves uncovered is a
  // warning in the review, not a blocker of «Підтвердити». §2.3: one for
  // the outage, its own time in the text.
  it('shows uncovered island hours as warnings and still confirms', async () => {
    const warned = knownFirstHour()
    const outageText =
      'Відключення 19:00–23:00: батареї вистачить до 22:10, не покрито 290 кВт·год. Тримайте навантаження в середньому до 240 кВт або запустіть генератор о 22:10'
    warned.issues = [
      { hour: 0, text: 'в острові не покрито 300 кВт', wanted_kw: 0, p_kw: 0, source: 'network', blocking: false },
      { hour: 3, text: outageText, wanted_kw: null, p_kw: 0, source: 'network', blocking: false, outage: true },
    ]
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: warned })
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    openReview()
    const warnings = await screen.findByLabelText('Попередження')
    expect(warnings).toHaveTextContent('19:00–20:00: в острові не покрито 300 кВт')
    expect(within(warnings).getByText(outageText)).toBeInTheDocument()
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
    await opened()
    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '2' } })
    choose('hold')
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    openReview()
    const warnings = await screen.findByLabelText('Попередження')
    expect(within(warnings).getByRole('button', { name: 'Ввести споживання' })).toBeInTheDocument()
    const current = await screen.findByRole('button', { name: 'Застосувати лише поточну годину' })
    expect(screen.getByRole('button', { name: 'Підтвердити' })).toBeDisabled()

    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1 } })
    api.fetchDeskState.mockResolvedValue(appliedWith(1, { 0: { type: 'hold', value: 0, id: 'block-0-2-hold' } }))
    fireEvent.click(current)
    await waitFor(() => expect(api.confirmDraft).toHaveBeenCalled())
    const body = api.confirmDraft.mock.calls[0][1]
    expect(body.current_only).toBe(true)
    expect(body.base_version).toBe(0)
    expect(body.commands[0]?.type).toBe('hold')
    expect(await screen.findByText(/Застосовано поточну годину · версія 1/)).toBeInTheDocument()
    // 20:00–21:00 stays a draft over the new version.
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Переглянути чернетку →' })).toBeEnabled()
  })

  // §10.4 п. 4: the power block follows a new version at once.
  it('reloads the work without the grid after the plan is applied', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    openReview()
    api.confirmDraft.mockResolvedValue({ status: 200, body: { version: 1 } })
    api.fetchDeskState.mockResolvedValue(deskState(1))
    const calls = vi.mocked(fetchOffgridReserve).mock.calls.length
    await confirmWhenReady()
    await screen.findByText(/Застосовано · версія 1/)
    await waitFor(() => expect(vi.mocked(fetchOffgridReserve).mock.calls.length).toBe(calls + 1))
  })

  it('shows the server refusal when someone else confirmed first', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    await waitFor(() => expect(api.previewDraft).toHaveBeenCalled())
    openReview()
    api.confirmDraft.mockResolvedValue({ status: 409, body: { version: 0, conflict: true, message: 'План змінив інший користувач.' } })
    await confirmWhenReady()
    expect(await screen.findByText('План змінив інший користувач.')).toBeInTheDocument()
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
  })

  // The proposal §10: someone saved the load while the draft was being
  // made — the review says who, once.
  it('says in the review who changed the load since this page read it', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    loadApi.fetchLoadPlan.mockResolvedValue(
      loadPlan({ version: 2, loads: [300, ...Array(23).fill(null)], savedAt: '2026-10-07T16:10:00Z', by: 'О. Петренко' }),
    )
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 300 }))
    const reads = api.fetchDeskState.mock.calls.length
    const reserves = vi.mocked(fetchOffgridReserve).mock.calls.length
    openReview()
    expect(await screen.findByText('Споживання змінив О. Петренко о 19:10. Перевірка вже рахує з ним.')).toBeInTheDocument()
    // The state and the power block are read again with the new load.
    await waitFor(() => expect(api.fetchDeskState.mock.calls.length).toBeGreaterThan(reads))
    await waitFor(() => expect(vi.mocked(fetchOffgridReserve).mock.calls.length).toBeGreaterThan(reserves))

    fireEvent.click(screen.getByRole('button', { name: 'Закрити чернетку' }))
    const fetched = loadApi.fetchLoadPlan.mock.calls.length
    openReview()
    await waitFor(() => expect(loadApi.fetchLoadPlan.mock.calls.length).toBeGreaterThan(fetched))
    await act(async () => {})
    expect(screen.queryByText(/^Споживання змінив/)).toBeNull()
  })

  // The proposal §5: saving the load leaves the engineer's draft alone.
  it('saves the load apart from the draft and says the draft is not applied', async () => {
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 2, overwritten: [], previous: [{ ts: ts(0), kw: null }], issues: [] })
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 300 }))
    typeLoad('300')
    save()
    expect(
      await screen.findByText('Споживання збережено: 19:00–20:00 — 300 кВт. План перераховано. Дії в чернетці ще не застосовано.'),
    ).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledWith('ze', 1, [{ ts: ts(0), kw: 300 }])
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(readDraft('ze')?.working.commands[0]?.type).toBe('hold')
    expect(api.confirmDraft).not.toHaveBeenCalled()

    // «Скасувати» takes the action off and leaves the saved load as it is.
    undoDraft()
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()
    expect(loadField()).toHaveValue('300')
  })

  // --- «Планування споживання»: readOnly with control.load ---------------

  it('load planner: the load field and «Зберегти», no actions, no draft', async () => {
    const { container } = render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    expect(screen.getByText('Тут ви задаєте очікуване споживання. Дії УЗЕ змінюють інженер-керування й адміністратор.')).toBeInTheDocument()
    expect(screen.queryByText(/^Лише перегляд/)).toBeNull()
    expect(screen.getByLabelText('Початок ручного інтервалу')).toBeInTheDocument()
    expect(screen.getByLabelText('Кінець ручного інтервалу')).toBeInTheDocument()
    expect(loadField()).toHaveValue('')
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()
    expect(screen.queryByLabelText('Що потрібно зробити')).toBeNull()
    expect(screen.queryByText('Обмеження на всі години плану')).toBeNull()
    expect(draftLine()).toBeNull()
    expect(screen.queryByRole('button', { name: 'Переглянути чернетку →' })).toBeNull()
    expect(container.querySelector('[data-mark="plan-ess"]')).toBeNull()

    // The try: on the chart through the load preview, not the draft's.
    typeLoad('300')
    expect(screen.getByText(TRY_NOTE)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeEnabled()
    await waitFor(() => expect(loadApi.previewLoadPlan).toHaveBeenCalled())
    expect(loadApi.previewLoadPlan.mock.lastCall?.[1]).toEqual([{ ts: ts(0), kw: 300 }])
    expect(api.previewDraft).not.toHaveBeenCalled()
    expect(draftLine()).toBeNull()

    // A new «До» keeps the figure and the try follows the hours.
    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '2' } })
    expect(loadField()).toHaveValue('300')
    await waitFor(() => expect(loadApi.previewLoadPlan.mock.lastCall?.[1]).toEqual([{ ts: ts(0), kw: 300 }, { ts: ts(1), kw: 300 }]))
    // Another «Від» drops it.
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '3' } })
    expect(loadField()).toHaveValue('')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    expect(loadApi.saveLoadPlan).not.toHaveBeenCalled()
  })

  it('load planner: saves the load at once and puts it back as it was', async () => {
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    typeLoad('300')
    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 2, overwritten: [], previous: [{ ts: ts(0), kw: null }], issues: [] })
    loadApi.fetchLoadPlan.mockResolvedValue(loadPlan({ version: 2, loads: [300, ...Array(23).fill(null)], savedAt: '2026-10-07T16:15:00Z', by: 'me@x' }))
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 300 }))
    save()
    expect(await screen.findByText('Споживання збережено: 19:00–20:00 — 300 кВт. План перераховано.')).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(1)
    expect(loadApi.saveLoadPlan).toHaveBeenCalledWith('ze', 1, [{ ts: ts(0), kw: 300 }])
    expect(loadField()).toHaveValue('300')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    expect(screen.getByText('Задано 300 кВт. 0 — споживання немає.')).toBeInTheDocument()
    expect(screen.getByText('споживання збережено 19:15 · me@x')).toBeInTheDocument()

    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 3, overwritten: [], previous: [{ ts: ts(0), kw: 300 }], issues: [] })
    api.fetchDeskState.mockResolvedValue(deskState())
    fireEvent.click(screen.getByRole('button', { name: 'Повернути як було' }))
    expect(await screen.findByText('Споживання повернуто як було: 19:00–20:00. План перераховано.')).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(2)
    expect(loadApi.saveLoadPlan).toHaveBeenLastCalledWith('ze', 2, [{ ts: ts(0), kw: null }])
    expect(screen.queryByRole('button', { name: 'Повернути як було' })).toBeNull()
  })

  // The proposal §10: a colleague's change is named, and «Повернути як
  // було» puts back what the server says the hours held.
  it('load planner: names what a colleague set and puts back the server’s previous values', async () => {
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '3' } })
    typeLoad('300')
    const at = '2026-10-07T16:10:00Z'
    loadApi.saveLoadPlan.mockResolvedValue({
      status: 200,
      version: 2,
      overwritten: [
        { ts: ts(0), kw: 380, by: 'О. Петренко', at },
        { ts: ts(1), kw: 380, by: 'О. Петренко', at },
      ],
      previous: [
        { ts: ts(0), kw: 380 },
        { ts: ts(1), kw: 380 },
        { ts: ts(2), kw: 420 },
      ],
      issues: [],
    })
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 300, 1: 300, 2: 300 }))
    save()
    expect(
      await screen.findByText(
        'Споживання збережено: 19:00–22:00 — 300 кВт. План перераховано. Перед цим 19:00–21:00 змінив О. Петренко о 19:10 (було 380 кВт).',
      ),
    ).toBeInTheDocument()
    expect(loadApi.saveLoadPlan.mock.calls[0][2]).toEqual([0, 1, 2].map((i) => ({ ts: ts(i), kw: 300 })))

    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 3, previous: [] })
    fireEvent.click(screen.getByRole('button', { name: 'Повернути як було' }))
    await waitFor(() => expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(2))
    expect(loadApi.saveLoadPlan.mock.calls[1][2]).toEqual([
      { ts: ts(0), kw: 380 },
      { ts: ts(1), kw: 380 },
      { ts: ts(2), kw: 420 },
    ])
  })

  it('load planner: the issues of the new plan stand under the message', async () => {
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    typeLoad('2500')
    loadApi.saveLoadPlan.mockResolvedValue({
      status: 200,
      version: 2,
      previous: [{ ts: ts(0), kw: null }],
      issues: [{ hour: 0, text: 'імпорт 2 362 кВт перевищує ліміт 1 700 кВт', wanted_kw: null, p_kw: 0, source: 'network', blocking: true }],
    })
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 2500 }))
    save()
    expect(await screen.findByText(/^Споживання збережено: 19:00–20:00 — 2 500 кВт\./)).toBeInTheDocument()
    expect(screen.getByText('Із цим споживанням план не виконується повністю:')).toBeInTheDocument()
    expect(screen.getByText('19:00–20:00: імпорт 2 362 кВт перевищує ліміт 1 700 кВт')).toBeInTheDocument()
  })

  it('load planner: the same figure already in force sends nothing', async () => {
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 420 }))
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    expect(loadField()).toHaveValue('420')
    expect(screen.getByText('Задано 420 кВт. 0 — споживання немає.')).toBeInTheDocument()
    save()
    expect(screen.getByText('Без змін: на 19:00–20:00 уже 420 кВт.')).toBeInTheDocument()
    typeLoad('420')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    save()
    expect(screen.getByText('Без змін: на 19:00–20:00 уже 420 кВт.')).toBeInTheDocument()
    await act(async () => {})
    expect(loadApi.saveLoadPlan).not.toHaveBeenCalled()
  })

  // The proposal §5 «Межі»: the bound of each hour comes from the server;
  // the least of the hours chosen acts. More is not tried and not saved.
  it('load planner: more than the hour can take is not tried and not saved', async () => {
    const st = deskState()
    st.hours[8] = { ...st.hours[8], load_max_kw: 2564, load_max_kind: 'grid' }
    st.hours[9] = { ...st.hours[9], load_max_kw: 1598, load_max_kind: 'island' }
    st.hours[11] = { ...st.hours[11], load_max_kw: 1340, load_max_kind: 'usual' }
    st.site.load_max_7d_kw = 268
    api.fetchDeskState.mockResolvedValue(st)
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()

    typeLoad('3000')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    save()
    const grid = screen.getByText('Більше, ніж обʼєкт може взяти в ці години: до 2 564 кВт (імпорт, розряд УЗЕ і прогноз СЕС разом).')
    expect(grid).toHaveClass('d-error')

    // 19:00–21:00 takes 20:00 without the grid: its bound acts.
    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '2' } })
    typeLoad('2000')
    expect(screen.queryByText(TRY_NOTE)).toBeNull()
    save()
    expect(screen.getByText('Без мережі обʼєкт може взяти до 1 598 кВт (острів чи генератор з УЗЕ, разом із СЕС).')).toHaveClass('d-error')

    // No saved import limit: five times the 7-day most is a slip.
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '3' } })
    typeLoad('2000')
    save()
    expect(screen.getByText('Це в пʼять разів більше, ніж обʼєкт споживав за 7 днів (найбільше — 268 кВт). Схоже на помилку.')).toHaveClass('d-error')

    await new Promise((r) => setTimeout(r, 400))
    expect(loadApi.saveLoadPlan).not.toHaveBeenCalled()
    expect(loadApi.previewLoadPlan).not.toHaveBeenCalled()
  })

  it('load planner: past twice the 7-day most asks for «Зберегти» again', async () => {
    const st = deskState()
    st.site.load_max_7d_kw = 268
    api.fetchDeskState.mockResolvedValue(st)
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    const ask = 'Це більше ніж удвічі від того, що обʼєкт споживав за 7 днів (найбільше — 268 кВт). Якщо це правда, натисніть «Зберегти» ще раз.'

    typeLoad('1000')
    save()
    expect(screen.getByText(ask)).toBeInTheDocument()
    await act(async () => {})
    expect(loadApi.saveLoadPlan).not.toHaveBeenCalled()

    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 2, previous: [{ ts: ts(0), kw: null }], issues: [] })
    const saved = withLoads({ 0: 1000 })
    saved.site.load_max_7d_kw = 268
    api.fetchDeskState.mockResolvedValue(saved)
    save()
    expect(await screen.findByText('Споживання збережено: 19:00–20:00 — 1 000 кВт. План перераховано.')).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledWith('ze', 1, [{ ts: ts(0), kw: 1000 }])

    // The saved 1 000 does not raise the bound: 600 asks again.
    typeLoad('600')
    save()
    expect(screen.getByText(ask)).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(1)
  })

  it('load planner: a failed save is red and has no «Повернути як було»', async () => {
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    typeLoad('300')
    loadApi.saveLoadPlan.mockResolvedValue({ status: 500 })
    save()
    const failed = await screen.findByText('Не вдалося зберегти: відповідь сервера 500. Спробуйте ще раз.')
    expect(failed).toHaveClass('d-error')
    expect(screen.queryByRole('button', { name: 'Повернути як було' })).toBeNull()
    expect(screen.queryByText(/^Споживання збережено/)).toBeNull()

    loadApi.saveLoadPlan.mockRejectedValue(new TypeError('Failed to fetch'))
    save()
    expect(await screen.findByText('Не вдалося зберегти: немає звʼязку із сервером. Спробуйте ще раз.')).toHaveClass('d-error')
    expect(screen.queryByRole('button', { name: 'Повернути як було' })).toBeNull()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(2)
  })

  it('load planner: a figure with a comma, saved once on a double Enter, said for its hours only', async () => {
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    typeLoad('420,5')
    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 2, previous: [{ ts: ts(0), kw: null }], issues: [] })
    api.fetchDeskState.mockResolvedValue(withLoads({ 0: 420.5 }))
    fireEvent.keyDown(loadField(), { key: 'Enter' })
    fireEvent.keyDown(loadField(), { key: 'Enter' })
    expect(await screen.findByText('Споживання збережено: 19:00–20:00 — 420,5 кВт. План перераховано.')).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledTimes(1)
    expect(loadApi.saveLoadPlan).toHaveBeenCalledWith('ze', 1, [{ ts: ts(0), kw: 420.5 }])

    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '3' } })
    expect(screen.queryByText(/^Споживання збережено/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Повернути як було' })).toBeNull()
  })

  it('load planner: says in words what is in force in the hours chosen', async () => {
    const st = withLoads({ 1: 420 })
    st.hours[8] = { ...st.hours[8], load_estimate_kw: 254 }
    st.hours[9] = { ...st.hours[9], load_estimate_kw: 254 }
    api.fetchDeskState.mockResolvedValue(st)
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    expect(screen.getByText('Зараз — оцінка ≈ 254 кВт: середнє за минулі 7 днів, на графіку пунктиром. 0 — споживання немає.')).toBeInTheDocument()
    expect(loadField()).toHaveValue('')
    expect(screen.queryByRole('button', { name: /^Очистити/ })).toBeNull()

    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '2' } })
    expect(screen.getByText('Різні: задано 420 кВт, решта — оцінка ≈ 254 кВт. 0 — споживання немає.')).toBeInTheDocument()
    expect(loadField()).toHaveValue('')
    expect(screen.getByRole('button', { name: 'Очистити — повернути оцінку за 7 днів' })).toBeInTheDocument()
  })

  it('load planner: clearing where the plan takes no estimate says the plan stops there', async () => {
    api.fetchDeskState.mockResolvedValue(withLoads({ 4: 250 }))
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '4' } })
    expect(loadField()).toHaveValue('250')
    expect(screen.getByText('Задано 250 кВт. 0 — споживання немає.')).toBeInTheDocument()
    loadApi.saveLoadPlan.mockResolvedValue({ status: 200, version: 2, previous: [{ ts: ts(4), kw: 250 }], issues: [] })
    api.fetchDeskState.mockResolvedValue(deskState())
    fireEvent.click(screen.getByRole('button', { name: 'Очистити — оцінки тут немає, план обірветься о 23:00' }))
    expect(
      await screen.findByText(/^Споживання очищено: 23:00 – завтра 00:00\. Оцінки з 23:00 немає: план там обривається, далі — самоспоживання\./),
    ).toBeInTheDocument()
    expect(loadApi.saveLoadPlan).toHaveBeenCalledWith('ze', 1, [{ ts: ts(4), kw: null }])
    expect(screen.queryByRole('button', { name: /^Очистити/ })).toBeNull()
    expect(screen.getByRole('button', { name: 'Повернути як було' })).toBeInTheDocument()
  })

  it('load planner: without the load in force read, «Зберегти» sends nothing', async () => {
    loadApi.fetchLoadPlan.mockRejectedValue(new Error('планове споживання: 500'))
    render(<DispatchDesk site="ze" readOnly canLoad />)
    await opened()
    typeLoad('300')
    save()
    expect(screen.getByText('Не вдалося прочитати чинне споживання. Оновіть сторінку.')).toBeInTheDocument()
    await act(async () => {})
    expect(loadApi.saveLoadPlan).not.toHaveBeenCalled()
  })

  // The proposal §3 п. 10, §12 п. 3: the estimate warning is for the hours
  // without the grid; «Ввести споживання» takes those hours and the field.
  it('«Ввести споживання» takes the warning’s hours and puts the cursor in the load field', async () => {
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp([outage(ts(1), ts(3))]))
    const est = knownFirstHour()
    for (const i of [1, 2, 3]) est.hours[i] = { ...est.hours[i], load_kw: 254, load_estimated: true }
    est.issues = [
      { hour: 1, text: '20:00–22:00: споживання — оцінка, середнє за 7 днів', wanted_kw: null, p_kw: 0, source: 'network', blocking: false, outage: true, kind: 'load_estimate' },
    ]
    api.previewDraft.mockResolvedValue({ start_hour: '2026-10-07T16:00:00Z', result: est })
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    openReview()
    const warnings = await screen.findByLabelText('Попередження')
    fireEvent.click(within(warnings).getByRole('button', { name: 'Ввести споживання' }))
    expect(screen.getByText('Інтервал · 20:00–22:00 · 2 год')).toBeInTheDocument()
    expect(screen.queryByLabelText('Підтвердження чернетки')).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(loadField()))
  })

  // --- view only: readOnly without control.load --------------------------

  it('shows the plan in force without the panel when view only', async () => {
    const draft = {
      start_hour: '2026-10-07T16:00:00Z',
      base_version: 0,
      working: { loads: [200, ...Array(23).fill(null)], commands: [{ type: 'hold' as const, value: 0, id: 'h0' }, ...Array(23).fill(null)], cfg },
      history: [],
    }
    writeDraft('ze', draft)
    const { container } = render(<DispatchDesk site="ze" readOnly onOpenReport={() => {}} />)
    await opened()
    // An operator works in real time: no day, no report, no plan and fact.
    for (const name of ['Звіт за день', 'План і факт без мережі', 'Previous period']) expect(screen.queryByRole('button', { name })).toBeNull()
    expect(
      screen.getByText(
        'Лише перегляд: споживання задають «Планування споживання», інженер-керування й адміністратор; дії УЗЕ — інженер-керування й адміністратор.',
      ),
    ).toBeInTheDocument()
    expect(screen.queryByText(/^Тут ви задаєте/)).toBeNull()
    expect(container.querySelector('[data-mark="plan-ess"]')).toBeNull()
    expect(screen.queryByLabelText('Споживання для вибраних годин')).toBeNull()
    expect(screen.queryByLabelText('Що потрібно зробити')).toBeNull()
    expect(screen.queryByLabelText('Початок ручного інтервалу')).toBeNull()
    for (const name of ['Зберегти', 'Переглянути чернетку →', 'Скасувати останню зміну чернетки']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    expect(draftLine()).toBeNull()
    // The SOC line under the chart stands in for the panel's result.
    expect(screen.getByText('SOC · 19:00–20:00')).toBeInTheDocument()
    // Someone else's draft in this browser stays as it was.
    expect(readDraft('ze')).toEqual(draft)
    // The viewer sees the plan in force, not a preview of anything.
    expect(container.querySelector('[data-command-status="draft"]')).toBeNull()
    expect(container.querySelector('[data-command-status="preview"]')).toBeNull()
    expect(screen.getByLabelText('План на контролері')).toBeInTheDocument()
    expect(screen.getByText('споживання — оцінка за 7 днів')).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 400))
    expect(api.previewDraft).not.toHaveBeenCalled()
    expect(loadApi.previewLoadPlan).not.toHaveBeenCalled()
  })

  // --- outages, the power block ------------------------------------------

  // §10.4 п. 1–2: the schedule's outages are banded on the chart and read
  // «без мережі» in the action row. «Інтервал» (рішення 03.12.2026): no
  // power command on their hours; a span over both goes on the grid's.
  it('bands the outages of the schedule; their hours take no power command', async () => {
    vi.mocked(fetchOffgridReserve).mockResolvedValue(reserveResp([outage('2026-10-07T16:00:00Z', '2026-10-07T18:00:00Z')]))
    const { container } = render(<DispatchDesk site="ze" />)
    await opened()
    await waitFor(() => expect(container.querySelectorAll('[data-mark="outage-plan"]').length).toBe(2))
    expect(container.querySelector('[data-offgrid="true"]')).not.toBeNull()
    const why = 'на ці години заплановано відключення: в острові потужність УЗЕ не задається'
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт — недоступно: ' + why })).toBeDisabled()
    expect(screen.getByRole('option', { name: 'AUTO' })).not.toBeDisabled()
    choose('hold')
    expect(screen.getByText('Недоступно: ' + why + '.')).toBeInTheDocument()
    expect(draftLine()).toBeNull()
    expect(readDraft('ze')).toBeNull()

    fireEvent.change(screen.getByLabelText('Кінець ручного інтервалу'), { target: { value: '4' } })
    expect(screen.getByText(txt('19:00–21:00 без мережі: команда діятиме з 21:00'))).toBeInTheDocument()
    expect(screen.queryByText(/^Недоступно:/)).toBeNull()
    choose('hold')
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(readDraft('ze')?.working.commands.slice(0, 4).map((c) => c?.type ?? null)).toEqual([null, null, 'hold', 'hold'])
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
    // Eight history hours of fact solid, then the estimate at hour 0 dashed
    // (the proposal §3 п. 2: «Споживання, пунктир — оцінка»).
    expect(container.querySelector('[data-mark="load"]')?.getAttribute('d')?.match(/L/g)?.length).toBe(7)
    expect(container.querySelector('[data-mark="load-estimate"]')?.getAttribute('d')?.match(/L/g)?.length).toBe(1)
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
    choose('hold')
    expect(await screen.findByText('за чернеткою, не застосовано')).toBeInTheDocument()
    expect(screen.getByText('Не вистачить')).toBeInTheDocument()
    expect(screen.getByText(txt('Заряд на 10:00 за планом')).closest('.og-f')).toHaveTextContent('25 %')
  })

  // ems_offgrid_advice.md §10.5 п. 4: the margin is added by the plan, so
  // the load is entered without one — said by the field, with the site's,
  // only while hours without the grid are chosen (the proposal §5).
  it('says by the load field that the margin is added for the hours without the grid', async () => {
    vi.mocked(fetchOffgridReserve).mockResolvedValue({
      ...reserveResp([outage('2026-10-07T16:00:00Z', '2026-10-07T17:00:00Z')]),
      settings: { apply: true, outage_error_margin_pct: 20 },
    } as unknown as OffgridReserveResponse)
    render(<DispatchDesk site="ze" />)
    const margin = 'Вводьте очікуване споживання без запасу: на години без мережі система сама додає 20 %.'
    expect(await screen.findByText(margin)).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '2' } })
    expect(screen.queryByText(margin)).toBeNull()
  })

  // ems_offgrid_advice.md §10.1, state 3: the outage is marked on the
  // chart; plan and fact opens from the heading; «На контролері» folds into
  // one line at the bottom. «Інтервал» (рішення 03.12.2026): the current
  // hour takes no power command while the island lasts, the hours after it
  // any, into the draft at once.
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
    await opened()
    // The hour's details: the live one, not the hidden ones that hold the height.
    const details = container.querySelector('.d-inspect-stack')?.firstElementChild as HTMLElement
    expect(within(details).getByText(/не виконується: острів триває/)).toBeInTheDocument()
    expect(loadField()).toBeInTheDocument()
    // The list counts only the hours an action acts in (the proposal §13):
    // the draft's pause waits out the island, so AUTO; power commands are
    // closed now, with why.
    expect(action()).toHaveValue('auto')
    const why = ' — недоступно: зараз острів: потужність УЗЕ не задається'
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт' + why })).toBeDisabled()
    expect(screen.getByRole('option', { name: 'Покривати споживання з УЗЕ' + why })).toBeDisabled()
    expect(screen.getByRole('option', { name: 'AUTO' })).not.toBeDisabled()
    expect(container.querySelector('[data-mark="offgrid"]')).not.toBeNull()
    expect(container.innerHTML).toContain('без мережі · кінець невідомий')
    fireEvent.change(screen.getByLabelText('Початок ручного інтервалу'), { target: { value: '2' } })
    expect(screen.getByRole('option', { name: 'Пауза · 0 кВт' })).not.toBeDisabled()
    choose('hold')
    expect(readDraft('ze')?.working.commands[2]?.type).toBe('hold')
    expect(screen.getByText('Чернетка: 2 зміни')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'План і факт без мережі' }))
    expect(await screen.findByText(/План і факт 2026-10-01 … 2026-10-08: відключень 0/)).toBeInTheDocument()
    const applied = screen.getByLabelText('План на контролері')
    expect(within(applied).getByText('тінь')).toBeInTheDocument()
    expect(within(applied).getByText('керує Encombi')).toBeInTheDocument()
  })

  // --- heading, chart, the past, «На контролері» -------------------------

  it('links the day report only when economics is readable', async () => {
    const open = vi.fn()
    const { unmount } = render(<DispatchDesk site="ze" onOpenReport={open} />)
    await opened()
    fireEvent.click(screen.getByRole('button', { name: 'Звіт за день' }))
    expect(open).toHaveBeenCalledWith('2026-10-07')
    unmount()

    render(<DispatchDesk site="ze" />)
    await opened()
    expect(screen.queryByRole('button', { name: 'Звіт за день' })).toBeNull()
  })

  // ems_plan_block_client.md §15.1 п.1, п.3–6: no «План на контролері»;
  // every line its own legend row, a click hides it for this user and site,
  // kept in his profile; «показати все» brings the default back.
  it('the legend: no plan on the controller, a row hides its line, kept for the user', async () => {
    api.fetchPlanView.mockResolvedValue(['price'])
    const { container } = render(<DispatchDesk site="ze" />)
    await opened()
    expect(container.querySelector('[data-mark="plan-ess"]')).toBeNull()
    expect(container.querySelector('[data-mark="plan-soc"]')).toBeNull()
    expect(screen.queryByText(/План на контролері/)).toBeNull()
    const legend = screen.getByRole('group', { name: 'Показники на графіку' })
    await waitFor(() => expect(within(legend).getByRole('button', { name: 'РДН' })).toHaveAttribute('aria-pressed', 'false'))
    expect(within(legend).getByRole('button', { name: 'СЕС, прогноз' })).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(within(legend).getByRole('button', { name: 'Споживання, оцінка' }))
    expect(api.savePlanView).toHaveBeenLastCalledWith('ze', ['price', 'load_estimate'])
    expect(within(legend).getByRole('button', { name: 'Споживання, оцінка' })).toHaveAttribute('aria-pressed', 'false')
    fireEvent.click(within(legend).getByRole('button', { name: 'показати все' }))
    expect(api.savePlanView).toHaveBeenLastCalledWith('ze', [])
    expect(within(legend).queryByRole('button', { name: 'показати все' })).toBeNull()
  })

  it('opens a past day read-only and returns to the draft', async () => {
    api.fetchDeskDay.mockResolvedValue({ site_id: 'ze', timezone: 'Europe/Kyiv', date: '2026-10-06', site: deskState().site, hours: [] })
    render(<DispatchDesk site="ze" />)
    await opened()
    choose('hold')
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()

    // The dashboard date picker: «‹» from today opens yesterday read-only.
    fireEvent.click(screen.getByRole('button', { name: 'Previous period' }))
    expect(await screen.findByText('За цей день немає даних.')).toBeInTheDocument()
    expect(api.fetchDeskDay.mock.calls[0][1]).toBe('2026-10-06')
    expect(screen.queryByLabelText('Що потрібно зробити')).toBeNull()
    expect(screen.queryByLabelText('Споживання для вибраних годин')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '← До пульта' }))
    await opened()
    expect(screen.getByText('Чернетка: 1 зміна')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Переглянути чернетку →' })).toBeEnabled()
  })

  it('shows what the controller holds', async () => {
    const state = deskState(1)
    state.applied.confirmed_at = '2026-10-07T16:00:00Z'
    state.applied.confirmed_by = 'op@x'
    api.fetchDeskState.mockResolvedValue(state)
    loadApi.fetchLoadPlan.mockResolvedValue(
      loadPlan({ version: 4, loads: [300, ...Array(23).fill(null)], savedAt: '2026-10-07T16:10:00Z', by: 'О. Петренко' }),
    )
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
    expect(await screen.findByText('споживання збережено 19:10 · О. Петренко')).toBeInTheDocument()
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

  it('dates the saved load in «На контролері» when it is not today', async () => {
    loadApi.fetchLoadPlan.mockResolvedValue(
      loadPlan({ version: 4, loads: [300, ...Array(23).fill(null)], savedAt: '2026-10-05T11:32:00Z', by: 'О. Петренко' }),
    )
    render(<DispatchDesk site="ze" />)
    expect(await screen.findByText('споживання збережено 05.10 14:32 · О. Петренко')).toBeInTheDocument()
  })
})

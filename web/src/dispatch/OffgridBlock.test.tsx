import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ fetchOffgridReserve: vi.fn(), fetchOffgridAdvice: vi.fn(), fetchOffgridOutages: vi.fn() }))
vi.mock('./offgridClient', () => api)

import { OffgridBlock } from './OffgridBlock'

const settings = {
  apply: false,
  island_soc_floor_pct: 20,
  outage_reserve_max_pct: 90,
  outage_error_margin_pct: 20,
  extra_stop_threshold_uah: 1000,
  generator_min_kw: 220,
  generator_target_kw: 480,
  generator_rated_kw: 734,
  island_power_max_kw: 576,
  generator_switch_soc_pct: 30,
}

const noAdvice = { site_id: 'ze', now: '', timezone: 'Europe/Kyiv', live: { online: true, mode: 'grid' } }

describe('OffgridBlock', () => {
  beforeEach(() => {
    api.fetchOffgridReserve.mockReset()
    api.fetchOffgridAdvice.mockReset()
    api.fetchOffgridOutages.mockReset()
    api.fetchOffgridAdvice.mockResolvedValue(noAdvice)
  })

  it('shows the charge for each outage and whether the plan holds it', async () => {
    api.fetchOffgridReserve.mockResolvedValue({
      site_id: 'ze',
      now: '2026-11-27T06:00:00Z',
      timezone: 'Europe/Kyiv',
      settings,
      reserves: [
        { start: '2026-11-27T08:00:00Z', end: '2026-11-27T10:00:00Z', kind: 'schedule', hours: [], source: 'plan', error_margin_pct: 20, need_kwh: 720, target_pct: 61.9, short: false },
        {
          start: '2026-11-27T12:00:00Z', end: '2026-11-27T18:00:00Z', kind: 'schedule', hours: [], source: 'avg7d', error_margin_pct: 20,
          need_kwh: 3600, target_pct: 90, short: true, runs_out_at: '2026-11-27T14:00:00Z',
        },
      ],
    })
    render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/^27\.11, 10:00–12:00/)).toBeInTheDocument()
    expect(screen.getByText('61.9 %')).toBeInTheDocument()
    expect(screen.getByText(/план енергетика, \+20 % на помилку плану/)).toBeInTheDocument()
    expect(screen.getByText(/батареї вистачить приблизно до 16:00, далі потрібен генератор/)).toBeInTheDocument()
    expect(screen.getAllByText(/у плані: лише показ/)).toHaveLength(2)
  })

  it('shows the advice, the power at hand and plan against fact on demand', async () => {
    api.fetchOffgridReserve.mockResolvedValue({ site_id: 'ze', now: '', timezone: 'Europe/Kyiv', settings, reserves: [] })
    api.fetchOffgridAdvice.mockResolvedValue({
      ...noAdvice,
      now: '2026-11-27T08:00:00Z',
      live: { online: true, mode: 'island', soc_pct: 60 },
      available: { island_kw: 626, generator_kw: 1534, autonomy_now_min: 165, start_generator_by: '2026-11-27T10:31:00Z' },
      outage: {
        start: '2026-11-27T08:00:00Z', end: '2026-11-27T16:00:00Z', kind: 'schedule', final: true, soc_pct: 60,
        recharge_uah_per_kwh: 5, recharge_estimated: true,
        advice: {
          recommended: 'C',
          why: 'найдешевший із можливих',
          variants: [
            { id: 'A', label: 'Острів на все відключення', feasible: false, why: 'заряду не вистачить до кінця', cost_uah: null, fuel_l: 0, stops: 2, end_soc_pct: 0 },
            { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 34320, fuel_l: 624, stops: 2, end_soc_pct: 60 },
            { id: 'C', label: 'Острів, потім генератор', feasible: true, cost_uah: 29521, fuel_l: 490, stops: 3, end_soc_pct: 30, switch_at: '2026-11-27T09:43:00Z' },
          ],
        },
      },
    })
    api.fetchOffgridOutages.mockResolvedValue({
      site_id: 'ze', from: '2026-11-01', to: '2026-11-28', timezone: 'Europe/Kyiv', error_margin_pct: 20,
      summary: { outages: 1, unscheduled: 0, hours_offgrid: 2, fuel_l: 57, fuel_uah: 3180, cost_fact_uah: 4180, cost_advised_uah: 3900, with_plan: 1 },
      records: [
        {
          kind: 'schedule', happened: true, start: '2026-11-15T08:30:00Z', end: '2026-11-15T10:15:00Z', sequence: ['острів', 'генератор'],
          minutes_generator: 55, minutes_island: 50, minutes_blackout: 4, stops: 3, gen_kwh: 220, gen_below_min_minutes: 15, fuel_l: 57,
          fuel_uah: 3180, ess_kwh: 200, load_fact_kwh: 470, load_plan_kwh: 437.5, deviation_pct: 7.4, cost_fact_uah: 4180, advised: 'C',
        },
      ],
    })
    render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/Острів зараз: до 626 кВт/)).toBeInTheDocument()
    expect(screen.getByText(/генератор запускати не пізніше 12:31/)).toBeInTheDocument()
    expect(screen.getByText(/C\. Острів, потім генератор — порада/)).toBeInTheDocument()
    expect(screen.getByText(/неможливо: заряду не вистачить/)).toBeInTheDocument()
    expect(screen.getByText(/генератор з 11:43/)).toBeInTheDocument()
    expect(screen.getByText(/\(оцінка\)/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'План і факт за місяць →' }))
    expect(await screen.findByText(/відключень 1 \(поза графіком 0\)/)).toBeInTheDocument()
    expect(screen.getByText(/острів → генератор/)).toBeInTheDocument()
    expect(screen.getByText(/проти плану 437.5 \(7.4 %\)/)).toBeInTheDocument()
  })

  // ze 29.11 19:43: «генератор не пізніше 18:01» (the next day) next to
  // advice with no generator. The line belongs to an outage under way
  // whose advice runs the generator, with the date when not today.
  it('shows «генератор не пізніше» only for generator advice, dated', async () => {
    api.fetchOffgridReserve.mockResolvedValue({ site_id: 'ze', now: '', timezone: 'Europe/Kyiv', settings, reserves: [] })
    const variants = [
      { id: 'A', label: 'Острів на все відключення', feasible: true, cost_uah: 900, fuel_l: 0, stops: 2, end_soc_pct: 70 },
      { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 9000, fuel_l: 300, stops: 2, end_soc_pct: 86 },
      { id: 'C', label: 'Острів, потім генератор', feasible: true, cost_uah: 5000, fuel_l: 100, stops: 3, end_soc_pct: 30 },
    ]
    const live = (recommended: string, mode: string) => ({
      ...noAdvice,
      now: '2026-11-29T17:43:00Z',
      live: { online: true, mode, soc_pct: 86 },
      available: { island_kw: 576, generator_kw: 1598, autonomy_now_min: 1352, start_generator_by: '2026-11-30T16:01:00Z' },
      outage: {
        start: '2026-11-29T16:00:00Z', end: '2026-11-29T18:00:00Z', kind: 'schedule', final: true, soc_pct: 86,
        recharge_uah_per_kwh: 5, recharge_estimated: false, advice: { recommended, variants },
      },
    })
    api.fetchOffgridAdvice.mockResolvedValue(live('A', 'island'))
    const { unmount } = render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/Острів зараз: до 576 кВт · з генератором: до 1/)).toBeInTheDocument()
    expect(screen.queryByText(/не пізніше/)).not.toBeInTheDocument()
    unmount()

    api.fetchOffgridAdvice.mockResolvedValue(live('C', 'island'))
    const second = render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/генератор запускати не пізніше 30\.11, 18:01/)).toBeInTheDocument()
    second.unmount()

    api.fetchOffgridAdvice.mockResolvedValue(live('C', 'grid'))
    render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/Острів зараз/)).toBeInTheDocument()
    expect(screen.queryByText(/не пізніше/)).not.toBeInTheDocument()
  })

  it('names the charge at the start as the required one, next to the charge now', async () => {
    api.fetchOffgridReserve.mockResolvedValue({
      site_id: 'ze', now: '', timezone: 'Europe/Kyiv', settings,
      reserves: [{ start: '2026-11-30T10:00:00Z', end: '2026-11-30T12:00:00Z', kind: 'schedule', hours: [], source: 'avg7d', error_margin_pct: 20, need_kwh: 206, target_pct: 32, short: false }],
    })
    api.fetchOffgridAdvice.mockResolvedValue({ ...noAdvice, live: { online: true, mode: 'grid', soc_pct: 86 } })
    render(<OffgridBlock site="ze" />)
    expect(await screen.findByText(/потрібно на початок/)).toBeInTheDocument()
    expect(screen.getByText(/зараз 86 %/)).toBeInTheDocument()
    expect(screen.queryByText(/заряд на початок/)).not.toBeInTheDocument()
  })
})

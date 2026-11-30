import { describe, expect, it } from 'vitest'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, OutageReserve } from './offgridClient'
import {
  actionOf,
  benefitText,
  closedForPower,
  lastsTone,
  offTheGrid,
  outageBands,
  outageCommandError,
  outageHours,
  powerState,
  priceOfChoice,
  shortOutages,
  verdict,
} from './power'

const TZ = 'Europe/Kyiv'
const now = new Date('2026-11-29T17:43:00Z') // 19:43 in Kyiv

const sp = (over: Partial<EdgeSupply> = {}): EdgeSupply => ({
  mode: 'grid',
  mode_label: 'Мережа',
  mode_since: '2026-11-29T06:05:00Z',
  switch: 'pq',
  switch_label: 'PQ',
  ess_mode: 'pq',
  ess_mode_label: 'PQ',
  controller: 'encombi',
  controller_label: 'Encombi',
  gen_min_pct: 30,
  gen_best_pct: [60, 70],
  soc_floor_pct: 20,
  ...over,
})

const status = (online: boolean, s?: EdgeSupply) =>
  ({ site_id: 'ze', heartbeat: { online, buffer_pending: 0 }, manifest: { state: 'applied' }, health: { supply: s } }) as unknown as EdgeSiteStatus

const reserve = (over: Partial<OutageReserve> = {}): OutageReserve => ({
  start: '2026-11-30T10:00:00Z',
  end: '2026-11-30T12:00:00Z',
  kind: 'schedule',
  hours: [],
  source: 'avg7d',
  error_margin_pct: 20,
  need_kwh: 206,
  target_pct: 32,
  short: false,
  ...over,
})

const advice = (recommended: 'A' | 'B' | 'C', over: Partial<Advice> = {}): Advice => ({
  recommended,
  variants: [
    { id: 'A', label: 'Острів на все відключення', feasible: true, cost_uah: 900, fuel_l: 0, stops: 2, end_soc_pct: 70 },
    { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 9000, fuel_l: 300, stops: 2, end_soc_pct: 86 },
    { id: 'C', label: 'Острів, потім генератор', feasible: true, cost_uah: 5000, fuel_l: 100, stops: 3, end_soc_pct: 30, switch_at: '2026-11-30T15:00:00Z' },
  ],
  ...over,
})

describe('power state', () => {
  it('picks one of the three states, or no link', () => {
    expect(powerState(status(false, sp()), [reserve()], now)).toBe('nolink')
    expect(powerState(status(true, sp()), [], now)).toBe('grid')
    expect(powerState(status(true, sp()), [reserve()], now)).toBe('ahead')
    expect(powerState(status(true, sp({ mode: 'island' })), [], now)).toBe('off')
    // An outage of the schedule already over is not «ahead».
    expect(powerState(status(true, sp()), [reserve({ end: '2026-11-29T16:00:00Z' })], now)).toBe('grid')
  })

  // ze 27–28.11: half a minute into a blackout the generator meter falls
  // silent and the mode reads «невідомо»; the inputs still show no grid.
  it('takes «невідомо» with fresh inputs and no grid as off the grid', () => {
    const inputs = { t1: false, t2: false, rn1: false, rn2: false, section: true, ess: true }
    expect(offTheGrid(sp({ mode: 'unknown', inputs }))).toBe(true)
    expect(offTheGrid(sp({ mode: 'unknown', inputs: { ...inputs, t1: true, rn1: true } }))).toBe(false)
    expect(offTheGrid(sp({ mode: 'unknown' }))).toBe(false)
  })
})

describe('tiles', () => {
  it('colours «На скільки вистачить» by the end of the outage', () => {
    expect(lastsTone(1352, '2026-11-29T18:00:00Z', now)).toBe('ok')
    expect(lastsTone(10, '2026-11-29T18:00:00Z', now)).toBe('err')
    expect(lastsTone(90, '2026-11-29T20:00:00Z', now)).toBe('warn')
    expect(lastsTone(300, undefined, now)).toBe('ok')
    expect(lastsTone(200, undefined, now)).toBe('warn')
    expect(lastsTone(40, undefined, now)).toBe('err')
    expect(lastsTone(undefined, undefined, now)).toBe('plain')
  })

  it('says the advice as one action, the generator time dated when not today', () => {
    const a = advice('C')
    expect(actionOf(a.variants[0], undefined, TZ, now)).toBe('Лишатись в острові')
    expect(actionOf(a.variants[1], undefined, TZ, now)).toBe('Перейти на генератор зараз')
    expect(actionOf(a.variants[2], '2026-11-30T16:01:00Z', TZ, now)).toBe('Запустити генератор не пізніше 30.11, 18:01')
    expect(actionOf(a.variants[2], '2026-11-29T19:00:00Z', TZ, now)).toBe('Запустити генератор не пізніше 21:00')
  })

  it('sets the advice against the cheapest other way, in hryvnias', () => {
    expect(benefitText(advice('A'))).toBe('дешевше на 4\u00a0100 грн, ніж «Острів, потім генератор»')
    expect(benefitText(advice('B'))).toMatch(/^дорожче на 8\u00a0100 грн, ніж «Острів на все відключення», зате менше зупинок/)
    expect(benefitText(undefined)).toBe('')
  })
})

describe('price of choice', () => {
  it('opens the variants only when the advice costs something but money', () => {
    expect(priceOfChoice(advice('A'))).toBe(false)
    expect(priceOfChoice(advice('C'))).toBe(true) // one stop more than A and B
    expect(priceOfChoice(advice('A', { limit_load_kw: 734 }))).toBe(true)
    const below = advice('B')
    below.variants[1].notes = ['генератор працюватиме нижче мінімуму']
    expect(priceOfChoice(below)).toBe(true)
    const tooMuch = advice('B')
    tooMuch.variants[0] = { ...tooMuch.variants[0], feasible: false, why: 'споживання 610 кВт вище потужності острова 576 кВт' }
    expect(priceOfChoice(tooMuch)).toBe(true)
  })
})

describe('verdict', () => {
  it('answers whether the battery covers the outage ahead', () => {
    expect(verdict(reserve(), 74, TZ)).toMatchObject({ text: 'Батареї вистачить', tone: 'ok' })
    expect(verdict(reserve(), 25, TZ)).toMatchObject({ text: 'Батареї не вистачить', tone: 'err' })
    expect(verdict(reserve({ short: true, runs_out_at: '2026-11-30T11:20:00Z' }), 90, TZ)).toMatchObject({
      text: 'Батареї вистачить лише до 13:20',
      tone: 'warn',
    })
    expect(verdict(reserve({ need_kwh: null }), undefined, TZ)).toMatchObject({ text: 'Розрахунок неможливий' })
    // A plan charging to the target lands a hair under it.
    expect(verdict(reserve(), 31.8, TZ)).toMatchObject({ text: 'Батареї вистачить' })
  })

  it('names each later outage the plan does not charge for', () => {
    const rs = [
      reserve({ plan_soc_start_pct: 20 }),
      reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z', target_pct: 41, plan_soc_start_pct: 30.4 }),
      reserve({ start: '2026-11-30T21:00:00Z', end: '2026-11-30T22:00:00Z', short: true, target_pct: 90 }),
      reserve({ start: '2026-11-30T22:00:00Z', end: '2026-11-30T23:00:00Z', plan_soc_start_pct: 50 }),
    ]
    expect(shortOutages(rs, Date.parse(rs[0].start), TZ, now)).toEqual([
      'на 30.11, 18:00–22:00 не вистачить: буде 30 %, потрібно 41 %',
      'на 30.11, 23:00–00:00 не вистачить навіть повного запасу 90 %',
    ])
  })
})

// §10.4: the schedule's outages on the desk — the chart's bands and the
// hours where no command is taken.
describe('outage hours', () => {
  const bands = outageBands(
    [reserve({ start: '2026-11-29T18:00:00Z', end: '2026-11-29T20:00:00Z' }), reserve({ start: '2026-11-30T06:30:00Z', end: '2026-11-30T07:15:00Z' })],
    '2026-11-29T17:00:00Z',
    TZ,
  )

  it('maps each outage onto desk hours', () => {
    expect(bands).toEqual([
      { from: 1, to: 3, label: '20:00–22:00' },
      { from: 13.5, to: 14.25, label: '08:30–09:15' },
    ])
  })

  it('takes every hour an outage touches, as the planner does', () => {
    expect([...outageHours(bands, 24)]).toEqual([1, 2, 13, 14])
  })

  it('refuses a command over those hours, naming the outage', () => {
    expect(outageCommandError(bands, 0, 1)).toBe('')
    expect(outageCommandError(bands, 0, 2)).toBe('Відключення за графіком 20:00–22:00: команди на ці години не приймаються.')
    expect(outageCommandError(bands, 14, 16)).toBe('Відключення за графіком 08:30–09:15: команди на ці години не приймаються.')
    expect(outageCommandError(bands, 15, 17)).toBe('')
  })

  // ems_planner_offgrid.md §2.5: under way by the schedule, the grid there.
  it('takes commands over an outage that has not come', () => {
    const open = outageBands(
      [reserve({ start: '2026-11-30T12:00:00Z', end: '2026-11-30T14:00:00Z', not_come: 'відключення 14:00–16:00 за графіком не настало, мережа є' })],
      '2026-11-30T12:00:00Z',
      TZ,
    )
    expect(open[0].open).toBe(true)
    expect(outageCommandError(open, 0, 2)).toBe('')
    expect([...outageHours(open, 24)]).toEqual([1])
    expect([...outageHours(open, 24, [null, { type: 'charge' }])]).toEqual([])
  })
})

describe('closed for power', () => {
  it('is closed when neither the power nor any manual command is open', () => {
    const closed = { ok: false, reason: 'в острові потужність УЗЕ не задається' }
    expect(closedForPower(sp({ actions: { power: closed, plan: closed, manual: { cover: closed, hold: closed }, buttons: {} } }))).toBe(true)
    expect(closedForPower(sp({ actions: { power: closed, plan: closed, manual: { cover: closed, hold: { ok: true } }, buttons: {} } }))).toBe(false)
    expect(closedForPower(sp())).toBe(false)
  })
})

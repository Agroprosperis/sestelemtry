import { describe, expect, it } from 'vitest'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, OutageReserve } from './offgridClient'
import {
  actionOf,
  adviceFor,
  benefitText,
  closedForPower,
  lastsNote,
  lastsTone,
  offTheGrid,
  outageBands,
  outageCommandError,
  outageHours,
  powerState,
  priceOfChoice,
  sunNote,
  sunTimes,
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
    // By the load now to the end, with the margin not: just enough.
    expect(lastsTone(151, '2026-11-29T20:00:00Z', now, '2026-11-29T19:59:00Z')).toBe('warn')
    expect(lastsTone(151, '2026-11-29T20:00:00Z', now, undefined)).toBe('ok')
  })

  // ems_offgrid_advice.md §10.6 п. 3: the generator's time is the advised
  // variant's own.
  it('says the advice as one action, the generator time the variant’s, dated when not today', () => {
    const a = advice('C')
    expect(actionOf(a.variants[0], TZ, now)).toBe('Лишатись в острові')
    expect(actionOf(a.variants[1], TZ, now)).toBe('Перейти на генератор зараз')
    expect(actionOf(a.variants[2], TZ, now)).toBe('Запустити генератор о 30.11, 17:00')
    expect(actionOf({ ...a.variants[2], switch_at: '2026-11-29T19:00:00Z' }, TZ, now)).toBe('Запустити генератор о 21:00')
  })

  // §10.6 п. 4: by the load now it lasts, with the margin not — both.
  it('says how long it lasts by the load now and with the margin', () => {
    const s = sp({ mode: 'island', soc_percent: 47, load_kw: 271 })
    const o = {
      start: '2026-11-29T16:05:00Z', end: '2026-11-29T20:00:00Z', kind: 'schedule', final: true, soc_pct: 47,
      recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('C'), lasts_until: '2026-11-29T19:59:00Z',
    }
    expect(lastsNote(s, 151, o, 20, TZ, now)).toEqual([
      'за поточним навантаженням 271 кВт — до 22:14 · до 20 % · заряд 47 %',
      'із запасом 20 % — до 21:59',
    ])
    expect(lastsNote(s, 151, undefined, 20, TZ, now)).toEqual(['за поточним навантаженням 271 кВт — до 22:14 · до 20 % · заряд 47 %'])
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
  it('answers whether the battery covers an outage, with its figures', () => {
    expect(verdict(reserve(), 74, TZ)).toMatchObject({ text: 'батареї вистачить (буде 74 %, потрібно 32 %)', tone: 'ok' })
    expect(verdict(reserve(), 25, TZ)).toMatchObject({ text: 'батареї не вистачить (буде 25 %, потрібно 32 %)', tone: 'err' })
    expect(verdict(reserve({ short: true, runs_out_at: '2026-11-30T11:20:00Z' }), 90, TZ)).toMatchObject({
      text: 'батареї вистачить лише до 13:20',
      tone: 'warn',
    })
    expect(verdict(reserve({ need_kwh: null }), undefined, TZ)).toMatchObject({ text: 'розрахунок неможливий' })
    // A plan charging to the target lands a hair under it.
    expect(verdict(reserve(), 31.8, TZ)).toMatchObject({ text: 'батареї вистачить (буде 32 %, потрібно 32 %)' })
    // Both in the block's whole percents.
    expect(verdict(reserve({ target_pct: 37.7 }), 37.7, TZ)).toMatchObject({ text: 'батареї вистачить (буде 38 %, потрібно 38 %)' })
  })

  // ems_offgrid_advice.md §10.5 п. 1–3: with the outage's advice the line
  // counts as the advice does and gives both times.
  it('says until when with the margin and without, from the advice', () => {
    const r = reserve({ start: '2026-11-30T16:00:00Z', end: '2026-11-30T20:00:00Z' })
    const variants = advice('C').variants
    const o = {
      start: r.start, end: r.end, kind: 'schedule', final: false, soc_pct: 90, recharge_uah_per_kwh: 5, recharge_estimated: false,
      advice: advice('C', {
        variants: [{ ...variants[0], feasible: false, why: 'заряду не вистачить' }, variants[1], { ...variants[2], switch_at: '2026-11-30T19:23:00Z' }],
      }),
      lasts_until: '2026-11-30T19:11:00Z', plain_until: '2026-11-30T19:50:00Z', start_generator_by: '2026-11-30T18:57:00Z',
    }
    expect(verdict(r, 90, TZ, o)).toMatchObject({
      text: 'батареї вистачить до 21:10',
      tone: 'warn',
      note: 'із запасом 20 % — до 21:10; за вашим планом без запасу — до 21:50',
    })
    // §10.6 п. 2, 3: the headline is the advised variant, its generator
    // time with how it is counted.
    expect(adviceFor(o, TZ, now, { switchPct: 30, marginPct: 20 })).toEqual({
      label: 'Острів, потім генератор',
      detail: 'генератор о 30.11, 21:23 (при заряді 30 % — поріг пуску генератора; навантаження із запасом +20 %)',
    })
    expect(adviceFor({ ...o, advice: { ...o.advice, recommended: 'B' } }, TZ, now)?.label).toBe('Генератор одразу')
    const lasts = { ...o, lasts_until: undefined, advice: advice('A') }
    expect(verdict(r, 90, TZ, lasts)).toMatchObject({ text: 'батареї вистачить (буде 90 %, потрібно 32 %)', tone: 'ok' })
    expect(adviceFor(lasts, TZ, now)?.label).toBe('Острів на все відключення')
  })
})

// ems_planner_offgrid.md §2.7: the outage counted with the cautious sun;
// the forecast's time beside it when the sun changes the answer.
describe('sun', () => {
  const o = {
    start: '2026-11-30T06:00:00Z', end: '2026-11-30T08:00:00Z', kind: 'schedule', final: false, soc_pct: 26,
    recharge_uah_per_kwh: 5, recharge_estimated: false, advice: advice('C'),
    lasts_until: '2026-11-30T06:50:00Z', sun_label: 'без сонця', sun_kwh: 0, forecast_sun_kwh: 190,
  }

  it('gives both times when they are more than 10 minutes apart', () => {
    expect(sunTimes(o, TZ)).toBe('без сонця — до 08:50; із сонцем за прогнозом — до 10:00')
    expect(sunTimes({ ...o, forecast_until: '2026-11-30T07:35:00Z' }, TZ)).toBe('без сонця — до 08:50; із сонцем за прогнозом — до 09:35')
    expect(sunTimes({ ...o, forecast_until: '2026-11-30T06:58:00Z' }, TZ)).toBeUndefined()
    expect(sunTimes({ ...o, lasts_until: undefined }, TZ)).toBeUndefined()
  })

  it('says what sun the outage is counted with', () => {
    expect(sunNote(o)).toBe('Сонце за відключення 0 кВт·год, за прогнозом 190 — рахується без сонця')
    expect(sunNote({ ...o, forecast_sun_kwh: 0 })).toBe('')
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

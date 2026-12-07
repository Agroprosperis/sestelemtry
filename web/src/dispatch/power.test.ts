import { describe, expect, it } from 'vitest'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, OutageReserve } from './offgridClient'
import {
  actionOf,
  adviceFor,
  benefitText,
  countdown,
  offTheGrid,
  outageBands,
  intervalGate,
  outageHours,
  powerState,
  priceOfChoice,
  sunNote,
  sunTimes,
  verdict,
  cheaperText,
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

describe('advice words', () => {
  // ems_offgrid_advice.md §10.6 п. 3: the generator's time is the advised
  // variant's own.
  it('says the advice as one action, the generator time the variant’s, dated when not today', () => {
    const a = advice('C')
    expect(actionOf(a.variants[0], TZ, now)).toBe('Лишатись в острові')
    expect(actionOf(a.variants[1], TZ, now)).toBe('Перейти на генератор зараз')
    expect(actionOf(a.variants[2], TZ, now)).toBe('Запустити генератор завтра о\u00a017:00')
    expect(actionOf({ ...a.variants[2], switch_at: '2026-11-29T19:00:00Z' }, TZ, now)).toBe('Запустити генератор о\u00a021:00')
  })

  it('sets the advice against the cheapest other way, in hryvnias', () => {
    expect(benefitText(advice('A'))).toBe('дешевше на 4\u00a0100 грн, ніж «Острів, потім генератор»')
    // As many short stops: nothing to win for the price.
    expect(benefitText(advice('B'))).toBe('дорожче на 8\u00a0100 грн, ніж «Острів на все відключення»')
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
      detail: 'генератор завтра о\u00a021:23 (при заряді 30 % — поріг пуску генератора; навантаження із запасом +20 %)',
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

  // ems_planner_offgrid.md §2.5: under way by the schedule, the grid there.
  it('takes commands over an outage that has not come', () => {
    const open = outageBands(
      [reserve({ start: '2026-11-30T12:00:00Z', end: '2026-11-30T14:00:00Z', not_come: 'відключення 14:00–16:00 за графіком не настало, мережа є' })],
      '2026-11-30T12:00:00Z',
      TZ,
    )
    expect(open[0].open).toBe(true)
    expect([...outageHours(open, 24)]).toEqual([1])
    expect([...outageHours(open, 24, [null, { type: 'charge' }])]).toEqual([])
  })
})

// ems_offgrid_advice.md, «Інтервал» (рішення автора 03.12.2026): the
// commands by the hours chosen, not by the power mode now.
describe('intervalGate', () => {
  const label = (i: number) => String(12 + i).padStart(2, '0') + ':00'
  const outage = new Set([1, 2, 3]) // 13:00–16:00
  it('the hours with the grid take any command, an island now or not', () => {
    const g = intervalGate(10, 11, outage, 'island', { cover: 'в острові потужність УЗЕ не задається' }, label)
    expect(g.closed).toEqual({})
    expect(g.note).toBe('')
  })
  it('the outage\'s hours no power command; nothing to change and AUTO stay', () => {
    const g = intervalGate(1, 3, outage, '', {}, label)
    expect(g.closed.cover).toBe('на ці години заплановано відключення: в острові потужність УЗЕ не задається')
    expect(g.closed.none).toBeUndefined()
    expect(g.closed.auto).toBeUndefined()
  })
  it('a span over both goes on its hours with the grid, and says so', () => {
    const g = intervalGate(1, 6, outage, '', {}, label)
    expect(g.closed).toEqual({})
    expect([...g.skip]).toEqual([1, 2, 3])
    expect(g.note).toBe('13:00–16:00 без мережі: команда діятиме з 16:00')
  })
  it('the current hour while the island lasts; with the grid, what the IoT2050 says', () => {
    expect(intervalGate(0, 1, new Set(), 'island', {}, label).closed.fixed).toBe('зараз острів: потужність УЗЕ не задається')
    expect(intervalGate(0, 1, new Set(), '', { fixed: 'перемикач в OFF' }, label).closed).toEqual({ fixed: 'перемикач в OFF' })
    expect(intervalGate(0, 3, new Set(), 'island', {}, label).note).toBe('12:00–13:00 без мережі: команда діятиме з 13:00')
  })
})

describe('cheaperText', () => {
  it('sets the advice against the cheapest other way, «Острів до кінця» too', () => {
    const a: Advice = {
      recommended: 'C',
      variants: [
        { id: 'A', label: 'Острів на все відключення', feasible: false, cost_uah: null, fuel_l: 0, stops: 2, end_soc_pct: 0, why: 'впритул' },
        { id: 'B', label: 'Генератор одразу', feasible: true, cost_uah: 10704, fuel_l: 129.7, stops: 2, end_soc_pct: 45 },
        { id: 'C', label: 'Острів, потім генератор', feasible: true, cost_uah: 6863, fuel_l: 57.8, stops: 3, end_soc_pct: 20 },
      ],
    }
    expect(cheaperText(a)).toBe('Порада дешевша за «Генератор одразу» на 3\u00a0841 грн.')
    expect(cheaperText({ ...a, recommended: 'A', variants: [{ ...a.variants[0], feasible: true, cost_uah: 900 }, a.variants[1], a.variants[2]] })).toBe(
      'Порада дешевша за «Острів, потім генератор» на 5\u00a0963 грн.',
    )
    expect(cheaperText({ ...a, recommended: 'B' })).toBe('Порада дорожча за «Острів, потім генератор» на 3\u00a0841 грн, зате на одну коротку зупинку менше.')
  })
})

// §14.10 п.83: the countdown from the minutes the screen shows.
describe('countdown', () => {
  it('counts from the minutes of both times', () => {
    expect(countdown('2026-11-30T19:26:11Z', new Date('2026-11-30T18:40:50Z'))).toBe('через 46 хв')
  })
})

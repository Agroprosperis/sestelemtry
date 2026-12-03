// The power block at the top of the desk (ems_offgrid_advice.md §10.1):
// which of its three states the site is in and the wording its tiles
// and advice share. Hints only; the operator decides.

import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, AdviceVariant, OffgridAdviceResponse, OffgridSettings, OutageAdvice, OutageReserve } from './offgridClient'
import { OFFGRID_MODES, clock, kw, when } from './offgridText'

export type Tone = 'ok' | 'warn' | 'err' | 'plain'

// grid: no outage ahead (state 1); ahead: an outage on the schedule
// (state 2); off: the grid is not on the bus (state 3).
export type PowerState = 'nolink' | 'grid' | 'ahead' | 'off'

// gridByInputs is §4.2 on the inputs alone: a relay with its incomer
// closed.
export function gridByInputs(inputs: Record<string, boolean> | undefined): boolean | undefined {
  if (!inputs) return undefined
  return (!!inputs.rn1 && !!inputs.t1) || (!!inputs.rn2 && !!inputs.t2)
}

// offTheGrid: «невідомо» on fresh inputs with no grid counts too — at ze
// the generator meter falls silent half a minute into every blackout.
export function offTheGrid(sp: EdgeSupply | undefined): boolean {
  if (!sp) return false
  if (OFFGRID_MODES.includes(sp.mode)) return true
  return sp.mode === 'unknown' && gridByInputs(sp.inputs) === false
}

export function nextOutage(reserves: OutageReserve[] | undefined, now: Date): OutageReserve | undefined {
  return (reserves ?? []).find((r) => Date.parse(r.end) > now.getTime())
}

export function powerState(status: EdgeSiteStatus | null | undefined, reserves: OutageReserve[] | undefined, now: Date): PowerState {
  if (!status?.heartbeat.online) return 'nolink'
  if (offTheGrid(status.health?.supply)) return 'off'
  return nextOutage(reserves, now) ? 'ahead' : 'grid'
}

const OFF_TITLES: Record<string, string> = {
  island: 'Острів',
  generator: 'Генератор',
  blackout: 'Знеструмлено',
  transition: 'Перехід',
}

export function offTitle(sp: EdgeSupply, timeZone: string): string {
  if (sp.mode === 'unknown') return 'Без мережі · режим невідомий'
  return (OFF_TITLES[sp.mode] ?? sp.mode_label) + (sp.mode_since ? ' з ' + clock(sp.mode_since, timeZone) : '')
}

// scheduledEnd is the end of the outage under way when it is on the
// schedule; undefined when off the schedule or not known yet.
export function scheduledEnd(adv: OffgridAdviceResponse | null | undefined, now: Date): string | undefined {
  const o = adv?.outage
  return o?.final && Date.parse(o.start) <= now.getTime() ? o.end : undefined
}

// lastsTone colours «На скільки вистачить»: green to the end of the
// outage on the schedule (or past 4 h when its end is unknown), red
// under an hour, yellow in between.
// marginUntil: with the margin the charge lasts only until then — enough
// by the load now is then just enough (§10.6 п. 4).
export function lastsTone(minutes: number | undefined, endISO: string | undefined, now: Date, marginUntil?: string): Tone {
  if (minutes === undefined) return 'plain'
  if (endISO && now.getTime() + minutes * 60_000 >= Date.parse(endISO)) {
    return marginUntil && Date.parse(marginUntil) < Date.parse(endISO) ? 'warn' : 'ok'
  }
  if (minutes < 60) return 'err'
  if (!endISO && minutes > 240) return 'ok'
  return 'warn'
}

export function recommended(a: Advice | undefined): AdviceVariant | undefined {
  return a?.variants.find((v) => v.id === a.recommended)
}

// actionOf is the advice as one action, while the grid is gone; the
// generator's time is the advised variant's own (§10.6 п. 3).
export function actionOf(v: AdviceVariant, timeZone: string, now: Date): string {
  switch (v.id) {
    case 'A':
      return 'Лишатись в острові'
    case 'B':
      return 'Перейти на генератор зараз'
    default:
      return v.switch_at ? 'Запустити генератор о ' + when(v.switch_at, timeZone, now) : v.label
  }
}

// How is what the variants' times are counted from (§10.6 п. 3): the
// charge the island hands over to the generator at and the margin.
export type How = { switchPct?: number; marginPct?: number }

export function howOf(s: OffgridSettings | undefined): How {
  return { switchPct: s?.generator_switch_soc_pct, marginPct: s?.outage_error_margin_pct }
}

// switchNote says how variant C's generator time is counted.
export function switchNote(how: How): string {
  const parts = [
    how.switchPct !== undefined ? 'при заряді ' + how.switchPct + ' % — поріг пуску генератора' : '',
    how.marginPct ? 'навантаження із запасом +' + how.marginPct + ' %' : '',
  ].filter(Boolean)
  return parts.join('; ')
}

// benefitText sets the advice against the cheapest other way through.
export function benefitText(a: Advice | undefined): string {
  const rec = recommended(a)
  if (!a || !rec || rec.cost_uah === null) return ''
  const others = a.variants.filter((v) => v.id !== rec.id && v.feasible && v.cost_uah !== null)
  if (others.length === 0) return ''
  const alt = others.reduce((m, v) => ((v.cost_uah as number) < (m.cost_uah as number) ? v : m))
  const d = Math.round((alt.cost_uah as number) - rec.cost_uah)
  if (d > 0) return 'дешевше на ' + d.toLocaleString('uk-UA') + ' грн, ніж «' + alt.label + '»'
  if (d < 0) return 'дорожче на ' + (-d).toLocaleString('uk-UA') + ' грн, ніж «' + alt.label + '», зате менше зупинок'
  return ''
}

// priceOfChoice: the advice costs something that is not money — one
// more stop, the generator under its minimum, a load over a limit — so
// the variants are shown open (§10.1).
export function priceOfChoice(a: Advice | undefined): boolean {
  if (!a) return false
  if (a.limit_load_kw !== undefined) return true
  if (a.variants.some((v) => !v.feasible && (v.why ?? '').includes('вище'))) return true
  const rec = recommended(a)
  if (!rec) return false
  const fewest = Math.min(...a.variants.filter((v) => v.feasible).map((v) => v.stops))
  return rec.stops > fewest || (rec.notes ?? []).some((n) => n.includes('нижче мінімуму'))
}

// clock5 is a time the charge lasts to: rounded down to 5 minutes, it
// never promises more than there is (the planner's warning says the same).
export function clock5(iso: string, timeZone: string): string {
  const t = Date.parse(iso)
  return clock(new Date(t - (t % 300_000)).toISOString(), timeZone)
}

// verdict is an outage's line (§10.5 п. 1, 3): does the battery cover it.
// With the outage's advice it counts as the advice does, the margin in,
// and says until when with it and without.
export function verdict(
  r: OutageReserve,
  plannedSoc: number | undefined,
  timeZone: string,
  o?: OutageAdvice,
): { text: string; tone: Tone; note?: string } {
  if (r.need_kwh === null) return { text: 'розрахунок неможливий', tone: 'plain', note: 'немає ні плану енергетика, ні історії споживання' }
  const start = o?.final ? undefined : (plannedSoc ?? o?.soc_pct)
  const figures = start !== undefined ? ' (буде ' + Math.round(start) + ' %, потрібно ' + Math.round(r.target_pct) + ' %)' : ''
  if (o?.lasts_until) {
    const plain = o.plain_until ? 'до ' + clock5(o.plain_until, timeZone) : 'вистачить'
    // ems_offgrid_block_ui.md §8.3: allowed and held, the time is to the deep floor.
    const deep = o.deep && !o.deep_pending ? 'з розрядом до ' + (o.deep_floor_pct ?? 10) + ' %, ' : ''
    return {
      text: 'батареї вистачить до ' + clock5(o.lasts_until, timeZone),
      tone: 'warn',
      note: deep + 'із запасом ' + r.error_margin_pct + ' % — до ' + clock5(o.lasts_until, timeZone) + '; за вашим планом без запасу — ' + plain,
    }
  }
  if (o) return { text: 'батареї вистачить' + figures, tone: 'ok' }
  if (r.short)
    return r.runs_out_at
      ? { text: 'батареї вистачить лише до ' + clock(r.runs_out_at, timeZone), tone: 'warn', note: 'далі потрібен генератор' }
      : { text: 'батареї не вистачить', tone: 'err', note: 'далі потрібен генератор' }
  if (plannedSoc !== undefined && below(plannedSoc, r.target_pct))
    return { text: 'батареї не вистачить' + figures, tone: 'err', note: 'за планом заряду на початок менше потрібного' }
  return { text: 'батареї вистачить' + figures, tone: 'ok' }
}

// adviceFor is an outage's advice in one line (§10.5 п. 2): the variant
// the table marks as the advice, its generator time with how it is
// counted (§10.6 п. 2, 3). «Батареї вистачить до …» stays the line's
// fact, not advice.
export function adviceFor(o: OutageAdvice | undefined, timeZone: string, now: Date, how: How = {}): { label: string; detail: string } | undefined {
  const rec = recommended(o?.advice)
  if (!o || !rec) return undefined
  if (rec.id === 'C' && rec.switch_at) {
    const note = switchNote(how)
    return { label: rec.label, detail: 'генератор о ' + when(rec.switch_at, timeZone, now) + (note ? ' (' + note + ')' : '') }
  }
  return { label: rec.label, detail: benefitText(o.advice) }
}

// lastsNote is «На скільки вистачить» with how each time is counted
// (§10.6 п. 3, 4): by the load now to the floor, and in an outage on the
// schedule with the margin, as the variants count it.
export function lastsNote(
  sp: EdgeSupply,
  minutes: number | undefined,
  o: OutageAdvice | undefined,
  marginPct: number | undefined,
  timeZone: string,
  now: Date,
): string[] {
  const at = minutes !== undefined ? ' — до ' + when(new Date(now.getTime() + minutes * 60_000).toISOString(), timeZone, now) : ''
  const soc = sp.soc_percent === undefined ? '—' : Math.round(sp.soc_percent) + ' %'
  const out = ['за поточним навантаженням ' + kw(sp.load_kw) + at + ' · до ' + sp.soc_floor_pct + ' % · заряд ' + soc]
  if (o?.final && o.lasts_until && marginPct) out.push('із запасом ' + marginPct + ' % — до ' + when(o.lasts_until, timeZone, now))
  return out
}

// sunNote is an outage's sun in the arithmetic: what is counted, what the
// forecast says (§2.7); nothing for an outage the sun has no part in.
export function sunNote(o: OutageAdvice | undefined): string {
  if (!o?.sun_label || (o.forecast_sun_kwh ?? 0) < 0.5) return ''
  const n = (v: number | undefined) => Math.round(v ?? 0).toLocaleString('uk-UA')
  return 'Сонце за відключення ' + n(o.sun_kwh) + ' кВт·год, за прогнозом ' + n(o.forecast_sun_kwh) + ' — рахується ' + o.sun_label
}

// sunTimes is §2.7 on an outage's line: until when without the cautious
// sun's help and with the forecast's, when they are more than 10 minutes
// apart — «без сонця — до 08:50; із сонцем за прогнозом — до 10:00».
export function sunTimes(o: OutageAdvice | undefined, timeZone: string): string | undefined {
  if (!o?.lasts_until || !o.sun_label) return undefined
  const sunny = o.forecast_until ?? o.end
  if (Math.abs(Date.parse(sunny) - Date.parse(o.lasts_until)) <= 10 * 60_000) return undefined
  const until = o.forecast_until ? clock5(o.forecast_until, timeZone) : clock(o.end, timeZone)
  return o.sun_label + ' — до ' + clock5(o.lasts_until, timeZone) + '; із сонцем за прогнозом — до ' + until
}

// below compares in the block's whole percents: a plan charging to the
// target lands a hair under it.
function below(soc: number, target: number): boolean {
  return Math.round(soc) < Math.round(target)
}

// OutageBand is an outage of the schedule in desk hours, hour 0 starting
// at the desk's start hour (fractional at the edges). open: under way by
// the schedule with the grid there in fact (ems_planner_offgrid.md §2.5).
export type OutageBand = { from: number; to: number; label: string; open?: boolean }

export function outageBands(reserves: OutageReserve[] | undefined, startHour: string, timeZone: string): OutageBand[] {
  const h0 = Date.parse(startHour)
  return (reserves ?? []).map((r) => ({
    from: (Date.parse(r.start) - h0) / 3_600_000,
    to: (Date.parse(r.end) - h0) / 3_600_000,
    label: clock(r.start, timeZone) + '–' + clock(r.end, timeZone),
    ...(r.not_come ? { open: true } : {}),
  }))
}

function touches(b: OutageBand, i: number): boolean {
  return Math.max(0, Math.min(i + 1, b.to) - Math.max(i, b.from)) > 1e-6
}

// outageHours are the desk hours planned without the grid: any share of
// an outage, the planner's own rule (internal/dispatch OffGridHour). An
// outage that has not come leaves the current hour to the grid, and an
// hour of it with the operator's command (§2.5).
export function outageHours(bands: OutageBand[], hours: number, commands?: readonly ({ type: string } | null)[]): Set<number> {
  const out = new Set<number>()
  for (let i = 0; i < hours; i++) {
    const cmd = commands?.[i]
    const open = i > 0 && !(cmd && cmd.type !== 'auto')
    if (bands.some((b) => touches(b, i) && (!b.open || open))) out.add(i)
  }
  return out
}

// outageCommandError refuses a command over the hours of an outage, in
// the server's words (§10.4); the outage that has not come takes it with
// the server's warning (§2.5).
export function outageCommandError(bands: OutageBand[], start: number, end: number): string {
  const closed = bands.filter((b) => !b.open)
  for (let i = start; i < end; i++) {
    if (!closed.some((b) => touches(b, i))) continue
    const b = closed.find((x) => x.from < i + 1 && x.to > i)
    return 'Відключення за графіком' + (b ? ' ' + b.label : '') + ': команди на ці години не приймаються.'
  }
  return ''
}

// closedForPower: in this power mode the battery's power is not set and
// no manual command is open (the island, a dead bus).
export function closedForPower(sp: EdgeSupply | undefined): boolean {
  const a = sp?.actions
  if (!a || a.power.ok) return false
  return Object.values(a.manual ?? {}).every((m) => !m.ok)
}

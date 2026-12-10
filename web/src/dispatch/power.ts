// The power block at the top of the desk (ems_offgrid_advice.md §10.1):
// which of its three states the site is in and the wording its tiles
// and advice share. Hints only; the operator decides.

import type { IconName } from './blockIcons'
import type { EdgeSiteStatus, EdgeSupply } from '../control/controlClient'
import type { Advice, AdviceVariant, OffgridAdviceResponse, OffgridSettings, OutageAdvice, OutageReserve } from './offgridClient'
import { OFFGRID_MODES, at, clock } from './offgridText'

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
  // §13.1 п.9: with the voltage on an input the IoT2050 sends every 10 s;
  // over 45 s without news it is no link.
  const sp = status.health?.supply
  const heard = status.heartbeat.updated_at ? Date.parse(status.heartbeat.updated_at) : now.getTime()
  if (sp && (sp.incomer_since || gridBack(sp)) && now.getTime() - heard > 45_000) return 'nolink'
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
// The outage the cloud counts as under way is on the schedule though it
// starts within 30 min: the grid went just before it (§13 п.41, §14.10 п.59).
export function scheduledEnd(adv: OffgridAdviceResponse | null | undefined, now: Date): string | undefined {
  const o = adv?.outage
  return o?.final && !o.merged && Date.parse(o.start) <= now.getTime() + 30 * 60_000 ? o.end : undefined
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
      return v.switch_at ? 'Запустити генератор ' + at(v.switch_at, timeZone, now) : v.label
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
  if (d < 0) return 'дорожче на ' + (-d).toLocaleString('uk-UA') + ' грн, ніж «' + alt.label + '»' + (alt.stops > rec.stops ? ', ' + fewerStops(alt.stops - rec.stops) : '')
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
  return clock(floor5(iso), timeZone)
}

export function floor5(iso: string): string {
  const t = Date.parse(iso)
  return new Date(t - (t % 300_000)).toISOString()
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
  if (r.need_kwh === null) return { text: 'розрахунок неможливий', tone: 'plain', note: 'немає ні плану, ні історії споживання' }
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
    return { label: rec.label, detail: 'генератор ' + at(rec.switch_at, timeZone, now) + (note ? ' (' + note + ')' : '') }
  }
  return { label: rec.label, detail: benefitText(o.advice) }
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
  return (reserves ?? [])
    .filter((r) => !r.grid_back)
    .map((r) => ({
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


// gridNote is the status line's «що з мережею» while the grid is gone
// (ems_offgrid_block_ui.md §5): «мережа за графіком о 22:00».
// ems_offgrid_block_ui.md §13 п.18: what is off the schedule, and that
// its end is unknown — unless the voltage is back on an incomer (§7.5).
export function gridNote(end: string | undefined, onSchedule: boolean | undefined, timeZone: string, now: Date, back = false): string | undefined {
  if (onSchedule === undefined) return undefined
  return onSchedule && end ? 'мережа за графіком ' + at(end, timeZone, now) : 'відключення поза графіком' + (back ? '' : ', кінець невідомий')
}

// gridBack is ems_offgrid_block_ui.md §7.5 and §13 п.17: an incomer
// relay has voltage and every incomer is open while the island, the
// generator or nothing holds the bus. Without the relays' data it is not.
export function gridBack(sp: EdgeSupply | undefined): boolean {
  const i = sp?.inputs
  return !!sp && (sp.mode === 'island' || sp.mode === 'generator' || sp.mode === 'blackout' || sp.mode === 'unknown') && !!i && (!!i.rn1 || !!i.rn2 || voltageUnplaced(sp)) && !i.t1 && !i.t2
}

// voltageUnplaced: the IoT2050 says the grid is on an incomer, its data do
// not say which (§13 п.17, §14.10 п.54): «Напруга на вводі».
export function voltageUnplaced(sp: EdgeSupply | undefined): boolean {
  const i = sp?.inputs
  return !!sp?.warning?.startsWith('Мережа на вводі є') && !!i && !('rn1' in i) && !('rn2' in i)
}

// incomerHeldSec is how long the voltage has held on the incomer: from
// the IoT2050's time when it sends it, else from its warning's words.
export function incomerHeldSec(sp: EdgeSupply, now: Date): number | undefined {
  if (sp.incomer_since) return Math.max(0, Math.floor((now.getTime() - Date.parse(sp.incomer_since)) / 1000))
  const m = sp.warning?.match(/тримається (\d+) (с|хв)/)
  return m ? Number(m[1]) * (m[2] === 'хв' ? 60 : 1) : undefined
}

const RIGHT_FOR: Record<string, string> = { island: 'для острова', grid: 'для мережі', generator: 'для генератора' }

// rightFor is «✓ як треба» (§5): the cabinet switch and the battery's
// mode as the power mode needs; '' when not, and then the restriction
// line says what is wrong.
export function rightFor(sp: EdgeSupply): string {
  const pq = sp.switch === 'pq' && sp.ess_mode === 'pq'
  const ok = sp.mode === 'island' ? sp.switch === 'vsg' && sp.ess_mode === 'vsg' : (sp.mode === 'grid' || sp.mode === 'generator') && pq
  return ok ? RIGHT_FOR[sp.mode] : ''
}

// controllerLabel names who drives the loggers in the allowed words
// (§1 п. 11, §3): «IoT2050, запис увімкнено», never «EMS».
export function controllerLabel(sp: EdgeSupply): string {
  return sp.controller === 'ems' ? 'IoT2050, запис увімкнено' : sp.controller_label
}

// countdown is «через 43 хв» to a time ahead (§7.1); «зараз» once it has come.
export function countdown(iso: string, now: Date): string {
  // From the minutes of both, as the screen shows them (§14.10 п.83).
  const min = Math.floor(Date.parse(iso) / 60_000) - Math.floor(now.getTime() / 60_000)
  if (min <= 0) return 'зараз'
  return min < 60 ? 'через ' + min + ' хв' : 'через ' + Math.floor(min / 60) + ' год ' + String(min % 60).padStart(2, '0') + ' хв'
}

// fewerStops is the advice's one short stop fewer (§13 п.38).
function fewerStops(n: number): string {
  return n === 1 ? 'зате на одну коротку зупинку менше' : 'зате на ' + n + ' короткі зупинки менше'
}

// cheaperText is the line under the variants (§7.1, §7.2): the advice
// against the cheapest other way, whichever is advised (the mockup v7.4).
export function cheaperText(a: Advice | undefined): string {
  const rec = recommended(a)
  if (!a || !rec) return ''
  const priced = a.variants.filter((v) => v.feasible && v.cost_uah !== null)
  const pair = (x: AdviceVariant, y: AdviceVariant, name: string) => {
    const d = Math.round((y.cost_uah as number) - (x.cost_uah as number))
    if (d > 0) return name + ' дешевша за «' + y.label + '» на ' + d.toLocaleString('uk-UA') + ' грн.'
    if (d < 0) return name + ' дорожча за «' + y.label + '» на ' + (-d).toLocaleString('uk-UA') + ' грн' + (x.stops < y.stops ? ', ' + fewerStops(y.stops - x.stops) + '.' : '.')
    return ''
  }
  if (rec.cost_uah === null) return ''
  const others = priced.filter((v) => v.id !== rec.id)
  if (others.length === 0) return ''
  const alt = others.reduce((m, v) => ((v.cost_uah as number) < (m.cost_uah as number) ? v : m))
  return pair(rec, alt, 'Порада')
}

// The commands that set the battery's power; «Нічого не змінювати» and
// «Повернути в AUTO» are always open.
const POWER_COMMANDS = ['cover', 'solar', 'target', 'cap', 'export', 'fixed', 'hold']

const OFF_WORDS: Record<string, string> = { island: 'острів', generator: 'генератор', blackout: 'знеструмлено', transition: 'перехід' }

// IntervalGate is the «Інтервал» panel by the hours chosen, not by the
// power mode now (ems_offgrid_advice.md, рішення автора 03.12.2026):
// closed, the commands that cannot go, with why; skip, the hours of a
// span over both kinds the command is not put on; note, the line under
// the menu then.
export type IntervalGate = { closed: Record<string, string>; skip: Set<number>; note: string }

// intervalGate: offHours are the hours planned without the grid; offNow
// the power mode without the grid now ('' with the grid), the current
// hour then without it too; nowClosed what the IoT2050 refuses now.
export function intervalGate(
  start: number,
  end: number,
  offHours: Set<number>,
  offNow: string,
  nowClosed: Record<string, string>,
  label: (i: number) => string,
  spanOf: (a: number, b: number) => string = (a, b) => label(a) + '–' + label(b),
): IntervalGate {
  const off = (i: number) => offHours.has(i) || (i === 0 && offNow !== '')
  const hours = Array.from({ length: end - start }, (_, k) => start + k)
  const offs = hours.filter(off)
  const all = (why: string) => Object.fromEntries(POWER_COMMANDS.map((c) => [c, why]))
  if (offs.length === 0) {
    // With the grid now the current hour is the IoT2050's to say.
    return { closed: start === 0 ? nowClosed : {}, skip: new Set(), note: '' }
  }
  if (offs.length === hours.length) {
    const why =
      end === 1 && offNow !== ''
        ? 'зараз ' + (OFF_WORDS[offNow] ?? 'без мережі') + ': потужність УЗЕ не задається'
        : 'на ці години заплановано відключення: в острові потужність УЗЕ не задається'
    return { closed: all(why), skip: new Set(offs), note: '' }
  }
  const grid = hours.filter((i) => !off(i))
  const span = spanOf(offs[0], offs[offs.length - 1] + 1)
  const when = grid[0] > offs[offs.length - 1] ? 'з ' + label(grid[0]) : grid[grid.length - 1] < offs[0] ? 'до ' + label(offs[0]) : 'лише в години з мережею'
  return { closed: {}, skip: new Set(offs), note: span + ' без мережі: команда діятиме ' + when }
}

// lastsWords is the battery node's «на скільки вистачить» (§14.12): the
// IoT2050's autonomy_min at the net load it counts — the load less the
// sun — down to the floor in force. None while it charges or rests.
export function lastsWords(sp: EdgeSupply | undefined, loadKw: number, pvKw: number, charging: boolean): { text: string; warn?: boolean } | undefined {
  if (!sp || charging || (sp.mode !== 'island' && sp.mode !== 'generator' && sp.mode !== 'grid')) return undefined
  const floor = sp.soc_floor_pct
  if (sp.soc_percent !== undefined && floor !== undefined && sp.soc_percent <= floor) return { text: 'заряд на межі', warn: true }
  const min = sp.autonomy_min
  const net = Math.round(Math.max(0, (sp.load_kw ?? loadKw) - pvKw))
  if (min === undefined || net <= 0) return undefined
  const on = min >= 48 * 60 ? 'понад 2 доби' : min < 5 ? 'менш як на 5 хв' : 'на ' + lastsFor(min)
  const tail = ' за поточних ' + net.toLocaleString('uk-UA') + ' кВт' + (sp.deep_discharge ? ' (до ' + sp.deep_discharge.floor_pct + ' %)' : '')
  const head = sp.mode === 'grid' ? 'якщо мережа зникне — ' : sp.mode === 'generator' ? 'без генератора вистачить ' : 'вистачить '
  return { text: head + on + tail }
}

// lastsFor: under 2 hours down to 5 minutes, then whole hours down (§14.12 п.4).
function lastsFor(min: number): string {
  if (min >= 120) return Math.floor(min / 60) + ' год'
  const m = Math.floor(min / 5) * 5
  const h = Math.floor(m / 60)
  return h ? h + ' год' + (m % 60 ? ' ' + (m % 60) + ' хв' : '') : m + ' хв'
}

// batteryIcon: the battery drawn as full as it is (the mockup's essIcon).
export function batteryIcon(soc: number | null | undefined): IconName {
  if (soc === null || soc === undefined) return 'battery-medium'
  return soc >= 80 ? 'battery-full' : soc >= 50 ? 'battery-high' : soc >= 25 ? 'battery-medium' : 'battery-low'
}

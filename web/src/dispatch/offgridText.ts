// Shared wording of work without the grid on the desk
// (ems_offgrid_advice.md §6.4, §10.1).

import type { Advice, OffgridAdviceResponse } from './offgridClient'

export const OFFGRID_MODES = ['blackout', 'island', 'generator', 'transition']

function localDay(d: Date, timeZone: string): string {
  return new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', year: 'numeric', timeZone }).format(d)
}

export function clock(iso: string | undefined, timeZone: string, withDay = false): string {
  if (!iso) return '—'
  const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone }
  if (withDay) Object.assign(opts, { day: '2-digit', month: '2-digit' })
  return new Intl.DateTimeFormat('uk-UA', opts).format(new Date(iso))
}

// when is the time alone today and with the date on any other day: a
// bare 18:01 read at 19:43 looks like the past (ze 29.11).
export function when(iso: string | undefined, timeZone: string, now: Date): string {
  if (!iso) return '—'
  return clock(iso, timeZone, localDay(new Date(iso), timeZone) !== localDay(now, timeZone))
}

export const uah = (v: number | null | undefined) =>
  v === null || v === undefined ? '—' : Math.round(v).toLocaleString('uk-UA') + ' грн'

export const kw = (v: number | null | undefined) => (v === null || v === undefined ? '—' : Math.round(v).toLocaleString('uk-UA') + ' кВт')

export function duration(min: number | undefined): string {
  if (min === undefined) return '—'
  const m = Math.round(min)
  return Math.floor(m / 60) + ' год ' + (m % 60) + ' хв'
}

export const usesGenerator = (a: Advice | undefined) => a?.recommended === 'B' || a?.recommended === 'C'

// generatorAdvised: «генератор не пізніше» belongs only to an outage
// under way whose advice runs the generator (§6.4, §10.1).
export function generatorAdvised(adv: OffgridAdviceResponse): boolean {
  if (!adv.live.online || !OFFGRID_MODES.includes(adv.live.mode ?? '')) return false
  if (adv.outage?.final) return usesGenerator(adv.outage.advice)
  return (adv.unscheduled ?? []).some((u) => usesGenerator(u.advice))
}

export const serverNow = (iso: string | undefined) => (iso ? new Date(iso) : new Date())

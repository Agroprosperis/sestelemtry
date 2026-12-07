// Shared wording of work without the grid on the desk
// (ems_offgrid_advice.md §6.4, §10.1).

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

const NB = '\u00a0'

// dayOf names a time's day against now (ems_offgrid_block_ui.md §1
// п.18): nothing today, «завтра», else the date «05.12».
export function dayOf(iso: string, timeZone: string, now: Date): string {
  const d = localDay(new Date(iso), timeZone)
  if (d === localDay(now, timeZone)) return ''
  if (d === localDay(new Date(now.getTime() + 86_400_000), timeZone)) return 'завтра'
  return new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', timeZone }).format(new Date(iso))
}

// when is the time alone today, with its day on any other: «21:26»,
// «завтра 01:30», «05.12 01:30». A bare 18:01 read at 19:43 looks like
// the past (ze 29.11).
export function when(iso: string | undefined, timeZone: string, now: Date): string {
  if (!iso) return '—'
  const d = dayOf(iso, timeZone, now)
  return (d ? d + ' ' : '') + clock(iso, timeZone)
}

// at is a time with its preposition: «о 21:26», «завтра о 01:30».
export function at(iso: string | undefined, timeZone: string, now: Date): string {
  if (!iso) return '—'
  const d = dayOf(iso, timeZone, now)
  return (d ? d + ' ' : '') + 'о' + NB + clock(iso, timeZone)
}

// rowTime is an outage's times in its day's group (§1 п.20): «13:00–16:00»;
// an end on another day with that day — «22:00 – завтра 02:00» in the
// group of today, «22:00 – 05.12 02:00» in a later one.
export function rowTime(start: string, end: string, timeZone: string, now: Date): string {
  if (localDay(new Date(Date.parse(end) - 1), timeZone) === localDay(new Date(start), timeZone)) return clock(start, timeZone) + '–' + clock(end, timeZone)
  const tomorrow = dayOf(start, timeZone, now) === '' && dayOf(end, timeZone, now) === 'завтра'
  return clock(start, timeZone) + ' – ' + (tomorrow ? 'завтра' : dateOf(end, timeZone)) + ' ' + clock(end, timeZone)
}

const dateOf = (iso: string, timeZone: string) => new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', timeZone }).format(new Date(iso))

// span is an outage's times: the start as `when` (or with its date,
// withDay), the end alone on the start's day — midnight closing it too —
// and with its date on another. ze 02.12: «01.12, 20:02–22:00» was a
// record to 22:00 of 02.12.
export function span(start: string | undefined, end: string | undefined, timeZone: string, now: Date, withDay = false): string {
  const from = withDay ? clock(start, timeZone, true) : when(start, timeZone, now)
  if (!start || !end) return from + '–' + clock(end, timeZone)
  if (localDay(new Date(Date.parse(end) - 1), timeZone) === localDay(new Date(start), timeZone)) return from + '–' + clock(end, timeZone)
  return clock(start, timeZone, true) + ' – ' + clock(end, timeZone, true)
}

// whole is a whole number in the block's format (§1 п.19): thousands
// apart by a no-break space, «−» for a minus, never «−0».
export function whole(v: number): string {
  const r = Math.round(Math.abs(v))
  return (v < 0 && r ? '−' : '') + r.toLocaleString('uk-UA').replace(/\s/g, NB)
}

export const uah = (v: number | null | undefined) => (v === null || v === undefined ? '—' : whole(v) + NB + 'грн')

export const kw = (v: number | null | undefined) => (v === null || v === undefined ? '—' : whole(v) + NB + 'кВт')

// held is how long the voltage has held on an incomer (ems_offgrid_block_ui.md
// §1 п.19): «7 с», «1 хв», «1 хв 05 с», «1 год», «1 год 05 хв».
export function held(sec: number): string {
  const s = Math.max(0, Math.floor(sec))
  const pad = (v: number) => String(v).padStart(2, '0')
  if (s < 60) return s + '\u00a0с'
  if (s < 3600) return Math.floor(s / 60) + '\u00a0хв' + (s % 60 ? ' ' + pad(s % 60) + '\u00a0с' : '')
  const m = Math.floor(s / 60) % 60
  return Math.floor(s / 3600) + '\u00a0год' + (m ? ' ' + pad(m) + '\u00a0хв' : '')
}

export function duration(min: number | undefined): string {
  if (min === undefined) return '—'
  const m = Math.round(min)
  const h = Math.floor(m / 60)
  // «28 хв», «3 год», «1 год 05 хв»; not «0 год 28 хв», «3 год 0 хв» (ze 01.12 13:31).
  if (h === 0) return (m % 60) + NB + 'хв'
  return m % 60 === 0 ? h + NB + 'год' : h + NB + 'год ' + String(m % 60).padStart(2, '0') + NB + 'хв'
}

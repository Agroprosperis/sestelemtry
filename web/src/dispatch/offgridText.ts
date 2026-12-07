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

// when is the time alone today and with the date on any other day: a
// bare 18:01 read at 19:43 looks like the past (ze 29.11).
export function when(iso: string | undefined, timeZone: string, now: Date): string {
  if (!iso) return '—'
  return clock(iso, timeZone, localDay(new Date(iso), timeZone) !== localDay(now, timeZone))
}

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

export const uah = (v: number | null | undefined) =>
  v === null || v === undefined ? '—' : Math.round(v).toLocaleString('uk-UA') + ' грн'

export const kw = (v: number | null | undefined) => (v === null || v === undefined ? '—' : Math.round(v).toLocaleString('uk-UA') + ' кВт')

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
  // «28 хв», «3 год», not «0 год 28 хв», «3 год 0 хв» (ze 01.12 13:31).
  if (h === 0) return (m % 60) + ' хв'
  return m % 60 === 0 ? h + ' год' : h + ' год ' + (m % 60) + ' хв'
}

import type { OutageInterval } from './outagesClient'

const KYIV_TZ = 'Europe/Kyiv'
const DAY_MS = 24 * 60 * 60 * 1000

// en-CA writes a date as YYYY-MM-DD.
const isoDayFmt = new Intl.DateTimeFormat('en-CA', { timeZone: KYIV_TZ, year: 'numeric', month: '2-digit', day: '2-digit' })
const timeFmt = new Intl.DateTimeFormat('uk-UA', { timeZone: KYIV_TZ, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const shortDateFmt = new Intl.DateTimeFormat('uk-UA', { timeZone: KYIV_TZ, day: '2-digit', month: '2-digit' })
const momentFmt = new Intl.DateTimeFormat('uk-UA', {
  timeZone: KYIV_TZ,
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
})

// kyivDay is the Kyiv calendar day (YYYY-MM-DD) of an instant.
export function kyivDay(d: Date): string {
  return isoDayFmt.format(d)
}

// formatMoment writes an RFC3339 time as «20.11.2026, 19:46» in Kyiv, ''
// for none.
export function formatMoment(iso?: string): string {
  if (!iso || iso.startsWith('0001-')) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : momentFmt.format(d)
}

// STALE_PLAN_MS is how old the last good read may be before the plan is
// shown as stale even without a failed attempt (the sync itself stopped).
const STALE_PLAN_MS = 2 * 60 * 60 * 1000

// stalePlanAsOf says when the plan of a day was last read, as «11:06» (or
// «28.11, 11:06» from another day), when that plan may be out of date:
// the day is today or later and the last attempt failed or the last good
// read is over two hours old. '' when the plan is current, a past day's
// (it is history), or was never read.
export function stalePlanAsOf(
  read: { attempted_at?: string; succeeded_at?: string; error?: string },
  day: string,
  now: Date = new Date(),
): string {
  if (!read.succeeded_at || read.succeeded_at.startsWith('0001-')) return ''
  const ok = new Date(read.succeeded_at)
  if (Number.isNaN(ok.getTime())) return ''
  if (day < kyivDay(now)) return ''
  if (!read.error && now.getTime() - ok.getTime() <= STALE_PLAN_MS) return ''
  return kyivDay(ok) === kyivDay(now) ? timeFmt.format(ok) : `${shortDateFmt.format(ok)}, ${timeFmt.format(ok)}`
}

export type OutageDay = { label: string; ranges: string[] }

// outageDays groups outages by the Kyiv day they start on — «сьогодні»,
// «завтра» or the date — each as «21:00–24:00». One that runs to the next
// midnight ends at 24:00, not 00:00.
export function outageDays(intervals: OutageInterval[], now: Date = new Date()): OutageDay[] {
  const today = kyivDay(now)
  const tomorrow = kyivDay(new Date(now.getTime() + DAY_MS))
  const days: OutageDay[] = []
  const byDay = new Map<string, OutageDay>()
  const sorted = [...intervals].sort((a, b) => a.start.localeCompare(b.start))
  for (const iv of sorted) {
    const start = new Date(iv.start)
    const end = new Date(iv.end)
    if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) continue
    const day = kyivDay(start)
    let entry = byDay.get(day)
    if (!entry) {
      const label = day === today ? 'сьогодні' : day === tomorrow ? 'завтра' : shortDateFmt.format(start)
      entry = { label, ranges: [] }
      byDay.set(day, entry)
      days.push(entry)
    }
    const endText = kyivDay(end) !== day && timeFmt.format(end) === '00:00' ? '24:00' : timeFmt.format(end)
    entry.ranges.push(`${timeFmt.format(start)}–${endText}`)
  }
  return days
}

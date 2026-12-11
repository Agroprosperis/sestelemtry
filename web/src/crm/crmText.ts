import type { CrmBody, CrmEvent, CrmReport, CrmReportStatus, CrmSignal } from './crmClient'

const KYIV_TZ = 'Europe/Kyiv'

// en-CA writes a date as YYYY-MM-DD.
const isoDayFmt = new Intl.DateTimeFormat('en-CA', { timeZone: KYIV_TZ, year: 'numeric', month: '2-digit', day: '2-digit' })
const timeFmt = new Intl.DateTimeFormat('uk-UA', {
  timeZone: KYIV_TZ,
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
})

// signalText says what the events are read from.
export function signalText(s: CrmSignal | undefined): string {
  return s === 'voltage' ? 'за напругою обленерго на вводах (реле РН)' : 'за вимикачами вводів'
}

// maskText is a voltage mask as typed: «0xC0».
export const maskText = (m: number) => '0x' + m.toString(16).toUpperCase()

const STATUS_TEXT: Record<CrmReportStatus, string> = {
  sent: 'надіслано',
  failed: 'не вдалося надіслати, буде ще спроба',
  rejected: 'CRM відхилила',
  no_data: 'немає даних за добу',
}

export function statusText(status: CrmReportStatus): string {
  return STATUS_TEXT[status] ?? status
}

// formatDay writes a YYYY-MM-DD day as «08.12.2026».
export function formatDay(iso: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(iso)
  return m ? `${m[3]}.${m[2]}.${m[1]}` : iso
}

// yesterday is the Kyiv day before now, YYYY-MM-DD: the latest closed day.
// It counts calendar days, not 24 hours, so the 23- and 25-hour days of the
// clock change do not skip or repeat one.
export function yesterday(now: Date = new Date()): string {
  const day = new Date(`${isoDayFmt.format(now)}T00:00:00Z`)
  day.setUTCDate(day.getUTCDate() - 1)
  return day.toISOString().slice(0, 10)
}

// parseEvents reads ap_events, a string that holds a JSON array. Anything
// else is an empty list, so a page never breaks on a body it did not make.
export function parseEvents(body?: CrmBody): CrmEvent[] {
  if (!body) return []
  try {
    const raw: unknown = JSON.parse(body.ap_events)
    if (!Array.isArray(raw)) return []
    return raw.flatMap((e) =>
      e && typeof e.type === 'string' && typeof e.date === 'string' ? [{ type: e.type, date: e.date }] : [],
    )
  } catch {
    return []
  }
}

// eventLine words the events of a day by Kyiv time, «вимкнено 12:01 · увімкнено 14:03», «» for none.
export function eventLine(events: CrmEvent[]): string {
  return events
    .map((e) => {
      const d = new Date(e.date)
      const at = Number.isNaN(d.getTime()) ? e.date : timeFmt.format(d)
      return `${e.type === 'powerOff' ? 'мережі немає' : 'мережа є'} ${at}`
    })
    .join(' · ')
}

// reportLine is one day of the ledger in a line: «08.12.2026 — надіслано, подій 2, покриття 100 %».
// A refusal adds the CRM's code and words as they came.
// shortError keeps of a gateway's JSON answer («HTTP 400: {…"message":"…"…}»)
// only its message; anything else is shown as it came.
export function shortError(msg = ''): string {
  const m = /^(HTTP \d+): \{.*"message"\s*:\s*"((?:[^"\\]|\\.)*)"/.exec(msg)
  return m ? `${m[1]}: ${m[2]}` : msg
}

export function reportLine(r: CrmReport): string {
  const parts = [`${formatDay(r.date)} — ${statusText(r.status)}`]
  if (r.status !== 'no_data') {
    parts.push(`подій ${r.event_count}`)
    parts.push(`покриття ${String(r.coverage_pct).replace('.', ',')} %`)
  }
  let line = parts.join(', ')
  if (r.status === 'failed' || r.status === 'rejected') {
    const why = [r.error_code, shortError(r.error_message)].filter(Boolean).join(' ')
    if (why) line += `: ${why}`
  }
  return line
}

import { describe, expect, it } from 'vitest'
import type { CrmBody, CrmReport } from './crmClient'
import { eventLine, formatDay, parseEvents, reportLine, yesterday } from './crmText'

const body = (events: string): CrmBody => ({ ap_date: '2026-12-08', ap_edrpou: '35599189', ap_senderid: 'x', ap_events: events })

const report = (patch: Partial<CrmReport>): CrmReport => ({
  organization_id: 'ze',
  date: '2026-12-08',
  status: 'sent',
  event_count: 2,
  coverage_pct: 99.5,
  ...patch,
})

describe('CRM report texts', () => {
  it('reads ap_events, a string that holds an array, and survives anything else', () => {
    const events = parseEvents(
      body('[{"type":"powerOff","date":"2026-12-08T10:01:00Z"},{"type":"powerOn","date":"2026-12-08T12:03:00Z"}]'),
    )
    expect(events).toEqual([
      { type: 'powerOff', date: '2026-12-08T10:01:00Z' },
      { type: 'powerOn', date: '2026-12-08T12:03:00Z' },
    ])
    expect(parseEvents(body('[]'))).toEqual([])
    expect(parseEvents(body('not json'))).toEqual([])
    expect(parseEvents(body('{"type":"powerOff"}'))).toEqual([])
    expect(parseEvents(undefined)).toEqual([])
  })

  it('words the events by Kyiv time', () => {
    // 10:01 and 12:03 UTC are 12:01 and 14:03 in Kyiv in December.
    const line = eventLine([
      { type: 'powerOff', date: '2026-12-08T10:01:00Z' },
      { type: 'powerOn', date: '2026-12-08T12:03:00Z' },
    ])
    expect(line).toBe('мережі немає 12:01 · мережа є 14:03')
  })

  it('writes a day of the ledger, with the CRM own words on a refusal', () => {
    expect(reportLine(report({}))).toBe('08.12.2026 — надіслано, подій 2, покриття 99,5 %')
    expect(reportLine(report({ status: 'no_data', event_count: 0, coverage_pct: 0 }))).toBe(
      '08.12.2026 — немає даних за добу',
    )
    expect(
      reportLine(
        report({ status: 'rejected', error_code: '0x80044331', error_message: 'A validation error occurred.' }),
      ),
    ).toBe('08.12.2026 — CRM відхилила, подій 2, покриття 99,5 %: 0x80044331 A validation error occurred.')
    expect(reportLine(report({ status: 'failed', error_message: 'немає відповіді CRM' }))).toContain(
      ': немає відповіді CRM',
    )
    const gateway =
      'HTTP 400: {"timestamp":1797014506856,"status":400,"error":"Bad Request","message":"Origin cannot be null","path":"/api/v1/crm/ap_outagereports"}'
    expect(reportLine(report({ status: 'rejected', error_message: gateway }))).toBe(
      '08.12.2026 — CRM відхилила, подій 2, покриття 99,5 %: HTTP 400: Origin cannot be null',
    )
  })

  it('knows the latest closed day in Kyiv', () => {
    // 22:30 UTC on the 9th is already the 10th in Kyiv, so the 9th is closed.
    expect(yesterday(new Date('2026-12-09T22:30:00Z'))).toBe('2026-12-09')
    expect(yesterday(new Date('2026-12-10T10:00:00Z'))).toBe('2026-12-09')
    // The clock changes on the last Sunday of March (a 23-hour day) and of
    // October (25 hours): the first minutes of the next day still name the
    // day that just ended.
    expect(yesterday(new Date('2026-03-29T21:10:00Z'))).toBe('2026-03-29') // 00:10 on 30.03 in Kyiv
    expect(yesterday(new Date('2026-10-25T22:10:00Z'))).toBe('2026-10-25') // 00:10 on 26.10 in Kyiv
    expect(formatDay('2026-12-09')).toBe('09.12.2026')
  })
})

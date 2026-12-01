import { describe, expect, it } from 'vitest'
import { formatMoment, outageDays, stalePlanAsOf } from './outageText'

// 20.11.2026 in Kyiv is UTC+2.
const now = new Date('2026-11-20T17:00:00Z')

describe('outageDays', () => {
  it('groups the stretches by Kyiv day and ends a day at 24:00', () => {
    expect(
      outageDays(
        [
          { start: '2026-11-21T02:00:00Z', end: '2026-11-21T04:00:00Z', kind: 'schedule' },
          { start: '2026-11-20T19:00:00Z', end: '2026-11-20T22:00:00Z', kind: 'schedule' },
          { start: '2026-11-21T18:00:00Z', end: '2026-11-21T22:00:00Z', kind: 'schedule' },
          { start: '2026-11-22T08:00:00Z', end: '2026-11-22T10:00:00Z', kind: 'other' },
        ],
        now,
      ),
    ).toEqual([
      { label: 'сьогодні', ranges: ['21:00–24:00'] },
      { label: 'завтра', ranges: ['04:00–06:00', '20:00–24:00'] },
      { label: '22.11', ranges: ['10:00–12:00'] },
    ])
  })

  it('skips what it cannot read', () => {
    expect(outageDays([{ start: 'nope', end: '2026-11-20T22:00:00Z', kind: 'schedule' }], now)).toEqual([])
  })
})

describe('stalePlanAsOf', () => {
  // 30.11.2026, 14:26 Kyiv; the last good read 11:06, then the cabinet hung.
  const at = new Date('2026-11-30T12:26:00Z')
  const failed = { attempted_at: '2026-11-30T11:53:42Z', succeeded_at: '2026-11-30T09:06:16Z', error: 'кабінет відповів 522' }

  it('names the time of the last good read while later attempts fail', () => {
    expect(stalePlanAsOf(failed, '2026-11-30', at)).toBe('11:06')
    expect(stalePlanAsOf(failed, '2026-12-01', at)).toBe('11:06')
  })

  it('names the day too when the read is from another one', () => {
    expect(stalePlanAsOf({ ...failed, succeeded_at: '2026-11-29T16:00:00Z' }, '2026-11-30', at)).toBe('29.11, 18:00')
  })

  it('flags a good read gone over two hours without a new one', () => {
    expect(stalePlanAsOf({ succeeded_at: '2026-11-30T09:06:16Z' }, '2026-11-30', at)).toBe('11:06')
    expect(stalePlanAsOf({ succeeded_at: '2026-11-30T11:40:00Z' }, '2026-11-30', at)).toBe('')
  })

  it('leaves a past day and a never-read station alone', () => {
    expect(stalePlanAsOf(failed, '2026-11-29', at)).toBe('')
    expect(stalePlanAsOf({ error: 'x' }, '2026-11-30', at)).toBe('')
  })
})

describe('formatMoment', () => {
  it('writes Kyiv time and nothing for a zero time', () => {
    expect(formatMoment('2026-11-20T17:46:00Z')).toBe('20.11.2026, 19:46')
    expect(formatMoment('0001-01-01T00:00:00Z')).toBe('')
    expect(formatMoment(undefined)).toBe('')
  })
})

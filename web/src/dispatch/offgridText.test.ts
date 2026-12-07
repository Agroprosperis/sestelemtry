import { describe, expect, it } from 'vitest'
import { at, dayOf, daysIn, duration, kw, rowTime, span, when, whole } from './offgridText'

const TZ = 'Europe/Kyiv'
const now = new Date('2026-12-02T08:00:00Z') // 10:00 in Kyiv

describe('span', () => {
  it('today: the times alone; midnight closes the day', () => {
    expect(span('2026-12-02T10:00:00Z', '2026-12-02T12:00:00Z', TZ, now)).toBe('12:00–14:00')
    expect(span('2026-12-02T18:00:00Z', '2026-12-02T22:00:00Z', TZ, now)).toBe('20:00–00:00')
  })

  // ems_offgrid_block_ui.md §13 п. 8: «01.12, 20:02–22:00» was a record
  // to 22:00 of 02.12.
  it('an end on another day goes with its date', () => {
    expect(span('2026-12-01T18:02:00Z', '2026-12-02T20:00:00Z', TZ, now)).toBe('01.12, 20:02 – 02.12, 22:00')
    expect(span('2026-12-01T18:00:00Z', '2026-12-01T20:00:00Z', TZ, now)).toBe('01.12 20:00–22:00')
  })

  it('withDay: the start dated whatever the day', () => {
    expect(span('2026-12-02T10:00:00Z', '2026-12-02T12:00:00Z', TZ, now, true)).toBe('02.12, 12:00–14:00')
  })
})

describe('duration', () => {
  it('drops a part that is zero', () => {
    expect(duration(28)).toBe('28\u00a0хв')
    expect(duration(180)).toBe('3\u00a0год')
    expect(duration(98)).toBe('1\u00a0год 38\u00a0хв')
    // §1 п.19: minutes after hours in two digits.
    expect(duration(65)).toBe('1\u00a0год 05\u00a0хв')
  })
})

// ems_offgrid_block_ui.md §1 п.18–19: «завтра» after midnight, the row's
// time against its group, the numbers' format.
describe('days and numbers', () => {
  const now = new Date('2026-12-03T14:00:00Z') // 16:00 in Kyiv
  it('says «завтра» or the date before a time on another day', () => {
    expect(when('2026-12-03T19:26:00Z', TZ, now)).toBe('21:26')
    expect(when('2026-12-03T23:30:00Z', TZ, now)).toBe('завтра 01:30')
    expect(at('2026-12-03T23:30:00Z', TZ, now)).toBe('завтра о\u00a001:30')
    expect(at('2026-12-05T06:00:00Z', TZ, now)).toBe('05.12 о\u00a008:00')
  })
  it('an outage over midnight: «завтра» in today\'s group, the date in a later one', () => {
    expect(rowTime('2026-12-03T20:00:00Z', '2026-12-04T00:00:00Z', TZ, now)).toBe('22:00 – завтра 02:00')
    expect(rowTime('2026-12-04T20:00:00Z', '2026-12-05T00:00:00Z', TZ, now)).toBe('22:00 – 05.12 02:00')
    expect(rowTime('2026-12-03T18:00:00Z', '2026-12-03T22:00:00Z', TZ, now)).toBe('20:00–00:00')
  })
  it('whole numbers: a no-break space for thousands, «−», never «−0»', () => {
    expect(whole(1310)).toBe('1\u00a0310')
    expect(whole(-218.4)).toBe('−218')
    expect(whole(-0.3)).toBe('0')
    expect(kw(1598)).toBe('1\u00a0598\u00a0кВт')
  })
})

// §14.10 п.78, 80: «завтра» is the next calendar day, also the night the
// clock goes back; in a row, no day on the row's own day, else from now.
describe('the day of a time', () => {
  it('is the calendar day, not now + 24 h', () => {
    const now = new Date('2026-10-24T21:30:00Z') // 25.10, 00:30 in Kyiv, summer time
    expect(dayOf('2026-10-25T22:10:00Z', 'Europe/Kyiv', now)).toBe('завтра') // 26.10, 00:10, winter time
  })

  it('in a row: none on its day, from now on another', () => {
    const now = new Date('2026-12-07T10:00:00Z')
    const days = daysIn('Europe/Kyiv', now, '2026-12-08T20:00:00Z')
    expect(days('2026-12-08T21:30:00Z')).toBe('')
    expect(days('2026-12-08T23:30:00Z')).toBe('09.12')
  })
})

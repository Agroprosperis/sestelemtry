import { describe, expect, it } from 'vitest'
import { duration, span } from './offgridText'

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
    expect(span('2026-12-01T18:00:00Z', '2026-12-01T20:00:00Z', TZ, now)).toBe('01.12, 20:00–22:00')
  })

  it('withDay: the start dated whatever the day', () => {
    expect(span('2026-12-02T10:00:00Z', '2026-12-02T12:00:00Z', TZ, now, true)).toBe('02.12, 12:00–14:00')
  })
})

describe('duration', () => {
  it('drops a part that is zero', () => {
    expect(duration(28)).toBe('28 хв')
    expect(duration(180)).toBe('3 год')
    expect(duration(98)).toBe('1 год 38 хв')
  })
})

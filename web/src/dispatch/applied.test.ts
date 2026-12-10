import { describe, expect, it } from 'vitest'
import { deliveryLine } from './applied'

// ems_plan_block_client.md §15.1 п.2: one line while the controller runs
// another version for over 3 min; none once they match.
describe('deliveryLine', () => {
  const now = new Date('2026-12-10T15:46:00Z')
  const clock = (iso: string) => iso.slice(11, 16)
  it('says the version on the controller and how long the new one waits', () => {
    const manifest = { state: 'applied', note: 'dispatch v38', appliedAt: '2026-12-10T15:40:00Z' }
    expect(deliveryLine({ version: 39, confirmedAt: '2026-12-10T15:40:00Z', manifest, now, clock })).toBe(
      'Контролер виконує версію 38 від 15:40; версія 39 не доставлена 6 хв',
    )
    expect(deliveryLine({ version: 39, confirmedAt: '2026-12-10T15:44:00Z', manifest, now, clock })).toBe('')
    expect(deliveryLine({ version: 38, confirmedAt: '2026-12-10T15:00:00Z', manifest, now, clock })).toBe('')
  })
  it('a version published and not taken', () => {
    const manifest = { state: 'pending', note: 'dispatch v39', issuedAt: '2026-12-10T15:41:00Z' }
    expect(deliveryLine({ version: 39, confirmedAt: '2026-12-10T15:41:00Z', manifest, now, clock })).toBe(
      'Версія 39 не доставлена 5 хв: контролер її ще не взяв',
    )
  })
})

import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { SupplyModeStrip } from './SupplyModeStrip'

const api = vi.hoisted(() => ({ fetchSupplyModes: vi.fn() }))
vi.mock('../../control/controlClient', () => api)

// ems_plan_block_client.md §15.3: the IoT2050's modes on the day's axis,
// each with its span in the hint.
describe('SupplyModeStrip', () => {
  it('draws the modes of the day with their spans', async () => {
    const day = new Date(2026, 11, 9)
    const at = (h: number, m: number) => new Date(2026, 11, 9, h, m).toISOString()
    api.fetchSupplyModes.mockResolvedValue([
      { from: at(0, 0), to: at(10, 0), mode: 'grid' },
      { from: at(10, 0), to: at(10, 3), mode: 'blackout' },
      { from: at(17, 58), to: at(19, 12), mode: 'island' },
    ])
    render(<SupplyModeStrip site="ze" anchor={day} />)
    const island = await screen.findByLabelText('острів 17:58–19:12 · 1 год 14 хв')
    expect(island).toHaveClass('is-island')
    expect(island.style.left).toBe(((17 * 60 + 58) / 1440) * 100 + '%')
    expect(screen.getByLabelText('знеструмлено 10:00–10:03 · 3 хв')).toBeInTheDocument()
    expect(api.fetchSupplyModes.mock.calls[0][0]).toBe('ze')
  })

  it('nothing for a site without the IoT2050', async () => {
    api.fetchSupplyModes.mockRejectedValue(new Error('unknown edge site'))
    const { container } = render(<SupplyModeStrip site="ab" anchor={new Date(2026, 11, 9)} />)
    await Promise.resolve()
    expect(container.querySelector('.supply-strip')).toBeNull()
  })
})

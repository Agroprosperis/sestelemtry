import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { EdgeSupply } from '../control/controlClient'
import { NO_DATA_ALLOCATION, type LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { EnergyPanel } from './EnergyPanel'

const TZ = 'Europe/Kyiv'
const ze = { latitude: 50.4, longitude: 30.5 }
const sp = (over: Partial<EdgeSupply>): EdgeSupply =>
  ({ mode: 'island', gen_min_pct: 30, gen_best_pct: [60, 70], soc_floor_pct: 20, ...over }) as unknown as EdgeSupply
const alloc = (over: Partial<LiveAllocation>): LiveAllocation => ({ ...NO_DATA_ALLOCATION, status: 'normal', genState: 'idle', ...over })
const inputs = (t1: boolean, t2: boolean, gen: boolean) => ({ t1, t2, gen, rn1: t1, rn2: t2, section: true, ess: true })

// The knives drawn: an open one lifted clear of its contact (§6: ≥ 2 px).
function knives(container: HTMLElement) {
  return [...container.querySelectorAll('.d-ep-breaker')].map((g) => {
    const [knife, contact] = [g.querySelector('line'), g.querySelector('.d-ep-contact')] as SVGLineElement[]
    const tip = { x: Number(knife.getAttribute('x2')), y: Number(knife.getAttribute('y2')) }
    const at = { x: Number(contact.getAttribute('x1')), y: (Number(contact.getAttribute('y1')) + Number(contact.getAttribute('y2'))) / 2 }
    return { on: g.classList.contains('on'), gap: Math.hypot(tip.x - at.x, tip.y - at.y) }
  })
}

describe('EnergyPanel', () => {
  // ems_offgrid_block_ui.md §6, the island 30.11 20:40: the text says
  // every node, both incomers and the generator's breaker.
  it('the island: the battery holds the bus, the grid gone, every knife open', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'island', essKw: 270, essState: 'discharging', loadKw: 270, loadState: 'consuming', socPercent: 44.6, gridState: 'offline', pvRatedKw: 0 })}
        location={ze}
        sp={sp({ inputs: inputs(false, false, false) })}
        timeZone={TZ}
        now={new Date('2026-11-30T18:40:00Z')}
      />,
    )
    expect(screen.getByText('Енергія зараз · 20:40')).toBeInTheDocument()
    expect(container).toHaveTextContent(
      'УЗЕ: острів: тримає шину; розряд 270 кВт; заряд 45 % · межа 20 %. Споживання 270 кВт. СЕС: ніч. Генератор не працює, вимикач генератора вимкнено. Мережі немає; ввід 1 вимкнено, ввід 2 вимкнено.',
    )
    const k = knives(container)
    expect(k).toHaveLength(3)
    expect(k.every((x) => !x.on && x.gap >= 2)).toBe(true)
    expect([...container.querySelectorAll('text.d-ep-name')].map((t) => t.textContent)).toContain('Генератор · Не працює')
  })

  // The grid 01.12 06:00: the import through incomer 1, its knife closed
  // and the arrow into the bus; incomer 2 open.
  it('the grid: the incomer that carries the power closed, with its arrow', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 278, loadState: 'consuming', gridKw: 278, gridState: 'importing', socPercent: 90 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })}
        timeZone={TZ}
        now={new Date('2026-12-01T04:00:00Z')}
      />,
    )
    expect(screen.getByText('Імпорт 278 кВт')).toBeInTheDocument()
    const k = knives(container)
    expect(k.filter((x) => x.on)).toHaveLength(1)
    expect(k.filter((x) => !x.on).every((x) => x.gap >= 2)).toBe(true)
    // Arrows: the load's and incomer 1's, nothing else moves.
    expect(container.querySelectorAll('.d-ep-arrow')).toHaveLength(2)
    expect(container).toHaveTextContent('ввід 1 увімкнено, ввід 2 вимкнено')
  })

  // 5 % is red; the generator at work says its loading under the node.
  it('the deep floor and the generator at work', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'generator', genKw: 400, genState: 'running', loadKw: 400, loadState: 'consuming', socPercent: 90, gridState: 'offline', essStopped: true })}
        location={ze}
        sp={sp({ mode: 'generator', soc_floor_pct: 5, gen_load_pct: 54, inputs: inputs(false, false, true) })}
        essWarn
        timeZone={TZ}
        now={new Date('2026-12-01T11:31:00Z')}
      />,
    )
    expect(screen.getByText('Зупинена')).toHaveClass('warn')
    expect(screen.getByText('заряд 90 % · межа 5 %')).toHaveClass('err')
    expect(container).toHaveTextContent('54 % · мінімум 30 %')
    expect(knives(container).find((x) => x.on)).toBeDefined()
  })

  // ems_offgrid_block_ui.md §6: the incomers are the site's parameter; one
  // incomer is one feeder, «ввід».
  it('one incomer by the site', () => {
    const { container } = render(
      <EnergyPanel
        allocation={alloc({ supplyMode: 'grid', loadKw: 100, loadState: 'consuming', gridKw: 100, gridState: 'importing', socPercent: 90 })}
        location={ze}
        sp={sp({ mode: 'grid', inputs: inputs(true, false, false) })}
        incomers={1}
        timeZone={TZ}
        now={new Date('2026-12-01T04:00:00Z')}
      />,
    )
    expect(knives(container)).toHaveLength(2)
    expect(container).toHaveTextContent('Імпорт 100 кВт; ввід увімкнено.')
    expect(container).not.toHaveTextContent('ввід 2')
  })
})

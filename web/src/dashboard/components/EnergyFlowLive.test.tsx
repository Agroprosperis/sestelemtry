import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EnergyFlowLive } from './EnergyFlowLive'
import {
  liveAllocationFromCurrent,
  NO_DATA_ALLOCATION,
} from '../transforms/liveAllocation'
import type { CurrentResponse } from '../../types'

afterEach(cleanup)

function buildAllocation(metrics: Record<string, number>, time = '2026-05-10T12:00:00Z') {
  const current: CurrentResponse = {
    organization_id: 'demo',
    metrics: {},
  }
  for (const [k, v] of Object.entries(metrics)) {
    current.metrics[k] = {
      metric_key: k,
      value: v,
      time,
    }
  }
  return liveAllocationFromCurrent(current)
}

// pde's last readings before its SmartLoggers went silent on 18.11.
const PDE_LAST = {
  active_pv_power_kw: 75.87,
  load_power_kw: 194.43,
  grid_connected_active_power_kw: 280.5,
  active_ess_power_kw: -161.94,
  soc_percent: 67.3,
}

// layoutOf fakes the browser's layout for the measuring: jsdom has none.
// Boxes are [left, top, right, bottom] in px by class name.
function fakeLayout(boxes: Record<string, [number, number, number, number]>) {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      cb: () => void
      constructor(cb: () => void) {
        this.cb = cb
      }
      observe() {
        this.cb()
      }
      unobserve() {}
      disconnect() {}
    },
  )
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
    const hit = Object.entries(boxes).find(([cls]) => this.classList.contains(cls))
    const [left, top, right, bottom] = hit ? hit[1] : [0, 0, 0, 0]
    return { left, top, right, bottom, width: right - left, height: bottom - top, x: left, y: top, toJSON: () => ({}) }
  })
}

describe('EnergyFlowLive lines meet the cards', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  const active = buildAllocation({
    active_pv_power_kw: 5,
    load_power_kw: 20,
    active_ess_power_kw: 15,
    grid_connected_active_power_kw: 0,
  })
  const pathOf = (container: HTMLElement, edge: string) =>
    container.querySelector(`.energy-flow-live-path[data-edge="${edge}"]`)?.getAttribute('d') ?? ''

  it('leaves the bottom edge of an upper card that stands over the hub (compact)', () => {
    // A 500×500 stage: the cards end at 22% / start at 72%, as their
    // content makes them, not at the 28% / 72% the static paths assume.
    fakeLayout({
      'energy-flow-live-stage': [0, 0, 500, 500],
      'energy-flow-live-node--pv': [10, 15, 200, 110],
      'energy-flow-live-node--load': [300, 15, 490, 110],
      'energy-flow-live-node--ess': [10, 360, 200, 485],
      'energy-flow-live-node--grid': [300, 360, 490, 485],
      'energy-flow-live-hub': [195, 218, 305, 282],
    })
    const { container } = render(<EnergyFlowLive allocation={active} variant="compact" />)
    // upper cards: from their bottom edge (y 110), down to the hub
    expect(pathOf(container, 'pv')).toMatch(/^M 300 110 C/)
    // load runs hub→load, so its path starts at the hub and ends on the card
    expect(pathOf(container, 'load')).toMatch(/, 700 110$/)
    // lower cards: from their top edge (y 360), up to the hub
    expect(pathOf(container, 'ess')).toMatch(/^M 300 360 C/)
  })

  it('leaves the side of a card that has room before the hub (wide)', () => {
    fakeLayout({
      'energy-flow-live-stage': [0, 0, 1000, 500],
      'energy-flow-live-node--pv': [20, 12, 240, 92],
      'energy-flow-live-node--load': [760, 12, 980, 92],
      'energy-flow-live-node--ess': [20, 408, 240, 488],
      'energy-flow-live-node--grid': [760, 408, 980, 488],
      'energy-flow-live-hub': [410, 211, 590, 289],
    })
    const { container } = render(<EnergyFlowLive allocation={active} />)
    // pv: from the right edge of its card at mid height (52), no floating start
    expect(pathOf(container, 'pv')).toMatch(/^M 240 52 C/)
    expect(pathOf(container, 'load')).toMatch(/, 760 52$/)
    expect(pathOf(container, 'ess')).toMatch(/^M 240 448 C/)
  })

  it('keeps the static paths while nothing is measured', () => {
    const { container } = render(<EnergyFlowLive allocation={active} />)
    expect(pathOf(container, 'pv')).toBe('M 300 140 C 360 140, 380 230, 440 230')
  })
})

describe('EnergyFlowLive', () => {
  it('renders all four corner cards and the central hub', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 42.6,
      load_power_kw: 51.4,
      grid_connected_active_power_kw: -1.8,
      active_ess_power_kw: 8.6,
      soc_percent: 84,
    })
    render(<EnergyFlowLive allocation={allocation} />)

    expect(screen.getByText('СЕС')).toBeInTheDocument()
    expect(screen.getByText('Споживання')).toBeInTheDocument()
    expect(screen.getByText('УЗЕ')).toBeInTheDocument()
    expect(screen.getByText('Мережа')).toBeInTheDocument()
    expect(screen.getByText(/SOC 84%/)).toBeInTheDocument()
    expect(screen.getAllByText(/^експорт$/i).length).toBeGreaterThan(0)
  })

  it('prints the grid voltage on the grid node when the site reports one', () => {
    const allocation = buildAllocation({ grid_connected_active_power_kw: -45.88, load_power_kw: 45.88 })
    const { container, rerender } = render(<EnergyFlowLive allocation={allocation} />)
    expect(container.querySelector('.energy-flow-live-node-volt')).toBeNull()

    rerender(
      <EnergyFlowLive
        allocation={allocation}
        gridVoltage={{ kind: 'line', volts: [390.6, 394, 394.5], at: new Date('2026-05-10T12:00:00Z') }}
      />,
    )
    const volt = screen.getByText('Uл 391/394/395 В')
    expect(volt.closest('.energy-flow-live-node--grid')).not.toBeNull()
    expect(volt.getAttribute('title')).toContain('Лінійна')
  })

  it('renders four animated edges', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 5,
      load_power_kw: 5,
      grid_connected_active_power_kw: 0,
      active_ess_power_kw: 0,
    })
    const { container } = render(<EnergyFlowLive allocation={allocation} />)
    const edges = container.querySelectorAll('.energy-flow-live-path')
    expect(edges.length).toBe(4)
    const dataIds = Array.from(edges).map((p) => p.getAttribute('data-edge'))
    expect(dataIds).toEqual(expect.arrayContaining(['pv', 'load', 'ess', 'grid']))
  })

  it('puts a direction arrow on each active edge only', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 5,
      load_power_kw: 5,
      grid_connected_active_power_kw: 0,
      active_ess_power_kw: 0,
    })
    const { container } = render(<EnergyFlowLive allocation={allocation} />)
    const arrows = Array.from(container.querySelectorAll('.energy-flow-live-arrow')).map((a) => a.getAttribute('data-edge'))
    expect(arrows.sort()).toEqual(['load', 'pv'])
  })

  it('turns the arrows with the flow: import toward the hub, export toward the grid', () => {
    const rotation = (metrics: Record<string, number>, edge: string) => {
      const { container, unmount } = render(<EnergyFlowLive allocation={buildAllocation(metrics)} />)
      const style = container.querySelector<HTMLElement>(`.energy-flow-live-arrow[data-edge="${edge}"]`)?.style.transform ?? ''
      unmount()
      return Number(/rotate\((-?[\d.]+)deg\)/.exec(style)?.[1])
    }
    // The grid sits right of the hub: import points left, export right.
    const importing = rotation({ grid_connected_active_power_kw: 8, load_power_kw: 8 }, 'grid')
    const exporting = rotation({ grid_connected_active_power_kw: -8, active_pv_power_kw: 8 }, 'grid')
    expect(Math.abs(importing)).toBeGreaterThan(90)
    expect(Math.abs(exporting)).toBeLessThan(90)
    // Charge and discharge point the battery's arrow opposite ways.
    const discharging = rotation({ active_ess_power_kw: 20, load_power_kw: 20 }, 'ess')
    const charging = rotation({ active_ess_power_kw: -20, active_pv_power_kw: 20 }, 'ess')
    expect(Math.abs(Math.abs(discharging - charging) - 180)).toBeLessThan(1)
  })

  it('marks idle edges so the marching animation does not run', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 0,
      load_power_kw: 0,
      grid_connected_active_power_kw: 0,
      active_ess_power_kw: 0,
    })
    const { container } = render(<EnergyFlowLive allocation={allocation} />)
    const edges = container.querySelectorAll('.energy-flow-live-path.is-idle')
    expect(edges.length).toBe(4)
  })

  it('renders no_data state without crashing', () => {
    const { container } = render(<EnergyFlowLive allocation={NO_DATA_ALLOCATION} />)
    expect(container.querySelector('.energy-flow-live-status.is-stale')).toBeTruthy()
    expect(container.querySelector('.energy-flow-live-hub.is-stale')).toBeTruthy()
    expect(screen.getAllByText(/Немає даних/).length).toBeGreaterThan(0)
    expect(screen.getByText(/без даних/i)).toBeInTheDocument()
  })

  it('shows importing balance when grid pulls energy', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 0,
      load_power_kw: 8,
      grid_connected_active_power_kw: 8,
      active_ess_power_kw: 0,
    })
    render(<EnergyFlowLive allocation={allocation} />)
    expect(screen.getAllByText(/імпорт/i).length).toBeGreaterThan(0)
  })

  it('draws the generator as a fifth node and says the grid is gone', () => {
    const allocation = buildAllocation({
      active_pv_power_kw: 20,
      active_ess_power_kw: 0,
      grid_breakers_on_bits: 0,
      gen_breakers_on_bits: 1,
      active_gen_power_kw: 80,
      gen_loading_pct: 40,
    })
    const { container } = render(<EnergyFlowLive allocation={allocation} />)
    const genNode = container.querySelector('.energy-flow-live-node--gen')
    expect(genNode).not.toBeNull()
    expect(genNode?.getAttribute('data-state')).toBe('running')
    expect(screen.getByText('Генератор')).toBeInTheDocument()
    expect(screen.getByText('Працює · 40%')).toBeInTheDocument()
    expect(screen.getByText('Мережі немає')).toBeInTheDocument()
    expect(screen.getByText('Від генератора')).toBeInTheDocument()
    const edges = Array.from(container.querySelectorAll('.energy-flow-live-path')).map((p) => p.getAttribute('data-edge'))
    expect(edges).toContain('gen')
  })

  it('captions the hub by the supply mode', () => {
    // The KE island of 16.11: СЕС covers the load and charges the battery.
    const island = buildAllocation({
      active_pv_power_kw: 207.6,
      active_ess_power_kw: -110,
      grid_breakers_on_bits: 0,
      gen_breakers_on_bits: 0,
      gen_bus_voltage_a_v: 232,
    })
    const { container, rerender } = render(<EnergyFlowLive allocation={island} />)
    expect(screen.getByText('Острів: живлення від УЗЕ')).toBeInTheDocument()
    expect(container.querySelector('.energy-flow-live-hub')).toHaveTextContent('97.6 kW')

    const blackout = buildAllocation({
      active_pv_power_kw: 0,
      active_ess_power_kw: 0,
      grid_breakers_on_bits: 0,
      gen_breakers_on_bits: 0,
      gen_bus_voltage_a_v: 0,
    })
    rerender(<EnergyFlowLive allocation={blackout} />)
    expect(screen.getAllByText('Без живлення').length).toBeGreaterThan(0)
  })

  // A station that stopped reporting keeps answering /current with its
  // last readings. Live, they must not pass for the present.
  it('says the station went silent instead of showing its last readings as now', () => {
    const twoDaysAgo = new Date(Date.now() - 2 * 24 * 3600 * 1000)
    twoDaysAgo.setHours(13, 35, 0, 0)
    const allocation = buildAllocation(PDE_LAST, twoDaysAgo.toISOString())
    const { container } = render(<EnergyFlowLive allocation={allocation} variant="compact" live />)

    const hub = container.querySelector('.energy-flow-live-hub')
    expect(hub).toHaveClass('is-stale')
    expect(hub).toHaveTextContent('Немає звʼязку')
    const day = String(twoDaysAgo.getDate()).padStart(2, '0')
    const month = String(twoDaysAgo.getMonth() + 1).padStart(2, '0')
    expect(hub).toHaveTextContent(`з ${day}.${month} 13:35`)
    expect(container).not.toHaveTextContent('75.87')
    expect(container).not.toHaveTextContent('280.5')
    expect(container).not.toHaveTextContent('SOC 67%')
    expect(container.querySelectorAll('.energy-flow-live-path.is-idle').length).toBe(4)
  })

  it('leaves a historical snapshot as it was', () => {
    const allocation = buildAllocation(PDE_LAST, '2026-11-18T11:35:08Z')
    const { container } = render(<EnergyFlowLive allocation={allocation} variant="compact" />)
    expect(container.querySelector('.energy-flow-live-hub')).toHaveTextContent('У нормі')
    expect(container).toHaveTextContent('75.87 kW')
    expect(screen.getByText(/SOC 67%/)).toBeInTheDocument()
  })

  it('keeps four nodes for a site without a generator', () => {
    const allocation = buildAllocation({ active_pv_power_kw: 5, active_ess_power_kw: 0, grid_connected_active_power_kw: 0 })
    const { container } = render(<EnergyFlowLive allocation={allocation} />)
    expect(container.querySelector('.energy-flow-live-node--gen')).toBeNull()
    expect(container.querySelector('.energy-flow-live-stage.has-gen')).toBeNull()
  })
})

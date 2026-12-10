import { useEffect, useState } from 'react'
import {
  BatteryCharging,
  BatteryFull,
  Buildings,
  Engine,
  Lightning,
  Sun,
  SunDim,
} from '@phosphor-icons/react'
import type { RegisterMeta } from '../../types'
import { useCssVar } from '../../theme/useChartChrome'
import { formatChartNumber } from '../format'
import { formatGridVoltage, gridVoltageTitle, type GridVoltage } from '../transforms/gridVoltage'
import {
  NO_DATA_ALLOCATION,
  type LiveAllocation,
  type LiveEssState,
  type LiveGenState,
  type LiveGridState,
  type LiveLoadState,
  type LivePvState,
  type SupplyMode,
} from '../transforms/liveAllocation'
import { essStatus, pvStatus, sunUp, type FlowCommands, type Location } from '../transforms/nodeStatus'
import { ModbusAddr } from './ModbusAddr'

// LIVE_STALE_MS is how old the freshest reading may get before the live
// diagram stops presenting it as now. The collector polls every second,
// so minutes of silence mean the station is not reporting.
export const LIVE_STALE_MS = 5 * 60 * 1000

// EnergyFlowLive renders a real-time site-wide power flow diagram.
// Four corner nodes (PV / Load / Battery / Grid) connect to a
// central hub via bezier paths whose flowing-dot animation marches
// in the direction the energy is currently moving. The diagram
// reads at a glance: which sources are active, where they're
// pushing power, and whether the site is net-importing or
// net-exporting from the grid.
//
// Implementation note: we use a hybrid HTML+SVG layout — corner
// cards and the hub are HTML divs (so Phosphor icons, fonts and
// progress bars stay native) absolutely positioned over an SVG
// connection layer that hosts the cubic bezier paths. The
// container locks a 2:1 aspect ratio so SVG coordinates and CSS
// percentages stay in sync when the dashboard resizes. The SVG
// uses viewBox 0 0 1000 500 with preserveAspectRatio="xMidYMid
// meet" so paths never distort, while corner cards use the same
// percentage breakdown so they sit exactly on the SVG anchor
// points.
//
// Animation: each active path uses stroke-dasharray + animated
// stroke-dashoffset (CSS `live-flow-march` keyframe) to produce
// the marching-dots effect. The animation-direction flips for
// reversed flows (charging battery, importing grid). Speed
// scales with the absolute kW magnitude — busier flows march
// faster — bounded so a 0.1 kW trickle still moves visibly and
// a 50 kW surge doesn't blur into a solid line.

type EdgeId = 'pv' | 'load' | 'ess' | 'grid' | 'gen'

type EdgeShape = {
  // d is the cubic bezier from the corner-card-side anchor toward
  // the hub. dReverse swaps endpoints (used when the energy flows
  // hub→corner; the visual stroke is identical, only the marching
  // direction flips).
  d: string
  dReverse: string
}

// Path coordinates assume viewBox 0 0 1000 500 with
// preserveAspectRatio="none" so anchor points scale 1:1 with
// the stage's percentage-positioned cards. Card edges:
//   PV   right=300,  Y=140
//   Load left =700,  Y=140
//   ESS  right=300,  Y=360
//   Grid left =700,  Y=360
// Hub anchors at left=440 / right=560, top=230 / bottom=270.
// The generator node sits under the hub on the wide stage, where the
// bottom row leaves room between УЗЕ and Мережа, and at the left edge
// between СЕС and УЗЕ on the compact one.
const GEN_EDGE_WIDE: EdgeShape = {
  d: 'M 500 400 C 500 360, 500 330, 500 290',
  dReverse: 'M 500 290 C 500 330, 500 360, 500 400',
}
const GEN_EDGE_COMPACT: EdgeShape = {
  d: 'M 300 250 C 360 250, 380 250, 440 250',
  dReverse: 'M 440 250 C 380 250, 360 250, 300 250',
}

const EDGE_SHAPES: Record<Exclude<EdgeId, 'gen'>, EdgeShape> = {
  pv: {
    d: 'M 300 140 C 360 140, 380 230, 440 230',
    dReverse: 'M 440 230 C 380 230, 360 140, 300 140',
  },
  load: {
    d: 'M 700 140 C 640 140, 620 230, 560 230',
    dReverse: 'M 560 230 C 620 230, 640 140, 700 140',
  },
  ess: {
    d: 'M 300 360 C 360 360, 380 270, 440 270',
    dReverse: 'M 440 270 C 380 270, 360 360, 300 360',
  },
  grid: {
    d: 'M 700 360 C 640 360, 620 270, 560 270',
    dReverse: 'M 560 270 C 620 270, 640 360, 700 360',
  },
}

const COLORS = {
  pv: '#3b82f6',
  load: '#7c3aed',
  essCharge: '#3b82f6',
  essDischarge: '#22c55e',
  gridImport: '#f59e0b',
  gridExport: '#22c55e',
  gen: '#c2410c',
}

// IDLE_OPACITY and the marching-speed bounds keep the diagram
// readable across the full dynamic range. 0.18 leaves the path
// ghosted but visible, so the topology always reads even when
// every source is offline.
const IDLE_OPACITY = 0.18

// Size of the corner-card Phosphor icons. Picked to balance
// visual weight against the kW number — both should read in
// roughly one glance without either dominating the card.
const ICON_SIZE = 22

function clampSpeed(kw: number): number {
  // Map kW magnitude → animation-duration in seconds. Lower
  // duration = faster march. Bounds picked empirically so a
  // 0.1 kW idle leak still moves perceptibly (3 s/period) and
  // 50 kW peaks don't smear past the eye (0.6 s/period).
  const abs = Math.abs(kw)
  if (!Number.isFinite(abs) || abs <= 0) return 3
  const maxKw = 50
  const ratio = Math.min(abs / maxKw, 1)
  return 3 - 2.4 * ratio
}

function formatKw(value: number | null): string {
  if (value === null) return '—'
  return `${formatChartNumber(value)} kW`
}

function formatSeconds(seconds: number): string {
  if (seconds < 60) return `${seconds} с`
  const m = Math.floor(seconds / 60)
  const s = seconds % 60
  return s === 0 ? `${m} хв` : `${m} хв ${s} с`
}

// formatLostSince is when the last reading came: the time alone on the
// same day, with the date otherwise.
function formatLostSince(at: Date, now: number): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  const time = `${pad(at.getHours())}:${pad(at.getMinutes())}`
  const today = new Date(now)
  const sameDay =
    at.getFullYear() === today.getFullYear() && at.getMonth() === today.getMonth() && at.getDate() === today.getDate()
  return sameDay ? time : `${pad(at.getDate())}.${pad(at.getMonth() + 1)} ${time}`
}

type EdgeRender = {
  id: EdgeId
  d: string
  color: string
  active: boolean
  speedSec: number
}

// VIEW_W × VIEW_H is the SVG layer's viewBox.
const VIEW_W = 1000
const VIEW_H = 500

// edgeMidpoint is the middle of an edge's cubic bezier ("M x0 y0 C x1 y1,
// x2 y2, x3 y3") and its heading there, in viewBox units: where the
// direction arrow sits and which way the energy goes.
function edgeMidpoint(d: string): { x: number; y: number; dx: number; dy: number } | null {
  const n = d.match(/-?\d+(\.\d+)?/g)?.map(Number)
  if (!n || n.length !== 8) return null
  const [x0, y0, x1, y1, x2, y2, x3, y3] = n
  return {
    x: (x0 + 3 * x1 + 3 * x2 + x3) / 8,
    y: (y0 + 3 * y1 + 3 * y2 + y3) / 8,
    dx: 0.75 * (x3 + x2 - x1 - x0),
    dy: 0.75 * (y3 + y2 - y1 - y0),
  }
}

// arrowDegrees turns a viewBox heading into the on-screen angle of the
// arrow. The SVG stretches to the stage (preserveAspectRatio="none"),
// whose width / height (ratio) differs by layout, so the heading is
// scaled by it before the angle is taken.
function arrowDegrees(dx: number, dy: number, ratio: number): number {
  return (Math.atan2(dy / VIEW_H, (dx * ratio) / VIEW_W) * 180) / Math.PI
}

type CornerId = Exclude<EdgeId, 'gen'>

// Box is an element's rectangle in px, relative to the stage.
type Box = { left: number; top: number; right: number; bottom: number }

// StageLayout is where the cards and the hub really are on the stage.
// The cards' height follows their content (a battery card carries the
// SOC bar), so the % offsets the static paths start from cannot be
// trusted to meet the card edges.
type StageLayout = {
  width: number
  height: number
  nodes: Partial<Record<CornerId, Box>>
  hub: Box | null
}

const CORNERS: readonly CornerId[] = ['pv', 'load', 'ess', 'grid']

function measureStage(stage: HTMLElement): StageLayout | null {
  const s = stage.getBoundingClientRect()
  if (!(s.width > 0 && s.height > 0)) return null
  const box = (el: Element | null): Box | null => {
    if (!el) return null
    const r = el.getBoundingClientRect()
    return {
      left: Math.round(r.left - s.left),
      top: Math.round(r.top - s.top),
      right: Math.round(r.right - s.left),
      bottom: Math.round(r.bottom - s.top),
    }
  }
  const nodes: StageLayout['nodes'] = {}
  for (const id of CORNERS) {
    const b = box(stage.querySelector(`.energy-flow-live-node--${id}`))
    if (b) nodes[id] = b
  }
  return {
    width: Math.round(s.width),
    height: Math.round(s.height),
    nodes,
    hub: box(stage.querySelector('.energy-flow-live-hub')),
  }
}

function sameLayout(a: StageLayout | null, b: StageLayout | null): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}

// useStageLayout follows the stage, its cards and the hub; null until
// measured, or without ResizeObserver, when the static paths stand.
function useStageLayout(): [(el: HTMLDivElement | null) => void, StageLayout | null] {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const [layout, setLayout] = useState<StageLayout | null>(null)
  useEffect(() => {
    if (!el || typeof ResizeObserver === 'undefined') return
    const watched = new Set<Element>()
    function measure() {
      // A card that came later (the generator) is watched from then on.
      for (const n of el!.querySelectorAll('.energy-flow-live-node, .energy-flow-live-hub')) {
        if (!watched.has(n)) {
          watched.add(n)
          observer.observe(n)
        }
      }
      const next = measureStage(el!)
      setLayout((prev) => (sameLayout(prev, next) ? prev : next))
    }
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [el])
  return [setEl, layout]
}

// Where each corner edge meets the hub, in viewBox units, and the fixed
// x its static path leaves the card from.
const HUB_END: Record<CornerId, { x: number; y: number }> = {
  pv: { x: 440, y: 230 },
  load: { x: 560, y: 230 },
  ess: { x: 440, y: 270 },
  grid: { x: 560, y: 270 },
}
const VERTICAL_START_X: Record<CornerId, number> = { pv: 300, load: 700, ess: 300, grid: 700 }

// A card with less than this between it and the hub (px) cannot be
// reached from its side: the narrow stages put it over the hub's column,
// and its edge toward the hub is the top or bottom one.
const SIDE_LINK_MIN_PX = 40
const EDGE_INSET_PX = 8

const round1 = (n: number) => Math.round(n * 10) / 10

function bezier(sx: number, sy: number, c1x: number, c1y: number, c2x: number, c2y: number, ex: number, ey: number): EdgeShape {
  const p = (...n: number[]) => n.map(round1).join(' ')
  return {
    d: `M ${p(sx, sy)} C ${p(c1x, c1y)}, ${p(c2x, c2y)}, ${p(ex, ey)}`,
    dReverse: `M ${p(ex, ey)} C ${p(c2x, c2y)}, ${p(c1x, c1y)}, ${p(sx, sy)}`,
  }
}

// measuredShape is a corner edge from the card's own edge to the hub:
// from the side facing the hub when there is room (the wide stage), else
// from its top or bottom edge, so the line never starts in the air.
function measuredShape(id: CornerId, layout: StageLayout): EdgeShape | null {
  const card = layout.nodes[id]
  const hub = layout.hub
  if (!card || !hub) return null
  const toX = (px: number) => (px / layout.width) * VIEW_W
  const toY = (px: number) => (px / layout.height) * VIEW_H
  const leftCard = id === 'pv' || id === 'ess'
  const upperCard = id === 'pv' || id === 'load'
  const end = HUB_END[id]
  const gap = leftCard ? hub.left - card.right : card.left - hub.right
  if (gap < SIDE_LINK_MIN_PX) {
    const inset = toX(EDGE_INSET_PX)
    const sx = Math.min(Math.max(VERTICAL_START_X[id], toX(card.left) + inset), toX(card.right) - inset)
    const sy = toY(upperCard ? card.bottom : card.top)
    const mid = (end.y - sy) / 2
    return bezier(sx, sy, sx, sy + mid, end.x, end.y - mid, end.x, end.y)
  }
  const sx = toX(leftCard ? card.right : card.left)
  const sy = toY((card.top + card.bottom) / 2)
  const reach = 0.43 * (end.x - sx)
  return bezier(sx, sy, sx + reach, sy, end.x - reach, end.y, end.x, end.y)
}

// cornerShapes are the four corner edges: from the measured cards, else
// the static paths.
function cornerShapes(layout: StageLayout | null): Record<CornerId, EdgeShape> {
  const shapes = { ...EDGE_SHAPES }
  if (layout) {
    for (const id of CORNERS) shapes[id] = measuredShape(id, layout) ?? shapes[id]
  }
  return shapes
}

function buildEdges(
  allocation: LiveAllocation,
  idle: string,
  compact: boolean,
  shapes: Record<CornerId, EdgeShape> = EDGE_SHAPES,
): EdgeRender[] {
  const pvActive = allocation.pvState !== 'idle'
  const loadActive = allocation.loadState !== 'idle'
  const essActive = allocation.essState !== 'idle'
  const gridActive =
    allocation.gridState === 'importing' ||
    allocation.gridState === 'exporting'
  const genActive = allocation.genState === 'running'
  const gen: EdgeRender[] =
    allocation.genState === null
      ? []
      : [
          {
            id: 'gen',
            // The generator only ever feeds the hub.
            d: (compact ? GEN_EDGE_COMPACT : GEN_EDGE_WIDE).d,
            color: genActive ? COLORS.gen : idle,
            active: genActive,
            speedSec: clampSpeed(allocation.genKw),
          },
        ]
  return [
    ...gen,
    {
      id: 'pv',
      // PV always feeds inward when generating; the corner→hub
      // direction matches the sun-as-source convention.
      d: shapes.pv.d,
      color: pvActive ? COLORS.pv : idle,
      active: pvActive,
      speedSec: clampSpeed(allocation.pvKw),
    },
    {
      id: 'load',
      // hub→load — energy always exits the hub toward the load.
      d: shapes.load.dReverse,
      color: loadActive ? COLORS.load : idle,
      active: loadActive,
      speedSec: clampSpeed(allocation.loadKw),
    },
    {
      id: 'ess',
      // ESS direction depends on state: discharging → ESS→hub
      // (forward), charging → hub→ESS (reverse). When idle the
      // path is rendered ghosted in the forward orientation so
      // the dashed pattern doesn't visibly snap when state flips.
      d:
        allocation.essState === 'charging'
          ? shapes.ess.dReverse
          : shapes.ess.d,
      color:
        allocation.essState === 'charging'
          ? COLORS.essCharge
          : allocation.essState === 'discharging'
            ? COLORS.essDischarge
            : idle,
      active: essActive,
      speedSec: clampSpeed(allocation.essKw),
    },
    {
      id: 'grid',
      // Grid: exporting → hub→grid (reverse), importing →
      // grid→hub (forward). Same idle handling as ESS.
      d:
        allocation.gridState === 'exporting'
          ? shapes.grid.dReverse
          : shapes.grid.d,
      color:
        allocation.gridState === 'exporting'
          ? COLORS.gridExport
          : allocation.gridState === 'importing'
            ? COLORS.gridImport
            : idle,
      active: gridActive,
      speedSec: clampSpeed(allocation.gridKw),
    },
  ]
}

type Props = {
  allocation: LiveAllocation
  // variant === 'compact' renders a slimmed-down version with no
  // header and tighter card/hub sizing — designed to live inside
  // a metrics panel column where vertical space is limited. The
  // visual semantics (anchor coordinates, animation, edges) stay
  // identical so operators see the same shape, just smaller.
  variant?: 'default' | 'compact'
  // wrapInSection controls whether to wrap the diagram in its own
  // <section.chart-card>. When the diagram is embedded inside a
  // sibling card (e.g. the snapshot card on the metrics panel) we
  // skip the wrapper to avoid nested chart-card chrome.
  wrapInSection?: boolean
  // debug + registers, when both provided, surface the Modbus
  // register address next to each node's title. Defaults are off
  // so callers that don't care (e.g. the standalone diagram in
  // ops tooling) don't have to thread them through.
  debug?: boolean
  registers?: Record<string, RegisterMeta> | null
  // gridVoltage, when the site reports one, is printed on the «Мережа»
  // node next to the import / export status.
  gridVoltage?: GridVoltage | null
  // live marks the diagram as showing the present: readings older than
  // LIVE_STALE_MS then give way to «Немає звʼязку». A historical
  // snapshot leaves it off.
  live?: boolean
  // commands are the starts and stops under way (§10.7: «Запускається»);
  // location tells the PV's night from its stop.
  commands?: FlowCommands
  location?: Location | null
}

export function EnergyFlowLive({
  allocation: received,
  variant = 'default',
  wrapInSection = true,
  debug = false,
  registers = null,
  gridVoltage = null,
  live = false,
  commands,
  location = null,
}: Props) {
  // ageSeconds drives the "Updated N seconds ago" pill in the
  // header. We re-tick every second instead of recomputing on
  // each render so the value is correct even when /current
  // happens to return the same payload.
  const [now, setNow] = useState<number>(() => Date.now())
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])

  const idle = useCssVar('--border-strong', '#cbd5e1')
  // Hub chrome was COLORS.hub (#0f172a); .energy-flow-live-hub already uses var(--text).

  const ageSeconds =
    received.observedAt === null
      ? null
      : Math.max(0, Math.floor((now - received.observedAt.getTime()) / 1000))
  // A station that stopped reporting keeps answering /current with its
  // last readings; shown as now they would pass for a working site.
  const lostSince =
    live && received.observedAt !== null && now - received.observedAt.getTime() > LIVE_STALE_MS
      ? received.observedAt
      : null
  const lost = lostSince !== null
  const allocation: LiveAllocation = lost
    ? { ...NO_DATA_ALLOCATION, observedAt: received.observedAt, genState: received.genState === null ? null : 'stale' }
    : received
  const quiet = lost || allocation.status === 'no_data'

  const isCompact = variant === 'compact'

  const [stageRef, stageLayout] = useStageLayout()
  const edges = buildEdges(allocation, idle, isCompact, cornerShapes(stageLayout))
  const stageRatio = stageLayout ? stageLayout.width / stageLayout.height : VIEW_W / VIEW_H

  const balanceLabel = lostSince
    ? { kw: '—', text: `з ${formatLostSince(lostSince, now)}` }
    : describeBalance(allocation)
  const hubStatus = lost ? 'Немає звʼязку' : allocation.status === 'no_data' ? 'Немає даних' : 'У нормі'
  const hasGen = allocation.genState !== null

  const header = !isCompact && (
    <header className="energy-flow-live-header">
      <h2>Перетік потужності зараз</h2>
      <span className={`energy-flow-live-status${quiet ? ' is-stale' : ''}`} aria-live="polite">
        <span className="energy-flow-live-dot" aria-hidden="true" />
        {lostSince
          ? `Немає звʼязку з ${formatLostSince(lostSince, now)}`
          : allocation.status === 'no_data'
            ? 'Немає даних'
            : ageSeconds === null
              ? 'Оновлення…'
              : `Оновлено ${formatSeconds(ageSeconds)} тому`}
      </span>
    </header>
  )

  const body = (
    <>
      {header}
      <div ref={stageRef} className={`energy-flow-live-stage${hasGen ? ' has-gen' : ''}`}>
        <svg
          viewBox="0 0 1000 500"
          className="energy-flow-live-svg"
          preserveAspectRatio="none"
          role="img"
          aria-label="Діаграма потужностей"
        >
          {edges.map((edge) => (
            <g key={edge.id}>
              <path
                d={edge.d}
                stroke={edge.color}
                strokeWidth={4}
                fill="none"
                opacity={edge.active ? 0.3 : IDLE_OPACITY}
                vectorEffect="non-scaling-stroke"
              />
              <path
                d={edge.d}
                stroke={edge.color}
                strokeWidth={4}
                fill="none"
                strokeLinecap="round"
                className={`energy-flow-live-path${
                  edge.active ? '' : ' is-idle'
                }`}
                style={{ animationDuration: `${edge.speedSec}s` }}
                data-edge={edge.id}
                data-active={edge.active ? '1' : '0'}
                vectorEffect="non-scaling-stroke"
              />
            </g>
          ))}
        </svg>
        {/* An arrow on the middle of each active edge says which way the
            energy goes; HTML, so the stretched SVG does not skew it. */}
        {edges.map((edge) => {
          const mid = edge.active ? edgeMidpoint(edge.d) : null
          if (!mid) return null
          return (
            <span
              key={`arrow-${edge.id}`}
              className="energy-flow-live-arrow"
              data-edge={edge.id}
              aria-hidden="true"
              style={{
                left: `${(mid.x / VIEW_W) * 100}%`,
                top: `${(mid.y / VIEW_H) * 100}%`,
                color: edge.color,
                transform: `translate(-50%, -50%) rotate(${arrowDegrees(mid.dx, mid.dy, stageRatio).toFixed(1)}deg)`,
              }}
            >
              <svg width="18" height="18" viewBox="0 0 14 14">
                <path d="M3 2 L12 7 L3 12 Z" fill="currentColor" />
              </svg>
            </span>
          )
        })}

        <NodeCard
          variant="pv"
          state={allocation.pvState}
          icon={
            allocation.pvState === 'generating' ? (
              <Sun size={ICON_SIZE} weight="duotone" color={COLORS.pv} />
            ) : (
              <SunDim size={ICON_SIZE} weight="duotone" color={idle} />
            )
          }
          title="СЕС"
          kw={lost ? null : allocation.pvKw}
          status={lost ? 'Немає даних' : pvStatus(allocation, commands, location ? !sunUp(new Date(now), location) : null)}
          active={allocation.pvState === 'generating'}
          debug={debug}
          registers={registers}
          metricKeys={['active_pv_power_kw']}
        />
        <NodeCard
          variant="load"
          state={allocation.loadState}
          icon={<Buildings size={ICON_SIZE} weight="duotone" color={COLORS.load} />}
          title="Споживання"
          kw={lost ? null : allocation.loadKw}
          status={lost ? 'Немає даних' : allocation.loadState === 'consuming' ? 'Споживає' : 'Очікує'}
          active={allocation.loadState === 'consuming'}
          debug={debug}
          registers={registers}
          // Load is derived from the bus balance: pv + grid + ess.
          // Surface all three input registers so an operator can
          // trace the number back to source.
          metricKeys={[
            'active_pv_power_kw',
            'grid_connected_active_power_kw',
            'active_ess_power_kw',
          ]}
        />
        <NodeCard
          variant="ess"
          state={allocation.essState}
          icon={
            allocation.essState === 'charging' ? (
              <BatteryCharging size={ICON_SIZE} weight="duotone" color={COLORS.essCharge} />
            ) : (
              <BatteryFull
                size={ICON_SIZE}
                weight="duotone"
                color={
                  allocation.essState === 'discharging'
                    ? COLORS.essDischarge
                    : idle
                }
              />
            )
          }
          title="УЗЕ"
          kw={lost ? null : allocation.essKw}
          status={lost ? 'Немає даних' : essStatus(allocation, commands)}
          active={allocation.essState !== 'idle'}
          soc={allocation.socPercent}
          socColor={
            allocation.essState === 'charging'
              ? COLORS.essCharge
              : COLORS.essDischarge
          }
          debug={debug}
          registers={registers}
          metricKeys={['active_ess_power_kw', 'soc_percent']}
        />
        <NodeCard
          variant="grid"
          state={allocation.gridState}
          icon={
            <Lightning
              size={ICON_SIZE}
              weight="duotone"
              color={
                allocation.gridState === 'importing'
                  ? COLORS.gridImport
                  : allocation.gridState === 'exporting'
                    ? COLORS.gridExport
                    : idle
              }
            />
          }
          title="Мережа"
          kw={
            lost || allocation.gridState === 'unavailable' ? null : allocation.gridKw
          }
          kwText={allocation.gridState === 'offline' ? 'Мережі немає' : undefined}
          status={
            lost
              ? 'Немає даних'
              : allocation.gridState === 'importing'
                ? 'Імпорт'
                : allocation.gridState === 'exporting'
                  ? 'Експорт'
                  : allocation.gridState === 'unavailable'
                    ? 'Немає даних'
                    : allocation.gridState === 'offline'
                      ? offgridStatus(allocation.supplyMode)
                      : 'Очікує'
          }
          active={
            allocation.gridState === 'importing' ||
            allocation.gridState === 'exporting'
          }
          debug={debug}
          registers={registers}
          metricKeys={['grid_connected_active_power_kw']}
          aside={
            gridVoltage && !lost ? (
              <span className="energy-flow-live-node-volt" title={gridVoltageTitle(gridVoltage)}>
                {formatGridVoltage(gridVoltage)}
              </span>
            ) : null
          }
        />
        {allocation.genState !== null && (
          <NodeCard
            variant="gen"
            state={allocation.genState}
            icon={
              <Engine
                size={ICON_SIZE}
                weight="duotone"
                color={allocation.genState === 'running' ? COLORS.gen : idle}
              />
            }
            title="Генератор"
            kw={allocation.genState === 'stale' ? null : allocation.genKw}
            status={genStatus(allocation.genState, allocation.genLoadingPct)}
            active={allocation.genState === 'running'}
            debug={debug}
            registers={registers}
            metricKeys={['active_gen_power_kw', 'gen_loading_pct']}
          />
        )}

        <div className={`energy-flow-live-hub${quiet ? ' is-stale' : ''}`} aria-label="Стан системи">
          <div className="energy-flow-live-hub-status">{hubStatus}</div>
          <div className="energy-flow-live-hub-balance">
            {balanceLabel.kw}
          </div>
          <div className="energy-flow-live-hub-balance-text">
            {balanceLabel.text}
          </div>
        </div>
      </div>
    </>
  )

  if (!wrapInSection) {
    return (
      <div
        className={`energy-flow-live-card${isCompact ? ' is-compact' : ''}`}
        aria-label="Перетік потужності в реальному часі"
      >
        {body}
      </div>
    )
  }

  return (
    <section
      className={`chart-card energy-flow-live-card${
        isCompact ? ' is-compact' : ''
      }`}
      aria-label="Перетік потужності в реальному часі"
    >
      {body}
    </section>
  )
}

// describeBalance returns short, single-line labels so the hub
// box keeps a constant height regardless of state — long phrases
// like "обмін з мережею відсутній" used to wrap into 4 lines and
// jolt the surrounding bezier paths each render.
function describeBalance(a: LiveAllocation): { kw: string; text: string } {
  if (a.status === 'no_data') return { kw: '--', text: 'без даних' }
  // Without the grid the hub says what feeds the site (handoff §5.1).
  switch (a.supplyMode) {
    case 'generator':
      return { kw: `${formatChartNumber(a.genKw)} kW`, text: 'Від генератора' }
    case 'island':
      // The battery forms the island while СЕС may still cover the load
      // and charge it, so the hub gives the load it keeps up.
      return { kw: `${formatChartNumber(a.loadKw)} kW`, text: 'Острів: живлення від УЗЕ' }
    case 'blackout':
      return { kw: '—', text: 'Без живлення' }
  }
  if (a.gridState === 'unavailable') {
    return { kw: '—', text: a.supplyMode === 'unknown' ? 'Стан генератора невідомий' : 'мережа недоступна' }
  }
  if (a.supplyMode === 'unknown') {
    const net = a.netExportKw
    const kw =
      net > 0.05 ? `+${formatChartNumber(net)} kW` : net < -0.05 ? `−${formatChartNumber(Math.abs(net))} kW` : '0 kW'
    return { kw, text: 'Стан генератора невідомий' }
  }
  if (a.netExportKw > 0.05) {
    return {
      kw: `+${formatChartNumber(a.netExportKw)} kW`,
      text: 'експорт',
    }
  }
  if (a.netExportKw < -0.05) {
    return {
      kw: `−${formatChartNumber(Math.abs(a.netExportKw))} kW`,
      text: 'імпорт',
    }
  }
  return { kw: '0 kW', text: 'без обміну' }
}

// offgridStatus is the grid node's status line while the site runs
// without the grid.
function offgridStatus(mode: SupplyMode | null): string {
  switch (mode) {
    case 'generator':
      return 'Живлення від генератора'
    case 'island':
      return 'Живлення від УЗЕ'
    default:
      return 'Без живлення'
  }
}

function genStatus(state: LiveGenState, loadingPct: number | null): string {
  switch (state) {
    case 'running':
      return loadingPct !== null && Number.isFinite(loadingPct)
        ? `Працює · ${Math.round(loadingPct)}%`
        : 'Працює'
    case 'idle':
      return 'Очікує'
    default:
      return 'Немає даних'
  }
}

type NodeCardProps = {
  variant: EdgeId
  // state drives the data-state attribute so CSS can paint a
  // tinted background per active mode (PV generating, ESS
  // charging vs discharging, grid importing vs exporting). Idle
  // states fall through to the neutral surface.
  state: LivePvState | LiveLoadState | LiveEssState | LiveGridState | LiveGenState
  icon: React.ReactNode
  title: string
  kw: number | null
  // kwText replaces the kW reading with a word (the grid without the grid).
  kwText?: string
  status: string
  active: boolean
  soc?: number | null
  socColor?: string
  debug?: boolean
  registers?: Record<string, RegisterMeta> | null
  // metricKeys lists the underlying Modbus register keys whose
  // address(es) annotate the node title in debug mode. Multiple
  // keys (e.g. ESS power + SOC) render as one comma-separated
  // suffix. Pass [] for nodes whose value is fully derived (the
  // Load node falls back to bus-balance math, not a single
  // register).
  metricKeys?: string[]
  // aside sits at the end of the status line (the grid voltage).
  aside?: React.ReactNode
}

function NodeCard({
  variant,
  state,
  icon,
  title,
  kw,
  kwText,
  status,
  active,
  soc,
  socColor,
  debug,
  registers,
  metricKeys,
  aside,
}: NodeCardProps) {
  const kwLabel = kwText ?? formatKw(kw)
  return (
    <div
      className={`energy-flow-live-node energy-flow-live-node--${variant}${
        active ? '' : ' is-idle'
      }`}
      data-state={state}
      role="group"
      aria-label={`${title}: ${kwLabel} (${status})`}
    >
      <div className="energy-flow-live-node-head">
        <span className="energy-flow-live-node-icon">{icon}</span>
        <h3>
          {title}
          {metricKeys && metricKeys.length > 0 && (
            <ModbusAddr
              debug={!!debug}
              registers={registers ?? null}
              keys={metricKeys}
            />
          )}
        </h3>
      </div>
      <strong className="energy-flow-live-node-kw">{kwLabel}</strong>
      {aside ? (
        <div className="energy-flow-live-node-foot">
          <span className="energy-flow-live-node-status">{status}</span>
          {aside}
        </div>
      ) : (
        <span className="energy-flow-live-node-status">{status}</span>
      )}
      {typeof soc === 'number' && Number.isFinite(soc) && (
        <div className="energy-flow-live-soc" aria-label={`SOC ${soc.toFixed(0)}%`}>
          <span className="energy-flow-live-soc-label">SOC {soc.toFixed(0)}%</span>
          <div className="energy-flow-live-soc-track">
            <span
              className="energy-flow-live-soc-fill"
              style={{
                width: `${Math.max(0, Math.min(100, soc))}%`,
                background: socColor ?? COLORS.essDischarge,
              }}
            />
          </div>
        </div>
      )}
    </div>
  )
}

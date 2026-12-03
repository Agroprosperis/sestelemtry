// EnergyPanel is the block's «Енергія зараз» (ems_offgrid_block_ui.md §6):
// our sources on the left — the sun, the generator, the battery — the
// load over the grid on the right, a short bus between. The generator's
// and each incomer's breaker is drawn, an open knife clear of its
// contact; arrows say which way the power goes, the active paths bold.
// The same data and words as «Система» (ems_offgrid_advice.md §10.7).

import type { EdgeSupply } from '../control/controlClient'
import type { LiveAllocation } from '../dashboard/transforms/liveAllocation'
import { essStatus, pvStatus, sunUp, type FlowCommands, type Location } from '../dashboard/transforms/nodeStatus'
import { clock } from './offgridText'

// ACTIVE: a flow under it is drawn idle.
const ACTIVE_KW = 0.5

const W = 360
const BUS = 184
const LEFT_W = 152
const RIGHT_X = 218
// Ports on either side of the bus never face each other (§6: ≥ 16 px),
// or «мережа заряджає УЗЕ» is read.
const PORT = { pv: 28, gen: 94, ess: 179, load: 44, in1: 150, in2: 196, in: 172 }
const H = 216

type Props = {
  allocation: LiveAllocation
  commands?: FlowCommands
  location: Location | null
  sp?: EdgeSupply
  // essWarn: the battery waits for a person (stopped by a check).
  essWarn?: boolean
  // incomers: the site's grid incomers, 1 or 2; absent = as the inputs show.
  incomers?: number
  timeZone: string
  now: Date
}

const kwText = (v: number) => Math.round(Math.abs(v)).toLocaleString('uk-UA') + '\u00a0кВт'

// Breaker is a knife on a feeder from x1 to x2 at y: closed on its
// contact, open lifted 30° so its tip stays ≈ 9 px off it.
function Breaker({ x1, x2, y, on }: { x1: number; x2: number; y: number; on: boolean }) {
  const len = x2 - x1
  const tip = on ? { x: x2, y } : { x: x1 + len * Math.cos(Math.PI / 6), y: y - len * Math.sin(Math.PI / 6) }
  return (
    <g className={'d-ep-breaker' + (on ? ' on' : ' off')}>
      <line x1={x1} y1={y} x2={tip.x} y2={tip.y} />
      <circle cx={x1} cy={y} r={2.2} />
      <line className="d-ep-contact" x1={x2} y1={y - 4} x2={x2} y2={y + 4} />
    </g>
  )
}

// Arrow points the way the power goes, dir 1 rightwards, −1 leftwards.
function Arrow({ x, y, dir }: { x: number; y: number; dir: 1 | -1 }) {
  return <polygon className="d-ep-arrow" points={`${x},${y} ${x - 7 * dir},${y - 4.5} ${x - 7 * dir},${y + 4.5}`} />
}

type Node = { y: number; h: number; title: string; state?: string; kw?: string; lines: { text: string; cls?: string }[] }

function Box({ x, w, n }: { x: number; w: number; n: Node }) {
  return (
    <g>
      <rect className="d-ep-node" x={x} y={n.y} width={w} height={n.h} rx={6} />
      <text className="d-ep-name" x={x + 8} y={n.y + 16}>
        {n.title}
        {n.state && <tspan className="d-ep-state"> · {n.state}</tspan>}
      </text>
      {n.kw && (
        <text className="d-ep-kw" x={x + w - 8} y={n.y + 16} textAnchor="end">
          {n.kw}
        </text>
      )}
      {n.lines.map((l, k) => (
        <text key={k} className={'d-ep-state' + (l.cls ? ' ' + l.cls : '')} x={x + 8} y={n.y + 31 + k * 15}>
          {l.text}
        </text>
      ))}
    </g>
  )
}

// one is a node that does not work: a single line «назва · стан» (§6).
const one = (port: number, title: string, state: string): Node => ({ y: port - 13, h: 26, title, state, lines: [] })

export function EnergyPanel({ allocation: a, commands, location, sp, essWarn, incomers: count, timeZone, now }: Props) {
  const night = location ? !sunUp(now, location) : null
  const inputs = sp?.inputs
  const two = count !== undefined ? count === 2 : !!inputs && 't2' in inputs
  const incomers = inputs ? (two ? [{ name: 'ввід 1', y: PORT.in1, on: !!inputs.t1 }, { name: 'ввід 2', y: PORT.in2, on: !!inputs.t2 }] : [{ name: 'ввід', y: PORT.in, on: !!inputs.t1 }]) : []
  const genOn = a.genState === 'running' && a.genKw > ACTIVE_KW
  const genBreaker = inputs && 'gen' in inputs ? !!inputs.gen : undefined
  const pvOn = a.pvKw > ACTIVE_KW
  const essMoving = a.essKw > ACTIVE_KW && a.essState !== 'idle'
  const charging = a.essState === 'charging'
  const loadOn = a.loadKw > ACTIVE_KW
  const gridOff = a.gridState === 'offline' || (sp !== undefined && sp.mode !== 'grid' && sp.mode !== 'unknown')
  const importing = !gridOff && a.gridState === 'importing' && a.gridKw > ACTIVE_KW
  const exporting = !gridOff && a.gridState === 'exporting' && a.gridKw > ACTIVE_KW
  const floor = sp?.soc_floor_pct
  const pvState = pvStatus(a, commands, night)
  const essState = essStatus(a, commands)

  const pv: Node = pvOn ? { y: 4, h: 48, title: 'СЕС', kw: kwText(a.pvKw), lines: [{ text: pvState }] } : one(PORT.pv, 'СЕС', pvState)
  const gen: Node | undefined =
    a.genState === null && genBreaker === undefined
      ? undefined
      : genOn
        ? { y: 70, h: 48, title: 'Генератор', kw: kwText(a.genKw), lines: [{ text: 'Працює' }] }
        : one(PORT.gen, 'Генератор', 'Не працює')
  const ess: Node = {
    y: 150,
    h: 58,
    title: 'УЗЕ',
    kw: essMoving ? kwText(a.essKw) : undefined,
    lines: [
      { text: essState, cls: essWarn ? 'warn' : undefined },
      { text: (a.socPercent !== null ? 'заряд ' + Math.round(a.socPercent) + '\u00a0%' : 'заряд —') + (floor !== undefined ? ' · межа ' + floor + '\u00a0%' : ''), cls: floor !== undefined && floor <= 5 ? 'err' : undefined },
    ],
  }
  // The load's figure under its name: the right column is too narrow for both.
  const load: Node = loadOn ? { y: PORT.load - 20, h: 40, title: 'Споживання', lines: [{ text: kwText(a.loadKw), cls: 'kw' }] } : one(PORT.load, 'Споживання', 'немає')
  const gridState = gridOff ? 'Мережі немає' : importing ? 'Імпорт ' + kwText(a.gridKw) : exporting ? 'Експорт ' + kwText(a.gridKw) : 'обміну немає'
  const grid: Node = { y: 96, h: H - 100, title: 'Мережа', lines: [{ text: gridState }] }

  const alt = [
    'УЗЕ: ' + essState.toLowerCase() + (essMoving ? '; ' + (charging ? 'заряд ' : 'розряд ') + kwText(a.essKw) : '') + '; ' + ess.lines[1].text + '.',
    'Споживання ' + kwText(a.loadKw) + '.',
    'СЕС: ' + pvState.toLowerCase() + (pvOn ? ', ' + kwText(a.pvKw) : '') + '.',
    gen
      ? (genOn ? 'Генератор працює, ' + kwText(a.genKw) : 'Генератор не працює') +
        (genBreaker !== undefined ? ', вимикач генератора ' + (genBreaker ? 'увімкнено' : 'вимкнено') : '') +
        '.'
      : '',
    gridState + (incomers.length > 0 ? '; ' + incomers.map((i) => i.name + ' ' + (i.on ? 'увімкнено' : 'вимкнено')).join(', ') : '') + '.',
  ]
    .filter(Boolean)
    .join(' ')

  const ports = [PORT.pv, PORT.load, PORT.ess, ...(gen ? [PORT.gen] : []), ...incomers.map((i) => i.y)]
  return (
    <figure className="d-ep">
      <figcaption className="d-small d-ep-head">Енергія зараз · {clock(now.toISOString(), timeZone)}</figcaption>
      <svg viewBox={`0 0 ${W} ${H}`} width="100%" aria-hidden="true" preserveAspectRatio="xMidYMin meet">
        <line className="d-ep-bus" x1={BUS} y1={Math.min(...ports)} x2={BUS} y2={Math.max(...ports)} />

        <line className={'d-ep-line' + (pvOn ? ' on' : '')} x1={LEFT_W} y1={PORT.pv} x2={BUS} y2={PORT.pv} />
        {pvOn && <Arrow x={BUS - 3} y={PORT.pv} dir={1} />}
        <Box x={0} w={LEFT_W} n={pv} />

        {gen && (
          <>
            <line className={'d-ep-line' + (genOn ? ' on' : '')} x1={LEFT_W} y1={PORT.gen} x2={LEFT_W + 6} y2={PORT.gen} />
            <line className={'d-ep-line' + (genOn && genBreaker !== false ? ' on' : '')} x1={LEFT_W + 26} y1={PORT.gen} x2={BUS} y2={PORT.gen} />
            {genBreaker !== undefined ? (
              <Breaker x1={LEFT_W + 6} x2={LEFT_W + 26} y={PORT.gen} on={genBreaker} />
            ) : (
              <line className={'d-ep-line' + (genOn ? ' on' : '')} x1={LEFT_W + 6} y1={PORT.gen} x2={LEFT_W + 26} y2={PORT.gen} />
            )}
            {genOn && genBreaker !== false && <Arrow x={BUS - 3} y={PORT.gen} dir={1} />}
            <Box x={0} w={LEFT_W} n={gen} />
            {genOn && sp?.gen_load_pct !== undefined && (
              <text className="d-ep-state" x={8} y={131}>
                <tspan>
                  {sp.gen_load_pct}&nbsp;% · мінімум {sp.gen_min_pct}&nbsp;%
                </tspan>
                <tspan x={8} dy={13}>
                  найдешевше {sp.gen_best_pct[0]}–{sp.gen_best_pct[1]}&nbsp;%
                </tspan>
              </text>
            )}
          </>
        )}

        <line className={'d-ep-line' + (essMoving ? ' on' : '')} x1={LEFT_W} y1={PORT.ess} x2={BUS} y2={PORT.ess} />
        {essMoving && (charging ? <Arrow x={LEFT_W + 3} y={PORT.ess} dir={-1} /> : <Arrow x={BUS - 3} y={PORT.ess} dir={1} />)}
        <Box x={0} w={LEFT_W} n={ess} />

        <line className={'d-ep-line' + (loadOn ? ' on' : '')} x1={BUS} y1={PORT.load} x2={RIGHT_X} y2={PORT.load} />
        {loadOn && <Arrow x={RIGHT_X - 3} y={PORT.load} dir={1} />}
        <Box x={RIGHT_X} w={W - RIGHT_X} n={load} />

        <Box x={RIGHT_X} w={W - RIGHT_X} n={grid} />
        {incomers.map((i) => {
          const flows = i.on && (importing || exporting)
          return (
            <g key={i.name}>
              <line className={'d-ep-line' + (flows ? ' on' : '')} x1={BUS} y1={i.y} x2={BUS + 8} y2={i.y} />
              <Breaker x1={BUS + 8} x2={BUS + 26} y={i.y} on={i.on} />
              <line className={'d-ep-line' + (flows ? ' on' : '')} x1={BUS + 26} y1={i.y} x2={RIGHT_X} y2={i.y} />
              {flows && (importing ? <Arrow x={BUS + 3} y={i.y} dir={-1} /> : <Arrow x={RIGHT_X - 3} y={i.y} dir={1} />)}
              <text className="d-ep-state" x={RIGHT_X + 10} y={i.y + 4}>
                {i.name}
              </text>
            </g>
          )
        })}
      </svg>
      <span className="d-sr">{alt}</span>
    </figure>
  )
}

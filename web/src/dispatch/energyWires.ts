// The wires of «Енергія зараз» (ems_offgrid_block_ui.md §6), the
// mockup v7.4's drawScheme: from the ports measured on the tiles, the
// bus, the feeders, the knives and the arrows as SVG markup, and the
// paths the energy takes now for its motion.

export type Flow = 'to' | 'from'
// unknown: no Encombi data and no IoT2050 inputs (§13.1 п.30) — it stands
// like an open one, its blade dashed.
// dashU: the dashes of an unknown blade, fitted to its visible length.
function dashU(F: { L: number; PIN: number }): string {
  const vis = F.L - F.PIN - 0.875
  const g = F.L >= 14 ? 2.5 : 2
  return Math.round(((vis - g) / 2) * 100) / 100 + ' ' + g
}

export type Brk = 'open' | 'closed' | 'unknown'

// Per form: arrowhead AH × AW; the knife with its fixed contact C0 from
// the node, blade L, contact bar ±BAR, an open blade lifted ANG degrees
// so its free end clears its bar by 2 px or more, pivot PIN; bus BW, a
// live path LW, a tap dot JR, a gap OFF before an outgoing arrow; VSH
// how much nearer the bus the inputs' switches stand while voltage is
// back on an open input (v7.5), so its live feeder reads as a line.
export type Form = { AH: number; AW: number; L: number; C0: number; BAR: number; ANG: number; PIN: number; BW: number; LW: number; JR: number; OFF: number; VSH: number }
export const FORM: Record<'roomy' | 'compact' | 'narrow', Form> = {
  roomy: { AH: 11, AW: 10, L: 16, C0: 4, BAR: 6, ANG: 38, PIN: 3, BW: 5, LW: 3, JR: 3.5, OFF: 6, VSH: 8 },
  compact: { AH: 10, AW: 9, L: 16, C0: 3, BAR: 6, ANG: 38, PIN: 3, BW: 5, LW: 3, JR: 3.5, OFF: 5, VSH: 7 },
  narrow: { AH: 8.5, AW: 8, L: 12, C0: 2, BAR: 6, ANG: 52, PIN: 2.5, BW: 4, LW: 3, JR: 3, OFF: 2, VSH: 6 },
}
// A right-hand port keeps this far from any left-hand one, so an idle
// stub never lines up with a live feeder across the bus.
const SEP = 16

// Port is one feeder's end at its node: x on the node's bus side, y the
// height it leaves at, kw what goes through it; a grid input's stays at
// its line (fixed).
export type Port = {
  k: string
  side: 'l' | 'r'
  flow: Flow | 'off'
  kw?: number
  brk: Brk | ''
  // v: a grid input with voltage on its relay (РН1, РН2).
  v?: boolean
  top: number
  bot: number
  y: number
  x: number
  lines?: number[] | null
  fixed?: boolean
}

// FlowPath is one stretch the energy runs along now, drawn the way it goes.
export type FlowPath = { k: string; kw: number; d: string; len: number; src?: boolean; bus?: boolean; y?: number; y0?: number; y1?: number; off?: number }

export const q = (v: number) => Math.round(v * 4) / 4
const ln = (x1: number, y1: number, x2: number, y2: number, cls: string, k: string, part: string, extra = '') =>
  `<line class="${cls}" data-k="${k}" data-part="${part}"${extra} x1="${q(x1)}" y1="${q(y1)}" x2="${q(x2)}" y2="${q(y2)}"/>`
// head: an arrowhead with its tip at x, pointing dir (+1 right, −1 left).
const head = (x: number, y: number, dir: number, F: Form, k: string) => {
  const b = x - dir * F.AH
  return `<path class="en-ah" data-k="${k}" data-part="arrow" d="M${q(x)} ${q(y)}L${q(b)} ${q(y - F.AW / 2)}L${q(b)} ${q(y + F.AW / 2)}Z"/>`
}

export const busX = (N: Port[]) => {
  const Ls = N.filter((n) => n.side === 'l')
  const Rs = N.filter((n) => n.side === 'r')
  return (Math.max(...Ls.map((n) => n.x)) + Math.min(...Rs.map((n) => n.x))) / 2
}

// place sets every port's height (the mockup's rules, v7.4).
function place(N: Port[]) {
  const Ls = N.filter((n) => n.side === 'l')
  const Rs = N.filter((n) => n.side === 'r')
  const src = N.filter((n) => n.flow === 'to')
  const span = (n: Port): [number, number] => {
    const m = Math.min(7, (n.bot - n.top) / 2 - 3)
    return [n.top + m, n.bot - m]
  }
  const clear = (y: number, list: { y: number }[]) => Math.min(SEP, ...list.map((p) => Math.abs(p.y - y)))
  // One source on the left feeding the load alone and the load share a
  // height: the source's port slides to meet the load straight across.
  let met: Port | null = null
  const takers = N.filter((n) => n.flow === 'from')
  const s1 = src.length === 1 && src[0].side === 'l' && takers.length === 1 ? src[0] : null
  const ld = s1 && takers[0].k === 'load' ? takers[0] : null
  if (s1 && ld) {
    const [a0, a1] = span(s1)
    const [b0, b1] = span(ld)
    const lo = Math.max(a0, b0)
    const hi = Math.min(a1, b1)
    if (lo <= hi) {
      s1.y = Math.min(Math.max(s1.y, lo), hi)
      met = s1
    }
  }
  // The inputs stay at their lines: every left port keeps SEP clear of
  // them, a tile sliding within itself, a text row to another line.
  const fixed = Rs.filter((n) => n.fixed)
  const load = Rs.find((n) => !n.fixed)
  const free = Ls.filter((n) => n !== met)
  const cands = (n: Port) => {
    if (n.lines && n.lines.length > 0) return n.lines
    const [lo, hi] = span(n)
    const c: number[] = []
    for (let y = lo; y <= hi + 0.01; y += 0.5) c.push(y)
    return c
  }
  const fit = (n: Port, R: { y: number }[], y0: number): [number, number] => {
    let best = y0
    let score = clear(y0, R)
    for (const y of cands(n)) {
      const s = clear(y, R)
      if (s > score + 0.01 || (Math.abs(s - score) <= 0.01 && Math.abs(y - y0) < Math.abs(best - y0) - 0.01)) {
        best = y
        score = s
      }
    }
    return [best, score]
  }
  if (fixed.length > 0) free.forEach((n) => (n.y = fit(n, fixed, n.y)[0]))
  // The load: across from the one source it shares a height with;
  // otherwise as far from the left ports as its span lets (up to SEP),
  // and where none is, the left ports make room.
  if (load && met) {
    load.y = met.y
    if (free.length > 0) free.forEach((n) => (n.y = fit(n, [...fixed, load], n.y)[0]))
  } else if (load) {
    const [lo, hi] = span(load)
    const c = load.y
    const gap = (y: number) => clear(y, Ls)
    let best = c
    let score = gap(c)
    for (let y = hi; y >= lo - 0.01; y -= 0.5) {
      const g = gap(y)
      if (g > score + 0.01 || (Math.abs(g - score) <= 0.01 && Math.abs(y - c) < Math.abs(best - c) - 0.01)) {
        best = y
        score = g
      }
    }
    load.y = best
    if (score < SEP - 0.01 && free.length > 0) {
      const y0 = free.map((n) => n.y)
      let top: { s: number; cost: number; y: number; ys: number[] } | null = null
      for (let y = hi; y >= lo - 0.01; y -= 0.5) {
        const R = [...fixed, { y }]
        let s = SEP
        let cost = Math.abs(y - c)
        const ys = free.map((n, i) => {
          const [yy, ss] = fit(n, R, y0[i])
          s = Math.min(s, ss)
          cost += Math.abs(yy - y0[i])
          return yy
        })
        if (!top || s > top.s + 0.01 || (Math.abs(s - top.s) <= 0.01 && cost < top.cost - 0.01)) top = { s, cost, y, ys }
      }
      if (top && top.s > score + 0.01) {
        load.y = top.y
        free.forEach((n, i) => (n.y = top.ys[i]))
      }
    }
  }
}

// wires places the ports and draws the scheme between them: the SVG's
// markup, back to front, with an empty group for the motion's beads.
export function wires(N: Port[], F: Form): string {
  const Ls = N.filter((n) => n.side === 'l')
  const Rs = N.filter((n) => n.side === 'r')
  if (Ls.length === 0 || Rs.length === 0) return ''
  place(N)
  const bx = busX(N)
  const ys = N.map((n) => n.y)
  const act = N.filter((n) => n.flow !== 'off').map((n) => n.y)
  // Voltage back on an open input while every input is open (§7.5).
  const GI = N.filter((n) => n.k.startsWith('grid'))
  const GV = GI.some((n) => n.v) && GI.every((n) => n.brk === 'open' && n.flow === 'off')
  const base: string[] = []
  const idle: string[] = []
  const live: string[] = []
  const tops: string[] = []
  const taps = new Set<number>()
  const dot = (k: string, y: number) => {
    const key = Math.round(y)
    if (taps.has(key)) return
    taps.add(key)
    tops.push(`<circle class="en-dot" data-k="${k}" data-part="dot" cx="${q(bx)}" cy="${q(y)}" r="${F.JR}"/>`)
  }
  base.push(ln(bx, Math.min(...ys) - 1, bx, Math.max(...ys) + 1, 'en-bb', 'bus', 'bus', ` stroke-width="${F.BW}"`))
  if (act.length > 1 && Math.max(...act) - Math.min(...act) > 0.5)
    live.push(ln(bx, Math.min(...act), bx, Math.max(...act), 'en-lit', 'bus', 'lit', ` stroke-width="${F.LW}"`))
  for (const n of N) {
    const d = n.side === 'l' ? 1 : -1 // from the node toward the bus
    const x0 = n.x
    const xb = bx - (d * F.BW) / 2
    const y = n.y
    const on = n.flow !== 'off'
    const k = n.k
    const W = on ? 'en-w is-on' : 'en-w'
    if (n.brk) {
      // The knife: the fixed contact on the node's side, the blade hinged
      // near the bus; open, swung up clear of its contact.
      const xc = x0 + d * (F.C0 + (GV && k.startsWith('grid') ? F.VSH : 0))
      const xp = xc + d * F.L
      const unk = n.brk === 'unknown'
      const open = n.brk === 'open' || unk
      const a = open ? (F.ANG * Math.PI) / 180 : 0
      const tx = xp - d * F.L * Math.cos(a)
      const ty = y - F.L * Math.sin(a)
      const K = on && !unk ? 'en-k is-on' : 'en-k'
      // The feeder to the fixed contact of an input under voltage, and the
      // contact, are drawn live; the blade and on to the bus stay idle.
      const V = GV && !on && !!n.v && open
      ;(on || V ? live : idle).push(ln(x0, y, xc, y, V ? 'en-w is-v' : W, k, 'feeder', V ? ' data-v="1"' : ''))
      const end = on && n.flow === 'to' ? xb - d * (F.AH - 0.5) : xb
      ;(on ? live : idle).push(ln(xp, y, end, y, W, k, 'feeder'))
      tops.push(
        ln(xc, y - F.BAR, xc, y + F.BAR, V ? 'en-k is-v' : K, k, 'bar', V ? ' data-v="1"' : ''),
        unk
          ? ln(tx, ty, xp, y, K + ' en-blade is-u', k, 'blade', ` data-state="unknown" stroke-dasharray="${dashU(F)}"`)
          : ln(xp, y, tx, ty, K + ' en-blade', k, 'blade', ` data-state="${n.brk}"`),
        `<circle class="en-pin${on && !unk ? ' is-on' : ''}" data-k="${k}" data-part="pivot" cx="${q(xp)}" cy="${q(y)}" r="${F.PIN}"/>`,
      )
      if (on && n.flow === 'to') tops.push(head(xb, y, d, F, k))
      // An input on export carries its arrow too, turned round.
      if (on && n.flow === 'from') tops.push(head(xb - d * F.AH, y, -d, F, k))
      if (on) dot(k, y)
      continue
    }
    if (!on) {
      idle.push(ln(x0, y, xb, y, W, k, 'feeder'))
      continue
    }
    if (n.flow === 'to') {
      live.push(ln(x0, y, xb - d * (F.AH - 0.5), y, W, k, 'feeder'))
      tops.push(head(xb, y, d, F, k))
    } else {
      const bs = xb - d * F.OFF
      const tip = bs - d * F.AH
      live.push(ln(xb, y, bs, y, W, k, 'feeder'), ln(tip + d * 0.5, y, x0, y, W, k, 'feeder'))
      tops.push(head(tip, y, -d, F, k))
    }
    dot(k, y)
  }
  return base.join('') + idle.join('') + live.join('') + '<g class="en-flow"></g>' + tops.join('')
}

// flowPaths are the stretches the energy runs along (§6 «Рух енергії»):
// a source's feeder from its tile to the bus centre, a load's from the
// bus centre to its tile, a bead R + 1 px clear of a tile; the bus
// between two neighbouring live ports carries what the ports above put
// in — down if positive, up if negative. Nothing below 0,5 кВт. The ports
// as wires placed them.
export function flowPaths(N: Port[], R: number): FlowPath[] {
  if (N.filter((n) => n.side === 'l').length === 0 || N.filter((n) => n.side === 'r').length === 0) return []
  const bx = busX(N)
  const fl: FlowPath[] = []
  for (const n of N) {
    const kw = n.kw ?? 0
    if (n.flow === 'off' || !(kw >= 0.5)) continue
    const d = n.side === 'l' ? 1 : -1
    const a = n.x + d * (R + 1)
    const y = n.y
    const [s, e] = n.flow === 'to' ? [a, bx] : [bx, a]
    if (Math.abs(e - s) > 2 * R) fl.push({ k: n.k, kw, src: n.flow === 'to', y, len: Math.abs(e - s), d: `M${q(s)} ${q(y)}H${q(e)}` })
  }
  const P = N.filter((n) => n.flow !== 'off' && (n.kw ?? 0) >= 0.5).sort((a, b) => a.y - b.y)
  let sum = 0
  for (let i = 0; i < P.length - 1; i++) {
    sum += P[i].flow === 'to' ? (P[i].kw ?? 0) : -(P[i].kw ?? 0)
    const y1 = P[i].y
    const y2 = P[i + 1].y
    const down = sum > 0
    if (y2 - y1 < 2 * R || Math.abs(sum) < 0.5) continue
    fl.push({
      k: `bus:${P[i].k}-${P[i + 1].k}`,
      kw: Math.round(Math.abs(sum) * 10) / 10,
      bus: true,
      y0: down ? y1 : y2,
      y1: down ? y2 : y1,
      len: y2 - y1,
      d: `M${q(bx)} ${q(down ? y1 : y2)}V${q(down ? y2 : y1)}`,
    })
  }
  return fl
}

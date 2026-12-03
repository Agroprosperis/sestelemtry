// The wires of «Енергія зараз» (ems_offgrid_block_ui.md §6), the
// mockup's drawScheme: from the ports measured on the tiles, the bus,
// the feeders, the knives and the arrows as SVG markup.

export type Flow = 'to' | 'from'
export type Brk = 'open' | 'closed'

// Per form: arrowhead AH × AW; the knife with its fixed contact C0 from
// the node, blade L, contact bar ±BAR, an open blade lifted ANG degrees
// so its free end clears its bar by 2 px or more, pivot PIN; bus BW, a
// live path LW, a tap dot JR, a gap OFF before an outgoing arrow.
export type Form = { AH: number; AW: number; L: number; C0: number; BAR: number; ANG: number; PIN: number; BW: number; LW: number; JR: number; OFF: number }
export const FORM: Record<'roomy' | 'compact' | 'narrow', Form> = {
  roomy: { AH: 11, AW: 10, L: 16, C0: 4, BAR: 6, ANG: 38, PIN: 3, BW: 5, LW: 3, JR: 3.5, OFF: 6 },
  compact: { AH: 10, AW: 9, L: 16, C0: 3, BAR: 6, ANG: 38, PIN: 3, BW: 5, LW: 3, JR: 3.5, OFF: 5 },
  narrow: { AH: 8.5, AW: 8, L: 12, C0: 2, BAR: 6, ANG: 52, PIN: 2.5, BW: 4, LW: 3, JR: 3, OFF: 2 },
}
// A right-hand port keeps this far from any left-hand one, so an idle
// stub never lines up with a live feeder across the bus.
const SEP = 16

// Port is one feeder's end at its node: x on the node's bus side, y the
// height it leaves at; a grid input's stays at its line (fixed).
export type Port = {
  k: string
  side: 'l' | 'r'
  flow: Flow | 'off'
  brk: Brk | ''
  top: number
  bot: number
  y: number
  x: number
  lines?: number[] | null
  fixed?: boolean
}

const q = (v: number) => Math.round(v * 4) / 4
const ln = (x1: number, y1: number, x2: number, y2: number, cls: string, k: string, part: string, extra = '') =>
  `<line class="${cls}" data-k="${k}" data-part="${part}"${extra} x1="${q(x1)}" y1="${q(y1)}" x2="${q(x2)}" y2="${q(y2)}"/>`
// head: an arrowhead with its tip at x, pointing dir (+1 right, −1 left).
const head = (x: number, y: number, dir: number, F: Form, k: string) => {
  const b = x - dir * F.AH
  return `<path class="en-ah" data-k="${k}" data-part="arrow" d="M${q(x)} ${q(y)}L${q(b)} ${q(y - F.AW / 2)}L${q(b)} ${q(y + F.AW / 2)}Z"/>`
}

// wires draws the scheme between the measured ports (the mockup's
// drawScheme): the SVG's markup, back to front.
export function wires(N: Port[], F: Form): string {
  const Ls = N.filter((n) => n.side === 'l')
  const Rs = N.filter((n) => n.side === 'r')
  if (Ls.length === 0 || Rs.length === 0) return ''
  const bx = (Math.max(...Ls.map((n) => n.x)) + Math.min(...Rs.map((n) => n.x))) / 2
  const src = N.filter((n) => n.flow === 'to')
  const span = (n: Port): [number, number] => {
    const m = Math.min(7, (n.bot - n.top) / 2 - 3)
    return [n.top + m, n.bot - m]
  }
  const clear = (y: number, list: Port[]) => Math.min(SEP, ...list.map((p) => Math.abs(p.y - y)))
  // One source on the left and the load share a height: the source's
  // port slides within its tile to meet the load straight across.
  let met: Port | null = null
  const s1 = src.length === 1 && src[0].side === 'l' ? src[0] : null
  const ld = N.find((n) => n.k === 'load' && n.flow === 'from')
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
  if (fixed.length > 0)
    for (const n of Ls) {
      if (n === met) continue
      let cand = n.lines && n.lines.length > 0 ? n.lines : null
      if (!cand) {
        const [lo, hi] = span(n)
        cand = []
        for (let y = lo; y <= hi + 0.01; y += 0.5) cand.push(y)
      }
      let best = n.y
      let score = clear(n.y, fixed)
      for (const y of cand) {
        const s = clear(y, fixed)
        if (s > score + 0.01 || (Math.abs(s - score) <= 0.01 && Math.abs(y - n.y) < Math.abs(best - n.y) - 0.01)) {
          best = y
          score = s
        }
      }
      n.y = best
    }
  // The load: across from the one source it shares a height with;
  // otherwise as far from the left ports as its span lets (up to SEP).
  const load = N.find((m) => m.k === 'load')
  for (const n of Rs) {
    if (n.fixed) continue
    if (n === load && met) {
      n.y = met.y
      continue
    }
    const [lo, hi] = span(n)
    const c = n.y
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
    n.y = best
  }
  const ys = N.map((n) => n.y)
  const act = N.filter((n) => n.flow !== 'off').map((n) => n.y)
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
      const xc = x0 + d * F.C0
      const xp = xc + d * F.L
      const open = n.brk === 'open'
      const a = open ? (F.ANG * Math.PI) / 180 : 0
      const tx = xp - d * F.L * Math.cos(a)
      const ty = y - F.L * Math.sin(a)
      const K = on ? 'en-k is-on' : 'en-k'
      ;(on ? live : idle).push(ln(x0, y, xc, y, W, k, 'feeder'))
      const end = on && n.flow === 'to' ? xb - d * (F.AH - 0.5) : xb
      ;(on ? live : idle).push(ln(xp, y, end, y, W, k, 'feeder'))
      tops.push(
        ln(xc, y - F.BAR, xc, y + F.BAR, K, k, 'bar'),
        ln(xp, y, tx, ty, K + ' en-blade', k, 'blade', ` data-state="${n.brk}"`),
        `<circle class="en-pin${on ? ' is-on' : ''}" data-k="${k}" data-part="pivot" cx="${q(xp)}" cy="${q(y)}" r="${F.PIN}"/>`,
      )
      if (on && n.flow === 'to') tops.push(head(xb, y, d, F, k))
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
  return base.join('') + idle.join('') + live.join('') + tops.join('')
}

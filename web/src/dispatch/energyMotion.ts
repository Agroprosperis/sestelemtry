// Energy in motion on «Енергія зараз» (ems_offgrid_block_ui.md §6 «Рух
// енергії», the mockup v7.4): beads run over every live path the way the
// energy goes, faster with more power. A redraw never makes them jump:
// each path keeps its phase, only the speed changes, smoothly. Only a
// scheme on screen moves; the user's «Рух на схемі» and the system's
// «reduce motion» stop it.

import { useSyncExternalStore } from 'react'
import type { FlowPath } from './energyWires'

// Speed by the power's logarithm: 12 px/s at 1 кВт, 48 px/s at 1 000 кВт
// and more; a bead every 20 px; τ 0,5 s for a change of speed.
const FLOW = { pitch: 20, vmin: 12, vmax: 48, kmax: 1000, tau: 0.5 }
export const flowSpeed = (kw: number) =>
  kw >= 0.5 ? FLOW.vmin + (FLOW.vmax - FLOW.vmin) * Math.min(1, Math.log10(Math.max(1, kw)) / Math.log10(FLOW.kmax)) : 0

type Item = { el: SVGPathElement; key: string; target: number }
const MOT = {
  ph: new Map<string, number>(),
  v: new Map<string, number>(),
  list: new Map<Element, Item[]>(),
  seen: new WeakSet<Element>(),
  raf: 0,
  t: 0,
}
const mod = (a: number, m: number) => ((a % m) + m) % m

// «Рух на схемі» is the user's own setting, on by default (§13 п.33).
const KEY = 'ems.motion'
const EVENT = 'ems-motion'

export function motionSetting(): boolean {
  try {
    return localStorage.getItem(KEY) !== 'off'
  } catch {
    return true
  }
}

export function setMotionSetting(on: boolean) {
  try {
    localStorage.setItem(KEY, on ? 'on' : 'off')
  } catch {
    // Without storage the setting lasts for the page.
  }
  window.dispatchEvent(new Event(EVENT))
  kick()
}

function subscribe(fn: () => void) {
  window.addEventListener(EVENT, fn)
  window.addEventListener('storage', fn)
  return () => {
    window.removeEventListener(EVENT, fn)
    window.removeEventListener('storage', fn)
  }
}

export function useMotionSetting(): boolean {
  return useSyncExternalStore(subscribe, motionSetting, () => true)
}

const reduced = () => typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches
const moving = () => motionSetting() && !reduced() && typeof requestAnimationFrame !== 'undefined'

let io: IntersectionObserver | null | undefined
function observer(): IntersectionObserver | null {
  if (io === undefined)
    io =
      typeof IntersectionObserver === 'undefined'
        ? null
        : new IntersectionObserver((es) => {
            es.forEach((e) => (e.isIntersecting ? MOT.seen.add(e.target) : MOT.seen.delete(e.target)))
            kick()
          })
  return io
}

// watch starts following a scheme on screen; the returned function stops.
export function watch(dia: Element): () => void {
  const o = observer()
  if (o) o.observe(dia)
  else MOT.seen.add(dia)
  return () => {
    o?.unobserve(dia)
    MOT.list.delete(dia)
  }
}

// flowDraw puts the beads of one scheme's paths into g. A path that
// starts with the energy goes on from the one before it: its phase is
// set back by the length the energy has run, so on one route a bead
// turns the corner at the bus instead of vanishing.
export function flowDraw(dia: Element, g: Element | null, fl: FlowPath[], id: string) {
  if (!g) return
  const at = new Map<number, number>()
  const kY = (y: number) => Math.round(y)
  const reach = (y: number, v: number) => at.set(kY(y), Math.max(at.get(kY(y)) ?? 0, v))
  fl.filter((f) => f.src).forEach((f) => {
    f.off = 0
    reach(f.y as number, f.len)
  })
  const down = fl.filter((f) => f.bus && (f.y1 as number) > (f.y0 as number)).sort((a, b) => (a.y0 as number) - (b.y0 as number))
  const up = fl.filter((f) => f.bus && (f.y1 as number) < (f.y0 as number)).sort((a, b) => (b.y0 as number) - (a.y0 as number))
  ;[...down, ...up].forEach((f) => {
    f.off = at.get(kY(f.y0 as number)) ?? 0
    reach(f.y1 as number, f.off + f.len)
  })
  fl.filter((f) => !f.src && !f.bus).forEach((f) => (f.off = at.get(kY(f.y as number)) ?? 0))
  const items = fl.map((f) => {
    const key = id + ':' + f.k
    if (!MOT.ph.has(key)) MOT.ph.set(key, mod(-(f.off ?? 0), FLOW.pitch))
    return { key, f, target: flowSpeed(f.kw) }
  })
  g.innerHTML = items
    .map(
      ({ key, f }) =>
        `<path class="en-fl" data-fk="${f.k}" data-kw="${f.kw}" stroke-dasharray="0 ${FLOW.pitch}" style="stroke-dashoffset:${(-(MOT.ph.get(key) ?? 0)).toFixed(2)}" d="${f.d}"/>`,
    )
    .join('')
  const els = [...g.querySelectorAll<SVGPathElement>('.en-fl')]
  MOT.list.set(
    dia,
    items.map((x, i) => ({ el: els[i], key: x.key, target: x.target })),
  )
  kick()
}

function kick() {
  if (!MOT.raf && moving()) MOT.raf = requestAnimationFrame(tick)
}

function tick(t: number) {
  MOT.raf = 0
  const dt = MOT.t ? Math.min(0.1, Math.max(0, (t - MOT.t) / 1000)) : 0
  const a = 1 - Math.exp(-dt / FLOW.tau)
  MOT.t = t
  let any = false
  for (const [dia, list] of MOT.list) {
    if (!dia.isConnected) {
      MOT.list.delete(dia)
      continue
    }
    if (!MOT.seen.has(dia) || list.length === 0) continue
    any = true
    for (const f of list) {
      const v0 = MOT.v.get(f.key) ?? f.target
      const v = v0 + (f.target - v0) * a
      MOT.v.set(f.key, v)
      const p = mod((MOT.ph.get(f.key) ?? 0) + v * dt, FLOW.pitch)
      MOT.ph.set(f.key, p)
      f.el.style.strokeDashoffset = (-p).toFixed(2)
    }
  }
  if (any && moving()) MOT.raf = requestAnimationFrame(tick)
  else MOT.t = 0
}

if (typeof matchMedia !== 'undefined') matchMedia('(prefers-reduced-motion: reduce)').addEventListener?.('change', kick)

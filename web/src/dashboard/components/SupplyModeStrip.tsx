// SupplyModeStrip is the power modes under the day chart, on its time axis,
// as the row «Дія» under the plan (ems_plan_block_client.md §15.3): the
// modes the IoT2050 took, to the minute. Nothing for a site without one.

import { useEffect, useState } from 'react'
import { fetchSupplyModes, type SupplyModeSpan } from '../../control/controlClient'

const NAMES: Record<string, string> = {
  grid: 'мережа',
  island: 'острів',
  generator: 'генератор',
  blackout: 'знеструмлено',
  transition: 'перемикання',
  unknown: 'немає даних',
}

const DAY_MS = 24 * 3_600_000

const hm = (t: number) => new Date(t).toLocaleTimeString('uk-UA', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })

function length(ms: number): string {
  const m = Math.round(ms / 60_000)
  const h = Math.floor(m / 60)
  return h ? h + ' год' + (m % 60 ? ' ' + (m % 60) + ' хв' : '') : m + ' хв'
}

export function SupplyModeStrip({ site, anchor }: { site: string; anchor: Date }) {
  const start = new Date(anchor.getFullYear(), anchor.getMonth(), anchor.getDate()).getTime()
  const [spans, setSpans] = useState<SupplyModeSpan[]>([])
  useEffect(() => {
    const ac = new AbortController()
    const load = () =>
      fetchSupplyModes(site, new Date(start), new Date(start + DAY_MS), ac.signal)
        .then(setSpans)
        .catch(() => setSpans([]))
    void load()
    const today = Date.now() < start + DAY_MS
    const id = today ? window.setInterval(load, 60_000) : undefined
    return () => {
      ac.abort()
      if (id) window.clearInterval(id)
    }
  }, [site, start])
  if (spans.length === 0) return null
  return (
    <div className="supply-strip" role="list" aria-label="Режим живлення">
      {spans.map((s) => {
        const a = Math.max(start, Date.parse(s.from))
        const b = Math.min(start + DAY_MS, Date.parse(s.to))
        if (!(b > a)) return null
        const name = NAMES[s.mode] ?? s.mode
        const tip = name + ' ' + hm(a) + '–' + hm(b) + ' · ' + length(b - a)
        return (
          <span
            key={s.from}
            role="listitem"
            className={'supply-strip-seg is-' + s.mode}
            style={{ left: ((a - start) / DAY_MS) * 100 + '%', width: ((b - a) / DAY_MS) * 100 + '%' }}
            title={tip}
            aria-label={tip}
          >
            <span className="supply-strip-name">{name}</span>
          </span>
        )
      })}
    </div>
  )
}

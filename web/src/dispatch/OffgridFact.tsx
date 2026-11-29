// OffgridFact — plan against fact for each outage of the month
// (ems_offgrid_advice.md §9), opened from the desk's heading.

import { useEffect, useState } from 'react'
import { fetchOffgridOutages, type OutagesResponse } from './offgridClient'
import { clock, uah } from './offgridText'

function FactView({ data }: { data: OutagesResponse }) {
  const s = data.summary
  const tz = data.timezone
  return (
    <>
      <strong>
        План і факт {data.from} … {data.to}: відключень {s.outages} (поза графіком {s.unscheduled}) · без мережі{' '}
        {s.hours_offgrid.toLocaleString('uk-UA')} год · пальне {s.fuel_l.toLocaleString('uk-UA')} л, {uah(s.fuel_uah)} · фактично{' '}
        {uah(s.cost_fact_uah)}, за порадами було б {uah(s.cost_advised_uah)}
      </strong>
      <p className="d-small">
        Запас на помилку плану: {data.error_margin_pct} %
        {s.with_plan < 10 ? ` (з факту — після 10 відключень із планом; зараз ${s.with_plan})` : ' (з факту)'}
      </p>
      <table className="d-offgrid-advice">
        <tbody>
          {data.records.map((r, k) => (
            <tr key={k}>
              <th>
                {r.start ? clock(r.start, tz, true) + '–' + clock(r.end, tz) : clock(r.scheduled_start, tz, true) + ' (за графіком)'}
                {r.kind === 'unscheduled' ? ' · поза графіком' : ''}
              </th>
              {r.happened ? (
                <td>
                  {(r.sequence ?? []).join(' → ')} · генератор {Math.round(r.minutes_generator)} хв, {r.gen_kwh} кВт·год, {r.fuel_l} л ·
                  без живлення {r.minutes_blackout} хв · споживання {r.load_fact_kwh} кВт·год
                  {r.load_plan_kwh !== undefined ? ' проти плану ' + r.load_plan_kwh + ' (' + (r.deviation_pct ?? 0) + ' %)' : ''} · фактично{' '}
                  {uah(r.cost_fact_uah)}
                  {r.advised ? ' · порада ' + r.advised : ''}
                </td>
              ) : (
                <td>мережа не зникала</td>
              )}
            </tr>
          ))}
        </tbody>
      </table>
    </>
  )
}

export function OffgridFact({ site, onClose }: { site: string; onClose: () => void }) {
  const [data, setData] = useState<OutagesResponse | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    const ctrl = new AbortController()
    fetchOffgridOutages(site, ctrl.signal)
      .then(setData)
      .catch((e) => !ctrl.signal.aborted && setError(String(e)))
    return () => ctrl.abort()
  }, [site])
  return (
    <section className="d-offgrid" aria-label="План і факт без мережі">
      <div className="d-row">
        <h3>План і факт без мережі</h3>
        <button type="button" className="d-quiet" onClick={onClose}>
          Закрити
        </button>
      </div>
      {error ? <p className="d-small d-error">{error}</p> : data ? <FactView data={data} /> : <p className="d-small">Завантаження…</p>}
    </section>
  )
}

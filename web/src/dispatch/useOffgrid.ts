// useOffgrid loads the desk's work without the grid: the charge for each
// outage of the schedule and the advice (ems_offgrid_advice.md §5–§8).

import { useCallback, useEffect, useState } from 'react'
import { fetchOffgridAdvice, fetchOffgridReserve, type OffgridAdviceResponse, type OffgridReserveResponse } from './offgridClient'

const REFRESH_MS = 5 * 60_000
// While the grid is gone the advice moves every five minutes (§6.4).
const REFRESH_OFF_MS = 60_000

export type OffgridData = {
  reserve: OffgridReserveResponse | null
  advice: OffgridAdviceResponse | null
  error: string
}

// reload is for the desk: after a plan is applied and when a new version
// comes, the block follows at once, not at the next refresh (§10.4).
export function useOffgrid(site: string, off: boolean): OffgridData & { reload: () => void } {
  const [reserve, setReserve] = useState<OffgridReserveResponse | null>(null)
  const [advice, setAdvice] = useState<OffgridAdviceResponse | null>(null)
  const [error, setError] = useState('')
  const [tick, setTick] = useState(0)
  const reload = useCallback(() => setTick((t) => t + 1), [])
  useEffect(() => {
    const ctrl = new AbortController()
    const load = () => {
      fetchOffgridReserve(site, ctrl.signal)
        .then((d) => {
          setReserve(d)
          setError('')
        })
        .catch((e) => !ctrl.signal.aborted && setError(String(e)))
      fetchOffgridAdvice(site, ctrl.signal)
        .then(setAdvice)
        .catch(() => {})
    }
    load()
    const id = window.setInterval(load, off ? REFRESH_OFF_MS : REFRESH_MS)
    return () => {
      ctrl.abort()
      window.clearInterval(id)
    }
  }, [site, off, tick])
  return { reserve, advice, error, reload }
}

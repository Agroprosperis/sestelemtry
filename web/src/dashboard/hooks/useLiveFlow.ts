import { useEffect, useMemo, useState } from 'react'
import { fetchCurrent } from '../../api'
import type { CurrentResponse } from '../../types'
import { DASHBOARD_REFRESH_MS } from '../config'
import { liveAllocationFromCurrent, type LiveAllocation } from '../transforms/liveAllocation'
import type { Location } from '../transforms/nodeStatus'
import { useOrganizations } from './useOrganizations'

// useLiveFlow is the flow diagram's data outside the dashboard: the same
// /current at the same rate as «Система», so the two never differ
// (ems_offgrid_advice.md §10.7), and the site's place for the PV's night.
export function useLiveFlow(site: string): { allocation: LiveAllocation; location: Location | null } {
  const [current, setCurrent] = useState<CurrentResponse | null>(null)
  const orgs = useOrganizations()
  useEffect(() => {
    let inflight: AbortController | null = null
    const tick = () => {
      if (document.visibilityState === 'hidden') return
      inflight?.abort()
      const ctrl = new AbortController()
      inflight = ctrl
      fetchCurrent({ organizationID: site }, ctrl.signal)
        .then((c) => !ctrl.signal.aborted && setCurrent(c))
        .catch(() => {})
    }
    tick()
    const id = window.setInterval(tick, DASHBOARD_REFRESH_MS)
    return () => {
      inflight?.abort()
      window.clearInterval(id)
    }
  }, [site])
  const allocation = useMemo(() => liveAllocationFromCurrent(current), [current])
  const location = orgs.data.find((o) => o.id === site)?.location ?? null
  return { allocation, location }
}

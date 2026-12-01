import { useEffect, useMemo, useState } from 'react'
import { fetchOutages, type OutageInterval, type OutageSchedule } from '../../outages/outagesClient'
import { stalePlanAsOf } from '../../outages/outageText'
import { outageAreas, type OutageArea } from '../transforms/outages'
import { forecastDayFromAnchor } from '../transforms/pvForecast'

const OUTAGE_TTL_MS = 5 * 60 * 1000

type CacheEntry = { schedule: OutageSchedule; fetchedAt: number }

// Shared across hook instances; keyed by `${organization}:${day}`.
const cache = new Map<string, CacheEntry>()

type FetchState = { key: string | null; schedule: OutageSchedule }

const NONE: OutageSchedule = { intervals: [], read: {} }

// DAY_LABELS is the day chart's 5-minute axis ("00:00" … "23:55").
const DAY_LABELS: string[] = Array.from({ length: 288 }, (_, i) => {
  const minutes = i * 5
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
})

export type UseOutageScheduleResult = {
  intervals: OutageInterval[]
  // areas are the intervals clipped to the day and snapped to the
  // chart's timeline, ready for EnergyChart's outageAreas.
  areas: OutageArea[]
  // day is the YYYY-MM-DD (Kyiv) the intervals belong to.
  day: string
  // asOf is when the plan was last read («11:06») while it may be out
  // of date — the cabinet hung since — '' when it is current.
  asOf: string
}

// useOutageSchedule returns the planned outages of one organization-day.
// It idles (no request, no intervals) while `enabled` is false — the day
// chart is the only place that draws them. A failed fetch or a station
// with no e-svitlo cabinet reads as no outages: the band is a hint,
// never a reason to break the chart.
export function useOutageSchedule(input: {
  organizationID: string
  anchor: Date
  enabled: boolean
}): UseOutageScheduleResult {
  const { organizationID, enabled } = input
  const day = forecastDayFromAnchor(input.anchor)
  const key = enabled && organizationID ? `${organizationID}:${day}` : null
  const [state, setState] = useState<FetchState>({ key: null, schedule: NONE })

  useEffect(() => {
    if (!key) return
    let cancelled = false
    const controller = new AbortController()
    const hit = cache.get(key)
    if (hit && Date.now() - hit.fetchedAt <= OUTAGE_TTL_MS) {
      queueMicrotask(() => {
        if (!cancelled) setState({ key, schedule: hit.schedule })
      })
      return () => {
        cancelled = true
      }
    }
    void (async () => {
      try {
        const schedule = await fetchOutages(organizationID, day, day, controller.signal)
        if (cancelled) return
        cache.set(key, { schedule, fetchedAt: Date.now() })
        setState({ key, schedule })
      } catch {
        if (cancelled) return
        setState({ key, schedule: NONE })
      }
    })()
    return () => {
      cancelled = true
      controller.abort()
    }
  }, [organizationID, day, key])

  const schedule = key && state.key === key ? state.schedule : NONE
  const areas = useMemo(() => outageAreas(schedule.intervals, day, DAY_LABELS), [schedule.intervals, day])
  const asOf = schedule.intervals.length > 0 ? stalePlanAsOf(schedule.read, day) : ''
  return { intervals: schedule.intervals, areas, day, asOf }
}

// manifestVersion reads the desk version a manifest was built from
// (note "dispatch v6"); null when the manifest does not say.
export function manifestVersion(note: string | undefined): number | null {
  const m = /dispatch v(\d+)/.exec(note ?? '')
  return m ? Number(m[1]) : null
}

// DELIVERY_LAG: a version not on the controller this long is said over the
// plan chart (ems_plan_block_client.md §15.1 п.2).
const DELIVERY_LAG_MS = 3 * 60_000

type Delivered = {
  version: number
  confirmedAt: string | null
  manifest?: { state: string; note?: string; issuedAt?: string; appliedAt?: string }
  now: Date
  clock: (iso: string) => string
}

// deliveryLine is the one line over the chart while the controller runs
// another version than the cloud's for over 3 min; '' once they match.
export function deliveryLine(d: Delivered): string {
  const m = d.manifest
  if (!m || m.state === 'none') return ''
  const on = manifestVersion(m.note)
  const since = (iso?: string | null) => (iso ? d.now.getTime() - Date.parse(iso) : 0)
  const min = (ms: number) => Math.floor(ms / 60_000) + ' хв'
  if (on !== null && on < d.version && since(d.confirmedAt) > DELIVERY_LAG_MS)
    return (
      'Контролер виконує версію ' + on + (m.appliedAt ? ' від ' + d.clock(m.appliedAt) : '') +
      '; версія ' + d.version + ' не доставлена ' + min(since(d.confirmedAt))
    )
  if (on === d.version && m.state === 'pending' && since(m.issuedAt) > DELIVERY_LAG_MS)
    return 'Версія ' + d.version + ' не доставлена ' + min(since(m.issuedAt)) + ': контролер її ще не взяв'
  return ''
}

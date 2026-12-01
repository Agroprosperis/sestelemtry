import type { FlowCommands } from '../dashboard/transforms/nodeStatus'
import type { EdgeSiteStatus } from './controlClient'

const ESS_START = new Set(['ess_start', 'gen_ess_start', 'array_start_ess'])
const ESS_STOP = new Set(['ess_stop', 'array_stop_ess'])

// flowCommands is what the device's start and stop buttons have under
// way: taken by the logger or on their way, not confirmed yet — the
// diagram's «Запускається» / «Зупиняється» (ems_offgrid_advice.md §10.7).
export function flowCommands(status: EdgeSiteStatus | null | undefined): FlowCommands {
  const out: FlowCommands = {}
  const cmds = [...(status?.health?.write?.commands ?? [])].sort((a, b) => (a.sent_at < b.sent_at ? -1 : 1))
  for (const c of cmds) {
    const open = c.state === 'waiting' && (c.answer === 'accepted' || c.answer === 'pending')
    if (ESS_START.has(c.id) || ESS_STOP.has(c.id)) {
      out.ess = open ? (ESS_START.has(c.id) ? 'starting' : 'stopping') : undefined
    } else if (c.id === 'pv_start' || c.id === 'pv_stop') {
      out.pv = open ? (c.id === 'pv_start' ? 'starting' : 'stopping') : undefined
    }
  }
  return out
}

// AppliedBar — «На контролері»: which desk version is in force, who
// confirmed it and when, whether the controller took it, how far its
// plan reaches and whether the IoT2050 writes it into the SmartLoggers.
// The desk itself shows hours; this line answers «what does the edge run».

import type { EdgeSiteStatus } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import { manifestVersion } from './applied'
import type { Command, DeskState } from './dispatchClient'
import { FUTURE_HOURS, hoursBetween, same, timeLabel, type Clock } from './model'

type Sev = 'ok' | 'warn' | 'err' | 'plain'
type Part = { text: string; sev: Sev }

const dayOf = (d: Date, timeZone: string) =>
  new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(d)

// when is the local time of an instant, with the date when not today.
function when(iso: string | null | undefined, timeZone: string, nowISO: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  const time = new Intl.DateTimeFormat('uk-UA', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone }).format(d)
  if (dayOf(d, timeZone) === dayOf(new Date(nowISO), timeZone)) return time
  return new Intl.DateTimeFormat('uk-UA', { day: '2-digit', month: '2-digit', timeZone }).format(d) + ' ' + time
}

function delivery(state: DeskState, status: EdgeSiteStatus | null | undefined): Part {
  if (!status) return { text: 'стан контролера завантажується…', sev: 'plain' }
  const m = status.manifest
  if (!m || m.state === 'none' || !m.manifest_id) return { text: 'на контролер ще нічого не публікувалось', sev: 'warn' }
  const at = (iso?: string) => when(iso, state.timezone, state.now)
  const v = manifestVersion(m.payload?.note)
  const ver = state.applied.version
  if (v !== null && v < ver) return { text: 'на контролері ще версія ' + v + ': нову не опубліковано', sev: 'err' }
  if (v !== null && v > ver) return { text: 'на контролері вже версія ' + v + ', оновлюю пульт…', sev: 'warn' }
  if (m.state === 'expired') return { text: 'manifest прострочений: контролер у безпечному режимі', sev: 'err' }
  if (m.state === 'pending') return { text: 'в дорозі до контролера · опубліковано ' + at(m.issued_at), sev: 'warn' }
  return { text: 'контролер застосував о ' + at(m.applied_at), sev: 'ok' }
}

// planEnd is the desk index where the plan in force stops: the
// manifest's own plan when it is this version, else the desk's LP.
function planEnd(state: DeskState, status: EdgeSiteStatus | null | undefined): number {
  const payload = status?.manifest?.payload
  const intervals = payload?.plan?.intervals
  if (payload && manifestVersion(payload.note) === state.applied.version) {
    if (!intervals || intervals.length === 0) return 0
    const last = Date.parse(intervals[intervals.length - 1].ts) + 3_600_000
    return hoursBetween(state.start_hour, new Date(last).toISOString())
  }
  return state.result.known_hours
}

function horizon(state: DeskState, status: EdgeSiteStatus | null | undefined, clock: Clock): Part {
  const end = planEnd(state, status)
  if (end <= 0) return { text: 'плану немає: самоспоживання', sev: 'plain' }
  if (end >= FUTURE_HOURS) return { text: 'план на всі 24 год', sev: 'plain' }
  return { text: 'план до ' + timeLabel(clock, end) + ', далі самоспоживання', sev: 'plain' }
}

// blocksOf counts the operator's blocks: runs of one command.
function blocksOf(commands: (Command | null)[]): number {
  let n = 0
  commands.forEach((c, i) => {
    if (c && c.type !== 'auto' && !same(c, commands[i - 1] ?? null)) n++
  })
  return n
}

function manual(state: DeskState, status: EdgeSiteStatus | null | undefined): Part {
  const payload = status?.manifest?.payload
  const n =
    payload && manifestVersion(payload.note) === state.applied.version
      ? (payload.manual_commands ?? []).length
      : blocksOf(state.applied.model.commands)
  return { text: n > 0 ? 'ручних блоків: ' + n : 'ручних команд немає', sev: 'plain' }
}

function writing(status: EdgeSiteStatus | null | undefined): Part | null {
  switch (writeMode(status)) {
    case 'writing':
      return { text: 'IoT2050 пише в SmartLogger: план виконується на обладнанні', sev: 'err' }
    case 'shadow':
      return { text: 'запис вимкнено: план виконується лише в тіні, керує Encombi', sev: 'plain' }
    default:
      return null
  }
}

// summary is the folded line (offgrid advice §10.1): the version, shadow
// or writing, who drives the loggers, and the delivery only when it is
// not done.
function summary(state: DeskState, status: EdgeSiteStatus | null | undefined, sent: Part, auto: string): Part[] {
  const mode = writeMode(status)
  const who = status?.health?.supply?.controller_label ?? (mode === 'writing' ? 'EMS' : 'Encombi')
  const out: Part[] = [
    { text: state.applied.version > 0 ? 'версія ' + state.applied.version : auto, sev: 'plain' },
    ...(state.applied.version > 0 && auto !== 'AUTO' ? [{ text: auto, sev: 'plain' as const }] : []),
    { text: mode === 'writing' ? 'запис у SmartLogger' : 'тінь', sev: mode === 'writing' ? 'err' : 'plain' },
    { text: 'керує ' + who, sev: 'plain' },
  ]
  if (sent.sev !== 'ok' && sent.sev !== 'plain') out.push(sent)
  return out
}

// autoOutages: the site plans in «Auto з відключеннями»
// (ems_planner_offgrid.md §2.10), the desk's name for its AUTO.
export function AppliedBar({
  state,
  status,
  clock,
  autoOutages = false,
}: {
  state: DeskState
  status: EdgeSiteStatus | null | undefined
  clock: Clock
  autoOutages?: boolean
}) {
  const auto = autoOutages ? 'Auto з відключеннями' : 'AUTO'
  const a = state.applied
  const version: Part =
    a.version > 0
      ? {
          text:
            'версія ' + a.version + ' · підтверджено ' + when(a.confirmed_at, state.timezone, state.now) +
            (a.confirmed_by ? ' · ' + a.confirmed_by : ''),
          sev: 'plain',
        }
      : { text: 'підтверджених версій немає: ' + auto + ' за замовчуванням', sev: 'plain' }
  const sent = delivery(state, status)
  const folded = summary(state, status, sent, auto)
  const parts = [version, folded.includes(sent) ? null : sent, horizon(state, status, clock), manual(state, status), writing(status)].filter(
    (p): p is Part => p !== null,
  )
  return (
    <details className="d-applied" aria-label="План на контролері">
      <summary aria-live="polite">
        <strong>На контролері</strong>
        {folded.map((p, k) => (
          <span key={k} className={'d-applied-part ' + p.sev}>
            {p.text}
          </span>
        ))}
      </summary>
      <div className="d-applied-more">
        {parts.map((p, k) => (
          <span key={k} className={'d-applied-part ' + p.sev}>
            {p.text}
          </span>
        ))}
      </div>
    </details>
  )
}

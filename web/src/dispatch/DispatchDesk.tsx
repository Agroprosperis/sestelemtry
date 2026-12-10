// DispatchDesk — the manual-control desk that replaces the three-step
// planner (ems-spec docs/specs/ems_manual_control_mvp.md, mockup
// ems-dispatch-desk-browser-v2.html, guide ems-demo-guide.md). The
// operator enters expected load, sets intents on hour intervals, checks
// the preview, stages a draft and confirms it; the server prices every
// version with the same LP the rolling publisher uses.

import { useCallback, useEffect, useMemo, useRef, useState, type ComponentProps } from 'react'
import './dispatch.css'
import { useAccess } from '../auth/authContext'
import type { EdgeSiteStatus } from '../control/controlClient'
import { writeMode } from '../control/writeState'
import { flowCommands } from '../control/flowCommands'
import { useLiveFlow } from '../dashboard/hooks/useLiveFlow'
import { navigateViewOn } from '../shell/navigation'
import { Toast, Toasts } from '../shell/Toast'
import { AppliedBar } from './AppliedBar'
import { Ic } from './blockIcons'
import { OffgridFact } from './OffgridFact'
import { PowerBlock } from './PowerBlock'
import { gridBack, incomerHeldSec, intervalGate, offTheGrid, outageBands, outageHours, scheduledEnd } from './power'
import { closedScenarios } from './supply'
import { useOffgrid } from './useOffgrid'
import { deliveryLine, manifestVersion } from './applied'
import { buildChartSvg, seriesOf, type ChartLayout, type LineKey, type ModeGroup } from './chartSvg'
import { PeriodPicker } from '../dashboard/components/PeriodPicker'
import { ChartNotes, ChartToolbar, type ChartLayoutMode } from './ChartParts'
import { CommandFields, CommandPreview, IntervalHead } from './CommandEditor'
import { ConstraintsPanel } from './ConstraintsPanel'
import { DeskDay } from './DeskDay'
import { DeskFootnotes } from './DeskFootnotes'
import { HISTORY_LIMIT, cfgDiff, formToLimits, limitsToForm, readDraft, writeDraft, type CfgField, type LimitsForm, type Selection } from './deskDraft'
import { Inspector } from './Inspector'
import { ReviewPanel } from './ReviewPanel'
import { confirmDraft, fetchDeskState, fetchPlanView, previewDraft, saveDefaults, savePlanView, type ChargePace, type Command, type Constraints, type CommandType, type DeskState, type Issue, type SimResult } from './dispatchClient'
import type { OffgridPlan, OutageReserve } from './offgridClient'
import { fetchLoadPlan, previewLoadPlan, saveLoadPlan, type LoadOverwrite, type LoadPlan } from './loadPlanClient'
import { ConsumptionEditor } from './ConsumptionEditor'

type Preview = { result: SimResult; offgrid?: OffgridPlan }
import {
  EMPTY_POINT,
  FUTURE_HOURS,
  HISTORY_HOURS,
  actionGroups,
  buildPreview,
  clone,
  commandDesc,
  defaultParams,
  fmt,
  hasValue,
  historyPoints,
  hourPlanState,
  hoursBetween,
  isoFromDate,
  issueLine,
  dateFromISO,
  localDate,
  clockAt,
  makeClock,
  normalizeModel,
  planOverlay,
  pointFromResult,
  reviewGroups,
  same,
  scenarioNames,
  shiftModel,
  spanLabel,
  timeLabel,
  when,
  withDeep,
  type ChartPoint,
  type Clock,
  type DeskModel,
  type DeskScenario,
  type PlanOverlay,
} from './model'
import { commandError, constraintsError } from './validate'

// onOpenReport opens the economics day report for a date; absent when
// the user cannot read economics on the site.
type Props = {
  site: string
  onOpenReport?: (date: string) => void
  // readOnly shows the plan in force without the command panel, for
  // roles that may look at the desk but not confirm (no control.write).
  readOnly?: boolean
  // status is the edge status the control page polls: which manifest the
  // controller holds and whether the IoT2050 writes.
  status?: EdgeSiteStatus | null
  // canLoad: control.load — the planned load, saved on its own (the
  // proposal); without control.write the person sets only it.
  canLoad?: boolean
}

const STATE_REFRESH_MS = 5 * 60_000
// A touch screen: the row «Дія» and the controls are made for a finger.
// parseKw: a figure in kW as people type it — «420», «420,5» or «420.5»;
// null for anything else or below zero.
function parseKw(raw: string): number | null {
  const t = raw.trim().replace(/\s/g, '').replace(',', '.')
  if (!/^\d+(\.\d+)?$/.test(t)) return null
  const v = Number(t)
  return Number.isFinite(v) && v >= 0 ? v : null
}
// whenSaved: «о 14:32», or «05.12 о 14:32» when not today.
function whenSaved(iso: string, st: DeskState): string {
  const t = when(iso, st.timezone, st.now)
  const m = /^(\d\d\.\d\d) (\d\d:\d\d)$/.exec(t)
  return m ? m[1] + ' о ' + m[2] : 'о ' + t
}

const coarsePointer = typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
const PREVIEW_DEBOUNCE_MS = 250

// fieldsKeyOf identifies what the command fields hold: an action's
// message stays until the operator touches the fields or the selection.
const fieldsKeyOf = (
  scenario: DeskScenario,
  param: string,
  direction: 'charge' | 'discharge',
  sel: Selection,
  form: LimitsForm | null,
  reviewOpen: boolean,
  pace: ChargePace = 'spread',
) => JSON.stringify([scenario, param, direction, sel.start, sel.end, form, reviewOpen, pace])

export function DispatchDesk({ site, onOpenReport, readOnly = false, status = null, canLoad = !readOnly }: Props) {
  const [state, setState] = useState<DeskState | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  // droppedSeen: the schedule's note the person closed; a new one shows again.
  const [droppedSeen, setDroppedSeen] = useState('')
  const [active, setActive] = useState<DeskModel | null>(null)
  const [working, setWorking] = useState<DeskModel | null>(null)
  const [history, setHistory] = useState<DeskModel[]>([])
  const [baseVersion, setBaseVersion] = useState(0)
  const [sel, setSel] = useState<Selection>({ start: 0, end: 1, anchor: 0, inspect: 0 })
  // The desk opens on the plan in force: a default command in the fields
  // would draw its preview over the plan the controller follows.
  const [scenario, setScenario] = useState<DeskScenario>('none')
  const [params, setParams] = useState<Record<CommandType, string>>(
    () => Object.fromEntries(Object.entries(defaultParams).map(([k, v]) => [k, String(v)])) as Record<CommandType, string>,
  )
  const [direction, setDirection] = useState<'charge' | 'discharge'>('discharge')
  const [pace, setPace] = useState<ChargePace>('spread')
  const [form, setForm] = useState<LimitsForm | null>(null)
  // The chart's lines the user hid on this site, from his profile (§15.1 п.5).
  const [hidden, setHidden] = useState<LineKey[]>([])
  useEffect(() => {
    const ac = new AbortController()
    fetchPlanView(site, ac.signal)
      .then(setHidden)
      .catch(() => {})
    return () => ac.abort()
  }, [site])
  const toggleLine = (k: LineKey) => {
    const next = hidden.includes(k) ? hidden.filter((x) => x !== k) : [...hidden, k]
    setHidden(next)
    void savePlanView(site, next).catch(() => {})
  }
  const showAllLines = () => {
    setHidden([])
    void savePlanView(site, []).catch(() => {})
  }
  const series = seriesOf(hidden, true)
  const [layout, setLayout] = useState<ChartLayoutMode>('split')
  // Planned load: saved on its own at once — no draft, no review.
  const [loadPlan, setLoadPlan] = useState<LoadPlan | null>(null)
  // doneMsg: what «Підтвердити» did, in the panel's foot (the proposal).
  const [doneMsg, setDoneMsg] = useState('')
  const [loadMsg, setLoadMsg] = useState('')
  const [loadBusy, setLoadBusy] = useState(false)
  const [reviewOpen, setReviewOpen] = useState(false)
  const [reviewLoadNote, setReviewLoadNote] = useState('')
  const paramRaw = scenario === 'none' ? '' : params[scenario]
  // An action's message stays until the operator touches the fields or
  // the selection again (the mockup overwrites it on the next render).
  const fieldsKey = fieldsKeyOf(scenario, paramRaw, direction, sel, form, reviewOpen, pace)
  const [statusState, setStatusState] = useState<{ text: string; key: string | null }>({ text: '', key: null })
  const setStatus = useCallback((text: string) => setStatusState({ text, key: fieldsKey }), [fieldsKey])
  const [loadEdit, setLoadEdit] = useState<{ key: string; value: string; error: string } | null>(null)
  // loadIssues: what the plan in force cannot do since the last save here.
  const [loadIssues, setLoadIssues] = useState<Issue[]>([])
  // Server results by model key; `last` is shown while a newer one is out.
  const [results, setResults] = useState<{ map: Record<string, Preview>; last: string }>({ map: {}, last: '' })
  const [serverInvalid, setServerInvalid] = useState<{ key: string; text: string } | null>(null)
  const [confirmBusy, setConfirmBusy] = useState(false)
  const [confirmIssues, setConfirmIssues] = useState<string>('')
  const stateRef = useRef<DeskState | null>(null)
  const activeRef = useRef<DeskModel | null>(null)
  const workingRef = useRef<DeskModel | null>(null)
  useEffect(() => {
    stateRef.current = state
    activeRef.current = active
    workingRef.current = working
  }, [state, active, working])
  const supply = status?.heartbeat.online ? status.health?.supply : undefined
  const off = offTheGrid(supply)
  const offgrid = useOffgrid(site, off)
  // The flow side links to «Система» only for whoever may open it.
  const canOpenSystem = useAccess().canView('dashboard')
  const openSystem = useCallback(() => navigateViewOn('dashboard', site), [site])

  // --- load / refresh ----------------------------------------------------

  const applyState = useCallback(
    (next: DeskState, initial: boolean) => {
      const applied = normalizeModel(next.applied.model)
      const prev = stateRef.current
      setState(next)
      setActive(applied)
      setResults({ map: {}, last: '' })
      if (initial || !prev) {
        const saved = readOnly ? null : readDraft(site)
        if (saved && saved.base_version === next.applied.version) {
          const shift = hoursBetween(saved.start_hour, next.start_hour)
          const restored = { ...shiftModel(normalizeModel(saved.working), shift), loads: applied.loads.slice() }
          setWorking(restored)
          setHistory((saved.history ?? []).map((h) => shiftModel(normalizeModel(h), shift)))
          setForm(limitsToForm(restored.cfg))
          if (!same(restored, applied)) setNotice('Відновлено незбережену чернетку з цього браузера.')
        } else {
          if (saved) setNotice('Збережену чернетку скинуто: план змінився (версія ' + next.applied.version + ').')
          setWorking(clone(applied))
          setHistory([])
          setForm(limitsToForm(applied.cfg))
        }
        setBaseVersion(next.applied.version)
        return
      }
      // Periodic refresh: time moves on, and someone else may confirm.
      const shift = hoursBetween(prev.start_hour, next.start_hour)
      const oldActive = activeRef.current
      const oldWorking = workingRef.current
      if (next.applied.version !== prev.applied.version) {
        if (oldWorking && oldActive && !same(oldWorking, oldActive)) {
          setNotice(
            'План змінив ' + (next.applied.confirmed_by || 'інший користувач') + ' (версія ' + next.applied.version +
              '). Ваша чернетка базується на попередній версії — підтвердження буде відхилене, перенесіть зміни.',
          )
          if (shift > 0) {
            setWorking((w) => (w ? shiftModel(w, shift) : w))
            setHistory((hs) => hs.map((h) => shiftModel(h, shift)))
          }
        } else {
          setWorking(clone(applied))
          setHistory([])
          setForm(limitsToForm(applied.cfg))
          setBaseVersion(next.applied.version)
        }
      } else if (shift > 0) {
        setWorking((w) => (w ? shiftModel(w, shift) : w))
        setHistory((hs) => hs.map((h) => shiftModel(h, shift)))
      }
      if (shift > 0)
        setSel((s) => {
          const start = Math.max(0, s.start - shift)
          return { start, end: Math.max(start + 1, s.end - shift), anchor: start, inspect: start }
        })
    },
    [site, readOnly],
  )

  // The parent keys the desk by site, so a site switch remounts it.
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  // The load is saved apart from the plan: each refresh also reads its
  // version; when someone else saved it, the outage reserve follows.
  const loadVersion = useRef<number | null>(null)
  // seenLoadVersion: the load this person has been shown — at the page's
  // first read, their own save, or the review's note. The 5-minute refresh
  // moves loadVersion only, so the review still says who changed it.
  const seenLoadVersion = useRef<number | null>(null)
  const reloadOffgridRef = useRef<() => void>(() => {})
  const load = useCallback(
    (initial: boolean) =>
      fetchDeskState(site)
        .then((next) => {
          if (!mounted.current) return
          setError('')
          applyState(next, initial)
          fetchLoadPlan(site)
            .then((lp) => {
              if (!mounted.current) return
              if (loadVersion.current !== null && lp.version !== loadVersion.current) reloadOffgridRef.current()
              loadVersion.current = lp.version
              if (seenLoadVersion.current === null) seenLoadVersion.current = lp.version
              setLoadPlan(lp)
            })
            .catch(() => {})
        })
        .catch((e) => {
          if (mounted.current) setError(String(e))
        }),
    [site, applyState],
  )
  useEffect(() => {
    void load(true)
    const id = window.setInterval(() => void load(false), STATE_REFRESH_MS)
    return () => window.clearInterval(id)
  }, [load])

  // Someone else confirmed: the controller already holds a newer version
  // than the desk shows. Reload now rather than at the next refresh.
  const controllerVersion = manifestVersion(status?.manifest?.payload?.note)
  const appliedVersion = state?.applied.version
  const reloadedFor = useRef<number | null>(null)
  useEffect(() => {
    if (controllerVersion === null || appliedVersion === undefined || controllerVersion <= appliedVersion) return
    if (reloadedFor.current === controllerVersion) return
    reloadedFor.current = controllerVersion
    void load(false)
  }, [controllerVersion, appliedVersion, load])
  // A new version in force — ours or someone else's — moves the power
  // block at once, not at its next refresh (§10.4 п. 4).
  const reloadOffgrid = offgrid.reload
  // One AUTO (the proposal §12 п. 9): with «Без мережі» on it plans by the
  // outage rules (ems_planner_offgrid.md §2.10), their two numbers in the
  // card «Обмеження на всі години плану»; no mode of its own in the list.
  const outageRules = !!offgrid.reserve?.settings.apply
  useEffect(() => {
    reloadOffgridRef.current = reloadOffgrid
  }, [reloadOffgrid])
  const offgridFor = useRef<number | undefined>(undefined)
  useEffect(() => {
    if (appliedVersion === undefined) return
    if (offgridFor.current !== undefined && offgridFor.current !== appliedVersion) reloadOffgrid()
    offgridFor.current = appliedVersion
  }, [appliedVersion, reloadOffgrid])

  // A viewer leaves the browser's draft alone: it may belong to someone
  // else who signs in here.
  useEffect(() => {
    if (readOnly || !state || !working || !active) return
    writeDraft(
      site,
      same(working, active) && history.length === 0
        ? null
        : { start_hour: state.start_hour, base_version: baseVersion, working, history: history.slice(-HISTORY_LIMIT) },
    )
  }, [readOnly, site, state, working, active, history, baseVersion])

  // Loads are not in the draft of actions: the draft follows the plan in force.
  const [loadsOf, setLoadsOf] = useState<DeskModel | null>(null)
  if (active && working && loadsOf !== active) {
    setLoadsOf(active)
    if (!same(working.loads, active.loads)) setWorking({ ...working, loads: active.loads.slice() })
  }

  // --- derived model -----------------------------------------------------

  const clock: Clock | null = useMemo(() => (state ? makeClock(state.start_hour, state.timezone) : null), [state])
  const cfg = useMemo(() => (form ? formToLimits(form) : null), [form])
  const siteInfo = state?.site ?? null
  const cfgError = siteInfo && cfg && form ? constraintsError(siteInfo, cfg, form.reserve, form.importCap) : ''
  const cmdError =
    siteInfo && cfg && scenario !== 'none' && (scenario === 'auto' || scenario === 'hold' || paramRaw.trim() !== '')
      ? commandError(siteInfo, cfg, scenario, paramRaw, direction)
      : ''
  const startHour = state?.start_hour
  const timeZone = state?.timezone
  const outageReserves = offgrid.reserve?.reserves
  const bands = useMemo(
    () => (startHour && timeZone ? outageBands(outageReserves, startHour, timeZone) : []),
    [outageReserves, startHour, timeZone],
  )
  const workingCommands = working?.commands
  const offHours = useMemo(() => outageHours(bands, FUTURE_HOURS, workingCommands), [bands, workingCommands])
  // ems_offgrid_advice.md, рішення 03.12.2026: the commands by the hours
  // chosen, not by the power mode now.
  const offNow = off ? (supply?.mode ?? 'blackout') : ''
  const gate = useMemo(
    () =>
      intervalGate(sel.start, sel.end, offHours, offNow, closedScenarios(status), (i) => (clock ? timeLabel(clock, i) : String(i)), (a, b) =>
        clock ? spanLabel(clock, a, b) : a + '–' + b,
      ),
    [sel.start, sel.end, offHours, offNow, status, clock],
  )
  const outageError = scenario !== 'none' && gate.closed[scenario] !== undefined ? 'Недоступно: ' + gate.closed[scenario] : ''
  const localInvalid = cfgError || cmdError || outageError

  const previewModel = useMemo(() => {
    if (!working || !cfg) return null
    if (reviewOpen) return clone(working)
    return buildPreview(working, cfg, scenario, Number(paramRaw), direction, sel.start, sel.end, pace, gate.skip)
  }, [working, cfg, reviewOpen, scenario, paramRaw, direction, sel.start, sel.end, pace, gate.skip])
  // The command in the fields that is not in the draft: the review warns
  // about it instead of letting it vanish on «Підтвердити».
  const pendingFields = useMemo(() => {
    if (!working || !cfg || scenario === 'none' || localInvalid) return null
    const m = buildPreview(working, cfg, scenario, Number(paramRaw), direction, sel.start, sel.end, pace, gate.skip)
    return same(m.commands, working.commands) ? null : m
  }, [working, cfg, scenario, paramRaw, direction, sel.start, sel.end, localInvalid, pace, gate.skip])
  // The proposal: the fields show the action already in the hours chosen,
  // and a change of the action or its figure goes straight into the draft
  // — no «У чернетку», no preview apart from the draft.
  const cmdKey = (c: Command | null | undefined) => (c ? [c.type, c.value, c.charge_pace ?? 'spread', c.direction ?? ''] : null)
  const selCmds = working ? working.commands.slice(sel.start, sel.end).filter((_, k) => !gate.skip?.has(sel.start + k)) : []
  const selFirst = selCmds[0] ?? null
  const selUniform = selCmds.every((c) => same(cmdKey(c), cmdKey(selFirst)))
  const selKind: DeskScenario = !selUniform ? 'none' : selFirst ? selFirst.type : 'auto'
  const selKey = sel.start + '-' + sel.end + '|' + JSON.stringify(selCmds.map(cmdKey))
  const pendingChoice = useRef<DeskScenario | null>(null)
  useEffect(() => {
    if (pendingChoice.current) {
      setScenario(pendingChoice.current)
      return
    }
    setScenario(selKind)
    if (selFirst) {
      setParams((p) => ({ ...p, [selFirst.type]: String(selFirst.value) }))
      setPace(selFirst.charge_pace ?? 'spread')
      setDirection(selFirst.direction ?? 'discharge')
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selKey])
  const sameModel = (a: DeskModel | null, b: DeskModel | null) =>
    !!a && !!b && same({ ...a, commands: a.commands.map(cmdKey) }, { ...b, commands: b.commands.map(cmdKey) })
  // normalizeToActive: hours whose command is again the applied one take
  // the applied command itself — no draft that differs only by an id.
  const normalizeToActive = (m: DeskModel): DeskModel => {
    if (!active) return m
    const commands = m.commands.map((c, i) => (same(cmdKey(c), cmdKey(active.commands[i])) ? active.commands[i] : c))
    return { ...m, commands, cfg: same(m.cfg, active.cfg) ? active.cfg : m.cfg }
  }
  // recent: the action just put in the draft from the panel, so that «Від /
  // До» changed right after it carry it over the new hours, as the
  // preview did in prod (order of steps does not matter).
  const recent = useRef<{ base: DeskModel; start: number; end: number; type: DeskScenario; value: number; pace: ChargePace; direction: 'charge' | 'discharge' } | null>(null)
  // pendingEdit: a figure being typed, with the hours it was typed for: it
  // goes into the draft on Enter or when the field is left, once.
  const pendingEdit = useRef<{ start: number; end: number; type: DeskScenario; raw: string } | null>(null)
  const commitAction = (
    t: DeskScenario,
    value: number,
    range: { start: number; end: number } = sel,
    opts: { pace?: ChargePace; direction?: 'charge' | 'discharge' } = {},
  ) => {
    if (readOnly || !working || !siteInfo || t === 'none') return
    if (t !== 'auto' && t !== 'hold' && commandError(siteInfo, working.cfg, t, String(value), opts.direction ?? direction)) return
    if (gate.closed[t] !== undefined) return
    const m = normalizeToActive(
      buildPreview(working, working.cfg, t, value, opts.direction ?? direction, range.start, range.end, opts.pace ?? pace, gate.skip),
    )
    if (sameModel(m, working)) return
    // The same action on the same hours, changed in its second field or
    // figure, stays one step of «↶» (the proposal §3 п. 7).
    const r = recent.current
    const again = !!r && r.start === range.start && r.end === range.end && r.type === t
    if (!again) setHistory((h) => [...h, clone(working)].slice(-HISTORY_LIMIT))
    recent.current = { base: again && r ? r.base : clone(working), start: range.start, end: range.end, type: t, value, pace: opts.pace ?? pace, direction: opts.direction ?? direction }
    pendingChoice.current = null
    setDoneMsg('')
    setWorking(m)
  }
  const commitPending = () => {
    const p = pendingEdit.current
    pendingEdit.current = null
    if (!p || p.raw.trim() === '') return
    const v = Number(p.raw.replace(',', '.'))
    if (!Number.isFinite(v)) return
    commitAction(p.type, v, { start: p.start, end: p.end })
  }
  // A new action with a figure waits for the figure; one without — at once.
  const needsValue = (t: DeskScenario) => t !== 'auto' && t !== 'hold' && t !== 'none'
  const chooseScenario = (t: DeskScenario) => {
    commitPending()
    setScenario(t)
    if (!needsValue(t)) {
      commitAction(t, 0)
      return
    }
    if (selKind === t) return
    pendingChoice.current = t
    setParams((p) => ({ ...p, [t]: '' }))
  }
  const choosePace = (p: ChargePace) => {
    setPace(p)
    if (scenario === 'target' && selKind === 'target' && hasValue(Number(paramRaw)) && paramRaw.trim() !== '') commitAction('target', Number(paramRaw), sel, { pace: p })
  }
  const chooseDirection = (d: 'charge' | 'discharge') => {
    setDirection(d)
    if (scenario === 'fixed' && selKind === 'fixed' && paramRaw.trim() !== '') commitAction('fixed', Number(paramRaw), sel, { direction: d })
  }
  const commitCfg = (f: LimitsForm) => {
    if (readOnly || !working || !siteInfo) return
    const next = formToLimits(f)
    if (constraintsError(siteInfo, next, f.reserve, f.importCap) || same(next, working.cfg)) return
    setHistory((h) => [...h, clone(working)].slice(-HISTORY_LIMIT))
    recent.current = null
    setWorking(normalizeToActive({ ...clone(working), cfg: next }))
  }
  // «До» right after an action: the action stretches over the new hours.
  // A new «Від» starts a new choice and leaves the draft as it is. An
  // export stays on its own hours: it is not in the list (the proposal
  // §12 п. 10), so it is never taken to others.
  const moveRecent = (start: number, end: number) => {
    const r = recent.current
    if (!r || readOnly || r.start !== start || r.type === 'export') return
    const m = normalizeToActive(buildPreview(r.base, r.base.cfg, r.type, r.value, r.direction, start, end, r.pace, gate.skip))
    recent.current = { ...r, end }
    setWorking(m)
  }
  // The load field follows the selection (the mockup's syncLoadEditor):
  // a typed value lives only until the selection or its loads change.
  const selectionLoads = active ? active.loads.slice(sel.start, sel.end) : []
  const uniformLoad = selectionLoads.every((v) => v === selectionLoads[0])
  // The figure belongs to the first hour chosen: «До» keeps it (the try
  // follows the new hours), another «Від» or hour drops it for good.
  const loadKey = String(sel.start)
  const loadEditing = loadEdit && loadEdit.key === loadKey ? loadEdit : null
  const loadInput = loadEditing
    ? loadEditing.value
    : uniformLoad && selectionLoads[0] !== null && selectionLoads[0] !== undefined
      ? String(selectionLoads[0])
      : ''
  const loadError = loadEditing?.error ?? ''
  const setLoadInput = (value: string) => setLoadEdit({ key: loadKey, value, error: '' })
  const setLoadError = (error: string) => setLoadEdit({ key: loadKey, value: loadInput, error })

  // usualLoad: the most the site took in one hour over 7 days, measured by
  // the server — never what someone entered, so one big save does not
  // loosen the next check (the proposal §5). Null without data: no check.
  const usualLoad = state?.site.load_max_7d_kw ?? null
  // loadMost: the most the site can take in each of the hours start..end,
  // the least of them. With the grid: import by its limit, discharge and
  // the PV forecast of the hour (none at night). Without the grid: the
  // island or the generator with the battery, whichever is more, and the
  // PV. No saved import limit: five times the 7-day most — a slip, not an
  // event (the proposal §5).
  // The server gives each hour its bound from the passport and the hour's
  // PV (the same it checks on save), not from what is live now.
  const loadMost = (start: number, end: number): { kw: number; kind: 'grid' | 'island' | 'usual' } => {
    let best: { kw: number; kind: 'grid' | 'island' | 'usual' } = { kw: Infinity, kind: 'grid' }
    if (!state) return best
    for (let i = start; i < end; i++) {
      const h = state.hours[i + HISTORY_HOURS]
      const kw = h?.load_max_kw
      if (kw !== null && kw !== undefined && kw < best.kw) best = { kw, kind: h.load_max_kind ?? 'grid' }
    }
    return best
  }
  // tryValue: a valid figure typed in the field and not saved yet. The chart
  // shows the plan with it, «До зміни» the plan in force, until «Зберегти»
  // or another selection; it is never part of the draft.
  const tryValue = (() => {
    if (!loadEditing || !canLoad || !active || reviewOpen) return null
    const raw = loadEditing.value.trim()
    const v = parseKw(raw)
    if (v === null || v > loadMost(sel.start, sel.end).kw) return null
    return selectionLoads.every((x) => x === v) ? null : v
  })()
  const tryLoads = tryValue === null || !active ? null : active.loads.map((x, i) => (i >= sel.start && i < sel.end ? tryValue : x))
  const tryHours = () =>
    tryValue === null || !state
      ? undefined
      : Array.from({ length: sel.end - sel.start }, (_, k) => ({ ts: new Date(Date.parse(state.start_hour) + (sel.start + k) * 3600_000).toISOString(), kw: tryValue }))

  // The chart shows the draft itself, with the load being tried if any:
  // there is no other preview.
  const chartModel = working && tryLoads ? { ...working, loads: tryLoads } : working
  const modelKey = state && chartModel ? state.start_hour + '|' + JSON.stringify(chartModel) : ''
  const unchanged = !!chartModel && !!active && same(chartModel, active)
  const ready = unchanged ? state?.result : results.map[modelKey]?.result
  // The power block counts from the plan on the chart: the draft's own
  // reserves while it differs from the applied plan (§10.4 п. 3).
  const draftOffgrid = unchanged ? null : ((results.map[modelKey] ?? results.map[results.last])?.offgrid ?? null)

  useEffect(() => {
    // Read-only shows the plan in force as the server priced it; the
    // preview route is closed to roles without the full control mode.
    if ((readOnly && !tryLoads) || !state || !chartModel || ready) return
    const key = modelKey
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => {
      const req = readOnly
        ? previewLoadPlan(site, tryHours() ?? [], ctrl.signal).then((result) => ({ result, invalid: '', offgrid: undefined }))
        : previewDraft(site, { ...chartModel, start_hour: state.start_hour, base_version: baseVersion, loads_try: tryHours() }, ctrl.signal)
      req
        .then((res) => {
          if (res.invalid) {
            setServerInvalid({ key, text: res.invalid })
            return
          }
          const result = res.result
          if (!result) return
          setResults((r) => {
            const map = Object.keys(r.map).length > 40 ? {} : { ...r.map }
            map[key] = { result, offgrid: res.offgrid }
            return { map, last: key }
          })
        })
        .catch((e) => {
          if (!ctrl.signal.aborted) setError(String(e))
        })
    }, PREVIEW_DEBOUNCE_MS)
    return () => {
      window.clearTimeout(timer)
      ctrl.abort()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [modelKey, site, baseVersion, !!ready, readOnly])

  const invalid = localInvalid || (serverInvalid && serverInvalid.key === modelKey ? serverInvalid.text : '')
  const result = ready ?? results.map[results.last]?.result ?? state?.result ?? null
  const stale = !ready


  // --- actions -----------------------------------------------------------

  const pushHistory = (prev: DeskModel) => setHistory((h) => [...h, clone(prev)].slice(-HISTORY_LIMIT))

  const select = (i: number, shift: boolean) =>
    setSel((s) => {
      const anchor = shift ? s.anchor : i
      return { anchor, inspect: i, start: Math.min(anchor, i), end: Math.max(anchor, i) + 1 }
    })

  // putLoads: «Зберегти», «Очистити» and «↶ Повернути як було» put the planned
  // load in force at once — outside the draft of actions; the server
  // reprices the plan and republishes it (the proposal §5).
  const [lastLoadSave, setLastLoadSave] = useState<{ start: number; end: number; prev: (number | null)[] } | null>(null)
  const [bigOk, setBigOk] = useState<number | null>(null)
  // The message and its «↶» belong to the hours they were said about; a new
  // «Від» drops the figure being typed, a new «До» keeps it.
  const [loadSel, setLoadSel] = useState({ start: sel.start, end: sel.end })
  if (loadSel.start !== sel.start || loadSel.end !== sel.end) {
    setLoadSel({ start: sel.start, end: sel.end })
    setLoadMsg('')
    setLoadIssues([])
    setBigOk(null)
    setLastLoadSave(null)
    if (loadSel.start !== sel.start) setLoadEdit(null)
    else if (loadEdit?.error) setLoadEdit({ ...loadEdit, error: '' })
  }
  // overwrittenText: hours someone else changed after this page read them,
  // run together where the author, time and value are the same.
  const overwrittenText = (list: LoadOverwrite[], t0: number) => {
    if (!clock || !state || !list.length) return ''
    const runs: { a: number; b: number; by: string; at: string; kw: number | null }[] = []
    for (const o of [...list].sort((x, y) => Date.parse(x.ts) - Date.parse(y.ts))) {
      const i = Math.round((Date.parse(o.ts) - t0) / 3600_000)
      const r = runs[runs.length - 1]
      if (r && r.b === i && r.by === o.by && r.at === o.at && r.kw === o.kw) r.b = i + 1
      else runs.push({ a: i, b: i + 1, by: o.by, at: o.at, kw: o.kw })
    }
    return (
      ' Перед цим ' +
      runs.map((r) => spanLabel(clock, r.a, r.b) + ' змінив ' + r.by + ' ' + whenSaved(r.at, state) + (r.kw === null ? ' (була оцінка)' : ' (було ' + fmt(r.kw) + ' кВт)')).join('; ') +
      '.'
    )
  }
  const putLoads = async (start: number, values: (number | null)[], msg: string, keepUndo: boolean) => {
    if (!loadPlan || !active || !state || loadBusy) return
    const t0 = Date.parse(state.start_hour)
    const hours = values.map((kw, k) => ({ ts: new Date(t0 + (start + k) * 3600_000).toISOString(), kw }))
    setLoadBusy(true)
    setLoadMsg('')
    setLoadIssues([])
    try {
      const r = await saveLoadPlan(site, loadPlan.version, hours)
      if (r.status !== 200) {
        setLastLoadSave(null)
        setLoadError('Не вдалося зберегти: відповідь сервера ' + r.status + '. Спробуйте ще раз.')
        return
      }
      if (r.version !== undefined) {
        loadVersion.current = r.version
        seenLoadVersion.current = r.version
      }
      // «↶» puts back what each hour held right before this save, whoever
      // had set it — the server says what that was.
      setLastLoadSave(keepUndo ? { start, end: start + values.length, prev: (r.previous ?? []).map((h) => h.kw) } : null)
      // The figure and its try stay on the chart until the new state is in:
      // nothing flashes back to the old value.
      await load(false)
      setLoadEdit(null)
      setLoadMsg(msg + overwrittenText(r.overwritten ?? [], t0))
      setLoadIssues(r.issues ?? [])
      // The plan in force changed: the reserve for outages follows it.
      reloadOffgrid()
    } catch {
      setLastLoadSave(null)
      setLoadError('Не вдалося зберегти: немає звʼязку із сервером. Спробуйте ще раз.')
    } finally {
      setLoadBusy(false)
    }
  }
  // noEstimateFrom: the first of the hours start..end where the plan takes
  // no estimate (prod: after the last outage) — clearing there leaves the
  // hour unknown and the plan stops at it.
  const noEstimateFrom = (start: number, end: number) => {
    if (!state) return -1
    for (let i = start; i < end; i++) {
      const e = state.hours[i + HISTORY_HOURS]?.load_estimate_kw
      if (e === null || e === undefined) return i
    }
    return -1
  }
  const saveLoad = (clear: boolean) => {
    if (loadBusy) return
    if (!loadPlan) {
      setLoadError('Не вдалося прочитати чинне споживання. Оновіть сторінку.')
      return
    }
    if (!active || !clock || !state) return
    const raw = loadInput.trim()
    const value = clear ? null : parseKw(raw)
    if (!clear && value === null) {
      setLoadError('Введіть споживання у кВт: 0 або додатне число.')
      return
    }
    const when = spanLabel(clock, sel.start, sel.end)
    if (!clear && selectionLoads.every((x) => x === value)) {
      setLoadMsg('Без змін: на ' + when + ' уже ' + fmt(value) + ' кВт.')
      return
    }
    // A slip like 4200 for 420 goes to the controller at once: never more
    // than the site can take, and more than twice the usual asks twice.
    const most = loadMost(sel.start, sel.end)
    if (!clear && (value as number) > most.kw) {
      setLoadError(
        most.kind === 'island'
          ? 'Без мережі обʼєкт може взяти до ' + fmt(most.kw) + ' кВт (острів чи генератор з УЗЕ, разом із СЕС).'
          : most.kind === 'usual'
            ? 'Це в пʼять разів більше, ніж обʼєкт споживав за 7 днів (найбільше — ' + fmt(usualLoad) + ' кВт). Схоже на помилку.'
            : 'Більше, ніж обʼєкт може взяти в ці години: до ' + fmt(most.kw) + ' кВт (імпорт, розряд УЗЕ і прогноз СЕС разом).',
      )
      return
    }
    if (!clear && usualLoad && (value as number) > 2 * usualLoad && bigOk !== value) {
      setBigOk(value)
      setLoadError('Це більше ніж удвічі від того, що обʼєкт споживав за 7 днів (найбільше — ' + fmt(usualLoad) + ' кВт). Якщо це правда, натисніть «Зберегти» ще раз.')
      return
    }
    setBigOk(null)
    const gap = clear ? noEstimateFrom(sel.start, sel.end) : -1
    void putLoads(
      sel.start,
      Array.from({ length: sel.end - sel.start }, () => value),
      (clear
        ? gap < 0
          ? 'Споживання очищено: ' + when + ' — знову оцінка за минулі 7 днів.'
          : 'Споживання очищено: ' + when + '. Оцінки з ' + timeLabel(clock, gap) + ' немає: план там обривається, далі — самоспоживання.'
        : 'Споживання збережено: ' + when + ' — ' + fmt(value) + ' кВт.') +
        (clear && gap >= 0 ? '' : ' План перераховано.') +
        (working && active && !sameModel(working, active) ? ' Дії в чернетці ще не застосовано.' : ''),
      true,
    )
  }
  const undoLoad = () => {
    const u = lastLoadSave
    if (!u || !active || !clock || u.prev.length !== u.end - u.start) return
    void putLoads(u.start, u.prev, 'Споживання повернуто як було: ' + spanLabel(clock, u.start, u.end) + '. План перераховано.', false)
  }

  // stageFields adds the command left in the fields from the review.
  const stageFields = () => {
    if (!working || !pendingFields) return
    pushHistory(working)
    setWorking(clone(pendingFields))
  }

  const undo = () => {
    recent.current = null
    pendingEdit.current = null
    if (!history.length) return
    const prev = history[history.length - 1]
    setHistory((h) => h.slice(0, -1))
    setWorking(active ? { ...prev, loads: active.loads.slice() } : prev)
    setForm(limitsToForm(prev.cfg))
    setStatus('Зміну чернетки скасовано. Графік показує поточний попередній перегляд.')
  }

  const openReview = () => {
    commitPending()
    recent.current = null
    // The review prices what is saved: a figure typed and not saved leaves.
    setLoadEdit(null)
    if (working) setForm(limitsToForm(working.cfg))
    setConfirmIssues('')
    setReviewOpen(true)
    // The load is saved apart from the draft: someone may have changed it
    // since this page read it. The review then prices the draft with it.
    setReviewLoadNote('')
    fetchLoadPlan(site)
      .then((next) => {
        if (!state) return
        if (loadPlan && next.version !== loadPlan.version) {
          loadVersion.current = next.version
          setLoadPlan(next)
          void load(false)
          reloadOffgrid()
        }
        if (seenLoadVersion.current !== null && next.version !== seenLoadVersion.current) {
          seenLoadVersion.current = next.version
          setReviewLoadNote('Споживання змінив ' + next.by + ' ' + whenSaved(next.savedAt, state) + '. Перевірка вже рахує з ним.')
        }
      })
      .catch(() => {})
  }
  const closeReview = () => {
    if (working) setForm(limitsToForm(working.cfg))
    setReviewOpen(false)
  }

  const reviewReserve = (raw: string) => {
    if (!form || !working || !siteInfo) return
    setForm({ ...form, reserve: raw })
    const n = Number(raw)
    const ok = raw.trim() !== '' && Number.isFinite(n) && n >= siteInfo.soc_min_pct && n <= siteInfo.soc_max_pct
    if (ok && n !== working.cfg.reserve_pct) {
      pushHistory(working)
      setWorking({ ...clone(working), cfg: { ...working.cfg, reserve_pct: n } })
    }
  }

  // §10.5 п. 6: the deep floor for one outage goes into the draft and is
  // applied with it, by who may apply the plan.
  const deepDischarge = (r: OutageReserve, on: boolean) => {
    if (!working) return
    pushHistory(working)
    setWorking(withDeep(working, r.start, r.end, on))
  }

  const reviewBlockExport = (on: boolean) => {
    if (!working) return
    pushHistory(working)
    const next = { ...clone(working), cfg: { ...working.cfg, block_export: on } }
    setWorking(next)
    setForm(limitsToForm(next.cfg))
  }

  const editIssue = (i: number) => {
    if (!working) return
    const cmd = working.commands[i]
    let start = i
    let end = i + 1
    if (cmd) {
      while (start > 0 && same(working.commands[start - 1], cmd)) start--
      while (end < FUTURE_HOURS && same(working.commands[end], cmd)) end++
    }
    setSel({ start, end, anchor: start, inspect: start })
    setForm(limitsToForm(working.cfg))
    setScenario(cmd ? cmd.type : 'auto')
    setDirection(cmd?.direction ?? 'discharge')
    setPace(cmd?.charge_pace ?? 'spread')
    if (cmd) setParams((p) => ({ ...p, [cmd.type]: String(cmd.value) }))
    setReviewOpen(false)
  }

  // §2.8 п. 1: «Ввести споживання» selects the estimated hours from the
  // warning's first one, for the load field.
  const enterLoad = (i: number) => {
    // The warning is about the outage hours on the estimate (§12 п. 3):
    // those hours from its first one, not every estimated hour after it.
    let end = i + 1
    while (end < FUTURE_HOURS && offHours.has(end) && result?.hours[end]?.load_estimated) end++
    setSel({ start: i, end, anchor: i, inspect: i })
    setReviewOpen(false)
    // The field gets the cursor: the person types the number at once.
    window.setTimeout(() => document.querySelector<HTMLInputElement>('input[aria-label="Споживання для вибраних годин"]')?.focus(), 50)
  }

  // saveSiteDefaults keeps the site's plan limits (§15.2): the server saves
  // the plan in force on them as a new version and publishes it.
  const saveSiteDefaults = async (c: Constraints): Promise<string> => {
    try {
      const res = await saveDefaults(site, c)
      if (res.status !== 200) return [res.body.invalid, res.body.message].filter(Boolean).join(' ') || 'Не збережено.'
      const next = await fetchDeskState(site)
      const applied = normalizeModel(next.applied.model)
      writeDraft(site, null)
      setHistory([])
      setResults({ map: {}, last: '' })
      setState(next)
      setActive(applied)
      setWorking(clone(applied))
      setForm(limitsToForm(applied.cfg))
      setBaseVersion(next.applied.version)
      setDoneMsg('Типові обмеження збережено · план перераховано й опубліковано, версія ' + res.body.version + '.')
      return ''
    } catch (e) {
      return String(e)
    }
  }

  // currentOnly (§2.8 п. 3): the controller gets the current hour; the
  // rest of the draft stays a draft over the new version.
  const confirm = async (currentOnly = false) => {
    if (!state || !working || !active || !clock) return
    setConfirmBusy(true)
    setConfirmIssues('')
    try {
      const res = await confirmDraft(site, {
        ...working,
        start_hour: state.start_hour,
        base_version: baseVersion,
        cfg_overrides: cfgDiff(working.cfg, state.defaults),
        ...(currentOnly ? { current_only: true } : {}),
      })
      if (res.status === 200 && currentOnly) {
        setNotice(
          'Застосовано поточну годину · версія ' + res.body.version + '. Решта чернетки лишилась чернеткою.' +
            ((res.body.warnings ?? []).length > 0
              ? ' Попередження: ' + (res.body.warnings ?? []).map((x) => issueLine(clock, x)).join('; ')
              : ''),
        )
        const next = await fetchDeskState(site)
        setResults({ map: {}, last: '' })
        setState(next)
        setActive(normalizeModel(next.applied.model))
        setBaseVersion(next.applied.version)
        return
      }
      if (res.status === 200) {
        writeDraft(site, null)
        setHistory([])
        setReviewOpen(false)
        recent.current = null
        const mode = writeMode(status)
        setDoneMsg(
          'Застосовано · версія ' + res.body.version + '. На контролер — до хвилини' +
            (mode === 'writing' ? '; запис у SmartLogger увімкнено, план виконуватиметься на обладнанні.' : mode === 'shadow' ? '; режим shadow — без запису в SmartLogger.' : '.') +
            ((res.body.warnings ?? []).length > 0
              ? ' Попередження: ' + (res.body.warnings ?? []).map((x) => issueLine(clock, x)).join('; ')
              : ''),
        )
        const next = await fetchDeskState(site)
        setResults({ map: {}, last: '' })
        setState(next)
        const applied = normalizeModel(next.applied.model)
        setActive(applied)
        setWorking(clone(applied))
        setForm(limitsToForm(applied.cfg))
        setBaseVersion(next.applied.version)
        return
      }
      if (res.status === 409) {
        setConfirmIssues(res.body.message || 'План змінив інший користувач. Оновіть сторінку.')
        return
      }
      const lines = [res.body.invalid, res.body.message, ...(res.body.issues ?? []).map((x) => issueLine(clock, x))]
      setConfirmIssues(lines.filter(Boolean).join('\n'))
    } catch (e) {
      setConfirmIssues(String(e))
    } finally {
      setConfirmBusy(false)
    }
  }

  // --- chart wiring --------------------------------------------------------

  const chartRef = useRef<HTMLDivElement>(null)
  const dragging = useRef(false)
  const [width, setWidth] = useState(900)
  // A past day replaces the desk view; the draft stays in this component.
  const [pastDay, setPastDay] = useState<string | null>(null)
  const hasState = !!state
  const [factOpen, setFactOpen] = useState(false)
  // Off the grid the command fields give way to why (§10.1); the draft
  // stays editable on demand.
  useEffect(() => {
    const el = chartRef.current
    if (!el) return
    const ro = new ResizeObserver((entries) => {
      const w = entries[0].contentRect.width
      setWidth((prev) => (Math.abs(prev - w) > 1 ? w : prev))
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [hasState, pastDay])

  // hitIndex maps a pointer x to a desk hour of the rendered layout
  // (read only from event handlers — the DOM rect is live there).
  const hitIndex = (l: ChartLayout, clientX: number): number => {
    const el = chartRef.current
    if (!el) return 0
    const r = el.getBoundingClientRect()
    return Math.max(l.first, Math.min(l.first + l.count - 1, l.first + Math.floor((clientX - r.left - l.left) / l.step)))
  }

  // startDrag follows the pointer across the window until release; the
  // layout cannot change mid-drag, so the closure's copy is current.
  const startDrag = (l: ChartLayout) => {
    dragging.current = true
    const move = (e: PointerEvent) => {
      const i = Math.max(0, hitIndex(l, e.clientX))
      setSel((s) => {
        const start = Math.min(s.anchor, i)
        const end = Math.max(s.anchor, i) + 1
        return start === s.start && end === s.end && s.inspect === i ? s : { ...s, start, end, inspect: i }
      })
    }
    const up = () => {
      dragging.current = false
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      window.removeEventListener('pointercancel', up)
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    window.addEventListener('pointercancel', up)
  }

  // startTap: a touch acts on release, and only if the finger stayed put:
  // a finger that moves scrolls the page and changes nothing — not the
  // selection, not the figure being typed, not the action chosen for «До».
  const startTap = (x0: number, y0: number, onTap: () => void) => {
    let moved = false
    const move = (e: PointerEvent) => {
      if (Math.hypot(e.clientX - x0, e.clientY - y0) >= 10) moved = true
    }
    const done = (e: PointerEvent) => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', done)
      window.removeEventListener('pointercancel', cancel)
      if (!moved && Math.hypot(e.clientX - x0, e.clientY - y0) < 10) onTap()
    }
    const cancel = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', done)
      window.removeEventListener('pointercancel', cancel)
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', done)
    window.addEventListener('pointercancel', cancel)
  }

  if (error && !state) return <div className="ctl-notice err">{error}</div>
  if (!state || !active || !working || !form || !cfg || !clock || !result || !siteInfo || !chartModel)
    return <div className="ctl-placeholder">Завантаження пульта…</div>

  const today = localDate(state.now, state.timezone)
  if (pastDay)
    return (
      <div className="dispatch-desk">
        <DeskDay
          site={site}
          date={pastDay}
          maxDate={today}
          timezone={state.timezone}
          onDate={setPastDay}
          onClose={() => setPastDay(null)}
          onOpenReport={onOpenReport}
        />
      </div>
    )

  const hours = state.hours
  const at = (i: number) => hours[i + HISTORY_HOURS]
  const past = historyPoints(hours)
  const pvAt = (i: number) => (i < 0 ? (at(i)?.fact?.pv_kw ?? null) : (at(i)?.pv_kw ?? null))
  const estimateAt = (i: number) => (result.hours[i]?.load_estimated ? (result.hours[i].load_kw ?? null) : null)
  const loadAt = (i: number) => (i < 0 ? (at(i)?.fact?.load_kw ?? null) : (chartModel.loads[i] ?? estimateAt(i)))
  const priceAt = (i: number) => at(i)?.rdn_uah_per_kwh ?? null
  const pointAt = (res: SimResult, i: number): ChartPoint =>
    i < 0 ? (past[i + HISTORY_HOURS] ?? EMPTY_POINT) : pointFromResult(res.hours[i])
  const previewAt = (i: number) => pointAt(result, i)
  const baselineAt = (i: number) => pointAt(state.result, i)
  // The plan the edge follows: in history the one in force at the time,
  // from now on the published one.
  const planAt = (i: number): PlanOverlay | null => planOverlay(at(i)?.plan)
  const reserve = invalid ? working.cfg.reserve_pct : cfg.reserve_pct
  // offgridSpan is the outage under way in desk hours, for the chart.
  const offgridSpan = () => {
    if (!off || !supply || supply.mode === 'unknown' || !supply.mode_since) return undefined
    // §14.9 п.32: the strip ends where the block's count does.
    const hour = (iso: string) => (Date.parse(iso) - Date.parse(state.start_hour)) / 3_600_000
    const now = new Date()
    // §14.10 п.67: from when the grid went.
    const from = hour(supply.off_since ?? supply.mode_since)
    // §13.1 п.25: on the voltage's coming, on the schedule too.
    if (gridBack(supply)) {
      const sec = incomerHeldSec(supply, now) ?? 0
      return { from, to: hour(new Date(now.getTime() - sec * 1000).toISOString()) }
    }
    const end = scheduledEnd(offgrid.advice, now)
    if (end) return { from, to: hour(end) }
    const o = offgrid.advice?.outage
    if (o?.final && o.merged) return { from, to: hour(o.end), unknown: true }
    return { from, to: hour(new Date(now.getTime() + 2 * 3_600_000).toISOString()), unknown: true }
  }
  const first = -HISTORY_HOURS
  const count = HISTORY_HOURS + FUTURE_HOURS
  const visible = Array.from({ length: count }, (_, k) => first + k)
  const modes: ModeGroup[] = []
  for (const i of visible) {
    const st = hourPlanState(active, working, i)
    const last = modes[modes.length - 1]
    if (last && last.key === st.key) last.end = i + 1
    else modes.push({ key: st.key, label: st.label, short: st.short, start: i, end: i + 1 })
  }
  const groups = actionGroups(chartModel, active, working, visible, offHours)
  const chart = buildChartSvg({
    width,
    clock,
    first,
    count,
    series: seriesOf(hidden, !unchanged),
    layout,
    values: true,
    reserve,
    start: sel.start,
    end: sel.end,
    inspectHour: sel.inspect,
    editable: true,
    pvAt,
    loadAt,
    loadEstimatedAt: (i: number) => i >= 0 && !hasValue(chartModel.loads[i]) && !!result.hours[i]?.load_estimated,
    touch: coarsePointer,
    priceAt,
    previewAt,
    baselineAt,
    planAt,
    actions: groups,
    modes,
    offgrid: offgridSpan(),
    gridFrom: off && gridBack(supply) ? { at: 1, label: clockAt(clock, 1) } : undefined,
    outagesPlan: bands,
    pvForecastMiss: !!(state.pv_alarm ?? offgrid.advice?.pv_alarm)?.active,
  })

  // The current hour's command waits while the grid is gone (рішення 03.12.2026).
  const stateAt = (i: number) => {
    const st = hourPlanState(active, working, i)
    if (off && i === 0 && (working.commands[0] || active.commands[0])) {
      st.detail += ' · не виконується: ' + (supply?.mode === 'island' ? 'острів триває' : 'мережі немає')
    }
    return st
  }
  const inspectState = stateAt(sel.inspect)
  const span = spanLabel(clock, sel.start, sel.end)
  const selected = result.hours.slice(sel.start, sel.end)
  const issues = result.issues.filter((x) => x.blocking)
  const startSoc = result.hours[sel.start]?.soc_before_pct ?? null
  const endSoc = result.hours[sel.end - 1]?.soc_pct ?? null
  const selectedSoc = selected.map((h) => h.soc_pct)
  const completeSoc = hasValue(startSoc) && selectedSoc.every(hasValue)
  // resultLine: the hours chosen in one line (the proposal) — SOC at both
  // ends, the lowest if it dips below both, and what the battery does.
  const resultLine = (() => {
    const hs = result.hours.slice(sel.start, sel.end)
    if (!hs.length || hs.some((h) => h.unknown)) return ''
    const a = hs[0].soc_before_pct
    const b = hs[hs.length - 1].soc_pct
    const lo = Math.min(...hs.map((h) => h.soc_pct ?? 100))
    const frac = (h: (typeof hs)[number]) => h.hours ?? 1
    const ch = hs.reduce((v, h) => v + h.charge_kw * frac(h), 0)
    const dis = hs.reduce((v, h) => v + h.discharge_kw * frac(h), 0)
    const parts = ['SOC ' + fmt(a) + ' → ' + fmt(b) + '%' + (hasValue(a) && hasValue(b) && lo < Math.min(a, b) - 0.5 ? ', мін. ' + fmt(lo) + '%' : '')]
    const cmd = chartModel.commands[sel.start]
    if (cmd && cmd.type === 'target') parts.push('ціль ' + fmt(cmd.value) + '%')
    parts.push(ch > 0.5 ? 'заряд УЗЕ ' + fmt(ch) + ' кВт·год' : dis > 0.5 ? 'розряд УЗЕ ' + fmt(dis) + ' кВт·год' : 'УЗЕ без заряду й розряду')
    const at = hs.find((h) => h.target_at !== undefined)?.target_at
    if (at !== undefined) {
      const t = new Date(Date.parse(state.start_hour) + at * 3_600_000)
      parts.push('ціль о ' + new Intl.DateTimeFormat('uk-UA', { hour: '2-digit', minute: '2-digit', timeZone: state.timezone }).format(t))
    }
    return parts.join(' · ')
  })()
  const previewPending = !invalid && !same(working, previewModel)
  const neutralStatus = same(working, active)
    ? state.applied.version > 0
      ? 'Показано чинний план · версія ' + state.applied.version + '.'
      : 'Показано чинний план · AUTO, підтверджених версій ще немає.'
    : 'У чернетці є незастосовані зміни.'
  void statusState
  void neutralStatus
  void previewPending
  const pendingText =
    pendingFields && scenario !== 'none'
      ? (scenario === 'auto'
          ? scenarioNames.auto
          : commandDesc({
              type: scenario,
              value: Number(paramRaw),
              direction: scenario === 'fixed' ? direction : undefined,
              charge_pace: scenario === 'target' ? pace : undefined,
            })) +
        ' · ' +
        span
      : ''

  const review = reviewGroups(active, working)
  const deepChanged = !same(active.deep_discharge ?? [], working.deep_discharge ?? [])
  const draftCount = review.commands.length + (review.cfgChanged ? 1 : 0) + (deepChanged ? 1 : 0)
  const changesWord = (n: number) => (n % 10 === 1 && n % 100 !== 11 ? 'зміна' : n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 12 || n % 100 > 14) ? 'зміни' : 'змін')
  const reviewResult = reviewOpen ? result : null
  const reviewBlockers = reviewResult ? reviewResult.issues.filter((x) => x.blocking) : []
  const reviewWarnings = reviewResult ? reviewResult.issues.filter((x) => !x.blocking) : []
  const reviewReserveError =
    form.reserve.trim() === '' || !(Number(form.reserve) >= siteInfo.soc_min_pct && Number(form.reserve) <= siteInfo.soc_max_pct)
      ? 'Резерв SOC має бути від ' + fmt(siteInfo.soc_min_pct) + '% до ' + fmt(siteInfo.soc_max_pct) + '%.'
      : ''
  const canConfirm = reviewOpen && !stale && !same(active, working) && reviewBlockers.length === 0 && !reviewReserveError && !confirmBusy
  const canCurrentOnly =
    reviewOpen &&
    !stale &&
    !confirmBusy &&
    reviewBlockers.length > 0 &&
    reviewBlockers.every((x) => x.hour !== 0) &&
    (!same(active.commands[0], working.commands[0]) || !same(active.loads[0], working.loads[0]))

  const dropped = (state.dropped ?? []).join('; ')
  const viewer = readOnly && !canLoad
  return (
    <div className="dispatch-desk">
      <Toasts>
        {notice && <Toast onClose={() => setNotice('')}>{notice}</Toast>}
        {dropped && dropped !== droppedSeen && <Toast onClose={() => setDroppedSeen(dropped)}>Графік відключень змінився: {dropped}.</Toast>}
        {error && (
          <Toast err onClose={() => setError('')}>
            {error}
          </Toast>
        )}
      </Toasts>
      {/* An operator who only watches works in real time: no past day, no
          day report, no plan and fact (the owner's ask, 09.12.2026). */}
      {(!viewer || !state.start_soc_known) && (
        <div className="d-heading">
          <div>
            {!state.start_soc_known && (
              <p className="d-small">Немає свіжої телеметрії заряду: план рахує від {Math.round(state.start_soc_pct)}% — середина вікна SOC.</p>
            )}
          </div>
          {!viewer && (
        <div className="d-row">
          <PeriodPicker
            preset="day"
            anchor={dateFromISO(today)}
            onChange={(d) => {
              const iso = isoFromDate(d)
              if (iso < today) setPastDay(iso)
            }}
          />
          {onOpenReport && (
            <button type="button" onClick={() => onOpenReport(today)}>
              Звіт за день
            </button>
          )}
          <button type="button" aria-pressed={factOpen} onClick={() => setFactOpen((v) => !v)}>
            План і факт без мережі
          </button>
        </div>
          )}
        </div>
      )}
      <LivePowerBlock
        site={site}
        status={status}
        timeZone={state.timezone}
        data={offgrid}
        draft={draftOffgrid}
        pvAlarm={state.pv_alarm}
        onDeepDischarge={readOnly ? undefined : deepDischarge}
        onOpenSystem={canOpenSystem ? openSystem : undefined}
      />
      {factOpen && <OffgridFact site={site} onClose={() => setFactOpen(false)} />}

      <section
        className={'d-workspace' + (reviewOpen ? ' d-reviewing' : '') + (readOnly && !canLoad ? ' d-readonly' : '')}
        aria-label="Контекст і швидке керування"
      >
        <div className="d-context">
          <ChartToolbar
            stale={stale}
            layout={layout}
            onLayout={setLayout}
            hidden={hidden}
            onToggle={toggleLine}
            onShowAll={showAllLines}
            canLayout={false}
            showBefore={!unchanged}
            delivery={deliveryLine({
              version: state.applied.version,
              confirmedAt: state.applied.confirmed_at,
              manifest: status?.manifest && {
                state: status.manifest.state,
                note: status.manifest.payload?.note,
                issuedAt: status.manifest.issued_at,
                appliedAt: status.manifest.applied_at,
              },
              now: new Date(state.now),
              clock: (iso) => when(iso, state.timezone, state.now),
            })}
            margin={result.hours.some((h) => (h.margin_kw ?? 0) > 0.05)}
          />
          <div
            ref={chartRef}
            className="d-chart"
            role="img"
            aria-label={
              'Керування УЗЕ. ' +
              (completeSoc
                ? 'SOC: ' + fmt(startSoc) + '% на початку вибраного інтервалу, ' + fmt(endSoc) + '% наприкінці.'
                : 'Прогноз SOC для вибраного інтервалу відсутній: споживання або ціна РДН задані не для всіх попередніх годин.') +
              ' Горизонт ' + spanLabel(clock, first, first + count) + '. Минуле не редагується.'
            }
            onPointerDown={(e) => {
              if (!(e.target as Element).closest('[data-brush]') || e.button !== 0) return
              const touch = e.pointerType !== 'mouse'
              // Leaving the hours: the typed figure goes in, «До» no longer
              // stretches the last action. On a touch screen — on release.
              const leave = () => {
                commitPending()
                recent.current = null
                pendingChoice.current = null
              }
              const i = hitIndex(chart, e.clientX)
              if (i < 0) {
                const look = () => {
                  leave()
                  setSel((s) => ({ ...s, inspect: i }))
                }
                if (touch) startTap(e.clientX, e.clientY, look)
                else look()
                return
              }
              // A tap or click on an action in the row «Дія» takes all its
              // hours (the proposal): the action is open in one tap.
              const box = chartRef.current?.getBoundingClientRect()
              const yy = box ? e.clientY - box.top : -1
              const g =
                chart.actionTop >= 0 && yy >= chart.actionTop && yy <= chart.actionBottom ? groups.find((x) => i >= x.start && i < x.end) : undefined
              const span = g && (g.cmd || g.status !== 'auto' || g.offgrid) ? { start: g.start, end: g.end } : null
              const take = () => {
                leave()
                setSel(span ? { ...span, anchor: span.start, inspect: i } : { start: i, end: i + 1, anchor: i, inspect: i })
              }
              // Touch: the hour is taken when the finger is lifted without
              // moving (under 10 px); a moving finger only scrolls the page.
              // The end of a span is set in «До», a miss is mended by «‹ ›»
              // (the proposal §7).
              if (touch) {
                startTap(e.clientX, e.clientY, take)
                return
              }
              if (span) {
                take()
                return
              }
              leave()
              select(i, e.shiftKey)
              startDrag(chart)
            }}
            onPointerMove={(e) => {
              if (dragging.current || !(e.target as Element).closest('[data-brush]')) return
              const i = hitIndex(chart, e.clientX)
              setSel((s) => (s.inspect === i ? s : { ...s, inspect: i }))
            }}
            dangerouslySetInnerHTML={{ __html: chart.svg }}
          />
        </div>

        {(!readOnly || canLoad) && (
          <aside className="d-command" aria-label={readOnly ? 'Планове споживання' : 'Параметри ручної команди'}>
            <div className="d-edit">
              <IntervalHead
                clock={clock}
                span={span}
                start={sel.start}
                end={sel.end}
                onStart={(start) => {
                  commitPending()
                  recent.current = null
                  const end = Math.max(sel.end, start + 1)
                  setSel({ start, end, anchor: start, inspect: start })
                }}
                onEnd={(end) => {
                  commitPending()
                  const start = Math.min(sel.start, end - 1)
                  setSel({ start, end, anchor: start, inspect: start })
                  moveRecent(start, end)
                }}
                onShift={
                  coarsePointer
                    ? (by) => {
                        // Like a new «Від»: other hours, the draft as it is.
                        commitPending()
                        recent.current = null
                        pendingChoice.current = null
                        const len = sel.end - sel.start
                        const start = Math.max(0, Math.min(FUTURE_HOURS - len, sel.start + by))
                        setSel({ start, end: start + len, anchor: start, inspect: start })
                      }
                    : undefined
                }
              />

              {canLoad && (
                <ConsumptionEditor
                  value={loadInput}
                  hint={(() => {
                    // What is in force in the hours chosen, in words: what
                    // was entered, the estimate where the plan takes one, and
                    // «не задано» where it takes none (prod: after the last outage).
                    const span = (xs: number[]) => (Math.min(...xs) === Math.max(...xs) ? fmt(xs[0]) : fmt(Math.min(...xs)) + '–' + fmt(Math.max(...xs)))
                    const own = selectionLoads.filter(hasValue)
                    const rest = Array.from({ length: sel.end - sel.start }, (_, k) => sel.start + k).filter((i) => !hasValue(active.loads[i]))
                    const est = rest.map((i) => state.hours[i + HISTORY_HOURS]?.load_estimate_kw).filter(hasValue) as number[]
                    const none = rest.length - est.length
                    const zero = ' 0 — споживання немає.'
                    if (own.length && !rest.length) return (uniformLoad ? 'Задано ' + fmt(own[0]) + ' кВт.' : 'Різні: ' + span(own) + ' кВт.') + zero
                    const restText = (est.length ? 'оцінка ≈ ' + span(est) + ' кВт' : '') + (est.length && none ? ', ' : '') + (none ? 'не задано' : '')
                    if (own.length) return 'Різні: задано ' + span(own) + ' кВт, решта — ' + restText + '.' + zero
                    if (est.length && !none) return 'Зараз — оцінка ≈ ' + span(est) + ' кВт: середнє за минулі 7 днів, на графіку пунктиром.' + zero
                    if (est.length) return 'Зараз — оцінка ≈ ' + span(est) + ' кВт, а з ' + timeLabel(clock, noEstimateFrom(sel.start, sel.end)) + ' — не задано: там плану немає.' + zero
                    return 'Не задано. Оцінки тут немає, тож плану тут немає — самоспоживання.' + zero
                  })()}
                  trying={tryValue !== null && !loadBusy}
                  canClear={selectionLoads.some(hasValue)}
                  clearLabel={
                    noEstimateFrom(sel.start, sel.end) < 0
                      ? 'Очистити — повернути оцінку за 7 днів'
                      : 'Очистити — оцінки тут немає, план обірветься о ' + timeLabel(clock, noEstimateFrom(sel.start, sel.end))
                  }
                  issues={loadIssues.map((x) => issueLine(clock, x))}
                  error={loadError}
                  onChange={(v) => {
                    setLoadInput(v)
                    setLoadMsg('')
                    setBigOk(null)
                  }}
                  onSave={() => saveLoad(false)}
                  onClear={() => saveLoad(true)}
                  busy={loadBusy}
                  message={loadMsg}
                  onUndo={lastLoadSave ? undoLoad : undefined}
                  marginPct={
                    offgrid.reserve?.settings.apply && Array.from({ length: sel.end - sel.start }, (_, k) => sel.start + k).some((i) => offHours.has(i))
                      ? offgrid.reserve.settings.outage_error_margin_pct
                      : undefined
                  }
                />
              )}
              {readOnly && resultLine && (
                <p className="d-result-line" aria-live="polite">
                  {resultLine}
                </p>
              )}
            </div>
            {!readOnly && (
            <>
            <div className="d-edit d-edit-actions">

              <CommandFields
                site={siteInfo}
                exportCapKw={cfg.export_cap_kw}
                scenario={scenario}
                onScenario={chooseScenario}
                param={paramRaw}
                onParam={(value) => {
                  setParams((p) => ({ ...p, [scenario]: value }))
                  pendingEdit.current = { start: sel.start, end: sel.end, type: scenario, raw: value }
                }}
                onParamCommit={commitPending}
                paramPlaceholder={scenario !== 'none' ? 'напр. ' + fmt(defaultParams[scenario as CommandType]) : ''}
                limitText={
                  scenario === 'target'
                    ? 'від ' + fmt(siteInfo.soc_min_pct) + ' до ' + fmt(siteInfo.soc_max_pct) + '%'
                    : scenario === 'cap'
                      ? 'загальний імпорт обʼєкта, до ' + fmt(siteInfo.import_kw) + ' кВт'
                      : scenario === 'export'
                        ? 'до ' + fmt(Math.min(siteInfo.discharge_kw, cfg.export_cap_kw ?? 0)) + ' кВт'
                        : 'до ' + fmt(Math.max(siteInfo.charge_kw, siteInfo.discharge_kw)) + ' кВт'
                }
                direction={direction}
                onDirection={chooseDirection}
                pace={pace}
                onPace={choosePace}
                closed={gate.closed}
                note={gate.note}
                mixed={!selUniform && scenario === 'none'}
              />

              <CommandPreview
                invalid={invalid}
                line={resultLine}
                issues={issues}
                clock={clock}
                commands={chartModel.commands}
                start={sel.start}
                end={sel.end}
              />
            </div>
            <div className="d-footer">
              {sameModel(active, working) ? (
                doneMsg ? (
                  <span className="d-small d-status d-saved" aria-live="polite">
                    {doneMsg}
                  </span>
                ) : null
              ) : (
                <>
                  <span className="d-small d-status" aria-live="polite">
                    Чернетка: {draftCount} {changesWord(draftCount)}
                  </span>
                  <button type="button" className="d-quiet d-undo" disabled={!history.length} onClick={undo} aria-label="Скасувати останню зміну чернетки">
                    <Ic n="undo" />
                    Скасувати
                  </button>
                  <button type="button" className="d-primary" onClick={openReview}>
                    Переглянути чернетку →
                  </button>
                </>
              )}
            </div>

            {reviewOpen && (
              <ReviewPanel
                clock={clock}
                socMinPct={siteInfo.soc_min_pct}
                socMaxPct={siteInfo.soc_max_pct}
                reserve={form.reserve}
                reserveError={reviewReserveError}
                onReserve={reviewReserve}
                working={working}
                onBlockExport={reviewBlockExport}
                review={review}
                result={reviewResult}
                hours={hours}
                blockers={reviewBlockers}
                warnings={reviewWarnings}
                confirmIssues={confirmIssues}
                canConfirm={canConfirm}
                confirmBusy={confirmBusy}
                stale={stale}
                pendingFields={pendingText}
                onStageFields={stageFields}
                writeMode={writeMode(status)}
                onClose={closeReview}
                onEditIssue={editIssue}
                onEnterLoad={enterLoad}
                onConfirm={() => void confirm()}
                onConfirmCurrent={canCurrentOnly ? () => void confirm(true) : undefined}
                loadNote={reviewLoadNote}
                deepNote={deepChanged ? ((working.deep_discharge ?? []).length > (active.deep_discharge ?? []).length ? 'Дозволити розряд нижче 20 % на відключення' : 'Зняти дозвіл розряду нижче 20 %') : ''}
              />
            )}
            </>
            )}
          </aside>
        )}

        {/* Under the chart on a wide screen, under the panel on a narrow
            one: the panel stays next to the chart (the proposal §5). */}
        <div className="d-inspect-area">
          <ChartNotes
            series={series}
            overflow={chart.overflow}
            clock={clock}
            span={span}
            startSoc={startSoc}
            endSoc={endSoc}
            selectedSoc={selectedSoc}
            completeSoc={completeSoc}
            reserve={reserve}
            margin={result.hours.some((h) => (h.margin_kw ?? 0) > 0.05)}
            showSoc={readOnly && !canLoad}
            hasManual={groups.some((g) => g.status === 'manual')}
            hasDraft={groups.some((g) => g.status === 'draft')}
            flowLegend={false}
            onPick={(g) => {
              commitPending()
              recent.current = null
              pendingChoice.current = null
              setSel({ start: g.start, end: g.end, anchor: g.start, inspect: g.start })
            }}
          />
          {!readOnly && (
            <ConstraintsPanel
              site={siteInfo}
              form={form}
              onForm={setForm}
              cfg={cfg}
              defaultReserve={state.defaults.reserve_pct}
              changed={!same(active.cfg, working.cfg)}
              onCommit={commitCfg}
              outageRules={outageRules}
              defaults={state.defaults_saved ? state.defaults : undefined}
              defaultsSeed={state.defaults_saved ? state.defaults : active.cfg}
              overrides={state.defaults_saved ? ((state.applied.cfg_overrides ?? cfgDiff(active.cfg, state.defaults)) as CfgField[]) : []}
              onSaveDefaults={readOnly ? undefined : saveSiteDefaults}
              saveBlocked={draftCount > 0 ? 'Спершу застосуйте або скасуйте чернетку.' : ''}
            />
          )}
          {/* The hours differ in how many lines their details take: every
              hour's details sit in one cell, hidden but the chosen one, so
              the cell is as tall as the tallest and nothing below moves
              while the pointer or a finger goes over the chart. */}
          <div className="d-inspect-stack">
            {[sel.inspect, ...Array.from({ length: count }, (_, k) => first + k)].map((i, k) => {
              const ghost = k > 0
              const inspector = (
                <Inspector
                  clock={clock}
                  i={i}
                  point={previewAt(i)}
                  pv={pvAt(i)}
                  load={loadAt(i)}
                  price={priceAt(i)}
                  buy={at(i)?.buy_uah_per_kwh ?? null}
                  sell={at(i)?.sell_uah_per_kwh ?? null}
                  plan={planAt(i)}
                  state={ghost ? stateAt(i) : inspectState}
                  series={series}
                  full={!readOnly}
                  onStep={
                    coarsePointer && readOnly && !canLoad
                      ? (by) => setSel((s) => ({ ...s, inspect: Math.max(first, Math.min(first + count - 1, s.inspect + by)) }))
                      : undefined
                  }
                  canPrev={i > first}
                  canNext={i < first + count - 1}
                  estimated={i >= 0 && !hasValue(active.loads[i]) && !!result.hours[i]?.load_estimated}
                />
              )
              return ghost ? (
                <div key={i} className="d-inspect-ghost" aria-hidden="true">
                  {inspector}
                </div>
              ) : (
                <div key="live">{inspector}</div>
              )
            })}
          </div>

        </div>
      </section>

      {/* Who changes what (ems_plan_block_client.md §4): a quiet line at the
          bottom, so the tablet's screen opens on the plan, not on a bar. */}
      {readOnly && (
        <p className="d-small d-role-note">
          {canLoad
            ? 'Тут ви задаєте очікуване споживання. Дії УЗЕ змінюють інженер-керування й адміністратор.'
            : 'Лише перегляд: споживання задають «Планування споживання», інженер-керування й адміністратор; дії УЗЕ — інженер-керування й адміністратор.'}
        </p>
      )}
      <AppliedBar
        state={state}
        status={status}
        clock={clock}
        loadNote={
          loadPlan && loadPlan.loads.some(hasValue)
            ? 'споживання збережено ' + when(loadPlan.savedAt, state.timezone, state.now) + ' · ' + loadPlan.by
            : 'споживання — оцінка за 7 днів'
        }
      />
      <DeskFootnotes tariffs={state.tariffs} estimateAll={state.hours.filter((h) => h.offset >= 0).every((h) => hasValue(h.load_estimate_kw))} />
    </div>
  )
}

// LivePowerBlock owns the 1 s /current poll of the flow side, so the
// tick re-renders the power block alone, not the desk and its chart.
function LivePowerBlock({
  site,
  status,
  ...rest
}: { site: string } & Omit<ComponentProps<typeof PowerBlock>, 'flow'>) {
  const liveFlow = useLiveFlow(site)
  const flow = useMemo(() => ({ ...liveFlow, commands: flowCommands(status) }), [liveFlow, status])
  return <PowerBlock status={status} flow={flow} {...rest} />
}

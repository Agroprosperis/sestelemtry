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
import { AppliedBar } from './AppliedBar'
import { OffgridFact } from './OffgridFact'
import { PowerBlock } from './PowerBlock'
import { gridBack, incomerHeldSec, intervalGate, offTheGrid, outageBands, outageHours, scheduledEnd } from './power'
import { closedScenarios } from './supply'
import { useOffgrid } from './useOffgrid'
import { manifestVersion } from './applied'
import { buildChartSvg, type ChartLayout, type ModeGroup, type SeriesToggles } from './chartSvg'
import { PeriodPicker } from '../dashboard/components/PeriodPicker'
import { ChartNotes, ChartToolbar, type ChartLayoutMode } from './ChartParts'
import { CommandFields, CommandHelp, CommandPreview, IntervalHead, LoadEditor } from './CommandEditor'
import { ConstraintsPanel } from './ConstraintsPanel'
import { DeskDay } from './DeskDay'
import { DeskFootnotes } from './DeskFootnotes'
import { HISTORY_LIMIT, cfgToForm, formToCfg, readDraft, writeDraft, type CfgForm, type Selection } from './deskDraft'
import { Inspector } from './Inspector'
import { ReviewPanel } from './ReviewPanel'
import { confirmDraft, fetchDeskState, previewDraft, type ChargePace, type CommandType, type DeskState, type SimResult } from './dispatchClient'
import type { OffgridPlan, OutageReserve } from './offgridClient'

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
  makeClock,
  normalizeModel,
  planOverlay,
  pointFromResult,
  reviewGroups,
  same,
  scenarioNames,
  shiftModel,
  timeLabel,
  withDeep,
  type ChartPoint,
  type Clock,
  type DeskModel,
  type DeskScenario,
  type PlanOverlay,
} from './model'
import { commandOutcome } from './outcome'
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
}

const STATE_REFRESH_MS = 5 * 60_000
const PREVIEW_DEBOUNCE_MS = 250
const PREVIEW_PENDING = 'Попередній перегляд · ці зміни ще не додано у чернетку.'

// fieldsKeyOf identifies what the command fields hold: an action's
// message stays until the operator touches the fields or the selection.
const fieldsKeyOf = (
  scenario: DeskScenario,
  param: string,
  direction: 'charge' | 'discharge',
  sel: Selection,
  form: CfgForm | null,
  reviewOpen: boolean,
  pace: ChargePace = 'spread',
) => JSON.stringify([scenario, param, direction, sel.start, sel.end, form, reviewOpen, pace])

export function DispatchDesk({ site, onOpenReport, readOnly = false, status = null }: Props) {
  const [state, setState] = useState<DeskState | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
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
  const [form, setForm] = useState<CfgForm | null>(null)
  const [series, setSeries] = useState<SeriesToggles>({
    price: true,
    pv: true,
    load: true,
    grid: true,
    bess: true,
    soc: true,
    before: false,
    plan: true,
  })
  const [layout, setLayout] = useState<ChartLayoutMode>('split')
  const [reviewOpen, setReviewOpen] = useState(false)
  const paramRaw = scenario === 'none' ? '' : params[scenario]
  // An action's message stays until the operator touches the fields or
  // the selection again (the mockup overwrites it on the next render).
  const fieldsKey = fieldsKeyOf(scenario, paramRaw, direction, sel, form, reviewOpen, pace)
  const [statusState, setStatusState] = useState<{ text: string; key: string | null }>({ text: '', key: null })
  const setStatus = useCallback((text: string) => setStatusState({ text, key: fieldsKey }), [fieldsKey])
  const [loadEdit, setLoadEdit] = useState<{ key: string; value: string; error: string } | null>(null)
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
          const restored = shiftModel(normalizeModel(saved.working), shift)
          setWorking(restored)
          setHistory((saved.history ?? []).map((h) => shiftModel(normalizeModel(h), shift)))
          setForm(cfgToForm(restored.cfg))
          if (!same(restored, applied)) setNotice('Відновлено незбережену чернетку з цього браузера.')
        } else {
          if (saved) setNotice('Збережену чернетку скинуто: план змінився (версія ' + next.applied.version + ').')
          setWorking(clone(applied))
          setHistory([])
          setForm(cfgToForm(applied.cfg))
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
          setForm(cfgToForm(applied.cfg))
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
  const load = useCallback(
    (initial: boolean) =>
      fetchDeskState(site)
        .then((next) => {
          if (!mounted.current) return
          setError('')
          applyState(next, initial)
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

  // --- derived model -----------------------------------------------------

  const clock: Clock | null = useMemo(() => (state ? makeClock(state.start_hour, state.timezone) : null), [state])
  const cfg = useMemo(() => (form ? formToCfg(form) : null), [form])
  const siteInfo = state?.site ?? null
  const cfgError = siteInfo && cfg && form ? constraintsError(siteInfo, cfg, form.reserve, form.importCap) : ''
  const cmdError = siteInfo && cfg && scenario !== 'none' ? commandError(siteInfo, cfg, scenario, paramRaw, direction) : ''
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
    () => intervalGate(sel.start, sel.end, offHours, offNow, closedScenarios(status), (i) => (clock ? timeLabel(clock, i) : String(i))),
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
  const chartModel = localInvalid ? working : previewModel
  const modelKey = state && chartModel ? state.start_hour + '|' + JSON.stringify(chartModel) : ''
  const unchanged = !!chartModel && !!active && same(chartModel, active)
  const ready = unchanged ? state?.result : results.map[modelKey]?.result
  // The power block counts from the plan on the chart: the draft's own
  // reserves while it differs from the applied plan (§10.4 п. 3).
  const draftOffgrid = unchanged ? null : ((results.map[modelKey] ?? results.map[results.last])?.offgrid ?? null)

  useEffect(() => {
    // Read-only shows the plan in force as the server priced it; the
    // preview route is closed to roles without the full control mode.
    if (readOnly || !state || !chartModel || ready) return
    const key = modelKey
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => {
      previewDraft(site, { ...chartModel, start_hour: state.start_hour, base_version: baseVersion }, ctrl.signal)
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

  // The load field follows the selection (the mockup's syncLoadEditor):
  // a typed value lives only until the selection or its loads change.
  const selectionLoads = working ? working.loads.slice(sel.start, sel.end) : []
  const uniformLoad = selectionLoads.every((v) => v === selectionLoads[0])
  const loadKey = sel.start + '-' + sel.end + '|' + JSON.stringify(selectionLoads)
  const loadEditing = loadEdit && loadEdit.key === loadKey ? loadEdit : null
  const loadInput = loadEditing
    ? loadEditing.value
    : uniformLoad && selectionLoads[0] !== null && selectionLoads[0] !== undefined
      ? String(selectionLoads[0])
      : ''
  const loadError = loadEditing?.error ?? ''
  const setLoadInput = (value: string) => setLoadEdit({ key: loadKey, value, error: '' })
  const setLoadError = (error: string) => setLoadEdit({ key: loadKey, value: loadInput, error })

  // --- actions -----------------------------------------------------------

  const pushHistory = (prev: DeskModel) => setHistory((h) => [...h, clone(prev)].slice(-HISTORY_LIMIT))

  const select = (i: number, shift: boolean) =>
    setSel((s) => {
      const anchor = shift ? s.anchor : i
      return { anchor, inspect: i, start: Math.min(anchor, i), end: Math.max(anchor, i) + 1 }
    })

  const stageLoad = (clear: boolean) => {
    if (!working || !clock) return
    const raw = loadInput.trim()
    const value = clear ? null : Number(raw.replace(',', '.'))
    if (!clear && (raw === '' || !Number.isFinite(value) || (value as number) < 0)) {
      setLoadError('Введіть споживання у кВт: 0 або додатне число.')
      return
    }
    const next = clone(working)
    for (let i = sel.start; i < sel.end; i++) next.loads[i] = value
    if (!same(next, working)) {
      pushHistory(working)
      setWorking(next)
    }
    setStatus(
      'Споживання ' + timeLabel(clock, sel.start) + '–' + timeLabel(clock, sel.end) + ' ' + (clear ? 'очищено' : 'додано') +
        ' у чернетку. Команду УЗЕ не змінено.',
    )
  }

  // After «У чернетку» the fields go back to «Нічого не змінювати»: the
  // chart shows the draft, not a preview of the same command again.
  const stage = () => {
    if (invalid || !working || !previewModel || !clock) return
    if (!same(working, previewModel)) {
      pushHistory(working)
      setWorking(clone(previewModel))
    }
    setScenario('none')
    setStatusState({
      text: 'У чернетці: ' + timeLabel(clock, sel.start) + '–' + timeLabel(clock, sel.end) + '. Можна додавати інші команди або переглянути чернетку.',
      key: fieldsKeyOf('none', '', direction, sel, form, reviewOpen),
    })
  }

  // stageFields adds the command left in the fields from the review.
  const stageFields = () => {
    if (!working || !pendingFields) return
    pushHistory(working)
    setWorking(clone(pendingFields))
    setScenario('none')
  }

  const stageConstraints = () => {
    if (cfgError || !working || !cfg) return
    if (!same(cfg, working.cfg)) {
      pushHistory(working)
      setWorking({ ...clone(working), cfg: clone(cfg) })
    }
    setReviewOpen(true)
    setStatus('Обмеження додано у чернетку. Команди в годинах збережені.')
  }

  const undo = () => {
    if (!history.length) return
    const prev = history[history.length - 1]
    setHistory((h) => h.slice(0, -1))
    setWorking(prev)
    setForm(cfgToForm(prev.cfg))
    setStatus('Зміну чернетки скасовано. Графік показує поточний попередній перегляд.')
  }

  const openReview = () => {
    if (working) setForm(cfgToForm(working.cfg))
    setConfirmIssues('')
    setReviewOpen(true)
  }
  const closeReview = () => {
    if (working) setForm(cfgToForm(working.cfg))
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
    setForm(cfgToForm(next.cfg))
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
    setForm(cfgToForm(working.cfg))
    setScenario(cmd ? cmd.type : 'auto')
    setDirection(cmd?.direction ?? 'discharge')
    setPace(cmd?.charge_pace ?? 'spread')
    if (cmd) setParams((p) => ({ ...p, [cmd.type]: String(cmd.value) }))
    setReviewOpen(false)
  }

  // §2.8 п. 1: «Ввести споживання» selects the estimated hours from the
  // warning's first one, for the load field.
  const enterLoad = (i: number) => {
    let end = i + 1
    while (end < FUTURE_HOURS && result?.hours[end]?.load_estimated) end++
    setSel({ start: i, end, anchor: i, inspect: i })
    setScenario('none')
    setReviewOpen(false)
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
        setScenario('none')
        const mode = writeMode(status)
        setNotice(
          'Застосовано · версія ' + res.body.version + '. План опубліковано на edge' +
            (res.body.publish?.manifest_id ? ' (' + res.body.publish.manifest_id + ')' : '') +
            (mode === 'writing'
              ? ': IoT2050 пише в SmartLogger, план виконуватиметься на обладнанні.'
              : mode === 'shadow'
                ? ', режим shadow — без запису в SmartLogger.'
                : '.') +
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
        setForm(cfgToForm(applied.cfg))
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
  const chart = buildChartSvg({
    width,
    clock,
    first,
    count,
    series,
    layout,
    values: true,
    reserve,
    start: sel.start,
    end: sel.end,
    inspectHour: sel.inspect,
    editable: true,
    pvAt,
    loadAt,
    priceAt,
    previewAt,
    baselineAt,
    planAt,
    actions: actionGroups(chartModel, active, working, visible, offHours),
    modes,
    offgrid: offgridSpan(),
    outagesPlan: bands,
    pvForecastMiss: !!(state.pv_alarm ?? offgrid.advice?.pv_alarm)?.active,
  })

  // The current hour's command waits while the grid is gone (рішення 03.12.2026).
  const inspectState = hourPlanState(active, working, sel.inspect)
  if (off && sel.inspect === 0 && (working.commands[0] || active.commands[0])) {
    inspectState.detail += ' · не виконується: ' + (supply?.mode === 'island' ? 'острів триває' : 'мережі немає')
  }
  const span = timeLabel(clock, sel.start) + '–' + timeLabel(clock, sel.end)
  const selected = result.hours.slice(sel.start, sel.end)
  const knownLoads = chartModel.loads.slice(sel.start, sel.end).every(hasValue)
  const mean = (xs: (number | null)[]) => xs.slice(sel.start, sel.end).reduce<number>((v, x) => v + (x ?? 0), 0) / (sel.end - sel.start)
  const futurePv = Array.from({ length: FUTURE_HOURS }, (_, i) => at(i)?.pv_kw ?? 0)
  const prices = Array.from({ length: FUTURE_HOURS }, (_, i) => at(i)?.rdn_uah_per_kwh).slice(sel.start, sel.end).filter(hasValue)
  const issues = result.issues.filter((x) => x.blocking)
  const startSoc = result.hours[sel.start]?.soc_before_pct ?? null
  const endSoc = result.hours[sel.end - 1]?.soc_pct ?? null
  const selectedSoc = selected.map((h) => h.soc_pct)
  const completeSoc = hasValue(startSoc) && selectedSoc.every(hasValue)
  const outcome = commandOutcome(clock, result, chartModel, hours, scenario, paramRaw, direction, sel.start, sel.end)
  const previewPending = !invalid && !same(working, previewModel)
  const neutralStatus = same(working, active)
    ? state.applied.version > 0
      ? 'Показано чинний план · версія ' + state.applied.version + '.'
      : 'Показано чинний план · AUTO, підтверджених версій ще немає.'
    : 'У чернетці є незастосовані зміни.'
  const statusLine =
    statusState.key === fieldsKey && statusState.text ? statusState.text : previewPending ? PREVIEW_PENDING : neutralStatus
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

  const startSummary =
    'Заряд ' + Math.round(state.start_soc_pct) + '\u00a0%' + (state.start_soc_known ? '' : ' (немає свіжої телеметрії — середина вікна)') + ' · ' +
    fmt(siteInfo.capacity_kwh) + ' кВт·год · потужність УЗЕ за паспортом до ' + fmt(Math.max(siteInfo.charge_kw, siteInfo.discharge_kw)) + ' кВт'

  return (
    <div className="dispatch-desk">
      {notice && <div className="ctl-notice">{notice}</div>}
      {(state.dropped ?? []).length > 0 && (
        <div className="ctl-notice" role="status">
          Графік відключень змінився: {(state.dropped ?? []).join('; ')}.
        </div>
      )}
      {error && <div className="ctl-notice err">{error}</div>}
      {readOnly && (
        <div className="ctl-notice">Лише перегляд: план УЗЕ змінюють інженер-керування та адміністратор.</div>
      )}
      <div className="d-heading">
        <div>
          <h2>Ручне керування УЗЕ</h2>
          <p className="d-small">{startSummary}</p>
        </div>
        <div className="d-row">
          <span className="d-small">32 години · 8 назад + 24 уперед</span>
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
          {!readOnly && (
            <button type="button" onClick={() => setSel({ start: 0, end: 1, anchor: 0, inspect: 0 })}>
              Зараз на 1 год
            </button>
          )}
        </div>
      </div>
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
        className={'d-workspace' + (reviewOpen ? ' d-reviewing' : '') + (readOnly ? ' d-readonly' : '')}
        aria-label="Контекст і швидке керування"
      >
        <div className="d-context">
          <ChartToolbar
            stale={stale}
            layout={layout}
            onLayout={setLayout}
            series={series}
            onToggle={(key) => setSeries((s) => ({ ...s, [key]: !s[key] }))}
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
              ' Горизонт ' + timeLabel(clock, first) + '–' + timeLabel(clock, first + count) + '. Минуле не редагується.'
            }
            onPointerDown={(e) => {
              if (!(e.target as Element).closest('[data-brush]') || e.button !== 0) return
              const i = hitIndex(chart, e.clientX)
              if (i < 0) {
                setSel((s) => ({ ...s, inspect: i }))
                return
              }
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
          />
          <Inspector
            clock={clock}
            i={sel.inspect}
            point={previewAt(sel.inspect)}
            pv={pvAt(sel.inspect)}
            load={loadAt(sel.inspect)}
            price={priceAt(sel.inspect)}
            buy={at(sel.inspect)?.buy_uah_per_kwh ?? null}
            sell={at(sel.inspect)?.sell_uah_per_kwh ?? null}
            plan={planAt(sel.inspect)}
            state={inspectState}
            series={series}
          />
        </div>

        {!readOnly && (
          <aside className="d-command" aria-label="Параметри ручної команди">
            <div className="d-edit">
              <IntervalHead
                clock={clock}
                span={span}
                start={sel.start}
                end={sel.end}
                onStart={(start) => setSel((s) => ({ start, end: Math.max(s.end, start + 1), anchor: start, inspect: start }))}
                onEnd={(end) =>
                  setSel((s) => {
                    const start = Math.min(s.start, end - 1)
                    return { start, end, anchor: start, inspect: start }
                  })
                }
              />

              <LoadEditor
                value={loadInput}
                uniform={uniformLoad}
                inDraft={selectionLoads.some((v, k) => v !== active.loads[sel.start + k])}
                canClear={!selectionLoads.every((v) => v === null)}
                error={loadError}
                onChange={setLoadInput}
                onSet={() => stageLoad(false)}
                onClear={() => stageLoad(true)}
                marginPct={offgrid.reserve?.settings.apply ? offgrid.reserve.settings.outage_error_margin_pct : undefined}
              />

              <CommandFields
                site={siteInfo}
                exportCapKw={cfg.export_cap_kw}
                scenario={scenario}
                onScenario={setScenario}
                param={paramRaw}
                onParam={(value) => setParams((p) => ({ ...p, [scenario]: value }))}
                reserve={form.reserve}
                onReserve={(value) => setForm({ ...form, reserve: value })}
                direction={direction}
                onDirection={setDirection}
                pace={pace}
                onPace={setPace}
                closed={gate.closed}
                note={gate.note}
              />

              <CommandHelp scenario={scenario} pvKw={mean(futurePv)} loadKw={knownLoads ? mean(chartModel.loads) : null} prices={prices} />

              <ConstraintsPanel
                site={siteInfo}
                form={form}
                onForm={setForm}
                cfg={cfg}
                defaultReserve={state.defaults.reserve_pct}
                stageDisabled={!!cfgError || same(cfg, working.cfg)}
                onStage={stageConstraints}
              />

              <CommandPreview
                invalid={invalid}
                outcome={outcome}
                issues={issues}
                clock={clock}
                commands={chartModel.commands}
                start={sel.start}
                end={sel.end}
              />

              <div className="d-actions">
                <button type="button" className="d-quiet" disabled={!history.length} onClick={undo} aria-label="Скасувати останню зміну чернетки">
                  ↶ Скасувати
                </button>
                <button type="button" className="d-primary" disabled={!!invalid || same(working, previewModel)} onClick={stage}>
                  У чернетку
                </button>
              </div>
            </div>
            <div className="d-footer">
              <span className="d-small d-status" aria-live="polite">
                {statusLine}
              </span>
              <button type="button" disabled={same(active, working)} onClick={openReview}>
                Переглянути чернетку →
              </button>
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
              />
            )}
          </aside>
        )}
      </section>

      <AppliedBar state={state} status={status} clock={clock} autoOutages={!!offgrid.reserve?.settings.auto} />
      <DeskFootnotes tariffs={state.tariffs} />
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

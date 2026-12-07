import { useEffect, useMemo, useState } from 'react'
import type { OutageAdvice, OutageReserve } from '../dispatch/offgridClient'
import type { EdgeSupply } from '../control/controlClient'
import { EnergyPanel } from '../dispatch/EnergyPanel'
import { useTypography } from '../dispatch/offgridTypo'
import { PowerBlock, type Flow } from '../dispatch/PowerBlock'
import { motionSetting, setMotionSetting } from '../dispatch/energyMotion'
import { applyResolvedTheme, readStoredPreference, resolveTheme } from '../theme/themeContext'
import { EXTRA_WIDTHS, STAND_STATES, STAND_TZ, STAND_WIDTHS, type StandState } from './blockStates'
import './blockStand.css'

// The block's stand (ems_offgrid_block_ui.md §12.1): the desk's PowerBlock
// with the data of a mockup state, at an exact width, theme and number of
// inputs. ?state=01&w=940&theme=light&inputs=2; bare=1 drops the controls
// for the shots.

type Opts = { state: string; w: number; theme: 'dark' | 'light'; inputs: 1 | 2; motion: boolean; bare: boolean }

function readOpts(): Opts {
  const p = new URLSearchParams(window.location.search)
  const w = Number(p.get('w'))
  return {
    state: STAND_STATES.some((s) => s.n === p.get('state')) ? (p.get('state') as string) : STAND_STATES[0].n,
    w: w >= 200 && w <= 2000 ? w : 1352,
    theme: p.get('theme') === 'light' ? 'light' : 'dark',
    inputs: p.get('inputs') === '1' ? 1 : 2,
    motion: p.get('motion') === '1',
    bare: p.get('bare') === '1',
  }
}

function writeOpts(o: Opts) {
  const url = new URL(window.location.href)
  url.searchParams.set('state', o.state)
  url.searchParams.set('w', String(o.w))
  url.searchParams.set('theme', o.theme)
  url.searchParams.set('inputs', String(o.inputs))
  url.searchParams.set('motion', o.motion ? '1' : '0')
  window.history.replaceState({}, '', url)
}

const FOLDS = 'ems.desk.open.'

const deskFolds = () => Object.keys(localStorage).filter((key) => key.startsWith(FOLDS))

// folds opens what the state shows open and closes the rest, before the
// block reads them.
function folds(s: StandState) {
  for (const key of deskFolds()) localStorage.removeItem(key)
  for (const key of s.open ?? []) localStorage.setItem(FOLDS + key, '1')
}

// useStandSettings puts the stand's theme and motion on the page and gives
// the user's own back, with the folds of their desk, on leaving.
function useStandSettings(theme: Opts['theme'], motion: boolean) {
  const [saved] = useState(() => ({ folds: deskFolds().map((key) => [key, localStorage.getItem(key) ?? ''] as const), motion: motionSetting() }))
  useEffect(() => {
    return () => {
      for (const key of deskFolds()) localStorage.removeItem(key)
      for (const [key, value] of saved.folds) localStorage.setItem(key, value)
      setMotionSetting(saved.motion)
      const pref = readStoredPreference()
      applyResolvedTheme(resolveTheme(pref), pref)
    }
  }, [saved])
  useEffect(() => applyResolvedTheme(theme, theme), [theme])
  useEffect(() => setMotionSetting(motion), [motion])
}

// withDeep is the permission below 20 % as the device confirms it: at once,
// or never in the states that wait (6, 12); once held the battery lasts to
// the floor's time.
function withDeep(o: OutageAdvice, ticked: Record<string, boolean>): OutageAdvice {
  const deep = ticked[o.start] ?? !!o.deep
  const pending = deep && !!o.deep_pending
  return { ...o, deep, deep_pending: pending, lasts_until: deep && !pending && o.deep_until ? o.deep_until : o.lasts_until }
}

// PanelCard is the panel alone on a card with the block's padding, as wide
// as in a block of width w: the right column from 900 px, the whole block
// narrower (the mockup's «Панель енергії: інші підписи»).
function PanelCard({ w, now, sp, flow, inputs }: { w: number; now: string; sp: EdgeSupply; flow: Flow; inputs: number }) {
  const ref = useTypography<HTMLDivElement>()
  const inner = w >= 900 ? Math.max(354, (w - 46) * 0.37) : w <= 339 ? w - 18 : w - 26
  return (
    <div className="stand-block stand-panel" ref={ref}>
      <div className={'gal-b' + (w <= 339 ? ' is-n' : '')}>
        <div style={{ width: inner }}>
          <EnergyPanel
            allocation={flow.allocation}
            commands={flow.commands}
            location={flow.location}
            sp={sp}
            incomers={inputs}
            timeZone={STAND_TZ}
            now={new Date(now)}
            onOpen={() => {}}
          />
        </div>
      </div>
    </div>
  )
}

const widths = () => [...new Set([...STAND_WIDTHS, ...Object.keys(EXTRA_WIDTHS).map(Number)])].sort((a, b) => b - a)

export function BlockStand() {
  const [opts, setOpts] = useState(readOpts)
  const [ticked, setTicked] = useState<Record<string, boolean>>({})
  const s = STAND_STATES.find((x) => x.n === opts.state) ?? STAND_STATES[0]
  const inputs = s.one ? opts.inputs : 2

  const set = (next: Partial<Opts>) => {
    const o = { ...opts, ...next }
    writeOpts(o)
    if (next.state) setTicked({})
    setOpts(o)
  }

  useStandSettings(opts.theme, opts.motion)
  const shown = useMemo(() => {
    folds(s)
    return s.build?.({ inputs })
  }, [s, inputs])
  const panel = useMemo(() => s.panel?.({ inputs }), [s, inputs])

  const advice = shown?.data.advice
    ? {
    ...shown.data.advice,
    outage: shown.data.advice.outage && withDeep(shown.data.advice.outage, ticked),
    outages: shown.data.advice.outages?.map((o) => withDeep(o, ticked)),
      }
    : null
  const onDeep = (r: OutageReserve, on: boolean) => setTicked((t) => ({ ...t, [r.start]: on }))

  return (
    <div className="stand">
      {!opts.bare && (
        <form className="stand-bar" onSubmit={(e) => e.preventDefault()}>
          <label>
            Стан{' '}
            <select value={s.n} onChange={(e) => set({ state: e.target.value })}>
              {STAND_STATES.map((x) => (
                <option key={x.n} value={x.n}>
                  {x.n} · {x.name}
                </option>
              ))}
            </select>
          </label>
          <label>
            Ширина{' '}
            <input type="number" min={200} max={2000} value={opts.w} onChange={(e) => set({ w: Number(e.target.value) || 1352 })} list="stand-w" />
            <datalist id="stand-w">
              {widths().map((w) => (
                <option key={w} value={w} />
              ))}
            </datalist>
          </label>
          <label>
            Тема{' '}
            <select value={opts.theme} onChange={(e) => set({ theme: e.target.value as Opts['theme'] })}>
              <option value="dark">темна</option>
              <option value="light">світла</option>
            </select>
          </label>
          <label>
            Вводи{' '}
            <select value={inputs} disabled={!s.one} onChange={(e) => set({ inputs: Number(e.target.value) as 1 | 2 })}>
              <option value={2}>2</option>
              <option value={1}>1</option>
            </select>
          </label>
          <label>
            <input type="checkbox" checked={opts.motion} onChange={(e) => set({ motion: e.target.checked })} /> Рух
          </label>
        </form>
      )}
      <p className="stand-src">{s.source === 'mockup' ? 'Дані макета' : 'Дані розробника'}</p>
      {shown && (
        <div className="stand-block" style={{ width: opts.w }} key={s.n + '-' + inputs}>
          <PowerBlock
            status={shown.status}
            timeZone={STAND_TZ}
            data={{ ...shown.data, advice }}
            now={new Date(s.now)}
            flow={shown.flow}
            onDeepDischarge={onDeep}
            onOpenSystem={() => {}}
          />
        </div>
      )}
      {panel && <PanelCard key={s.n + '-' + inputs} w={opts.w} now={s.now} sp={panel.sp} flow={panel.flow} inputs={inputs} />}
    </div>
  )
}

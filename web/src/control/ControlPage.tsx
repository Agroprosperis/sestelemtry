// ControlPage — the «Керування» mode: the same object as the analytics
// dashboard, but through the manifest lens. Tabs follow the approved
// design: Стан (live + план і факт) · План УЗЕ (manual-control desk) ·
// Режими (which edge preset runs) · Обмеження (settings) · Журнал.

import { useCallback, useEffect, useMemo, useState } from 'react'
import '../dashboard/dashboard.css'
import './control.css'
import { DispatchDesk } from '../dispatch/DispatchDesk'
import { useAccess } from '../auth/authContext'
import { useOrganizationParam } from '../dashboard/hooks/useOrganizationParam'
import { offTheGrid } from '../dispatch/power'
import { fetchEdgeSites, fetchEdgeStatus, type EdgeSiteStatus } from './controlClient'
import { JournalTab } from './JournalTab'
import { EdgeStatusChips } from '../shell/EdgeStatusChips'
import { ModeTopBar, type TopBarMenuItem } from '../shell/ModeTopBar'
import { navigateEconomicsDay, navigateView } from '../shell/navigation'
import { ModesTab } from './ModesTab'
import { SettingsTab } from './SettingsTab'
import { StateTab } from './StateTab'

type Tab = 'state' | 'plan' | 'modes' | 'limits' | 'journal'

const TAB_LABELS: { id: Tab; label: string }[] = [
  { id: 'state', label: 'Стан' },
  { id: 'plan', label: 'План УЗЕ' },
  { id: 'modes', label: 'Режими' },
  { id: 'limits', label: 'Обмеження' },
  { id: 'journal', label: 'Журнал' },
]

// Tabs that take the full control permission; control.monitor alone
// (the desk operator) sees the state, the plan in force and the events.
const FULL_CONTROL_TABS: ReadonlySet<Tab> = new Set(['modes', 'limits'])

const STATUS_POLL_MS = 15_000
// While a confirmed version is on its way to the controller the desk
// follows it closely (offgrid §4.3 п. 4: seconds, or «в дорозі»).
const STATUS_POLL_PENDING_MS = 3_000
// Off the grid the block follows the incomers as the tiles do: the
// IoT2050 sends a change at once (ems_offgrid_block_ui.md §1 п.21,
// §14.10 п.48).
const STATUS_POLL_OFFGRID_MS = 1_000

function readTab(): Tab {
  const t = new URLSearchParams(window.location.search).get('tab')
  if (t === 'plan' || t === 'modes' || t === 'limits' || t === 'journal') return t
  return 'state'
}

export function ControlPage() {
  const { organizationID, change: changeOrganization } = useOrganizationParam(['control', 'control.monitor'])
  const access = useAccess()
  const [sites, setSites] = useState<string[]>([])
  const [sitesLoaded, setSitesLoaded] = useState(false)
  const [tab, setTab] = useState<Tab>(readTab)
  // Keyed by site so a switch shows no status until the new site
  // answers, and a late reply for the old site is ignored.
  const [statusEntry, setStatusEntry] = useState<{ site: string; status: EdgeSiteStatus } | null>(null)

  useEffect(() => {
    let cancelled = false
    fetchEdgeSites()
      .then((list) => {
        if (cancelled) return
        setSites(list)
        // The control mode only makes sense for edge sites; if the
        // dashboard was on a non-edge org, jump to the first edge site.
        if (list.length > 0 && !list.includes(organizationID)) {
          changeOrganization(list[0])
        }
      })
      .catch(() => {})
      .finally(() => !cancelled && setSitesLoaded(true))
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const site = sites.includes(organizationID) ? organizationID : ''

  const refreshStatus = useCallback(() => {
    if (!site) return
    fetchEdgeStatus(site, 100)
      .then((next) => setStatusEntry({ site, status: next }))
      .catch(() => {})
  }, [site])

  const status = statusEntry && statusEntry.site === site ? statusEntry.status : null
  const pending = status?.manifest?.state === 'pending'
  const offgrid = offTheGrid(status?.health?.supply)

  useEffect(() => {
    if (!site) return
    refreshStatus()
    const id = window.setInterval(refreshStatus, offgrid ? STATUS_POLL_OFFGRID_MS : pending ? STATUS_POLL_PENDING_MS : STATUS_POLL_MS)
    return () => window.clearInterval(id)
  }, [site, refreshStatus, pending, offgrid])

  useEffect(() => {
    const handler = () => setTab(readTab())
    window.addEventListener('popstate', handler)
    return () => window.removeEventListener('popstate', handler)
  }, [])

  const switchTab = (next: Tab) => {
    setTab(next)
    const url = new URL(window.location.href)
    if (next === 'state') url.searchParams.delete('tab')
    else url.searchParams.set('tab', next)
    window.history.replaceState({}, '', url)
  }

  const siteOptions = useMemo(() => (sites.length > 0 ? sites : [organizationID]), [sites, organizationID])

  const fullControl = access.can('control', site || organizationID)
  const tabs = TAB_LABELS.filter((t) => fullControl || !FULL_CONTROL_TABS.has(t.id))
  // An old ?tab=limits link the user may not open shows the state.
  const shownTab: Tab = tabs.some((t) => t.id === tab) ? tab : 'state'

  // Cross-page navigation only; the desk and the journal live in the
  // tabs, so no menu entries for them.
  const canService = access.can('service', organizationID)
  const serviceMenu: TopBarMenuItem[] = [
    ...(canService || access.can('technical.write', organizationID)
      ? [{ id: 'station', label: 'Паспорт станції', onSelect: () => navigateView('station') }]
      : []),
    ...(canService
      ? [{ id: 'alerts', label: 'Сповіщення', onSelect: () => navigateView('alerts') }]
      : []),
  ]

  return (
    <main className="dashboard-page">
      <ModeTopBar
        mode="control"
        organizationID={organizationID}
        options={siteOptions}
        onOrganizationChange={changeOrganization}
        menu={serviceMenu}
        status={status}
      />

      <div className="ctl-tabs-row">
        <nav className="ctl-tabs" aria-label="Розділи керування">
          {tabs.map((t) => (
            <button
              key={t.id}
              type="button"
              className={shownTab === t.id ? 'active' : ''}
              onClick={() => switchTab(t.id)}
            >
              {t.label}
            </button>
          ))}
        </nav>
        <EdgeStatusChips status={status} mode="control" />
      </div>

      {!site ? (
        <div className="ctl-card">
          <div className="ctl-placeholder">
            {sitesLoaded
              ? 'Для цього обʼєкта немає edge-пристрою. Оберіть обʼєкт з IOT2050 у списку зверху.'
              : 'Завантаження…'}
          </div>
        </div>
      ) : shownTab === 'state' ? (
        <StateTab site={site} status={status} />
      ) : shownTab === 'plan' ? (
        <DispatchDesk
          key={site}
          site={site}
          status={status}
          onOpenReport={access.can('economics.read', site) ? navigateEconomicsDay : undefined}
          readOnly={!access.can('control.write', site)}
          canLoad={access.can('control.load', site)}
        />
      ) : shownTab === 'modes' ? (
        <ModesTab status={status} onOpenDesk={() => switchTab('plan')} />
      ) : shownTab === 'limits' ? (
        <SettingsTab
          key={site}
          site={site}
          canEdit={access.can('technical.write', site)}
          onChanged={refreshStatus}
          initialHoldMin={status?.health?.write?.initial_hold_min}
        />
      ) : (
        <JournalTab site={site} status={status} manifests={fullControl} />
      )}
    </main>
  )
}

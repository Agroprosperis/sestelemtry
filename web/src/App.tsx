import { lazy, Suspense, useEffect, useState } from 'react'
import { AuthNotice } from './auth/AuthNotice'
import { AuthContext } from './auth/authContext'
import { ForcedPasswordPage } from './auth/ForcedPasswordPage'
import { LoginPage } from './auth/LoginPage'
import { firstAllowedView, type AppView } from './auth/permissions'
import { useSession } from './auth/useSession'
import { ChatProvider } from './chat/ChatProvider'
import { replaceView } from './shell/navigation'

// Every page is its own chunk: a user downloads the shell and the pages
// they open, not the whole app (the desk operator's tablet needs the
// control mode alone).
const AlertsPage = lazy(() => import('./alerts/AlertsPage').then((m) => ({ default: m.AlertsPage })))
const AISettingsPage = lazy(() => import('./chat/AISettingsPage').then((m) => ({ default: m.AISettingsPage })))
const ControlPage = lazy(() => import('./control/ControlPage').then((m) => ({ default: m.ControlPage })))
const CrmSettingsPage = lazy(() => import('./crm/CrmSettingsPage').then((m) => ({ default: m.CrmSettingsPage })))
const Dashboard = lazy(() => import('./dashboard/Dashboard').then((m) => ({ default: m.Dashboard })))
const EconomicsPage = lazy(() => import('./economics/EconomicsPage').then((m) => ({ default: m.EconomicsPage })))
const FxSettingsPage = lazy(() => import('./economics/FxSettingsPage').then((m) => ({ default: m.FxSettingsPage })))
const ImportPage = lazy(() => import('./import/ImportPage').then((m) => ({ default: m.ImportPage })))
const PvPlanSettingsPage = lazy(() =>
  import('./station/PvPlanSettingsPage').then((m) => ({ default: m.PvPlanSettingsPage })),
)
const BlockStand = lazy(() => import('./stand/BlockStand').then((m) => ({ default: m.BlockStand })))
const StationPage = lazy(() => import('./station/StationPage').then((m) => ({ default: m.StationPage })))
const TelegramSettingsPage = lazy(() =>
  import('./telegram/TelegramSettingsPage').then((m) => ({ default: m.TelegramSettingsPage })),
)
const UsersPage = lazy(() => import('./users/UsersPage').then((m) => ({ default: m.UsersPage })))

type View = AppView

// readView reads the `?view=` query parameter on every render and
// returns the active page id. We deliberately avoid pulling in
// `react-router-dom` for what is currently a small-set-of-pages
// dashboard: the fewer client-side dependencies, the smaller the
// initial JS payload (and the simpler the offline / PWA story).
function readView(): View {
  if (typeof window === 'undefined') return 'dashboard'
  const params = new URLSearchParams(window.location.search)
  const view = params.get('view')
  if (view === 'economics') return 'economics'
  if (view === 'import') return 'import'
  if (view === 'station') return 'station'
  if (view === 'alerts') return 'alerts'
  if (view === 'control') return 'control'
  if (view === 'users') return 'users'
  if (view === 'ai') return 'ai'
  if (view === 'pvplan') return 'pvplan'
  if (view === 'fx') return 'fx'
  if (view === 'crm') return 'crm'
  if (view === 'stand') return 'stand'
  if (view === 'telegram') return 'telegram'
  // The standalone planner was replaced by the desk in the control
  // mode's «План УЗЕ» tab; old ?view=planner links (bookmarks,
  // dashboard header) land there. The URL is normalised so
  // back/forward stays coherent.
  if (view === 'planner') {
    const url = new URL(window.location.href)
    url.searchParams.set('view', 'control')
    url.searchParams.set('tab', 'plan')
    const site = url.searchParams.get('site')
    if (site) {
      url.searchParams.set('organization_id', site)
      url.searchParams.delete('site')
    }
    window.history.replaceState({}, '', url)
    return 'control'
  }
  return 'dashboard'
}

function App() {
  const [view, setView] = useState<View>(readView)
  const { session, auth, onSignedIn, refresh, signOut } = useSession()

  // Listen for back/forward navigation so the lightweight query-param
  // routing still feels native: hitting the back button after going to
  // ?view=economics returns to the main dashboard without a full page
  // reload. navigateView (shell/navigation.ts) uses `pushState` to get
  // the same behaviour going forward.
  useEffect(() => {
    const handler = () => setView(readView())
    window.addEventListener('popstate', handler)
    return () => window.removeEventListener('popstate', handler)
  }, [])

  // A view the user may not open (an old link, the default dashboard for
  // an economist) shows their first allowed one instead.
  const landing = auth ? firstAllowedView(auth.access) : null
  const shown = auth && landing ? (auth.access.canView(view) ? view : landing) : null
  useEffect(() => {
    if (shown && shown !== view) replaceView(shown)
  }, [shown, view])

  if (session.status === 'loading') return null
  if (session.status === 'unreachable') {
    return (
      <AuthNotice
        title="Немає звʼязку з сервером"
        actions={
          <button type="button" className="auth-primary" onClick={refresh}>
            Спробувати знову
          </button>
        }
      >
        Не вдалося перевірити сеанс. {session.message}
      </AuthNotice>
    )
  }
  if (!auth) {
    return <LoginPage onSignedIn={onSignedIn} />
  }

  if (auth.me.must_change_password) {
    return <ForcedPasswordPage onSignOut={() => void signOut()} onChanged={refresh} />
  }

  if (!shown) {
    return (
      <AuthNotice
        title="Немає доступу"
        actions={
          <button type="button" className="auth-secondary" onClick={() => void signOut()}>
            Вийти
          </button>
        }
      >
        Вашому обліковому запису ще не призначено ролей на жоден обʼєкт. Зверніться до
        адміністратора.
      </AuthNotice>
    )
  }

  return (
    <AuthContext.Provider value={auth}>
      <ChatProvider>
        <Suspense fallback={null}>{renderView(shown)}</Suspense>
      </ChatProvider>
    </AuthContext.Provider>
  )
}

function renderView(view: View) {
  if (view === 'economics') {
    return <EconomicsPage />
  }
  if (view === 'import') {
    return <ImportPage />
  }
  if (view === 'station') {
    return <StationPage />
  }
  if (view === 'alerts') {
    return <AlertsPage />
  }
  if (view === 'control') {
    return <ControlPage />
  }
  if (view === 'users') {
    return <UsersPage />
  }
  if (view === 'ai') {
    return <AISettingsPage />
  }
  if (view === 'pvplan') {
    return <PvPlanSettingsPage />
  }
  if (view === 'fx') {
    return <FxSettingsPage />
  }
  if (view === 'crm') {
    return <CrmSettingsPage />
  }
  if (view === 'stand') {
    return <BlockStand />
  }
  if (view === 'telegram') {
    return <TelegramSettingsPage />
  }
  return <Dashboard />
}

export default App

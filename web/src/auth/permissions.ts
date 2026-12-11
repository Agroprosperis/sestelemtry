// Access model mirrored from internal/auth: roles are fixed bundles of
// permissions, and a grant gives a role on one organization or on all
// of them. The API enforces every rule; the UI only uses these to avoid
// offering what the API would refuse.

export type Permission =
  | 'analytics.day'
  | 'analytics.full'
  | 'economics.read'
  | 'economics.write'
  // control.monitor looks at the control mode (state, the plan in force,
  // edge events); control adds the rest of it (modes, limits, manifests).
  | 'control.monitor'
  | 'control'
  | 'control.write'
  // control.load saves the expected load on its own, outside the draft.
  | 'control.load'
  | 'technical.write'
  | 'service'

export type Role = 'admin' | 'economist' | 'engineer' | 'control_engineer' | 'ceo' | 'investor' | 'energy_operator' | 'load_planner'

export const ROLES: { id: Role; label: string; hint: string }[] = [
  { id: 'admin', label: 'Адміністратор', hint: 'усі розділи й налаштування' },
  { id: 'economist', label: 'Економіст', hint: 'перегляд економіки й тарифів' },
  { id: 'engineer', label: 'Інженер', hint: 'енергетичні графіки (день, місяць, рік)' },
  {
    id: 'control_engineer',
    label: 'Інженер-керування',
    hint: 'енергетичні графіки, керування, технічні ліміти',
  },
  { id: 'ceo', label: 'Генеральний директор', hint: 'перегляд аналітики, економіки й керування без змін' },
  { id: 'investor', label: 'Інвестор', hint: 'перегляд аналітики, економіки й керування без змін' },
  {
    id: 'energy_operator',
    label: 'Енергетик (оператор пульта)',
    hint: 'пульт керування: стан, план УЗЕ, події — лише перегляд',
  },
  { id: 'load_planner', label: 'Планування споживання', hint: 'план УЗЕ: перегляд і очікуване споживання' },
]

// MIN_PASSWORD_LEN is the API's minimum password length, in characters.
export const MIN_PASSWORD_LEN = 10

// A null organization_id grants the role on every organization.
export type AuthGrant = { role: Role; organization_id: string | null }

export type AuthOrganization = { id: string; name: string; permissions: Permission[] }

// AuthGroup is an economic group whose every member the user may act on,
// with what they may do on all of them.
export type AuthGroup = AuthOrganization & { members: string[] }

export type AuthMe = {
  user: { id: number; email: string; name: string }
  global_admin: boolean
  // The factory admin/admin: nothing opens until the password changes.
  must_change_password: boolean
  grants: AuthGrant[]
  organizations: AuthOrganization[]
  groups?: AuthGroup[]
  // The API has the AI assistant configured (POST /api/v1/chat).
  ai_chat?: boolean
}

export type AppView =
  | 'dashboard'
  | 'economics'
  | 'control'
  | 'station'
  | 'import'
  | 'alerts'
  | 'users'
  | 'ai'
  | 'pvplan'
  | 'fx'
  | 'crm'
  | 'stand'
  | 'telegram'

// The first view a user may open is where they land.
const VIEW_ORDER: AppView[] = [
  'dashboard',
  'economics',
  'control',
  'station',
  'import',
  'alerts',
  'users',
  'ai',
  'pvplan',
  'fx',
  'crm',
  'stand',
  'telegram',
]

// users, ai (the assistant's settings), pvplan (where the PV plan comes
// from), fx (the ERP account the exchange rates come from) and crm (the
// daily outage reports to the CRM) and telegram (the bot's switch and
// pilot list) serve every organization, so only
// administrators of all of them open those; so does stand, the block's
// stand for developers and testers. Any one listed permission opens a
// view.
type GlobalView = 'users' | 'ai' | 'pvplan' | 'fx' | 'crm' | 'stand' | 'telegram'

const GLOBAL_VIEWS: readonly AppView[] = ['users', 'ai', 'pvplan', 'fx', 'crm', 'stand', 'telegram'] satisfies GlobalView[]

const isGlobalView = (view: AppView): view is GlobalView => GLOBAL_VIEWS.includes(view)

// CHAT_PERMISSIONS mirrors /api/v1/chat: any one of them on the object
// lets the user ask the assistant about it.
export const CHAT_PERMISSIONS: readonly Permission[] = ['analytics.day', 'economics.read', 'control', 'service']

export const VIEW_PERMISSIONS: Record<Exclude<AppView, GlobalView>, Permission[]> = {
  dashboard: ['analytics.day'],
  economics: ['economics.read'],
  control: ['control', 'control.monitor'],
  // The passport also holds the PV plan's orientations, which whoever
  // edits the planner's technical inputs maintains.
  station: ['service', 'technical.write'],
  import: ['service'],
  alerts: ['service'],
}

export type Access = {
  // restricted is false when the page renders outside the signed-in
  // app (component tests): every check passes then.
  restricted: boolean
  globalAdmin: boolean
  can: (permission: Permission, organizationID: string) => boolean
  // organizations lists the ids the user holds permission on, in config
  // order; null means no restriction.
  organizations: (permission: Permission) => string[] | null
  canView: (view: AppView) => boolean
}

export const UNRESTRICTED: Access = {
  restricted: false,
  globalAdmin: true,
  can: () => true,
  organizations: () => null,
  canView: () => true,
}

// Edge shadow telemetry ("<site>-edge", the API's default
// EDGE_ORG_SUFFIX) is readable with the site's own grant.
const EDGE_SHADOW_SUFFIX = '-edge'

export function shadowSite(organizationID: string): string | null {
  if (!organizationID.endsWith(EDGE_SHADOW_SUFFIX)) return null
  const site = organizationID.slice(0, -EDGE_SHADOW_SUFFIX.length)
  return site || null
}

export function accessFor(me: AuthMe): Access {
  // A group answers like an object for can(); organizations() keeps to
  // the sites, so pages that list them never offer a group.
  const byOrg = new Map([...me.organizations, ...(me.groups ?? [])].map((o) => [o.id, new Set(o.permissions)]))
  const can = (permission: Permission, organizationID: string) => {
    const site = shadowSite(organizationID)
    return (
      (byOrg.get(organizationID)?.has(permission) ?? false) ||
      (site !== null && (byOrg.get(site)?.has(permission) ?? false))
    )
  }
  const organizations = (permission: Permission) =>
    me.organizations.filter((o) => o.permissions.includes(permission)).map((o) => o.id)
  const canView = (view: AppView) =>
    isGlobalView(view) ? me.global_admin : VIEW_PERMISSIONS[view].some((p) => organizations(p).length > 0)
  return { restricted: true, globalAdmin: me.global_admin, can, organizations, canView }
}

export function firstAllowedView(access: Access): AppView | null {
  return VIEW_ORDER.find((v) => access.canView(v)) ?? null
}

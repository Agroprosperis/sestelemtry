import { apiError, apiFetch, buildURL, withBase } from '../api'

// Wire types for the daily outage reports to the CRM
// (internal/api/crm_outage_handlers.go): the switch and address at
// /api/v1/crm-outage-settings, a site's ЄДРПОУ and sender id at
// /api/v1/crm-outage-site.

export type CrmSettings = {
  enabled: boolean
  // An empty address stands for default_url.
  url: string
  // origin goes out as the Origin header of every report; empty sends none.
  origin: string
}

// sent: the CRM took it. failed: no answer or a 5xx, tried again at the
// next pass. rejected: the CRM refused it, tried again only when the body
// changes. no_data: no reading in the day, nothing to report.
export type CrmReportStatus = 'sent' | 'failed' | 'rejected' | 'no_data'

// CrmBody is what the CRM takes. ap_events is a string that holds a JSON
// array of { type: 'powerOff' | 'powerOn', date: UTC }.
export type CrmBody = {
  ap_date: string
  ap_edrpou: string
  ap_senderid: string
  ap_events: string
}

export type CrmReport = {
  organization_id: string
  // date is the Kyiv civil day, YYYY-MM-DD.
  date: string
  status: CrmReportStatus
  event_count: number
  coverage_pct: number
  http_status?: number
  error_code?: string
  error_message?: string
  checked_at?: string
  attempted_at?: string
  sent_at?: string
  body?: CrmBody
  // signal: what the day was read from — the incomers' voltage relays or
  // the mains breakers.
  signal?: CrmSignal
}

export type CrmSignal = 'voltage' | 'breakers'

export type CrmSyncStatus = {
  enabled: boolean
  last_attempt: string
  last_success: string
  last_error?: string
}

export type CrmSiteSummary = {
  organization_id: string
  edrpou: string
  sender_id: string
  // ready: both the ЄДРПОУ and the sender id are filled in.
  ready: boolean
  last?: CrmReport
}

export type CrmSettingsState = CrmSettings & {
  saved: boolean
  default_url: string
  sync: CrmSyncStatus
  sites: CrmSiteSummary[]
}

export type CrmPreview = {
  organization_id: string
  date: string
  ready: boolean
  has_data: boolean
  coverage_pct: number
  event_count: number
  // body is missing for a day without a single reading.
  body?: CrmBody
  existing?: CrmReport
  signal?: CrmSignal
}

export type CrmSite = {
  organization_id: string
  edrpou: string
  sender_id: string
  ready: boolean
  saved: boolean
  // enabled is the integration's switch.
  enabled: boolean
  recent: CrmReport[]
  // grid_voltage_mask: the bits of encombi_di_bits that are the incomers'
  // voltage relays (РН1, РН2); 0 reads the mains breakers.
  grid_voltage_mask: number
  signal: CrmSignal
}

export type CrmSiteInput = {
  edrpou: string
  sender_id: string
  grid_voltage_mask: number
}

// MAX_VOLTAGE_MASK: the 16 inputs of the Encombi's IO module.
export const MAX_VOLTAGE_MASK = 0xffff

export type CrmEvent = { type: string; date: string }

const SETTINGS_PATH = '/api/v1/crm-outage-settings'
const SITE_PATH = '/api/v1/crm-outage-site'

// MAX_SENDER_ID is the CRM's limit of ap_senderid.
export const MAX_SENDER_ID = 100

const JSON_HEADERS = { 'Content-Type': 'application/json' }

export async function fetchCrmSettings(signal?: AbortSignal): Promise<CrmSettingsState> {
  const res = await apiFetch(withBase(SETTINGS_PATH), { signal })
  if (!res.ok) throw await apiError(res, 'Не вдалося завантажити налаштування')
  return (await res.json()) as CrmSettingsState
}

export async function saveCrmSettings(settings: CrmSettings, signal?: AbortSignal): Promise<CrmSettingsState> {
  const res = await apiFetch(withBase(SETTINGS_PATH), {
    method: 'PUT',
    headers: JSON_HEADERS,
    body: JSON.stringify(settings),
    signal,
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося зберегти налаштування')
  return (await res.json()) as CrmSettingsState
}

// previewCrmDay computes a site's report of a Kyiv day and posts nothing.
export async function previewCrmDay(organizationID: string, date: string, signal?: AbortSignal): Promise<CrmPreview> {
  const res = await apiFetch(withBase(`${SETTINGS_PATH}/preview`), {
    method: 'POST',
    headers: JSON_HEADERS,
    body: JSON.stringify({ organization_id: organizationID, date }),
    signal,
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося порахувати звіт')
  return (await res.json()) as CrmPreview
}

// sendCrmDay posts a closed Kyiv day of a site now and answers with how
// the ledger holds it.
export async function sendCrmDay(organizationID: string, date: string, signal?: AbortSignal): Promise<CrmReport> {
  const res = await apiFetch(withBase(`${SETTINGS_PATH}/send`), {
    method: 'POST',
    headers: JSON_HEADERS,
    body: JSON.stringify({ organization_id: organizationID, date }),
    signal,
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося надіслати звіт')
  return (await res.json()) as CrmReport
}

// siteOf fills what a passport answer may leave out, so the block never
// renders on a missing field.
function siteOf(raw: Partial<CrmSite>, organizationID: string): CrmSite {
  return {
    organization_id: raw.organization_id ?? organizationID,
    edrpou: raw.edrpou ?? '',
    sender_id: raw.sender_id ?? '',
    ready: raw.ready ?? false,
    saved: raw.saved ?? false,
    enabled: raw.enabled ?? false,
    recent: raw.recent ?? [],
    grid_voltage_mask: raw.grid_voltage_mask ?? 0,
    signal: raw.signal ?? 'breakers',
  }
}

export async function fetchCrmSite(organizationID: string, signal?: AbortSignal): Promise<CrmSite> {
  const res = await apiFetch(buildURL(SITE_PATH, { organization_id: organizationID }), { signal })
  if (!res.ok) throw await apiError(res, 'Не вдалося завантажити дані для CRM')
  return siteOf((await res.json()) as Partial<CrmSite>, organizationID)
}

export async function saveCrmSite(organizationID: string, input: CrmSiteInput): Promise<CrmSite> {
  const res = await apiFetch(buildURL(SITE_PATH, { organization_id: organizationID }), {
    method: 'PUT',
    headers: JSON_HEADERS,
    body: JSON.stringify(input),
  })
  if (!res.ok) throw await apiError(res, 'Не вдалося зберегти дані для CRM')
  return siteOf((await res.json()) as Partial<CrmSite>, organizationID)
}

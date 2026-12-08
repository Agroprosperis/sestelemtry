// Planned load on its own (the proposal): its own versions, saved by
// whoever has control.load, outside the draft of actions.
import { apiFetch, buildURL } from '../api'
import type { Issue, SimResult } from './dispatchClient'

export type LoadHour = { ts: string; kw: number | null }
export type LoadPlan = { version: number; loads: (number | null)[]; savedAt: string; by: string }

// fetchLoadPlan: the load in force, its hours from the server's start_hour;
// version 0 — nothing saved yet.
export async function fetchLoadPlan(site: string, signal?: AbortSignal): Promise<LoadPlan> {
  const res = await apiFetch(buildURL('/api/v1/dispatch/loads', { site_id: site }), { signal })
  if (!res.ok) throw new Error('планове споживання: ' + res.status)
  const body = (await res.json()) as { version: number; loads: (number | null)[]; saved_at?: string; by: string }
  return { version: body.version, loads: body.loads, savedAt: body.saved_at ?? '', by: body.by }
}

// previewLoadPlan: the plan in force with the typed load over the saved one,
// for whoever has control.load (the draft's preview needs control).
export async function previewLoadPlan(site: string, hours: LoadHour[], signal?: AbortSignal): Promise<SimResult | null> {
  const res = await apiFetch(buildURL('/api/v1/dispatch/loads/preview', { site_id: site }), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ hours }),
    signal,
  })
  if (!res.ok) return null
  return ((await res.json()) as { result?: SimResult }).result ?? null
}

// saveLoadPlan: each value carries its own hour (UTC), so a page that has
// not refreshed since the hour turned still writes the hours it shows. The
// author comes from the session. No 409: the last save wins, and the answer
// names what it overwrote (the proposal §5).
// previous: what each hour of this save held right before it, whoever had
// set it — «↶ Повернути як було» puts back exactly that. issues: what the
// plan in force cannot do since this save, for the panel under the message.
export type LoadOverwrite = { ts: string; kw: number | null; by: string; at: string }
export type LoadSaveResult = {
  status: number
  version?: number
  overwritten?: LoadOverwrite[]
  previous?: LoadHour[]
  issues?: Issue[]
}
export async function saveLoadPlan(site: string, knownVersion: number, hours: LoadHour[]): Promise<LoadSaveResult> {
  const res = await apiFetch(buildURL('/api/v1/dispatch/loads', { site_id: site }), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ known_version: knownVersion, hours }),
  })
  const body = (await res.json().catch(() => ({}))) as Omit<LoadSaveResult, 'status'>
  return { status: res.status, ...body }
}

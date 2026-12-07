// The words on the flow diagram's battery and PV nodes are the
// equipment's actual state (ems_offgrid_advice.md §10.7): «Зупинена» for
// a stopped battery or PV, never «Очікує».

import type { LiveAllocation } from './liveAllocation'

// The battery at rest: within this of 0 kW it is waiting, past it
// charging or discharging (§10.7).
export const ESS_REST_KW = 2

// A start or stop the logger took and the IoT2050 has not confirmed yet.
export type FlowCommands = { ess?: 'starting' | 'stopping'; pv?: 'starting' | 'stopping' }

export type Location = { latitude: number; longitude: number }

const TRANSITION = { starting: 'Запускається', stopping: 'Зупиняється' } as const

export function essStatus(a: LiveAllocation, cmd?: FlowCommands): string {
  if (a.supplyMode === 'island') return 'Острів: тримає шину'
  if (cmd?.ess) return TRANSITION[cmd.ess]
  if (a.essStopped) return 'Зупинена'
  if (a.essKw > ESS_REST_KW) return a.essState === 'charging' ? 'Заряд' : 'Розряд'
  return 'Очікує'
}

// pvStatus: night is the sun under the horizon at the site; without its
// place the PV off the grid reads as stopped only by day's light.
export function pvStatus(a: LiveAllocation, cmd: FlowCommands | undefined, night: boolean | null): string {
  if (cmd?.pv) return TRANSITION[cmd.pv]
  if (a.pvMissing) return 'Немає даних'
  const producing = a.pvKw > 0.05
  if (a.pvRatedKw === 0 && !producing) return night ? 'Ніч' : 'Зупинена'
  if (!producing) return night ? 'Ніч' : 'Працює'
  const ceiling = a.pvCeilingKw
  if (ceiling !== undefined && a.pvRatedKw !== undefined && ceiling < a.pvRatedKw - 1 && a.pvKw >= ceiling - Math.max(2, ceiling * 0.03)) {
    return 'Обмежена до ' + Math.round(ceiling) + ' кВт'
  }
  return 'Працює'
}

// sunUp is whether the sun is over the horizon at the place and time, by
// the NOAA approximation — minutes of accuracy, enough to tell night.
export function sunUp(at: Date, loc: Location): boolean {
  const rad = Math.PI / 180
  const day = (Date.UTC(at.getUTCFullYear(), at.getUTCMonth(), at.getUTCDate()) - Date.UTC(at.getUTCFullYear(), 0, 0)) / 86_400_000
  const hours = at.getUTCHours() + at.getUTCMinutes() / 60
  const g = ((2 * Math.PI) / 365) * (day - 1 + (hours - 12) / 24)
  const decl =
    0.006918 - 0.399912 * Math.cos(g) + 0.070257 * Math.sin(g) - 0.006758 * Math.cos(2 * g) + 0.000907 * Math.sin(2 * g) -
    0.002697 * Math.cos(3 * g) + 0.00148 * Math.sin(3 * g)
  const eqTime = 229.18 * (0.000075 + 0.001868 * Math.cos(g) - 0.032077 * Math.sin(g) - 0.014615 * Math.cos(2 * g) - 0.040849 * Math.sin(2 * g))
  const solarMin = hours * 60 + eqTime + 4 * loc.longitude
  const hourAngle = (solarMin / 4 - 180) * rad
  const lat = loc.latitude * rad
  const cosZenith = Math.sin(lat) * Math.sin(decl) + Math.cos(lat) * Math.cos(decl) * Math.cos(hourAngle)
  return cosZenith > Math.cos(90.833 * rad)
}

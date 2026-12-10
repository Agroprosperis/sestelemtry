import { describe, expect, it } from 'vitest'
import { buildChartSvg, type ChartInput } from './chartSvg'
import { EMPTY_POINT, makeClock, type ChartPoint } from './model'

function input(over: Partial<ChartInput> = {}): ChartInput {
  const clock = makeClock('2026-10-07T16:00:00Z', 'Europe/Kyiv')
  const future = (i: number): ChartPoint =>
    i < 3 ? { p: i === 1 ? 300 : -150, before: 50, soc: 55, import: i === 1 ? 0 : 250, export: i === 1 ? 100 : 0, curtailed: 0 } : EMPTY_POINT
  return {
    width: 900,
    clock,
    first: -8,
    count: 32,
    series: { price: true, pv: true, load: true, grid: true, bess: true, soc: true, before: false, plan: true },
    layout: 'split',
    values: true,
    reserve: 20,
    start: 1,
    end: 2,
    inspectHour: 1,
    editable: true,
    pvAt: (i) => (i < 0 ? 40 : 0),
    loadAt: (i) => (i < 3 ? 200 : null),
    priceAt: (i) => (i < 20 ? 5 + (i % 3) : null),
    previewAt: (i) => (i < 0 ? { p: 120, before: 60, soc: 58, import: 80, export: 0, curtailed: null } : future(i)),
    baselineAt: () => EMPTY_POINT,
    planAt: (i) => (i < 0 ? { ess: 100, soc: 59, grid: 90 } : null),
    actions: [],
    modes: [],
    ...over,
  }
}

describe('desk chart', () => {
  it('splits BESS bars by purpose and keeps PV fact solid, forecast dashed', () => {
    const { svg } = buildChartSvg(input())
    expect(svg).toContain('data-flow="export"')
    expect(svg).toContain('data-flow="load"')
    expect(svg).toContain('data-flow="grid"')
    expect(svg).toMatch(/data-mark="pv-fact"[^>]*stroke-width="2.5"\/>/)
    expect(svg).not.toMatch(/data-mark="pv-fact"[^>]*dasharray/)
    expect(svg).toContain('data-mark="grid"')
    expect(svg).toContain('Резерв 20%')
  })

  it('overlays the plan in force on history hours', () => {
    const { svg } = buildChartSvg(input())
    expect(svg).toContain('data-mark="plan-ess"')
    expect(svg).toContain('data-mark="plan-soc"')
    const off = buildChartSvg(input({ series: { ...input().series, plan: false } }))
    expect(off.svg).not.toContain('data-mark="plan-ess"')
  })

  // ems_plan_block_client.md §15.1 п.3–4: the solid and the dashed are
  // their own rows — each hides alone.
  it('hides the forecast and the fact of the sun apart', () => {
    const noForecast = buildChartSvg(input({ series: { ...input().series, pvForecast: false } })).svg
    expect(noForecast).toContain('data-mark="pv-fact"')
    expect(noForecast).not.toContain('data-mark="pv"')
    const noFact = buildChartSvg(input({ series: { ...input().series, pv: false, pvForecast: true } })).svg
    expect(noFact).not.toContain('data-mark="pv-fact"')
    expect(noFact).toContain('data-mark="pv"')
  })

  it('drops editing bands on a read-only day', () => {
    const editable = buildChartSvg(input())
    const readOnly = buildChartSvg(input({ editable: false }))
    expect(editable.svg).toContain('>Дія<')
    expect(readOnly.svg).not.toContain('>Дія<')
    expect(readOnly.svg).not.toContain('d-select-bg')
  })

  it('labels SOC now and at the end of the selection', () => {
    const { svg } = buildChartSvg(
      input({
        start: 4,
        end: 6,
        previewAt: (i) => (i === 0 ? { ...EMPTY_POINT, before: 90 } : i < 0 ? { p: 0, before: 60, soc: 60, import: 0, export: 0, curtailed: null } : EMPTY_POINT),
      }),
    )
    // No forecast in the selection: only the «now» point is labelled.
    expect(svg.match(/class="d-soc-label"/g)?.length).toBe(1)
    expect(svg).toMatch(/class="d-soc-label"[^>]*>90%</)
  })

  it('draws the PV forecast in the dashboard forecast colour', () => {
    const { svg } = buildChartSvg(input({ pvAt: (i) => (i < 0 ? 40 : 120) }))
    expect(svg).toMatch(/data-mark="pv" [^>]*stroke="var\(--d-pv-forecast\)"/)
  })

  it('draws РДН prices on one line, tinted from cheap to dear', () => {
    const { svg } = buildChartSvg(input())
    const labels = [
      ...svg.matchAll(/<text x="[^"]+" y="([^"]+)" text-anchor="middle" class="d-price-label" style="([^"]*)">/g),
    ]
    expect(labels.length).toBeGreaterThan(2)
    expect(new Set(labels.map((m) => m[1])).size).toBe(1)
    expect(new Set(labels.map((m) => m[2])).size).toBeGreaterThan(1)
  })

  // ems_offgrid_block_ui.md §14.9 п.32–33, ze 06.12 16:42: the strip of
  // the outage under way ends where the block's count does; its label
  // stands at its start, short or none where it does not fit, never on
  // an axis title — at 358 px and 1352, split and combined.
  // §14.10 п.69: on any width, set of series and start of the strip, no
  // label above the chart over an axis title of the same row (13 px type
  // for the titles, 11 px for the labels; an end-anchored title ends at x).
  it('puts no label above the chart over an axis title', () => {
    const sets: Partial<ChartInput['series']>[] = [
      { price: false, pv: false, load: false, grid: false, bess: true, soc: true },
      { price: false, pv: true, load: true, grid: true, bess: true, soc: true },
      { price: true, pv: false, load: false, grid: false, bess: true, soc: true },
      { price: false, pv: false, load: false, grid: false, bess: false, soc: true },
      { price: true, pv: true, load: true, grid: true, bess: true, soc: true },
    ]
    const bad: string[] = []
    for (const width of [358, 480, 640, 900, 1100, 1360])
      for (const layout of ['split', 'combined'] as const)
        for (const set of sets)
          for (const from of [-8, -4, 0, 2]) {
            const series = { ...input().series, ...set }
            const { svg } = buildChartSvg(input({ width, layout, series, offgrid: { from, to: 24, unknown: true }, outagesPlan: [{ from: 6, to: 9, label: '22:00–01:00' }] }))
            const texts = [...svg.matchAll(/<text x="([\d.-]+)" y="([\d.-]+)" ([^>]*)>([^<]+)</g)].map((m) => ({ x: +m[1], y: +m[2], attrs: m[3], t: m[4] }))
            const span = (e: (typeof texts)[number], w: number) => (e.attrs.includes('text-anchor="end"') ? [e.x - e.t.length * w, e.x] : [e.x, e.x + e.t.length * w])
            const titles = texts.filter((e) => e.attrs.includes('d-axis-title'))
            for (const l of texts.filter((e) => /data-mark="(offgrid|outage-plan)-label"/.test(e.attrs))) {
              const [a, b] = span(l, 6.3)
              for (const t of titles.filter((t) => Math.abs(t.y - l.y) <= 4)) {
                const [u, v] = span(t, 7.3)
                if (!(b <= u || a >= v)) bad.push(width + ' ' + layout + ' ' + JSON.stringify(set) + ' ' + from + ': «' + l.t + '» over «' + t.t + '»')
              }
            }
          }
    expect(bad).toEqual([])
  })

  it('labels the outage under way where it fits, never over the axis titles', () => {
    for (const width of [358, 900, 1352])
      for (const layout of ['split', 'combined'] as const) {
        const { svg } = buildChartSvg(input({ width, layout, offgrid: { from: -4, to: 24, unknown: true } }))
        expect(svg).toMatch(/data-mark="offgrid"[^>]*><title>без мережі · кінець невідомий<\/title>/)
        const label = svg.match(/<text x="([\d.]+)" y="([^"]+)" data-mark="offgrid-label"[^>]*>([^<]+)</)
        // The titles of the same row above the chart.
        const titles = [...svg.matchAll(/<text x="([\d.]+)" y="([^"]+)"[^>]*class="d-axis-title"[^>]*>([^<]+)</g)].filter((t) => label && t[2] === label[2])
        if (!label) continue
        const a = Number(label[1])
        const b = a + label[3].length * 6
        for (const t of titles) {
          const x = Number(t[1])
          expect(b + 6 <= x || a >= x + t[3].length * 6, width + ' ' + layout + ': «' + label[3] + '» over «' + t[3] + '»').toBe(true)
        }
      }
    const short = buildChartSvg(input({ offgrid: { from: 1, to: 3 } })).svg
    expect(short).toMatch(/data-mark="offgrid-label"[^>]*>без мережі</)
    expect(short).not.toContain('кінець невідомий')
  })

  // §10.4: the schedule's outages on both panels with their time, apart
  // in colour from the outage under way; «острів» in the action row.
  it('bands the outages of the schedule on both panels', () => {
    const { svg } = buildChartSvg(
      input({
        outagesPlan: [{ from: 2, to: 4, label: '20:00–22:00' }],
        actions: [
          { start: 0, end: 2, cmd: null, mark: { name: 'AUTO', short: 'AUTO', value: '', compact: '', detail: 'AUTO' }, status: 'auto', key: 'a' },
          {
            start: 2,
            end: 4,
            cmd: null,
            mark: { name: 'острів', short: 'острів', value: 'за графіком', compact: '', detail: 'Острів за графіком' },
            status: 'auto',
            key: 'b',
            offgrid: true,
          },
        ],
      }),
    )
    expect(svg.match(/data-mark="outage-plan" /g)?.length).toBe(2)
    expect(svg).toMatch(/data-mark="outage-plan"[^>]*fill="var\(--d-outage-plan\)"/)
    expect(svg).toContain('>відключення 20:00–22:00<')
    expect(svg).toMatch(/data-offgrid="true"[^>]*fill="var\(--d-outage-plan-band\)"/)
    // Two hours at 900 px take the short form.
    expect(svg).toContain('>острів<')
    const none = buildChartSvg(input())
    expect(none.svg).not.toContain('outage-plan')
  })

  // ems_planner_offgrid.md §2.3 п. 4: in an island hour the discharge over
  // the load is the margin, not export.
  it('draws the island margin apart from export', () => {
    const island = (i: number): ChartPoint =>
      i === 1 ? { p: 360, before: 80, soc: 60, import: 0, export: 0, curtailed: 0, margin: 60 } : EMPTY_POINT
    const { svg } = buildChartSvg(input({ previewAt: island, loadAt: (i) => (i === 1 ? 300 : null), pvAt: () => 0 }))
    expect(svg).toMatch(/data-flow="margin"[^>]*fill="var\(--d-flow-margin\)"/)
    expect(svg).toContain('Запас на відхилення: 60 кВт')
    expect(svg).not.toContain('data-flow="export"')
  })

  // ems_planner_offgrid.md §2.7, ze 01.12 09:00: the plan counts 2 kW of
  // sun, the forecast 136,4 — the discharge is the load's, no export.
  it('splits an island hour by the sun the plan counts', () => {
    const island = (i: number): ChartPoint =>
      i === 1 ? { p: 173.2, before: 30.5, soc: 20, import: 0, export: 0, curtailed: 0, margin: 29.2, pvPlan: 2 } : EMPTY_POINT
    const { svg } = buildChartSvg(input({ previewAt: island, loadAt: (i) => (i === 1 ? 146 : null), pvAt: () => 136.4 }))
    expect(svg).toContain('Розряд → споживання: 144 кВт')
    expect(svg).toContain('Запас на відхилення: 29,2 кВт')
    expect(svg).not.toContain('data-flow="export"')
  })

  // ems_pv_underperformance_alarm.md §5: the forecast that is not coming
  // true gets a mark where it starts.
  it('marks the PV forecast while the alarm is up', () => {
    const pvAt = (i: number) => (i < 0 ? 40 : 300)
    const { svg } = buildChartSvg(input({ pvAt, pvForecastMiss: true }))
    expect(svg).toMatch(/data-mark="pv-forecast-miss"[^>]*>⚠ прогноз СЕС не справджується</)
    expect(buildChartSvg(input({ pvAt })).svg).not.toContain('pv-forecast-miss')
    expect(buildChartSvg(input({ pvAt, pvForecastMiss: true, series: { ...input().series, pv: false } })).svg).not.toContain('pv-forecast-miss')
  })

  it('reports the geometry used for pointer hits', () => {
    const l = buildChartSvg(input())
    expect(l.first).toBe(-8)
    expect(l.count).toBe(32)
    expect(l.left).toBe(46)
    expect(l.step).toBeCloseTo((900 - 43 - 46) / 32)
  })
})

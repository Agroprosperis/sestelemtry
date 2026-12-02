import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { EMPTY_FLOWS, type EnergyFlows } from '../transforms/flows'
import { DailySummaryNarrative } from './DailySummaryNarrative'

function makeFlows(): EnergyFlows {
  return {
    ...EMPTY_FLOWS,
    pvProducedKwh: 555,
    pvToLoadKwh: 185,
    pvToGridKwh: 317,
    pvToEssKwh: 53.9,
    gridToLoadKwh: 91,
    gridToEssKwh: 3.47,
    essToLoadKwh: 2.06,
  }
}

const anchor = new Date('2026-06-01T00:00:00+03:00')

describe('DailySummaryNarrative', () => {
  it('shows placeholders and the spinner before /energy-summary has returned', () => {
    render(
      <DailySummaryNarrative
        flows={EMPTY_FLOWS}
        preset="day"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={null}
        loading
        flowsLoaded={false}
      />,
    )
    expect(screen.getByText(/прогноз —/)).toBeInTheDocument()
    expect(screen.getAllByText('—').length).toBeGreaterThan(2)
    expect(
      screen.getByLabelText('Завантаження підсумку'),
    ).toBeInTheDocument()
  })

  it('keeps the period numbers visible during a background refresh and suppresses the spinner', () => {
    // Stale-while-revalidate: the on-the-fly allocator can take
    // 5–15 s on a busy day. Once we have one good response we hold
    // the numbers on screen and refresh silently — the spinner
    // would otherwise animate on every periodic re-fetch and feel
    // like a permanent loading state.
    render(
      <DailySummaryNarrative
        flows={makeFlows()}
        preset="day"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={600}
        loading
        flowsLoaded
      />,
    )
    expect(screen.getAllByText(/кВт·год/).length).toBeGreaterThanOrEqual(6)
    expect(screen.queryAllByText('—').length).toBe(0)
    expect(screen.queryByLabelText('Завантаження підсумку')).toBeNull()
  })

  it('compares a month against its plan', () => {
    render(
      <DailySummaryNarrative
        flows={makeFlows()}
        preset="month"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={1200}
        flowsLoaded
      />,
    )
    expect(screen.getByText(/прогноз 1,20 МВт·год/)).toBeInTheDocument()
  })

  // The plan for a month lands after the flows do. Reading "прогноз
  // недоступний" in between would be wrong, not just early.
  it('holds the placeholder while the period plan is still loading', () => {
    render(
      <DailySummaryNarrative
        flows={makeFlows()}
        preset="month"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={null}
        pvForecastLoading
        flowsLoaded
      />,
    )
    expect(screen.getByText(/прогноз —/)).toBeInTheDocument()
    expect(screen.queryByText(/прогноз недоступний/)).toBeNull()
  })

  it('says so when the plan covers only part of the period', () => {
    render(
      <DailySummaryNarrative
        flows={makeFlows()}
        preset="month"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={900}
        pvForecastCoverage={{ covered: 18, expected: 31 }}
        flowsLoaded
      />,
    )
    expect(screen.getByText(/Прогноз відомий за 18 з 31 днів/)).toBeInTheDocument()
  })

  it('adds the generator to the consumption and sums its time off the grid', () => {
    render(
      <DailySummaryNarrative
        flows={{
          ...makeFlows(),
          gen: {
            genKwh: 120,
            genToLoadKwh: 100,
            genToEssKwh: 20,
            accounted: true,
            minutesGenerator: 95,
            minutesIsland: 30,
            minutesBlackout: 0,
            shared: null,
          },
        }}
        preset="day"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={null}
        flowsLoaded
      />,
    )
    expect(screen.getByText('Від генератора')).toBeInTheDocument()
    const block = screen.getByLabelText('Генератор за період')
    expect(block).toHaveTextContent('120 кВт·год')
    expect(block).toHaveTextContent('1 год 35 хв')
    expect(block).toHaveTextContent('30 хв')
    expect(block).toHaveTextContent('Без живлення0 хв')
  })

  it('shows a shared generator split for the whole elevator', () => {
    // de1 on 30.11.2026: the shared meter gave 900 kWh, the elevator's
    // day split it 800.4 to the load and 99.5 to the batteries.
    const shared = (counted: boolean) => ({
      ...makeFlows(),
      gen: {
        genKwh: 899.9,
        genToLoadKwh: 0,
        genToEssKwh: 0,
        accounted: false,
        minutesGenerator: 302,
        minutesIsland: 384,
        minutesBlackout: 131,
        shared: {
          groupName: "Дубов'язівський елеватор",
          genKwh: counted ? 899.8 : 0,
          genToLoadKwh: counted ? 800.4 : 0,
          genToEssKwh: counted ? 99.5 : 0,
          counted,
        },
      },
    })
    const props = { preset: 'day' as const, anchor, debug: false, registers: null, pvForecastTotal: null, flowsLoaded: true }
    const { rerender } = render(<DailySummaryNarrative flows={shared(true)} {...props} />)
    const block = screen.getByLabelText('Генератор за період')
    expect(block).toHaveTextContent('На живлення приладів елеватора800 кВт·год')
    expect(block).toHaveTextContent('На заряд УЗЕ елеватора99,5 кВт·год')
    expect(block).toHaveTextContent("спільний для всіх вводів «Дубов'язівський елеватор»")
    expect(screen.queryByText(/видно після того, як години з ним пораховані/)).toBeNull()

    rerender(<DailySummaryNarrative flows={shared(false)} {...props} />)
    expect(screen.getByLabelText('Генератор за період')).toHaveTextContent('Розподіл зʼявиться, коли день елеватора пораховано')
  })

  it('has no generator block for a site without one', () => {
    render(
      <DailySummaryNarrative
        flows={makeFlows()}
        preset="day"
        anchor={anchor}
        debug={false}
        registers={null}
        pvForecastTotal={null}
        flowsLoaded
      />,
    )
    expect(screen.queryByLabelText('Генератор за період')).toBeNull()
    expect(screen.queryByText('Від генератора')).toBeNull()
  })
})

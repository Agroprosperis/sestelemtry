import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthContext } from '../auth/authContext'
import { accessFor, type AuthMe, type Permission } from '../auth/permissions'
import { ControlPage } from './ControlPage'
import { fetchManifestJournal, type EdgeSiteStatus } from './controlClient'

vi.mock('./controlClient', async (orig) => ({
  ...(await orig<typeof import('./controlClient')>()),
  fetchEdgeSites: vi.fn(async () => ['ze']),
  fetchEdgeStatus: vi.fn(
    async () => ({ heartbeat: { online: true, age_seconds: 5, buffer_pending: 0 }, events: [] }) as unknown as EdgeSiteStatus,
  ),
  fetchManifestJournal: vi.fn(async () => ({ manifests: [] })),
}))
vi.mock('./StateTab', () => ({ StateTab: () => <div>вкладка стану</div> }))
vi.mock('../dispatch/DispatchDesk', () => ({
  DispatchDesk: ({ readOnly }: { readOnly?: boolean }) => <div>{readOnly ? 'пульт: перегляд' : 'пульт: керування'}</div>,
}))

function me(role: AuthMe['grants'][number]['role'], permissions: Permission[]): AuthMe {
  return {
    user: { id: 3, email: 'op@example.com', name: 'Оператор' },
    global_admin: false,
    must_change_password: false,
    grants: [{ role, organization_id: 'ze' }],
    organizations: [{ id: 'ze', name: 'ZE', permissions }],
  }
}

const operator = me('energy_operator', ['control.monitor'])
const ceo = me('ceo', ['analytics.day', 'analytics.full', 'economics.read', 'control.monitor', 'control'])

function renderAs(user: AuthMe) {
  render(
    <AuthContext.Provider value={{ me: user, access: accessFor(user), logout: vi.fn(async () => {}) }}>
      <ControlPage />
    </AuthContext.Provider>,
  )
}

const tabs = () =>
  within(screen.getByRole('navigation', { name: 'Розділи керування' }))
    .getAllByRole('button')
    .map((b) => b.textContent)

describe('ControlPage', () => {
  beforeEach(() => {
    vi.mocked(fetchManifestJournal).mockClear()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status: 404 })))
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('shows the desk operator the state, the plan and the events alone', async () => {
    window.history.replaceState({}, '', '/?view=control&organization_id=ze&tab=limits')
    renderAs(operator)

    // An old «Обмеження» link lands on the state.
    expect(await screen.findByText('вкладка стану')).toBeInTheDocument()
    expect(tabs()).toEqual(['Стан', 'План УЗЕ', 'Журнал'])
    expect(screen.queryByRole('tab', { name: 'Система' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'План УЗЕ' }))
    expect(screen.getByText('пульт: перегляд')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Журнал' }))
    expect(await screen.findByText('Подій ще немає.')).toBeInTheDocument()
    expect(fetchManifestJournal).not.toHaveBeenCalled()
  })

  it('keeps every tab and the manifest journal for the full control mode', async () => {
    window.history.replaceState({}, '', '/?view=control&organization_id=ze&tab=journal')
    renderAs(ceo)

    await waitFor(() => expect(fetchManifestJournal).toHaveBeenCalledWith('ze'))
    expect(tabs()).toEqual(['Стан', 'План УЗЕ', 'Режими', 'Обмеження', 'Журнал'])
  })
})

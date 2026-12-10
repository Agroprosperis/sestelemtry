import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AuthContext } from '../auth/authContext'
import { accessFor, type AuthMe } from '../auth/permissions'
import { CrmSettingsPage } from './CrmSettingsPage'
import type { CrmBody, CrmSettingsState } from './crmClient'

const admin: AuthMe = {
  user: { id: 1, email: 'root@example.com', name: 'Адміністратор' },
  global_admin: true,
  must_change_password: false,
  grants: [{ role: 'admin', organization_id: null }],
  organizations: [{ id: 'ze', name: 'ZE', permissions: ['analytics.day', 'economics.read', 'service'] }],
}

const stored: CrmSettingsState = {
  enabled: false,
  url: '',
  origin: '',
  saved: false,
  default_url: 'https://crm-api.agroprosperis.com/api/v1/crm/ap_outagereports',
  sync: { enabled: false, last_attempt: '', last_success: '' },
  sites: [
    {
      organization_id: 'ze',
      edrpou: '38328468',
      sender_id: 'sestelemetry-ze',
      ready: true,
      last: {
        organization_id: 'ze',
        date: '2026-12-08',
        status: 'rejected',
        event_count: 2,
        coverage_pct: 99.5,
        error_code: '0x80044331',
        error_message: 'A validation error occurred.',
      },
    },
    { organization_id: 'ab', edrpou: '35599189', sender_id: '', ready: false },
  ],
}

const body: CrmBody = {
  ap_date: '2026-12-08',
  ap_edrpou: '38328468',
  ap_senderid: 'sestelemetry-ze',
  ap_events: '[{"type":"powerOff","date":"2026-12-08T10:01:00Z"},{"type":"powerOn","date":"2026-12-08T12:03:00Z"}]',
}

type Call = { url: string; method: string; body: Record<string, unknown> | undefined }

// stubAPI answers the page's calls and records them.
function stubAPI(reply: (call: Call) => Response | undefined = () => undefined) {
  const calls: Call[] = []
  let state = stored
  vi.stubGlobal(
    'fetch',
    vi.fn<typeof fetch>(async (input, init) => {
      const call: Call = {
        url: String(input),
        method: init?.method ?? 'GET',
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
      }
      calls.push(call)
      const custom = reply(call)
      if (custom) return custom
      if (call.method === 'PUT') {
        state = { ...state, ...(call.body as object), saved: true, sync: { ...state.sync, enabled: !!call.body?.enabled } }
      }
      return new Response(JSON.stringify(state), { headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return calls
}

function renderPage() {
  render(
    <AuthContext.Provider
      value={{ me: admin, access: accessFor(admin), logout: vi.fn(async () => {}), refreshMe: vi.fn(async () => {}) }}
    >
      <CrmSettingsPage />
    </AuthContext.Provider>,
  )
}

describe('CRM outage reports settings page', () => {
  beforeEach(() => window.history.replaceState({}, '', '/?view=crm'))
  afterEach(() => vi.unstubAllGlobals())

  it('shows every site with its latest day and what the CRM said', async () => {
    stubAPI()
    renderPage()
    expect(await screen.findByText('sestelemetry-ze')).toBeInTheDocument()
    expect(screen.getByText('38328468')).toBeInTheDocument()
    expect(screen.getByText(/CRM відхилила.*0x80044331 A validation error occurred\./)).toBeInTheDocument()
    expect(screen.getByText('не надсилається: немає ЄДРПОУ або відправника')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()
  })

  it('saves the switch and the address', async () => {
    const calls = stubAPI()
    renderPage()
    await screen.findByText('sestelemetry-ze')
    fireEvent.click(screen.getByLabelText('Надсилати щодобові звіти в CRM'))
    fireEvent.change(screen.getByLabelText('Адреса CRM'), { target: { value: ' https://crm.example/api ' } })
    fireEvent.change(screen.getByLabelText('Origin'), { target: { value: ' https://sestelemetry.agroprosperis.com ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))

    expect(await screen.findByText('Збережено')).toBeInTheDocument()
    const put = calls.find((c) => c.method === 'PUT')
    expect(put?.url).toContain('/api/v1/crm-outage-settings')
    expect(put?.body).toEqual({
      enabled: true,
      url: 'https://crm.example/api',
      origin: 'https://sestelemetry.agroprosperis.com',
    })
    expect(screen.getByLabelText('Origin')).toHaveValue('https://sestelemetry.agroprosperis.com')
  })

  it('shows a refused save in the CRM address field error', async () => {
    stubAPI((call) =>
      call.method === 'PUT' ? new Response('адреса CRM має бути повною адресою http(s)://…', { status: 400 }) : undefined,
    )
    renderPage()
    await screen.findByText('sestelemetry-ze')
    fireEvent.change(screen.getByLabelText('Адреса CRM'), { target: { value: 'crm.example' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))
    expect(await screen.findByText('адреса CRM має бути повною адресою http(s)://…')).toBeInTheDocument()
  })

  it('previews a day without posting, then posts it by hand', async () => {
    const calls = stubAPI((call) => {
      if (call.url.endsWith('/preview')) {
        return new Response(
          JSON.stringify({ organization_id: 'ze', date: '2026-12-08', ready: true, has_data: true, coverage_pct: 99.5, event_count: 2, body }),
        )
      }
      if (call.url.endsWith('/send')) {
        return new Response(
          JSON.stringify({
            organization_id: 'ze',
            date: '2026-12-08',
            status: 'sent',
            event_count: 2,
            coverage_pct: 99.5,
            http_status: 200,
            body,
          }),
        )
      }
      return undefined
    })
    renderPage()
    await screen.findByText('sestelemetry-ze')
    fireEvent.change(screen.getByLabelText('Доба (за київським часом)'), { target: { value: '2026-12-08' } })

    fireEvent.click(screen.getByRole('button', { name: 'Переглянути тіло' }))
    const pre = await screen.findByLabelText('Тіло запиту')
    expect(pre.textContent).toContain('"ap_senderid": "sestelemetry-ze"')
    expect(pre.textContent).toContain('powerOff')
    expect(screen.getByText(/мережі немає 12:01 · мережа є 14:03/)).toBeInTheDocument()
    expect(calls.some((c) => c.url.endsWith('/send'))).toBe(false)
    expect(calls.find((c) => c.url.endsWith('/preview'))?.body).toEqual({ organization_id: 'ze', date: '2026-12-08' })

    fireEvent.click(screen.getByRole('button', { name: 'Надіслати за дату' }))
    const sent = await screen.findByLabelText('Надіслане тіло')
    expect(sent).toBeInTheDocument()
    expect(screen.getByText(/08\.12\.2026 — надіслано, подій 2/)).toBeInTheDocument()
    expect(calls.find((c) => c.url.endsWith('/send'))?.body).toEqual({ organization_id: 'ze', date: '2026-12-08' })
  })

  it('says so when the day has no readings, and refuses a site without a sender id', async () => {
    stubAPI((call) =>
      call.url.endsWith('/preview')
        ? new Response(JSON.stringify({ organization_id: 'ze', date: '2026-12-01', ready: true, has_data: false, coverage_pct: 0, event_count: 0 }))
        : undefined,
    )
    renderPage()
    await screen.findByText('sestelemetry-ze')
    fireEvent.click(screen.getByRole('button', { name: 'Переглянути тіло' }))
    expect(await screen.findByText(/немає жодного виміру мережі, звіт не надсилається/)).toBeInTheDocument()
    expect(screen.queryByLabelText('Тіло запиту')).not.toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Обʼєкт'), { target: { value: 'ab' } })
    const send = screen.getByRole('button', { name: 'Надіслати за дату' })
    expect(send).toBeDisabled()
    expect(send).toHaveAttribute('title', 'У паспорті обʼєкта немає ЄДРПОУ або ідентифікатора відправника')
  })

  it('shows what the CRM refused after a hand post', async () => {
    stubAPI((call) =>
      call.url.endsWith('/send')
        ? new Response(
            JSON.stringify({
              organization_id: 'ze',
              date: '2026-12-08',
              status: 'rejected',
              event_count: 2,
              coverage_pct: 99.5,
              http_status: 400,
              error_code: '0x80044331',
              error_message: "The length of the 'ap_senderid' attribute exceeded the maximum allowed length of '100'.",
              body,
            }),
          )
        : undefined,
    )
    renderPage()
    await screen.findByText('sestelemetry-ze')
    fireEvent.change(screen.getByLabelText('Доба (за київським часом)'), { target: { value: '2026-12-08' } })
    fireEvent.click(screen.getByRole('button', { name: 'Надіслати за дату' }))
    await waitFor(() => expect(screen.getByLabelText('Надіслане тіло')).toBeInTheDocument())
    const banner = screen.getByLabelText('Надіслане тіло').closest('.alerts-banner') as HTMLElement
    expect(within(banner).getByText(/0x80044331 The length of the 'ap_senderid'/)).toBeInTheDocument()
    expect(banner).toHaveClass('alerts-banner-error')
  })
})

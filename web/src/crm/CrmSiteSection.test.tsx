import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CrmSiteSection } from './CrmSiteSection'
import type { CrmSite } from './crmClient'

const site: CrmSite = {
  organization_id: 'ze',
  edrpou: '38328468',
  sender_id: 'sestelemetry-ze',
  ready: true,
  saved: true,
  enabled: true,
  grid_voltage_mask: 0xc0,
  signal: 'voltage',
  recent: [
    { organization_id: 'ze', date: '2026-12-08', status: 'sent', event_count: 2, coverage_pct: 100, sent_at: '2026-12-09T00:20:00Z' },
    {
      organization_id: 'ze',
      date: '2026-12-07',
      status: 'rejected',
      event_count: 0,
      coverage_pct: 100,
      error_code: '0x80044331',
      error_message: 'A validation error occurred.',
    },
  ],
}

type Call = { url: string; method: string; body: Record<string, unknown> | undefined }

function stubAPI(state: CrmSite, reply: (call: Call) => Response | undefined = () => undefined) {
  const calls: Call[] = []
  let current = state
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
        const b = call.body as { edrpou: string; sender_id: string; grid_voltage_mask: number }
        current = { ...current, ...b, ready: !!b.edrpou && !!b.sender_id, signal: b.grid_voltage_mask ? 'voltage' : 'breakers' }
      }
      return new Response(JSON.stringify(current), { headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return calls
}

describe('CRM passport block', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('shows the latest day and the days before it, with the CRM own words on a refusal', async () => {
    stubAPI(site)
    render(<CrmSiteSection organizationID="ze" canEdit />)
    expect(await screen.findByDisplayValue('38328468')).toBeInTheDocument()
    expect(screen.getByDisplayValue('sestelemetry-ze')).toBeInTheDocument()
    expect(screen.getAllByText(/08\.12\.2026 — надіслано, подій 2, покриття 100 %/).length).toBeGreaterThan(0)
    expect(screen.getByText(/07\.12\.2026 — CRM відхилила.*0x80044331 A validation error occurred\./)).toBeInTheDocument()
  })

  it('saves the typed fields trimmed', async () => {
    const calls = stubAPI(site)
    render(<CrmSiteSection organizationID="ze" canEdit />)
    const sender = await screen.findByDisplayValue('sestelemetry-ze')
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()
    fireEvent.change(sender, { target: { value: '  Жмеринський елеватор  ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))

    expect(await screen.findByText(/Збережено\./)).toBeInTheDocument()
    const put = calls.find((c) => c.method === 'PUT')
    expect(put?.url).toContain('/api/v1/crm-outage-site?organization_id=ze')
    expect(put?.body).toEqual({ edrpou: '38328468', sender_id: 'Жмеринський елеватор', grid_voltage_mask: 0xc0 })
  })

  // The CRM's events by the oblenergo's voltage on the incomers where the
  // relays' bits are known; cleared, by the breakers.
  it('says what the events are read from and takes the relays bits in hex', async () => {
    const calls = stubAPI(site)
    render(<CrmSiteSection organizationID="ze" canEdit />)
    expect(await screen.findByText(/Події рахуються за напругою обленерго на вводах \(реле РН\) \(біти 0xC0 входів Encombi\)/)).toBeInTheDocument()
    const mask = screen.getByLabelText(/Біти напруги вводів/)
    expect(mask).toHaveValue('0xC0')
    fireEvent.change(mask, { target: { value: 'zz' } })
    expect(screen.getByText(/Біти напруги — шістнадцяткове число/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()
    fireEvent.change(mask, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))
    expect(await screen.findByText(/Події рахуються за вимикачами вводів\./)).toBeInTheDocument()
    expect(calls.find((c) => c.method === 'PUT')?.body).toMatchObject({ grid_voltage_mask: 0 })
  })

  it('refuses a malformed ЄДРПОУ and a sender id over 100 characters before asking the server', async () => {
    stubAPI(site)
    render(<CrmSiteSection organizationID="ze" canEdit />)
    const edrpou = await screen.findByDisplayValue('38328468')
    fireEvent.change(edrpou, { target: { value: '3832' } })
    expect(screen.getByText('ЄДРПОУ — 8 цифр (для ФОП — 10).')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()

    fireEvent.change(edrpou, { target: { value: '38328468' } })
    fireEvent.change(screen.getByDisplayValue('sestelemetry-ze'), { target: { value: 'я'.repeat(101) } })
    expect(screen.getByText('Ідентифікатор відправника — не довше 100 символів.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Зберегти' })).toBeDisabled()
  })

  it('says why nothing goes: a missing sender id, then the system switch', async () => {
    stubAPI({ ...site, sender_id: '', ready: false, recent: [] })
    const { unmount } = render(<CrmSiteSection organizationID="ze" canEdit />)
    expect(await screen.findByText('Звіт не надсилається: заповніть ЄДРПОУ і ідентифікатор відправника.')).toBeInTheDocument()
    unmount()

    stubAPI({ ...site, enabled: false })
    render(<CrmSiteSection organizationID="ze" canEdit />)
    expect(await screen.findByText(/Надсилання в CRM вимкнено для всієї системи/)).toBeInTheDocument()
  })

  it('shows the fields as text to whoever cannot edit them', async () => {
    stubAPI(site)
    render(<CrmSiteSection organizationID="ze" canEdit={false} />)
    expect(await screen.findByText(/ЄДРПОУ: 38328468\. Відправник: sestelemetry-ze\./)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Зберегти' })).not.toBeInTheDocument()
  })

  it('shows what the server refused', async () => {
    stubAPI(site, (call) =>
      call.method === 'PUT' ? new Response('ЄДРПОУ складається лише з цифр', { status: 400 }) : undefined,
    )
    render(<CrmSiteSection organizationID="ze" canEdit />)
    const sender = await screen.findByDisplayValue('sestelemetry-ze')
    fireEvent.change(sender, { target: { value: 'інший' } })
    fireEvent.click(screen.getByRole('button', { name: 'Зберегти' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('ЄДРПОУ складається лише з цифр')
  })
})

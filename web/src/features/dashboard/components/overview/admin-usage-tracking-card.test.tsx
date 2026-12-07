import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { AdminUsageTrackingCard } from './admin-usage-tracking-card'

const mocks = vi.hoisted(() => ({
  flow: vi.fn(),
  summary: vi.fn(),
}))

const i18n = vi.hoisted(() => ({
  t: (key: string, options?: Record<string, unknown>) =>
    options
      ? Object.entries(options).reduce(
          (text, [name, value]) => text.replace(`{{${name}}}`, String(value)),
          key
        )
      : key,
  i18n: { language: 'en' },
}))

vi.mock('react-i18next', () => ({ useTranslation: () => i18n }))
vi.mock('@/features/dashboard/api', () => ({
  getFlowQuotaDates: mocks.flow,
  getAdminSummary: mocks.summary,
}))
vi.mock('@/stores/auth-store', () => {
  const state = () => ({ auth: { user: { id: 1, role: 100 }, session: { sid: 's' } } })
  return {
    useAuthStore: Object.assign(
      (selector: (value: ReturnType<typeof state>) => unknown) =>
        selector(state()),
      { getState: state }
    ),
  }
})

const range = { start: new Date(2026, 10, 1), end: new Date(2026, 10, 20, 12) }

function renderCard() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  return render(
    <QueryClientProvider client={client}>
      <AdminUsageTrackingCard range={range} excludeInternal />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  // 500,000 quota = 1 credit in USD display mode.
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
  mocks.flow.mockResolvedValue({
    success: true,
    data: [
      { user_id: 7, username: 'alice', token_id: 3, token_name: 'prod', model_name: 'gpt-4o', count: 40, quota: 37_458_114 },
      { user_id: 8, username: 'bob', token_id: 4, token_name: 'dev', model_name: 'gpt-4o-mini', count: 5, quota: 250_000 },
    ],
  })
})

beforeEach(() => {
  mocks.summary.mockResolvedValue({
    success: true,
    data: {
      requests_by_user: [
        { user_id: 7, username: 'alice', total: 200, errors: 10, cancelled: 8, no_response: 3 },
        { user_id: 8, username: 'bob', total: 5, errors: 0, cancelled: 0, no_response: 0 },
      ],
    },
  })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('AdminUsageTrackingCard', () => {
  it('shows each customer success rate and splits client cancels', async () => {
    renderCard()

    // Client cancels are already outside total and errors: 190 / 200. At the
    // 5% error line the KPI cards use, the rate is still green.
    const alice = await screen.findByText('95% success')
    expect(alice.className).toContain('text-emerald-600')
    expect(
      screen.getByText('3 no upstream response · 7 other errors · 8 client cancelled (not counted)')
    ).toBeTruthy()
    expect(screen.getByText('100% success')).toBeTruthy()
    expect(mocks.summary).toHaveBeenCalledWith(
      expect.objectContaining({ exclude_internal: true })
    )
  })

  it('counts successes and errors per customer like the Requests KPI', async () => {
    renderCard()

    // Usage rows hold only billed successes (alice 40); the summary total
    // (200) also holds her errors and leaves client cancels out.
    expect(await screen.findByText(/^200 req/)).toBeTruthy()
    expect(screen.getByText(/^5 req/)).toBeTruthy()
    expect(screen.queryByText(/^40 req/)).toBeNull()
  })

  it('shows client cancels for a customer with no counted request', async () => {
    mocks.summary.mockResolvedValue({
      success: true,
      data: {
        requests_by_user: [
          { user_id: 7, username: 'alice', total: 200, errors: 0, cancelled: 0, no_response: 0 },
          { user_id: 8, username: 'bob', total: 0, errors: 0, cancelled: 2, no_response: 0 },
        ],
      },
    })
    renderCard()

    expect(await screen.findByText('2 client cancelled (not counted)')).toBeTruthy()
    // Only alice has a success rate; bob has nothing to divide by.
    expect(screen.getAllByText(/% success/)).toHaveLength(1)
  })

  it('marks a success rate under 90% red and keeps a small share visible', async () => {
    mocks.summary.mockResolvedValue({
      success: true,
      data: {
        requests_by_user: [
          { user_id: 7, username: 'alice', total: 100, errors: 7, cancelled: 0, no_response: 0 },
          { user_id: 8, username: 'bob', total: 10, errors: 2, cancelled: 0, no_response: 0 },
        ],
      },
    })
    renderCard()

    expect((await screen.findByText('93% success')).className).toContain('text-amber-600')
    expect(screen.getByText('80% success').className).toContain('text-red-600')
    // bob spent 250,000 of 37,708,114 quota: 0.7%, not a rounded 1%.
    expect(screen.getByText(/· 0\.7%/)).toBeTruthy()
  })

  it('ranks customers in credits, never raw quota units', async () => {
    renderCard()

    expect(await screen.findByText('Top customers')).toBeTruthy()
    expect((await screen.findAllByText(/74\.92 credit/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/0\.5 credit/).length).toBeGreaterThan(0)
    expect(screen.queryByText(/37,458,114/)).toBeNull()
    expect(screen.queryByText(/37,708,114/)).toBeNull()
    const names = screen.getAllByRole('listitem').map((item) => item.textContent ?? '')
    expect(names[0]).toContain('alice')
    expect(names[1]).toContain('bob')
  })

  it('follows the page range and hides internal accounts', async () => {
    renderCard()

    await screen.findAllByText(/74\.92 credit/)
    expect(mocks.flow).toHaveBeenCalledWith(
      {
        start_timestamp: Math.floor(range.start.getTime() / 1000),
        end_timestamp: Math.floor(range.end.getTime() / 1000),
        exclude_internal: true,
      },
      true
    )
    expect(screen.queryByText(/days/)).toBeNull()
  })

  it('computes shares from every row, not only the rows shown', async () => {
    mocks.flow.mockResolvedValue({
      success: true,
      data: Array.from({ length: 12 }, (_, index) => ({
        user_id: index + 1,
        username: `user-${index + 1}`,
        token_id: index + 1,
        model_name: 'gpt-4o',
        count: 1,
        quota: 500_000,
      })),
    })
    renderCard()

    // 12 equal customers: each is 1/12 = 8.3%, although only the top 10 are drawn.
    expect((await screen.findAllByText(/· 8\.3%/)).length).toBe(10)
    expect(screen.getAllByRole('listitem')).toHaveLength(10)
  })

  it('merges node and channel splits into one row per user, key and model', async () => {
    mocks.flow.mockResolvedValue({
      success: true,
      data: [
        { user_id: 7, username: 'alice', node_name: 'a1', channel_id: 26, token_id: 3, token_name: 'prod', model_name: 'claude-opus', count: 30, quota: 3_000_000 },
        { user_id: 7, username: 'alice', node_name: 'b2', channel_id: 26, token_id: 3, token_name: 'prod', model_name: 'claude-opus', count: 12, quota: 1_000_000 },
        { user_id: 7, username: 'alice', node_name: 'b2', channel_id: 29, token_id: 3, token_name: 'prod', model_name: 'claude-opus', count: 1, quota: 500_000 },
        { user_id: 7, username: 'alice', node_name: 'a1', channel_id: 26, token_id: 3, token_name: 'prod', model_name: 'claude-sonnet', count: 9, quota: 2_000_000 },
      ],
    })
    renderCard()

    await screen.findByText('claude-sonnet')
    const opusRows = screen
      .getAllByRole('row')
      .filter((row) => row.textContent?.includes('claude-opus'))
    expect(opusRows).toHaveLength(1)
    expect(opusRows[0].textContent).toContain('43')
    expect(opusRows[0].textContent).toContain('9 credit')
  })
})


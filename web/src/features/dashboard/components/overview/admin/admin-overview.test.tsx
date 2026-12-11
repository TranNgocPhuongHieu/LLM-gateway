import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { AdminOverview } from './admin-overview'
import {
  formatProfitMargin,
  formatVnd,
  parseViNumber,
} from './profit-format'
import { PROFIT_TEST_ROWS } from './profit-rows.fixture'

const mocks = vi.hoisted(() => ({
  summary: vi.fn(),
  errorSummary: vi.fn(),
  quotaDates: vi.fn(),
  profit: vi.fn(),
  lastChartSpec: undefined as Record<string, unknown> | undefined,
}))

// Stable t: react-i18next must not return a new function on each render.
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
vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, to }: { children: React.ReactNode; to: string }) => (
    <a href={to}>{children}</a>
  ),
}))
vi.mock('@/lib/vchart', () => ({
  VChart: (props: { spec?: Record<string, unknown> }) => {
    mocks.lastChartSpec = props.spec
    return null
  },
  VCHART_OPTION: {},
}))
vi.mock('@/lib/use-chart-theme', () => ({
  useChartTheme: () => ({ resolvedTheme: 'light', themeReady: true }),
}))
vi.mock('../../../api', () => ({
  getAdminSummary: mocks.summary,
  getAdminErrorSummary: mocks.errorSummary,
  getUserQuotaDates: mocks.quotaDates,
  getAdminProfit: mocks.profit,
}))
vi.mock('../admin-usage-tracking-card', () => ({
  AdminUsageTrackingCard: (props: { excludeInternal?: boolean }) => (
    <div>usage-tracking exclude={String(props.excludeInternal)}</div>
  ),
}))
vi.mock('../recent-usage-panel', () => ({
  RecentUsagePanel: (props: {
    range?: { start_timestamp: number } | null
    limit?: number
  }) => (
    <div>
      recent-usage from={props.range?.start_timestamp ?? 'all'} limit=
      {props.limit}
    </div>
  ),
}))
vi.mock('@/stores/auth-store', () => {
  const state = () => ({ auth: { user: { id: 1 }, session: { sid: 's' } } })
  return {
    useAuthStore: Object.assign(
      (selector: (value: ReturnType<typeof state>) => unknown) =>
        selector(state()),
      { getState: state }
    ),
  }
})

const range = { start: new Date(2026, 10, 19), end: new Date(2026, 10, 19, 12) }

const summaryData = {
  topup: {
    // Credited quota includes bonus and old USDT snapshots: 1,950 credits at
    // 500,000 quota per credit. The KPI must use paid_vnd instead.
    credited_quota: 975_000_000,
    paid_vnd: 1_700_000, // 1,700 credits
    bonus_vnd: 250_000, // 250 credits
    count: 12,
    pending_count: 3,
    by_method: [
      { method: 'sepay', currency: 'VND', amount: 1_200_000, count: 10, paid_vnd: 1_200_000, bonus_vnd: 200_000 },
      { method: 'usdt', currency: 'USDT', amount: 50, count: 2, paid_vnd: 500_000, bonus_vnd: 50_000 },
    ],
  },
  users: {
    new_users: 40,
    new_google_users: 9,
    signup_quota_granted: 5_000_000, // 10 credits
    active_users: 77,
  },
  requests: { total: 2000, errors: 50, cancelled: 30 },
  usage: { consumed_quota: 50_000_000 },
}

function renderOverview(customRange = range) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  return render(
    <QueryClientProvider client={client}>
      <AdminOverview range={customRange} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  if (!window.matchMedia) {
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      value: () => ({
        matches: false,
        addEventListener: () => {},
        removeEventListener: () => {},
      }),
    })
  }
  window.localStorage.clear()
  // Credits are shown 1:1 with quota / 500,000 in USD display mode.
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
  mocks.summary.mockResolvedValue({ success: true, data: summaryData })
  mocks.errorSummary.mockResolvedValue({
    success: true,
    data: {
      total: 2,
      truncated: false,
      categories: [
        { category: 'insufficient_balance', count: 2, last_at: 1_700_000_000, model_name: 'gpt-4o' },
      ],
    },
  })
  mocks.quotaDates.mockResolvedValue({ success: true, data: [] })
  // The API returns the rows of local days inside the requested range.
  mocks.profit.mockImplementation(
    async (params: { start_timestamp: number; end_timestamp: number }) => ({
      success: true,
      data: {
        rows: PROFIT_TEST_ROWS.filter((row) => {
          const [y, m, d] = row.day.split('-').map(Number)
          const dayStart = new Date(y, m - 1, d).getTime() / 1000
          return dayStart >= params.start_timestamp && dayStart <= params.end_timestamp
        }),
      },
    })
  )
})

afterEach(() => {
  cleanup()
  mocks.lastChartSpec = undefined
  vi.clearAllMocks()
})

describe('AdminOverview', () => {
  it('shows system-wide KPI cards with credits instead of raw quota', async () => {
    renderOverview()

    // Revenue is the money paid, not the credited quota (which includes bonus).
    expect(await screen.findByText('Top-up revenue')).toBeTruthy()
    expect(screen.getByText('1,700 credit')).toBeTruthy()
    expect(screen.queryByText('1,950 credit')).toBeNull()
    expect(screen.queryByText(/975,000,000/)).toBeNull()
    expect(screen.getByText('+ 250 credit bonus granted')).toBeTruthy()
    expect(screen.getByText('SePay 1,200,000 VND')).toBeTruthy()
    expect(screen.getByText('USDT 50')).toBeTruthy()

    expect(screen.getByText('≈ 1,700,000 VND · 12 orders')).toBeTruthy()

    // Pending top-ups are a prominent banner linking to the review page.
    const banner = screen.getByText('3 top-up orders need review').closest('a')
    expect(banner?.getAttribute('href')).toBe('/topup-management')

    expect(screen.getByText('Credits customers used')).toBeTruthy()
    expect(screen.getByText('100 credit')).toBeTruthy()

    expect(screen.getByText('77')).toBeTruthy()
    expect(screen.getByText('40 new signups (9 via Google)')).toBeTruthy()
    expect(screen.getByText('Granted 10 credit at signup')).toBeTruthy()

    expect(screen.getByText('2,000')).toBeTruthy()
    expect(screen.getByText(/Error rate 2\.5%/).className).not.toContain('text-destructive')
    // Client cancels are outside the total and the error rate.
    expect(screen.getByText('30 client cancels not counted')).toBeTruthy()

    expect(mocks.summary).toHaveBeenCalledWith({
      start_timestamp: Math.floor(range.start.getTime() / 1000),
      end_timestamp: Math.floor(range.end.getTime() / 1000),
      exclude_internal: true,
    })
  })

  it('hides internal accounts by default and remembers turning it off', async () => {
    const { unmount } = renderOverview()

    expect(await screen.findByText('usage-tracking exclude=true')).toBeTruthy()
    expect(mocks.errorSummary).toHaveBeenCalledWith(
      expect.objectContaining({ exclude_internal: true })
    )
    expect(mocks.quotaDates).toHaveBeenCalledWith(
      expect.objectContaining({ exclude_internal: true }),
      true
    )

    fireEvent.click(screen.getByRole('switch'))

    expect(await screen.findByText('usage-tracking exclude=false')).toBeTruthy()
    await waitFor(() =>
      expect(mocks.summary).toHaveBeenLastCalledWith(
        expect.objectContaining({ exclude_internal: false })
      )
    )
    expect(window.localStorage.getItem('admin-overview:exclude-internal')).toBe('false')

    unmount()
    renderOverview()
    expect(await screen.findByText('usage-tracking exclude=false')).toBeTruthy()
  })

  it('passes the page range to the recent requests panel', async () => {
    renderOverview()

    expect(
      await screen.findByText(
        `recent-usage from=${Math.floor(range.start.getTime() / 1000)} limit=5`
      )
    ).toBeTruthy()
  })

  it('states how many errors are grouped when the summary is truncated', async () => {
    mocks.errorSummary.mockResolvedValue({
      success: true,
      data: {
        total: 5000,
        truncated: true,
        categories: [
          { category: 'insufficient_balance', count: 5000, last_at: 1_700_000_000, model_name: 'gpt-4o' },
        ],
      },
    })
    renderOverview()

    expect(
      await screen.findByText(
        'Counts cover only the 5,000 most recent errors in this period; older errors are not grouped here.'
      )
    ).toBeTruthy()
  })

  it('shows top-up revenue as VND / 1,000 credits with a custom display currency', async () => {
    // Production display: CUSTOM currency at 26,000. Quota values go through
    // the currency rate, but order VND must stay 1 credit = 1,000 VND.
    useSystemConfigStore.getState().setConfig({
      currency: { ...DEFAULT_CURRENCY_CONFIG },
    })
    renderOverview()

    expect(await screen.findByText('1,700 credit')).toBeTruthy()
    expect(screen.getByText('+ 250 credit bonus granted')).toBeTruthy()
    expect(screen.queryByText(/44,200/)).toBeNull()
  })

  it('labels a rise from an almost empty previous period as new', async () => {
    const currentStart = Math.floor(range.start.getTime() / 1000)
    mocks.summary.mockImplementation(async (params: { start_timestamp: number }) => ({
      success: true,
      data:
        params.start_timestamp === currentStart
          ? summaryData
          : { ...summaryData, requests: { total: 10, errors: 0 } },
    }))
    renderOverview()

    // 2,000 vs 10 requests = +19,900%: no percentage is shown.
    expect(await screen.findByText('New')).toBeTruthy()
    expect(screen.queryByText(/999%|19,900/)).toBeNull()
  })

  it('compares each KPI with the previous period and flags a high error rate', async () => {
    const currentStart = Math.floor(range.start.getTime() / 1000)
    mocks.summary.mockImplementation(async (params: { start_timestamp: number }) => ({
      success: true,
      data:
        params.start_timestamp === currentStart
          ? { ...summaryData, requests: { total: 2000, errors: 120 } }
          : {
              ...summaryData,
              topup: { ...summaryData.topup, paid_vnd: 2_000_000 },
              users: { ...summaryData.users, active_users: 70 },
              requests: { total: 1600, errors: 10 },
              usage: { consumed_quota: 0 },
            },
    }))
    renderOverview()

    // 1.7M vs 2M paid, 77 vs 70 active, 2,000 vs 1,600 requests.
    expect(await screen.findByText('▼ 15%')).toBeTruthy()
    expect(screen.getByText('▲ 10%')).toBeTruthy()
    expect(screen.getByText('▲ 25%')).toBeTruthy()
    // No consumption in the previous period: no percentage.
    expect(screen.getAllByText(/[▲▼]/)).toHaveLength(3)
    // The previous window is the same clock window one day earlier.
    expect(mocks.summary).toHaveBeenCalledWith(
      expect.objectContaining({
        start_timestamp: currentStart - 24 * 60 * 60,
        end_timestamp: Math.floor(range.end.getTime() / 1000) - 24 * 60 * 60,
      })
    )
    // 120 / 2,000 = 6% is above the 5% alert threshold.
    expect(screen.getByText(/Error rate 6%/).className).toContain('text-destructive')
  })

  it('hides the pending banner when no top-ups are waiting', async () => {
    mocks.summary.mockResolvedValue({
      success: true,
      data: { ...summaryData, topup: { ...summaryData.topup, pending_count: 0 } },
    })
    renderOverview()

    expect(await screen.findByText('1,700 credit')).toBeTruthy()
    expect(screen.queryByText(/need review/)).toBeNull()
  })

  it('shows a system summary error without customer content', async () => {
    mocks.summary.mockRejectedValue(new Error('500'))
    renderOverview()

    expect(await screen.findByText('Could not load system summary.')).toBeTruthy()
  })

  it('groups system-wide errors by cause without customer top-up hints', async () => {
    renderOverview()

    expect(await screen.findByText('Insufficient balance')).toBeTruthy()
    expect(screen.queryByText('Top up your wallet')).toBeNull()
    expect(mocks.errorSummary).toHaveBeenCalledWith(
      expect.objectContaining({
        start_timestamp: Math.floor(range.start.getTime() / 1000),
        end_timestamp: Math.floor(range.end.getTime() / 1000),
      })
    )
  })

  it('lists client cancels apart from system errors', async () => {
    mocks.errorSummary.mockResolvedValue({
      success: true,
      data: {
        total: 9,
        truncated: false,
        cancelled: 7,
        categories: [
          { category: 'client_cancelled', count: 7, last_at: 1_700_000_000, model_name: 'gpt-4o' },
          { category: 'insufficient_balance', count: 2, last_at: 1_700_000_000, model_name: 'gpt-4o' },
        ],
      },
    })
    renderOverview()

    expect(await screen.findByText('Insufficient balance')).toBeTruthy()
    expect(screen.queryByText('Cancelled by the client')).toBeNull()
    expect(screen.getByText('7 cancelled by clients, not counted as errors')).toBeTruthy()
  })

  it('drops the duplicate distribution chart and the models link', async () => {
    renderOverview()

    expect(await screen.findByText('Credits consumed')).toBeTruthy()
    expect(screen.queryByText('View model call analytics on the Models tab')).toBeNull()
    expect(screen.queryByText('Quota Distribution')).toBeNull()
    expect(screen.getByText(/^usage-tracking/)).toBeTruthy()
    expect(screen.getByText(/^recent-usage/)).toBeTruthy()
  })
})

const decRange = {
  start: new Date(2026, 11, 1),
  end: new Date(2026, 11, 10, 23, 59, 59),
}

describe('AdminOverview Profit view', () => {
  it('toggles between Activity and Profit and hides the internal-accounts switch in Profit', async () => {
    renderOverview(decRange)

    expect(screen.getByRole('switch')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))

    expect(screen.queryByRole('switch')).toBeNull()
    expect(await screen.findByText('15.717.236 VND')).toBeTruthy()
    expect(screen.getByText('8.447.887 VND')).toBeTruthy()
    // Revenue is what the user receives: vilao's 20% platform fee is deducted.
    expect(screen.getByText(/261\.489 VND platform fee deducted/)).toBeTruthy()
    // Profit and margin cover only requests with a known cost.
    expect(screen.getByText('7.253.226 VND')).toBeTruthy()
    expect(screen.getByText('46,2%')).toBeTruthy()
    expect(screen.getByText('3.632 requests missing base cost')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Add price' })).toBeTruthy()
    // Every figure fell against 21-30/11; the cost change stays uncolored.
    const deltas = screen.getAllByText(/^▼ \d+(?:[.,]\d+)?%$/)
    expect(deltas).toHaveLength(4)
    expect(deltas.filter((el) => el.className.includes('text-muted-foreground'))).toHaveLength(1)
  })

  it('renders Dec 1-10 models, null missing cost, loss badge, sorting, and View all', async () => {
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))

    const table = await screen.findByRole('table')
    expect(within(table).getByText('claude-opus-5-5')).toBeTruthy()
    expect(within(table).getByText('13.252.061 VND')).toBeTruthy()
    expect(within(table).getByText('6.754.842 VND')).toBeTruthy()

    expect(within(table).getByText('claude-sonnet-5-5')).toBeTruthy()
    expect(within(table).getByText('1.754.616 VND')).toBeTruthy()
    expect(within(table).getByText('1.304.921 VND')).toBeTruthy()

    // haiku-5-5 loses money on Claude-kiro; its 3.603 XPiki requests have no cost.
    expect(within(table).getByText('claude-haiku-5-5')).toBeTruthy()
    expect(within(table).getByText('174.657 VND')).toBeTruthy()
    expect(within(table).getByText('226.488 VND')).toBeTruthy()
    expect(within(table).getByText('-67.829 VND').className).toContain('text-destructive')
    expect(within(table).getByText('Loss')).toBeTruthy()

    // 10 data rows + header first; fable-5 (no rate at all) only after View all.
    expect(within(table).getAllByRole('row')).toHaveLength(11)
    expect(within(table).queryByText('claude-fable-5')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'View all' }))
    expect(within(table).getAllByRole('row')).toHaveLength(22)

    // Missing cost is never coerced to 0.
    const fableRow = within(table).getByText('claude-fable-5').closest('tr')!
    expect(within(fableRow).getAllByText('—').length).toBeGreaterThanOrEqual(2)
    expect(within(fableRow).getByLabelText('Excludes 11 requests')).toBeTruthy()

    const profitSortBtn = within(table).getByRole('button', { name: 'Net profit' })
    fireEvent.click(profitSortBtn)
    expect(within(table).getAllByRole('row')[1]?.textContent).toContain('claude-opus-5-5')
    fireEvent.click(profitSortBtn)
    expect(within(table).getAllByRole('row')[1]?.textContent).toContain('claude-haiku-5-5')

    const mobileList = screen.getByTestId('profit-breakdown-mobile-list')
    expect(within(mobileList).getByText('Revenue: 13.252.061 VND')).toBeTruthy()
  })

  it('configures stacked daily chart with the provisional today bar', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.setSystemTime(new Date(2026, 11, 10, 12, 0, 0))
    try {
      renderOverview(decRange)
      fireEvent.click(screen.getByRole('button', { name: 'Profit' }))

      await waitFor(() => expect(mocks.lastChartSpec).toBeTruthy())
      const spec = mocks.lastChartSpec as {
        data: { values: Array<Record<string, unknown>> }[]
        bar: { style: { fillOpacity: (d: Record<string, unknown>) => number } }
        tooltip: {
          dimension: {
            title: { value: (d: Record<string, unknown>) => string }
            updateTitle: (t: { value?: unknown }) => { value?: unknown }
          }
        }
      }
      const values = spec.data[0].values
      // No day of 01-10/12 lost money, so no bar goes below zero.
      expect(values.filter((v) => Number(v.amount) < 0)).toHaveLength(0)

      const todayDatum = values.find((v) => v.isToday === true)!
      const pastDatum = values.find((v) => v.isToday === false)!
      expect(todayDatum).toBeTruthy()
      expect(spec.bar.style.fillOpacity(todayDatum)).toBeLessThan(
        spec.bar.style.fillOpacity(pastDatum)
      )
      expect(spec.tooltip.dimension.title.value(todayDatum)).toContain(
        '(provisional)'
      )
      expect(spec.tooltip.dimension.updateTitle({ value: '10/12' }).value).toBe(
        '10/12 (provisional)'
      )
      expect(spec.tooltip.dimension.updateTitle({ value: '09/12' }).value).toBe(
        '09/12'
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens Model detail sheet with channel breakdown and unit price grid highlighting loss cost', async () => {
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))

    const table = await screen.findByRole('table')
    fireEvent.click(within(table).getByText('claude-haiku-5-5'))

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Breakdown by channel')).toBeTruthy()
    expect(within(dialog).getAllByText('Claude-kiro')).toHaveLength(2)
    expect(within(dialog).getByText('Unit price / 1M tokens')).toBeTruthy()
    expect(within(dialog).getByText(/Missing price/)).toBeTruthy()
    expect(within(dialog).getByText(/Not applicable/)).toBeTruthy()

    // Claude-kiro output cost (3.857) > selling price (1.000) is marked red.
    const overpricedCell = within(dialog).getByText('3.857')
    expect(overpricedCell.className).toContain('text-destructive')

    // Switching to Channel dimension shows breakdown by model without unit grid.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    fireEvent.click(screen.getByRole('button', { name: 'Channel' }))
    const channelTable = await screen.findByRole('table')
    fireEvent.click(within(channelTable).getByText('Claude-kiro'))

    const channelDialog = await screen.findByRole('dialog')
    expect(within(channelDialog).getByText('Breakdown by model')).toBeTruthy()
    expect(within(channelDialog).queryByText('Unit price / 1M tokens')).toBeNull()
  })

  it('adds an unsaved price draft without changing the figures or history', async () => {
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))
    await screen.findByText('3.632 requests missing base cost')

    fireEvent.click(screen.getByRole('button', { name: 'Add price' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Price settings')).toBeTruthy()

    // XPiki rates come from its key-status conversion table, haiku-5-5 included,
    // shown in VND per 1M tokens: 0,04 credit x 4 x 130 / 150.000 = 138,67.
    const xpikiCard = within(dialog).getByText('Claude-11860 (xpiki)').closest('div.bg-card') as HTMLElement
    expect(within(xpikiCard).queryByText(/No rate for/)).toBeNull()
    const haikuRow = within(xpikiCard).getByText('claude-haiku-5-5').closest('tr') as HTMLElement
    expect(haikuRow.textContent).toContain('138,67')
    expect(within(xpikiCard).getByText('XPiki credits')).toBeTruthy()
    fireEvent.click(within(xpikiCard).getByRole('button', { name: 'Add new price tier' }))

    fireEvent.change(within(xpikiCard).getByLabelText('Effective from'), {
      target: { value: '2026-12-11' },
    })
    fireEvent.change(within(xpikiCard).getByLabelText('claude-haiku-5-5 Input (VND/1M)'), {
      target: { value: '173,33' },
    })
    fireEvent.change(within(xpikiCard).getByLabelText('claude-haiku-5-5 Output (VND/1M)'), {
      target: { value: '866,67' },
    })
    fireEvent.click(within(xpikiCard).getByRole('button', { name: 'Add draft' }))

    expect(await within(xpikiCard).findByText('Unsaved')).toBeTruthy()
    expect(within(xpikiCard).getByText('Current')).toBeTruthy()
    // Drafts are previews: the missing-cost count does not move.
    expect(screen.getByText('3.632 requests missing base cost')).toBeTruthy()

    // Kiro credit keeps the version before the haiku coefficient change:
    // 2,17 x 40 VND = 86,8 VND per 1M input tokens.
    const kiroCard = within(dialog).getByText('Claude-kiro').closest('div.bg-card') as HTMLElement
    expect(within(kiroCard).getByText('Effective from 01/11/2026')).toBeTruthy()
    expect(within(kiroCard).getAllByText('86,8')).toHaveLength(3)
  })

  it('rejects a draft with an invalid number', async () => {
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Price settings' }))
    const dialog = await screen.findByRole('dialog')
    const tokenCard = within(dialog).getByText('Claude-kiro-token').closest('div.bg-card') as HTMLElement
    fireEvent.click(within(tokenCard).getByRole('button', { name: 'Add new price tier' }))
    fireEvent.change(within(tokenCard).getByLabelText('VND per 1M tokens'), {
      target: { value: '4.00' },
    })
    fireEvent.click(within(tokenCard).getByRole('button', { name: 'Add draft' }))
    expect(within(tokenCard).getByRole('alert').textContent).toBe('Enter valid numbers (vi-VN format)')
    expect(within(tokenCard).queryByText('Unsaved')).toBeNull()
  })

  it('filters Profit overview by Source', async () => {
    const user = userEvent.setup()
    renderOverview(decRange)
    await user.click(screen.getByRole('button', { name: 'Profit' }))
    await screen.findByText('15.717.236 VND')

    await user.click(screen.getByRole('combobox', { name: 'Source' }))
    await user.click(await screen.findByRole('option', { name: 'vilao' }))

    expect((await screen.findAllByText('1.045.936 VND')).length).toBeGreaterThanOrEqual(1)
  })

  it('asks the API for the range and the previous period, and shows a load error', async () => {
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))
    await screen.findByText('15.717.236 VND')
    const calls = mocks.profit.mock.calls.map(([params]) => params)
    expect(calls).toContainEqual({
      start_timestamp: decRange.start.getTime() / 1000,
      end_timestamp: Math.floor(decRange.end.getTime() / 1000),
    })
    expect(calls).toContainEqual({
      start_timestamp: new Date(2026, 10, 21).getTime() / 1000,
      end_timestamp: Math.floor(new Date(2026, 10, 30, 23, 59, 59).getTime() / 1000),
    })

    cleanup()
    mocks.profit.mockResolvedValue({ success: false, message: 'boom' })
    renderOverview(decRange)
    fireEvent.click(screen.getByRole('button', { name: 'Profit' }))
    expect((await screen.findByRole('alert')).textContent).toBe('Could not load profit summary.')
  })

  it('formats VND and parses vi-VN price numbers without treating null as zero', () => {
    expect(formatVnd(null)).toBe('—')
    expect(formatVnd(13477759)).toBe('13.477.759 VND')
    expect(formatVnd(-51831)).toBe('-51.831 VND')
    expect(formatProfitMargin(null)).toBe('—')
    expect(formatProfitMargin(48.207)).toBe('48,2%')

    expect(parseViNumber('3.857')).toBe(3857)
    expect(parseViNumber('1.250,5')).toBe(1250.5)
    expect(parseViNumber('1000')).toBe(1000)
    expect(parseViNumber('1.50')).toBeNull()
    expect(parseViNumber('')).toBeNull()
    expect(parseViNumber('abc')).toBeNull()
  })
})

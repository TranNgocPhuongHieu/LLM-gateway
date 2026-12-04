import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { hoursSinceMidnight, PerformanceOverview } from './performance-overview'

const mocks = vi.hoisted(() => ({ summary: vi.fn() }))
const i18n = vi.hoisted(() => ({
  t: (key: string) => key,
  i18n: { language: 'en' },
}))

vi.mock('react-i18next', () => ({ useTranslation: () => i18n }))
vi.mock('@/features/performance-metrics/api', () => ({
  getPerfMetricsSummary: mocks.summary,
}))

function renderBar() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  return render(
    <QueryClientProvider client={client}>
      <PerformanceOverview />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  mocks.summary.mockReset()
})

describe('PerformanceOverview', () => {
  it('shows the request-weighted totals, not a per-model average', async () => {
    mocks.summary.mockResolvedValue({
      success: true,
      data: {
        // A per-model average of these would read 54% and 2.5 s.
        models: [
          { model_name: 'busy', success_rate: 99, avg_latency_ms: 4000, avg_tps: 100 },
          { model_name: 'tiny', success_rate: 10, avg_latency_ms: 1000, avg_tps: 5 },
        ],
        overall: {
          request_count: 1010,
          success_rate: 98.12,
          avg_latency_ms: 3970,
          avg_ttft_ms: 2000,
          avg_tps: 133.8,
        },
      },
    })
    renderBar()

    expect(await screen.findByText('98,12%')).toBeTruthy()
    expect(screen.getByText('3,97 s')).toBeTruthy()
    expect(screen.getByText('2,00 s')).toBeTruthy()
    expect(screen.getByText('133,8 token/s')).toBeTruthy()
    expect(screen.getByText('Time to first token')).toBeTruthy()
    expect(screen.getByText(/Today/)).toBeTruthy()
    expect(mocks.summary).toHaveBeenCalledWith(hoursSinceMidnight())
  })

  it('shows dashes when the window has no requests', async () => {
    mocks.summary.mockResolvedValue({
      success: true,
      data: {
        models: [],
        overall: { request_count: 0, success_rate: 0, avg_latency_ms: 0, avg_ttft_ms: 0, avg_tps: 0 },
      },
    })
    renderBar()

    expect(await screen.findAllByText('—')).toHaveLength(4)
  })
})

describe('hoursSinceMidnight', () => {
  it('rounds up so the first bucket is 00:00 today', () => {
    expect(hoursSinceMidnight(new Date(2026, 11, 4, 17, 45))).toBe(18)
  })

  it('is exact on a whole hour', () => {
    expect(hoursSinceMidnight(new Date(2026, 11, 4, 18, 0, 0))).toBe(18)
  })

  it('asks for at least one hour right after midnight', () => {
    expect(hoursSinceMidnight(new Date(2026, 11, 4, 0, 0, 0))).toBe(1)
  })
})

/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import { AlertCircle } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { getPerfMetricsSummary } from '@/features/performance-metrics/api'
import {
  formatLatency,
  formatThroughput,
  formatUptimePct,
  getSuccessRateTextClass,
} from '@/features/performance-metrics/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

/**
 * Whole hours since local midnight, rounded up. Perf buckets start on whole
 * hours, so asking for this many hours back returns exactly today's buckets.
 */
export function hoursSinceMidnight(now: Date = new Date()): number {
  const midnight = new Date(now)
  midnight.setHours(0, 0, 0, 0)
  return Math.max(1, Math.ceil((now.getTime() - midnight.getTime()) / 3600000))
}

export function PerformanceOverview() {
  const { t } = useTranslation()
  const hours = hoursSinceMidnight()
  const metricsQuery = useQuery({
    queryKey: ['perf-metrics-summary', hours],
    queryFn: async () =>
      requireServerSuccess(await getPerfMetricsSummary(hours)),
    staleTime: 60 * 1000,
    retry: false,
    meta: { errorToast: false },
  })

  // The server weights these by request count; a per-model average would let
  // a model with a few failed calls drag the whole bar down.
  const overall = metricsQuery.data?.data?.overall
  const successRate = overall?.request_count
    ? overall.success_rate
    : Number.NaN
  const loading = metricsQuery.isLoading

  if (metricsQuery.isError) {
    return (
      <div className='flex flex-wrap items-center justify-between gap-2 overflow-hidden rounded-2xl border border-destructive/20 bg-destructive/5 px-4 py-2.5 text-xs text-destructive sm:px-5 sm:py-3'>
        <div className='flex items-center gap-2'>
          <AlertCircle className='size-4' />
          <span>{t('Failed to load performance metrics')}</span>
        </div>
        <Button
          variant='outline'
          size='sm'
          onClick={() => metricsQuery.refetch()}
          className='h-7 text-xs'
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }

  return (
    <div className='bg-card overflow-hidden rounded-2xl border'>
      <div className='flex flex-wrap items-center gap-x-6 gap-y-2.5 px-4 py-3 sm:px-5 sm:py-3.5'>
        <span className='text-xs font-semibold whitespace-nowrap sm:text-sm'>
          {t('Performance health')}
          <span className='text-muted-foreground ml-1.5 font-normal'>
            · {t('Today')}
          </span>
        </span>

        {loading ? (
          <div className='flex flex-wrap items-center gap-x-6 gap-y-2'>
            {['success', 'latency', 'ttft', 'speed'].map((key) => (
              <div key={key} className='flex items-center gap-1.5'>
                <Skeleton className='h-3.5 w-20' />
                <Skeleton className='h-4 w-14' />
              </div>
            ))}
          </div>
        ) : (
          <div className='flex flex-wrap items-center gap-x-6 gap-y-2'>
            <InlineMetric
              label={t('Success rate')}
              value={formatUptimePct(successRate)}
              valueClassName={getSuccessRateTextClass(successRate)}
            />
            <InlineMetric
              label={t('Avg response time')}
              value={formatLatency(overall?.avg_latency_ms ?? 0)}
            />
            <InlineMetric
              label={t('Time to first token')}
              value={formatLatency(overall?.avg_ttft_ms ?? 0)}
            />
            <InlineMetric
              label={t('Generation speed')}
              value={formatThroughput(overall?.avg_tps ?? 0)}
            />
          </div>
        )}
      </div>
    </div>
  )
}

function InlineMetric(props: {
  label: string
  value: string
  valueClassName?: string
}) {
  return (
    <div className='flex items-center gap-1.5 text-xs sm:text-sm'>
      <span className='text-muted-foreground'>{props.label}</span>
      <span
        className={cn(
          'font-semibold tabular-nums',
          props.valueClassName ?? 'text-foreground'
        )}
      >
        {props.value}
      </span>
    </div>
  )
}

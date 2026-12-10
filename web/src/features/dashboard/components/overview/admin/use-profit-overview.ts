import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'

import { getAdminProfit } from '../../../api'
import {
  previousComparableRange,
  toUnixRange,
  type TimeRange,
} from '../overview-time-range'
import { buildProfitOverview, toProfitRecords } from './profit-data'
import type { ProfitSourceFilter } from './profit-types'

const STALE_TIME_MS = 60 * 1000

async function fetchProfitRows(range: TimeRange) {
  const res = await getAdminProfit(toUnixRange(range))
  if (!res.success || !res.data) {
    throw new Error(res.message || 'Could not load profit summary')
  }
  return res.data.rows
}

// Root admin profit for the range and the previous period of the same length.
// The source filter is applied here, so switching it does not refetch.
export function useProfitOverview(
  range: TimeRange | null,
  source: ProfitSourceFilter
) {
  const startMs = range?.start.getTime() ?? null
  const endMs = range?.end.getTime() ?? null

  const query = useQuery({
    queryKey: ['dashboard', 'admin-overview', 'profit', startMs, endMs],
    enabled: Boolean(range),
    queryFn: async () => {
      if (!range) throw new Error('Missing range')
      const [current, previous] = await Promise.all([
        fetchProfitRows(range),
        fetchProfitRows(previousComparableRange(range)),
      ])
      return toProfitRecords([...current, ...previous])
    },
    staleTime: STALE_TIME_MS,
    retry: false,
    meta: { errorToast: false },
  })

  const data = useMemo(
    () =>
      query.data && range
        ? buildProfitOverview(query.data, range, source)
        : undefined,
    [query.data, range, source]
  )
  return { data, isError: query.isError }
}

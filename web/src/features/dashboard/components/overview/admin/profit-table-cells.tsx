import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'

import { formatProfitMargin, formatVnd } from './profit-format'
import { MissingCostTooltip } from './profit-missing-cost-badge'
import type { ProfitMetrics } from './profit-types'

export function CostCellValue(props: { metrics: ProfitMetrics }) {
  if (props.metrics.costVnd === null) {
    return (
      <span className='text-muted-foreground inline-flex items-center justify-end gap-1'>
        <span>—</span>
        <MissingCostTooltip
          missingRequests={props.metrics.missingCostRequests}
          labelMode='missing'
        />
      </span>
    )
  }

  return (
    <span className='inline-flex items-center justify-end gap-1'>
      {props.metrics.missingCostRequests > 0 && (
        <MissingCostTooltip
          missingRequests={props.metrics.missingCostRequests}
          labelMode='missing'
        />
      )}
      <span>{formatVnd(props.metrics.costVnd)}</span>
    </span>
  )
}

export function ProfitCellValue(props: {
  metrics: ProfitMetrics
  showBadge?: boolean
}) {
  const { t } = useTranslation()
  const { profitVnd, missingCostRequests } = props.metrics
  const isLoss = profitVnd !== null && profitVnd < 0

  return (
    <span className='inline-flex items-center justify-end gap-1.5'>
      {missingCostRequests > 0 && (
        <MissingCostTooltip missingRequests={missingCostRequests} />
      )}
      <span
        className={cn(
          profitVnd === null && 'text-muted-foreground',
          isLoss && 'text-destructive font-medium'
        )}
      >
        {formatVnd(profitVnd)}
      </span>
      {props.showBadge !== false && isLoss && (
        <Badge variant='destructive'>{t('Loss')}</Badge>
      )}
    </span>
  )
}

export function MarginCellValue(props: {
  marginPercent: number | null
  showBar?: boolean
}) {
  const margin = props.marginPercent
  const isNegative = margin !== null && margin < 0
  const barWidth =
    margin === null ? 0 : Math.min(Math.max(Math.abs(margin), 4), 100)

  return (
    <span className='inline-flex items-center justify-end gap-2'>
      <span
        className={cn(
          'tabular-nums',
          margin === null && 'text-muted-foreground',
          isNegative && 'text-destructive font-medium'
        )}
      >
        {formatProfitMargin(margin)}
      </span>
      {props.showBar !== false && (
        <span
          aria-hidden='true'
          className='bg-muted hidden h-1.5 w-14 overflow-hidden rounded-full md:inline-flex'
        >
          {margin !== null && (
            <span
              className={cn(
                'h-full rounded-full',
                isNegative ? 'bg-destructive' : 'bg-foreground/45'
              )}
              style={{ width: `${barWidth}%` }}
            />
          )}
        </span>
      )}
    </span>
  )
}

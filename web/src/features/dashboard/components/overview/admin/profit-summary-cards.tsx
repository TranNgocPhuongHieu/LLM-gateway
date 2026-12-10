import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'

import { percentChange } from '../overview-metrics'
import { KpiCard } from './admin-kpi-card'
import {
  formatProfitMargin,
  formatViNumber,
  formatVnd,
} from './profit-format'
import { MissingCostTooltip } from './profit-missing-cost-badge'
import type { ProfitSummary } from './profit-types'

// Four profit KPIs matching the Activity KPI grid (sm 2 cols, xl 4 cols),
// each with exactly one subtitle line and no top banner.
export function ProfitSummaryCards(props: {
  summary: ProfitSummary
  previousSummary: ProfitSummary | null
  onOpenCostConfig: () => void
}) {
  const { t } = useTranslation()
  const { summary, previousSummary } = props

  const hasMissingCost = summary.missingCostRequests > 0
  const isLoss = summary.profitVnd !== null && summary.profitVnd < 0
  const isNegativeMargin =
    summary.marginPercent !== null && summary.marginPercent < 0

  const revenueDelta = previousSummary
    ? percentChange(summary.revenueVnd, previousSummary.revenueVnd)
    : null
  const costDelta =
    previousSummary &&
    summary.costVnd !== null &&
    previousSummary.costVnd !== null
      ? percentChange(summary.costVnd, previousSummary.costVnd)
      : null
  const profitDelta =
    previousSummary &&
    summary.profitVnd !== null &&
    previousSummary.profitVnd !== null &&
    previousSummary.profitVnd > 0
      ? percentChange(summary.profitVnd, previousSummary.profitVnd)
      : null
  const marginDelta =
    previousSummary &&
    summary.marginPercent !== null &&
    previousSummary.marginPercent !== null &&
    previousSummary.marginPercent > 0
      ? percentChange(summary.marginPercent, previousSummary.marginPercent)
      : null

  return (
    <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
      <KpiCard
        label={t('Revenue')}
        value={formatVnd(summary.revenueVnd)}
        change={revenueDelta}
      >
        <span className='text-muted-foreground text-xs tabular-nums'>
          {t('{{count}} requests', {
            count: formatViNumber(summary.requests),
          })}
        </span>
      </KpiCard>

      <KpiCard
        label={t('Cost')}
        value={
          summary.costVnd === null && hasMissingCost ? (
            <span className='inline-flex items-center gap-1.5'>
              <span>—</span>
              <MissingCostTooltip
                missingRequests={summary.missingCostRequests}
                labelMode='missing'
              />
            </span>
          ) : (
            formatVnd(summary.costVnd)
          )
        }
        change={costDelta}
        neutral
      >
        {hasMissingCost ? (
          <div className='text-warning flex flex-wrap items-center gap-x-1 gap-y-0.5 text-xs tabular-nums'>
            <AlertTriangle className='size-3.5 shrink-0' aria-hidden='true' />
            <span>
              {t('{{count}} requests missing base cost', {
                count: formatViNumber(summary.missingCostRequests),
              })}
            </span>
            <span aria-hidden='true'>·</span>
            <button
              type='button'
              onClick={props.onOpenCostConfig}
              className='font-semibold underline underline-offset-2 hover:opacity-80'
            >
              {t('Add price')}
            </button>
          </div>
        ) : (
          <span className='text-muted-foreground text-xs tabular-nums'>
            {t('Base cost {{base}} + Platform fee {{fee}}', {
              base: formatVnd(summary.baseCostVnd),
              fee: formatVnd(summary.platformFeeVnd),
            })}
          </span>
        )}
      </KpiCard>

      <KpiCard
        label={t('Net profit')}
        value={
          <span
            className={cn(
              'inline-flex flex-wrap items-center gap-1.5',
              isLoss && 'text-destructive'
            )}
          >
            <span>{formatVnd(summary.profitVnd)}</span>
            {isLoss && <Badge variant='destructive'>{t('Loss')}</Badge>}
            {hasMissingCost && (
              <MissingCostTooltip
                missingRequests={summary.missingCostRequests}
              />
            )}
          </span>
        }
        change={profitDelta}
      >
        <span className='text-muted-foreground text-xs tabular-nums'>
          {hasMissingCost
            ? t('Computed on {{count}} priced requests', {
                count: formatViNumber(summary.pricedRequests),
              })
            : t('Base cost {{base}} + Platform fee {{fee}}', {
                base: formatVnd(summary.baseCostVnd),
                fee: formatVnd(summary.platformFeeVnd),
              })}
        </span>
      </KpiCard>

      <KpiCard
        label={t('Profit margin')}
        value={
          <span className={cn(isNegativeMargin && 'text-destructive')}>
            {formatProfitMargin(summary.marginPercent)}
          </span>
        }
        change={marginDelta}
      >
        <span className='text-muted-foreground text-xs tabular-nums'>
          {t('Profit / Revenue')}
        </span>
      </KpiCard>
    </div>
  )
}

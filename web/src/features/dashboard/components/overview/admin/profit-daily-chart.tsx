import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useChartTheme } from '@/lib/use-chart-theme'
import { VChart, VCHART_OPTION, type ISpec } from '@/lib/vchart'

import {
  formatShortDay,
  formatViNumber,
  formatVnd,
  formatVndCompact,
} from './profit-format'
import type { ProfitDailyPoint } from './profit-types'

interface DailyChartDatum {
  day: string
  dateKey: string
  series: string
  amount: number
  isToday: boolean
  revenueVnd: number
  costVnd: number | null
  profitVnd: number | null
  missingCostRequests: number
}

// Stacked bar chart of daily Cost (muted) + Profit (success), with loss days
// extending below the zero axis in destructive red. Today's bar is drawn with
// reduced opacity and marked as provisional in the tooltip.
export function ProfitDailyChart(props: { daily: ProfitDailyPoint[] }) {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()

  const costLabel = t('Cost')
  const profitLabel = t('Net profit')
  const lossLabel = t('Loss')
  const revenueLabel = t('Revenue')
  const provisionalLabel = t('provisional')

  const hasLossDay = useMemo(
    () => props.daily.some((d) => d.profitVnd !== null && d.profitVnd < 0),
    [props.daily]
  )
  const hasToday = useMemo(
    () => props.daily.some((d) => d.isToday),
    [props.daily]
  )
  const totalProfitVnd = useMemo(() => {
    let hasPriced = false
    let sum = 0
    for (const day of props.daily) {
      if (day.profitVnd !== null) {
        hasPriced = true
        sum += day.profitVnd
      }
    }
    return hasPriced ? sum : null
  }, [props.daily])

  const hasData = useMemo(
    () =>
      props.daily.some(
        (d) => d.requests > 0 || d.revenueVnd > 0 || d.costVnd !== null
      ),
    [props.daily]
  )

  const chartValues = useMemo<DailyChartDatum[]>(() => {
    const values: DailyChartDatum[] = []
    for (const point of props.daily) {
      const day = formatShortDay(point.dateKey)
      const shared = {
        day,
        dateKey: point.dateKey,
        isToday: point.isToday,
        revenueVnd: point.revenueVnd,
        costVnd: point.costVnd,
        profitVnd: point.profitVnd,
        missingCostRequests: point.missingCostRequests,
      }

      if (point.costVnd !== null) {
        values.push({
          ...shared,
          series: costLabel,
          amount: point.costVnd,
        })
      } else {
        values.push({
          ...shared,
          series: costLabel,
          amount: 0,
        })
      }

      if (point.profitVnd !== null) {
        values.push({
          ...shared,
          series: point.profitVnd < 0 ? lossLabel : profitLabel,
          amount: point.profitVnd,
        })
      }
    }
    return values
  }, [props.daily, costLabel, profitLabel, lossLabel])

  const palette = useMemo(() => {
    const isDark = resolvedTheme === 'dark'
    const costColor = isDark ? '#64748b' : '#94a3b8'
    const profitColor = isDark ? '#34d399' : '#10b981'
    const lossColor = isDark ? '#f87171' : '#ef4444'
    return hasLossDay
      ? {
          domain: [costLabel, profitLabel, lossLabel],
          range: [costColor, profitColor, lossColor],
        }
      : {
          domain: [costLabel, profitLabel],
          range: [costColor, profitColor],
        }
  }, [resolvedTheme, hasLossDay, costLabel, profitLabel, lossLabel])

  const todayDayLabel = useMemo(() => {
    const todayPoint = props.daily.find((d) => d.isToday)
    return todayPoint ? formatShortDay(todayPoint.dateKey) : null
  }, [props.daily])

  const spec = useMemo(() => {
    if (!hasData) return null
    const buildTooltipRows = (datum: Record<string, unknown> | undefined) => {
      const revenueVnd = Number(datum?.revenueVnd ?? 0)
      const costVnd = datum?.costVnd as number | null | undefined
      const profitVnd = datum?.profitVnd as number | null | undefined
      const missingCostRequests = Number(datum?.missingCostRequests ?? 0)
      const rows = [
        { key: revenueLabel, value: formatVnd(revenueVnd) },
        { key: costLabel, value: formatVnd(costVnd) },
        {
          key: profitVnd !== null && profitVnd !== undefined && profitVnd < 0
            ? lossLabel
            : profitLabel,
          value: formatVnd(profitVnd),
        },
      ]
      if (missingCostRequests > 0) {
        rows.push({
          key: t('Missing base cost'),
          value: t('{{count}} requests', {
            count: formatViNumber(missingCostRequests),
          }),
        })
      }
      return rows
    }

    const formatTooltipTitle = (datum: Record<string, unknown> | undefined) => {
      const day = String(datum?.day ?? '')
      return datum?.isToday || (todayDayLabel && day === todayDayLabel)
        ? `${day} (${provisionalLabel})`
        : day
    }

    const applyProvisionalTitle = (title: { value?: unknown } | undefined) => {
      if (!title) return title
      const raw = String(title.value ?? '')
      if (todayDayLabel && raw === todayDayLabel) {
        return { ...title, value: `${raw} (${provisionalLabel})` }
      }
      return title
    }

    return {
      type: 'bar',
      data: [{ id: 'admin-daily-profit', values: chartValues }],
      color: {
        type: 'ordinal',
        domain: palette.domain,
        range: palette.range,
      },
      xField: 'day',
      yField: 'amount',
      seriesField: 'series',
      stack: true,
      barMaxWidth: 40,
      bar: {
        style: {
          fillOpacity: (datum: Record<string, unknown>) =>
            datum?.isToday ? 0.45 : 0.92,
        },
      },
      legends: { visible: true, orient: 'bottom' },
      axes: [
        {
          orient: 'left',
          zero: true,
          label: {
            formatMethod: (value: string | number) =>
              formatVndCompact(Number(value)),
          },
        },
        { orient: 'bottom' },
      ],
      tooltip: {
        mark: {
          title: {
            value: formatTooltipTitle,
          },
          updateTitle: applyProvisionalTitle,
          content: [
            {
              key: (datum: Record<string, unknown>) => String(datum?.series ?? ''),
              value: (datum: Record<string, unknown>) =>
                formatVnd(Number(datum?.amount ?? 0)),
            },
          ],
          updateContent: (
            prev: Array<{ datum?: Record<string, unknown> }>
          ) => buildTooltipRows(prev?.[0]?.datum),
        },
        dimension: {
          title: {
            value: formatTooltipTitle,
          },
          updateTitle: applyProvisionalTitle,
          updateContent: (
            prev: Array<{ datum?: Record<string, unknown> }>
          ) => buildTooltipRows(prev?.[0]?.datum),
        },
      },
      background: 'transparent',
    }
  }, [
    hasData,
    todayDayLabel,
    chartValues,
    palette,
    revenueLabel,
    costLabel,
    profitLabel,
    lossLabel,
    provisionalLabel,
    t,
  ])

  return (
    <section className='bg-card min-w-0 rounded-2xl border p-4 shadow-xs sm:p-5'>
      <div className='flex flex-col gap-0.5'>
        <h2 className='text-sm font-semibold sm:text-base'>
          {t('Daily profit')}
        </h2>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {t('Net profit {{amount}}', {
            amount: formatVnd(totalProfitVnd),
          })}
          {hasToday && (
            <>
              {' · '}
              {t('Today column is provisional')}
            </>
          )}
        </span>
      </div>
      <div className='mt-3 min-h-[260px]'>
        {!hasData || !spec ? (
          <p className='text-muted-foreground py-10 text-center text-sm'>
            {t('No data')}
          </p>
        ) : !themeReady ? (
          <p className='text-muted-foreground py-10 text-center text-sm'>
            {t('Loading')}
          </p>
        ) : (
          <div className='h-[260px] w-full min-w-0 sm:h-80'>
            <VChart
              key={`${resolvedTheme}-${props.daily.length}-${hasLossDay}`}
              spec={
                {
                  ...spec,
                  theme: resolvedTheme === 'dark' ? 'dark' : 'light',
                } as ISpec
              }
              options={VCHART_OPTION}
            />
          </div>
        )}
      </div>
    </section>
  )
}

import { SlidersHorizontal } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { TooltipProvider } from '@/components/ui/tooltip'

import type { TimeRange } from '../overview-time-range'
import { ProfitBreakdownCard } from './profit-breakdown-card'
import { ProfitDailyChart } from './profit-daily-chart'
import { ProfitDetailSheet } from './profit-detail-sheet'
import { INITIAL_PRICE_CONFIG, appendPriceDraft } from './profit-data'
import { ProfitPriceConfigSheet } from './profit-price-config-sheet'
import { ProfitSummaryCards } from './profit-summary-cards'
import type {
  NewPriceDraftInput,
  ProfitBreakdownGroupBy,
  ProfitBreakdownRow,
  ProfitPriceConfig,
  ProfitSourceFilter,
} from './profit-types'
import { useProfitOverview } from './use-profit-overview'

const SOURCE_OPTIONS: { value: ProfitSourceFilter; labelKey: string }[] = [
  { value: 'all', labelKey: 'All sources' },
  { value: 'site', labelKey: 'Site customers' },
  { value: 'ckey', labelKey: 'ckey' },
  { value: 'vilao', labelKey: 'vilao' },
  { value: 'funpay', labelKey: 'funpay' },
  { value: 'internal', labelKey: 'Internal' },
]

export function AdminProfitView(props: { range: TimeRange | null }) {
  const { t } = useTranslation()
  const [source, setSource] = useState<ProfitSourceFilter>('all')
  const [groupBy, setGroupBy] = useState<ProfitBreakdownGroupBy>('model')
  const [selectedRowRef, setSelectedRowRef] = useState<{
    groupBy: ProfitBreakdownGroupBy
    id: string
  } | null>(null)
  const [priceConfigOpen, setPriceConfigOpen] = useState(false)
  const [priceConfigTab, setPriceConfigTab] = useState<'cost' | 'selling'>('cost')
  const [priceConfig, setPriceConfig] = useState<ProfitPriceConfig>(
    INITIAL_PRICE_CONFIG
  )

  const query = useProfitOverview(props.range, source)
  const data = query.data

  const selectedSourceOption =
    SOURCE_OPTIONS.find((item) => item.value === source) ?? SOURCE_OPTIONS[0]

  const breakdownRows = useMemo<ProfitBreakdownRow[]>(() => {
    if (!data) return []
    switch (groupBy) {
      case 'model':
        return data.byModel
      case 'channel':
        return data.byChannel
      case 'source':
        return data.bySource
    }
  }, [data, groupBy])

  const selectedRow = useMemo<ProfitBreakdownRow | null>(() => {
    if (!data || !selectedRowRef) return null
    const list =
      selectedRowRef.groupBy === 'model'
        ? data.byModel
        : selectedRowRef.groupBy === 'channel'
          ? data.byChannel
          : data.bySource
    return list.find((item) => item.id === selectedRowRef.id) ?? null
  }, [data, selectedRowRef])

  const handleAddPriceDraft = (input: NewPriceDraftInput) => {
    setPriceConfig((prev) => appendPriceDraft(prev, input))
  }

  const openPriceConfig = (tab: 'cost' | 'selling' = 'cost') => {
    setPriceConfigTab(tab)
    setPriceConfigOpen(true)
  }

  return (
    <TooltipProvider delay={150}>
      <div className='flex flex-col gap-4'>
        {/* Filter row: Source Select + Price configuration button */}
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            <span className='text-muted-foreground text-xs font-medium'>
              {t('Source')}
            </span>
            <Select
              value={source}
              onValueChange={(value) => {
                if (value) setSource(value as ProfitSourceFilter)
              }}
            >
              <SelectTrigger
                aria-label={t('Source')}
                className='bg-card min-w-[148px]'
              >
                <SelectValue>{t(selectedSourceOption.labelKey)}</SelectValue>
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                {SOURCE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {t(option.labelKey)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => openPriceConfig('cost')}
          >
            <SlidersHorizontal data-icon='inline-start' />
            {t('Price settings')}
          </Button>
        </div>

        {!props.range ? (
          <p className='text-muted-foreground py-6 text-center text-sm'>
            {t('Choose a valid date range to see usage.')}
          </p>
        ) : query.isError ? (
          <p
            role='alert'
            className='text-muted-foreground py-6 text-center text-sm'
          >
            {t('Could not load profit summary.')}
          </p>
        ) : !data ? (
          <p className='text-muted-foreground py-6 text-center text-sm'>
            {t('Loading')}
          </p>
        ) : (
          <>
            <ProfitSummaryCards
              summary={data.summary}
              previousSummary={data.previousSummary}
              onOpenCostConfig={() => openPriceConfig('cost')}
            />

            <ProfitDailyChart daily={data.daily} />

            <ProfitBreakdownCard
              groupBy={groupBy}
              onGroupByChange={setGroupBy}
              rows={breakdownRows}
              onSelectRow={(row) =>
                setSelectedRowRef({ groupBy: row.groupBy, id: row.id })
              }
            />
          </>
        )}

        <ProfitDetailSheet
          row={selectedRow}
          sourceFilter={source}
          onClose={() => setSelectedRowRef(null)}
        />

        <ProfitPriceConfigSheet
          open={priceConfigOpen}
          onOpenChange={setPriceConfigOpen}
          priceConfig={priceConfig}
          onAddDraft={handleAddPriceDraft}
          activeTab={priceConfigTab}
          onActiveTabChange={setPriceConfigTab}
        />
      </div>
    </TooltipProvider>
  )
}

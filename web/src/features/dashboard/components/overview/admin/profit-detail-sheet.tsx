import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { cn } from '@/lib/utils'

import { formatViNumber, formatVnd } from './profit-format'
import {
  CostCellValue,
  MarginCellValue,
  ProfitCellValue,
} from './profit-table-cells'
import type {
  ModelSellingUnitPriceRow,
  ModelTokenUnitPrices,
  ProfitBreakdownRow,
  ProfitSourceFilter,
  UnitPriceCell,
} from './profit-types'

const TOKEN_FIELDS: { key: keyof ModelTokenUnitPrices; labelKey: string }[] = [
  { key: 'input', labelKey: 'Input' },
  { key: 'output', labelKey: 'Output' },
  { key: 'cacheRead', labelKey: 'Cache read' },
  { key: 'cacheWrite', labelKey: 'Cache write' },
]

function referenceSellingPrice(
  sellingRows: ModelSellingUnitPriceRow[],
  field: keyof ModelTokenUnitPrices,
  sourceFilter: ProfitSourceFilter
): number | null {
  if (
    sourceFilter === 'site' ||
    sourceFilter === 'ckey' ||
    sourceFilter === 'vilao'
  ) {
    const row = sellingRows.find((item) => item.source === sourceFilter)
    const cell = row?.prices[field]
    return cell?.kind === 'price' ? cell.vndPer1M : null
  }
  const values = sellingRows
    .map((item) => item.prices[field])
    .filter(
      (cell): cell is { kind: 'price'; vndPer1M: number } =>
        cell.kind === 'price'
    )
    .map((cell) => cell.vndPer1M)
  return values.length > 0 ? Math.min(...values) : null
}

function UnitPriceCellDisplay(props: {
  cell: UnitPriceCell
  compareSellingPrice?: number | null
}) {
  const { t } = useTranslation()
  const { cell, compareSellingPrice } = props

  if (cell.kind === 'missing') {
    return (
      <span
        className='text-warning font-semibold'
        title={t('Missing price')}
      >
        ?
      </span>
    )
  }

  if (cell.kind === 'na') {
    return (
      <span className='text-muted-foreground' title={t('Not applicable')}>
        —
      </span>
    )
  }

  const isHigherThanSelling =
    compareSellingPrice !== null &&
    compareSellingPrice !== undefined &&
    cell.vndPer1M > compareSellingPrice

  return (
    <span
      className={cn(
        'tabular-nums',
        isHigherThanSelling && 'text-destructive font-semibold'
      )}
      title={
        isHigherThanSelling
          ? t('Base cost exceeds selling price ({{price}} VND/1M)', {
              price: formatViNumber(compareSellingPrice),
            })
          : undefined
      }
    >
      {formatViNumber(cell.vndPer1M)}
    </span>
  )
}

// Slide-over drawer showing 3 summary figures, the sub-breakdown table
// (by channel for models, or by model for channels/sources), and the model
// unit price matrix comparing selling tiers vs upstream channel costs.
export function ProfitDetailSheet(props: {
  row: ProfitBreakdownRow | null
  sourceFilter: ProfitSourceFilter
  onClose: () => void
}) {
  const { t } = useTranslation()
  const row = props.row

  const groupLabel =
    row?.groupBy === 'model'
      ? t('Model')
      : row?.groupBy === 'channel'
        ? t('Channel')
        : t('Source')

  const subTitle =
    row?.groupBy === 'model'
      ? t('Breakdown by channel')
      : t('Breakdown by model')

  const subDimensionHeader =
    row?.groupBy === 'model' ? t('Channel') : t('Model')

  return (
    <Sheet
      open={Boolean(row)}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    >
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('w-full max-w-none sm:max-w-2xl')}
      >
        <SheetHeader className={sideDrawerHeaderClassName('pr-12')}>
          <SheetTitle>
            {row ? (row.groupBy === 'source' ? t(row.name) : row.name) : ''}
          </SheetTitle>
          <SheetDescription>
            {row
              ? `${groupLabel} · ${t('{{count}} requests', {
                  count: formatViNumber(row.requests),
                })}`
              : ''}
          </SheetDescription>
        </SheetHeader>

        {row && (
          <div className={sideDrawerFormClassName('gap-6')}>
            {/* Three summary numbers */}
            <div className='grid grid-cols-1 gap-2.5 min-[420px]:grid-cols-3'>
              <div className='bg-card rounded-xl border p-3'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Revenue')}
                </div>
                <div className='mt-1 text-base font-semibold tabular-nums'>
                  {formatVnd(row.revenueVnd)}
                </div>
              </div>

              <div className='bg-card rounded-xl border p-3'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Cost')}
                </div>
                <div className='mt-1 text-base font-semibold tabular-nums'>
                  <CostCellValue metrics={row} />
                </div>
              </div>

              <div className='bg-card rounded-xl border p-3'>
                <div className='text-muted-foreground text-xs font-medium'>
                  {t('Net profit')}
                </div>
                <div className='mt-1 flex flex-wrap items-center gap-1.5 text-base font-semibold tabular-nums'>
                  <ProfitCellValue metrics={row} />
                </div>
              </div>
            </div>

            {/* Sub-breakdown table */}
            <div className='flex flex-col gap-2.5'>
              <h3 className='text-sm font-semibold'>{subTitle}</h3>
              <div className='rounded-xl border'>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead className='h-9 px-3 text-xs'>
                        {subDimensionHeader}
                      </TableHead>
                      <TableHead className='h-9 px-3 text-right text-xs'>
                        {t('Requests')}
                      </TableHead>
                      <TableHead className='h-9 px-3 text-right text-xs'>
                        {t('Revenue')}
                      </TableHead>
                      <TableHead className='h-9 px-3 text-right text-xs'>
                        {t('Cost')}
                      </TableHead>
                      <TableHead className='h-9 px-3 text-right text-xs'>
                        {t('Net profit')}
                      </TableHead>
                      <TableHead className='h-9 px-3 text-right text-xs'>
                        {t('Profit margin')}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody className='[&>tr]:h-10 [&>tr]:animate-none! [&>tr]:opacity-100!'>
                    {row.subRows.map((sub) => (
                      <TableRow key={sub.id}>
                        <TableCell className='px-2 py-2 text-xs font-medium sm:px-3 sm:text-sm'>
                          {sub.name}
                        </TableCell>
                        <TableCell className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'>
                          {formatViNumber(sub.requests)}
                        </TableCell>
                        <TableCell className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'>
                          {formatVnd(sub.revenueVnd)}
                        </TableCell>
                        <TableCell className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'>
                          <CostCellValue metrics={sub} />
                        </TableCell>
                        <TableCell className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'>
                          <ProfitCellValue metrics={sub} />
                        </TableCell>
                        <TableCell className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'>
                          <MarginCellValue
                            marginPercent={sub.marginPercent}
                            showBar={false}
                          />
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </div>

            {/* Model-only unit price comparison matrix */}
            {row.groupBy === 'model' && row.unitPrices && (
              <div className='flex flex-col gap-2.5'>
                <div className='flex items-baseline justify-between gap-2'>
                  <h3 className='text-sm font-semibold'>
                    {t('Unit price / 1M tokens')}
                  </h3>
                  <span className='text-muted-foreground text-xs'>
                    VND / 1M token
                  </span>
                </div>

                <div className='rounded-xl border'>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead className='h-9 px-3 text-xs'>
                          {t('Tier / Channel')}
                        </TableHead>
                        {TOKEN_FIELDS.map((field) => (
                          <TableHead
                            key={field.key}
                            className='h-9 px-3 text-right text-xs'
                          >
                            {t(field.labelKey)}
                          </TableHead>
                        ))}
                      </TableRow>
                    </TableHeader>
                    <TableBody className='[&>tr]:h-9 [&>tr]:animate-none! [&>tr]:opacity-100!'>
                      <TableRow className='bg-muted/40 hover:bg-muted/40'>
                        <TableCell
                          colSpan={5}
                          className='text-muted-foreground px-2 py-1.5 text-xs font-semibold sm:px-3'
                        >
                          {t('Selling price')}
                        </TableCell>
                      </TableRow>
                      {row.unitPrices.selling.map((sellingRow) => (
                        <TableRow key={sellingRow.source}>
                          <TableCell className='px-2 py-2 text-xs font-medium sm:px-3 sm:text-sm'>
                            {t(sellingRow.labelKey)}
                          </TableCell>
                          {TOKEN_FIELDS.map((field) => (
                            <TableCell
                              key={field.key}
                              className='px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm'
                            >
                              <UnitPriceCellDisplay
                                cell={sellingRow.prices[field.key]}
                              />
                            </TableCell>
                          ))}
                        </TableRow>
                      ))}

                      <TableRow className='bg-muted/40 hover:bg-muted/40'>
                        <TableCell
                          colSpan={5}
                          className='text-muted-foreground px-2 py-1.5 text-xs font-semibold sm:px-3'
                        >
                          {t('Base cost')}
                        </TableCell>
                      </TableRow>
                      {row.unitPrices.costs.map((costRow) => (
                        <TableRow key={costRow.channelId}>
                          <TableCell className='px-2 py-2 text-xs font-medium sm:px-3 sm:text-sm'>
                            {costRow.channelName}
                          </TableCell>
                          {TOKEN_FIELDS.map((field) => {
                            const cell = costRow.prices[field.key]
                            const compareSellingPrice = referenceSellingPrice(
                              row.unitPrices!.selling,
                              field.key,
                              props.sourceFilter
                            )
                            const isCostHigher =
                              cell.kind === 'price' &&
                              compareSellingPrice !== null &&
                              cell.vndPer1M > compareSellingPrice
                            return (
                              <TableCell
                                key={field.key}
                                className={cn(
                                  'px-2 py-2 text-right text-xs font-normal sm:px-3 sm:text-sm',
                                  isCostHigher && 'bg-destructive/10'
                                )}
                              >
                                <UnitPriceCellDisplay
                                  cell={cell}
                                  compareSellingPrice={compareSellingPrice}
                                />
                              </TableCell>
                            )
                          })}
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>

                <p className='text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-xs'>
                  <span>
                    <strong className='text-warning font-semibold'>?</strong> ={' '}
                    {t('Missing price')}
                  </span>
                  <span>
                    <strong className='text-foreground font-semibold'>—</strong>{' '}
                    = {t('Not applicable')}
                  </span>
                </p>
              </div>
            )}
          </div>
        )}
      </SheetContent>
    </Sheet>
  )
}

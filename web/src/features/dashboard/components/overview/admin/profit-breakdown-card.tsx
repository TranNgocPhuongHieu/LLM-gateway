import {
  flexRender,
  getCoreRowModel,
  getSortedRowModel,
  useReactTable,
  type ColumnDef,
  type SortingState,
} from '@tanstack/react-table'
import { ArrowDown, ArrowUp, ArrowUpDown } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { cn } from '@/lib/utils'

import { formatViNumber, formatVnd } from './profit-format'
import {
  CostCellValue,
  MarginCellValue,
  ProfitCellValue,
} from './profit-table-cells'
import type { ProfitBreakdownGroupBy, ProfitBreakdownRow } from './profit-types'

const INITIAL_ROW_LIMIT = 10

function SortIcon(props: { sorted: false | 'asc' | 'desc' }) {
  if (props.sorted === 'asc') {
    return <ArrowUp className='size-3.5 shrink-0' aria-hidden='true' />
  }
  if (props.sorted === 'desc') {
    return <ArrowDown className='size-3.5 shrink-0' aria-hidden='true' />
  }
  return (
    <ArrowUpDown
      className='text-muted-foreground/60 size-3.5 shrink-0'
      aria-hidden='true'
    />
  )
}

export function ProfitBreakdownCard(props: {
  groupBy: ProfitBreakdownGroupBy
  onGroupByChange: (next: ProfitBreakdownGroupBy) => void
  rows: ProfitBreakdownRow[]
  onSelectRow: (row: ProfitBreakdownRow) => void
}) {
  const { t } = useTranslation()
  const [sorting, setSorting] = useState<SortingState>([
    { id: 'revenueVnd', desc: true },
  ])
  const [showAll, setShowAll] = useState(false)

  const handleGroupByChange = (values: string[]) => {
    const next = values[0]
    if (next === 'model' || next === 'channel' || next === 'source') {
      props.onGroupByChange(next)
      setShowAll(false)
    }
  }

  const columns = useMemo<ColumnDef<ProfitBreakdownRow>[]>(
    () => [
      {
        id: 'name',
        accessorKey: 'name',
        header: () => t('Name'),
        cell: ({ row }) => {
          const displayName =
            row.original.groupBy === 'source'
              ? t(row.original.name)
              : row.original.name
          return (
            <span
              className='block max-w-[13rem] truncate font-medium'
              title={displayName}
            >
              {displayName}
            </span>
          )
        },
      },
      {
        id: 'requests',
        accessorKey: 'requests',
        header: () => t('Requests'),
        cell: ({ row }) => formatViNumber(row.original.requests),
      },
      {
        id: 'revenueVnd',
        accessorKey: 'revenueVnd',
        header: () => t('Revenue'),
        cell: ({ row }) => formatVnd(row.original.revenueVnd),
      },
      {
        id: 'costVnd',
        accessorFn: (row) => row.costVnd ?? undefined,
        sortUndefined: 'last',
        header: () => t('Cost'),
        cell: ({ row }) => <CostCellValue metrics={row.original} />,
      },
      {
        id: 'profitVnd',
        accessorFn: (row) => row.profitVnd ?? undefined,
        sortUndefined: 'last',
        header: () => t('Net profit'),
        cell: ({ row }) => <ProfitCellValue metrics={row.original} />,
      },
      {
        id: 'marginPercent',
        accessorFn: (row) => row.marginPercent ?? undefined,
        sortUndefined: 'last',
        header: () => t('Profit margin'),
        cell: ({ row }) => (
          <MarginCellValue marginPercent={row.original.marginPercent} />
        ),
      },
    ],
    [t]
  )

  const table = useReactTable({
    data: props.rows,
    columns,
    state: { sorting },
    onSortingChange: setSorting,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
  })

  const sortedRows = table.getSortedRowModel().rows
  const hasOverflow = sortedRows.length > INITIAL_ROW_LIMIT
  const visibleRows = showAll
    ? sortedRows
    : sortedRows.slice(0, INITIAL_ROW_LIMIT)

  return (
    <section className='bg-card min-w-0 rounded-2xl border p-4 shadow-xs sm:p-5'>
      <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
        <div className='flex flex-col gap-0.5'>
          <h2 className='text-sm font-semibold sm:text-base'>{t('Details')}</h2>
          <span className='text-muted-foreground text-xs tabular-nums'>
            {t('Select a row to inspect breakdown and unit prices')}
          </span>
        </div>
        <ToggleGroup
          value={[props.groupBy]}
          onValueChange={handleGroupByChange}
          variant='outline'
          size='sm'
          aria-label={t('Breakdown dimension')}
        >
          <ToggleGroupItem value='model'>{t('Model')}</ToggleGroupItem>
          <ToggleGroupItem value='channel'>{t('Channel')}</ToggleGroupItem>
          <ToggleGroupItem value='source'>{t('Source')}</ToggleGroupItem>
        </ToggleGroup>
      </div>

      {sortedRows.length === 0 ? (
        <p className='text-muted-foreground py-8 text-center text-sm'>
          {t('No data')}
        </p>
      ) : (
        <div className='mt-3'>
          {/* Desktop / tablet sortable table */}
          <div className='hidden sm:block'>
            <Table>
              <TableHeader>
                {table.getHeaderGroups().map((headerGroup) => (
                  <TableRow key={headerGroup.id}>
                    {headerGroup.headers.map((header) => {
                      const isNumeric = header.id !== 'name'
                      const sorted = header.column.getIsSorted()
                      return (
                        <TableHead
                          key={header.id}
                          aria-sort={
                            sorted === 'asc'
                              ? 'ascending'
                              : sorted === 'desc'
                                ? 'descending'
                                : 'none'
                          }
                          className={cn(
                            'text-muted-foreground h-9 px-2.5 text-xs font-medium',
                            isNumeric ? 'text-right' : 'text-left'
                          )}
                        >
                          <button
                            type='button'
                            onClick={header.column.getToggleSortingHandler()}
                            className={cn(
                              'hover:text-foreground inline-flex items-center gap-1 font-medium transition-colors',
                              isNumeric && 'ml-auto flex-row-reverse'
                            )}
                          >
                            {flexRender(
                              header.column.columnDef.header,
                              header.getContext()
                            )}
                            <SortIcon sorted={sorted} />
                          </button>
                        </TableHead>
                      )
                    })}
                  </TableRow>
                ))}
              </TableHeader>
              <TableBody className='[&>tr]:h-11 [&>tr]:animate-none! [&>tr]:opacity-100!'>
                {visibleRows.map((row) => (
                  <TableRow
                    key={row.id}
                    tabIndex={0}
                    onClick={() => props.onSelectRow(row.original)}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter' || event.key === ' ') {
                        event.preventDefault()
                        props.onSelectRow(row.original)
                      }
                    }}
                    className='cursor-pointer'
                  >
                    {row.getVisibleCells().map((cell) => {
                      const isNumeric = cell.column.id !== 'name'
                      return (
                        <TableCell
                          key={cell.id}
                          className={cn(
                            'px-2.5 py-2.5 text-sm font-normal',
                            isNumeric ? 'text-right' : 'text-left'
                          )}
                        >
                          {flexRender(
                            cell.column.columnDef.cell,
                            cell.getContext()
                          )}
                        </TableCell>
                      )
                    })}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>

          {/* Mobile compact list (Name; Profit + Margin on right; Revenue below) */}
          <div
            data-testid='profit-breakdown-mobile-list'
            className='divide-border/60 divide-y sm:hidden'
          >
            {visibleRows.map((row) => {
              const item = row.original
              const displayName =
                item.groupBy === 'source' ? t(item.name) : item.name
              return (
                <button
                  key={row.id}
                  type='button'
                  onClick={() => props.onSelectRow(item)}
                  className='hover:bg-muted/40 flex w-full flex-col gap-1 py-3 text-left transition-colors'
                >
                  <div className='flex items-start justify-between gap-2'>
                    <span className='min-w-0 flex-1 truncate text-sm font-medium'>
                      {displayName}
                    </span>
                    <span className='flex shrink-0 items-center gap-1.5 text-xs tabular-nums'>
                      <ProfitCellValue metrics={item} />
                      <span className='text-muted-foreground' aria-hidden='true'>
                        ·
                      </span>
                      <MarginCellValue
                        marginPercent={item.marginPercent}
                        showBar={false}
                      />
                    </span>
                  </div>
                  <div className='text-muted-foreground flex items-center justify-between gap-2 text-xs tabular-nums'>
                    <span>
                      {t('Revenue')}: {formatVnd(item.revenueVnd)}
                    </span>
                    <span>
                      {t('{{count}} requests', {
                        count: formatViNumber(item.requests),
                      })}
                    </span>
                  </div>
                </button>
              )
            })}
          </div>

          {hasOverflow && (
            <div className='border-border/60 mt-3 flex justify-center border-t pt-3'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setShowAll((prev) => !prev)}
              >
                {showAll ? t('Show less') : t('View all')}
              </Button>
            </div>
          )}
        </div>
      )}
    </section>
  )
}

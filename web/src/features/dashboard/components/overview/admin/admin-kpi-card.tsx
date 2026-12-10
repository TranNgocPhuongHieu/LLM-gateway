import type { ReactNode } from 'react'

import { KpiChange } from '../kpi-change'

// Shared KPI card used by both the Activity and Profit views on the super
// admin Overview. Keeps card padding, value typography, and delta styling
// consistent across both views.
export function KpiCard(props: {
  label: string
  value: ReactNode
  // Percent change against the previous period; null hides the badge.
  change?: number | null
  // Drops the good/bad colors, e.g. for cost.
  neutral?: boolean
  children?: ReactNode
}) {
  return (
    <div className='bg-card flex min-w-0 flex-col gap-1.5 rounded-2xl border p-4 shadow-xs'>
      <div className='text-muted-foreground text-xs font-medium'>{props.label}</div>
      <div className='flex flex-wrap items-baseline gap-x-2 gap-y-1'>
        <span className='text-xl font-semibold tabular-nums break-words'>
          {props.value}
        </span>
        <KpiChange change={props.change} neutral={props.neutral} />
      </div>
      {props.children}
    </div>
  )
}

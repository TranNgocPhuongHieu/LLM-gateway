import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import { formatViNumber } from './profit-format'

// Warning triangle icon with tooltip explaining how many unpriced requests were
// excluded from cost/profit calculations. Uses a non-button span trigger so it
// can safely sit inside clickable rows or buttons.
export function MissingCostTooltip(props: {
  missingRequests: number
  labelMode?: 'excluded' | 'missing'
  className?: string
}) {
  const { t } = useTranslation()
  if (props.missingRequests <= 0) return null

  const formattedCount = formatViNumber(props.missingRequests)
  const message =
    props.labelMode === 'missing'
      ? t('{{count}} requests missing base cost', { count: formattedCount })
      : t('Excludes {{count}} requests', { count: formattedCount })

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            tabIndex={0}
            aria-label={message}
            title={message}
            onClick={(event) => event.stopPropagation()}
            className={cn(
              'text-warning inline-flex shrink-0 cursor-help items-center focus-visible:outline-none',
              props.className
            )}
          />
        }
      >
        <AlertTriangle className='size-3.5' aria-hidden='true' />
      </TooltipTrigger>
      <TooltipContent>{message}</TooltipContent>
    </Tooltip>
  )
}

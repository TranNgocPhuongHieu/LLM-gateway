import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { toLocalDateKey } from '../overview-time-range'
import {
  formatEffectiveDate,
  formatViNumber,
  parseViNumber,
} from './profit-format'
import type {
  NewPriceDraftInput,
  PriceRuleCard,
  PriceRuleKind,
  PriceRuleVersion,
  ProfitPriceConfig,
} from './profit-types'

const RULE_LABEL: Record<PriceRuleKind, string> = {
  per_token: 'Per token',
  kiro_credit: 'Kiro credits',
  xpiki: 'XPiki credits',
  free: 'Free',
  site_cash: 'Cash paid',
  resale_token: 'Own price list',
  per_credit: 'Per credit',
  internal: 'Internal',
}

// Prices can carry decimals (e.g. 232,44 VND per 1M tokens).
const formatValue = (value: number | null) =>
  value === null ? '—' : formatViNumber(value, 6)

function savedBase(card: PriceRuleCard): PriceRuleVersion | undefined {
  return card.versions.find((version) => !version.draft) ?? card.versions[0]
}

function currentVersionId(card: PriceRuleCard, todayKey: string): string | null {
  const saved = card.versions.find(
    (version) => !version.draft && version.effectiveFrom <= todayKey
  )
  return saved?.id ?? null
}

interface DraftState {
  effectiveFrom: string
  params: string[]
  rows: { model: string; values: string[] }[]
  error: string | null
}

// A new version starts as a copy of the latest saved one, plus empty rows for
// models that have no rate yet.
function draftFrom(card: PriceRuleCard, todayKey: string): DraftState {
  const base = savedBase(card)
  const toText = (value: number | null) =>
    value === null ? '' : formatViNumber(value, 6)
  const rows = (base?.modelRows ?? []).map((row) => ({
    model: row.model,
    values: row.values.map(toText),
  }))
  for (const model of card.missingModels) {
    rows.push({ model, values: card.modelColumns.map(() => '') })
  }
  return {
    effectiveFrom: todayKey,
    params: (base?.params ?? []).map((param) => toText(param.value)),
    rows,
    error: null,
  }
}

function VersionItem(props: {
  card: PriceRuleCard
  version: PriceRuleVersion
  isCurrent: boolean
}) {
  const { t } = useTranslation()
  const { card, version } = props
  return (
    <li className='flex flex-col gap-2 py-3 text-xs first:pt-0 last:pb-0'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-muted-foreground tabular-nums'>
          {t('Effective from {{date}}', {
            date: formatEffectiveDate(version.effectiveFrom),
          })}
        </span>
        {version.draft ? (
          <Badge variant='warning'>{t('Unsaved')}</Badge>
        ) : (
          <Badge variant={props.isCurrent ? 'outline' : 'secondary'}>
            {props.isCurrent ? t('Current') : t('History')}
          </Badge>
        )}
      </div>
      {version.params.length > 0 && (
        <div className='text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 tabular-nums'>
          {version.params.map((param) => (
            <span key={param.key}>
              {t(param.labelKey)}:{' '}
              <strong className='text-foreground font-medium'>
                {formatValue(param.value)}
              </strong>
            </span>
          ))}
        </div>
      )}
      {version.modelRows.length > 0 && (
        <div className='overflow-x-auto rounded-lg border'>
          <table className='w-full text-xs tabular-nums'>
            <thead className='bg-muted/40 text-muted-foreground'>
              <tr>
                <th className='px-2.5 py-1.5 text-left font-medium'>
                  {t('Model')}
                </th>
                {card.modelColumns.map((column) => (
                  <th
                    key={column}
                    className='px-2.5 py-1.5 text-right font-medium whitespace-nowrap'
                  >
                    {t(column)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {version.modelRows.map((row) => (
                <tr key={row.model} className='border-t'>
                  <td className='px-2.5 py-1.5 whitespace-nowrap'>{row.model}</td>
                  {row.values.map((value, index) => (
                    <td
                      key={card.modelColumns[index]}
                      className='px-2.5 py-1.5 text-right'
                    >
                      {formatValue(value)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </li>
  )
}

function PriceRuleCardView(props: {
  card: PriceRuleCard
  todayKey: string
  onAddDraft: (input: NewPriceDraftInput) => void
}) {
  const { t } = useTranslation()
  const { card } = props
  const [draft, setDraft] = useState<DraftState | null>(null)
  const base = savedBase(card)
  const currentId = currentVersionId(card, props.todayKey)
  const editable = card.modelColumns.length > 0 || (base?.params.length ?? 0) > 0

  const handleSubmit = (event: React.FormEvent) => {
    event.preventDefault()
    if (!draft) return
    if (!/^\d{4}-\d{2}-\d{2}$/.test(draft.effectiveFrom)) {
      setDraft({ ...draft, error: t('Choose a valid effective date') })
      return
    }
    const parse = (text: string) => (text.trim() ? parseViNumber(text) : null)
    const invalid = (text: string) => {
      if (!text.trim()) return false
      const value = parseViNumber(text)
      return value === null || value < 0
    }
    if (
      draft.params.some((text) => !text.trim() || invalid(text)) ||
      draft.rows.some((row) => row.values.some(invalid))
    ) {
      setDraft({ ...draft, error: t('Enter valid numbers (vi-VN format)') })
      return
    }
    props.onAddDraft({
      cardId: card.id,
      kind: card.kind,
      effectiveFrom: draft.effectiveFrom,
      params: (base?.params ?? []).map((param, index) => ({
        ...param,
        value: parse(draft.params[index]),
      })),
      // Rows left completely empty are not part of the new version.
      modelRows: draft.rows
        .filter((row) => row.values.some((text) => text.trim()))
        .map((row) => ({ model: row.model, values: row.values.map(parse) })),
    })
    setDraft(null)
  }

  const updateCell = (rowIndex: number, colIndex: number, text: string) => {
    if (!draft) return
    const rows = draft.rows.map((row, i) =>
      i !== rowIndex
        ? row
        : { ...row, values: row.values.map((v, j) => (j === colIndex ? text : v)) }
    )
    setDraft({ ...draft, rows, error: null })
  }

  return (
    <div className='bg-card flex flex-col gap-3 rounded-2xl border p-4 shadow-xs'>
      <div className='flex flex-wrap items-start justify-between gap-2'>
        <div className='flex min-w-0 flex-col gap-1'>
          <div className='flex flex-wrap items-center gap-2'>
            <h3 className='text-sm font-semibold'>
              {card.kind === 'source' ? t(card.name) : card.name}
            </h3>
            <Badge variant='secondary'>{t(RULE_LABEL[card.ruleKind])}</Badge>
            {card.missingModels.length > 0 && (
              <Badge variant='warning'>
                {t('No rate for {{models}}', {
                  models: card.missingModels.join(', '),
                })}
              </Badge>
            )}
          </div>
          <p className='text-muted-foreground text-xs'>{t(card.formulaKey)}</p>
        </div>
        {editable && !draft && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setDraft(draftFrom(card, props.todayKey))}
          >
            <Plus data-icon='inline-start' />
            {t('Add new price tier')}
          </Button>
        )}
      </div>

      {draft && (
        <form
          onSubmit={handleSubmit}
          className='bg-muted/30 flex flex-col gap-3 rounded-xl border p-3'
        >
          <div className='grid grid-cols-1 gap-2.5 sm:grid-cols-2'>
            <label className='flex flex-col gap-1 text-xs'>
              <span className='text-muted-foreground font-medium'>
                {t('Effective from')}
              </span>
              <Input
                type='date'
                value={draft.effectiveFrom}
                onChange={(event) =>
                  setDraft({ ...draft, effectiveFrom: event.target.value, error: null })
                }
              />
            </label>
            {(base?.params ?? []).map((param, index) => (
              <label key={param.key} className='flex flex-col gap-1 text-xs'>
                <span className='text-muted-foreground font-medium'>
                  {t(param.labelKey)}
                </span>
                <Input
                  type='text'
                  inputMode='decimal'
                  value={draft.params[index]}
                  onChange={(event) => {
                    const params = [...draft.params]
                    params[index] = event.target.value
                    setDraft({ ...draft, params, error: null })
                  }}
                />
              </label>
            ))}
          </div>

          {card.modelColumns.length > 0 && (
            <div className='overflow-x-auto rounded-lg border'>
              <table className='w-full text-xs'>
                <thead className='bg-muted/40 text-muted-foreground'>
                  <tr>
                    <th className='px-2 py-1.5 text-left font-medium'>{t('Model')}</th>
                    {card.modelColumns.map((column) => (
                      <th
                        key={column}
                        className='px-2 py-1.5 text-right font-medium whitespace-nowrap'
                      >
                        {t(column)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {draft.rows.map((row, rowIndex) => (
                    <tr key={row.model} className='border-t'>
                      <td className='px-2 py-1 whitespace-nowrap'>
                        {row.model}
                        {card.missingModels.includes(row.model) && (
                          <span className='text-warning ml-1'>({t('no rate')})</span>
                        )}
                      </td>
                      {row.values.map((value, colIndex) => (
                        <td key={card.modelColumns[colIndex]} className='px-1 py-1'>
                          <Input
                            type='text'
                            inputMode='decimal'
                            aria-label={`${row.model} ${t(card.modelColumns[colIndex])}`}
                            className='h-7 min-w-16 text-right tabular-nums'
                            value={value}
                            onChange={(event) =>
                              updateCell(rowIndex, colIndex, event.target.value)
                            }
                          />
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <p className='text-muted-foreground text-xs'>
            {t('Drafts are previews only: not saved and not applied to the figures yet.')}
          </p>
          {draft.error && (
            <p role='alert' className='text-destructive text-xs'>
              {draft.error}
            </p>
          )}
          <div className='flex justify-end gap-2'>
            <Button type='button' variant='ghost' size='sm' onClick={() => setDraft(null)}>
              {t('Cancel')}
            </Button>
            <Button type='submit' size='sm'>
              {t('Add draft')}
            </Button>
          </div>
        </form>
      )}

      <ul className='divide-border/60 flex flex-col divide-y'>
        {card.versions.map((version) => (
          <VersionItem
            key={version.id}
            card={card}
            version={version}
            isCurrent={version.id === currentId}
          />
        ))}
      </ul>
    </div>
  )
}

// Price settings: one card per channel (cost) or source (selling price). Each
// card names its billing rule, keeps every dated version, and changes prices by
// adding a new version. Without a save API, new versions are unsaved drafts.
export function ProfitPriceConfigSheet(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  priceConfig: ProfitPriceConfig
  onAddDraft: (input: NewPriceDraftInput) => void
  activeTab: 'cost' | 'selling'
  onActiveTabChange: (tab: 'cost' | 'selling') => void
}) {
  const { t } = useTranslation()
  const todayKey = toLocalDateKey(new Date())

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('w-full max-w-none sm:max-w-2xl')}
      >
        <SheetHeader className={sideDrawerHeaderClassName('pr-12')}>
          <SheetTitle>{t('Price settings')}</SheetTitle>
          <SheetDescription>
            {t(
              'Historical tiers are preserved. Add a new price tier with an effective date instead of overwriting old rates.'
            )}
          </SheetDescription>
        </SheetHeader>

        <div className={sideDrawerFormClassName('gap-4')}>
          <Tabs
            value={props.activeTab}
            onValueChange={(value) =>
              props.onActiveTabChange(value === 'selling' ? 'selling' : 'cost')
            }
          >
            <TabsList>
              <TabsTrigger value='cost'>{t('Base cost')}</TabsTrigger>
              <TabsTrigger value='selling'>{t('Selling price')}</TabsTrigger>
            </TabsList>

            <TabsContent value='cost' className='mt-3 flex flex-col gap-3'>
              {[...props.priceConfig.costChannels]
                .sort(
                  (a, b) =>
                    Number(b.missingModels.length > 0) -
                    Number(a.missingModels.length > 0)
                )
                .map((card) => (
                  <PriceRuleCardView
                    key={card.id}
                    card={card}
                    todayKey={todayKey}
                    onAddDraft={props.onAddDraft}
                  />
                ))}
            </TabsContent>

            <TabsContent value='selling' className='mt-3 flex flex-col gap-3'>
              {props.priceConfig.sellingSources.map((card) => (
                <PriceRuleCardView
                  key={card.id}
                  card={card}
                  todayKey={todayKey}
                  onAddDraft={props.onAddDraft}
                />
              ))}
            </TabsContent>
          </Tabs>
        </div>
      </SheetContent>
    </Sheet>
  )
}

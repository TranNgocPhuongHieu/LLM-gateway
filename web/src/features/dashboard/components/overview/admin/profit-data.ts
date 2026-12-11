import { listLocalDays } from '../overview-metrics'
import {
  previousComparableRange,
  toLocalDateKey,
  type TimeRange,
} from '../overview-time-range'
import type { AdminProfitRow } from '../../../types'
import type {
  ModelChannelCostUnitPriceRow,
  ModelSellingUnitPriceRow,
  ModelTokenUnitPrices,
  ModelUnitPriceMatrix,
  NewPriceDraftInput,
  PriceRuleCard,
  ProfitBreakdownGroupBy,
  ProfitBreakdownRow,
  ProfitBreakdownSubRow,
  ProfitDailyPoint,
  ProfitMetrics,
  ProfitOverviewData,
  ProfitPriceConfig,
  ProfitSource,
  ProfitSourceFilter,
  ProfitSummary,
  SellingPriceSource,
  UnitPriceCell,
} from './profit-types'

export const PROFIT_SOURCE_LABELS: Record<ProfitSource, string> = {
  site: 'Site customers',
  ckey: 'ckey',
  vilao: 'vilao',
  funpay: 'funpay',
  internal: 'Internal',
}

// Labels that say which upstream a channel is; the API name is the fallback,
// and deleted channels have none.
const CHANNEL_NAMES: Record<string, string> = {
  '26': 'Claude-kiro-token',
  '25': 'Claude-kiro',
  '29': 'Claude-11860 (xpiki)',
  '28': 'xpiki (old channel, deleted)',
  '10': '9router',
}

interface ProfitRecord {
  dateKey: string
  source: ProfitSource
  channelId: string
  channelName: string
  model: string
  requests: number
  revenueVnd: number
  baseCostVnd: number | null
  platformFeeVnd: number
}

// API rows (one per day x source x channel x model) as records.
export function toProfitRecords(rows: readonly AdminProfitRow[]): ProfitRecord[] {
  return rows.map((row) => {
    const channelId = String(row.channel_id)
    return {
      dateKey: row.day,
      source: row.source,
      channelId,
      channelName: CHANNEL_NAMES[channelId] || row.channel_name || `#${channelId}`,
      model: row.model,
      requests: row.requests,
      revenueVnd: row.revenue_vnd,
      baseCostVnd: row.base_cost_vnd,
      platformFeeVnd: row.platform_fee_vnd,
    }
  })
}

// ---------------------------------------------------------------------------
// Unit prices (VND per 1M tokens) for the detail sheet, current versions.
// [input, output, cache read, cache write]; null = not applicable.
// ---------------------------------------------------------------------------

type PriceQuad = [number | null, number | null, number | null, number | null]

const OPUS: PriceQuad = [2000, 10000, 600, 600]
const SONNET: PriceQuad = [1000, 5000, 500, 500]
const HAIKU: PriceQuad = [200, 1000, 100, 100]

// Site list price from the billing expressions (context <= 272k tokens).
// Models without their own cache-write price charge 1/4 of output.
const SITE_LIST_PRICE: Record<string, PriceQuad> = {
  'claude-opus-5-5': OPUS,
  'claude-opus-5': OPUS,
  'claude-opus-4-6': OPUS,
  'claude-opus-4-7': OPUS,
  'claude-opus-4-8': OPUS,
  'claude-sonnet-5-5': SONNET,
  'claude-sonnet-5': SONNET,
  'claude-haiku-5-5': HAIKU,
  'claude-haiku-4-5': HAIKU,
  'claude-fable-5-1': [8000, 40000, 4000, 10000],
  'claude-fable-5': [5000, 25000, 2500, 6250],
  'gpt-6-luna': [100, 500, 10, null],
  'gpt-6-sol': [700, 3500, 350, null],
  'gpt-6.1-sol': [700, 3500, 350, null],
  'gpt-6.2-sol': [700, 3500, 350, null],
  'gpt-6.1-terra': [350, 1750, 175, null],
  'gpt-6-astra': [3000, 15000, 1500, null],
  'gpt-6.2-astra': [3000, 15000, 1500, null],
  'gpt-5.6-luna': [200, 1000, 100, null],
  'gpt-5.6-sol': [1200, 6000, 600, null],
  'gpt-5.6-terra': [500, 2500, 250, null],
}

const RESALE_PRICE: Partial<Record<SellingPriceSource, Record<string, PriceQuad>>> = {
  ckey: { 'claude-opus-5-5': [1500, 7500, 600, 3000] },
  vilao: {
    'claude-opus-5-5': [2000, 10000, 1000, 5000],
    'claude-sonnet-5-5': [1000, 5000, 500, 2500],
  },
}

const KIRO_VND_PER_CREDIT = 40
const KIRO_OUTPUT_WEIGHT = 53.934
const KIRO_COEFFICIENT: Record<string, number> = {
  'claude-sonnet-5-5': 5.811,
  'claude-opus-5-5': 8.940076,
  'claude-haiku-5-5': 1.788,
  'claude-sonnet-5': 9.045,
  'claude-opus-5': 12.465,
}

const XPIKI_VND = 130
const XPIKI_UNIT_CREDITS = 150_000
const XPIKI_MULTIPLIER = 4
const XPIKI_RATE: Record<string, [number, number]> = {
  'claude-opus-5-5': [0.15, 0.75],
  'claude-opus-4-6': [0.15, 0.75],
  'claude-sonnet-5': [0.09, 0.45],
  'claude-sonnet-5-5': [0.09, 0.45],
  'claude-haiku-4-5': [0.04, 0.2],
  'claude-fable-5-1': [0.3, 1.5],
  'claude-haiku-5-5': [0.04, 0.2],
  'claude-opus-5': [0.15, 0.75],
  'claude-opus-4-8': [0.15, 0.75],
  'claude-fable-5': [0.3, 1.5],
}

// undefined = channel has no rate for this model (shown as "?").
function channelCostPerMillion(channelId: string, model: string): PriceQuad | undefined {
  switch (channelId) {
    case '26':
      return [400, 400, 400, 400]
    case '10':
      return [0, 0, 0, 0]
    case '25': {
      const a = KIRO_COEFFICIENT[model]
      if (a === undefined) return undefined
      const perToken = a * KIRO_VND_PER_CREDIT
      return [perToken, perToken * KIRO_OUTPUT_WEIGHT, perToken, perToken]
    }
    case '28':
    case '29': {
      const rate = XPIKI_RATE[model]
      if (!rate) return undefined
      const k = (XPIKI_MULTIPLIER * XPIKI_VND * 1_000_000) / XPIKI_UNIT_CREDITS
      // XPiki reports no cache-write tokens.
      return [rate[0] * k, rate[1] * k, (rate[0] / 2) * k, null]
    }
    default:
      return undefined
  }
}

function quadToPrices(quad: PriceQuad | undefined): ModelTokenUnitPrices {
  const cell = (value: number | null | undefined): UnitPriceCell =>
    quad === undefined
      ? { kind: 'missing' }
      : value === null || value === undefined
        ? { kind: 'na' }
        : { kind: 'price', vndPer1M: Math.round(value) }
  return {
    input: cell(quad?.[0]),
    output: cell(quad?.[1]),
    cacheRead: cell(quad?.[2]),
    cacheWrite: cell(quad?.[3]),
  }
}

function buildModelUnitPrices(
  model: string,
  channelIds: string[],
  sources: Set<ProfitSource>
): ModelUnitPriceMatrix {
  const selling: ModelSellingUnitPriceRow[] = [
    {
      source: 'site',
      labelKey: PROFIT_SOURCE_LABELS.site,
      prices: quadToPrices(SITE_LIST_PRICE[model]),
    },
  ]
  for (const source of ['ckey', 'vilao'] as const) {
    const quad = RESALE_PRICE[source]?.[model]
    if (quad && sources.has(source)) {
      selling.push({ source, labelKey: PROFIT_SOURCE_LABELS[source], prices: quadToPrices(quad) })
    }
  }
  const costs: ModelChannelCostUnitPriceRow[] = channelIds.map((channelId) => ({
    channelId,
    channelName: CHANNEL_NAMES[channelId] ?? channelId,
    prices: quadToPrices(channelCostPerMillion(channelId, model)),
  }))
  return { selling, costs }
}

// ---------------------------------------------------------------------------
// Price rules shown in the "Price settings" sheet.
// ---------------------------------------------------------------------------

const TOKEN_PRICE_COLUMNS = ['Input', 'Output', 'Cache read', 'Cache write', 'Minimum per request']

export function createInitialPriceConfig(): ProfitPriceConfig {
  const kiroRows = (haiku: number) =>
    Object.entries({ ...KIRO_COEFFICIENT, 'claude-haiku-5-5': haiku }).map(([model, a]) => ({
      model,
      values: [a],
    }))
  const xpikiRows = Object.entries(XPIKI_RATE).map(([model, rate]) => ({
    model,
    values: [rate[0], rate[1]],
  }))
  const costChannels: PriceRuleCard[] = [
    {
      id: '26',
      name: CHANNEL_NAMES['26'],
      kind: 'channel',
      ruleKind: 'per_token',
      formulaKey: 'Every token type (input, output, cache read, cache write) costs the same.',
      modelColumns: [],
      missingModels: [],
      versions: [
        {
          id: 'kiro-token-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [{ key: 'vndPer1M', labelKey: 'VND per 1M tokens', value: 400 }],
          modelRows: [],
        },
      ],
    },
    {
      id: '25',
      name: CHANNEL_NAMES['25'],
      kind: 'channel',
      ruleKind: 'kiro_credit',
      formulaKey:
        'Credits = (input + cache read + cache write + output × output weight) × model coefficient ÷ 1M.',
      modelColumns: ['Coefficient'],
      missingModels: [],
      versions: [
        {
          id: 'kiro-credit-2026-12-01',
          effectiveFrom: '2026-12-01',
          params: [
            { key: 'vndPerCredit', labelKey: 'VND per credit', value: KIRO_VND_PER_CREDIT },
            { key: 'outputWeight', labelKey: 'Output weight', value: KIRO_OUTPUT_WEIGHT },
          ],
          modelRows: kiroRows(1.788),
        },
        {
          id: 'kiro-credit-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [
            { key: 'vndPerCredit', labelKey: 'VND per credit', value: KIRO_VND_PER_CREDIT },
            { key: 'outputWeight', labelKey: 'Output weight', value: KIRO_OUTPUT_WEIGHT },
          ],
          modelRows: kiroRows(2.17),
        },
      ],
    },
    {
      id: '29',
      name: CHANNEL_NAMES['29'],
      kind: 'channel',
      ruleKind: 'xpiki',
      formulaKey:
        'Per request: floor(input × input rate + output × output rate + cache read × input rate ÷ 2) × multiplier XPiki credits. Also applies to the deleted old XPiki channel.',
      modelColumns: ['Input (credit/token)', 'Output (credit/token)'],
      missingModels: [],
      versions: [
        {
          id: 'xpiki-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [
            { key: 'vndPerUnit', labelKey: 'VND per 150,000 XPiki credits', value: XPIKI_VND },
            { key: 'multiplier', labelKey: 'Multiplier', value: XPIKI_MULTIPLIER },
          ],
          modelRows: xpikiRows,
        },
      ],
    },
    {
      id: '10',
      name: CHANNEL_NAMES['10'],
      kind: 'channel',
      ruleKind: 'free',
      formulaKey: 'No cost.',
      modelColumns: [],
      missingModels: [],
      versions: [
        { id: '9router-2026-11-01', effectiveFrom: '2026-11-01', params: [], modelRows: [] },
      ],
    },
  ]

  const resaleRows = (source: 'ckey' | 'vilao', minimums: Record<string, number>) =>
    Object.entries(RESALE_PRICE[source] ?? {}).map(([model, quad]) => ({
      model,
      values: [...quad, minimums[model] ?? null],
    }))
  const sellingSources: PriceRuleCard[] = [
    {
      id: 'site',
      name: PROFIT_SOURCE_LABELS.site,
      kind: 'source',
      ruleKind: 'site_cash',
      formulaKey:
        'Credits used × (cash the customer paid ÷ all credits they ever had). Bonus, signup and admin-granted credits bring no revenue; customers who never paid bring 0.',
      modelColumns: [],
      missingModels: [],
      versions: [{ id: 'site-2026-11-01', effectiveFrom: '2026-11-01', params: [], modelRows: [] }],
    },
    {
      id: 'ckey',
      name: PROFIT_SOURCE_LABELS.ckey,
      kind: 'source',
      ruleKind: 'resale_token',
      formulaKey: 'Own price per 1M tokens for listed models; other models 1,000 VND per credit.',
      modelColumns: TOKEN_PRICE_COLUMNS,
      missingModels: [],
      versions: [
        {
          id: 'ckey-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [{ key: 'feePercent', labelKey: 'Platform fee (% of revenue)', value: 0 }],
          modelRows: resaleRows('ckey', {}),
        },
      ],
    },
    {
      id: 'vilao',
      name: PROFIT_SOURCE_LABELS.vilao,
      kind: 'source',
      ruleKind: 'resale_token',
      formulaKey:
        'Each request pays the larger of its token price and the minimum per request; other models 1,000 VND per credit.',
      modelColumns: TOKEN_PRICE_COLUMNS,
      missingModels: [],
      versions: [
        {
          id: 'vilao-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [{ key: 'feePercent', labelKey: 'Platform fee (% of revenue)', value: 20 }],
          modelRows: resaleRows('vilao', { 'claude-opus-5-5': 15, 'claude-sonnet-5-5': 10 }),
        },
      ],
    },
    {
      id: 'funpay',
      name: PROFIT_SOURCE_LABELS.funpay,
      kind: 'source',
      ruleKind: 'per_credit',
      formulaKey: 'Credits used × price per credit.',
      modelColumns: [],
      missingModels: [],
      versions: [
        {
          id: 'funpay-2026-11-01',
          effectiveFrom: '2026-11-01',
          params: [{ key: 'vndPerCredit', labelKey: 'VND per credit', value: 1000 }],
          modelRows: [],
        },
      ],
    },
    {
      id: 'internal',
      name: PROFIT_SOURCE_LABELS.internal,
      kind: 'source',
      ruleKind: 'internal',
      formulaKey: 'Admin test keys: cost is counted, revenue is 0.',
      modelColumns: [],
      missingModels: [],
      versions: [{ id: 'internal-2026-11-01', effectiveFrom: '2026-11-01', params: [], modelRows: [] }],
    },
  ]
  return { costChannels, sellingSources }
}

export const INITIAL_PRICE_CONFIG: ProfitPriceConfig = createInitialPriceConfig()

// Adds an unsaved draft version. Drafts never change the figures: there is no
// API to persist them yet.
export function appendPriceDraft(
  config: ProfitPriceConfig,
  input: NewPriceDraftInput
): ProfitPriceConfig {
  const draft = {
    id: `draft-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    effectiveFrom: input.effectiveFrom,
    draft: true,
    params: input.params,
    modelRows: input.modelRows,
  }
  const update = (cards: PriceRuleCard[]) =>
    cards.map((card) =>
      card.id !== input.cardId
        ? card
        : {
            ...card,
            versions: [draft, ...card.versions].sort((a, b) =>
              b.effectiveFrom.localeCompare(a.effectiveFrom)
            ),
          }
    )
  return input.kind === 'channel'
    ? { ...config, costChannels: update(config.costChannels) }
    : { ...config, sellingSources: update(config.sellingSources) }
}

// ---------------------------------------------------------------------------
// Aggregation (null cost stays null, never coerced to 0)
// ---------------------------------------------------------------------------

interface MetricsAccumulator {
  requests: number
  pricedRequests: number
  missingCostRequests: number
  revenueVnd: number
  pricedRevenueVnd: number
  baseCostVnd: number
  pricedPlatformFeeVnd: number
  platformFeeVnd: number
}

function createAccumulator(): MetricsAccumulator {
  return {
    requests: 0,
    pricedRequests: 0,
    missingCostRequests: 0,
    revenueVnd: 0,
    pricedRevenueVnd: 0,
    baseCostVnd: 0,
    pricedPlatformFeeVnd: 0,
    platformFeeVnd: 0,
  }
}

function addToAccumulator(acc: MetricsAccumulator, rec: ProfitRecord) {
  acc.requests += rec.requests
  acc.revenueVnd += rec.revenueVnd
  acc.platformFeeVnd += rec.platformFeeVnd
  if (rec.baseCostVnd === null) {
    acc.missingCostRequests += rec.requests
  } else {
    acc.pricedRequests += rec.requests
    acc.pricedRevenueVnd += rec.revenueVnd
    acc.baseCostVnd += rec.baseCostVnd
    acc.pricedPlatformFeeVnd += rec.platformFeeVnd
  }
}

// Profit and margin cover only requests with a known cost.
function finalizeMetrics(acc: MetricsAccumulator): ProfitMetrics {
  const hasPriced = acc.pricedRequests > 0
  const costVnd = hasPriced ? acc.baseCostVnd + acc.pricedPlatformFeeVnd : null
  const profitVnd = costVnd === null ? null : acc.pricedRevenueVnd - costVnd
  return {
    requests: acc.requests,
    pricedRequests: acc.pricedRequests,
    missingCostRequests: acc.missingCostRequests,
    revenueVnd: acc.revenueVnd,
    pricedRevenueVnd: acc.pricedRevenueVnd,
    baseCostVnd: hasPriced ? acc.baseCostVnd : null,
    platformFeeVnd: hasPriced ? acc.pricedPlatformFeeVnd : acc.platformFeeVnd,
    costVnd,
    profitVnd,
    marginPercent:
      profitVnd !== null && acc.pricedRevenueVnd > 0
        ? (profitVnd / acc.pricedRevenueVnd) * 100
        : null,
  }
}

function filterRecords(
  records: readonly ProfitRecord[],
  range: TimeRange,
  source: ProfitSourceFilter
) {
  const days = listLocalDays(range)
  const daySet = new Set(days)
  const items = records.filter(
    (rec) => daySet.has(rec.dateKey) && (source === 'all' || rec.source === source)
  )
  return { days, items }
}

function summarize(items: readonly ProfitRecord[]): ProfitSummary {
  const acc = createAccumulator()
  for (const rec of items) addToAccumulator(acc, rec)
  return finalizeMetrics(acc)
}

function buildBreakdown(
  items: readonly ProfitRecord[],
  groupBy: ProfitBreakdownGroupBy
): ProfitBreakdownRow[] {
  const groups = new Map<
    string,
    {
      name: string
      acc: MetricsAccumulator
      subMap: Map<string, { name: string; acc: MetricsAccumulator }>
      channelIds: Set<string>
      sources: Set<ProfitSource>
    }
  >()

  for (const rec of items) {
    const [key, name, subKey, subName] =
      groupBy === 'model'
        ? [rec.model, rec.model, rec.channelId, rec.channelName]
        : groupBy === 'channel'
          ? [rec.channelId, rec.channelName, rec.model, rec.model]
          : [rec.source, PROFIT_SOURCE_LABELS[rec.source], rec.model, rec.model]

    let group = groups.get(key)
    if (!group) {
      group = { name, acc: createAccumulator(), subMap: new Map(), channelIds: new Set(), sources: new Set() }
      groups.set(key, group)
    }
    addToAccumulator(group.acc, rec)
    group.channelIds.add(rec.channelId)
    group.sources.add(rec.source)

    let sub = group.subMap.get(subKey)
    if (!sub) {
      sub = { name: subName, acc: createAccumulator() }
      group.subMap.set(subKey, sub)
    }
    addToAccumulator(sub.acc, rec)
  }

  return [...groups.entries()]
    .map(([id, group]) => {
      const subRows: ProfitBreakdownSubRow[] = [...group.subMap.entries()]
        .map(([subId, sub]) => ({ id: subId, name: sub.name, ...finalizeMetrics(sub.acc) }))
        .sort((a, b) => b.revenueVnd - a.revenueVnd)
      const row: ProfitBreakdownRow = {
        id,
        name: group.name,
        groupBy,
        ...finalizeMetrics(group.acc),
        subRows,
      }
      if (groupBy === 'model') {
        // Channels ordered by revenue so the busiest one comes first.
        row.unitPrices = buildModelUnitPrices(
          id,
          subRows.map((sub) => sub.id),
          group.sources
        )
      }
      return row
    })
    .sort((a, b) => b.revenueVnd - a.revenueVnd)
}

// Builds the page from the current and previous period's records. Sums are
// rounded to whole VND only when shown.
export function buildProfitOverview(
  records: readonly ProfitRecord[],
  range: TimeRange,
  source: ProfitSourceFilter,
  now: Date = new Date()
): ProfitOverviewData {
  const { days, items } = filterRecords(records, range, source)
  const prev = filterRecords(records, previousComparableRange(range), source)
  const todayKey = toLocalDateKey(now)

  const buckets = new Map(days.map((day) => [day, createAccumulator()]))
  for (const rec of items) {
    const bucket = buckets.get(rec.dateKey)
    if (bucket) addToAccumulator(bucket, rec)
  }
  const daily: ProfitDailyPoint[] = days.map((dateKey) => ({
    dateKey,
    isToday: dateKey === todayKey,
    ...finalizeMetrics(buckets.get(dateKey) ?? createAccumulator()),
  }))

  return {
    summary: summarize(items),
    previousSummary: prev.items.length > 0 ? summarize(prev.items) : null,
    daily,
    byModel: buildBreakdown(items, 'model'),
    byChannel: buildBreakdown(items, 'channel'),
    bySource: buildBreakdown(items, 'source'),
  }
}

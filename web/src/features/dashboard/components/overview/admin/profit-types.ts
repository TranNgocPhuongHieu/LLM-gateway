export type ProfitSource = 'site' | 'ckey' | 'vilao' | 'funpay' | 'internal'

export type ProfitSourceFilter = 'all' | ProfitSource

export type ProfitBreakdownGroupBy = 'model' | 'channel' | 'source'

export type SellingPriceSource = 'site' | 'ckey' | 'vilao'

export type UnitPriceCell =
  | { kind: 'price'; vndPer1M: number }
  | { kind: 'missing' }
  | { kind: 'na' }

export interface ModelTokenUnitPrices {
  input: UnitPriceCell
  output: UnitPriceCell
  cacheRead: UnitPriceCell
  cacheWrite: UnitPriceCell
}

export interface ModelSellingUnitPriceRow {
  source: SellingPriceSource
  labelKey: string
  prices: ModelTokenUnitPrices
}

export interface ModelChannelCostUnitPriceRow {
  channelId: string
  channelName: string
  prices: ModelTokenUnitPrices
}

export interface ModelUnitPriceMatrix {
  selling: ModelSellingUnitPriceRow[]
  costs: ModelChannelCostUnitPriceRow[]
}

export interface ProfitMetrics {
  requests: number
  pricedRequests: number
  missingCostRequests: number
  revenueVnd: number
  pricedRevenueVnd: number
  // Null when all requests in the slice lack base cost (never coerced to 0).
  baseCostVnd: number | null
  platformFeeVnd: number
  // Total cost (base cost + platform fee); null when base cost is missing.
  costVnd: number | null
  // Profit computed over requests with known cost; null when no requests have cost.
  profitVnd: number | null
  marginPercent: number | null
}

export type ProfitSummary = ProfitMetrics

export interface ProfitDailyPoint extends ProfitMetrics {
  dateKey: string
  isToday: boolean
}

export interface ProfitBreakdownSubRow extends ProfitMetrics {
  id: string
  name: string
}

export interface ProfitBreakdownRow extends ProfitMetrics {
  id: string
  name: string
  groupBy: ProfitBreakdownGroupBy
  subRows: ProfitBreakdownSubRow[]
  unitPrices?: ModelUnitPriceMatrix
}

// How a channel charges us (cost) or how a source pays us (selling price).
// Each kind has its own parameters; per-1M-token prices alone cannot express
// Kiro credits, XPiki's per-request multiplier, or per-request minimums.
export type CostRuleKind = 'per_token' | 'kiro_credit' | 'xpiki' | 'free'
export type SellingRuleKind =
  | 'site_cash'
  | 'resale_token'
  | 'per_credit'
  | 'internal'
export type PriceRuleKind = CostRuleKind | SellingRuleKind

export interface PriceRuleParam {
  key: string
  labelKey: string
  value: number | null
}

export interface PriceRuleModelRow {
  model: string
  // One value per PriceRuleCard.modelColumns entry; null = not set.
  values: (number | null)[]
}

export interface PriceRuleVersion {
  id: string
  effectiveFrom: string
  // Draft versions are previews only: not saved and not applied to figures.
  draft?: boolean
  params: PriceRuleParam[]
  modelRows: PriceRuleModelRow[]
}

export interface PriceRuleCard {
  id: string
  name: string
  kind: 'channel' | 'source'
  ruleKind: PriceRuleKind
  // i18n key describing the formula in plain words.
  formulaKey: string
  // i18n label keys of the per-model columns (empty when the rule is flat).
  modelColumns: string[]
  // Models that reach this channel but have no rate yet.
  missingModels: string[]
  // Newest first.
  versions: PriceRuleVersion[]
}

export interface ProfitPriceConfig {
  costChannels: PriceRuleCard[]
  sellingSources: PriceRuleCard[]
}

export interface NewPriceDraftInput {
  cardId: string
  kind: 'channel' | 'source'
  effectiveFrom: string
  params: PriceRuleParam[]
  modelRows: PriceRuleModelRow[]
}

export interface ProfitOverviewData {
  summary: ProfitSummary
  previousSummary: ProfitSummary | null
  daily: ProfitDailyPoint[]
  byModel: ProfitBreakdownRow[]
  byChannel: ProfitBreakdownRow[]
  bySource: ProfitBreakdownRow[]
}

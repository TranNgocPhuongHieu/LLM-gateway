/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { TimeGranularity } from '@/lib/time'

// ============================================================================
// Quota & Usage Data Types
// ============================================================================

export interface QuotaDataItem {
  id?: number
  user_id?: number
  username?: string
  model_name?: string
  created_at: number
  token_used?: number
  count?: number
  quota?: number
}

export interface FlowQuotaDataItem {
  user_id?: number
  username?: string
  node_name?: string
  use_group?: string
  token_id?: number
  token_name?: string
  channel_id?: number
  channel_name?: string
  model_name?: string
  token_used?: number
  count?: number
  quota?: number
}

export type FlowMetric = 'quota' | 'tokens' | 'requests'

export type FlowOverflowMode = 'aggregate' | 'hide'

export type FlowRole = 'user' | 'admin' | 'root'

export type FlowNodeKind =
  | 'user'
  | 'node'
  | 'token'
  | 'group'
  | 'model'
  | 'channel'

export interface FlowNodeFilter {
  kind: FlowNodeKind
  id: string
}

export interface FlowLinkSelection {
  source: string
  target: string
}

export interface FlowBuildOptions {
  role?: FlowRole
  selectedUsers?: string[]
  selectedNodes?: FlowNodeFilter[]
  activeNode?: FlowNodeFilter
  activeLink?: FlowLinkSelection
  colorPalette?: readonly string[]
  visibleStages?: FlowNodeKind[]
  topNodeLimit?: number
  overflowMode?: FlowOverflowMode
  // When true, sensitive node labels (users, tokens, nodes, groups, channels)
  // are partially masked in the rendered graph while keeping node identity so
  // the Sankey shape stays intact.
  maskSensitive?: boolean
  // Resolves the label for a token whose record no longer exists (deleted).
  // Lets the caller inject a localized string such as "Deleted (123)".
  deletedTokenLabel?: (tokenId: number) => string
  otherNodeLabel?: (kind: FlowNodeKind) => string
}

export interface DashboardFlowNode {
  id: string
  label: string
  kind: FlowNodeKind
  value: number
  requests: number
  quota: number
  tokens: number
  color: string
  colorKey: string
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowLink {
  source: string
  target: string
  value: number
  requests: number
  quota: number
  tokens: number
  sourceLabel: string
  targetLabel: string
  color: string
  linkColor: string
  linkAlpha: number
  hoverColor: string
  colorKey: string
  share: number
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowGraph {
  nodes: DashboardFlowNode[]
  links: DashboardFlowLink[]
}

export interface FlowUserFilterOption {
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowNodeFilterOption {
  kind: FlowNodeKind
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowFilterOptions {
  users: FlowUserFilterOption[]
  nodes: FlowNodeFilterOption[]
}

export interface FlowSummary {
  quota: number
  tokens: number
  requests: number
}

export interface ProcessedFlowData {
  summary: FlowSummary
  flow: DashboardFlowGraph
  filterOptions: FlowFilterOptions
}

// ============================================================================
// Uptime Monitoring Types
// ============================================================================

export interface UptimeMonitor {
  name: string
  uptime: number
  status: number
  group?: string
}

export interface UptimeGroupResult {
  categoryName: string
  monitors: UptimeMonitor[]
}

// ============================================================================
// Dashboard Filter Types
// ============================================================================

export interface DashboardFilters {
  start_timestamp?: Date
  end_timestamp?: Date
  time_granularity?: TimeGranularity
  username?: string
}

export type ConsumptionDistributionChartType = 'bar' | 'area'

export type ModelAnalyticsChartTab = 'trend' | 'proportion' | 'top'

export interface DashboardChartPreferences {
  consumptionDistributionChart: ConsumptionDistributionChartType
  modelAnalyticsChart: ModelAnalyticsChartTab
  defaultTimeRangeDays: number
  defaultTimeGranularity: TimeGranularity
}

// User analytics selections are held by the dashboard parent so they survive
// switching between dashboard sub-sections, matching the model/flow filters.
export interface UserChartsFilters {
  timeGranularity: TimeGranularity
  selectedRange: number
  topUserLimit: number
}

// ============================================================================
// API Info Types
// ============================================================================

export interface ApiInfoItem {
  url: string
  route: string
  description: string
  color: string
}

export interface PingStatus {
  latency: number | null
  testing: boolean
  error: boolean
}

export type PingStatusMap = Record<string, PingStatus>

// ============================================================================
// Chart Types
// ============================================================================

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type VChartSpec = Record<string, any>

export interface ProcessedChartData {
  spec_pie: VChartSpec
  spec_line: VChartSpec
  spec_area: VChartSpec
  spec_model_line: VChartSpec
  spec_rank_bar: VChartSpec
  totalQuotaDisplay: string
  totalCountDisplay: string
}

export interface ProcessedUserChartData {
  spec_user_rank: VChartSpec
  spec_user_trend: VChartSpec
}

// ============================================================================
// Announcement Types
// ============================================================================

export interface AnnouncementItem {
  id?: number
  content: string
  publishDate?: string
  type?: 'default' | 'ongoing' | 'success' | 'warning' | 'error'
  extra?: string
}

// ============================================================================
// FAQ Types
// ============================================================================

export interface FAQItem {
  id?: number
  question: string
  answer: string
}

// ============================================================================
// Customer Overview Usage Types (self-scoped, additive)
// ============================================================================

export interface SelfApiResponse<T> {
  success: boolean
  message?: string
  data?: T
}

export type SelfBreakdownGroupBy = 'model' | 'token'

export interface SelfBreakdownItem {
  key: string
  // Empty string for a token that was deleted (group_by=token only).
  label: string
  quota: number
  count: number
  token_used: number
}

export interface SelfBreakdownData {
  total: { quota: number; count: number; token_used: number }
  items: SelfBreakdownItem[]
}

export interface SelfErrorCategoryItem {
  category: string
  count: number
  last_at: number
  model_name: string
}

export interface SelfErrorSummaryData {
  total: number
  truncated: boolean
  categories: SelfErrorCategoryItem[]
  // Exact number of client cancels in the range (not capped like categories).
  cancelled?: number
}

// System-wide summary for the super admin Overview (GET /api/data/admin_summary).
// Quota fields are raw quota units; convert them with the currency helpers.
export interface AdminTopupMethodStat {
  method: string
  currency: string
  // Native amount in `currency` (e.g. VND, USDT), not quota.
  amount: number
  count: number
  // Money paid in VND before bonus, and the bonus credited on top, in VND.
  // Only SePay and USDT orders carry them; other methods report 0.
  paid_vnd: number
  bonus_vnd: number
}

// Profit report rows for the root admin (GET /api/data/profit): one row per
// local day (UTC+7), source, channel and model. base_cost_vnd is null when the
// channel has no rate for the model.
export type AdminProfitSource = 'site' | 'ckey' | 'vilao' | 'funpay' | 'internal'

export interface AdminProfitRow {
  day: string
  source: AdminProfitSource
  channel_id: number
  channel_name: string
  model: string
  requests: number
  revenue_vnd: number
  platform_fee_vnd: number
  base_cost_vnd: number | null
}

export interface AdminProfitReport {
  rows: AdminProfitRow[]
}

export interface AdminSummaryData {
  topup: {
    // Quota credited to wallets (includes bonus). Prefer paid_vnd for revenue.
    credited_quota: number
    paid_vnd: number
    bonus_vnd: number
    count: number
    pending_count: number
    by_method: AdminTopupMethodStat[]
  }
  users: {
    new_users: number
    new_google_users: number
    signup_quota_granted: number
    active_users: number
  }
  // Requests the client ended itself are not failures: they are left out of
  // total and errors and counted in cancelled.
  requests: {
    total: number
    errors: number
    cancelled: number
  }
  usage: {
    // Quota charged on successful requests.
    consumed_quota: number
  }
  // Same final outcomes as requests, per user. no_response = the part of
  // errors where the client gave up because the upstream sent nothing.
  requests_by_user?: AdminUserRequestStat[]
}

export interface AdminUserRequestStat {
  user_id: number
  username: string
  total: number
  errors: number
  cancelled: number
  no_response: number
}

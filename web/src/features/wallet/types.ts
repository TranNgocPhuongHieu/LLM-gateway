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
// ============================================================================
// Wallet Type Definitions
// ============================================================================

/**
 * Generic API response
 */
export interface ApiResponse<T = unknown> {
  success?: boolean
  message?: string
  data?: T
}

/**
 * Standard API response types
 */
export type TopupInfoResponse = ApiResponse<TopupInfo>
/**
 * Topup configuration information (GET /api/user/topup/info)
 */
export interface TopupInfo {
  enable_sepay_topup?: boolean
  enable_binance_topup?: boolean
  enable_idatariver_topup?: boolean
  idatariver?: IDataRiverLimits
  binance_min_usdt?: string
  binance_max_usdt?: string
  binance_addresses?: Record<string, string>
  binance_networks?: Record<string, boolean>
  /** Optional topup link for purchasing codes */
  topup_link?: string
  /** Whether compliance confirmation has been completed */
  payment_compliance_confirmed?: boolean
  /** Current compliance terms version */
  payment_compliance_terms_version?: string
}

/**
 * User wallet data
 */
export interface UserWalletData {
  /** User ID */
  id: number
  /** Username */
  username: string
  /** Current quota balance */
  quota: number
  /** Total used quota */
  used_quota: number
  /** Total request count */
  request_count: number
  /** User group */
  group: string
}

/**
 * Topup record status
 */
export type TopupStatus = 'success' | 'pending' | 'expired'

export type IDataRiverMethod = 'alipay'
export type IDataRiverStatus = 'creating' | 'pending' | 'paid' | 'expired' | 'review' | 'refund'

export interface IDataRiverLimits {
  min_usd: number
  max_usd: number
  unit_price_usd: string
  surcharge_percent: string
  credits_per_usd: number
  /** USD→VND rate shared with USDT top-ups (1 credit = 1,000 VND). */
  rate_vnd?: string
  /** USDT bonus tiers, applied to the USD top-up value. */
  bonus_tiers?: { min_usdt: string; max_usdt?: string; bonus_percent: string }[]
}

export interface IDataRiverOrder {
  trade_no: string
  status: IDataRiverStatus
  method: IDataRiverMethod
  amount_usd: number
  credits: number
  unit_price_usd: string
  price_usd: string
  surcharge_percent: string
  surcharge_usd: string
  payment_fee_percent: string
  payment_fee_usd: string
  total_usd: string
  exchange_rate: string
  pay_amount: string
  pay_currency: string
  pay_url?: string
}

/**
 * Topup billing record
 */
export interface TopupRecord {
  username?: string
  payment_provider?: string
  sepay?: { flow?: string; credits: number; amount_vnd: number; verification_status: string; verification_reason?: string; order_id?: string; transaction_id?: string; created_at?: string; expires_at?: string }
  binance?: { amount_usdt: string; requested_amount_usdt?: string; payable_amount_usdt?: string; network: string; status: string; verification_reason?: string; matched_deposit_id?: number; deposit?: { tx_id?: string; amount_usdt?: string; match_status?: string; review_reason?: string; confirm_times?: string } }
  idatariver?: { status: IDataRiverStatus; pay_amount?: string; pay_currency?: string; amount_vnd?: number; provider_order_id?: string; review_reason?: string }
  /** Record ID */
  id: number
  /** User ID */
  user_id: number
  /** Topup amount (quota) */
  amount: number
  /** Payment amount (actual money paid) */
  money: number
  /** Trade/order number */
  trade_no: string
  /** Payment method type */
  payment_method: string
  /** Creation timestamp */
  create_time: number
  /** Completion timestamp */
  complete_time?: number
  /** Payment status */
  status: TopupStatus
}

/**
 * Billing history response
 */
export interface BillingHistoryResponse {
  items: TopupRecord[]
  total: number
  summary?: TopupSummary
}

export interface TopupSummary {
  total: number
  pending: number
  success: number
  cancelled: number
}

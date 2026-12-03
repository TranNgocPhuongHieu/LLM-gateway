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
import { formatLocalCurrencyAmount, formatVndFiat } from '@/lib/currency'
import { useSystemConfigStore } from '@/stores/system-config-store'

// ============================================================================
// Wallet-specific Formatting Functions
// ============================================================================

/**
 * Format currency amount that is in local currency.
 * Converted to display unit ($ when in CUSTOM mode).
 */
export function formatCurrency(amount: number | string): string {
  const numeric =
    typeof amount === 'number' ? amount : Number.parseFloat(String(amount))
  if (!Number.isFinite(numeric)) return '-'

  return formatLocalCurrencyAmount(numeric, { showSymbol: false })
}

/**
 * Format actual fiat payment charged to user's payment method.
 * In CUSTOM (VND) mode, clearly formatted with ₫ to avoid confusing credit $ with real payment.
 */
export function formatFiatPayment(amount: number | string): string {
  const numeric =
    typeof amount === 'number' ? amount : Number.parseFloat(String(amount))
  if (!Number.isFinite(numeric)) return '-'

  const currency = useSystemConfigStore.getState().config?.currency
  if (currency?.quotaDisplayType === 'CUSTOM') {
    return formatVndFiat(numeric)
  }
  return formatLocalCurrencyAmount(numeric)
}

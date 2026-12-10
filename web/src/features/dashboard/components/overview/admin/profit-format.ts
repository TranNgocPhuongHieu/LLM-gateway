// Profit view formatting and parsing helpers. All money, counts, and
// price inputs use vi-VN formatting consistently regardless of UI language.

export function formatVnd(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '—'
  }
  const formatted = new Intl.NumberFormat('vi-VN', {
    maximumFractionDigits: 0,
  }).format(Math.round(value))
  return `${formatted} VND`
}

export function formatViNumber(
  value: number | null | undefined,
  maximumFractionDigits = 0
): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '—'
  }
  return new Intl.NumberFormat('vi-VN', {
    maximumFractionDigits,
  }).format(value)
}

export function formatVndCompact(value: number): string {
  if (!Number.isFinite(value)) return '—'
  return new Intl.NumberFormat('vi-VN', {
    notation: 'compact',
    maximumFractionDigits: 1,
  })
    .format(value)
    .replace(/\s*T$/, ' tỷ')
    .replace(/\u00a0/g, ' ')
}

export function formatProfitMargin(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '—'
  }
  const formatted = new Intl.NumberFormat('vi-VN', {
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  }).format(value)
  return `${formatted}%`
}

// Parse numbers formatted in vi-VN ("3.857", "1.250,5", "1000").
// Rejects malformed grouping such as "1.50" so missing digits are caught.
export function parseViNumber(raw: string): number | null {
  const cleaned = raw
    .replace(/\s*(?:₫|đ|vnd)$/iu, '')
    .trim()
    .replace(/\s+/g, '')
  if (!cleaned) return null
  if (!/^[\d.,]+$/.test(cleaned)) return null

  const parts = cleaned.split(',')
  if (parts.length > 2) return null

  const [integerPart, decimalPart] = parts
  if (!integerPart) return null

  if (integerPart.includes('.')) {
    if (!/^\d{1,3}(?:\.\d{3})+$/.test(integerPart)) {
      return null
    }
  } else if (!/^\d+$/.test(integerPart)) {
    return null
  }

  if (decimalPart !== undefined && !/^\d+$/.test(decimalPart)) {
    return null
  }

  const normalized =
    decimalPart !== undefined
      ? `${integerPart.replaceAll('.', '')}.${decimalPart}`
      : integerPart.replaceAll('.', '')

  const numeric = Number(normalized)
  return Number.isFinite(numeric) ? numeric : null
}

// Formats YYYY-MM-DD as DD/MM/YYYY.
export function formatEffectiveDate(isoDate: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate)
  if (!match) return isoDate
  return `${match[3]}/${match[2]}/${match[1]}`
}

// Formats YYYY-MM-DD as DD/MM for chart axes and tooltips.
export function formatShortDay(isoDate: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate)
  if (!match) return isoDate
  return `${match[3]}/${match[2]}`
}

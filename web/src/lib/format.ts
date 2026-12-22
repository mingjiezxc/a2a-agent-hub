/** Timestamp, number and duration formatting shared by every page. */

const dateTimeFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
})

const dateFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
})

const numberFormatter = new Intl.NumberFormat('zh-CN')

const compactFormatter = new Intl.NumberFormat('zh-CN', {
  notation: 'compact',
  maximumFractionDigits: 1,
})

export type TimestampValue = string | number | Date | null | undefined

export function parseTimestamp(value: TimestampValue): Date | null {
  if (value === null || value === undefined || value === '') return null
  const date = value instanceof Date ? value : new Date(value)
  return Number.isNaN(date.getTime()) ? null : date
}

export function formatDateTime(
  value: TimestampValue,
  options: { seconds?: boolean; dateOnly?: boolean } = {},
): string {
  const date = parseTimestamp(value)
  if (!date) return '—'
  if (options.dateOnly) return dateFormatter.format(date)
  if (!options.seconds) return dateTimeFormatter.format(date)
  return `${dateTimeFormatter.format(date)}:${String(date.getSeconds()).padStart(2, '0')}`
}

export function formatDate(value: TimestampValue): string {
  return formatDateTime(value, { dateOnly: true })
}

export function formatRelativeTime(value: TimestampValue): string {
  const date = parseTimestamp(value)
  if (!date) return '—'
  const diffMs = Date.now() - date.getTime()
  if (diffMs < 0) return formatDateTime(value)
  const seconds = Math.round(diffMs / 1000)
  if (seconds < 45) return '刚刚'
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes} 分钟前`
  const hours = Math.round(minutes / 60)
  if (hours < 24) return `${hours} 小时前`
  const days = Math.round(hours / 24)
  if (days < 7) return `${days} 天前`
  return formatDateTime(value)
}

export function formatNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '—'
  return numberFormatter.format(value)
}

export function formatCompactNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '—'
  return compactFormatter.format(value)
}

export function formatPercent(value: number | null | undefined, fractionDigits = 0): string {
  if (value === null || value === undefined || Number.isNaN(value)) return '—'
  return `${value.toFixed(fractionDigits)}%`
}

export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || Number.isNaN(ms) || ms < 0) return '—'
  if (ms < 1000) return `${Math.round(ms)} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`
  return `${(ms / 60_000).toFixed(1)} min`
}

export function formatCoverage(reported: number, total: number): string {
  if (!total) return '—'
  return formatPercent((reported / total) * 100, 0)
}

const pad = (value: number) => String(value).padStart(2, '0')

/** `YYYY-MM-DD` in the browser's local time zone, suitable for `<input type="date">`. */
export function toDateInputValue(date: Date = new Date()): string {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
}

/** ISO instant at the start of the local day for a `YYYY-MM-DD` value. */
export function startOfDayISO(value: string): string | undefined {
  if (!value) return undefined
  const date = new Date(`${value}T00:00:00`)
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString()
}

/** ISO instant at the end of the local day for a `YYYY-MM-DD` value. */
export function endOfDayISO(value: string): string | undefined {
  if (!value) return undefined
  const date = new Date(`${value}T23:59:59.999`)
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString()
}

export type TimeRangePreset = '24h' | '7d' | '30d' | 'all' | 'custom'

export function rangeForPreset(preset: Exclude<TimeRangePreset, 'custom'>): {
  from?: string
  to?: string
} {
  if (preset === 'all') return {}
  const now = new Date()
  const hours = preset === '24h' ? 24 : preset === '7d' ? 24 * 7 : 24 * 30
  return {
    from: new Date(now.getTime() - hours * 60 * 60 * 1000).toISOString(),
    to: now.toISOString(),
  }
}

export function truncateMiddle(value: string, head = 8, tail = 6): string {
  if (!value) return '—'
  if (value.length <= head + tail + 1) return value
  return `${value.slice(0, head)}…${value.slice(-tail)}`
}

/** Byte count with B/KB/MB/GB units (binary) and one decimal. */
export function formatBytes(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value) || value < 0) return '—'
  if (value < 1024) return `${Math.floor(value)} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let size = value / 1024
  let index = 0
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024
    index += 1
  }
  return `${size.toFixed(size >= 100 ? 0 : 1)} ${units[index]}`
}

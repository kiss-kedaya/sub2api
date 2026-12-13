import type { UiBadgeColor } from '@/utils/subsiteFormat'

export const ALLOWED_QR_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/jpg',
  'image/webp',
  'image/gif',
])

export const USDT_NETWORK_KEYS = ['trc20', 'erc20', 'bep20', 'polygon', 'solana'] as const
export type WithdrawalUsdtNetworkKey = (typeof USDT_NETWORK_KEYS)[number]

export const WITHDRAWAL_STATUS_KEYS = [
  'pending',
  'approved',
  'paid',
  'rejected',
  'cancelled',
] as const
export type WithdrawalStatusKey = (typeof WITHDRAWAL_STATUS_KEYS)[number]

export function withdrawalStatusColor(status: string): UiBadgeColor {
  switch (status) {
    case 'pending':
      return 'warning'
    case 'approved':
      return 'info'
    case 'paid':
      return 'success'
    case 'rejected':
      return 'error'
    case 'cancelled':
    default:
      return 'neutral'
  }
}

export function withdrawalNetworkLabel(
  t: (key: string) => string,
  i18nPrefix: string,
  network: string | null | undefined,
  emptyFallback = '—',
): string {
  const key = (network || '').trim().toLowerCase()
  if (!key) return emptyFallback
  if ((USDT_NETWORK_KEYS as readonly string[]).includes(key)) {
    return t(`${i18nPrefix}.${key}`)
  }
  return key.toUpperCase()
}

export function shortenPayoutAddress(raw: string, head = 8, tail = 6, minDelta = 3): string {
  const text = (raw || '').trim()
  if (text.length <= head + tail + minDelta) return text
  return `${text.slice(0, head)}…${text.slice(-tail)}`
}

export function formatPayoutFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

export function extensionForMime(mime?: string): string {
  const lower = (mime || '').toLowerCase()
  if (lower.includes('jpeg') || lower.includes('jpg')) return 'jpg'
  if (lower.includes('webp')) return 'webp'
  if (lower.includes('gif')) return 'gif'
  return 'png'
}

export function isSupportedImageBlob(blob: unknown): blob is Blob {
  if (!(blob instanceof Blob) || blob.size <= 0) return false
  const mime = (blob.type || '').trim().toLowerCase()
  if (!mime) return true
  if (mime === 'image/svg+xml') return false
  return ALLOWED_QR_MIMES.has(mime)
}

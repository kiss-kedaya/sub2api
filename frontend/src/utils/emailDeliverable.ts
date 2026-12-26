/**
 * Client-side pre-check for whether an account email is a real deliverable address
 * (excluding internal OAuth synthetic connect emails like @*-connect.invalid).
 * The backend remains the authoritative enforcement point.
 */
export function isDeliverableAccountEmail(raw?: string | null): boolean {
  const email = (raw ?? '').trim().toLowerCase()
  if (!email || email.length > 255) return false
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) return false
  const domain = email.slice(email.lastIndexOf('@') + 1)
  if (!domain || domain.endsWith('.invalid') || domain.endsWith('.local') || domain === 'localhost') {
    return false
  }
  return true
}

export function maskEmailDisplay(raw?: string | null): string {
  const email = (raw ?? '').trim()
  const atIdx = email.indexOf('@')
  if (atIdx < 1) return email || '***'
  const local = email.slice(0, atIdx)
  const domain = email.slice(atIdx)
  if (local.length <= 2) return `${local[0]}***${domain}`
  return `${local[0]}***${local[local.length - 1]}${domain}`
}

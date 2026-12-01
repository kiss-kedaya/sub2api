import { apiClient } from './client'
import type { VendorStatusSnapshot } from './vendorStatusCatalog'

export * from './vendorStatusCatalog'

export async function getVendorStatus(options?: {
  refresh?: boolean
  signal?: AbortSignal
}): Promise<VendorStatusSnapshot> {
  const { data } = await apiClient.get<VendorStatusSnapshot>('/vendor-status', {
    params: options?.refresh ? { refresh: '1' } : undefined,
    signal: options?.signal,
  })
  return data
}

import type { Component } from 'vue'

export async function loadUnifiedWalletBanner(): Promise<{ default: Component }> {
  return import('./AffiliateSubsiteOwnerBanner.vue')
}

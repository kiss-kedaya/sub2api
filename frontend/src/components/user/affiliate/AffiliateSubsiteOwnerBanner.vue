<template>
  <section
    class="surface-card space-y-4 border-primary/25 bg-primary/[0.03] p-5 dark:border-primary/30 dark:bg-primary/[0.06] sm:p-6"
    data-testid="affiliate-unified-owner-banner"
  >
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
      <div class="flex min-w-0 items-start gap-3">
        <div class="icon-orb-primary mt-0.5 flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
          <UIcon name="i-lucide-layers" class="size-5" />
        </div>
        <div class="min-w-0 space-y-1">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('partnerAffiliateBanner.title') }}
          </h2>
          <p class="text-xs leading-5 text-muted sm:text-sm">
            {{ t('partnerAffiliateBanner.description') }}
          </p>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-2 sm:flex sm:shrink-0 sm:flex-wrap sm:items-center">
        <UButton
          color="primary"
          icon="i-lucide-banknote-arrow-up"
          class="min-h-11 justify-center sm:min-h-0"
          :label="t('partnerAffiliateBanner.goWithdrawals')"
          data-testid="unified-banner-go-withdrawals"
          @click="goToSubsiteFinance('withdrawals')"
        />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-book-open-text"
          class="min-h-11 justify-center sm:min-h-0"
          :label="t('partnerAffiliateBanner.viewLedger')"
          data-testid="unified-banner-view-ledger"
          @click="goToSubsiteFinance('ledger')"
        />
      </div>
    </div>

    <div
      v-if="summary"
      class="flex flex-wrap items-center gap-2 border-t border-default/70 pt-3.5"
      data-testid="unified-banner-balance-pills"
    >
      <div class="inline-flex items-center gap-1.5 rounded-xl border border-success/25 bg-success/[0.06] px-3 py-1.5 text-xs">
        <span class="text-muted">{{ t('partnerAffiliateBanner.availableLabel') }}</span>
        <span class="font-semibold tabular-nums text-success">
          {{ formatCurrency(summary.available_commission) }}
        </span>
      </div>
      <div class="inline-flex items-center gap-1.5 rounded-xl border border-default bg-default px-3 py-1.5 text-xs">
        <span class="text-muted">{{ t('partnerAffiliateBanner.frozenLabel') }}</span>
        <span class="font-semibold tabular-nums text-default">
          {{ formatCurrency(summary.frozen_commission) }}
        </span>
      </div>
      <div class="inline-flex items-center gap-1.5 rounded-xl border border-default bg-default px-3 py-1.5 text-xs">
        <span class="text-muted">{{ t('partnerAffiliateBanner.pendingLabel') }}</span>
        <span class="font-semibold tabular-nums text-warning">
          {{ formatCurrency(summary.pending_withdrawal) }}
        </span>
      </div>
      <div
        v-if="summary.debt_balance > 0"
        class="inline-flex items-center gap-1.5 rounded-xl border border-error/30 bg-error/10 px-3 py-1.5 text-xs"
        data-testid="unified-banner-debt-pill"
      >
        <UIcon name="i-lucide-alert-triangle" class="size-3.5 shrink-0 text-error" aria-hidden="true" />
        <span class="text-error">{{ t('partnerAffiliateBanner.debtLabel') }}</span>
        <span class="font-semibold tabular-nums text-error">
          {{ formatCurrency(summary.debt_balance) }}
        </span>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { UserAffiliateUnifiedWalletSummary } from '@/types'
import { formatCurrency } from '@/utils/format'

defineProps<{
  summary?: UserAffiliateUnifiedWalletSummary | null
}>()

const { t } = useI18n()
let router: ReturnType<typeof useRouter> | null = null
try {
  router = useRouter()
} catch {
  router = null
}

function goToSubsiteFinance(subtab: 'withdrawals' | 'ledger') {
  const target = { path: '/subsite-admin', query: { tab: 'finance', subtab } }
  if (router && typeof router.push === 'function') {
    void router.push(target)
  } else if (typeof window !== 'undefined') {
    window.location.assign(`/subsite-admin?tab=finance&subtab=${subtab}`)
  }
}
</script>

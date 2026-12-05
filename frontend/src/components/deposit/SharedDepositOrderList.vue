<template>
  <section class="shared-order-list mt-5 rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-5" data-testid="shared-order-list">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default pb-3">
      <div>
        <h3 class="text-sm font-semibold text-highlighted">{{ t('deposit.shared.recentOrdersTitle') }}</h3>
        <p class="mt-0.5 text-xs text-muted">{{ t('deposit.shared.recentOrdersHint') }}</p>
      </div>
      <UButton color="neutral" variant="outline" size="sm" icon="i-lucide-refresh-ccw" data-testid="shared-orders-list-refresh" :loading="loading" :disabled="loading" @click="emit('refresh')">
        {{ t('common.refresh') }}
      </UButton>
    </div>

    <div v-if="loading && !orders.length" class="space-y-2.5 pt-3">
      <div v-for="i in 2" :key="i" class="h-16 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
    </div>
    <div v-else-if="!orders.length" class="flex flex-col items-center gap-2 py-8 text-center" data-testid="shared-order-list-empty">
      <UIcon name="i-lucide-receipt-text" class="size-7 text-dimmed" aria-hidden="true" />
      <p class="text-sm font-medium text-highlighted">{{ t('deposit.shared.noOrders') }}</p>
      <p class="text-xs text-muted">{{ t('deposit.shared.noOrdersHint') }}</p>
    </div>
    <ul v-else class="divide-y divide-default pt-1">
      <li v-for="order in orders" :key="order.id" class="py-3.5 first:pt-2.5 last:pb-1" :data-testid="`shared-order-row-${order.id}`">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0 flex-1 space-y-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-semibold text-highlighted">{{ sharedChainLabel(order.chain) }} · {{ order.token_symbol }}</span>
              <UBadge :color="sharedOrderStatusMeta(order.status).color" variant="subtle" size="xs">
                {{ t(sharedOrderStatusMeta(order.status).userLabelKey) }}
              </UBadge>
              <span v-if="order.status === 'confirming' && order.required_confirmations > 0" class="text-xs tabular-nums text-primary">
                {{ order.confirmations }}/{{ order.required_confirmations }}
              </span>
            </div>
            <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums text-muted">
              <span class="font-mono">{{ order.order_no }}</span>
              <span>{{ fmtCryptoTime(order.created_at) }}</span>
            </div>
          </div>
          <div class="flex flex-col items-end gap-1 text-right tabular-nums">
            <span class="text-sm font-bold text-highlighted">{{ order.payable_amount }} {{ order.token_symbol }}</span>
            <span class="text-xs" :class="order.status === 'paid' ? 'font-semibold text-success' : 'text-muted'">
              {{ order.status === 'paid' ? `+${order.expected_credit}` : `≈ ${order.expected_credit}` }} {{ t('deposit.balanceUnits') }}
            </span>
          </div>
        </div>

        <div v-if="order.tx_hash || order.status === 'pending' || order.status === 'confirming'" class="mt-2.5 flex flex-wrap items-center justify-between gap-2">
          <div v-if="order.tx_hash" class="inline-flex max-w-full items-center gap-1.5 rounded-lg border border-default bg-elevated/40 px-2.5 py-1 text-xs">
            <a v-if="explorerTxURL(order.chain, order.tx_hash)" :href="explorerTxURL(order.chain, order.tx_hash)" target="_blank" rel="noopener noreferrer" class="truncate font-mono text-primary hover:underline" :title="order.tx_hash">
              {{ shortHex(order.tx_hash, 10, 8) }}
            </a>
            <code v-else class="truncate font-mono text-muted" :title="order.tx_hash">{{ shortHex(order.tx_hash, 10, 8) }}</code>
            <UButton color="neutral" variant="ghost" size="xs" square class="justify-center" :icon="copiedKey === `tx-${order.id}` ? 'i-lucide-check' : 'i-lucide-copy'" :aria-label="t('deposit.copyTxHash')" @click="copy(`tx-${order.id}`, order.tx_hash)" />
          </div>
          <span v-else />
          <UButton
            v-if="(order.status === 'pending' || order.status === 'confirming') && activeOrderId !== order.id"
            color="primary"
            variant="soft"
            size="xs"
            icon="i-lucide-arrow-right"
            :data-testid="`shared-order-resume-${order.id}`"
            @click="emit('resume', order)"
          >
            {{ t('deposit.shared.continuePay') }}
          </UButton>
        </div>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { SharedDepositOrder } from '@/api/crypto'
import { explorerTxURL } from '@/utils/cryptoExplorer'
import { fmtCryptoTime, sharedChainLabel, sharedOrderStatusMeta, shortHex, useCopyFeedback } from '@/utils/cryptoSharedConfig'

defineProps<{
  orders: SharedDepositOrder[]
  loading?: boolean
  activeOrderId?: number | null
}>()

const emit = defineEmits<{ resume: [order: SharedDepositOrder]; refresh: [] }>()

const { t } = useI18n()
const { copiedKey, copy } = useCopyFeedback(1600)
</script>

<template>
  <PayoutWithdrawalsPanel
    ref="panelRef"
    :adapter="affiliatePayoutAdapter"
    storage-scope="affiliate"
    panel-test-id="affiliate-panel-withdrawals"
    form-id-prefix="affiliate"
    :show-header-summary="showHeaderSummary"
    :read-only="readOnly"
    :allow-cancel-when-read-only="allowCancelWhenReadOnly"
    :hide-payout-config="hidePayoutConfig"
    :debt-balance="debtBalance"
    :initial-summary="initialSummary"
    @overview-changed="emit('overview-changed')"
  />
</template>

<script setup lang="ts">
import { ref } from 'vue'
import PayoutWithdrawalsPanel from '@/components/payout/PayoutWithdrawalsPanel.vue'
import { affiliatePayoutAdapter } from '@/api/affiliatePayout'
import type { WithdrawalSummary } from '@/types/payout'

withDefaults(
  defineProps<{
    showHeaderSummary?: boolean
    readOnly?: boolean
    allowCancelWhenReadOnly?: boolean
    hidePayoutConfig?: boolean
    debtBalance?: number
    initialSummary?: Partial<WithdrawalSummary> | null
  }>(),
  {
    showHeaderSummary: false,
    readOnly: false,
    allowCancelWhenReadOnly: true,
    hidePayoutConfig: false,
    debtBalance: 0,
    initialSummary: null,
  },
)

const emit = defineEmits<{
  (e: 'overview-changed'): void
}>()

const panelRef = ref<InstanceType<typeof PayoutWithdrawalsPanel> | null>(null)

async function ensureLoaded(): Promise<void> {
  await panelRef.value?.ensureLoaded()
}

async function refresh(): Promise<void> {
  await panelRef.value?.refresh()
}

function openApplyModal(): void {
  panelRef.value?.openApplyModal()
}

defineExpose({
  ensureLoaded,
  refresh,
  openApplyModal,
})
</script>

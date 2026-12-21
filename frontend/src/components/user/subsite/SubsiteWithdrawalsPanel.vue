<template>
  <PayoutWithdrawalsPanel
    ref="panelRef"
    :adapter="subsitePayoutAdapter"
    storage-scope="subsite"
    panel-test-id="subsite-panel-withdrawals"
    form-id-prefix="subsite"
    :read-only="readOnly"
    :initial-summary="initialSummary"
    @overview-changed="emit('overview-changed')"
  />
</template>

<script lang="ts">
export { __resetUnresolvedWithdrawalStoreForTest } from '@/components/payout/PayoutWithdrawalsPanel.vue'
</script>

<script setup lang="ts">
import { computed, ref } from 'vue'
import PayoutWithdrawalsPanel from '@/components/payout/PayoutWithdrawalsPanel.vue'
import { subsiteAdminAPI, type SubsiteWallet } from '@/api/subsiteAdmin'
import type { PayoutWithdrawalAdapter, WithdrawalSummary } from '@/types/payout'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
    wallet?: SubsiteWallet | null
  }>(),
  {
    readOnly: false,
    wallet: null,
  },
)

const emit = defineEmits<{
  (e: 'overview-changed'): void
}>()

const panelRef = ref<InstanceType<typeof PayoutWithdrawalsPanel> | null>(null)

const initialSummary = computed<Partial<WithdrawalSummary> | null>(() => {
  if (!props.wallet) return null
  return {
    available_commission: Number(props.wallet.available_commission ?? 0),
    frozen_commission: Number(props.wallet.frozen_commission ?? 0),
    pending_withdrawal: Number(props.wallet.pending_withdrawal ?? 0),
    total_withdrawn: Number(props.wallet.total_withdrawn ?? 0),
    ...(props.wallet.paid_withdrawn != null ? { paid_withdrawn: Number(props.wallet.paid_withdrawn) } : {}),
    ...(props.wallet.clawback_deducted != null
      ? { clawback_deducted: Number(props.wallet.clawback_deducted) }
      : {}),
    debt_balance: Number(props.wallet.debt_balance ?? 0),
    pending_count: 0,
  }
})

const subsitePayoutAdapter: PayoutWithdrawalAdapter = {
  getPayoutAccount: () => subsiteAdminAPI.getSubsitePayoutAccount(),
  sendVerifyCode: () => subsiteAdminAPI.sendSubsitePayoutVerifyCode(),
  updatePayoutAccount: (payload) => subsiteAdminAPI.updateSubsitePayoutAccount(payload),
  uploadAlipayQR: (payload, signal) =>
    signal
      ? subsiteAdminAPI.uploadSubsitePayoutAlipayQR(payload, signal)
      : subsiteAdminAPI.uploadSubsitePayoutAlipayQR(payload),
  fetchPayoutAlipayQRBlob: (signal, expectedSha256) =>
    expectedSha256
      ? subsiteAdminAPI.fetchSubsitePayoutAlipayQRBlob(signal, expectedSha256)
      : subsiteAdminAPI.fetchSubsitePayoutAlipayQRBlob(signal),
  listWithdrawals: (params) => subsiteAdminAPI.listSubsiteWithdrawals(params),
  createWithdrawal: (payload) => subsiteAdminAPI.createSubsiteWithdrawal(payload),
  cancelWithdrawal: (id) => subsiteAdminAPI.cancelSubsiteWithdrawal(id),
  fetchWithdrawalAlipayQRBlob: (id, signal) => subsiteAdminAPI.fetchSubsiteWithdrawalAlipayQRBlob(id, signal),
  formatError: (error, fallback, translate) => extractSubsiteErrorMessage(error, fallback, translate),
  requireEmailCodeOnWithdrawWithout2FA: false,
}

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

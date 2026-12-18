<template>
  <PayoutMethodCell
    :scope="scope === 'admin' ? 'admin' : 'user'"
    :row="row"
    :copied-key="copiedKey"
    @copy-address="(addr, key) => emit('copy-address', addr, key)"
    @view-qr="emit('view-qr')"
  />
</template>

<script setup lang="ts">
import PayoutMethodCell, { type PayoutMethodRowLike } from '@/components/payout/PayoutMethodCell.vue'

export type WithdrawalPayoutRowLike = PayoutMethodRowLike

defineProps<{
  scope: 'admin' | 'subsite' | 'user'
  row: WithdrawalPayoutRowLike
  copiedKey: string
}>()

const emit = defineEmits<{
  (e: 'copy-address', address: string, feedbackKey: string): void
  (e: 'view-qr'): void
}>()
</script>

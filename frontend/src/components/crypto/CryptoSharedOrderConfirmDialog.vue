<template>
  <BaseDialog :show="show" :title="t('admin.crypto.sharedOrders.confirmTitle')" @close="emit('close')">
    <form v-if="order" id="shared-order-confirm-form" class="space-y-3 text-sm" autocomplete="off" @submit.prevent="submit">
      <div class="rounded-xl border border-default bg-elevated/40 p-3">
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs sm:text-sm">
          <template v-for="row in summaryRows" :key="row.key">
            <dt class="text-muted">{{ row.label }}</dt>
            <dd :class="row.cls" :data-testid="row.testId">
              {{ row.value }}
              <span v-if="row.sub" class="font-normal text-muted"> ({{ row.sub }})</span>
            </dd>
          </template>
        </dl>
      </div>

      <UAlert
        color="warning"
        variant="subtle"
        icon="i-kubai-triangle-alert"
        :description="t('admin.crypto.sharedOrders.confirmWarning')"
        data-testid="shared-confirm-warning"
      />

      <HintFormField
        :label="t('admin.crypto.sharedOrders.txHashLabel')"
        :hint="t('admin.crypto.sharedOrders.txHashHint')"
        :error="txHashError || false"
        required
      >
        <UInput
          v-model="txHash"
          data-testid="shared-confirm-tx-hash"
          placeholder="0x..."
          autocomplete="off"
          spellcheck="false"
          class="mt-1 w-full"
          :ui="{ base: 'font-mono text-xs' }"
        />
      </HintFormField>

      <div class="grid gap-3 sm:grid-cols-2">
        <HintFormField
          :label="t('admin.crypto.sharedOrders.logIndexLabel')"
          :hint="t('admin.crypto.sharedOrders.logIndexHint')"
          :error="logIndexError || false"
        >
          <UInput
            v-model="logIndexText"
            data-testid="shared-confirm-log-index"
            type="number"
            min="0"
            step="1"
            :placeholder="t('admin.crypto.sharedOrders.logIndexPlaceholder')"
            class="mt-1 w-full"
          />
        </HintFormField>

        <UFormField :label="t('admin.crypto.sharedOrders.noteLabel')">
          <UInput
            v-model="note"
            data-testid="shared-confirm-note"
            maxlength="200"
            :placeholder="t('admin.crypto.sharedOrders.notePlaceholder')"
            class="mt-1 w-full"
          />
        </UFormField>
      </div>
    </form>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" data-testid="shared-confirm-cancel" :disabled="submitting" @click="emit('close')">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          type="submit"
          form="shared-order-confirm-form"
          color="error"
          data-testid="shared-confirm-submit"
          :loading="submitting"
          :disabled="!canSubmit || submitting"
        >
          {{ t('admin.crypto.sharedOrders.confirmSubmit') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import type { AdminSharedOrder } from '@/api/admin/crypto'
import { TX_HASH_RE, sharedChainLabel } from '@/utils/cryptoSharedConfig'

const props = withDefaults(
  defineProps<{ show: boolean; order: AdminSharedOrder | null; submitting?: boolean }>(),
  { submitting: false }
)

const emit = defineEmits<{
  close: []
  confirm: [payload: { tx_hash: string; log_index: number | null; note: string }]
}>()

const { t } = useI18n()
const txHash = ref('')
const logIndexText = ref('')
const note = ref('')

watch([() => props.show, () => props.order?.id], ([open]) => {
  if (!open) return
  txHash.value = props.order?.tx_hash || ''
  logIndexText.value = props.order && props.order.log_index >= 0 ? String(props.order.log_index) : ''
  note.value = ''
})

const summaryRows = computed(() => {
  const o = props.order
  if (!o) return []
  return [
    { key: 'order_no', label: t('admin.crypto.sharedOrders.colOrderNo'), value: o.order_no, cls: 'font-mono font-medium text-highlighted break-all', testId: 'shared-confirm-order-no' },
    { key: 'user', label: t('admin.crypto.sharedOrders.colUser'), value: `#${o.user_id}${o.user_email ? ` · ${o.user_email}` : ''}`, cls: 'text-highlighted break-all' },
    { key: 'chain', label: t('admin.crypto.sharedOrders.colChainToken'), value: `${sharedChainLabel(o.chain)} · ${o.token_symbol}`, cls: 'text-highlighted' },
    { key: 'payable', label: t('admin.crypto.sharedOrders.payableExact'), value: `${o.payable_amount} ${o.token_symbol}`, sub: t('admin.crypto.sharedOrders.basePrefix', { amount: o.base_amount }), cls: 'font-semibold tabular-nums text-highlighted', testId: 'shared-confirm-payable' },
    { key: 'credit', label: t('admin.crypto.sharedOrders.expectedCredit'), value: o.expected_credit, cls: 'tabular-nums text-highlighted' },
    { key: 'addr', label: t('admin.crypto.sharedOrders.colReceiveAddress'), value: o.receive_address, cls: 'font-mono text-xs text-toned break-all' }
  ]
})

const txHashError = computed(() => {
  const trimmed = txHash.value.trim()
  return trimmed && !TX_HASH_RE.test(trimmed) ? t('admin.crypto.sharedOrders.txHashInvalid') : ''
})

const parsedLogIndex = computed<number | null>(() => {
  const raw = String(logIndexText.value ?? '').trim()
  if (!raw) return null
  const num = Number(raw)
  return Number.isInteger(num) && num >= 0 ? num : Number.NaN
})

const logIndexError = computed(() =>
  parsedLogIndex.value !== null && Number.isNaN(parsedLogIndex.value) ? t('admin.crypto.sharedOrders.logIndexInvalid') : ''
)

const canSubmit = computed(() => Boolean(props.order && TX_HASH_RE.test(txHash.value.trim()) && !logIndexError.value))

function submit() {
  if (!canSubmit.value) return
  emit('confirm', { tx_hash: txHash.value.trim(), log_index: parsedLogIndex.value, note: note.value.trim() })
}
</script>

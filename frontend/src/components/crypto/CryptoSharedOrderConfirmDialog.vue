<template>
  <BaseDialog
    :show="show"
    :title="t('admin.crypto.sharedOrders.confirmTitle')"
    @close="emit('close')"
  >
    <form
      v-if="order"
      id="shared-order-confirm-form"
      class="space-y-4 text-sm"
      autocomplete="off"
      @submit.prevent="submit"
    >
      <div class="rounded-xl border border-default bg-elevated/40 p-3.5">
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs sm:text-sm">
          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colOrderNo') }}</dt>
          <dd class="font-mono font-medium text-highlighted break-all" data-testid="shared-confirm-order-no">{{ order.order_no }}</dd>

          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colUser') }}</dt>
          <dd class="text-highlighted break-all">
            #{{ order.user_id }}<template v-if="order.user_email"> · {{ order.user_email }}</template>
          </dd>

          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colChainToken') }}</dt>
          <dd class="text-highlighted">{{ sharedChainLabel(order.chain) }} · {{ order.token_symbol }}</dd>

          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.payableExact') }}</dt>
          <dd class="font-semibold tabular-nums text-highlighted" data-testid="shared-confirm-payable">
            {{ order.payable_amount }} {{ order.token_symbol }}
            <span class="font-normal text-muted">({{ t('admin.crypto.sharedOrders.basePrefix', { amount: order.base_amount }) }})</span>
          </dd>

          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.expectedCredit') }}</dt>
          <dd class="tabular-nums text-highlighted">{{ order.expected_credit }}</dd>

          <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colReceiveAddress') }}</dt>
          <dd class="font-mono text-xs text-toned break-all">{{ order.receive_address }}</dd>
        </dl>
      </div>

      <UAlert
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :description="t('admin.crypto.sharedOrders.confirmWarning')"
        data-testid="shared-confirm-warning"
      />

      <UFormField
        :label="t('admin.crypto.sharedOrders.txHashLabel')"
        :description="t('admin.crypto.sharedOrders.txHashHint')"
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
      </UFormField>

      <div class="grid gap-3 sm:grid-cols-2">
        <UFormField
          :label="t('admin.crypto.sharedOrders.logIndexLabel')"
          :description="t('admin.crypto.sharedOrders.logIndexHint')"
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
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedOrders.noteLabel')"
          :description="t('admin.crypto.sharedOrders.noteHint')"
        >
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
        <UButton
          color="neutral"
          variant="subtle"
          data-testid="shared-confirm-cancel"
          :disabled="submitting"
          @click="emit('close')"
        >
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
import type { AdminSharedOrder } from '@/api/admin/crypto'
import { sharedChainLabel } from '@/utils/cryptoSharedConfig'

const TX_HASH_RE = /^0x[0-9a-fA-F]{64}$/

const props = withDefaults(
  defineProps<{
    show: boolean
    order: AdminSharedOrder | null
    submitting?: boolean
  }>(),
  {
    submitting: false
  }
)

const emit = defineEmits<{
  close: []
  confirm: [payload: { tx_hash: string; log_index: number | null; note: string }]
}>()

const { t } = useI18n()

const txHash = ref('')
const logIndexText = ref('')
const note = ref('')

watch(
  [() => props.show, () => props.order?.id],
  ([open]) => {
    if (open) {
      txHash.value = props.order?.tx_hash || ''
      logIndexText.value = props.order && props.order.log_index >= 0 ? String(props.order.log_index) : ''
      note.value = ''
    }
  }
)

const txHashError = computed(() => {
  const trimmed = txHash.value.trim()
  if (!trimmed) return ''
  return TX_HASH_RE.test(trimmed) ? '' : t('admin.crypto.sharedOrders.txHashInvalid')
})

const parsedLogIndex = computed<number | null>(() => {
  const raw = String(logIndexText.value ?? '').trim()
  if (!raw) return null
  const num = Number(raw)
  if (!Number.isInteger(num) || num < 0) return Number.NaN
  return num
})

const logIndexError = computed(() => {
  if (parsedLogIndex.value !== null && Number.isNaN(parsedLogIndex.value)) {
    return t('admin.crypto.sharedOrders.logIndexInvalid')
  }
  return ''
})

const canSubmit = computed(() => {
  const trimmed = txHash.value.trim()
  return Boolean(props.order && TX_HASH_RE.test(trimmed) && !logIndexError.value)
})

function submit() {
  if (!canSubmit.value) return
  emit('confirm', {
    tx_hash: txHash.value.trim(),
    log_index: parsedLogIndex.value,
    note: note.value.trim()
  })
}
</script>

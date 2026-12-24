<template>
  <h4 class="pt-2 text-sm font-semibold text-highlighted">
    {{ t('admin.accounts.formSections.scheduling') }}
  </h4>

  <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
    <UFormField :label="t('admin.accounts.concurrency')">
      <UInput
        ref="concurrencyInputEl"
        v-model.number="concurrency"
        data-testid="account-concurrency-input"
        type="number"
        min="1"
        required
        class="w-full"
      />
    </UFormField>
    <HintFormField
      :label="t('admin.accounts.loadFactor')"
      :hint="t('admin.accounts.loadFactorHint')"
    >
      <UInput
        ref="loadFactorInputEl"
        :model-value="loadFactor"
        data-testid="account-load-factor-input"
        type="number"
        min="1"
        :placeholder="String(concurrency || 1)"
        class="w-full"
        @update:model-value="handleLoadFactorUpdate"
      />
    </HintFormField>
    <HintFormField
      :label="t('admin.accounts.priority')"
      :hint="t('admin.accounts.priorityHint')"
    >
      <UInput
        v-model.number="priority"
        type="number"
        min="0"
        step="1"
        data-tour="account-form-priority"
        class="w-full"
      />
    </HintFormField>
    <div>
      <label class="mb-1.5 inline-flex items-center text-sm font-medium text-default">
        {{ t('admin.accounts.billingRateMultiplier') }}
        <HelpTooltip
          trigger="auto"
          :aria-label="t('admin.accounts.billingRateMultiplier')"
          width-class="w-72"
        >
          <span class="block">{{
            upstreamBillingRateSyncEnabled
              ? t('admin.accounts.upstreamBilling.syncRateManagedHint')
              : t('admin.accounts.billingRateMultiplierHint')
          }}</span>
          <span v-if="showRateSync" class="mt-1.5 block">{{
            t('admin.accounts.upstreamBilling.syncRateHint')
          }}</span>
        </HelpTooltip>
      </label>
      <UInput
        v-model="rateMultiplierInput"
        type="text"
        inputmode="decimal"
        :data-testid="rateMultiplierTestId"
        :disabled="rateMultiplierDisabled"
        class="w-full disabled:cursor-not-allowed disabled:opacity-60"
      />
      <p
        v-if="rateMultiplierError"
        class="mt-1 text-xs text-error"
        :data-testid="rateMultiplierErrorTestId"
      >
        {{ rateMultiplierError }}
      </p>
      <div v-if="showRateSync" class="mt-3 flex items-center justify-between gap-3">
        <div class="min-w-0">
          <p class="text-xs font-medium text-toned">
            {{ t('admin.accounts.upstreamBilling.syncRate') }}
          </p>
        </div>
        <Toggle
          :model-value="upstreamBillingRateSyncEnabled"
          :data-testid="rateSyncTestId"
          :aria-label="t('admin.accounts.upstreamBilling.syncRate')"
          @update:model-value="emit('update:upstreamBillingRateSyncEnabled', $event)"
        />
      </div>
    </div>
  </div>

  <div class="pt-2">
    <label class="mb-1.5 inline-flex items-center text-sm font-medium text-default">
      {{ t('admin.accounts.expiresAt') }}
      <HelpTooltip trigger="auto" :aria-label="t('admin.accounts.expiresAt')" width-class="w-72">
        <span class="block">{{ t('admin.accounts.expiresAtHint') }}</span>
        <span class="mt-1 block">{{
          t('admin.accounts.expiresAtTimezoneHint', { timezone: browserTimeZone })
        }}</span>
      </HelpTooltip>
    </label>
    <UInput v-model="expiresAtInput" type="datetime-local" class="w-full" />
    <div class="mt-2 flex gap-2">
      <UButton
        color="neutral"
        variant="outline"
        size="sm"
        type="button"
        @click="emit('set-expiry', getAccountExpiryTimestamp(1))"
      >
        {{ t('payment.oneMonth') }}
      </UButton>
      <UButton
        color="neutral"
        variant="outline"
        size="sm"
        type="button"
        @click="emit('set-expiry', getAccountExpiryTimestamp(12))"
      >
        {{ t('payment.oneYear') }}
      </UButton>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Toggle from '@/components/common/Toggle.vue'
import type { ConcurrencyInputLike } from '@/components/account/accountConcurrency'
import { applyAccountLoadFactorInputUpdate } from '@/components/account/accountLoadFactor'
import { getAccountExpiryTimestamp } from '@/components/account/accountExpiry'

const props = defineProps<{
  mode: 'create' | 'edit'
  showRateSync: boolean
  rateMultiplierDisabled: boolean
  rateMultiplierError: string
  upstreamBillingRateSyncEnabled: boolean
  browserTimeZone: string
}>()

const concurrency = defineModel<number>('concurrency', { required: true })
const loadFactor = defineModel<number | null>('loadFactor', { required: true })
const priority = defineModel<number>('priority', { required: true })
const rateMultiplierInput = defineModel<string>('rateMultiplierInput', { required: true })
const expiresAtInput = defineModel<string>('expiresAtInput', { required: true })

const emit = defineEmits<{
  'update:upstreamBillingRateSyncEnabled': [value: boolean]
  'set-expiry': [timestamp: number]
}>()

const { t } = useI18n()

const concurrencyInputEl = ref<ConcurrencyInputLike>(null)
const loadFactorInputEl = ref<ConcurrencyInputLike>(null)

function handleLoadFactorUpdate(value: unknown) {
  loadFactor.value = applyAccountLoadFactorInputUpdate(value, loadFactorInputEl.value)
}

const rateMultiplierTestId = computed(() =>
  props.mode === 'create' ? 'create-account-rate-multiplier' : 'account-rate-multiplier'
)
const rateMultiplierErrorTestId = computed(() =>
  props.mode === 'create'
    ? 'create-account-rate-multiplier-error'
    : 'account-rate-multiplier-error'
)
const rateSyncTestId = computed(() =>
  props.mode === 'create' ? 'create-upstream-billing-rate-sync' : 'upstream-billing-rate-sync'
)

defineExpose({
  getConcurrencyInputEl: () => concurrencyInputEl.value
})
</script>

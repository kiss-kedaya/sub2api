<template>
  <BaseDialog
    :show="show"
    :title="t('invoice.applyModal.title')"
    width="wide"
    @close="handleClose"
  >
    <div class="space-y-3.5 pb-1">
      <!-- Selected Orders Summary Strip -->
      <div class="rounded-xl border border-default bg-elevated/60 p-3.5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-2">
            <UIcon name="i-kubai-receipt" class="size-4 text-primary" />
            <span class="text-sm font-semibold text-highlighted">
              {{ t('invoice.applyModal.selectedSummary', { count: totalSelectedCount }) }}
            </span>
          </div>
          <div class="flex flex-wrap items-center justify-end gap-1.5 text-right">
            <span class="text-xs text-muted">{{ t('invoice.applyModal.mergedAmount') }}</span>
            <span class="text-lg font-semibold tabular-nums text-highlighted" data-testid="invoice-merged-amount">
              ¥{{ mergedAmountCNY.toFixed(2) }}
            </span>
            <UBadge
              v-if="isFeeIncluded"
              color="primary"
              variant="subtle"
              size="xs"
              data-testid="invoice-modal-include-fee-badge"
              class="rounded-full dark:bg-blue-500/15 dark:text-blue-300"
            >
              {{ t('invoice.includesFeeTag') }}
            </UBadge>
          </div>
        </div>
        <div class="mt-2.5 flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
          <span
            v-for="ord in orders"
            :key="`order-${ord.id}`"
            class="inline-flex items-center gap-1.5 rounded-lg border border-default bg-default px-2.5 py-1 text-xs tabular-nums text-default"
          >
            <span class="font-mono text-muted">#{{ ord.id }}</span>
            <span class="font-medium text-highlighted">¥{{ Number(ord.pay_amount || 0).toFixed(2) }}</span>
          </span>
          <span
            v-for="rdm in redeemItems"
            :key="`redeem-${rdm.id}`"
            class="inline-flex items-center gap-1.5 rounded-lg border border-default bg-default px-2.5 py-1 text-xs tabular-nums text-default"
          >
            <span class="font-mono text-muted">{{ rdm.code || `#${rdm.id}` }}</span>
            <span class="text-muted">{{ t(`invoice.redeemTypes.${rdm.type}`, rdm.type) }}</span>
            <span class="font-medium text-highlighted">¥{{ Number(rdm.invoice_amount_cny || 0).toFixed(2) }}</span>
          </span>
        </div>
      </div>

      <!-- Loading / Error Options Banner -->
      <div
        v-if="optionsError"
        class="rounded-xl border border-error/30 bg-error/5 px-4 py-3 text-sm text-error"
      >
        {{ optionsError }}
      </div>

      <!-- Invoice Details Form -->
      <div v-else class="space-y-3">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('invoice.fields.category')" required>
            <Select
              v-model="form.category"
              :options="categoryOptions"
              class="w-full"
            />
          </UFormField>
          <UFormField :label="t('invoice.fields.seller')" required>
            <Select
              v-model="form.seller"
              :options="sellerOptions"
              class="w-full"
            />
          </UFormField>
          <UFormField :label="t('invoice.fields.taxRate')" required>
            <Select
              v-model="form.tax_rate"
              :options="taxRateOptions"
              :disabled="optionsLoading || taxRateOptions.length === 0"
              class="w-full"
            />
          </UFormField>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('invoice.fields.buyerName')" required>
            <UInput
              v-model="form.buyer_name"
              class="w-full"
              :ui="{ base: 'h-10 rounded-xl' }"
              :maxlength="200"
              :placeholder="t('invoice.placeholders.buyerName')"
            />
          </UFormField>
          <HintFormField
            :label="t('invoice.fields.buyerTaxId')"
            :required="form.category === 'special'"
            :hint="form.category === 'special' ? t('invoice.hints.taxIdSpecialRequired') : t('invoice.hints.taxIdNormalOptional')"
          >
            <UInput
              v-model="form.buyer_tax_id"
              class="w-full font-mono uppercase"
              :ui="{ base: 'h-10 rounded-xl' }"
              :maxlength="64"
              :placeholder="t('invoice.placeholders.buyerTaxId')"
            />
          </HintFormField>
        </div>

        <UFormField :label="t('invoice.fields.itemName')" required>
          <UInput
            v-model="form.item_name"
            class="w-full"
            :ui="{ base: 'h-10 rounded-xl' }"
            :maxlength="200"
            :placeholder="options?.default_item || t('invoice.placeholders.itemName')"
          />
        </UFormField>

        <!-- Collapsible Optional Fields -->
        <div class="rounded-xl border border-default/80 bg-default">
          <button
            type="button"
            class="flex w-full items-center justify-between px-3.5 py-2 text-left text-xs font-medium text-muted transition hover:text-highlighted"
            @click="showOptionalFields = !showOptionalFields"
          >
            <span>{{ t('invoice.applyModal.optionalFieldsToggle') }}</span>
            <UIcon
              :name="showOptionalFields ? 'i-kubai-chevron-up' : 'i-kubai-chevron-down'"
              class="size-4"
            />
          </button>
          <div v-if="showOptionalFields" class="grid grid-cols-1 gap-3 border-t border-default/80 p-3.5 sm:grid-cols-2">
            <UFormField :label="t('invoice.fields.specification')">
              <UInput v-model="form.specification" class="w-full" :ui="{ base: 'h-10 rounded-xl' }" :maxlength="200" :placeholder="t('invoice.placeholders.specification')" />
            </UFormField>
            <UFormField :label="t('invoice.fields.unit')">
              <UInput v-model="form.unit" class="w-full" :ui="{ base: 'h-10 rounded-xl' }" :maxlength="64" :placeholder="t('invoice.placeholders.unit')" />
            </UFormField>
            <UFormField :label="t('invoice.fields.remark')" class="sm:col-span-2">
              <UTextarea v-model="form.remark" :rows="2" :maxlength="500" class="w-full" :ui="{ base: 'rounded-xl' }" :placeholder="t('invoice.placeholders.remark')" />
            </UFormField>
          </div>
        </div>

        <!-- Live Server Fee Breakdown Card -->
        <div class="rounded-xl border border-primary/25 bg-primary/[0.04] p-3.5 dark:bg-primary/[0.08]">
          <div class="flex items-center justify-between gap-2">
            <span class="inline-flex items-center text-sm font-semibold text-highlighted">
              <span>{{ t('invoice.applyModal.feeCardTitle') }}</span>
              <HelpTooltip trigger="auto" width-class="w-72" :content="t('invoice.applyModal.reviewAndRefundNotice')" :aria-label="t('invoice.applyModal.feeCardTitle')" />
            </span>
            <span v-if="previewLoading" class="inline-flex items-center gap-1.5 text-xs text-muted">
              <UIcon name="i-kubai-loader-circle" class="size-3.5 animate-spin" />
              {{ t('common.loading') }}
            </span>
            <span v-else-if="options?.processing_days" class="text-xs text-muted">
              {{ t('invoice.applyModal.processingDays', { days: options.processing_days }) }}
            </span>
          </div>

          <div v-if="previewError" class="mt-2.5 rounded-lg border border-error/30 bg-error/10 px-3 py-2 text-xs text-error">
            {{ previewError }}
          </div>

          <div
            v-if="!previewError && showIncludeFeeOption"
            class="mt-2.5 rounded-lg border border-default/80 bg-default/80 px-3 py-2.5 dark:border-default/60 dark:bg-default/40"
          >
            <UCheckbox
              v-model="form.include_fee"
              data-testid="invoice-include-fee-checkbox"
              :disabled="submitting"
              :label="t('invoice.applyModal.includeFeeLabel')"
              :description="includeFeeDescription"
              :ui="{ label: 'text-sm font-medium text-highlighted', description: 'text-xs text-muted tabular-nums' }"
            />
          </div>

          <div v-if="!previewError && preview" class="mt-2.5 space-y-1.5 text-sm">
            <div data-testid="invoice-amount-preview-row" class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-muted">{{ t('invoice.applyModal.invoiceAmountPreview') }}</span>
              <span class="font-semibold tabular-nums text-highlighted">
                <template v-if="isFeeIncluded">
                  <span class="text-muted">¥{{ baseAmountCNY.toFixed(2) }}</span>
                  <span class="mx-1 text-muted">→</span>
                  <span class="text-primary dark:text-blue-300">¥{{ preview.invoice_amount_cny.toFixed(2) }}</span>
                </template>
                <template v-else>
                  ¥{{ preview.invoice_amount_cny.toFixed(2) }}
                </template>
              </span>
            </div>
            <div data-testid="invoice-fee-rate-row" class="flex items-center justify-between gap-2">
              <span class="text-muted">{{ t('invoice.applyModal.feeRateFormula') }}</span>
              <strong class="tabular-nums text-highlighted">{{ preview.user_fee_rate }}%</strong>
            </div>
            <div class="flex items-center justify-between gap-2">
              <span class="text-muted">{{ t('invoice.applyModal.feeCNY') }}</span>
              <span class="tabular-nums text-highlighted">¥{{ preview.fee_amount_cny.toFixed(2) }}</span>
            </div>
            <div class="flex items-center justify-between gap-2">
              <span class="text-muted">{{ t('invoice.applyModal.conversionMode') }}</span>
              <span class="text-xs tabular-nums text-muted">
                {{ preview.used_override_rate ? t('invoice.applyModal.conversionFixed') : t('invoice.applyModal.conversionOrderRatio') }}
                (1 CNY = ${{ preview.cny_to_balance_rate.toFixed(4) }})
              </span>
            </div>
            <div class="my-1.5 border-t border-default/70" />
            <div class="flex items-center justify-between gap-2">
              <span class="font-medium text-highlighted">{{ t('invoice.applyModal.balanceDeduction') }}</span>
              <span class="text-base font-bold tabular-nums text-primary dark:text-blue-300">
                -${{ formatBalance(preview.fee_balance_amount) }}
              </span>
            </div>
            <div class="flex items-center justify-between gap-2 text-xs">
              <span class="text-muted">{{ t('invoice.applyModal.availableBalance') }}</span>
              <span class="tabular-nums" :class="preview.sufficient_balance ? 'text-muted' : 'font-semibold text-error'">
                ${{ formatBalance(preview.available_balance) }}
                <template v-if="preview.sufficient_balance">
                  → ${{ formatBalance(Math.max(0, preview.remaining_balance)) }}
                </template>
              </span>
            </div>

            <div
              v-if="!preview.sufficient_balance"
              class="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-error/30 bg-error/10 px-3 py-2 text-xs text-error"
            >
              <span>{{ t('invoice.applyModal.insufficientBalanceHint') }}</span>
              <UButton size="xs" color="primary" variant="soft" class="dark:bg-blue-500/15 dark:text-blue-300" @click="goRecharge">
                {{ t('payment.result.backToRecharge') }}
              </UButton>
            </div>
          </div>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-3">
        <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" :disabled="submitting" @click="handleClose">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          color="primary"
          icon="i-kubai-file-check"
          class="h-10 rounded-xl px-4"
          :loading="submitting"
          :disabled="!canSubmit"
          @click="handleSubmit"
        >
          {{ submitting ? t('common.processing') : t('invoice.applyModal.submitBtn') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useAppStore } from '@/stores'
import { invoiceAPI } from '@/api/invoice'
import type { RedeemHistoryItem } from '@/api/redeem'
import { extractI18nErrorMessage } from '@/utils/apiError'
import type { PaymentOrder } from '@/types/payment'
import type {
  InvoiceCategory,
  InvoicePreviewRequest,
  InvoicePreviewResponse,
  InvoiceRequest,
  InvoiceSeller,
  UserInvoiceOptionsResponse,
} from '@/types/invoice'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'

const props = withDefaults(
  defineProps<{
    show: boolean
    orders?: PaymentOrder[]
    redeemItems?: RedeemHistoryItem[]
  }>(),
  {
    orders: () => [],
    redeemItems: () => [],
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'submitted', invoice: InvoiceRequest): void
}>()

const { t } = useI18n()
const router = useRouter()
const appStore = useAppStore()

const options = ref<UserInvoiceOptionsResponse | null>(null)
const optionsLoading = ref(false)
const optionsError = ref('')
const preview = ref<InvoicePreviewResponse | null>(null)
const previewLoading = ref(false)
const previewError = ref('')
const submitting = ref(false)
const showOptionalFields = ref(false)
const idempotencyKey = ref('')
const lastFeeSnapshot = ref<{
  feeCNY: number
  feeBalance: number
  baseCNY: number
  userRate: number
  convRate: number
} | null>(null)

const form = reactive<{
  category: InvoiceCategory
  seller: InvoiceSeller
  tax_rate: string
  buyer_name: string
  buyer_tax_id: string
  item_name: string
  specification: string
  unit: string
  remark: string
  include_fee: boolean
}>({
  category: 'normal',
  seller: 'default',
  tax_rate: 'EXEMPT',
  buyer_name: '',
  buyer_tax_id: '',
  item_name: '',
  specification: '',
  unit: '',
  remark: '',
  include_fee: false,
})

const totalSelectedCount = computed(() => props.orders.length + props.redeemItems.length)

const baseAmountCNY = computed(() => {
  if (preview.value && typeof preview.value.base_amount_cny === 'number' && preview.value.base_amount_cny > 0) {
    return Number(preview.value.base_amount_cny)
  }
  const orderSum = props.orders.reduce((sum, item) => sum + Number(item.pay_amount || 0), 0)
  const redeemSum = props.redeemItems.reduce((sum, item) => sum + Number(item.invoice_amount_cny || 0), 0)
  return orderSum + redeemSum
})

const mergedAmountCNY = computed(() => {
  if (preview.value) {
    return Number(preview.value.invoice_amount_cny || 0)
  }
  return baseAmountCNY.value
})

const showIncludeFeeOption = computed(() => {
  if (preview.value) {
    return Number(preview.value.fee_amount_cny || 0) > 0
  }
  return Boolean(lastFeeSnapshot.value && lastFeeSnapshot.value.feeCNY > 0)
})

const isFeeIncluded = computed(() => {
  if (!preview.value || Number(preview.value.fee_amount_cny || 0) <= 0) return false
  if (typeof preview.value.include_fee === 'boolean') {
    return preview.value.include_fee
  }
  return form.include_fee && Number(preview.value.invoice_amount_cny || 0) > baseAmountCNY.value + 0.005
})

const includeFeeDescription = computed(() => {
  const baseCNY = preview.value ? baseAmountCNY.value : Number(lastFeeSnapshot.value?.baseCNY || baseAmountCNY.value)
  let feeCNY = preview.value ? Number(preview.value.fee_amount_cny || 0) : Number(lastFeeSnapshot.value?.feeCNY || 0)
  let feeBalance = preview.value ? Number(preview.value.fee_balance_amount || 0) : Number(lastFeeSnapshot.value?.feeBalance || 0)
  let totalWithFee = baseCNY + feeCNY

  if (isFeeIncluded.value && preview.value) {
    totalWithFee = Number(preview.value.invoice_amount_cny || 0)
  } else {
    // Mirror backend tax-inclusive gross-up formula I = B / (1 - userRate/100) before checkbox is toggled.
    const userRate = preview.value ? Number(preview.value.user_fee_rate || 0) : Number(lastFeeSnapshot.value?.userRate || 0)
    const convRate = preview.value ? Number(preview.value.cny_to_balance_rate || 0) : Number(lastFeeSnapshot.value?.convRate || 0)
    if (baseCNY > 0 && userRate > 0 && userRate < 100) {
      const grossed = Math.round(((baseCNY * 100) / (100 - userRate)) * 100) / 100
      const grossedFee = Math.round((grossed - baseCNY) * 100) / 100
      if (grossedFee > 0) {
        totalWithFee = grossed
        feeCNY = grossedFee
        if (convRate > 0) {
          feeBalance = Math.round(grossedFee * convRate * 1e8) / 1e8
        }
      }
    }
  }
  return t('invoice.applyModal.includeFeeDesc', {
    fee: feeCNY.toFixed(2),
    base: baseCNY.toFixed(2),
    total: totalWithFee.toFixed(2),
    balance: formatBalance(feeBalance),
  })
})

const categoryOptions = computed(() => [
  { value: 'normal', label: t('invoice.categories.normal') },
  { value: 'special', label: t('invoice.categories.special') },
])

const sellerOptions = computed(() => [
  { value: 'default', label: t('invoice.sellers.default') },
  { value: 'tech', label: t('invoice.sellers.tech') },
])

const allowedTaxRates = computed<string[]>(() => {
  if (!options.value?.tax_rates) return []
  const key = `${form.seller}_${form.category}`
  return options.value.tax_rates[key] || []
})

const taxRateOptions = computed(() =>
  allowedTaxRates.value.map((tr) => {
    const userRate = options.value?.user_rates?.[tr]
    const rateLabel = tr === 'EXEMPT' ? t('invoice.taxRates.exempt') : tr
    const suffix = userRate !== undefined ? ` (${t('invoice.applyModal.rateTag', { rate: userRate })})` : ''
    return {
      value: tr,
      label: `${rateLabel}${suffix}`,
    }
  }),
)

function normalizeTaxId(raw: string): string {
  return raw.replace(/\s+/g, '').toUpperCase()
}

function isValidTaxId(raw: string): boolean {
  const normalized = normalizeTaxId(raw)
  return /^(?:[A-Z0-9]{15}|[A-Z0-9]{18}|[A-Z0-9]{20})$/.test(normalized)
}

const canSubmit = computed(() => {
  if (submitting.value || optionsLoading.value || previewLoading.value) return false
  if (totalSelectedCount.value === 0 || !options.value || !preview.value) return false
  const minAmount = Math.max(0.01, Number(options.value.min_amount_cny || 0.01))
  if (mergedAmountCNY.value + 1e-6 < minAmount) return false
  if (!preview.value.sufficient_balance || !!previewError.value || !!optionsError.value) return false
  if (!form.buyer_name.trim() || !form.item_name.trim() || !form.tax_rate) return false
  const normalizedTaxId = normalizeTaxId(form.buyer_tax_id)
  if (form.category === 'special' && !isValidTaxId(normalizedTaxId)) return false
  if (normalizedTaxId !== '' && !isValidTaxId(normalizedTaxId)) return false
  return true
})

function generateKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `inv-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

function formatBalance(val: number): string {
  const num = Number(val || 0)
  if (Math.abs(num - Math.round(num * 100) / 100) < 1e-6) {
    return num.toFixed(2)
  }
  return num.toFixed(4)
}

let previewTimer: ReturnType<typeof setTimeout> | null = null
let previewSeq = 0

function schedulePreview() {
  if (previewTimer) clearTimeout(previewTimer)
  // Invalidate any previously displayed preview and in-flight response immediately on input change
  // so canSubmit stays false during the debounce delay and stale fees can never be submitted.
  previewSeq++
  preview.value = null
  previewError.value = ''
  previewLoading.value = false
  if (!props.show || totalSelectedCount.value === 0 || !form.tax_rate) return
  previewTimer = setTimeout(() => {
    void fetchPreview()
  }, 180)
}

async function fetchOptions() {
  optionsLoading.value = true
  optionsError.value = ''
  try {
    const res = await invoiceAPI.getOptions()
    options.value = res.data
    if (!form.item_name.trim() && res.data.default_item) {
      form.item_name = res.data.default_item
    }
    ensureValidTaxRate()
    schedulePreview()
  } catch (err: unknown) {
    optionsError.value = extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error'))
  } finally {
    optionsLoading.value = false
  }
}

function ensureValidTaxRate() {
  const allowed = allowedTaxRates.value
  if (allowed.length === 0) {
    form.tax_rate = ''
    return
  }
  if (!allowed.includes(form.tax_rate)) {
    form.tax_rate = allowed[0]
  }
}

async function fetchPreview() {
  if (!props.show || totalSelectedCount.value === 0 || !form.tax_rate) return
  const seq = ++previewSeq
  previewLoading.value = true
  previewError.value = ''
  try {
    const orderIds = props.orders.map((o) => o.id)
    const redeemIds = props.redeemItems.map((r) => r.id)
    const payload: InvoicePreviewRequest = {
      payment_order_ids: orderIds,
      ...(redeemIds.length > 0 ? { redeem_code_ids: redeemIds } : {}),
      category: form.category,
      seller: form.seller,
      tax_rate: form.tax_rate,
      ...(form.include_fee ? { include_fee: true } : {}),
    }
    const res = await invoiceAPI.preview(payload)
    if (seq !== previewSeq) return
    preview.value = res.data
    const feeCNY = Number(res.data.fee_amount_cny || 0)
    if (feeCNY > 0) {
      const baseCNY =
        typeof res.data.base_amount_cny === 'number' && res.data.base_amount_cny > 0
          ? Number(res.data.base_amount_cny)
          : baseAmountCNY.value
      lastFeeSnapshot.value = {
        feeCNY,
        feeBalance: Number(res.data.fee_balance_amount || 0),
        baseCNY,
        userRate: Number(res.data.user_fee_rate || 0),
        convRate: Number(res.data.cny_to_balance_rate || 0),
      }
    } else {
      lastFeeSnapshot.value = null
      if (form.include_fee) {
        form.include_fee = false
      }
    }
  } catch (err: unknown) {
    if (seq !== previewSeq) return
    preview.value = null
    previewError.value = extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error'))
  } finally {
    if (seq === previewSeq) {
      previewLoading.value = false
    }
  }
}

async function handleSubmit() {
  if (!canSubmit.value) return
  submitting.value = true
  try {
    const orderIds = props.orders.map((o) => o.id)
    const redeemIds = props.redeemItems.map((r) => r.id)
    const res = await invoiceAPI.submit({
      payment_order_ids: orderIds,
      ...(redeemIds.length > 0 ? { redeem_code_ids: redeemIds } : {}),
      idempotency_key: idempotencyKey.value,
      buyer_name: form.buyer_name.trim(),
      buyer_tax_id: normalizeTaxId(form.buyer_tax_id) || undefined,
      category: form.category,
      seller: form.seller,
      tax_rate: form.tax_rate,
      item_name: form.item_name.trim(),
      specification: form.specification.trim() || undefined,
      unit: form.unit.trim() || undefined,
      remark: form.remark.trim() || undefined,
      ...(form.include_fee ? { include_fee: true } : {}),
    })
    const status = res.data.invoice?.status
    if (status === 'PENDING_REVIEW') {
      appStore.showSuccess(t('invoice.messages.submitSuccess'))
    } else if (status === 'UNKNOWN') {
      appStore.showSuccess(t('invoice.messages.submitSuccessVerifying'))
    } else if (status === 'COMPLETED') {
      appStore.showSuccess(t('invoice.messages.submitSuccessCompleted'))
    } else if (status === 'REJECTED') {
      appStore.showError(res.data.invoice?.reject_reason || t('invoice.messages.submitRejected'))
    } else if (status === 'CANCELLED') {
      appStore.showError(t('invoice.messages.submitCancelled'))
    } else {
      appStore.showSuccess(t('invoice.messages.submitSuccessAutoApproved'))
    }
    emit('submitted', res.data.invoice)
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    submitting.value = false
  }
}

function handleClose() {
  if (submitting.value) return
  emit('close')
}

function goRecharge() {
  emit('close')
  void router.push('/purchase')
}

watch(
  () => props.show,
  (open) => {
    if (!open) {
      if (previewTimer) clearTimeout(previewTimer)
      return
    }
    idempotencyKey.value = generateKey()
    form.include_fee = false
    lastFeeSnapshot.value = null
    preview.value = null
    previewError.value = ''
    void fetchOptions()
  },
  { immediate: true },
)

watch(
  [() => props.orders, () => props.redeemItems],
  () => {
    if (!props.show) return
    idempotencyKey.value = generateKey()
    lastFeeSnapshot.value = null
    schedulePreview()
  },
)

watch([() => form.category, () => form.seller], () => {
  ensureValidTaxRate()
  idempotencyKey.value = generateKey()
  lastFeeSnapshot.value = null
  schedulePreview()
})

watch(
  () => form.tax_rate,
  () => {
    idempotencyKey.value = generateKey()
    lastFeeSnapshot.value = null
    schedulePreview()
  },
)

watch(
  () => form.include_fee,
  () => {
    if (!props.show) return
    idempotencyKey.value = generateKey()
    schedulePreview()
  },
)

watch(
  [() => form.buyer_name, () => form.buyer_tax_id, () => form.item_name, () => form.specification, () => form.unit, () => form.remark],
  () => {
    idempotencyKey.value = generateKey()
  },
)
</script>

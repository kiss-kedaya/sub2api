<template>
  <div
    class="flex flex-col gap-3 border-b border-default px-4 py-3.5 transition-colors"
    :class="
      draft.enabled
        ? 'bg-primary/[0.04] dark:bg-primary/[0.07]'
        : 'bg-elevated/25'
    "
    data-testid="owner-pricing-auto-sync-bar"
  >
    <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
      <div class="flex flex-wrap items-center gap-2">
        <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
          <UIcon name="i-kubai-rotate-cw" class="h-3.5 w-3.5 text-primary" />
          {{ t('subsiteAdmin.pricing.autoSync.title') }}
          <HelpTooltip
            trigger="auto"
            side="bottom"
            :content="t('subsiteAdmin.pricing.autoSync.helperText')"
            width-class="w-72"
            data-testid="auto-sync-helper-tooltip"
          />
        </span>

        <UBadge
          :color="rule.enabled ? 'primary' : 'neutral'"
          variant="subtle"
          size="xs"
          data-testid="auto-sync-status-badge"
        >
          {{ savedStatusSummary }}
        </UBadge>

        <UBadge
          v-if="hasUnsavedChanges"
          color="warning"
          variant="soft"
          size="xs"
          data-testid="auto-sync-unsaved-badge"
        >
          {{ t('subsiteAdmin.pricing.autoSync.unsavedBadge') }}
        </UBadge>
      </div>

      <div class="flex items-center justify-between gap-3 sm:justify-end">
        <label class="inline-flex cursor-pointer items-center gap-2 text-xs font-medium text-default">
          <USwitch
            v-model="draft.enabled"
            size="sm"
            :disabled="disabled || saving"
            :aria-label="t('subsiteAdmin.pricing.autoSync.toggleAria')"
            data-testid="auto-sync-enabled-switch"
          />
          <span>
            {{
              draft.enabled
                ? t('subsiteAdmin.pricing.autoSync.stateEnabled')
                : t('subsiteAdmin.pricing.autoSync.stateDisabled')
            }}
          </span>
        </label>

        <UButton
          v-if="!draft.enabled && hasUnsavedChanges"
          type="button"
          color="primary"
          size="sm"
          icon="i-kubai-save"
          class="justify-center shrink-0"
          :loading="saving"
          :disabled="disabled || saving"
          :label="t('subsiteAdmin.pricing.autoSync.saveButton')"
          data-testid="auto-sync-save-btn"
          @click="handleSave"
        />
      </div>
    </div>

    <div
      v-if="draft.enabled"
      class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between"
      data-testid="auto-sync-controls"
    >
      <div class="flex flex-wrap items-center gap-2.5">
        <div class="grid w-full grid-cols-1 gap-2 sm:contents">
          <Select
            v-model="draft.visibility"
            :options="visibilityOptions"
            size="sm"
            class="w-full sm:w-44"
            :disabled="disabled || saving"
            :aria-label="t('subsiteAdmin.pricing.autoSync.visibilityLabel')"
            data-testid="auto-sync-visibility"
          />

          <Select
            v-model="draft.pricingMode"
            :options="pricingModeOptions"
            size="sm"
            class="w-full sm:w-48"
            :disabled="disabled || saving"
            :aria-label="t('subsiteAdmin.pricing.autoSync.pricingModeLabel')"
            data-testid="auto-sync-pricing-mode"
          />
        </div>

        <UInput
          v-if="draft.pricingMode === 'percent'"
          v-model="draft.percentInput"
          type="text"
          inputmode="decimal"
          size="sm"
          class="w-full sm:w-32"
          :disabled="disabled || saving"
          :placeholder="t('subsiteAdmin.pricing.autoSync.percentPlaceholder')"
          :aria-label="t('subsiteAdmin.pricing.autoSync.percentPlaceholder')"
          data-testid="auto-sync-pricing-value"
        >
          <template #trailing>
            <span class="text-xs text-muted">%</span>
          </template>
        </UInput>

        <UInput
          v-else-if="draft.pricingMode === 'fixed_delta'"
          v-model="draft.deltaInput"
          type="text"
          inputmode="decimal"
          size="sm"
          class="w-full sm:w-32"
          :disabled="disabled || saving"
          :placeholder="t('subsiteAdmin.pricing.autoSync.deltaPlaceholder')"
          :aria-label="t('subsiteAdmin.pricing.autoSync.deltaPlaceholder')"
          data-testid="auto-sync-pricing-value"
        >
          <template #trailing>
            <span class="text-xs text-muted">+x</span>
          </template>
        </UInput>
      </div>

      <UButton
        type="button"
        color="primary"
        size="sm"
        icon="i-kubai-save"
        class="w-full justify-center sm:w-auto shrink-0"
        :loading="saving"
        :disabled="disabled || saving || Boolean(validationError)"
        :label="t('subsiteAdmin.pricing.autoSync.saveButton')"
        data-testid="auto-sync-save-btn"
        @click="handleSave"
      />
    </div>

    <div
      v-if="draft.enabled && unconfiguredCount > 0"
      class="flex items-center"
    >
      <UCheckbox
        v-model="draft.applyExisting"
        size="sm"
        :disabled="disabled || saving"
        :label="t('subsiteAdmin.pricing.autoSync.applyExistingLabel', { count: unconfiguredCount })"
        data-testid="auto-sync-apply-existing"
      />
    </div>

    <p
      v-if="validationError"
      role="alert"
      class="text-xs text-error"
      data-testid="auto-sync-validation-error"
    >
      {{ validationError }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select from '@/components/common/Select.vue'
import type {
  SubsiteGroupAutoSyncPricingMode,
  SubsiteGroupAutoSyncRule,
  SubsiteGroupAutoSyncVisibility,
  UpdateSubsiteGroupAutoSyncRuleRequest,
} from '@/api/subsiteAdmin'

const MAX_DB_RATE_MULTIPLIER = 999999
const MAX_PERCENT_VALUE = MAX_DB_RATE_MULTIPLIER * 100

const props = withDefaults(
  defineProps<{
    rule: SubsiteGroupAutoSyncRule
    unconfiguredCount?: number
    disabled?: boolean
    saving?: boolean
  }>(),
  {
    unconfiguredCount: 0,
    disabled: false,
    saving: false,
  },
)

const emit = defineEmits<{
  save: [payload: UpdateSubsiteGroupAutoSyncRuleRequest]
}>()

const { t } = useI18n()

const draft = reactive({
  enabled: props.rule.enabled,
  visibility: props.rule.visibility as SubsiteGroupAutoSyncVisibility,
  pricingMode: props.rule.pricing_mode as SubsiteGroupAutoSyncPricingMode,
  percentInput: props.rule.pricing_mode === 'percent' ? String(props.rule.pricing_value ?? 0) : '20',
  deltaInput: props.rule.pricing_mode === 'fixed_delta' ? String(props.rule.pricing_value ?? 0) : '0.05',
  applyExisting: false,
})

function syncDraftFromRule(next: SubsiteGroupAutoSyncRule) {
  draft.enabled = Boolean(next.enabled)
  draft.visibility = next.visibility === 'hide' ? 'hide' : 'show'
  draft.pricingMode =
    next.pricing_mode === 'fixed_delta' || next.pricing_mode === 'floor'
      ? next.pricing_mode
      : 'percent'
  if (draft.pricingMode === 'percent') {
    draft.percentInput = String(next.pricing_value ?? 0)
  } else if (draft.pricingMode === 'fixed_delta') {
    draft.deltaInput = String(next.pricing_value ?? 0)
  }
  draft.applyExisting = false
}

watch(
  [
    () => props.rule.enabled,
    () => props.rule.visibility,
    () => props.rule.pricing_mode,
    () => props.rule.pricing_value,
  ],
  () => {
    syncDraftFromRule(props.rule)
  },
)

const visibilityOptions = computed(() => [
  { value: 'show', label: t('subsiteAdmin.pricing.autoSync.visibilityShow') },
  { value: 'hide', label: t('subsiteAdmin.pricing.autoSync.visibilityHide') },
])

const pricingModeOptions = computed(() => [
  { value: 'percent', label: t('subsiteAdmin.pricing.autoSync.pricingPercent') },
  { value: 'fixed_delta', label: t('subsiteAdmin.pricing.autoSync.pricingFixedDelta') },
  { value: 'floor', label: t('subsiteAdmin.pricing.autoSync.pricingFloor') },
])

function formatCompactNumber(val: number): string {
  if (!Number.isFinite(val)) return '0'
  return Number(val.toFixed(4)).toString()
}

const savedStatusSummary = computed(() => {
  if (!props.rule.enabled) {
    return t('subsiteAdmin.pricing.autoSync.statusOff')
  }
  const visLabel =
    props.rule.visibility === 'hide'
      ? t('subsiteAdmin.pricing.autoSync.summaryHide')
      : t('subsiteAdmin.pricing.autoSync.summaryShow')
  let priceLabel = t('subsiteAdmin.pricing.autoSync.summaryFloor')
  if (props.rule.pricing_mode === 'percent') {
    priceLabel = t('subsiteAdmin.pricing.autoSync.summaryPercent', {
      value: formatCompactNumber(props.rule.pricing_value),
    })
  } else if (props.rule.pricing_mode === 'fixed_delta') {
    priceLabel = t('subsiteAdmin.pricing.autoSync.summaryFixedDelta', {
      value: formatCompactNumber(props.rule.pricing_value),
    })
  }
  return `${t('subsiteAdmin.pricing.autoSync.statusOn')} · ${visLabel} · ${priceLabel}`
})

const parsedPricingValue = computed<number | null>(() => {
  if (draft.pricingMode === 'floor') return 0
  const raw = String(
    draft.pricingMode === 'percent' ? draft.percentInput : draft.deltaInput,
  ).trim()
  if (raw === '') return null
  const num = Number(raw)
  if (!Number.isFinite(num) || num < 0) return null
  if (draft.pricingMode === 'fixed_delta' && num > MAX_DB_RATE_MULTIPLIER) return null
  if (draft.pricingMode === 'percent' && num > MAX_PERCENT_VALUE) return null
  return num
})

const validationError = computed<string>(() => {
  if (!draft.enabled) return ''
  if (draft.pricingMode === 'floor') return ''
  if (parsedPricingValue.value === null) {
    return draft.pricingMode === 'percent'
      ? t('subsiteAdmin.pricing.autoSync.invalidPercent')
      : t('subsiteAdmin.pricing.autoSync.invalidDelta')
  }
  return ''
})

const hasUnsavedChanges = computed(() => {
  if (draft.enabled !== Boolean(props.rule.enabled)) return true
  if (draft.enabled && draft.applyExisting) return true
  if (!draft.enabled) return false
  if (draft.visibility !== props.rule.visibility) return true
  if (draft.pricingMode !== props.rule.pricing_mode) return true
  if (draft.pricingMode === 'floor') return false
  const val = parsedPricingValue.value
  if (val === null) return true
  return Math.abs(val - Number(props.rule.pricing_value ?? 0)) > 1e-9
})

function handleSave() {
  if (props.disabled || props.saving || validationError.value) return
  if (!draft.enabled) {
    // Preserve the persisted pricing_mode + pricing_value pair together when disabling
    // so an uncommitted mode switch (e.g. percent: 1000000 -> fixed_delta) never submits
    // a mismatched value that exceeds backend bounds.
    const savedMode: SubsiteGroupAutoSyncPricingMode =
      props.rule.pricing_mode === 'fixed_delta' || props.rule.pricing_mode === 'floor'
        ? props.rule.pricing_mode
        : 'percent'
    const savedVisibility: SubsiteGroupAutoSyncVisibility =
      props.rule.visibility === 'hide' ? 'hide' : 'show'
    const savedValue =
      savedMode === 'floor' ? 0 : Math.max(0, Number(props.rule.pricing_value ?? 0))

    emit('save', {
      enabled: false,
      visibility: savedVisibility,
      pricing_mode: savedMode,
      pricing_value: savedValue,
      apply_existing: false,
    })
    return
  }

  emit('save', {
    enabled: true,
    visibility: draft.visibility,
    pricing_mode: draft.pricingMode,
    pricing_value: draft.pricingMode === 'floor' ? 0 : (parsedPricingValue.value ?? 0),
    apply_existing: draft.applyExisting,
  })
}
</script>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { validateSubsiteWildcardPrefix } from '@/utils/subsiteFormat'

const props = defineProps<{
  baseDomains: string[]
  maxPerSubsite: number
  usedCount: number
  claiming?: boolean
  serverError?: string
}>()

const emit = defineEmits<{
  claim: [payload: { prefix: string; base_domain: string; is_primary: boolean }]
  'clear-error': []
}>()

const { t } = useI18n()

const prefixInput = ref('')
const selectedBaseDomain = ref('')
const setAsPrimary = ref(true)

watch(
  () => props.baseDomains,
  (list) => {
    if (!list.length) {
      selectedBaseDomain.value = ''
      return
    }
    if (!list.includes(selectedBaseDomain.value)) {
      selectedBaseDomain.value = list[0]
    }
  },
  { immediate: true },
)

const quotaReached = computed(() => props.usedCount >= Math.max(1, props.maxPerSubsite))

const baseDomainOptions = computed(() =>
  props.baseDomains.map((domain) => ({ value: domain, label: `.${domain}` })),
)

const prefixValidation = computed(() => {
  const raw = prefixInput.value.trim()
  if (!raw) return null
  return validateSubsiteWildcardPrefix(raw)
})

watch([prefixInput, selectedBaseDomain], () => {
  if (props.serverError) {
    emit('clear-error')
  }
})

const validationErrorText = computed(() => {
  if (!prefixValidation.value || prefixValidation.value.valid) return props.serverError || ''
  return prefixValidation.value.reason === 'reserved'
    ? t('subsiteAdmin.domains.wildcard.reservedPrefix')
    : t('subsiteAdmin.domains.wildcard.invalidPrefix')
})

const previewDomain = computed(() => {
  const base = selectedBaseDomain.value || props.baseDomains[0] || ''
  if (!base) return ''
  const cleanPrefix = prefixValidation.value?.normalized || prefixInput.value.trim().toLowerCase()
  if (!cleanPrefix) return ''
  return `${cleanPrefix}.${base}`
})

const canSubmit = computed(
  () =>
    !props.claiming &&
    !quotaReached.value &&
    Boolean(selectedBaseDomain.value) &&
    Boolean(prefixValidation.value?.valid),
)

function handleSubmit() {
  if (!canSubmit.value || !prefixValidation.value) return
  emit('claim', {
    prefix: prefixValidation.value.normalized,
    base_domain: selectedBaseDomain.value,
    is_primary: setAsPrimary.value,
  })
}

function resetPrefix() {
  prefixInput.value = ''
}

defineExpose({ resetPrefix })
</script>

<template>
  <div
    v-if="baseDomains.length > 0"
    class="surface-card space-y-4 p-4 sm:p-5"
    data-testid="subsite-wildcard-claim-card"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <UIcon name="i-lucide-sparkles" class="size-4 shrink-0 text-primary" aria-hidden="true" />
        <h2 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.domains.wildcard.title') }}
        </h2>
        <UBadge color="primary" variant="subtle" size="xs">
          {{ t('subsiteAdmin.domains.wildcard.badge') }}
        </UBadge>
      </div>
      <UBadge
        :color="quotaReached ? 'warning' : 'neutral'"
        variant="subtle"
        size="xs"
        class="tabular-nums"
        data-testid="wildcard-quota-badge"
      >
        {{ t('subsiteAdmin.domains.wildcard.quotaBadge', { used: usedCount, max: maxPerSubsite }) }}
      </UBadge>
    </div>

    <p class="text-xs leading-relaxed text-muted">
      {{ t('subsiteAdmin.domains.wildcard.description') }}
    </p>

    <UAlert
      v-if="quotaReached"
      color="info"
      variant="subtle"
      icon="i-lucide-info"
      :title="t('subsiteAdmin.domains.wildcard.quotaReached', { used: usedCount, max: maxPerSubsite })"
      data-testid="wildcard-quota-reached-alert"
    />

    <form v-else class="space-y-3" @submit.prevent="handleSubmit">
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-[1fr_auto] sm:items-end">
        <UFormField :label="t('subsiteAdmin.domains.wildcard.prefixLabel')">
          <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
            <UInput
              v-model.trim="prefixInput"
              class="min-w-0 flex-1"
              size="md"
              icon="i-lucide-globe"
              :placeholder="t('subsiteAdmin.domains.wildcard.prefixPlaceholder')"
              data-testid="wildcard-prefix-input"
            />
            <div v-if="baseDomains.length === 1" class="shrink-0">
              <span
                class="inline-flex h-9 items-center rounded-xl border border-default bg-elevated/60 px-3 font-mono text-xs font-medium text-highlighted"
                data-testid="wildcard-single-base-domain"
              >
                .{{ baseDomains[0] }}
              </span>
            </div>
            <div v-else class="w-full sm:w-56">
              <USelect
                v-model="selectedBaseDomain"
                :items="baseDomainOptions"
                value-key="value"
                label-key="label"
                size="md"
                class="w-full"
                data-testid="wildcard-base-domain-select"
              />
            </div>
          </div>
        </UFormField>

        <div class="flex flex-wrap items-center justify-between gap-3 sm:justify-end">
          <label class="flex items-center gap-2 text-xs text-muted">
            <span>{{ t('subsiteAdmin.domains.setAsPrimary') }}</span>
            <USwitch v-model="setAsPrimary" data-testid="wildcard-set-primary-switch" />
          </label>
          <UButton
            type="submit"
            color="primary"
            size="md"
            icon="i-lucide-zap"
            :loading="claiming"
            :disabled="!canSubmit"
            :label="t('subsiteAdmin.domains.wildcard.claimButton')"
            data-testid="wildcard-claim-submit"
          />
        </div>
      </div>

      <p
        v-if="validationErrorText"
        class="text-xs font-medium text-error"
        data-testid="wildcard-prefix-error"
      >
        {{ validationErrorText }}
      </p>

      <div
        v-else-if="previewDomain"
        class="flex flex-wrap items-center gap-2 rounded-xl border border-primary/25 bg-primary/[0.05] px-3 py-2 text-xs dark:bg-primary/[0.1]"
        data-testid="wildcard-domain-preview"
      >
        <span class="text-muted">{{ t('subsiteAdmin.domains.wildcard.previewLabel') }}:</span>
        <code class="font-mono font-semibold text-primary wrap-anywhere">https://{{ previewDomain }}</code>
      </div>

      <p class="text-[11px] leading-relaxed text-muted">
        {{ t('subsiteAdmin.domains.wildcard.customDomainSwitchHint') }}
      </p>
    </form>
  </div>
</template>

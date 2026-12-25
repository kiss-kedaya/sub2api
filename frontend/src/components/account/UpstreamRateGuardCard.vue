<template>
  <div data-testid="upstream-rate-guard-card">
    <SettingRow
      :label="t('admin.accounts.upstreamRateGuard.title')"
      :hint="t('admin.accounts.upstreamRateGuard.hint')"
      :on="config.enabled"
      :summary="summaryText"
    >
      <template #control>
        <Toggle
          :model-value="config.enabled"
          data-testid="upstream-rate-guard-enabled"
          :aria-label="t('admin.accounts.upstreamRateGuard.title')"
          @update:model-value="updateField('enabled', Boolean($event))"
        />
      </template>

      <template v-if="config.enabled" #fields>
        <div class="space-y-3 pt-1">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label class="mb-1 block text-xs font-medium text-muted">
                {{ t('admin.accounts.upstreamRateGuard.modeLabel') }}
              </label>
              <Select
                :model-value="config.mode"
                :options="modeOptions"
                data-testid="upstream-rate-guard-mode"
                @update:model-value="handleModeChange"
              />
            </div>

            <div v-if="needsCustomThreshold">
              <label class="mb-1 block text-xs font-medium text-muted">
                {{ t('admin.accounts.upstreamRateGuard.maxRateLabel') }}
              </label>
              <UInput
                v-model="maxRateInput"
                type="number"
                min="0"
                max="1000"
                step="0.0001"
                placeholder="1.0"
                data-testid="upstream-rate-guard-max-rate"
                class="w-full"
              />
            </div>
          </div>

          <p
            v-if="showSellingPreview"
            class="text-xs text-muted tabular-nums"
            data-testid="upstream-rate-guard-selling-preview"
          >
            {{
              sellingRatePreview
                ? t('admin.accounts.upstreamRateGuard.sellingPreview', {
                    rate: formatMultiplier(sellingRatePreview.minRate),
                    group: sellingRatePreview.groupName
                  })
                : t('admin.accounts.upstreamRateGuard.sellingPreviewEmpty')
            }}
          </p>

          <div class="flex items-center justify-between gap-3 rounded-lg border border-default px-3 py-2">
            <p class="inline-flex min-w-0 items-center text-xs font-medium text-default">
              <span>{{ t('admin.accounts.upstreamRateGuard.autoResumeLabel') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.accounts.upstreamRateGuard.autoResumeHint')" :aria-label="t('admin.accounts.upstreamRateGuard.autoResumeLabel')" />
            </p>
            <Toggle
              :model-value="config.auto_resume !== false"
              data-testid="upstream-rate-guard-auto-resume"
              :aria-label="t('admin.accounts.upstreamRateGuard.autoResumeLabel')"
              @update:model-value="updateField('auto_resume', Boolean($event))"
            />
          </div>
        </div>
      </template>
    </SettingRow>

    <UAlert
      v-if="pause"
      color="error"
      variant="subtle"
      icon="i-kubai-shield-alert"
      class="mt-2"
      data-testid="upstream-rate-guard-pause-alert"
      :title="t('admin.accounts.upstreamRateGuard.pausedBannerTitle')"
      :description="pauseDescription"
    />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import SettingRow from '@/components/common/SettingRow.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import { formatMultiplier } from '@/utils/formatters'
import { formatDateTime } from '@/utils/format'
import type {
  UpstreamRateGuardConfig,
  UpstreamRateGuardMode,
  UpstreamRateGuardPause
} from '@/types'

const props = withDefaults(
  defineProps<{
    config: UpstreamRateGuardConfig
    pause?: UpstreamRateGuardPause | null
    sellingRatePreview?: { minRate: number; groupName: string } | null
  }>(),
  {
    pause: null,
    sellingRatePreview: null
  }
)

const emit = defineEmits<{
  (e: 'update:config', value: UpstreamRateGuardConfig): void
}>()

const { t } = useI18n()

const modeOptions = computed(() => [
  { value: 'selling_price', label: t('admin.accounts.upstreamRateGuard.modes.sellingPrice') },
  { value: 'custom', label: t('admin.accounts.upstreamRateGuard.modes.custom') },
  { value: 'both', label: t('admin.accounts.upstreamRateGuard.modes.both') }
])

const needsCustomThreshold = computed(
  () => props.config.mode === 'custom' || props.config.mode === 'both'
)

const showSellingPreview = computed(
  () => props.config.mode === 'selling_price' || props.config.mode === 'both'
)

const summaryText = computed(() => {
  if (!props.config.enabled) return undefined
  if (props.config.mode === 'custom' && props.config.max_rate_multiplier != null) {
    return `≤ ${formatMultiplier(props.config.max_rate_multiplier)}x`
  }
  if (props.config.mode === 'both' && props.config.max_rate_multiplier != null) {
    return `${t('admin.accounts.upstreamRateGuard.modes.sellingPrice')} / ≤ ${formatMultiplier(props.config.max_rate_multiplier)}x`
  }
  return t('admin.accounts.upstreamRateGuard.modes.sellingPrice')
})

const pauseDescription = computed(() => {
  if (!props.pause) return ''
  const rate = formatMultiplier(props.pause.upstream_rate)
  const threshold = formatMultiplier(props.pause.threshold)
  const timeSuffix = props.pause.at ? ` (${formatDateTime(props.pause.at)})` : ''
  if (props.pause.reason === 'exceeded_selling_price') {
    return (
      t('admin.accounts.upstreamRateGuard.pausedReasonSelling', {
        rate,
        threshold,
        group: props.pause.group_name || `#${props.pause.group_id ?? ''}`
      }) + timeSuffix
    )
  }
  return (
    t('admin.accounts.upstreamRateGuard.pausedReasonCustom', {
      rate,
      threshold
    }) + timeSuffix
  )
})

const updateField = <K extends keyof UpstreamRateGuardConfig>(
  key: K,
  value: UpstreamRateGuardConfig[K]
) => {
  emit('update:config', {
    ...props.config,
    [key]: value
  })
}

const handleModeChange = (value: string | number | boolean | null) => {
  if (value === 'selling_price' || value === 'custom' || value === 'both') {
    updateField('mode', value as UpstreamRateGuardMode)
  }
}

const handleMaxRateChange = (value: string | number) => {
  if (value === '' || value === null || value === undefined) {
    updateField('max_rate_multiplier', null)
    return
  }
  const parsed = Number(value)
  updateField('max_rate_multiplier', Number.isFinite(parsed) ? parsed : null)
}

const maxRateInput = computed<string>({
  get: () =>
    props.config.max_rate_multiplier == null ? '' : String(props.config.max_rate_multiplier),
  set: (value: string) => handleMaxRateChange(value)
})
</script>

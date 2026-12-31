<template>
  <UCollapsible
    :open="!collapsed"
    :unmount-on-hide="false"
    class="rounded-lg bg-elevated/50 px-3 py-2.5 ring ring-inset ring-default"
    @update:open="collapsed = !$event"
  >
    <!-- Summary header (the collapsible trigger) -->
    <div class="flex cursor-pointer select-none items-center gap-2">
      <UIcon
        name="i-kubai-chevron-right"
        class="size-4 shrink-0 text-dimmed transition-transform duration-200"
        :class="{ 'rotate-90': !collapsed }"
      />

      <!-- Collapsed: model tags + billing mode -->
      <div v-if="collapsed" class="flex min-w-0 flex-1 items-center gap-2 overflow-hidden">
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1">
          <UBadge
            v-for="(m, i) in entry.models.slice(0, 3)"
            :key="i"
            :label="m"
            color="neutral"
            variant="subtle"
            size="sm"
            class="shrink-0"
          />
          <span v-if="entry.models.length > 3" class="whitespace-nowrap text-xs text-muted">
            +{{ entry.models.length - 3 }}
          </span>
          <span v-if="entry.models.length === 0" class="text-xs text-muted">
            {{ t('admin.channels.form.noModels') }}
          </span>
        </div>
        <UBadge
          v-if="enableCurrencyPricing && effectiveCurrency === 'CNY'"
          label="¥ CNY"
          color="warning"
          variant="subtle"
          size="sm"
          class="shrink-0"
          data-testid="pricing-entry-cny-badge"
        />
        <UBadge :label="billingModeLabel" color="primary" variant="subtle" size="sm" class="shrink-0" />
      </div>

      <!-- Expanded: section label -->
      <div v-else class="flex-1 text-xs font-medium text-muted">
        {{ t('admin.channels.form.pricingEntry') }}
      </div>

      <UButton
        icon="i-kubai-trash"
        color="neutral"
        variant="ghost"
        size="xs"
        class="shrink-0"
        :aria-label="t('common.delete')"
        :title="t('common.delete')"
        @click.stop="emit('remove')"
      />
    </div>

    <template #content>
        <!-- Models + Billing Mode + Currency -->
        <div class="mt-3 flex flex-wrap items-start gap-2">
          <UFormField :label="t('admin.channels.form.models')" required size="xs" :ui="fieldUi" class="min-w-[14rem] flex-1">
            <ModelTagInput
              :models="entry.models"
              :platform="props.platform"
              @update:models="onModelsUpdate($event)"
              :placeholder="t('admin.channels.form.modelsPlaceholder')"
            />
          </UFormField>
          <UFormField :label="t('admin.channels.form.billingMode')" size="xs" :ui="fieldUi" class="w-36">
            <Select
              :modelValue="entry.billing_mode"
              @update:modelValue="onBillingModeChange($event as BillingMode)"
              :options="billingModeOptions"
            />
          </UFormField>
          <UFormField v-if="enableCurrencyPricing" :label="t('admin.channels.form.pricingCurrency')" size="xs" :ui="fieldUi" class="w-28">
            <Select
              :modelValue="effectiveCurrency"
              :options="currencyOptions"
              data-testid="pricing-entry-currency"
              @update:modelValue="onCurrencyChange($event as PricingCurrency)"
            />
          </UFormField>
          <UFormField
            v-if="enableCurrencyPricing && effectiveCurrency === 'CNY'"
            :label="t('admin.channels.form.cnyExchangeRateShort')"
            size="xs"
            :ui="fieldUi"
            class="w-32"
          >
            <UInput
              :model-value="String(entry.cny_exchange_rate ?? '')"
              type="number"
              step="any"
              min="0.0001"
              size="md"
              class="w-full"
              data-testid="pricing-entry-cny-rate"
              :placeholder="cnyRatePlaceholder"
              @input="emitField('cny_exchange_rate', ($event.target as HTMLInputElement).value)"
            />
          </UFormField>
        </div>

        <!-- Token mode -->
        <div v-if="entry.billing_mode === 'token'">
          <!-- Default prices (fallback when no interval matches) -->
          <h5 class="mt-4 text-xs font-medium text-highlighted">
            {{ t('admin.channels.form.defaultPrices') }}
            <span class="ms-1 font-normal text-dimmed">{{ currencySymbol }}/MTok</span>
          </h5>
          <div class="pricing-default-grid mt-1.5 grid gap-2">
            <UFormField :label="t('admin.channels.form.inputPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.input_price ?? '')" @input="emitField('input_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.outputPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.output_price ?? '')" @input="emitField('output_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.cacheWrite5mPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.cache_write_price ?? '')" @input="emitField('cache_write_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.cacheWrite1hPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.cache_write_1h_price ?? '')" @input="emitField('cache_write_1h_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField size="xs" :ui="fieldUi">
              <template #label>
                <span class="inline-flex items-center gap-1">
                  <span>{{ t('admin.channels.form.cacheWrite12hPrice') }}</span>
                  <HelpTooltip :content="t('admin.channels.form.cacheWrite12hHint')" />
                </span>
              </template>
              <UInput :model-value="String(entry.cache_write_12h_price ?? '')" @input="emitField('cache_write_12h_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.cacheReadPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.cache_read_price ?? '')" @input="emitField('cache_read_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.imageInputPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.image_input_price ?? '')" @input="emitField('image_input_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.imageTokenPrice')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.image_output_price ?? '')" @input="emitField('image_output_price', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
            </UFormField>
          </div>

          <div v-if="enableTierMultipliers" class="mt-3 grid max-w-2xl grid-cols-1 gap-2 sm:grid-cols-4">
            <UFormField :label="t('admin.channels.form.fastMultiplier')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.fast_multiplier ?? '')" @input="emitField('fast_multiplier', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0.000001" size="sm" class="w-full" :placeholder="t('admin.channels.form.multiplierPlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.flexMultiplier')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.flex_multiplier ?? '')" @input="emitField('flex_multiplier', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0.000001" size="sm" class="w-full" :placeholder="t('admin.channels.form.multiplierPlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.ultrafastMultiplier')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.ultrafast_multiplier ?? '')" @input="emitField('ultrafast_multiplier', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0.000001" size="sm" class="w-full" :placeholder="t('admin.channels.form.multiplierPlaceholder')" />
            </UFormField>
            <UFormField :label="t('admin.channels.form.maxReasoningEffortMultiplier')" size="xs" :ui="fieldUi">
              <UInput :model-value="String(entry.max_reasoning_effort_multiplier ?? '')" @input="emitField('max_reasoning_effort_multiplier', ($event.target as HTMLInputElement).value)"
                type="number" step="any" min="0.000001" size="sm" class="w-full" :placeholder="maxReasoningEffortMultiplierPlaceholder" />
            </UFormField>
          </div>

          <!-- Channel token intervals; the group long-context toggle controls whether tiers apply. -->
          <div v-if="!hideTokenIntervals" class="mt-4">
            <div class="flex items-center justify-between">
              <h5 class="text-xs font-medium text-highlighted">
                {{ t('admin.channels.form.intervals') }}
                <span class="ms-1 font-normal text-dimmed">(min, max]</span>
              </h5>
              <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('admin.channels.form.addInterval')" @click="addInterval" />
            </div>
            <div v-if="entry.intervals && entry.intervals.length > 0" class="mt-2 space-y-2">
              <IntervalRow
                v-for="(iv, idx) in entry.intervals"
                :key="idx"
                :interval="iv"
                :mode="entry.billing_mode"
                :currency="effectiveCurrency"
                :enable-multipliers="enableTierMultipliers"
                @update="updateInterval(idx, $event)"
                @remove="removeInterval(idx)"
              />
            </div>
          </div>

          <TimePricingSection
            v-if="enableTimePricing"
            :model-value="entry.time_pricing"
            @update:model-value="emit('update', { ...entry, time_pricing: $event })"
          />
        </div>

        <!-- Per-request mode -->
        <div v-else-if="entry.billing_mode === 'per_request'">
          <!-- Default per-request price -->
          <UFormField :label="t('admin.channels.form.defaultPerRequestPrice')" :hint="currencySymbol" size="xs" :ui="sectionFieldUi" class="mt-4 w-48">
            <UInput :model-value="String(entry.per_request_price ?? '')" @input="emitField('per_request_price', ($event.target as HTMLInputElement).value)"
              type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
          </UFormField>

          <!-- Tiers -->
          <div class="mt-4 flex items-center justify-between">
            <h5 class="text-xs font-medium text-highlighted">
              {{ t('admin.channels.form.requestTiers') }}
            </h5>
            <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('admin.channels.form.addTier')" @click="addInterval" />
          </div>
          <div v-if="entry.intervals && entry.intervals.length > 0" class="mt-2 space-y-2">
            <IntervalRow
              v-for="(iv, idx) in entry.intervals"
              :key="idx"
              :interval="iv"
              :mode="entry.billing_mode"
              :currency="effectiveCurrency"
              @update="updateInterval(idx, $event)"
              @remove="removeInterval(idx)"
            />
          </div>
          <p v-else class="mt-1 text-xs text-muted">
            {{ t('admin.channels.form.noTiersYet') }}
          </p>
        </div>

        <!-- Image/video mode -->
        <div v-else-if="entry.billing_mode === 'image' || entry.billing_mode === 'video'">
          <!-- One-click domestic media presets -->
          <div
            v-if="mediaPresets.length > 0"
            class="mt-3 flex flex-wrap items-center gap-1.5"
            data-testid="media-pricing-presets"
          >
            <span class="text-xs text-muted">{{ t('admin.channels.form.mediaPresetsLabel') }}</span>
            <UButton
              v-for="preset in mediaPresets"
              :key="preset.key"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-kubai-sparkles"
              :data-testid="`media-preset-${preset.key}`"
              :label="t(preset.labelKey)"
              @click="applyMediaPreset(preset)"
            />
          </div>

          <!-- Video billing unit + audio options -->
          <div v-if="entry.billing_mode === 'video' && enableVideoPricing" class="mt-4 grid grid-cols-1 items-end gap-2 sm:grid-cols-4">
            <UFormField :label="t('admin.channels.form.videoBillingUnit')" size="xs" :ui="fieldUi">
              <Select
                :modelValue="effectiveVideoPricing.unit"
                :options="videoUnitOptions"
                data-testid="video-pricing-unit"
                @update:modelValue="updateVideoPricingField('unit', $event as ChannelVideoUnit)"
              />
            </UFormField>
            <UFormField
              :label="effectiveVideoPricing.unit === 'per_request' ? t('admin.channels.form.defaultVideoPricePerRequest') : t('admin.channels.form.defaultVideoPrice')"
              :hint="effectiveVideoPricing.unit === 'per_request' ? currencySymbol : `${currencySymbol}/s`"
              size="xs"
              :ui="fieldUi"
            >
              <UInput
                :model-value="String(entry.per_request_price ?? '')"
                type="number"
                step="any"
                min="0"
                size="md"
                class="w-full"
                :placeholder="t('admin.channels.form.pricePlaceholder')"
                @input="emitField('per_request_price', ($event.target as HTMLInputElement).value)"
              />
            </UFormField>
            <UFormField :label="t('admin.channels.form.videoAudioMultiplier')" hint="x" size="xs" :ui="fieldUi">
              <UInput
                :model-value="String(effectiveVideoPricing.audio_multiplier ?? '')"
                type="number"
                step="any"
                min="0.01"
                size="md"
                class="w-full"
                data-testid="video-audio-multiplier"
                :placeholder="t('admin.channels.form.multiplierPlaceholder')"
                @input="updateVideoPricingField('audio_multiplier', ($event.target as HTMLInputElement).value)"
              />
            </UFormField>
            <UFormField
              :label="t('admin.channels.form.videoAudioPrice')"
              :hint="effectiveVideoPricing.unit === 'per_request' ? `+${currencySymbol}` : `+${currencySymbol}/s`"
              size="xs"
              :ui="fieldUi"
            >
              <UInput
                :model-value="String(effectiveVideoPricing.audio_price ?? '')"
                type="number"
                step="any"
                min="0"
                size="md"
                class="w-full"
                data-testid="video-audio-price"
                :placeholder="t('admin.channels.form.pricePlaceholder')"
                @input="updateVideoPricingField('audio_price', ($event.target as HTMLInputElement).value)"
              />
            </UFormField>
          </div>

          <!-- Default image price (per-request) -->
          <UFormField
            v-else
            :label="t('admin.channels.form.defaultImagePrice')"
            :hint="currencySymbol"
            size="xs"
            :ui="sectionFieldUi"
            class="mt-4 w-48"
          >
            <UInput :model-value="String(entry.per_request_price ?? '')" @input="emitField('per_request_price', ($event.target as HTMLInputElement).value)"
              type="number" step="any" min="0" size="sm" class="w-full" :placeholder="t('admin.channels.form.pricePlaceholder')" />
          </UFormField>

          <!-- Image / Video resolution tiers -->
          <div class="mt-4 flex items-center justify-between">
            <h5 class="text-xs font-medium text-highlighted">
              {{ entry.billing_mode === 'video' ? t('admin.channels.form.videoTiers') : t('admin.channels.form.imageTiers') }}
            </h5>
            <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('admin.channels.form.addTier')" @click="addMediaTier" />
          </div>
          <div v-if="entry.intervals && entry.intervals.length > 0" class="mt-2 space-y-2">
            <IntervalRow
              v-for="(iv, idx) in entry.intervals"
              :key="idx"
              :interval="iv"
              :mode="entry.billing_mode"
              :currency="effectiveCurrency"
              :video-unit="effectiveVideoPricing.unit"
              @update="updateInterval(idx, $event)"
              @remove="removeInterval(idx)"
            />
          </div>

          <!-- Video Duration / Resolution / Audio exact tiers -->
          <div v-if="entry.billing_mode === 'video'" class="mt-4 space-y-2" data-testid="video-duration-tiers">
            <div class="flex items-center justify-between">
              <h5 class="text-xs font-medium text-highlighted">
                {{ t('admin.channels.form.videoDurationTiers') }}
              </h5>
              <UButton
                icon="i-kubai-plus"
                color="neutral"
                variant="ghost"
                size="xs"
                data-testid="add-video-duration-tier"
                :label="t('admin.channels.form.addVideoDurationTier')"
                @click="addVideoDurationTier"
              />
            </div>
            <div
              v-for="(tier, tIdx) in effectiveVideoPricing.duration_tiers"
              :key="tIdx"
              class="grid grid-cols-1 items-end gap-2 rounded-md bg-default p-2 ring ring-inset ring-default sm:grid-cols-[minmax(0,1fr)_5.5rem_6.5rem_6.5rem_minmax(0,1fr)_2rem]"
            >
              <UFormField :label="t('admin.channels.form.resolution')" size="xs" :ui="fieldUi">
                <UInput
                  :model-value="tier.resolution"
                  type="text"
                  size="sm"
                  class="w-full"
                  placeholder="720p / 1080p"
                  @input="updateVideoDurationTier(tIdx, 'resolution', ($event.target as HTMLInputElement).value)"
                />
              </UFormField>
              <UFormField :label="t('admin.channels.form.videoDurationSeconds')" hint="s" size="xs" :ui="fieldUi">
                <UInput
                  :model-value="String(tier.duration_seconds ?? '')"
                  type="number"
                  min="0"
                  max="600"
                  size="sm"
                  class="w-full"
                  placeholder="5 / 10"
                  @input="updateVideoDurationTier(tIdx, 'duration_seconds', ($event.target as HTMLInputElement).value)"
                />
              </UFormField>
              <UFormField :label="t('admin.channels.form.videoAudioCondition')" size="xs" :ui="fieldUi">
                <Select
                  :modelValue="tier.with_audio"
                  :options="audioConditionOptions"
                  @update:modelValue="updateVideoDurationTier(tIdx, 'with_audio', $event as 'any' | 'true' | 'false')"
                />
              </UFormField>
              <UFormField :label="t('admin.channels.form.videoBillingUnit')" size="xs" :ui="fieldUi">
                <Select
                  :modelValue="tier.unit || effectiveVideoPricing.unit"
                  :options="videoUnitOptions"
                  @update:modelValue="updateVideoDurationTier(tIdx, 'unit', $event as ChannelVideoUnit)"
                />
              </UFormField>
              <UFormField :label="t('admin.channels.form.videoTierPrice')" :hint="currencySymbol" required size="xs" :ui="fieldUi">
                <UInput
                  :model-value="String(tier.price ?? '')"
                  type="number"
                  step="any"
                  min="0"
                  size="sm"
                  class="w-full"
                  @input="updateVideoDurationTier(tIdx, 'price', ($event.target as HTMLInputElement).value)"
                />
              </UFormField>
              <UButton
                icon="i-kubai-x"
                color="neutral"
                variant="ghost"
                size="xs"
                class="mb-0.5 justify-center"
                :aria-label="t('common.remove')"
                @click="removeVideoDurationTier(tIdx)"
              />
            </div>
          </div>
        </div>
    </template>
  </UCollapsible>
</template>

<script setup lang="ts">
import { ref, computed, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import IntervalRow from './IntervalRow.vue'
import ModelTagInput from './ModelTagInput.vue'
import TimePricingSection from './TimePricingSection.vue'
import type {
  DomesticMediaPreset,
  IntervalFormEntry,
  PricingFormEntry,
  VideoDurationTierFormEntry,
  VideoPricingFormEntry,
} from './types'
import {
  apiIntervalsToForm,
  apiTimePricingToForm,
  apiVideoPricingToForm,
  createDefaultVideoPricingForm,
  DEFAULT_DOMESTIC_CNY_EXCHANGE_RATE,
  DOMESTIC_MEDIA_PRESETS,
  perTokenToMTok,
} from './types'
import type { BillingMode, ChannelVideoUnit, ModelDefaultPricing, PricingCurrency } from '@/api/admin/channels'
import channelsAPI from '@/api/admin/channels'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  entry: PricingFormEntry
  platform?: string
  channelCnyExchangeRate?: number | string | null
  hideTokenIntervals?: boolean
  enableTimePricing?: boolean
  enableOfficialPeakAutoFill?: boolean
  enableTierMultipliers?: boolean
  enableCurrencyPricing?: boolean
  enableVideoPricing?: boolean
  fetchModelDefaultPricing?: (model: string) => Promise<ModelDefaultPricing>
}>(), {
  hideTokenIntervals: false,
  enableTimePricing: false,
  enableOfficialPeakAutoFill: true,
  enableTierMultipliers: false,
  enableCurrencyPricing: true,
  enableVideoPricing: true,
})

const emit = defineEmits<{
  update: [entry: PricingFormEntry]
  remove: []
}>()

// Collapse state: entries with existing models default to collapsed
const collapsed = ref(props.entry.models.length > 0)

// Price inputs: quiet labels; section-level fields (a single default price) read as a heading.
const fieldUi = { label: 'font-normal text-muted', container: 'mt-0.5' }
const sectionFieldUi = { label: 'text-highlighted', hint: 'text-dimmed', container: 'mt-1.5' }

const effectiveCurrency = computed<PricingCurrency>(() =>
  props.enableCurrencyPricing && props.entry.pricing_currency === 'CNY' ? 'CNY' : 'USD',
)
const currencySymbol = computed(() => (effectiveCurrency.value === 'CNY' ? '¥' : '$'))
const cnyRatePlaceholder = computed(() => {
  const chRate = props.channelCnyExchangeRate
  if (chRate != null && chRate !== '' && Number(chRate) > 0) {
    return `${chRate}`
  }
  return `${DEFAULT_DOMESTIC_CNY_EXCHANGE_RATE}`
})
const effectiveVideoPricing = computed<VideoPricingFormEntry>(() =>
  props.entry.video_pricing ?? createDefaultVideoPricingForm(),
)

const currencyOptions = computed(() => [
  { value: 'USD', label: 'USD ($)' },
  { value: 'CNY', label: 'CNY (¥)' },
])

const videoUnitOptions = computed(() => [
  { value: 'per_second', label: t('admin.channels.form.videoUnitPerSecond') },
  { value: 'per_request', label: t('admin.channels.form.videoUnitPerRequest') },
])

const audioConditionOptions = computed(() => [
  { value: 'any', label: t('admin.channels.form.videoAudioAny') },
  { value: 'false', label: t('admin.channels.form.videoAudioWithout') },
  { value: 'true', label: t('admin.channels.form.videoAudioWith') },
])

const mediaPresets = computed(() => {
  if (!props.enableCurrencyPricing) return []
  if (props.entry.billing_mode === 'video' && !props.enableVideoPricing) return []
  return DOMESTIC_MEDIA_PRESETS.filter(preset => preset.billing_mode === props.entry.billing_mode)
})

const billingModeOptions = computed(() => {
  const options = [
    { value: 'token', label: t('admin.channels.billingMode.token') },
    { value: 'per_request', label: t('admin.channels.billingMode.perRequest') },
    { value: 'image', label: t('admin.channels.billingMode.image') },
  ]
  if (props.enableVideoPricing) {
    options.push({ value: 'video', label: t('admin.channels.billingMode.video') })
  }
  return options
})

const billingModeLabel = computed(() => {
  const opt = billingModeOptions.value.find(o => o.value === props.entry.billing_mode)
  return opt ? opt.label : props.entry.billing_mode
})

const maxReasoningEffortMultiplierPlaceholder = computed(() =>
  props.entry.models.some(model => /fable(?:-5-1|-5\.1|5\.1|51)(?!\d)/i.test(model))
    ? t('admin.channels.form.fable51DefaultMaxReasoningMultiplier')
    : t('admin.channels.form.multiplierPlaceholder')
)

function emitField(field: keyof PricingFormEntry, value: string) {
  emit('update', { ...props.entry, [field]: value === '' ? null : value })
}

function onBillingModeChange(mode: BillingMode) {
  emit('update', {
    ...props.entry,
    billing_mode: mode,
    intervals: [],
    time_pricing: { ...props.entry.time_pricing, periods: [] },
    video_pricing: mode === 'video' ? createDefaultVideoPricingForm() : undefined,
  })
}

function onCurrencyChange(currency: PricingCurrency) {
  emit('update', {
    ...props.entry,
    pricing_currency: currency,
    cny_exchange_rate: currency === 'CNY' ? (props.entry.cny_exchange_rate ?? null) : null,
  })
}

function updateVideoPricingField<K extends keyof VideoPricingFormEntry>(field: K, value: VideoPricingFormEntry[K] | string) {
  const vp = effectiveVideoPricing.value
  emit('update', {
    ...props.entry,
    video_pricing: {
      ...vp,
      [field]: value === '' ? null : value,
    },
  })
}

function addVideoDurationTier() {
  const vp = effectiveVideoPricing.value
  const tiers = [...vp.duration_tiers]
  tiers.push({
    resolution: tiers.length === 0 ? '720p' : '1080p',
    duration_seconds: 5,
    with_audio: 'any',
    price: null,
    unit: 'per_request',
  })
  emit('update', {
    ...props.entry,
    video_pricing: { ...vp, duration_tiers: tiers },
  })
}

function updateVideoDurationTier<K extends keyof VideoDurationTierFormEntry>(
  index: number,
  field: K,
  value: VideoDurationTierFormEntry[K] | string,
) {
  const vp = effectiveVideoPricing.value
  const tiers = vp.duration_tiers.map((tier, idx) =>
    idx === index ? { ...tier, [field]: value === '' ? null : value } : tier,
  )
  emit('update', {
    ...props.entry,
    video_pricing: { ...vp, duration_tiers: tiers },
  })
}

function removeVideoDurationTier(index: number) {
  const vp = effectiveVideoPricing.value
  const tiers = vp.duration_tiers.filter((_tier, idx) => idx !== index)
  emit('update', {
    ...props.entry,
    video_pricing: { ...vp, duration_tiers: tiers },
  })
}

function applyMediaPreset(preset: DomesticMediaPreset) {
  const nextModels = props.entry.models.length > 0 ? props.entry.models : [...preset.models]
  const intervals: IntervalFormEntry[] = preset.intervals.map((iv, idx) => ({
    min_tokens: 0,
    max_tokens: null,
    tier_label: iv.tier_label,
    input_price: null,
    output_price: null,
    cache_write_price: null,
    cache_write_1h_price: null,
    cache_write_12h_price: null,
    cache_read_price: null,
    input_multiplier: null,
    output_multiplier: null,
    cache_write_multiplier: null,
    cache_read_multiplier: null,
    per_request_price: iv.per_request_price,
    sort_order: idx,
  }))
  emit('update', {
    ...props.entry,
    models: nextModels,
    billing_mode: preset.billing_mode,
    pricing_currency: preset.pricing_currency,
    per_request_price: preset.per_request_price,
    intervals,
    video_pricing: preset.video_pricing
      ? {
          ...preset.video_pricing,
          duration_tiers: preset.video_pricing.duration_tiers.map(tier => ({ ...tier })),
        }
      : undefined,
  })
}

function addInterval() {
  const intervals = [...(props.entry.intervals || [])]
  intervals.push({
    min_tokens: 0, max_tokens: null, tier_label: '',
    input_price: null, output_price: null, cache_write_price: null,
    cache_write_1h_price: null, cache_write_12h_price: null,
    cache_read_price: null, per_request_price: null,
    input_multiplier: null, output_multiplier: null,
    cache_write_multiplier: null, cache_read_multiplier: null,
    sort_order: intervals.length
  })
  emit('update', { ...props.entry, intervals })
}

function addMediaTier() {
  const intervals = [...(props.entry.intervals || [])]
  const labels = props.entry.billing_mode === 'video'
    ? ['480p', '720p', '1080p']
    : ['1K', '2K', '4K', 'HD']
  intervals.push({
    min_tokens: 0, max_tokens: null, tier_label: labels[intervals.length] || '',
    input_price: null, output_price: null, cache_write_price: null,
    cache_write_1h_price: null, cache_write_12h_price: null,
    cache_read_price: null, per_request_price: null,
    input_multiplier: null, output_multiplier: null,
    cache_write_multiplier: null, cache_read_multiplier: null,
    sort_order: intervals.length
  })
  emit('update', { ...props.entry, intervals })
}

function updateInterval(idx: number, updated: IntervalFormEntry) {
  const intervals = [...(props.entry.intervals || [])]
  intervals[idx] = updated
  emit('update', { ...props.entry, intervals })
}

function removeInterval(idx: number) {
  const intervals = [...(props.entry.intervals || [])]
  intervals.splice(idx, 1)
  emit('update', { ...props.entry, intervals })
}

let isUnmounted = false
let defaultPricingLookupSeq = 0

onUnmounted(() => {
  isUnmounted = true
  defaultPricingLookupSeq++
})

async function onModelsUpdate(newModels: string[]) {
  const seq = ++defaultPricingLookupSeq
  const expectedUid = props.entry._uid
  const oldModels = props.entry.models
  emit('update', { ...props.entry, models: newModels })

  // 只在新增模型且当前无价格时自动填充
  const addedModels = newModels.filter(m => !oldModels.includes(m))
  if (addedModels.length === 0) return

  // 检查是否所有价格字段都为空（含视频时长层级与输入图片/参考视频定价）
  const hasConfiguredPrices = (e: PricingFormEntry): boolean =>
    e.input_price != null || e.output_price != null ||
    e.cache_write_price != null || e.cache_write_1h_price != null || e.cache_write_12h_price != null || e.cache_read_price != null ||
    e.per_request_price != null || (e.intervals?.length ?? 0) > 0 ||
    (e.video_pricing?.duration_tiers?.some(tier => tier.price != null && tier.price !== '') ?? false) ||
    (e.video_pricing?.input_image_price != null && e.video_pricing.input_image_price !== '') ||
    Object.keys(e.video_pricing?.input_video_prices ?? {}).length > 0
  if (hasConfiguredPrices(props.entry)) return

  // 查询第一个新增模型的默认价格
  try {
    const fetchPricing = props.fetchModelDefaultPricing ?? channelsAPI.getModelDefaultPricing
    const result = await fetchPricing(addedModels[0])
    if (isUnmounted || seq !== defaultPricingLookupSeq) return
    if (expectedUid !== undefined && props.entry._uid !== expectedUid) return
    const current = props.entry
    if (hasConfiguredPrices(current)) return
    if (result.found) {
      if (
        props.enableCurrencyPricing &&
        result.is_domestic &&
        result.cny_pricing &&
        (result.billing_mode !== 'video' || props.enableVideoPricing)
      ) {
        const cny = result.cny_pricing
        const nextMode = result.billing_mode || current.billing_mode
        const nextTimePricing =
          nextMode === 'token' &&
          props.enableTimePricing &&
          props.enableOfficialPeakAutoFill &&
          current.time_pricing.periods.length === 0 &&
          result.official_time_pricing
            ? apiTimePricingToForm(result.official_time_pricing)
            : current.time_pricing
        emit('update', {
          ...current,
          models: newModels,
          billing_mode: nextMode,
          pricing_currency: 'CNY',
          input_price: perTokenToMTok(cny.input_price ?? null),
          output_price: perTokenToMTok(cny.output_price ?? null),
          cache_write_price: perTokenToMTok(cny.cache_write_price ?? null),
          cache_read_price: perTokenToMTok(cny.cache_read_price ?? null),
          image_input_price: perTokenToMTok(cny.image_input_price ?? null),
          image_output_price: perTokenToMTok(cny.image_output_price ?? null),
          per_request_price: cny.per_request_price ?? null,
          intervals: cny.intervals?.length ? apiIntervalsToForm(cny.intervals) : current.intervals,
          time_pricing: nextTimePricing,
          video_pricing: nextMode === 'video' ? apiVideoPricingToForm(cny.video_pricing) : current.video_pricing,
        })
        return
      }
      emit('update', {
        ...current,
        models: newModels,
        pricing_currency: 'USD',
        cny_exchange_rate: null,
        input_price: perTokenToMTok(result.input_price ?? null),
        output_price: perTokenToMTok(result.output_price ?? null),
        cache_write_price: perTokenToMTok(result.cache_write_price ?? null),
        cache_write_1h_price: perTokenToMTok(result.cache_write_1h_price ?? null),
        cache_write_12h_price: perTokenToMTok(result.cache_write_12h_price ?? null),
        cache_read_price: perTokenToMTok(result.cache_read_price ?? null),
        image_input_price: perTokenToMTok(result.image_input_price ?? null),
        image_output_price: perTokenToMTok(result.image_output_price ?? null),
        max_reasoning_effort_multiplier: result.max_reasoning_effort_multiplier ?? null,
      })
    }
  } catch {
    // 查询失败不影响用户操作
  }
}
</script>

<style scoped>
.pricing-default-grid {
  grid-template-columns: repeat(auto-fit, minmax(8rem, 1fr));
}
</style>

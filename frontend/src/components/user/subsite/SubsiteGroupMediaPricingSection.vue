<template>
  <UCollapsible
    v-model:open="expanded"
    :unmount-on-hide="false"
    class="rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5"
    data-testid="self-operated-group-media-pricing"
  >
    <button
      type="button"
      class="flex w-full items-center justify-between gap-2 text-left"
      data-testid="self-operated-group-media-pricing-toggle"
    >
      <div class="flex min-w-0 items-center gap-2">
        <UIcon
          name="i-kubai-chevron-right"
          class="size-4 shrink-0 text-dimmed transition-transform duration-200"
          :class="{ 'rotate-90': expanded }"
        />
        <span class="text-xs font-medium text-highlighted">
          {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.title') }}
        </span>
        <UBadge
          v-if="configuredCount > 0"
          :label="t('subsiteAdmin.selfOperated.groups.mediaPricing.configuredCount', { count: configuredCount })"
          color="primary"
          variant="subtle"
          size="xs"
        />
      </div>
      <span class="hidden text-xs text-muted sm:inline">
        {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.subtitle') }}
      </span>
    </button>

    <template #content>
      <div class="mt-3 space-y-4 border-t border-default pt-3">
        <!-- Image Generation Permission & Independent Rate -->
        <div class="space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <h5 class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.imageControlsTitle') }}
            </h5>
          </div>
          <div class="space-y-2">
            <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default/70 px-3 py-2">
              <div class="flex min-w-0 items-center gap-1">
                <p class="text-xs font-medium text-default">
                  {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.allowImageGeneration') }}
                </p>
                <HelpTooltip
                  trigger="auto"
                  :content="t('subsiteAdmin.selfOperated.groups.mediaPricing.allowImageGenerationHint')"
                  :aria-label="t('subsiteAdmin.selfOperated.groups.mediaPricing.allowImageGeneration')"
                />
              </div>
              <USwitch
                :model-value="Boolean(modelValue.allow_image_generation)"
                data-testid="self-operated-group-allow-image-switch"
                @update:model-value="toggleAllowImageGeneration(Boolean($event))"
              />
            </div>

            <div
              v-if="platform === 'gemini'"
              class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default/70 px-3 py-2"
            >
              <div class="flex min-w-0 items-center gap-1">
                <p class="text-xs font-medium text-default">
                  {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.allowBatchImageGeneration') }}
                </p>
                <HelpTooltip
                  trigger="auto"
                  :content="t('subsiteAdmin.selfOperated.groups.mediaPricing.allowBatchImageGenerationHint')"
                  :aria-label="t('subsiteAdmin.selfOperated.groups.mediaPricing.allowBatchImageGeneration')"
                />
              </div>
              <USwitch
                :model-value="Boolean(modelValue.allow_batch_image_generation)"
                :disabled="!modelValue.allow_image_generation"
                data-testid="self-operated-group-allow-batch-image-switch"
                @update:model-value="emitBoolField('allow_batch_image_generation', Boolean($event))"
              />
            </div>

            <div class="space-y-2 rounded-lg border border-default bg-default/70 px-3 py-2">
              <div class="flex items-center justify-between gap-3">
                <div class="flex min-w-0 items-center gap-1">
                  <p class="text-xs font-medium text-default">
                    {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.imageRateIndependent') }}
                  </p>
                  <HelpTooltip
                    trigger="auto"
                    :content="t('subsiteAdmin.selfOperated.groups.mediaPricing.imageRateIndependentHint')"
                    :aria-label="t('subsiteAdmin.selfOperated.groups.mediaPricing.imageRateIndependent')"
                  />
                </div>
                <USwitch
                  :model-value="Boolean(modelValue.image_rate_independent)"
                  data-testid="self-operated-group-image-rate-independent-switch"
                  @update:model-value="emitBoolField('image_rate_independent', Boolean($event))"
                />
              </div>
              <UFormField
                v-if="modelValue.image_rate_independent"
                :label="t('subsiteAdmin.selfOperated.groups.mediaPricing.imageRateMultiplier')"
                size="xs"
              >
                <UInput
                  :model-value="modelValue.image_rate_multiplier ?? '1'"
                  type="text"
                  inputmode="decimal"
                  size="sm"
                  class="w-full"
                  placeholder="1"
                  data-testid="self-operated-group-image-rate-multiplier-input"
                  @update:model-value="emitField('image_rate_multiplier', String($event ?? ''))"
                />
              </UFormField>
            </div>
          </div>
        </div>

        <!-- Image Pricing (1K / 2K / 4K) -->
        <div class="space-y-2 border-t border-default pt-3">
          <div class="flex items-center justify-between gap-2">
            <h5 class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.imageTitle') }}
            </h5>
            <span class="text-[11px] text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.imageHint') }}
            </span>
          </div>
          <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            <UFormField :label="t('subsiteAdmin.selfOperated.groups.mediaPricing.image1k')" size="xs">
              <UInput
                :model-value="modelValue.image_price_1k"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                :placeholder="imagePlaceholders.p1k"
                data-testid="self-operated-group-image-1k"
                @update:model-value="emitField('image_price_1k', String($event ?? ''))"
              />
            </UFormField>
            <UFormField :label="t('subsiteAdmin.selfOperated.groups.mediaPricing.image2k')" size="xs">
              <UInput
                :model-value="modelValue.image_price_2k"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                :placeholder="imagePlaceholders.p2k"
                data-testid="self-operated-group-image-2k"
                @update:model-value="emitField('image_price_2k', String($event ?? ''))"
              />
            </UFormField>
            <UFormField :label="t('subsiteAdmin.selfOperated.groups.mediaPricing.image4k')" size="xs">
              <UInput
                :model-value="modelValue.image_price_4k"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                :placeholder="imagePlaceholders.p4k"
                data-testid="self-operated-group-image-4k"
                @update:model-value="emitField('image_price_4k', String($event ?? ''))"
              />
            </UFormField>
          </div>
        </div>

        <!-- Default Video Pricing (480p / 720p / 1080p per second) -->
        <div class="space-y-2 border-t border-default pt-3">
          <div class="flex items-center justify-between gap-2">
            <h5 class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.videoDefaultTitle') }}
            </h5>
            <span class="text-[11px] text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.videoDefaultHint') }}
            </span>
          </div>
          <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
            <UFormField label="480p" size="xs">
              <UInput
                :model-value="modelValue.video_price_480p"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                placeholder="0.05"
                data-testid="self-operated-group-video-480p"
                @update:model-value="emitField('video_price_480p', String($event ?? ''))"
              />
            </UFormField>
            <UFormField label="720p" size="xs">
              <UInput
                :model-value="modelValue.video_price_720p"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                placeholder="0.07"
                data-testid="self-operated-group-video-720p"
                @update:model-value="emitField('video_price_720p', String($event ?? ''))"
              />
            </UFormField>
            <UFormField label="1080p" size="xs">
              <UInput
                :model-value="modelValue.video_price_1080p"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full"
                placeholder="0.14"
                data-testid="self-operated-group-video-1080p"
                @update:model-value="emitField('video_price_1080p', String($event ?? ''))"
              />
            </UFormField>
          </div>
        </div>

        <!-- Per-Model Video Pricing (mainstream domestic + custom models) -->
        <div class="space-y-2.5 border-t border-default pt-3">
          <div class="flex items-center gap-1">
            <h5 class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.mediaPricing.videoModelTitle') }}
            </h5>
            <HelpTooltip
              trigger="auto"
              :content="t('subsiteAdmin.selfOperated.groups.mediaPricing.videoModelHint')"
              :aria-label="t('subsiteAdmin.selfOperated.groups.mediaPricing.videoModelTitle')"
            />
          </div>

          <!-- Quick-add mainstream domestic video models -->
          <div class="flex flex-wrap items-center gap-1.5" data-testid="self-operated-video-model-presets">
            <UButton
              v-for="preset in domesticVideoPresets"
              :key="preset.family"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-kubai-plus"
              :disabled="preset.family in modelValue.video_model_prices"
              :data-testid="`self-operated-video-preset-${preset.family}`"
              :label="preset.label"
              @click="addVideoModelPreset(preset)"
            />
          </div>

          <!-- Custom model add row -->
          <div class="flex items-center gap-2">
            <UInput
              v-model.trim="customModelName"
              size="sm"
              class="flex-1"
              :placeholder="t('subsiteAdmin.selfOperated.groups.mediaPricing.customModelPlaceholder')"
              data-testid="self-operated-video-custom-model-input"
              @keydown.enter.prevent="addCustomVideoModel"
            />
            <UButton
              size="sm"
              color="neutral"
              variant="subtle"
              icon="i-kubai-plus"
              :disabled="!customModelName.trim()"
              :label="t('common.add')"
              data-testid="self-operated-video-custom-model-add"
              @click="addCustomVideoModel"
            />
          </div>

          <!-- Configured per-model rows -->
          <div v-if="videoModelEntries.length > 0" class="space-y-2">
            <div
              v-for="item in videoModelEntries"
              :key="item.family"
              class="space-y-2 rounded-lg bg-default p-2.5 ring ring-inset ring-default"
              :data-testid="`self-operated-video-model-row-${item.family}`"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="truncate font-mono text-xs font-medium text-highlighted">
                  {{ item.family }}
                </span>
                <UButton
                  icon="i-kubai-trash"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  :aria-label="t('common.remove')"
                  @click="removeVideoModel(item.family)"
                />
              </div>
              <div class="grid grid-cols-3 gap-2">
                <UFormField
                  v-for="res in item.resolutions"
                  :key="res"
                  :label="res"
                  size="xs"
                >
                  <UInput
                    :model-value="String(item.tiers[res] ?? '')"
                    type="number"
                    min="0"
                    step="any"
                    size="sm"
                    class="w-full"
                    placeholder="—"
                    @update:model-value="updateVideoModelTier(item.family, res, String($event ?? ''))"
                  />
                </UFormField>
              </div>
            </div>
          </div>
        </div>

        <!-- MiniMax-H3 dedicated pricing when platform === 'minimax' -->
        <MiniMaxH3PricingFields
          v-if="platform === 'minimax'"
          :model-value="minimaxH3Value"
          @update:model-value="updateMiniMaxH3($event)"
        />
      </div>
    </template>
  </UCollapsible>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import MiniMaxH3PricingFields from '@/components/group/MiniMaxH3PricingFields.vue'
import type { MiniMaxH3Pricing } from '@/components/group/miniMaxH3Pricing'
import { getImagePricePlaceholder } from '@/views/admin/groupsImagePricing'

const MINIMAX_H3_FAMILY = 'minimax-h3'

export interface SubsiteGroupMediaPricingForm {
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: string
  image_price_1k: string
  image_price_2k: string
  image_price_4k: string
  video_price_480p: string
  video_price_720p: string
  video_price_1080p: string
  video_model_prices: Record<string, Record<string, string>>
}

interface DomesticVideoModelPreset {
  family: string
  label: string
  tiers: Record<string, string>
}

const props = defineProps<{
  platform: string
  modelValue: SubsiteGroupMediaPricingForm
}>()

const emit = defineEmits<{
  'update:modelValue': [value: SubsiteGroupMediaPricingForm]
}>()

const { t } = useI18n()
const customModelName = ref('')

const configuredCount = computed(() => {
  const v = props.modelValue
  let count = 0
  if (v.allow_image_generation) count++
  if (v.allow_batch_image_generation) count++
  if (v.image_rate_independent) count++
  for (const field of [
    v.image_price_1k,
    v.image_price_2k,
    v.image_price_4k,
    v.video_price_480p,
    v.video_price_720p,
    v.video_price_1080p,
  ]) {
    if (field.trim() !== '') count++
  }
  count += Object.keys(v.video_model_prices).length
  return count
})

const expanded = ref(configuredCount.value > 0)
watch(
  () => configuredCount.value,
  (next, prev) => {
    if (prev === 0 && next > 0) {
      expanded.value = true
    }
  },
)

const imagePlaceholders = computed(() => ({
  p1k: getImagePricePlaceholder(props.platform, 'image_price_1k'),
  p2k: getImagePricePlaceholder(props.platform, 'image_price_2k'),
  p4k: getImagePricePlaceholder(props.platform, 'image_price_4k'),
}))

const domesticVideoPresets = computed<DomesticVideoModelPreset[]>(() => {
  const presets: DomesticVideoModelPreset[] = [
    {
      family: 'kling-v2',
      label: t('subsiteAdmin.selfOperated.groups.mediaPricing.presets.kling'),
      tiers: { '720p': '0.056', '1080p': '0.098' },
    },
    {
      family: 'hailuo-02',
      label: t('subsiteAdmin.selfOperated.groups.mediaPricing.presets.hailuo'),
      tiers: { '768p': '0.049', '1080p': '0.084' },
    },
    {
      family: 'doubao-seedance-1-0-pro',
      label: t('subsiteAdmin.selfOperated.groups.mediaPricing.presets.seedance'),
      tiers: { '480p': '0.035', '720p': '0.070', '1080p': '0.126' },
    },
    {
      family: 'wan2.1-t2v',
      label: t('subsiteAdmin.selfOperated.groups.mediaPricing.presets.wan'),
      tiers: { '480p': '0.034', '720p': '0.056', '1080p': '0.098' },
    },
    {
      family: 'cogvideox-3',
      label: t('subsiteAdmin.selfOperated.groups.mediaPricing.presets.cogvideox'),
      tiers: { '720p': '0.070', '1080p': '0.140' },
    },
    {
      family: 'grok-imagine-video',
      label: 'Grok Imagine Video',
      tiers: { '480p': '0.05', '720p': '0.07', '1080p': '0.25' },
    },
  ]
  return presets
})

const videoModelEntries = computed(() =>
  Object.entries(props.modelValue.video_model_prices)
    .filter(([family]) => family !== MINIMAX_H3_FAMILY)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([family, tiers]) => {
      const baseResolutions = family.startsWith('hailuo') ? ['768p', '1080p', 'per_second'] : ['480p', '720p', '1080p']
      const extraKeys = Object.keys(tiers).filter(k => !baseResolutions.includes(k))
      return {
        family,
        tiers,
        resolutions: [...baseResolutions, ...extraKeys],
      }
    }),
)

const minimaxH3Value = computed<MiniMaxH3Pricing>(() => {
  const result: MiniMaxH3Pricing = {}
  const raw = props.modelValue.video_model_prices[MINIMAX_H3_FAMILY]
  if (!raw) return result
  const out: Record<string, number | string | null> = {}
  for (const [k, v] of Object.entries(raw)) {
    const trimmed = String(v ?? '').trim()
    if (trimmed === '') {
      out[k] = null
      continue
    }
    const n = Number(trimmed)
    out[k] = Number.isFinite(n) && n >= 0 ? n : trimmed
  }
  if (Object.keys(out).length > 0) {
    result[MINIMAX_H3_FAMILY] = out
  }
  return result
})

type SubsiteMediaStringField =
  | 'image_rate_multiplier'
  | 'image_price_1k'
  | 'image_price_2k'
  | 'image_price_4k'
  | 'video_price_480p'
  | 'video_price_720p'
  | 'video_price_1080p'

type SubsiteMediaBoolField =
  | 'allow_image_generation'
  | 'allow_batch_image_generation'
  | 'image_rate_independent'

function emitField(field: SubsiteMediaStringField, value: string) {
  emit('update:modelValue', { ...props.modelValue, [field]: value })
}

function emitBoolField(field: SubsiteMediaBoolField, value: boolean) {
  emit('update:modelValue', { ...props.modelValue, [field]: value })
}

function toggleAllowImageGeneration(enabled: boolean) {
  emit('update:modelValue', {
    ...props.modelValue,
    allow_image_generation: enabled,
    allow_batch_image_generation: enabled ? Boolean(props.modelValue.allow_batch_image_generation) : false,
  })
}

function addVideoModelPreset(preset: DomesticVideoModelPreset) {
  if (preset.family in props.modelValue.video_model_prices) return
  emit('update:modelValue', {
    ...props.modelValue,
    video_model_prices: {
      ...props.modelValue.video_model_prices,
      [preset.family]: { ...preset.tiers },
    },
  })
}

function addCustomVideoModel() {
  const key = customModelName.value.trim().toLowerCase()
  if (!key) return
  if (!(key in props.modelValue.video_model_prices)) {
    emit('update:modelValue', {
      ...props.modelValue,
      video_model_prices: {
        ...props.modelValue.video_model_prices,
        [key]: { '480p': '', '720p': '', '1080p': '' },
      },
    })
  }
  customModelName.value = ''
}

function removeVideoModel(family: string) {
  const next = { ...props.modelValue.video_model_prices }
  delete next[family]
  emit('update:modelValue', { ...props.modelValue, video_model_prices: next })
}

function updateVideoModelTier(family: string, tier: string, value: string) {
  const current = props.modelValue.video_model_prices[family] ?? {}
  emit('update:modelValue', {
    ...props.modelValue,
    video_model_prices: {
      ...props.modelValue.video_model_prices,
      [family]: {
        ...current,
        [tier]: value,
      },
    },
  })
}

function updateMiniMaxH3(nextH3: MiniMaxH3Pricing) {
  const next = { ...props.modelValue.video_model_prices }
  const h3Entry = nextH3?.[MINIMAX_H3_FAMILY]
  if (!h3Entry || Object.keys(h3Entry).length === 0) {
    delete next[MINIMAX_H3_FAMILY]
  } else {
    const strTiers: Record<string, string> = {}
    for (const [k, v] of Object.entries(h3Entry)) {
      strTiers[k] = v == null ? '' : String(v)
    }
    next[MINIMAX_H3_FAMILY] = strTiers
  }
  emit('update:modelValue', { ...props.modelValue, video_model_prices: next })
}
</script>

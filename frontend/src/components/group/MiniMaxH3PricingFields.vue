<template>
  <section class="space-y-4 border-t border-default pt-4">
    <div class="inline-flex items-center">
      <UCheckbox
        :model-value="settings.enabled"
        label="MiniMax-H3"
        data-testid="h3-enable"
        @update:model-value="update({ enabled: $event === true })"
      />
      <HelpTooltip trigger="auto" width-class="w-72" :content="copy.hint" aria-label="MiniMax-H3" />
    </div>
    <div v-if="settings.enabled" class="grid gap-4 sm:grid-cols-2">
      <UFormField :label="copy.mode">
        <USelect
          :model-value="settings.mode"
          :items="modeItems"
          class="w-full"
          data-testid="h3-mode"
          @update:model-value="update({ mode: $event as MiniMaxH3PricingMode })"
        />
      </UFormField>
      <UFormField v-if="settings.mode === 'per_request'" :label="copy.seconds">
        <USelect
          :model-value="settings.seconds"
          :items="secondsItems"
          class="w-full"
          data-testid="h3-seconds"
          @update:model-value="update({ seconds: Number($event) })"
        />
      </UFormField>
      <HintFormField
        :label="settings.mode === 'per_second' ? copy.pricePerSecond : copy.pricePerRequest"
        :hint="copy.billing"
        hint-width-class="w-72"
        required
        class="sm:col-span-2"
      >
        <UInput
          type="number"
          min="0"
          step="any"
          required
          class="w-full sm:w-1/2"
          :model-value="String(settings.price ?? '')"
          data-testid="h3-price"
          @update:model-value="update({ price: $event })"
        />
      </HintFormField>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import {
  readMiniMaxH3Price,
  writeMiniMaxH3Price,
  type MiniMaxH3Pricing,
  type MiniMaxH3PricingMode
} from './miniMaxH3Pricing'

const props = defineProps<{ modelValue: MiniMaxH3Pricing }>()
const emit = defineEmits<{ 'update:modelValue': [value: MiniMaxH3Pricing] }>()
const { locale } = useI18n()
const settings = computed(() => readMiniMaxH3Price(props.modelValue))
const copy = computed(() =>
  locale.value.startsWith('zh')
    ? {
        hint: '用于支持 OpenAI /v1/videos（JSON 或 multipart）的 MiniMax-H3 中转上游，需配置非 Coding 账号与自定义服务地址。',
        mode: '计价方式',
        perSecond: '按请求生成秒数（1–30s）',
        flatPerRequest: '按次统一计价（不限时长，最长 30s）',
        perRequest: '按固定时长每次（1–30s）',
        pricePerSecond: '基础价（余额 / 秒）',
        pricePerRequest: '基础价（余额 / 次）',
        seconds: '每次固定生成秒数',
        billing:
          '沿用视频倍率，按实际选中的分组冻结价格。失败不收费，完成只结算一次；按固定时长计费仅接受所选时长。'
      }
    : {
        hint: 'For a MiniMax-H3 relay implementing OpenAI /v1/videos (JSON or multipart). Requires a non-Coding account and a custom base URL.',
        mode: 'Pricing mode',
        perSecond: 'Per requested second (1-30s)',
        flatPerRequest: 'Flat per request (any duration up to 30s)',
        perRequest: 'Per fixed-duration request (1-30s)',
        pricePerSecond: 'Base price (balance / second)',
        pricePerRequest: 'Base price (balance / request)',
        seconds: 'Fixed request duration (seconds)',
        billing:
          'Uses the video multiplier and freezes the selected group price. Failed tasks do not charge; successful tasks settle once. Fixed-duration pricing accepts only the selected duration.'
      }
)
const modeItems = computed(() => [
  { label: copy.value.perSecond, value: 'per_second' },
  { label: copy.value.flatPerRequest, value: 'flat_per_request' },
  { label: copy.value.perRequest, value: 'per_request' }
])
const secondsItems = Array.from({ length: 30 }, (_, i) => ({ label: String(i + 1), value: i + 1 }))
function update(change: Partial<ReturnType<typeof readMiniMaxH3Price>>) {
  emit('update:modelValue', writeMiniMaxH3Price(props.modelValue, { ...settings.value, ...change }))
}
</script>

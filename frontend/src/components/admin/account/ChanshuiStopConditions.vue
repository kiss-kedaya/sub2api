<template>
  <div class="space-y-3 rounded-lg border border-gray-300 p-3 dark:border-dark-600" :data-testid="`${testIdPrefix}-stop-conditions`">
    <div class="text-sm font-medium">{{ label('stopConditions') }}</div>
    <label class="block text-xs">
      {{ label('stopMatch') }}
      <Select :model-value="condition.match" :options="matchOptions" :aria-label="label('stopMatch')" @update:model-value="setMatch" />
    </label>
    <label v-if="condition.rules.some(rule => rule.type === 'fingerprint_mismatch')" class="block text-xs">
      {{ label('expectedModel') }}
      <UInput class="mt-1 w-full" :model-value="condition.expected_model" :placeholder="model"
        @update:model-value="emit('update:modelValue', { ...condition, expected_model: String($event ?? '') })" />
    </label>
    <div v-for="(rule, index) in condition.rules" :key="index" class="space-y-2 border-t border-gray-200 pt-3 dark:border-dark-600" :data-testid="`${testIdPrefix}-stop-rule`">
      <div class="flex items-center gap-2">
        <Select class="min-w-0 flex-1" :model-value="rule.type" :options="ruleOptions" :aria-label="label('stopRuleType')" @update:model-value="setType(index, $event)" />
        <UButton color="neutral" variant="ghost" icon="i-lucide-trash-2" :disabled="condition.rules.length === 1" :label="t('common.delete')" @click="remove(index)" />
      </div>
      <label v-if="rule.type === 'probe_failed'" class="block text-xs">
        {{ label('minimumFailedProbes') }}
        <UInput type="number" class="mt-1 w-full" min="1" :max="maxFailedProbes" step="1" :model-value="rule.min_failed == null ? '1' : String(rule.min_failed)" :data-testid="`${testIdPrefix}-min-failed`"
          @update:model-value="setMinFailed(index, String($event ?? ''))" />
      </label>
      <label v-if="rule.type === 'total_score_below'" class="block text-xs">
        {{ label('minimumTotal') }}
        <UInput type="number" class="mt-1 w-full" min="0" max="100" step="0.1" :model-value="rule.threshold == null ? '' : String(rule.threshold)" :data-testid="`${testIdPrefix}-score-threshold`"
          @update:model-value="setThreshold(index, String($event ?? ''))" />
      </label>
      <div v-if="rule.type === 'section_status'" class="grid gap-2 sm:grid-cols-2">
        <Select :model-value="rule.section" :options="sectionOptions" :aria-label="label('stopSection')" @update:model-value="setSection(index, $event)" />
        <UInput class="w-full" :model-value="rule.status" :placeholder="label('stopStatusPlaceholder')"
          @update:model-value="patch(index, { status: String($event ?? '') })" />
      </div>
    </div>
    <UButton color="neutral" variant="outline" size="xs" icon="i-lucide-plus" :disabled="condition.rules.length >= 10" :label="label('addStopRule')" @click="add" />
    <p class="text-xs text-gray-500">{{ label(mode === 'probe' ? 'probeStopConditionHint' : 'stopConditionHint') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import type { ChanshuiStopCondition, ChanshuiStopRule } from '@/types'
import { defaultStopConditionFor } from '@/utils/scheduledTestQuality'
const props = withDefaults(
  defineProps<{
    modelValue?: ChanshuiStopCondition
    model: string
    i18nPrefix?: string
    allowedSections?: readonly string[]
    testIdPrefix?: string
    mode?: 'chanshui' | 'probe'
    probeCount?: number
  }>(),
  {
    i18nPrefix: 'admin.scheduledTests',
    allowedSections: () => ['tools', 'web', 'cache', 'hidden', 'knowledge'],
    testIdPrefix: 'chanshui',
    mode: 'chanshui',
    probeCount: 1,
  },
)
const emit = defineEmits<{ (event: 'update:modelValue', value: ChanshuiStopCondition): void }>()
const { t } = useI18n()
const label = (key: string) => t(`${props.i18nPrefix}.${key}`)
const condition = computed(() => props.modelValue || defaultStopConditionFor(props.mode))
const matchOptions = computed(() => [{ value: 'any', label: label('matchAny') }, { value: 'all', label: label('matchAll') }])
const ruleOptions = computed(() => props.mode === 'probe'
  ? [
      { value: 'probe_failed', label: label('probeFailed') },
      { value: 'total_score_below', label: label('totalBelow') },
    ]
  : [
      { value: 'fingerprint_mismatch', label: label('fingerprintMismatch') },
      { value: 'total_score_below', label: label('totalBelow') },
      { value: 'section_status', label: label('sectionStatusEquals') },
    ])
const supportedSections = computed(() => (props.allowedSections.length ? props.allowedSections : ['tools', 'web', 'cache', 'hidden', 'knowledge']))
const sectionOptions = computed(() => supportedSections.value.map(value => ({ value, label: label(`sections.${value}`) })))
const maxFailedProbes = computed(() => Math.max(1, props.probeCount))
function setMatch(value: unknown) { if (value === 'any' || value === 'all') emit('update:modelValue', { ...condition.value, match: value }) }
function patch(index: number, value: Partial<ChanshuiStopRule>) {
  emit('update:modelValue', { ...condition.value, rules: condition.value.rules.map((rule, i) => i === index ? { ...rule, ...value } : { ...rule }) })
}
function setType(index: number, value: unknown) {
  const allowed = props.mode === 'probe'
    ? ['probe_failed', 'total_score_below']
    : ['fingerprint_mismatch', 'total_score_below', 'section_status']
  if (typeof value !== 'string' || !allowed.includes(value)) return
  const rules = condition.value.rules.map(rule => ({ ...rule }))
  const defaultSection = supportedSections.value[0] || 'tools'
  if (value === 'probe_failed') rules[index] = { type: value, min_failed: 1 }
  else if (value === 'total_score_below') rules[index] = { type: value, threshold: null }
  else if (value === 'section_status') rules[index] = { type: value, section: defaultSection, status: '' }
  else if (value === 'fingerprint_mismatch') rules[index] = { type: value }
  emit('update:modelValue', { ...condition.value, rules })
}
function setMinFailed(index: number, value: string) {
  if (value === '') { patch(index, { min_failed: null }); return }
  const parsed = Number(value)
  patch(index, { min_failed: Number.isInteger(parsed) ? parsed : null })
}
function setThreshold(index: number, value: string) { patch(index, { threshold: value === '' ? null : Number(value) }) }
function setSection(index: number, value: unknown) { if (typeof value === 'string' && supportedSections.value.includes(value)) patch(index, { section: value }) }
function remove(index: number) { if (condition.value.rules.length > 1) emit('update:modelValue', { ...condition.value, rules: condition.value.rules.filter((_, i) => i !== index) }) }
function add() {
  if (condition.value.rules.length >= 10) return
  const rule: ChanshuiStopRule = props.mode === 'probe' ? { type: 'probe_failed', min_failed: 1 } : { type: 'fingerprint_mismatch' }
  emit('update:modelValue', { ...condition.value, rules: [...condition.value.rules, rule] })
}
</script>

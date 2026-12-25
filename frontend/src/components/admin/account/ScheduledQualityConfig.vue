<template>
  <div class="space-y-3 sm:col-span-2" data-testid="scheduled-quality-config">
    <UFormField :label="t('admin.scheduledTests.qualityProvider')">
      <Select :model-value="provider" :options="providerOptions" :aria-label="t('admin.scheduledTests.qualityProvider')" data-testid="quality-provider-select" @update:model-value="updateProvider" />
    </UFormField>
    <template v-if="provider === 'chanshui'">
      <HintFormField
        :label="t('admin.scheduledTests.auditServiceURL')"
        :hint="`${t('admin.scheduledTests.auditKeyNotice')} ${t('admin.scheduledTests.auditLimits')}`"
        hint-width-class="w-72"
      >
        <UInput type="url" class="w-full" :model-value="config.base_url" placeholder="https://chanshui.dev"
          data-testid="chanshui-service-url" @update:model-value="update('base_url', String($event ?? ''))" />
      </HintFormField>
      <div class="grid gap-3 sm:grid-cols-2">
        <UFormField :label="t('admin.scheduledTests.auditProtocol')">
          <Select :model-value="config.protocol" :options="protocolOptions" :aria-label="t('admin.scheduledTests.auditProtocol')" @update:model-value="updateProtocol" />
        </UFormField>
        <UFormField :label="t('admin.scheduledTests.auditTimeout')">
          <UInput type="number" min="10" max="600" class="w-full" :model-value="String(config.timeout)"
            @update:model-value="update('timeout', Number($event))" />
        </UFormField>
      </div>
      <UCollapsible :unmount-on-hide="false" data-testid="chanshui-sections">
        <UButton color="neutral" variant="link" class="p-0" trailing-icon="i-kubai-chevron-down">
          {{ t('admin.scheduledTests.auditSections') }} · {{ config.sections.length ? `${config.sections.length}` : t('admin.scheduledTests.auditAll') }}
        </UButton>
        <template #content>
        <div class="mt-3 grid gap-2 sm:grid-cols-2">
          <UCheckbox class="sm:col-span-2" :model-value="config.sections.length === 0" :label="t('admin.scheduledTests.auditAll')" @update:model-value="update('sections', [])" />
          <UCheckbox
            v-for="section in chanshuiSections"
            :key="section"
            :data-section="section"
            :model-value="config.sections.length === 0 || config.sections.includes(section)"
            :disabled="config.sections.length === 1 && config.sections[0] === section"
            :label="t(`admin.scheduledTests.sections.${section}`)"
            @update:model-value="toggleSection(section, $event === true)"
          />
        </div>
        </template>
      </UCollapsible>
      <div class="flex items-start gap-1">
        <div class="min-w-0 flex-1">
          <ChanshuiStopConditions :model-value="config.stop_condition" :model="model" @update:model-value="update('stop_condition', $event)" />
        </div>
        <HelpTooltip trigger="auto" width-class="w-72" :content="t('admin.scheduledTests.auditPolicyHint')" :aria-label="t('admin.scheduledTests.qualityCheck')" />
      </div>
      <p v-if="!isChanshuiPolicyValid(config)" class="text-xs text-red-600 dark:text-red-400" role="alert">{{ t('admin.scheduledTests.invalidStopCondition') }}</p>
      <p v-if="config.sections.length === 1 && config.sections[0] === 'thinking' && !model.startsWith('claude-')"
        class="text-xs text-red-600 dark:text-red-400" role="alert">{{ t('admin.scheduledTests.thinkingOnlyClaude') }}</p>
    </template>
    <template v-else>
      <div class="grid gap-3 sm:grid-cols-2">
        <UFormField :label="t('admin.scheduledTests.auditProtocol')">
          <Select :model-value="config.protocol" :options="protocolOptions" :aria-label="t('admin.scheduledTests.auditProtocol')" @update:model-value="updateProtocol" />
        </UFormField>
        <UFormField :label="t('admin.scheduledTests.auditTimeout')">
          <UInput type="number" min="10" max="600" class="w-full" :model-value="String(config.timeout)"
            @update:model-value="update('timeout', Number($event))" />
        </UFormField>
      </div>
      <div v-for="(probe, index) in probes" :key="index" class="space-y-2 rounded-lg border border-default p-3" :data-testid="`probe-row-${index}`">
        <div class="flex items-center justify-between">
          <span class="text-xs font-medium text-toned">{{ t('admin.scheduledTests.probe') }} {{ index + 1 }}</span>
          <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-trash" :disabled="probes.length === 1" :label="t('common.delete')" @click="removeProbe(index)" />
        </div>
        <UFormField :label="t('admin.scheduledTests.probePrompt')">
          <UTextarea :model-value="probe.prompt" :rows="3" class="w-full" :placeholder="t('admin.scheduledTests.promptPlaceholder')"
            :data-testid="`probe-prompt-${index}`" @update:model-value="updateProbe(index, { prompt: String($event ?? '') })" />
        </UFormField>
        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('admin.scheduledTests.probeExpect')">
            <UInput class="w-full" :model-value="probe.expect" :data-testid="`probe-expect-${index}`"
              @update:model-value="updateProbe(index, { expect: String($event ?? '') })" />
          </UFormField>
          <UFormField :label="t('admin.scheduledTests.probeMatch')">
            <Select :model-value="probe.match" :options="matchOptions" :aria-label="t('admin.scheduledTests.probeMatch')"
              :data-testid="`probe-match-${index}`" @update:model-value="updateProbeMatch(index, $event)" />
          </UFormField>
          <UFormField :label="t('admin.scheduledTests.probeMaxOutputTokens')">
            <UInput type="number" min="1" :max="maxProbeOutputTokens" class="w-full"
              :model-value="probe.max_output_tokens == null ? '16' : String(probe.max_output_tokens)"
              :data-testid="`probe-max-output-tokens-${index}`" @update:model-value="updateProbeTokens(index, $event)" />
          </UFormField>
          <UFormField :label="t('admin.scheduledTests.probeWeight')">
            <UInput type="number" min="0.1" max="10" step="0.1" class="w-full"
              :model-value="probe.weight == null ? '1' : String(probe.weight)"
              :data-testid="`probe-weight-${index}`" @update:model-value="updateProbeWeight(index, $event)" />
          </UFormField>
          <HintFormField
            :label="t('admin.scheduledTests.probeReasoningEffort')"
            :hint="t('admin.scheduledTests.probeReasoningEffortHint')"
            class="sm:col-span-2"
          >
            <Select
              :model-value="probe.reasoning_effort ?? ''"
              :options="reasoningEffortOptions"
              :aria-label="t('admin.scheduledTests.probeReasoningEffort')"
              :searchable="false"
              :data-testid="`probe-reasoning-effort-${index}`"
              @update:model-value="updateProbeReasoningEffort(index, $event)"
            />
          </HintFormField>
        </div>
        <div class="flex flex-wrap items-center gap-4">
          <UCheckbox :model-value="probe.critical !== false" :label="t('admin.scheduledTests.probeCritical')"
            :data-testid="`probe-critical-${index}`" @update:model-value="updateProbe(index, { critical: $event === true })" />
          <UCheckbox :model-value="probe.case_sensitive === true" :label="t('admin.scheduledTests.probeCaseSensitive')"
            :data-testid="`probe-case-sensitive-${index}`" @update:model-value="updateProbe(index, { case_sensitive: $event === true })" />
        </div>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <HelpTooltip
          trigger="auto"
          width-class="w-72"
          :content="`${t('admin.scheduledTests.probeLimits')} ${t('admin.scheduledTests.probePolicyHint')} ${t('admin.scheduledTests.probeCostNotice')}`"
          :aria-label="t('admin.scheduledTests.addProbe')"
        />
        <UButton color="neutral" variant="outline" size="xs" icon="i-kubai-plus" :disabled="probes.length >= maxProbesPerPlan"
          :label="t('admin.scheduledTests.addProbe')" data-testid="add-probe" @click="addProbe" />
      </div>
      <ChanshuiStopConditions :model-value="config.stop_condition" :model="model" mode="probe" :probe-count="probes.length"
        test-id-prefix="probe" @update:model-value="update('stop_condition', $event)" />
      <p v-if="!isProbePolicyValid(config)" class="text-xs text-red-600 dark:text-red-400" role="alert">{{ t('admin.scheduledTests.invalidProbeConfig') }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'
import type { ChanshuiQualityConfig, ChanshuiStopRule, TextProbe } from '@/types'
import {
  chanshuiSections, defaultChanshuiConfig, defaultProbeConfig, defaultTextProbe, isChanshuiPolicyValid, isProbePolicyValid,
  maxProbeOutputTokens, maxProbesPerPlan, normalizeProbeReasoningEffort, probeMatchModes, probeReasoningEfforts,
} from '@/utils/scheduledTestQuality'
import ChanshuiStopConditions from './ChanshuiStopConditions.vue'

const props = defineProps<{ provider: 'chanshui' | 'probe'; config: ChanshuiQualityConfig; model: string }>()
const emit = defineEmits<{
  (event: 'update:provider', value: 'chanshui' | 'probe'): void
  (event: 'update:config', value: ChanshuiQualityConfig): void
}>()
const { t } = useI18n()
const protocolOptions = ['auto', 'chat', 'anthropic', 'openai'].map(value => ({ value, label: value }))
const providerOptions = computed(() => [
  { value: 'chanshui', label: t('admin.scheduledTests.chanshui') },
  { value: 'probe', label: t('admin.scheduledTests.customProbe') },
])
const matchOptions = computed(() => probeMatchModes.map(value => ({ value, label: t(`admin.scheduledTests.probeMatches.${value}`) })))
const reasoningEffortOptions = computed(() => [
  { value: '', label: t('admin.scheduledTests.probeReasoningEffortDefault') },
  ...probeReasoningEfforts.map(value => ({ value, label: value })),
])
const probes = computed<TextProbe[]>(() => props.config.probes?.length ? props.config.probes : [defaultTextProbe()])
function updateProtocol(value: unknown) {
  if (value === 'auto' || value === 'chat' || value === 'anthropic' || value === 'openai') update('protocol', value)
}
function update<K extends keyof ChanshuiQualityConfig>(key: K, value: ChanshuiQualityConfig[K]) {
  emit('update:config', { ...props.config, [key]: value })
}
function updateProvider(value: unknown) {
  if ((value !== 'chanshui' && value !== 'probe') || value === props.provider) return
  emit('update:provider', value)
  emit('update:config', value === 'probe' ? defaultProbeConfig() : defaultChanshuiConfig())
}
function toggleSection(section: string, checked: boolean) {
  const current = props.config.sections.length ? props.config.sections : [...chanshuiSections]
  const next = checked ? [...new Set([...current, section])] : current.filter(item => item !== section)
  // Empty means all in the wire contract; never silently turn "none" into all.
  if (next.length) update('sections', next)
}
function updateProbe(index: number, patch: Partial<TextProbe>) {
  emit('update:config', { ...props.config, probes: probes.value.map((probe, i) => i === index ? { ...probe, ...patch } : probe) })
}
function updateProbeMatch(index: number, value: unknown) {
  if (typeof value === 'string' && (probeMatchModes as readonly string[]).includes(value)) {
    updateProbe(index, { match: value as TextProbe['match'] })
  }
}
function updateProbeTokens(index: number, value: unknown) {
  const parsed = Number(value)
  updateProbe(index, { max_output_tokens: value === '' || !Number.isFinite(parsed) ? undefined : parsed })
}
function updateProbeWeight(index: number, value: unknown) {
  const parsed = Number(value)
  updateProbe(index, { weight: value === '' || !Number.isFinite(parsed) ? undefined : parsed })
}
function updateProbeReasoningEffort(index: number, value: unknown) {
  if (value === '' || value === null || value === undefined) {
    emit('update:config', {
      ...props.config,
      probes: probes.value.map((probe, i) => {
        if (i !== index) return probe
        const { reasoning_effort: _ignored, ...rest } = probe
        return rest
      }),
    })
    return
  }
  const normalized = normalizeProbeReasoningEffort(String(value))
  if (normalized) {
    updateProbe(index, { reasoning_effort: normalized })
  }
}
function addProbe() {
  if (probes.value.length >= maxProbesPerPlan) return
  emit('update:config', { ...props.config, probes: [...probes.value, defaultTextProbe()] })
}
function removeProbe(index: number) {
  if (probes.value.length <= 1) return
  const next = probes.value.filter((_, i) => i !== index)
  const condition = props.config.stop_condition
  emit('update:config', {
    ...props.config,
    probes: next,
    ...(condition ? { stop_condition: {
      ...condition,
      rules: condition.rules.map(rule => rule.type === 'probe_failed' && typeof rule.min_failed === 'number' && rule.min_failed > next.length
        ? { ...rule, min_failed: next.length } as ChanshuiStopRule
        : { ...rule }),
    } } : {}),
  })
}
</script>

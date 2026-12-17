<template>
  <section class="space-y-3 p-4" data-testid="probe-audit-report">
    <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-primary-50 p-3 dark:bg-primary-900/20">
      <div>
        <div class="text-xs text-muted">{{ t('admin.scheduledTests.probeResults') }}</div>
        <div v-if="report.model" class="mt-1 font-mono text-xs">{{ report.model }}</div>
      </div>
      <div class="text-right">
        <div class="text-xs text-muted">{{ t('admin.scheduledTests.auditTotal') }}</div>
        <div class="text-2xl font-semibold tabular-nums" data-testid="probe-total">{{ totalScore }} / 100</div>
      </div>
    </div>
    <p v-if="incomplete" class="rounded-lg bg-amber-50 p-3 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-300" role="status">
      {{ t('admin.scheduledTests.probeIncomplete') }}
    </p>
    <p v-if="report.decision" class="rounded-lg border border-default p-3 text-sm" data-testid="probe-decision">{{ report.decision.reason }}</p>
    <div v-for="(probe, index) in probes" :key="probe.id || index" class="space-y-2 rounded-lg border border-default p-3" data-testid="probe-result">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-mono text-xs font-semibold">{{ probe.id || `#${index + 1}` }}</span>
          <span
            class="rounded-full px-2 py-0.5 text-[10px] font-medium"
            :class="probe.status === 'pass'
              ? 'bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-400'
              : probe.status === 'fail'
                ? 'bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-400'
                : 'bg-red-100 text-red-700 dark:bg-red-500/20 dark:text-red-400'"
          >
            {{ statusLabel(probe.status) }}
          </span>
          <span v-if="probe.critical !== false" class="rounded-full bg-red-100 px-2 py-0.5 text-[10px] font-medium text-red-700 dark:bg-red-500/20 dark:text-red-400">
            {{ t('admin.scheduledTests.probeCriticalLabel') }}
          </span>
        </div>
        <div class="flex items-center gap-3 text-xs text-muted">
          <span v-if="probe.weight != null">{{ t('admin.scheduledTests.probeWeightLabel') }} {{ probe.weight }}</span>
          <span v-if="probe.latency_ms != null">{{ t('admin.scheduledTests.probeLatency') }} {{ probe.latency_ms }}ms</span>
        </div>
      </div>
      <p v-if="probe.error" class="text-xs text-red-600 dark:text-red-400">{{ probe.error }}</p>
      <div v-else>
        <div class="text-xs text-muted">{{ t('admin.scheduledTests.probeOutput') }}</div>
        <pre class="mt-1 max-h-32 overflow-auto whitespace-pre-wrap wrap-break-word rounded-sm bg-muted p-2 text-xs">{{ probe.output || '—' }}</pre>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ProbeReport } from '@/utils/scheduledTestQuality'

const props = defineProps<{ report: ProbeReport }>()
const { t } = useI18n()
const probes = computed(() => {
  const value = props.report.probes
  return Array.isArray(value) ? value.filter(probe => !!probe && typeof probe === 'object') : []
})
const total = computed(() => {
  const value = props.report.verdict?.total
  return value && typeof value === 'object' ? value : undefined
})
const totalScore = computed(() => typeof total.value?.score === 'number' ? total.value.score : '—')
const incomplete = computed(() => total.value?.complete === false || probes.value.some(probe => probe.status === 'error'))
function statusLabel(status?: string) {
  if (status === 'pass') return t('admin.scheduledTests.probeStatusPass')
  if (status === 'fail') return t('admin.scheduledTests.probeStatusFail')
  return t('admin.scheduledTests.probeStatusError')
}
</script>

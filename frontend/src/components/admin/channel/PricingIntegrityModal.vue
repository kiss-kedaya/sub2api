<template>
  <BaseDialog
    :show="show"
    :title="t('admin.channels.billingDiagnostics.integrityTitle', 'Pricing Integrity Audit')"
    width="extra-wide"
    @close="emit('close')"
  >
    <div class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <p class="text-sm text-muted">
          {{ t('admin.channels.billingDiagnostics.integrityDescription', 'Audits active groups, channels, pricing cards, and account model mappings to surface missing prices, empty cards, and dangling mapping targets before enabling Reject mode.') }}
        </p>
        <div class="flex items-center gap-2">
          <Select
            v-model="selectedPlatform"
            :options="platformOptions"
            :searchable="false"
            class="w-40"
            data-testid="pricing-integrity-platform-select"
            @change="loadReport"
          />
          <UButton
            icon="i-lucide-refresh-cw"
            color="neutral"
            variant="outline"
            :loading="loading"
            :label="t('common.refresh', 'Refresh')"
            data-testid="pricing-integrity-refresh-btn"
            @click="loadReport"
          />
        </div>
      </div>

      <!-- Degraded Catalog Warning -->
      <div
        v-if="report?.catalog_degraded"
        class="flex items-start gap-2 rounded-xl border border-warning/40 bg-warning/10 px-4 py-3 text-xs text-default"
      >
        <UIcon name="i-lucide-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" />
        <span>{{ t('admin.channels.billingDiagnostics.catalogDegradedWarn', 'Pricing catalog is currently degraded or empty. Reject mode automatically fails open until the catalog recovers.') }}</span>
      </div>

      <!-- Status Filter Chips -->
      <div v-if="report" class="flex flex-wrap items-center gap-2" data-testid="pricing-integrity-chips">
        <UButton
          v-for="chip in statusChips"
          :key="chip.key"
          size="xs"
          :color="selectedStatus === chip.key ? 'primary' : 'neutral'"
          :variant="selectedStatus === chip.key ? 'solid' : 'outline'"
          @click="selectedStatus = chip.key"
        >
          <span>{{ chip.label }}</span>
          <span class="ml-1 font-mono tabular-nums opacity-80">({{ chip.count }})</span>
        </UButton>
      </div>

      <!-- Error -->
      <div
        v-if="errorMsg"
        class="rounded-xl border border-error/40 bg-error/10 px-4 py-3 text-sm text-error"
      >
        {{ errorMsg }}
      </div>

      <!-- Results Table -->
      <div class="max-h-[52vh] overflow-x-auto overflow-y-auto rounded-xl border border-default">
        <div v-if="loading && !report" class="flex items-center justify-center py-12 text-sm text-muted">
          {{ t('common.loading', 'Loading...') }}
        </div>
        <div v-else-if="filteredItems.length === 0" class="flex items-center justify-center py-12 text-sm text-muted">
          {{ t('admin.channels.billingDiagnostics.noIntegrityItems', 'No items match the selected filter.') }}
        </div>
        <table v-else class="min-w-full divide-y divide-default text-left text-xs">
          <thead class="sticky top-0 z-10 bg-elevated text-muted">
            <tr>
              <th class="px-3 py-2.5 font-medium">{{ t('admin.channels.billingDiagnostics.colStatus', 'Status') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('admin.channels.billingDiagnostics.colScope', 'Scope') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('admin.channels.billingDiagnostics.colTarget', 'Channel / Group') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('admin.channels.billingDiagnostics.colModel', 'Model') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('admin.channels.billingDiagnostics.colDetail', 'Detail') }}</th>
              <th class="px-3 py-2.5 text-right font-medium">{{ t('admin.channels.columns.actions', 'Actions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-default bg-default">
            <tr v-for="(item, idx) in filteredItems" :key="`${item.scope}-${item.channel_id}-${item.group_id}-${item.model}-${idx}`">
              <td class="whitespace-nowrap px-3 py-2">
                <UBadge :color="statusColor(item.status)" variant="subtle" size="xs">
                  {{ t(`admin.channels.billingDiagnostics.statuses.${item.status}`, item.status) }}
                </UBadge>
              </td>
              <td class="whitespace-nowrap px-3 py-2 text-muted">
                {{ t(`admin.channels.billingDiagnostics.scopes.${item.scope}`, item.scope) }}
              </td>
              <td class="px-3 py-2">
                <div v-if="item.channel_name" class="font-medium text-highlighted">{{ item.channel_name }} (#{{ item.channel_id }})</div>
                <div v-if="item.group_name" class="text-muted">{{ item.group_name }} (#{{ item.group_id }})</div>
                <div v-if="item.account_name" class="text-dimmed">{{ item.account_name }} (#{{ item.account_id }})</div>
              </td>
              <td class="px-3 py-2 font-mono text-highlighted">
                <div>{{ item.model }}</div>
                <div v-if="item.mapped_model && item.mapped_model !== item.model" class="text-muted">
                  → {{ item.mapped_model }}
                </div>
              </td>
              <td class="px-3 py-2 text-muted">
                <div>{{ item.detail || item.reason || `${item.pricing_source || '-'} / ${item.billing_mode || '-'}` }}</div>
              </td>
              <td class="whitespace-nowrap px-3 py-2 text-right">
                <UButton
                  v-if="item.channel_id && item.channel_id > 0"
                  size="xs"
                  color="primary"
                  variant="ghost"
                  :label="t('admin.channels.billingDiagnostics.editChannel', 'Edit Channel')"
                  @click="emit('edit-channel', item.channel_id)"
                />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <template #footer>
      <div class="flex items-center justify-between gap-2">
        <div v-if="report" class="text-xs text-muted">
          {{ t('admin.channels.billingDiagnostics.activePolicySummary', { mode: report.guard_mode, policy: report.fallback_policy }, `Guard: ${report.guard_mode} · Fallback: ${report.fallback_policy}`) }}
        </div>
        <UButton color="neutral" variant="outline" :label="t('common.close', 'Close')" @click="emit('close')" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import type { BillingPricingStatus, PricingIntegrityReport } from '@/api/admin/channels'
import type { ChannelsAdapter } from '@/components/admin/channel/channelAdapter'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{
  show: boolean
  adapter: ChannelsAdapter
}>()

const emit = defineEmits<{
  close: []
  'edit-channel': [channelId: number]
}>()

const { t } = useI18n()

const loading = ref(false)
const errorMsg = ref('')
const report = ref<PricingIntegrityReport | null>(null)
const selectedStatus = ref<string>('all')
const selectedPlatform = ref<string>('')

const platformOptions = computed(() => [
  { value: '', label: t('admin.channels.billingDiagnostics.allPlatforms', 'All Platforms') },
  { value: 'anthropic', label: 'Anthropic' },
  { value: 'openai', label: 'OpenAI' },
  { value: 'gemini', label: 'Gemini' },
  { value: 'grok', label: 'Grok' },
  { value: 'deepseek', label: 'DeepSeek' },
  { value: 'kimi', label: 'Kimi' },
  { value: 'zhipu', label: 'Zhipu' },
  { value: 'minimax', label: 'MiniMax' },
])

const statusChips = computed(() => {
  const s = report.value?.summary
  if (!s) return []
  return [
    { key: 'all', label: t('common.all', 'All'), count: s.total },
    { key: 'missing_price', label: t('admin.channels.billingDiagnostics.statuses.missing_price', 'Missing Price'), count: s.missing_price },
    { key: 'mode_mismatch', label: t('admin.channels.billingDiagnostics.statuses.mode_mismatch', 'Mode Mismatch'), count: s.mode_mismatch },
    { key: 'incomplete_tier', label: t('admin.channels.billingDiagnostics.statuses.incomplete_tier', 'Incomplete Tier'), count: s.incomplete_tier },
    { key: 'config_warning', label: t('admin.channels.billingDiagnostics.statuses.config_warning', 'Config Warning'), count: s.config_warning },
    { key: 'runtime_resolved', label: t('admin.channels.billingDiagnostics.statuses.runtime_resolved', 'Runtime Resolved'), count: s.runtime_resolved },
    { key: 'explicit_free', label: t('admin.channels.billingDiagnostics.statuses.explicit_free', 'Explicit Free'), count: s.explicit_free },
    { key: 'ok', label: t('admin.channels.billingDiagnostics.statuses.ok', 'OK'), count: s.ok },
  ]
})

const filteredItems = computed(() => {
  const items = report.value?.items ?? []
  if (selectedStatus.value === 'all') return items
  return items.filter(it => it.status === selectedStatus.value)
})

async function loadReport() {
  if (!props.adapter.getPricingIntegrity) return
  loading.value = true
  errorMsg.value = ''
  try {
    report.value = await props.adapter.getPricingIntegrity({
      platform: selectedPlatform.value || undefined,
    })
  } catch (err: unknown) {
    errorMsg.value = extractApiErrorMessage(err, t('admin.channels.billingDiagnostics.integrityError', 'Failed to run pricing integrity audit'))
  } finally {
    loading.value = false
  }
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      void loadReport()
    }
  },
  { immediate: true },
)

function statusColor(status: BillingPricingStatus): 'success' | 'info' | 'warning' | 'error' | 'neutral' {
  switch (status) {
    case 'ok':
      return 'success'
    case 'explicit_free':
    case 'runtime_resolved':
      return 'info'
    case 'config_warning':
    case 'incomplete_tier':
      return 'warning'
    case 'missing_price':
    case 'mode_mismatch':
      return 'error'
    default:
      return 'neutral'
  }
}
</script>

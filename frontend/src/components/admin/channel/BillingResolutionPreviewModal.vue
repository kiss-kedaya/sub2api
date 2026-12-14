<template>
  <BaseDialog
    :show="show"
    :title="t('admin.channels.billingDiagnostics.previewTitle', 'Billing Resolution Preview')"
    width="extra-wide"
    @close="emit('close')"
  >
    <div class="space-y-5">
      <p class="text-sm text-muted">
        {{ t('admin.channels.billingDiagnostics.previewDescription', 'Simulate the full billing model resolution chain, effective unit pricing, and missing-price guard action without modifying any configuration.') }}
      </p>

      <!-- Query Form -->
      <div class="rounded-xl border border-default bg-elevated/40 p-4">
        <div class="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
          <UFormField :label="t('admin.channels.billingDiagnostics.group', 'Group')" required>
            <Select
              v-model="form.group_id"
              :options="groupOptions"
              :placeholder="t('admin.channels.billingDiagnostics.selectGroup', 'Select group')"
              data-testid="billing-preview-group-select"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.requestedModel', 'Requested Model')" required>
            <UInput
              v-model="form.requested_model"
              type="text"
              class="w-full font-mono"
              :placeholder="t('admin.channels.billingDiagnostics.requestedModelPlaceholder', 'e.g. claude-sonnet-4-5')"
              data-testid="billing-preview-model-input"
              @keyup.enter="runPreview"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.requestKind', 'Request Kind')">
            <Select
              v-model="form.request_kind"
              :options="requestKindOptions"
              :searchable="false"
              data-testid="billing-preview-kind-select"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.channelMappedOverride', 'Channel Mapped Override (optional)')">
            <UInput
              v-model="form.channel_mapped_model"
              type="text"
              class="w-full font-mono"
              :placeholder="t('admin.channels.billingDiagnostics.optionalPlaceholder', 'Leave empty to use channel mapping')"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.accountMappedOverride', 'Account Mapped Override (optional)')">
            <UInput
              v-model="form.account_mapped_model"
              type="text"
              class="w-full font-mono"
              :placeholder="t('admin.channels.billingDiagnostics.accountMappedPlaceholder', 'Optional upstream mapped model')"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.responseModel', 'Response Model (optional)')">
            <UInput
              v-model="form.response_model"
              type="text"
              class="w-full font-mono"
              :placeholder="t('admin.channels.billingDiagnostics.responseModelPlaceholder', 'Optional upstream response.model')"
            />
          </UFormField>

          <UFormField v-if="form.request_kind === 'image'" :label="t('admin.channels.billingDiagnostics.imageSize', 'Image Size')">
            <UInput v-model="form.image_size" type="text" class="w-full font-mono" placeholder="1K / 2K / 4K" />
          </UFormField>

          <UFormField v-if="form.request_kind === 'video'" :label="t('admin.channels.billingDiagnostics.videoResolution', 'Video Resolution')">
            <UInput v-model="form.video_resolution" type="text" class="w-full font-mono" placeholder="480p / 720p / 1080p" />
          </UFormField>

          <UFormField :label="t('admin.channels.billingDiagnostics.accountId', 'Account ID (optional)')">
            <UInput
              v-model="form.account_id"
              type="number"
              min="1"
              class="w-full font-mono tabular-nums"
              :placeholder="t('admin.channels.billingDiagnostics.accountIdPlaceholder', 'Optional account ID')"
            />
          </UFormField>
        </div>

        <div class="mt-4 flex flex-wrap items-center justify-end gap-2">
          <UButton
            color="primary"
            icon="i-lucide-play"
            :loading="loading"
            :disabled="!canSubmit"
            data-testid="billing-preview-run-btn"
            :label="t('admin.channels.billingDiagnostics.runPreview', 'Simulate Resolution')"
            @click="runPreview"
          />
        </div>
      </div>

      <!-- Error Banner -->
      <div
        v-if="errorMsg"
        class="rounded-xl border border-error/40 bg-error/10 px-4 py-3 text-sm text-error"
        data-testid="billing-preview-error"
      >
        {{ errorMsg }}
      </div>

      <!-- Result Panel -->
      <div v-if="result" class="space-y-4" data-testid="billing-preview-result">
        <!-- Chain Visualization -->
        <div class="rounded-xl border border-default bg-default p-4">
          <div class="mb-2.5 text-xs font-semibold uppercase tracking-wide text-muted">
            {{ t('admin.channels.billingDiagnostics.resolutionChain', 'Model Resolution Chain') }}
          </div>
          <div class="flex flex-wrap items-center gap-2 text-xs">
            <span class="rounded-lg border border-default bg-elevated px-2.5 py-1 font-mono text-highlighted">
              {{ t('admin.channels.billingDiagnostics.stageRequested', 'Requested') }}: {{ result.requested_model }}
            </span>
            <UIcon name="i-lucide-arrow-right" class="size-3.5 text-muted" />
            <span class="rounded-lg border border-default bg-elevated px-2.5 py-1 font-mono text-highlighted">
              {{ t('admin.channels.billingDiagnostics.stageChannelMapped', 'Channel') }}: {{ result.channel_mapped_model || '-' }}
            </span>
            <template v-if="result.account_mapped_model">
              <UIcon name="i-lucide-arrow-right" class="size-3.5 text-muted" />
              <span class="rounded-lg border border-default bg-elevated px-2.5 py-1 font-mono text-highlighted">
                {{ t('admin.channels.billingDiagnostics.stageAccountMapped', 'Account') }}: {{ result.account_mapped_model }}
              </span>
            </template>
            <UIcon name="i-lucide-arrow-right" class="size-3.5 text-muted" />
            <span class="rounded-lg border border-default bg-elevated px-2.5 py-1 font-mono text-highlighted">
              {{ t('admin.channels.billingDiagnostics.stageUpstream', 'Upstream') }}: {{ result.upstream_model || '-' }}
            </span>
            <template v-if="result.response_model">
              <UIcon name="i-lucide-arrow-right" class="size-3.5 text-muted" />
              <span class="rounded-lg border border-default bg-elevated px-2.5 py-1 font-mono text-highlighted">
                {{ t('admin.channels.billingDiagnostics.stageResponse', 'Response') }}: {{ result.response_model }}
              </span>
            </template>
          </div>
        </div>

        <!-- Summary Cards -->
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <div class="rounded-xl border border-default bg-default p-3.5">
            <div class="text-xs text-muted">{{ t('admin.channels.billingDiagnostics.billingModel', 'Billing Model') }}</div>
            <div class="mt-1 truncate font-mono text-sm font-semibold text-highlighted">{{ result.billing_model || '-' }}</div>
            <div class="mt-1 text-xs text-muted">
              {{ t('admin.channels.billingDiagnostics.source', 'Source') }}: {{ result.billing_model_source }}
            </div>
          </div>

          <div class="rounded-xl border border-default bg-default p-3.5">
            <div class="text-xs text-muted">{{ t('admin.channels.billingDiagnostics.pricingStatus', 'Pricing Status') }}</div>
            <div class="mt-1.5 flex flex-wrap items-center gap-1.5">
              <UBadge :color="statusColor(result.pricing_status)" variant="subtle">
                {{ statusLabel(result.pricing_status) }}
              </UBadge>
              <UBadge v-if="result.fallback_applied" color="warning" variant="subtle">
                {{ t('admin.channels.billingDiagnostics.fallbackApplied', 'Fallback') }}
              </UBadge>
            </div>
            <div class="mt-1 text-xs text-muted">
              {{ result.pricing_source }} / {{ result.billing_mode }}
            </div>
          </div>

          <div class="rounded-xl border border-default bg-default p-3.5">
            <div class="text-xs text-muted">{{ t('admin.channels.billingDiagnostics.guardAction', 'Guard Action') }}</div>
            <div class="mt-1.5 flex items-center gap-1.5">
              <UBadge :color="guardActionColor(result.guard_action)" variant="subtle">
                {{ result.guard_action }}
              </UBadge>
            </div>
            <div class="mt-1 text-xs text-muted">
              {{ t('admin.channels.billingDiagnostics.guardModeLabel', 'Mode') }}: {{ result.guard_mode }} / {{ result.fallback_policy }}
            </div>
          </div>

          <div class="rounded-xl border border-default bg-default p-3.5">
            <div class="text-xs text-muted">{{ t('admin.channels.billingDiagnostics.accountStats', 'Account Stats Anchor') }}</div>
            <div class="mt-1 truncate font-mono text-sm font-semibold text-highlighted">
              {{ result.account_stats_preview?.upstream_model || '-' }}
            </div>
            <div class="mt-1 text-xs text-muted">
              {{ result.account_stats_preview?.source || 'default_multiplier' }}
            </div>
          </div>
        </div>

        <!-- Effective Rates -->
        <div v-if="result.effective_rates" class="rounded-xl border border-default bg-default p-4">
          <div class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted">
            {{ t('admin.channels.billingDiagnostics.effectiveRates', 'Effective Unit Rates (per 1M tokens / per request)') }}
          </div>
          <div class="grid grid-cols-2 gap-3 text-xs sm:grid-cols-5">
            <div>
              <div class="text-muted">{{ t('admin.channels.billingDiagnostics.rateInput', 'Input / 1M') }}</div>
              <div class="mt-0.5 font-mono font-semibold tabular-nums text-highlighted">{{ formatPerMillion(result.effective_rates.input_price_per_token) }}</div>
            </div>
            <div>
              <div class="text-muted">{{ t('admin.channels.billingDiagnostics.rateOutput', 'Output / 1M') }}</div>
              <div class="mt-0.5 font-mono font-semibold tabular-nums text-highlighted">{{ formatPerMillion(result.effective_rates.output_price_per_token) }}</div>
            </div>
            <div>
              <div class="text-muted">{{ t('admin.channels.billingDiagnostics.rateCacheWrite', 'Cache Write / 1M') }}</div>
              <div class="mt-0.5 font-mono font-semibold tabular-nums text-highlighted">{{ formatPerMillion(result.effective_rates.cache_write_price_per_token) }}</div>
            </div>
            <div>
              <div class="text-muted">{{ t('admin.channels.billingDiagnostics.rateCacheRead', 'Cache Read / 1M') }}</div>
              <div class="mt-0.5 font-mono font-semibold tabular-nums text-highlighted">{{ formatPerMillion(result.effective_rates.cache_read_price_per_token) }}</div>
            </div>
            <div>
              <div class="text-muted">{{ t('admin.channels.billingDiagnostics.rateMultiplier', 'Multiplier') }}</div>
              <div class="mt-0.5 font-mono font-semibold tabular-nums text-highlighted">{{ result.effective_rates.rate_multiplier }}x</div>
            </div>
          </div>
        </div>

        <!-- Resolution Trace -->
        <div v-if="result.trace && result.trace.length > 0" class="rounded-xl border border-default bg-default p-4">
          <div class="mb-2 text-xs font-semibold uppercase tracking-wide text-muted">
            {{ t('admin.channels.billingDiagnostics.trace', 'Resolution Trace') }}
          </div>
          <ol class="space-y-1.5 text-xs">
            <li
              v-for="(step, idx) in result.trace"
              :key="`${step.stage}-${idx}`"
              class="flex flex-wrap items-center gap-2 rounded-lg bg-elevated/50 px-3 py-1.5"
            >
              <span class="font-mono text-dimmed">#{{ idx + 1 }}</span>
              <UBadge color="neutral" variant="subtle" size="xs">{{ step.stage }}</UBadge>
              <span class="font-medium text-highlighted">{{ step.action }}</span>
              <span v-if="step.model" class="font-mono text-primary">{{ step.model }}</span>
              <span v-if="step.detail" class="text-muted">{{ step.detail }}</span>
            </li>
          </ol>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="neutral" variant="outline" :label="t('common.close', 'Close')" @click="emit('close')" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import type {
  BillingPreviewRequestKind,
  BillingPreviewResult,
  BillingPricingStatus,
} from '@/api/admin/channels'
import type { ChannelGroupOption, ChannelsAdapter } from '@/components/admin/channel/channelAdapter'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{
  show: boolean
  adapter: ChannelsAdapter
  groups: ChannelGroupOption[]
}>()

const emit = defineEmits<{
  close: []
}>()

const { t } = useI18n()

const form = reactive({
  group_id: null as number | null,
  requested_model: '',
  request_kind: 'token' as BillingPreviewRequestKind,
  channel_mapped_model: '',
  account_mapped_model: '',
  response_model: '',
  image_size: '',
  video_resolution: '',
  account_id: '' as string | number,
})

const loading = ref(false)
const errorMsg = ref('')
const result = ref<BillingPreviewResult | null>(null)

const groupOptions = computed(() =>
  props.groups.map(g => ({
    value: g.id,
    label: `#${g.id} ${g.name} (${g.platform})`,
  })),
)

const requestKindOptions = computed(() => [
  { value: 'token', label: t('admin.channels.billingDiagnostics.kindToken', 'Token / Chat') },
  { value: 'image', label: t('admin.channels.billingDiagnostics.kindImage', 'Image') },
  { value: 'video', label: t('admin.channels.billingDiagnostics.kindVideo', 'Video') },
  { value: 'audio', label: t('admin.channels.billingDiagnostics.kindAudio', 'Audio / Voice') },
  { value: 'per_request', label: t('admin.channels.billingDiagnostics.kindPerRequest', 'Per Request') },
  { value: 'search', label: t('admin.channels.billingDiagnostics.kindSearch', 'Search / Tool') },
])

watch(
  () => props.show,
  (visible) => {
    if (visible && !form.group_id && props.groups.length > 0) {
      form.group_id = props.groups[0].id
    }
  },
  { immediate: true },
)

const canSubmit = computed(() => Boolean(form.group_id && form.requested_model.trim() && props.adapter.previewBillingResolution))

async function runPreview() {
  if (!canSubmit.value || !props.adapter.previewBillingResolution) return
  loading.value = true
  errorMsg.value = ''
  try {
    const parsedAccountId = Number(form.account_id)
    result.value = await props.adapter.previewBillingResolution({
      group_id: Number(form.group_id),
      requested_model: form.requested_model.trim(),
      request_kind: form.request_kind,
      channel_mapped_model: form.channel_mapped_model.trim() || undefined,
      account_mapped_model: form.account_mapped_model.trim() || undefined,
      response_model: form.response_model.trim() || undefined,
      image_size: form.image_size.trim() || undefined,
      video_resolution: form.video_resolution.trim() || undefined,
      account_id: Number.isInteger(parsedAccountId) && parsedAccountId > 0 ? parsedAccountId : undefined,
    })
  } catch (err: unknown) {
    errorMsg.value = extractApiErrorMessage(err, t('admin.channels.billingDiagnostics.previewError', 'Failed to simulate billing resolution'))
    result.value = null
  } finally {
    loading.value = false
  }
}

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

function statusLabel(status: BillingPricingStatus): string {
  return t(`admin.channels.billingDiagnostics.statuses.${status}`, status)
}

function guardActionColor(action: string): 'success' | 'warning' | 'error' | 'neutral' {
  switch (action) {
    case 'reject':
      return 'error'
    case 'allow_warn':
    case 'defer':
      return 'warning'
    case 'allow':
      return 'success'
    default:
      return 'neutral'
  }
}

function formatPerMillion(rate?: number | null): string {
  if (rate == null || !Number.isFinite(rate)) return '-'
  return `$${(rate * 1_000_000).toFixed(4)}`
}
</script>

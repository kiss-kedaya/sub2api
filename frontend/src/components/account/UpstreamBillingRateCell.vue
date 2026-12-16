<template>
  <div
    v-if="eligible"
    class="upstream-cell flex min-w-28 items-center gap-1 max-md:min-w-0"
    :class="align === 'end' ? 'justify-end' : 'justify-start'"
    :data-rate-freshness="freshness"
    :data-rate-drift="drift?.level ?? 'none'"
    data-testid="upstream-billing-cell"
  >
    <HelpTooltip
      trigger="auto"
      class="ml-0! min-w-0"
      width-class="w-80 max-w-[calc(100vw-1.5rem)]"
      data-testid="upstream-billing-details"
    >
      <template #trigger>
        <button
          type="button"
          class="upstream-cell-trigger flex min-w-0 cursor-pointer flex-col rounded-md px-1.5 py-0.5 leading-tight transition-[background-color,color,transform] duration-150 ease-out hover:bg-elevated/85 active:scale-[0.98] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
          :class="align === 'end' ? '-mr-1.5 items-end text-right' : '-ml-1.5 items-start text-left'"
          :aria-label="ariaLabel"
          data-testid="upstream-billing-trigger"
        >
          <span class="flex items-center gap-1.5 text-[13px] leading-5">
            <UIcon
              v-if="headlineIcon"
              :name="headlineIcon"
              class="size-3.5 shrink-0"
              :class="headlineIconClass"
              aria-hidden="true"
            />
            <span
              class="whitespace-nowrap"
              :class="primaryClass"
              data-testid="upstream-billing-rate"
            >{{ primaryValue }}</span>
            <span
              v-if="peakActive && hasDisplayRate"
              class="upstream-status-pill inline-flex shrink-0 items-center rounded px-1 py-px text-[10px] font-medium leading-3.5 bg-primary/10 text-primary ring-1 ring-inset ring-primary/20"
              data-testid="upstream-billing-peak-badge"
            >{{ t('admin.accounts.upstreamBilling.peakActiveShort') }}</span>
          </span>

          <!-- Secondary actionable cue: rate-guard pause, failure/stale status, or drift risk -->
          <span
            v-if="rateGuardPause"
            class="mt-0.5 inline-flex items-center gap-1 whitespace-nowrap text-[11px] font-medium leading-4 text-error"
            data-testid="upstream-billing-status"
          >
            <UIcon name="i-lucide-shield-alert" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ t('admin.accounts.schedulableRateGuardPause') }}</span>
          </span>
          <span
            v-else-if="statusSubline"
            class="mt-0.5 inline-flex items-center gap-1 whitespace-nowrap text-[11px] font-medium leading-4 tabular-nums"
            :class="statusSublineClass"
            data-testid="upstream-billing-status"
          >
            <UIcon
              v-if="statusSublineIcon"
              :name="statusSublineIcon"
              class="size-3 shrink-0"
              aria-hidden="true"
            />
            <span>{{ statusSubline }}</span>
          </span>
          <span
            v-else-if="driftBadge"
            class="mt-0.5 inline-flex items-center gap-1 whitespace-nowrap text-[11px] font-medium leading-4 tabular-nums"
            :class="driftBadge.className"
            :data-drift-level="drift?.level"
            data-testid="upstream-billing-drift"
          >
            <UIcon :name="driftBadge.icon" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ driftBadge.label }}</span>
          </span>
        </button>
      </template>

      <div class="upstream-popover-body space-y-2.5 text-xs">
        <!-- Popover Header + Semantic Status Pill -->
        <div class="flex items-center justify-between gap-2">
          <span class="font-semibold text-highlighted">
            {{ t('admin.accounts.columns.upstreamBillingRate') }}
          </span>
          <span
            class="upstream-status-pill inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset"
            :class="freshnessBadge.className"
            data-testid="upstream-billing-freshness-badge"
          >
            <UIcon :name="freshnessBadge.icon" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ freshnessBadge.label }}</span>
          </span>
        </div>

        <!-- Failure / Stale / Rate-Guard / Anomaly Diagnostic Callout -->
        <div
          v-if="diagnosticBanner"
          class="upstream-callout rounded-lg border px-2.5 py-2 leading-relaxed"
          :class="diagnosticBanner.className"
          data-testid="upstream-billing-diagnostic"
        >
          <div class="flex items-start gap-1.5">
            <UIcon :name="diagnosticBanner.icon" class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            <div class="min-w-0 flex-1 space-y-0.5">
              <p class="font-medium wrap-anywhere">{{ diagnosticBanner.title }}</p>
              <p v-if="diagnosticBanner.subtitle" class="text-[11px] opacity-85 wrap-anywhere">
                {{ diagnosticBanner.subtitle }}
              </p>
            </div>
          </div>
        </div>

        <!-- Rate Comparison Strip (Upstream Declared vs Account Configured) -->
        <div
          v-if="drift && displayNumericRate !== null"
          class="upstream-callout rounded-lg border px-2.5 py-2"
          :class="driftCardClass"
          data-testid="upstream-billing-drift-card"
        >
          <div class="grid grid-cols-2 gap-2">
            <div>
              <p class="text-[10px] text-muted">{{ t('admin.accounts.upstreamBilling.compareDeclared') }}</p>
              <p class="mt-0.5 font-mono text-xs font-semibold tabular-nums text-highlighted">
                {{ formatMultiplier(drift.declaredRate) }}x
              </p>
            </div>
            <div class="text-right">
              <p class="text-[10px] text-muted">{{ t('admin.accounts.upstreamBilling.compareConfigured') }}</p>
              <p class="mt-0.5 font-mono text-xs font-semibold tabular-nums text-highlighted">
                {{ formatMultiplier(drift.configuredRate) }}x
              </p>
            </div>
          </div>
          <p class="mt-1.5 border-t border-default/60 pt-1.5 text-[11px] font-medium tabular-nums" :class="driftSummaryClass">
            {{ driftSummaryText }}
          </p>
        </div>

        <!-- Rate Formula & Schedule Breakdown -->
        <div class="space-y-1">
          <template v-if="hasEffectiveRate && data">
            <p>{{ t('admin.accounts.upstreamBilling.groupRate', { value: data.group_rate_multiplier }) }}</p>
            <p v-if="data.user_rate_multiplier != null">
              {{ t('admin.accounts.upstreamBilling.userRate', { value: data.user_rate_multiplier }) }}
            </p>
            <p>
              {{
                data.peak_rate_enabled
                  ? t('admin.accounts.upstreamBilling.peakRate', {
                      start: data.peak_start,
                      end: data.peak_end,
                      value: data.peak_rate_multiplier,
                      timezone: data.timezone
                    })
                  : t('admin.accounts.upstreamBilling.noPeakRate')
              }}
            </p>
            <p>{{ t('admin.accounts.upstreamBilling.effectiveRate', { value: currentEffectiveRate ?? '-' }) }}</p>
            <p>{{ t('admin.accounts.upstreamBilling.updatedAt', { value: formatDateWithElapsed(snapshot?.received_at) }) }}</p>
          </template>
          <template v-else-if="stale && lastDetectedRate != null">
            <p data-testid="upstream-billing-last-rate">
              {{ t('admin.accounts.upstreamBilling.lastDetectedRate', { value: lastDetectedRate }) }}
            </p>
            <p data-testid="upstream-billing-last-time">
              {{ t('admin.accounts.upstreamBilling.lastDetectedAt', { value: formatDate(snapshot?.received_at) }) }}
            </p>
            <p data-testid="upstream-billing-elapsed">
              {{ t('admin.accounts.upstreamBilling.elapsedSince', { value: elapsedSinceLastSuccess }) }}
            </p>
          </template>
          <p v-else class="text-muted">{{ statusLabel || '-' }}</p>

          <!-- Last Attempt / Failure Reason when failed or stale after retry -->
          <template v-if="showFailureTimeline">
            <p v-if="snapshot?.last_attempt_at" data-testid="upstream-billing-last-attempt">
              {{ t('admin.accounts.upstreamBilling.lastAttemptAt', { value: formatDateWithElapsed(snapshot.last_attempt_at) }) }}
            </p>
            <p v-if="failureReasonText" class="text-error wrap-anywhere" data-testid="upstream-billing-failure-reason">
              {{ t('admin.accounts.upstreamBilling.failureReason', { value: failureReasonText }) }}
            </p>
          </template>

          <p
            v-if="probeEnabled && globalProbeEnabled !== false && nextProbeAt"
            data-testid="upstream-billing-next-probe"
          >
            {{ t('admin.accounts.upstreamBilling.nextProbeAt', { value: formatDate(nextProbeAt) }) }}
          </p>
        </div>

        <!-- Per-Model Pricing Rules (when upstream declares model_time_pricing / model_rate_multipliers) -->
        <div
          v-if="modelPricing.items.length > 0"
          class="space-y-1 border-t border-default pt-2"
          data-testid="upstream-billing-model-pricing"
        >
          <p class="text-[11px] font-medium text-muted">
            {{ t('admin.accounts.upstreamBilling.modelPricingTitle') }}
          </p>
          <div class="space-y-1">
            <div
              v-for="item in modelPricing.items"
              :key="item.model"
              class="flex items-baseline justify-between gap-2 text-[11px]"
            >
              <span class="min-w-0 truncate font-mono text-default" :title="item.model">{{ item.model }}</span>
              <span class="shrink-0 font-mono tabular-nums text-muted">{{ item.summary }}</span>
            </div>
            <p v-if="modelPricing.extraCount > 0" class="text-[11px] text-dimmed">
              {{ t('admin.accounts.upstreamBilling.modelPricingMore', { count: modelPricing.extraCount }) }}
            </p>
          </div>
        </div>

        <!-- Probe Switch State -->
        <div class="space-y-1 border-t border-default pt-2">
          <p data-testid="upstream-billing-probe-state">
            {{ t('admin.accounts.upstreamBilling.accountProbeState') }}
            <span :class="probeEnabled ? 'text-success' : 'text-error'">
              {{ probeEnabled ? t('admin.accounts.upstreamBilling.enabled') : t('admin.accounts.upstreamBilling.disabled') }}
            </span>
          </p>
          <p v-if="rateSyncEnabled" class="text-[11px] text-muted" data-testid="upstream-billing-sync-state">
            {{ t('admin.accounts.upstreamBilling.syncRateManagedHint') }}
          </p>
          <p v-if="customIntervalSummary" class="text-[11px] text-muted tabular-nums" data-testid="upstream-billing-custom-interval">
            {{ customIntervalSummary }}
          </p>
          <p
            v-if="globalProbeEnabled === false"
            data-testid="upstream-billing-global-probe-state"
          >
            {{ t('admin.accounts.upstreamBilling.globalProbeState') }}
            <span class="text-error">{{ t('admin.accounts.upstreamBilling.disabled') }}</span>
          </p>
        </div>

        <!-- Interactive Action Footer -->
        <div
          v-if="!readOnly"
          class="flex flex-wrap items-center justify-end gap-1.5 border-t border-default pt-2"
        >
          <button
            v-if="canOverrideAnomaly && rateSyncRejectedReason && rateSyncRejectedValue !== null"
            type="button"
            class="upstream-popover-action inline-flex cursor-pointer items-center gap-1 rounded-md bg-warning/12 px-2 py-1 text-[11px] font-medium text-warning ring-1 ring-inset ring-warning/25 transition-[background-color,transform] duration-150 ease-out hover:bg-warning/20 active:scale-[0.97]"
            data-testid="upstream-billing-popover-override"
            @click.stop.prevent="$emit('override-anomaly')"
          >
            <UIcon name="i-lucide-shield-check" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ t('admin.accounts.upstreamBilling.rateSyncAnomalyOverride') }}</span>
          </button>
          <button
            v-if="canEditAccount && drift && drift.level !== 'matched'"
            type="button"
            class="upstream-popover-action inline-flex cursor-pointer items-center gap-1 rounded-md bg-elevated px-2 py-1 text-[11px] font-medium text-default ring-1 ring-inset ring-default transition-[background-color,color,transform] duration-150 ease-out hover:bg-accented/75 hover:text-highlighted active:scale-[0.97]"
            data-testid="upstream-billing-popover-edit"
            @click.stop.prevent="$emit('edit-account')"
          >
            <UIcon name="i-lucide-sliders-horizontal" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ t('admin.accounts.upstreamBilling.adjustAccountRate') }}</span>
          </button>
          <button
            type="button"
            class="upstream-popover-action inline-flex cursor-pointer items-center gap-1.5 rounded-md bg-elevated px-2.5 py-1 text-[11px] font-medium text-highlighted ring-1 ring-inset ring-default transition-[background-color,color,transform] duration-150 ease-out hover:bg-accented/75 hover:text-primary active:scale-[0.97] disabled:cursor-not-allowed disabled:opacity-60"
            :disabled="probing"
            data-testid="upstream-billing-popover-probe"
            @click.stop.prevent="$emit('probe')"
          >
            <UIcon
              name="i-lucide-refresh-cw"
              class="size-3 shrink-0"
              :class="probing ? 'animate-spin text-primary' : ''"
              aria-hidden="true"
            />
            <span>{{ freshness === 'failed' || freshness === 'failed_retained' ? t('admin.accounts.upstreamBalance.retryNow') : t('admin.accounts.upstreamBilling.probeNow') }}</span>
          </button>
        </div>
      </div>
    </HelpTooltip>

    <button
      v-if="!readOnly"
      type="button"
      class="upstream-probe-action inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted transition-[opacity,color,background-color,transform] duration-150 ease-out hover:bg-elevated hover:text-highlighted active:scale-95 focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary disabled:cursor-not-allowed disabled:opacity-60 max-md:size-8 [@media(pointer:coarse)]:relative [@media(pointer:coarse)]:after:absolute [@media(pointer:coarse)]:after:-inset-1.5 [@media(pointer:coarse)]:after:content-['']"
      :class="{ 'is-probing text-primary': probing }"
      :disabled="probing"
      :aria-label="t('admin.accounts.upstreamBilling.manualProbe')"
      :title="t('admin.accounts.upstreamBilling.manualProbe')"
      data-testid="upstream-billing-probe"
      @click.prevent="$emit('probe')"
    >
      <UIcon
        name="i-lucide-refresh-cw"
        class="size-3.5"
        :class="probing ? 'animate-spin' : ''"
        aria-hidden="true"
      />
    </button>
  </div>
  <span v-else class="text-sm text-dimmed">-</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { formatMultiplier } from '@/utils/formatters'
import type { Account } from '@/types'
import {
  UPSTREAM_BALANCE_FAILURE_KEYS,
  analyzeUpstreamRateDrift,
  extractUpstreamModelPricingSummaries,
  resolveProbeFailureCode,
  sanitizeUpstreamErrorDisplay,
  type UpstreamBillingProbeSnapshotExt,
  type UpstreamProbeFreshness
} from './upstreamBalance'

const props = withDefaults(defineProps<{
  account: Account
  now: number
  probing?: boolean
  globalProbeEnabled?: boolean
  readOnly?: boolean
  align?: 'start' | 'end'
  canOverrideAnomaly?: boolean
  canEditAccount?: boolean
}>(), {
  globalProbeEnabled: true,
  readOnly: false,
  align: 'start',
  canOverrideAnomaly: false,
  canEditAccount: false
})

defineEmits<{
  (event: 'probe'): void
  (event: 'override-anomaly'): void
  (event: 'edit-account'): void
}>()

const i18n = useI18n()
const t = i18n.t
const locale = computed(() => (typeof i18n.locale?.value === 'string' && i18n.locale.value) || 'en')
const CLOCK_SKEW_TOLERANCE_MS = 5 * 60 * 1000
// 探测资格已放宽到全部 API-key 平台（上游支持声明接口即可应答）。
const eligible = computed(() => props.account.type === 'apikey')
const snapshot = computed<UpstreamBillingProbeSnapshotExt | undefined>(
  () => props.account.extra?.upstream_billing_probe as UpstreamBillingProbeSnapshotExt | undefined
)
const data = computed(() => snapshot.value?.data)
const probeEnabled = computed(() => props.account.extra?.upstream_billing_probe_enabled === true)
const rateSyncEnabled = computed(() => props.account.extra?.upstream_billing_rate_sync_enabled === true)
const customRateIntervalMinutes = computed<number | null>(() => {
  const v = props.account.extra?.upstream_billing_probe_interval_minutes
  return typeof v === 'number' && Number.isInteger(v) && v > 0 ? v : null
})
const customBalanceIntervalMinutes = computed<number | null>(() => {
  const v = props.account.extra?.upstream_billing_probe_balance_interval_minutes
  return typeof v === 'number' && Number.isInteger(v) && v > 0 ? v : null
})
const customIntervalSummary = computed(() => {
  const rate = customRateIntervalMinutes.value
  const balance = customBalanceIntervalMinutes.value
  if (rate === null && balance === null) return ''
  const parts: string[] = []
  if (rate !== null) {
    parts.push(t('admin.accounts.upstreamBilling.customRateIntervalBadge', { minutes: rate }))
  }
  if (balance !== null) {
    parts.push(t('admin.accounts.upstreamBilling.customBalanceIntervalBadge', { minutes: balance }))
  }
  return `${t('admin.accounts.upstreamBilling.customIntervalPrefix')}${parts.join(' · ')}`
})
const rateGuardPause = computed(() => {
  if (props.account.schedulable) return null
  const raw = props.account.extra?.upstream_rate_guard_pause
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : null
})
const rateSyncRejectedReason = computed(() =>
  typeof snapshot.value?.rate_sync_rejected_reason === 'string'
    ? snapshot.value.rate_sync_rejected_reason.trim()
    : ''
)
const rateSyncRejectedValue = computed(() => {
  const val = snapshot.value?.rate_sync_rejected_value
  return typeof val === 'number' && Number.isFinite(val) && val > 0 ? val : null
})

const nextProbeAt = computed(() => {
  const value = snapshot.value?.rate_next_probe_at || snapshot.value?.next_probe_at
  return typeof value === 'string' && Number.isFinite(Date.parse(value)) ? value : ''
})
const receivedAt = computed(() =>
  typeof snapshot.value?.received_at === 'string' ? Date.parse(snapshot.value.received_at) : Number.NaN
)
const freshUntil = computed(() => {
  if (typeof snapshot.value?.fresh_until === 'string') return Date.parse(snapshot.value.fresh_until)
  if (snapshot.value?.status !== 'ok' || typeof snapshot.value.next_probe_at !== 'string') return Number.NaN
  const nextAt = Date.parse(snapshot.value.next_probe_at)
  return Number.isFinite(nextAt) && nextAt > receivedAt.value
    ? receivedAt.value + 2 * (nextAt - receivedAt.value)
    : Number.NaN
})
const validTimestamps = computed(() => {
  if (!Number.isFinite(receivedAt.value) || receivedAt.value > props.now + CLOCK_SKEW_TOLERANCE_MS) return false
  return Number.isFinite(freshUntil.value) && freshUntil.value > receivedAt.value
})
const stale = computed(() => {
  if (!snapshot.value) return false
  if (!Number.isFinite(receivedAt.value)) return snapshot.value.status === 'ok'
  if (!validTimestamps.value) return true
  return props.now > freshUntil.value
})
// True only when timestamps are structurally valid (not corrupt/future-skewed) and simply expired.
const naturallyExpired = computed(() => validTimestamps.value && props.now > freshUntil.value)

const parseMinute = (value?: string) => {
  if (typeof value !== 'string') return null
  const match = /^(\d{2}):(\d{2})$/.exec(value)
  if (!match) return null
  const hour = Number(match[1])
  const minute = Number(match[2])
  return hour < 24 && minute < 60 ? hour * 60 + minute : null
}
const minuteInTimeZone = (timestamp: number, timeZone?: string) => {
  if (!timeZone) return null
  try {
    const parts = new Intl.DateTimeFormat('en-GB', {
      timeZone,
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23'
    }).formatToParts(new Date(timestamp))
    const hour = Number(parts.find(part => part.type === 'hour')?.value)
    const minute = Number(parts.find(part => part.type === 'minute')?.value)
    return Number.isInteger(hour) && Number.isInteger(minute) ? hour * 60 + minute : null
  } catch {
    return null
  }
}

const peakActive = computed(() => {
  const billing = data.value
  if (!billing || billing.peak_rate_enabled !== true) return false
  const start = parseMinute(billing.peak_start)
  const end = parseMinute(billing.peak_end)
  const minute = minuteInTimeZone(props.now, billing.timezone)
  if (start == null || end == null || minute == null || start >= end) return false
  return minute >= start && minute < end
})

const currentEffectiveRate = computed(() => {
  const billing = data.value
  if (!billing) return null
  if (billing.billing_scope !== 'token') return null
  const base = billing.resolved_rate_multiplier
  if (typeof base !== 'number' || !Number.isFinite(base) || base < 0) return null
  if (typeof billing.peak_rate_enabled !== 'boolean') return null
  if (!billing.peak_rate_enabled) return base
  const start = parseMinute(billing.peak_start)
  const end = parseMinute(billing.peak_end)
  const minute = minuteInTimeZone(props.now, billing.timezone)
  const peak = billing.peak_rate_multiplier
  if (start == null || end == null || minute == null || start >= end || typeof peak !== 'number' || !Number.isFinite(peak) || peak < 0) return null
  const value = minute >= start && minute < end ? base * peak : base
  return Number.isFinite(value) ? value : null
})

const lastDetectedRate = computed(() => {
  const value = data.value?.effective_rate_multiplier
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
    ? Number(value.toPrecision(12))
    : null
})

const elapsedFrom = (iso?: string) => {
  const at = typeof iso === 'string' ? Date.parse(iso) : Number.NaN
  if (!Number.isFinite(at)) return ''
  const elapsedMinutes = Math.max(0, Math.floor((props.now - at) / 60_000))
  if (elapsedMinutes < 1) return t('admin.accounts.upstreamBilling.justNow')
  if (elapsedMinutes < 60) return t('admin.accounts.upstreamBilling.minutesAgo', { count: elapsedMinutes })
  const elapsedHours = Math.floor(elapsedMinutes / 60)
  if (elapsedHours < 24) return t('admin.accounts.upstreamBilling.hoursAgo', { count: elapsedHours })
  return t('admin.accounts.upstreamBilling.daysAgo', { count: Math.floor(elapsedHours / 24) })
}

const elapsedSinceLastSuccess = computed(() => elapsedFrom(snapshot.value?.received_at) || '-')

const effectiveRate = computed(() => {
  if (!validTimestamps.value || stale.value || !['ok', 'failed'].includes(snapshot.value?.status ?? '')) return '-'
  const value = currentEffectiveRate.value
  return value == null ? '-' : `${formatMultiplier(value)}x`
})
const hasEffectiveRate = computed(() => effectiveRate.value !== '-')

// When naturally expired (valid timestamps past fresh_until) and we have a previous valid rate,
// keep displaying the retained rate alongside a clear stale/failed status subline instead of hiding it.
const retainedRate = computed(() => {
  if (hasEffectiveRate.value) return null
  if (!naturallyExpired.value) return null
  if (!['ok', 'failed'].includes(snapshot.value?.status ?? '')) return null
  return lastDetectedRate.value
})

const displayNumericRate = computed<number | null>(() => {
  if (hasEffectiveRate.value && currentEffectiveRate.value !== null) return currentEffectiveRate.value
  if (retainedRate.value !== null) return retainedRate.value
  return null
})
const hasDisplayRate = computed(() => displayNumericRate.value !== null)

const failureCode = computed(() => resolveProbeFailureCode(snapshot.value))
const failureReasonText = computed(() => {
  const code = failureCode.value
  if (!code) return ''
  const localized = (UPSTREAM_BALANCE_FAILURE_KEYS as readonly string[]).includes(code)
    ? t(`admin.accounts.upstreamBalance.failure.${code}`)
    : sanitizeUpstreamErrorDisplay(code)
  const httpStatus = snapshot.value?.http_status
  if (httpStatus && httpStatus >= 400 && code === 'http_error') {
    return `${localized} (HTTP ${httpStatus})`
  }
  return localized
})

const freshness = computed<UpstreamProbeFreshness>(() => {
  if (!snapshot.value) return 'unprobed'
  if (snapshot.value.status === 'unsupported') return 'unsupported'
  if (snapshot.value.status === 'failed') {
    return hasDisplayRate.value ? 'failed_retained' : 'failed'
  }
  if (stale.value) return 'stale'
  if (hasEffectiveRate.value) return 'fresh'
  return 'unprobed'
})

const configuredAccountRate = computed(() => {
  const raw = props.account.rate_multiplier
  return typeof raw === 'number' && Number.isFinite(raw) && raw > 0 ? raw : null
})

const drift = computed(() => {
  if (!hasDisplayRate.value || configuredAccountRate.value === null) return null
  return analyzeUpstreamRateDrift(displayNumericRate.value, configuredAccountRate.value)
})

const modelPricing = computed(() => extractUpstreamModelPricingSummaries(data.value, 5))

const statusLabel = computed(() => {
  if (!snapshot.value) return t('admin.accounts.upstreamBilling.notProbed')
  if (snapshot.value.status === 'unsupported') return t('admin.accounts.upstreamBilling.unsupported')
  if (snapshot.value.status === 'failed') return t('admin.accounts.upstreamBilling.failed')
  if (stale.value) return t('admin.accounts.upstreamBilling.stale')
  return ''
})

const statusClass = computed(() => {
  if (!snapshot.value) return 'text-dimmed'
  if (snapshot.value.status === 'unsupported') return 'text-muted'
  if (snapshot.value.status === 'failed') return 'text-error'
  if (stale.value) return 'text-warning'
  return ''
})

// Always print the number when available (including when rate sync matches account multiplier).
const primaryValue = computed(() => {
  if (hasEffectiveRate.value) return effectiveRate.value
  if (retainedRate.value !== null) return `${formatMultiplier(retainedRate.value)}x`
  return statusLabel.value || '-'
})

const primaryClass = computed(() => {
  if (hasDisplayRate.value) {
    if (rateGuardPause.value || drift.value?.level === 'higher_risk') {
      return 'font-mono font-semibold tabular-nums tracking-[-0.01em] text-error'
    }
    if (drift.value?.level === 'higher_mild') {
      return 'font-mono font-semibold tabular-nums tracking-[-0.01em] text-warning'
    }
    if (freshness.value === 'stale' || freshness.value === 'failed_retained') {
      return 'font-mono font-semibold tabular-nums tracking-[-0.01em] text-toned'
    }
    return 'font-mono font-semibold tabular-nums tracking-[-0.01em] text-highlighted'
  }
  return `font-medium ${statusClass.value || 'text-dimmed'}`
})

const headlineIcon = computed(() => {
  if (!hasDisplayRate.value && freshness.value === 'failed') return 'i-lucide-triangle-alert'
  return ''
})
const headlineIconClass = computed(() => 'text-error')

const statusSubline = computed(() => {
  if (!hasDisplayRate.value) {
    if (freshness.value === 'failed' && snapshot.value?.http_status) {
      return `HTTP ${snapshot.value.http_status}`
    }
    return ''
  }
  const age = elapsedFrom(snapshot.value?.received_at)
  if (freshness.value === 'failed_retained') {
    if (stale.value && age) {
      return t('admin.accounts.upstreamBalance.failedAgeShort', {
        reason: t('admin.accounts.upstreamBilling.failed'),
        age
      })
    }
    return t('admin.accounts.upstreamBilling.failed')
  }
  if (freshness.value === 'stale') {
    return age
      ? t('admin.accounts.upstreamBalance.staleShort', { value: age })
      : t('admin.accounts.upstreamBilling.stale')
  }
  return ''
})

const statusSublineIcon = computed(() => {
  if (freshness.value === 'failed_retained') return 'i-lucide-triangle-alert'
  if (freshness.value === 'stale') return 'i-lucide-clock'
  return ''
})

const statusSublineClass = computed(() => {
  if (freshness.value === 'failed_retained' || freshness.value === 'failed') return 'text-error'
  if (freshness.value === 'stale') return 'text-warning'
  return 'text-muted'
})

const driftBadge = computed(() => {
  const d = drift.value
  if (!d || d.level === 'matched') return null
  const pct = Math.max(1, Math.round(Math.abs(d.deltaPercent)))
  if (d.level === 'higher_risk') {
    return {
      icon: 'i-lucide-trending-up',
      className: 'text-error',
      label: t('admin.accounts.upstreamBilling.driftHigherShort', { percent: pct })
    }
  }
  if (d.level === 'higher_mild') {
    return {
      icon: 'i-lucide-trending-up',
      className: 'text-warning',
      label: t('admin.accounts.upstreamBilling.driftHigherShort', { percent: pct })
    }
  }
  return {
    icon: 'i-lucide-trending-down',
    className: 'text-info',
    label: t('admin.accounts.upstreamBilling.driftLowerShort', { percent: pct })
  }
})

const driftCardClass = computed(() => {
  const level = drift.value?.level
  if (level === 'higher_risk') return 'border-error/25 bg-error/8'
  if (level === 'higher_mild') return 'border-warning/25 bg-warning/8'
  if (level === 'lower_drift') return 'border-info/25 bg-info/8'
  return 'border-default bg-elevated/55'
})

const driftSummaryClass = computed(() => {
  const level = drift.value?.level
  if (level === 'higher_risk') return 'text-error'
  if (level === 'higher_mild') return 'text-warning'
  if (level === 'lower_drift') return 'text-info'
  return 'text-success'
})

const driftSummaryText = computed(() => {
  const d = drift.value
  if (!d) return ''
  if (d.level === 'matched') return t('admin.accounts.upstreamBilling.driftMatched')
  const absDelta = formatMultiplier(Math.abs(d.delta))
  const absPct = Math.max(1, Math.round(Math.abs(d.deltaPercent)))
  if (d.isLossRisk) {
    return t('admin.accounts.upstreamBilling.driftLossRisk', { delta: absDelta, percent: absPct })
  }
  return t('admin.accounts.upstreamBilling.driftLowerDetail', { delta: absDelta, percent: absPct })
})

const freshnessBadge = computed(() => {
  switch (freshness.value) {
    case 'fresh':
      return {
        label: t('admin.accounts.upstreamBalance.freshness.fresh'),
        icon: 'i-lucide-check-circle-2',
        className: 'bg-success/10 text-success ring-success/20'
      }
    case 'stale':
      return {
        label: t('admin.accounts.upstreamBalance.freshness.stale'),
        icon: 'i-lucide-clock',
        className: 'bg-warning/10 text-warning ring-warning/25'
      }
    case 'failed_retained':
    case 'failed':
      return {
        label: t('admin.accounts.upstreamBalance.freshness.failed'),
        icon: 'i-lucide-triangle-alert',
        className: 'bg-error/10 text-error ring-error/25'
      }
    case 'unsupported':
      return {
        label: t('admin.accounts.upstreamBilling.unsupported'),
        icon: 'i-lucide-minus-circle',
        className: 'bg-elevated text-muted ring-default'
      }
    default:
      return {
        label: t('admin.accounts.upstreamBilling.notProbed'),
        icon: 'i-lucide-circle-dashed',
        className: 'bg-elevated text-muted ring-default'
      }
  }
})

const diagnosticBanner = computed(() => {
  if (rateGuardPause.value) {
    const pause = rateGuardPause.value
    const rate = formatMultiplier(pause.upstream_rate ?? 0)
    const threshold = formatMultiplier(pause.threshold ?? 0)
    return {
      icon: 'i-lucide-shield-alert',
      className: 'border-error/25 bg-error/8 text-error',
      title: t('admin.accounts.schedulableRateGuardPause'),
      subtitle: pause.reason === 'exceeded_selling_price'
        ? t('admin.accounts.schedulableRateGuardPauseHintSelling', {
            rate,
            threshold,
            group: pause.group_name || `#${pause.group_id ?? ''}`
          })
        : t('admin.accounts.schedulableRateGuardPauseHintCustom', { rate, threshold })
    }
  }
  if (rateSyncRejectedReason.value) {
    return {
      icon: 'i-lucide-alert-octagon',
      className: 'border-warning/25 bg-warning/8 text-warning',
      title: t('admin.accounts.upstreamBilling.rateSyncAnomalyBadge'),
      subtitle: sanitizeUpstreamErrorDisplay(rateSyncRejectedReason.value)
    }
  }
  if (freshness.value === 'failed' || freshness.value === 'failed_retained') {
    return {
      icon: 'i-lucide-triangle-alert',
      className: 'border-error/25 bg-error/8 text-error',
      title: failureReasonText.value || t('admin.accounts.upstreamBilling.probeFailed'),
      subtitle: freshness.value === 'failed_retained'
        ? t('admin.accounts.upstreamBalance.keptLastValueNote')
        : ''
    }
  }
  if (freshness.value === 'stale') {
    const age = elapsedFrom(snapshot.value?.received_at)
    return {
      icon: 'i-lucide-clock',
      className: 'border-warning/25 bg-warning/8 text-warning',
      title: age
        ? t('admin.accounts.upstreamBalance.staleBannerTitle', { value: age })
        : t('admin.accounts.upstreamBalance.freshness.stale'),
      subtitle: !probeEnabled.value
        ? t('admin.accounts.upstreamBalance.staleProbeDisabledHint')
        : t('admin.accounts.upstreamBalance.staleNote')
    }
  }
  return null
})

const showFailureTimeline = computed(() => Boolean(
  snapshot.value && (
    freshness.value === 'failed' ||
    freshness.value === 'failed_retained' ||
    (freshness.value === 'stale' && Boolean(failureCode.value))
  )
))

const formatDate = (value?: string) => value && Number.isFinite(Date.parse(value))
  ? new Date(value).toLocaleString(locale.value, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit'
    })
  : '-'

const formatDateWithElapsed = (value?: string) => {
  const formatted = formatDate(value)
  if (formatted === '-') return '-'
  const age = elapsedFrom(value)
  if (!age) return formatted
  if (age === t('admin.accounts.upstreamBilling.justNow')) return `${formatted} · ${age}`
  return `${formatted} · ${t('admin.accounts.upstreamBalance.agoShort', { value: age })}`
}

const ariaLabel = computed(() => {
  const parts = [t('admin.accounts.columns.upstreamBillingRate'), primaryValue.value]
  if (statusSubline.value) parts.push(statusSubline.value)
  else if (driftBadge.value) parts.push(driftBadge.value.label)
  return parts.join('，')
})
</script>

<style scoped>
@media (prefers-reduced-motion: reduce) {
  .upstream-cell-trigger,
  .upstream-popover-action,
  .upstream-probe-action {
    transition: none;
  }
}
</style>

<style>
[data-field='upstream_billing_rate'] .upstream-cell {
  justify-content: flex-end;
}

[data-field='upstream_billing_rate'] .upstream-cell .upstream-cell-trigger {
  margin-left: 0;
  margin-right: -0.375rem;
  align-items: flex-end;
  text-align: right;
}

@media (hover: hover) and (pointer: fine) {
  [data-data-table] tbody tr[data-row-id] .upstream-cell .upstream-probe-action:not(.is-probing) {
    opacity: 0;
  }

  [data-data-table] tbody tr[data-row-id]:hover .upstream-cell .upstream-probe-action,
  [data-data-table] tbody tr[data-row-id]:focus-within .upstream-cell .upstream-probe-action,
  .upstream-cell:hover .upstream-probe-action,
  .upstream-cell:focus-within .upstream-probe-action {
    opacity: 1;
  }
}
</style>

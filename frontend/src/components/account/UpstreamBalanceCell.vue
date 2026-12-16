<template>
  <span
    v-if="view.state === 'not_applicable'"
    class="block text-sm text-dimmed"
    :class="align === 'start' ? 'text-left' : 'w-36 text-right max-md:w-auto'"
    data-testid="upstream-balance-na"
  >
    <span aria-hidden="true">—</span>
    <span class="sr-only">{{ t('admin.accounts.upstreamBalance.notApplicable') }}</span>
  </span>
  <!-- Fixed desktop width, right aligned: every state occupies the same box so amounts align
       vertically without jumping when a probe finishes. Mobile cards relax to natural width. -->
  <div
    v-else
    class="upstream-cell flex items-center gap-1"
    :class="align === 'start' ? 'justify-start' : 'min-w-36 justify-end max-md:min-w-0'"
    :data-balance-state="view.state"
    :data-balance-freshness="view.freshness"
    data-testid="upstream-balance-cell"
  >
    <HelpTooltip
      trigger="auto"
      class="ml-0! min-w-0"
      :class="align === 'start' ? '' : 'flex-1 justify-end'"
      width-class="w-80 max-w-[calc(100vw-1.5rem)]"
    >
      <template #trigger>
        <button
          type="button"
          class="upstream-cell-trigger flex min-w-0 cursor-pointer flex-col rounded-md px-1.5 py-0.5 leading-tight transition-[background-color,color,transform] duration-150 ease-out hover:bg-elevated/85 active:scale-[0.98] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
          :class="align === 'start' ? '-ml-1.5 items-start text-left' : '-mr-1.5 items-end text-right'"
          :aria-label="ariaLabel"
          data-testid="upstream-balance-trigger"
        >
          <span class="flex items-center gap-1.5 text-[13px] leading-5" :class="headlineClass">
            <span
              v-if="alertDotClass"
              class="size-1.5 shrink-0 rounded-full"
              :class="alertDotClass"
              aria-hidden="true"
              data-testid="upstream-balance-alert-dot"
            />
            <UIcon
              v-if="headlineIcon"
              :name="headlineIcon"
              class="size-3.5 shrink-0"
              :class="view.state === 'reading' ? 'animate-spin text-primary' : ''"
              aria-hidden="true"
            />
            <span
              v-if="showKeyScopePrefix"
              class="rounded bg-elevated px-1 py-px text-[10px] font-medium leading-3.5 text-muted ring-1 ring-inset ring-default"
              data-testid="upstream-balance-key-prefix"
            >{{ t('admin.accounts.upstreamBalance.keyQuotaShort') }}</span>
            <span
              :class="isAmount ? 'font-mono font-semibold tabular-nums tracking-[-0.01em]' : 'font-medium'"
              class="whitespace-nowrap"
              data-testid="upstream-balance-value"
            >{{ headline }}</span>
          </span>

          <!-- Secondary line: strictly non-duplicate. Shows failure/stale status, distinct wallet
               comparison, quota progress, or scope label — never repeats the headline amount. -->
          <span
            v-if="statusSubline"
            class="mt-0.5 inline-flex items-center gap-1 whitespace-nowrap text-[11px] font-medium leading-4 tabular-nums"
            :class="statusSublineClass"
            data-testid="upstream-balance-subline"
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
            v-else-if="walletComparisonText"
            class="mt-0.5 whitespace-nowrap font-mono text-[11px] leading-4 tabular-nums text-muted"
            data-testid="upstream-balance-wallet-state"
          >
            {{ walletComparisonText }}
          </span>
          <span
            v-else-if="usageProgressSubline"
            class="mt-0.5 inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4 tabular-nums"
            :class="usageProgressClass"
            data-testid="upstream-balance-subline"
          >
            <span
              class="inline-flex h-1 w-6 overflow-hidden rounded-full bg-accented/75"
              aria-hidden="true"
            >
              <span
                class="h-full rounded-full transition-[width] duration-200 ease-out"
                :class="usageBarFillClass"
                :style="{ width: `${Math.min(100, Math.max(4, Math.round(view.usedPercent ?? 0)))}%` }"
              />
            </span>
            <span>{{ usageProgressSubline }}</span>
          </span>
          <span
            v-else-if="secondaryMetaSubline"
            class="mt-0.5 whitespace-nowrap text-[11px] leading-4 text-muted"
            data-testid="upstream-balance-subline"
          >
            {{ secondaryMetaSubline }}
          </span>
        </button>
      </template>

      <div class="upstream-popover-body space-y-2.5 text-xs">
        <!-- Popover Header + Semantic Freshness Pill -->
        <div class="flex items-center justify-between gap-2">
          <span class="font-semibold text-highlighted">
            {{ t('admin.accounts.columns.upstreamBalance') }}
          </span>
          <span
            class="upstream-status-pill inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset"
            :class="freshnessBadge.className"
            data-testid="upstream-balance-freshness-badge"
          >
            <UIcon :name="freshnessBadge.icon" class="size-3 shrink-0" aria-hidden="true" />
            <span>{{ freshnessBadge.label }}</span>
          </span>
        </div>

        <!-- Failure / Retrying / Stale Diagnostic Banner -->
        <div
          v-if="diagnosticBanner"
          class="upstream-callout rounded-lg border px-2.5 py-2 leading-relaxed"
          :class="diagnosticBanner.className"
          data-testid="upstream-balance-diagnostic"
        >
          <div class="flex items-start gap-1.5">
            <UIcon
              :name="diagnosticBanner.icon"
              class="mt-0.5 size-3.5 shrink-0"
              aria-hidden="true"
            />
            <div class="min-w-0 flex-1 space-y-0.5">
              <p class="font-medium wrap-anywhere">{{ diagnosticBanner.title }}</p>
              <p v-if="diagnosticBanner.subtitle" class="text-[11px] opacity-85 wrap-anywhere">
                {{ diagnosticBanner.subtitle }}
              </p>
            </div>
          </div>
        </div>

        <!-- Auto-Pause / Low-Balance Alert Banner -->
        <div
          v-if="alertBannerText"
          class="upstream-callout flex items-start gap-1.5 rounded-lg border px-2.5 py-2 leading-relaxed"
          :class="isAutoPaused ? 'border-error/25 bg-error/8 text-error' : 'border-warning/25 bg-warning/8 text-warning'"
          data-testid="upstream-balance-alert-banner"
        >
          <UIcon name="i-lucide-bell-ring" class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          <span class="min-w-0 flex-1 font-medium wrap-anywhere">{{ alertBannerText }}</span>
        </div>

        <!-- Structured Details -->
        <dl v-if="detailRows.length > 0" class="space-y-1.5" data-testid="upstream-balance-details">
          <div v-for="row in detailRows" :key="row.key" class="flex items-baseline gap-3" :data-detail="row.key">
            <dt class="shrink-0 text-muted">{{ row.label }}</dt>
            <dd
              class="ml-auto min-w-0 text-right text-default [overflow-wrap:anywhere]"
              :class="[row.mono ? 'font-mono tabular-nums' : '', row.toneClass]"
            >
              {{ row.value }}
            </dd>
          </div>
        </dl>

        <!-- Contextual Notes -->
        <p
          v-if="view.unitAssumed"
          class="border-t border-default pt-2 text-[11px] leading-relaxed text-warning"
          data-testid="upstream-balance-unit-assumed"
        >
          {{ t('admin.accounts.upstreamBalance.unitAssumed') }}
        </p>
        <p
          v-if="hasDistinctWalletForNote"
          class="border-t border-default pt-2 text-[11px] leading-relaxed text-muted"
          data-testid="upstream-balance-wallet-note"
        >
          {{ t('admin.accounts.upstreamBalance.walletNote') }}
        </p>
        <p
          v-if="noteText"
          class="border-t border-default pt-2 text-[11px] leading-relaxed text-muted"
          data-testid="upstream-balance-note"
        >
          {{ noteText }}
        </p>

        <!-- One-Click Retry / Refresh Footer -->
        <div
          v-if="!readOnly && view.state !== 'official'"
          class="flex items-center justify-end border-t border-default pt-2"
        >
          <button
            type="button"
            class="upstream-popover-action inline-flex cursor-pointer items-center gap-1.5 rounded-md bg-elevated px-2.5 py-1 text-[11px] font-medium text-highlighted ring-1 ring-inset ring-default transition-[background-color,color,border-color,transform] duration-150 ease-out hover:bg-accented/75 hover:text-primary active:scale-[0.97] disabled:cursor-not-allowed disabled:opacity-60"
            :disabled="probing"
            data-testid="upstream-balance-popover-probe"
            @click.stop.prevent="$emit('probe')"
          >
            <UIcon
              name="i-lucide-refresh-cw"
              class="size-3 shrink-0"
              :class="probing ? 'animate-spin text-primary' : ''"
              aria-hidden="true"
            />
            <span>{{ popoverActionLabel }}</span>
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
      :aria-label="t('admin.accounts.upstreamBalance.manualProbe')"
      :title="t('admin.accounts.upstreamBalance.manualProbe')"
      data-testid="upstream-balance-probe"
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
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type { Account } from '@/types'
import {
  UPSTREAM_BALANCE_FAILURE_KEYS,
  formatUpstreamAmount,
  sanitizeUpstreamErrorDisplay,
  upstreamBalanceView,
  upstreamKindOf,
  type UpstreamBillingProbeSnapshotExt
} from './upstreamBalance'

const props = withDefaults(defineProps<{
  account: Account
  now: number
  probing?: boolean
  // 'end' (list column): fixed width, right aligned so amounts line up. 'start' (detail panel): follows its heading.
  align?: 'end' | 'start'
  // Hides the manual refresh button for viewers that may not trigger an upstream read.
  readOnly?: boolean
  // Keeps copy 100% white-label inside subsite self-operated consoles.
  whiteLabel?: boolean
}>(), { align: 'end', probing: false, readOnly: false, whiteLabel: false })

defineEmits<{ (event: 'probe'): void }>()

const i18n = useI18n()
const t = i18n.t
const locale = computed(() => (typeof i18n.locale?.value === 'string' && i18n.locale.value) || 'en')

const view = computed(() => upstreamBalanceView(props.account, props.now))
const kind = computed(() => upstreamKindOf(props.account))
const snapshot = computed<UpstreamBillingProbeSnapshotExt | undefined>(
  () => props.account.extra?.upstream_billing_probe as UpstreamBillingProbeSnapshotExt | undefined
)
const amountUnit = computed(() => view.value.amountUnit ?? view.value.data?.unit)
const walletUnit = computed(() => view.value.walletUnit ?? amountUnit.value)
const money = (value: number, customUnit?: string) => formatUpstreamAmount(value, customUnit ?? amountUnit.value, locale.value)
const isAmount = computed(() => view.value.state === 'value' || view.value.state === 'wallet')

const balanceAlertState = computed(() => props.account.extra?.upstream_balance_alert_state ?? null)
const balanceAlertConfig = computed(() => props.account.extra?.upstream_balance_alert ?? null)
const balancePause = computed(() => props.account.extra?.upstream_balance_pause ?? null)
const isAutoPaused = computed(() => !props.account.schedulable && Boolean(balancePause.value))
const isAlerting = computed(() => balanceAlertState.value?.alerting === true)

const alertDotClass = computed(() => {
  if (!isAmount.value) return ''
  if (isAutoPaused.value) return 'bg-error ring-2 ring-error/20'
  if (isAlerting.value) return 'bg-warning ring-2 ring-warning/20'
  return ''
})

const hasWalletComparison = computed(() =>
  view.value.walletBalance !== undefined || view.value.walletUnavailableStatus !== undefined
)

const showKeyScopePrefix = computed(() =>
  view.value.state === 'value' && hasWalletComparison.value
)

const walletComparisonText = computed(() => {
  const v = view.value
  if (v.walletBalance !== undefined) {
    return t('admin.accounts.upstreamBalance.walletShort', { value: money(v.walletBalance, walletUnit.value) })
  }
  if (v.walletUnavailableStatus === 'forbidden') {
    return t('admin.accounts.upstreamBalance.walletShort', { value: t('admin.accounts.upstreamBalance.forbidden') })
  }
  if (v.walletUnavailableStatus === 'unlimited') {
    return t('admin.accounts.upstreamBalance.walletShort', { value: t('admin.accounts.upstreamBalance.unlimited') })
  }
  return ''
})

const headline = computed(() => {
  const v = view.value
  switch (v.state) {
    case 'value':
    case 'wallet':
      return money(v.amount ?? 0)
    case 'invalid_key':
    case 'ip_forbidden':
    case 'rate_limited':
      return t(`admin.accounts.upstreamBalance.failure.${v.state}`)
    case 'unlimited':
      return t('admin.accounts.upstreamBalance.unlimited')
    case 'used_only':
      return t('admin.accounts.upstreamBalance.notProvided')
    case 'official':
      return t('admin.accounts.upstreamBalance.official')
    case 'unsupported':
      return t('admin.accounts.upstreamBalance.unsupported')
    case 'failed':
      return t('admin.accounts.upstreamBalance.failed')
    case 'reading':
      return t('admin.accounts.upstreamBalance.reading')
    default:
      return t('admin.accounts.upstreamBalance.notRead')
  }
})

const headlineIcon = computed(() => {
  const v = view.value
  if (v.state === 'failed' || v.state === 'invalid_key' || v.state === 'ip_forbidden' || v.state === 'rate_limited') {
    return 'i-lucide-triangle-alert'
  }
  if (v.state === 'reading') return 'i-lucide-loader-circle'
  if (v.state === 'unlimited') return 'i-lucide-infinity'
  return ''
})

const headlineClass = computed(() => {
  const v = view.value
  if (v.state === 'failed' || v.state === 'invalid_key' || v.state === 'ip_forbidden') return 'text-error'
  if (v.state === 'rate_limited') return 'text-warning'
  if (isAmount.value) {
    if ((v.amount ?? 0) < 0 || isAutoPaused.value) return 'text-error'
    if (v.freshness === 'failed_retained' || v.freshness === 'stale') return 'text-toned'
    if (isAlerting.value) return 'text-warning'
    return 'text-highlighted'
  }
  if (v.state === 'unlimited') return v.stale ? 'text-toned' : 'text-highlighted'
  return 'text-dimmed'
})

const elapsed = (iso?: string) => {
  const at = typeof iso === 'string' ? Date.parse(iso) : Number.NaN
  if (!Number.isFinite(at)) return ''
  const minutes = Math.max(0, Math.floor((props.now - at) / 60_000))
  if (minutes < 1) return t('admin.accounts.upstreamBilling.justNow')
  if (minutes < 60) return t('admin.accounts.upstreamBilling.minutesAgo', { count: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return t('admin.accounts.upstreamBilling.hoursAgo', { count: hours })
  return t('admin.accounts.upstreamBilling.daysAgo', { count: Math.floor(hours / 24) })
}

const failureText = (code?: string) => {
  if (!code) return ''
  if ((UPSTREAM_BALANCE_FAILURE_KEYS as readonly string[]).includes(code)) {
    return t(`admin.accounts.upstreamBalance.failure.${code}`)
  }
  return sanitizeUpstreamErrorDisplay(code)
}

const shortFailureLabel = (code?: string) => {
  if (!code) return t('admin.accounts.upstreamBalance.lastReadFailedShort')
  if (code === 'invalid_key' || code === 'ip_forbidden' || code === 'rate_limited' || code === 'timeout' || code === 'blocked_host') {
    return failureText(code)
  }
  return t('admin.accounts.upstreamBalance.lastReadFailedShort')
}

const statusSubline = computed(() => {
  const v = view.value
  if (v.state === 'value' || v.state === 'wallet' || v.state === 'unlimited') {
    const age = elapsed(v.balance?.received_at)
    if (v.freshness === 'failed_retained') {
      const shortErr = shortFailureLabel(v.failureCode)
      return age && v.stale
        ? t('admin.accounts.upstreamBalance.failedAgeShort', { reason: shortErr, age })
        : shortErr
    }
    if (v.freshness === 'stale') {
      return age
        ? t('admin.accounts.upstreamBalance.staleShort', { value: age })
        : t('admin.accounts.upstreamBilling.stale')
    }
    if (v.freshness === 'retrying_retained') {
      return t('admin.accounts.upstreamBalance.retryingShort')
    }
  }
  if (v.state === 'failed' && v.balance?.http_status) {
    return `HTTP ${v.balance.http_status}`
  }
  return ''
})

const statusSublineIcon = computed(() => {
  const v = view.value
  if (v.freshness === 'failed_retained') return 'i-lucide-triangle-alert'
  if (v.freshness === 'stale') return 'i-lucide-clock'
  if (v.freshness === 'retrying_retained') return 'i-lucide-refresh-cw'
  return ''
})

const statusSublineClass = computed(() => {
  const v = view.value
  if (v.freshness === 'failed_retained' || v.state === 'failed') return 'text-error'
  if (v.freshness === 'stale' || v.freshness === 'retrying_retained') return 'text-warning'
  return 'text-muted'
})

const usageProgressSubline = computed(() => {
  const v = view.value
  if (v.state !== 'value' || v.usedPercent === undefined) return ''
  return t('admin.accounts.upstreamBalance.usedPercent', { value: Math.round(v.usedPercent) })
})

const usageProgressClass = computed(() => {
  const pct = view.value.usedPercent ?? 0
  if (pct >= 98) return 'text-error font-medium'
  if (pct >= 85) return 'text-warning font-medium'
  return 'text-muted'
})

const usageBarFillClass = computed(() => {
  const pct = view.value.usedPercent ?? 0
  if (pct >= 98) return 'bg-error'
  if (pct >= 85) return 'bg-warning'
  return 'bg-primary/70'
})

const secondaryMetaSubline = computed(() => {
  const v = view.value
  if (v.state === 'wallet') {
    return v.keyUnlimited
      ? t('admin.accounts.upstreamBalance.keyUnlimitedWalletShort')
      : t('admin.accounts.upstreamBalance.walletOnlyShort')
  }
  if (v.state === 'used_only') {
    return t('admin.accounts.upstreamBalance.usedShort', { value: money(v.used ?? 0) })
  }
  return ''
})

const freshnessBadge = computed(() => {
  const v = view.value
  switch (v.freshness) {
    case 'fresh':
      return {
        label: t('admin.accounts.upstreamBalance.freshness.fresh'),
        icon: 'i-lucide-check-circle-2',
        className: 'bg-success/10 text-success ring-success/20'
      }
    case 'retrying_retained':
      return {
        label: t('admin.accounts.upstreamBalance.freshness.retrying'),
        icon: 'i-lucide-refresh-cw',
        className: 'bg-warning/10 text-warning ring-warning/25'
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
    case 'reading':
      return {
        label: t('admin.accounts.upstreamBalance.reading'),
        icon: 'i-lucide-loader-circle',
        className: 'bg-primary/10 text-primary ring-primary/20'
      }
    case 'unsupported':
      return {
        label: v.state === 'official'
          ? t('admin.accounts.upstreamBalance.official')
          : t('admin.accounts.upstreamBalance.unsupported'),
        icon: 'i-lucide-minus-circle',
        className: 'bg-elevated text-muted ring-default'
      }
    default:
      return {
        label: t('admin.accounts.upstreamBalance.notRead'),
        icon: 'i-lucide-circle-dashed',
        className: 'bg-elevated text-muted ring-default'
      }
  }
})

const diagnosticBanner = computed(() => {
  const v = view.value
  const reason = failureText(v.failureCode)
  const httpSuffix = v.balance?.http_status && v.balance.http_status >= 400 ? ` (HTTP ${v.balance.http_status})` : ''
  const retryPart = v.retryCount > 0 ? t('admin.accounts.upstreamBalance.retryCountNote', { count: v.retryCount }) : ''

  if (v.freshness === 'failed_retained') {
    const title = reason
      ? `${reason}${httpSuffix}`
      : `${t('admin.accounts.upstreamBalance.lastReadFailedShort')}${httpSuffix}`
    const baseNote = t('admin.accounts.upstreamBalance.keptLastValueNote')
    const subtitle = retryPart
      ? `${baseNote.replace(/[。.]+$/, '')} · ${retryPart}`
      : baseNote
    return {
      icon: 'i-lucide-triangle-alert',
      className: 'border-error/25 bg-error/8 text-error',
      title,
      subtitle
    }
  }
  if (v.freshness === 'failed') {
    const title = reason
      ? `${reason}${httpSuffix}`
      : `${t('admin.accounts.upstreamBalance.failed')}${httpSuffix}`
    return {
      icon: 'i-lucide-triangle-alert',
      className: 'border-error/25 bg-error/8 text-error',
      title,
      subtitle: retryPart
    }
  }
  if (v.freshness === 'retrying_retained') {
    const title = reason
      ? `${t('admin.accounts.upstreamBalance.retryingWithReason', { reason })}${httpSuffix}`
      : t('admin.accounts.upstreamBalance.retryingShort')
    return {
      icon: 'i-lucide-refresh-cw',
      className: 'border-warning/25 bg-warning/8 text-warning',
      title,
      subtitle: retryPart || t('admin.accounts.upstreamBalance.keptLastValueNote')
    }
  }
  if (v.freshness === 'stale') {
    const age = elapsed(v.balance?.received_at)
    const probeDisabled = props.account.extra?.upstream_billing_probe_enabled === false
    return {
      icon: 'i-lucide-clock',
      className: 'border-warning/25 bg-warning/8 text-warning',
      title: age
        ? t('admin.accounts.upstreamBalance.staleBannerTitle', { value: age })
        : t('admin.accounts.upstreamBalance.freshness.stale'),
      subtitle: probeDisabled
        ? t('admin.accounts.upstreamBalance.staleProbeDisabledHint')
        : t('admin.accounts.upstreamBalance.staleNote')
    }
  }
  return null
})

const alertBannerText = computed(() => {
  if (isAutoPaused.value && balancePause.value) {
    const threshold = typeof balancePause.value.threshold === 'number' && Number.isFinite(balancePause.value.threshold)
      ? money(balancePause.value.threshold, balancePause.value.unit ?? amountUnit.value)
      : ''
    return threshold
      ? t('admin.accounts.upstreamBalance.autoPausedBanner', { threshold })
      : t('admin.accounts.upstreamBalance.autoPausedBannerGeneric')
  }
  if (isAlerting.value) {
    const rawThreshold = balanceAlertConfig.value?.threshold
    const threshold = typeof rawThreshold === 'number' && Number.isFinite(rawThreshold)
      ? money(rawThreshold, balanceAlertState.value?.unit ?? amountUnit.value)
      : ''
    return threshold
      ? t('admin.accounts.upstreamBalance.alertingBanner', { threshold })
      : t('admin.accounts.upstreamBalanceAlert.statusAlerting')
  }
  return ''
})

const formatDate = (value?: string) => {
  const at = typeof value === 'string' ? Date.parse(value) : Number.NaN
  if (!Number.isFinite(at)) return ''
  return new Date(at).toLocaleString(locale.value, { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

const formatDateWithElapsed = (value?: string) => {
  const formatted = formatDate(value)
  if (!formatted) return ''
  const age = elapsed(value)
  if (!age) return formatted
  if (age === t('admin.accounts.upstreamBilling.justNow')) return `${formatted} · ${age}`
  return `${formatted} · ${t('admin.accounts.upstreamBalance.agoShort', { value: age })}`
}

const sourceText = (source?: string) => {
  if (!source) return ''
  if (source === 'standard_usage' || (props.whiteLabel && source === 'sub2api_usage')) {
    return t('admin.accounts.upstreamBalance.source.standard_usage')
  }
  return ['sub2api_usage', 'standard_usage', 'newapi_token_usage', 'openai_billing_subscription', 'custom_usage'].includes(source)
    ? t(`admin.accounts.upstreamBalance.source.${source}`)
    : source
}

const kindText = (k: NonNullable<ReturnType<typeof upstreamKindOf>>) => {
  if (k === 'standard_relay' || (props.whiteLabel && k === 'sub2api')) {
    return t('admin.accounts.upstreamBalance.kindStandardRelay')
  }
  return t(`admin.accounts.upstreamKind.label.${k}`)
}

type DetailRow = { key: string; label: string; value: string; mono?: boolean; toneClass?: string }

const hasDistinctWalletForNote = computed(() =>
  view.value.walletBalance !== undefined && view.value.state === 'value' && !view.value.walletSameAsRemaining
)

const detailRows = computed<DetailRow[]>(() => {
  const v = view.value
  const data = v.data
  const balance = v.balance
  const rows: DetailRow[] = []
  const push = (key: string, value: string | undefined, mono = false, toneClass = '') => {
    if (value) rows.push({ key, label: t(`admin.accounts.upstreamBalance.detail.${key}`), value, mono, toneClass })
  }

  if (kind.value) push('kind', kindText(kind.value))
  push('source', sourceText(balance?.source))
  push('plan', data?.plan_name)

  // Deduplicated amount details: only pure wallet mirrors merge remaining + wallet_balance into
  // one account-balance row; quota-limited keys keep their full remaining/limit/used breakdown
  // even when remaining coincidentally equals wallet_balance.
  if (v.amountScope === 'wallet' && v.walletSameAsRemaining && v.amount !== undefined) {
    push('wallet', money(v.amount, amountUnit.value), true, 'font-medium text-highlighted')
  } else {
    if (data?.unlimited) {
      push('remaining', t('admin.accounts.upstreamBalance.unlimited'))
    } else if (typeof data?.remaining === 'number' && Number.isFinite(data.remaining)) {
      push('remaining', money(data.remaining), true, 'font-medium text-highlighted')
    }
    if (typeof data?.quota_limit === 'number' && Number.isFinite(data.quota_limit)) {
      push('limit', money(data.quota_limit), true)
    }
    if (typeof data?.quota_used === 'number' && Number.isFinite(data.quota_used)) {
      push('used', money(data.quota_used), true)
    }
    if (v.usedPercent !== undefined) {
      push('usedPercent', `${Math.round(v.usedPercent)}%`, true)
    }
    if (typeof data?.wallet_balance === 'number' && Number.isFinite(data.wallet_balance)) {
      push('wallet', money(data.wallet_balance, walletUnit.value), true)
    } else if (v.walletUnavailableStatus === 'forbidden') {
      push('wallet', t('admin.accounts.upstreamBalance.forbidden'))
    }
  }
  if (typeof data?.wallet_used === 'number' && Number.isFinite(data.wallet_used)) {
    push('walletUsed', money(data.wallet_used, walletUnit.value), true)
  }

  push('expiresAt', formatDate(data?.expires_at), true)
  push('receivedAt', formatDateWithElapsed(balance?.received_at), true)
  push('freshUntil', formatDate(balance?.fresh_until), true)

  // Always show attempt/error details whenever a failure code, retry count, or non-ok status exists,
  // including transition snapshots where status remained 'ok' with last_error populated.
  const showFailureDetails = Boolean(
    balance && (
      balance.status !== 'ok' ||
      Boolean(v.failureCode) ||
      v.retryCount > 0 ||
      (balance.last_attempt_at && balance.last_attempt_at !== balance.received_at)
    )
  )
  if (showFailureDetails && balance) {
    push('lastAttempt', formatDateWithElapsed(balance.last_attempt_at), true)
    if (v.failureCode) {
      push('reason', failureText(v.failureCode), false, v.freshness === 'retrying_retained' ? 'text-warning' : 'text-error')
    }
    if (balance.http_status && (balance.http_status >= 400 || v.failureCode)) {
      push('httpStatus', String(balance.http_status), true)
    }
  }

  const nextProbe = balance?.next_probe_at || snapshot.value?.next_probe_at
  push('nextProbe', formatDate(nextProbe), true)
  return rows
})

const noteText = computed(() => {
  const v = view.value
  if (v.state === 'official') return t('admin.accounts.upstreamBalance.officialNote')
  if (v.state === 'unsupported') {
    return props.whiteLabel
      ? t('admin.accounts.upstreamBalance.unsupportedNoteWhiteLabel')
      : t('admin.accounts.upstreamBalance.unsupportedNote')
  }
  if (v.state === 'not_read') return t('admin.accounts.upstreamBalance.notReadNote')
  if (v.state === 'reading') return t('admin.accounts.upstreamBalance.readingNote')
  if (v.state === 'unlimited') return t('admin.accounts.upstreamBalance.unlimitedNote')
  if (v.state === 'used_only') return t('admin.accounts.upstreamBalance.notProvidedNote')
  return ''
})

const popoverActionLabel = computed(() => {
  const v = view.value
  if (v.freshness === 'failed_retained' || v.freshness === 'failed' || v.freshness === 'retrying_retained') {
    return t('admin.accounts.upstreamBalance.retryNow')
  }
  return t('admin.accounts.upstreamBalance.refreshNow')
})

const ariaLabel = computed(() => {
  const parts = [t('admin.accounts.columns.upstreamBalance'), headline.value]
  if (statusSubline.value) parts.push(statusSubline.value)
  else if (walletComparisonText.value) parts.push(walletComparisonText.value)
  else if (usageProgressSubline.value) parts.push(usageProgressSubline.value)
  else if (secondaryMetaSubline.value) parts.push(secondaryMetaSubline.value)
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

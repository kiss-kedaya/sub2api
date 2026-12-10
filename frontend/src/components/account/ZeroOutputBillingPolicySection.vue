<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import {
  COMMON_RELAY_KEEPALIVE_EVENTS,
  COMMON_VENDOR_FINGERPRINTS,
  MAX_RELAY_KEEPALIVE_EVENTS,
  normalizeRelayKeepaliveEvents,
  normalizeUpstreamProgress,
  normalizeVendorFingerprint,
  normalizeZeroOutputClientCancelPolicy,
  parseRelayKeepaliveEventInput,
} from '@/utils/zeroOutputBilling'
import type {
  AccountZeroOutputProfile,
  ZeroOutputClientCancelPolicy,
  ZeroOutputEffectivePolicy,
} from '@/types'

const props = defineProps<{
  accountId?: number
  loadProfileFn?: (accountId: number, hours?: number) => Promise<AccountZeroOutputProfile>
}>()

const policy = defineModel<ZeroOutputClientCancelPolicy>('policy', { default: '' })
const keepaliveEvents = defineModel<string[]>('keepaliveEvents', { default: () => [] })
const vendorFingerprint = defineModel<string>('vendorFingerprint', { default: '' })

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const keepaliveDraft = ref('')
const profileHours = ref<24 | 72>(24)
const profileLoading = ref(false)
const profileError = ref('')
const profile = ref<AccountZeroOutputProfile | null>(null)
const appliedRecommendation = ref(false)
const copiedSampleId = ref<string | null>(null)
let profileFetchSeq = 0

const policyOptions = computed(() => [
  { value: '', label: t('admin.accounts.zeroOutputBilling.policyOptions.inherit') },
  { value: 'bill_after_accepted', label: t('admin.accounts.zeroOutputBilling.policyOptions.bill_after_accepted') },
  { value: 'waive_always', label: t('admin.accounts.zeroOutputBilling.policyOptions.waive_always') },
  { value: 'bill_always', label: t('admin.accounts.zeroOutputBilling.policyOptions.bill_always') },
])

const activePolicyDescription = computed(() => {
  switch (policy.value) {
    case 'bill_after_accepted':
      return t('admin.accounts.zeroOutputBilling.policyDescriptions.bill_after_accepted')
    case 'waive_always':
      return t('admin.accounts.zeroOutputBilling.policyDescriptions.waive_always')
    case 'bill_always':
      return t('admin.accounts.zeroOutputBilling.policyDescriptions.bill_always')
    default:
      return t('admin.accounts.zeroOutputBilling.policyDescriptions.inherit')
  }
})

const normalizedEvents = computed(() => normalizeRelayKeepaliveEvents(keepaliveEvents.value))
const canAddMoreEvents = computed(() => normalizedEvents.value.length < MAX_RELAY_KEEPALIVE_EVENTS)
const showProfileHelper = computed(() => Boolean(props.accountId && props.accountId > 0 && props.loadProfileFn))

const normalizedRecommendation = computed<ZeroOutputEffectivePolicy | ''>(() => {
  return normalizeZeroOutputClientCancelPolicy(profile.value?.recommendation)
})

const localizedRecommendationReason = computed(() => {
  const code = profile.value?.recommendation_reason_code?.trim()
  if (code) {
    const key = `admin.accounts.zeroOutputBilling.profile.recommendationReasons.${code}`
    const translated = t(key)
    if (translated && translated !== key) {
      return translated
    }
  }
  return profile.value?.recommendation_reason?.trim() || ''
})

function onPolicyChange(value: unknown) {
  policy.value = normalizeZeroOutputClientCancelPolicy(value)
  appliedRecommendation.value = false
}

function addKeepaliveFromRaw(raw: string) {
  const parsed = parseRelayKeepaliveEventInput(raw)
  if (!parsed.length) return
  keepaliveEvents.value = normalizeRelayKeepaliveEvents([...normalizedEvents.value, ...parsed])
}

function commitKeepaliveDraft() {
  if (!keepaliveDraft.value.trim()) return
  addKeepaliveFromRaw(keepaliveDraft.value)
  keepaliveDraft.value = ''
}

function onKeepaliveKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' || event.key === ',' || event.key === '，') {
    event.preventDefault()
    commitKeepaliveDraft()
    return
  }
  if (event.key === 'Backspace' && !keepaliveDraft.value && normalizedEvents.value.length > 0) {
    keepaliveEvents.value = normalizedEvents.value.slice(0, -1)
  }
}

function onKeepalivePaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text') || ''
  if (!/[\s,;，；]/.test(text)) return
  event.preventDefault()
  addKeepaliveFromRaw(text)
  keepaliveDraft.value = ''
}

function toggleKeepalivePreset(eventName: string) {
  if (normalizedEvents.value.includes(eventName)) {
    removeKeepaliveEvent(eventName)
    return
  }
  addKeepaliveFromRaw(eventName)
}

function removeKeepaliveEvent(eventName: string) {
  keepaliveEvents.value = normalizedEvents.value.filter((item) => item !== eventName)
}

function selectVendorPreset(preset: string) {
  vendorFingerprint.value = normalizeVendorFingerprint(vendorFingerprint.value) === preset ? '' : preset
}

function formatPolicyLabel(value: string | null | undefined): string {
  const normalized = normalizeZeroOutputClientCancelPolicy(value)
  if (normalized === 'bill_after_accepted') return t('admin.accounts.zeroOutputBilling.policyShort.bill_after_accepted')
  if (normalized === 'waive_always') return t('admin.accounts.zeroOutputBilling.policyShort.waive_always')
  if (normalized === 'bill_always') return t('admin.accounts.zeroOutputBilling.policyShort.bill_always')
  return t('admin.accounts.zeroOutputBilling.policyOptions.inherit')
}

function policyBadgeClass(value: string | null | undefined): string {
  const normalized = normalizeZeroOutputClientCancelPolicy(value)
  if (normalized === 'waive_always') {
    return 'bg-emerald-50 text-emerald-700 ring-1 ring-inset ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30'
  }
  if (normalized === 'bill_always') {
    return 'bg-rose-50 text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30'
  }
  return 'bg-sky-50 text-sky-700 ring-1 ring-inset ring-sky-200 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30'
}

function progressLabel(progress: string): string {
  const normalized = normalizeUpstreamProgress(progress)
  if (normalized === 'none') return t('admin.accounts.zeroOutputBilling.profile.progress.none')
  if (normalized === 'accepted') return t('admin.accounts.zeroOutputBilling.profile.progress.accepted')
  if (normalized === 'delivered') return t('admin.accounts.zeroOutputBilling.profile.progress.delivered')
  return t('admin.accounts.zeroOutputBilling.profile.progress.unknown')
}

function phaseLabel(phase: string): string {
  switch (phase) {
    case 'pre_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.preHeaderClientCancelTitle')
    case 'post_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.postHeaderClientCancelTitle')
    case 'upstream_zero_output':
      return t('admin.usage.zeroOutputDiag.phases.upstreamZeroOutputTitle')
    case 'stream_truncated':
      return t('admin.usage.zeroOutputDiag.phases.streamTruncatedTitle')
    case 'policy_refusal':
      return t('admin.usage.zeroOutputDiag.phases.policyRefusalTitle')
    case 'capture_unavailable':
      return t('admin.usage.zeroOutputDiag.phases.captureUnavailableTitle')
    default:
      return phase
  }
}

function progressBadgeClass(progress: string): string {
  const normalized = normalizeUpstreamProgress(progress)
  if (normalized === 'none') {
    return 'bg-emerald-50 text-emerald-700 ring-1 ring-inset ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30'
  }
  if (normalized === 'accepted') {
    return 'bg-amber-50 text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30'
  }
  if (normalized === 'delivered') {
    return 'bg-sky-50 text-sky-700 ring-1 ring-inset ring-sky-200 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30'
  }
  return 'bg-elevated text-toned ring-1 ring-inset ring-default'
}

async function loadProfile(hoursOverride?: 24 | 72) {
  if (!props.accountId || props.accountId <= 0 || !props.loadProfileFn) return
  if (hoursOverride) {
    profileHours.value = hoursOverride
  }
  const seq = ++profileFetchSeq
  profileLoading.value = true
  profileError.value = ''
  appliedRecommendation.value = false
  try {
    const result = await props.loadProfileFn(props.accountId, profileHours.value)
    if (seq !== profileFetchSeq) return
    profile.value = result
  } catch (err) {
    if (seq !== profileFetchSeq) return
    const message = err instanceof Error && err.message.trim()
      ? err.message.trim()
      : t('admin.accounts.zeroOutputBilling.profile.loadFailed')
    profileError.value = message
  } finally {
    if (seq === profileFetchSeq) {
      profileLoading.value = false
    }
  }
}

function applyRecommendedPolicy() {
  if (!normalizedRecommendation.value) return
  policy.value = normalizedRecommendation.value
  const detectedVendor = normalizeVendorFingerprint(profile.value?.vendor_fingerprint)
  if (detectedVendor && !normalizeVendorFingerprint(vendorFingerprint.value)) {
    vendorFingerprint.value = detectedVendor
  }
  appliedRecommendation.value = true
}

async function copySampleId(sampleId: string) {
  const ok = await copyToClipboard(sampleId, t('admin.accounts.zeroOutputBilling.profile.idCopied'))
  if (!ok) return
  copiedSampleId.value = sampleId
  window.setTimeout(() => {
    if (copiedSampleId.value === sampleId) copiedSampleId.value = null
  }, 1800)
}

watch(
  () => props.accountId,
  () => {
    profileFetchSeq += 1
    profileLoading.value = false
    profileError.value = ''
    profile.value = null
    appliedRecommendation.value = false
  },
)
</script>

<template>
  <div
    data-testid="zero-output-billing-section"
    class="space-y-4 rounded-xl border border-default bg-elevated/35 p-4"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <span class="text-sm font-semibold text-highlighted">
          {{ t('admin.accounts.zeroOutputBilling.sectionTitle') }}
        </span>
        <span
          v-if="normalizeVendorFingerprint(vendorFingerprint)"
          data-testid="zero-output-vendor-preview-badge"
          class="inline-flex items-center rounded-md bg-primary/10 px-2 py-0.5 font-mono text-[11px] font-medium text-primary ring-1 ring-inset ring-primary/25"
        >
          {{ normalizeVendorFingerprint(vendorFingerprint) }}
        </span>
      </div>
    </div>

    <!-- Client cancel policy -->
    <div class="space-y-1.5">
      <div class="flex items-center">
        <label class="input-label">
          {{ t('admin.accounts.zeroOutputBilling.policyLabel') }}
        </label>
        <HelpTooltip
          trigger="auto"
          width-class="w-80"
          :aria-label="t('admin.accounts.zeroOutputBilling.policyLabel')"
        >
          <p>{{ t('admin.accounts.zeroOutputBilling.policyHelp') }}</p>
        </HelpTooltip>
      </div>
      <div class="zero-output-policy-select" data-testid="zero-output-policy-select">
        <Select
          :model-value="policy"
          :options="policyOptions"
          :searchable="false"
          @update:model-value="onPolicyChange"
        />
      </div>
      <p class="text-xs leading-relaxed text-muted" data-testid="zero-output-policy-description">
        {{ activePolicyDescription }}
      </p>
    </div>

    <!-- Custom relay keepalive SSE events -->
    <div class="space-y-1.5">
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center">
          <label class="input-label">
            {{ t('admin.accounts.zeroOutputBilling.keepaliveLabel') }}
          </label>
          <HelpTooltip
            trigger="auto"
            width-class="w-80"
            :aria-label="t('admin.accounts.zeroOutputBilling.keepaliveLabel')"
          >
            <p>{{ t('admin.accounts.zeroOutputBilling.keepaliveHelp') }}</p>
          </HelpTooltip>
        </div>
        <span class="font-mono text-[11px] tabular-nums text-muted">
          {{ t('admin.accounts.zeroOutputBilling.keepaliveCount', { count: normalizedEvents.length, max: MAX_RELAY_KEEPALIVE_EVENTS }) }}
        </span>
      </div>

      <div
        class="flex min-h-10 flex-wrap items-center gap-1.5 rounded-xl border border-default bg-default px-2.5 py-1.5 transition-colors focus-within:border-primary focus-within:ring-2 focus-within:ring-primary/20"
        data-testid="relay-keepalive-events-container"
      >
        <span
          v-for="eventName in normalizedEvents"
          :key="eventName"
          data-testid="relay-keepalive-event-chip"
          class="inline-flex items-center gap-1 rounded-lg bg-elevated px-2 py-0.5 font-mono text-xs text-highlighted ring-1 ring-inset ring-default"
        >
          <span>{{ eventName }}</span>
          <button
            type="button"
            class="inline-flex h-4 w-4 items-center justify-center rounded text-dimmed transition-colors hover:bg-accented hover:text-highlighted"
            :aria-label="t('admin.accounts.zeroOutputBilling.keepaliveRemove', { event: eventName })"
            @click="() => removeKeepaliveEvent(eventName)"
          >
            <Icon name="x" size="xs" class="h-3 w-3" />
          </button>
        </span>
        <input
          v-model="keepaliveDraft"
          type="text"
          data-testid="relay-keepalive-events-input"
          :disabled="!canAddMoreEvents"
          :placeholder="normalizedEvents.length === 0 ? t('admin.accounts.zeroOutputBilling.keepalivePlaceholder') : ''"
          class="h-7 min-w-[160px] flex-1 bg-transparent font-mono text-xs text-highlighted placeholder:text-dimmed focus:outline-none disabled:cursor-not-allowed disabled:opacity-60"
          @keydown="onKeepaliveKeydown"
          @paste="onKeepalivePaste"
          @blur="() => commitKeepaliveDraft()"
        />
      </div>

      <div class="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
        <span>{{ t('admin.accounts.zeroOutputBilling.keepaliveQuickAdd') }}</span>
        <button
          v-for="preset in COMMON_RELAY_KEEPALIVE_EVENTS"
          :key="preset"
          type="button"
          :data-testid="`relay-keepalive-preset-${preset}`"
          class="rounded-md px-2 py-0.5 font-mono transition-colors"
          :class="normalizedEvents.includes(preset)
            ? 'bg-primary/15 text-primary ring-1 ring-inset ring-primary/30'
            : 'bg-elevated text-toned ring-1 ring-inset ring-default hover:text-highlighted'"
          @click="() => toggleKeepalivePreset(preset)"
        >
          + {{ preset }}
        </button>
      </div>
    </div>

    <!-- Optional vendor fingerprint -->
    <div class="space-y-1.5">
      <div class="flex items-center">
        <label class="input-label">
          {{ t('admin.accounts.zeroOutputBilling.vendorFingerprintLabel') }}
        </label>
        <HelpTooltip
          trigger="auto"
          width-class="w-80"
          :aria-label="t('admin.accounts.zeroOutputBilling.vendorFingerprintLabel')"
        >
          <p>{{ t('admin.accounts.zeroOutputBilling.vendorFingerprintHelp') }}</p>
        </HelpTooltip>
      </div>
      <UInput
        v-model="vendorFingerprint"
        data-testid="upstream-vendor-fingerprint-input"
        class="w-full font-mono"
        :ui="{ base: 'h-10 rounded-xl' }"
        :placeholder="t('admin.accounts.zeroOutputBilling.vendorFingerprintPlaceholder')"
      />
      <div class="flex flex-wrap items-center gap-1.5">
        <button
          v-for="preset in COMMON_VENDOR_FINGERPRINTS"
          :key="preset"
          type="button"
          :data-testid="`vendor-fingerprint-preset-${preset}`"
          class="rounded-md px-2 py-0.5 font-mono text-[11px] transition-colors"
          :class="normalizeVendorFingerprint(vendorFingerprint) === preset
            ? 'bg-primary/15 text-primary ring-1 ring-inset ring-primary/30'
            : 'bg-elevated text-toned ring-1 ring-inset ring-default hover:text-highlighted'"
          @click="() => selectVendorPreset(preset)"
        >
          {{ preset }}
        </button>
      </div>
    </div>

    <!-- Reusable Account Zero-Output Profile Onboarding Helper -->
    <div
      v-if="showProfileHelper"
      data-testid="zero-output-profile-card"
      class="space-y-3 rounded-xl border border-default bg-default/80 p-3.5"
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="min-w-0">
          <div class="text-xs font-semibold text-highlighted">
            {{ t('admin.accounts.zeroOutputBilling.profile.title') }}
          </div>
          <p class="mt-0.5 text-[11px] text-muted">
            {{ t('admin.accounts.zeroOutputBilling.profile.subtitle', { hours: profileHours }) }}
          </p>
        </div>
        <div class="flex items-center gap-1.5">
          <div class="inline-flex rounded-lg border border-default bg-elevated/60 p-0.5 text-[11px]">
            <button
              type="button"
              data-testid="zero-output-profile-hours-24"
              class="rounded-md px-2 py-1 font-medium transition-colors"
              :class="profileHours === 24 ? 'bg-default text-highlighted shadow-xs' : 'text-muted hover:text-highlighted'"
              @click="() => loadProfile(24)"
            >
              {{ t('admin.accounts.zeroOutputBilling.profile.hours24') }}
            </button>
            <button
              type="button"
              data-testid="zero-output-profile-hours-72"
              class="rounded-md px-2 py-1 font-medium transition-colors"
              :class="profileHours === 72 ? 'bg-default text-highlighted shadow-xs' : 'text-muted hover:text-highlighted'"
              @click="() => loadProfile(72)"
            >
              {{ t('admin.accounts.zeroOutputBilling.profile.hours72') }}
            </button>
          </div>
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-activity"
            class="h-8 rounded-lg"
            :loading="profileLoading"
            data-testid="zero-output-profile-load-btn"
            :label="profile
              ? t('admin.accounts.zeroOutputBilling.profile.refreshButton')
              : t('admin.accounts.zeroOutputBilling.profile.analyzeButton')"
            @click="() => loadProfile()"
          />
        </div>
      </div>

      <div
        v-if="profileLoading"
        data-testid="zero-output-profile-loading"
        class="flex items-center gap-2 py-3 text-xs text-muted"
      >
        <span class="inline-block h-3.5 w-3.5 animate-spin rounded-full border-2 border-current border-t-transparent" />
        <span>{{ t('admin.accounts.zeroOutputBilling.profile.loading', { hours: profileHours }) }}</span>
      </div>

      <div
        v-else-if="profileError"
        data-testid="zero-output-profile-error"
        class="rounded-lg border border-rose-300/70 bg-rose-50/75 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/35 dark:bg-rose-500/10 dark:text-rose-300"
      >
        {{ profileError }}
      </div>

      <div v-else-if="profile" class="space-y-3" data-testid="zero-output-profile-result">
        <!-- Detected vendor fingerprint + effective policy badges -->
        <div class="flex flex-wrap items-center gap-2 text-xs">
          <div class="inline-flex items-center gap-1.5 rounded-lg border border-default bg-elevated/60 px-2.5 py-1">
            <span class="text-muted">{{ t('admin.accounts.zeroOutputBilling.profile.detectedVendor') }}:</span>
            <span
              data-testid="zero-output-profile-vendor"
              class="font-mono font-semibold text-highlighted"
            >
              {{ profile.vendor_fingerprint || t('admin.accounts.zeroOutputBilling.profile.vendorUnknown') }}
            </span>
          </div>
          <div class="inline-flex items-center gap-1.5 rounded-lg border border-default bg-elevated/60 px-2.5 py-1">
            <span class="text-muted">{{ t('admin.accounts.zeroOutputBilling.profile.effectivePolicy') }}:</span>
            <span
              data-testid="zero-output-profile-effective-policy"
              class="inline-flex items-center rounded-md px-1.5 py-0.5 font-mono text-[11px] font-semibold"
              :class="policyBadgeClass(profile.effective_policy)"
            >
              {{ formatPolicyLabel(profile.effective_policy) }}
            </span>
          </div>
          <span class="text-[11px] text-muted">
            {{ t('admin.accounts.zeroOutputBilling.profile.defaultPolicyHint', { policy: formatPolicyLabel(profile.default_policy) }) }}
          </span>
        </div>

        <!-- Buckets breakdown -->
        <div class="space-y-1.5">
          <div class="text-[11px] font-semibold uppercase tracking-wide text-muted">
            {{ t('admin.accounts.zeroOutputBilling.profile.bucketsTitle', { hours: profileHours }) }}
          </div>
          <div
            v-if="!profile.buckets || profile.buckets.length === 0"
            class="rounded-lg border border-dashed border-default px-3 py-2.5 text-xs text-muted"
          >
            {{ t('admin.accounts.zeroOutputBilling.profile.emptyBuckets', { hours: profileHours }) }}
          </div>
          <div v-else class="space-y-2">
            <div
              v-for="(bucket, idx) in profile.buckets"
              :key="`${bucket.progress}-${bucket.phase}-${idx}`"
              data-testid="zero-output-profile-bucket"
              class="rounded-lg border border-default bg-elevated/40 p-2.5 text-xs"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span
                    class="inline-flex items-center rounded-md px-1.5 py-0.5 text-[11px] font-semibold"
                    :class="progressBadgeClass(bucket.progress)"
                  >
                    {{ progressLabel(bucket.progress) }}
                  </span>
                  <span
                    v-if="bucket.phase"
                    class="rounded bg-default px-1.5 py-0.5 text-[11px] text-toned ring-1 ring-inset ring-default"
                    :title="bucket.phase"
                  >
                    {{ phaseLabel(bucket.phase) }}
                  </span>
                </div>
                <div class="flex items-center gap-3 tabular-nums">
                  <span class="font-semibold text-highlighted">
                    {{ t('admin.accounts.zeroOutputBilling.profile.countUnit', { count: bucket.count }) }}
                  </span>
                  <span class="font-mono text-amber-700 dark:text-amber-300">
                    {{ t('admin.accounts.zeroOutputBilling.profile.preWaiveCost', { cost: Number(bucket.total_pre_waive_cost || 0).toFixed(6) }) }}
                  </span>
                </div>
              </div>

              <div
                v-if="bucket.sample_upstream_request_ids && bucket.sample_upstream_request_ids.length > 0"
                class="mt-2 flex flex-wrap items-center gap-1.5"
              >
                <span class="text-[11px] text-muted">
                  {{ t('admin.accounts.zeroOutputBilling.profile.sampleUpstreamIds') }}:
                </span>
                <button
                  v-for="sampleId in bucket.sample_upstream_request_ids"
                  :key="sampleId"
                  type="button"
                  data-testid="zero-output-profile-sample-id"
                  :data-sample-id="sampleId"
                  class="inline-flex max-w-[220px] items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors"
                  :class="copiedSampleId === sampleId
                    ? 'border-emerald-300 bg-emerald-50 text-emerald-700 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-300'
                    : 'border-sky-200/90 bg-sky-50/75 text-sky-900 hover:bg-sky-100/85 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-200 dark:hover:bg-sky-500/20'"
                  :title="sampleId"
                  @click="() => copySampleId(sampleId)"
                >
                  <span class="truncate">{{ sampleId }}</span>
                  <Icon :name="copiedSampleId === sampleId ? 'check' : 'copy'" size="xs" class="h-3 w-3 shrink-0" />
                </button>
              </div>
            </div>
          </div>
        </div>

        <!-- Recommendation banner with 1-click apply -->
        <div
          v-if="profile.recommendation || profile.recommendation_reason"
          data-testid="zero-output-profile-recommendation"
          class="flex flex-col gap-2 rounded-xl border border-primary/25 bg-primary/5 p-3 sm:flex-row sm:items-center sm:justify-between"
        >
          <div class="min-w-0 space-y-0.5 text-xs">
            <div class="flex flex-wrap items-center gap-1.5 font-semibold text-highlighted">
              <span>{{ t('admin.accounts.zeroOutputBilling.profile.recommendationTitle') }}:</span>
              <span
                v-if="normalizedRecommendation"
                class="rounded-md px-1.5 py-0.5 font-mono text-[11px]"
                :class="policyBadgeClass(normalizedRecommendation)"
              >
                {{ normalizedRecommendation }}
              </span>
            </div>
            <p v-if="localizedRecommendationReason" class="text-muted">
              {{ localizedRecommendationReason }}
            </p>
            <p
              v-if="appliedRecommendation"
              data-testid="zero-output-profile-applied-hint"
              class="font-medium text-emerald-600 dark:text-emerald-400"
            >
              {{ t('admin.accounts.zeroOutputBilling.profile.appliedFeedback') }}
            </p>
          </div>
          <UButton
            v-if="normalizedRecommendation"
            type="button"
            color="primary"
            variant="soft"
            size="xs"
            class="h-9 shrink-0 rounded-xl px-3 font-medium"
            data-testid="zero-output-apply-recommendation"
            :label="t('admin.accounts.zeroOutputBilling.profile.applyRecommended')"
            @click="() => applyRecommendedPolicy()"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.zero-output-policy-select :deep(.select-trigger) {
  min-height: 2.5rem;
  border-radius: 0.75rem;
}
</style>

<template>
  <AppLayout>
    <div class="subsite-apply-page mx-auto flex w-full max-w-4xl min-w-0 flex-col gap-4 pb-16 sm:gap-5 sm:pb-8">
      <UserPageHeader
        flush
        :title="t('subsiteApply.title')"
        :description="t('subsiteApply.description')"
      >
        <template v-if="!isMainSiteBlocked && isWideNavbar" #actions>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            square
            :disabled="loading"
            :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="subsite-apply-refresh"
            @click="() => loadStatus()"
          />
        </template>
      </UserPageHeader>

      <!-- Compact inline refresh action on narrow viewports so we never waste an entire 49px toolbar row for one icon -->
      <div v-if="!isMainSiteBlocked && !isWideNavbar" class="flex items-center justify-between gap-2 px-0.5">
        <p class="min-w-0 flex-1 text-xs text-muted">{{ t('subsiteApply.description') }}</p>
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          class="shrink-0"
          :disabled="loading"
          :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
          :label="t('common.refresh')"
          data-testid="subsite-apply-refresh"
          @click="() => loadStatus()"
        />
      </div>

      <!-- Main-Site Only Guard (Subsite Domain or Downstream Subsite User) -->
      <div
        v-if="isMainSiteBlocked"
        class="surface-card mx-auto flex w-full max-w-lg flex-col items-center gap-4 p-8 text-center"
        data-testid="subsite-apply-main-only"
      >
        <div class="icon-orb-primary flex size-12 items-center justify-center" aria-hidden="true">
          <UIcon name="i-lucide-shield-alert" class="size-6" />
        </div>
        <div class="space-y-1.5">
          <h2 class="text-lg font-semibold text-highlighted">{{ t('subsiteApply.mainOnly.title') }}</h2>
          <p class="text-sm leading-relaxed text-muted">{{ t('subsiteApply.mainOnly.description') }}</p>
        </div>
        <UButton color="primary" to="/dashboard" :label="t('subsiteApply.actions.backToDashboard')" />
      </div>

      <!-- Initial Loading Skeleton -->
      <div v-else-if="showSkeleton" class="space-y-4" data-testid="subsite-apply-loading">
        <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
          <div v-for="n in 2" :key="n" class="surface-card space-y-3 p-5">
            <Skeleton variant="text" width="44%" height="14px" />
            <Skeleton variant="text" width="60%" height="28px" />
            <Skeleton variant="text" width="82%" height="12px" />
          </div>
        </div>
        <div class="surface-card space-y-3 p-6">
          <Skeleton variant="text" width="36%" height="18px" />
          <Skeleton variant="text" width="100%" height="40px" />
          <Skeleton variant="text" width="100%" height="96px" />
        </div>
      </div>

      <div v-else-if="loading && !status" class="min-h-48" aria-busy="true" />

      <!-- Load Failure Banner -->
      <UAlert
        v-else-if="loadError && !status"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :title="loadError"
        data-testid="subsite-apply-load-error"
      >
        <template #actions>
          <UButton color="error" variant="soft" size="sm" :label="t('common.tryAgain')" @click="() => loadStatus()" />
        </template>
      </UAlert>

      <template v-else-if="status">
        <!-- Already Owns a Subsite -->
        <div
          v-if="status.owns_subsite"
          class="surface-card flex flex-col gap-5 p-6 sm:flex-row sm:items-center sm:justify-between"
          data-testid="subsite-apply-owns-subsite"
        >
          <div class="flex items-start gap-4">
            <div class="icon-orb-primary flex size-12 shrink-0 items-center justify-center" aria-hidden="true">
              <UIcon name="i-lucide-store" class="size-6" />
            </div>
            <div class="space-y-1.5">
              <div class="flex flex-wrap items-center gap-2">
                <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteApply.ownsSubsite.title') }}</h2>
                <UBadge
                  :color="subsiteStatusColor(status.owned_subsite_status || 'active')"
                  variant="subtle"
                  size="sm"
                >
                  {{ t(`subsiteAdmin.status.${status.owned_subsite_status || 'active'}`) }}
                </UBadge>
              </div>
              <p class="text-sm text-muted">{{ t('subsiteApply.ownsSubsite.description') }}</p>
            </div>
          </div>
          <UButton
            color="primary"
            icon="i-lucide-arrow-right"
            trailing
            class="shrink-0 justify-center"
            to="/subsite-admin"
            :label="t('subsiteApply.actions.goSubsiteConsole')"
            data-testid="subsite-apply-go-console"
          />
        </div>

        <!-- Pending Application Progress Card -->
        <div
          v-else-if="status.application?.status === 'pending'"
          class="surface-card space-y-5 p-6"
          data-testid="subsite-apply-pending"
        >
          <div class="flex flex-wrap items-start justify-between gap-3 border-b border-default pb-4">
            <div class="flex items-start gap-3.5">
              <div class="icon-orb-primary flex size-11 shrink-0 items-center justify-center" aria-hidden="true">
                <UIcon name="i-lucide-clock-3" class="size-5" />
              </div>
              <div class="space-y-1">
                <div class="flex flex-wrap items-center gap-2">
                  <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteApply.pending.title') }}</h2>
                  <UBadge color="warning" variant="subtle" size="sm">
                    {{ t('subsiteApply.status.pending') }}
                  </UBadge>
                </div>
                <p class="text-sm text-muted">{{ t('subsiteApply.pending.description') }}</p>
              </div>
            </div>
            <span class="text-xs tabular-nums text-muted">
              {{ t('subsiteApply.pending.submittedAt', { time: formatSubsiteDateTime(status.application.created_at) }) }}
            </span>
          </div>

          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div class="rounded-xl border border-default bg-muted/30 p-4">
              <p class="text-xs font-medium text-muted">{{ t('subsiteApply.fields.siteName') }}</p>
              <p class="mt-1 text-base font-semibold text-highlighted wrap-anywhere">
                {{ status.application.site_name }}
              </p>
            </div>

            <div class="rounded-xl border border-default bg-muted/30 p-4">
              <p class="text-xs font-medium text-muted">{{ t('subsiteApply.pending.qualificationLabel') }}</p>
              <div class="mt-1.5 flex flex-wrap items-center gap-2">
                <UBadge
                  :color="status.application.qualification_type === 'cumulative_recharge' ? 'success' : 'primary'"
                  variant="subtle"
                  size="sm"
                >
                  {{
                    status.application.qualification_type === 'cumulative_recharge'
                      ? t('subsiteApply.qualification.cumulative_recharge')
                      : t('subsiteApply.qualification.balance_fee')
                  }}
                </UBadge>
                <span class="text-sm font-semibold tabular-nums text-highlighted">
                  {{
                    status.application.fee_amount > 0
                      ? t('subsiteApply.pending.feePaid', { fee: formatSubsiteUsd(status.application.fee_amount) })
                      : t('subsiteApply.pending.feeWaived')
                  }}
                </span>
              </div>
            </div>
          </div>

          <div class="rounded-xl border border-default bg-muted/20 p-4">
            <p class="text-xs font-medium text-muted">{{ t('subsiteApply.fields.applyReason') }}</p>
            <p class="mt-1.5 whitespace-pre-wrap text-sm leading-relaxed text-default wrap-anywhere">
              {{ status.application.apply_reason }}
            </p>
          </div>

          <UAlert
            v-if="status.application.fee_amount > 0"
            color="primary"
            variant="subtle"
            icon="i-lucide-shield-check"
            :title="t('subsiteApply.pending.refundGuarantee', { fee: formatSubsiteUsd(status.application.fee_amount) })"
          />
        </div>

        <!-- Prior Rejected / Closed Notice + Eligible Application Form -->
        <template v-else>
          <!-- Prior Application Outcome Banner -->
          <div
            v-if="status.application && (status.application.status === 'rejected' || status.application.status === 'closed')"
            class="surface-card space-y-3 border-l-4 p-5"
            :class="status.application.status === 'rejected' ? 'border-l-error' : 'border-l-neutral-400'"
            data-testid="subsite-apply-prior-result"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2">
                <UIcon
                  :name="status.application.status === 'rejected' ? 'i-lucide-circle-x' : 'i-lucide-archive'"
                  class="size-4 shrink-0"
                  :class="status.application.status === 'rejected' ? 'text-error' : 'text-muted'"
                />
                <span class="text-sm font-semibold text-highlighted">
                  {{
                    status.application.status === 'rejected'
                      ? t('subsiteApply.prior.rejectedTitle')
                      : t('subsiteApply.prior.closedTitle')
                  }}
                </span>
                <UBadge :color="subsiteApplicationStatusColor(status.application.status)" variant="subtle" size="xs">
                  {{ t(`subsiteApply.status.${status.application.status}`) }}
                </UBadge>
                <UBadge
                  v-if="status.application.fee_refunded_at && status.application.fee_amount > 0"
                  color="success"
                  variant="subtle"
                  size="xs"
                  data-testid="subsite-apply-refund-badge"
                >
                  {{ t('subsiteApply.prior.feeRefundedBadge', { fee: formatSubsiteUsd(status.application.fee_amount) }) }}
                </UBadge>
              </div>
              <span v-if="status.application.reviewed_at" class="text-xs tabular-nums text-muted">
                {{ formatSubsiteDateTime(status.application.reviewed_at) }}
              </span>
            </div>

            <p class="text-xs text-muted wrap-anywhere">
              {{ t('subsiteApply.prior.siteNameLabel') }}：<span class="font-medium text-default">{{ status.application.site_name }}</span>
            </p>
            <p v-if="status.application.review_note" class="rounded-lg bg-muted/40 px-3 py-2 text-sm text-default wrap-anywhere">
              {{ t('subsiteApply.prior.reviewNoteLabel') }}：{{ status.application.review_note }}
            </p>
            <p class="text-xs text-muted">{{ t('subsiteApply.prior.reapplyHint') }}</p>
          </div>

          <!-- Dual-Threshold Qualification Card -->
          <div class="surface-card space-y-4 p-4 sm:p-6" data-testid="subsite-apply-threshold-card">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="space-y-0.5">
                <div class="flex flex-wrap items-center gap-2">
                  <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteApply.threshold.title') }}</h2>
                  <UBadge
                    v-if="status.auto_approve"
                    color="success"
                    variant="subtle"
                    size="xs"
                    data-testid="subsite-apply-auto-approve-badge"
                  >
                    {{ t('subsiteApply.threshold.autoApproveBadge') }}
                  </UBadge>
                </div>
                <p class="text-xs text-muted">
                  {{
                    status.auto_approve
                      ? t('subsiteApply.threshold.autoApproveSubtitle')
                      : t('subsiteApply.threshold.subtitle')
                  }}
                </p>
              </div>
              <div class="flex items-center gap-2 rounded-xl border border-default bg-muted/30 px-3 py-1.5" data-testid="subsite-apply-spendable-balance">
                <span class="text-xs text-muted">{{ t('subsiteApply.threshold.spendableBalance') }}</span>
                <span class="text-sm font-semibold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(status.spendable_balance) }}
                </span>
              </div>
            </div>

            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <!-- Option 1: Cumulative Recharge Free Tier -->
              <div
                class="flex flex-col justify-between gap-3 rounded-xl border p-4 transition-colors"
                :class="
                  status.qualification_mode === 'cumulative_recharge'
                    ? 'border-success/50 bg-success/5 ring-1 ring-inset ring-success/25'
                    : 'border-default bg-muted/20'
                "
                data-testid="subsite-apply-tier-free"
              >
                <div class="space-y-2">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 text-sm font-semibold text-highlighted">
                      <UIcon name="i-lucide-badge-check" class="size-4 text-success" />
                      {{ t('subsiteApply.threshold.freeTitle') }}
                    </span>
                    <UBadge
                      :color="status.qualification_mode === 'cumulative_recharge' ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                    >
                      {{
                        status.qualification_mode === 'cumulative_recharge'
                          ? t('subsiteApply.threshold.matchedBadge')
                          : t('subsiteApply.threshold.notMatchedBadge')
                      }}
                    </UBadge>
                  </div>
                  <p class="text-xs leading-relaxed text-muted">
                    {{
                      t('subsiteApply.threshold.freeDesc', {
                        threshold: formatSubsiteUsd(status.min_total_recharged),
                      })
                    }}
                  </p>
                </div>

                <div class="space-y-1.5">
                  <div class="flex items-center justify-between text-xs tabular-nums">
                    <span class="text-muted">{{ t('subsiteApply.threshold.currentRecharge') }}</span>
                    <span class="font-semibold text-highlighted">
                      {{ formatSubsiteUsd(status.total_recharged) }} / {{ formatSubsiteUsd(status.min_total_recharged) }}
                    </span>
                  </div>
                  <div class="h-1.5 w-full overflow-hidden rounded-full bg-default">
                    <div
                      class="h-full rounded-full transition-[width,background-color]"
                      :class="status.qualification_mode === 'cumulative_recharge' ? 'bg-success' : 'bg-primary'"
                      :style="{ width: `${rechargeProgressPercent}%` }"
                    />
                  </div>
                </div>
              </div>

              <!-- Option 2: Balance Fee -->
              <div
                class="flex flex-col justify-between gap-3 rounded-xl border p-4 transition-colors"
                :class="
                  status.qualification_mode === 'balance_fee'
                    ? 'border-primary/50 bg-primary/5 ring-1 ring-inset ring-primary/25'
                    : 'border-default bg-muted/20'
                "
                data-testid="subsite-apply-tier-fee"
              >
                <div class="space-y-2">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 text-sm font-semibold text-highlighted">
                      <UIcon name="i-lucide-wallet" class="size-4 text-primary" />
                      {{
                        t('subsiteApply.threshold.feeTitle', {
                          fee: formatSubsiteUsd(status.balance_fee),
                        })
                      }}
                    </span>
                    <UBadge
                      :color="status.qualification_mode === 'balance_fee' ? 'primary' : 'neutral'"
                      variant="subtle"
                      size="xs"
                    >
                      {{
                        status.qualification_mode === 'balance_fee'
                          ? t('subsiteApply.threshold.activeModeBadge')
                          : t('subsiteApply.threshold.backupModeBadge')
                      }}
                    </UBadge>
                  </div>
                  <p class="text-xs leading-relaxed text-muted">
                    {{
                      t('subsiteApply.threshold.feeDesc', {
                        fee: formatSubsiteUsd(status.balance_fee),
                      })
                    }}
                  </p>
                </div>

                <div class="flex items-center justify-between rounded-lg bg-default/70 px-3 py-2 text-xs">
                  <span class="text-muted">{{ t('subsiteApply.threshold.payableNow') }}</span>
                  <span class="font-semibold tabular-nums text-highlighted">
                    {{
                      status.qualification_mode === 'cumulative_recharge'
                        ? formatSubsiteUsd(0)
                        : formatSubsiteUsd(status.balance_fee)
                    }}
                  </span>
                </div>
              </div>
            </div>

            <!-- Block Reason Alerts -->
            <UAlert
              v-if="!status.self_apply_enabled || status.block_reason === 'self_apply_disabled'"
              color="neutral"
              variant="subtle"
              icon="i-lucide-pause-circle"
              :title="t('subsiteApply.alerts.disabled')"
              data-testid="subsite-apply-disabled-alert"
            />
            <UAlert
              v-else-if="status.block_reason === 'user_inactive'"
              color="error"
              variant="subtle"
              icon="i-lucide-ban"
              :title="t('subsiteApply.alerts.userInactive')"
              data-testid="subsite-apply-inactive-alert"
            />
            <UAlert
              v-else-if="status.block_reason === 'insufficient_balance'"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :title="
                t('subsiteApply.alerts.insufficientBalance', {
                  fee: formatSubsiteUsd(status.balance_fee),
                  balance: formatSubsiteUsd(status.spendable_balance),
                })
              "
              data-testid="subsite-apply-insufficient-alert"
            >
              <template v-if="paymentEnabled" #actions>
                <UButton color="warning" variant="soft" size="sm" to="/purchase" :label="t('subsiteApply.actions.goRecharge')" />
              </template>
            </UAlert>
          </div>

          <!-- Application Submission Form -->
          <form
            class="surface-card space-y-4 p-4 sm:space-y-5 sm:p-6"
            data-testid="subsite-apply-form"
            @submit.prevent="handleSubmit"
          >
            <div>
              <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteApply.form.title') }}</h2>
              <p class="mt-0.5 text-xs text-muted">
                {{ status.auto_approve ? t('subsiteApply.form.autoApproveSubtitle') : t('subsiteApply.form.subtitle') }}
              </p>
            </div>

            <UFormField :label="t('subsiteApply.fields.siteName')" required>
              <UInput
                v-model="form.site_name"
                class="w-full"
                size="lg"
                maxlength="120"
                :disabled="!status.can_apply || submitting"
                :placeholder="t('subsiteApply.fields.siteNamePlaceholder')"
                data-testid="subsite-apply-site-name"
              />
              <template #hint>
                <span class="text-xs tabular-nums text-muted">{{ form.site_name.length }}/120</span>
              </template>
            </UFormField>

            <UFormField :label="t('subsiteApply.fields.applyReason')" required>
              <UTextarea
                v-model="form.apply_reason"
                class="w-full"
                :rows="4"
                maxlength="1000"
                :disabled="!status.can_apply || submitting"
                :placeholder="t('subsiteApply.fields.applyReasonPlaceholder')"
                data-testid="subsite-apply-reason"
              />
              <template #hint>
                <span class="text-xs tabular-nums text-muted">{{ form.apply_reason.length }}/1000</span>
              </template>
            </UFormField>

            <div class="flex flex-col gap-3 border-t border-default pt-4 sm:flex-row sm:items-center sm:justify-between">
              <p class="text-xs text-muted">
                {{
                  status.qualification_mode === 'cumulative_recharge'
                    ? (status.auto_approve ? t('subsiteApply.form.freeSubmitAutoNote') : t('subsiteApply.form.freeSubmitNote'))
                    : (status.auto_approve
                      ? t('subsiteApply.form.feeSubmitAutoNote', { fee: formatSubsiteUsd(status.balance_fee) })
                      : t('subsiteApply.form.feeSubmitNote', { fee: formatSubsiteUsd(status.balance_fee) }))
                }}
              </p>
              <UButton
                type="submit"
                color="primary"
                size="lg"
                icon="i-lucide-send"
                class="w-full shrink-0 justify-center rounded-xl sm:w-auto"
                :loading="submitting"
                :disabled="!canSubmit"
                :label="submitButtonLabel"
                data-testid="subsite-apply-submit"
              />
            </div>
          </form>
        </template>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMediaQuery } from '@vueuse/core'
import AppLayout from '@/components/layout/AppLayout.vue'
import { NAVBAR_ACTIONS_QUERY } from '@/components/layout/dashboardFrame'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import Skeleton from '@/components/common/Skeleton.vue'
import { useAppStore, useAuthStore } from '@/stores'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import {
  getMySubsiteApplication,
  submitSubsiteApplication,
  type SubsiteApplicationStatusView,
} from '@/api/subsiteApplication'
import { setSubsiteApplicationStatusCache } from '@/composables/useSubsiteApplicationAccess'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useSubsiteOwnerAccess } from '@/composables/useSubsiteOwnerAccess'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteUsd,
  subsiteApplicationStatusColor,
  subsiteStatusColor,
} from '@/utils/subsiteFormat'

const { t } = useI18n()
const isWideNavbar = useMediaQuery(NAVBAR_ACTIONS_QUERY)
const appStore = useAppStore()
const authStore = useAuthStore()
const { refreshSubsiteOwnerAccess } = useSubsiteOwnerAccess()

const SUBSITE_APPLY_CACHE_KEY = 'user:subsite-apply:status'
const cachedStatus = (!appStore.isSubsite && !authStore.isSubsiteUser)
  ? getViewCache<SubsiteApplicationStatusView>(SUBSITE_APPLY_CACHE_KEY)
  : undefined

const loading = ref(!cachedStatus && !appStore.isSubsite && !authStore.isSubsiteUser)
const submitting = ref(false)
const loadError = ref('')
const status = ref<SubsiteApplicationStatusView | null>(cachedStatus ?? null)
const showSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => status.value !== null,
})
let statusRequestId = 0

const form = reactive({
  site_name: '',
  apply_reason: '',
})

const paymentEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.payment))

const isMainSiteBlocked = computed(
  () =>
    appStore.isSubsite ||
    authStore.isSubsiteUser ||
    status.value?.block_reason === 'subsite_downstream_user',
)

const rechargeProgressPercent = computed(() => {
  if (!status.value) return 0
  const threshold = Number(status.value.min_total_recharged || 0)
  if (threshold <= 0) return 100
  const ratio = (Number(status.value.total_recharged || 0) / threshold) * 100
  return Math.max(0, Math.min(100, Math.round(ratio)))
})

const canSubmit = computed(() => {
  if (!status.value || !status.value.can_apply || submitting.value) return false
  return form.site_name.trim().length > 0 && form.apply_reason.trim().length > 0
})

const submitButtonLabel = computed(() => {
  if (!status.value) return t('subsiteApply.actions.submitFree')
  if (status.value.qualification_mode === 'cumulative_recharge' || status.value.balance_fee <= 0) {
    return status.value.auto_approve
      ? t('subsiteApply.actions.submitFreeInstant')
      : t('subsiteApply.actions.submitFree')
  }
  return status.value.auto_approve
    ? t('subsiteApply.actions.submitWithFeeInstant', {
        fee: formatSubsiteUsd(status.value.balance_fee),
      })
    : t('subsiteApply.actions.submitWithFee', {
        fee: formatSubsiteUsd(status.value.balance_fee),
      })
})

async function loadStatus(silent = false) {
  const isSilent = silent === true
  if (appStore.isSubsite || authStore.isSubsiteUser) {
    loading.value = false
    return
  }
  const requestId = ++statusRequestId
  const cacheGen = getViewCacheGeneration()
  if (!isSilent) {
    loading.value = true
  }
  loadError.value = ''
  try {
    const view = await getMySubsiteApplication()
    if (requestId !== statusRequestId || !isViewCacheGenerationCurrent(cacheGen)) return
    status.value = view
    setViewCache(SUBSITE_APPLY_CACHE_KEY, view, { generation: cacheGen })
    setSubsiteApplicationStatusCache(authStore.user?.id ?? null, view)
  } catch (error) {
    if (requestId === statusRequestId && isViewCacheGenerationCurrent(cacheGen) && (!isSilent || !status.value)) {
      loadError.value = extractSubsiteErrorMessage(error, t('subsiteApply.alerts.loadFailed'), t)
    }
  } finally {
    if (requestId === statusRequestId) {
      loading.value = false
    }
  }
}

async function handleSubmit() {
  if (!canSubmit.value || !status.value) return
  submitting.value = true
  const cacheGen = getViewCacheGeneration()
  const maxFeeAmount =
    status.value.qualification_mode === 'cumulative_recharge'
      ? 0
      : Math.max(0, Number(status.value.balance_fee || 0))
  try {
    const nextView = await submitSubsiteApplication({
      site_name: form.site_name.trim(),
      apply_reason: form.apply_reason.trim(),
      max_fee_amount: maxFeeAmount,
    })
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    statusRequestId += 1
    loading.value = false
    status.value = nextView
    setViewCache(SUBSITE_APPLY_CACHE_KEY, nextView, { generation: cacheGen })
    invalidateViewCache('user:subsite-admin')
    invalidateViewCache('user:dashboard')
    invalidateViewCache('user:billing')
    setSubsiteApplicationStatusCache(authStore.user?.id ?? null, nextView)
    form.site_name = ''
    form.apply_reason = ''
    appStore.showSuccess(
      nextView.owns_subsite
        ? t('subsiteApply.alerts.submitAutoApproved')
        : t('subsiteApply.alerts.submitSuccess'),
    )
    try {
      await authStore.refreshUser({ force: true })
    } catch {
      // Non-fatal: application already submitted and status view updated
    }
    if (nextView.owns_subsite) {
      try {
        await refreshSubsiteOwnerAccess(true)
      } catch {
        // Non-fatal: owner access will refresh on next navigation
      }
    }
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    await loadStatus()
  } finally {
    submitting.value = false
  }
}

onMounted(() => {
  void loadStatus(Boolean(cachedStatus))
})
</script>

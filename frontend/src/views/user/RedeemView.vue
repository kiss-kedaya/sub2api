<template>
  <AppLayout>
    <div class="signal-account-page mx-auto max-w-3xl space-y-4 sm:space-y-6">
      <UserPageHeader flush :title="t('redeem.title')">
        <template v-if="hasRouter" #actions>
          <UButton to="/billing" color="neutral" variant="outline" icon="i-lucide-receipt-text">{{ t('billing.rechargeChannels.viewBilling') }}</UButton>
        </template>
      </UserPageHeader>

      <RechargeMethodNav
        v-if="!keyRotationRequired"
        active="redeem"
        :payment-enabled="paymentMethodEnabled"
        :crypto-enabled="cryptoMethodEnabled"
        :redeem-enabled="true"
      />

      <!-- 密钥轮换门禁：未完成整改时兑换全链路（含历史读取）被后端 403 拦截 -->
      <KeyRotationGateNotice v-if="keyRotationRequired" :status="keyRotationStatus" />
      <KeyRotationRiskAckBanner v-else-if="riskAckActive" :status="keyRotationStatus" />
      <TwoFactorSuggestionBanner storage-key="redeem" />
      <div
        class="grid divide-x divide-default overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none"
        :class="showSubsiteBonusCard ? 'grid-cols-3' : 'grid-cols-2 sm:grid-cols-[1.4fr_1fr]'"
      >
        <div class="min-w-0 px-3 py-3 sm:px-6 sm:py-4">
          <p class="truncate text-xs text-muted sm:text-sm">{{ t('redeem.currentBalance') }}</p>
          <p class="mt-0.5 break-words text-base font-semibold tabular-nums text-highlighted sm:mt-1 sm:text-2xl">
            ${{ user?.balance?.toFixed(2) || '0.00' }}
          </p>
        </div>
        <div v-if="showSubsiteBonusCard" class="min-w-0 px-3 py-3 sm:px-6 sm:py-4" data-testid="redeem-subsite-bonus-balance">
          <p class="truncate text-xs text-muted sm:text-sm">{{ t('redeem.bonusBalance') }}</p>
          <p class="mt-0.5 break-words text-base font-semibold tabular-nums text-emerald-600 sm:mt-1 sm:text-2xl dark:text-emerald-400">
            ${{ Number(user?.bonus_balance ?? user?.subsite_bonus_balance ?? 0).toFixed(2) }}
          </p>
        </div>
        <div class="min-w-0 px-3 py-3 sm:px-6 sm:py-4">
          <p class="truncate text-xs text-muted sm:text-sm">{{ t('redeem.concurrency') }}</p>
          <p class="mt-0.5 break-words text-base font-semibold tabular-nums text-highlighted sm:mt-1 sm:text-2xl">
            {{ user?.concurrency || 0 }} <span class="text-[11px] font-normal text-muted sm:text-xs">{{ t('redeem.requests') }}</span>
          </p>
        </div>
      </div>
      <UAlert
        v-if="showSubsiteBonusCard"
        color="info"
        variant="subtle"
        icon="i-lucide-gift"
        :description="t('redeem.bonusIsolationBanner')"
        data-testid="redeem-subsite-bonus-banner"
      />
      <div
        v-if="showTeamBillingNote"
        class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default bg-elevated/40 px-3.5 py-2 text-xs text-muted"
        data-test="redeem-team-billing-hint"
      >
        <span class="inline-flex items-center gap-2">
          <UIcon name="i-lucide-users-round" class="size-4 shrink-0 text-primary" aria-hidden="true" />
          {{ t('teams.adapters.fundTeamHint') }}
        </span>
        <UButton :to="teamBillingTarget" size="xs" color="primary" variant="link" trailing-icon="i-lucide-arrow-right">
          {{ t('teams.adapters.goToTeamBilling') }}
        </UButton>
      </div>

      <!-- 负余额不是系统乱扣：临时入账被链上回滚 + 已消费才会为负，必须说清楚。
           不引入欠款迁移，余额口径保持为负。 -->
      <UAlert
        v-if="isNegativeBalance"
        color="error"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :title="t('redeem.negativeBalanceTitle')"
        :description="t('redeem.negativeBalanceNotice')"
        data-testid="negative-balance-notice"
      />

      <!-- Redeem Form -->
      <section v-if="!keyRotationRequired" class="rounded-lg bg-default p-4 shadow-xs ring ring-default sm:p-6 dark:shadow-none">
        <form @submit.prevent="handleRedeem" class="space-y-4 sm:space-y-5">
          <div>
            <label for="code" class="mb-1.5 block text-sm font-medium text-default">
              {{ t('redeem.redeemCodeLabel') }}
            </label>
            <UInput
              id="code"
              v-model="redeemCode"
              type="text"
              required
              size="xl"
              icon="i-lucide-gift"
              class="w-full"
              :placeholder="t('redeem.redeemCodePlaceholder')"
              :disabled="submitting"
              aria-describedby="redeem-code-hint"
            />
            <p id="redeem-code-hint" class="mt-1.5 text-xs text-muted">
              {{ t('redeem.redeemCodeHint') }}
            </p>
          </div>

          <UButton
            type="submit"
            size="xl"
            block
            :loading="submitting"
            :icon="submitting ? 'i-lucide-loader-circle' : 'i-lucide-circle-check'"
            :ui="{ leadingIcon: submitting ? 'animate-spin motion-reduce:animate-none' : '' }"
            :disabled="!redeemCode.trim() || submitting"
            data-testid="redeem-submit"
          >
            {{ submitting ? t('redeem.redeeming') : t('redeem.redeemButton') }}
          </UButton>
        </form>
      </section>

      <!-- Error Message -->
      <div
        class="min-h-0 max-h-24 overflow-y-auto rounded-lg sm:h-24 sm:min-h-24"
        :class="{ 'hidden sm:block': !errorMessage }"
        aria-live="polite"
        :tabindex="errorMessage ? 0 : undefined"
      >
        <UAlert
          v-if="errorMessage"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-lucide-circle-alert"
          :title="t('redeem.redeemFailed')"
          :description="errorMessage"
        />
      </div>

      <!-- Information Card -->
      <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :title="t('redeem.aboutCodes')">
        <template #description>
          <ul class="mt-1 list-outside list-disc space-y-1 pl-4">
            <li>{{ t('redeem.codeRule1') }}</li>
            <li>{{ t('redeem.codeRule2') }}</li>
            <li>
              {{ t('redeem.codeRule3') }}
              <UBadge v-if="contactInfo" color="neutral" variant="outline" class="ml-1.5">
                {{ contactInfo }}
              </UBadge>
            </li>
            <li>{{ t('redeem.codeRule4') }}</li>
            <li v-if="showSubsiteBonusCard">{{ t('redeem.codeRuleBonus') }}</li>
          </ul>
        </template>
      </UAlert>

      <!-- Recent Activity -->
      <section v-if="!keyRotationRequired" class="overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none">
        <header class="border-b border-default px-5 py-4 sm:px-6">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('redeem.recentActivity') }}
          </h2>
        </header>
        <div class="px-5 py-4 sm:px-6" :aria-busy="loadingHistory" data-testid="redeem-history">
          <!-- Loading State -->
          <div v-if="showHistorySpinner" class="flex items-center justify-center py-8">
            <UIcon name="i-lucide-loader-circle" class="size-6 animate-spin motion-reduce:animate-none text-muted" />
          </div>

          <div v-else-if="loadingHistory && history.length === 0 && !hasLoadedHistoryOnce" class="min-h-24" />

          <!-- History List -->
          <ul v-else-if="history.length > 0" class="-my-1 divide-y divide-default">
            <li
              v-for="item in history"
              :key="item.id"
              class="flex items-start justify-between gap-4 py-3 sm:items-center"
            >
              <div class="flex min-w-0 items-center gap-3">
                <div
                  :class="[
                    'flex size-9 shrink-0 items-center justify-center rounded-lg',
                    isBalanceType(item.type)
                      ? item.value >= 0
                        ? 'bg-emerald-100 dark:bg-emerald-900/30'
                        : 'bg-red-100 dark:bg-red-900/30'
                      : isSubscriptionType(item.type)
                        ? 'bg-purple-100 dark:bg-purple-900/30'
                        : item.value >= 0
                          ? 'bg-blue-100 dark:bg-blue-900/30'
                          : 'bg-orange-100 dark:bg-orange-900/30'
                  ]"
                >
                  <!-- 余额类型图标 -->
                  <Icon
                    v-if="isBalanceType(item.type)"
                    name="dollar"
                    size="md"
                    :class="
                      item.value >= 0
                        ? 'text-emerald-700 dark:text-emerald-400'
                        : 'text-red-600 dark:text-red-400'
                    "
                  />
                  <!-- 订阅类型图标 -->
                  <Icon
                    v-else-if="isSubscriptionType(item.type)"
                    name="badge"
                    size="md"
                    class="text-purple-600 dark:text-purple-400"
                  />
                  <!-- 并发类型图标 -->
                  <Icon
                    v-else
                    name="bolt"
                    size="md"
                    :class="
                      item.value >= 0
                        ? 'text-blue-600 dark:text-blue-400'
                        : 'text-orange-800 dark:text-orange-400'
                    "
                  />
                </div>
                <div class="min-w-0">
                  <p class="text-sm font-medium text-highlighted">
                    {{ getHistoryItemTitle(item) }}
                  </p>
                  <p class="text-xs text-muted">
                    {{ formatDateTime(item.used_at) }}
                  </p>
                </div>
              </div>
              <div class="shrink-0 text-right">
                <p
                  :class="[
                    'text-sm font-semibold tabular-nums',
                    isBalanceType(item.type)
                      ? item.value >= 0
                        ? 'text-emerald-700 dark:text-emerald-400'
                        : 'text-red-600 dark:text-red-400'
                      : isSubscriptionType(item.type)
                        ? 'text-purple-600 dark:text-purple-400'
                        : item.value >= 0
                          ? 'text-blue-600 dark:text-blue-400'
                          : 'text-orange-800 dark:text-orange-400'
                  ]"
                >
                  {{ formatHistoryValue(item) }}
                </p>
                <p
                  v-if="!isAdminAdjustment(item.type) && !isRevokeType(item.type)"
                  class="wrap-anywhere font-mono text-xs text-dimmed"
                >
                  {{ item.code }}
                </p>
                <p v-else-if="isAdminAdjustment(item.type)" class="text-xs text-dimmed">
                  {{ t('redeem.adminAdjustment') }}
                </p>
                <!-- Display notes for admin adjustments -->
                <p
                  v-if="item.notes"
                  class="mt-1 max-w-[200px] truncate text-xs italic text-muted"
                  :title="item.notes"
                >
                  {{ item.notes }}
                </p>
              </div>
            </li>
          </ul>

          <!-- Empty State -->
          <div v-else class="flex flex-col items-center py-8 text-center">
            <div class="mb-3 flex size-12 items-center justify-center rounded-lg bg-elevated">
              <UIcon name="i-lucide-clock" class="size-6 text-dimmed" />
            </div>
            <p class="text-sm text-muted">
              {{ t('redeem.historyWillAppear') }}
            </p>
          </div>
        </div>
        <footer class="flex flex-wrap items-center justify-between gap-3 border-t border-default px-5 py-3 text-sm text-muted sm:px-6">
          <span class="tabular-nums">{{ t('common.total') }}: {{ historyTotal }} {{ t('pagination.results') }}</span>
          <div class="flex flex-wrap items-center gap-2">
            <div class="flex items-center gap-2">
              <span>{{ t('pagination.perPage') }}</span>
              <Select
                :model-value="historyPageSize"
                :options="historyPageSizeOptions"
                :searchable="false"
                :disabled="loadingHistory || submitting"
                :aria-label="t('pagination.perPage')"
                class="w-24"
                data-testid="redeem-history-page-size"
                @update:model-value="historyPageSize = Number($event ?? 20)"
                @change="fetchHistory(1)"
              />
            </div>
            <UButton
              color="neutral"
              variant="outline"
              class="min-h-11 sm:min-h-9"
              :disabled="loadingHistory || submitting || historyPage <= 1"
              @click="fetchHistory(historyPage - 1)"
            >{{ t('pagination.previous') }}</UButton>
            <UButton
              color="neutral"
              variant="outline"
              class="min-h-11 sm:min-h-9"
              :disabled="loadingHistory || submitting || historyPage * historyPageSize >= historyTotal"
              @click="fetchHistory(historyPage + 1)"
            >{{ t('pagination.next') }}</UButton>
          </div>
        </footer>
      </section>
    </div>

    <BaseDialog
      :show="showRedeemResult"
      :title="t('redeem.redeemSuccess')"
      :description="t('redeem.resultDescription')"
      width="normal"
      close-on-click-outside
      @close="showRedeemResult = false"
    >
      <div v-if="redeemResult" data-testid="redeem-result-modal-content" class="space-y-4">
        <UAlert color="success" variant="subtle" icon="i-lucide-circle-check">
          <template #description>
            <div v-if="redeemResult.type === 'balance'" class="space-y-2">
              <p class="font-semibold tabular-nums">
                {{ t(redeemResult.value >= 0 ? 'redeem.balanceChange' : 'redeem.balanceDeducted') }}:
                {{ formatSignedCurrency(redeemResult.value) }}
              </p>
              <p v-if="redeemBalanceAfter !== null" class="text-sm">
                {{ t('redeem.newBalance') }}:
                <span class="font-semibold tabular-nums">${{ redeemBalanceAfter.toFixed(2) }}</span>
              </p>
            </div>
            <div v-else-if="redeemResult.type === 'concurrency'" class="space-y-2">
              <p class="font-semibold tabular-nums">
                {{ t(redeemConcurrencyChange >= 0 ? 'redeem.concurrencyChange' : 'redeem.concurrencyReduced') }}:
                {{ formatSignedNumber(redeemConcurrencyChange) }} {{ t('redeem.concurrentRequests') }}
              </p>
              <p v-if="redeemConcurrencyAfter !== null" class="text-sm">
                {{ t('redeem.newConcurrency') }}:
                <span class="font-semibold tabular-nums">{{ redeemConcurrencyAfter }} {{ t('redeem.requests') }}</span>
              </p>
            </div>
            <div v-else-if="redeemResult.type === 'subscription'" class="space-y-2">
              <p class="font-semibold">
                {{ t(redeemResult.validity_days != null && redeemResult.validity_days < 0 ? 'redeem.subscriptionUpdated' : 'redeem.subscriptionAssigned') }}
              </p>
              <p v-if="redeemResult.group?.name" class="text-sm">{{ redeemResult.group.name }}</p>
              <p v-else-if="redeemResult.group_id != null" class="text-sm text-muted">
                {{ t('redeem.subscriptionGroup') }} #{{ redeemResult.group_id }}
              </p>
              <p v-if="redeemSubscriptionDays" class="text-sm text-muted">
                {{ t(redeemSubscriptionDays < 0 ? 'redeem.subscriptionDaysReduced' : 'redeem.subscriptionDays', { days: Math.abs(redeemSubscriptionDays) }) }}
              </p>
            </div>
            <div v-else-if="isBonusRedeemType(redeemResult.type)" class="space-y-2">
              <p class="font-semibold tabular-nums">
                {{ t('redeem.bonusAdded') }}:
                {{ formatSignedCurrency(redeemResult.value) }}
              </p>
              <p v-if="redeemSubsiteBonusAfter !== null" class="text-sm">
                {{ t('redeem.newBonusBalance') }}:
                <span class="font-semibold tabular-nums">${{ redeemSubsiteBonusAfter.toFixed(2) }}</span>
              </p>
              <p class="text-xs text-muted">{{ t('redeem.bonusIsolationBanner') }}</p>
            </div>
            <p v-else class="font-medium">{{ t('redeem.resultRecorded') }}</p>
          </template>
        </UAlert>
      </div>
      <template #footer>
        <UButton
          color="neutral"
          variant="outline"
          class="max-sm:min-h-11 max-sm:w-full max-sm:justify-center"
          @click="showRedeemResult = false"
        >
          {{ t('common.close') }}
        </UButton>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, inject, onMounted } from 'vue'
import { routerKey } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useSubscriptionStore } from '@/stores/subscriptions'
import { useTeamsStore } from '@/stores/teams'
import { redeemAPI, authAPI, type RedeemHistoryItem } from '@/api'
import type { RedeemCode } from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import KeyRotationGateNotice from '@/components/user/KeyRotationGateNotice.vue'
import KeyRotationRiskAckBanner from '@/components/user/KeyRotationRiskAckBanner.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import RechargeMethodNav from '@/components/payment/RechargeMethodNav.vue'
import { isKeyRotationRequiredError } from '@/api/keyRotationGate'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useKeyRotationGate } from '@/composables/useKeyRotationGate'
import TwoFactorSuggestionBanner from '@/components/user/TwoFactorSuggestionBanner.vue'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { formatDateTime } from '@/utils/format'
import { extractApiErrorCode, localizeStepUpErrorCode } from '@/utils/apiError'

const { t, te } = useI18n()
const authStore = useAuthStore()
const appStore = useAppStore()
const hasRouter = Boolean(inject(routerKey, null))
const paymentMethodEnabled = computed(() => appStore.cachedPublicSettings?.payment_enabled !== false && !authStore.isSimpleMode)
const cryptoMethodEnabled = computed(() => appStore.cachedPublicSettings?.crypto_enabled === true)
const subscriptionStore = useSubscriptionStore()
const teamsStore = getActivePinia() ? useTeamsStore() : null
const teamsEnabled = computed(() => appStore.cachedPublicSettings?.teams_enabled !== false)
const isBillingEligibleTeam = (team: { my_role?: string } | null | undefined): boolean =>
  team?.my_role === 'owner' || team?.my_role === 'admin'
const billingEligibleTeam = computed(() => {
  const active = teamsStore?.activeTeam
  if (isBillingEligibleTeam(active)) return active!
  return teamsStore?.myTeams.find((team) => isBillingEligibleTeam(team)) ?? null
})
const showTeamBillingNote = computed(() => teamsEnabled.value && billingEligibleTeam.value !== null)
const teamBillingTarget = computed(() =>
  billingEligibleTeam.value ? `/teams/${billingEligibleTeam.value.id}?tab=billing` : '/teams'
)
const { required: keyRotationRequired, status: keyRotationStatus } = useKeyRotationGate()
const riskAckActive = computed(
  () => !keyRotationRequired.value && Boolean(keyRotationStatus.value?.risk_ack_expires_at)
)

const isBonusRedeemType = (type: string | undefined): boolean =>
  type === 'bonus' || type === 'subsite_bonus'

const user = computed(() => authStore.user)
const hasSubsiteBonusHistory = computed(() => history.value.some((item) => isBonusRedeemType(item.type)))
const showSubsiteBonusCard = computed(
  () =>
    (user.value?.bonus_balance ?? user.value?.subsite_bonus_balance ?? 0) > 0 ||
    (redeemSubsiteBonusAfter.value ?? 0) > 0 ||
    hasSubsiteBonusHistory.value
)
// 允许余额为负（临时入账被回滚后用户已消费的部分）；这里只负责解释，不改口径。
const isNegativeBalance = computed(() => (user.value?.balance ?? 0) < 0)

const redeemCode = ref('')
const submitting = ref(false)
const redeemResult = ref<RedeemCode | null>(null)
const showRedeemResult = ref(false)
const redeemBalanceAfter = ref<number | null>(null)
const redeemConcurrencyAfter = ref<number | null>(null)
const redeemSubsiteBonusAfter = ref<number | null>(null)
const errorMessage = ref('')
const redeemConcurrencyChange = computed(() => Math.trunc(redeemResult.value?.value ?? 0))
// The service applies 30 days when an older/legacy subscription code carries zero days.
const redeemSubscriptionDays = computed(() => {
  if (redeemResult.value?.type !== 'subscription') return 0
  return redeemResult.value.validity_days === 0 ? 30 : redeemResult.value.validity_days ?? 0
})

// History data
const REDEEM_HISTORY_CACHE_KEY = 'user:redeem:history'
interface CachedRedeemHistory {
  page_size: number
  items: RedeemHistoryItem[]
  total: number
}
const cachedHistory = getViewCache<CachedRedeemHistory>(REDEEM_HISTORY_CACHE_KEY)
const historyMatched = cachedHistory && cachedHistory.page_size === 20

const history = ref<RedeemHistoryItem[]>(historyMatched ? cachedHistory.items : [])
const hasLoadedHistoryOnce = ref(Boolean(historyMatched))
const loadingHistory = ref(false)
const showHistorySpinner = useDelayedLoading(loadingHistory, {
  delayMs: 180,
  hasData: () => history.value.length > 0 || hasLoadedHistoryOnce.value,
})
const historyPage = ref(1)
const historyPageSize = ref(20)
const historyPageSizeOptions = [
  { value: 20, label: '20' },
  { value: 50, label: '50' },
  { value: 100, label: '100' }
]
const historyTotal = ref(historyMatched ? cachedHistory.total : 0)
let historyRequest = 0
let loadedHistoryPageSize = 20
const fetchedContactInfo = ref<string | null>(null)
const contactInfo = computed(() => {
  if (!appStore.isSubsite && authStore.isSubsiteUser) {
    return ''
  }
  if (fetchedContactInfo.value !== null) {
    return fetchedContactInfo.value.trim()
  }
  return (appStore.effectiveContactInfo || appStore.cachedPublicSettings?.contact_info || '').trim()
})

// Helper functions for history display
const isBalanceType = (type: string) => {
  // crypto_revoke / invoice_fee / invoice_fee_refund 是服务端合成的余额流水，展示口径与余额一致。
  return type === 'balance' || type === 'admin_balance' || type === 'payment_balance' || type === 'affiliate_balance' || type === 'crypto_revoke' || type === 'invoice_fee' || type === 'invoice_fee_refund' || isBonusRedeemType(type)
}

const isSubscriptionType = (type: string) => {
  return type === 'subscription'
}

const isAdminAdjustment = (type: string) => {
  return type === 'admin_balance' || type === 'admin_concurrency'
}

const isRevokeType = (type: string) => type === 'crypto_revoke'

const getHistoryItemTitle = (item: RedeemHistoryItem) => {
  if (item.type === 'balance') {
    return t('redeem.balanceAddedRedeem')
  } else if (isBonusRedeemType(item.type)) {
    return t('redeem.bonusAdded')
  } else if (item.type === 'payment_balance') {
    return t('redeem.balanceAddedCrypto')
  } else if (item.type === 'affiliate_balance') {
    return t('redeem.balanceAddedAffiliate')
  } else if (item.type === 'admin_balance') {
    return item.value >= 0 ? t('redeem.balanceAddedAdmin') : t('redeem.balanceDeductedAdmin')
  } else if (item.type === 'crypto_revoke') {
    return t('redeem.balanceRevokedCrypto')
  } else if (item.type === 'invoice_fee') {
    return t('redeem.invoiceFeeDeducted')
  } else if (item.type === 'invoice_fee_refund') {
    return t('redeem.invoiceFeeRefunded')
  } else if (item.type === 'concurrency') {
    return t('redeem.concurrencyAddedRedeem')
  } else if (item.type === 'admin_concurrency') {
    return item.value >= 0 ? t('redeem.concurrencyAddedAdmin') : t('redeem.concurrencyReducedAdmin')
  } else if (item.type === 'subscription') {
    return t('redeem.subscriptionAssigned')
  }
  return t('common.unknown')
}

const formatHistoryValue = (item: RedeemHistoryItem) => {
  if (isBalanceType(item.type)) {
    // Negative rows (admin deduction / chain revoke) read as "-$4.70", never "$-4.70".
    const sign = item.value >= 0 ? '+' : '-'
    return `${sign}$${Math.abs(item.value).toFixed(2)}`
  } else if (isSubscriptionType(item.type)) {
    // 订阅类型显示有效天数和分组名称
    const days = item.validity_days || Math.round(item.value)
    const groupName = item.group?.name || ''
    return groupName ? `${days}${t('redeem.days')} - ${groupName}` : `${days}${t('redeem.days')}`
  } else {
    const sign = item.value >= 0 ? '+' : ''
    return `${sign}${item.value} ${t('redeem.requests')}`
  }
}

const formatSignedCurrency = (value: number) => `${value >= 0 ? '+' : '-'}$${Math.abs(value).toFixed(2)}`
const formatSignedNumber = (value: number) => `${value >= 0 ? '+' : ''}${value}`

// POST /redeem returns the consumed code, not an authoritative account total. Only
// /auth/me can reconcile the shared balance/concurrency; adding the delta to a
// cached user would double count if an automatic profile refresh already saw it.
const refreshAccountAfterRedeem = async (type: RedeemCode['type']) => {
  try {
    const refreshed = await authStore.refreshUser({ force: true, bypassInflight: true })
    if (type === 'balance' && Number.isFinite(refreshed.balance)) redeemBalanceAfter.value = refreshed.balance
    if (type === 'concurrency' && Number.isFinite(refreshed.concurrency)) redeemConcurrencyAfter.value = refreshed.concurrency
    const refreshedBonus = refreshed.bonus_balance ?? refreshed.subsite_bonus_balance
    if (isBonusRedeemType(type) && Number.isFinite(refreshedBonus)) {
      redeemSubsiteBonusAfter.value = Number(refreshedBonus)
    }
  } catch (error) {
    console.error('Failed to refresh user after redeem:', error)
    appStore.showWarning(t('redeem.userRefreshFailed'))
  }
}

const fetchHistory = async (page = 1, silent = false) => {
  const isSilent = silent === true
  const request = ++historyRequest
  const cacheGen = getViewCacheGeneration()
  const pageSize = historyPageSize.value
  if (!isSilent) {
    loadingHistory.value = true
  }
  try {
    const result = await redeemAPI.getHistory(page, pageSize)
    if (request !== historyRequest || !isViewCacheGenerationCurrent(cacheGen)) return
    history.value = result.items
    historyTotal.value = result.total
    historyPage.value = page
    historyPageSize.value = pageSize
    loadedHistoryPageSize = pageSize
    hasLoadedHistoryOnce.value = true
    if (page === 1 && pageSize === 20) {
      setViewCache(
        REDEEM_HISTORY_CACHE_KEY,
        {
          page_size: pageSize,
          items: result.items,
          total: result.total,
        },
        { generation: cacheGen },
      )
    }
  } catch (error) {
    if (request !== historyRequest) return
    historyPageSize.value = loadedHistoryPageSize
    // 门禁拦截由页面上的整改卡片表达，不再叠加“加载失败”的误导性提示。
    if (!isKeyRotationRequiredError(error) && (!isSilent || !hasLoadedHistoryOnce.value)) {
      appStore.showError(t('redeem.historyLoadFailed'))
      console.error('Failed to fetch history:', error)
    }
  } finally {
    if (request === historyRequest) loadingHistory.value = false
  }
}

const handleRedeem = async () => {
  // Set synchronously before the request so rapid/double form submits share one flight.
  if (submitting.value) return
  if (!redeemCode.value.trim()) {
    appStore.showError(t('redeem.pleaseEnterCode'))
    return
  }

  submitting.value = true
  errorMessage.value = ''
  redeemResult.value = null
  showRedeemResult.value = false
  redeemBalanceAfter.value = null
  redeemConcurrencyAfter.value = null
  redeemSubsiteBonusAfter.value = null

  let result: RedeemCode

  try {
    result = await redeemAPI.redeem(redeemCode.value.trim())
  } catch (error: any) {
    submitting.value = false
    // 403 KEY_ROTATION_REQUIRED：页面已展示整改卡片（由全局事件驱动），
    // 不再弹“兑换失败”，否则会把安全要求说成业务错误。
    if (isKeyRotationRequiredError(error)) return
    const errorCode = extractApiErrorCode(error)
    const stepUpMsg = localizeStepUpErrorCode(errorCode)
    const normalizedCode =
      errorCode && errorCode.startsWith('REDEEM_CODE_') && errorCode.endsWith('SITE_MISMATCH')
        ? 'REDEEM_CODE_SITE_MISMATCH'
        : errorCode
    const codeKey = normalizedCode ? `redeem.errors.${normalizedCode}` : ''
    let localizedCodeMessage = stepUpMsg || ''
    if (!localizedCodeMessage && normalizedCode) {
      if (te?.(codeKey) || normalizedCode === 'REDEEM_CODE_SITE_MISMATCH') {
        localizedCodeMessage = t(codeKey)
      } else {
        const candidate = t(codeKey)
        if (candidate !== codeKey) localizedCodeMessage = candidate
      }
    }
    errorMessage.value =
      localizedCodeMessage ||
      error?.response?.data?.detail ||
      error?.detail ||
      t('redeem.failedToRedeem')
    appStore.showError(localizedCodeMessage || t('redeem.redeemFailed'))
    return
  }

  // The code is consumed now: show the server-confirmed result immediately. Use
  // authoritative post-redeem totals from POST /redeem when present so the modal
  // never shows a stale cached balance while /auth/me?fresh=1 reconciles store state.
  redeemResult.value = result
  if (result.type === 'balance' && typeof result.new_balance === 'number' && Number.isFinite(result.new_balance)) {
    redeemBalanceAfter.value = result.new_balance
  }
  if (result.type === 'concurrency' && typeof result.new_concurrency === 'number' && Number.isFinite(result.new_concurrency)) {
    redeemConcurrencyAfter.value = result.new_concurrency
  }
  const authoritativeBonus = result.new_bonus_balance ?? result.new_subsite_bonus_balance
  if (isBonusRedeemType(result.type) && typeof authoritativeBonus === 'number' && Number.isFinite(authoritativeBonus)) {
    redeemSubsiteBonusAfter.value = authoritativeBonus
  }
  redeemCode.value = ''
  showRedeemResult.value = true
  invalidateViewCache('user:redeem')
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
  invalidateViewCache('user:subscriptions')
  appStore.showSuccess(t('redeem.codeRedeemSuccess'))

  try {
    const refreshAccount = result.type === 'balance' || result.type === 'concurrency' || isBonusRedeemType(result.type)
      ? refreshAccountAfterRedeem(result.type)
      : Promise.resolve()
    const refreshSubscription = result.type === 'subscription'
      ? subscriptionStore.fetchActiveSubscriptions(true).catch((error) => {
        console.error('Failed to refresh subscriptions after redeem:', error)
        appStore.showWarning(t('redeem.subscriptionRefreshFailed'))
      })
      : Promise.resolve()
    // Keep the form single-flight through reconciliation. The success modal is
    // already open and dismissible; no stale follow-up can overwrite a later redeem.
    await Promise.all([refreshAccount, refreshSubscription, fetchHistory()])
  } finally {
    submitting.value = false
  }
}

onMounted(async () => {
  void fetchHistory(1, Boolean(historyMatched))
  if (teamsEnabled.value && teamsStore) {
    void teamsStore.fetchMyTeams().catch(() => {})
  }
  try {
    const settings = await authAPI.getPublicSettings()
    fetchedContactInfo.value = settings.contact_info || ''
  } catch (error) {
    console.error('Failed to load contact info:', error)
  }
})
</script>

<style scoped>
.fade-enter-active {
  transition: opacity 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.fade-leave-active {
  transition: opacity 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), transform 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}

@media (prefers-reduced-motion: reduce) {
  .fade-enter-active,
  .fade-leave-active {
    transition: opacity 120ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
  }

  .fade-enter-from,
  .fade-leave-to {
    transform: none;
  }
}
</style>

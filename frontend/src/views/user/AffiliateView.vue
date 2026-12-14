<template>
  <AppLayout>
    <div class="signal-account-page signal-affiliate space-y-6">
      <UserPageHeader flush :title="t('affiliate.title')" :description="t('affiliate.description')" />
      <div
        v-if="showSkeleton"
        class="space-y-6"
        role="status"
        aria-busy="true"
        :aria-label="t('common.loading')"
        data-testid="affiliate-skeleton"
      >
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div v-for="i in 4" :key="i" class="h-28 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
        </div>
        <div class="h-48 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
        <div class="h-56 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
      </div>

      <template v-else-if="detail">
        <UAlert
          v-if="affiliateDisabled"
          color="warning"
          variant="subtle"
          icon="i-lucide-pause-circle"
          :title="t('affiliate.disabledNoticeTitle')"
          :description="t('affiliate.disabledNoticeDescription')"
          data-testid="affiliate-disabled-banner"
        />
        <UAlert
          v-else-if="Number(detail.effective_rebate_rate_percent ?? 0) <= 0"
          color="neutral"
          variant="subtle"
          icon="i-lucide-info"
          :title="t('affiliate.zeroRateNoticeTitle')"
          :description="t('affiliate.zeroRateNoticeDescription')"
          data-testid="affiliate-zero-rate-banner"
        />
        <div class="signal-affiliate-metrics affiliate-metrics grid rounded-lg sm:grid-cols-2 lg:grid-cols-4">
          <div class="surface-card p-5">
            <p class="flex items-center gap-1.5 text-sm text-muted">
              <UIcon name="i-lucide-circle-dollar-sign" class="size-4 text-primary" />
              {{ t('affiliate.stats.rebateRate') }}
            </p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-primary">
              {{ formattedRebateRate }}<span class="ml-0.5 text-base font-medium">%</span>
            </p>
            <p class="mt-1 text-xs text-dimmed">
              {{ t('affiliate.stats.rebateRateHint') }}
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.invitedUsers') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-highlighted">
              {{ formatCount(detail.aff_count) }}
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.availableQuota') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-success">
              {{ formatCurrency(detail.aff_quota) }}
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.totalQuota') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-highlighted">
              {{ formatCurrency(detail.aff_history_quota) }}
            </p>
            <p v-if="detail.aff_frozen_quota > 0" class="mt-1 text-xs tabular-nums text-warning">
              {{ t('affiliate.stats.frozenQuota') }}: {{ formatCurrency(detail.aff_frozen_quota) }}
            </p>
          </div>
        </div>

        <section class="affiliate-section rounded-lg">

          <div class="grid gap-4 md:grid-cols-2">
            <div class="flex min-w-0 flex-col gap-2">
              <div class="flex min-h-5 items-center justify-between gap-2">
                <p class="text-sm font-medium text-default">{{ t('affiliate.yourCode') }}</p>
              </div>
              <div class="mt-auto flex flex-col items-stretch gap-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-row sm:items-center">
                <code class="min-w-0 wrap-anywhere text-sm font-semibold text-highlighted sm:flex-1 sm:truncate">{{ detail.aff_code }}</code>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-lucide-copy"
                  class="min-h-11 w-full justify-center sm:min-h-0 sm:w-auto sm:shrink-0"
                  @click="copyCode"
                >
                  {{ t('affiliate.copyCode') }}
                </UButton>
              </div>
            </div>

            <div class="flex min-w-0 flex-col gap-2">
              <div class="flex min-h-5 flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
                <p class="text-sm font-medium text-default">{{ t('affiliate.inviteLink') }}</p>
                <p class="text-xs tabular-nums text-muted">
                  {{ t('affiliate.customCodes.stats', { count: detail.aff_code_invite_count ?? 0, amount: formatCurrency(detail.aff_code_rebate_amount ?? 0) }) }}
                </p>
              </div>
              <div class="mt-auto flex flex-col items-stretch gap-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-row sm:items-center">
                <code class="min-w-0 wrap-anywhere text-sm text-default sm:flex-1 sm:truncate">{{ inviteLink }}</code>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-lucide-copy"
                  class="min-h-11 w-full justify-center sm:min-h-0 sm:w-auto sm:shrink-0"
                  @click="copyInviteLink"
                >
                  {{ t('affiliate.copyLink') }}
                </UButton>
              </div>
            </div>
          </div>

          <UAlert class="mt-5" color="neutral" variant="subtle" icon="i-lucide-info" :title="t('affiliate.tips.title')">
            <template #description>
              <ul class="mt-1 space-y-1">
                <li>1. {{ t('affiliate.tips.line1') }}</li>
                <li>2. {{ t('affiliate.tips.line2', { rate: `${formattedRebateRate}%` }) }}</li>
                <li>3. {{ t('affiliate.tips.line3') }}</li>
                <li v-if="detail.aff_frozen_quota > 0">4. {{ t('affiliate.tips.line4') }}</li>
                <li>{{ detail.aff_frozen_quota > 0 ? '5.' : '4.' }} {{ t('affiliate.tips.line5') }}</li>
              </ul>
            </template>
          </UAlert>
        </section>

        <section class="affiliate-section rounded-lg">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.customCodes.title') }}</h2>
              <p class="mt-1 text-sm text-muted">
                {{ t('affiliate.customCodes.description', { max: customCodeQuota.max }) }}
              </p>
            </div>
            <UBadge color="neutral" variant="subtle" class="shrink-0 self-start tabular-nums sm:self-auto">
              {{ t('affiliate.customCodes.quota', { used: customCodeQuota.used, max: customCodeQuota.max }) }}
            </UBadge>
          </div>

          <!-- 默认码：只读，锁死不可改 -->
          <div class="mt-4 flex flex-wrap items-center gap-x-2 gap-y-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-nowrap">
            <div class="flex min-w-0 flex-1 items-center gap-2">
              <UBadge color="neutral" variant="subtle" class="shrink-0">{{ t('affiliate.customCodes.defaultBadge') }}</UBadge>
              <code class="min-w-0 flex-1 wrap-anywhere text-sm font-semibold text-highlighted">{{ detail.aff_code }}</code>
            </div>
            <div class="flex w-full items-center justify-between gap-2 sm:w-auto sm:justify-end">
              <span class="text-xs tabular-nums text-muted">
                {{ t('affiliate.customCodes.stats', { count: detail.aff_code_invite_count ?? 0, amount: formatCurrency(detail.aff_code_rebate_amount ?? 0) }) }}
              </span>
              <UButton
                color="neutral"
                variant="outline"
                size="sm"
                square
                icon="i-lucide-copy"
                class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                :disabled="copyingId === 'default'"
                :aria-label="t('affiliate.customCodes.copy')"
                @click="copyAny(detail.aff_code, 'default')"
              />
            </div>
          </div>

          <div v-if="customCodes.length === 0" class="mt-3 rounded-xl border border-dashed border-accented p-5 text-center text-sm text-muted">
            {{ t('affiliate.customCodes.empty') }}
          </div>
          <ul v-else class="mt-3 space-y-2">
            <li
              v-for="item in customCodes"
              :key="item.code"
              class="flex flex-wrap items-center gap-x-2 gap-y-2 rounded-xl border border-default px-3 py-2 sm:flex-nowrap"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <UBadge color="neutral" variant="subtle" class="shrink-0">{{ item.created_by_admin ? t('affiliate.customCodes.adminBadge') : t('affiliate.customCodes.customBadge') }}</UBadge>
                <code class="min-w-0 flex-1 wrap-anywhere text-sm font-semibold text-highlighted">{{ item.code }}</code>
              </div>
              <div class="flex w-full flex-wrap items-center justify-between gap-2 sm:w-auto sm:flex-nowrap sm:justify-end">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="text-xs tabular-nums text-muted">
                    {{ t('affiliate.customCodes.stats', { count: item.invite_count ?? 0, amount: formatCurrency(item.rebate_amount ?? 0) }) }}
                  </span>
                  <UBadge v-if="item.retired" color="neutral" variant="subtle" class="shrink-0">{{ t('affiliate.customCodes.retiredBadge') }}</UBadge>
                </div>
                <div class="flex items-center gap-2">
                  <UButton
                    color="neutral"
                    variant="outline"
                    size="sm"
                    square
                    icon="i-lucide-copy"
                    class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                    :disabled="copyingId === item.code"
                    :aria-label="t('affiliate.customCodes.copy')"
                    @click="copyAny(item.code, item.code)"
                  />
                  <UButton
                    v-if="!item.retired"
                    color="error"
                    variant="outline"
                    size="sm"
                    square
                    icon="i-lucide-trash-2"
                    class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                    :loading="deletingId === item.id"
                    :disabled="deletingId === item.id"
                    :aria-label="t('affiliate.customCodes.remove')"
                    @click="removeCode(item)"
                  />
                </div>
              </div>
            </li>
          </ul>

          <div v-if="customCodeQuota.limit > 0 && !affiliateDisabled" class="mt-4 flex flex-col gap-2 sm:flex-row sm:items-center">
            <UInput
              v-model="newCode"
              type="text"
              maxlength="32"
              class="flex-1"
              :placeholder="t('affiliate.customCodes.addPlaceholder')"
              @keyup.enter="addCode"
            />
            <UButton
              icon="i-lucide-plus"
              class="min-h-11 shrink-0 justify-center sm:min-h-0"
              :loading="adding"
              :disabled="adding || !newCode.trim()"
              @click="addCode"
            >
              {{ adding ? t('affiliate.customCodes.adding') : t('affiliate.customCodes.addButton') }}
            </UButton>
          </div>
        </section>

        <section class="affiliate-section rounded-lg">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.transfer.title') }}</h2>
              <p class="mt-1 text-sm text-muted">{{ t('affiliate.transfer.description') }}</p>
            </div>
            <UButton
              icon="i-lucide-circle-dollar-sign"
              class="min-h-11 shrink-0 justify-center sm:min-h-0"
              :loading="transferring"
              :disabled="transferring || detail.aff_quota <= 0"
              @click="transferQuota"
            >
              {{ transferring ? t('affiliate.transfer.transferring') : t('affiliate.transfer.button') }}
            </UButton>
          </div>
          <p v-if="detail.aff_quota <= 0" class="mt-3 text-sm text-warning">
            {{ t('affiliate.transfer.empty') }}
          </p>
        </section>

        <section class="affiliate-section rounded-lg">
          <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.invitees.title') }}</h2>
          <div v-if="detail.invitees.length === 0" class="mt-4 rounded-xl border border-dashed border-accented p-6 text-center text-sm text-muted">
            {{ t('affiliate.invitees.empty') }}
          </div>
          <div v-else class="mt-4">
            <DataTable
              :columns="inviteeColumns"
              :data="detail.invitees"
              :sticky-first-column="false"
              :sticky-actions-column="false"
              row-key="user_id"
            >
              <template #cell-email="{ value }">
                <span class="text-highlighted">{{ value || '-' }}</span>
              </template>
              <template #cell-username="{ value }">
                <span class="text-default">{{ value || '-' }}</span>
              </template>
              <template #cell-total_rebate="{ value }">
                <span class="font-medium tabular-nums text-success">{{ formatCurrency(value) }}</span>
              </template>
              <template #cell-created_at="{ value }">
                <span class="tabular-nums text-default">{{ formatDateTime(value) || '-' }}</span>
              </template>
            </DataTable>
          </div>
        </section>
      </template>

      <UAlert
        v-else-if="loadError"
        role="alert"
        color="error"
        variant="subtle"
        orientation="horizontal"
        icon="i-lucide-circle-alert"
        :title="t('affiliate.loadFailed')"
        data-testid="affiliate-error"
      >
        <template #actions>
          <UButton color="neutral" variant="outline" size="sm" icon="i-lucide-refresh-cw" @click="loadAffiliateDetail()">
            {{ t('common.refresh') }}
          </UButton>
        </template>
      </UAlert>
    </div>
    <ConfirmDialog
      :show="pendingDelete !== null"
      :title="t('affiliate.customCodes.remove')"
      :message="pendingDelete ? t('affiliate.customCodes.removeConfirm', { code: pendingDelete.code }) : ''"
      danger
      @confirm="confirmRemoveCode"
      @cancel="pendingDelete = null"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import DataTable from '@/components/common/DataTable.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Column } from '@/components/common/types'
import userAPI from '@/api/user'
import type { UserAffiliateCode, UserAffiliateDetail } from '@/types'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useClipboard } from '@/composables/useClipboard'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { formatCurrency, formatDateTime } from '@/utils/format'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()

const AFFILIATE_CACHE_KEY = 'user:affiliate:detail'
const cachedDetail = getViewCache<UserAffiliateDetail>(AFFILIATE_CACHE_KEY)

const loading = ref(!cachedDetail)
const loadError = ref(false)
const transferring = ref(false)
const detail = ref<UserAffiliateDetail | null>(cachedDetail ?? null)
const showSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => detail.value !== null,
})
const newCode = ref('')
const adding = ref(false)
const deletingId = ref<number | null>(null)
const copyingId = ref<string | null>(null)
const pendingDelete = ref<UserAffiliateCode | null>(null)

const inviteeColumns = computed<Column[]>(() => [
  { key: 'email', label: t('affiliate.invitees.columns.email') },
  { key: 'username', label: t('affiliate.invitees.columns.username') },
  { key: 'total_rebate', label: t('affiliate.invitees.columns.rebate') },
  { key: 'created_at', label: t('affiliate.invitees.columns.joinedAt') },
])

const customCodes = computed<UserAffiliateCode[]>(() => detail.value?.custom_codes ?? [])
const customCodeQuota = computed(() => detail.value?.custom_code_quota ?? { max: 9, used: 0, limit: 9 })
const affiliateDisabled = computed(() => {
  if (!appStore.isSubsite && authStore.isSubsiteUser) {
    return authStore.user?.tenant_profile?.affiliate_enabled !== true
  }
  if (appStore.cachedPublicSettings == null) return false
  if (typeof appStore.effectiveAffiliateEnabled === 'boolean') {
    return !appStore.effectiveAffiliateEnabled
  }
  return appStore.cachedPublicSettings?.affiliate_enabled === false
})

const inviteLink = computed(() => {
  if (!detail.value) return ''
  if (typeof window === 'undefined') return `/register?aff=${encodeURIComponent(detail.value.aff_code)}`
  return `${window.location.origin}/register?aff=${encodeURIComponent(detail.value.aff_code)}`
})

// Rebate rate is a percentage in the range [0, 100]; backend already clamps it.
// We trim trailing zeros (e.g. 20.00 → "20", 12.50 → "12.5") for a cleaner UI.
const formattedRebateRate = computed(() => {
  const v = detail.value?.effective_rebate_rate_percent ?? 0
  const rounded = Math.round(v * 100) / 100
  return Number.isInteger(rounded) ? String(rounded) : rounded.toString()
})

function formatCount(value: number): string {
  return value.toLocaleString()
}

async function loadAffiliateDetail(silent = false): Promise<void> {
  const isSilent = silent === true
  const cacheGen = getViewCacheGeneration()
  if (!isSilent) {
    loading.value = true
  }
  loadError.value = false
  try {
    const next = await userAPI.getAffiliateDetail()
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    detail.value = next
    setViewCache(AFFILIATE_CACHE_KEY, next, { generation: cacheGen })
  } catch (error) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    if (!detail.value) {
      loadError.value = true
    }
    if (!isSilent || !detail.value) {
      appStore.showError(extractApiErrorMessage(error, t('affiliate.loadFailed')))
    }
  } finally {
    if (!isSilent) {
      loading.value = false
    }
  }
}

async function copyCode(): Promise<void> {
  if (!detail.value?.aff_code) return
  await copyToClipboard(detail.value.aff_code, t('affiliate.codeCopied'))
}

async function copyInviteLink(): Promise<void> {
  if (!inviteLink.value) return
  await copyToClipboard(inviteLink.value, t('affiliate.linkCopied'))
}

async function copyAny(code: string, key: string): Promise<void> {
  copyingId.value = key
  try {
    await copyToClipboard(code, t('affiliate.customCodes.copied'))
  } finally {
    copyingId.value = null
  }
}

async function addCode(): Promise<void> {
  const code = newCode.value.trim().toUpperCase()
  if (!code || adding.value) return
  if (!/^[A-Z0-9_-]{4,32}$/.test(code)) {
    appStore.showError(t('affiliate.customCodes.invalidFormat'))
    return
  }
  adding.value = true
  try {
    await userAPI.createUserAffiliateCode(code)
    invalidateViewCache('user:affiliate')
    newCode.value = ''
    appStore.showSuccess(t('affiliate.customCodes.createSuccess'))
    await loadAffiliateDetail(true)
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.customCodes.createFailed')))
  } finally {
    adding.value = false
  }
}

function removeCode(item: UserAffiliateCode): void {
  pendingDelete.value = item
}

async function confirmRemoveCode(): Promise<void> {
  const item = pendingDelete.value
  if (!item || deletingId.value !== null) return
  deletingId.value = item.id
  try {
    await userAPI.deleteUserAffiliateCode(item.id)
    invalidateViewCache('user:affiliate')
    pendingDelete.value = null
    appStore.showSuccess(t('affiliate.customCodes.deleteSuccess'))
    await loadAffiliateDetail(true)
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.customCodes.deleteFailed')))
  } finally {
    deletingId.value = null
  }
}

async function transferQuota(): Promise<void> {
  if (!detail.value || detail.value.aff_quota <= 0 || transferring.value) return
  transferring.value = true
  try {
    const resp = await userAPI.transferAffiliateQuota()
    invalidateViewCache('user:affiliate')
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')
    appStore.showSuccess(t('affiliate.transfer.success', { amount: formatCurrency(resp.transferred_quota) }))
    await Promise.all([
      loadAffiliateDetail(true),
      authStore.refreshUser({ force: true }).catch(() => undefined),
    ])
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.transferFailed')))
  } finally {
    transferring.value = false
  }
}

onMounted(() => {
  void loadAffiliateDetail(Boolean(cachedDetail))
})
</script>

<style scoped>
/* Sections as cards; the four figures as one joined strip. */
.affiliate-section { padding: 20px; border-radius: 16px; background: var(--ui-bg); box-shadow: var(--app-shadow-card); }
.affiliate-metrics { overflow: hidden; border-radius: 16px; box-shadow: var(--app-shadow-card); }
.console-signal .affiliate-metrics.signal-affiliate-metrics { border-block: 0; }
.console-signal .affiliate-metrics > .card { box-shadow: none; }
@media (min-width: 640px) { .affiliate-section { padding: 24px; } }
</style>

<template>
  <div class="overflow-hidden rounded-2xl bg-default shadow-xs ring ring-default dark:shadow-none">
    <!-- Header -->
    <div class="flex flex-col gap-3 border-b border-default px-5 py-4 sm:flex-row sm:items-center sm:justify-between sm:px-6">
      <div class="min-w-0">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('profile.balanceNotify.title') }}
          </h2>
          <HelpTooltip
            trigger="auto"
            side="bottom"
            width-class="w-72"
            :content="t('profile.balanceNotify.description', { minutes: effectiveCooldownMinutes })"
            :aria-label="t('profile.balanceNotify.title')"
          />
          <span
            class="inline-flex items-center gap-1 rounded-full bg-primary-500/10 px-2.5 py-0.5 text-[11px] font-medium text-primary-700 ring-1 ring-inset ring-primary-500/20 dark:text-primary-300 dark:ring-primary-400/25"
            data-test="balance-notify-antispam-badge"
          >
            <span class="h-1.5 w-1.5 rounded-full bg-primary-500" />
            {{ t('profile.balanceNotify.antiSpamBadge', { minutes: effectiveCooldownMinutes }) }}
          </span>
        </div>
      </div>
      <div class="flex shrink-0 items-center gap-3">
        <label for="balance-notify-enabled" class="text-sm font-medium text-default">
          {{ t('profile.balanceNotify.enabled') }}
        </label>
        <USwitch
          id="balance-notify-enabled"
          v-model="notifyEnabled"
          size="xl"
          :disabled="togglingEnabled"
          data-test="balance-notify-enabled"
          @update:model-value="handleToggle"
        />
      </div>
    </div>

    <div class="space-y-6 p-5 sm:p-6">
      <!-- Live telemetry & exhaustion countdown dashboard (always visible while enabled) -->
      <template v-if="notifyEnabled">
        <section
          class="overflow-hidden rounded-xl border transition-colors"
          :class="statusSurfaceClass"
          data-test="balance-notify-telemetry"
        >
          <!-- Critical / below threshold / exhausted banner -->
          <div
            v-if="showUrgentBanner"
            class="flex flex-col gap-3 border-b px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
            :class="urgentBannerClass"
            data-test="balance-notify-urgent-banner"
          >
            <div class="flex items-start gap-2.5 text-sm">
              <span
                class="mt-1.5 h-2 w-2 shrink-0 rounded-full motion-safe:animate-pulse"
                :class="urgentDotClass"
              />
              <span class="leading-relaxed">{{ urgentBannerText }}</span>
            </div>
            <a
              href="/purchase"
              class="inline-flex shrink-0 items-center justify-center rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors"
              :class="urgentCtaClass"
              data-test="balance-notify-recharge-cta"
              @click.prevent="goToRecharge"
            >
              {{ t('profile.balanceNotify.goRecharge') }}
            </a>
          </div>

          <!-- KPI row -->
          <div class="grid grid-cols-1 gap-4 p-4 sm:grid-cols-3 sm:gap-5">
            <!-- Current Balance -->
            <div class="min-w-0">
              <p class="text-xs font-medium text-muted">
                {{ t('profile.balanceNotify.currentBalance') }}
              </p>
              <p class="mt-1 break-words text-2xl font-semibold tracking-tight text-highlighted tabular-nums">
                ${{ formatUSD(displayBalance) }}
              </p>
              <div class="mt-1.5 flex items-center gap-1.5 text-[11px] font-medium" :class="statusPillTextClass">
                <span class="h-1.5 w-1.5 rounded-full" :class="statusDotClass" />
                <span>{{ statusLabel }}</span>
              </div>
            </div>

            <!-- Burn Rate -->
            <div class="min-w-0 sm:border-l sm:border-default/70 sm:pl-5">
              <p class="text-xs font-medium text-muted">
                {{ t('profile.balanceNotify.burnRate') }}
              </p>
              <p class="mt-1 break-words text-2xl font-semibold tracking-tight text-highlighted tabular-nums">
                {{ statusData ? t('profile.balanceNotify.burnRateValue', { rate: formatUSD(statusData.burn_rate_per_hour) }) : '—' }}
              </p>
              <p class="mt-1.5 text-[11px] text-dimmed tabular-nums">
                <template v-if="statusData">
                  {{ t('profile.balanceNotify.spendSummary', { s10: formatUSD(statusData.spend_10m), s60: formatUSD(statusData.spend_60m) }) }}
                </template>
                <template v-else-if="statusLoading">
                  {{ t('profile.balanceNotify.statusLoading') }}
                </template>
                <template v-else>
                  —
                </template>
              </p>
            </div>

            <!-- ETA Countdown -->
            <div class="min-w-0 sm:border-l sm:border-default/70 sm:pl-5">
              <p class="text-xs font-medium text-muted">
                {{ t('profile.balanceNotify.etaLabel') }}
              </p>
              <p
                class="mt-1 break-words text-2xl font-semibold tracking-tight tabular-nums"
                :class="etaValueClass"
                data-test="balance-notify-eta"
              >
                {{ etaDisplayText }}
              </p>
              <p class="mt-1.5 text-[11px] tabular-nums" :class="cooldownRemainingSec > 0 ? 'text-amber-600 dark:text-amber-400' : 'text-dimmed'">
                <template v-if="cooldownRemainingSec > 0">
                  {{ t('profile.balanceNotify.cooldownActive', { time: formatCountdown(cooldownRemainingSec) }) }}
                </template>
                <template v-else>
                  {{ t('profile.balanceNotify.cooldownReady') }}
                </template>
              </p>
            </div>
          </div>

          <!-- Load error note (non-blocking) -->
          <div
            v-if="statusError"
            class="flex items-center justify-between gap-2 border-t border-default/70 bg-elevated/50 px-4 py-2 text-xs text-muted"
          >
            <span>{{ t('profile.balanceNotify.statusLoadFailed') }}</span>
            <UButton
              type="button"
              size="xs"
              variant="link"
              class="p-0 shrink-0"
              :disabled="statusLoading"
              @click="() => fetchStatus()"
            >
              {{ t('profile.balanceNotify.retry') }}
            </UButton>
          </div>

          <!-- 5-tier continuous-curvature progress track -->
          <div class="border-t border-default/70 px-4 py-3.5">
            <div class="mb-2.5 flex flex-wrap items-center justify-between gap-2">
              <div class="inline-flex items-center gap-1">
                <span class="text-xs font-semibold text-default">{{ t('profile.balanceNotify.tiersTitle') }}</span>
                <HelpTooltip
                  v-if="effectiveRunwayEnabled"
                  trigger="auto"
                  side="bottom"
                  :content="t('profile.balanceNotify.tiersSubtitle')"
                  :aria-label="t('profile.balanceNotify.tiersTitle')"
                />
              </div>
              <span v-if="!effectiveRunwayEnabled" class="text-[11px] text-dimmed">
                {{ t('profile.balanceNotify.runwayDisabled') }}
              </span>
            </div>
            <div
              class="grid grid-cols-5 gap-2"
              :class="effectiveRunwayEnabled ? '' : 'opacity-50'"
              data-test="balance-notify-tiers"
            >
              <div
                v-for="tier in tierViews"
                :key="tier.tier_minutes"
                class="flex min-w-0 flex-col items-center gap-1 rounded-xl border px-1.5 py-2 text-center transition-colors"
                :class="tierCardClass(tier)"
              >
                <div class="flex items-center gap-1">
                  <span class="h-1.5 w-1.5 shrink-0 rounded-full" :class="tierDotClass(tier)" />
                  <span class="text-xs font-semibold tabular-nums">
                    {{ t('profile.balanceNotify.tierLabel', { minutes: tier.tier_minutes }) }}
                  </span>
                </div>
                <span class="truncate text-[10px] leading-tight">
                  {{ tierStatusLabel(tier.status) }}
                </span>
              </div>
            </div>
          </div>
        </section>

        <!-- Threshold mode & value editor -->
        <div class="rounded-xl border border-default bg-elevated/30 p-4">
          <div class="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
            <div class="flex items-center gap-1">
              <label class="text-sm font-medium text-default">
                {{ t('profile.balanceNotify.threshold') }}
              </label>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('profile.balanceNotify.thresholdHint')"
                :aria-label="t('profile.balanceNotify.threshold')"
              />
            </div>
            <!-- Segmented fixed / percentage switcher (no native select) -->
            <div
              class="inline-flex shrink-0 gap-1 rounded-xl bg-muted p-0.5 ring-1 ring-inset ring-default"
              role="group"
              data-test="balance-notify-threshold-mode"
            >
              <UButton
                type="button"
                size="xs"
                :color="thresholdType === 'fixed' ? 'primary' : 'neutral'"
                :variant="thresholdType === 'fixed' ? 'solid' : 'ghost'"
                class="rounded-[10px] px-3 py-1.5"
                data-test="balance-notify-mode-fixed"
                @click="setThresholdType('fixed')"
              >
                {{ t('profile.balanceNotify.modeFixed') }}
              </UButton>
              <UButton
                type="button"
                size="xs"
                :color="thresholdType === 'percentage' ? 'primary' : 'neutral'"
                :variant="thresholdType === 'percentage' ? 'solid' : 'ghost'"
                class="rounded-[10px] px-3 py-1.5"
                data-test="balance-notify-mode-percentage"
                @click="setThresholdType('percentage')"
              >
                {{ t('profile.balanceNotify.modePercentage') }}
              </UButton>
            </div>
          </div>

          <div class="mt-3 flex flex-wrap items-center gap-2 sm:flex-nowrap">
            <div class="relative min-w-0 flex-1">
              <span class="pointer-events-none absolute left-3 top-1/2 z-10 -translate-y-1/2 text-sm text-dimmed">
                {{ thresholdType === 'percentage' ? '%' : '$' }}
              </span>
              <UInput
                v-model="thresholdInput"
                type="number"
                min="0"
                :max="thresholdType === 'percentage' ? 100 : undefined"
                step="0.01"
                class="w-full tabular-nums"
                :ui="{ base: 'ps-7' }"
                :placeholder="thresholdPlaceholder"
                data-test="balance-notify-threshold-input"
                @update:model-value="onThresholdInputChange"
              />
            </div>
            <UButton
              type="button"
              size="sm"
              class="shrink-0 whitespace-nowrap"
              :disabled="savingThreshold"
              :loading="savingThreshold"
              data-test="balance-notify-save-threshold"
              @click="handleThresholdUpdate"
            >
              {{ savingThreshold ? t('common.saving') : t('common.save') }}
            </UButton>
          </div>
          <p v-if="thresholdValidationError" class="mt-1.5 text-xs text-red-600 dark:text-red-400">
            {{ thresholdValidationError }}
          </p>
          <p v-else-if="effectiveThresholdPreviewText" class="mt-1.5 text-xs text-primary-600 dark:text-primary-400 tabular-nums">
            {{ effectiveThresholdPreviewText }}
          </p>
        </div>

        <!-- Connected channels readiness strip -->
        <div class="space-y-2.5" data-test="balance-notify-channels">
          <div class="flex items-center justify-between">
            <span class="text-sm font-medium text-default">{{ t('profile.balanceNotify.channelsTitle') }}</span>
          </div>
          <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <a
              v-for="ch in channelPills"
              :key="ch.key"
              :href="ch.href"
              class="flex min-w-0 items-center justify-between gap-2 rounded-xl border border-default bg-default px-3 py-2 text-xs transition-colors hover:border-primary-500/40"
            >
              <span class="flex min-w-0 items-center gap-1.5 font-medium text-default">
                <span class="h-2 w-2 shrink-0 rounded-full" :class="ch.dotClass" />
                <span class="truncate">{{ ch.label }}</span>
              </span>
              <span class="shrink-0 text-[11px]" :class="ch.textClass">{{ ch.statusText }}</span>
            </a>
          </div>
        </div>

        <!-- Email list with toggles -->
        <div id="profile-balance-emails">
          <div class="mb-2 flex items-center gap-1">
            <label class="input-label mb-0">{{ t('profile.balanceNotify.extraEmails') }}</label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('profile.balanceNotify.extraEmailsHint')"
              :aria-label="t('profile.balanceNotify.extraEmails')"
            />
          </div>

          <!-- Saved email entries -->
          <div v-if="emailEntries.length > 0" class="mb-3 space-y-2">
            <div
              v-for="(entry, idx) in emailEntries"
              :key="`${entry.primary ? 'primary' : entry.email}-${idx}`"
              class="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-muted px-3 py-2"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <USwitch
                  :model-value="!entry.disabled"
                  size="md"
                  class="shrink-0"
                  :disabled="togglingEmails[entry.email] === true"
                  :aria-label="`${t('profile.balanceNotify.enabled')} ${entry.email}`"
                  @update:model-value="handleEmailToggle(entry, $event)"
                />
                <span class="truncate text-sm text-default">{{ entry.email }}</span>
                <span v-if="entry.primary" class="shrink-0 text-xs text-primary-600 dark:text-primary-400">{{ t('profile.balanceNotify.primaryEmail') }}</span>
              </div>
              <div class="flex shrink-0 items-center gap-2">
                <template v-if="!entry.verified">
                  <!-- Inline verify flow for saved unverified emails -->
                  <template v-if="verifyingEmail === entry.email">
                    <UInput
                      v-model="verifyCode"
                      type="text"
                      maxlength="6"
                      class="w-24"
                      :placeholder="t('profile.balanceNotify.codePlaceholder')"
                    />
                    <UButton variant="link" size="xs" class="p-0" :disabled="!verifyCode || verifyCode.length !== 6 || verifyingSaved" @click="verifySavedEmail(entry.email)">
                      {{ t('profile.balanceNotify.verify') }}
                    </UButton>
                    <span v-if="verifyCountdown > 0" class="text-xs tabular-nums text-dimmed">{{ verifyCountdown }}s</span>
                    <UButton v-else variant="link" size="xs" color="neutral" class="p-0" :disabled="sendingSavedCode" @click="sendCodeForSaved(entry.email)">
                      {{ t('profile.balanceNotify.resend') }}
                    </UButton>
                    <UButton variant="link" size="xs" color="neutral" class="p-0" @click="verifyingEmail = ''">
                      {{ t('common.cancel') }}
                    </UButton>
                  </template>
                  <template v-else>
                    <UButton variant="link" size="xs" class="p-0" :disabled="sendingSavedCode" @click="sendCodeForSaved(entry.email)">
                      {{ t('profile.balanceNotify.verify') }}
                    </UButton>
                    <span class="text-xs text-yellow-600 dark:text-yellow-400">{{ t('profile.balanceNotify.unverified') }}</span>
                  </template>
                </template>
                <span v-else class="text-xs text-green-600 dark:text-green-400">{{ t('profile.balanceNotify.verified') }}</span>
                <UButton
                  v-if="!entry.primary"
                  variant="link"
                  size="xs"
                  color="error"
                  class="p-0"
                  :disabled="removingEmails[entry.email] === true"
                  :loading="removingEmails[entry.email] === true"
                  @click="handleRemoveEmail(entry.email)"
                >
                  {{ t('profile.balanceNotify.removeEmail') }}
                </UButton>
              </div>
            </div>
          </div>

          <!-- Pending (unverified) emails in verification flow -->
          <div v-if="pendingEmails.length > 0" class="mb-3 space-y-2">
            <div
              v-for="(pe, idx) in pendingEmails"
              :key="pe.email"
              class="flex flex-wrap items-center gap-2 rounded-xl border border-yellow-200 bg-yellow-50 px-3 py-2 dark:border-yellow-800 dark:bg-yellow-900/10"
            >
              <span class="min-w-0 flex-1 truncate text-sm text-default">{{ pe.email }}</span>
              <div v-if="!pe.codeSent" class="flex items-center gap-1">
                <UButton variant="link" size="xs" class="p-0" :disabled="pe.sending" @click="sendCodeFor(idx)">
                  {{ t('profile.balanceNotify.sendCode') }}
                </UButton>
                <UButton variant="link" size="xs" color="error" class="ml-1 p-0" @click="pendingEmails.splice(idx, 1)">
                  {{ t('profile.balanceNotify.removeEmail') }}
                </UButton>
              </div>
              <div v-else class="flex items-center gap-1">
                <UInput
                  v-model="pe.code"
                  type="text"
                  maxlength="6"
                  class="w-24"
                  :placeholder="t('profile.balanceNotify.codePlaceholder')"
                />
                <UButton variant="link" size="xs" class="p-0" :disabled="!pe.code || pe.code.length !== 6 || pe.verifying" @click="verifyPending(idx)">
                  {{ t('profile.balanceNotify.verify') }}
                </UButton>
                <span v-if="pe.countdown > 0" class="text-xs tabular-nums text-dimmed">{{ pe.countdown }}s</span>
                <UButton v-else variant="link" size="xs" color="neutral" class="p-0" :disabled="pe.sending" @click="sendCodeFor(idx)">
                  {{ t('profile.balanceNotify.resend') }}
                </UButton>
              </div>
            </div>
          </div>

          <!-- Add new email input (hidden when at limit) -->
          <div v-if="canAddMore" class="flex gap-2">
            <UInput
              v-model="newEmail"
              type="email"
              class="flex-1"
              :placeholder="t('profile.balanceNotify.emailPlaceholder')"
              @keyup.enter="addPendingEmail"
            />
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              class="whitespace-nowrap"
              :disabled="!newEmail"
              data-test="balance-notify-add-email"
              @click="addPendingEmail"
            >
              {{ t('common.add') }}
            </UButton>
          </div>
          <p v-else class="text-xs text-dimmed">
            {{ t('profile.balanceNotify.maxEmailsReached') }}
          </p>
        </div>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted, getCurrentInstance } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { userAPI } from '@/api'
import { extractApiErrorMessage } from '@/utils/apiError'
import type {
  BalanceNotifyChannelReady,
  BalanceNotifyStatus,
  BalanceNotifyTierView,
  NotifyEmailEntry,
} from '@/types'

const maxExtraEmails = 3
const emailFormatRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

interface PendingEmail {
  email: string
  codeSent: boolean
  code: string
  sending: boolean
  verifying: boolean
  countdown: number
  timer: ReturnType<typeof setInterval> | null
}

const props = withDefaults(defineProps<{
  enabled: boolean
  threshold: number | null
  thresholdType?: 'fixed' | 'percentage'
  totalRecharged?: number
  balance?: number
  extraEmails: NotifyEmailEntry[]
  systemDefaultThreshold: number
  cooldownMinutes?: number
  runwayEnabled?: boolean
  runwayTiers?: string
  userEmail: string
}>(), {
  thresholdType: 'fixed',
  totalRecharged: 0,
  balance: 0,
  cooldownMinutes: 30,
  runwayEnabled: true,
  runwayTiers: '60,30,20,10,5',
})

const { t } = useI18n()
const authStore = useAuthStore()
const appStore = useAppStore()
const instance = getCurrentInstance()

const notifyEnabled = ref(props.enabled)
const thresholdType = ref<'fixed' | 'percentage'>(props.thresholdType === 'percentage' ? 'percentage' : 'fixed')
const thresholdInput = ref<string | number>(props.threshold !== null && props.threshold > 0 ? String(props.threshold) : '')
const thresholdDirty = ref(false)
const thresholdValidationError = ref('')
const emailEntries = ref<NotifyEmailEntry[]>([...props.extraEmails])
const pendingEmails = ref<PendingEmail[]>([])
const newEmail = ref('')

const togglingEnabled = ref(false)
const savingThreshold = ref(false)
const togglingEmails = ref<Record<string, boolean>>({})
const removingEmails = ref<Record<string, boolean>>({})

// Live telemetry state
const statusData = ref<BalanceNotifyStatus | null>(null)
const statusLoading = ref(false)
const statusError = ref(false)
const cooldownRemainingSec = ref(0)
let cooldownTimer: ReturnType<typeof setInterval> | null = null
let disposed = false

// State for verifying saved unverified emails
const verifyingEmail = ref('')
const verifyCode = ref('')
const verifyingSaved = ref(false)
const sendingSavedCode = ref(false)
const verifyCountdown = ref(0)
let verifyTimer: ReturnType<typeof setInterval> | null = null

const parsedFallbackTiers = computed<number[]>(() => {
  const nums = (props.runwayTiers || '60,30,20,10,5')
    .split(',')
    .map(part => Number.parseInt(part.trim(), 10))
    .filter(n => Number.isInteger(n) && n >= 1 && n <= 1440)
  const unique = Array.from(new Set(nums)).sort((a, b) => b - a)
  return unique.length > 0 ? unique : [60, 30, 20, 10, 5]
})

const effectiveCooldownMinutes = computed(() =>
  Math.max(30, statusData.value?.cooldown_minutes ?? props.cooldownMinutes ?? 30),
)

const effectiveRunwayEnabled = computed(() =>
  statusData.value ? statusData.value.runway_enabled : props.runwayEnabled !== false,
)

const displayBalance = computed(() =>
  statusData.value ? statusData.value.balance : props.balance,
)

const displayTotalRecharged = computed(() =>
  statusData.value ? statusData.value.total_recharged : props.totalRecharged,
)

const effectiveStatus = computed(() => statusData.value?.status ?? 'idle')

const tierViews = computed<BalanceNotifyTierView[]>(() => {
  if (statusData.value?.active_tiers && statusData.value.active_tiers.length > 0) {
    return statusData.value.active_tiers
  }
  return parsedFallbackTiers.value.map(tier => ({
    tier_minutes: tier,
    status: 'pending' as const,
  }))
})

const thresholdPlaceholder = computed(() => {
  if (thresholdType.value === 'percentage') {
    return t('profile.balanceNotify.percentPlaceholder')
  }
  return props.systemDefaultThreshold > 0
    ? `${t('profile.balanceNotify.systemDefault')} $${props.systemDefaultThreshold}`
    : t('profile.balanceNotify.thresholdPlaceholder')
})

const effectiveThresholdPreviewText = computed(() => {
  const raw = String(thresholdInput.value ?? '').trim()
  const parsed = raw === '' ? 0 : Number(raw)
  if (!Number.isFinite(parsed) || parsed < 0) return ''
  const effectiveInput = parsed > 0 ? parsed : props.systemDefaultThreshold
  if (effectiveInput <= 0) return ''
  if (thresholdType.value === 'percentage') {
    if (displayTotalRecharged.value <= 0) {
      return t('profile.balanceNotify.percentageNoRechargeHint')
    }
    const dollars = (displayTotalRecharged.value * effectiveInput) / 100
    return t('profile.balanceNotify.effectivePreview', { amount: `$${formatUSD(dollars)}` })
  }
  return t('profile.balanceNotify.effectivePreview', { amount: `$${formatUSD(effectiveInput)}` })
})

const statusSurfaceClass = computed(() => {
  switch (effectiveStatus.value) {
    case 'critical':
    case 'exhausted':
      return 'border-red-500/35 bg-red-500/[0.04] dark:border-red-400/35 dark:bg-red-500/[0.07]'
    case 'below_threshold':
      return 'border-amber-500/35 bg-amber-500/[0.04] dark:border-amber-400/35 dark:bg-amber-500/[0.07]'
    default:
      return 'border-default bg-elevated/40'
  }
})

const showUrgentBanner = computed(() =>
  ['critical', 'below_threshold', 'exhausted'].includes(effectiveStatus.value),
)

const urgentBannerClass = computed(() => {
  if (effectiveStatus.value === 'below_threshold') {
    return 'border-amber-500/25 bg-amber-500/10 text-amber-800 dark:text-amber-200'
  }
  return 'border-red-500/25 bg-red-500/10 text-red-800 dark:text-red-200'
})

const urgentDotClass = computed(() =>
  effectiveStatus.value === 'below_threshold' ? 'bg-amber-500' : 'bg-red-500',
)

const urgentCtaClass = computed(() =>
  effectiveStatus.value === 'below_threshold'
    ? 'bg-amber-600 text-white hover:bg-amber-700'
    : 'bg-red-600 text-white hover:bg-red-700',
)

const urgentBannerText = computed(() => {
  if (effectiveStatus.value === 'exhausted') {
    return t('profile.balanceNotify.exhaustedBanner')
  }
  if (effectiveStatus.value === 'critical') {
    return t('profile.balanceNotify.criticalBanner')
  }
  return t('profile.balanceNotify.belowThresholdBanner', { minutes: effectiveCooldownMinutes.value })
})

const statusLabel = computed(() => {
  const map: Record<string, string> = {
    idle: t('profile.balanceNotify.statusIdle'),
    warming_up: t('profile.balanceNotify.statusWarmingUp'),
    tracking: t('profile.balanceNotify.statusTracking'),
    critical: t('profile.balanceNotify.statusCritical'),
    below_threshold: t('profile.balanceNotify.statusBelowThreshold'),
    exhausted: t('profile.balanceNotify.statusExhausted'),
  }
  return map[effectiveStatus.value] || map.idle
})

const statusDotClass = computed(() => {
  switch (effectiveStatus.value) {
    case 'critical':
    case 'exhausted':
      return 'bg-red-500'
    case 'below_threshold':
      return 'bg-amber-500'
    case 'tracking':
      return 'bg-primary-500'
    case 'warming_up':
      return 'bg-sky-500'
    default:
      return 'bg-emerald-500'
  }
})

const statusPillTextClass = computed(() => {
  switch (effectiveStatus.value) {
    case 'critical':
    case 'exhausted':
      return 'text-red-700 dark:text-red-300'
    case 'below_threshold':
      return 'text-amber-700 dark:text-amber-300'
    case 'tracking':
      return 'text-primary-700 dark:text-primary-300'
    case 'warming_up':
      return 'text-sky-700 dark:text-sky-300'
    default:
      return 'text-emerald-700 dark:text-emerald-300'
  }
})

const etaDisplayText = computed(() => {
  if (!statusData.value) return statusLoading.value ? '...' : '—'
  if (statusData.value.status === 'exhausted') return t('profile.balanceNotify.etaExhausted')
  if (statusData.value.eta_minutes !== null && statusData.value.eta_minutes !== undefined && statusData.value.eta_minutes > 0) {
    const mins = Math.max(1, Math.round(statusData.value.eta_minutes))
    if (mins >= 120) {
      const hours = Math.floor(mins / 60)
      const rem = mins % 60
      return t('profile.balanceNotify.etaHoursMinutes', { hours, minutes: rem })
    }
    return t('profile.balanceNotify.etaMinutes', { minutes: mins })
  }
  if (statusData.value.status === 'warming_up') return t('profile.balanceNotify.etaWarmingUp')
  return t('profile.balanceNotify.etaIdle')
})

const etaValueClass = computed(() => {
  if (effectiveStatus.value === 'critical' || effectiveStatus.value === 'exhausted') {
    return 'text-red-600 dark:text-red-400'
  }
  if (effectiveStatus.value === 'below_threshold') {
    return 'text-amber-600 dark:text-amber-400'
  }
  return 'text-highlighted'
})

const channelPills = computed(() => {
  const emailConfigured = emailEntries.value.some(e => e.verified && !e.disabled)
  const fallbackEmail: BalanceNotifyChannelReady = {
    global_enabled: true,
    configured: emailEntries.value.some(e => e.verified),
    enabled: notifyEnabled.value && emailConfigured,
    ready: notifyEnabled.value && emailConfigured,
  }
  const ch = statusData.value?.channels
  const describe = (
    key: string,
    label: string,
    href: string,
    info?: BalanceNotifyChannelReady,
  ) => {
    const state = info ?? { global_enabled: true, configured: false, enabled: false, ready: false }
    if (!state.global_enabled) {
      return { key, label, href, dotClass: 'bg-zinc-400', textClass: 'text-dimmed', statusText: t('profile.balanceNotify.channelGlobalOff') }
    }
    if (state.ready) {
      return { key, label, href, dotClass: 'bg-emerald-500', textClass: 'text-emerald-700 dark:text-emerald-300', statusText: t('profile.balanceNotify.channelReady') }
    }
    if (state.configured && !state.enabled) {
      return { key, label, href, dotClass: 'bg-amber-500', textClass: 'text-amber-700 dark:text-amber-300', statusText: t('profile.balanceNotify.channelNotEnabled') }
    }
    return { key, label, href, dotClass: 'bg-zinc-300 dark:bg-zinc-600', textClass: 'text-dimmed', statusText: t('profile.balanceNotify.channelNotConfigured') }
  }
  return [
    describe('email', t('profile.balanceNotify.channelEmail'), '#profile-balance-emails', ch?.email ?? fallbackEmail),
    describe('bark', t('profile.balanceNotify.channelBark'), '#profile-bark', ch?.bark),
    describe('feishu', t('profile.balanceNotify.channelFeishu'), '#profile-webhooks', ch?.feishu),
    describe('wecom', t('profile.balanceNotify.channelWecom'), '#profile-webhooks', ch?.wecom),
  ]
})

const canAddMore = computed(() => {
  const extraCount = emailEntries.value.filter(entry => !entry.primary).length
  return extraCount + pendingEmails.value.length < maxExtraEmails
})

// Protect active unsaved threshold edits from being overwritten by polling/prop updates.
watch(() => props.enabled, (val) => { notifyEnabled.value = val })
watch(() => props.threshold, (val) => {
  if (thresholdDirty.value) return
  thresholdInput.value = val !== null && val > 0 ? String(val) : ''
})
watch(() => props.thresholdType, (val) => {
  if (thresholdDirty.value) return
  thresholdType.value = val === 'percentage' ? 'percentage' : 'fixed'
})
watch(() => props.extraEmails, (val) => { emailEntries.value = [...val] })

function formatUSD(v: number): string {
  if (!Number.isFinite(v)) return '0.00'
  return v.toFixed(2)
}

function formatCountdown(seconds: number): string {
  const clamped = Math.max(0, Math.floor(seconds))
  const m = Math.floor(clamped / 60)
  const s = clamped % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

function tierStatusLabel(status: string): string {
  if (status === 'sent') return t('profile.balanceNotify.tierSent')
  if (status === 'superseded') return t('profile.balanceNotify.tierSuperseded')
  return t('profile.balanceNotify.tierPending')
}

function tierCardClass(tier: BalanceNotifyTierView): string {
  if (tier.status === 'sent') {
    return tier.tier_minutes <= 10
      ? 'border-red-500/40 bg-red-500/12 text-red-700 dark:text-red-300'
      : 'border-primary-500/40 bg-primary-500/12 text-primary-700 dark:text-primary-300'
  }
  if (tier.status === 'superseded') {
    return 'border-amber-500/25 bg-amber-500/8 text-amber-700/90 dark:text-amber-300/90'
  }
  return 'border-default bg-default/70 text-muted'
}

function tierDotClass(tier: BalanceNotifyTierView): string {
  if (tier.status === 'sent') {
    return tier.tier_minutes <= 10 ? 'bg-red-500' : 'bg-primary-500'
  }
  if (tier.status === 'superseded') return 'bg-amber-500'
  return 'bg-zinc-300 dark:bg-zinc-600'
}

function startCooldownTicker(seconds: number): void {
  if (cooldownTimer) {
    clearInterval(cooldownTimer)
    cooldownTimer = null
  }
  cooldownRemainingSec.value = Math.max(0, Math.floor(seconds))
  if (cooldownRemainingSec.value <= 0) return
  cooldownTimer = setInterval(() => {
    cooldownRemainingSec.value = Math.max(0, cooldownRemainingSec.value - 1)
    if (cooldownRemainingSec.value <= 0 && cooldownTimer) {
      clearInterval(cooldownTimer)
      cooldownTimer = null
    }
  }, 1000)
}

async function fetchStatus(): Promise<void> {
  if (typeof userAPI.getBalanceNotifyStatus !== 'function') return
  const epoch = authStore.accountDataEpoch
  statusLoading.value = true
  statusError.value = false
  try {
    const res = await userAPI.getBalanceNotifyStatus()
    if (disposed || authStore.accountDataEpoch !== epoch) return
    statusData.value = res
    startCooldownTicker(res.cooldown_remaining_seconds ?? 0)
  } catch {
    if (disposed || authStore.accountDataEpoch !== epoch) return
    statusError.value = true
  } finally {
    if (!disposed) statusLoading.value = false
  }
}

function goToRecharge(): void {
  const router = instance?.appContext.config.globalProperties?.$router
  if (router && typeof router.push === 'function') {
    router.push('/purchase')
    return
  }
  window.location.assign('/purchase')
}

function setThresholdType(next: 'fixed' | 'percentage'): void {
  if (thresholdType.value === next) return
  thresholdType.value = next
  thresholdDirty.value = true
  thresholdValidationError.value = ''
}

function onThresholdInputChange(): void {
  thresholdDirty.value = true
  thresholdValidationError.value = ''
}

onMounted(() => {
  if (emailEntries.value.length === 0 && props.userEmail) {
    newEmail.value = props.userEmail
  }
  if (notifyEnabled.value) {
    void fetchStatus()
  }
})

onUnmounted(() => {
  disposed = true
  for (const pe of pendingEmails.value) {
    if (pe.timer) clearInterval(pe.timer)
  }
  if (verifyTimer) clearInterval(verifyTimer)
  if (cooldownTimer) clearInterval(cooldownTimer)
})

const handleToggle = async () => {
  if (togglingEnabled.value) return
  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  const nextVal = notifyEnabled.value
  togglingEnabled.value = true
  try {
    const updated = await userAPI.updateProfile({ balance_notify_enabled: nextVal })
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    if (nextVal) {
      void fetchStatus()
    }
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
    notifyEnabled.value = !nextVal
  } finally {
    togglingEnabled.value = false
  }
}

const handleThresholdUpdate = async () => {
  const raw = String(thresholdInput.value ?? '').trim()
  const parsed = raw === '' ? 0 : Number(raw)
  if (!Number.isFinite(parsed) || parsed < 0 || (thresholdType.value === 'percentage' && parsed > 100)) {
    thresholdValidationError.value = t('profile.balanceNotify.invalidThreshold')
    return
  }
  thresholdValidationError.value = ''

  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  savingThreshold.value = true
  try {
    const updated = await userAPI.updateProfile({
      balance_notify_threshold: parsed,
      balance_notify_threshold_type: thresholdType.value,
    })
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    thresholdDirty.value = false
    thresholdInput.value = updated.balance_notify_threshold && updated.balance_notify_threshold > 0
      ? String(updated.balance_notify_threshold)
      : ''
    appStore.showSuccess(t('common.saved'))
    void fetchStatus()
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    savingThreshold.value = false
  }
}

async function handleEmailToggle(entry: NotifyEmailEntry, nextEnabled: boolean) {
  if (togglingEmails.value[entry.email]) return
  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  const newDisabled = !nextEnabled
  togglingEmails.value = { ...togglingEmails.value, [entry.email]: true }
  try {
    const updated = await userAPI.toggleNotifyEmail(entry.email, newDisabled)
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    emailEntries.value = [...updated.balance_notify_extra_emails]
    void fetchStatus()
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    const copy = { ...togglingEmails.value }
    delete copy[entry.email]
    togglingEmails.value = copy
  }
}

function addPendingEmail() {
  const email = newEmail.value.trim()
  if (!email) return
  if (!emailFormatRegex.test(email)) {
    appStore.showError(t('profile.balanceNotify.invalidEmail'))
    return
  }
  const isDuplicate = emailEntries.value.some(e => e.email.toLowerCase() === email.toLowerCase())
    || pendingEmails.value.some(p => p.email.toLowerCase() === email.toLowerCase())
  if (isDuplicate) {
    appStore.showError(t('profile.balanceNotify.emailDuplicate'))
    return
  }
  pendingEmails.value.push({ email, codeSent: false, code: '', sending: false, verifying: false, countdown: 0, timer: null })
  newEmail.value = ''
}

async function sendCodeFor(idx: number) {
  const pe = pendingEmails.value[idx]
  if (!pe) return
  const epoch = authStore.accountDataEpoch
  pe.sending = true
  try {
    await userAPI.sendNotifyEmailCode(pe.email)
    if (disposed || authStore.accountDataEpoch !== epoch || !pendingEmails.value.includes(pe)) return
    pe.codeSent = true
    pe.countdown = 60
    if (pe.timer) {
      clearInterval(pe.timer)
      pe.timer = null
    }
    pe.timer = setInterval(() => {
      pe.countdown--
      if (pe.countdown <= 0 && pe.timer) {
        clearInterval(pe.timer)
        pe.timer = null
      }
    }, 1000)
    appStore.showSuccess(t('profile.balanceNotify.codeSent'))
  } catch (err: unknown) {
    if (disposed || authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    if (!disposed) {
      pe.sending = false
    }
  }
}

async function verifyPending(idx: number) {
  const pe = pendingEmails.value[idx]
  if (!pe || !pe.code || pe.code.length !== 6) return
  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  pe.verifying = true
  try {
    await userAPI.verifyNotifyEmail(pe.email, pe.code)
    if (pe.timer) {
      clearInterval(pe.timer)
      pe.timer = null
    }
    if (authStore.accountDataEpoch !== epoch) return
    pendingEmails.value = pendingEmails.value.filter(entry => entry !== pe)
    appStore.showSuccess(t('profile.balanceNotify.verifySuccess'))
    const updated = await userAPI.getProfile()
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    emailEntries.value = [...updated.balance_notify_extra_emails]
    void fetchStatus()
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    pe.verifying = false
  }
}

const handleRemoveEmail = async (email: string) => {
  if (removingEmails.value[email]) return
  if (emailEntries.value.some(entry => entry.primary && entry.email.toLowerCase() === email.toLowerCase())) {
    return
  }
  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  removingEmails.value = { ...removingEmails.value, [email]: true }
  try {
    await userAPI.removeNotifyEmail(email)
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showSuccess(t('profile.balanceNotify.removeSuccess'))
    const updated = await userAPI.getProfile()
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    emailEntries.value = [...updated.balance_notify_extra_emails]
    void fetchStatus()
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    const copy = { ...removingEmails.value }
    delete copy[email]
    removingEmails.value = copy
  }
}

async function sendCodeForSaved(email: string) {
  const epoch = authStore.accountDataEpoch
  sendingSavedCode.value = true
  try {
    await userAPI.sendNotifyEmailCode(email)
    if (disposed || authStore.accountDataEpoch !== epoch) return
    verifyingEmail.value = email
    verifyCode.value = ''
    verifyCountdown.value = 60
    if (verifyTimer) clearInterval(verifyTimer)
    verifyTimer = setInterval(() => {
      verifyCountdown.value--
      if (verifyCountdown.value <= 0 && verifyTimer) {
        clearInterval(verifyTimer)
        verifyTimer = null
      }
    }, 1000)
    appStore.showSuccess(t('profile.balanceNotify.codeSent'))
  } catch (err: unknown) {
    if (disposed || authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    if (!disposed) {
      sendingSavedCode.value = false
    }
  }
}

async function verifySavedEmail(email: string) {
  if (!verifyCode.value || verifyCode.value.length !== 6) return
  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  verifyingSaved.value = true
  try {
    await userAPI.verifyNotifyEmail(email, verifyCode.value)
    if (verifyTimer) { clearInterval(verifyTimer); verifyTimer = null }
    if (authStore.accountDataEpoch !== epoch) return
    verifyingEmail.value = ''
    verifyCode.value = ''
    appStore.showSuccess(t('profile.balanceNotify.verifySuccess'))
    const updated = await userAPI.getProfile()
    if (userId == null || !authStore.mergeProfileUser(updated, userId, epoch)) return
    emailEntries.value = [...updated.balance_notify_extra_emails]
    void fetchStatus()
  } catch (err: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    verifyingSaved.value = false
  }
}
</script>

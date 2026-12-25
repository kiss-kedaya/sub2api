<template>
  <div class="shared-deposit-checkout" data-testid="shared-deposit-checkout">
    <!-- Loading skeleton -->
    <div v-if="initializing" class="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_20rem]" role="status" aria-busy="true" data-testid="shared-checkout-skeleton">
      <div class="space-y-4 rounded-2xl border border-default bg-default p-5">
        <div class="h-5 w-44 animate-pulse rounded bg-elevated/60 motion-reduce:animate-none" />
        <div class="flex flex-wrap gap-2">
          <div v-for="i in 4" :key="i" class="h-9 w-24 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
        </div>
        <div class="h-12 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
      </div>
      <div class="space-y-3 rounded-2xl border border-default bg-default p-5">
        <div class="h-5 w-28 animate-pulse rounded bg-elevated/60 motion-reduce:animate-none" />
        <div class="h-24 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
      </div>
    </div>

    <div v-else class="grid items-start gap-5 xl:grid-cols-[minmax(0,1fr)_20rem]">
      <!-- Main column: Active Pay Card OR Create Form -->
      <div class="min-w-0 space-y-3">
        <!-- Multi-active-order switcher (L3: when max_active_orders_per_user > 1) -->
        <div
          v-if="showActiveSwitcher"
          class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3 py-2"
          data-testid="shared-active-switcher"
        >
          <div class="flex flex-wrap items-center gap-1.5">
            <UButton
              v-for="(item, idx) in activeOrders"
              :key="item.id"
              size="xs"
              :color="!creatingAdditional && activeOrder?.id === item.id ? 'primary' : 'neutral'"
              :variant="!creatingAdditional && activeOrder?.id === item.id ? 'soft' : 'ghost'"
              :data-testid="`shared-active-tab-${item.id}`"
              @click="selectActiveOrder(item)"
            >
              #{{ idx + 1 }} · {{ item.payable_amount }} {{ item.token_symbol }}
            </UButton>
          </div>
          <UButton
            v-if="canCreateAdditional"
            size="xs"
            color="primary"
            variant="outline"
            :icon="creatingAdditional ? 'i-kubai-arrow-left' : 'i-kubai-plus'"
            :data-testid="creatingAdditional ? 'shared-back-to-active' : 'shared-create-another-active'"
            @click="toggleCreateAdditional"
          >
            {{ creatingAdditional ? t('deposit.shared.backToActiveOrder') : t('deposit.shared.createAnotherActive') }}
          </UButton>
        </div>

        <SharedDepositPayCard
          v-if="showingPayCard && activeOrder"
          :order="activeOrder"
          :server-offset-ms="serverOffsetMs"
          :cancelling="cancelling"
          :grace-rechecking="graceRechecking"
          :manual-refreshing="manualRefreshing"
          @cancel="handleCancelOrder"
          @expired="handleCountdownExpired"
          @manual-refresh="manualRefreshActiveOrder"
          @new-order="startNewOrder"
        />

        <!-- Create Order Form -->
        <section v-else class="space-y-5 rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-6">
          <UAlert
            v-if="balanceDisabled"
            color="warning"
            variant="subtle"
            icon="i-kubai-snowflake"
            :title="t('deposit.shared.balanceDisabledTitle')"
            :description="t('deposit.shared.balanceDisabledNotice')"
            data-testid="shared-balance-disabled-alert"
          />
          <div v-if="!chainOptions.length" class="py-10 text-center text-sm text-muted">{{ t('deposit.noNetworks') }}</div>
          <template v-else>
            <!-- Step 01: Network selector -->
            <div class="space-y-2.5">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex items-center gap-2">
                  <span class="font-mono text-xs text-muted">01</span>
                  <h2 class="text-sm font-semibold text-highlighted">{{ t('deposit.chooseNetwork') }}</h2>
                </div>
                <UButton color="neutral" variant="outline" size="xs" icon="i-kubai-rotate-cw" @click="emit('refresh-networks')">
                  {{ t('deposit.refreshNetworkStatus') }}
                </UButton>
              </div>
              <div class="flex flex-wrap items-center gap-2" role="group" :aria-label="t('deposit.chain')">
                <button
                  v-for="item in chainOptions"
                  :key="item.chain"
                  type="button"
                  :data-testid="`shared-chain-chip-${item.chain}`"
                  :aria-pressed="selectedChain === item.chain"
                  :data-network-state="item.state"
                  :title="item.label"
                  class="inline-flex min-h-11 items-center justify-center gap-1.5 rounded-xl border px-3 text-xs whitespace-nowrap transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50 sm:min-h-9 sm:text-[13px]"
                  :class="selectedChain === item.chain ? 'border-primary bg-primary/[0.08] font-semibold text-highlighted' : 'border-default bg-default text-toned hover:border-accented hover:bg-elevated/40'"
                  @click="selectChain(item.chain)"
                >
                  <span
                    class="size-1.5 shrink-0 rounded-full"
                    :class="item.state === 'available' ? 'bg-success' : (item.state === 'slow' || item.state === 'delayed') ? 'bg-warning' : (item.state === 'paused' || item.state === 'stalled') ? 'bg-error' : 'bg-muted'"
                    aria-hidden="true"
                  />
                  <span>{{ item.shortLabel }}</span>
                  <span
                    v-if="item.chipAlert"
                    class="rounded-full px-1.5 py-0.5 text-[10px] font-semibold leading-none"
                    :class="item.chipAlert.tone === 'error' ? 'bg-error/12 text-error' : item.chipAlert.tone === 'warning' ? 'bg-warning/15 text-warning' : 'bg-muted/15 text-toned'"
                    data-testid="shared-chain-chip-alert"
                  >{{ item.chipAlert.text }}</span>
                </button>
              </div>
              <div
                v-if="selectedChainOption"
                class="flex flex-wrap items-center gap-2"
                data-testid="shared-selected-network-status"
              >
                <span class="text-xs font-semibold text-toned">{{ selectedChainOption.label }}</span>
                <UBadge :color="selectedChainOption.badge.color" variant="subtle" size="xs">{{ selectedChainOption.badge.text }}</UBadge>
              </div>
              <UAlert
                v-if="selectedChainBlocked"
                color="warning"
                variant="subtle"
                icon="i-kubai-triangle-alert"
                :description="t('deposit.networkStatusHint.' + selectedNetworkState, { network: sharedChainLabel(selectedChain) })"
              />
            </div>

            <!-- Step 02: Token pills -->
            <div class="space-y-2 border-t border-default pt-4">
              <div class="flex items-center gap-2">
                <span class="font-mono text-xs text-muted">02</span>
                <h2 class="text-sm font-semibold text-highlighted">{{ t('deposit.chooseAsset') }}</h2>
              </div>
              <div class="flex flex-wrap gap-2" role="group" :aria-label="t('deposit.chooseAsset')">
                <button
                  v-for="token in availableTokens"
                  :key="token"
                  type="button"
                  :data-testid="`shared-token-${token}`"
                  :aria-pressed="selectedToken === token"
                  class="inline-flex min-h-10 items-center justify-center rounded-xl border px-4 text-sm transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
                  :class="selectedToken === token ? 'border-primary bg-primary/[0.1] font-semibold text-primary' : 'border-default bg-default text-toned hover:border-accented'"
                  @click="selectedToken = token"
                >{{ token }}</button>
              </div>
            </div>

            <!-- Step 03: Amount input (type="text" inputmode="decimal") + presets + mobile inline credit strip -->
            <div class="space-y-3 border-t border-default pt-4">
              <div class="flex flex-wrap items-baseline justify-between gap-2">
                <div class="flex items-center gap-2">
                  <span class="font-mono text-xs text-muted">03</span>
                  <h2 class="inline-flex items-center text-sm font-semibold text-highlighted">
                    <span>{{ t('deposit.shared.amountStepTitle') }}</span>
                    <HelpTooltip trigger="auto" width-class="w-72" :content="t('deposit.shared.uniqueDecimalNotice')" :aria-label="t('deposit.shared.amountStepTitle')" />
                  </h2>
                </div>
                <span class="text-xs tabular-nums text-muted">
                  {{ t('deposit.shared.amountRangeHint', { min: sharedInfo.min_amount, max: sharedInfo.max_amount, token: selectedToken }) }}
                </span>
              </div>

              <UInput
                :model-value="amountInput"
                data-testid="shared-amount-input"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                size="lg"
                :placeholder="t('deposit.shared.amountPlaceholder', { min: sharedInfo.min_amount, max: sharedInfo.max_amount })"
                class="w-full"
                :ui="{ base: 'h-11 font-mono text-base font-semibold tabular-nums' }"
                @update:model-value="onAmountInput"
              >
                <template #trailing>
                  <span class="select-none text-xs font-semibold text-muted">{{ selectedToken }}</span>
                </template>
              </UInput>

              <div v-if="quickPresets.length" class="flex flex-wrap gap-2" data-testid="shared-amount-presets">
                <button
                  v-for="preset in quickPresets"
                  :key="preset"
                  type="button"
                  :data-testid="`shared-preset-${preset}`"
                  :aria-pressed="Number(amountInput) === preset"
                  class="inline-flex min-h-9 items-center justify-center rounded-xl border px-3 text-xs font-medium tabular-nums transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
                  :class="Number(amountInput) === preset ? 'border-primary bg-primary/10 font-semibold text-primary' : 'border-default bg-elevated/40 text-toned hover:border-accented hover:text-highlighted'"
                  @click="amountInput = String(preset)"
                >{{ preset }} {{ selectedToken }}</button>
              </div>

              <p v-if="amountValidationError" class="text-xs text-error" role="alert" data-testid="shared-amount-error">{{ amountValidationError }}</p>
              <UAlert v-if="createError" role="alert" color="error" variant="subtle" icon="i-kubai-circle-alert" :description="createError" data-testid="shared-create-error" />

              <!-- Compact inline estimated-credit bar for mobile (<1280px) right above CTA -->
              <div
                v-if="estimatedCreditText"
                class="flex items-center justify-between gap-2 rounded-xl border border-primary/25 bg-primary/[0.05] px-3.5 py-2.5 text-xs xl:hidden"
                data-testid="shared-mobile-credit-preview"
              >
                <span class="text-muted">{{ t('deposit.shared.estimatedCredit') }}</span>
                <span class="font-bold tabular-nums text-primary">≈ {{ estimatedCreditText }} {{ t('deposit.balanceUnits') }}</span>
              </div>

              <UButton
                block
                size="lg"
                icon="i-kubai-qr-code"
                class="min-h-11 justify-center font-semibold"
                data-testid="shared-create-submit"
                :loading="creating"
                :disabled="!canSubmitCreate || creating"
                @click="handleCreateOrder"
              >
                {{ creating ? t('deposit.shared.creatingOrder') : t('deposit.shared.createOrderCta', { token: selectedToken }) }}
              </UButton>
            </div>
          </template>
        </section>
      </div>

      <!-- Unified Sidebar (adapts seamlessly between active order settlement and create preview) -->
      <aside class="space-y-4 rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-5">
        <h3 class="inline-flex items-center text-sm font-semibold text-highlighted">
          <span>{{ showingPayCard && activeOrder ? t('deposit.shared.orderGuideTitle') : t('deposit.shared.previewTitle') }}</span>
          <HelpTooltip
            trigger="auto"
            width-class="w-72"
            :aria-label="showingPayCard && activeOrder ? t('deposit.shared.orderGuideTitle') : t('deposit.shared.previewTitle')"
          >
            <template v-if="showingPayCard">
              <span class="mb-1 block font-medium text-highlighted">{{ t('deposit.shared.autoCheckTitle') }}</span>
              <span class="block">{{ t('deposit.shared.autoCheckHint') }}</span>
            </template>
            <ol v-else class="space-y-1.5 text-xs">
              <li v-for="(key, idx) in GUIDE_STEP_KEYS" :key="key" class="flex gap-1.5">
                <span class="font-semibold text-primary">{{ idx + 1 }}.</span>
                <span>{{ t(key) }}</span>
              </li>
            </ol>
          </HelpTooltip>
        </h3>

        <div v-if="!showingPayCard" class="space-y-1.5 rounded-xl border border-primary/25 bg-primary/[0.05] p-3.5" data-testid="shared-credit-preview">
          <p class="text-xs text-muted">{{ t('deposit.shared.estimatedCredit') }}</p>
          <p class="text-2xl font-bold tabular-nums text-highlighted">
            {{ estimatedCreditText ? `≈ ${estimatedCreditText}` : '—' }}
            <span class="ms-1 text-xs font-normal text-muted">{{ t('deposit.balanceUnits') }}</span>
          </p>
          <div class="flex flex-wrap items-center gap-1.5 pt-0.5">
            <span v-if="effectiveRate !== null" class="text-xs tabular-nums text-muted">1 {{ selectedToken }} = {{ formatCreditRate(effectiveRate) }}</span>
            <UBadge v-if="bonusPercent > 0" color="success" variant="subtle" size="xs" data-testid="shared-rate-bonus-badge">
              {{ t('deposit.rateBonusBadge', { percent: formatBonusPercent(bonusPercent) }) }}
            </UBadge>
          </div>
          <p
            v-if="sharedInfo.rate_source === 'okx_c2c'"
            class="truncate whitespace-nowrap text-[11px] tabular-nums text-muted"
            :title="sharedRateSourceCaption"
            data-testid="shared-rate-source-note"
          >
            {{ sharedRateSourceCaption }}
          </p>
        </div>

        <dl class="divide-y divide-default text-xs">
          <div v-for="row in sidebarRows" :key="row.label" class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ row.label }}</dt>
            <dd class="font-semibold tabular-nums" :class="row.valueClass ?? 'text-highlighted'">{{ row.value }}</dd>
          </div>
        </dl>
      </aside>
    </div>

    <SharedDepositOrderList
      :orders="recentOrders"
      :loading="loadingOrders"
      :active-order-id="showingPayCard ? (activeOrder?.id ?? null) : null"
      @resume="selectActiveOrder"
      @refresh="refreshRecentOrders"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SharedDepositPayCard from '@/components/deposit/SharedDepositPayCard.vue'
import SharedDepositOrderList from '@/components/deposit/SharedDepositOrderList.vue'
import {
  cancelSharedDepositOrder,
  createSharedDepositOrder,
  getActiveSharedDepositOrders,
  getSharedDepositOrder,
  listSharedDepositOrders,
  type DepositNetworkState,
  type DepositNetworkStatus,
  type SharedDepositInfo,
  type SharedDepositOrder,
  type SharedDepositOrderStatus
} from '@/api/crypto'
import { isKeyRotationRequiredError } from '@/api/keyRotationGate'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatBonusPercent, formatCreditRate, normalizeCreditBonusPercent } from '@/utils/cryptoRate'
import { sharedChainLabel } from '@/utils/cryptoSharedConfig'
import { compactChainLabel, formatCompactRateTime, networkBadge, networkChipAlert, networkStateOf, parseEtaSeconds } from '@/utils/depositNetwork'
import { invalidateViewCache } from '@/utils/viewCache'

const PRESET_AMOUNTS = [10, 20, 50, 100, 200, 500] as const
const GUIDE_STEP_KEYS = ['deposit.shared.howStep1', 'deposit.shared.howStep2', 'deposit.shared.howStep3'] as const
const ORDER_POLL_PENDING_MS = 2000
const ORDER_POLL_CONFIRMING_MS = 1500
const ORDER_POLL_ERROR_BACKOFF_MS = [5_000, 10_000, 20_000, 30_000] as const
const GRACE_POLL_MS = 15_000
const GRACE_MAX_ATTEMPTS = 3
const INITIAL_PAID_REFRESH_WINDOW_MS = 15 * 60_000

const props = defineProps<{ sharedInfo: SharedDepositInfo; networkStatuses: DepositNetworkStatus[] }>()
const emit = defineEmits<{ 'refresh-networks': []; 'key-rotation-denied': []; paid: [order: SharedDepositOrder] }>()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const initializing = ref(true)
const loadingOrders = ref(false)
const creating = ref(false)
const cancelling = ref(false)
const manualRefreshing = ref(false)
const createError = ref('')
const creatingAdditional = ref(false)
const graceRechecking = ref(false)
const graceRemaining = ref(0)
const keyRotationBlocked = ref(false)

const selectedChain = ref(props.sharedInfo.chains[0]?.chain ?? '')
const selectedToken = ref(props.sharedInfo.chains[0]?.tokens[0] ?? 'USDT')
const amountInput = ref('')
const activeOrder = ref<SharedDepositOrder | null>(null)
const recentOrders = ref<SharedDepositOrder[]>([])
const serverOffsetMs = ref(0)

let disposed = false
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollController: AbortController | null = null
let pollInFlightOrderId: number | null = null
let pollInFlightIsGrace = false
let pollSeq = 0
let pollConsecutiveErrors = 0
const announcedPaidOrderIds = new Set<number>()
const knownOrderStatuses = new Map<number, SharedDepositOrderStatus>()

const balanceDisabled = computed(() => Boolean(authStore.user?.balance_disabled))
const networkStatusByChain = computed(() => new Map(props.networkStatuses.map(row => [row.chain, row])))
const activeOrders = computed(() => recentOrders.value.filter(o => o.status === 'pending' || o.status === 'confirming'))
const canCreateAdditional = computed(() => !balanceDisabled.value && activeOrders.value.length < (props.sharedInfo.max_active_orders_per_user || 1))
const showActiveSwitcher = computed(() => activeOrders.value.length > 0 && ((props.sharedInfo.max_active_orders_per_user || 1) > 1 || activeOrders.value.length > 1))
const showingPayCard = computed(() => Boolean(activeOrder.value) && !creatingAdditional.value)

// M2/R2-M2: Prefer backend final-confirmation ETA (`c.eta_seconds`). Only fall back to
// `/deposit-network-status` ETA when HD 0-conf instant credit is NOT active on this chain.
const chainOptions = computed(() =>
  (props.sharedInfo.chains ?? []).map(c => {
    const netRow = networkStatusByChain.value.get(c.chain)
    const state = networkStateOf(networkStatusByChain.value, c.chain)
    const fallbackEta = netRow && netRow.instant_credit !== true && netRow.required_confirmations !== 0 ? parseEtaSeconds(netRow.eta_seconds) : null
    const etaSeconds = parseEtaSeconds(c.eta_seconds) ?? fallbackEta
    const view = { state, etaSeconds, instantCredit: false }
    const label = sharedChainLabel(c.chain)
    return {
      chain: c.chain,
      tokens: c.tokens,
      label,
      shortLabel: compactChainLabel(c.chain, label),
      state,
      badge: networkBadge(view, t),
      chipAlert: networkChipAlert(state, t),
    }
  })
)

const selectedChainOption = computed(() =>
  chainOptions.value.find(c => c.chain === selectedChain.value) ?? null
)

const sharedRateSourceCaption = computed(() =>
  props.sharedInfo.rate_updated_at
    ? t('deposit.rateSourceOkxUpdated', { time: formatCompactRateTime(props.sharedInfo.rate_updated_at) })
    : t('deposit.rateSourceOkx')
)

const availableTokens = computed(() => (props.sharedInfo.chains ?? []).find(c => c.chain === selectedChain.value)?.tokens ?? props.sharedInfo.chains[0]?.tokens ?? [])
const selectedNetworkState = computed<DepositNetworkState>(() => networkStateOf(networkStatusByChain.value, selectedChain.value))
const selectedChainBlocked = computed(() => selectedNetworkState.value === 'paused' || selectedNetworkState.value === 'stalled')
const quickPresets = computed(() => PRESET_AMOUNTS.filter(v => v >= props.sharedInfo.min_amount && v <= props.sharedInfo.max_amount))
const effectiveRate = computed<number | null>(() => (typeof props.sharedInfo.rate === 'number' && Number.isFinite(props.sharedInfo.rate) && props.sharedInfo.rate > 0 ? props.sharedInfo.rate : null))
const bonusPercent = computed(() => normalizeCreditBonusPercent(props.sharedInfo.bonus_percent))

const parsedAmount = computed<number | null>(() => {
  const trimmed = amountInput.value.trim()
  if (!trimmed) return null
  if (!/^\d+(?:\.\d{1,2})?$/.test(trimmed)) return Number.NaN
  const n = Number(trimmed)
  return Number.isFinite(n) ? n : Number.NaN
})

const amountValidationError = computed(() => {
  if (!amountInput.value.trim()) return ''
  if (parsedAmount.value === null || Number.isNaN(parsedAmount.value)) return t('deposit.shared.amountDecimalsInvalid')
  if (parsedAmount.value < props.sharedInfo.min_amount) return t('deposit.shared.amountTooLow', { min: props.sharedInfo.min_amount, token: selectedToken.value })
  if (parsedAmount.value > props.sharedInfo.max_amount) return t('deposit.shared.amountTooHigh', { max: props.sharedInfo.max_amount, token: selectedToken.value })
  return ''
})

const canSubmitCreate = computed(() =>
  Boolean(!balanceDisabled.value && selectedChain.value && selectedToken.value && !selectedChainBlocked.value && parsedAmount.value !== null && !Number.isNaN(parsedAmount.value) && !amountValidationError.value)
)

const estimatedCreditText = computed(() => {
  if (effectiveRate.value === null || parsedAmount.value === null || Number.isNaN(parsedAmount.value) || parsedAmount.value <= 0) return ''
  const value = parsedAmount.value * effectiveRate.value
  return Number.isFinite(value) && value > 0 ? Number(value.toFixed(3)).toString() : ''
})

const sidebarRows = computed(() => {
  if (showingPayCard.value && activeOrder.value) {
    const o = activeOrder.value
    return [
      { label: t('deposit.rateLabel'), value: `1 ${o.token_symbol} = ${o.credit_rate} ${t('deposit.balanceUnits')}` },
      ...(Number(o.credit_bonus_percent) > 0 ? [{ label: t('deposit.shared.bonusLabel'), value: `+${o.credit_bonus_percent}%`, valueClass: 'text-success' }] : []),
      { label: t('deposit.shared.expectedCreditLabel'), value: `${o.expected_credit} ${t('deposit.balanceUnits')}`, valueClass: 'text-primary' },
      ...(o.required_confirmations > 0 ? [{ label: t('deposit.shared.confirmationsLabel'), value: String(o.required_confirmations) }] : [])
    ]
  }
  return [
    { label: t('deposit.shared.minMaxLabel'), value: `${props.sharedInfo.min_amount} – ${props.sharedInfo.max_amount} ${selectedToken.value}` },
    { label: t('deposit.shared.orderTtlLabel'), value: t('deposit.shared.orderTtlValue', { minutes: props.sharedInfo.order_ttl_minutes }) },
    { label: t('deposit.shared.precisionLabel'), value: props.sharedInfo.amount_step, valueClass: 'font-mono text-highlighted' }
  ]
})

function onAmountInput(value: string | number) {
  const cleaned = String(value ?? '').replace(/[^\d.]/g, '')
  const parts = cleaned.split('.')
  amountInput.value = parts.length > 2 ? `${parts[0]}.${parts.slice(1).join('')}` : cleaned
}

function syncServerClock(serverTime?: string) {
  if (!serverTime) return
  const parsed = Date.parse(serverTime)
  if (Number.isFinite(parsed)) serverOffsetMs.value = parsed - Date.now()
}

function selectChain(chain: string) {
  selectedChain.value = chain
  const info = props.sharedInfo.chains.find(c => c.chain === chain)
  if (info && !info.tokens.includes(selectedToken.value)) selectedToken.value = info.tokens[0] ?? 'USDT'
}

function upsertRecentOrder(order: SharedDepositOrder) {
  const idx = recentOrders.value.findIndex(item => item.id === order.id)
  recentOrders.value = idx >= 0
    ? recentOrders.value.map((item, i) => (i === idx ? order : item))
    : [order, ...recentOrders.value].slice(0, 20)
}

function stopPoll() {
  pollSeq += 1
  if (pollTimer) clearTimeout(pollTimer)
  pollTimer = null
  pollController?.abort()
  pollController = null
  pollInFlightOrderId = null
  pollInFlightIsGrace = false
}

function resetGrace() {
  graceRechecking.value = false
  graceRemaining.value = 0
}

function nextOrderPollDelayMs(): number {
  if (graceRechecking.value) return GRACE_POLL_MS
  if (pollConsecutiveErrors > 0) {
    return ORDER_POLL_ERROR_BACKOFF_MS[Math.min(pollConsecutiveErrors - 1, ORDER_POLL_ERROR_BACKOFF_MS.length - 1)]
  }
  return activeOrder.value?.status === 'confirming' ? ORDER_POLL_CONFIRMING_MS : ORDER_POLL_PENDING_MS
}

function isRecentlyPaidOrder(order: SharedDepositOrder): boolean {
  if (order.status !== 'paid') return false
  if (!order.paid_at) return true
  const paidAtMs = Date.parse(order.paid_at)
  if (!Number.isFinite(paidAtMs)) return true
  return Date.now() - paidAtMs <= INITIAL_PAID_REFRESH_WINDOW_MS
}

function handleOrderPaid(order: SharedDepositOrder, options: { silent?: boolean } = {}) {
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
  void authStore.refreshUser({ force: true, bypassInflight: true }).catch(() => undefined)
  if (options.silent || announcedPaidOrderIds.has(order.id)) return
  announcedPaidOrderIds.add(order.id)
  appStore.showSuccess(t('deposit.creditedToast', { amount: order.expected_credit }))
  emit('paid', order)
}

function schedulePoll(delayMs = nextOrderPollDelayMs()) {
  stopPoll()
  const o = activeOrder.value
  const wantNormal = Boolean(o && (o.status === 'pending' || o.status === 'confirming') && !graceRechecking.value)
  const wantGrace = Boolean(o && graceRechecking.value && graceRemaining.value > 0 && (o.status === 'pending' || o.status === 'expired'))
  if (disposed || keyRotationBlocked.value || document.visibilityState === 'hidden' || (!wantNormal && !wantGrace)) return
  pollTimer = setTimeout(() => { void pollActiveOrder(wantGrace) }, delayMs)
}

async function pollActiveOrder(isGrace = false) {
  const current = activeOrder.value
  if (disposed || keyRotationBlocked.value || !current) return
  if (pollController && pollInFlightOrderId === current.id && pollInFlightIsGrace === isGrace) {
    return
  }
  stopPoll()
  const seq = ++pollSeq
  const controller = new AbortController()
  pollController = controller
  pollInFlightOrderId = current.id
  pollInFlightIsGrace = isGrace
  const prevStatus = current.status
  try {
    const fresh = await getSharedDepositOrder(current.id, controller.signal)
    if (disposed || keyRotationBlocked.value || controller.signal.aborted || seq !== pollSeq) return
    pollConsecutiveErrors = 0
    syncServerClock(fresh.server_time)
    if (activeOrder.value?.id === fresh.id) activeOrder.value = fresh
    upsertRecentOrder(fresh)
    knownOrderStatuses.set(fresh.id, fresh.status)

    if (fresh.status === 'paid') {
      resetGrace()
      handleOrderPaid(fresh, { silent: prevStatus === 'paid' })
      if (prevStatus !== 'paid') void refreshRecentOrders()
      return
    }
    if (fresh.status === 'confirming') {
      resetGrace()
    } else if (isGrace) {
      graceRemaining.value = Math.max(0, graceRemaining.value - 1)
      if (graceRemaining.value === 0) graceRechecking.value = false
    }
  } catch (error) {
    if (disposed || controller.signal.aborted || seq !== pollSeq) return
    if (isKeyRotationRequiredError(error)) {
      keyRotationBlocked.value = true
      stopPoll()
      emit('key-rotation-denied')
      return
    }
    if (isGrace) {
      graceRemaining.value = Math.max(0, graceRemaining.value - 1)
      if (graceRemaining.value === 0) graceRechecking.value = false
    } else {
      pollConsecutiveErrors = Math.min(pollConsecutiveErrors + 1, ORDER_POLL_ERROR_BACKOFF_MS.length)
    }
  } finally {
    if (pollController === controller) {
      pollController = null
      pollInFlightOrderId = null
      pollInFlightIsGrace = false
      if (!disposed && !keyRotationBlocked.value && seq === pollSeq) {
        schedulePoll(nextOrderPollDelayMs())
      }
    }
  }
}

// M3: Never immediately mark expired on local 00:00 — verify with server first, then run 3 grace checks (45s).
function handleCountdownExpired(order: SharedDepositOrder) {
  if (keyRotationBlocked.value || activeOrder.value?.id !== order.id || activeOrder.value.status !== 'pending') return
  pollConsecutiveErrors = 0
  graceRechecking.value = true
  graceRemaining.value = GRACE_MAX_ATTEMPTS
  void pollActiveOrder(true)
}

async function manualRefreshActiveOrder() {
  if (keyRotationBlocked.value || !activeOrder.value || manualRefreshing.value) return
  pollConsecutiveErrors = 0
  manualRefreshing.value = true
  try {
    await pollActiveOrder(false)
  } finally {
    manualRefreshing.value = false
  }
}

// Single-request mount: derive active order from listSharedDepositOrders({ limit: 20 }); fallback to /active only if total > 20.
async function loadInitial() {
  initializing.value = true
  try {
    const listRes = await listSharedDepositOrders({ limit: 20, offset: 0 })
    if (disposed) return
    syncServerClock(listRes.server_time)
    recentOrders.value = listRes.items
    knownOrderStatuses.clear()
    announcedPaidOrderIds.clear()
    let hasRecentPaidOnInit = false
    for (const item of listRes.items) {
      knownOrderStatuses.set(item.id, item.status)
      if (item.status === 'paid') {
        announcedPaidOrderIds.add(item.id)
        if (isRecentlyPaidOrder(item)) hasRecentPaidOnInit = true
      }
    }
    let first = listRes.items.find(o => o.status === 'pending' || o.status === 'confirming') ?? null
    if (!first && listRes.total > listRes.items.length) {
      const activeRes = await getActiveSharedDepositOrders()
      if (disposed) return
      syncServerClock(activeRes.server_time)
      first = activeRes.orders.find(o => o.status === 'pending' || o.status === 'confirming') ?? null
      if (first) {
        upsertRecentOrder(first)
        knownOrderStatuses.set(first.id, first.status)
      }
    }
    if (first) {
      syncServerClock(first.server_time)
      activeOrder.value = first
    }
    if (hasRecentPaidOnInit || activeOrder.value?.status === 'paid') {
      invalidateViewCache('user:billing')
      invalidateViewCache('user:dashboard')
      void authStore.refreshUser({ force: true, bypassInflight: true }).catch(() => undefined)
    }
  } catch (error) {
    if (isKeyRotationRequiredError(error)) {
      keyRotationBlocked.value = true
      stopPoll()
      emit('key-rotation-denied')
      return
    }
  } finally {
    if (!disposed) {
      initializing.value = false
      if (!keyRotationBlocked.value) schedulePoll()
    }
  }
}

async function refreshRecentOrders() {
  if (loadingOrders.value || keyRotationBlocked.value) return
  loadingOrders.value = true
  try {
    const res = await listSharedDepositOrders({ limit: 20, offset: 0 })
    if (disposed || keyRotationBlocked.value) return
    syncServerClock(res.server_time)
    recentOrders.value = res.items
    for (const item of res.items) {
      const prevStatus = knownOrderStatuses.get(item.id)
      knownOrderStatuses.set(item.id, item.status)
      if (item.status === 'paid' && prevStatus && prevStatus !== 'paid') {
        if (activeOrder.value?.id === item.id) {
          stopPoll()
          resetGrace()
          activeOrder.value = item
        }
        handleOrderPaid(item)
      }
    }
  } catch (error) {
    if (!disposed && isKeyRotationRequiredError(error)) {
      keyRotationBlocked.value = true
      stopPoll()
      emit('key-rotation-denied')
    }
    // Keep last visible rows on transient failure.
  } finally {
    loadingOrders.value = false
  }
}

async function handleCreateOrder() {
  if (!canSubmitCreate.value || creating.value || keyRotationBlocked.value) return
  creating.value = true
  createError.value = ''
  try {
    const created = await createSharedDepositOrder({ chain: selectedChain.value, token: selectedToken.value, amount: amountInput.value.trim() })
    if (disposed) return
    syncServerClock(created.server_time)
    pollConsecutiveErrors = 0
    resetGrace()
    creatingAdditional.value = false
    activeOrder.value = created
    upsertRecentOrder(created)
    knownOrderStatuses.set(created.id, created.status)
    schedulePoll()
  } catch (error) {
    if (isKeyRotationRequiredError(error)) {
      keyRotationBlocked.value = true
      stopPoll()
      emit('key-rotation-denied')
      return
    }
    createError.value = extractApiErrorMessage(error, t('deposit.shared.createFailed'))
  } finally {
    creating.value = false
  }
}

async function handleCancelOrder(order: SharedDepositOrder) {
  if (cancelling.value) return
  cancelling.value = true
  stopPoll()
  resetGrace()
  try {
    const cancelled = await cancelSharedDepositOrder(order.id)
    if (disposed) return
    syncServerClock(cancelled.server_time)
    activeOrder.value = cancelled
    upsertRecentOrder(cancelled)
    appStore.showSuccess(t('deposit.shared.cancelSuccess'))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('deposit.shared.cancelFailed')))
    schedulePoll()
  } finally {
    cancelling.value = false
  }
}

function selectActiveOrder(order: SharedDepositOrder) {
  pollConsecutiveErrors = 0
  resetGrace()
  creatingAdditional.value = false
  activeOrder.value = order
  schedulePoll()
}

function toggleCreateAdditional() {
  creatingAdditional.value = !creatingAdditional.value
  createError.value = ''
  if (!creatingAdditional.value && !activeOrder.value && activeOrders.value[0]) {
    activeOrder.value = activeOrders.value[0]
  }
}

function startNewOrder() {
  stopPoll()
  pollConsecutiveErrors = 0
  resetGrace()
  creatingAdditional.value = false
  activeOrder.value = null
  createError.value = ''
}

function refreshOnForeground() {
  if (disposed || keyRotationBlocked.value || document.visibilityState === 'hidden') return
  if (activeOrder.value && (activeOrder.value.status === 'pending' || activeOrder.value.status === 'confirming' || graceRechecking.value)) {
    void pollActiveOrder(graceRechecking.value)
  }
  if (activeOrders.value.length > 1 || !activeOrder.value) {
    void refreshRecentOrders()
  }
}

function onVisibilityChange() {
  if (document.visibilityState === 'hidden') { stopPoll(); return }
  refreshOnForeground()
}

function onWindowFocus() {
  refreshOnForeground()
}

watch(() => props.sharedInfo.chains, (chains) => {
  if (!chains.length) return
  if (!chains.some(c => c.chain === selectedChain.value)) selectedChain.value = chains[0].chain
  const current = chains.find(c => c.chain === selectedChain.value)
  if (current && !current.tokens.includes(selectedToken.value)) selectedToken.value = current.tokens[0] ?? 'USDT'
})

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  window.addEventListener('focus', onWindowFocus)
  if (quickPresets.value[0] && !amountInput.value) amountInput.value = String(quickPresets.value[0])
  void loadInitial()
})

onUnmounted(() => {
  disposed = true
  document.removeEventListener('visibilitychange', onVisibilityChange)
  window.removeEventListener('focus', onWindowFocus)
  stopPoll()
})
</script>

<template>
  <div class="shared-deposit-checkout" data-testid="shared-deposit-checkout">
    <!-- Loading active order check on initial mount -->
    <div
      v-if="initializing"
      class="shared-checkout__layout"
      role="status"
      aria-busy="true"
      data-testid="shared-checkout-skeleton"
    >
      <div class="rounded-2xl border border-default bg-default p-5 space-y-4">
        <div class="h-5 w-44 animate-pulse rounded bg-elevated/60 motion-reduce:animate-none" />
        <div class="grid grid-cols-2 gap-2.5">
          <div v-for="i in 4" :key="i" class="h-14 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
        </div>
        <div class="h-12 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
        <div class="h-11 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
      </div>
      <div class="rounded-2xl border border-default bg-default p-5 space-y-3">
        <div class="h-5 w-28 animate-pulse rounded bg-elevated/60 motion-reduce:animate-none" />
        <div class="h-24 animate-pulse rounded-xl bg-elevated/60 motion-reduce:animate-none" />
      </div>
    </div>

    <!-- Active payment screen -->
    <div v-else-if="activeOrder" class="shared-checkout__layout">
      <SharedDepositPayCard
        :order="activeOrder"
        :server-offset-ms="serverOffsetMs"
        :cancelling="cancelling"
        @cancel="handleCancelOrder"
        @expired="handleOrderExpired"
        @new-order="startNewOrder"
      />

      <aside class="rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-5 space-y-4">
        <div>
          <h3 class="text-sm font-semibold text-highlighted">{{ t('deposit.shared.orderGuideTitle') }}</h3>
          <p class="mt-0.5 text-xs text-muted">{{ t('deposit.shared.orderGuideSubtitle') }}</p>
        </div>

        <dl class="divide-y divide-default text-xs">
          <div class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.rateLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-highlighted">
              1 {{ activeOrder.token_symbol }} = {{ activeOrder.credit_rate }} {{ t('deposit.balanceUnits') }}
            </dd>
          </div>
          <div v-if="Number(activeOrder.credit_bonus_percent) > 0" class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.bonusLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-success">+{{ activeOrder.credit_bonus_percent }}%</dd>
          </div>
          <div class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.expectedCreditLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-primary">{{ activeOrder.expected_credit }} {{ t('deposit.balanceUnits') }}</dd>
          </div>
          <div v-if="activeOrder.required_confirmations > 0" class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.confirmationsLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-highlighted">{{ activeOrder.required_confirmations }}</dd>
          </div>
        </dl>

        <div class="rounded-xl border border-primary/25 bg-primary/[0.05] p-3.5 text-xs leading-relaxed text-toned space-y-1.5">
          <p class="font-semibold text-highlighted">{{ t('deposit.shared.autoCheckTitle') }}</p>
          <p class="text-muted">{{ t('deposit.shared.autoCheckHint') }}</p>
        </div>
      </aside>
    </div>

    <!-- Create Order Form -->
    <div v-else class="shared-checkout__layout">
      <section class="rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-6 space-y-5">
        <!-- Empty state when no chains enabled -->
        <div v-if="!chainOptions.length" class="py-10 text-center text-sm text-muted">
          {{ t('deposit.noNetworks') }}
        </div>

        <template v-else>
          <!-- Step 01: Network selector -->
          <div class="space-y-2.5">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <span class="font-mono text-xs text-muted">01</span>
                <h2 class="text-sm font-semibold text-highlighted">{{ t('deposit.chooseNetwork') }}</h2>
              </div>
              <UButton
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-lucide-refresh-cw"
                @click="emit('refresh-networks')"
              >
                {{ t('deposit.refreshNetworkStatus') }}
              </UButton>
            </div>

            <div class="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap" role="group" :aria-label="t('deposit.chain')">
              <button
                v-for="item in chainOptions"
                :key="item.chain"
                type="button"
                :data-testid="`shared-chain-chip-${item.chain}`"
                :aria-pressed="selectedChain === item.chain"
                class="flex min-h-11 flex-col items-start justify-center gap-1 rounded-xl border px-3 py-2 text-left transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
                :class="
                  selectedChain === item.chain
                    ? 'border-primary bg-primary/[0.08] font-semibold text-highlighted'
                    : 'border-default bg-default text-toned hover:border-accented hover:bg-elevated/40'
                "
                @click="selectChain(item.chain)"
              >
                <span class="flex flex-wrap items-center gap-1.5 text-xs sm:text-[13px]">
                  <span
                    class="size-1.5 shrink-0 rounded-full"
                    :class="selectedChain === item.chain ? 'bg-primary' : 'bg-muted'"
                    aria-hidden="true"
                  />
                  <span>{{ item.label }}</span>
                  <UBadge :color="item.badge.color" variant="subtle" size="xs">{{ item.badge.text }}</UBadge>
                </span>
                <span v-if="item.eta" class="text-[11px] font-normal text-muted">{{ item.eta }}</span>
              </button>
            </div>

            <UAlert
              v-if="selectedChainBlocked"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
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
                :class="
                  selectedToken === token
                    ? 'border-primary bg-primary/[0.1] font-semibold text-primary'
                    : 'border-default bg-default text-toned hover:border-accented'
                "
                @click="selectedToken = token"
              >
                {{ token }}
              </button>
            </div>
          </div>

          <!-- Step 03: Amount input + quick presets -->
          <div class="space-y-3 border-t border-default pt-4">
            <div class="flex flex-wrap items-baseline justify-between gap-2">
              <div class="flex items-center gap-2">
                <span class="font-mono text-xs text-muted">03</span>
                <h2 class="text-sm font-semibold text-highlighted">{{ t('deposit.shared.amountStepTitle') }}</h2>
              </div>
              <span class="text-xs tabular-nums text-muted">
                {{ t('deposit.shared.amountRangeHint', { min: sharedInfo.min_amount, max: sharedInfo.max_amount, token: selectedToken }) }}
              </span>
            </div>

            <UInput
              v-model="amountInput"
              data-testid="shared-amount-input"
              type="number"
              inputmode="decimal"
              step="0.01"
              :min="sharedInfo.min_amount"
              :max="sharedInfo.max_amount"
              size="lg"
              :placeholder="t('deposit.shared.amountPlaceholder', { min: sharedInfo.min_amount, max: sharedInfo.max_amount })"
              class="w-full"
              :ui="{ base: 'h-11 font-mono text-base font-semibold tabular-nums' }"
            >
              <template #trailing>
                <span class="text-xs font-semibold text-muted select-none">{{ selectedToken }}</span>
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
                :class="
                  Number(amountInput) === preset
                    ? 'border-primary bg-primary/10 font-semibold text-primary'
                    : 'border-default bg-elevated/40 text-toned hover:border-accented hover:text-highlighted'
                "
                @click="amountInput = String(preset)"
              >
                {{ preset }} {{ selectedToken }}
              </button>
            </div>

            <p v-if="amountValidationError" class="text-xs text-error" role="alert" data-testid="shared-amount-error">
              {{ amountValidationError }}
            </p>
            <UAlert
              v-if="createError"
              role="alert"
              color="error"
              variant="subtle"
              icon="i-lucide-circle-alert"
              :description="createError"
              data-testid="shared-create-error"
            />

            <div class="pt-1">
              <UButton
                block
                size="lg"
                icon="i-lucide-qr-code"
                class="min-h-11 justify-center font-semibold"
                data-testid="shared-create-submit"
                :loading="creating"
                :disabled="!canSubmitCreate || creating"
                @click="handleCreateOrder"
              >
                {{ creating ? t('deposit.shared.creatingOrder') : t('deposit.shared.createOrderCta', { token: selectedToken }) }}
              </UButton>
            </div>

            <p class="text-xs leading-relaxed text-muted">
              {{ t('deposit.shared.uniqueDecimalNotice') }}
            </p>
          </div>
        </template>
      </section>

      <!-- Right Preview & Rules Sidebar -->
      <aside class="rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-5 space-y-4">
        <div>
          <h3 class="text-sm font-semibold text-highlighted">{{ t('deposit.shared.previewTitle') }}</h3>
          <p class="mt-0.5 text-xs text-muted">{{ t('deposit.creditDetailsHint') }}</p>
        </div>

        <div class="rounded-xl border border-primary/25 bg-primary/[0.05] p-3.5 space-y-1.5" data-testid="shared-credit-preview">
          <p class="text-xs text-muted">{{ t('deposit.shared.estimatedCredit') }}</p>
          <p class="text-2xl font-bold tabular-nums text-highlighted">
            <template v-if="estimatedCreditText">≈ {{ estimatedCreditText }}</template>
            <template v-else>—</template>
            <span class="ms-1 text-xs font-normal text-muted">{{ t('deposit.balanceUnits') }}</span>
          </p>
          <div class="flex flex-wrap items-center gap-1.5 pt-0.5">
            <span v-if="effectiveRate !== null" class="text-xs tabular-nums text-muted">
              1 {{ selectedToken }} = {{ formatCreditRate(effectiveRate) }}
            </span>
            <UBadge
              v-if="bonusPercent > 0"
              color="success"
              variant="subtle"
              size="xs"
              data-testid="shared-rate-bonus-badge"
            >
              {{ t('deposit.rateBonusBadge', { percent: formatBonusPercent(bonusPercent) }) }}
            </UBadge>
          </div>
          <p v-if="sharedInfo.rate_source === 'okx_c2c'" class="text-[11px] text-muted">
            {{
              sharedInfo.rate_updated_at
                ? t('deposit.rateSourceOkxUpdated', { time: formatTime(sharedInfo.rate_updated_at) })
                : t('deposit.rateSourceOkx')
            }}
          </p>
        </div>

        <dl class="divide-y divide-default text-xs">
          <div class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.minMaxLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-highlighted">
              {{ sharedInfo.min_amount }} – {{ sharedInfo.max_amount }} {{ selectedToken }}
            </dd>
          </div>
          <div class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.orderTtlLabel') }}</dt>
            <dd class="font-semibold tabular-nums text-highlighted">
              {{ t('deposit.shared.orderTtlValue', { minutes: sharedInfo.order_ttl_minutes }) }}
            </dd>
          </div>
          <div class="flex items-baseline justify-between gap-2 py-2.5">
            <dt class="text-muted">{{ t('deposit.shared.precisionLabel') }}</dt>
            <dd class="font-mono font-semibold tabular-nums text-highlighted">{{ sharedInfo.amount_step }}</dd>
          </div>
        </dl>

        <ol class="space-y-2 rounded-xl border border-default bg-elevated/35 p-3.5 text-xs text-muted">
          <li class="flex gap-2">
            <span class="flex size-4 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[10px] font-bold text-primary">1</span>
            <span>{{ t('deposit.shared.howStep1') }}</span>
          </li>
          <li class="flex gap-2">
            <span class="flex size-4 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[10px] font-bold text-primary">2</span>
            <span>{{ t('deposit.shared.howStep2') }}</span>
          </li>
          <li class="flex gap-2">
            <span class="flex size-4 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[10px] font-bold text-primary">3</span>
            <span>{{ t('deposit.shared.howStep3') }}</span>
          </li>
        </ol>
      </aside>
    </div>

    <!-- Recent Shared Orders -->
    <SharedDepositOrderList
      :orders="recentOrders"
      :loading="loadingOrders"
      :active-order-id="activeOrder?.id ?? null"
      @resume="resumeOrder"
      @refresh="refreshRecentOrders"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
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
  type SharedDepositOrder
} from '@/api/crypto'
import { isKeyRotationRequiredError } from '@/api/keyRotationGate'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatBonusPercent, formatCreditRate, normalizeCreditBonusPercent } from '@/utils/cryptoRate'
import { sharedChainLabel } from '@/utils/cryptoSharedConfig'
import { cardEtaText, networkBadge, networkStateOf, parseEtaSeconds } from '@/utils/depositNetwork'

const PRESET_AMOUNTS = [10, 20, 50, 100, 200, 500] as const
const ORDER_POLL_MS = 4000

const props = defineProps<{
  sharedInfo: SharedDepositInfo
  networkStatuses: DepositNetworkStatus[]
}>()

const emit = defineEmits<{
  'refresh-networks': []
  'key-rotation-denied': []
  paid: [order: SharedDepositOrder]
}>()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const initializing = ref(true)
const loadingOrders = ref(false)
const creating = ref(false)
const cancelling = ref(false)
const createError = ref('')

const selectedChain = ref(props.sharedInfo.chains[0]?.chain ?? '')
const selectedToken = ref(props.sharedInfo.chains[0]?.tokens[0] ?? 'USDT')
const amountInput = ref('')

const activeOrder = ref<SharedDepositOrder | null>(null)
const recentOrders = ref<SharedDepositOrder[]>([])
const serverOffsetMs = ref(0)

let disposed = false
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollController: AbortController | null = null

const networkStatusByChain = computed(() =>
  new Map(props.networkStatuses.map(row => [row.chain, row]))
)

const chainOptions = computed(() =>
  (props.sharedInfo.chains ?? []).map(c => {
    const state = networkStateOf(networkStatusByChain.value, c.chain)
    const etaSeconds = parseEtaSeconds(networkStatusByChain.value.get(c.chain)?.eta_seconds)
      ?? parseEtaSeconds(c.eta_seconds)
    const view = { state, etaSeconds, instantCredit: false }
    return {
      chain: c.chain,
      tokens: c.tokens,
      label: sharedChainLabel(c.chain),
      badge: networkBadge(view, t),
      eta: cardEtaText(view, t)
    }
  })
)

const selectedChainInfo = computed(() =>
  (props.sharedInfo.chains ?? []).find(c => c.chain === selectedChain.value) ?? props.sharedInfo.chains[0] ?? null
)

const availableTokens = computed(() => selectedChainInfo.value?.tokens ?? [])

const selectedNetworkState = computed<DepositNetworkState>(() =>
  networkStateOf(networkStatusByChain.value, selectedChain.value)
)

const selectedChainBlocked = computed(() =>
  selectedNetworkState.value === 'paused' || selectedNetworkState.value === 'stalled'
)

const quickPresets = computed(() =>
  PRESET_AMOUNTS.filter(v => v >= props.sharedInfo.min_amount && v <= props.sharedInfo.max_amount)
)

const effectiveRate = computed<number | null>(() => {
  const r = props.sharedInfo.rate
  return typeof r === 'number' && Number.isFinite(r) && r > 0 ? r : null
})

const bonusPercent = computed(() => normalizeCreditBonusPercent(props.sharedInfo.bonus_percent))

const parsedAmount = computed<number | null>(() => {
  const trimmed = String(amountInput.value ?? '').trim()
  if (!trimmed) return null
  if (!/^\d+(?:\.\d{1,2})?$/.test(trimmed)) return Number.NaN
  const n = Number(trimmed)
  return Number.isFinite(n) ? n : Number.NaN
})

const amountValidationError = computed(() => {
  const raw = String(amountInput.value ?? '').trim()
  if (!raw) return ''
  if (parsedAmount.value === null || Number.isNaN(parsedAmount.value)) {
    return t('deposit.shared.amountDecimalsInvalid')
  }
  if (parsedAmount.value < props.sharedInfo.min_amount) {
    return t('deposit.shared.amountTooLow', { min: props.sharedInfo.min_amount, token: selectedToken.value })
  }
  if (parsedAmount.value > props.sharedInfo.max_amount) {
    return t('deposit.shared.amountTooHigh', { max: props.sharedInfo.max_amount, token: selectedToken.value })
  }
  return ''
})

const canSubmitCreate = computed(() =>
  Boolean(
    selectedChain.value &&
    selectedToken.value &&
    !selectedChainBlocked.value &&
    parsedAmount.value !== null &&
    !Number.isNaN(parsedAmount.value) &&
    !amountValidationError.value
  )
)

const estimatedCreditText = computed(() => {
  if (effectiveRate.value === null || parsedAmount.value === null || Number.isNaN(parsedAmount.value) || parsedAmount.value <= 0) {
    return ''
  }
  const value = parsedAmount.value * effectiveRate.value
  if (!Number.isFinite(value) || value <= 0) return ''
  return Number(value.toFixed(4)).toString()
})

function syncServerClock(serverTime?: string) {
  if (!serverTime) return
  const parsed = Date.parse(serverTime)
  if (Number.isFinite(parsed)) {
    serverOffsetMs.value = parsed - Date.now()
  }
}

function selectChain(chain: string) {
  selectedChain.value = chain
  const info = props.sharedInfo.chains.find(c => c.chain === chain)
  if (info && !info.tokens.includes(selectedToken.value)) {
    selectedToken.value = info.tokens[0] ?? 'USDT'
  }
}

function formatTime(iso: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}

function upsertRecentOrder(order: SharedDepositOrder) {
  const idx = recentOrders.value.findIndex(item => item.id === order.id)
  if (idx >= 0) {
    const next = [...recentOrders.value]
    next[idx] = order
    recentOrders.value = next
  } else {
    recentOrders.value = [order, ...recentOrders.value].slice(0, 20)
  }
}

function stopPoll() {
  if (pollTimer) clearTimeout(pollTimer)
  pollTimer = null
  pollController?.abort()
  pollController = null
}

function shouldPollOrder(order: SharedDepositOrder | null): boolean {
  return Boolean(order && (order.status === 'pending' || order.status === 'confirming'))
}

function schedulePoll() {
  stopPoll()
  if (disposed || !shouldPollOrder(activeOrder.value) || document.visibilityState === 'hidden') return
  pollTimer = setTimeout(() => {
    void pollActiveOrder()
  }, ORDER_POLL_MS)
}

async function pollActiveOrder() {
  const current = activeOrder.value
  if (disposed || !shouldPollOrder(current) || !current) return
  stopPoll()
  const controller = new AbortController()
  pollController = controller
  const prevStatus = current.status
  try {
    const fresh = await getSharedDepositOrder(current.id, controller.signal)
    if (disposed || controller.signal.aborted) return
    syncServerClock(fresh.server_time)
    if (activeOrder.value?.id === fresh.id) {
      activeOrder.value = fresh
    }
    upsertRecentOrder(fresh)
    if (fresh.status === 'paid' && prevStatus !== 'paid') {
      appStore.showSuccess(t('deposit.creditedToast', { amount: fresh.expected_credit }))
      void authStore.refreshUser({ force: true }).catch(() => undefined)
      emit('paid', fresh)
      void refreshRecentOrders()
      return
    }
  } catch (error) {
    if (disposed || controller.signal.aborted) return
    if (isKeyRotationRequiredError(error)) {
      emit('key-rotation-denied')
      return
    }
  } finally {
    if (pollController === controller) pollController = null
    if (!disposed && shouldPollOrder(activeOrder.value)) {
      schedulePoll()
    }
  }
}

async function loadInitial() {
  initializing.value = true
  try {
    const [activeRes, listRes] = await Promise.allSettled([
      getActiveSharedDepositOrders(),
      listSharedDepositOrders({ limit: 20, offset: 0 })
    ])
    if (disposed) return
    if (activeRes.status === 'fulfilled') {
      syncServerClock(activeRes.value.server_time)
      const first = activeRes.value.orders.find(o => o.status === 'pending' || o.status === 'confirming') ?? null
      if (first) {
        syncServerClock(first.server_time)
        activeOrder.value = first
      }
    } else if (isKeyRotationRequiredError(activeRes.reason)) {
      emit('key-rotation-denied')
      return
    }

    if (listRes.status === 'fulfilled') {
      syncServerClock(listRes.value.server_time)
      recentOrders.value = listRes.value.items
    }
  } finally {
    if (!disposed) {
      initializing.value = false
      schedulePoll()
    }
  }
}

async function refreshRecentOrders() {
  if (loadingOrders.value) return
  loadingOrders.value = true
  try {
    const res = await listSharedDepositOrders({ limit: 20, offset: 0 })
    if (disposed) return
    syncServerClock(res.server_time)
    recentOrders.value = res.items
  } catch {
    // Keep last visible rows on transient failure.
  } finally {
    loadingOrders.value = false
  }
}

async function handleCreateOrder() {
  if (!canSubmitCreate.value || creating.value) return
  creating.value = true
  createError.value = ''
  try {
    const created = await createSharedDepositOrder({
      chain: selectedChain.value,
      token: selectedToken.value,
      amount: String(amountInput.value).trim()
    })
    if (disposed) return
    syncServerClock(created.server_time)
    activeOrder.value = created
    upsertRecentOrder(created)
    schedulePoll()
  } catch (error) {
    if (isKeyRotationRequiredError(error)) {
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

function handleOrderExpired(order: SharedDepositOrder) {
  if (activeOrder.value?.id === order.id && activeOrder.value.status === 'pending') {
    activeOrder.value = { ...activeOrder.value, status: 'expired' }
    upsertRecentOrder(activeOrder.value)
  }
  stopPoll()
}

function startNewOrder() {
  stopPoll()
  activeOrder.value = null
  createError.value = ''
}

function resumeOrder(order: SharedDepositOrder) {
  syncServerClock(order.server_time)
  activeOrder.value = order
  schedulePoll()
}

function onVisibilityChange() {
  if (document.visibilityState === 'hidden') {
    stopPoll()
    return
  }
  if (shouldPollOrder(activeOrder.value)) {
    void pollActiveOrder()
  }
}

watch(
  () => props.sharedInfo.chains,
  (chains) => {
    if (!chains.length) return
    if (!chains.some(c => c.chain === selectedChain.value)) {
      selectedChain.value = chains[0].chain
    }
    const current = chains.find(c => c.chain === selectedChain.value)
    if (current && !current.tokens.includes(selectedToken.value)) {
      selectedToken.value = current.tokens[0] ?? 'USDT'
    }
  }
)

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  const firstPreset = quickPresets.value[0]
  if (firstPreset && !amountInput.value) {
    amountInput.value = String(firstPreset)
  }
  void loadInitial()
})

onUnmounted(() => {
  disposed = true
  document.removeEventListener('visibilitychange', onVisibilityChange)
  stopPoll()
})
</script>

<style scoped>
.shared-checkout__layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 20rem;
  gap: 1.25rem;
  align-items: start;
}

@media (max-width: 1100px) {
  .shared-checkout__layout {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>

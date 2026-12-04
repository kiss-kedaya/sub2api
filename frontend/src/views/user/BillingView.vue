<template>
  <AppLayout>
    <div
      class="billing-page mx-auto flex w-full max-w-3xl min-w-0 flex-col gap-7 pb-12 pt-1 sm:gap-8"
      data-testid="billing-view"
    >
      <!-- Page Title -->
      <header>
        <h1 class="text-[26px] font-semibold leading-tight tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('billing.title') }}
        </h1>
      </header>

      <!-- Section 1: Spending & Balance -->
      <section class="space-y-3.5" data-testid="billing-balance-section">
        <div class="flex items-center justify-between gap-3">
          <h2 class="text-[15px] font-semibold text-highlighted">
            {{ t('billing.spendManagement') }}
          </h2>
          <router-link
            to="/usage"
            data-testid="billing-view-usage"
            class="text-[13px] font-medium text-muted transition-colors hover:text-highlighted"
          >
            {{ t('billing.viewUsage') }}
          </router-link>
        </div>

        <div class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card)">
          <div class="p-5 sm:p-6">
            <div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
              <div class="min-w-0">
                <h3 class="text-[15px] font-semibold text-highlighted">
                  {{ t('billing.balanceTitle') }}
                </h3>
                <p class="mt-1 text-[13px] text-muted">
                  {{ t('billing.balanceSubtitle') }}
                </p>
              </div>
              <div class="flex shrink-0 flex-wrap items-center gap-2">
                <UButton
                  v-if="!authStore.isSimpleMode"
                  to="/redeem"
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-lucide-gift"
                  class="min-h-10 rounded-xl px-3.5 font-medium"
                  data-testid="billing-redeem-cta"
                >
                  {{ t('billing.useRedeemCode') }}
                </UButton>
                <UButton
                  v-if="cryptoEnabled && paymentEnabled"
                  to="/deposit"
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-lucide-wallet"
                  class="min-h-10 rounded-xl px-3.5 font-medium"
                  data-testid="billing-crypto-cta"
                >
                  {{ t('billing.rechargeUsdt') }}
                </UButton>
                <UButton
                  v-if="rechargePath"
                  :to="rechargePath"
                  color="neutral"
                  variant="solid"
                  size="sm"
                  class="min-h-10 rounded-xl bg-inverted px-5 font-medium text-inverted hover:opacity-90"
                  data-testid="billing-recharge-cta"
                >
                  {{ paymentEnabled ? t('billing.recharge') : cryptoEnabled ? t('billing.rechargeUsdt') : t('billing.useRedeemCode') }}
                </UButton>
              </div>
            </div>

            <div class="mt-5 flex flex-wrap items-baseline gap-x-4 gap-y-2">
              <span
                class="font-mono text-[30px] font-semibold leading-none tracking-tight tabular-nums text-highlighted sm:text-[34px]"
                data-testid="billing-balance-amount"
              >
                {{ formatMoney(availableBalance) }}
              </span>
              <span
                v-if="todayCost !== null && todayCostUserId === (authStore.user?.id ?? null)"
                class="text-xs tabular-nums text-muted"
                data-testid="billing-today-spent"
              >
                {{ t('billing.todaySpent') }} {{ formatMoney(todayCost) }}
              </span>
              <span
                v-if="frozenBalance > 0"
                class="text-xs tabular-nums text-warning"
              >
                {{ t('billing.frozenAmount') }} {{ formatMoney(frozenBalance) }}
              </span>
              <span
                v-if="bonusBalance > 0"
                class="text-xs tabular-nums text-success"
              >
                {{ t('billing.bonusAmount') }} {{ formatMoney(bonusBalance) }}
              </span>
            </div>
          </div>

          <div
            class="flex items-center gap-2 border-t border-default bg-muted/35 px-5 py-3 text-[12.5px] sm:px-6"
            data-testid="billing-balance-status"
          >
            <span
              class="h-2 w-2 shrink-0 rounded-full"
              :class="availableBalance <= 0 ? 'bg-error' : 'bg-success'"
              aria-hidden="true"
            />
            <span :class="availableBalance <= 0 ? 'text-muted' : 'text-toned'">
              {{ availableBalance <= 0 ? t('billing.balanceExhausted') : t('billing.balanceHealthy') }}
            </span>
          </div>
        </div>
      </section>

      <!-- Section 2: Recharge History -->
      <section class="space-y-4" data-testid="billing-recharges-section">
        <div class="flex flex-wrap items-end justify-between gap-3">
          <div class="min-w-0">
            <h2 class="text-[16px] font-semibold text-highlighted">
              {{ t('billing.rechargeRecords.title') }}
            </h2>
            <p class="mt-1 text-[13px] text-muted">
              {{ t('billing.rechargeRecords.subtitle') }}
            </p>
          </div>
          <router-link
            v-if="paymentEnabled"
            to="/orders"
            data-testid="billing-orders-all"
            class="text-[13px] font-medium text-muted transition-colors hover:text-highlighted"
          >
            {{ t('billing.rechargeRecords.viewAll') }}
          </router-link>
        </div>

        <div v-if="loadingRecharges" class="space-y-2.5">
          <div v-for="i in 2" :key="i" class="h-14 animate-pulse motion-reduce:animate-none rounded-xl bg-elevated/60" />
        </div>

        <div
          v-else-if="rechargeItems.length === 0"
          data-testid="billing-recharges-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/80 py-6 text-center"
        >
          <UIcon name="i-lucide-wallet" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.rechargeRecords.empty') }}</p>
        </div>

        <ul v-else class="divide-y divide-default border-y border-default">
          <li
            v-for="item in rechargeItems"
            :key="item.key"
            class="flex flex-wrap items-center justify-between gap-3 py-3.5 text-[13.5px]"
          >
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="truncate font-medium text-highlighted">{{ item.title }}</span>
                <UBadge :color="item.badgeColor" variant="subtle" size="xs">
                  {{ item.statusLabel }}
                </UBadge>
              </div>
              <p class="mt-0.5 truncate font-mono text-xs text-dimmed">
                {{ item.subtitle }} · {{ formatTime(item.createdAt) }}
              </p>
            </div>
            <span class="shrink-0 font-mono text-[14px] font-medium tabular-nums text-highlighted">
              {{ item.amountDisplay }}
            </span>
          </li>
        </ul>
      </section>

      <!-- Section 3: Invoices (Main-site only; auto-binds when invoice_enabled is active) -->
      <section
        v-if="!isSubsite && !authStore.isSubsiteUser && !authStore.isSimpleMode && (invoiceEnabled || paymentEnabled)"
        class="space-y-4"
        data-testid="billing-invoices-section"
      >
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <h2 class="text-[16px] font-semibold text-highlighted">
              {{ t('billing.invoices.title') }}
            </h2>
            <p class="mt-1 text-[13px] text-muted">
              {{ t('billing.invoices.subtitle') }}
            </p>
          </div>
          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-lucide-file-text"
            class="min-h-9 shrink-0 rounded-xl px-4 font-medium"
            data-testid="billing-apply-invoice-btn"
            @click="handleApplyInvoice"
          >
            {{ t('billing.invoices.applyBtn') }}
          </UButton>
        </div>

        <div v-if="loadingInvoices" class="space-y-2.5">
          <div class="h-14 animate-pulse motion-reduce:animate-none rounded-xl bg-elevated/60" />
        </div>

        <div
          v-else-if="invoiceRecords.length === 0"
          data-testid="billing-invoices-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/80 py-6 text-center"
        >
          <UIcon name="i-lucide-receipt-text" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.invoices.empty') }}</p>
        </div>

        <ul v-else class="divide-y divide-default border-y border-default">
          <li
            v-for="inv in invoiceRecords"
            :key="inv.id"
            class="flex flex-wrap items-center justify-between gap-3 py-3.5 text-[13.5px]"
          >
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="truncate font-medium text-highlighted">{{ inv.buyer_name || inv.invoice_no }}</span>
                <UBadge :color="invoiceStatusColor(inv.status)" variant="subtle" size="xs">
                  {{ invoiceStatusLabel(inv.status) }}
                </UBadge>
              </div>
              <p class="mt-0.5 truncate font-mono text-xs text-dimmed">
                {{ inv.invoice_no }} · {{ formatTime(inv.created_at) }}
              </p>
            </div>
            <div class="flex shrink-0 items-center gap-3">
              <span class="font-mono text-[14px] font-medium tabular-nums text-highlighted">
                ¥{{ Number(inv.invoice_amount_cny || 0).toFixed(2) }}
              </span>
              <UButton
                v-if="inv.downloadable"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-download"
                @click="downloadInvoicePdf(inv.id)"
              >
                {{ t('billing.invoices.downloadPdf') }}
              </UButton>
            </div>
          </li>
        </ul>
      </section>

      <!-- Section 4: Balance Transactions / Ledger -->
      <section class="space-y-4" data-testid="billing-ledger-section">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <h2 class="text-[16px] font-semibold text-highlighted">
              {{ t('billing.ledger.title') }}
            </h2>
            <p class="mt-1 text-[13px] text-muted">
              {{ t('billing.ledger.subtitle') }}
            </p>
          </div>
          <div class="w-full shrink-0 sm:w-44">
            <Select
              v-model="ledgerFilter"
              :options="ledgerFilterOptions"
              :searchable="false"
              :aria-label="t('billing.ledger.filterLabel')"
              data-testid="billing-ledger-filter"
            />
          </div>
        </div>

        <div v-if="loadingLedger" class="space-y-2.5">
          <div v-for="i in 2" :key="i" class="h-14 animate-pulse motion-reduce:animate-none rounded-xl bg-elevated/60" />
        </div>

        <div
          v-else-if="filteredLedgerItems.length === 0"
          data-testid="billing-ledger-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/80 py-6 text-center"
        >
          <UIcon name="i-lucide-receipt" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.ledger.empty') }}</p>
        </div>

        <ul v-else class="divide-y divide-default border-y border-default">
          <li
            v-for="entry in filteredLedgerItems"
            :key="entry.key"
            class="flex flex-wrap items-center justify-between gap-3 py-3.5 text-[13.5px]"
          >
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-2">
                <UBadge color="neutral" variant="subtle" size="xs">
                  {{ entry.typeLabel }}
                </UBadge>
                <span class="truncate font-medium text-highlighted">{{ entry.title }}</span>
              </div>
              <p class="mt-0.5 truncate text-xs text-dimmed">
                {{ formatTime(entry.createdAt) }}
              </p>
            </div>
            <span
              class="shrink-0 font-mono text-[14px] font-medium tabular-nums"
              :class="entry.positive ? 'text-(--app-amount-positive)' : 'text-(--app-amount-negative)'"
            >
              {{ entry.amountText }}
            </span>
          </li>
        </ul>
      </section>
    </div>

    <!-- Invoice guidance dialog when self-service invoicing backend flag is off -->
    <BaseDialog
      :show="showInvoiceInfoDialog"
      :title="t('billing.invoices.dialogTitle')"
      width="narrow"
      @close="showInvoiceInfoDialog = false"
    >
      <div class="space-y-3 text-sm leading-6 text-toned">
        <p>{{ t('billing.invoices.dialogBody') }}</p>
        <p class="rounded-xl border border-default bg-muted/50 px-3.5 py-2.5 text-xs font-medium text-highlighted">
          {{ t('billing.invoices.dialogEligibleCount', { count: completedOrderCount }) }}
        </p>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" to="/tickets" @click="showInvoiceInfoDialog = false">
            {{ t('billing.invoices.dialogGoTickets') }}
          </UButton>
          <UButton v-if="paymentEnabled" color="neutral" variant="solid" to="/orders" @click="showInvoiceInfoDialog = false">
            {{ t('billing.invoices.dialogGoOrders') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore, useAuthStore } from '@/stores'
import { apiClient } from '@/api/client'
import { paymentAPI } from '@/api/payment'
import { redeemAPI, type RedeemHistoryItem } from '@/api/redeem'
import { getDepositHistory, type DepositRecord } from '@/api/crypto'
import { useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { formatDateTime } from '@/utils/format'
import type { PaymentOrder } from '@/types/payment'

interface InvoiceRow {
  id: number
  invoice_no: string
  buyer_name?: string
  status: string
  invoice_amount_cny: number
  downloadable?: boolean
  created_at: string
}

interface RechargeRow {
  key: string
  title: string
  subtitle: string
  createdAt: string
  statusLabel: string
  badgeColor: 'success' | 'warning' | 'error' | 'neutral' | 'info'
  amountDisplay: string
}

interface LedgerRow {
  key: string
  category: 'payment' | 'redeem' | 'crypto'
  typeLabel: string
  title: string
  createdAt: string
  amountText: string
  positive: boolean
}

const router = useRouter()
const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()

const isSubsite = computed(() => Boolean(appStore.isSubsite || (appStore.subsiteId ?? 0) > 0))
const paymentEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.payment))
const cryptoEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.crypto))
const invoiceEnabled = computed(() =>
  !isSubsite.value &&
  !authStore.isSubsiteUser &&
  !authStore.isSimpleMode &&
  Boolean((appStore.cachedPublicSettings as Record<string, unknown> | null)?.invoice_enabled),
)

const availableBalance = computed(() => Number(authStore.user?.balance ?? 0))
const frozenBalance = computed(() => Number(authStore.user?.frozen_balance ?? 0))
const bonusBalance = computed(() =>
  Number(authStore.user?.bonus_balance ?? authStore.user?.subsite_bonus_balance ?? 0),
)

const rechargePath = computed(() => {
  if (authStore.isSimpleMode) return ''
  if (paymentEnabled.value) return '/purchase'
  if (cryptoEnabled.value) return '/deposit'
  return '/redeem'
})

const loadingRecharges = ref(false)
const loadingInvoices = ref(false)
const loadingLedger = ref(false)
const orders = ref<PaymentOrder[]>([])
const cryptoDeposits = ref<DepositRecord[]>([])
const redeemItems = ref<RedeemHistoryItem[]>([])
const invoiceRecords = ref<InvoiceRow[]>([])
const ledgerFilter = ref<'all' | 'payment' | 'redeem' | 'crypto'>('all')
const showInvoiceInfoDialog = ref(false)

const completedOrderCount = computed(
  () => orders.value.filter((o) => o.status === 'COMPLETED').length,
)

const ledgerFilterOptions = computed(() => [
  { value: 'all', label: t('billing.ledger.filterAll') },
  { value: 'payment', label: t('billing.ledger.filterPayment') },
  { value: 'redeem', label: t('billing.ledger.filterRedeem') },
  { value: 'crypto', label: t('billing.ledger.filterCrypto') },
])

function formatMoney(value: number): string {
  if (!Number.isFinite(value)) return '$0.00'
  return `$${value.toFixed(2)}`
}

function formatTime(iso: string | undefined): string {
  if (!iso) return '—'
  try {
    return formatDateTime(iso)
  } catch {
    return iso
  }
}

function orderStatusBadge(status: string): { label: string; color: RechargeRow['badgeColor'] } {
  switch (status) {
    case 'COMPLETED':
      return { label: t('payment.status.completed'), color: 'success' }
    case 'PENDING':
      return { label: t('payment.status.pending'), color: 'warning' }
    case 'REFUNDED':
      return { label: t('payment.status.refunded'), color: 'info' }
    case 'FAILED':
    case 'CANCELLED':
      return { label: t('payment.status.failed'), color: 'error' }
    default:
      return { label: status, color: 'neutral' }
  }
}

const rechargeItems = computed<RechargeRow[]>(() => {
  const rows: RechargeRow[] = []
  for (const order of orders.value) {
    const status = orderStatusBadge(order.status)
    rows.push({
      key: `order-${order.id}`,
      title: `${t('billing.rechargeRecords.channelOnline')} · ${order.payment_type || 'Order'}`,
      subtitle: order.out_trade_no || `#${order.id}`,
      createdAt: order.created_at,
      statusLabel: status.label,
      badgeColor: status.color,
      amountDisplay: formatMoney(Number(order.amount ?? 0)),
    })
  }
  for (const [idx, dep] of cryptoDeposits.value.entries()) {
    rows.push({
      key: `crypto-${dep.chain}-${dep.tx_hash || dep.created_at}-${idx}`,
      title: `${t('billing.rechargeRecords.channelCrypto')} · ${dep.token} (${dep.chain})`,
      subtitle: dep.tx_hash ? `${dep.tx_hash.slice(0, 10)}…` : dep.chain,
      createdAt: dep.created_at,
      statusLabel: dep.status,
      badgeColor: dep.status === 'confirmed' || dep.status === 'credited' ? 'success' : 'neutral',
      amountDisplay: formatMoney(Number(dep.credited ?? 0)),
    })
  }
  return rows
    .sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
    .slice(0, 5)
})

function isMonetaryRedeemType(type: string | undefined): boolean {
  return (
    type === 'balance' ||
    type === 'admin_balance' ||
    type === 'payment_balance' ||
    type === 'affiliate_balance' ||
    type === 'crypto_revoke' ||
    type === 'invoice_fee' ||
    type === 'invoice_fee_refund' ||
    type === 'bonus' ||
    type === 'subsite_bonus'
  )
}

const allLedgerItems = computed<LedgerRow[]>(() => {
  const rows: LedgerRow[] = []
  for (const order of orders.value) {
    if (order.status !== 'COMPLETED') continue
    rows.push({
      key: `pay-${order.id}`,
      category: 'payment',
      typeLabel: t('billing.ledger.typePayment'),
      title: order.out_trade_no || `#${order.id}`,
      createdAt: order.completed_at || order.paid_at || order.created_at,
      amountText: `+${formatMoney(Number(order.amount ?? 0))}`,
      positive: true,
    })
  }
  for (const item of redeemItems.value) {
    if (!isMonetaryRedeemType(item.type)) continue
    const val = Number(item.value ?? 0)
    const isAdminAdjust = item.type === 'admin_balance'
    rows.push({
      key: `redeem-${item.id}`,
      category: 'redeem',
      typeLabel: isAdminAdjust ? t('billing.ledger.typeAdminAdjust') : t('billing.ledger.typeRedeem'),
      title: item.notes?.trim() || item.code,
      createdAt: item.used_at || item.created_at,
      amountText: `${val >= 0 ? '+' : '-'}${formatMoney(Math.abs(val))}`,
      positive: val >= 0,
    })
  }
  for (const [idx, dep] of cryptoDeposits.value.entries()) {
    const val = Number(dep.credited ?? 0)
    if (!Number.isFinite(val) || val === 0) continue
    rows.push({
      key: `dep-${dep.chain}-${dep.tx_hash || dep.created_at}-${idx}`,
      category: 'crypto',
      typeLabel: t('billing.ledger.typeCrypto'),
      title: `${dep.token} · ${dep.chain}`,
      createdAt: dep.credited_at || dep.created_at,
      amountText: `+${formatMoney(val)}`,
      positive: true,
    })
  }
  return rows.sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
})

const filteredLedgerItems = computed(() => {
  if (ledgerFilter.value === 'all') return allLedgerItems.value
  return allLedgerItems.value.filter((row) => row.category === ledgerFilter.value)
})

function invoiceStatusLabel(status: string): string {
  const key = `billing.invoices.status.${status}`
  const translated = t(key)
  return translated === key ? status : translated
}

function invoiceStatusColor(status: string): 'success' | 'warning' | 'error' | 'neutral' | 'info' {
  switch (status) {
    case 'COMPLETED':
      return 'success'
    case 'PENDING_REVIEW':
    case 'SUBMITTING':
    case 'QUEUED':
    case 'PENDING':
      return 'warning'
    case 'REJECTED':
    case 'CANCELLED':
      return 'error'
    default:
      return 'neutral'
  }
}

function handleApplyInvoice() {
  if (isSubsite.value || authStore.isSubsiteUser || authStore.isSimpleMode || (!invoiceEnabled.value && !paymentEnabled.value)) {
    return
  }
  if (invoiceEnabled.value && paymentEnabled.value) {
    void router.push('/orders')
    return
  }
  showInvoiceInfoDialog.value = true
}

const ALLOWED_INVOICE_PDF_MIMES = new Set(['', 'application/pdf', 'application/octet-stream'])

function extractContentTypeHeader(headers: unknown): string {
  if (!headers || typeof headers !== 'object') return ''
  const maybeGetter = (headers as { get?: (name: string) => unknown }).get
  if (typeof maybeGetter === 'function') {
    const val = maybeGetter.call(headers, 'content-type')
    if (typeof val === 'string') {
      return val.split(';')[0].trim().toLowerCase()
    }
  }
  for (const [key, value] of Object.entries(headers as Record<string, unknown>)) {
    if (key.toLowerCase() === 'content-type' && typeof value === 'string') {
      return value.split(';')[0].trim().toLowerCase()
    }
  }
  return ''
}

async function isLikelyPdfPayload(blob: Blob): Promise<boolean> {
  try {
    const head = await blob.slice(0, 64).text()
    const trimmed = head.trimStart()
    if (trimmed.startsWith('%PDF-')) return true
    const lower = trimmed.toLowerCase()
    if (
      lower.startsWith('<!doctype') ||
      lower.startsWith('<html') ||
      lower.startsWith('<svg') ||
      lower.startsWith('<?xml') ||
      lower.startsWith('{') ||
      lower.startsWith('[')
    ) {
      return false
    }
    return false
  } catch {
    return false
  }
}

async function downloadInvoicePdf(id: number) {
  if (!Number.isSafeInteger(id) || id <= 0) {
    appStore.showError(t('common.error'))
    return
  }
  const safeId = String(id).replace(/[^0-9]/g, '')
  if (!safeId) {
    appStore.showError(t('common.error'))
    return
  }
  try {
    const response = await apiClient.get(`/payment/invoices/${safeId}/download`, {
      params: { format: 'pdf' },
      responseType: 'blob',
    })
    const blob = response?.data
    if (!(blob instanceof Blob) || blob.size <= 0) {
      appStore.showError(t('common.error'))
      return
    }
    const blobMime = (blob.type || '').split(';')[0].trim().toLowerCase()
    const headerMime = extractContentTypeHeader((response as { headers?: unknown })?.headers)
    if (!ALLOWED_INVOICE_PDF_MIMES.has(blobMime) || !ALLOWED_INVOICE_PDF_MIMES.has(headerMime)) {
      appStore.showError(t('common.error'))
      return
    }
    if (!blobMime && !headerMime && !(await isLikelyPdfPayload(blob))) {
      appStore.showError(t('common.error'))
      return
    }
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `invoice-${safeId}.pdf`
    link.rel = 'noopener noreferrer'
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch {
    appStore.showError(t('common.error'))
  }
}

let disposed = false
let billingLoadGeneration = 0

async function loadBillingData() {
  const gen = ++billingLoadGeneration
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed || gen !== billingLoadGeneration || (authStore.user?.id ?? null) !== accountId

  loadingRecharges.value = true
  loadingLedger.value = true

  const tasks: Promise<void>[] = []

  if (accountId != null) {
    void refreshTodaySpend(accountId)
  }

  if (paymentEnabled.value) {
    tasks.push(
      paymentAPI
        .getMyOrders({ page: 1, page_size: 10 })
        .then((res) => {
          if (isStale()) return
          orders.value = Array.isArray(res.data?.items) ? res.data.items : []
        })
        .catch(() => {
          if (isStale()) return
          orders.value = []
        }),
    )
  } else {
    orders.value = []
  }

  if (cryptoEnabled.value) {
    tasks.push(
      getDepositHistory()
        .then((list) => {
          if (isStale()) return
          cryptoDeposits.value = Array.isArray(list) ? list : []
        })
        .catch(() => {
          if (isStale()) return
          cryptoDeposits.value = []
        }),
    )
  } else {
    cryptoDeposits.value = []
  }

  if (!authStore.isSimpleMode) {
    tasks.push(
      redeemAPI
        .getHistory(1, 20)
        .then((res) => {
          if (isStale()) return
          redeemItems.value = Array.isArray(res?.items) ? res.items : []
        })
        .catch(() => {
          if (isStale()) return
          redeemItems.value = []
        }),
    )
  } else {
    redeemItems.value = []
  }

  if (invoiceEnabled.value) {
    loadingInvoices.value = true
    tasks.push(
      apiClient
        .get<{ items?: InvoiceRow[] }>('/payment/invoices', { params: { page: 1, page_size: 10 } })
        .then((res) => {
          if (isStale()) return
          invoiceRecords.value = Array.isArray(res.data?.items) ? res.data.items : []
        })
        .catch(() => {
          if (isStale()) return
          invoiceRecords.value = []
        })
        .finally(() => {
          if (!isStale()) {
            loadingInvoices.value = false
          }
        }),
    )
  } else {
    invoiceRecords.value = []
    loadingInvoices.value = false
  }

  await Promise.allSettled(tasks)
  if (!isStale()) {
    loadingRecharges.value = false
    loadingLedger.value = false
  }
}

watch(
  () => authStore.user?.id ?? null,
  (nextId, prevId) => {
    if (nextId === prevId) return
    billingLoadGeneration += 1
    orders.value = []
    cryptoDeposits.value = []
    redeemItems.value = []
    invoiceRecords.value = []
    showInvoiceInfoDialog.value = false
    loadingRecharges.value = false
    loadingInvoices.value = false
    loadingLedger.value = false
    if (nextId != null) {
      void loadBillingData()
    }
  },
)

onMounted(() => {
  void loadBillingData()
})

onBeforeUnmount(() => {
  disposed = true
  billingLoadGeneration += 1
})
</script>

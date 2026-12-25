<template>
  <div class="space-y-4">
    <UpstreamChannelContextBar
      :model-value="channelId"
      :options="channelOptions"
      :channel="selectedChannel"
      :balance="selectedChannel ? workspace.balanceByChannel.value[selectedChannel.id] : null"
      :balancing="selectedChannel ? workspace.balancingChannelId.value === selectedChannel.id : false"
      :show-balance="Boolean(selectedChannel)"
      @update:model-value="id => workspace.selectChannel(id)"
      @refresh-balance="() => selectedChannel && refreshBalance()"
    >
      <template #filters>
        <div
          v-if="!isNewAPI"
          class="inline-flex items-center gap-0.5 rounded-lg border border-default bg-muted/65 p-0.5"
          role="tablist"
        >
          <button
            v-for="option in visibleTabs"
            :key="option.value"
            type="button"
            role="tab"
            :aria-selected="tab === option.value"
            :data-test="`billing-tab-${option.value}`"
            class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors max-sm:min-h-10 pointer-coarse:min-h-10"
            :class="tab === option.value
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default dark:bg-elevated'
              : 'text-muted hover:text-highlighted'"
            @click="tab = option.value"
          >
            {{ option.label }}
          </button>
        </div>
      </template>
      <template #actions>
        <UButton
          icon="i-kubai-rotate-cw"
          color="neutral"
          variant="outline"
          size="sm"
          :label="t('upstreamChannels.common.refresh')"
          :loading="loading"
          :disabled="!channelId"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="() => reload()"
        />
      </template>
    </UpstreamChannelContextBar>

    <UAlert
      v-if="!channelId"
      color="neutral"
      variant="subtle"
      icon="i-kubai-info"
      :title="t('upstreamChannels.billing.noChannelHint')"
    />
    <div
      v-if="isNewAPI"
      data-test="newapi-billing-hint"
      class="flex items-center gap-1.5 text-xs text-muted"
    >
      <UBadge color="info" variant="subtle" size="xs" icon="i-kubai-sparkles">
        {{ t('upstreamChannels.billing.newApiInfoTitle') }}
      </UBadge>
      <HelpTooltip :content="t('upstreamChannels.billing.newApiInfoDesc')" width-class="w-72" />
    </div>
    <UAlert
      v-if="error"
      role="alert"
      color="error"
      variant="subtle"
      icon="i-kubai-circle-alert"
      :title="error"
      close
      @update:open="error = $event ? error : ''"
    />
    <div
      v-if="notice"
      role="status"
      class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success/30 bg-success/10 px-4 py-2.5 text-sm text-success"
    >
      <div class="flex min-w-0 items-center gap-2">
        <UIcon name="i-kubai-circle-check" class="size-4 shrink-0" aria-hidden="true" />
        <span class="break-words font-medium">{{ notice }}</span>
      </div>
      <div class="flex shrink-0 items-center gap-2">
        <UButton
          v-if="selectedChannel"
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-kubai-rotate-cw"
          :label="t('upstreamChannels.billing.refreshBalance')"
          @click="() => refreshBalance()"
        />
        <UButton
          icon="i-kubai-x"
          color="neutral"
          variant="ghost"
          size="xs"
          :aria-label="t('upstreamChannels.common.close')"
          @click="notice = ''"
        />
      </div>
    </div>

    <!-- Payment Launch Card with QR Code rendering + Copy Buttons -->
    <UPageCard v-if="launch" variant="subtle" :ui="{ container: 'p-4 sm:p-5 gap-y-3' }" data-test="payment-launch-card">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center gap-2">
            <UIcon name="i-kubai-external-link" class="size-4 text-warning" aria-hidden="true" />
            <h3 class="text-sm font-semibold text-highlighted">{{ t('upstreamChannels.billing.paymentCreated') }}</h3>
          </div>
          <p v-if="launch.expires_at" class="text-xs tabular-nums text-muted">
            {{ t('upstreamChannels.billing.expires') }}: {{ formatUpstreamTime(launch.expires_at) }}
          </p>
        </div>
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="t('upstreamChannels.common.hide')"
          @click="launch = null"
        />
      </div>
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start">
        <div v-if="qrDataUrl" class="shrink-0 rounded-xl border border-default bg-white p-2.5">
          <img :src="qrDataUrl" :alt="t('upstreamChannels.billing.paymentQrAlt')" class="size-36 object-contain" />
        </div>
        <div class="min-w-0 flex-1 space-y-2.5 text-sm">
          <div v-if="safeLaunchPayUrl" class="flex flex-wrap items-center gap-2">
            <UButton
              :href="safeLaunchPayUrl"
              target="_blank"
              rel="noopener noreferrer"
              icon="i-kubai-external-link"
              size="sm"
              :label="t('upstreamChannels.billing.openPaymentPage')"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
            />
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-kubai-copy"
              :label="t('upstreamChannels.billing.copyPayUrl')"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
              @click="() => copyText(safeLaunchPayUrl)"
            />
          </div>
          <div v-if="launch.qr_code" class="space-y-1">
            <p class="text-xs text-muted">{{ t('upstreamChannels.billing.qrPayload') }}</p>
            <div class="flex min-w-0 items-center gap-2">
              <code class="min-w-0 flex-1 truncate rounded-md bg-elevated px-2.5 py-1 font-mono text-xs text-default" :title="launch.qr_code">
                {{ launch.qr_code }}
              </code>
              <UButton
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-kubai-copy"
                :label="t('upstreamChannels.billing.copyQrPayload')"
                class="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
                @click="() => copyText(launch!.qr_code!)"
              />
            </div>
          </div>
        </div>
      </div>
    </UPageCard>

    <!-- Recharge (Sub2API only) -->
    <UPageCard v-if="tab === 'recharge' && !isNewAPI" variant="outline" :ui="{ container: 'p-4 sm:p-5 gap-y-4' }">
      <div>
        <div class="flex items-center gap-1.5">
          <h3 class="text-sm font-semibold text-highlighted">{{ t('upstreamChannels.billing.rechargeTitle') }}</h3>
          <HelpTooltip :content="t('upstreamChannels.billing.rechargeNote')" width-class="w-72" />
        </div>
        <p class="mt-0.5 text-xs tabular-nums text-muted">
          {{ t('upstreamChannels.billing.amountRange', { min: activeMinAmount ?? '—', max: activeMaxAmount ?? '—' }) }}
          <span v-if="info?.help_text"> · {{ info.help_text }}</span>
        </p>
      </div>
      <div class="grid gap-3 sm:grid-cols-2">
        <UFormField :label="t('upstreamChannels.billing.amount')">
          <UInput
            v-model.number="rechargeAmount"
            type="number"
            :min="activeMinAmount ?? 0"
            :max="activeMaxAmount ?? undefined"
            step="0.01"
            class="w-full"
          />
        </UFormField>
        <UFormField :label="t('upstreamChannels.billing.paymentMethod')">
          <Select
            v-model="rechargeMethod"
            :options="rechargeMethodOptions"
            :searchable="false"
            :aria-label="t('upstreamChannels.billing.paymentMethod')"
          />
        </UFormField>
      </div>
      <div class="flex flex-wrap items-center justify-end gap-3 border-t border-default pt-3">
        <UButton
          :loading="submitting"
          :disabled="!channelId || loading"
          :label="t('upstreamChannels.billing.createPayment')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          data-test="submit-recharge-btn"
          @click="requestRechargeConfirm"
        />
      </div>
    </UPageCard>

    <!-- Redeem Code (Sub2API & New API) -->
    <UPageCard v-if="tab === 'redeem'" variant="outline" :ui="{ container: 'p-4 sm:p-5 gap-y-4' }">
      <h3 class="text-sm font-semibold text-highlighted">{{ t('upstreamChannels.billing.redeemTitle') }}</h3>
      <div class="flex flex-col gap-3 sm:flex-row sm:items-end">
        <UFormField :label="t('upstreamChannels.billing.redeemCode')" class="flex-1">
          <UInput
            v-model="redeemCode"
            class="w-full"
            autocomplete="off"
            :placeholder="t('upstreamChannels.billing.redeemPlaceholder')"
          />
        </UFormField>
        <UButton
          :loading="submitting"
          :disabled="!redeemCode.trim() || !channelId"
          :label="t('upstreamChannels.billing.redeemAction')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          data-test="submit-redeem-btn"
          @click="requestRedeemConfirm"
        />
      </div>
      <div v-if="redeemResult" class="rounded-xl border border-success/30 bg-success/5 p-3.5 text-sm">
        <p class="font-medium text-highlighted">{{ redeemResult.message || t('upstreamChannels.billing.redeemSucceeded') }}</p>
        <p class="mt-1 text-xs tabular-nums text-muted">
          {{ redeemResult.type }} · {{ isNewAPI ? `$${formatMoney(redeemResult.value)}` : redeemResult.value }}
          <span v-if="redeemResult.new_balance !== null && redeemResult.new_balance !== undefined">
            · {{ t('upstreamChannels.billing.newBalance') }}
            <strong class="text-highlighted">{{ isNewAPI ? `$${formatMoney(redeemResult.new_balance)}` : redeemResult.new_balance }}</strong>
          </span>
          <span v-if="redeemResult.group_name"> · {{ redeemResult.group_name }}</span>
          <span v-if="redeemResult.validity_days"> · {{ redeemResult.validity_days }} {{ t('upstreamChannels.common.days') }}</span>
        </p>
      </div>
    </UPageCard>

    <!-- Subscriptions (Sub2API only) -->
    <template v-if="tab === 'subscription' && !isNewAPI">
      <UPageCard variant="outline" :ui="{ container: 'p-4 sm:p-5 gap-y-3' }">
        <h3 class="text-sm font-semibold text-highlighted">{{ t('upstreamChannels.billing.currentSubscription') }}</h3>
        <div v-if="usage.length" class="space-y-3">
          <article v-for="item in usage" :key="item.id" class="rounded-xl border border-default p-3.5">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <p class="font-medium text-highlighted">{{ item.group_name || `#${item.id}` }}</p>
              <UBadge :color="item.status === 'active' ? 'success' : 'neutral'" size="xs" variant="subtle">
                {{ subscriptionStatusLabel(item.status) }}
              </UBadge>
            </div>
            <p class="mt-1 text-xs tabular-nums text-muted">
              {{ t('upstreamChannels.billing.expires') }}: {{ item.expires_at ? formatUpstreamTime(item.expires_at) : '—' }}
              <span v-if="item.expires_in_days"> · {{ t('upstreamChannels.billing.remainingDays', { days: item.expires_in_days }) }}</span>
            </p>
            <div class="mt-2.5 grid gap-2 sm:grid-cols-3">
              <div v-for="window in windowsOf(item)" :key="window.label" class="rounded-lg border border-default bg-muted/30 p-2.5 text-xs">
                <p class="text-muted">{{ window.label }}</p>
                <p class="mt-1 font-medium tabular-nums text-highlighted">${{ formatMoney(window.value.used_usd) }} / ${{ formatMoney(window.value.limit_usd) }}</p>
                <div class="mt-1.5 h-1.5 overflow-hidden rounded-full bg-elevated">
                  <div class="h-full rounded-full bg-primary" :style="{ width: `${Math.min(100, Math.max(0, window.value.percentage))}%` }" />
                </div>
                <p class="mt-1 tabular-nums text-muted">
                  {{ t('upstreamChannels.billing.left') }} ${{ formatMoney(window.value.remaining_usd) }}
                </p>
              </div>
            </div>
          </article>
        </div>
        <p v-else class="text-sm text-muted">{{ t('upstreamChannels.billing.noSubscription') }}</p>
      </UPageCard>

      <UPageCard variant="outline" :ui="{ container: 'p-4 sm:p-5 gap-y-4' }">
        <h3 class="text-sm font-semibold text-highlighted">{{ t('upstreamChannels.billing.buyRenew') }}</h3>
        <div v-if="subscriptionInfo?.plans?.length" class="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          <button
            v-for="plan in subscriptionInfo.plans"
            :key="plan.id"
            type="button"
            :aria-pressed="planId === plan.id"
            :data-test="`plan-card-${plan.id}`"
            class="flex flex-col rounded-xl border p-4 text-left transition-colors focus-visible:outline-2 focus-visible:outline-primary"
            :class="planId === plan.id
              ? 'border-primary bg-primary/5 ring-2 ring-primary'
              : 'border-default bg-default hover:border-accented hover:bg-muted/30'"
            @click="() => { planId = plan.id }"
          >
            <div class="flex items-start justify-between gap-2">
              <p class="font-semibold text-highlighted">{{ plan.name }}</p>
              <UBadge v-if="planId === plan.id" color="primary" variant="soft" size="xs">
                {{ t('upstreamChannels.billing.selectedPlan') }}
              </UBadge>
            </div>
            <p class="mt-1 text-xs text-muted">{{ plan.description }}</p>
            <p class="mt-3 text-xl font-semibold tabular-nums text-highlighted">{{ plan.price }} <span class="text-xs font-normal text-muted">{{ plan.currency }}</span></p>
            <p class="text-xs text-muted">{{ plan.validity }} · {{ plan.group_name }}</p>
            <ul v-if="plan.features?.length" class="mt-2 list-inside list-disc space-y-0.5 text-xs text-muted">
              <li v-for="feature in plan.features" :key="feature">{{ feature }}</li>
            </ul>
          </button>
        </div>
        <p v-else class="text-sm text-muted">{{ t('upstreamChannels.billing.noPlans') }}</p>

        <div class="flex flex-wrap items-end justify-between gap-3 border-t border-default pt-3">
          <UFormField :label="t('upstreamChannels.billing.paymentMethod')" class="min-w-52">
            <Select
              v-model="subscriptionMethod"
              :options="subscriptionMethodOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.billing.paymentMethod')"
            />
          </UFormField>
          <UButton
            :loading="submitting"
            :disabled="!planId || !channelId"
            :label="t('upstreamChannels.billing.buyRenew')"
            class="max-sm:min-h-11 pointer-coarse:min-h-11"
            data-test="submit-subscription-btn"
            @click="requestSubscriptionConfirm"
          />
        </div>
      </UPageCard>
    </template>

    <!-- Summary Confirmation Dialog before real-money / irreversible billing calls -->
    <ConfirmDialog
      :show="confirmModal.open"
      :title="t('upstreamChannels.billing.confirmDialogTitle')"
      :message="confirmModal.message"
      :confirm-text="t('upstreamChannels.common.confirm')"
      @cancel="confirmModal.open = false"
      @confirm="() => executeConfirmedBilling()"
    />

    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import Select from '@/components/common/Select.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import UpstreamChannelContextBar from '@/components/admin/upstream/UpstreamChannelContextBar.vue'
import { writeClipboardText } from '@/composables/useClipboard'
import {
  extractUpstreamError,
  formatUpstreamTime,
  useChannelStepUp,
  useUpstreamChannelsWorkspace,
} from '@/composables/useUpstreamChannelsWorkspace'
import { sanitizePaymentPayUrl } from '@/components/payment/paymentFlow'
import {
  channelRechargeInfo,
  channelSubscriptionInfo,
  channelSubscriptionUsage,
  createChannelRecharge,
  createChannelSubscription,
  redeemOnChannel,
  type UpstreamPaymentLaunch,
  type UpstreamRechargeInfo,
  type UpstreamRedeemResult,
  type UpstreamSubscriptionInfo,
  type UpstreamSubscriptionUsage,
  type UpstreamSubscriptionWindow,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const workspace = useUpstreamChannelsWorkspace()
const channels = workspace.channels
const channelId = workspace.selectedChannelId
const selectedChannel = workspace.selectedChannel

type BillingTab = 'recharge' | 'redeem' | 'subscription'
const tab = ref<BillingTab>('recharge')

const loading = ref(false)
const submitting = ref(false)
const error = ref('')
const notice = ref('')
const launch = ref<UpstreamPaymentLaunch | null>(null)
const qrDataUrl = ref('')
const safeLaunchPayUrl = computed(() => sanitizePaymentPayUrl(launch.value?.pay_url))

const info = ref<UpstreamRechargeInfo | null>(null)
const rechargeAmount = ref(0)
const rechargeMethod = ref('')

const redeemCode = ref('')
const redeemResult = ref<UpstreamRedeemResult | null>(null)

const subscriptionInfo = ref<UpstreamSubscriptionInfo | null>(null)
const usage = ref<UpstreamSubscriptionUsage[]>([])
const planId = ref('')
const subscriptionMethod = ref('')

const confirmModal = reactive({
  open: false,
  action: '' as '' | 'recharge' | 'redeem' | 'subscription',
  message: '',
})

const { stepUp, runWithStepUp } = useChannelStepUp({
  onError: msg => { error.value = msg },
  onCancel: msg => { notice.value = msg },
})

const isNewAPI = computed(() => selectedChannel.value?.site_kind === 'newapi')

const visibleTabs = computed<{ label: string; value: BillingTab }[]>(() => {
  if (isNewAPI.value) {
    return [{ label: t('upstreamChannels.billing.tabRedeem'), value: 'redeem' }]
  }
  return [
    { label: t('upstreamChannels.billing.tabRecharge'), value: 'recharge' },
    { label: t('upstreamChannels.billing.tabRedeem'), value: 'redeem' },
    { label: t('upstreamChannels.billing.tabSubscription'), value: 'subscription' },
  ]
})

const channelOptions = computed(() =>
  channels.value.map(channel => ({
    label: `${channel.name} (${channel.site_kind === 'newapi' ? 'New API' : 'Sub2API'})`,
    value: channel.id,
  }))
)

const selectedRechargeMethodObj = computed(() =>
  (info.value?.methods ?? []).find(m => m.type === rechargeMethod.value) ?? null
)
const activeMinAmount = computed(() => selectedRechargeMethodObj.value?.min_amount ?? info.value?.min_amount ?? null)
const activeMaxAmount = computed(() => selectedRechargeMethodObj.value?.max_amount ?? info.value?.max_amount ?? null)

const rechargeMethodOptions = computed(() =>
  (info.value?.methods ?? []).map(method => ({
    label: `${method.name || method.type} (${method.min_amount}~${method.max_amount})`,
    value: method.type,
  }))
)
const subscriptionMethodOptions = computed(() =>
  (subscriptionInfo.value?.methods ?? []).map(method => ({
    label: method.name || method.type,
    value: method.type,
  }))
)

const selectedPlanObj = computed(() =>
  (subscriptionInfo.value?.plans ?? []).find(p => p.id === planId.value) ?? null
)

function hostOf(raw?: string): string {
  if (!raw) return ''
  try { return new URL(raw).host } catch { return raw }
}

function formatMoney(value?: number | null): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return value.toFixed(2)
}

function subscriptionStatusLabel(status?: string): string {
  switch (String(status || '').toLowerCase()) {
    case 'active': return t('upstreamChannels.billing.subStatusActive')
    case 'expired': return t('upstreamChannels.billing.subStatusExpired')
    case 'pending': return t('upstreamChannels.billing.subStatusPending')
    default: return status || '—'
  }
}

function windowsOf(item: UpstreamSubscriptionUsage): { label: string; value: UpstreamSubscriptionWindow }[] {
  const windows: { label: string; value: UpstreamSubscriptionWindow }[] = []
  if (item.daily) windows.push({ label: t('upstreamChannels.billing.daily'), value: item.daily })
  if (item.weekly) windows.push({ label: t('upstreamChannels.billing.weekly'), value: item.weekly })
  if (item.monthly) windows.push({ label: t('upstreamChannels.billing.monthly'), value: item.monthly })
  return windows
}

async function copyText(text: string) {
  const ok = await writeClipboardText(text)
  if (ok) notice.value = t('upstreamChannels.common.copied')
  else error.value = t('upstreamChannels.common.copyFailed')
}

watch(
  () => launch.value?.qr_code,
  async payload => {
    if (!payload) {
      qrDataUrl.value = ''
      return
    }
    try {
      qrDataUrl.value = await QRCode.toDataURL(payload, { width: 168, margin: 1 })
    } catch {
      qrDataUrl.value = ''
    }
  },
  { immediate: true }
)

function resetTransientState() {
  launch.value = null
  qrDataUrl.value = ''
  redeemResult.value = null
  info.value = null
  subscriptionInfo.value = null
  usage.value = []
  planId.value = ''
  rechargeMethod.value = ''
  subscriptionMethod.value = ''
  confirmModal.open = false
  confirmModal.action = ''
  error.value = ''
  notice.value = ''
}

async function refreshBalance() {
  if (!selectedChannel.value) return
  try {
    await workspace.refreshChannelBalance(selectedChannel.value)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.channels.balanceFailed'))
  }
}

let loadSeq = 0
async function reload() {
  const cid = channelId.value
  if (!cid) return
  if (isNewAPI.value) {
    if (tab.value !== 'redeem') tab.value = 'redeem'
    error.value = ''
    return
  }
  if (tab.value === 'redeem') {
    error.value = ''
    return
  }
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    if (tab.value === 'recharge') {
      const rechargeInfo = await channelRechargeInfo(cid)
      if (seq !== loadSeq) return
      info.value = rechargeInfo
      rechargeAmount.value = rechargeInfo.min_amount || 0
      rechargeMethod.value = rechargeInfo.methods?.[0]?.type ?? ''
    } else if (tab.value === 'subscription') {
      const [subInfo, subUsage] = await Promise.all([
        channelSubscriptionInfo(cid),
        channelSubscriptionUsage(cid),
      ])
      if (seq !== loadSeq) return
      subscriptionInfo.value = subInfo
      usage.value = subUsage.items ?? []
      subscriptionMethod.value = subInfo.methods?.[0]?.type ?? ''
      planId.value = subInfo.plans?.[0]?.id ?? ''
    }
  } catch (err) {
    if (seq === loadSeq) error.value = extractUpstreamError(err, t('upstreamChannels.billing.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function requestRechargeConfirm() {
  if (!channelId.value || !selectedChannel.value || isNewAPI.value) return
  error.value = ''
  const amt = Number(rechargeAmount.value)
  const min = activeMinAmount.value ?? 0.01
  const max = activeMaxAmount.value ?? Infinity
  if (!Number.isFinite(amt) || amt <= 0 || amt < min || amt > max) {
    error.value = t('upstreamChannels.billing.validationAmountRange', { min, max: Number.isFinite(max) ? max : '∞' })
    return
  }
  if (!rechargeMethod.value) {
    error.value = t('upstreamChannels.billing.validationPaymentMethod')
    return
  }
  confirmModal.action = 'recharge'
  confirmModal.message = t('upstreamChannels.billing.confirmRechargeMessage', {
    name: selectedChannel.value.name,
    host: hostOf(selectedChannel.value.site_url),
    amount: amt.toFixed(2),
    method: selectedRechargeMethodObj.value?.name || rechargeMethod.value,
  })
  confirmModal.open = true
}

function requestRedeemConfirm() {
  if (!channelId.value || !selectedChannel.value || !redeemCode.value.trim()) return
  error.value = ''
  confirmModal.action = 'redeem'
  confirmModal.message = t('upstreamChannels.billing.confirmRedeemMessage', {
    name: selectedChannel.value.name,
    host: hostOf(selectedChannel.value.site_url),
    code: redeemCode.value.trim(),
  })
  confirmModal.open = true
}

function requestSubscriptionConfirm() {
  if (!channelId.value || !selectedChannel.value || !selectedPlanObj.value || isNewAPI.value) return
  if (!subscriptionMethod.value) {
    error.value = t('upstreamChannels.billing.validationPaymentMethod')
    return
  }
  error.value = ''
  const methodName = (subscriptionInfo.value?.methods ?? []).find(m => m.type === subscriptionMethod.value)?.name || subscriptionMethod.value
  confirmModal.action = 'subscription'
  confirmModal.message = t('upstreamChannels.billing.confirmSubscriptionMessage', {
    name: selectedChannel.value.name,
    host: hostOf(selectedChannel.value.site_url),
    plan: selectedPlanObj.value.name,
    price: selectedPlanObj.value.price,
    currency: selectedPlanObj.value.currency,
    method: methodName,
  })
  confirmModal.open = true
}

async function executeConfirmedBilling() {
  const action = confirmModal.action
  confirmModal.open = false
  if (action === 'recharge') await submitRecharge()
  else if (action === 'redeem') await submitRedeem()
  else if (action === 'subscription') await submitSubscription()
}

async function submitRecharge() {
  if (!channelId.value || isNewAPI.value) return
  submitting.value = true
  error.value = ''
  notice.value = ''
  try {
    const created = await runWithStepUp(() =>
      createChannelRecharge(channelId.value!, {
        amount: rechargeAmount.value,
        payment_method: rechargeMethod.value,
        confirm: true,
      })
    )
    if (!created) return
    launch.value = created
    notice.value = t('upstreamChannels.billing.paymentCreatedNotice')
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.billing.rechargeFailed'))
  } finally {
    submitting.value = false
  }
}

async function submitRedeem() {
  if (!channelId.value) return
  submitting.value = true
  error.value = ''
  redeemResult.value = null
  try {
    const redeemed = await runWithStepUp(() =>
      redeemOnChannel(channelId.value!, { code: redeemCode.value.trim(), confirm: true })
    )
    if (!redeemed) return
    redeemResult.value = redeemed
    notice.value = t('upstreamChannels.billing.redeemedNotice')
    redeemCode.value = ''
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.billing.redeemFailed'))
  } finally {
    submitting.value = false
  }
}

async function submitSubscription() {
  if (!channelId.value || isNewAPI.value) return
  submitting.value = true
  error.value = ''
  notice.value = ''
  try {
    const created = await runWithStepUp(() =>
      createChannelSubscription(channelId.value!, {
        plan_id: planId.value,
        payment_method: subscriptionMethod.value,
        confirm: true,
      })
    )
    if (!created) return
    launch.value = created
    notice.value = t('upstreamChannels.billing.subscriptionCreatedNotice')
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.billing.subscriptionFailed'))
  } finally {
    submitting.value = false
  }
}

watch(channelId, (nextId, prevId) => {
  if (nextId === prevId) return
  resetTransientState()
  if (isNewAPI.value) tab.value = 'redeem'
  void reload()
})
watch(tab, () => {
  launch.value = null
  error.value = ''
  confirmModal.open = false
  void reload()
})

onMounted(async () => {
  const list = await workspace.ensureChannels()
  if (!channelId.value && list.length) {
    if (list[0].site_kind === 'newapi') tab.value = 'redeem'
    workspace.selectChannel(list[0].id)
  } else if (channelId.value) {
    if (isNewAPI.value) tab.value = 'redeem'
    await reload()
  }
})
</script>

<template>
  <div class="flex flex-col gap-4">
    <PageToolbar>
      <template #left>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Select
            v-model="channelId"
            :options="channelOptions"
            :searchable="false"
            size="sm"
            class="min-w-48"
            :aria-label="t('upstreamChannels.common.upstream')"
          />
          <UBadge
            v-if="selectedChannel"
            :color="isNewAPI ? 'primary' : 'neutral'"
            :variant="isNewAPI ? 'soft' : 'subtle'"
            size="sm"
          >
            {{ isNewAPI ? t('upstreamChannels.siteKind.newapi') : t('upstreamChannels.siteKind.sub2api') }}
          </UBadge>
          <div class="flex items-center gap-1 rounded-xl border border-default p-1">
            <UButton
              v-for="option in visibleTabs"
              :key="option.value"
              size="xs"
              color="neutral"
              :variant="tab === option.value ? 'soft' : 'ghost'"
              :label="option.label"
              :data-test="`billing-tab-${option.value}`"
              @click="tab = option.value"
            />
          </div>
        </div>
      </template>
      <template #right>
        <UButton
          v-if="!isNewAPI"
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          :label="t('upstreamChannels.common.refresh')"
          :loading="loading"
          :disabled="!channelId"
          @click="reload"
        />
      </template>
    </PageToolbar>

    <UAlert
      v-if="!channelId"
      color="neutral"
      variant="subtle"
      icon="i-lucide-info"
      :title="t('upstreamChannels.billing.noChannelHint')"
    />
    <UAlert
      v-if="isNewAPI"
      color="neutral"
      variant="subtle"
      icon="i-lucide-sparkles"
      :title="t('upstreamChannels.billing.newApiInfoTitle')"
      :description="t('upstreamChannels.billing.newApiInfoDesc')"
      data-test="newapi-billing-hint"
    />
    <UAlert v-if="error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="error" />
    <UAlert v-if="notice" color="success" variant="subtle" icon="i-lucide-check-circle-2" :title="notice" />

    <UAlert
      v-if="launch"
      color="warning"
      variant="subtle"
      icon="i-lucide-external-link"
      :title="t('upstreamChannels.billing.paymentCreated')"
    >
      <div class="mt-1 space-y-1 text-sm">
        <p v-if="safeLaunchPayUrl" class="wrap-anywhere">
          <a :href="safeLaunchPayUrl" target="_blank" rel="noopener noreferrer" class="underline">{{ safeLaunchPayUrl }}</a>
        </p>
        <p v-if="launch.qr_code" class="wrap-anywhere text-xs">{{ t('upstreamChannels.billing.qrPayload') }}: {{ launch.qr_code }}</p>
        <p v-if="launch.expires_at" class="text-xs tabular-nums text-muted">
          {{ t('upstreamChannels.billing.expires') }}: {{ formatTime(launch.expires_at) }}
        </p>
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="t('upstreamChannels.common.hide')"
          @click="launch = null"
        />
      </div>
    </UAlert>

    <section v-if="tab === 'recharge' && !isNewAPI" class="card rounded-xl p-4">
      <h3 class="font-semibold">{{ t('upstreamChannels.billing.rechargeTitle') }}</h3>
      <p class="mt-1 text-xs tabular-nums text-muted">
        {{ t('upstreamChannels.billing.amountRange', { min: info?.min_amount ?? '—', max: info?.max_amount ?? '—' }) }}
        <span v-if="info?.help_text"> · {{ info.help_text }}</span>
      </p>
      <div class="mt-3 grid gap-3 sm:grid-cols-3">
        <label class="text-xs text-muted">
          {{ t('upstreamChannels.billing.amount') }}
          <UInput
            v-model.number="rechargeAmount"
            type="number"
            :min="info?.min_amount ?? 0"
            :max="info?.max_amount ?? undefined"
            step="0.01"
            class="mt-1 w-full"
          />
        </label>
        <div class="space-y-1">
          <span class="block text-xs text-muted">{{ t('upstreamChannels.billing.paymentMethod') }}</span>
          <Select
            v-model="rechargeMethod"
            :options="rechargeMethodOptions"
            :searchable="false"
            :aria-label="t('upstreamChannels.billing.paymentMethod')"
          />
        </div>
        <label class="mt-2 inline-flex items-center gap-2 text-sm sm:mt-6">
          <USwitch v-model="rechargeConfirm" />
          <span>{{ t('upstreamChannels.billing.confirmRealMoney') }}</span>
        </label>
      </div>
      <div class="mt-3 flex justify-end">
        <UButton
          :loading="submitting"
          :disabled="!rechargeConfirm || !channelId"
          :label="t('upstreamChannels.billing.createPayment')"
          @click="submitRecharge"
        />
      </div>
      <p class="mt-2 text-xs text-muted">{{ t('upstreamChannels.billing.rechargeNote') }}</p>
    </section>

    <section v-if="tab === 'redeem'" class="card rounded-xl p-4">
      <h3 class="font-semibold">{{ t('upstreamChannels.billing.redeemTitle') }}</h3>
      <div class="mt-3 grid gap-3 sm:grid-cols-3">
        <label class="text-xs text-muted sm:col-span-2">
          {{ t('upstreamChannels.billing.redeemCode') }}
          <UInput
            v-model="redeemCode"
            class="mt-1 w-full"
            autocomplete="off"
            :placeholder="t('upstreamChannels.billing.redeemPlaceholder')"
          />
        </label>
        <label class="mt-2 inline-flex items-center gap-2 text-sm sm:mt-6">
          <USwitch v-model="redeemConfirm" />
          <span>{{ t('upstreamChannels.billing.confirmRedeem') }}</span>
        </label>
      </div>
      <div class="mt-3 flex justify-end">
        <UButton
          :loading="submitting"
          :disabled="!redeemConfirm || !redeemCode.trim() || !channelId"
          :label="t('upstreamChannels.billing.redeemAction')"
          @click="submitRedeem"
        />
      </div>
      <div v-if="redeemResult" class="mt-3 rounded-xl border border-default p-3 text-sm">
        <p class="font-medium">{{ redeemResult.message || t('upstreamChannels.billing.redeemSucceeded') }}</p>
        <p class="mt-1 text-xs tabular-nums text-muted">
          {{ redeemResult.type }} · {{ isNewAPI ? `$${formatMoney(redeemResult.value)}` : redeemResult.value }}
          <span v-if="redeemResult.new_balance !== null && redeemResult.new_balance !== undefined">
            · {{ t('upstreamChannels.billing.newBalance') }}
            {{ isNewAPI ? `$${formatMoney(redeemResult.new_balance)}` : redeemResult.new_balance }}
          </span>
          <span v-if="redeemResult.group_name"> · {{ redeemResult.group_name }}</span>
          <span v-if="redeemResult.validity_days"> · {{ redeemResult.validity_days }} {{ t('upstreamChannels.common.days') }}</span>
        </p>
      </div>
    </section>

    <template v-if="tab === 'subscription' && !isNewAPI">
      <section class="card rounded-xl p-4">
        <h3 class="font-semibold">{{ t('upstreamChannels.billing.currentSubscription') }}</h3>
        <div v-if="usage.length" class="mt-3 space-y-3">
          <article v-for="item in usage" :key="item.id" class="rounded-xl border border-default p-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <p class="font-medium">{{ item.group_name || `#${item.id}` }}</p>
              <UBadge :color="item.status === 'active' ? 'success' : 'neutral'" size="sm" variant="subtle">{{ item.status }}</UBadge>
            </div>
            <p class="mt-1 text-xs tabular-nums text-muted">
              {{ t('upstreamChannels.billing.expires') }}: {{ item.expires_at ? formatTime(item.expires_at) : '—' }}
              <span v-if="item.expires_in_days">
                · {{ t('upstreamChannels.billing.remainingDays', { days: item.expires_in_days }) }}
              </span>
            </p>
            <div class="mt-2 grid gap-2 sm:grid-cols-3">
              <div v-for="window in windowsOf(item)" :key="window.label" class="rounded-lg border border-default p-2 text-xs">
                <p class="text-muted">{{ window.label }}</p>
                <p class="mt-1 tabular-nums">{{ formatMoney(window.value.used_usd) }} / {{ formatMoney(window.value.limit_usd) }}</p>
                <div class="mt-1 h-1.5 overflow-hidden rounded bg-elevated">
                  <div class="h-full bg-primary" :style="{ width: `${Math.min(100, Math.max(0, window.value.percentage))}%` }" />
                </div>
                <p class="mt-1 tabular-nums text-muted">
                  {{ t('upstreamChannels.billing.left') }} {{ formatMoney(window.value.remaining_usd) }}
                </p>
              </div>
            </div>
          </article>
        </div>
        <p v-else class="mt-2 text-sm text-muted">{{ t('upstreamChannels.billing.noSubscription') }}</p>
      </section>

      <section class="card rounded-xl p-4">
        <h3 class="font-semibold">{{ t('upstreamChannels.billing.buyRenew') }}</h3>
        <div v-if="subscriptionInfo?.plans?.length" class="mt-3 grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          <article v-for="plan in subscriptionInfo.plans" :key="plan.id" class="rounded-xl border border-default p-3">
            <p class="font-medium">{{ plan.name }}</p>
            <p class="mt-1 text-xs text-muted">{{ plan.description }}</p>
            <p class="mt-2 text-lg font-semibold tabular-nums">{{ plan.price }} {{ plan.currency }}</p>
            <p class="text-xs text-muted">{{ plan.validity }} · {{ plan.group_name }}</p>
            <ul v-if="plan.features?.length" class="mt-1 list-inside list-disc text-xs text-muted">
              <li v-for="feature in plan.features" :key="feature">{{ feature }}</li>
            </ul>
            <UButton class="mt-2" size="sm" :disabled="!channelId" :label="t('upstreamChannels.billing.choose')" @click="choosePlan(plan.id)" />
          </article>
        </div>
        <p v-else class="mt-2 text-sm text-muted">{{ t('upstreamChannels.billing.noPlans') }}</p>

        <div class="mt-4 grid gap-3 sm:grid-cols-3">
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.billing.plan') }}</span>
            <Select
              v-model="planId"
              :options="planOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.billing.plan')"
            />
          </div>
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.billing.paymentMethod') }}</span>
            <Select
              v-model="subscriptionMethod"
              :options="subscriptionMethodOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.billing.paymentMethod')"
            />
          </div>
          <label class="mt-2 inline-flex items-center gap-2 text-sm sm:mt-6">
            <USwitch v-model="subscriptionConfirm" />
            <span>{{ t('upstreamChannels.billing.confirmRealMoney') }}</span>
          </label>
        </div>
        <div class="mt-3 flex justify-end">
          <UButton
            :loading="submitting"
            :disabled="!subscriptionConfirm || !planId || !channelId"
            :label="t('upstreamChannels.billing.buyRenew')"
            @click="submitSubscription"
          />
        </div>
      </section>
    </template>

    <!-- 上游充值/兑换/订阅采购消耗或新增真实额度：走 step-up 2FA 弹窗 -->
    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import { sanitizePaymentPayUrl } from '@/components/payment/paymentFlow'
import {
  channelRechargeInfo,
  channelSubscriptionInfo,
  channelSubscriptionUsage,
  createChannelRecharge,
  createChannelSubscription,
  listChannels,
  redeemOnChannel,
  type UpstreamChannel,
  type UpstreamPaymentLaunch,
  type UpstreamRechargeInfo,
  type UpstreamRedeemResult,
  type UpstreamSubscriptionInfo,
  type UpstreamSubscriptionUsage,
  type UpstreamSubscriptionWindow,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const stepUp = useStepUp()

type BillingTab = 'recharge' | 'redeem' | 'subscription'
const tab = ref<BillingTab>('recharge')

const channels = ref<UpstreamChannel[]>([])
const channelId = ref<number | null>(null)
const loading = ref(false)
const submitting = ref(false)
const error = ref('')
const notice = ref('')
const launch = ref<UpstreamPaymentLaunch | null>(null)
const safeLaunchPayUrl = computed(() => sanitizePaymentPayUrl(launch.value?.pay_url))

const info = ref<UpstreamRechargeInfo | null>(null)
const rechargeAmount = ref(0)
const rechargeMethod = ref('')
const rechargeConfirm = ref(false)

const redeemCode = ref('')
const redeemConfirm = ref(false)
const redeemResult = ref<UpstreamRedeemResult | null>(null)

const subscriptionInfo = ref<UpstreamSubscriptionInfo | null>(null)
const usage = ref<UpstreamSubscriptionUsage[]>([])
const planId = ref('')
const subscriptionMethod = ref('')
const subscriptionConfirm = ref(false)

const selectedChannel = computed(() => channels.value.find(c => c.id === channelId.value) ?? null)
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
const planOptions = computed(() =>
  (subscriptionInfo.value?.plans ?? []).map(plan => ({
    label: `${plan.name} · ${plan.price} ${plan.currency}`,
    value: plan.id,
  }))
)

function formatTime(value?: string | null): string {
  return value ? new Date(value).toLocaleString() : '—'
}
function formatMoney(value?: number | null): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return value.toFixed(2)
}
function reason(err: unknown, fallback: string): string {
  const candidate = err as { message?: string }
  return candidate?.message || fallback
}
function windowsOf(item: UpstreamSubscriptionUsage): { label: string; value: UpstreamSubscriptionWindow }[] {
  const windows: { label: string; value: UpstreamSubscriptionWindow }[] = []
  if (item.daily) windows.push({ label: t('upstreamChannels.billing.daily'), value: item.daily })
  if (item.weekly) windows.push({ label: t('upstreamChannels.billing.weekly'), value: item.weekly })
  if (item.monthly) windows.push({ label: t('upstreamChannels.billing.monthly'), value: item.monthly })
  return windows
}

async function withStepUp<T>(action: () => Promise<T>): Promise<T | undefined> {
  try {
    return await stepUp.run(action)
  } catch (err) {
    if (isStepUpCancelled(err)) {
      notice.value = t('upstreamChannels.stepUp.cancelled')
      return undefined
    }
    if (isStepUpBlocked(err)) {
      error.value =
        stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('upstreamChannels.stepUp.adminApiKeyForbidden')
          : t('upstreamChannels.stepUp.totpRequired')
      return undefined
    }
    throw err
  }
}

async function loadChannels() {
  try {
    const result = await withStepUp(() => listChannels({ page: 1, pageSize: 100 }))
    if (!result) return
    channels.value = result.items ?? []
    if (!channelId.value && channels.value.length) {
      channelId.value = channels.value[0].id
      if (channels.value[0].site_kind === 'newapi') {
        tab.value = 'redeem'
      }
    }
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.loadFailed'))
  }
}

async function reload() {
  if (!channelId.value) return
  if (isNewAPI.value) {
    if (tab.value !== 'redeem') tab.value = 'redeem'
    error.value = ''
    return
  }
  loading.value = true
  error.value = ''
  try {
    if (tab.value === 'recharge') {
      const rechargeInfo = await withStepUp(() => channelRechargeInfo(channelId.value!))
      if (!rechargeInfo) return
      info.value = rechargeInfo
      rechargeAmount.value = info.value.min_amount || 0
      rechargeMethod.value = info.value.methods?.[0]?.type ?? ''
    } else if (tab.value === 'subscription') {
      const billing = await withStepUp(() =>
        Promise.all([channelSubscriptionInfo(channelId.value!), channelSubscriptionUsage(channelId.value!)])
      )
      if (!billing) return
      const [subInfo, subUsage] = billing
      subscriptionInfo.value = subInfo
      usage.value = subUsage.items ?? []
      subscriptionMethod.value = subInfo.methods?.[0]?.type ?? ''
      if (!planId.value && subInfo.plans?.length) planId.value = subInfo.plans[0].id
    }
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.billing.loadFailed'))
  } finally {
    loading.value = false
  }
}

function choosePlan(id: string) {
  planId.value = id
  subscriptionConfirm.value = false
}

async function submitRecharge() {
  if (!channelId.value || isNewAPI.value) return
  submitting.value = true
  error.value = ''
  notice.value = ''
  try {
    const created = await withStepUp(() =>
      createChannelRecharge(channelId.value!, {
        amount: rechargeAmount.value,
        payment_method: rechargeMethod.value,
        confirm: true,
      })
    )
    if (!created) return
    launch.value = created
    notice.value = t('upstreamChannels.billing.paymentCreatedNotice')
    rechargeConfirm.value = false
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.billing.rechargeFailed'))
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
    const redeemed = await withStepUp(() =>
      redeemOnChannel(channelId.value!, { code: redeemCode.value.trim(), confirm: true })
    )
    if (!redeemed) return
    redeemResult.value = redeemed
    notice.value = t('upstreamChannels.billing.redeemedNotice')
    redeemConfirm.value = false
    redeemCode.value = ''
    if (!isNewAPI.value && tab.value === 'subscription') await reload()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.billing.redeemFailed'))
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
    const created = await withStepUp(() =>
      createChannelSubscription(channelId.value!, {
        plan_id: planId.value,
        payment_method: subscriptionMethod.value,
        confirm: true,
      })
    )
    if (!created) return
    launch.value = created
    notice.value = t('upstreamChannels.billing.subscriptionCreatedNotice')
    subscriptionConfirm.value = false
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.billing.subscriptionFailed'))
  } finally {
    submitting.value = false
  }
}

watch(channelId, () => {
  launch.value = null
  redeemResult.value = null
  if (isNewAPI.value) {
    tab.value = 'redeem'
  }
  void reload()
})
watch(tab, () => {
  launch.value = null
  void reload()
})

onMounted(async () => {
  await loadChannels()
  await reload()
})
</script>

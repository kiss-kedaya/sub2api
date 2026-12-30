<template>
  <UPopover
    :open="open"
    :content="popoverContent"
    :ui="{ content: 'z-50 max-w-[calc(100vw-1rem)]' }"
    @update:open="onOpenChange"
  >
    <button
      v-if="variant === 'table'"
      ref="triggerBtn"
      type="button"
      class="group -mx-1.5 -my-1 inline-flex max-w-full flex-col items-end rounded-lg px-1.5 py-1 text-right transition-colors hover:bg-elevated/80 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
      :aria-label="t('subsiteAdmin.users.funding.summaryTriggerAria', { email: user.email })"
      :data-testid="`user-funding-trigger-${user.id}`"
      @pointerdown="onTriggerPointerDown"
      @pointercancel="pinPending = false"
      @pointerenter="onTriggerPointerEnter"
      @pointerleave="onTriggerPointerLeave"
    >
      <span class="inline-flex items-center gap-1">
        <span
          :class="[
            'amount font-mono tabular-nums',
            breakdown.total_funded > 0 ? 'text-highlighted' : 'text-dimmed',
          ]"
          :data-testid="`user-total-funded-${user.id}`"
        >
          {{ formatSubsiteUsd(breakdown.total_funded) }}
        </span>
        <UIcon
          name="i-kubai-info"
          class="size-3.5 shrink-0 text-dimmed transition-colors group-hover:text-primary"
        />
      </span>
      <span
        v-if="visibleHints.length > 0"
        class="mt-0.5 flex flex-col items-end gap-0.5 text-[11px] leading-tight tabular-nums 2xl:flex-row 2xl:flex-wrap 2xl:items-center 2xl:justify-end 2xl:gap-x-1.5"
        :data-testid="`user-funding-hints-${user.id}`"
      >
        <span
          v-for="hint in visibleHints"
          :key="hint.key"
          :class="['whitespace-nowrap', hint.toneClass]"
        >
          {{ hint.label }} {{ hint.amount }}
        </span>
        <span
          v-if="extraHintCount > 0"
          class="rounded bg-elevated px-1 py-px text-[10px] font-medium text-muted"
        >
          +{{ extraHintCount }}
        </span>
      </span>
    </button>

    <button
      v-else
      ref="triggerBtn"
      type="button"
      class="group flex w-full min-w-0 flex-col items-start rounded-lg text-left transition-colors hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
      :aria-label="t('subsiteAdmin.users.funding.summaryTriggerAria', { email: user.email })"
      :data-testid="`mobile-user-funding-trigger-${user.id}`"
    >
      <span class="inline-flex max-w-full items-center gap-1 text-[11px] text-muted">
        <span class="truncate">{{ t('subsiteAdmin.users.columns.funded') }}</span>
        <UIcon name="i-kubai-info" class="size-3 shrink-0 text-dimmed group-hover:text-primary" />
      </span>
      <span
        :class="[
          'mt-0.5 max-w-full truncate font-mono text-sm font-semibold tabular-nums',
          breakdown.total_funded > 0 ? 'text-highlighted' : 'text-dimmed',
        ]"
        :data-testid="`mobile-user-total-funded-${user.id}`"
      >
        {{ formatSubsiteUsd(breakdown.total_funded, 2) }}
      </span>
      <span
        v-if="visibleHints.length > 0"
        class="mt-0.5 max-w-full truncate text-[10px] tabular-nums text-muted"
      >
        {{ visibleHints.map((h) => `${h.label} ${h.amount}`).join(' · ') }}
      </span>
    </button>

    <template #content>
      <div
        class="w-72 max-w-[calc(100vw-2rem)] p-3.5 text-xs text-default"
        :data-testid="`user-funding-popover-${user.id}`"
        @pointerenter="onContentPointerEnter"
        @pointerleave="onContentPointerLeave"
      >
        <div class="flex items-center justify-between gap-2 border-b border-default pb-2">
          <div class="flex min-w-0 items-center gap-1.5">
            <span class="truncate font-semibold text-highlighted">
              {{ t('subsiteAdmin.users.funding.title') }}
            </span>
            <span class="shrink-0 rounded bg-elevated px-1.5 py-0.5 font-mono text-[10px] tabular-nums text-muted">
              #{{ user.id }}
            </span>
          </div>
          <UButton
            color="neutral"
            variant="ghost"
            size="xs"
            icon="i-kubai-x"
            square
            :aria-label="t('common.close')"
            :data-testid="`user-funding-close-${user.id}`"
            @click.stop="closePopover"
          />
        </div>

        <dl class="mt-2.5 space-y-1.5">
          <div class="flex items-center justify-between gap-3">
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.ownerTransferIn') }}</dt>
            <dd
              :class="[
                'font-mono tabular-nums',
                breakdown.owner_transfer_in > 0 ? 'font-medium text-primary' : 'text-muted',
              ]"
              :data-testid="`user-funding-transfer-${user.id}`"
            >
              {{ formatSubsiteUsd(breakdown.owner_transfer_in) }}
            </dd>
          </div>
          <div class="flex items-center justify-between gap-3">
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.userRecharged') }}</dt>
            <dd
              :class="[
                'font-mono tabular-nums',
                breakdown.user_recharged > 0 ? 'font-medium text-success' : 'text-muted',
              ]"
              :data-testid="`user-funding-recharged-${user.id}`"
            >
              {{ formatSubsiteUsd(breakdown.user_recharged) }}
            </dd>
          </div>
          <div
            v-if="breakdown.refunded_amount > 0"
            class="flex items-center justify-between gap-3"
            :data-testid="`user-funding-refunded-row-${user.id}`"
          >
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.refundedAmount') }}</dt>
            <dd
              class="font-mono font-medium tabular-nums text-error"
              :data-testid="`user-funding-refunded-${user.id}`"
            >
              -{{ formatSubsiteUsd(breakdown.refunded_amount) }}
            </dd>
          </div>
          <div class="flex items-center justify-between gap-3">
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.ownerRedeemIn') }}</dt>
            <dd
              :class="[
                'font-mono tabular-nums',
                breakdown.owner_redeem_in > 0 ? 'font-medium text-highlighted' : 'text-muted',
              ]"
              :data-testid="`user-funding-redeem-${user.id}`"
            >
              {{ formatSubsiteUsd(breakdown.owner_redeem_in) }}
            </dd>
          </div>
          <div
            v-if="breakdown.owner_clawback_out > 0"
            class="flex items-center justify-between gap-3"
            :data-testid="`user-funding-clawback-row-${user.id}`"
          >
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.ownerClawbackOut') }}</dt>
            <dd
              class="font-mono font-medium tabular-nums text-warning"
              :data-testid="`user-funding-clawback-${user.id}`"
            >
              -{{ formatSubsiteUsd(breakdown.owner_clawback_out) }}
            </dd>
          </div>
          <div class="flex items-center justify-between gap-3 border-t border-dashed border-default pt-1.5">
            <dt class="font-medium text-highlighted">{{ t('subsiteAdmin.users.funding.totalFunded') }}</dt>
            <dd
              class="font-mono font-semibold tabular-nums text-highlighted"
              :data-testid="`user-funding-total-${user.id}`"
            >
              {{ formatSubsiteUsd(breakdown.total_funded) }}
            </dd>
          </div>
        </dl>

        <dl class="mt-2.5 space-y-1.5 rounded-lg bg-elevated/60 px-2.5 py-2">
          <div class="flex items-center justify-between gap-3">
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.currentBalance') }}</dt>
            <dd
              :class="[
                'font-mono font-medium tabular-nums',
                user.balance > 0 ? 'text-success' : 'text-highlighted',
              ]"
              :data-testid="`user-funding-balance-${user.id}`"
            >
              {{ formatSubsiteUsd(user.balance) }}
            </dd>
          </div>
          <div class="flex items-center justify-between gap-3">
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.totalSpent') }}</dt>
            <dd
              class="font-mono tabular-nums text-highlighted"
              :data-testid="`user-funding-spent-${user.id}`"
            >
              {{ formatSubsiteUsd(user.total_spent) }}
            </dd>
          </div>
          <div class="flex items-start justify-between gap-3">
            <dt class="text-muted">
              <span>{{ t('subsiteAdmin.users.funding.refundableAmount') }}</span>
              <span
                v-if="showOwnerNetFundedHint"
                class="mt-0.5 block text-[10px] text-dimmed"
                :data-testid="`user-funding-net-hint-${user.id}`"
              >
                {{
                  t('subsiteAdmin.users.funding.ownerNetFundedHint', {
                    amount: formatSubsiteUsd(breakdown.owner_net_funded, 2),
                  })
                }}
              </span>
            </dt>
            <dd
              :class="[
                'font-mono font-semibold tabular-nums',
                refundableAmount > 0 ? 'text-primary' : 'text-muted',
              ]"
              :data-testid="`user-funding-refundable-${user.id}`"
            >
              {{ formatSubsiteUsd(refundableAmount) }}
            </dd>
          </div>
          <div
            v-if="bonusBalance > 0"
            class="flex items-center justify-between gap-3"
            :data-testid="`user-funding-bonus-row-${user.id}`"
          >
            <dt class="text-muted">{{ t('subsiteAdmin.users.funding.bonusBalance') }}</dt>
            <dd class="font-mono font-medium tabular-nums text-warning">
              {{ formatSubsiteUsd(bonusBalance) }}
            </dd>
          </div>
        </dl>

        <p class="mt-2.5 text-[11px] leading-relaxed text-dimmed">
          {{ t('subsiteAdmin.users.funding.spentAuthorityNote') }}
        </p>
      </div>
    </template>
  </UPopover>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SubsiteDownstreamUser, SubsiteUserFundingBreakdown } from '@/api/subsiteAdmin'
import { formatSubsiteUsd } from '@/utils/subsiteFormat'

const props = withDefaults(
  defineProps<{
    user: SubsiteDownstreamUser
    variant?: 'table' | 'mobile'
  }>(),
  {
    variant: 'table',
  },
)

const { t } = useI18n()

const open = ref(false)
const pinned = ref(false)
const pinPending = ref(false)
const suppressCloseAutoFocus = ref(false)
const triggerBtn = ref<HTMLButtonElement | null>(null)
let openTimer: ReturnType<typeof setTimeout> | null = null
let closeTimer: ReturnType<typeof setTimeout> | null = null

const popoverContent = computed(() => ({
  side: 'bottom' as const,
  align: (props.variant === 'table' ? 'end' : 'start') as 'end' | 'start',
  collisionPadding: 8,
  // Hover-only previews must not steal keyboard focus from search/filter inputs;
  // explicit click/keyboard activation (pinned) retains normal focus management.
  onOpenAutoFocus: (event: Event) => {
    if (!pinned.value) {
      event.preventDefault()
    }
  },
  onCloseAutoFocus: (event: Event) => {
    if (suppressCloseAutoFocus.value) {
      event.preventDefault()
    }
    suppressCloseAutoFocus.value = false
  },
}))

function clearTimers() {
  if (openTimer) {
    clearTimeout(openTimer)
    openTimer = null
  }
  if (closeTimer) {
    clearTimeout(closeTimer)
    closeTimer = null
  }
}

function sanitizeAmount(val: unknown): number {
  const n = Number(val ?? 0)
  if (!Number.isFinite(n) || n <= 0) return 0
  return n
}

const breakdown = computed<SubsiteUserFundingBreakdown & { refunded_amount: number }>(() => {
  const raw = props.user.funding_breakdown
  if (raw) {
    return {
      owner_transfer_in: sanitizeAmount(raw.owner_transfer_in),
      owner_redeem_in: sanitizeAmount(raw.owner_redeem_in),
      owner_clawback_out: sanitizeAmount(raw.owner_clawback_out),
      owner_net_funded: sanitizeAmount(raw.owner_net_funded),
      user_recharged: sanitizeAmount(raw.user_recharged),
      refunded_amount: sanitizeAmount(raw.refunded_amount ?? props.user.refunded_amount),
      total_funded: sanitizeAmount(raw.total_funded),
    }
  }
  const fallbackRecharged = sanitizeAmount(props.user.total_recharged)
  return {
    owner_transfer_in: 0,
    owner_redeem_in: 0,
    owner_clawback_out: 0,
    owner_net_funded: sanitizeAmount(props.user.owner_net_funded),
    user_recharged: fallbackRecharged,
    refunded_amount: sanitizeAmount(props.user.refunded_amount),
    total_funded: fallbackRecharged,
  }
})

const refundableAmount = computed(() => {
  if (typeof props.user.max_refundable_clawback === 'number') {
    return sanitizeAmount(props.user.max_refundable_clawback)
  }
  return breakdown.value.owner_net_funded
})

const bonusBalance = computed(() => sanitizeAmount(props.user.bonus_balance))

const showOwnerNetFundedHint = computed(
  () => breakdown.value.owner_net_funded > refundableAmount.value + 1e-6,
)

interface InlineHint {
  key: string
  label: string
  amount: string
  toneClass: string
}

const allHints = computed<InlineHint[]>(() => {
  const list: InlineHint[] = []
  const fb = breakdown.value
  if (fb.owner_transfer_in > 0) {
    list.push({
      key: 'transfer',
      label: t('subsiteAdmin.users.funding.shortTransfer'),
      amount: formatSubsiteUsd(fb.owner_transfer_in, 2),
      toneClass: 'text-primary',
    })
  }
  if (fb.user_recharged > 0) {
    list.push({
      key: 'recharged',
      label: t('subsiteAdmin.users.funding.shortRecharged'),
      amount: formatSubsiteUsd(fb.user_recharged, 2),
      toneClass: 'text-success',
    })
  }
  if (fb.refunded_amount > 0) {
    list.push({
      key: 'refunded',
      label: t('subsiteAdmin.users.funding.shortRefunded'),
      amount: `-${formatSubsiteUsd(fb.refunded_amount, 2)}`,
      toneClass: 'text-error',
    })
  }
  if (fb.owner_redeem_in > 0) {
    list.push({
      key: 'redeem',
      label: t('subsiteAdmin.users.funding.shortRedeem'),
      amount: formatSubsiteUsd(fb.owner_redeem_in, 2),
      toneClass: 'text-muted',
    })
  }
  if (fb.owner_clawback_out > 0) {
    list.push({
      key: 'clawback',
      label: t('subsiteAdmin.users.funding.shortClawback'),
      amount: `-${formatSubsiteUsd(fb.owner_clawback_out, 2)}`,
      toneClass: 'text-warning',
    })
  }
  return list
})

const visibleHints = computed(() => allHints.value.slice(0, 2))
const extraHintCount = computed(() => Math.max(0, allHints.value.length - 2))

function onTriggerPointerDown(event: PointerEvent) {
  // When opened via hover (not yet pinned), clicking the PopoverTrigger emits
  // update:open(false); mark pinPending so onOpenChange pins it open instead of closing.
  if (event.pointerType === 'mouse' && open.value && !pinned.value) {
    clearTimers()
    pinPending.value = true
  }
}

function closePopover() {
  clearTimers()
  pinPending.value = false
  suppressCloseAutoFocus.value = false
  open.value = false
  pinned.value = false
  triggerBtn.value?.focus()
}

function onOpenChange(next: boolean) {
  clearTimers()
  if (!next && pinPending.value) {
    pinPending.value = false
    suppressCloseAutoFocus.value = false
    pinned.value = true
    open.value = true
    return
  }
  const wasPinned = pinned.value
  pinPending.value = false
  suppressCloseAutoFocus.value = !next && !wasPinned
  open.value = next
  pinned.value = next
}

function onTriggerPointerEnter(event: PointerEvent) {
  if (event.pointerType !== 'mouse' || pinned.value) return
  clearTimers()
  openTimer = setTimeout(() => {
    suppressCloseAutoFocus.value = true
    open.value = true
  }, 120)
}

function onTriggerPointerLeave(event: PointerEvent) {
  pinPending.value = false
  if (event.pointerType !== 'mouse' || pinned.value) return
  clearTimers()
  closeTimer = setTimeout(() => {
    if (!pinned.value) {
      suppressCloseAutoFocus.value = true
      open.value = false
    }
  }, 160)
}

function onContentPointerEnter(event: PointerEvent) {
  if (event.pointerType !== 'mouse') return
  if (closeTimer) {
    clearTimeout(closeTimer)
    closeTimer = null
  }
}

function onContentPointerLeave(event: PointerEvent) {
  if (event.pointerType !== 'mouse' || pinned.value) return
  clearTimers()
  closeTimer = setTimeout(() => {
    if (!pinned.value) {
      suppressCloseAutoFocus.value = true
      open.value = false
    }
  }, 160)
}

onBeforeUnmount(() => {
  clearTimers()
})
</script>

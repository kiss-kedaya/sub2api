<template>
  <div :class="isAdmin ? 'min-w-0 max-w-xs space-y-1 whitespace-normal' : 'space-y-1'">
    <template v-if="row.payout_method === 'usdt'">
      <div :class="['flex flex-wrap items-center gap-1.5', isAdmin ? '' : 'max-md:justify-end']">
        <UBadge
          :color="isAdmin ? 'primary' : 'info'"
          variant="subtle"
          size="xs"
          :class="
            isAdmin
              ? 'font-mono uppercase'
              : 'font-mono font-semibold uppercase ring-1 ring-inset ring-sky-500/25 dark:bg-sky-400/18 dark:text-sky-200 dark:ring-sky-400/35'
          "
        >
          USDT · {{ networkDisplay }}
        </UBadge>
        <span
          v-if="row.snapshot_usdt_label"
          :class="isAdmin ? 'text-xs text-muted wrap-anywhere' : 'text-[11px] text-muted'"
        >
          {{ row.snapshot_usdt_label }}
        </span>
      </div>
      <div
        v-if="row.snapshot_usdt_address"
        :class="
          isAdmin
            ? 'inline-flex max-w-full items-center gap-1'
            : 'flex items-center gap-1 max-md:justify-end'
        "
      >
        <component
          :is="isAdmin ? 'code' : 'span'"
          class="font-mono text-xs text-default"
          :title="row.snapshot_usdt_address"
        >
          {{ maskedAddress }}
        </component>
        <button
          type="button"
          :class="
            isAdmin
              ? 'inline-flex size-5 shrink-0 items-center justify-center rounded-md text-dimmed transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-primary'
              : 'inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 text-muted hover:text-primary'
          "
          :title="copyAddressLabel"
          :aria-label="copyAddressLabel"
          :data-testid="
            isAdmin ? `admin-withdrawal-copy-addr-${row.id}` : `copy-snapshot-addr-${row.id}`
          "
          @click.stop="emit('copy-address', row.snapshot_usdt_address, copyFeedbackKey)"
        >
          <UIcon
            :name="copiedKey === copyFeedbackKey ? 'i-lucide-check' : 'i-lucide-copy'"
            :class="[isAdmin ? 'size-3' : 'size-3.5', copiedKey === copyFeedbackKey ? 'text-success' : '']"
          />
        </button>
      </div>
    </template>

    <template v-else>
      <div :class="['flex flex-wrap items-center gap-1.5', isAdmin ? '' : 'max-md:justify-end']">
        <UBadge
          color="info"
          variant="subtle"
          size="xs"
          :icon="isAdmin ? 'i-lucide-qr-code' : undefined"
        >
          {{
            isAdmin
              ? t('admin.subsites.withdrawals.methods.alipay')
              : t('subsiteAdmin.finance.withdrawals.history.methodAlipay')
          }}
        </UBadge>
        <UButton
          v-if="isAdmin && row.has_snapshot_alipay_qr"
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-lucide-scan-line"
          :label="t('admin.subsites.withdrawals.actions.scanOrView')"
          :data-testid="`admin-withdrawal-scan-qr-${row.id}`"
          @click.stop="emit('view-qr')"
        />
        <span
          v-if="!isAdmin && row.snapshot_alipay_account_name"
          class="text-xs text-default"
        >
          {{ row.snapshot_alipay_account_name }}
        </span>
      </div>
      <div v-if="isAdmin" class="text-xs text-muted wrap-anywhere">
        {{
          row.snapshot_alipay_account_name ||
          t('admin.subsites.withdrawals.modal.alipayRecipientFallback')
        }}
      </div>
      <div v-else-if="row.has_snapshot_alipay_qr" class="flex max-md:justify-end">
        <UButton
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-qr-code"
          :label="t('subsiteAdmin.finance.withdrawals.history.viewQrSnapshot')"
          :data-testid="`view-withdrawal-qr-${row.id}`"
          @click="emit('view-qr')"
        />
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { shortenPayoutAddress, withdrawalNetworkLabel } from '@/utils/withdrawalFormat'

export interface WithdrawalPayoutRowLike {
  id: number
  payout_method: string
  snapshot_usdt_network?: string | null
  snapshot_usdt_label?: string | null
  snapshot_usdt_address?: string | null
  snapshot_alipay_account_name?: string | null
  has_snapshot_alipay_qr?: boolean
}

const props = defineProps<{
  scope: 'admin' | 'subsite'
  row: WithdrawalPayoutRowLike
  copiedKey: string
}>()

const emit = defineEmits<{
  (e: 'copy-address', address: string, feedbackKey: string): void
  (e: 'view-qr'): void
}>()

const { t } = useI18n()
const isAdmin = computed(() => props.scope === 'admin')
const copyFeedbackKey = computed(() => `addr-${props.row.id}`)

const networkDisplay = computed(() =>
  isAdmin.value
    ? withdrawalNetworkLabel(t, 'admin.subsites.withdrawals.networks', props.row.snapshot_usdt_network, 'USDT')
    : withdrawalNetworkLabel(t, 'subsiteAdmin.finance.withdrawals.networks', props.row.snapshot_usdt_network, '—'),
)

const maskedAddress = computed(() => {
  const addr = props.row.snapshot_usdt_address || ''
  return isAdmin.value
    ? shortenPayoutAddress(addr, 8, 8, 2)
    : shortenPayoutAddress(addr, 8, 6, 3)
})

const copyAddressLabel = computed(() =>
  isAdmin.value
    ? t('admin.subsites.withdrawals.actions.copyAddress')
    : t('subsiteAdmin.finance.withdrawals.payoutSection.copyAddress'),
)
</script>

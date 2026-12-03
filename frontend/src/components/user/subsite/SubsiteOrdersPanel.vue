<template>
  <div class="space-y-4" data-testid="subsite-panel-orders">
    <div class="surface-card overflow-hidden">
      <!-- Filter & Refresh Toolbar -->
      <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
        <SearchInput
          v-model="query.search"
          class="min-w-0 flex-1 sm:min-w-56"
          :placeholder="t('subsiteAdmin.finance.ordersSearchPlaceholder')"
          data-testid="subsite-orders-search"
          @search="handleFilterChange"
        />
        <div class="w-full sm:w-44">
          <Select
            v-model="query.status"
            :options="statusFilterOptions"
            :searchable="false"
            data-testid="subsite-orders-status-filter"
            @update:model-value="handleFilterChange"
          />
        </div>
        <div class="w-full sm:w-44">
          <Select
            v-model="query.payment_type"
            :options="paymentTypeFilterOptions"
            :searchable="false"
            data-testid="subsite-orders-payment-type-filter"
            @update:model-value="handleFilterChange"
          />
        </div>
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          square
          class="max-sm:w-full max-sm:justify-center sm:shrink-0"
          :disabled="loading"
          :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          data-testid="subsite-orders-refresh"
          @click="refresh"
        />
      </div>

      <!-- Orders Table + Responsive Mobile Cards -->
      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="columns"
          :data="orders"
          :loading="loading"
          :sticky-actions-column="false"
          row-key="id"
        >
          <template #cell-id="{ row }">
            <div class="inline-flex items-center gap-1">
              <span class="font-mono text-xs tabular-nums text-highlighted">#{{ row.id }}</span>
              <button
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.id')"
                :aria-label="t('subsiteAdmin.copy.id')"
                :data-testid="`copy-order-id-${row.id}`"
                @click.stop="copyValue(String(row.id))"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
          </template>

          <template #cell-out_trade_no="{ row }">
            <div class="flex max-w-xs items-center gap-1 whitespace-normal break-words max-md:justify-end">
              <code class="font-mono text-xs text-highlighted wrap-anywhere">{{ row.out_trade_no }}</code>
              <button
                v-if="row.out_trade_no"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.orderNo')"
                :aria-label="t('subsiteAdmin.copy.orderNo')"
                :data-testid="`copy-order-no-${row.id}`"
                @click.stop="copyValue(row.out_trade_no)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
          </template>

          <template #cell-user="{ row }">
            <div class="space-y-0.5 text-xs">
              <div class="flex items-center gap-1 whitespace-normal break-words text-default wrap-anywhere max-md:justify-end">
                <span>{{ row.user_email || row.user_name || `#${row.user_id}` }}</span>
                <button
                  v-if="row.user_email"
                  type="button"
                  class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.email')"
                  :aria-label="t('subsiteAdmin.copy.email')"
                  :data-testid="`copy-order-email-${row.id}`"
                  @click.stop="copyValue(row.user_email)"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
              <div class="font-mono text-[11px] tabular-nums text-dimmed">#{{ row.user_id }}</div>
            </div>
          </template>

          <template #cell-amount="{ row }">
            <div class="space-y-0.5 text-right text-xs">
              <div class="font-semibold tabular-nums text-highlighted">
                {{ formatSubsiteUsd(row.amount) }}
              </div>
              <div
                v-if="settledRefundAmount(row) > 0"
                class="tabular-nums text-error"
              >
                -{{ formatSubsiteUsd(settledRefundAmount(row)) }}
              </div>
              <div
                v-if="Number(row.subsite_commission_reversed || 0) > 0"
                class="tabular-nums text-warning"
                :data-testid="`order-commission-reversed-${row.id}`"
              >
                {{ t('subsiteAdmin.finance.ordersCommissionReversedBadge', { amount: formatSubsiteUsd(row.subsite_commission_reversed) }) }}
              </div>
            </div>
          </template>

          <template #cell-pay_amount="{ row }">
            <div class="text-right text-xs tabular-nums">
              <span class="font-medium text-default">
                {{ currencySymbol(row.currency) }}{{ Number(row.pay_amount || 0).toFixed(2) }}
              </span>
              <div v-if="Number(row.fee_rate || 0) > 0" class="text-[11px] text-dimmed">
                {{ t('payment.orders.fee') }} {{ row.fee_rate }}%
              </div>
            </div>
          </template>

          <template #cell-payment_type="{ row }">
            <span class="text-xs text-muted">{{ paymentTypeLabel(row.payment_type) }}</span>
          </template>

          <template #cell-status="{ row }">
            <div class="flex flex-wrap items-center gap-1 max-md:justify-end">
              <OrderStatusBadge :status="(row.status as OrderStatus)" />
              <UBadge
                v-if="hasRejectedMarker(row)"
                color="neutral"
                variant="subtle"
                size="xs"
                :label="t('subsiteAdmin.finance.ordersRefundRejectedBadge')"
                :data-testid="`order-refund-rejected-badge-${row.id}`"
              />
            </div>
          </template>

          <template #cell-created_at="{ row }">
            <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex flex-wrap items-center justify-end gap-1">
              <AdminRowAction
                :label="t('common.view')"
                icon="eye"
                :data-testid="`view-order-${row.id}`"
                @click="openDetailDialog(row)"
              />
              <template v-if="row.status === 'REFUND_REQUESTED'">
                <UBadge
                  color="warning"
                  variant="subtle"
                  size="xs"
                  class="tabular-nums"
                  :label="
                    Number(row.refund_amount || 0) > 0
                      ? `${t('subsiteAdmin.finance.ordersRefundRequestedBadge')} · ${formatSubsiteUsd(row.refund_amount)}`
                      : t('subsiteAdmin.finance.ordersRefundRequestedBadge')
                  "
                  :data-testid="`order-refund-requested-badge-${row.id}`"
                />
              </template>
              <UButton
                v-else-if="canRequestRefund(row)"
                color="warning"
                variant="ghost"
                size="xs"
                icon="i-lucide-rotate-ccw"
                class="max-sm:min-h-11 pointer-coarse:min-h-11"
                :disabled="readOnly"
                :label="t('subsiteAdmin.finance.ordersRequestRefund')"
                :data-testid="`request-refund-order-${row.id}`"
                @click="openRefundRequestDialog(row)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState
              icon="i-lucide-shopping-bag"
              :title="t('subsiteAdmin.finance.ordersEmpty')"
            >
              <template v-if="hasActiveFilters" #action>
                <UButton
                  size="sm"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-rotate-ccw"
                  :label="t('subsiteAdmin.finance.ordersResetFilters')"
                  data-testid="subsite-orders-reset-filters"
                  @click="resetFilters"
                />
              </template>
            </EmptyState>
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="total > 0"
        :page="query.page"
        :total="total"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Order Detail Dialog -->
    <BaseDialog
      :show="detailDialogOpen"
      :title="t('subsiteAdmin.finance.ordersDetailTitle')"
      width="wide"
      @close="closeDetailDialog"
    >
      <div v-if="detailOrder" class="space-y-4" data-testid="subsite-order-detail-dialog">
        <div v-if="detailLoading" class="text-xs text-muted">
          {{ t('subsiteAdmin.finance.ordersDetailLoading') }}
        </div>

        <UAlert
          v-if="detailRejectionInfo"
          color="warning"
          variant="subtle"
          icon="i-lucide-circle-x"
          :title="t('subsiteAdmin.finance.ordersRefundRejectedAlertTitle')"
          data-testid="order-refund-rejected-alert"
        >
          <template #description>
            <p v-if="detailRejectionInfo.reason" class="wrap-anywhere">{{ detailRejectionInfo.reason }}</p>
            <p v-if="detailRejectionInfo.rejectedAt" class="mt-0.5 text-xs tabular-nums opacity-80">
              {{ formatSubsiteDateTime(detailRejectionInfo.rejectedAt) }}
            </p>
          </template>
        </UAlert>

        <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.orderId') }}</dt>
            <dd class="mt-0.5 flex items-center gap-1.5 font-mono font-medium tabular-nums text-highlighted">
              <span>#{{ detailOrder.id }}</span>
              <button
                type="button"
                class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.id')"
                :aria-label="t('subsiteAdmin.copy.id')"
                data-testid="detail-copy-order-id"
                @click="copyValue(String(detailOrder.id))"
              >
                <Icon name="copy" size="xs" />
              </button>
            </dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.orderNo') }}</dt>
            <dd class="mt-0.5 flex items-center gap-1.5 font-mono font-medium text-highlighted wrap-anywhere">
              <span>{{ detailOrder.out_trade_no }}</span>
              <button
                v-if="detailOrder.out_trade_no"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.orderNo')"
                :aria-label="t('subsiteAdmin.copy.orderNo')"
                data-testid="detail-copy-order-no"
                @click="copyValue(detailOrder.out_trade_no)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.status') }}</dt>
            <dd class="mt-0.5"><OrderStatusBadge :status="(detailOrder.status as OrderStatus)" /></dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.admin.orderType') }}</dt>
            <dd class="mt-0.5 text-default">{{ orderTypeLabel(detailOrder.order_type) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersColumns.user') }}</dt>
            <dd class="mt-0.5 flex items-center gap-1.5 text-default wrap-anywhere">
              <span>{{ detailOrder.user_email || detailOrder.user_name || `#${detailOrder.user_id}` }}</span>
              <span class="font-mono text-xs text-dimmed">#{{ detailOrder.user_id }}</span>
              <button
                v-if="detailOrder.user_email"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.email')"
                :aria-label="t('subsiteAdmin.copy.email')"
                data-testid="detail-copy-order-email"
                @click="copyValue(detailOrder.user_email)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </dd>
          </div>
          <div v-if="detailUserBalance != null">
            <dt class="text-xs text-muted">{{ t('payment.admin.userBalance') }}</dt>
            <dd class="mt-0.5 font-semibold tabular-nums text-highlighted">{{ formatSubsiteUsd(detailUserBalance) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.creditedAmount') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-highlighted">{{ formatSubsiteUsd(detailOrder.amount) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.payAmount') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-highlighted">
              {{ currencySymbol(detailOrder.currency) }}{{ Number(detailOrder.pay_amount || 0).toFixed(2) }}
            </dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.paymentMethod') }}</dt>
            <dd class="mt-0.5 text-default">{{ paymentTypeLabel(detailOrder.payment_type) }}</dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.admin.feeRate') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ Number(detailOrder.fee_rate || 0) }}%</dd>
          </div>
          <div>
            <dt class="text-xs text-muted">{{ t('payment.orders.createdAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.created_at) }}</dd>
          </div>
          <div v-if="detailOrder.paid_at">
            <dt class="text-xs text-muted">{{ t('payment.admin.paidAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.paid_at) }}</dd>
          </div>
          <div v-if="detailOrder.completed_at">
            <dt class="text-xs text-muted">{{ t('payment.admin.completedAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.completed_at) }}</dd>
          </div>
          <div v-if="detailOrder.expires_at">
            <dt class="text-xs text-muted">{{ t('payment.admin.expiresAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.expires_at) }}</dd>
          </div>
        </dl>

        <!-- Refund Summary -->
        <template
          v-if="
            settledRefundAmount(detailOrder) > 0 ||
            detailOrder.refund_reason ||
            detailOrder.failed_reason ||
            Number(detailOrder.subsite_commission_reversed || 0) > 0
          "
        >
          <USeparator :label="t('subsiteAdmin.finance.ordersRefundSummary')" />
          <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
            <div v-if="settledRefundAmount(detailOrder) > 0">
              <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersSettledRefunded') }}</dt>
              <dd class="mt-0.5 font-medium tabular-nums text-error">{{ formatSubsiteUsd(settledRefundAmount(detailOrder)) }}</dd>
            </div>
            <div v-if="Number(detailOrder.subsite_commission_reversed || 0) > 0">
              <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersCommissionReversed') }}</dt>
              <dd class="mt-0.5 font-medium tabular-nums text-warning">
                {{ formatSubsiteUsd(detailOrder.subsite_commission_reversed) }}
              </dd>
            </div>
            <div v-if="detailOrder.refund_at">
              <dt class="text-xs text-muted">{{ t('payment.admin.completedAt') }}</dt>
              <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.refund_at) }}</dd>
            </div>
            <div v-if="detailOrder.refund_reason" class="sm:col-span-2">
              <dt class="text-xs text-muted">{{ t('payment.admin.refundReason') }}</dt>
              <dd class="mt-0.5 text-default wrap-anywhere">{{ detailOrder.refund_reason }}</dd>
            </div>
            <div v-if="detailOrder.failed_reason" class="sm:col-span-2">
              <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersFailedReason') }}</dt>
              <dd class="mt-0.5 text-error wrap-anywhere">{{ detailOrder.failed_reason }}</dd>
            </div>
          </dl>
        </template>

        <!-- Refund Request Info -->
        <template v-if="detailOrder.refund_requested_at || detailOrder.refund_request_reason || detailOrder.status === 'REFUND_REQUESTED'">
          <USeparator :label="t('payment.admin.refundRequestInfo')" />
          <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
            <div v-if="detailOrder.refund_requested_at">
              <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestedAt') }}</dt>
              <dd class="mt-0.5 tabular-nums text-default">{{ formatSubsiteDateTime(detailOrder.refund_requested_at) }}</dd>
            </div>
            <div v-if="detailOrder.refund_requested_by">
              <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestedBy') }}</dt>
              <dd class="mt-0.5 tabular-nums text-default">{{ detailOrder.refund_requested_by }}</dd>
            </div>
            <div v-if="detailOrder.status === 'REFUND_REQUESTED' && Number(detailOrder.refund_amount || 0) > 0">
              <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersRefundRequestedAmount') }}</dt>
              <dd class="mt-0.5 font-medium tabular-nums text-warning">{{ formatSubsiteUsd(detailOrder.refund_amount) }}</dd>
            </div>
            <div v-if="detailOrder.refund_request_reason" class="sm:col-span-2">
              <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestReason') }}</dt>
              <dd class="mt-0.5 text-default wrap-anywhere">{{ detailOrder.refund_request_reason }}</dd>
            </div>
          </dl>
        </template>

        <!-- Order Audit Logs -->
        <USeparator :label="t('payment.admin.auditLogs')" />
        <ul v-if="detailAuditLogs.length > 0" class="max-h-48 divide-y divide-default overflow-y-auto">
          <li v-for="log in detailAuditLogs" :key="log.id" class="py-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-default">{{ formatOrderAuditAction(log.action) }}</span>
              <span class="text-xs tabular-nums text-dimmed">{{ formatSubsiteDateTime(log.created_at) }}</span>
            </div>
            <p v-if="log.detail" class="mt-1 wrap-anywhere text-xs text-muted">{{ formatOrderAuditDetail(log.detail) }}</p>
            <p v-if="log.operator" class="mt-1 text-xs text-dimmed">{{ t('payment.admin.operator') }}: {{ log.operator }}</p>
          </li>
        </ul>
        <p v-else class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersNoAuditLogs') }}</p>
      </div>

      <template #footer>
        <div class="flex flex-wrap items-center justify-end gap-2">
          <UButton
            color="neutral"
            variant="subtle"
            :label="t('common.close')"
            @click="closeDetailDialog"
          />
          <UButton
            v-if="detailOrder && canRequestRefund(detailOrder)"
            color="warning"
            icon="i-lucide-rotate-ccw"
            :disabled="readOnly"
            :label="t('subsiteAdmin.finance.ordersRequestRefund')"
            data-testid="detail-request-refund-btn"
            @click="openRequestFromDetail"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Channel C: Submit Online Order Refund Request Dialog (Platform Super-Admin Approval Required) -->
    <BaseDialog
      :show="requestDialogOpen"
      :title="t('subsiteAdmin.finance.ordersRefundRequestTitle')"
      width="normal"
      @close="closeRefundRequestDialog"
    >
      <UForm
        v-if="requestTargetOrder"
        id="subsite-refund-request-form"
        :state="requestForm"
        class="space-y-4"
        data-testid="subsite-refund-request-dialog"
        @submit="handleRefundRequestSubmit"
      >
        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-shield-check"
          :description="t('subsiteAdmin.finance.ordersRefundRequestNote')"
          data-testid="refund-request-platform-note"
        />

        <dl class="space-y-1.5 rounded-lg border border-default bg-elevated/40 p-3 text-sm">
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderId') }}</dt>
            <dd class="font-mono text-highlighted">#{{ requestTargetOrder.id }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderNo') }}</dt>
            <dd class="font-mono text-highlighted wrap-anywhere">{{ requestTargetOrder.out_trade_no }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.creditedAmount') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">{{ formatSubsiteUsd(requestTargetOrder.amount) }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.payAmount') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">
              {{ currencySymbol(requestTargetOrder.currency) }}{{ Number(requestTargetOrder.pay_amount || 0).toFixed(2) }}
            </dd>
          </div>
          <div v-if="requestAlreadySettled > 0" class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('subsiteAdmin.finance.ordersSettledRefunded') }}</dt>
            <dd class="font-medium tabular-nums text-error">{{ formatSubsiteUsd(requestAlreadySettled) }}</dd>
          </div>
          <div v-if="requestUserBalance != null" class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.admin.userBalance') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">{{ formatSubsiteUsd(requestUserBalance) }}</dd>
          </div>
        </dl>

        <UFormField
          :label="t('subsiteAdmin.finance.ordersRefundRequestAmount')"
          :help="`${t('payment.admin.maxRefundable')}: ${formatSubsiteUsd(requestMaxRefundable)}`"
          required
        >
          <UInput
            v-model.number="requestForm.amount"
            type="number"
            step="0.01"
            min="0.01"
            :max="requestMaxRefundable"
            :disabled="requestMaxRefundable <= 0"
            required
            class="w-full"
            data-testid="refund-request-amount-input"
            @update:model-value="requestAmountDirty = true"
          >
            <template #leading><span class="text-muted">$</span></template>
          </UInput>
        </UFormField>

        <UFormField :label="t('subsiteAdmin.finance.ordersRefundRequestReason')" required>
          <UTextarea
            v-model="requestForm.reason"
            :rows="3"
            maxlength="500"
            required
            class="w-full"
            :placeholder="t('subsiteAdmin.finance.ordersRefundRequestReasonPlaceholder')"
            data-testid="refund-request-reason-input"
          />
        </UFormField>
      </UForm>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeRefundRequestDialog" />
          <UButton
            type="submit"
            form="subsite-refund-request-form"
            color="warning"
            :loading="requestSubmitting"
            :disabled="requestSubmitDisabled"
            :label="requestSubmitting ? t('common.processing') : t('subsiteAdmin.finance.ordersRefundRequestSubmit')"
            data-testid="refund-request-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import Icon from '@/components/icons/Icon.vue'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import { currencySymbol } from '@/components/payment/currency'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import type { OrderStatus } from '@/types/payment'
import {
  subsiteAdminAPI,
  type SubsiteOrderAuditLog,
  type SubsiteOrderItem,
} from '@/api/subsiteAdmin'
import { extractApiErrorCode, extractI18nErrorMessage } from '@/utils/apiError'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/utils/stepUpErrors'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteUsd,
  summarizeAuditDetail,
} from '@/utils/subsiteFormat'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
  }>(),
  {
    readOnly: false,
  },
)

const emit = defineEmits<{
  (e: 'updated'): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const loading = ref(false)
const loaded = ref(false)
const orders = ref<SubsiteOrderItem[]>([])
const total = ref(0)
const query = reactive({
  page: 1,
  page_size: 20,
  search: '',
  status: '',
  payment_type: '',
})

const detailDialogOpen = ref(false)
const detailLoading = ref(false)
const detailOrder = ref<SubsiteOrderItem | null>(null)
const detailUserBalance = ref<number | null>(null)
const detailAuditLogs = ref<SubsiteOrderAuditLog[]>([])
let detailLookupSeq = 0
let listLoadSeq = 0

const requestDialogOpen = ref(false)
const requestTargetOrder = ref<SubsiteOrderItem | null>(null)
const requestUserBalance = ref<number | null>(null)
const requestSubmitting = ref(false)
const requestIdempotencyKey = ref('')
let requestLookupSeq = 0
let requestAmountDirty = false
const requestForm = reactive({
  amount: 0,
  reason: '',
})

const hasActiveFilters = computed(() =>
  Boolean(query.search.trim() || query.status || query.payment_type),
)

const columns = computed<Column[]>(() => [
  { key: 'id', label: t('subsiteAdmin.finance.ordersColumns.id') },
  { key: 'out_trade_no', label: t('subsiteAdmin.finance.ordersColumns.orderNo') },
  { key: 'user', label: t('subsiteAdmin.finance.ordersColumns.user') },
  { key: 'amount', label: t('subsiteAdmin.finance.ordersColumns.amount'), class: 'text-right' },
  { key: 'pay_amount', label: t('subsiteAdmin.finance.ordersColumns.payAmount'), class: 'text-right' },
  { key: 'payment_type', label: t('subsiteAdmin.finance.ordersColumns.type') },
  { key: 'status', label: t('subsiteAdmin.finance.ordersColumns.status') },
  { key: 'created_at', label: t('subsiteAdmin.finance.ordersColumns.time') },
  { key: 'actions', label: t('subsiteAdmin.finance.ordersColumns.actions'), class: 'text-right' },
])

const statusFilterOptions = computed(() => [
  { value: '', label: t('payment.admin.allStatuses'), icon: 'i-lucide-layers' },
  { value: 'PENDING', label: t('payment.status.pending'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'PAID', label: t('payment.status.paid'), icon: 'i-lucide-badge-check', iconClass: 'text-sky-500' },
  { value: 'COMPLETED', label: t('payment.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'PARTIALLY_REFUNDED', label: t('payment.status.partially_refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-purple-500' },
  { value: 'REFUND_REQUESTED', label: t('payment.status.refund_requested'), icon: 'i-lucide-message-square-warning', iconClass: 'text-amber-500' },
  { value: 'REFUND_PENDING', label: t('payment.status.refund_pending'), icon: 'i-lucide-loader-circle', iconClass: 'text-amber-500' },
  { value: 'REFUND_FAILED', label: t('payment.status.refund_failed'), icon: 'i-lucide-triangle-alert', iconClass: 'text-error' },
  { value: 'REFUNDED', label: t('payment.status.refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-sky-500' },
  { value: 'FAILED', label: t('payment.status.failed'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'CANCELLED', label: t('payment.status.cancelled'), icon: 'i-lucide-circle-slash' },
  { value: 'EXPIRED', label: t('payment.status.expired'), icon: 'i-lucide-calendar-off' },
])

const paymentTypeFilterOptions = computed(() => [
  { value: '', label: t('payment.admin.allPaymentTypes'), icon: 'i-lucide-layers' },
  { value: 'alipay', label: t('payment.methods.alipay'), icon: 'i-lucide-qr-code', iconClass: 'text-sky-500' },
  { value: 'wxpay', label: t('payment.methods.wxpay'), icon: 'i-lucide-qr-code', iconClass: 'text-emerald-500' },
  { value: 'stripe', label: t('payment.methods.stripe'), icon: 'i-lucide-credit-card', iconClass: 'text-indigo-500' },
  { value: 'airwallex', label: t('payment.methods.airwallex'), icon: 'i-lucide-landmark', iconClass: 'text-primary' },
  { value: 'epusdt', label: t('payment.methods.epusdt'), icon: 'i-lucide-coins', iconClass: 'text-emerald-500' },
])

function generateIdempotencyKey(): string {
  return globalThis.crypto?.randomUUID?.() ?? `req-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

function settledRefundAmount(order: SubsiteOrderItem | null | undefined): number {
  if (!order) return 0
  if (order.settled_refund_amount != null && Number.isFinite(Number(order.settled_refund_amount))) {
    return Math.max(0, Number(order.settled_refund_amount))
  }
  if (order.status === 'PARTIALLY_REFUNDED' || order.status === 'REFUNDED') {
    return Math.max(0, Number(order.refund_amount || 0))
  }
  return 0
}

function remainingRefundable(order: SubsiteOrderItem | null | undefined): number {
  if (!order) return 0
  return Math.max(0, Number((Number(order.amount || 0) - settledRefundAmount(order)).toFixed(2)))
}

function canRequestRefund(order: SubsiteOrderItem | null | undefined): boolean {
  if (!order) return false
  if (order.status !== 'COMPLETED' && order.status !== 'PARTIALLY_REFUNDED') return false
  return remainingRefundable(order) > 0
}

function hasRejectedMarker(row: SubsiteOrderItem): boolean {
  if (row.status !== 'COMPLETED' && row.status !== 'PARTIALLY_REFUNDED') return false
  return row.refund_decision === 'rejected' || Boolean(row.refund_reject_reason)
}

const requestAlreadySettled = computed(() => settledRefundAmount(requestTargetOrder.value))
const requestMaxRefundable = computed(() => remainingRefundable(requestTargetOrder.value))
const requestSubmitDisabled = computed(() => {
  if (props.readOnly || requestSubmitting.value || requestMaxRefundable.value <= 0) return true
  const amt = Number(requestForm.amount)
  if (!Number.isFinite(amt) || amt <= 0 || amt > requestMaxRefundable.value + 1e-6) return true
  return !requestForm.reason.trim()
})

const detailRejectionInfo = computed<{ reason: string; rejectedAt: string | null } | null>(() => {
  const order = detailOrder.value
  if (!order) return null
  if (order.status !== 'COMPLETED' && order.status !== 'PARTIALLY_REFUNDED') return null
  if (order.refund_decision && order.refund_decision !== 'rejected') return null
  if (order.refund_reject_reason || order.refund_decision === 'rejected') {
    return {
      reason: order.refund_reject_reason || '',
      rejectedAt: order.refund_rejected_at ?? null,
    }
  }
  const latestRejected = detailAuditLogs.value.find(
    (entry) => entry.action === 'REFUND_REJECTED' || entry.action.startsWith('REFUND_REJECTED_'),
  )
  if (!latestRejected) return null
  let parsedReason = ''
  if (latestRejected.detail) {
    try {
      const parsed = JSON.parse(latestRejected.detail) as Record<string, unknown>
      if (typeof parsed.reason === 'string') parsedReason = parsed.reason
      else if (typeof parsed.rejectedReason === 'string') parsedReason = parsed.rejectedReason
    } catch {
      parsedReason = latestRejected.detail
    }
  }
  return {
    reason: parsedReason,
    rejectedAt: latestRejected.created_at || null,
  }
})

function translateOptional(key: string, fallback: string): string {
  if (typeof te === 'function' && !te(key)) return fallback
  const translated = t(key)
  return translated === key ? fallback : translated
}

function paymentTypeLabel(paymentType: string | null | undefined): string {
  const raw = (paymentType || '').trim()
  if (!raw) return '—'
  const lower = raw.toLowerCase()
  const paymentKey = `payment.methods.${lower}`
  if (typeof te === 'function' && te(paymentKey)) return t(paymentKey)
  const translated = t(paymentKey)
  if (translated && translated !== paymentKey) return translated
  return translateOptional(`subsiteAdmin.finance.paymentTypes.${lower}`, raw)
}

function orderTypeLabel(orderType: string | null | undefined): string {
  const raw = (orderType || 'balance').trim().toLowerCase()
  return translateOptional(`payment.admin.${raw}Order`, raw || 'balance')
}

const KNOWN_AUDIT_ACTION_PREFIXES = [
  'REFUND_REQUESTED',
  'REFUND_REJECTED',
  'REFUND_ATTEMPT',
  'REFUND_PENDING',
  'REFUND_SUCCESS',
  'REFUND_FAILED',
  'REFUND_ROLLBACK_FAILED',
  'REFUND_ROLLBACK',
  'REFUND_RELEASED',
]

function formatOrderAuditAction(action: string | null | undefined): string {
  const raw = (action || '').trim()
  if (!raw) return '—'
  const base = KNOWN_AUDIT_ACTION_PREFIXES.find((prefix) => raw === prefix || raw.startsWith(`${prefix}_`))
  const key = `subsiteAdmin.finance.orderAuditActions.${base || raw}`
  if (typeof te === 'function' && te(key)) return t(key)
  const translated = t(key)
  return translated === key ? raw : translated
}

function formatOrderAuditDetail(detail: string | null | undefined): string {
  if (!detail) return ''
  try {
    const parsed = JSON.parse(detail)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return summarizeAuditDetail(parsed as Record<string, unknown>)
    }
  } catch {
    // plain text detail
  }
  return detail
}

function extractOrderErrorMessage(error: unknown, fallback: string): string {
  if (isStepUpBlocked(error)) {
    return stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
      ? t('stepUp.adminApiKeyForbidden')
      : t('stepUp.notEnabled')
  }
  const translateWithTe = Object.assign(
    (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
    typeof te === 'function' ? { te } : {},
  )
  const code = extractApiErrorCode(error)
  if (code) {
    const subsiteKey = `subsiteAdmin.errors.${code}`
    if ((typeof te === 'function' && te(subsiteKey)) || t(subsiteKey) !== subsiteKey) {
      return extractI18nErrorMessage(error, translateWithTe, 'subsiteAdmin.errors', fallback)
    }
    const paymentKey = `payment.errors.${code}`
    if ((typeof te === 'function' && te(paymentKey)) || t(paymentKey) !== paymentKey) {
      return extractI18nErrorMessage(error, translateWithTe, 'payment.errors', fallback)
    }
  }
  return extractSubsiteErrorMessage(error, fallback, translateWithTe)
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

async function loadOrders() {
  const seq = ++listLoadSeq
  loading.value = true
  try {
    const search = query.search.trim()
    const res = await subsiteAdminAPI.listOrders({
      page: query.page,
      page_size: query.page_size,
      ...(search ? { search } : {}),
      ...(query.status ? { status: query.status } : {}),
      ...(query.payment_type ? { payment_type: query.payment_type } : {}),
    })
    if (seq !== listLoadSeq) return
    orders.value = res.items || []
    total.value = res.total ?? orders.value.length
    loaded.value = true
  } catch (error) {
    if (seq !== listLoadSeq) return
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    if (seq === listLoadSeq) {
      loading.value = false
    }
  }
}

async function ensureLoaded() {
  if (loaded.value || loading.value) return
  await loadOrders()
}

onMounted(() => {
  void ensureLoaded()
})

async function refresh() {
  await loadOrders()
}

function handleFilterChange() {
  query.page = 1
  void loadOrders()
}

function resetFilters() {
  query.search = ''
  query.status = ''
  query.payment_type = ''
  query.page = 1
  void loadOrders()
}

function handlePageChange(page: number) {
  query.page = page
  void loadOrders()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadOrders()
}

async function openDetailDialog(row: SubsiteOrderItem) {
  const seq = ++detailLookupSeq
  const targetOrderId = row.id
  detailOrder.value = row
  detailUserBalance.value = null
  detailAuditLogs.value = []
  detailDialogOpen.value = true
  detailLoading.value = true
  try {
    const detail = await subsiteAdminAPI.getOrder(targetOrderId)
    if (seq !== detailLookupSeq || !detailDialogOpen.value || detailOrder.value?.id !== targetOrderId) {
      return
    }
    if (detail?.order) {
      detailOrder.value = detail.order
    }
    detailUserBalance.value = detail?.user_balance ?? null
    detailAuditLogs.value = detail?.auditLogs ?? detail?.audit_logs ?? []
  } catch (error) {
    if (seq !== detailLookupSeq || !detailDialogOpen.value || detailOrder.value?.id !== targetOrderId) {
      return
    }
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    if (seq === detailLookupSeq && detailOrder.value?.id === targetOrderId) {
      detailLoading.value = false
    }
  }
}

function closeDetailDialog() {
  detailLookupSeq++
  detailDialogOpen.value = false
  detailLoading.value = false
}

async function openRefundRequestDialog(row: SubsiteOrderItem) {
  const seq = ++requestLookupSeq
  const targetOrderId = row.id
  requestTargetOrder.value = row
  requestUserBalance.value = null
  requestIdempotencyKey.value = generateIdempotencyKey()
  requestAmountDirty = false
  requestForm.amount = remainingRefundable(row)
  requestForm.reason = ''
  requestDialogOpen.value = true
  try {
    const detail = await subsiteAdminAPI.getOrder(targetOrderId)
    if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
      return
    }
    if (detail?.order) {
      requestTargetOrder.value = detail.order
      if (!requestAmountDirty) {
        requestForm.amount = remainingRefundable(detail.order)
      }
    }
    if (detail?.user_balance != null) {
      requestUserBalance.value = detail.user_balance
    } else {
      const userRes = await subsiteAdminAPI.getUser(row.user_id)
      if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
        return
      }
      requestUserBalance.value = userRes?.balance ?? null
    }
  } catch {
    if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
      return
    }
    // Keep cached row when detail lookup is unavailable
  }
}

function openRequestFromDetail() {
  if (!detailOrder.value) return
  const target = detailOrder.value
  closeDetailDialog()
  void openRefundRequestDialog(target)
}

function closeRefundRequestDialog() {
  requestLookupSeq++
  requestAmountDirty = false
  requestDialogOpen.value = false
  requestTargetOrder.value = null
  requestUserBalance.value = null
  requestIdempotencyKey.value = ''
  requestForm.amount = 0
  requestForm.reason = ''
}

onUnmounted(() => {
  listLoadSeq++
  detailLookupSeq++
  requestLookupSeq++
})

async function handleRefundRequestSubmit() {
  if (!requestTargetOrder.value || requestSubmitDisabled.value) return
  const reason = requestForm.reason.trim()
  const amount = Number(Number(requestForm.amount).toFixed(2))
  if (!reason || !Number.isFinite(amount) || amount <= 0) return
  if (!requestIdempotencyKey.value) {
    requestIdempotencyKey.value = generateIdempotencyKey()
  }
  requestSubmitting.value = true
  try {
    await subsiteAdminAPI.requestOrderRefund(requestTargetOrder.value.id, {
      amount,
      reason,
      idempotency_key: requestIdempotencyKey.value,
    })
    appStore.showSuccess(t('subsiteAdmin.finance.ordersRefundRequestSuccess'))
    closeRefundRequestDialog()
    await loadOrders()
    emit('updated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    requestSubmitting.value = false
  }
}

defineExpose({
  ensureLoaded,
  refresh,
})
</script>

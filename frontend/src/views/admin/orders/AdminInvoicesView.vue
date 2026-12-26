<template>
  <AppLayout>
    <div class="space-y-5">
      <!-- Header / Toolbar -->
      <div class="flex flex-col gap-3 rounded-xl border border-default bg-default p-4 shadow-xs sm:flex-row sm:items-center sm:justify-between">
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2.5">
          <Select
            v-model="statusFilter"
            :options="statusFilterOptions"
            class="w-full sm:w-44"
            @change="handlePageChange(1)"
          />
          <Select
            v-if="appStore.subsiteEnabled"
            v-model="sourceFilter"
            :options="sourceFilterOptions"
            class="w-full sm:w-36"
            @change="handlePageChange(1)"
          />
          <UInput
            v-model="searchQuery"
            icon="i-kubai-search"
            class="w-full sm:w-72"
            :ui="{ base: 'h-10 rounded-xl' }"
            :placeholder="t('admin.settings.invoice.searchPlaceholderWithSource')"
            @keyup.enter="handlePageChange(1)"
          />
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="handlePageChange(1)">
            {{ t('common.search') }}
          </UButton>
        </div>
        <div class="flex flex-wrap items-center gap-2.5">
          <div
            v-if="upstreamStatus?.connected"
            class="inline-flex h-10 items-center gap-1.5 rounded-xl border border-default bg-elevated/60 px-3 text-xs tabular-nums"
          >
            <span class="size-2 rounded-full bg-emerald-500" />
            <span class="text-muted">{{ t('admin.settings.invoice.upstreamBalance') }}:</span>
            <strong class="text-highlighted">¥{{ upstreamStatus.balance }}</strong>
          </div>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-rotate-cw"
            class="h-10 rounded-xl px-3.5"
            :loading="loading"
            @click="refreshAll()"
          >
            {{ t('common.refresh') }}
          </UButton>
        </div>
      </div>

      <!-- Table -->
      <div class="card overflow-hidden">
        <DataTable :columns="columns" :data="items" :loading="tableLoading" :sticky-actions-column="false">
          <template #cell-invoice_no="{ row }">
            <div class="flex min-w-0 max-w-[160px] flex-col items-start gap-1 overflow-hidden">
              <OpsCopyableId
                :value="row.invoice_no"
                :copied-message="t('invoice.messages.copySuccess')"
                :title-prefix="t('invoice.detail.invoiceNo')"
                variant="cell"
              />
              <OpsCopyableId
                v-if="row.upstream_invoice_id"
                :value="row.upstream_invoice_id"
                :copied-message="t('invoice.messages.copySuccess')"
                :title-prefix="t('invoice.detail.upstreamInvoiceId')"
                prefix-badge="UP"
                tone="upstream"
                variant="cell"
              />
              <div class="text-xs text-muted">{{ t('invoice.table.mergedOrdersCount', { count: row.order_count }) }}</div>
            </div>
          </template>
          <template #cell-user_email="{ row }">
            <div class="flex min-w-0 max-w-[138px] flex-col items-start gap-0.5">
              <div class="w-full truncate text-sm font-medium text-highlighted" :title="row.user_email">{{ row.user_email || `#${row.user_id}` }}</div>
              <div class="font-mono text-xs text-muted">UID #{{ row.user_id }}</div>
              <UBadge
                v-if="isSubsiteInvoice(row)"
                color="primary"
                variant="subtle"
                size="xs"
                class="max-w-full truncate rounded-full bg-indigo-500/12 text-indigo-700 ring-1 ring-inset ring-indigo-500/20 dark:bg-indigo-400/15 dark:text-indigo-300 dark:ring-indigo-400/25"
                :title="formatInvoiceSourceDetail(row)"
              >
                {{ formatInvoiceSourceLabel(row) }}
              </UBadge>
              <UBadge
                v-else
                color="neutral"
                variant="subtle"
                size="xs"
                class="rounded-full"
              >
                {{ t('admin.settings.invoice.sourceMain') }}
              </UBadge>
            </div>
          </template>
          <template #cell-buyer_name="{ row }">
            <div class="min-w-0 max-w-[142px] space-y-0.5">
              <div class="truncate text-sm font-medium text-highlighted" :title="row.buyer_name">{{ row.buyer_name }}</div>
              <div class="truncate text-xs text-muted" :title="row.buyer_tax_id || undefined">
                {{ t(`invoice.categories.${row.category}`) }} · {{ row.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : row.tax_rate }}
              </div>
            </div>
          </template>
          <template #cell-invoice_amount_cny="{ row }">
            <div class="whitespace-nowrap text-sm tabular-nums">
              <div class="flex items-center gap-1.5">
                <span class="font-semibold text-highlighted">¥{{ Number(row.invoice_amount_cny || 0).toFixed(2) }}</span>
                <UBadge
                  v-if="isIncludeFeeInvoice(row)"
                  color="primary"
                  variant="subtle"
                  size="xs"
                  data-testid="invoice-include-fee-badge"
                  class="rounded-full dark:bg-blue-500/15 dark:text-blue-300"
                >
                  {{ t('invoice.admin.includesFeeTag') }}
                </UBadge>
              </div>
              <div class="max-w-[110px] truncate text-xs text-muted" :title="row.item_name">{{ row.item_name }}</div>
            </div>
          </template>
          <template #cell-fee_balance_amount="{ row }">
            <div class="whitespace-nowrap text-xs tabular-nums">
              <div class="font-medium text-highlighted">
                ${{ formatBalance(row.fee_balance_amount) }}
                <span class="text-muted">({{ row.user_fee_rate }}%)</span>
              </div>
              <div class="text-muted">¥{{ Number(row.fee_amount_cny || 0).toFixed(2) }}</div>
              <UBadge v-if="row.fee_refunded" color="success" variant="subtle" size="xs" class="mt-0.5 rounded-full dark:text-emerald-300">
                {{ t('invoice.feeRefunded') }}
              </UBadge>
            </div>
          </template>
          <template #cell-status="{ row }">
            <div class="space-y-1">
              <InvoiceStatusBadge :status="row.status" :red-flush-status="row.red_flush_status" />
              <div v-if="row.last_error" class="max-w-[140px] truncate text-xs text-error" :title="row.last_error">
                {{ row.last_error }}
              </div>
            </div>
          </template>
          <template #cell-created_at="{ value }">
            <span class="whitespace-nowrap text-xs tabular-nums text-muted" :title="formatDate(value)">{{ formatShortDate(value) }}</span>
          </template>
          <template #cell-actions="{ row }">
            <div class="flex items-center gap-1 whitespace-nowrap">
              <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-eye" :title="t('invoice.actions.details')" @click="openDetail(row)">
                {{ t('invoice.actions.details') }}
              </UButton>
              <UButton
                v-if="row.status === 'PENDING_REVIEW' || row.status === 'UNKNOWN'"
                color="primary"
                variant="soft"
                size="xs"
                icon="i-kubai-check"
                class="dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500/25"
                @click="approveTarget = row"
              >
                {{ row.status === 'UNKNOWN' ? t('invoice.admin.retryApprove') : t('invoice.admin.approve') }}
              </UButton>
              <UButton
                v-if="row.status === 'PENDING_REVIEW'"
                color="error"
                variant="soft"
                size="xs"
                icon="i-kubai-x"
                class="dark:bg-rose-500/15 dark:text-rose-300 dark:hover:bg-rose-500/25"
                @click="openRejectDialog(row)"
              >
                {{ t('invoice.admin.reject') }}
              </UButton>
              <UButton
                v-if="canAdminSync(row)"
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-kubai-rotate-cw"
                :loading="syncingId === row.id"
                :title="t('invoice.actions.sync')"
                :aria-label="t('invoice.actions.sync')"
                @click="handleSync(row.id)"
              />
              <UButton
                v-if="canAdminCancel(row)"
                color="warning"
                variant="soft"
                size="xs"
                icon="i-kubai-ban"
                class="dark:bg-amber-500/15 dark:text-amber-300 dark:hover:bg-amber-500/25"
                @click="openCancelDialog(row)"
              >
                {{ t('invoice.admin.cancel') }}
              </UButton>
              <UButton
                v-if="canDownload(row)"
                color="primary"
                variant="soft"
                size="xs"
                icon="i-kubai-download"
                class="dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500/25"
                :loading="downloadingKey === `${row.id}:pdf`"
                @click="handleDownload(row.id, 'pdf')"
              >
                PDF
              </UButton>
            </div>
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="pagination.total > 0"
        :page="pagination.page"
        :total="pagination.total"
        :page-size="pagination.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Approve Confirmation Dialog -->
    <BaseDialog :show="!!approveTarget" :title="t('invoice.admin.approveConfirmTitle')" width="narrow" @close="approveTarget = null">
      <div v-if="approveTarget" class="space-y-3 text-sm">
        <div class="space-y-2 rounded-xl border border-default bg-elevated/60 p-3.5 text-xs">
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('invoice.detail.invoiceNo') }}</span>
            <span class="font-mono font-medium text-highlighted">{{ approveTarget.invoice_no }}</span>
          </div>
          <div class="flex items-center justify-between gap-2">
            <span class="shrink-0 text-muted">{{ t('admin.settings.invoice.sourceSite') }}</span>
            <span class="min-w-0 truncate text-right font-medium text-highlighted" :title="formatInvoiceSourceDetail(approveTarget)">
              {{ formatInvoiceSourceDetail(approveTarget) }}
            </span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('invoice.fields.buyerName') }}</span>
            <span class="font-medium text-highlighted">{{ approveTarget.buyer_name }}</span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('invoice.applyModal.mergedAmount') }}</span>
            <span class="inline-flex items-center gap-1.5 font-semibold tabular-nums text-highlighted">
              ¥{{ Number(approveTarget.invoice_amount_cny || 0).toFixed(2) }}
              <UBadge
                v-if="isIncludeFeeInvoice(approveTarget)"
                color="primary"
                variant="subtle"
                size="xs"
                class="rounded-full dark:bg-blue-500/15 dark:text-blue-300"
              >
                {{ t('invoice.admin.includesFeeTag') }}
              </UBadge>
            </span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('invoice.detail.categoryAndRate') }}</span>
            <span class="text-default">
              {{ t(`invoice.categories.${approveTarget.category}`) }} · {{ approveTarget.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : approveTarget.tax_rate }}
            </span>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" :disabled="actionLoading" @click="approveTarget = null">{{ t('common.cancel') }}</UButton>
          <UButton color="primary" icon="i-kubai-send" class="h-10 rounded-xl px-4" :loading="actionLoading" @click="confirmApprove">
            {{ t('invoice.admin.approveSubmitBtn') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Reject Dialog -->
    <BaseDialog :show="!!rejectTarget" :title="t('invoice.admin.rejectConfirmTitle')" width="narrow" @close="rejectTarget = null">
      <div v-if="rejectTarget" class="space-y-3">
        <p class="text-sm text-muted">
          {{ t('invoice.admin.rejectConfirmDesc', { fee: formatBalance(rejectTarget.fee_balance_amount) }) }}
        </p>
        <UFormField :label="t('invoice.detail.rejectReason')" required>
          <UTextarea v-model="reasonInput" :rows="3" :maxlength="500" class="w-full" :ui="{ base: 'rounded-xl' }" :placeholder="t('invoice.admin.rejectReasonPlaceholder')" />
        </UFormField>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" :disabled="actionLoading" @click="rejectTarget = null">{{ t('common.cancel') }}</UButton>
          <UButton color="error" class="h-10 rounded-xl px-4" :loading="actionLoading" :disabled="actionLoading || !reasonInput.trim()" @click="confirmReject">
            {{ t('invoice.admin.rejectConfirmBtn') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Cancel Upstream Invoice Dialog -->
    <BaseDialog :show="!!cancelTarget" :title="t('invoice.admin.cancelConfirmTitle')" width="narrow" @close="cancelTarget = null">
      <div v-if="cancelTarget" class="space-y-3">
        <p class="text-sm text-muted">
          {{ t('invoice.admin.cancelConfirmDesc', { fee: formatBalance(cancelTarget.fee_balance_amount) }) }}
        </p>
        <UFormField :label="t('invoice.admin.cancelReason')">
          <UInput v-model="reasonInput" :maxlength="500" class="w-full" :ui="{ base: 'h-10 rounded-xl' }" :placeholder="t('invoice.admin.cancelReasonPlaceholder')" />
        </UFormField>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" :disabled="actionLoading" @click="cancelTarget = null">{{ t('common.cancel') }}</UButton>
          <UButton color="warning" class="h-10 rounded-xl px-4" :loading="actionLoading" @click="confirmCancel">
            {{ t('invoice.admin.cancelConfirmBtn') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Detail Dialog -->
    <BaseDialog :show="!!detailTarget" :title="t('invoice.detail.title')" width="wide" @close="closeDetail">
      <div v-if="detailTarget" class="space-y-4">
        <div class="flex flex-wrap items-start justify-between gap-2 rounded-xl border border-default bg-elevated/60 p-4">
          <div class="min-w-0 flex-1 space-y-1.5">
            <div class="text-xs text-muted">{{ t('invoice.detail.invoiceNo') }}</div>
            <OpsCopyableId
              :value="detailTarget.invoice_no"
              :copied-message="t('invoice.messages.copySuccess')"
              :title-prefix="t('invoice.detail.invoiceNo')"
              variant="inline"
            />
            <div v-if="detailTarget.upstream_invoice_id" class="flex flex-wrap items-center gap-1.5 pt-0.5">
              <span class="text-xs text-muted">{{ t('invoice.detail.upstreamInvoiceId') }}:</span>
              <OpsCopyableId
                :value="detailTarget.upstream_invoice_id"
                :copied-message="t('invoice.messages.copySuccess')"
                :title-prefix="t('invoice.detail.upstreamInvoiceId')"
                tone="upstream"
                variant="inline"
              />
            </div>
          </div>
          <InvoiceStatusBadge :status="detailTarget.status" :red-flush-status="detailTarget.red_flush_status" />
        </div>

        <div class="grid grid-cols-1 gap-3 rounded-xl border border-default p-4 text-sm sm:grid-cols-2">
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('payment.admin.colUser') }}</span>
            <div class="mt-0.5 wrap-anywhere font-medium text-highlighted">{{ detailTarget.user_email }} (#{{ detailTarget.user_id }})</div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('admin.settings.invoice.sourceSite') }}</span>
            <div class="mt-0.5 flex flex-wrap items-center gap-1.5">
              <UBadge
                v-if="isSubsiteInvoice(detailTarget)"
                color="primary"
                variant="subtle"
                size="xs"
                class="rounded-full bg-indigo-500/12 text-indigo-700 ring-1 ring-inset ring-indigo-500/20 dark:bg-indigo-400/15 dark:text-indigo-300 dark:ring-indigo-400/25"
              >
                {{ formatInvoiceSourceLabel(detailTarget) }}
              </UBadge>
              <UBadge v-else color="neutral" variant="subtle" size="xs" class="rounded-full">
                {{ t('admin.settings.invoice.sourceMain') }}
              </UBadge>
              <span v-if="isSubsiteInvoice(detailTarget) && detailTarget.subsite_domain" class="font-mono text-xs text-muted">
                {{ detailTarget.subsite_domain }}
              </span>
            </div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerName') }}</span>
            <div class="mt-0.5 wrap-anywhere font-medium text-highlighted">{{ detailTarget.buyer_name }}</div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerTaxId') }}</span>
            <div class="mt-0.5 wrap-anywhere font-mono text-default">{{ detailTarget.buyer_tax_id || '—' }}</div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('invoice.detail.categoryAndRate') }}</span>
            <div class="mt-0.5 text-default">
              {{ t(`invoice.categories.${detailTarget.category}`) }} · {{ t(`invoice.sellers.${detailTarget.seller}`) }} · {{ detailTarget.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : detailTarget.tax_rate }}
            </div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('invoice.fields.itemName') }}</span>
            <div class="mt-0.5 wrap-anywhere text-default">{{ detailTarget.item_name }}</div>
          </div>
          <div class="min-w-0">
            <span class="text-xs text-muted">{{ t('invoice.applyModal.mergedAmount') }}</span>
            <div class="mt-0.5 flex flex-wrap items-center gap-1.5 font-semibold tabular-nums text-highlighted">
              <span>¥{{ Number(detailTarget.invoice_amount_cny || 0).toFixed(2) }}</span>
              <UBadge
                v-if="isIncludeFeeInvoice(detailTarget)"
                color="primary"
                variant="subtle"
                size="xs"
                data-testid="detail-include-fee-badge"
                class="rounded-full dark:bg-blue-500/15 dark:text-blue-300"
              >
                {{ t('invoice.admin.includesFeeTag') }}
              </UBadge>
            </div>
            <div v-if="isIncludeFeeInvoice(detailTarget)" class="mt-0.5 text-xs tabular-nums text-muted">
              {{ t('invoice.admin.amountBreakdown', { base: getInvoiceBaseAmountCNY(detailTarget).toFixed(2), fee: Number(detailTarget.fee_amount_cny || 0).toFixed(2) }) }}
            </div>
          </div>
          <div class="min-w-0 sm:col-span-2">
            <span class="text-xs text-muted">{{ t('invoice.admin.feeBreakdown') }}</span>
            <div class="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums text-default">
              <span>{{ t('invoice.admin.rateDetail', { up: detailTarget.upstream_fee_rate, sur: detailTarget.surcharge_fee_rate, total: detailTarget.user_fee_rate }) }}</span>
              <span>· {{ t('invoice.admin.feeCnyValue', { amount: Number(detailTarget.fee_amount_cny || 0).toFixed(2) }) }}</span>
              <span>· {{ t('invoice.admin.feeBalanceValue', { amount: formatBalance(detailTarget.fee_balance_amount) }) }}</span>
              <span>· {{ t('invoice.admin.feeRatioValue', { ratio: Number(detailTarget.cny_to_balance_rate || 0).toFixed(4) }) }}</span>
              <UBadge v-if="detailTarget.fee_refunded" color="success" variant="subtle" size="xs">{{ t('invoice.feeRefunded') }}</UBadge>
            </div>
          </div>
        </div>

        <div v-if="detailTarget.last_error" class="wrap-anywhere rounded-xl border border-error/30 bg-error/10 p-3 text-xs text-error">
          <strong>{{ t('invoice.admin.lastError') }}:</strong> {{ detailTarget.last_error }}
        </div>
        <div v-if="detailTarget.reject_reason || detailTarget.fee_refund_reason" class="wrap-anywhere rounded-xl border border-warning/30 bg-warning/10 p-3 text-xs text-default">
          <div v-if="detailTarget.reject_reason"><strong>{{ t('invoice.detail.rejectReason') }}:</strong> {{ detailTarget.reject_reason }}</div>
          <div v-if="detailTarget.fee_refund_reason" class="mt-1"><strong>{{ t('invoice.detail.refundReason') }}:</strong> {{ detailTarget.fee_refund_reason }}</div>
        </div>

        <div v-if="detailTarget.orders?.length" class="space-y-2">
          <div class="text-xs font-medium text-muted">{{ t('invoice.detail.linkedOrders') }} ({{ detailTarget.orders.length }})</div>
          <div class="max-h-52 overflow-y-auto rounded-xl border border-default divide-y divide-default">
            <div
              v-for="ord in detailTarget.orders"
              :key="ord.id"
              class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3.5 py-2 text-xs tabular-nums"
            >
              <div class="min-w-0 flex-1">
                <span class="font-mono font-medium text-highlighted">#{{ ord.payment_order_id }}</span>
                <span v-if="ord.order_out_trade_no" class="ml-2 break-all font-mono text-muted">{{ ord.order_out_trade_no }}</span>
              </div>
              <div class="shrink-0 text-right">
                <span class="font-medium text-highlighted">¥{{ Number(ord.order_pay_amount_cny || 0).toFixed(2) }}</span>
                <span class="ml-1.5 text-muted">(${{ Number(ord.order_credited_amount || 0).toFixed(2) }})</span>
              </div>
            </div>
          </div>
        </div>

        <div v-if="detailTarget.redeem_items?.length" class="space-y-2">
          <div class="text-xs font-medium text-muted">{{ t('invoice.detail.linkedRedeemItems') }} ({{ detailTarget.redeem_items.length }})</div>
          <div class="max-h-52 overflow-y-auto rounded-xl border border-default divide-y divide-default">
            <div
              v-for="rdm in detailTarget.redeem_items"
              :key="rdm.id"
              class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3.5 py-2 text-xs tabular-nums"
            >
              <div class="min-w-0 flex-1">
                <span class="font-mono font-medium text-highlighted">{{ rdm.code_display || `#${rdm.redeem_code_id}` }}</span>
                <UBadge color="neutral" variant="subtle" size="xs" class="ml-2">
                  {{ t(`invoice.redeemTypes.${rdm.redeem_type}`, rdm.redeem_type) }}
                </UBadge>
              </div>
              <div class="shrink-0 text-right">
                <span class="font-medium text-highlighted">¥{{ Number(rdm.item_pay_amount_cny || 0).toFixed(2) }}</span>
                <span class="ml-1.5 text-muted">(${{ Number(rdm.item_credited_amount || 0).toFixed(2) }})</span>
              </div>
            </div>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton
            v-if="detailTarget && canDownload(detailTarget)"
            color="primary"
            icon="i-kubai-download"
            class="h-10 rounded-xl px-4"
            :loading="downloadingKey === `${detailTarget.id}:pdf`"
            @click="handleDownload(detailTarget.id, 'pdf')"
          >
            {{ t('invoice.actions.downloadPdf') }}
          </UButton>
          <UButton
            v-if="detailTarget && canDownload(detailTarget)"
            color="neutral"
            variant="outline"
            icon="i-kubai-file-down"
            class="h-10 rounded-xl px-4"
            :loading="downloadingKey === `${detailTarget.id}:original`"
            @click="handleDownload(detailTarget.id, 'original')"
          >
            {{ t('invoice.actions.downloadOriginal') }}
          </UButton>
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="closeDetail">{{ t('common.close') }}</UButton>
        </div>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores'
import { adminInvoicesAPI } from '@/api/admin/invoices'
import { extractApiErrorCode, extractI18nErrorMessage } from '@/utils/apiError'
import type { Column } from '@/components/common/types'
import type { InvoiceRequest, InvoiceUpstreamStatusResponse } from '@/types/invoice'
import AppLayout from '@/components/layout/AppLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import InvoiceStatusBadge from '@/components/invoice/InvoiceStatusBadge.vue'
import OpsCopyableId from '@/views/admin/ops/components/OpsCopyableId.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'

interface AdminInvoicesInitCache {
  items: InvoiceRequest[]
  total: number
  pageSize: number
  upstreamStatus?: InvoiceUpstreamStatusResponse | null
}

const INVOICES_CACHE_KEY = 'admin:invoices:init'
const cachedInvoices = getViewCache<AdminInvoicesInitCache>(INVOICES_CACHE_KEY)

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const hasLoadedOnce = ref(Boolean(cachedInvoices))
const actionLoading = ref(false)
const syncingId = ref<number | null>(null)
const downloadingKey = ref<string | null>(null)

const items = ref<InvoiceRequest[]>(cachedInvoices?.items ?? [])
const statusFilter = ref('')
const sourceFilter = ref<'' | 'main' | 'subsite'>('')
const searchQuery = ref('')
const pagination = reactive({
  page: 1,
  page_size: cachedInvoices?.pageSize ?? 20,
  total: cachedInvoices?.total ?? 0,
})
const upstreamStatus = ref<InvoiceUpstreamStatusResponse | null>(cachedInvoices?.upstreamStatus ?? null)
const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || items.value.length > 0,
})

const approveTarget = ref<InvoiceRequest | null>(null)
const rejectTarget = ref<InvoiceRequest | null>(null)
const cancelTarget = ref<InvoiceRequest | null>(null)
const detailTarget = ref<InvoiceRequest | null>(null)
const reasonInput = ref('')

const statusFilterOptions = computed(() => [
  { value: '', label: t('common.all'), icon: 'i-kubai-layers' },
  { value: 'PENDING_REVIEW', label: t('invoice.status.pendingReview'), icon: 'i-kubai-clock', iconClass: 'text-amber-500' },
  { value: 'PROCESSING', label: t('invoice.status.processing'), icon: 'i-kubai-loader-circle', iconClass: 'text-sky-500' },
  { value: 'COMPLETED', label: t('invoice.status.completed'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'REJECTED', label: t('invoice.status.rejected'), icon: 'i-kubai-circle-x', iconClass: 'text-error' },
  { value: 'CANCELLED', label: t('invoice.status.cancelled'), icon: 'i-kubai-ban', iconClass: 'text-muted' },
])

const sourceFilterOptions = computed(() => [
  { value: '', label: t('admin.settings.invoice.sourceFilterAll'), icon: 'i-kubai-globe' },
  { value: 'main', label: t('admin.settings.invoice.sourceFilterMain'), icon: 'i-kubai-home', iconClass: 'text-sky-500' },
  { value: 'subsite', label: t('admin.settings.invoice.sourceFilterSubsite'), icon: 'i-kubai-network', iconClass: 'text-indigo-500' },
])

function isSubsiteInvoice(row: InvoiceRequest): boolean {
  return Boolean(row.subsite_id && row.subsite_id > 0)
}

function getInvoiceBaseAmountCNY(row: InvoiceRequest): number {
  if (typeof row.base_amount_cny === 'number' && row.base_amount_cny > 0) {
    return row.base_amount_cny
  }
  const orderSum = (row.orders || []).reduce((sum, ord) => sum + Number(ord.order_pay_amount_cny || 0), 0)
  const redeemSum = (row.redeem_items || []).reduce((sum, rdm) => sum + Number(rdm.item_pay_amount_cny || 0), 0)
  const itemSum = orderSum + redeemSum
  if (itemSum > 0) return itemSum
  const inv = Number(row.invoice_amount_cny || 0)
  const fee = Number(row.fee_amount_cny || 0)
  if (row.include_fee && fee > 0 && inv > fee) {
    return Math.round((inv - fee) * 100) / 100
  }
  return inv
}

function isIncludeFeeInvoice(row: InvoiceRequest): boolean {
  if (row.include_fee === true) return true
  if (row.include_fee === false) return false
  const fee = Number(row.fee_amount_cny || 0)
  if (fee <= 0) return false
  const inv = Number(row.invoice_amount_cny || 0)
  if (typeof row.base_amount_cny === 'number' && row.base_amount_cny > 0) {
    return inv > row.base_amount_cny + 0.005
  }
  const orderSum = (row.orders || []).reduce((sum, ord) => sum + Number(ord.order_pay_amount_cny || 0), 0)
  const redeemSum = (row.redeem_items || []).reduce((sum, rdm) => sum + Number(rdm.item_pay_amount_cny || 0), 0)
  const itemSum = orderSum + redeemSum
  return itemSum > 0 && inv > itemSum + 0.005
}

function formatInvoiceSourceLabel(row: InvoiceRequest): string {
  if (!isSubsiteInvoice(row)) {
    return t('admin.settings.invoice.sourceMain')
  }
  const name = (row.subsite_name || row.subsite_domain || `#${row.subsite_id}`).trim()
  return t('admin.settings.invoice.sourceSubsiteWithName', { name })
}

function formatInvoiceSourceDetail(row: InvoiceRequest): string {
  if (!isSubsiteInvoice(row)) {
    return t('admin.settings.invoice.sourceMain')
  }
  const base = formatInvoiceSourceLabel(row)
  const domain = (row.subsite_domain || '').trim()
  if (domain && row.subsite_name && domain !== row.subsite_name.trim()) {
    return `${base} (${domain})`
  }
  return base
}

const columns = computed((): Column[] => [
  { key: 'invoice_no', label: t('invoice.table.invoiceNo') },
  { key: 'user_email', label: t('payment.admin.colUser') },
  { key: 'buyer_name', label: t('invoice.table.buyer') },
  { key: 'invoice_amount_cny', label: t('invoice.table.amount') },
  { key: 'fee_balance_amount', label: t('invoice.table.fee') },
  { key: 'status', label: t('invoice.table.status') },
  { key: 'created_at', label: t('payment.orders.createdAt') },
  { key: 'actions', label: t('common.actions') },
])

function formatDate(dateStr: string) {
  if (!dateStr) return '—'
  const d = new Date(dateStr)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}

function formatShortDate(dateStr: string) {
  if (!dateStr) return '—'
  const d = new Date(dateStr)
  if (Number.isNaN(d.getTime())) return '—'
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function formatBalance(val: number): string {
  const num = Number(val || 0)
  if (Math.abs(num - Math.round(num * 100) / 100) < 1e-6) {
    return num.toFixed(2)
  }
  return num.toFixed(4)
}

function canAdminSync(row: InvoiceRequest): boolean {
  return row.status !== 'PENDING_REVIEW' && row.status !== 'REJECTED' && row.status !== 'CANCELLED'
}

function canAdminCancel(row: InvoiceRequest): boolean {
  return row.status === 'QUEUED' || row.status === 'PENDING' || row.status === 'UNKNOWN'
}

function canDownload(row: InvoiceRequest): boolean {
  return row.status === 'COMPLETED' && row.downloadable && row.red_flush_status !== 'COMPLETED'
}

let listRequestSeq = 0
let detailRequestSeq = 0

const isDefaultInvoicesQuery = () => (
  pagination.page === 1 &&
  !statusFilter.value &&
  !sourceFilter.value &&
  !searchQuery.value.trim()
)

function persistInvoicesCache(cacheGen: number) {
  if (!isDefaultInvoicesQuery() || !hasLoadedOnce.value || !isViewCacheGenerationCurrent(cacheGen)) return
  setViewCache<AdminInvoicesInitCache>(INVOICES_CACHE_KEY, {
    items: items.value,
    total: pagination.total,
    pageSize: pagination.page_size,
    upstreamStatus: upstreamStatus.value,
  }, { generation: cacheGen })
}

async function fetchList(silent = false) {
  const seq = ++listRequestSeq
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultInvoicesQuery()
  const isSilent = silent === true && hasLoadedOnce.value
  if (!isSilent) {
    loading.value = true
  }
  try {
    const res = await adminInvoicesAPI.list({
      page: pagination.page,
      page_size: pagination.page_size,
      status: statusFilter.value || undefined,
      source: appStore.subsiteEnabled ? (sourceFilter.value || undefined) : undefined,
      search: searchQuery.value.trim() || undefined,
    })
    if (seq !== listRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    items.value = res.data.items || []
    pagination.total = res.data.total || 0
    if (res.data.page_size > 0) pagination.page_size = res.data.page_size
    hasLoadedOnce.value = true
    if (wasDefaultQuery) persistInvoicesCache(cacheGen)
  } catch (err: unknown) {
    if (seq !== listRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!isSilent) {
      appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
    }
  } finally {
    if (seq === listRequestSeq) {
      loading.value = false
    }
  }
}

async function fetchUpstreamStatus() {
  const cacheGen = getViewCacheGeneration()
  try {
    const res = await adminInvoicesAPI.getUpstreamStatus()
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    upstreamStatus.value = res.data
    persistInvoicesCache(cacheGen)
  } catch {
    // Non-blocking badge.
  }
}

function refreshAll(silent = false) {
  void fetchList(silent)
  void fetchUpstreamStatus()
}

function handlePageChange(page: number) {
  pagination.page = page
  void fetchList()
}

function handlePageSizeChange(size: number) {
  pagination.page_size = size
  pagination.page = 1
  void fetchList()
}

watch(
  () => appStore.subsiteEnabled,
  (enabled) => {
    if (!enabled && sourceFilter.value) {
      sourceFilter.value = ''
      pagination.page = 1
      void fetchList()
    }
  },
)

async function openDetail(row: InvoiceRequest) {
  const seq = ++detailRequestSeq
  detailTarget.value = row
  try {
    const res = await adminInvoicesAPI.getDetail(row.id)
    if (seq !== detailRequestSeq || detailTarget.value?.id !== row.id) return
    detailTarget.value = res.data
  } catch {
    // Keep row data visible.
  }
}

function closeDetail() {
  detailRequestSeq++
  detailTarget.value = null
}

function openRejectDialog(row: InvoiceRequest) {
  rejectTarget.value = row
  reasonInput.value = ''
}

function openCancelDialog(row: InvoiceRequest) {
  cancelTarget.value = row
  reasonInput.value = ''
}

function formatAdminInvoiceError(err: unknown): string {
  const code = extractApiErrorCode(err)
  const rawMsg = typeof (err as { message?: unknown })?.message === 'string'
    ? (err as { message: string }).message.trim()
    : ''
  const localized = extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error'))
  if (code === 'INVOICE_UPSTREAM_REJECTED' && rawMsg && rawMsg !== localized) {
    return `${localized}：${rawMsg}`
  }
  return localized
}

async function confirmApprove() {
  if (!approveTarget.value) return
  actionLoading.value = true
  try {
    await adminInvoicesAPI.approve(approveTarget.value.id)
    invalidateViewCache('admin:invoices')
    appStore.showSuccess(t('invoice.admin.approveSuccess'))
    approveTarget.value = null
    refreshAll()
  } catch (err: unknown) {
    appStore.showError(formatAdminInvoiceError(err))
    void fetchList()
  } finally {
    actionLoading.value = false
  }
}

async function confirmReject() {
  if (!rejectTarget.value || !reasonInput.value.trim()) return
  actionLoading.value = true
  try {
    await adminInvoicesAPI.reject(rejectTarget.value.id, { reason: reasonInput.value.trim() })
    invalidateViewCache('admin:invoices')
    appStore.showSuccess(t('invoice.admin.rejectSuccess'))
    rejectTarget.value = null
    reasonInput.value = ''
    void fetchList()
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    actionLoading.value = false
  }
}

async function confirmCancel() {
  if (!cancelTarget.value) return
  actionLoading.value = true
  try {
    await adminInvoicesAPI.cancel(cancelTarget.value.id, { reason: reasonInput.value.trim() || undefined })
    invalidateViewCache('admin:invoices')
    appStore.showSuccess(t('invoice.admin.cancelSuccess'))
    cancelTarget.value = null
    reasonInput.value = ''
    refreshAll()
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    actionLoading.value = false
  }
}

async function handleSync(id: number) {
  syncingId.value = id
  const prevStatus =
    items.value.find((i) => i.id === id)?.status ??
    (detailTarget.value?.id === id ? detailTarget.value.status : undefined)
  try {
    const res = await adminInvoicesAPI.sync(id)
    invalidateViewCache('admin:invoices')
    const idx = items.value.findIndex((i) => i.id === id)
    if (idx >= 0) items.value[idx] = res.data
    if (detailTarget.value?.id === id) detailTarget.value = res.data
    if (prevStatus === 'UNKNOWN' && res.data.status === 'PENDING_REVIEW') {
      appStore.showSuccess(t('invoice.messages.syncRevertedToPendingReview'))
    } else {
      appStore.showSuccess(t('invoice.messages.syncSuccess'))
    }
  } catch (err: unknown) {
    appStore.showError(formatAdminInvoiceError(err))
  } finally {
    syncingId.value = null
  }
}

async function handleDownload(id: number, format: 'pdf' | 'original') {
  const key = `${id}:${format}`
  downloadingKey.value = key
  try {
    const { blob, filename } = await adminInvoicesAPI.download(id, format)
    const objectUrl = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = objectUrl
    link.download = filename
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(objectUrl), 1000)
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    downloadingKey.value = null
  }
}

onMounted(() => {
  refreshAll(hasLoadedOnce.value)
})
</script>

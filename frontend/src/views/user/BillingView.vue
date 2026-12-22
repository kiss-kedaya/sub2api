<template>
  <AppLayout>
    <div
      ref="billingTopRef"
      class="billing-page mx-auto flex w-full max-w-3xl min-w-0 flex-col gap-5 pb-16 pt-0 sm:gap-8 sm:pt-1"
      data-testid="billing-view"
    >
      <!-- Page Title -->
      <header>
        <h1 class="text-[22px] font-semibold leading-tight tracking-[-0.025em] text-highlighted sm:text-[28px]">
          {{ t('billing.title') }}
        </h1>
      </header>

      <!-- Key rotation gate notice: read-only billing history remains visible while new recharge/invoice writes require remediation -->
      <KeyRotationGateNotice v-if="keyRotationRequired" :status="keyRotationStatus" />
      <KeyRotationRiskAckBanner v-else-if="riskAckActive" :status="keyRotationStatus" />

      <UAlert
        v-if="authStore.user?.balance_disabled"
        color="warning"
        variant="subtle"
        icon="i-lucide-snowflake"
        :title="t('billing.balanceDisabledTitle')"
        :description="t('billing.balanceDisabledNotice')"
        data-testid="billing-balance-disabled-alert"
      />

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

        <div class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85">
          <div class="p-4 sm:p-6">
            <div class="flex flex-col justify-between gap-3.5 sm:flex-row sm:items-start sm:gap-4">
              <div class="min-w-0">
                <h3 class="text-[15px] font-semibold text-highlighted">
                  {{ t('billing.balanceTitle') }}
                </h3>
                <p class="mt-0.5 text-[13px] text-muted sm:mt-1">
                  {{ t('billing.balanceSubtitle') }}
                </p>
              </div>
              <div class="flex flex-wrap items-baseline gap-x-4 gap-y-1.5 sm:flex-col sm:items-end">
                <span
                  class="font-mono text-[30px] font-semibold leading-none tracking-tight tabular-nums text-highlighted sm:text-[34px]"
                  data-testid="billing-balance-amount"
                >
                  {{ formatMoney(availableBalance) }}
                </span>
                <div class="flex flex-wrap items-center gap-x-3 gap-y-1 sm:justify-end">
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
                    :title="t('billing.frozenAmountHint')"
                    data-testid="billing-frozen-balance"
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
            </div>

            <!-- Unified multi-channel quick recharge grid (Online / USDT / Redeem) -->
            <div
              v-if="billingRechargeChannels.length > 0"
              class="mt-4 border-t border-default/75 pt-3.5 sm:mt-5 sm:pt-4"
              data-testid="billing-recharge-channels"
            >
              <p class="mb-2 text-[12px] font-medium text-muted sm:mb-2.5">
                {{ t('billing.rechargeChannels.sectionLabel') }}
              </p>
              <div
                class="grid grid-cols-1 gap-2 sm:gap-2.5"
                :class="billingRechargeChannels.length >= 3 ? 'sm:grid-cols-3' : billingRechargeChannels.length === 2 ? 'sm:grid-cols-2' : ''"
              >
                <router-link
                  v-for="ch in billingRechargeChannels"
                  :key="ch.id"
                  :to="ch.to"
                  :data-testid="ch.testId"
                  class="group flex min-h-[60px] min-w-0 items-center gap-3 rounded-xl border border-default bg-elevated/35 px-3.5 py-2.5 transition-colors duration-150 hover:border-primary/45 hover:bg-elevated/75 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                >
                  <span
                    :class="['flex size-9 shrink-0 items-center justify-center rounded-lg transition-colors', ch.iconClass]"
                    aria-hidden="true"
                  >
                    <UIcon :name="ch.icon" class="size-[18px]" />
                  </span>
                  <span class="min-w-0 flex-1">
                    <span class="block truncate text-[13.5px] font-semibold leading-5 text-highlighted">
                      {{ ch.title }}
                    </span>
                    <span class="mt-0.5 block truncate text-[11.5px] leading-4 text-muted">
                      {{ ch.desc }}
                    </span>
                  </span>
                  <UIcon
                    name="i-lucide-arrow-right"
                    class="size-4 shrink-0 text-dimmed transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-primary motion-reduce:transform-none"
                    aria-hidden="true"
                  />
                </router-link>
              </div>
            </div>
          </div>

          <div
            class="flex items-center gap-2 border-t border-default bg-muted/35 px-5 py-3 text-[12.5px] sm:px-6"
            data-testid="billing-balance-status"
          >
            <span
              class="h-2 w-2 shrink-0 rounded-full"
              :class="authStore.user?.balance_disabled ? 'bg-warning' : availableBalance <= 0 ? 'bg-error' : 'bg-success'"
              aria-hidden="true"
            />
            <span :class="authStore.user?.balance_disabled ? 'font-medium text-warning' : availableBalance <= 0 ? 'text-muted' : 'text-toned'">
              {{
                authStore.user?.balance_disabled
                  ? t('billing.balanceDisabledStatus')
                  : availableBalance <= 0
                    ? t('billing.balanceExhausted')
                    : t('billing.balanceHealthy')
              }}
            </span>
          </div>
        </div>
      </section>

      <!-- Sticky Merge-Invoice Selection Bar (shared by Section 2 paginated orders & Section 4 ledger) -->
      <div
        v-if="invoiceEnabled && totalSelectedCount > 0"
        class="sticky top-4 sm:top-6 z-20 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-primary/35 bg-default/95 px-4 py-3 shadow-sm backdrop-blur-sm"
        data-testid="invoice-merge-bar"
      >
        <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
          <div class="flex items-center gap-2 text-sm font-medium text-highlighted">
            <UIcon name="i-lucide-layers" class="size-4 text-primary" />
            <span>{{ t('invoice.mergeBar.selectedCount', { count: totalSelectedCount }) }}</span>
          </div>
          <div class="text-sm text-muted">
            {{ t('invoice.mergeBar.totalAmount') }}
            <span class="ml-1 font-semibold tabular-nums text-primary">¥{{ selectedTotalCNY.toFixed(2) }}</span>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <UButton color="neutral" variant="ghost" size="sm" @click="clearSelection">
            {{ t('invoice.mergeBar.clear') }}
          </UButton>
          <UButton
            color="primary"
            size="sm"
            icon="i-lucide-file-plus-2"
            data-testid="invoice-merge-submit-btn"
            v-on="invoiceApplyModal.prefetchHandlers"
            @click="openApplyModal(selectedOrdersList, selectedRedeemList)"
          >
            {{ totalSelectedCount > 1 ? t('invoice.mergeBar.mergeApply') : t('invoice.mergeBar.singleApply') }}
          </UButton>
        </div>
      </div>

      <!-- Section 2: Recharge History & Online Orders -->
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
          <div v-if="paymentEnabled" class="flex flex-wrap items-center gap-2">
            <div class="w-36 sm:w-40">
              <Select
                v-model="orderStatusFilter"
                :options="orderStatusFilterOptions"
                :searchable="false"
                size="sm"
                :aria-label="t('billing.rechargeRecords.statusFilterLabel')"
                data-testid="billing-order-status-filter"
                @change="handleOrderPageChange(1)"
              />
            </div>
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-refresh-cw"
              class="min-h-8 rounded-lg"
              :ui="{ leadingIcon: loadingRecharges ? 'animate-spin motion-reduce:animate-none' : '' }"
              :disabled="loadingRecharges"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="refreshOrdersOnly"
            />
            <UButton
              v-if="hasMoreRecharges && !orderStatusFilter && orderPagination.page === 1"
              color="neutral"
              variant="ghost"
              size="sm"
              class="min-h-8 rounded-lg text-[13px] font-medium"
              data-testid="billing-recharges-expand-toggle"
              @click="rechargesExpanded = !rechargesExpanded"
            >
              {{ rechargesExpanded ? t('billing.rechargeRecords.collapse') : t('billing.rechargeRecords.viewAll') }}
            </UButton>
          </div>
        </div>

        <div
          v-if="showRechargesSkeleton"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) divide-y divide-default/80 dark:border-accented/85"
        >
          <div v-for="i in 2" :key="i" class="px-4 py-3.5 sm:px-6">
            <div class="h-10 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60" />
          </div>
        </div>

        <div v-else-if="loadingRecharges && !rechargesHydrated" class="min-h-24" aria-busy="true" />

        <div
          v-else-if="visibleRechargeItems.length === 0 && rechargesError"
          data-testid="billing-recharges-error"
          class="flex flex-col items-center justify-center gap-2.5 rounded-2xl border border-error/30 bg-error/5 px-4 py-6 text-center"
          role="alert"
        >
          <UIcon name="i-lucide-circle-alert" class="size-5 text-error" aria-hidden="true" />
          <p class="text-[13.5px] text-highlighted">{{ rechargesError }}</p>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            class="rounded-lg"
            data-testid="billing-recharges-retry"
            @click="retryRecharges"
          >
            {{ t('billing.retry') }}
          </UButton>
        </div>

        <div
          v-else-if="visibleRechargeItems.length === 0"
          data-testid="billing-recharges-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/85 bg-default/55 px-4 py-7 text-center"
        >
          <UIcon name="i-lucide-wallet" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.rechargeRecords.empty') }}</p>
        </div>

        <template v-else>
          <div
            v-if="rechargesError"
            data-testid="billing-recharges-partial-error"
            class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning/30 bg-warning/10 px-3.5 py-2 text-xs text-default"
            role="alert"
          >
            <span class="inline-flex items-center gap-2">
              <UIcon name="i-lucide-triangle-alert" class="size-4 shrink-0 text-warning" aria-hidden="true" />
              {{ t('billing.partialLoadFailed') }}
            </span>
            <UButton color="neutral" variant="ghost" size="xs" icon="i-lucide-refresh-cw" @click="retryRecharges">
              {{ t('billing.retry') }}
            </UButton>
          </div>

          <div
            data-testid="billing-recharges-card"
            class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
          >
            <ul class="divide-y divide-default/80">
            <li
              v-for="item in visibleRechargeItems"
              :key="item.key"
              class="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 text-[13.5px] transition-colors hover:bg-elevated/45 sm:px-6"
            >
            <div class="flex min-w-0 flex-1 items-start gap-3">
              <div v-if="invoiceEnabled && item.order && canSelectOrderForInvoice(item.order)" class="pt-0.5">
                <UCheckbox
                  :model-value="Boolean(selectedOrdersMap[item.order.id])"
                  :aria-label="t('invoice.selectItemAria', { id: item.order.id })"
                  :data-testid="`recharge-select-order-${item.order.id}`"
                  @update:model-value="toggleOrderSelection(item.order)"
                />
              </div>
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="truncate font-medium text-highlighted">{{ item.title }}</span>
                  <UBadge :color="item.badgeColor" variant="subtle" size="xs">
                    {{ item.statusLabel }}
                  </UBadge>
                  <UBadge v-if="invoiceEnabled && item.order && canSelectOrderForInvoice(item.order)" color="primary" variant="subtle" size="xs">
                    {{ t('invoice.orderEligible') }}
                  </UBadge>
                  <UButton
                    v-else-if="invoiceEnabled && item.order?.invoice"
                    variant="ghost"
                    color="neutral"
                    size="xs"
                    class="h-auto p-0"
                    @click="openInvoiceDetailById(item.order.invoice.invoice_request_id)"
                  >
                    <InvoiceStatusBadge
                      :status="item.order.invoice.status"
                      :red-flush-status="item.order.invoice.red_flush_status"
                    />
                  </UButton>
                </div>
                <p class="mt-0.5 truncate font-mono text-xs text-dimmed">
                  {{ item.subtitle }} · {{ formatTime(item.createdAt) }}
                </p>
              </div>
            </div>
            <div class="flex w-full min-w-0 max-w-full flex-wrap items-center justify-between gap-2 sm:w-auto sm:shrink-0 sm:justify-end">
              <div class="text-left font-mono tabular-nums sm:text-right">
                <div class="text-[14px] font-medium text-highlighted">{{ item.amountDisplay }}</div>
                <div v-if="item.creditedDisplay" class="text-[11px] text-muted">
                  {{ item.creditedDisplay }}
                </div>
              </div>
              <div v-if="item.order" class="flex flex-wrap items-center gap-1.5">
                <UButton
                  v-if="invoiceEnabled && canSelectOrderForInvoice(item.order)"
                  color="primary"
                  variant="soft"
                  size="xs"
                  icon="i-lucide-file-plus-2"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  :data-testid="`recharge-apply-order-${item.order.id}`"
                  v-on="invoiceApplyModal.prefetchHandlers"
                  @click="openApplyModal([item.order], [])"
                >
                  {{ t('invoice.actions.applySingle') }}
                </UButton>
                <UButton
                  v-if="item.order.status === 'PENDING'"
                  color="primary"
                  variant="soft"
                  size="xs"
                  icon="i-lucide-refresh-cw"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  :loading="verifyingOrderId === item.order.id"
                  @click="handleVerifyOrder(item.order)"
                >
                  {{ t('billing.rechargeRecords.verifyOrder') }}
                </UButton>
                <UButton
                  v-if="item.order.status === 'PENDING'"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  icon="i-lucide-arrow-right"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  @click="handleContinuePay(item.order)"
                >
                  {{ t('billing.rechargeRecords.continuePay') }}
                </UButton>
                <UButton
                  v-if="item.order.status === 'PENDING'"
                  color="warning"
                  variant="soft"
                  size="xs"
                  icon="i-lucide-x"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  @click="cancelTargetId = item.order.id"
                >
                  {{ t('payment.orders.cancel') }}
                </UButton>
                <UButton
                  v-if="canRequestRefund(item.order)"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-lucide-circle-dollar-sign"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  @click="openRefundDialog(item.order)"
                >
                  {{ t('payment.orders.requestRefund') }}
                </UButton>
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-lucide-eye"
                  class="rounded-lg max-sm:min-h-9 max-sm:px-2.5"
                  @click="detailOrder = item.order"
                >
                  {{ t('billing.rechargeRecords.viewDetail') }}
                </UButton>
              </div>
            </div>
            </li>
            </ul>

            <Pagination
              v-if="paymentEnabled && orderPagination.total > 0"
              class="bg-muted/35"
              :page="orderPagination.page"
              :total="orderPagination.total"
              :page-size="orderPagination.page_size"
              @update:page="handleOrderPageChange"
              @update:pageSize="handleOrderPageSizeChange"
            />
          </div>
        </template>

        <div
          v-if="visibleRechargeItems.length === 0 && !showRechargesSkeleton && !(loadingRecharges && !rechargesHydrated) && paymentEnabled && orderPagination.total > 0"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
        >
          <Pagination
            class="border-t-0 bg-muted/35"
            :page="orderPagination.page"
            :total="orderPagination.total"
            :page-size="orderPagination.page_size"
            @update:page="handleOrderPageChange"
            @update:pageSize="handleOrderPageSizeChange"
          />
        </div>
      </section>

      <!-- Section 3: Invoices (rendered only while invoice_enabled is on) -->
      <section
        v-if="invoiceEnabled"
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
          <div class="flex flex-wrap items-center gap-2">
            <div v-if="invoiceRecords.length > 0 || invoiceStatusFilter !== ''" class="w-36">
              <Select
                v-model="invoiceStatusFilter"
                :options="invoiceStatusFilters"
                :searchable="false"
                size="sm"
                :aria-label="t('invoice.table.status')"
                @change="handleInvoicePageChange(1)"
              />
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
        </div>

        <div
          v-if="showInvoicesSkeleton"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) divide-y divide-default/80 dark:border-accented/85"
        >
          <div class="px-4 py-3.5 sm:px-6">
            <div class="h-10 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60" />
          </div>
        </div>

        <div v-else-if="loadingInvoices && !invoicesHydrated" class="min-h-14" aria-busy="true" />

        <div
          v-else-if="invoiceRecords.length === 0 && invoicesError"
          data-testid="billing-invoices-error"
          class="flex flex-col items-center justify-center gap-2.5 rounded-2xl border border-error/30 bg-error/5 px-4 py-6 text-center"
          role="alert"
        >
          <UIcon name="i-lucide-circle-alert" class="size-5 text-error" aria-hidden="true" />
          <p class="text-[13.5px] text-highlighted">{{ invoicesError }}</p>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            class="rounded-lg"
            data-testid="billing-invoices-retry"
            @click="() => fetchMyInvoices()"
          >
            {{ t('billing.retry') }}
          </UButton>
        </div>

        <div
          v-else-if="invoiceRecords.length === 0"
          data-testid="billing-invoices-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/85 bg-default/55 px-4 py-7 text-center"
        >
          <UIcon name="i-lucide-receipt-text" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.invoices.empty') }}</p>
        </div>

        <div
          v-else
          data-testid="billing-invoices-card"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
        >
          <ul class="divide-y divide-default/80">
            <li
              v-for="inv in invoiceRecords"
              :key="inv.id"
              class="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 text-[13.5px] transition-colors hover:bg-elevated/45 sm:px-6"
            >
            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="truncate font-medium text-highlighted">{{ inv.buyer_name || inv.invoice_no }}</span>
                <InvoiceStatusBadge :status="inv.status" :red-flush-status="inv.red_flush_status" />
              </div>
              <p class="mt-0.5 truncate font-mono text-xs text-dimmed">
                {{ inv.invoice_no }}
                <template v-if="inv.order_count">
                  · {{ t('invoice.table.mergedOrdersCount', { count: inv.order_count }) }}
                </template>
                · {{ formatTime(inv.created_at) }}
              </p>
            </div>
            <div class="flex min-w-0 max-w-full flex-wrap items-center gap-2 sm:shrink-0">
              <span class="font-mono text-[14px] font-medium tabular-nums text-highlighted">
                ¥{{ Number(inv.invoice_amount_cny || 0).toFixed(2) }}
              </span>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-eye"
                class="rounded-lg"
                @click="openInvoiceDetail(inv)"
              >
                {{ t('invoice.actions.details') }}
              </UButton>
              <UButton
                v-if="canUserSync(inv)"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-refresh-cw"
                class="rounded-lg"
                :loading="syncingInvoiceId === inv.id"
                @click="handleSyncMyInvoice(inv.id)"
              >
                {{ t('invoice.actions.sync') }}
              </UButton>
              <UButton
                v-if="canDownload(inv)"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-download"
                class="rounded-lg"
                :loading="downloadingKey === `${inv.id}:pdf`"
                @click="downloadInvoicePdf(inv.id, 'pdf')"
              >
                {{ t('billing.invoices.downloadPdf') }}
              </UButton>
              <UButton
                v-if="canDownload(inv)"
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-lucide-file-down"
                class="rounded-lg"
                :loading="downloadingKey === `${inv.id}:original`"
                @click="downloadInvoicePdf(inv.id, 'original')"
              >
                {{ t('billing.invoices.downloadOriginal') }}
              </UButton>
            </div>
            </li>
          </ul>

          <Pagination
            v-if="invoicePagination.total > invoicePagination.page_size"
            class="bg-muted/35"
            :page="invoicePagination.page"
            :total="invoicePagination.total"
            :page-size="invoicePagination.page_size"
            @update:page="handleInvoicePageChange"
            @update:pageSize="handleInvoicePageSizeChange"
          />
        </div>

        <div
          v-if="invoiceRecords.length === 0 && !showInvoicesSkeleton && !(loadingInvoices && !invoicesHydrated) && invoicePagination.total > invoicePagination.page_size"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
        >
          <Pagination
            class="border-t-0 bg-muted/35"
            :page="invoicePagination.page"
            :total="invoicePagination.total"
            :page-size="invoicePagination.page_size"
            @update:page="handleInvoicePageChange"
            @update:pageSize="handleInvoicePageSizeChange"
          />
        </div>
      </section>

      <!-- Section 4: Full-Channel Ledger & Multi-Select Invoicing -->
      <section ref="ledgerSectionRef" class="space-y-4" data-testid="billing-ledger-section">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <h2 class="text-[16px] font-semibold text-highlighted">
              {{ t('billing.ledger.title') }}
            </h2>
            <p class="mt-1 text-[13px] text-muted">
              {{ invoiceEnabled ? t('invoice.ordersSelectionHint') : t('billing.ledger.subtitle') }}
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

        <div
          v-if="showLedgerSkeleton"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) divide-y divide-default/80 dark:border-accented/85"
        >
          <div v-for="i in 2" :key="i" class="px-4 py-3.5 sm:px-6">
            <div class="h-10 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60" />
          </div>
        </div>

        <div v-else-if="loadingLedger && !ledgerHydrated" class="min-h-24" aria-busy="true" />

        <div
          v-else-if="filteredLedgerItems.length === 0 && ledgerSectionError"
          data-testid="billing-ledger-error"
          class="flex flex-col items-center justify-center gap-2.5 rounded-2xl border border-error/30 bg-error/5 px-4 py-6 text-center"
          role="alert"
        >
          <UIcon name="i-lucide-circle-alert" class="size-5 text-error" aria-hidden="true" />
          <p class="text-[13.5px] text-highlighted">{{ ledgerSectionError }}</p>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            class="rounded-lg"
            data-testid="billing-ledger-retry"
            @click="retryLedger"
          >
            {{ t('billing.retry') }}
          </UButton>
        </div>

        <div
          v-else-if="filteredLedgerItems.length === 0"
          data-testid="billing-ledger-empty"
          class="flex flex-col items-center justify-center rounded-2xl border border-dashed border-accented/85 bg-default/55 px-4 py-7 text-center"
        >
          <UIcon name="i-lucide-receipt" class="size-5 text-dimmed" aria-hidden="true" />
          <p class="mt-2.5 text-[13.5px] text-muted">{{ t('billing.ledger.empty') }}</p>
        </div>

        <template v-else>
          <div
            v-if="ledgerSectionError"
            data-testid="billing-ledger-partial-error"
            class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning/30 bg-warning/10 px-3.5 py-2 text-xs text-default"
            role="alert"
          >
            <span class="inline-flex items-center gap-2">
              <UIcon name="i-lucide-triangle-alert" class="size-4 shrink-0 text-warning" aria-hidden="true" />
              {{ t('billing.partialLoadFailed') }}
            </span>
            <UButton color="neutral" variant="ghost" size="xs" icon="i-lucide-refresh-cw" @click="retryLedger">
              {{ t('billing.retry') }}
            </UButton>
          </div>

          <div
            data-testid="billing-ledger-card"
            class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
          >
            <ul class="divide-y divide-default/80">
            <li
              v-for="entry in filteredLedgerItems"
              :key="entry.key"
              class="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 text-[13.5px] transition-colors hover:bg-elevated/45 sm:px-6"
              :class="highlightEligibleRows && entry.eligible ? 'bg-primary/[0.06]' : ''"
            >
            <div class="flex min-w-0 flex-1 items-start gap-3">
              <div v-if="invoiceEnabled && entry.eligible" class="pt-0.5">
                <UCheckbox
                  :model-value="isEntrySelected(entry)"
                  :aria-label="t('invoice.selectItemAria', { id: entry.itemId })"
                  :data-testid="`invoice-select-item-${entry.itemKind}-${entry.itemId}`"
                  @update:model-value="toggleEntrySelection(entry)"
                />
              </div>
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <UBadge color="neutral" variant="subtle" size="xs">
                    {{ entry.typeLabel }}
                  </UBadge>
                  <span class="truncate font-medium text-highlighted">{{ entry.title }}</span>
                  <UBadge v-if="invoiceEnabled && entry.eligible" color="primary" variant="subtle" size="xs">
                    {{ t('invoice.orderEligible') }}
                  </UBadge>
                  <UButton
                    v-else-if="invoiceEnabled && entry.invoice"
                    variant="ghost"
                    color="neutral"
                    size="xs"
                    class="h-auto p-0"
                    @click="openInvoiceDetailById(entry.invoice.invoice_request_id)"
                  >
                    <InvoiceStatusBadge
                      :status="entry.invoice.status"
                      :red-flush-status="entry.invoice.red_flush_status"
                    />
                  </UButton>
                </div>
                <p class="mt-0.5 truncate text-xs text-dimmed">
                  {{ formatTime(entry.createdAt) }}
                  <template v-if="invoiceEnabled && entry.eligible && entry.invoiceAmountCNY > 0">
                    · ¥{{ entry.invoiceAmountCNY.toFixed(2) }}
                  </template>
                </p>
              </div>
            </div>
            <div class="flex min-w-0 max-w-full flex-wrap items-center gap-2 sm:shrink-0">
              <span
                class="font-mono text-[14px] font-medium tabular-nums"
                :class="entry.positive ? 'text-(--app-amount-positive)' : 'text-(--app-amount-negative)'"
              >
                {{ entry.amountText }}
              </span>
              <UButton
                v-if="invoiceEnabled && entry.eligible"
                color="primary"
                variant="soft"
                size="xs"
                icon="i-lucide-file-plus-2"
                class="rounded-lg"
                @click="openSingleApply(entry)"
              >
                {{ t('invoice.actions.applySingle') }}
              </UButton>
            </div>
            </li>
            </ul>

            <Pagination
              v-if="paymentEnabled && ledgerOrderPagination.total > ledgerOrderPagination.page_size && ledgerFilter === 'payment'"
              class="bg-muted/35"
              :page="ledgerOrderPagination.page"
              :total="ledgerOrderPagination.total"
              :page-size="ledgerOrderPagination.page_size"
              @update:page="handleLedgerOrderPageChange"
              @update:pageSize="handleLedgerOrderPageSizeChange"
            />

            <Pagination
              v-if="!authStore.isSimpleMode && redeemPagination.total > redeemPagination.page_size && (ledgerFilter === 'all' || ledgerFilter === 'redeem' || ledgerFilter === 'admin')"
              class="bg-muted/35"
              :page="redeemPagination.page"
              :total="redeemPagination.total"
              :page-size="redeemPagination.page_size"
              @update:page="handleRedeemPageChange"
              @update:pageSize="handleRedeemPageSizeChange"
            />
          </div>
        </template>

        <div
          v-if="filteredLedgerItems.length === 0 && !showLedgerSkeleton && !(loadingLedger && !ledgerHydrated) && ((paymentEnabled && ledgerOrderPagination.total > ledgerOrderPagination.page_size && ledgerFilter === 'payment') || (!authStore.isSimpleMode && redeemPagination.total > redeemPagination.page_size && (ledgerFilter === 'all' || ledgerFilter === 'redeem' || ledgerFilter === 'admin')))"
          class="overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-card) dark:border-accented/85"
        >
          <Pagination
            v-if="paymentEnabled && ledgerOrderPagination.total > ledgerOrderPagination.page_size && ledgerFilter === 'payment'"
            class="border-t-0 bg-muted/35"
            :page="ledgerOrderPagination.page"
            :total="ledgerOrderPagination.total"
            :page-size="ledgerOrderPagination.page_size"
            @update:page="handleLedgerOrderPageChange"
            @update:pageSize="handleLedgerOrderPageSizeChange"
          />
          <Pagination
            v-if="!authStore.isSimpleMode && redeemPagination.total > redeemPagination.page_size && (ledgerFilter === 'all' || ledgerFilter === 'redeem' || ledgerFilter === 'admin')"
            class="border-t-0 bg-muted/35"
            :page="redeemPagination.page"
            :total="redeemPagination.total"
            :page-size="redeemPagination.page_size"
            @update:page="handleRedeemPageChange"
            @update:pageSize="handleRedeemPageSizeChange"
          />
        </div>
      </section>
    </div>

    <!-- Apply Invoice Modal -->
    <InvoiceApplyModal
      v-if="applyModalOpen"
      :show="applyModalOpen"
      :orders="applyTargetOrders"
      :redeem-items="applyTargetRedeemItems"
      @close="applyModalOpen = false"
      @submitted="handleInvoiceSubmitted"
    />

    <!-- Invoice Detail Dialog (no upstream+surcharge split in user-facing UI) -->
    <BaseDialog :show="!!detailInvoice" :title="t('invoice.detail.title')" width="wide" @close="closeInvoiceDetail">
      <div v-if="detailInvoice" class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/60 p-4">
          <div>
            <div class="text-xs text-muted">{{ t('invoice.detail.invoiceNo') }}</div>
            <div class="mt-0.5 font-mono text-sm font-semibold text-highlighted">{{ detailInvoice.invoice_no }}</div>
          </div>
          <InvoiceStatusBadge :status="detailInvoice.status" :red-flush-status="detailInvoice.red_flush_status" />
        </div>

        <div class="grid grid-cols-1 gap-3 rounded-xl border border-default p-4 text-sm sm:grid-cols-2">
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerName') }}</span>
            <div class="mt-0.5 font-medium text-highlighted">{{ detailInvoice.buyer_name }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerTaxId') }}</span>
            <div class="mt-0.5 font-mono text-default">{{ detailInvoice.buyer_tax_id || '—' }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.detail.categoryAndRate') }}</span>
            <div class="mt-0.5 text-default">
              {{ t(`invoice.categories.${detailInvoice.category}`) }} · {{ t(`invoice.sellers.${detailInvoice.seller}`) }} · {{ detailInvoice.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : detailInvoice.tax_rate }}
            </div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.itemName') }}</span>
            <div class="mt-0.5 text-default">{{ detailInvoice.item_name }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.applyModal.mergedAmount') }}</span>
            <div class="mt-0.5 flex flex-wrap items-center gap-1.5 font-semibold tabular-nums text-highlighted">
              <span>¥{{ Number(detailInvoice.invoice_amount_cny || 0).toFixed(2) }}</span>
              <UBadge
                v-if="detailInvoice.include_fee"
                color="primary"
                variant="subtle"
                size="xs"
                class="rounded-full dark:bg-blue-500/15 dark:text-blue-300"
              >
                {{ t('invoice.includesFeeTag') }}
              </UBadge>
            </div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.applyModal.balanceDeduction') }}</span>
            <div class="mt-0.5 flex flex-wrap items-center gap-2 tabular-nums">
              <span class="font-semibold text-highlighted">${{ formatBalance(detailInvoice.fee_balance_amount) }}</span>
              <span class="text-xs text-muted">(¥{{ Number(detailInvoice.fee_amount_cny || 0).toFixed(2) }} · {{ detailInvoice.user_fee_rate }}%)</span>
              <UBadge v-if="detailInvoice.fee_refunded" color="success" variant="subtle" size="xs">{{ t('invoice.feeRefunded') }}</UBadge>
            </div>
          </div>
        </div>

        <div v-if="detailInvoice.reject_reason || detailInvoice.fee_refund_reason" class="rounded-xl border border-warning/30 bg-warning/10 p-3 text-xs text-default">
          <div v-if="detailInvoice.reject_reason"><strong>{{ t('invoice.detail.rejectReason') }}:</strong> {{ detailInvoice.reject_reason }}</div>
          <div v-if="detailInvoice.fee_refund_reason" class="mt-1"><strong>{{ t('invoice.detail.refundReason') }}:</strong> {{ detailInvoice.fee_refund_reason }}</div>
        </div>

        <div v-if="detailInvoice.orders?.length" class="space-y-2">
          <div class="text-xs font-medium text-muted">{{ t('invoice.detail.linkedOrders') }} ({{ detailInvoice.orders.length }})</div>
          <div class="max-h-48 overflow-y-auto rounded-xl border border-default divide-y divide-default">
            <div
              v-for="ord in detailInvoice.orders"
              :key="ord.id"
              class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3.5 py-2 text-xs tabular-nums"
            >
              <div class="min-w-0 flex-1">
                <span class="font-mono font-medium text-highlighted">#{{ ord.payment_order_id }}</span>
                <span v-if="ord.order_out_trade_no" class="ml-2 break-all font-mono text-muted">{{ ord.order_out_trade_no }}</span>
              </div>
              <span class="shrink-0 font-medium text-highlighted">¥{{ Number(ord.order_pay_amount_cny || 0).toFixed(2) }}</span>
            </div>
          </div>
        </div>

        <div v-if="detailInvoice.redeem_items?.length" class="space-y-2">
          <div class="text-xs font-medium text-muted">{{ t('invoice.detail.linkedRedeemItems') }} ({{ detailInvoice.redeem_items.length }})</div>
          <div class="max-h-48 overflow-y-auto rounded-xl border border-default divide-y divide-default">
            <div
              v-for="rdm in detailInvoice.redeem_items"
              :key="rdm.id"
              class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3.5 py-2 text-xs tabular-nums"
            >
              <div class="min-w-0 flex-1">
                <span class="font-mono font-medium text-highlighted">{{ rdm.code_display || `#${rdm.redeem_code_id}` }}</span>
                <UBadge color="neutral" variant="subtle" size="xs" class="ml-2">
                  {{ t(`invoice.redeemTypes.${rdm.redeem_type}`, rdm.redeem_type) }}
                </UBadge>
              </div>
              <span class="shrink-0 font-medium text-highlighted">¥{{ Number(rdm.item_pay_amount_cny || 0).toFixed(2) }}</span>
            </div>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap items-center justify-end gap-2">
          <UButton
            v-if="detailInvoice && canDownload(detailInvoice)"
            color="primary"
            icon="i-lucide-download"
            class="h-10 rounded-xl px-4"
            :loading="downloadingKey === `${detailInvoice.id}:pdf`"
            @click="downloadInvoicePdf(detailInvoice.id, 'pdf')"
          >
            {{ t('invoice.actions.downloadPdf') }}
          </UButton>
          <UButton
            v-if="detailInvoice && canDownload(detailInvoice)"
            color="neutral"
            variant="outline"
            icon="i-lucide-file-down"
            class="h-10 rounded-xl px-4"
            :loading="downloadingKey === `${detailInvoice.id}:original`"
            @click="downloadInvoicePdf(detailInvoice.id, 'original')"
          >
            {{ t('invoice.actions.downloadOriginal') }}
          </UButton>
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="closeInvoiceDetail">{{ t('common.close') }}</UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Order Detail Dialog -->
    <BaseDialog :show="!!detailOrder" :title="t('billing.rechargeRecords.orderDetailTitle')" width="normal" @close="detailOrder = null">
      <div v-if="detailOrder" class="space-y-3 text-sm">
        <div class="flex items-center justify-between rounded-xl border border-default bg-elevated/60 px-4 py-3">
          <span class="font-mono font-semibold text-highlighted">#{{ detailOrder.id }}</span>
          <OrderStatusBadge :status="detailOrder.status" />
        </div>
        <div class="space-y-2 rounded-xl border border-default p-4 text-xs">
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.orderNo') }}</span>
            <span class="break-all font-mono text-highlighted">{{ detailOrder.out_trade_no }}</span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.orderType') }}</span>
            <span class="text-default">
              {{ detailOrder.order_type === 'subscription' ? t('billing.rechargeRecords.orderTypeSubscription') : t('billing.rechargeRecords.orderTypeBalance') }}
            </span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.paymentMethod') }}</span>
            <span class="text-default">{{ t(`payment.methods.${detailOrder.payment_type}`, detailOrder.payment_type) }}</span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.payAmount') }}</span>
            <span class="font-semibold tabular-nums text-highlighted">
              {{ currencySymbol(detailOrder.currency) }}{{ Number(detailOrder.pay_amount ?? 0).toFixed(2) }}
            </span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.creditedAmount') }}</span>
            <span class="tabular-nums text-highlighted">${{ Number(detailOrder.amount ?? 0).toFixed(2) }}</span>
          </div>
          <div class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.orders.createdAt') }}</span>
            <span class="tabular-nums text-muted">{{ formatTime(detailOrder.created_at) }}</span>
          </div>
          <div v-if="detailOrder.completed_at" class="flex justify-between gap-2">
            <span class="text-muted">{{ t('payment.status.completed') }}</span>
            <span class="tabular-nums text-muted">{{ formatTime(detailOrder.completed_at) }}</span>
          </div>
          <div v-if="detailOrder.refund_reject_reason" class="rounded-lg border border-warning/30 bg-warning/10 p-2 text-default">
            {{ detailOrder.refund_reject_reason }}
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="detailOrder = null">
            {{ t('common.close') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Cancel Confirm Dialog -->
    <BaseDialog :show="!!cancelTargetId" :title="t('payment.orders.cancel')" width="narrow" @close="cancelTargetId = null">
      <p class="text-sm text-muted">{{ t('payment.confirmCancel') }}</p>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-3">
          <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="cancelTargetId = null">{{ t('common.cancel') }}</UButton>
          <UButton color="error" class="h-10 rounded-xl px-4" :loading="actionLoading" :disabled="actionLoading" @click="confirmCancel">{{ actionLoading ? t('common.processing') : t('payment.orders.cancel') }}</UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Refund Dialog -->
    <BaseDialog :show="!!refundTarget" :title="t('payment.orders.requestRefund')" @close="closeRefundDialog">
      <div v-if="refundTarget" class="space-y-4" data-testid="user-refund-request-dialog">
        <template v-if="refundPendingNotice">
          <UAlert
            color="warning"
            variant="subtle"
            icon="i-lucide-clock"
            :title="t('payment.orders.refundPendingTitle')"
            :description="refundPendingNotice"
            class="rounded-xl"
            data-testid="user-refund-pending-reconciliation-alert"
          />
          <div class="rounded-xl bg-muted p-4 ring ring-default">
            <div class="flex items-center justify-between gap-2 text-sm">
              <span class="text-muted">{{ t('payment.orders.orderId') }}</span>
              <span class="font-mono tabular-nums text-highlighted">#{{ refundTarget.id }}</span>
            </div>
            <div class="mt-2 flex items-center justify-between gap-2 text-sm">
              <span class="text-muted">{{ t('payment.orders.amount') }}</span>
              <span class="tabular-nums text-highlighted">${{ Number(refundTarget.amount ?? 0).toFixed(2) }}</span>
            </div>
          </div>
          <p class="text-xs leading-relaxed text-muted">
            {{ t('payment.orders.refundPendingHint') }}
          </p>
        </template>
        <template v-else>
          <UAlert
            color="warning"
            variant="subtle"
            icon="i-lucide-lock"
            :description="t('payment.orders.refundFreezeNotice')"
            class="rounded-xl"
            data-testid="user-refund-freeze-notice"
          />
          <div class="rounded-xl bg-muted p-4 ring ring-default">
            <div class="flex items-center justify-between gap-2 text-sm">
              <span class="text-muted">{{ t('payment.orders.orderId') }}</span>
              <span class="font-mono tabular-nums text-highlighted">#{{ refundTarget.id }}</span>
            </div>
            <div class="mt-2 flex items-center justify-between gap-2 text-sm">
              <span class="text-muted">{{ t('payment.orders.amount') }}</span>
              <span class="tabular-nums text-highlighted">${{ Number(refundTarget.amount ?? 0).toFixed(2) }}</span>
            </div>
            <div class="mt-2 flex items-center justify-between gap-2 text-sm">
              <span class="text-muted">{{ t('payment.orders.refundAvailableBalance') }}</span>
              <span class="tabular-nums text-highlighted" data-testid="user-refund-available-balance">{{ formatMoney(availableBalance) }}</span>
            </div>
          </div>
          <UAlert
            v-if="refundBalanceInsufficient"
            color="error"
            variant="subtle"
            icon="i-lucide-ban"
            :description="t('payment.orders.refundBalanceInsufficient', { required: formatMoney(Number(refundTarget.amount ?? 0)), available: formatMoney(availableBalance) })"
            class="rounded-xl"
            data-testid="user-refund-insufficient-balance-alert"
          />
          <UAlert
            v-if="refundErrorMessage"
            color="error"
            variant="subtle"
            icon="i-lucide-circle-alert"
            :description="refundErrorMessage"
            class="rounded-xl"
            data-testid="user-refund-error-alert"
          />
          <UFormField :label="t('payment.refundReason')">
            <UTextarea v-model="refundReason" :rows="3" class="w-full" :ui="{ base: 'rounded-xl' }" :placeholder="t('payment.refundReasonPlaceholder')" @update:model-value="refundErrorMessage = ''" />
          </UFormField>
        </template>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-3">
          <template v-if="refundPendingNotice">
            <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" data-testid="user-refund-pending-close-btn" @click="closeRefundDialog">{{ t('common.close') }}</UButton>
          </template>
          <template v-else>
            <UButton color="neutral" variant="outline" class="h-10 rounded-xl px-4" @click="closeRefundDialog">{{ t('common.cancel') }}</UButton>
            <UButton class="h-10 rounded-xl px-4" :loading="actionLoading" :disabled="actionLoading || !refundReason.trim() || refundBalanceInsufficient" data-testid="user-refund-submit-btn" @click="confirmRefund">{{ actionLoading ? t('common.processing') : t('payment.orders.requestRefund') }}</UButton>
          </template>
        </div>
      </template>
    </BaseDialog>

  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import InvoiceStatusBadge from '@/components/invoice/InvoiceStatusBadge.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'

const invoiceApplyModal = defineAsyncModal(
  () => import('@/components/invoice/InvoiceApplyModal.vue'),
  { name: 'InvoiceApplyModal', titleKey: 'invoice.applyModal.title', width: 'wide' },
)
const InvoiceApplyModal = invoiceApplyModal.component
const idleBillingModalsPrewarm = useIdleModalPrewarm([invoiceApplyModal])
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import KeyRotationGateNotice from '@/components/user/KeyRotationGateNotice.vue'
import KeyRotationRiskAckBanner from '@/components/user/KeyRotationRiskAckBanner.vue'
import { currencySymbol } from '@/components/payment/currency'
import { PAYMENT_RECOVERY_STORAGE_KEY, readPaymentRecoverySnapshot } from '@/components/payment/paymentFlow'
import { useAppStore, useAuthStore } from '@/stores'
import { apiClient } from '@/api/client'
import { paymentAPI } from '@/api/payment'
import { invoiceAPI } from '@/api/invoice'
import { isKeyRotationRequiredError } from '@/api/keyRotationGate'
import { redeemAPI, type RedeemHistoryItem } from '@/api/redeem'
import { getDepositHistory, type DepositRecord } from '@/api/crypto'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useKeyRotationGate } from '@/composables/useKeyRotationGate'
import { useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { extractApiErrorCode, extractApiErrorMetadata, extractI18nErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import type { PaymentOrder } from '@/types/payment'
import type { InvoiceRequest, OrderInvoiceSummary } from '@/types/invoice'

type LedgerFilterType = 'all' | 'payment' | 'crypto' | 'redeem' | 'admin'

interface RechargeRow {
  key: string
  title: string
  subtitle: string
  createdAt: string
  statusLabel: string
  badgeColor: 'success' | 'warning' | 'error' | 'neutral' | 'info'
  amountDisplay: string
  creditedDisplay?: string
  order?: PaymentOrder
}

interface LedgerRow {
  key: string
  itemKind: 'order' | 'redeem' | 'crypto'
  itemId: number
  category: Exclude<LedgerFilterType, 'all'>
  typeLabel: string
  title: string
  createdAt: string
  amountText: string
  positive: boolean
  eligible: boolean
  invoice: OrderInvoiceSummary | null
  invoiceAmountCNY: number
  order?: PaymentOrder
  redeemItem?: RedeemHistoryItem
}

const router = useRouter()
const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()
const { required: keyRotationRequired, status: keyRotationStatus } = useKeyRotationGate()
const riskAckActive = computed(
  () => !keyRotationRequired.value && Boolean(keyRotationStatus.value?.risk_ack_expires_at),
)

const paymentEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.payment))
const cryptoEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.crypto))
const invoiceEnabled = computed(() =>
  !authStore.isSimpleMode &&
  (typeof appStore.effectiveInvoiceEnabled === 'boolean'
    ? appStore.effectiveInvoiceEnabled
    : Boolean((appStore.cachedPublicSettings as Record<string, unknown> | null)?.invoice_enabled)),
)

const availableBalance = computed(() => Number(authStore.user?.balance ?? 0))
const frozenBalance = computed(() => Number(authStore.user?.frozen_balance ?? 0))
const bonusBalance = computed(() =>
  Number(authStore.user?.bonus_balance ?? authStore.user?.subsite_bonus_balance ?? 0),
)

const billingRechargeChannels = computed(() => {
  if (authStore.isSimpleMode) return []
  const items: Array<{ id: string; to: string; testId: string; icon: string; iconClass: string; title: string; desc: string }> = []
  if (paymentEnabled.value) {
    items.push({
      id: 'payment',
      to: '/purchase',
      testId: 'billing-recharge-cta',
      icon: 'i-lucide-credit-card',
      iconClass: 'bg-primary/12 text-primary group-hover:bg-primary/18',
      title: t('billing.rechargeChannels.onlineTitle'),
      desc: t('billing.rechargeChannels.onlineDesc'),
    })
  }
  if (cryptoEnabled.value) {
    items.push({
      id: 'crypto',
      to: '/deposit',
      testId: 'billing-crypto-cta',
      icon: 'i-lucide-wallet',
      iconClass: 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 group-hover:bg-emerald-500/18',
      title: t('billing.rechargeChannels.usdtTitle'),
      desc: t('billing.rechargeChannels.usdtDesc'),
    })
  }
  items.push({
    id: 'redeem',
    to: '/redeem',
    testId: 'billing-redeem-cta',
    icon: 'i-lucide-gift',
    iconClass: 'bg-violet-500/12 text-violet-600 dark:text-violet-400 group-hover:bg-violet-500/18',
    title: t('billing.rechargeChannels.redeemTitle'),
    desc: t('billing.rechargeChannels.redeemDesc'),
  })
  return items
})

const BILLING_ORDERS_CACHE_KEY = 'user:billing:orders'
const BILLING_LEDGER_ORDERS_CACHE_KEY = 'user:billing:ledgerOrders'
const BILLING_REDEEM_CACHE_KEY = 'user:billing:redeem'
const BILLING_INVOICES_CACHE_KEY = 'user:billing:invoices'
const BILLING_REFUND_PROVIDERS_CACHE_KEY = 'user:billing:refundProviders'
const DEPOSIT_HISTORY_CACHE_KEY = 'user:deposit:history'

interface CachedOrdersPage {
  items: PaymentOrder[]
  total: number
  page_size: number
}
interface CachedRedeemPage {
  items: RedeemHistoryItem[]
  total: number
}
interface CachedInvoicesPage {
  items: InvoiceRequest[]
  total: number
  page_size: number
}

const cachedOrders = paymentEnabled.value ? getViewCache<CachedOrdersPage>(BILLING_ORDERS_CACHE_KEY) : undefined
const cachedLedgerOrders = paymentEnabled.value ? getViewCache<CachedOrdersPage>(BILLING_LEDGER_ORDERS_CACHE_KEY) : undefined
const cachedRefundProviders = paymentEnabled.value ? getViewCache<string[]>(BILLING_REFUND_PROVIDERS_CACHE_KEY) : undefined
const cachedCryptoDeposits = cryptoEnabled.value ? getViewCache<DepositRecord[]>(DEPOSIT_HISTORY_CACHE_KEY) : undefined
const cachedRedeem = !authStore.isSimpleMode ? getViewCache<CachedRedeemPage>(BILLING_REDEEM_CACHE_KEY) : undefined
const cachedInvoices = invoiceEnabled.value ? getViewCache<CachedInvoicesPage>(BILLING_INVOICES_CACHE_KEY) : undefined

const rechargesHydrated = ref(
  (!paymentEnabled.value || Boolean(cachedOrders)) &&
  (!cryptoEnabled.value || Boolean(cachedCryptoDeposits)),
)
const invoicesHydrated = ref(!invoiceEnabled.value || Boolean(cachedInvoices))
const ledgerHydrated = ref(
  (!paymentEnabled.value || Boolean(cachedLedgerOrders)) &&
  (authStore.isSimpleMode || Boolean(cachedRedeem)) &&
  (!cryptoEnabled.value || Boolean(cachedCryptoDeposits)),
)

const loadingRecharges = ref(!rechargesHydrated.value)
const loadingInvoices = ref(!invoicesHydrated.value)
const loadingLedger = ref(!ledgerHydrated.value)
const showRechargesSkeleton = useDelayedLoading(loadingRecharges, {
  delayMs: 180,
  hasData: () => rechargesHydrated.value,
})
const showInvoicesSkeleton = useDelayedLoading(loadingInvoices, {
  delayMs: 180,
  hasData: () => invoicesHydrated.value,
})
const showLedgerSkeleton = useDelayedLoading(loadingLedger, {
  delayMs: 180,
  hasData: () => ledgerHydrated.value,
})
const actionLoading = ref(false)
const rechargesExpanded = ref(false)
const highlightEligibleRows = ref(false)

const ordersError = ref('')
const cryptoDepositsError = ref('')
const ledgerOrdersError = ref('')
const redeemError = ref('')
const invoicesError = ref('')

const orders = ref<PaymentOrder[]>(cachedOrders?.items ?? [])
const ledgerOrders = ref<PaymentOrder[]>(
  (cachedLedgerOrders?.items ?? []).filter((o) => !isCryptoPaymentOrder(o) && o.status === 'COMPLETED'),
)
const ledgerOrderPagination = reactive({
  page: 1,
  page_size: cachedLedgerOrders?.page_size ?? 20,
  total: cachedLedgerOrders?.total ?? 0,
})
const orderStatusFilter = ref('')
const orderPagination = reactive({
  page: 1,
  page_size: cachedOrders?.page_size ?? 20,
  total: cachedOrders?.total ?? 0,
})
const refundEligibleProviders = ref<Set<string>>(new Set(cachedRefundProviders ?? []))
const verifyingOrderId = ref<number | null>(null)
const detailOrder = ref<PaymentOrder | null>(null)
const cancelTargetId = ref<number | null>(null)
const refundTarget = ref<PaymentOrder | null>(null)
const refundReason = ref('')
const refundErrorMessage = ref('')
const refundPendingNotice = ref<string | null>(null)
const refundBalanceInsufficient = computed(() => {
  if (!refundTarget.value) return false
  if (refundTarget.value.order_type !== 'balance') return false
  const required = Number(refundTarget.value.amount ?? 0)
  return Number.isFinite(required) && required > 0 && availableBalance.value + 1e-6 < required
})

const cryptoDeposits = ref<DepositRecord[]>(cachedCryptoDeposits ?? [])
const redeemItems = ref<RedeemHistoryItem[]>(cachedRedeem?.items ?? [])
const redeemPagination = reactive({ page: 1, page_size: 20, total: cachedRedeem?.total ?? 0 })

const invoiceRecords = ref<InvoiceRequest[]>(cachedInvoices?.items ?? [])
const invoiceStatusFilter = ref('')
const invoicePagination = reactive({
  page: 1,
  page_size: cachedInvoices?.page_size ?? 10,
  total: cachedInvoices?.total ?? 0,
})
const detailInvoice = ref<InvoiceRequest | null>(null)
const syncingInvoiceId = ref<number | null>(null)
const downloadingKey = ref<string | null>(null)

const ledgerFilter = ref<LedgerFilterType>('all')
const billingTopRef = ref<HTMLElement | null>(null)
const ledgerSectionRef = ref<HTMLElement | null>(null)

// Cross-page persistent selection maps keyed by order ID / redeem ID
const selectedOrdersMap = reactive<Record<number, PaymentOrder>>({})
const selectedRedeemMap = reactive<Record<number, RedeemHistoryItem>>({})
const selectedOrdersList = computed(() => Object.values(selectedOrdersMap))
const selectedRedeemList = computed(() => Object.values(selectedRedeemMap))
const totalSelectedCount = computed(() => selectedOrdersList.value.length + selectedRedeemList.value.length)
const selectedTotalCNY = computed(() => {
  const orderSum = selectedOrdersList.value.reduce((sum, o) => sum + Number(o.pay_amount || 0), 0)
  const redeemSum = selectedRedeemList.value.reduce((sum, r) => sum + Number(r.invoice_amount_cny || 0), 0)
  return orderSum + redeemSum
})

const applyModalOpen = ref(false)
const applyTargetOrders = ref<PaymentOrder[]>([])
const applyTargetRedeemItems = ref<RedeemHistoryItem[]>([])

const orderStatusFilterOptions = computed(() => [
  { value: '', label: t('billing.rechargeRecords.statusFilterAll'), icon: 'i-lucide-layers' },
  { value: 'PENDING', label: t('payment.status.pending'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'COMPLETED', label: t('payment.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'REFUNDED', label: t('payment.status.refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-sky-500' },
  { value: 'FAILED', label: t('payment.status.failed'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'CANCELLED', label: t('payment.status.cancelled'), icon: 'i-lucide-ban', iconClass: 'text-muted' },
])

const invoiceStatusFilters = computed(() => [
  { value: '', label: t('common.all'), icon: 'i-lucide-layers' },
  { value: 'PENDING_REVIEW', label: t('invoice.status.pendingReview'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'PROCESSING', label: t('invoice.status.processing'), icon: 'i-lucide-loader-circle', iconClass: 'text-sky-500' },
  { value: 'COMPLETED', label: t('invoice.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'REJECTED', label: t('invoice.status.rejected'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'CANCELLED', label: t('invoice.status.cancelled'), icon: 'i-lucide-ban', iconClass: 'text-muted' },
])

const ledgerFilterOptions = computed(() => [
  { value: 'all', label: t('billing.ledger.filterAll') },
  { value: 'payment', label: t('billing.ledger.filterPayment') },
  { value: 'crypto', label: t('billing.ledger.filterCrypto') },
  { value: 'redeem', label: t('billing.ledger.filterRedeem') },
  { value: 'admin', label: t('billing.ledger.filterAdmin') },
])

function formatMoney(value: number): string {
  if (!Number.isFinite(value)) return '$0.00'
  return `$${value.toFixed(2)}`
}

function formatBalance(val: number): string {
  const num = Number(val || 0)
  if (Math.abs(num - Math.round(num * 100) / 100) < 1e-6) {
    return num.toFixed(2)
  }
  return num.toFixed(4)
}

function formatTime(iso: string | undefined): string {
  if (!iso) return '—'
  try {
    return formatDateTime(iso)
  } catch {
    return iso
  }
}

function isCryptoPaymentOrder(order: PaymentOrder): boolean {
  const pt = (order.payment_type || '').toLowerCase()
  const pk = ((order as unknown as { provider_key?: string }).provider_key || '').toLowerCase()
  return (
    pt === 'crypto' ||
    pt === 'epusdt' ||
    pt.includes('usdt') ||
    pt.includes('crypto') ||
    pk === 'crypto'
  )
}

function isNativeCryptoShadowOrder(order: PaymentOrder): boolean {
  const pt = (order.payment_type || '').toLowerCase()
  const pk = ((order as unknown as { provider_key?: string }).provider_key || '').toLowerCase()
  return pt === 'crypto' || pk === 'crypto'
}

function orderStatusBadge(status: string): { label: string; color: RechargeRow['badgeColor'] } {
  switch (status) {
    case 'COMPLETED':
      return { label: t('payment.status.completed'), color: 'success' }
    case 'PENDING':
    case 'PAID':
    case 'RECHARGING':
      return { label: t(`payment.status.${status.toLowerCase()}`, status), color: 'warning' }
    case 'REFUNDED':
    case 'PARTIALLY_REFUNDED':
      return { label: t(`payment.status.${status.toLowerCase()}`, status), color: 'info' }
    case 'FAILED':
    case 'CANCELLED':
    case 'EXPIRED':
      return { label: t(`payment.status.${status.toLowerCase()}`, status), color: 'error' }
    default:
      return { label: status, color: 'neutral' }
  }
}

function formatCryptoChainLabel(chain: string, token?: string): string {
  const normalizedToken = (token || '').trim().toUpperCase()
  switch ((chain || '').trim().toLowerCase()) {
    case 'bsc':
      return normalizedToken === 'BNB' ? 'BSC' : 'BSC (BEP20)'
    case 'ethereum':
      return normalizedToken === 'ETH' ? 'Ethereum' : 'Ethereum (ERC20)'
    case 'polygon':
      return 'Polygon (PoS)'
    case 'plasma':
      return 'Plasma'
    case 'arbitrum':
      return 'Arbitrum One'
    case 'base':
      return 'Base'
    case 'xlayer':
      return 'X Layer'
    case 'solana':
      return 'Solana'
    default:
      return chain
  }
}

const allRechargeItems = computed<RechargeRow[]>(() => {
  const rows: RechargeRow[] = []
  for (const order of orders.value) {
    // Eliminate native on-chain crypto shadow duplication (rendered from cryptoDeposits below),
    // while keeping gateway orders like epusdt visible with their pay/verify/cancel actions.
    if (isNativeCryptoShadowOrder(order)) continue
    const status = orderStatusBadge(order.status)
    const payNum = Number(order.pay_amount ?? order.amount ?? 0)
    const credNum = Number(order.amount ?? 0)
    const sym = currencySymbol(order.currency)
    rows.push({
      key: `order-${order.id}`,
      title: `${t('billing.rechargeRecords.channelOnline')} · ${t(`payment.methods.${order.payment_type}`, order.payment_type || 'Order')}`,
      subtitle: order.out_trade_no || `#${order.id}`,
      createdAt: order.created_at,
      statusLabel: status.label,
      badgeColor: status.color,
      amountDisplay: order.currency ? `${sym}${payNum.toFixed(2)}` : formatMoney(credNum),
      creditedDisplay: order.currency && order.pay_amount !== order.amount ? `+${formatMoney(credNum)}` : undefined,
      order,
    })
  }
  if (!orderStatusFilter.value && orderPagination.page === 1) {
    for (const [idx, dep] of cryptoDeposits.value.entries()) {
      const depStatus = formatCryptoDepositStatus(dep.status)
      const chainLabel = formatCryptoChainLabel(dep.chain, dep.token)
      rows.push({
        key: `crypto-${dep.chain}-${dep.tx_hash || dep.created_at}-${idx}`,
        title: `${t('billing.rechargeRecords.channelCrypto')} · ${dep.token} (${chainLabel})`,
        subtitle: dep.tx_hash ? `${dep.tx_hash.slice(0, 10)}…` : chainLabel,
        createdAt: dep.created_at,
        statusLabel: depStatus.label,
        badgeColor: depStatus.color,
        amountDisplay: formatMoney(Number(dep.credited ?? 0)),
      })
    }
  }
  return rows.sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
})

function formatCryptoDepositStatus(status: string): { label: string; color: RechargeRow['badgeColor'] } {
  switch (status) {
    case 'credited':
    case 'confirmed':
      return { label: t('deposit.statusCredited'), color: 'success' }
    case 'pending':
      return { label: t('deposit.statusPending'), color: 'warning' }
    case 'confirming':
      return { label: t('deposit.statusConfirming'), color: 'warning' }
    case 'provisional':
      return { label: t('deposit.statusProvisional'), color: 'info' }
    case 'revoked':
      return { label: t('deposit.statusRevoked'), color: 'error' }
    case 'reverted':
      return { label: t('deposit.statusReverted'), color: 'error' }
    case 'ignored':
      return { label: t('deposit.statusIgnored'), color: 'neutral' }
    default:
      return { label: status, color: 'neutral' }
  }
}

const hasMoreRecharges = computed(() => allRechargeItems.value.length > 5 || orderPagination.total > 5)

const rechargesError = computed(() => {
  if (paymentEnabled.value && ordersError.value) return ordersError.value
  if (cryptoEnabled.value && !orderStatusFilter.value && orderPagination.page === 1 && cryptoDepositsError.value) {
    return cryptoDepositsError.value
  }
  return ''
})

const ledgerSectionError = computed(() => {
  switch (ledgerFilter.value) {
    case 'payment':
      return paymentEnabled.value ? ledgerOrdersError.value : ''
    case 'crypto':
      return cryptoEnabled.value ? cryptoDepositsError.value : ''
    case 'redeem':
    case 'admin':
      return !authStore.isSimpleMode ? redeemError.value : ''
    default:
      return (
        (paymentEnabled.value ? ledgerOrdersError.value : '') ||
        (!authStore.isSimpleMode ? redeemError.value : '') ||
        (cryptoEnabled.value ? cryptoDepositsError.value : '')
      )
  }
})

const visibleRechargeItems = computed<RechargeRow[]>(() => {
  if (rechargesExpanded.value || orderStatusFilter.value !== '' || orderPagination.page > 1) {
    return allRechargeItems.value
  }
  return allRechargeItems.value.slice(0, 5)
})

function isShadowPaymentRedeemItem(item: RedeemHistoryItem): boolean {
  if (item.type === 'payment_balance') return true
  const code = String(item.code || '').trim().toLowerCase()
  const codePrefix = String(item.code_prefix || '').trim().toLowerCase()
  const codeDisplay = String((item as unknown as { code_display?: string }).code_display || '').trim().toLowerCase()
  return (
    code.startsWith('pay-') ||
    code.startsWith('crypto-') ||
    codePrefix.startsWith('pay-') ||
    codePrefix.startsWith('crypto-') ||
    codeDisplay.startsWith('pay-') ||
    codeDisplay.startsWith('crypto-')
  )
}

function isMonetaryRedeemType(type: string | undefined): boolean {
  // Strictly exclude payment_balance (shadow of online/crypto order) and non-monetary types.
  return (
    type === 'balance' ||
    type === 'admin_balance' ||
    type === 'affiliate_balance' ||
    type === 'crypto_revoke' ||
    type === 'invoice_fee' ||
    type === 'invoice_fee_refund' ||
    type === 'bonus' ||
    type === 'subsite_bonus'
  )
}

function resolveRedeemTypeLabel(type: string | undefined): string {
  switch (type) {
    case 'balance':
      return t('billing.ledger.typeRedeem')
    case 'admin_balance':
      return t('billing.ledger.typeAdminAdjust')
    case 'affiliate_balance':
      return t('billing.ledger.typeAffiliate')
    case 'crypto_revoke':
      return t('billing.ledger.typeCryptoRevoke')
    case 'invoice_fee':
      return t('billing.ledger.typeInvoiceFee')
    case 'invoice_fee_refund':
      return t('billing.ledger.typeInvoiceFeeRefund')
    case 'bonus':
    case 'subsite_bonus':
      return t('billing.ledger.typeBonus')
    default:
      return t('billing.ledger.typeRedeem')
  }
}

function canSelectOrderForInvoice(order: PaymentOrder): boolean {
  if (!invoiceEnabled.value) return false
  if (order.status !== 'COMPLETED') return false
  if (Number(order.refund_amount || 0) > 0) return false
  if (order.order_type && order.order_type !== 'balance' && order.order_type !== 'subscription') return false
  if (order.currency && order.currency.toUpperCase() !== 'CNY') return false
  if (isCryptoPaymentOrder(order)) return false
  const payAmountCNY = Number(order.pay_amount ?? order.amount ?? 0)
  if (payAmountCNY < 0.01) return false
  if (order.invoice) return false
  return true
}

function canSelectRedeemForInvoice(item: RedeemHistoryItem): boolean {
  if (!invoiceEnabled.value) return false
  if (isShadowPaymentRedeemItem(item)) return false
  if (item.status !== 'used') return false
  if (item.type !== 'balance') return false
  if (!(Number(item.value || 0) > 0)) return false
  if (item.invoice_eligible !== true) return false
  if (Number(item.invoice_amount_cny || 0) < 0.01) return false
  if (item.invoice) return false
  return true
}

const allLedgerItems = computed<LedgerRow[]>(() => {
  const rows: LedgerRow[] = []
  for (const order of ledgerOrders.value) {
    if (order.status !== 'COMPLETED' || isCryptoPaymentOrder(order)) continue
    const payAmountCNY = Number(order.pay_amount ?? order.amount ?? 0)
    rows.push({
      key: `pay-${order.id}`,
      itemKind: 'order',
      itemId: order.id,
      category: 'payment',
      typeLabel: t('billing.ledger.typePayment'),
      title: order.out_trade_no || `#${order.id}`,
      createdAt: order.completed_at || order.paid_at || order.created_at,
      amountText: `+${formatMoney(Number(order.amount ?? 0))}`,
      positive: true,
      eligible: canSelectOrderForInvoice(order),
      invoice: order.invoice ?? null,
      invoiceAmountCNY: payAmountCNY,
      order,
    })
  }
  for (const item of redeemItems.value) {
    if (isShadowPaymentRedeemItem(item) || !isMonetaryRedeemType(item.type)) continue
    const val = Number(item.value ?? 0)
    const isAdminCredit = item.type === 'admin_balance'
    rows.push({
      key: `redeem-${item.id}`,
      itemKind: 'redeem',
      itemId: item.id,
      category: isAdminCredit ? 'admin' : 'redeem',
      typeLabel: resolveRedeemTypeLabel(item.type),
      title: item.notes?.trim() || item.code,
      createdAt: item.used_at || item.created_at,
      amountText: `${val >= 0 ? '+' : '-'}${formatMoney(Math.abs(val))}`,
      positive: val >= 0,
      eligible: canSelectRedeemForInvoice(item),
      invoice: item.invoice ?? null,
      invoiceAmountCNY: Number(item.invoice_amount_cny || 0),
      redeemItem: item,
    })
  }
  for (const [idx, dep] of cryptoDeposits.value.entries()) {
    const val = Number(dep.credited ?? 0)
    if (!Number.isFinite(val) || val === 0) continue
    rows.push({
      key: `dep-${dep.chain}-${dep.tx_hash || dep.created_at}-${idx}`,
      itemKind: 'crypto',
      itemId: idx,
      category: 'crypto',
      typeLabel: t('billing.ledger.typeCrypto'),
      title: `${dep.token} · ${formatCryptoChainLabel(dep.chain, dep.token)}`,
      createdAt: dep.credited_at || dep.created_at,
      amountText: `+${formatMoney(val)}`,
      positive: true,
      eligible: false,
      invoice: null,
      invoiceAmountCNY: 0,
    })
  }
  return rows.sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
})

const filteredLedgerItems = computed(() => {
  if (ledgerFilter.value === 'all') return allLedgerItems.value
  return allLedgerItems.value.filter((row) => row.category === ledgerFilter.value)
})

const eligibleLedgerCount = computed(() => {
  const seenOrderIds = new Set<number>()
  let count = 0
  for (const row of allLedgerItems.value) {
    if (!row.eligible) continue
    if (row.itemKind === 'order') seenOrderIds.add(row.itemId)
    count++
  }
  for (const order of orders.value) {
    if (!seenOrderIds.has(order.id) && canSelectOrderForInvoice(order)) {
      count++
    }
  }
  return count
})

function toggleOrderSelection(order: PaymentOrder) {
  if (!canSelectOrderForInvoice(order)) return
  if (selectedOrdersMap[order.id]) {
    delete selectedOrdersMap[order.id]
    return
  }
  if (totalSelectedCount.value >= 100) {
    appStore.showError(t('invoice.errors.INVALID_ORDER_SELECTION'))
    return
  }
  selectedOrdersMap[order.id] = order
}

function isEntrySelected(entry: LedgerRow): boolean {
  if (entry.itemKind === 'order') return Boolean(selectedOrdersMap[entry.itemId])
  if (entry.itemKind === 'redeem') return Boolean(selectedRedeemMap[entry.itemId])
  return false
}

function toggleEntrySelection(entry: LedgerRow) {
  if (!entry.eligible) return
  if (entry.itemKind === 'order' && entry.order) {
    toggleOrderSelection(entry.order)
    return
  }
  if (entry.itemKind === 'redeem' && entry.redeemItem) {
    if (selectedRedeemMap[entry.itemId]) {
      delete selectedRedeemMap[entry.itemId]
    } else {
      if (totalSelectedCount.value >= 100) {
        appStore.showError(t('invoice.errors.INVALID_ORDER_SELECTION'))
        return
      }
      selectedRedeemMap[entry.itemId] = entry.redeemItem
    }
  }
}

function clearSelection() {
  for (const key of Object.keys(selectedOrdersMap)) {
    delete selectedOrdersMap[Number(key)]
  }
  for (const key of Object.keys(selectedRedeemMap)) {
    delete selectedRedeemMap[Number(key)]
  }
}

function scrollToBillingTop() {
  const el = billingTopRef.value
  if (!el || typeof el.scrollIntoView !== 'function') return
  const reduceMotion =
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  el.scrollIntoView({ behavior: reduceMotion ? 'auto' : 'smooth', block: 'start' })
}

function openApplyModal(targetOrders: PaymentOrder[], targetRedeemItems: RedeemHistoryItem[]) {
  if (targetOrders.length + targetRedeemItems.length === 0) return
  if (keyRotationRequired.value) {
    appStore.showError(t('keyRotationGate.description'))
    scrollToBillingTop()
    return
  }
  applyTargetOrders.value = [...targetOrders]
  applyTargetRedeemItems.value = [...targetRedeemItems]
  applyModalOpen.value = true
}

function openSingleApply(entry: LedgerRow) {
  if (!entry.eligible) return
  if (entry.itemKind === 'order' && entry.order) {
    openApplyModal([entry.order], [])
  } else if (entry.itemKind === 'redeem' && entry.redeemItem) {
    openApplyModal([], [entry.redeemItem])
  }
}

let highlightTimer: ReturnType<typeof setTimeout> | null = null
const revokeObjectUrlTimers = new Set<ReturnType<typeof setTimeout>>()

function handleApplyInvoice() {
  // invoiceEnabled already folds in simple-mode exclusion.
  if (!invoiceEnabled.value) return
  if (keyRotationRequired.value) {
    appStore.showError(t('keyRotationGate.description'))
    scrollToBillingTop()
    return
  }
  if (totalSelectedCount.value > 0) {
    openApplyModal(selectedOrdersList.value, selectedRedeemList.value)
    return
  }
  ledgerSectionRef.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  if (eligibleLedgerCount.value > 0) {
    highlightEligibleRows.value = true
    if (highlightTimer) clearTimeout(highlightTimer)
    highlightTimer = setTimeout(() => {
      highlightEligibleRows.value = false
    }, 2200)
  } else if (ordersError.value || ledgerOrdersError.value || redeemError.value) {
    appStore.showError(t('billing.loadFailed'))
  } else {
    appStore.showError(t('billing.invoices.noEligibleHint'))
  }
}

function canUserSync(inv: InvoiceRequest): boolean {
  return inv.status !== 'PENDING_REVIEW' && inv.status !== 'REJECTED' && inv.status !== 'CANCELLED'
}

function canDownload(inv: InvoiceRequest): boolean {
  return inv.status === 'COMPLETED' && inv.downloadable && inv.red_flush_status !== 'COMPLETED'
}

let invoiceDetailSeq = 0

function closeInvoiceDetail() {
  invoiceDetailSeq++
  detailInvoice.value = null
}

async function openInvoiceDetail(inv: InvoiceRequest) {
  const reqSeq = ++invoiceDetailSeq
  detailInvoice.value = inv
  if (typeof invoiceAPI.getMyInvoice === 'function') {
    try {
      const res = await invoiceAPI.getMyInvoice(inv.id)
      if (!disposed && reqSeq === invoiceDetailSeq && detailInvoice.value?.id === inv.id) {
        detailInvoice.value = res.data
      }
    } catch {
      // Keep list snapshot visible if detail fetch fails.
    }
  }
}

async function openInvoiceDetailById(invoiceId: number) {
  const reqSeq = ++invoiceDetailSeq
  try {
    const res = await invoiceAPI.getMyInvoice(invoiceId)
    if (!disposed && reqSeq === invoiceDetailSeq) {
      detailInvoice.value = res.data
    }
  } catch (err: unknown) {
    if (!disposed && reqSeq === invoiceDetailSeq) {
      appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
    }
  }
}

async function handleSyncMyInvoice(invoiceId: number) {
  syncingInvoiceId.value = invoiceId
  try {
    const res = await invoiceAPI.syncMyInvoice(invoiceId)
    invalidateViewCache('user:billing')
    const idx = invoiceRecords.value.findIndex((i) => i.id === invoiceId)
    if (idx >= 0) invoiceRecords.value[idx] = res.data
    if (detailInvoice.value?.id === invoiceId) detailInvoice.value = res.data
    appStore.showSuccess(t('invoice.messages.syncSuccess'))
    void authStore.refreshUser?.({ force: true, bypassInflight: true })
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    syncingInvoiceId.value = null
  }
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

function extractFilenameFromHeaders(headers: unknown, fallback: string): string {
  if (!headers || typeof headers !== 'object') return fallback
  const maybeGetter = (headers as { get?: (name: string) => unknown }).get
  let disposition = ''
  if (typeof maybeGetter === 'function') {
    const val = maybeGetter.call(headers, 'content-disposition')
    if (typeof val === 'string') disposition = val
  } else {
    for (const [key, value] of Object.entries(headers as Record<string, unknown>)) {
      if (key.toLowerCase() === 'content-disposition' && typeof value === 'string') {
        disposition = value
        break
      }
    }
  }
  const match = disposition.match(/filename="?([^";]+)"?/i)
  return match?.[1] || fallback
}

async function isLikelyPdfPayload(blob: Blob): Promise<boolean> {
  try {
    const head = await blob.slice(0, 64).text()
    const trimmed = head.trimStart()
    return trimmed.startsWith('%PDF-')
  } catch {
    return false
  }
}

async function isHtmlOrJsonErrorPayload(blob: Blob): Promise<boolean> {
  try {
    const head = await blob.slice(0, 64).text()
    const lower = head.trimStart().toLowerCase()
    return (
      lower.startsWith('<!doctype') ||
      lower.startsWith('<html') ||
      lower.startsWith('<svg') ||
      lower.startsWith('<?xml') ||
      lower.startsWith('{') ||
      lower.startsWith('[')
    )
  } catch {
    return true
  }
}

async function downloadInvoicePdf(id: number, format: 'pdf' | 'original' = 'pdf') {
  if (!Number.isSafeInteger(id) || id <= 0) {
    appStore.showError(t('common.error'))
    return
  }
  const safeId = String(id).replace(/[^0-9]/g, '')
  if (!safeId) {
    appStore.showError(t('common.error'))
    return
  }
  const key = `${safeId}:${format}`
  downloadingKey.value = key
  try {
    const response = await apiClient.get(`/payment/invoices/${safeId}/download`, {
      params: { format },
      responseType: 'blob',
    })
    const blob = response?.data
    if (!(blob instanceof Blob) || blob.size <= 0) {
      appStore.showError(t('common.error'))
      return
    }
    const blobMime = (blob.type || '').split(';')[0].trim().toLowerCase()
    const headerMime = extractContentTypeHeader((response as { headers?: unknown })?.headers)
    if (format === 'pdf') {
      if (!ALLOWED_INVOICE_PDF_MIMES.has(blobMime) || !ALLOWED_INVOICE_PDF_MIMES.has(headerMime)) {
        appStore.showError(t('common.error'))
        return
      }
      if (!blobMime && !headerMime && !(await isLikelyPdfPayload(blob))) {
        appStore.showError(t('common.error'))
        return
      }
    } else if (blobMime.includes('html') || headerMime.includes('html') || (await isHtmlOrJsonErrorPayload(blob))) {
      appStore.showError(t('common.error'))
      return
    }
    const fallbackName = `invoice-${safeId}.${format === 'pdf' ? 'pdf' : 'bin'}`
    const filename = extractFilenameFromHeaders((response as { headers?: unknown })?.headers, fallbackName)
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.rel = 'noopener noreferrer'
    document.body.appendChild(link)
    link.click()
    link.remove()
    const revokeTimer = setTimeout(() => {
      revokeObjectUrlTimers.delete(revokeTimer)
      if (typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
        URL.revokeObjectURL(url)
      }
    }, 1000)
    revokeObjectUrlTimers.add(revokeTimer)
  } catch {
    appStore.showError(t('common.error'))
  } finally {
    downloadingKey.value = null
  }
}

function canRequestRefund(order: PaymentOrder): boolean {
  if (!paymentEnabled.value) return false
  if (order.status !== 'COMPLETED') return false
  if (order.invoice) return false
  if (!order.provider_instance_id) return false
  return refundEligibleProviders.value.has(order.provider_instance_id)
}

async function loadRefundEligibility() {
  if (!paymentEnabled.value || typeof paymentAPI.getRefundEligibleProviders !== 'function') return
  const cacheGen = getViewCacheGeneration()
  try {
    const res = await paymentAPI.getRefundEligibleProviders()
    if (disposed || !isViewCacheGenerationCurrent(cacheGen)) return
    const ids = res.data?.provider_instance_ids || []
    setViewCache(BILLING_REFUND_PROVIDERS_CACHE_KEY, ids, { generation: cacheGen })
    refundEligibleProviders.value = new Set(ids)
  } catch {
    // Ignore — default to hiding refund button.
  }
}

async function handleVerifyOrder(order: PaymentOrder) {
  if (typeof paymentAPI.verifyOrder !== 'function') return
  verifyingOrderId.value = order.id
  try {
    const res = await paymentAPI.verifyOrder(order.out_trade_no)
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')
    if (res.data?.status === 'COMPLETED') {
      appStore.showSuccess(t('billing.rechargeRecords.verifySuccess'))
      await Promise.all([
        fetchOrdersPage(),
        fetchLedgerOrders(),
        authStore.refreshUser?.({ force: true, bypassInflight: true }),
      ])
    } else {
      appStore.showSuccess(t('billing.rechargeRecords.verifyPending'))
      await fetchOrdersPage()
    }
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    verifyingOrderId.value = null
  }
}

function handleContinuePay(order: PaymentOrder) {
  if (typeof window !== 'undefined') {
    try {
      const snapshot = readPaymentRecoverySnapshot(
        window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY),
      )
      if (snapshot && snapshot.orderId === order.id && snapshot.qrCode) {
        void router.push({
          path: '/payment/qrcode',
          query: {
            order_id: String(order.id),
            qr: snapshot.qrCode,
            pay_url: snapshot.payUrl || undefined,
            payment_type: snapshot.paymentType || order.payment_type,
            expires_at: snapshot.expiresAt || order.expires_at,
          },
        })
        return
      }
    } catch {
      // Fall back to /purchase
    }
  }
  void router.push({ path: '/purchase', query: { tab: 'recharge' } })
}

async function confirmCancel() {
  if (!cancelTargetId.value || typeof paymentAPI.cancelOrder !== 'function') return
  actionLoading.value = true
  try {
    await paymentAPI.cancelOrder(cancelTargetId.value)
    invalidateViewCache('user:billing')
    appStore.showSuccess(t('billing.rechargeRecords.cancelSuccess'))
    cancelTargetId.value = null
    await fetchOrdersPage()
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    actionLoading.value = false
  }
}

function openRefundDialog(order: PaymentOrder) {
  refundTarget.value = order
  refundReason.value = ''
  refundErrorMessage.value = ''
  refundPendingNotice.value = null
}

function closeRefundDialog() {
  refundTarget.value = null
  refundReason.value = ''
  refundErrorMessage.value = ''
  refundPendingNotice.value = null
}

function formatRefundRequestError(err: unknown): string {
  const code = extractApiErrorCode(err)
  if (code === 'AUTO_REFUND_FAILED') {
    const metadata = extractApiErrorMetadata(err)
    const sanitizedReason =
      typeof metadata?.sanitized_reason === 'string' ? metadata.sanitized_reason.trim() : ''
    if (sanitizedReason) {
      return t('payment.errors.AUTO_REFUND_FAILED', { sanitized_reason: sanitizedReason })
    }
    return t('payment.errors.AUTO_REFUND_FAILED_GENERIC')
  }
  return extractI18nErrorMessage(err, t, 'payment.errors', t('common.error'))
}

async function confirmRefund() {
  if (!refundTarget.value || !refundReason.value.trim() || refundBalanceInsufficient.value || refundPendingNotice.value || typeof paymentAPI.requestRefund !== 'function') return
  actionLoading.value = true
  refundErrorMessage.value = ''
  try {
    const res = await paymentAPI.requestRefund(refundTarget.value.id, { reason: refundReason.value.trim() })
    const data = res?.data
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')

    if (data?.auto_refund_status === 'pending_reconciliation') {
      const notice = t('billing.rechargeRecords.refundPendingReconciliation')
      refundPendingNotice.value = notice
      appStore.showWarning?.(notice, 6000)
      await Promise.all([
        fetchOrdersPage(),
        fetchLedgerOrders(),
        authStore.refreshUser?.({ force: true, bypassInflight: true }),
      ])
      return
    }

    if (data?.auto_refund_status === 'refunded') {
      appStore.showSuccess(t('billing.rechargeRecords.refundAutoSuccess'))
    } else if (data?.auto_refund_fallback_reason === 'amount_exceeds_limit') {
      appStore.showSuccess(t('billing.rechargeRecords.refundManualReviewLimit'))
    } else {
      appStore.showSuccess(t('billing.rechargeRecords.refundSuccess'))
    }
    closeRefundDialog()
    await Promise.all([
      fetchOrdersPage(),
      fetchLedgerOrders(),
      authStore.refreshUser?.({ force: true, bypassInflight: true }),
    ])
  } catch (err: unknown) {
    const code = extractApiErrorCode(err)
    const msg = formatRefundRequestError(err)
    refundErrorMessage.value = msg
    appStore.showError(msg)
    if (
      code === 'AUTO_REFUND_FAILED' ||
      code === 'BALANCE_NOT_ENOUGH' ||
      code === 'REFUND_UNRESOLVED_GATEWAY_ATTEMPT' ||
      code === 'CONFLICT'
    ) {
      invalidateViewCache('user:billing')
      invalidateViewCache('user:dashboard')
      await Promise.allSettled([
        fetchOrdersPage(),
        fetchLedgerOrders(),
        authStore.refreshUser?.({ force: true, bypassInflight: true }),
      ])
    }
  } finally {
    actionLoading.value = false
  }
}

let disposed = false
let billingLoadGeneration = 0
let ordersRequestSeq = 0
let ledgerOrdersRequestSeq = 0
let redeemRequestSeq = 0
let invoiceRequestSeq = 0
let cryptoDepositsRequestSeq = 0

// Per-operation loading tokens ensure concurrent retries/fetches never clear a
// section's loading flag prematurely or get stuck true when an unrelated source
// request advances its own sequence counter.
const activeRechargesLoads = new Set<symbol>()
const activeLedgerLoads = new Set<symbol>()

function beginRechargesLoad(): symbol {
  const token = Symbol('recharges-load')
  activeRechargesLoads.add(token)
  loadingRecharges.value = true
  return token
}

function endRechargesLoad(token: symbol) {
  activeRechargesLoads.delete(token)
  if (!disposed) {
    loadingRecharges.value = activeRechargesLoads.size > 0
  }
}

function beginLedgerLoad(): symbol {
  const token = Symbol('ledger-load')
  activeLedgerLoads.add(token)
  loadingLedger.value = true
  return token
}

function endLedgerLoad(token: symbol) {
  activeLedgerLoads.delete(token)
  if (!disposed) {
    loadingLedger.value = activeLedgerLoads.size > 0
  }
}

const RAW_TRANSPORT_ERROR_RE = /^(request failed with status code \d+|network error|timeout of \d+ms exceeded|econnaborted|err_network)/i

function formatLoadError(err: unknown, namespace: string): string {
  if (isKeyRotationRequiredError(err)) {
    return t('keyRotationGate.description')
  }
  const msg = extractI18nErrorMessage(err, t, namespace, '').trim()
  if (!msg || RAW_TRANSPORT_ERROR_RE.test(msg)) {
    return t('billing.loadFailed')
  }
  return msg
}

async function fetchOrdersPage(manageLoading = true) {
  const reqSeq = ++ordersRequestSeq
  if (!paymentEnabled.value) {
    orders.value = []
    orderPagination.total = 0
    ordersError.value = ''
    if (manageLoading && activeRechargesLoads.size === 0) loadingRecharges.value = false
    return
  }
  const gen = billingLoadGeneration
  const cacheGen = getViewCacheGeneration()
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed ||
    gen !== billingLoadGeneration ||
    reqSeq !== ordersRequestSeq ||
    (authStore.user?.id ?? null) !== accountId ||
    !isViewCacheGenerationCurrent(cacheGen)
  const loadToken = manageLoading ? beginRechargesLoad() : null
  ordersError.value = ''
  try {
    const params: { page: number; page_size: number; status?: string } = {
      page: orderPagination.page,
      page_size: orderPagination.page_size,
      status: orderStatusFilter.value || undefined,
    }
    const res = await paymentAPI.getMyOrders(params)
    if (isStale()) return
    const nextOrders = Array.isArray(res.data?.items) ? res.data.items : []
    orders.value = nextOrders
    orderPagination.total = Number(res.data?.total ?? 0)
    if ((res.data?.page_size ?? 0) > 0) {
      orderPagination.page_size = res.data.page_size
    }
    if (orderPagination.page === 1 && !orderStatusFilter.value) {
      setViewCache(
        BILLING_ORDERS_CACHE_KEY,
        {
          items: nextOrders,
          total: orderPagination.total,
          page_size: orderPagination.page_size,
        },
        { generation: cacheGen },
      )
    }
    for (const o of orders.value) {
      if (selectedOrdersMap[o.id] && !canSelectOrderForInvoice(o)) {
        delete selectedOrdersMap[o.id]
      }
    }
  } catch (err: unknown) {
    if (!isStale()) {
      orders.value = []
      ordersError.value = formatLoadError(err, 'payment.errors')
      if (!isKeyRotationRequiredError(err)) {
        appStore.showError(ordersError.value)
      }
    }
  } finally {
    if (loadToken !== null) {
      endRechargesLoad(loadToken)
    }
  }
}

async function fetchCryptoDeposits() {
  const reqSeq = ++cryptoDepositsRequestSeq
  if (!cryptoEnabled.value) {
    cryptoDeposits.value = []
    cryptoDepositsError.value = ''
    return
  }
  const gen = billingLoadGeneration
  const cacheGen = getViewCacheGeneration()
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed ||
    gen !== billingLoadGeneration ||
    reqSeq !== cryptoDepositsRequestSeq ||
    (authStore.user?.id ?? null) !== accountId ||
    !isViewCacheGenerationCurrent(cacheGen)
  cryptoDepositsError.value = ''
  try {
    const list = await getDepositHistory()
    if (isStale()) return
    const nextDeposits = Array.isArray(list) ? list : []
    cryptoDeposits.value = nextDeposits
    setViewCache(DEPOSIT_HISTORY_CACHE_KEY, nextDeposits, { generation: cacheGen })
  } catch (err: unknown) {
    if (!isStale()) {
      cryptoDeposits.value = []
      cryptoDepositsError.value = formatLoadError(err, 'crypto.errors')
    }
  }
}

async function fetchRedeemPage(manageLoading = true) {
  const reqSeq = ++redeemRequestSeq
  if (authStore.isSimpleMode) {
    redeemItems.value = []
    redeemPagination.total = 0
    redeemError.value = ''
    if (manageLoading && activeLedgerLoads.size === 0) loadingLedger.value = false
    return
  }
  const gen = billingLoadGeneration
  const cacheGen = getViewCacheGeneration()
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed ||
    gen !== billingLoadGeneration ||
    reqSeq !== redeemRequestSeq ||
    (authStore.user?.id ?? null) !== accountId ||
    !isViewCacheGenerationCurrent(cacheGen)
  const loadToken = manageLoading ? beginLedgerLoad() : null
  redeemError.value = ''
  try {
    const res = await redeemAPI.getHistory(redeemPagination.page, redeemPagination.page_size)
    if (isStale()) return
    const nextRedeemItems = Array.isArray(res?.items) ? res.items : []
    redeemItems.value = nextRedeemItems
    redeemPagination.total = Number(res?.total ?? 0)
    if (redeemPagination.page === 1 && redeemPagination.page_size === 20) {
      setViewCache(
        BILLING_REDEEM_CACHE_KEY,
        {
          items: nextRedeemItems,
          total: redeemPagination.total,
        },
        { generation: cacheGen },
      )
    }
    for (const r of redeemItems.value) {
      if (selectedRedeemMap[r.id] && !canSelectRedeemForInvoice(r)) {
        delete selectedRedeemMap[r.id]
      }
    }
  } catch (err: unknown) {
    if (!isStale()) {
      redeemItems.value = []
      redeemError.value = formatLoadError(err, 'redeem.errors')
    }
  } finally {
    if (loadToken !== null) {
      endLedgerLoad(loadToken)
    }
  }
}

async function fetchMyInvoices(silent = false) {
  const isSilent = silent === true
  const reqSeq = ++invoiceRequestSeq
  if (!invoiceEnabled.value) {
    invoiceRecords.value = []
    invoicePagination.total = 0
    invoicesError.value = ''
    loadingInvoices.value = false
    invoicesHydrated.value = true
    return
  }
  const gen = billingLoadGeneration
  const cacheGen = getViewCacheGeneration()
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed ||
    gen !== billingLoadGeneration ||
    reqSeq !== invoiceRequestSeq ||
    (authStore.user?.id ?? null) !== accountId ||
    !isViewCacheGenerationCurrent(cacheGen)
  if (!isSilent) {
    loadingInvoices.value = true
  }
  invoicesError.value = ''
  try {
    const params: { page: number; page_size: number; status?: string } = {
      page: invoicePagination.page,
      page_size: invoicePagination.page_size,
    }
    if (invoiceStatusFilter.value) {
      params.status = invoiceStatusFilter.value
    }
    const res = await invoiceAPI.listMyInvoices(params)
    if (isStale()) return
    const nextInvoices = Array.isArray(res.data?.items) ? res.data.items : []
    invoiceRecords.value = nextInvoices
    invoicePagination.total = Number(res.data?.total ?? 0)
    if ((res.data?.page_size ?? 0) > 0) {
      invoicePagination.page_size = res.data.page_size
    }
    if (invoicePagination.page === 1 && !invoiceStatusFilter.value) {
      setViewCache(
        BILLING_INVOICES_CACHE_KEY,
        {
          items: nextInvoices,
          total: invoicePagination.total,
          page_size: invoicePagination.page_size,
        },
        { generation: cacheGen },
      )
    }
  } catch (err: unknown) {
    if (!isStale()) {
      if (!isSilent || invoiceRecords.value.length === 0) {
        invoiceRecords.value = []
        invoicesError.value = formatLoadError(err, 'invoice.errors')
      }
    }
  } finally {
    if (!isStale()) {
      invoicesHydrated.value = true
      loadingInvoices.value = false
    }
  }
}

function handleOrderPageChange(page: number) {
  orderPagination.page = page
  void fetchOrdersPage()
}

function handleOrderPageSizeChange(size: number) {
  orderPagination.page_size = size
  orderPagination.page = 1
  void fetchOrdersPage()
}

function refreshOrdersOnly() {
  if (paymentEnabled.value) {
    void fetchLedgerOrders()
  }
  void fetchOrdersPage()
}

function handleRedeemPageChange(page: number) {
  redeemPagination.page = page
  void fetchRedeemPage()
}

function handleRedeemPageSizeChange(size: number) {
  redeemPagination.page_size = size
  redeemPagination.page = 1
  void fetchRedeemPage()
}

function handleInvoicePageChange(page: number) {
  invoicePagination.page = page
  void fetchMyInvoices()
}

function handleInvoicePageSizeChange(size: number) {
  invoicePagination.page_size = size
  invoicePagination.page = 1
  void fetchMyInvoices()
}

function handleLedgerOrderPageChange(page: number) {
  ledgerOrderPagination.page = page
  void fetchLedgerOrders()
}

function handleLedgerOrderPageSizeChange(size: number) {
  ledgerOrderPagination.page_size = size
  ledgerOrderPagination.page = 1
  void fetchLedgerOrders()
}

async function retryRecharges() {
  const loadToken = beginRechargesLoad()
  try {
    await Promise.allSettled([
      fetchOrdersPage(false),
      ...(paymentEnabled.value ? [fetchLedgerOrders()] : []),
      ...(cryptoEnabled.value ? [fetchCryptoDeposits()] : []),
    ])
  } finally {
    endRechargesLoad(loadToken)
  }
}

async function retryLedger() {
  const loadToken = beginLedgerLoad()
  try {
    await Promise.allSettled([
      ...(paymentEnabled.value ? [fetchLedgerOrders()] : []),
      fetchRedeemPage(false),
      ...(cryptoEnabled.value ? [fetchCryptoDeposits()] : []),
    ])
  } finally {
    endLedgerLoad(loadToken)
  }
}

async function fetchLedgerOrders() {
  const reqSeq = ++ledgerOrdersRequestSeq
  if (!paymentEnabled.value) {
    ledgerOrders.value = []
    ledgerOrderPagination.total = 0
    ledgerOrdersError.value = ''
    return
  }
  const gen = billingLoadGeneration
  const cacheGen = getViewCacheGeneration()
  const accountId = authStore.user?.id ?? null
  const isStale = () =>
    disposed ||
    gen !== billingLoadGeneration ||
    reqSeq !== ledgerOrdersRequestSeq ||
    (authStore.user?.id ?? null) !== accountId ||
    !isViewCacheGenerationCurrent(cacheGen)
  ledgerOrdersError.value = ''
  try {
    const res = await paymentAPI.getMyOrders({
      page: ledgerOrderPagination.page,
      page_size: ledgerOrderPagination.page_size,
      status: 'COMPLETED',
    })
    if (isStale()) return
    const completed = (Array.isArray(res.data?.items) ? res.data.items : []).filter(
      (o) => !isCryptoPaymentOrder(o) && o.status === 'COMPLETED',
    )
    ledgerOrders.value = completed
    ledgerOrderPagination.total = Number(res.data?.total ?? 0)
    if ((res.data?.page_size ?? 0) > 0) {
      ledgerOrderPagination.page_size = res.data.page_size
    }
    if (ledgerOrderPagination.page === 1) {
      setViewCache(
        BILLING_LEDGER_ORDERS_CACHE_KEY,
        {
          items: completed,
          total: ledgerOrderPagination.total,
          page_size: ledgerOrderPagination.page_size,
        },
        { generation: cacheGen },
      )
    }
    for (const o of ledgerOrders.value) {
      if (selectedOrdersMap[o.id] && !canSelectOrderForInvoice(o)) {
        delete selectedOrdersMap[o.id]
      }
    }
  } catch (err: unknown) {
    if (!isStale()) {
      ledgerOrdersError.value = formatLoadError(err, 'payment.errors')
    }
  }
}

async function handleInvoiceSubmitted(created: InvoiceRequest) {
  applyModalOpen.value = false
  clearSelection()
  detailInvoice.value = created
  invalidateViewCache('user:billing')
  invalidateViewCache('user:dashboard')
  invalidateViewCache('user:redeem')
  await Promise.all([
    fetchOrdersPage(),
    fetchLedgerOrders(),
    fetchRedeemPage(),
    fetchMyInvoices(),
    authStore.refreshUser?.({ force: true, bypassInflight: true }),
  ])
}

async function loadBillingData(options: { silentRecharges?: boolean; silentLedger?: boolean; silentInvoices?: boolean } = {}) {
  billingLoadGeneration += 1
  const accountId = authStore.user?.id ?? null
  const rechargesToken = options.silentRecharges ? null : beginRechargesLoad()
  const ledgerToken = options.silentLedger ? null : beginLedgerLoad()

  const tasks: Promise<void>[] = []

  if (accountId != null) {
    void refreshTodaySpend(accountId)
  }

  tasks.push(fetchOrdersPage(false))
  if (paymentEnabled.value) {
    tasks.push(fetchLedgerOrders())
  }
  tasks.push(loadRefundEligibility())

  tasks.push(fetchCryptoDeposits())
  tasks.push(fetchRedeemPage(false))
  tasks.push(fetchMyInvoices(options.silentInvoices === true))

  try {
    await Promise.allSettled(tasks)
  } finally {
    if (!disposed) {
      rechargesHydrated.value = true
      ledgerHydrated.value = true
      invoicesHydrated.value = true
    }
    if (rechargesToken !== null) {
      endRechargesLoad(rechargesToken)
    }
    if (ledgerToken !== null) {
      endLedgerLoad(ledgerToken)
    }
  }
}

watch(keyRotationRequired, (next, prev) => {
  if (prev === true && next === false && authStore.user?.id != null) {
    void loadBillingData()
  }
})

watch(
  () => authStore.user?.id ?? null,
  (nextId, prevId) => {
    if (nextId === prevId) return
    billingLoadGeneration += 1
    invalidateViewCache('user:billing')
    clearSelection()
    orders.value = []
    ledgerOrders.value = []
    cryptoDeposits.value = []
    redeemItems.value = []
    invoiceRecords.value = []
    ordersError.value = ''
    cryptoDepositsError.value = ''
    ledgerOrdersError.value = ''
    redeemError.value = ''
    invoicesError.value = ''
    orderPagination.page = 1
    orderPagination.total = 0
    ledgerOrderPagination.page = 1
    ledgerOrderPagination.total = 0
    redeemPagination.page = 1
    redeemPagination.total = 0
    invoicePagination.page = 1
    invoicePagination.total = 0
    detailOrder.value = null
    closeInvoiceDetail()
    cancelTargetId.value = null
    refundTarget.value = null
    activeRechargesLoads.clear()
    activeLedgerLoads.clear()
    rechargesHydrated.value = false
    invoicesHydrated.value = false
    ledgerHydrated.value = false
    loadingRecharges.value = false
    loadingInvoices.value = false
    loadingLedger.value = false
    if (nextId != null) {
      void loadBillingData()
    }
  },
)

watch(
  () => authStore.userSyncSeq ?? 0,
  (seq, prevSeq) => {
    if (seq <= 0 || seq === prevSeq) return
    const accountId = authStore.user?.id ?? null
    if (accountId == null) return
    const walletChanged = Boolean(authStore.lastUserSyncWalletChanged)
    void refreshTodaySpend(accountId, { force: walletChanged, fresh: walletChanged })
  },
)

onMounted(() => {
  void loadBillingData({
    silentRecharges: rechargesHydrated.value,
    silentLedger: ledgerHydrated.value,
    silentInvoices: invoicesHydrated.value,
  })
  idleBillingModalsPrewarm.start()
})

onBeforeUnmount(() => {
  disposed = true
  idleBillingModalsPrewarm.cancel()
  billingLoadGeneration += 1
  invoiceDetailSeq += 1
  if (highlightTimer) clearTimeout(highlightTimer)
  for (const timer of revokeObjectUrlTimers) {
    clearTimeout(timer)
  }
  revokeObjectUrlTimers.clear()
})
</script>

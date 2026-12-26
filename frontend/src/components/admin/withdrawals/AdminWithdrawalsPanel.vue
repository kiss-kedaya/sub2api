<template>
  <div class="space-y-5" data-testid="admin-withdrawals-panel">
    <!-- ==================== 4-CARD KPI SUMMARY STRIP ==================== -->
    <div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
      <button
        type="button"
        :class="[
          'surface-card group flex min-w-0 flex-col p-3.5 text-left transition-[color,background-color,border-color,box-shadow] duration-150 focus-visible:outline-2 focus-visible:outline-primary sm:p-5',
          filters.status === 'pending'
            ? 'ring-2 ring-inset ring-warning/60 bg-warning/5'
            : summary.pending_count > 0
              ? 'ring-1 ring-inset ring-warning/35 hover:ring-warning/55'
              : 'hover:ring-1 hover:ring-inset hover:ring-accented',
        ]"
        data-testid="admin-withdrawals-kpi-pending"
        @click="selectStatusFilter(filters.status === 'pending' ? '' : 'pending')"
      >
        <div class="flex items-center justify-between gap-2">
          <span class="min-w-0 text-xs font-medium text-muted">
            {{ t('admin.subsites.withdrawals.kpi.pending') }}
          </span>
          <UIcon name="i-kubai-clock" class="size-4 shrink-0 text-warning" aria-hidden="true" />
        </div>
        <p
          :class="[
            'mt-2 break-words text-xl font-bold tracking-tight tabular-nums sm:text-2xl',
            summary.pending_count > 0 ? 'text-warning' : 'text-highlighted',
          ]"
        >
          {{ formatUsd(summary.pending_amount) }}
        </p>
        <div class="mt-auto pt-2">
          <UBadge
            :color="summary.pending_count > 0 ? 'warning' : 'neutral'"
            variant="subtle"
            size="xs"
            class="tabular-nums"
          >
            {{ t('admin.subsites.withdrawals.kpi.pendingCount', { count: summary.pending_count }) }}
          </UBadge>
        </div>
      </button>

      <button
        type="button"
        :class="[
          'surface-card group flex min-w-0 flex-col p-3.5 text-left transition-[color,background-color,border-color,box-shadow] duration-150 focus-visible:outline-2 focus-visible:outline-primary sm:p-5',
          filters.status === 'approved'
            ? 'ring-2 ring-inset ring-info/60 bg-info/5'
            : summary.approved_count > 0
              ? 'ring-1 ring-inset ring-info/35 hover:ring-info/55'
              : 'hover:ring-1 hover:ring-inset hover:ring-accented',
        ]"
        data-testid="admin-withdrawals-kpi-approved"
        @click="selectStatusFilter(filters.status === 'approved' ? '' : 'approved')"
      >
        <div class="flex items-center justify-between gap-2">
          <span class="min-w-0 text-xs font-medium text-muted">
            {{ t('admin.subsites.withdrawals.kpi.approved') }}
          </span>
          <UIcon name="i-kubai-banknote" class="size-4 shrink-0 text-info" aria-hidden="true" />
        </div>
        <p
          :class="[
            'mt-2 break-words text-xl font-bold tracking-tight tabular-nums sm:text-2xl',
            summary.approved_count > 0 ? 'text-info' : 'text-highlighted',
          ]"
        >
          {{ formatUsd(summary.approved_amount) }}
        </p>
        <div class="mt-auto pt-2">
          <UBadge
            :color="summary.approved_count > 0 ? 'info' : 'neutral'"
            variant="subtle"
            size="xs"
            class="tabular-nums"
          >
            {{ t('admin.subsites.withdrawals.kpi.approvedCount', { count: summary.approved_count }) }}
          </UBadge>
        </div>
      </button>

      <div
        class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5"
        data-testid="admin-withdrawals-kpi-obligation"
      >
        <div class="flex items-center justify-between gap-2">
          <span class="min-w-0 text-xs font-medium text-muted">
            {{ t('admin.subsites.withdrawals.kpi.obligation') }}
          </span>
          <UIcon name="i-kubai-wallet-cards" class="size-4 shrink-0 text-primary" aria-hidden="true" />
        </div>
        <p class="mt-2 break-words text-xl font-bold tracking-tight tabular-nums text-highlighted sm:text-2xl">
          {{ formatUsd(totalPendingObligation) }}
        </p>
        <p class="mt-auto pt-2 text-[11px] text-muted tabular-nums">
          {{ t('admin.subsites.withdrawals.kpi.obligationCount', { count: totalPendingObligationCount }) }}
        </p>
      </div>

      <div
        class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5"
        data-testid="admin-withdrawals-kpi-paid"
      >
        <div class="flex items-center justify-between gap-2">
          <span class="min-w-0 text-xs font-medium text-muted">
            {{ t('admin.subsites.withdrawals.kpi.paidTotal') }}
          </span>
          <UIcon name="i-kubai-badge-verified" class="size-4 shrink-0 text-success" aria-hidden="true" />
        </div>
        <p class="mt-2 break-words text-xl font-bold tracking-tight tabular-nums text-success sm:text-2xl">
          {{ formatUsd(summary.paid_total_amount) }}
        </p>
        <p class="mt-auto pt-2 text-[11px] text-muted">
          {{ t('admin.subsites.withdrawals.kpi.paidHint') }}
        </p>
      </div>
    </div>

    <!-- ==================== FILTER BAR + DATA TABLE ==================== -->
    <div class="surface-card overflow-hidden">
      <div class="space-y-3 border-b border-default p-4 sm:p-5">
        <!-- Segmented Source Type Switcher (All / Subsite Commission / Main-Site Invite Rebate) -->
        <div class="flex flex-wrap items-center justify-between gap-2.5">
          <div
            class="inline-flex max-w-full flex-wrap items-center gap-1 rounded-xl border border-default bg-elevated/60 p-1 dark:bg-white/[0.03]"
            role="group"
            :aria-label="t('admin.subsites.withdrawals.sources.label')"
            data-testid="admin-withdrawals-source-filter"
          >
            <UButton
              v-for="src in sourceFilterPills"
              :key="src.value || 'all'"
              type="button"
              size="xs"
              :color="filters.source_type === src.value ? 'primary' : 'neutral'"
              :variant="filters.source_type === src.value ? 'solid' : 'ghost'"
              class="gap-1.5 rounded-lg px-2.5 py-1.5 font-medium transition-colors duration-150"
              :class="filters.source_type === src.value ? 'shadow-xs' : 'text-muted hover:text-highlighted'"
              :aria-pressed="filters.source_type === src.value ? 'true' : 'false'"
              :data-testid="`admin-withdrawals-source-${src.value || 'all'}`"
              @click="selectSourceFilter(src.value)"
            >
              <span>{{ src.label }}</span>
              <UBadge
                v-if="src.count != null && src.count > 0"
                :color="filters.source_type === src.value ? 'neutral' : 'warning'"
                :variant="filters.source_type === src.value ? 'solid' : 'subtle'"
                size="xs"
                class="tabular-nums"
                :data-testid="`admin-withdrawals-source-badge-${src.value || 'all'}`"
              >
                {{ src.count }}
              </UBadge>
            </UButton>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <div
              v-if="effectiveUsdtRate !== null"
              class="inline-flex max-w-full flex-wrap items-center gap-1.5 rounded-xl border border-emerald-500/25 bg-emerald-500/[0.06] px-2.5 py-1 text-xs dark:border-emerald-400/25 dark:bg-emerald-400/[0.08]"
              data-testid="admin-withdrawals-rate-badge"
            >
              <UIcon name="i-kubai-coins" class="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
              <span class="font-medium text-muted">
                {{ t('admin.subsites.withdrawals.rate.toolbarLabel') }}
              </span>
              <span
                class="font-semibold tabular-nums text-emerald-700 dark:text-emerald-300"
                data-testid="admin-withdrawals-rate-value"
              >
                1 USDT = {{ formatUsdtRate(effectiveUsdtRate) }}
              </span>
              <UBadge
                v-if="creditRateModeLabel"
                color="success"
                variant="subtle"
                size="xs"
                data-testid="admin-withdrawals-rate-mode"
              >
                {{ creditRateModeLabel }}
              </UBadge>
              <button
                type="button"
                class="inline-flex size-5 shrink-0 items-center justify-center rounded-md text-emerald-700 transition-colors hover:bg-emerald-500/15 focus-visible:outline-2 focus-visible:outline-primary disabled:opacity-50 dark:text-emerald-300"
                :disabled="creditRateLoading"
                :title="t('admin.subsites.withdrawals.rate.refreshAction')"
                :aria-label="t('admin.subsites.withdrawals.rate.refreshAction')"
                data-testid="admin-withdrawals-rate-refresh-btn"
                @click="loadCreditRate(true)"
              >
                <UIcon
                  name="i-kubai-rotate-cw"
                  :class="['size-3', creditRateLoading ? 'animate-spin motion-reduce:animate-none' : '']"
                />
              </button>
            </div>

            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
              square
              class="justify-center"
              :disabled="loading"
              :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              data-testid="admin-withdrawals-refresh-btn"
              @click="() => refresh()"
            />
          </div>
        </div>

        <!-- Quick Status Filter Pills -->
        <div class="flex flex-wrap items-center gap-1.5" role="group" :aria-label="t('admin.subsites.withdrawals.columns.status')">
          <UButton
            v-for="pill in statusPills"
            :key="pill.value || 'all'"
            size="xs"
            :color="filters.status === pill.value ? 'primary' : 'neutral'"
            :variant="filters.status === pill.value ? 'solid' : 'outline'"
            class="gap-1.5"
            :data-testid="`admin-withdrawals-status-pill-${pill.value || 'all'}`"
            @click="selectStatusFilter(pill.value)"
          >
            <span>{{ pill.label }}</span>
            <UBadge
              v-if="pill.count && pill.count > 0"
              :color="filters.status === pill.value ? 'neutral' : pill.badgeColor"
              :variant="filters.status === pill.value ? 'solid' : 'subtle'"
              size="xs"
              class="tabular-nums"
            >
              {{ pill.count }}
            </UBadge>
          </UButton>
        </div>

        <!-- Secondary Filters -->
        <div class="flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-center">
          <div class="w-full sm:w-44">
            <Select
              v-model="filters.payout_method"
              size="sm"
              :options="payoutMethodOptions"
              :searchable="false"
              data-testid="admin-withdrawals-method-select"
              @update:model-value="handleImmediateFilter"
            />
          </div>
          <UInput
            v-if="filters.source_type !== 'affiliate'"
            v-model="filters.subsiteIdInput"
            type="number"
            min="1"
            class="w-full sm:w-32"
            :placeholder="t('admin.subsites.withdrawals.filters.subsiteIdPlaceholder')"
            data-testid="admin-withdrawals-subsite-id-input"
            @update:model-value="handleDebouncedFilter"
          />
          <UInput
            v-model="filters.userIdInput"
            type="number"
            min="1"
            class="w-full sm:w-32"
            :placeholder="t('admin.subsites.withdrawals.filters.userIdPlaceholder')"
            data-testid="admin-withdrawals-user-id-input"
            @update:model-value="handleDebouncedFilter"
          />
          <SearchInput
            v-model="filters.search"
            class="min-w-0 flex-1"
            :placeholder="t('admin.subsites.withdrawals.filters.searchPlaceholder')"
            data-testid="admin-withdrawals-search-input"
            @search="handleImmediateFilter"
          />
          <UButton
            v-if="hasActiveFilters"
            size="sm"
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-ccw"
            class="shrink-0 justify-center"
            :label="t('admin.subsites.withdrawals.filters.reset')"
            data-testid="admin-withdrawals-reset-filters"
            @click="resetFilters"
          />
        </div>
      </div>

      <div class="max-md:p-3">
        <DataTable
          :columns="columns"
          :data="items"
          :loading="loading"
          row-key="id"
        >
          <!-- Request No & Time -->
          <template #cell-request="{ row }">
            <div class="min-w-0 space-y-1 whitespace-normal">
              <div class="inline-flex max-w-full items-center gap-1">
                <code class="font-mono text-xs font-semibold text-highlighted wrap-anywhere">
                  {{ row.request_no }}
                </code>
                <button
                  type="button"
                  class="inline-flex size-5 shrink-0 items-center justify-center rounded-md text-dimmed transition-colors hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-primary"
                  :title="t('admin.subsites.withdrawals.actions.copyRequestNo')"
                  :aria-label="t('admin.subsites.withdrawals.actions.copyRequestNo')"
                  :data-testid="`admin-withdrawal-copy-no-${row.id}`"
                  @click.stop="copyText(row.request_no, `req-${row.id}`)"
                >
                  <UIcon
                    :name="copiedKey === `req-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :class="['size-3', copiedKey === `req-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
              <div class="text-xs tabular-nums text-muted">
                {{ formatPayoutDateTime(row.created_at) }}
              </div>
            </div>
          </template>

          <!-- Unified Applicant (Source Badge + Subsite/User + Live Debt Warning Badge) -->
          <template #cell-applicant="{ row }">
            <div class="min-w-0 max-w-56 space-y-1 whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1.5">
                <UBadge
                  :color="isAffiliateItem(row) ? 'info' : 'primary'"
                  variant="subtle"
                  size="xs"
                  :data-testid="`admin-withdrawal-source-tag-${row.id}`"
                >
                  {{ sourceBadgeLabel(row) }}
                </UBadge>
                <UBadge
                  v-if="Number(row.owner_debt_balance ?? 0) > 0"
                  color="error"
                  variant="subtle"
                  size="xs"
                  icon="i-kubai-octagon-alert"
                  class="tabular-nums"
                  :data-testid="`admin-withdrawal-debt-badge-${row.id}`"
                >
                  {{ t('admin.subsites.withdrawals.debtBadge', { amount: formatUsd(row.owner_debt_balance) }) }}
                </UBadge>
              </div>
              <div v-if="!isAffiliateItem(row)" class="flex flex-wrap items-center gap-1.5">
                <span class="font-semibold text-highlighted wrap-anywhere">
                  {{ row.subsite_name || `#${row.subsite_id}` }}
                </span>
                <span class="font-mono text-[11px] tabular-nums text-muted">#{{ row.subsite_id }}</span>
              </div>
              <div class="text-xs wrap-anywhere" :class="isAffiliateItem(row) ? 'font-semibold text-highlighted' : 'text-muted'">
                {{ row.owner_email || t('admin.subsites.ownerUserFallback', { id: row.owner_user_id }) }}
              </div>
              <div v-if="isAffiliateItem(row)" class="flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
                <span v-if="row.owner_username" class="wrap-anywhere">{{ row.owner_username }}</span>
                <span class="font-mono tabular-nums">#{{ row.owner_user_id }}</span>
              </div>
            </div>
          </template>

          <!-- Amount -->
          <template #cell-amount="{ row }">
            <div class="inline-flex flex-col items-end">
              <span class="break-words text-sm font-bold tabular-nums text-highlighted">
                {{ formatExactUsd(row.amount) }}
              </span>
              <span class="text-[10px] font-medium uppercase tracking-wide text-muted">USD</span>
              <span
                v-if="row.payout_method === 'usdt' && formatRowUsdtAmount(row.amount)"
                class="mt-0.5 whitespace-nowrap text-xs font-semibold tabular-nums text-emerald-600 dark:text-emerald-400"
                :data-testid="`admin-withdrawal-usdt-amount-${row.id}`"
              >
                ≈ {{ formatRowUsdtAmount(row.amount) }} USDT
              </span>
            </div>
          </template>

          <!-- Payout Method & Locked Snapshot -->
          <template #cell-payout="{ row }">
            <PayoutMethodCell
              scope="admin"
              :row="row"
              :copied-key="copiedKey"
              @copy-address="(addr, key) => copyText(addr, key)"
              @view-qr="() => openReviewModal(row)"
            />
          </template>

          <!-- Status -->
          <template #cell-status="{ row }">
            <div class="space-y-1">
              <div class="flex flex-wrap items-center gap-1">
                <UBadge :color="withdrawalStatusColor(row.status)" variant="subtle" size="sm">
                  {{ statusLabel(row.status) }}
                </UBadge>
                <UBadge
                  v-if="isAutoApprovedItem(row)"
                  color="info"
                  variant="outline"
                  size="xs"
                  :data-testid="`admin-withdrawal-auto-approved-tag-${row.id}`"
                >
                  {{ t('admin.subsites.withdrawals.modal.reviewedBySystemAuto') }}
                </UBadge>
              </div>
              <div v-if="row.status === 'paid' && row.paid_at" class="text-[11px] tabular-nums text-muted">
                {{ formatPayoutDateTime(row.paid_at) }}
              </div>
              <div v-else-if="row.status === 'approved' && row.reviewed_at" class="text-[11px] tabular-nums text-muted">
                {{ formatPayoutDateTime(row.reviewed_at) }}
              </div>
              <div v-else-if="row.status === 'rejected' && row.reject_reason" class="max-w-40 truncate text-[11px] text-error" :title="row.reject_reason">
                {{ row.reject_reason }}
              </div>
            </div>
          </template>

          <!-- Actions -->
          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1.5">
              <UButton
                v-if="row.status === 'pending' || row.status === 'approved'"
                size="xs"
                :color="row.status === 'pending' ? 'primary' : 'info'"
                :variant="row.status === 'pending' ? 'solid' : 'soft'"
                icon="i-kubai-banknote"
                :label="t('admin.subsites.withdrawals.actions.reviewAndPay')"
                :data-testid="`admin-withdrawal-review-btn-${row.id}`"
                @click="openReviewModal(row)"
              />
              <UButton
                v-else
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-kubai-eye"
                :label="t('admin.subsites.withdrawals.actions.viewDetails')"
                :data-testid="`admin-withdrawal-detail-btn-${row.id}`"
                @click="openReviewModal(row)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState
              v-if="hasActiveFilters"
              icon="i-kubai-list-x"
              :title="t('admin.subsites.withdrawals.filters.emptyFiltered')"
            >
              <template #action>
                <UButton
                  size="sm"
                  color="primary"
                  variant="soft"
                  icon="i-kubai-rotate-ccw"
                  :label="t('admin.subsites.withdrawals.filters.reset')"
                  @click="resetFilters"
                />
              </template>
            </EmptyState>
            <EmptyState
              v-else
              icon="i-kubai-banknote"
              :title="t('admin.subsites.withdrawals.empty')"
            />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="total > 0"
        :page="pagination.page"
        :total="total"
        :page-size="pagination.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- ==================== REVIEW & MANUAL PAYOUT MODAL ==================== -->
    <BaseDialog
      :show="Boolean(activeWithdrawal)"
      width="extra-wide"
      :title="modalTitle"
      @close="closeReviewModal"
    >
      <div
        v-if="activeWithdrawal"
        class="space-y-4 text-sm"
        data-testid="admin-withdrawal-review-modal"
      >
        <!-- 1. Compact Top Payout Header Banner -->
        <div
          class="rounded-2xl border border-default bg-elevated/60 px-4 py-3.5"
          data-testid="admin-withdrawal-modal-banner"
        >
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="min-w-0 space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <UBadge
                  :color="isAffiliateItem(activeWithdrawal) ? 'info' : 'primary'"
                  variant="subtle"
                  size="xs"
                  data-testid="admin-withdrawal-modal-source-badge"
                >
                  {{ sourceBadgeLabel(activeWithdrawal) }}
                </UBadge>
                <code class="font-mono text-sm font-semibold text-highlighted wrap-anywhere">
                  {{ activeWithdrawal.request_no }}
                </code>
                <button
                  type="button"
                  class="inline-flex items-center gap-1 rounded-md border border-default bg-default px-1.5 py-0.5 text-[11px] text-muted transition-colors hover:text-highlighted"
                  :data-testid="'admin-withdrawal-modal-copy-no'"
                  @click="copyText(activeWithdrawal.request_no, 'modal-req-no')"
                >
                  <UIcon
                    :name="copiedKey === 'modal-req-no' ? 'i-kubai-check' : 'i-kubai-copy'"
                    :class="['size-3', copiedKey === 'modal-req-no' ? 'text-success' : '']"
                  />
                  <span>{{ copiedKey === 'modal-req-no' ? t('admin.subsites.withdrawals.actions.copied') : t('common.copy') }}</span>
                </button>
                <UBadge :color="withdrawalStatusColor(activeWithdrawal.status)" variant="subtle" size="sm">
                  {{ statusLabel(activeWithdrawal.status) }}
                </UBadge>
                <UBadge
                  v-if="isAutoApprovedItem(activeWithdrawal)"
                  color="info"
                  variant="outline"
                  size="xs"
                  data-testid="admin-withdrawal-modal-auto-approved-badge"
                >
                  {{ t('admin.subsites.withdrawals.modal.reviewedBySystemAuto') }}
                </UBadge>
              </div>
              <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted">
                <template v-if="!isAffiliateItem(activeWithdrawal)">
                  <span class="font-medium text-default wrap-anywhere">
                    {{ activeWithdrawal.subsite_name || `#${activeWithdrawal.subsite_id}` }} (#{{ activeWithdrawal.subsite_id }})
                  </span>
                  <span aria-hidden="true">·</span>
                </template>
                <span class="wrap-anywhere">
                  {{ activeWithdrawal.owner_email || t('admin.subsites.ownerUserFallback', { id: activeWithdrawal.owner_user_id }) }}
                </span>
                <span v-if="activeWithdrawal.owner_username" class="text-dimmed">
                  ({{ activeWithdrawal.owner_username }})
                </span>
                <span aria-hidden="true" class="hidden sm:inline">·</span>
                <span class="tabular-nums text-dimmed">
                  {{ t('admin.subsites.withdrawals.modal.submittedAt', { time: formatPayoutDateTime(activeWithdrawal.created_at) }) }}
                </span>
              </div>
            </div>

            <div class="shrink-0 rounded-xl border border-default bg-default px-3.5 py-2 text-left sm:text-right">
              <p class="text-[11px] font-medium uppercase tracking-wide text-muted">
                {{ t('admin.subsites.withdrawals.modal.amountLabel') }}
              </p>
              <p
                class="mt-0.5 break-words text-xl font-bold tracking-tight tabular-nums text-highlighted sm:text-2xl"
                data-testid="admin-withdrawal-modal-amount"
              >
                {{ formatExactUsd(activeWithdrawal.amount) }}
                <span class="text-xs font-semibold text-muted">USD</span>
              </p>
            </div>
          </div>
        </div>

        <!-- Real-time Live Debt Alert (Gate B will block approval until cleared) -->
        <UAlert
          v-if="Number(activeWithdrawal.owner_debt_balance ?? 0) > 0"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-kubai-octagon-alert"
          :title="t('admin.subsites.withdrawals.modal.debtWarningTitle', { amount: formatUsd(activeWithdrawal.owner_debt_balance) })"
          :description="
            isAffiliateItem(activeWithdrawal)
              ? t('admin.subsites.withdrawals.modal.debtWarningDescAffiliate')
              : t('admin.subsites.withdrawals.modal.debtWarningDescSubsite')
          "
          data-testid="admin-withdrawal-modal-debt-alert"
        />

        <!-- 2. Desktop 2-Column Split: Locked Payout Target (Left) + Action Workspace / Audit (Right) -->
        <div class="grid grid-cols-1 items-start gap-4 lg:grid-cols-12">
          <!-- Left: Payout Execution Card (Zero-Mistake Target) -->
          <div class="space-y-3 rounded-2xl border border-default bg-default p-4 lg:col-span-5">
            <div class="flex flex-wrap items-center justify-between gap-1.5">
              <div class="flex items-center gap-2">
                <UIcon name="i-kubai-shield-check" class="size-4 shrink-0 text-primary" aria-hidden="true" />
                <span class="inline-flex items-center text-sm font-semibold text-highlighted">
                  <span>{{ t('admin.subsites.withdrawals.modal.snapshotTitle') }}</span>
                  <HelpTooltip trigger="auto" :content="t('admin.subsites.withdrawals.modal.snapshotImmutableHint')" :aria-label="t('admin.subsites.withdrawals.modal.snapshotTitle')" />
                </span>
              </div>
            </div>

            <!-- USDT Target -->
            <template v-if="activeWithdrawal.payout_method === 'usdt'">
              <p
                class="flex items-center gap-1.5 text-xs font-medium text-warning"
                data-testid="admin-withdrawal-usdt-network-warning"
              >
                <UIcon name="i-kubai-triangle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
                <span>{{ t('admin.subsites.withdrawals.modal.usdtChainWarningTitle', { network: networkFullLabel(activeWithdrawal.snapshot_usdt_network) }) }}</span>
              </p>

              <!-- Actual USDT Payout Amount Card (Live Website Recharge Exchange Rate) -->
              <div
                :class="[
                  'space-y-2.5 rounded-xl border p-3.5',
                  isActiveWithdrawalPaid
                    ? 'border-default bg-elevated/55 dark:bg-white/[0.04]'
                    : 'border-emerald-500/35 bg-emerald-500/[0.07] dark:border-emerald-400/30 dark:bg-emerald-400/[0.09]',
                ]"
                data-testid="admin-withdrawal-usdt-payout-card"
              >
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="flex items-center gap-1.5">
                    <UIcon
                      name="i-kubai-coins"
                      :class="[
                        'size-4 shrink-0',
                        isActiveWithdrawalPaid ? 'text-muted' : 'text-emerald-600 dark:text-emerald-400',
                      ]"
                      aria-hidden="true"
                    />
                    <span
                      :class="[
                        'text-xs font-semibold',
                        isActiveWithdrawalPaid ? 'text-default' : 'text-emerald-800 dark:text-emerald-200',
                      ]"
                      data-testid="admin-withdrawal-usdt-card-title"
                    >
                      {{
                        isActiveWithdrawalPaid
                          ? t('admin.subsites.withdrawals.modal.usdtPaidEstimateTitle')
                          : t('admin.subsites.withdrawals.modal.usdtActualPayoutTitle')
                      }}
                    </span>
                    <HelpTooltip
                      trigger="auto"
                      width-class="w-64"
                      :content="
                        isActiveWithdrawalPaid
                          ? t('admin.subsites.withdrawals.modal.usdtPaidEstimateHint')
                          : t('admin.subsites.withdrawals.modal.usdtActualPayoutHint')
                      "
                      :aria-label="
                        isActiveWithdrawalPaid
                          ? t('admin.subsites.withdrawals.modal.usdtPaidEstimateTitle')
                          : t('admin.subsites.withdrawals.modal.usdtActualPayoutTitle')
                      "
                    />
                  </div>
                  <button
                    type="button"
                    class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium text-emerald-700 transition-colors hover:bg-emerald-500/15 focus-visible:outline-2 focus-visible:outline-primary disabled:opacity-50 dark:text-emerald-300"
                    :disabled="creditRateLoading"
                    data-testid="admin-withdrawal-modal-refresh-rate-btn"
                    @click="loadCreditRate(true)"
                  >
                    <UIcon
                      name="i-kubai-rotate-cw"
                      :class="['size-3', creditRateLoading ? 'animate-spin motion-reduce:animate-none' : '']"
                    />
                    <span>{{ t('admin.subsites.withdrawals.rate.refreshAction') }}</span>
                  </button>
                </div>

                <div v-if="activeModalUsdtAmount" class="space-y-2">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <p
                      :class="[
                        'text-2xl font-bold tracking-tight tabular-nums',
                        isActiveWithdrawalPaid ? 'text-highlighted' : 'text-emerald-700 dark:text-emerald-300',
                      ]"
                      data-testid="admin-withdrawal-modal-usdt-amount"
                    >
                      {{ isActiveWithdrawalPaid ? '≈ ' : '' }}{{ activeModalUsdtAmount }}
                      <span class="text-sm font-semibold">USDT</span>
                    </p>
                    <UButton
                      v-if="!isActiveWithdrawalPaid"
                      type="button"
                      size="xs"
                      :color="copiedKey === activeModalUsdtCopyKey ? 'success' : 'primary'"
                      :variant="copiedKey === activeModalUsdtCopyKey ? 'soft' : 'solid'"
                      :icon="copiedKey === activeModalUsdtCopyKey ? 'i-kubai-check' : 'i-kubai-copy'"
                      :label="copiedKey === activeModalUsdtCopyKey
                        ? t('admin.subsites.withdrawals.actions.copied')
                        : t('admin.subsites.withdrawals.actions.copyUsdtAmount')"
                      data-testid="admin-withdrawal-copy-usdt-amount-btn"
                      @click="copyText(activeModalUsdtAmount, activeModalUsdtCopyKey)"
                    />
                  </div>
                  <p
                    class="text-[11px] leading-relaxed tabular-nums text-muted wrap-anywhere"
                    data-testid="admin-withdrawal-modal-usdt-formula"
                  >
                    {{
                      t('admin.subsites.withdrawals.modal.usdtPayoutFormula', {
                        amount: formatCompactUsd(activeWithdrawal.amount),
                        rate: formatUsdtRate(effectiveUsdtRate),
                        usdt: activeModalUsdtAmount,
                      })
                    }}
                  </p>
                </div>
                <p v-else class="text-xs text-muted" data-testid="admin-withdrawal-modal-usdt-unavailable">
                  {{
                    creditRateLoading
                      ? t('admin.subsites.withdrawals.rate.loading')
                      : t('admin.subsites.withdrawals.rate.unavailable')
                  }}
                </p>
              </div>

              <div class="space-y-2.5 rounded-xl border border-default bg-elevated/50 p-3.5">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-xs font-medium text-muted">
                      {{ t('admin.subsites.withdrawals.modal.usdtAddressLabel') }}
                    </span>
                    <UBadge
                      color="warning"
                      variant="solid"
                      size="sm"
                      class="font-mono font-semibold uppercase"
                      data-testid="admin-withdrawal-modal-network-badge"
                    >
                      {{ networkShortLabel(activeWithdrawal.snapshot_usdt_network) }}
                    </UBadge>
                  </div>
                  <span v-if="activeWithdrawal.snapshot_usdt_label" class="text-xs text-muted wrap-anywhere">
                    {{ t('admin.subsites.withdrawals.modal.usdtLabelField') }}: {{ activeWithdrawal.snapshot_usdt_label }}
                  </span>
                </div>

                <div class="rounded-lg border border-default bg-default px-3 py-2.5">
                  <code
                    class="block break-all select-all font-mono text-xs font-semibold leading-relaxed text-highlighted sm:text-sm"
                    data-testid="admin-withdrawal-modal-usdt-address"
                  >
                    {{ activeWithdrawal.snapshot_usdt_address || '—' }}
                  </code>
                </div>
                <UButton
                  v-if="activeWithdrawal.snapshot_usdt_address"
                  block
                  size="sm"
                  :color="copiedKey === 'modal-usdt-address' ? 'success' : 'primary'"
                  :variant="copiedKey === 'modal-usdt-address' ? 'soft' : 'solid'"
                  :icon="copiedKey === 'modal-usdt-address' ? 'i-kubai-check' : 'i-kubai-copy'"
                  class="justify-center"
                  :label="copiedKey === 'modal-usdt-address'
                    ? t('admin.subsites.withdrawals.actions.copied')
                    : t('admin.subsites.withdrawals.actions.copyAddress')"
                  data-testid="admin-withdrawal-copy-address-btn"
                  @click="copyText(activeWithdrawal.snapshot_usdt_address, 'modal-usdt-address')"
                />
              </div>
            </template>

            <!-- Alipay QR Target -->
            <template v-else>
              <div class="flex flex-col items-center gap-3.5">
                <!-- Pure white quiet-zone container so Dark Mode NEVER hurts phone camera scanning -->
                <div
                  class="flex shrink-0 flex-col items-center justify-center rounded-2xl bg-white p-3.5 shadow-sm ring-1 ring-black/10"
                  data-testid="admin-withdrawal-qr-container"
                >
                  <div
                    v-if="qrLoading"
                    class="flex size-44 flex-col items-center justify-center gap-2 rounded-xl bg-neutral-100 text-neutral-500"
                    data-testid="admin-withdrawal-qr-loading"
                  >
                    <LoadingSpinner size="md" />
                  </div>
                  <img
                    v-else-if="qrObjectUrl"
                    :src="qrObjectUrl"
                    :alt="t('admin.subsites.withdrawals.modal.alipayQrAlt')"
                    class="size-44 select-auto rounded-lg object-contain"
                    :style="{ WebkitTouchCallout: 'default' }"
                    data-testid="admin-withdrawal-qr-img"
                  />
                  <div
                    v-else-if="qrError"
                    class="flex size-44 flex-col items-center justify-center gap-2 rounded-xl bg-neutral-50 p-3 text-center"
                    data-testid="admin-withdrawal-qr-error"
                  >
                    <UIcon name="i-kubai-image-off" class="size-6 text-error" />
                    <p class="text-xs text-neutral-600">{{ qrError }}</p>
                    <UButton
                      size="xs"
                      color="primary"
                      variant="soft"
                      icon="i-kubai-rotate-cw"
                      :label="t('admin.subsites.withdrawals.actions.retryQr')"
                      data-testid="admin-withdrawal-qr-retry"
                      @click="() => activeWithdrawal && loadWithdrawalQr(activeWithdrawal)"
                    />
                  </div>
                  <div
                    v-else
                    class="flex size-44 flex-col items-center justify-center gap-2 rounded-xl bg-neutral-50 p-3 text-center text-xs text-neutral-500"
                  >
                    <UIcon name="i-kubai-qr-code" class="size-6 text-neutral-400" />
                    <span>{{ t('admin.subsites.withdrawals.modal.alipayQrMissing') }}</span>
                  </div>
                </div>

                <div class="w-full space-y-2.5">
                  <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3 py-2">
                    <div class="min-w-0">
                      <p class="text-[11px] font-medium text-muted">
                        {{ t('admin.subsites.withdrawals.modal.alipayRecipientLabel') }}
                      </p>
                      <p class="text-sm font-semibold text-highlighted wrap-anywhere">
                        {{ activeWithdrawal.snapshot_alipay_account_name || t('admin.subsites.withdrawals.modal.alipayRecipientFallback') }}
                      </p>
                    </div>
                    <UButton
                      v-if="qrObjectUrl"
                      size="xs"
                      color="neutral"
                      variant="outline"
                      :icon="isIosDevice ? 'i-kubai-share' : 'i-kubai-download'"
                      class="shrink-0"
                      :label="isIosDevice
                        ? t('admin.subsites.withdrawals.actions.saveQr')
                        : t('admin.subsites.withdrawals.actions.downloadQr')"
                      data-testid="admin-withdrawal-qr-download"
                      @click="downloadActiveQr"
                    />
                  </div>

                  <div v-if="activeWithdrawal.snapshot_alipay_qr_sha256" class="flex flex-wrap items-center gap-1.5 text-[11px]">
                    <span class="text-muted">{{ t('admin.subsites.withdrawals.modal.alipayShaLabel') }}:</span>
                    <code class="rounded bg-elevated px-1.5 py-0.5 font-mono text-[11px] text-default">
                      {{ activeWithdrawal.snapshot_alipay_qr_sha256.slice(0, 14) }}…
                    </code>
                    <UBadge v-if="activeWithdrawal.snapshot_alipay_qr_mime" color="neutral" variant="outline" size="xs" class="font-mono">
                      {{ activeWithdrawal.snapshot_alipay_qr_mime }}
                    </UBadge>
                    <button
                      type="button"
                      class="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11px] text-muted hover:bg-elevated hover:text-highlighted"
                      @click="copyText(activeWithdrawal.snapshot_alipay_qr_sha256, 'modal-qr-sha')"
                    >
                      <UIcon
                        :name="copiedKey === 'modal-qr-sha' ? 'i-kubai-check' : 'i-kubai-copy'"
                        :class="['size-3', copiedKey === 'modal-qr-sha' ? 'text-success' : '']"
                      />
                      <span>{{ copiedKey === 'modal-qr-sha' ? t('admin.subsites.withdrawals.actions.copied') : t('admin.subsites.withdrawals.actions.copySha256') }}</span>
                    </button>
                  </div>

                  <p
                    v-if="isIosDevice"
                    class="text-[11px] leading-relaxed text-primary"
                    data-testid="admin-withdrawal-ios-qr-hint"
                  >
                    {{ t('admin.subsites.withdrawals.modal.alipaySaveIosHint') }}
                  </p>
                </div>
              </div>
            </template>

            <!-- Applicant Note Callout -->
            <div
              v-if="activeWithdrawal.owner_note"
              class="rounded-xl border border-default bg-elevated/40 px-3 py-2"
              data-testid="admin-withdrawal-owner-note"
            >
              <p class="text-[11px] font-medium uppercase tracking-wide text-muted">
                {{
                  isAffiliateItem(activeWithdrawal)
                    ? t('admin.subsites.withdrawals.modal.applicantNoteLabel')
                    : t('admin.subsites.withdrawals.modal.ownerNoteLabel')
                }}
              </p>
              <p class="mt-0.5 whitespace-pre-wrap text-xs leading-relaxed text-default wrap-anywhere">
                {{ activeWithdrawal.owner_note }}
              </p>
            </div>
          </div>

          <!-- Right: Admin Action Workspace & Audit Trail -->
          <div class="space-y-4 lg:col-span-7">
            <!-- 3. Claimed by another administrator notice (read-only) -->
            <UAlert
              v-if="isClaimedByAnotherAdmin"
              color="warning"
              variant="subtle"
              icon="i-kubai-lock"
              :title="t('admin.subsites.withdrawals.modal.claimedByOtherNotice', {
                admin: activeWithdrawal.reviewed_by_email || `#${activeWithdrawal.reviewed_by}`
              })"
              data-testid="admin-withdrawal-claimed-other-notice"
            />

            <!-- 3. Admin Action Workspace (pending / claimant-owned approved) -->
            <form
              v-if="canActOnActive"
              id="admin-withdrawal-action-form"
              class="space-y-3.5 rounded-2xl border border-default bg-default p-4"
              data-testid="admin-withdrawal-action-workspace"
              @submit.prevent="handleSubmitAction"
            >
              <p class="inline-flex items-center text-sm font-semibold text-highlighted">
                <span>{{ t('admin.subsites.withdrawals.modal.actionSectionTitle') }}</span>
                <HelpTooltip
                  v-if="actionMode !== 'reject'"
                  trigger="auto"
                  width-class="w-72"
                  :content="actionModeDescription"
                  :aria-label="t('admin.subsites.withdrawals.modal.actionSectionTitle')"
                />
              </p>

              <!-- Mode Selector Cards: pending -> approve_only | reject; claimant-owned approved -> pay | reject (unpaid recovery) -->
              <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <button
                  v-if="activeWithdrawal.status === 'approved'"
                  type="button"
                  :class="[
                    'flex items-center gap-2 rounded-xl border p-2.5 text-left transition-[color,background-color,border-color,box-shadow] focus-visible:outline-2 focus-visible:outline-primary',
                    actionMode === 'pay'
                      ? 'border-success bg-success/10 text-highlighted ring-1 ring-inset ring-success/40'
                      : 'border-default bg-elevated/30 text-default hover:bg-elevated/70',
                  ]"
                  data-testid="admin-withdrawal-mode-pay"
                  @click="selectActionMode('pay')"
                >
                  <UIcon name="i-kubai-badge-verified" :class="['size-4 shrink-0', actionMode === 'pay' ? 'text-success' : 'text-muted']" />
                  <span class="text-xs font-semibold leading-snug">
                    {{ t('admin.subsites.withdrawals.modal.modePayApproved') }}
                  </span>
                </button>

                <button
                  v-if="activeWithdrawal.status === 'pending'"
                  type="button"
                  :class="[
                    'flex items-center gap-2 rounded-xl border p-2.5 text-left transition-[color,background-color,border-color,box-shadow] focus-visible:outline-2 focus-visible:outline-primary',
                    actionMode === 'approve_only'
                      ? 'border-primary bg-primary/10 text-highlighted ring-1 ring-inset ring-primary/40'
                      : 'border-default bg-elevated/30 text-default hover:bg-elevated/70',
                  ]"
                  data-testid="admin-withdrawal-mode-approve-only"
                  @click="selectActionMode('approve_only')"
                >
                  <UIcon name="i-kubai-clock-check" :class="['size-4 shrink-0', actionMode === 'approve_only' ? 'text-primary' : 'text-muted']" />
                  <span class="text-xs font-semibold leading-snug">
                    {{ t('admin.subsites.withdrawals.modal.modeApproveOnly') }}
                  </span>
                </button>

                <button
                  v-if="activeWithdrawal.status === 'pending' || activeWithdrawal.status === 'approved'"
                  type="button"
                  :class="[
                    'flex items-center gap-2 rounded-xl border p-2.5 text-left transition-[color,background-color,border-color,box-shadow] focus-visible:outline-2 focus-visible:outline-primary',
                    actionMode === 'reject'
                      ? 'border-error bg-error/10 text-highlighted ring-1 ring-inset ring-error/40'
                      : 'border-default bg-elevated/30 text-default hover:bg-elevated/70',
                  ]"
                  data-testid="admin-withdrawal-mode-reject"
                  @click="selectActionMode('reject')"
                >
                  <UIcon name="i-kubai-circle-x" :class="['size-4 shrink-0', actionMode === 'reject' ? 'text-error' : 'text-muted']" />
                  <span class="text-xs font-semibold leading-snug">
                    {{ rejectModeLabel }}
                  </span>
                </button>
              </div>

              <!-- Contextual Description / Warning (dynamic per source_type) -->
              <UAlert
                v-if="actionMode === 'reject'"
                color="error"
                variant="subtle"
                icon="i-kubai-rotate-ccw"
                :title="rejectWarningText"
                data-testid="admin-withdrawal-reject-warning"
              />

              <!-- Pay Mode Fields -->
              <UFormField
                v-if="actionMode === 'pay'"
                :label="t('admin.subsites.withdrawals.modal.payoutReferenceLabel')"
              >
                <UInput
                  v-model.trim="actionForm.payout_reference"
                  class="w-full"
                  :ui="{ base: 'font-mono placeholder:font-sans' }"
                  maxlength="200"
                  icon="i-kubai-hash"
                  :placeholder="t('admin.subsites.withdrawals.modal.payoutReferencePlaceholder')"
                  data-testid="admin-withdrawal-payout-ref-input"
                />
              </UFormField>

              <!-- Reject Reason Field (Mandatory) -->
              <UFormField
                v-if="actionMode === 'reject'"
                :label="t('admin.subsites.withdrawals.modal.rejectReasonLabel')"
                required
              >
                <UTextarea
                  v-model="actionForm.reject_reason"
                  :rows="3"
                  class="w-full"
                  maxlength="500"
                  :placeholder="t('admin.subsites.withdrawals.modal.rejectReasonPlaceholder')"
                  data-testid="admin-withdrawal-reject-reason-input"
                  @update:model-value="rejectReasonError = ''"
                />
                <p
                  v-if="rejectReasonError"
                  role="alert"
                  class="mt-1.5 text-xs font-medium text-error"
                  data-testid="admin-withdrawal-reject-reason-error"
                >
                  {{ rejectReasonError }}
                </p>
              </UFormField>

              <!-- Shared Admin Internal Note -->
              <UFormField :label="t('admin.subsites.withdrawals.modal.adminNoteLabel')">
                <UTextarea
                  v-model="actionForm.admin_note"
                  :rows="2"
                  class="w-full"
                  maxlength="500"
                  :placeholder="t('admin.subsites.withdrawals.modal.adminNotePlaceholder')"
                  data-testid="admin-withdrawal-admin-note-input"
                />
              </UFormField>
            </form>

            <!-- 4. Read-Only Audit Trail (for terminal statuses & approved history) -->
            <div
              v-if="showAuditTrail"
              class="space-y-3 rounded-2xl border border-default bg-elevated/40 p-4"
              data-testid="admin-withdrawal-audit-trail"
            >
              <p class="text-xs font-semibold uppercase tracking-wide text-muted">
                {{ t('admin.subsites.withdrawals.modal.auditTitle') }}
              </p>

              <div
                v-if="activeWithdrawal.status === 'rejected' && activeWithdrawal.reject_reason"
                class="rounded-xl border border-error/30 bg-error/10 p-3 text-xs text-error"
                data-testid="admin-withdrawal-audit-reject-reason"
              >
                <p class="font-semibold">{{ t('admin.subsites.withdrawals.modal.rejectReasonValue') }}</p>
                <p class="mt-1 whitespace-pre-wrap wrap-anywhere">{{ activeWithdrawal.reject_reason }}</p>
              </div>

              <dl class="grid grid-cols-1 gap-3 text-xs sm:grid-cols-2">
                <div v-if="activeWithdrawal.reviewed_at || activeWithdrawal.reviewed_by || activeWithdrawal.status === 'approved'">
                  <dt class="text-muted">{{ t('admin.subsites.withdrawals.modal.reviewedBy') }}</dt>
                  <dd
                    class="mt-0.5 font-medium text-highlighted wrap-anywhere"
                    data-testid="admin-withdrawal-audit-reviewed-by"
                  >
                    {{ reviewedByDisplay }}
                  </dd>
                </div>
                <div v-if="activeWithdrawal.reviewed_at">
                  <dt class="text-muted">{{ t('admin.subsites.withdrawals.modal.reviewedAt') }}</dt>
                  <dd class="mt-0.5 tabular-nums text-default">{{ formatPayoutDateTime(activeWithdrawal.reviewed_at) }}</dd>
                </div>
                <div v-if="activeWithdrawal.paid_at || activeWithdrawal.paid_by">
                  <dt class="text-muted">{{ t('admin.subsites.withdrawals.modal.paidBy') }}</dt>
                  <dd class="mt-0.5 font-medium text-highlighted wrap-anywhere">
                    {{ activeWithdrawal.paid_by_email || (activeWithdrawal.paid_by ? `#${activeWithdrawal.paid_by}` : '—') }}
                  </dd>
                </div>
                <div v-if="activeWithdrawal.paid_at">
                  <dt class="text-muted">{{ t('admin.subsites.withdrawals.modal.paidAt') }}</dt>
                  <dd class="mt-0.5 tabular-nums text-default">{{ formatPayoutDateTime(activeWithdrawal.paid_at) }}</dd>
                </div>
              </dl>

              <div v-if="activeWithdrawal.status === 'paid' || activeWithdrawal.payout_reference" class="space-y-1">
                <p class="text-xs text-muted">{{ t('admin.subsites.withdrawals.modal.payoutReferenceValue') }}</p>
                <div class="flex flex-wrap items-center gap-2">
                  <code
                    v-if="activeWithdrawal.payout_reference"
                    class="break-all rounded-md border border-default bg-default px-2.5 py-1 font-mono text-xs text-highlighted"
                    data-testid="admin-withdrawal-audit-reference"
                  >
                    {{ activeWithdrawal.payout_reference }}
                  </code>
                  <span v-else class="text-xs text-dimmed">
                    {{ t('admin.subsites.withdrawals.modal.noReference') }}
                  </span>
                  <UButton
                    v-if="activeWithdrawal.payout_reference"
                    size="xs"
                    color="neutral"
                    variant="outline"
                    :icon="copiedKey === 'audit-ref' ? 'i-kubai-check' : 'i-kubai-copy'"
                    :label="copiedKey === 'audit-ref'
                      ? t('admin.subsites.withdrawals.actions.copied')
                      : t('admin.subsites.withdrawals.actions.copyReference')"
                    data-testid="admin-withdrawal-copy-ref-btn"
                    @click="copyText(activeWithdrawal.payout_reference, 'audit-ref')"
                  />
                </div>
              </div>

              <div v-if="activeWithdrawal.admin_note" class="space-y-1">
                <p class="text-xs text-muted">{{ t('admin.subsites.withdrawals.modal.adminNoteValue') }}</p>
                <p class="whitespace-pre-wrap rounded-lg border border-default bg-default px-3 py-2 text-xs text-default wrap-anywhere">
                  {{ activeWithdrawal.admin_note }}
                </p>
              </div>
            </div>
          </div>
        </div>
      </div>

      <template #footer>
        <div class="flex w-full flex-wrap items-center justify-end gap-2">
          <UButton
            color="neutral"
            variant="subtle"
            :label="canActOnActive ? t('common.cancel') : t('common.close')"
            @click="closeReviewModal"
          />
          <UButton
            v-if="canActOnActive"
            type="submit"
            form="admin-withdrawal-action-form"
            :color="submitButtonColor"
            :icon="submitButtonIcon"
            :loading="submittingAction"
            :disabled="submittingAction"
            :label="submitButtonLabel"
            data-testid="admin-withdrawal-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import PayoutMethodCell from '@/components/payout/PayoutMethodCell.vue'
import type { Column } from '@/components/common/types'
import { useAppStore } from '@/stores'
import { useAuthStore } from '@/stores/auth'
import { isIOSLike, writeClipboardText } from '@/composables/useClipboard'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import {
  extractPayoutErrorCode,
  extractPayoutErrorMessage,
  formatCompactUsd,
  formatExactUsd,
  formatPayoutDateTime,
  formatUsd,
  formatUsdtPayoutAmount,
  formatUsdtRate,
  normalizePayoutErrorCode,
  resolveEffectiveUsdtRate,
  type UiBadgeColor,
} from '@/utils/payoutFormat'
import {
  extensionForMime,
  withdrawalNetworkLabel,
  withdrawalStatusColor,
} from '@/utils/withdrawalFormat'
import { adminCryptoAPI, type CryptoCreditRatePreview } from '@/api/admin/crypto'
import {
  adminWithdrawalsAPI,
  type AdminWithdrawalItem,
  type AdminWithdrawalStatus,
  type AdminWithdrawalSummary,
  type AdminWithdrawalUsdtNetwork,
} from '@/api/admin/withdrawals'

type ReviewActionMode = 'pay' | 'approve_only' | 'reject'
type SourceFilterValue = '' | 'subsite' | 'affiliate'

const props = withDefaults(
  defineProps<{
    visible?: boolean
    defaultSourceType?: SourceFilterValue
  }>(),
  {
    visible: true,
    defaultSourceType: '',
  },
)

const emit = defineEmits<{
  (e: 'pending-count-change', count: number): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
let authStore: ReturnType<typeof useAuthStore> | null = null
try {
  authStore = typeof useAuthStore === 'function' ? useAuthStore() : null
} catch {
  authStore = null
}

const loaded = ref(false)
const loading = ref(false)
const items = ref<AdminWithdrawalItem[]>([])
const total = ref(0)
const summary = reactive<AdminWithdrawalSummary>({
  pending_count: 0,
  approved_count: 0,
  pending_amount: 0,
  approved_amount: 0,
  paid_total_amount: 0,
  subsite_pending_count: 0,
  affiliate_pending_count: 0,
})

const filters = reactive<{
  source_type: SourceFilterValue
  status: string
  payout_method: string
  subsiteIdInput: string
  userIdInput: string
  search: string
}>({
  source_type: props.defaultSourceType,
  status: '',
  payout_method: '',
  subsiteIdInput: '',
  userIdInput: '',
  search: '',
})

const pagination = reactive({
  page: 1,
  page_size: 20,
})

let debounceTimer: ReturnType<typeof setTimeout> | null = null
let copyResetTimer: ReturnType<typeof setTimeout> | null = null
let listRequestSeq = 0
let creditRateSeq = 0
const copiedKey = ref('')

// Live website USDT recharge exchange rate state (best-effort, never blocks withdrawals)
const creditRatePreview = ref<CryptoCreditRatePreview | null>(null)
const creditRateLoading = ref(false)
let creditRateRefreshInFlight = false
const effectiveUsdtRate = computed<number | null>(() => resolveEffectiveUsdtRate(creditRatePreview.value))

const creditRateModeLabel = computed(() => {
  const mode = creditRatePreview.value?.mode || creditRatePreview.value?.configured_mode || ''
  if (mode === 'okx_c2c') return t('admin.subsites.withdrawals.rate.modeC2c')
  if (mode === 'custom') return t('admin.subsites.withdrawals.rate.modeCustom')
  return ''
})

function formatRowUsdtAmount(usdAmount: number | null | undefined): string | null {
  return formatUsdtPayoutAmount(usdAmount, effectiveUsdtRate.value)
}

function isCreditRateExpired(): boolean {
  const expiresAt = creditRatePreview.value?.expires_at
  if (!expiresAt) return false
  const ts = Date.parse(expiresAt)
  return Number.isFinite(ts) && ts <= Date.now()
}

const isActiveWithdrawalPaid = computed(() => activeWithdrawal.value?.status === 'paid')

const activeModalUsdtAmount = computed<string | null>(() => {
  const target = activeWithdrawal.value
  if (!target || target.payout_method !== 'usdt') return null
  return formatUsdtPayoutAmount(target.amount, effectiveUsdtRate.value)
})

const activeModalUsdtCopyKey = computed(() =>
  activeModalUsdtAmount.value ? `modal-usdt-amount-${activeModalUsdtAmount.value}` : 'modal-usdt-amount',
)

async function loadCreditRate(refresh = false) {
  if (typeof adminCryptoAPI?.getCreditRate !== 'function') return
  // Never let a background cached load supersede an in-flight forced refresh.
  if (!refresh && creditRateRefreshInFlight) return
  const seq = ++creditRateSeq
  creditRateLoading.value = true
  if (refresh) {
    creditRateRefreshInFlight = true
  }
  try {
    const preview = await adminCryptoAPI.getCreditRate(refresh ? { refresh: true } : undefined)
    if (seq !== creditRateSeq) return
    creditRatePreview.value = resolveEffectiveUsdtRate(preview) !== null ? (preview ?? null) : null
  } catch {
    // Clear stale rate on failure so outdated numbers are never presented as fresh.
    if (seq !== creditRateSeq) return
    creditRatePreview.value = null
  } finally {
    if (seq === creditRateSeq) {
      creditRateLoading.value = false
      creditRateRefreshInFlight = false
    }
  }
}

// Review modal state
const activeWithdrawal = ref<AdminWithdrawalItem | null>(null)
const actionMode = ref<ReviewActionMode>('approve_only')
const submittingAction = ref(false)
const rejectReasonError = ref('')
const actionForm = reactive({
  payout_reference: '',
  admin_note: '',
  reject_reason: '',
})

// Authenticated QR blob state
const qrObjectUrl = ref('')
const qrBlob = ref<Blob | null>(null)
const qrLoading = ref(false)
const qrError = ref('')
const isIosDevice = computed(() => isIOSLike())
let qrLoadToken = 0

function isAffiliateItem(row: Pick<AdminWithdrawalItem, 'source_type' | 'subsite_id'> | null | undefined): boolean {
  if (!row) return false
  if (row.source_type === 'affiliate') return true
  if (row.source_type === 'subsite') return false
  return Number(row.subsite_id || 0) <= 0
}

function sourceBadgeLabel(row: Pick<AdminWithdrawalItem, 'source_type' | 'subsite_id'>): string {
  return isAffiliateItem(row)
    ? t('admin.subsites.withdrawals.sources.affiliate')
    : t('admin.subsites.withdrawals.sources.subsite')
}

const totalPendingObligation = computed(
  () => Number(summary.pending_amount || 0) + Number(summary.approved_amount || 0),
)
const totalPendingObligationCount = computed(
  () => Number(summary.pending_count || 0) + Number(summary.approved_count || 0),
)

const hasActiveFilters = computed(
  () =>
    Boolean(
      filters.source_type !== props.defaultSourceType ||
        filters.status ||
        filters.payout_method ||
        String(filters.subsiteIdInput ?? '').trim() ||
        String(filters.userIdInput ?? '').trim() ||
        filters.search.trim(),
    ),
)

const sourceFilterPills = computed<Array<{ value: SourceFilterValue; label: string; count?: number }>>(() => {
  const subsitePending = Number(summary.subsite_pending_count ?? 0)
  const affiliatePending = Number(summary.affiliate_pending_count ?? 0)
  const totalCombinedPending = subsitePending + affiliatePending
  return [
    {
      value: '',
      label: t('admin.subsites.withdrawals.sources.all'),
      count: totalCombinedPending > 0 ? totalCombinedPending : summary.pending_count,
    },
    {
      value: 'subsite',
      label: t('admin.subsites.withdrawals.sources.subsite'),
      count: subsitePending,
    },
    {
      value: 'affiliate',
      label: t('admin.subsites.withdrawals.sources.affiliate'),
      count: affiliatePending,
    },
  ]
})

const statusPills = computed<Array<{ value: string; label: string; count?: number; badgeColor: UiBadgeColor }>>(() => [
  { value: '', label: t('admin.subsites.withdrawals.filters.statusAll'), badgeColor: 'neutral' },
  {
    value: 'pending',
    label: t('admin.subsites.withdrawals.statuses.pending'),
    count: summary.pending_count,
    badgeColor: 'warning',
  },
  {
    value: 'approved',
    label: t('admin.subsites.withdrawals.statuses.approved'),
    count: summary.approved_count,
    badgeColor: 'info',
  },
  { value: 'paid', label: t('admin.subsites.withdrawals.statuses.paid'), badgeColor: 'success' },
  { value: 'rejected', label: t('admin.subsites.withdrawals.statuses.rejected'), badgeColor: 'error' },
  { value: 'cancelled', label: t('admin.subsites.withdrawals.statuses.cancelled'), badgeColor: 'neutral' },
])

const payoutMethodOptions = computed(() => [
  { value: '', label: t('admin.subsites.withdrawals.filters.methodAll') },
  { value: 'usdt', label: t('admin.subsites.withdrawals.methods.usdt') },
  { value: 'alipay', label: t('admin.subsites.withdrawals.methods.alipay') },
])

const columns = computed<Column[]>(() => [
  { key: 'request', label: t('admin.subsites.withdrawals.columns.request') },
  { key: 'applicant', label: t('admin.subsites.withdrawals.columns.applicant') },
  { key: 'amount', label: t('admin.subsites.withdrawals.columns.amount'), class: 'text-right' },
  { key: 'payout', label: t('admin.subsites.withdrawals.columns.payout') },
  { key: 'status', label: t('admin.subsites.withdrawals.columns.status') },
  { key: 'actions', label: t('admin.subsites.withdrawals.columns.actions'), class: 'text-right' },
])

const currentAdminId = computed<number | null>(() => {
  const id = Number(authStore?.user?.id ?? 0)
  return Number.isInteger(id) && id > 0 ? id : null
})

const isClaimedByAnotherAdmin = computed(() => {
  const target = activeWithdrawal.value
  if (!target || target.status !== 'approved') return false
  if (target.reviewed_by == null || currentAdminId.value == null) return false
  return Number(target.reviewed_by) !== currentAdminId.value
})

const canActOnActive = computed(() => {
  const target = activeWithdrawal.value
  if (!target) return false
  if (target.status === 'pending') return true
  if (target.status === 'approved') return !isClaimedByAnotherAdmin.value
  return false
})

const showAuditTrail = computed(() => {
  const target = activeWithdrawal.value
  if (!target) return false
  if (
    target.status === 'paid' ||
    target.status === 'rejected' ||
    target.status === 'cancelled' ||
    target.status === 'approved'
  ) {
    return true
  }
  return Boolean(target.reviewed_at || target.admin_note || target.payout_reference)
})

function isAutoApprovedItem(row: AdminWithdrawalItem | null | undefined): boolean {
  return Boolean(row && row.status === 'approved' && row.reviewed_by == null)
}

const reviewedByDisplay = computed(() => {
  const target = activeWithdrawal.value
  if (!target) return '—'
  if (target.reviewed_by_email) return target.reviewed_by_email
  if (target.reviewed_by != null && target.reviewed_by > 0) return `#${target.reviewed_by}`
  if (target.status === 'approved' || target.reviewed_at) {
    return t('admin.subsites.withdrawals.modal.reviewedBySystemAuto')
  }
  return '—'
})

const modalTitle = computed(() => {
  if (!activeWithdrawal.value) return ''
  return canActOnActive.value
    ? t('admin.subsites.withdrawals.modal.titleReview')
    : t('admin.subsites.withdrawals.modal.titleDetail')
})

const rejectModeLabel = computed(() => {
  const target = activeWithdrawal.value
  if (!target) return t('admin.subsites.withdrawals.modal.modeReject')
  if (target.status === 'approved') {
    return isAffiliateItem(target)
      ? t('admin.subsites.withdrawals.modal.modeRejectApprovedAffiliate')
      : t('admin.subsites.withdrawals.modal.modeRejectApproved')
  }
  return isAffiliateItem(target)
    ? t('admin.subsites.withdrawals.modal.modeRejectAffiliate')
    : t('admin.subsites.withdrawals.modal.modeReject')
})

const rejectWarningText = computed(() =>
  isAffiliateItem(activeWithdrawal.value)
    ? t('admin.subsites.withdrawals.modal.rejectWarningAffiliate')
    : t('admin.subsites.withdrawals.modal.rejectWarning'),
)

const actionModeDescription = computed(() => {
  const target = activeWithdrawal.value
  const affiliate = isAffiliateItem(target)
  if (actionMode.value === 'approve_only') {
    return affiliate
      ? t('admin.subsites.withdrawals.modal.modeApproveOnlyDescAffiliate')
      : t('admin.subsites.withdrawals.modal.modeApproveOnlyDesc')
  }
  if (target && target.reviewed_by == null) {
    return affiliate
      ? t('admin.subsites.withdrawals.modal.modePayAutoApprovedDescAffiliate')
      : t('admin.subsites.withdrawals.modal.modePayAutoApprovedDesc')
  }
  return affiliate
    ? t('admin.subsites.withdrawals.modal.modePayApprovedDescAffiliate')
    : t('admin.subsites.withdrawals.modal.modePayApprovedDesc')
})

const submitButtonColor = computed<'success' | 'primary' | 'error'>(() => {
  if (actionMode.value === 'reject') return 'error'
  if (actionMode.value === 'pay') return 'success'
  return 'primary'
})

const submitButtonIcon = computed(() => {
  if (actionMode.value === 'reject') return 'i-kubai-ban'
  if (actionMode.value === 'approve_only') return 'i-kubai-check'
  return 'i-kubai-badge-verified'
})

const submitButtonLabel = computed(() => {
  if (actionMode.value === 'reject') {
    return isAffiliateItem(activeWithdrawal.value)
      ? t('admin.subsites.withdrawals.modal.confirmRejectAffiliate')
      : t('admin.subsites.withdrawals.modal.confirmReject')
  }
  if (actionMode.value === 'approve_only') return t('admin.subsites.withdrawals.modal.confirmApproveOnly')
  return t('admin.subsites.withdrawals.modal.confirmMarkPaid')
})

function statusLabel(status: AdminWithdrawalStatus | string): string {
  switch (status) {
    case 'pending':
    case 'approved':
    case 'paid':
    case 'rejected':
    case 'cancelled':
      return t(`admin.subsites.withdrawals.statuses.${status}`)
    default:
      return status || '—'
  }
}

function networkShortLabel(network: AdminWithdrawalUsdtNetwork | '' | undefined): string {
  return withdrawalNetworkLabel(t, 'admin.subsites.withdrawals.networks', network, 'USDT')
}

function networkFullLabel(network: AdminWithdrawalUsdtNetwork | '' | undefined): string {
  return withdrawalNetworkLabel(t, 'admin.subsites.withdrawals.networkFullNames', network, 'USDT')
}

function parsePositiveId(rawValue: string): number | undefined {
  const raw = String(rawValue ?? '').trim()
  if (!raw) return undefined
  const num = Number(raw)
  return Number.isSafeInteger(num) && num > 0 ? num : undefined
}

async function copyText(text: string | undefined, key: string) {
  const value = (text || '').trim()
  if (!value) return
  const ok = await writeClipboardText(value)
  if (!ok) {
    appStore.showError(t('common.copyFailed'))
    return
  }
  copiedKey.value = key
  appStore.showSuccess(t('admin.subsites.withdrawals.actions.copied'))
  if (copyResetTimer) clearTimeout(copyResetTimer)
  copyResetTimer = setTimeout(() => {
    copiedKey.value = ''
    copyResetTimer = null
  }, 1800)
}

function revokeQrObjectUrl() {
  if (qrObjectUrl.value && typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
    URL.revokeObjectURL(qrObjectUrl.value)
  }
  qrObjectUrl.value = ''
  qrBlob.value = null
}

async function loadWithdrawalQr(item: AdminWithdrawalItem) {
  const token = ++qrLoadToken
  revokeQrObjectUrl()
  qrError.value = ''
  if (item.payout_method !== 'alipay' || !item.has_snapshot_alipay_qr) {
    qrLoading.value = false
    return
  }
  if (typeof adminWithdrawalsAPI.fetchWithdrawalAlipayQRBlob !== 'function') {
    qrError.value = t('admin.subsites.withdrawals.modal.alipayQrLoadError')
    return
  }
  qrLoading.value = true
  try {
    const blob = await adminWithdrawalsAPI.fetchWithdrawalAlipayQRBlob(item.id)
    if (token !== qrLoadToken) return
    qrBlob.value = blob
    if (typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
      qrObjectUrl.value = URL.createObjectURL(blob)
    } else {
      qrBlob.value = null
      qrError.value = t('admin.subsites.withdrawals.modal.alipayQrLoadError')
    }
  } catch {
    if (token !== qrLoadToken) return
    qrError.value = t('admin.subsites.withdrawals.modal.alipayQrLoadError')
  } finally {
    if (token === qrLoadToken) {
      qrLoading.value = false
    }
  }
}

async function downloadActiveQr() {
  if (!qrObjectUrl.value || !activeWithdrawal.value || typeof document === 'undefined') return
  const ext = extensionForMime(activeWithdrawal.value.snapshot_alipay_qr_mime || qrBlob.value?.type)
  const safeBase = (activeWithdrawal.value.request_no || 'alipay-qr').replace(/[^A-Za-z0-9._-]/g, '_')
  const fileName = `${safeBase}.${ext}`
  const mime = qrBlob.value?.type || activeWithdrawal.value.snapshot_alipay_qr_mime || 'image/png'

  if (isIOSLike()) {
    const file =
      qrBlob.value && typeof File === 'function'
        ? new File([qrBlob.value], fileName, { type: mime })
        : null
    if (
      file &&
      typeof navigator !== 'undefined' &&
      typeof navigator.share === 'function' &&
      typeof navigator.canShare === 'function' &&
      navigator.canShare({ files: [file] })
    ) {
      try {
        await navigator.share({ files: [file], title: fileName })
        return
      } catch (error) {
        if ((error as { name?: string } | null)?.name === 'AbortError') {
          return
        }
        appStore.showError(t('admin.subsites.withdrawals.modal.alipaySaveIosFallbackHint'))
        return
      }
    }
    appStore.showError(t('admin.subsites.withdrawals.modal.alipaySaveIosFallbackHint'))
    return
  }

  const link = document.createElement('a')
  link.href = qrObjectUrl.value
  link.download = fileName
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
}

function applyLocalWithdrawalMutation(updated: AdminWithdrawalItem | undefined) {
  if (!updated || !updated.id) return
  const idx = items.value.findIndex((row) => row.id === updated.id)
  if (idx !== -1) {
    if (filters.status && updated.status !== filters.status) {
      items.value.splice(idx, 1)
      total.value = Math.max(0, total.value - 1)
    } else {
      items.value.splice(idx, 1, updated)
    }
  }
  if (activeWithdrawal.value?.id === updated.id) {
    activeWithdrawal.value = updated
  }
}

async function loadWithdrawals() {
  if (typeof adminWithdrawalsAPI.listWithdrawals !== 'function') return
  const seq = ++listRequestSeq
  loading.value = true
  try {
    const res = await adminWithdrawalsAPI.listWithdrawals({
      page: pagination.page,
      page_size: pagination.page_size,
      source_type: filters.source_type || undefined,
      status: filters.status || undefined,
      payout_method: filters.payout_method || undefined,
      subsite_id: filters.source_type === 'affiliate' ? undefined : parsePositiveId(filters.subsiteIdInput),
      user_id: parsePositiveId(filters.userIdInput),
      search: filters.search.trim() || undefined,
    })
    if (seq !== listRequestSeq) return
    items.value = Array.isArray(res?.items) ? [...res.items] : []
    total.value = Number(res?.total ?? items.value.length)
    if (typeof res?.page === 'number' && Number.isFinite(res.page) && res.page > 0) {
      pagination.page = res.page
    }
    if (typeof res?.page_size === 'number' && Number.isFinite(res.page_size) && res.page_size > 0) {
      pagination.page_size = res.page_size
    }
    const nextSummary = res?.summary
    summary.pending_count = Number(nextSummary?.pending_count ?? 0)
    summary.approved_count = Number(nextSummary?.approved_count ?? 0)
    summary.pending_amount = Number(nextSummary?.pending_amount ?? 0)
    summary.approved_amount = Number(nextSummary?.approved_amount ?? 0)
    summary.paid_total_amount = Number(nextSummary?.paid_total_amount ?? 0)
    summary.subsite_pending_count = Number(nextSummary?.subsite_pending_count ?? 0)
    summary.affiliate_pending_count = Number(nextSummary?.affiliate_pending_count ?? 0)
    loaded.value = true
    emit('pending-count-change', summary.pending_count)

    if (activeWithdrawal.value) {
      const updated = items.value.find((row) => row.id === activeWithdrawal.value?.id)
      if (updated) {
        activeWithdrawal.value = updated
      }
    }
  } catch (error) {
    if (seq !== listRequestSeq) return
    appStore.showError(extractPayoutErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === listRequestSeq) {
      loading.value = false
    }
  }
}

async function ensureLoaded() {
  if (!loaded.value) {
    void loadCreditRate(false)
    await loadWithdrawals()
  }
}

async function refresh() {
  void loadCreditRate(false)
  await loadWithdrawals()
}

function selectSourceFilter(next: SourceFilterValue) {
  if (filters.source_type === next) return
  filters.source_type = next
  if (next === 'affiliate') {
    filters.subsiteIdInput = ''
  }
  pagination.page = 1
  void loadWithdrawals()
}

function selectStatusFilter(next: string) {
  filters.status = next
  pagination.page = 1
  void loadWithdrawals()
}

function handleImmediateFilter() {
  pagination.page = 1
  void loadWithdrawals()
}

function handleDebouncedFilter() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    pagination.page = 1
    void loadWithdrawals()
  }, 250)
}

function resetFilters() {
  filters.source_type = props.defaultSourceType
  filters.status = ''
  filters.payout_method = ''
  filters.subsiteIdInput = ''
  filters.userIdInput = ''
  filters.search = ''
  pagination.page = 1
  void loadWithdrawals()
}

function handlePageChange(page: number) {
  pagination.page = page
  void loadWithdrawals()
}

function handlePageSizeChange(pageSize: number) {
  pagination.page_size = pageSize
  pagination.page = 1
  void loadWithdrawals()
}

function selectActionMode(mode: ReviewActionMode) {
  actionMode.value = mode
  rejectReasonError.value = ''
}

function openReviewModal(row: AdminWithdrawalItem) {
  activeWithdrawal.value = row
  actionMode.value = row.status === 'pending' ? 'approve_only' : 'pay'
  rejectReasonError.value = ''
  actionForm.payout_reference = row.payout_reference || ''
  actionForm.admin_note = row.admin_note || ''
  actionForm.reject_reason = ''
  void loadWithdrawalQr(row)
  if (row.payout_method === 'usdt' && (effectiveUsdtRate.value === null || isCreditRateExpired()) && !creditRateLoading.value) {
    void loadCreditRate(false)
  }
}

function closeReviewModal() {
  qrLoadToken += 1
  revokeQrObjectUrl()
  qrLoading.value = false
  qrError.value = ''
  rejectReasonError.value = ''
  activeWithdrawal.value = null
}

async function handleSubmitAction() {
  const target = activeWithdrawal.value
  if (!target || !canActOnActive.value) return

  const payoutReference = actionForm.payout_reference.trim()
  const adminNote = actionForm.admin_note.trim()
  const rejectReason = actionForm.reject_reason.trim()

  if (actionMode.value === 'reject' && !rejectReason) {
    rejectReasonError.value = t('admin.subsites.withdrawals.modal.rejectReasonRequired')
    return
  }

  const targetIsAffiliate = isAffiliateItem(target)
  submittingAction.value = true
  try {
    let updated: AdminWithdrawalItem | undefined
    if (actionMode.value === 'reject') {
      updated = await adminWithdrawalsAPI.rejectWithdrawal(target.id, {
        reject_reason: rejectReason,
        ...(adminNote ? { admin_note: adminNote } : {}),
      })
      appStore.showSuccess(
        targetIsAffiliate
          ? t('admin.subsites.withdrawals.modal.rejectSuccessAffiliate')
          : t('admin.subsites.withdrawals.modal.rejectSuccess'),
      )
    } else if (actionMode.value === 'approve_only') {
      updated = await adminWithdrawalsAPI.approveWithdrawal(target.id, {
        mark_paid: false,
        ...(adminNote ? { admin_note: adminNote } : {}),
      })
      appStore.showSuccess(t('admin.subsites.withdrawals.modal.approveSuccess'))
    } else {
      updated = await adminWithdrawalsAPI.markWithdrawalPaid(target.id, {
        ...(payoutReference ? { payout_reference: payoutReference } : {}),
        ...(adminNote ? { admin_note: adminNote } : {}),
      })
      appStore.showSuccess(t('admin.subsites.withdrawals.modal.markPaidSuccess'))
    }

    applyLocalWithdrawalMutation(updated)
    closeReviewModal()
    await loadWithdrawals()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const normalizedCode = normalizePayoutErrorCode(extractPayoutErrorCode(error))
    if (normalizedCode === 'WITHDRAWAL_DEBT_EXISTS' && (actionMode.value === 'pay' || actionMode.value === 'approve_only')) {
      appStore.showError(t('admin.subsites.withdrawals.modal.debtBlockedError'))
    } else {
      appStore.showError(extractPayoutErrorMessage(error, t('common.unknownError'), t))
    }
    if (actionMode.value === 'pay' || actionMode.value === 'approve_only') {
      void loadWithdrawals()
    }
  } finally {
    submittingAction.value = false
  }
}

watch(
  () => props.visible,
  (isVisible) => {
    if (isVisible && !loaded.value) {
      void ensureLoaded()
    }
  },
)

onMounted(() => {
  if (props.visible) {
    void ensureLoaded()
  }
})

onUnmounted(() => {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  if (copyResetTimer) {
    clearTimeout(copyResetTimer)
    copyResetTimer = null
  }
  qrLoadToken += 1
  creditRateSeq += 1
  revokeQrObjectUrl()
})

defineExpose({
  ensureLoaded,
  refresh,
})
</script>

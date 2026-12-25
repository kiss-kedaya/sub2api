<template>
  <div class="space-y-5" data-testid="subsite-panel-affiliate">
    <!-- Top Section: Unified Invite Rebate Config + Owner Liquidity -->
    <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-5">
      <form
        class="surface-card space-y-4 p-4 sm:p-5 lg:col-span-3"
        data-testid="affiliate-config-form"
        @submit.prevent="handleSaveConfig"
      >
        <div class="flex items-center gap-1.5">
          <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.title') }}</h2>
          <HelpTooltip
            trigger="auto"
            side="bottom"
            :content="t('subsiteAdmin.affiliate.description')"
            width-class="w-72"
          />
        </div>

        <div class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-4 py-3">
          <div class="flex items-center gap-1.5">
            <span class="text-sm font-medium text-highlighted">{{ t('subsiteAdmin.affiliate.enabledLabel') }}</span>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.affiliate.enabledHint')"
              width-class="w-72"
            />
          </div>
          <USwitch
            v-model="configForm.enabled"
            :disabled="readOnly || configLoading"
            :aria-label="t('subsiteAdmin.affiliate.enabledLabel')"
            data-testid="affiliate-enabled-switch"
          />
        </div>

        <UAlert
          v-if="config?.platform_affiliate_enabled === false"
          color="error"
          variant="subtle"
          icon="i-kubai-shield-off"
          :description="t('subsiteAdmin.affiliate.platformDisabledNotice')"
          data-testid="affiliate-platform-disabled-notice"
        />

        <UAlert
          v-if="config && !config.enabled"
          color="warning"
          variant="subtle"
          icon="i-kubai-circle-pause"
          :description="t('subsiteAdmin.affiliate.disabledNotice')"
          data-testid="affiliate-disabled-notice"
        />

        <UFormField :label="t('subsiteAdmin.affiliate.rateLabel')">
          <div class="flex flex-wrap items-center gap-2">
            <UInput
              v-model="configForm.rateInput"
              type="text"
              inputmode="decimal"
              class="min-w-0 flex-1"
              :disabled="readOnly || configLoading"
              :placeholder="t('subsiteAdmin.affiliate.ratePlaceholder', { baseline: baselinePercent })"
              data-testid="affiliate-rate-input"
            />
            <UButton
              v-if="configForm.rateInput !== ''"
              type="button"
              color="neutral"
              variant="subtle"
              :disabled="readOnly || savingConfig"
              :label="t('subsiteAdmin.affiliate.resetToDefault')"
              data-testid="affiliate-reset-default-btn"
              @click="handleResetToDefault"
            />
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-2">
            <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
              {{ t('subsiteAdmin.affiliate.baselineLabel', { baseline: baselinePercent }) }}
            </UBadge>
            <UBadge
              :color="excessPercent > 0 ? 'warning' : 'success'"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-excess-badge"
            >
              {{ t('subsiteAdmin.affiliate.ownerCutLabel', { excess: excessPercent }) }}
            </UBadge>
          </div>
        </UFormField>

        <div class="flex justify-end pt-1">
          <UButton
            type="submit"
            color="primary"
            class="w-full justify-center sm:w-auto"
            :loading="savingConfig"
            :disabled="readOnly || configLoading"
            :label="t('subsiteAdmin.affiliate.saveButton')"
            data-testid="affiliate-config-save-btn"
          />
        </div>
      </form>

      <div class="surface-card flex flex-col justify-between space-y-4 p-4 sm:p-5 lg:col-span-2">
        <div class="space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.walletSummaryTitle') }}</h3>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                width-class="w-80"
                :aria-label="t('subsiteAdmin.affiliate.fundingRulesTitle')"
                data-testid="affiliate-funding-rules"
              >
                <template #content>
                  <p class="font-medium text-white">{{ t('subsiteAdmin.affiliate.fundingRulesTitle') }}</p>
                  <ul class="mt-1.5 space-y-1 text-xs leading-relaxed">
                    <li>{{ t('subsiteAdmin.affiliate.fundingRule1', { baseline: baselinePercent }) }}</li>
                    <li>{{ t('subsiteAdmin.affiliate.fundingRule2', { baseline: baselinePercent }) }}</li>
                    <li>{{ t('subsiteAdmin.affiliate.fundingRule3', { baseline: baselinePercent }) }}</li>
                    <li>{{ t('subsiteAdmin.affiliate.fundingRule4') }}</li>
                  </ul>
                </template>
              </HelpTooltip>
            </div>
            <UBadge
              v-if="rebateFreezeHours > 0"
              color="neutral"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-freeze-hours-badge"
            >
              {{ t('subsiteAdmin.affiliate.freezeHoursBadge', { hours: rebateFreezeHours }) }}
            </UBadge>
          </div>
          <div class="grid grid-cols-2 gap-2.5 sm:gap-3">
            <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
              <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.availableCommissionLabel') }}</p>
              <p class="mt-1 whitespace-normal break-words text-base font-semibold tabular-nums text-highlighted sm:text-lg">
                {{ formatSubsiteUsd(config?.available_commission ?? 0) }}
              </p>
            </div>
            <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
              <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.ownerSpendableBalanceLabel') }}</p>
              <p class="mt-1 whitespace-normal break-words text-base font-semibold tabular-nums text-highlighted sm:text-lg" data-testid="affiliate-owner-spendable-balance">
                {{ formatSubsiteUsd(ownerSpendableBalance) }}
              </p>
              <p v-if="ownerFrozenBalance > 0" class="mt-0.5 text-[11px] tabular-nums text-muted" data-testid="affiliate-owner-frozen-hint">
                {{ t('subsiteAdmin.affiliate.ownerFrozenHint', { frozen: formatSubsiteUsd(ownerFrozenBalance) }) }}
              </p>
            </div>
          </div>

          <UAlert
            v-if="debtBalance > 0"
            color="error"
            variant="subtle"
            icon="i-kubai-octagon-alert"
            :description="t('subsiteAdmin.affiliate.debtDowngradeAlert', { debt: formatSubsiteUsd(debtBalance), baseline: baselinePercent })"
            data-testid="affiliate-debt-block-alert"
          />

          <UAlert
            v-else-if="showExcessLiquidityWarning"
            color="warning"
            variant="subtle"
            icon="i-kubai-triangle-alert"
            :description="t('subsiteAdmin.affiliate.insufficientLiquidityWarning', { baseline: baselinePercent })"
            data-testid="affiliate-liquidity-warning"
          />
        </div>
      </div>
    </div>

    <!-- Bottom Section: Per-User Invite Rebate Overrides + Subsite Rebate Details -->
    <div class="surface-card overflow-hidden">
      <div class="flex flex-col gap-3 border-b border-default px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between sm:px-5">
        <div
          class="inline-flex w-full items-center gap-1 rounded-xl border border-default bg-elevated/70 p-1 sm:w-auto dark:bg-white/[0.04]"
          role="tablist"
          :aria-label="t('subsiteAdmin.affiliate.title')"
        >
          <UButton
            type="button"
            role="tab"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-kubai-users"
            :aria-selected="activeBottomTab === 'overrides' ? 'true' : 'false'"
            class="min-h-9 flex-1 justify-center rounded-lg px-3 py-1.5 font-medium transition-colors duration-150 sm:flex-initial"
            :class="activeBottomTab === 'overrides'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-black/5 hover:bg-default dark:bg-white/12 dark:text-white dark:ring-white/15 dark:hover:bg-white/12'
              : 'text-muted hover:bg-transparent hover:text-highlighted'"
            data-testid="subsite-affiliate-tab-overrides"
            @click="switchBottomTab('overrides')"
          >
            <span>{{ t('subsiteAdmin.affiliate.tabs.overrides') }}</span>
            <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-muted dark:bg-white/10">
              {{ usersTotal }}
            </span>
          </UButton>
          <UButton
            type="button"
            role="tab"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-kubai-receipt"
            :aria-selected="activeBottomTab === 'records' ? 'true' : 'false'"
            class="min-h-9 flex-1 justify-center rounded-lg px-3 py-1.5 font-medium transition-colors duration-150 sm:flex-initial"
            :class="activeBottomTab === 'records'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-black/5 hover:bg-default dark:bg-white/12 dark:text-white dark:ring-white/15 dark:hover:bg-white/12'
              : 'text-muted hover:bg-transparent hover:text-highlighted'"
            data-testid="subsite-affiliate-tab-records"
            @click="switchBottomTab('records')"
          >
            <span>{{ t('subsiteAdmin.affiliate.tabs.records') }}</span>
            <span
              v-if="recordsLoaded"
              class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-muted dark:bg-white/10"
            >
              {{ recordsTotal }}
            </span>
          </UButton>
        </div>

        <div v-if="activeBottomTab === 'records'" class="flex items-center justify-end gap-2">
          <UButton
            v-if="hasActiveRecordsFilter"
            color="neutral"
            variant="ghost"
            size="xs"
            icon="i-kubai-rotate-ccw"
            :label="t('subsiteAdmin.affiliate.records.filters.resetFilters')"
            data-testid="subsite-affiliate-records-reset"
            @click="resetRecordsFilters"
          />
          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-kubai-rotate-cw"
            square
            :disabled="recordsLoading"
            :ui="{ leadingIcon: recordsLoading ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="subsite-affiliate-records-refresh"
            @click="() => loadAffiliateRecords()"
          />
        </div>
      </div>

      <!-- Bottom Tab 1: Per-User Invite Rebate Overrides -->
      <template v-if="activeBottomTab === 'overrides'">
        <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center sm:justify-between">
          <div class="flex items-center gap-1.5">
            <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.userOverridesTitle') }}</h3>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.affiliate.userOverridesDescription')"
              width-class="w-72"
            />
          </div>
          <div class="flex flex-wrap items-center gap-3">
            <label class="inline-flex cursor-pointer items-center gap-2 text-xs text-default">
              <USwitch
                v-model="query.configured_only"
                size="sm"
                data-testid="affiliate-configured-only-switch"
                @update:model-value="handleFilterChange"
              />
              <span>{{ t('subsiteAdmin.affiliate.configuredOnlyLabel') }}</span>
            </label>
            <SearchInput
              v-model="query.search"
              class="w-full sm:w-64"
              :placeholder="t('subsiteAdmin.affiliate.searchPlaceholder')"
              data-testid="affiliate-user-search"
              @update:model-value="handleSearchInput"
            />
          </div>
        </div>

      <div class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          v-if="!readOnly"
          :count="userSelection.selectedCount.value"
          @clear="userSelection.clear"
        >
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-kubai-percent"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.setRate')"
            data-testid="affiliate-batch-set-rate-btn"
            @click="openBatchRateDialog"
          />
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-kubai-eraser"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.clearRate')"
            data-testid="affiliate-batch-clear-rate-btn"
            @click="batchClearConfirmOpen = true"
          />
        </SubsiteBatchBar>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="columns"
          :data="userRates"
          :loading="usersLoading"
          :selectable="!readOnly"
          :selected-keys="userSelection.selectedIds.value"
          row-key="user_id"
          @update:selected-keys="(keys) => userSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-user="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1.5 font-medium text-highlighted wrap-anywhere">
                <span>{{ row.email }}</span>
                <button
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.email')"
                  :data-testid="`copy-affiliate-user-email-${row.user_id}`"
                  @click.stop="copyValue(row.email)"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted wrap-anywhere">
                <span>{{ row.username || '—' }}</span>
                <button
                  type="button"
                  class="rounded bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.id')"
                  :data-testid="`copy-affiliate-user-id-${row.user_id}`"
                  @click.stop="copyValue(String(row.user_id))"
                >
                  #{{ row.user_id }}
                </button>
              </div>
            </div>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="row.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="sm">
              {{ row.status === 'active' ? t('subsiteAdmin.users.statusActive') : (row.status || '—') }}
            </UBadge>
          </template>

          <template #cell-effectiveRate="{ row }">
            <UBadge
              v-if="config && !config.enabled"
              color="neutral"
              variant="subtle"
              size="sm"
              class="tabular-nums"
              :data-testid="`affiliate-user-effective-rate-${row.user_id}`"
            >
              {{ t('subsiteAdmin.affiliate.pausedRateBadge') }}
            </UBadge>
            <UBadge
              v-else
              :color="row.rate_percent !== null && row.rate_percent !== undefined ? 'primary' : 'neutral'"
              variant="subtle"
              size="sm"
              class="tabular-nums"
              :data-testid="`affiliate-user-effective-rate-${row.user_id}`"
            >
              {{ effectiveUserRate(row) }}%
            </UBadge>
          </template>

          <template #cell-customRate="{ row }">
            <span
              v-if="row.rate_percent !== null && row.rate_percent !== undefined"
              class="font-medium tabular-nums text-primary"
              :data-testid="`affiliate-user-custom-rate-${row.user_id}`"
            >
              {{ Number(row.rate_percent) }}%
            </span>
            <span v-else class="text-xs text-muted">
              {{ t('subsiteAdmin.affiliate.inheritedBadge', { rate: effectiveDefaultPercent }) }}
            </span>
          </template>

          <template #cell-updated_at="{ row }">
            <span class="text-xs tabular-nums text-muted">
              {{ row.updated_at ? formatSubsiteDateTime(row.updated_at) : '—' }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1.5">
              <UButton
                size="xs"
                color="primary"
                variant="subtle"
                :disabled="readOnly"
                :label="row.rate_percent !== null && row.rate_percent !== undefined
                  ? t('subsiteAdmin.affiliate.editRateButton')
                  : t('subsiteAdmin.affiliate.setRateButton')"
                :data-testid="`affiliate-set-user-rate-${row.user_id}`"
                @click="openUserRateDialog(row)"
              />
              <UButton
                v-if="row.rate_percent !== null && row.rate_percent !== undefined"
                size="xs"
                color="error"
                variant="ghost"
                :disabled="readOnly"
                :label="t('subsiteAdmin.affiliate.clearRateButton')"
                :data-testid="`affiliate-clear-user-rate-${row.user_id}`"
                @click="pendingClearRow = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-kubai-users" :title="t('subsiteAdmin.affiliate.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="usersTotal > 0"
        :page="query.page"
        :total="usersTotal"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
      </template>

      <!-- Bottom Tab 2: Subsite Rebate Details -->
      <div v-else class="space-y-4 p-4 sm:p-5" data-testid="subsite-affiliate-records-panel">
        <div class="flex items-center gap-1.5">
          <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.records.title') }}</h3>
          <HelpTooltip
            trigger="auto"
            side="bottom"
            :content="t('subsiteAdmin.affiliate.records.description')"
            width-class="w-72"
          />
        </div>

        <!-- Filter-scoped reconciliation summary strip -->
        <div
          v-if="recordsSummary"
          class="grid grid-cols-2 gap-2.5 lg:grid-cols-4"
          data-testid="subsite-affiliate-records-summary"
        >
          <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
            <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.records.summary.totalAccrued') }}</p>
            <p class="mt-1 break-words text-base font-semibold tabular-nums text-success">
              {{ formatSubsiteUsd(recordsSummary.total_accrued) }}
            </p>
          </div>
          <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
            <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.records.summary.platformShare') }}</p>
            <p class="mt-1 break-words text-base font-semibold tabular-nums text-highlighted">
              {{ formatSignedNeutralUsd(recordsSummary.platform_amount) }}
            </p>
          </div>
          <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
            <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.records.summary.ownerExcessShare') }}</p>
            <p
              class="mt-1 break-words text-base font-semibold tabular-nums"
              :class="Number(recordsSummary.subsite_owner_excess_amount) > 0 ? 'text-warning' : 'text-highlighted'"
            >
              {{ formatSignedNeutralUsd(recordsSummary.subsite_owner_excess_amount) }}
            </p>
            <p
              v-if="recordsSummary.owner_commission_deducted !== 0 || recordsSummary.owner_balance_deducted !== 0"
              class="mt-0.5 break-words text-[11px] tabular-nums text-muted"
            >
              {{
                t('subsiteAdmin.affiliate.records.summary.ownerDeductBreakdown', {
                  commission: formatSignedNeutralUsd(recordsSummary.owner_commission_deducted),
                  balance: formatSignedNeutralUsd(recordsSummary.owner_balance_deducted),
                })
              }}
            </p>
          </div>
          <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
            <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.records.summary.totalReversed') }}</p>
            <p
              class="mt-1 break-words text-base font-semibold tabular-nums"
              :class="Number(recordsSummary.total_reversed) > 0 ? 'text-error' : 'text-muted'"
            >
              {{ formatSubsiteUsd(recordsSummary.total_reversed) }}
            </p>
          </div>
        </div>

        <!-- Filters -->
        <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center">
          <SearchInput
            v-model="recordsQuery.search"
            class="min-w-0 flex-1 sm:max-w-xs"
            :placeholder="t('subsiteAdmin.affiliate.records.filters.searchPlaceholder')"
            data-testid="subsite-affiliate-records-search"
            @update:model-value="handleRecordsSearchInput"
          />
          <div class="grid grid-cols-2 gap-2 sm:contents">
            <div class="w-full sm:w-32">
              <Select
                v-model="recordsQuery.action"
                :options="recordActionOptions"
                :searchable="false"
                :aria-label="t('subsiteAdmin.affiliate.records.filters.actionAriaLabel')"
                data-testid="subsite-affiliate-records-action"
                @change="handleRecordsFilterChange"
              />
            </div>
            <div class="w-full sm:w-36">
              <Select
                v-model="recordsQuery.source_type"
                :options="recordSourceOptions"
                :searchable="false"
                :aria-label="t('subsiteAdmin.affiliate.records.filters.sourceAriaLabel')"
                data-testid="subsite-affiliate-records-source"
                @change="handleRecordsFilterChange"
              />
            </div>
          </div>
          <div class="w-full sm:w-32">
            <Select
              v-model="recordsQuery.status"
              :options="recordStatusOptions"
              :searchable="false"
              :aria-label="t('subsiteAdmin.affiliate.records.filters.statusAriaLabel')"
              data-testid="subsite-affiliate-records-status"
              @change="handleRecordsFilterChange"
            />
          </div>
          <div class="flex min-w-0 items-center gap-1.5 sm:w-auto">
            <DateRangePicker
              v-model:start-date="recordsQuery.start_at"
              v-model:end-date="recordsQuery.end_at"
              class="min-w-0 flex-1 sm:w-52 sm:flex-initial"
              trigger-class="h-10 rounded-xl max-sm:justify-start max-sm:text-sm max-sm:[&>span]:flex-1 max-sm:[&>span]:text-left"
              @change="handleRecordsFilterChange"
            />
            <UButton
              v-if="recordsQuery.start_at || recordsQuery.end_at"
              color="neutral"
              variant="ghost"
              size="sm"
              square
              icon="i-kubai-x"
              :title="t('subsiteAdmin.affiliate.records.filters.clearDateRange')"
              :aria-label="t('subsiteAdmin.affiliate.records.filters.clearDateRange')"
              data-testid="subsite-affiliate-records-clear-date"
              @click="clearRecordsDateRange"
            />
          </div>
        </div>

        <!-- Persistent inline error alert (both empty-body failure & same-query refresh failure) -->
        <UAlert
          v-if="recordsError && !(recordsLoading && !showRecordsSkeleton && affiliateRecords.length === 0)"
          role="alert"
          color="error"
          variant="subtle"
          orientation="horizontal"
          icon="i-kubai-circle-alert"
          :title="t('subsiteAdmin.affiliate.records.loadFailed')"
          data-testid="subsite-affiliate-records-error"
        >
          <template #actions>
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-kubai-rotate-cw"
              @click="() => loadAffiliateRecords()"
            >
              {{ t('common.refresh') }}
            </UButton>
          </template>
        </UAlert>

        <!-- Quiet cold-load spacer (<180ms) to avoid flashing EmptyState before delayed skeleton -->
        <div
          v-if="recordsLoading && !showRecordsSkeleton && affiliateRecords.length === 0"
          class="min-h-48"
          aria-hidden="true"
          data-testid="subsite-affiliate-records-pending"
        ></div>

        <div
          v-else-if="!(recordsError && affiliateRecords.length === 0)"
          class="-mx-4 max-md:bg-elevated/35 max-md:p-3 sm:-mx-5"
          :class="recordsLoading && affiliateRecords.length > 0 ? 'opacity-70 transition-opacity duration-150' : ''"
          data-testid="subsite-affiliate-records-table"
        >
          <DataTable
            :columns="recordColumns"
            :data="affiliateRecords"
            :loading="showRecordsSkeleton"
            :sticky-first-column="false"
            :sticky-actions-column="false"
            row-key="id"
          >
            <template #cell-inviter="{ row }">
              <div class="min-w-0 max-w-44 whitespace-normal break-words">
                <div class="flex flex-wrap items-center gap-1 font-medium text-highlighted wrap-anywhere">
                  <span>{{ row.inviter_email || '—' }}</span>
                  <button
                    v-if="row.inviter_email"
                    type="button"
                    class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                    :title="t('subsiteAdmin.copy.email')"
                    @click.stop="copyValue(row.inviter_email)"
                  >
                    <Icon name="copy" size="xs" />
                  </button>
                </div>
                <div class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted wrap-anywhere">
                  <span>{{ row.inviter_username || '—' }}</span>
                  <span v-if="row.inviter_id" class="rounded bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums">
                    #{{ row.inviter_id }}
                  </span>
                </div>
              </div>
            </template>

            <template #cell-invitee="{ row }">
              <div class="min-w-0 max-w-44 whitespace-normal break-words">
                <div class="flex flex-wrap items-center gap-1 font-medium text-default wrap-anywhere">
                  <span>{{ row.invitee_email || '—' }}</span>
                  <button
                    v-if="row.invitee_email"
                    type="button"
                    class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                    :title="t('subsiteAdmin.copy.email')"
                    @click.stop="copyValue(row.invitee_email)"
                  >
                    <Icon name="copy" size="xs" />
                  </button>
                </div>
                <div class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted wrap-anywhere">
                  <span>{{ row.invitee_username || '—' }}</span>
                  <span v-if="row.invitee_id" class="rounded bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums">
                    #{{ row.invitee_id }}
                  </span>
                </div>
              </div>
            </template>

            <template #cell-typeSource="{ row }">
              <div class="flex flex-wrap items-center gap-1.5">
                <UBadge
                  :color="row.action === 'accrue' ? 'success' : 'error'"
                  variant="subtle"
                  size="sm"
                >
                  {{ t(`subsiteAdmin.affiliate.records.actions.${row.action}`) }}
                </UBadge>
                <UBadge color="neutral" variant="outline" size="xs">
                  {{ t(`subsiteAdmin.affiliate.records.sources.${row.source_type}`) }}
                </UBadge>
              </div>
            </template>

            <template #cell-principal_amount="{ row }">
              <span
                v-if="row.principal_amount != null && Number(row.principal_amount) > 0"
                class="font-medium tabular-nums text-highlighted"
              >
                {{ formatSubsiteUsd(row.principal_amount) }}
              </span>
              <span v-else class="text-dimmed">—</span>
            </template>

            <template #cell-rebate_amount="{ row }">
              <span
                class="font-semibold tabular-nums"
                :class="row.action === 'accrue' && Number(row.rebate_amount) >= 0 ? 'text-success' : 'text-error'"
                :data-testid="`subsite-rebate-amount-${row.id}`"
              >
                {{ formatSignedRebateUsd(row.rebate_amount, row.action) }}
              </span>
            </template>

            <template #cell-fundingSplit="{ row }">
              <div class="space-y-0.5 text-xs tabular-nums" :data-testid="`subsite-funding-split-${row.id}`">
                <div class="flex items-center justify-between gap-2 whitespace-nowrap">
                  <span class="text-muted">{{ t('subsiteAdmin.affiliate.records.platformShareLabel') }}</span>
                  <span class="font-medium text-highlighted">{{ formatSignedNeutralUsd(row.platform_amount) }}</span>
                </div>
                <div class="flex items-center justify-between gap-2 whitespace-nowrap">
                  <span class="text-muted">{{ t('subsiteAdmin.affiliate.records.ownerShareLabel') }}</span>
                  <span
                    class="font-medium"
                    :class="Number(row.subsite_owner_excess_amount) !== 0 ? 'text-warning' : 'text-muted'"
                  >
                    {{ formatSignedNeutralUsd(row.subsite_owner_excess_amount) }}
                  </span>
                </div>
                <div
                  v-if="Number(row.owner_commission_deducted) !== 0 || Number(row.owner_balance_deducted) !== 0"
                  class="text-[11px] text-dimmed"
                >
                  {{ t('subsiteAdmin.affiliate.records.commissionDeductedShort') }} {{ formatSignedNeutralUsd(row.owner_commission_deducted) }}
                  ·
                  {{ t('subsiteAdmin.affiliate.records.balanceDeductedShort') }} {{ formatSignedNeutralUsd(row.owner_balance_deducted) }}
                </div>
              </div>
            </template>

            <template #cell-status="{ row }">
              <div class="space-y-1">
                <div class="inline-flex items-center gap-1">
                  <UBadge :color="subsiteRecordStatusColor(row.status)" variant="subtle" size="sm">
                    {{ t(`subsiteAdmin.affiliate.records.statuses.${row.status}`) }}
                  </UBadge>
                  <HelpTooltip
                    v-if="row.status === 'frozen' && row.frozen_until"
                    trigger="auto"
                    :content="t('subsiteAdmin.affiliate.records.frozenTooltip', { time: formatSubsiteDateTime(row.frozen_until) })"
                  />
                </div>
                <p
                  v-if="row.status === 'frozen' && row.frozen_until"
                  class="text-[11px] tabular-nums text-warning"
                >
                  {{ t('subsiteAdmin.affiliate.records.frozenUntilShort', { time: formatSubsiteDateTime(row.frozen_until) }) }}
                </p>
              </div>
            </template>

            <template #cell-created_at="{ row }">
              <span class="text-xs tabular-nums text-muted">
                {{ formatSubsiteDateTime(row.created_at) }}
              </span>
            </template>

            <template #mobile-card="{ row }">
              <div class="space-y-2.5" :data-testid="`subsite-rebate-card-${row.id}`">
                <div class="flex items-start justify-between gap-2">
                  <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                    <UBadge
                      :color="row.action === 'accrue' ? 'success' : 'error'"
                      variant="subtle"
                      size="sm"
                    >
                      {{ t(`subsiteAdmin.affiliate.records.actions.${row.action}`) }}
                    </UBadge>
                    <UBadge color="neutral" variant="outline" size="xs">
                      {{ t(`subsiteAdmin.affiliate.records.sources.${row.source_type}`) }}
                    </UBadge>
                  </div>
                  <span
                    class="shrink-0 text-base font-semibold tabular-nums"
                    :class="row.action === 'accrue' && Number(row.rebate_amount) >= 0 ? 'text-success' : 'text-error'"
                  >
                    {{ formatSignedRebateUsd(row.rebate_amount, row.action) }}
                  </span>
                </div>

                <div class="space-y-1.5 rounded-lg bg-elevated/45 px-3 py-2 text-xs">
                  <div class="flex items-start justify-between gap-3">
                    <span class="shrink-0 text-muted">{{ t('subsiteAdmin.affiliate.records.columns.inviter') }}</span>
                    <div class="min-w-0 text-right wrap-anywhere">
                      <span class="font-medium text-highlighted">{{ row.inviter_email || '—' }}</span>
                      <span v-if="row.inviter_username" class="block text-[11px] text-muted">{{ row.inviter_username }}</span>
                    </div>
                  </div>
                  <div class="flex items-start justify-between gap-3">
                    <span class="shrink-0 text-muted">{{ t('subsiteAdmin.affiliate.records.columns.invitee') }}</span>
                    <div class="min-w-0 text-right wrap-anywhere">
                      <span class="text-default">{{ row.invitee_email || '—' }}</span>
                      <span v-if="row.invitee_username" class="block text-[11px] text-muted">{{ row.invitee_username }}</span>
                    </div>
                  </div>
                  <div class="flex items-center justify-between gap-3">
                    <span class="shrink-0 text-muted">{{ t('subsiteAdmin.affiliate.records.columns.principal') }}</span>
                    <span class="font-medium tabular-nums text-highlighted">
                      {{ row.principal_amount != null && Number(row.principal_amount) > 0 ? formatSubsiteUsd(row.principal_amount) : '—' }}
                    </span>
                  </div>
                  <div class="border-t border-default/60 pt-1.5">
                    <div class="flex items-center justify-between gap-2 tabular-nums">
                      <span class="text-muted">{{ t('subsiteAdmin.affiliate.records.platformShareLabel') }}</span>
                      <span class="font-medium text-highlighted">{{ formatSignedNeutralUsd(row.platform_amount) }}</span>
                    </div>
                    <div class="mt-0.5 flex items-center justify-between gap-2 tabular-nums">
                      <span class="text-muted">{{ t('subsiteAdmin.affiliate.records.ownerShareLabel') }}</span>
                      <span
                        class="font-medium"
                        :class="Number(row.subsite_owner_excess_amount) !== 0 ? 'text-warning' : 'text-muted'"
                      >
                        {{ formatSignedNeutralUsd(row.subsite_owner_excess_amount) }}
                      </span>
                    </div>
                    <p
                      v-if="Number(row.owner_commission_deducted) !== 0 || Number(row.owner_balance_deducted) !== 0"
                      class="mt-0.5 text-right text-[11px] tabular-nums text-dimmed"
                    >
                      {{ t('subsiteAdmin.affiliate.records.commissionDeductedShort') }} {{ formatSignedNeutralUsd(row.owner_commission_deducted) }}
                      ·
                      {{ t('subsiteAdmin.affiliate.records.balanceDeductedShort') }} {{ formatSignedNeutralUsd(row.owner_balance_deducted) }}
                    </p>
                  </div>
                </div>

                <div class="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <UBadge :color="subsiteRecordStatusColor(row.status)" variant="subtle" size="xs">
                      {{ t(`subsiteAdmin.affiliate.records.statuses.${row.status}`) }}
                    </UBadge>
                    <span
                      v-if="row.status === 'frozen' && row.frozen_until"
                      class="text-[11px] tabular-nums text-warning"
                    >
                      {{ t('subsiteAdmin.affiliate.records.frozenUntilShort', { time: formatSubsiteDateTime(row.frozen_until) }) }}
                    </span>
                  </div>
                  <span class="text-[11px] tabular-nums text-muted">
                    {{ formatSubsiteDateTime(row.created_at) }}
                  </span>
                </div>
              </div>
            </template>

            <template #empty>
              <EmptyState
                icon="i-kubai-receipt"
                :title="hasActiveRecordsFilter ? t('subsiteAdmin.affiliate.records.emptyFiltered') : t('subsiteAdmin.affiliate.records.empty')"
              >
                <template v-if="hasActiveRecordsFilter" #action>
                  <UButton
                    color="neutral"
                    variant="outline"
                    size="sm"
                    icon="i-kubai-rotate-ccw"
                    :label="t('subsiteAdmin.affiliate.records.filters.resetFilters')"
                    @click="resetRecordsFilters"
                  />
                </template>
              </EmptyState>
            </template>
          </DataTable>
        </div>

        <Pagination
          v-if="recordsTotal > 0"
          :page="recordsQuery.page"
          :total="recordsTotal"
          :page-size="recordsQuery.page_size"
          @update:page="handleRecordsPageChange"
          @update:pageSize="handleRecordsPageSizeChange"
        />
      </div>
    </div>

    <!-- Set/Edit User Override Dialog -->
    <BaseDialog
      :show="Boolean(editingUser)"
      width="normal"
      :title="editingUser ? t('subsiteAdmin.affiliate.dialogTitle', { email: editingUser.email }) : ''"
      @close="editingUser = null"
    >
      <form v-if="editingUser" id="subsite-affiliate-user-form" class="space-y-3" @submit.prevent="handleSaveUserRate">
        <HintFormField
          :label="t('subsiteAdmin.affiliate.dialogRateLabel')"
          :hint="t('subsiteAdmin.affiliate.dialogRateHint')"
          hint-width-class="w-72"
        >
          <UInput
            v-model="editingRateInput"
            type="text"
            inputmode="decimal"
            class="w-full"
            placeholder="0 - 100"
            data-testid="affiliate-user-rate-dialog-input"
          />
          <div v-if="editingRatePreview !== null" class="mt-2 flex flex-wrap items-center gap-2">
            <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
              {{ t('subsiteAdmin.affiliate.baselineLabel', { baseline: Math.min(editingRatePreview, baselinePercent) }) }}
            </UBadge>
            <UBadge
              :color="editingRateExcess > 0 ? 'warning' : 'success'"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-dialog-excess-badge"
            >
              {{ t('subsiteAdmin.affiliate.ownerCutLabel', { excess: editingRateExcess }) }}
            </UBadge>
            <span v-if="editingRatePreview === 0" class="text-xs text-muted">
              {{ t('subsiteAdmin.affiliate.zeroRatePauseNote') }}
            </span>
          </div>
        </HintFormField>
        <UAlert
          v-if="editingRateExcess > 0 && (debtBalance > 0 || totalOwnerLiquidity <= 0)"
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :description="t('subsiteAdmin.affiliate.insufficientLiquidityWarning', { baseline: baselinePercent })"
        />
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="editingUser = null" />
          <UButton
            type="submit"
            form="subsite-affiliate-user-form"
            color="primary"
            :loading="savingUserRate"
            :label="t('subsiteAdmin.affiliate.dialogSave')"
            data-testid="affiliate-user-rate-dialog-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Clear Confirmation -->
    <ConfirmDialog
      :show="Boolean(pendingClearRow)"
      :title="t('subsiteAdmin.affiliate.clearRateButton')"
      :message="pendingClearRow ? t('subsiteAdmin.affiliate.clearConfirm', { email: pendingClearRow.email }) : ''"
      :confirm-text="t('subsiteAdmin.affiliate.clearRateButton')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingClearRow = null"
      @confirm="confirmClearUserRate"
    />

    <BaseDialog
      :show="batchRateDialogOpen"
      width="normal"
      :title="t('subsiteAdmin.batch.setRateTitle')"
      @close="batchRateDialogOpen = false"
    >
      <form id="subsite-affiliate-batch-rate-form" class="space-y-4" @submit.prevent="handleBatchSetRate">
        <UFormField :label="t('subsiteAdmin.batch.setRatePercentLabel')">
          <div class="flex items-center gap-2">
            <UInput
              v-model="batchRateInput"
              type="text"
              inputmode="decimal"
              class="w-40"
              data-testid="affiliate-batch-rate-input"
            />
            <span class="text-xs text-muted">%</span>
          </div>
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="batchRateDialogOpen = false" />
          <UButton
            type="submit"
            form="subsite-affiliate-batch-rate-form"
            color="primary"
            :loading="batchRunning"
            :label="t('common.confirm')"
            data-testid="affiliate-batch-rate-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="batchClearConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmClearRateTitle')"
      :message="t('subsiteAdmin.batch.confirmClearRateMessage', { count: userSelection.selectedCount.value })"
      :confirm-text="t('subsiteAdmin.batch.clearRate')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="batchClearConfirmOpen = false"
      @confirm="confirmBatchClearRates"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import SubsiteBatchBar from './SubsiteBatchBar.vue'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime, formatSubsiteUsd, type UiBadgeColor } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteAffiliateConfig,
  type SubsiteAffiliateRecord,
  type SubsiteAffiliateRecordAction,
  type SubsiteAffiliateRecordSourceType,
  type SubsiteAffiliateRecordStatus,
  type SubsiteAffiliateRecordSummary,
  type SubsiteAffiliateUserRate,
} from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})
const emit = defineEmits<{ updated: [] }>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const loaded = ref(false)
const configLoading = ref(false)
const savingConfig = ref(false)
const usersLoading = ref(false)
const savingUserRate = ref(false)

const config = ref<SubsiteAffiliateConfig | null>(null)
const configForm = reactive({
  enabled: true,
  rateInput: '',
})

const query = reactive({
  page: 1,
  page_size: 20,
  search: '',
  configured_only: false,
})
const userRates = ref<SubsiteAffiliateUserRate[]>([])
const usersTotal = ref(0)
let searchTimer: ReturnType<typeof setTimeout> | null = null

type BottomTab = 'overrides' | 'records'
const activeBottomTab = ref<BottomTab>('overrides')
const recordsLoaded = ref(false)
const recordsLoading = ref(false)
const recordsError = ref(false)
const affiliateRecords = ref<SubsiteAffiliateRecord[]>([])
const recordsTotal = ref(0)
const recordsSummary = ref<SubsiteAffiliateRecordSummary | null>(null)
const showRecordsSkeleton = useDelayedLoading(recordsLoading, {
  delayMs: 180,
  hasData: () => affiliateRecords.value.length > 0,
})
const recordsQuery = reactive<{
  page: number
  page_size: number
  action: SubsiteAffiliateRecordAction | ''
  source_type: SubsiteAffiliateRecordSourceType | ''
  status: SubsiteAffiliateRecordStatus | ''
  search: string
  start_at: string
  end_at: string
}>({
  page: 1,
  page_size: 20,
  action: '',
  source_type: '',
  status: '',
  search: '',
  start_at: '',
  end_at: '',
})
let recordsLoadSeq = 0
let recordsSearchTimer: ReturnType<typeof setTimeout> | null = null
let lastLoadedRecordsQueryKey = ''

function buildSubsiteRecordsQueryKey(): string {
  return JSON.stringify({
    page: recordsQuery.page,
    page_size: recordsQuery.page_size,
    action: recordsQuery.action,
    source_type: recordsQuery.source_type,
    status: recordsQuery.status,
    search: recordsQuery.search.trim(),
    start_at: recordsQuery.start_at,
    end_at: recordsQuery.end_at,
  })
}

const editingUser = ref<SubsiteAffiliateUserRate | null>(null)
const editingRateInput = ref('')
const pendingClearRow = ref<SubsiteAffiliateUserRate | null>(null)

const userSelection = useTableSelection({
  rows: userRates,
  getId: (row) => row.user_id,
})
const batchRunning = ref(false)
const batchRateDialogOpen = ref(false)
const batchRateInput = ref('')
const batchClearConfirmOpen = ref(false)

const baselinePercent = computed(() => Number(config.value?.platform_baseline_percent ?? 3))
const rebateFreezeHours = computed(() => Math.max(0, Number(config.value?.rebate_freeze_hours ?? 0)))
const debtBalance = computed(() => Math.max(0, Number(config.value?.debt_balance ?? 0)))
const ownerFrozenBalance = computed(() => Math.max(0, Number(config.value?.owner_frozen_balance ?? 0)))
const ownerSpendableBalance = computed(() => {
  if (typeof config.value?.owner_spendable_balance === 'number' && Number.isFinite(config.value.owner_spendable_balance)) {
    return Math.max(0, config.value.owner_spendable_balance)
  }
  return Math.max(0, Number(config.value?.owner_balance ?? 0) - ownerFrozenBalance.value)
})
const totalOwnerLiquidity = computed(
  () => Math.max(0, Number(config.value?.available_commission ?? 0)) + ownerSpendableBalance.value,
)
const effectiveDefaultPercent = computed(() => {
  if (config.value?.rate_percent !== null && config.value?.rate_percent !== undefined) {
    return Number(config.value.rate_percent)
  }
  return baselinePercent.value
})
const excessPercent = computed(() => {
  const raw = String(configForm.rateInput ?? '').trim()
  const target = raw === '' ? effectiveDefaultPercent.value : Number(raw)
  if (!Number.isFinite(target) || target <= baselinePercent.value) return 0
  return Number((target - baselinePercent.value).toFixed(2))
})
const hasUserOverrideAboveBaseline = computed(() =>
  userRates.value.some(
    (row) => row.rate_percent !== null && row.rate_percent !== undefined && Number(row.rate_percent) > baselinePercent.value,
  ),
)
const showExcessLiquidityWarning = computed(
  () =>
    Boolean(config.value?.enabled) &&
    (excessPercent.value > 0 || hasUserOverrideAboveBaseline.value) &&
    totalOwnerLiquidity.value <= 0,
)
const editingRatePreview = computed<number | null>(() => {
  const raw = String(editingRateInput.value ?? '').trim()
  if (raw === '') return null
  const num = Number(raw)
  if (!Number.isFinite(num) || num < 0 || num > 100) return null
  return Number(num.toFixed(2))
})
const editingRateExcess = computed(() => {
  if (editingRatePreview.value === null || editingRatePreview.value <= baselinePercent.value) return 0
  return Number((editingRatePreview.value - baselinePercent.value).toFixed(2))
})

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('subsiteAdmin.affiliate.columns.user') },
  { key: 'status', label: t('subsiteAdmin.affiliate.columns.status') },
  { key: 'effectiveRate', label: t('subsiteAdmin.affiliate.columns.effectiveRate') },
  { key: 'customRate', label: t('subsiteAdmin.affiliate.columns.customRate') },
  { key: 'updated_at', label: t('subsiteAdmin.affiliate.columns.updatedAt') },
  { key: 'actions', label: t('subsiteAdmin.affiliate.columns.actions'), class: 'text-right' },
])

const recordColumns = computed<Column[]>(() => [
  { key: 'inviter', label: t('subsiteAdmin.affiliate.records.columns.inviter') },
  { key: 'invitee', label: t('subsiteAdmin.affiliate.records.columns.invitee') },
  { key: 'typeSource', label: t('subsiteAdmin.affiliate.records.columns.typeSource') },
  { key: 'principal_amount', label: t('subsiteAdmin.affiliate.records.columns.principal') },
  { key: 'rebate_amount', label: t('subsiteAdmin.affiliate.records.columns.rebateAmount') },
  { key: 'fundingSplit', label: t('subsiteAdmin.affiliate.records.columns.fundingSplit') },
  { key: 'status', label: t('subsiteAdmin.affiliate.records.columns.status') },
  { key: 'created_at', label: t('subsiteAdmin.affiliate.records.columns.createdAt') },
])

const recordActionOptions = computed<Array<{ value: SubsiteAffiliateRecordAction | ''; label: string }>>(() => [
  { value: '', label: t('subsiteAdmin.affiliate.records.actions.all') },
  { value: 'accrue', label: t('subsiteAdmin.affiliate.records.actions.accrue') },
  { value: 'refund_reversal', label: t('subsiteAdmin.affiliate.records.actions.refund_reversal') },
])

const recordSourceOptions = computed<Array<{ value: SubsiteAffiliateRecordSourceType | ''; label: string }>>(() => [
  { value: '', label: t('subsiteAdmin.affiliate.records.sources.all') },
  { value: 'payment_order', label: t('subsiteAdmin.affiliate.records.sources.payment_order') },
  { value: 'redeem_code', label: t('subsiteAdmin.affiliate.records.sources.redeem_code') },
  { value: 'sub_user_transfer', label: t('subsiteAdmin.affiliate.records.sources.sub_user_transfer') },
  { value: 'adjustment', label: t('subsiteAdmin.affiliate.records.sources.adjustment') },
])

const recordStatusOptions = computed<Array<{ value: SubsiteAffiliateRecordStatus | ''; label: string }>>(() => [
  { value: '', label: t('subsiteAdmin.affiliate.records.statuses.all') },
  { value: 'available', label: t('subsiteAdmin.affiliate.records.statuses.available') },
  { value: 'frozen', label: t('subsiteAdmin.affiliate.records.statuses.frozen') },
  { value: 'reversed', label: t('subsiteAdmin.affiliate.records.statuses.reversed') },
])

const hasActiveRecordsFilter = computed(() =>
  Boolean(
    recordsQuery.action ||
    recordsQuery.source_type ||
    recordsQuery.status ||
    recordsQuery.search.trim() ||
    recordsQuery.start_at ||
    recordsQuery.end_at,
  ),
)

function userTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

function subsiteRecordStatusColor(status: SubsiteAffiliateRecordStatus): UiBadgeColor {
  if (status === 'available') return 'success'
  if (status === 'frozen') return 'warning'
  return 'error'
}

function formatSignedRebateUsd(value: number | null | undefined, action: SubsiteAffiliateRecordAction): string {
  const num = Number(value || 0)
  const abs = formatSubsiteUsd(Math.abs(num))
  if (action === 'accrue' && num >= 0) return `+${abs}`
  return `-${abs}`
}

function formatSignedNeutralUsd(value: number | null | undefined): string {
  const num = Number(value || 0)
  if (num < 0) return `-${formatSubsiteUsd(Math.abs(num))}`
  return formatSubsiteUsd(num)
}

function switchBottomTab(tab: BottomTab) {
  activeBottomTab.value = tab
  if (tab === 'records' && !recordsLoaded.value && !recordsLoading.value) {
    void loadAffiliateRecords()
  }
}

function effectiveUserRate(row: SubsiteAffiliateUserRate): number {
  if (row.rate_percent !== null && row.rate_percent !== undefined) {
    return Number(row.rate_percent)
  }
  return effectiveDefaultPercent.value
}

async function loadConfig() {
  configLoading.value = true
  try {
    const res = await subsiteAdminAPI.getAffiliateConfig()
    config.value = res
    configForm.enabled = Boolean(res.enabled)
    configForm.rateInput = res.rate_percent === null || res.rate_percent === undefined ? '' : String(res.rate_percent)
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    configLoading.value = false
  }
}

async function loadUserRates() {
  usersLoading.value = true
  try {
    const res = await subsiteAdminAPI.listAffiliateUserRates({
      page: query.page,
      page_size: query.page_size,
      search: query.search.trim() || undefined,
      configured_only: query.configured_only || undefined,
    })
    userRates.value = res.items ?? []
    usersTotal.value = res.total ?? 0
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    usersLoading.value = false
  }
}

async function loadAffiliateRecords() {
  if (typeof subsiteAdminAPI.listAffiliateRecords !== 'function') {
    recordsLoaded.value = true
    return
  }
  const seq = ++recordsLoadSeq
  const queryKey = buildSubsiteRecordsQueryKey()
  recordsLoading.value = true
  recordsError.value = false
  try {
    const res = await subsiteAdminAPI.listAffiliateRecords({
      page: recordsQuery.page,
      page_size: recordsQuery.page_size,
      action: recordsQuery.action || undefined,
      source_type: recordsQuery.source_type || undefined,
      status: recordsQuery.status || undefined,
      search: recordsQuery.search.trim() || undefined,
      start_at: recordsQuery.start_at || undefined,
      end_at: recordsQuery.end_at || undefined,
      timezone: recordsQuery.start_at || recordsQuery.end_at ? userTimezone() : undefined,
    })
    if (seq !== recordsLoadSeq) return
    const items = res.items ?? []
    const total = res.total ?? 0
    const effectivePageSize = res.page_size > 0 ? res.page_size : recordsQuery.page_size
    const maxPage = total > 0 ? Math.max(1, res.pages > 0 ? res.pages : Math.ceil(total / effectivePageSize)) : 1
    if (total > 0 && recordsQuery.page > maxPage && items.length === 0) {
      recordsQuery.page = maxPage
      void loadAffiliateRecords()
      return
    }
    affiliateRecords.value = items
    recordsTotal.value = total
    recordsSummary.value = res.summary ?? null
    recordsLoaded.value = true
    recordsError.value = false
    lastLoadedRecordsQueryKey = queryKey
  } catch (error) {
    if (seq !== recordsLoadSeq) return
    const isQueryChange = lastLoadedRecordsQueryKey !== '' && queryKey !== lastLoadedRecordsQueryKey
    if (isQueryChange) {
      affiliateRecords.value = []
      recordsTotal.value = 0
      recordsSummary.value = null
      lastLoadedRecordsQueryKey = ''
    }
    recordsError.value = true
    appStore.showError(extractSubsiteErrorMessage(error, t('subsiteAdmin.affiliate.records.loadFailed'), t))
  } finally {
    if (seq === recordsLoadSeq) {
      recordsLoading.value = false
    }
  }
}

function handleRecordsFilterChange() {
  recordsQuery.page = 1
  void loadAffiliateRecords()
}

function handleRecordsSearchInput() {
  if (recordsSearchTimer) clearTimeout(recordsSearchTimer)
  recordsSearchTimer = setTimeout(() => {
    recordsQuery.page = 1
    void loadAffiliateRecords()
  }, 250)
}

function clearRecordsDateRange() {
  recordsQuery.start_at = ''
  recordsQuery.end_at = ''
  recordsQuery.page = 1
  void loadAffiliateRecords()
}

function resetRecordsFilters() {
  if (recordsSearchTimer) {
    clearTimeout(recordsSearchTimer)
    recordsSearchTimer = null
  }
  recordsQuery.action = ''
  recordsQuery.source_type = ''
  recordsQuery.status = ''
  recordsQuery.search = ''
  recordsQuery.start_at = ''
  recordsQuery.end_at = ''
  recordsQuery.page = 1
  void loadAffiliateRecords()
}

function handleRecordsPageChange(page: number) {
  recordsQuery.page = page
  void loadAffiliateRecords()
}

function handleRecordsPageSizeChange(pageSize: number) {
  recordsQuery.page_size = pageSize
  recordsQuery.page = 1
  void loadAffiliateRecords()
}

async function refresh() {
  await Promise.all([loadConfig(), loadUserRates(), loadAffiliateRecords()])
  loaded.value = true
}

async function ensureLoaded() {
  if (!loaded.value) {
    await refresh()
  }
}

async function handleSaveConfig() {
  if (props.readOnly) return
  const trimmed = String(configForm.rateInput ?? '').trim()
  let parsedRate: number | null = null
  let clearRatePercent = false

  if (trimmed === '') {
    clearRatePercent = true
  } else {
    const num = Number(trimmed)
    if (!Number.isFinite(num) || num < 0 || num > 100) {
      appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
      return
    }
    parsedRate = num
  }

  savingConfig.value = true
  try {
    const updated = await subsiteAdminAPI.updateAffiliateConfig({
      enabled: configForm.enabled,
      ...(clearRatePercent ? { clear_rate_percent: true } : { rate_percent: parsedRate }),
    })
    config.value = updated
    configForm.enabled = Boolean(updated.enabled)
    configForm.rateInput = updated.rate_percent === null || updated.rate_percent === undefined ? '' : String(updated.rate_percent)
    appStore.showSuccess(t('subsiteAdmin.affiliate.saveSuccess'))
    void appStore.fetchPublicSettings?.(true)
    emit('updated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingConfig.value = false
  }
}

async function handleResetToDefault() {
  configForm.rateInput = ''
  await handleSaveConfig()
}

function handleFilterChange() {
  query.page = 1
  void loadUserRates()
}

function handleSearchInput() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    query.page = 1
    void loadUserRates()
  }, 250)
}

function handlePageChange(page: number) {
  query.page = page
  void loadUserRates()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadUserRates()
}

function openUserRateDialog(row: SubsiteAffiliateUserRate) {
  editingUser.value = row
  editingRateInput.value = row.rate_percent === null || row.rate_percent === undefined ? '' : String(row.rate_percent)
}

async function handleSaveUserRate() {
  if (!editingUser.value || props.readOnly) return
  const targetUser = editingUser.value
  const trimmed = String(editingRateInput.value ?? '').trim()
  if (trimmed === '') {
    savingUserRate.value = true
    try {
      await subsiteAdminAPI.deleteUserAffiliateRate(targetUser.user_id)
      editingUser.value = null
      appStore.showSuccess(t('subsiteAdmin.affiliate.clearedSuccess'))
      await loadUserRates()
    } catch (error) {
      if (isStepUpCancelled(error)) return
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    } finally {
      savingUserRate.value = false
    }
    return
  }

  const rateNum = Number(trimmed)
  if (!Number.isFinite(rateNum) || rateNum < 0 || rateNum > 100) {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }

  savingUserRate.value = true
  try {
    await subsiteAdminAPI.setUserAffiliateRate(targetUser.user_id, rateNum)
    editingUser.value = null
    appStore.showSuccess(t('subsiteAdmin.affiliate.savedSuccess'))
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserRate.value = false
  }
}

async function confirmClearUserRate() {
  if (!pendingClearRow.value || props.readOnly) return
  const target = pendingClearRow.value
  pendingClearRow.value = null
  try {
    await subsiteAdminAPI.deleteUserAffiliateRate(target.user_id)
    appStore.showSuccess(t('subsiteAdmin.affiliate.clearedSuccess'))
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value, t('subsiteAdmin.copy.copied'))
}

function openBatchRateDialog() {
  if (userSelection.selectedCount.value === 0 || props.readOnly) return
  batchRateInput.value = ''
  batchRateDialogOpen.value = true
}

async function handleBatchSetRate() {
  if (props.readOnly || userSelection.selectedCount.value === 0) return
  const raw = String(batchRateInput.value ?? '').trim()
  if (raw === '') {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }
  const rateNum = Number(raw)
  if (!Number.isFinite(rateNum) || rateNum < 0 || rateNum > 100) {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }
  batchRunning.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAffiliateUserRates({
      user_ids: userSelection.selectedIds.value,
      action: 'set',
      rate_percent: rateNum,
    })
    batchRateDialogOpen.value = false
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) {
      userSelection.removeMany(res.success_ids)
    }
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

async function confirmBatchClearRates() {
  batchClearConfirmOpen.value = false
  if (props.readOnly || userSelection.selectedCount.value === 0) return
  batchRunning.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAffiliateUserRates({
      user_ids: userSelection.selectedIds.value,
      action: 'clear',
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) {
      userSelection.removeMany(res.success_ids)
    }
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

onUnmounted(() => {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
  if (recordsSearchTimer) {
    clearTimeout(recordsSearchTimer)
    recordsSearchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
})
</script>

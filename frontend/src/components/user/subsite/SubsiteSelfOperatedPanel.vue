<template>
  <div class="space-y-5" data-testid="subsite-panel-self-operated">
    <!-- Segmented Switcher -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap gap-2">
        <UButton
          size="sm"
          :color="activeSubtab === 'groups' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'groups' ? 'solid' : 'outline'"
          icon="i-lucide-layers"
          :label="t('subsiteAdmin.selfOperated.subtabs.groups')"
          data-testid="self-operated-subtab-groups"
          @click="switchSubtab('groups')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'accounts' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'accounts' ? 'solid' : 'outline'"
          icon="i-lucide-server"
          :label="t('subsiteAdmin.selfOperated.subtabs.accounts')"
          data-testid="self-operated-subtab-accounts"
          @click="switchSubtab('accounts')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'channels' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'channels' ? 'solid' : 'outline'"
          icon="i-lucide-sliders-horizontal"
          :label="t('subsiteAdmin.selfOperated.subtabs.channels')"
          data-testid="self-operated-subtab-channels"
          @click="switchSubtab('channels')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'monitor' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'monitor' ? 'solid' : 'outline'"
          icon="i-lucide-activity"
          :label="t('subsiteAdmin.selfOperated.subtabs.monitor')"
          data-testid="self-operated-subtab-monitor"
          @click="switchSubtab('monitor')"
        />
      </div>
    </div>

    <!-- ==================== SUBTAB A: SELF-OPERATED GROUPS ==================== -->
    <div v-if="activeSubtab === 'groups'" class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div>
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.title') }}
            </h2>
            <p class="mt-1 text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.description') }}
            </p>
          </div>
          <UButton
            color="primary"
            icon="i-lucide-plus"
            class="w-full shrink-0 justify-center sm:w-auto"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.groups.createButton')"
            data-testid="open-create-self-operated-group-btn"
            @click="openCreateGroupDialog"
          />
        </div>

        <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
          <SearchInput
            v-model="groupsQuery.search"
            class="min-w-0 flex-1"
            :placeholder="t('subsiteAdmin.selfOperated.groups.searchPlaceholder')"
            data-testid="self-operated-groups-search"
            @update:model-value="handleGroupsSearch"
          />
          <div class="grid grid-cols-2 gap-2 sm:contents">
            <div class="w-full sm:w-44">
              <Select
                v-model="groupsQuery.platform"
                :options="platformFilterOptions"
                :searchable="false"
                @update:model-value="handleGroupsFilter"
              />
            </div>
            <div class="w-full sm:w-40">
              <Select
                v-model="groupsQuery.status"
                :options="statusFilterOptions"
                :searchable="false"
                @update:model-value="handleGroupsFilter"
              />
            </div>
          </div>
        </div>
      </div>

      <div class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          v-if="!readOnly"
          :count="groupSelection.selectedCount.value"
          @clear="groupSelection.clear"
        >
          <UButton
            size="xs"
            color="success"
            variant="subtle"
            icon="i-lucide-check-circle-2"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.enable')"
            data-testid="self-operated-groups-batch-enable"
            @click="requestGroupBatch('enable')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="subtle"
            icon="i-lucide-pause-circle"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.disable')"
            data-testid="self-operated-groups-batch-disable"
            @click="requestGroupBatch('disable')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-lucide-arrow-left-right"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only')"
            data-testid="self-operated-groups-batch-bonus"
            @click="requestGroupBatch('funding_mode', 'bonus_only')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="outline"
            icon="i-lucide-arrow-left-right"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only')"
            data-testid="self-operated-groups-batch-balance"
            @click="requestGroupBatch('funding_mode', 'balance_only')"
          />
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-lucide-trash-2"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.delete')"
            data-testid="self-operated-groups-batch-delete"
            @click="requestGroupBatch('delete')"
          />
        </SubsiteBatchBar>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="groupColumns"
          :data="groups"
          :loading="groupsLoading"
          :selectable="!readOnly"
          :selected-keys="groupSelection.selectedIds.value"
          row-key="id"
          @update:selected-keys="(keys) => groupSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1.5 font-medium text-highlighted">
                <span>{{ row.name }}</span>
                <button
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.name')"
                  :data-testid="`copy-self-operated-group-name-${row.id}`"
                  @click.stop="copyValue(row.name)"
                >
                  <Icon name="copy" size="xs" />
                </button>
                <button
                  type="button"
                  class="rounded bg-elevated px-1.5 py-0.5 text-[11px] font-normal tabular-nums text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.id')"
                  :data-testid="`copy-self-operated-group-id-${row.id}`"
                  @click.stop="copyValue(String(row.id))"
                >
                  #{{ row.id }}
                </button>
                <UBadge v-if="row.is_exclusive" color="warning" variant="subtle" size="xs">
                  {{ t('availableChannels.exclusive') }}
                </UBadge>
              </div>
              <p v-if="row.description" class="mt-0.5 text-xs text-muted">{{ row.description }}</p>
            </div>
          </template>

          <template #cell-platform="{ row }">
            <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
          </template>

          <template #cell-funding_mode="{ row }">
            <div class="flex items-center gap-1.5">
              <UBadge
                :color="row.self_operated_funding_mode === 'bonus_only' ? 'success' : 'primary'"
                variant="subtle"
                size="sm"
                :data-testid="`self-operated-group-mode-${row.id}`"
              >
                {{ fundingModeLabel(row.self_operated_funding_mode) }}
              </UBadge>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-left-right"
                square
                :disabled="readOnly"
                :title="t('subsiteAdmin.selfOperated.groups.switchModeConfirmTitle')"
                :data-testid="`switch-self-operated-group-mode-${row.id}`"
                @click="requestSwitchFundingMode(row)"
              />
            </div>
          </template>

          <template #cell-rate_multiplier="{ row }">
            <span class="font-medium tabular-nums text-highlighted">
              {{ formatSubsiteRate(row.rate_multiplier) }}
            </span>
          </template>

          <template #cell-accounts="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-xs tabular-nums text-muted">
                {{ t('subsiteAdmin.selfOperated.groups.boundCountLabel', {
                  active: row.active_account_count ?? 0,
                  total: row.account_count ?? 0,
                }) }}
              </span>
              <UBadge
                v-if="row.status === 'active' && (row.active_account_count ?? 0) === 0"
                color="warning"
                variant="subtle"
                size="xs"
                :data-testid="`self-operated-group-zero-accounts-${row.id}`"
              >
                {{ t('subsiteAdmin.selfOperated.groups.zeroActiveAccountsBadge') }}
              </UBadge>
            </div>
          </template>

          <template #cell-status="{ row }">
            <div class="flex items-center gap-2">
              <USwitch
                :model-value="row.status === 'active'"
                size="sm"
                :disabled="readOnly"
                :data-testid="`toggle-self-operated-group-status-${row.id}`"
                @update:model-value="(val: boolean) => handleToggleGroupStatus(row, val)"
              />
              <span class="text-xs text-muted">
                {{ row.status === 'active' ? t('subsiteAdmin.selfOperated.groups.statusActive') : t('subsiteAdmin.selfOperated.groups.statusDisabled') }}
              </span>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                size="xs"
                color="primary"
                variant="subtle"
                icon="i-lucide-link"
                :disabled="readOnly"
                :label="t('subsiteAdmin.selfOperated.groups.bindAccountsButton')"
                :data-testid="`bind-self-operated-group-accounts-${row.id}`"
                @click="openBindAccountsDialog(row)"
              />
              <AdminRowAction
                :label="t('subsiteAdmin.selfOperated.groups.duplicate')"
                icon="copy"
                tone="neutral"
                :disabled="readOnly || duplicatingGroupIds.has(row.id)"
                :data-testid="`duplicate-self-operated-group-${row.id}`"
                @click="handleDuplicateGroup(row)"
              />
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                tone="primary"
                :disabled="readOnly"
                :data-testid="`edit-self-operated-group-${row.id}`"
                @click="openEditGroupDialog(row)"
              />
              <AdminRowAction
                :label="t('common.delete')"
                icon="trash"
                tone="danger"
                :disabled="readOnly"
                :data-testid="`delete-self-operated-group-${row.id}`"
                @click="pendingDeleteGroup = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-lucide-layers" :title="t('subsiteAdmin.selfOperated.groups.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="groupsTotal > 0"
        :page="groupsQuery.page"
        :total="groupsTotal"
        :page-size="groupsQuery.page_size"
        @update:page="handleGroupsPageChange"
        @update:pageSize="handleGroupsPageSizeChange"
      />
    </div>

    <!-- ==================== SUBTAB B: SELF-OPERATED UPSTREAM ACCOUNTS ==================== -->
    <div v-else-if="activeSubtab === 'accounts'" class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div>
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.selfOperated.accounts.title') }}
            </h2>
            <p class="mt-1 text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.description') }}
            </p>
          </div>
          <UButton
            color="primary"
            icon="i-lucide-plus"
            class="w-full shrink-0 justify-center sm:w-auto"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.accounts.createButton')"
            data-testid="open-create-self-operated-account-btn"
            @click="openCreateAccountDialog"
          />
        </div>

        <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
          <SearchInput
            v-model="accountsQuery.search"
            class="min-w-0 flex-1"
            :placeholder="t('subsiteAdmin.selfOperated.accounts.searchPlaceholder')"
            data-testid="self-operated-accounts-search"
            @update:model-value="handleAccountsSearch"
          />
          <div class="grid grid-cols-2 gap-2 sm:contents">
            <div class="w-full sm:w-40">
              <Select
                v-model="accountsQuery.platform"
                :options="platformFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
            <div class="w-full sm:w-40">
              <Select
                v-model="accountsQuery.type"
                :options="accountTypeFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
            <div class="col-span-2 w-full sm:col-span-1 sm:w-36">
              <Select
                v-model="accountsQuery.status"
                :options="statusFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
          </div>
        </div>
      </div>

      <div class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          v-if="!readOnly"
          :count="accountSelection.selectedCount.value"
          @clear="accountSelection.clear"
        >
          <UButton
            size="xs"
            color="success"
            variant="subtle"
            icon="i-lucide-check-circle-2"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.enable')"
            data-testid="self-operated-accounts-batch-enable"
            @click="requestAccountBatch('enable')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="subtle"
            icon="i-lucide-pause-circle"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.disable')"
            data-testid="self-operated-accounts-batch-disable"
            @click="requestAccountBatch('disable')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-lucide-play"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.enableSchedule')"
            data-testid="self-operated-accounts-batch-sched-on"
            @click="requestAccountBatch('set_schedulable', true)"
          />
          <UButton
            size="xs"
            color="warning"
            variant="subtle"
            icon="i-lucide-pause"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.disableSchedule')"
            data-testid="self-operated-accounts-batch-sched-off"
            @click="requestAccountBatch('set_schedulable', false)"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-eraser"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.clearError')"
            data-testid="self-operated-accounts-batch-clear-error"
            @click="requestAccountBatch('clear_error')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-lucide-play"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.accounts.batchTest')"
            data-testid="self-operated-accounts-batch-test"
            @click="openBatchTestModal"
          />
          <UButton
            size="xs"
            color="primary"
            variant="outline"
            icon="i-lucide-sliders-horizontal"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.accounts.batchEditButton')"
            data-testid="self-operated-accounts-batch-edit"
            @click="openBatchEditAccountsDialog"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-activity"
            :loading="batchProbingBilling"
            :label="t('subsiteAdmin.selfOperated.accounts.batchProbeBilling')"
            data-testid="self-operated-accounts-batch-probe"
            @click="handleBatchProbeUpstreamBilling"
          />
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-lucide-trash-2"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.delete')"
            data-testid="self-operated-accounts-batch-delete"
            @click="requestAccountBatch('delete')"
          />
        </SubsiteBatchBar>

        <div
          v-if="lastCreatedAccount && !readOnly"
          class="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5"
          data-testid="self-operated-account-post-create-banner"
        >
          <div class="flex min-w-0 items-center gap-2 text-xs text-highlighted">
            <UIcon name="i-lucide-check-circle-2" class="size-4 shrink-0 text-primary" />
            <span class="truncate">
              {{ t('subsiteAdmin.selfOperated.accounts.postCreateQuickActions', { name: lastCreatedAccount.name }) }}
            </span>
          </div>
          <div class="flex flex-wrap items-center gap-1.5">
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              icon="i-lucide-play"
              :label="t('subsiteAdmin.selfOperated.accounts.testConnection')"
              data-testid="post-create-test-connection-btn"
              @click="openTestAccount(lastCreatedAccount)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-cpu"
              :label="t('subsiteAdmin.selfOperated.accounts.viewModels')"
              data-testid="post-create-view-models-btn"
              @click="modelsAccount = lastCreatedAccount"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-x"
              square
              :aria-label="t('common.close')"
              @click="lastCreatedAccount = null"
            />
          </div>
        </div>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="accountColumns"
          :data="accounts"
          :loading="accountsLoading"
          :selectable="!readOnly"
          :selected-keys="accountSelection.selectedIds.value"
          :sticky-actions-column="false"
          row-key="id"
          @update:selected-keys="(keys) => accountSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0 max-w-[185px] whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1 font-medium text-highlighted wrap-anywhere">
                <span>{{ row.name }}</span>
                <button
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.name')"
                  :data-testid="`copy-self-operated-account-name-${row.id}`"
                  @click.stop="copyValue(row.name)"
                >
                  <Icon name="copy" size="xs" />
                </button>
                <button
                  type="button"
                  class="rounded bg-elevated px-1.5 py-0.5 text-[11px] font-normal tabular-nums text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.id')"
                  :data-testid="`copy-self-operated-account-id-${row.id}`"
                  @click.stop="copyValue(String(row.id))"
                >
                  #{{ row.id }}
                </button>
              </div>
              <div
                v-if="safeAccountBaseUrl(row)"
                class="mt-0.5 flex items-center gap-1 text-xs text-muted"
              >
                <span class="max-w-[140px] truncate font-mono">{{ safeAccountBaseUrl(row) }}</span>
                <button
                  type="button"
                  class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.selfOperated.accounts.copyBaseUrl')"
                  :data-testid="`copy-self-operated-account-url-${row.id}`"
                  @click.stop="copyValue(safeAccountBaseUrl(row), t('subsiteAdmin.selfOperated.accounts.baseUrlCopied'))"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
              <p v-if="row.notes" class="mt-0.5 line-clamp-2 text-xs text-muted">{{ row.notes }}</p>
              <p v-if="row.error_message" class="mt-0.5 text-xs text-error">{{ row.error_message }}</p>
            </div>
          </template>

          <template #cell-platform_type="{ row }">
            <div class="flex flex-col items-start gap-1">
              <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
              <UBadge color="neutral" variant="outline" size="xs">
                {{ accountTypeLabel(row.type) }}
              </UBadge>
            </div>
          </template>

          <template #cell-concurrency="{ row }">
            <div class="flex flex-col items-start gap-1">
              <AccountCapacityCell :account="toVisualAccount(row)" />
              <UBadge
                color="neutral"
                variant="subtle"
                size="xs"
                class="tabular-nums"
                :data-testid="`self-operated-account-priority-${row.id}`"
              >
                P{{ row.priority ?? 0 }}
              </UBadge>
            </div>
          </template>

          <template #cell-rate_multiplier="{ row }">
            <div class="inline-flex items-center gap-1 font-medium tabular-nums text-highlighted">
              <span>{{ formatMultiplier(row.rate_multiplier ?? 1) }}x</span>
              <span
                v-if="Boolean(row.extra?.upstream_billing_rate_sync_enabled)"
                :title="t('subsiteAdmin.selfOperated.accounts.rateSyncEnabledHint')"
                class="inline-flex text-primary-500"
                :data-testid="`self-operated-account-rate-sync-${row.id}`"
              >
                <Icon name="link" size="xs" />
              </span>
            </div>
          </template>

          <template #cell-upstream_billing="{ row }">
            <div class="max-w-[165px] space-y-1">
              <UpstreamBillingRateCell
                :account="toBillingCellAccount(row)"
                :now="upstreamBillingNow"
                :probing="probingUpstreamBilling.has(row.id)"
                :read-only="readOnly"
                @probe="handleProbeUpstreamBilling(row)"
              />
              <div
                v-if="row.extra?.upstream_billing_probe?.rate_sync_rejected_reason"
                class="mt-1 flex flex-col items-start gap-0.5"
                :data-testid="`self-operated-account-rate-anomaly-${row.id}`"
              >
                <UBadge
                  color="warning"
                  variant="subtle"
                  size="xs"
                  :title="rateAnomalyTooltip(row)"
                >
                  {{ t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyBadge') }}
                  ({{ formatMultiplier(row.extra.upstream_billing_probe.rate_sync_rejected_value ?? 0) }}x)
                </UBadge>
                <UButton
                  v-if="!readOnly && resolveAnomalyCandidateRate(row.extra?.upstream_billing_probe) !== null"
                  size="xs"
                  color="warning"
                  variant="link"
                  class="p-0 text-xs"
                  :label="t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyOverrideButton')"
                  :data-testid="`self-operated-account-rate-override-${row.id}`"
                  @click="openAnomalyOverrideDialog(row)"
                />
              </div>
            </div>
          </template>

          <template #header-upstream_balance="{ column }">
            <div class="flex w-36 items-center justify-end gap-1">
              <span>{{ column.label }}</span>
            </div>
          </template>

          <template #cell-upstream_balance="{ row }">
            <div class="flex flex-col items-end gap-1">
              <UpstreamBalanceCell
                :account="toBillingCellAccount(row)"
                :now="upstreamBillingNow"
                :probing="probingUpstreamBilling.has(row.id)"
                :read-only="readOnly"
                @probe="handleProbeUpstreamBilling(row)"
              />
              <UBadge
                v-if="row.extra?.upstream_balance_alert_state?.alerting"
                color="warning"
                variant="subtle"
                size="xs"
                icon="i-lucide-triangle-alert"
                :title="balanceAlertTooltip(row)"
                :data-testid="`self-operated-account-balance-alerting-${row.id}`"
              >
                {{ t('subsiteAdmin.selfOperated.accounts.balanceAlert.tableAlertingBadge') }}
              </UBadge>
              <UBadge
                v-else-if="row.extra?.upstream_balance_alert?.enabled && row.extra?.upstream_balance_alert?.threshold != null"
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-lucide-bell"
                class="tabular-nums"
                :title="balanceAlertArmedTooltip(row)"
                :data-testid="`self-operated-account-balance-alert-badge-${row.id}`"
              >
                &lt; {{ formatBalanceAlertAmount(row.extra.upstream_balance_alert.threshold, resolveBalanceAlertUnit(row)) }}
              </UBadge>
            </div>
          </template>

          <template #cell-groups="{ row }">
            <div class="max-w-[130px]">
              <AccountGroupsCell
                :groups="resolveAccountGroups(row)"
                :max-display="1"
              />
            </div>
          </template>

          <template #cell-status="{ row }">
            <div class="flex flex-col items-start gap-1.5">
              <div class="flex items-center gap-1.5">
                <USwitch
                  :model-value="row.status === 'active'"
                  size="xs"
                  :disabled="readOnly"
                  :data-testid="`toggle-self-operated-account-status-${row.id}`"
                  @update:model-value="(val: boolean) => handleToggleAccountStatus(row, val)"
                />
                <AccountStatusIndicator :account="toVisualAccount(row)" />
              </div>
              <div class="flex items-center gap-1.5">
                <USwitch
                  :model-value="Boolean(row.schedulable)"
                  size="xs"
                  :disabled="readOnly"
                  :data-testid="`toggle-self-operated-account-schedulable-${row.id}`"
                  @update:model-value="(val: boolean) => handleToggleAccountSchedulable(row, val)"
                />
                <span class="whitespace-nowrap text-[11px] text-muted">
                  {{ row.schedulable ? t('subsiteAdmin.selfOperated.accounts.schedulableOn') : t('subsiteAdmin.selfOperated.accounts.schedulableOff') }}
                </span>
              </div>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-0.5">
              <AdminRowAction
                :label="t('subsiteAdmin.selfOperated.accounts.testConnection')"
                icon="play"
                tone="primary"
                :disabled="readOnly"
                :data-testid="`test-self-operated-account-${row.id}`"
                @click="openTestAccount(row)"
              />
              <AdminRowAction
                :label="t('subsiteAdmin.selfOperated.accounts.viewModels')"
                icon="cpu"
                tone="neutral"
                :data-testid="`models-self-operated-account-${row.id}`"
                @click="modelsAccount = row"
              />
              <AdminRowAction
                :label="t('subsiteAdmin.selfOperated.accounts.duplicate')"
                icon="copy"
                tone="neutral"
                :disabled="readOnly || duplicatingAccountIds.has(row.id)"
                :data-testid="`duplicate-self-operated-account-${row.id}`"
                @click="handleDuplicateAccount(row)"
              />
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                tone="primary"
                :disabled="readOnly"
                :data-testid="`edit-self-operated-account-${row.id}`"
                @click="openEditAccountDialog(row)"
              />
              <AdminRowAction
                :label="t('common.delete')"
                icon="trash"
                tone="danger"
                :disabled="readOnly"
                :data-testid="`delete-self-operated-account-${row.id}`"
                @click="pendingDeleteAccount = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-lucide-server" :title="t('subsiteAdmin.selfOperated.accounts.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="accountsTotal > 0"
        :page="accountsQuery.page"
        :total="accountsTotal"
        :page-size="accountsQuery.page_size"
        @update:page="handleAccountsPageChange"
        @update:pageSize="handleAccountsPageSizeChange"
      />
    </div>

    <!-- ==================== SUBTAB C: SELF-OPERATED CHANNEL PRICING ==================== -->
    <div v-else-if="activeSubtab === 'channels'" class="surface-card overflow-hidden p-4 sm:p-5">
      <div class="mb-4">
        <h2 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.selfOperated.channels.title') }}
        </h2>
        <p class="mt-1 text-xs leading-5 text-muted">
          {{ t('subsiteAdmin.selfOperated.channels.description') }}
        </p>
      </div>
      <ChannelManagementPanel
        ref="channelsPanelRef"
        :adapter="subsiteChannelsAdapter"
        :embedded="true"
        :read-only="readOnly"
      />
    </div>

    <!-- ==================== SUBTAB D: SELF-OPERATED CHANNEL MONITOR ==================== -->
    <div v-else-if="activeSubtab === 'monitor'" class="surface-card overflow-hidden p-4 sm:p-5">
      <div class="mb-4 flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div>
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('subsiteAdmin.selfOperated.monitor.title') }}
          </h2>
          <p class="mt-1 text-xs leading-5 text-muted">
            {{ t('subsiteAdmin.selfOperated.monitor.description') }}
          </p>
        </div>
        <div
          class="flex shrink-0 items-center justify-between gap-3 rounded-xl border border-default bg-elevated/50 px-3.5 py-2.5 sm:justify-start"
          data-testid="self-operated-monitor-customer-visible-card"
        >
          <div class="min-w-0">
            <div class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.monitor.customerVisibleLabel') }}
            </div>
            <p class="text-[11px] leading-4 text-muted">
              {{ t('subsiteAdmin.selfOperated.monitor.customerVisibleHint') }}
            </p>
          </div>
          <USwitch
            :model-value="showSelfOperatedMonitorToCustomers"
            :disabled="readOnly || savingMonitorCustomerVisibility"
            :aria-label="t('subsiteAdmin.selfOperated.monitor.customerVisibleLabel')"
            data-testid="self-operated-monitor-customer-visible-switch"
            @update:model-value="toggleMonitorCustomerVisibility"
          />
        </div>
      </div>
      <MonitorDashboardPanel
        ref="monitorPanelRef"
        scope="subsite"
        :show-throughput="true"
        :show-user-ranking="true"
        :show-error-details="true"
        :sync-route-query="false"
        :show-header="false"
        :embedded="true"
        :empty-no-groups-title="t('subsiteAdmin.selfOperated.monitor.emptyNoGroupsTitle')"
        :empty-no-groups-description="t('subsiteAdmin.selfOperated.monitor.emptyNoGroupsDescription')"
        :empty-no-groups-action-label="t('subsiteAdmin.selfOperated.monitor.emptyNoGroupsAction')"
        @empty-action="switchSubtab('groups')"
      />
    </div>

    <!-- ==================== DIALOG: CREATE / EDIT SELF-OPERATED GROUP ==================== -->
    <BaseDialog
      :show="groupDialogOpen"
      width="wide"
      :title="editingGroup ? t('subsiteAdmin.selfOperated.groups.editTitle') : t('subsiteAdmin.selfOperated.groups.createTitle')"
      @close="groupDialogOpen = false"
    >
      <form id="self-operated-group-form" class="space-y-4" @submit.prevent="handleSaveGroup">
        <UFormField :label="t('subsiteAdmin.selfOperated.groups.nameLabel')" required>
          <UInput
            v-model.trim="groupForm.name"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.selfOperated.groups.namePlaceholder')"
            data-testid="self-operated-group-name-input"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.platformLabel')" required>
            <Select
              v-model="groupForm.platform"
              :options="concretePlatformSelectOptions"
              :disabled="Boolean(editingGroup)"
              data-testid="self-operated-group-platform-select"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.rateLabel')" required>
            <UInput
              v-model.number="groupForm.rate_multiplier"
              type="number"
              min="0.01"
              step="any"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.groups.ratePlaceholder')"
              data-testid="self-operated-group-rate-input"
            />
          </UFormField>
        </div>

        <UFormField :label="t('subsiteAdmin.selfOperated.groups.fundingModeLabel')" required>
          <Select
            v-model="groupForm.self_operated_funding_mode"
            :options="fundingModeSelectOptions"
            :searchable="false"
            data-testid="self-operated-group-mode-select"
          />
          <p class="mt-1.5 text-xs text-muted">
            {{
              groupForm.self_operated_funding_mode === 'bonus_only'
                ? t('subsiteAdmin.selfOperated.groups.fundingModeHints.bonus_only')
                : t('subsiteAdmin.selfOperated.groups.fundingModeHints.balance_only')
            }}
          </p>
        </UFormField>

        <UFormField :label="t('subsiteAdmin.selfOperated.groups.descriptionLabel')">
          <UTextarea
            v-model.trim="groupForm.description"
            :rows="2"
            class="w-full"
            maxlength="300"
            :placeholder="t('subsiteAdmin.selfOperated.groups.descriptionPlaceholder')"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.dailyLimitLabel')">
            <UInput v-model="groupForm.daily_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.weeklyLimitLabel')">
            <UInput v-model="groupForm.weekly_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.monthlyLimitLabel')">
            <UInput v-model="groupForm.monthly_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
        </div>

        <SubsiteGroupMediaPricingSection
          v-model="groupForm.media_pricing"
          :platform="groupForm.platform"
        />

        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5">
          <div class="min-w-0 flex-1 space-y-0.5">
            <p class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.timePricingHintTitle') }}
            </p>
            <p class="text-xs text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.timePricingHintDesc') }}
            </p>
          </div>
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            icon="i-lucide-clock-3"
            :label="t('subsiteAdmin.selfOperated.groups.gotoChannelsButton')"
            data-testid="group-modal-goto-channels-btn"
            @click="goToChannelsFromGroupModal"
          />
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="groupDialogOpen = false" />
          <UButton
            type="submit"
            form="self-operated-group-form"
            color="primary"
            :loading="savingGroup"
            :label="t('common.save')"
            data-testid="self-operated-group-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- ==================== DIALOG: BIND ACCOUNTS TO GROUP ==================== -->
    <BaseDialog
      :show="Boolean(bindingGroup)"
      width="normal"
      :title="bindingGroup ? t('subsiteAdmin.selfOperated.groups.bindAccountsTitle', { name: bindingGroup.name }) : ''"
      @close="closeBindAccountsDialog"
    >
      <div v-if="bindingGroup" class="space-y-4">
        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :description="t('subsiteAdmin.selfOperated.groups.bindAccountsHint', { platform: bindingGroup.platform })"
        />
        <UAlert
          v-if="selectedLossRiskCount > 0"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          data-testid="bind-accounts-loss-summary"
          :description="t('subsiteAdmin.selfOperated.groups.bindLossSummaryWarning', {
            count: selectedLossRiskCount,
            rate: formatMultiplier(bindingGroup.rate_multiplier ?? 1),
          })"
        />
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-2">
            <UBadge
              color="primary"
              variant="subtle"
              size="sm"
              data-testid="bind-group-rate-badge"
            >
              {{ t('subsiteAdmin.selfOperated.groups.groupRateBadge', { rate: formatMultiplier(bindingGroup.rate_multiplier ?? 1) }) }}
            </UBadge>
            <span class="text-xs tabular-nums text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.bindSelectedCount', {
                count: selectedBindAccountIds.length,
                total: bindableAccounts.length,
              }) }}
            </span>
          </div>
          <div class="flex flex-wrap items-center gap-1.5">
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              :disabled="filteredBindableAccounts.length === 0"
              :label="t('subsiteAdmin.selfOperated.groups.bindSelectAll')"
              data-testid="bind-accounts-select-all"
              @click="selectAllFilteredBindAccounts"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              :disabled="selectedBindAccountIds.length === 0"
              :label="t('subsiteAdmin.selfOperated.groups.bindClearAll')"
              data-testid="bind-accounts-clear-all"
              @click="selectedBindAccountIds = []"
            />
          </div>
        </div>
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_9.5rem_9.5rem]">
          <SearchInput
            v-model="bindAccountSearch"
            :placeholder="t('subsiteAdmin.selfOperated.groups.bindSearchPlaceholder')"
            data-testid="bind-accounts-search"
          />
          <Select
            v-model="bindAccountMarginFilter"
            :options="bindAccountMarginFilterOptions"
            :searchable="false"
            data-testid="bind-accounts-margin-filter"
          />
          <Select
            v-model="bindAccountSort"
            :options="bindAccountSortOptions"
            :searchable="false"
            data-testid="bind-accounts-sort-select"
          />
        </div>
        <div v-if="bindingAccountsLoading" class="flex justify-center py-6">
          <LoadingSpinner />
        </div>
        <div v-else-if="filteredBindableAccounts.length === 0" class="py-6 text-center text-sm text-muted">
          {{ t('subsiteAdmin.selfOperated.groups.bindAccountsEmpty') }}
        </div>
        <div v-else class="max-h-72 space-y-2 overflow-y-auto pr-1">
          <label
            v-for="acc in filteredBindableAccounts"
            :key="acc.id"
            class="flex cursor-pointer flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 transition hover:border-primary/50"
            :class="isBindAccountLossRisk(acc) ? 'border-warning/60 bg-warning/5' : 'border-default'"
          >
            <div class="flex min-w-0 flex-1 items-center gap-2.5">
              <UCheckbox
                :model-value="selectedBindAccountIds.includes(acc.id)"
                :data-testid="`bind-account-checkbox-${acc.id}`"
                @update:model-value="(checked: boolean | 'indeterminate') => toggleBindAccountSelection(acc.id, Boolean(checked))"
              />
              <div class="min-w-0">
                <p class="truncate text-sm font-medium text-highlighted">{{ acc.name }}</p>
                <p class="text-xs text-muted">{{ accountTypeLabel(acc.type) }} · #{{ acc.id }}</p>
              </div>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge
                v-if="isBindAccountLossRisk(acc)"
                color="warning"
                variant="subtle"
                size="xs"
                :data-testid="`bind-account-loss-warning-${acc.id}`"
              >
                {{ t('subsiteAdmin.selfOperated.groups.bindLossRiskBadge') }}
              </UBadge>
              <UBadge
                :color="isBindAccountLossRisk(acc) ? 'warning' : 'neutral'"
                variant="outline"
                size="xs"
                :data-testid="`bind-account-rate-${acc.id}`"
              >
                {{ formatMultiplier(acc.rate_multiplier ?? 1) }}x
              </UBadge>
              <UBadge color="neutral" variant="subtle" size="xs">
                {{ t('subsiteAdmin.selfOperated.groups.priorityShort', { priority: acc.priority ?? 0 }) }}
              </UBadge>
              <UBadge :color="acc.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="xs">
                {{ acc.status === 'active' ? t('subsiteAdmin.selfOperated.accounts.statusActive') : t('subsiteAdmin.selfOperated.accounts.statusDisabled') }}
              </UBadge>
            </div>
          </label>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeBindAccountsDialog" />
          <UButton
            color="primary"
            :loading="savingBindings"
            :disabled="!bindingSelectionReady || savingBindings || readOnly"
            :label="t('common.save')"
            data-testid="self-operated-bind-accounts-save-btn"
            @click="handleSaveAccountBindings"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- ==================== DIALOG: CREATE / EDIT UPSTREAM ACCOUNT ==================== -->
    <BaseDialog
      :show="accountDialogOpen"
      width="normal"
      :title="editingAccount ? t('subsiteAdmin.selfOperated.accounts.editTitle') : t('subsiteAdmin.selfOperated.accounts.createTitle')"
      @close="accountDialogOpen = false"
    >
      <form id="self-operated-account-form" class="space-y-4" @submit.prevent="handleSaveAccount">
        <UFormField :label="t('subsiteAdmin.selfOperated.accounts.nameLabel')" required>
          <UInput
            v-model.trim="accountForm.name"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.selfOperated.accounts.namePlaceholder')"
            data-testid="self-operated-account-name-input"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.platformLabel')" required>
            <Select
              v-model="accountForm.platform"
              :options="concretePlatformSelectOptions"
              :disabled="Boolean(editingAccount)"
              data-testid="self-operated-account-platform-select"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.typeLabel')" required>
            <Select
              v-model="accountForm.type"
              :options="accountTypeSelectOptions"
              :searchable="false"
              data-testid="self-operated-account-type-select"
            />
          </UFormField>
        </div>

        <div class="space-y-3 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.credentialsTitle') }}
            </h4>
          </div>
          <p v-if="editingAccount" class="text-xs text-muted">
            {{ t('subsiteAdmin.selfOperated.accounts.credentialsKeepHint') }}
          </p>
          <p v-if="editingAccount" class="text-xs text-warning">
            {{ t('subsiteAdmin.selfOperated.accounts.credentialsOriginWipeHint') }}
          </p>

          <UFormField
            v-if="accountForm.type === 'apikey' || accountForm.type === 'upstream'"
            :label="t('subsiteAdmin.selfOperated.accounts.apiKeyLabel')"
            :required="!editingAccount && accountForm.type === 'apikey'"
          >
            <UInput
              v-model="accountForm.apiKey"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :placeholder="editingAccount ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.selfOperated.accounts.apiKeyPlaceholder')"
              data-testid="self-operated-account-apikey-input"
            />
          </UFormField>

          <UFormField
            v-else
            :label="t('subsiteAdmin.selfOperated.accounts.tokenLabel')"
            :required="!editingAccount"
          >
            <UInput
              v-model="accountForm.token"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :placeholder="editingAccount ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.selfOperated.accounts.tokenPlaceholder')"
              data-testid="self-operated-account-token-input"
            />
          </UFormField>

          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.baseUrlLabel')">
            <UInput
              v-model.trim="accountForm.baseUrl"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.accounts.baseUrlPlaceholder')"
              data-testid="self-operated-account-baseurl-input"
            />
          </UFormField>

          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.credentialsJsonLabel')">
            <UTextarea
              v-model.trim="accountForm.extraCredsJson"
              :rows="2"
              class="w-full font-mono text-xs"
              :placeholder="t('subsiteAdmin.selfOperated.accounts.credentialsJsonPlaceholder')"
            />
          </UFormField>
        </div>

        <div class="space-y-2 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.modelMappingTitle') }}
            </h4>
          </div>
          <p class="text-xs text-muted">
            {{ t('subsiteAdmin.selfOperated.accounts.modelMappingHint') }}
          </p>
          <ModelWhitelistSelector
            v-model="previewSyncedModels"
            :platform="accountForm.platform"
            :account-id="hasUnsavedSyncKey ? undefined : editingAccount?.id"
            :sync-credentials="effectiveAccountSyncCredentials"
            :sync-blocked-reason="editSyncBlockedReason"
            :sync-upstream-models-fn="subsiteAdminAPI.syncSelfOperatedAccountModels"
            :sync-upstream-preview-fn="subsiteAdminAPI.syncSelfOperatedAccountModelsPreview"
          />
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.concurrencyLabel')">
            <UInput v-model.number="accountForm.concurrency" type="number" min="1" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.priorityLabel')">
            <UInput v-model.number="accountForm.priority" type="number" step="1" class="w-full" />
          </UFormField>
          <UFormField
            :label="t('subsiteAdmin.selfOperated.accounts.rateLabel')"
            :hint="effectiveAccountRateSyncLocked ? t('subsiteAdmin.selfOperated.accounts.rateLockedBySyncHint') : undefined"
          >
            <UInput
              v-model.number="accountForm.rate_multiplier"
              type="number"
              min="0.01"
              step="any"
              class="w-full"
              :disabled="effectiveAccountRateSyncLocked"
              data-testid="self-operated-account-rate-input"
            />
          </UFormField>
        </div>

        <div
          v-if="accountForm.type === 'apikey'"
          class="space-y-2.5 rounded-xl border border-default bg-muted/30 px-3.5 py-3"
        >
          <UFormField
            :label="t('subsiteAdmin.selfOperated.accounts.probeEnabledLabel')"
            :description="t('subsiteAdmin.selfOperated.accounts.probeEnabledHint')"
            orientation="horizontal"
            :ui="{ root: 'items-center gap-4', description: 'text-xs', container: 'shrink-0' }"
          >
            <USwitch
              :model-value="accountForm.upstream_billing_probe_enabled"
              data-testid="self-operated-account-probe-enabled"
              @update:model-value="handleFormProbeToggle"
            />
          </UFormField>
          <UFormField
            :label="t('subsiteAdmin.selfOperated.accounts.rateSyncEnabledLabel')"
            :description="t('subsiteAdmin.selfOperated.accounts.rateSyncToggleHint')"
            orientation="horizontal"
            :ui="{ root: 'items-center gap-4', description: 'text-xs', container: 'shrink-0' }"
          >
            <USwitch
              :model-value="accountForm.upstream_billing_rate_sync_enabled"
              data-testid="self-operated-account-rate-sync-enabled"
              @update:model-value="handleFormRateSyncToggle"
            />
          </UFormField>
        </div>

        <UpstreamBalanceAlertCard
          v-if="accountForm.type === 'apikey'"
          v-model:config="accountForm.upstream_balance_alert"
          :state="editingAccountBalanceAlertState"
          :unit="editingAccountBalanceAlertUnit"
          :disabled="readOnly"
          i18n-prefix="subsiteAdmin.selfOperated.accounts.balanceAlert"
        />

        <UFormField :label="t('subsiteAdmin.selfOperated.accounts.notesLabel')">
          <UInput v-model.trim="accountForm.notes" class="w-full" maxlength="300" />
        </UFormField>

        <UFormField
          v-if="editingAccount"
          :label="t('subsiteAdmin.selfOperated.accounts.schedulableLabel')"
          class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-3.5 py-2.5"
        >
          <USwitch v-model="accountForm.schedulable" />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex flex-wrap items-center justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="accountDialogOpen = false" />
          <UButton
            v-if="!editingAccount"
            type="button"
            color="primary"
            variant="soft"
            icon="i-lucide-play"
            :loading="savingAccount"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.accounts.saveAndTestButton')"
            data-testid="self-operated-account-save-and-test-btn"
            @click="handleSaveAccount({ openTestAfterSave: true })"
          />
          <UButton
            type="submit"
            form="self-operated-account-form"
            color="primary"
            :loading="savingAccount"
            :label="t('common.save')"
            data-testid="self-operated-account-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- ==================== DIALOG: BATCH EDIT SELF-OPERATED ACCOUNTS ==================== -->
    <BaseDialog
      :show="batchEditDialogOpen"
      width="normal"
      :title="t('subsiteAdmin.selfOperated.accounts.batchEditTitle', { count: accountSelection.selectedCount.value })"
      @close="batchEditDialogOpen = false"
    >
      <form id="self-operated-accounts-batch-edit-form" class="space-y-4" @submit.prevent="handleSubmitBatchEditAccounts">
        <p class="text-xs text-muted">
          {{ t('subsiteAdmin.selfOperated.accounts.batchEditHint') }}
        </p>

        <div class="space-y-3">
          <div class="rounded-xl border border-default p-3">
            <div class="flex items-center justify-between gap-2">
              <UCheckbox
                v-model="batchEditForm.applyRateMultiplier"
                :label="t('subsiteAdmin.selfOperated.accounts.rateLabel')"
                data-testid="batch-edit-toggle-rate"
              />
              <UInput
                v-model.number="batchEditForm.rate_multiplier"
                type="number"
                min="0.01"
                step="any"
                class="w-36"
                :disabled="!batchEditForm.applyRateMultiplier"
                data-testid="batch-edit-rate-input"
              />
            </div>
          </div>

          <div class="rounded-xl border border-default p-3">
            <div class="flex items-center justify-between gap-2">
              <UCheckbox
                v-model="batchEditForm.applyConcurrency"
                :label="t('subsiteAdmin.selfOperated.accounts.concurrencyLabel')"
                data-testid="batch-edit-toggle-concurrency"
              />
              <UInput
                v-model.number="batchEditForm.concurrency"
                type="number"
                min="1"
                step="1"
                class="w-36"
                :disabled="!batchEditForm.applyConcurrency"
                data-testid="batch-edit-concurrency-input"
              />
            </div>
          </div>

          <div class="rounded-xl border border-default p-3">
            <div class="flex items-center justify-between gap-2">
              <UCheckbox
                v-model="batchEditForm.applyPriority"
                :label="t('subsiteAdmin.selfOperated.accounts.priorityLabel')"
                data-testid="batch-edit-toggle-priority"
              />
              <UInput
                v-model.number="batchEditForm.priority"
                type="number"
                step="1"
                class="w-36"
                :disabled="!batchEditForm.applyPriority"
                data-testid="batch-edit-priority-input"
              />
            </div>
          </div>

          <div class="rounded-xl border border-default p-3">
            <div class="flex items-center justify-between gap-2">
              <UCheckbox
                v-model="batchEditForm.applySchedulable"
                :label="t('subsiteAdmin.selfOperated.accounts.schedulableLabel')"
                data-testid="batch-edit-toggle-schedulable"
              />
              <div class="w-40">
                <Select
                  v-model="batchEditForm.schedulable"
                  :options="batchEditSchedulableOptions"
                  :searchable="false"
                  :disabled="!batchEditForm.applySchedulable"
                  data-testid="batch-edit-schedulable-select"
                />
              </div>
            </div>
          </div>

          <div class="space-y-2 rounded-xl border border-default p-3">
            <UCheckbox
              v-model="batchEditForm.applyGroupIds"
              :label="t('subsiteAdmin.selfOperated.accounts.batchEditGroupsLabel')"
              data-testid="batch-edit-toggle-groups"
            />
            <Select
              v-model="batchEditForm.group_ids"
              multiple
              :options="batchEditGroupOptions"
              :disabled="!batchEditForm.applyGroupIds"
              :placeholder="t('subsiteAdmin.selfOperated.accounts.batchEditGroupsPlaceholder')"
              data-testid="batch-edit-groups-select"
            />
            <p class="text-xs text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.batchEditGroupsHint') }}
            </p>
          </div>
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="batchEditDialogOpen = false" />
          <UButton
            type="submit"
            form="self-operated-accounts-batch-edit-form"
            color="primary"
            :loading="batchRunning"
            :disabled="readOnly || !hasAnyBatchEditFieldSelected"
            :label="t('common.save')"
            data-testid="batch-edit-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Confirmations -->
    <ConfirmDialog
      :show="Boolean(pendingModeSwitch)"
      :title="t('subsiteAdmin.selfOperated.groups.switchModeConfirmTitle')"
      :message="pendingModeSwitch ? t('subsiteAdmin.selfOperated.groups.switchModeConfirmMessage', {
        name: pendingModeSwitch.group.name,
        mode: fundingModeLabel(pendingModeSwitch.nextMode),
      }) : ''"
      :confirm-text="t('common.confirm')"
      :cancel-text="t('common.cancel')"
      @cancel="pendingModeSwitch = null"
      @confirm="confirmSwitchFundingMode"
    />

    <ConfirmDialog
      :show="Boolean(pendingDeleteGroup)"
      :title="t('common.delete')"
      :message="pendingDeleteGroup ? t('subsiteAdmin.selfOperated.groups.deleteConfirm', { name: pendingDeleteGroup.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteGroup = null"
      @confirm="confirmDeleteGroup"
    />

    <ConfirmDialog
      :show="Boolean(pendingDeleteAccount)"
      :title="t('common.delete')"
      :message="pendingDeleteAccount ? t('subsiteAdmin.selfOperated.accounts.deleteConfirm', { name: pendingDeleteAccount.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteAccount = null"
      @confirm="confirmDeleteAccount"
    />

    <ConfirmDialog
      :show="Boolean(pendingBatchConfirm)"
      :title="pendingBatchConfirm?.title ?? ''"
      :message="pendingBatchConfirm?.message ?? ''"
      :confirm-text="pendingBatchConfirm?.confirmText ?? t('common.confirm')"
      :cancel-text="t('common.cancel')"
      :danger="Boolean(pendingBatchConfirm?.danger)"
      @cancel="pendingBatchConfirm = null"
      @confirm="confirmBatchOperation"
    />

    <ConfirmDialog
      :show="Boolean(pendingAnomalyOverride)"
      :title="t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyConfirmTitle')"
      :message="pendingAnomalyOverride ? t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyConfirmMessage', {
        name: pendingAnomalyOverride.account.name,
        value: formatMultiplier(pendingAnomalyOverride.expectedRateMultiplier),
        reason: pendingAnomalyOverride.reason,
        current: formatMultiplier(pendingAnomalyOverride.currentRateMultiplier),
      }) : ''"
      :confirm-text="t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyOverrideButton')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingAnomalyOverride = null"
      @confirm="confirmAnomalyRateOverride"
    />

    <AccountTestModal
      :show="Boolean(testingAccount)"
      :account="testingAccount"
      :fetch-models="subsiteAdminAPI.getSelfOperatedAccountModels"
      :build-test-url="subsiteAdminAPI.getSelfOperatedAccountTestUrl"
      :on-fix-account="handleFixTestedAccount"
      @close="testingAccount = null"
    />

    <AccountBatchTestModal
      :show="batchTestModalOpen"
      :accounts="batchTestAccounts"
      variant="batch"
      :fetch-models="subsiteAdminAPI.getSelfOperatedAccountModels"
      :build-test-url="subsiteAdminAPI.getSelfOperatedAccountTestUrl"
      :on-fix-account="handleFixTestedAccount"
      @close="batchTestModalOpen = false"
    />

    <SubsiteAccountModelsModal
      :show="Boolean(modelsAccount)"
      :account="modelsAccount"
      :read-only="readOnly"
      @close="modelsAccount = null"
      @synced="loadAccounts"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import AccountBatchTestModal from '@/components/admin/account/AccountBatchTestModal.vue'
import AccountTestModal from '@/components/admin/account/AccountTestModal.vue'
import ChannelManagementPanel from '@/components/admin/channel/ChannelManagementPanel.vue'
import type { ChannelsAdapter } from '@/components/admin/channel/channelAdapter'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import UpstreamBillingRateCell from '@/components/account/UpstreamBillingRateCell.vue'
import UpstreamBalanceCell from '@/components/account/UpstreamBalanceCell.vue'
import UpstreamBalanceAlertCard from '@/components/account/UpstreamBalanceAlertCard.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import MonitorDashboardPanel from '@/features/channel-monitor-v2/MonitorDashboardPanel.vue'
import SubsiteAccountModelsModal from './SubsiteAccountModelsModal.vue'
import SubsiteBatchBar from './SubsiteBatchBar.vue'
import SubsiteGroupMediaPricingSection, {
  type SubsiteGroupMediaPricingForm,
} from './SubsiteGroupMediaPricingSection.vue'
import type { Column } from '@/components/common/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import type { Account, Group, GroupPlatform, UpstreamBalanceAlertConfig, UpstreamBalanceAlertState } from '@/types'
import { formatDateTime } from '@/utils/format'
import type { BatchTestAccount } from '@/utils/accountModelTest'
import { formatMultiplier } from '@/utils/formatters'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteRate, toGroupPlatform } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteSelfOperatedAccount,
  type SubsiteSelfOperatedAccountBatchAction,
  type SubsiteSelfOperatedAccountType,
  type SubsiteSelfOperatedFundingMode,
  type SubsiteSelfOperatedGroup,
  type SubsiteSelfOperatedGroupBatchAction,
} from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

type SelfOperatedSubtab = 'groups' | 'accounts' | 'channels' | 'monitor'
const activeSubtab = ref<SelfOperatedSubtab>('groups')
const groupsLoaded = ref(false)
const accountsLoaded = ref(false)
const groupsLoading = ref(false)
const accountsLoading = ref(false)
const savingGroup = ref(false)
const savingAccount = ref(false)
const bindingAccountsLoading = ref(false)
const savingBindings = ref(false)

const testingAccount = ref<BatchTestAccount | null>(null)
const batchTestModalOpen = ref(false)
const batchTestAccounts = ref<BatchTestAccount[]>([])
const modelsAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const lastCreatedAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const previewSyncedModels = ref<string[]>([])
const initialEditModelMapping = ref<Record<string, string>>({})
const initialEditModelKeys = ref<string[]>([])
const upstreamBillingNow = ref(Date.now())
const upstreamBillingRateETag = ref<string | null>(null)
const upstreamBillingRateRefreshing = ref(false)
interface PendingAnomalyOverride {
  account: SubsiteSelfOperatedAccount
  expectedRateMultiplier: number
  reason: string
  currentRateMultiplier: number
}

const probingUpstreamBilling = reactive(new Set<number>())
const batchProbingBilling = ref(false)
const pendingAnomalyOverride = ref<PendingAnomalyOverride | null>(null)
const channelsPanelRef = ref<InstanceType<typeof ChannelManagementPanel> | null>(null)
const monitorPanelRef = ref<InstanceType<typeof MonitorDashboardPanel> | null>(null)
const showSelfOperatedMonitorToCustomers = ref(true)
const monitorCustomerVisibilityLoaded = ref(false)
const savingMonitorCustomerVisibility = ref(false)
let monitorCustomerVisibilitySeq = 0
let upstreamBillingAbortController: AbortController | null = null
let upstreamBillingTimer: ReturnType<typeof setInterval> | null = null
let upstreamBillingEpoch = 0
let accountsLoadSeq = 0

const subsiteChannelsAdapter: ChannelsAdapter = {
  listChannels: (page, pageSize, filters, options) =>
    subsiteAdminAPI.listSelfOperatedChannels(page, pageSize, filters, options),
  getChannelById: (id) => subsiteAdminAPI.getSelfOperatedChannel(id),
  createChannel: (req) => subsiteAdminAPI.createSelfOperatedChannel(req),
  updateChannel: (id, req) => subsiteAdminAPI.updateSelfOperatedChannel(id, req),
  duplicateChannel: (id, req) => subsiteAdminAPI.duplicateSelfOperatedChannel(id, req),
  batchChannels: (ids, action) => subsiteAdminAPI.batchSelfOperatedChannels({ ids, action }),
  deleteChannel: (id) => subsiteAdminAPI.deleteSelfOperatedChannel(id),
  getModelDefaultPricing: (model) => subsiteAdminAPI.getSelfOperatedChannelModelPricing(model),
  syncPricingModels: (platform) => subsiteAdminAPI.syncSelfOperatedChannelPricingModels(platform),
  syncUpstreamTimePricing: (req) => subsiteAdminAPI.syncSelfOperatedChannelUpstreamTimePricing(req),
  listGroups: async () => {
    const items = await fetchPaginatedItems(
      (page, pageSize) => subsiteAdminAPI.listSelfOperatedGroups({ page, page_size: pageSize }),
      200,
      1000,
    )
    return items.map((g) => ({
      id: g.id,
      name: g.name,
      platform: g.platform as GroupPlatform,
      rate_multiplier: g.rate_multiplier,
      account_count: g.account_count ?? 0,
    }))
  },
  searchAccounts: async (platform, keyword, options) => {
    const res = await subsiteAdminAPI.listSelfOperatedAccounts(
      {
        page: 1,
        page_size: 20,
        platform,
        search: keyword || undefined,
      },
      options,
    )
    return (res.items ?? []).map((a) => ({
      id: a.id,
      name: a.name,
      platform: a.platform,
    }))
  },
  getAccountLabel: async (accountId) => {
    const acc = await subsiteAdminAPI.getSelfOperatedAccount(accountId)
    return acc ? { id: acc.id, name: acc.name } : null
  },
  extractError: (error, fallback) => extractSubsiteErrorMessage(error, fallback, t),
  hiddenColumnsStorageKey: 'subsite-channel-hidden-columns',
  allowCompositeGroups: false,
  allowPlatformFeatureToggles: false,
  allowAccountStatsRules: true,
  handleRouteDeepLink: false,
}

const groups = ref<SubsiteSelfOperatedGroup[]>([])
const groupsTotal = ref(0)
const accounts = ref<SubsiteSelfOperatedAccount[]>([])
const accountsTotal = ref(0)

const groupsQuery = reactive({
  page: 1,
  page_size: 20,
  platform: '',
  status: '',
  search: '',
})
const accountsQuery = reactive({
  page: 1,
  page_size: 20,
  platform: '',
  type: '',
  status: '',
  search: '',
})

let groupsSearchTimer: ReturnType<typeof setTimeout> | null = null
let accountsSearchTimer: ReturnType<typeof setTimeout> | null = null

function createEmptyGroupMediaPricing(): SubsiteGroupMediaPricingForm {
  return {
    image_price_1k: '',
    image_price_2k: '',
    image_price_4k: '',
    video_price_480p: '',
    video_price_720p: '',
    video_price_1080p: '',
    video_model_prices: {},
  }
}

function groupToMediaPricingForm(group: SubsiteSelfOperatedGroup): SubsiteGroupMediaPricingForm {
  const videoModels: Record<string, Record<string, string>> = {}
  for (const [family, tiers] of Object.entries(group.video_model_prices || {})) {
    if (!family || !tiers || typeof tiers !== 'object') continue
    const strTiers: Record<string, string> = {}
    for (const [tier, price] of Object.entries(tiers)) {
      if (price != null && Number.isFinite(Number(price))) {
        strTiers[tier] = String(price)
      }
    }
    if (Object.keys(strTiers).length > 0) {
      videoModels[family] = strTiers
    }
  }
  return {
    image_price_1k: group.image_price_1k != null ? String(group.image_price_1k) : '',
    image_price_2k: group.image_price_2k != null ? String(group.image_price_2k) : '',
    image_price_4k: group.image_price_4k != null ? String(group.image_price_4k) : '',
    video_price_480p: group.video_price_480p != null ? String(group.video_price_480p) : '',
    video_price_720p: group.video_price_720p != null ? String(group.video_price_720p) : '',
    video_price_1080p: group.video_price_1080p != null ? String(group.video_price_1080p) : '',
    video_model_prices: videoModels,
  }
}

function serializeGroupVideoModelPrices(
  raw: Record<string, Record<string, string>>,
): { value: Record<string, Record<string, number>>; valid: boolean } {
  const out: Record<string, Record<string, number>> = {}
  for (const [rawFamily, tiers] of Object.entries(raw || {})) {
    const family = rawFamily.trim().toLowerCase()
    if (!family || !tiers) continue
    const parsedTiers: Record<string, number> = {}
    for (const [rawTier, rawVal] of Object.entries(tiers)) {
      const tier = rawTier.trim().toLowerCase()
      const trimmed = String(rawVal ?? '').trim()
      if (!tier || trimmed === '') continue
      const num = Number(trimmed)
      if (!Number.isFinite(num) || num < 0 || num > 999999) {
        return { value: {}, valid: false }
      }
      parsedTiers[tier] = num
    }
    if (Object.keys(parsedTiers).length > 0) {
      out[family] = parsedTiers
    }
  }
  return { value: out, valid: true }
}

const groupDialogOpen = ref(false)
const editingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const groupForm = reactive({
  name: '',
  description: '',
  platform: 'anthropic',
  rate_multiplier: 1,
  is_exclusive: false,
  self_operated_funding_mode: 'bonus_only' as SubsiteSelfOperatedFundingMode,
  daily_limit_usd: '',
  weekly_limit_usd: '',
  monthly_limit_usd: '',
  media_pricing: createEmptyGroupMediaPricing(),
})

const pendingModeSwitch = ref<{
  group: SubsiteSelfOperatedGroup
  nextMode: SubsiteSelfOperatedFundingMode
} | null>(null)
const pendingDeleteGroup = ref<SubsiteSelfOperatedGroup | null>(null)

const bindingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const bindableAccounts = ref<SubsiteSelfOperatedAccount[]>([])
const selectedBindAccountIds = ref<number[]>([])
const bindAccountSearch = ref('')
const bindAccountSort = ref<'default' | 'rate_asc' | 'rate_desc' | 'priority_desc'>('default')
const bindAccountMarginFilter = ref<'all' | 'safe' | 'loss_risk'>('all')
const bindingSelectionReady = ref(false)
let bindDialogRequestToken = 0

const batchEditDialogOpen = ref(false)
const batchEditGroupsPool = ref<SubsiteSelfOperatedGroup[]>([])
const batchEditForm = reactive({
  applyRateMultiplier: false,
  rate_multiplier: 1,
  applyConcurrency: false,
  concurrency: 10,
  applyPriority: false,
  priority: 50,
  applySchedulable: false,
  schedulable: true,
  applyGroupIds: false,
  group_ids: [] as number[],
})

const batchEditSchedulableOptions = computed(() => [
  { value: true, label: t('subsiteAdmin.selfOperated.accounts.schedulableOn') },
  { value: false, label: t('subsiteAdmin.selfOperated.accounts.schedulableOff') },
])

const batchEditGroupOptions = computed(() =>
  batchEditGroupsPool.value.map((g) => ({
    value: g.id,
    label: `${g.name} (${g.platform} · ${formatSubsiteRate(g.rate_multiplier)})`,
  })),
)

const hasAnyBatchEditFieldSelected = computed(
  () =>
    batchEditForm.applyRateMultiplier ||
    batchEditForm.applyConcurrency ||
    batchEditForm.applyPriority ||
    batchEditForm.applySchedulable ||
    batchEditForm.applyGroupIds,
)

const bindAccountSortOptions = computed(() => [
  { value: 'default', label: t('subsiteAdmin.selfOperated.groups.bindSortDefault') },
  { value: 'rate_asc', label: t('subsiteAdmin.selfOperated.groups.bindSortRateAsc') },
  { value: 'rate_desc', label: t('subsiteAdmin.selfOperated.groups.bindSortRateDesc') },
  { value: 'priority_desc', label: t('subsiteAdmin.selfOperated.groups.bindSortPriorityDesc') },
])

const bindAccountMarginFilterOptions = computed(() => [
  { value: 'all', label: t('subsiteAdmin.selfOperated.groups.bindFilterAll') },
  { value: 'safe', label: t('subsiteAdmin.selfOperated.groups.bindFilterSafe') },
  { value: 'loss_risk', label: t('subsiteAdmin.selfOperated.groups.bindFilterLossRisk') },
])

const groupSelection = useTableSelection({
  rows: groups,
  getId: (row) => row.id,
})
const accountSelection = useTableSelection({
  rows: accounts,
  getId: (row) => row.id,
})
const batchRunning = ref(false)
const duplicatingGroupIds = reactive(new Set<number>())
const duplicatingAccountIds = reactive(new Set<number>())

interface PendingSelfOperatedBatchConfirm {
  scope: 'groups' | 'accounts'
  groupAction?: SubsiteSelfOperatedGroupBatchAction
  fundingMode?: SubsiteSelfOperatedFundingMode
  accountAction?: SubsiteSelfOperatedAccountBatchAction
  schedulable?: boolean
  title: string
  message: string
  confirmText: string
  danger?: boolean
}
const pendingBatchConfirm = ref<PendingSelfOperatedBatchConfirm | null>(null)

const accountDialogOpen = ref(false)
const editingAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const pendingDeleteAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const defaultBalanceAlertConfig = (): UpstreamBalanceAlertConfig => ({
  enabled: false,
  threshold: null,
  cooldown_minutes: 60,
  notify_email: true,
  notify_bark: true,
  custom_emails: [],
})

const initialHadBalanceAlert = ref(false)
const editingAccountBalanceAlertState = computed<UpstreamBalanceAlertState | null>(() => {
  const raw = editingAccount.value?.extra?.upstream_balance_alert_state
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw as UpstreamBalanceAlertState) : null
})

const editingAccountBalanceAlertUnit = computed<string | undefined>(() => {
  const raw = editingAccount.value?.extra?.upstream_billing_probe?.balance?.data?.unit
  return typeof raw === 'string' && raw.trim() ? raw.trim() : undefined
})

function resolveBalanceAlertUnit(row?: SubsiteSelfOperatedAccount | null): string | undefined {
  const fromState = row?.extra?.upstream_balance_alert_state?.unit
  if (typeof fromState === 'string' && fromState.trim()) return fromState.trim()
  const fromProbe = row?.extra?.upstream_billing_probe?.balance?.data?.unit
  if (typeof fromProbe === 'string' && fromProbe.trim()) return fromProbe.trim()
  return undefined
}

function formatBalanceAlertAmount(value: number, unit?: string): string {
  const formatted = Number(value.toFixed(4)).toString()
  const u = (unit || 'USD').trim().toUpperCase()
  if (u === 'USD' || u === '') return `$${formatted}`
  if (u === 'CNY' || u === 'RMB') return `¥${formatted}`
  return `${formatted} ${unit}`
}

function balanceAlertTooltip(row: SubsiteSelfOperatedAccount): string {
  const cfg = row.extra?.upstream_balance_alert
  const state = row.extra?.upstream_balance_alert_state
  const threshold =
    cfg?.threshold != null && Number.isFinite(cfg.threshold)
      ? formatBalanceAlertAmount(cfg.threshold, resolveBalanceAlertUnit(row))
      : '-'
  const time = state?.last_notified_at ? formatDateTime(state.last_notified_at) : '-'
  return t('subsiteAdmin.selfOperated.accounts.balanceAlert.tableAlertingTooltip', { threshold, time })
}

function balanceAlertArmedTooltip(row: SubsiteSelfOperatedAccount): string {
  const cfg = row.extra?.upstream_balance_alert
  const threshold =
    cfg?.threshold != null && Number.isFinite(cfg.threshold)
      ? formatBalanceAlertAmount(cfg.threshold, resolveBalanceAlertUnit(row))
      : '-'
  return t('subsiteAdmin.selfOperated.accounts.balanceAlert.tableArmedTooltip', { threshold })
}

const accountForm = reactive({
  name: '',
  platform: 'anthropic',
  type: 'apikey' as SubsiteSelfOperatedAccountType | string,
  apiKey: '',
  token: '',
  baseUrl: '',
  extraCredsJson: '',
  concurrency: 10,
  priority: 50,
  rate_multiplier: 1,
  notes: '',
  schedulable: true,
  upstream_billing_probe_enabled: false,
  upstream_billing_rate_sync_enabled: false,
  upstream_balance_alert: defaultBalanceAlertConfig(),
})

const effectiveAccountRateSyncLocked = computed(
  () => accountForm.type === 'apikey' && accountForm.upstream_billing_rate_sync_enabled,
)

function parseExtraSyncFields(): {
  api_key?: string
  base_url?: string
  account_id?: string
  api_protocol?: string
  api_base_urls?: Record<string, string>
} {
  const raw = accountForm.extraCredsJson.trim()
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    const obj = parsed as Record<string, unknown>
    const out: {
      api_key?: string
      base_url?: string
      account_id?: string
      api_protocol?: string
      api_base_urls?: Record<string, string>
    } = {}
    if (typeof obj.api_key === 'string' && obj.api_key.trim()) out.api_key = obj.api_key.trim()
    if (typeof obj.base_url === 'string' && obj.base_url.trim()) out.base_url = obj.base_url.trim()
    if (typeof obj.account_id === 'string' && obj.account_id.trim()) out.account_id = obj.account_id.trim()
    if (typeof obj.api_protocol === 'string' && obj.api_protocol.trim()) out.api_protocol = obj.api_protocol.trim()
    if (obj.api_base_urls && typeof obj.api_base_urls === 'object' && !Array.isArray(obj.api_base_urls)) {
      const urls: Record<string, string> = {}
      for (const [k, v] of Object.entries(obj.api_base_urls as Record<string, unknown>)) {
        if (typeof v === 'string' && v.trim()) urls[k.trim()] = v.trim()
      }
      if (Object.keys(urls).length > 0) out.api_base_urls = urls
    }
    return out
  } catch {
    return {}
  }
}

const previewSyncCredentials = computed(() => {
  const extra = parseExtraSyncFields()
  const savedAccountIDValue = editingAccount.value?.credentials?.account_id
  const savedAccountID = typeof savedAccountIDValue === 'string' ? savedAccountIDValue.trim() : ''
  const accountID = extra.account_id || savedAccountID
  return {
    platform: accountForm.platform,
    type: accountForm.type,
    api_key: accountForm.apiKey.trim() || accountForm.token.trim() || extra.api_key || '',
    base_url: accountForm.baseUrl.trim() || extra.base_url || undefined,
    ...(accountID ? { account_id: accountID } : {}),
    ...(extra.api_protocol ? { api_protocol: extra.api_protocol } : {}),
    ...(extra.api_base_urls ? { api_base_urls: extra.api_base_urls } : {}),
  }
})

const isPreviewSyncAccountType = computed(
  () => accountForm.type === 'apikey' || accountForm.type === 'upstream' || accountForm.type === 'cloudflare',
)

const hasUnsavedSyncKey = computed(
  () => isPreviewSyncAccountType.value && Boolean(previewSyncCredentials.value.api_key),
)

const effectiveAccountSyncCredentials = computed(() => {
  if (!editingAccount.value) return previewSyncCredentials.value
  return hasUnsavedSyncKey.value ? previewSyncCredentials.value : undefined
})

const editSyncBlockedReason = computed(() => {
  if (!editingAccount.value || !isPreviewSyncAccountType.value || hasUnsavedSyncKey.value) return undefined
  if (accountForm.baseUrl.trim() !== initialEditBaseUrl.value) {
    return t('admin.accounts.syncUpstreamModelsReenterKeyForBaseUrl')
  }
  return undefined
})

function handleFormProbeToggle(val: boolean) {
  accountForm.upstream_billing_probe_enabled = Boolean(val)
  if (!val) {
    accountForm.upstream_billing_rate_sync_enabled = false
  }
}

function handleFormRateSyncToggle(val: boolean) {
  accountForm.upstream_billing_rate_sync_enabled = Boolean(val)
  if (val) {
    accountForm.upstream_billing_probe_enabled = true
  }
}

const ACCOUNT_TYPES: SubsiteSelfOperatedAccountType[] = [
  'apikey',
  'upstream',
  'oauth',
  'setup-token',
  'cloudflare',
  'bedrock',
  'service_account',
]

const concretePlatformSelectOptions = computed(() =>
  CONCRETE_PLATFORM_OPTIONS.map((opt) => ({ value: opt.value, label: opt.label }))
)
const platformFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.groups.platformAll') },
  ...concretePlatformSelectOptions.value,
])
const statusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.groups.statusAll') },
  { value: 'active', label: t('subsiteAdmin.selfOperated.groups.statusActive') },
  { value: 'disabled', label: t('subsiteAdmin.selfOperated.groups.statusDisabled') },
])
const accountTypeSelectOptions = computed(() =>
  ACCOUNT_TYPES.map((typeKey) => ({
    value: typeKey,
    label: accountTypeLabel(typeKey),
  }))
)
const accountTypeFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.accounts.typeAll') },
  ...accountTypeSelectOptions.value,
])
const fundingModeSelectOptions = computed(() => [
  { value: 'bonus_only', label: t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only') },
  { value: 'balance_only', label: t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only') },
])

const groupColumns = computed<Column[]>(() => [
  { key: 'name', label: t('subsiteAdmin.selfOperated.groups.columns.name') },
  { key: 'platform', label: t('subsiteAdmin.selfOperated.groups.columns.platform') },
  { key: 'funding_mode', label: t('subsiteAdmin.selfOperated.groups.columns.fundingMode') },
  { key: 'rate_multiplier', label: t('subsiteAdmin.selfOperated.groups.columns.rate') },
  { key: 'accounts', label: t('subsiteAdmin.selfOperated.groups.columns.accounts') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.groups.columns.status') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.groups.columns.actions'), class: 'text-right' },
])

const accountColumns = computed<Column[]>(() => [
  { key: 'name', label: t('subsiteAdmin.selfOperated.accounts.columns.name') },
  { key: 'platform_type', label: t('subsiteAdmin.selfOperated.accounts.columns.platformType') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.accounts.columns.status') },
  { key: 'concurrency', label: t('subsiteAdmin.selfOperated.accounts.columns.concurrencyPriority') },
  { key: 'rate_multiplier', label: t('subsiteAdmin.selfOperated.accounts.columns.rate') },
  { key: 'upstream_billing', label: t('subsiteAdmin.selfOperated.accounts.columns.upstreamBilling') },
  { key: 'upstream_balance', label: t('subsiteAdmin.selfOperated.accounts.columns.upstreamBalance') },
  { key: 'groups', label: t('subsiteAdmin.selfOperated.accounts.columns.groups') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.accounts.columns.actions'), class: 'whitespace-nowrap text-right' },
])

function isBindAccountLossRisk(acc: SubsiteSelfOperatedAccount): boolean {
  if (!bindingGroup.value) return false
  const groupRate = Number(bindingGroup.value.rate_multiplier ?? 1)
  const accountRate = Number(acc.rate_multiplier ?? 1)
  return Number.isFinite(groupRate) && Number.isFinite(accountRate) && accountRate > groupRate + 1e-9
}

const selectedLossRiskCount = computed(() => {
  if (!bindingGroup.value || selectedBindAccountIds.value.length === 0) return 0
  const selected = new Set(selectedBindAccountIds.value)
  return bindableAccounts.value.filter((acc) => selected.has(acc.id) && isBindAccountLossRisk(acc)).length
})

const filteredBindableAccounts = computed(() => {
  const kw = bindAccountSearch.value.trim().toLowerCase()
  const filtered = bindableAccounts.value.filter((acc) => {
    if (
      kw &&
      !acc.name.toLowerCase().includes(kw) &&
      !String(acc.id).includes(kw) &&
      !acc.type.toLowerCase().includes(kw)
    ) {
      return false
    }
    if (bindAccountMarginFilter.value === 'loss_risk') {
      return isBindAccountLossRisk(acc)
    }
    if (bindAccountMarginFilter.value === 'safe') {
      return !isBindAccountLossRisk(acc)
    }
    return true
  })
  if (bindAccountSort.value === 'rate_asc') {
    return [...filtered].sort((a, b) => (a.rate_multiplier ?? 1) - (b.rate_multiplier ?? 1))
  }
  if (bindAccountSort.value === 'rate_desc') {
    return [...filtered].sort((a, b) => (b.rate_multiplier ?? 1) - (a.rate_multiplier ?? 1))
  }
  if (bindAccountSort.value === 'priority_desc') {
    return [...filtered].sort((a, b) => (b.priority ?? 0) - (a.priority ?? 0))
  }
  return filtered
})

function copyValue(value: string, message?: string) {
  if (!value) return
  void copyToClipboard(value, message || t('subsiteAdmin.copy.copied'))
}

function safeAccountBaseUrl(account: SubsiteSelfOperatedAccount): string {
  const url = account.credentials?.base_url
  return typeof url === 'string' ? url.trim() : ''
}

function fundingModeLabel(mode: string): string {
  return mode === 'balance_only'
    ? t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only')
    : t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only')
}

function accountTypeLabel(typeKey: string): string {
  const key = `subsiteAdmin.selfOperated.accounts.types.${typeKey}`
  const translated = t(key)
  return translated === key ? typeKey : translated
}

async function loadGroups() {
  groupsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedGroups({
      page: groupsQuery.page,
      page_size: groupsQuery.page_size,
      platform: groupsQuery.platform || undefined,
      status: groupsQuery.status || undefined,
      search: groupsQuery.search.trim() || undefined,
    })
    groups.value = res.items ?? []
    groupsTotal.value = res.total ?? 0
    groupsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    groupsLoading.value = false
  }
}

function invalidateUpstreamBillingPolls(resetETag = false) {
  upstreamBillingEpoch++
  if (upstreamBillingAbortController) {
    upstreamBillingAbortController.abort()
    upstreamBillingAbortController = null
    upstreamBillingRateRefreshing.value = false
  }
  if (resetETag) {
    upstreamBillingRateETag.value = null
  }
}

async function loadAccounts() {
  invalidateUpstreamBillingPolls(true)
  const seq = ++accountsLoadSeq
  accountsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedAccounts({
      page: accountsQuery.page,
      page_size: accountsQuery.page_size,
      platform: accountsQuery.platform || undefined,
      type: accountsQuery.type || undefined,
      status: accountsQuery.status || undefined,
      search: accountsQuery.search.trim() || undefined,
    })
    if (seq !== accountsLoadSeq) return
    accounts.value = res.items ?? []
    accountsTotal.value = res.total ?? 0
    accountsLoaded.value = true
  } catch (error) {
    if (seq !== accountsLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === accountsLoadSeq) {
      accountsLoading.value = false
    }
  }
}

function toBillingCellAccount(row: SubsiteSelfOperatedAccount): Account {
  return toVisualAccount(row)
}

function toAccountPlatform(platform: string | null | undefined): Account['platform'] {
  const gp = toGroupPlatform(platform)
  return gp === 'composite' ? 'anthropic' : gp
}

function toVisualAccount(row: SubsiteSelfOperatedAccount): Account {
  return {
    id: row.id,
    name: row.name,
    notes: row.notes ?? null,
    platform: toAccountPlatform(row.platform),
    type: row.type as Account['type'],
    credentials: row.credentials ?? {},
    extra: row.extra ?? {},
    proxy_id: null,
    concurrency: row.concurrency ?? 0,
    current_concurrency:
      typeof row.current_concurrency === 'number' && Number.isFinite(row.current_concurrency)
        ? row.current_concurrency
        : undefined,
    priority: row.priority ?? 0,
    rate_multiplier: row.rate_multiplier ?? 1,
    status: (row.status === 'active' || row.status === 'inactive' || row.status === 'error'
      ? row.status
      : 'inactive') as Account['status'],
    error_message: row.error_message ?? null,
    last_used_at: row.last_used_at ?? null,
    expires_at: null,
    auto_pause_on_expired: false,
    schedulable: Boolean(row.schedulable),
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    group_ids: Array.isArray(row.group_ids) ? row.group_ids : [],
    created_at: row.created_at,
    updated_at: row.updated_at,
  }
}

const groupsById = computed(() => {
  const map = new Map<number, SubsiteSelfOperatedGroup>()
  for (const g of groups.value) {
    map.set(g.id, g)
  }
  return map
})

function resolveAccountGroups(
  row: SubsiteSelfOperatedAccount,
): Array<Pick<Group, 'id' | 'name' | 'platform' | 'subscription_type' | 'rate_multiplier'>> {
  const ids = Array.isArray(row.group_ids) ? row.group_ids : []
  if (ids.length === 0) return []
  return ids.map((id) => {
    const matched = groupsById.value.get(id)
    return {
      id,
      name: matched?.name || `#${id}`,
      platform: toGroupPlatform(matched?.platform || row.platform),
      rate_multiplier: matched?.rate_multiplier ?? 1,
      subscription_type: 'standard',
    }
  })
}

function rateAnomalyTooltip(row: SubsiteSelfOperatedAccount): string {
  const probe = row.extra?.upstream_billing_probe
  if (!probe?.rate_sync_rejected_reason) return ''
  const base = t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyTooltip', {
    value: formatMultiplier(probe.rate_sync_rejected_value ?? 0),
    reason: probe.rate_sync_rejected_reason,
    current: formatMultiplier(row.rate_multiplier ?? 1),
  })
  if (!probe.rate_sync_rejected_at) return base
  const parsed = Date.parse(probe.rate_sync_rejected_at)
  if (!Number.isFinite(parsed)) return base
  return `${base} (${new Date(parsed).toLocaleString()})`
}

function openTestAccount(account: SubsiteSelfOperatedAccount) {
  if (props.readOnly) return
  testingAccount.value = {
    id: account.id,
    name: account.name,
    platform: account.platform,
    type: account.type,
    status: account.status,
  }
}

function openBatchTestModal() {
  if (props.readOnly || accountSelection.selectedIds.value.length === 0) return
  const selectedSet = new Set(accountSelection.selectedIds.value)
  const map = new Map(accounts.value.map(a => [a.id, a]))
  batchTestAccounts.value = accountSelection.selectedIds.value
    .filter(id => selectedSet.has(id))
    .map((id) => {
      const acc = map.get(id)
      return acc
        ? { id: acc.id, name: acc.name, platform: acc.platform, type: acc.type, status: acc.status }
        : { id, name: `#${id}`, platform: '', type: '' }
    })
  batchTestModalOpen.value = true
}

async function handleFixTestedAccount(accountId: number) {
  testingAccount.value = null
  batchTestModalOpen.value = false
  if (props.readOnly) return
  const existing = accounts.value.find(a => a.id === accountId)
  if (existing) {
    openEditAccountDialog(existing)
    return
  }
  try {
    const fetched = await subsiteAdminAPI.getSelfOperatedAccount(accountId)
    openEditAccountDialog(fetched)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function patchUpstreamBillingSnapshot(
  accountId: number,
  snapshot: NonNullable<SubsiteSelfOperatedAccount['extra']>['upstream_billing_probe'],
) {
  accounts.value = accounts.value.map((acc) => {
    if (acc.id !== accountId) return acc
    const nextExtra = { ...(acc.extra ?? {}) }
    if (snapshot) nextExtra.upstream_billing_probe = snapshot
    else delete nextExtra.upstream_billing_probe
    return {
      ...acc,
      extra: nextExtra,
    }
  })
  upstreamBillingNow.value = Date.now()
}

type UpstreamBillingSnapshot = NonNullable<SubsiteSelfOperatedAccount['extra']>['upstream_billing_probe']

function resolveAnomalyCandidateRate(probe: UpstreamBillingSnapshot | null | undefined): number | null {
  const candidate = probe?.rate_sync_rejected_value
  return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > 0 ? candidate : null
}

function openAnomalyOverrideDialog(row: SubsiteSelfOperatedAccount) {
  if (props.readOnly) return
  const probe = row.extra?.upstream_billing_probe
  const expectedRateMultiplier = resolveAnomalyCandidateRate(probe)
  if (expectedRateMultiplier === null) return
  pendingAnomalyOverride.value = {
    account: row,
    expectedRateMultiplier,
    reason: probe?.rate_sync_rejected_reason ?? '',
    currentRateMultiplier: row.rate_multiplier ?? 1,
  }
}

function extractErrorAnomalySnapshot(error: unknown): UpstreamBillingSnapshot | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    snapshot?: UpstreamBillingSnapshot
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const candidate = (errData?.snapshot ??
    (errData?.details as Record<string, unknown> | undefined)?.snapshot) as
    | UpstreamBillingSnapshot
    | undefined
  if (candidate && typeof candidate === 'object') return candidate
  return null
}

function extractErrorAnomalyCandidate(error: unknown): { value: number; reason: string } | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const details = (errData?.details ?? errData) as Record<string, unknown> | undefined
  if (!details || typeof details !== 'object') return null
  const rawValue =
    details.resolved_rate_multiplier ??
    details.rate_sync_rejected_value ??
    details.actual_rate_multiplier
  const value = typeof rawValue === 'number' ? rawValue : Number(rawValue)
  if (!Number.isFinite(value) || value <= 0) return null
  const rawReason = details.rate_sync_rejected_reason ?? details.reason ?? errData?.message ?? ''
  return {
    value,
    reason: typeof rawReason === 'string' ? rawReason : '',
  }
}

async function handleProbeUpstreamBilling(
  account: SubsiteSelfOperatedAccount,
  override?: { confirmRateAnomaly: true; expectedRateMultiplier: number },
) {
  if (props.readOnly || probingUpstreamBilling.has(account.id)) return
  if (override && (!Number.isFinite(override.expectedRateMultiplier) || override.expectedRateMultiplier <= 0)) {
    return
  }
  invalidateUpstreamBillingPolls(true)
  probingUpstreamBilling.add(account.id)
  try {
    const res = await subsiteAdminAPI.probeSelfOperatedUpstreamBilling(
      account.id,
      override
        ? {
            confirm_rate_anomaly: true,
            expected_rate_multiplier: override.expectedRateMultiplier,
          }
        : undefined,
    )
    if (res?.snapshot) {
      patchUpstreamBillingSnapshot(account.id, res.snapshot)
    }
    await loadAccounts()
    if (override && res?.snapshot?.rate_sync_rejected_reason) {
      const freshCandidate = resolveAnomalyCandidateRate(res.snapshot)
      const refreshedAccount = accounts.value.find((acc) => acc.id === account.id) ?? {
        ...account,
        extra: {
          ...(account.extra ?? {}),
          upstream_billing_probe: res.snapshot,
        },
      }
      if (freshCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: freshCandidate,
          reason: res.snapshot.rate_sync_rejected_reason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      }
      appStore.showWarning(
        rateAnomalyTooltip(refreshedAccount) ||
          t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyBadge'),
      )
      return
    }
    appStore.showSuccess(
      override
        ? t('subsiteAdmin.selfOperated.accounts.rateSyncOverrideSuccess', { name: account.name })
        : t('subsiteAdmin.selfOperated.accounts.probeTriggered'),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    if (override) {
      const errSnapshot = extractErrorAnomalySnapshot(error)
      const errCandidate = extractErrorAnomalyCandidate(error)
      if (errSnapshot) {
        patchUpstreamBillingSnapshot(account.id, errSnapshot)
      }
      try {
        await loadAccounts()
      } catch {
        // Ignore secondary refresh error while surfacing original probe error
      }
      const refreshedAccount = accounts.value.find((acc) => acc.id === account.id) ?? (
        errSnapshot
          ? {
              ...account,
              extra: {
                ...(account.extra ?? {}),
                upstream_billing_probe: errSnapshot,
              },
            }
          : account
      )
      const snapshotCandidate = resolveAnomalyCandidateRate(errSnapshot ?? refreshedAccount.extra?.upstream_billing_probe)
      const snapshotReason =
        errSnapshot?.rate_sync_rejected_reason ??
        refreshedAccount.extra?.upstream_billing_probe?.rate_sync_rejected_reason ??
        ''
      const hasNewSnapshotAnomaly =
        Boolean(errSnapshot?.rate_sync_rejected_reason) ||
        (snapshotCandidate !== null &&
          Boolean(snapshotReason) &&
          Math.abs(snapshotCandidate - override.expectedRateMultiplier) > 1e-9)
      if (hasNewSnapshotAnomaly && snapshotCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: snapshotCandidate,
          reason: snapshotReason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      } else if (errCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: errCandidate.value,
          reason: errCandidate.reason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      }
    }
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    probingUpstreamBilling.delete(account.id)
  }
}

async function confirmAnomalyRateOverride() {
  const target = pendingAnomalyOverride.value
  if (!target || props.readOnly) return
  const { account, expectedRateMultiplier } = target
  if (!Number.isFinite(expectedRateMultiplier) || expectedRateMultiplier <= 0) return
  pendingAnomalyOverride.value = null
  await handleProbeUpstreamBilling(account, {
    confirmRateAnomaly: true,
    expectedRateMultiplier,
  })
}

async function handleBatchProbeUpstreamBilling() {
  const ids = accountSelection.selectedIds.value
  if (props.readOnly || ids.length === 0 || batchProbingBilling.value) return
  invalidateUpstreamBillingPolls(true)
  batchProbingBilling.value = true
  try {
    const results = await subsiteAdminAPI.probeSelfOperatedUpstreamBillingBatch(ids)
    let success = 0
    let failed = 0
    for (const r of results) {
      if (r.snapshot) patchUpstreamBillingSnapshot(r.account_id, r.snapshot)
      if (r.snapshot?.status === 'ok') success += 1
      else failed += 1
    }
    await loadAccounts()
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.probeBatchSummary', { success, failed }))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchProbingBilling.value = false
  }
}

function sameAccountIDOrder(left: number[], right: number[]) {
  return left.length === right.length && left.every((id, index) => id === right[index])
}

async function refreshUpstreamBillingRates() {
  if (
    activeSubtab.value !== 'accounts' ||
    upstreamBillingRateRefreshing.value ||
    accountsLoading.value ||
    accounts.value.length === 0 ||
    probingUpstreamBilling.size > 0 ||
    batchProbingBilling.value ||
    accountDialogOpen.value ||
    batchEditDialogOpen.value ||
    Boolean(testingAccount.value) ||
    batchTestModalOpen.value ||
    Boolean(modelsAccount.value) ||
    (typeof document !== 'undefined' && document.hidden) ||
    typeof subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag !== 'function'
  ) {
    return
  }

  const pollEpoch = upstreamBillingEpoch
  const ctrl = new AbortController()
  upstreamBillingAbortController = ctrl
  upstreamBillingRateRefreshing.value = true
  try {
    const result = await subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag(
      accountsQuery.page,
      accountsQuery.page_size,
      {
        platform: accountsQuery.platform || undefined,
        type: accountsQuery.type || undefined,
        status: accountsQuery.status || undefined,
        search: accountsQuery.search.trim() || undefined,
      },
      { etag: upstreamBillingRateETag.value, signal: ctrl.signal },
    )
    if (pollEpoch !== upstreamBillingEpoch || ctrl.signal.aborted || activeSubtab.value !== 'accounts') {
      return
    }
    if (result.etag) upstreamBillingRateETag.value = result.etag
    if (!result.notModified && result.data) {
      const nextIDs = result.data.items.map(item => item.account_id)
      const currentIDs = accounts.value.map(acc => acc.id)
      if (result.data.total !== accountsTotal.value || !sameAccountIDOrder(nextIDs, currentIDs)) {
        await loadAccounts()
        return
      }
      const byId = new Map(result.data.items.map(item => [item.account_id, item]))
      let changed = false
      let syncedRateChanged = false
      const nextAccounts = accounts.value.map((acc) => {
        const item = byId.get(acc.id)
        if (!item) return acc
        const nextSnapshot = item.snapshot ?? null
        const prevSnapshot = acc.extra?.upstream_billing_probe ?? null
        const nextAlertState = item.balance_alert_state ?? null
        const prevAlertState = acc.extra?.upstream_balance_alert_state ?? null
        const snapshotChanged = JSON.stringify(prevSnapshot) !== JSON.stringify(nextSnapshot)
        const alertStateChanged = JSON.stringify(prevAlertState) !== JSON.stringify(nextAlertState)
        if (!snapshotChanged && !alertStateChanged) return acc
        if (
          acc.extra?.upstream_billing_rate_sync_enabled === true &&
          nextSnapshot?.synced_rate_multiplier !== prevSnapshot?.synced_rate_multiplier
        ) {
          syncedRateChanged = true
        }
        const nextExtra = { ...(acc.extra ?? {}) }
        if (nextSnapshot) nextExtra.upstream_billing_probe = nextSnapshot
        else delete nextExtra.upstream_billing_probe
        if (nextAlertState) nextExtra.upstream_balance_alert_state = nextAlertState
        else delete nextExtra.upstream_balance_alert_state
        changed = true
        return {
          ...acc,
          extra: nextExtra,
        }
      })
      if (changed) {
        accounts.value = nextAccounts
        upstreamBillingNow.value = Date.now()
        if (syncedRateChanged) {
          await loadAccounts()
        }
      }
    }
  } catch {
    // Silent background ETag poll failure
  } finally {
    if (upstreamBillingAbortController === ctrl) {
      upstreamBillingAbortController = null
      upstreamBillingRateRefreshing.value = false
    }
  }
}

async function loadMonitorCustomerVisibility(force = false) {
  if (savingMonitorCustomerVisibility.value || typeof subsiteAdminAPI.getBrand !== 'function') return
  if (!force && monitorCustomerVisibilityLoaded.value) return
  const seq = ++monitorCustomerVisibilitySeq
  try {
    const brand = await subsiteAdminAPI.getBrand()
    if (seq !== monitorCustomerVisibilitySeq) return
    if (brand && typeof brand.show_self_operated_monitor === 'boolean') {
      showSelfOperatedMonitorToCustomers.value = brand.show_self_operated_monitor
    }
    monitorCustomerVisibilityLoaded.value = true
  } catch {
    // Non-blocking: monitor panel still loads with default/previous state.
  }
}

async function toggleMonitorCustomerVisibility(next: boolean) {
  if (props.readOnly || savingMonitorCustomerVisibility.value || typeof subsiteAdminAPI.updateBrand !== 'function') return
  // Invalidate any in-flight initial GET so a delayed read can never overwrite a newer save.
  const saveSeq = ++monitorCustomerVisibilitySeq
  const prev = showSelfOperatedMonitorToCustomers.value
  showSelfOperatedMonitorToCustomers.value = next
  savingMonitorCustomerVisibility.value = true
  let saveFailed = false
  try {
    const updated = await subsiteAdminAPI.updateBrand({ show_self_operated_monitor: next })
    if (saveSeq !== monitorCustomerVisibilitySeq) return
    showSelfOperatedMonitorToCustomers.value = updated?.show_self_operated_monitor ?? next
    monitorCustomerVisibilityLoaded.value = true
    appStore.showSuccess(
      showSelfOperatedMonitorToCustomers.value
        ? t('subsiteAdmin.selfOperated.monitor.customerVisibleSavedOn')
        : t('subsiteAdmin.selfOperated.monitor.customerVisibleSavedOff'),
    )
  } catch (err) {
    saveFailed = true
    if (saveSeq === monitorCustomerVisibilitySeq) {
      showSelfOperatedMonitorToCustomers.value = prev
    }
    appStore.showError(
      extractSubsiteErrorMessage(err, t('subsiteAdmin.selfOperated.monitor.customerVisibleSaveFailed'), t),
    )
  } finally {
    savingMonitorCustomerVisibility.value = false
  }
  // Reconcile persisted state after a failed PUT (handles committed write + failed read-back
  // or a failure while the initial GET had been superseded).
  if (saveFailed) {
    monitorCustomerVisibilityLoaded.value = false
    void loadMonitorCustomerVisibility(true)
  }
}

async function switchSubtab(next: SelfOperatedSubtab) {
  if (activeSubtab.value !== next) {
    invalidateUpstreamBillingPolls(false)
  }
  activeSubtab.value = next
  if (next === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (next === 'accounts' && !accountsLoaded.value) await loadAccounts()
  else if (next === 'monitor') void loadMonitorCustomerVisibility()
}

async function ensureLoaded() {
  if (activeSubtab.value === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (activeSubtab.value === 'accounts' && !accountsLoaded.value) await loadAccounts()
}

async function refresh() {
  if (activeSubtab.value === 'groups') await loadGroups()
  else if (activeSubtab.value === 'accounts') await loadAccounts()
  else if (activeSubtab.value === 'channels') await channelsPanelRef.value?.refresh?.()
  else if (activeSubtab.value === 'monitor') await monitorPanelRef.value?.reload?.(false)
}

function handleGroupsFilter() {
  groupsQuery.page = 1
  void loadGroups()
}

function handleGroupsSearch() {
  if (groupsSearchTimer) clearTimeout(groupsSearchTimer)
  groupsSearchTimer = setTimeout(() => {
    groupsQuery.page = 1
    void loadGroups()
  }, 250)
}

function handleGroupsPageChange(page: number) {
  groupsQuery.page = page
  void loadGroups()
}

function handleGroupsPageSizeChange(pageSize: number) {
  groupsQuery.page_size = pageSize
  groupsQuery.page = 1
  void loadGroups()
}

function handleAccountsFilter() {
  invalidateUpstreamBillingPolls(true)
  accountsQuery.page = 1
  void loadAccounts()
}

function handleAccountsSearch() {
  invalidateUpstreamBillingPolls(true)
  if (accountsSearchTimer) clearTimeout(accountsSearchTimer)
  accountsSearchTimer = setTimeout(() => {
    accountsQuery.page = 1
    void loadAccounts()
  }, 250)
}

function handleAccountsPageChange(page: number) {
  invalidateUpstreamBillingPolls(true)
  accountsQuery.page = page
  void loadAccounts()
}

function handleAccountsPageSizeChange(pageSize: number) {
  invalidateUpstreamBillingPolls(true)
  accountsQuery.page_size = pageSize
  accountsQuery.page = 1
  void loadAccounts()
}

function parseOptionalLimit(val: string | number): number | null {
  if (val === '' || val === null || val === undefined) return null
  const num = Number(val)
  return Number.isFinite(num) && num > 0 ? num : null
}

function parseOptionalMediaPrice(val: string | number): { value: number | null; valid: boolean } {
  const trimmed = String(val ?? '').trim()
  if (trimmed === '') return { value: null, valid: true }
  const num = Number(trimmed)
  if (!Number.isFinite(num) || num < 0 || num > 999999) {
    return { value: null, valid: false }
  }
  return { value: num, valid: true }
}

function goToChannelsFromGroupModal() {
  groupDialogOpen.value = false
  void switchSubtab('channels')
}

function openCreateGroupDialog() {
  editingGroup.value = null
  groupForm.name = ''
  groupForm.description = ''
  groupForm.platform = 'anthropic'
  groupForm.rate_multiplier = 1
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = 'bonus_only'
  groupForm.daily_limit_usd = ''
  groupForm.weekly_limit_usd = ''
  groupForm.monthly_limit_usd = ''
  groupForm.media_pricing = createEmptyGroupMediaPricing()
  groupDialogOpen.value = true
}

function openEditGroupDialog(group: SubsiteSelfOperatedGroup) {
  editingGroup.value = group
  groupForm.name = group.name
  groupForm.description = group.description || ''
  groupForm.platform = group.platform
  groupForm.rate_multiplier = group.rate_multiplier
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = group.self_operated_funding_mode || 'bonus_only'
  groupForm.daily_limit_usd = group.daily_limit_usd != null ? String(group.daily_limit_usd) : ''
  groupForm.weekly_limit_usd = group.weekly_limit_usd != null ? String(group.weekly_limit_usd) : ''
  groupForm.monthly_limit_usd = group.monthly_limit_usd != null ? String(group.monthly_limit_usd) : ''
  groupForm.media_pricing = groupToMediaPricingForm(group)
  groupDialogOpen.value = true
}

async function handleSaveGroup() {
  if (props.readOnly) return
  if (!groupForm.name.trim() || !groupForm.platform || !Number.isFinite(groupForm.rate_multiplier) || groupForm.rate_multiplier <= 0) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }

  const img1k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_1k)
  const img2k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_2k)
  const img4k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_4k)
  const vid480 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_480p)
  const vid720 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_720p)
  const vid1080 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_1080p)
  const vidModels = serializeGroupVideoModelPrices(groupForm.media_pricing.video_model_prices)
  if (!img1k.valid || !img2k.valid || !img4k.valid || !vid480.valid || !vid720.valid || !vid1080.valid || !vidModels.valid) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }

  const mediaPayload = {
    image_price_1k: img1k.value,
    image_price_2k: img2k.value,
    image_price_4k: img4k.value,
    video_price_480p: vid480.value,
    video_price_720p: vid720.value,
    video_price_1080p: vid1080.value,
    video_model_prices: vidModels.value,
  }

  savingGroup.value = true
  try {
    if (editingGroup.value) {
      await subsiteAdminAPI.updateSelfOperatedGroup(editingGroup.value.id, {
        name: groupForm.name.trim(),
        description: groupForm.description.trim() || null,
        rate_multiplier: groupForm.rate_multiplier,
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
        ...mediaPayload,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.saveSuccess'))
    } else {
      await subsiteAdminAPI.createSelfOperatedGroup({
        name: groupForm.name.trim(),
        description: groupForm.description.trim() || null,
        platform: groupForm.platform,
        rate_multiplier: groupForm.rate_multiplier,
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
        ...mediaPayload,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.createSuccess'))
    }
    groupDialogOpen.value = false
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingGroup.value = false
  }
}

async function handleToggleGroupStatus(group: SubsiteSelfOperatedGroup, nextActive: boolean) {
  if (props.readOnly) return
  const nextStatus = nextActive ? 'active' : 'disabled'
  try {
    await subsiteAdminAPI.toggleSelfOperatedGroupStatus(group.id, nextStatus)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.statusUpdated'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function requestSwitchFundingMode(group: SubsiteSelfOperatedGroup) {
  const nextMode: SubsiteSelfOperatedFundingMode =
    group.self_operated_funding_mode === 'bonus_only' ? 'balance_only' : 'bonus_only'
  pendingModeSwitch.value = { group, nextMode }
}

async function confirmSwitchFundingMode() {
  if (!pendingModeSwitch.value || props.readOnly) return
  const { group, nextMode } = pendingModeSwitch.value
  pendingModeSwitch.value = null
  try {
    await subsiteAdminAPI.switchSelfOperatedGroupFundingMode(group.id, nextMode)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.switchModeSuccess'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function confirmDeleteGroup() {
  if (!pendingDeleteGroup.value || props.readOnly) return
  const target = pendingDeleteGroup.value
  pendingDeleteGroup.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedGroup(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.deleteSuccess'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function closeBindAccountsDialog() {
  bindDialogRequestToken++
  bindingGroup.value = null
  bindableAccounts.value = []
  selectedBindAccountIds.value = []
  bindAccountSearch.value = ''
  bindAccountSort.value = 'default'
  bindAccountMarginFilter.value = 'all'
  bindingAccountsLoading.value = false
  bindingSelectionReady.value = false
}

async function openBindAccountsDialog(group: SubsiteSelfOperatedGroup) {
  const requestToken = ++bindDialogRequestToken
  bindingGroup.value = group
  bindableAccounts.value = []
  selectedBindAccountIds.value = []
  bindAccountSearch.value = ''
  bindAccountSort.value = 'default'
  bindAccountMarginFilter.value = 'all'
  bindingSelectionReady.value = false
  bindingAccountsLoading.value = true
  try {
    const [groupDetail, accounts] = await Promise.all([
      subsiteAdminAPI.getSelfOperatedGroup(group.id),
      fetchPaginatedItems(
        (page, page_size) =>
          subsiteAdminAPI.listSelfOperatedAccounts({
            page,
            page_size,
            platform: group.platform,
          }),
        100,
        1000,
      ),
    ])
    if (requestToken !== bindDialogRequestToken || bindingGroup.value?.id !== group.id) return
    bindingGroup.value = groupDetail ? { ...group, ...groupDetail } : group
    const hasAuthoritativeBoundList =
      Array.isArray(groupDetail?.bound_accounts) || Array.isArray(groupDetail?.account_groups)
    const boundList = groupDetail?.bound_accounts ?? groupDetail?.account_groups ?? []
    const accountMap = new Map<number, SubsiteSelfOperatedAccount>()
    for (const acc of accounts) {
      accountMap.set(acc.id, acc)
    }
    for (const b of boundList) {
      if (!accountMap.has(b.account_id)) {
        accountMap.set(b.account_id, {
          id: b.account_id,
          name: b.name,
          platform: b.platform,
          type: b.type,
          status: b.status,
          schedulable: b.schedulable,
          priority: b.priority,
          rate_multiplier: b.rate_multiplier,
          concurrency: 0,
          group_ids: [group.id],
          created_at: '',
          updated_at: '',
        })
      }
    }
    const mergedAccounts = Array.from(accountMap.values())
    bindableAccounts.value = mergedAccounts
    if (hasAuthoritativeBoundList) {
      selectedBindAccountIds.value = boundList.map((b) => b.account_id)
    } else {
      selectedBindAccountIds.value = mergedAccounts
        .filter((acc) => Array.isArray(acc.group_ids) && acc.group_ids.includes(group.id))
        .map((acc) => acc.id)
    }
    bindingSelectionReady.value = true
  } catch (error) {
    if (requestToken !== bindDialogRequestToken) return
    bindingSelectionReady.value = false
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (requestToken === bindDialogRequestToken) {
      bindingAccountsLoading.value = false
    }
  }
}

function selectAllFilteredBindAccounts() {
  const next = new Set(selectedBindAccountIds.value)
  for (const acc of filteredBindableAccounts.value) {
    next.add(acc.id)
  }
  selectedBindAccountIds.value = [...next]
}

function toggleBindAccountSelection(accountId: number, checked: boolean) {
  const next = new Set(selectedBindAccountIds.value)
  if (checked) next.add(accountId)
  else next.delete(accountId)
  selectedBindAccountIds.value = [...next]
}

async function handleSaveAccountBindings() {
  if (!bindingGroup.value || !bindingSelectionReady.value || savingBindings.value || props.readOnly) return
  const targetGroupId = bindingGroup.value.id
  const saveToken = bindDialogRequestToken
  savingBindings.value = true
  try {
    await subsiteAdminAPI.bindSelfOperatedGroupAccounts(targetGroupId, selectedBindAccountIds.value)
    if (saveToken === bindDialogRequestToken) {
      closeBindAccountsDialog()
    }
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.bindAccountsSaved'))
    await Promise.all([loadGroups(), accountsLoaded.value ? loadAccounts() : Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingBindings.value = false
  }
}

const initialEditBaseUrl = ref('')
const initialEditProbeEnabled = ref(false)
const initialEditRateSyncEnabled = ref(false)

function extractExistingModelMapping(account: SubsiteSelfOperatedAccount): Record<string, string> {
  const raw = account.credentials?.model_mapping
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const result: Record<string, string> = {}
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    const key = k.trim()
    const val = typeof v === 'string' ? v.trim() : ''
    if (key && val) {
      result[key] = val
    }
  }
  return result
}

function buildModelMappingPayload(): Record<string, string> {
  const result: Record<string, string> = {}
  for (const rawModel of previewSyncedModels.value) {
    const model = rawModel.trim()
    if (!model) continue
    result[model] = initialEditModelMapping.value[model] || model
  }
  return result
}

function isModelMappingDirty(): boolean {
  const current = Array.from(
    new Set(previewSyncedModels.value.map((m) => m.trim()).filter(Boolean)),
  ).sort()
  const initial = [...initialEditModelKeys.value].sort()
  return current.length !== initial.length || current.some((m, i) => m !== initial[i])
}

function openCreateAccountDialog() {
  editingAccount.value = null
  previewSyncedModels.value = []
  initialEditModelMapping.value = {}
  initialEditModelKeys.value = []
  accountForm.name = ''
  accountForm.platform = 'anthropic'
  accountForm.type = 'apikey'
  accountForm.apiKey = ''
  accountForm.token = ''
  accountForm.baseUrl = ''
  accountForm.extraCredsJson = ''
  accountForm.concurrency = 10
  accountForm.priority = 50
  accountForm.rate_multiplier = 1
  accountForm.notes = ''
  accountForm.schedulable = true
  accountForm.upstream_billing_probe_enabled = false
  accountForm.upstream_billing_rate_sync_enabled = false
  accountForm.upstream_balance_alert = defaultBalanceAlertConfig()
  initialHadBalanceAlert.value = false
  initialEditProbeEnabled.value = false
  initialEditRateSyncEnabled.value = false
  accountDialogOpen.value = true
}

function openEditAccountDialog(account: SubsiteSelfOperatedAccount) {
  editingAccount.value = account
  const existingMapping = extractExistingModelMapping(account)
  const existingKeys = Object.keys(existingMapping)
  initialEditModelMapping.value = existingMapping
  initialEditModelKeys.value = existingKeys
  previewSyncedModels.value = [...existingKeys]
  accountForm.name = account.name
  accountForm.platform = account.platform
  accountForm.type = account.type || 'apikey'
  accountForm.apiKey = ''
  accountForm.token = ''
  accountForm.baseUrl = typeof account.credentials?.base_url === 'string' ? account.credentials.base_url : ''
  initialEditBaseUrl.value = accountForm.baseUrl.trim()
  accountForm.extraCredsJson = ''
  accountForm.concurrency = account.concurrency ?? 10
  accountForm.priority = account.priority ?? 50
  accountForm.rate_multiplier = account.rate_multiplier ?? 1
  accountForm.notes = account.notes || ''
  accountForm.schedulable = Boolean(account.schedulable)
  const probeEnabled = account.extra?.upstream_billing_probe_enabled === true
  const rateSyncEnabled = account.extra?.upstream_billing_rate_sync_enabled === true
  accountForm.upstream_billing_probe_enabled = probeEnabled
  accountForm.upstream_billing_rate_sync_enabled = rateSyncEnabled
  const rawBalanceAlert = account.extra?.upstream_balance_alert
  initialHadBalanceAlert.value = Boolean(rawBalanceAlert && typeof rawBalanceAlert === 'object')
  if (rawBalanceAlert && typeof rawBalanceAlert === 'object') {
    accountForm.upstream_balance_alert = {
      enabled: rawBalanceAlert.enabled === true,
      threshold:
        typeof rawBalanceAlert.threshold === 'number' && Number.isFinite(rawBalanceAlert.threshold)
          ? rawBalanceAlert.threshold
          : null,
      cooldown_minutes:
        typeof rawBalanceAlert.cooldown_minutes === 'number' && Number.isFinite(rawBalanceAlert.cooldown_minutes)
          ? rawBalanceAlert.cooldown_minutes
          : 60,
      notify_email: rawBalanceAlert.notify_email !== false,
      notify_bark: rawBalanceAlert.notify_bark !== false,
      custom_emails: Array.isArray(rawBalanceAlert.custom_emails)
        ? rawBalanceAlert.custom_emails.filter((item): item is string => typeof item === 'string' && item.trim() !== '')
        : [],
    }
  } else {
    accountForm.upstream_balance_alert = defaultBalanceAlertConfig()
  }
  initialEditProbeEnabled.value = probeEnabled
  initialEditRateSyncEnabled.value = rateSyncEnabled
  accountDialogOpen.value = true
}

function buildCredentialsPayload(): Record<string, unknown> | null {
  const creds: Record<string, unknown> = {}
  const hasExtraJson = Boolean(accountForm.extraCredsJson.trim())
  const hasApiKey = Boolean(accountForm.apiKey.trim())
  const hasToken = Boolean(accountForm.token.trim())
  const trimmedBaseUrl = accountForm.baseUrl.trim()
  const baseUrlChanged = !editingAccount.value || trimmedBaseUrl !== initialEditBaseUrl.value

  if (hasExtraJson) {
    try {
      const parsed = JSON.parse(accountForm.extraCredsJson.trim()) as unknown
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidCredentialsJson'))
        return null
      }
      Object.assign(creds, parsed as Record<string, unknown>)
    } catch {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidCredentialsJson'))
      return null
    }
  }
  if (hasApiKey) creds.api_key = accountForm.apiKey.trim()
  if (hasToken) creds.access_token = accountForm.token.trim()
  // On metadata-only edits, omit unchanged base_url so accounts with extra origin keys (e.g. api_base_urls)
  // do not falsely trigger credential-origin-change validation.
  if (trimmedBaseUrl && (baseUrlChanged || hasExtraJson || hasApiKey || hasToken)) {
    creds.base_url = trimmedBaseUrl
  }
  return creds
}

async function handleSaveAccount(options?: { openTestAfterSave?: boolean } | Event) {
  if (props.readOnly) return
  const openTestAfterSave = Boolean(
    options && typeof options === 'object' && 'openTestAfterSave' in options && options.openTestAfterSave,
  )
  if (!accountForm.name.trim() || !accountForm.platform || !accountForm.type) {
    appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidInput'))
    return
  }

  const creds = buildCredentialsPayload()
  if (creds === null) return

  if (!editingAccount.value && Object.keys(creds).length === 0) {
    appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidInput'))
    return
  }

  const modelMapping = buildModelMappingPayload()

  let balanceAlertPayload: Record<string, unknown> | undefined
  if (
    accountForm.type === 'apikey' &&
    (accountForm.upstream_balance_alert.enabled || (editingAccount.value && initialHadBalanceAlert.value))
  ) {
    const cfg = accountForm.upstream_balance_alert
    const notifyEmail = cfg.notify_email !== false
    const notifyBark = cfg.notify_bark !== false
    if (cfg.enabled) {
      if (
        cfg.threshold == null ||
        !Number.isFinite(cfg.threshold) ||
        cfg.threshold < 0 ||
        cfg.threshold > 10000000
      ) {
        appStore.showError(t('subsiteAdmin.selfOperated.accounts.balanceAlert.thresholdRequired'))
        return
      }
      if (!notifyEmail && !notifyBark) {
        appStore.showError(t('subsiteAdmin.selfOperated.accounts.balanceAlert.channelRequired'))
        return
      }
    }
    balanceAlertPayload = {
      enabled: cfg.enabled,
      cooldown_minutes:
        typeof cfg.cooldown_minutes === 'number' && Number.isFinite(cfg.cooldown_minutes)
          ? Math.max(5, Math.min(10080, Math.round(cfg.cooldown_minutes)))
          : 60,
      notify_email: notifyEmail,
      notify_bark: notifyBark,
    }
    if (cfg.threshold != null && Number.isFinite(cfg.threshold) && cfg.threshold >= 0) {
      balanceAlertPayload.threshold = cfg.threshold
    }
    if (Array.isArray(cfg.custom_emails) && cfg.custom_emails.length > 0) {
      balanceAlertPayload.custom_emails = cfg.custom_emails
    }
  }

  savingAccount.value = true
  try {
    let createdAccount: SubsiteSelfOperatedAccount | null = null
    if (editingAccount.value) {
      const probeChanged =
        accountForm.type === 'apikey' &&
        (accountForm.upstream_billing_probe_enabled !== initialEditProbeEnabled.value ||
          accountForm.upstream_billing_rate_sync_enabled !== initialEditRateSyncEnabled.value)
      let updateExtra: Record<string, unknown> | undefined
      if (balanceAlertPayload) {
        const preservedExtra: Record<string, unknown> = { ...(editingAccount.value.extra ?? {}) }
        delete preservedExtra.upstream_billing_probe
        delete preservedExtra.upstream_billing_probe_enabled
        delete preservedExtra.upstream_billing_rate_sync_enabled
        delete preservedExtra.upstream_balance_alert_state
        updateExtra = {
          ...preservedExtra,
          upstream_balance_alert: balanceAlertPayload,
        }
      }
      await subsiteAdminAPI.updateSelfOperatedAccount(editingAccount.value.id, {
        name: accountForm.name.trim(),
        type: accountForm.type,
        ...(Object.keys(creds).length > 0 ? { credentials: creds } : {}),
        ...(isModelMappingDirty() ? { model_mapping: modelMapping } : {}),
        ...(updateExtra ? { extra: updateExtra } : {}),
        concurrency: accountForm.concurrency,
        priority: accountForm.priority,
        ...(effectiveAccountRateSyncLocked.value
          ? {}
          : { rate_multiplier: accountForm.rate_multiplier }),
        ...(probeChanged
          ? {
              probe_enabled: accountForm.upstream_billing_probe_enabled,
              rate_sync_enabled: accountForm.upstream_billing_rate_sync_enabled,
            }
          : {}),
        notes: accountForm.notes.trim() || null,
        schedulable: accountForm.schedulable,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.saveSuccess'))
    } else {
      createdAccount = await subsiteAdminAPI.createSelfOperatedAccount({
        name: accountForm.name.trim(),
        platform: accountForm.platform,
        type: accountForm.type,
        credentials: creds,
        ...(Object.keys(modelMapping).length > 0 ? { model_mapping: modelMapping } : {}),
        ...(balanceAlertPayload ? { extra: { upstream_balance_alert: balanceAlertPayload } } : {}),
        concurrency: accountForm.concurrency,
        priority: accountForm.priority,
        rate_multiplier: accountForm.rate_multiplier,
        ...(accountForm.type === 'apikey'
          ? {
              probe_enabled: accountForm.upstream_billing_probe_enabled,
              rate_sync_enabled: accountForm.upstream_billing_rate_sync_enabled,
            }
          : {}),
        notes: accountForm.notes.trim() || null,
      })
      lastCreatedAccount.value = createdAccount
      appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.createSuccess'))
    }
    accountDialogOpen.value = false
    await loadAccounts()
    if (openTestAfterSave && createdAccount) {
      openTestAccount(createdAccount)
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingAccount.value = false
  }
}

async function openBatchEditAccountsDialog() {
  if (props.readOnly || accountSelection.selectedCount.value === 0) return
  batchEditForm.applyRateMultiplier = false
  batchEditForm.rate_multiplier = 1
  batchEditForm.applyConcurrency = false
  batchEditForm.concurrency = 10
  batchEditForm.applyPriority = false
  batchEditForm.priority = 50
  batchEditForm.applySchedulable = false
  batchEditForm.schedulable = true
  batchEditForm.applyGroupIds = false
  batchEditForm.group_ids = []
  batchEditDialogOpen.value = true
  try {
    batchEditGroupsPool.value = await fetchPaginatedItems(
      (page, page_size) => subsiteAdminAPI.listSelfOperatedGroups({ page, page_size }),
      200,
      1000,
    )
  } catch {
    batchEditGroupsPool.value = groups.value
  }
}

async function handleSubmitBatchEditAccounts() {
  if (props.readOnly || accountSelection.selectedCount.value === 0 || !hasAnyBatchEditFieldSelected.value) {
    return
  }
  const updates: {
    rate_multiplier?: number
    concurrency?: number
    priority?: number
    schedulable?: boolean
    group_ids?: number[]
  } = {}
  if (batchEditForm.applyRateMultiplier) {
    const rate = Number(batchEditForm.rate_multiplier)
    if (!Number.isFinite(rate) || rate <= 0) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.rate_multiplier = rate
  }
  if (batchEditForm.applyConcurrency) {
    const concurrency = Number(batchEditForm.concurrency)
    if (!Number.isInteger(concurrency) || concurrency < 1) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.concurrency = concurrency
  }
  if (batchEditForm.applyPriority) {
    const priority = Number(batchEditForm.priority)
    if (!Number.isInteger(priority)) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.priority = priority
  }
  if (batchEditForm.applySchedulable) {
    updates.schedulable = Boolean(batchEditForm.schedulable)
  }
  if (batchEditForm.applyGroupIds) {
    updates.group_ids = batchEditForm.group_ids.map(Number)
  }
  batchRunning.value = true
  try {
    const result = await subsiteAdminAPI.batchSelfOperatedAccounts({
      ids: accountSelection.selectedIds.value,
      action: 'batch_update',
      updates,
    })
    batchEditDialogOpen.value = false
    notifySubsiteBatchResult(result, appStore, t)
    if (result.success_ids.length > 0) {
      accountSelection.removeMany(result.success_ids)
    }
    await Promise.all([loadAccounts(), groupsLoaded.value ? loadGroups() : Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

async function handleToggleAccountStatus(account: SubsiteSelfOperatedAccount, nextActive: boolean) {
  if (props.readOnly) return
  try {
    await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      status: nextActive ? 'active' : 'disabled',
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function handleToggleAccountSchedulable(account: SubsiteSelfOperatedAccount, nextSchedulable: boolean) {
  if (props.readOnly) return
  try {
    await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      schedulable: nextSchedulable,
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function confirmDeleteAccount() {
  if (!pendingDeleteAccount.value || props.readOnly) return
  const target = pendingDeleteAccount.value
  pendingDeleteAccount.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedAccount(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.deleteSuccess'))
    await Promise.all([loadAccounts(), groupsLoaded.value ? loadGroups() : Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function handleDuplicateGroup(group: SubsiteSelfOperatedGroup) {
  if (props.readOnly || duplicatingGroupIds.has(group.id)) return
  duplicatingGroupIds.add(group.id)
  try {
    const created = await subsiteAdminAPI.duplicateSelfOperatedGroup(group.id)
    appStore.showSuccess(
      t('subsiteAdmin.selfOperated.groups.duplicateSuccess', { name: created.name }),
    )
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    duplicatingGroupIds.delete(group.id)
  }
}

async function handleDuplicateAccount(account: SubsiteSelfOperatedAccount) {
  if (props.readOnly || duplicatingAccountIds.has(account.id)) return
  duplicatingAccountIds.add(account.id)
  try {
    const created = await subsiteAdminAPI.duplicateSelfOperatedAccount(account.id)
    appStore.showSuccess(
      t('subsiteAdmin.selfOperated.accounts.duplicateSuccess', { name: created.name }),
    )
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    duplicatingAccountIds.delete(account.id)
  }
}

function requestGroupBatch(
  action: SubsiteSelfOperatedGroupBatchAction,
  fundingMode?: SubsiteSelfOperatedFundingMode,
) {
  const count = groupSelection.selectedCount.value
  if (count === 0 || props.readOnly) return
  if (action === 'enable') {
    pendingBatchConfirm.value = {
      scope: 'groups',
      groupAction: action,
      title: t('subsiteAdmin.batch.confirmEnableTitle'),
      message: t('subsiteAdmin.batch.confirmEnableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.enable'),
    }
    return
  }
  if (action === 'disable') {
    pendingBatchConfirm.value = {
      scope: 'groups',
      groupAction: action,
      title: t('subsiteAdmin.batch.confirmDisableTitle'),
      message: t('subsiteAdmin.batch.confirmDisableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.disable'),
    }
    return
  }
  if (action === 'funding_mode' && fundingMode) {
    pendingBatchConfirm.value = {
      scope: 'groups',
      groupAction: action,
      fundingMode,
      title: t('subsiteAdmin.batch.confirmFundingModeTitle'),
      message: t('subsiteAdmin.batch.confirmFundingModeMessage', {
        count,
        mode: fundingModeLabel(fundingMode),
      }),
      confirmText: t('common.confirm'),
    }
    return
  }
  pendingBatchConfirm.value = {
    scope: 'groups',
    groupAction: 'delete',
    title: t('subsiteAdmin.batch.confirmDeleteTitle'),
    message: t('subsiteAdmin.batch.confirmDeleteMessage', { count }),
    confirmText: t('common.delete'),
    danger: true,
  }
}

function requestAccountBatch(
  action: SubsiteSelfOperatedAccountBatchAction,
  schedulable?: boolean,
) {
  const count = accountSelection.selectedCount.value
  if (count === 0 || props.readOnly) return
  if (action === 'enable') {
    pendingBatchConfirm.value = {
      scope: 'accounts',
      accountAction: action,
      title: t('subsiteAdmin.batch.confirmEnableTitle'),
      message: t('subsiteAdmin.batch.confirmEnableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.enable'),
    }
    return
  }
  if (action === 'disable') {
    pendingBatchConfirm.value = {
      scope: 'accounts',
      accountAction: action,
      title: t('subsiteAdmin.batch.confirmDisableTitle'),
      message: t('subsiteAdmin.batch.confirmDisableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.disable'),
    }
    return
  }
  if (action === 'set_schedulable') {
    pendingBatchConfirm.value = {
      scope: 'accounts',
      accountAction: action,
      schedulable,
      title: t('subsiteAdmin.batch.confirmSchedulableTitle'),
      message: t('subsiteAdmin.batch.confirmSchedulableMessage', {
        count,
        state: schedulable
          ? t('subsiteAdmin.selfOperated.accounts.schedulableOn')
          : t('subsiteAdmin.selfOperated.accounts.schedulableOff'),
      }),
      confirmText: t('common.confirm'),
    }
    return
  }
  if (action === 'clear_error') {
    pendingBatchConfirm.value = {
      scope: 'accounts',
      accountAction: action,
      title: t('subsiteAdmin.batch.confirmClearErrorTitle'),
      message: t('subsiteAdmin.batch.confirmClearErrorMessage', { count }),
      confirmText: t('subsiteAdmin.batch.clearError'),
    }
    return
  }
  pendingBatchConfirm.value = {
    scope: 'accounts',
    accountAction: 'delete',
    title: t('subsiteAdmin.batch.confirmDeleteTitle'),
    message: t('subsiteAdmin.batch.confirmDeleteMessage', { count }),
    confirmText: t('common.delete'),
    danger: true,
  }
}

async function confirmBatchOperation() {
  const pending = pendingBatchConfirm.value
  if (!pending || props.readOnly) return
  pendingBatchConfirm.value = null
  batchRunning.value = true
  try {
    if (pending.scope === 'groups' && pending.groupAction) {
      const ids = groupSelection.selectedIds.value
      const result = await subsiteAdminAPI.batchSelfOperatedGroups({
        ids,
        action: pending.groupAction,
        self_operated_funding_mode: pending.fundingMode,
      })
      notifySubsiteBatchResult(result, appStore, t)
      if (result.success_ids.length > 0) {
        groupSelection.removeMany(result.success_ids)
      }
      await Promise.all([loadGroups(), accountsLoaded.value ? loadAccounts() : Promise.resolve()])
      return
    }
    if (pending.scope === 'accounts' && pending.accountAction) {
      const ids = accountSelection.selectedIds.value
      const result = await subsiteAdminAPI.batchSelfOperatedAccounts({
        ids,
        action: pending.accountAction,
        schedulable: pending.schedulable,
      })
      notifySubsiteBatchResult(result, appStore, t)
      if (result.success_ids.length > 0) {
        accountSelection.removeMany(result.success_ids)
      }
      await Promise.all([loadAccounts(), groupsLoaded.value ? loadGroups() : Promise.resolve()])
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

onMounted(() => {
  upstreamBillingTimer = setInterval(() => {
    upstreamBillingNow.value = Date.now()
    void refreshUpstreamBillingRates()
  }, 30_000)
})

onUnmounted(() => {
  bindDialogRequestToken++
  accountsLoadSeq++
  invalidateUpstreamBillingPolls(false)
  if (groupsSearchTimer) {
    clearTimeout(groupsSearchTimer)
    groupsSearchTimer = null
  }
  if (accountsSearchTimer) {
    clearTimeout(accountsSearchTimer)
    accountsSearchTimer = null
  }
  if (upstreamBillingTimer) {
    clearInterval(upstreamBillingTimer)
    upstreamBillingTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
})
</script>

<template>
  <div class="space-y-5" data-testid="subsite-panel-self-operated">
    <!-- Segmented Switcher -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap gap-2">
        <UButton
          size="sm"
          :color="activeSubtab === 'groups' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'groups' ? 'solid' : 'outline'"
          icon="i-kubai-layers"
          :label="t('subsiteAdmin.selfOperated.subtabs.groups')"
          data-testid="self-operated-subtab-groups"
          @click="switchSubtab('groups')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'accounts' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'accounts' ? 'solid' : 'outline'"
          icon="i-kubai-server"
          :label="t('subsiteAdmin.selfOperated.subtabs.accounts')"
          data-testid="self-operated-subtab-accounts"
          @click="switchSubtab('accounts')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'channels' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'channels' ? 'solid' : 'outline'"
          icon="i-kubai-sliders"
          :label="t('subsiteAdmin.selfOperated.subtabs.channels')"
          data-testid="self-operated-subtab-channels"
          @click="switchSubtab('channels')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'monitor' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'monitor' ? 'solid' : 'outline'"
          icon="i-kubai-activity"
          :label="t('subsiteAdmin.selfOperated.subtabs.monitor')"
          data-testid="self-operated-subtab-monitor"
          @click="switchSubtab('monitor')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'proxies' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'proxies' ? 'solid' : 'outline'"
          icon="i-kubai-globe"
          :label="t('subsiteAdmin.selfOperated.subtabs.proxies')"
          data-testid="self-operated-subtab-proxies"
          @click="switchSubtab('proxies')"
        />
      </div>
    </div>

    <!-- ==================== SUBTAB A: SELF-OPERATED GROUPS ==================== -->
    <div v-if="activeSubtab === 'groups'" class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div class="flex items-center gap-1.5">
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.title') }}
            </h2>
            <HelpTooltip
              trigger="auto"
              :content="t('subsiteAdmin.selfOperated.groups.description')"
              :aria-label="t('subsiteAdmin.selfOperated.groups.title')"
            />
          </div>
          <div class="flex flex-wrap items-center gap-2 sm:shrink-0">
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
              square
              :loading="groupsLoading"
              :disabled="groupsLoading"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              data-testid="refresh-self-operated-groups-btn"
              @click="() => loadGroups()"
            />
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-arrow-up-down"
              class="shrink-0 justify-center"
              :disabled="readOnly"
              :label="t('subsiteAdmin.pricing.sortOrder.button')"
              data-testid="open-self-operated-group-sort-btn"
              @click="openSortModal"
            />
            <UButton
              color="primary"
              icon="i-kubai-plus"
              class="flex-1 justify-center sm:flex-none sm:shrink-0"
              :disabled="readOnly"
              :label="t('subsiteAdmin.selfOperated.groups.createButton')"
              data-testid="open-create-self-operated-group-btn"
              @click="openCreateGroupDialog"
            />
          </div>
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
            icon="i-kubai-circle-check"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.enable')"
            data-testid="self-operated-groups-batch-enable"
            @click="requestGroupBatch('enable')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="subtle"
            icon="i-kubai-circle-pause"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.disable')"
            data-testid="self-operated-groups-batch-disable"
            @click="requestGroupBatch('disable')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-kubai-arrow-left-right"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only')"
            data-testid="self-operated-groups-batch-bonus"
            @click="requestGroupBatch('funding_mode', 'bonus_only')"
          />
          <UButton
            size="xs"
            color="primary"
            variant="outline"
            icon="i-kubai-arrow-left-right"
            :loading="batchRunning"
            :label="t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only')"
            data-testid="self-operated-groups-batch-balance"
            @click="requestGroupBatch('funding_mode', 'balance_only')"
          />
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-kubai-trash"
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
              <div v-if="row.ccs_preferred_model" class="mt-1">
                <UBadge
                  color="primary"
                  variant="subtle"
                  size="xs"
                  class="max-w-full font-mono"
                  :data-testid="`self-operated-group-ccs-preferred-model-badge-${row.id}`"
                >
                  {{ t('subsiteAdmin.pricing.ccsPreferredModelBadge', { model: row.ccs_preferred_model }) }}
                </UBadge>
              </div>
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
                icon="i-kubai-arrow-left-right"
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

          <template #cell-concurrency="{ row }">
            <div
              class="flex items-center gap-1.5 whitespace-nowrap"
              :data-testid="`self-operated-group-concurrency-${row.id}`"
            >
              <template v-if="typeof row.current_concurrency === 'number'">
                <UBadge
                  :color="row.current_concurrency > 0 ? 'primary' : 'neutral'"
                  variant="subtle"
                  size="sm"
                  class="gap-1.5 font-mono tabular-nums"
                  :title="t('subsiteAdmin.selfOperated.groups.concurrencyCapacityHint', {
                    current: row.current_concurrency,
                    max: row.max_concurrency ?? 0,
                  })"
                >
                  <span
                    class="size-1.5 shrink-0 rounded-full"
                    :class="row.current_concurrency > 0 ? 'bg-primary animate-pulse motion-reduce:animate-none' : 'bg-muted/60'"
                    aria-hidden="true"
                  />
                  <span>{{ row.current_concurrency }}</span>
                  <span v-if="typeof row.max_concurrency === 'number' && row.max_concurrency > 0" class="text-muted">
                    / {{ row.max_concurrency }}
                  </span>
                </UBadge>
              </template>
              <span
                v-else
                class="text-xs text-dimmed"
                :title="t('subsiteAdmin.selfOperated.groups.concurrencyUnavailable')"
              >--</span>
            </div>
          </template>

          <template #cell-quality_check="{ row }">
            <div
              v-if="row.quality_check_enabled === undefined"
              class="flex items-center gap-2"
              :title="t('subsiteAdmin.selfOperated.groups.qualityCheckHint')"
            >
              <USwitch
                :model-value="false"
                size="sm"
                disabled
                :data-testid="`toggle-self-operated-group-quality-${row.id}`"
              />
              <span class="text-xs text-dimmed">--</span>
            </div>
            <div v-else class="flex items-center gap-2" :title="t('subsiteAdmin.selfOperated.groups.qualityCheckHint')">
              <USwitch
                :model-value="row.quality_check_enabled"
                size="sm"
                :disabled="readOnly || togglingQualityGroupIds.has(row.id)"
                :data-testid="`toggle-self-operated-group-quality-${row.id}`"
                @update:model-value="(val: boolean) => handleToggleGroupQualityCheck(row, val)"
              />
              <span class="text-xs text-muted">
                {{ row.quality_check_enabled ? t('subsiteAdmin.selfOperated.groups.qualityCheckOn') : t('subsiteAdmin.selfOperated.groups.qualityCheckOff') }}
              </span>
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
                icon="i-kubai-link"
                :disabled="readOnly"
                :label="t('subsiteAdmin.selfOperated.groups.bindAccountsButton')"
                :data-testid="`bind-self-operated-group-accounts-${row.id}`"
                @click="openBindAccountsDialog(row)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-kubai-list-ordered"
                :disabled="readOnly || (row.account_count ?? 0) === 0"
                :title="t('subsiteAdmin.selfOperated.groups.autoPriorityHint')"
                :label="t('subsiteAdmin.selfOperated.groups.autoPriorityButton')"
                :data-testid="`auto-priority-self-operated-group-${row.id}`"
                @click="openAutoPriorityDialog(row)"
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
            <EmptyState icon="i-kubai-layers" :title="t('subsiteAdmin.selfOperated.groups.empty')" />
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
    <SubsiteSelfOperatedAccountsTab
      v-else-if="activeSubtab === 'accounts'"
      ref="accountsTabRef"
      :read-only="readOnly"
      :groups="groups"
      :groups-total="groupsTotal"
      @accounts-mutated="handleAccountsMutated"
    />

    <!-- ==================== SUBTAB C: SELF-OPERATED CHANNEL PRICING ==================== -->
    <div v-else-if="activeSubtab === 'channels'" class="surface-card overflow-hidden p-4 sm:p-5">
      <div class="mb-4 flex items-center gap-1.5">
        <h2 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.selfOperated.channels.title') }}
        </h2>
        <HelpTooltip
          trigger="auto"
          :content="t('subsiteAdmin.selfOperated.channels.description')"
          :aria-label="t('subsiteAdmin.selfOperated.channels.title')"
        />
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
      <div class="mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div class="flex items-center gap-1.5">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('subsiteAdmin.selfOperated.monitor.title') }}
          </h2>
          <HelpTooltip
            trigger="auto"
            :content="t('subsiteAdmin.selfOperated.monitor.description')"
            :aria-label="t('subsiteAdmin.selfOperated.monitor.title')"
          />
        </div>
        <div
          class="flex shrink-0 items-center justify-between gap-3 rounded-xl border border-default bg-elevated/50 px-3.5 py-2 sm:justify-start"
          data-testid="self-operated-monitor-customer-visible-card"
        >
          <div class="flex min-w-0 items-center gap-1">
            <span class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.monitor.customerVisibleLabel') }}
            </span>
            <HelpTooltip
              trigger="auto"
              :content="t('subsiteAdmin.selfOperated.monitor.customerVisibleHint')"
              :aria-label="t('subsiteAdmin.selfOperated.monitor.customerVisibleLabel')"
            />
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

    <!-- ==================== SUBTAB E: SELF-OPERATED STATIC PROXIES ==================== -->
    <SubsiteSelfOperatedProxiesTab
      v-else-if="activeSubtab === 'proxies'"
      ref="proxiesTabRef"
      :read-only="readOnly"
      @proxies-mutated="handleProxiesMutated"
    />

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
            v-model="groupForm.name"
            class="w-full"
            maxlength="100"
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
              v-model="groupForm.rate_multiplier_input"
              type="text"
              inputmode="decimal"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.groups.ratePlaceholder')"
              data-testid="self-operated-group-rate-input"
            />
            <p v-if="groupRateError" class="mt-1.5 text-xs text-error" data-testid="self-operated-group-rate-error">
              {{ groupRateError }}
            </p>
          </UFormField>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <HintFormField
            :label="t('subsiteAdmin.selfOperated.groups.fundingModeLabel')"
            :hint="
              groupForm.self_operated_funding_mode === 'bonus_only'
                ? t('subsiteAdmin.selfOperated.groups.fundingModeHints.bonus_only')
                : t('subsiteAdmin.selfOperated.groups.fundingModeHints.balance_only')
            "
            hint-width-class="w-72"
            required
          >
            <Select
              v-model="groupForm.self_operated_funding_mode"
              :options="fundingModeSelectOptions"
              :searchable="false"
              data-testid="self-operated-group-mode-select"
            />
          </HintFormField>
          <HintFormField
            :label="t('subsiteAdmin.pricing.sortOrder.fieldLabel')"
            :hint="t('subsiteAdmin.pricing.sortOrder.fieldHint')"
          >
            <UInput
              v-model="groupForm.sort_order_input"
              type="number"
              min="0"
              max="1000000"
              step="1"
              class="w-full"
              placeholder="0"
              data-testid="self-operated-group-sort-order-input"
            />
          </HintFormField>
        </div>

        <UFormField :label="t('subsiteAdmin.selfOperated.groups.descriptionLabel')">
          <UTextarea
            v-model="groupForm.description"
            :rows="2"
            class="w-full"
            maxlength="500"
            data-testid="self-operated-group-description-input"
            :placeholder="t('subsiteAdmin.selfOperated.groups.descriptionPlaceholder')"
          />
        </UFormField>

        <HintFormField
          :label="t('subsiteAdmin.selfOperated.groups.ccsPreferredModelLabel')"
          :hint="t('subsiteAdmin.selfOperated.groups.ccsPreferredModelHint')"
        >
          <div class="space-y-2">
            <div class="flex items-center gap-2">
              <UInput
                v-model="groupForm.ccs_preferred_model"
                class="min-w-0 flex-1 font-mono"
                maxlength="128"
                data-testid="self-operated-group-ccs-preferred-model-input"
                :placeholder="t('subsiteAdmin.selfOperated.groups.ccsPreferredModelPlaceholder')"
              />
              <UButton
                v-if="editingGroup && groupForm.ccs_preferred_model.trim()"
                type="button"
                size="sm"
                color="neutral"
                variant="subtle"
                :label="t('subsiteAdmin.pricing.ccsPreferredModelClear')"
                data-testid="self-operated-group-ccs-preferred-model-clear"
                @click="groupForm.ccs_preferred_model = ''"
              />
            </div>
            <div
              v-if="editingGroup && ccsModelCandidates.length > 0"
              class="space-y-1.5 rounded-lg border border-default bg-default/70 p-2.5"
              data-testid="self-operated-group-ccs-preferred-model-picker"
            >
              <span class="block text-[11px] font-medium text-muted">
                {{ t('subsiteAdmin.pricing.ccsPreferredModelQuickPickLabel') }}
              </span>
              <div class="flex max-h-28 flex-wrap gap-1.5 overflow-y-auto pr-1">
                <button
                  v-for="candidate in ccsModelCandidates"
                  :key="candidate"
                  type="button"
                  class="inline-flex items-center rounded-md border px-2 py-0.5 font-mono text-xs transition-colors"
                  :class="
                    groupForm.ccs_preferred_model.trim() === candidate
                      ? 'border-primary/50 bg-primary/15 text-primary'
                      : 'border-default bg-elevated/60 text-default hover:border-primary/40 hover:text-highlighted'
                  "
                  :data-testid="`self-operated-pick-ccs-preferred-model-${candidate}`"
                  @click="groupForm.ccs_preferred_model = candidate"
                >
                  {{ candidate }}
                </button>
              </div>
            </div>
          </div>
        </HintFormField>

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

        <HintFormField
          :label="
            groupForm.platform === 'gemini'
              ? t('subsiteAdmin.selfOperated.groups.geminiSearchPricePer1kLabel')
              : t('subsiteAdmin.selfOperated.groups.searchPricePer1kLabel')
          "
          :hint="
            groupForm.platform === 'gemini'
              ? t('subsiteAdmin.selfOperated.groups.geminiSearchPricePer1kHint')
              : t('subsiteAdmin.selfOperated.groups.searchPricePer1kHint')
          "
          hint-width-class="w-72"
        >
          <UInput
            v-model="groupForm.search_price_per_1k"
            type="number"
            min="0"
            max="999999"
            step="any"
            class="w-full"
            :placeholder="
              groupForm.platform === 'gemini'
                ? t('subsiteAdmin.selfOperated.groups.geminiSearchPricePer1kPlaceholder')
                : t('subsiteAdmin.selfOperated.groups.searchPricePer1kPlaceholder')
            "
            data-testid="self-operated-group-search-price-input"
          />
          <p
            v-if="searchPriceError"
            class="mt-1.5 text-xs text-error"
            data-testid="self-operated-group-search-price-error"
          >
            {{ searchPriceError }}
          </p>
        </HintFormField>

        <div class="flex items-center gap-1.5 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5">
          <UCheckbox
            v-model="groupForm.long_context_pricing_enabled"
            :label="t('subsiteAdmin.selfOperated.groups.longContextPricingLabel')"
            data-testid="self-operated-group-long-context-checkbox"
          />
          <HelpTooltip
            trigger="auto"
            width-class="w-72"
            :content="t('subsiteAdmin.selfOperated.groups.longContextPricingHint')"
            :aria-label="t('subsiteAdmin.selfOperated.groups.longContextPricingLabel')"
          />
        </div>

        <div class="space-y-2 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5">
          <div class="flex items-center justify-between gap-4">
            <div class="flex min-w-0 flex-1 items-center gap-1">
              <span class="text-sm font-medium text-default">
                {{ t('subsiteAdmin.selfOperated.groups.autoPriorityByRateLabel') }}
              </span>
              <HelpTooltip
                trigger="auto"
                width-class="w-72"
                :content="t('subsiteAdmin.selfOperated.groups.autoPriorityByRateHint')"
                :aria-label="t('subsiteAdmin.selfOperated.groups.autoPriorityByRateLabel')"
              />
            </div>
            <USwitch
              v-model="groupForm.auto_priority_by_rate_enabled"
              :aria-label="t('subsiteAdmin.selfOperated.groups.autoPriorityByRateLabel')"
              :disabled="savingGroup"
              class="shrink-0"
              data-testid="self-operated-group-auto-priority-switch"
            />
          </div>
          <p
            v-if="groupForm.auto_priority_by_rate_enabled"
            class="flex items-start gap-1.5 text-xs leading-relaxed text-warning"
            data-testid="self-operated-group-auto-priority-warning"
          >
            <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-3.5 shrink-0" />
            <span>{{ t('subsiteAdmin.selfOperated.groups.autoPriorityByRateSharedWarning') }}</span>
          </p>
        </div>

        <div class="flex items-center justify-between gap-4 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5">
          <div class="flex min-w-0 flex-1 items-center gap-1">
            <span class="text-sm font-medium text-default">
              {{ t('subsiteAdmin.selfOperated.groups.crossProtocolConversionLabel') }}
            </span>
            <HelpTooltip
              trigger="auto"
              width-class="w-72"
              :content="t('subsiteAdmin.selfOperated.groups.crossProtocolConversionHint')"
              :aria-label="t('subsiteAdmin.selfOperated.groups.crossProtocolConversionLabel')"
            />
          </div>
          <USwitch
            v-model="groupForm.cross_protocol_conversion_enabled"
            :aria-label="t('subsiteAdmin.selfOperated.groups.crossProtocolConversionLabel')"
            :disabled="savingGroup"
            class="shrink-0"
            data-testid="self-operated-group-cross-protocol-switch"
          />
        </div>

        <div
          v-if="groupForm.platform === 'openai'"
          class="flex items-center justify-between gap-4 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5"
        >
          <div class="flex min-w-0 flex-1 items-center gap-1">
            <span class="text-sm font-medium text-default">
              {{ t('subsiteAdmin.selfOperated.groups.allowMessagesDispatchLabel') }}
            </span>
            <HelpTooltip
              trigger="auto"
              width-class="w-72"
              :content="t('subsiteAdmin.selfOperated.groups.allowMessagesDispatchHint')"
              :aria-label="t('subsiteAdmin.selfOperated.groups.allowMessagesDispatchLabel')"
            />
          </div>
          <USwitch
            v-model="groupForm.allow_messages_dispatch"
            :aria-label="t('subsiteAdmin.selfOperated.groups.allowMessagesDispatchLabel')"
            :disabled="savingGroup"
            class="shrink-0"
            data-testid="self-operated-group-allow-messages-dispatch-switch"
          />
        </div>

        <SubsiteGroupMediaPricingSection
          v-model="groupForm.media_pricing"
          :platform="groupForm.platform"
        />

        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-muted/20 px-3.5 py-2.5">
          <div class="flex min-w-0 flex-1 items-center gap-1">
            <p class="text-xs font-medium text-highlighted">
              {{
                isDomesticChannelPlatform(groupForm.platform)
                  ? t('subsiteAdmin.selfOperated.groups.domesticPricingHintTitle')
                  : t('subsiteAdmin.selfOperated.groups.timePricingHintTitle')
              }}
            </p>
            <HelpTooltip
              trigger="auto"
              width-class="w-72"
              :content="
                isDomesticChannelPlatform(groupForm.platform)
                  ? t('subsiteAdmin.selfOperated.groups.domesticPricingHintDesc')
                  : t('subsiteAdmin.selfOperated.groups.timePricingHintDesc')
              "
              :aria-label="
                isDomesticChannelPlatform(groupForm.platform)
                  ? t('subsiteAdmin.selfOperated.groups.domesticPricingHintTitle')
                  : t('subsiteAdmin.selfOperated.groups.timePricingHintTitle')
              "
            />
          </div>
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            icon="i-kubai-clock"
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
            :disabled="savingGroup || Boolean(groupRateError) || Boolean(searchPriceError)"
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
      :help="bindingGroup ? t('subsiteAdmin.selfOperated.groups.bindAccountsHint', { platform: bindingGroup.platform }) : undefined"
      @close="closeBindAccountsDialog"
    >
      <div v-if="bindingGroup" class="space-y-3">
        <UAlert
          v-if="selectedLossRiskCount > 0"
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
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

    <!-- Auto-Priority Modal -->
    <GroupAutoPriorityModal
      v-if="Boolean(autoPriorityGroup)"
      :show="Boolean(autoPriorityGroup)"
      :group-id="autoPriorityGroup?.id ?? null"
      :group-name="autoPriorityGroup?.name"
      :auto-sync-enabled="Boolean(autoPriorityGroup?.auto_priority_by_rate_enabled)"
      :preview-fn="subsiteAdminAPI.previewSelfOperatedGroupAutoPriority"
      :apply-fn="subsiteAdminAPI.autoConfigureSelfOperatedGroupPriority"
      :update-auto-sync-fn="handleToggleSelfOperatedAutoPrioritySync"
      :extract-error="(err, fallback) => extractSubsiteErrorMessage(err, fallback, t)"
      @close="autoPriorityGroup = null"
      @applied="handleAutoPriorityApplied"
    />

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
      :show="Boolean(pendingBatchConfirm)"
      :title="pendingBatchConfirm?.title ?? ''"
      :message="pendingBatchConfirm?.message ?? ''"
      :confirm-text="pendingBatchConfirm?.confirmText ?? t('common.confirm')"
      :cancel-text="t('common.cancel')"
      :danger="Boolean(pendingBatchConfirm?.danger)"
      @cancel="pendingBatchConfirm = null"
      @confirm="confirmBatchOperation"
    />
    <SubsiteGroupSortModal
      :show="sortModalOpen"
      :initial-platform="groupsQuery.platform"
      @close="sortModalOpen = false"
      @saved="handleGroupSortSaved"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import ChannelManagementPanel from '@/components/admin/channel/ChannelManagementPanel.vue'
import type { ChannelsAdapter } from '@/components/admin/channel/channelAdapter'
import { isDomesticChannelPlatform } from '@/components/admin/channel/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import GroupAutoPriorityModal from '@/components/common/GroupAutoPriorityModal.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import MonitorDashboardPanel from '@/features/channel-monitor-v2/MonitorDashboardPanel.vue'
import SubsiteBatchBar from './SubsiteBatchBar.vue'
import SubsiteGroupMediaPricingSection, {
  type SubsiteGroupMediaPricingForm,
} from './SubsiteGroupMediaPricingSection.vue'
import SubsiteGroupSortModal from './SubsiteGroupSortModal.vue'
import SubsiteSelfOperatedAccountsTab from './SubsiteSelfOperatedAccountsTab.vue'
import SubsiteSelfOperatedProxiesTab from './SubsiteSelfOperatedProxiesTab.vue'
import type { Column } from '@/components/common/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import type { GroupPlatform } from '@/types'
import { formatMultiplier } from '@/utils/formatters'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteRate, toGroupPlatform } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteSelfOperatedAccount,
  type SubsiteSelfOperatedFundingMode,
  type SubsiteSelfOperatedGroup,
  type SubsiteSelfOperatedGroupBatchAction,
} from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})

const emit = defineEmits<{
  updated: []
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

type SelfOperatedSubtab = 'groups' | 'accounts' | 'channels' | 'monitor' | 'proxies'
const activeSubtab = ref<SelfOperatedSubtab>('groups')
const groupsLoaded = ref(false)
const groupsLoading = ref(false)
const savingGroup = ref(false)
const bindingAccountsLoading = ref(false)
const savingBindings = ref(false)

const accountsTabRef = ref<InstanceType<typeof SubsiteSelfOperatedAccountsTab> | null>(null)
const pendingAccountsFilter = ref<{
  group?: string
  status?: string
  search?: string
  has_upstream_balance?: boolean
  upstream_host?: string
} | null>(null)
const channelsPanelRef = ref<InstanceType<typeof ChannelManagementPanel> | null>(null)
const monitorPanelRef = ref<InstanceType<typeof MonitorDashboardPanel> | null>(null)
const proxiesTabRef = ref<InstanceType<typeof SubsiteSelfOperatedProxiesTab> | null>(null)
const showSelfOperatedMonitorToCustomers = ref(true)
const monitorCustomerVisibilityLoaded = ref(false)
const savingMonitorCustomerVisibility = ref(false)
let monitorCustomerVisibilitySeq = 0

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
  getDomesticPricingBatch: (req) => subsiteAdminAPI.getSelfOperatedChannelDomesticPricingBatch(req),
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

const groupsQuery = reactive({
  page: 1,
  page_size: 20,
  platform: '',
  status: '',
  search: '',
})

let groupsSearchTimer: ReturnType<typeof setTimeout> | null = null

function createEmptyGroupMediaPricing(platform = 'anthropic'): SubsiteGroupMediaPricingForm {
  return {
    allow_image_generation: platform === 'grok',
    allow_batch_image_generation: false,
    image_rate_independent: false,
    image_rate_multiplier: '1',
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
    allow_image_generation: Boolean(group.allow_image_generation),
    allow_batch_image_generation: Boolean(group.allow_batch_image_generation),
    image_rate_independent: Boolean(group.image_rate_independent),
    image_rate_multiplier:
      group.image_rate_multiplier != null && Number.isFinite(Number(group.image_rate_multiplier))
        ? String(group.image_rate_multiplier)
        : '1',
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
const sortModalOpen = ref(false)
const editingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const editingGroupHasSortOrder = ref(false)
const initialGroupSortOrderInput = ref('0')
const ccsModelCandidates = ref<string[]>([])
let ccsModelCandidatesSeq = 0

function normalizeModelCandidates(raw: unknown): string[] {
  if (!Array.isArray(raw)) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of raw) {
    const trimmed = String(item ?? '').trim()
    if (!trimmed) continue
    const key = trimmed.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    out.push(trimmed)
  }
  return out
}

function resetCcsModelCandidates() {
  ccsModelCandidatesSeq++
  ccsModelCandidates.value = []
}

async function loadCcsModelCandidates(groupId: number) {
  const reqSeq = ++ccsModelCandidatesSeq
  ccsModelCandidates.value = []
  if (typeof subsiteAdminAPI.listGroupModels !== 'function') {
    return
  }
  try {
    const res = await subsiteAdminAPI.listGroupModels(groupId)
    if (reqSeq !== ccsModelCandidatesSeq) return
    ccsModelCandidates.value = normalizeModelCandidates(res?.models)
  } catch {
    if (reqSeq !== ccsModelCandidatesSeq) return
    ccsModelCandidates.value = []
  }
}

watch(groupDialogOpen, (open) => {
  if (!open) {
    resetCcsModelCandidates()
  }
})
const groupForm = reactive({
  name: '',
  description: '',
  ccs_preferred_model: '',
  platform: 'anthropic',
  rate_multiplier_input: '1',
  sort_order_input: '0',
  is_exclusive: false,
  self_operated_funding_mode: 'bonus_only' as SubsiteSelfOperatedFundingMode,
  daily_limit_usd: '',
  weekly_limit_usd: '',
  monthly_limit_usd: '',
  search_price_per_1k: '',
  long_context_pricing_enabled: false,
  auto_priority_by_rate_enabled: false,
  cross_protocol_conversion_enabled: false,
  allow_messages_dispatch: false,
  media_pricing: createEmptyGroupMediaPricing(),
})

const parsedGroupRateMultiplier = computed<number | null>(() => {
  const raw = String(groupForm.rate_multiplier_input ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})

const groupRateError = computed<string>(() => {
  const val = parsedGroupRateMultiplier.value
  if (val === null || val < 0.0001 || val > 999999) {
    return t('subsiteAdmin.selfOperated.groups.invalidInput')
  }
  return ''
})

const parsedSearchPricePer1k = computed(() =>
  parseOptionalMediaPrice(groupForm.search_price_per_1k),
)

const searchPriceError = computed<string>(() =>
  parsedSearchPricePer1k.value.valid
    ? ''
    : t('subsiteAdmin.selfOperated.groups.invalidSearchPrice'),
)

watch(
  () => groupForm.platform,
  (nextPlatform) => {
    if (nextPlatform !== 'openai') {
      groupForm.allow_messages_dispatch = false
    }
    if (!editingGroup.value && nextPlatform === 'grok') {
      groupForm.media_pricing = {
        ...groupForm.media_pricing,
        allow_image_generation: true,
        allow_batch_image_generation: false,
      }
      return
    }
    if (nextPlatform !== 'gemini' && groupForm.media_pricing.allow_batch_image_generation) {
      groupForm.media_pricing = {
        ...groupForm.media_pricing,
        allow_batch_image_generation: false,
      }
    }
  },
)

const pendingModeSwitch = ref<{
  group: SubsiteSelfOperatedGroup
  nextMode: SubsiteSelfOperatedFundingMode
} | null>(null)
const pendingDeleteGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const autoPriorityGroup = ref<SubsiteSelfOperatedGroup | null>(null)

function openAutoPriorityDialog(group: SubsiteSelfOperatedGroup) {
  if (props.readOnly) return
  autoPriorityGroup.value = group
}

async function handleAutoPriorityApplied() {
  emit('updated')
  await Promise.all([loadGroups(), accountsTabRef.value?.refresh?.() ?? Promise.resolve()])
}

async function handleGroupSortSaved() {
  emit('updated')
  await loadGroups()
}

async function handleToggleSelfOperatedAutoPrioritySync(
  groupId: number,
  enabled: boolean,
): Promise<boolean> {
  const updated = await subsiteAdminAPI.updateSelfOperatedGroup(groupId, {
    auto_priority_by_rate_enabled: enabled,
  })
  const nextValue = Boolean(updated?.auto_priority_by_rate_enabled ?? enabled)
  groups.value = groups.value.map((item) =>
    item.id === groupId
      ? { ...item, auto_priority_by_rate_enabled: nextValue }
      : item,
  )
  if (autoPriorityGroup.value?.id === groupId) {
    autoPriorityGroup.value = {
      ...autoPriorityGroup.value,
      auto_priority_by_rate_enabled: nextValue,
    }
  }
  emit('updated')
  return nextValue
}

const bindingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const bindableAccounts = ref<SubsiteSelfOperatedAccount[]>([])
const selectedBindAccountIds = ref<number[]>([])
const bindAccountSearch = ref('')
const bindAccountSort = ref<'default' | 'rate_asc' | 'rate_desc' | 'priority_desc'>('default')
const bindAccountMarginFilter = ref<'all' | 'safe' | 'loss_risk'>('all')
const bindingSelectionReady = ref(false)
let bindDialogRequestToken = 0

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
const batchRunning = ref(false)
const duplicatingGroupIds = reactive(new Set<number>())
const togglingQualityGroupIds = reactive(new Set<number>())

interface PendingSelfOperatedGroupBatchConfirm {
  groupAction: SubsiteSelfOperatedGroupBatchAction
  fundingMode?: SubsiteSelfOperatedFundingMode
  title: string
  message: string
  confirmText: string
  danger?: boolean
}
const pendingBatchConfirm = ref<PendingSelfOperatedGroupBatchConfirm | null>(null)

const concretePlatformSelectOptions = computed(() =>
  CONCRETE_PLATFORM_OPTIONS.map((opt) => ({ value: opt.value, label: opt.label })),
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
  { key: 'concurrency', label: t('subsiteAdmin.selfOperated.groups.columns.concurrency') },
  { key: 'quality_check', label: t('subsiteAdmin.selfOperated.groups.columns.qualityCheck') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.groups.columns.status') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.groups.columns.actions'), class: 'text-right' },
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

function handleAccountsMutated() {
  emit('updated')
  if (groupsLoaded.value) {
    void loadGroups()
  }
}

function handleProxiesMutated() {
  void accountsTabRef.value?.refreshProxies?.()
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
  if (saveFailed) {
    monitorCustomerVisibilityLoaded.value = false
    void loadMonitorCustomerVisibility(true)
  }
}

async function switchSubtab(next: SelfOperatedSubtab) {
  activeSubtab.value = next
  if (next === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (next === 'monitor') void loadMonitorCustomerVisibility()
  else if (next === 'proxies') await proxiesTabRef.value?.ensureLoaded?.()
}

async function openAccountsWithFilter(preset: {
  group?: string
  status?: string
  search?: string
  has_upstream_balance?: boolean
  upstream_host?: string
}) {
  activeSubtab.value = 'accounts'
  pendingAccountsFilter.value = preset
  await nextTick()
  if (accountsTabRef.value?.applyExternalFilter && pendingAccountsFilter.value === preset) {
    pendingAccountsFilter.value = null
    await accountsTabRef.value.applyExternalFilter(preset)
  }
}

watch(accountsTabRef, (tab) => {
  if (!tab || !pendingAccountsFilter.value || typeof tab.applyExternalFilter !== 'function') return
  const preset = pendingAccountsFilter.value
  pendingAccountsFilter.value = null
  void tab.applyExternalFilter(preset)
})

async function ensureLoaded() {
  if (activeSubtab.value === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (activeSubtab.value === 'accounts') await accountsTabRef.value?.ensureLoaded?.()
  else if (activeSubtab.value === 'proxies') await proxiesTabRef.value?.ensureLoaded?.()
}

async function refresh() {
  if (activeSubtab.value === 'groups') await loadGroups()
  else if (activeSubtab.value === 'accounts') await accountsTabRef.value?.refresh?.()
  else if (activeSubtab.value === 'channels') await channelsPanelRef.value?.refresh?.()
  else if (activeSubtab.value === 'monitor') await monitorPanelRef.value?.reload?.(false)
  else if (activeSubtab.value === 'proxies') await proxiesTabRef.value?.refresh?.()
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

function openSortModal() {
  if (props.readOnly) return
  sortModalOpen.value = true
}

function openCreateGroupDialog() {
  editingGroup.value = null
  resetCcsModelCandidates()
  groupForm.name = ''
  groupForm.description = ''
  groupForm.ccs_preferred_model = ''
  groupForm.platform = 'anthropic'
  groupForm.rate_multiplier_input = '1'
  groupForm.sort_order_input = '0'
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = 'bonus_only'
  groupForm.daily_limit_usd = ''
  groupForm.weekly_limit_usd = ''
  groupForm.monthly_limit_usd = ''
  groupForm.search_price_per_1k = ''
  groupForm.long_context_pricing_enabled = false
  groupForm.auto_priority_by_rate_enabled = false
  groupForm.cross_protocol_conversion_enabled = false
  groupForm.allow_messages_dispatch = false
  groupForm.media_pricing = createEmptyGroupMediaPricing('anthropic')
  groupDialogOpen.value = true
}

function openEditGroupDialog(group: SubsiteSelfOperatedGroup) {
  editingGroup.value = group
  editingGroupHasSortOrder.value = typeof group.sort_order === 'number' && Number.isFinite(group.sort_order)
  initialGroupSortOrderInput.value = String(group.sort_order ?? 0)
  groupForm.name = group.name
  groupForm.description = group.description || ''
  groupForm.ccs_preferred_model = group.ccs_preferred_model || ''
  groupForm.platform = group.platform
  groupForm.rate_multiplier_input = String(group.rate_multiplier)
  groupForm.sort_order_input = initialGroupSortOrderInput.value
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = group.self_operated_funding_mode || 'bonus_only'
  groupForm.daily_limit_usd = group.daily_limit_usd != null ? String(group.daily_limit_usd) : ''
  groupForm.weekly_limit_usd = group.weekly_limit_usd != null ? String(group.weekly_limit_usd) : ''
  groupForm.monthly_limit_usd = group.monthly_limit_usd != null ? String(group.monthly_limit_usd) : ''
  groupForm.search_price_per_1k =
    group.search_price_per_1k != null &&
    Number.isFinite(Number(group.search_price_per_1k)) &&
    Number(group.search_price_per_1k) >= 0
      ? String(group.search_price_per_1k)
      : ''
  groupForm.long_context_pricing_enabled = Boolean(group.long_context_pricing_enabled)
  groupForm.auto_priority_by_rate_enabled = Boolean(group.auto_priority_by_rate_enabled)
  groupForm.cross_protocol_conversion_enabled = Boolean(group.cross_protocol_conversion_enabled)
  groupForm.allow_messages_dispatch = Boolean(group.allow_messages_dispatch)
  groupForm.media_pricing = groupToMediaPricingForm(group)
  groupDialogOpen.value = true
  void loadCcsModelCandidates(group.id)
}

async function handleSaveGroup() {
  if (props.readOnly || savingGroup.value) return
  const rateMultiplier = parsedGroupRateMultiplier.value
  if (!groupForm.name.trim() || !groupForm.platform || rateMultiplier === null || rateMultiplier < 0.0001 || rateMultiplier > 999999) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }

  const imgRateRaw = String(groupForm.media_pricing.image_rate_multiplier ?? '').trim()
  const imgRateVal = imgRateRaw === '' ? 1 : Number(imgRateRaw)
  if (!Number.isFinite(imgRateVal) || imgRateVal < 0 || imgRateVal > 999999) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }
  const allowImageGeneration = Boolean(groupForm.media_pricing.allow_image_generation)
  const allowBatchImageGeneration =
    allowImageGeneration &&
    groupForm.platform === 'gemini' &&
    Boolean(groupForm.media_pricing.allow_batch_image_generation)
  const imageRateIndependent = Boolean(groupForm.media_pricing.image_rate_independent)

  const img1k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_1k)
  const img2k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_2k)
  const img4k = parseOptionalMediaPrice(groupForm.media_pricing.image_price_4k)
  const vid480 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_480p)
  const vid720 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_720p)
  const vid1080 = parseOptionalMediaPrice(groupForm.media_pricing.video_price_1080p)
  const vidModels = serializeGroupVideoModelPrices(groupForm.media_pricing.video_model_prices)
  const searchPricePer1k = parsedSearchPricePer1k.value
  if (!searchPricePer1k.valid) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidSearchPrice'))
    return
  }
  if (!img1k.valid || !img2k.valid || !img4k.valid || !vid480.valid || !vid720.valid || !vid1080.valid || !vidModels.valid) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }

  const mediaPayload = {
    allow_image_generation: allowImageGeneration,
    allow_batch_image_generation: allowBatchImageGeneration,
    image_rate_independent: imageRateIndependent,
    image_rate_multiplier: imgRateVal,
    image_price_1k: img1k.value,
    image_price_2k: img2k.value,
    image_price_4k: img4k.value,
    video_price_480p: vid480.value,
    video_price_720p: vid720.value,
    video_price_1080p: vid1080.value,
    video_model_prices: vidModels.value,
    search_price_per_1k: searchPricePer1k.value,
  }

  const rawSortStr = String(groupForm.sort_order_input ?? '').trim()
  const shouldSendSortOrder =
    !editingGroup.value ||
    editingGroupHasSortOrder.value ||
    rawSortStr !== initialGroupSortOrderInput.value
  const parsedSortOrder = rawSortStr === '' ? 0 : Number(rawSortStr)
  if (shouldSendSortOrder && (!Number.isInteger(parsedSortOrder) || parsedSortOrder < 0 || parsedSortOrder > 1000000)) {
    appStore.showError(t('subsiteAdmin.pricing.sortOrder.invalidInput'))
    return
  }

  savingGroup.value = true
  try {
    if (editingGroup.value) {
      await subsiteAdminAPI.updateSelfOperatedGroup(editingGroup.value.id, {
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        ccs_preferred_model: groupForm.ccs_preferred_model.trim(),
        rate_multiplier: rateMultiplier,
        ...(shouldSendSortOrder ? { sort_order: parsedSortOrder } : {}),
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
        long_context_pricing_enabled: Boolean(groupForm.long_context_pricing_enabled),
        auto_priority_by_rate_enabled: Boolean(groupForm.auto_priority_by_rate_enabled),
        cross_protocol_conversion_enabled: Boolean(groupForm.cross_protocol_conversion_enabled),
        allow_messages_dispatch:
          groupForm.platform === 'openai' && Boolean(groupForm.allow_messages_dispatch),
        ...mediaPayload,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.saveSuccess'))
    } else {
      await subsiteAdminAPI.createSelfOperatedGroup({
        name: groupForm.name.trim(),
        description: groupForm.description.trim(),
        ccs_preferred_model: groupForm.ccs_preferred_model.trim(),
        platform: groupForm.platform,
        rate_multiplier: rateMultiplier,
        sort_order: parsedSortOrder,
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
        long_context_pricing_enabled: Boolean(groupForm.long_context_pricing_enabled),
        auto_priority_by_rate_enabled: Boolean(groupForm.auto_priority_by_rate_enabled),
        cross_protocol_conversion_enabled: Boolean(groupForm.cross_protocol_conversion_enabled),
        allow_messages_dispatch:
          groupForm.platform === 'openai' && Boolean(groupForm.allow_messages_dispatch),
        ...mediaPayload,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.createSuccess'))
    }
    groupDialogOpen.value = false
    emit('updated')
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
    emit('updated')
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function handleToggleGroupQualityCheck(group: SubsiteSelfOperatedGroup, nextEnabled: boolean) {
  if (props.readOnly || group.quality_check_enabled === undefined || togglingQualityGroupIds.has(group.id)) return
  const prev = group.quality_check_enabled
  const applyQualityState = (value: boolean) => {
    const current = groups.value.find((item) => item.id === group.id)
    if (current) {
      current.quality_check_enabled = value
    } else {
      group.quality_check_enabled = value
    }
  }
  applyQualityState(nextEnabled)
  togglingQualityGroupIds.add(group.id)
  try {
    const saved = await subsiteAdminAPI.setSelfOperatedGroupQualityCheck(group.id, nextEnabled)
    const resolvedEnabled = typeof saved?.enabled === 'boolean' ? saved.enabled : nextEnabled
    applyQualityState(resolvedEnabled)
    emit('updated')
    appStore.showSuccess(
      resolvedEnabled
        ? t('subsiteAdmin.selfOperated.groups.qualityCheckUpdatedOn')
        : t('subsiteAdmin.selfOperated.groups.qualityCheckUpdatedOff'),
    )
  } catch (error) {
    applyQualityState(prev)
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    togglingQualityGroupIds.delete(group.id)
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
    emit('updated')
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
    emit('updated')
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
    emit('updated')
    await Promise.all([loadGroups(), accountsTabRef.value?.refresh?.() ?? Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingBindings.value = false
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
    emit('updated')
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    duplicatingGroupIds.delete(group.id)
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
      groupAction: action,
      title: t('subsiteAdmin.batch.confirmEnableTitle'),
      message: t('subsiteAdmin.batch.confirmEnableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.enable'),
    }
    return
  }
  if (action === 'disable') {
    pendingBatchConfirm.value = {
      groupAction: action,
      title: t('subsiteAdmin.batch.confirmDisableTitle'),
      message: t('subsiteAdmin.batch.confirmDisableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.disable'),
    }
    return
  }
  if (action === 'funding_mode' && fundingMode) {
    pendingBatchConfirm.value = {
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
    groupAction: 'delete',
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
    const ids = groupSelection.selectedIds.value
    const result = await subsiteAdminAPI.batchSelfOperatedGroups({
      ids,
      action: pending.groupAction,
      self_operated_funding_mode: pending.fundingMode,
    })
    notifySubsiteBatchResult(result, appStore, t)
    if (result.success_ids.length > 0) {
      groupSelection.removeMany(result.success_ids)
      emit('updated')
    }
    await Promise.all([loadGroups(), accountsTabRef.value?.refresh?.() ?? Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

onUnmounted(() => {
  bindDialogRequestToken++
  ccsModelCandidatesSeq++
  if (groupsSearchTimer) {
    clearTimeout(groupsSearchTimer)
    groupsSearchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
  switchSubtab,
  openAccountsWithFilter,
})
</script>

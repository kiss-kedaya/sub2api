<template>
  <AppLayout>
    <TablePageLayout class="groups-workspace">
      <template #filters>
        <AdminPageHeader
          class="groups-page-header"
          :title="t('admin.groups.title')"
          :description="t('admin.groups.description')"
        >
          <template #actions>
            <UButton
              icon="i-kubai-plus"
              data-tour="groups-create-btn"
              class="min-h-11 lg:min-h-8"
              @click="openCreateModal"
            >
              {{ t("admin.groups.createGroup") }}
            </UButton>
          </template>
        </AdminPageHeader>
        <PageToolbar>
          <SearchInput
            v-model="searchQuery"
            :placeholder="t('admin.groups.searchGroups')"
            class="w-full sm:w-52 xl:w-60 max-sm:[&_input]:min-h-11"
            @search="handleSearch"
            @submit="handleSearch"
          />
          <UButton
            class="max-sm:min-h-11 md:hidden"
            icon="i-kubai-filter"
            color="neutral"
            variant="outline"
            :aria-expanded="groupFiltersExpanded"
            :title="t('common.filter')"
            @click="groupFiltersExpanded = !groupFiltersExpanded"
          >
            {{ t("common.filter") }}
            <UBadge v-if="activeGroupFilterCount" color="primary" variant="subtle" size="sm">{{ activeGroupFilterCount }}</UBadge>
          </UButton>
          <div
            :class="[
              groupFiltersExpanded ? 'grid' : 'hidden',
              'w-full grid-cols-2 gap-2 max-[359px]:grid-cols-1 md:flex md:w-auto md:items-center',
            ]"
          >
            <Select
              v-model="filters.platform"
              :options="platformFilterOptions"
              :placeholder="t('admin.groups.allPlatforms')"
              class="md:w-32 lg:w-36"
              @change="handleFilterChange"
            />
            <Select
              v-model="filters.status"
              :options="statusOptions"
              :placeholder="t('admin.groups.allStatus')"
              class="md:w-28 lg:w-32"
              @change="handleFilterChange"
            />
            <Select
              v-if="!authStore.isSimpleMode"
              v-model="filters.is_exclusive"
              :options="exclusiveOptions"
              :placeholder="t('admin.groups.allGroups')"
              class="md:w-28 lg:w-32"
              @change="handleFilterChange"
            />
            <Select
              v-if="!authStore.isSimpleMode"
              v-model="filters.redact_upstream_errors"
              :options="redactUpstreamErrorsFilterOptions"
              :placeholder="t('admin.groups.redactUpstreamErrors.filterAll')"
              data-testid="groups-filter-redact-upstream-errors"
              class="md:w-36 lg:w-40"
              @change="handleFilterChange"
            />
          </div>
          <UButton
            v-if="totalActiveGroupFilters > 0"
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-ccw"
            class="max-sm:min-h-11"
            data-testid="groups-reset-filters"
            @click="resetGroupFilters"
          >
            {{ t("common.reset") }}
            <UBadge color="primary" variant="soft" size="sm">{{ totalActiveGroupFilters }}</UBadge>
          </UButton>
          <template #right>
            <UButton
              icon="i-kubai-rotate-cw"
              color="neutral"
              variant="outline"
              square
              class="max-sm:min-h-11 max-sm:min-w-11"
              :disabled="loading"
              :loading="loading"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="refreshGroups"
            />
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
              <UButton
                color="neutral"
                variant="outline"
                trailing-icon="i-kubai-settings"
                class="max-sm:min-h-11 max-sm:min-w-11"
                :title="t('admin.groups.displayColumns')"
                :aria-label="t('admin.groups.displayColumns')"
                data-testid="groups-display-columns"
              >
                <span class="max-sm:hidden">{{ t("admin.groups.displayColumns") }}</span>
              </UButton>
            </UDropdownMenu>
            <UButton
              v-if="!authStore.isSimpleMode"
              icon="i-kubai-arrow-up-down"
              color="neutral"
              variant="outline"
              class="max-sm:min-h-11 max-sm:min-w-11"
              :title="t('admin.groups.sortOrder')"
              :aria-label="t('admin.groups.sortOrder')"
              @click="openSortModal"
            >
              <span class="max-sm:hidden">{{ t("admin.groups.sortOrder") }}</span>
            </UButton>
          </template>
        </PageToolbar>
      </template>

      <template #table>
        <div
          v-if="selectedGroupIds.length > 0"
          class="mb-2 flex flex-wrap items-center gap-2 rounded-lg bg-elevated/60 px-3 py-2"
          data-testid="groups-bulk-bar"
        >
          <span class="text-sm text-muted">{{
            t("common.selectedCount", { count: selectedGroupIds.length })
          }}</span>
          <UButton
            size="xs"
            color="error"
            variant="soft"
            icon="i-kubai-trash"
            class="max-sm:min-h-11 max-sm:px-3"
            data-testid="groups-bulk-delete"
            :loading="bulkDeleting"
            :disabled="bulkDeleting"
            :label="t('admin.groups.deleteGroup')"
            @click="handleBulkDelete"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            class="max-sm:min-h-11 max-sm:px-3"
            data-testid="groups-clear-selection"
            :label="t('common.cancel')"
            @click="clearGroupSelection"
          />
        </div>
        <DataTable
          :columns="columns"
          :data="groups"
          :loading="tableLoading"
          row-key="id"
          selectable
          :selected-keys="selectedGroupIds"
          :server-side-sort="true"
          default-sort-key="sort_order"
          default-sort-order="asc"
          @sort="handleSort"
          @update:selected-keys="handleSelectionChange"
        >
          <template #cell-name="{ value, row }">
            <div class="flex min-w-0 items-center gap-1.5">
              <span class="block max-w-[10.5rem] truncate font-medium text-highlighted xl:max-w-[13rem] 2xl:max-w-[16rem]" :title="value">{{
                value
              }}</span>
              <UBadge
                v-if="row.subsite_only"
                color="warning"
                variant="subtle"
                size="xs"
                class="shrink-0 whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4"
                data-testid="group-subsite-only-badge"
              >
                {{ t("admin.groups.subsiteOnly") }}
              </UBadge>
            </div>
          </template>

          <template #cell-id="{ value }">
            <span class="whitespace-nowrap font-mono text-xs tabular-nums text-muted"
              >#{{ value }}</span
            >
          </template>

          <template #cell-platform="{ value }">
            <UBadge color="neutral" variant="subtle" class="h-[22px] gap-1.5 whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset ring-black/[0.06] dark:ring-white/[0.08]">
              <PlatformIcon :platform="value" size="xs" />
              {{ t("admin.groups.platforms." + value) }}
            </UBadge>
          </template>

          <template #cell-billing_type="{ row }">
            <div class="space-y-1">
              <UBadge
                :color="row.subscription_type === 'subscription' ? 'primary' : 'neutral'"
                variant="subtle"
                class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              >
                {{
                  row.subscription_type === "subscription"
                    ? t("admin.groups.subscription.subscription")
                    : t("admin.groups.subscription.standard")
                }}
              </UBadge>
              <!-- Subscription Limits - compact single line -->
              <div
                v-if="row.subscription_type === 'subscription'"
                class="space-y-0.5 text-xs text-muted"
              >
                <div
                  v-if="
                    row.daily_limit_usd != null ||
                    row.weekly_limit_usd != null ||
                    row.monthly_limit_usd != null
                  "
                  class="flex flex-wrap items-center gap-x-1 gap-y-0.5 tabular-nums"
                >
                  <span v-if="row.daily_limit_usd != null" class="inline-flex items-center gap-1 whitespace-nowrap">
                    <span
                      v-if="row.daily_limit_usd > 0 && usageMap?.get(row.id)?.today_cost != null"
                      class="h-1.5 w-8 shrink-0 overflow-hidden rounded-full bg-accented"
                      aria-hidden="true"
                    >
                      <span
                        :class="[
                          'block h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          (usageMap?.get(row.id)?.today_cost ?? 0) >= row.daily_limit_usd ? 'bg-error' :
                          (usageMap?.get(row.id)?.today_cost ?? 0) >= row.daily_limit_usd * 0.8 ? 'bg-warning' :
                          'bg-primary'
                        ]"
                        :style="{ transform: `scaleX(${Math.min(Math.max((usageMap?.get(row.id)?.today_cost ?? 0) / row.daily_limit_usd, 0), 1)})` }"
                      />
                    </span>
                    <span
                      :class="getQuotaUsageClass(usageMap?.get(row.id)?.today_cost, row.daily_limit_usd)"
                    >{{ formatGroupUsageCost(row.id, "today_cost") }}</span>
                    <span class="text-dimmed">
                      / {{ formatUsd(row.daily_limit_usd) }}/{{
                        t("admin.groups.limitDay")
                      }}</span
                    >
                  </span>
                  <span
                    v-if="
                      row.daily_limit_usd != null &&
                      (row.weekly_limit_usd != null || row.monthly_limit_usd != null)
                    "
                    class="mx-1 text-dimmed"
                    >·</span
                  >
                  <span v-if="row.weekly_limit_usd != null" class="whitespace-nowrap"
                    >{{ formatUsd(row.weekly_limit_usd) }}/{{
                      t("admin.groups.limitWeek")
                    }}</span
                  >
                  <span
                    v-if="row.weekly_limit_usd != null && row.monthly_limit_usd != null"
                    class="mx-1 text-dimmed"
                    >·</span
                  >
                  <span v-if="row.monthly_limit_usd != null" class="whitespace-nowrap"
                    >{{ formatUsd(row.monthly_limit_usd) }}/{{
                      t("admin.groups.limitMonth")
                    }}</span
                  >
                </div>
                <span v-else class="text-dimmed" :title="t('admin.groups.subscription.noLimit')">—</span>
                <div class="whitespace-nowrap text-dimmed">
                  {{ t("admin.groups.usageTotal") }}
                  <span class="ml-1 font-mono font-medium tabular-nums text-default">{{
                    formatGroupUsageCost(row.id, "total_cost")
                  }}</span>
                  <UBadge
                    v-if="usageSummaryFailed && usageMap?.has(row.id)"
                    color="warning"
                    variant="subtle"
                    size="sm"
                    class="ml-1"
                  >{{ t("admin.groups.usageStale") }}</UBadge>
                </div>
              </div>
            </div>
          </template>

          <template #cell-rate_multiplier="{ value }">
            <span class="whitespace-nowrap font-mono text-xs font-medium tabular-nums text-highlighted"
              >{{ value }}x</span
            >
          </template>

          <template #cell-is_exclusive="{ value }">
            <UBadge :color="value ? 'primary' : 'neutral'" variant="subtle" class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4">
              {{
                value ? t("admin.groups.exclusive") : t("admin.groups.public")
              }}
            </UBadge>
          </template>

          <template #cell-account_count="{ row }">
            <HelpTooltip
              trigger="hover"
              side="top"
              width-class="w-max max-w-64"
              :open-delay="120"
              :close-delay="100"
              :content="groupAccountCountTooltip(row)"
              class="!ml-0"
            >
              <template #trigger>
                <div class="flex flex-col items-start gap-1 text-xs tabular-nums">
                  <button
                    v-if="row.platform !== 'composite' && (row.account_count || 0) > 0"
                    type="button"
                    class="group/acct -mx-1.5 inline-flex cursor-pointer items-center gap-1 whitespace-nowrap rounded-md px-1.5 py-0.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary [@media(hover:hover)_and_(pointer:fine)]:hover:bg-primary/8"
                    :aria-label="groupAccountCountTooltip(row)"
                    :data-testid="`group-view-cache-rate-${row.id}`"
                    @click.stop="handleViewGroupCacheRate(row)"
                  >
                    <span class="font-mono font-semibold text-success transition-colors [@media(hover:hover)_and_(pointer:fine)]:group-hover/acct:text-primary">{{ row.active_account_count || 0 }}</span>
                    <span class="text-dimmed">/</span>
                    <span class="font-mono font-medium text-highlighted transition-colors [@media(hover:hover)_and_(pointer:fine)]:group-hover/acct:text-primary">{{ row.account_count || 0 }}</span>
                    <UIcon
                      name="i-kubai-gauge"
                      class="size-3 shrink-0 text-dimmed opacity-70 transition-[color,opacity] [@media(hover:hover)_and_(pointer:fine)]:group-hover/acct:text-primary [@media(hover:hover)_and_(pointer:fine)]:group-hover/acct:opacity-100"
                      aria-hidden="true"
                    />
                  </button>
                  <div v-else class="inline-flex items-center gap-1 whitespace-nowrap">
                    <span class="font-mono font-semibold text-success">{{ row.active_account_count || 0 }}</span>
                    <span class="text-dimmed">/</span>
                    <span class="font-mono font-medium text-highlighted">{{ row.account_count || 0 }}</span>
                  </div>
                  <span
                    v-if="row.rate_limited_account_count"
                    class="inline-flex items-center gap-1 whitespace-nowrap rounded bg-amber-500/10 px-1.5 py-px text-[11px] font-medium text-warning ring-1 ring-inset ring-amber-500/20"
                  >
                    {{ t("admin.groups.accountsRateLimited") }}
                    <span class="font-mono">{{ row.rate_limited_account_count }}</span>
                  </span>
                </div>
              </template>
            </HelpTooltip>
          </template>

          <template #cell-capacity="{ row }">
            <GroupCapacityBadge
              v-if="capacityMap.get(row.id)"
              :group-id="row.id"
              :concurrency-used="capacityMap.get(row.id)!.concurrencyUsed"
              :concurrency-max="capacityMap.get(row.id)!.concurrencyMax"
              :sessions-used="capacityMap.get(row.id)!.sessionsUsed"
              :sessions-max="capacityMap.get(row.id)!.sessionsMax"
              :sessions-tracked="capacityMap.get(row.id)!.sessionsTracked"
              :rpm-used="capacityMap.get(row.id)!.rpmUsed"
              :rpm-max="capacityMap.get(row.id)!.rpmMax"
              :active-users="capacityMap.get(row.id)!.activeUsers"
              :active-users-known="capacityMap.get(row.id)!.activeUsersKnown"
              :active-users-window-seconds="capacityMap.get(row.id)!.activeUsersWindowSeconds"
              :runtime-known="capacityMap.get(row.id)!.runtimeKnown"
            />
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-usage="{ row }">
            <div v-if="usageMap?.has(row.id)" class="space-y-1">
              <dl class="grid min-w-[116px] grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2.5 gap-y-0.5 text-xs tabular-nums">
                <dt class="whitespace-nowrap text-[11px] leading-4 text-dimmed">{{ t("admin.groups.usageToday") }}</dt>
                <dd
                  class="whitespace-nowrap text-right font-mono text-[11px] leading-4"
                  :class="(usageMap?.get(row.id)?.today_cost ?? 0) > 0 ? 'font-semibold text-highlighted' : 'text-dimmed'"
                >{{ formatGroupUsageCost(row.id, "today_cost") }}</dd>
                <dt class="whitespace-nowrap text-[11px] leading-4 text-dimmed">{{ t("admin.groups.usageYesterday") }}</dt>
                <dd
                  class="whitespace-nowrap text-right font-mono text-[11px] leading-4"
                  :class="(usageMap?.get(row.id)?.yesterday_cost ?? 0) > 0 ? 'font-medium text-default' : 'text-dimmed'"
                >{{ formatGroupUsageCost(row.id, "yesterday_cost") }}</dd>
                <dt class="whitespace-nowrap text-[11px] leading-4 text-dimmed">{{ t("admin.groups.usageTotal") }}</dt>
                <dd
                  class="whitespace-nowrap text-right font-mono text-[11px] leading-4"
                  :class="(usageMap?.get(row.id)?.total_cost ?? 0) > 0 ? 'font-medium text-default' : 'text-dimmed'"
                >{{ formatGroupUsageCost(row.id, "total_cost") }}</dd>
              </dl>
              <UBadge v-if="usageSummaryFailed" color="warning" variant="subtle" size="sm" class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4">
                {{ t("admin.groups.usageStale") }}
              </UBadge>
            </div>
            <div v-else class="text-xs text-dimmed">{{ missingUsageLabel }}</div>
          </template>

          <template #cell-status="{ value }">
            <UBadge
              :color="value === 'active' ? 'success' : 'error'"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset ring-black/[0.06] dark:ring-white/[0.08]"
            >
              <span
                class="size-1.5 shrink-0 rounded-full"
                :class="value === 'active' ? 'bg-emerald-500' : 'bg-rose-500'"
                aria-hidden="true"
              />
              {{ t("admin.accounts.status." + value) }}
            </UBadge>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                tone="primary"
                @click="handleEdit(row)"
              />
              <AdminRowAction
                v-if="!authStore.isSimpleMode"
                data-testid="group-duplicate"
                :label="
                  duplicatingGroupIds.has(row.id)
                    ? t('admin.groups.duplicating')
                    : t('admin.groups.duplicate')
                "
                icon="copy"
                tone="primary"
                :disabled="duplicatingGroupIds.has(row.id)"
                @click="handleDuplicate(row)"
              />
              <UDropdownMenu :items="rowMenuItems(row)" :content="{ align: 'end' }">
                <UButton
                  icon="i-kubai-more-vertical"
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  square
                  class="groups-row-more"
                  data-testid="group-row-more"
                  :title="t('common.more')"
                  :aria-label="t('common.more')"
                />
              </UDropdownMenu>
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.groups.noGroupsYet')"
              :description="t('admin.groups.createFirstGroup')"
              :action-text="t('admin.groups.createGroup')"
              @action="openCreateModal"
            />
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>

    <!-- Create Group Modal -->
    <GroupFormDialog
      ref="createGroupDialogRef"
      mode="create"
      :show="showCreateModal"
      :submitting="submitting"
      :is-simple-mode="authStore.isSimpleMode"
      :subsite-enabled="appStore.subsiteEnabled"
      :form="createForm"
      :platform-options="platformOptions"
      :subscription-type-options="subscriptionTypeOptions"
      :daily-reset-mode-options="dailyResetModeOptions"
      :copy-accounts-group-options="copyAccountsGroupOptions"
      :fallback-group-options="fallbackGroupOptions"
      :invalid-request-fallback-options="invalidRequestFallbackOptions"
      :model-allowlist-state="createModelAllowlistState"
      :model-allowlist-loading="createModelAllowlistLoading"
      :model-allowlist-selected-count="createModelAllowlistSelectedCount"
      :allowlist-custom-error-key="createAllowlistCustomErrorKey"
      :model-routing-rules="createModelRoutingRules"
      :account-search="createAccountSearchBridge"
      :get-messages-dispatch-row-key="getCreateMessagesDispatchRowKey"
      v-model:advanced-open="createAdvancedOpen"
      v-model:allowlist-custom-entry="createAllowlistCustomEntry"
      @close="closeCreateModal"
      @submit="handleCreateGroup"
      @move-allowlist-item="moveCreateModelAllowlistItem"
      @submit-allowlist-custom="submitCreateAllowlistCustomEntry"
      @toggle-scope="toggleCreateScope"
      @add-messages-dispatch-mapping="addCreateMessagesDispatchMapping"
      @remove-messages-dispatch-mapping="removeCreateMessagesDispatchMapping"
      @update-redact-upstream-errors="onCreateRedactUpstreamErrorsToggle"
      @toggle-live="toggleLive('create')"
      @add-routing-rule="addCreateRoutingRule"
      @remove-routing-rule="removeCreateRoutingRule"
    />

    <!-- Edit Group Modal -->
    <GroupFormDialog
      ref="editGroupDialogRef"
      mode="edit"
      :show="showEditModal"
      :submitting="submitting"
      :is-simple-mode="authStore.isSimpleMode"
      :subsite-enabled="appStore.subsiteEnabled"
      :form="editForm"
      :editing-group="editingGroup"
      :platform-options="platformOptions"
      :edit-status-options="editStatusOptions"
      :subscription-type-options="subscriptionTypeOptions"
      :daily-reset-mode-options="dailyResetModeOptions"
      :copy-accounts-group-options="copyAccountsGroupOptionsForEdit"
      :fallback-group-options="fallbackGroupOptionsForEdit"
      :invalid-request-fallback-options="invalidRequestFallbackOptionsForEdit"
      :model-allowlist-state="editModelAllowlistState"
      :model-allowlist-loading="editModelAllowlistLoading"
      :model-allowlist-selected-count="editModelAllowlistSelectedCount"
      :allowlist-custom-error-key="editAllowlistCustomErrorKey"
      :model-routing-rules="editModelRoutingRules"
      :account-search="editAccountSearchBridge"
      :get-messages-dispatch-row-key="getEditMessagesDispatchRowKey"
      :codex-manifest-config="editCodexManifestConfig"
      :codex-manifest-account-names="editCodexManifestAccountNames"
      v-model:advanced-open="editAdvancedOpen"
      v-model:allowlist-custom-entry="editAllowlistCustomEntry"
      @close="closeEditModal"
      @submit="handleUpdateGroup"
      @move-allowlist-item="moveEditModelAllowlistItem"
      @submit-allowlist-custom="submitEditAllowlistCustomEntry"
      @toggle-scope="toggleEditScope"
      @add-messages-dispatch-mapping="addEditMessagesDispatchMapping"
      @remove-messages-dispatch-mapping="removeEditMessagesDispatchMapping"
      @update-redact-upstream-errors="editForm.redact_upstream_errors = $event"
      @toggle-live="toggleLive('edit')"
      @add-routing-rule="addEditRoutingRule"
      @remove-routing-rule="removeEditRoutingRule"
      @update:codex-manifest-config="Object.assign(editCodexManifestConfig, $event)"
    />

    <!-- Delete Confirmation Dialog -->
    <ConfirmDialog
      :show="showDeleteDialog"
      :title="t('admin.groups.deleteGroup')"
      :message="deleteConfirmMessage"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="confirmDelete"
      @cancel="showDeleteDialog = false"
    />

    <ConfirmDialog
      :show="showUnsupportedLiveConfirm"
      :title="t('admin.groups.openaiLive.unsupportedTitle')"
      :message="t('admin.groups.openaiLive.unsupportedMessage')"
      :confirm-text="t('admin.groups.openaiLive.enableAnyway')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="confirmUnsupportedLive"
      @cancel="cancelUnsupportedLive"
    />

    <!-- Sort Order Modal -->
    <BaseDialog
      :show="showSortModal"
      :title="t('admin.groups.sortOrder')"
      :help="t('admin.groups.sortOrderHint')"
      width="normal"
      @close="closeSortModal"
    >
      <div class="space-y-3">
        <VueDraggable
          v-model="sortableGroups"
          :animation="200"
          class="divide-y divide-default overflow-hidden rounded-lg border border-default"
        >
          <div
            v-for="group in sortableGroups"
            :key="group.id"
            class="flex cursor-grab items-center gap-3 bg-default px-3 py-2.5 hover:bg-elevated/50 active:cursor-grabbing"
          >
            <UIcon name="i-kubai-grip-vertical" class="size-4 shrink-0 text-dimmed" />
            <span class="min-w-0 flex-1 truncate text-sm font-medium text-highlighted">{{ group.name }}</span>
            <UBadge color="neutral" variant="subtle" size="sm" class="gap-1">
              <PlatformIcon :platform="group.platform" size="xs" />
              {{ t("admin.groups.platforms." + group.platform) }}
            </UBadge>
            <span class="w-12 text-right font-mono text-xs tabular-nums text-dimmed">#{{ group.id }}</span>
          </div>
        </VueDraggable>
      </div>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton @click="closeSortModal" color="neutral" variant="subtle">{{ t("common.cancel") }}</UButton>
          <UButton :disabled="sortSubmitting" :loading="sortSubmitting" @click="saveSortOrder">
            {{ sortSubmitting ? t("common.saving") : t("common.save") }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Composite Routes Modal -->
    <BaseDialog
      :show="showCompositeRoutesModal"
      :title="
        compositeRoutesGroup
          ? t('admin.groups.compositeRoutes.titleWithGroup', {
              name: compositeRoutesGroup.name,
            })
          : t('admin.groups.compositeRoutes.title')
      "
      width="wide"
      @close="closeCompositeRoutesModal"
    >
      <div class="grid gap-5 lg:grid-cols-[minmax(0,1.15fr)_minmax(320px,0.85fr)]">
        <section class="min-w-0">
          <div class="mb-3 flex items-center justify-between gap-3">
            <h3 class="text-sm font-semibold text-highlighted">
              {{ t("admin.groups.compositeRoutes.routes") }}
            </h3>
            <UButton
              icon="i-kubai-rotate-cw"
              color="neutral"
              variant="ghost"
              size="sm"
              square
              :loading="compositeRoutesLoading"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="loadCompositeRoutes"
            />
          </div>

          <UTable
            :data="compositeRoutes"
            :columns="compositeRouteColumns"
            :loading="compositeRoutesLoading"
            :empty="compositeRoutesLoading ? t('common.loading') : t('admin.groups.compositeRoutes.empty')"
            :meta="compositeRouteTableMeta"
            class="rounded-lg border border-default"
            :ui="{ th: 'py-2 text-xs', td: 'py-2 align-top' }"
          >
            <template #public_model-cell="{ row }">
              <div class="max-w-60">
                <div class="wrap-anywhere font-medium text-highlighted">
                  {{ row.original.public_model }}
                </div>
                <div class="mt-1 flex flex-wrap items-center gap-1.5">
                  <UBadge color="neutral" variant="subtle" size="sm">{{
                    compositeRouteMatchLabel(row.original.match_type)
                  }}</UBadge>
                  <UBadge v-if="!row.original.enabled" color="error" variant="subtle" size="sm">
                    {{ t("admin.accounts.status.inactive") }}
                  </UBadge>
                </div>
              </div>
            </template>
            <template #target-cell="{ row }">
              <div class="flex items-center gap-1.5 text-highlighted">
                <PlatformIcon :platform="row.original.target_platform" size="xs" />
                <span>{{ formatCompositePlatform(row.original.target_platform) }}</span>
              </div>
              <div class="mt-1 wrap-anywhere text-xs text-muted">
                {{ row.original.upstream_model || row.original.public_model }}
              </div>
            </template>
            <template #scope-cell="{ row }">
              <div class="text-default">
                {{ formatCompositeEndpoint(row.original.endpoint) }}
              </div>
              <div class="text-xs text-muted">
                {{ t("admin.groups.compositeRoutes.priority") }}:
                {{ row.original.priority }}
              </div>
            </template>
            <template #actions-cell="{ row }">
              <div class="flex justify-end gap-1">
                <UButton
                  :title="t('common.edit')"
                  :aria-label="t('common.edit')"
                  @click="editCompositeRoute(row.original)"
                  icon="i-kubai-pencil"
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  square
                />
                <UButton
                  :title="t('common.delete')"
                  :aria-label="t('common.delete')"
                  @click="deleteCompositeRoute(row.original)"
                  icon="i-kubai-trash"
                  color="error"
                  variant="ghost"
                  size="sm"
                  square
                />
              </div>
            </template>
          </UTable>
        </section>

        <section class="space-y-5">
          <form class="space-y-3" @submit.prevent="saveCompositeRoute">
            <div class="flex items-center justify-between gap-3">
              <h3 class="text-sm font-semibold text-highlighted">
                {{
                  compositeRouteEditingId
                    ? t("admin.groups.compositeRoutes.editRoute")
                    : t("admin.groups.compositeRoutes.addRoute")
                }}
              </h3>
              <UButton
                v-if="compositeRouteEditingId"
                @click="resetCompositeRouteForm"
                color="neutral"
                variant="ghost"
                size="xs"
              >{{ t("common.cancel") }}</UButton>
            </div>

            <UFormField :label="t('admin.groups.compositeRoutes.publicModel')" required>
              <UInput
                v-model.trim="compositeRouteForm.public_model"
                type="text"
                required
                placeholder="openrouter/gpt-5"
                class="w-full"
              />
            </UFormField>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <UFormField :label="t('admin.groups.compositeRoutes.matchType')">
                <Select
                  v-model="compositeRouteForm.match_type"
                  :options="compositeRouteMatchOptions"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.compositeRoutes.endpoint')">
                <Select
                  v-model="compositeRouteForm.endpoint"
                  :options="compositeRouteEndpointOptions"
                />
              </UFormField>
            </div>

            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <UFormField :label="t('admin.groups.compositeRoutes.targetPlatform')">
                <Select
                  v-model="compositeRouteForm.target_platform"
                  :options="compositeRoutePlatformOptions"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.compositeRoutes.priority')">
                <UInput
                  v-model.number="compositeRouteForm.priority"
                  type="number"
                  min="1"
                  step="1"
                  class="w-full"
                />
              </UFormField>
            </div>

            <HintFormField
              :label="t('admin.groups.compositeRoutes.upstreamModel')"
              :hint="t('admin.groups.compositeRoutes.upstreamModelHint')"
            >
              <UInput
                v-model.trim="compositeRouteForm.upstream_model"
                type="text"
                placeholder="gpt-5"
                class="w-full"
              />
            </HintFormField>

            <UFormField :label="t('admin.groups.compositeRoutes.notes')">
              <UTextarea v-model.trim="compositeRouteForm.notes" :rows="2" class="w-full" />
            </UFormField>

            <div class="flex items-center justify-between gap-3">
              <UCheckbox
                v-model="compositeRouteForm.enabled"
                :label="t('admin.groups.compositeRoutes.enabled')"
              />
              <UButton
                type="submit"
                icon="i-kubai-check"
                :disabled="compositeRouteSaving"
                :loading="compositeRouteSaving"
              >
                {{ compositeRouteEditingId ? t("common.update") : t("common.create") }}
              </UButton>
            </div>
          </form>

          <div>
            <h3 class="mb-3 text-sm font-semibold text-highlighted">
              {{ t("admin.groups.compositeRoutes.preview") }}
            </h3>
            <div class="space-y-3">
              <UInput
                v-model.trim="compositePreviewModel"
                type="text"
                placeholder="openrouter/gpt-5"
                @keyup.enter="previewCompositeRoute"
                class="w-full"
              />
              <div class="flex gap-2">
                <Select
                  v-model="compositePreviewEndpoint"
                  :options="compositeRouteEndpointOptions"
                  class="min-w-0 flex-1"
                />
                <UButton
                  :disabled="compositePreviewLoading || !compositePreviewModel"
                  @click="previewCompositeRoute"
                  icon="i-kubai-play"
                  color="neutral"
                  variant="outline"
                  square
                />
              </div>

              <div
                v-if="compositePreviewDecision"
                class="rounded-lg bg-elevated/50 p-3 text-sm"
              >
                <div class="mb-2 flex items-center gap-2">
                  <UBadge
                    :color="compositePreviewDecision.matched ? 'success' : 'error'"
                    variant="subtle"
                  >
                    {{
                      compositePreviewDecision.matched
                        ? t("admin.groups.compositeRoutes.matched")
                        : t("admin.groups.compositeRoutes.notMatched")
                    }}
                  </UBadge>
                  <UBadge color="neutral" variant="subtle">
                    {{
                      compositeRouteSourceLabel(
                        compositePreviewDecision.source,
                      )
                    }}
                  </UBadge>
                </div>
                <div
                  v-if="compositePreviewDecision.matched"
                  class="space-y-1 text-default"
                >
                  <div>
                    {{ t("admin.groups.compositeRoutes.targetPlatform") }}:
                    {{
                      formatCompositePlatform(
                        compositePreviewDecision.target_platform,
                      )
                    }}
                  </div>
                  <div class="wrap-anywhere">
                    {{ t("admin.groups.compositeRoutes.upstreamModel") }}:
                    {{ compositePreviewDecision.upstream_model }}
                  </div>
                </div>
                <div
                  v-else
                  class="text-muted"
                >
                  {{ compositePreviewDecision.reason }}
                </div>
              </div>
            </div>
          </div>
        </section>
      </div>

      <template #footer>
        <div class="flex justify-end">
          <UButton @click="closeCompositeRoutesModal" color="neutral" variant="subtle">{{ t("common.close") }}</UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Group Rate Multipliers Modal -->
    <GroupRateMultipliersModal
      v-if="showRateMultipliersModal"
      :show="showRateMultipliersModal"
      :group="rateMultipliersGroup"
      @close="showRateMultipliersModal = false"
    />

    <!-- Group RPM Overrides Modal -->
    <GroupRPMOverridesModal
      v-if="showRPMOverridesModal"
      :show="showRPMOverridesModal"
      :group="rpmOverridesGroup"
      @close="showRPMOverridesModal = false"
    />

    <!-- Group Auto Priority Modal -->
    <GroupAutoPriorityModal
      v-if="Boolean(autoPriorityGroup)"
      :show="Boolean(autoPriorityGroup)"
      :group-id="autoPriorityGroup?.id ?? null"
      :group-name="autoPriorityGroup?.name"
      :auto-sync-enabled="Boolean(autoPriorityGroup?.auto_priority_by_rate_enabled)"
      :preview-fn="adminAPI.groups.previewAutoPriority"
      :apply-fn="adminAPI.groups.autoConfigurePriority"
      :update-auto-sync-fn="handleToggleGroupAutoPrioritySync"
      @close="autoPriorityGroup = null"
      @applied="() => loadGroups()"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, shallowRef, reactive, computed, nextTick, onMounted, onUnmounted, watch } from "vue";
import { useI18n } from "vue-i18n";
import { useRouter } from "vue-router";
import { useAppStore } from "@/stores/app";
import { useAuthStore } from "@/stores/auth";
import { useOnboardingStore } from "@/stores/onboarding";
import { adminAPI } from "@/api/admin";
import type { GroupUsageSummary } from "@/api/admin/groups";
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from "@/utils/viewCache";
import { useDelayedLoading } from "@/composables/useDelayedLoading";
import type {
  AdminGroup,
  CodexModelsManifestConfig,
  CompositeModelRoute,
  CompositeModelRouteInput,
  CompositeRouteDecision,
  CompositeRouteEndpoint,
  CompositeRouteMatchType,
  GroupPlatform,
} from "@/types";
import {
  CONCRETE_PLATFORM_OPTIONS,
  GROUP_PLATFORM_OPTIONS,
} from "@/constants/platforms";
import type { Column } from "@/components/common/types";
import type { DropdownMenuItem, TableColumn } from "@nuxt/ui";
import AppLayout from "@/components/layout/AppLayout.vue";
import TablePageLayout from "@/components/layout/TablePageLayout.vue";
import PageToolbar from "@/components/layout/PageToolbar.vue";
import DataTable from "@/components/common/DataTable.vue";
import HelpTooltip from "@/components/common/HelpTooltip.vue";
import Pagination from "@/components/common/Pagination.vue";
import BaseDialog from "@/components/common/BaseDialog.vue";
import HintFormField from "@/components/common/HintFormField.vue";
import ConfirmDialog from "@/components/common/ConfirmDialog.vue";
import GroupAutoPriorityModal from "@/components/common/GroupAutoPriorityModal.vue";
import EmptyState from "@/components/common/EmptyState.vue";
import SearchInput from "@/components/common/SearchInput.vue";
import Select from "@/components/common/Select.vue";
import PlatformIcon from "@/components/common/PlatformIcon.vue";
import AdminPageHeader from "@/components/admin/page/AdminPageHeader.vue";
import AdminRowAction from "@/components/admin/page/AdminRowAction.vue";
import GroupFormDialog from "@/components/admin/groups/GroupFormDialog.vue";
import {
  createDefaultGroupForm,
  type GroupAccountSearchBridge,
  type GroupFormDialogExpose,
  type GroupFormState,
  type GroupModelRoutingRule,
  type GroupSimpleAccount,
} from "@/components/admin/groups/types";
import { defineAsyncModal, useIdleModalPrewarm } from "@/composables/useAsyncModal";

const groupRateMultipliersModal = defineAsyncModal(
  () => import("@/components/admin/group/GroupRateMultipliersModal.vue"),
  { name: "GroupRateMultipliersModal", width: "wide" },
);
const GroupRateMultipliersModal = groupRateMultipliersModal.component;
const groupRPMOverridesModal = defineAsyncModal(
  () => import("@/components/admin/group/GroupRPMOverridesModal.vue"),
  { name: "GroupRPMOverridesModal", width: "wide" },
);
const GroupRPMOverridesModal = groupRPMOverridesModal.component;
const idleGroupModalsPrewarm = useIdleModalPrewarm([
  groupRateMultipliersModal,
  groupRPMOverridesModal,
]);
import GroupCapacityBadge from "@/components/common/GroupCapacityBadge.vue";
import type { PricingFormEntry } from "@/components/admin/channel/types";
import {
  apiIntervalsToForm,
  apiVideoPricingToForm,
  createDefaultTimePricingForm,
  formIntervalsToAPI,
  formVideoPricingToAPI,
  mTokToPerToken,
  perTokenToMTok,
  toNullableNumber,
  validateVideoPricing,
} from "@/components/admin/channel/types";
import type { ChannelModelPricing } from "@/api/admin/channels";
import { VueDraggable } from "vue-draggable-plus";
import { createStableObjectKeyResolver } from "@/utils/stableObjectKey";
import { extractApiErrorMessage } from "@/utils/apiError";
import { useKeyedDebouncedSearch } from "@/composables/useKeyedDebouncedSearch";
import { getPersistedPageSize } from "@/composables/usePersistedPageSize";
import {
  messagesDispatchConfigToFormState,
  messagesDispatchFormStateToConfig,
  resetMessagesDispatchFormState,
  supportsMessagesDispatchPlatform,
  type MessagesDispatchMappingRow,
} from "./groupsMessagesDispatch";
import {
  buildOpenAITierMultiplierPayload,
  findInvalidOpenAITierMultiplier,
  normalizeGroupOpenAIFast,
  openAITierMultiplierInputId,
  openAITierMultiplierToForm,
} from "./groupsOpenAIFast";
import {
  addCustomModelAllowlistItem,
  buildModelAllowlistConfig,
  createModelAllowlistState as createInitialModelAllowlistState,
  moveModelAllowlistItem,
  setModelAllowlistCandidates,
} from "./groupModelAllowlist";
import { createModelAllowlistCandidatesTracker } from "./modelAllowlistCandidates";
import { normalizeSupportedModelScopesForPlatform } from "./groupsSupportedModelScopes";

import {
  isProfitControlPlatform,
  profitPercentToDecimal,
  profitDecimalToPercent,
  validateProfitControlFormState,
  type ProfitControlFormState,
} from "./groupsProfitControl";
import {
  normalizeReasoningEffortForPlatform,
  normalizeReasoningEffortOverLimit,
  reasoningEffortMappingsToAPI,
  reasoningEffortMappingsToRows,
  reasoningEffortOverLimitDowngrade,
  supportsReasoningEffortPolicyPlatform,
} from "./groupsReasoningEffort";
import {
  createVideoModelPricesForm,
  serializeVideoModelPrices,
} from "./groupsVideoModelPricing";
import { confirm } from '@/composables/useConfirmation'

const supportsLivePlatform = (platform: string): boolean =>
  platform === "openai" || platform === "composite";

const groupPricingFromAPI = (
  pricing: ChannelModelPricing[] | undefined,
): PricingFormEntry[] =>
  (pricing || []).map((entry) => ({
    models: entry.models || [],
    billing_mode: entry.billing_mode || "token",
    pricing_currency: entry.pricing_currency === "CNY" ? "CNY" : "USD",
    cny_exchange_rate: entry.cny_exchange_rate ?? null,
    input_price: perTokenToMTok(entry.input_price),
    output_price: perTokenToMTok(entry.output_price),
    cache_write_price: perTokenToMTok(entry.cache_write_price),
    cache_write_1h_price: perTokenToMTok(entry.cache_write_1h_price),
    cache_write_12h_price: perTokenToMTok(entry.cache_write_12h_price),
    cache_read_price: perTokenToMTok(entry.cache_read_price),
    image_input_price: perTokenToMTok(entry.image_input_price),
    image_output_price: perTokenToMTok(entry.image_output_price),
    per_request_price: entry.per_request_price,
    intervals: apiIntervalsToForm(entry.intervals || []),
    time_pricing: createDefaultTimePricingForm(),
    video_pricing: apiVideoPricingToForm(entry.video_pricing),
  }));

const groupPricingToAPI = (
  pricing: PricingFormEntry[],
  platform: string,
): ChannelModelPricing[] =>
  pricing
    .filter((entry) => entry.models.length > 0)
    .map((entry) => ({
      platform,
      models: entry.models,
      billing_mode: entry.billing_mode,
      pricing_currency: entry.pricing_currency === "CNY" ? "CNY" : "USD",
      cny_exchange_rate:
        entry.pricing_currency === "CNY"
          ? toNullableNumber(entry.cny_exchange_rate)
          : null,
      input_price: mTokToPerToken(entry.input_price),
      output_price: mTokToPerToken(entry.output_price),
      cache_write_price: mTokToPerToken(entry.cache_write_price),
      cache_write_1h_price: mTokToPerToken(entry.cache_write_1h_price),
      cache_write_12h_price: mTokToPerToken(entry.cache_write_12h_price),
      cache_read_price: mTokToPerToken(entry.cache_read_price),
      image_input_price: mTokToPerToken(entry.image_input_price),
      image_output_price: mTokToPerToken(entry.image_output_price),
      per_request_price: toNullableNumber(entry.per_request_price),
      intervals:
        entry.billing_mode === "token"
          ? []
          : formIntervalsToAPI(entry.intervals || []),
      time_pricing: null,
      video_pricing: formVideoPricingToAPI(
        entry.billing_mode,
        entry.video_pricing,
      ),
    }));

const validateGroupModelPricing = (entries: PricingFormEntry[]): boolean => {
  for (const entry of entries) {
    if (entry.models.length === 0) continue;
    const modelLabel =
      entry.models.join(", ") || t("admin.channels.form.unnamed");
    if (
      entry.pricing_currency === "CNY" &&
      entry.cny_exchange_rate != null &&
      entry.cny_exchange_rate !== ""
    ) {
      const rate = Number(entry.cny_exchange_rate);
      if (!Number.isFinite(rate) || rate <= 0 || rate > 1000) {
        appStore.showError(
          `${modelLabel}: ${t("admin.channels.form.invalidCnyExchangeRate")}`,
        );
        return false;
      }
    }
    const hasCatchAllVideoTier =
      entry.billing_mode === "video" &&
      (entry.video_pricing?.duration_tiers?.some(
        (tier) =>
          tier.resolution.trim() === "" &&
          (tier.duration_seconds == null ||
            tier.duration_seconds === "" ||
            Number(tier.duration_seconds) === 0) &&
          tier.with_audio === "any" &&
          tier.price != null &&
          tier.price !== "",
      ) ?? false);
    const hasInputMediaVideoPricing =
      entry.billing_mode === "video" &&
      ((entry.video_pricing?.input_image_price != null &&
        entry.video_pricing.input_image_price !== "") ||
        Object.keys(entry.video_pricing?.input_video_prices ?? {}).length > 0);
    if (
      (entry.billing_mode === "per_request" ||
        entry.billing_mode === "image" ||
        entry.billing_mode === "video") &&
      (entry.per_request_price == null || entry.per_request_price === "") &&
      (!entry.intervals || entry.intervals.length === 0) &&
      !hasCatchAllVideoTier &&
      !hasInputMediaVideoPricing
    ) {
      appStore.showError(
        `${modelLabel}: ${t("admin.channels.form.perRequestPriceRequired")}`,
      );
      return false;
    }
    const videoErr = validateVideoPricing(
      entry.billing_mode,
      entry.video_pricing,
      t,
    );
    if (videoErr) {
      appStore.showError(`${modelLabel}: ${videoErr}`);
      return false;
    }
  }
  return true;
};

const { t } = useI18n();
const router = useRouter();
const appStore = useAppStore();
const authStore = useAuthStore();
const onboardingStore = useOnboardingStore();

const handleViewGroupCacheRate = (group: Pick<AdminGroup, "id">) => {
  void router?.push({
    path: "/admin/accounts",
    query: { group: String(group.id) },
  });
};

const groupAccountCountTooltip = (row: AdminGroup): string => {
  const parts = [
    `${t("admin.groups.accountsAvailable")} ${row.active_account_count || 0}`,
    ...(row.rate_limited_account_count
      ? [`${t("admin.groups.accountsRateLimited")} ${row.rate_limited_account_count}`]
      : []),
    `${t("admin.groups.accountsTotal")} ${row.account_count || 0}`,
  ];
  if (row.platform !== "composite" && (row.account_count || 0) > 0) {
    parts.push(t("admin.groups.viewUpstreamCacheRate"));
  }
  return parts.join(" · ");
};

const ALWAYS_VISIBLE_COLUMNS = new Set(["name", "actions"]);
// Default hidden columns, applied to fresh layouts only (no saved setting yet). Capacity
// (live concurrency badges) and type (exclusive/public, also a toolbar filter) are behind
// "显示列" so the default columns fit next to the sidebar. A layout an admin already saved
// is kept exactly as saved: do not add new columns to VERSION_NEW_HIDDEN_COLUMNS for this.
const DEFAULT_HIDDEN_COLUMNS = ["id", "capacity", "is_exclusive"];
const HIDDEN_COLUMNS_KEY = "group-hidden-columns";
const COLUMN_SETTINGS_VERSION_KEY = "group-column-settings-version";
const COLUMN_SETTINGS_VERSION = 2;
const VERSION_NEW_HIDDEN_COLUMNS: Record<number, string[]> = {
  2: ["id"],
};

const allColumns = computed<Column[]>(() => {
  const basic: Column[] = [
    { key: "name", label: t("admin.groups.columns.name"), sortable: true },
    { key: "id", label: t("admin.groups.columns.id"), sortable: true },
    { key: "platform", label: t("admin.groups.columns.platform"), sortable: true },
    { key: "account_count", label: t("admin.groups.columns.accounts"), sortable: true },
    { key: "status", label: t("admin.groups.columns.status"), sortable: true },
    { key: "actions", label: t("admin.groups.columns.actions"), sortable: false },
  ];
  if (authStore.isSimpleMode) return basic;
  return [
    ...basic.slice(0, 3),
    { key: "billing_type", label: t("admin.groups.columns.billingType"), sortable: true },
    { key: "rate_multiplier", label: t("admin.groups.columns.rateMultiplier"), sortable: true },
    { key: "is_exclusive", label: t("admin.groups.columns.type"), sortable: true },
    basic[3],
    { key: "capacity", label: t("admin.groups.columns.capacity"), sortable: false },
    { key: "usage", label: t("admin.groups.columns.usage"), sortable: false },
    ...basic.slice(4),
  ];
});

const toggleableColumns = computed(() =>
  allColumns.value.filter((col) => !ALWAYS_VISIBLE_COLUMNS.has(col.key)),
);
const hiddenColumns = reactive<Set<string>>(new Set());

// "显示列" menu: one checkbox per optional column; the menu stays open while toggling.
const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  toggleableColumns.value.map((col) => ({
    label: col.label,
    type: "checkbox" as const,
    checked: isColumnVisible(col.key),
    onUpdateChecked: () => toggleColumn(col.key),
    onSelect: (e: Event) => e.preventDefault(),
  })),
);

// Row "…" menu: the less frequent group actions (edit / duplicate stay as row buttons).
const rowMenuItems = (row: AdminGroup): DropdownMenuItem[][] => {
  const advanced: DropdownMenuItem[] = authStore.isSimpleMode
    ? []
    : [
        ...(row.platform === "composite"
          ? [{
              label: t("admin.groups.compositeRoutes.action"),
              icon: "i-kubai-shuffle",
              class: "groups-row-composite-routes",
              onSelect: () => handleCompositeRoutes(row),
            }]
          : []),
        {
          label: t("admin.groups.rateMultipliers"),
          icon: "i-kubai-currency-dollar",
          class: "groups-row-rate-multipliers",
          onSelect: () => handleRateMultipliers(row),
        },
        {
          label: t("admin.groups.rpmOverrides"),
          icon: "i-kubai-zap",
          class: "groups-row-rpm-overrides",
          onSelect: () => handleRPMOverrides(row),
        },
        ...(row.platform !== "composite"
          ? [{
              label: t("admin.groups.viewUpstreamCacheRate"),
              icon: "i-kubai-gauge",
              class: "groups-row-cache-rate",
              onSelect: () => handleViewGroupCacheRate(row),
            },
            {
              label: t("admin.accounts.groupAutoPriority.action"),
              icon: "i-kubai-list-ordered",
              class: "groups-row-auto-priority",
              onSelect: () => handleAutoPriority(row),
            }]
          : []),
      ];
  const remove: DropdownMenuItem[] = [{
    label: t("common.delete"),
    icon: "i-kubai-trash",
    color: "error",
    class: "groups-row-delete",
    onSelect: () => handleDelete(row),
  }];
  return advanced.length ? [advanced, remove] : [remove];
};

// Disabled routes stay listed but dimmed.
const compositeRouteTableMeta = {
  class: { tr: (row: { original: CompositeModelRoute }) => (row.original.enabled ? "" : "opacity-60") },
};

const compositeRouteColumns = computed<TableColumn<CompositeModelRoute>[]>(() => [
  { accessorKey: "public_model", header: t("admin.groups.compositeRoutes.publicModel") },
  { id: "target", header: t("admin.groups.compositeRoutes.target") },
  { id: "scope", header: t("admin.groups.compositeRoutes.scope") },
  { id: "actions", header: t("admin.groups.columns.actions"), meta: { class: { th: "text-right" } } },
]);

const getValidHiddenColumnKeys = () =>
  new Set(toggleableColumns.value.map((col) => col.key));

const loadSavedColumns = () => {
  hiddenColumns.clear();
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY);
    const validKeys = getValidHiddenColumnKeys();

    if (saved) {
      const parsed = JSON.parse(saved);
      if (Array.isArray(parsed)) {
        parsed
          .filter(
            (key): key is string =>
              typeof key === "string" && validKeys.has(key),
          )
          .forEach((key) => hiddenColumns.add(key));
      }

      // Existing admins: auto-hide columns newly added as default-hidden.
      const storedVersion = Number(
        localStorage.getItem(COLUMN_SETTINGS_VERSION_KEY) ?? "1",
      );
      if (storedVersion < COLUMN_SETTINGS_VERSION) {
        let mutated = false;
        for (let v = storedVersion + 1; v <= COLUMN_SETTINGS_VERSION; v++) {
          for (const key of VERSION_NEW_HIDDEN_COLUMNS[v] ?? []) {
            if (validKeys.has(key) && !hiddenColumns.has(key)) {
              hiddenColumns.add(key);
              mutated = true;
            }
          }
        }
        if (mutated) {
          saveColumnsToStorage();
        } else {
          localStorage.setItem(
            COLUMN_SETTINGS_VERSION_KEY,
            String(COLUMN_SETTINGS_VERSION),
          );
        }
      }
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach((key) => {
        if (validKeys.has(key)) hiddenColumns.add(key);
      });
      saveColumnsToStorage();
    }
  } catch (error) {
    console.error("Failed to load group column settings:", error);
    DEFAULT_HIDDEN_COLUMNS.forEach((key) => hiddenColumns.add(key));
  }
};

const saveColumnsToStorage = () => {
  try {
    const validKeys = getValidHiddenColumnKeys();
    const keys = [...hiddenColumns].filter((key) => validKeys.has(key));
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify(keys));
    localStorage.setItem(
      COLUMN_SETTINGS_VERSION_KEY,
      String(COLUMN_SETTINGS_VERSION),
    );
  } catch (error) {
    console.error("Failed to save group column settings:", error);
  }
};

const isColumnVisible = (key: string) => !hiddenColumns.has(key);
const hasVisibleUsageSummaryConsumer = computed(
  () => !authStore.isSimpleMode && (isColumnVisible("usage") || isColumnVisible("billing_type")),
);
const hasVisibleCapacityColumn = computed(() => !authStore.isSimpleMode && isColumnVisible("capacity"));

const toggleColumn = (key: string) => {
  const validKeys = getValidHiddenColumnKeys();
  if (!validKeys.has(key)) return;

  const wasHidden = hiddenColumns.has(key);
  if (wasHidden) {
    hiddenColumns.delete(key);
  } else {
    hiddenColumns.add(key);
  }
  saveColumnsToStorage();

  if (wasHidden && (key === "usage" || key === "billing_type")) {
    void loadUsageSummary();
  }
  if (wasHidden && key === "capacity") {
    loadCapacitySummary();
  }
};

const columns = computed<Column[]>(() =>
  allColumns.value.filter(
    (col) => ALWAYS_VISIBLE_COLUMNS.has(col.key) || !hiddenColumns.has(col.key),
  ),
);

if (typeof window !== "undefined") {
  loadSavedColumns();
}

// Filter options
const statusOptions = computed(() => [
  { value: "", label: t("admin.groups.allStatus"), icon: "i-kubai-layers" },
  { value: "active", label: t("admin.accounts.status.active"), icon: "i-kubai-circle-check", iconClass: "text-emerald-500" },
  { value: "inactive", label: t("admin.accounts.status.inactive"), icon: "i-kubai-circle-slash" },
]);

const exclusiveOptions = computed(() => [
  { value: "", label: t("admin.groups.allGroups"), icon: "i-kubai-layers" },
  { value: "true", label: t("admin.groups.exclusive"), icon: "i-kubai-lock", iconClass: "text-amber-500" },
  { value: "false", label: t("admin.groups.nonExclusive"), icon: "i-kubai-globe", iconClass: "text-emerald-500" },
]);

const redactUpstreamErrorsFilterOptions = computed(() => [
  { value: "", label: t("admin.groups.redactUpstreamErrors.filterAll"), icon: "i-kubai-layers" },
  { value: "true", label: t("admin.groups.redactUpstreamErrors.filterEnabled"), icon: "i-kubai-eye-off", iconClass: "text-primary" },
  { value: "false", label: t("admin.groups.redactUpstreamErrors.filterDisabled"), icon: "i-kubai-eye" },
]);

const platformOptions = computed(() =>
  GROUP_PLATFORM_OPTIONS.filter(
    (option) => !authStore.isSimpleMode || option.value !== "composite",
  ),
);

const platformFilterOptions = computed(() => [
  { value: "", label: t("admin.groups.allPlatforms"), icon: "i-kubai-layers" },
  ...GROUP_PLATFORM_OPTIONS,
]);

const compositeRoutePlatformOptions = computed(() => [
  ...CONCRETE_PLATFORM_OPTIONS,
]);

const compositeRouteEndpointOptions = computed(() => [
  { value: "any", label: t("admin.groups.compositeRoutes.endpoints.any") },
  {
    value: "messages",
    label: t("admin.groups.compositeRoutes.endpoints.messages"),
  },
  {
    value: "count_tokens",
    label: t("admin.groups.compositeRoutes.endpoints.countTokens"),
  },
  {
    value: "responses",
    label: t("admin.groups.compositeRoutes.endpoints.responses"),
  },
  {
    value: "chat_completions",
    label: t("admin.groups.compositeRoutes.endpoints.chatCompletions"),
  },
  {
    value: "embeddings",
    label: t("admin.groups.compositeRoutes.endpoints.embeddings"),
  },
  { value: "images", label: t("admin.groups.compositeRoutes.endpoints.images") },
  { value: "gemini", label: t("admin.groups.compositeRoutes.endpoints.gemini") },
]);

const compositeRouteMatchOptions = computed(() => [
  { value: "exact", label: t("admin.groups.compositeRoutes.match.exact") },
  { value: "prefix", label: t("admin.groups.compositeRoutes.match.prefix") },
]);

const editStatusOptions = computed(() => [
  { value: "active", label: t("admin.accounts.status.active"), icon: "i-kubai-circle-check", iconClass: "text-emerald-500" },
  { value: "inactive", label: t("admin.accounts.status.inactive"), icon: "i-kubai-circle-slash" },
]);

const subscriptionTypeOptions = computed(() => [
  { value: "standard", label: t("admin.groups.subscription.standard"), icon: "i-kubai-wallet" },
  { value: "subscription", label: t("admin.groups.subscription.subscription"), icon: "i-kubai-credit-card", iconClass: "text-primary" },
]);

const dailyResetModeOptions = computed(() => [
  { value: "calendar", label: t("admin.groups.subscription.dailyResetCalendar"), icon: "i-kubai-calendar-days" },
  { value: "anchored_24h", label: t("admin.groups.subscription.dailyResetAnchored24h"), icon: "i-kubai-clock" },
]);

// 降级分组选项（创建时）- 仅包含 anthropic 平台且未启用 claude_code_only 的分组
const fallbackGroupOptions = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t("admin.groups.claudeCode.noFallback") },
  ];
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === "anthropic" &&
      !g.claude_code_only &&
      g.status === "active",
  );
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name });
  });
  return options;
});

// 降级分组选项（编辑时）- 排除自身
const fallbackGroupOptionsForEdit = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t("admin.groups.claudeCode.noFallback") },
  ];
  const currentId = editingGroup.value?.id;
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === "anthropic" &&
      !g.claude_code_only &&
      g.status === "active" &&
      g.id !== currentId,
  );
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name });
  });
  return options;
});

// 无效请求兜底分组选项（创建时）- 仅包含 anthropic 平台、非订阅且未配置兜底的分组
const invalidRequestFallbackOptions = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t("admin.groups.invalidRequestFallback.noFallback") },
  ];
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === "anthropic" &&
      g.status === "active" &&
      g.subscription_type !== "subscription" &&
      g.fallback_group_id_on_invalid_request === null,
  );
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name });
  });
  return options;
});

// 无效请求兜底分组选项（编辑时）- 排除自身
const invalidRequestFallbackOptionsForEdit = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t("admin.groups.invalidRequestFallback.noFallback") },
  ];
  const currentId = editingGroup.value?.id;
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === "anthropic" &&
      g.status === "active" &&
      g.subscription_type !== "subscription" &&
      g.fallback_group_id_on_invalid_request === null &&
      g.id !== currentId,
  );
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name });
  });
  return options;
});

const canCopyAccountsFromGroup = (targetPlatform: GroupPlatform, sourcePlatform: GroupPlatform) =>
  targetPlatform === "composite" || sourcePlatform === targetPlatform;

const copyAccountsGroupLabel = (g: AdminGroup) => {
  const count = g.account_count || 0;
  const platform = t("admin.groups.platforms." + g.platform);
  return `${g.name} - ${platform} (${t("admin.groups.accountsCount", { count })})`;
};

// 复制账号的源分组选项（创建时）- 相同平台；composite 分组可汇总各平台账号
const copyAccountsGroupOptions = computed(() => {
  const eligibleGroups = groups.value.filter(
    (g) =>
      canCopyAccountsFromGroup(createForm.platform, g.platform) &&
      (g.account_count || 0) > 0,
  );
  return eligibleGroups.map((g) => ({
    value: g.id,
    label: copyAccountsGroupLabel(g),
  }));
});

// 复制账号的源分组选项（编辑时）- 相同平台；composite 分组可汇总各平台账号，排除自身
const copyAccountsGroupOptionsForEdit = computed(() => {
  const currentId = editingGroup.value?.id;
  const eligibleGroups = groups.value.filter(
    (g) =>
      canCopyAccountsFromGroup(editForm.platform, g.platform) &&
      (g.account_count || 0) > 0 &&
      g.id !== currentId,
  );
  return eligibleGroups.map((g) => ({
    value: g.id,
    label: copyAccountsGroupLabel(g),
  }));
});

interface AdminGroupsInitCache {
  items: AdminGroup[];
  total: number;
  pages: number;
  pageSize: number;
  sortBy: string;
  sortOrder: "asc" | "desc";
}

const GROUPS_CACHE_KEY = "admin:groups:init";

const groups = ref<AdminGroup[]>([]);
const selectedGroupIds = ref<Array<string | number>>([]);
const bulkDeleting = ref(false);
const loading = ref(false);
const hasLoadedOnce = ref(false);
const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || groups.value.length > 0,
});
const usageMap = shallowRef<Map<number, GroupUsageSummary> | null>(null);
const usageLoading = ref(false);
const usageSummaryFailed = ref(false);
const missingUsageLabel = computed(() =>
  usageLoading.value && !usageMap.value && !usageSummaryFailed.value
    ? "—"
    : t("admin.groups.usageUnavailable"),
);
let usageSummaryStarted = false;
let usageSummaryDisposed = false;
let usageSummaryRequest: AbortController | null = null;
const capacityMap = ref<
  Map<
    number,
    {
      concurrencyUsed: number;
      concurrencyMax: number;
      sessionsUsed: number;
      sessionsMax: number;
      sessionsTracked: boolean;
      rpmUsed: number;
      rpmMax: number;
      activeUsers: number;
      activeUsersKnown: boolean;
      activeUsersWindowSeconds: number;
      runtimeKnown: boolean;
    }
  >
>(new Map());
const searchQuery = ref("");
const filters = reactive({
  platform: "",
  status: "",
  is_exclusive: "",
  redact_upstream_errors: "",
});
const groupFiltersExpanded = ref(false);
const activeGroupFilterCount = computed(() =>
  [filters.platform, filters.status, filters.is_exclusive, filters.redact_upstream_errors].filter(Boolean).length,
);
const totalActiveGroupFilters = computed(
  () => activeGroupFilterCount.value + (searchQuery.value.trim() ? 1 : 0),
);
const resetGroupFilters = () => {
  searchQuery.value = "";
  filters.platform = "";
  filters.status = "";
  filters.is_exclusive = "";
  filters.redact_upstream_errors = "";
  pagination.page = 1;
  loadGroups();
};
const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
  pages: 0,
});
const sortState = reactive({
  sort_by: "sort_order",
  sort_order: "asc" as "asc" | "desc",
});

let abortController: AbortController | null = null;

const showCreateModal = ref(false);
const showEditModal = ref(false);
const createAdvancedOpen = ref(false);
const editAdvancedOpen = ref(false);
const showDeleteDialog = ref(false);
const pendingLiveForm = ref<"create" | "edit" | null>(null);
const showUnsupportedLiveConfirm = computed(
  () => pendingLiveForm.value !== null,
);
const liveCapability = ref<{ supported: boolean; reason?: string } | null>(null);
let liveCapabilityRequest: Promise<{
  supported: boolean;
  reason?: string;
}> | null = null;
const showSortModal = ref(false);
const submitting = ref(false);
const sortSubmitting = ref(false);
const editingGroup = ref<AdminGroup | null>(null);
const deletingGroup = ref<AdminGroup | null>(null);
const duplicatingGroupIds = reactive(new Set<number>());
const showRateMultipliersModal = ref(false);
const rateMultipliersGroup = ref<AdminGroup | null>(null);
const showRPMOverridesModal = ref(false);
const rpmOverridesGroup = ref<AdminGroup | null>(null);
const autoPriorityGroup = ref<AdminGroup | null>(null);
const sortableGroups = ref<AdminGroup[]>([]);
type ConcreteGroupPlatform = Exclude<GroupPlatform, "composite">;
type CompositeRouteFormState = {
  public_model: string;
  match_type: CompositeRouteMatchType;
  target_platform: ConcreteGroupPlatform;
  upstream_model: string;
  endpoint: CompositeRouteEndpoint;
  priority: number;
  enabled: boolean;
  notes: string;
};

const showCompositeRoutesModal = ref(false);
const compositeRoutesGroup = ref<AdminGroup | null>(null);
const compositeRoutes = ref<CompositeModelRoute[]>([]);
const compositeRoutesLoading = ref(false);
const compositeRouteSaving = ref(false);
const compositeRouteEditingId = ref<number | null>(null);
const compositePreviewModel = ref("");
const compositePreviewEndpoint = ref<CompositeRouteEndpoint>("any");
const compositePreviewLoading = ref(false);
const compositePreviewDecision = ref<CompositeRouteDecision | null>(null);
const compositeRouteForm = reactive<CompositeRouteFormState>({
  public_model: "",
  match_type: "exact",
  target_platform: "openai",
  upstream_model: "",
  endpoint: "any",
  priority: 100,
  enabled: true,
  notes: "",
});
const createModelAllowlistState = reactive(createInitialModelAllowlistState());
const editModelAllowlistState = reactive(createInitialModelAllowlistState());
const createModelAllowlistLoading = ref(false);
const editModelAllowlistLoading = ref(false);
const createGroupDialogRef = ref<GroupFormDialogExpose | null>(null);
const editGroupDialogRef = ref<GroupFormDialogExpose | null>(null);

// 固定账号获取 Codex Model Manifest（仅 openai 分组编辑对话框）
const createCodexManifestDefaults = (): CodexModelsManifestConfig => ({
  enabled: false,
  account_ids: [],
  fallback_to_scheduler: false,
});
const editCodexManifestConfig = ref<CodexModelsManifestConfig>(createCodexManifestDefaults());
const editCodexManifestAccountNames = ref<Record<number, string>>({});
const modelAllowlistCandidatesTracker = createModelAllowlistCandidatesTracker();
const createModelAllowlistSelectedCount = computed(
  () => createModelAllowlistState.items.filter((item) => item.selected).length,
);
const editModelAllowlistSelectedCount = computed(
  () => editModelAllowlistState.items.filter((item) => item.selected).length,
);
const createAllowlistCustomEntry = ref("");
const editAllowlistCustomEntry = ref("");
const createAllowlistCustomErrorKey = ref<string | null>(null);
const editAllowlistCustomErrorKey = ref<string | null>(null);
const submitCreateAllowlistCustomEntry = () => {
  const error = addCustomModelAllowlistItem(
    createModelAllowlistState,
    createAllowlistCustomEntry.value,
  );
  if (error === null) {
    createAllowlistCustomEntry.value = "";
    createAllowlistCustomErrorKey.value = null;
  } else {
    createAllowlistCustomErrorKey.value = `admin.groups.modelAllowlist.errors.${error}`;
  }
};
const submitEditAllowlistCustomEntry = () => {
  const error = addCustomModelAllowlistItem(
    editModelAllowlistState,
    editAllowlistCustomEntry.value,
  );
  if (error === null) {
    editAllowlistCustomEntry.value = "";
    editAllowlistCustomErrorKey.value = null;
  } else {
    editAllowlistCustomErrorKey.value = `admin.groups.modelAllowlist.errors.${error}`;
  }
};

const createForm = reactive<GroupFormState>(createDefaultGroupForm());

type SimpleAccount = GroupSimpleAccount;
type ModelRoutingRule = GroupModelRoutingRule;

// 创建表单的模型路由规则
const createModelRoutingRules = ref<ModelRoutingRule[]>([]);

// 编辑表单的模型路由规则
const editModelRoutingRules = ref<ModelRoutingRule[]>([]);

// 规则对象稳定 key（避免使用 index 导致状态错位）
const resolveCreateRuleKey =
  createStableObjectKeyResolver<ModelRoutingRule>("create-rule");
const resolveEditRuleKey =
  createStableObjectKeyResolver<ModelRoutingRule>("edit-rule");
const resolveCreateMessagesDispatchRowKey =
  createStableObjectKeyResolver<MessagesDispatchMappingRow>(
    "create-messages-dispatch-row",
  );
const resolveEditMessagesDispatchRowKey =
  createStableObjectKeyResolver<MessagesDispatchMappingRow>(
    "edit-messages-dispatch-row",
  );

const getCreateRuleRenderKey = (rule: ModelRoutingRule) =>
  resolveCreateRuleKey(rule);
const getEditRuleRenderKey = (rule: ModelRoutingRule) =>
  resolveEditRuleKey(rule);
const getCreateMessagesDispatchRowKey = (row: MessagesDispatchMappingRow) =>
  resolveCreateMessagesDispatchRowKey(row);
const getEditMessagesDispatchRowKey = (row: MessagesDispatchMappingRow) =>
  resolveEditMessagesDispatchRowKey(row);

const getCreateRuleSearchKey = (rule: ModelRoutingRule) =>
  `create-${resolveCreateRuleKey(rule)}`;
const getEditRuleSearchKey = (rule: ModelRoutingRule) =>
  `edit-${resolveEditRuleKey(rule)}`;

const getRuleSearchKey = (rule: ModelRoutingRule, isEdit: boolean = false) => {
  return isEdit ? getEditRuleSearchKey(rule) : getCreateRuleSearchKey(rule);
};

// 账号搜索相关状态
const accountSearchKeyword = ref<Record<string, string>>({});
const accountSearchResults = ref<Record<string, SimpleAccount[]>>({});
const showAccountDropdown = ref<Record<string, boolean>>({});
const accountSearchContainerRefs = ref<Record<string, HTMLElement | null>>({});
const accountSearchDropdownRefs = ref<Record<string, HTMLElement | null>>({});
const accountSearchDropdownStyles = ref<Record<string, Record<string, string>>>({});
const accountSearchTeleportTargets = ref<Record<string, string | HTMLElement>>({});
const MAX_ACCOUNT_SEARCH_DROPDOWN_HEIGHT = 192;

const setAccountSearchContainerRef = (key: string, el: unknown) => {
  if (el instanceof HTMLElement) {
    accountSearchContainerRefs.value[key] = el;
  } else {
    delete accountSearchContainerRefs.value[key];
  }
};

const setAccountSearchDropdownRef = (key: string, el: unknown) => {
  if (el instanceof HTMLElement) {
    accountSearchDropdownRefs.value[key] = el;
  } else {
    delete accountSearchDropdownRefs.value[key];
  }
};

const resolveAccountSearchTeleportTarget = (
  el: HTMLElement | null | undefined,
): string | HTMLElement =>
  el?.closest(".base-dialog")?.querySelector<HTMLElement>("[data-base-dialog-portal]") ??
  "body";

const updateAccountSearchDropdownPosition = (key: string) => {
  const container = accountSearchContainerRefs.value[key];
  const rect = container?.getBoundingClientRect();
  if (!rect) return;
  accountSearchTeleportTargets.value[key] = resolveAccountSearchTeleportTarget(container);
  const padding = 8;
  const gap = 4;
  const width = Math.min(Math.max(rect.width, 200), window.innerWidth - padding * 2);
  const left = Math.min(
    Math.max(rect.left, padding),
    Math.max(padding, window.innerWidth - width - padding),
  );
  const measuredHeight =
    accountSearchDropdownRefs.value[key]?.offsetHeight ||
    MAX_ACCOUNT_SEARCH_DROPDOWN_HEIGHT;
  const spaceBelow = window.innerHeight - padding - (rect.bottom + gap);
  const spaceAbove = rect.top - gap - padding;
  const flipAbove = spaceBelow < measuredHeight && spaceAbove > spaceBelow;
  if (flipAbove) {
    const maxHeight = Math.max(80, Math.min(MAX_ACCOUNT_SEARCH_DROPDOWN_HEIGHT, spaceAbove));
    accountSearchDropdownStyles.value[key] = {
      top: "auto",
      bottom: `${window.innerHeight - (rect.top - gap)}px`,
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      transformOrigin: "bottom left",
    };
  } else {
    const maxHeight = Math.max(80, Math.min(MAX_ACCOUNT_SEARCH_DROPDOWN_HEIGHT, spaceBelow));
    accountSearchDropdownStyles.value[key] = {
      top: `${Math.max(padding, rect.bottom + gap)}px`,
      bottom: "auto",
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      transformOrigin: "top left",
    };
  }
};

const syncAccountSearchDropdown = (key: string) => {
  updateAccountSearchDropdownPosition(key);
  void nextTick(() => updateAccountSearchDropdownPosition(key));
};

const updateAllOpenAccountSearchDropdowns = () => {
  for (const key of Object.keys(showAccountDropdown.value)) {
    if (showAccountDropdown.value[key]) {
      updateAccountSearchDropdownPosition(key);
    }
  }
};

const clearAccountSearchStateByKey = (key: string) => {
  delete accountSearchKeyword.value[key];
  delete accountSearchResults.value[key];
  delete showAccountDropdown.value[key];
  delete accountSearchDropdownStyles.value[key];
  delete accountSearchTeleportTargets.value[key];
};

const clearAllAccountSearchState = () => {
  accountSearchKeyword.value = {};
  accountSearchResults.value = {};
  showAccountDropdown.value = {};
  accountSearchDropdownStyles.value = {};
  accountSearchTeleportTargets.value = {};
};

const accountSearchRunner = useKeyedDebouncedSearch<SimpleAccount[]>({
  delay: 300,
  search: async (keyword, { signal }) => {
    const res = await adminAPI.accounts.list(
      1,
      20,
      {
        search: keyword,
        platform: "anthropic",
      },
      { signal },
    );
    return res.items.map((account) => ({ id: account.id, name: account.name }));
  },
  onSuccess: (key, result) => {
    accountSearchResults.value[key] = result;
    if (showAccountDropdown.value[key]) {
      syncAccountSearchDropdown(key);
    }
  },
  onError: (key) => {
    accountSearchResults.value[key] = [];
  },
});

// 搜索账号（仅限 anthropic 平台）
const searchAccounts = (key: string) => {
  showAccountDropdown.value[key] = true;
  syncAccountSearchDropdown(key);
  accountSearchRunner.trigger(key, accountSearchKeyword.value[key] || "");
};

const searchAccountsByRule = (
  rule: ModelRoutingRule,
  isEdit: boolean = false,
) => {
  searchAccounts(getRuleSearchKey(rule, isEdit));
};

// 选择账号
const selectAccount = (
  rule: ModelRoutingRule,
  account: SimpleAccount,
  isEdit: boolean = false,
) => {
  if (!rule) return;

  // 检查是否已选择
  if (!rule.accounts.some((a) => a.id === account.id)) {
    rule.accounts.push(account);
  }

  // 清空搜索
  const key = getRuleSearchKey(rule, isEdit);
  accountSearchKeyword.value[key] = "";
  showAccountDropdown.value[key] = false;
};

// 移除已选账号
const removeSelectedAccount = (
  rule: ModelRoutingRule,
  accountId: number,
  _isEdit: boolean = false,
) => {
  if (!rule) return;

  rule.accounts = rule.accounts.filter((a) => a.id !== accountId);
};

// 切换创建表单的模型系列选择
const toggleCreateScope = (scope: string) => {
  const idx = createForm.supported_model_scopes.indexOf(scope);
  if (idx === -1) {
    createForm.supported_model_scopes.push(scope);
  } else {
    createForm.supported_model_scopes.splice(idx, 1);
  }
};

// 切换编辑表单的模型系列选择
const toggleEditScope = (scope: string) => {
  const idx = editForm.supported_model_scopes.indexOf(scope);
  if (idx === -1) {
    editForm.supported_model_scopes.push(scope);
  } else {
    editForm.supported_model_scopes.splice(idx, 1);
  }
};

// 处理账号搜索输入框聚焦
const onAccountSearchFocus = (
  rule: ModelRoutingRule,
  isEdit: boolean = false,
) => {
  const key = getRuleSearchKey(rule, isEdit);
  showAccountDropdown.value[key] = true;
  syncAccountSearchDropdown(key);
  // 如果没有搜索结果，触发一次搜索
  if (!accountSearchResults.value[key]?.length) {
    searchAccounts(key);
  }
};

const createAccountSearchBridge = computed<GroupAccountSearchBridge>(() => ({
  keyword: accountSearchKeyword.value,
  results: accountSearchResults.value,
  showDropdown: showAccountDropdown.value,
  dropdownStyles: accountSearchDropdownStyles.value,
  teleportTargets: accountSearchTeleportTargets.value,
  setContainerRef: setAccountSearchContainerRef,
  setDropdownRef: setAccountSearchDropdownRef,
  searchByRule: (rule) => searchAccountsByRule(rule, false),
  onFocus: (rule) => onAccountSearchFocus(rule, false),
  selectAccount: (rule, account) => selectAccount(rule, account, false),
  removeSelectedAccount: (rule, accountId) => removeSelectedAccount(rule, accountId, false),
  getRuleRenderKey: getCreateRuleRenderKey,
  getRuleSearchKey: getCreateRuleSearchKey,
}));

const editAccountSearchBridge = computed<GroupAccountSearchBridge>(() => ({
  keyword: accountSearchKeyword.value,
  results: accountSearchResults.value,
  showDropdown: showAccountDropdown.value,
  dropdownStyles: accountSearchDropdownStyles.value,
  teleportTargets: accountSearchTeleportTargets.value,
  setContainerRef: setAccountSearchContainerRef,
  setDropdownRef: setAccountSearchDropdownRef,
  searchByRule: (rule) => searchAccountsByRule(rule, true),
  onFocus: (rule) => onAccountSearchFocus(rule, true),
  selectAccount: (rule, account) => selectAccount(rule, account, true),
  removeSelectedAccount: (rule, accountId) => removeSelectedAccount(rule, accountId, true),
  getRuleRenderKey: getEditRuleRenderKey,
  getRuleSearchKey: getEditRuleSearchKey,
}));

// 添加创建表单的路由规则
const addCreateRoutingRule = () => {
  createModelRoutingRules.value.push({ pattern: "", accounts: [] });
};

// 删除创建表单的路由规则
const removeCreateRoutingRule = (rule: ModelRoutingRule) => {
  const index = createModelRoutingRules.value.indexOf(rule);
  if (index === -1) return;

  const key = getCreateRuleSearchKey(rule);
  accountSearchRunner.clearKey(key);
  clearAccountSearchStateByKey(key);
  createModelRoutingRules.value.splice(index, 1);
};

// 添加编辑表单的路由规则
const addEditRoutingRule = () => {
  editModelRoutingRules.value.push({ pattern: "", accounts: [] });
};

// 删除编辑表单的路由规则
const removeEditRoutingRule = (rule: ModelRoutingRule) => {
  const index = editModelRoutingRules.value.indexOf(rule);
  if (index === -1) return;

  const key = getEditRuleSearchKey(rule);
  accountSearchRunner.clearKey(key);
  clearAccountSearchStateByKey(key);
  editModelRoutingRules.value.splice(index, 1);
};

const resetModelAllowlistState = (
  state: typeof createModelAllowlistState,
  config?: Parameters<typeof createInitialModelAllowlistState>[0],
) => {
  const fresh = createInitialModelAllowlistState(config);
  state.enabled = fresh.enabled;
  state.savedModels = fresh.savedModels;
  state.items = fresh.items;
};

const loadModelAllowlistCandidates = async (
  mode: "create" | "edit",
  groupID: number,
  platform: GroupPlatform,
) => {
  if (authStore.isSimpleMode) return;
  const request = { mode, groupID, platform };
  const requestID = modelAllowlistCandidatesTracker.next(request);
  const state = mode === "create" ? createModelAllowlistState : editModelAllowlistState;
  const loadingRef = mode === "create" ? createModelAllowlistLoading : editModelAllowlistLoading;
  loadingRef.value = true;
  try {
    const models = await adminAPI.groups.getModelAllowlistCandidates(groupID, platform);
    if (!modelAllowlistCandidatesTracker.isCurrent(requestID, request)) {
      return;
    }
    setModelAllowlistCandidates(state, models);
  } catch (error) {
    if (!modelAllowlistCandidatesTracker.isCurrent(requestID, request)) {
      return;
    }
    console.error("Error loading group models list candidates:", error);
  } finally {
    if (modelAllowlistCandidatesTracker.isCurrent(requestID, request)) {
      loadingRef.value = false;
    }
  }
};

const moveCreateModelAllowlistItem = (fromIndex: number, toIndex: number) => {
  moveModelAllowlistItem(createModelAllowlistState, fromIndex, toIndex);
};

const moveEditModelAllowlistItem = (fromIndex: number, toIndex: number) => {
  moveModelAllowlistItem(editModelAllowlistState, fromIndex, toIndex);
};

// 将 UI 格式的路由规则转换为 API 格式
const convertRoutingRulesToApiFormat = (
  rules: ModelRoutingRule[],
): Record<string, number[]> | null => {
  const result: Record<string, number[]> = {};
  let hasValidRules = false;

  for (const rule of rules) {
    const pattern = rule.pattern.trim();
    if (!pattern) continue;

    const accountIds = rule.accounts.map((a) => a.id).filter((id) => id > 0);

    if (accountIds.length > 0) {
      result[pattern] = accountIds;
      hasValidRules = true;
    }
  }

  return hasValidRules ? result : null;
};

// 编辑弹窗里的账号名称只是展示用，不能挡在打开弹窗前面：旧实现逐个 await 账号详情，
// 规则一多，点「编辑」就要等好几秒。这里先同步铺出 #id 占位，弹窗立刻打开，
// 名称再按小并发补齐。
const editAccountNameCache = new Map<number, string>();

const buildRoutingRulesFromApiFormat = (
  apiFormat: Record<string, number[]> | null,
): ModelRoutingRule[] => {
  if (!apiFormat) return [];
  return Object.entries(apiFormat).map(([pattern, accountIds]) => ({
    pattern,
    accounts: accountIds.map((id) => ({
      id,
      name: editAccountNameCache.get(id) ?? `#${id}`,
    })),
  }));
};

const resolveAccountNames = async (
  ids: number[],
  onName: (id: number, name: string) => void,
) => {
  const unique = [...new Set(ids)];
  const pending: number[] = [];
  for (const id of unique) {
    const cached = editAccountNameCache.get(id);
    if (cached) onName(id, cached);
    else pending.push(id);
  }
  if (pending.length === 0) return;

  const CONCURRENCY = 4;
  let cursor = 0;
  const worker = async () => {
    while (cursor < pending.length) {
      const id = pending[cursor];
      cursor += 1;
      try {
        const account = await adminAPI.accounts.getById(id);
        editAccountNameCache.set(id, account.name);
        onName(id, account.name);
      } catch {
        // 无法解析名称时仍显示 #<id>，提示管理员清理脏 ID。
      }
    }
  };
  await Promise.all(
    Array.from({ length: Math.min(CONCURRENCY, pending.length) }, worker),
  );
};

const hydrateEditRoutingRuleNames = async (rules: ModelRoutingRule[]) => {
  const ids = rules.flatMap((rule) => rule.accounts.map((account) => account.id));
  if (ids.length === 0) return;
  await resolveAccountNames(ids, (id, name) => {
    for (const rule of editModelRoutingRules.value) {
      const target = rule.accounts.find((account) => account.id === id);
      if (target && target.name !== name) target.name = name;
    }
  });
};

const editForm = reactive<GroupFormState>(
  createDefaultGroupForm({ status: "active", default_mapped_model: "" }),
);

type BatchImagePricingResetState = {
  platform: GroupPlatform;
  allow_image_generation: boolean;
  allow_batch_image_generation: boolean;
  batch_image_discount_multiplier: number;
  batch_image_hold_multiplier: number;
};

const resetDisabledBatchImagePricing = (
  form: BatchImagePricingResetState,
) => {
  if (form.platform !== "gemini" || !form.allow_image_generation) {
    form.allow_batch_image_generation = false;
  }
  if (!form.allow_batch_image_generation) {
    form.batch_image_discount_multiplier = 0.5;
    form.batch_image_hold_multiplier = 0.6;
  }
};

// 根据分组类型返回不同的删除确认消息
const deleteConfirmMessage = computed(() => {
  if (!deletingGroup.value) {
    return "";
  }
  if (deletingGroup.value.subscription_type === "subscription") {
    return t("admin.groups.deleteConfirmSubscription", {
      name: deletingGroup.value.name,
    });
  }
  return t("admin.groups.deleteConfirm", { name: deletingGroup.value.name });
});

const loadLiveCapability = async () => {
  if (liveCapability.value) return liveCapability.value;
  if (!liveCapabilityRequest) {
    liveCapabilityRequest = adminAPI.groups
      .getLiveCapability()
      .catch(() => ({ supported: false }))
      .finally(() => {
        liveCapabilityRequest = null;
      });
  }
  liveCapability.value = await liveCapabilityRequest;
  return liveCapability.value ?? { supported: false };
};

const toggleLive = async (target: "create" | "edit") => {
  const form = target === "create" ? createForm : editForm;
  if (form.allow_live) {
    form.allow_live = false;
    return;
  }
  const capability = await loadLiveCapability();
  if (capability.supported) {
    form.allow_live = true;
    return;
  }
  pendingLiveForm.value = target;
};

const confirmUnsupportedLive = () => {
  if (pendingLiveForm.value === "create") createForm.allow_live = true;
  if (pendingLiveForm.value === "edit") editForm.allow_live = true;
  pendingLiveForm.value = null;
};

const cancelUnsupportedLive = () => {
  pendingLiveForm.value = null;
};

const isDefaultGroupsQuery = () =>
  pagination.page === 1 &&
  !searchQuery.value.trim() &&
  !filters.platform &&
  !filters.status &&
  !filters.is_exclusive &&
  !filters.redact_upstream_errors;

const fetchGroups = async (silent = false) => {
  if (abortController) {
    abortController.abort();
  }
  const currentController = new AbortController();
  abortController = currentController;
  const { signal } = currentController;
  const cacheGen = getViewCacheGeneration();
  const isSilent = silent === true && hasLoadedOnce.value;
  if (!isSilent) {
    loading.value = true;
  }
  try {
    const response = await adminAPI.groups.list(
      pagination.page,
      pagination.page_size,
      {
        platform: (filters.platform as GroupPlatform) || undefined,
        status: filters.status as any,
        is_exclusive: !authStore.isSimpleMode && filters.is_exclusive
          ? filters.is_exclusive === "true"
          : undefined,
        redact_upstream_errors: !authStore.isSimpleMode && filters.redact_upstream_errors
          ? filters.redact_upstream_errors === "true"
          : undefined,
        search: searchQuery.value.trim() || undefined,
        sort_by: sortState.sort_by,
        sort_order: sortState.sort_order,
      },
      { signal },
    );
    if (signal.aborted || !isViewCacheGenerationCurrent(cacheGen)) return;
    if (response.pages > 0 && pagination.page > response.pages) {
      pagination.page = response.pages;
      void fetchGroups(false);
      return;
    }
    groups.value = response.items;
    selectedGroupIds.value = [];
    pagination.total = response.total;
    pagination.pages = response.pages;
    hasLoadedOnce.value = true;
    if (isDefaultGroupsQuery()) {
      setViewCache<AdminGroupsInitCache>(GROUPS_CACHE_KEY, {
        items: response.items,
        total: response.total,
        pages: response.pages,
        pageSize: pagination.page_size,
        sortBy: sortState.sort_by,
        sortOrder: sortState.sort_order,
      }, { generation: cacheGen });
    }
    void loadUsageSummary();
    if (hasVisibleCapacityColumn.value) {
      loadCapacitySummary();
    }
  } catch (error: any) {
    if (
      signal.aborted ||
      error?.name === "AbortError" ||
      error?.code === "ERR_CANCELED"
    ) {
      return;
    }
    if (!isSilent) {
      appStore.showError(t("admin.groups.failedToLoad"));
    }
    console.error("Error loading groups:", error);
  } finally {
    if (abortController === currentController && !signal.aborted) {
      loading.value = false;
    }
  }
};

const loadGroups = () => fetchGroups(false);

const formatCost = (cost: number): string => {
  if (cost >= 1000) return cost.toFixed(0);
  if (cost >= 100) return cost.toFixed(1);
  return cost.toFixed(2);
};

const formatUsd = (cost: number | null | undefined): string =>
  `$${formatCost(cost ?? 0)}`;

const formatGroupUsageCost = (groupID: number, key: keyof Omit<GroupUsageSummary, "group_id">): string => {
  const amount = usageMap.value?.get(groupID)?.[key];
  return amount == null ? missingUsageLabel.value : formatUsd(amount);
};

const getQuotaUsageClass = (
  used: number | undefined,
  limit: number | null | undefined,
): string => {
  if (used == null || usageSummaryFailed.value) {
    return "font-medium text-dimmed";
  }
  if (!limit || limit <= 0) {
    return "font-medium text-default";
  }
  const ratio = used / limit;
  if (ratio >= 1) {
    return "font-semibold text-red-600 dark:text-red-400";
  }
  if (ratio >= 0.8) {
    return "font-semibold text-amber-600 dark:text-amber-400";
  }
  return "font-medium text-default";
};

const loadUsageSummary = async (refresh = false) => {
  // The summary covers all groups, not the current page or filters.
  if (usageSummaryDisposed || !hasVisibleUsageSummaryConsumer.value || (!refresh && usageSummaryStarted)) return;

  const request = new AbortController();
  const previous = usageSummaryRequest;
  usageSummaryRequest = request;
  previous?.abort();
  usageSummaryStarted = true;
  usageLoading.value = true;
  try {
    const data = await adminAPI.groups.getUsageSummary({ signal: request.signal });
    if (usageSummaryRequest !== request) return;

    usageMap.value = new Map(data.map((item) => [item.group_id, item]));
    usageSummaryFailed.value = false;
  } catch {
    if (usageSummaryRequest === request) usageSummaryFailed.value = true;
  } finally {
    if (usageSummaryRequest === request) {
      usageSummaryRequest = null;
      usageLoading.value = false;
    }
  }
};

const refreshGroups = () => {
  void loadUsageSummary(true);
  return loadGroups();
};

const loadCapacitySummary = async () => {
  if (!hasVisibleCapacityColumn.value) {
    return;
  }
  try {
    const data = await adminAPI.groups.getCapacitySummary();
    const map = new Map<
      number,
    {
      concurrencyUsed: number;
      concurrencyMax: number;
      sessionsUsed: number;
      sessionsMax: number;
      sessionsTracked: boolean;
      rpmUsed: number;
      rpmMax: number;
      activeUsers: number;
      activeUsersKnown: boolean;
      activeUsersWindowSeconds: number;
      runtimeKnown: boolean;
    }
    >();
    for (const item of data) {
      map.set(item.group_id, {
        concurrencyUsed: item.concurrency_used,
        concurrencyMax: item.concurrency_max,
        sessionsUsed: item.sessions_used,
        sessionsMax: item.sessions_max,
        sessionsTracked: item.sessions_tracked ?? (item.sessions_max > 0 || item.sessions_used > 0),
        rpmUsed: item.rpm_used,
        rpmMax: item.rpm_max,
        activeUsers: item.active_users ?? 0,
        activeUsersKnown: item.active_users_known === true,
        activeUsersWindowSeconds: item.active_users_window_seconds ?? 300,
        runtimeKnown: item.runtime_known !== false,
      });
    }
    capacityMap.value = map;
  } catch (error) {
    console.error("Error loading group capacity summary:", error);
  }
};

let searchTimeout: ReturnType<typeof setTimeout>;
const handleSearch = () => {
  clearTimeout(searchTimeout);
  searchTimeout = setTimeout(() => {
    pagination.page = 1;
    loadGroups();
  }, 300);
};

const handlePageChange = (page: number) => {
  pagination.page = page;
  loadGroups();
};

const handleFilterChange = () => {
  pagination.page = 1;
  loadGroups();
};

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize;
  pagination.page = 1;
  loadGroups();
};

const handleSort = (key: string, order: 'asc' | 'desc') => {
  sortState.sort_by = key;
  sortState.sort_order = order;
  pagination.page = 1;
  loadGroups();
};

const openCreateModal = () => {
  showCreateModal.value = true;
  loadModelAllowlistCandidates("create", 0, createForm.platform);
};

const closeCreateModal = () => {
  showCreateModal.value = false;
  createModelRoutingRules.value.forEach((rule) => {
    accountSearchRunner.clearKey(getCreateRuleSearchKey(rule));
  });
  clearAllAccountSearchState();
  Object.assign(createForm, createDefaultGroupForm());
  createRedactUpstreamErrorsTouched.value = false;
  createGroupDialogRef.value?.resetReasoningEffortPolicyValidation();
  resetModelAllowlistState(createModelAllowlistState);
  createModelRoutingRules.value = [];
};

const normalizeOptionalLimit = (
  value: number | string | null | undefined,
): number | null => {
  if (value === null || value === undefined) {
    return null;
  }

  if (typeof value === "string") {
    const trimmed = value.trim();
    if (!trimmed) {
      return null;
    }
    const parsed = Number(trimmed);
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : null;
  }

  return Number.isFinite(value) && value >= 0 ? value : null;
};

const normalizeRateMultiplier = (
  value: number | string | null | undefined,
): number => {
  if (value === null || value === undefined || value === "") {
    return 1;
  }
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : 1;
};

// 利润控制表单辅助（换算与校验逻辑见 groupsProfitControl.ts，便于单测）。
const percentToDecimal = profitPercentToDecimal;
const decimalToPercent = profitDecimalToPercent;

const validateProfitControlForm = (form: ProfitControlFormState): boolean => {
  const errorKey = validateProfitControlFormState(form);
  if (errorKey) {
    appStore.showError(t(`admin.groups.profitControl.${errorKey}`));
    return false;
  }
  return true;
};

const validateDeepseekToolPrices = (form: {
  platform: string;
  tool_rate_independent: boolean;
  tool_rate_multiplier: number | string | null;
  search_price_per_1k: number | string | null;
  fetch_price_per_1k: number | string | null;
  ocr_price_per_1k_pages: number | string | null;
  audio_tts_price_per_million_chars: number | string | null;
  audio_stt_price_per_hour: number | string | null;
}): boolean => {
  if (form.platform !== "deepseek") return true;
  const prices = [
    form.search_price_per_1k,
    form.fetch_price_per_1k,
    form.ocr_price_per_1k_pages,
    form.audio_tts_price_per_million_chars,
    form.audio_stt_price_per_hour,
  ];
  if (prices.some(price => price !== null && price !== "" && (!Number.isFinite(Number(price)) || Number(price) < 0))) {
    appStore.showError(t("admin.groups.explicitPricing.invalidDeepseekToolPrice"));
    return false;
  }
  if (
    form.tool_rate_independent &&
    form.tool_rate_multiplier !== null &&
    form.tool_rate_multiplier !== "" &&
    (!Number.isFinite(Number(form.tool_rate_multiplier)) || Number(form.tool_rate_multiplier) < 0)
  ) {
    appStore.showError(t("admin.groups.explicitPricing.invalidDeepseekToolPrice"));
    return false;
  }
  return true;
};

// Fast / UltraFast 档位倍率：规则见 groupsOpenAIFast.ts；不合法就报错并把焦点放到那个输入框。
const validateOpenAITierMultipliers = (
  idPrefix: "create" | "edit",
  form: {
    platform: string;
    free_openai_fast: boolean;
    openai_fast_multiplier: unknown;
    openai_ultrafast_multiplier: unknown;
  },
): boolean => {
  const invalid = findInvalidOpenAITierMultiplier(form.platform, form);
  if (!invalid) return true;
  appStore.showError(
    t("admin.groups.openaiFast.tierMultiplier.invalid", {
      name:
        invalid.tier === "fast"
          ? t("admin.groups.openaiFast.tierMultiplier.fastLabel")
          : t("admin.groups.openaiFast.tierMultiplier.ultrafastLabel"),
    }),
  );
  document
    .getElementById(openAITierMultiplierInputId(idPrefix, invalid.tier))
    ?.focus();
  return false;
};

const buildGroupSubmitPayload = (
  mode: "create" | "edit",
  form: GroupFormState,
  routingRules: ModelRoutingRule[],
  allowlistState: typeof createModelAllowlistState,
) => {
  const { video_model_prices: _formVideoModelPrices, ...baseForm } = form;
  const videoModelPrices = serializeVideoModelPrices(form.video_model_prices);
  const emptyToNull = (v: any) => (v === "" ? null : v);
  const normalizePrice = mode === "edit"
    ? (v: any) => (v === "" || v === null ? -1 : v)
    : emptyToNull;

  const payload: Record<string, any> = {
    ...baseForm,
    subsite_only:
      form.subscription_type !== "subscription" &&
      (mode === "create" || !editingGroup.value?.is_self_operated) &&
      Boolean(form.subsite_only),
    force_openai_fast: normalizeGroupOpenAIFast(form.platform, form.force_openai_fast),
    free_openai_fast: normalizeGroupOpenAIFast(form.platform, form.free_openai_fast),
    ...buildOpenAITierMultiplierPayload(form.platform, form),
    model_pricing: groupPricingToAPI(form.model_pricing, form.platform),
    daily_reset_mode:
      form.subscription_type === "subscription" ? form.daily_reset_mode : "calendar",
    daily_limit_usd: emptyToNull(normalizeOptionalLimit(form.daily_limit_usd as number | string | null)),
    weekly_limit_usd: emptyToNull(normalizeOptionalLimit(form.weekly_limit_usd as number | string | null)),
    monthly_limit_usd: emptyToNull(normalizeOptionalLimit(form.monthly_limit_usd as number | string | null)),
    ...(mode === "edit" || Object.keys(videoModelPrices).length > 0
      ? { video_model_prices: videoModelPrices }
      : {}),
    model_routing: convertRoutingRulesToApiFormat(routingRules),
    model_allowlist: buildModelAllowlistConfig(allowlistState),
    codex_models_manifest_config:
      mode === "edit" && form.platform === "openai"
        ? {
            enabled: editCodexManifestConfig.value.enabled,
            account_ids: [...editCodexManifestConfig.value.account_ids],
            fallback_to_scheduler: editCodexManifestConfig.value.fallback_to_scheduler,
          }
        : createCodexManifestDefaults(),
    supported_model_scopes: normalizeSupportedModelScopesForPlatform(
      form.platform,
      form.supported_model_scopes,
    ),
    cross_protocol_conversion_enabled: form.cross_protocol_conversion_enabled,
    save_response_msg_id:
      form.platform === "anthropic" && Boolean(form.save_response_msg_id),
    redact_upstream_errors: Boolean(form.redact_upstream_errors),
    auto_priority_by_rate_enabled:
      form.platform !== "composite" && Boolean(form.auto_priority_by_rate_enabled),
    strict_messages_validation: Boolean(form.strict_messages_validation),
    messages_dispatch_model_config:
      form.platform === "openai"
        ? messagesDispatchFormStateToConfig({
            allow_messages_dispatch: form.allow_messages_dispatch,
            opus_mapped_model: form.opus_mapped_model,
            sonnet_mapped_model: form.sonnet_mapped_model,
            haiku_mapped_model: form.haiku_mapped_model,
            exact_model_mappings: form.exact_model_mappings,
          })
        : undefined,
    reasoning_effort_mappings: reasoningEffortMappingsToAPI(form.reasoning_effort_mappings),
    profit_control_enabled:
      isProfitControlPlatform(form.platform) && form.profit_control_enabled,
    profit_min_margin: percentToDecimal(form.profit_min_margin_percent),
    profit_safety_buffer: percentToDecimal(form.profit_safety_buffer_percent),
  };

  if (mode === "edit") {
    payload.fallback_group_id =
      form.fallback_group_id === null ? 0 : form.fallback_group_id;
    payload.fallback_group_id_on_invalid_request =
      form.fallback_group_id_on_invalid_request === null
        ? 0
        : form.fallback_group_id_on_invalid_request;
  }

  delete payload.profit_min_margin_percent;
  delete payload.profit_safety_buffer_percent;
  payload.image_rate_multiplier = normalizeRateMultiplier(payload.image_rate_multiplier);
  resetDisabledBatchImagePricing(payload as BatchImagePricingResetState);
  payload.batch_image_discount_multiplier = normalizeRateMultiplier(
    payload.batch_image_discount_multiplier,
  );
  payload.batch_image_hold_multiplier = normalizeRateMultiplier(
    payload.batch_image_hold_multiplier,
  );
  payload.video_rate_multiplier = normalizeRateMultiplier(payload.video_rate_multiplier);
  if (form.platform === "deepseek") {
    payload.tool_rate_independent = Boolean(form.tool_rate_independent);
    payload.tool_rate_multiplier = normalizeRateMultiplier(payload.tool_rate_multiplier);
  } else {
    payload.tool_rate_independent = false;
    payload.tool_rate_multiplier = 1;
  }

  for (const field of [
    "image_price_1k",
    "image_price_2k",
    "image_price_4k",
    "video_price_480p",
    "video_price_720p",
    "video_price_1080p",
    "grok_moderation_refusal_price",
    "search_price_per_1k",
    "fetch_price_per_1k",
    "ocr_price_per_1k_pages",
    "audio_realtime_price_per_min",
    "audio_tts_price_per_million_chars",
    "audio_stt_price_per_hour",
    "web_search_price_per_call",
  ]) {
    payload[field] = normalizePrice(payload[field]);
  }

  payload.search_provider_base_url = (form.search_provider_base_url ?? "").trim();
  if (mode === "create") {
    payload.search_provider_api_key = (form.search_provider_api_key ?? "").trim();
  } else if ((form.search_provider_api_key ?? "").trim()) {
    payload.search_provider_api_key = form.search_provider_api_key.trim();
  } else if (form.clearSearchProviderKey) {
    payload.search_provider_api_key = "";
  } else {
    delete payload.search_provider_api_key;
  }

  payload.peak_rate_enabled = form.peak_rate_enabled;
  payload.peak_start = form.peak_start;
  payload.peak_end = form.peak_end;
  payload.peak_rate_multiplier = normalizeRateMultiplier(form.peak_rate_multiplier);
  return payload;
};

const handleCreateGroup = async () => {
  if (!createForm.name.trim()) {
    appStore.showError(t("admin.groups.nameRequired"));
    return;
  }
  if (
    supportsReasoningEffortPolicyPlatform(createForm.platform) &&
    createGroupDialogRef.value &&
    !createGroupDialogRef.value.validateReasoningEffortPolicy()
  ) {
    return;
  }
  if (
    !validateProfitControlForm(createForm) ||
    !validateDeepseekToolPrices(createForm) ||
    !validateOpenAITierMultipliers("create", createForm) ||
    !validateGroupModelPricing(createForm.model_pricing)
  ) {
    return;
  }
  // 模型白名单：开启且没有任何条目时阻止提交，与后端 400 对齐。
  if (
    createModelAllowlistState.enabled &&
    createModelAllowlistSelectedCount.value === 0
  ) {
    appStore.showError(t("admin.groups.modelAllowlist.emptySelectionError"));
    return;
  }
  submitting.value = true;
  try {
    const requestData = buildGroupSubmitPayload(
      "create",
      createForm,
      createModelRoutingRules.value,
      createModelAllowlistState,
    );
    const payload = authStore.isSimpleMode
      ? {
          name: createForm.name,
          description: createForm.description,
          platform: createForm.platform,
        }
      : requestData;
    await adminAPI.groups.create(payload as any);
    invalidateViewCache("admin:groups");
    appStore.showSuccess(t("admin.groups.groupCreated"));
    closeCreateModal();
    void refreshGroups();
    // Only advance tour if active, on submit step, and creation succeeded
    if (onboardingStore.isCurrentStep('[data-tour="group-form-submit"]')) {
      onboardingStore.nextStep(500);
    }
  } catch (error: any) {
    appStore.showError(
      extractApiErrorMessage(error, t("admin.groups.failedToCreate")),
    );
    console.error("Error creating group:", error);
    // Don't advance tour on error
  } finally {
    submitting.value = false;
  }
};

const handleEdit = async (group: AdminGroup) => {
  editingGroup.value = group;
  editForm.name = group.name;
  editForm.description = group.description || "";
  editForm.platform = group.platform;
  editForm.rate_multiplier = group.rate_multiplier;
  editForm.is_exclusive = group.is_exclusive;
  editForm.subsite_only = Boolean(group.subsite_only);
  editForm.status = group.status;
  editForm.subscription_type = group.subscription_type || "standard";
  editForm.daily_reset_mode =
    group.subscription_type === "subscription" && group.daily_reset_mode === "anchored_24h"
      ? "anchored_24h"
      : "calendar";
  editForm.daily_limit_usd = group.daily_limit_usd;
  editForm.weekly_limit_usd = group.weekly_limit_usd;
  editForm.monthly_limit_usd = group.monthly_limit_usd;
  editForm.long_context_pricing_enabled =
    group.long_context_pricing_enabled ?? true;
  editForm.force_openai_fast = group.force_openai_fast ?? false;
  editForm.free_openai_fast = group.free_openai_fast ?? false;
  editForm.openai_fast_multiplier = openAITierMultiplierToForm(
    group.openai_fast_multiplier,
  );
  editForm.openai_ultrafast_multiplier = openAITierMultiplierToForm(
    group.openai_ultrafast_multiplier,
  );
  editForm.model_pricing = groupPricingFromAPI(group.model_pricing);
  editForm.allow_image_generation = group.allow_image_generation ?? false;
  editForm.allow_batch_image_generation =
    group.allow_batch_image_generation ?? false;
  editForm.image_rate_independent = group.image_rate_independent ?? false;
  editForm.image_rate_multiplier = group.image_rate_multiplier ?? 1;
  editForm.batch_image_discount_multiplier =
    group.batch_image_discount_multiplier ?? 0.5;
  editForm.batch_image_hold_multiplier = group.batch_image_hold_multiplier ?? 0.6;
  editForm.image_price_1k = group.image_price_1k;
  editForm.image_price_2k = group.image_price_2k;
  editForm.image_price_4k = group.image_price_4k;
  editForm.video_rate_independent = group.video_rate_independent ?? false;
  editForm.video_rate_multiplier = group.video_rate_multiplier ?? 1;
  editForm.video_price_480p = group.video_price_480p;
  editForm.video_price_720p = group.video_price_720p;
  editForm.video_price_1080p = group.video_price_1080p;
  editForm.video_model_prices = createVideoModelPricesForm(
    group.video_model_prices,
  );
  const nonNegativePriceOrNull = (value: number | null | undefined): number | null =>
    typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null;
  editForm.web_search_price_per_call = nonNegativePriceOrNull(group.web_search_price_per_call);
  editForm.tool_rate_independent = group.platform === "deepseek" && (group.tool_rate_independent ?? false);
  editForm.tool_rate_multiplier = group.tool_rate_multiplier ?? 1;
  editForm.search_price_per_1k = nonNegativePriceOrNull(group.search_price_per_1k);
  editForm.fetch_price_per_1k = nonNegativePriceOrNull(group.fetch_price_per_1k);
  editForm.ocr_price_per_1k_pages = nonNegativePriceOrNull(group.ocr_price_per_1k_pages);
  editForm.grok_moderation_refusal_price = group.grok_moderation_refusal_price ?? null;
  editForm.search_provider_base_url = group.search_provider_base_url ?? '';
  editForm.search_provider_api_key = '';
  editForm.clearSearchProviderKey = false;
  // Server never returns the key itself, only whether one is stored.
  editForm.searchProviderKeyConfigured = group.search_provider_api_key_set === true;
  editForm.audio_realtime_price_per_min = group.audio_realtime_price_per_min ?? null;
  editForm.audio_tts_price_per_million_chars = group.audio_tts_price_per_million_chars ?? null;
  editForm.audio_stt_price_per_hour = group.audio_stt_price_per_hour ?? null;
  editForm.peak_rate_enabled = group.peak_rate_enabled ?? false;
  editForm.peak_start = group.peak_start ?? "";
  editForm.peak_end = group.peak_end ?? "";
  editForm.peak_rate_multiplier = group.peak_rate_multiplier ?? 1.0;
  editForm.profit_control_enabled = group.profit_control_enabled ?? false;
  editForm.profit_min_margin_percent = decimalToPercent(
    group.profit_min_margin ?? 0,
  );
  editForm.profit_safety_buffer_percent = decimalToPercent(
    group.profit_safety_buffer ?? 0,
  );
  editForm.claude_code_only = group.claude_code_only || false;
  editForm.save_response_msg_id = group.save_response_msg_id || false;
  editForm.fallback_group_id = group.fallback_group_id;
  editForm.fallback_group_id_on_invalid_request =
    group.fallback_group_id_on_invalid_request;
  const messagesDispatchFormState = messagesDispatchConfigToFormState(
    group.messages_dispatch_model_config,
  );
  editForm.allow_messages_dispatch =
    group.allow_messages_dispatch ||
    messagesDispatchFormState.allow_messages_dispatch;
  editForm.allow_live = group.allow_live ?? false;
  // 必须回填已保存的值：否则编辑任意分组都显示"关"，一点保存就把开关静默关掉。
  editForm.cross_protocol_conversion_enabled =
    group.cross_protocol_conversion_enabled ?? false;
  editForm.return_requested_model = group.return_requested_model ?? false;
  editForm.strict_messages_validation = Boolean(group.strict_messages_validation);
  editForm.redact_upstream_errors =
    group.redact_upstream_errors ?? group.platform === "openai";
  editForm.auto_priority_by_rate_enabled =
    group.platform !== "composite" && Boolean(group.auto_priority_by_rate_enabled);
  editForm.opus_mapped_model = messagesDispatchFormState.opus_mapped_model;
  editForm.sonnet_mapped_model = messagesDispatchFormState.sonnet_mapped_model;
  editForm.haiku_mapped_model = messagesDispatchFormState.haiku_mapped_model;
  editForm.exact_model_mappings =
    messagesDispatchFormState.exact_model_mappings;
  editForm.require_oauth_only = group.require_oauth_only ?? false;
  editForm.require_privacy_set = group.require_privacy_set ?? false;
  editForm.model_routing_enabled = group.model_routing_enabled || false;
  editForm.supported_model_scopes = group.supported_model_scopes || [
    "claude",
    "gemini_text",
    "gemini_image",
  ];
  editForm.mcp_xml_inject = group.mcp_xml_inject ?? true;
  editForm.copy_accounts_from_group_ids = []; // 复制账号字段每次编辑时重置为空
  editForm.rpm_limit = group.rpm_limit ?? 0;
  editForm.max_reasoning_effort = normalizeReasoningEffortForPlatform(
    group.platform,
    group.max_reasoning_effort,
  );
  editForm.max_reasoning_effort_over_limit = normalizeReasoningEffortOverLimit(
    group.max_reasoning_effort_over_limit,
  );
  editForm.reasoning_effort_mappings = reasoningEffortMappingsToRows(
    group.reasoning_effort_mappings,
    group.platform,
  );
  resetModelAllowlistState(editModelAllowlistState, group.model_allowlist);
  // 固定账号 manifest 配置：回显配置并异步解析已存账号名称（失败显示 #<id>）
  const savedCodexManifestConfig =
    group.codex_models_manifest_config ?? createCodexManifestDefaults();
  editCodexManifestConfig.value = {
    enabled: savedCodexManifestConfig.enabled ?? false,
    account_ids: [...(savedCodexManifestConfig.account_ids ?? [])],
    fallback_to_scheduler: savedCodexManifestConfig.fallback_to_scheduler ?? false,
  };
  editCodexManifestAccountNames.value = {};
  for (const id of editCodexManifestConfig.value.account_ids) {
    const cachedName = editAccountNameCache.get(id);
    if (cachedName) editCodexManifestAccountNames.value[id] = cachedName;
  }
  const missingManifestIDs = editCodexManifestConfig.value.account_ids.filter(
    (id) => !editAccountNameCache.has(id),
  );
  if (missingManifestIDs.length > 0) {
    void resolveAccountNames(missingManifestIDs, (id, name) => {
      if (editingGroup.value?.id !== group.id) return;
      editCodexManifestAccountNames.value = {
        ...editCodexManifestAccountNames.value,
        [id]: name,
      };
    });
  }
  // 模型路由规则先同步铺开（名称用 #id 占位），账号名称在弹窗打开后再补齐。
  const routingRules = buildRoutingRulesFromApiFormat(group.model_routing);
  editModelRoutingRules.value = routingRules;
  if (routingRules.length > 0) void hydrateEditRoutingRuleNames(routingRules);
  loadModelAllowlistCandidates("edit", group.id, group.platform);
  // Open "advanced options" when the group already uses one of them, so nothing set stays hidden.
  editAdvancedOpen.value =
    editForm.return_requested_model ||
    editForm.strict_messages_validation ||
    editForm.redact_upstream_errors !== (editForm.platform === "openai") ||
    editForm.allow_live ||
    editForm.require_oauth_only ||
    editForm.require_privacy_set ||
    editForm.fallback_group_id_on_invalid_request != null ||
    editForm.model_routing_enabled ||
    (editForm.platform === "antigravity" && !editForm.mcp_xml_inject);
  showEditModal.value = true;
};

const closeEditModal = () => {
  editModelRoutingRules.value.forEach((rule) => {
    accountSearchRunner.clearKey(getEditRuleSearchKey(rule));
  });
  clearAllAccountSearchState();
  showEditModal.value = false;
  editingGroup.value = null;
  Object.assign(
    editForm,
    createDefaultGroupForm({
      status: "active",
      default_mapped_model: "",
      platform: editForm.platform,
    }),
  );
  editGroupDialogRef.value?.resetReasoningEffortPolicyValidation();
  editModelRoutingRules.value = [];
  resetModelAllowlistState(editModelAllowlistState);
  editCodexManifestConfig.value = createCodexManifestDefaults();
  editCodexManifestAccountNames.value = {};
  editGroupDialogRef.value?.resetCodexManifestValidation();
};

const handleUpdateGroup = async () => {
  if (!editingGroup.value) return;
  if (!editForm.name.trim()) {
    appStore.showError(t("admin.groups.nameRequired"));
    return;
  }
  if (
    supportsReasoningEffortPolicyPlatform(editForm.platform) &&
    editGroupDialogRef.value &&
    !editGroupDialogRef.value.validateReasoningEffortPolicy()
  ) {
    return;
  }
  if (
    !validateProfitControlForm(editForm) ||
    !validateDeepseekToolPrices(editForm) ||
    !validateOpenAITierMultipliers("edit", editForm) ||
    !validateGroupModelPricing(editForm.model_pricing)
  ) {
    return;
  }
  // 模型白名单：开启且没有任何条目时阻止提交，与后端 400 对齐。
  if (
    editModelAllowlistState.enabled &&
    editModelAllowlistSelectedCount.value === 0
  ) {
    appStore.showError(t("admin.groups.modelAllowlist.emptySelectionError"));
    return;
  }
  // 固定账号 manifest：开启后至少一个账号，前端阻止提交并提示。
  if (
    editForm.platform === "openai" &&
    editCodexManifestConfig.value.enabled &&
    editCodexManifestConfig.value.account_ids.length === 0
  ) {
    appStore.showError(t("admin.groups.codexModelsManifest.selectAtLeastOne"));
    editGroupDialogRef.value?.validateCodexManifest();
    return;
  }

  submitting.value = true;
  try {
    const payload = buildGroupSubmitPayload(
      "edit",
      editForm,
      editModelRoutingRules.value,
      editModelAllowlistState,
    );
    const requestData = authStore.isSimpleMode
      ? {
          name: editForm.name,
          description: editForm.description,
        }
      : payload;
    const updatedGroup = await adminAPI.groups.update(
      editingGroup.value.id,
      requestData as any,
    );
    invalidateViewCache("admin:groups");
    appStore.showSuccess(t("admin.groups.groupUpdated"));
    const updatedGroupId = editingGroup.value.id;
    closeEditModal();
    mergeGroupIntoList(updatedGroupId, updatedGroup);
  } catch (error: any) {
    appStore.showError(
      extractApiErrorMessage(error, t("admin.groups.failedToUpdate")),
    );
    console.error("Error updating group:", error);
  } finally {
    submitting.value = false;
  }
};

const addCreateMessagesDispatchMapping = () => {
  createForm.exact_model_mappings.push({ claude_model: "", target_model: "" });
};

const removeCreateMessagesDispatchMapping = (
  row: MessagesDispatchMappingRow,
) => {
  const index = createForm.exact_model_mappings.indexOf(row);
  if (index !== -1) {
    createForm.exact_model_mappings.splice(index, 1);
  }
};

const addEditMessagesDispatchMapping = () => {
  editForm.exact_model_mappings.push({ claude_model: "", target_model: "" });
};

const removeEditMessagesDispatchMapping = (row: MessagesDispatchMappingRow) => {
  const index = editForm.exact_model_mappings.indexOf(row);
  if (index !== -1) {
    editForm.exact_model_mappings.splice(index, 1);
  }
};

const handleRateMultipliers = (group: AdminGroup) => {
  rateMultipliersGroup.value = group;
  showRateMultipliersModal.value = true;
};

const handleRPMOverrides = (group: AdminGroup) => {
  rpmOverridesGroup.value = group;
  showRPMOverridesModal.value = true;
};

const handleAutoPriority = (group: AdminGroup) => {
  autoPriorityGroup.value = group;
};

const handleToggleGroupAutoPrioritySync = async (
  groupId: number,
  enabled: boolean,
): Promise<boolean> => {
  const updated = await adminAPI.groups.update(groupId, {
    auto_priority_by_rate_enabled: enabled,
  });
  const nextValue = Boolean(updated?.auto_priority_by_rate_enabled ?? enabled);
  invalidateViewCache("admin:groups");
  groups.value = groups.value.map((item) =>
    item.id === groupId
      ? { ...item, auto_priority_by_rate_enabled: nextValue }
      : item,
  );
  if (autoPriorityGroup.value?.id === groupId) {
    autoPriorityGroup.value = {
      ...autoPriorityGroup.value,
      auto_priority_by_rate_enabled: nextValue,
    };
  }
  return nextValue;
};

const handleDuplicate = async (group: AdminGroup) => {
  if (duplicatingGroupIds.has(group.id)) return;

  duplicatingGroupIds.add(group.id);
  try {
    const duplicate = await adminAPI.groups.duplicate(group.id);
    invalidateViewCache("admin:groups");
    appStore.showSuccess(
      t("admin.groups.duplicateSuccess", { name: duplicate.name }),
    );
    await refreshGroups();
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t("admin.groups.duplicateFailed")),
    );
  } finally {
    duplicatingGroupIds.delete(group.id);
  }
};

const compositeRouteMatchLabel = (matchType: CompositeRouteMatchType) =>
  compositeRouteMatchOptions.value.find((option) => option.value === matchType)
    ?.label || matchType;

const formatCompositeEndpoint = (endpoint: CompositeRouteEndpoint) =>
  compositeRouteEndpointOptions.value.find((option) => option.value === endpoint)
    ?.label || endpoint;

const formatCompositePlatform = (platform: string) => {
  if (!platform) return "—";
  return t(`admin.groups.platforms.${platform}`);
};

const compositeRouteSourceLabel = (source: string) => {
  if (source === "route") return t("admin.groups.compositeRoutes.sources.route");
  if (source === "detector") {
    return t("admin.groups.compositeRoutes.sources.detector");
  }
  return source || "—";
};

const resetCompositeRouteForm = () => {
  compositeRouteEditingId.value = null;
  compositeRouteForm.public_model = "";
  compositeRouteForm.match_type = "exact";
  compositeRouteForm.target_platform = "openai";
  compositeRouteForm.upstream_model = "";
  compositeRouteForm.endpoint = "any";
  compositeRouteForm.priority = 100;
  compositeRouteForm.enabled = true;
  compositeRouteForm.notes = "";
};

const toCompositeRouteInput = (): CompositeModelRouteInput => ({
  public_model: compositeRouteForm.public_model.trim(),
  match_type: compositeRouteForm.match_type,
  target_platform: compositeRouteForm.target_platform,
  upstream_model: compositeRouteForm.upstream_model.trim(),
  endpoint: compositeRouteForm.endpoint,
  priority: Number(compositeRouteForm.priority) || 100,
  enabled: compositeRouteForm.enabled,
  notes: compositeRouteForm.notes.trim(),
});

const loadCompositeRoutes = async () => {
  if (!compositeRoutesGroup.value) return;
  compositeRoutesLoading.value = true;
  try {
    const routes = await adminAPI.groups.listCompositeRoutes(
      compositeRoutesGroup.value.id,
    );
    compositeRoutes.value = routes.sort((a, b) => {
      if (a.priority !== b.priority) return a.priority - b.priority;
      return a.id - b.id;
    });
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.detail ||
        error.response?.data?.message ||
        t("admin.groups.compositeRoutes.failedToLoad"),
    );
    console.error("Error loading composite routes:", error);
  } finally {
    compositeRoutesLoading.value = false;
  }
};

const handleCompositeRoutes = async (group: AdminGroup) => {
  compositeRoutesGroup.value = group;
  compositePreviewModel.value = "";
  compositePreviewEndpoint.value = "any";
  compositePreviewDecision.value = null;
  resetCompositeRouteForm();
  showCompositeRoutesModal.value = true;
  await loadCompositeRoutes();
};

const closeCompositeRoutesModal = () => {
  showCompositeRoutesModal.value = false;
  compositeRoutesGroup.value = null;
  compositeRoutes.value = [];
  compositePreviewDecision.value = null;
  resetCompositeRouteForm();
};

const editCompositeRoute = (route: CompositeModelRoute) => {
  compositeRouteEditingId.value = route.id;
  compositeRouteForm.public_model = route.public_model;
  compositeRouteForm.match_type = route.match_type;
  compositeRouteForm.target_platform = route.target_platform;
  compositeRouteForm.upstream_model = route.upstream_model;
  compositeRouteForm.endpoint = route.endpoint;
  compositeRouteForm.priority = route.priority || 100;
  compositeRouteForm.enabled = route.enabled;
  compositeRouteForm.notes = route.notes || "";
};

const saveCompositeRoute = async () => {
  if (!compositeRoutesGroup.value) return;
  if (!compositeRouteForm.public_model.trim()) {
    appStore.showError(t("admin.groups.compositeRoutes.publicModelRequired"));
    return;
  }
  compositeRouteSaving.value = true;
  try {
    const payload = toCompositeRouteInput();
    if (compositeRouteEditingId.value) {
      await adminAPI.groups.updateCompositeRoute(
        compositeRoutesGroup.value.id,
        compositeRouteEditingId.value,
        payload,
      );
      appStore.showSuccess(t("admin.groups.compositeRoutes.routeUpdated"));
    } else {
      await adminAPI.groups.createCompositeRoute(
        compositeRoutesGroup.value.id,
        payload,
      );
      appStore.showSuccess(t("admin.groups.compositeRoutes.routeCreated"));
    }
    resetCompositeRouteForm();
    await loadCompositeRoutes();
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.detail ||
        error.response?.data?.message ||
        t("admin.groups.compositeRoutes.failedToSave"),
    );
    console.error("Error saving composite route:", error);
  } finally {
    compositeRouteSaving.value = false;
  }
};

const deleteCompositeRoute = async (route: CompositeModelRoute) => {
  if (!compositeRoutesGroup.value) return;
  if (!(await confirm(t("admin.groups.compositeRoutes.deleteConfirm")))) return;
  try {
    await adminAPI.groups.deleteCompositeRoute(
      compositeRoutesGroup.value.id,
      route.id,
    );
    if (compositeRouteEditingId.value === route.id) {
      resetCompositeRouteForm();
    }
    appStore.showSuccess(t("admin.groups.compositeRoutes.routeDeleted"));
    await loadCompositeRoutes();
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.detail ||
        error.response?.data?.message ||
        t("admin.groups.compositeRoutes.failedToDelete"),
    );
    console.error("Error deleting composite route:", error);
  }
};

const previewCompositeRoute = async () => {
  if (!compositeRoutesGroup.value || !compositePreviewModel.value.trim()) {
    return;
  }
  compositePreviewLoading.value = true;
  try {
    compositePreviewDecision.value = await adminAPI.groups.previewCompositeRoute(
      compositeRoutesGroup.value.id,
      {
        model: compositePreviewModel.value.trim(),
        endpoint: compositePreviewEndpoint.value,
      },
    );
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.detail ||
        error.response?.data?.message ||
        t("admin.groups.compositeRoutes.failedToPreview"),
    );
    console.error("Error previewing composite route:", error);
  } finally {
    compositePreviewLoading.value = false;
  }
};

const handleDelete = (group: AdminGroup) => {
  deletingGroup.value = group;
  showDeleteDialog.value = true;
};

const clearGroupSelection = () => {
  selectedGroupIds.value = [];
};

const handleSelectionChange = (keys: Array<string | number>) => {
  selectedGroupIds.value = keys;
};

const selectedGroupIDs = computed(() =>
  selectedGroupIds.value
    .map((key) => Number(key))
    .filter((id) => Number.isFinite(id) && id > 0),
);

type GroupDeleteSnapshot = Array<{ group: AdminGroup; index: number }>;

const applyTotalDelta = (delta: number) => {
  pagination.total = Math.max(0, pagination.total + delta);
  pagination.pages =
    pagination.page_size > 0
      ? Math.ceil(pagination.total / pagination.page_size)
      : 0;
};

/**
 * Drop the rows from the list right away and keep them (with their original
 * position) so a failed request can put them back where the admin expects.
 */
const removeGroupsOptimistically = (ids: number[]): GroupDeleteSnapshot => {
  const idSet = new Set(ids);
  const snapshot: GroupDeleteSnapshot = [];
  const remaining: AdminGroup[] = [];
  groups.value.forEach((group, index) => {
    if (idSet.has(group.id)) snapshot.push({ group, index });
    else remaining.push(group);
  });
  if (snapshot.length === 0) return snapshot;
  groups.value = remaining;
  applyTotalDelta(-snapshot.length);
  return snapshot;
};

const restoreGroupsOptimistically = (snapshot: GroupDeleteSnapshot) => {
  if (snapshot.length === 0) return;
  const restored = [...groups.value];
  const ordered = [...snapshot].sort((a, b) => a.index - b.index);
  for (const entry of ordered) {
    restored.splice(Math.min(entry.index, restored.length), 0, entry.group);
  }
  groups.value = restored;
  applyTotalDelta(ordered.length);
};

const groupMatchesActiveFilters = (group: AdminGroup): boolean => {
  if (filters.platform && group.platform !== filters.platform) {
    return false;
  }
  if (filters.status && group.status !== filters.status) {
    return false;
  }
  if (
    !authStore.isSimpleMode &&
    filters.is_exclusive &&
    Boolean(group.is_exclusive) !== (filters.is_exclusive === "true")
  ) {
    return false;
  }
  if (
    !authStore.isSimpleMode &&
    filters.redact_upstream_errors &&
    Boolean(group.redact_upstream_errors) !==
      (filters.redact_upstream_errors === "true")
  ) {
    return false;
  }
  return true;
};

/**
 * Patch a single row with the object the server returned instead of reloading
 * the whole page. Reload when the row is no longer visible or no longer matches
 * active filters.
 */
const mergeGroupIntoList = (
  id: number,
  updated: AdminGroup | null | undefined,
) => {
  const index = groups.value.findIndex((group) => group.id === id);
  if (!updated || index === -1) {
    void loadGroups();
    return;
  }
  const merged = { ...groups.value[index], ...updated };
  if (!groupMatchesActiveFilters(merged)) {
    void loadGroups();
    return;
  }
  groups.value[index] = merged;
};

const confirmDelete = async () => {
  if (!deletingGroup.value) return;
  const target = deletingGroup.value;
  showDeleteDialog.value = false;
  deletingGroup.value = null;
  selectedGroupIds.value = selectedGroupIds.value.filter(
    (key) => Number(key) !== target.id,
  );

  const snapshot = removeGroupsOptimistically([target.id]);
  try {
    await adminAPI.groups.delete(target.id);
    invalidateViewCache("admin:groups");
    appStore.showSuccess(t("admin.groups.groupDeleted"));
  } catch (error: any) {
    restoreGroupsOptimistically(snapshot);
    appStore.showError(
      error.response?.data?.detail || t("admin.groups.failedToDelete"),
    );
    console.error("Error deleting group:", error);
  }
};

const handleBulkDelete = async () => {
  if (bulkDeleting.value) return;
  const ids = selectedGroupIDs.value;
  if (ids.length === 0) return;

  const confirmed = await confirm(
    `${t("admin.groups.deleteGroup")} ${t("common.selectedCount", {
      count: ids.length,
    })}`,
  );
  if (!confirmed) return;

  bulkDeleting.value = true;
  const snapshot = removeGroupsOptimistically(ids);
  clearGroupSelection();
  try {
    const result = await adminAPI.groups.batchDelete(ids);
    invalidateViewCache("admin:groups");
    if (result.failed > 0) {
      const failedIDs = new Set(result.failed_ids);
      const failedRows = snapshot.filter((entry) =>
        failedIDs.has(entry.group.id),
      );
      restoreGroupsOptimistically(failedRows);
      selectedGroupIds.value = failedRows.map((entry) => entry.group.id);
      appStore.showError(t("admin.groups.failedToDelete"));
      return;
    }
    appStore.showSuccess(t("admin.groups.groupDeleted"));
  } catch (error: any) {
    restoreGroupsOptimistically(snapshot);
    selectedGroupIds.value = snapshot.map((entry) => entry.group.id);
    appStore.showError(
      error?.response?.data?.detail || t("admin.groups.failedToDelete"),
    );
    console.error("Error bulk deleting groups:", error);
  } finally {
    bulkDeleting.value = false;
  }
};

// 监听 subscription_type 变化，订阅模式时 is_exclusive 默认为 true；标准模式清空高峰配置
watch(
  () => createForm.subscription_type,
  (newVal) => {
    if (newVal === "subscription") {
      createForm.is_exclusive = true;
      createForm.subsite_only = false;
      createForm.fallback_group_id_on_invalid_request = null;
    } else {
      createForm.daily_reset_mode = "calendar";
      createForm.peak_rate_enabled = false;
      createForm.peak_start = "";
      createForm.peak_end = "";
      createForm.peak_rate_multiplier = 1.0;
    }
  },
);

// 编辑表单：切回标准模式时清空高峰配置，避免残留随更新请求提交被后端拒绝
watch(
  () => editForm.subscription_type,
  (newVal) => {
    if (newVal !== "subscription") {
      editForm.daily_reset_mode = "calendar";
      editForm.peak_rate_enabled = false;
      editForm.peak_start = "";
      editForm.peak_end = "";
      editForm.peak_rate_multiplier = 1.0;
    }
  },
);

const createRedactUpstreamErrorsTouched = ref(false);
const onCreateRedactUpstreamErrorsToggle = (value: boolean) => {
  createRedactUpstreamErrorsTouched.value = true;
  createForm.redact_upstream_errors = Boolean(value);
};

watch(
  () => createForm.platform,
  (newVal) => {
    if (!createRedactUpstreamErrorsTouched.value) {
      createForm.redact_upstream_errors = newVal === "openai";
    }
    if (!["anthropic", "antigravity"].includes(newVal)) {
      createForm.fallback_group_id_on_invalid_request = null;
    }
    if (!supportsMessagesDispatchPlatform(newVal)) {
      resetMessagesDispatchFormState(createForm);
    }
    if (!supportsLivePlatform(newVal)) {
      createForm.allow_live = false;
    }
    if (!isProfitControlPlatform(newVal)) {
      createForm.profit_control_enabled = false;
      createForm.profit_min_margin_percent = 0;
      createForm.profit_safety_buffer_percent = 0;
    }
    createForm.max_reasoning_effort = normalizeReasoningEffortForPlatform(
      newVal,
      createForm.max_reasoning_effort,
    );
    createForm.max_reasoning_effort_over_limit = supportsReasoningEffortPolicyPlatform(
      newVal,
    )
      ? normalizeReasoningEffortOverLimit(
          createForm.max_reasoning_effort_over_limit,
        )
      : reasoningEffortOverLimitDowngrade;
    createForm.reasoning_effort_mappings = reasoningEffortMappingsToRows(
      reasoningEffortMappingsToAPI(createForm.reasoning_effort_mappings),
      newVal,
    );
    createGroupDialogRef.value?.resetReasoningEffortPolicyValidation();
    if (!["openai", "antigravity", "anthropic", "gemini"].includes(newVal)) {
      createForm.require_oauth_only = false;
      createForm.require_privacy_set = false;
    }
    resetDisabledBatchImagePricing(createForm);
    resetModelAllowlistState(createModelAllowlistState);
    loadModelAllowlistCandidates("create", 0, newVal);
  },
);

watch(
  () => createForm.allow_image_generation,
  () => {
    resetDisabledBatchImagePricing(createForm);
  },
);

watch(
  () => createForm.allow_batch_image_generation,
  () => {
    resetDisabledBatchImagePricing(createForm);
  },
);

watch(
  () => editForm.platform,
  (newVal) => {
    if (!["anthropic", "antigravity"].includes(newVal)) {
      editForm.fallback_group_id_on_invalid_request = null;
    }
    if (!supportsMessagesDispatchPlatform(newVal)) {
      resetMessagesDispatchFormState(editForm);
    }
    if (!supportsLivePlatform(newVal)) {
      editForm.allow_live = false;
    }
    if (!isProfitControlPlatform(newVal)) {
      editForm.profit_control_enabled = false;
      editForm.profit_min_margin_percent = 0;
      editForm.profit_safety_buffer_percent = 0;
    }
    editForm.max_reasoning_effort = normalizeReasoningEffortForPlatform(
      newVal,
      editForm.max_reasoning_effort,
    );
    editForm.max_reasoning_effort_over_limit = supportsReasoningEffortPolicyPlatform(
      newVal,
    )
      ? normalizeReasoningEffortOverLimit(
          editForm.max_reasoning_effort_over_limit,
        )
      : reasoningEffortOverLimitDowngrade;
    editForm.reasoning_effort_mappings = reasoningEffortMappingsToRows(
      reasoningEffortMappingsToAPI(editForm.reasoning_effort_mappings),
      newVal,
    );
    editGroupDialogRef.value?.resetReasoningEffortPolicyValidation();
    if (!["openai", "antigravity", "anthropic", "gemini"].includes(newVal)) {
      editForm.require_oauth_only = false;
      editForm.require_privacy_set = false;
    }
    resetDisabledBatchImagePricing(editForm);
    if (editingGroup.value) {
      resetModelAllowlistState(editModelAllowlistState, editForm.platform === editingGroup.value.platform ? editingGroup.value.model_allowlist : undefined);
      loadModelAllowlistCandidates("edit", editingGroup.value.id, newVal);
    }
  },
);

watch(
  () => editForm.allow_image_generation,
  () => {
    resetDisabledBatchImagePricing(editForm);
  },
);

watch(
  () => editForm.allow_batch_image_generation,
  () => {
    resetDisabledBatchImagePricing(editForm);
  },
);

watch(
  () => editForm.platform,
  (newVal) => {
    if (!['anthropic', 'antigravity'].includes(newVal)) {
      editForm.fallback_group_id_on_invalid_request = null
    }
    if (!supportsMessagesDispatchPlatform(newVal)) {
      editForm.allow_messages_dispatch = false
      editForm.default_mapped_model = ''
    }
    if (!supportsLivePlatform(newVal)) {
      editForm.allow_live = false
    }
  }
)

// 点击外部关闭账号搜索下拉框
const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement | null;
  if (!target?.closest) return;
  // 检查是否点击在下拉框或输入框内
  if (!target.closest(".account-search-container") && !target.closest("[data-account-search-dropdown]")) {
    Object.keys(showAccountDropdown.value).forEach((key) => {
      showAccountDropdown.value[key] = false;
    });
  }
};

// 打开排序弹窗
const openSortModal = async () => {
  try {
    // 获取所有分组（不分页）
    const allGroups = await adminAPI.groups.getAll();
    // 按 sort_order 排序
    sortableGroups.value = [...allGroups].sort(
      (a, b) => a.sort_order - b.sort_order,
    );
    showSortModal.value = true;
  } catch (error) {
    appStore.showError(t("admin.groups.failedToLoad"));
    console.error("Error loading groups for sorting:", error);
  }
};

// 关闭排序弹窗
const closeSortModal = () => {
  showSortModal.value = false;
  sortableGroups.value = [];
};

// 保存排序
const saveSortOrder = async () => {
  sortSubmitting.value = true;
  try {
    const updates = sortableGroups.value.map((g, index) => ({
      id: g.id,
      sort_order: index * 10,
    }));
    await adminAPI.groups.updateSortOrder(updates);
    invalidateViewCache("admin:groups");
    appStore.showSuccess(t("admin.groups.sortOrderUpdated"));
    closeSortModal();
    loadGroups();
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.detail || t("admin.groups.failedToUpdateSortOrder"),
    );
    console.error("Error updating sort order:", error);
  } finally {
    sortSubmitting.value = false;
  }
};

const cachedInitialGroups = getViewCache<AdminGroupsInitCache>(GROUPS_CACHE_KEY);
if (
  cachedInitialGroups &&
  cachedInitialGroups.pageSize === pagination.page_size &&
  cachedInitialGroups.sortBy === sortState.sort_by &&
  cachedInitialGroups.sortOrder === sortState.sort_order
) {
  groups.value = cachedInitialGroups.items;
  pagination.total = cachedInitialGroups.total;
  pagination.pages = cachedInitialGroups.pages;
  hasLoadedOnce.value = true;
}

onMounted(() => {
  void fetchGroups(hasLoadedOnce.value);
  if (!authStore.isSimpleMode) {
    void loadLiveCapability();
    loadModelAllowlistCandidates("create", 0, createForm.platform);
  }
  document.addEventListener("click", handleClickOutside);
  window.addEventListener("resize", updateAllOpenAccountSearchDropdowns);
  window.addEventListener("scroll", updateAllOpenAccountSearchDropdowns, true);
  idleGroupModalsPrewarm.start();
});

onUnmounted(() => {
  idleGroupModalsPrewarm.cancel();
  usageSummaryDisposed = true;
  usageSummaryRequest?.abort();
  usageSummaryRequest = null;
  document.removeEventListener("click", handleClickOutside);
  window.removeEventListener("resize", updateAllOpenAccountSearchDropdowns);
  window.removeEventListener("scroll", updateAllOpenAccountSearchDropdowns, true);
  accountSearchRunner.clearAll();
  clearAllAccountSearchState();
});
</script>

<style scoped>
.groups-workspace {
  gap: 12px;
}

.groups-page-header {
  margin-bottom: 16px;
}

@media (max-width: 767px) {
  .groups-workspace {
    gap: 10px;
  }

  .groups-page-header {
    margin-bottom: 12px;
  }
}

/* Compact, zero-overflow desktop table density for /admin/groups at 1440px & 1920px. */
@layer components {
  @media (min-width: 768px) {
    .groups-workspace :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.5rem !important;
      font-size: 0.75rem !important;
    }
    .groups-workspace :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.5rem !important;
      padding-block: 0.625rem !important;
    }
    .groups-workspace :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.75rem !important;
      padding-inline-end: 0 !important;
    }
    .groups-workspace :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.75rem !important;
    }
  }
  @media (min-width: 1536px) {
    .groups-workspace :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.6875rem !important;
      font-size: 0.8125rem !important;
    }
    .groups-workspace :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.6875rem !important;
      padding-block: 0.75rem !important;
    }
    .groups-workspace :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.875rem !important;
      padding-inline-end: 0 !important;
    }
    .groups-workspace :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.875rem !important;
    }
  }
}
</style>

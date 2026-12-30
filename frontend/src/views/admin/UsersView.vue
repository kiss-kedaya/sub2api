<template>
  <AppLayout>
    <TablePageLayout class="admin-users-workbench">
      <!-- Toolbar row (template customers page): search + filters left, selection and view tools right -->
      <template #filters>
        <AdminPageHeader
          class="mb-4"
          :title="t('admin.users.title')"
          :description="t('admin.users.description')"
        >
          <template #actions>
            <UButton class="max-sm:flex-1 max-sm:justify-center max-sm:min-h-11 pointer-coarse:min-h-11" icon="i-kubai-plus" :label="t('admin.users.createUser')" v-on="userCreateModal.prefetchHandlers" @click="showCreateModal = true" />
          </template>
        </AdminPageHeader>
        <PageToolbar>
          <template #left>
            <SearchInput
              v-model="searchQuery"
              :placeholder="t('admin.users.searchUsers')"
              class="w-full sm:w-80 max-sm:[&_input]:min-h-11"
              @search="handleSearch"
              @submit="handleSearch"
            />

            <div v-if="visibleFilters.has('role')" class="w-[calc(50%-0.25rem)] sm:w-36">
              <Select
                v-model="filters.role"
                :options="[
                  { value: '', label: t('admin.users.allRoles'), icon: 'i-kubai-layers' },
                  { value: 'admin', label: t('admin.users.admin'), icon: 'i-kubai-shield', iconClass: 'text-primary' },
                  { value: 'user', label: t('admin.users.user'), icon: 'i-kubai-user' }
                ]"
                @change="applyFilter"
              />
            </div>

            <div v-if="visibleFilters.has('status')" class="w-[calc(50%-0.25rem)] sm:w-36">
              <Select
                v-model="filters.status"
                :options="[
                  { value: '', label: t('admin.users.allStatus'), icon: 'i-kubai-layers' },
                  { value: 'active', label: t('common.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
                  { value: 'disabled', label: t('admin.users.disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' }
                ]"
                @change="handleStatusFilterChange"
              />
            </div>

            <label
              v-if="filters.status === ''"
              class="inline-flex min-h-11 cursor-pointer select-none items-center gap-2 rounded-lg border px-3 text-xs font-medium transition-colors sm:min-h-9"
              :class="
                filters.hideDisabled
                  ? 'border-primary/40 bg-primary/10 text-primary'
                  : 'border-default bg-default text-default hover:bg-elevated/60'
              "
              data-testid="admin-users-hide-disabled-toggle"
            >
              <span>{{ t('admin.users.hideDisabled') }}</span>
              <USwitch
                :model-value="filters.hideDisabled"
                size="sm"
                :aria-label="t('admin.users.hideDisabled')"
                @update:model-value="handleHideDisabledChange"
              />
            </label>

            <div v-if="visibleFilters.has('group')" class="w-full sm:w-44">
              <Select
                v-model="filters.group"
                :options="groupFilterOptions"
                searchable
                creatable
                :creatable-prefix="t('admin.users.fuzzySearch')"
                :search-placeholder="t('admin.users.searchAuthorizedGroups')"
                @change="applyFilter"
              />
            </div>

            <div v-if="visibleFilters.has('apiKeyGroup')" class="w-full sm:w-44">
              <Select
                v-model="filters.apiKeyGroup"
                :options="apiKeyGroupFilterOptions"
                searchable
                :search-placeholder="t('admin.users.searchApiKeyGroups')"
                @change="applyFilter"
              />
            </div>

            <!-- Dynamic attribute filters -->
            <template v-for="(value, attrId) in activeAttributeFilters" :key="attrId">
              <div v-if="visibleFilters.has(`attr_${attrId}`)" class="w-full sm:w-36">
                <Select
                  v-if="['select', 'multi_select'].includes(getAttributeDefinition(Number(attrId))?.type || '')"
                  :model-value="value"
                  :options="[
                    { value: '', label: getAttributeDefinitionName(Number(attrId)) },
                    ...(getAttributeDefinition(Number(attrId))?.options || [])
                  ]"
                  @update:model-value="(val: string | number | boolean | null) => { updateAttributeFilter(Number(attrId), String(val ?? '')); applyFilter() }"
                />
                <UInput
                  v-else
                  :model-value="value"
                  :type="getAttributeDefinition(Number(attrId))?.type === 'number' ? 'number' : 'text'"
                  :placeholder="getAttributeDefinitionName(Number(attrId))"
                  class="w-full max-sm:[&_input]:min-h-11"
                  @update:model-value="(val: string | number | null) => { updateAttributeFilter(Number(attrId), String(val ?? '')); scheduleAttributeFilterApply() }"
                  @blur="handleAttributeFilterBlur"
                  @keyup.enter="flushAttributeFilterApply"
                >
                  <template v-if="value" #trailing>
                    <button
                      type="button"
                      class="inline-flex size-6 items-center justify-center rounded text-dimmed hover:text-highlighted"
                      :aria-label="t('common.clear')"
                      @mousedown.prevent
                      @click="clearSingleAttributeFilter(Number(attrId))"
                    >
                      <UIcon name="i-kubai-x" class="size-3.5" aria-hidden="true" />
                    </button>
                  </template>
                </UInput>
              </div>
            </template>

            <UButton
              v-if="activeUserFilterCount > 0"
              color="neutral"
              variant="ghost"
              icon="i-kubai-rotate-ccw"
              class="max-sm:min-h-11"
              data-testid="admin-users-reset-filters"
              @click="resetAllUserFilters"
            >
              {{ t('common.reset') }}
              <UBadge color="primary" variant="soft" size="sm">{{ activeUserFilterCount }}</UBadge>
            </UButton>
          </template>
          <template #right>
            <template v-if="selectedCount > 0">
              <UButton
                color="neutral"
                variant="subtle"
                icon="i-kubai-gauge"
                :label="t('admin.users.bulkLimits.short')"
                data-test="bulk-edit-limits"
                @click="showBulkEditModal = true"
              >
                <template #trailing>
                  <UBadge :label="String(selectedCount)" color="neutral" variant="outline" size="sm" />
                </template>
              </UButton>
              <UButton
                color="error"
                variant="subtle"
                icon="i-kubai-trash"
                :label="t('common.delete')"
                data-test="bulk-delete-users"
                :disabled="bulkDeleting"
                @click="bulkDeleteIds = [...selectedIds]"
              >
                <template #trailing>
                  <UBadge :label="String(selectedCount)" color="error" variant="outline" size="sm" />
                </template>
              </UButton>
            </template>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
              square
              class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
              :disabled="loading"
              :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="loadUsers"
            />
            <UDropdownMenu :items="filterMenuItems" :content="{ align: 'end' }">
              <UButton
                color="neutral"
                variant="outline"
                icon="i-kubai-filter"
                class="max-sm:min-h-11 max-sm:min-w-11 max-sm:px-1.5 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                :title="t('admin.users.filterSettings')"
                :aria-label="t('admin.users.filterSettings')"
              >
                <span class="hidden sm:inline">{{ t('admin.users.filterSettings') }}</span>
              </UButton>
            </UDropdownMenu>
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }" :ui="{ content: 'max-h-80' }">
              <UButton
                color="neutral"
                variant="outline"
                trailing-icon="i-kubai-settings"
                class="max-sm:min-h-11 max-sm:min-w-11 max-sm:px-1.5 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                :title="t('admin.users.displayColumns')"
                :aria-label="t('admin.users.displayColumns')"
              >
                <span class="hidden sm:inline">{{ t('admin.users.displayColumns') }}</span>
              </UButton>
            </UDropdownMenu>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-tags"
              square
              class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
              :title="t('admin.users.attributes.configButton')"
              :aria-label="t('admin.users.attributes.configButton')"
              @click="showAttributesModal = true"
            />
          </template>
        </PageToolbar>
      </template>

      <!-- Users Table -->
      <template #table>
        <DataTable
          :columns="columns"
          :data="sortedUsers"
          :loading="tableLoading"
          row-key="id"
          selectable
          :selected-keys="selectedIds"
          :selection-label="getUserSelectionLabel"
          :actions-count="3"
          :sticky-actions-column="false"
          :server-side-sort="true"
          default-sort-key="created_at"
          default-sort-order="desc"
          :sort-storage-key="USER_SORT_STORAGE_KEY"
          @sort="handleSort"
          @update:selected-keys="handleSelectedKeysUpdate"
        >
          <template #cell-email="{ value }">
            <div class="flex max-w-[11rem] items-center gap-2 xl:max-w-[13rem] 2xl:max-w-[16rem]">
              <UAvatar :alt="value" :text="(value || '').charAt(0).toUpperCase()" size="sm" class="shrink-0" />
              <span class="min-w-0 truncate font-medium text-highlighted" :title="value">{{ value }}</span>
            </div>
          </template>

          <template #cell-id="{ value }">
            <span class="whitespace-nowrap font-mono text-xs tabular-nums text-muted">{{ value }}</span>
          </template>

          <template #cell-username="{ value, row }">
            <button
              type="button"
              class="inline-flex max-w-[7rem] cursor-pointer items-center truncate rounded px-1 py-0.5 text-left text-default transition-colors hover:bg-primary/8 hover:text-primary hover:underline max-md:min-h-9 xl:max-w-[9rem] 2xl:max-w-[11rem]"
              :title="t('admin.users.viewUsageTip')"
              :data-testid="`user-usage-link-${row.id}`"
              @click="handleNavigateToUserUsage(row)"
            >
              <span class="truncate">{{ value || '—' }}</span>
            </button>
          </template>

          <template #cell-notes="{ value }">
            <span
              v-if="value"
              :title="value"
              class="block max-w-[10rem] truncate text-xs text-muted 2xl:max-w-[14rem]"
            >
              {{ value }}
            </span>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <!-- Dynamic attribute columns -->
          <template
            v-for="def in attributeDefinitions.filter(d => d.enabled)"
            :key="def.id"
            #[`cell-attr_${def.id}`]="{ row }"
          >
            <span class="block max-w-[10rem] truncate text-xs text-default 2xl:max-w-[14rem]" :title="getAttributeValue(row.id, def.id)">
              {{ getAttributeValue(row.id, def.id) }}
            </span>
          </template>

          <template #cell-role="{ value }">
            <UBadge
              :color="value === 'admin' ? 'primary' : 'neutral'"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              :label="t('admin.users.roles.' + value)"
            />
          </template>

          <template #cell-groups="{ row }">
            <div v-if="allGroups.length > 0" class="flex flex-col items-start gap-0.5">
              <!-- Exclusive groups: the menu lists them; picking one opens the replace dialog -->
              <UDropdownMenu
                v-if="getUserGroups(row).exclusive.length > 0"
                :items="exclusiveGroupMenuItems(row)"
                :content="{ align: 'start' }"
              >
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-kubai-shield"
                  class="-mx-1.5 max-sm:min-h-11 pointer-coarse:min-h-11"
                  :title="getUserGroups(row).exclusive.map(g => g.name).join('\n')"
                >
                  <span class="font-medium tabular-nums text-highlighted">{{ getUserGroups(row).exclusive.length }}</span>
                  <span class="text-muted">{{ t('admin.users.exclusiveLabel') }}</span>
                </UButton>
              </UDropdownMenu>
              <HelpTooltip
                v-if="getUserGroups(row).publicGroups.length > 0"
                trigger="hover"
                side="bottom"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                class="!ml-0"
              >
                <template #trigger>
                  <span class="inline-flex cursor-default items-center gap-1 whitespace-nowrap px-0.5 text-xs">
                    <UIcon name="i-kubai-globe" class="size-3.5 text-dimmed" />
                    <span class="font-medium tabular-nums text-default">{{ getUserGroups(row).publicGroups.length }}</span>
                    <span class="text-muted">{{ t('admin.users.publicLabel') }}</span>
                  </span>
                </template>
                <div class="flex flex-col gap-0.5 whitespace-nowrap">
                  <span v-for="g in getUserGroups(row).publicGroups" :key="g.id">{{ g.name }}</span>
                </div>
              </HelpTooltip>
              <span
                v-if="getUserGroups(row).exclusive.length === 0 && getUserGroups(row).publicGroups.length === 0"
                class="text-xs text-dimmed"
              >—</span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-subscriptions="{ row }">
            <div v-if="row.subscriptions && row.subscriptions.length > 0" class="flex max-w-[240px] flex-wrap gap-1">
              <GroupBadge
                v-for="sub in row.subscriptions"
                :key="sub.id"
                :name="sub.group?.name || ''"
                :platform="sub.group?.platform"
                :subscription-type="sub.group?.subscription_type"
                :rate-multiplier="sub.group?.rate_multiplier"
                :days-remaining="sub.expires_at ? getDaysRemaining(sub.expires_at) : null"
                :title="sub.expires_at ? formatDateTime(sub.expires_at) : ''"
              />
            </div>
            <span v-else class="text-xs text-dimmed" :title="t('admin.users.noSubscription')">—</span>
          </template>

          <template #cell-balance="{ value, row }">
            <div class="flex items-center gap-1 whitespace-nowrap">
              <UButton
                color="neutral"
                variant="link"
                size="sm"
                class="-mx-1.5 font-medium tabular-nums text-highlighted hover:text-primary max-md:min-h-9"
                :label="`$${value.toFixed(2)}`"
                :title="t('admin.users.viewOrdersTip')"
                :data-testid="`user-orders-link-${row.id}`"
                @click="handleNavigateToUserOrders(row)"
              />
              <UButton
                color="success"
                variant="soft"
                size="xs"
                class="rounded-md px-2 py-0.5 max-md:min-h-8"
                :label="t('admin.users.deposit')"
                :title="t('admin.users.deposit')"
                @click.stop="handleDeposit(row)"
              />
            </div>
          </template>

          <template #cell-balance_platform_quota="{ row }">
            <UButton
              color="neutral"
              variant="ghost"
              size="sm"
              class="-mx-2 text-left"
              :title="t('admin.users.platformQuota.cellColumnTooltip')"
              @click="handlePlatformQuota(row)"
            >
              <UserPlatformQuotaCell :quotas="platformQuotaStats[row.id]" />
            </UButton>
          </template>

          <template #cell-total_recharged="{ row }">
            <div class="flex flex-col items-start gap-0.5 whitespace-nowrap tabular-nums">
              <span class="font-medium text-highlighted" :data-testid="`user-total-recharged-${row.id}`">
                ${{ (row.total_recharged ?? 0).toFixed(2) }}
              </span>
              <span
                v-if="(row.refunded_amount ?? 0) > 0"
                class="text-[11px] font-medium text-error"
                :data-testid="`user-refunded-amount-${row.id}`"
              >
                {{ t('admin.users.refundedDeducted', { amount: `$${(row.refunded_amount ?? 0).toFixed(2)}` }) }}
              </span>
            </div>
          </template>

          <template #cell-total_spent="{ row }">
            <span
              class="whitespace-nowrap font-medium tabular-nums text-highlighted"
              :data-testid="`user-total-spent-${row.id}`"
            >
              ${{ (usageStats[row.id]?.cumulative_actual_cost ?? 0).toFixed(4) }}
            </span>
          </template>

          <!-- Usage columns: a sort menu (today / last 30 days, desc → asc → off) sorts the current page only -->
          <template
            v-for="usageKey in USAGE_COLUMN_KEYS"
            :key="usageKey"
            #[`header-${usageKey}`]="{ column }"
          >
            <div class="flex items-center gap-1">
              <span>{{ column.label }}</span>
              <UDropdownMenu :items="usageSortMenuItems(usageKey)" :content="{ align: 'end' }">
                <UButton
                  :color="usageSort && usageSort.key === usageKey ? 'primary' : 'neutral'"
                  variant="ghost"
                  size="xs"
                  class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                  :trailing-icon="usageSortIcon(usageKey)"
                  :label="usageSort && usageSort.key === usageKey ? (usageSort.metric === 'today' ? t('admin.users.today') : t('admin.users.total')) : undefined"
                  :title="t('admin.users.sortBy')"
                  :aria-label="t('admin.users.sortBy')"
                  :data-test="`usage-sort-trigger-${usageKey}`"
                />
                <template
                  v-for="metric in (['today', 'total'] as const)"
                  :key="metric"
                  #[`usage-${usageKey}-${metric}-label`]
                >
                  <span :data-test="`usage-sort-${usageKey}-${metric}`">
                    {{ metric === 'today' ? t('admin.users.today') : t('admin.users.total') }}
                  </span>
                </template>
              </UDropdownMenu>
            </div>
          </template>

          <template #cell-usage="{ row }">
            <PlatformUsageBreakdown
              :today="usageStats[row.id]?.today_actual_cost ?? 0"
              :total="usageStats[row.id]?.total_actual_cost ?? 0"
              :by-platform="usageStats[row.id]?.by_platform"
            />
          </template>
          <template #cell-usage_anthropic="{ row }"><PlatformCostCell :usage="getPlatformUsage(row.id, 'anthropic')" /></template>
          <template #cell-usage_openai="{ row }"><PlatformCostCell :usage="getPlatformUsage(row.id, 'openai')" /></template>
          <template #cell-usage_gemini="{ row }"><PlatformCostCell :usage="getPlatformUsage(row.id, 'gemini')" /></template>
          <template #cell-usage_antigravity="{ row }"><PlatformCostCell :usage="getPlatformUsage(row.id, 'antigravity')" /></template>

          <template #cell-concurrency="{ row }">
            <UserConcurrencyCell :user-id="row.id" :current="row.current_concurrency ?? 0" :max="row.concurrency" />
          </template>

          <template #cell-status="{ value }">
            <UBadge
              :color="value === 'active' ? 'success' : 'error'"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              :label="value === 'active' ? t('common.active') : t('admin.users.disabled')"
            />
          </template>

          <template #cell-created_at="{ value }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatDateTime(value)"
            >
              <span class="whitespace-nowrap text-xs text-default">
                {{ splitFormattedDateTime(formatDateTime(value)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatDateTime(value)).time"
                class="whitespace-nowrap text-[11px] text-dimmed"
              >
                {{ splitFormattedDateTime(formatDateTime(value)).time }}
              </span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>
          <template #cell-last_used_at="{ value }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatDateTime(value)"
            >
              <span class="whitespace-nowrap text-xs text-default">
                {{ splitFormattedDateTime(formatDateTime(value)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatDateTime(value)).time"
                class="whitespace-nowrap text-[11px] text-dimmed"
              >
                {{ splitFormattedDateTime(formatDateTime(value)).time }}
              </span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>
          <template #cell-last_active_at="{ value }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatDateTime(value)"
            >
              <span class="whitespace-nowrap text-xs text-default">
                {{ splitFormattedDateTime(formatDateTime(value)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatDateTime(value)).time"
                class="whitespace-nowrap text-[11px] text-dimmed"
              >
                {{ splitFormattedDateTime(formatDateTime(value)).time }}
              </span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
              <AdminRowAction :label="t('common.edit')" icon="edit" tone="primary" v-on="userEditModal.prefetchHandlers" @click="handleEdit(row)" />
              <AdminRowAction
                v-if="row.role !== 'admin'"
                :label="row.status === 'active' ? t('admin.users.disable') : t('admin.users.enable')"
                :icon="row.status === 'active' ? 'ban' : 'checkCircle'"
                :tone="row.status === 'active' ? 'warning' : 'success'"
                @click="handleToggleStatus(row)"
              />
              <UDropdownMenu :items="rowMenuItems(row)" :content="{ align: 'end' }">
                <AdminRowAction :label="t('common.more')" icon="more" />
              </UDropdownMenu>
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.users.noUsersYet')"
              :description="t('admin.users.createFirstUser')"
              :action-text="t('admin.users.createUser')"
              @action="showCreateModal = true"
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

    <ConfirmDialog :show="showDeleteDialog" :title="t('admin.users.deleteUser')" :message="t('admin.users.deleteConfirm', { email: deletingUser?.email })" :danger="true" @confirm="confirmDelete" @cancel="showDeleteDialog = false" />
    <ConfirmDialog
      :show="bulkDeleteIds.length > 0"
      :title="t('admin.users.bulkDelete.title')"
      :message="t('admin.users.bulkDelete.confirm', { count: bulkDeleteIds.length })"
      :confirm-text="t('common.delete')"
      danger
      @confirm="confirmBulkDelete"
      @cancel="bulkDeleteIds = []"
    />
    <UserCreateModal v-if="showCreateModal" :show="showCreateModal" @close="showCreateModal = false" @success="handleUserMutationSuccess" />
    <UserEditModal v-if="showEditModal" :show="showEditModal" :user="editingUser" @close="closeEditModal" @success="handleUserMutationSuccess" />
    <BulkEditUserModal
      v-if="showBulkEditModal"
      :show="showBulkEditModal"
      :selected-ids="selectedIds"
      @close="showBulkEditModal = false"
      @success="handleBulkLimitsSuccess"
    />
    <UserPlatformQuotaModal
      v-if="showPlatformQuotaModal"
      :show="showPlatformQuotaModal"
      :user="platformQuotaUser"
      @close="closePlatformQuotaModal"
      @success="handleUserMutationSuccess"
    />
    <UserApiKeysModal v-if="showApiKeysModal" :show="showApiKeysModal" :user="viewingUser" @close="closeApiKeysModal" />
    <UserAllowedGroupsModal v-if="showAllowedGroupsModal" :show="showAllowedGroupsModal" :user="allowedGroupsUser" @close="closeAllowedGroupsModal" @success="handleUserMutationSuccess" />
    <UserBalanceModal v-if="hasOpenedBalanceModal || showBalanceModal" :show="showBalanceModal" :user="balanceUser" :operation="balanceOperation" @close="closeBalanceModal" @success="handleUserMutationSuccess" />
    <UserBalanceHistoryModal v-if="showBalanceHistoryModal" :show="showBalanceHistoryModal" :user="balanceHistoryUser" @close="closeBalanceHistoryModal" @deposit="handleDepositFromHistory" @withdraw="handleWithdrawFromHistory" />
    <GroupReplaceModal v-if="showGroupReplaceModal" :show="showGroupReplaceModal" :user="groupReplaceUser" :old-group="groupReplaceOldGroup" :all-groups="allGroups" @close="closeGroupReplaceModal" @success="handleUserMutationSuccess" />
    <UserAttributesConfigModal v-if="showAttributesModal" :show="showAttributesModal" @close="handleAttributesModalClose" />
    <UserReset2FAModal
      v-if="showReset2FAModal"
      :show="showReset2FAModal"
      :user="reset2FAUser"
      @close="closeReset2FAModal"
      @success="handleReset2FASuccess"
    />
    <ConfirmDialog
      :show="showSendResetLinkDialog"
      :title="t('admin.users.sendPasswordReset.title')"
      :message="t('admin.users.sendPasswordReset.description', { email: sendResetLinkUser?.email || '' })"
      :confirm-text="sendingResetLink ? t('admin.users.sendPasswordReset.sending') : t('admin.users.sendPasswordReset.confirm')"
      :loading="sendingResetLink"
      @confirm="confirmSendPasswordResetLink"
      @cancel="closeSendResetLinkDialog"
    />
  </AppLayout>
  <TotpStepUpDialog :controller="stepUp" />
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useTableSelection } from '@/composables/useTableSelection'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { formatDateTime, splitFormattedDateTime } from '@/utils/format'
import { isDeliverableAccountEmail } from '@/utils/emailDeliverable'
import type { DropdownMenuItem } from '@nuxt/ui'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'

const { t } = useI18n()
import { adminAPI } from '@/api/admin'
import type { AdminUser, AdminGroup, UserAttributeDefinition } from '@/types'
import type { BatchUserUsageStats } from '@/api/admin/dashboard'
import type { PlatformQuotaItem } from '@/api/admin/users'
import type { Column } from '@/components/common/types'
import type { SelectOption } from '@/components/common/Select.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import { buildApiKeyGroupFilterOptions } from './apiKeyGroupFilterOptions'
import UserConcurrencyCell from '@/components/user/UserConcurrencyCell.vue'
import PlatformUsageBreakdown from '@/components/user/PlatformUsageBreakdown.vue'
import PlatformCostCell from '@/components/user/PlatformCostCell.vue'
import UserPlatformQuotaCell from '@/components/user/UserPlatformQuotaCell.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'

const userAttributesConfigModal = defineAsyncModal(
  () => import('@/components/user/UserAttributesConfigModal.vue'),
  { name: 'UserAttributesConfigModal', width: 'wide' },
)
const UserAttributesConfigModal = userAttributesConfigModal.component
const userCreateModal = defineAsyncModal(
  () => import('@/components/admin/user/UserCreateModal.vue'),
  { name: 'UserCreateModal', titleKey: 'admin.users.createUser', width: 'normal' },
)
const UserCreateModal = userCreateModal.component
const userEditModal = defineAsyncModal(
  () => import('@/components/admin/user/UserEditModal.vue'),
  { name: 'UserEditModal', titleKey: 'admin.users.editUser', width: 'wide' },
)
const UserEditModal = userEditModal.component
const bulkEditUserModal = defineAsyncModal(
  () => import('@/components/admin/user/BulkEditUserModal.vue'),
  { name: 'BulkEditUserModal', width: 'normal' },
)
const BulkEditUserModal = bulkEditUserModal.component
const userPlatformQuotaModal = defineAsyncModal(
  () => import('@/components/admin/user/UserPlatformQuotaModal.vue'),
  { name: 'UserPlatformQuotaModal', width: 'wide' },
)
const UserPlatformQuotaModal = userPlatformQuotaModal.component
const userApiKeysModal = defineAsyncModal(
  () => import('@/components/admin/user/UserApiKeysModal.vue'),
  { name: 'UserApiKeysModal', width: 'wide' },
)
const UserApiKeysModal = userApiKeysModal.component
const userAllowedGroupsModal = defineAsyncModal(
  () => import('@/components/admin/user/UserAllowedGroupsModal.vue'),
  { name: 'UserAllowedGroupsModal', width: 'wide' },
)
const UserAllowedGroupsModal = userAllowedGroupsModal.component
const userBalanceModal = defineAsyncModal(
  () => import('@/components/admin/user/UserBalanceModal.vue'),
  { name: 'UserBalanceModal', width: 'normal' },
)
const UserBalanceModal = userBalanceModal.component
const userBalanceHistoryModal = defineAsyncModal(
  () => import('@/components/admin/user/UserBalanceHistoryModal.vue'),
  { name: 'UserBalanceHistoryModal', width: 'wide' },
)
const UserBalanceHistoryModal = userBalanceHistoryModal.component
const groupReplaceModal = defineAsyncModal(
  () => import('@/components/admin/user/GroupReplaceModal.vue'),
  { name: 'GroupReplaceModal', width: 'normal' },
)
const GroupReplaceModal = groupReplaceModal.component
const userReset2FAModal = defineAsyncModal(
  () => import('@/components/admin/user/UserReset2FAModal.vue'),
  { name: 'UserReset2FAModal', width: 'normal' },
)
const UserReset2FAModal = userReset2FAModal.component
const idleUsersModalsPrewarm = useIdleModalPrewarm([
  userEditModal,
  userCreateModal,
  userBalanceModal,
  userAllowedGroupsModal,
])
import { useRouter } from 'vue-router'
import { useStepUp, isStepUpRequired, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'

const router = useRouter()
const appStore = useAppStore()
// 删号属不可逆敏感操作：后端要求 step-up 二次验证，这里负责弹码并重试一次。
const stepUp = useStepUp()

// Generate dynamic attribute columns from enabled definitions
const attributeColumns = computed<Column[]>(() =>
  attributeDefinitions.value
    .filter(def => def.enabled)
    .map(def => ({
      key: `attr_${def.id}`,
      label: def.name,
      sortable: false
    }))
)

// Get formatted attribute value for display in table
const getAttributeValue = (userId: number, attrId: number): string => {
  const userAttrs = userAttributeValues.value[userId]
  if (!userAttrs) return '-'
  const value = userAttrs[attrId]
  if (!value) return '-'

  // Find definition for this attribute
  const def = attributeDefinitions.value.find(d => d.id === attrId)
  if (!def) return value

  // Format based on type
  if (def.type === 'multi_select' && value) {
    try {
      const arr = JSON.parse(value)
      if (Array.isArray(arr)) {
        // Map values to labels
        return arr.map(v => {
          const opt = def.options?.find(o => o.value === v)
          return opt?.label || v
        }).join(', ')
      }
    } catch {
      return value
    }
  }

  if (def.type === 'select' && value && def.options) {
    const opt = def.options.find(o => o.value === value)
    return opt?.label || value
  }

  return value
}

// All possible columns (for column settings)
const allColumns = computed<Column[]>(() => [
  { key: 'email', label: t('admin.users.columns.user'), sortable: true },
  { key: 'id', label: t('admin.users.columns.id'), sortable: true },
  { key: 'username', label: t('admin.users.columns.username'), sortable: true },
  { key: 'notes', label: t('admin.users.columns.notes'), sortable: false },
  // Dynamic attribute columns
  ...attributeColumns.value,
  { key: 'role', label: t('admin.users.columns.role'), sortable: true },
  { key: 'groups', label: t('admin.users.columns.groups'), sortable: false },
  { key: 'subscriptions', label: t('admin.users.columns.subscriptions'), sortable: false },
  { key: 'balance', label: t('admin.users.columns.balance'), sortable: true },
  { key: 'total_recharged', label: t('admin.users.totalRecharged'), sortable: true },
  { key: 'total_spent', label: t('admin.users.columns.totalSpent'), sortable: false },
  { key: 'balance_platform_quota', label: t('admin.users.columns.balancePlatformQuota'), sortable: false },
  { key: 'usage', label: t('admin.users.columns.usage'), sortable: false },
  { key: 'usage_anthropic', label: t('admin.users.columns.usageAnthropic'), sortable: false },
  { key: 'usage_openai', label: t('admin.users.columns.usageOpenAI'), sortable: false },
  { key: 'usage_gemini', label: t('admin.users.columns.usageGemini'), sortable: false },
  { key: 'usage_antigravity', label: t('admin.users.columns.usageAntigravity'), sortable: false },
  { key: 'concurrency', label: t('admin.users.columns.concurrency'), sortable: true },
  { key: 'status', label: t('admin.users.columns.status'), sortable: true },
  { key: 'last_active_at', label: t('admin.users.columns.lastActive'), sortable: true },
  { key: 'last_used_at', label: t('admin.users.columns.lastUsed'), sortable: true },
  { key: 'created_at', label: t('admin.users.columns.created'), sortable: true },
  { key: 'actions', label: t('admin.users.columns.actions'), sortable: false }
])

// Columns that can be toggled (exclude email and actions which are always visible)
const toggleableColumns = computed(() =>
  allColumns.value.filter(col => col.key !== 'email' && col.key !== 'actions')
)

// Hidden columns (stored in Set - columns NOT in this set are visible)
// This way, new columns are visible by default
const hiddenColumns = reactive<Set<string>>(new Set())

// Default hidden columns (columns hidden by default on first load)
const DEFAULT_HIDDEN_COLUMNS = [
  'notes', 'groups', 'subscriptions', 'usage', 'concurrency',
  'usage_anthropic', 'usage_openai', 'usage_gemini', 'usage_antigravity',
  'balance_platform_quota', 'total_recharged', 'total_spent'
]
const REMOVED_COLUMNS = new Set(['last_login_at'])
// 强制可见列：加载时会被强制移出 hiddenColumns，并在列设置 UI 上 disabled。
// 当前没有列需要强制可见 —— last_active_at 已改为可被用户隐藏。
const FORCED_VISIBLE_COLUMNS = new Set<string>()

// localStorage keys for column settings
const HIDDEN_COLUMNS_KEY = 'user-hidden-columns'
// 列设置 schema 版本号。每次给 DEFAULT_HIDDEN_COLUMNS 新增列时 bump 一次，
// 并在 VERSION_NEW_HIDDEN_COLUMNS 中登记该版本新增的 key。
// 这样老用户升级后这些新列会被自动隐藏一次，而不会影响他们对其它老列的偏好。
const COLUMN_SETTINGS_VERSION_KEY = 'user-column-settings-version'
const COLUMN_SETTINGS_VERSION = 5
const VERSION_NEW_HIDDEN_COLUMNS: Record<number, string[]> = {
  2: ['usage_anthropic', 'usage_openai', 'usage_gemini', 'usage_antigravity'],
  3: ['balance_platform_quota'],
  4: ['total_recharged'],
  5: ['total_spent']
}

// Load saved column settings
const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const parsed = JSON.parse(saved) as string[]
      parsed
        .filter(key => !REMOVED_COLUMNS.has(key) && !FORCED_VISIBLE_COLUMNS.has(key))
        .forEach(key => hiddenColumns.add(key))

      // 老用户升级：把每个未应用过的版本里新增的默认隐藏列自动追加到 hiddenColumns。
      const storedVersion = Number(localStorage.getItem(COLUMN_SETTINGS_VERSION_KEY) ?? '1')
      if (storedVersion < COLUMN_SETTINGS_VERSION) {
        let mutated = false
        for (let v = storedVersion + 1; v <= COLUMN_SETTINGS_VERSION; v++) {
          for (const key of VERSION_NEW_HIDDEN_COLUMNS[v] ?? []) {
            if (REMOVED_COLUMNS.has(key) || FORCED_VISIBLE_COLUMNS.has(key)) continue
            if (!hiddenColumns.has(key)) {
              hiddenColumns.add(key)
              mutated = true
            }
          }
        }
        if (mutated) saveColumnsToStorage()
        else localStorage.setItem(COLUMN_SETTINGS_VERSION_KEY, String(COLUMN_SETTINGS_VERSION))
      }
    } else {
      // Use default hidden columns on first load
      DEFAULT_HIDDEN_COLUMNS.forEach(key => hiddenColumns.add(key))
      localStorage.setItem(COLUMN_SETTINGS_VERSION_KEY, String(COLUMN_SETTINGS_VERSION))
    }
  } catch (e) {
    console.error('Failed to load saved columns:', e)
    DEFAULT_HIDDEN_COLUMNS.forEach(key => hiddenColumns.add(key))
  }
}

// Save column settings to localStorage
const saveColumnsToStorage = () => {
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
    localStorage.setItem(COLUMN_SETTINGS_VERSION_KEY, String(COLUMN_SETTINGS_VERSION))
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

// Toggle column visibility
const isForcedVisibleColumn = (key: string) => FORCED_VISIBLE_COLUMNS.has(key)
const toggleColumn = (key: string) => {
  // 强制可见列(如 last_active_at)在加载时会被恢复成可见，
  // 这里阻止用户在当前会话隐藏它，避免"取消勾选 → 刷新又恢复"的反直觉行为。
  if (FORCED_VISIBLE_COLUMNS.has(key)) return
  const wasHidden = hiddenColumns.has(key)
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  saveColumnsToStorage()
  if (wasHidden && key === 'balance_platform_quota') {
    // 配额内联在列表响应里：重新显示时重拉当前页（1 次请求），不再逐行请求。
    loadUsers()
  } else if (wasHidden && (key === 'usage' || key === 'total_spent' || key.startsWith('usage_') || key.startsWith('attr_'))) {
    refreshCurrentPageSecondaryData()
  }
  if (key === 'subscriptions') {
    loadUsers()
  }
  if (wasHidden && key === 'groups') {
    loadAllGroups()
  }
}

// Check if column is visible (not in hidden set)
const isColumnVisible = (key: string) => !hiddenColumns.has(key)

// "显示列" menu: the page's own column settings as checkbox items
const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  toggleableColumns.value.map((col) => ({
    label: col.label,
    type: 'checkbox' as const,
    checked: isColumnVisible(col.key),
    disabled: isForcedVisibleColumn(col.key),
    onUpdateChecked: () => toggleColumn(col.key),
    onSelect: (event: Event) => event.preventDefault()
  }))
)
// usage 主列或任意 usage_<platform> 子列可见时都需要批量拉取用量数据
// 列 key → 平台名（'usage' 主列汇总所有平台时为 null）
// 显式数组取代 Object.keys()：保证迭代顺序（决定列头排序按钮渲染顺序）
// 不会因 JS 引擎差异或 USAGE_COLUMN_PLATFORMS 属性顺序调整而静默变化。
const USAGE_COLUMN_KEYS: readonly string[] = ['usage', 'usage_anthropic', 'usage_openai', 'usage_gemini', 'usage_antigravity']
const USAGE_COLUMN_PLATFORMS: Record<string, string | null> = {
  usage: null,
  usage_anthropic: 'anthropic',
  usage_openai: 'openai',
  usage_gemini: 'gemini',
  usage_antigravity: 'antigravity'
}
const PLATFORM_USAGE_COLUMNS = USAGE_COLUMN_KEYS.filter((k) => k !== 'usage')
const hasVisibleUsageColumn = computed(
  () => !hiddenColumns.has('usage') || PLATFORM_USAGE_COLUMNS.some((k) => !hiddenColumns.has(k))
)
const hasVisibleCumulativeSpendColumn = computed(() => !hiddenColumns.has('total_spent'))
const hasVisibleGroupsColumn = computed(() => !hiddenColumns.has('groups'))
const hasVisiblePlatformQuotaColumn = computed(() => !hiddenColumns.has('balance_platform_quota'))
const hasVisibleAttributeColumns = computed(() =>
  attributeDefinitions.value.some((def) => def.enabled && !hiddenColumns.has(`attr_${def.id}`))
)

// Filtered columns based on visibility
const columns = computed<Column[]>(() =>
  allColumns.value.filter(col =>
    col.key === 'email' || col.key === 'actions' || !hiddenColumns.has(col.key)
  )
)

interface AdminUsersInitCache {
  items: AdminUser[]
  total: number
  pages: number
  pageSize: number
  sortBy: string
  sortOrder: 'asc' | 'desc'
}

const USERS_CACHE_KEY = 'admin:users:init'

const hasSavedUserFiltersInStorage = (): boolean => {
  try {
    const raw = localStorage.getItem('user-filter-values')
    if (!raw) return false
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (parsed.role || parsed.status || parsed.group) return true
    if (typeof parsed.apiKeyGroup === 'number') return true
    if (parsed.attributes && typeof parsed.attributes === 'object') {
      return Object.values(parsed.attributes as Record<string, unknown>).some((value) => Boolean(value))
    }
    return false
  } catch {
    return false
  }
}

const users = ref<AdminUser[]>([])
const loading = ref(false)
const hasLoadedOnce = ref(false)
const searchQuery = ref('')
const USER_SORT_STORAGE_KEY = 'admin-users-table-sort'
const loadInitialSortState = (): { sort_by: string; sort_order: 'asc' | 'desc' } => {
  const fallback = { sort_by: 'created_at', sort_order: 'desc' as 'asc' | 'desc' }
  const sortable = new Set(['email', 'id', 'username', 'role', 'balance', 'total_recharged', 'concurrency', 'status', 'last_used_at', 'last_active_at', 'created_at'])
  try {
    const raw = localStorage.getItem(USER_SORT_STORAGE_KEY)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as { key?: string; order?: string }
    const key = typeof parsed.key === 'string' ? parsed.key : ''
    if (!sortable.has(key)) return fallback
    return {
      sort_by: key,
      sort_order: parsed.order === 'asc' ? 'asc' : 'desc'
    }
  } catch {
    return fallback
  }
}
const sortState = reactive(loadInitialSortState())
const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || users.value.length > 0
})

// Groups data for the groups column and the existing "authorised group" filter (active only)
const allGroups = ref<AdminGroup[]>([])
const loadAllGroups = async () => {
  if (allGroups.value.length > 0) return
  try {
    allGroups.value = await adminAPI.groups.getAll()
  } catch (e) {
    console.error('Failed to load groups:', e)
  }
}

// Groups for the API Key group filter — includes disabled groups so admins can
// filter users whose keys are still bound to a now-disabled group.
const allGroupsForApiKeyFilter = ref<AdminGroup[]>([])
const loadAllGroupsForApiKeyFilter = async () => {
  if (allGroupsForApiKeyFilter.value.length > 0) return
  try {
    allGroupsForApiKeyFilter.value = await adminAPI.groups.getAllIncludingInactive()
  } catch (e) {
    console.error('Failed to load groups for API key filter:', e)
  }
}
// Resolve user's accessible groups: exclusive groups first, then public groups
const getUserGroups = (user: AdminUser) => {
  const exclusive: AdminGroup[] = []
  const publicGroups: AdminGroup[] = []
  for (const g of allGroups.value) {
    if (g.status !== 'active' || g.subscription_type !== 'standard') continue
    if (g.is_exclusive) {
      if (user.allowed_groups?.includes(g.id)) {
        exclusive.push(g)
      }
    } else {
      publicGroups.push(g)
    }
  }
  return { exclusive, publicGroups }
}

// Group filter options: "All Groups" + active exclusive groups (value = group name for fuzzy match)
const groupFilterOptions = computed(() => {
  const options: { value: string; label: string }[] = [
    { value: '', label: t('admin.users.allAuthorizedGroups') }
  ]
  for (const g of allGroups.value) {
    if (g.status !== 'active' || !g.is_exclusive || g.subscription_type !== 'standard') continue
    options.push({ value: g.name, label: g.name })
  }
  return options
})

// API Key group filter options: "All" + groups partitioned by type (value = group id).
// Uses allGroupsForApiKeyFilter which includes disabled groups.
const apiKeyGroupFilterOptions = computed(() =>
  buildApiKeyGroupFilterOptions(allGroupsForApiKeyFilter.value, {
    all: t('admin.users.allApiKeyGroups'),
    exclusive: t('admin.users.apiKeyGroupExclusive'),
    public: t('admin.users.apiKeyGroupPublic'),
    subscription: t('admin.users.apiKeyGroupSubscription'),
    disabled: t('admin.users.apiKeyGroupDisabled'),
  }) as SelectOption[]
)

// Filter values (role, status, and custom attributes)
const filters = reactive({
  role: '',
  status: '',
  hideDisabled: false,
  group: '',  // group name for fuzzy match, '' = all
  apiKeyGroup: null as number | null  // group id bound to the user's API keys, null = all
})
const activeAttributeFilters = reactive<Record<number, string>>({})

// Visible filters tracking (which filters are shown in the UI)
// Keys: 'role', 'status', 'attr_${id}'
const visibleFilters = reactive<Set<string>>(new Set())

// localStorage keys
const FILTER_VALUES_KEY = 'user-filter-values'
const VISIBLE_FILTERS_KEY = 'user-visible-filters'

// All filterable attribute definitions (enabled attributes)
const filterableAttributes = computed(() =>
  attributeDefinitions.value.filter(def => def.enabled)
)

// Built-in filter definitions
const builtInFilters = computed(() => [
  { key: 'role', name: t('admin.users.columns.role'), type: 'select' as const },
  { key: 'status', name: t('admin.users.columns.status'), type: 'select' as const },
  { key: 'group', name: t('admin.users.authorizedGroupFilter'), type: 'select' as const },
  { key: 'apiKeyGroup', name: t('admin.users.apiKeyGroupFilter'), type: 'select' as const }
])

// "筛选设置" menu: built-in filters, then custom attribute filters
const filterMenuItems = computed<DropdownMenuItem[][]>(() => {
  const groups: DropdownMenuItem[][] = [
    builtInFilters.value.map((filter) => ({
      label: filter.name,
      type: 'checkbox' as const,
      checked: visibleFilters.has(filter.key),
      onUpdateChecked: () => toggleBuiltInFilter(filter.key),
      onSelect: (event: Event) => event.preventDefault()
    }))
  ]
  if (filterableAttributes.value.length > 0) {
    groups.push(filterableAttributes.value.map((attr) => ({
      label: attr.name,
      type: 'checkbox' as const,
      checked: visibleFilters.has(`attr_${attr.id}`),
      onUpdateChecked: () => toggleAttributeFilter(attr),
      onSelect: (event: Event) => event.preventDefault()
    })))
  }
  return groups
})

// Load saved filters from localStorage
const loadSavedFilters = () => {
  try {
    // Load visible filters
    const savedVisible = localStorage.getItem(VISIBLE_FILTERS_KEY)
    if (savedVisible) {
      const parsed = JSON.parse(savedVisible) as string[]
      parsed.forEach(key => visibleFilters.add(key))
    }
    // Load filter values
    const savedValues = localStorage.getItem(FILTER_VALUES_KEY)
    if (savedValues) {
      const parsed = JSON.parse(savedValues)
      if (parsed.role) filters.role = parsed.role
      if (parsed.status) filters.status = parsed.status
      if (typeof parsed.hideDisabled === 'boolean') filters.hideDisabled = parsed.hideDisabled
      if (filters.status === 'disabled' && filters.hideDisabled) filters.hideDisabled = false
      if (parsed.group) filters.group = parsed.group
      if (typeof parsed.apiKeyGroup === 'number') filters.apiKeyGroup = parsed.apiKeyGroup
      if (parsed.attributes) {
        Object.assign(activeAttributeFilters, parsed.attributes)
      }
    }
  } catch (e) {
    console.error('Failed to load saved filters:', e)
  }
}

// Save filters to localStorage
const saveFiltersToStorage = () => {
  try {
    // Save visible filters
    localStorage.setItem(VISIBLE_FILTERS_KEY, JSON.stringify([...visibleFilters]))
    // Save filter values
    const values = {
      role: filters.role,
      status: filters.status,
      hideDisabled: filters.hideDisabled,
      group: filters.group,
      apiKeyGroup: filters.apiKeyGroup,
      attributes: activeAttributeFilters
    }
    localStorage.setItem(FILTER_VALUES_KEY, JSON.stringify(values))
  } catch (e) {
    console.error('Failed to save filters:', e)
  }
}

// Get attribute definition by ID
const getAttributeDefinition = (attrId: number): UserAttributeDefinition | undefined => {
  return attributeDefinitions.value.find(d => d.id === attrId)
}
const usageStats = ref<Record<string, BatchUserUsageStats>>({})
const platformQuotaStats = ref<Record<number, PlatformQuotaItem[]>>({})

const getPlatformUsage = (userId: number, platform: string) =>
  usageStats.value[userId]?.by_platform?.find((p) => p.platform === platform)

// 用量列前端排序：DataTable 工作在 server-side-sort 模式，所有 sortable
// 字段都会触发后端查询，而用量列数据是异步批量拉取后再合并到当前页，
// 因此采用独立的前端排序状态对当前页 users 做本地排序。
// 排序状态独立于后端 sortState 持久化；缺失数据按 0 处理（desc 沉底、asc 置顶）。
type UsageMetric = 'today' | 'total'
type UsageSortState = { key: string; metric: UsageMetric; order: 'asc' | 'desc' } | null
const USAGE_SORT_STORAGE_KEY = 'admin-users-usage-sort'

const loadInitialUsageSort = (): UsageSortState => {
  try {
    const raw = localStorage.getItem(USAGE_SORT_STORAGE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<{ key: string; metric: string; order: string }>
    if (!parsed.key || !USAGE_COLUMN_KEYS.includes(parsed.key)) return null
    const metric: UsageMetric = parsed.metric === 'total' ? 'total' : 'today'
    const order: 'asc' | 'desc' = parsed.order === 'asc' ? 'asc' : 'desc'
    return { key: parsed.key, metric, order }
  } catch {
    return null
  }
}
const usageSort = ref<UsageSortState>(loadInitialUsageSort())
const persistUsageSort = () => {
  try {
    if (usageSort.value) {
      localStorage.setItem(USAGE_SORT_STORAGE_KEY, JSON.stringify(usageSort.value))
    } else {
      localStorage.removeItem(USAGE_SORT_STORAGE_KEY)
    }
  } catch (e) {
    console.error('Failed to persist usage sort:', e)
  }
}
const clearUsageSort = () => {
  if (!usageSort.value) return
  usageSort.value = null
  persistUsageSort()
}

const isUsageSortActive = (key: string, metric: UsageMetric) =>
  !!usageSort.value && usageSort.value.key === key && usageSort.value.metric === metric
const getUsageSortOrder = (key: string, metric: UsageMetric): 'asc' | 'desc' | null =>
  isUsageSortActive(key, metric) ? usageSort.value!.order : null

// 三态循环：desc → asc → off。选完即关闭菜单（用户大多希望"选中即应用"，
// 想再切换 order 时重新打开菜单点同一项即可）。
const toggleUsageSort = (key: string, metric: UsageMetric) => {
  const cur = usageSort.value
  if (cur && cur.key === key && cur.metric === metric) {
    usageSort.value = cur.order === 'desc' ? { key, metric, order: 'asc' } : null
  } else {
    usageSort.value = { key, metric, order: 'desc' }
  }
  persistUsageSort()
}

// 列头按钮只开关菜单；首次排序由用户在菜单内选择 metric 触发（默认 desc，详见 toggleUsageSort）。
const usageSortIcon = (key: string) => {
  if (!usageSort.value || usageSort.value.key !== key) return 'i-kubai-arrow-up-down'
  return usageSort.value.order === 'desc' ? 'i-kubai-arrow-down' : 'i-kubai-arrow-up'
}

const usageSortMenuItems = (key: string): DropdownMenuItem[][] => [
  (['today', 'total'] as const).map((metric) => {
    const order = getUsageSortOrder(key, metric)
    return {
      label: metric === 'today' ? t('admin.users.today') : t('admin.users.total'),
      slot: `usage-${key}-${metric}`,
      color: order ? ('primary' as const) : undefined,
      trailingIcon: order === 'desc' ? 'i-kubai-arrow-down' : order === 'asc' ? 'i-kubai-arrow-up' : undefined,
      onSelect: () => toggleUsageSort(key, metric)
    }
  }),
  [{ type: 'label' as const, label: t('admin.users.sortCurrentPageOnly') }]
]

const getUsageValue = (userId: number, key: string, metric: UsageMetric): number => {
  const stats = usageStats.value[userId]
  if (!stats) return 0
  const platform = USAGE_COLUMN_PLATFORMS[key]
  if (platform === null) {
    return metric === 'today' ? stats.today_actual_cost ?? 0 : stats.total_actual_cost ?? 0
  }
  const p = stats.by_platform?.find((x) => x.platform === platform)
  if (!p) return 0
  return metric === 'today' ? p.today_actual_cost ?? 0 : p.total_actual_cost ?? 0
}

// 在 server-side 排序结果之上叠加用量列的本地排序；无 usageSort 时直接透传原数组。
// 稳定排序：等值按原 index 保序，避免拉取新用量数据时表行抖动。
const sortedUsers = computed(() => {
  const s = usageSort.value
  if (!s) return users.value
  return [...users.value]
    .map((row, index) => ({ row, index }))
    .sort((a, b) => {
      const av = getUsageValue(a.row.id, s.key, s.metric)
      const bv = getUsageValue(b.row.id, s.key, s.metric)
      if (av !== bv) return s.order === 'asc' ? av - bv : bv - av
      return a.index - b.index
    })
    .map((x) => x.row)
})

const {
  selectedIds,
  selectedCount,
  setSelectedIds,
  clear: clearSelection,
  removeMany: removeSelectedIds
} = useTableSelection<AdminUser>({
  rows: sortedUsers,
  getId: (user) => user.id
})

const handleSelectedKeysUpdate = (keys: Array<string | number>) => {
  setSelectedIds(keys.filter((key): key is number => typeof key === 'number'))
}

const getUserSelectionLabel = (user: AdminUser) =>
  t('admin.users.bulkLimits.selectUser', { email: user.email })

// User attribute definitions and values
const attributeDefinitions = ref<UserAttributeDefinition[]>([])
const userAttributeValues = ref<Record<number, Record<number, string>>>({})
const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
  pages: 0
})

const showCreateModal = ref(false)
const showEditModal = ref(false)
const showBulkEditModal = ref(false)
const showDeleteDialog = ref(false)
const bulkDeleteIds = ref<number[]>([])
const bulkDeleting = ref(false)
const showApiKeysModal = ref(false)
const showAttributesModal = ref(false)
const showPlatformQuotaModal = ref(false)
const editingUser = ref<AdminUser | null>(null)
const deletingUser = ref<AdminUser | null>(null)
const viewingUser = ref<AdminUser | null>(null)
const platformQuotaUser = ref<AdminUser | null>(null)

const handlePlatformQuota = (user: AdminUser) => {
  platformQuotaUser.value = user
  showPlatformQuotaModal.value = true
}

const closePlatformQuotaModal = () => {
  showPlatformQuotaModal.value = false
  platformQuotaUser.value = null
}
let abortController: AbortController | null = null
let secondaryDataSeq = 0

const isStaleSecondary = (signal?: AbortSignal, expectedSeq?: number) =>
  Boolean(signal?.aborted) || (typeof expectedSeq === 'number' && expectedSeq !== secondaryDataSeq)

const currentUserIdSet = (userIds: number[]) => new Set(userIds.map((id) => String(id)))

// 把二级数据裁剪到当前页，避免大 pageSize 反复翻页时 map 只增不减。
function keepOnly<T>(map: Record<string, T>, keep: Set<string>): Record<string, T> {
  const out: Record<string, T> = {}
  for (const key of Object.keys(map)) {
    if (keep.has(key)) out[key] = map[key]
  }
  return out
}

// 平台配额改为列表接口内联返回（include_platform_quotas），这里只做一次映射。
const collectInlinePlatformQuotas = (items: AdminUser[]) => {
  const quotas: Record<number, PlatformQuotaItem[]> = {}
  if (!hasVisiblePlatformQuotaColumn.value) return quotas
  for (const user of items) {
    if (user.platform_quotas && user.platform_quotas.length > 0) {
      quotas[user.id] = user.platform_quotas
    }
  }
  return quotas
}

const loadUsersSecondaryData = async (
  userIds: number[],
  signal?: AbortSignal,
  expectedSeq?: number
) => {
  if (userIds.length === 0) return

  const idSet = currentUserIdSet(userIds)
  const tasks: Promise<void>[] = []

  if (hasVisibleUsageColumn.value || hasVisibleCumulativeSpendColumn.value) {
    tasks.push(
      (async () => {
        try {
          const includePlatformBreakdown = ['usage_anthropic', 'usage_openai', 'usage_gemini', 'usage_antigravity']
            .some(key => !hiddenColumns.has(key))
          const usageResponse = await adminAPI.dashboard.getBatchUsersUsage(userIds, {
            signal,
            includePlatformBreakdown,
            includeCumulativeSpend: hasVisibleCumulativeSpendColumn.value
          })
          if (isStaleSecondary(signal, expectedSeq)) return
          usageStats.value = keepOnly(usageResponse.stats, idSet)
        } catch (e) {
          if (isStaleSecondary(signal, expectedSeq)) return
          console.error('Failed to load usage stats:', e)
        }
      })()
    )
  }

  tasks.push(
    (async () => {
      try {
        // 属性定义与用户列表并行加载：首屏不再被这个请求串行挡住。
        await ensureAttributeDefinitions()
        if (isStaleSecondary(signal, expectedSeq)) return
        if (!hasVisibleAttributeColumns.value) return
        const attrResponse = await adminAPI.userAttributes.getBatchUserAttributes(userIds, { signal })
        if (isStaleSecondary(signal, expectedSeq)) return
        userAttributeValues.value = attrResponse.attributes
      } catch (e) {
        if (isStaleSecondary(signal, expectedSeq)) return
        console.error('Failed to load user attribute values:', e)
      }
    })()
  )

  if (tasks.length > 0) {
    await Promise.allSettled(tasks)
  }
}

const refreshCurrentPageSecondaryData = () => {
  const userIds = users.value.map((u) => u.id)
  if (userIds.length === 0) return
  const seq = ++secondaryDataSeq
  // 复用列表请求的 AbortSignal：翻页/筛选会真正取消在途的二级请求。
  void loadUsersSecondaryData(userIds, abortController?.signal, seq)
}

// Row "…" menu (UDropdownMenu handles positioning, outside click, Escape and scroll)
const rowMenuItems = (user: AdminUser): DropdownMenuItem[][] => {
  const groups: DropdownMenuItem[][] = [
    [
      { label: t('admin.users.apiKeys'), icon: 'i-kubai-key-round', onSelect: () => handleViewApiKeys(user) },
      { label: t('admin.users.groups'), icon: 'i-kubai-users', onSelect: () => handleAllowedGroups(user) }
    ],
    [
      { label: t('admin.users.deposit'), icon: 'i-kubai-circle-plus', onSelect: () => handleDeposit(user) },
      { label: t('admin.users.withdraw'), icon: 'i-kubai-circle-minus', onSelect: () => handleWithdraw(user) },
      { label: t('admin.users.platformQuota.menuItem'), icon: 'i-kubai-chart-column-increasing', onSelect: () => handlePlatformQuota(user) },
      { label: t('admin.users.balanceHistory'), icon: 'i-kubai-wallet', onSelect: () => handleBalanceHistory(user) }
    ],
    [
      ...(user.role !== 'admin' && user.status === 'active' && isDeliverableAccountEmail(user.email)
        ? [{
            label: t('admin.users.sendPasswordReset.menuItem'),
            icon: 'i-kubai-mail',
            onSelect: () => handleSendPasswordResetLink(user)
          }]
        : []),
      // 破玻璃重置 2FA：用户自己关 2FA 要输动态码，忘了就只能在管理端重置。
      // 危险操作单独成组（error 色），对其他管理员目标也开放（后端审计里会标注
      // target_role=admin）。重置自己的 2FA 后端一律拒绝（RESET_2FA_SELF_TARGET）：
      // 过 step-up 本身就要 2FA，自己丢码走服务器上的 -reset-admin-2fa 命令行。
      {
        label: t('admin.users.reset2fa.menuItem'),
        icon: 'i-kubai-shield-off',
        color: 'error',
        onSelect: () => handleReset2FA(user)
      }
    ]
  ]
  if (user.role !== 'admin') {
    groups.push([{ label: t('common.delete'), icon: 'i-kubai-trash', color: 'error', onSelect: () => handleDelete(user) }])
  }
  return groups
}

// Exclusive groups of a row: picking one opens the replace-group dialog
const exclusiveGroupMenuItems = (user: AdminUser): DropdownMenuItem[][] => [
  [{ type: 'label', label: t('admin.users.clickToReplace') }],
  getUserGroups(user).exclusive.map((g) => ({
    label: g.name,
    icon: 'i-kubai-arrow-left-right',
    onSelect: () => openGroupReplace(user, g)
  }))
]

// Allowed groups modal state
const showAllowedGroupsModal = ref(false)
const allowedGroupsUser = ref<AdminUser | null>(null)

// Group replace modal state
const showGroupReplaceModal = ref(false)
const groupReplaceUser = ref<AdminUser | null>(null)
const groupReplaceOldGroup = ref<{ id: number; name: string } | null>(null)

// 破玻璃重置 2FA 弹窗状态：目标用户、原因必填、step-up 二次验证都在弹窗内完成。
const showReset2FAModal = ref(false)
const reset2FAUser = ref<AdminUser | null>(null)
const showSendResetLinkDialog = ref(false)
const sendResetLinkUser = ref<AdminUser | null>(null)
const sendingResetLink = ref(false)

// Balance (Deposit/Withdraw) modal state
const showBalanceModal = ref(false)
const hasOpenedBalanceModal = ref(false)
const balanceUser = ref<AdminUser | null>(null)
const balanceOperation = ref<'add' | 'subtract'>('add')

// Balance History modal state
const showBalanceHistoryModal = ref(false)
const balanceHistoryUser = ref<AdminUser | null>(null)

// 计算剩余天数
const getDaysRemaining = (expiresAt: string): number => {
  const now = new Date()
  const expires = new Date(expiresAt)
  const diffMs = expires.getTime() - now.getTime()
  return Math.ceil(diffMs / (1000 * 60 * 60 * 24))
}

const loadAttributeDefinitions = async () => {
  try {
    attributeDefinitions.value = await adminAPI.userAttributes.listEnabledDefinitions()
  } catch (e) {
    console.error('Failed to load attribute definitions:', e)
  }
}

// 属性定义只拉一次；首屏与用户列表并行，不再串行 await。
let attributeDefinitionsPromise: Promise<void> | null = null
const ensureAttributeDefinitions = (): Promise<void> => {
  if (!attributeDefinitionsPromise) {
    attributeDefinitionsPromise = loadAttributeDefinitions()
  }
  return attributeDefinitionsPromise
}

const reloadAttributeDefinitions = async () => {
  attributeDefinitionsPromise = loadAttributeDefinitions()
  await attributeDefinitionsPromise
}

// Handle attributes modal close - reload definitions and users
const handleAttributesModalClose = async () => {
  showAttributesModal.value = false
  invalidateViewCache('admin:users')
  await reloadAttributeDefinitions()
  loadUsers()
}

const isDefaultUsersQuery = (attrFilters: Record<number, string>) => (
  pagination.page === 1 &&
  !searchQuery.value &&
  !filters.role &&
  !filters.status &&
  !filters.hideDisabled &&
  !filters.group &&
  filters.apiKeyGroup == null &&
  Object.keys(attrFilters).length === 0
)

const fetchUsers = async (silent = false) => {
  abortController?.abort()
  const currentAbortController = new AbortController()
  abortController = currentAbortController
  const { signal } = currentAbortController
  const cacheGen = getViewCacheGeneration()
  const isSilent = silent === true && hasLoadedOnce.value
  if (!isSilent) {
    loading.value = true
  }
  try {
    // Build attribute filters from active filters
    const attrFilters: Record<number, string> = {}
    for (const [attrId, value] of Object.entries(activeAttributeFilters)) {
      if (value) {
        attrFilters[Number(attrId)] = value
      }
    }

    const wasDefaultQuery = isDefaultUsersQuery(attrFilters)
    const reqPageSize = pagination.page_size
    const reqSortBy = sortState.sort_by
    const reqSortOrder = sortState.sort_order

    const response = await adminAPI.users.list(
      pagination.page,
      reqPageSize,
      {
        role: filters.role as any,
        status: filters.status as any,
        ...(filters.hideDisabled ? { exclude_disabled: true } : {}),
        search: searchQuery.value || undefined,
        group_name: filters.group || undefined,
        api_key_group_id: filters.apiKeyGroup ?? undefined,
        attributes: Object.keys(attrFilters).length > 0 ? attrFilters : undefined,
        // 订阅、可用分组只在对应列表列可见时联表批量加载。
        include_subscriptions: !hiddenColumns.has('subscriptions'),
        include_allowed_groups: hasVisibleGroupsColumn.value,
        // 配额列可见时让后端一次批量内联，替代逐行 GET /admin/users/:id/platform-quotas
        include_platform_quotas: hasVisiblePlatformQuotaColumn.value,
        // Hide-by-default column: skip the per-page MAX(usage_logs.created_at)
        // query unless the column is visible or the user is sorting by it.
        include_last_used_at: !hiddenColumns.has('last_used_at') || reqSortBy === 'last_used_at',
        sort_by: reqSortBy,
        sort_order: reqSortOrder
      },
      { signal }
    )
    if (signal.aborted || !isViewCacheGenerationCurrent(cacheGen)) {
      return
    }
    users.value = response.items
    pagination.total = response.total
    pagination.pages = response.pages
    hasLoadedOnce.value = true
    if (wasDefaultQuery && isDefaultUsersQuery(attrFilters)) {
      setViewCache<AdminUsersInitCache>(USERS_CACHE_KEY, {
        items: response.items,
        total: response.total,
        pages: response.pages,
        pageSize: reqPageSize,
        sortBy: reqSortBy,
        sortOrder: reqSortOrder
      }, { generation: cacheGen })
    }
    // 清空上一页二级数据，避免同 ID 更新或请求失败时短暂展示过期数字。
    if (!isSilent) {
      usageStats.value = {}
      userAttributeValues.value = {}
    }
    // 配额随列表响应一起到达，不再逐行发请求。
    platformQuotaStats.value = collectInlinePlatformQuotas(response.items)

    // Defer heavy secondary data so table can render first.
    if (response.items.length > 0) {
      const userIds = response.items.map((u) => u.id)
      const seq = ++secondaryDataSeq
      window.setTimeout(() => {
        if (signal.aborted || seq !== secondaryDataSeq) return
        void loadUsersSecondaryData(userIds, signal, seq)
      }, 50)
    }
  } catch (error: any) {
    const errorInfo = error as { name?: string; code?: string }
    if (errorInfo?.name === 'AbortError' || errorInfo?.name === 'CanceledError' || errorInfo?.code === 'ERR_CANCELED') {
      return
    }
    if (!isSilent) {
      const message = error.response?.data?.detail || error.message || t('admin.users.failedToLoad')
      appStore.showError(message)
    }
    console.error('Error loading users:', error)
  } finally {
    if (abortController === currentAbortController) {
      loading.value = false
    }
  }
}

const loadUsers = () => fetchUsers(false)

const handleUserMutationSuccess = () => {
  invalidateViewCache('admin:users')
  invalidateViewCache('admin:dashboard:init')
  void loadUsers()
}

const handleBulkLimitsSuccess = async () => {
  invalidateViewCache('admin:users')
  clearSelection()
  await loadUsers()
}

let searchTimeout: ReturnType<typeof setTimeout>
const handleSearch = () => {
  clearTimeout(searchTimeout)
  searchTimeout = setTimeout(() => {
    pagination.page = 1
    loadUsers()
  }, 300)
}

const handlePageChange = (page: number) => {
  // 确保页码在有效范围内
  const validPage = Math.max(1, Math.min(page, pagination.pages || 1))
  pagination.page = validPage
  loadUsers()
}

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
  loadUsers()
}

const handleSort = (key: string, order: 'asc' | 'desc') => {
  clearUsageSort()
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  loadUsers()
}

// Filter helpers
const getAttributeDefinitionName = (attrId: number): string => {
  const def = attributeDefinitions.value.find(d => d.id === attrId)
  return def?.name || String(attrId)
}

// Toggle a built-in filter (role/status)
const toggleBuiltInFilter = (key: string) => {
  if (visibleFilters.has(key)) {
    visibleFilters.delete(key)
    if (key === 'role') filters.role = ''
    if (key === 'status') filters.status = ''
    if (key === 'group') filters.group = ''
    if (key === 'apiKeyGroup') filters.apiKeyGroup = null
  } else {
    visibleFilters.add(key)
    if (key === 'group') loadAllGroups()
    if (key === 'apiKeyGroup') loadAllGroupsForApiKeyFilter()
  }
  saveFiltersToStorage()
  pagination.page = 1
  loadUsers()
}

// Toggle a custom attribute filter
const toggleAttributeFilter = (attr: UserAttributeDefinition) => {
  const key = `attr_${attr.id}`
  if (visibleFilters.has(key)) {
    visibleFilters.delete(key)
    delete activeAttributeFilters[attr.id]
  } else {
    visibleFilters.add(key)
    activeAttributeFilters[attr.id] = ''
  }
  saveFiltersToStorage()
  pagination.page = 1
  loadUsers()
}

const updateAttributeFilter = (attrId: number, value: string) => {
  activeAttributeFilters[attrId] = value
}

let attributeFilterTimer: ReturnType<typeof setTimeout> | null = null
const scheduleAttributeFilterApply = () => {
  if (attributeFilterTimer) clearTimeout(attributeFilterTimer)
  attributeFilterTimer = setTimeout(() => {
    attributeFilterTimer = null
    pagination.page = 1
    applyFilter()
  }, 300)
}

const flushAttributeFilterApply = () => {
  if (attributeFilterTimer) {
    clearTimeout(attributeFilterTimer)
    attributeFilterTimer = null
  }
  pagination.page = 1
  applyFilter()
}

const handleAttributeFilterBlur = () => {
  if (attributeFilterTimer !== null) {
    flushAttributeFilterApply()
  }
}

const clearSingleAttributeFilter = (attrId: number) => {
  activeAttributeFilters[attrId] = ''
  flushAttributeFilterApply()
}

const activeUserFilterCount = computed(() => {
  let count = 0
  if (searchQuery.value.trim()) count += 1
  if (filters.role) count += 1
  if (filters.status) count += 1
  if (filters.hideDisabled) count += 1
  if (filters.group) count += 1
  if (filters.apiKeyGroup != null) count += 1
  for (const val of Object.values(activeAttributeFilters)) {
    if (String(val ?? '').trim()) count += 1
  }
  return count
})

const resetAllUserFilters = () => {
  if (attributeFilterTimer) {
    clearTimeout(attributeFilterTimer)
    attributeFilterTimer = null
  }
  searchQuery.value = ''
  filters.role = ''
  filters.status = ''
  filters.hideDisabled = false
  filters.group = ''
  filters.apiKeyGroup = null
  for (const key of Object.keys(activeAttributeFilters)) {
    activeAttributeFilters[Number(key)] = ''
  }
  pagination.page = 1
  applyFilter()
}

// Apply filter and save to localStorage
const applyFilter = () => {
  pagination.page = 1
  saveFiltersToStorage()
  loadUsers()
}

const handleHideDisabledChange = (val: boolean) => {
  filters.hideDisabled = Boolean(val)
  if (filters.hideDisabled && filters.status === 'disabled') {
    filters.status = ''
  }
  pagination.page = 1
  applyFilter()
}

const handleStatusFilterChange = () => {
  if (filters.status !== '' && filters.hideDisabled) {
    filters.hideDisabled = false
  }
  pagination.page = 1
  applyFilter()
}

const handleEdit = (user: AdminUser) => {
  editingUser.value = user
  showEditModal.value = true
}

const closeEditModal = () => {
  showEditModal.value = false
  editingUser.value = null
}

const handleToggleStatus = async (user: AdminUser) => {
  const newStatus = user.status === 'active' ? 'disabled' : 'active'
  try {
    // 启停账号属账号安全敏感操作：后端要求 step-up 二次验证，这里负责弹码并重试。
    await stepUp.run(() => adminAPI.users.toggleStatus(user.id, newStatus))
    invalidateViewCache('admin:users')
    appStore.showSuccess(
      newStatus === 'active' ? t('admin.users.userEnabled') : t('admin.users.userDisabled')
    )
    loadUsers()
  } catch (error: any) {
    if (isStepUpCancelled(error)) return
    if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    appStore.showError(error.response?.data?.detail || t('admin.users.failedToToggle'))
    console.error('Error toggling user status:', error)
  }
}

const handleViewApiKeys = (user: AdminUser) => {
  viewingUser.value = user
  showApiKeysModal.value = true
}

const closeApiKeysModal = () => {
  showApiKeysModal.value = false
  viewingUser.value = null
}

const handleAllowedGroups = (user: AdminUser) => {
  allowedGroupsUser.value = user
  showAllowedGroupsModal.value = true
}

const closeAllowedGroupsModal = () => {
  showAllowedGroupsModal.value = false
  allowedGroupsUser.value = null
}

const openGroupReplace = (user: AdminUser, group: { id: number; name: string }) => {
  groupReplaceUser.value = user
  groupReplaceOldGroup.value = group
  showGroupReplaceModal.value = true
}

const closeGroupReplaceModal = () => {
  showGroupReplaceModal.value = false
  groupReplaceUser.value = null
  groupReplaceOldGroup.value = null
}

const handleReset2FA = (user: AdminUser) => {
  reset2FAUser.value = user
  showReset2FAModal.value = true
}

const closeReset2FAModal = () => {
  showReset2FAModal.value = false
  reset2FAUser.value = null
}

// 重置成功后刷新列表：2FA 状态变了，行上的数据要重新取。
const handleReset2FASuccess = () => {
  invalidateViewCache('admin:users')
  loadUsers()
}

const handleSendPasswordResetLink = (user: AdminUser) => {
  sendResetLinkUser.value = user
  showSendResetLinkDialog.value = true
}

const closeSendResetLinkDialog = () => {
  if (sendingResetLink.value) return
  showSendResetLinkDialog.value = false
  sendResetLinkUser.value = null
}

const confirmSendPasswordResetLink = async () => {
  const target = sendResetLinkUser.value
  if (!target || sendingResetLink.value) return
  sendingResetLink.value = true
  try {
    const res = await stepUp.run(() => adminAPI.users.sendUserPasswordResetLink(target.id))
    appStore.showSuccess(
      t('admin.users.sendPasswordReset.success', {
        email: res?.email_masked || target.email,
        minutes: res?.expires_in_minutes || 30,
      })
    )
    showSendResetLinkDialog.value = false
    sendResetLinkUser.value = null
  } catch (e: any) {
    if (isStepUpCancelled(e)) {
      return
    }
    if (isStepUpBlocked(e)) {
      appStore.showError(
        stepUpBlockReason(e) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    const code = e?.code || e?.response?.data?.code
    if (code === 'SUBSITE_PASSWORD_RESET_COOLDOWN') {
      appStore.showError(t('admin.users.sendPasswordReset.cooldown'))
    } else if (code === 'EMAIL_UNSENDABLE') {
      appStore.showError(t('admin.users.sendPasswordReset.unsendable'))
    } else if (e?.status === 429 || e?.response?.status === 429) {
      appStore.showError(t('admin.users.sendPasswordReset.rateLimited'))
    } else {
      appStore.showError(e?.message || t('admin.users.sendPasswordReset.failed'))
    }
  } finally {
    sendingResetLink.value = false
  }
}

const handleDelete = (user: AdminUser) => {
  deletingUser.value = user
  showDeleteDialog.value = true
}

const confirmDelete = async () => {
  const user = deletingUser.value
  if (!user) return
  try {
    await stepUp.run(() => adminAPI.users.delete(user.id))
    invalidateViewCache('admin:users')
    invalidateViewCache('admin:dashboard:init')
    appStore.showSuccess(t('common.success'))
    showDeleteDialog.value = false
    deletingUser.value = null
    loadUsers()
  } catch (error: any) {
    if (isStepUpCancelled(error)) return
    if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    appStore.showError(error.response?.data?.detail || t('admin.users.failedToDelete'))
    console.error('Error deleting user:', error)
  }
}

const confirmBulkDelete = async () => {
  const ids = bulkDeleteIds.value
  bulkDeleteIds.value = []
  bulkDeleting.value = true
  const deletedIds: number[] = []
  try {
    // 批量删除同样需要 step-up：首次调用弹码，授权后整批重试一次。
    await stepUp.run(async () => {
      for (const id of ids) {
        try {
          await adminAPI.users.delete(id)
          deletedIds.push(id)
        } catch (error) {
          if (isStepUpRequired(error)) throw error
          console.error('Error deleting user:', error)
        }
      }
    })
  } catch (error: unknown) {
    bulkDeleting.value = false
    if (isStepUpCancelled(error)) return
    if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    throw error
  }
  removeSelectedIds(deletedIds)
  if (deletedIds.length > 0) {
    invalidateViewCache('admin:users')
    invalidateViewCache('admin:dashboard:init')
    appStore.showSuccess(t('admin.users.bulkDelete.success', { count: deletedIds.length }))
    pagination.page = 1
  }
  const failed = ids.length - deletedIds.length
  if (failed > 0) appStore.showError(t('admin.users.bulkDelete.failed', { count: failed }))
  await loadUsers()
  bulkDeleting.value = false
}

const handleDeposit = (user: AdminUser) => {
  balanceUser.value = user
  balanceOperation.value = 'add'
  hasOpenedBalanceModal.value = true
  showBalanceModal.value = true
}

const handleWithdraw = (user: AdminUser) => {
  balanceUser.value = user
  balanceOperation.value = 'subtract'
  hasOpenedBalanceModal.value = true
  showBalanceModal.value = true
}

const closeBalanceModal = () => {
  showBalanceModal.value = false
  balanceUser.value = null
}

const handleNavigateToUserUsage = (user: AdminUser) => {
  if (!user?.id) return
  void router?.push({ path: '/admin/usage', query: { user_id: String(user.id) } })
}

const handleNavigateToUserOrders = (user: AdminUser) => {
  if (!user?.id) return
  const search = (user.email || '').trim() || String(user.id)
  void router?.push({ path: '/admin/orders', query: { search } })
}

const handleBalanceHistory = (user: AdminUser) => {
  balanceHistoryUser.value = user
  showBalanceHistoryModal.value = true
}

const closeBalanceHistoryModal = () => {
  showBalanceHistoryModal.value = false
  balanceHistoryUser.value = null
}

// Handle deposit from balance history modal
const handleDepositFromHistory = () => {
  if (balanceHistoryUser.value) {
    handleDeposit(balanceHistoryUser.value)
  }
}

// Handle withdraw from balance history modal
const handleWithdrawFromHistory = () => {
  if (balanceHistoryUser.value) {
    handleWithdraw(balanceHistoryUser.value)
  }
}

const cachedInitialUsers = !hasSavedUserFiltersInStorage()
  ? getViewCache<AdminUsersInitCache>(USERS_CACHE_KEY)
  : undefined
if (
  cachedInitialUsers &&
  cachedInitialUsers.pageSize === pagination.page_size &&
  cachedInitialUsers.sortBy === sortState.sort_by &&
  cachedInitialUsers.sortOrder === sortState.sort_order
) {
  users.value = cachedInitialUsers.items
  pagination.total = cachedInitialUsers.total
  pagination.pages = cachedInitialUsers.pages
  platformQuotaStats.value = collectInlinePlatformQuotas(cachedInitialUsers.items)
  hasLoadedOnce.value = true
}

onMounted(() => {
  loadSavedFilters()
  loadSavedColumns()
  // 属性定义与用户列表并行：首屏不再等一个次要请求。
  void ensureAttributeDefinitions()
  void fetchUsers(hasLoadedOnce.value)
  if (hasVisibleGroupsColumn.value || visibleFilters.has('group')) {
    loadAllGroups()
  }
  if (visibleFilters.has('apiKeyGroup')) {
    loadAllGroupsForApiKeyFilter()
  }
  idleUsersModalsPrewarm.start()
})

onUnmounted(() => {
  idleUsersModalsPrewarm.cancel()
  clearTimeout(searchTimeout)
  if (attributeFilterTimer !== null) {
    clearTimeout(attributeFilterTimer)
    attributeFilterTimer = null
  }
  abortController?.abort()
})
</script>

<style scoped>
/* Compact, zero-overflow desktop table density for /admin/users so 1440px & 1920px fit with zero scrollbar. */
@layer components {
  @media (min-width: 768px) {
    .admin-users-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.4375rem !important;
      font-size: 0.75rem !important;
    }
    .admin-users-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.4375rem !important;
      padding-block: 0.625rem !important;
    }
    .admin-users-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.6875rem !important;
      padding-inline-end: 0 !important;
    }
    .admin-users-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.6875rem !important;
    }
  }
  @media (min-width: 1536px) {
    .admin-users-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.625rem !important;
      font-size: 0.8125rem !important;
    }
    .admin-users-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.625rem !important;
      padding-block: 0.75rem !important;
    }
    .admin-users-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.875rem !important;
      padding-inline-end: 0 !important;
    }
    .admin-users-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.875rem !important;
    }
  }
}
</style>

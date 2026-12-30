<template>
  <AppLayout>
    <TablePageLayout class="admin-teams-workbench">
      <template #actions>
        <AdminPageHeader
          :title="t('admin.teams.title')"
          :description="t('admin.teams.description')"
        >
          <template #actions>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
              :loading="loading"
              @click="loadTeams"
            >
              {{ t('admin.teams.actions.refresh') }}
            </UButton>
          </template>
        </AdminPageHeader>
      </template>

      <template #filters>
        <PageToolbar>
          <template #left>
            <div class="w-full sm:w-72">
              <SearchInput
                v-model="filters.search"
                :placeholder="t('admin.teams.filters.searchPlaceholder')"
                @search="handleSearch"
              />
            </div>
            <div class="w-full sm:w-40">
              <Select
                v-model="filters.status"
                :options="statusOptions"
                :placeholder="t('admin.teams.filters.statusPlaceholder')"
                @update:model-value="handleFilterChange"
              />
            </div>
            <label class="flex h-8 cursor-pointer items-center gap-2 rounded-md border border-default bg-default px-2.5 text-xs font-medium text-default transition-colors hover:bg-elevated/60 max-sm:h-10 max-sm:rounded-xl max-sm:px-3">
              <USwitch
                v-model="filters.includeDeleted"
                size="sm"
                @update:model-value="handleFilterChange"
              />
              <span class="whitespace-nowrap">
                {{ t('admin.teams.filters.includeDeleted') }}
              </span>
            </label>
          </template>
          <template #right>
            <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">
              {{ t('admin.teams.totalMeta', { total }) }}
            </UBadge>
          </template>
        </PageToolbar>

        <UAlert
          v-if="loadError"
          color="error"
          variant="soft"
          icon="i-kubai-circle-alert"
          class="mt-3"
          :title="t('admin.teams.states.loadFailed')"
          :description="loadError"
        >
          <template #actions>
            <UButton
              size="xs"
              color="error"
              variant="solid"
              @click="loadTeams"
            >
              {{ t('admin.teams.actions.retry') }}
            </UButton>
          </template>
        </UAlert>
      </template>

      <template #table>
        <DataTable
          :columns="teamColumns"
          :data="teams"
          :loading="loading"
          :sticky-actions-column="false"
        >
          <template #cell-team="{ row }">
            <div class="min-w-0 max-w-[12.5rem] space-y-0.5 xl:max-w-[15rem] 2xl:max-w-[18rem]">
              <div class="flex min-w-0 items-center gap-1.5">
                <span class="truncate font-semibold text-highlighted" :title="row.name">
                  {{ row.name }}
                </span>
                <span class="shrink-0 font-mono text-[11px] tabular-nums text-dimmed">#{{ row.id }}</span>
                <UBadge
                  v-if="row.subsite_id"
                  color="info"
                  variant="soft"
                  size="xs"
                  class="shrink-0 whitespace-nowrap"
                >
                  {{ t('admin.teams.badges.subsite', { id: row.subsite_id }) }}
                </UBadge>
                <UBadge
                  v-if="row.deleted_at"
                  color="error"
                  variant="soft"
                  size="xs"
                  class="shrink-0 whitespace-nowrap"
                >
                  {{ t('admin.teams.badges.deleted') }}
                </UBadge>
              </div>
              <p
                v-if="row.description"
                class="line-clamp-1 text-xs text-muted"
                :title="row.description"
              >
                {{ row.description }}
              </p>
            </div>
          </template>

          <template #cell-owner="{ row }">
            <div class="min-w-0 max-w-[10rem] space-y-0.5 text-xs xl:max-w-[12.5rem]">
              <div class="truncate font-medium text-highlighted" :title="row.owner_username || `#${row.owner_user_id}`">
                {{ row.owner_username || `#${row.owner_user_id}` }}
              </div>
              <div
                v-if="row.owner_email"
                class="truncate text-muted"
                :title="row.owner_email"
              >
                {{ row.owner_email }}
              </div>
            </div>
          </template>

          <template #cell-members="{ row }">
            <span class="whitespace-nowrap font-mono text-xs tabular-nums">
              <span class="font-medium text-highlighted">{{ row.member_count }}</span>
              <span class="text-dimmed"> / {{ row.max_members }}</span>
            </span>
          </template>

          <template #cell-keys="{ row }">
            <span class="whitespace-nowrap font-mono text-xs tabular-nums">
              <span class="font-medium text-highlighted">{{ row.api_key_count }}</span>
              <span class="text-dimmed"> / {{ row.max_api_keys }}</span>
            </span>
          </template>

          <template #cell-balance="{ row }">
            <div class="space-y-0.5 whitespace-nowrap">
              <div class="font-mono text-xs font-semibold tabular-nums text-highlighted">
                {{ formatTeamUsd(row.balance) }}
              </div>
              <div
                v-if="row.frozen_balance > 0"
                class="font-mono text-[11px] tabular-nums text-warning"
              >
                {{ t('admin.teams.frozenShort', { amount: formatTeamUsd(row.frozen_balance) }) }}
              </div>
            </div>
          </template>

          <template #cell-spend="{ row }">
            <div class="flex flex-col items-start gap-1 font-mono text-xs tabular-nums">
              <HelpTooltip
                v-if="(row.daily_limit_usd ?? 0) > 0"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="formatQuotaTooltip(t('admin.teams.fields.dailyLimitUsd'), row.daily_usage_usd, row.daily_limit_usd ?? 0)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4" data-testid="admin-team-spend-daily">
                    <span class="w-3.5 shrink-0 font-sans text-[10px] font-medium text-dimmed">D</span>
                    <div class="h-1.5 w-10 shrink-0 overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.daily_usage_usd, row.daily_limit_usd ?? 0)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.daily_usage_usd, row.daily_limit_usd ?? 0)})` }"
                      />
                    </div>
                    <span :class="quotaTextClass(row.daily_usage_usd, row.daily_limit_usd ?? 0)">
                      {{ Number(row.daily_usage_usd || 0).toFixed(2) }} / {{ Number(row.daily_limit_usd).toFixed(2) }} $
                    </span>
                  </div>
                </template>
              </HelpTooltip>
              <div v-else class="whitespace-nowrap text-[11px]" :class="row.daily_usage_usd > 0 ? 'text-default' : 'text-dimmed'">
                {{ t('admin.teams.dailyShort', { amount: formatTeamUsd(row.daily_usage_usd) }) }}
              </div>

              <HelpTooltip
                v-if="(row.monthly_limit_usd ?? 0) > 0"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="formatQuotaTooltip(t('admin.teams.fields.monthlyLimitUsd'), row.monthly_usage_usd, row.monthly_limit_usd ?? 0)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] leading-4" data-testid="admin-team-spend-monthly">
                    <span class="w-3.5 shrink-0 font-sans text-[10px] font-medium text-dimmed">M</span>
                    <div class="h-1.5 w-10 shrink-0 overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.monthly_usage_usd, row.monthly_limit_usd ?? 0)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.monthly_usage_usd, row.monthly_limit_usd ?? 0)})` }"
                      />
                    </div>
                    <span :class="quotaTextClass(row.monthly_usage_usd, row.monthly_limit_usd ?? 0)">
                      {{ Number(row.monthly_usage_usd || 0).toFixed(2) }} / {{ Number(row.monthly_limit_usd).toFixed(2) }} $
                    </span>
                  </div>
                </template>
              </HelpTooltip>
              <div v-else class="whitespace-nowrap text-[11px]" :class="row.monthly_usage_usd > 0 ? 'text-muted' : 'text-dimmed'">
                {{ t('admin.teams.monthlyShort', { amount: formatTeamUsd(row.monthly_usage_usd) }) }}
              </div>
            </div>
          </template>

          <template #cell-status="{ row }">
            <UBadge
              :color="teamStatusColor(row.status)"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
            >
              {{ t(`admin.teams.status.${row.status}`) }}
            </UBadge>
          </template>

          <template #cell-created_at="{ row }">
            <div
              v-if="row.created_at"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatTeamDateTime(row.created_at)"
            >
              <span class="whitespace-nowrap text-xs text-default">
                {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatTeamDateTime(row.created_at)).time"
                class="whitespace-nowrap text-[11px] text-dimmed"
              >
                {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).time }}
              </span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex flex-nowrap items-center justify-end gap-0.5">
              <AdminRowAction
                :label="t('admin.teams.actions.detail')"
                tone="neutral"
                @click="openDetailDialog(row)"
              >
                <template #icon>
                  <UIcon name="i-kubai-eye" class="size-4" aria-hidden="true" />
                </template>
              </AdminRowAction>
              <AdminRowAction
                v-if="!row.deleted_at"
                :label="t('admin.teams.actions.adjustBalance')"
                tone="primary"
                @click="openBalanceDialog(row)"
              >
                <template #icon>
                  <UIcon name="i-kubai-wallet" class="size-4" aria-hidden="true" />
                </template>
              </AdminRowAction>
              <AdminRowAction
                v-if="!row.deleted_at"
                :label="
                  row.status === 'active'
                    ? t('admin.teams.actions.disable')
                    : t('admin.teams.actions.enable')
                "
                :tone="row.status === 'active' ? 'warning' : 'success'"
                @click="openStatusDialog(row)"
              >
                <template #icon>
                  <UIcon :name="row.status === 'active' ? 'i-kubai-circle-pause' : 'i-kubai-play-circle'" class="size-4" aria-hidden="true" />
                </template>
              </AdminRowAction>
              <AdminRowAction
                v-if="!row.deleted_at"
                :label="t('admin.teams.actions.dissolve')"
                tone="danger"
                @click="openDissolveDialog(row)"
              >
                <template #icon>
                  <UIcon name="i-kubai-trash" class="size-4" aria-hidden="true" />
                </template>
              </AdminRowAction>
            </div>
          </template>

          <template #empty>
            <EmptyState
              icon="i-kubai-users"
              :title="t('admin.teams.empty.title')"
              :description="t('admin.teams.empty.description')"
            />
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="total > 0"
          :total="total"
          :page="page"
          :page-size="pageSize"
          @update:page="handlePageChange"
          @update:page-size="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>

    <!-- Team Detail Modal -->
    <BaseDialog
      :show="showDetailDialog"
      :title="detailTitle"
      :description="detailSubtitle"
      width="extra-wide"
      @close="closeDetailDialog"
    >
      <div v-if="detailLoading" class="space-y-4 py-2">
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div
            v-for="idx in 4"
            :key="idx"
            class="h-20 animate-pulse motion-reduce:animate-none rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)]"
          />
        </div>
        <div class="h-48 animate-pulse motion-reduce:animate-none rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)]" />
      </div>

      <UAlert
        v-else-if="detailError"
        color="error"
        variant="soft"
        icon="i-kubai-circle-alert"
        :title="t('admin.teams.detail.loadFailed')"
        :description="detailError"
      >
        <template #actions>
          <UButton
            size="xs"
            color="error"
            variant="solid"
            @click="selectedTeamId && fetchTeamDetail(selectedTeamId)"
          >
            {{ t('admin.teams.actions.retry') }}
          </UButton>
        </template>
      </UAlert>

      <div v-else-if="teamDetail" class="space-y-5">
        <!-- Summary Metrics -->
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <div class="rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] p-3.5">
            <div class="text-xs font-medium text-[var(--console-muted)]">
              {{ t('admin.teams.detail.balanceLabel') }}
            </div>
            <div class="mt-1 font-mono text-lg font-semibold text-[var(--console-ink)]">
              {{ formatTeamUsd(teamDetail.team.balance) }}
            </div>
            <div class="mt-0.5 text-xs text-[var(--console-muted)]">
              {{ t('admin.teams.frozenShort', { amount: formatTeamUsd(teamDetail.team.frozen_balance) }) }}
            </div>
          </div>

          <div class="rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] p-3.5">
            <div class="text-xs font-medium text-[var(--console-muted)]">
              {{ t('admin.teams.detail.ownerLabel') }}
            </div>
            <div class="mt-1 text-sm font-semibold text-[var(--console-ink)] wrap-anywhere">
              {{ teamDetail.owner_username || `#${teamDetail.team.owner_user_id}` }}
            </div>
            <div class="mt-0.5 text-xs text-[var(--console-muted)] wrap-anywhere">
              {{ teamDetail.owner_email || `ID #${teamDetail.team.owner_user_id}` }}
            </div>
          </div>

          <div class="rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] p-3.5">
            <div class="text-xs font-medium text-[var(--console-muted)]">
              {{ t('admin.teams.detail.capacityLabel') }}
            </div>
            <div class="mt-1 font-mono text-sm font-semibold text-[var(--console-ink)]">
              {{ teamDetail.member_count }} / {{ teamDetail.team.max_members }} {{ t('admin.teams.detail.membersUnit') }}
            </div>
            <div class="mt-0.5 font-mono text-xs text-[var(--console-muted)]">
              {{ teamDetail.api_key_count }} / {{ teamDetail.team.max_api_keys }} {{ t('admin.teams.detail.keysUnit') }}
            </div>
          </div>

          <div class="rounded-2xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] p-3.5">
            <div class="text-xs font-medium text-[var(--console-muted)]">
              {{ t('admin.teams.detail.spendLabel') }}
            </div>
            <div class="mt-1 font-mono text-sm font-semibold text-[var(--console-ink)]">
              {{ t('admin.teams.dailyShort', { amount: formatTeamUsd(teamDetail.team.daily_usage_usd) }) }}
            </div>
            <div class="mt-0.5 font-mono text-xs text-[var(--console-muted)]">
              {{ t('admin.teams.monthlyShort', { amount: formatTeamUsd(teamDetail.team.monthly_usage_usd) }) }}
            </div>
          </div>
        </div>

        <ConsoleTabs
          id="admin-team-detail-tabs"
          :label="t('admin.teams.detail.tabsLabel')"
          :model-value="detailTab"
          :items="detailTabItems"
          @update:model-value="handleDetailTabChange"
        />

        <!-- Members Tab -->
        <div v-if="detailTab === 'members'" class="space-y-3">
          <DataTable
            :columns="memberColumns"
            :data="teamDetail.members"
            :loading="false"
            :sticky-actions-column="false"
          >
            <template #cell-member="{ row }">
              <div class="space-y-0.5">
                <div class="font-medium text-[var(--console-ink)] wrap-anywhere">
                  {{ row.username || `#${row.user_id}` }}
                </div>
                <div v-if="row.email" class="text-xs text-[var(--console-muted)] wrap-anywhere">
                  {{ row.email }}
                </div>
              </div>
            </template>

            <template #cell-role="{ row }">
              <UBadge :color="teamRoleColor(row.role)" variant="soft" size="sm">
                {{ t(`admin.teams.roles.${row.role}`) }}
              </UBadge>
            </template>

            <template #cell-status="{ row }">
              <UBadge :color="teamMemberStatusColor(row.status)" variant="soft" size="sm">
                {{ t(`admin.teams.memberStatus.${row.status}`) }}
              </UBadge>
            </template>

            <template #cell-quota="{ row }">
              <HelpTooltip
                v-if="(row.quota_limit ?? 0) > 0"
                trigger="hover"
                side="top"
                width-class="w-max max-w-64"
                :open-delay="120"
                :close-delay="100"
                :content="formatQuotaTooltip(t('admin.teams.detail.columns.quota'), row.quota_used ?? 0, row.quota_limit ?? 0)"
                class="!ml-0"
              >
                <template #trigger>
                  <div class="inline-flex w-full max-w-[11rem] items-center gap-1.5 text-[11px] leading-4" data-testid="admin-team-member-quota-inline">
                    <div class="h-1.5 min-w-10 flex-1 overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          quotaBarClass(row.quota_used ?? 0, row.quota_limit ?? 0)
                        ]"
                        :style="{ transform: `scaleX(${quotaRatio(row.quota_used ?? 0, row.quota_limit ?? 0)})` }"
                      />
                    </div>
                    <span :class="['shrink-0 whitespace-nowrap font-mono font-medium tabular-nums', quotaTextClass(row.quota_used ?? 0, row.quota_limit ?? 0)]">
                      {{ Number(row.quota_used ?? 0).toFixed(2) }} / {{ Number(row.quota_limit ?? 0).toFixed(2) }} $
                    </span>
                  </div>
                </template>
              </HelpTooltip>
              <span
                v-else-if="(row.quota_used ?? 0) > 0"
                class="whitespace-nowrap font-mono text-xs font-medium tabular-nums text-highlighted"
              >
                {{ formatTeamUsd(row.quota_used) }}
              </span>
              <span v-else class="text-xs text-dimmed">—</span>
            </template>

            <template #cell-joined_at="{ row }">
              <div
                v-if="row.joined_at"
                class="flex flex-col leading-tight tabular-nums"
                :title="formatTeamDateTime(row.joined_at)"
              >
                <span class="whitespace-nowrap text-xs text-default">
                  {{ splitFormattedDateTime(formatTeamDateTime(row.joined_at)).date }}
                </span>
                <span
                  v-if="splitFormattedDateTime(formatTeamDateTime(row.joined_at)).time"
                  class="whitespace-nowrap text-[11px] text-dimmed"
                >
                  {{ splitFormattedDateTime(formatTeamDateTime(row.joined_at)).time }}
                </span>
              </div>
              <span v-else class="text-xs text-dimmed">—</span>
            </template>

            <template #cell-actions="{ row }">
              <UButton
                v-if="row.role !== 'owner' && !teamDetail.team.deleted_at"
                size="xs"
                color="error"
                variant="ghost"
                icon="i-kubai-user-minus"
                @click="openRemoveMemberDialog(row)"
              >
                {{ t('admin.teams.detail.removeMember') }}
              </UButton>
            </template>

            <template #empty>
              <EmptyState
                icon="i-kubai-users"
                :title="t('admin.teams.detail.noMembers')"
              />
            </template>
          </DataTable>
        </div>

        <!-- Usage Tab -->
        <div v-else-if="detailTab === 'usage'" class="space-y-4">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-end">
            <UFormField :label="t('admin.teams.detail.startDate')" class="flex-1">
              <UInput v-model="usageFilters.startDate" type="date" class="w-full" />
            </UFormField>
            <UFormField :label="t('admin.teams.detail.endDate')" class="flex-1">
              <UInput v-model="usageFilters.endDate" type="date" class="w-full" />
            </UFormField>
            <UButton
              color="primary"
              variant="soft"
              icon="i-kubai-filter"
              :loading="usageLoading"
              @click="applyUsageFilter"
            >
              {{ t('admin.teams.detail.applyUsageFilter') }}
            </UButton>
          </div>

          <div
            v-if="usageSummary"
            class="grid grid-cols-2 gap-3 sm:grid-cols-4"
          >
            <div class="rounded-xl border border-[var(--console-border)] bg-[var(--console-surface)] p-3">
              <div class="text-xs text-[var(--console-muted)]">
                {{ t('admin.teams.detail.totalRequests') }}
              </div>
              <div class="mt-1 font-mono text-base font-semibold text-[var(--console-ink)]">
                {{ usageSummary.requests.toLocaleString() }}
              </div>
            </div>
            <div class="rounded-xl border border-[var(--console-border)] bg-[var(--console-surface)] p-3">
              <div class="text-xs text-[var(--console-muted)]">
                {{ t('admin.teams.detail.totalTokens') }}
              </div>
              <div class="mt-1 font-mono text-base font-semibold text-[var(--console-ink)]">
                {{ (usageSummary.input_tokens + usageSummary.output_tokens + usageSummary.cache_tokens).toLocaleString() }}
              </div>
            </div>
            <div class="rounded-xl border border-[var(--console-border)] bg-[var(--console-surface)] p-3">
              <div class="text-xs text-[var(--console-muted)]">
                {{ t('admin.teams.detail.standardCost') }}
              </div>
              <div class="mt-1 font-mono text-base font-semibold text-[var(--console-ink)]">
                {{ formatTeamUsd(usageSummary.total_cost, 4) }}
              </div>
            </div>
            <div class="rounded-xl border border-[var(--console-border)] bg-[var(--console-surface)] p-3">
              <div class="text-xs text-[var(--console-muted)]">
                {{ t('admin.teams.detail.actualCost') }}
              </div>
              <div class="mt-1 font-mono text-base font-semibold text-primary-600 dark:text-primary-400">
                {{ formatTeamUsd(usageSummary.actual_cost, 4) }}
              </div>
            </div>
          </div>

          <DataTable
            :columns="usageColumns"
            :data="usageLogs"
            :loading="usageLoading"
            :sticky-actions-column="false"
          >
            <template #cell-created_at="{ row }">
              <div
                v-if="row.created_at"
                class="flex flex-col leading-tight tabular-nums"
                :title="formatTeamDateTime(row.created_at)"
              >
                <span class="whitespace-nowrap text-xs text-default">
                  {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).date }}
                </span>
                <span
                  v-if="splitFormattedDateTime(formatTeamDateTime(row.created_at)).time"
                  class="whitespace-nowrap text-[11px] text-dimmed"
                >
                  {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).time }}
                </span>
              </div>
              <span v-else class="text-xs text-dimmed">—</span>
            </template>

            <template #cell-user="{ row }">
              <span class="text-xs font-medium text-[var(--console-ink)] wrap-anywhere">
                {{ row.user?.username || row.user?.email || `#${row.user_id}` }}
              </span>
            </template>

            <template #cell-model="{ row }">
              <UBadge color="neutral" variant="soft" size="xs">
                {{ row.model }}
              </UBadge>
            </template>

            <template #cell-tokens="{ row }">
              <span class="font-mono text-xs text-[var(--console-ink)]">
                {{ (row.input_tokens + row.output_tokens).toLocaleString() }}
              </span>
            </template>

            <template #cell-cost="{ row }">
              <span class="font-mono text-xs font-medium text-[var(--console-ink)]">
                {{ formatTeamUsd(row.actual_cost, 4) }}
              </span>
            </template>

            <template #empty>
              <EmptyState
                icon="i-kubai-activity"
                :title="t('admin.teams.detail.noUsage')"
              />
            </template>
          </DataTable>

          <Pagination
            v-if="usageTotal > 0"
            :total="usageTotal"
            :page="usagePage"
            :page-size="usagePageSize"
            @update:page="handleUsagePageChange"
            @update:page-size="handleUsagePageSizeChange"
          />
        </div>

        <!-- Ledger Tab -->
        <div v-else-if="detailTab === 'ledger'" class="space-y-4">
          <DataTable
            :columns="ledgerColumns"
            :data="ledgerItems"
            :loading="ledgerLoading"
            :sticky-actions-column="false"
          >
            <template #cell-created_at="{ row }">
              <div
                v-if="row.created_at"
                class="flex flex-col leading-tight tabular-nums"
                :title="formatTeamDateTime(row.created_at)"
              >
                <span class="whitespace-nowrap text-xs text-default">
                  {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).date }}
                </span>
                <span
                  v-if="splitFormattedDateTime(formatTeamDateTime(row.created_at)).time"
                  class="whitespace-nowrap text-[11px] text-dimmed"
                >
                  {{ splitFormattedDateTime(formatTeamDateTime(row.created_at)).time }}
                </span>
              </div>
              <span v-else class="text-xs text-dimmed">—</span>
            </template>

            <template #cell-action="{ row }">
              <UBadge :color="teamLedgerActionColor(row.action)" variant="soft" size="sm">
                {{ t(`admin.teams.ledgerActions.${row.action}`, row.action) }}
              </UBadge>
            </template>

            <template #cell-actor="{ row }">
              <span class="text-xs text-[var(--console-ink)] wrap-anywhere">
                {{ row.actor_username || row.actor_email || `#${row.actor_user_id}` }}
              </span>
            </template>

            <template #cell-amount="{ row }">
              <span
                class="font-mono text-xs font-semibold"
                :class="row.amount >= 0 ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'"
              >
                {{ row.amount >= 0 ? `+${formatTeamUsd(row.amount)}` : formatTeamUsd(row.amount) }}
              </span>
            </template>

            <template #cell-team_balance_after="{ row }">
              <span class="font-mono text-xs text-[var(--console-ink)]">
                {{ formatTeamUsd(row.team_balance_after) }}
              </span>
            </template>

            <template #cell-note="{ row }">
              <div class="space-y-0.5 text-xs">
                <div class="text-[var(--console-ink)] wrap-anywhere">
                  {{ row.note || '—' }}
                </div>
                <div v-if="row.ref_id" class="font-mono text-[11px] text-[var(--console-muted)] wrap-anywhere">
                  {{ row.ref_id }}
                </div>
              </div>
            </template>

            <template #empty>
              <EmptyState
                icon="i-kubai-receipt"
                :title="t('admin.teams.detail.noLedger')"
              />
            </template>
          </DataTable>

          <Pagination
            v-if="ledgerTotal > 0"
            :total="ledgerTotal"
            :page="ledgerPage"
            :page-size="ledgerPageSize"
            @update:page="handleLedgerPageChange"
            @update:page-size="handleLedgerPageSizeChange"
          />
        </div>

        <!-- Settings Tab -->
        <div v-else-if="detailTab === 'settings'" class="space-y-4">
          <UAlert
            v-if="teamDetail.team.deleted_at"
            color="warning"
            variant="soft"
            icon="i-kubai-info"
            :title="t('admin.teams.detail.deletedReadOnly')"
          />

          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <UFormField :label="t('admin.teams.fields.name')" required>
              <UInput
                v-model="settingsForm.name"
                :disabled="Boolean(teamDetail.team.deleted_at)"
                class="w-full"
              />
            </UFormField>

            <UFormField :label="t('admin.teams.fields.status')">
              <Select
                v-model="settingsForm.status"
                :options="teamStatusEditOptions"
                :disabled="Boolean(teamDetail.team.deleted_at)"
              />
            </UFormField>

            <UFormField :label="t('admin.teams.fields.maxMembers')">
              <UInput
                v-model.number="settingsForm.maxMembers"
                type="number"
                min="1"
                :disabled="Boolean(teamDetail.team.deleted_at)"
                class="w-full"
              />
            </UFormField>

            <UFormField :label="t('admin.teams.fields.maxApiKeys')">
              <UInput
                v-model.number="settingsForm.maxApiKeys"
                type="number"
                min="1"
                :disabled="Boolean(teamDetail.team.deleted_at)"
                class="w-full"
              />
            </UFormField>

            <UFormField :label="t('admin.teams.fields.dailyLimitUsd')">
              <UInput
                v-model.number="settingsForm.dailyLimitUsd"
                type="number"
                min="0"
                step="0.01"
                :placeholder="t('admin.teams.unlimited')"
                :disabled="Boolean(teamDetail.team.deleted_at)"
                class="w-full"
              />
            </UFormField>

            <UFormField :label="t('admin.teams.fields.monthlyLimitUsd')">
              <UInput
                v-model.number="settingsForm.monthlyLimitUsd"
                type="number"
                min="0"
                step="0.01"
                :placeholder="t('admin.teams.unlimited')"
                :disabled="Boolean(teamDetail.team.deleted_at)"
                class="w-full"
              />
            </UFormField>
          </div>

          <UFormField :label="t('admin.teams.fields.description')">
            <UTextarea
              v-model="settingsForm.description"
              :rows="3"
              :disabled="Boolean(teamDetail.team.deleted_at)"
              class="w-full"
            />
          </UFormField>

          <div class="flex items-center justify-between rounded-xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] px-3.5 py-2.5">
            <span class="text-sm font-medium text-[var(--console-ink)]">
              {{ t('admin.teams.fields.allowMemberKeyCreation') }}
            </span>
            <USwitch
              v-model="settingsForm.allowMemberKeyCreation"
              :disabled="Boolean(teamDetail.team.deleted_at)"
            />
          </div>

          <div class="flex justify-end">
            <UButton
              color="primary"
              variant="solid"
              :loading="settingsSaving"
              :disabled="Boolean(teamDetail.team.deleted_at)"
              @click="saveTeamSettings"
            >
              {{ t('admin.teams.detail.saveSettings') }}
            </UButton>
          </div>
        </div>
      </div>

      <template #footer>
        <div class="flex justify-end">
          <UButton color="neutral" variant="outline" @click="closeDetailDialog">
            {{ t('admin.teams.actions.close') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Balance Adjust Dialog -->
    <BaseDialog
      :show="showBalanceDialog"
      :title="t('admin.teams.balanceDialog.title')"
      :description="balanceTarget ? `${balanceTarget.name} (#${balanceTarget.id})` : ''"
      width="normal"
      @close="closeBalanceDialog"
    >
      <div v-if="balanceTarget" class="space-y-4">
        <div class="rounded-xl border border-[var(--console-border)] bg-[var(--console-surface-alt)] p-3 text-sm">
          <div class="flex items-center justify-between">
            <span class="text-[var(--console-muted)]">
              {{ t('admin.teams.balanceDialog.currentBalance') }}
            </span>
            <span class="font-mono font-semibold text-[var(--console-ink)]">
              {{ formatTeamUsd(balanceTarget.balance) }}
            </span>
          </div>
          <div class="mt-1 flex items-center justify-between text-xs">
            <span class="text-[var(--console-muted)]">
              {{ t('admin.teams.balanceDialog.frozenBalance') }}
            </span>
            <span class="font-mono text-[var(--console-muted)]">
              {{ formatTeamUsd(balanceTarget.frozen_balance) }}
            </span>
          </div>
        </div>

        <HintFormField
          :label="t('admin.teams.balanceDialog.amountLabel')"
          :hint="t('admin.teams.balanceDialog.amountHint')"
          required
        >
          <UInput
            v-model.number="balanceForm.amount"
            type="number"
            step="0.01"
            :placeholder="t('admin.teams.balanceDialog.amountPlaceholder')"
            class="w-full"
          />
        </HintFormField>

        <UFormField :label="t('admin.teams.balanceDialog.refIdLabel')">
          <UInput
            v-model="balanceForm.refId"
            :placeholder="t('admin.teams.balanceDialog.refIdPlaceholder')"
            class="w-full"
          />
        </UFormField>

        <UFormField :label="t('admin.teams.balanceDialog.noteLabel')">
          <UTextarea
            v-model="balanceForm.note"
            :rows="2"
            :placeholder="t('admin.teams.balanceDialog.notePlaceholder')"
            class="w-full"
          />
        </UFormField>
      </div>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" @click="closeBalanceDialog">
            {{ t('admin.teams.actions.cancel') }}
          </UButton>
          <UButton
            color="primary"
            variant="solid"
            :loading="balanceSubmitting"
            @click="submitBalanceAdjust"
          >
            {{ t('admin.teams.balanceDialog.submit') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Status Toggle Confirm -->
    <ConfirmDialog
      :show="Boolean(statusTarget)"
      :title="statusConfirmTitle"
      :message="statusConfirmMessage"
      :danger="statusTarget?.status === 'active'"
      @confirm="confirmStatusToggle"
      @cancel="statusTarget = null"
    />

    <!-- Dissolve Team Confirm -->
    <ConfirmDialog
      :show="Boolean(dissolveTarget)"
      :title="t('admin.teams.dissolveDialog.title')"
      :message="dissolveConfirmMessage"
      :danger="true"
      @confirm="confirmDissolve"
      @cancel="dissolveTarget = null"
    />

    <!-- Remove Member Confirm -->
    <ConfirmDialog
      :show="Boolean(removeMemberTarget)"
      :title="t('admin.teams.removeMemberDialog.title')"
      :message="removeMemberConfirmMessage"
      :danger="true"
      @confirm="confirmRemoveMember"
      @cancel="removeMemberTarget = null"
    />

    <TotpStepUpDialog :controller="stepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminTeamsAPI } from '@/api/admin/teams'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ConsoleTabs from '@/components/common/ConsoleTabs.vue'
import DataTable from '@/components/common/DataTable.vue'
import type { Column } from '@/components/common/types'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import { useStepUp } from '@/composables/useStepUp'
import { useAppStore } from '@/stores'
import type {
  AdminTeamUsageLog,
  TeamAdminDetail,
  TeamAdminListItem,
  TeamMember,
  TeamStatus,
  TeamUsageSummary,
  TeamWalletLedgerEntry,
  UpdateTeamRequest,
} from '@/types/teams'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import {
  extractTeamErrorMessage,
  formatTeamDateTime,
  formatTeamUsd,
  teamLedgerActionColor,
  teamMemberStatusColor,
  teamRoleColor,
  teamStatusColor,
} from '@/utils/teamFormat'
import { splitFormattedDateTime } from '@/utils/format'

const { t } = useI18n()
const appStore = useAppStore()
const stepUp = useStepUp()

const loading = ref(false)
const loadError = ref('')
const teams = ref<TeamAdminListItem[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)

const filters = reactive<{
  search: string
  status: '' | TeamStatus
  includeDeleted: boolean
}>({
  search: '',
  status: '',
  includeDeleted: false,
})

const statusOptions = computed(() => [
  { value: '', label: t('admin.teams.filters.allStatus'), icon: 'i-kubai-layers' },
  { value: 'active', label: t('admin.teams.status.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.teams.status.disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' },
])

const teamStatusEditOptions = computed(() => [
  { value: 'active', label: t('admin.teams.status.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.teams.status.disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' },
])

const teamColumns = computed<Column[]>(() => [
  { key: 'team', label: t('admin.teams.columns.team') },
  { key: 'owner', label: t('admin.teams.columns.owner') },
  { key: 'members', label: t('admin.teams.columns.members') },
  { key: 'keys', label: t('admin.teams.columns.keys') },
  { key: 'balance', label: t('admin.teams.columns.balance') },
  { key: 'spend', label: t('admin.teams.columns.spend') },
  { key: 'status', label: t('admin.teams.columns.status') },
  { key: 'created_at', label: t('admin.teams.columns.createdAt') },
  { key: 'actions', label: t('admin.teams.columns.actions'), class: 'text-right' },
])

function quotaRatio(used: number | null | undefined, limit: number | null | undefined): number {
  if (!limit || limit <= 0) return 0
  return Math.min(Math.max((used ?? 0) / limit, 0), 1)
}

function quotaBarClass(used: number | null | undefined, limit: number | null | undefined): string {
  if (!limit || limit <= 0) return 'bg-primary'
  const ratio = (used ?? 0) / limit
  if (ratio >= 1) return 'bg-error'
  if (ratio >= 0.8) return 'bg-warning'
  return 'bg-primary'
}

function quotaTextClass(used: number | null | undefined, limit: number | null | undefined): string {
  if (!limit || limit <= 0) return 'text-muted'
  const ratio = (used ?? 0) / limit
  if (ratio >= 1) return 'text-error'
  if (ratio >= 0.8) return 'text-warning'
  return 'text-muted'
}

function formatQuotaTooltip(label: string, used: number | null | undefined, limit: number | null | undefined): string {
  const safeUsed = Number(used ?? 0)
  const safeLimit = Number(limit ?? 0)
  const pct = safeLimit > 0 ? Math.min(999, (safeUsed / safeLimit) * 100).toFixed(1) : '0.0'
  const remaining = Math.max(0, safeLimit - safeUsed)
  return `${label}: $${safeUsed.toFixed(2)} / $${safeLimit.toFixed(2)} (${pct}%, $${remaining.toFixed(2)})`
}

const memberColumns = computed<Column[]>(() => [
  { key: 'member', label: t('admin.teams.detail.columns.member') },
  { key: 'role', label: t('admin.teams.detail.columns.role') },
  { key: 'status', label: t('admin.teams.detail.columns.status') },
  { key: 'quota', label: t('admin.teams.detail.columns.quota') },
  { key: 'joined_at', label: t('admin.teams.detail.columns.joinedAt') },
  { key: 'actions', label: t('admin.teams.columns.actions') },
])

const usageColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('admin.teams.detail.columns.time') },
  { key: 'user', label: t('admin.teams.detail.columns.member') },
  { key: 'model', label: t('admin.teams.detail.columns.model') },
  { key: 'tokens', label: t('admin.teams.detail.columns.tokens') },
  { key: 'cost', label: t('admin.teams.detail.columns.cost') },
])

const ledgerColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('admin.teams.detail.columns.time') },
  { key: 'action', label: t('admin.teams.detail.columns.action') },
  { key: 'actor', label: t('admin.teams.detail.columns.actor') },
  { key: 'amount', label: t('admin.teams.detail.columns.amount') },
  { key: 'team_balance_after', label: t('admin.teams.detail.columns.balanceAfter') },
  { key: 'note', label: t('admin.teams.detail.columns.note') },
])

async function loadTeams() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await adminTeamsAPI.list({
      page: page.value,
      page_size: pageSize.value,
      search: filters.search.trim() || undefined,
      status: filters.status || undefined,
      include_deleted: filters.includeDeleted || undefined,
    })
    teams.value = res.items ?? []
    total.value = res.total ?? 0
  } catch (err) {
    loadError.value = extractTeamErrorMessage(err, t('admin.teams.states.loadFailed'))
  } finally {
    loading.value = false
  }
}

function handleSearch() {
  page.value = 1
  void loadTeams()
}

function handleFilterChange() {
  page.value = 1
  void loadTeams()
}

function handlePageChange(nextPage: number) {
  page.value = nextPage
  void loadTeams()
}

function handlePageSizeChange(nextSize: number) {
  pageSize.value = nextSize
  page.value = 1
  void loadTeams()
}

// ==================== Detail Dialog ====================

const showDetailDialog = ref(false)
const selectedTeamId = ref<number | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
const teamDetail = ref<TeamAdminDetail | null>(null)
const detailTab = ref<'members' | 'usage' | 'ledger' | 'settings'>('members')
let detailRequestSeq = 0
let usageRequestSeq = 0
let ledgerRequestSeq = 0

const usageLoading = ref(false)
const usageSummary = ref<TeamUsageSummary | null>(null)
const usageLogs = ref<AdminTeamUsageLog[]>([])
const usageTotal = ref(0)
const usagePage = ref(1)
const usagePageSize = ref(10)
const usageFilters = reactive({
  startDate: '',
  endDate: '',
})

const ledgerLoading = ref(false)
const ledgerItems = ref<TeamWalletLedgerEntry[]>([])
const ledgerTotal = ref(0)
const ledgerPage = ref(1)
const ledgerPageSize = ref(10)

const settingsSaving = ref(false)
const settingsForm = reactive<{
  name: string
  description: string
  status: TeamStatus
  maxMembers: string | number
  maxApiKeys: string | number
  dailyLimitUsd: string | number
  monthlyLimitUsd: string | number
  allowMemberKeyCreation: boolean
}>({
  name: '',
  description: '',
  status: 'active',
  maxMembers: '20',
  maxApiKeys: '50',
  dailyLimitUsd: '',
  monthlyLimitUsd: '',
  allowMemberKeyCreation: true,
})

const detailTitle = computed(() =>
  teamDetail.value
    ? `${teamDetail.value.team.name} (#${teamDetail.value.team.id})`
    : t('admin.teams.detail.title')
)

const detailSubtitle = computed(() =>
  teamDetail.value?.team.description || t('admin.teams.detail.description')
)

const detailTabItems = computed(() => [
  {
    key: 'members',
    label: t('admin.teams.detail.tabs.members'),
    count: teamDetail.value?.member_count,
  },
  { key: 'usage', label: t('admin.teams.detail.tabs.usage') },
  { key: 'ledger', label: t('admin.teams.detail.tabs.ledger') },
  { key: 'settings', label: t('admin.teams.detail.tabs.settings') },
])

function syncSettingsForm(detail: TeamAdminDetail) {
  settingsForm.name = detail.team.name
  settingsForm.description = detail.team.description ?? ''
  settingsForm.status = detail.team.status
  settingsForm.maxMembers = String(detail.team.max_members)
  settingsForm.maxApiKeys = String(detail.team.max_api_keys)
  settingsForm.dailyLimitUsd =
    detail.team.daily_limit_usd != null ? String(detail.team.daily_limit_usd) : ''
  settingsForm.monthlyLimitUsd =
    detail.team.monthly_limit_usd != null ? String(detail.team.monthly_limit_usd) : ''
  settingsForm.allowMemberKeyCreation = detail.team.allow_member_key_creation
}

async function fetchTeamDetail(teamId: number) {
  if (teamId !== selectedTeamId.value) return
  const reqSeq = ++detailRequestSeq
  detailLoading.value = true
  detailError.value = ''
  try {
    const detail = await adminTeamsAPI.getById(teamId)
    if (reqSeq !== detailRequestSeq || selectedTeamId.value !== teamId) return
    teamDetail.value = detail
    syncSettingsForm(detail)
  } catch (err) {
    if (reqSeq !== detailRequestSeq || selectedTeamId.value !== teamId) return
    detailError.value = extractTeamErrorMessage(err, t('admin.teams.detail.loadFailed'))
  } finally {
    if (reqSeq === detailRequestSeq && selectedTeamId.value === teamId) {
      detailLoading.value = false
    }
  }
}

async function fetchTeamUsage(teamId: number) {
  const reqSeq = ++usageRequestSeq
  usageLoading.value = true
  try {
    const [summaryRes, logsRes] = await Promise.all([
      adminTeamsAPI.getUsageSummary(teamId, {
        start_date: usageFilters.startDate || undefined,
        end_date: usageFilters.endDate || undefined,
      }),
      adminTeamsAPI.listUsage(teamId, {
        page: usagePage.value,
        page_size: usagePageSize.value,
        start_date: usageFilters.startDate || undefined,
        end_date: usageFilters.endDate || undefined,
      }),
    ])
    if (reqSeq !== usageRequestSeq || selectedTeamId.value !== teamId) return
    usageSummary.value = summaryRes
    usageLogs.value = logsRes.items ?? []
    usageTotal.value = logsRes.total ?? 0
  } catch (err) {
    if (reqSeq !== usageRequestSeq || selectedTeamId.value !== teamId) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.detail.usageLoadFailed')))
  } finally {
    if (reqSeq === usageRequestSeq && selectedTeamId.value === teamId) {
      usageLoading.value = false
    }
  }
}

async function fetchTeamLedger(teamId: number) {
  const reqSeq = ++ledgerRequestSeq
  ledgerLoading.value = true
  try {
    const res = await adminTeamsAPI.listLedger(teamId, {
      page: ledgerPage.value,
      page_size: ledgerPageSize.value,
    })
    if (reqSeq !== ledgerRequestSeq || selectedTeamId.value !== teamId) return
    ledgerItems.value = res.items ?? []
    ledgerTotal.value = res.total ?? 0
  } catch (err) {
    if (reqSeq !== ledgerRequestSeq || selectedTeamId.value !== teamId) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.detail.ledgerLoadFailed')))
  } finally {
    if (reqSeq === ledgerRequestSeq && selectedTeamId.value === teamId) {
      ledgerLoading.value = false
    }
  }
}

function openDetailDialog(row: TeamAdminListItem) {
  detailRequestSeq += 1
  usageRequestSeq += 1
  ledgerRequestSeq += 1
  selectedTeamId.value = row.id
  detailLoading.value = false
  usageLoading.value = false
  ledgerLoading.value = false
  detailError.value = ''
  teamDetail.value = null
  detailTab.value = 'members'
  usagePage.value = 1
  ledgerPage.value = 1
  usageFilters.startDate = ''
  usageFilters.endDate = ''
  usageSummary.value = null
  usageLogs.value = []
  usageTotal.value = 0
  ledgerItems.value = []
  ledgerTotal.value = 0
  showDetailDialog.value = true
  void fetchTeamDetail(row.id)
}

function closeDetailDialog() {
  detailRequestSeq += 1
  usageRequestSeq += 1
  ledgerRequestSeq += 1
  showDetailDialog.value = false
  selectedTeamId.value = null
  teamDetail.value = null
  detailLoading.value = false
  usageLoading.value = false
  ledgerLoading.value = false
}

function handleDetailTabChange(tab: string) {
  if (tab === 'members' || tab === 'usage' || tab === 'ledger' || tab === 'settings') {
    detailTab.value = tab
    if (!selectedTeamId.value) return
    if (tab === 'usage' && !usageSummary.value) {
      void fetchTeamUsage(selectedTeamId.value)
    } else if (tab === 'ledger' && ledgerItems.value.length === 0) {
      void fetchTeamLedger(selectedTeamId.value)
    }
  }
}

function applyUsageFilter() {
  if (!selectedTeamId.value) return
  usagePage.value = 1
  void fetchTeamUsage(selectedTeamId.value)
}

function handleUsagePageChange(nextPage: number) {
  usagePage.value = nextPage
  if (selectedTeamId.value) void fetchTeamUsage(selectedTeamId.value)
}

function handleUsagePageSizeChange(nextSize: number) {
  usagePageSize.value = nextSize
  usagePage.value = 1
  if (selectedTeamId.value) void fetchTeamUsage(selectedTeamId.value)
}

function handleLedgerPageChange(nextPage: number) {
  ledgerPage.value = nextPage
  if (selectedTeamId.value) void fetchTeamLedger(selectedTeamId.value)
}

function handleLedgerPageSizeChange(nextSize: number) {
  ledgerPageSize.value = nextSize
  ledgerPage.value = 1
  if (selectedTeamId.value) void fetchTeamLedger(selectedTeamId.value)
}

async function saveTeamSettings() {
  if (!teamDetail.value) return
  const teamId = teamDetail.value.team.id
  const name = settingsForm.name.trim()
  if (!name) {
    appStore.showError(t('admin.teams.validation.nameRequired'))
    return
  }

  const payload: UpdateTeamRequest = {
    name,
    description: settingsForm.description.trim(),
    status: settingsForm.status,
    allow_member_key_creation: settingsForm.allowMemberKeyCreation,
  }

  const maxMembers = Number(settingsForm.maxMembers)
  if (Number.isFinite(maxMembers) && maxMembers >= 1) {
    payload.max_members = Math.trunc(maxMembers)
  }
  const maxApiKeys = Number(settingsForm.maxApiKeys)
  if (Number.isFinite(maxApiKeys) && maxApiKeys >= 1) {
    payload.max_api_keys = Math.trunc(maxApiKeys)
  }

  const dailyStr = String(settingsForm.dailyLimitUsd ?? '').trim()
  if (dailyStr === '') {
    payload.clear_daily_limit = true
  } else {
    const daily = Number(dailyStr)
    if (Number.isFinite(daily) && daily >= 0) {
      payload.daily_limit_usd = daily
    }
  }

  const monthlyStr = String(settingsForm.monthlyLimitUsd ?? '').trim()
  if (monthlyStr === '') {
    payload.clear_monthly_limit = true
  } else {
    const monthly = Number(monthlyStr)
    if (Number.isFinite(monthly) && monthly >= 0) {
      payload.monthly_limit_usd = monthly
    }
  }

  settingsSaving.value = true
  try {
    await stepUp.run(() => adminTeamsAPI.update(teamId, payload))
    appStore.showSuccess(t('admin.teams.messages.settingsSaved'))
    await Promise.all([fetchTeamDetail(teamId), loadTeams()])
  } catch (err) {
    if (isStepUpCancelled(err)) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.messages.settingsFailed')))
  } finally {
    settingsSaving.value = false
  }
}

// ==================== Remove Member ====================

const removeMemberTarget = ref<TeamMember | null>(null)
const removeMemberConfirmMessage = computed(() =>
  removeMemberTarget.value
    ? t('admin.teams.removeMemberDialog.message', {
        name: removeMemberTarget.value.username || `#${removeMemberTarget.value.user_id}`,
      })
    : ''
)

function openRemoveMemberDialog(member: TeamMember) {
  removeMemberTarget.value = member
}

async function confirmRemoveMember() {
  const member = removeMemberTarget.value
  const teamId = selectedTeamId.value
  if (!member || !teamId) return
  removeMemberTarget.value = null
  try {
    await stepUp.run(() => adminTeamsAPI.removeMember(teamId, member.user_id))
    appStore.showSuccess(t('admin.teams.messages.memberRemoved'))
    await Promise.all([fetchTeamDetail(teamId), loadTeams()])
  } catch (err) {
    if (isStepUpCancelled(err)) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.messages.memberRemoveFailed')))
  }
}

// ==================== Balance Adjust ====================

const showBalanceDialog = ref(false)
const balanceSubmitting = ref(false)
const balanceTarget = ref<TeamAdminListItem | null>(null)
const balanceAutoRefId = ref('')
const balanceForm = reactive<{
  amount: string | number
  refId: string
  note: string
}>({
  amount: '',
  refId: '',
  note: '',
})

function createBalanceRefId(teamId: number): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `adm-adj-${teamId}-${crypto.randomUUID()}`
  }
  return `adm-adj-${teamId}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function openBalanceDialog(row: TeamAdminListItem) {
  balanceTarget.value = row
  balanceForm.amount = ''
  balanceForm.refId = ''
  balanceForm.note = ''
  balanceAutoRefId.value = createBalanceRefId(row.id)
  showBalanceDialog.value = true
}

function closeBalanceDialog() {
  showBalanceDialog.value = false
  balanceTarget.value = null
  balanceAutoRefId.value = ''
}

async function submitBalanceAdjust() {
  const target = balanceTarget.value
  if (!target) return
  const amount = Number(balanceForm.amount)
  if (!Number.isFinite(amount) || amount === 0) {
    appStore.showError(t('admin.teams.validation.amountNonZero'))
    return
  }

  if (!balanceAutoRefId.value) {
    balanceAutoRefId.value = createBalanceRefId(target.id)
  }
  const refId = balanceForm.refId.trim() || balanceAutoRefId.value

  balanceSubmitting.value = true
  try {
    await stepUp.run(() =>
      adminTeamsAPI.adjustBalance(target.id, {
        amount,
        ref_id: refId,
        note: balanceForm.note.trim() || undefined,
      })
    )
    appStore.showSuccess(t('admin.teams.messages.balanceAdjusted'))
    const adjustedTeamId = target.id
    closeBalanceDialog()
    await loadTeams()
    if (showDetailDialog.value && selectedTeamId.value === adjustedTeamId) {
      await Promise.all([
        fetchTeamDetail(adjustedTeamId),
        detailTab.value === 'ledger' ? fetchTeamLedger(adjustedTeamId) : Promise.resolve(),
      ])
    }
  } catch (err) {
    if (isStepUpCancelled(err)) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.messages.balanceFailed')))
  } finally {
    balanceSubmitting.value = false
  }
}

// ==================== Status Toggle ====================

const statusTarget = ref<TeamAdminListItem | null>(null)

const statusConfirmTitle = computed(() =>
  statusTarget.value?.status === 'active'
    ? t('admin.teams.statusDialog.disableTitle')
    : t('admin.teams.statusDialog.enableTitle')
)

const statusConfirmMessage = computed(() => {
  if (!statusTarget.value) return ''
  return statusTarget.value.status === 'active'
    ? t('admin.teams.statusDialog.disableMessage', { name: statusTarget.value.name })
    : t('admin.teams.statusDialog.enableMessage', { name: statusTarget.value.name })
})

function openStatusDialog(row: TeamAdminListItem) {
  statusTarget.value = row
}

async function confirmStatusToggle() {
  const target = statusTarget.value
  if (!target) return
  statusTarget.value = null
  const nextStatus: TeamStatus = target.status === 'active' ? 'disabled' : 'active'
  try {
    await stepUp.run(() => adminTeamsAPI.setStatus(target.id, nextStatus))
    appStore.showSuccess(t('admin.teams.messages.statusUpdated'))
    await loadTeams()
    if (showDetailDialog.value && selectedTeamId.value === target.id) {
      await fetchTeamDetail(target.id)
    }
  } catch (err) {
    if (isStepUpCancelled(err)) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.messages.statusFailed')))
  }
}

// ==================== Dissolve Team ====================

const dissolveTarget = ref<TeamAdminListItem | null>(null)

const dissolveConfirmMessage = computed(() =>
  dissolveTarget.value
    ? t('admin.teams.dissolveDialog.message', {
        name: dissolveTarget.value.name,
        balance: formatTeamUsd(dissolveTarget.value.balance),
      })
    : ''
)

function openDissolveDialog(row: TeamAdminListItem) {
  dissolveTarget.value = row
}

async function confirmDissolve() {
  const target = dissolveTarget.value
  if (!target) return
  dissolveTarget.value = null
  try {
    const res = await stepUp.run(() => adminTeamsAPI.dissolve(target.id))
    appStore.showSuccess(
      t('admin.teams.messages.dissolved', {
        refunded: formatTeamUsd(res.refunded_amount),
      })
    )
    if (showDetailDialog.value && selectedTeamId.value === target.id) {
      closeDetailDialog()
    }
    await loadTeams()
  } catch (err) {
    if (isStepUpCancelled(err)) return
    appStore.showError(extractTeamErrorMessage(err, t('admin.teams.messages.dissolveFailed')))
  }
}

onMounted(() => {
  void loadTeams()
})
</script>

<style scoped>
/* Compact, zero-overflow desktop table density for /admin/teams at 1440px & 1920px. */
@layer components {
  @media (min-width: 768px) {
    .admin-teams-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.5rem !important;
      font-size: 0.75rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.5rem !important;
      padding-block: 0.625rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.75rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.75rem !important;
    }
  }
  @media (min-width: 1536px) {
    .admin-teams-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.75rem !important;
      font-size: 0.8125rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.75rem !important;
      padding-block: 0.75rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 1rem !important;
    }
    .admin-teams-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 1rem !important;
    }
  }
}
</style>

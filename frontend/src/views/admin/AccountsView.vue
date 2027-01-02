<template>
  <AppLayout>
    <TablePageLayout class="accounts-workspace">
      <template #actions>
        <AdminPageHeader :title="t('admin.accounts.title')" :description="t('admin.accounts.description')">
          <template #actions>
            <UButton icon="i-kubai-plus" :label="t('admin.accounts.createAccount')" v-on="createAccountModal.prefetchHandlers" @click="showCreate = true" />
          </template>
        </AdminPageHeader>
      </template>
      <template #filters>
        <AccountTableFilters
          v-model:searchQuery="params.search"
          :filters="params"
          :groups="groups"
          :status-options="accountStatusOptions"
          @update:filters="handleFiltersUpdate"
          @change="debouncedReload"
          @update:searchQuery="debouncedReload"
          @search="handleImmediateSearch"
        >
          <template #actions>
            <AccountBulkActionsBar
              :selected-ids="selIds"
              :total-results="pagination.total"
              :selecting-all="selectingAllResults"
              :all-results-selected="allResultsSelected"
              v-on="bulkActionListeners"
            />
            <AccountTableActions
              :loading="loading && !initialSilentRefresh && !silentReconciling"
              @refresh="handleManualRefresh"
            >
              <template #after>
                <!-- Auto refresh (isolated child so 1s countdown ticks never re-render AccountsView) -->
                <AccountAutoRefreshButton
                  :open="showAutoRefreshDropdown"
                  :enabled="autoRefreshEnabled"
                  :interval-seconds="autoRefreshIntervalSeconds"
                  :intervals="autoRefreshIntervals"
                  :get-countdown="getAutoRefreshCountdown"
                  @update:open="showAutoRefreshDropdown = $event"
                  @update:enabled="setAutoRefreshEnabled"
                  @update:interval="setAutoRefreshInterval"
                />

                <!-- Group by upstream view toggle (#942) -->
                <UButton
                  :color="groupByUpstream ? 'primary' : 'neutral'"
                  :variant="groupByUpstream ? 'soft' : 'outline'"
                  icon="i-kubai-folders"
                  class="max-md:px-2"
                  :title="t('admin.accounts.upstreamGrouping.toggleHint')"
                  :aria-label="t('admin.accounts.upstreamGrouping.toggle')"
                  :aria-pressed="groupByUpstream"
                  data-test="account-upstream-group-toggle"
                  @click="toggleGroupByUpstream"
                >
                  <span class="hidden md:inline">{{ t('admin.accounts.upstreamGrouping.toggle') }}</span>
                </UButton>

                <!-- Column visibility, like the template's "Display" menu -->
                <UDropdownMenu
                  v-model:open="showColumnsDropdown"
                  :items="columnMenuItems"
                  :content="{ align: 'end' }"
                  :ui="{ content: 'w-52' }"
                >
                  <UButton
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-settings"
                    class="max-md:px-2"
                    :title="t('admin.accounts.viewColumns')"
                    :aria-label="t('admin.accounts.viewColumns')"
                    data-test="account-columns-menu"
                  >
                    <span class="hidden md:inline">{{ t('admin.accounts.viewColumns') }}</span>
                  </UButton>
                </UDropdownMenu>

                <!-- More tools -->
                <UDropdownMenu
                  v-model:open="showAccountToolsDropdown"
                  :items="accountToolsMenuItems"
                  :content="{ align: 'end' }"
                  :ui="{ content: 'w-64' }"
                >
                  <UButton
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-more-horizontal"
                    square
                    :title="t('admin.accounts.moreActions')"
                    :aria-label="t('admin.accounts.moreActions')"
                  />
                  <template #export-trailing>
                    <UBadge v-if="selIds.length" color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.selectedCount', { count: selIds.length }) }}
                    </UBadge>
                  </template>
                </UDropdownMenu>
              </template>
            </AccountTableActions>
          </template>
        </AccountTableFilters>
        <UAlert
          v-if="hasPendingListSync"
          color="warning"
          variant="subtle"
          icon="i-kubai-rotate-ccw"
          orientation="horizontal"
          class="mt-2"
          :description="t('admin.accounts.listPendingSyncHint')"
          :actions="[{ label: t('admin.accounts.listPendingSyncAction'), color: 'warning', variant: 'outline', size: 'xs', onClick: syncPendingListChanges }]"
        />
        <GroupUpstreamCacheStrip
          v-if="selectedNumericGroupId > 0"
          class="mt-2.5"
          :data="groupCacheSummary"
          :fallback-group-id="selectedNumericGroupId"
          :fallback-group-name="selectedGroupMeta?.name ?? null"
          :fallback-platform="selectedGroupMeta?.platform ?? null"
          :window-minutes="cacheWindowMinutes"
          :loading="groupCacheLoading"
          :error="groupCacheError"
          @update:window-minutes="handleCacheWindowChange"
          @refresh="() => refreshCacheStats({ force: true })"
          @select-account="handleSelectCacheSummaryAccount"
        />
      </template>
      <template #table>
        <div ref="accountTableRef" class="accounts-table-stage" :class="{ 'accounts-table-stage--grouped': groupByUpstream && !tableLoading && (accounts.length > 0 || Boolean(activeUpstreamHostFilter)) }">
        <DefineAccountTable v-slot="{ rows, embedded }">
        <DataTable
          :ref="embedded ? undefined : bindDataTableRef"
          :columns="cols"
          :data="rows"
          :loading="embedded ? false : tableLoading"
          row-key="id"
          :server-side-sort="true"
          @sort="handleSort"
          default-sort-key="name"
          default-sort-order="asc"
          :sort-storage-key="ACCOUNT_SORT_STORAGE_KEY"
          :estimate-row-height="156"
          :overscan="4"
          :virtualize-threshold="embedded ? 30 : 12"
        >
          <template #header-select>
            <UCheckbox
              :model-value="embedded ? getRowsSelectState(rows) : headerSelectState"
              :aria-label="t('common.selectAll')"
              @click.stop
              @update:model-value="embedded ? toggleSelectRows(rows) : toggleSelectAllVisible($event)"
            />
          </template>
          <template #cell-select="{ row }">
            <UCheckbox
              :model-value="isSelected(row.id)"
              :aria-label="row.name"
              @update:model-value="toggleSel(row.id)"
            />
          </template>
          <template #cell-id="{ value }">
            <span class="whitespace-nowrap font-mono text-xs tabular-nums text-muted"><span class="text-dimmed">#</span>{{ value }}</span>
          </template>
          <template #cell-name="{ row, value }">
            <div class="flex min-w-0 max-w-[168px] flex-col">
              <HelpTooltip
                v-if="getAccountRowMeta(row).homepageUrl"
                :content="getAccountRowMeta(row).homepageUrl"
                width-class="w-max max-w-sm wrap-anywhere"
                class="ml-0! min-w-0 max-w-[168px] self-start"
              >
                <template #trigger>
                  <a
                    :href="getAccountRowMeta(row).homepageUrl"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex min-w-0 max-w-[168px] items-center gap-1 overflow-hidden border-b border-dotted border-accented/60 font-medium text-highlighted transition-colors hover:border-primary/70 hover:text-primary"
                  >
                    <span class="min-w-0 truncate" :title="value">{{ value }}</span>
                  </a>
                </template>
              </HelpTooltip>
              <span v-else class="truncate font-medium text-highlighted" :title="value">{{ value }}</span>
              <span
                v-if="getAccountRowMeta(row).displayEmail || hiddenColumns.has('id')"
                class="max-w-[168px] truncate text-xs text-muted"
                :title="getAccountRowMeta(row).emailTitle"
              >
                <span v-if="hiddenColumns.has('id')" class="font-mono">#{{ row.id }}</span>
                <template v-if="hiddenColumns.has('id') && getAccountRowMeta(row).displayEmail"> · </template>
                {{ getAccountRowMeta(row).displayEmail }}
              </span>
            </div>
          </template>
          <template #cell-notes="{ value }">
            <span v-if="value" :title="value" class="block max-w-[180px] truncate text-sm text-default">{{ value }}</span>
            <span v-else class="text-sm text-dimmed">-</span>
          </template>
          <template #cell-platform_type="{ row }">
            <div class="flex min-w-0 flex-col items-start gap-1">
              <PlatformTypeBadge :platform="row.platform" :type="row.type"
                :auth-mode="getAccountRowMeta(row).openAIAuthMode"
                :plan-type="getAccountRowMeta(row).planType"
                :privacy-mode="row.extra?.privacy_mode || row.parent_privacy_mode"
                :subscription-expires-at="row.credentials?.subscription_expires_at || row.parent_subscription_expires_at" />
              <div
                v-if="getAccountRowMeta(row).hasPlatformSubBadges"
                class="flex flex-wrap items-center gap-1"
              >
                <UpstreamKindBadge v-if="getAccountRowMeta(row).upstreamKind" :kind="getAccountRowMeta(row).upstreamKind!" />
                <UBadge
                  v-if="getAccountRowMeta(row).antigravityTierLabel"
                  :color="getAccountRowMeta(row).antigravityTierColor"
                  variant="subtle"
                  size="sm"
                  class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4"
                >
                  {{ getAccountRowMeta(row).antigravityTierLabel }}
                </UBadge>
                <span
                  v-if="getAccountRowMeta(row).vendorFingerprintBadge"
                  data-testid="account-vendor-fingerprint-badge"
                  class="inline-flex h-[22px] items-center whitespace-nowrap rounded-md bg-elevated px-1.5 py-0.5 font-mono text-[10px] font-medium leading-4 text-toned ring-1 ring-inset ring-default"
                  :title="t('admin.accounts.zeroOutputBilling.vendorFingerprintLabel')"
                >
                  {{ getAccountRowMeta(row).vendorFingerprintBadge }}
                </span>
                <span
                  v-if="getAccountRowMeta(row).zeroOutputPolicyBadge"
                  data-testid="account-zero-output-policy-badge"
                  :class="['inline-flex h-[22px] items-center whitespace-nowrap rounded-md px-1.5 py-0.5 text-[10px] font-medium leading-4 ring-1 ring-inset', getAccountRowMeta(row).zeroOutputPolicyBadge!.className]"
                  :title="t('admin.accounts.zeroOutputBilling.policyLabel')"
                >
                  {{ getAccountRowMeta(row).zeroOutputPolicyBadge!.label }}
                </span>
              </div>
              <div
                v-if="getAccountRowMeta(row).openAICompactMeta"
                :class="['inline-flex items-center gap-1.5 pl-0.5 text-[11px] font-medium leading-4', getAccountRowMeta(row).openAICompactMeta!.className]"
                :title="getAccountRowMeta(row).openAICompactTitle"
              >
                <span :class="['size-1.5 shrink-0 rounded-full', getAccountRowMeta(row).openAICompactMeta!.dotClass]" />
                <span class="whitespace-nowrap">{{ getAccountRowMeta(row).openAICompactMeta!.label }}</span>
              </div>
            </div>
          </template>
          <template #cell-capacity="{ row }">
            <AccountCapacityCell :account="row" />
          </template>
          <template #cell-status="{ row }">
            <AccountStatusIndicator :account="row" @show-temp-unsched="handleShowTempUnsched" />
          </template>
          <template #cell-schedulable="{ row }">
            <div class="inline-flex items-center gap-1 whitespace-nowrap">
              <USwitch
                :model-value="row.schedulable"
                :disabled="togglingSchedulable === row.id"
                size="sm"
                :title="row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')"
                :aria-label="row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')"
                @update:model-value="handleToggleSchedulable(row)"
              />
              <UBadge
                v-if="getAccountRowMeta(row).manualSchedulingOff"
                color="warning"
                variant="subtle"
                size="sm"
                icon="i-kubai-hand"
                class="cursor-help"
                data-testid="schedulable-manual-off"
                :title="t('admin.accounts.schedulableManualOffHint')"
                :aria-label="t('admin.accounts.schedulableManualOffHint')"
              >
                {{ t('admin.accounts.schedulableManualOff') }}
              </UBadge>
              <UBadge
                v-if="getAccountRowMeta(row).rateGuardPauseHint"
                color="error"
                variant="subtle"
                size="sm"
                icon="i-kubai-shield-alert"
                class="cursor-help"
                data-testid="schedulable-rate-guard-pause"
                :title="getAccountRowMeta(row).rateGuardPauseHint!"
                :aria-label="getAccountRowMeta(row).rateGuardPauseHint!"
              >
                {{ t('admin.accounts.schedulableRateGuardPause') }}
              </UBadge>
              <SchedulableTimerControl
                v-if="authStore.isAdmin && !authStore.isAdminObserver"
                :account-id="row.id"
                :refresh-key="timerRefreshKey"
                :schedulable="row.schedulable"
                :schedulable-busy="togglingSchedulable === row.id"
                :batch-mode="true"
                :summary="timerSummariesByAccountId[String(row.id)] ?? null"
                @executed="handleTimerExecuted"
                @schedule-state="setTimerScheduleState(row.id, $event)"
                @summary-updated="handleTimerSummaryUpdated(row.id, $event)"
                @toggle-schedulable="handleToggleSchedulable(row)"
              />
            </div>
          </template>
          <template #cell-today_stats="{ row }">
            <AccountTodayStatsCell
              :stats="todayStatsByAccountId[String(row.id)] ?? null"
              :loading="todayStatsLoading"
              :error="todayStatsError"
            />
          </template>
          <template #cell-groups="{ row }">
            <AccountGroupsCell :groups="getAccountRowMeta(row).groups" :max-display="3" />
          </template>
          <template #header-cache_rate>
            <div class="flex min-w-[116px] items-center gap-1 whitespace-nowrap">
              <span>{{ t('admin.accounts.columns.cacheRate') }}</span>
              <button
                type="button"
                class="inline-flex h-5 cursor-pointer items-center rounded-md bg-elevated px-1.5 font-mono text-[10px] font-medium text-muted ring-1 ring-inset ring-default transition-colors hover:text-highlighted"
                :title="t('admin.accounts.cacheRate.windowSelectorLabel')"
                data-testid="cache-rate-header-window-cycle"
                @click.stop="cycleCacheWindow"
              >
                {{ cacheWindowShortLabel }}
              </button>
              <span @click.stop>
                <HelpTooltip :content="t('admin.accounts.cacheRate.columnHint')" width-class="w-72" />
              </span>
            </div>
          </template>
          <template #cell-cache_rate="{ row }">
            <AccountCacheRateCell
              :stats="cacheStatsByAccountId[String(row.id)] ?? null"
              :window-minutes="cacheWindowMinutes"
              :group-label="selectedGroupLabel"
              :loading="cacheStatsLoading"
              :error="cacheStatsError"
            />
          </template>
          <template #header-usage="{ column }">
            <div class="flex items-center">
              <span>{{ column.label }}</span>
              <HelpTooltip :content="t('admin.accounts.usageWindowsHint')" width-class="w-72" />
            </div>
          </template>
          <template #cell-usage="{ row }">
            <!-- A bounded width lets the window stats and action row wrap cleanly
                 without inflating the table past 1680px viewports. -->
            <div class="w-[184px] max-w-[184px] whitespace-normal">
            <AccountUsageCell
              :account="row"
              :today-stats="todayStatsInUsage ? (todayStatsByAccountId[String(row.id)] ?? null) : null"
              :today-stats-loading="todayStatsInUsage && todayStatsLoading"
              :manual-refresh-token="usageManualRefreshToken"
              :batched-usage="usageBatchByAccountId[String(row.id)] ?? null"
              :batched-usage-error="usageBatchErrorByAccountId[String(row.id)] ?? null"
              :batched-usage-loading="usageBatchLoadingByAccountId[String(row.id)] === true"
              :request-batched-usage="isDesktopViewport ? queueBatchedUsage : null"
              @account-updated="handleAccountUpdated"
              @usage-loaded="handleAccountUsageLoaded(row.id, $event)"
            />
            </div>
          </template>
          <template #cell-proxy="{ row }">
            <div class="flex flex-col gap-1">
              <div v-if="row.proxy" class="flex items-center gap-1.5 text-sm">
                <span class="text-default">{{ row.proxy.name }}</span>
                <span v-if="row.proxy.country_code" class="text-xs text-muted">({{ row.proxy.country_code }})</span>
              </div>
              <span v-else class="text-sm text-dimmed">-</span>
              <div v-if="row.proxy && row.proxy.expires_at" class="flex items-center gap-1.5 text-xs">
                <span class="text-muted">{{ getAccountRowMeta(row).proxyExpiresAtFormatted }}</span>
                <UBadge v-if="getAccountRowMeta(row).proxyExpiryColor && getAccountRowMeta(row).proxyExpiryColor !== 'neutral'" :color="getAccountRowMeta(row).proxyExpiryColor!" variant="subtle" size="sm">
                  {{ getAccountRowMeta(row).proxyExpiryText }}
                </UBadge>
                <span v-else class="text-muted">{{ getAccountRowMeta(row).proxyExpiryText }}</span>
              </div>
              <div v-if="row.proxy_fallback_origin_id" class="flex items-center gap-1">
                <UBadge color="warning" variant="subtle" size="sm" :title="t('admin.accounts.fallbackActiveTip', { origin: row.proxy_fallback_origin_name })">
                  {{ t('admin.accounts.fallbackActive') }}
                </UBadge>
                <UButton color="neutral" variant="outline" size="xs" :label="t('admin.accounts.revertProxy')" @click="onRevertFallback(row)" />
              </div>
            </div>
          </template>
          <template #cell-rate_multiplier="{ row }">
            <span class="inline-flex items-center gap-1.5 whitespace-nowrap font-mono text-xs font-medium tabular-nums text-highlighted">
              <span>{{ getAccountRowMeta(row).rateMultiplierFormatted }}x</span>
              <span
                v-if="row.extra?.upstream_billing_rate_sync_enabled === true"
                class="inline-flex cursor-help items-center justify-center rounded bg-emerald-500/12 p-0.5 text-emerald-600 dark:bg-emerald-500/15 dark:text-emerald-400"
                :aria-label="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                :title="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                data-testid="account-rate-sync-indicator"
              >
                <UIcon name="i-kubai-link" class="size-3" />
              </span>
            </span>
          </template>
          <template #header-upstream_billing_rate="{ column }">
            <div class="flex items-center gap-1">
              <span>{{ column.label }}</span>
              <span @click.stop>
                <HelpTooltip :content="t('admin.accounts.upstreamBilling.trustWarning')" width-class="w-80" />
              </span>
            </div>
          </template>
          <template #cell-upstream_billing_rate="{ row }">
            <UpstreamBillingRateCell
              :account="row"
              :global-probe-enabled="upstreamBillingProbeGloballyEnabled"
              :now="upstreamBillingNow"
              :probing="probingUpstreamBilling.has(row.id)"
              :read-only="authStore.isAdminObserver"
              :can-edit-account="authStore.isAdmin && !authStore.isAdminObserver"
              @probe="handleProbeUpstreamBilling(row)"
              @edit-account="handleEdit(row)"
            />
          </template>
          <template #header-upstream_balance="{ column }">
            <div class="flex items-center gap-1">
              <span>{{ column.label }}</span>
              <span @click.stop>
                <HelpTooltip :content="t('admin.accounts.upstreamBalance.refreshHint')" width-class="w-72" />
              </span>
            </div>
          </template>
          <template #cell-upstream_balance="{ row }">
            <UpstreamBalanceCell
              :account="row"
              :now="upstreamBillingNow"
              :probing="probingUpstreamBilling.has(row.id)"
              :read-only="authStore.isAdminObserver"
              @probe="handleProbeUpstreamBilling(row)"
            />
          </template>
          <template #cell-priority="{ value }">
            <span class="whitespace-nowrap font-mono text-xs font-medium tabular-nums text-default">{{ value }}</span>
          </template>
          <template #header-scheduler_score="{ column }">
            <div class="flex items-center">
              <span>{{ column.label }}</span>
              <HelpTooltip :content="t('admin.accounts.schedulerScore.hint')" width-class="w-80" />
            </div>
          </template>
          <template #cell-scheduler_score="{ row }">
            <div v-if="getAccountRowMeta(row).schedulerScoreRows.length" class="flex min-w-28 flex-col gap-0.5 font-mono text-xs leading-4">
              <div
                v-for="score in getAccountRowMeta(row).schedulerScoreRows"
                :key="score.key"
                class="flex items-center gap-1 whitespace-nowrap text-default"
                :title="score.title"
              >
                <span class="max-w-19 truncate text-muted">{{ score.groupLabel }}</span>
                <span class="text-dimmed">/</span>
                <span>{{ score.baseLabel }}</span>
                <span class="text-dimmed">/</span>
                <span class="text-highlighted">{{ score.stickyLabel }}</span>
              </div>
            </div>
            <span v-else class="text-sm text-dimmed">-</span>
          </template>
          <template #cell-last_used_at="{ value }">
            <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ formatRelativeTime(value) }}</span>
          </template>
          <template #cell-created_at="{ row, value }">
            <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ row ? getAccountRowMeta(row).createdAtFormatted : formatDateTime(value) }}</span>
          </template>
          <template #cell-expires_at="{ row, value }">
            <div class="flex flex-col items-start gap-1">
              <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ row ? getAccountRowMeta(row).expiresAtFormatted : formatExpiresAt(value) }}</span>
              <div v-if="(row ? getAccountRowMeta(row).expired : isExpired(value)) || (row.auto_pause_on_expired && value)" class="flex items-center gap-1">
                <UBadge v-if="row ? getAccountRowMeta(row).expired : isExpired(value)" color="warning" variant="subtle" size="sm" class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4">
                  {{ t('admin.accounts.expired') }}
                </UBadge>
                <UBadge v-if="row.auto_pause_on_expired && value" color="neutral" variant="subtle" size="sm" class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4">
                  {{ t('admin.accounts.autoPauseOnExpired') }}
                </UBadge>
              </div>
            </div>
          </template>
          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
              <AdminRowAction :label="t('admin.accounts.accountDetail.open')" icon="eye" data-test="open-account-detail" @click="openDetail(row)" />
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                v-on="editAccountModal.prefetchHandlers"
                @pointerenter="scheduleAccountDetailPrefetch(row)"
                @focus="prefetchAccountDetail(row)"
                @click="handleEdit(row)"
              />
              <AdminRowAction
                :label="t('common.more')"
                icon="more"
                @pointerenter="handleRowMoreIntent(row)"
                @focus="handleRowMoreFocus(row)"
                @click="openMenu(row, $event)"
              />
            </div>
          </template>
          <template #empty>
            <div
              v-if="!embedded && subsiteSelfOperatedMatch"
              class="mx-auto flex max-w-md flex-col items-center gap-3 rounded-xl border border-default bg-elevated/50 px-5 py-6 text-center"
              data-testid="accounts-subsite-self-operated-hint"
            >
              <div class="inline-flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
                <UIcon name="i-kubai-network" class="size-5" aria-hidden="true" />
              </div>
              <div class="space-y-1">
                <p class="text-sm font-semibold text-highlighted">
                  {{ t('admin.accounts.subsiteSelfOperatedHint.title', {
                    id: subsiteSelfOperatedMatch.id,
                    name: subsiteSelfOperatedMatch.name
                  }) }}
                </p>
                <p class="text-xs leading-relaxed text-muted">
                  {{ t('admin.accounts.subsiteSelfOperatedHint.description', {
                    subsite: subsiteSelfOperatedMatch.subsite_name || `#${subsiteSelfOperatedMatch.subsite_id}`,
                    subsiteId: subsiteSelfOperatedMatch.subsite_id
                  }) }}
                </p>
              </div>
              <UButton
                size="sm"
                color="primary"
                variant="soft"
                icon="i-kubai-arrow-right"
                trailing
                :label="t('admin.accounts.subsiteSelfOperatedHint.action')"
                data-testid="accounts-go-subsite-self-operated"
                @click="() => goToSubsiteSelfOperatedAccount(subsiteSelfOperatedMatch)"
              />
            </div>
            <div v-else class="flex flex-col items-center gap-2">
              <UIcon name="i-kubai-inbox" class="size-8 text-dimmed" />
              <p class="text-sm text-muted">{{ t('empty.noData') }}</p>
            </div>
          </template>
        </DataTable>
        </DefineAccountTable>

        <template v-if="groupByUpstream && !tableLoading && (accounts.length > 0 || Boolean(activeUpstreamHostFilter))">
          <div class="accounts-upstream-groups" data-test="accounts-upstream-groups">
            <div class="accounts-upstream-toolbar" data-test="upstream-group-toolbar">
              <div class="flex min-w-0 flex-1 items-center gap-2 text-xs text-muted">
                <UIcon name="i-kubai-layers" class="size-4 shrink-0 text-primary" />
                <span class="min-w-0 wrap-anywhere">
                  <template v-if="activeUpstreamHostFilter">
                    {{ t('admin.accounts.upstreamGrouping.filteredScopeSummary', { host: activeUpstreamHostFilterLabel, total: pagination.total }) }}
                  </template>
                  <template v-else-if="pagination.total > accounts.length">
                    {{ t('admin.accounts.upstreamGrouping.pageScopeSummary', { groups: upstreamGroups.length, shown: accounts.length, total: pagination.total }) }}
                  </template>
                  <template v-else>
                    {{ t('admin.accounts.upstreamGrouping.allScopeSummary', { groups: upstreamGroups.length, total: accounts.length }) }}
                  </template>
                </span>
              </div>
              <div class="accounts-upstream-toolbar-controls">
                <div class="accounts-upstream-locator">
                  <Select
                    :model-value="activeUpstreamHostFilter || null"
                    :options="upstreamHostLocatorOptions"
                    :searchable="true"
                    :clearable="true"
                    :loading="upstreamHostCatalogLoading"
                    :filter-option="matchesUpstreamHostOptionQuery"
                    :placeholder="t('admin.accounts.upstreamGrouping.locatePlaceholder')"
                    :search-placeholder="t('admin.accounts.upstreamGrouping.locateSearchPlaceholder')"
                    :empty-text="t('admin.accounts.upstreamGrouping.locateEmpty')"
                    :menu-title="t('admin.accounts.upstreamGrouping.locateMenuTitle')"
                    :aria-label="t('admin.accounts.upstreamGrouping.locateAriaLabel')"
                    size="sm"
                    data-test="upstream-group-locator"
                    @update:model-value="handleUpstreamHostLocate"
                  >
                    <template #selected="{ option }">
                      <span v-if="option" class="flex min-w-0 items-center gap-1.5">
                        <UIcon
                          :name="option.isDefault ? 'i-kubai-cloud' : 'i-kubai-globe'"
                          class="size-3.5 shrink-0 text-primary"
                          aria-hidden="true"
                        />
                        <span
                          class="min-w-0 flex-1 truncate text-xs font-medium text-highlighted"
                          :class="{ 'font-mono': !option.isDefault }"
                          :title="String(option.label ?? '')"
                        >
                          {{ option.label }}
                        </span>
                        <span
                          v-if="typeof option.accountCount === 'number' && option.accountCount > 0"
                          class="shrink-0 rounded-md bg-elevated px-1.5 py-px font-mono text-[10px] leading-4 tabular-nums text-muted"
                        >
                          {{ option.accountCount }}
                        </span>
                      </span>
                      <span v-else class="flex min-w-0 items-center gap-1.5 text-dimmed">
                        <UIcon name="i-kubai-search" class="size-3.5 shrink-0" aria-hidden="true" />
                        <span class="min-w-0 truncate text-xs">
                          {{ t('admin.accounts.upstreamGrouping.locatePlaceholder') }}
                        </span>
                      </span>
                    </template>
                    <template #option="{ option, selected }">
                      <div v-if="option" class="flex w-full min-w-0 items-center justify-between gap-2">
                        <div class="flex min-w-0 flex-1 items-center gap-1.5">
                          <UIcon
                            :name="option.isDefault ? 'i-kubai-cloud' : 'i-kubai-globe'"
                            :class="['size-3.5 shrink-0', selected ? 'text-primary' : 'text-muted']"
                            aria-hidden="true"
                          />
                          <span
                            class="min-w-0 truncate text-xs"
                            :class="[
                              !option.isDefault && 'font-mono',
                              selected ? 'font-semibold text-highlighted' : 'text-default'
                            ]"
                            :title="String(option.label ?? '')"
                          >
                            {{ option.label }}
                          </span>
                        </div>
                        <div class="flex shrink-0 items-center gap-1.5">
                          <span class="rounded-md bg-elevated px-1.5 py-0.5 font-mono text-[11px] leading-4 tabular-nums text-muted">
                            {{ t('admin.accounts.upstreamGrouping.accountCount', { count: option.accountCount ?? 0 }) }}
                          </span>
                          <UIcon v-if="selected" name="i-kubai-check" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
                        </div>
                      </div>
                    </template>
                  </Select>
                </div>
                <div class="flex shrink-0 flex-wrap items-center gap-1.5">
                  <UButton
                    v-if="activeUpstreamHostFilter"
                    color="primary"
                    variant="soft"
                    size="xs"
                    icon="i-kubai-x"
                    class="rounded-xl"
                    data-test="upstream-group-clear-filter"
                    :label="t('admin.accounts.upstreamGrouping.clearFilter')"
                    @click="clearUpstreamHostFilter"
                  />
                  <UButton
                    v-if="upstreamGroups.length > 0"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    :icon="allUpstreamGroupsCollapsed ? 'i-kubai-chevrons-down-up' : 'i-kubai-chevrons-up-down'"
                    class="rounded-xl"
                    data-test="upstream-group-collapse-all"
                    :label="allUpstreamGroupsCollapsed ? t('admin.accounts.upstreamGrouping.expandAll') : t('admin.accounts.upstreamGrouping.collapseAll')"
                    @click="toggleCollapseAllUpstreamGroups"
                  />
                </div>
              </div>
            </div>

            <template v-if="upstreamGroups.length > 0">
            <section
              v-for="group in upstreamGroups"
              :key="group.key"
              class="accounts-upstream-group-card"
              data-test="upstream-group-card"
              :data-upstream-key="group.key"
            >
              <header
                class="accounts-upstream-group-header"
                :class="{ 'border-b border-default': !collapsedUpstreamGroups.has(group.key) }"
              >
                <div class="flex min-w-[200px] flex-1 items-center gap-2">
                  <UCheckbox
                    :model-value="getRowsSelectState(group.accounts)"
                    :aria-label="t('admin.accounts.upstreamGrouping.selectGroup')"
                    data-test="upstream-group-select"
                    class="shrink-0"
                    @click.stop
                    @update:model-value="toggleSelectRows(group.accounts)"
                  />
                  <button
                    type="button"
                    class="group flex min-w-0 items-center gap-2 rounded-md py-0.5 text-left transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
                    :aria-expanded="!collapsedUpstreamGroups.has(group.key)"
                    data-test="upstream-group-header-toggle"
                    @click="toggleUpstreamGroupCollapse(group.key)"
                  >
                    <UIcon
                      name="i-kubai-chevron-right"
                      class="size-4 shrink-0 text-muted transition-transform duration-150"
                      :class="{ 'rotate-90': !collapsedUpstreamGroups.has(group.key) }"
                    />
                    <UIcon
                      :name="group.isDefault ? 'i-kubai-cloud' : 'i-kubai-globe'"
                      class="size-4 shrink-0 text-muted transition-colors group-hover:text-primary"
                    />
                    <span
                      class="min-w-0 truncate text-sm font-semibold text-highlighted"
                      :class="{ 'font-mono': !group.isDefault }"
                      :title="group.isDefault ? t('admin.accounts.upstreamGrouping.defaultHost') : group.host"
                    >
                      {{ group.isDefault ? t('admin.accounts.upstreamGrouping.defaultHost') : group.host }}
                    </span>
                  </button>
                  <UpstreamKindBadge v-if="group.upstreamKind" :kind="group.upstreamKind" class="shrink-0" />
                  <a
                    v-if="group.origin"
                    :href="group.origin"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted transition-colors hover:bg-accented/50 hover:text-primary"
                    :title="t('admin.accounts.upstreamGrouping.openUpstream')"
                    :aria-label="`${t('admin.accounts.upstreamGrouping.openUpstream')}: ${group.host}`"
                    @click.stop
                  >
                    <UIcon name="i-kubai-external-link" class="size-3.5" />
                  </a>
                </div>

                <div class="flex shrink-0 flex-wrap items-center gap-1.5">
                  <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">
                    {{ t('admin.accounts.upstreamGrouping.accountCount', { count: group.accounts.length }) }}
                  </UBadge>
                  <UBadge v-if="group.activeCount > 0" color="success" variant="subtle" size="sm" class="tabular-nums">
                    {{ t('admin.accounts.upstreamGrouping.healthyCount', { count: group.activeCount }) }}
                  </UBadge>
                  <UBadge v-if="group.issueCount > 0" color="error" variant="subtle" size="sm" class="tabular-nums">
                    {{ t('admin.accounts.upstreamGrouping.issueCount', { count: group.issueCount }) }}
                  </UBadge>
                  <UDropdownMenu
                    v-if="authStore.isAdmin && !authStore.isAdminObserver && group.accounts.length > 0"
                    :items="getUpstreamGroupActionItems(group)"
                    :content="{ align: 'end' }"
                    :ui="{ content: 'w-44' }"
                    data-test="upstream-group-batch-dropdown"
                  >
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="outline"
                      icon="i-kubai-sliders"
                      trailing-icon="i-kubai-chevron-down"
                      class="rounded-xl"
                      data-test="upstream-group-batch-trigger"
                      :label="t('admin.accounts.upstreamGrouping.groupActions')"
                      @click.stop
                    />
                  </UDropdownMenu>
                  <UButton
                    size="xs"
                    :color="activeUpstreamHostFilter === group.key ? 'primary' : 'neutral'"
                    :variant="activeUpstreamHostFilter === group.key ? 'soft' : 'outline'"
                    :icon="activeUpstreamHostFilter === group.key ? 'i-kubai-list-x' : 'i-kubai-filter'"
                    class="rounded-xl"
                    data-test="upstream-group-filter"
                    :label="activeUpstreamHostFilter === group.key ? t('admin.accounts.upstreamGrouping.clearFilter') : t('admin.accounts.upstreamGrouping.onlyThisUpstream')"
                    @click.stop="toggleUpstreamHostFilter(group.key)"
                  />
                </div>
              </header>

              <div
                v-if="!collapsedUpstreamGroups.has(group.key)"
                class="accounts-upstream-group-body"
                :class="{ 'accounts-upstream-group-body--virtualized': group.accounts.length > 30 }"
              >
                <ReuseAccountTable :rows="group.accounts" :embedded="true" />
              </div>
            </section>
            </template>
            <ReuseAccountTable v-else :rows="accounts" :embedded="false" />
          </div>
        </template>
        <ReuseAccountTable v-else :rows="accounts" :embedded="false" />
        </div>
      </template>
      <template #pagination>
        <div v-if="pagination.total > 0" class="accounts-footer">
          <AccountBulkActionsBar
            placement="footer"
            :selected-ids="selIds"
            :total-results="pagination.total"
            :selecting-all="selectingAllResults"
            :all-results-selected="allResultsSelected"
            v-on="bulkActionListeners"
          />
          <Pagination :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size" @update:page="handlePageChange" @update:pageSize="handlePageSizeChange" />
        </div>
      </template>
    </TablePageLayout>
      <CreateAccountModal v-if="showCreate" :show="showCreate" :proxies="proxies" :groups="groups" @close="showCreate = false" @created="reload" />
      <EditAccountModal
        v-if="showEdit"
        :show="showEdit"
        :account="edAcc"
        :proxies="proxies"
        :groups="groups"
        :loading="edAccLoading"
        @close="closeEditModal"
        @updated="handleAccountUpdated"
      />
      <ReAuthAccountModal v-if="showReAuth" :show="showReAuth" :account="reAuthAcc" @close="closeReAuthModal" @reauthorized="handleAccountUpdated" />
      <AccountTestModal v-if="showTest" :show="showTest" :account="testingAcc" :groups="groups" @close="closeTestModal" />
      <AccountBatchTestModal v-if="showBatchTest" :show="showBatchTest" :accounts="batchTestAccounts" @close="closeBatchTestModal" />
      <AccountStatsModal v-if="showStats" :show="showStats" :account="statsAcc" @close="closeStatsModal" />
      <ScheduledTestsPanel v-if="showSchedulePanel" :show="showSchedulePanel" :account-id="scheduleAcc?.id ?? null" :model-options="scheduleModelOptions" :group-options="scheduleGroupOptions" @close="closeSchedulePanel" />
    <CustomUsageConfigModal
      v-if="customUsageAccount !== null"
      :show="customUsageAccount !== null"
      :account="customUsageAccount"
      @close="customUsageAccount = null"
      @saved="handleCustomUsageSaved"
    />
    <AccountDetailSlideover
      :open="detailAccount !== null"
      :account="detailAccount"
      :groups="detailAccount ? accountGroupsForRow(detailAccount) : []"
      :today-stats="detailAccount ? (todayStatsByAccountId[String(detailAccount.id)] ?? null) : null"
      :cache-stats="detailAccount ? (cacheStatsByAccountId[String(detailAccount.id)] ?? null) : null"
      :cache-window-minutes="cacheWindowMinutes"
      :cache-group-label="selectedGroupLabel"
      :show-timer="authStore.isAdmin && !authStore.isAdminObserver"
      :timer-refresh-key="timerRefreshKey"
      :timer-summary="detailAccount ? (timerSummariesByAccountId[String(detailAccount.id)] ?? null) : null"
      :usage-refresh-key="usageManualRefreshToken"
      :global-probe-enabled="upstreamBillingProbeGloballyEnabled"
      :probing-upstream-billing="detailAccount ? probingUpstreamBilling.has(detailAccount.id) : false"
      :read-only="authStore.isAdminObserver"
      :now="upstreamBillingNow"
      @close="detailAccountId = null"
      @edit="handleEdit"
      @test="handleTest"
      @stats="handleViewStats"
      @schedule="handleSchedule"
      @timer-executed="handleTimerExecuted"
      @timer-summary-updated="handleTimerSummaryUpdated"
      @show-temp-unsched="handleShowTempUnsched"
      @account-updated="handleAccountUpdated"
      @probe-upstream-billing="handleProbeUpstreamBilling"
    />
    <AccountActionMenu @custom-usage="customUsageAccount = $event" :show="menu.show" :account="menu.acc" :anchor-rect="menu.anchorRect" @close="menu.show = false" @test="handleTest" @stats="handleViewStats" @schedule="handleSchedule" @duplicate="handleDuplicateAccount" @reauth="handleReAuth" @refresh-token="handleRefresh" @recover-state="handleRecoverState" @reset-quota="handleResetQuota" @set-privacy="handleSetPrivacy" @create-spark-shadow="handleCreateSparkShadow" @delete="handleDelete" />
      <SyncFromCrsModal v-if="showSync" :show="showSync" @close="showSync = false" @synced="reload" />
      <ImportDataModal v-if="showImportData" :show="showImportData" @close="showImportData = false" @imported="handleDataImported" />
    <BulkEditAccountModal
      v-if="showBulkEdit"
      :show="showBulkEdit"
      :account-ids="selIds"
      :selected-platforms="selPlatforms"
      :selected-types="selTypes"
      :selected-mixed-scheduling="selMixedScheduling"
      :target="bulkEditTarget ?? undefined"
      :proxies="proxies"
      :groups="groups"
      @close="closeBulkEditModal"
      @updated="handleBulkUpdated"
    />
      <TempUnschedStatusModal v-if="showTempUnsched" :show="showTempUnsched" :account="tempUnschedAcc" @close="showTempUnsched = false" @reset="handleTempUnschedReset" />
    <ConfirmDialog :show="showDeleteDialog" :title="t('admin.accounts.deleteAccount')" :message="t('admin.accounts.deleteConfirm', { name: deletingAcc?.name })" :confirm-text="t('common.delete')" :cancel-text="t('common.cancel')" :danger="true" @confirm="confirmDelete" @cancel="showDeleteDialog = false" />
    <ConfirmDialog :show="showCreateShadowDialog" :title="t('admin.accounts.createSparkShadow')" :message="t('admin.accounts.createSparkShadowConfirm', { name: creatingShadowAcc?.name })" @confirm="confirmCreateSparkShadow" @cancel="showCreateShadowDialog = false" />
    <ConfirmDialog :show="showExportDataDialog" :title="t('admin.accounts.dataExport')" :message="t('admin.accounts.dataExportConfirmMessage')" :confirm-text="t('admin.accounts.dataExportConfirm')" :cancel-text="t('common.cancel')" @confirm="handleExportData" @cancel="showExportDataDialog = false">
      <UCheckbox v-model="includeProxyOnExport" :label="t('admin.accounts.dataExportIncludeProxies')" />
    </ConfirmDialog>
      <ErrorPassthroughRulesModal v-if="showErrorPassthrough" :show="showErrorPassthrough" @close="showErrorPassthrough = false" />
      <TLSFingerprintProfilesModal v-if="showTLSFingerprintProfiles" :show="showTLSFingerprintProfiles" @close="showTLSFingerprintProfiles = false" />
    <BalanceAlertConfigModal
      v-if="showBalanceAlert"
      :show="showBalanceAlert"
      :enabled="balanceAlertSettings.enabled"
      :threshold="balanceAlertSettings.threshold"
      :recharge-url="balanceAlertSettings.rechargeUrl"
      @close="showBalanceAlert = false"
      @saved="loadBalanceAlertSettings"
    />
    <TotpStepUpDialog :controller="accountExportStepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, nextTick, onMounted, onUnmounted, toRaw, watch } from 'vue'
import { createReusableTemplate, useIntervalFn } from '@vueuse/core'
import {
  UPSTREAM_DEFAULT_GROUP_KEY,
  accountMatchesUpstreamUrlSearch,
  buildUpstreamHostSummariesFromAccounts,
  groupAccountsByUpstream,
  matchesUpstreamHostOptionQuery,
  type UpstreamAccountGroup
} from '@/utils/accountUpstreamGroup'
import { useI18n } from 'vue-i18n'
import { useRouter, useRoute } from 'vue-router'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import SchedulableTimerControl from '@/components/account/SchedulableTimerControl.vue'
import timerZh from '@/components/account/schedulableTimer.zh'
import timerEn from '@/components/account/schedulableTimer.en'
import { adminAPI } from '@/api/admin'
import type { AdminSelfOperatedAccount } from '@/api/admin/subsites'
import { SILENT_STEP_UP } from '@/api/silentStepUp'
import { schedulableTimersAPI, type TimerSummary } from '@/api/admin/schedulableTimers'
import { useTableLoader } from '@/composables/useTableLoader'
import { useSwipeSelect, type SwipeSelectVirtualContext } from '@/composables/useSwipeSelect'
import { useTableSelection } from '@/composables/useTableSelection'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import { isSilentStepUpReadError } from '@/utils/stepUpErrors'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'
import AccountAutoRefreshButton from '@/components/admin/account/AccountAutoRefreshButton.vue'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import AccountDetailSlideover from '@/components/admin/account/AccountDetailSlideover.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import AccountTodayStatsCell from '@/components/account/AccountTodayStatsCell.vue'
import AccountCacheRateCell from '@/components/account/AccountCacheRateCell.vue'
import GroupUpstreamCacheStrip from '@/components/admin/account/GroupUpstreamCacheStrip.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import UpstreamBillingRateCell from '@/components/account/UpstreamBillingRateCell.vue'
import UpstreamBalanceCell from '@/components/account/UpstreamBalanceCell.vue'
import UpstreamKindBadge from '@/components/account/UpstreamKindBadge.vue'
import { normalizeVendorFingerprint, normalizeZeroOutputClientCancelPolicy } from '@/utils/zeroOutputBilling'
import { upstreamKindOf } from '@/components/account/upstreamBalance'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import { fetchAllAccountIds } from '@/utils/accountSelection'
import { parsePositiveSearchId } from '@/utils/searchId'
import { shouldConfirmImmediateSchedulableToggle } from '@/utils/schedulableTimerState'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'

// 弹窗只在点开时才需要：异步组件 + 模板里的 v-if + 0ms 骨架壳 + 悬停/空闲预热，
// 既拆出 AccountsView 的主块，又让首次冷点击立即可见、不出现无响应卡顿。
const createAccountModal = defineAsyncModal(
  () => import('@/components/account/CreateAccountModal.vue'),
  { name: 'CreateAccountModal', titleKey: 'admin.accounts.createAccount', width: 'wide' }
)
const CreateAccountModal = createAccountModal.component
const editAccountModal = defineAsyncModal(
  () => import('@/components/account/EditAccountModal.vue'),
  {
    name: 'EditAccountModal',
    titleKey: 'admin.accounts.editAccount',
    loadingTextKey: 'admin.accounts.editLoading',
    width: 'wide',
    shellTestId: 'edit-account-shell'
  }
)
const EditAccountModal = editAccountModal.component
const bulkEditAccountModal = defineAsyncModal(
  () => import('@/components/account/BulkEditAccountModal.vue'),
  { name: 'BulkEditAccountModal', titleKey: 'admin.accounts.bulkEdit.title', width: 'wide' }
)
const BulkEditAccountModal = bulkEditAccountModal.component
const syncFromCrsModal = defineAsyncModal(
  () => import('@/components/account/SyncFromCrsModal.vue'),
  { name: 'SyncFromCrsModal', width: 'wide' }
)
const SyncFromCrsModal = syncFromCrsModal.component
const tempUnschedStatusModal = defineAsyncModal(
  () => import('@/components/account/TempUnschedStatusModal.vue'),
  { name: 'TempUnschedStatusModal', width: 'normal' }
)
const TempUnschedStatusModal = tempUnschedStatusModal.component
const reAuthAccountModal = defineAsyncModal(
  () => import('@/components/admin/account/ReAuthAccountModal.vue'),
  { name: 'ReAuthAccountModal', width: 'wide' }
)
const ReAuthAccountModal = reAuthAccountModal.component
const accountTestModal = defineAsyncModal(
  () => import('@/components/admin/account/AccountTestModal.vue'),
  { name: 'AccountTestModal', titleKey: 'admin.accounts.testAccountConnection', width: 'extra-wide' }
)
const AccountTestModal = accountTestModal.component
const accountBatchTestModal = defineAsyncModal(
  () => import('@/components/admin/account/AccountBatchTestModal.vue'),
  { name: 'AccountBatchTestModal', width: 'extra-wide' }
)
const AccountBatchTestModal = accountBatchTestModal.component
const accountStatsModal = defineAsyncModal(
  () => import('@/components/admin/account/AccountStatsModal.vue'),
  { name: 'AccountStatsModal', titleKey: 'admin.accounts.usageStatistics', width: 'extra-wide' }
)
const AccountStatsModal = accountStatsModal.component
const scheduledTestsPanel = defineAsyncModal(
  () => import('@/components/admin/account/ScheduledTestsPanel.vue'),
  { name: 'ScheduledTestsPanel', width: 'wide' }
)
const ScheduledTestsPanel = scheduledTestsPanel.component
const importDataModal = defineAsyncModal(
  () => import('@/components/admin/account/ImportDataModal.vue'),
  { name: 'ImportDataModal', width: 'normal' }
)
const ImportDataModal = importDataModal.component
const customUsageConfigModal = defineAsyncModal(
  () => import('@/components/account/CustomUsageConfigModal.vue'),
  { name: 'CustomUsageConfigModal', width: 'wide' }
)
const CustomUsageConfigModal = customUsageConfigModal.component
const errorPassthroughRulesModal = defineAsyncModal(
  () => import('@/components/admin/ErrorPassthroughRulesModal.vue'),
  { name: 'ErrorPassthroughRulesModal', width: 'wide' }
)
const ErrorPassthroughRulesModal = errorPassthroughRulesModal.component
const tlsFingerprintProfilesModal = defineAsyncModal(
  () => import('@/components/admin/TLSFingerprintProfilesModal.vue'),
  { name: 'TLSFingerprintProfilesModal', width: 'wide' }
)
const TLSFingerprintProfilesModal = tlsFingerprintProfilesModal.component
const balanceAlertConfigModal = defineAsyncModal(
  () => import('@/components/account/BalanceAlertConfigModal.vue'),
  { name: 'BalanceAlertConfigModal', width: 'normal' }
)
const BalanceAlertConfigModal = balanceAlertConfigModal.component
import { resolveBatchTestAccounts } from '@/utils/accountModelTest'
import { buildGrokUsageRefreshKey, buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import { proxyExpiryBadgeClass, proxyExpiryLabelKey } from '@/utils/proxyExpiry'
import type { BadgeProps } from '@nuxt/ui'
import { extractApiErrorMessage } from '@/utils/apiError'
import { sanitizeUrl } from '@/utils/url'
import { formatMultiplier } from '@/utils/formatters'
import type { Account, AccountCacheStats, AccountCacheWindowMinutes, AccountListItem, AccountPlatform, AccountSchedulerGroupScore, AccountType, AccountUpstreamHostSummary, AccountUsageInfo, Proxy as AccountProxy, AdminGroup, GroupCacheSummaryResponse, WindowStats, ClaudeModel, UpstreamBalancePause, UpstreamBillingProbeSnapshot, UpstreamRateGuardPause } from '@/types'
import { confirm } from '@/composables/useConfirmation'

const { t } = useI18n({ useScope: 'local', messages: { zh: { admin: { accounts: { timer: timerZh } } }, en: { admin: { accounts: { timer: timerEn } } } } })
const appStore = useAppStore()
const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()

const proxies = ref<AccountProxy[]>([])
const groups = ref<AdminGroup[]>([])
const groupsByID = computed(() => new Map(groups.value.map(group => [group.id, group])))
const accountGroupsForRow = (account: Pick<AccountListItem, 'group_ids'>): AdminGroup[] => {
  const groupIDs = account.group_ids ?? []
  if (groupIDs.length === 0) return []
  return groupIDs.map(id => groupsByID.value.get(id)).filter((group): group is AdminGroup => Boolean(group))
}
const accountTableRef = ref<HTMLElement | null>(null)
const dataTableRef = ref<InstanceType<typeof DataTable> | null>(null)
const bindDataTableRef = (el: unknown) => {
  dataTableRef.value = (el as InstanceType<typeof DataTable> | null) ?? null
}
const [DefineAccountTable, ReuseAccountTable] = createReusableTemplate<{
  rows: AccountListItem[]
  embedded?: boolean
}>()

const UPSTREAM_GROUPING_STORAGE_KEY = 'admin_accounts_group_by_upstream'
const loadUpstreamGroupingPreference = (): boolean => {
  try {
    return localStorage.getItem(UPSTREAM_GROUPING_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}
const groupByUpstream = ref<boolean>(loadUpstreamGroupingPreference())
const collapsedUpstreamGroups = reactive<Set<string>>(new Set())
const upstreamHostCatalog = ref<AccountUpstreamHostSummary[]>([])
const upstreamHostCatalogLoaded = ref(false)
const upstreamHostCatalogLoading = ref(false)
let upstreamHostCatalogReqSeq = 0
let upstreamHostCatalogAbortController: AbortController | null = null
let lastUpstreamHostCatalogFilterKey = ''

const toggleGroupByUpstream = () => {
  groupByUpstream.value = !groupByUpstream.value
  try {
    localStorage.setItem(UPSTREAM_GROUPING_STORAGE_KEY, groupByUpstream.value ? '1' : '0')
  } catch {
    // ignore storage errors in restricted environments
  }
  if (groupByUpstream.value) {
    void refreshUpstreamHostCatalog()
  }
}
type AccountBulkEditTarget =
  | {
      mode: 'selected'
      accountIds: number[]
      selectedPlatforms: AccountPlatform[]
      selectedTypes: AccountType[]
      mixedScheduling?: boolean
    }
  | {
      mode: 'filtered'
      filters: {
        platform?: string
        type?: string
        status?: string
        group?: string
        search?: string
        privacy_mode?: string
        sort_by?: string
        sort_order?: AccountSortOrder
      }
      previewCount: number
      selectedPlatforms: AccountPlatform[]
      selectedTypes: AccountType[]
      mixedScheduling?: boolean
    }
const selPlatforms = computed<AccountPlatform[]>(() => {
  const platforms = new Set(
    accounts.value
      .filter(a => isSelected(a.id))
      .map(a => a.platform)
  )
  return [...platforms]
})
const selTypes = computed<AccountType[]>(() => {
  const types = new Set(
    accounts.value
      .filter(a => isSelected(a.id))
      .map(a => a.type)
  )
  return [...types]
})
const resolveTargetMixedScheduling = (rows: Account[], totalCount?: number): boolean | undefined => {
  const antigravityRows = rows.filter(account => account.platform === 'antigravity')
  // Any loaded Antigravity target with mixed_scheduling disabled proves not all targets allow Anthropic/Gemini groups.
  if (antigravityRows.some(account => account.extra?.mixed_scheduling !== true)) {
    return false
  }
  if (totalCount !== undefined && totalCount > rows.length) {
    // Remaining unloaded targets have unknown flags; leave undefined so GroupSelector keeps choices and backend validates.
    return undefined
  }
  return antigravityRows.length > 0
}
const selMixedScheduling = computed<boolean | undefined>(() => {
  const selectedRows = accounts.value.filter(a => isSelected(a.id))
  return resolveTargetMixedScheduling(selectedRows, selIds.value.length)
})
const showCreate = ref(false)
const showEdit = ref(false)
const edAccLoading = ref(false)
const showSync = ref(false)
const showImportData = ref(false)
const showExportDataDialog = ref(false)
const includeProxyOnExport = ref(true)
const showBulkEdit = ref(false)
const bulkEditTarget = ref<AccountBulkEditTarget | null>(null)
const showTempUnsched = ref(false)
const showDeleteDialog = ref(false)
const showCreateShadowDialog = ref(false)
const showReAuth = ref(false)
const showTest = ref(false)
const showBatchTest = ref(false)
const showStats = ref(false)
const showErrorPassthrough = ref(false)
const showTLSFingerprintProfiles = ref(false)
const showBalanceAlert = ref(false)
const balanceAlertSettings = ref({ enabled: false, threshold: 5, rechargeUrl: '' })
const edAcc = ref<Account | null>(null)
const tempUnschedAcc = ref<Account | null>(null)
const deletingAcc = ref<Account | null>(null)
const creatingShadowAcc = ref<Account | null>(null)
const reAuthAcc = ref<Account | null>(null)
const testingAcc = ref<Account | null>(null)
const statsAcc = ref<Account | null>(null)
const showSchedulePanel = ref(false)
const scheduleAcc = ref<Account | null>(null)
const scheduleModelOptions = ref<SelectOption[]>([])
const scheduleGroupOptions = computed<SelectOption[]>(() => {
  const boundSet = new Set(scheduleAcc.value?.group_ids ?? [])
  const policyGroups = groups.value.filter(
    (g) => g.platform === 'openai' || g.platform === 'anthropic' || g.platform === 'composite'
  )
  const ordered = [
    ...policyGroups.filter((g) => boundSet.has(g.id)),
    ...policyGroups.filter((g) => !boundSet.has(g.id))
  ]
  return ordered.map((g) => ({
    value: String(g.id),
    label: g.name
  }))
})
const togglingSchedulable = ref<number | null>(null)
const menu = reactive<{show:boolean, acc:Account|null, anchorRect:DOMRect|null}>({ show: false, acc: null, anchorRect: null })
const exportingData = ref(false)
const probingUpstreamBilling = reactive(new Set<number>())
const upstreamBillingProbeGloballyEnabled = ref<boolean | undefined>(undefined)
const upstreamBillingNow = ref(Date.now())
const upstreamBillingRateETag = ref<string | null>(null)
const upstreamBillingRateRefreshing = ref(false)
const silentReconciling = ref(false)
let upstreamBillingRateAbortController: AbortController | null = null
let accountsVisibilityChangeListener: (() => void) | null = null
useIntervalFn(() => {
  if (typeof document !== 'undefined' && document.hidden) return
  upstreamBillingNow.value = Date.now()
}, 60_000)

// Account tools and column dropdowns (UDropdownMenu places, closes and scrolls them)
const showAccountToolsDropdown = ref(false)
const showColumnsDropdown = ref(false)
const hiddenColumns = reactive<Set<string>>(new Set())
// Fresh layouts start with the most used columns; the rest are one click away in "列显示".
// The account id also shows under the name while its own column is hidden.
// Saved layouts keep their own choice; only a fresh layout starts with this set.
const DEFAULT_HIDDEN_COLUMNS = [
  'id', 'today_stats', 'proxy', 'notes', 'scheduler_score', 'rate_multiplier', 'expires_at',
  'priority', 'created_at', 'upstream_billing_rate'
]
const HIDDEN_COLUMNS_KEY = 'account-hidden-columns'
// One-time migration: hide scheduler score for existing admins too, because showing it opt-ins to heavy backend scoring.
const HIDDEN_COLUMNS_VERSION_KEY = 'account-hidden-columns-version'
const HIDDEN_COLUMNS_CURRENT_VERSION = 'scheduler-score-hidden-by-default'

// Sorting settings
const ACCOUNT_SORT_STORAGE_KEY = 'account-table-sort'
type AccountSortOrder = 'asc' | 'desc'
type AccountSortState = {
  sort_by: string
  sort_order: AccountSortOrder
}
const ACCOUNT_SORTABLE_KEYS = new Set([
  'id',
  'name',
  'status',
  'schedulable',
  'priority',
  'rate_multiplier',
  'upstream_billing_rate',
  'upstream_balance',
  'last_used_at',
  'created_at',
  'expires_at'
])
const loadInitialAccountSortState = (): AccountSortState => {
  const fallback: AccountSortState = { sort_by: 'name', sort_order: 'asc' }
  try {
    const raw = localStorage.getItem(ACCOUNT_SORT_STORAGE_KEY)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as { key?: string; order?: string }
    const key = typeof parsed.key === 'string' ? parsed.key : ''
    if (!ACCOUNT_SORTABLE_KEYS.has(key)) return fallback
    return {
      sort_by: key,
      sort_order: parsed.order === 'desc' ? 'desc' : 'asc'
    }
  } catch {
    return fallback
  }
}
const sortState = reactive<AccountSortState>(loadInitialAccountSortState())

// Auto refresh settings
const showAutoRefreshDropdown = ref(false)
const AUTO_REFRESH_STORAGE_KEY = 'account-auto-refresh'
const autoRefreshIntervals = [5, 10, 15, 30] as const
const autoRefreshEnabled = ref(false)
const autoRefreshIntervalSeconds = ref<(typeof autoRefreshIntervals)[number]>(30)
const autoRefreshCountdown = ref(0)
const autoRefreshETag = ref<string | null>(null)
const autoRefreshFetching = ref(false)
const AUTO_REFRESH_SILENT_WINDOW_MS = 15000
const autoRefreshSilentUntil = ref(0)
const hasPendingListSync = ref(false)
const todayStatsByAccountId = ref<Record<string, WindowStats>>({})
const todayStatsLoading = ref(false)
const todayStatsError = ref<string | null>(null)
const todayStatsReqSeq = ref(0)
const pendingTodayStatsRefresh = ref(false)
const CACHE_WINDOW_STORAGE_KEY = 'account-cache-rate-window'
const loadSavedCacheWindow = (): AccountCacheWindowMinutes => {
  try {
    const raw = Number(localStorage.getItem(CACHE_WINDOW_STORAGE_KEY))
    if (raw === 5 || raw === 15 || raw === 60) return raw
  } catch {
    // Ignore storage read errors.
  }
  return 5
}
const cacheWindowMinutes = ref<AccountCacheWindowMinutes>(loadSavedCacheWindow())
const cacheWindowShortLabel = computed(() => (cacheWindowMinutes.value === 60 ? '1h' : `${cacheWindowMinutes.value}m`))
const cacheStatsByAccountId = ref<Record<string, AccountCacheStats>>({})
const cacheStatsLoading = ref(false)
const cacheStatsError = ref<string | null>(null)
const cacheStatsReqSeq = ref(0)
let cacheStatsETag: string | null = null
let cacheStatsETagContext = ''
let cacheStatsAbortController: AbortController | null = null
const groupCacheSummary = ref<GroupCacheSummaryResponse | null>(null)
const groupCacheLoading = ref(false)
const groupCacheError = ref<string | null>(null)
let groupCacheETag: string | null = null
let groupCacheETagContext = ''
const timerSummariesByAccountId = ref<Record<string, TimerSummary>>({})
const timerSummariesReqSeq = ref(0)
const timerSummaryRevisionByAccountId = new Map<number, number>()
const canViewSchedulableTimers = computed(() => authStore.isAdmin && !authStore.isAdminObserver)
const usageManualRefreshToken = ref(0)

const desktopViewportQuery = '(min-width: 768px)'
const isDesktopViewport = ref(
  typeof window === 'undefined' ? true : window.matchMedia(desktopViewportQuery).matches
)
let desktopViewportMediaQuery: MediaQueryList | null = null
let desktopViewportListener: ((event: MediaQueryListEvent) => void) | null = null

const usageBatchByAccountId = ref<Record<string, AccountUsageInfo | null>>({})
const usageBatchErrorByAccountId = ref<Record<string, string | null>>({})
const usageBatchLoadingByAccountId = ref<Record<string, boolean>>({})
const usageBatchRequestTokenByAccountId = ref<Record<string, number>>({})
const usageBatchCache = new Map<number, { data: AccountUsageInfo; ts: number }>()
const USAGE_BATCH_CACHE_TTL = 5 * 60 * 1000
const pendingUsageBatchIds = new Set<number>()
const pendingForcedUsageBatchIds = new Set<number>()
let usageBatchFlushTimer: ReturnType<typeof setTimeout> | null = null
let usageBatchRequestToken = 0

const buildDefaultTodayStats = (): WindowStats => ({
  requests: 0,
  tokens: 0,
  cost: 0,
  standard_cost: 0,
  user_cost: 0
})

const accountSupportsBatchUsage = (account: Account) => {
  if (account.platform === 'anthropic') {
    return account.type === 'oauth' || account.type === 'setup-token'
  }
  if (account.platform === 'gemini') return true
  if (account.platform === 'antigravity') return account.type === 'oauth'
  if (account.platform === 'openai') return account.type === 'oauth'
  if (account.platform === 'grok') return account.type === 'oauth'
  return false
}

const setUsageBatchLoading = (accountID: number, loadingState: boolean) => {
  usageBatchLoadingByAccountId.value = {
    ...usageBatchLoadingByAccountId.value,
    [String(accountID)]: loadingState
  }
}

const setUsageBatchState = (accountID: number, usage: AccountUsageInfo | null, error: string | null) => {
  const key = String(accountID)
  usageBatchByAccountId.value = {
    ...usageBatchByAccountId.value,
    [key]: usage
  }
  usageBatchErrorByAccountId.value = {
    ...usageBatchErrorByAccountId.value,
    [key]: error
  }
}

const handleAccountUsageLoaded = (accountID: number, usage: AccountUsageInfo) => {
  if (usageBatchByAccountId.value[String(accountID)] === usage) return
  setUsageBatchState(accountID, usage, null)
}

const flushUsageBatchGroup = async (accountIDs: number[], force: boolean) => {
  if (accountIDs.length === 0) return

  const requestTokensByAccount = accountIDs.reduce<Record<string, number>>((acc, accountID) => {
    acc[String(accountID)] = usageBatchRequestTokenByAccountId.value[String(accountID)] ?? 0
    return acc
  }, {})

  try {
    const result = await adminAPI.accounts.getBatchUsage(accountIDs, force)

    const usageMap = result.usage ?? {}
    const errorMap = result.errors ?? {}
    const now = Date.now()
    const nextUsage = { ...usageBatchByAccountId.value }
    const nextErrors = { ...usageBatchErrorByAccountId.value }
    const nextLoading = { ...usageBatchLoadingByAccountId.value }

    for (const accountID of accountIDs) {
      const key = String(accountID)
      if ((usageBatchRequestTokenByAccountId.value[key] ?? 0) !== requestTokensByAccount[key]) {
        continue
      }
      const usage = usageMap[key] ?? null
      nextUsage[key] = usage
      nextErrors[key] = errorMap[key] ?? null
      nextLoading[key] = false
      if (usage) {
        usageBatchCache.set(accountID, { data: usage, ts: now })
      } else {
        usageBatchCache.delete(accountID)
      }
    }

    usageBatchByAccountId.value = nextUsage
    usageBatchErrorByAccountId.value = nextErrors
    usageBatchLoadingByAccountId.value = nextLoading
  } catch (error) {
    const nextErrors = { ...usageBatchErrorByAccountId.value }
    const nextLoading = { ...usageBatchLoadingByAccountId.value }
    const message = isSilentStepUpReadError(error) ? t('stepUp.silentReadBlocked') : 'Failed'
    for (const accountID of accountIDs) {
      const key = String(accountID)
      if ((usageBatchRequestTokenByAccountId.value[key] ?? 0) !== requestTokensByAccount[key]) {
        continue
      }
      nextErrors[key] = message
      nextLoading[key] = false
    }
    usageBatchErrorByAccountId.value = nextErrors
    usageBatchLoadingByAccountId.value = nextLoading
    if (!isSilentStepUpReadError(error)) {
      console.error('Failed to load account usage batch:', error)
    }
  }
}

const flushQueuedUsageBatch = async () => {
  usageBatchFlushTimer = null
  const normalIDs = Array.from(pendingUsageBatchIds)
  const forcedIDs = Array.from(pendingForcedUsageBatchIds)
  pendingUsageBatchIds.clear()
  pendingForcedUsageBatchIds.clear()

  const tasks: Promise<void>[] = []
  if (normalIDs.length > 0) {
    tasks.push(flushUsageBatchGroup(normalIDs, false))
  }
  if (forcedIDs.length > 0) {
    tasks.push(flushUsageBatchGroup(forcedIDs, true))
  }
  await Promise.all(tasks)
}

const queueBatchedUsage = (account: Account, options?: { force?: boolean; bypassCache?: boolean }) => {
  if (!isDesktopViewport.value) return
  if (!accountSupportsBatchUsage(account)) return

  const force = options?.force === true
  const bypassCache = force || options?.bypassCache === true
  const cacheKey = account.id
  const key = String(cacheKey)

  if (bypassCache) {
    usageBatchCache.delete(cacheKey)
  } else if (!pendingForcedUsageBatchIds.has(cacheKey)) {
    const cached = usageBatchCache.get(cacheKey)
    if (cached && Date.now() - cached.ts < USAGE_BATCH_CACHE_TTL) {
      setUsageBatchState(cacheKey, cached.data, null)
      setUsageBatchLoading(cacheKey, false)
      return
    }
  }

  usageBatchErrorByAccountId.value = {
    ...usageBatchErrorByAccountId.value,
    [key]: null
  }
  usageBatchRequestTokenByAccountId.value = {
    ...usageBatchRequestTokenByAccountId.value,
    [key]: ++usageBatchRequestToken
  }
  setUsageBatchLoading(cacheKey, true)
  if (force) {
    pendingUsageBatchIds.delete(cacheKey)
    pendingForcedUsageBatchIds.add(cacheKey)
  } else if (!pendingForcedUsageBatchIds.has(cacheKey)) {
    pendingUsageBatchIds.add(cacheKey)
  }

  if (usageBatchFlushTimer !== null) return
  // Scrolling a virtualized table mounts a new window of usage cells every frame; a
  // short debounce folds that burst into one batch request instead of several.
  usageBatchFlushTimer = setTimeout(() => {
    void flushQueuedUsageBatch()
  }, 120)
}

const refreshTodayStatsBatch = async () => {
  // Why this checks both columns:
  // - today_stats column shows dedicated today's metrics.
  // - usage column also embeds today's stats for Key/Bedrock rows.
  // So we only skip fetching when BOTH columns are hidden.
  if (hiddenColumns.has('today_stats') && hiddenColumns.has('usage')) {
    todayStatsLoading.value = false
    todayStatsError.value = null
    return
  }

  const accountIDs = accounts.value.map(account => account.id)
  const reqSeq = ++todayStatsReqSeq.value
  if (accountIDs.length === 0) {
    todayStatsByAccountId.value = {}
    todayStatsError.value = null
    todayStatsLoading.value = false
    return
  }

  todayStatsLoading.value = true
  todayStatsError.value = null

  try {
    const result = await adminAPI.accounts.getBatchTodayStats(accountIDs)
    if (reqSeq !== todayStatsReqSeq.value) return
    const serverStats = result.stats ?? {}
    const nextStats: Record<string, WindowStats> = {}
    for (const accountID of accountIDs) {
      const key = String(accountID)
      nextStats[key] = serverStats[key] ?? buildDefaultTodayStats()
    }
    todayStatsByAccountId.value = nextStats
  } catch (error) {
    if (reqSeq !== todayStatsReqSeq.value) return
    if (isSilentStepUpReadError(error)) {
      // 后台只读被要求二次验证：不弹 TOTP、不刷控制台，列里显示占位说明。
      todayStatsError.value = t('stepUp.silentReadBlocked')
    } else {
      todayStatsError.value = 'Failed'
      console.error('Failed to load account today stats:', error)
    }
  } finally {
    if (reqSeq === todayStatsReqSeq.value) {
      todayStatsLoading.value = false
    }
  }
}

const selectedNumericGroupId = computed<number>(() => {
  const raw = String(params.group ?? '').trim()
  if (!raw || raw === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) return 0
  const parsed = Number(raw)
  return Number.isInteger(parsed) && parsed > 0 ? parsed : 0
})

const selectedGroupMeta = computed<AdminGroup | null>(() => {
  if (selectedNumericGroupId.value <= 0) return null
  return groupsByID.value.get(selectedNumericGroupId.value) ?? null
})

const selectedGroupLabel = computed<string | null>(() => {
  if (selectedNumericGroupId.value <= 0) return null
  const meta = selectedGroupMeta.value
  return meta ? `#${meta.id} ${meta.name}` : `#${selectedNumericGroupId.value}`
})

const buildEmptyCacheStats = (): AccountCacheStats => ({
  requests: 0,
  cache_hit_requests: 0,
  input_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  cache_rate: null,
  request_hit_rate: null
})

const resetCacheStatsEtags = () => {
  cacheStatsETag = null
  cacheStatsETagContext = ''
  groupCacheETag = null
  groupCacheETagContext = ''
}

const refreshCacheStats = async (options: { force?: boolean } = {}) => {
  const groupId = selectedNumericGroupId.value
  const windowMinutes = cacheWindowMinutes.value
  const columnHidden = hiddenColumns.has('cache_rate')

  if (groupId <= 0) {
    groupCacheSummary.value = null
    groupCacheError.value = null
    groupCacheLoading.value = false
    groupCacheETag = null
    groupCacheETagContext = ''
    if (columnHidden) {
      cacheStatsLoading.value = false
      cacheStatsError.value = null
      return
    }
  }

  const accountIDs = accounts.value.map(account => account.id)
  if (groupId <= 0 && accountIDs.length === 0) {
    cacheStatsByAccountId.value = {}
    cacheStatsLoading.value = false
    cacheStatsError.value = null
    return
  }

  cacheStatsAbortController?.abort()
  const controller = new AbortController()
  cacheStatsAbortController = controller
  const reqSeq = ++cacheStatsReqSeq.value

  if (groupId > 0) {
    if (typeof adminAPI.accounts.getGroupCacheSummary !== 'function') {
      groupCacheLoading.value = false
      cacheStatsLoading.value = false
      return
    }
    const ctxKey = `${groupId}:${windowMinutes}`
    if (groupCacheETagContext !== ctxKey) {
      groupCacheETag = null
      groupCacheETagContext = ctxKey
      if (groupCacheSummary.value && groupCacheSummary.value.group.id !== groupId) {
        groupCacheSummary.value = null
      }
    }
    groupCacheLoading.value = true
    groupCacheError.value = null
    cacheStatsLoading.value = true
    cacheStatsError.value = null

    try {
      const result = await adminAPI.accounts.getGroupCacheSummary(groupId, {
        windowMinutes,
        etag: options.force ? null : groupCacheETag,
        signal: controller.signal
      })
      if (reqSeq !== cacheStatsReqSeq.value) return
      if (result.etag) groupCacheETag = result.etag
      if (!result.notModified && result.data) {
        groupCacheSummary.value = result.data
        const nextStats: Record<string, AccountCacheStats> = {}
        for (const item of result.data.accounts ?? []) {
          nextStats[String(item.account_id)] = {
            requests: item.requests,
            cache_hit_requests: item.cache_hit_requests,
            input_tokens: item.input_tokens,
            cache_read_tokens: item.cache_read_tokens,
            cache_creation_tokens: item.cache_creation_tokens,
            cache_rate: item.cache_rate,
            request_hit_rate: item.request_hit_rate
          }
        }
        for (const id of accountIDs) {
          const key = String(id)
          if (!nextStats[key]) {
            nextStats[key] = buildEmptyCacheStats()
          }
        }
        cacheStatsByAccountId.value = nextStats
      }
    } catch (error) {
      const errObj = error as { name?: string; code?: string }
      if (errObj.name === 'AbortError' || errObj.name === 'CanceledError' || errObj.code === 'ERR_CANCELED') {
        return
      }
      if (reqSeq !== cacheStatsReqSeq.value) return
      if (isSilentStepUpReadError(error)) {
        groupCacheError.value = t('stepUp.silentReadBlocked')
        cacheStatsError.value = t('stepUp.silentReadBlocked')
      } else {
        groupCacheError.value = 'Failed'
        cacheStatsError.value = 'Failed'
        console.error('Failed to load group upstream cache summary:', error)
      }
    } finally {
      if (cacheStatsAbortController === controller) cacheStatsAbortController = null
      if (reqSeq === cacheStatsReqSeq.value) {
        groupCacheLoading.value = false
        cacheStatsLoading.value = false
      }
    }
    return
  }

  if (typeof adminAPI.accounts.getBatchCacheStats !== 'function') {
    cacheStatsLoading.value = false
    return
  }

  const batchCtxKey = `${[...accountIDs].sort((a, b) => a - b).join(',')}:${windowMinutes}`
  if (cacheStatsETagContext !== batchCtxKey) {
    cacheStatsETag = null
    cacheStatsETagContext = batchCtxKey
  }
  cacheStatsLoading.value = true
  cacheStatsError.value = null

  try {
    const result = await adminAPI.accounts.getBatchCacheStats(accountIDs, {
      groupId: 0,
      windowMinutes,
      etag: options.force ? null : cacheStatsETag,
      signal: controller.signal
    })
    if (reqSeq !== cacheStatsReqSeq.value) return
    if (result.etag) cacheStatsETag = result.etag
    if (!result.notModified && result.data) {
      const serverStats = result.data.stats ?? {}
      const nextStats: Record<string, AccountCacheStats> = {}
      for (const accountID of accountIDs) {
        const key = String(accountID)
        nextStats[key] = serverStats[key] ?? buildEmptyCacheStats()
      }
      cacheStatsByAccountId.value = nextStats
    }
  } catch (error) {
    const errObj = error as { name?: string; code?: string }
    if (errObj.name === 'AbortError' || errObj.name === 'CanceledError' || errObj.code === 'ERR_CANCELED') {
      return
    }
    if (reqSeq !== cacheStatsReqSeq.value) return
    if (isSilentStepUpReadError(error)) {
      cacheStatsError.value = t('stepUp.silentReadBlocked')
    } else {
      cacheStatsError.value = 'Failed'
      console.error('Failed to load account cache stats:', error)
    }
  } finally {
    if (cacheStatsAbortController === controller) cacheStatsAbortController = null
    if (reqSeq === cacheStatsReqSeq.value) {
      cacheStatsLoading.value = false
    }
  }
}

const handleCacheWindowChange = (nextWindow: AccountCacheWindowMinutes) => {
  if (cacheWindowMinutes.value === nextWindow) return
  cacheWindowMinutes.value = nextWindow
  try {
    localStorage.setItem(CACHE_WINDOW_STORAGE_KEY, String(nextWindow))
  } catch {
    // Ignore storage write errors.
  }
  resetCacheStatsEtags()
  void refreshCacheStats({ force: true })
}

const cycleCacheWindow = () => {
  const order: AccountCacheWindowMinutes[] = [5, 15, 60]
  const next = order[(order.indexOf(cacheWindowMinutes.value) + 1) % order.length]
  handleCacheWindowChange(next)
}

const handleSelectCacheSummaryAccount = (accountId: number) => {
  const existing = accounts.value.find(item => item.id === accountId)
  if (existing) {
    detailAccountId.value = existing.id
    return
  }
  params.search = `#${accountId}`
  handleImmediateSearch(`#${accountId}`)
}

const formatSchedulerScore = (value: unknown): string => {
  const num = Number(value)
  if (!Number.isFinite(num)) return '-'
  return num.toFixed(6).replace(/\.?0+$/, '')
}

const formatStickySchedulerScore = (score: AccountSchedulerGroupScore): string => {
  if (!score) return '-'
  if (score.sticky_score_infinity) return '+∞'
  return formatSchedulerScore(score.sticky_score)
}

const getSchedulerScoreRows = (account: Account): AccountSchedulerGroupScore[] => {
  const groupRows = Array.isArray(account.scheduler_scores)
    ? account.scheduler_scores.filter(score => score.group_id != null)
    : []
  if (groupRows.length) return groupRows
  // 未分组账号没有分组维度分数，回退展示后端返回的基础分
  if (account.scheduler_score) {
    return [{ group_id: null, ...account.scheduler_score }]
  }
  return []
}

const formatSchedulerScoreGroup = (score: AccountSchedulerGroupScore): string => {
  if ('group_name' in score && score.group_name) return score.group_name
  if ('group_id' in score && score.group_id != null) return `#${score.group_id}`
  return t('admin.accounts.schedulerScore.ungrouped')
}

const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const parsed = JSON.parse(saved) as string[]
      parsed.forEach(key => {
        hiddenColumns.add(key)
      })
      // Older saved column layouts may have scheduler_score visible; migrate them to the new safe default once.
      if (localStorage.getItem(HIDDEN_COLUMNS_VERSION_KEY) !== HIDDEN_COLUMNS_CURRENT_VERSION) {
        hiddenColumns.add('scheduler_score')
        localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
        localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
      }
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach(key => {
        hiddenColumns.add(key)
      })
      localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
    }
  } catch (e) {
    console.error('Failed to load saved columns:', e)
    DEFAULT_HIDDEN_COLUMNS.forEach(key => {
      hiddenColumns.add(key)
    })
  }
}

const saveColumnsToStorage = () => {
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
    localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

const loadSavedAutoRefresh = () => {
  try {
    const saved = localStorage.getItem(AUTO_REFRESH_STORAGE_KEY)
    if (!saved) return
    const parsed = JSON.parse(saved) as { enabled?: boolean; interval_seconds?: number }
    autoRefreshEnabled.value = parsed.enabled === true
    const interval = Number(parsed.interval_seconds)
    if (autoRefreshIntervals.includes(interval as any)) {
      autoRefreshIntervalSeconds.value = interval as any
    }
  } catch (e) {
    console.error('Failed to load saved auto refresh settings:', e)
  }
}

const saveAutoRefreshToStorage = () => {
  try {
    localStorage.setItem(
      AUTO_REFRESH_STORAGE_KEY,
      JSON.stringify({
        enabled: autoRefreshEnabled.value,
        interval_seconds: autoRefreshIntervalSeconds.value
      })
    )
  } catch (e) {
    console.error('Failed to save auto refresh settings:', e)
  }
}

if (typeof window !== 'undefined') {
  loadSavedColumns()
  loadSavedAutoRefresh()
}

const setAutoRefreshEnabled = (enabled: boolean) => {
  autoRefreshEnabled.value = enabled
  saveAutoRefreshToStorage()
  if (enabled) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
    autoRefreshCountdown.value = 0
  }
}

const getAutoRefreshCountdown = () => autoRefreshCountdown.value

const setAutoRefreshInterval = (seconds: number) => {
  if (!autoRefreshIntervals.includes(seconds as (typeof autoRefreshIntervals)[number])) return
  autoRefreshIntervalSeconds.value = seconds as (typeof autoRefreshIntervals)[number]
  saveAutoRefreshToStorage()
  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = seconds
  }
}

const toggleColumn = (key: string) => {
  const wasHidden = hiddenColumns.has(key)
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  saveColumnsToStorage()
  if ((key === 'today_stats' || key === 'usage') && wasHidden) {
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to load account today stats after showing column:', error)
    })
  }
  if (key === 'cache_rate' && wasHidden) {
    refreshCacheStats({ force: true }).catch((error) => {
      console.error('Failed to load account cache stats after showing column:', error)
    })
  }
  if (key === 'scheduler_score') {
    // The server only returns scheduler scores when this column is visible, so reload the current page immediately.
    syncAccountListDerivedParams()
    load().catch((error) => {
      console.error('Failed to reload accounts after toggling scheduler score column:', error)
    })
  }
}

const isColumnVisible = (key: string) => !hiddenColumns.has(key)
// The usage column repeats today's numbers only while the dedicated column is hidden; never both.
const todayStatsInUsage = computed(() => hiddenColumns.has('today_stats'))
const shouldIncludeSchedulerScore = () => isColumnVisible('scheduler_score')
const syncAccountListDerivedParams = () => {
  // Keep every load path, including auto-refresh and sorting, aligned with the current column visibility.
  const requestParams = params as any
  requestParams.include_scheduler_score = shouldIncludeSchedulerScore() ? '1' : '0'
}

const lastLoadedSearch = ref('')
const subsiteSelfOperatedMatch = ref<AdminSelfOperatedAccount | null>(null)
let subsiteLookupSeq = 0

const {
  items: accounts,
  loading,
  params,
  pagination,
  load: baseLoad,
  reload: baseReload,
  handlePageChange: baseHandlePageChange,
  handlePageSizeChange: baseHandlePageSizeChange
} = useTableLoader<AccountListItem, any>({
  fetchFn: async (page, pageSize, queryParams, options) => {
    const submittedSearch = String(queryParams?.search ?? '').trim()
    const res = await adminAPI.accounts.list(page, pageSize, queryParams, options)
    lastLoadedSearch.value = submittedSearch
    return res
  },
  initialParams: {
    platform: '',
    type: '',
    status: '',
    privacy_mode: '',
    group: '',
    search: '',
    lite: '1',
    include_scheduler_score: shouldIncludeSchedulerScore() ? '1' : '0',
    sort_by: sortState.sort_by,
    sort_order: sortState.sort_order
  }
})

interface AdminAccountsInitCache {
  items: AccountListItem[]
  total: number
  pages: number
  pageSize: number
  sortBy: string
  sortOrder: AccountSortOrder
  includeSchedulerScore?: string
}

const ACCOUNTS_CACHE_KEY = 'admin:accounts:init'
const hasLoadedOnce = ref(false)
const initialSilentRefresh = ref(false)

const cachedInitialAccounts = getViewCache<AdminAccountsInitCache>(ACCOUNTS_CACHE_KEY)
if (
  cachedInitialAccounts &&
  cachedInitialAccounts.pageSize === pagination.page_size &&
  cachedInitialAccounts.sortBy === sortState.sort_by &&
  cachedInitialAccounts.sortOrder === sortState.sort_order &&
  (cachedInitialAccounts.includeSchedulerScore ?? '0') === (shouldIncludeSchedulerScore() ? '1' : '0')
) {
  accounts.value = cachedInitialAccounts.items
  pagination.total = cachedInitialAccounts.total
  pagination.pages = cachedInitialAccounts.pages
  hasLoadedOnce.value = true
}

const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || accounts.value.length > 0
})

const isDefaultAccountsQuery = () => (
  pagination.page === 1 &&
  !params.platform &&
  !params.type &&
  !params.status &&
  !params.privacy_mode &&
  !params.group &&
  !params.search &&
  !(params as Record<string, unknown>).upstream_host &&
  !(params as Record<string, unknown>).has_upstream_balance
)

const persistAccountsCache = (cacheGen: number) => {
  if (!isDefaultAccountsQuery() || !isViewCacheGenerationCurrent(cacheGen)) return
  setViewCache<AdminAccountsInitCache>(ACCOUNTS_CACHE_KEY, {
    items: accounts.value,
    total: pagination.total,
    pages: pagination.pages,
    pageSize: pagination.page_size,
    sortBy: sortState.sort_by,
    sortOrder: sortState.sort_order,
    includeSchedulerScore: shouldIncludeSchedulerScore() ? '1' : '0'
  }, { generation: cacheGen })
}

const customUsageAccount = ref<AccountListItem | null>(null)
// The balance query configuration still lives in the account action menu, so
// the modal keeps its saved toast. The list column it used to render is gone:
// the upstream balance column already shows the same upstream read.
const handleCustomUsageSaved = () => {
  appStore.showSuccess(t('admin.accounts.customUsage.saved'))
}

const {
  selectedSet,
  selectedIds: selIds,
  allVisibleSelected,
  isSelected,
  setSelectedIds,
  select,
  deselect,
  toggle: toggleSel,
  clear: clearSelectedIds,
  removeMany: removeSelectedAccounts,
  toggleVisible,
  selectVisible: selectCurrentPage,
  batchUpdate
} = useTableSelection<AccountListItem>({
  rows: accounts,
  getId: (account) => account.id
})

const selectingAllResults = ref(false)
const selectedAllResultIDs = ref<Set<number> | null>(null)
const selectionRequestVersion = ref(0)
const allResultsSelected = computed(() => {
  const snapshot = selectedAllResultIDs.value
  if (!snapshot || snapshot.size === 0 || snapshot.size !== selectedSet.value.size) return false
  return Array.from(snapshot).every(id => selectedSet.value.has(id))
})

const clearSelection = () => {
  selectionRequestVersion.value++
  selectingAllResults.value = false
  selectedAllResultIDs.value = null
  clearSelectedIds()
}

const selectPage = () => {
  selectCurrentPage()
}

const swipeVirtualContext: SwipeSelectVirtualContext = {
  getVirtualizer: () => dataTableRef.value?.virtualizer ?? null,
  getSortedData: () => dataTableRef.value?.sortedData ?? accounts.value,
  getRowId: (row: any) => row.id,
}

useSwipeSelect(accountTableRef, {
  isSelected,
  select,
  deselect,
  batchUpdate
}, swipeVirtualContext)

const resetAutoRefreshCache = () => {
  autoRefreshETag.value = null
  upstreamBillingRateETag.value = null
  if (upstreamBillingRateAbortController) {
    upstreamBillingRateAbortController.abort()
    upstreamBillingRateAbortController = null
    upstreamBillingRateRefreshing.value = false
  }
}

// Monotonic list epoch. Every explicit load and local row mutation bumps it so
// background auto-refresh responses started earlier are dropped, not merged.
let listMutationEpoch = 0
const bumpListMutationEpoch = () => {
  listMutationEpoch += 1
}

type AccountLoadOptions = {
  refreshTodayStats?: boolean
}

const refreshTimerSummariesBatch = async () => {
  if (!canViewSchedulableTimers.value) return
  const accountIDs = accounts.value.map(account => account.id)
  const reqSeq = ++timerSummariesReqSeq.value
  if (accountIDs.length === 0) {
    timerSummariesByAccountId.value = {}
    return
  }

  const revisionSnapshot = new Map<number, number>()
  for (const accountID of accountIDs) {
    revisionSnapshot.set(accountID, timerSummaryRevisionByAccountId.get(accountID) ?? 0)
  }

  try {
    const merged: Record<string, TimerSummary> = {}
    for (let offset = 0; offset < accountIDs.length; offset += 200) {
      const chunk = accountIDs.slice(offset, offset + 200)
      const result = await schedulableTimersAPI.batchSummary(chunk)
      if (reqSeq !== timerSummariesReqSeq.value) return
      Object.assign(merged, result.summaries ?? {})
    }
    if (reqSeq !== timerSummariesReqSeq.value) return
    const nextSummaries: Record<string, TimerSummary> = {}
    for (const accountID of accountIDs) {
      const key = String(accountID)
      if ((timerSummaryRevisionByAccountId.get(accountID) ?? 0) !== revisionSnapshot.get(accountID)) {
        const current = timerSummariesByAccountId.value[key]
        if (current) nextSummaries[key] = current
        continue
      }
      const summary = merged[key] ?? {
        account_id: accountID,
        has_schedule: false,
        pending: [],
        recurring: null
      }
      nextSummaries[key] = summary
      timerScheduleState.set(accountID, summary.has_schedule)
    }
    timerSummariesByAccountId.value = nextSummaries
  } catch (error) {
    if (reqSeq !== timerSummariesReqSeq.value) return
    for (const accountID of accountIDs) {
      if ((timerSummaryRevisionByAccountId.get(accountID) ?? 0) !== revisionSnapshot.get(accountID)) {
        continue
      }
      if (timerScheduleState.get(accountID) === false) {
        timerScheduleState.delete(accountID)
      }
    }
    const status = (error as { status?: number; response?: { status?: number } })?.status
      ?? (error as { response?: { status?: number } })?.response?.status
    if (!isSilentStepUpReadError(error) && status !== 403) {
      console.error('Failed to load account schedulable timer summaries:', error)
    }
  }
}

const load = async (options: AccountLoadOptions = {}) => {
  clearPendingReloadDebounce()
  const requestParams = params as any
  const cacheGen = getViewCacheGeneration()
  bumpListMutationEpoch()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  requestParams.lite = '1'
  await baseLoad()
  if (!isViewCacheGenerationCurrent(cacheGen)) return
  hasLoadedOnce.value = true
  persistAccountsCache(cacheGen)
  await Promise.all([
    options.refreshTodayStats !== false ? refreshTodayStatsBatch() : Promise.resolve(),
    refreshCacheStats(),
    refreshTimerSummariesBatch(),
    refreshUpstreamHostCatalog()
  ])
}

const runReload = async (options: { refreshUpstreamHosts?: boolean } = {}) => {
  clearPendingReloadDebounce()
  invalidateViewCache('admin:accounts')
  invalidateViewCache('admin:dashboard:init')
  const cacheGen = getViewCacheGeneration()
  bumpListMutationEpoch()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  await baseReload()
  if (!isViewCacheGenerationCurrent(cacheGen)) return
  hasLoadedOnce.value = true
  persistAccountsCache(cacheGen)
  await Promise.all([
    refreshTodayStatsBatch(),
    refreshCacheStats({ force: true }),
    refreshTimerSummariesBatch(),
    options.refreshUpstreamHosts !== false ? refreshUpstreamHostCatalog({ force: true }) : Promise.resolve()
  ])
}

const reload = async () => runReload({ refreshUpstreamHosts: true })

const buildUpstreamBillingRateFilters = () => {
  const rawParams = toRaw(params) as Record<string, unknown>
  const upstreamHost = typeof rawParams.upstream_host === 'string' ? rawParams.upstream_host : ''
  const hasUpstreamBalance = Boolean(rawParams.has_upstream_balance)
  return {
    platform: typeof rawParams.platform === 'string' ? rawParams.platform : '',
    type: typeof rawParams.type === 'string' ? rawParams.type : '',
    status: typeof rawParams.status === 'string' ? rawParams.status : '',
    group: typeof rawParams.group === 'string' ? rawParams.group : '',
    search: typeof rawParams.search === 'string' ? rawParams.search : '',
    privacy_mode: typeof rawParams.privacy_mode === 'string' ? rawParams.privacy_mode : '',
    ...(upstreamHost ? { upstream_host: upstreamHost } : {}),
    ...(hasUpstreamBalance ? { has_upstream_balance: true } : {}),
    sort_by: sortState.sort_by,
    sort_order: sortState.sort_order
  }
}

const sameAccountIDOrder = (left: number[], right: number[]) =>
  left.length === right.length && left.every((id, index) => id === right[index])

const upstreamBillingRateContextKey = () => JSON.stringify({
  page: pagination.page,
  pageSize: pagination.page_size,
  filters: buildUpstreamBillingRateFilters()
})

const applyUpstreamBillingRateSnapshots = async (
  result: NonNullable<Awaited<ReturnType<typeof adminAPI.accounts.getUpstreamBillingRatesWithEtag>>['data']>
) => {
  const nextIDs = result.items.map(item => item.account_id)
  const currentIDs = accounts.value.map(account => account.id)

  // The compact response cannot fill a row that crossed a page boundary.
  // Only that case needs the expensive, full account-list request.
  if (result.total !== pagination.total || !sameAccountIDOrder(nextIDs, currentIDs)) {
    silentReconciling.value = true
    try {
      await load({ refreshTodayStats: false })
    } catch (error) {
      console.error('Failed to reconcile upstream billing sort:', error)
    } finally {
      silentReconciling.value = false
    }
    return
  }

  const itemsByID = new Map(result.items.map(item => [item.account_id, item]))
  let changed = false
  const nextAccounts = accounts.value.map(account => {
    const item = itemsByID.get(account.id)
    if (!item) return account
    const itemExt = item as typeof item & {
      schedulable?: boolean
      balance_pause?: UpstreamBalancePause | null
      rate_guard_pause?: UpstreamRateGuardPause | null
    }
    const nextSnapshot = itemExt.snapshot ?? null
    const previousSnapshot = account.extra?.upstream_billing_probe ?? null
    const nextAlertState = itemExt.balance_alert_state ?? null
    const previousAlertState = account.extra?.upstream_balance_alert_state ?? null
    const hasSchedulable = typeof itemExt.schedulable === 'boolean'
    const schedulableChanged = hasSchedulable && account.schedulable !== itemExt.schedulable
    const syncBalancePause = hasSchedulable || 'balance_pause' in itemExt
    const nextBalancePause = syncBalancePause ? (itemExt.balance_pause ?? null) : (account.extra?.upstream_balance_pause ?? null)
    const previousBalancePause = account.extra?.upstream_balance_pause ?? null
    const syncRateGuardPause = hasSchedulable || 'rate_guard_pause' in itemExt
    const nextRateGuardPause = syncRateGuardPause ? (itemExt.rate_guard_pause ?? null) : (account.extra?.upstream_rate_guard_pause ?? null)
    const previousRateGuardPause = account.extra?.upstream_rate_guard_pause ?? null
    const snapshotChanged = JSON.stringify(previousSnapshot) !== JSON.stringify(nextSnapshot)
    const alertStateChanged = JSON.stringify(previousAlertState) !== JSON.stringify(nextAlertState)
    const balancePauseChanged = syncBalancePause && JSON.stringify(previousBalancePause) !== JSON.stringify(nextBalancePause)
    const rateGuardPauseChanged = syncRateGuardPause && JSON.stringify(previousRateGuardPause) !== JSON.stringify(nextRateGuardPause)
    if (!snapshotChanged && !alertStateChanged && !schedulableChanged && !balancePauseChanged && !rateGuardPauseChanged) return account

    const nextExtra = { ...(account.extra ?? {}) }
    if (nextSnapshot) nextExtra.upstream_billing_probe = nextSnapshot
    else delete nextExtra.upstream_billing_probe
    if (nextAlertState) nextExtra.upstream_balance_alert_state = nextAlertState
    else delete nextExtra.upstream_balance_alert_state
    if (syncBalancePause) {
      if (nextBalancePause) nextExtra.upstream_balance_pause = nextBalancePause
      else delete nextExtra.upstream_balance_pause
    }
    if (syncRateGuardPause) {
      if (nextRateGuardPause) nextExtra.upstream_rate_guard_pause = nextRateGuardPause
      else delete nextExtra.upstream_rate_guard_pause
    }
    const nextAccount = {
      ...account,
      ...(hasSchedulable ? { schedulable: itemExt.schedulable! } : {}),
      ...(snapshotChanged && typeof nextSnapshot?.synced_rate_multiplier === 'number'
        ? { rate_multiplier: nextSnapshot.synced_rate_multiplier }
        : {}),
      extra: nextExtra
    }
    syncAccountRefs(nextAccount)
    changed = true
    return nextAccount
  })

  if (changed) {
    accounts.value = nextAccounts
    upstreamBillingNow.value = Date.now()
  }
}

const refreshUpstreamBillingRates = async (force = false) => {
  if (typeof adminAPI.accounts.getUpstreamBillingRatesWithEtag !== 'function') return
  if (loading.value || accounts.value.length === 0) return
  if (force) {
    if (upstreamBillingRateAbortController) {
      upstreamBillingRateAbortController.abort()
      upstreamBillingRateAbortController = null
      upstreamBillingRateRefreshing.value = false
    }
  } else if (
    upstreamBillingRateRefreshing.value ||
    probingUpstreamBilling.size > 0 ||
    isAnyModalOpen.value ||
    menu.show ||
    showAccountToolsDropdown.value ||
    showColumnsDropdown.value ||
    showAutoRefreshDropdown.value ||
    (typeof document !== 'undefined' && document.hidden)
  ) return

  const requestEpoch = listMutationEpoch
  const controller = new AbortController()
  upstreamBillingRateAbortController = controller
  upstreamBillingRateRefreshing.value = true
  try {
    syncAccountListDerivedParams()
    const requestContextKey = upstreamBillingRateContextKey()
    const result = await adminAPI.accounts.getUpstreamBillingRatesWithEtag(
      pagination.page,
      pagination.page_size,
      buildUpstreamBillingRateFilters(),
      { etag: force ? null : upstreamBillingRateETag.value, signal: controller.signal }
    )
    if (
      controller.signal.aborted ||
      requestEpoch !== listMutationEpoch ||
      loading.value ||
      requestContextKey !== upstreamBillingRateContextKey()
    ) return
    if (result.etag) upstreamBillingRateETag.value = result.etag
    if (!result.notModified && result.data) await applyUpstreamBillingRateSnapshots(result.data)
  } catch (error) {
    const refreshError = error as { name?: string; code?: string }
    if (refreshError.name !== 'AbortError' && refreshError.name !== 'CanceledError' && refreshError.code !== 'ERR_CANCELED') {
      console.error('Failed to refresh upstream billing rates:', error)
    }
  } finally {
    if (upstreamBillingRateAbortController === controller) {
      upstreamBillingRateAbortController = null
      upstreamBillingRateRefreshing.value = false
    }
  }
}

useIntervalFn(() => { void refreshUpstreamBillingRates() }, 5 * 60_000, { immediate: true, immediateCallback: false })

let reloadDebounceTimer: ReturnType<typeof setTimeout> | null = null
const clearPendingReloadDebounce = () => {
  if (reloadDebounceTimer !== null) {
    clearTimeout(reloadDebounceTimer)
    reloadDebounceTimer = null
  }
}

const debouncedReload = () => {
  bumpListMutationEpoch()
  clearSelection()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  clearPendingReloadDebounce()
  reloadDebounceTimer = setTimeout(() => {
    reloadDebounceTimer = null
    void baseReload()
  }, 300)
}

const handleImmediateSearch = (value?: unknown) => {
  if (typeof value === 'string' && params.search !== value) {
    params.search = value
  }
  clearPendingReloadDebounce()
  bumpListMutationEpoch()
  clearSelection()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  void baseReload()
}

const lookupSubsiteSelfOperatedAccount = async () => {
  if (loading.value || accounts.value.length > 0 || !hasLoadedOnce.value) {
    subsiteLookupSeq += 1
    subsiteSelfOperatedMatch.value = null
    return
  }
  const parsedId = parsePositiveSearchId(lastLoadedSearch.value)
  if (parsedId === null || parsedId !== parsePositiveSearchId(params.search)) {
    subsiteLookupSeq += 1
    subsiteSelfOperatedMatch.value = null
    return
  }
  const canCheckSubsite = Boolean(authStore.isAdmin && !authStore.isAdminObserver && appStore.subsiteEnabled)
  if (!canCheckSubsite || typeof adminAPI.subsites?.listSelfOperatedAccounts !== 'function') {
    subsiteLookupSeq += 1
    subsiteSelfOperatedMatch.value = null
    return
  }
  if (subsiteSelfOperatedMatch.value?.id === parsedId) return

  const seq = ++subsiteLookupSeq
  subsiteSelfOperatedMatch.value = null
  try {
    const res = await adminAPI.subsites.listSelfOperatedAccounts(
      { page: 1, page_size: 5, search: String(parsedId) },
      SILENT_STEP_UP
    )
    if (seq !== subsiteLookupSeq) return
    subsiteSelfOperatedMatch.value = (res?.items ?? []).find((item) => item.id === parsedId) ?? null
  } catch {
    if (seq !== subsiteLookupSeq) return
    subsiteSelfOperatedMatch.value = null
  }
}

const goToSubsiteSelfOperatedAccount = (match: AdminSelfOperatedAccount | null) => {
  if (!match) return
  void router.push({
    path: '/admin/subsites',
    query: {
      tab: 'self-operated',
      subtab: 'accounts',
      search: String(match.id)
    }
  })
}

watch(
  () => params.search,
  (nextSearch) => {
    if (subsiteSelfOperatedMatch.value && parsePositiveSearchId(nextSearch) !== subsiteSelfOperatedMatch.value.id) {
      subsiteLookupSeq += 1
      subsiteSelfOperatedMatch.value = null
    }
  }
)

watch(
  [() => accounts.value.length, () => loading.value, lastLoadedSearch, () => hasLoadedOnce.value],
  () => {
    void lookupSubsiteSelfOperatedAccount()
  }
)

const handlePageChange = (page: number) => {
  bumpListMutationEpoch()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageChange(page)
}

const handlePageSizeChange = (size: number) => {
  bumpListMutationEpoch()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageSizeChange(size)
}

const handleSort = (key: string, order: AccountSortOrder) => {
  sortState.sort_by = key
  sortState.sort_order = order
  const requestParams = params as any
  requestParams.sort_by = key
  requestParams.sort_order = order
  syncAccountListDerivedParams()
  pagination.page = 1
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  load()
}

watch(loading, (isLoading, wasLoading) => {
  if (wasLoading && !isLoading) {
    upstreamBillingNow.value = Date.now()
  }
  if (wasLoading && !isLoading && pendingTodayStatsRefresh.value) {
    pendingTodayStatsRefresh.value = false
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to refresh account today stats after table load:', error)
    })
    refreshCacheStats().catch((error) => {
      console.error('Failed to refresh account cache stats after table load:', error)
    })
    refreshTimerSummariesBatch().catch((error) => {
      console.error('Failed to refresh account schedulable timer summaries after table load:', error)
    })
    refreshUpstreamHostCatalog().catch((error) => {
      console.error('Failed to refresh account upstream host catalog after table load:', error)
    })
  }
})

watch(accounts, (rows) => {
  const visibleIDs = new Set(rows.map((row) => String(row.id)))
  usageBatchByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchErrorByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchErrorByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchLoadingByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchLoadingByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchRequestTokenByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchRequestTokenByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  timerSummariesByAccountId.value = Object.fromEntries(
    Object.entries(timerSummariesByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
})

const isAnyModalOpen = computed(() => {
  return (
    showCreate.value ||
    showEdit.value ||
    showSync.value ||
    showImportData.value ||
    showExportDataDialog.value ||
    showBulkEdit.value ||
    showTempUnsched.value ||
    showDeleteDialog.value ||
    showReAuth.value ||
    showTest.value ||
    showBatchTest.value ||
    showStats.value ||
    showSchedulePanel.value ||
    showErrorPassthrough.value ||
    showTLSFingerprintProfiles.value ||
    showBalanceAlert.value
  )
})

const enterAutoRefreshSilentWindow = () => {
  autoRefreshSilentUntil.value = Date.now() + AUTO_REFRESH_SILENT_WINDOW_MS
  autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
}

const inAutoRefreshSilentWindow = () => {
  return Date.now() < autoRefreshSilentUntil.value
}

const buildUpstreamBillingRefreshKey = (row: Account) => {
  const probe = row.extra?.upstream_billing_probe as (UpstreamBillingProbeSnapshot & { error_code?: string }) | undefined
  const bal = probe?.balance as (NonNullable<UpstreamBillingProbeSnapshot['balance']> & { retry_count?: number }) | undefined
  const alertState = row.extra?.upstream_balance_alert_state
  const balPause = row.extra?.upstream_balance_pause
  const ratePause = row.extra?.upstream_rate_guard_pause
  return [
    row.rate_multiplier ?? '',
    probe?.status ?? '',
    probe?.received_at ?? '',
    probe?.last_attempt_at ?? '',
    probe?.error_code ?? probe?.last_error ?? '',
    probe?.synced_rate_multiplier ?? '',
    probe?.rate_sync_rejected_reason ?? '',
    bal?.status ?? '',
    bal?.received_at ?? '',
    bal?.last_attempt_at ?? '',
    bal?.last_error ?? '',
    bal?.retry_count ?? '',
    bal?.data?.remaining ?? '',
    bal?.data?.wallet_balance ?? '',
    alertState?.alerting ?? '',
    alertState?.last_notified_at ?? '',
    balPause?.at ?? '',
    ratePause?.at ?? ''
  ].join('|')
}

const shouldReplaceAutoRefreshRow = (current: Account, next: Account) => {
  return (
    current.updated_at !== next.updated_at ||
    current.current_concurrency !== next.current_concurrency ||
    current.current_window_cost !== next.current_window_cost ||
    current.active_sessions !== next.active_sessions ||
    current.schedulable !== next.schedulable ||
    current.status !== next.status ||
    current.rate_limit_reset_at !== next.rate_limit_reset_at ||
    current.overload_until !== next.overload_until ||
    current.temp_unschedulable_until !== next.temp_unschedulable_until ||
    buildOpenAIUsageRefreshKey(current) !== buildOpenAIUsageRefreshKey(next) ||
    buildGrokUsageRefreshKey(current) !== buildGrokUsageRefreshKey(next) ||
    buildUpstreamBillingRefreshKey(current) !== buildUpstreamBillingRefreshKey(next)
  )
}

const syncAccountRefs = (nextAccount: Account) => {
  if (edAcc.value?.id === nextAccount.id) edAcc.value = nextAccount
  if (reAuthAcc.value?.id === nextAccount.id) reAuthAcc.value = nextAccount
  if (tempUnschedAcc.value?.id === nextAccount.id) tempUnschedAcc.value = nextAccount
  if (deletingAcc.value?.id === nextAccount.id) deletingAcc.value = nextAccount
  if (menu.acc?.id === nextAccount.id) menu.acc = nextAccount
}

const mergeAccountsIncrementally = (nextRows: Account[]) => {
  const currentRows = accounts.value
  const currentByID = new Map(currentRows.map(row => [row.id, row]))
  let changed = nextRows.length !== currentRows.length
  const mergedRows = nextRows.map((nextRow) => {
    const currentRow = currentByID.get(nextRow.id)
    if (!currentRow) {
      changed = true
      return nextRow
    }
    if (shouldReplaceAutoRefreshRow(currentRow, nextRow)) {
      changed = true
      syncAccountRefs(nextRow)
      return nextRow
    }
    return currentRow
  })
  if (!changed) {
    for (let i = 0; i < mergedRows.length; i += 1) {
      if (mergedRows[i].id !== currentRows[i]?.id) {
        changed = true
        break
      }
    }
  }
  if (changed) {
    accounts.value = mergedRows
  }
}

const refreshAccountsIncrementally = async () => {
  if (autoRefreshFetching.value) return
  syncAccountListDerivedParams()
  autoRefreshFetching.value = true
  // A delete / schedulable toggle / explicit reload that lands while this
  // request is in flight makes its snapshot stale: merging it would bring a
  // deleted row back (#878) or flip a switch back to its old value (#873).
  const requestEpoch = listMutationEpoch
  try {
    const result = await adminAPI.accounts.listWithEtag(
      pagination.page,
      pagination.page_size,
      toRaw(params) as {
        platform?: string
        type?: string
        status?: string
        privacy_mode?: string
        group?: string
        search?: string
        sort_by?: string
        sort_order?: AccountSortOrder

      },
      { etag: autoRefreshETag.value }
    )

    if (requestEpoch !== listMutationEpoch || loading.value) return
    if (result.etag) {
      autoRefreshETag.value = result.etag
    }
    if (!result.notModified && result.data) {
      pagination.total = result.data.total || 0
      pagination.pages = result.data.pages || 0
      mergeAccountsIncrementally(result.data.items || [])
      hasPendingListSync.value = false
    }
    upstreamBillingNow.value = Date.now()

    await Promise.all([refreshTodayStatsBatch(), refreshCacheStats(), refreshTimerSummariesBatch()])
  } catch (error) {
    console.error('Auto refresh failed:', error)
  } finally {
    autoRefreshFetching.value = false
  }
}

const handleManualRefresh = async () => {
  await Promise.all([load(), loadUpstreamBillingProbeGlobalState()])
  // Force usage cells to refetch /usage on explicit user refresh.
  usageManualRefreshToken.value += 1
}

const loadUpstreamBillingProbeGlobalState = async () => {
  try {
    const settings = await adminAPI.accounts.getUpstreamBillingProbeSettings()
    upstreamBillingProbeGloballyEnabled.value = settings.enabled
  } catch (error) {
    console.error('Failed to load upstream billing probe settings:', error)
  }
}

const closeAccountToolsDropdown = () => {
  showAccountToolsDropdown.value = false
}

const openSyncFromCrs = () => {
  closeAccountToolsDropdown()
  showSync.value = true
}

const openUpstreamOpsImport = () => {
  closeAccountToolsDropdown()
  void router.push({ name: 'AdminAccountsUpstreamOps' })
}

const openImportData = () => {
  closeAccountToolsDropdown()
  showImportData.value = true
}

const openExportDataDialogFromMenu = () => {
  closeAccountToolsDropdown()
  openExportDataDialog()
}

const openErrorPassthrough = () => {
  closeAccountToolsDropdown()
  showErrorPassthrough.value = true
}

const openTLSFingerprintProfiles = () => {
  closeAccountToolsDropdown()
  showTLSFingerprintProfiles.value = true
}

const loadBalanceAlertSettings = async () => {
  try {
    const s = await adminAPI.settings.getSettings()
    balanceAlertSettings.value = {
      enabled: s.balance_low_notify_enabled ?? false,
      threshold: s.balance_low_notify_threshold ?? 5,
      rechargeUrl: s.balance_low_notify_recharge_url ?? '',
    }
  } catch (e) {
    console.error('Failed to load balance alert settings:', e)
  }
}

const openBalanceAlert = async () => {
  closeAccountToolsDropdown()
  await loadBalanceAlertSettings()
  showBalanceAlert.value = true
}

const syncPendingListChanges = async () => {
  hasPendingListSync.value = false
  await load()
  // Keep behavior consistent with manual refresh.
  usageManualRefreshToken.value += 1
}

const { pause: pauseAutoRefresh, resume: resumeAutoRefresh } = useIntervalFn(
  async () => {
    if (!autoRefreshEnabled.value) return
    if (document.hidden) return
    if (loading.value || autoRefreshFetching.value) return
    if (isAnyModalOpen.value) return
    if (menu.show || showAccountToolsDropdown.value || showColumnsDropdown.value || showAutoRefreshDropdown.value) return
    if (inAutoRefreshSilentWindow()) {
      autoRefreshCountdown.value = Math.max(
        0,
        Math.ceil((autoRefreshSilentUntil.value - Date.now()) / 1000)
      )
      return
    }

    if (autoRefreshCountdown.value <= 0) {
      autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
      await refreshAccountsIncrementally()
      return
    }

    autoRefreshCountdown.value -= 1
  },
  1000,
  { immediate: false }
)

const GROK_QUOTA_SIGNAL_MAX_AGE_MS = 24 * 60 * 60 * 1000
const GROK_QUOTA_SIGNAL_MAX_FUTURE_SKEW_MS = 5 * 60 * 1000

function firstNonBlankString(...values: unknown[]): string | undefined {
  return values.find((value): value is string => (
    typeof value === 'string' && value.trim().length > 0
  ))
}

function normalizeGrokPlanKey(value: unknown): string {
  if (typeof value !== 'string') return ''
  return value
    .trim()
    .toLowerCase()
    .replace(/[\s_-]+/g, '')
}

function grokPersistedQuotaSnapshot(extra: Record<string, any>): Record<string, any> | undefined {
  const usage = extra.grok_usage_snapshot
  if (usage && typeof usage === 'object' && !Array.isArray(usage)) {
    return usage as Record<string, any>
  }
  const legacy = extra.grok_quota_snapshot
  if (legacy && typeof legacy === 'object' && !Array.isArray(legacy)) {
    return legacy as Record<string, any>
  }
  return undefined
}

function isGrokQuotaTimestampFresh(raw: unknown): boolean {
  const value = String(raw || '').trim()
  if (!value) return false
  const observedAt = Date.parse(value)
  if (!Number.isFinite(observedAt)) return false
  const age = Date.now() - observedAt
  return age <= GROK_QUOTA_SIGNAL_MAX_AGE_MS && age >= -GROK_QUOTA_SIGNAL_MAX_FUTURE_SKEW_MS
}

function isGrok45ResponsesQuotaModel(model: unknown): boolean {
  const value = String(model || '')
    .trim()
    .toLowerCase()
    .replace(/^(x-ai|xai)\//, '')
  return value === 'grok-4.5' || value.startsWith('grok-4.5-')
}

function grokQuotaLooksHeavy(snapshot: Record<string, any> | undefined): boolean {
  const req = Number(snapshot?.requests?.limit ?? 0)
  const tok = Number(snapshot?.tokens?.limit ?? 0)
  return req >= 8300 || tok >= 53_000_000
}

function grok45ResponsesPlanIsHeavy(snapshot: Record<string, any> | undefined): boolean {
  if (!snapshot) return false
  const hint = normalizeGrokPlanKey(snapshot.plan_from_45_responses)
  if (hint === 'supergrokheavy' && isGrokQuotaTimestampFresh(snapshot.plan_from_45_responses_at)) {
    return true
  }
  const observedAt = snapshot.last_headers_seen_at || snapshot.updated_at
  return (
    isGrok45ResponsesQuotaModel(snapshot.model) &&
    isGrokQuotaTimestampFresh(observedAt) &&
    grokQuotaLooksHeavy(snapshot)
  )
}

// JWT / unambiguous credentials outrank snapshots. SuperGrokPro is ambiguous
// (covers SuperGrok and Heavy). 8300/53M only upgrades when the window came
// from grok-4.5 Responses (or a carried 4.5 hint).
function getAccountPlanType(row: any): string | undefined {
  if (!row) return undefined
  if (row.platform === 'grok') {
    const extra = (row.extra || {}) as Record<string, any>
    const billing = extra.grok_billing_snapshot as Record<string, any> | undefined
    const usage = extra.grok_usage_snapshot as Record<string, any> | undefined
    const legacyQuota = extra.grok_quota_snapshot as Record<string, any> | undefined
    const quota = grokPersistedQuotaSnapshot(extra)
    const cred = firstNonBlankString(row.credentials?.subscription_tier)
    const credKey = normalizeGrokPlanKey(cred)
    if (credKey && credKey !== 'supergrokpro') {
      return cred
    }
    if (
      grok45ResponsesPlanIsHeavy(quota) &&
      (credKey === 'supergrokpro' ||
        normalizeGrokPlanKey(billing?.plan) === 'supergrok' ||
        normalizeGrokPlanKey(billing?.plan) === 'supergrokpro')
    ) {
      return 'SuperGrok Heavy'
    }
    if (credKey === 'supergrokpro') {
      return firstNonBlankString(billing?.plan) || 'SuperGrok'
    }
    return firstNonBlankString(
      billing?.plan,
      usage?.subscription_tier,
      legacyQuota?.subscription_tier,
      extra.subscription_tier,
      row.credentials?.plan_type,
      row.parent_plan_type
    )
  }
  return firstNonBlankString(row.credentials?.plan_type, row.parent_plan_type)
}

function getOpenAIAuthMode(row: any): string | undefined {
  if (!row || row.platform !== 'openai' || row.type !== 'oauth') return undefined
  const authMode = row.credentials?.auth_mode
  return typeof authMode === 'string' && authMode.trim() ? authMode : undefined
}

// Antigravity 订阅等级辅助函数
function getAntigravityTierFromRow(row: any): string | null {
  if (row.platform !== 'antigravity') return null
  const extra = row.extra as Record<string, unknown> | undefined
  if (!extra) return null
  const lca = extra.load_code_assist as Record<string, unknown> | undefined
  if (!lca) return null
  const paid = lca.paidTier as Record<string, unknown> | undefined
  if (paid && typeof paid.id === 'string') return paid.id
  const current = lca.currentTier as Record<string, unknown> | undefined
  if (current && typeof current.id === 'string') return current.id
  return null
}

function getAntigravityTierLabel(row: any): string | null {
  const tier = getAntigravityTierFromRow(row)
  switch (tier) {
    case 'free-tier': return t('admin.accounts.tier.free')
    case 'g1-pro-tier': return t('admin.accounts.tier.pro')
    case 'g1-ultra-tier': return t('admin.accounts.tier.ultra')
    default: return null
  }
}

function getVendorFingerprintBadge(row: any): string {
  return normalizeVendorFingerprint(row?.extra?.upstream_vendor_fingerprint)
}

function getZeroOutputPolicyBadge(row: any): { label: string; className: string } | null {
  const policy = normalizeZeroOutputClientCancelPolicy(row?.extra?.zero_output_client_cancel_policy)
  if (!policy) return null
  if (policy === 'waive_always') {
    return {
      label: t('admin.accounts.zeroOutputBilling.policyShort.waive_always'),
      className: 'bg-emerald-50 text-emerald-700 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30',
    }
  }
  if (policy === 'bill_always') {
    return {
      label: t('admin.accounts.zeroOutputBilling.policyShort.bill_always'),
      className: 'bg-rose-50 text-rose-700 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30',
    }
  }
  return {
    label: t('admin.accounts.zeroOutputBilling.policyShort.bill_after_accepted'),
    className: 'bg-sky-50 text-sky-700 ring-sky-200 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30',
  }
}

// 账号显示邮箱:优先账号自身(extra/credentials),影子账号回退母账号 parent_email。
// 供名称单元格 v-if/标题/文本三处共用,避免同一回退链在模板里重复三次。
function accountDisplayEmail(row: any): string {
  return row.extra?.email_address || row.extra?.email || row.credentials?.email || row.parent_email || ''
}

function accountHomepageUrl(row: Account): string {
  if (row.type !== 'apikey' || typeof row.credentials?.base_url !== 'string') return ''
  const baseUrl = sanitizeUrl(row.credentials.base_url)
  return baseUrl ? new URL(baseUrl).origin : ''
}

type OpenAICompactBadgeState = 'active' | 'blocked' | 'auto'

function getOpenAICompactState(row: any): OpenAICompactBadgeState | null {
  if (row.platform !== 'openai' || (row.type !== 'oauth' && row.type !== 'apikey')) return null
  const extra = row.extra as Record<string, unknown> | undefined
  const mode = typeof extra?.openai_compact_mode === 'string' ? extra.openai_compact_mode : 'auto'
  if (mode === 'force_on') return 'active'
  if (mode === 'force_off') return 'blocked'
  if (typeof extra?.openai_compact_supported === 'boolean') {
    return extra.openai_compact_supported ? 'active' : 'blocked'
  }
  return 'auto'
}

function getOpenAICompactMeta(row: any): { label: string; className: string; dotClass: string } | null {
  const state = getOpenAICompactState(row)
  if (!state) return null
  switch (state) {
    case 'active':
      return {
        label: t('admin.accounts.openai.compactSupported'),
        className: 'text-emerald-600 dark:text-emerald-300',
        dotClass: 'bg-emerald-500 shadow-[0_0_0_2px_rgba(16,185,129,0.14)]'
      }
    case 'blocked':
      return {
        label: t('admin.accounts.openai.compactUnsupported'),
        className: 'text-rose-600 dark:text-rose-300',
        dotClass: 'bg-rose-500 shadow-[0_0_0_2px_rgba(244,63,94,0.14)]'
      }
    case 'auto':
      return {
        label: t('admin.accounts.openai.compactAuto'),
        className: 'text-slate-500 dark:text-slate-400',
        dotClass: 'bg-slate-300 dark:bg-slate-500'
      }
  }
}

function getOpenAICompactTitle(row: any): string {
  const extra = row.extra as Record<string, unknown> | undefined
  const checkedAt = typeof extra?.openai_compact_checked_at === 'string' ? extra.openai_compact_checked_at : ''
  const label = getOpenAICompactMeta(row)?.label || ''
  if (!checkedAt) return label
  return `${label} | ${t('admin.accounts.openai.compactLastChecked')}: ${formatDateTime(new Date(checkedAt))}`
}

function getAntigravityTierColor(row: any): BadgeProps['color'] {
  const tier = getAntigravityTierFromRow(row)
  switch (tier) {
    case 'g1-pro-tier': return 'info'
    case 'g1-ultra-tier': return 'primary'
    default: return 'neutral'
  }
}

// All available columns
const allColumns = computed(() => {
  const c: Array<{ key: string; label: string; sortable: boolean; class?: string }> = [
    { key: 'select', label: '', sortable: false },
    { key: 'name', label: t('admin.accounts.columns.name'), sortable: true },
    { key: 'id', label: t('admin.accounts.columns.id'), sortable: true },
    { key: 'platform_type', label: t('admin.accounts.columns.platformType'), sortable: false },
    { key: 'capacity', label: t('admin.accounts.columns.capacity'), sortable: false },
    { key: 'status', label: t('admin.accounts.columns.status'), sortable: true },
    { key: 'schedulable', label: t('admin.accounts.columns.schedulable'), sortable: true },
    { key: 'cache_rate', label: t('admin.accounts.columns.cacheRate'), sortable: false },
    { key: 'today_stats', label: t('admin.accounts.columns.todayStats'), sortable: false }
  ]
  if (!authStore.isSimpleMode) {
    c.push({ key: 'groups', label: t('admin.accounts.columns.groups'), sortable: false })
  }
  c.push({ key: 'usage', label: t('admin.accounts.columns.usageWindows'), sortable: false })
  c.push(
    { key: 'proxy', label: t('admin.accounts.columns.proxy'), sortable: false },
    { key: 'priority', label: t('admin.accounts.columns.priority'), sortable: true },
    { key: 'scheduler_score', label: t('admin.accounts.columns.schedulerScore'), sortable: false },
    { key: 'rate_multiplier', label: t('admin.accounts.columns.billingRateMultiplier'), sortable: true },
    { key: 'upstream_billing_rate', label: t('admin.accounts.columns.upstreamBillingRate'), sortable: true },
    { key: 'upstream_balance', label: t('admin.accounts.columns.upstreamBalance'), sortable: true, class: 'text-right' },
    { key: 'last_used_at', label: t('admin.accounts.columns.lastUsed'), sortable: true },
    { key: 'created_at', label: t('admin.accounts.columns.createdAt'), sortable: true },
    { key: 'expires_at', label: t('admin.accounts.columns.expiresAt'), sortable: true },
    { key: 'notes', label: t('admin.accounts.columns.notes'), sortable: false },
    { key: 'actions', label: t('admin.accounts.columns.actions'), sortable: false }
  )
  return c
})

// Columns that can be toggled (exclude select, name, and actions)
const toggleableColumns = computed(() =>
  allColumns.value.filter(col => col.key !== 'select' && col.key !== 'name' && col.key !== 'actions')
)

// Toolbar menus: the same actions as before, as Nuxt UI dropdown items.
// Toggles keep the menu open (the old popovers did too); actions close it.
const keepMenuOpen = (event: Event) => event.preventDefault()
const accountToolsMenuItems = computed<DropdownMenuItem[][]>(() => [
  [
    { type: 'label', label: t('admin.accounts.dataActions') },
    { label: t('admin.accounts.syncFromCrs'), icon: 'i-kubai-rotate-cw', onSelect: openSyncFromCrs },
    { label: t('admin.accounts.dataImport'), icon: 'i-kubai-upload', onSelect: openImportData },
    { label: t('admin.accounts.upstreamOpsImport'), icon: 'i-kubai-inbox', onSelect: openUpstreamOpsImport },
    {
      label: selIds.value.length ? t('admin.accounts.dataExportSelected') : t('admin.accounts.dataExport'),
      icon: 'i-kubai-download',
      slot: 'export',
      onSelect: openExportDataDialogFromMenu
    }
  ],
  [
    { type: 'label', label: t('admin.accounts.toolActions') },
    { label: t('admin.errorPassthrough.title'), icon: 'i-kubai-shield', onSelect: openErrorPassthrough },
    { label: t('admin.tlsFingerprintProfiles.title'), icon: 'i-kubai-lock', onSelect: openTLSFingerprintProfiles },
    { label: t('admin.accounts.balanceAlert.title'), icon: 'i-kubai-bell', onSelect: openBalanceAlert }
  ]
])
// "列显示" menu: one checkbox per optional column (persisted in localStorage).
const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  toggleableColumns.value.map((col) => ({
    type: 'checkbox' as const,
    label: col.label,
    checked: isColumnVisible(col.key),
    onUpdateChecked: () => toggleColumn(col.key),
    onSelect: keepMenuOpen
  }))
)

// Filtered columns based on visibility
const cols = computed(() =>
  allColumns.value.filter(col =>
    col.key === 'select' || col.key === 'name' || col.key === 'actions' || !hiddenColumns.has(col.key)
  )
)

// Hovering a row action fetches the full account once, so the click that opens the
// modal (edit / test / stats) does not wait on a round trip. One-shot: the entry is
// consumed by the action that uses it, and stale entries are dropped.
const ACCOUNT_DETAIL_PREFETCH_TTL = 30_000
const prefetchedAccountDetails = new Map<number, { at: number; account: Account }>()
const accountDetailInflight = new Map<number, Promise<Account>>()

const requestAccountDetail = (id: number): Promise<Account> => {
  const inflight = accountDetailInflight.get(id)
  if (inflight) return inflight
  const request = adminAPI.accounts.getById(id).finally(() => {
    accountDetailInflight.delete(id)
  })
  accountDetailInflight.set(id, request)
  return request
}

const takePrefetchedAccountDetail = (id: number): Account | null => {
  const entry = prefetchedAccountDetails.get(id)
  if (!entry) return null
  prefetchedAccountDetails.delete(id)
  return Date.now() - entry.at <= ACCOUNT_DETAIL_PREFETCH_TTL ? entry.account : null
}

// 鼠标扫过整列操作按钮时不应该每个都去拉详情：停在同一行 120ms 才算真的要打开。
let accountDetailPrefetchTimer: ReturnType<typeof setTimeout> | null = null
const scheduleAccountDetailPrefetch = (account: Pick<AccountListItem, 'id'>) => {
  if (typeof window === 'undefined') return
  if (accountDetailPrefetchTimer !== null) clearTimeout(accountDetailPrefetchTimer)
  accountDetailPrefetchTimer = setTimeout(() => {
    accountDetailPrefetchTimer = null
    prefetchAccountDetail(account)
  }, 120)
}

const prefetchAccountDetail = (account: Pick<AccountListItem, 'id'>) => {
  if (typeof window === 'undefined') return
  const entry = prefetchedAccountDetails.get(account.id)
  if (entry && Date.now() - entry.at <= ACCOUNT_DETAIL_PREFETCH_TTL) return
  if (accountDetailInflight.has(account.id)) return
  // A failed prefetch stays silent: the click path reports it.
  requestAccountDetail(account.id)
    .then(detail => { prefetchedAccountDetails.set(account.id, { at: Date.now(), account: detail }) })
    .catch(() => {})
}

const loadAccountDetails = async (account: Pick<AccountListItem, 'id'>): Promise<Account | null> => {
  const prefetched = takePrefetchedAccountDetail(account.id)
  if (prefetched) return prefetched
  try {
    return await requestAccountDetail(account.id)
  } catch (error) {
    console.error('Failed to load account details:', error)
    appStore.showError(extractApiErrorMessage(error, t('common.error')))
    return null
  }
}

// Account detail (slideover): follows the live row, so auto refresh keeps it current.
const detailAccountId = ref<number | null>(null)
const detailAccount = computed(() => accounts.value.find(account => account.id === detailAccountId.value) ?? null)
const openDetail = (a: AccountListItem) => { detailAccountId.value = a.id }

// Open the dialog first, then resolve the detail payload. A slow GET must never
// leave the click looking ignored; the modal renders its own skeleton.
let editRequestSeq = 0
const handleEdit = async (a: Pick<AccountListItem, 'id'>) => {
  const seq = ++editRequestSeq
  // A hover/focus prefetch is already in memory: open straight into the form.
  const prefetched = takePrefetchedAccountDetail(a.id)
  if (prefetched) {
    edAcc.value = prefetched
    edAccLoading.value = false
    showEdit.value = true
    return
  }
  edAcc.value = null
  edAccLoading.value = true
  showEdit.value = true
  const account = await loadAccountDetails(a)
  if (seq !== editRequestSeq) return
  edAccLoading.value = false
  if (!account) {
    showEdit.value = false
    return
  }
  edAcc.value = account
}

const closeEditModal = () => {
  editRequestSeq += 1
  showEdit.value = false
  edAccLoading.value = false
  edAcc.value = null
}

// 模型测试失败后从批量弹窗跳过来：/admin/accounts?account=<id> 直接打开编辑弹窗。
// 只认一个正整数 ID，处理完立刻把参数从地址栏清掉，刷新/后退不会反复弹窗。
const parseAccountQueryId = (value: unknown): number | null => {
  const raw = Array.isArray(value) ? value[0] : value
  const id = Number(raw)
  return Number.isInteger(id) && id > 0 ? id : null
}

const consumeAccountEditQuery = () => {
  if (!route) return
  const id = parseAccountQueryId(route.query.account)
  if (!id) return
  const query = { ...route.query }
  delete query.account
  void router?.replace({ path: route.path, query })
  void handleEdit({ id })
}

watch(() => route?.query?.account, consumeAccountEditQuery, { immediate: true })

const parseGroupFilterQuery = (query: Record<string, unknown> | undefined): string => {
  if (!query) return ''
  const raw = query.group ?? query.group_id
  const val = Array.isArray(raw) ? raw[0] : raw
  if (typeof val !== 'string' && typeof val !== 'number') return ''
  const normalized = String(val).trim()
  if (normalized === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) return normalized
  const parsed = Number(normalized)
  return Number.isInteger(parsed) && parsed > 0 ? String(parsed) : ''
}

const accountStatusOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('admin.accounts.allStatus'), icon: 'i-kubai-layers' },
  { value: 'anomalous', label: t('admin.accounts.statusFilters.anomalous'), icon: 'i-kubai-octagon-alert', iconClass: 'text-error' },
  { value: 'active', label: t('admin.accounts.status.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'inactive', label: t('admin.accounts.status.inactive'), icon: 'i-kubai-circle-slash' },
  { value: 'error', label: t('admin.accounts.status.error'), icon: 'i-kubai-circle-alert', iconClass: 'text-error' },
  { value: 'rate_limited', label: t('admin.accounts.status.rateLimited'), icon: 'i-kubai-gauge', iconClass: 'text-amber-500' },
  { value: 'overloaded', label: t('admin.accounts.status.overloaded'), icon: 'i-kubai-flame', iconClass: 'text-error' },
  { value: 'temp_unschedulable', label: t('admin.accounts.status.tempUnschedulable'), icon: 'i-kubai-circle-pause', iconClass: 'text-amber-500' },
  { value: 'unschedulable', label: t('admin.accounts.status.unschedulable'), icon: 'i-kubai-ban', iconClass: 'text-error' },
  { value: 'expired', label: t('admin.accounts.status.expired'), icon: 'i-kubai-calendar-x', iconClass: 'text-amber-500' },
  { value: 'rate_sync_enabled', label: t('admin.accounts.statusFilters.rateSyncEnabled'), icon: 'i-kubai-link', iconClass: 'text-emerald-500' },
  { value: 'rate_sync_anomaly', label: t('admin.accounts.statusFilters.rateSyncAnomaly'), icon: 'i-kubai-triangle-alert', iconClass: 'text-amber-500' },
  { value: 'rate_probe_failed', label: t('admin.accounts.statusFilters.rateProbeFailed'), icon: 'i-kubai-wifi-off', iconClass: 'text-error' },
  { value: 'probe_enabled', label: t('admin.accounts.statusFilters.probeEnabled'), icon: 'i-kubai-radar', iconClass: 'text-primary' },
  { value: 'rate_guard_paused', label: t('admin.accounts.statusFilters.rateGuardPaused'), icon: 'i-kubai-shield-alert', iconClass: 'text-error' },
  { value: 'balance_paused', label: t('admin.accounts.statusFilters.balancePaused'), icon: 'i-kubai-wallet', iconClass: 'text-error' },
  { value: 'balance_alerting', label: t('admin.accounts.statusFilters.balanceAlerting'), icon: 'i-kubai-bell-ring', iconClass: 'text-amber-500' },
  { value: 'quality_paused', label: t('admin.accounts.statusFilters.qualityPaused'), icon: 'i-kubai-shield-off', iconClass: 'text-amber-500' },
  { value: 'pool_mode', label: t('admin.accounts.statusFilters.poolMode'), icon: 'i-kubai-layers', iconClass: 'text-info' },
])

const ALLOWED_ROUTE_STATUS_FILTERS = new Set([
  'active',
  'inactive',
  'disabled',
  'error',
  'rate_limited',
  'overloaded',
  'temp_unschedulable',
  'unschedulable',
  'expired',
  'anomalous',
  'rate_sync_enabled',
  'rate_sync_anomaly',
  'rate_probe_failed',
  'probe_enabled',
  'rate_guard_paused',
  'balance_paused',
  'balance_alerting',
  'quality_paused',
  'pool_mode',
])

const parseStatusFilterQuery = (query: Record<string, unknown> | undefined): string => {
  if (!query) return ''
  const raw = query.status
  const val = Array.isArray(raw) ? raw[0] : raw
  if (typeof val !== 'string') return ''
  const normalized = val.trim().toLowerCase()
  if (!ALLOWED_ROUTE_STATUS_FILTERS.has(normalized)) return ''
  return normalized === 'disabled' ? 'inactive' : normalized
}

const parseBooleanQueryFlag = (raw: unknown): boolean => {
  const val = Array.isArray(raw) ? raw[0] : raw
  if (val === true || val === 1) return true
  if (typeof val === 'string') {
    const normalized = val.trim().toLowerCase()
    return normalized === '1' || normalized === 'true'
  }
  return false
}

let routeAppliedGroup = ''
let routeAppliedStatus = ''
let routeAppliedHasUpstreamBalance = false

const syncRouteFilters = (shouldReload: boolean) => {
  if (!route) return
  const query = route.query as Record<string, unknown>
  const queryGroup = parseGroupFilterQuery(query)
  const queryStatus = parseStatusFilterQuery(query)
  const queryHasUpstreamBalance = parseBooleanQueryFlag(query?.has_upstream_balance)
  const mutableParams = params as Record<string, unknown>
  let changed = false

  if (queryGroup) {
    if (params.group !== queryGroup) {
      params.group = queryGroup
      changed = true
    }
    routeAppliedGroup = queryGroup
  } else if (shouldReload && routeAppliedGroup) {
    if (params.group === routeAppliedGroup) {
      params.group = ''
      changed = true
    }
    routeAppliedGroup = ''
  }

  if (queryStatus) {
    if (params.status !== queryStatus) {
      params.status = queryStatus
      changed = true
    }
    routeAppliedStatus = queryStatus
  } else if (shouldReload && routeAppliedStatus) {
    if (params.status === routeAppliedStatus) {
      params.status = ''
      changed = true
    }
    routeAppliedStatus = ''
  }

  if (queryHasUpstreamBalance) {
    if (!mutableParams.has_upstream_balance) {
      mutableParams.has_upstream_balance = true
      changed = true
    }
    routeAppliedHasUpstreamBalance = true
  } else if (shouldReload && routeAppliedHasUpstreamBalance) {
    if (mutableParams.has_upstream_balance) {
      mutableParams.has_upstream_balance = false
      changed = true
    }
    routeAppliedHasUpstreamBalance = false
  }

  if (!changed) return
  resetCacheStatsEtags()
  if (shouldReload && hasLoadedOnce.value) {
    void reload()
  }
}

syncRouteFilters(false)
watch(
  [
    () => route?.query?.group,
    () => route?.query?.group_id,
    () => route?.query?.status,
    () => route?.query?.has_upstream_balance,
  ],
  () => {
    syncRouteFilters(true)
  }
)
const handleRowMoreIntent = (account: Pick<AccountListItem, 'id'>) => {
  scheduleAccountDetailPrefetch(account)
  void accountTestModal.preload()
  void accountStatsModal.preload()
}

const handleRowMoreFocus = (account: Pick<AccountListItem, 'id'>) => {
  prefetchAccountDetail(account)
  void accountTestModal.preload()
  void accountStatsModal.preload()
}

const openMenu = (a: Account, e: MouseEvent) => {
  menu.acc = a
  const target = e.currentTarget as HTMLElement
  menu.anchorRect = target.getBoundingClientRect()
  menu.show = true
}
// Header checkbox: checked when every visible row is selected, indeterminate when only some are.
const headerSelectState = computed<boolean | 'indeterminate'>(() => {
  if (allVisibleSelected.value) return true
  return accounts.value.some(account => isSelected(account.id)) ? 'indeterminate' : false
})
const toggleSelectAllVisible = (value: boolean | 'indeterminate') => {
  toggleVisible(value === true)
}
const handleBulkDelete = async () => {
  const accountIds = [...selIds.value]
  if (!(await confirm(t('admin.accounts.bulkActions.confirmDelete', { count: accountIds.length })))) return
  bumpListMutationEpoch()
  try {
    const result = await adminAPI.accounts.batchDelete(accountIds)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', {
        success: result.success,
        failed: result.failed
      }))
      setSelectedIds(result.failed_ids?.length ? result.failed_ids : accountIds)
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.deleteSuccess', { count: result.success }))
      clearSelection()
    }
    await reload()
  } catch (error) {
    console.error('Failed to bulk delete accounts:', error)
    appStore.showError(String(error))
  }
}
const handleBulkResetStatus = async () => {
  const accountIds = [...selIds.value]
  if (accountIds.length === 0) return
  if (!(await confirm(t('admin.accounts.bulkActions.confirmResetStatus', { count: accountIds.length })))) return
  try {
    const result = await adminAPI.accounts.batchClearError(accountIds)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: result.success, failed: result.failed }))
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.resetStatusSuccess', { count: result.success }))
      clearSelection()
    }
    reload()
  } catch (error) {
    console.error('Failed to bulk reset status:', error)
    appStore.showError(String(error))
  }
}
const handleBulkRefreshToken = async () => {
  const accountIds = [...selIds.value]
  if (accountIds.length === 0) return
  if (!(await confirm(t('admin.accounts.bulkActions.confirmRefreshToken', { count: accountIds.length })))) return
  try {
    const result = await adminAPI.accounts.batchRefresh(accountIds)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: result.success, failed: result.failed }))
      const failedIds = result.errors?.map(error => error.account_id) ?? []
      setSelectedIds(failedIds.length > 0 ? failedIds : accountIds)
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.refreshTokenSuccess', { count: result.success }))
      clearSelection()
    }
    reload()
  } catch (error) {
    console.error('Failed to bulk refresh token:', error)
    appStore.showError(String(error))
  }
}
const handleBulkProbeUpstreamBilling = async () => {
  const accountIDs = [...selIds.value]
  if (accountIDs.length === 0) {
    appStore.showError(t('admin.accounts.upstreamBilling.noEligibleAccounts'))
    return
  }
  if (accountIDs.length > 20) {
    appStore.showError(t('admin.accounts.upstreamBilling.batchLimit'))
    return
  }
  accountIDs.forEach(id => probingUpstreamBilling.add(id))
  try {
    const results = await adminAPI.accounts.probeUpstreamBillingBatch(accountIDs)
    let patched = false
    results.forEach(result => {
      if (result.snapshot) {
        patchUpstreamBillingSnapshot(result.account_id, result.snapshot)
        patched = true
      }
    })
    if (patched) await refreshAccountsAfterUpstreamBillingProbe()
    const failed = results.filter(result => result.error).length
    if (failed > 0) {
      appStore.showError(t('admin.accounts.upstreamBilling.batchPartial', { success: results.length - failed, failed }))
    } else {
      appStore.showSuccess(t('admin.accounts.upstreamBilling.batchCompleted', { count: results.length }))
    }
  } catch (error) {
    console.error('Failed to probe upstream billing in batch:', error)
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.upstreamBilling.probeFailed')))
  } finally {
    accountIDs.forEach(id => probingUpstreamBilling.delete(id))
  }
}
const updateSchedulableInList = (accountIds: number[], schedulable: boolean) => {
  if (accountIds.length === 0) return
  invalidateViewCache('admin:accounts')
  invalidateViewCache('admin:dashboard:init')
  bumpListMutationEpoch()
  const idSet = new Set(accountIds)
  // Both callers are explicit operator switches; mirror the server-side
  // operator-owned pause marker so the "manual" badge updates immediately.
  const withManualOffMarker = (account: Account): Account => {
    const extra: Record<string, unknown> = { ...((account.extra as Record<string, unknown> | undefined) ?? {}) }
    if (schedulable) {
      delete extra.schedulable_manual_off
      delete extra.upstream_rate_guard_pause
    } else {
      extra.schedulable_manual_off = { source: 'manual', at: new Date().toISOString() }
    }
    return { ...account, schedulable, extra } as Account
  }
  accounts.value = accounts.value.map((account) => (idSet.has(account.id) ? withManualOffMarker(account) : account))
}
const normalizeBulkSchedulableResult = (
  result: {
    success?: number
    failed?: number
    success_ids?: number[]
    failed_ids?: number[]
    results?: Array<{ account_id: number; success: boolean }>
  },
  accountIds: number[]
) => {
  const responseSuccessIds = Array.isArray(result.success_ids) ? result.success_ids : []
  const responseFailedIds = Array.isArray(result.failed_ids) ? result.failed_ids : []
  if (responseSuccessIds.length > 0 || responseFailedIds.length > 0) {
    return {
      successIds: responseSuccessIds,
      failedIds: responseFailedIds,
      successCount: typeof result.success === 'number' ? result.success : responseSuccessIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : responseFailedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const results = Array.isArray(result.results) ? result.results : []
  if (results.length > 0) {
    const successIds = results.filter(item => item.success).map(item => item.account_id)
    const failedIds = results.filter(item => !item.success).map(item => item.account_id)
    return {
      successIds,
      failedIds,
      successCount: typeof result.success === 'number' ? result.success : successIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : failedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const hasExplicitCounts = typeof result.success === 'number' || typeof result.failed === 'number'
  const successCount = typeof result.success === 'number' ? result.success : 0
  const failedCount = typeof result.failed === 'number' ? result.failed : 0
  if (hasExplicitCounts && failedCount === 0 && successCount === accountIds.length && accountIds.length > 0) {
    return {
      successIds: accountIds,
      failedIds: [],
      successCount,
      failedCount,
      hasIds: true,
      hasCounts: true
    }
  }

  return {
    successIds: [],
    failedIds: [],
    successCount,
    failedCount,
    hasIds: false,
    hasCounts: hasExplicitCounts
  }
}
const timerRefreshKey = ref(0)
const timerScheduleState = reactive(new Map<number, boolean>())
const setTimerScheduleState = (accountId: number, hasSchedule: boolean) => {
  timerScheduleState.set(accountId, hasSchedule)
}
const handleTimerSummaryUpdated = (accountId: number, summary: TimerSummary) => {
  timerSummaryRevisionByAccountId.set(accountId, (timerSummaryRevisionByAccountId.get(accountId) ?? 0) + 1)
  timerSummariesByAccountId.value = {
    ...timerSummariesByAccountId.value,
    [String(accountId)]: summary
  }
  timerScheduleState.set(accountId, summary.has_schedule)
}
let timerListRefresh: ReturnType<typeof setTimeout> | undefined
const handleTimerExecuted = () => {
  if (timerListRefresh !== undefined) return
  timerListRefresh = setTimeout(() => {
    timerListRefresh = undefined
    void load({ refreshTodayStats: false })
  }, 150)
}
const handleBulkToggleSchedulable = async (schedulable: boolean) => {
  const accountIds = [...selIds.value]
  if (!accountIds.length) return
  // Only skip the warning when every selected account is known to have no
  // recurring or pending one-shot timer. Unknown state must keep the warning:
  // the timer lookup may still be loading or may have failed.
  if (accountIds.some(id => shouldConfirmImmediateSchedulableToggle(timerScheduleState.get(id)))
    && !(await confirm(t('admin.accounts.timer.bulkOverrideConfirm')))) return
  try {
    const result = await adminAPI.accounts.bulkUpdate(accountIds, { schedulable })
    invalidateViewCache('admin:accounts')
    invalidateViewCache('admin:dashboard:init')
    timerRefreshKey.value++
    void refreshTimerSummariesBatch()
    const { successIds, failedIds, successCount, failedCount, hasIds, hasCounts } = normalizeBulkSchedulableResult(result, accountIds)
    if (!hasIds && !hasCounts) {
      appStore.showError(t('admin.accounts.bulkSchedulableResultUnknown'))
      setSelectedIds(accountIds)
      load().catch((error) => {
        console.error('Failed to refresh accounts:', error)
      })
      return
    }
    if (successIds.length > 0) {
      updateSchedulableInList(successIds, schedulable)
    }
    if (successCount > 0 && failedCount === 0) {
      const message = schedulable
        ? t('admin.accounts.bulkSchedulableEnabled', { count: successCount })
        : t('admin.accounts.bulkSchedulableDisabled', { count: successCount })
      appStore.showSuccess(message)
    }
    if (failedCount > 0) {
      const message = hasCounts || hasIds
        ? t('admin.accounts.bulkSchedulablePartial', { success: successCount, failed: failedCount })
        : t('admin.accounts.bulkSchedulableResultUnknown')
      appStore.showError(message)
      setSelectedIds(failedIds.length > 0 ? failedIds : accountIds)
    } else {
      if (hasIds) clearSelection()
      else setSelectedIds(accountIds)
    }
  } catch (error) {
    console.error('Failed to bulk toggle schedulable:', error)
    appStore.showError(t('common.error'))
  }
}
const buildBulkEditFilterSnapshot = () => {
  const rawParams = toRaw(params) as Record<string, unknown>
  const sortOrder: AccountSortOrder = rawParams.sort_order === 'desc' ? 'desc' : 'asc'
  const upstreamHost = typeof rawParams.upstream_host === 'string' ? rawParams.upstream_host : ''
  const hasUpstreamBalance = Boolean(rawParams.has_upstream_balance)
  return {
    platform: typeof rawParams.platform === 'string' ? rawParams.platform : '',
    type: typeof rawParams.type === 'string' ? rawParams.type : '',
    status: typeof rawParams.status === 'string' ? rawParams.status : '',
    group: typeof rawParams.group === 'string' ? rawParams.group : '',
    search: typeof rawParams.search === 'string' ? rawParams.search : '',
    privacy_mode: typeof rawParams.privacy_mode === 'string' ? rawParams.privacy_mode : '',
    ...(upstreamHost ? { upstream_host: upstreamHost } : {}),
    ...(hasUpstreamBalance ? { has_upstream_balance: true } : {}),
    sort_by: typeof rawParams.sort_by === 'string' ? rawParams.sort_by : '',
    sort_order: sortOrder
  }
}

const buildUpstreamHostCatalogFilters = () => {
  const rawParams = toRaw(params) as Record<string, unknown>
  const filters: {
    platform?: string
    type?: string
    status?: string
    group?: string
    search?: string
    privacy_mode?: string
    has_upstream_balance?: boolean
  } = {}
  if (typeof rawParams.platform === 'string' && rawParams.platform) filters.platform = rawParams.platform
  if (typeof rawParams.type === 'string' && rawParams.type) filters.type = rawParams.type
  if (typeof rawParams.status === 'string' && rawParams.status) filters.status = rawParams.status
  if (typeof rawParams.group === 'string' && rawParams.group) filters.group = rawParams.group
  if (typeof rawParams.search === 'string' && rawParams.search.trim()) filters.search = rawParams.search.trim()
  if (typeof rawParams.privacy_mode === 'string' && rawParams.privacy_mode) filters.privacy_mode = rawParams.privacy_mode
  if (rawParams.has_upstream_balance) filters.has_upstream_balance = true
  return filters
}

const refreshUpstreamHostCatalog = async (options: { force?: boolean } = {}) => {
  if (!groupByUpstream.value || typeof adminAPI.accounts.listUpstreamHosts !== 'function') return
  const filters = buildUpstreamHostCatalogFilters()
  const filterKey = JSON.stringify(filters)
  if (!options.force && upstreamHostCatalogLoaded.value && filterKey === lastUpstreamHostCatalogFilterKey) {
    return
  }

  upstreamHostCatalogAbortController?.abort()
  const controller = new AbortController()
  upstreamHostCatalogAbortController = controller
  const reqSeq = ++upstreamHostCatalogReqSeq
  upstreamHostCatalogLoading.value = true

  try {
    const response = await adminAPI.accounts.listUpstreamHosts(filters, { signal: controller.signal })
    if (controller.signal.aborted || reqSeq !== upstreamHostCatalogReqSeq) return
    upstreamHostCatalog.value = Array.isArray(response?.items) ? response.items : []
    upstreamHostCatalogLoaded.value = true
    lastUpstreamHostCatalogFilterKey = filterKey
  } catch (error) {
    if (controller.signal.aborted || reqSeq !== upstreamHostCatalogReqSeq) return
    const errObj = error as { name?: string; code?: string; status?: number; response?: { status?: number } }
    const status = errObj?.status ?? errObj?.response?.status
    if (
      errObj?.name !== 'AbortError' &&
      errObj?.name !== 'CanceledError' &&
      errObj?.code !== 'ERR_CANCELED' &&
      !isSilentStepUpReadError(error) &&
      status !== 403
    ) {
      console.error('Failed to load upstream host catalog:', error)
    }
  } finally {
    if (upstreamHostCatalogAbortController === controller) {
      upstreamHostCatalogAbortController = null
    }
    if (reqSeq === upstreamHostCatalogReqSeq) {
      upstreamHostCatalogLoading.value = false
    }
  }
}

const upstreamGroups = computed<UpstreamAccountGroup<AccountListItem>[]>(() =>
  groupAccountsByUpstream(accounts.value, upstreamBillingNow.value)
)

const activeUpstreamHostFilter = computed<string>(() => {
  const value = (params as Record<string, unknown>).upstream_host
  return typeof value === 'string' ? value : ''
})

const activeUpstreamHostFilterLabel = computed<string>(() => {
  if (!activeUpstreamHostFilter.value) return ''
  return activeUpstreamHostFilter.value === UPSTREAM_DEFAULT_GROUP_KEY
    ? t('admin.accounts.upstreamGrouping.defaultHost')
    : activeUpstreamHostFilter.value
})

const upstreamHostLocatorOptions = computed<SelectOption[]>(() => {
  const source = upstreamHostCatalogLoaded.value
    ? upstreamHostCatalog.value
    : buildUpstreamHostSummariesFromAccounts(accounts.value)
  const options: SelectOption[] = source.map((item) => ({
    value: item.key,
    label: item.is_default ? t('admin.accounts.upstreamGrouping.defaultHost') : item.host,
    host: item.host,
    isDefault: item.is_default,
    accountCount: item.account_count,
    description: item.is_default ? UPSTREAM_DEFAULT_GROUP_KEY : item.host
  }))
  const activeKey = activeUpstreamHostFilter.value
  if (activeKey && !options.some((opt) => opt.value === activeKey)) {
    const isDefault = activeKey === UPSTREAM_DEFAULT_GROUP_KEY
    options.unshift({
      value: activeKey,
      label: isDefault ? t('admin.accounts.upstreamGrouping.defaultHost') : activeKey,
      host: isDefault ? '' : activeKey,
      isDefault,
      accountCount: pagination.total,
      description: activeKey
    })
  }
  return options
})

const focusUpstreamGroupCard = async (hostKey: string) => {
  await nextTick()
  const cards = accountTableRef.value?.querySelectorAll<HTMLElement>('[data-test="upstream-group-card"]')
  if (!cards) return
  for (const card of cards) {
    if (card.dataset.upstreamKey === hostKey) {
      if (typeof card.scrollIntoView === 'function') {
        card.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
      }
      break
    }
  }
}

const allUpstreamGroupsCollapsed = computed<boolean>(() =>
  upstreamGroups.value.length > 0 &&
  upstreamGroups.value.every(group => collapsedUpstreamGroups.has(group.key))
)

const toggleUpstreamGroupCollapse = (key: string) => {
  if (collapsedUpstreamGroups.has(key)) {
    collapsedUpstreamGroups.delete(key)
  } else {
    collapsedUpstreamGroups.add(key)
  }
}

const toggleCollapseAllUpstreamGroups = () => {
  if (allUpstreamGroupsCollapsed.value) {
    collapsedUpstreamGroups.clear()
    return
  }
  for (const group of upstreamGroups.value) {
    collapsedUpstreamGroups.add(group.key)
  }
}

const updateStatusInList = (accountIds: number[], status: 'active' | 'inactive') => {
  if (accountIds.length === 0) return
  invalidateViewCache('admin:accounts')
  invalidateViewCache('admin:dashboard:init')
  bumpListMutationEpoch()
  const idSet = new Set(accountIds)
  accounts.value = accounts.value.map((account) =>
    idSet.has(account.id) ? ({ ...account, status } as Account) : account
  )
}

type UpstreamGroupBatchAction = 'enable' | 'disable' | 'enable_schedulable' | 'disable_schedulable'

const handleUpstreamGroupBatchAction = async (
  group: UpstreamAccountGroup<AccountListItem>,
  action: UpstreamGroupBatchAction
) => {
  if (!authStore.isAdmin || authStore.isAdminObserver) return
  const accountIds = group.accounts.map((acc) => acc.id)
  if (!accountIds.length) return
  const host = group.isDefault ? t('admin.accounts.upstreamGrouping.defaultHost') : group.host
  const count = accountIds.length
  const confirmKeyMap: Record<UpstreamGroupBatchAction, string> = {
    enable: 'admin.accounts.upstreamGrouping.confirmEnableMessage',
    disable: 'admin.accounts.upstreamGrouping.confirmDisableMessage',
    enable_schedulable: 'admin.accounts.upstreamGrouping.confirmEnableSchedulableMessage',
    disable_schedulable: 'admin.accounts.upstreamGrouping.confirmDisableSchedulableMessage'
  }
  const confirmed = await confirm(t(confirmKeyMap[action], { host, count }))
  if (!confirmed) return

  const isSchedulableAction = action === 'enable_schedulable' || action === 'disable_schedulable'
  const updates: Record<string, unknown> = isSchedulableAction
    ? { schedulable: action === 'enable_schedulable' }
    : { status: action === 'enable' ? 'active' : 'inactive' }

  try {
    const result = await adminAPI.accounts.bulkUpdate(accountIds, updates)
    invalidateViewCache('admin:accounts')
    invalidateViewCache('admin:dashboard:init')
    if (isSchedulableAction) {
      timerRefreshKey.value++
      void refreshTimerSummariesBatch()
    }
    const { successIds, successCount, failedCount, hasIds, hasCounts } =
      normalizeBulkSchedulableResult(result, accountIds)
    if (!hasIds && !hasCounts) {
      appStore.showError(t('admin.accounts.bulkSchedulableResultUnknown'))
      void load().catch((error) => {
        console.error('Failed to refresh accounts:', error)
      })
      return
    }
    if (successIds.length > 0) {
      if (isSchedulableAction) {
        updateSchedulableInList(successIds, action === 'enable_schedulable')
      } else {
        updateStatusInList(successIds, action === 'enable' ? 'active' : 'inactive')
      }
    }
    if (successCount > 0 && failedCount === 0) {
      if (isSchedulableAction) {
        appStore.showSuccess(
          action === 'enable_schedulable'
            ? t('admin.accounts.bulkSchedulableEnabled', { count: successCount })
            : t('admin.accounts.bulkSchedulableDisabled', { count: successCount })
        )
      } else {
        appStore.showSuccess(
          action === 'enable'
            ? t('admin.accounts.upstreamGrouping.bulkStatusEnabled', { count: successCount })
            : t('admin.accounts.upstreamGrouping.bulkStatusDisabled', { count: successCount })
        )
      }
    }
    if (failedCount > 0) {
      appStore.showError(
        isSchedulableAction
          ? t('admin.accounts.bulkSchedulablePartial', { success: successCount, failed: failedCount })
          : t('admin.accounts.upstreamGrouping.bulkStatusPartial', { success: successCount, failed: failedCount })
      )
    }
  } catch (error) {
    console.error('Failed to run upstream group batch action:', error)
    appStore.showError(t('common.error'))
  }
}

const getUpstreamGroupActionItems = (group: UpstreamAccountGroup<AccountListItem>) => [
  [
    {
      label: t('admin.accounts.upstreamGrouping.enableAll'),
      icon: 'i-kubai-circle-check',
      onSelect: () => {
        void handleUpstreamGroupBatchAction(group, 'enable')
      }
    },
    {
      label: t('admin.accounts.upstreamGrouping.disableAll'),
      icon: 'i-kubai-ban',
      onSelect: () => {
        void handleUpstreamGroupBatchAction(group, 'disable')
      }
    }
  ],
  [
    {
      label: t('admin.accounts.upstreamGrouping.enableSchedulableAll'),
      icon: 'i-kubai-play',
      onSelect: () => {
        void handleUpstreamGroupBatchAction(group, 'enable_schedulable')
      }
    },
    {
      label: t('admin.accounts.upstreamGrouping.disableSchedulableAll'),
      icon: 'i-kubai-pause',
      onSelect: () => {
        void handleUpstreamGroupBatchAction(group, 'disable_schedulable')
      }
    }
  ]
]

const handleFiltersUpdate = (newFilters: Record<string, unknown>) => {
  const prevGroup = params.group
  Object.assign(params, newFilters)
  if (!(params as Record<string, unknown>).upstream_host) {
    delete (params as Record<string, unknown>).upstream_host
  }
  if (!(params as Record<string, unknown>).has_upstream_balance) {
    delete (params as Record<string, unknown>).has_upstream_balance
  }
  if (params.group !== prevGroup) {
    resetCacheStatsEtags()
  }
}

const handleUpstreamHostLocate = async (selected: string | number | boolean | null) => {
  const hostKey = typeof selected === 'string' ? selected.trim() : ''
  if (!hostKey) {
    clearUpstreamHostFilter()
    return
  }
  collapsedUpstreamGroups.delete(hostKey)
  const mutableParams = params as Record<string, unknown>
  if (mutableParams.upstream_host === hostKey) {
    await focusUpstreamGroupCard(hostKey)
    return
  }
  mutableParams.upstream_host = hostKey
  clearSelection()
  await runReload({ refreshUpstreamHosts: false })
  await focusUpstreamGroupCard(hostKey)
}

const toggleUpstreamHostFilter = (hostKey: string) => {
  const mutableParams = params as Record<string, unknown>
  if (mutableParams.upstream_host === hostKey) {
    delete mutableParams.upstream_host
  } else {
    mutableParams.upstream_host = hostKey
    collapsedUpstreamGroups.delete(hostKey)
  }
  clearSelection()
  void runReload({ refreshUpstreamHosts: false })
}

const clearUpstreamHostFilter = () => {
  const mutableParams = params as Record<string, unknown>
  if (!mutableParams.upstream_host) return
  delete mutableParams.upstream_host
  clearSelection()
  void runReload({ refreshUpstreamHosts: false })
}

const getRowsSelectState = (rows: readonly AccountListItem[]): boolean | 'indeterminate' => {
  if (rows.length === 0) return false
  let selectedCount = 0
  for (const row of rows) {
    if (selectedSet.value.has(row.id)) selectedCount += 1
  }
  if (selectedCount === 0) return false
  if (selectedCount === rows.length) return true
  return 'indeterminate'
}

const toggleSelectRows = (rows: readonly AccountListItem[]) => {
  if (rows.length === 0) return
  const allSelected = rows.every(row => selectedSet.value.has(row.id))
  if (allSelected) {
    removeSelectedAccounts(rows.map(row => row.id))
  } else {
    for (const row of rows) {
      select(row.id)
    }
  }
}

const handleSelectAllResults = async () => {
  if (selectingAllResults.value || pagination.total === 0) return

  const requestVersion = ++selectionRequestVersion.value
  const filters = buildBulkEditFilterSnapshot()
  selectingAllResults.value = true
  try {
    const ids = await fetchAllAccountIds(
      (page, pageSize, requestFilters) => adminAPI.accounts.list(page, pageSize, requestFilters),
      filters
    )
    if (requestVersion !== selectionRequestVersion.value) return

    setSelectedIds(ids)
    selectedAllResultIDs.value = new Set(ids)
  } catch (error) {
    if (requestVersion !== selectionRequestVersion.value) return
    console.error('Failed to select all account results:', error)
    appStore.showError(t('admin.accounts.bulkActions.selectAllFailed'))
  } finally {
    if (requestVersion === selectionRequestVersion.value) {
      selectingAllResults.value = false
    }
  }
}

const collectSelectionMetadata = (rows: Account[], totalCount?: number) => {
  const selectedPlatforms = Array.from(new Set(rows.map(account => account.platform)))
  const selectedTypes = Array.from(new Set(rows.map(account => account.type)))
  const mixedScheduling = resolveTargetMixedScheduling(rows, totalCount)
  return { selectedPlatforms, selectedTypes, mixedScheduling }
}

let bulkEditFilterSeq = 0
const closeBulkEditModal = () => {
  bulkEditFilterSeq += 1
  showBulkEdit.value = false
  bulkEditTarget.value = null
}

const openBulkEditSelected = () => {
  bulkEditFilterSeq += 1
  bulkEditTarget.value = {
    mode: 'selected',
    accountIds: [...selIds.value],
    selectedPlatforms: [...selPlatforms.value],
    selectedTypes: [...selTypes.value],
    mixedScheduling: selMixedScheduling.value
  }
  showBulkEdit.value = true
}

const openBulkEditFiltered = async () => {
  const seq = ++bulkEditFilterSeq
  const filters = buildBulkEditFilterSnapshot()
  const {
    selectedPlatforms: initialPlatforms,
    selectedTypes: initialTypes,
    mixedScheduling: initialMixedScheduling
  } = collectSelectionMetadata(accounts.value, pagination.total)
  bulkEditTarget.value = {
    mode: 'filtered',
    filters,
    previewCount: pagination.total,
    selectedPlatforms: initialPlatforms,
    selectedTypes: initialTypes,
    mixedScheduling: initialMixedScheduling
  }
  showBulkEdit.value = true
  try {
    const preview = await adminAPI.accounts.list(1, 100, filters)
    if (seq !== bulkEditFilterSeq || !showBulkEdit.value) return
    const { selectedPlatforms, selectedTypes, mixedScheduling } = collectSelectionMetadata(preview.items, preview.total)
    bulkEditTarget.value = {
      mode: 'filtered',
      filters,
      previewCount: preview.total,
      selectedPlatforms,
      selectedTypes,
      mixedScheduling
    }
  } catch (error) {
    if (seq !== bulkEditFilterSeq) return
    console.error('Failed to preview filtered accounts for bulk edit:', error)
    appStore.showError(extractApiErrorMessage(error, t('common.error')))
    showBulkEdit.value = false
    bulkEditTarget.value = null
  }
}

const handleBulkUpdated = () => {
  bulkEditFilterSeq += 1
  showBulkEdit.value = false
  bulkEditTarget.value = null
  clearSelection()
  reload()
}
const handleDataImported = () => { showImportData.value = false; reload() }
const ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE = 'ungrouped'
const ACCOUNT_PRIVACY_MODE_UNSET_QUERY_VALUE = '__unset__'
const buildAccountQueryFilters = () => ({
  platform: params.platform || '',
  type: params.type || '',
  status: params.status || '',
  group: params.group || '',
  privacy_mode: params.privacy_mode || '',
  search: params.search || '',
  sort_by: sortState.sort_by,
  sort_order: sortState.sort_order
})
const accountMatchesCurrentFilters = (account: Account) => {
  const filters = buildAccountQueryFilters()
  if (filters.platform && account.platform !== filters.platform) return false
  if (filters.type && account.type !== filters.type) return false
  if (filters.status) {
    const now = Date.now()
    const rateLimitResetAt = account.rate_limit_reset_at ? new Date(account.rate_limit_reset_at).getTime() : Number.NaN
    const isRateLimited = Number.isFinite(rateLimitResetAt) && rateLimitResetAt > now
    const tempUnschedUntil = account.temp_unschedulable_until ? new Date(account.temp_unschedulable_until).getTime() : Number.NaN
    const isTempUnschedulable = Number.isFinite(tempUnschedUntil) && tempUnschedUntil > now

    if (filters.status === 'active') {
      if (account.status !== 'active' || isRateLimited || isTempUnschedulable || !account.schedulable) return false
    } else if (filters.status === 'rate_limited') {
      if (account.status !== 'active' || !isRateLimited || isTempUnschedulable) return false
    } else if (filters.status === 'temp_unschedulable') {
      if (account.status !== 'active' || !isTempUnschedulable) return false
    } else if (filters.status === 'unschedulable') {
      if (account.status !== 'active' || account.schedulable || isRateLimited || isTempUnschedulable) return false
    } else if (account.status !== filters.status) {
      return false
    }
  }
  if (filters.group) {
    const groupIds = account.group_ids ?? account.groups?.map((group) => group.id) ?? []
    if (filters.group === ACCOUNT_UNGROUPED_GROUP_QUERY_VALUE) {
      if (groupIds.length > 0) return false
    } else if (!groupIds.includes(Number(filters.group))) {
      return false
    }
  }
  const privacyMode = typeof account.extra?.privacy_mode === 'string' ? account.extra.privacy_mode : ''
  if (filters.privacy_mode) {
    if (filters.privacy_mode === ACCOUNT_PRIVACY_MODE_UNSET_QUERY_VALUE) {
      if (privacyMode.trim() !== '') return false
    } else if (privacyMode !== filters.privacy_mode) {
      return false
    }
  }
  const rawSearch = String(filters.search || '').trim()
  if (rawSearch) {
    const parsedSearchId = parsePositiveSearchId(rawSearch)
    const search = rawSearch.toLowerCase()
    const matchesId = parsedSearchId !== null && account.id === parsedSearchId
    const matchesName = account.name.toLowerCase().includes(search)
    const matchesUpstreamUrl = accountMatchesUpstreamUrlSearch(account, rawSearch)
    if (!matchesId && !matchesName && !matchesUpstreamUrl) return false
  }
  return true
}
const mergeRuntimeFields = (oldAccount: Account, updatedAccount: Account): Account => ({
  ...updatedAccount,
  current_concurrency: updatedAccount.current_concurrency ?? oldAccount.current_concurrency,
  current_window_cost: updatedAccount.current_window_cost ?? oldAccount.current_window_cost,
  active_sessions: updatedAccount.active_sessions ?? oldAccount.active_sessions
})

const syncPaginationAfterLocalRemoval = () => {
  const nextTotal = Math.max(0, pagination.total - 1)
  pagination.total = nextTotal
  pagination.pages = nextTotal > 0 ? Math.ceil(nextTotal / pagination.page_size) : 0

  const maxPage = Math.max(1, pagination.pages || 1)

  if (pagination.page > maxPage) {
    pagination.page = maxPage
  }
  // 行被本地移除后不立刻全量补页，改为提示用户手动同步。
  hasPendingListSync.value = nextTotal > 0
}

const patchAccountInList = (updatedAccount: Account) => {
  invalidateViewCache('admin:accounts')
  invalidateViewCache('admin:dashboard:init')
  const index = accounts.value.findIndex(account => account.id === updatedAccount.id)
  if (index === -1) return
  bumpListMutationEpoch()
  const mergedAccount = mergeRuntimeFields(accounts.value[index], updatedAccount)
  if (!accountMatchesCurrentFilters(mergedAccount)) {
    accounts.value = accounts.value.filter(account => account.id !== mergedAccount.id)
    syncPaginationAfterLocalRemoval()
    removeSelectedAccounts([mergedAccount.id])
    if (menu.acc?.id === mergedAccount.id) {
      menu.show = false
      menu.acc = null
    }
    return
  }
  const nextAccounts = [...accounts.value]
  nextAccounts[index] = mergedAccount
  accounts.value = nextAccounts
  syncAccountRefs(mergedAccount)
}
const patchUpstreamBillingSnapshot = (accountID: number, snapshot: UpstreamBillingProbeSnapshot) => {
  const account = accounts.value.find(item => item.id === accountID)
  if (!account) return
  upstreamBillingNow.value = Date.now()
  patchAccountInList({
    ...account,
    ...(typeof snapshot.synced_rate_multiplier === 'number'
      ? { rate_multiplier: snapshot.synced_rate_multiplier }
      : {}),
    extra: { ...account.extra, upstream_billing_probe: snapshot }
  })
}
const refreshAccountsAfterUpstreamBillingProbe = async () => {
  await refreshUpstreamBillingRates(true)
}
const handleProbeUpstreamBilling = async (account: Account) => {
  if (probingUpstreamBilling.has(account.id)) return
  probingUpstreamBilling.add(account.id)
  try {
    const result = await adminAPI.accounts.probeUpstreamBilling(account.id)
    if (result.snapshot) {
      patchUpstreamBillingSnapshot(account.id, result.snapshot)
      await refreshAccountsAfterUpstreamBillingProbe()
    }
  } catch (error) {
    console.error('Failed to probe upstream billing:', error)
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.upstreamBilling.probeFailed')))
  } finally {
    probingUpstreamBilling.delete(account.id)
  }
}
const handleAccountUpdated = (updatedAccount: Account) => {
  prefetchedAccountDetails.delete(updatedAccount.id)
  patchAccountInList(updatedAccount)
  enterAutoRefreshSilentWindow()
}
const formatExportTimestamp = () => {
  const now = new Date()
  const pad2 = (value: number) => String(value).padStart(2, '0')
  return `${now.getFullYear()}${pad2(now.getMonth() + 1)}${pad2(now.getDate())}${pad2(now.getHours())}${pad2(now.getMinutes())}${pad2(now.getSeconds())}`
}
const openExportDataDialog = () => {
  includeProxyOnExport.value = true
  showExportDataDialog.value = true
}
const handleExportData = async () => {
  if (exportingData.value) return
  exportingData.value = true
  try {
    const dataPayload = await accountExportStepUp.run(() => adminAPI.accounts.exportData(
      selIds.value.length > 0
        ? { ids: selIds.value, includeProxies: includeProxyOnExport.value }
        : {
            includeProxies: includeProxyOnExport.value,
            filters: buildAccountQueryFilters()
          }
    ))
    const timestamp = formatExportTimestamp()
    const filename = `sub2api-account-${timestamp}.json`
    const blob = new Blob([JSON.stringify(dataPayload, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.click()
    URL.revokeObjectURL(url)
    // spark 影子账号被后端排除出备份(其凭据透传母账号、调度配置不可经凭据型导入重建);
    // 跳过非零时明确提示用户,避免「下载成功但少了账号」的静默丢失。
    if (dataPayload.skipped_shadows && dataPayload.skipped_shadows > 0) {
      appStore.showWarning(t('admin.accounts.dataExportedSkippedShadows', { count: dataPayload.skipped_shadows }))
    } else {
      appStore.showSuccess(t('admin.accounts.dataExported'))
    }
  } catch (error: any) {
    if (isStepUpCancelled(error)) {
      // 用户主动取消 step-up 验证，静默返回，不弹错误提示。
    } else if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
    } else {
      appStore.showError(error?.message || t('admin.accounts.dataExportFailed'))
    }
  } finally {
    exportingData.value = false
    showExportDataDialog.value = false
  }
}
const accountExportStepUp = useStepUp()
let testRequestSeq = 0
let statsRequestSeq = 0
const closeTestModal = () => { testRequestSeq += 1; showTest.value = false; testingAcc.value = null }
const batchTestAccounts = computed(() => resolveBatchTestAccounts(selIds.value, accounts.value))
const openBatchTestModal = () => {
  if (selIds.value.length === 0) return
  showBatchTest.value = true
}
const closeBatchTestModal = () => { showBatchTest.value = false }
const closeStatsModal = () => { statsRequestSeq += 1; showStats.value = false; statsAcc.value = null }
const closeReAuthModal = () => { showReAuth.value = false; reAuthAcc.value = null }
const handleTest = async (a: AccountListItem) => {
  const seq = ++testRequestSeq
  const prefetched = takePrefetchedAccountDetail(a.id)
  if (prefetched) {
    testingAcc.value = prefetched
    showTest.value = true
    return
  }
  testingAcc.value = null
  showTest.value = true
  const account = await loadAccountDetails(a)
  if (seq !== testRequestSeq) return
  if (!account) {
    showTest.value = false
    return
  }
  testingAcc.value = account
}
const handleViewStats = async (a: AccountListItem) => {
  const seq = ++statsRequestSeq
  const prefetched = takePrefetchedAccountDetail(a.id)
  if (prefetched) {
    statsAcc.value = prefetched
    showStats.value = true
    return
  }
  statsAcc.value = null
  showStats.value = true
  const account = await loadAccountDetails(a)
  if (seq !== statsRequestSeq) return
  if (!account) {
    showStats.value = false
    return
  }
  statsAcc.value = account
}
const handleSchedule = async (a: Account) => {
  scheduleAcc.value = a
  scheduleModelOptions.value = []
  showSchedulePanel.value = true
  try {
    const models = await adminAPI.accounts.getAvailableModels(a.id)
    scheduleModelOptions.value = models.map((m: ClaudeModel) => ({ value: m.id, label: m.display_name || m.id }))
  } catch {
    scheduleModelOptions.value = []
  }
}
const closeSchedulePanel = () => { showSchedulePanel.value = false; scheduleAcc.value = null; scheduleModelOptions.value = [] }
const handleReAuth = (a: Account) => { reAuthAcc.value = a; showReAuth.value = true }
const duplicatingAccountIDs = new Set<number>()
const handleDuplicateAccount = async (a: Account) => {
  if (duplicatingAccountIDs.has(a.id)) return
  duplicatingAccountIDs.add(a.id)
  try {
    const duplicate = await adminAPI.accounts.duplicate(a.id)
    appStore.showSuccess(t('admin.accounts.duplicateSuccess', { name: duplicate.name }))
    reload()
  } catch (error: any) {
    console.error('Failed to duplicate account:', error)
    appStore.showError(error?.message || t('admin.accounts.duplicateFailed'))
  } finally {
    duplicatingAccountIDs.delete(a.id)
  }
}
const handleRefresh = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.refreshCredentials(a.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    if (updated.warning && updated.message) appStore.showWarning(updated.message)
  } catch (error) {
    console.error('Failed to refresh credentials:', error)
  }
}
const handleRecoverState = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.recoverState(a.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('admin.accounts.recoverStateSuccess'))
  } catch (error: any) {
    console.error('Failed to recover account state:', error)
    appStore.showError(error?.message || t('admin.accounts.recoverStateFailed'))
  }
}
const handleResetQuota = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.resetAccountQuota(a.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('common.success'))
  } catch (error) {
    console.error('Failed to reset quota:', error)
  }
}

const privacyResultMessageKey = (account: Account): { type: 'success' | 'error'; key: string } => {
  const mode = typeof account.extra?.privacy_mode === 'string' ? account.extra.privacy_mode : ''
  if (account.platform === 'openai') {
    switch (mode) {
      case 'training_off':
        return { type: 'success', key: 'admin.accounts.privacyTrainingOff' }
      case 'training_set_cf_blocked':
        return { type: 'error', key: 'admin.accounts.privacyCfBlocked' }
      default:
        return { type: 'error', key: 'admin.accounts.privacyFailed' }
    }
  }
  if (account.platform === 'antigravity') {
    if (mode === 'privacy_set') {
      return { type: 'success', key: 'admin.accounts.privacyAntigravitySet' }
    }
    return { type: 'error', key: 'admin.accounts.privacyAntigravityFailed' }
  }
  return { type: 'error', key: 'admin.accounts.privacyFailed' }
}

const handleSetPrivacy = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.setPrivacy(a.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    const result = privacyResultMessageKey(updated)
    if (result.type === 'success') {
      appStore.showSuccess(t(result.key))
    } else {
      appStore.showError(t(result.key))
    }
  } catch (error: any) {
    console.error('Failed to set privacy:', error)
    appStore.showError(error?.response?.data?.message || t('admin.accounts.privacyFailed'))
  }
}
const onRevertFallback = async (a: Account) => {
  try {
    await adminAPI.accounts.revertProxyFallback(a.id)
    appStore.showSuccess(t('admin.accounts.revertProxySuccess'))
    reload()
  } catch (error: any) {
    console.error('Failed to revert proxy fallback:', error)
    appStore.showError(error?.response?.data?.message || t('admin.accounts.revertProxyFailed'))
  }
}
const handleCreateSparkShadow = (a: Account) => {
  creatingShadowAcc.value = a
  showCreateShadowDialog.value = true
}
const confirmCreateSparkShadow = async () => {
  const a = creatingShadowAcc.value
  if (!a) return
  try {
    await adminAPI.accounts.createSparkShadow(a.id, { name: `${a.name} (Spark)` })
    showCreateShadowDialog.value = false
    creatingShadowAcc.value = null
    appStore.showSuccess(t('admin.accounts.createSparkShadowSuccess'))
    reload()
  } catch (error: any) {
    console.error('Failed to create spark shadow:', error)
    appStore.showError(error?.response?.data?.message || t('admin.accounts.createSparkShadowFailed'))
  }
}
const handleDelete = (a: Account) => { deletingAcc.value = a; showDeleteDialog.value = true }
// Operator-owned pause (accounts.extra.schedulable_manual_off): automatic
// recovery never reopens it, so the list marks it apart from automatic pauses.
const isManualSchedulingOff = (account: Account) => {
  if (account.schedulable) return false
  const marker = (account.extra as Record<string, unknown> | undefined)?.schedulable_manual_off
  return typeof marker === 'object' && marker !== null && !Array.isArray(marker)
}
const getRateGuardPause = (account: Account) => {
  if (account.schedulable) return null
  const pause = (account.extra as Record<string, unknown> | undefined)?.upstream_rate_guard_pause
  if (typeof pause !== 'object' || pause === null || Array.isArray(pause)) return null
  return pause as {
    reason?: string
    upstream_rate?: number
    threshold?: number
    group_id?: number | null
    group_name?: string
    at?: string
  }
}
const formatRateGuardPauseHint = (pause: {
  reason?: string
  upstream_rate?: number
  threshold?: number
  group_id?: number | null
  group_name?: string
}) => {
  const rate = formatMultiplier(pause.upstream_rate ?? 0)
  const threshold = formatMultiplier(pause.threshold ?? 0)
  if (pause.reason === 'exceeded_selling_price') {
    return t('admin.accounts.schedulableRateGuardPauseHintSelling', {
      rate,
      threshold,
      group: pause.group_name || `#${pause.group_id ?? ''}`
    })
  }
  return t('admin.accounts.schedulableRateGuardPauseHintCustom', { rate, threshold })
}
const confirmDelete = async () => {
  if (!deletingAcc.value) return
  const deletingID = deletingAcc.value.id
  // Invalidate any auto-refresh snapshot taken before the delete commits.
  bumpListMutationEpoch()
  try {
    await adminAPI.accounts.delete(deletingID)
    invalidateViewCache('admin:dashboard:init')
    bumpListMutationEpoch()
    accounts.value = accounts.value.filter(account => account.id !== deletingID)
    removeSelectedAccounts([deletingID])
    showDeleteDialog.value = false
    deletingAcc.value = null
    reload()
  } catch (error) {
    console.error('Failed to delete account:', error)
  }
}
const handleToggleSchedulable = async (a: Account) => {
  if (shouldConfirmImmediateSchedulableToggle(timerScheduleState.get(a.id))
    && !(await confirm(t('admin.accounts.timer.manualOverrideConfirm')))) return
  const nextSchedulable = !a.schedulable
  togglingSchedulable.value = a.id
  bumpListMutationEpoch()
  try {
    const updated = await adminAPI.accounts.setSchedulable(a.id, nextSchedulable)
    timerRefreshKey.value++
    void refreshTimerSummariesBatch()
    updateSchedulableInList([a.id], updated?.schedulable ?? nextSchedulable)
    if (updated?.extra) {
      // Reconcile only the operator-owned pause marker from the server response
      // so newer unrelated extra fields (e.g. upstream_billing_probe) that
      // landed while setSchedulable was in flight are never clobbered.
      const serverManualOff = (updated.extra as Record<string, unknown>).schedulable_manual_off
      const serverRateGuardPause = (updated.extra as Record<string, unknown>).upstream_rate_guard_pause
      accounts.value = accounts.value.map((account) => {
        if (account.id !== a.id) return account
        const mergedExtra: Record<string, unknown> = { ...((account.extra as Record<string, unknown> | undefined) ?? {}) }
        if (serverManualOff && typeof serverManualOff === 'object' && !Array.isArray(serverManualOff)) {
          mergedExtra.schedulable_manual_off = serverManualOff
        } else {
          delete mergedExtra.schedulable_manual_off
        }
        if (serverRateGuardPause && typeof serverRateGuardPause === 'object' && !Array.isArray(serverRateGuardPause)) {
          mergedExtra.upstream_rate_guard_pause = serverRateGuardPause
        } else {
          delete mergedExtra.upstream_rate_guard_pause
        }
        return { ...account, extra: mergedExtra }
      })
    }
    enterAutoRefreshSilentWindow()
  } catch (error) {
    console.error('Failed to toggle schedulable:', error)
    appStore.showError(t('admin.accounts.failedToToggleSchedulable'))
  } finally {
    togglingSchedulable.value = null
  }
}
const handleShowTempUnsched = (a: Account) => { tempUnschedAcc.value = a; showTempUnsched.value = true }
const handleTempUnschedReset = async (updated: Account) => {
  showTempUnsched.value = false
  tempUnschedAcc.value = null
  patchAccountInList(updated)
  enterAutoRefreshSilentWindow()
}
const formatExpiresAt = (value: number | null) => {
  if (!value) return '-'
  return formatDateTime(
    new Date(value * 1000),
    {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    },
    'sv-SE'
  )
}
const isExpired = (value: number | null) => {
  if (!value) return false
  return value * 1000 <= Date.now()
}
// 所绑定代理的有效期(逻辑同 /admin/proxies,见 utils/proxyExpiry):危险红、临近黄,其余为普通文字。
const proxyExpiryColor = (p: AccountProxy): 'error' | 'warning' | 'neutral' => {
  const level = proxyExpiryBadgeClass(p.expires_at, p.status)
  if (level.includes('badge-danger')) return 'error'
  if (level.includes('badge-warning')) return 'warning'
  return 'neutral'
}
const proxyExpiryText = (p: AccountProxy): string => {
  const { key, params } = proxyExpiryLabelKey(p.expires_at, p.status)
  return params ? t(key, params) : t(key)
}

interface AccountSchedulerScoreDisplayRow {
  key: string
  groupLabel: string
  baseLabel: string
  stickyLabel: string
  title: string
}

interface AccountRowViewMeta {
  homepageUrl: string
  displayEmail: string
  emailTitle: string
  openAIAuthMode: string | undefined
  planType: string | undefined
  upstreamKind: ReturnType<typeof upstreamKindOf>
  antigravityTierLabel: string | null
  antigravityTierColor: BadgeProps['color']
  vendorFingerprintBadge: string
  zeroOutputPolicyBadge: { label: string; className: string } | null
  hasPlatformSubBadges: boolean
  openAICompactMeta: { label: string; className: string; dotClass: string } | null
  openAICompactTitle: string
  manualSchedulingOff: boolean
  rateGuardPauseHint: string | null
  groups: AdminGroup[]
  proxyExpiryColor: 'error' | 'warning' | 'neutral' | null
  proxyExpiryText: string
  proxyExpiresAtFormatted: string
  rateMultiplierFormatted: string
  schedulerScoreRows: AccountSchedulerScoreDisplayRow[]
  createdAtFormatted: string
  expiresAtFormatted: string
  expired: boolean
}

const buildAccountRowMeta = (row: AccountListItem, nowMs: number): AccountRowViewMeta => {
  const displayEmail = accountDisplayEmail(row)
  const upstreamKind = upstreamKindOf(row as Account)
  const antigravityTierLabel = getAntigravityTierLabel(row)
  const vendorFingerprintBadge = getVendorFingerprintBadge(row)
  const zeroOutputPolicyBadge = getZeroOutputPolicyBadge(row)
  const openAICompactMeta = getOpenAICompactMeta(row)
  const rateGuardPause = getRateGuardPause(row as Account)
  const proxy = row.proxy
  const scoreRows = getSchedulerScoreRows(row as Account).map((score) => {
    const groupLabel = formatSchedulerScoreGroup(score)
    const baseLabel = formatSchedulerScore(score.base_score)
    const stickyLabel = formatStickySchedulerScore(score)
    return {
      key: String(score.group_id),
      groupLabel,
      baseLabel,
      stickyLabel,
      title: `${groupLabel} / ${baseLabel} / ${stickyLabel}`
    }
  })
  const expiresAt = row.expires_at ?? null
  return {
    homepageUrl: accountHomepageUrl(row as Account),
    displayEmail,
    emailTitle: displayEmail + (row.parent_chatgpt_account_id ? ' · ' + row.parent_chatgpt_account_id : ''),
    openAIAuthMode: getOpenAIAuthMode(row),
    planType: getAccountPlanType(row),
    upstreamKind,
    antigravityTierLabel,
    antigravityTierColor: antigravityTierLabel ? getAntigravityTierColor(row) : 'neutral',
    vendorFingerprintBadge,
    zeroOutputPolicyBadge,
    hasPlatformSubBadges: Boolean(
      upstreamKind || antigravityTierLabel || vendorFingerprintBadge || zeroOutputPolicyBadge
    ),
    openAICompactMeta,
    openAICompactTitle: openAICompactMeta ? getOpenAICompactTitle(row) : '',
    manualSchedulingOff: isManualSchedulingOff(row as Account),
    rateGuardPauseHint: rateGuardPause ? formatRateGuardPauseHint(rateGuardPause) : null,
    groups: accountGroupsForRow(row),
    proxyExpiryColor: proxy && proxy.expires_at ? proxyExpiryColor(proxy) : null,
    proxyExpiryText: proxy && proxy.expires_at ? proxyExpiryText(proxy) : '',
    proxyExpiresAtFormatted: proxy && proxy.expires_at ? formatDateTime(proxy.expires_at) : '',
    rateMultiplierFormatted: formatMultiplier(row.rate_multiplier ?? 1),
    schedulerScoreRows: scoreRows,
    createdAtFormatted: formatDateTime(row.created_at),
    expiresAtFormatted: formatExpiresAt(expiresAt),
    expired: Boolean(expiresAt && expiresAt * 1000 <= nowMs)
  }
}

const accountRowMetaMap = computed(() => {
  const nowMs = upstreamBillingNow.value
  const map = new WeakMap<AccountListItem, AccountRowViewMeta>()
  for (const row of accounts.value) {
    map.set(toRaw(row), buildAccountRowMeta(row, nowMs))
  }
  return map
})

const getAccountRowMeta = (row: AccountListItem): AccountRowViewMeta =>
  accountRowMetaMap.value.get(toRaw(row)) ?? buildAccountRowMeta(row, upstreamBillingNow.value)

// 表格滚动时关闭行操作菜单（顶部工具菜单由 UDropdownMenu 自己定位和关闭）。
const handleScroll = (event: Event) => {
  // Capturing window scroll also sees the table's own scroll container, which fires on
  // every frame while scrolling. Nothing to do unless the row menu is open.
  if (!menu.show) return
  if (event.target instanceof Element && event.target.closest('.action-menu-content')) return
  menu.show = false
}

// Prewarm the heaviest account modals during browser idle slices (respecting saveData
// and cleaning up timers/idle callbacks automatically on unmount) so first clicks open instantly.
const idleAccountModalsPrewarm = useIdleModalPrewarm(
  [createAccountModal, editAccountModal, bulkEditAccountModal],
  { delayMs: 800, stepGapMs: 150, timeoutMs: 3000 }
)

// The bulk bar renders twice (toolbar actions, footer selection helpers); both share these handlers.
const bulkActionListeners = {
  delete: handleBulkDelete,
  'reset-status': handleBulkResetStatus,
  'refresh-token': handleBulkRefreshToken,
  'probe-upstream-billing': handleBulkProbeUpstreamBilling,
  'test-models': openBatchTestModal,
  'edit-selected': openBulkEditSelected,
  'edit-filtered': openBulkEditFiltered,
  clear: clearSelection,
  'select-page': selectPage,
  'select-all-results': handleSelectAllResults,
  'toggle-schedulable': handleBulkToggleSchedulable
}

onMounted(async () => {
  if (typeof window !== 'undefined') {
    desktopViewportMediaQuery = window.matchMedia(desktopViewportQuery)
    isDesktopViewport.value = desktopViewportMediaQuery.matches
    desktopViewportListener = (event: MediaQueryListEvent) => {
      isDesktopViewport.value = event.matches
    }
    if (typeof desktopViewportMediaQuery.addEventListener === 'function') {
      desktopViewportMediaQuery.addEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.addListener(desktopViewportListener)
    }
  }

  initialSilentRefresh.value = hasLoadedOnce.value
  void load().finally(() => {
    initialSilentRefresh.value = false
  })
  loadUpstreamBillingProbeGlobalState()
  const [proxiesResult, groupsResult] = await Promise.allSettled([
    adminAPI.proxies.getAll(),
    adminAPI.groups.getAll()
  ])
  if (proxiesResult.status === 'fulfilled') {
    proxies.value = proxiesResult.value
  } else if (isSilentStepUpReadError(proxiesResult.reason)) {
    // 代理下拉的后台读被要求二次验证：保留空列表降级，不弹 TOTP。
    proxies.value = []
  } else {
    console.error('Failed to load proxies:', proxiesResult.reason)
  }
  if (groupsResult.status === 'fulfilled') {
    groups.value = groupsResult.value
  } else {
    console.error('Failed to load groups:', groupsResult.reason)
  }
  window.addEventListener('scroll', handleScroll, true)
  if (typeof document !== 'undefined') {
    accountsVisibilityChangeListener = () => {
      if (!document.hidden) {
        upstreamBillingNow.value = Date.now()
      }
    }
    document.addEventListener('visibilitychange', accountsVisibilityChangeListener)
  }
  idleAccountModalsPrewarm.start()

  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
  }
})

onUnmounted(() => {
  clearPendingReloadDebounce()
  subsiteLookupSeq += 1
  clearTimeout(timerListRefresh)
  if (accountDetailPrefetchTimer !== null) {
    clearTimeout(accountDetailPrefetchTimer)
    accountDetailPrefetchTimer = null
  }
  idleAccountModalsPrewarm.cancel()
  upstreamBillingRateAbortController?.abort()
  upstreamHostCatalogAbortController?.abort()
  cacheStatsAbortController?.abort()
  if (usageBatchFlushTimer !== null) {
    clearTimeout(usageBatchFlushTimer)
    usageBatchFlushTimer = null
  }
  pendingUsageBatchIds.clear()
  pendingForcedUsageBatchIds.clear()
  window.removeEventListener('scroll', handleScroll, true)
  if (accountsVisibilityChangeListener && typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', accountsVisibilityChangeListener)
    accountsVisibilityChangeListener = null
  }
  if (desktopViewportMediaQuery && desktopViewportListener) {
    if (typeof desktopViewportMediaQuery.removeEventListener === 'function') {
      desktopViewportMediaQuery.removeEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.removeListener(desktopViewportListener)
    }
  }
  desktopViewportListener = null
  desktopViewportMediaQuery = null
})
</script>

<style scoped>
/* Keep the expanded filter tray and table seated snugly beneath the teleported toolbar. */
:global(.console-frame .signal-main:has(> .accounts-workspace)) {
  padding-top: 12px;
}

@media (max-width: 639px) {
  :global(.console-frame .signal-main:has(> .accounts-workspace)) {
    padding-top: 10px;
  }
}

.accounts-workspace {
  width: 100%;
  max-width: none;
  min-width: 0;
  gap: 12px;
}

/* Collapse empty teleported header/filter wrappers so TablePageLayout never inserts a ghost gap. */
.accounts-workspace :deep(.layout-section-fixed:first-child:not(:has(*))),
.accounts-workspace :deep(.layout-section-fixed:has(> .account-table-filters--idle):not(:has(> :not(.account-table-filters)))) {
  display: none;
}

.accounts-workspace :deep(.account-table-filters--idle + *) {
  margin-top: 0;
}

.accounts-workspace :deep(.layout-section-scrollable),
.accounts-workspace :deep(.table-scroll-container) {
  width: 100%;
  max-width: none;
  min-width: 0;
}

.accounts-workspace :deep(.layout-section-scrollable) {
  overflow: hidden;
}

.accounts-table-stage :deep(.table-wrapper) {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  overflow-x: auto;
}

.accounts-table-stage :deep([data-data-table] > table > thead > tr > th) {
  padding-block: 9px !important;
  padding-inline: 8px !important;
  font-size: 12px !important;
  font-weight: 600 !important;
  letter-spacing: 0.01em;
  color: var(--ui-text-muted) !important;
  white-space: nowrap;
}

.accounts-table-stage :deep([data-data-table] > table > tbody > tr > td) {
  padding-block: 10px !important;
  padding-inline: 8px !important;
  vertical-align: middle;
}

.accounts-table-stage :deep([data-data-table] > table > thead > tr > th:first-child),
.accounts-table-stage :deep([data-data-table] > table > tbody > tr > td:first-child) {
  padding-inline-start: 10px !important;
  padding-inline-end: 4px !important;
}

.accounts-table-stage :deep([data-data-table] > table > thead > tr > th.data-table-pin-end),
.accounts-table-stage :deep([data-data-table] > table > tbody > tr > td.data-table-pin-end) {
  padding-inline-start: 8px !important;
  padding-inline-end: 10px !important;
}

.accounts-table-stage {
  display: flex;
  width: 100%;
  max-width: 100%;
  min-height: 0;
  min-width: 0;
  flex: 1 1 auto;
  flex-direction: column;
  overflow: hidden;
  border-radius: 12px;
}

.accounts-table-stage--grouped {
  border-radius: 0;
}

.accounts-upstream-groups {
  display: flex;
  min-height: 0;
  min-width: 0;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 12px;
  overflow-y: auto;
  padding-bottom: 4px;
}

.accounts-upstream-toolbar {
  display: flex;
  flex-shrink: 0;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  border-radius: 12px;
  border: 1px solid var(--ui-border);
  background: color-mix(in srgb, var(--ui-bg-elevated) 65%, transparent);
  padding: 8px 12px;
}

.accounts-upstream-toolbar-controls {
  display: flex;
  min-width: 0;
  flex-shrink: 0;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 8px;
}

.accounts-upstream-locator {
  width: 268px;
  max-width: 100%;
  min-width: 0;
}

.accounts-upstream-locator :deep(.select-menu-trigger) {
  border-radius: 0.75rem;
}

@media (max-width: 767px) {
  .accounts-upstream-toolbar-controls {
    width: 100%;
    justify-content: space-between;
  }

  .accounts-upstream-locator {
    flex: 1 1 100%;
    width: 100%;
  }
}

.accounts-upstream-group-card {
  display: flex;
  flex-shrink: 0;
  min-width: 0;
  flex-direction: column;
  overflow: hidden;
  border-radius: 12px;
  border: 1px solid var(--ui-border);
  background: var(--ui-bg);
  content-visibility: auto;
  contain-intrinsic-size: auto 480px;
}

.accounts-upstream-group-header {
  display: flex;
  min-width: 0;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  background: color-mix(in srgb, var(--ui-bg-elevated) 60%, transparent);
  padding: 10px 14px;
}

.accounts-upstream-group-body {
  min-width: 0;
  overflow-x: auto;
}

.accounts-upstream-group-body--virtualized :deep([data-data-table]) {
  max-height: min(68vh, 720px);
  overflow-y: auto;
}

@media (max-width: 767px) {
  .accounts-upstream-group-body {
    padding: 10px;
  }
}

/* Footer: selected count + selection helpers above the pager, like the template's
   "n of m row(s) selected" line. */
.accounts-footer {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 6px;
}

.accounts-footer > :first-child {
  padding-inline: 4px;
}

@media (max-width: 767px) {
  .accounts-workspace {
    gap: 10px;
  }
}
</style>

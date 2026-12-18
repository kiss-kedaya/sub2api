<template>
  <div
    class="accounts-table-stage"
    :class="{ 'accounts-table-stage--grouped': groupByUpstream && !loading && accounts.length > 0 }"
  >
    <DefineAccountTable v-slot="{ rows, embedded }">
      <DataTable
        :columns="visibleColumns"
        :data="rows"
        :loading="embedded ? false : loading"
        row-key="id"
        :server-side-sort="serverSideSort"
        :default-sort-key="defaultSortKey"
        :default-sort-order="defaultSortOrder"
        :sort-storage-key="sortStorageKey"
        :estimate-row-height="156"
        :overscan="5"
        :virtualize-threshold="embedded ? 1000 : 20"
        :sticky-actions-column="stickyActionsColumn"
        @sort="(key, order) => emit('sort', key, order)"
      >
        <template #header-select>
          <UCheckbox
            v-if="selectable"
            :model-value="embedded ? getRowsSelectState(rows) : headerSelectState"
            :disabled="readOnly"
            :aria-label="t('common.selectAll')"
            @click.stop
            @update:model-value="embedded ? emit('toggle-select-rows', rows) : emit('toggle-select-all-visible', Boolean($event))"
          />
        </template>

        <template #cell-select="{ row }">
          <UCheckbox
            v-if="selectable"
            :model-value="isSelected(row.id)"
            :disabled="readOnly"
            :aria-label="row.name"
            @update:model-value="emit('toggle-select', row.id)"
          />
        </template>

        <template #cell-id="{ value }">
          <span class="whitespace-nowrap font-mono text-xs tabular-nums text-muted">
            <span class="text-dimmed">#</span>{{ value }}
          </span>
        </template>

        <template #cell-name="{ row, value }">
          <div class="flex min-w-0 max-w-[190px] flex-col">
            <div class="flex min-w-0 items-center gap-1">
              <HelpTooltip
                v-if="accountHomepageUrl(row)"
                :content="accountHomepageUrl(row)"
                width-class="w-max max-w-sm wrap-anywhere"
                class="ml-0! min-w-0 max-w-[160px] self-start"
              >
                <template #trigger>
                  <a
                    :href="accountHomepageUrl(row)"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex min-w-0 max-w-[160px] items-center gap-1 overflow-hidden border-b border-dotted border-accented/60 font-medium text-highlighted transition-colors hover:border-primary/70 hover:text-primary"
                  >
                    <span class="min-w-0 truncate" :title="value">{{ value }}</span>
                  </a>
                </template>
              </HelpTooltip>
              <span v-else class="min-w-0 truncate font-medium text-highlighted" :title="value">{{ value }}</span>
              <button
                v-if="copyableNameId"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('common.copy')"
                :data-testid="`copy-account-name-${row.id}`"
                @click.stop="emit('copy-value', String(row.name || ''))"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
            <div
              v-if="accountDisplayEmail(row) || isIdColumnHidden || (copyableNameId && accountBaseUrl(row))"
              class="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-muted"
            >
              <button
                v-if="copyableNameId && isIdColumnHidden"
                type="button"
                class="rounded bg-elevated px-1 py-0.5 font-mono text-[11px] tabular-nums text-muted hover:text-primary"
                :data-testid="`copy-account-id-${row.id}`"
                @click.stop="emit('copy-value', String(row.id))"
              >
                #{{ row.id }}
              </button>
              <span v-else-if="isIdColumnHidden" class="font-mono">#{{ row.id }}</span>
              <span
                v-if="accountDisplayEmail(row)"
                class="max-w-[155px] truncate"
                :title="accountDisplayEmail(row)"
              >
                {{ accountDisplayEmail(row) }}
              </span>
              <span
                v-else-if="copyableNameId && accountBaseUrl(row)"
                class="inline-flex min-w-0 max-w-full items-center gap-1"
              >
                <span class="min-w-0 max-w-[130px] truncate font-mono">{{ accountBaseUrl(row) }}</span>
                <button
                  type="button"
                  class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                  :data-testid="`copy-account-url-${row.id}`"
                  @click.stop="emit('copy-value', accountBaseUrl(row))"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </span>
            </div>
            <p v-if="row.status === 'error' && row.error_message && caps.allowInlineStatusToggle" class="mt-0.5 line-clamp-2 text-xs text-error">
              {{ row.error_message }}
            </p>
          </div>
        </template>

        <template #cell-notes="{ value }">
          <span v-if="value" :title="value" class="block max-w-[180px] truncate text-sm text-default">{{ value }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-platform_type="{ row }">
          <div class="flex min-w-0 flex-col items-start gap-1">
            <PlatformTypeBadge
              :platform="row.platform"
              :type="row.type"
              :privacy-mode="caps.allowPrivacyFilter ? (row.extra?.privacy_mode || row.parent_privacy_mode) : undefined"
              :subscription-expires-at="caps.allowOAuthCredActions ? (row.credentials?.subscription_expires_at || row.parent_subscription_expires_at) : undefined"
            />
            <div v-if="upstreamKindOf(row) || isPoolMode(row)" class="flex flex-wrap items-center gap-1">
              <UpstreamKindBadge v-if="upstreamKindOf(row)" :kind="upstreamKindOf(row)!" :white-label="mode === 'subsite'" />
              <UBadge
                v-if="isPoolMode(row)"
                color="info"
                variant="subtle"
                size="sm"
                icon="i-lucide-layers"
                class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset ring-black/[0.06] dark:ring-white/[0.08]"
                :title="poolModeTitle(row)"
                data-testid="account-pool-mode-badge"
              >
                {{ t('admin.accounts.poolMode') }}
              </UBadge>
            </div>
          </div>
        </template>

        <template #cell-capacity="{ row }">
          <AccountCapacityCell :account="asAccount(row)" />
        </template>

        <template #cell-status="{ row }">
          <div class="flex items-center gap-1.5">
            <USwitch
              v-if="caps.allowInlineStatusToggle"
              :model-value="row.status === 'active'"
              size="xs"
              :disabled="readOnly || togglingStatusId === row.id"
              :data-testid="`toggle-account-status-${row.id}`"
              @update:model-value="(val: boolean) => emit('toggle-status', row, val)"
            />
            <AccountStatusIndicator :account="asAccount(row)" @show-temp-unsched="emit('show-temp-unsched', row)" />
          </div>
        </template>

        <template #cell-schedulable="{ row }">
          <div class="inline-flex items-center gap-1 whitespace-nowrap">
            <USwitch
              :model-value="Boolean(row.schedulable)"
              :disabled="readOnly || togglingSchedulableId === row.id"
              size="sm"
              :title="row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')"
              :aria-label="row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')"
              :data-testid="`toggle-account-schedulable-${row.id}`"
              @update:model-value="(val: boolean) => emit('toggle-schedulable', row, val)"
            />
            <UBadge
              v-if="isManualSchedulingOff(row)"
              color="warning"
              variant="subtle"
              size="sm"
              icon="i-lucide-hand"
              class="cursor-help"
              data-testid="schedulable-manual-off"
              :title="t('admin.accounts.schedulableManualOffHint')"
            >
              {{ t('admin.accounts.schedulableManualOff') }}
            </UBadge>
            <UBadge
              v-if="getRateGuardPause(row)"
              color="error"
              variant="subtle"
              size="sm"
              icon="i-lucide-shield-alert"
              class="cursor-help"
              data-testid="schedulable-rate-guard-pause"
              :title="formatRateGuardPauseHint(getRateGuardPause(row)!)"
            >
              {{ t('admin.accounts.schedulableRateGuardPause') }}
            </UBadge>
            <UBadge
              v-if="getBalancePause(row)"
              color="error"
              variant="subtle"
              size="sm"
              icon="i-lucide-wallet"
              class="cursor-help"
              data-testid="schedulable-balance-pause"
              :title="formatBalancePauseHint(getBalancePause(row)!)"
            >
              {{
                mode === 'subsite'
                  ? t('subsiteAdmin.selfOperated.accounts.balanceAlert.autoPauseSummaryBadge')
                  : t('admin.accounts.upstreamBalanceAlert.autoPauseSummaryBadge')
              }}
            </UBadge>
            <UBadge
              v-if="mode === 'subsite' && getQualityPauseCount(row) > 0"
              color="warning"
              variant="subtle"
              size="sm"
              icon="i-lucide-shield-alert"
              class="cursor-help"
              data-testid="schedulable-quality-pause"
              :title="t('subsiteAdmin.selfOperated.accounts.statusBadges.qualityPausedHint', { count: getQualityPauseCount(row) })"
            >
              {{ t('subsiteAdmin.selfOperated.accounts.statusBadges.qualityPaused') }}
            </UBadge>
            <slot name="schedulable-extra" :row="row" />
          </div>
        </template>

        <template #cell-groups="{ row }">
          <AccountGroupsCell :groups="resolveRowGroups(row)" :max-display="3" />
        </template>

        <template v-if="caps.allowTodayStatsColumn" #cell-today_stats="{ row }">
          <slot name="cell-today_stats" :row="row" />
        </template>

        <template v-if="caps.allowUsageColumn" #header-usage="{ column }">
          <slot name="header-usage" :column="column">
            <span>{{ column.label }}</span>
          </slot>
        </template>
        <template v-if="caps.allowUsageColumn" #cell-usage="{ row }">
          <slot name="cell-usage" :row="row" />
        </template>

        <template v-if="caps.allowProxyColumn" #cell-proxy="{ row }">
          <slot name="cell-proxy" :row="row" />
        </template>

        <template v-if="caps.allowSchedulerScoreColumn" #header-scheduler_score="{ column }">
          <slot name="header-scheduler_score" :column="column">
            <span>{{ column.label }}</span>
          </slot>
        </template>
        <template v-if="caps.allowSchedulerScoreColumn" #cell-scheduler_score="{ row }">
          <slot name="cell-scheduler_score" :row="row" />
        </template>

        <template #cell-priority="{ value }">
          <span class="whitespace-nowrap font-mono text-xs font-medium tabular-nums text-default">{{ value }}</span>
        </template>

        <template #cell-rate_multiplier="{ row }">
          <div class="flex flex-col items-start gap-1">
            <span class="inline-flex items-center gap-1.5 whitespace-nowrap font-mono text-xs font-medium tabular-nums text-highlighted">
              <span>{{ formatMultiplier(row.rate_multiplier ?? 1) }}x</span>
              <span
                v-if="row.extra?.upstream_billing_rate_sync_enabled === true"
                class="inline-flex cursor-help items-center gap-1 rounded-md bg-emerald-500/12 px-1.5 py-0.5 font-sans text-[11px] font-medium leading-4 text-emerald-600 ring-1 ring-inset ring-emerald-500/20 dark:bg-emerald-500/15 dark:text-emerald-400"
                :aria-label="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                :title="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                data-testid="account-rate-sync-indicator"
              >
                <UIcon name="i-lucide-link" class="size-3 shrink-0" />
                <span v-if="mode === 'subsite'">{{ t('subsiteAdmin.selfOperated.accounts.statusBadges.rateSync') }}</span>
              </span>
              <span
                v-else-if="mode === 'subsite' && row.type === 'apikey' && row.extra?.upstream_billing_probe_enabled === true"
                class="inline-flex cursor-help items-center gap-1 rounded-md bg-primary/10 px-1.5 py-0.5 font-sans text-[11px] font-medium leading-4 text-primary ring-1 ring-inset ring-primary/20"
                :title="t('subsiteAdmin.selfOperated.accounts.statusBadges.autoProbeHint')"
                data-testid="account-auto-probe-indicator"
              >
                <UIcon name="i-lucide-radar" class="size-3 shrink-0" />
                <span>{{ t('subsiteAdmin.selfOperated.accounts.statusBadges.autoProbe') }}</span>
              </span>
            </span>
            <span
              v-if="mode === 'subsite' && isRateGuardArmed(row)"
              class="inline-flex cursor-help items-center gap-1 rounded-md bg-elevated px-1.5 py-0.5 text-[10px] font-medium leading-3.5 text-muted ring-1 ring-inset ring-default"
              :title="t('subsiteAdmin.selfOperated.accounts.statusBadges.rateGuardArmedHint')"
              data-testid="account-rate-guard-armed"
            >
              <UIcon name="i-lucide-shield-check" class="size-3 shrink-0 text-primary" />
              <span>{{ t('subsiteAdmin.selfOperated.accounts.statusBadges.rateGuardArmed') }}</span>
            </span>
          </div>
        </template>

        <template #header-upstream_billing_rate="{ column }">
          <div class="flex items-center gap-1">
            <span>{{ column.label }}</span>
            <span @click.stop>
              <HelpTooltip
                :content="mode === 'subsite' ? t('subsiteAdmin.selfOperated.accounts.upstreamBillingTrustWarning') : t('admin.accounts.upstreamBilling.trustWarning')"
                width-class="w-80"
              />
            </span>
          </div>
        </template>

        <template #cell-upstream_billing_rate="{ row }">
          <div class="max-w-[176px] space-y-1">
            <UpstreamBillingRateCell
              :account="asAccount(row)"
              :global-probe-enabled="globalProbeEnabled"
              :now="upstreamBillingNow"
              :probing="probingUpstreamBillingIds?.has(row.id) ?? false"
              :read-only="readOnly"
              :can-override-anomaly="caps.allowRateSyncAnomalyOverride && !readOnly"
              :can-edit-account="!readOnly"
              @probe="emit('probe-upstream-billing', row)"
              @override-anomaly="emit('override-rate-anomaly', row)"
              @edit-account="emit('edit', row)"
            />
            <div
              v-if="caps.allowRateSyncAnomalyOverride && getRateSyncRejectedReason(row)"
              class="mt-1 flex flex-col items-start gap-0.5"
              :data-testid="`account-rate-anomaly-${row.id}`"
            >
              <UBadge color="warning" variant="subtle" size="xs" :title="getRateSyncRejectedReason(row)">
                {{ t('admin.accounts.upstreamBilling.rateSyncAnomalyBadge') }}
                ({{ formatMultiplier(getRateSyncRejectedValue(row) ?? 0) }}x)
              </UBadge>
              <UButton
                v-if="!readOnly && getRateSyncRejectedValue(row) !== null"
                size="xs"
                color="warning"
                variant="link"
                class="p-0 text-xs"
                :label="t('admin.accounts.upstreamBilling.rateSyncAnomalyOverride')"
                :data-testid="`account-rate-override-${row.id}`"
                @click="emit('override-rate-anomaly', row)"
              />
            </div>
          </div>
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
          <div class="flex flex-col items-end gap-1">
            <UpstreamBalanceCell
              :account="asAccount(row)"
              :now="upstreamBillingNow"
              :probing="probingUpstreamBillingIds?.has(row.id) ?? false"
              :read-only="readOnly"
              :white-label="mode === 'subsite'"
              @probe="emit('probe-upstream-billing', row)"
            />
            <template v-if="caps.allowBalanceAlertBadges">
              <UBadge
                v-if="isBalanceAlerting(row)"
                color="warning"
                variant="subtle"
                size="xs"
                icon="i-lucide-triangle-alert"
                :data-testid="`account-balance-alerting-${row.id}`"
              >
                {{ t('admin.accounts.upstreamBalanceAlert.statusAlerting') }}
              </UBadge>
              <UBadge
                v-else-if="getBalanceAlertThresholdText(row)"
                color="neutral"
                variant="outline"
                size="xs"
                icon="i-lucide-bell"
                class="tabular-nums"
                :data-testid="`account-balance-alert-badge-${row.id}`"
              >
                &lt; {{ getBalanceAlertThresholdText(row) }}
              </UBadge>
            </template>
          </div>
        </template>

        <template #cell-last_used_at="{ value }">
          <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ formatRelativeTime(value) }}</span>
        </template>

        <template #cell-created_at="{ value }">
          <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ formatDateTime(value) }}</span>
        </template>

        <template #cell-expires_at="{ row, value }">
          <div class="flex flex-col items-start gap-1">
            <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ formatExpiresAt(value) }}</span>
            <div v-if="isExpired(value) || (row.auto_pause_on_expired && value)" class="flex items-center gap-1">
              <UBadge
                v-if="isExpired(value)"
                color="warning"
                variant="subtle"
                size="sm"
                class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4"
              >
                {{ t('admin.accounts.expired') }}
              </UBadge>
              <UBadge
                v-if="row.auto_pause_on_expired && value"
                color="neutral"
                variant="subtle"
                size="sm"
                class="h-[22px] whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4"
              >
                {{ t('admin.accounts.autoPauseOnExpired') }}
              </UBadge>
            </div>
          </div>
        </template>

        <template #cell-actions="{ row }">
          <slot name="cell-actions" :row="row">
            <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
              <AdminRowAction
                :label="t('admin.accounts.accountDetail.open')"
                icon="eye"
                data-test="open-account-detail"
                @click="emit('open-detail', row)"
              />
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                :disabled="readOnly"
                :data-testid="`edit-account-${row.id}`"
                @click="emit('edit', row)"
              />
              <AdminRowAction
                :label="t('common.more')"
                icon="more"
                :disabled="readOnly"
                :data-testid="`more-account-${row.id}`"
                @click="emit('open-menu', row, $event)"
              />
            </div>
          </slot>
        </template>

        <template #empty>
          <slot name="empty">
            <EmptyState
              icon="i-lucide-server"
              :title="emptyTitle || t('empty.noData')"
              :description="emptyDescription"
              :action-text="readOnly ? undefined : emptyActionText"
              @action="emit('empty-action')"
            />
          </slot>
        </template>
      </DataTable>
    </DefineAccountTable>

    <template v-if="groupByUpstream && !loading && accounts.length > 0">
      <div class="accounts-upstream-groups" data-test="accounts-upstream-groups">
        <div class="accounts-upstream-toolbar" data-test="upstream-group-toolbar">
          <div class="flex min-w-0 items-center gap-2 text-xs text-muted">
            <UIcon name="i-lucide-layers" class="size-4 shrink-0 text-primary" />
            <span class="min-w-0 wrap-anywhere">
              <template v-if="activeUpstreamHostFilter">
                {{
                  t('admin.accounts.upstreamGrouping.filteredScopeSummary', {
                    host: activeUpstreamHostFilterLabel,
                    total: effectiveTotal,
                  })
                }}
              </template>
              <template v-else-if="effectiveTotal > accounts.length">
                {{
                  t('admin.accounts.upstreamGrouping.pageScopeSummary', {
                    groups: upstreamGroups.length,
                    shown: accounts.length,
                    total: effectiveTotal,
                  })
                }}
              </template>
              <template v-else>
                {{
                  t('admin.accounts.upstreamGrouping.allScopeSummary', {
                    groups: upstreamGroups.length,
                    total: accounts.length,
                  })
                }}
              </template>
            </span>
          </div>
          <div class="flex shrink-0 flex-wrap items-center gap-1.5">
            <UButton
              v-if="activeUpstreamHostFilter"
              color="primary"
              variant="soft"
              size="xs"
              icon="i-lucide-x"
              data-test="upstream-group-clear-filter"
              :label="t('admin.accounts.upstreamGrouping.clearFilter')"
              @click="emit('clear-upstream-host-filter')"
            />
            <UButton
              color="neutral"
              variant="ghost"
              size="xs"
              :icon="allUpstreamGroupsCollapsed ? 'i-lucide-chevrons-down-up' : 'i-lucide-chevrons-up-down'"
              data-test="upstream-group-collapse-all"
              :label="
                allUpstreamGroupsCollapsed
                  ? t('admin.accounts.upstreamGrouping.expandAll')
                  : t('admin.accounts.upstreamGrouping.collapseAll')
              "
              @click="toggleCollapseAllUpstreamGroups"
            />
          </div>
        </div>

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
                v-if="selectable"
                :model-value="getRowsSelectState(group.accounts)"
                :disabled="readOnly"
                :aria-label="t('admin.accounts.upstreamGrouping.selectGroup')"
                data-test="upstream-group-select"
                class="shrink-0"
                @click.stop
                @update:model-value="emit('toggle-select-rows', group.accounts)"
              />
              <button
                type="button"
                class="group flex min-w-0 items-center gap-2 rounded-md py-0.5 text-left transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
                :aria-expanded="!collapsedUpstreamGroups.has(group.key)"
                data-test="upstream-group-header-toggle"
                @click="toggleUpstreamGroupCollapse(group.key)"
              >
                <UIcon
                  name="i-lucide-chevron-right"
                  class="size-4 shrink-0 text-muted transition-transform duration-150"
                  :class="{ 'rotate-90': !collapsedUpstreamGroups.has(group.key) }"
                />
                <UIcon
                  :name="group.isDefault ? 'i-lucide-cloud' : 'i-lucide-globe'"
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
              <UpstreamKindBadge v-if="group.upstreamKind" :kind="group.upstreamKind" :white-label="mode === 'subsite'" class="shrink-0" />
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
                <UIcon name="i-lucide-external-link" class="size-3.5" />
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
                v-if="!readOnly && selectable && group.accounts.length > 0"
                :items="getUpstreamGroupActionItems(group)"
                :content="{ align: 'end' }"
                :ui="{ content: 'w-44' }"
                data-test="upstream-group-batch-dropdown"
              >
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-sliders-horizontal"
                  trailing-icon="i-lucide-chevron-down"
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
                :icon="activeUpstreamHostFilter === group.key ? 'i-lucide-filter-x' : 'i-lucide-filter'"
                class="rounded-xl"
                data-test="upstream-group-filter"
                :label="
                  activeUpstreamHostFilter === group.key
                    ? t('admin.accounts.upstreamGrouping.clearFilter')
                    : t('admin.accounts.upstreamGrouping.onlyThisUpstream')
                "
                @click.stop="emit('toggle-upstream-host-filter', group.key)"
              />
            </div>
          </header>

          <div v-if="!collapsedUpstreamGroups.has(group.key)" class="accounts-upstream-group-body">
            <ReuseAccountTable :rows="group.accounts" :embedded="true" />
          </div>
        </section>
      </div>
    </template>
    <ReuseAccountTable v-else :rows="accounts" :embedded="false" />
  </div>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { createReusableTemplate } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import UpstreamBalanceCell from '@/components/account/UpstreamBalanceCell.vue'
import UpstreamBillingRateCell from '@/components/account/UpstreamBillingRateCell.vue'
import UpstreamKindBadge from '@/components/account/UpstreamKindBadge.vue'
import { upstreamKindOf } from '@/components/account/upstreamBalance'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import type { Column } from '@/components/common/types'
import Icon from '@/components/icons/Icon.vue'
import type { Account, AccountListItem, Group, GroupPlatform } from '@/types'
import {
  groupAccountsByUpstream,
  UPSTREAM_DEFAULT_GROUP_KEY,
} from '@/utils/accountUpstreamGroup'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import { formatMultiplier } from '@/utils/formatters'
import { sanitizeUrl } from '@/utils/url'
import {
  resolveAccountTableCapabilities,
  type AccountMode,
  type AccountTableCapabilities,
} from './accountCapabilities'

type AccountRow = Account | AccountListItem

type GroupSummary = Pick<Group, 'id' | 'name' | 'platform' | 'subscription_type' | 'rate_multiplier'>

const props = withDefaults(
  defineProps<{
    accounts: AccountRow[]
    columns: Column[]
    hiddenColumns?: ReadonlySet<string>
    loading?: boolean
    readOnly?: boolean
    selectable?: boolean
    selectedIds?: number[]
    total?: number
    groupByUpstream?: boolean
    activeUpstreamHostFilter?: string
    serverSideSort?: boolean
    defaultSortKey?: string
    defaultSortOrder?: 'asc' | 'desc'
    sortStorageKey?: string
    stickyActionsColumn?: boolean
    mode?: AccountMode
    capabilities?: Partial<AccountTableCapabilities>
    groupsById?: ReadonlyMap<number, GroupSummary>
    togglingSchedulableId?: number | null
    togglingStatusId?: number | null
    probingUpstreamBillingIds?: ReadonlySet<number>
    upstreamBillingNow?: number
    globalProbeEnabled?: boolean
    copyableNameId?: boolean
    emptyTitle?: string
    emptyDescription?: string
    emptyActionText?: string
  }>(),
  {
    loading: false,
    readOnly: false,
    selectable: true,
    selectedIds: () => [],
    groupByUpstream: false,
    activeUpstreamHostFilter: '',
    serverSideSort: true,
    defaultSortKey: 'name',
    defaultSortOrder: 'asc',
    stickyActionsColumn: true,
    mode: 'admin',
    togglingSchedulableId: null,
    togglingStatusId: null,
    upstreamBillingNow: () => Date.now(),
    globalProbeEnabled: true,
    copyableNameId: false,
  },
)

const emit = defineEmits<{
  sort: [key: string, order: 'asc' | 'desc']
  'toggle-select': [id: number]
  'toggle-select-rows': [rows: AccountRow[]]
  'toggle-select-all-visible': [checked: boolean]
  'toggle-upstream-host-filter': [hostKey: string]
  'clear-upstream-host-filter': []
  'upstream-group-batch-action': [
    payload: {
      host: string
      accountIds: number[]
      action: 'enable' | 'disable' | 'enable_schedulable' | 'disable_schedulable'
    },
  ]
  'toggle-schedulable': [account: AccountRow, next: boolean]
  'toggle-status': [account: AccountRow, next: boolean]
  'probe-upstream-billing': [account: AccountRow]
  'override-rate-anomaly': [account: AccountRow]
  'show-temp-unsched': [account: AccountRow]
  'open-detail': [account: AccountRow]
  edit: [account: AccountRow]
  'open-menu': [account: AccountRow, event: MouseEvent]
  'copy-value': [value: string, message?: string]
  'empty-action': []
}>()

const { t } = useI18n()
const [DefineAccountTable, ReuseAccountTable] = createReusableTemplate<{
  rows: AccountRow[]
  embedded: boolean
}>()

const caps = computed(() => resolveAccountTableCapabilities(props.capabilities, props.mode))

const visibleColumns = computed<Column[]>(() => {
  const hidden = props.hiddenColumns
  return props.columns
    .filter((col) => {
      if (col.key === 'select' && !props.selectable) return false
      if (col.key === 'select' || col.key === 'name' || col.key === 'actions') return true
      if (hidden && hidden.has(col.key)) return false
      return true
    })
    .map((col) =>
      col.key === 'upstream_balance' && !col.class
        ? { ...col, class: 'text-right' }
        : col
    )
})

const isIdColumnHidden = computed(() => {
  if (props.hiddenColumns) return props.hiddenColumns.has('id')
  return !visibleColumns.value.some((col) => col.key === 'id')
})

const selectedSet = computed(() => new Set(props.selectedIds))
const isSelected = (id: number) => selectedSet.value.has(id)

function getRowsSelectState(rows: readonly AccountRow[]): boolean | 'indeterminate' {
  if (rows.length === 0) return false
  let count = 0
  for (const row of rows) {
    if (selectedSet.value.has(row.id)) count += 1
  }
  if (count === 0) return false
  if (count === rows.length) return true
  return 'indeterminate'
}

const headerSelectState = computed(() => getRowsSelectState(props.accounts))

const effectiveTotal = computed(() =>
  typeof props.total === 'number' && Number.isFinite(props.total) ? props.total : props.accounts.length,
)

const upstreamGroups = computed(() =>
  props.groupByUpstream ? groupAccountsByUpstream(props.accounts, props.upstreamBillingNow) : [],
)

const activeUpstreamHostFilterLabel = computed(() =>
  props.activeUpstreamHostFilter === UPSTREAM_DEFAULT_GROUP_KEY
    ? t('admin.accounts.upstreamGrouping.defaultHost')
    : props.activeUpstreamHostFilter,
)

const collapsedUpstreamGroups = reactive(new Set<string>())
const allUpstreamGroupsCollapsed = computed(
  () =>
    upstreamGroups.value.length > 0 &&
    upstreamGroups.value.every((group) => collapsedUpstreamGroups.has(group.key)),
)

function toggleUpstreamGroupCollapse(key: string) {
  if (collapsedUpstreamGroups.has(key)) collapsedUpstreamGroups.delete(key)
  else collapsedUpstreamGroups.add(key)
}

function toggleCollapseAllUpstreamGroups() {
  if (allUpstreamGroupsCollapsed.value) {
    collapsedUpstreamGroups.clear()
    return
  }
  for (const group of upstreamGroups.value) {
    collapsedUpstreamGroups.add(group.key)
  }
}

function getUpstreamGroupActionItems(group: {
  key: string
  host: string
  isDefault: boolean
  accounts: readonly AccountRow[]
}) {
  const host = group.isDefault ? t('admin.accounts.upstreamGrouping.defaultHost') : group.host
  const accountIds = group.accounts.map((acc) => acc.id)
  return [
    [
      {
        label: t('admin.accounts.upstreamGrouping.enableAll'),
        icon: 'i-lucide-circle-check',
        onSelect: () => emit('upstream-group-batch-action', { host, accountIds, action: 'enable' }),
      },
      {
        label: t('admin.accounts.upstreamGrouping.disableAll'),
        icon: 'i-lucide-ban',
        onSelect: () => emit('upstream-group-batch-action', { host, accountIds, action: 'disable' }),
      },
    ],
    [
      {
        label: t('admin.accounts.upstreamGrouping.enableSchedulableAll'),
        icon: 'i-lucide-play',
        onSelect: () =>
          emit('upstream-group-batch-action', { host, accountIds, action: 'enable_schedulable' }),
      },
      {
        label: t('admin.accounts.upstreamGrouping.disableSchedulableAll'),
        icon: 'i-lucide-pause',
        onSelect: () =>
          emit('upstream-group-batch-action', { host, accountIds, action: 'disable_schedulable' }),
      },
    ],
  ]
}

function asAccount(row: AccountRow): Account {
  return row as Account
}

function accountDisplayEmail(row: any): string {
  return row.extra?.email_address || row.extra?.email || row.credentials?.email || row.parent_email || ''
}

function accountBaseUrl(row: AccountRow): string {
  const raw = (row.credentials as Record<string, unknown> | undefined)?.base_url
  return typeof raw === 'string' ? raw.trim() : ''
}

function accountHomepageUrl(row: AccountRow): string {
  if (row.type !== 'apikey' && row.type !== 'upstream') return ''
  const raw = accountBaseUrl(row)
  if (!raw) return ''
  const safe = sanitizeUrl(raw)
  if (!safe) return ''
  try {
    return new URL(safe).origin
  } catch {
    return ''
  }
}

function resolveRowGroups(row: AccountRow): GroupSummary[] {
  if (Array.isArray((row as Account).groups) && (row as Account).groups!.length > 0) {
    return (row as Account).groups as GroupSummary[]
  }
  const ids = Array.isArray(row.group_ids) ? row.group_ids : []
  if (ids.length === 0) return []
  return ids.map((id) => {
    const matched = props.groupsById?.get(id)
    if (matched) return matched
    return {
      id,
      name: `#${id}`,
      platform: (row.platform || 'anthropic') as GroupPlatform,
      rate_multiplier: 1,
      subscription_type: 'standard',
    }
  })
}

function isPoolMode(row: AccountRow): boolean {
  const rowRec = row as AccountRow & { pool_mode?: unknown }
  if (rowRec.pool_mode === true) return true
  const creds = row.credentials as Record<string, unknown> | undefined
  return creds?.pool_mode === true
}

function poolModeTitle(row: AccountRow): string {
  const creds = row.credentials as Record<string, unknown> | undefined
  const retryCount = creds?.pool_mode_retry_count
  const hint = t('admin.accounts.poolModeHint')
  if (typeof retryCount === 'number' && Number.isFinite(retryCount) && retryCount >= 0) {
    return `${hint} (${t('admin.accounts.poolModeRetryCount')}: ${retryCount})`
  }
  return hint
}

function isRateGuardArmed(row: AccountRow): boolean {
  const guard = (row.extra as Record<string, unknown> | undefined)?.upstream_rate_guard as
    | { enabled?: unknown }
    | undefined
  return guard?.enabled === true
}

function getBalancePause(row: AccountRow) {
  if (row.schedulable) return null
  const pause = (row.extra as Record<string, unknown> | undefined)?.upstream_balance_pause
  if (typeof pause !== 'object' || pause === null || Array.isArray(pause)) return null
  return pause as {
    at?: string
    threshold?: number
    balance?: number
    unit?: string
  }
}

function formatBalancePauseHint(pause: {
  at?: string
  threshold?: number
  balance?: number
  unit?: string
}): string {
  const rawThreshold =
    typeof pause.threshold === 'number' && Number.isFinite(pause.threshold)
      ? Number(pause.threshold.toFixed(4)).toString()
      : '0'
  const unit = (pause.unit || 'USD').trim().toUpperCase()
  const threshold = unit === 'USD' || unit === '' ? `$${rawThreshold}` : unit === 'CNY' || unit === 'RMB' ? `¥${rawThreshold}` : `${rawThreshold} ${pause.unit}`
  const time = pause.at ? formatDateTime(pause.at) : '-'
  if (props.mode === 'subsite') {
    return t('subsiteAdmin.selfOperated.accounts.balanceAlert.autoPausedBannerDesc', { threshold, time })
  }
  return t('admin.accounts.upstreamBalanceAlert.autoPausedBannerDesc', { threshold, time })
}

function getQualityPauseCount(row: AccountRow): number {
  if (row.schedulable) return 0
  const extra = row.extra as Record<string, unknown> | undefined
  const raw = extra?.quality_pauses
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) return 0
  return Object.keys(raw as Record<string, unknown>).length
}

function isManualSchedulingOff(row: AccountRow): boolean {
  if (row.schedulable) return false
  const marker = (row.extra as Record<string, unknown> | undefined)?.schedulable_manual_off
  return typeof marker === 'object' && marker !== null && !Array.isArray(marker)
}

function getRateGuardPause(row: AccountRow) {
  if (row.schedulable) return null
  const pause = (row.extra as Record<string, unknown> | undefined)?.upstream_rate_guard_pause
  if (typeof pause !== 'object' || pause === null || Array.isArray(pause)) return null
  return pause as {
    reason?: string
    upstream_rate?: number
    threshold?: number
    group_id?: number | null
    group_name?: string
  }
}

function formatRateGuardPauseHint(pause: {
  reason?: string
  upstream_rate?: number
  threshold?: number
  group_id?: number | null
  group_name?: string
}): string {
  const rate = formatMultiplier(pause.upstream_rate ?? 0)
  const threshold = formatMultiplier(pause.threshold ?? 0)
  if (pause.reason === 'exceeded_selling_price') {
    return t('admin.accounts.schedulableRateGuardPauseHintSelling', {
      rate,
      threshold,
      group: pause.group_name || `#${pause.group_id ?? ''}`,
    })
  }
  return t('admin.accounts.schedulableRateGuardPauseHintCustom', { rate, threshold })
}

function getRateSyncRejectedReason(row: AccountRow): string {
  const probe = (row.extra as Record<string, any> | undefined)?.upstream_billing_probe
  return typeof probe?.rate_sync_rejected_reason === 'string' ? probe.rate_sync_rejected_reason : ''
}

function getRateSyncRejectedValue(row: AccountRow): number | null {
  const probe = (row.extra as Record<string, any> | undefined)?.upstream_billing_probe
  const candidate = probe?.rate_sync_rejected_value
  return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > 0 ? candidate : null
}

function isBalanceAlerting(row: AccountRow): boolean {
  const state = (row.extra as Record<string, any> | undefined)?.upstream_balance_alert_state
  return state?.alerting === true
}

function getBalanceAlertThresholdText(row: AccountRow): string {
  const extra = row.extra as Record<string, any> | undefined
  const cfg = extra?.upstream_balance_alert
  if (!cfg?.enabled || typeof cfg?.threshold !== 'number' || !Number.isFinite(cfg.threshold)) return ''
  const rawUnit =
    (typeof extra?.upstream_balance_alert_state?.unit === 'string' && extra.upstream_balance_alert_state.unit.trim()) ||
    (typeof extra?.upstream_billing_probe?.balance?.data?.unit === 'string' && extra.upstream_billing_probe.balance.data.unit.trim()) ||
    'USD'
  const formatted = Number(cfg.threshold.toFixed(4)).toString()
  const u = rawUnit.toUpperCase()
  if (u === 'USD' || u === '') return `$${formatted}`
  if (u === 'CNY' || u === 'RMB') return `¥${formatted}`
  return `${formatted} ${rawUnit}`
}

function formatExpiresAt(value: number | null | undefined): string {
  if (!value) return '-'
  return formatDateTime(
    new Date(value * 1000),
    {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    },
    'sv-SE',
  )
}

function isExpired(value: number | null | undefined): boolean {
  if (!value) return false
  return value * 1000 <= Date.now()
}
</script>

<style scoped>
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
  border-radius: 10px;
  border: 1px solid var(--ui-border);
  background: color-mix(in srgb, var(--ui-bg-elevated) 65%, transparent);
  padding: 8px 12px;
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

@media (max-width: 767px) {
  .accounts-upstream-group-body {
    padding: 10px;
  }
}
</style>

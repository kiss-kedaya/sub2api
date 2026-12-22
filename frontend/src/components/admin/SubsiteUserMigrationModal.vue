<template>
  <BaseDialog
    :show="show"
    width="wide"
    :title="subsite ? t('admin.subsites.migrationModal.title', { name: subsite.site_name }) : ''"
    :description="t('admin.subsites.migrationModal.subtitle')"
    @close="handleClose"
  >
    <div v-if="subsite" class="space-y-4">
      <UAlert
        v-if="subsite.status !== 'active'"
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :title="t('admin.subsites.migrationModal.inactiveSubsiteWarning', { status: subsite.status })"
        data-testid="migration-inactive-warning"
      />

      <div class="w-full max-w-full min-w-0 overflow-x-auto border-b border-default max-md:[scrollbar-width:none] max-md:[&::-webkit-scrollbar]:hidden">
        <UTabs
          v-model="activeTab"
          :items="tabItems"
          :content="false"
          variant="link"
          class="-mb-px w-max"
          :ui="{
            list: 'border-b-0 flex-nowrap w-max',
            trigger: 'shrink-0 grow-0 whitespace-nowrap',
          }"
        />
      </div>

      <!-- ==================== TAB 1: DRY-RUN PREVIEW & EXECUTE ==================== -->
      <div v-show="activeTab === 'preview'" class="space-y-4" data-testid="migration-panel-preview">
        <!-- Pending Unconfirmed Attempt Recovery Banner -->
        <div
          v-if="pendingAttemptForSubsite"
          class="rounded-xl border border-amber-300/80 bg-amber-50/70 p-3.5 text-xs space-y-2.5 dark:border-amber-500/40 dark:bg-amber-950/30"
          data-testid="migration-pending-attempt-banner"
        >
          <p class="font-semibold text-amber-800 dark:text-amber-200 wrap-anywhere">
            {{
              t('admin.subsites.migrationModal.execute.pendingAttemptTitle', {
                key: pendingAttemptForSubsite.idempotencyKey,
              })
            }}
          </p>
          <p class="text-amber-800/90 dark:text-amber-200/90">
            {{ t('admin.subsites.migrationModal.execute.pendingAttemptDesc') }}
          </p>
          <div class="flex flex-wrap items-center gap-2 pt-0.5">
            <UButton
              size="xs"
              color="warning"
              icon="i-lucide-rotate-cw"
              :loading="executing"
              :disabled="subsite.status !== 'active' || executing"
              :label="t('admin.subsites.migrationModal.execute.retryPendingButton')"
              data-testid="migration-retry-pending-btn"
              @click="() => handleRetryPendingAttempt()"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              :disabled="executing"
              :label="t('admin.subsites.migrationModal.execute.discardPendingButton')"
              data-testid="migration-discard-pending-btn"
              @click="() => handleDiscardPendingAttempt()"
            />
          </div>
        </div>

        <div class="rounded-xl border border-default bg-elevated/50 p-4 space-y-4">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <UFormField :label="t('admin.subsites.migrationModal.filters.registeredAfter')">
              <UInput
                v-model="filters.registered_after"
                type="date"
                class="w-full"
                data-testid="migration-filter-after"
              />
            </UFormField>
            <UFormField :label="t('admin.subsites.migrationModal.filters.registeredBefore')">
              <UInput
                v-model="filters.registered_before"
                type="date"
                class="w-full"
                data-testid="migration-filter-before"
              />
            </UFormField>
            <UFormField :label="t('admin.subsites.migrationModal.filters.limit')">
              <UInput
                v-model.number="filters.limit"
                type="number"
                min="1"
                max="100"
                step="1"
                class="w-full"
                data-testid="migration-filter-limit"
              />
            </UFormField>
          </div>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <UFormField :label="t('admin.subsites.migrationModal.filters.customRatePolicy')">
              <Select
                v-model="filters.custom_rate_policy"
                :options="ratePolicyOptions"
                :searchable="false"
                data-testid="migration-filter-rate-policy"
              />
            </UFormField>
            <UFormField :label="t('admin.subsites.migrationModal.filters.noteLabel')">
              <UInput
                v-model.trim="filters.note"
                maxlength="500"
                class="w-full"
                :placeholder="t('admin.subsites.migrationModal.filters.notePlaceholder')"
                data-testid="migration-filter-note"
              />
            </UFormField>
          </div>

          <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:gap-x-5 sm:gap-y-2">
            <UCheckbox
              v-model="filters.include_negative_balance"
              :label="t('admin.subsites.migrationModal.filters.includeNegativeBalance')"
              data-testid="migration-opt-negative"
            />
            <UCheckbox
              v-model="filters.include_downstream_inviters"
              :label="t('admin.subsites.migrationModal.filters.includeDownstreamInviters')"
              data-testid="migration-opt-downstream"
            />
            <UCheckbox
              v-model="filters.skip_incompatible_key_users"
              :label="t('admin.subsites.migrationModal.filters.skipIncompatibleKeyUsers')"
              data-testid="migration-opt-skip-incompat"
            />
          </div>

          <div class="flex flex-wrap items-center justify-end gap-2 pt-1">
            <UButton
              color="primary"
              variant="soft"
              icon="i-lucide-scan-search"
              :loading="previewLoading"
              :label="t('admin.subsites.migrationModal.filters.runPreview')"
              data-testid="migration-run-preview-btn"
              @click="() => handleRunPreview()"
            />
            <UButton
              v-if="previewResult"
              color="primary"
              icon="i-lucide-user-round-check"
              :loading="executing"
              :disabled="!canExecute"
              :label="t('admin.subsites.migrationModal.execute.button', { count: executableCount })"
              data-testid="migration-execute-btn"
              @click="() => openExecuteConfirm()"
            />
          </div>
        </div>

        <!-- Execution Receipt -->
        <UAlert
          v-if="executeReceipt"
          color="success"
          variant="subtle"
          icon="i-lucide-circle-check"
          :title="t('admin.subsites.migrationModal.execute.successTitle', { id: executeReceipt.batch.id })"
          :description="
            t('admin.subsites.migrationModal.execute.successSummary', {
              matched: executeReceipt.batch.matched_count,
              migrated: executeReceipt.batch.migrated_count,
              skipped: executeReceipt.batch.skipped_count,
            })
          "
          data-testid="migration-execute-receipt"
        />

        <!-- Preview Results -->
        <div v-if="previewResult" class="space-y-4" data-testid="migration-preview-results">
          <!-- KPI Summary Grid -->
          <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-6">
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.totalMatched') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-highlighted">{{ previewResult.summary.total_matched }}</p>
            </div>
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.eligible') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
                {{ previewResult.summary.eligible_count }}
              </p>
            </div>
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.excluded') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-amber-600 dark:text-amber-400">
                {{ previewResult.summary.excluded_count }}
              </p>
            </div>
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.warningUsers') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-highlighted">{{ previewResult.summary.warning_user_count }}</p>
            </div>
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.incompatibleKeys') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-rose-600 dark:text-rose-400">
                {{ previewResult.summary.incompatible_key_count }}
              </p>
            </div>
            <div class="rounded-xl border border-default bg-default p-3">
              <p class="text-[11px] text-muted">{{ t('admin.subsites.migrationModal.summary.preMigrationBalance') }}</p>
              <p class="mt-1 text-lg font-semibold tabular-nums text-highlighted">
                {{ formatSubsiteUsd(previewResult.summary.total_pre_migration_balance, 2) }}
              </p>
            </div>
          </div>

          <!-- Exclusion Buckets -->
          <div
            v-if="exclusionBucketEntries.length > 0"
            class="rounded-xl border border-default bg-default p-3.5 space-y-2"
            data-testid="migration-exclusion-buckets"
          >
            <h4 class="text-xs font-semibold text-highlighted">
              {{ t('admin.subsites.migrationModal.sections.exclusionBuckets') }}
            </h4>
            <div class="flex flex-wrap gap-2">
              <UBadge
                v-for="[reason, count] in exclusionBucketEntries"
                :key="reason"
                color="warning"
                variant="subtle"
                size="sm"
              >
                {{ exclusionReasonLabel(reason) }} · {{ count }}
              </UBadge>
            </div>
          </div>

          <!-- Incompatible API Keys Table -->
          <div
            v-if="previewResult.incompatible_keys.length > 0"
            class="rounded-xl border border-default bg-default overflow-hidden"
            data-testid="migration-incompat-keys-section"
          >
            <div class="border-b border-default bg-elevated/60 px-3.5 py-2.5 text-xs font-semibold text-highlighted">
              {{ t('admin.subsites.migrationModal.sections.incompatibleKeys') }} ({{ previewResult.incompatible_keys.length }})
            </div>
            <div class="overflow-x-auto">
              <table class="w-full min-w-[520px] text-left text-xs">
                <thead class="border-b border-default bg-elevated/40 text-muted">
                  <tr>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.user') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.apiKey') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.group') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.reason') }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-default">
                  <tr v-for="item in previewResult.incompatible_keys" :key="`${item.user_id}-${item.api_key_id}`">
                    <td class="px-3 py-2 text-highlighted wrap-anywhere">
                      {{ item.user_email || `#${item.user_id}` }}
                    </td>
                    <td class="px-3 py-2 text-default wrap-anywhere">
                      {{ item.api_key_name }} <span class="text-muted">(#{{ item.api_key_id }})</span>
                    </td>
                    <td class="px-3 py-2 text-default">
                      {{ item.group_name || `#${item.group_id}` }}
                    </td>
                    <td class="px-3 py-2">
                      <UBadge color="error" variant="subtle" size="xs">{{ keyReasonLabel(item.reason) }}</UBadge>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>

          <!-- Group Rate Comparisons Table -->
          <div
            v-if="previewResult.group_rate_comparisons.length > 0"
            class="rounded-xl border border-default bg-default overflow-hidden"
            data-testid="migration-rate-comparisons-section"
          >
            <div class="border-b border-default bg-elevated/60 px-3.5 py-2.5 text-xs font-semibold text-highlighted">
              {{ t('admin.subsites.migrationModal.sections.rateComparisons') }}
            </div>
            <div class="overflow-x-auto">
              <table class="w-full min-w-[540px] text-left text-xs">
                <thead class="border-b border-default bg-elevated/40 text-muted">
                  <tr>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.group') }}</th>
                    <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.mainRate') }}</th>
                    <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.subsiteRate') }}</th>
                    <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.floorRate') }}</th>
                    <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.affectedKeys') }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-default">
                  <tr v-for="comp in previewResult.group_rate_comparisons" :key="comp.group_id">
                    <td class="px-3 py-2">
                      <div class="flex items-center gap-1.5">
                        <span class="font-medium text-highlighted">{{ comp.group_name || `#${comp.group_id}` }}</span>
                        <UBadge :color="comp.enabled_on_subsite ? 'success' : 'neutral'" variant="subtle" size="xs">
                          {{
                            comp.enabled_on_subsite
                              ? t('admin.subsites.migrationModal.badges.enabled')
                              : t('admin.subsites.migrationModal.badges.disabled')
                          }}
                        </UBadge>
                      </div>
                    </td>
                    <td class="px-3 py-2 text-right tabular-nums text-default">{{ formatSubsiteRate(comp.main_rate) }}</td>
                    <td class="px-3 py-2 text-right tabular-nums text-highlighted">{{ formatSubsiteRate(comp.subsite_rate) }}</td>
                    <td class="px-3 py-2 text-right tabular-nums text-muted">{{ formatSubsiteRate(comp.floor_rate) }}</td>
                    <td class="px-3 py-2 text-right tabular-nums text-default">
                      {{ comp.affected_key_count }} / {{ comp.affected_user_count }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>

          <!-- Candidates Table -->
          <div class="rounded-xl border border-default bg-default overflow-hidden" data-testid="migration-candidates-section">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default bg-elevated/60 px-3.5 py-2.5">
              <span class="text-xs font-semibold text-highlighted">
                {{ t('admin.subsites.migrationModal.sections.candidates') }} ({{ previewResult.candidates.length }})
              </span>
              <span v-if="previewResult.summary.truncated" class="text-[11px] text-amber-600 dark:text-amber-400">
                {{
                  t('admin.subsites.migrationModal.sections.truncatedNotice', {
                    returned: previewResult.summary.returned_count,
                    total: previewResult.summary.total_matched,
                  })
                }}
              </span>
            </div>
            <EmptyState
              v-if="previewResult.candidates.length === 0"
              icon="i-lucide-users"
              :title="t('admin.subsites.migrationModal.execute.noEligible')"
            />
            <div v-else class="max-h-80 overflow-auto">
              <table class="w-full min-w-[560px] text-left text-xs">
                <thead class="sticky top-0 z-10 border-b border-default bg-elevated text-muted">
                  <tr>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.user') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.status') }}</th>
                    <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.balance') }}</th>
                    <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.warnings') }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-default">
                  <tr v-for="cand in previewResult.candidates" :key="cand.user_id">
                    <td class="px-3 py-2">
                      <div class="font-medium text-highlighted wrap-anywhere">{{ cand.email }}</div>
                      <div class="text-[11px] text-muted">#{{ cand.user_id }} · {{ cand.username || '—' }}</div>
                    </td>
                    <td class="px-3 py-2">
                      <UBadge
                        :color="cand.eligible ? 'success' : cand.is_hard_exclusion ? 'error' : 'warning'"
                        variant="subtle"
                        size="xs"
                      >
                        {{
                          cand.eligible
                            ? t('admin.subsites.migrationModal.badges.eligible')
                            : cand.is_hard_exclusion
                              ? t('admin.subsites.migrationModal.badges.hardExcluded')
                              : t('admin.subsites.migrationModal.badges.softSkipped')
                        }}
                      </UBadge>
                    </td>
                    <td class="px-3 py-2 text-right tabular-nums">
                      <div class="text-highlighted">{{ formatSubsiteUsd(cand.balance, 2) }}</div>
                      <div class="text-[11px] text-muted">{{ formatSubsiteUsd(cand.total_recharged, 2) }}</div>
                    </td>
                    <td class="px-3 py-2">
                      <div v-if="!cand.eligible && cand.exclusion_reason" class="text-amber-700 dark:text-amber-300">
                        {{ exclusionReasonLabel(cand.exclusion_reason) }}
                      </div>
                      <div v-else-if="cand.warnings?.length" class="flex flex-wrap gap-1">
                        <UBadge
                          v-for="w in cand.warnings"
                          :key="w"
                          color="warning"
                          variant="outline"
                          size="xs"
                        >
                          {{ warningLabel(w) }}
                        </UBadge>
                      </div>
                      <span v-else class="text-muted">—</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </div>

      <!-- ==================== TAB 2: LEDGER & ROLLBACK ==================== -->
      <div v-show="activeTab === 'history'" class="space-y-4" data-testid="migration-panel-history">
        <div class="flex items-center justify-end">
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            :loading="batchesLoading"
            :label="t('admin.subsites.migrationModal.history.refresh')"
            data-testid="migration-history-refresh-btn"
            @click="() => loadBatches()"
          />
        </div>

        <div v-if="batchesLoading && batches.length === 0" class="flex justify-center py-8">
          <LoadingSpinner />
        </div>
        <EmptyState
          v-else-if="batches.length === 0"
          icon="i-lucide-history"
          :title="t('admin.subsites.migrationModal.history.empty')"
        />
        <div v-else class="space-y-3">
          <div
            v-for="batch in batches"
            :key="batch.id"
            class="rounded-xl border border-default bg-default overflow-hidden"
            :data-testid="`migration-batch-card-${batch.id}`"
          >
            <div class="flex flex-col gap-3 p-3.5 sm:flex-row sm:items-center sm:justify-between">
              <div class="min-w-0 space-y-1">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-mono text-xs font-semibold text-highlighted">#{{ batch.id }}</span>
                  <UBadge :color="batchStatusColor(batch.status)" variant="subtle" size="xs">
                    {{ batchStatusLabel(batch.status) }}
                  </UBadge>
                  <span class="text-xs text-muted">{{ formatSubsiteDateTime(batch.created_at) }}</span>
                </div>
                <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums">
                  <span>
                    {{
                      t('admin.subsites.migrationModal.execute.successSummary', {
                        matched: batch.matched_count,
                        migrated: batch.migrated_count,
                        skipped: batch.skipped_count,
                      })
                    }}
                  </span>
                  <span v-if="batch.rolled_back_count > 0" class="text-amber-600 dark:text-amber-400">
                    ({{ batch.rolled_back_count }} {{ t('admin.subsites.migrationModal.history.itemStatuses.rolled_back') }})
                  </span>
                </div>
                <p v-if="batch.note || batch.actor_email" class="text-xs text-muted wrap-anywhere">
                  {{ batch.actor_email || `#${batch.actor_user_id}` }}<template v-if="batch.note"> · {{ batch.note }}</template>
                </p>
              </div>
              <div class="flex flex-wrap items-center gap-2 shrink-0">
                <UButton
                  size="xs"
                  color="neutral"
                  variant="subtle"
                  :icon="expandedBatchId === batch.id ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
                  :loading="detailLoadingId === batch.id"
                  :label="
                    expandedBatchId === batch.id
                      ? t('admin.subsites.migrationModal.history.collapseItems')
                      : t('admin.subsites.migrationModal.history.expandItems')
                  "
                  :data-testid="`migration-batch-expand-${batch.id}`"
                  @click="() => toggleBatchDetail(batch.id)"
                />
                <UButton
                  v-if="batch.migrated_count > batch.rolled_back_count && subsite.status !== 'closed'"
                  size="xs"
                  color="error"
                  variant="soft"
                  icon="i-lucide-undo-2"
                  :label="t('admin.subsites.migrationModal.history.rollbackBatch')"
                  :data-testid="`migration-batch-rollback-${batch.id}`"
                  @click="() => openRollbackDialog(batch, [])"
                />
              </div>
            </div>

            <!-- Expanded Batch Items -->
            <div
              v-if="expandedBatchId === batch.id && expandedBatchDetail"
              class="border-t border-default bg-elevated/30 p-3 space-y-2.5"
              :data-testid="`migration-batch-items-${batch.id}`"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <UCheckbox
                  v-if="migratedItemsInExpanded.length > 0"
                  :model-value="allExpandedMigratedSelected"
                  :label="t('admin.subsites.migrationModal.history.selectAllMigrated')"
                  @update:model-value="(val: unknown) => toggleSelectAllMigrated(Boolean(val))"
                />
                <UButton
                  v-if="selectedRollbackUserIds.length > 0 && subsite.status !== 'closed'"
                  size="xs"
                  color="error"
                  variant="solid"
                  icon="i-lucide-undo-2"
                  :label="t('admin.subsites.migrationModal.history.rollbackSelected', { count: selectedRollbackUserIds.length })"
                  data-testid="migration-rollback-selected-btn"
                  @click="() => openRollbackDialog(batch, [...selectedRollbackUserIds])"
                />
              </div>

              <div class="max-h-72 overflow-auto rounded-lg border border-default bg-default">
                <table class="w-full min-w-[540px] text-left text-xs">
                  <thead class="sticky top-0 z-10 border-b border-default bg-elevated text-muted">
                    <tr>
                      <th class="w-9 px-2.5 py-2"></th>
                      <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.user') }}</th>
                      <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.status') }}</th>
                      <th class="px-3 py-2 font-medium text-right">{{ t('admin.subsites.migrationModal.columns.snapshot') }}</th>
                      <th class="px-3 py-2 font-medium">{{ t('admin.subsites.migrationModal.columns.warnings') }}</th>
                    </tr>
                  </thead>
                  <tbody class="divide-y divide-default">
                    <tr v-for="item in expandedBatchDetail.items" :key="item.id">
                      <td class="px-2.5 py-2">
                        <UCheckbox
                          v-if="item.status === 'migrated'"
                          :model-value="selectedRollbackUserIds.includes(item.user_id)"
                          :data-testid="`migration-item-check-${item.user_id}`"
                          @update:model-value="(val: unknown) => toggleRollbackItemSelection(item.user_id, Boolean(val))"
                        />
                      </td>
                      <td class="px-3 py-2">
                        <div class="font-medium text-highlighted wrap-anywhere">{{ item.user_email || `#${item.user_id}` }}</div>
                        <div class="text-[11px] text-muted">#{{ item.user_id }} · {{ item.username || '—' }}</div>
                      </td>
                      <td class="px-3 py-2">
                        <UBadge :color="itemStatusColor(item.status)" variant="subtle" size="xs">
                          {{ itemStatusLabel(item.status) }}
                        </UBadge>
                      </td>
                      <td class="px-3 py-2 text-right tabular-nums">
                        <div class="text-highlighted">{{ formatSubsiteUsd(item.pre_balance_snapshot, 2) }}</div>
                        <div class="text-[11px] text-muted">{{ formatSubsiteUsd(item.pre_total_recharged_snapshot, 2) }}</div>
                      </td>
                      <td class="px-3 py-2 text-muted wrap-anywhere">
                        <span v-if="item.skip_reason">{{ exclusionReasonLabel(item.skip_reason) }}</span>
                        <span v-else-if="Object.keys(item.applied_subsite_group_rates || {}).length > 0">
                          {{ formatAppliedRates(item.applied_subsite_group_rates) }}
                        </span>
                        <span v-else>—</span>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>

          <div
            v-if="batchesPages > 1"
            class="flex flex-wrap items-center justify-between gap-2 pt-1 text-xs text-muted"
            data-testid="migration-history-pagination"
          >
            <span class="tabular-nums">{{ batchesPage }} / {{ batchesPages }} ({{ batchesTotal }})</span>
            <div class="flex items-center gap-2">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-chevron-left"
                :disabled="batchesLoading || batchesPage <= 1"
                :label="t('admin.subsites.migrationModal.history.prevPage')"
                data-testid="migration-history-prev-btn"
                @click="() => goBatchesPage(batchesPage - 1)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                trailing-icon="i-lucide-chevron-right"
                :disabled="batchesLoading || batchesPage >= batchesPages"
                :label="t('admin.subsites.migrationModal.history.nextPage')"
                data-testid="migration-history-next-btn"
                @click="() => goBatchesPage(batchesPage + 1)"
              />
            </div>
          </div>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="() => handleClose()" />
      </div>
    </template>
  </BaseDialog>

  <!-- Execute Confirmation Dialog -->
  <ConfirmDialog
    :show="executeConfirmOpen"
    :title="t('admin.subsites.migrationModal.execute.confirmTitle')"
    :message="
      subsite
        ? t('admin.subsites.migrationModal.execute.confirmMessage', {
            name: subsite.site_name,
            count: executableCount,
          })
        : ''
    "
    :confirm-text="t('admin.subsites.migrationModal.execute.confirmButton')"
    :cancel-text="t('common.cancel')"
    @confirm="() => handleConfirmExecute()"
    @cancel="executeConfirmOpen = false"
  />

  <!-- Rollback Dialog -->
  <BaseDialog
    :show="Boolean(rollbackTarget)"
    width="normal"
    :title="rollbackTarget ? t('admin.subsites.migrationModal.rollback.title', { id: rollbackTarget.batch.id }) : ''"
    @close="closeRollbackDialog"
  >
    <div v-if="rollbackTarget" class="space-y-4">
      <p class="text-sm text-muted">
        {{
          rollbackTarget.userIds.length > 0
            ? t('admin.subsites.migrationModal.rollback.scopeSelected', { count: rollbackTarget.userIds.length })
            : t('admin.subsites.migrationModal.rollback.scopeAll', {
                count: Math.max(0, rollbackTarget.batch.migrated_count - rollbackTarget.batch.rolled_back_count),
              })
        }}
      </p>

      <UFormField :label="t('admin.subsites.migrationModal.rollback.reasonLabel')" required>
        <UTextarea
          v-model.trim="rollbackReason"
          :rows="3"
          maxlength="500"
          class="w-full"
          :placeholder="t('admin.subsites.migrationModal.rollback.reasonPlaceholder')"
          data-testid="migration-rollback-reason-input"
        />
      </UFormField>

      <UCheckbox
        v-model="rollbackSkipBlocked"
        :label="t('admin.subsites.migrationModal.rollback.skipBlockedLabel')"
        data-testid="migration-rollback-skip-blocked"
      />

      <!-- Blocked Users Detail Alert (HTTP 409) -->
      <div
        v-if="rollbackBlockedUsers.length > 0"
        class="rounded-xl border border-rose-300/80 bg-rose-50/70 p-3.5 text-xs space-y-2 dark:border-rose-500/40 dark:bg-rose-950/30"
        data-testid="migration-rollback-blocked-list"
      >
        <p class="font-semibold text-rose-700 dark:text-rose-300">
          {{ t('admin.subsites.migrationModal.rollback.blockedTitle', { count: rollbackBlockedUsers.length }) }}
        </p>
        <p class="text-rose-700/90 dark:text-rose-200/90">
          {{ t('admin.subsites.migrationModal.rollback.blockedHint') }}
        </p>
        <ul class="space-y-1.5 pt-1">
          <li
            v-for="bu in rollbackBlockedUsers"
            :key="bu.user_id"
            class="rounded-lg border border-rose-200/80 bg-default px-2.5 py-1.5 dark:border-rose-500/30"
          >
            <div class="font-medium text-highlighted wrap-anywhere">
              {{ bu.user_email || `#${bu.user_id}` }} <span class="text-muted">(#{{ bu.user_id }})</span>
            </div>
            <div class="mt-1 flex flex-wrap gap-1">
              <UBadge v-for="reason in bu.reasons" :key="reason" color="error" variant="subtle" size="xs">
                {{ blockedReasonLabel(reason) }}
              </UBadge>
            </div>
          </li>
        </ul>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="() => closeRollbackDialog()" />
        <UButton
          color="error"
          :loading="rollingBack"
          :label="t('admin.subsites.migrationModal.rollback.confirmButton')"
          data-testid="migration-rollback-confirm-btn"
          @click="() => handleConfirmRollback()"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script lang="ts">
import { reactive as vueReactive } from 'vue'
import type { SubsiteUserMigrationExecutePayload as PendingExecutePayload } from '@/api/admin/subsites'

interface PendingMigrationAttempt {
  payload: PendingExecutePayload
  idempotencyKey: string
  createdAt: string
}

// Survives preview refreshes, filter changes, and modal close/reopen so ambiguous
// network/5xx failures can always be recovered idempotently without duplicate batches.
const pendingMigrationAttempts = vueReactive(new Map<number, PendingMigrationAttempt>())

// Tracks the latest live execute idempotency key per subsite (registered before sending)
// and keys that have already succeeded on the server (bounded FIFO set), preventing a stale
// rejection from a closed modal or superseded retry from resurrecting a resolved key or
// overwriting a newer batch attempt.
const MAX_RESOLVED_MIGRATION_ATTEMPT_KEYS = 500
const activeMigrationAttemptKeys = new Map<number, string>()
const resolvedMigrationAttemptKeys = new Set<string>()

function markMigrationAttemptResolved(key: string) {
  if (resolvedMigrationAttemptKeys.size >= MAX_RESOLVED_MIGRATION_ATTEMPT_KEYS) {
    const oldest = resolvedMigrationAttemptKeys.values().next().value
    if (oldest !== undefined) {
      resolvedMigrationAttemptKeys.delete(oldest)
    }
  }
  resolvedMigrationAttemptKeys.add(key)
}
</script>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import {
  subsitesAPI,
  type AdminSubsiteItem,
  type SubsiteMigrationAppliedRate,
  type SubsiteUserMigrationBatch,
  type SubsiteUserMigrationBatchDetail,
  type SubsiteUserMigrationExecutePayload,
  type SubsiteUserMigrationFilterPayload,
  type SubsiteUserMigrationPreviewResponse,
  type SubsiteUserMigrationRatePolicy,
  type SubsiteUserMigrationRollbackBlockedUser,
} from '@/api/admin/subsites'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteRate,
  formatSubsiteUsd,
} from '@/utils/subsiteFormat'

const props = defineProps<{
  show: boolean
  subsite: AdminSubsiteItem | null
}>()

const emit = defineEmits<{
  close: []
  migrated: []
}>()

const { t, te } = useI18n()
const appStore = useAppStore()

const activeTab = ref<'preview' | 'history'>('preview')
const tabItems = computed(() => [
  { value: 'preview', label: t('admin.subsites.migrationModal.tabs.preview'), icon: 'i-lucide-scan-search' },
  { value: 'history', label: t('admin.subsites.migrationModal.tabs.history'), icon: 'i-lucide-history' },
])

const ratePolicyOptions = computed(() => [
  {
    value: 'drop_to_subsite_l1',
    label: t('admin.subsites.migrationModal.filters.ratePolicies.drop_to_subsite_l1'),
  },
  {
    value: 'carry_over_clamped_to_floor',
    label: t('admin.subsites.migrationModal.filters.ratePolicies.carry_over_clamped_to_floor'),
  },
])

const filters = reactive({
  registered_after: '',
  registered_before: '',
  custom_rate_policy: 'drop_to_subsite_l1' as SubsiteUserMigrationRatePolicy,
  limit: 100,
  include_negative_balance: false,
  include_downstream_inviters: false,
  skip_incompatible_key_users: false,
  note: '',
})

const previewLoading = ref(false)
const previewResult = ref<SubsiteUserMigrationPreviewResponse | null>(null)
const previewFilterSignature = ref('')
const executeConfirmOpen = ref(false)
const executing = ref(false)
const executeReceipt = ref<SubsiteUserMigrationBatchDetail | null>(null)

const batchesLoading = ref(false)
const batches = ref<SubsiteUserMigrationBatch[]>([])
const batchesPage = ref(1)
const batchesPageSize = 20
const batchesTotal = ref(0)
const batchesPages = ref(1)
const expandedBatchId = ref<number | null>(null)
const expandedBatchDetail = ref<SubsiteUserMigrationBatchDetail | null>(null)
const detailLoadingId = ref<number | null>(null)
const selectedRollbackUserIds = ref<number[]>([])

const rollbackTarget = ref<{ batch: SubsiteUserMigrationBatch; userIds: number[] } | null>(null)
const rollbackReason = ref('')
const rollbackSkipBlocked = ref(false)
const rollingBack = ref(false)
const rollbackBlockedUsers = ref<SubsiteUserMigrationRollbackBlockedUser[]>([])

// Session & per-operation sequence guards to discard stale async responses across modal close/reopen/switch.
let modalSessionGen = 0
let previewSeq = 0
let batchesSeq = 0
let detailSeq = 0
let executeSeq = 0
let rollbackSeq = 0
let rollbackDialogGen = 0

const pendingAttemptForSubsite = computed<PendingMigrationAttempt | null>(() => {
  const sid = props.subsite?.id
  if (!sid) return null
  return pendingMigrationAttempts.get(sid) ?? null
})

const currentFilterSignature = computed(() =>
  JSON.stringify({
    registered_after: filters.registered_after.trim(),
    registered_before: filters.registered_before.trim(),
    custom_rate_policy: filters.custom_rate_policy,
    limit: Math.min(100, Math.max(1, Math.floor(Number(filters.limit) || 100))),
    include_negative_balance: filters.include_negative_balance,
    include_downstream_inviters: filters.include_downstream_inviters,
    skip_incompatible_key_users: filters.skip_incompatible_key_users,
  }),
)

const previewMatchesCurrentFilters = computed(
  () => Boolean(previewResult.value) && previewFilterSignature.value === currentFilterSignature.value,
)

const executableCount = computed(() => {
  if (!previewResult.value || !previewMatchesCurrentFilters.value) return 0
  const maxBatch = Math.min(100, Math.max(1, Number(filters.limit) || 100))
  return Math.min(previewResult.value.summary.eligible_count, maxBatch)
})

const canExecute = computed(
  () =>
    Boolean(props.subsite && props.subsite.status === 'active') &&
    !pendingAttemptForSubsite.value &&
    previewMatchesCurrentFilters.value &&
    executableCount.value > 0 &&
    !previewLoading.value &&
    !executing.value,
)

const exclusionBucketEntries = computed<[string, number][]>(() => {
  const buckets = previewResult.value?.exclusion_buckets || {}
  return Object.entries(buckets).filter(([, count]) => count > 0)
})

const migratedItemsInExpanded = computed(() =>
  (expandedBatchDetail.value?.items || []).filter((i) => i.status === 'migrated'),
)

const allExpandedMigratedSelected = computed(
  () =>
    migratedItemsInExpanded.value.length > 0 &&
    migratedItemsInExpanded.value.every((i) => selectedRollbackUserIds.value.includes(i.user_id)),
)

watch(currentFilterSignature, () => {
  // Invalidate any stale preview immediately when filters change, while preserving
  // any unresolved pending execute attempt independently in pendingMigrationAttempts.
  previewSeq++
  previewLoading.value = false
  previewResult.value = null
  previewFilterSignature.value = ''
  executeConfirmOpen.value = false
})

watch(
  () => [props.show, props.subsite?.id] as const,
  ([shown, subsiteId], oldVal) => {
    const prevSubsiteId = oldVal?.[1]
    modalSessionGen++
    previewSeq++
    batchesSeq++
    detailSeq++
    executeSeq++
    rollbackSeq++
    rollbackDialogGen++
    previewLoading.value = false
    batchesLoading.value = false
    detailLoadingId.value = null
    executing.value = false
    rollingBack.value = false
    executeConfirmOpen.value = false
    if (subsiteId !== prevSubsiteId) {
      batches.value = []
      batchesTotal.value = 0
      batchesPages.value = 1
    }
    if (!shown || !subsiteId) return
    activeTab.value = 'preview'
    previewResult.value = null
    previewFilterSignature.value = ''
    executeReceipt.value = null
    batchesPage.value = 1
    batches.value = []
    batchesTotal.value = 0
    batchesPages.value = 1
    expandedBatchId.value = null
    expandedBatchDetail.value = null
    selectedRollbackUserIds.value = []
    rollbackTarget.value = null
    rollbackBlockedUsers.value = []
    void loadBatches(1)
  },
)

function buildFilterPayload(): SubsiteUserMigrationFilterPayload {
  const limit = Math.min(100, Math.max(1, Math.floor(Number(filters.limit) || 100)))
  const payload: SubsiteUserMigrationFilterPayload = {
    source_type: 'inviter_direct',
    custom_rate_policy: filters.custom_rate_policy,
    include_negative_balance: filters.include_negative_balance,
    include_downstream_inviters: filters.include_downstream_inviters,
    skip_incompatible_key_users: filters.skip_incompatible_key_users,
    limit,
  }
  if (filters.registered_after.trim()) {
    payload.registered_after = filters.registered_after.trim()
  }
  if (filters.registered_before.trim()) {
    payload.registered_before = filters.registered_before.trim()
  }
  return payload
}

function generateIdempotencyKey(subsiteId: number): string {
  const rand = Math.random().toString(36).slice(2, 10)
  return `subsite-mig-${subsiteId}-${Date.now()}-${rand}`
}

function isAmbiguousExecuteFailure(error: unknown): boolean {
  if (!error || typeof error !== 'object') return true
  const status = (error as { status?: number }).status
  if (typeof status !== 'number' || status === 0 || status >= 500 || status === 408 || status === 429) {
    return true
  }
  return false
}

async function handleRunPreview(clearReceipt = true) {
  if (!props.subsite) return
  const session = modalSessionGen
  const seq = ++previewSeq
  const subsiteId = props.subsite.id
  const filterSig = currentFilterSignature.value
  const payload = buildFilterPayload()
  previewLoading.value = true
  if (clearReceipt) {
    executeReceipt.value = null
  }
  try {
    const res = await subsitesAPI.previewUserMigration(subsiteId, payload)
    if (session !== modalSessionGen || seq !== previewSeq || filterSig !== currentFilterSignature.value) {
      return
    }
    previewResult.value = res
    previewFilterSignature.value = filterSig
  } catch (error) {
    if (session !== modalSessionGen || seq !== previewSeq) return
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (session === modalSessionGen && seq === previewSeq) {
      previewLoading.value = false
    }
  }
}

function openExecuteConfirm() {
  if (!canExecute.value) return
  executeConfirmOpen.value = true
}

async function submitExecutePayload(
  subsiteId: number,
  payload: SubsiteUserMigrationExecutePayload,
  options: { isRecoveryRetry?: boolean } = {},
) {
  const isRecoveryRetry = Boolean(options.isRecoveryRetry)
  const session = modalSessionGen
  const seq = ++executeSeq
  const submittedKey = payload.idempotency_key
  executing.value = true
  // Register live attempt before dispatch so any stale failure from an earlier
  // in-flight request for this subsite cannot overwrite or resurrect an older key.
  activeMigrationAttemptKeys.set(subsiteId, submittedKey)

  try {
    const res = await subsitesAPI.executeUserMigration(subsiteId, payload)
    markMigrationAttemptResolved(submittedKey)
    if (activeMigrationAttemptKeys.get(subsiteId) === submittedKey) {
      activeMigrationAttemptKeys.delete(subsiteId)
    }
    if (pendingMigrationAttempts.get(subsiteId)?.idempotencyKey === submittedKey) {
      pendingMigrationAttempts.delete(subsiteId)
    }
    if (session !== modalSessionGen || seq !== executeSeq) return
    executeReceipt.value = res
    appStore.showSuccess(
      t('admin.subsites.migrationModal.execute.successSummary', {
        matched: res.batch.matched_count,
        migrated: res.batch.migrated_count,
        skipped: res.batch.skipped_count,
      }),
    )
    emit('migrated')
    await Promise.all([handleRunPreview(false), loadBatches(1)])
  } catch (error) {
    // Ignore stale failures for a key that has already succeeded or has been
    // superseded by a newer live attempt for the same subsite.
    if (resolvedMigrationAttemptKeys.has(submittedKey)) {
      return
    }
    const activeKey = activeMigrationAttemptKeys.get(subsiteId)
    if (activeKey !== undefined && activeKey !== submittedKey) {
      return
    }
    if (activeKey === submittedKey) {
      activeMigrationAttemptKeys.delete(subsiteId)
    }

    const existingPending = pendingMigrationAttempts.get(subsiteId)
    if (isStepUpCancelled(error)) {
      // Never delete an existing recovery-retry entry on Step-Up cancel; only drop
      // brand-new attempts that were never dispatched.
      if (!isRecoveryRetry && existingPending?.idempotencyKey === submittedKey) {
        pendingMigrationAttempts.delete(subsiteId)
      }
      return
    }
    if (isAmbiguousExecuteFailure(error)) {
      if (!existingPending || existingPending.idempotencyKey === submittedKey) {
        pendingMigrationAttempts.set(subsiteId, {
          payload,
          idempotencyKey: submittedKey,
          createdAt: existingPending?.createdAt ?? new Date().toISOString(),
        })
      }
    } else if (!isRecoveryRetry && existingPending?.idempotencyKey === submittedKey) {
      // Only discard deterministic client errors for brand-new submissions;
      // keep existing recovery-retry entries intact unless explicitly discarded.
      pendingMigrationAttempts.delete(subsiteId)
    }
    if (session !== modalSessionGen || seq !== executeSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (session === modalSessionGen && seq === executeSeq) {
      executing.value = false
    }
  }
}

async function handleConfirmExecute() {
  if (!props.subsite || !canExecute.value) return
  const subsiteId = props.subsite.id
  executeConfirmOpen.value = false
  const key = generateIdempotencyKey(subsiteId)
  // Cap submitted limit strictly to the confirmed preview count as an integer.
  const payload: SubsiteUserMigrationExecutePayload = {
    ...buildFilterPayload(),
    limit: Math.max(1, Math.floor(executableCount.value)),
    idempotency_key: key,
    note: filters.note.trim(),
  }
  await submitExecutePayload(subsiteId, payload, { isRecoveryRetry: false })
}

async function handleRetryPendingAttempt() {
  if (!props.subsite || props.subsite.status !== 'active' || executing.value) return
  const pending = pendingMigrationAttempts.get(props.subsite.id)
  if (!pending) return
  await submitExecutePayload(props.subsite.id, pending.payload, { isRecoveryRetry: true })
}

function handleDiscardPendingAttempt() {
  if (!props.subsite || executing.value) return
  const existing = pendingMigrationAttempts.get(props.subsite.id)
  pendingMigrationAttempts.delete(props.subsite.id)
  if (existing && activeMigrationAttemptKeys.get(props.subsite.id) === existing.idempotencyKey) {
    activeMigrationAttemptKeys.delete(props.subsite.id)
  }
}

async function loadBatches(page = batchesPage.value) {
  if (!props.subsite) return
  const session = modalSessionGen
  const seq = ++batchesSeq
  const subsiteId = props.subsite.id
  const targetPage = Math.max(1, page)
  batchesLoading.value = true
  try {
    const res = await subsitesAPI.listUserMigrationBatches(subsiteId, {
      page: targetPage,
      page_size: batchesPageSize,
    })
    if (session !== modalSessionGen || seq !== batchesSeq) return
    batches.value = res.items || []
    batchesPage.value = res.page || targetPage
    batchesTotal.value = res.total ?? batches.value.length
    batchesPages.value = Math.max(1, res.pages ?? Math.ceil(batchesTotal.value / batchesPageSize))
  } catch (error) {
    if (session !== modalSessionGen || seq !== batchesSeq) return
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (session === modalSessionGen && seq === batchesSeq) {
      batchesLoading.value = false
    }
  }
}

function goBatchesPage(nextPage: number) {
  if (nextPage < 1 || nextPage > batchesPages.value || batchesLoading.value) return
  expandedBatchId.value = null
  expandedBatchDetail.value = null
  selectedRollbackUserIds.value = []
  void loadBatches(nextPage)
}

async function toggleBatchDetail(batchId: number) {
  if (!props.subsite) return
  if (expandedBatchId.value === batchId) {
    detailSeq++
    expandedBatchId.value = null
    expandedBatchDetail.value = null
    detailLoadingId.value = null
    selectedRollbackUserIds.value = []
    return
  }
  const session = modalSessionGen
  const seq = ++detailSeq
  const subsiteId = props.subsite.id
  detailLoadingId.value = batchId
  try {
    const detail = await subsitesAPI.getUserMigrationBatch(subsiteId, batchId)
    if (session !== modalSessionGen || seq !== detailSeq) return
    expandedBatchId.value = batchId
    expandedBatchDetail.value = detail
    selectedRollbackUserIds.value = []
  } catch (error) {
    if (session !== modalSessionGen || seq !== detailSeq) return
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (session === modalSessionGen && seq === detailSeq) {
      detailLoadingId.value = null
    }
  }
}

function toggleSelectAllMigrated(checked: boolean) {
  if (checked) {
    selectedRollbackUserIds.value = migratedItemsInExpanded.value.map((i) => i.user_id)
  } else {
    selectedRollbackUserIds.value = []
  }
}

function toggleRollbackItemSelection(userId: number, checked: boolean) {
  if (checked) {
    if (!selectedRollbackUserIds.value.includes(userId)) {
      selectedRollbackUserIds.value = [...selectedRollbackUserIds.value, userId]
    }
  } else {
    selectedRollbackUserIds.value = selectedRollbackUserIds.value.filter((id) => id !== userId)
  }
}

function openRollbackDialog(batch: SubsiteUserMigrationBatch, userIds: number[]) {
  rollbackDialogGen++
  rollingBack.value = false
  rollbackTarget.value = { batch, userIds }
  rollbackReason.value = ''
  rollbackSkipBlocked.value = false
  rollbackBlockedUsers.value = []
}

function closeRollbackDialog() {
  rollbackDialogGen++
  rollingBack.value = false
  rollbackTarget.value = null
  rollbackReason.value = ''
  rollbackSkipBlocked.value = false
  rollbackBlockedUsers.value = []
}

function extractBlockedUsers(error: unknown): SubsiteUserMigrationRollbackBlockedUser[] {
  if (!error || typeof error !== 'object') return []
  const errObj = error as {
    data?: { blocked_users?: SubsiteUserMigrationRollbackBlockedUser[] }
    metadata?: Record<string, string>
  }
  if (Array.isArray(errObj.data?.blocked_users) && errObj.data.blocked_users.length > 0) {
    return errObj.data.blocked_users
  }
  const rawMeta = errObj.metadata?.blocked_users
  if (Array.isArray(rawMeta)) {
    return rawMeta as SubsiteUserMigrationRollbackBlockedUser[]
  }
  if (typeof rawMeta === 'string' && rawMeta.trim()) {
    try {
      const parsed = JSON.parse(rawMeta) as unknown
      if (Array.isArray(parsed)) {
        return parsed as SubsiteUserMigrationRollbackBlockedUser[]
      }
    } catch {
      return []
    }
  }
  return []
}

async function handleConfirmRollback() {
  if (!props.subsite || !rollbackTarget.value) return
  const reason = rollbackReason.value.trim()
  if (!reason) {
    appStore.showError(t('admin.subsites.migrationModal.rollback.reasonRequired'))
    return
  }
  const session = modalSessionGen
  const seq = ++rollbackSeq
  const dialogGen = rollbackDialogGen
  const subsiteId = props.subsite.id
  const batchId = rollbackTarget.value.batch.id
  const userIds = [...rollbackTarget.value.userIds]
  rollingBack.value = true
  rollbackBlockedUsers.value = []
  try {
    const res = await subsitesAPI.rollbackUserMigration(subsiteId, batchId, {
      ...(userIds.length > 0 ? { user_ids: userIds } : {}),
      reason,
      skip_blocked: rollbackSkipBlocked.value,
    })
    if (session !== modalSessionGen || seq !== rollbackSeq || dialogGen !== rollbackDialogGen) return
    appStore.showSuccess(
      t('admin.subsites.migrationModal.rollback.success', { count: res.rolled_back_user_ids.length }),
    )
    if (res.blocked_users?.length > 0) {
      rollbackBlockedUsers.value = res.blocked_users
    } else {
      closeRollbackDialog()
    }
    selectedRollbackUserIds.value = []
    emit('migrated')
    await loadBatches(batchesPage.value)
    if (session === modalSessionGen && expandedBatchId.value === batchId) {
      const refreshedDetail = await subsitesAPI.getUserMigrationBatch(subsiteId, batchId)
      if (session === modalSessionGen && expandedBatchId.value === batchId) {
        expandedBatchDetail.value = refreshedDetail
      }
    }
  } catch (error) {
    if (session !== modalSessionGen || seq !== rollbackSeq || dialogGen !== rollbackDialogGen) return
    if (isStepUpCancelled(error)) return
    const blocked = extractBlockedUsers(error)
    if (blocked.length > 0) {
      rollbackBlockedUsers.value = blocked
      return
    }
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (session === modalSessionGen && seq === rollbackSeq && dialogGen === rollbackDialogGen) {
      rollingBack.value = false
    }
  }
}

function handleClose() {
  closeRollbackDialog()
  executeConfirmOpen.value = false
  emit('close')
}

function translateKey(key: string, fallback: string): string {
  if (typeof te === 'function' && !te(key)) return fallback
  const translated = t(key)
  return translated === key ? fallback : translated
}

function exclusionReasonLabel(reason: string): string {
  return translateKey(`admin.subsites.migrationModal.exclusionReasons.${reason}`, reason)
}

function keyReasonLabel(reason: string): string {
  return translateKey(`admin.subsites.migrationModal.keyReasons.${reason}`, reason)
}

function warningLabel(warning: string): string {
  return translateKey(`admin.subsites.migrationModal.warnings.${warning}`, warning)
}

function blockedReasonLabel(reason: string): string {
  return translateKey(`admin.subsites.migrationModal.rollback.blockedReasons.${reason}`, reason)
}

function batchStatusLabel(status: string): string {
  return translateKey(`admin.subsites.migrationModal.history.batchStatuses.${status}`, status)
}

function batchStatusColor(status: string): 'success' | 'warning' | 'neutral' {
  if (status === 'completed') return 'success'
  if (status === 'partially_rolled_back') return 'warning'
  return 'neutral'
}

function itemStatusLabel(status: string): string {
  return translateKey(`admin.subsites.migrationModal.history.itemStatuses.${status}`, status)
}

function itemStatusColor(status: string): 'success' | 'warning' | 'neutral' {
  if (status === 'migrated') return 'success'
  if (status === 'skipped') return 'warning'
  return 'neutral'
}

function formatAppliedRates(rates: Record<string, number | SubsiteMigrationAppliedRate>): string {
  return Object.entries(rates)
    .map(([gid, rate]) => {
      const val = typeof rate === 'number' ? rate : rate.rate_multiplier
      return `#${gid}: ${formatSubsiteRate(val)}`
    })
    .join(', ')
}
</script>

<template>
  <AppLayout>
    <div class="admin-subsites-page flex min-w-0 flex-col gap-5 pb-6">
      <AdminPageHeader
        :title="t('admin.subsites.title')"
        :description="t('admin.subsites.description')"
      >
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-rotate-cw"
            square
            :disabled="refreshing"
            :ui="{ leadingIcon: refreshing ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="admin-subsites-refresh"
            @click="refreshActiveTab"
          />
          <UButton
            color="primary"
            icon="i-kubai-plus"
            :label="t('admin.subsites.actions.create')"
            data-testid="admin-subsites-create-btn"
            @click="openCreateDialog"
          />
        </template>
      </AdminPageHeader>

      <PageToolbar>
        <template #left>
          <div class="w-full max-w-full min-w-0 overflow-x-auto overflow-y-hidden scrollbar-hide">
            <UTabs
              v-model="activeTab"
              :items="tabItems"
              :content="false"
              variant="link"
              class="w-max"
              :ui="{
                list: 'border-b-0 flex-nowrap w-max',
                trigger: 'shrink-0 grow-0 whitespace-nowrap',
                indicator: 'bottom-0',
              }"
            />
          </div>
        </template>
      </PageToolbar>

      <!-- ==================== TAB 1: SUBSITES & DOMAINS ==================== -->
      <section v-show="activeTab === 'subsites'" class="space-y-5" data-testid="admin-panel-subsites">
        <!-- CNAME Unset Warning -->
        <UAlert
          v-if="cnameConfigLoaded && !cnameConfig.cname_target"
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :title="t('admin.subsites.cnameConfig.unsetWarning')"
          data-testid="admin-cname-unset-alert"
        />

        <!-- Configurable CNAME Target Bar -->
        <div class="surface-card space-y-3 p-4" data-testid="admin-cname-config-card">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-semibold text-highlighted">{{ t('admin.subsites.cnameConfig.title') }}</span>
              <UBadge
                :color="cnameConfig.cname_target ? 'success' : 'warning'"
                variant="subtle"
                size="xs"
                data-testid="admin-cname-status-badge"
              >
                {{ cnameConfig.cname_target || t('admin.subsites.cnameConfig.unconfigured') }}
              </UBadge>
              <UBadge
                v-if="typeof cnameConfig.edge_secret_configured === 'boolean'"
                :color="cnameConfig.edge_secret_configured ? 'success' : 'warning'"
                variant="outline"
                size="xs"
                :title="t('admin.subsites.cnameConfig.edgeSecretTooltip')"
                data-testid="admin-edge-secret-badge"
              >
                {{
                  cnameConfig.edge_secret_configured
                    ? t('admin.subsites.cnameConfig.edgeSecretReady')
                    : t('admin.subsites.cnameConfig.edgeSecretUnconfigured')
                }}
              </UBadge>
            </div>
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              :icon="cnameGuideOpen ? 'i-kubai-chevron-up' : 'i-kubai-circle-help'"
              :label="cnameGuideOpen ? t('admin.subsites.cnameConfig.guideHide') : t('admin.subsites.cnameConfig.guideToggle')"
              data-testid="admin-cname-guide-toggle"
              @click="cnameGuideOpen = !cnameGuideOpen"
            />
          </div>

          <form class="flex flex-col gap-3 sm:flex-row sm:items-center" @submit.prevent="handleSaveCnameConfig">
            <UInput
              v-model.trim="cnameTargetInput"
              class="min-w-0 flex-1"
              icon="i-kubai-link-2"
              :placeholder="t('admin.subsites.cnameConfig.placeholder')"
              data-testid="admin-cname-target-input"
            />
            <UButton
              type="submit"
              color="primary"
              class="shrink-0 justify-center"
              :loading="savingCnameConfig"
              :label="t('admin.subsites.cnameConfig.save')"
              data-testid="admin-cname-target-save"
            />
          </form>

          <p v-if="cnameConfig.env_cname_target && !cnameConfig.db_cname_target" class="text-xs text-muted wrap-anywhere">
            {{ t('admin.subsites.cnameConfig.envFallbackHint', { target: cnameConfig.env_cname_target }) }}
          </p>

          <div
            v-if="cnameGuideOpen"
            class="space-y-1.5 rounded-xl border border-default bg-muted/40 p-3.5 text-xs leading-relaxed text-default"
            data-testid="admin-cname-guide-panel"
          >
            <p class="font-semibold text-highlighted">{{ t('admin.subsites.cnameConfig.guideTitle') }}</p>
            <p>{{ t('admin.subsites.cnameConfig.guideStep1') }}</p>
            <p>{{ t('admin.subsites.cnameConfig.guideStep2') }}</p>
            <p>{{ t('admin.subsites.cnameConfig.guideStep3') }}</p>
          </div>
        </div>

        <!-- Isolated Neutral Wildcard Base Domains Config Card -->
        <div class="surface-card space-y-3 p-4" data-testid="admin-wildcard-config-card">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-semibold text-highlighted">{{ t('admin.subsites.wildcardConfig.title') }}</span>
              <UBadge
                :color="cnameConfig.wildcard_base_domains?.length ? 'success' : 'neutral'"
                variant="subtle"
                size="xs"
                data-testid="admin-wildcard-status-badge"
              >
                {{
                  cnameConfig.wildcard_base_domains?.length
                    ? t('admin.subsites.wildcardConfig.configuredBadge', { count: cnameConfig.wildcard_base_domains.length })
                    : t('admin.subsites.wildcardConfig.unconfiguredBadge')
                }}
              </UBadge>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('admin.subsites.wildcardConfig.description')"
                width-class="w-72"
              />
            </div>
          </div>

          <UAlert
            color="warning"
            variant="subtle"
            icon="i-kubai-shield-alert"
            :title="t('admin.subsites.wildcardConfig.securityWarningTitle')"
            :description="t('admin.subsites.wildcardConfig.securityWarningDesc')"
            data-testid="admin-wildcard-security-warning"
          />

          <form
            class="grid grid-cols-1 gap-3 lg:grid-cols-[1fr_14rem_auto] lg:items-end"
            @submit.prevent="handleSaveWildcardConfig"
          >
            <HintFormField
              :label="t('admin.subsites.wildcardConfig.baseDomainsLabel')"
              :hint="t('admin.subsites.wildcardConfig.baseDomainsHint')"
              hint-width-class="w-72"
            >
              <UTextarea
                v-model="wildcardBaseDomainsInput"
                :rows="2"
                class="w-full font-mono text-xs"
                :placeholder="t('admin.subsites.wildcardConfig.baseDomainsPlaceholder')"
                data-testid="admin-wildcard-base-domains-input"
              />
            </HintFormField>

            <UFormField :label="t('admin.subsites.wildcardConfig.maxPerSubsiteLabel')">
              <UInput
                v-model="wildcardMaxPerSubsiteInput"
                type="number"
                min="1"
                max="10"
                step="1"
                class="w-full"
                data-testid="admin-wildcard-max-per-subsite-input"
              />
            </UFormField>

            <UButton
              type="submit"
              color="primary"
              class="shrink-0 justify-center"
              :loading="savingWildcardConfig"
              :label="t('admin.subsites.wildcardConfig.save')"
              data-testid="admin-wildcard-config-save"
            />
          </form>

          <div
            v-if="parsedWildcardBaseDomains.length > 0"
            class="space-y-2.5 rounded-xl border border-default bg-elevated/30 p-3"
            data-testid="admin-wildcard-reserved-prefixes-section"
          >
            <div class="flex items-center gap-1.5">
              <p class="text-xs font-semibold text-highlighted">
                {{ t('admin.subsites.wildcardConfig.reservedPrefixesTitle') }}
              </p>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('admin.subsites.wildcardConfig.reservedPrefixesHint')"
                width-class="w-72"
              />
            </div>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
              <UFormField
                v-for="domain in parsedWildcardBaseDomains"
                :key="domain"
                :label="`*.${domain}`"
              >
                <UTextarea
                  v-model="wildcardReservedPrefixInputs[domain]"
                  :rows="3"
                  class="w-full font-mono text-xs"
                  :placeholder="t('admin.subsites.wildcardConfig.reservedPrefixesPlaceholder')"
                  :data-testid="`admin-wildcard-reserved-input-${domain}`"
                />
              </UFormField>
            </div>
          </div>

          <UAlert
            v-if="cnameConfig.wildcard_reserved_conflicts?.length"
            color="warning"
            variant="subtle"
            icon="i-kubai-triangle-alert"
            :title="t('admin.subsites.wildcardConfig.conflictsTitle')"
            :description="t('admin.subsites.wildcardConfig.conflictsDesc')"
            data-testid="admin-wildcard-reserved-conflicts"
          >
            <template #description>
              <div class="mt-2 space-y-2">
                <p class="text-xs">{{ t('admin.subsites.wildcardConfig.conflictsDesc') }}</p>
                <div class="divide-y divide-warning/20 overflow-hidden rounded-lg border border-warning/25 bg-default/70">
                  <div
                    v-for="conflict in cnameConfig.wildcard_reserved_conflicts"
                    :key="conflict.domain_id"
                    class="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs"
                    :data-testid="`admin-wildcard-conflict-row-${conflict.domain_id}`"
                  >
                    <div class="flex min-w-0 flex-wrap items-center gap-2">
                      <code class="font-mono font-semibold text-highlighted">{{ conflict.domain }}</code>
                      <span class="text-muted">
                        {{ t('admin.subsites.wildcardConfig.conflictSubsiteLabel', { id: conflict.subsite_id }) }}
                        <template v-if="conflict.site_name">· {{ conflict.site_name }}</template>
                      </span>
                      <UBadge color="neutral" variant="subtle" size="xs">{{ conflict.status }}</UBadge>
                      <UBadge v-if="conflict.is_primary" color="primary" variant="subtle" size="xs">
                        {{ t('admin.subsites.wildcardConfig.conflictPrimaryBadge') }}
                      </UBadge>
                    </div>
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="outline"
                      :label="t('admin.subsites.wildcardConfig.conflictManageDomains')"
                      :data-testid="`admin-wildcard-conflict-manage-${conflict.domain_id}`"
                      @click="handleOpenConflictSubsiteDomains(conflict.subsite_id)"
                    />
                  </div>
                </div>
              </div>
            </template>
          </UAlert>

          <div
            v-if="cnameConfig.wildcard_base_domains?.length"
            class="flex flex-wrap items-center gap-1.5"
            data-testid="admin-wildcard-active-chips"
          >
            <UBadge
              v-for="domain in cnameConfig.wildcard_base_domains"
              :key="domain"
              color="primary"
              variant="outline"
              size="xs"
              class="font-mono"
            >
              *.{{ domain }}
            </UBadge>
          </div>
        </div>

        <!-- Self-Service Application Config Card -->
        <div class="surface-card space-y-3 p-4" data-testid="admin-subsite-apply-config-card">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-semibold text-highlighted">{{ t('admin.subsites.selfApplyConfig.title') }}</span>
              <UBadge
                :color="selfApplyForm.self_apply_enabled ? 'success' : 'neutral'"
                variant="subtle"
                size="xs"
                data-testid="admin-self-apply-status-badge"
              >
                {{ selfApplyForm.self_apply_enabled ? t('common.enabled') : t('common.disabled') }}
              </UBadge>
              <UBadge
                :color="selfApplyForm.auto_approve ? 'primary' : 'neutral'"
                variant="subtle"
                size="xs"
                data-testid="admin-self-apply-auto-approve-badge"
              >
                {{
                  selfApplyForm.auto_approve
                    ? t('admin.subsites.selfApplyConfig.autoApproveOnBadge')
                    : t('admin.subsites.selfApplyConfig.autoApproveOffBadge')
                }}
              </UBadge>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('admin.subsites.selfApplyConfig.description')"
                width-class="w-72"
              />
            </div>
            <div class="flex flex-wrap items-center gap-4">
              <div class="flex items-center gap-2">
                <span class="text-xs text-muted">{{ t('admin.subsites.selfApplyConfig.enabledLabel') }}</span>
                <USwitch
                  v-model="selfApplyForm.self_apply_enabled"
                  data-testid="admin-self-apply-enabled-switch"
                />
              </div>
              <div class="flex items-center gap-2">
                <span class="text-xs text-muted">{{ t('admin.subsites.selfApplyConfig.autoApproveLabel') }}</span>
                <USwitch
                  v-model="selfApplyForm.auto_approve"
                  data-testid="admin-self-apply-auto-approve-switch"
                />
              </div>
            </div>
          </div>

          <form
            class="space-y-3"
            @submit.prevent="handleSaveSelfApplyConfig"
          >
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <UFormField :label="t('admin.subsites.selfApplyConfig.minTotalRechargedLabel')">
                <UInput
                  v-model="selfApplyForm.min_total_recharged"
                  type="number"
                  min="0"
                  step="any"
                  class="w-full"
                  data-testid="admin-self-apply-min-recharged-input"
                >
                  <template #leading>
                    <span class="text-xs text-muted">$</span>
                  </template>
                </UInput>
              </UFormField>

              <UFormField :label="t('admin.subsites.selfApplyConfig.balanceFeeLabel')">
                <UInput
                  v-model="selfApplyForm.balance_fee"
                  type="number"
                  min="0"
                  step="any"
                  class="w-full"
                  data-testid="admin-self-apply-balance-fee-input"
                >
                  <template #leading>
                    <span class="text-xs text-muted">$</span>
                  </template>
                </UInput>
              </UFormField>

              <UFormField :label="t('admin.subsites.selfApplyConfig.minWithdrawalAmountLabel')">
                <UInput
                  v-model="selfApplyForm.min_withdrawal_amount"
                  type="number"
                  min="1"
                  max="100000"
                  step="0.01"
                  class="w-full"
                  data-testid="admin-self-apply-min-withdrawal-input"
                  @update:model-value="minWithdrawalDirty = true"
                >
                  <template #leading>
                    <span class="text-xs text-muted">$</span>
                  </template>
                </UInput>
              </UFormField>
            </div>

            <div class="flex items-center justify-between gap-2 rounded-xl border border-default/80 bg-elevated/40 px-3.5 py-2.5">
              <div class="flex min-w-0 items-center gap-1.5">
                <p class="text-xs font-medium text-highlighted">
                  {{ t('admin.subsites.selfApplyConfig.withdrawalAutoApproveLabel') }}
                </p>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  :content="t('admin.subsites.selfApplyConfig.withdrawalAutoApproveHint')"
                  width-class="w-72"
                />
              </div>
              <USwitch
                v-model="selfApplyForm.withdrawal_auto_approve"
                class="shrink-0"
                data-testid="admin-subsite-withdrawal-auto-approve-switch"
                @update:model-value="withdrawalAutoApproveDirty = true"
              />
            </div>

            <div class="grid grid-cols-1 gap-3 border-t border-default/60 pt-3 sm:grid-cols-2 lg:grid-cols-[1fr_1fr_auto] lg:items-end">
              <UFormField :label="t('admin.subsites.selfApplyConfig.defaultRebateModeLabel')">
                <Select
                  v-model="selfApplyForm.default_rebate_mode"
                  :options="rebateModeOptions"
                  :searchable="false"
                  data-testid="admin-self-apply-default-rebate-mode-select"
                  @update:model-value="defaultRebateModeDirty = true"
                />
              </UFormField>

              <UFormField :label="t('admin.subsites.selfApplyConfig.defaultFreezeDaysLabel')">
                <UInput
                  v-model="selfApplyForm.default_commission_freeze_days"
                  type="number"
                  min="0"
                  max="365"
                  step="1"
                  class="w-full"
                  data-testid="admin-self-apply-default-freeze-days-input"
                  @update:model-value="defaultFreezeDaysDirty = true"
                />
              </UFormField>

              <div class="flex items-center gap-2">
                <HelpTooltip
                  trigger="auto"
                  side="top"
                  :content="t('admin.subsites.selfApplyConfig.newSubsiteDefaultsHint')"
                  width-class="w-72"
                  data-testid="admin-self-apply-defaults-hint"
                />
                <UButton
                  type="submit"
                  color="primary"
                  class="flex-1 shrink-0 justify-center lg:flex-none"
                  :loading="savingSelfApplyConfig"
                  :disabled="!cnameConfigLoaded || savingSelfApplyConfig"
                  :label="t('admin.subsites.selfApplyConfig.save')"
                  data-testid="admin-self-apply-config-save"
                />
              </div>
            </div>
          </form>
        </div>

        <!-- Summary KPI Strip -->
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          <div class="surface-card p-4 sm:p-5">
            <p class="text-xs font-medium uppercase text-muted">{{ t('admin.subsites.kpi.totalSubsites') }}</p>
            <p class="mt-1.5 text-2xl font-semibold tabular-nums text-highlighted">{{ subsitesTotal }}</p>
          </div>
          <div class="surface-card p-4 sm:p-5">
            <p class="text-xs font-medium uppercase text-muted">{{ t('admin.subsites.kpi.activeSubsites') }}</p>
            <p class="mt-1.5 text-2xl font-semibold tabular-nums text-success">{{ activeSubsitesCount }}</p>
          </div>
          <div class="surface-card p-4 sm:p-5">
            <p class="text-xs font-medium uppercase text-muted">{{ t('admin.subsites.kpi.pendingSubsites') }}</p>
            <p class="mt-1.5 text-2xl font-semibold tabular-nums text-warning">{{ pendingSubsitesCount }}</p>
          </div>
          <div class="surface-card p-4 sm:p-5">
            <p class="text-xs font-medium uppercase text-muted">{{ t('admin.subsites.kpi.activeDomains') }}</p>
            <p class="mt-1.5 text-2xl font-semibold tabular-nums text-primary">{{ activeDomainsCount }}</p>
          </div>
          <div
            :class="[
              'surface-card col-span-2 p-4 sm:col-span-1 sm:p-5',
              awaitingDomainsCount > 0 ? 'ring-1 ring-inset ring-primary/35' : ''
            ]"
            data-testid="admin-kpi-awaiting-domains"
          >
            <p class="text-xs font-medium uppercase text-muted">{{ t('admin.subsites.kpi.awaitingDomains') }}</p>
            <p :class="['mt-1.5 text-2xl font-semibold tabular-nums', awaitingDomainsCount > 0 ? 'text-primary' : 'text-highlighted']">
              {{ awaitingDomainsCount }}
            </p>
          </div>
        </div>

        <div class="surface-card overflow-hidden">
          <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
            <SearchInput
              v-model="subsitesQuery.search"
              class="min-w-0 flex-1"
              :placeholder="t('admin.subsites.filters.searchPlaceholder')"
              @search="handleSubsitesSearch"
            />
            <div class="w-full sm:w-44">
              <Select
                v-model="subsitesQuery.status"
                size="sm"
                :options="subsiteStatusFilterOptions"
                :searchable="false"
                @update:model-value="handleSubsitesSearch"
              />
            </div>
            <UButton
              v-if="awaitingDomainsCount > 0 || awaitingDomainsOnly"
              :color="awaitingDomainsOnly ? 'primary' : 'neutral'"
              :variant="awaitingDomainsOnly ? 'solid' : 'soft'"
              icon="i-kubai-sparkles"
              class="shrink-0 justify-center"
              :label="t('admin.subsites.filters.awaitingDomainsOnly', { count: awaitingDomainsCount })"
              data-testid="filter-awaiting-domains"
              @click="toggleAwaitingDomainsFilter"
            />
            <UButton
              color="neutral"
              variant="outline"
              class="shrink-0 justify-center"
              :label="t('common.search')"
              @click="handleSubsitesSearch"
            />
          </div>

          <div class="max-md:p-3">
            <DataTable
              :columns="subsitesColumns"
              :data="displayedSubsites"
              :loading="subsitesLoading"
              row-key="id"
            >
              <template #cell-subsite="{ row }">
                <div class="min-w-0 max-w-xs whitespace-normal break-words">
                  <div class="font-semibold text-highlighted wrap-anywhere">{{ row.site_name }}</div>
                  <div class="font-mono text-xs tabular-nums text-muted">#{{ row.id }}</div>
                </div>
              </template>

              <template #cell-owner="{ row }">
                <div class="min-w-0 max-w-56 whitespace-normal break-words">
                  <div class="truncate text-default" :title="row.owner_email || t('admin.subsites.ownerUserFallback', { id: row.owner_user_id })">
                    {{ row.owner_email || t('admin.subsites.ownerUserFallback', { id: row.owner_user_id }) }}
                  </div>
                  <div class="truncate text-xs text-muted">{{ row.owner_username || '—' }} · #{{ row.owner_user_id }}</div>
                </div>
              </template>

              <template #cell-status="{ row }">
                <UBadge :color="subsiteStatusColor(row.status)" variant="subtle" size="sm">
                  {{ t(`subsiteAdmin.status.${row.status}`) }}
                </UBadge>
              </template>

              <template #cell-domains="{ row }">
                <div v-if="!row.domains?.length" class="text-xs text-muted">—</div>
                <div v-else class="max-w-56 space-y-1.5 whitespace-normal break-words">
                  <div
                    v-for="dom in sortedDomains(row.domains).slice(0, 3)"
                    :key="dom.id"
                    :class="[
                      'flex flex-col items-start gap-1 text-xs',
                      dom.status === 'dns_verified' ? 'rounded-md bg-default px-1.5 py-1 ring-1 ring-inset ring-primary/35' : ''
                    ]"
                  >
                    <code class="max-w-full truncate font-mono text-highlighted" :title="dom.domain">{{ dom.domain }}</code>
                    <div class="flex flex-wrap items-center gap-1">
                      <UBadge :color="subsiteDomainStatusColor(dom.status)" variant="subtle" size="xs">
                        {{ t(`subsiteAdmin.domains.domainStatus.${dom.status}`) }}
                      </UBadge>
                      <UBadge
                        v-if="dom.status === 'active'"
                        :color="subsiteCertStatusColor(dom.cert_status)"
                        variant="outline"
                        size="xs"
                      >
                        {{ t(`subsiteAdmin.domains.certStatus.${dom.cert_status}`) }}
                      </UBadge>
                      <UButton
                        v-if="dom.status === 'dns_verified'"
                        size="xs"
                        color="success"
                        variant="soft"
                        :loading="domainBusyId === dom.id"
                        :label="t('admin.subsites.actions.quickActivate')"
                        :data-testid="`quick-activate-domain-${dom.id}`"
                        @click="handleActivateDomain(row.id, dom)"
                      />
                    </div>
                  </div>
                  <span v-if="row.domains.length > 3" class="text-[11px] text-muted">+{{ row.domains.length - 3 }}</span>
                </div>
              </template>

              <template #cell-policy="{ row }">
                <div class="text-xs text-muted">
                  <div class="tabular-nums">
                    {{ t('admin.subsites.policyDaysFormat', { days: row.commission_freeze_days }) }}
                  </div>
                  <div class="max-w-28 truncate" :title="rebateModeLabel(row.rebate_mode)">
                    {{ rebateModeShortLabel(row.rebate_mode) }}
                  </div>
                  <div class="mt-1 flex flex-wrap gap-1">
                    <UBadge
                      v-if="row.main_site_aff_policy === 'auto_bind_subsite'"
                      color="primary"
                      variant="subtle"
                      size="xs"
                      :data-testid="`subsite-auto-bind-badge-${row.id}`"
                    >
                      {{ t('admin.subsites.policyDialog.autoBindBadge') }}
                    </UBadge>
                    <UBadge
                      v-if="row.allow_online_balance_clawback"
                      color="warning"
                      variant="subtle"
                      size="xs"
                      :data-testid="`subsite-online-clawback-badge-${row.id}`"
                    >
                      {{ t('admin.subsites.policyDialog.allowOnlineClawbackBadge') }}
                    </UBadge>
                  </div>
                </div>
              </template>

              <template #cell-wallet="{ row }">
                <div class="space-y-0.5 text-right text-xs">
                  <div class="amount amount-positive">{{ formatSubsiteUsd(row.available_commission, 4) }}</div>
                  <div class="amount amount-pending">{{ formatSubsiteUsd(row.frozen_commission, 4) }}</div>
                  <div v-if="row.debt_balance > 0" class="amount amount-reversal">
                    -{{ formatSubsiteUsd(row.debt_balance, 4) }}
                  </div>
                </div>
              </template>

              <template #cell-users="{ row }">
                <span class="font-medium tabular-nums text-highlighted">{{ row.downstream_users_count }}</span>
              </template>

              <template #cell-actions="{ row }">
                <div class="flex items-center justify-end gap-0.5">
                  <AdminRowAction
                    v-if="row.status === 'pending'"
                    :label="t('admin.subsites.actions.approve')"
                    icon="checkCircle"
                    tone="success"
                    :disabled="actionBusyId === row.id"
                    :data-testid="`approve-subsite-${row.id}`"
                    @click="handleApproveSubsite(row)"
                  >
                    <template v-if="actionBusyId === row.id" #icon>
                      <LoadingSpinner size="sm" />
                    </template>
                  </AdminRowAction>
                  <AdminRowAction
                    :label="t('admin.subsites.actions.domains')"
                    icon="globe"
                    tone="primary"
                    :data-testid="`domains-subsite-${row.id}`"
                    @click="openDomainsDialog(row)"
                  />
                  <AdminRowAction
                    :label="t('admin.subsites.actions.security')"
                    icon="shield"
                    tone="warning"
                    :data-testid="`security-subsite-${row.id}`"
                    @click="openSecurityDialog(row)"
                  />
                  <AdminRowAction
                    :label="t('admin.subsites.actions.policy')"
                    icon="cog"
                    tone="neutral"
                    :data-testid="`policy-subsite-${row.id}`"
                    @click="() => openPolicyDialog(row)"
                  />
                  <AdminRowAction
                    v-if="row.status !== 'closed'"
                    :label="t('admin.subsites.actions.migrateUsers')"
                    icon="users"
                    tone="primary"
                    :data-testid="`migrate-users-subsite-${row.id}`"
                    @click="() => openMigrationDialog(row)"
                  />
                  <AdminRowAction
                    v-if="row.status === 'active'"
                    :label="t('admin.subsites.actions.suspend')"
                    icon="ban"
                    tone="warning"
                    :data-testid="`suspend-subsite-${row.id}`"
                    @click="openSuspendDialog(row)"
                  />
                  <AdminRowAction
                    v-if="row.status === 'suspended'"
                    :label="t('admin.subsites.actions.resume')"
                    icon="play"
                    tone="success"
                    :data-testid="`resume-subsite-${row.id}`"
                    @click="openResumeDialog(row)"
                  />
                  <AdminRowAction
                    v-if="row.status !== 'closed'"
                    :label="t('admin.subsites.actions.close')"
                    icon="xCircle"
                    tone="danger"
                    :data-testid="`close-subsite-${row.id}`"
                    @click="openCloseDialog(row)"
                  />
                </div>
              </template>

              <template #empty>
                <EmptyState
                  icon="i-kubai-network"
                  :title="t('admin.subsites.empty')"
                  :action-text="t('admin.subsites.actions.create')"
                  @action="openCreateDialog"
                />
              </template>
            </DataTable>
          </div>

          <Pagination
            v-if="subsitesTotal > 0"
            :page="subsitesQuery.page"
            :total="subsitesTotal"
            :page-size="subsitesQuery.page_size"
            @update:page="handleSubsitesPageChange"
            @update:pageSize="handleSubsitesPageSizeChange"
          />
        </div>
      </section>

      <!-- ==================== TAB 2: SELF-SERVICE APPLICATIONS ==================== -->
      <section v-show="activeTab === 'applications'" class="space-y-4" data-testid="admin-panel-applications">
        <div class="surface-card overflow-hidden">
          <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
            <SearchInput
              v-model="applicationsQuery.search"
              class="min-w-0 flex-1"
              :placeholder="t('admin.subsites.applications.searchPlaceholder')"
              data-testid="admin-applications-search"
              @search="handleApplicationsSearch"
            />
            <div class="w-full sm:w-44">
              <Select
                v-model="applicationsQuery.status"
                size="sm"
                :options="applicationStatusFilterOptions"
                :searchable="false"
                data-testid="admin-applications-status-filter"
                @update:model-value="handleApplicationsSearch"
              />
            </div>
            <UButton
              color="neutral"
              variant="outline"
              class="shrink-0 justify-center"
              :label="t('common.search')"
              @click="handleApplicationsSearch"
            />
          </div>

          <div class="max-md:p-3">
            <DataTable
              :columns="applicationsColumns"
              :data="applications"
              :loading="applicationsLoading"
              row-key="id"
            >
              <template #cell-applicant="{ row }">
                <div class="min-w-0 max-w-40 whitespace-normal break-words">
                  <div class="truncate text-highlighted" :title="row.user_email || t('admin.subsites.ownerUserFallback', { id: row.user_id })">
                    {{ row.user_email || t('admin.subsites.ownerUserFallback', { id: row.user_id }) }}
                  </div>
                  <div class="truncate text-xs text-muted">{{ row.user_username || '—' }} · #{{ row.user_id }}</div>
                </div>
              </template>

              <template #cell-site_name="{ row }">
                <div class="min-w-0 max-w-36 whitespace-normal break-words">
                  <div class="font-semibold text-highlighted wrap-anywhere">{{ row.site_name }}</div>
                  <div class="font-mono text-xs tabular-nums text-muted">#{{ row.id }}</div>
                </div>
              </template>

              <template #cell-apply_reason="{ row }">
                <div class="min-w-0 max-w-52 space-y-1 whitespace-normal break-words">
                  <p class="line-clamp-2 text-xs leading-relaxed text-default wrap-anywhere">{{ row.apply_reason }}</p>
                  <button
                    type="button"
                    class="text-xs font-medium text-primary hover:underline"
                    :data-testid="`view-application-${row.id}`"
                    @click="applicationDetailTarget = row"
                  >
                    {{ t('admin.subsites.applications.inspectDetail') }}
                  </button>
                </div>
              </template>

              <template #cell-qualification="{ row }">
                <div class="space-y-1 whitespace-normal break-words text-xs">
                  <div class="flex flex-wrap items-center gap-1">
                    <UBadge
                      :color="row.qualification_type === 'cumulative_recharge' ? 'success' : 'primary'"
                      variant="subtle"
                      size="xs"
                    >
                      {{
                        row.qualification_type === 'cumulative_recharge'
                          ? t('subsiteApply.qualification.cumulative_recharge')
                          : t('subsiteApply.qualification.balance_fee')
                      }}
                    </UBadge>
                    <span v-if="row.fee_amount > 0" class="font-semibold tabular-nums text-highlighted">
                      {{ formatSubsiteUsd(row.fee_amount) }}
                    </span>
                    <UBadge v-if="row.fee_refunded_at" color="success" variant="outline" size="xs">
                      {{ t('admin.subsites.applications.refundedBadge') }}
                    </UBadge>
                  </div>
                  <div class="tabular-nums text-muted">
                    {{
                      t('admin.subsites.applications.rechargeSnapshot', {
                        recharged: formatSubsiteUsd(row.total_recharged_snapshot),
                        threshold: formatSubsiteUsd(row.threshold_snapshot),
                      })
                    }}
                  </div>
                </div>
              </template>

              <template #cell-status="{ row }">
                <UBadge :color="subsiteApplicationStatusColor(row.status)" variant="subtle" size="sm">
                  {{ t(`subsiteApply.status.${row.status}`) }}
                </UBadge>
              </template>

              <template #cell-created_at="{ row }">
                <span class="block whitespace-normal text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
              </template>

              <template #cell-actions="{ row }">
                <div class="flex items-center justify-end gap-0.5">
                  <AdminRowAction
                    :label="t('common.view')"
                    icon="eye"
                    tone="neutral"
                    :data-testid="`detail-application-${row.id}`"
                    @click="applicationDetailTarget = row"
                  />
                  <AdminRowAction
                    v-if="row.status === 'pending'"
                    :label="t('admin.subsites.applications.actions.approve')"
                    icon="checkCircle"
                    tone="success"
                    :disabled="applicationActionBusyId === row.id"
                    :data-testid="`approve-application-${row.id}`"
                    @click="openApproveApplicationDialog(row)"
                  />
                  <AdminRowAction
                    v-if="row.status === 'pending'"
                    :label="t('admin.subsites.applications.actions.reject')"
                    icon="xCircle"
                    tone="danger"
                    :disabled="applicationActionBusyId === row.id"
                    :data-testid="`reject-application-${row.id}`"
                    @click="openRejectOrCloseApplicationDialog(row, 'reject')"
                  />
                  <AdminRowAction
                    v-if="row.status === 'pending'"
                    :label="t('admin.subsites.applications.actions.close')"
                    icon="ban"
                    tone="warning"
                    :disabled="applicationActionBusyId === row.id"
                    :data-testid="`close-application-${row.id}`"
                    @click="openRejectOrCloseApplicationDialog(row, 'close')"
                  />
                </div>
              </template>

              <template #empty>
                <EmptyState icon="i-kubai-file-check" :title="t('admin.subsites.applications.empty')" />
              </template>
            </DataTable>
          </div>

          <Pagination
            v-if="applicationsTotal > 0"
            :page="applicationsQuery.page"
            :total="applicationsTotal"
            :page-size="applicationsQuery.page_size"
            @update:page="handleApplicationsPageChange"
            @update:pageSize="handleApplicationsPageSizeChange"
          />
        </div>
      </section>

      <!-- ==================== TAB 2B: WITHDRAWAL REVIEWS & MANUAL PAYOUT ==================== -->
      <section v-show="activeTab === 'withdrawals'" data-testid="admin-panel-withdrawals">
        <AdminWithdrawalsPanel
          ref="adminWithdrawalsPanelRef"
          :visible="activeTab === 'withdrawals'"
          default-source-type=""
          @pending-count-change="pendingWithdrawalsCount = $event"
        />
      </section>

      <!-- ==================== TAB 3: DISTRIBUTABLE GROUPS & FLOOR RATES ==================== -->
      <section v-show="activeTab === 'groups'" class="space-y-4" data-testid="admin-panel-groups">
        <div class="surface-card overflow-hidden">
          <div
            v-if="distributableGroups.length > 0"
            class="flex flex-col gap-3 border-b border-default px-4 py-3.5"
            data-testid="admin-groups-filter-bar"
          >
            <div class="flex flex-wrap items-center gap-2" role="group" :aria-label="t('admin.subsites.groups.columns.distributable')">
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('admin.subsites.groups.description')"
                width-class="w-72"
              />
              <button
                type="button"
                :class="[
                  'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                  adminGroupsStatusFilter === 'all'
                    ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
                    : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                ]"
                :aria-pressed="adminGroupsStatusFilter === 'all'"
                data-testid="admin-groups-filter-all"
                @click="adminGroupsStatusFilter = 'all'"
              >
                <span>{{ t('admin.subsites.groups.filters.all') }}</span>
                <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-default">
                  {{ adminGroupsCounts.all }}
                </span>
              </button>

              <button
                type="button"
                :class="[
                  'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                  adminGroupsStatusFilter === 'distributable'
                    ? 'border-emerald-500/40 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
                    : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                ]"
                :aria-pressed="adminGroupsStatusFilter === 'distributable'"
                data-testid="admin-groups-filter-distributable"
                @click="adminGroupsStatusFilter = 'distributable'"
              >
                <span class="h-1.5 w-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
                <span>{{ t('admin.subsites.groups.filters.distributable') }}</span>
                <span class="rounded-full bg-emerald-500/15 px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-emerald-700 dark:text-emerald-300">
                  {{ adminGroupsCounts.distributable }}
                </span>
              </button>

              <button
                type="button"
                :class="[
                  'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                  adminGroupsStatusFilter === 'closed'
                    ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
                    : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                ]"
                :aria-pressed="adminGroupsStatusFilter === 'closed'"
                data-testid="admin-groups-filter-closed"
                @click="adminGroupsStatusFilter = 'closed'"
              >
                <span class="h-1.5 w-1.5 rounded-full bg-slate-400 dark:bg-slate-500" aria-hidden="true" />
                <span>{{ t('admin.subsites.groups.filters.closed') }}</span>
                <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-default">
                  {{ adminGroupsCounts.closed }}
                </span>
              </button>
            </div>

            <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center">
              <UInput
                v-model="adminGroupsSearch"
                size="sm"
                icon="i-kubai-search"
                class="min-w-0 flex-1 sm:min-w-56"
                :placeholder="t('admin.subsites.groups.filters.searchPlaceholder')"
                data-testid="admin-groups-search"
              >
                <template v-if="adminGroupsSearch" #trailing>
                  <button
                    type="button"
                    class="inline-flex items-center text-muted hover:text-highlighted cursor-pointer"
                    :aria-label="t('admin.subsites.groups.filters.reset')"
                    @click="adminGroupsSearch = ''"
                  >
                    <UIcon name="i-kubai-x" class="h-3.5 w-3.5" />
                  </button>
                </template>
              </UInput>

              <Select
                v-model="adminGroupsPlatformFilter"
                :options="adminGroupsPlatformOptions"
                size="sm"
                class="w-full sm:w-40"
                :aria-label="t('admin.subsites.groups.filters.platformAll')"
                data-testid="admin-groups-platform-filter"
              />

              <UButton
                v-if="hasActiveAdminGroupsFilter"
                type="button"
                size="sm"
                color="neutral"
                variant="subtle"
                icon="i-kubai-rotate-ccw"
                class="w-full sm:w-auto"
                :label="t('admin.subsites.groups.filters.reset')"
                data-testid="admin-groups-filter-reset"
                @click="resetAdminGroupsFilters"
              />
            </div>
          </div>

          <div
            v-if="distributableGroups.length > 0"
            class="flex flex-col gap-3 border-b border-default bg-elevated/40 px-4 py-3"
            data-testid="admin-groups-quick-setup"
          >
            <div class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
            <div class="flex flex-wrap items-center gap-2.5">
              <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                <UIcon name="i-kubai-sparkles" class="h-3.5 w-3.5 text-primary" />
                {{ t('admin.subsites.groups.quickSetup.title') }}
              </span>

              <Select
                v-model="adminQuickSetup.distribution"
                :options="adminQuickDistributionOptions"
                size="sm"
                class="w-full sm:w-40"
                :aria-label="t('admin.subsites.groups.quickSetup.distributionLabel')"
                data-testid="admin-quick-distribution"
              />

              <Select
                v-model="adminQuickSetup.floorMode"
                :options="adminQuickFloorOptions"
                size="sm"
                class="w-full sm:w-56"
                :aria-label="t('admin.subsites.groups.quickSetup.floorStrategyLabel')"
                data-testid="admin-quick-floor-mode"
              />

              <UInput
                v-if="adminQuickSetup.floorMode === 'discount_ratio'"
                v-model="adminQuickSetup.discountRatioInput"
                type="number"
                min="0.01"
                max="0.9999"
                step="any"
                size="sm"
                class="w-full sm:w-28"
                :placeholder="t('admin.subsites.groups.quickSetup.discountRatioPlaceholder')"
                data-testid="admin-quick-floor-value"
              >
                <template #trailing>
                  <span class="text-xs text-muted">×</span>
                </template>
              </UInput>

              <UInput
                v-else-if="adminQuickSetup.floorMode === 'discount_percent'"
                v-model="adminQuickSetup.discountPercentInput"
                type="number"
                min="0.01"
                max="99.99"
                step="any"
                size="sm"
                class="w-full sm:w-28"
                :placeholder="t('admin.subsites.groups.quickSetup.discountPercentPlaceholder')"
                data-testid="admin-quick-floor-value"
              >
                <template #trailing>
                  <span class="text-xs text-muted">-%</span>
                </template>
              </UInput>

              <UInput
                v-else-if="adminQuickSetup.floorMode === 'percent'"
                v-model="adminQuickSetup.percentInput"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full sm:w-28"
                :placeholder="t('admin.subsites.groups.quickSetup.percentPlaceholder')"
                data-testid="admin-quick-floor-value"
              >
                <template #trailing>
                  <span class="text-xs text-muted">%</span>
                </template>
              </UInput>

              <UInput
                v-else-if="adminQuickSetup.floorMode === 'fixed_delta'"
                v-model="adminQuickSetup.deltaInput"
                type="number"
                min="0"
                step="any"
                size="sm"
                class="w-full sm:w-28"
                :placeholder="t('admin.subsites.groups.quickSetup.deltaPlaceholder')"
                data-testid="admin-quick-floor-value"
              >
                <template #trailing>
                  <span class="text-xs text-muted">+x</span>
                </template>
              </UInput>

              <UInput
                v-else-if="adminQuickSetup.floorMode === 'uniform'"
                v-model="adminQuickSetup.uniformInput"
                type="number"
                min="0.0001"
                step="any"
                size="sm"
                class="w-full sm:w-28"
                :placeholder="t('admin.subsites.groups.quickSetup.uniformPlaceholder')"
                data-testid="admin-quick-floor-value"
              >
                <template #trailing>
                  <span class="text-xs text-muted">x</span>
                </template>
              </UInput>
            </div>

            <div class="flex flex-wrap items-center gap-2">
              <UButton
                v-if="dirtyDistributableGroups.length > 0"
                color="neutral"
                variant="outline"
                size="sm"
                icon="i-kubai-save"
                class="w-full sm:w-auto"
                :loading="batchSavingGroups"
                :disabled="savingGroupId !== null || batchSavingGroups"
                :label="t('admin.subsites.groups.quickSetup.saveDirtyButton', { count: dirtyDistributableGroups.length })"
                data-testid="admin-save-dirty-groups-btn"
                @click="handleSaveDirtyDistributableGroups"
              />
              <UButton
                color="primary"
                size="sm"
                icon="i-kubai-wand-sparkles"
                class="w-full sm:w-auto"
                :loading="batchSavingGroups"
                :disabled="savingGroupId !== null || batchSavingGroups || adminQuickTargetGroups.length === 0"
                :label="
                  hasActiveAdminGroupsFilter
                    ? t('admin.subsites.groups.quickSetup.applyFilteredButton', { count: adminQuickTargetGroups.length })
                    : t('admin.subsites.groups.quickSetup.applyButton', { count: distributableGroups.length })
                "
                data-testid="admin-quick-apply-groups-btn"
                @click="handleQuickApplyDistributableGroups"
              />
            </div>
            </div>

            <p
              v-if="hasActiveAdminGroupsFilter"
              class="text-xs font-medium text-primary"
              data-testid="admin-groups-filtered-scope-hint"
            >
              {{ t('admin.subsites.groups.filters.filteredScopeHint', { filtered: filteredDistributableGroups.length, total: distributableGroups.length }) }}
            </p>
          </div>

          <div class="max-md:p-3">
            <DataTable
              :columns="distributableGroupColumns"
              :data="filteredDistributableGroups"
              :loading="groupsLoading"
              row-key="group_id"
            >
              <template #cell-group="{ row }">
                <div class="max-w-xs whitespace-normal break-words">
                  <span class="font-medium text-highlighted wrap-anywhere">{{ row.group_name }}</span>
                  <span class="ml-1.5 font-mono text-xs tabular-nums text-muted">#{{ row.group_id }}</span>
                </div>
              </template>

              <template #cell-platform="{ row }">
                <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
              </template>

              <template #cell-rate_multiplier="{ row }">
                <span class="tabular-nums text-default">{{ formatSubsiteRate(row.rate_multiplier) }}</span>
              </template>

              <template #cell-subsite_distributable="{ row }">
                <USwitch
                  :model-value="Boolean(groupDrafts[row.group_id]?.subsite_distributable)"
                  :disabled="batchSavingGroups"
                  :data-testid="`group-distributable-${row.group_id}`"
                  @update:model-value="updateGroupDistributable(row.group_id, Boolean($event))"
                />
              </template>

              <template #cell-floor_rate="{ row }">
                <UInput
                  :model-value="groupDrafts[row.group_id]?.floor_input ?? ''"
                  type="number"
                  min="0.0001"
                  step="any"
                  size="sm"
                  class="w-40"
                  :disabled="batchSavingGroups"
                  :placeholder="t('admin.subsites.groups.floorPlaceholder')"
                  :data-testid="`group-floor-input-${row.group_id}`"
                  @update:model-value="updateGroupFloorInput(row.group_id, $event)"
                />
              </template>

              <template #cell-effective_floor="{ row }">
                <div class="inline-flex flex-wrap items-center gap-1.5">
                  <span
                    :class="[
                      'font-semibold tabular-nums',
                      isDiscountedFloor(row) ? 'text-emerald-600 dark:text-emerald-400' : 'text-primary',
                    ]"
                    :data-testid="`group-effective-floor-${row.group_id}`"
                  >
                    {{ formatSubsiteRate(effectiveFloorPreview(row)) }}
                  </span>
                  <UBadge
                    v-if="effectiveFloorDiscountLabel(row)"
                    color="success"
                    variant="subtle"
                    size="xs"
                    :data-testid="`group-discount-badge-${row.group_id}`"
                  >
                    {{ effectiveFloorDiscountLabel(row) }}
                  </UBadge>
                </div>
              </template>

              <template #cell-actions="{ row }">
                <div class="flex items-center justify-end gap-0.5">
                  <AdminRowAction
                    :label="t('admin.subsites.groups.save')"
                    icon="check"
                    tone="primary"
                    :disabled="savingGroupId === row.group_id || batchSavingGroups"
                    :data-testid="`save-distributable-group-${row.group_id}`"
                    @click="handleSaveDistributableGroup(row)"
                  >
                    <template v-if="savingGroupId === row.group_id" #icon>
                      <LoadingSpinner size="sm" />
                    </template>
                  </AdminRowAction>
                </div>
              </template>

              <template #empty>
                <EmptyState
                  v-if="hasActiveAdminGroupsFilter && distributableGroups.length > 0"
                  icon="i-kubai-list-x"
                  :title="t('admin.subsites.groups.filters.emptyFiltered')"
                >
                  <template #action>
                    <UButton
                      size="sm"
                      color="primary"
                      variant="soft"
                      icon="i-kubai-rotate-ccw"
                      :label="t('admin.subsites.groups.filters.reset')"
                      data-testid="admin-groups-empty-reset"
                      @click="resetAdminGroupsFilters"
                    />
                  </template>
                </EmptyState>
                <EmptyState v-else icon="i-kubai-layers" :title="t('admin.subsites.groups.empty')" />
              </template>
            </DataTable>
          </div>
        </div>
      </section>

      <!-- ==================== TAB 2B: SELF-OPERATED SUPERVISION ==================== -->
      <section v-show="activeTab === 'selfOperated'">
        <AdminSelfOperatedPanel ref="adminSelfOperatedPanelRef" />
      </section>

      <!-- ==================== TAB 3: GLOBAL COMMISSION LEDGER ==================== -->
      <section v-show="activeTab === 'ledger'" class="space-y-4" data-testid="admin-panel-ledger">
        <div class="surface-card overflow-hidden">
          <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
            <UInput
              v-model.number="ledgerQuery.subsite_id"
              type="number"
              min="1"
              class="w-full sm:w-40"
              :placeholder="t('admin.subsites.filters.subsiteIdPlaceholder')"
              @keyup.enter="handleLedgerSearch"
            />
            <div class="w-full sm:w-44">
              <Select
                v-model="ledgerQuery.status"
                size="sm"
                :options="ledgerStatusFilterOptions"
                :searchable="false"
                data-testid="admin-ledger-status-filter"
                @update:model-value="handleLedgerSearch"
              />
            </div>
            <div class="w-full sm:w-52">
              <Select
                v-model="ledgerQuery.source_type"
                size="sm"
                :options="ledgerSourceTypeFilterOptions"
                :searchable="false"
                data-testid="admin-ledger-source-type-filter"
                @update:model-value="handleLedgerSearch"
              />
            </div>
            <SearchInput
              v-model="ledgerQuery.search"
              class="min-w-0 flex-1"
              :placeholder="t('common.searchPlaceholder')"
              @search="handleLedgerSearch"
            />
            <UButton
              color="neutral"
              variant="outline"
              class="shrink-0 justify-center"
              :label="t('common.search')"
              @click="handleLedgerSearch"
            />
          </div>

          <div class="max-md:p-3">
            <DataTable
              :columns="ledgerColumns"
              :data="ledgerItems"
              :loading="ledgerLoading"
              row-key="id"
            >
              <template #cell-created_at="{ row }">
                <span class="block whitespace-normal text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
              </template>

              <template #cell-subsite="{ row }">
                <span class="block max-w-44 whitespace-normal break-words text-xs font-medium text-highlighted wrap-anywhere">{{ row.subsite_name || `#${row.subsite_id}` }}</span>
              </template>

              <template #cell-source_type="{ row }">
                <UBadge
                  :color="subsiteCommissionSourceTypeColor(row.source_type)"
                  variant="subtle"
                  size="xs"
                  :data-testid="`admin-ledger-source-badge-${row.id}`"
                >
                  {{ ledgerSourceTypeLabel(row.source_type) }}
                </UBadge>
              </template>

              <template #cell-source_ref_id="{ row }">
                <span class="block max-w-xs whitespace-normal break-words font-mono text-xs text-default wrap-anywhere">{{ row.source_ref_id }}</span>
              </template>

              <template #cell-user="{ row }">
                <span class="block whitespace-normal break-words text-xs text-default wrap-anywhere">{{ row.user_email || `#${row.user_id}` }}</span>
              </template>

              <template #cell-billed_amount="{ row }">
                <span class="amount amount-negative text-xs">{{ formatSubsiteUsd(row.billed_amount, 4) }}</span>
              </template>

              <template #cell-platform_cost="{ row }">
                <span class="tabular-nums text-xs text-muted">{{ formatSubsiteUsd(row.platform_cost, 4) }}</span>
              </template>

              <template #cell-spread_amount="{ row }">
                <span :class="['amount text-xs', subsiteLedgerAmountTone(row.status, row.spread_amount)]">
                  {{ formatSubsiteUsd(row.spread_amount, 4) }}
                </span>
              </template>

              <template #cell-status="{ row }">
                <UBadge :color="subsiteCommissionStatusColor(row.status)" variant="subtle" size="xs">
                  {{ t(`subsiteAdmin.finance.ledgerStatus.${row.status}`) }}
                </UBadge>
              </template>

              <template #cell-thaw_at="{ row }">
                <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.thaw_at) }}</span>
              </template>

              <template #empty>
                <EmptyState icon="i-kubai-book-open-text" :title="t('admin.subsites.ledger.empty')" />
              </template>
            </DataTable>
          </div>

          <Pagination
            v-if="ledgerTotal > 0"
            :page="ledgerQuery.page"
            :total="ledgerTotal"
            :page-size="ledgerQuery.page_size"
            @update:page="handleLedgerPageChange"
            @update:pageSize="handleLedgerPageSizeChange"
          />
        </div>
      </section>

      <!-- ==================== TAB 4: SUBSITE AUDIT LOGS ==================== -->
      <section v-show="activeTab === 'audit'" class="space-y-4" data-testid="admin-panel-audit">
        <div class="surface-card overflow-hidden">
          <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center">
            <UInput
              v-model.number="auditQuery.subsite_id"
              type="number"
              min="1"
              class="w-full sm:w-40"
              :placeholder="t('admin.subsites.filters.subsiteIdPlaceholder')"
              @keyup.enter="handleAuditSearch"
            />
            <UInput
              v-model.trim="auditQuery.action"
              class="w-full sm:w-52"
              :placeholder="t('admin.subsites.filters.auditActionPlaceholder')"
              @keyup.enter="handleAuditSearch"
            />
            <SearchInput
              v-model="auditQuery.search"
              class="min-w-0 flex-1"
              :placeholder="t('common.searchPlaceholder')"
              @search="handleAuditSearch"
            />
            <UButton
              color="neutral"
              variant="outline"
              class="shrink-0 justify-center"
              :label="t('common.search')"
              @click="handleAuditSearch"
            />
          </div>

          <div class="max-md:p-3">
            <DataTable
              :columns="auditColumns"
              :data="auditItems"
              :loading="auditLoading"
              row-key="id"
            >
              <template #cell-created_at="{ row }">
                <span class="block whitespace-normal text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
              </template>

              <template #cell-subsite="{ row }">
                <span class="block max-w-44 whitespace-normal break-words text-xs font-medium text-highlighted wrap-anywhere">{{ row.subsite_name || `#${row.subsite_id}` }}</span>
              </template>

              <template #cell-actor="{ row }">
                <span class="block whitespace-normal break-words text-xs text-default wrap-anywhere">{{ row.actor_email || `#${row.actor_user_id}` }}</span>
              </template>

              <template #cell-action="{ row }">
                <UBadge color="neutral" variant="subtle" size="xs" class="whitespace-normal">
                  {{ auditActionLabel(row.action) }}
                </UBadge>
              </template>

              <template #cell-target="{ row }">
                <span class="block whitespace-normal break-words font-mono text-xs text-default wrap-anywhere">
                  {{ auditTargetLabel(row.target_type) }}#{{ row.target_id }}
                </span>
              </template>

              <template #cell-ip="{ row }">
                <span class="font-mono text-xs text-muted">{{ row.ip || '—' }}</span>
              </template>

              <template #cell-detail="{ row }">
                <span class="block max-w-md whitespace-normal break-words text-xs text-muted wrap-anywhere">{{ summarizeAuditDetail(row.detail_json) }}</span>
              </template>

              <template #empty>
                <EmptyState icon="i-kubai-scroll" :title="t('admin.subsites.audit.empty')" />
              </template>
            </DataTable>
          </div>

          <Pagination
            v-if="auditTotal > 0"
            :page="auditQuery.page"
            :total="auditTotal"
            :page-size="auditQuery.page_size"
            @update:page="handleAuditPageChange"
            @update:pageSize="handleAuditPageSizeChange"
          />
        </div>
      </section>
    </div>

    <!-- ==================== DIALOGS ==================== -->

    <!-- Create Subsite Dialog -->
    <BaseDialog
      :show="createDialogOpen"
      width="normal"
      :title="t('admin.subsites.createDialog.title')"
      @close="closeCreateDialog"
    >
      <form id="admin-create-subsite-form" class="space-y-4" @submit.prevent="handleCreateSubsite">
        <UFormField
          :label="t('admin.subsites.createDialog.ownerUserIdLabel')"
          required
          :ui="{ container: 'relative' }"
        >
          <div ref="ownerPickerRef" class="relative">
            <UInput
              v-model="ownerSearchKeyword"
              type="search"
              name="subsite-create-owner-search"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              data-lpignore="true"
              data-1p-ignore="true"
              data-form-type="other"
              icon="i-kubai-user"
              :loading="ownerSearching"
              class="w-full"
              :placeholder="t('admin.subsites.createDialog.ownerUserIdPlaceholder')"
              data-testid="create-subsite-owner-id"
              @update:model-value="handleOwnerSearchInput"
              @focus="showOwnerDropdown = true"
              @keydown.esc="showOwnerDropdown = false"
            >
              <template v-if="selectedOwnerUser || ownerSearchKeyword" #trailing>
                <UButton
                  icon="i-kubai-x"
                  color="neutral"
                  variant="link"
                  size="xs"
                  :padded="false"
                  :aria-label="t('admin.subsites.createDialog.clearOwner')"
                  data-testid="create-subsite-clear-owner"
                  @click="clearSelectedOwner"
                />
              </template>
            </UInput>

            <div
              v-if="showOwnerDropdown && (ownerSearchResults.length > 0 || ownerSearchNoMatch)"
              class="absolute inset-x-0 top-full z-50 mt-1 max-h-56 overflow-auto rounded-xl border border-default bg-default py-1 shadow-lg"
              data-testid="create-subsite-owner-options"
            >
              <button
                v-for="u in ownerSearchResults"
                :key="u.id"
                type="button"
                class="flex w-full items-center gap-2 px-3 py-2 text-left text-sm text-default transition-colors hover:bg-elevated"
                :data-testid="`create-subsite-owner-option-${u.id}`"
                @click="selectOwnerUser(u)"
              >
                <div class="min-w-0 flex-1">
                  <div class="truncate font-medium text-highlighted" :title="u.email">{{ u.email }}</div>
                  <div v-if="u.username" class="truncate text-xs text-muted">{{ u.username }}</div>
                </div>
                <span class="shrink-0 font-mono text-xs tabular-nums text-dimmed">#{{ u.id }}</span>
              </button>
              <p
                v-if="ownerSearchResults.length === 0"
                class="px-3 py-2 text-sm text-muted"
                data-testid="create-subsite-owner-empty"
              >
                {{ t('admin.subsites.createDialog.ownerNoMatch') }}
              </p>
            </div>
          </div>

          <p
            v-if="selectedOwnerUser"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-primary"
            data-testid="create-subsite-owner-selected"
          >
            <UIcon name="i-kubai-circle-check" class="size-3.5 shrink-0" />
            <span class="truncate">
              {{ t('admin.subsites.createDialog.ownerSelectedHint', { email: selectedOwnerUser.email, id: selectedOwnerUser.id }) }}
              <template v-if="selectedOwnerUser.username"> · {{ selectedOwnerUser.username }}</template>
            </span>
          </p>
        </UFormField>
        <UFormField :label="t('admin.subsites.createDialog.siteNameLabel')" required>
          <UInput
            v-model.trim="createForm.site_name"
            class="w-full"
            maxlength="80"
            :placeholder="t('admin.subsites.createDialog.siteNamePlaceholder')"
            data-testid="create-subsite-name"
          />
        </UFormField>
        <UFormField :label="t('admin.subsites.createDialog.initialDomainLabel')">
          <UInput
            v-model.trim="createForm.initial_domain"
            class="w-full"
            maxlength="253"
            :placeholder="t('admin.subsites.createDialog.initialDomainPlaceholder')"
            data-testid="create-subsite-domain"
          />
        </UFormField>
        <UFormField :label="t('admin.subsites.createDialog.rebateModeLabel')">
          <Select
            v-model="createForm.rebate_mode"
            :options="rebateModeOptions"
            :searchable="false"
            data-testid="create-subsite-rebate-mode-select"
            @update:model-value="createRebateModeDirty = true"
          />
        </UFormField>
        <UFormField :label="t('admin.subsites.createDialog.freezeDaysLabel')" required>
          <UInput
            v-model.number="createForm.commission_freeze_days"
            type="number"
            min="0"
            max="365"
            step="1"
            class="w-full"
            data-testid="create-subsite-freeze-days-input"
            @update:model-value="createFreezeDaysDirty = true"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeCreateDialog" />
          <UButton
            type="submit"
            form="admin-create-subsite-form"
            color="primary"
            :loading="creatingSubsite"
            :label="t('admin.subsites.createDialog.submit')"
            data-testid="create-subsite-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Policy & Name Edit Dialog -->
    <BaseDialog
      :show="Boolean(policyTarget)"
      width="normal"
      :title="policyTarget ? t('admin.subsites.policyDialog.title', { name: policyTarget.site_name }) : ''"
      @close="policyTarget = null"
    >
      <form v-if="policyTarget" id="admin-subsite-policy-form" class="space-y-3" @submit.prevent="handleSavePolicy">
        <UFormField :label="t('admin.subsites.policyDialog.siteNameLabel')" required>
          <UInput
            v-model.trim="policyForm.site_name"
            class="w-full"
            maxlength="120"
            :placeholder="t('admin.subsites.policyDialog.siteNamePlaceholder')"
            data-testid="policy-site-name-input"
          />
        </UFormField>
        <UFormField :label="t('admin.subsites.policyDialog.rebateModeLabel')">
          <Select v-model="policyForm.rebate_mode" :options="rebateModeOptions" :searchable="false" />
        </UFormField>
        <HintFormField
          :label="t('admin.subsites.policyDialog.mainSiteAffPolicyLabel')"
          :hint="t('admin.subsites.policyDialog.mainSiteAffPolicyHint')"
          hint-width-class="w-72"
        >
          <Select
            v-model="policyForm.main_site_aff_policy"
            :options="mainSiteAffPolicyOptions"
            :searchable="false"
            data-testid="policy-main-site-aff-select"
          />
        </HintFormField>
        <UFormField :label="t('admin.subsites.policyDialog.freezeDaysLabel')" required>
          <UInput v-model.number="policyForm.commission_freeze_days" type="number" min="0" max="365" step="1" class="w-full" data-testid="policy-freeze-days-input" />
        </UFormField>
        <div
          class="flex items-center justify-between gap-3 rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5"
          data-testid="policy-allow-online-clawback-card"
        >
          <div class="flex min-w-0 items-center gap-1.5">
            <label
              for="policy-allow-online-clawback-switch"
              class="text-sm font-medium text-highlighted"
            >
              {{ t('admin.subsites.policyDialog.allowOnlineClawbackLabel') }}
            </label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('admin.subsites.policyDialog.allowOnlineClawbackHint')"
              width-class="w-80"
            />
          </div>
          <USwitch
            id="policy-allow-online-clawback-switch"
            v-model="policyForm.allow_online_balance_clawback"
            class="shrink-0"
            data-testid="policy-allow-online-clawback-switch"
          />
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="policyTarget = null" />
          <UButton
            type="submit"
            form="admin-subsite-policy-form"
            color="primary"
            :loading="savingPolicy"
            :label="t('admin.subsites.policyDialog.save')"
            data-testid="policy-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Domains Approval Dialog -->
    <BaseDialog
      :show="Boolean(domainsTarget)"
      width="wide"
      :title="domainsTarget ? t('admin.subsites.domainsDialog.title', { name: domainsTarget.site_name }) : ''"
      @close="domainsTarget = null"
    >
      <div v-if="domainsTarget" class="space-y-3">
        <EmptyState
          v-if="!domainsTarget.domains?.length"
          icon="i-kubai-globe"
          :title="t('admin.subsites.domainsDialog.empty')"
        />
        <ul v-else class="record-divide rounded-xl border border-default overflow-hidden">
          <li
            v-for="dom in sortedDomains(domainsTarget.domains)"
            :key="dom.id"
            :class="[
              'flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between',
              dom.status === 'dns_verified' ? 'bg-primary/5' : ''
            ]"
          >
            <div class="min-w-0 space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <code class="font-mono text-sm font-semibold text-highlighted wrap-anywhere">{{ dom.domain }}</code>
                <UBadge
                  v-if="dom.domain_type === 'wildcard'"
                  color="info"
                  variant="subtle"
                  size="xs"
                  data-testid="admin-domain-wildcard-badge"
                >
                  {{ t('admin.subsites.domainsDialog.wildcardBadge') }}
                </UBadge>
                <UBadge :color="subsiteDomainStatusColor(dom.status)" variant="subtle" size="xs">
                  {{ t(`subsiteAdmin.domains.domainStatus.${dom.status}`) }}
                </UBadge>
                <UBadge
                  v-if="dom.status === 'active'"
                  :color="subsiteCertStatusColor(dom.cert_status)"
                  variant="outline"
                  size="xs"
                >
                  {{ t(`subsiteAdmin.domains.certStatus.${dom.cert_status}`) }}
                </UBadge>
                <UBadge
                  v-if="dom.status === 'dns_verified'"
                  color="primary"
                  variant="soft"
                  size="xs"
                >
                  {{ t('admin.subsites.domainsDialog.awaitingHighlight') }}
                </UBadge>
              </div>
              <p class="text-xs text-muted wrap-anywhere">
                {{ t('admin.subsites.domainsDialog.verifyToken') }}:
                <code class="font-mono">{{ dom.verify_token }}</code>
              </p>
              <p
                v-if="formatSubsiteDomainCertError(dom, t)"
                class="whitespace-normal break-words text-xs leading-relaxed text-error wrap-anywhere"
                :data-testid="`admin-domain-cert-error-${dom.id}`"
              >
                {{ t('admin.subsites.domainsDialog.certErrorLabel') }}: {{ formatSubsiteDomainCertError(dom, t) }}
              </p>
            </div>
            <div class="flex shrink-0 flex-wrap items-center gap-1.5">
              <UButton
                v-if="dom.status === 'dns_verified' || dom.status === 'disabled'"
                size="xs"
                color="success"
                :variant="dom.status === 'dns_verified' ? 'solid' : 'soft'"
                :loading="domainBusyId === dom.id"
                :disabled="domainBusyId === dom.id"
                :label="t('admin.subsites.actions.activateDomain')"
                :data-testid="`admin-activate-domain-${dom.id}`"
                @click="handleActivateDomain(domainsTarget.id, dom)"
              />
              <span v-else-if="dom.status === 'pending'" class="text-xs text-muted">
                {{ t('admin.subsites.domainsDialog.txtRequiredHint') }}
              </span>
              <UButton
                v-if="dom.status !== 'disabled'"
                size="xs"
                color="warning"
                variant="soft"
                :loading="domainBusyId === dom.id"
                :disabled="domainBusyId === dom.id"
                :label="t('admin.subsites.actions.disableDomain')"
                :data-testid="`admin-disable-domain-${dom.id}`"
                @click="handleDisableDomain(domainsTarget.id, dom)"
              />
              <AdminRowAction
                :label="t('admin.subsites.actions.deleteDomain')"
                icon="trash"
                tone="danger"
                :disabled="domainBusyId === dom.id"
                :data-testid="`admin-delete-domain-${dom.id}`"
                @click="pendingDeleteDomain = { subsiteId: domainsTarget.id, domain: dom }"
              >
                <template v-if="domainBusyId === dom.id" #icon>
                  <LoadingSpinner size="sm" />
                </template>
              </AdminRowAction>
            </div>
          </li>
        </ul>
      </div>
      <template #footer>
        <div class="flex justify-end">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="domainsTarget = null" />
        </div>
      </template>
    </BaseDialog>

    <!-- Suspend Subsite Dialog -->
    <BaseDialog
      :show="Boolean(suspendTarget)"
      width="narrow"
      :title="suspendTarget ? t('admin.subsites.suspendDialog.title', { name: suspendTarget.site_name }) : ''"
      @close="suspendTarget = null"
    >
      <form v-if="suspendTarget" id="admin-suspend-subsite-form" class="space-y-4" @submit.prevent="handleSuspendSubsite">
        <p class="text-sm text-muted">{{ t('admin.subsites.suspendDialog.hint') }}</p>
        <UFormField :label="t('admin.subsites.suspendDialog.reasonLabel')" required>
          <UTextarea
            v-model.trim="suspendReason"
            :rows="3"
            class="w-full"
            maxlength="500"
            required
            :placeholder="t('admin.subsites.suspendDialog.reasonPlaceholder')"
            data-testid="suspend-reason-input"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="suspendTarget = null" />
          <UButton
            type="submit"
            form="admin-suspend-subsite-form"
            color="warning"
            :loading="actionBusyId === suspendTarget?.id"
            :disabled="!suspendReason.trim()"
            :label="t('admin.subsites.suspendDialog.confirm')"
            data-testid="suspend-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Resume Subsite Dialog -->
    <BaseDialog
      :show="Boolean(resumeTarget)"
      width="narrow"
      :title="resumeTarget ? t('admin.subsites.resumeDialog.title', { name: resumeTarget.site_name }) : ''"
      @close="resumeTarget = null"
    >
      <form v-if="resumeTarget" id="admin-resume-subsite-form" class="space-y-4" @submit.prevent="handleResumeSubsite">
        <UFormField :label="t('admin.subsites.resumeDialog.reasonLabel')">
          <UTextarea v-model.trim="resumeReason" :rows="2" class="w-full" maxlength="300" />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="resumeTarget = null" />
          <UButton
            type="submit"
            form="admin-resume-subsite-form"
            color="success"
            :loading="actionBusyId === resumeTarget?.id"
            :label="t('admin.subsites.resumeDialog.confirm')"
            data-testid="resume-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Close Subsite Dialog -->
    <BaseDialog
      :show="Boolean(closeTarget)"
      width="normal"
      :title="closeTarget ? t('admin.subsites.closeDialog.title', { name: closeTarget.site_name }) : ''"
      @close="closeTarget = null"
    >
      <form v-if="closeTarget" id="admin-close-subsite-form" class="space-y-4" @submit.prevent="handleCloseSubsite">
        <UAlert color="error" variant="subtle" icon="i-kubai-triangle-alert" :title="t('admin.subsites.closeDialog.hint')" />
        <UFormField :label="t('admin.subsites.closeDialog.migrationLabel')">
          <Select v-model="closeMigrationPolicy" :options="migrationPolicyOptions" :searchable="false" />
        </UFormField>
        <UFormField :label="t('admin.subsites.closeDialog.reasonLabel')" required>
          <UTextarea
            v-model.trim="closeReason"
            :rows="3"
            class="w-full"
            maxlength="500"
            required
            data-testid="close-reason-input"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeTarget = null" />
          <UButton
            type="submit"
            form="admin-close-subsite-form"
            color="error"
            :loading="actionBusyId === closeTarget?.id"
            :disabled="!closeReason.trim()"
            :label="t('admin.subsites.closeDialog.confirm')"
            data-testid="close-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Confirm Delete Domain -->
    <ConfirmDialog
      :show="Boolean(pendingDeleteDomain)"
      :title="t('admin.subsites.actions.deleteDomain')"
      :message="pendingDeleteDomain ? t('admin.subsites.domainsDialog.deleteConfirm', { domain: pendingDeleteDomain.domain.domain }) : ''"
      :danger="true"
      @confirm="confirmDeleteDomain"
      @cancel="pendingDeleteDomain = null"
    />

    <!-- Confirm Clear CNAME Target -->
    <ConfirmDialog
      :show="confirmClearCnameOpen"
      :title="t('admin.subsites.cnameConfig.clearConfirmTitle')"
      :message="t('admin.subsites.cnameConfig.clearConfirmMessage', { target: cnameConfig.db_cname_target })"
      :danger="true"
      @confirm="confirmClearCnameConfig"
      @cancel="confirmClearCnameOpen = false"
    />

    <!-- Confirm Bulk Distributable Groups Update -->
    <ConfirmDialog
      :show="Boolean(pendingBatchGroupsConfirm)"
      :title="pendingBatchGroupsConfirm?.title || ''"
      :message="pendingBatchGroupsConfirm?.message || ''"
      @confirm="confirmBatchDistributableGroups"
      @cancel="pendingBatchGroupsConfirm = null"
    />

    <!-- Application Detail Dialog -->
    <BaseDialog
      :show="Boolean(applicationDetailTarget)"
      width="normal"
      :title="applicationDetailTarget ? t('admin.subsites.applications.detailDialog.title', { name: applicationDetailTarget.site_name }) : ''"
      @close="applicationDetailTarget = null"
    >
      <div v-if="applicationDetailTarget" class="space-y-4 text-sm" data-testid="application-detail-dialog">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div class="rounded-xl border border-default bg-muted/30 p-3">
            <p class="text-xs text-muted">{{ t('admin.subsites.applications.columns.applicant') }}</p>
            <p class="mt-1 font-medium text-highlighted wrap-anywhere">
              {{ applicationDetailTarget.user_email || t('admin.subsites.ownerUserFallback', { id: applicationDetailTarget.user_id }) }}
            </p>
            <p class="text-xs text-muted">{{ applicationDetailTarget.user_username || '—' }} · #{{ applicationDetailTarget.user_id }}</p>
          </div>
          <div class="rounded-xl border border-default bg-muted/30 p-3">
            <p class="text-xs text-muted">{{ t('admin.subsites.applications.columns.qualification') }}</p>
            <div class="mt-1 flex flex-wrap items-center gap-1.5">
              <UBadge
                :color="applicationDetailTarget.qualification_type === 'cumulative_recharge' ? 'success' : 'primary'"
                variant="subtle"
                size="xs"
              >
                {{
                  applicationDetailTarget.qualification_type === 'cumulative_recharge'
                    ? t('subsiteApply.qualification.cumulative_recharge')
                    : t('subsiteApply.qualification.balance_fee')
                }}
              </UBadge>
              <span class="font-semibold tabular-nums text-highlighted">
                {{ formatSubsiteUsd(applicationDetailTarget.fee_amount) }}
              </span>
              <UBadge v-if="applicationDetailTarget.fee_refunded_at" color="success" variant="outline" size="xs">
                {{ t('admin.subsites.applications.refundedBadge') }}
              </UBadge>
            </div>
            <p class="mt-1 text-xs tabular-nums text-muted">
              {{
                t('admin.subsites.applications.rechargeSnapshot', {
                  recharged: formatSubsiteUsd(applicationDetailTarget.total_recharged_snapshot),
                  threshold: formatSubsiteUsd(applicationDetailTarget.threshold_snapshot),
                })
              }}
            </p>
          </div>
        </div>

        <div class="rounded-xl border border-default bg-muted/20 p-3.5">
          <p class="text-xs font-medium text-muted">{{ t('admin.subsites.applications.columns.reason') }}</p>
          <p class="mt-1.5 whitespace-pre-wrap leading-relaxed text-default wrap-anywhere">
            {{ applicationDetailTarget.apply_reason }}
          </p>
        </div>

        <div v-if="applicationDetailTarget.review_note" class="rounded-xl border border-default bg-muted/30 p-3.5">
          <p class="text-xs font-medium text-muted">{{ t('admin.subsites.applications.detailDialog.reviewNote') }}</p>
          <p class="mt-1 whitespace-pre-wrap text-default wrap-anywhere">{{ applicationDetailTarget.review_note }}</p>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="applicationDetailTarget = null" />
          <template v-if="applicationDetailTarget?.status === 'pending'">
            <UButton
              color="error"
              variant="soft"
              :label="t('admin.subsites.applications.actions.reject')"
              @click="openRejectFromDetail('reject')"
            />
            <UButton
              color="warning"
              variant="soft"
              :label="t('admin.subsites.applications.actions.close')"
              @click="openRejectFromDetail('close')"
            />
            <UButton
              color="primary"
              :label="t('admin.subsites.applications.actions.approve')"
              @click="openApproveFromDetail"
            />
          </template>
        </div>
      </template>
    </BaseDialog>

    <!-- Approve Application Dialog -->
    <BaseDialog
      :show="Boolean(approveAppTarget)"
      width="normal"
      :title="approveAppTarget ? t('admin.subsites.applications.approveDialog.title', { name: approveAppTarget.site_name }) : ''"
      @close="approveAppTarget = null"
    >
      <form v-if="approveAppTarget" id="admin-approve-application-form" class="space-y-4" @submit.prevent="handleApproveApplication">
        <div class="rounded-xl border border-default bg-muted/30 p-3.5 text-sm">
          <p class="text-xs text-muted">{{ t('admin.subsites.applications.columns.applicant') }}: {{ approveAppTarget.user_email || `#${approveAppTarget.user_id}` }}</p>
          <p class="mt-2 whitespace-pre-wrap text-default wrap-anywhere">{{ approveAppTarget.apply_reason }}</p>
        </div>
        <UFormField :label="t('admin.subsites.applications.approveDialog.noteLabel')">
          <UTextarea
            v-model.trim="approveAppNote"
            :rows="2"
            class="w-full"
            maxlength="500"
            :placeholder="t('admin.subsites.applications.approveDialog.notePlaceholder')"
            data-testid="approve-application-note-input"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="approveAppTarget = null" />
          <UButton
            type="submit"
            form="admin-approve-application-form"
            color="primary"
            :loading="applicationActionBusyId === approveAppTarget?.id"
            :label="t('admin.subsites.applications.approveDialog.confirm')"
            data-testid="approve-application-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Reject / Close Application Dialog -->
    <BaseDialog
      :show="Boolean(rejectOrCloseTarget)"
      width="normal"
      :title="
        rejectOrCloseTarget
          ? rejectOrCloseTarget.mode === 'reject'
            ? t('admin.subsites.applications.rejectDialog.title', { name: rejectOrCloseTarget.app.site_name })
            : t('admin.subsites.applications.closeDialog.title', { name: rejectOrCloseTarget.app.site_name })
          : ''
      "
      @close="rejectOrCloseTarget = null"
    >
      <form
        v-if="rejectOrCloseTarget"
        id="admin-review-application-form"
        class="space-y-4"
        @submit.prevent="handleRejectOrCloseApplication"
      >
        <UAlert
          v-if="rejectOrCloseTarget.app.fee_amount > 0"
          color="warning"
          variant="subtle"
          icon="i-kubai-rotate-ccw"
          :title="
            t('admin.subsites.applications.refundNotice', {
              fee: formatSubsiteUsd(rejectOrCloseTarget.app.fee_amount),
            })
          "
          data-testid="application-refund-notice"
        />
        <div class="rounded-xl border border-default bg-muted/30 p-3.5 text-sm">
          <p class="text-xs text-muted">{{ t('admin.subsites.applications.columns.reason') }}</p>
          <p class="mt-1 whitespace-pre-wrap text-default wrap-anywhere">{{ rejectOrCloseTarget.app.apply_reason }}</p>
        </div>
        <UFormField :label="t('admin.subsites.applications.reviewReasonLabel')" required>
          <UTextarea
            v-model.trim="reviewAppReason"
            :rows="3"
            class="w-full"
            maxlength="500"
            required
            :placeholder="t('admin.subsites.applications.reviewReasonPlaceholder')"
            data-testid="review-application-reason-input"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="rejectOrCloseTarget = null" />
          <UButton
            type="submit"
            form="admin-review-application-form"
            :color="rejectOrCloseTarget?.mode === 'reject' ? 'error' : 'warning'"
            :loading="applicationActionBusyId === rejectOrCloseTarget?.app.id"
            :disabled="!reviewAppReason.trim()"
            :label="
              rejectOrCloseTarget?.mode === 'reject'
                ? t('admin.subsites.applications.rejectDialog.confirm')
                : t('admin.subsites.applications.closeDialog.confirm')
            "
            data-testid="review-application-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Super-Admin Subsite Security Status & Force Reset/Disable Dialog -->
    <BaseDialog
      :show="Boolean(securityDialogTarget)"
      width="wide"
      :title="securityDialogTarget ? t('admin.subsites.securityDialog.title', { name: securityDialogTarget.site_name }) : ''"
      :help="t('admin.subsites.securityDialog.redactedNotice')"
      help-width-class="w-72"
      @close="closeSecurityDialog"
    >
      <div v-if="securityStatusLoading && !securityStatus" class="flex justify-center py-10">
        <LoadingSpinner />
      </div>
      <div v-else-if="securityDialogTarget && securityStatus" class="space-y-3 text-sm" data-testid="admin-subsite-security-dialog">
        <UAlert
          v-if="securityStatus.admin_reset_reason"
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :title="t('admin.subsites.securityDialog.lastResetReason', { reason: securityStatus.admin_reset_reason })"
          data-testid="admin-security-reset-reason"
        />

        <!-- Captcha Status -->
        <div class="space-y-2 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('admin.subsites.securityDialog.captchaSection') }}
            </span>
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge :color="securityStatus.captcha_provider === 'disabled' ? 'neutral' : 'primary'" variant="subtle" size="xs">
                {{ t(`subsiteAdmin.security.captcha.providers.${securityStatus.captcha_provider}`) }}
              </UBadge>
              <UBadge
                :color="securityStatus.admin_disabled_captcha ? 'error' : 'success'"
                variant="subtle"
                size="xs"
                data-testid="admin-security-captcha-lock-badge"
              >
                {{ securityStatus.admin_disabled_captcha ? t('admin.subsites.securityDialog.adminDisabledFlag') : t('admin.subsites.securityDialog.enabledFlag') }}
              </UBadge>
            </div>
          </div>
          <div v-if="securityStatus.captcha_provider === 'turnstile'" class="flex flex-wrap items-center gap-2 text-xs text-default">
            <code class="font-mono">{{ securityStatus.turnstile_site_key || '—' }}</code>
            <UBadge :color="securityStatus.turnstile_secret_key_configured ? 'success' : 'neutral'" variant="outline" size="xs">
              {{ securityStatus.turnstile_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
            </UBadge>
          </div>
          <div v-else-if="securityStatus.captcha_provider === 'tencent'" class="flex flex-wrap items-center gap-2 text-xs text-default">
            <code class="font-mono">{{ securityStatus.tencent_app_id || '—' }} ({{ securityStatus.tencent_region || 'cn' }})</code>
            <UBadge
              :color="securityStatus.tencent_app_secret_key_configured && securityStatus.tencent_cloud_secret_id_configured && securityStatus.tencent_cloud_secret_key_configured ? 'success' : 'neutral'"
              variant="outline"
              size="xs"
            >
              {{
                securityStatus.tencent_app_secret_key_configured && securityStatus.tencent_cloud_secret_id_configured && securityStatus.tencent_cloud_secret_key_configured
                  ? t('subsiteAdmin.security.configuredBadge')
                  : t('subsiteAdmin.security.notConfiguredBadge')
              }}
            </UBadge>
          </div>
          <div v-else-if="securityStatus.captcha_provider === 'aliyun'" class="flex flex-wrap items-center gap-2 text-xs text-default">
            <code class="font-mono">{{ securityStatus.aliyun_scene_id || '—' }} / {{ securityStatus.aliyun_prefix || '—' }} ({{ securityStatus.aliyun_region || 'cn' }})</code>
            <UBadge
              :color="securityStatus.aliyun_access_key_id_configured && securityStatus.aliyun_access_key_secret_configured ? 'success' : 'neutral'"
              variant="outline"
              size="xs"
            >
              {{
                securityStatus.aliyun_access_key_id_configured && securityStatus.aliyun_access_key_secret_configured
                  ? t('subsiteAdmin.security.configuredBadge')
                  : t('subsiteAdmin.security.notConfiguredBadge')
              }}
            </UBadge>
          </div>
        </div>

        <!-- OAuth 6 Providers Status -->
        <div class="space-y-2.5 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('admin.subsites.securityDialog.oauthSection') }}
            </span>
            <UBadge
              :color="securityStatus.admin_disabled_oauth ? 'error' : 'success'"
              variant="subtle"
              size="xs"
              data-testid="admin-security-oauth-lock-badge"
            >
              {{ securityStatus.admin_disabled_oauth ? t('admin.subsites.securityDialog.adminDisabledFlag') : t('admin.subsites.securityDialog.enabledFlag') }}
            </UBadge>
          </div>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div
              v-for="pKey in ADMIN_SUBSITE_OAUTH_PROVIDERS"
              :key="pKey"
              class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2 text-xs"
            >
              <div class="min-w-0">
                <p class="font-medium text-highlighted">{{ t(`subsiteAdmin.security.oauth.providers.${pKey}`) }}</p>
                <p
                  v-if="securityStatus.oauth_providers?.[pKey]?.mode === 'custom'"
                  class="truncate font-mono text-[11px] text-muted"
                >
                  {{
                    pKey === 'wechat'
                      ? (securityStatus.oauth_providers.wechat.open_app_id || securityStatus.oauth_providers.wechat.mp_app_id || '—')
                      : (securityStatus.oauth_providers?.[pKey]?.client_id || '—')
                  }}
                </p>
              </div>
              <div class="flex shrink-0 items-center gap-1">
                <UBadge
                  :color="
                    securityStatus.oauth_providers?.[pKey]?.mode === 'custom'
                      ? 'primary'
                      : securityStatus.oauth_providers?.[pKey]?.mode === 'inherit_platform'
                        ? 'success'
                        : 'neutral'
                  "
                  variant="subtle"
                  size="xs"
                >
                  {{ t(`subsiteAdmin.security.oauth.modes.${securityStatus.oauth_providers?.[pKey]?.mode || 'disabled'}`) }}
                </UBadge>
                <UBadge
                  v-if="securityStatus.oauth_providers?.[pKey]?.mode === 'custom'"
                  :color="
                    (pKey === 'wechat'
                      ? Boolean(securityStatus.oauth_providers.wechat.open_app_secret_configured || securityStatus.oauth_providers.wechat.mp_app_secret_configured)
                      : Boolean(securityStatus.oauth_providers?.[pKey]?.client_secret_configured))
                      ? 'success'
                      : 'neutral'
                  "
                  variant="outline"
                  size="xs"
                >
                  {{
                    (pKey === 'wechat'
                      ? Boolean(securityStatus.oauth_providers.wechat.open_app_secret_configured || securityStatus.oauth_providers.wechat.mp_app_secret_configured)
                      : Boolean(securityStatus.oauth_providers?.[pKey]?.client_secret_configured))
                      ? t('subsiteAdmin.security.configuredBadge')
                      : t('subsiteAdmin.security.notConfiguredBadge')
                  }}
                </UBadge>
              </div>
            </div>
          </div>
        </div>

        <!-- SMTP Status -->
        <div class="space-y-2 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('admin.subsites.securityDialog.smtpSection') }}
            </span>
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge :color="securityStatus.smtp_mode === 'custom' ? 'primary' : 'neutral'" variant="subtle" size="xs">
                {{ t(`subsiteAdmin.security.smtp.modes.${securityStatus.smtp_mode}`) }}
              </UBadge>
              <UBadge
                :color="securityStatus.admin_disabled_smtp ? 'error' : 'success'"
                variant="subtle"
                size="xs"
                data-testid="admin-security-smtp-lock-badge"
              >
                {{ securityStatus.admin_disabled_smtp ? t('admin.subsites.securityDialog.adminDisabledFlag') : t('admin.subsites.securityDialog.enabledFlag') }}
              </UBadge>
            </div>
          </div>
          <div v-if="securityStatus.smtp_mode === 'custom'" class="flex flex-wrap items-center gap-2 text-xs text-default">
            <template v-if="securityStatus.smtp_provider === 'cloudflare'">
              <UBadge color="warning" variant="subtle" size="xs">
                {{ t('subsiteAdmin.security.smtp.providerBadgeCloudflare') }}
              </UBadge>
              <code class="font-mono">{{ securityStatus.smtp_cloudflare_account_id || '—' }}</code>
              <span class="text-muted">{{ securityStatus.smtp_from_email || '—' }}</span>
            </template>
            <template v-else>
              <code class="font-mono">{{ securityStatus.smtp_host || '—' }}:{{ securityStatus.smtp_port || 587 }}</code>
              <span class="text-muted">{{ securityStatus.smtp_from_email || '—' }}</span>
              <UBadge color="neutral" variant="outline" size="xs">
                {{ t('admin.subsites.securityDialog.smtpUseTls') }}: {{ securityStatus.smtp_use_tls ? 'ON' : 'OFF' }}
              </UBadge>
            </template>
            <UBadge :color="securityStatus.smtp_password_configured ? 'success' : 'neutral'" variant="outline" size="xs">
              {{ securityStatus.smtp_password_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
            </UBadge>
          </div>
        </div>

        <!-- Reset / Force Disable Form -->
        <form id="admin-subsite-security-reset-form" class="space-y-3 rounded-xl border border-default p-3.5" @submit.prevent="handleResetSubsiteSecurity">
          <p class="text-xs font-semibold uppercase tracking-wide text-muted">
            {{ t('admin.subsites.securityDialog.actionSection') }}
          </p>
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <UFormField :label="t('admin.subsites.securityDialog.scopeLabel')">
              <Select
                v-model="securityResetForm.scope"
                :options="securityScopeOptions"
                :searchable="false"
                data-testid="admin-security-scope-select"
              />
            </UFormField>
            <UFormField :label="t('admin.subsites.securityDialog.modeLabel')">
              <Select
                v-model="securityResetForm.mode"
                :options="securityModeOptions"
                :searchable="false"
                data-testid="admin-security-mode-select"
              />
            </UFormField>
          </div>
          <UFormField :label="t('admin.subsites.securityDialog.reasonLabel')" required>
            <UTextarea
              v-model.trim="securityResetForm.reason"
              :rows="2"
              class="w-full"
              maxlength="500"
              required
              :placeholder="t('admin.subsites.securityDialog.reasonPlaceholder')"
              data-testid="admin-security-reason-input"
            />
          </UFormField>
        </form>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="closeSecurityDialog" />
          <UButton
            v-if="securityStatus"
            type="submit"
            form="admin-subsite-security-reset-form"
            :color="securityResetForm.mode === 'disable' ? 'error' : 'warning'"
            :loading="securityActionBusy"
            :disabled="securityActionBusy || !securityResetForm.reason.trim()"
            :label="t('admin.subsites.securityDialog.submit')"
            data-testid="admin-security-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <SubsiteUserMigrationModal
      :show="Boolean(migrationTarget)"
      :subsite="migrationTarget"
      @close="migrationTarget = null"
      @migrated="() => loadSubsites()"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import AdminSelfOperatedPanel from '@/components/admin/subsites/AdminSelfOperatedPanel.vue'
import AdminWithdrawalsPanel from '@/components/admin/withdrawals/AdminWithdrawalsPanel.vue'
import SubsiteUserMigrationModal from '@/components/admin/SubsiteUserMigrationModal.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { searchUsers as searchAdminUsers, type SimpleUser } from '@/api/admin/usage'
import {
  subsitesAPI,
  type AdminDistributableGroup,
  type AdminSubsiteConfig,
  type AdminSubsiteItem,
  type AdminSubsiteSecurityActionMode,
  type AdminSubsiteSecurityScope,
  type BatchDistributableGroupItem,
  type SubsiteMainSiteAffPolicy,
  type UpdateAdminSubsiteConfigRequest,
} from '@/api/admin/subsites'
import type {
  SubsiteAuditLogItem,
  SubsiteCommissionLedgerItem,
  SubsiteDomain,
  SubsiteOAuthProviderKey,
  SubsiteRebateMode,
  SubsiteSecurityConfigDTO,
} from '@/api/subsiteAdmin'
import type { SubsiteApplication } from '@/api/subsiteApplication'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteDomainCertError,
  formatSubsiteRate,
  formatSubsiteUsd,
  normalizeAndValidateSubsiteDomain,
  subsiteApplicationStatusColor,
  subsiteCertStatusColor,
  subsiteCommissionSourceTypeColor,
  subsiteCommissionStatusColor,
  subsiteDomainStatusColor,
  subsiteLedgerAmountTone,
  subsiteStatusColor,
  SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES,
  summarizeAuditDetail,
  toGroupPlatform,
} from '@/utils/subsiteFormat'

type AdminTab = 'subsites' | 'applications' | 'withdrawals' | 'groups' | 'selfOperated' | 'ledger' | 'audit'

const { t, te } = useI18n()
const appStore = useAppStore()
const route = useRoute()

function translateOptional(key: string, fallback: string): string {
  if (typeof te === 'function' && !te(key)) {
    return fallback
  }
  const translated = t(key)
  return translated === key ? fallback : translated
}

function auditActionLabel(action: string | null | undefined): string {
  const raw = (action || '').trim()
  if (!raw) return '—'
  const normalizedKey = raw.replace(/\./g, '_').toLowerCase()
  return translateOptional(`subsiteAdmin.finance.auditActions.${normalizedKey}`, raw)
}

function auditTargetLabel(targetType: string | null | undefined): string {
  const raw = (targetType || '').trim()
  if (!raw) return ''
  return translateOptional(`subsiteAdmin.finance.auditTargets.${raw.toLowerCase()}`, raw)
}

const activeTab = ref<AdminTab>('subsites')
const refreshing = ref(false)
const adminSelfOperatedPanelRef = ref<InstanceType<typeof AdminSelfOperatedPanel> | null>(null)
const adminWithdrawalsPanelRef = ref<InstanceType<typeof AdminWithdrawalsPanel> | null>(null)
const pendingWithdrawalsCount = ref(0)

const tabItems = computed(() => [
  { label: t('admin.subsites.tabs.subsites'), value: 'subsites', icon: 'i-kubai-network' },
  { label: t('admin.subsites.tabs.applications'), value: 'applications', icon: 'i-kubai-file-check' },
  {
    label: t('admin.subsites.tabs.withdrawals'),
    value: 'withdrawals',
    icon: 'i-kubai-banknote',
    ...(pendingWithdrawalsCount.value > 0
      ? {
          badge: {
            label: pendingWithdrawalsCount.value,
            color: 'warning' as const,
            variant: 'subtle' as const,
          },
        }
      : {}),
  },
  { label: t('admin.subsites.tabs.groups'), value: 'groups', icon: 'i-kubai-layers' },
  { label: t('admin.subsites.tabs.selfOperated'), value: 'selfOperated', icon: 'i-kubai-server' },
  { label: t('admin.subsites.tabs.ledger'), value: 'ledger', icon: 'i-kubai-book-open-text' },
  { label: t('admin.subsites.tabs.audit'), value: 'audit', icon: 'i-kubai-scroll' },
])

const applicationStatusFilterOptions = computed(() => [
  { value: '', label: t('admin.subsites.filters.statusAll') },
  { value: 'pending', label: t('subsiteApply.status.pending') },
  { value: 'approved', label: t('subsiteApply.status.approved') },
  { value: 'rejected', label: t('subsiteApply.status.rejected') },
  { value: 'closed', label: t('subsiteApply.status.closed') },
])

const subsiteStatusFilterOptions = computed(() => [
  { value: '', label: t('admin.subsites.filters.statusAll') },
  { value: 'pending', label: t('subsiteAdmin.status.pending') },
  { value: 'active', label: t('subsiteAdmin.status.active') },
  { value: 'suspended', label: t('subsiteAdmin.status.suspended') },
  { value: 'closed', label: t('subsiteAdmin.status.closed') },
])

const rebateModeOptions = computed(() => [
  { value: 'hybrid', label: t('subsiteAdmin.rebateMode.hybrid') },
  { value: 'spread_only', label: t('subsiteAdmin.rebateMode.spread_only') },
])

function rebateModeLabel(mode: string): string {
  if (mode === 'spread_only' || mode === 'hybrid') {
    return t(`subsiteAdmin.rebateMode.${mode}`)
  }
  return mode
}

function rebateModeShortLabel(mode: string): string {
  return rebateModeLabel(mode).split(/[（(]/)[0].trim()
}

const migrationPolicyOptions = computed(() => [
  { value: 'fallback_main_standard', label: t('admin.subsites.closeDialog.migrationPolicies.fallback_main_standard') },
  { value: 'keep_disabled', label: t('admin.subsites.closeDialog.migrationPolicies.keep_disabled') },
])

const mainSiteAffPolicyOptions = computed(() => [
  { value: 'keep_main_site', label: t('admin.subsites.policyDialog.mainSiteAffPolicies.keep_main_site') },
  { value: 'auto_bind_subsite', label: t('admin.subsites.policyDialog.mainSiteAffPolicies.auto_bind_subsite') },
])

const ledgerStatusFilterOptions = computed(() => [
  { value: '', label: t('admin.subsites.filters.ledgerStatusAll') },
  { value: 'frozen', label: t('subsiteAdmin.finance.ledgerStatus.frozen') },
  { value: 'thawed', label: t('subsiteAdmin.finance.ledgerStatus.thawed') },
  { value: 'settled', label: t('subsiteAdmin.finance.ledgerStatus.settled') },
  { value: 'reversed', label: t('subsiteAdmin.finance.ledgerStatus.reversed') },
])

const ledgerSourceTypeFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.ledgerSourceTypes.all') },
  ...SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES.map((sourceType) => ({
    value: sourceType,
    label: t(`subsiteAdmin.finance.ledgerSourceTypes.${sourceType}`),
  })),
])

function ledgerSourceTypeLabel(sourceType: string | null | undefined): string {
  const key = (sourceType || '').trim()
  if (!key) return '—'
  const i18nKey = `subsiteAdmin.finance.ledgerSourceTypes.${key}`
  const translated = t(i18nKey)
  return translated === i18nKey ? key : translated
}

// ==================== Table Columns ====================
const subsitesColumns = computed<Column[]>(() => [
  { key: 'subsite', label: t('admin.subsites.columns.subsite') },
  { key: 'owner', label: t('admin.subsites.columns.owner') },
  { key: 'status', label: t('admin.subsites.columns.status') },
  { key: 'domains', label: t('admin.subsites.columns.domains') },
  { key: 'policy', label: t('admin.subsites.columns.policy') },
  { key: 'wallet', label: t('admin.subsites.columns.wallet'), class: 'text-right' },
  { key: 'users', label: t('admin.subsites.columns.users'), class: 'text-right' },
  { key: 'actions', label: t('admin.subsites.columns.actions'), class: 'text-right' },
])

const applicationsColumns = computed<Column[]>(() => [
  { key: 'applicant', label: t('admin.subsites.applications.columns.applicant') },
  { key: 'site_name', label: t('admin.subsites.applications.columns.siteName') },
  { key: 'apply_reason', label: t('admin.subsites.applications.columns.reason') },
  { key: 'qualification', label: t('admin.subsites.applications.columns.qualification') },
  { key: 'status', label: t('admin.subsites.applications.columns.status') },
  { key: 'created_at', label: t('admin.subsites.applications.columns.createdAt') },
  { key: 'actions', label: t('admin.subsites.columns.actions'), class: 'text-right' },
])

const distributableGroupColumns = computed<Column[]>(() => [
  { key: 'group', label: t('admin.subsites.groups.columns.group') },
  { key: 'platform', label: t('admin.subsites.groups.columns.platform') },
  { key: 'rate_multiplier', label: t('admin.subsites.groups.columns.baseRate'), class: 'text-right' },
  { key: 'subsite_distributable', label: t('admin.subsites.groups.columns.distributable') },
  { key: 'floor_rate', label: t('admin.subsites.groups.columns.floorRate') },
  { key: 'effective_floor', label: t('admin.subsites.groups.columns.effectiveFloor'), class: 'text-right' },
  { key: 'actions', label: t('admin.subsites.groups.columns.actions'), class: 'text-right' },
])

const ledgerColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('admin.subsites.ledger.columns.time') },
  { key: 'subsite', label: t('admin.subsites.ledger.columns.subsite') },
  { key: 'source_type', label: t('admin.subsites.ledger.columns.sourceType') },
  { key: 'source_ref_id', label: t('admin.subsites.ledger.columns.ref') },
  { key: 'user', label: t('admin.subsites.ledger.columns.user') },
  { key: 'billed_amount', label: t('admin.subsites.ledger.columns.billed'), class: 'text-right' },
  { key: 'platform_cost', label: t('admin.subsites.ledger.columns.platformCost'), class: 'text-right' },
  { key: 'spread_amount', label: t('admin.subsites.ledger.columns.spread'), class: 'text-right' },
  { key: 'status', label: t('admin.subsites.ledger.columns.status') },
  { key: 'thaw_at', label: t('admin.subsites.ledger.columns.thawAt') },
])

const auditColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('admin.subsites.audit.columns.time') },
  { key: 'subsite', label: t('admin.subsites.audit.columns.subsite') },
  { key: 'actor', label: t('admin.subsites.audit.columns.actor') },
  { key: 'action', label: t('admin.subsites.audit.columns.action') },
  { key: 'target', label: t('admin.subsites.audit.columns.target') },
  { key: 'ip', label: t('admin.subsites.audit.columns.ip') },
  { key: 'detail', label: t('admin.subsites.audit.columns.detail') },
])

// ==================== Tab 1: Subsites & Config ====================
const cnameConfigLoaded = ref(false)
const cnameGuideOpen = ref(false)
const confirmClearCnameOpen = ref(false)
const savingCnameConfig = ref(false)
const savingWildcardConfig = ref(false)
const savingSelfApplyConfig = ref(false)
const cnameTargetInput = ref('')
const wildcardBaseDomainsInput = ref('')
const wildcardMaxPerSubsiteInput = ref('1')
const wildcardReservedPrefixInputs = reactive<Record<string, string>>({})
const WILDCARD_RESERVED_LABEL_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const parsedWildcardBaseDomains = computed(() => {
  const entries = wildcardBaseDomainsInput.value
    .split(/[\n,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  const out: string[] = []
  const seen = new Set<string>()
  for (const entry of entries) {
    const clean = normalizeAndValidateSubsiteDomain(entry)
    if (!clean || seen.has(clean)) continue
    seen.add(clean)
    out.push(clean)
  }
  return out
})
const cnameConfig = reactive<AdminSubsiteConfig>({
  cname_target: '',
  db_cname_target: '',
  env_cname_target: '',
  awaiting_domains_count: undefined,
  edge_secret_configured: undefined,
  self_apply_enabled: true,
  auto_approve: true,
  min_total_recharged: 1000,
  balance_fee: 188,
  min_withdrawal_amount: 10,
  withdrawal_auto_approve: false,
  default_rebate_mode: 'hybrid',
  default_commission_freeze_days: 7,
  wildcard_base_domains: [],
  wildcard_max_per_subsite: 1,
  wildcard_reserved_prefixes: {},
  wildcard_reserved_conflicts: [],
})

const minWithdrawalInConfig = ref(false)
const minWithdrawalDirty = ref(false)
const withdrawalAutoApproveInConfig = ref(false)
const withdrawalAutoApproveDirty = ref(false)
const defaultRebateModeInConfig = ref(false)
const defaultRebateModeDirty = ref(false)
const defaultFreezeDaysInConfig = ref(false)
const defaultFreezeDaysDirty = ref(false)
const createRebateModeDirty = ref(false)
const createFreezeDaysDirty = ref(false)
let subsiteConfigLoadSeq = 0

const selfApplyForm = reactive({
  self_apply_enabled: true,
  auto_approve: true,
  min_total_recharged: '1000',
  balance_fee: '188',
  min_withdrawal_amount: '10',
  withdrawal_auto_approve: false,
  default_rebate_mode: 'hybrid' as SubsiteRebateMode,
  default_commission_freeze_days: '7',
})

function syncSelfApplyState(cfg: AdminSubsiteConfig, options?: { preserveDirtyDefaults?: boolean }) {
  const preserveDirtyDefaults = Boolean(options?.preserveDirtyDefaults)
  const enabled = typeof cfg.self_apply_enabled === 'boolean' ? cfg.self_apply_enabled : true
  const autoApprove = typeof cfg.auto_approve === 'boolean' ? cfg.auto_approve : true
  const minRecharged = typeof cfg.min_total_recharged === 'number' && Number.isFinite(cfg.min_total_recharged)
    ? cfg.min_total_recharged
    : 1000
  const fee = typeof cfg.balance_fee === 'number' && Number.isFinite(cfg.balance_fee)
    ? cfg.balance_fee
    : 188
  const hasMinWithdrawal = typeof cfg.min_withdrawal_amount === 'number' && Number.isFinite(cfg.min_withdrawal_amount)
  const minWithdrawal = hasMinWithdrawal ? cfg.min_withdrawal_amount! : 10
  const hasWithdrawalAutoApprove = typeof cfg.withdrawal_auto_approve === 'boolean'
  const withdrawalAutoApprove = hasWithdrawalAutoApprove ? Boolean(cfg.withdrawal_auto_approve) : false
  const hasDefaultRebateMode =
    cfg.default_rebate_mode === 'spread_only' || cfg.default_rebate_mode === 'hybrid'
  const defaultRebateMode: SubsiteRebateMode = hasDefaultRebateMode ? cfg.default_rebate_mode! : 'hybrid'
  const hasDefaultFreezeDays =
    typeof cfg.default_commission_freeze_days === 'number' &&
    Number.isInteger(cfg.default_commission_freeze_days) &&
    cfg.default_commission_freeze_days >= 0 &&
    cfg.default_commission_freeze_days <= 365
  const defaultFreezeDays = hasDefaultFreezeDays ? cfg.default_commission_freeze_days! : 7
  minWithdrawalInConfig.value = hasMinWithdrawal
  minWithdrawalDirty.value = false
  withdrawalAutoApproveInConfig.value = hasWithdrawalAutoApprove
  if (!preserveDirtyDefaults) {
    withdrawalAutoApproveDirty.value = false
  }
  defaultRebateModeInConfig.value = hasDefaultRebateMode
  if (!preserveDirtyDefaults) {
    defaultRebateModeDirty.value = false
  }
  defaultFreezeDaysInConfig.value = hasDefaultFreezeDays
  if (!preserveDirtyDefaults) {
    defaultFreezeDaysDirty.value = false
  }
  cnameConfig.self_apply_enabled = enabled
  cnameConfig.auto_approve = autoApprove
  cnameConfig.min_total_recharged = minRecharged
  cnameConfig.balance_fee = fee
  cnameConfig.min_withdrawal_amount = minWithdrawal
  cnameConfig.withdrawal_auto_approve = withdrawalAutoApprove
  cnameConfig.default_rebate_mode = defaultRebateMode
  cnameConfig.default_commission_freeze_days = defaultFreezeDays
  selfApplyForm.self_apply_enabled = enabled
  selfApplyForm.auto_approve = autoApprove
  selfApplyForm.min_total_recharged = String(minRecharged)
  selfApplyForm.balance_fee = String(fee)
  selfApplyForm.min_withdrawal_amount = String(minWithdrawal)
  if (!preserveDirtyDefaults || !withdrawalAutoApproveDirty.value) {
    selfApplyForm.withdrawal_auto_approve = withdrawalAutoApprove
  }
  if (!preserveDirtyDefaults || !defaultRebateModeDirty.value) {
    selfApplyForm.default_rebate_mode = defaultRebateMode
  }
  if (!preserveDirtyDefaults || !defaultFreezeDaysDirty.value) {
    selfApplyForm.default_commission_freeze_days = String(defaultFreezeDays)
  }
}

function syncWildcardConfigState(cfg: AdminSubsiteConfig) {
  const list = Array.isArray(cfg.wildcard_base_domains)
    ? cfg.wildcard_base_domains.map((item) => item.trim().toLowerCase()).filter(Boolean)
    : []
  const maxPer =
    typeof cfg.wildcard_max_per_subsite === 'number' && Number.isFinite(cfg.wildcard_max_per_subsite) && cfg.wildcard_max_per_subsite >= 1
      ? Math.trunc(cfg.wildcard_max_per_subsite)
      : 1
  const reservedMap: Record<string, string[]> = {}
  if (cfg.wildcard_reserved_prefixes && typeof cfg.wildcard_reserved_prefixes === 'object') {
    for (const [rawBase, prefixes] of Object.entries(cfg.wildcard_reserved_prefixes)) {
      const base = rawBase.trim().toLowerCase()
      if (!base || !Array.isArray(prefixes)) continue
      reservedMap[base] = prefixes.map((p) => String(p).trim().toLowerCase()).filter(Boolean)
    }
  }
  cnameConfig.wildcard_base_domains = list
  cnameConfig.wildcard_max_per_subsite = maxPer
  cnameConfig.wildcard_reserved_prefixes = reservedMap
  cnameConfig.wildcard_reserved_conflicts = Array.isArray(cfg.wildcard_reserved_conflicts)
    ? cfg.wildcard_reserved_conflicts
    : []
  wildcardBaseDomainsInput.value = list.join('\n')
  wildcardMaxPerSubsiteInput.value = String(maxPer)
  for (const key of Object.keys(wildcardReservedPrefixInputs)) {
    if (!list.includes(key)) {
      delete wildcardReservedPrefixInputs[key]
    }
  }
  for (const base of list) {
    wildcardReservedPrefixInputs[base] = (reservedMap[base] ?? []).join('\n')
  }
}

async function handleOpenConflictSubsiteDomains(subsiteId: number) {
  const existing = subsites.value.find((s) => s.id === subsiteId)
  if (existing) {
    openDomainsDialog(existing)
    return
  }
  if (typeof subsitesAPI.getById === 'function') {
    try {
      const fetched = await subsitesAPI.getById(subsiteId)
      if (fetched) {
        openDomainsDialog(fetched)
      }
    } catch (error) {
      if (isStepUpCancelled(error)) return
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  }
}

async function handleSaveWildcardConfig() {
  const rawEntries = wildcardBaseDomainsInput.value
    .split(/[\n,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  const normalized: string[] = []
  const seen = new Set<string>()
  for (const entry of rawEntries) {
    const clean = normalizeAndValidateSubsiteDomain(entry)
    if (!clean) {
      appStore.showError(t('admin.subsites.wildcardConfig.invalidDomain', { domain: entry }))
      return
    }
    if (!seen.has(clean)) {
      seen.add(clean)
      normalized.push(clean)
    }
  }
  const rawMax = String(wildcardMaxPerSubsiteInput.value ?? '').trim()
  const parsedMax = Number(rawMax)
  if (!Number.isInteger(parsedMax) || parsedMax < 1 || parsedMax > 10) {
    appStore.showError(t('admin.subsites.wildcardConfig.invalidMaxPerSubsite'))
    return
  }
  const reservedPrefixes: Record<string, string[]> = {}
  for (const base of normalized) {
    const lines = String(wildcardReservedPrefixInputs[base] ?? '')
      .split(/[\n,;]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    const cleanPrefixes: string[] = []
    const prefixSeen = new Set<string>()
    for (const line of lines) {
      const lower = line.toLowerCase()
      if (!WILDCARD_RESERVED_LABEL_RE.test(lower)) {
        appStore.showError(
          t('admin.subsites.wildcardConfig.invalidReservedPrefix', { domain: base, prefix: line }),
        )
        return
      }
      if (!prefixSeen.has(lower)) {
        prefixSeen.add(lower)
        cleanPrefixes.push(lower)
      }
    }
    if (cleanPrefixes.length > 0) {
      reservedPrefixes[base] = cleanPrefixes
    }
  }

  savingWildcardConfig.value = true
  try {
    const cfg = await subsitesAPI.updateConfig({
      wildcard_base_domains: normalized,
      wildcard_max_per_subsite: parsedMax,
      wildcard_reserved_prefixes: reservedPrefixes,
    })
    syncWildcardConfigState(cfg)
    appStore.showSuccess(t('admin.subsites.wildcardConfig.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingWildcardConfig.value = false
  }
}

async function loadSubsiteConfig() {
  const seq = ++subsiteConfigLoadSeq
  try {
    const cfg = await subsitesAPI.getConfig()
    if (seq !== subsiteConfigLoadSeq) return
    cnameConfig.cname_target = cfg.cname_target || ''
    cnameConfig.db_cname_target = cfg.db_cname_target || ''
    cnameConfig.env_cname_target = cfg.env_cname_target || ''
    cnameConfig.awaiting_domains_count =
      typeof cfg.awaiting_domains_count === 'number' ? cfg.awaiting_domains_count : undefined
    cnameConfig.edge_secret_configured =
      typeof cfg.edge_secret_configured === 'boolean' ? cfg.edge_secret_configured : undefined
    cnameTargetInput.value = cfg.db_cname_target || cfg.cname_target || ''
    syncSelfApplyState(cfg, { preserveDirtyDefaults: true })
    syncWildcardConfigState(cfg)
    if (createDialogOpen.value) {
      if (!createRebateModeDirty.value) {
        createForm.rebate_mode =
          cnameConfig.default_rebate_mode === 'spread_only' || cnameConfig.default_rebate_mode === 'hybrid'
            ? cnameConfig.default_rebate_mode
            : 'hybrid'
      }
      if (!createFreezeDaysDirty.value) {
        createForm.commission_freeze_days =
          typeof cnameConfig.default_commission_freeze_days === 'number' &&
          Number.isInteger(cnameConfig.default_commission_freeze_days) &&
          cnameConfig.default_commission_freeze_days >= 0 &&
          cnameConfig.default_commission_freeze_days <= 365
            ? cnameConfig.default_commission_freeze_days
            : 7
      }
    }
    cnameConfigLoaded.value = true
  } catch (error) {
    if (seq !== subsiteConfigLoadSeq) return
    // Do NOT mark cnameConfigLoaded = true on failure; avoids flashing a false-positive unset warning banner.
    appStore.showError(extractSubsiteErrorMessage(error, t('admin.subsites.cnameConfig.loadError'), t))
  }
}

async function handleSaveSelfApplyConfig() {
  if (!cnameConfigLoaded.value) {
    appStore.showError(t('admin.subsites.cnameConfig.loadError'))
    return
  }
  const rawMin = String(selfApplyForm.min_total_recharged ?? '').trim()
  const rawFee = String(selfApplyForm.balance_fee ?? '').trim()
  if (rawMin === '' || rawFee === '') {
    appStore.showError(t('admin.subsites.selfApplyConfig.validationError'))
    return
  }
  const minRecharged = Number(rawMin)
  const fee = Number(rawFee)
  if (
    !Number.isFinite(minRecharged) ||
    minRecharged < 0 ||
    minRecharged > 1e9 ||
    !Number.isFinite(fee) ||
    fee < 0 ||
    fee > 1e9
  ) {
    appStore.showError(t('admin.subsites.selfApplyConfig.validationError'))
    return
  }
  const includeMinWithdrawal = minWithdrawalInConfig.value || minWithdrawalDirty.value
  let minWithdrawal: number | undefined
  if (includeMinWithdrawal) {
    const rawMinWithdrawal = String(selfApplyForm.min_withdrawal_amount ?? '').trim()
    if (rawMinWithdrawal === '') {
      appStore.showError(t('admin.subsites.selfApplyConfig.minWithdrawalValidationError'))
      return
    }
    const parsedMinWithdrawal = Number(rawMinWithdrawal)
    if (
      !Number.isFinite(parsedMinWithdrawal) ||
      parsedMinWithdrawal < 1 ||
      parsedMinWithdrawal > 100000 ||
      !/^\d+(?:\.\d{1,2})?$/.test(rawMinWithdrawal)
    ) {
      appStore.showError(t('admin.subsites.selfApplyConfig.minWithdrawalValidationError'))
      return
    }
    minWithdrawal = parsedMinWithdrawal
  }
  const includeDefaultRebateMode = defaultRebateModeInConfig.value || defaultRebateModeDirty.value
  let defaultRebateMode: SubsiteRebateMode | undefined
  if (includeDefaultRebateMode) {
    if (selfApplyForm.default_rebate_mode !== 'hybrid' && selfApplyForm.default_rebate_mode !== 'spread_only') {
      appStore.showError(t('admin.subsites.selfApplyConfig.defaultRebateModeValidationError'))
      return
    }
    defaultRebateMode = selfApplyForm.default_rebate_mode
  }
  const includeDefaultFreezeDays = defaultFreezeDaysInConfig.value || defaultFreezeDaysDirty.value
  let defaultFreezeDays: number | undefined
  if (includeDefaultFreezeDays) {
    const rawDefaultFreezeDays = String(selfApplyForm.default_commission_freeze_days ?? '').trim()
    if (rawDefaultFreezeDays === '' || !/^\d+$/.test(rawDefaultFreezeDays)) {
      appStore.showError(t('admin.subsites.selfApplyConfig.defaultFreezeDaysValidationError'))
      return
    }
    const parsedDefaultFreezeDays = Number(rawDefaultFreezeDays)
    if (!Number.isInteger(parsedDefaultFreezeDays) || parsedDefaultFreezeDays < 0 || parsedDefaultFreezeDays > 365) {
      appStore.showError(t('admin.subsites.selfApplyConfig.defaultFreezeDaysValidationError'))
      return
    }
    defaultFreezeDays = parsedDefaultFreezeDays
  }
  savingSelfApplyConfig.value = true
  try {
    const includeWithdrawalAutoApprove =
      withdrawalAutoApproveInConfig.value || withdrawalAutoApproveDirty.value
    const payload: UpdateAdminSubsiteConfigRequest = {
      self_apply_enabled: selfApplyForm.self_apply_enabled,
      auto_approve: selfApplyForm.auto_approve,
      min_total_recharged: minRecharged,
      balance_fee: fee,
      ...(minWithdrawal !== undefined ? { min_withdrawal_amount: minWithdrawal } : {}),
      ...(includeWithdrawalAutoApprove
        ? { withdrawal_auto_approve: Boolean(selfApplyForm.withdrawal_auto_approve) }
        : {}),
      ...(defaultRebateMode !== undefined ? { default_rebate_mode: defaultRebateMode } : {}),
      ...(defaultFreezeDays !== undefined ? { default_commission_freeze_days: defaultFreezeDays } : {}),
    }
    const cfg = await subsitesAPI.updateConfig(payload)
    subsiteConfigLoadSeq += 1
    syncSelfApplyState(cfg)
    appStore.showSuccess(t('admin.subsites.selfApplyConfig.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSelfApplyConfig.value = false
  }
}

async function submitCnameConfig(targetValue: string) {
  savingCnameConfig.value = true
  try {
    const cfg = await subsitesAPI.updateConfig(targetValue)
    cnameConfig.cname_target = cfg.cname_target || ''
    cnameConfig.db_cname_target = cfg.db_cname_target || ''
    cnameConfig.env_cname_target = cfg.env_cname_target || ''
    if (typeof cfg.awaiting_domains_count === 'number') {
      cnameConfig.awaiting_domains_count = cfg.awaiting_domains_count
    }
    if (typeof cfg.edge_secret_configured === 'boolean') {
      cnameConfig.edge_secret_configured = cfg.edge_secret_configured
    }
    cnameTargetInput.value = cfg.db_cname_target || cfg.cname_target || ''
    cnameConfigLoaded.value = true
    appStore.showSuccess(t('admin.subsites.cnameConfig.saveSuccess'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingCnameConfig.value = false
  }
}

async function handleSaveCnameConfig() {
  const raw = cnameTargetInput.value.trim()
  if (raw) {
    const normalized = normalizeAndValidateSubsiteDomain(raw)
    if (!normalized) {
      appStore.showError(t('admin.subsites.cnameConfig.invalidTarget'))
      return
    }
    cnameTargetInput.value = normalized
    await submitCnameConfig(normalized)
    return
  }

  if (cnameConfig.db_cname_target) {
    confirmClearCnameOpen.value = true
    return
  }
  await submitCnameConfig('')
}

async function confirmClearCnameConfig() {
  confirmClearCnameOpen.value = false
  await submitCnameConfig('')
}

const subsites = ref<AdminSubsiteItem[]>([])
const subsitesTotal = ref(0)
const subsitesLoading = ref(false)
const actionBusyId = ref<number | null>(null)
const awaitingDomainsOnly = ref(false)
const subsitesQuery = reactive({ page: 1, page_size: 20, search: '', status: '' })

const activeSubsitesCount = computed(() => subsites.value.filter((s) => s.status === 'active').length)
const pendingSubsitesCount = computed(() => subsites.value.filter((s) => s.status === 'pending').length)
const activeDomainsCount = computed(() =>
  subsites.value.reduce((sum, s) => sum + (s.domains || []).filter((d) => d.status === 'active').length, 0),
)
const awaitingDomainsCount = computed(() => {
  if (typeof cnameConfig.awaiting_domains_count === 'number') {
    return cnameConfig.awaiting_domains_count
  }
  return subsites.value.reduce(
    (sum, s) =>
      sum +
      (typeof s.dns_verified_domains_count === 'number'
        ? s.dns_verified_domains_count
        : (s.domains || []).filter((d) => d.status === 'dns_verified').length),
    0,
  )
})
const displayedSubsites = computed(() => subsites.value)

function toggleAwaitingDomainsFilter() {
  awaitingDomainsOnly.value = !awaitingDomainsOnly.value
  subsitesQuery.page = 1
  void loadSubsites()
}

function sortedDomains(list: SubsiteDomain[] | undefined): SubsiteDomain[] {
  if (!list?.length) return []
  return [...list].sort((a, b) => {
    const rank = (s: string) => (s === 'dns_verified' ? 0 : s === 'pending' ? 1 : s === 'active' ? 2 : 3)
    return rank(a.status) - rank(b.status)
  })
}

async function loadSubsites() {
  subsitesLoading.value = true
  try {
    const search = subsitesQuery.search.trim()
    const res = await subsitesAPI.list({
      page: subsitesQuery.page,
      page_size: subsitesQuery.page_size,
      ...(search ? { search } : {}),
      ...(subsitesQuery.status ? { status: subsitesQuery.status } : {}),
      ...(awaitingDomainsOnly.value ? { awaiting_domains: true } : {}),
    })
    subsites.value = res.items || []
    subsitesTotal.value = res.total ?? subsites.value.length
    if (domainsTarget.value) {
      const updated = subsites.value.find((s) => s.id === domainsTarget.value?.id)
      if (updated) domainsTarget.value = updated
    }
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    subsitesLoading.value = false
  }
}

function handleSubsitesSearch() {
  subsitesQuery.page = 1
  void loadSubsites()
}

function handleSubsitesPageChange(page: number) {
  subsitesQuery.page = page
  void loadSubsites()
}

function handleSubsitesPageSizeChange(pageSize: number) {
  subsitesQuery.page_size = pageSize
  subsitesQuery.page = 1
  void loadSubsites()
}

// Create
const createDialogOpen = ref(false)
const creatingSubsite = ref(false)
const ownerPickerRef = ref<HTMLElement | null>(null)
const ownerSearchKeyword = ref('')
const ownerSearchResults = ref<SimpleUser[]>([])
const ownerSearching = ref(false)
const showOwnerDropdown = ref(false)
const selectedOwnerUser = ref<SimpleUser | null>(null)
let ownerSearchTimeout: ReturnType<typeof setTimeout> | null = null
let ownerSearchSequence = 0

const createForm = reactive({
  owner_user_id: undefined as number | undefined,
  site_name: '',
  initial_domain: '',
  rebate_mode: 'hybrid' as SubsiteRebateMode,
  commission_freeze_days: 7,
})

const ownerSearchNoMatch = computed(
  () =>
    !!ownerSearchKeyword.value.trim() &&
    !ownerSearching.value &&
    !selectedOwnerUser.value &&
    ownerSearchResults.value.length === 0,
)

function clearPendingOwnerSearch() {
  if (ownerSearchTimeout) {
    clearTimeout(ownerSearchTimeout)
    ownerSearchTimeout = null
  }
  ownerSearchSequence += 1
}

function handleOwnerSearchInput(value?: string | number | null) {
  clearPendingOwnerSearch()
  const raw = String(value ?? ownerSearchKeyword.value)
  const query = raw.trim()

  if (selectedOwnerUser.value && query !== selectedOwnerUser.value.email) {
    selectedOwnerUser.value = null
  }

  if (!query) {
    createForm.owner_user_id = undefined
    ownerSearchResults.value = []
    ownerSearching.value = false
    showOwnerDropdown.value = false
    return
  }

  if (/^\d+$/.test(query)) {
    const parsedId = Number(query)
    createForm.owner_user_id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : undefined
  } else if (!selectedOwnerUser.value) {
    createForm.owner_user_id = undefined
  }

  showOwnerDropdown.value = true
  const sequence = ownerSearchSequence
  ownerSearching.value = true
  ownerSearchTimeout = setTimeout(async () => {
    ownerSearchTimeout = null
    try {
      const results = await searchAdminUsers(query)
      if (sequence === ownerSearchSequence) {
        ownerSearchResults.value = (results || []).filter((u) => !u.deleted)
      }
    } catch {
      if (sequence === ownerSearchSequence) {
        ownerSearchResults.value = []
      }
    } finally {
      if (sequence === ownerSearchSequence) {
        ownerSearching.value = false
      }
    }
  }, 300)
}

function selectOwnerUser(user: SimpleUser) {
  clearPendingOwnerSearch()
  selectedOwnerUser.value = user
  createForm.owner_user_id = user.id
  ownerSearchKeyword.value = user.email
  ownerSearchResults.value = []
  ownerSearching.value = false
  showOwnerDropdown.value = false
}

function clearSelectedOwner() {
  clearPendingOwnerSearch()
  selectedOwnerUser.value = null
  createForm.owner_user_id = undefined
  ownerSearchKeyword.value = ''
  ownerSearchResults.value = []
  ownerSearching.value = false
  showOwnerDropdown.value = false
}

function handleOwnerOutsideClick(event: MouseEvent) {
  if (!showOwnerDropdown.value) return
  const target = event.target as Node | null
  if (ownerPickerRef.value && target && !ownerPickerRef.value.contains(target)) {
    showOwnerDropdown.value = false
  }
}

function closeCreateDialog() {
  clearPendingOwnerSearch()
  showOwnerDropdown.value = false
  createDialogOpen.value = false
}

function openCreateDialog() {
  clearSelectedOwner()
  createRebateModeDirty.value = false
  createFreezeDaysDirty.value = false
  createForm.site_name = ''
  createForm.initial_domain = ''
  createForm.rebate_mode =
    cnameConfig.default_rebate_mode === 'spread_only' || cnameConfig.default_rebate_mode === 'hybrid'
      ? cnameConfig.default_rebate_mode
      : 'hybrid'
  createForm.commission_freeze_days =
    typeof cnameConfig.default_commission_freeze_days === 'number' &&
    Number.isInteger(cnameConfig.default_commission_freeze_days) &&
    cnameConfig.default_commission_freeze_days >= 0 &&
    cnameConfig.default_commission_freeze_days <= 365
      ? cnameConfig.default_commission_freeze_days
      : 7
  createDialogOpen.value = true
}

async function handleCreateSubsite() {
  const ownerId = Number(createForm.owner_user_id)
  const includeCreateRebateMode = cnameConfigLoaded.value || createRebateModeDirty.value
  const includeCreateFreezeDays = cnameConfigLoaded.value || createFreezeDaysDirty.value
  const freezeDays = Number(createForm.commission_freeze_days)
  if (
    !Number.isSafeInteger(ownerId) ||
    ownerId <= 0 ||
    !createForm.site_name.trim() ||
    (includeCreateFreezeDays && (!Number.isInteger(freezeDays) || freezeDays < 0 || freezeDays > 365))
  ) {
    appStore.showError(t('admin.subsites.createDialog.validationError'))
    return
  }
  let normalizedDomain: string | undefined
  if (createForm.initial_domain.trim()) {
    const valid = normalizeAndValidateSubsiteDomain(createForm.initial_domain)
    if (!valid) {
      appStore.showError(t('subsiteAdmin.domains.invalidDomain'))
      return
    }
    normalizedDomain = valid
  }

  creatingSubsite.value = true
  try {
    await subsitesAPI.create({
      owner_user_id: ownerId,
      site_name: createForm.site_name.trim(),
      ...(normalizedDomain ? { initial_domain: normalizedDomain } : {}),
      ...(includeCreateRebateMode ? { rebate_mode: createForm.rebate_mode } : {}),
      ...(includeCreateFreezeDays ? { commission_freeze_days: freezeDays } : {}),
    })
    closeCreateDialog()
    appStore.showSuccess(t('admin.subsites.createDialog.success'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creatingSubsite.value = false
  }
}

async function handleApproveSubsite(item: AdminSubsiteItem) {
  actionBusyId.value = item.id
  try {
    await subsitesAPI.approve(item.id)
    appStore.showSuccess(t('admin.subsites.approveSuccess'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    actionBusyId.value = null
  }
}

// Policy & Site Name
const policyTarget = ref<AdminSubsiteItem | null>(null)
const savingPolicy = ref(false)
const policyForm = reactive({
  site_name: '',
  rebate_mode: 'hybrid' as SubsiteRebateMode,
  main_site_aff_policy: 'keep_main_site' as SubsiteMainSiteAffPolicy,
  commission_freeze_days: 7,
  allow_online_balance_clawback: false,
})

function openPolicyDialog(item: AdminSubsiteItem) {
  policyTarget.value = item
  policyForm.site_name = item.site_name || ''
  policyForm.rebate_mode = item.rebate_mode || 'hybrid'
  policyForm.main_site_aff_policy =
    item.main_site_aff_policy === 'auto_bind_subsite' ? 'auto_bind_subsite' : 'keep_main_site'
  policyForm.commission_freeze_days = item.commission_freeze_days ?? 7
  policyForm.allow_online_balance_clawback = Boolean(item.allow_online_balance_clawback)
}

// Batch User Migration Modal
const migrationTarget = ref<AdminSubsiteItem | null>(null)
function openMigrationDialog(item: AdminSubsiteItem) {
  migrationTarget.value = item
}

async function handleSavePolicy() {
  if (!policyTarget.value) return
  const siteName = policyForm.site_name.trim()
  const freezeDays = Number(policyForm.commission_freeze_days)
  if (
    !siteName ||
    !Number.isInteger(freezeDays) ||
    freezeDays < 0 ||
    freezeDays > 365
  ) {
    appStore.showError(t('admin.subsites.policyDialog.validationError'))
    return
  }
  savingPolicy.value = true
  try {
    await subsitesAPI.updatePolicy(policyTarget.value.id, {
      site_name: siteName,
      rebate_mode: policyForm.rebate_mode,
      main_site_aff_policy: policyForm.main_site_aff_policy,
      commission_freeze_days: freezeDays,
      allow_online_balance_clawback: Boolean(policyForm.allow_online_balance_clawback),
    })
    policyTarget.value = null
    appStore.showSuccess(t('admin.subsites.policyDialog.success'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingPolicy.value = false
  }
}

// Domains Management
const domainsTarget = ref<AdminSubsiteItem | null>(null)
const domainBusyId = ref<number | null>(null)
const pendingDeleteDomain = ref<{ subsiteId: number; domain: SubsiteDomain } | null>(null)

function openDomainsDialog(item: AdminSubsiteItem) {
  domainsTarget.value = item
}

async function refreshAfterDomainMutation(subsiteId: number) {
  await Promise.all([loadSubsites(), loadSubsiteConfig()])
  if (domainsTarget.value?.id === subsiteId) {
    const inPage = subsites.value.find((s) => s.id === subsiteId)
    if (inPage) {
      domainsTarget.value = inPage
    } else if (typeof subsitesAPI.getById === 'function') {
      try {
        const refreshed = await subsitesAPI.getById(subsiteId)
        if (domainsTarget.value?.id === subsiteId && refreshed) {
          domainsTarget.value = refreshed
        }
      } catch {
        // Keep current dialog state if detail fetch fails
      }
    }
  }
}

async function handleActivateDomain(subsiteId: number, dom: SubsiteDomain) {
  domainBusyId.value = dom.id
  try {
    await subsitesAPI.activateDomain(subsiteId, dom.id)
    appStore.showSuccess(t('admin.subsites.domainsDialog.activateSuccess'))
    await refreshAfterDomainMutation(subsiteId)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    domainBusyId.value = null
  }
}

async function handleDisableDomain(subsiteId: number, dom: SubsiteDomain) {
  domainBusyId.value = dom.id
  try {
    await subsitesAPI.disableDomain(subsiteId, dom.id)
    appStore.showSuccess(t('admin.subsites.domainsDialog.disableSuccess'))
    await refreshAfterDomainMutation(subsiteId)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    domainBusyId.value = null
  }
}

async function confirmDeleteDomain() {
  const target = pendingDeleteDomain.value
  pendingDeleteDomain.value = null
  if (!target) return
  domainBusyId.value = target.domain.id
  try {
    await subsitesAPI.deleteDomain(target.subsiteId, target.domain.id)
    appStore.showSuccess(t('admin.subsites.domainsDialog.deleteSuccess'))
    await refreshAfterDomainMutation(target.subsiteId)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    domainBusyId.value = null
  }
}

// Suspend / Resume / Close
const suspendTarget = ref<AdminSubsiteItem | null>(null)
const suspendReason = ref('')
const resumeTarget = ref<AdminSubsiteItem | null>(null)
const resumeReason = ref('')
const closeTarget = ref<AdminSubsiteItem | null>(null)
const closeReason = ref('')
const closeMigrationPolicy = ref<'fallback_main_standard' | 'keep_disabled'>('fallback_main_standard')

function openSuspendDialog(item: AdminSubsiteItem) {
  suspendTarget.value = item
  suspendReason.value = ''
}

async function handleSuspendSubsite() {
  if (!suspendTarget.value || !suspendReason.value.trim()) return
  const id = suspendTarget.value.id
  actionBusyId.value = id
  try {
    await subsitesAPI.suspend(id, { reason: suspendReason.value.trim() })
    suspendTarget.value = null
    appStore.showSuccess(t('admin.subsites.suspendDialog.success'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    actionBusyId.value = null
  }
}

function openResumeDialog(item: AdminSubsiteItem) {
  resumeTarget.value = item
  resumeReason.value = ''
}

async function handleResumeSubsite() {
  if (!resumeTarget.value) return
  const id = resumeTarget.value.id
  actionBusyId.value = id
  try {
    await subsitesAPI.resume(id, resumeReason.value.trim() ? { reason: resumeReason.value.trim() } : {})
    resumeTarget.value = null
    appStore.showSuccess(t('admin.subsites.resumeDialog.success'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    actionBusyId.value = null
  }
}

function openCloseDialog(item: AdminSubsiteItem) {
  closeTarget.value = item
  closeReason.value = ''
  closeMigrationPolicy.value = 'fallback_main_standard'
}

async function handleCloseSubsite() {
  if (!closeTarget.value || !closeReason.value.trim()) return
  const id = closeTarget.value.id
  actionBusyId.value = id
  try {
    await subsitesAPI.close(id, {
      reason: closeReason.value.trim(),
      user_migration_policy: closeMigrationPolicy.value,
    })
    closeTarget.value = null
    appStore.showSuccess(t('admin.subsites.closeDialog.success'))
    await loadSubsites()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    actionBusyId.value = null
  }
}

// ==================== Tab 2: Distributable Groups & Floor Rates ====================
type AdminQuickDistributionMode = 'enable_all' | 'disable_all' | 'keep'
type AdminQuickFloorMode = 'inherit' | 'discount_ratio' | 'discount_percent' | 'percent' | 'fixed_delta' | 'uniform' | 'keep'
type AdminGroupsStatusFilter = 'all' | 'distributable' | 'closed'

const distributableGroups = ref<AdminDistributableGroup[]>([])
const groupsLoading = ref(false)
const groupsLoaded = ref(false)
const savingGroupId = ref<number | null>(null)
const batchSavingGroups = ref(false)
const adminGroupsStatusFilter = ref<AdminGroupsStatusFilter>('all')
const adminGroupsSearch = ref('')
const adminGroupsPlatformFilter = ref('')
const pendingBatchGroupsConfirm = ref<{
  title: string
  message: string
  items: BatchDistributableGroupItem[]
} | null>(null)
const groupDrafts = reactive<Record<number, { subsite_distributable: boolean; floor_input: string }>>({})
const adminQuickSetup = reactive({
  distribution: 'enable_all' as AdminQuickDistributionMode,
  floorMode: 'inherit' as AdminQuickFloorMode,
  discountRatioInput: '0.8',
  discountPercentInput: '20',
  percentInput: '10',
  deltaInput: '0.05',
  uniformInput: '1',
})

const adminGroupsCounts = computed(() => {
  let distributable = 0
  let closed = 0
  for (const row of distributableGroups.value) {
    if (row.subsite_distributable) distributable += 1
    else closed += 1
  }
  return {
    all: distributableGroups.value.length,
    distributable,
    closed,
  }
})

const adminGroupsPlatformOptions = computed(() => {
  const platforms = Array.from(
    new Set(distributableGroups.value.map((g) => (g.platform || '').trim()).filter(Boolean)),
  ).sort((a, b) => a.localeCompare(b))
  return [
    { value: '', label: t('admin.subsites.groups.filters.platformAll') },
    ...platforms.map((p) => ({ value: p, label: p })),
  ]
})

const hasActiveAdminGroupsFilter = computed(
  () =>
    adminGroupsStatusFilter.value !== 'all' ||
    adminGroupsSearch.value.trim() !== '' ||
    adminGroupsPlatformFilter.value !== '',
)

const filteredDistributableGroups = computed(() => {
  const q = adminGroupsSearch.value.trim().toLowerCase()
  const platform = adminGroupsPlatformFilter.value
  const status = adminGroupsStatusFilter.value

  return distributableGroups.value.filter((row) => {
    if (status === 'distributable' && !row.subsite_distributable) return false
    if (status === 'closed' && row.subsite_distributable) return false
    if (platform && (row.platform || '') !== platform) return false
    if (q) {
      const hay = `${row.group_name} ${row.group_id} ${row.platform || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

const adminQuickTargetGroups = computed(() =>
  hasActiveAdminGroupsFilter.value ? filteredDistributableGroups.value : distributableGroups.value,
)

function resetAdminGroupsFilters() {
  adminGroupsStatusFilter.value = 'all'
  adminGroupsSearch.value = ''
  adminGroupsPlatformFilter.value = ''
}

const adminQuickDistributionOptions = computed(() => [
  { value: 'enable_all', label: t('admin.subsites.groups.quickSetup.distributionEnableAll') },
  { value: 'disable_all', label: t('admin.subsites.groups.quickSetup.distributionDisableAll') },
  { value: 'keep', label: t('admin.subsites.groups.quickSetup.distributionKeep') },
])

const adminQuickFloorOptions = computed(() => [
  { value: 'inherit', label: t('admin.subsites.groups.quickSetup.floorInherit') },
  { value: 'discount_ratio', label: t('admin.subsites.groups.quickSetup.floorDiscountRatio') },
  { value: 'discount_percent', label: t('admin.subsites.groups.quickSetup.floorDiscountPercent') },
  { value: 'percent', label: t('admin.subsites.groups.quickSetup.floorPercent') },
  { value: 'fixed_delta', label: t('admin.subsites.groups.quickSetup.floorFixedDelta') },
  { value: 'uniform', label: t('admin.subsites.groups.quickSetup.floorUniform') },
  { value: 'keep', label: t('admin.subsites.groups.quickSetup.floorKeep') },
])

function roundSubsiteRate(value: number): number {
  return Math.round(value * 10000) / 10000
}

function syncDistributableGroupDrafts(items: AdminDistributableGroup[]) {
  for (const row of items) {
    groupDrafts[row.group_id] = {
      subsite_distributable: Boolean(row.subsite_distributable),
      floor_input: row.subsite_min_rate_multiplier != null ? String(row.subsite_min_rate_multiplier) : '',
    }
  }
  distributableGroups.value = items
}

const dirtyDistributableGroups = computed(() =>
  distributableGroups.value.filter((row) => {
    const draft = groupDrafts[row.group_id]
    if (!draft) return false
    if (Boolean(draft.subsite_distributable) !== Boolean(row.subsite_distributable)) {
      return true
    }
    const savedFloor = row.subsite_min_rate_multiplier != null ? String(row.subsite_min_rate_multiplier) : ''
    return String(draft.floor_input ?? '').trim() !== savedFloor
  }),
)

async function loadDistributableGroups() {
  groupsLoading.value = true
  try {
    const items = await subsitesAPI.listDistributableGroups()
    syncDistributableGroupDrafts(items)
    groupsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    groupsLoading.value = false
  }
}

function updateGroupDistributable(groupId: number, enabled: boolean) {
  if (batchSavingGroups.value) return
  const draft = groupDrafts[groupId]
  if (!draft) return
  draft.subsite_distributable = enabled
}

function updateGroupFloorInput(groupId: number, val: unknown) {
  if (batchSavingGroups.value) return
  const draft = groupDrafts[groupId]
  if (!draft) return
  draft.floor_input = val == null ? '' : String(val)
}

function effectiveFloorPreview(row: AdminDistributableGroup): number {
  const raw = String(groupDrafts[row.group_id]?.floor_input ?? '').trim()
  if (!raw) return row.rate_multiplier
  const parsed = Number(raw)
  return Number.isFinite(parsed) && parsed > 0 ? parsed : row.rate_multiplier
}

function isDiscountedFloor(row: AdminDistributableGroup): boolean {
  if (row.rate_multiplier <= 0) return false
  return effectiveFloorPreview(row) < row.rate_multiplier - 1e-9
}

function effectiveFloorDiscountLabel(row: AdminDistributableGroup): string | null {
  if (!isDiscountedFloor(row)) return null
  const preview = effectiveFloorPreview(row)
  const offPct = Math.round((1 - preview / row.rate_multiplier) * 1000) / 10
  if (!Number.isFinite(offPct) || offPct <= 0) return null
  return t('admin.subsites.groups.discountOffBadge', { pct: offPct })
}

async function handleSaveDistributableGroup(row: AdminDistributableGroup) {
  if (batchSavingGroups.value) return
  const draft = groupDrafts[row.group_id]
  if (!draft) return
  const rawFloor = String(draft.floor_input ?? '').trim()
  let floorValue: number | null = null
  if (rawFloor !== '') {
    const parsed = Number(rawFloor)
    if (!Number.isFinite(parsed) || parsed <= 0) {
      appStore.showError(t('admin.subsites.groups.invalidFloor'))
      return
    }
    floorValue = parsed
  }

  savingGroupId.value = row.group_id
  try {
    const updated = await subsitesAPI.updateDistributableGroup(row.group_id, {
      subsite_distributable: draft.subsite_distributable,
      subsite_min_rate_multiplier: floorValue,
    })
    row.subsite_distributable = updated.subsite_distributable
    row.subsite_min_rate_multiplier = updated.subsite_min_rate_multiplier
    row.effective_floor_rate = updated.effective_floor_rate
    draft.subsite_distributable = Boolean(updated.subsite_distributable)
    draft.floor_input =
      updated.subsite_min_rate_multiplier != null ? String(updated.subsite_min_rate_multiplier) : ''
    appStore.showSuccess(t('admin.subsites.groups.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingGroupId.value = null
  }
}

async function submitBatchDistributableGroups(items: BatchDistributableGroupItem[]) {
  if (!items.length) return
  batchSavingGroups.value = true
  try {
    const res = await subsitesAPI.batchUpdateDistributableGroups(items)
    if (res.items.length > 0) {
      syncDistributableGroupDrafts(res.items)
    } else {
      await loadDistributableGroups()
    }
    appStore.showSuccess(t('admin.subsites.groups.quickSetup.batchSuccess', { count: res.updated_count || items.length }))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchSavingGroups.value = false
  }
}

async function confirmBatchDistributableGroups() {
  const pending = pendingBatchGroupsConfirm.value
  pendingBatchGroupsConfirm.value = null
  if (!pending?.items.length) return
  await submitBatchDistributableGroups(pending.items)
}

function handleSaveDirtyDistributableGroups() {
  const dirty = dirtyDistributableGroups.value
  if (!dirty.length) return
  const payload: BatchDistributableGroupItem[] = []
  for (const row of dirty) {
    const draft = groupDrafts[row.group_id]
    if (!draft) continue
    const rawFloor = String(draft.floor_input ?? '').trim()
    let floorValue: number | null = null
    if (rawFloor !== '') {
      const parsed = Number(rawFloor)
      if (!Number.isFinite(parsed) || parsed <= 0) {
        appStore.showError(t('admin.subsites.groups.invalidFloor'))
        return
      }
      floorValue = parsed
    }
    payload.push({
      group_id: row.group_id,
      subsite_distributable: Boolean(draft.subsite_distributable),
      subsite_min_rate_multiplier: floorValue,
    })
  }
  pendingBatchGroupsConfirm.value = {
    title: t('admin.subsites.groups.quickSetup.saveDirtyConfirmTitle'),
    message: t('admin.subsites.groups.quickSetup.saveDirtyConfirmMessage', { count: payload.length }),
    items: payload,
  }
}

function handleQuickApplyDistributableGroups() {
  const targetGroups = adminQuickTargetGroups.value
  if (!targetGroups.length) return
  if (adminQuickSetup.distribution === 'keep' && adminQuickSetup.floorMode === 'keep') {
    appStore.showError(t('admin.subsites.groups.quickSetup.nothingToApply'))
    return
  }

  let discountRatioValue = 0
  let discountPercentValue = 0
  let percentValue = 0
  let deltaValue = 0
  let uniformValue = 0
  if (adminQuickSetup.floorMode === 'discount_ratio') {
    const raw = String(adminQuickSetup.discountRatioInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed <= 0 || parsed >= 1) {
      appStore.showError(t('admin.subsites.groups.quickSetup.invalidDiscountRatio'))
      return
    }
    discountRatioValue = parsed
  } else if (adminQuickSetup.floorMode === 'discount_percent') {
    const raw = String(adminQuickSetup.discountPercentInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed <= 0 || parsed >= 100) {
      appStore.showError(t('admin.subsites.groups.quickSetup.invalidDiscountPercent'))
      return
    }
    discountPercentValue = parsed
  } else if (adminQuickSetup.floorMode === 'percent') {
    const raw = String(adminQuickSetup.percentInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed < 0) {
      appStore.showError(t('admin.subsites.groups.quickSetup.invalidPercent'))
      return
    }
    percentValue = parsed
  } else if (adminQuickSetup.floorMode === 'fixed_delta') {
    const raw = String(adminQuickSetup.deltaInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed < 0) {
      appStore.showError(t('admin.subsites.groups.quickSetup.invalidDelta'))
      return
    }
    deltaValue = parsed
  } else if (adminQuickSetup.floorMode === 'uniform') {
    const raw = String(adminQuickSetup.uniformInput ?? '').trim()
    const parsed = Number(raw)
    const roundedUniform = roundSubsiteRate(parsed)
    if (raw === '' || !Number.isFinite(parsed) || !Number.isFinite(roundedUniform) || roundedUniform <= 0) {
      appStore.showError(t('admin.subsites.groups.quickSetup.invalidUniform'))
      return
    }
    uniformValue = roundedUniform
  }

  const payload: BatchDistributableGroupItem[] = []
  for (const row of targetGroups) {
    const draft = groupDrafts[row.group_id]
    const distributable =
      adminQuickSetup.distribution === 'enable_all'
        ? true
        : adminQuickSetup.distribution === 'disable_all'
          ? false
          : Boolean(draft ? draft.subsite_distributable : row.subsite_distributable)

    let floorValue: number | null = null
    if (adminQuickSetup.floorMode === 'inherit') {
      floorValue = null
    } else if (adminQuickSetup.floorMode === 'discount_ratio') {
      if (row.rate_multiplier <= 0) {
        // Free groups (`rate_multiplier === 0`) inherit base rate rather than blocking the entire batch.
        floorValue = null
      } else {
        floorValue = roundSubsiteRate(row.rate_multiplier * discountRatioValue)
        if (!Number.isFinite(floorValue) || floorValue <= 0) {
          appStore.showError(t('admin.subsites.groups.invalidFloor'))
          return
        }
      }
    } else if (adminQuickSetup.floorMode === 'discount_percent') {
      if (row.rate_multiplier <= 0) {
        floorValue = null
      } else {
        floorValue = roundSubsiteRate(row.rate_multiplier * (1 - discountPercentValue / 100))
        if (!Number.isFinite(floorValue) || floorValue <= 0) {
          appStore.showError(t('admin.subsites.groups.invalidFloor'))
          return
        }
      }
    } else if (adminQuickSetup.floorMode === 'percent') {
      if (row.rate_multiplier <= 0) {
        // Free groups (`rate_multiplier === 0`) inherit base rate rather than blocking the entire batch.
        floorValue = null
      } else {
        floorValue = roundSubsiteRate(row.rate_multiplier * (1 + percentValue / 100))
        if (!Number.isFinite(floorValue) || floorValue <= 0) {
          appStore.showError(t('admin.subsites.groups.invalidFloor'))
          return
        }
      }
    } else if (adminQuickSetup.floorMode === 'fixed_delta') {
      const computed = roundSubsiteRate(row.rate_multiplier + deltaValue)
      if (row.rate_multiplier <= 0 && computed <= 0) {
        floorValue = null
      } else if (!Number.isFinite(computed) || computed <= 0) {
        appStore.showError(t('admin.subsites.groups.invalidFloor'))
        return
      } else {
        floorValue = computed
      }
    } else if (adminQuickSetup.floorMode === 'uniform') {
      floorValue = uniformValue
    } else {
      const rawFloor = String(draft?.floor_input ?? '').trim()
      if (rawFloor !== '') {
        const parsed = Number(rawFloor)
        if (!Number.isFinite(parsed) || parsed <= 0) {
          appStore.showError(t('admin.subsites.groups.invalidFloor'))
          return
        }
        floorValue = parsed
      } else {
        floorValue = null
      }
    }

    payload.push({
      group_id: row.group_id,
      subsite_distributable: distributable,
      subsite_min_rate_multiplier: floorValue,
    })
  }

  const summaryParts: string[] = []
  if (adminQuickSetup.distribution === 'enable_all') {
    summaryParts.push(t('admin.subsites.groups.quickSetup.distributionEnableAll'))
  } else if (adminQuickSetup.distribution === 'disable_all') {
    summaryParts.push(t('admin.subsites.groups.quickSetup.distributionDisableAll'))
  }
  if (adminQuickSetup.floorMode === 'inherit') {
    summaryParts.push(t('admin.subsites.groups.quickSetup.floorInherit'))
  } else if (adminQuickSetup.floorMode === 'discount_ratio') {
    summaryParts.push(`${t('admin.subsites.groups.quickSetup.floorDiscountRatio')} ×${discountRatioValue}`)
  } else if (adminQuickSetup.floorMode === 'discount_percent') {
    summaryParts.push(`${t('admin.subsites.groups.quickSetup.floorDiscountPercent')} -${discountPercentValue}%`)
  } else if (adminQuickSetup.floorMode === 'percent') {
    summaryParts.push(`${t('admin.subsites.groups.quickSetup.floorPercent')} +${percentValue}%`)
  } else if (adminQuickSetup.floorMode === 'fixed_delta') {
    summaryParts.push(`${t('admin.subsites.groups.quickSetup.floorFixedDelta')} +${deltaValue}x`)
  } else if (adminQuickSetup.floorMode === 'uniform') {
    summaryParts.push(`${t('admin.subsites.groups.quickSetup.floorUniform')} ${uniformValue}x`)
  }

  pendingBatchGroupsConfirm.value = {
    title: t('admin.subsites.groups.quickSetup.confirmTitle'),
    message: t('admin.subsites.groups.quickSetup.confirmMessage', {
      count: payload.length,
      summary: summaryParts.join(' · '),
    }),
    items: payload,
  }
}

// ==================== Tab 3: Global Commission Ledger ====================
const ledgerItems = ref<Array<SubsiteCommissionLedgerItem & { subsite_name?: string }>>([])
const ledgerTotal = ref(0)
const ledgerLoading = ref(false)
const ledgerLoaded = ref(false)
const ledgerQuery = reactive({
  page: 1,
  page_size: 20,
  subsite_id: undefined as number | undefined,
  status: '',
  source_type: '',
  search: '',
})

async function loadLedger() {
  ledgerLoading.value = true
  try {
    const subsiteId = Number(ledgerQuery.subsite_id)
    const hasValidSubsiteId = Number.isSafeInteger(subsiteId) && subsiteId > 0
    const search = ledgerQuery.search.trim()
    const res = await subsitesAPI.listLedger({
      page: ledgerQuery.page,
      page_size: ledgerQuery.page_size,
      ...(hasValidSubsiteId ? { subsite_id: subsiteId } : {}),
      ...(ledgerQuery.status ? { status: ledgerQuery.status } : {}),
      ...(ledgerQuery.source_type ? { source_type: ledgerQuery.source_type } : {}),
      ...(search ? { search } : {}),
    })
    ledgerItems.value = res.items || []
    ledgerTotal.value = res.total ?? ledgerItems.value.length
    ledgerLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    ledgerLoading.value = false
  }
}

function handleLedgerSearch() {
  ledgerQuery.page = 1
  void loadLedger()
}

function handleLedgerPageChange(page: number) {
  ledgerQuery.page = page
  void loadLedger()
}

function handleLedgerPageSizeChange(pageSize: number) {
  ledgerQuery.page_size = pageSize
  ledgerQuery.page = 1
  void loadLedger()
}

// ==================== Tab 4: Subsite Audit Logs ====================
const auditItems = ref<Array<SubsiteAuditLogItem & { subsite_name?: string }>>([])
const auditTotal = ref(0)
const auditLoading = ref(false)
const auditLoaded = ref(false)
const auditQuery = reactive({
  page: 1,
  page_size: 20,
  subsite_id: undefined as number | undefined,
  action: '',
  search: '',
})

async function loadAuditLogs() {
  auditLoading.value = true
  try {
    const subsiteId = Number(auditQuery.subsite_id)
    const hasValidSubsiteId = Number.isSafeInteger(subsiteId) && subsiteId > 0
    const action = auditQuery.action.trim()
    const search = auditQuery.search.trim()
    const res = await subsitesAPI.listAuditLogs({
      page: auditQuery.page,
      page_size: auditQuery.page_size,
      ...(hasValidSubsiteId ? { subsite_id: subsiteId } : {}),
      ...(action ? { action } : {}),
      ...(search ? { search } : {}),
    })
    auditItems.value = res.items || []
    auditTotal.value = res.total ?? auditItems.value.length
    auditLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    auditLoading.value = false
  }
}

function handleAuditSearch() {
  auditQuery.page = 1
  void loadAuditLogs()
}

function handleAuditPageChange(page: number) {
  auditQuery.page = page
  void loadAuditLogs()
}

function handleAuditPageSizeChange(pageSize: number) {
  auditQuery.page_size = pageSize
  auditQuery.page = 1
  void loadAuditLogs()
}

// ==================== Tab 2: Self-Service Applications ====================
const applications = ref<SubsiteApplication[]>([])
const applicationsTotal = ref(0)
const applicationsLoading = ref(false)
const applicationsLoaded = ref(false)
const applicationActionBusyId = ref<number | null>(null)
const applicationsQuery = reactive({ page: 1, page_size: 20, status: '', search: '' })
const applicationDetailTarget = ref<SubsiteApplication | null>(null)
const approveAppTarget = ref<SubsiteApplication | null>(null)
const approveAppNote = ref('')
const rejectOrCloseTarget = ref<{ app: SubsiteApplication; mode: 'reject' | 'close' } | null>(null)
const reviewAppReason = ref('')
let applicationsRequestId = 0
let applicationReviewOpId = 0

async function loadApplications() {
  const reqId = ++applicationsRequestId
  applicationsLoading.value = true
  try {
    const search = applicationsQuery.search.trim()
    const res = await subsitesAPI.listApplications({
      page: applicationsQuery.page,
      page_size: applicationsQuery.page_size,
      ...(applicationsQuery.status ? { status: applicationsQuery.status } : {}),
      ...(search ? { search } : {}),
    })
    if (reqId !== applicationsRequestId) return
    applications.value = res.items || []
    applicationsTotal.value = res.total ?? applications.value.length
    applicationsLoaded.value = true
  } catch (error) {
    if (reqId === applicationsRequestId) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  } finally {
    if (reqId === applicationsRequestId) {
      applicationsLoading.value = false
    }
  }
}

function handleApplicationsSearch() {
  applicationsQuery.page = 1
  void loadApplications()
}

function handleApplicationsPageChange(page: number) {
  applicationsQuery.page = page
  void loadApplications()
}

function handleApplicationsPageSizeChange(pageSize: number) {
  applicationsQuery.page_size = pageSize
  applicationsQuery.page = 1
  void loadApplications()
}

function openApproveApplicationDialog(app: SubsiteApplication) {
  approveAppTarget.value = app
  approveAppNote.value = ''
}

function openRejectOrCloseApplicationDialog(app: SubsiteApplication, mode: 'reject' | 'close') {
  rejectOrCloseTarget.value = { app, mode }
  reviewAppReason.value = ''
}

function openApproveFromDetail() {
  if (!applicationDetailTarget.value) return
  const target = applicationDetailTarget.value
  applicationDetailTarget.value = null
  openApproveApplicationDialog(target)
}

function openRejectFromDetail(mode: 'reject' | 'close') {
  if (!applicationDetailTarget.value) return
  const target = applicationDetailTarget.value
  applicationDetailTarget.value = null
  openRejectOrCloseApplicationDialog(target, mode)
}

async function handleApproveApplication() {
  if (!approveAppTarget.value) return
  const target = approveAppTarget.value
  const id = target.id
  const opId = ++applicationReviewOpId
  applicationActionBusyId.value = id
  try {
    const note = approveAppNote.value.trim()
    await subsitesAPI.approveApplication(id, note ? { note } : {})
    if (approveAppTarget.value === target) {
      approveAppTarget.value = null
    }
    appStore.showSuccess(t('admin.subsites.applications.approveSuccess'))
    await Promise.all([loadApplications(), loadSubsites()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (opId === applicationReviewOpId && applicationActionBusyId.value === id) {
      applicationActionBusyId.value = null
    }
  }
}

async function handleRejectOrCloseApplication() {
  if (!rejectOrCloseTarget.value || !reviewAppReason.value.trim()) return
  const target = rejectOrCloseTarget.value
  const { app, mode } = target
  const reason = reviewAppReason.value.trim()
  const opId = ++applicationReviewOpId
  applicationActionBusyId.value = app.id
  try {
    if (mode === 'reject') {
      await subsitesAPI.rejectApplication(app.id, { reason })
      appStore.showSuccess(t('admin.subsites.applications.rejectSuccess'))
    } else {
      await subsitesAPI.closeApplication(app.id, { reason })
      appStore.showSuccess(t('admin.subsites.applications.closeSuccess'))
    }
    if (rejectOrCloseTarget.value === target) {
      rejectOrCloseTarget.value = null
    }
    await loadApplications()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (opId === applicationReviewOpId && applicationActionBusyId.value === app.id) {
      applicationActionBusyId.value = null
    }
  }
}

// ==================== Subsite Security Isolation Modal ====================
const ADMIN_SUBSITE_OAUTH_PROVIDERS: SubsiteOAuthProviderKey[] = [
  'github',
  'google',
  'linuxdo',
  'oidc',
  'wechat',
  'dingtalk',
]
const securityDialogTarget = ref<AdminSubsiteItem | null>(null)
const securityStatus = ref<SubsiteSecurityConfigDTO | null>(null)
const securityStatusLoading = ref(false)
const securityActionBusy = ref(false)
const securityResetForm = reactive<{
  scope: AdminSubsiteSecurityScope
  mode: AdminSubsiteSecurityActionMode
  reason: string
}>({
  scope: 'all',
  mode: 'reset',
  reason: '',
})

const securityScopeOptions = computed(() => [
  { value: 'all', label: t('admin.subsites.securityDialog.scopes.all') },
  { value: 'captcha', label: t('admin.subsites.securityDialog.scopes.captcha') },
  { value: 'oauth', label: t('admin.subsites.securityDialog.scopes.oauth') },
  { value: 'smtp', label: t('admin.subsites.securityDialog.scopes.smtp') },
])

const securityModeOptions = computed(() => [
  { value: 'reset', label: t('admin.subsites.securityDialog.modes.reset') },
  { value: 'disable', label: t('admin.subsites.securityDialog.modes.disable') },
])

let securityDialogRequestToken = 0

async function openSecurityDialog(row: AdminSubsiteItem) {
  const requestToken = ++securityDialogRequestToken
  securityDialogTarget.value = row
  securityStatus.value = null
  securityStatusLoading.value = true
  securityResetForm.scope = 'all'
  securityResetForm.mode = 'reset'
  securityResetForm.reason = ''
  try {
    const status = await subsitesAPI.getSecurityStatus(row.id)
    if (requestToken !== securityDialogRequestToken) return
    securityStatus.value = status
  } catch (error) {
    if (requestToken !== securityDialogRequestToken) return
    if (!isStepUpCancelled(error)) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
    securityDialogTarget.value = null
  } finally {
    if (requestToken === securityDialogRequestToken) {
      securityStatusLoading.value = false
    }
  }
}

function closeSecurityDialog() {
  securityDialogRequestToken += 1
  securityDialogTarget.value = null
  securityStatus.value = null
  securityStatusLoading.value = false
}

async function handleResetSubsiteSecurity() {
  if (!securityDialogTarget.value || !securityResetForm.reason.trim()) return
  securityActionBusy.value = true
  try {
    const updated = await subsitesAPI.resetSecurity(securityDialogTarget.value.id, {
      scope: securityResetForm.scope,
      mode: securityResetForm.mode,
      reason: securityResetForm.reason.trim(),
    })
    securityStatus.value = updated
    securityResetForm.reason = ''
    appStore.showSuccess(
      securityResetForm.mode === 'disable'
        ? t('admin.subsites.securityDialog.disableSuccess')
        : t('admin.subsites.securityDialog.resetSuccess'),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    securityActionBusy.value = false
  }
}

async function loadPendingWithdrawalsBadge() {
  if (typeof subsitesAPI.listWithdrawals !== 'function') return
  try {
    const res = await subsitesAPI.listWithdrawals({ page: 1, page_size: 1, status: 'pending' })
    const count = Number(res?.summary?.pending_count ?? res?.total ?? 0)
    pendingWithdrawalsCount.value = Number.isFinite(count) && count > 0 ? count : 0
  } catch {
    // Non-blocking badge prefetch; opening the withdrawals tab surfaces full errors.
  }
}

async function refreshActiveTab() {
  refreshing.value = true
  try {
    if (activeTab.value === 'subsites') await Promise.all([loadSubsiteConfig(), loadSubsites()])
    else if (activeTab.value === 'applications') await loadApplications()
    else if (activeTab.value === 'withdrawals') await adminWithdrawalsPanelRef.value?.refresh()
    else if (activeTab.value === 'groups') await loadDistributableGroups()
    else if (activeTab.value === 'selfOperated') await adminSelfOperatedPanelRef.value?.refresh()
    else if (activeTab.value === 'ledger') await loadLedger()
    else if (activeTab.value === 'audit') await loadAuditLogs()
  } finally {
    refreshing.value = false
  }
}

let skipNextSelfOperatedEnsure = false

function firstQueryString(raw: unknown): string {
  if (Array.isArray(raw)) {
    return typeof raw[0] === 'string' ? raw[0].trim() : ''
  }
  return typeof raw === 'string' ? raw.trim() : ''
}

function parseAdminTabQuery(raw: string): AdminTab | null {
  switch (raw) {
    case 'subsites':
    case 'applications':
    case 'withdrawals':
    case 'groups':
    case 'ledger':
    case 'audit':
      return raw
    case 'self-operated':
    case 'selfOperated':
    case 'self_operated':
      return 'selfOperated'
    default:
      return null
  }
}

async function applyRouteQuery() {
  const targetTab = parseAdminTabQuery(firstQueryString(route.query.tab))
  if (!targetTab) return

  const rawSubtab = firstQueryString(route.query.subtab)
  const subtab: 'groups' | 'accounts' | undefined =
    rawSubtab === 'accounts' || rawSubtab === 'groups' ? rawSubtab : undefined
  const rawSearch = firstQueryString(route.query.search)
  const isSelfOperated = targetTab === 'selfOperated'

  if (isSelfOperated && activeTab.value !== 'selfOperated') {
    skipNextSelfOperatedEnsure = true
  }
  activeTab.value = targetTab

  if (isSelfOperated) {
    await nextTick()
    await adminSelfOperatedPanelRef.value?.applyQueryFilters({
      subtab,
      search: rawSearch,
    })
  }
}

watch(activeTab, (tab) => {
  if (tab === 'applications' && !applicationsLoaded.value) void loadApplications()
  else if (tab === 'withdrawals') void adminWithdrawalsPanelRef.value?.ensureLoaded()
  else if (tab === 'groups' && !groupsLoaded.value) void loadDistributableGroups()
  else if (tab === 'selfOperated') {
    if (skipNextSelfOperatedEnsure) {
      skipNextSelfOperatedEnsure = false
      return
    }
    void adminSelfOperatedPanelRef.value?.ensureLoaded()
  } else if (tab === 'ledger' && !ledgerLoaded.value) void loadLedger()
  else if (tab === 'audit' && !auditLoaded.value) void loadAuditLogs()
})

watch(
  [() => route.query.tab, () => route.query.subtab, () => route.query.search],
  () => {
    void applyRouteQuery()
  },
)

onMounted(() => {
  document.addEventListener('mousedown', handleOwnerOutsideClick)
  void Promise.all([loadSubsiteConfig(), loadSubsites(), loadPendingWithdrawalsBadge()])
  void applyRouteQuery()
})

onUnmounted(() => {
  clearPendingOwnerSearch()
  document.removeEventListener('mousedown', handleOwnerOutsideClick)
})
</script>

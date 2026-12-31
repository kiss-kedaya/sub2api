<template>
  <AppLayout>
    <div class="subsite-admin-page flex min-w-0 flex-col gap-4 pb-16 sm:gap-5 sm:pb-8">
      <UserPageHeader
        flush
        :title="overview?.subsite.site_name || t('subsiteAdmin.title')"
        :description="t('subsiteAdmin.description')"
      >
        <template v-if="overview?.subsite" #badge>
          <UBadge
            :color="subsiteStatusColor(overview.subsite.status)"
            variant="subtle"
            size="sm"
            class="shrink-0"
            data-testid="subsite-status-badge"
          >
            {{ t(`subsiteAdmin.status.${overview.subsite.status}`) }}
          </UBadge>
        </template>
        <template v-if="overview?.subsite && isWideNavbar" #actions>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-rotate-cw"
            square
            :disabled="refreshingCurrentTab"
            :ui="{ leadingIcon: refreshingCurrentTab ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="subsite-refresh-btn"
            @click="refreshActiveTab"
          />
        </template>
      </UserPageHeader>

      <!-- Initial Loading Skeleton -->
      <div v-if="showInitialSkeleton" class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" data-testid="subsite-loading">
        <div v-for="n in 4" :key="n" class="surface-card space-y-3 p-5">
          <USkeleton class="h-3.5 w-[48%] rounded-md" />
          <USkeleton class="h-7 w-[64%] rounded-md" />
          <USkeleton class="h-3 w-[76%] rounded-md" />
        </div>
      </div>

      <div v-else-if="initialLoading && !overview" class="min-h-36" aria-busy="true" />

      <!-- Not a Subsite Owner / Access Denied State -->
      <div
        v-else-if="notOwnerError"
        class="surface-card mx-auto flex max-w-lg flex-col items-center gap-4 p-8 text-center"
        data-testid="subsite-not-owner"
      >
        <div class="icon-orb-primary flex size-12 items-center justify-center" aria-hidden="true">
          <UIcon name="i-kubai-store" class="size-6" />
        </div>
        <div class="space-y-1.5">
          <h2 class="text-lg font-semibold text-highlighted">{{ t('subsiteAdmin.states.notOwnerTitle') }}</h2>
          <p class="text-sm text-muted">{{ t('subsiteAdmin.states.notOwnerDescription') }}</p>
        </div>
        <UButton color="primary" to="/dashboard" :label="t('subsiteAdmin.states.backToDashboard')" />
      </div>

      <!-- Load Failure Banner -->
      <UAlert
        v-else-if="loadError && !overview"
        color="error"
        variant="subtle"
        icon="i-kubai-circle-alert"
        :title="loadError"
        data-testid="subsite-load-error"
      >
        <template #actions>
          <UButton color="error" variant="soft" size="sm" :label="t('common.tryAgain')" @click="loadOverview" />
        </template>
      </UAlert>

      <!-- Main Subsite Owner Workspace -->
      <template v-else-if="overview">
        <UAlert
          v-if="overview.subsite.status === 'pending'"
          color="primary"
          variant="subtle"
          icon="i-kubai-clock"
          :title="t('subsiteAdmin.states.pendingNotice')"
          data-testid="subsite-pending-alert"
        />
        <UAlert
          v-else-if="overview.subsite.status === 'suspended'"
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :title="t('subsiteAdmin.states.suspendedNotice')"
          data-testid="subsite-suspended-alert"
        />
        <UAlert
          v-else-if="overview.subsite.status === 'closed'"
          color="neutral"
          variant="subtle"
          icon="i-kubai-lock"
          :title="t('subsiteAdmin.states.closedNotice')"
          data-testid="subsite-closed-alert"
        />

        <PageToolbar>
          <template #left>
            <div class="flex w-full min-w-0 items-center gap-1.5">
              <div
                ref="tabsScrollRef"
                v-bind="mainTabsFadeAttrs"
                :style="mainTabsFadeMaskStyle"
                class="min-w-0 flex-1 overflow-x-auto overflow-y-hidden scrollbar-hide"
              >
                <UTabs
                  v-model="activeTab"
                  :items="tabItems"
                  :content="false"
                  variant="link"
                  class="w-max"
                  :ui="{
                    list: 'border-b-0 flex-nowrap w-max',
                    trigger: 'shrink-0 grow-0 whitespace-nowrap max-sm:min-h-11',
                    indicator: 'bottom-0',
                  }"
                />
              </div>

              <!-- Mobile Section Switcher upgraded to Bottom Drawer with 44px tap targets -->
              <UDrawer
                v-if="!isDesktopViewport"
                v-model:open="mobileNavOpen"
                direction="bottom"
                :title="t('subsiteAdmin.mobileNav.sectionsTitle')"
              >
                <UButton
                  size="sm"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-layout-grid"
                  class="relative min-h-11 shrink-0"
                  :label="t('subsiteAdmin.mobileNav.allSections')"
                  data-testid="mobile-section-switcher-btn"
                >
                  <template v-if="effectiveErroredDomainsCount > 0" #trailing>
                    <span class="size-1.5 rounded-full bg-error" aria-hidden="true" />
                  </template>
                </UButton>
                <template #body>
                  <div
                    class="space-y-3 pb-[max(1rem,env(safe-area-inset-bottom))]"
                    data-testid="mobile-section-switcher-panel"
                  >
                    <div class="grid grid-cols-2 gap-2">
                      <button
                        v-for="tab in tabItems"
                        :key="tab.value"
                        type="button"
                        :class="[
                          'flex min-h-11 cursor-pointer items-center justify-between gap-1.5 rounded-xl border px-3 py-2 text-left text-xs font-medium transition-colors',
                          activeTab === tab.value
                            ? 'border-primary/50 bg-primary/10 text-primary dark:bg-primary/15'
                            : 'border-default bg-default text-default hover:border-accented hover:bg-elevated/60',
                        ]"
                        :data-testid="`mobile-nav-jump-${tab.value}`"
                        @click="selectMobileSection(tab.value as MainTab)"
                      >
                        <span class="flex min-w-0 items-center gap-1.5">
                          <UIcon :name="tab.icon" class="size-4 shrink-0" aria-hidden="true" />
                          <span class="truncate">{{ tab.label }}</span>
                        </span>
                        <span
                          v-if="tab.value === 'domains' && effectiveErroredDomainsCount > 0"
                          class="size-2 shrink-0 rounded-full bg-error"
                          :title="t('subsiteAdmin.mobileNav.domainAlertBadge')"
                        />
                      </button>
                    </div>
                  </div>
                </template>
              </UDrawer>

              <UButton
                v-if="!isWideNavbar && overview?.subsite"
                size="sm"
                color="neutral"
                variant="outline"
                icon="i-kubai-rotate-cw"
                square
                class="min-h-11 min-w-11 shrink-0 justify-center"
                :disabled="refreshingCurrentTab"
                :ui="{ leadingIcon: refreshingCurrentTab ? 'animate-spin motion-reduce:animate-none' : '' }"
                :title="t('common.refresh')"
                :aria-label="t('common.refresh')"
                data-testid="subsite-refresh-btn"
                @click="refreshActiveTab"
              />
            </div>
          </template>
        </PageToolbar>

        <!-- ==================== TAB 1: OVERVIEW & WALLET ==================== -->
        <section v-if="mountedTabs.overview" v-show="activeTab === 'overview'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-overview">
          <!-- Actionable Domain Error Alert on Overview (available on initial load via overview.errored_domains_count) -->
          <UAlert
            v-if="effectiveErroredDomainsCount > 0"
            color="error"
            variant="subtle"
            icon="i-kubai-shield-alert"
            :title="t('subsiteAdmin.overview.domainErrorAlertTitle', { count: effectiveErroredDomainsCount })"
            :description="t('subsiteAdmin.overview.domainErrorAlertDesc')"
            data-testid="overview-domain-error-alert"
          >
            <template #actions>
              <UButton
                size="xs"
                color="error"
                variant="soft"
                icon="i-kubai-wrench"
                class="max-sm:min-h-11 max-sm:px-3.5"
                :label="t('subsiteAdmin.overview.fixDomainNow')"
                data-testid="overview-fix-domain-btn"
                @click="jumpToFirstErroredDomain"
              />
            </template>
          </UAlert>

          <!-- Self-Hiding Onboarding Checklist -->
          <div
            v-if="showOnboardingChecklist"
            class="surface-card space-y-3 p-4 sm:p-5"
            data-testid="subsite-onboarding-checklist"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <h2 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.overview.onboarding.title') }}</h2>
                <UBadge color="primary" variant="subtle" size="xs">
                  {{ t('subsiteAdmin.overview.onboarding.progress', { done: onboardingDoneCount }) }}
                </UBadge>
              </div>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                :label="t('subsiteAdmin.overview.onboarding.dismiss')"
                data-testid="onboarding-dismiss-btn"
                @click="dismissOnboardingChecklist"
              />
            </div>
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-4">
              <div
                v-for="item in onboardingSteps"
                :key="item.key"
                :class="[
                  'flex min-w-0 items-center justify-between gap-2 rounded-xl border px-3.5 py-2.5 transition-colors',
                  item.done
                    ? 'border-success/30 bg-success/5'
                    : 'border-default bg-muted/30 hover:border-primary/40'
                ]"
                :data-testid="`onboarding-step-${item.key}`"
              >
                <button
                  type="button"
                  class="flex min-w-0 flex-1 items-center gap-2 text-left"
                  @click="handleOnboardingStepClick(item.key)"
                >
                  <UIcon
                    :name="item.done ? 'i-kubai-circle-check' : 'i-kubai-circle'"
                    :class="['size-4 shrink-0', item.done ? 'text-success' : 'text-muted']"
                  />
                  <span :class="['truncate text-xs font-medium', item.done ? 'text-muted line-through' : 'text-highlighted']">
                    {{ item.label }}
                  </span>
                </button>
                <UButton
                  v-if="item.key === 'share' && onboardingShareUrl"
                  size="xs"
                  color="primary"
                  variant="soft"
                  icon="i-kubai-copy"
                  class="shrink-0"
                  :label="t('subsiteAdmin.overview.onboarding.copyLink')"
                  data-testid="onboarding-copy-share-btn"
                  @click.stop="copyOnboardingShareLink"
                />
                <UIcon
                  v-else
                  name="i-kubai-chevron-right"
                  class="size-3.5 shrink-0 text-muted"
                />
              </div>
            </div>
          </div>

          <div class="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4">
            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <div class="flex items-center justify-between gap-1.5">
                <p class="flex min-w-0 items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                  <UIcon name="i-kubai-users" class="size-3.5 shrink-0 text-primary sm:size-4" />
                  <span class="truncate">{{ t('subsiteAdmin.overview.totalUsers') }}</span>
                </p>
                <UBadge
                  :color="(overview.stats.today_new_users ?? 0) > 0 ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                  class="shrink-0 whitespace-nowrap tabular-nums"
                  :title="t('subsiteAdmin.overview.todayNewUsers', { count: overview.stats.today_new_users ?? 0 })"
                  data-testid="subsite-overview-today-new-users"
                >
                  {{ t('subsiteAdmin.overview.todayNewUsersShort', { count: overview.stats.today_new_users ?? 0 }) }}
                </UBadge>
              </div>
              <p class="mt-2 text-xl font-semibold tabular-nums text-highlighted sm:text-2xl">
                {{ overview.stats.total_users.toLocaleString() }}
              </p>
              <p class="mt-auto pt-1.5 truncate text-[11px] text-muted sm:text-xs">
                {{ t('subsiteAdmin.overview.activeUsersHint', { count: overview.stats.active_users }) }}
              </p>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex min-w-0 items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-kubai-wallet" class="size-3.5 shrink-0 text-success sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.availableCommission') }}</span>
              </p>
              <p class="amount amount-positive mt-2 whitespace-normal break-words text-xl sm:text-2xl">
                {{ formatSubsiteUsd(overview.wallet.available_commission, 4) }}
              </p>
              <div class="mt-auto flex flex-wrap items-center justify-between gap-1.5 pt-1.5">
                <p class="min-w-0 truncate text-[11px] tabular-nums text-muted sm:text-xs">
                  {{ t('subsiteAdmin.overview.ownerBalanceHint', { amount: formatSubsiteUsd(overview.wallet.owner_balance) }) }}
                </p>
                <div class="flex shrink-0 flex-wrap items-center gap-1.5">
                  <UButton
                    size="xs"
                    color="primary"
                    variant="soft"
                    class="shrink-0"
                    :disabled="overview.wallet.available_commission <= 0"
                    :label="t('subsiteAdmin.overview.transferToBalance')"
                    data-testid="open-transfer-commission-btn"
                    @click="openTransferCommissionModal"
                  />
                  <UButton
                    size="xs"
                    color="success"
                    variant="soft"
                    icon="i-kubai-banknote"
                    class="shrink-0"
                    :label="t('subsiteAdmin.overview.applyWithdrawal')"
                    data-testid="open-withdrawals-shortcut-btn"
                    @click="openWithdrawalsSubtab"
                  />
                </div>
              </div>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-kubai-clock" class="size-3.5 shrink-0 text-warning sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.frozenCommission') }}</span>
              </p>
              <p class="amount amount-pending mt-2 whitespace-normal break-words text-xl sm:text-2xl">
                {{ formatSubsiteUsd(overview.wallet.frozen_commission, 4) }}
              </p>
              <p class="mt-auto pt-1.5 truncate text-[11px] text-muted sm:text-xs">
                {{ t('subsiteAdmin.overview.freezeDaysHint', { days: overview.subsite.commission_freeze_days }) }}
              </p>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-kubai-trending-up" class="size-3.5 shrink-0 text-primary sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.totalEarned') }}</span>
              </p>
              <p class="amount mt-2 whitespace-normal break-words text-xl text-highlighted sm:text-2xl">
                {{ formatSubsiteUsd(overview.wallet.total_earned, 4) }}
              </p>
              <p class="mt-auto pt-1.5 truncate text-[11px] text-muted sm:text-xs">
                {{ t(`subsiteAdmin.rebateMode.${overview.subsite.rebate_mode}`) }}
              </p>
            </div>
          </div>

          <UAlert
            v-if="overview.wallet.debt_balance > 0"
            color="error"
            variant="subtle"
            icon="i-kubai-octagon-alert"
            :title="t('subsiteAdmin.overview.debtWarning', { amount: formatSubsiteUsd(overview.wallet.debt_balance, 4) })"
          >
            <template #description>
              <span class="amount amount-reversal text-xs">
                -{{ formatSubsiteUsd(overview.wallet.debt_balance, 4) }}
              </span>
            </template>
          </UAlert>

          <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-3">
            <!-- Period Stats + Profit Trend Bars (Wallet Credited vs Est. Net Profit) -->
            <SubsiteProfitTrendCard
              v-model:period="selectedPeriod"
              class="lg:col-span-2"
              :stats="overview.stats"
              :daily-trend="overview.daily_trend"
            />

            <!-- Quick Health Summary -->
            <div class="surface-card flex min-w-0 flex-col gap-3 p-4 sm:p-5">
              <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.overview.quickStatusTitle') }}</h2>
              <div class="record-divide text-sm">
                <div class="flex items-center justify-between gap-2 py-2.5">
                  <span class="shrink-0 text-muted">{{ t('subsiteAdmin.overview.primaryDomain') }}</span>
                  <button
                    v-if="!overview.primary_domain"
                    type="button"
                    class="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-primary hover:underline"
                    @click="activeTab = 'domains'"
                  >
                    <span>{{ t('subsiteAdmin.overview.goBindDomain') }}</span>
                    <UIcon name="i-kubai-chevron-right" class="size-3.5" />
                  </button>
                  <div v-else class="flex min-w-0 items-center gap-1">
                    <button
                      type="button"
                      class="truncate cursor-pointer font-mono text-xs font-medium text-highlighted hover:text-primary"
                      @click="activeTab = 'domains'"
                    >
                      {{ overview.primary_domain }}
                    </button>
                    <button
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.domain')"
                      data-testid="copy-overview-primary-domain"
                      @click.stop="copyValue(overview.primary_domain)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </div>
                <div class="flex items-center justify-between gap-2 py-2.5">
                  <span class="text-muted">{{ t('subsiteAdmin.overview.activeGroups') }}</span>
                  <span class="font-semibold tabular-nums text-highlighted">{{ overview.active_groups_count ?? groups.length }}</span>
                </div>
                <div v-if="overview.self_operated_summary" class="flex items-center justify-between gap-2 py-2.5">
                  <span class="text-muted">{{ t('subsiteAdmin.overview.selfOperatedGroups') }}</span>
                  <button
                    type="button"
                    class="inline-flex cursor-pointer items-center gap-1.5 text-sm font-semibold tabular-nums text-highlighted hover:text-primary"
                    data-testid="overview-quick-self-operated-groups"
                    @click="jumpToSelfOperatedGroups"
                  >
                    <span>{{ overview.self_operated_summary.total_groups }}</span>
                    <UBadge
                      v-if="overview.self_operated_summary.anomalous_accounts > 0"
                      color="error"
                      variant="subtle"
                      size="xs"
                    >
                      {{ t('subsiteAdmin.overview.selfOperated.groupAnomalyBadge', { count: overview.self_operated_summary.anomalous_accounts }) }}
                    </UBadge>
                  </button>
                </div>
                <div class="flex items-center justify-between gap-2 py-2.5">
                  <span class="text-muted">{{ t('subsiteAdmin.overview.openTickets') }}</span>
                  <UBadge :color="(overview.open_tickets_count ?? 0) > 0 ? 'warning' : 'neutral'" variant="subtle" size="sm">
                    {{ overview.open_tickets_count ?? 0 }}
                  </UBadge>
                </div>
                <div class="flex items-center justify-between gap-2 py-2.5">
                  <span class="text-muted">{{ t('subsiteAdmin.overview.stepUpReady') }}</span>
                  <UBadge :color="overview.two_factor_enabled ? 'success' : 'warning'" variant="subtle" size="sm">
                    {{ overview.two_factor_enabled ? t('subsiteAdmin.overview.stepUpEnabled') : t('subsiteAdmin.overview.stepUpRequired') }}
                  </UBadge>
                </div>
              </div>
            </div>
          </div>

          <SubsiteOverviewSelfOperatedCard
            v-if="overview.self_operated_summary && (overview.self_operated_summary.total_groups > 0 || overview.self_operated_summary.total_accounts > 0)"
            :summary="overview.self_operated_summary"
            @inspect-accounts="jumpToSelfOperatedAccounts"
            @manage-groups="jumpToSelfOperatedGroups"
          />

          <SubsiteOverviewCharts
            ref="overviewChartsRef"
            :period="selectedPeriod"
          />
        </section>

        <!-- ==================== TAB 2: DOMAINS & HTTPS ==================== -->
        <section v-if="mountedTabs.domains" v-show="activeTab === 'domains'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-domains">
          <!-- Compact Domain Health Summary Strip -->
          <div
            v-if="domains.length > 0"
            class="flex flex-wrap items-center justify-between gap-2 rounded-2xl border border-default bg-default/80 px-3.5 py-2.5 sm:px-4"
            data-testid="domain-summary-strip"
          >
            <div class="flex flex-wrap items-center gap-2 text-xs">
              <span class="font-semibold text-highlighted tabular-nums">
                {{ t('subsiteAdmin.domains.summary.total', { count: domainSummary.total }) }}
              </span>
              <UBadge color="success" variant="subtle" size="xs" class="tabular-nums">
                {{ t('subsiteAdmin.domains.summary.live', { count: domainSummary.live }) }}
              </UBadge>
              <UBadge
                v-if="domainSummary.attention > 0"
                :color="domainSummary.errored > 0 ? 'error' : 'warning'"
                variant="subtle"
                size="xs"
                class="tabular-nums"
              >
                {{ t('subsiteAdmin.domains.summary.attention', { count: domainSummary.attention }) }}
              </UBadge>
            </div>
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-kubai-circle-help"
              :label="t('subsiteAdmin.domains.summary.faqShortcut')"
              data-testid="domain-faq-shortcut-btn"
              @click="scrollToDomainFaq"
            />
          </div>

          <!-- 1-Click Neutral Wildcard Subdomain Provisioning Card (when enabled by platform admin) -->
          <SubsiteWildcardDomainCard
            v-if="wildcardBaseDomains.length > 0"
            ref="wildcardCardRef"
            :base-domains="wildcardBaseDomains"
            :max-per-subsite="wildcardMaxPerSubsite"
            :used-count="wildcardUsedCount"
            :claiming="claimingWildcardDomain"
            :server-error="wildcardClaimError"
            @claim="handleClaimWildcardDomain"
            @clear-error="wildcardClaimError = ''"
          />

          <!-- Inline Step-by-Step Domain Binding & Troubleshooting Wizard -->
          <div
            ref="domainWizardCardRef"
            :class="[
              'surface-card scroll-mt-4 space-y-4 p-4 transition-shadow duration-300 sm:p-5',
              wizardCardHighlighted ? 'ring-2 ring-primary/60' : '',
            ]"
            data-testid="domain-wizard-card"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex min-w-0 flex-wrap items-center gap-2">
                <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.domains.wizardTitle') }}</h2>
                <UBadge v-if="activeWizardDomain" color="primary" variant="subtle" size="xs" class="max-w-full truncate font-mono">
                  {{ activeWizardDomain.domain }}
                </UBadge>
              </div>
              <UButton
                v-if="wizardStep > 1 || activeWizardDomainId !== null"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-kubai-plus"
                class="shrink-0"
                :label="t('subsiteAdmin.domains.newDomainReset')"
                data-testid="wizard-reset-btn"
                @click="resetWizardToStep1"
              />
            </div>

            <UAlert
              v-if="activeWizardDomain?.status === 'disabled'"
              color="error"
              variant="subtle"
              icon="i-kubai-ban"
              :title="t('subsiteAdmin.domains.disabledDomainHint')"
              data-testid="wizard-domain-disabled-alert"
            />

            <!-- Clear 3-Step Named Progress Stepper -->
            <div class="space-y-2.5" data-testid="domain-wizard-steps">
              <div class="grid grid-cols-3 gap-1.5 sm:gap-2">
                <div
                  v-for="stepItem in wizardStepLabels"
                  :key="stepItem.step"
                  :class="[
                    'flex items-center justify-center gap-1.5 rounded-xl border px-2 py-1.5 text-xs font-medium transition-colors',
                    wizardStep === stepItem.step
                      ? 'border-primary/50 bg-primary/10 text-primary dark:bg-primary/15'
                      : wizardStep > stepItem.step
                        ? 'border-success/35 bg-success/8 text-success'
                        : 'border-default bg-elevated/40 text-muted',
                  ]"
                >
                  <UIcon
                    v-if="wizardStep > stepItem.step"
                    name="i-kubai-circle-check"
                    class="size-3.5 shrink-0"
                    aria-hidden="true"
                  />
                  <span
                    v-else
                    :class="[
                      'flex size-4 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold tabular-nums',
                      wizardStep === stepItem.step
                        ? 'bg-primary text-inverted'
                        : 'bg-default text-muted ring-1 ring-default',
                    ]"
                    aria-hidden="true"
                  >
                    {{ stepItem.step }}
                  </span>
                  <span class="truncate">{{ stepItem.label }}</span>
                </div>
              </div>
              <span class="sr-only">{{ t('auth.stepProgress', { current: wizardStep, total: 3 }) }}</span>
            </div>

            <!-- Unsaved Draft Resume / Discard Banner -->
            <UAlert
              v-if="pendingDraftBanner"
              color="primary"
              variant="subtle"
              icon="i-kubai-history"
              :title="t('subsiteAdmin.domains.draftBanner', { domain: pendingDraftBanner.domain })"
              data-testid="domain-draft-banner"
            >
              <template #actions>
                <div class="flex flex-wrap items-center gap-2">
                  <UButton
                    size="xs"
                    color="primary"
                    :label="t('subsiteAdmin.domains.resumeDraft')"
                    data-testid="resume-domain-draft-btn"
                    @click="resumePendingDraft"
                  />
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    :label="t('subsiteAdmin.domains.discardDraft')"
                    data-testid="discard-domain-draft-btn"
                    @click="discardPendingDraft"
                  />
                </div>
              </template>
            </UAlert>

            <!-- Step 1: Domain Input & DNS Provider Cards -->
            <form
              v-show="wizardStep === 1"
              class="space-y-4"
              data-testid="domain-wizard-step-1"
              @submit.prevent="handleAddDomain"
            >
              <div class="space-y-2">
                <div class="flex flex-col gap-3 sm:flex-row sm:items-center">
                  <div class="flex min-w-0 flex-1 items-center gap-1.5">
                    <UInput
                      v-model.trim="newDomainInput"
                      class="min-w-0 flex-1"
                      size="md"
                      icon="i-kubai-globe"
                      :placeholder="t('subsiteAdmin.domains.domainPlaceholder')"
                      data-testid="add-domain-input"
                    />
                    <HelpTooltip
                      trigger="auto"
                      side="bottom"
                      :content="t('subsiteAdmin.domains.recommendedFormatHint')"
                      width-class="w-72"
                    />
                  </div>
                  <UFormField
                    :label="t('subsiteAdmin.domains.setAsPrimary')"
                    class="flex shrink-0 items-center justify-between gap-2 rounded-xl border border-default bg-elevated/30 px-3 py-2 sm:border-0 sm:bg-transparent sm:p-0"
                  >
                    <USwitch v-model="newDomainPrimary" />
                  </UFormField>
                </div>

                <!-- Smart URL-Paste Cleaner Chip (e.g. https://api.foo.com/path -> api.foo.com) -->
                <div
                  v-if="cleanedDomainCandidate"
                  class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/35 bg-primary/5 px-3 py-2 text-xs"
                  data-testid="domain-clean-url-hint"
                >
                  <span class="text-default">
                    {{ t('subsiteAdmin.domains.cleanUrlHint') }}
                    <code class="font-mono font-semibold text-highlighted">{{ cleanedDomainCandidate }}</code>
                  </span>
                  <UButton
                    type="button"
                    size="xs"
                    color="primary"
                    variant="soft"
                    :label="t('subsiteAdmin.domains.cleanUrlAction', { domain: cleanedDomainCandidate })"
                    data-testid="domain-clean-url-btn"
                    @click="applyCleanedDomainCandidate"
                  />
                </div>

                <!-- Smart Apex / Root Domain Tip with 1-click subdomain suggestion -->
                <div
                  v-else-if="inputIsApexDomain && inputSuggestedSubdomain"
                  class="flex flex-col gap-2 rounded-xl border border-default bg-elevated/40 px-3 py-2 text-xs sm:flex-row sm:items-center sm:justify-between"
                  data-testid="domain-apex-input-hint"
                >
                  <div class="flex items-center gap-1.5">
                    <span class="font-medium text-highlighted">
                      {{ t('subsiteAdmin.domains.troubleshoot.apexWarningTitle') }}
                    </span>
                    <HelpTooltip
                      trigger="auto"
                      side="bottom"
                      width-class="w-72"
                      :content="t('subsiteAdmin.domains.apexInputNotice', { suggested: inputSuggestedSubdomain })"
                      :aria-label="t('subsiteAdmin.domains.troubleshoot.apexWarningTitle')"
                    />
                  </div>
                  <UButton
                    type="button"
                    size="xs"
                    color="primary"
                    variant="soft"
                    class="w-full shrink-0 justify-center sm:w-auto"
                    :label="t('subsiteAdmin.domains.useSuggestedSubdomain', { suggested: inputSuggestedSubdomain })"
                    data-testid="domain-use-subdomain-btn"
                    @click="newDomainInput = inputSuggestedSubdomain"
                  />
                </div>
              </div>

              <fieldset>
                <legend class="mb-2 text-xs font-medium text-muted">{{ t('subsiteAdmin.domains.providerLabel') }}</legend>
                <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                  <label
                    v-for="provider in dnsProviderOptions"
                    :key="provider.value"
                    class="relative min-w-0"
                  >
                    <input
                      type="radio"
                      name="subsite-dns-provider"
                      :value="provider.value"
                      :checked="wizardProvider === provider.value"
                      class="peer sr-only"
                      :data-testid="`dns-provider-${provider.value}`"
                      @change="selectDnsProvider(provider.value)"
                    />
                    <span class="flex min-h-18 cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-default bg-default px-2.5 py-2.5 text-center transition-colors hover:border-primary/60 peer-checked:border-primary peer-checked:bg-primary/5 peer-checked:ring-1 peer-checked:ring-primary">
                      <span class="flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                        <UIcon :name="provider.icon" class="size-4 text-primary shrink-0" />
                        <span class="wrap-anywhere">{{ provider.label }}</span>
                      </span>
                      <span class="text-[11px] text-muted wrap-anywhere">{{ provider.hint }}</span>
                    </span>
                  </label>
                </div>
              </fieldset>

              <div class="flex justify-end">
                <UButton
                  type="submit"
                  color="primary"
                  size="md"
                  class="w-full justify-center sm:w-auto"
                  :loading="addingDomain"
                  :disabled="!newDomainInput.trim()"
                  :label="t('subsiteAdmin.domains.nextConfigureDns')"
                  data-testid="add-domain-submit"
                />
              </div>
            </form>

            <!-- Step 2: Configure CNAME / Edge DNS & Verify (TXT-free) -->
            <div v-if="wizardStep === 2 && activeWizardDomain" class="space-y-4" data-testid="domain-wizard-step-2">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-2">
                  <p class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.domains.step2Title') }}</p>
                  <UBadge color="success" variant="subtle" size="xs" data-testid="wizard-no-txt-badge">
                    {{ t('subsiteAdmin.domains.noTxtBadge') }}
                  </UBadge>
                  <UBadge
                    v-if="activeWizardDomain.status === 'dns_verified'"
                    color="primary"
                    variant="subtle"
                    size="xs"
                    data-testid="wizard-dns-verified-badge"
                  >
                    {{ t('subsiteAdmin.domains.dnsVerifiedBadge') }}
                  </UBadge>
                </div>
                <div class="inline-flex items-center gap-1 rounded-lg bg-elevated p-0.5 ring-1 ring-inset ring-default">
                  <UButton
                    size="xs"
                    :color="dnsHostMode === 'prefix' ? 'primary' : 'neutral'"
                    :variant="dnsHostMode === 'prefix' ? 'solid' : 'ghost'"
                    :label="t('subsiteAdmin.domains.hostModePrefix')"
                    data-testid="dns-host-mode-prefix"
                    @click="dnsHostMode = 'prefix'"
                  />
                  <UButton
                    size="xs"
                    :color="dnsHostMode === 'full' ? 'primary' : 'neutral'"
                    :variant="dnsHostMode === 'full' ? 'solid' : 'ghost'"
                    :label="t('subsiteAdmin.domains.hostModeFull')"
                    data-testid="dns-host-mode-full"
                    @click="dnsHostMode = 'full'"
                  />
                </div>
              </div>

              <UAlert
                v-if="!effectiveWizardCnameTarget(activeWizardDomain)"
                color="warning"
                variant="subtle"
                icon="i-kubai-triangle-alert"
                :title="t('subsiteAdmin.domains.cnameUnsetHint')"
                data-testid="wizard-cname-unset-alert"
              />

              <!-- Desktop DNS Record Table -->
              <div class="hidden overflow-x-auto rounded-xl border border-default sm:block">
                <table class="min-w-full divide-y divide-default text-left text-xs">
                  <thead class="bg-elevated/60 text-muted">
                    <tr>
                      <th class="px-3 py-2 font-medium">{{ t('subsiteAdmin.domains.tableHeaders.type') }}</th>
                      <th class="px-3 py-2 font-medium">{{ t('subsiteAdmin.domains.tableHeaders.name') }}</th>
                      <th class="px-3 py-2 font-medium">{{ t('subsiteAdmin.domains.tableHeaders.value') }}</th>
                      <th class="px-3 py-2 font-medium">{{ t('subsiteAdmin.domains.tableHeaders.proxy') }}</th>
                    </tr>
                  </thead>
                  <tbody class="divide-y divide-default bg-default">
                    <tr>
                      <td class="px-3 py-2.5 align-top">
                        <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
                      </td>
                      <td class="px-3 py-2.5 align-top">
                        <div class="flex items-center gap-1.5">
                          <code class="rounded bg-elevated px-1.5 py-0.5 font-mono text-highlighted wrap-anywhere" data-testid="wizard-cname-host">
                            {{ formatSubsiteDnsHost(activeWizardDomain.domain, dnsHostMode) }}
                          </code>
                          <UButton
                            size="xs"
                            color="neutral"
                            variant="ghost"
                            square
                            :icon="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                            :class="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'text-success' : ''"
                            :aria-label="t('common.copy')"
                            data-testid="copy-cname-host-btn"
                            @click="copyDnsField(`cname-host-${activeWizardDomain.id}`, formatSubsiteDnsHost(activeWizardDomain.domain, dnsHostMode))"
                          />
                        </div>
                      </td>
                      <td class="px-3 py-2.5 align-top">
                        <div class="flex items-center gap-1.5">
                          <code class="rounded bg-elevated px-1.5 py-0.5 font-mono text-highlighted wrap-anywhere" data-testid="wizard-cname-value">
                            {{ effectiveWizardCnameTarget(activeWizardDomain) || t('subsiteAdmin.domains.cnamePending') }}
                          </code>
                          <UButton
                            v-if="effectiveWizardCnameTarget(activeWizardDomain)"
                            size="xs"
                            color="neutral"
                            variant="ghost"
                            square
                            :icon="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                            :class="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'text-success' : ''"
                            :aria-label="t('common.copy')"
                            data-testid="copy-cname-value-btn"
                            @click="copyDnsField(`cname-val-${activeWizardDomain.id}`, effectiveWizardCnameTarget(activeWizardDomain))"
                          />
                        </div>
                      </td>
                      <td class="px-3 py-2.5 align-top">
                        <div class="flex items-center gap-1.5">
                          <UBadge color="warning" variant="subtle" size="xs" data-testid="cname-proxy-off-badge">
                            {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                          </UBadge>
                          <HelpTooltip
                            trigger="auto"
                            side="bottom"
                            :content="t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(activeWizardDomain) || t('subsiteAdmin.domains.cnameTargetFallback') })"
                            width-class="w-72"
                          />
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>

              <!-- Mobile High-Contrast Copyable DNS Record Card -->
              <div class="space-y-3 rounded-xl border border-default bg-default p-3.5 text-xs sm:hidden">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
                  <div class="flex items-center gap-1.5">
                    <UBadge color="warning" variant="subtle" size="xs">
                      {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                    </UBadge>
                    <HelpTooltip
                      trigger="auto"
                      side="bottom"
                      :content="t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(activeWizardDomain) || t('subsiteAdmin.domains.cnameTargetFallback') })"
                      width-class="w-72"
                      data-testid="wizard-apex-record-hint"
                    />
                  </div>
                </div>
                <div class="space-y-1.5">
                  <span class="block text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.name') }}</span>
                  <div class="flex items-center justify-between gap-2 rounded-xl border border-default/70 bg-elevated/60 px-3 py-2">
                    <code class="min-w-0 flex-1 font-mono text-xs font-semibold text-highlighted wrap-anywhere">
                      {{ formatSubsiteDnsHost(activeWizardDomain.domain, dnsHostMode) }}
                    </code>
                    <UButton
                      size="xs"
                      :color="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'success' : 'primary'"
                      variant="soft"
                      class="shrink-0"
                      :icon="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                      :label="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
                      @click="copyDnsField(`cname-host-${activeWizardDomain.id}`, formatSubsiteDnsHost(activeWizardDomain.domain, dnsHostMode))"
                    />
                  </div>
                </div>
                <div class="space-y-1.5">
                  <span class="block text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.value') }}</span>
                  <div class="flex items-center justify-between gap-2 rounded-xl border border-default/70 bg-elevated/60 px-3 py-2">
                    <code class="min-w-0 flex-1 font-mono text-xs font-semibold text-highlighted wrap-anywhere">
                      {{ effectiveWizardCnameTarget(activeWizardDomain) || t('subsiteAdmin.domains.cnamePending') }}
                    </code>
                    <UButton
                      v-if="effectiveWizardCnameTarget(activeWizardDomain)"
                      size="xs"
                      :color="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'success' : 'primary'"
                      variant="soft"
                      class="shrink-0"
                      :icon="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                      :label="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
                      @click="copyDnsField(`cname-val-${activeWizardDomain.id}`, effectiveWizardCnameTarget(activeWizardDomain))"
                    />
                  </div>
                </div>
              </div>

              <!-- Interactive Provider-Specific Step-by-Step Guide (always visible & switchable) -->
              <SubsiteDomainGuidePanel
                variant="provider-steps"
                :provider="wizardProvider"
                :host="formatSubsiteDnsHost(activeWizardDomain.domain, dnsHostMode)"
                :target="effectiveWizardCnameTarget(activeWizardDomain)"
                @select-provider="selectDnsProvider"
              />

              <!-- Proactive Apex Domain Tip on Step 2 (shown before failure; hidden once troubleshoot card already renders it) -->
              <div
                v-if="isSubsiteApexDomain(activeWizardDomain.domain) && !verifyFailureMessages[activeWizardDomain.id]"
                class="flex flex-col gap-2 rounded-xl border border-default bg-elevated/40 px-3 py-2 text-xs sm:flex-row sm:items-center sm:justify-between"
                data-testid="wizard-step2-apex-tip"
              >
                <div class="flex items-center gap-1.5">
                  <span class="font-medium text-highlighted">
                    {{ t('subsiteAdmin.domains.troubleshoot.apexWarningTitle') }}
                  </span>
                  <HelpTooltip
                    trigger="auto"
                    side="bottom"
                    width-class="w-72"
                    :content="
                      t('subsiteAdmin.domains.apexInputNotice', {
                        suggested: suggestSubsiteSubdomain(activeWizardDomain.domain, 'api'),
                      })
                    "
                    :aria-label="t('subsiteAdmin.domains.troubleshoot.apexWarningTitle')"
                  />
                </div>
                <UButton
                  v-if="suggestSubsiteSubdomain(activeWizardDomain.domain, 'api')"
                  size="xs"
                  color="primary"
                  variant="soft"
                  icon="i-kubai-sparkles"
                  class="w-full shrink-0 justify-center sm:w-auto"
                  :label="t('subsiteAdmin.domains.troubleshoot.switchToSubdomain', { suggested: suggestSubsiteSubdomain(activeWizardDomain.domain, 'api') })"
                  data-testid="step2-switch-subdomain-btn"
                  @click="switchToSuggestedSubdomain(suggestSubsiteSubdomain(activeWizardDomain.domain, 'api'))"
                />
              </div>

              <!-- Live DNS Check Result Banner -->
              <UAlert
                v-if="
                  cnameCheckResults[activeWizardDomain.id] &&
                  (cnameCheckResults[activeWizardDomain.id].target_configured ||
                    Boolean(effectiveWizardCnameTarget(activeWizardDomain)))
                "
                :color="cnameCheckResults[activeWizardDomain.id].matched ? 'success' : 'warning'"
                variant="subtle"
                :icon="cnameCheckResults[activeWizardDomain.id].matched ? 'i-kubai-circle-check' : 'i-kubai-info'"
                :title="cnameCheckResultTitle(cnameCheckResults[activeWizardDomain.id])"
                data-testid="wizard-cname-check-result"
              />

              <!-- Persistent Step-2 Verification Failure Troubleshooter (never just a vanishing toast) -->
              <SubsiteDomainTroubleshootCard
                v-if="verifyFailureMessages[activeWizardDomain.id]"
                mode="dns_verify_failed"
                :domain="activeWizardDomain"
                :cname-target="effectiveWizardCnameTarget(activeWizardDomain)"
                :provider="wizardProvider"
                :host-mode="dnsHostMode"
                :error-message="verifyFailureMessages[activeWizardDomain.id]"
                :cname-check-result="cnameCheckResults[activeWizardDomain.id] || null"
                :cname-check-summary="cnameCheckResults[activeWizardDomain.id] ? cnameCheckResultTitle(cnameCheckResults[activeWizardDomain.id]) : ''"
                :checking-cname="checkingCnameDomainId === activeWizardDomain.id"
                :copied-field-key="copiedFieldKey"
                @select-provider="selectDnsProvider"
                @copy="copyDnsField"
                @check-cname="handleCheckCname(activeWizardDomain)"
                @open-support-ticket="openDomainTroubleshootTicket(activeWizardDomain)"
                @switch-subdomain="switchToSuggestedSubdomain"
              />

              <p v-if="activeWizardDomain.status === 'dns_verified'" class="text-xs text-muted">
                {{ t('subsiteAdmin.domains.awaitingAdminActivate') }}
              </p>

              <!-- Mobile-Friendly Action Bar: Primary CTA prominent on mobile, clean horizontal row on desktop -->
              <div class="flex flex-col-reverse gap-2 pt-1 sm:flex-row sm:items-center sm:justify-between">
                <div class="grid grid-cols-2 gap-2 sm:flex sm:items-center">
                  <UButton
                    size="sm"
                    color="neutral"
                    variant="ghost"
                    class="justify-center"
                    :label="t('subsiteAdmin.domains.backStep')"
                    @click="wizardStep = 1"
                  />
                  <UButton
                    size="sm"
                    color="neutral"
                    variant="outline"
                    class="justify-center"
                    :loading="checkingCnameDomainId === activeWizardDomain.id"
                    :disabled="!effectiveWizardCnameTarget(activeWizardDomain)"
                    :title="!effectiveWizardCnameTarget(activeWizardDomain) ? t('subsiteAdmin.domains.cnameCheckDisabledHint') : undefined"
                    :label="t('subsiteAdmin.domains.checkCname')"
                    data-testid="wizard-check-cname-btn"
                    @click="handleCheckCname(activeWizardDomain)"
                  />
                </div>
                <div class="flex items-center gap-2">
                  <UButton
                    v-if="activeWizardDomain.status === 'pending'"
                    color="primary"
                    size="md"
                    class="w-full justify-center sm:w-auto"
                    :loading="verifyingDomainId === activeWizardDomain.id"
                    :label="t('subsiteAdmin.domains.verifyDns')"
                    data-testid="wizard-verify-dns-btn"
                    @click="handleVerifyDomain(activeWizardDomain)"
                  />
                  <UButton
                    v-else-if="activeWizardDomain.status === 'active'"
                    color="primary"
                    size="md"
                    class="w-full justify-center sm:w-auto"
                    :label="t('subsiteAdmin.domains.nextCheckHttps')"
                    data-testid="wizard-next-https-btn"
                    @click="wizardStep = 3"
                  />
                </div>
              </div>
            </div>

            <!-- Step 3: Active & HTTPS Verification / Guided Error Recovery -->
            <div v-if="wizardStep === 3 && activeWizardDomain" class="space-y-4" data-testid="domain-wizard-step-3">
              <!-- State A: HTTPS Error -> Actionable Self-Service Troubleshooter -->
              <template v-if="activeWizardDomain.cert_status === 'error'">
                <SubsiteDomainTroubleshootCard
                  mode="https_error"
                  :domain="activeWizardDomain"
                  :cname-target="effectiveWizardCnameTarget(activeWizardDomain)"
                  :provider="wizardProvider"
                  :host-mode="dnsHostMode"
                  :error-message="formatSubsiteDomainCertError(activeWizardDomain, t)"
                  :cname-check-result="cnameCheckResults[activeWizardDomain.id] || null"
                  :cname-check-summary="cnameCheckResults[activeWizardDomain.id] ? cnameCheckResultTitle(cnameCheckResults[activeWizardDomain.id]) : ''"
                  :checking-cname="checkingCnameDomainId === activeWizardDomain.id"
                  :copied-field-key="copiedFieldKey"
                  @select-provider="selectDnsProvider"
                  @copy="copyDnsField"
                  @check-cname="handleCheckCname(activeWizardDomain)"
                  @open-support-ticket="openDomainTroubleshootTicket(activeWizardDomain)"
                  @switch-subdomain="switchToSuggestedSubdomain"
                />

                <div class="flex flex-col gap-2 pt-1 sm:flex-row sm:items-center sm:justify-between">
                  <UButton
                    size="md"
                    color="primary"
                    icon="i-kubai-rotate-cw"
                    class="w-full justify-center sm:order-2 sm:w-auto"
                    :loading="checkingHttpsDomainId === activeWizardDomain.id"
                    :label="t('subsiteAdmin.domains.troubleshoot.recheckHttps')"
                    data-testid="wizard-check-https-btn"
                    @click="handleCheckHttps(activeWizardDomain)"
                  />
                  <div class="grid grid-cols-2 gap-2 sm:order-1 sm:flex sm:items-center">
                    <UButton
                      size="sm"
                      color="neutral"
                      variant="outline"
                      icon="i-kubai-arrow-left"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.backStep')"
                      data-testid="wizard-step3-back-btn"
                      @click="wizardStep = 2"
                    />
                    <a
                      v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                      :href="safeDomainHttpsHref(activeWizardDomain.domain)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex h-8 items-center justify-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
                      data-testid="wizard-visit-https-link"
                    >
                      <UIcon name="i-kubai-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.troubleshoot.tryOpenDomain') }}
                    </a>
                  </div>
                </div>
              </template>

              <!-- State B: Pending First-Visit Cert Issuance -> Compact 2-Step Activation Guide -->
              <template v-else-if="activeWizardDomain.cert_status !== 'active'">
                <div
                  class="flex items-center gap-2 text-sm font-medium text-highlighted"
                  data-testid="wizard-step3-status-alert"
                >
                  <UIcon name="i-kubai-globe" class="size-4 shrink-0 text-primary" aria-hidden="true" />
                  <span>{{ t('subsiteAdmin.domains.httpsPendingDesc') }}</span>
                  <HelpTooltip
                    trigger="auto"
                    side="bottom"
                    width-class="w-72"
                    :aria-label="t('subsiteAdmin.domains.httpsPendingDesc')"
                  >
                    <ol class="space-y-1 text-xs leading-relaxed">
                      <li>1. {{ t('subsiteAdmin.domains.httpsGuide.step1') }}</li>
                      <li>2. {{ t('subsiteAdmin.domains.httpsGuide.step2') }}</li>
                    </ol>
                  </HelpTooltip>
                </div>

                <div class="flex flex-col gap-2 pt-1 sm:flex-row sm:items-center sm:justify-between">
                  <div class="grid grid-cols-2 gap-2 sm:order-2 sm:flex sm:items-center">
                    <a
                      v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                      :href="safeDomainHttpsHref(activeWizardDomain.domain)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex h-9 items-center justify-center gap-1.5 rounded-lg border border-default bg-default px-3 text-xs font-medium text-primary hover:bg-elevated"
                      data-testid="wizard-visit-https-link"
                    >
                      <UIcon name="i-kubai-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.visitHttps') }}
                    </a>
                    <UButton
                      size="sm"
                      color="primary"
                      class="h-9 justify-center"
                      :loading="checkingHttpsDomainId === activeWizardDomain.id"
                      :label="t('subsiteAdmin.domains.checkHttps')"
                      data-testid="wizard-check-https-btn"
                      @click="handleCheckHttps(activeWizardDomain)"
                    />
                  </div>
                  <UButton
                    size="sm"
                    color="neutral"
                    variant="ghost"
                    class="w-full justify-center sm:order-1 sm:w-auto"
                    :label="t('subsiteAdmin.domains.backStep')"
                    data-testid="wizard-step3-back-btn"
                    @click="wizardStep = 2"
                  />
                </div>
              </template>

              <!-- State C: HTTPS Live -> Celebratory Confirmation + Next Steps -->
              <template v-else>
                <div
                  class="flex items-center gap-2 text-sm font-medium text-success"
                  data-testid="wizard-step3-status-alert"
                >
                  <UIcon name="i-kubai-shield-check" class="size-4 shrink-0" aria-hidden="true" />
                  <span>{{ t('subsiteAdmin.domains.httpsLiveDesc') }}</span>
                </div>

                <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <a
                    v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                    :href="safeDomainHttpsHref(activeWizardDomain.domain)"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex h-10 flex-1 items-center justify-center gap-1.5 rounded-xl bg-primary px-4 text-xs font-semibold text-inverted transition-opacity hover:opacity-90 sm:flex-initial"
                    data-testid="wizard-visit-https-link"
                  >
                    <UIcon name="i-kubai-external-link" class="size-3.5" />
                    {{ t('subsiteAdmin.domains.visitHttps') }}
                  </a>
                  <UButton
                    v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                    size="md"
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-copy"
                    class="w-full justify-center sm:w-auto"
                    :label="t('subsiteAdmin.domains.copySubsiteLink')"
                    @click="copyValue(safeDomainHttpsHref(activeWizardDomain.domain))"
                  />
                </div>

                <div class="flex flex-wrap items-center gap-2 border-t border-default pt-3 text-xs">
                  <span class="text-muted">{{ t('subsiteAdmin.domains.httpsGuide.liveNextTitle') }}</span>
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="soft"
                    icon="i-kubai-palette"
                    :label="t('subsiteAdmin.domains.httpsGuide.goBrandSetup')"
                    @click="activeTab = 'brand'"
                  />
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="soft"
                    icon="i-kubai-percent"
                    :label="t('subsiteAdmin.domains.httpsGuide.goPricingSetup')"
                    @click="activeTab = 'pricing'"
                  />
                </div>
              </template>
            </div>
          </div>

          <!-- Bound Domains Section -->
          <div class="space-y-3" data-testid="domains-list-section">
            <div class="flex items-center justify-between gap-2 px-0.5">
              <div class="flex items-center gap-2">
                <h3 class="text-sm font-semibold text-highlighted">
                  {{ t('subsiteAdmin.domains.listSectionTitle') }}
                </h3>
                <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
                  {{ domains.length }}
                </UBadge>
              </div>
            </div>

            <!-- Desktop: Clean Table inside surface-card -->
            <div v-if="isDesktopViewport" class="surface-card overflow-hidden">
              <DataTable
                :columns="domainColumns"
                :data="domains"
                :loading="domainsLoading"
                :sticky-actions-column="false"
                row-key="id"
              >
                <template #cell-domain="{ row }">
                  <div class="flex max-w-64 flex-wrap items-center gap-1.5 whitespace-normal break-words">
                    <a
                      v-if="row.status === 'active' && safeDomainHttpsHref(row.domain)"
                      :href="safeDomainHttpsHref(row.domain)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="font-mono text-sm font-semibold text-primary hover:underline wrap-anywhere"
                      :data-testid="`domain-link-${row.id}`"
                    >
                      {{ row.domain }}
                    </a>
                    <code v-else class="font-mono text-sm font-semibold text-highlighted wrap-anywhere">{{ row.domain }}</code>
                    <button
                      type="button"
                      class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.domain')"
                      :data-testid="`copy-domain-${row.id}`"
                      @click.stop="copyValue(row.domain)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                    <UBadge v-if="row.is_primary" color="primary" variant="subtle" size="xs">
                      {{ t('subsiteAdmin.domains.primaryBadge') }}
                    </UBadge>
                    <UBadge
                      v-if="row.domain_type === 'wildcard'"
                      color="info"
                      variant="subtle"
                      size="xs"
                      :data-testid="`domain-wildcard-badge-${row.id}`"
                    >
                      {{ t('subsiteAdmin.domains.wildcard.badge') }}
                    </UBadge>
                    <UBadge
                      v-if="activeWizardDomainId === row.id && domainNeedsOnboardingWizard(row)"
                      color="primary"
                      variant="outline"
                      size="xs"
                      :data-testid="`domain-wizard-active-badge-${row.id}`"
                    >
                      {{ t('subsiteAdmin.domains.wizardActiveBadge') }}
                    </UBadge>
                  </div>
                </template>

                <template #cell-dnsRecord="{ row }">
                  <div
                    v-if="row.domain_type === 'wildcard'"
                    class="flex items-center gap-1.5 text-xs text-muted"
                    :data-testid="`domain-wildcard-dns-${row.id}`"
                  >
                    <UIcon name="i-kubai-sparkles" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
                    <span>{{ t('subsiteAdmin.domains.wildcard.managedNoDns') }}</span>
                  </div>
                  <div
                    v-else
                    :class="[
                      'space-y-2 whitespace-normal break-words text-xs',
                      isDomainDnsExpanded(row.id) ? 'w-full min-w-0 max-w-full sm:min-w-[340px] sm:max-w-[420px]' : 'max-w-48',
                    ]"
                  >
                    <div class="flex items-center gap-1.5">
                      <UButton
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        class="shrink-0"
                        :icon="isDomainDnsExpanded(row.id) ? 'i-kubai-chevron-up' : 'i-kubai-chevron-down'"
                        :label="isDomainDnsExpanded(row.id) ? t('subsiteAdmin.domains.hideDns') : t('subsiteAdmin.domains.viewDns')"
                        :data-testid="`toggle-dns-domain-${row.id}`"
                        @click="toggleDomainDnsDetails(row.id)"
                      />
                      <span
                        v-if="!isDomainDnsExpanded(row.id) && row.status !== 'active'"
                        class="min-w-0 truncate font-mono text-muted"
                        :title="effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnamePending')"
                      >
                        {{ effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnamePending') }}
                      </span>
                    </div>

                    <div
                      v-if="isDomainDnsExpanded(row.id)"
                      class="divide-y divide-default/80 overflow-hidden rounded-xl border border-default bg-elevated/40"
                      :data-testid="`domain-dns-details-${row.id}`"
                    >
                      <!-- CNAME Record Block (TXT-free) -->
                      <div class="space-y-2 p-3">
                        <div class="flex flex-wrap items-center justify-between gap-2">
                          <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
                          <div class="flex items-center gap-1.5">
                            <UBadge color="warning" variant="subtle" size="xs">
                              {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                            </UBadge>
                            <HelpTooltip
                              trigger="auto"
                              side="bottom"
                              :content="t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnameTargetFallback') })"
                              width-class="w-72"
                            />
                          </div>
                        </div>
                        <div class="space-y-1.5">
                          <div class="flex items-center justify-between gap-2 rounded-lg border border-default/70 bg-default px-2.5 py-1.5">
                            <code
                              class="min-w-0 flex-1 select-all truncate font-mono text-[11px] text-highlighted"
                              :title="formatSubsiteDnsHost(row.domain, dnsHostMode)"
                            >
                              {{ formatSubsiteDnsHost(row.domain, dnsHostMode) }}
                            </code>
                            <UButton
                              size="xs"
                              color="neutral"
                              variant="ghost"
                              square
                              class="shrink-0"
                              :icon="copiedFieldKey === `row-cname-host-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                              :class="copiedFieldKey === `row-cname-host-${row.id}` ? 'text-success' : ''"
                              :aria-label="t('common.copy')"
                              @click="copyDnsField(`row-cname-host-${row.id}`, formatSubsiteDnsHost(row.domain, dnsHostMode))"
                            />
                          </div>
                          <div class="flex items-center justify-between gap-2 rounded-lg border border-default/70 bg-default px-2.5 py-1.5">
                            <span class="shrink-0 font-mono text-[11px] text-muted">→</span>
                            <code
                              class="min-w-0 flex-1 select-all truncate font-mono text-[11px] text-highlighted"
                              :title="effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnamePending')"
                            >
                              {{ effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnamePending') }}
                            </code>
                            <UButton
                              v-if="effectiveWizardCnameTarget(row)"
                              size="xs"
                              color="neutral"
                              variant="ghost"
                              square
                              class="shrink-0"
                              :icon="copiedFieldKey === `row-cname-val-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                              :class="copiedFieldKey === `row-cname-val-${row.id}` ? 'text-success' : ''"
                              :aria-label="t('common.copy')"
                              @click="copyDnsField(`row-cname-val-${row.id}`, effectiveWizardCnameTarget(row))"
                            />
                          </div>
                        </div>
                      </div>
                    </div>
                  </div>
                </template>

                <template #cell-status="{ row }">
                  <UBadge :color="subsiteDomainStatusColor(row.status)" variant="subtle" size="sm" :data-testid="`domain-status-${row.id}`">
                    {{ t(`subsiteAdmin.domains.domainStatus.${row.status}`) }}
                  </UBadge>
                </template>

                <template #cell-cert_status="{ row }">
                  <div class="min-w-0 max-w-52 space-y-1 whitespace-normal break-words">
                    <UBadge
                      v-if="row.status === 'active'"
                      :color="subsiteCertStatusColor(row.cert_status)"
                      variant="subtle"
                      size="sm"
                      class="whitespace-normal text-left leading-snug"
                      :data-testid="`domain-cert-status-${row.id}`"
                    >
                      {{ t(`subsiteAdmin.domains.certStatus.${row.cert_status}`) }}
                    </UBadge>
                    <span v-else class="text-xs text-muted">
                      {{ row.status === 'dns_verified' ? t('subsiteAdmin.domains.certStatus.pending_dns') : '—' }}
                    </span>
                    <p
                      v-if="formatSubsiteDomainCertError(row, t)"
                      class="max-w-52 whitespace-normal break-words text-left text-xs leading-relaxed text-error wrap-anywhere"
                      :data-testid="`domain-cert-error-${row.id}`"
                    >
                      {{ formatSubsiteDomainCertError(row, t) }}
                    </p>
                  </div>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex max-w-52 flex-wrap items-center justify-end gap-1 whitespace-normal">
                    <UButton
                      v-if="row.status === 'pending'"
                      size="xs"
                      color="primary"
                      variant="soft"
                      :loading="verifyingDomainId === row.id"
                      :label="t('subsiteAdmin.domains.verifyDns')"
                      :data-testid="`verify-domain-${row.id}`"
                      @click="handleVerifyDomain(row)"
                    />
                    <UButton
                      v-else-if="row.status === 'dns_verified'"
                      size="xs"
                      color="primary"
                      variant="soft"
                      :loading="checkingCnameDomainId === row.id"
                      :disabled="!effectiveWizardCnameTarget(row)"
                      :title="!effectiveWizardCnameTarget(row) ? t('subsiteAdmin.domains.cnameCheckDisabledHint') : undefined"
                      :label="t('subsiteAdmin.domains.checkCname')"
                      :data-testid="`check-cname-domain-${row.id}`"
                      @click="handleCheckCname(row)"
                    />
                    <template v-else-if="row.status === 'active' && row.cert_status !== 'active'">
                      <a
                        v-if="row.cert_status !== 'error' && safeDomainHttpsHref(row.domain)"
                        :href="safeDomainHttpsHref(row.domain)"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="inline-flex h-6 items-center gap-1 rounded-md border border-default px-2 text-xs font-medium text-primary hover:bg-elevated"
                        :data-testid="`visit-domain-${row.id}`"
                      >
                        {{ t('subsiteAdmin.domains.visitHttps') }}
                      </a>
                      <UButton
                        size="xs"
                        color="primary"
                        variant="soft"
                        :loading="checkingHttpsDomainId === row.id"
                        :label="t('subsiteAdmin.domains.checkHttps')"
                        :data-testid="`check-https-domain-${row.id}`"
                        @click="handleCheckHttps(row)"
                      />
                    </template>
                    <UButton
                      v-if="row.status === 'active' && !row.is_primary"
                      size="xs"
                      color="neutral"
                      variant="outline"
                      :loading="settingPrimaryDomainId === row.id"
                      :label="t('subsiteAdmin.domains.wildcard.setPrimary')"
                      :data-testid="`set-primary-domain-${row.id}`"
                      @click="handleSetPrimaryDomain(row)"
                    />
                    <UButton
                      v-if="domainNeedsOnboardingWizard(row)"
                      size="xs"
                      color="neutral"
                      variant="ghost"
                      :label="row.cert_status === 'error' ? t('subsiteAdmin.domains.viewFixSteps') : t('subsiteAdmin.domains.resumeConfig')"
                      :data-testid="`resume-domain-${row.id}`"
                      @click="resumeDomainInWizard(row)"
                    />
                    <AdminRowAction
                      :label="row.status === 'disabled' ? t('subsiteAdmin.domains.disabledDomainDeleteHint') : t('common.delete')"
                      icon="trash"
                      tone="danger"
                      :disabled="row.status === 'disabled'"
                      :data-testid="`delete-domain-${row.id}`"
                      @click="row.status !== 'disabled' && (pendingDeleteDomain = row)"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState icon="i-kubai-globe" :title="t('subsiteAdmin.domains.empty')" />
                </template>
              </DataTable>
            </div>

            <!-- Mobile: Single-Level High-Clarity Domain Cards (No Double-Card Nesting) -->
            <div v-else class="space-y-3" data-testid="mobile-domains-list">
              <template v-if="domainsLoading && domains.length === 0">
                <div v-for="n in 2" :key="n" class="surface-card space-y-3 p-4">
                  <USkeleton class="h-4.5 w-[58%] rounded-md" />
                  <USkeleton class="h-3.5 w-[84%] rounded-md" />
                  <USkeleton class="h-9 w-full rounded-md" />
                </div>
              </template>

              <div v-else-if="domains.length === 0" class="surface-card p-6">
                <EmptyState icon="i-kubai-globe" :title="t('subsiteAdmin.domains.empty')" />
              </div>

              <div
                v-for="row in domains"
                v-else
                :key="row.id"
                class="surface-card space-y-3 p-4"
                :data-testid="`mobile-domain-card-${row.id}`"
              >
                <!-- Row 1: Domain Name + Primary/Active Badges + Isolated Delete Icon -->
                <div class="flex items-start justify-between gap-2">
                  <div class="min-w-0 flex-1 space-y-1.5">
                    <div class="flex items-start gap-1.5">
                      <a
                        v-if="row.status === 'active' && row.cert_status === 'active' && safeDomainHttpsHref(row.domain)"
                        :href="safeDomainHttpsHref(row.domain)"
                        target="_blank"
                        rel="noopener noreferrer"
                        class="block font-mono text-[15px] font-semibold text-primary hover:underline wrap-anywhere"
                        :data-testid="`domain-link-${row.id}`"
                      >
                        {{ row.domain }}
                      </a>
                      <code v-else class="block font-mono text-[15px] font-semibold text-highlighted wrap-anywhere">
                        {{ row.domain }}
                      </code>
                      <button
                        type="button"
                        class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.domain')"
                        :data-testid="`copy-mobile-domain-${row.id}`"
                        @click.stop="copyValue(row.domain)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                    </div>
                    <div class="flex flex-wrap items-center gap-1.5">
                      <UBadge v-if="row.is_primary" color="primary" variant="subtle" size="xs">
                        {{ t('subsiteAdmin.domains.primaryBadge') }}
                      </UBadge>
                      <UBadge
                        v-if="row.domain_type === 'wildcard'"
                        color="info"
                        variant="subtle"
                        size="xs"
                        :data-testid="`domain-wildcard-badge-${row.id}`"
                      >
                        {{ t('subsiteAdmin.domains.wildcard.badge') }}
                      </UBadge>
                      <UBadge
                        v-if="activeWizardDomainId === row.id && domainNeedsOnboardingWizard(row)"
                        color="primary"
                        variant="outline"
                        size="xs"
                        :data-testid="`domain-wizard-active-badge-${row.id}`"
                      >
                        {{ t('subsiteAdmin.domains.wizardActiveBadge') }}
                      </UBadge>
                    </div>
                  </div>

                  <AdminRowAction
                    :label="row.status === 'disabled' ? t('subsiteAdmin.domains.disabledDomainDeleteHint') : t('common.delete')"
                    icon="trash"
                    tone="danger"
                    class="shrink-0"
                    :disabled="row.status === 'disabled'"
                    :data-testid="`delete-domain-${row.id}`"
                    @click="row.status !== 'disabled' && (pendingDeleteDomain = row)"
                  />
                </div>

                <!-- Row 2: Crisp 2-Column Status Grid -->
                <div class="grid grid-cols-2 gap-2 rounded-xl bg-elevated/50 p-2.5">
                  <div class="min-w-0 space-y-1">
                    <span class="block text-[11px] text-muted">{{ t('subsiteAdmin.domains.columns.status') }}</span>
                    <UBadge
                      :color="subsiteDomainStatusColor(row.status)"
                      variant="subtle"
                      size="xs"
                      :data-testid="`domain-status-${row.id}`"
                    >
                      {{ t(`subsiteAdmin.domains.domainStatus.${row.status}`) }}
                    </UBadge>
                  </div>
                  <div class="min-w-0 space-y-1">
                    <span class="block text-[11px] text-muted">{{ t('subsiteAdmin.domains.columns.certStatus') }}</span>
                    <UBadge
                      v-if="row.status === 'active'"
                      :color="subsiteCertStatusColor(row.cert_status)"
                      variant="subtle"
                      size="xs"
                      class="max-w-full whitespace-normal text-left leading-snug"
                      :data-testid="`domain-cert-status-${row.id}`"
                    >
                      {{ t(`subsiteAdmin.domains.certStatus.${row.cert_status}`) }}
                    </UBadge>
                    <span v-else class="block text-xs text-muted">
                      {{ row.status === 'dns_verified' ? t('subsiteAdmin.domains.certStatus.pending_dns') : '—' }}
                    </span>
                  </div>
                </div>

                <!-- Row 3: Error Summary (deduplicated when already open in wizard above) -->
                <div
                  v-if="formatSubsiteDomainCertError(row, t)"
                  class="rounded-xl border border-error/25 bg-error/[0.05] px-3 py-2.5 text-xs"
                  :data-testid="`domain-cert-error-${row.id}`"
                >
                  <div
                    v-if="activeWizardDomainId === row.id && wizardStep === 3"
                    class="flex items-center justify-between gap-2"
                  >
                    <span class="font-medium text-error">{{ t('subsiteAdmin.domains.inWizardAboveHint') }}</span>
                    <UButton
                      size="xs"
                      color="error"
                      variant="soft"
                      icon="i-kubai-arrow-up"
                      :label="t('subsiteAdmin.domains.jumpToWizard')"
                      @click="resumeDomainInWizard(row)"
                    />
                  </div>
                  <p v-else class="leading-relaxed text-error wrap-anywhere">
                    {{ formatSubsiteDomainCertError(row, t) }}
                  </p>
                </div>

                <!-- Row 4: Full-Width Expandable DNS Record Panel (No Overflow) -->
                <div v-if="row.domain_type === 'wildcard'" class="rounded-xl border border-default bg-elevated/35 px-3 py-2 text-xs text-muted">
                  {{ t('subsiteAdmin.domains.wildcard.managedNoDns') }}
                </div>
                <div v-else class="space-y-2">
                  <button
                    type="button"
                    class="flex w-full cursor-pointer items-center justify-between rounded-xl border border-default bg-elevated/35 px-3 py-2 text-xs font-medium text-default transition-colors hover:bg-elevated"
                    :data-testid="`toggle-dns-domain-${row.id}`"
                    @click="toggleDomainDnsDetails(row.id)"
                  >
                    <span class="flex items-center gap-1.5">
                      <UIcon name="i-kubai-network" class="size-3.5 text-primary" aria-hidden="true" />
                      <span>{{ isDomainDnsExpanded(row.id) ? t('subsiteAdmin.domains.hideDns') : t('subsiteAdmin.domains.viewDns') }}</span>
                    </span>
                    <UIcon
                      :name="isDomainDnsExpanded(row.id) ? 'i-kubai-chevron-up' : 'i-kubai-chevron-down'"
                      class="size-4 text-muted"
                      aria-hidden="true"
                    />
                  </button>

                  <div
                    v-if="isDomainDnsExpanded(row.id)"
                    class="space-y-2.5 rounded-xl border border-default bg-elevated/40 p-3 text-xs"
                    :data-testid="`domain-dns-details-${row.id}`"
                  >
                    <div class="flex flex-wrap items-center justify-between gap-1.5">
                      <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
                      <div class="flex items-center gap-1.5">
                        <UBadge color="warning" variant="subtle" size="xs">
                          {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                        </UBadge>
                        <HelpTooltip
                          trigger="auto"
                          side="bottom"
                          :content="t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnameTargetFallback') })"
                          width-class="w-72"
                        />
                      </div>
                    </div>
                    <div class="space-y-1">
                      <span class="block text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.name') }}</span>
                      <div class="flex items-center justify-between gap-2 rounded-lg border border-default/70 bg-default px-2.5 py-2">
                        <code class="min-w-0 flex-1 font-mono text-xs text-highlighted wrap-anywhere">
                          {{ formatSubsiteDnsHost(row.domain, dnsHostMode) }}
                        </code>
                        <UButton
                          size="xs"
                          color="neutral"
                          variant="soft"
                          class="shrink-0"
                          :icon="copiedFieldKey === `row-cname-host-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                          :label="copiedFieldKey === `row-cname-host-${row.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
                          :aria-label="t('common.copy')"
                          @click="copyDnsField(`row-cname-host-${row.id}`, formatSubsiteDnsHost(row.domain, dnsHostMode))"
                        />
                      </div>
                    </div>
                    <div class="space-y-1">
                      <span class="block text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.value') }}</span>
                      <div class="flex items-center justify-between gap-2 rounded-lg border border-default/70 bg-default px-2.5 py-2">
                        <code class="min-w-0 flex-1 font-mono text-xs text-highlighted wrap-anywhere">
                          {{ effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnamePending') }}
                        </code>
                        <UButton
                          v-if="effectiveWizardCnameTarget(row)"
                          size="xs"
                          color="neutral"
                          variant="soft"
                          class="shrink-0"
                          :icon="copiedFieldKey === `row-cname-val-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                          :label="copiedFieldKey === `row-cname-val-${row.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
                          :aria-label="t('common.copy')"
                          @click="copyDnsField(`row-cname-val-${row.id}`, effectiveWizardCnameTarget(row))"
                        />
                      </div>
                    </div>
                  </div>
                </div>

                <!-- Row 5: Touch-Friendly Balanced Action Grid (omitted for admin-disabled domains) -->
                <div
                  v-if="row.status !== 'disabled'"
                  class="grid grid-cols-2 gap-2 border-t border-default pt-3"
                >
                  <template v-if="row.status === 'pending'">
                    <UButton
                      size="sm"
                      color="primary"
                      variant="soft"
                      class="justify-center"
                      :loading="verifyingDomainId === row.id"
                      :label="t('subsiteAdmin.domains.verifyDns')"
                      :data-testid="`verify-domain-${row.id}`"
                      @click="handleVerifyDomain(row)"
                    />
                    <UButton
                      size="sm"
                      color="neutral"
                      variant="outline"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.resumeConfig')"
                      :data-testid="`resume-domain-${row.id}`"
                      @click="resumeDomainInWizard(row)"
                    />
                  </template>
                  <template v-else-if="row.status === 'dns_verified'">
                    <UButton
                      size="sm"
                      color="primary"
                      variant="soft"
                      class="justify-center"
                      :loading="checkingCnameDomainId === row.id"
                      :disabled="!effectiveWizardCnameTarget(row)"
                      :label="t('subsiteAdmin.domains.checkCname')"
                      :data-testid="`check-cname-domain-${row.id}`"
                      @click="handleCheckCname(row)"
                    />
                    <UButton
                      size="sm"
                      color="neutral"
                      variant="outline"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.resumeConfig')"
                      :data-testid="`resume-domain-${row.id}`"
                      @click="resumeDomainInWizard(row)"
                    />
                  </template>
                  <template v-else-if="row.status === 'active' && row.cert_status === 'error'">
                    <UButton
                      size="sm"
                      color="primary"
                      variant="soft"
                      class="justify-center"
                      :loading="checkingHttpsDomainId === row.id"
                      :label="t('subsiteAdmin.domains.checkHttps')"
                      :data-testid="`check-https-domain-${row.id}`"
                      @click="handleCheckHttps(row)"
                    />
                    <UButton
                      size="sm"
                      color="error"
                      variant="outline"
                      icon="i-kubai-wrench"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.viewFixSteps')"
                      :data-testid="`resume-domain-${row.id}`"
                      @click="resumeDomainInWizard(row)"
                    />
                  </template>
                  <template v-else-if="row.status === 'active' && row.cert_status !== 'active'">
                    <a
                      v-if="safeDomainHttpsHref(row.domain)"
                      :href="safeDomainHttpsHref(row.domain)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex h-9 items-center justify-center gap-1 rounded-lg border border-default bg-default px-3 text-xs font-medium text-primary hover:bg-elevated"
                      :data-testid="`visit-domain-${row.id}`"
                    >
                      <UIcon name="i-kubai-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.visitHttps') }}
                    </a>
                    <UButton
                      size="sm"
                      color="primary"
                      variant="soft"
                      class="justify-center"
                      :loading="checkingHttpsDomainId === row.id"
                      :label="t('subsiteAdmin.domains.checkHttps')"
                      :data-testid="`check-https-domain-${row.id}`"
                      @click="handleCheckHttps(row)"
                    />
                  </template>
                  <template v-else-if="row.status === 'active' && row.cert_status === 'active'">
                    <a
                      v-if="safeDomainHttpsHref(row.domain)"
                      :href="safeDomainHttpsHref(row.domain)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="inline-flex h-9 items-center justify-center gap-1 rounded-lg border border-primary/35 bg-primary/8 px-3 text-xs font-medium text-primary hover:bg-primary/15"
                      :data-testid="`visit-domain-${row.id}`"
                    >
                      <UIcon name="i-kubai-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.visitHttps') }}
                    </a>
                    <UButton
                      v-if="safeDomainHttpsHref(row.domain)"
                      size="sm"
                      color="neutral"
                      variant="outline"
                      icon="i-kubai-copy"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.copySubsiteLink')"
                      @click="copyValue(safeDomainHttpsHref(row.domain))"
                    />
                  </template>
                  <UButton
                    v-if="row.status === 'active' && !row.is_primary"
                    size="sm"
                    color="neutral"
                    variant="outline"
                    class="col-span-2 justify-center"
                    :loading="settingPrimaryDomainId === row.id"
                    :label="t('subsiteAdmin.domains.wildcard.setPrimary')"
                    :data-testid="`set-primary-domain-${row.id}`"
                    @click="handleSetPrimaryDomain(row)"
                  />
                </div>
              </div>
            </div>
          </div>

          <!-- Beginner Troubleshooting & FAQ Accordion -->
          <div ref="domainFaqRef" class="scroll-mt-4">
            <SubsiteDomainGuidePanel variant="faq" />
          </div>
        </section>

        <!-- ==================== TAB 3: BRAND & ANNOUNCEMENTS ==================== -->
        <section v-if="mountedTabs.brand" v-show="activeTab === 'brand'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-brand">
          <div class="surface-card space-y-4 p-4 sm:p-5">
            <div>
              <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.brand.title') }}</h2>
              <p class="mt-1 text-sm text-muted">{{ t('subsiteAdmin.brand.description') }}</p>
            </div>

            <form class="space-y-4" @submit.prevent="handleSaveBrand">
              <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
                <UFormField :label="t('subsiteAdmin.brand.siteName')" required>
                  <UInput
                    v-model.trim="brandForm.site_name"
                    class="w-full"
                    maxlength="80"
                    :placeholder="t('subsiteAdmin.brand.siteNamePlaceholder')"
                    data-testid="brand-site-name"
                  />
                </UFormField>

                <UFormField :label="t('subsiteAdmin.brand.siteSubtitle')">
                  <UInput
                    v-model.trim="brandForm.site_subtitle"
                    class="w-full"
                    maxlength="160"
                    :placeholder="t('subsiteAdmin.brand.siteSubtitlePlaceholder')"
                    data-testid="brand-site-subtitle"
                  />
                </UFormField>

                <HintFormField
                  :label="t('subsiteAdmin.brand.contactUrl')"
                  :hint="t('subsiteAdmin.brand.contactUrlHint')"
                  hint-width-class="w-72"
                  class="md:col-span-2"
                >
                  <UInput
                    v-model.trim="brandForm.contact_url"
                    class="w-full"
                    maxlength="512"
                    :placeholder="t('subsiteAdmin.brand.contactUrlPlaceholder')"
                    data-testid="brand-contact-url"
                  />
                  <p v-if="brandContactError" class="mt-1.5 text-xs text-error" data-testid="brand-contact-error">
                    {{ brandContactError }}
                  </p>
                </HintFormField>

                <UFormField :label="t('subsiteAdmin.brand.logoUrl')" class="md:col-span-2">
                  <div class="flex flex-col gap-3 sm:flex-row sm:items-center">
                    <UInput
                      v-model.trim="brandForm.logo_url"
                      class="min-w-0 flex-1"
                      maxlength="500"
                      :placeholder="t('subsiteAdmin.brand.logoUrlPlaceholder')"
                      data-testid="brand-logo-url"
                    />
                    <div
                      v-if="safeBrandLogoPreview"
                      class="flex size-10 shrink-0 items-center justify-center overflow-hidden rounded-lg border border-default bg-elevated p-1"
                    >
                      <img
                        v-if="!brandLogoLoadFailed"
                        :src="safeBrandLogoPreview"
                        :alt="t('subsiteAdmin.brand.logoPreviewAlt')"
                        class="size-full object-contain"
                        @error="brandLogoLoadFailed = true"
                        @load="brandLogoLoadFailed = false"
                      />
                      <UIcon
                        v-else
                        name="i-kubai-image-off"
                        class="size-5 text-warning"
                        :title="t('subsiteAdmin.brand.logoLoadError')"
                        data-testid="brand-logo-load-fallback"
                      />
                    </div>
                  </div>
                  <p v-if="brandLogoError" class="mt-1.5 text-xs text-error" data-testid="brand-logo-error">{{ brandLogoError }}</p>
                  <p v-else-if="brandLogoLoadFailed" class="mt-1.5 text-xs text-warning" data-testid="brand-logo-load-error">
                    {{ t('subsiteAdmin.brand.logoLoadError') }}
                  </p>
                </UFormField>

                <UFormField :label="t('subsiteAdmin.brand.footerText')" class="md:col-span-2">
                  <UInput
                    v-model.trim="brandForm.footer_text"
                    class="w-full"
                    maxlength="240"
                    :placeholder="t('subsiteAdmin.brand.footerTextPlaceholder')"
                    data-testid="brand-footer-text"
                  />
                </UFormField>

                <div class="space-y-2 md:col-span-2">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex flex-wrap items-center gap-2">
                      <label class="text-sm font-medium text-default">
                        {{ t('subsiteAdmin.brand.modelPlazaDescription') }}
                      </label>
                      <UBadge
                        :color="brandPlazaDescIsCustom ? 'primary' : 'neutral'"
                        variant="subtle"
                        size="sm"
                        data-testid="brand-model-plaza-description-badge"
                      >
                        {{
                          brandPlazaDescIsCustom
                            ? t('subsiteAdmin.brand.modelPlazaDescriptionCustomBadge')
                            : t('subsiteAdmin.brand.modelPlazaDescriptionInheritBadge')
                        }}
                      </UBadge>
                      <HelpTooltip
                        trigger="auto"
                        side="bottom"
                        :content="t('subsiteAdmin.brand.modelPlazaDescriptionHint')"
                        width-class="w-72"
                      />
                    </div>
                    <div class="flex items-center gap-1.5">
                      <div class="inline-flex items-center rounded-lg border border-default bg-elevated/60 p-0.5">
                        <UButton
                          type="button"
                          size="xs"
                          :color="brandPlazaDescMode === 'edit' ? 'primary' : 'neutral'"
                          :variant="brandPlazaDescMode === 'edit' ? 'soft' : 'ghost'"
                          icon="i-kubai-pencil"
                          :label="t('subsiteAdmin.brand.modelPlazaDescriptionEdit')"
                          data-testid="brand-model-plaza-desc-edit-btn"
                          @click="brandPlazaDescMode = 'edit'"
                        />
                        <UButton
                          type="button"
                          size="xs"
                          :color="brandPlazaDescMode === 'preview' ? 'primary' : 'neutral'"
                          :variant="brandPlazaDescMode === 'preview' ? 'soft' : 'ghost'"
                          icon="i-kubai-eye"
                          :label="t('subsiteAdmin.brand.modelPlazaDescriptionPreview')"
                          data-testid="brand-model-plaza-desc-preview-btn"
                          @click="brandPlazaDescMode = 'preview'"
                        />
                      </div>
                      <UButton
                        v-if="brandPlazaDescIsCustom"
                        type="button"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        icon="i-kubai-x"
                        :label="t('subsiteAdmin.brand.modelPlazaDescriptionClear')"
                        data-testid="brand-model-plaza-desc-clear-btn"
                        @click="brandForm.model_plaza_description = ''"
                      />
                    </div>
                  </div>

                  <UTextarea
                    v-if="brandPlazaDescMode === 'edit'"
                    v-model="brandForm.model_plaza_description"
                    :rows="6"
                    maxlength="10000"
                    class="w-full font-mono text-sm"
                    :placeholder="t('subsiteAdmin.brand.modelPlazaDescriptionPlaceholder')"
                    data-testid="brand-model-plaza-description"
                  />
                  <div
                    v-else
                    class="min-h-[148px] rounded-xl border border-default bg-elevated/50 px-4 py-3 text-sm"
                    data-testid="brand-model-plaza-description-preview"
                  >
                    <div
                      v-if="brandPlazaDescPreviewHtml"
                      class="subsite-plaza-desc-preview"
                      v-html="brandPlazaDescPreviewHtml"
                    ></div>
                    <p v-else class="py-6 text-center text-xs text-muted">
                      {{ t('subsiteAdmin.brand.modelPlazaDescriptionEmptyPreview') }}
                    </p>
                  </div>

                  <div class="flex justify-end text-xs text-muted">
                    <span class="shrink-0 tabular-nums" :class="brandPlazaDescCharCount > 10000 ? 'text-error' : ''">
                      {{ brandPlazaDescCharCount }} / 10000
                    </span>
                  </div>
                </div>
              </div>

              <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-end">
                <UButton
                  type="submit"
                  color="primary"
                  class="w-full justify-center sm:w-auto"
                  :loading="savingBrand"
                  :disabled="!brandForm.site_name.trim() || Boolean(brandLogoError) || Boolean(brandContactError) || brandPlazaDescCharCount > 10000"
                  :label="t('common.save')"
                  data-testid="brand-save-btn"
                />
              </div>
            </form>
          </div>

          <SubsiteDisplayPreferencesCard
            v-if="mountedTabs.brand"
            ref="displayPreferencesCardRef"
            :read-only="isSubsiteReadOnly"
            @open-channel-status-sort="openChannelStatusSortModal"
          />

          <SubsiteAnnouncementsPanel
            v-if="mountedTabs.brand"
            ref="announcementsPanelRef"
            :read-only="isSubsiteReadOnly"
          />
        </section>

        <!-- ==================== TAB 4: GROUP PRICING ==================== -->
        <section v-if="mountedTabs.pricing" v-show="activeTab === 'pricing'" class="space-y-4" data-testid="subsite-panel-pricing">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-1.5 text-sm font-medium text-highlighted">
              <UIcon name="i-kubai-shield-check" class="size-4 shrink-0 text-primary" aria-hidden="true" />
              <span>{{ t('subsiteAdmin.pricing.guardrailTitle') }}</span>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.pricing.guardrailDescription', {
                  freezeDays: overview.subsite.commission_freeze_days
                })"
                width-class="w-80"
                data-testid="pricing-guardrail-tooltip"
              />
            </div>
            <div class="flex flex-wrap items-center gap-3">
              <div
                class="inline-flex items-center gap-2 rounded-lg border border-default bg-default px-2.5 py-1"
                data-testid="subsite-pricing-rate-change-hints-toggle"
              >
                <span class="text-xs font-medium text-default">{{ t('subsiteAdmin.pricing.rateChangeHints.label') }}</span>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  :content="t('subsiteAdmin.pricing.rateChangeHints.hint')"
                  width-class="w-72"
                />
                <USwitch
                  :model-value="showRateChangeHints"
                  :disabled="isSubsiteReadOnly || savingRateChangeHints"
                  :aria-label="t('subsiteAdmin.pricing.rateChangeHints.label')"
                  data-testid="subsite-pricing-rate-change-hints-switch"
                  @update:model-value="onToggleRateChangeHints"
                />
              </div>
              <UButton
                type="button"
                size="sm"
                color="neutral"
                variant="outline"
                icon="i-kubai-history"
                class="shrink-0 justify-center"
                :label="t('subsiteAdmin.pricing.toggleHistory.button')"
                data-testid="open-subsite-group-toggle-history-btn"
                @click="toggleHistoryModalOpen = true"
              />
            </div>
          </div>

          <div class="surface-card overflow-hidden">
            <div
              v-if="groups.length > 0"
              class="flex flex-col gap-3 border-b border-default px-4 py-3.5"
              data-testid="owner-pricing-filter-bar"
            >
              <div class="flex flex-wrap items-center gap-2" role="group" :aria-label="t('subsiteAdmin.pricing.columns.status')">
                <button
                  type="button"
                  :class="[
                    'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                    ownerPricingStatusFilter === 'all'
                      ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
                      : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                  ]"
                  :aria-pressed="ownerPricingStatusFilter === 'all'"
                  data-testid="owner-pricing-filter-all"
                  @click="ownerPricingStatusFilter = 'all'"
                >
                  <span>{{ t('subsiteAdmin.pricing.filters.all') }}</span>
                  <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-default">
                    {{ ownerPricingCounts.all }}
                  </span>
                </button>

                <button
                  type="button"
                  :class="[
                    'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                    ownerPricingStatusFilter === 'visible'
                      ? 'border-emerald-500/40 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
                      : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                  ]"
                  :aria-pressed="ownerPricingStatusFilter === 'visible'"
                  data-testid="owner-pricing-filter-visible"
                  @click="ownerPricingStatusFilter = 'visible'"
                >
                  <span class="h-1.5 w-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
                  <span>{{ t('subsiteAdmin.pricing.filters.visible') }}</span>
                  <span class="rounded-full bg-emerald-500/15 px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-emerald-700 dark:text-emerald-300">
                    {{ ownerPricingCounts.visible }}
                  </span>
                </button>

                <button
                  type="button"
                  :class="[
                    'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                    ownerPricingStatusFilter === 'hidden'
                      ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
                      : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                  ]"
                  :aria-pressed="ownerPricingStatusFilter === 'hidden'"
                  data-testid="owner-pricing-filter-hidden"
                  @click="ownerPricingStatusFilter = 'hidden'"
                >
                  <span class="h-1.5 w-1.5 rounded-full bg-slate-400 dark:bg-slate-500" aria-hidden="true" />
                  <span>{{ t('subsiteAdmin.pricing.filters.hidden') }}</span>
                  <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-default">
                    {{ ownerPricingCounts.hidden }}
                  </span>
                </button>

                <button
                  type="button"
                  :class="[
                    'inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                    ownerPricingStatusFilter === 'unconfigured'
                      ? 'border-amber-500/50 bg-amber-500/15 text-amber-800 dark:text-amber-300'
                      : ownerPricingCounts.unconfigured > 0
                        ? 'border-amber-500/35 bg-amber-500/5 text-amber-700 hover:bg-amber-500/10 dark:text-amber-300'
                        : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted',
                  ]"
                  :aria-pressed="ownerPricingStatusFilter === 'unconfigured'"
                  data-testid="owner-pricing-filter-unconfigured"
                  @click="ownerPricingStatusFilter = 'unconfigured'"
                >
                  <span class="h-1.5 w-1.5 rounded-full bg-amber-500" aria-hidden="true" />
                  <span>{{ t('subsiteAdmin.pricing.filters.unconfigured') }}</span>
                  <span
                    :class="[
                      'rounded-full px-1.5 py-0.5 text-[11px] font-semibold tabular-nums',
                      ownerPricingCounts.unconfigured > 0
                        ? 'bg-amber-500/15 text-amber-800 dark:text-amber-300'
                        : 'bg-elevated text-default',
                    ]"
                  >
                    {{ ownerPricingCounts.unconfigured }}
                  </span>
                </button>
              </div>

              <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center">
                <UInput
                  v-model="ownerPricingSearch"
                  size="sm"
                  icon="i-kubai-search"
                  class="min-w-0 flex-1 sm:min-w-56"
                  :placeholder="t('subsiteAdmin.pricing.filters.searchPlaceholder')"
                  data-testid="owner-pricing-search"
                >
                  <template v-if="ownerPricingSearch" #trailing>
                    <button
                      type="button"
                      class="inline-flex items-center text-muted hover:text-highlighted cursor-pointer"
                      :aria-label="t('subsiteAdmin.pricing.filters.reset')"
                      @click="ownerPricingSearch = ''"
                    >
                      <UIcon name="i-kubai-x" class="h-3.5 w-3.5" />
                    </button>
                  </template>
                </UInput>

                <div class="grid grid-cols-2 gap-2 sm:contents">
                  <Select
                    v-model="ownerPricingPlatformFilter"
                    :options="ownerPricingPlatformOptions"
                    size="sm"
                    class="w-full sm:w-40"
                    :aria-label="t('subsiteAdmin.pricing.filters.platformAll')"
                    data-testid="owner-pricing-platform-filter"
                  />

                  <Select
                    v-model="ownerPricingSort"
                    :options="ownerPricingSortOptions"
                    size="sm"
                    class="w-full sm:w-44"
                    :aria-label="t('subsiteAdmin.pricing.filters.sortLabel')"
                    data-testid="owner-pricing-sort"
                  />
                </div>

                <UButton
                  type="button"
                  size="sm"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-arrow-up-down"
                  class="w-full justify-center sm:w-auto"
                  :disabled="isSubsiteReadOnly"
                  :label="t('subsiteAdmin.pricing.sortOrder.button')"
                  data-testid="open-subsite-group-sort-btn"
                  @click="openGroupSortModal"
                />

                <UButton
                  type="button"
                  size="sm"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-list-ordered"
                  class="w-full justify-center sm:w-auto"
                  :disabled="isSubsiteReadOnly"
                  :label="t('subsiteAdmin.channelStatusSort.button')"
                  data-testid="open-subsite-channel-status-sort-btn"
                  @click="openChannelStatusSortModal"
                />

                <UButton
                  v-if="hasActiveOwnerPricingFilter"
                  type="button"
                  size="sm"
                  color="neutral"
                  variant="subtle"
                  icon="i-kubai-rotate-ccw"
                  class="w-full justify-center sm:w-auto"
                  :label="t('subsiteAdmin.pricing.filters.reset')"
                  data-testid="owner-pricing-filter-reset"
                  @click="resetOwnerPricingFilters"
                />
              </div>
            </div>

            <SubsiteAutoSyncRuleBar
              :rule="autoSyncRule"
              :unconfigured-count="unconfiguredGroupsCount"
              :disabled="isSubsiteReadOnly || !autoSyncRuleLoaded || autoSyncRuleLoading || autoSyncRuleLoadFailed"
              :saving="savingAutoSyncRule"
              @save="handleSaveAutoSyncRule"
            />

            <div
              v-if="groups.length > 0"
              class="flex flex-col gap-3 border-b border-default bg-elevated/40 px-4 py-3.5"
              data-testid="owner-pricing-quick-setup"
            >
              <div class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
                <div class="flex flex-wrap items-center gap-2.5">
                  <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                    <UIcon name="i-kubai-sparkles" class="h-3.5 w-3.5 text-primary" />
                    {{ t('subsiteAdmin.pricing.quickSetup.title') }}
                    <HelpTooltip
                      trigger="auto"
                      side="bottom"
                      :content="t('subsiteAdmin.pricing.quickSetup.hint')"
                      width-class="w-72"
                    />
                  </span>

                  <div class="grid w-full grid-cols-2 gap-2 sm:contents">
                    <Select
                      v-model="ownerQuickSetup.visibility"
                      :options="ownerQuickVisibilityOptions"
                      size="sm"
                      class="w-full sm:w-40"
                      :aria-label="t('subsiteAdmin.pricing.quickSetup.visibilityLabel')"
                      data-testid="owner-quick-visibility"
                    />

                    <Select
                      v-model="ownerQuickSetup.pricingMode"
                      :options="ownerQuickPricingOptions"
                      size="sm"
                      class="w-full sm:w-48"
                      :aria-label="t('subsiteAdmin.pricing.quickSetup.pricingStrategyLabel')"
                      data-testid="owner-quick-pricing-mode"
                    />
                  </div>

                  <UInput
                    v-if="ownerQuickSetup.pricingMode === 'percent'"
                    v-model="ownerQuickSetup.percentInput"
                    type="text"
                    inputmode="decimal"
                    size="sm"
                    class="w-full sm:w-28"
                    :placeholder="t('subsiteAdmin.pricing.quickSetup.percentPlaceholder')"
                    data-testid="owner-quick-pricing-value"
                  >
                    <template #trailing>
                      <span class="text-xs text-muted">%</span>
                    </template>
                  </UInput>

                  <UInput
                    v-else-if="ownerQuickSetup.pricingMode === 'fixed_delta'"
                    v-model="ownerQuickSetup.deltaInput"
                    type="text"
                    inputmode="decimal"
                    size="sm"
                    class="w-full sm:w-28"
                    :placeholder="t('subsiteAdmin.pricing.quickSetup.deltaPlaceholder')"
                    data-testid="owner-quick-pricing-value"
                  >
                    <template #trailing>
                      <span class="text-xs text-muted">+x</span>
                    </template>
                  </UInput>
                </div>

                <UButton
                  color="primary"
                  size="sm"
                  icon="i-kubai-wand-sparkles"
                  class="w-full sm:w-auto shrink-0"
                  :loading="batchSavingGroups"
                  :disabled="savingGroup || batchSavingGroups || togglingGroupId !== null || ownerQuickTargetGroups.length === 0"
                  :label="
                    pricingGroupSelection.selectedCount.value > 0 || hasActiveOwnerPricingFilter
                      ? t('subsiteAdmin.pricing.quickSetup.applyFilteredButton', { count: ownerQuickTargetGroups.length })
                      : t('subsiteAdmin.pricing.quickSetup.applyButton', { count: groups.length })
                  "
                  data-testid="owner-quick-apply-groups-btn"
                  @click="handleQuickApplyGroups"
                />
              </div>

              <div
                v-if="hasActiveOwnerPricingFilter"
                class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted"
              >
                <span
                  class="font-medium text-primary"
                  data-testid="owner-pricing-filtered-scope-hint"
                >
                  {{ t('subsiteAdmin.pricing.filters.filteredScopeHint', { filtered: filteredGroups.length, total: groups.length }) }}
                </span>
              </div>
            </div>

            <div v-if="!isSubsiteReadOnly && pricingGroupSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
              <SubsiteBatchBar
                :count="pricingGroupSelection.selectedCount.value"
                @clear="pricingGroupSelection.clear"
              />
            </div>

            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="groupColumns"
                :data="filteredGroups"
                :loading="groupsLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="pricingGroupSelection.selectedIds.value"
                row-key="group_id"
                @update:selected-keys="(keys) => pricingGroupSelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-group="{ row }">
                  <div class="space-y-1 whitespace-normal break-words">
                    <div class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                      <span class="font-medium text-highlighted wrap-anywhere">{{ row.group_name }}</span>
                      <button
                        type="button"
                        class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.name')"
                        :data-testid="`copy-pricing-group-name-${row.group_id}`"
                        @click.stop="copyValue(row.group_name)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                      <button
                        type="button"
                        class="rounded bg-elevated px-1.5 py-0.5 font-mono text-xs tabular-nums text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.id')"
                        :data-testid="`copy-pricing-group-id-${row.group_id}`"
                        @click.stop="copyValue(String(row.group_id))"
                      >
                        #{{ row.group_id }}
                      </button>
                    </div>
                    <div class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                      <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
                      <UBadge
                        v-if="row.group_allow_image_generation && (row.effective_allow_image_generation === false || row.allow_image_generation === false)"
                        color="error"
                        variant="subtle"
                        size="xs"
                        :data-testid="`pricing-group-image-disabled-badge-${row.group_id}`"
                      >
                        {{ t('subsiteAdmin.pricing.imageConfig.tableDisabledBadge') }}
                      </UBadge>
                      <UBadge
                        v-else-if="row.group_allow_image_generation && row.image_rate_multiplier != null"
                        color="primary"
                        variant="subtle"
                        size="xs"
                        :data-testid="`pricing-group-image-rate-badge-${row.group_id}`"
                      >
                        {{ t('subsiteAdmin.pricing.imageConfig.tableCustomRateBadge', { rate: row.image_rate_multiplier }) }}
                      </UBadge>
                      <UBadge
                        v-if="(row.disabled_models?.length ?? 0) > 0"
                        color="warning"
                        variant="subtle"
                        size="xs"
                        :data-testid="`pricing-group-disabled-models-badge-${row.group_id}`"
                      >
                        {{ t('subsiteAdmin.pricing.disabledModels.tableBadge', { count: row.disabled_models?.length ?? 0 }) }}
                      </UBadge>
                    </div>
                  </div>
                </template>

                <template #cell-display_name="{ row }">
                  <div class="min-w-0 max-w-xs whitespace-normal break-words">
                    <div
                      v-if="inlineRenameGroupId === row.group_id"
                      class="flex items-center gap-1.5"
                      :data-testid="`inline-group-name-editor-${row.group_id}`"
                    >
                      <UInput
                        v-model="inlineRenameValue"
                        size="sm"
                        maxlength="100"
                        class="min-w-0 flex-1"
                        :placeholder="t('subsiteAdmin.pricing.displayNamePlaceholder')"
                        :disabled="savingInlineRename"
                        :data-testid="`inline-group-name-input-${row.group_id}`"
                        @keydown.enter="handleInlineGroupNameEnter($event, row)"
                        @keydown.esc.prevent="cancelInlineGroupRename"
                      />
                      <UButton
                        type="button"
                        size="xs"
                        color="primary"
                        icon="i-kubai-check"
                        :loading="savingInlineRename"
                        :disabled="savingInlineRename || !inlineRenameValue.trim()"
                        :aria-label="t('common.save')"
                        :data-testid="`inline-group-name-save-${row.group_id}`"
                        @click="handleSaveInlineGroupName(row)"
                      />
                      <UButton
                        type="button"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        icon="i-kubai-x"
                        :disabled="savingInlineRename"
                        :aria-label="t('common.cancel')"
                        :data-testid="`inline-group-name-cancel-${row.group_id}`"
                        @click="cancelInlineGroupRename"
                      />
                    </div>
                    <div v-else class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                      <span
                        class="font-medium text-default wrap-anywhere"
                        :data-testid="`group-display-name-${row.group_id}`"
                      >
                        {{ row.display_name || row.group_name }}
                      </span>
                      <UBadge
                        v-if="isCustomGroupDisplayName(row)"
                        color="primary"
                        variant="subtle"
                        size="xs"
                        :data-testid="`custom-group-name-badge-${row.group_id}`"
                      >
                        {{ t('subsiteAdmin.pricing.customizedBadge') }}
                      </UBadge>
                      <UButton
                        type="button"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        icon="i-kubai-pencil"
                        :label="t('subsiteAdmin.pricing.renameAction')"
                        :disabled="batchSavingGroups || savingGroup || savingInlineRename || savingInlineDesc || togglingGroupId !== null"
                        :data-testid="`rename-group-${row.group_id}`"
                        @click="startInlineGroupRename(row)"
                      />
                    </div>
                    <div
                      v-if="inlineDescGroupId === row.group_id"
                      class="mt-2 space-y-1.5 rounded-lg border border-default bg-muted/25 p-2"
                      :data-testid="`inline-group-desc-editor-${row.group_id}`"
                    >
                      <UTextarea
                        v-model="inlineDescValue"
                        :rows="2"
                        maxlength="500"
                        class="w-full"
                        :placeholder="t('subsiteAdmin.pricing.descriptionPlaceholder')"
                        :disabled="savingInlineDesc || inlineDescHide"
                        :data-testid="`inline-group-desc-input-${row.group_id}`"
                        @keydown.esc.prevent="cancelInlineGroupDescription"
                      />
                      <div class="flex flex-wrap items-center justify-between gap-2">
                        <USwitch
                          v-model="inlineDescHide"
                          size="xs"
                          :disabled="savingInlineDesc"
                          :label="t('subsiteAdmin.pricing.hideDescriptionLabel')"
                          :data-testid="`inline-group-desc-hide-${row.group_id}`"
                        />
                        <div class="flex items-center gap-1">
                          <span class="text-[11px] tabular-nums text-dimmed">
                            {{ t('subsiteAdmin.pricing.descriptionCharCount', { count: inlineDescCharCount }) }}
                          </span>
                          <UButton
                            v-if="inlineDescValue.trim() || inlineDescHide"
                            type="button"
                            size="xs"
                            color="neutral"
                            variant="ghost"
                            :label="t('subsiteAdmin.pricing.resetDescription')"
                            :disabled="savingInlineDesc"
                            :data-testid="`inline-group-desc-reset-${row.group_id}`"
                            @click="handleResetInlineGroupDescription"
                          />
                          <UButton
                            type="button"
                            size="xs"
                            color="primary"
                            icon="i-kubai-check"
                            :loading="savingInlineDesc"
                            :disabled="savingInlineDesc"
                            :aria-label="t('common.save')"
                            :data-testid="`inline-group-desc-save-${row.group_id}`"
                            @click="handleSaveInlineGroupDescription(row)"
                          />
                          <UButton
                            type="button"
                            size="xs"
                            color="neutral"
                            variant="ghost"
                            icon="i-kubai-x"
                            :disabled="savingInlineDesc"
                            :aria-label="t('common.cancel')"
                            :data-testid="`inline-group-desc-cancel-${row.group_id}`"
                            @click="cancelInlineGroupDescription"
                          />
                        </div>
                      </div>
                    </div>
                    <div v-else class="mt-1 space-y-0.5">
                      <div class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                        <UBadge
                          v-if="getGroupDescriptionState(row) === 'hidden'"
                          color="warning"
                          variant="subtle"
                          size="xs"
                          :data-testid="`group-desc-hidden-badge-${row.group_id}`"
                        >
                          {{ t('subsiteAdmin.pricing.descriptionHiddenBadge') }}
                        </UBadge>
                        <UBadge
                          v-else-if="getGroupDescriptionState(row) === 'custom'"
                          color="primary"
                          variant="subtle"
                          size="xs"
                          :data-testid="`group-desc-custom-badge-${row.group_id}`"
                        >
                          {{ t('subsiteAdmin.pricing.descriptionCustomBadge') }}
                        </UBadge>
                        <UBadge
                          v-else-if="getGroupDescriptionState(row) === 'inherited'"
                          color="neutral"
                          variant="subtle"
                          size="xs"
                          :data-testid="`group-desc-inherit-badge-${row.group_id}`"
                        >
                          {{ t('subsiteAdmin.pricing.descriptionInheritBadge') }}
                        </UBadge>
                        <UButton
                          type="button"
                          size="xs"
                          color="neutral"
                          variant="ghost"
                          icon="i-kubai-notebook-pen"
                          :label="t('subsiteAdmin.pricing.editDescriptionAction')"
                          :disabled="batchSavingGroups || savingGroup || savingInlineRename || savingInlineDesc || togglingGroupId !== null"
                          :data-testid="`edit-group-desc-${row.group_id}`"
                          @click="startInlineGroupDescription(row)"
                        />
                      </div>
                      <p
                        v-if="row.hide_description"
                        class="text-xs italic text-dimmed wrap-anywhere"
                        :data-testid="`group-desc-preview-${row.group_id}`"
                      >
                        {{ t('subsiteAdmin.pricing.descriptionHiddenHint') }}
                      </p>
                      <p
                        v-else-if="getEffectiveGroupDescription(row)"
                        class="line-clamp-2 text-xs text-muted wrap-anywhere"
                        :title="getEffectiveGroupDescription(row)"
                        :data-testid="`group-desc-preview-${row.group_id}`"
                      >
                        {{ getEffectiveGroupDescription(row) }}
                      </p>
                      <div v-if="row.ccs_preferred_model" class="mt-1">
                        <UBadge
                          color="primary"
                          variant="subtle"
                          size="xs"
                          class="max-w-full font-mono"
                          :data-testid="`group-ccs-preferred-model-badge-${row.group_id}`"
                        >
                          {{ t('subsiteAdmin.pricing.ccsPreferredModelBadge', { model: row.ccs_preferred_model }) }}
                        </UBadge>
                      </div>
                    </div>
                  </div>
                </template>

                <template #cell-floor_rate="{ row }">
                  <div class="flex flex-col items-end gap-0.5 text-right tabular-nums">
                    <div class="flex items-center justify-end gap-1.5">
                      <span
                        v-if="hasOwnerWholesaleDiscount(row)"
                        class="text-xs text-muted line-through"
                        :data-testid="`group-base-floor-${row.group_id}`"
                      >
                        {{ formatSubsiteRate(row.base_floor_rate_multiplier!) }}
                      </span>
                      <span
                        :class="hasOwnerWholesaleDiscount(row) ? 'font-semibold text-success' : 'text-muted'"
                        :data-testid="`group-effective-floor-${row.group_id}`"
                      >
                        {{ formatSubsiteRate(row.floor_rate_multiplier) }}
                      </span>
                    </div>
                    <UBadge
                      v-if="hasOwnerWholesaleDiscount(row)"
                      color="success"
                      variant="subtle"
                      size="xs"
                      class="whitespace-nowrap"
                      :data-testid="`group-owner-discount-badge-${row.group_id}`"
                    >
                      {{ t('subsiteAdmin.pricing.ownerDiscountBadge') }}
                    </UBadge>
                  </div>
                </template>

                <template #cell-rate_multiplier="{ row }">
                  <span class="font-semibold tabular-nums text-highlighted">
                    {{ formatSubsiteRate(row.rate_multiplier) }}
                  </span>
                </template>

                <template #cell-spread="{ row }">
                  <div v-if="row.rate_multiplier < row.floor_rate_multiplier - 1e-9" class="text-right">
                    <span class="amount amount-reversal text-xs font-semibold">
                      -{{ (row.floor_rate_multiplier - row.rate_multiplier).toFixed(4) }}x
                    </span>
                    <p class="whitespace-normal text-[11px] text-warning" :data-testid="`group-below-floor-${row.group_id}`">
                      {{ t('subsiteAdmin.pricing.belowFloorWarning', { delta: (row.floor_rate_multiplier - row.rate_multiplier).toFixed(4) }) }}
                    </p>
                  </div>
                  <span v-else class="amount amount-positive">
                    +{{ (row.rate_multiplier - row.floor_rate_multiplier).toFixed(4) }}x
                  </span>
                </template>

                <template #cell-status="{ row }">
                  <UBadge
                    v-if="row.enabled"
                    color="success"
                    variant="subtle"
                    size="sm"
                    class="whitespace-nowrap"
                    :data-testid="`group-status-badge-${row.group_id}`"
                  >
                    {{ t('subsiteAdmin.pricing.visible') }}
                  </UBadge>
                  <UBadge
                    v-else-if="!isGroupConfigured(row)"
                    color="warning"
                    variant="subtle"
                    size="sm"
                    class="whitespace-nowrap"
                    :data-testid="`group-unconfigured-badge-${row.group_id}`"
                  >
                    {{ t('subsiteAdmin.pricing.unconfiguredBadge') }}
                  </UBadge>
                  <UBadge
                    v-else
                    color="neutral"
                    variant="subtle"
                    size="sm"
                    class="whitespace-nowrap"
                    :data-testid="`group-status-badge-${row.group_id}`"
                  >
                    {{ t('subsiteAdmin.pricing.hidden') }}
                  </UBadge>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-1 whitespace-nowrap">
                    <UButton
                      type="button"
                      size="xs"
                      :color="row.enabled ? 'neutral' : groupNeedsPricingConfirmation(row) ? 'warning' : 'success'"
                      :variant="row.enabled ? 'ghost' : 'soft'"
                      :icon="row.enabled ? 'i-kubai-eye-off' : groupNeedsPricingConfirmation(row) ? 'i-kubai-tag' : 'i-kubai-eye'"
                      :loading="togglingGroupId === row.group_id"
                      :disabled="batchSavingGroups || savingGroup || savingInlineRename || savingInlineDesc || (togglingGroupId !== null && togglingGroupId !== row.group_id)"
                      :label="
                        row.enabled
                          ? t('subsiteAdmin.pricing.quickToggle.hide')
                          : groupNeedsPricingConfirmation(row)
                            ? t('subsiteAdmin.pricing.quickToggle.configureAndShow')
                            : t('subsiteAdmin.pricing.quickToggle.show')
                      "
                      :data-testid="`toggle-group-visibility-${row.group_id}`"
                      @click="handleQuickToggleGroupVisibility(row)"
                    />
                    <AdminRowAction
                      :label="t('common.edit')"
                      icon="edit"
                      tone="primary"
                      :disabled="batchSavingGroups || togglingGroupId !== null"
                      :data-testid="`edit-group-${row.group_id}`"
                      @click="openGroupEditModal(row)"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState
                    v-if="hasActiveOwnerPricingFilter && groups.length > 0"
                    icon="i-kubai-list-x"
                    :title="t('subsiteAdmin.pricing.filters.emptyFiltered')"
                  >
                    <template #action>
                      <UButton
                        size="sm"
                        color="primary"
                        variant="soft"
                        icon="i-kubai-rotate-ccw"
                        :label="t('subsiteAdmin.pricing.filters.reset')"
                        data-testid="owner-pricing-empty-reset"
                        @click="resetOwnerPricingFilters"
                      />
                    </template>
                  </EmptyState>
                  <EmptyState v-else icon="i-kubai-layers" :title="t('subsiteAdmin.pricing.empty')" />
                </template>
              </DataTable>
            </div>
          </div>
        </section>

        <!-- ==================== TAB 4B: SELF-OPERATED ACCOUNTS & GROUPS ==================== -->
        <section v-if="mountedTabs.selfOperated" v-show="activeTab === 'selfOperated'">
          <SubsiteSelfOperatedPanel
            ref="selfOperatedPanelRef"
            :read-only="isSubsiteReadOnly"
            @updated="handleSelfOperatedUpdated"
          />
        </section>

        <!-- ==================== TAB 4C: CUSTOM INVITE REBATE ==================== -->
        <section v-if="mountedTabs.affiliate" v-show="activeTab === 'affiliate'">
          <SubsiteAffiliatePanel
            ref="affiliatePanelRef"
            :read-only="isSubsiteReadOnly"
            @updated="void loadOverview()"
          />
        </section>

        <!-- ==================== TAB 5: DOWNSTREAM USERS ==================== -->
        <section v-if="mountedTabs.users" v-show="activeTab === 'users'" class="space-y-4" data-testid="subsite-panel-users">
          <div class="surface-card overflow-hidden">
            <div class="flex flex-col gap-2.5 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
              <SearchInput
                v-model="usersQuery.search"
                class="min-w-0 flex-1 sm:min-w-52"
                :placeholder="t('subsiteAdmin.users.searchPlaceholder')"
                @search="handleUsersSearch"
              />
              <div class="grid grid-cols-2 gap-2 sm:contents">
                <div class="min-w-0 sm:w-36">
                  <Select
                    v-model="usersQuery.status"
                    size="sm"
                    :options="userStatusFilterOptions"
                    :searchable="false"
                    data-testid="users-status-filter"
                    @update:model-value="handleUsersStatusFilterChange"
                  />
                </div>
                <div class="min-w-0 sm:w-40">
                  <Select
                    v-model="usersQuery.balance_disabled"
                    size="sm"
                    :options="userBalanceFilterOptions"
                    :searchable="false"
                    data-testid="users-balance-filter"
                    @update:model-value="handleUsersSearch"
                  />
                </div>
                <label
                  class="col-span-1 inline-flex min-h-9 cursor-pointer select-none items-center justify-between gap-2 rounded-lg border px-2.5 text-xs font-medium transition-colors sm:shrink-0 sm:px-3"
                  :class="
                    usersQuery.hide_disabled
                      ? 'border-primary/40 bg-primary/10 text-primary'
                      : 'border-default bg-default text-default hover:bg-elevated/60'
                  "
                  :title="t('subsiteAdmin.users.hideDisabled')"
                  data-testid="users-hide-disabled-toggle"
                >
                  <span class="truncate">{{ t('subsiteAdmin.users.hideDisabled') }}</span>
                  <USwitch
                    :model-value="usersQuery.hide_disabled"
                    size="sm"
                    :aria-label="t('subsiteAdmin.users.hideDisabled')"
                    @update:model-value="handleUsersHideDisabledChange"
                  />
                </label>
                <label
                  class="col-span-1 inline-flex min-h-9 cursor-pointer select-none items-center justify-between gap-2 rounded-lg border px-2.5 text-xs font-medium transition-colors sm:shrink-0 sm:px-3"
                  :class="
                    usersQuery.hide_unrecharged
                      ? 'border-primary/40 bg-primary/10 text-primary'
                      : 'border-default bg-default text-default hover:bg-elevated/60'
                  "
                  :title="t('subsiteAdmin.users.hideUnrecharged')"
                  data-testid="users-hide-unrecharged-toggle"
                >
                  <span class="truncate">{{ t('subsiteAdmin.users.hideUnrecharged') }}</span>
                  <USwitch
                    :model-value="usersQuery.hide_unrecharged"
                    size="sm"
                    :aria-label="t('subsiteAdmin.users.hideUnrecharged')"
                    @update:model-value="handleUsersHideUnrechargedChange"
                  />
                </label>
                <UButton
                  color="neutral"
                  variant="outline"
                  class="col-span-2 min-h-9 shrink-0 justify-center sm:col-span-1"
                  :label="t('common.search')"
                  @click="handleUsersSearch"
                />
                <UButton
                  v-if="!isSubsiteReadOnly"
                  color="primary"
                  icon="i-kubai-user-plus"
                  class="col-span-2 min-h-9 shrink-0 justify-center sm:col-span-1"
                  :label="t('subsiteAdmin.users.createButton')"
                  data-testid="open-create-user-btn"
                  v-on="subsiteCreateUserModal.prefetchHandlers"
                  @click="openCreateUserModal"
                />
              </div>
            </div>

            <div v-if="!isSubsiteReadOnly && userSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
              <SubsiteBatchBar
                :count="userSelection.selectedCount.value"
                @clear="userSelection.clear"
              >
                <UButton
                  size="xs"
                  color="success"
                  variant="subtle"
                  icon="i-kubai-circle-check"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.enable')"
                  data-testid="users-batch-enable"
                  @click="requestUsersBatchEnable"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="subtle"
                  icon="i-kubai-circle-pause"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.disableUsers')"
                  data-testid="users-batch-disable"
                  @click="openUsersBatchDisableDialog"
                />
                <UButton
                  size="xs"
                  color="warning"
                  variant="subtle"
                  icon="i-kubai-snowflake"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.disableBalance')"
                  data-testid="users-batch-disable-balance"
                  @click="openUsersBatchBalanceDialog(true)"
                />
                <UButton
                  size="xs"
                  color="info"
                  variant="subtle"
                  icon="i-kubai-lock-open"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.enableBalance')"
                  data-testid="users-batch-enable-balance"
                  @click="openUsersBatchBalanceDialog(false)"
                />
                <UButton
                  size="xs"
                  color="primary"
                  variant="subtle"
                  icon="i-kubai-layers"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.setAllowedGroups')"
                  data-testid="users-batch-groups"
                  @click="openUsersBatchGroupsDialog"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="outline"
                  icon="i-kubai-trash"
                  :loading="batchRunningUsers"
                  :disabled="selectedDeletableUsers.length === 0"
                  :title="
                    selectedDeletableUsers.length === 0
                      ? t('subsiteAdmin.users.softDelete.batchNoneEligibleHint')
                      : undefined
                  "
                  :label="t('subsiteAdmin.users.softDelete.batchButton', { count: selectedDeletableUsers.length })"
                  data-testid="users-batch-soft-delete"
                  @click="openUsersBatchSoftDeleteDialog"
                />
              </SubsiteBatchBar>
            </div>

            <!-- Mobile-First User Cards (390px touch-friendly labeled controls) -->
            <div class="space-y-3 bg-elevated/35 p-3 md:hidden" data-testid="mobile-user-cards">
              <div
                class="flex items-center gap-2 rounded-xl border border-default bg-default px-2.5 py-2"
                data-testid="mobile-users-sort-bar"
              >
                <span class="shrink-0 text-xs font-medium text-muted">{{ t('common.sortBy') }}</span>
                <div class="min-w-0 flex-1">
                  <Select
                    :model-value="usersQuery.sort_by"
                    size="sm"
                    :options="userSortOptions"
                    :searchable="false"
                    data-testid="mobile-users-sort-select"
                    @update:model-value="(val) => handleMobileUsersSortChange(val)"
                  />
                </div>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  square
                  class="shrink-0 justify-center"
                  :icon="usersQuery.sort_order === 'desc' ? 'i-kubai-arrow-down' : 'i-kubai-arrow-up'"
                  :title="usersQuery.sort_order === 'asc' ? t('common.sortAscending') : t('common.sortDescending')"
                  :aria-label="usersQuery.sort_order === 'asc' ? t('common.sortAscending') : t('common.sortDescending')"
                  data-testid="mobile-users-sort-order-btn"
                  @click="() => toggleUsersSortOrder()"
                />
              </div>
              <div v-if="usersLoading" class="space-y-3">
                <USkeleton v-for="n in 3" :key="n" class="h-40 w-full rounded-2xl" />
              </div>
              <EmptyState v-else-if="users.length === 0" icon="i-kubai-users" :title="t('subsiteAdmin.users.empty')" />
              <div
                v-for="row in users"
                v-else
                :key="row.id"
                class="space-y-3 rounded-2xl border border-default bg-default p-3.5 shadow-xs"
                :data-testid="`mobile-user-card-${row.id}`"
              >
                <div class="flex items-start justify-between gap-2">
                  <div class="flex min-w-0 flex-1 items-start gap-2.5">
                    <UCheckbox
                      v-if="!isSubsiteReadOnly"
                      :model-value="userSelection.selectedIds.value.includes(row.id)"
                      class="mt-0.5 shrink-0"
                      :aria-label="row.email"
                      @update:model-value="(checked: boolean | 'indeterminate') => toggleMobileUserSelected(row.id, checked === true)"
                    />
                    <div class="min-w-0 flex-1">
                      <div class="flex items-center gap-1 text-sm font-semibold text-highlighted">
                        <button
                          type="button"
                          class="min-w-0 cursor-pointer truncate rounded text-left transition-colors hover:text-primary hover:underline active:opacity-80"
                          :title="t('subsiteAdmin.users.viewUsageTip')"
                          :data-testid="`mobile-subsite-user-email-usage-link-${row.id}`"
                          @click="handleUserJumpToUsage(row)"
                        >
                          {{ row.email }}
                        </button>
                        <button
                          type="button"
                          class="inline-flex shrink-0 items-center rounded p-1 text-muted hover:text-primary"
                          :title="t('subsiteAdmin.copy.email')"
                          @click.stop="copyValue(row.email)"
                        >
                          <Icon name="copy" size="xs" />
                        </button>
                      </div>
                      <div class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
                        <button
                          type="button"
                          class="min-h-7 max-w-full cursor-pointer truncate rounded px-0.5 text-left transition-colors hover:text-primary hover:underline active:opacity-80"
                          :title="t('subsiteAdmin.users.viewUsageTip')"
                          :data-testid="`mobile-subsite-user-usage-link-${row.id}`"
                          @click="handleUserJumpToUsage(row)"
                        >
                          {{ row.username || '—' }}
                        </button>
                        <button
                          type="button"
                          class="rounded bg-elevated px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-muted hover:text-primary"
                          @click.stop="copyValue(String(row.id))"
                        >
                          #{{ row.id }}
                        </button>
                      </div>
                      <p
                        class="mt-1 max-w-full whitespace-normal break-words text-xs text-muted"
                        :data-testid="`mobile-subsite-user-note-${row.id}`"
                      >
                        <span class="text-[11px]">{{ t('subsiteAdmin.users.columns.note') }}: </span>{{ row.note?.trim() || '-' }}
                      </p>
                    </div>
                  </div>
                  <div class="flex shrink-0 flex-col items-end gap-1">
                    <UBadge :color="row.status === 'active' ? 'success' : 'error'" variant="subtle" size="xs">
                      {{ row.status === 'active' ? t('subsiteAdmin.users.statusActive') : t('subsiteAdmin.users.statusDisabled') }}
                    </UBadge>
                    <UBadge v-if="row.balance_disabled" color="warning" variant="subtle" size="xs">
                      {{ t('subsiteAdmin.users.balanceDisabledBadge') }}
                    </UBadge>
                  </div>
                </div>

                <div class="grid grid-cols-2 gap-2.5 rounded-xl bg-elevated/55 p-2.5 text-xs">
                  <div class="min-w-0">
                    <p class="truncate text-[11px] text-muted">{{ t('subsiteAdmin.users.columns.balance') }}</p>
                    <button
                      type="button"
                      :class="[
                        'mt-0.5 block min-h-8 w-full cursor-pointer whitespace-normal break-words rounded text-left font-mono text-sm font-semibold tabular-nums transition-colors hover:text-primary hover:underline active:opacity-80',
                        row.balance > 0 ? 'text-success' : 'text-highlighted',
                      ]"
                      :title="t('subsiteAdmin.users.viewOrdersTip')"
                      :data-testid="`mobile-subsite-user-orders-link-${row.id}`"
                      @click="handleUserJumpToOrders(row)"
                    >
                      {{ formatSubsiteUsd(row.balance, 2) }}
                    </button>
                    <p v-if="(row.bonus_balance ?? 0) > 0" class="mt-0.5 whitespace-normal break-words text-[10px] tabular-nums text-warning">
                      {{ t('subsiteAdmin.users.mobileCardBonus') }} {{ formatSubsiteUsd(row.bonus_balance ?? 0, 2) }}
                    </p>
                  </div>
                  <div class="min-w-0">
                    <p class="truncate text-[11px] text-muted">{{ t('subsiteAdmin.users.mobileCardSpent') }}</p>
                    <p class="mt-0.5 whitespace-normal break-words font-mono text-sm font-semibold tabular-nums text-highlighted">
                      {{ formatSubsiteUsd(row.total_spent, 2) }}
                    </p>
                  </div>
                  <div class="min-w-0 border-t border-default/60 pt-2">
                    <SubsiteUserFundingBreakdownCell :user="row" variant="mobile" />
                  </div>
                  <div class="min-w-0 border-t border-default/60 pt-2">
                    <p class="truncate text-[11px] text-muted">{{ t('subsiteAdmin.users.mobileCardRefundable') }}</p>
                    <p class="mt-0.5 whitespace-normal break-words font-mono text-sm font-semibold tabular-nums text-primary">
                      {{ formatSubsiteUsd(row.max_refundable_clawback ?? row.owner_net_funded ?? 0, 2) }}
                    </p>
                  </div>
                </div>

                <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-0.5 text-[11px] text-muted">
                  <span
                    class="inline-flex items-center gap-1"
                    :title="formatUserActivityTooltip(row)"
                    :data-testid="`mobile-subsite-user-last-active-${row.id}`"
                  >
                    <span>{{ t('subsiteAdmin.users.columns.lastActiveAt') }}:</span>
                    <span :class="effectiveUserLastActiveAt(row) ? 'font-medium text-default' : 'text-dimmed'">
                      {{ formatSubsiteRelativeTime(effectiveUserLastActiveAt(row), t, undefined, 'subsiteAdmin.users.neverActive') }}
                    </span>
                  </span>
                  <span class="tabular-nums text-dimmed">
                    {{ t('subsiteAdmin.users.columns.joinedAt') }}: {{ formatSubsiteDateTime(row.created_at) }}
                  </span>
                </div>

                <div class="grid grid-cols-2 gap-2 pt-0.5">
                  <UButton
                    size="sm"
                    color="error"
                    variant="soft"
                    icon="i-kubai-rotate-ccw"
                    class="min-h-10 justify-center"
                    :disabled="isSubsiteReadOnly"
                    :label="t('subsiteAdmin.users.clawbackButton')"
                    :data-testid="`mobile-clawback-user-${row.id}`"
                    @click="openClawbackModal(row)"
                  />
                  <UButton
                    size="sm"
                    :color="row.balance_disabled ? 'success' : 'warning'"
                    variant="soft"
                    :icon="row.balance_disabled ? 'i-kubai-lock-open' : 'i-kubai-snowflake'"
                    class="min-h-10 justify-center"
                    :disabled="isSubsiteReadOnly"
                    :label="row.balance_disabled ? t('subsiteAdmin.users.enableBalanceButton') : t('subsiteAdmin.users.disableBalanceButton')"
                    :data-testid="`mobile-toggle-balance-user-${row.id}`"
                    @click="openSingleBalanceFreezeDialog(row, !row.balance_disabled)"
                  />
                  <UButton
                    size="sm"
                    :color="row.status === 'active' ? 'error' : 'success'"
                    variant="outline"
                    :icon="row.status === 'active' ? 'i-kubai-ban' : 'i-kubai-circle-check'"
                    class="min-h-10 justify-center"
                    :disabled="isSubsiteReadOnly"
                    :label="row.status === 'active' ? t('subsiteAdmin.users.mobileDisableAction') : t('subsiteAdmin.users.mobileEnableAction')"
                    :data-testid="`mobile-status-user-${row.id}`"
                    @click="row.status === 'active' ? openSingleDisableDialog(row) : quickEnableUser(row)"
                  />
                  <UButton
                    size="sm"
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-settings"
                    class="min-h-10 justify-center"
                    :label="t('subsiteAdmin.users.mobileManageAction')"
                    :data-testid="`mobile-manage-user-${row.id}`"
                    @click="openManageUserModal(row)"
                  />
                  <UButton
                    size="sm"
                    color="error"
                    variant="ghost"
                    icon="i-kubai-trash"
                    class="col-span-2 min-h-9 justify-center border border-default/80"
                    :disabled="isSubsiteReadOnly || !row.can_soft_delete"
                    :title="softDeleteUserTooltip(row)"
                    :label="t('subsiteAdmin.users.softDelete.button')"
                    :data-testid="`mobile-soft-delete-user-${row.id}`"
                    @click="openSoftDeleteUserDialog(row)"
                  />
                </div>
              </div>
            </div>

            <!-- Desktop Table -->
            <div class="subsite-users-table hidden md:block">
              <DataTable
                :columns="userColumns"
                :data="users"
                :loading="usersLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="userSelection.selectedIds.value"
                :server-side-sort="true"
                :default-sort-key="usersTableSortKey"
                :default-sort-order="usersQuery.sort_order"
                row-key="id"
                @sort="(key, order) => handleUsersTableSort(key, order)"
                @update:selected-keys="(keys) => userSelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-user="{ row }">
                  <div class="min-w-0 max-w-[9.5rem] xl:max-w-[10.5rem] 2xl:max-w-[17rem]">
                    <div class="flex min-w-0 items-center gap-1 font-medium text-highlighted">
                      <button
                        type="button"
                        class="min-w-0 cursor-pointer truncate rounded text-left transition-colors hover:text-primary hover:underline"
                        :title="`${row.email} · ${t('subsiteAdmin.users.viewUsageTip')}`"
                        :data-testid="`subsite-user-email-usage-link-${row.id}`"
                        @click="handleUserJumpToUsage(row)"
                      >
                        {{ row.email }}
                      </button>
                      <button
                        type="button"
                        class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.email')"
                        :data-testid="`copy-user-email-${row.id}`"
                        @click.stop="copyValue(row.email)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                    </div>
                    <div class="mt-0.5 flex min-w-0 items-center gap-1 text-xs text-muted">
                      <button
                        type="button"
                        class="min-w-0 cursor-pointer truncate rounded text-left transition-colors hover:text-primary hover:underline"
                        :title="t('subsiteAdmin.users.viewUsageTip')"
                        :data-testid="`subsite-user-usage-link-${row.id}`"
                        @click="handleUserJumpToUsage(row)"
                      >
                        {{ row.username || '—' }}
                      </button>
                      <button
                        type="button"
                        class="shrink-0 rounded bg-elevated px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.id')"
                        :data-testid="`copy-user-id-${row.id}`"
                        @click.stop="copyValue(String(row.id))"
                      >
                        #{{ row.id }}
                      </button>
                    </div>
                  </div>
                </template>

                <template #cell-note="{ row }">
                  <span
                    class="line-clamp-2 block max-w-[5rem] whitespace-normal break-words text-xs xl:max-w-[5.5rem] 2xl:max-w-[11.5rem]"
                    :class="row.note?.trim() ? 'text-toned' : 'text-dimmed'"
                    :title="row.note?.trim() || undefined"
                    :data-testid="`subsite-user-note-${row.id}`"
                  >
                    {{ row.note?.trim() || '-' }}
                  </span>
                </template>

                <template #cell-status="{ row }">
                  <div class="flex flex-col items-start gap-1">
                    <UBadge :color="row.status === 'active' ? 'success' : 'error'" variant="subtle" size="sm" class="whitespace-nowrap">
                      {{ row.status === 'active' ? t('subsiteAdmin.users.statusActive') : t('subsiteAdmin.users.statusDisabled') }}
                    </UBadge>
                    <UBadge
                      v-if="row.balance_disabled"
                      color="warning"
                      variant="subtle"
                      size="xs"
                      class="whitespace-nowrap"
                      :data-testid="`user-balance-disabled-badge-${row.id}`"
                    >
                      {{ t('subsiteAdmin.users.balanceDisabledBadge') }}
                    </UBadge>
                  </div>
                </template>

                <template #cell-balance="{ row }">
                  <div class="flex flex-col items-end space-y-0.5 text-right">
                    <button
                      type="button"
                      :class="[
                        'amount block cursor-pointer rounded text-right transition-colors hover:text-primary hover:underline',
                        row.balance > 0 ? 'amount-positive' : 'text-highlighted',
                      ]"
                      :title="t('subsiteAdmin.users.viewOrdersTip')"
                      :data-testid="`subsite-user-orders-link-${row.id}`"
                      @click="handleUserJumpToOrders(row)"
                    >
                      {{ formatSubsiteUsd(row.balance) }}
                    </button>
                    <div v-if="(row.max_refundable_clawback ?? row.owner_net_funded ?? 0) > 0 || (row.bonus_balance ?? 0) > 0" class="flex flex-col items-end gap-0.5 text-[11px] leading-tight tabular-nums text-muted 2xl:flex-row 2xl:flex-wrap 2xl:items-center 2xl:justify-end 2xl:gap-x-1.5">
                      <span v-if="(row.max_refundable_clawback ?? row.owner_net_funded ?? 0) > 0" class="whitespace-nowrap text-primary">
                        {{ t('subsiteAdmin.users.mobileCardRefundable') }} {{ formatSubsiteUsd(row.max_refundable_clawback ?? row.owner_net_funded ?? 0, 2) }}
                      </span>
                      <span v-if="(row.bonus_balance ?? 0) > 0" class="whitespace-nowrap text-warning">
                        {{ t('subsiteAdmin.users.mobileCardBonus') }} {{ formatSubsiteUsd(row.bonus_balance ?? 0, 2) }}
                      </span>
                    </div>
                  </div>
                </template>

                <template #cell-funding_breakdown="{ row }">
                  <SubsiteUserFundingBreakdownCell :user="row" variant="table" />
                </template>

                <template #cell-total_spent="{ row }">
                  <span class="amount amount-negative whitespace-nowrap">
                    {{ formatSubsiteUsd(row.total_spent) }}
                  </span>
                </template>

                <template #cell-groups="{ row }">
                  <div class="max-w-[5.25rem] whitespace-normal text-xs leading-snug 2xl:max-w-[7.5rem]">
                    <div
                      v-if="Array.isArray(row.allowed_groups) && row.allowed_groups.length === 0"
                      class="font-medium text-warning"
                      :data-testid="`user-groups-empty-${row.id}`"
                    >
                      {{ t('subsiteAdmin.users.noGroupsAllowedLabel') }}
                    </div>
                    <div
                      v-else
                      :class="Array.isArray(row.allowed_groups) ? 'text-default' : 'text-dimmed'"
                    >
                      {{
                        Array.isArray(row.allowed_groups)
                          ? t('subsiteAdmin.users.restrictedGroupsCount', { count: row.allowed_groups.length })
                          : t('subsiteAdmin.users.allGroupsLabel')
                      }}
                    </div>
                    <div v-if="row.group_rates && Object.keys(row.group_rates).length > 0" class="mt-0.5 text-[11px] text-primary">
                      {{ t('subsiteAdmin.users.customRatesCount', { count: Object.keys(row.group_rates).length }) }}
                    </div>
                  </div>
                </template>

                <template #cell-last_active_at="{ row }">
                  <span
                    class="whitespace-nowrap text-xs tabular-nums"
                    :class="effectiveUserLastActiveAt(row) ? 'text-default' : 'text-dimmed'"
                    :title="formatUserActivityTooltip(row)"
                    :data-testid="`subsite-user-last-active-${row.id}`"
                  >
                    {{ formatSubsiteRelativeTime(effectiveUserLastActiveAt(row), t, undefined, 'subsiteAdmin.users.neverActive') }}
                  </span>
                </template>

                <template #cell-created_at="{ row }">
                  <div
                    v-if="row.created_at"
                    class="flex flex-col leading-tight tabular-nums"
                    :title="formatSubsiteDateTime(row.created_at)"
                  >
                    <span class="whitespace-nowrap text-xs text-default">
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).date }}
                    </span>
                    <span
                      v-if="splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time"
                      class="whitespace-nowrap text-[11px] text-dimmed"
                    >
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time }}
                    </span>
                  </div>
                  <span v-else class="text-xs text-dimmed">—</span>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex flex-nowrap items-center justify-end gap-0.5">
                    <AdminRowAction
                      :label="t('subsiteAdmin.users.clawbackButton')"
                      tone="danger"
                      :disabled="isSubsiteReadOnly"
                      :data-testid="`clawback-user-${row.id}`"
                      @click="openClawbackModal(row)"
                    >
                      <template #icon>
                        <UIcon name="i-kubai-rotate-ccw" class="size-4" aria-hidden="true" />
                      </template>
                    </AdminRowAction>
                    <AdminRowAction
                      :label="row.balance_disabled ? t('subsiteAdmin.users.enableBalanceButton') : t('subsiteAdmin.users.disableBalanceButton')"
                      :tone="row.balance_disabled ? 'success' : 'warning'"
                      :disabled="isSubsiteReadOnly"
                      :data-testid="`toggle-balance-user-${row.id}`"
                      @click="openSingleBalanceFreezeDialog(row, !row.balance_disabled)"
                    >
                      <template #icon>
                        <UIcon :name="row.balance_disabled ? 'i-kubai-lock-open' : 'i-kubai-snowflake'" class="size-4" aria-hidden="true" />
                      </template>
                    </AdminRowAction>
                    <AdminRowAction
                      :label="row.status === 'active' ? t('subsiteAdmin.users.mobileDisableAction') : t('subsiteAdmin.users.enableUser')"
                      :tone="row.status === 'active' ? 'danger' : 'success'"
                      :disabled="isSubsiteReadOnly"
                      :data-testid="`quick-status-user-${row.id}`"
                      @click="row.status === 'active' ? openSingleDisableDialog(row) : quickEnableUser(row)"
                    >
                      <template #icon>
                        <UIcon :name="row.status === 'active' ? 'i-kubai-ban' : 'i-kubai-circle-check'" class="size-4" aria-hidden="true" />
                      </template>
                    </AdminRowAction>
                    <AdminRowAction
                      :label="softDeleteUserTooltip(row)"
                      tone="danger"
                      :disabled="isSubsiteReadOnly || !row.can_soft_delete"
                      :data-testid="`soft-delete-user-${row.id}`"
                      @click="openSoftDeleteUserDialog(row)"
                    >
                      <template #icon>
                        <UIcon name="i-kubai-trash" class="size-4" aria-hidden="true" />
                      </template>
                    </AdminRowAction>
                    <AdminRowAction
                      :label="t('subsiteAdmin.users.manageButton')"
                      icon="cog"
                      tone="primary"
                      :data-testid="`manage-user-${row.id}`"
                      @click="openManageUserModal(row)"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState icon="i-kubai-users" :title="t('subsiteAdmin.users.empty')" />
                </template>
              </DataTable>
            </div>

            <Pagination
              v-if="usersTotal > 0"
              :page="usersQuery.page"
              :total="usersTotal"
              :page-size="usersQuery.page_size"
              @update:page="handleUsersPageChange"
              @update:pageSize="handleUsersPageSizeChange"
            />
          </div>
        </section>

        <!-- ==================== TAB 5B: USAGE LOGS & EXPORT ==================== -->
        <section
          v-if="mountedTabs.usage"
          v-show="activeTab === 'usage'"
          class="space-y-4"
          data-testid="subsite-panel-usage"
        >
          <SubsiteUsagePanel
            ref="usagePanelRef"
            @view-user="handleUsageViewUser"
          />
        </section>

        <!-- ==================== TAB 6: TICKETS ==================== -->
        <SubsiteTicketsPanel
          v-if="mountedTabs.tickets"
          ref="ticketsPanelRef"
          :visible="activeTab === 'tickets'"
          :read-only="isSubsiteReadOnly"
          @overview-changed="void loadOverview()"
        />

        <!-- ==================== TAB 7: REDEEM CODES, BALANCE TRANSFER, LEDGER, ORDERS, AUDIT ==================== -->
        <section v-if="mountedTabs.finance" v-show="activeTab === 'finance'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-finance">
          <div
            ref="financeSubtabsScrollRef"
            v-bind="financeSubtabsFadeAttrs"
            :style="financeSubtabsFadeMaskStyle"
            class="-mx-1 flex flex-nowrap gap-2 overflow-x-auto px-1 pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden sm:mx-0 sm:flex-wrap sm:overflow-visible sm:px-0"
          >
            <UButton
              v-for="sub in financeSubtabs"
              :key="sub.value"
              size="sm"
              class="shrink-0 whitespace-nowrap max-sm:min-h-11"
              :color="financeSubtab === sub.value ? 'primary' : 'neutral'"
              :variant="financeSubtab === sub.value ? 'solid' : 'outline'"
              :aria-pressed="financeSubtab === sub.value"
              :label="sub.label"
              :data-testid="`finance-subtab-${sub.value}`"
              @click="switchFinanceSubtab(sub.value)"
            />
          </div>

          <!-- Sub-panel A: Redeem Codes & Balance Transfer -->
          <SubsiteRedeemCodesPanel
            v-if="financeSubtab === 'codesAndTransfer'"
            ref="redeemCodesPanelRef"
            v-model:last-generated-codes="lastGeneratedRedeemCodes"
            :read-only="isSubsiteReadOnly"
            :wallet="overview?.wallet ?? null"
            @open-clawback="openClawbackModal(null)"
            @overview-changed="void loadOverview()"
            @users-invalidated="usersLoaded = false"
          />

          <!-- Sub-panel A1: Payout Account & Commission Withdrawals -->
          <SubsiteWithdrawalsPanel
            v-else-if="financeSubtab === 'withdrawals'"
            ref="withdrawalsPanelRef"
            :read-only="isSubsiteReadOnly"
            :wallet="overview?.wallet ?? null"
            @overview-changed="void loadOverview()"
          />

          <!-- Sub-panel A2: Zero-Cost Bonus Redeem Codes -->
          <SubsiteBonusCodesPanel
            v-else-if="financeSubtab === 'bonusCodes'"
            ref="bonusCodesPanelRef"
            :read-only="isSubsiteReadOnly"
          />

          <!-- Sub-panel B: Commission Ledger -->
          <div v-else-if="financeSubtab === 'ledger'" class="surface-card overflow-hidden">
            <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center">
              <div class="w-full sm:w-44">
                <Select
                  v-model="ledgerQuery.status"
                  size="sm"
                  :options="ledgerStatusOptions"
                  :searchable="false"
                  data-testid="subsite-ledger-status-filter"
                  @update:model-value="handleLedgerSearch"
                />
              </div>
              <div class="w-full sm:w-52">
                <Select
                  v-model="ledgerQuery.source_type"
                  size="sm"
                  :options="ledgerSourceTypeOptions"
                  :searchable="false"
                  data-testid="subsite-ledger-source-type-filter"
                  @update:model-value="handleLedgerSearch"
                />
              </div>
              <SearchInput
                v-model="ledgerQuery.search"
                class="min-w-0 flex-1 sm:max-w-xs"
                :placeholder="t('common.searchPlaceholder')"
                @search="handleLedgerSearch"
              />
            </div>

            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="ledgerColumns"
                :data="ledgerItems"
                :loading="ledgerLoading"
                row-key="id"
              >
                <template #cell-created_at="{ row }">
                  <div
                    v-if="row.created_at"
                    class="flex flex-col leading-tight tabular-nums"
                    :title="formatSubsiteDateTime(row.created_at)"
                  >
                    <span class="whitespace-nowrap text-xs text-default">
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).date }}
                    </span>
                    <span
                      v-if="splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time"
                      class="whitespace-nowrap text-[11px] text-dimmed"
                    >
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time }}
                    </span>
                  </div>
                  <span v-else class="text-xs text-dimmed">—</span>
                </template>

                <template #cell-source_type="{ row }">
                  <UBadge
                    :color="subsiteCommissionSourceTypeColor(row.source_type)"
                    variant="subtle"
                    size="xs"
                    class="whitespace-nowrap"
                    :data-testid="`subsite-ledger-source-badge-${row.id}`"
                  >
                    {{ ledgerSourceTypeLabel(row.source_type) }}
                  </UBadge>
                </template>

                <template #cell-source_ref_id="{ row }">
                  <div class="flex max-w-[10rem] items-center gap-1 2xl:max-w-[14rem]">
                    <span class="min-w-0 truncate font-mono text-xs text-default" :title="row.source_ref_id">{{ row.source_ref_id }}</span>
                    <button
                      v-if="row.source_ref_id"
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.button')"
                      :data-testid="`copy-ledger-ref-${row.id}`"
                      @click.stop="copyValue(row.source_ref_id)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </template>

                <template #cell-user="{ row }">
                  <div class="flex max-w-[11rem] items-center gap-1 text-xs text-default 2xl:max-w-[14rem]">
                    <span class="min-w-0 truncate" :title="row.user_email || `#${row.user_id}`">{{ row.user_email || `#${row.user_id}` }}</span>
                    <button
                      v-if="row.user_email"
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.email')"
                      :data-testid="`copy-ledger-email-${row.id}`"
                      @click.stop="copyValue(row.user_email)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </template>

                <template #cell-billed_amount="{ row }">
                  <span class="amount amount-negative whitespace-nowrap text-xs">{{ formatSubsiteUsd(row.billed_amount, 4) }}</span>
                </template>

                <template #cell-platform_cost="{ row }">
                  <span class="whitespace-nowrap tabular-nums text-xs text-muted">{{ formatSubsiteUsd(row.platform_cost, 4) }}</span>
                </template>

                <template #cell-spread_amount="{ row }">
                  <span :class="['amount whitespace-nowrap text-xs', subsiteLedgerAmountTone(row.status, row.spread_amount)]">
                    {{ formatSubsiteUsd(row.spread_amount, 4) }}
                  </span>
                </template>

                <template #cell-status="{ row }">
                  <UBadge :color="subsiteCommissionStatusColor(row.status)" variant="subtle" size="xs" class="whitespace-nowrap">
                    {{ t(`subsiteAdmin.finance.ledgerStatus.${row.status}`) }}
                  </UBadge>
                </template>

                <template #cell-thaw_at="{ row }">
                  <div
                    v-if="row.thaw_at"
                    class="flex flex-col leading-tight tabular-nums"
                    :title="formatSubsiteDateTime(row.thaw_at)"
                  >
                    <span class="whitespace-nowrap text-xs text-default">
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.thaw_at)).date }}
                    </span>
                    <span
                      v-if="splitFormattedDateTime(formatSubsiteDateTime(row.thaw_at)).time"
                      class="whitespace-nowrap text-[11px] text-dimmed"
                    >
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.thaw_at)).time }}
                    </span>
                  </div>
                  <span v-else class="text-xs text-dimmed">—</span>
                </template>

                <template #empty>
                  <EmptyState icon="i-kubai-book-open-text" :title="t('subsiteAdmin.finance.ledgerEmpty')" />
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

          <!-- Sub-panel C: Downstream Orders -->
          <SubsiteOrdersPanel
            v-else-if="financeSubtab === 'orders'"
            ref="ordersPanelRef"
            :read-only="isSubsiteReadOnly"
            @updated="void loadOverview()"
          />

          <!-- Sub-panel D: Subsite Audit Logs -->
          <div v-else class="surface-card overflow-hidden max-md:border-0 max-md:bg-transparent max-md:shadow-none max-md:ring-0">
            <div class="max-md:p-0">
              <DataTable
                :columns="auditColumns"
                :data="auditLogs"
                :loading="auditLoading"
                row-key="id"
              >
                <template #cell-created_at="{ row }">
                  <div
                    v-if="row.created_at"
                    class="flex flex-col leading-tight tabular-nums"
                    :title="formatSubsiteDateTime(row.created_at)"
                  >
                    <span class="whitespace-nowrap text-xs text-default">
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).date }}
                    </span>
                    <span
                      v-if="splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time"
                      class="whitespace-nowrap text-[11px] text-dimmed"
                    >
                      {{ splitFormattedDateTime(formatSubsiteDateTime(row.created_at)).time }}
                    </span>
                  </div>
                  <span v-else class="text-xs text-dimmed">—</span>
                </template>

                <template #cell-action="{ row }">
                  <UBadge color="neutral" variant="subtle" size="xs" class="whitespace-normal">
                    {{ auditActionLabel(row.action) }}
                  </UBadge>
                </template>

                <template #cell-target="{ row }">
                  <div class="flex items-center gap-1 whitespace-normal break-words">
                    <span class="font-mono text-xs text-default wrap-anywhere">
                      {{ auditTargetLabel(row.target_type) }}#{{ row.target_id }}
                    </span>
                    <button
                      v-if="row.target_id"
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.id')"
                      :data-testid="`copy-audit-target-${row.id}`"
                      @click.stop="copyValue(`${row.target_type}#${row.target_id}`)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </template>

                <template #cell-ip="{ row }">
                  <div class="flex items-center gap-1">
                    <span class="font-mono text-xs text-muted">{{ row.ip || '—' }}</span>
                    <button
                      v-if="row.ip"
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.button')"
                      :data-testid="`copy-audit-ip-${row.id}`"
                      @click.stop="copyValue(row.ip)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </template>

                <template #cell-detail="{ row }">
                  <span class="block max-w-md whitespace-normal break-words text-xs text-muted wrap-anywhere">{{ summarizeAuditDetail(row.detail_json) }}</span>
                </template>

                <template #empty>
                  <EmptyState icon="i-kubai-scroll" :title="t('subsiteAdmin.finance.auditEmpty')" />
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

        <!-- ==================== TAB 8: SECURITY ISOLATION (CAPTCHA / OAUTH / SMTP) ==================== -->
        <SubsiteSecurityPanel
          v-if="mountedTabs.security"
          v-show="activeTab === 'security'"
          ref="securityPanelRef"
        />
      </template>
    </div>

    <!-- ==================== DIALOGS ==================== -->

    <!-- Transfer Commission to Balance Dialog -->
    <BaseDialog
      :show="transferCommissionOpen"
      width="narrow"
      :title="t('subsiteAdmin.overview.transferDialogTitle')"
      :help="t('subsiteAdmin.overview.transferDialogHint')"
      help-width-class="w-72"
      @close="transferCommissionOpen = false"
    >
      <form id="transfer-commission-form" class="space-y-3" @submit.prevent="handleTransferCommission">
        <UFormField :label="t('subsiteAdmin.overview.transferAmountLabel')">
          <div class="flex gap-2">
            <UInput
              v-model.number="transferCommissionAmount"
              type="number"
              min="0.01"
              step="any"
              class="min-w-0 flex-1"
              :placeholder="t('subsiteAdmin.overview.transferAmountPlaceholder', { max: formatSubsiteUsd(overview?.wallet.available_commission ?? 0, 4) })"
              data-testid="transfer-commission-amount-input"
            />
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              class="shrink-0"
              :label="t('subsiteAdmin.overview.transferAll')"
              @click="transferCommissionAmount = Number((overview?.wallet.available_commission ?? 0).toFixed(4))"
            />
          </div>
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="transferCommissionOpen = false" />
          <UButton
            type="submit"
            form="transfer-commission-form"
            color="primary"
            :loading="transferringCommission"
            :label="t('common.confirm')"
            data-testid="transfer-commission-confirm-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Group Pricing Edit Dialog -->
    <BaseDialog
      :show="Boolean(editingGroup)"
      width="normal"
      :title="editingGroup ? t('subsiteAdmin.pricing.editTitle', { name: editingGroup.group_name }) : ''"
      @close="editingGroup = null"
    >
      <form v-if="editingGroup" id="subsite-group-form" class="space-y-3" @submit.prevent="handleSaveGroup">
        <UFormField
          :label="t('subsiteAdmin.pricing.enabledLabel')"
          class="flex items-center justify-between gap-3 rounded-lg border border-default bg-muted/30 px-3.5 py-2.5"
        >
          <USwitch v-model="groupForm.enabled" />
        </UFormField>
        <HintFormField
          :label="t('subsiteAdmin.pricing.displayNameLabel')"
          :hint="t('subsiteAdmin.pricing.displayNameHint')"
          hint-width-class="w-72"
          required
        >
          <div class="flex items-center gap-2">
            <UInput
              v-model="groupForm.display_name"
              class="min-w-0 flex-1"
              maxlength="100"
              :placeholder="t('subsiteAdmin.pricing.displayNamePlaceholder')"
              required
              data-testid="edit-group-display-name-input"
            />
            <UButton
              v-if="groupForm.display_name.trim() !== editingGroup.group_name"
              type="button"
              size="sm"
              color="neutral"
              variant="subtle"
              :label="t('subsiteAdmin.pricing.resetDisplayName')"
              data-testid="reset-group-display-name-btn"
              @click="groupForm.display_name = editingGroup.group_name"
            />
          </div>
        </HintFormField>
        <HintFormField
          :label="t('subsiteAdmin.pricing.descriptionLabel')"
          :hint="t('subsiteAdmin.pricing.descriptionHint')"
          hint-width-class="w-72"
        >
          <div class="space-y-2">
            <UTextarea
              v-model="groupForm.description"
              :rows="3"
              class="w-full"
              maxlength="500"
              :disabled="groupForm.hide_description"
              :placeholder="t('subsiteAdmin.pricing.descriptionPlaceholder')"
              data-testid="edit-group-description-input"
            />
            <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
              <span class="tabular-nums" data-testid="edit-group-description-count">
                {{ t('subsiteAdmin.pricing.descriptionCharCount', { count: groupDescCharCount }) }}
              </span>
              <UButton
                v-if="groupForm.description.trim() || groupForm.hide_description"
                type="button"
                size="xs"
                color="neutral"
                variant="subtle"
                :label="t('subsiteAdmin.pricing.resetDescription')"
                data-testid="reset-group-description-btn"
                @click="handleResetModalGroupDescription"
              />
            </div>
            <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-muted/25 px-3 py-2">
              <div class="flex min-w-0 items-center gap-1.5">
                <p class="text-xs font-medium text-default">
                  {{ t('subsiteAdmin.pricing.hideDescriptionLabel') }}
                </p>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  :content="t('subsiteAdmin.pricing.hideDescriptionHint')"
                  width-class="w-72"
                />
              </div>
              <USwitch
                v-model="groupForm.hide_description"
                data-testid="edit-group-hide-description-switch"
              />
            </div>
            <div
              v-if="editingGroup.group_description"
              class="rounded-lg border border-default bg-elevated/50 px-3 py-2 text-xs text-muted"
              data-testid="edit-group-platform-description"
            >
              <span class="font-medium text-default">{{ t('subsiteAdmin.pricing.descriptionPlatformDefault') }}:</span>
              <span class="ml-1 wrap-anywhere">{{ editingGroup.group_description }}</span>
            </div>
          </div>
        </HintFormField>
        <HintFormField
          :label="t('subsiteAdmin.pricing.rateLabel')"
          :hint="t('subsiteAdmin.pricing.rateRangeHint', {
            floor: editingGroup.floor_rate_multiplier
          })"
          hint-width-class="w-72"
          required
        >
          <div
            v-if="hasOwnerWholesaleDiscount(editingGroup)"
            class="mb-2 flex flex-wrap items-center gap-2 rounded-lg border border-success/30 bg-success/10 px-3 py-2 text-xs"
            data-testid="edit-group-owner-discount-banner"
          >
            <UBadge color="success" variant="subtle" size="xs" class="shrink-0">
              {{ t('subsiteAdmin.pricing.ownerDiscountBadge') }}
            </UBadge>
            <span class="tabular-nums text-muted line-through" data-testid="edit-group-base-floor">
              {{ formatSubsiteRate(editingGroup.base_floor_rate_multiplier!) }}
            </span>
            <span class="font-semibold tabular-nums text-success" data-testid="edit-group-discount-floor">
              {{ formatSubsiteRate(editingGroup.floor_rate_multiplier) }}
            </span>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="
                t('subsiteAdmin.pricing.ownerDiscountModalHint', {
                  discountFloor: editingGroup.floor_rate_multiplier,
                  baseFloor: editingGroup.base_floor_rate_multiplier,
                })
              "
              width-class="w-72"
            />
          </div>
          <UInput
            v-model="groupForm.rate_multiplier_input"
            type="text"
            inputmode="decimal"
            class="w-full"
            data-testid="edit-group-rate-input"
          />
          <p v-if="groupRateError" class="mt-1.5 text-xs text-error" data-testid="edit-group-rate-error">
            {{ groupRateError }}
          </p>
          <p v-else-if="parsedGroupRateMultiplier !== null && parsedGroupRateMultiplier < editingGroup.floor_rate_multiplier - 1e-9" class="mt-1.5 text-xs text-warning">
            {{ t('subsiteAdmin.pricing.belowFloorWarning', { delta: (editingGroup.floor_rate_multiplier - parsedGroupRateMultiplier).toFixed(4) }) }}
          </p>
          <p
            v-else-if="groupForm.enabled && (!isGroupConfigured(editingGroup) || (parsedGroupRateMultiplier !== null && parsedGroupRateMultiplier <= editingGroup.floor_rate_multiplier + 1e-9))"
            class="mt-1.5 text-xs text-warning"
            data-testid="edit-group-unconfigured-hint"
          >
            {{ t('subsiteAdmin.pricing.unconfiguredModalHint') }}
          </p>
          <p v-else-if="parsedGroupRateMultiplier !== null" class="amount amount-positive mt-1.5 text-xs">
            {{
              t('subsiteAdmin.pricing.spreadPreview', {
                delta: (parsedGroupRateMultiplier - editingGroup.floor_rate_multiplier).toFixed(4),
                pct: editingGroup.floor_rate_multiplier > 0
                  ? (((parsedGroupRateMultiplier - editingGroup.floor_rate_multiplier) / editingGroup.floor_rate_multiplier) * 100).toFixed(1)
                  : '0.0'
              })
            }}
          </p>
        </HintFormField>

        <HintFormField
          :label="t('subsiteAdmin.pricing.sortOrder.fieldLabel')"
          :hint="t('subsiteAdmin.pricing.sortOrder.fieldHint')"
          hint-width-class="w-72"
        >
          <UInput
            v-model.number="groupForm.sort_order"
            type="number"
            min="0"
            max="1000000"
            step="1"
            class="w-full"
            data-testid="edit-group-sort-order-input"
          />
        </HintFormField>

        <div
          v-if="showGroupImageConfigSection"
          class="space-y-2.5 rounded-xl border border-default bg-elevated/40 p-3.5"
          data-testid="edit-group-image-config"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-semibold text-highlighted">
              {{ t('subsiteAdmin.pricing.imageConfig.title') }}
            </span>
            <div v-if="!editingGroup.group_allow_image_generation" class="flex items-center gap-1.5">
              <UBadge
                color="neutral"
                variant="subtle"
                size="xs"
              >
                {{ t('subsiteAdmin.pricing.imageConfig.mainDisabledBadge') }}
              </UBadge>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.pricing.imageConfig.mainDisabledNotice')"
                width-class="w-72"
                data-testid="edit-group-image-main-disabled-notice"
              />
            </div>
            <UBadge
              v-else-if="!groupForm.allow_image_generation"
              color="error"
              variant="subtle"
              size="xs"
            >
              {{ t('subsiteAdmin.pricing.imageConfig.subsiteDisabledBadge') }}
            </UBadge>
            <UBadge v-else color="success" variant="subtle" size="xs">
              {{ t('subsiteAdmin.pricing.imageConfig.mainEnabledBadge') }}
            </UBadge>
          </div>

          <template v-if="editingGroup.group_allow_image_generation">
            <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default/70 px-3 py-2">
              <div class="flex min-w-0 items-center gap-1.5">
                <p class="text-xs font-medium text-default">
                  {{ t('subsiteAdmin.pricing.imageConfig.allowLabel') }}
                </p>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  :content="t('subsiteAdmin.pricing.imageConfig.allowHint')"
                  width-class="w-72"
                />
              </div>
              <USwitch
                v-model="groupForm.allow_image_generation"
                data-testid="edit-group-allow-image-switch"
              />
            </div>

            <HintFormField
              :label="t('subsiteAdmin.pricing.imageConfig.rateLabel')"
              :hint="
                editingGroup.group_image_rate_independent
                  ? t('subsiteAdmin.pricing.imageConfig.rateHintFollowMainIndependent', {
                      floor: editingGroupImageFloor,
                    })
                  : t('subsiteAdmin.pricing.imageConfig.rateHintFollowGeneral', {
                      rate: parsedGroupRateMultiplier ?? editingGroup.rate_multiplier,
                      floor: editingGroupImageFloor,
                    })
              "
              hint-width-class="w-72"
            >
              <div class="flex items-center gap-2">
                <UInput
                  v-model="groupForm.image_rate_multiplier_input"
                  type="text"
                  inputmode="decimal"
                  class="min-w-0 flex-1"
                  :placeholder="t('subsiteAdmin.pricing.imageConfig.ratePlaceholder', { floor: editingGroupImageFloor })"
                  data-testid="edit-group-image-rate-input"
                />
                <UButton
                  v-if="String(groupForm.image_rate_multiplier_input ?? '').trim() !== ''"
                  type="button"
                  size="sm"
                  color="neutral"
                  variant="subtle"
                  :label="t('subsiteAdmin.pricing.imageConfig.resetRate')"
                  data-testid="reset-group-image-rate-btn"
                  @click="groupForm.image_rate_multiplier_input = ''"
                />
              </div>
              <p v-if="groupImageRateError" class="mt-1.5 text-xs text-error" data-testid="edit-group-image-rate-error">
                {{ groupImageRateError }}
              </p>
              <p
                v-else-if="String(groupForm.image_rate_multiplier_input ?? '').trim() !== ''"
                class="mt-1.5 text-xs"
                :class="editingGroupImageSpreadDelta > 1e-9 ? 'amount amount-positive' : 'text-muted'"
              >
                {{
                  editingGroupImageSpreadDelta > 1e-9
                    ? t('subsiteAdmin.pricing.imageConfig.rateSpreadPreview', {
                        delta: editingGroupImageSpreadDelta.toFixed(4),
                        pct: editingGroupImageSpreadPct,
                      })
                    : t('subsiteAdmin.pricing.imageConfig.rateZeroSpreadPreview')
                }}
              </p>
            </HintFormField>

            <div
              v-if="editingGroupImagePricePreview.length > 0"
              class="space-y-1.5 rounded-lg border border-default bg-default/70 px-3 py-2.5"
              data-testid="edit-group-image-price-preview"
            >
              <p class="text-[11px] font-medium text-muted">
                {{ t('subsiteAdmin.pricing.imageConfig.previewTitle') }}
              </p>
              <div class="grid grid-cols-3 gap-2">
                <div
                  v-for="row in editingGroupImagePricePreview"
                  :key="row.tier"
                  class="rounded-md bg-elevated/60 px-2 py-1.5 text-center"
                >
                  <p class="text-[11px] font-semibold text-highlighted">{{ row.tier }}</p>
                  <p class="font-mono text-[11px] tabular-nums text-muted">
                    {{ t('subsiteAdmin.pricing.imageConfig.previewBase') }} ${{ row.basePrice.toFixed(4) }}
                  </p>
                  <p class="font-mono text-xs font-medium tabular-nums text-primary" :data-testid="`edit-group-image-retail-${row.tier.toLowerCase()}`">
                    ${{ row.retailPrice.toFixed(4) }}
                  </p>
                </div>
              </div>
            </div>
          </template>
        </div>

        <div
          class="space-y-3 rounded-xl border border-default bg-elevated/40 p-3.5"
          data-testid="edit-group-disabled-models"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-xs font-semibold text-highlighted">
                {{ t('subsiteAdmin.pricing.disabledModels.title') }}
              </span>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.pricing.disabledModels.description')"
                width-class="w-72"
              />
              <UBadge
                v-if="groupForm.disabled_models.length === 0"
                color="neutral"
                variant="subtle"
                size="xs"
              >
                {{ t('subsiteAdmin.pricing.disabledModels.noneBadge') }}
              </UBadge>
              <UBadge
                v-else
                color="warning"
                variant="subtle"
                size="xs"
                data-testid="edit-group-disabled-models-count-badge"
              >
                {{ t('subsiteAdmin.pricing.disabledModels.countBadge', { count: groupForm.disabled_models.length }) }}
              </UBadge>
            </div>
            <UButton
              v-if="groupForm.disabled_models.length > 0"
              type="button"
              size="xs"
              color="neutral"
              variant="subtle"
              :label="t('subsiteAdmin.pricing.disabledModels.clearAll')"
              data-testid="edit-group-disabled-models-clear-btn"
              @click="clearGroupDisabledModels"
            />
          </div>

          <div
            v-if="groupForm.disabled_models.length > 0"
            class="flex flex-wrap gap-1.5 rounded-lg border border-default bg-default/70 p-2.5"
            data-testid="edit-group-disabled-models-chips"
          >
            <span
              v-for="modelId in groupForm.disabled_models"
              :key="modelId"
              class="inline-flex items-center gap-1 rounded-md border border-warning/30 bg-warning/10 px-2 py-0.5 font-mono text-xs text-warning"
              :data-testid="`disabled-model-chip-${modelId}`"
            >
              <span class="max-w-[220px] truncate">{{ modelId }}</span>
              <button
                type="button"
                class="inline-flex h-4 w-4 items-center justify-center rounded hover:bg-warning/20"
                :aria-label="t('subsiteAdmin.pricing.disabledModels.removeAria', { model: modelId })"
                :data-testid="`remove-disabled-model-${modelId}`"
                @click="removeGroupDisabledModel(modelId)"
              >
                ×
              </button>
            </span>
          </div>
          <p v-else class="text-[11px] text-muted" data-testid="edit-group-disabled-models-empty">
            {{ t('subsiteAdmin.pricing.disabledModels.emptySelected') }}
          </p>

          <div class="space-y-2 rounded-lg border border-default bg-default/70 p-2.5" data-testid="edit-group-disabled-models-picker">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-[11px] font-medium text-default">
                {{ t('subsiteAdmin.pricing.disabledModels.pickerLabel') }}
              </span>
              <UInput
                v-if="groupModelCandidates.length > 6"
                v-model="groupDisabledModelsSearch"
                size="xs"
                class="w-44 max-w-full"
                :placeholder="t('subsiteAdmin.pricing.disabledModels.pickerSearchPlaceholder')"
                data-testid="edit-group-disabled-models-search"
              />
            </div>

            <p v-if="loadingGroupModelCandidates" class="text-[11px] text-muted" data-testid="edit-group-disabled-models-loading">
              {{ t('subsiteAdmin.pricing.disabledModels.loadingCandidates') }}
            </p>
            <p v-else-if="groupModelCandidates.length === 0" class="text-[11px] text-muted">
              {{ t('subsiteAdmin.pricing.disabledModels.noCandidates') }}
            </p>
            <p v-else-if="filteredGroupModelCandidates.length === 0" class="text-[11px] text-muted">
              {{ t('subsiteAdmin.pricing.disabledModels.noMatches') }}
            </p>
            <div
              v-else
              class="flex max-h-40 flex-wrap gap-1.5 overflow-y-auto pr-1"
            >
              <button
                v-for="candidate in filteredGroupModelCandidates"
                :key="candidate"
                type="button"
                class="inline-flex items-center gap-1 rounded-md border px-2 py-1 font-mono text-xs transition-colors"
                :class="
                  isGroupModelDisabled(candidate)
                    ? 'border-warning/40 bg-warning/15 text-warning line-through'
                    : 'border-default bg-elevated/60 text-default hover:border-primary/40 hover:text-highlighted'
                "
                :data-testid="`toggle-disabled-model-candidate-${candidate}`"
                @click="toggleGroupDisabledModel(candidate)"
              >
                <span>{{ candidate }}</span>
              </button>
            </div>
          </div>

          <UFormField :label="t('subsiteAdmin.pricing.disabledModels.customInputLabel')">
            <div class="flex items-center gap-2">
              <UInput
                v-model="groupDisabledModelCustomInput"
                size="sm"
                class="min-w-0 flex-1 font-mono"
                :placeholder="t('subsiteAdmin.pricing.disabledModels.customInputPlaceholder')"
                data-testid="edit-group-disabled-models-custom-input"
                @keydown.enter.prevent="addCustomGroupDisabledModels"
              />
              <UButton
                type="button"
                size="sm"
                color="neutral"
                variant="subtle"
                :disabled="!groupDisabledModelCustomInput.trim()"
                :label="t('subsiteAdmin.pricing.disabledModels.addButton')"
                data-testid="edit-group-disabled-models-add-btn"
                @click="addCustomGroupDisabledModels"
              />
            </div>
          </UFormField>
        </div>

        <HintFormField
          :label="t('subsiteAdmin.pricing.ccsPreferredModelLabel')"
          :hint="t('subsiteAdmin.pricing.ccsPreferredModelHint')"
          hint-width-class="w-72"
        >
          <div class="space-y-2">
            <div class="flex items-center gap-2">
              <UInput
                v-model="groupForm.ccs_preferred_model"
                class="min-w-0 flex-1 font-mono"
                maxlength="128"
                :placeholder="t('subsiteAdmin.pricing.ccsPreferredModelPlaceholder')"
                data-testid="edit-group-ccs-preferred-model-input"
              />
              <UButton
                v-if="groupForm.ccs_preferred_model.trim()"
                type="button"
                size="sm"
                color="neutral"
                variant="subtle"
                :label="t('subsiteAdmin.pricing.ccsPreferredModelClear')"
                data-testid="edit-group-ccs-preferred-model-clear"
                @click="groupForm.ccs_preferred_model = ''"
              />
            </div>
            <div
              v-if="ccsPreferredModelCandidates.length > 0"
              class="space-y-1.5 rounded-lg border border-default bg-default/70 p-2.5"
              data-testid="edit-group-ccs-preferred-model-picker"
            >
              <span class="block text-[11px] font-medium text-muted">
                {{ t('subsiteAdmin.pricing.ccsPreferredModelQuickPickLabel') }}
              </span>
              <div class="flex max-h-28 flex-wrap gap-1.5 overflow-y-auto pr-1">
                <button
                  v-for="candidate in ccsPreferredModelCandidates"
                  :key="candidate"
                  type="button"
                  class="inline-flex items-center rounded-md border px-2 py-0.5 font-mono text-xs transition-colors"
                  :class="
                    groupForm.ccs_preferred_model.trim() === candidate
                      ? 'border-primary/50 bg-primary/15 text-primary'
                      : 'border-default bg-elevated/60 text-default hover:border-primary/40 hover:text-highlighted'
                  "
                  :data-testid="`pick-ccs-preferred-model-${candidate}`"
                  @click="groupForm.ccs_preferred_model = candidate"
                >
                  {{ candidate }}
                </button>
              </div>
            </div>
          </div>
        </HintFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="editingGroup = null" />
          <UButton
            type="submit"
            form="subsite-group-form"
            color="primary"
            :loading="savingGroup"
            :disabled="savingGroup || batchSavingGroups || Boolean(groupRateError) || Boolean(groupImageRateError) || !groupForm.display_name.trim()"
            :label="t('common.save')"
            data-testid="edit-group-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <SubsiteGroupSortModal
      :show="groupSortModalOpen"
      :initial-platform="ownerPricingPlatformFilter"
      @close="groupSortModalOpen = false"
      @saved="handleGroupSortSaved"
    />

    <SubsiteGroupToggleHistoryModal
      :show="toggleHistoryModalOpen"
      @close="toggleHistoryModalOpen = false"
    />

    <!-- Manage Downstream User Dialog (Status, Groups, Per-User Discounts, 2FA Password Reset & API Keys) -->
    <BaseDialog
      :show="Boolean(managingUser)"
      width="wide"
      :title="managingUser ? t('subsiteAdmin.users.manageTitle', { email: managingUser.email }) : ''"
      @close="closeManageUserModal"
    >
      <div v-if="managingUser" class="space-y-4">
        <!-- Section 1: Status & Allowed Groups -->
        <div class="space-y-3 rounded-lg border border-default p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div class="flex flex-wrap items-center gap-2">
              <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.accountStatusSection') }}</h3>
              <span
                class="inline-flex items-center gap-1 rounded-md bg-elevated px-2 py-0.5 text-[11px] text-muted"
                :title="effectiveUserLastActiveAt(managingUser) ? formatSubsiteDateTime(effectiveUserLastActiveAt(managingUser)) : undefined"
                data-testid="manage-user-last-active"
              >
                <span>{{ t('subsiteAdmin.users.columns.lastActiveAt') }}:</span>
                <span :class="effectiveUserLastActiveAt(managingUser) ? 'font-medium text-highlighted' : 'text-dimmed'">
                  {{ formatSubsiteRelativeTime(effectiveUserLastActiveAt(managingUser), t, undefined, 'subsiteAdmin.users.neverActive') }}
                </span>
              </span>
              <span
                class="inline-flex items-center gap-1 rounded-md bg-elevated px-2 py-0.5 text-[11px] text-muted"
                :title="managingUser.last_login_at ? formatSubsiteDateTime(managingUser.last_login_at) : undefined"
                data-testid="manage-user-last-login"
              >
                <span>{{ t('subsiteAdmin.users.columns.lastLoginAt') }}:</span>
                <span :class="managingUser.last_login_at ? 'font-medium text-highlighted' : 'text-dimmed'">
                  {{ formatSubsiteRelativeTime(managingUser.last_login_at, t) }}
                </span>
              </span>
            </div>
            <UButton
              size="sm"
              :color="managingUser.status === 'active' ? 'error' : 'success'"
              variant="soft"
              :loading="updatingUserStatus"
              :label="managingUser.status === 'active' ? t('subsiteAdmin.users.disableUser') : t('subsiteAdmin.users.enableUser')"
              data-testid="toggle-user-status-btn"
              @click="requestToggleUserStatus"
            />
          </div>
          <div class="space-y-2.5">
            <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-muted/30 px-3 py-2">
              <div class="flex min-w-0 items-center gap-1.5">
                <p class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.users.restrictAllowedGroups') }}</p>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  :content="t('subsiteAdmin.users.restrictAllowedGroupsHint')"
                  width-class="w-72"
                />
              </div>
              <USwitch
                v-model="managingRestrictGroups"
                data-testid="restrict-allowed-groups-switch"
              />
            </div>
            <UFormField :label="t('subsiteAdmin.users.allowedGroupsLabel')">
              <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
                <div class="min-w-0 flex-1">
                  <Select
                    v-model="managingAllowedGroups"
                    multiple
                    :disabled="!managingRestrictGroups"
                    :options="assignableGroupSelectOptions"
                    :placeholder="managingRestrictGroups ? t('subsiteAdmin.users.allowedGroupsPlaceholder') : t('subsiteAdmin.users.allGroupsLabel')"
                    data-testid="allowed-groups-select"
                  />
                </div>
                <UButton
                  color="primary"
                  variant="soft"
                  class="shrink-0"
                  :loading="savingAllowedGroups"
                  :label="t('subsiteAdmin.users.saveAllowedGroups')"
                  data-testid="save-allowed-groups-btn"
                  @click="handleSaveAllowedGroups"
                />
              </div>
            </UFormField>
          </div>
        </div>

        <!-- Section 1B: Subsite Owner Note -->
        <div class="space-y-2.5 rounded-lg border border-default p-3.5">
          <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.noteSection') }}</h3>
          <UFormField :label="t('subsiteAdmin.users.noteLabel')">
            <UTextarea
              v-model="managingUserNote"
              class="w-full"
              :rows="2"
              maxlength="500"
              :disabled="isSubsiteReadOnly || savingUserNote"
              :placeholder="t('subsiteAdmin.users.notePlaceholder')"
              data-testid="manage-user-note-input"
              @update:model-value="managingUserNoteDirty = true"
              @input="managingUserNoteDirty = true"
            />
          </UFormField>
          <div class="flex justify-end">
            <UButton
              color="primary"
              :loading="savingUserNote"
              :disabled="isSubsiteReadOnly"
              :label="t('subsiteAdmin.users.noteSave')"
              data-testid="manage-user-note-save-btn"
              @click="handleSaveUserNote"
            />
          </div>
        </div>

        <!-- Section 2: Per-User Exclusive Group Rates -->
        <div class="space-y-3 rounded-lg border border-default p-3.5">
          <div class="flex items-center gap-1.5">
            <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.exclusiveRatesSection') }}</h3>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.users.exclusiveRatesHint')"
              width-class="w-72"
            />
          </div>

          <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
            <div class="min-w-0 flex-1">
              <Select
                v-model="newUserRateGroupId"
                :options="assignableGroupSelectOptions"
                :placeholder="t('subsiteAdmin.users.selectGroupPlaceholder')"
                data-testid="user-exclusive-rate-group-select"
                @update:model-value="newUserRateGroupSwitched = true"
              />
            </div>
            <UInput
              v-model="newUserRateValue"
              type="text"
              inputmode="decimal"
              class="w-full sm:w-32"
              :placeholder="t('subsiteAdmin.users.exclusiveRatePlaceholder')"
              data-testid="user-exclusive-rate-input"
              @update:model-value="newUserRateManuallyEdited = true"
              @input="newUserRateManuallyEdited = true"
            />
            <UButton
              color="primary"
              class="shrink-0"
              :loading="savingUserRate"
              :disabled="!newUserRateGroupId || Boolean(newUserRateError)"
              :label="t('subsiteAdmin.users.setExclusiveRate')"
              data-testid="user-exclusive-rate-submit"
              @click="handleSetUserGroupRate"
            />
          </div>
          <p v-if="newUserRateError" class="text-xs text-error" data-testid="user-exclusive-rate-error">
            {{ newUserRateError }}
          </p>
          <p v-if="selectedUserRateGroup" class="text-xs tabular-nums text-muted" data-testid="user-exclusive-rate-hint">
            {{
              selectedUserRateGroup.is_self_operated
                ? t('subsiteAdmin.users.exclusiveRateSelfOperatedHint')
                : hasOwnerWholesaleDiscount(selectedUserRateGroup)
                  ? t('subsiteAdmin.users.exclusiveRateWholesaleRangeHint', {
                      floor: selectedUserRateGroup.floor_rate_multiplier,
                      baseFloor: selectedUserRateGroup.base_floor_rate_multiplier,
                    })
                  : t('subsiteAdmin.users.exclusiveRateRangeHint', {
                      floor: selectedUserRateGroup.floor_rate_multiplier
                    })
            }}
          </p>

          <p v-if="managingUserRatesList.length === 0" class="text-xs text-muted">
            {{ t('subsiteAdmin.users.exclusiveRatesEmpty') }}
          </p>
          <ul v-else class="record-divide rounded-lg border border-default">
            <li
              v-for="entry in managingUserRatesList"
              :key="entry.groupId"
              class="flex items-center justify-between gap-3 px-3 py-2 text-sm"
            >
              <span class="font-medium text-default">{{ entry.groupName }}</span>
              <div class="flex items-center gap-2">
                <UBadge color="primary" variant="subtle" size="sm" class="tabular-nums">
                  {{ formatSubsiteRate(entry.rate) }}
                </UBadge>
                <AdminRowAction
                  :label="t('common.delete')"
                  icon="x"
                  tone="danger"
                  @click="handleDeleteUserGroupRate(entry.groupId)"
                />
              </div>
            </li>
          </ul>
        </div>

        <!-- Section 2B: Per-User Invite Rebate Override -->
        <div class="space-y-3 rounded-lg border border-default p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.inviteRebateSection') }}</h3>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.users.inviteRebateHint')"
                width-class="w-72"
              />
            </div>
            <UBadge v-if="managingUserHasAffiliateOverride" color="primary" variant="subtle" size="xs" class="tabular-nums">
              {{ managingUserAffiliateRateInput }}%
            </UBadge>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UInput
              v-model="managingUserAffiliateRateInput"
              type="text"
              inputmode="decimal"
              class="min-w-0 flex-1"
              :disabled="isSubsiteReadOnly || savingUserAffiliateRate"
              :placeholder="t('subsiteAdmin.users.inviteRebateRatePlaceholder')"
              data-testid="manage-user-affiliate-rate-input"
            />
            <UButton
              color="primary"
              :loading="savingUserAffiliateRate"
              :disabled="isSubsiteReadOnly"
              :label="t('subsiteAdmin.users.inviteRebateSave')"
              data-testid="manage-user-affiliate-rate-save-btn"
              @click="handleSaveManagedUserAffiliateRate"
            />
            <UButton
              v-if="managingUserHasAffiliateOverride"
              color="neutral"
              variant="subtle"
              :disabled="isSubsiteReadOnly || savingUserAffiliateRate"
              :label="t('subsiteAdmin.users.inviteRebateClear')"
              data-testid="manage-user-affiliate-rate-clear-btn"
              @click="handleClearManagedUserAffiliateRate"
            />
          </div>
          <p v-if="managingUserAffiliateRateLoadFailed" class="text-xs text-error" data-testid="manage-user-affiliate-rate-load-error">
            {{ t('subsiteAdmin.users.inviteRebateLoadFailed') }}
          </p>
          <p v-else-if="!managingUserHasAffiliateOverride" class="text-xs text-muted">
            {{ t('subsiteAdmin.users.inviteRebateInherited') }}
          </p>
        </div>

        <!-- Section 3: 2FA-Gated High-Sensitivity Controls -->
        <div class="space-y-3 rounded-lg border border-default bg-elevated/30 p-3.5">
          <div class="flex items-center gap-2">
            <UIcon name="i-kubai-shield-alert" class="size-4.5 shrink-0 text-warning" />
            <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.highRiskSection') }}</h3>
          </div>

          <!-- Independent Balance Freeze (2FA, Keeps Login/Billing/Tickets Open) -->
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-default bg-default px-3.5 py-2.5">
            <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
              <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.manageBalanceFreezeTitle') }}</h4>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.users.manageBalanceFreezeHint')"
                width-class="w-72"
              />
              <UBadge
                v-if="managingUser.balance_disabled"
                color="warning"
                variant="subtle"
                size="xs"
              >
                {{ t('subsiteAdmin.users.balanceDisabledBadge') }}
              </UBadge>
            </div>
            <UButton
              :color="managingUser.balance_disabled ? 'success' : 'warning'"
              variant="soft"
              size="sm"
              :icon="managingUser.balance_disabled ? 'i-kubai-lock-open' : 'i-kubai-snowflake'"
              class="shrink-0"
              :disabled="isSubsiteReadOnly"
              :label="managingUser.balance_disabled ? t('subsiteAdmin.users.enableBalanceButton') : t('subsiteAdmin.users.disableBalanceButton')"
              data-testid="manage-user-balance-disabled-btn"
              @click="openSingleBalanceFreezeDialog(managingUser, !managingUser.balance_disabled)"
            />
          </div>

          <!-- Offline Refund Clawback (Channel A Bonus / Channel B Two-Tier Main Balance) -->
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-default bg-default px-3.5 py-2.5">
            <div class="flex min-w-0 flex-1 items-center gap-1.5">
              <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.clawbackTitle') }}</h4>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.users.manageClawbackHint')"
                width-class="w-72"
              />
            </div>
            <UButton
              color="error"
              variant="soft"
              size="sm"
              icon="i-kubai-rotate-ccw"
              class="shrink-0"
              :disabled="isSubsiteReadOnly"
              :label="t('subsiteAdmin.users.clawbackButton')"
              data-testid="manage-user-clawback-btn"
              @click="openClawbackModal(managingUser)"
            />
          </div>

          <!-- Trigger Password Reset -->
          <div class="space-y-3 rounded-lg border border-default bg-default p-3.5">
            <div class="flex items-center gap-1.5">
              <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.resetPasswordTitle') }}</h4>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.users.resetLinkOnlyHint')"
                width-class="w-72"
                data-testid="reset-password-link-only-hint"
              />
            </div>
            <UFormField :label="t('subsiteAdmin.users.resetReasonPlaceholder')" required>
              <UInput
                v-model.trim="resetPasswordForm.reason"
                class="w-full"
                maxlength="240"
                :placeholder="t('subsiteAdmin.users.resetReasonPlaceholder')"
                data-testid="reset-password-reason-input"
              />
            </UFormField>
            <UButton
              color="warning"
              variant="soft"
              icon="i-kubai-key-round"
              :loading="resettingPassword"
              :disabled="!resetPasswordForm.reason.trim()"
              :label="t('subsiteAdmin.users.resetPasswordButton')"
              data-testid="reset-password-submit"
              @click="handleResetUserPassword"
            />

            <div
              v-if="resetPasswordReceipt"
              class="space-y-2 rounded-lg border border-primary/30 bg-primary/5 p-3 text-xs"
              data-testid="reset-password-receipt"
            >
              <p class="font-semibold text-primary">{{ t('subsiteAdmin.users.resetReceiptTitle') }}</p>
              <div v-if="resetPasswordReceipt.reset_url" class="flex items-center justify-between gap-2">
                <code class="min-w-0 flex-1 truncate font-mono text-highlighted">{{ resetPasswordReceipt.reset_url }}</code>
                <UButton size="xs" color="primary" variant="soft" icon="i-kubai-copy" :label="t('common.copy')" @click="copyValue(resetPasswordReceipt.reset_url)" />
              </div>
              <p v-else class="text-default" data-testid="reset-password-email-sent">
                {{ t('subsiteAdmin.users.resetEmailSentNotice') }}
              </p>
            </div>
          </div>

          <!-- Downstream User API Keys (Strictly Masked) -->
          <div class="surface-card overflow-hidden">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default px-3.5 py-2.5">
              <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.apiKeysTitle') }}</h4>
            </div>
            <div v-if="!isSubsiteReadOnly && userApiKeySelection.selectedCount.value > 0" class="px-3.5 pt-3">
              <SubsiteBatchBar
                :count="userApiKeySelection.selectedCount.value"
                @clear="userApiKeySelection.clear"
              >
                <UButton
                  size="xs"
                  color="error"
                  variant="subtle"
                  icon="i-kubai-ban"
                  :loading="batchRunningUserKeys"
                  :label="t('subsiteAdmin.batch.disableSelectedKeys')"
                  data-testid="user-keys-batch-disable"
                  @click="batchDisableUserKeysConfirmOpen = true"
                />
              </SubsiteBatchBar>
            </div>
            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="userApiKeyColumns"
                :data="managingUserKeys"
                :loading="managingUserKeysLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="userApiKeySelection.selectedIds.value"
                row-key="id"
                @update:selected-keys="(keys) => userApiKeySelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-name="{ row }">
                  <div class="min-w-0 max-w-[14rem] space-y-1">
                    <div class="flex min-w-0 items-center gap-1 font-medium text-highlighted">
                      <span class="min-w-0 truncate" :title="row.name">{{ row.name }}</span>
                      <button
                        type="button"
                        class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.name')"
                        :data-testid="`copy-user-key-name-${row.id}`"
                        @click.stop="copyValue(row.name)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                    </div>
                    <div class="flex min-w-0 items-center gap-1">
                      <code
                        class="min-w-0 max-w-[10.5rem] truncate rounded-md bg-elevated px-1.5 py-0.5 font-mono text-xs text-default ring-1 ring-inset ring-default"
                        :title="row.key_masked || row.key_prefix"
                      >{{ row.key_masked || row.key_prefix }}</code>
                      <button
                        v-if="row.key_masked || row.key_prefix"
                        type="button"
                        class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.button')"
                        :data-testid="`copy-user-key-masked-${row.id}`"
                        @click.stop="copyValue(row.key_masked || row.key_prefix)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                    </div>
                  </div>
                </template>

                <template #cell-status="{ row }">
                  <div class="min-w-0 space-y-1">
                    <div class="flex flex-wrap items-center gap-1">
                      <UBadge :color="apiKeyStatusColor(row.status)" variant="subtle" size="xs" class="whitespace-nowrap">
                        {{ apiKeyStatusLabel(row.status) }}
                      </UBadge>
                      <UBadge
                        v-if="row.status === 'disabled' && !row.can_restore"
                        color="warning"
                        variant="subtle"
                        size="xs"
                        icon="i-kubai-lock"
                        class="whitespace-nowrap"
                        :title="restoreBlockedReasonTooltip(row)"
                        :data-testid="`user-key-locked-badge-${row.id}`"
                      >
                        {{ t('subsiteAdmin.users.restoreKeyPlatformLockedBadge') }}
                      </UBadge>
                    </div>
                    <p
                      v-if="row.status === 'disabled' && row.disable_reason?.trim()"
                      class="inline-flex max-w-[15rem] items-start gap-1 rounded-md bg-rose-50/90 px-2 py-0.5 text-[11px] leading-snug text-rose-800 ring-1 ring-inset ring-rose-200 whitespace-normal break-words dark:bg-rose-500/10 dark:text-rose-200 dark:ring-rose-500/30"
                      :title="row.disable_reason.trim()"
                      :data-testid="`user-key-disable-reason-${row.id}`"
                    >
                      <UIcon name="i-kubai-ban" class="mt-0.5 size-3 shrink-0" aria-hidden="true" />
                      <span class="min-w-0 whitespace-normal break-words">{{ row.disable_reason.trim() }}</span>
                    </p>
                  </div>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-0.5">
                    <AdminRowAction
                      v-if="row.status === 'active'"
                      :label="t('subsiteAdmin.users.disableKeyButton')"
                      icon="ban"
                      tone="danger"
                      :disabled="isSubsiteReadOnly"
                      :data-testid="`disable-user-key-${row.id}`"
                      @click="pendingDisableKey = row"
                    />
                    <AdminRowAction
                      v-else-if="row.status === 'disabled'"
                      :label="row.can_restore ? t('subsiteAdmin.users.restoreKeyButton') : restoreBlockedReasonTooltip(row)"
                      tone="success"
                      :disabled="isSubsiteReadOnly || !row.can_restore"
                      :data-testid="`restore-user-key-${row.id}`"
                      @click="requestRestoreUserApiKey(row)"
                    >
                      <template #icon>
                        <UIcon
                          :name="row.can_restore ? 'i-kubai-rotate-ccw' : 'i-kubai-lock'"
                          class="size-4"
                          aria-hidden="true"
                        />
                      </template>
                    </AdminRowAction>
                  </div>
                </template>

                <template #empty>
                  <EmptyState icon="i-kubai-key-round" :title="t('subsiteAdmin.users.apiKeysEmpty')" />
                </template>
              </DataTable>
            </div>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="closeManageUserModal" />
        </div>
      </template>
    </BaseDialog>

    <!-- Confirm Dialogs -->
    <ConfirmDialog
      :show="Boolean(pendingDeleteDomain)"
      :title="t('subsiteAdmin.domains.deleteTitle')"
      :message="pendingDeleteDomain ? t('subsiteAdmin.domains.deleteConfirm', { domain: pendingDeleteDomain.domain }) : ''"
      :danger="true"
      @confirm="confirmDeleteDomain"
      @cancel="pendingDeleteDomain = null"
    />

    <ConfirmDialog
      :show="confirmDisableUserOpen"
      :title="t('subsiteAdmin.users.disableUser')"
      :message="managingUser ? t('subsiteAdmin.users.disableUserConfirm', { email: managingUser.email }) : ''"
      :danger="true"
      @confirm="confirmToggleUserStatus('disabled')"
      @cancel="confirmDisableUserOpen = false"
    />

    <SubsiteDisableKeyDialog
      :show="Boolean(pendingDisableKey)"
      :api-key="pendingDisableKey"
      :submitting="disablingUserKey"
      @confirm="confirmDisableUserApiKey"
      @cancel="pendingDisableKey = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingRestoreKey)"
      :title="t('subsiteAdmin.users.restoreKeyConfirmTitle')"
      :message="pendingRestoreKey ? t('subsiteAdmin.users.restoreKeyConfirm', { masked: pendingRestoreKey.key_masked || pendingRestoreKey.key_prefix }) : ''"
      @confirm="confirmRestoreUserApiKey"
      @cancel="pendingRestoreKey = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingBulkGroupsPayload)"
      :title="t('subsiteAdmin.pricing.quickSetup.confirmTitle')"
      :message="pendingBulkGroupsMessage"
      @confirm="confirmQuickApplyGroups"
      @cancel="pendingBulkGroupsPayload = null"
    />

    <!-- Batch Operation Modals & Confirmations -->
    <BaseDialog
      :show="usersBatchDisableDialogOpen"
      width="normal"
      :title="t('subsiteAdmin.batch.confirmDisableTitle')"
      @close="usersBatchDisableDialogOpen = false"
    >
      <form id="subsite-users-batch-disable-form" class="space-y-4" @submit.prevent="confirmUsersBatchDisable">
        <p class="text-sm text-default">
          {{ t('subsiteAdmin.batch.confirmDisableMessage', { count: userSelection.selectedCount.value }) }}
        </p>
        <UFormField :label="t('subsiteAdmin.batch.disableReasonLabel')">
          <UInput
            v-model.trim="usersBatchDisableReason"
            class="w-full"
            maxlength="240"
            :placeholder="t('subsiteAdmin.batch.disableReasonPlaceholder')"
            data-testid="users-batch-disable-reason"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="usersBatchDisableDialogOpen = false" />
          <UButton
            type="submit"
            form="subsite-users-batch-disable-form"
            color="error"
            :loading="batchRunningUsers"
            :label="t('subsiteAdmin.batch.disable')"
            data-testid="users-batch-disable-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <BaseDialog
      :show="usersBatchGroupsDialogOpen"
      width="normal"
      :title="t('subsiteAdmin.batch.setAllowedGroupsTitle')"
      :help="t('subsiteAdmin.batch.setAllowedGroupsHint', { count: userSelection.selectedCount.value })"
      help-width-class="w-72"
      @close="usersBatchGroupsDialogOpen = false"
    >
      <form id="subsite-users-batch-groups-form" class="space-y-3" @submit.prevent="confirmUsersBatchAllowedGroups">
        <div
          v-if="usersBatchGroupsLoadError"
          class="flex items-center justify-between gap-2 rounded-lg border border-error/30 bg-error/5 px-3 py-2 text-xs text-error"
          data-testid="users-batch-groups-load-error"
        >
          <span>{{ t('common.unknownError') }}</span>
          <UButton
            size="xs"
            color="error"
            variant="soft"
            :label="t('common.tryAgain')"
            data-testid="users-batch-groups-retry"
            @click="reloadUsersBatchGroupsOptions"
          />
        </div>
        <UFormField :label="t('subsiteAdmin.users.allowedGroupsLabel')">
          <Select
            v-model="usersBatchAllowedGroups"
            multiple
            :disabled="usersBatchGroupsLoading || !usersBatchGroupsReady"
            :options="assignableGroupSelectOptions"
            :placeholder="t('subsiteAdmin.batch.setAllowedGroupsPlaceholder')"
            data-testid="users-batch-allowed-groups-select"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeUsersBatchGroupsDialog" />
          <UButton
            type="submit"
            form="subsite-users-batch-groups-form"
            color="primary"
            :loading="batchRunningUsers || usersBatchGroupsLoading"
            :disabled="batchRunningUsers || usersBatchGroupsLoading || !usersBatchGroupsReady"
            :label="t('common.confirm')"
            data-testid="users-batch-groups-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="usersBatchEnableConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmEnableTitle')"
      :message="t('subsiteAdmin.batch.confirmEnableMessage', { count: userSelection.selectedCount.value })"
      @confirm="confirmUsersBatchEnable"
      @cancel="usersBatchEnableConfirmOpen = false"
    />

    <ConfirmDialog
      :show="batchDisableUserKeysConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmDisableApiKeysTitle')"
      :message="t('subsiteAdmin.batch.confirmDisableApiKeysMessage', { count: userApiKeySelection.selectedCount.value })"
      :danger="true"
      @confirm="confirmBatchDisableUserApiKeys"
      @cancel="batchDisableUserKeysConfirmOpen = false"
    />

    <SubsiteClawbackDialog
      v-if="hasOpenedClawbackModal || clawbackModalOpen"
      :show="clawbackModalOpen"
      :user="clawbackTargetUser"
      :read-only="isSubsiteReadOnly"
      @close="closeClawbackModal"
      @completed="handleClawbackCompleted"
    />

    <SubsiteDisableUserDialog
      v-if="disableUserDialogOpen"
      :show="disableUserDialogOpen"
      :user="disableDialogTargetUser"
      :selected-ids="disableDialogBatchIds"
      :read-only="isSubsiteReadOnly"
      @close="closeDisableUserDialog"
      @completed="handleDisableUserCompleted"
    />

    <SubsiteBalanceFreezeDialog
      v-if="balanceFreezeDialogOpen"
      :show="balanceFreezeDialogOpen"
      :user="balanceFreezeTargetUser"
      :selected-ids="balanceFreezeBatchIds"
      :target-disabled="balanceFreezeTargetDisabled"
      :read-only="isSubsiteReadOnly"
      @close="closeBalanceFreezeDialog"
      @completed="handleBalanceFreezeCompleted"
    />

    <SubsiteCreateUserModal
      v-if="createUserModalOpen"
      :show="createUserModalOpen"
      :read-only="isSubsiteReadOnly"
      @close="closeCreateUserModal"
      @created="handleCreateUserCompleted"
    />

    <SubsiteDeleteUserDialog
      :show="Boolean(pendingSoftDeleteUser) || pendingBatchSoftDeleteUsers.length > 0"
      :user="pendingSoftDeleteUser"
      :users="pendingBatchSoftDeleteUsers"
      @close="closeSoftDeleteUserDialog"
      @deleted="handleSoftDeleteUserCompleted"
      @batch-deleted="handleBatchSoftDeleteUsersCompleted"
    />

    <SubsiteChannelStatusSortModal
      :show="channelStatusSortModalOpen"
      :read-only="isSubsiteReadOnly"
      @close="channelStatusSortModalOpen = false"
      @saved="handleChannelStatusSortSaved"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { useMediaQuery } from '@vueuse/core'
import AppLayout from '@/components/layout/AppLayout.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import { NAVBAR_ACTIONS_QUERY } from '@/components/layout/dashboardFrame'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteAutoSyncRuleBar from '@/components/user/subsite/SubsiteAutoSyncRuleBar.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import SubsiteChannelStatusSortModal from '@/components/user/subsite/SubsiteChannelStatusSortModal.vue'
import SubsiteDeleteUserDialog from '@/components/user/subsite/SubsiteDeleteUserDialog.vue'
import SubsiteDisableKeyDialog from '@/components/user/subsite/SubsiteDisableKeyDialog.vue'
import SubsiteDisplayPreferencesCard from '@/components/user/subsite/SubsiteDisplayPreferencesCard.vue'
import SubsiteGroupSortModal from '@/components/user/subsite/SubsiteGroupSortModal.vue'
import SubsiteGroupToggleHistoryModal from '@/components/user/subsite/SubsiteGroupToggleHistoryModal.vue'
import SubsiteProfitTrendCard from '@/components/user/subsite/SubsiteProfitTrendCard.vue'
import SubsiteOverviewSelfOperatedCard, {
  type SubsiteSelfOperatedAccountJumpPreset,
} from '@/components/user/subsite/SubsiteOverviewSelfOperatedCard.vue'
import type { SubsiteClawbackCompletedEvent } from '@/components/user/subsite/SubsiteClawbackDialog.vue'
import type SubsiteAffiliatePanelType from '@/components/user/subsite/SubsiteAffiliatePanel.vue'
import type SubsiteAnnouncementsPanelType from '@/components/user/subsite/SubsiteAnnouncementsPanel.vue'
import type SubsiteBonusCodesPanelType from '@/components/user/subsite/SubsiteBonusCodesPanel.vue'
import type SubsiteOrdersPanelType from '@/components/user/subsite/SubsiteOrdersPanel.vue'
import type SubsiteOverviewChartsType from '@/components/user/subsite/SubsiteOverviewCharts.vue'
import type SubsiteRedeemCodesPanelType from '@/components/user/subsite/SubsiteRedeemCodesPanel.vue'
import type SubsiteSecurityPanelType from '@/components/user/subsite/SubsiteSecurityPanel.vue'
import type SubsiteSelfOperatedPanelType from '@/components/user/subsite/SubsiteSelfOperatedPanel.vue'
import type SubsiteTicketsPanelType from '@/components/user/subsite/SubsiteTicketsPanel.vue'
import type SubsiteUsagePanelType from '@/components/user/subsite/SubsiteUsagePanel.vue'
import type SubsiteWithdrawalsPanelType from '@/components/user/subsite/SubsiteWithdrawalsPanel.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'

const SubsiteOverviewCharts = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteOverviewCharts.vue'),
)
const SubsiteAffiliatePanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteAffiliatePanel.vue'),
)
const SubsiteAnnouncementsPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteAnnouncementsPanel.vue'),
)
const SubsiteBonusCodesPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteBonusCodesPanel.vue'),
)
const SubsiteOrdersPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteOrdersPanel.vue'),
)
const SubsiteRedeemCodesPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteRedeemCodesPanel.vue'),
)
const SubsiteSecurityPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteSecurityPanel.vue'),
)
const SubsiteSelfOperatedPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteSelfOperatedPanel.vue'),
)
const SubsiteTicketsPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteTicketsPanel.vue'),
)
const SubsiteUsagePanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteUsagePanel.vue'),
)
const SubsiteWithdrawalsPanel = defineAsyncComponent(
  () => import('@/components/user/subsite/SubsiteWithdrawalsPanel.vue'),
)

const subsiteClawbackDialog = defineAsyncModal(
  () => import('@/components/user/subsite/SubsiteClawbackDialog.vue'),
  { name: 'SubsiteClawbackDialog', width: 'wide' },
)
const SubsiteClawbackDialog = subsiteClawbackDialog.component
const subsiteDisableUserDialog = defineAsyncModal(
  () => import('@/components/user/subsite/SubsiteDisableUserDialog.vue'),
  { name: 'SubsiteDisableUserDialog', width: 'normal' },
)
const SubsiteDisableUserDialog = subsiteDisableUserDialog.component
const subsiteBalanceFreezeDialog = defineAsyncModal(
  () => import('@/components/user/subsite/SubsiteBalanceFreezeDialog.vue'),
  { name: 'SubsiteBalanceFreezeDialog', width: 'normal' },
)
const SubsiteBalanceFreezeDialog = subsiteBalanceFreezeDialog.component
const subsiteCreateUserModal = defineAsyncModal(
  () => import('@/components/user/subsite/SubsiteCreateUserModal.vue'),
  { name: 'SubsiteCreateUserModal', width: 'normal' },
)
const SubsiteCreateUserModal = subsiteCreateUserModal.component
const idleSubsiteUserModalsPrewarm = useIdleModalPrewarm([
  subsiteClawbackDialog,
  subsiteDisableUserDialog,
  subsiteBalanceFreezeDialog,
  subsiteCreateUserModal,
])
import SubsiteDomainGuidePanel from '@/components/user/subsite/SubsiteDomainGuidePanel.vue'
import SubsiteDomainTroubleshootCard from '@/components/user/subsite/SubsiteDomainTroubleshootCard.vue'
import SubsiteWildcardDomainCard from '@/components/user/subsite/SubsiteWildcardDomainCard.vue'
import SubsiteUserFundingBreakdownCell from '@/components/user/subsite/SubsiteUserFundingBreakdownCell.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import type { Column } from '@/components/common/types'
import { useAppStore, useAuthStore } from '@/stores'
import { useClipboard } from '@/composables/useClipboard'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useScrollFadeMask } from '@/composables/useScrollFadeMask'
import { useTableSelection } from '@/composables/useTableSelection'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { extractApiErrorCode } from '@/utils/apiError'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'
import { splitFormattedDateTime } from '@/utils/format'
import {
  subsiteAdminAPI,
  type BatchSubsiteGroupItem,
  type ResetSubsiteUserPasswordResponse,
  type SubsiteAssignableGroup,
  type SubsiteAuditLogItem,
  type SubsiteBrandConfig,
  type SubsiteCommissionLedgerItem,
  type SubsiteDisplayPreferences,
  type SubsiteDomain,
  type SubsiteDomainCNAMECheckResult,
  type SubsiteDownstreamUser,
  type SubsiteDownstreamUserApiKey,
  type SubsiteGroupAutoSyncRule,
  type SubsiteGroupConfig,
  type SubsiteOverview,
  type SubsiteRedeemCode,
  type SubsiteUserSortBy,
  type UpdateSubsiteGroupAutoSyncRuleRequest,
  type UpdateSubsiteGroupRequest,
} from '@/api/subsiteAdmin'
import {
  cleanSubsiteDomainCandidate,
  defaultDnsHostModeForProvider,
  domainNeedsOnboardingWizard,
  domainWizardStepForState,
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteDnsHost,
  formatSubsiteDomainCertError,
  formatSubsiteRate,
  formatSubsiteRelativeTime,
  formatSubsiteSoftDeleteBlockReasons,
  formatSubsiteUsd,
  isForbiddenSvgUrl,
  isSubsiteApexDomain,
  localizeSubsiteDomainError,
  normalizeAndValidateSubsiteDomain,
  sanitizeSubsiteLogoUrl,
  validateSubsiteContactInput,
  subsiteCertStatusColor,
  subsiteCommissionSourceTypeColor,
  subsiteCommissionStatusColor,
  subsiteDomainStatusColor,
  subsiteLedgerAmountTone,
  subsiteStatusColor,
  SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES,
  suggestSubsiteSubdomain,
  summarizeAuditDetail,
  toGroupPlatform,
  type SubsiteDnsHostMode,
  type SubsiteDnsProvider,
  type UiBadgeColor,
} from '@/utils/subsiteFormat'
import {
  getDefaultImagePreviewPrice,
  supportsImagePricingPlatform,
} from '@/views/admin/groupsImagePricing'

type MainTab = 'overview' | 'domains' | 'brand' | 'pricing' | 'selfOperated' | 'affiliate' | 'users' | 'usage' | 'tickets' | 'finance' | 'security'
type FinanceSubtab = 'codesAndTransfer' | 'withdrawals' | 'bonusCodes' | 'ledger' | 'orders' | 'audit'
type PeriodKey = 'today' | 'd7' | 'd30'

const { t, te } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()
let route: ReturnType<typeof useRoute> | null = null
try {
  route = useRoute()
} catch {
  route = null
}

function translateOptional(key: string, fallback: string): string {
  if (typeof te === 'function' && !te(key)) {
    return fallback
  }
  const translated = t(key)
  return translated === key ? fallback : translated
}

function safeDomainHttpsHref(domain: string | null | undefined): string {
  const normalized = normalizeAndValidateSubsiteDomain(domain || '')
  return normalized ? `https://${normalized}` : ''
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

function apiKeyStatusLabel(status: string | null | undefined): string {
  const raw = (status || '').trim()
  if (!raw) return '—'
  return translateOptional(`subsiteAdmin.users.apiKeyStatus.${raw.toLowerCase()}`, raw)
}

function apiKeyStatusColor(status: string | null | undefined): UiBadgeColor {
  switch ((status || '').trim().toLowerCase()) {
    case 'active':
      return 'success'
    case 'disabled':
    case 'expired':
    case 'quota_exhausted':
      return 'error'
    default:
      return 'neutral'
  }
}

// ==================== Top-level State ====================
const activeTab = ref<MainTab>('overview')
const financeSubtab = ref<FinanceSubtab>('codesAndTransfer')
const lastGeneratedRedeemCodes = ref<SubsiteRedeemCode[]>([])
const isDesktopViewport = useMediaQuery('(min-width: 768px)')
const isWideNavbar = useMediaQuery(NAVBAR_ACTIONS_QUERY)
const tabsScrollRef = ref<HTMLElement | null>(null)
const {
  fadeAttrs: mainTabsFadeAttrs,
  fadeMaskStyle: mainTabsFadeMaskStyle,
  scrollActiveIntoView: scrollMainTabIntoView,
} = useScrollFadeMask(tabsScrollRef)
const financeSubtabsScrollRef = ref<HTMLElement | null>(null)
const {
  fadeAttrs: financeSubtabsFadeAttrs,
  fadeMaskStyle: financeSubtabsFadeMaskStyle,
  scrollActiveIntoView: scrollFinanceSubtabIntoView,
} = useScrollFadeMask(financeSubtabsScrollRef)
const mobileNavOpen = ref(false)
const SUBSITE_ADMIN_OVERVIEW_CACHE_KEY = 'user:subsite-admin:overview'
const cachedOverview = getViewCache<SubsiteOverview>(SUBSITE_ADMIN_OVERVIEW_CACHE_KEY)

const initialLoading = ref(!cachedOverview)
const refreshingCurrentTab = ref(false)
const notOwnerError = ref(false)
const loadError = ref('')
const overview = ref<SubsiteOverview | null>(cachedOverview ?? null)
const showInitialSkeleton = useDelayedLoading(initialLoading, {
  delayMs: 180,
  hasData: () => overview.value !== null,
})
const isSubsiteReadOnly = computed(() => {
  const st = overview.value?.subsite?.status
  return st === 'suspended' || st === 'closed'
})
const overviewChartsRef = ref<InstanceType<typeof SubsiteOverviewChartsType> | null>(null)
const announcementsPanelRef = ref<InstanceType<typeof SubsiteAnnouncementsPanelType> | null>(null)
const selfOperatedPanelRef = ref<InstanceType<typeof SubsiteSelfOperatedPanelType> | null>(null)
const affiliatePanelRef = ref<InstanceType<typeof SubsiteAffiliatePanelType> | null>(null)
const ticketsPanelRef = ref<InstanceType<typeof SubsiteTicketsPanelType> | null>(null)
const redeemCodesPanelRef = ref<InstanceType<typeof SubsiteRedeemCodesPanelType> | null>(null)
const withdrawalsPanelRef = ref<InstanceType<typeof SubsiteWithdrawalsPanelType> | null>(null)
const bonusCodesPanelRef = ref<InstanceType<typeof SubsiteBonusCodesPanelType> | null>(null)
const ordersPanelRef = ref<InstanceType<typeof SubsiteOrdersPanelType> | null>(null)
const usagePanelRef = ref<InstanceType<typeof SubsiteUsagePanelType> | null>(null)
const securityPanelRef = ref<InstanceType<typeof SubsiteSecurityPanelType> | null>(null)
const mountedTabs = reactive<Record<MainTab, boolean>>({
  overview: true,
  domains: false,
  brand: false,
  pricing: false,
  selfOperated: false,
  affiliate: false,
  users: false,
  usage: false,
  tickets: false,
  finance: false,
  security: false,
})
const pendingUsageFilterUser = ref<{ id: number; label?: string } | null>(null)
const pendingSelfOperatedTarget = ref<{
  subtab: 'groups' | 'accounts'
  filter?: SubsiteSelfOperatedAccountJumpPreset
} | null>(null)
const pendingOrdersSearch = ref<string | null>(null)
const pendingRedeemCodesReload = ref(false)
const pendingAnnouncementsLoadMode = ref<'ensure' | 'force' | null>(null)
const pendingTicketCreateDraft = ref<{ subject: string; content: string } | null>(null)
const selectedPeriod = ref<PeriodKey>('d7')

function selectMobileSection(tab: MainTab) {
  activeTab.value = tab
  mobileNavOpen.value = false
}

const tabItems = computed(() => [
  { label: t('subsiteAdmin.tabs.overview'), value: 'overview', icon: 'i-kubai-layout-dashboard' },
  { label: t('subsiteAdmin.tabs.domains'), value: 'domains', icon: 'i-kubai-globe' },
  { label: t('subsiteAdmin.tabs.brand'), value: 'brand', icon: 'i-kubai-palette' },
  { label: t('subsiteAdmin.tabs.pricing'), value: 'pricing', icon: 'i-kubai-percent' },
  { label: t('subsiteAdmin.tabs.selfOperated'), value: 'selfOperated', icon: 'i-kubai-server' },
  { label: t('subsiteAdmin.tabs.affiliate'), value: 'affiliate', icon: 'i-kubai-user-plus' },
  { label: t('subsiteAdmin.tabs.users'), value: 'users', icon: 'i-kubai-users' },
  { label: t('subsiteAdmin.tabs.usage'), value: 'usage', icon: 'i-kubai-activity' },
  { label: t('subsiteAdmin.tabs.tickets'), value: 'tickets', icon: 'i-kubai-message-circle' },
  { label: t('subsiteAdmin.tabs.finance'), value: 'finance', icon: 'i-kubai-receipt' },
  { label: t('subsiteAdmin.tabs.security'), value: 'security', icon: 'i-kubai-shield-check' },
])

const financeSubtabs = computed(() => [
  { value: 'codesAndTransfer' as const, label: t('subsiteAdmin.finance.subtabs.codesAndTransfer') },
  { value: 'withdrawals' as const, label: t('subsiteAdmin.finance.subtabs.withdrawals') },
  { value: 'bonusCodes' as const, label: t('subsiteAdmin.finance.subtabs.bonusCodes') },
  { value: 'ledger' as const, label: t('subsiteAdmin.finance.subtabs.ledger') },
  { value: 'orders' as const, label: t('subsiteAdmin.finance.subtabs.orders') },
  { value: 'audit' as const, label: t('subsiteAdmin.finance.subtabs.audit') },
])

// ==================== Table Columns ====================
const domainColumns = computed<Column[]>(() => [
  { key: 'domain', label: t('subsiteAdmin.domains.columns.domain') },
  { key: 'dnsRecord', label: t('subsiteAdmin.domains.columns.dnsRecord') },
  { key: 'status', label: t('subsiteAdmin.domains.columns.status') },
  { key: 'cert_status', label: t('subsiteAdmin.domains.columns.certStatus') },
  { key: 'actions', label: t('subsiteAdmin.domains.columns.actions'), class: 'text-right' },
])

const groupColumns = computed<Column[]>(() => [
  { key: 'group', label: t('subsiteAdmin.pricing.columns.group') },
  { key: 'display_name', label: t('subsiteAdmin.pricing.columns.displayName') },
  { key: 'floor_rate', label: t('subsiteAdmin.pricing.columns.floorRate'), class: 'text-right' },
  { key: 'rate_multiplier', label: t('subsiteAdmin.pricing.columns.subsiteRate'), class: 'text-right' },
  { key: 'spread', label: t('subsiteAdmin.pricing.columns.spread'), class: 'text-right' },
  { key: 'status', label: t('subsiteAdmin.pricing.columns.status') },
  { key: 'actions', label: t('subsiteAdmin.pricing.columns.actions'), class: 'text-right' },
])

const userColumns = computed<Column[]>(() => [
  { key: 'user', label: t('subsiteAdmin.users.columns.user'), sortable: true },
  { key: 'status', label: t('subsiteAdmin.users.columns.status'), sortable: true },
  { key: 'note', label: t('subsiteAdmin.users.columns.note') },
  { key: 'balance', label: t('subsiteAdmin.users.columns.balance'), class: 'text-right', sortable: true },
  { key: 'funding_breakdown', label: t('subsiteAdmin.users.columns.funded'), class: 'text-right', sortable: true },
  { key: 'total_spent', label: t('subsiteAdmin.users.columns.spent'), class: 'text-right', sortable: true },
  { key: 'groups', label: t('subsiteAdmin.users.columns.groups') },
  { key: 'last_active_at', label: t('subsiteAdmin.users.columns.lastActiveAt'), sortable: true },
  { key: 'created_at', label: t('subsiteAdmin.users.columns.joinedAt'), sortable: true },
  { key: 'actions', label: t('subsiteAdmin.users.columns.actions'), class: 'text-right' },
])

const userApiKeyColumns = computed<Column[]>(() => [
  { key: 'name', label: t('common.name') },
  { key: 'status', label: t('common.status') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

const ledgerColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('subsiteAdmin.finance.ledgerColumns.time') },
  { key: 'source_type', label: t('subsiteAdmin.finance.ledgerColumns.sourceType') },
  { key: 'source_ref_id', label: t('subsiteAdmin.finance.ledgerColumns.ref') },
  { key: 'user', label: t('subsiteAdmin.finance.ledgerColumns.user') },
  { key: 'billed_amount', label: t('subsiteAdmin.finance.ledgerColumns.billed'), class: 'text-right' },
  { key: 'platform_cost', label: t('subsiteAdmin.finance.ledgerColumns.platformCost'), class: 'text-right' },
  { key: 'spread_amount', label: t('subsiteAdmin.finance.ledgerColumns.spread'), class: 'text-right' },
  { key: 'status', label: t('subsiteAdmin.finance.ledgerColumns.status') },
  { key: 'thaw_at', label: t('subsiteAdmin.finance.ledgerColumns.thawAt') },
])

const auditColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('subsiteAdmin.finance.auditColumns.time') },
  { key: 'action', label: t('subsiteAdmin.finance.auditColumns.action') },
  { key: 'target', label: t('subsiteAdmin.finance.auditColumns.target') },
  { key: 'ip', label: t('subsiteAdmin.finance.auditColumns.ip') },
  { key: 'detail', label: t('subsiteAdmin.finance.auditColumns.detail') },
])

// ==================== Commission Transfer ====================
const transferCommissionOpen = ref(false)
const transferCommissionAmount = ref<number>(0)
const transferringCommission = ref(false)

function openTransferCommissionModal() {
  transferCommissionAmount.value = Number((overview.value?.wallet.available_commission ?? 0).toFixed(4))
  transferCommissionOpen.value = true
}

function openWithdrawalsSubtab() {
  if (activeTab.value !== 'finance') {
    financeSubtab.value = 'withdrawals'
    activeTab.value = 'finance'
    return
  }
  void switchFinanceSubtab('withdrawals')
}

async function handleTransferCommission() {
  const available = overview.value?.wallet.available_commission ?? 0
  if (!Number.isFinite(transferCommissionAmount.value) || transferCommissionAmount.value <= 0 || transferCommissionAmount.value > available + 1e-6) {
    appStore.showError(t('subsiteAdmin.overview.invalidTransferAmount'))
    return
  }
  transferringCommission.value = true
  try {
    const res = await subsiteAdminAPI.transferCommissionToBalance({ amount: transferCommissionAmount.value })
    transferCommissionOpen.value = false
    appStore.showSuccess(t('subsiteAdmin.overview.transferSuccess', { amount: formatSubsiteUsd(res.transferred_amount, 4) }))
    await loadOverview()
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    transferringCommission.value = false
  }
}

// ==================== Onboarding Checklist ====================
const onboardingDismissed = ref(false)
const onboardingLinkShared = ref(false)

function readLocalStorageFlag(key: string): boolean {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

function writeLocalStorageFlag(key: string, val: boolean) {
  try {
    if (typeof localStorage === 'undefined') return
    if (val) localStorage.setItem(key, '1')
    else localStorage.removeItem(key)
  } catch {
    // ignore storage errors
  }
}

function hydrateOnboardingFlags(subsiteId: number) {
  onboardingDismissed.value = readLocalStorageFlag(`subsite_onboarding_dismissed:${subsiteId}`)
  onboardingLinkShared.value = readLocalStorageFlag(`subsite_onboarding_shared:${subsiteId}`)
}

const onboardingShareUrl = computed(() => {
  const activeDom = domains.value.find((d) => d.status === 'active' && d.is_primary)?.domain
    || domains.value.find((d) => d.status === 'active')?.domain
    || overview.value?.primary_domain
    || ''
  return safeDomainHttpsHref(activeDom)
})

const onboardingSteps = computed(() => {
  const ov = overview.value
  const domainDone = Boolean(ov?.primary_domain) || domains.value.some((d) => d.status === 'active')
  const brandDone = Boolean(
    ov?.subsite.site_name?.trim() &&
      (ov.subsite.site_subtitle?.trim() ||
        ov.subsite.logo_url?.trim() ||
        ov.subsite.contact_url?.trim() ||
        ov.subsite.footer_text?.trim()),
  )
  const pricingDone = (ov?.active_groups_count ?? 0) > 0 || groups.value.some((g) => g.enabled)
  const shareDone = Boolean(domainDone && onboardingLinkShared.value)
  return [
    { key: 'domains' as const, label: t('subsiteAdmin.overview.onboarding.step1'), done: domainDone },
    { key: 'brand' as const, label: t('subsiteAdmin.overview.onboarding.step2'), done: brandDone },
    { key: 'pricing' as const, label: t('subsiteAdmin.overview.onboarding.step3'), done: pricingDone },
    { key: 'share' as const, label: t('subsiteAdmin.overview.onboarding.step4'), done: shareDone },
  ]
})

const onboardingDoneCount = computed(() => onboardingSteps.value.filter((s) => s.done).length)
const showOnboardingChecklist = computed(
  () => Boolean(overview.value) && !onboardingDismissed.value && onboardingDoneCount.value < onboardingSteps.value.length,
)

function handleOnboardingStepClick(stepKey: 'domains' | 'brand' | 'pricing' | 'share') {
  if (stepKey === 'domains') activeTab.value = 'domains'
  else if (stepKey === 'brand') activeTab.value = 'brand'
  else if (stepKey === 'pricing') activeTab.value = 'pricing'
  else if (onboardingShareUrl.value) copyOnboardingShareLink()
  else activeTab.value = 'domains'
}

function copyOnboardingShareLink() {
  if (!onboardingShareUrl.value) return
  void copyToClipboard(onboardingShareUrl.value, t('subsiteAdmin.overview.onboarding.linkCopied'))
  onboardingLinkShared.value = true
  if (overview.value?.subsite.id) {
    writeLocalStorageFlag(`subsite_onboarding_shared:${overview.value.subsite.id}`, true)
  }
}

function dismissOnboardingChecklist() {
  onboardingDismissed.value = true
  if (overview.value?.subsite.id) {
    writeLocalStorageFlag(`subsite_onboarding_dismissed:${overview.value.subsite.id}`, true)
  }
}

// ==================== Domains & Guided Wizard ====================
interface SubsiteDomainDraft {
  version: 1
  domain: string
  provider: SubsiteDnsProvider
  is_primary: boolean
  step: 1 | 2 | 3
  activeDomainId: number | null
  updatedAt: number
}

const domains = ref<SubsiteDomain[]>([])
const domainsLoading = ref(false)
const domainsLoaded = ref(false)
const domainCnameTarget = ref('')
const wildcardBaseDomains = ref<string[]>([])
const wildcardMaxPerSubsite = ref(1)
const wildcardUsedCount = ref(0)
const claimingWildcardDomain = ref(false)
const wildcardClaimError = ref('')
const settingPrimaryDomainId = ref<number | null>(null)
const wildcardCardRef = ref<{ resetPrefix: () => void } | null>(null)
const newDomainInput = ref('')
const newDomainPrimary = ref(false)
const wizardStep = ref<1 | 2 | 3>(1)
const wizardProvider = ref<SubsiteDnsProvider>('cloudflare')
const dnsHostMode = ref<SubsiteDnsHostMode>('full')
const activeWizardDomainId = ref<number | null>(null)
const pendingDraftBanner = ref<SubsiteDomainDraft | null>(null)
const hydratingDraft = ref(false)
const addingDomain = ref(false)
const verifyingDomainId = ref<number | null>(null)
const checkingCnameDomainId = ref<number | null>(null)
const checkingHttpsDomainId = ref<number | null>(null)
const cnameCheckResults = reactive<Record<number, SubsiteDomainCNAMECheckResult>>({})
const verifyFailureMessages = reactive<Record<number, string>>({})
const expandedDnsDomainIds = ref<number[]>([])
const copiedFieldKey = ref<string | null>(null)
let copiedFieldTimer: ReturnType<typeof setTimeout> | null = null
const domainWizardCardRef = ref<HTMLElement | null>(null)
const domainFaqRef = ref<HTMLElement | null>(null)
const wizardCardHighlighted = ref(false)
let wizardHighlightTimer: ReturnType<typeof setTimeout> | null = null
const pendingDeleteDomain = ref<SubsiteDomain | null>(null)

const wizardStepLabels = computed(() => [
  { step: 1 as const, label: t('subsiteAdmin.domains.stepShort1') },
  { step: 2 as const, label: t('subsiteAdmin.domains.stepShort2') },
  { step: 3 as const, label: t('subsiteAdmin.domains.stepShort3') },
])

const domainSummary = computed(() => {
  const list = domains.value
  const live = list.filter((d) => d.status === 'active' && d.cert_status === 'active').length
  const errored = list.filter((d) => d.status === 'active' && d.cert_status === 'error').length
  const attention = list.filter((d) => domainNeedsOnboardingWizard(d)).length
  return {
    total: list.length,
    live,
    errored,
    attention,
  }
})

const erroredCountSource = ref<'overview' | 'domains'>('overview')

const effectiveErroredDomainsCount = computed(() =>
  domainsLoaded.value && erroredCountSource.value === 'domains'
    ? domainSummary.value.errored
    : Math.max(0, Number(overview.value?.errored_domains_count ?? 0)),
)

const cleanedDomainCandidate = computed(() => cleanSubsiteDomainCandidate(newDomainInput.value))
const inputIsApexDomain = computed(() => isSubsiteApexDomain(newDomainInput.value))
const inputSuggestedSubdomain = computed(() => suggestSubsiteSubdomain(newDomainInput.value, 'api'))

function applyCleanedDomainCandidate() {
  if (cleanedDomainCandidate.value) {
    newDomainInput.value = cleanedDomainCandidate.value
  }
}

function switchToSuggestedSubdomain(suggested: string) {
  if (!suggested) return
  hydratingDraft.value = true
  try {
    activeWizardDomainId.value = null
    newDomainInput.value = suggested
    wizardStep.value = 1
    pendingDraftBanner.value = null
  } finally {
    hydratingDraft.value = false
  }
  pulseWizardCardFocus()
}

function scrollToDomainFaq() {
  void nextTick(() => {
    domainFaqRef.value?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
  })
}

let activeDomainsLoad: Promise<void> | null = null
let domainsLoadSeq = 0

async function jumpToFirstErroredDomain() {
  activeTab.value = 'domains'
  if (!domainsLoaded.value || erroredCountSource.value === 'overview') {
    await (activeDomainsLoad || loadDomains())
  }
  const erroredDom = domains.value.find((d) => d.status === 'active' && d.cert_status === 'error')
  if (erroredDom) {
    await nextTick()
    resumeDomainInWizard(erroredDom)
  }
}

function openDomainTroubleshootTicket(dom: SubsiteDomain) {
  const errText = formatSubsiteDomainCertError(dom, t) || verifyFailureMessages[dom.id] || '—'
  const checkRes = cnameCheckResults[dom.id]
  const dnsCheckText = checkRes ? cnameCheckResultTitle(checkRes) : '—'
  const draft = {
    subject: t('subsiteAdmin.domains.troubleshoot.supportTicketSubject', {
      domain: dom.domain,
    }),
    content: t('subsiteAdmin.domains.troubleshoot.supportTicketTemplate', {
      domain: dom.domain,
      status: t(`subsiteAdmin.domains.domainStatus.${dom.status}`),
      certStatus: t(`subsiteAdmin.domains.certStatus.${dom.cert_status}`),
      error: errText,
      target: effectiveWizardCnameTarget(dom) || t('subsiteAdmin.domains.cnameTargetFallback'),
      provider: t(`subsiteAdmin.domains.providers.${wizardProvider.value}`),
      dnsCheck: dnsCheckText,
    }),
  }
  mountedTabs.tickets = true
  if (typeof ticketsPanelRef.value?.openCreateDialog === 'function') {
    ticketsPanelRef.value.openCreateDialog(draft)
  } else {
    pendingTicketCreateDraft.value = draft
  }
}

const dnsProviderOptions = computed(() => [
  {
    value: 'cloudflare' as const,
    label: t('subsiteAdmin.domains.providers.cloudflare'),
    hint: t('subsiteAdmin.domains.providerHints.cloudflare'),
    icon: 'i-kubai-cloud',
  },
  {
    value: 'aliyun' as const,
    label: t('subsiteAdmin.domains.providers.aliyun'),
    hint: t('subsiteAdmin.domains.providerHints.aliyun'),
    icon: 'i-kubai-server',
  },
  {
    value: 'dnspod' as const,
    label: t('subsiteAdmin.domains.providers.dnspod'),
    hint: t('subsiteAdmin.domains.providerHints.dnspod'),
    icon: 'i-kubai-network',
  },
  {
    value: 'other' as const,
    label: t('subsiteAdmin.domains.providers.other'),
    hint: t('subsiteAdmin.domains.providerHints.other'),
    icon: 'i-kubai-globe',
  },
])

const activeWizardDomain = computed(() =>
  activeWizardDomainId.value != null
    ? domains.value.find((d) => d.id === activeWizardDomainId.value) ?? null
    : null,
)

function draftStorageKey(subsiteId: number): string {
  return `subsite_domain_wizard_draft:${subsiteId}`
}

function providerMapStorageKey(subsiteId: number): string {
  return `subsite_domain_provider:${subsiteId}`
}

function readDomainDraft(subsiteId: number): SubsiteDomainDraft | null {
  try {
    if (typeof localStorage === 'undefined') return null
    const raw = localStorage.getItem(draftStorageKey(subsiteId))
    if (!raw) return null
    const parsed = JSON.parse(raw) as {
      version?: number
      domain?: unknown
      provider?: unknown
      is_primary?: unknown
      step?: number
      activeDomainId?: unknown
      updatedAt?: unknown
    }
    if (parsed?.version !== 1) return null
    const provider: SubsiteDnsProvider =
      parsed.provider === 'aliyun' || parsed.provider === 'dnspod' || parsed.provider === 'other'
        ? parsed.provider
        : 'cloudflare'
    const step: 1 | 2 | 3 =
      parsed.step === 4 || parsed.step === 3 ? 3 : parsed.step === 2 ? 2 : 1
    return {
      version: 1,
      domain: typeof parsed.domain === 'string' ? parsed.domain : '',
      provider,
      is_primary: Boolean(parsed.is_primary),
      step,
      activeDomainId: typeof parsed.activeDomainId === 'number' ? parsed.activeDomainId : null,
      updatedAt: typeof parsed.updatedAt === 'number' ? parsed.updatedAt : Date.now(),
    }
  } catch {
    return null
  }
}

function writeDomainDraft(subsiteId: number) {
  try {
    if (typeof localStorage === 'undefined') return
    if (!newDomainInput.value.trim() && activeWizardDomainId.value === null && wizardStep.value === 1) {
      localStorage.removeItem(draftStorageKey(subsiteId))
      return
    }
    const payload: SubsiteDomainDraft = {
      version: 1,
      domain: newDomainInput.value.trim(),
      provider: wizardProvider.value,
      is_primary: newDomainPrimary.value,
      step: wizardStep.value,
      activeDomainId: activeWizardDomainId.value,
      updatedAt: Date.now(),
    }
    localStorage.setItem(draftStorageKey(subsiteId), JSON.stringify(payload))
  } catch {
    // ignore storage errors
  }
}

function clearDomainDraft(subsiteId: number) {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.removeItem(draftStorageKey(subsiteId))
    }
  } catch {
    // ignore
  }
}

function readDomainProviderMap(subsiteId: number): Record<number, SubsiteDnsProvider> {
  try {
    if (typeof localStorage === 'undefined') return {}
    const raw = localStorage.getItem(providerMapStorageKey(subsiteId))
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Record<string, SubsiteDnsProvider>
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

function saveDomainProvider(subsiteId: number, domainId: number, provider: SubsiteDnsProvider) {
  try {
    if (typeof localStorage === 'undefined') return
    const map = readDomainProviderMap(subsiteId)
    map[domainId] = provider
    localStorage.setItem(providerMapStorageKey(subsiteId), JSON.stringify(map))
  } catch {
    // ignore
  }
}

function selectDnsProvider(provider: SubsiteDnsProvider) {
  wizardProvider.value = provider
  dnsHostMode.value = defaultDnsHostModeForProvider(provider)
  if (overview.value?.subsite.id && activeWizardDomainId.value != null) {
    saveDomainProvider(overview.value.subsite.id, activeWizardDomainId.value, provider)
  }
}

function effectiveWizardCnameTarget(dom: SubsiteDomain): string {
  return dom.cname_target || domainCnameTarget.value || ''
}

function isDomainDnsExpanded(domainId: number): boolean {
  return expandedDnsDomainIds.value.includes(domainId)
}

function toggleDomainDnsDetails(domainId: number) {
  if (isDomainDnsExpanded(domainId)) {
    expandedDnsDomainIds.value = expandedDnsDomainIds.value.filter((id) => id !== domainId)
  } else {
    expandedDnsDomainIds.value = [...expandedDnsDomainIds.value, domainId]
  }
}

function copyDnsField(key: string, value: string) {
  if (!value) return
  void copyToClipboard(value)
  copiedFieldKey.value = key
  if (copiedFieldTimer) clearTimeout(copiedFieldTimer)
  copiedFieldTimer = setTimeout(() => {
    if (copiedFieldKey.value === key) copiedFieldKey.value = null
  }, 2000)
}

function cnameCheckResultTitle(res: SubsiteDomainCNAMECheckResult): string {
  if (!res.target_configured || res.reason_code === 'target_not_configured') {
    return t('subsiteAdmin.domains.cnameUnsetHint')
  }
  if (res.reason_code === 'a_record_matched') {
    return t('subsiteAdmin.domains.aRecordMatched', { target: res.cname_target || domainCnameTarget.value })
  }
  if (res.matched || res.reason_code === 'cname_matched') {
    return t('subsiteAdmin.domains.cnameMatched', { resolved: res.resolved_cname || res.cname_target })
  }
  if (res.reason_code === 'cname_not_detected' || !res.resolved_cname) {
    return t('subsiteAdmin.domains.cnameNotDetected')
  }
  return t('subsiteAdmin.domains.cnameMismatch', {
    resolved: res.resolved_cname,
    target: res.cname_target || domainCnameTarget.value,
  })
}

function pulseWizardCardFocus() {
  wizardCardHighlighted.value = true
  if (wizardHighlightTimer) clearTimeout(wizardHighlightTimer)
  wizardHighlightTimer = setTimeout(() => {
    wizardCardHighlighted.value = false
    wizardHighlightTimer = null
  }, 1500)
  void nextTick(() => {
    domainWizardCardRef.value?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
  })
}

function resumePendingDraft() {
  const draft = pendingDraftBanner.value
  if (!draft) return
  hydratingDraft.value = true
  try {
    newDomainInput.value = draft.domain
    newDomainPrimary.value = draft.is_primary
    wizardProvider.value = draft.provider
    dnsHostMode.value = defaultDnsHostModeForProvider(draft.provider)
    wizardStep.value = 1
    activeWizardDomainId.value = null
    pendingDraftBanner.value = null
  } finally {
    hydratingDraft.value = false
  }
  pulseWizardCardFocus()
}

function discardPendingDraft() {
  pendingDraftBanner.value = null
  if (overview.value?.subsite.id) {
    clearDomainDraft(overview.value.subsite.id)
  }
}

function resumeDomainInWizard(dom: SubsiteDomain) {
  const subsiteId = overview.value?.subsite.id
  const targetStep = domainWizardStepForState(dom)
  const alreadyFocusedSameStep = activeWizardDomainId.value === dom.id && wizardStep.value === targetStep

  hydratingDraft.value = true
  try {
    activeWizardDomainId.value = dom.id
    newDomainInput.value = dom.domain
    newDomainPrimary.value = dom.is_primary
    if (subsiteId) {
      const providerMap = readDomainProviderMap(subsiteId)
      if (providerMap[dom.id]) {
        wizardProvider.value = providerMap[dom.id]
        dnsHostMode.value = defaultDnsHostModeForProvider(wizardProvider.value)
      }
    }
    wizardStep.value = targetStep
    pendingDraftBanner.value = null
  } finally {
    hydratingDraft.value = false
  }

  pulseWizardCardFocus()
  if (alreadyFocusedSameStep) {
    appStore.showInfo(
      t('subsiteAdmin.domains.alreadyInWizardToast', {
        domain: dom.domain,
        step: targetStep,
      }),
    )
  }
}

function resetWizardToStep1() {
  hydratingDraft.value = true
  try {
    activeWizardDomainId.value = null
    newDomainInput.value = ''
    newDomainPrimary.value = false
    wizardStep.value = 1
    pendingDraftBanner.value = null
  } finally {
    hydratingDraft.value = false
  }
  if (overview.value?.subsite.id) {
    clearDomainDraft(overview.value.subsite.id)
  }
}

function syncWizardStateWithServerDomains() {
  const subsiteId = overview.value?.subsite.id
  if (!subsiteId) return
  hydratingDraft.value = true
  try {
    const draft = readDomainDraft(subsiteId)
    const providerMap = readDomainProviderMap(subsiteId)

    if (draft && draft.activeDomainId == null && draft.domain.trim() !== '') {
      const draftNorm = draft.domain.trim().toLowerCase()
      const alreadyInServer = domains.value.some((d) => d.domain.toLowerCase() === draftNorm)
      const alreadyInInput = newDomainInput.value.trim().toLowerCase() === draftNorm
      if (alreadyInServer) {
        clearDomainDraft(subsiteId)
        pendingDraftBanner.value = null
      } else if (!alreadyInInput) {
        pendingDraftBanner.value = draft
        return
      } else {
        pendingDraftBanner.value = null
        return
      }
    }

    if (draft?.activeDomainId != null) {
      const matched = domains.value.find((d) => d.id === draft.activeDomainId)
      if (matched && domainNeedsOnboardingWizard(matched)) {
        activeWizardDomainId.value = matched.id
        newDomainInput.value = matched.domain
        newDomainPrimary.value = matched.is_primary
        wizardProvider.value = providerMap[matched.id] || draft.provider
        dnsHostMode.value = defaultDnsHostModeForProvider(wizardProvider.value)
        wizardStep.value = domainWizardStepForState(matched)
        return
      }
      if (matched && matched.status === 'active' && matched.cert_status === 'active') {
        activeWizardDomainId.value = matched.id
        wizardStep.value = 3
        clearDomainDraft(subsiteId)
        return
      }
      clearDomainDraft(subsiteId)
    }

    const inProgress = domains.value.find((d) => domainNeedsOnboardingWizard(d))
    if (inProgress && activeWizardDomainId.value === null && !newDomainInput.value.trim()) {
      activeWizardDomainId.value = inProgress.id
      newDomainInput.value = inProgress.domain
      newDomainPrimary.value = inProgress.is_primary
      if (providerMap[inProgress.id]) {
        wizardProvider.value = providerMap[inProgress.id]
        dnsHostMode.value = defaultDnsHostModeForProvider(wizardProvider.value)
      }
      wizardStep.value = domainWizardStepForState(inProgress)
    }
  } finally {
    hydratingDraft.value = false
  }
}

watch(
  newDomainInput,
  (val) => {
    if (hydratingDraft.value || activeWizardDomainId.value == null) return
    const activeDom = activeWizardDomain.value
    if (activeDom && val.trim().toLowerCase() !== activeDom.domain.toLowerCase()) {
      activeWizardDomainId.value = null
    }
  },
  { flush: 'sync' },
)

watch(
  [newDomainInput, newDomainPrimary, wizardProvider, wizardStep, activeWizardDomainId],
  () => {
    if (hydratingDraft.value) return
    const subsiteId = overview.value?.subsite.id
    if (!subsiteId) return
    writeDomainDraft(subsiteId)
  },
  { flush: 'sync' },
)

function loadDomains(): Promise<void> {
  const seq = ++domainsLoadSeq
  domainsLoading.value = true
  const task = (async () => {
    try {
      const res = await subsiteAdminAPI.listDomains()
      domains.value = res.items
      domainCnameTarget.value = res.cname_target || ''
      wildcardBaseDomains.value = Array.isArray(res.wildcard_base_domains) ? res.wildcard_base_domains : []
      wildcardMaxPerSubsite.value =
        typeof res.wildcard_max_per_subsite === 'number' && res.wildcard_max_per_subsite > 0
          ? res.wildcard_max_per_subsite
          : 1
      wildcardUsedCount.value =
        typeof res.wildcard_used_count === 'number'
          ? res.wildcard_used_count
          : res.items.filter((d) => d.domain_type === 'wildcard').length
      domainsLoaded.value = true
      erroredCountSource.value = 'domains'
      syncWizardStateWithServerDomains()
    } catch (error) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    } finally {
      if (domainsLoadSeq === seq) {
        domainsLoading.value = false
        activeDomainsLoad = null
      }
    }
  })()
  activeDomainsLoad = task
  return task
}

async function handleAddDomain() {
  const normalized = normalizeAndValidateSubsiteDomain(newDomainInput.value)
  if (!normalized) {
    appStore.showError(t('subsiteAdmin.domains.invalidDomain'))
    return
  }

  // If the user navigated Back to Step 1 and re-submitted the already-created domain unchanged,
  // advance straight back into the wizard instead of firing a duplicate POST /domains.
  const existing =
    (activeWizardDomain.value && activeWizardDomain.value.domain.toLowerCase() === normalized
      ? activeWizardDomain.value
      : domains.value.find((d) => d.domain.toLowerCase() === normalized)) ?? null
  if (existing && existing.status !== 'disabled') {
    const subsiteId = overview.value?.subsite.id
    if (subsiteId) {
      saveDomainProvider(subsiteId, existing.id, wizardProvider.value)
    }
    pendingDraftBanner.value = null
    activeWizardDomainId.value = existing.id
    wizardStep.value = domainWizardStepForState(existing)
    return
  }

  addingDomain.value = true
  try {
    const created = await subsiteAdminAPI.addDomain({
      domain: normalized,
      is_primary: newDomainPrimary.value,
    })
    const subsiteId = overview.value?.subsite.id
    if (subsiteId) {
      saveDomainProvider(subsiteId, created.id, wizardProvider.value)
    }
    pendingDraftBanner.value = null
    activeWizardDomainId.value = created.id
    newDomainInput.value = created.domain
    wizardStep.value = 2
    appStore.showSuccess(t('subsiteAdmin.domains.addSuccess'))
    await loadDomains()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    addingDomain.value = false
  }
}

async function handleClaimWildcardDomain(payload: { prefix: string; base_domain: string; is_primary: boolean }) {
  claimingWildcardDomain.value = true
  wildcardClaimError.value = ''
  try {
    const created = await subsiteAdminAPI.claimWildcardDomain(payload)
    wildcardCardRef.value?.resetPrefix()
    appStore.showSuccess(t('subsiteAdmin.domains.wildcard.claimSuccess', { domain: created.domain }))
    await loadDomains()
    await loadOverview()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const message = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
    wildcardClaimError.value = message
    appStore.showError(message)
  } finally {
    claimingWildcardDomain.value = false
  }
}

async function handleSetPrimaryDomain(dom: SubsiteDomain) {
  settingPrimaryDomainId.value = dom.id
  try {
    await subsiteAdminAPI.setPrimaryDomain(dom.id)
    appStore.showSuccess(t('subsiteAdmin.domains.wildcard.setPrimarySuccess', { domain: dom.domain }))
    await loadDomains()
    await loadOverview()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    settingPrimaryDomainId.value = null
  }
}

async function handleVerifyDomain(dom: SubsiteDomain) {
  const targetDomainId = dom.id
  const initialWizardDomainId = activeWizardDomainId.value
  verifyingDomainId.value = targetDomainId
  const switchedWizardElsewhere = () =>
    activeWizardDomainId.value !== initialWizardDomainId && activeWizardDomainId.value !== targetDomainId
  try {
    const res = await subsiteAdminAPI.verifyDomainDNS(targetDomainId)
    if (res.domain) {
      const idx = domains.value.findIndex((item) => item.id === res.domain.id)
      if (idx !== -1) {
        domains.value = domains.value.map((item, i) => (i === idx ? { ...item, ...res.domain } : item))
      }
      erroredCountSource.value = 'domains'
    }
    if (res.verified || res.reason_code === 'verified') {
      delete verifyFailureMessages[targetDomainId]
      appStore.showSuccess(t('subsiteAdmin.domains.verifySuccess'))
      if (activeWizardDomainId.value === targetDomainId || activeWizardDomainId.value === null) {
        activeWizardDomainId.value = targetDomainId
        wizardStep.value = res.domain?.status === 'active' ? 3 : 2
      }
    } else if (res.reason_code === 'domain_disabled' || res.domain?.status === 'disabled') {
      delete verifyFailureMessages[targetDomainId]
      appStore.showWarning(t('subsiteAdmin.domains.verifyDomainDisabled'))
    } else if (res.reason_code === 'dns_not_matched') {
      const msg = t('subsiteAdmin.domains.verifyDnsNotMatched', {
        target: effectiveWizardCnameTarget(dom) || t('subsiteAdmin.domains.cnameTargetFallback'),
      })
      verifyFailureMessages[targetDomainId] = msg
      appStore.showWarning(msg)
      if (!switchedWizardElsewhere() && (activeWizardDomainId.value !== targetDomainId || wizardStep.value !== 2)) {
        activeWizardDomainId.value = targetDomainId
        wizardStep.value = 2
        pulseWizardCardFocus()
      }
    } else {
      const msg = t('subsiteAdmin.domains.verifyPending')
      verifyFailureMessages[targetDomainId] = msg
      appStore.showWarning(msg)
      if (!switchedWizardElsewhere() && (activeWizardDomainId.value !== targetDomainId || wizardStep.value !== 2)) {
        activeWizardDomainId.value = targetDomainId
        wizardStep.value = 2
        pulseWizardCardFocus()
      }
    }
    await loadDomains()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const msg = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
    verifyFailureMessages[targetDomainId] = msg
    appStore.showError(msg)
    if (!switchedWizardElsewhere() && (activeWizardDomainId.value !== targetDomainId || wizardStep.value !== 2)) {
      activeWizardDomainId.value = targetDomainId
      wizardStep.value = 2
      pulseWizardCardFocus()
    }
  } finally {
    if (verifyingDomainId.value === targetDomainId) {
      verifyingDomainId.value = null
    }
  }
}

async function handleCheckCname(dom: SubsiteDomain) {
  if (!effectiveWizardCnameTarget(dom)) {
    appStore.showWarning(t('subsiteAdmin.domains.cnameUnsetHint'))
    return
  }
  checkingCnameDomainId.value = dom.id
  try {
    const res = await subsiteAdminAPI.checkDomainCNAME(dom.id)
    cnameCheckResults[dom.id] = res
    if (!res.target_configured || res.reason_code === 'target_not_configured') {
      domainCnameTarget.value = ''
    } else if (res.cname_target?.trim()) {
      domainCnameTarget.value = res.cname_target.trim()
    }
    if (res.domain) {
      const idx = domains.value.findIndex((item) => item.id === res.domain.id)
      if (idx !== -1) {
        domains.value = domains.value.map((item, i) => (i === idx ? { ...item, ...res.domain } : item))
      }
    }
    const localizedTitle = cnameCheckResultTitle(res)
    if (res.matched) {
      delete verifyFailureMessages[dom.id]
      appStore.showSuccess(localizedTitle)
    } else {
      appStore.showWarning(localizedTitle)
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    checkingCnameDomainId.value = null
  }
}

async function handleCheckHttps(dom: SubsiteDomain) {
  checkingHttpsDomainId.value = dom.id
  try {
    const res = await subsiteAdminAPI.checkDomainHTTPS(dom.id)
    if (res.reachable || res.reason_code === 'https_live') {
      appStore.showSuccess(t('subsiteAdmin.domains.httpsLiveDesc'))
    } else {
      const errorCandidate =
        res.reason_code ||
        res.domain?.cert_error_code ||
        res.domain?.cert_error ||
        res.message
      const localizedErr = localizeSubsiteDomainError(
        errorCandidate,
        res.status_code || res.domain?.cert_error_status,
        t,
      )
      appStore.showWarning(localizedErr || t('subsiteAdmin.domains.certStatus.error'))
    }
    await loadDomains()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    checkingHttpsDomainId.value = null
  }
}

async function confirmDeleteDomain() {
  const target = pendingDeleteDomain.value
  if (!target) return
  pendingDeleteDomain.value = null
  try {
    await subsiteAdminAPI.deleteDomain(target.id)
    delete verifyFailureMessages[target.id]
    delete cnameCheckResults[target.id]
    if (activeWizardDomainId.value === target.id) {
      resetWizardToStep1()
    }
    appStore.showSuccess(t('subsiteAdmin.domains.deleteSuccess'))
    await loadDomains()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

// ==================== Brand & Announcements ====================
const brandLoaded = ref(false)
const announcementsLoaded = ref(false)
const savingBrand = ref(false)
const brandLogoLoadFailed = ref(false)
const brandPlazaDescMode = ref<'edit' | 'preview'>('edit')
const brandForm = reactive<SubsiteBrandConfig>({
  site_name: '',
  site_subtitle: '',
  logo_url: '',
  contact_url: '',
  footer_text: '',
  model_plaza_description: '',
  show_main_announcements: true,
})

const brandPlazaDescCharCount = computed(() => Array.from(brandForm.model_plaza_description || '').length)
const brandPlazaDescIsCustom = computed(() => (brandForm.model_plaza_description || '').trim().length > 0)
const brandPlazaDescPreviewHtml = ref('')
let markedParser: ((src: string) => string) | null = null
let markedLoadSeq = 0

async function updateBrandPlazaDescPreview() {
  const md = (brandForm.model_plaza_description || '').trim()
  if (!md) {
    markedLoadSeq++
    brandPlazaDescPreviewHtml.value = ''
    return
  }
  if (brandPlazaDescMode.value !== 'preview') return
  const seq = ++markedLoadSeq
  if (!markedParser) {
    const mod = await import('marked')
    markedParser = (src: string) => mod.marked.parse(src) as string
  }
  if (seq !== markedLoadSeq) return
  const latestMd = (brandForm.model_plaza_description || '').trim()
  brandPlazaDescPreviewHtml.value = latestMd
    ? sanitizeMarkdownHtml(markedParser(latestMd), { forbidExternalImages: true })
    : ''
}

watch(
  [() => brandPlazaDescMode.value, () => brandForm.model_plaza_description],
  () => {
    void updateBrandPlazaDescPreview()
  },
  { immediate: true },
)

const brandLogoError = computed(() => {
  const raw = brandForm.logo_url.trim()
  if (!raw) return ''
  if (isForbiddenSvgUrl(raw)) return t('subsiteAdmin.brand.logoSvgForbidden')
  if (!sanitizeSubsiteLogoUrl(raw)) return t('subsiteAdmin.brand.invalidLogoUrl')
  return ''
})
const brandContactError = computed(() => {
  const raw = brandForm.contact_url.trim()
  if (!raw) return ''
  return validateSubsiteContactInput(raw) ? '' : t('subsiteAdmin.brand.invalidContactUrl')
})
const safeBrandLogoPreview = computed(() => sanitizeSubsiteLogoUrl(brandForm.logo_url))

watch(safeBrandLogoPreview, () => {
  brandLogoLoadFailed.value = false
})

async function loadBrand() {
  try {
    const brand = await subsiteAdminAPI.getBrand()
    brandForm.site_name = brand.site_name || ''
    brandForm.site_subtitle = brand.site_subtitle || ''
    brandForm.logo_url = brand.logo_url || ''
    brandForm.contact_url = brand.contact_url || ''
    brandForm.footer_text = brand.footer_text || ''
    brandForm.model_plaza_description = brand.model_plaza_description || ''
    brandForm.show_main_announcements = brand.show_main_announcements !== false
    if (overview.value && typeof brand.show_rate_change_hints === 'boolean') {
      overview.value.subsite.show_rate_change_hints = brand.show_rate_change_hints
    }
    brandLogoLoadFailed.value = false
    brandLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function loadAnnouncementsPanel(force = false) {
  const panel = announcementsPanelRef.value
  if (!panel || typeof panel.ensureLoaded !== 'function' || typeof panel.reload !== 'function') {
    pendingAnnouncementsLoadMode.value = force
      ? 'force'
      : (pendingAnnouncementsLoadMode.value ?? 'ensure')
    return
  }
  pendingAnnouncementsLoadMode.value = null
  const ok = force ? await panel.reload() : await panel.ensureLoaded()
  if (ok) {
    announcementsLoaded.value = true
  }
}

async function loadBrandAndAnnouncements(options: { force?: boolean } = {}) {
  const force = Boolean(options.force)
  const tasks: Promise<unknown>[] = []
  if (force || !brandLoaded.value) {
    tasks.push(loadBrand())
  }
  if (force || !announcementsLoaded.value) {
    tasks.push(loadAnnouncementsPanel(force))
  }
  if (tasks.length > 0) {
    await Promise.all(tasks)
  }
}

async function handleSaveBrand() {
  if (brandLogoError.value) {
    appStore.showError(brandLogoError.value)
    return
  }
  if (brandContactError.value) {
    appStore.showError(brandContactError.value)
    return
  }
  savingBrand.value = true
  try {
    const saved = await subsiteAdminAPI.updateBrand({
      site_name: brandForm.site_name,
      site_subtitle: brandForm.site_subtitle || '',
      logo_url: brandForm.logo_url,
      contact_url: brandForm.contact_url,
      footer_text: brandForm.footer_text,
      model_plaza_description: brandForm.model_plaza_description ?? '',
      show_main_announcements: brandForm.show_main_announcements,
    })
    if (overview.value) {
      overview.value.subsite.site_name = saved.site_name
      overview.value.subsite.site_subtitle = saved.site_subtitle
      overview.value.subsite.logo_url = saved.logo_url
      overview.value.subsite.contact_url = saved.contact_url
      overview.value.subsite.footer_text = saved.footer_text
      overview.value.subsite.model_plaza_description = saved.model_plaza_description || ''
      overview.value.subsite.show_main_announcements = saved.show_main_announcements
    }
    void appStore.fetchPublicSettings?.(true)
    appStore.showSuccess(t('subsiteAdmin.brand.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingBrand.value = false
  }
}

// ==================== Group Pricing ====================
type OwnerPricingStatusFilter = 'all' | 'visible' | 'hidden' | 'unconfigured'
type OwnerPricingSortMode = 'visible_first' | 'unconfigured_first' | 'rate_desc' | 'spread_desc' | 'default'

const groups = ref<SubsiteGroupConfig[]>([])
const groupsLoading = ref(false)
const groupsLoaded = ref(false)
const editingGroup = ref<SubsiteGroupConfig | null>(null)
const groupSortModalOpen = ref(false)
const channelStatusSortModalOpen = ref(false)
const displayPreferencesCardRef = ref<InstanceType<typeof SubsiteDisplayPreferencesCard> | null>(null)
const toggleHistoryModalOpen = ref(false)
const showRateChangeHints = computed(() => overview.value?.subsite.show_rate_change_hints !== false)
const savingRateChangeHints = ref(false)

async function onToggleRateChangeHints(next: boolean) {
  if (isSubsiteReadOnly.value || savingRateChangeHints.value) return
  const target = Boolean(next)
  const prev = showRateChangeHints.value
  if (overview.value) {
    overview.value.subsite.show_rate_change_hints = target
  }
  savingRateChangeHints.value = true
  try {
    const saved = await subsiteAdminAPI.updateBrand({ show_rate_change_hints: target })
    const effective = saved?.show_rate_change_hints ?? target
    if (overview.value) {
      overview.value.subsite.show_rate_change_hints = effective
    }
    appStore.showSuccess(
      effective
        ? t('subsiteAdmin.pricing.rateChangeHints.savedOn')
        : t('subsiteAdmin.pricing.rateChangeHints.savedOff'),
    )
  } catch (error) {
    if (overview.value) {
      overview.value.subsite.show_rate_change_hints = prev
    }
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingRateChangeHints.value = false
  }
}
const savingGroup = ref(false)
const togglingGroupId = ref<number | null>(null)
const inlineRenameGroupId = ref<number | null>(null)
const inlineRenameValue = ref('')
const savingInlineRename = ref(false)
const inlineDescGroupId = ref<number | null>(null)
const inlineDescValue = ref('')
const inlineDescHide = ref(false)
const savingInlineDesc = ref(false)
const ownerPricingStatusFilter = ref<OwnerPricingStatusFilter>('all')
const ownerPricingSearch = ref('')
const debouncedOwnerPricingSearch = ref('')
const OWNER_PRICING_SEARCH_DEBOUNCE_MS = 150
let ownerPricingSearchTimer: ReturnType<typeof setTimeout> | null = null

function clearOwnerPricingSearchTimer() {
  if (ownerPricingSearchTimer !== null) {
    clearTimeout(ownerPricingSearchTimer)
    ownerPricingSearchTimer = null
  }
}

watch(ownerPricingSearch, (val) => {
  clearOwnerPricingSearchTimer()
  if (val.trim() === '') {
    debouncedOwnerPricingSearch.value = ''
    return
  }
  ownerPricingSearchTimer = setTimeout(() => {
    ownerPricingSearchTimer = null
    debouncedOwnerPricingSearch.value = val
  }, OWNER_PRICING_SEARCH_DEBOUNCE_MS)
})
const ownerPricingPlatformFilter = ref('')
const ownerPricingSort = ref<OwnerPricingSortMode>('visible_first')
const groupForm = reactive({
  enabled: true,
  display_name: '',
  description: '',
  hide_description: false,
  rate_multiplier_input: '1',
  allow_image_generation: true,
  image_rate_multiplier_input: '',
  disabled_models: [] as string[],
  ccs_preferred_model: '',
  sort_order: 0,
})
const initialGroupAllowImageGeneration = ref(true)
const initialGroupImageRateInput = ref('')
const initialGroupDisabledModels = ref<string[]>([])
const groupModelCandidates = ref<string[]>([])
const loadingGroupModelCandidates = ref(false)
const groupDisabledModelsSearch = ref('')
const groupDisabledModelCustomInput = ref('')
let groupModelCandidatesSeq = 0

function normalizeDisabledModelsClient(list: string[] | undefined | null): string[] {
  if (!Array.isArray(list) || list.length === 0) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of list) {
    const trimmed = String(raw ?? '').trim()
    if (!trimmed) continue
    const key = trimmed.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    out.push(trimmed)
  }
  return out
}

function sameDisabledModelsList(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i += 1) {
    if (a[i].toLowerCase() !== b[i].toLowerCase()) return false
  }
  return true
}

const filteredGroupModelCandidates = computed(() => {
  const q = groupDisabledModelsSearch.value.trim().toLowerCase()
  if (!q) return groupModelCandidates.value
  return groupModelCandidates.value.filter((m) => m.toLowerCase().includes(q))
})

const ccsPreferredModelCandidates = computed(() =>
  groupModelCandidates.value.filter((m) => !isGroupModelDisabled(m)),
)

function isGroupModelDisabled(modelId: string): boolean {
  const target = modelId.trim().toLowerCase()
  return groupForm.disabled_models.some((m) => m.toLowerCase() === target)
}

function toggleGroupDisabledModel(modelId: string) {
  const trimmed = modelId.trim()
  if (!trimmed) return
  const key = trimmed.toLowerCase()
  const idx = groupForm.disabled_models.findIndex((m) => m.toLowerCase() === key)
  if (idx >= 0) {
    groupForm.disabled_models.splice(idx, 1)
  } else {
    groupForm.disabled_models.push(trimmed)
  }
}

function removeGroupDisabledModel(modelId: string) {
  const key = modelId.trim().toLowerCase()
  groupForm.disabled_models = groupForm.disabled_models.filter((m) => m.toLowerCase() !== key)
}

function clearGroupDisabledModels() {
  groupForm.disabled_models = []
}

function addCustomGroupDisabledModels() {
  const raw = groupDisabledModelCustomInput.value
  if (!raw.trim()) return
  const parts = raw
    .split(/[\n,]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  for (const part of parts) {
    if (!isGroupModelDisabled(part)) {
      groupForm.disabled_models.push(part)
    }
  }
  groupDisabledModelCustomInput.value = ''
}

async function loadGroupModelCandidates(groupId: number) {
  const reqSeq = ++groupModelCandidatesSeq
  groupModelCandidates.value = []
  if (typeof subsiteAdminAPI.listGroupModels !== 'function') {
    loadingGroupModelCandidates.value = false
    return
  }
  loadingGroupModelCandidates.value = true
  try {
    const res = await subsiteAdminAPI.listGroupModels(groupId)
    if (reqSeq !== groupModelCandidatesSeq) return
    groupModelCandidates.value = normalizeDisabledModelsClient(res?.models)
  } catch {
    if (reqSeq !== groupModelCandidatesSeq) return
    groupModelCandidates.value = []
  } finally {
    if (reqSeq === groupModelCandidatesSeq) {
      loadingGroupModelCandidates.value = false
    }
  }
}

function hasOwnerWholesaleDiscount(
  group:
    | Pick<SubsiteGroupConfig, 'floor_rate_multiplier' | 'base_floor_rate_multiplier' | 'owner_discount_rate_multiplier'>
    | null
    | undefined,
): boolean {
  if (!group) return false
  const discount = group.owner_discount_rate_multiplier
  const baseFloor = group.base_floor_rate_multiplier
  return (
    typeof discount === 'number' &&
    Number.isFinite(discount) &&
    discount > 0 &&
    typeof baseFloor === 'number' &&
    Number.isFinite(baseFloor) &&
    discount < baseFloor - 1e-9
  )
}

function isGroupConfigured(group: SubsiteGroupConfig): boolean {
  if (typeof group.configured === 'boolean') return group.configured
  return Boolean(group.updated_at || group.enabled)
}

function groupNeedsPricingConfirmation(group: SubsiteGroupConfig): boolean {
  return !isGroupConfigured(group) || group.rate_multiplier <= group.floor_rate_multiplier + 1e-9
}

function syncOverviewActiveGroupsCount() {
  if (overview.value) {
    overview.value.active_groups_count = groups.value.filter((g) => g.enabled).length
  }
}

const ownerPricingCounts = computed(() => {
  let visible = 0
  let hidden = 0
  let unconfigured = 0
  for (const g of groups.value) {
    if (g.enabled) {
      visible += 1
    } else {
      hidden += 1
      if (!isGroupConfigured(g)) {
        unconfigured += 1
      }
    }
  }
  return {
    all: groups.value.length,
    visible,
    hidden,
    unconfigured,
  }
})

const ownerPricingPlatformOptions = computed(() => {
  const platforms = Array.from(
    new Set(groups.value.map((g) => (g.platform || '').trim()).filter(Boolean)),
  ).sort((a, b) => a.localeCompare(b))
  return [
    { value: '', label: t('subsiteAdmin.pricing.filters.platformAll') },
    ...platforms.map((p) => ({ value: p, label: p })),
  ]
})

const ownerPricingSortOptions = computed(() => [
  { value: 'visible_first', label: t('subsiteAdmin.pricing.filters.sortVisibleFirst') },
  { value: 'unconfigured_first', label: t('subsiteAdmin.pricing.filters.sortUnconfiguredFirst') },
  { value: 'rate_desc', label: t('subsiteAdmin.pricing.filters.sortRateDesc') },
  { value: 'spread_desc', label: t('subsiteAdmin.pricing.filters.sortSpreadDesc') },
  { value: 'default', label: t('subsiteAdmin.pricing.filters.sortDefault') },
])

const hasActiveOwnerPricingFilter = computed(
  () =>
    ownerPricingStatusFilter.value !== 'all' ||
    ownerPricingSearch.value.trim() !== '' ||
    ownerPricingPlatformFilter.value !== '',
)

const filteredGroups = computed(() => {
  const q = debouncedOwnerPricingSearch.value.trim().toLowerCase()
  const platform = ownerPricingPlatformFilter.value
  const status = ownerPricingStatusFilter.value

  const list = groups.value.filter((g) => {
    if (status === 'visible' && !g.enabled) return false
    if (status === 'hidden' && g.enabled) return false
    if (status === 'unconfigured' && (g.enabled || isGroupConfigured(g))) return false
    if (platform && (g.platform || '') !== platform) return false
    if (q) {
      const hay = `${g.group_name} ${g.display_name || ''} ${g.description || ''} ${g.group_description || ''} ${g.group_id} ${g.platform || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })

  if (ownerPricingSort.value === 'default') {
    return [...list].sort((a, b) => {
      const sortDiff = (a.sort_order ?? 0) - (b.sort_order ?? 0)
      if (sortDiff !== 0) return sortDiff
      return a.group_id - b.group_id
    })
  }

  const sorted = [...list]
  sorted.sort((a, b) => {
    if (ownerPricingSort.value === 'visible_first') {
      const rankA = a.enabled ? 0 : !isGroupConfigured(a) ? 1 : 2
      const rankB = b.enabled ? 0 : !isGroupConfigured(b) ? 1 : 2
      if (rankA !== rankB) return rankA - rankB
    } else if (ownerPricingSort.value === 'unconfigured_first') {
      const rankA = !a.enabled && !isGroupConfigured(a) ? 0 : a.enabled ? 1 : 2
      const rankB = !b.enabled && !isGroupConfigured(b) ? 0 : b.enabled ? 1 : 2
      if (rankA !== rankB) return rankA - rankB
    } else if (ownerPricingSort.value === 'rate_desc') {
      if (Math.abs(b.rate_multiplier - a.rate_multiplier) > 1e-9) {
        return b.rate_multiplier - a.rate_multiplier
      }
    } else if (ownerPricingSort.value === 'spread_desc') {
      const spreadA = a.rate_multiplier - a.floor_rate_multiplier
      const spreadB = b.rate_multiplier - b.floor_rate_multiplier
      if (Math.abs(spreadB - spreadA) > 1e-9) {
        return spreadB - spreadA
      }
    }
    const sortDiff = (a.sort_order ?? 0) - (b.sort_order ?? 0)
    if (sortDiff !== 0) return sortDiff
    return a.group_id - b.group_id
  })
  return sorted
})

function resetOwnerPricingFilters() {
  clearOwnerPricingSearchTimer()
  ownerPricingStatusFilter.value = 'all'
  ownerPricingSearch.value = ''
  debouncedOwnerPricingSearch.value = ''
  ownerPricingPlatformFilter.value = ''
}

type GroupDescriptionState = 'hidden' | 'custom' | 'inherited' | 'empty'

const groupDescCharCount = computed(() => Array.from(groupForm.description || '').length)
const inlineDescCharCount = computed(() => Array.from(inlineDescValue.value || '').length)

function getGroupDescriptionState(group: SubsiteGroupConfig): GroupDescriptionState {
  if (group.hide_description) return 'hidden'
  if ((group.description || '').trim()) return 'custom'
  if ((group.group_description || '').trim()) return 'inherited'
  return 'empty'
}

function getEffectiveGroupDescription(group: SubsiteGroupConfig): string {
  if (group.hide_description) return ''
  const custom = (group.description || '').trim()
  if (custom) return custom
  return (group.group_description || '').trim()
}

function cancelInlineGroupDescription() {
  inlineDescGroupId.value = null
  inlineDescValue.value = ''
  inlineDescHide.value = false
}

function startInlineGroupDescription(group: SubsiteGroupConfig) {
  if (batchSavingGroups.value || savingGroup.value || savingInlineRename.value || savingInlineDesc.value) return
  cancelInlineGroupRename()
  inlineDescGroupId.value = group.group_id
  inlineDescValue.value = group.description || ''
  inlineDescHide.value = Boolean(group.hide_description)
}

function handleResetInlineGroupDescription() {
  inlineDescValue.value = ''
  inlineDescHide.value = false
}

function handleResetModalGroupDescription() {
  groupForm.description = ''
  groupForm.hide_description = false
}

async function handleSaveInlineGroupDescription(group: SubsiteGroupConfig) {
  if (savingInlineDesc.value || batchSavingGroups.value || savingGroup.value || savingInlineRename.value) return
  const nextDesc = inlineDescValue.value.trim()
  const nextHide = Boolean(inlineDescHide.value)
  const currDesc = (group.description || '').trim()
  const currHide = Boolean(group.hide_description)
  if (nextDesc === currDesc && nextHide === currHide) {
    cancelInlineGroupDescription()
    return
  }
  savingInlineDesc.value = true
  try {
    const updated = await subsiteAdminAPI.updateGroup(group.group_id, {
      description: nextDesc,
      hide_description: nextHide,
    })
    const idx = groups.value.findIndex((item) => item.group_id === group.group_id)
    if (idx >= 0) {
      groups.value[idx] = {
        ...groups.value[idx],
        ...(updated || {}),
        description: updated?.description ?? nextDesc,
        hide_description: updated?.hide_description ?? nextHide,
      }
    } else {
      await loadGroups()
    }
    cancelInlineGroupDescription()
    appStore.showSuccess(t('subsiteAdmin.pricing.descriptionSaveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingInlineDesc.value = false
  }
}

function isCustomGroupDisplayName(group: SubsiteGroupConfig): boolean {
  const displayName = (group.display_name || '').trim()
  const groupName = (group.group_name || '').trim()
  return Boolean(displayName) && displayName !== groupName
}

function cancelInlineGroupRename() {
  inlineRenameGroupId.value = null
  inlineRenameValue.value = ''
}

function startInlineGroupRename(group: SubsiteGroupConfig) {
  if (batchSavingGroups.value || savingGroup.value || savingInlineRename.value || savingInlineDesc.value) return
  cancelInlineGroupDescription()
  inlineRenameGroupId.value = group.group_id
  inlineRenameValue.value = group.display_name || group.group_name
}

function handleInlineGroupNameEnter(event: KeyboardEvent, group: SubsiteGroupConfig) {
  if (event.isComposing || event.keyCode === 229) return
  event.preventDefault()
  void handleSaveInlineGroupName(group)
}

async function handleSaveInlineGroupName(group: SubsiteGroupConfig) {
  if (savingInlineRename.value || batchSavingGroups.value || savingGroup.value) return
  const nextName = inlineRenameValue.value.trim()
  if (!nextName) {
    appStore.showError(t('subsiteAdmin.pricing.displayNameRequired'))
    return
  }
  const currentName = (group.display_name || group.group_name).trim()
  if (nextName === currentName) {
    cancelInlineGroupRename()
    return
  }
  savingInlineRename.value = true
  try {
    // Send name-only payload so concurrent rate/visibility updates in other tabs are never overwritten.
    const updated = await subsiteAdminAPI.updateGroup(group.group_id, {
      display_name: nextName,
    })
    const idx = groups.value.findIndex((item) => item.group_id === group.group_id)
    if (idx >= 0) {
      groups.value[idx] = {
        ...groups.value[idx],
        ...(updated || {}),
        display_name: updated?.display_name || nextName,
      }
    } else {
      await loadGroups()
    }
    cancelInlineGroupRename()
    appStore.showSuccess(t('subsiteAdmin.pricing.renameSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingInlineRename.value = false
  }
}

const parsedGroupRateMultiplier = computed<number | null>(() => {
  const raw = String(groupForm.rate_multiplier_input ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})

const groupRateError = computed(() => {
  const g = editingGroup.value
  if (!g) return ''
  const val = parsedGroupRateMultiplier.value
  if (val === null || val <= 0 || val < g.floor_rate_multiplier || val > 999999) {
    return t('subsiteAdmin.pricing.rateOutOfBounds', {
      floor: g.floor_rate_multiplier,
    })
  }
  return ''
})

const showGroupImageConfigSection = computed(() => {
  const g = editingGroup.value
  if (!g) return false
  return Boolean(g.group_allow_image_generation) || supportsImagePricingPlatform(g.platform)
})

const editingGroupImageFloor = computed(() => {
  const g = editingGroup.value
  if (!g) return 0
  if (typeof g.image_floor_rate_multiplier === 'number' && Number.isFinite(g.image_floor_rate_multiplier)) {
    return g.image_floor_rate_multiplier
  }
  if (g.group_image_rate_independent) {
    return typeof g.group_image_rate_multiplier === 'number' && Number.isFinite(g.group_image_rate_multiplier)
      ? g.group_image_rate_multiplier
      : 1
  }
  return g.floor_rate_multiplier
})

const groupImageRateError = computed(() => {
  const g = editingGroup.value
  if (!g || !g.group_allow_image_generation) return ''
  const raw = String(groupForm.image_rate_multiplier_input ?? '').trim()
  if (raw === '' || raw === initialGroupImageRateInput.value) return ''
  const val = Number(raw)
  const floor = editingGroupImageFloor.value
  if (!Number.isFinite(val) || val <= 0 || val < floor - 1e-9 || val > 999999) {
    return t('subsiteAdmin.pricing.imageConfig.rateOutOfBounds', {
      floor,
    })
  }
  return ''
})

const effectivePreviewImageMultiplier = computed(() => {
  const g = editingGroup.value
  if (!g) return 1
  const raw = String(groupForm.image_rate_multiplier_input ?? '').trim()
  if (raw !== '') {
    const parsed = Number(raw)
    if (Number.isFinite(parsed) && parsed > 0) {
      return Math.max(parsed, editingGroupImageFloor.value)
    }
  }
  if (g.group_image_rate_independent) {
    return typeof g.group_image_rate_multiplier === 'number' && Number.isFinite(g.group_image_rate_multiplier)
      ? g.group_image_rate_multiplier
      : 1
  }
  const formRate = parsedGroupRateMultiplier.value
  return formRate !== null && formRate > 0 ? formRate : g.rate_multiplier
})

const editingGroupImageSpreadDelta = computed(() => {
  if (editingGroupImageFloor.value <= 0) return 0
  const raw = String(groupForm.image_rate_multiplier_input ?? '').trim()
  if (raw === '') return 0
  const parsed = Number(raw)
  if (!Number.isFinite(parsed) || parsed <= 0) return 0
  return Math.max(0, parsed - editingGroupImageFloor.value)
})

const editingGroupImageSpreadPct = computed(() => {
  const floor = editingGroupImageFloor.value
  if (floor <= 0) return '0.0'
  return ((editingGroupImageSpreadDelta.value / floor) * 100).toFixed(1)
})

const editingGroupImagePricePreview = computed(() => {
  const g = editingGroup.value
  if (!g || !g.group_allow_image_generation) return []
  const mult = effectivePreviewImageMultiplier.value
  const tiers: Array<{ tier: string; key: 'image_price_1k' | 'image_price_2k' | 'image_price_4k'; raw?: number | null }> = [
    { tier: '1K', key: 'image_price_1k', raw: g.group_image_price_1k },
    { tier: '2K', key: 'image_price_2k', raw: g.group_image_price_2k },
    { tier: '4K', key: 'image_price_4k', raw: g.group_image_price_4k },
  ]
  const out: Array<{ tier: string; basePrice: number; retailPrice: number }> = []
  for (const item of tiers) {
    const base =
      typeof item.raw === 'number' && Number.isFinite(item.raw) && item.raw >= 0
        ? item.raw
        : getDefaultImagePreviewPrice(g.platform, item.key)
    if (base == null || !Number.isFinite(base)) continue
    out.push({
      tier: item.tier,
      basePrice: base,
      retailPrice: base * mult,
    })
  }
  return out
})

const assignableGroups = ref<SubsiteAssignableGroup[]>([])
const assignableGroupsLoaded = ref(false)
let assignableGroupsRequestSeq = 0

const effectiveAssignableGroups = computed<SubsiteAssignableGroup[]>(() => {
  if (assignableGroups.value.length > 0) {
    return assignableGroups.value
  }
  return groups.value.map((g) => ({
    group_id: g.group_id,
    group_name: g.group_name,
    display_name: g.display_name,
    platform: g.platform,
    floor_rate_multiplier: g.floor_rate_multiplier,
    base_floor_rate_multiplier: g.base_floor_rate_multiplier,
    owner_discount_rate_multiplier: g.owner_discount_rate_multiplier,
    rate_multiplier: g.rate_multiplier,
    enabled: g.enabled,
    is_self_operated: false,
    sort_order: g.sort_order ?? 0,
  }))
})

const assignableGroupSelectOptions = computed(() =>
  effectiveAssignableGroups.value.map((g) => {
    const baseName = g.display_name || g.group_name
    const label = g.is_self_operated
      ? `${baseName} [${t('subsiteAdmin.users.selfOperatedGroupBadge')}] (${formatSubsiteRate(g.rate_multiplier)})`
      : `${baseName} (${formatSubsiteRate(g.rate_multiplier)})`
    return {
      value: g.group_id,
      label,
    }
  }),
)

async function loadAssignableGroups(force = false): Promise<boolean> {
  if (assignableGroupsLoaded.value && !force) return true
  if (typeof subsiteAdminAPI.listAssignableGroups !== 'function') {
    if (!groupsLoaded.value) {
      return await loadGroups()
    }
    return true
  }
  const requestSeq = ++assignableGroupsRequestSeq
  try {
    const res = await subsiteAdminAPI.listAssignableGroups()
    if (requestSeq !== assignableGroupsRequestSeq) return false
    assignableGroups.value = res.items
    assignableGroupsLoaded.value = true
    return true
  } catch (error) {
    if (requestSeq !== assignableGroupsRequestSeq) return false
    // Fallback to already-loaded distributable groups when assignable-groups endpoint fails transiently
    if (!groupsLoaded.value) {
      await loadGroups()
    } else {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
    return false
  }
}

const autoSyncRule = ref<SubsiteGroupAutoSyncRule>({
  enabled: false,
  visibility: 'show',
  pricing_mode: 'percent',
  pricing_value: 0,
})
const autoSyncRuleLoaded = ref(false)
const autoSyncRuleLoading = ref(false)
const autoSyncRuleLoadFailed = ref(false)
const savingAutoSyncRule = ref(false)
let groupsReadSeq = 0
let autoSyncRuleGen = 0
let autoSyncRuleReadSeq = 0
const unconfiguredGroupsCount = computed(() =>
  groups.value.filter((g) => g.configured === false).length,
)

async function reconcileAutoSyncRuleFromServer() {
  const readGen = autoSyncRuleGen
  const readSeq = ++autoSyncRuleReadSeq
  autoSyncRuleLoading.value = true
  try {
    const latest = await subsiteAdminAPI.getGroupAutoSyncRule()
    if (readGen !== autoSyncRuleGen || readSeq !== autoSyncRuleReadSeq) return
    if (latest) {
      autoSyncRule.value = latest
      autoSyncRuleLoaded.value = true
      autoSyncRuleLoadFailed.value = false
    } else {
      autoSyncRuleLoadFailed.value = true
    }
  } catch {
    if (readGen === autoSyncRuleGen && readSeq === autoSyncRuleReadSeq) {
      autoSyncRuleLoadFailed.value = true
    }
  } finally {
    if (readSeq === autoSyncRuleReadSeq) {
      autoSyncRuleLoading.value = false
    }
  }
}

async function loadGroups(): Promise<boolean> {
  const groupsSeq = ++groupsReadSeq
  const readGen = autoSyncRuleGen
  const readSeq = ++autoSyncRuleReadSeq
  groupsLoading.value = true
  autoSyncRuleLoading.value = true
  let succeeded = false
  try {
    const res = await subsiteAdminAPI.listGroups()
    if (groupsSeq === groupsReadSeq) {
      groups.value = res.items
      groupsLoaded.value = true
      succeeded = true
      syncOverviewActiveGroupsCount()
    }
    if (readGen === autoSyncRuleGen && readSeq === autoSyncRuleReadSeq) {
      if (res.auto_sync_rule) {
        autoSyncRule.value = res.auto_sync_rule
        autoSyncRuleLoaded.value = true
        autoSyncRuleLoadFailed.value = false
      } else if (typeof subsiteAdminAPI.getGroupAutoSyncRule === 'function') {
        try {
          const fallbackRule = await subsiteAdminAPI.getGroupAutoSyncRule()
          if (readGen === autoSyncRuleGen && readSeq === autoSyncRuleReadSeq) {
            if (fallbackRule) {
              autoSyncRule.value = fallbackRule
              autoSyncRuleLoaded.value = true
              autoSyncRuleLoadFailed.value = false
            }
          }
        } catch {
          if (readGen === autoSyncRuleGen && readSeq === autoSyncRuleReadSeq) {
            autoSyncRuleLoadFailed.value = true
          }
        }
      }
    }
  } catch (error) {
    if (readGen === autoSyncRuleGen && readSeq === autoSyncRuleReadSeq) {
      autoSyncRuleLoadFailed.value = true
    }
    if (groupsSeq === groupsReadSeq) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  } finally {
    if (groupsSeq === groupsReadSeq) {
      groupsLoading.value = false
    }
    if (readSeq === autoSyncRuleReadSeq) {
      autoSyncRuleLoading.value = false
    }
  }
  return succeeded
}

async function handleSaveAutoSyncRule(payload: UpdateSubsiteGroupAutoSyncRuleRequest) {
  if (
    savingAutoSyncRule.value ||
    isSubsiteReadOnly.value ||
    !autoSyncRuleLoaded.value ||
    autoSyncRuleLoading.value ||
    autoSyncRuleLoadFailed.value
  ) {
    return
  }
  const saveGen = ++autoSyncRuleGen
  savingAutoSyncRule.value = true
  try {
    const res = await subsiteAdminAPI.updateGroupAutoSyncRule(payload)
    if (saveGen === autoSyncRuleGen && res?.rule) {
      // Advance generation again on commit so any listGroups/getGroupAutoSyncRule
      // started while the save was in flight cannot overwrite the committed rule.
      autoSyncRuleGen += 1
      autoSyncRule.value = res.rule
      autoSyncRuleLoaded.value = true
      autoSyncRuleLoadFailed.value = false
    }
    if (res?.synced_count && res.synced_count > 0) {
      await loadGroups()
      appStore.showSuccess(
        t('subsiteAdmin.pricing.autoSync.savedWithSynced', { count: res.synced_count }),
      )
    } else {
      appStore.showSuccess(
        autoSyncRule.value.enabled
          ? t('subsiteAdmin.pricing.autoSync.savedEnabled')
          : t('subsiteAdmin.pricing.autoSync.savedDisabled'),
      )
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    // Rule persistence commits before optional apply_existing; reconcile live server state.
    await reconcileAutoSyncRuleFromServer()
  } finally {
    savingAutoSyncRule.value = false
  }
}

function openGroupEditModal(group: SubsiteGroupConfig, options?: { presetEnabled?: boolean }) {
  if (batchSavingGroups.value || savingInlineRename.value || savingInlineDesc.value || togglingGroupId.value !== null) return
  cancelInlineGroupRename()
  cancelInlineGroupDescription()
  editingGroup.value = group
  groupForm.enabled = options?.presetEnabled ?? group.enabled
  groupForm.display_name = group.display_name || group.group_name
  groupForm.description = group.description || ''
  groupForm.hide_description = Boolean(group.hide_description)
  groupForm.rate_multiplier_input = String(group.rate_multiplier)
  const initAllowImage =
    Boolean(group.group_allow_image_generation) &&
    group.allow_image_generation !== false &&
    group.effective_allow_image_generation !== false
  const initImageRateInput =
    group.image_rate_multiplier != null && Number.isFinite(group.image_rate_multiplier)
      ? String(group.image_rate_multiplier)
      : ''
  groupForm.allow_image_generation = initAllowImage
  groupForm.image_rate_multiplier_input = initImageRateInput
  initialGroupAllowImageGeneration.value = initAllowImage
  initialGroupImageRateInput.value = initImageRateInput
  const initDisabledModels = normalizeDisabledModelsClient(group.disabled_models)
  groupForm.disabled_models = [...initDisabledModels]
  initialGroupDisabledModels.value = [...initDisabledModels]
  groupForm.ccs_preferred_model = group.ccs_preferred_model || ''
  groupDisabledModelsSearch.value = ''
  groupDisabledModelCustomInput.value = ''
  void loadGroupModelCandidates(group.group_id)
  groupForm.sort_order = group.sort_order ?? 0
}

async function handleQuickToggleGroupVisibility(group: SubsiteGroupConfig) {
  if (batchSavingGroups.value || savingGroup.value || savingInlineRename.value || savingInlineDesc.value || togglingGroupId.value !== null) return
  // Safety guard: never publish an unconfigured or zero-spread floor-rate group in one click;
  // guide the owner into the edit modal with enabled=true preselected so they set markup first.
  if (!group.enabled && groupNeedsPricingConfirmation(group)) {
    openGroupEditModal(group, { presetEnabled: true })
    return
  }
  const nextEnabled = !group.enabled
  togglingGroupId.value = group.group_id
  try {
    const updated = await subsiteAdminAPI.updateGroup(group.group_id, {
      enabled: nextEnabled,
      display_name: (group.display_name || group.group_name).trim() || group.group_name,
      description: group.description || '',
      hide_description: Boolean(group.hide_description),
      rate_multiplier: clampSubsiteGroupRate(
        group.rate_multiplier,
        group.floor_rate_multiplier,
      ),
      sort_order: group.sort_order ?? 0,
    })
    const idx = groups.value.findIndex((item) => item.group_id === group.group_id)
    if (idx >= 0) {
      groups.value[idx] = {
        ...groups.value[idx],
        ...(updated || {}),
        enabled: updated?.enabled ?? nextEnabled,
        configured: updated?.configured ?? true,
      }
    } else {
      await loadGroups()
    }
    syncOverviewActiveGroupsCount()
    appStore.showSuccess(
      nextEnabled
        ? t('subsiteAdmin.pricing.quickToggle.publishedSuccess', { name: group.display_name || group.group_name })
        : t('subsiteAdmin.pricing.quickToggle.hiddenSuccess', { name: group.display_name || group.group_name }),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    togglingGroupId.value = null
  }
}

type OwnerQuickVisibilityMode = 'show_all' | 'hide_all' | 'keep'
type OwnerQuickPricingMode = 'percent' | 'fixed_delta' | 'reset_floor' | 'keep'

const batchSavingGroups = ref(false)
const pendingBulkGroupsPayload = ref<BatchSubsiteGroupItem[] | null>(null)
const pendingBulkGroupsMessage = ref('')
const ownerQuickSetup = reactive({
  visibility: 'show_all' as OwnerQuickVisibilityMode,
  pricingMode: 'percent' as OwnerQuickPricingMode,
  percentInput: '20',
  deltaInput: '0.05',
})

const ownerQuickVisibilityOptions = computed(() => [
  { value: 'show_all', label: t('subsiteAdmin.pricing.quickSetup.visibilityShowAll') },
  { value: 'hide_all', label: t('subsiteAdmin.pricing.quickSetup.visibilityHideAll') },
  { value: 'keep', label: t('subsiteAdmin.pricing.quickSetup.visibilityKeep') },
])

const ownerQuickPricingOptions = computed(() => [
  { value: 'percent', label: t('subsiteAdmin.pricing.quickSetup.pricingPercent') },
  { value: 'fixed_delta', label: t('subsiteAdmin.pricing.quickSetup.pricingFixedDelta') },
  { value: 'reset_floor', label: t('subsiteAdmin.pricing.quickSetup.pricingResetFloor') },
  { value: 'keep', label: t('subsiteAdmin.pricing.quickSetup.pricingKeep') },
])

const pricingGroupSelection = useTableSelection({
  rows: filteredGroups,
  getId: (row) => row.group_id,
})

const ownerQuickTargetGroups = computed(() => {
  if (pricingGroupSelection.selectedCount.value > 0) {
    const selectedSet = new Set(pricingGroupSelection.selectedIds.value)
    return groups.value.filter((g) => selectedSet.has(g.group_id))
  }
  return hasActiveOwnerPricingFilter.value ? filteredGroups.value : groups.value
})

function clampSubsiteGroupRate(raw: number, floor: number): number {
  const bounded = Math.max(floor, raw)
  const rounded = Math.round(bounded * 10000) / 10000
  return rounded < floor ? floor : rounded
}

function handleQuickApplyGroups() {
  const target = ownerQuickTargetGroups.value
  if (!target.length || batchSavingGroups.value || savingGroup.value || savingInlineRename.value || savingInlineDesc.value || togglingGroupId.value !== null) return
  if (ownerQuickSetup.visibility === 'keep' && ownerQuickSetup.pricingMode === 'keep') {
    appStore.showError(t('subsiteAdmin.pricing.quickSetup.nothingToApply'))
    return
  }

  let percentValue = 0
  let deltaValue = 0
  if (ownerQuickSetup.pricingMode === 'percent') {
    const raw = String(ownerQuickSetup.percentInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed < 0) {
      appStore.showError(t('subsiteAdmin.pricing.quickSetup.invalidPercent'))
      return
    }
    percentValue = parsed
  } else if (ownerQuickSetup.pricingMode === 'fixed_delta') {
    const raw = String(ownerQuickSetup.deltaInput ?? '').trim()
    const parsed = Number(raw)
    if (raw === '' || !Number.isFinite(parsed) || parsed < 0) {
      appStore.showError(t('subsiteAdmin.pricing.quickSetup.invalidDelta'))
      return
    }
    deltaValue = parsed
  }

  const payload: BatchSubsiteGroupItem[] = target.map((g) => {
    const enabled =
      ownerQuickSetup.visibility === 'show_all'
        ? true
        : ownerQuickSetup.visibility === 'hide_all'
          ? false
          : g.enabled

    let rate = g.rate_multiplier
    if (ownerQuickSetup.pricingMode === 'percent') {
      rate = clampSubsiteGroupRate(
        g.floor_rate_multiplier * (1 + percentValue / 100),
        g.floor_rate_multiplier,
      )
    } else if (ownerQuickSetup.pricingMode === 'fixed_delta') {
      rate = clampSubsiteGroupRate(
        g.floor_rate_multiplier + deltaValue,
        g.floor_rate_multiplier,
      )
    } else if (ownerQuickSetup.pricingMode === 'reset_floor') {
      rate = g.floor_rate_multiplier
    } else {
      rate = clampSubsiteGroupRate(g.rate_multiplier, g.floor_rate_multiplier)
    }

    return {
      group_id: g.group_id,
      enabled,
      display_name: (g.display_name || g.group_name).trim() || g.group_name,
      description: g.description || '',
      hide_description: Boolean(g.hide_description),
      rate_multiplier: rate,
      sort_order: g.sort_order ?? 0,
    }
  })

  const summaryParts: string[] = []
  if (ownerQuickSetup.visibility === 'show_all') {
    summaryParts.push(t('subsiteAdmin.pricing.quickSetup.visibilityShowAll'))
  } else if (ownerQuickSetup.visibility === 'hide_all') {
    summaryParts.push(t('subsiteAdmin.pricing.quickSetup.visibilityHideAll'))
  }
  if (ownerQuickSetup.pricingMode === 'percent') {
    summaryParts.push(`${t('subsiteAdmin.pricing.quickSetup.pricingPercent')} +${percentValue}%`)
  } else if (ownerQuickSetup.pricingMode === 'fixed_delta') {
    summaryParts.push(`${t('subsiteAdmin.pricing.quickSetup.pricingFixedDelta')} +${deltaValue}x`)
  } else if (ownerQuickSetup.pricingMode === 'reset_floor') {
    summaryParts.push(t('subsiteAdmin.pricing.quickSetup.pricingResetFloor'))
  }

  pendingBulkGroupsMessage.value = t('subsiteAdmin.pricing.quickSetup.confirmMessage', {
    count: payload.length,
    summary: summaryParts.join(' · '),
  })
  pendingBulkGroupsPayload.value = payload
}

async function confirmQuickApplyGroups() {
  const payload = pendingBulkGroupsPayload.value
  pendingBulkGroupsPayload.value = null
  if (!payload?.length || batchSavingGroups.value || savingGroup.value) return

  // Close any open single-group or inline metadata editor before bulk update so stale pre-batch
  // values cannot overwrite newly committed bulk pricing.
  editingGroup.value = null
  cancelInlineGroupRename()
  cancelInlineGroupDescription()
  batchSavingGroups.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateGroups(payload)
    if (res.items.length > 0) {
      groups.value = res.items
      syncOverviewActiveGroupsCount()
    } else {
      await loadGroups()
    }
    editingGroup.value = null
    appStore.showSuccess(t('subsiteAdmin.pricing.quickSetup.batchSuccess', { count: res.updated_count || payload.length }))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchSavingGroups.value = false
  }
}

function openGroupSortModal() {
  if (isSubsiteReadOnly.value) return
  groupSortModalOpen.value = true
}

function openChannelStatusSortModal() {
  if (isSubsiteReadOnly.value) return
  channelStatusSortModalOpen.value = true
}

function handleChannelStatusSortSaved(prefs: SubsiteDisplayPreferences) {
  displayPreferencesCardRef.value?.syncChannelStatusOrder?.(prefs.channel_status_group_order ?? [])
}

async function handleGroupSortSaved() {
  await loadGroups()
  selfOperatedPanelRef.value?.refresh?.()
}

async function handleSaveGroup() {
  const g = editingGroup.value
  if (!g || groupRateError.value || groupImageRateError.value || batchSavingGroups.value) return
  const displayName = groupForm.display_name.trim()
  if (!displayName) {
    appStore.showError(t('subsiteAdmin.pricing.displayNameRequired'))
    return
  }
  const parsedRate = parsedGroupRateMultiplier.value
  if (parsedRate === null) return
  const rawSortOrder = Number(groupForm.sort_order)
  if (!Number.isInteger(rawSortOrder) || rawSortOrder < 0 || rawSortOrder > 1000000) {
    appStore.showError(t('subsiteAdmin.pricing.sortOrder.invalidInput'))
    return
  }
  const payload: UpdateSubsiteGroupRequest = {
    enabled: groupForm.enabled,
    display_name: displayName,
    description: groupForm.description.trim(),
    hide_description: groupForm.hide_description,
    rate_multiplier: parsedRate,
    ccs_preferred_model: groupForm.ccs_preferred_model.trim(),
    sort_order: rawSortOrder,
  }
  if (g.group_allow_image_generation) {
    if (groupForm.allow_image_generation !== initialGroupAllowImageGeneration.value) {
      payload.allow_image_generation = groupForm.allow_image_generation
    }
    const rawImageRate = String(groupForm.image_rate_multiplier_input ?? '').trim()
    if (rawImageRate !== initialGroupImageRateInput.value) {
      payload.image_rate_multiplier = rawImageRate === '' ? null : Number(rawImageRate)
    }
  }
  const normalizedDisabledModels = normalizeDisabledModelsClient(groupForm.disabled_models)
  if (!sameDisabledModelsList(normalizedDisabledModels, initialGroupDisabledModels.value)) {
    payload.disabled_models = normalizedDisabledModels
  }
  savingGroup.value = true
  try {
    await subsiteAdminAPI.updateGroup(g.group_id, payload)
    editingGroup.value = null
    appStore.showSuccess(t('subsiteAdmin.pricing.saveSuccess'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingGroup.value = false
  }
}

// ==================== Downstream Users ====================
const SUBSITE_USERS_HIDE_DISABLED_KEY = 'subsite-admin-users-hide-disabled'
const SUBSITE_USERS_HIDE_UNRECHARGED_KEY = 'subsite-admin-users-hide-unrecharged'
function loadSubsiteUsersHideDisabled(): boolean {
  try {
    return localStorage.getItem(SUBSITE_USERS_HIDE_DISABLED_KEY) === 'true'
  } catch {
    return false
  }
}
function saveSubsiteUsersHideDisabled(value: boolean) {
  try {
    localStorage.setItem(SUBSITE_USERS_HIDE_DISABLED_KEY, value ? 'true' : 'false')
  } catch {
    // Ignore storage quota / privacy mode errors.
  }
}
function loadSubsiteUsersHideUnrecharged(): boolean {
  try {
    return localStorage.getItem(SUBSITE_USERS_HIDE_UNRECHARGED_KEY) === 'true'
  } catch {
    return false
  }
}
function saveSubsiteUsersHideUnrecharged(value: boolean) {
  try {
    localStorage.setItem(SUBSITE_USERS_HIDE_UNRECHARGED_KEY, value ? 'true' : 'false')
  } catch {
    // Ignore storage quota / privacy mode errors.
  }
}

const users = ref<SubsiteDownstreamUser[]>([])
const usersTotal = ref(0)
const usersLoading = ref(false)
const usersLoaded = ref(false)
const usersQuery = reactive({
  page: 1,
  page_size: 20,
  search: '',
  status: '',
  hide_disabled: loadSubsiteUsersHideDisabled(),
  hide_unrecharged: loadSubsiteUsersHideUnrecharged(),
  balance_disabled: '',
  sort_by: 'created_at' as SubsiteUserSortBy,
  sort_order: 'desc' as 'asc' | 'desc',
})

const SUBSITE_USER_SORT_KEYS = new Set<SubsiteUserSortBy>([
  'id',
  'email',
  'username',
  'status',
  'balance',
  'total_recharged',
  'total_funded',
  'total_spent',
  'last_active_at',
  'last_login_at',
  'created_at',
])

function effectiveUserLastActiveAt(
  user: Pick<SubsiteDownstreamUser, 'last_active_at' | 'last_login_at'>,
): string | null {
  return user.last_active_at || user.last_login_at || null
}

function formatUserActivityTooltip(
  user: Pick<SubsiteDownstreamUser, 'last_active_at' | 'last_login_at'>,
): string | undefined {
  const activeAt = effectiveUserLastActiveAt(user)
  const loginAt = user.last_login_at || null
  if (!activeAt && !loginAt) return undefined
  const lines: string[] = []
  if (activeAt) {
    lines.push(`${t('subsiteAdmin.users.columns.lastActiveAt')}: ${formatSubsiteDateTime(activeAt)}`)
  }
  lines.push(
    `${t('subsiteAdmin.users.columns.lastLoginAt')}: ${loginAt ? formatSubsiteDateTime(loginAt) : t('subsiteAdmin.users.neverLoggedIn')}`,
  )
  return lines.join('\n')
}

const userSortOptions = computed(() => [
  { value: 'created_at', label: t('subsiteAdmin.users.sort.createdAt') },
  { value: 'last_active_at', label: t('subsiteAdmin.users.sort.lastActiveAt') },
  { value: 'last_login_at', label: t('subsiteAdmin.users.sort.lastLoginAt') },
  { value: 'id', label: t('subsiteAdmin.users.sort.id') },
  { value: 'balance', label: t('subsiteAdmin.users.sort.balance') },
  { value: 'total_funded', label: t('subsiteAdmin.users.sort.totalFunded') },
  { value: 'total_recharged', label: t('subsiteAdmin.users.sort.totalRecharged') },
  { value: 'total_spent', label: t('subsiteAdmin.users.sort.totalSpent') },
  { value: 'status', label: t('subsiteAdmin.users.sort.status') },
  { value: 'email', label: t('subsiteAdmin.users.sort.email') },
])

const usersTableSortKey = computed(() => {
  if (usersQuery.sort_by === 'email' || usersQuery.sort_by === 'id' || usersQuery.sort_by === 'username') {
    return 'user'
  }
  if (usersQuery.sort_by === 'total_funded' || usersQuery.sort_by === 'total_recharged') {
    return 'funding_breakdown'
  }
  return usersQuery.sort_by
})

function mapUsersTableSortKey(key: string): SubsiteUserSortBy {
  if (key === 'user') return 'email'
  if (key === 'funding_breakdown') return 'total_funded'
  if (SUBSITE_USER_SORT_KEYS.has(key as SubsiteUserSortBy)) {
    return key as SubsiteUserSortBy
  }
  return 'created_at'
}

function handleUsersTableSort(key: string, order: 'asc' | 'desc') {
  usersQuery.sort_by = mapUsersTableSortKey(key)
  usersQuery.sort_order = order
  usersQuery.page = 1
  void loadUsers()
}

function handleMobileUsersSortChange(value: string | number | boolean | null) {
  const next = typeof value === 'string' ? value : ''
  if (!SUBSITE_USER_SORT_KEYS.has(next as SubsiteUserSortBy)) return
  usersQuery.sort_by = next as SubsiteUserSortBy
  usersQuery.page = 1
  void loadUsers()
}

function toggleUsersSortOrder() {
  usersQuery.sort_order = usersQuery.sort_order === 'asc' ? 'desc' : 'asc'
  usersQuery.page = 1
  void loadUsers()
}
const createUserModalOpen = ref(false)

function openCreateUserModal() {
  createUserModalOpen.value = true
}

function closeCreateUserModal() {
  createUserModalOpen.value = false
}

async function handleCreateUserCompleted() {
  usersQuery.page = 1
  await Promise.all([loadUsers(), loadOverview()])
}

function handleUsersHideDisabledChange(value: boolean) {
  usersQuery.hide_disabled = Boolean(value)
  if (usersQuery.hide_disabled && usersQuery.status === 'disabled') {
    usersQuery.status = ''
  }
  saveSubsiteUsersHideDisabled(usersQuery.hide_disabled)
  handleUsersSearch()
}

function handleUsersHideUnrechargedChange(value: boolean) {
  usersQuery.hide_unrecharged = Boolean(value)
  saveSubsiteUsersHideUnrecharged(usersQuery.hide_unrecharged)
  handleUsersSearch()
}

function handleUsersStatusFilterChange() {
  if (usersQuery.status === 'disabled' && usersQuery.hide_disabled) {
    usersQuery.hide_disabled = false
    saveSubsiteUsersHideDisabled(false)
  }
  handleUsersSearch()
}

const userStatusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.users.statusFilterAll') },
  { value: 'active', label: t('subsiteAdmin.users.statusActive') },
  { value: 'disabled', label: t('subsiteAdmin.users.statusDisabled') },
])

const userBalanceFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.users.balanceFilterAll') },
  { value: 'false', label: t('subsiteAdmin.users.balanceFilterActive') },
  { value: 'true', label: t('subsiteAdmin.users.balanceFilterDisabled') },
])

const managingUser = ref<SubsiteDownstreamUser | null>(null)
const managingRestrictGroups = ref(false)
const managingAllowedGroups = ref<number[]>([])
const managingUserKeys = ref<SubsiteDownstreamUserApiKey[]>([])
const managingUserKeysLoading = ref(false)
let manageUserRequestSeq = 0
let manageUserBalanceMutationSeq = 0
let manageUserNoteMutationSeq = 0
const managingUserBalanceOverride = { userId: 0, seq: 0, value: false }
const updatingUserStatus = ref(false)
const confirmDisableUserOpen = ref(false)
const savingAllowedGroups = ref(false)
const managingUserNote = ref('')
let managingUserNoteDirty = false
const savingUserNote = ref(false)
const newUserRateGroupId = ref<number | null>(null)
const newUserRateValue = ref<string>('1')
let newUserRateManuallyEdited = false
let newUserRateGroupSwitched = false
const savingUserRate = ref(false)
const managingUserAffiliateRateInput = ref('')
const managingUserHasAffiliateOverride = ref(false)
const managingUserAffiliateRateLoadFailed = ref(false)
const savingUserAffiliateRate = ref(false)
const resettingPassword = ref(false)
const resetPasswordReceipt = ref<ResetSubsiteUserPasswordResponse | null>(null)
const pendingDisableKey = ref<SubsiteDownstreamUserApiKey | null>(null)
const disablingUserKey = ref(false)
const pendingRestoreKey = ref<SubsiteDownstreamUserApiKey | null>(null)
const pendingSoftDeleteUser = ref<SubsiteDownstreamUser | null>(null)
const resetPasswordForm = reactive({
  reason: '',
})

const managingUserRatesList = computed(() => {
  const rates = managingUser.value?.group_rates || {}
  return Object.entries(rates).map(([gid, rate]) => {
    const groupId = Number(gid)
    const found = effectiveAssignableGroups.value.find((g) => g.group_id === groupId)
    const label = found?.display_name || found?.group_name || `#${groupId}`
    return {
      groupId,
      groupName: found?.is_self_operated
        ? `${label} [${t('subsiteAdmin.users.selfOperatedGroupBadge')}]`
        : label,
      rate: Number(rate),
    }
  })
})

const selectedUserRateGroup = computed(() =>
  newUserRateGroupId.value != null
    ? effectiveAssignableGroups.value.find((g) => g.group_id === newUserRateGroupId.value) ?? null
    : null,
)

const parsedNewUserRate = computed<number | null>(() => {
  const raw = String(newUserRateValue.value ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})

const newUserRateError = computed<string>(() => {
  const group = selectedUserRateGroup.value
  if (!group) return ''
  const val = parsedNewUserRate.value
  if (group.is_self_operated) {
    if (val === null || val <= 0 || val > 999999) {
      return t('subsiteAdmin.users.exclusiveRateSelfOperatedInvalid')
    }
    return ''
  }
  if (val === null || val <= 0 || val < group.floor_rate_multiplier || val > 999999) {
    return t('subsiteAdmin.pricing.rateOutOfBounds', {
      floor: group.floor_rate_multiplier,
    })
  }
  return ''
})

function defaultUserRateForGroup(
  groupId: number,
  userRates?: Record<number, number> | null,
): number {
  const existing = userRates?.[groupId]
  if (existing != null && Number.isFinite(Number(existing))) {
    return Number(existing)
  }
  const group = effectiveAssignableGroups.value.find((g) => g.group_id === groupId)
  return group?.rate_multiplier ?? 1
}

watch(newUserRateGroupId, (gid) => {
  if (gid == null) return
  newUserRateValue.value = String(defaultUserRateForGroup(gid, managingUser.value?.group_rates))
})

let usersLoadSeq = 0

async function loadUsers() {
  const seq = ++usersLoadSeq
  usersLoading.value = true
  try {
    const search = usersQuery.search.trim()
    const res = await subsiteAdminAPI.listUsers({
      page: usersQuery.page,
      page_size: usersQuery.page_size,
      sort_by: usersQuery.sort_by,
      sort_order: usersQuery.sort_order,
      ...(search ? { search } : {}),
      ...(usersQuery.status ? { status: usersQuery.status } : {}),
      ...(usersQuery.hide_disabled ? { exclude_disabled: true } : {}),
      ...(usersQuery.hide_unrecharged ? { exclude_unrecharged: true } : {}),
      ...(usersQuery.balance_disabled ? { balance_disabled: usersQuery.balance_disabled } : {}),
    })
    if (seq !== usersLoadSeq) return
    users.value = res.items || []
    usersTotal.value = res.total ?? users.value.length
    usersLoaded.value = true
  } catch (error) {
    if (seq !== usersLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === usersLoadSeq) {
      usersLoading.value = false
    }
  }
}

const clawbackModalOpen = ref(false)
const hasOpenedClawbackModal = ref(false)
const clawbackTargetUser = ref<SubsiteDownstreamUser | null>(null)

function openClawbackModal(user: SubsiteDownstreamUser | null) {
  clawbackTargetUser.value = user
  hasOpenedClawbackModal.value = true
  clawbackModalOpen.value = true
}

function closeClawbackModal() {
  clawbackModalOpen.value = false
  clawbackTargetUser.value = null
}

async function handleClawbackCompleted(result: SubsiteClawbackCompletedEvent) {
  const tasks: Promise<unknown>[] = [loadOverview()]
  if (usersLoaded.value) {
    tasks.push(loadUsers())
  }
  if (managingUser.value && managingUser.value.id === result.userId) {
    tasks.push(
      subsiteAdminAPI
        .getUser(result.userId)
        .then((fresh) => {
          if (managingUser.value && managingUser.value.id === result.userId) {
            managingUser.value = { ...fresh, group_rates: { ...(fresh.group_rates || {}) } }
          }
        })
        .catch(() => undefined),
    )
  }
  await Promise.all(tasks)
  void authStore.refreshUser?.({ force: true })
}

function handleUsersSearch() {
  usersQuery.page = 1
  void loadUsers()
}

function handleUsersPageChange(page: number) {
  usersQuery.page = page
  void loadUsers()
}

function handleUsersPageSizeChange(pageSize: number) {
  usersQuery.page_size = pageSize
  usersQuery.page = 1
  void loadUsers()
}

async function openManageUserModal(user: SubsiteDownstreamUser) {
  const reqSeq = ++manageUserRequestSeq
  const balanceOverrideAtStart = manageUserBalanceMutationSeq
  const noteMutationAtStart = manageUserNoteMutationSeq
  managingUser.value = { ...user, group_rates: { ...(user.group_rates || {}) } }
  managingRestrictGroups.value = Array.isArray(user.allowed_groups)
  managingAllowedGroups.value = Array.isArray(user.allowed_groups) ? [...user.allowed_groups] : []
  managingUserNoteDirty = false
  managingUserNote.value = user.note || ''
  managingUserKeys.value = []
  managingUserKeysLoading.value = true
  resetPasswordForm.reason = ''
  resetPasswordReceipt.value = null
  managingUserAffiliateRateInput.value = ''
  managingUserHasAffiliateOverride.value = false
  managingUserAffiliateRateLoadFailed.value = false

  if (!groupsLoaded.value) {
    await loadGroups()
    if (reqSeq !== manageUserRequestSeq) return
  }
  const initialRateGroupId = effectiveAssignableGroups.value[0]?.group_id ?? null
  newUserRateManuallyEdited = false
  newUserRateGroupSwitched = false
  newUserRateGroupId.value = initialRateGroupId
  newUserRateValue.value =
    initialRateGroupId != null
      ? String(defaultUserRateForGroup(initialRateGroupId, user.group_rates))
      : '1'

  try {
    const [detail, keys, affiliateRatesResult] = await Promise.all([
      subsiteAdminAPI.getUser(user.id).catch(() => user),
      subsiteAdminAPI.listUserApiKeys(user.id),
      subsiteAdminAPI.listAffiliateUserRates
        ? subsiteAdminAPI
            .listAffiliateUserRates({ page: 1, page_size: 20, search: user.email || String(user.id) })
            .then((data) => ({ ok: true as const, data }))
            .catch(() => ({ ok: false as const, data: null }))
        : Promise.resolve({ ok: true as const, data: null }),
      loadAssignableGroups(true),
    ])
    if (reqSeq !== manageUserRequestSeq || managingUser.value?.id !== user.id) return
    const preserveBalanceDisabled =
      managingUserBalanceOverride.userId === user.id && managingUserBalanceOverride.seq > balanceOverrideAtStart
    const preserveSavedNote = manageUserNoteMutationSeq > noteMutationAtStart
    const currentNote = managingUser.value.note
    managingUser.value = {
      ...detail,
      ...(preserveBalanceDisabled ? { balance_disabled: managingUserBalanceOverride.value } : {}),
      ...(preserveSavedNote ? { note: currentNote } : {}),
      group_rates: { ...(detail.group_rates || {}) },
    }
    managingRestrictGroups.value = Array.isArray(detail.allowed_groups)
    managingAllowedGroups.value = Array.isArray(detail.allowed_groups) ? [...detail.allowed_groups] : []
    if (!managingUserNoteDirty && !preserveSavedNote) {
      managingUserNote.value = detail.note || ''
    }
    managingUserKeys.value = keys
    if (
      !newUserRateManuallyEdited &&
      !newUserRateGroupSwitched &&
      newUserRateGroupId.value === initialRateGroupId
    ) {
      if (newUserRateGroupId.value == null) {
        if (effectiveAssignableGroups.value.length > 0) {
          const firstGroup = effectiveAssignableGroups.value[0]
          newUserRateGroupId.value = firstGroup.group_id
          newUserRateValue.value = String(defaultUserRateForGroup(firstGroup.group_id, detail.group_rates))
        }
      } else {
        const refreshedGroup = effectiveAssignableGroups.value.find(
          (g) => g.group_id === newUserRateGroupId.value,
        )
        if (refreshedGroup) {
          newUserRateValue.value = String(defaultUserRateForGroup(refreshedGroup.group_id, detail.group_rates))
        } else if (effectiveAssignableGroups.value.length > 0) {
          const firstGroup = effectiveAssignableGroups.value[0]
          newUserRateGroupId.value = firstGroup.group_id
          newUserRateValue.value = String(defaultUserRateForGroup(firstGroup.group_id, detail.group_rates))
        } else {
          newUserRateGroupId.value = null
          newUserRateValue.value = '1'
        }
      }
    }
    if (!affiliateRatesResult.ok) {
      managingUserAffiliateRateLoadFailed.value = true
    } else {
      const matchAffiliate = affiliateRatesResult.data?.items?.find((item) => item.user_id === user.id)
      if (matchAffiliate && matchAffiliate.rate_percent !== null && matchAffiliate.rate_percent !== undefined) {
        managingUserHasAffiliateOverride.value = true
        managingUserAffiliateRateInput.value = String(matchAffiliate.rate_percent)
      }
    }
  } catch (error) {
    if (reqSeq !== manageUserRequestSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (reqSeq === manageUserRequestSeq) {
      managingUserKeysLoading.value = false
    }
  }
}

async function handleSaveManagedUserAffiliateRate() {
  if (!managingUser.value || isSubsiteReadOnly.value) return
  const reqSeq = manageUserRequestSeq
  const targetUserId = managingUser.value.id
  const trimmed = String(managingUserAffiliateRateInput.value ?? '').trim()
  const parsed = Number(trimmed)
  if (trimmed === '' || !Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
    appStore.showError(t('subsiteAdmin.users.inviteRebateInvalid'))
    return
  }
  savingUserAffiliateRate.value = true
  try {
    await subsiteAdminAPI.setUserAffiliateRate(targetUserId, parsed)
    if (reqSeq === manageUserRequestSeq && managingUser.value?.id === targetUserId) {
      managingUserHasAffiliateOverride.value = true
      managingUserAffiliateRateLoadFailed.value = false
      managingUserAffiliateRateInput.value = String(parsed)
    }
    appStore.showSuccess(t('subsiteAdmin.users.inviteRebateSaved'))
    void affiliatePanelRef.value?.refresh?.()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserAffiliateRate.value = false
  }
}

async function handleClearManagedUserAffiliateRate() {
  if (!managingUser.value || isSubsiteReadOnly.value) return
  const reqSeq = manageUserRequestSeq
  const targetUserId = managingUser.value.id
  savingUserAffiliateRate.value = true
  try {
    await subsiteAdminAPI.deleteUserAffiliateRate(targetUserId)
    if (reqSeq === manageUserRequestSeq && managingUser.value?.id === targetUserId) {
      managingUserHasAffiliateOverride.value = false
      managingUserAffiliateRateLoadFailed.value = false
      managingUserAffiliateRateInput.value = ''
    }
    appStore.showSuccess(t('subsiteAdmin.users.inviteRebateCleared'))
    void affiliatePanelRef.value?.refresh?.()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserAffiliateRate.value = false
  }
}

function closeManageUserModal() {
  manageUserRequestSeq += 1
  newUserRateManuallyEdited = false
  newUserRateGroupSwitched = false
  managingUser.value = null
  managingRestrictGroups.value = false
  managingAllowedGroups.value = []
  managingUserNoteDirty = false
  managingUserNote.value = ''
  savingUserNote.value = false
  managingUserKeys.value = []
  managingUserKeysLoading.value = false
  userApiKeySelection.clear()
  resetPasswordReceipt.value = null
}

function toggleMobileUserSelected(userId: number, selected: boolean) {
  const current = new Set(userSelection.selectedIds.value)
  if (selected) current.add(userId)
  else current.delete(userId)
  userSelection.setSelectedIds([...current])
}

const disableUserDialogOpen = ref(false)
const disableDialogTargetUser = ref<SubsiteDownstreamUser | null>(null)
const disableDialogBatchIds = ref<number[]>([])

function openSingleDisableDialog(user: SubsiteDownstreamUser) {
  disableDialogTargetUser.value = user
  disableDialogBatchIds.value = []
  disableUserDialogOpen.value = true
}

function closeDisableUserDialog() {
  disableUserDialogOpen.value = false
  disableDialogTargetUser.value = null
  disableDialogBatchIds.value = []
}

async function handleDisableUserCompleted(payload: { userId?: number; successIds?: number[] }) {
  if (payload.successIds && payload.successIds.length > 0) {
    userSelection.removeMany(payload.successIds)
  }
  const tasks: Promise<unknown>[] = [loadOverview(), loadUsers()]
  if (managingUser.value && (payload.userId === managingUser.value.id || payload.successIds?.includes(managingUser.value.id))) {
    const uid = managingUser.value.id
    tasks.push(
      subsiteAdminAPI
        .getUser(uid)
        .then((fresh) => {
          if (managingUser.value && managingUser.value.id === uid) {
            managingUser.value = { ...fresh, group_rates: { ...(fresh.group_rates || {}) } }
          }
        })
        .catch(() => undefined),
    )
  }
  await Promise.all(tasks)
  void authStore.refreshUser?.({ force: true })
}

async function quickEnableUser(user: SubsiteDownstreamUser) {
  updatingUserStatus.value = true
  try {
    const updated = await subsiteAdminAPI.updateUserStatus(user.id, 'active')
    if (managingUser.value?.id === user.id) {
      managingUser.value.status = updated.status
    }
    appStore.showSuccess(t('subsiteAdmin.users.statusUpdated'))
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingUserStatus.value = false
  }
}

const balanceFreezeDialogOpen = ref(false)
const balanceFreezeTargetUser = ref<SubsiteDownstreamUser | null>(null)
const balanceFreezeBatchIds = ref<number[]>([])
const balanceFreezeTargetDisabled = ref(true)

function openSingleBalanceFreezeDialog(user: SubsiteDownstreamUser, nextDisabled: boolean) {
  balanceFreezeTargetUser.value = user
  balanceFreezeBatchIds.value = []
  balanceFreezeTargetDisabled.value = nextDisabled
  balanceFreezeDialogOpen.value = true
}

function openUsersBatchBalanceDialog(nextDisabled: boolean) {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  balanceFreezeTargetUser.value = null
  balanceFreezeBatchIds.value = [...userSelection.selectedIds.value]
  balanceFreezeTargetDisabled.value = nextDisabled
  balanceFreezeDialogOpen.value = true
}

function closeBalanceFreezeDialog() {
  balanceFreezeDialogOpen.value = false
  balanceFreezeTargetUser.value = null
  balanceFreezeBatchIds.value = []
}

async function handleBalanceFreezeCompleted(payload: { user?: SubsiteDownstreamUser; successIds?: number[] }) {
  if (payload.successIds && payload.successIds.length > 0) {
    userSelection.removeMany(payload.successIds)
  }
  const tasks: Promise<unknown>[] = [loadUsers()]
  if (managingUser.value) {
    const uid = managingUser.value.id
    if (payload.user && payload.user.id === uid) {
      const nextVal = Boolean(payload.user.balance_disabled)
      managingUserBalanceOverride.userId = uid
      managingUserBalanceOverride.seq = ++manageUserBalanceMutationSeq
      managingUserBalanceOverride.value = nextVal
      managingUser.value.balance_disabled = nextVal
    } else if (payload.successIds?.includes(uid)) {
      const mutationSeq = ++manageUserBalanceMutationSeq
      tasks.push(
        subsiteAdminAPI
          .getUser(uid)
          .then((fresh) => {
            if (managingUser.value?.id === uid && mutationSeq >= managingUserBalanceOverride.seq) {
              managingUserBalanceOverride.userId = uid
              managingUserBalanceOverride.seq = mutationSeq
              managingUserBalanceOverride.value = Boolean(fresh.balance_disabled)
              managingUser.value.balance_disabled = Boolean(fresh.balance_disabled)
            }
          })
          .catch(() => undefined),
      )
    }
  }
  await Promise.all(tasks)
}

function requestToggleUserStatus() {
  if (!managingUser.value) return
  if (managingUser.value.status === 'active') {
    openSingleDisableDialog(managingUser.value)
  } else {
    void confirmToggleUserStatus('active')
  }
}

async function confirmToggleUserStatus(nextStatus: 'active' | 'disabled') {
  confirmDisableUserOpen.value = false
  if (!managingUser.value) return
  const targetUserId = managingUser.value.id
  updatingUserStatus.value = true
  try {
    const updated = await subsiteAdminAPI.updateUserStatus(targetUserId, nextStatus)
    if (managingUser.value?.id === targetUserId) {
      managingUser.value.status = updated.status
    }
    appStore.showSuccess(t('subsiteAdmin.users.statusUpdated'))
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingUserStatus.value = false
  }
}

async function handleSaveAllowedGroups() {
  if (!managingUser.value) return
  const targetUserId = managingUser.value.id
  savingAllowedGroups.value = true
  try {
    const payload = managingRestrictGroups.value
      ? managingAllowedGroups.value.map(Number)
      : null
    const updated = await subsiteAdminAPI.updateUserAllowedGroups(targetUserId, payload)
    if (managingUser.value?.id === targetUserId) {
      managingUser.value.allowed_groups = updated.allowed_groups
      managingRestrictGroups.value = Array.isArray(updated.allowed_groups)
      managingAllowedGroups.value = Array.isArray(updated.allowed_groups)
        ? [...updated.allowed_groups]
        : []
    }
    appStore.showSuccess(t('subsiteAdmin.users.allowedGroupsSaved'))
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingAllowedGroups.value = false
  }
}

async function handleSaveUserNote() {
  if (!managingUser.value || isSubsiteReadOnly.value) return
  const targetUserId = managingUser.value.id
  const note = String(managingUserNote.value ?? '').trim()
  savingUserNote.value = true
  try {
    const updated = await subsiteAdminAPI.updateUserNote(targetUserId, note)
    const savedNote = updated.note ?? note
    manageUserNoteMutationSeq += 1
    if (managingUser.value?.id === targetUserId) {
      managingUser.value.note = savedNote
      managingUserNote.value = savedNote
      managingUserNoteDirty = false
    }
    const row = users.value.find((u) => u.id === targetUserId)
    if (row) row.note = savedNote
    appStore.showSuccess(t('subsiteAdmin.users.noteSaved'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserNote.value = false
  }
}

async function handleSetUserGroupRate() {
  if (!managingUser.value || !newUserRateGroupId.value) return
  const targetUserId = managingUser.value.id
  const targetGroupId = newUserRateGroupId.value
  const parsedRate = parsedNewUserRate.value
  const group = effectiveAssignableGroups.value.find((g) => g.group_id === targetGroupId)
  if (group) {
    if (group.is_self_operated) {
      if (parsedRate === null || parsedRate <= 0 || parsedRate > 999999) {
        appStore.showError(t('subsiteAdmin.users.exclusiveRateSelfOperatedInvalid'))
        return
      }
    } else if (
      parsedRate === null ||
      parsedRate <= 0 ||
      parsedRate < group.floor_rate_multiplier ||
      parsedRate > 999999
    ) {
      appStore.showError(
        t('subsiteAdmin.pricing.rateOutOfBounds', {
          floor: group.floor_rate_multiplier,
        }),
      )
      return
    }
  } else if (parsedRate === null || parsedRate <= 0 || parsedRate > 999999) {
    return
  }
  const targetRateValue = parsedRate
  savingUserRate.value = true
  try {
    await subsiteAdminAPI.setUserGroupRate(
      targetUserId,
      targetGroupId,
      targetRateValue,
    )
    if (managingUser.value?.id === targetUserId) {
      managingUser.value.group_rates = {
        ...(managingUser.value.group_rates || {}),
        [targetGroupId]: targetRateValue,
      }
    }
    appStore.showSuccess(t('subsiteAdmin.users.exclusiveRateSaved'))
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserRate.value = false
  }
}

async function handleDeleteUserGroupRate(groupId: number) {
  if (!managingUser.value) return
  const targetUserId = managingUser.value.id
  try {
    await subsiteAdminAPI.deleteUserGroupRate(targetUserId, groupId)
    if (managingUser.value?.id === targetUserId) {
      const next = { ...(managingUser.value.group_rates || {}) }
      delete next[groupId]
      managingUser.value.group_rates = next
    }
    appStore.showSuccess(t('subsiteAdmin.users.exclusiveRateDeleted'))
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function handleResetUserPassword() {
  if (!managingUser.value) return
  if (!resetPasswordForm.reason.trim()) {
    appStore.showError(t('subsiteAdmin.users.resetReasonRequired'))
    return
  }
  const targetUserId = managingUser.value.id
  resettingPassword.value = true
  try {
    const res = await subsiteAdminAPI.resetUserPassword(targetUserId, {
      mode: 'reset_link',
      reason: resetPasswordForm.reason.trim(),
    })
    if (managingUser.value?.id === targetUserId) {
      resetPasswordReceipt.value = res
      resetPasswordForm.reason = ''
    }
    appStore.showSuccess(
      res.email_sent && !res.reset_url
        ? t('subsiteAdmin.users.resetEmailSentNotice')
        : t('subsiteAdmin.users.resetPasswordSuccess'),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    resettingPassword.value = false
  }
}

function restoreBlockedReasonTooltip(key: SubsiteDownstreamUserApiKey): string {
  if (key.restore_blocked_reason === 'platform_locked') {
    return t('subsiteAdmin.users.restoreKeyPlatformLockedHint')
  }
  return t('subsiteAdmin.users.restoreKeyBlockedHint')
}

function requestRestoreUserApiKey(key: SubsiteDownstreamUserApiKey) {
  if (isSubsiteReadOnly.value || !key.can_restore) return
  pendingRestoreKey.value = key
}

function softDeleteUserTooltip(user: SubsiteDownstreamUser): string {
  if (user.can_soft_delete) {
    return t('subsiteAdmin.users.softDelete.button')
  }
  return formatSubsiteSoftDeleteBlockReasons(user.soft_delete_block_reasons, t, te)
}

const selectedUsersOnPage = computed(() => {
  const idSet = new Set(userSelection.selectedIds.value)
  return users.value.filter((u) => idSet.has(u.id))
})

const selectedDeletableUsers = computed(() =>
  selectedUsersOnPage.value.filter((u) => Boolean(u.can_soft_delete)),
)

const pendingBatchSoftDeleteUsers = ref<SubsiteDownstreamUser[]>([])

function openSoftDeleteUserDialog(user: SubsiteDownstreamUser) {
  if (isSubsiteReadOnly.value || !user.can_soft_delete) return
  pendingBatchSoftDeleteUsers.value = []
  pendingSoftDeleteUser.value = user
}

function openUsersBatchSoftDeleteDialog() {
  if (isSubsiteReadOnly.value || selectedDeletableUsers.value.length === 0) return
  pendingSoftDeleteUser.value = null
  pendingBatchSoftDeleteUsers.value = [...selectedUsersOnPage.value]
}

function closeSoftDeleteUserDialog() {
  pendingSoftDeleteUser.value = null
  pendingBatchSoftDeleteUsers.value = []
}

async function handleSoftDeleteUserCompleted(deletedUserId: number) {
  await handleBatchSoftDeleteUsersCompleted([deletedUserId])
}

async function handleBatchSoftDeleteUsersCompleted(deletedUserIds: number[]) {
  if (deletedUserIds.length === 0) return
  userSelection.removeMany(deletedUserIds)
  if (managingUser.value && deletedUserIds.includes(managingUser.value.id)) {
    closeManageUserModal()
  }
  const remainingCount = users.value.filter((u) => !deletedUserIds.includes(u.id)).length
  if (remainingCount === 0 && usersQuery.page > 1) {
    usersQuery.page -= 1
  }
  await Promise.all([loadUsers(), loadOverview()])
}

async function confirmDisableUserApiKey(reason = '') {
  const key = pendingDisableKey.value
  const user = managingUser.value
  if (!key || !user || disablingUserKey.value) return
  const trimmedReason = typeof reason === 'string' ? reason.trim() : ''
  disablingUserKey.value = true
  try {
    if (trimmedReason) {
      await subsiteAdminAPI.disableUserApiKey(user.id, key.id, trimmedReason)
    } else {
      await subsiteAdminAPI.disableUserApiKey(user.id, key.id)
    }
    key.status = 'disabled'
    key.disable_reason = trimmedReason
    key.disabled_at = new Date().toISOString()
    key.can_restore = true
    key.restore_blocked_reason = ''
    pendingDisableKey.value = null
    appStore.showSuccess(t('subsiteAdmin.users.disableKeySuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    disablingUserKey.value = false
  }
}

async function confirmRestoreUserApiKey() {
  const key = pendingRestoreKey.value
  const user = managingUser.value
  pendingRestoreKey.value = null
  if (!key || !user) return
  try {
    const res = await subsiteAdminAPI.restoreUserApiKey(user.id, key.id)
    key.status = res?.status || 'active'
    key.disable_reason = ''
    key.disabled_at = null
    key.can_restore = false
    key.restore_blocked_reason = ''
    appStore.showSuccess(t('subsiteAdmin.users.restoreKeySuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

// ==================== Finance: Ledger, Audit ====================
const ledgerStatusOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.ledgerStatusAll') },
  { value: 'frozen', label: t('subsiteAdmin.finance.ledgerStatus.frozen') },
  { value: 'thawed', label: t('subsiteAdmin.finance.ledgerStatus.thawed') },
  { value: 'settled', label: t('subsiteAdmin.finance.ledgerStatus.settled') },
  { value: 'reversed', label: t('subsiteAdmin.finance.ledgerStatus.reversed') },
])

const ledgerSourceTypeOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.ledgerSourceTypes.all') },
  ...SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES.map((sourceType) => ({
    value: sourceType,
    label: t(`subsiteAdmin.finance.ledgerSourceTypes.${sourceType}`),
  })),
])

function ledgerSourceTypeLabel(sourceType: string | null | undefined): string {
  const key = (sourceType || '').trim()
  if (!key) return '—'
  return translateOptional(`subsiteAdmin.finance.ledgerSourceTypes.${key}`, key)
}

const ledgerItems = ref<SubsiteCommissionLedgerItem[]>([])
const ledgerTotal = ref(0)
const ledgerLoading = ref(false)
const ledgerQuery = reactive({ page: 1, page_size: 20, status: '', source_type: '', search: '' })

const auditLogs = ref<SubsiteAuditLogItem[]>([])
const auditTotal = ref(0)
const auditLoading = ref(false)
const auditQuery = reactive({ page: 1, page_size: 20 })

async function loadLedger() {
  ledgerLoading.value = true
  try {
    const search = ledgerQuery.search.trim()
    const res = await subsiteAdminAPI.listCommissionLedger({
      page: ledgerQuery.page,
      page_size: ledgerQuery.page_size,
      ...(ledgerQuery.status ? { status: ledgerQuery.status } : {}),
      ...(ledgerQuery.source_type ? { source_type: ledgerQuery.source_type } : {}),
      ...(search ? { search } : {}),
    })
    ledgerItems.value = res.items || []
    ledgerTotal.value = res.total ?? ledgerItems.value.length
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

async function loadAuditLogs() {
  auditLoading.value = true
  try {
    const res = await subsiteAdminAPI.listAuditLogs({
      page: auditQuery.page,
      page_size: auditQuery.page_size,
    })
    auditLogs.value = res.items || []
    auditTotal.value = res.total ?? auditLogs.value.length
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    auditLoading.value = false
  }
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

async function switchFinanceSubtab(next: FinanceSubtab): Promise<void> {
  mountedTabs.finance = true
  financeSubtab.value = next
  if (next !== 'orders') {
    pendingOrdersSearch.value = null
  }
  await nextTick()
  if (next === 'codesAndTransfer') {
    if (typeof redeemCodesPanelRef.value?.reload === 'function') {
      pendingRedeemCodesReload.value = false
      await redeemCodesPanelRef.value.reload()
    } else {
      pendingRedeemCodesReload.value = true
    }
  } else if (next === 'withdrawals') {
    if (typeof withdrawalsPanelRef.value?.ensureLoaded === 'function') {
      await withdrawalsPanelRef.value.ensureLoaded()
    }
  } else if (next === 'bonusCodes') {
    await bonusCodesPanelRef.value?.ensureLoaded()
  } else if (next === 'ledger') {
    await loadLedger()
  } else if (next === 'orders') {
    if (pendingOrdersSearch.value === null) {
      await ordersPanelRef.value?.ensureLoaded()
    }
  } else if (next === 'audit') {
    await loadAuditLogs()
  }
}

// ==================== Batch Selections & Usage Drilldown ====================
const userSelection = useTableSelection({
  rows: users,
  getId: (row) => row.id,
})
const batchRunningUsers = ref(false)
const usersBatchEnableConfirmOpen = ref(false)
const usersBatchDisableDialogOpen = ref(false)
const usersBatchDisableReason = ref('')
const usersBatchGroupsDialogOpen = ref(false)
const usersBatchAllowedGroups = ref<number[]>([])
const usersBatchGroupsLoading = ref(false)
const usersBatchGroupsReady = ref(false)
const usersBatchGroupsLoadError = ref(false)
let usersBatchGroupsOpenSeq = 0

function requestUsersBatchEnable() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  usersBatchEnableConfirmOpen.value = true
}

async function confirmUsersBatchEnable() {
  usersBatchEnableConfirmOpen.value = false
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  batchRunningUsers.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateUsers({
      ids: userSelection.selectedIds.value,
      action: 'enable',
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) userSelection.removeMany(res.success_ids)
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningUsers.value = false
  }
}

function openUsersBatchDisableDialog() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  disableDialogTargetUser.value = null
  disableDialogBatchIds.value = [...userSelection.selectedIds.value]
  disableUserDialogOpen.value = true
}

async function confirmUsersBatchDisable() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  batchRunningUsers.value = true
  try {
    const reason = usersBatchDisableReason.value.trim()
    const res = await subsiteAdminAPI.batchUpdateUsers({
      ids: userSelection.selectedIds.value,
      action: 'disable',
      ...(reason ? { reason } : {}),
    })
    usersBatchDisableDialogOpen.value = false
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) userSelection.removeMany(res.success_ids)
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningUsers.value = false
  }
}

async function reloadUsersBatchGroupsOptions() {
  const seq = ++usersBatchGroupsOpenSeq
  usersBatchGroupsLoading.value = true
  usersBatchGroupsReady.value = false
  usersBatchGroupsLoadError.value = false
  const [groupsOk, assignableOk] = await Promise.all([
    !groupsLoaded.value ? loadGroups() : Promise.resolve(true),
    loadAssignableGroups(true),
  ])
  if (seq !== usersBatchGroupsOpenSeq) return
  usersBatchGroupsLoading.value = false
  if (groupsOk && assignableOk) {
    usersBatchGroupsReady.value = true
  } else {
    usersBatchGroupsLoadError.value = true
  }
}

function openUsersBatchGroupsDialog() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  usersBatchAllowedGroups.value = []
  usersBatchGroupsDialogOpen.value = true
  void reloadUsersBatchGroupsOptions()
}

function closeUsersBatchGroupsDialog() {
  usersBatchGroupsOpenSeq++
  usersBatchGroupsDialogOpen.value = false
  usersBatchGroupsLoading.value = false
  usersBatchGroupsReady.value = false
  usersBatchGroupsLoadError.value = false
}

async function confirmUsersBatchAllowedGroups() {
  if (
    isSubsiteReadOnly.value ||
    userSelection.selectedCount.value === 0 ||
    usersBatchGroupsLoading.value ||
    !usersBatchGroupsReady.value
  ) {
    return
  }
  batchRunningUsers.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateUsers({
      ids: userSelection.selectedIds.value,
      action: 'set_allowed_groups',
      allowed_groups: [...usersBatchAllowedGroups.value],
    })
    closeUsersBatchGroupsDialog()
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) userSelection.removeMany(res.success_ids)
    await loadUsers()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningUsers.value = false
  }
}

const userApiKeySelection = useTableSelection({
  rows: managingUserKeys,
  getId: (row) => row.id,
})
const batchRunningUserKeys = ref(false)
const batchDisableUserKeysConfirmOpen = ref(false)

async function confirmBatchDisableUserApiKeys() {
  batchDisableUserKeysConfirmOpen.value = false
  const user = managingUser.value
  const ids = [...userApiKeySelection.selectedIds.value]
  if (!user || ids.length === 0 || isSubsiteReadOnly.value) return
  batchRunningUserKeys.value = true
  try {
    const revocableSet = new Set(
      managingUserKeys.value.filter((k) => k.status !== 'disabled').map((k) => k.id),
    )
    const alreadyDisabledSet = new Set(
      managingUserKeys.value.filter((k) => k.status === 'disabled').map((k) => k.id),
    )
    const targetIds = ids.filter((id) => revocableSet.has(id))
    const settled = await Promise.allSettled(
      targetIds.map(async (keyId) => {
        await subsiteAdminAPI.disableUserApiKey(user.id, keyId)
        return keyId
      }),
    )
    const successIds: number[] = []
    const failedIds: number[] = []
    const disabledAtIso = new Date().toISOString()
    settled.forEach((outcome, idx) => {
      const keyId = targetIds[idx]
      if (outcome.status === 'fulfilled') {
        successIds.push(keyId)
        const keyRow = managingUserKeys.value.find((k) => k.id === keyId)
        if (keyRow) {
          keyRow.status = 'disabled'
          keyRow.disable_reason = ''
          keyRow.disabled_at = disabledAtIso
          keyRow.can_restore = true
          keyRow.restore_blocked_reason = ''
        }
      } else {
        failedIds.push(keyId)
      }
    })
    for (const id of ids) {
      if (alreadyDisabledSet.has(id)) {
        successIds.push(id)
      } else if (!revocableSet.has(id)) {
        failedIds.push(id)
      }
    }
    notifySubsiteBatchResult(
      {
        total: ids.length,
        success_count: successIds.length,
        failed_count: failedIds.length,
        success_ids: successIds,
        failed_ids: failedIds,
      },
      appStore,
      t,
    )
    userApiKeySelection.removeMany(successIds)
    if (successIds.length > 0 && managingUser.value?.id === user.id && typeof subsiteAdminAPI.listUserApiKeys === 'function') {
      try {
        const refreshedKeys = await subsiteAdminAPI.listUserApiKeys(user.id)
        if (managingUser.value?.id === user.id && Array.isArray(refreshedKeys)) {
          managingUserKeys.value = refreshedKeys
        }
      } catch {
        // Local rows already reflect owner-disabled restorable state.
      }
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningUserKeys.value = false
  }
}

async function handleUserJumpToUsage(user: SubsiteDownstreamUser) {
  if (!user?.id) return
  const label = (user.email || user.username || '').trim() || undefined
  mountedTabs.usage = true
  activeTab.value = 'usage'
  pendingUsageFilterUser.value = { id: user.id, label }
  await nextTick()
  if (typeof usagePanelRef.value?.filterByUser === 'function' && pendingUsageFilterUser.value?.id === user.id) {
    pendingUsageFilterUser.value = null
    usagePanelRef.value.filterByUser(user.id, label)
  }
}

async function jumpToSelfOperatedGroups() {
  mountedTabs.selfOperated = true
  activeTab.value = 'selfOperated'
  pendingSelfOperatedTarget.value = { subtab: 'groups' }
  await nextTick()
  if (typeof selfOperatedPanelRef.value?.switchSubtab === 'function' && pendingSelfOperatedTarget.value?.subtab === 'groups') {
    pendingSelfOperatedTarget.value = null
    await selfOperatedPanelRef.value.switchSubtab('groups')
  }
}

async function jumpToSelfOperatedAccounts(preset: SubsiteSelfOperatedAccountJumpPreset) {
  mountedTabs.selfOperated = true
  activeTab.value = 'selfOperated'
  pendingSelfOperatedTarget.value = { subtab: 'accounts', filter: preset }
  await nextTick()
  if (
    typeof selfOperatedPanelRef.value?.openAccountsWithFilter === 'function' &&
    pendingSelfOperatedTarget.value?.subtab === 'accounts'
  ) {
    pendingSelfOperatedTarget.value = null
    await selfOperatedPanelRef.value.openAccountsWithFilter(preset)
  }
}

async function handleUserJumpToOrders(user: SubsiteDownstreamUser) {
  if (!user?.id) return
  const searchKey = (user.email || '').trim() || String(user.id)
  mountedTabs.finance = true
  financeSubtab.value = 'orders'
  activeTab.value = 'finance'
  pendingOrdersSearch.value = searchKey
  await nextTick()
  if (typeof ordersPanelRef.value?.filterBySearch === 'function' && pendingOrdersSearch.value === searchKey) {
    pendingOrdersSearch.value = null
    ordersPanelRef.value.filterBySearch(searchKey)
  }
}

async function handleUsageViewUser(userId: number) {
  activeTab.value = 'users'
  if (!usersLoaded.value) {
    await loadUsers()
  }
  const existing = users.value.find((u) => u.id === userId)
  if (existing) {
    await openManageUserModal(existing)
    return
  }
  try {
    const fetched = await subsiteAdminAPI.getUser(userId)
    await openManageUserModal(fetched)
  } catch {
    usersQuery.search = String(userId)
    usersQuery.page = 1
    await loadUsers()
  }
}

// ==================== Overview & Tab Orchestration ====================
const overviewDirty = ref(false)
let overviewDirtyVersion = 0
let overviewLoadSeq = 0

function handleSelfOperatedUpdated() {
  overviewDirtyVersion += 1
  overviewDirty.value = true
  invalidateViewCache(SUBSITE_ADMIN_OVERVIEW_CACHE_KEY)
  if (activeTab.value === 'overview') {
    void loadOverview()
  }
}

async function loadOverview() {
  const reqSeq = ++overviewLoadSeq
  const dirtyVersionAtStart = overviewDirtyVersion
  loadError.value = ''
  notOwnerError.value = false
  const cacheGen = getViewCacheGeneration()
  try {
    const data = await subsiteAdminAPI.getOverview()
    if (!isViewCacheGenerationCurrent(cacheGen) || reqSeq !== overviewLoadSeq) return
    const hadOverviewBefore = overview.value !== null
    overview.value = data
    if (overviewDirtyVersion === dirtyVersionAtStart) {
      overviewDirty.value = false
      setViewCache(SUBSITE_ADMIN_OVERVIEW_CACHE_KEY, data, { generation: cacheGen })
    }
    erroredCountSource.value = 'overview'
    if (data.cname_target) domainCnameTarget.value = data.cname_target
    if (data.subsite?.id) hydrateOnboardingFlags(data.subsite.id)
    if (!hadOverviewBefore && activeTab.value !== 'overview') {
      ensureTabDataLoaded(activeTab.value)
    }
  } catch (error) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    const code = extractApiErrorCode(error)
    if (code === 'SUBSITE_NOT_OWNER') {
      overview.value = null
      notOwnerError.value = true
      invalidateViewCache('user:subsite-admin')
    } else {
      loadError.value = extractSubsiteErrorMessage(error, t('subsiteAdmin.states.loadFailed'), t)
    }
  } finally {
    initialLoading.value = false
  }
}

async function refreshActiveTab() {
  refreshingCurrentTab.value = true
  try {
    if (activeTab.value === 'overview') {
      await Promise.all([loadOverview(), overviewChartsRef.value?.refresh()])
    } else if (activeTab.value === 'domains') await loadDomains()
    else if (activeTab.value === 'brand') await loadBrandAndAnnouncements({ force: true })
    else if (activeTab.value === 'pricing') await loadGroups()
    else if (activeTab.value === 'selfOperated') await selfOperatedPanelRef.value?.refresh()
    else if (activeTab.value === 'affiliate') await affiliatePanelRef.value?.refresh()
    else if (activeTab.value === 'users') await loadUsers()
    else if (activeTab.value === 'usage') await usagePanelRef.value?.reload()
    else if (activeTab.value === 'tickets') await ticketsPanelRef.value?.reload()
    else if (activeTab.value === 'finance') {
      if (financeSubtab.value === 'withdrawals') await withdrawalsPanelRef.value?.refresh()
      else if (financeSubtab.value === 'bonusCodes') await bonusCodesPanelRef.value?.refresh()
      else if (financeSubtab.value === 'orders') await ordersPanelRef.value?.refresh()
      else await switchFinanceSubtab(financeSubtab.value)
    }
    else if (activeTab.value === 'security') await securityPanelRef.value?.reload()
  } finally {
    refreshingCurrentTab.value = false
  }
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

watch(usagePanelRef, (panel) => {
  if (!panel || typeof panel.filterByUser !== 'function') return
  if (pendingUsageFilterUser.value != null) {
    const pending = pendingUsageFilterUser.value
    pendingUsageFilterUser.value = null
    panel.filterByUser(pending.id, pending.label)
  }
})

watch(ordersPanelRef, (panel) => {
  if (!panel || typeof panel.filterBySearch !== 'function') return
  if (pendingOrdersSearch.value !== null) {
    const searchKey = pendingOrdersSearch.value
    pendingOrdersSearch.value = null
    panel.filterBySearch(searchKey)
  }
})

watch(redeemCodesPanelRef, (panel) => {
  if (!panel || typeof panel.reload !== 'function') return
  if (pendingRedeemCodesReload.value && activeTab.value === 'finance' && financeSubtab.value === 'codesAndTransfer') {
    pendingRedeemCodesReload.value = false
    void panel.reload()
  }
})

watch(announcementsPanelRef, (panel) => {
  if (!panel || typeof panel.ensureLoaded !== 'function') return
  const mode = pendingAnnouncementsLoadMode.value
  if (mode) {
    pendingAnnouncementsLoadMode.value = null
    void loadAnnouncementsPanel(mode === 'force')
  }
})

watch(selfOperatedPanelRef, (panel) => {
  if (!panel) return
  if (pendingSelfOperatedTarget.value) {
    const target = pendingSelfOperatedTarget.value
    pendingSelfOperatedTarget.value = null
    if (target.subtab === 'accounts' && typeof panel.openAccountsWithFilter === 'function') {
      void panel.openAccountsWithFilter(target.filter ?? {})
      return
    }
    if (target.subtab === 'groups' && typeof panel.switchSubtab === 'function') {
      void panel.switchSubtab('groups')
      return
    }
  }
  if (typeof panel.ensureLoaded === 'function' && activeTab.value === 'selfOperated') {
    void panel.ensureLoaded()
  }
})

watch(affiliatePanelRef, (panel) => {
  if (panel && typeof panel.ensureLoaded === 'function' && activeTab.value === 'affiliate') {
    void panel.ensureLoaded()
  }
})

watch(securityPanelRef, (panel) => {
  if (panel && typeof panel.ensureLoaded === 'function' && activeTab.value === 'security') {
    void panel.ensureLoaded()
  }
})

watch(ticketsPanelRef, (panel) => {
  if (!panel) return
  if (pendingTicketCreateDraft.value && typeof panel.openCreateDialog === 'function') {
    const draft = pendingTicketCreateDraft.value
    pendingTicketCreateDraft.value = null
    panel.openCreateDialog(draft)
  }
  if (activeTab.value === 'tickets' && typeof panel.ensureLoaded === 'function') {
    void panel.ensureLoaded()
  }
})

function ensureTabDataLoaded(tab: MainTab) {
  mountedTabs[tab] = true
  if (tab === 'overview') {
    if (overviewDirty.value) void loadOverview()
    return
  }
  if (tab === 'domains' && !domainsLoaded.value && !domainsLoading.value) void loadDomains()
  else if (tab === 'brand' && (!brandLoaded.value || !announcementsLoaded.value)) void loadBrandAndAnnouncements()
  else if (tab === 'pricing' && (!groupsLoaded.value || autoSyncRuleLoadFailed.value)) void loadGroups()
  else if (tab === 'selfOperated') void selfOperatedPanelRef.value?.ensureLoaded()
  else if (tab === 'affiliate') void affiliatePanelRef.value?.ensureLoaded()
  else if (tab === 'users' && !usersLoaded.value) void loadUsers()
  else if (tab === 'usage') {
    mountedTabs.usage = true
  }
  else if (tab === 'tickets') void ticketsPanelRef.value?.ensureLoaded()
  else if (tab === 'finance') void switchFinanceSubtab(financeSubtab.value)
  else if (tab === 'security') void securityPanelRef.value?.ensureLoaded()
}

watch(activeTab, (tab) => {
  mountedTabs[tab] = true
  void scrollMainTabIntoView('[role="tab"][data-state="active"], [role="tab"][aria-selected="true"]')
  if (!overview.value) return
  ensureTabDataLoaded(tab)
})

watch(
  [financeSubtab, () => activeTab.value === 'finance'],
  ([, isFinance]) => {
    if (isFinance) {
      void scrollFinanceSubtabIntoView('[aria-pressed="true"]')
    }
  },
  { flush: 'post' },
)

const VALID_MAIN_TABS = new Set<MainTab>([
  'overview',
  'domains',
  'brand',
  'pricing',
  'selfOperated',
  'affiliate',
  'users',
  'usage',
  'tickets',
  'finance',
  'security',
])

const VALID_FINANCE_SUBTABS = new Set<FinanceSubtab>([
  'codesAndTransfer',
  'withdrawals',
  'bonusCodes',
  'ledger',
  'orders',
  'audit',
])

function applyRouteTabQuery(tabRaw: unknown, subtabRaw: unknown) {
  const tabStr = Array.isArray(tabRaw) ? String(tabRaw[0] ?? '') : String(tabRaw ?? '')
  const subtabStr = Array.isArray(subtabRaw) ? String(subtabRaw[0] ?? '') : String(subtabRaw ?? '')
  const validTab = VALID_MAIN_TABS.has(tabStr as MainTab) ? (tabStr as MainTab) : null
  const validSubtab = VALID_FINANCE_SUBTABS.has(subtabStr as FinanceSubtab) ? (subtabStr as FinanceSubtab) : null
  if (validSubtab && (!validTab || validTab === 'finance')) {
    if (activeTab.value === 'finance') {
      if (financeSubtab.value !== validSubtab) {
        void switchFinanceSubtab(validSubtab)
      }
    } else {
      financeSubtab.value = validSubtab
      activeTab.value = 'finance'
    }
    return
  }
  if (validTab && activeTab.value !== validTab) {
    activeTab.value = validTab
  }
}

if (route) {
  watch(
    [() => route.query.tab, () => route.query.subtab],
    ([tabQ, subtabQ]) => {
      applyRouteTabQuery(tabQ, subtabQ)
    },
  )
}

onMounted(() => {
  if (cachedOverview) {
    if (cachedOverview.cname_target) domainCnameTarget.value = cachedOverview.cname_target
    if (cachedOverview.subsite?.id) hydrateOnboardingFlags(cachedOverview.subsite.id)
  }
  if (route) {
    applyRouteTabQuery(route.query.tab, route.query.subtab)
  }
  void loadOverview()
  idleSubsiteUserModalsPrewarm.start()
})

onUnmounted(() => {
  idleSubsiteUserModalsPrewarm.cancel()
  clearOwnerPricingSearchTimer()
  if (copiedFieldTimer) {
    clearTimeout(copiedFieldTimer)
    copiedFieldTimer = null
  }
  if (wizardHighlightTimer) {
    clearTimeout(wizardHighlightTimer)
    wizardHighlightTimer = null
  }
})
</script>

<style scoped>
@reference "../../style.css";

.subsite-plaza-desc-preview {
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.subsite-plaza-desc-preview :deep(h1),
.subsite-plaza-desc-preview :deep(h2),
.subsite-plaza-desc-preview :deep(h3) {
  @apply mb-2 mt-3 font-semibold text-highlighted first:mt-0;
}

.subsite-plaza-desc-preview :deep(p) {
  @apply mb-2 text-default last:mb-0;
}

.subsite-plaza-desc-preview :deep(a) {
  @apply text-primary-600 underline underline-offset-4 hover:text-primary-700 dark:text-primary-300;
}

.subsite-plaza-desc-preview :deep(ul) {
  @apply mb-2 list-disc pl-5;
}

.subsite-plaza-desc-preview :deep(ol) {
  @apply mb-2 list-decimal pl-5;
}

.subsite-plaza-desc-preview :deep(li) {
  @apply mb-0.5 text-default;
}

.subsite-plaza-desc-preview :deep(code) {
  @apply rounded bg-muted px-1.5 py-0.5 font-mono text-xs;
}

.subsite-plaza-desc-preview :deep(blockquote) {
  @apply my-2 border-l-4 border-default pl-3 text-muted;
}

/* Compact, zero-overflow desktop table density for subsite admin tables (Users, Pricing, Ledger, Audit). */
@layer components {
  @media (min-width: 768px) {
    .subsite-admin-page :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.4375rem !important;
      font-size: 0.75rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.4375rem !important;
      padding-block: 0.625rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.6875rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.6875rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] thead > tr > th),
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.3125rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.5rem !important;
      padding-inline-end: 0 !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.5rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep(.admin-row-action) {
      width: 26px;
      height: 26px;
    }
  }
  @media (min-width: 1536px) {
    .subsite-admin-page :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.625rem !important;
      font-size: 0.8125rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.625rem !important;
      padding-block: 0.75rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.875rem !important;
    }
    .subsite-admin-page :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.875rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] thead > tr > th),
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.625rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.875rem !important;
      padding-inline-end: 0 !important;
    }
    .subsite-admin-page .subsite-users-table :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.875rem !important;
    }
    .subsite-admin-page .subsite-users-table :deep(.admin-row-action) {
      width: 30px;
      height: 30px;
    }
  }
}
</style>

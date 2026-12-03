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
            data-testid="subsite-status-badge"
          >
            {{ t(`subsiteAdmin.status.${overview.subsite.status}`) }}
          </UBadge>
        </template>
        <template v-if="overview?.subsite && isWideNavbar" #actions>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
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
      <div v-if="initialLoading" class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4" data-testid="subsite-loading">
        <div v-for="n in 4" :key="n" class="surface-card space-y-3 p-5">
          <Skeleton variant="text" width="48%" height="14px" />
          <Skeleton variant="text" width="64%" height="28px" />
          <Skeleton variant="text" width="76%" height="12px" />
        </div>
      </div>

      <!-- Not a Subsite Owner / Access Denied State -->
      <div
        v-else-if="notOwnerError"
        class="surface-card mx-auto flex max-w-lg flex-col items-center gap-4 p-8 text-center"
        data-testid="subsite-not-owner"
      >
        <div class="icon-orb-primary flex size-12 items-center justify-center" aria-hidden="true">
          <UIcon name="i-lucide-store" class="size-6" />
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
        icon="i-lucide-circle-alert"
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
          icon="i-lucide-clock-3"
          :title="t('subsiteAdmin.states.pendingNotice')"
          data-testid="subsite-pending-alert"
        />
        <UAlert
          v-else-if="overview.subsite.status === 'suspended'"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :title="t('subsiteAdmin.states.suspendedNotice')"
          data-testid="subsite-suspended-alert"
        />
        <UAlert
          v-else-if="overview.subsite.status === 'closed'"
          color="neutral"
          variant="subtle"
          icon="i-lucide-lock"
          :title="t('subsiteAdmin.states.closedNotice')"
          data-testid="subsite-closed-alert"
        />

        <PageToolbar>
          <template #left>
            <div class="flex w-full min-w-0 items-center gap-1.5">
              <div
                ref="tabsScrollRef"
                class="min-w-0 flex-1 overflow-x-auto pr-5 [mask-image:linear-gradient(to_right,black_calc(100%-20px),transparent)] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
              >
                <UTabs
                  v-model="activeTab"
                  :items="tabItems"
                  :content="false"
                  variant="link"
                  class="-mx-1 w-max"
                  :ui="{
                    list: 'border-b-0 flex-nowrap w-max',
                    trigger: 'shrink-0 grow-0 whitespace-nowrap',
                  }"
                />
              </div>

              <!-- Compact Mobile Section Switcher so users never miss off-screen tabs -->
              <UPopover
                v-if="!isDesktopViewport"
                v-model:open="mobileNavOpen"
                :content="{ align: 'end', sideOffset: 6 }"
              >
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-layout-grid"
                  class="relative shrink-0"
                  :label="t('subsiteAdmin.mobileNav.allSections')"
                  data-testid="mobile-section-switcher-btn"
                >
                  <template v-if="effectiveErroredDomainsCount > 0" #trailing>
                    <span class="size-1.5 rounded-full bg-error" aria-hidden="true" />
                  </template>
                </UButton>
                <template #content>
                  <div class="w-72 space-y-2.5 p-3" data-testid="mobile-section-switcher-panel">
                    <p class="px-1 text-xs font-semibold text-muted">
                      {{ t('subsiteAdmin.mobileNav.sectionsTitle') }}
                    </p>
                    <div class="grid grid-cols-2 gap-1.5">
                      <button
                        v-for="tab in tabItems"
                        :key="tab.value"
                        type="button"
                        :class="[
                          'flex min-h-9 cursor-pointer items-center justify-between gap-1.5 rounded-xl border px-2.5 py-2 text-left text-xs font-medium transition-colors',
                          activeTab === tab.value
                            ? 'border-primary/50 bg-primary/10 text-primary dark:bg-primary/15'
                            : 'border-default bg-default text-default hover:border-accented hover:bg-elevated/60',
                        ]"
                        :data-testid="`mobile-nav-jump-${tab.value}`"
                        @click="selectMobileSection(tab.value as MainTab)"
                      >
                        <span class="flex min-w-0 items-center gap-1.5">
                          <UIcon :name="tab.icon" class="size-3.5 shrink-0" aria-hidden="true" />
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
              </UPopover>

              <UButton
                v-if="!isWideNavbar && overview?.subsite"
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-refresh-cw"
                square
                class="shrink-0"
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
        <section v-show="activeTab === 'overview'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-overview">
          <!-- Actionable Domain Error Alert on Overview (available on initial load via overview.errored_domains_count) -->
          <UAlert
            v-if="effectiveErroredDomainsCount > 0"
            color="error"
            variant="subtle"
            icon="i-lucide-shield-alert"
            :title="t('subsiteAdmin.overview.domainErrorAlertTitle', { count: effectiveErroredDomainsCount })"
            :description="t('subsiteAdmin.overview.domainErrorAlertDesc')"
            data-testid="overview-domain-error-alert"
          >
            <template #actions>
              <UButton
                size="xs"
                color="error"
                variant="soft"
                icon="i-lucide-wrench"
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
                    :name="item.done ? 'i-lucide-check-circle-2' : 'i-lucide-circle'"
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
                  icon="i-lucide-copy"
                  class="shrink-0"
                  :label="t('subsiteAdmin.overview.onboarding.copyLink')"
                  data-testid="onboarding-copy-share-btn"
                  @click.stop="copyOnboardingShareLink"
                />
                <UIcon
                  v-else
                  name="i-lucide-chevron-right"
                  class="size-3.5 shrink-0 text-muted"
                />
              </div>
            </div>
          </div>

          <div class="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4">
            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-lucide-users" class="size-3.5 shrink-0 text-primary sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.totalUsers') }}</span>
              </p>
              <p class="mt-2 text-xl font-semibold tabular-nums text-highlighted sm:text-2xl">
                {{ overview.stats.total_users.toLocaleString() }}
              </p>
              <p class="mt-auto pt-1.5 truncate text-[11px] text-muted sm:text-xs">
                {{ t('subsiteAdmin.overview.activeUsersHint', { count: overview.stats.active_users }) }}
              </p>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex min-w-0 items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-lucide-wallet" class="size-3.5 shrink-0 text-success sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.availableCommission') }}</span>
              </p>
              <p class="amount amount-positive mt-2 truncate text-xl sm:text-2xl">
                {{ formatSubsiteUsd(overview.wallet.available_commission, 4) }}
              </p>
              <div class="mt-auto flex flex-wrap items-center justify-between gap-1.5 pt-1.5">
                <p class="min-w-0 truncate text-[11px] tabular-nums text-muted sm:text-xs">
                  {{ t('subsiteAdmin.overview.ownerBalanceHint', { amount: formatSubsiteUsd(overview.wallet.owner_balance) }) }}
                </p>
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
              </div>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-lucide-clock-3" class="size-3.5 shrink-0 text-warning sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.frozenCommission') }}</span>
              </p>
              <p class="amount amount-pending mt-2 truncate text-xl sm:text-2xl">
                {{ formatSubsiteUsd(overview.wallet.frozen_commission, 4) }}
              </p>
              <p class="mt-auto pt-1.5 truncate text-[11px] text-muted sm:text-xs">
                {{ t('subsiteAdmin.overview.freezeDaysHint', { days: overview.subsite.commission_freeze_days }) }}
              </p>
            </div>

            <div class="surface-card flex min-w-0 flex-col p-3.5 sm:p-5">
              <p class="flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted sm:text-xs">
                <UIcon name="i-lucide-trending-up" class="size-3.5 shrink-0 text-primary sm:size-4" />
                <span class="truncate">{{ t('subsiteAdmin.overview.totalEarned') }}</span>
              </p>
              <p class="amount mt-2 truncate text-xl text-highlighted sm:text-2xl">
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
            icon="i-lucide-alert-octagon"
            :title="t('subsiteAdmin.overview.debtWarning', { amount: formatSubsiteUsd(overview.wallet.debt_balance, 4) })"
          >
            <template #description>
              <span class="amount amount-reversal text-xs">
                -{{ formatSubsiteUsd(overview.wallet.debt_balance, 4) }}
              </span>
            </template>
          </UAlert>

          <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-3">
            <!-- Period Stats + Trend Bars -->
            <div class="surface-card flex min-w-0 flex-col gap-4 p-4 sm:p-5 lg:col-span-2">
              <div class="flex flex-wrap items-center justify-between gap-3">
                <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.overview.trendTitle') }}</h2>
                <div class="inline-flex rounded-lg bg-elevated p-1 ring-1 ring-inset ring-default">
                  <UButton
                    v-for="period in periodOptions"
                    :key="period.value"
                    size="xs"
                    :color="selectedPeriod === period.value ? 'primary' : 'neutral'"
                    :variant="selectedPeriod === period.value ? 'solid' : 'ghost'"
                    :label="period.label"
                    :data-testid="`period-${period.value}`"
                    @click="selectedPeriod = period.value"
                  />
                </div>
              </div>

              <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <div class="rounded-lg border border-default bg-muted/40 p-3">
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.requests') }}</p>
                  <p class="mt-1 text-lg font-semibold tabular-nums text-highlighted">
                    {{ activePeriodMetrics.requests.toLocaleString() }}
                  </p>
                </div>
                <div class="rounded-lg border border-default bg-muted/40 p-3">
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.billed') }}</p>
                  <p class="amount amount-negative mt-1 text-lg">
                    {{ formatSubsiteUsd(activePeriodMetrics.billed) }}
                  </p>
                </div>
                <div class="rounded-lg border border-default bg-muted/40 p-3">
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.spread') }}</p>
                  <p class="amount amount-positive mt-1 text-lg">
                    {{ formatSubsiteUsd(activePeriodMetrics.spread, 4) }}
                  </p>
                </div>
                <div class="rounded-lg border border-default bg-muted/40 p-3">
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.recharge') }}</p>
                  <p class="mt-1 text-lg font-semibold tabular-nums text-primary">
                    {{ formatSubsiteUsd(activePeriodMetrics.recharge) }}
                  </p>
                </div>
              </div>

              <div v-if="overview.daily_trend?.length" class="pb-1 pt-1">
                <div class="grid h-36 w-full min-w-0 grid-cols-7 items-end gap-1 sm:gap-3">
                  <div
                    v-for="point in recentTrendPoints"
                    :key="point.date"
                    class="flex h-full min-w-0 flex-col items-center justify-end gap-1.5"
                  >
                    <span
                      class="amount amount-positive max-w-full truncate text-[9px] sm:text-[11px]"
                      :title="formatSubsiteUsd(point.spread_amount, 4)"
                    >
                      {{ formatSubsiteUsd(point.spread_amount) }}
                    </span>
                    <div class="flex w-full flex-1 items-end justify-center">
                      <div
                        class="w-full max-w-10 rounded-t-lg bg-primary/80 transition-all dark:bg-primary"
                        :style="{ height: `${trendBarHeight(point.spread_amount)}%` }"
                        :title="`${point.date}: ${formatSubsiteUsd(point.spread_amount, 4)} / ${formatSubsiteUsd(point.billed_amount)}`"
                      />
                    </div>
                    <span class="max-w-full truncate text-[10px] tabular-nums text-muted sm:text-[11px]">
                      {{ point.date.slice(5) }}
                    </span>
                  </div>
                </div>
              </div>
              <EmptyState
                v-else
                icon="i-lucide-bar-chart-3"
                :title="t('subsiteAdmin.overview.trendEmpty')"
              />
            </div>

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
                    <UIcon name="i-lucide-chevron-right" class="size-3.5" />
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
        </section>

        <!-- ==================== TAB 2: DOMAINS & HTTPS ==================== -->
        <section v-show="activeTab === 'domains'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-domains">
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
              icon="i-lucide-circle-help"
              :label="t('subsiteAdmin.domains.summary.faqShortcut')"
              data-testid="domain-faq-shortcut-btn"
              @click="scrollToDomainFaq"
            />
          </div>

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
                icon="i-lucide-plus"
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
              icon="i-lucide-ban"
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
                    name="i-lucide-check-circle-2"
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
              icon="i-lucide-file-clock"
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
                  <UInput
                    v-model.trim="newDomainInput"
                    class="min-w-0 flex-1"
                    size="md"
                    icon="i-lucide-globe"
                    :placeholder="t('subsiteAdmin.domains.domainPlaceholder')"
                    data-testid="add-domain-input"
                  />
                  <UFormField
                    :label="t('subsiteAdmin.domains.setAsPrimary')"
                    class="flex shrink-0 items-center justify-between gap-2 rounded-xl border border-default bg-elevated/30 px-3 py-2 sm:border-0 sm:bg-transparent sm:p-0"
                  >
                    <USwitch v-model="newDomainPrimary" />
                  </UFormField>
                </div>

                <p class="text-xs leading-relaxed text-muted">
                  {{ t('subsiteAdmin.domains.recommendedFormatHint') }}
                </p>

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
                  class="flex flex-col gap-2 rounded-xl border border-warning/35 bg-warning/[0.07] px-3 py-2.5 text-xs sm:flex-row sm:items-center sm:justify-between"
                  data-testid="domain-apex-input-hint"
                >
                  <div class="flex items-start gap-2">
                    <UIcon name="i-lucide-lightbulb" class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                    <span class="leading-relaxed text-default">
                      {{ t('subsiteAdmin.domains.apexInputNotice', { suggested: inputSuggestedSubdomain }) }}
                    </span>
                  </div>
                  <UButton
                    type="button"
                    size="xs"
                    color="warning"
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
                icon="i-lucide-triangle-alert"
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
                            :icon="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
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
                            :icon="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                            :class="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'text-success' : ''"
                            :aria-label="t('common.copy')"
                            data-testid="copy-cname-value-btn"
                            @click="copyDnsField(`cname-val-${activeWizardDomain.id}`, effectiveWizardCnameTarget(activeWizardDomain))"
                          />
                        </div>
                      </td>
                      <td class="px-3 py-2.5 align-top">
                        <UBadge color="warning" variant="subtle" size="xs" data-testid="cname-proxy-off-badge">
                          {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                        </UBadge>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>

              <!-- Mobile High-Contrast Copyable DNS Record Card -->
              <div class="space-y-3 rounded-xl border border-default bg-default p-3.5 text-xs sm:hidden">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
                  <UBadge color="warning" variant="subtle" size="xs">
                    {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                  </UBadge>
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
                      :icon="copiedFieldKey === `cname-host-${activeWizardDomain.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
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
                      :icon="copiedFieldKey === `cname-val-${activeWizardDomain.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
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
                class="flex flex-col gap-2 rounded-xl border border-warning/35 bg-warning/[0.07] p-3 text-xs sm:flex-row sm:items-center sm:justify-between dark:bg-warning/[0.12]"
                data-testid="wizard-step2-apex-tip"
              >
                <div class="flex items-start gap-2">
                  <UIcon name="i-lucide-lightbulb" class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                  <span class="leading-relaxed text-default">
                    {{
                      t('subsiteAdmin.domains.apexInputNotice', {
                        suggested: suggestSubsiteSubdomain(activeWizardDomain.domain, 'api'),
                      })
                    }}
                  </span>
                </div>
                <UButton
                  v-if="suggestSubsiteSubdomain(activeWizardDomain.domain, 'api')"
                  size="xs"
                  color="warning"
                  variant="soft"
                  icon="i-lucide-sparkles"
                  class="w-full shrink-0 justify-center sm:w-auto"
                  :label="t('subsiteAdmin.domains.troubleshoot.switchToSubdomain', { suggested: suggestSubsiteSubdomain(activeWizardDomain.domain, 'api') })"
                  data-testid="step2-switch-subdomain-btn"
                  @click="switchToSuggestedSubdomain(suggestSubsiteSubdomain(activeWizardDomain.domain, 'api'))"
                />
              </div>

              <p class="text-xs leading-relaxed text-muted">
                {{ t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(activeWizardDomain) || t('subsiteAdmin.domains.cnameTargetFallback') }) }}
              </p>

              <!-- Live DNS Check Result Banner -->
              <UAlert
                v-if="
                  cnameCheckResults[activeWizardDomain.id] &&
                  (cnameCheckResults[activeWizardDomain.id].target_configured ||
                    Boolean(effectiveWizardCnameTarget(activeWizardDomain)))
                "
                :color="cnameCheckResults[activeWizardDomain.id].matched ? 'success' : 'warning'"
                variant="subtle"
                :icon="cnameCheckResults[activeWizardDomain.id].matched ? 'i-lucide-check-circle-2' : 'i-lucide-info'"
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
                    icon="i-lucide-refresh-cw"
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
                      icon="i-lucide-arrow-left"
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
                      <UIcon name="i-lucide-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.troubleshoot.tryOpenDomain') }}
                    </a>
                  </div>
                </div>
              </template>

              <!-- State B: Pending First-Visit Cert Issuance -> Clear 2-Step Activation Guide -->
              <template v-else-if="activeWizardDomain.cert_status !== 'active'">
                <UAlert
                  color="primary"
                  variant="subtle"
                  icon="i-lucide-globe"
                  :title="t('subsiteAdmin.domains.httpsPendingDesc')"
                  data-testid="wizard-step3-status-alert"
                />

                <div class="rounded-xl border border-default bg-elevated/35 p-3.5 space-y-2.5">
                  <p class="text-xs font-semibold text-highlighted">
                    {{ t('subsiteAdmin.domains.httpsGuide.title') }}
                  </p>
                  <ol class="space-y-2">
                    <li class="flex items-start gap-2.5 text-xs leading-relaxed text-default">
                      <span class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/12 text-[11px] font-semibold tabular-nums text-primary" aria-hidden="true">1</span>
                      <span class="min-w-0 flex-1">{{ t('subsiteAdmin.domains.httpsGuide.step1') }}</span>
                    </li>
                    <li class="flex items-start gap-2.5 text-xs leading-relaxed text-default">
                      <span class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/12 text-[11px] font-semibold tabular-nums text-primary" aria-hidden="true">2</span>
                      <span class="min-w-0 flex-1">{{ t('subsiteAdmin.domains.httpsGuide.step2') }}</span>
                    </li>
                  </ol>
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
                      <UIcon name="i-lucide-external-link" class="size-3.5" />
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
                <UAlert
                  color="success"
                  variant="subtle"
                  icon="i-lucide-shield-check"
                  :title="t('subsiteAdmin.domains.httpsLiveDesc')"
                  data-testid="wizard-step3-status-alert"
                />

                <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <a
                    v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                    :href="safeDomainHttpsHref(activeWizardDomain.domain)"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex h-10 flex-1 items-center justify-center gap-1.5 rounded-xl bg-primary px-4 text-xs font-semibold text-inverted transition-opacity hover:opacity-90 sm:flex-initial"
                    data-testid="wizard-visit-https-link"
                  >
                    <UIcon name="i-lucide-external-link" class="size-3.5" />
                    {{ t('subsiteAdmin.domains.visitHttps') }}
                  </a>
                  <UButton
                    v-if="safeDomainHttpsHref(activeWizardDomain.domain)"
                    size="md"
                    color="neutral"
                    variant="outline"
                    icon="i-lucide-copy"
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
                    icon="i-lucide-palette"
                    :label="t('subsiteAdmin.domains.httpsGuide.goBrandSetup')"
                    @click="activeTab = 'brand'"
                  />
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="soft"
                    icon="i-lucide-percent"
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
                    :class="[
                      'space-y-2 whitespace-normal break-words text-xs',
                      isDomainDnsExpanded(row.id) ? 'w-full min-w-[290px] sm:min-w-[340px] max-w-[420px]' : 'max-w-48',
                    ]"
                  >
                    <div class="flex items-center gap-1.5">
                      <UButton
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        class="shrink-0"
                        :icon="isDomainDnsExpanded(row.id) ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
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
                          <UBadge color="warning" variant="subtle" size="xs">
                            {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                          </UBadge>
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
                              :icon="copiedFieldKey === `row-cname-host-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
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
                              :icon="copiedFieldKey === `row-cname-val-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                              :class="copiedFieldKey === `row-cname-val-${row.id}` ? 'text-success' : ''"
                              :aria-label="t('common.copy')"
                              @click="copyDnsField(`row-cname-val-${row.id}`, effectiveWizardCnameTarget(row))"
                            />
                          </div>
                        </div>
                        <p class="text-[11px] leading-relaxed text-muted">
                          {{ t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnameTargetFallback') }) }}
                        </p>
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
                  <EmptyState icon="i-lucide-globe" :title="t('subsiteAdmin.domains.empty')" />
                </template>
              </DataTable>
            </div>

            <!-- Mobile: Single-Level High-Clarity Domain Cards (No Double-Card Nesting) -->
            <div v-else class="space-y-3" data-testid="mobile-domains-list">
              <template v-if="domainsLoading && domains.length === 0">
                <div v-for="n in 2" :key="n" class="surface-card space-y-3 p-4">
                  <Skeleton variant="text" width="58%" height="18px" />
                  <Skeleton variant="text" width="84%" height="14px" />
                  <Skeleton variant="text" width="100%" height="36px" />
                </div>
              </template>

              <div v-else-if="domains.length === 0" class="surface-card p-6">
                <EmptyState icon="i-lucide-globe" :title="t('subsiteAdmin.domains.empty')" />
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
                      icon="i-lucide-arrow-up"
                      :label="t('subsiteAdmin.domains.jumpToWizard')"
                      @click="resumeDomainInWizard(row)"
                    />
                  </div>
                  <p v-else class="leading-relaxed text-error wrap-anywhere">
                    {{ formatSubsiteDomainCertError(row, t) }}
                  </p>
                </div>

                <!-- Row 4: Full-Width Expandable DNS Record Panel (No Overflow) -->
                <div class="space-y-2">
                  <button
                    type="button"
                    class="flex w-full cursor-pointer items-center justify-between rounded-xl border border-default bg-elevated/35 px-3 py-2 text-xs font-medium text-default transition-colors hover:bg-elevated"
                    :data-testid="`toggle-dns-domain-${row.id}`"
                    @click="toggleDomainDnsDetails(row.id)"
                  >
                    <span class="flex items-center gap-1.5">
                      <UIcon name="i-lucide-network" class="size-3.5 text-primary" aria-hidden="true" />
                      <span>{{ isDomainDnsExpanded(row.id) ? t('subsiteAdmin.domains.hideDns') : t('subsiteAdmin.domains.viewDns') }}</span>
                    </span>
                    <UIcon
                      :name="isDomainDnsExpanded(row.id) ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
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
                      <UBadge color="warning" variant="subtle" size="xs">
                        {{ t('subsiteAdmin.domains.proxyOffBadge') }}
                      </UBadge>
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
                          :icon="copiedFieldKey === `row-cname-host-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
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
                          :icon="copiedFieldKey === `row-cname-val-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                          :label="copiedFieldKey === `row-cname-val-${row.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
                          :aria-label="t('common.copy')"
                          @click="copyDnsField(`row-cname-val-${row.id}`, effectiveWizardCnameTarget(row))"
                        />
                      </div>
                    </div>
                    <p class="text-[11px] leading-relaxed text-muted">
                      {{ t('subsiteAdmin.domains.apexRecordHint', { target: effectiveWizardCnameTarget(row) || t('subsiteAdmin.domains.cnameTargetFallback') }) }}
                    </p>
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
                      icon="i-lucide-wrench"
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
                      <UIcon name="i-lucide-external-link" class="size-3.5" />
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
                      <UIcon name="i-lucide-external-link" class="size-3.5" />
                      {{ t('subsiteAdmin.domains.visitHttps') }}
                    </a>
                    <UButton
                      v-if="safeDomainHttpsHref(row.domain)"
                      size="sm"
                      color="neutral"
                      variant="outline"
                      icon="i-lucide-copy"
                      class="justify-center"
                      :label="t('subsiteAdmin.domains.copySubsiteLink')"
                      @click="copyValue(safeDomainHttpsHref(row.domain))"
                    />
                  </template>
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
        <section v-show="activeTab === 'brand'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-brand">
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

                <UFormField :label="t('subsiteAdmin.brand.contactUrl')" class="md:col-span-2">
                  <UInput
                    v-model.trim="brandForm.contact_url"
                    class="w-full"
                    maxlength="300"
                    :placeholder="t('subsiteAdmin.brand.contactUrlPlaceholder')"
                    data-testid="brand-contact-url"
                  />
                  <p v-if="brandContactError" class="mt-1.5 text-xs text-error" data-testid="brand-contact-error">
                    {{ brandContactError }}
                  </p>
                </UFormField>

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
                        name="i-lucide-image-off"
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
                    </div>
                    <div class="flex items-center gap-1.5">
                      <div class="inline-flex items-center rounded-lg border border-default bg-elevated/60 p-0.5">
                        <UButton
                          type="button"
                          size="xs"
                          :color="brandPlazaDescMode === 'edit' ? 'primary' : 'neutral'"
                          :variant="brandPlazaDescMode === 'edit' ? 'soft' : 'ghost'"
                          icon="i-lucide-pencil"
                          :label="t('subsiteAdmin.brand.modelPlazaDescriptionEdit')"
                          data-testid="brand-model-plaza-desc-edit-btn"
                          @click="brandPlazaDescMode = 'edit'"
                        />
                        <UButton
                          type="button"
                          size="xs"
                          :color="brandPlazaDescMode === 'preview' ? 'primary' : 'neutral'"
                          :variant="brandPlazaDescMode === 'preview' ? 'soft' : 'ghost'"
                          icon="i-lucide-eye"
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
                        icon="i-lucide-x"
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

                  <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
                    <span>{{ t('subsiteAdmin.brand.modelPlazaDescriptionHint') }}</span>
                    <span class="shrink-0 tabular-nums" :class="brandPlazaDescCharCount > 10000 ? 'text-error' : ''">
                      {{ brandPlazaDescCharCount }} / 10000
                    </span>
                  </div>
                </div>
              </div>

              <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
                <UFormField
                  :label="t('subsiteAdmin.brand.showMainAnnouncements')"
                  class="flex items-center justify-between gap-2.5 sm:justify-start"
                >
                  <USwitch v-model="brandForm.show_main_announcements" />
                </UFormField>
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

          <div class="surface-card overflow-hidden">
            <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center sm:justify-between sm:p-5">
              <div>
                <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.brand.announcementsTitle') }}</h2>
                <p class="mt-1 text-sm text-muted">{{ t('subsiteAdmin.brand.announcementsDescription') }}</p>
              </div>
              <UButton
                color="primary"
                icon="i-lucide-plus"
                class="w-full justify-center sm:w-auto"
                :label="t('subsiteAdmin.brand.newAnnouncement')"
                data-testid="new-announcement-btn"
                @click="openAnnouncementDialog(null)"
              />
            </div>

            <div class="px-4 pt-3 sm:px-5">
              <SubsiteBatchBar
                v-if="!isSubsiteReadOnly"
                :count="announcementSelection.selectedCount.value"
                @clear="announcementSelection.clear"
              >
                <UButton
                  size="xs"
                  color="success"
                  variant="subtle"
                  icon="i-lucide-check-circle-2"
                  :loading="batchRunningAnnouncements"
                  :label="t('subsiteAdmin.batch.enable')"
                  data-testid="announcements-batch-enable"
                  @click="requestAnnouncementBatch('enable')"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="subtle"
                  icon="i-lucide-pause-circle"
                  :loading="batchRunningAnnouncements"
                  :label="t('subsiteAdmin.batch.disable')"
                  data-testid="announcements-batch-disable"
                  @click="requestAnnouncementBatch('disable')"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="subtle"
                  icon="i-lucide-trash-2"
                  :loading="batchRunningAnnouncements"
                  :label="t('subsiteAdmin.batch.delete')"
                  data-testid="announcements-batch-delete"
                  @click="requestAnnouncementBatch('delete')"
                />
              </SubsiteBatchBar>
            </div>

            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="announcementColumns"
                :data="announcements"
                :loading="announcementsLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="announcementSelection.selectedIds.value"
                row-key="id"
                @update:selected-keys="(keys) => announcementSelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-title="{ row }">
                  <div class="min-w-0 max-w-md space-y-0.5 whitespace-normal break-words">
                    <div class="flex items-center gap-1">
                      <p class="font-semibold text-highlighted wrap-anywhere">{{ row.title }}</p>
                      <button
                        type="button"
                        class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.name')"
                        :data-testid="`copy-announcement-title-${row.id}`"
                        @click.stop="copyValue(row.title)"
                      >
                        <Icon name="copy" size="xs" />
                      </button>
                    </div>
                    <p class="line-clamp-2 whitespace-pre-wrap text-xs text-muted wrap-anywhere">{{ row.content }}</p>
                  </div>
                </template>

                <template #cell-status="{ row }">
                  <UBadge
                    :color="row.status === 'active' ? 'success' : row.status === 'draft' ? 'warning' : 'neutral'"
                    variant="subtle"
                    size="xs"
                  >
                    {{ t(`subsiteAdmin.brand.announcementStatus.${row.status}`) }}
                  </UBadge>
                </template>

                <template #cell-notify_mode="{ row }">
                  <UBadge color="neutral" variant="outline" size="xs">
                    {{ t(`subsiteAdmin.brand.announcementNotify.${row.notify_mode}`) }}
                  </UBadge>
                </template>

                <template #cell-updated_at="{ row }">
                  <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.updated_at) }}</span>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-0.5">
                    <AdminRowAction
                      :label="t('common.edit')"
                      icon="edit"
                      @click="openAnnouncementDialog(row)"
                    />
                    <AdminRowAction
                      :label="t('common.delete')"
                      icon="trash"
                      tone="danger"
                      @click="pendingDeleteAnnouncement = row"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState
                    icon="i-lucide-megaphone"
                    :title="t('subsiteAdmin.brand.announcementsEmpty')"
                    :action-text="t('subsiteAdmin.brand.newAnnouncement')"
                    @action="openAnnouncementDialog(null)"
                  />
                </template>
              </DataTable>
            </div>
          </div>
        </section>

        <!-- ==================== TAB 4: GROUP PRICING ==================== -->
        <section v-show="activeTab === 'pricing'" class="space-y-5" data-testid="subsite-panel-pricing">
          <UAlert
            color="primary"
            variant="subtle"
            icon="i-lucide-shield-check"
            :title="t('subsiteAdmin.pricing.guardrailTitle')"
            :description="t('subsiteAdmin.pricing.guardrailDescription', {
              freezeDays: overview.subsite.commission_freeze_days
            })"
          />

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
                  icon="i-lucide-search"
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
                      <UIcon name="i-lucide-x" class="h-3.5 w-3.5" />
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
                  v-if="hasActiveOwnerPricingFilter"
                  type="button"
                  size="sm"
                  color="neutral"
                  variant="subtle"
                  icon="i-lucide-rotate-ccw"
                  class="w-full justify-center sm:w-auto"
                  :label="t('subsiteAdmin.pricing.filters.reset')"
                  data-testid="owner-pricing-filter-reset"
                  @click="resetOwnerPricingFilters"
                />
              </div>
            </div>

            <div
              v-if="groups.length > 0"
              class="flex flex-col gap-3 border-b border-default bg-elevated/40 px-4 py-3.5"
              data-testid="owner-pricing-quick-setup"
            >
              <div class="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
                <div class="flex flex-wrap items-center gap-2.5">
                  <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                    <UIcon name="i-lucide-sparkles" class="h-3.5 w-3.5 text-primary" />
                    {{ t('subsiteAdmin.pricing.quickSetup.title') }}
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
                    type="number"
                    min="0"
                    step="any"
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
                    type="number"
                    min="0"
                    step="any"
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
                  icon="i-lucide-wand-sparkles"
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

              <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
                <span>
                  {{ t('subsiteAdmin.pricing.quickSetup.hint') }}
                </span>
                <span
                  v-if="hasActiveOwnerPricingFilter"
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
                    <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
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
                        v-model.trim="inlineRenameValue"
                        size="sm"
                        maxlength="80"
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
                        icon="i-lucide-check"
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
                        icon="i-lucide-x"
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
                        icon="i-lucide-pencil"
                        :label="t('subsiteAdmin.pricing.renameAction')"
                        :disabled="batchSavingGroups || savingGroup || savingInlineRename || togglingGroupId !== null"
                        :data-testid="`rename-group-${row.group_id}`"
                        @click="startInlineGroupRename(row)"
                      />
                    </div>
                    <p
                      v-if="row.description"
                      class="mt-0.5 line-clamp-2 text-xs text-muted wrap-anywhere"
                      :title="row.description"
                    >
                      {{ row.description }}
                    </p>
                  </div>
                </template>

                <template #cell-floor_rate="{ row }">
                  <div class="text-right tabular-nums text-muted">
                    <div>{{ formatSubsiteRate(row.floor_rate_multiplier) }}</div>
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
                      :icon="row.enabled ? 'i-lucide-eye-off' : groupNeedsPricingConfirmation(row) ? 'i-lucide-tag' : 'i-lucide-eye'"
                      :loading="togglingGroupId === row.group_id"
                      :disabled="batchSavingGroups || savingGroup || savingInlineRename || (togglingGroupId !== null && togglingGroupId !== row.group_id)"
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
                    icon="i-lucide-filter-x"
                    :title="t('subsiteAdmin.pricing.filters.emptyFiltered')"
                  >
                    <template #action>
                      <UButton
                        size="sm"
                        color="primary"
                        variant="soft"
                        icon="i-lucide-rotate-ccw"
                        :label="t('subsiteAdmin.pricing.filters.reset')"
                        data-testid="owner-pricing-empty-reset"
                        @click="resetOwnerPricingFilters"
                      />
                    </template>
                  </EmptyState>
                  <EmptyState v-else icon="i-lucide-layers" :title="t('subsiteAdmin.pricing.empty')" />
                </template>
              </DataTable>
            </div>
          </div>
        </section>

        <!-- ==================== TAB 4B: SELF-OPERATED ACCOUNTS & GROUPS ==================== -->
        <section v-show="activeTab === 'selfOperated'">
          <SubsiteSelfOperatedPanel
            ref="selfOperatedPanelRef"
            :read-only="isSubsiteReadOnly"
          />
        </section>

        <!-- ==================== TAB 4C: CUSTOM INVITE REBATE ==================== -->
        <section v-show="activeTab === 'affiliate'">
          <SubsiteAffiliatePanel
            ref="affiliatePanelRef"
            :read-only="isSubsiteReadOnly"
            @updated="void loadOverview()"
          />
        </section>

        <!-- ==================== TAB 5: DOWNSTREAM USERS ==================== -->
        <section v-show="activeTab === 'users'" class="space-y-4" data-testid="subsite-panel-users">
          <div class="surface-card overflow-hidden">
            <div class="flex flex-col gap-2.5 border-b border-default p-4 sm:flex-row sm:items-center">
              <SearchInput
                v-model="usersQuery.search"
                class="min-w-0 flex-1"
                :placeholder="t('subsiteAdmin.users.searchPlaceholder')"
                @search="handleUsersSearch"
              />
              <div class="flex items-center gap-2 sm:contents">
                <div class="min-w-0 flex-1 sm:w-44 sm:flex-initial">
                  <Select
                    v-model="usersQuery.status"
                    size="sm"
                    :options="userStatusFilterOptions"
                    :searchable="false"
                    @update:model-value="handleUsersSearch"
                  />
                </div>
                <UButton
                  color="neutral"
                  variant="outline"
                  class="shrink-0 justify-center"
                  :label="t('common.search')"
                  @click="handleUsersSearch"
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
                  icon="i-lucide-check-circle-2"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.enable')"
                  data-testid="users-batch-enable"
                  @click="requestUsersBatchEnable"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="subtle"
                  icon="i-lucide-pause-circle"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.disable')"
                  data-testid="users-batch-disable"
                  @click="openUsersBatchDisableDialog"
                />
                <UButton
                  size="xs"
                  color="primary"
                  variant="subtle"
                  icon="i-lucide-layers"
                  :loading="batchRunningUsers"
                  :label="t('subsiteAdmin.batch.setAllowedGroups')"
                  data-testid="users-batch-groups"
                  @click="openUsersBatchGroupsDialog"
                />
              </SubsiteBatchBar>
            </div>

            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="userColumns"
                :data="users"
                :loading="usersLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="userSelection.selectedIds.value"
                row-key="id"
                @update:selected-keys="(keys) => userSelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-user="{ row }">
                  <div class="min-w-0 whitespace-normal break-words">
                    <div class="flex flex-wrap items-center gap-1 font-medium text-highlighted wrap-anywhere">
                      <span>{{ row.email }}</span>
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
                    <div class="mt-0.5 flex flex-wrap items-center gap-1 text-xs text-muted wrap-anywhere">
                      <span>{{ row.username || '—' }}</span>
                      <button
                        type="button"
                        class="rounded bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums text-muted hover:text-primary"
                        :title="t('subsiteAdmin.copy.id')"
                        :data-testid="`copy-user-id-${row.id}`"
                        @click.stop="copyValue(String(row.id))"
                      >
                        #{{ row.id }}
                      </button>
                    </div>
                  </div>
                </template>

                <template #cell-status="{ row }">
                  <UBadge :color="row.status === 'active' ? 'success' : 'error'" variant="subtle" size="sm">
                    {{ row.status === 'active' ? t('subsiteAdmin.users.statusActive') : t('subsiteAdmin.users.statusDisabled') }}
                  </UBadge>
                </template>

                <template #cell-balance="{ row }">
                  <span :class="['amount', row.balance > 0 ? 'amount-positive' : 'text-highlighted']">
                    {{ formatSubsiteUsd(row.balance) }}
                  </span>
                </template>

                <template #cell-total_spent="{ row }">
                  <span class="amount amount-negative">
                    {{ formatSubsiteUsd(row.total_spent) }}
                  </span>
                </template>

                <template #cell-groups="{ row }">
                  <div class="whitespace-normal text-xs text-muted">
                    <div
                      v-if="Array.isArray(row.allowed_groups) && row.allowed_groups.length === 0"
                      class="font-medium text-warning"
                      :data-testid="`user-groups-empty-${row.id}`"
                    >
                      {{ t('subsiteAdmin.users.noGroupsAllowedLabel') }}
                    </div>
                    <div v-else>
                      {{
                        Array.isArray(row.allowed_groups)
                          ? t('subsiteAdmin.users.restrictedGroupsCount', { count: row.allowed_groups.length })
                          : t('subsiteAdmin.users.allGroupsLabel')
                      }}
                    </div>
                    <div v-if="row.group_rates && Object.keys(row.group_rates).length > 0" class="text-primary">
                      {{ t('subsiteAdmin.users.customRatesCount', { count: Object.keys(row.group_rates).length }) }}
                    </div>
                  </div>
                </template>

                <template #cell-created_at="{ row }">
                  <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-0.5">
                    <AdminRowAction
                      :label="t('subsiteAdmin.users.clawbackButton')"
                      tone="danger"
                      :disabled="isSubsiteReadOnly"
                      :data-testid="`clawback-user-${row.id}`"
                      @click="openClawbackModal(row)"
                    >
                      <template #icon>
                        <UIcon name="i-lucide-rotate-ccw" class="size-4" aria-hidden="true" />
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
                  <EmptyState icon="i-lucide-users" :title="t('subsiteAdmin.users.empty')" />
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
          v-if="usageTabMounted"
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
        <section v-show="activeTab === 'tickets'" class="space-y-4" data-testid="subsite-panel-tickets">
          <div class="surface-card overflow-hidden">
            <div class="flex flex-col gap-2.5 border-b border-default p-4 sm:flex-row sm:items-center">
              <SearchInput
                v-model="ticketsQuery.search"
                class="min-w-0 flex-1"
                :placeholder="t('subsiteAdmin.tickets.searchPlaceholder')"
                @search="handleTicketsSearch"
              />
              <div class="flex items-center gap-2 sm:contents">
                <div class="min-w-0 flex-1 sm:w-44 sm:flex-initial">
                  <Select
                    v-model="ticketsQuery.status"
                    size="sm"
                    :options="ticketStatusFilterOptions"
                    :searchable="false"
                    @update:model-value="handleTicketsSearch"
                  />
                </div>
                <UButton
                  color="neutral"
                  variant="outline"
                  class="shrink-0 justify-center"
                  :label="t('common.search')"
                  @click="handleTicketsSearch"
                />
              </div>
              <UButton
                color="primary"
                icon="i-lucide-plus"
                class="w-full shrink-0 justify-center sm:w-auto"
                :label="t('subsiteAdmin.tickets.newTicket')"
                data-testid="open-create-ticket-btn"
                @click="openCreateTicketDialog"
              />
            </div>

            <div v-if="!isSubsiteReadOnly && ticketSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
              <SubsiteBatchBar
                :count="ticketSelection.selectedCount.value"
                @clear="ticketSelection.clear"
              >
                <UButton
                  size="xs"
                  color="success"
                  variant="subtle"
                  icon="i-lucide-check-circle-2"
                  :loading="batchRunningTickets"
                  :label="t('subsiteAdmin.batch.resolve')"
                  data-testid="tickets-batch-resolve"
                  @click="requestTicketsBatch('resolve')"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="subtle"
                  icon="i-lucide-lock"
                  :loading="batchRunningTickets"
                  :label="t('subsiteAdmin.batch.close')"
                  data-testid="tickets-batch-close"
                  @click="requestTicketsBatch('close')"
                />
              </SubsiteBatchBar>
            </div>

            <div class="max-md:bg-elevated/35 max-md:p-3">
              <DataTable
                :columns="ticketColumns"
                :data="tickets"
                :loading="ticketsLoading"
                :selectable="!isSubsiteReadOnly"
                :selected-keys="ticketSelection.selectedIds.value"
                row-key="id"
                @update:selected-keys="(keys) => ticketSelection.setSelectedIds(keys.map(Number))"
              >
                <template #cell-id="{ row }">
                  <button
                    type="button"
                    class="rounded bg-elevated px-1.5 py-0.5 font-mono text-xs tabular-nums text-muted hover:text-primary"
                    :title="t('subsiteAdmin.copy.ticketNo')"
                    :data-testid="`copy-ticket-id-${row.id}`"
                    @click.stop="copyValue(String(row.id))"
                  >
                    #{{ row.id }}
                  </button>
                </template>

                <template #cell-subject="{ row }">
                  <span class="block max-w-md whitespace-normal break-words font-medium text-highlighted wrap-anywhere">{{ row.subject }}</span>
                </template>

                <template #cell-user="{ row }">
                  <div class="flex items-center gap-1 whitespace-normal break-words text-default wrap-anywhere">
                    <span>{{ row.user_email || `#${row.user_id}` }}</span>
                    <button
                      v-if="row.user_email"
                      type="button"
                      class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                      :title="t('subsiteAdmin.copy.email')"
                      :data-testid="`copy-ticket-email-${row.id}`"
                      @click.stop="copyValue(row.user_email)"
                    >
                      <Icon name="copy" size="xs" />
                    </button>
                  </div>
                </template>

                <template #cell-status="{ row }">
                  <UBadge
                    :color="row.status === 'open' ? 'warning' : row.status === 'resolved' ? 'success' : 'neutral'"
                    variant="subtle"
                    size="sm"
                  >
                    {{ ticketStatusLabel(row.status) }}
                  </UBadge>
                </template>

                <template #cell-updated_at="{ row }">
                  <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.updated_at) }}</span>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-0.5">
                    <AdminRowAction
                      :label="t('subsiteAdmin.tickets.viewButton')"
                      icon="eye"
                      tone="primary"
                      :data-testid="`open-ticket-${row.id}`"
                      @click="openTicketDetail(row.id)"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState
                    icon="i-lucide-message-circle"
                    :title="t('subsiteAdmin.tickets.empty')"
                    :action-text="t('subsiteAdmin.tickets.newTicket')"
                    @action="openCreateTicketDialog"
                  />
                </template>
              </DataTable>
            </div>

            <Pagination
              v-if="ticketsTotal > 0"
              :page="ticketsQuery.page"
              :total="ticketsTotal"
              :page-size="ticketsQuery.page_size"
              @update:page="handleTicketsPageChange"
              @update:pageSize="handleTicketsPageSizeChange"
            />
          </div>
        </section>

        <!-- ==================== TAB 7: REDEEM CODES, BALANCE TRANSFER, LEDGER, ORDERS, AUDIT ==================== -->
        <section v-show="activeTab === 'finance'" class="space-y-4 sm:space-y-5" data-testid="subsite-panel-finance">
          <div class="-mx-1 flex flex-nowrap gap-2 overflow-x-auto px-1 pb-0.5 pr-6 [mask-image:linear-gradient(to_right,black_calc(100%-24px),transparent)] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden sm:mx-0 sm:flex-wrap sm:overflow-visible sm:px-0 sm:[mask-image:none]">
            <UButton
              v-for="sub in financeSubtabs"
              :key="sub.value"
              size="sm"
              class="shrink-0 whitespace-nowrap"
              :color="financeSubtab === sub.value ? 'primary' : 'neutral'"
              :variant="financeSubtab === sub.value ? 'solid' : 'outline'"
              :label="sub.label"
              :data-testid="`finance-subtab-${sub.value}`"
              @click="switchFinanceSubtab(sub.value)"
            />
          </div>

          <!-- Sub-panel A: Redeem Codes & Balance Transfer -->
          <div v-if="financeSubtab === 'codesAndTransfer'" class="space-y-4 sm:space-y-5">
            <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-5">
              <!-- Balance Transfer -->
              <div class="surface-card space-y-4 p-4 sm:p-5 lg:col-span-2">
                <div class="flex items-start justify-between gap-2">
                  <div>
                    <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.finance.transferTitle') }}</h3>
                    <p class="mt-1 text-xs leading-5 text-muted">{{ t('subsiteAdmin.finance.transferDescription') }}</p>
                  </div>
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="outline"
                    icon="i-lucide-rotate-ccw"
                    class="shrink-0"
                    :disabled="isSubsiteReadOnly"
                    :label="t('subsiteAdmin.users.clawbackButton')"
                    data-testid="finance-open-clawback-btn"
                    @click="openClawbackModal(null)"
                  />
                </div>
                <form class="space-y-3" @submit.prevent="handleBalanceTransfer">
                  <UFormField :label="t('subsiteAdmin.finance.transferTargetUserLabel')" required>
                    <UInput
                      v-model.number="balanceTransferForm.user_id"
                      type="number"
                      min="1"
                      class="w-full"
                      :placeholder="t('subsiteAdmin.finance.transferTargetUserPlaceholder')"
                      data-testid="balance-transfer-user-id"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.finance.transferAmountLabel')" required>
                    <UInput
                      v-model.number="balanceTransferForm.amount"
                      type="number"
                      min="0.01"
                      step="any"
                      class="w-full"
                      data-testid="balance-transfer-amount"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.finance.fundingSourceLabel')">
                    <Select
                      v-model="balanceTransferForm.funding_source"
                      :options="fundingSourceOptions"
                      :searchable="false"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.finance.transferNotesLabel')">
                    <UInput v-model.trim="balanceTransferForm.notes" class="w-full" maxlength="200" />
                  </UFormField>
                  <UButton
                    type="submit"
                    color="primary"
                    block
                    :loading="transferringBalance"
                    :label="t('subsiteAdmin.finance.transferSubmit')"
                    data-testid="balance-transfer-submit"
                  />
                </form>
              </div>

              <!-- Subsite Redeem Codes -->
              <div class="surface-card overflow-hidden lg:col-span-3">
                <div class="space-y-4 border-b border-default p-4 sm:p-5">
                  <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                    <div>
                      <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.finance.redeemTitle') }}</h3>
                      <p class="mt-1 text-xs leading-5 text-muted">{{ t('subsiteAdmin.finance.redeemDescription') }}</p>
                    </div>
                    <UButton
                      color="primary"
                      icon="i-lucide-ticket-plus"
                      class="w-full shrink-0 justify-center sm:w-auto"
                      :label="t('subsiteAdmin.finance.createRedeemButton')"
                      data-testid="open-create-redeem-btn"
                      @click="createRedeemOpen = true"
                    />
                  </div>

                  <div v-if="lastGeneratedCodes.length > 0" class="space-y-2 rounded-lg border border-primary/30 bg-primary/5 p-3.5">
                    <div class="flex items-center justify-between gap-2">
                      <span class="text-xs font-semibold text-primary">{{ t('subsiteAdmin.finance.generatedCodesReceipt') }}</span>
                      <UButton
                        size="xs"
                        color="primary"
                        variant="soft"
                        icon="i-lucide-copy"
                        :label="t('common.copy')"
                        @click="copyValue(lastGeneratedCodes.map((c) => c.code).join('\n'))"
                      />
                    </div>
                    <div class="flex flex-wrap gap-1.5">
                      <code
                        v-for="c in lastGeneratedCodes"
                        :key="c.code"
                        class="rounded-md border border-default bg-default px-2 py-1 font-mono text-xs text-highlighted"
                      >
                        {{ c.code }}
                      </code>
                    </div>
                  </div>
                </div>

                <div v-if="!isSubsiteReadOnly && redeemCodeSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
                  <SubsiteBatchBar
                    :count="redeemCodeSelection.selectedCount.value"
                    @clear="redeemCodeSelection.clear"
                  >
                    <UButton
                      size="xs"
                      color="error"
                      variant="subtle"
                      icon="i-lucide-ban"
                      :loading="batchRunningRedeemCodes"
                      :label="t('subsiteAdmin.batch.revoke')"
                      data-testid="redeem-codes-batch-revoke"
                      @click="batchRevokeRedeemConfirmOpen = true"
                    />
                  </SubsiteBatchBar>
                </div>

                <div class="max-md:bg-elevated/35 max-md:p-3">
                  <DataTable
                    :columns="redeemColumns"
                    :data="redeemCodes"
                    :loading="redeemLoading"
                    :selectable="!isSubsiteReadOnly"
                    :selected-keys="redeemCodeSelection.selectedIds.value"
                    row-key="id"
                    @update:selected-keys="(keys) => redeemCodeSelection.setSelectedIds(keys.map(Number))"
                  >
                    <template #cell-code="{ row }">
                      <div class="flex items-center gap-1.5">
                        <code class="font-mono text-xs text-highlighted">{{ row.code }}</code>
                        <button
                          type="button"
                          class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                          :title="t('subsiteAdmin.copy.code')"
                          :data-testid="`copy-redeem-code-${row.id}`"
                          @click.stop="copyValue(row.code)"
                        >
                          <Icon name="copy" size="xs" />
                        </button>
                      </div>
                    </template>

                    <template #cell-value="{ row }">
                      <span class="amount amount-positive text-xs">{{ formatSubsiteUsd(row.value) }}</span>
                    </template>

                    <template #cell-status="{ row }">
                      <UBadge
                        :color="row.status === 'unused' ? 'primary' : row.status === 'used' ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ t(`subsiteAdmin.finance.redeemStatus.${row.status}`) }}
                      </UBadge>
                    </template>

                    <template #cell-user="{ row }">
                      <span class="block whitespace-normal break-words text-xs text-muted wrap-anywhere">{{ row.used_by_email || '—' }}</span>
                    </template>

                    <template #cell-actions="{ row }">
                      <div class="flex items-center justify-end gap-0.5">
                        <AdminRowAction
                          v-if="row.status === 'unused' || row.status === 'expired'"
                          :label="t('subsiteAdmin.finance.revokeCode')"
                          icon="ban"
                          tone="danger"
                          :data-testid="`revoke-redeem-${row.id}`"
                          @click="pendingRevokeRedeem = row"
                        />
                      </div>
                    </template>

                    <template #empty>
                      <EmptyState
                        icon="i-lucide-ticket"
                        :title="t('subsiteAdmin.finance.redeemEmpty')"
                        :action-text="t('subsiteAdmin.finance.createRedeemButton')"
                        @action="createRedeemOpen = true"
                      />
                    </template>
                  </DataTable>
                </div>

                <Pagination
                  v-if="redeemTotal > 0"
                  :page="redeemQuery.page"
                  :total="redeemTotal"
                  :page-size="redeemQuery.page_size"
                  @update:page="handleRedeemPageChange"
                  @update:pageSize="handleRedeemPageSizeChange"
                />
              </div>
            </div>
          </div>

          <!-- Sub-panel A2: Zero-Cost Bonus Redeem Codes -->
          <SubsiteBonusCodesPanel
            v-else-if="financeSubtab === 'bonusCodes'"
            ref="bonusCodesPanelRef"
            :read-only="isSubsiteReadOnly"
          />

          <!-- Sub-panel B: Commission Ledger -->
          <div v-else-if="financeSubtab === 'ledger'" class="surface-card overflow-hidden">
            <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center">
              <div class="w-full sm:w-44">
                <Select
                  v-model="ledgerQuery.status"
                  size="sm"
                  :options="ledgerStatusOptions"
                  :searchable="false"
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
                  <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
                </template>

                <template #cell-source_ref_id="{ row }">
                  <div class="flex max-w-xs items-center gap-1 whitespace-normal break-words">
                    <span class="font-mono text-xs text-default wrap-anywhere">{{ row.source_ref_id }}</span>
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
                  <div class="flex items-center gap-1 whitespace-normal break-words text-xs text-default wrap-anywhere">
                    <span>{{ row.user_email || `#${row.user_id}` }}</span>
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
                  <EmptyState icon="i-lucide-book-open-text" :title="t('subsiteAdmin.finance.ledgerEmpty')" />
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
                  <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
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
                  <EmptyState icon="i-lucide-scroll-text" :title="t('subsiteAdmin.finance.auditEmpty')" />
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
        <section v-show="activeTab === 'security'" class="space-y-5" data-testid="subsite-panel-security">
          <div v-if="securityLoading && !securityConfig" class="grid grid-cols-1 gap-4">
            <div v-for="n in 3" :key="n" class="surface-card space-y-3 p-5">
              <Skeleton variant="text" width="36%" height="18px" />
              <Skeleton variant="text" width="80%" height="14px" />
              <Skeleton variant="text" width="100%" height="40px" />
            </div>
          </div>

          <template v-else-if="securityConfig">
            <UAlert
              v-if="securityConfig.admin_reset_reason"
              color="warning"
              variant="subtle"
              icon="i-lucide-shield-alert"
              :title="t('subsiteAdmin.security.adminResetBanner', { reason: securityConfig.admin_reset_reason })"
              data-testid="security-admin-reset-banner"
            />

            <!-- 1. Captcha Isolation -->
            <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-captcha-card" @submit.prevent="handleSaveSecurityCaptcha">
              <div class="flex flex-wrap items-start justify-between gap-3">
                <div class="space-y-1">
                  <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.captcha.title') }}</h2>
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.security.captcha.description') }}</p>
                </div>
                <UBadge
                  :color="securityConfig.admin_disabled_captcha ? 'error' : captchaForm.captcha_provider === 'disabled' ? 'neutral' : 'success'"
                  variant="subtle"
                  size="sm"
                >
                  {{ t(`subsiteAdmin.security.captcha.providers.${captchaForm.captcha_provider}`) }}
                </UBadge>
              </div>

              <UAlert
                v-if="securityConfig.admin_disabled_captcha"
                color="error"
                variant="subtle"
                icon="i-lucide-shield-off"
                :title="t('subsiteAdmin.security.captcha.adminDisabledBanner')"
                data-testid="security-captcha-admin-disabled"
              />

              <UFormField :label="t('subsiteAdmin.security.captcha.providerLabel')">
                <Select
                  v-model="captchaForm.captcha_provider"
                  :options="captchaProviderOptions"
                  :searchable="false"
                  :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                  data-testid="security-captcha-provider-select"
                />
              </UFormField>

              <div v-if="captchaForm.captcha_provider === 'turnstile'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <UFormField :label="t('subsiteAdmin.security.captcha.turnstileSiteKey')" required>
                  <UInput
                    v-model.trim="captchaForm.turnstile_site_key"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    placeholder="0x4AAAAAAA..."
                    data-testid="security-turnstile-site-key"
                  />
                </UFormField>
                <UFormField>
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.turnstileSecretKey') }}</span>
                      <UBadge
                        :color="securityConfig.turnstile_secret_key_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                        data-testid="security-turnstile-secret-badge"
                      >
                        {{ securityConfig.turnstile_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.turnstile_secret_key"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.turnstile_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-turnstile-secret-key"
                  />
                </UFormField>
              </div>

              <div v-else-if="captchaForm.captcha_provider === 'tencent'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <UFormField :label="t('subsiteAdmin.security.captcha.tencentAppId')" required>
                  <UInput
                    v-model.trim="captchaForm.tencent_app_id"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    data-testid="security-tencent-app-id"
                  />
                </UFormField>
                <UFormField :label="t('subsiteAdmin.security.captcha.tencentRegion')">
                  <Select
                    v-model="captchaForm.tencent_region"
                    :options="tencentRegionOptions"
                    :searchable="false"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    data-testid="security-tencent-region-select"
                  />
                </UFormField>
                <UFormField>
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.tencentAppSecretKey') }}</span>
                      <UBadge
                        :color="securityConfig.tencent_app_secret_key_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ securityConfig.tencent_app_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.tencent_app_secret_key"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.tencent_app_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-tencent-app-secret"
                  />
                </UFormField>
                <UFormField>
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.tencentCloudSecretId') }}</span>
                      <UBadge
                        :color="securityConfig.tencent_cloud_secret_id_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ securityConfig.tencent_cloud_secret_id_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.tencent_cloud_secret_id"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.tencent_cloud_secret_id_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-tencent-cloud-id"
                  />
                </UFormField>
                <UFormField class="sm:col-span-2">
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.tencentCloudSecretKey') }}</span>
                      <UBadge
                        :color="securityConfig.tencent_cloud_secret_key_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ securityConfig.tencent_cloud_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.tencent_cloud_secret_key"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.tencent_cloud_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-tencent-cloud-key"
                  />
                </UFormField>
              </div>

              <div v-else-if="captchaForm.captcha_provider === 'aliyun'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <UFormField :label="t('subsiteAdmin.security.captcha.aliyunSceneId')" required>
                  <UInput
                    v-model.trim="captchaForm.aliyun_scene_id"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    data-testid="security-aliyun-scene-id"
                  />
                </UFormField>
                <UFormField :label="t('subsiteAdmin.security.captcha.aliyunPrefix')" required>
                  <UInput
                    v-model.trim="captchaForm.aliyun_prefix"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    data-testid="security-aliyun-prefix"
                  />
                </UFormField>
                <UFormField :label="t('subsiteAdmin.security.captcha.aliyunRegion')">
                  <Select
                    v-model="captchaForm.aliyun_region"
                    :options="aliyunRegionOptions"
                    :searchable="false"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    data-testid="security-aliyun-region-select"
                  />
                </UFormField>
                <UFormField>
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.aliyunAccessKeyId') }}</span>
                      <UBadge
                        :color="securityConfig.aliyun_access_key_id_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ securityConfig.aliyun_access_key_id_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.aliyun_access_key_id"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.aliyun_access_key_id_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-aliyun-ak"
                  />
                </UFormField>
                <UFormField class="sm:col-span-2">
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.captcha.aliyunAccessKeySecret') }}</span>
                      <UBadge
                        :color="securityConfig.aliyun_access_key_secret_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ securityConfig.aliyun_access_key_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="captchaForm.aliyun_access_key_secret"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_captcha)"
                    :placeholder="securityConfig.aliyun_access_key_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    data-testid="security-aliyun-sk"
                  />
                </UFormField>
              </div>

              <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
                <p class="text-xs text-muted">{{ t('subsiteAdmin.security.captcha.originWipeNote') }}</p>
                <UButton
                  type="submit"
                  color="primary"
                  class="w-full shrink-0 justify-center sm:w-auto"
                  :loading="savingSecurityCaptcha"
                  :disabled="savingSecurityCaptcha || Boolean(securityConfig.admin_disabled_captcha)"
                  :label="t('subsiteAdmin.security.captcha.save')"
                  data-testid="security-captcha-save-btn"
                />
              </div>
            </form>

            <!-- 2. OAuth 6-Provider Isolation -->
            <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-oauth-card" @submit.prevent="handleSaveSecurityOAuth">
              <div class="space-y-1">
                <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.oauth.title') }}</h2>
                <p class="text-xs text-muted">{{ t('subsiteAdmin.security.oauth.description') }}</p>
              </div>

              <UAlert
                v-if="securityConfig.admin_disabled_oauth"
                color="error"
                variant="subtle"
                icon="i-lucide-shield-off"
                :title="t('subsiteAdmin.security.oauth.adminDisabledBanner')"
                data-testid="security-oauth-admin-disabled"
              />

              <div class="space-y-4">
                <div
                  v-for="providerKey in SUBSITE_OAUTH_PROVIDER_KEYS"
                  :key="providerKey"
                  class="space-y-3 rounded-xl border border-default bg-muted/20 p-4"
                  :data-testid="`security-oauth-provider-${providerKey}`"
                >
                  <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                    <div class="flex flex-wrap items-center gap-2">
                      <h3 class="text-sm font-semibold text-highlighted">
                        {{ t(`subsiteAdmin.security.oauth.providers.${providerKey}`) }}
                      </h3>
                      <UBadge
                        :color="oauthForms[providerKey].mode === 'custom' ? 'primary' : oauthForms[providerKey].mode === 'inherit_platform' ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                      >
                        {{ t(`subsiteAdmin.security.oauth.modes.${oauthForms[providerKey].mode}`) }}
                      </UBadge>
                    </div>
                    <div class="w-full sm:w-56">
                      <Select
                        v-model="oauthForms[providerKey].mode"
                        :options="oauthModeOptions"
                        :searchable="false"
                        size="sm"
                        :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                        :data-testid="`security-oauth-${providerKey}-mode`"
                      />
                    </div>
                  </div>

                  <p v-if="oauthForms[providerKey].mode === 'inherit_platform'" class="text-xs text-muted">
                    {{ t('subsiteAdmin.security.oauth.inheritHint') }}
                  </p>
                  <p v-else-if="oauthForms[providerKey].mode === 'disabled'" class="text-xs text-muted">
                    {{ t('subsiteAdmin.security.oauth.disabledHint') }}
                  </p>

                  <div v-else class="space-y-3">
                    <div class="rounded-lg border border-default bg-default px-3 py-2">
                      <p class="text-[11px] font-medium text-muted">{{ t('subsiteAdmin.security.oauth.callbackUrlLabel') }}</p>
                      <div v-if="securityConfig.oauth_providers?.[providerKey]?.callback_url" class="mt-1 flex items-center gap-2">
                        <code class="min-w-0 flex-1 font-mono text-xs text-highlighted wrap-anywhere" :data-testid="`security-oauth-${providerKey}-callback`">
                          {{ securityConfig.oauth_providers[providerKey].callback_url }}
                        </code>
                        <UButton
                          type="button"
                          size="xs"
                          color="neutral"
                          variant="outline"
                          icon="i-lucide-copy"
                          :label="t('common.copy')"
                          :data-testid="`security-oauth-${providerKey}-copy-callback`"
                          @click="copyOAuthCallbackUrl(securityConfig.oauth_providers[providerKey].callback_url || '')"
                        />
                      </div>
                      <p v-else class="mt-1 text-xs text-muted">{{ t('subsiteAdmin.security.oauth.callbackUrlEmpty') }}</p>
                    </div>

                    <div v-if="providerKey === 'wechat'" class="space-y-3">
                      <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default px-3 py-2">
                        <span class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.security.oauth.wechatOpenEnabled') }}</span>
                        <USwitch v-model="oauthForms.wechat.open_enabled" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                      </div>
                      <div v-if="oauthForms.wechat.open_enabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <UFormField :label="t('subsiteAdmin.security.oauth.wechatOpenAppId')" required>
                          <UInput v-model.trim="oauthForms.wechat.open_app_id" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-wechat-open-appid" />
                        </UFormField>
                        <UFormField>
                          <template #label>
                            <div class="flex items-center gap-2">
                              <span>{{ t('subsiteAdmin.security.oauth.wechatOpenAppSecret') }}</span>
                              <UBadge :color="securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? 'success' : 'neutral'" variant="subtle" size="xs">
                                {{ securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                              </UBadge>
                            </div>
                          </template>
                          <UInput
                            v-model="oauthForms.wechat.open_app_secret"
                            type="password"
                            autocomplete="new-password"
                            class="w-full"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            :placeholder="securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                            data-testid="security-oauth-wechat-open-secret"
                          />
                        </UFormField>
                      </div>

                      <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default px-3 py-2">
                        <span class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.security.oauth.wechatMpEnabled') }}</span>
                        <USwitch v-model="oauthForms.wechat.mp_enabled" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                      </div>
                      <div v-if="oauthForms.wechat.mp_enabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <UFormField :label="t('subsiteAdmin.security.oauth.wechatMpAppId')" required>
                          <UInput v-model.trim="oauthForms.wechat.mp_app_id" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-wechat-mp-appid" />
                        </UFormField>
                        <UFormField>
                          <template #label>
                            <div class="flex items-center gap-2">
                              <span>{{ t('subsiteAdmin.security.oauth.wechatMpAppSecret') }}</span>
                              <UBadge :color="securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? 'success' : 'neutral'" variant="subtle" size="xs">
                                {{ securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                              </UBadge>
                            </div>
                          </template>
                          <UInput
                            v-model="oauthForms.wechat.mp_app_secret"
                            type="password"
                            autocomplete="new-password"
                            class="w-full"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            :placeholder="securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                            data-testid="security-oauth-wechat-mp-secret"
                          />
                        </UFormField>
                      </div>
                    </div>

                    <div v-else class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <UFormField v-if="providerKey === 'oidc'" :label="t('subsiteAdmin.security.oauth.oidcProviderName')">
                        <UInput v-model.trim="oauthForms.oidc.provider_name" class="w-full" placeholder="OIDC" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-oidc-name" />
                      </UFormField>
                      <UFormField v-if="providerKey === 'oidc'" :label="t('subsiteAdmin.security.oauth.oidcIssuerUrl')" required>
                        <UInput v-model.trim="oauthForms.oidc.issuer_url" class="w-full" placeholder="https://idp.example.com" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-oidc-issuer" />
                      </UFormField>

                      <UFormField :label="t('subsiteAdmin.security.oauth.clientIdLabel')" required>
                        <UInput
                          v-model.trim="oauthForms[providerKey].client_id"
                          class="w-full"
                          :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                          :data-testid="`security-oauth-${providerKey}-client-id`"
                        />
                      </UFormField>

                      <UFormField>
                        <template #label>
                          <div class="flex items-center gap-2">
                            <span>{{ t('subsiteAdmin.security.oauth.clientSecretLabel') }}</span>
                            <UBadge
                              :color="securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? 'success' : 'neutral'"
                              variant="subtle"
                              size="xs"
                              :data-testid="`security-oauth-${providerKey}-secret-badge`"
                            >
                              {{ securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                            </UBadge>
                          </div>
                        </template>
                        <UInput
                          v-model="oauthForms[providerKey].client_secret"
                          type="password"
                          autocomplete="new-password"
                          class="w-full"
                          :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                          :placeholder="securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                          :data-testid="`security-oauth-${providerKey}-client-secret`"
                        />
                      </UFormField>

                      <UFormField :label="t('subsiteAdmin.security.oauth.scopesLabel')">
                        <UInput
                          v-model.trim="oauthForms[providerKey].scopes"
                          class="w-full"
                          :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                          :placeholder="providerKey === 'oidc' ? 'openid profile email' : ''"
                          :data-testid="`security-oauth-${providerKey}-scopes`"
                        />
                      </UFormField>

                      <UFormField v-if="providerKey === 'linuxdo'" :label="t('subsiteAdmin.security.oauth.tokenAuthMethodLabel')">
                        <Select
                          v-model="oauthForms.linuxdo.token_auth_method"
                          :options="linuxdoTokenAuthOptions"
                          :searchable="false"
                          :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                        />
                      </UFormField>

                      <template v-if="providerKey === 'dingtalk'">
                        <UFormField :label="t('subsiteAdmin.security.oauth.dingtalkCorpPolicy')">
                          <Select
                            v-model="oauthForms.dingtalk.corp_restriction_policy"
                            :options="dingtalkCorpPolicyOptions"
                            :searchable="false"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                          />
                        </UFormField>
                        <UFormField
                          v-if="oauthForms.dingtalk.corp_restriction_policy === 'internal_only'"
                          :label="t('subsiteAdmin.security.oauth.dingtalkInternalCorpId')"
                          required
                        >
                          <UInput
                            v-model.trim="oauthForms.dingtalk.internal_corp_id"
                            class="w-full"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            data-testid="security-oauth-dingtalk-corp-id"
                          />
                        </UFormField>
                      </template>

                      <template v-if="providerKey === 'oidc'">
                        <UFormField :label="t('subsiteAdmin.security.oauth.tokenAuthMethodLabel')">
                          <Select
                            v-model="oauthForms.oidc.token_auth_method"
                            :options="oidcTokenAuthOptions"
                            :searchable="false"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                          />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcDiscoveryUrl')">
                          <UInput v-model.trim="oauthForms.oidc.discovery_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcAuthorizeUrl')">
                          <UInput v-model.trim="oauthForms.oidc.authorize_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcTokenUrl')">
                          <UInput v-model.trim="oauthForms.oidc.token_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoUrl')">
                          <UInput v-model.trim="oauthForms.oidc.userinfo_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcJwksUrl')">
                          <UInput v-model.trim="oauthForms.oidc.jwks_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoEmailPath')">
                          <UInput
                            v-model.trim="oauthForms.oidc.userinfo_email_path"
                            class="w-full"
                            placeholder="email"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            data-testid="security-oauth-oidc-userinfo-email-path"
                          />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoIdPath')">
                          <UInput
                            v-model.trim="oauthForms.oidc.userinfo_id_path"
                            class="w-full"
                            placeholder="sub"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            data-testid="security-oauth-oidc-userinfo-id-path"
                          />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoUsernamePath')">
                          <UInput
                            v-model.trim="oauthForms.oidc.userinfo_username_path"
                            class="w-full"
                            placeholder="preferred_username"
                            :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                            data-testid="security-oauth-oidc-userinfo-username-path"
                          />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcAllowedSigningAlgs')">
                          <UInput v-model.trim="oauthForms.oidc.allowed_signing_algs" class="w-full" placeholder="RS256,ES256" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <UFormField :label="t('subsiteAdmin.security.oauth.oidcClockSkew')">
                          <UInput v-model.number="oauthForms.oidc.clock_skew_seconds" type="number" min="0" max="600" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                        </UFormField>
                        <div class="sm:col-span-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
                          <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                            <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcUsePkce') }}</span>
                            <USwitch v-model="oauthForms.oidc.use_pkce" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                          </div>
                          <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                            <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcValidateIdToken') }}</span>
                            <USwitch v-model="oauthForms.oidc.validate_id_token" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                          </div>
                          <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                            <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcRequireEmailVerified') }}</span>
                            <USwitch v-model="oauthForms.oidc.require_email_verified" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                          </div>
                        </div>
                      </template>
                    </div>
                  </div>
                </div>
              </div>

              <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
                <p class="text-xs text-muted">{{ t('subsiteAdmin.security.oauth.originWipeNote') }}</p>
                <UButton
                  type="submit"
                  color="primary"
                  class="w-full shrink-0 justify-center sm:w-auto"
                  :loading="savingSecurityOAuth"
                  :disabled="savingSecurityOAuth || Boolean(securityConfig.admin_disabled_oauth)"
                  :label="t('subsiteAdmin.security.oauth.save')"
                  data-testid="security-oauth-save-btn"
                />
              </div>
            </form>

            <!-- 3. Custom SMTP / Cloudflare Email Isolation -->
            <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-smtp-card" @submit.prevent="handleSaveSecuritySMTP">
              <div class="flex flex-wrap items-start justify-between gap-3">
                <div class="space-y-1">
                  <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.smtp.title') }}</h2>
                  <p class="text-xs text-muted">{{ t('subsiteAdmin.security.smtp.description') }}</p>
                </div>
                <div class="flex flex-wrap items-center gap-1.5">
                  <UBadge
                    v-if="smtpForm.smtp_mode === 'custom' && smtpForm.smtp_provider === 'cloudflare'"
                    color="warning"
                    variant="subtle"
                    size="sm"
                    data-testid="security-smtp-provider-badge"
                  >
                    {{ t('subsiteAdmin.security.smtp.providerBadgeCloudflare') }}
                  </UBadge>
                  <UBadge
                    :color="securityConfig.admin_disabled_smtp ? 'error' : smtpForm.smtp_mode === 'custom' ? 'primary' : 'neutral'"
                    variant="subtle"
                    size="sm"
                  >
                    {{ t(`subsiteAdmin.security.smtp.modes.${smtpForm.smtp_mode}`) }}
                  </UBadge>
                </div>
              </div>

              <UAlert
                v-if="securityConfig.admin_disabled_smtp"
                color="error"
                variant="subtle"
                icon="i-lucide-shield-off"
                :title="t('subsiteAdmin.security.smtp.adminDisabledBanner')"
                data-testid="security-smtp-admin-disabled"
              />

              <UFormField :label="t('subsiteAdmin.security.smtp.modeLabel')">
                <Select
                  v-model="smtpForm.smtp_mode"
                  :options="smtpModeOptions"
                  :searchable="false"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-mode-select"
                />
              </UFormField>

              <div v-if="smtpForm.smtp_mode === 'custom'" class="space-y-4">
                <UFormField :label="t('subsiteAdmin.security.smtp.providerLabel')">
                  <Select
                    v-model="smtpForm.smtp_provider"
                    :options="smtpProviderOptions"
                    :searchable="false"
                    :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                    data-testid="security-smtp-provider-select"
                  />
                </UFormField>

                <!-- Step-by-Step Cloudflare Email Service Setup Tutorial -->
                <CloudflareEmailGuide
                  v-if="smtpForm.smtp_provider === 'cloudflare'"
                  :default-open="true"
                />

                <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <template v-if="smtpForm.smtp_provider === 'cloudflare'">
                    <UFormField
                      :label="t('subsiteAdmin.security.smtp.cloudflareAccountIdLabel')"
                      :help="t('subsiteAdmin.security.smtp.cloudflareAccountIdHint')"
                      required
                    >
                      <UInput
                        v-model.trim="smtpForm.smtp_cloudflare_account_id"
                        autocomplete="off"
                        autocapitalize="off"
                        spellcheck="false"
                        class="w-full font-mono"
                        :placeholder="t('subsiteAdmin.security.smtp.cloudflareAccountIdPlaceholder')"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        data-testid="security-smtp-cf-account-id"
                      />
                    </UFormField>
                    <UFormField>
                      <template #label>
                        <div class="flex items-center gap-2">
                          <span>{{ t('subsiteAdmin.security.smtp.cloudflareApiTokenLabel') }}</span>
                          <UBadge
                            :color="securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare' ? 'success' : 'neutral'"
                            variant="subtle"
                            size="xs"
                            data-testid="security-smtp-password-badge"
                          >
                            {{
                              securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare'
                                ? t('subsiteAdmin.security.configuredBadge')
                                : t('subsiteAdmin.security.notConfiguredBadge')
                            }}
                          </UBadge>
                        </div>
                      </template>
                      <UInput
                        v-model="smtpForm.cloudflare_api_token"
                        type="password"
                        autocomplete="new-password"
                        autocapitalize="off"
                        spellcheck="false"
                        class="w-full"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        :placeholder="
                          securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare'
                            ? t('subsiteAdmin.security.secretPlaceholder')
                            : t('subsiteAdmin.security.smtp.cloudflareApiTokenPlaceholder')
                        "
                        data-testid="security-smtp-password"
                      />
                    </UFormField>
                  </template>

                  <template v-else>
                    <UFormField :label="t('subsiteAdmin.security.smtp.hostLabel')" required>
                      <UInput
                        v-model.trim="smtpForm.smtp_host"
                        class="w-full"
                        :placeholder="t('subsiteAdmin.security.smtp.hostPlaceholder')"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        data-testid="security-smtp-host"
                      />
                    </UFormField>
                    <UFormField :label="t('subsiteAdmin.security.smtp.portLabel')" required>
                      <UInput
                        v-model.number="smtpForm.smtp_port"
                        type="number"
                        min="1"
                        max="65535"
                        class="w-full"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        data-testid="security-smtp-port"
                      />
                    </UFormField>
                    <UFormField :label="t('subsiteAdmin.security.smtp.usernameLabel')">
                      <UInput
                        v-model.trim="smtpForm.smtp_username"
                        class="w-full"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        data-testid="security-smtp-username"
                      />
                    </UFormField>
                    <UFormField>
                      <template #label>
                        <div class="flex items-center gap-2">
                          <span>{{ t('subsiteAdmin.security.smtp.passwordLabel') }}</span>
                          <UBadge
                            :color="securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp' ? 'success' : 'neutral'"
                            variant="subtle"
                            size="xs"
                            data-testid="security-smtp-password-badge"
                          >
                            {{
                              securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp'
                                ? t('subsiteAdmin.security.configuredBadge')
                                : t('subsiteAdmin.security.notConfiguredBadge')
                            }}
                          </UBadge>
                        </div>
                      </template>
                      <UInput
                        v-model="smtpForm.smtp_password"
                        type="password"
                        autocomplete="new-password"
                        class="w-full"
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        :placeholder="
                          securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp'
                            ? t('subsiteAdmin.security.secretPlaceholder')
                            : t('subsiteAdmin.security.secretEmptyPlaceholder')
                        "
                        data-testid="security-smtp-password"
                      />
                    </UFormField>
                  </template>

                  <UFormField
                    :label="t('subsiteAdmin.security.smtp.fromEmailLabel')"
                    :help="smtpForm.smtp_provider === 'cloudflare' ? t('subsiteAdmin.security.smtp.cloudflareFromEmailHint') : undefined"
                    required
                  >
                    <UInput
                      v-model.trim="smtpForm.smtp_from_email"
                      type="email"
                      class="w-full"
                      :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                      data-testid="security-smtp-from-email"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.smtp.fromNameLabel')">
                    <UInput
                      v-model.trim="smtpForm.smtp_from_name"
                      class="w-full"
                      maxlength="120"
                      :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                      data-testid="security-smtp-from-name"
                    />
                  </UFormField>
                </div>

                <div
                  v-if="smtpForm.smtp_provider !== 'cloudflare'"
                  class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-3.5 py-2.5"
                >
                  <span class="text-sm font-medium text-highlighted">{{ t('subsiteAdmin.security.smtp.useTlsLabel') }}</span>
                  <USwitch
                    v-model="smtpForm.smtp_use_tls"
                    :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                    data-testid="security-smtp-use-tls"
                  />
                </div>

                <div class="space-y-3 rounded-xl border border-default bg-muted/20 p-3.5">
                  <p class="text-xs font-semibold uppercase tracking-wide text-muted">
                    {{ t('subsiteAdmin.security.smtp.testSectionTitle') }}
                  </p>
                  <div class="flex flex-col gap-2 sm:flex-row sm:items-end">
                    <UFormField :label="t('subsiteAdmin.security.smtp.testEmailLabel')" class="min-w-0 flex-1">
                      <UInput
                        v-model.trim="smtpForm.test_email"
                        type="email"
                        class="w-full"
                        :placeholder="
                          smtpForm.smtp_provider === 'cloudflare'
                            ? t('subsiteAdmin.security.smtp.cloudflareTestEmailPlaceholder')
                            : t('subsiteAdmin.security.smtp.testEmailPlaceholder')
                        "
                        :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                        data-testid="security-smtp-test-email"
                      />
                    </UFormField>
                    <UButton
                      type="button"
                      color="neutral"
                      variant="outline"
                      icon="i-lucide-send"
                      class="w-full shrink-0 justify-center sm:w-auto"
                      :loading="testingSecuritySMTP"
                      :disabled="testingSecuritySMTP || Boolean(securityConfig.admin_disabled_smtp) || !canTestSecuritySMTP"
                      :label="t('subsiteAdmin.security.smtp.testSend')"
                      data-testid="security-smtp-test-btn"
                      @click="handleTestSecuritySMTP"
                    />
                  </div>
                </div>
              </div>

              <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
                <p class="text-xs text-muted">
                  {{
                    smtpForm.smtp_provider === 'cloudflare'
                      ? t('subsiteAdmin.security.smtp.cloudflareOriginWipeNote')
                      : t('subsiteAdmin.security.smtp.originWipeNote')
                  }}
                </p>
                <UButton
                  type="submit"
                  color="primary"
                  class="w-full shrink-0 justify-center sm:w-auto"
                  :loading="savingSecuritySMTP"
                  :disabled="savingSecuritySMTP || Boolean(securityConfig.admin_disabled_smtp)"
                  :label="t('subsiteAdmin.security.smtp.save')"
                  data-testid="security-smtp-save-btn"
                />
              </div>
            </form>
          </template>
        </section>
      </template>
    </div>

    <!-- ==================== DIALOGS ==================== -->

    <!-- Transfer Commission to Balance Dialog -->
    <BaseDialog
      :show="transferCommissionOpen"
      width="narrow"
      :title="t('subsiteAdmin.overview.transferDialogTitle')"
      @close="transferCommissionOpen = false"
    >
      <form id="transfer-commission-form" class="space-y-4" @submit.prevent="handleTransferCommission">
        <p class="text-sm text-muted">{{ t('subsiteAdmin.overview.transferDialogHint') }}</p>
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

    <!-- Announcement Create / Edit Dialog -->
    <BaseDialog
      :show="announcementDialogOpen"
      width="normal"
      :title="editingAnnouncement ? t('subsiteAdmin.brand.editAnnouncement') : t('subsiteAdmin.brand.newAnnouncement')"
      @close="announcementDialogOpen = false"
    >
      <form id="subsite-announcement-form" class="space-y-4" @submit.prevent="handleSaveAnnouncement">
        <UFormField :label="t('subsiteAdmin.brand.announcementTitleLabel')" required>
          <UInput v-model.trim="announcementForm.title" class="w-full" maxlength="120" required />
        </UFormField>
        <UFormField :label="t('subsiteAdmin.brand.announcementContentLabel')" required>
          <UTextarea v-model.trim="announcementForm.content" :rows="4" class="w-full" maxlength="2000" required />
        </UFormField>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.brand.announcementStatusLabel')">
            <Select v-model="announcementForm.status" :options="announcementStatusOptions" :searchable="false" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.brand.announcementNotifyLabel')">
            <Select v-model="announcementForm.notify_mode" :options="announcementNotifyOptions" :searchable="false" />
          </UFormField>
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="announcementDialogOpen = false" />
          <UButton
            type="submit"
            form="subsite-announcement-form"
            color="primary"
            :loading="savingAnnouncement"
            :disabled="!announcementForm.title.trim() || !announcementForm.content.trim()"
            :label="t('common.save')"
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
      <form v-if="editingGroup" id="subsite-group-form" class="space-y-4" @submit.prevent="handleSaveGroup">
        <UAlert
          v-if="groupForm.enabled && (!isGroupConfigured(editingGroup) || Number(groupForm.rate_multiplier) <= editingGroup.floor_rate_multiplier + 1e-9)"
          color="warning"
          variant="subtle"
          icon="i-lucide-alert-triangle"
          :description="t('subsiteAdmin.pricing.unconfiguredModalHint')"
          data-testid="edit-group-unconfigured-hint"
        />
        <UFormField
          :label="t('subsiteAdmin.pricing.enabledLabel')"
          class="flex items-center justify-between gap-3 rounded-lg border border-default bg-muted/30 px-3.5 py-2.5"
        >
          <USwitch v-model="groupForm.enabled" />
        </UFormField>
        <UFormField
          :label="t('subsiteAdmin.pricing.displayNameLabel')"
          :description="t('subsiteAdmin.pricing.displayNameHint')"
          required
        >
          <div class="flex items-center gap-2">
            <UInput
              v-model.trim="groupForm.display_name"
              class="min-w-0 flex-1"
              maxlength="80"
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
        </UFormField>
        <UFormField :label="t('subsiteAdmin.pricing.descriptionLabel')">
          <UTextarea v-model.trim="groupForm.description" :rows="2" class="w-full" maxlength="300" />
        </UFormField>
        <UFormField
          :label="t('subsiteAdmin.pricing.rateLabel')"
          :description="t('subsiteAdmin.pricing.rateRangeHint', {
            floor: editingGroup.floor_rate_multiplier
          })"
          required
        >
          <UInput
            v-model.number="groupForm.rate_multiplier"
            type="number"
            :min="editingGroup.floor_rate_multiplier"
            step="any"
            class="w-full"
            data-testid="edit-group-rate-input"
          />
          <p v-if="groupRateError" class="mt-1.5 text-xs text-error" data-testid="edit-group-rate-error">
            {{ groupRateError }}
          </p>
          <p v-else-if="groupForm.rate_multiplier < editingGroup.floor_rate_multiplier - 1e-9" class="mt-1.5 text-xs text-warning">
            {{ t('subsiteAdmin.pricing.belowFloorWarning', { delta: (editingGroup.floor_rate_multiplier - groupForm.rate_multiplier).toFixed(4) }) }}
          </p>
          <p v-else class="amount amount-positive mt-1.5 text-xs">
            {{
              t('subsiteAdmin.pricing.spreadPreview', {
                delta: (groupForm.rate_multiplier - editingGroup.floor_rate_multiplier).toFixed(4),
                pct: editingGroup.floor_rate_multiplier > 0
                  ? (((groupForm.rate_multiplier - editingGroup.floor_rate_multiplier) / editingGroup.floor_rate_multiplier) * 100).toFixed(1)
                  : '0.0'
              })
            }}
          </p>
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="editingGroup = null" />
          <UButton
            type="submit"
            form="subsite-group-form"
            color="primary"
            :loading="savingGroup"
            :disabled="savingGroup || batchSavingGroups || Boolean(groupRateError) || !groupForm.display_name.trim()"
            :label="t('common.save')"
            data-testid="edit-group-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Manage Downstream User Dialog (Status, Groups, Per-User Discounts, 2FA Password Reset & API Keys) -->
    <BaseDialog
      :show="Boolean(managingUser)"
      width="wide"
      :title="managingUser ? t('subsiteAdmin.users.manageTitle', { email: managingUser.email }) : ''"
      @close="closeManageUserModal"
    >
      <div v-if="managingUser" class="space-y-6">
        <!-- Section 1: Status & Allowed Groups -->
        <div class="space-y-3 rounded-lg border border-default p-4">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.accountStatusSection') }}</h3>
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
            <div class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-default bg-muted/30 px-3 py-2">
              <div class="min-w-0 space-y-0.5">
                <p class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.users.restrictAllowedGroups') }}</p>
                <p class="text-xs text-muted">{{ t('subsiteAdmin.users.restrictAllowedGroupsHint') }}</p>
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

        <!-- Section 2: Per-User Exclusive Group Rates -->
        <div class="space-y-3 rounded-lg border border-default p-4">
          <div>
            <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.exclusiveRatesSection') }}</h3>
            <p class="mt-0.5 text-xs text-muted">{{ t('subsiteAdmin.users.exclusiveRatesHint') }}</p>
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
              v-model.number="newUserRateValue"
              type="number"
              :min="selectedUserRateGroup?.is_self_operated ? 0.0001 : selectedUserRateGroup?.floor_rate_multiplier"
              :max="selectedUserRateGroup?.is_self_operated ? 999999 : undefined"
              step="any"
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
              :disabled="!newUserRateGroupId"
              :label="t('subsiteAdmin.users.setExclusiveRate')"
              data-testid="user-exclusive-rate-submit"
              @click="handleSetUserGroupRate"
            />
          </div>
          <p v-if="selectedUserRateGroup" class="text-xs tabular-nums text-muted" data-testid="user-exclusive-rate-hint">
            {{
              selectedUserRateGroup.is_self_operated
                ? t('subsiteAdmin.users.exclusiveRateSelfOperatedHint')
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
        <div class="space-y-3 rounded-lg border border-default p-4">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.inviteRebateSection') }}</h3>
              <p class="mt-0.5 text-xs text-muted">{{ t('subsiteAdmin.users.inviteRebateHint') }}</p>
            </div>
            <UBadge v-if="managingUserHasAffiliateOverride" color="primary" variant="subtle" size="xs" class="tabular-nums">
              {{ managingUserAffiliateRateInput }}%
            </UBadge>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UInput
              v-model="managingUserAffiliateRateInput"
              type="number"
              min="0"
              max="100"
              step="0.01"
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
        <div class="space-y-4 rounded-lg border border-warning/40 bg-warning/5 p-4">
          <div class="flex items-start gap-2.5">
            <UIcon name="i-lucide-shield-alert" class="mt-0.5 size-5 shrink-0 text-warning" />
            <div>
              <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.users.highRiskSection') }}</h3>
              <p class="mt-0.5 text-xs text-muted">{{ t('subsiteAdmin.users.highRiskHint') }}</p>
            </div>
          </div>

          <!-- Offline Refund Clawback (Channel A Bonus / Channel B Owner-Funded Balance) -->
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-default bg-default p-3.5">
            <div class="min-w-0 flex-1">
              <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.clawbackTitle') }}</h4>
              <p class="mt-0.5 text-xs text-muted">{{ t('subsiteAdmin.users.manageClawbackHint') }}</p>
            </div>
            <UButton
              color="error"
              variant="soft"
              size="sm"
              icon="i-lucide-rotate-ccw"
              class="shrink-0"
              :disabled="isSubsiteReadOnly"
              :label="t('subsiteAdmin.users.clawbackButton')"
              data-testid="manage-user-clawback-btn"
              @click="openClawbackModal(managingUser)"
            />
          </div>

          <!-- Trigger Password Reset -->
          <div class="space-y-3 rounded-lg border border-default bg-default p-3.5">
            <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">{{ t('subsiteAdmin.users.resetPasswordTitle') }}</h4>
            <p class="text-xs text-muted" data-testid="reset-password-link-only-hint">
              {{ t('subsiteAdmin.users.resetLinkOnlyHint') }}
            </p>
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
              icon="i-lucide-key-round"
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
                <UButton size="xs" color="primary" variant="soft" icon="i-lucide-copy" :label="t('common.copy')" @click="copyValue(resetPasswordReceipt.reset_url)" />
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
                  icon="i-lucide-ban"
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
                  <div class="min-w-0 whitespace-normal break-words">
                    <div class="flex items-center gap-1 font-medium text-highlighted wrap-anywhere">
                      <span>{{ row.name }}</span>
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
                    <div class="flex items-center gap-1">
                      <code class="font-mono text-xs text-muted wrap-anywhere">{{ row.key_masked || row.key_prefix }}</code>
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
                  <UBadge :color="apiKeyStatusColor(row.status)" variant="subtle" size="xs">
                    {{ apiKeyStatusLabel(row.status) }}
                  </UBadge>
                </template>

                <template #cell-actions="{ row }">
                  <div class="flex items-center justify-end gap-0.5">
                    <AdminRowAction
                      v-if="row.status === 'active'"
                      :label="t('subsiteAdmin.users.disableKeyButton')"
                      icon="ban"
                      tone="danger"
                      :data-testid="`disable-user-key-${row.id}`"
                      @click="pendingDisableKey = row"
                    />
                  </div>
                </template>

                <template #empty>
                  <EmptyState icon="i-lucide-key-round" :title="t('subsiteAdmin.users.apiKeysEmpty')" />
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

    <!-- Ticket Detail & Reply Dialog -->
    <BaseDialog
      :show="ticketDetailOpen"
      width="wide"
      :close-on-escape="!ticketLightbox"
      :title="activeTicket ? t('subsiteAdmin.tickets.detailTitle', { id: activeTicket.id, subject: activeTicket.subject }) : t('subsiteAdmin.tickets.viewButton')"
      @close="closeTicketDetail"
    >
      <div v-if="ticketDetailLoading" class="flex justify-center py-10">
        <LoadingSpinner />
      </div>
      <div v-else-if="activeTicket" class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-default bg-muted/30 p-3">
          <div class="text-sm text-default">{{ activeTicket.user_email || `#${activeTicket.user_id}` }}</div>
          <div class="flex items-center gap-2">
            <span class="text-xs text-muted">{{ t('subsiteAdmin.tickets.statusLabel') }}</span>
            <div class="w-36">
              <Select
                :model-value="activeTicket.status"
                :options="ticketMutableStatusOptions"
                :searchable="false"
                :disabled="updatingTicketStatus"
                size="sm"
                data-testid="ticket-status-select"
                @update:model-value="handleUpdateTicketStatus"
              />
            </div>
          </div>
        </div>

        <div class="max-h-72 space-y-3 overflow-y-auto pr-1">
          <EmptyState
            v-if="!activeTicket.messages?.length"
            icon="i-lucide-messages-square"
            :title="t('subsiteAdmin.tickets.noMessages')"
          />
          <div
            v-for="msg in activeTicket.messages"
            :key="msg.id"
            class="rounded-lg border border-default p-3.5"
            :class="msg.sender_role === 'user' ? 'bg-muted/30' : 'border-primary/25 bg-primary/5'"
          >
            <div class="flex items-center justify-between gap-2 text-xs text-muted">
              <span class="font-semibold text-highlighted">{{ msg.sender_name || ticketSenderRoleLabel(msg.sender_role) }}</span>
              <div class="flex items-center gap-1.5">
                <button
                  v-if="msg.content"
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.message')"
                  :data-testid="`copy-ticket-message-${msg.id}`"
                  @click.stop="copyValue(msg.content)"
                >
                  <Icon name="copy" size="xs" />
                </button>
                <span class="tabular-nums">{{ formatSubsiteDateTime(msg.created_at) }}</span>
              </div>
            </div>
            <p
              v-if="msg.content && !(msg.attachments?.length && msg.image_only)"
              class="mt-1.5 whitespace-pre-wrap text-sm text-default wrap-anywhere"
            >
              {{ msg.content }}
            </p>
            <div
              v-if="msg.attachments?.length"
              class="mt-2 flex flex-wrap gap-2"
              data-testid="subsite-ticket-message-attachments"
            >
              <TicketMessageImage
                v-for="att in msg.attachments"
                :key="att.id"
                :ticket-id="activeTicket.id"
                :attachment="att"
                :fetch-blob="subsiteAdminAPI.fetchTicketAttachmentBlob"
                @preview="openTicketLightbox"
              />
            </div>
          </div>
        </div>

        <UAlert
          v-if="activeTicket.status === 'closed'"
          color="neutral"
          variant="subtle"
          icon="i-lucide-lock"
          :title="t('subsiteAdmin.tickets.closedReplyHint')"
          data-testid="ticket-closed-reply-hint"
        />

        <form
          class="space-y-3 rounded-lg transition-colors"
          :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': replyDragging }"
          data-testid="ticket-reply-form"
          @submit.prevent="handleReplyTicket"
          @dragenter="onReplyDragEnter"
          @dragover="onReplyDragOver"
          @dragleave="onReplyDragLeave"
          @drop="onReplyDrop"
        >
          <div v-if="replyDragging" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
          <UTextarea
            v-model.trim="ticketReplyText"
            :rows="3"
            class="w-full"
            maxlength="4000"
            :disabled="activeTicket.status === 'closed' || sendingTicketReply"
            :placeholder="t('subsiteAdmin.tickets.replyPlaceholder')"
            data-testid="ticket-reply-input"
            @paste="onReplyPaste"
          />
          <TicketImagePicker
            :items="replyTicketImages"
            :disabled="activeTicket.status === 'closed' || sendingTicketReply"
            data-testid="ticket-reply-image-picker"
            @select="files => uploadSubsiteTicketImages(replyTicketImages, replyUploadControllers, files)"
            @remove="id => removeSubsiteTicketImage(replyTicketImages, replyUploadControllers, id)"
          />
          <div class="flex justify-end">
            <UButton
              type="submit"
              color="primary"
              :loading="sendingTicketReply"
              :disabled="!canSubmitTicketReply"
              :label="t('subsiteAdmin.tickets.sendReply')"
              data-testid="ticket-reply-submit"
            />
          </div>
        </form>
      </div>
    </BaseDialog>

    <Teleport to="body">
      <div
        v-if="ticketLightbox"
        class="ticket-lightbox"
        :style="{ zIndex: ticketLightboxZIndex }"
        role="dialog"
        aria-modal="true"
        :aria-label="ticketLightbox.attachment.file_name || t('tickets.imagePreview')"
        data-testid="subsite-ticket-lightbox"
        @click.self="closeTicketLightbox"
      >
        <div class="ticket-lightbox-inner">
          <div class="ticket-lightbox-bar">
            <span class="ticket-lightbox-caption">
              {{ ticketLightbox.attachment.file_name }}
              <small v-if="ticketLightbox.attachment.width && ticketLightbox.attachment.height">
                {{ ticketLightbox.attachment.width }}×{{ ticketLightbox.attachment.height }}
              </small>
            </span>
            <div class="ticket-lightbox-actions">
              <a
                ref="ticketLightboxDownloadRef"
                class="ticket-lightbox-btn"
                :href="ticketLightbox.url"
                :download="ticketLightbox.attachment.file_name || 'image'"
                :title="t('tickets.imageDownload')"
                :aria-label="t('tickets.imageDownload')"
                data-testid="subsite-ticket-lightbox-download"
              >
                <Icon name="download" size="sm" />
              </a>
              <button
                ref="ticketLightboxCloseRef"
                type="button"
                class="ticket-lightbox-btn"
                :title="t('tickets.imageClosePreview')"
                :aria-label="t('tickets.imageClosePreview')"
                data-testid="subsite-ticket-lightbox-close"
                @click="closeTicketLightbox"
              >
                <Icon name="x" size="sm" />
              </button>
            </div>
          </div>
          <img
            :src="ticketLightbox.url"
            :alt="ticketLightbox.attachment.file_name || t('tickets.imagePreview')"
          />
        </div>
      </div>
    </Teleport>

    <!-- Create Support Ticket Dialog -->
    <BaseDialog
      :show="createTicketOpen"
      width="normal"
      :title="t('subsiteAdmin.tickets.createTitle')"
      @close="closeCreateTicketDialog"
    >
      <form
        id="create-subsite-ticket-form"
        class="space-y-4 rounded-lg transition-colors"
        :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': createTicketDragging }"
        @submit.prevent="handleCreateTicket"
        @dragenter="onCreateTicketDragEnter"
        @dragover="onCreateTicketDragOver"
        @dragleave="onCreateTicketDragLeave"
        @drop="onCreateTicketDrop"
      >
        <div v-if="createTicketDragging" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
        <UFormField :label="t('subsiteAdmin.tickets.subjectLabel')" required>
          <UInput
            v-model.trim="createTicketForm.subject"
            class="w-full"
            maxlength="160"
            required
            :placeholder="t('subsiteAdmin.tickets.subjectPlaceholder')"
            data-testid="create-ticket-subject-input"
          />
        </UFormField>
        <UFormField :label="t('subsiteAdmin.tickets.contentLabel')" :required="createTicketImages.length === 0">
          <UTextarea
            v-model.trim="createTicketForm.content"
            :rows="4"
            class="w-full"
            maxlength="4000"
            :required="createTicketImages.length === 0"
            :placeholder="t('subsiteAdmin.tickets.contentPlaceholder')"
            data-testid="create-ticket-content-input"
            @paste="onCreateTicketPaste"
          />
        </UFormField>
        <UFormField :label="t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT })">
          <TicketImagePicker
            :items="createTicketImages"
            :disabled="creatingTicket"
            data-testid="create-ticket-image-picker"
            @select="files => uploadSubsiteTicketImages(createTicketImages, createUploadControllers, files)"
            @remove="id => removeSubsiteTicketImage(createTicketImages, createUploadControllers, id)"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeCreateTicketDialog" />
          <UButton
            type="submit"
            form="create-subsite-ticket-form"
            color="primary"
            :loading="creatingTicket"
            :disabled="!canSubmitCreateTicket"
            :label="t('common.submit')"
            data-testid="create-ticket-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Create Subsite Redeem Codes Dialog -->
    <BaseDialog
      :show="createRedeemOpen"
      width="normal"
      :title="t('subsiteAdmin.finance.createRedeemTitle')"
      @close="createRedeemOpen = false"
    >
      <form id="create-redeem-form" class="space-y-4" @submit.prevent="handleCreateRedeemCodes">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.finance.redeemValueLabel')" required>
            <UInput v-model.number="redeemForm.value" type="number" min="0.01" step="any" class="w-full" data-testid="redeem-value-input" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.redeemCountLabel')" required>
            <UInput v-model.number="redeemForm.count" type="number" min="1" max="100" step="1" class="w-full" data-testid="redeem-count-input" />
          </UFormField>
        </div>
        <UFormField :label="t('subsiteAdmin.finance.fundingSourceLabel')">
          <Select v-model="redeemForm.funding_source" :options="fundingSourceOptions" :searchable="false" />
        </UFormField>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.finance.redeemExpiresLabel')">
            <UInput v-model.number="redeemForm.expires_in_days" type="number" min="1" max="365" class="w-full" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.redeemNotesLabel')">
            <UInput v-model.trim="redeemForm.notes" class="w-full" maxlength="160" />
          </UFormField>
        </div>
        <UAlert
          color="primary"
          variant="subtle"
          icon="i-lucide-calculator"
          :title="t('subsiteAdmin.finance.totalDeductionPreview', {
            total: formatSubsiteUsd((redeemForm.value || 0) * (redeemForm.count || 0)),
            value: formatSubsiteUsd(redeemForm.value || 0),
            count: redeemForm.count || 0
          })"
        />
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="createRedeemOpen = false" />
          <UButton
            type="submit"
            form="create-redeem-form"
            color="primary"
            :loading="creatingRedeem"
            :disabled="!(redeemForm.value > 0 && redeemForm.count >= 1)"
            :label="t('common.confirm')"
            data-testid="create-redeem-submit"
          />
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
      :show="Boolean(pendingDeleteAnnouncement)"
      :title="t('common.delete')"
      :message="pendingDeleteAnnouncement ? t('subsiteAdmin.brand.announcementDeleteConfirm', { title: pendingDeleteAnnouncement.title }) : ''"
      :danger="true"
      @confirm="confirmDeleteAnnouncement"
      @cancel="pendingDeleteAnnouncement = null"
    />

    <ConfirmDialog
      :show="confirmDisableUserOpen"
      :title="t('subsiteAdmin.users.disableUser')"
      :message="managingUser ? t('subsiteAdmin.users.disableUserConfirm', { email: managingUser.email }) : ''"
      :danger="true"
      @confirm="confirmToggleUserStatus('disabled')"
      @cancel="confirmDisableUserOpen = false"
    />

    <ConfirmDialog
      :show="Boolean(pendingDisableKey)"
      :title="t('subsiteAdmin.users.disableKeyButton')"
      :message="pendingDisableKey ? t('subsiteAdmin.users.disableKeyConfirm', { masked: pendingDisableKey.key_masked || pendingDisableKey.key_prefix }) : ''"
      :danger="true"
      @confirm="confirmDisableUserApiKey"
      @cancel="pendingDisableKey = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingRevokeRedeem)"
      :title="t('subsiteAdmin.finance.revokeCode')"
      :message="pendingRevokeRedeem ? t('subsiteAdmin.finance.revokeCodeConfirm', { code: pendingRevokeRedeem.code, value: formatSubsiteUsd(pendingRevokeRedeem.value) }) : ''"
      :danger="true"
      @confirm="confirmRevokeRedeemCode"
      @cancel="pendingRevokeRedeem = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingBulkGroupsPayload)"
      :title="t('subsiteAdmin.pricing.quickSetup.confirmTitle')"
      :message="pendingBulkGroupsMessage"
      @confirm="confirmQuickApplyGroups"
      @cancel="pendingBulkGroupsPayload = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingBalanceTransfer)"
      :title="t('subsiteAdmin.finance.transferConfirmTitle')"
      :message="pendingBalanceTransferMessage"
      @confirm="confirmBalanceTransfer"
      @cancel="pendingBalanceTransfer = null"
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
      @close="usersBatchGroupsDialogOpen = false"
    >
      <form id="subsite-users-batch-groups-form" class="space-y-4" @submit.prevent="confirmUsersBatchAllowedGroups">
        <p class="text-xs text-muted">
          {{ t('subsiteAdmin.batch.setAllowedGroupsHint', { count: userSelection.selectedCount.value }) }}
        </p>
        <UFormField :label="t('subsiteAdmin.users.allowedGroupsLabel')">
          <Select
            v-model="usersBatchAllowedGroups"
            multiple
            :options="assignableGroupSelectOptions"
            :placeholder="t('subsiteAdmin.batch.setAllowedGroupsPlaceholder')"
            data-testid="users-batch-allowed-groups-select"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="usersBatchGroupsDialogOpen = false" />
          <UButton
            type="submit"
            form="subsite-users-batch-groups-form"
            color="primary"
            :loading="batchRunningUsers"
            :label="t('common.confirm')"
            data-testid="users-batch-groups-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="Boolean(pendingAnnouncementBatchAction)"
      :title="announcementBatchConfirmTitle"
      :message="announcementBatchConfirmMessage"
      :danger="pendingAnnouncementBatchAction === 'delete'"
      @confirm="confirmAnnouncementBatch"
      @cancel="pendingAnnouncementBatchAction = null"
    />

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

    <ConfirmDialog
      :show="Boolean(pendingTicketsBatchAction)"
      :title="pendingTicketsBatchAction === 'resolve' ? t('subsiteAdmin.batch.confirmResolveTitle') : t('subsiteAdmin.batch.confirmCloseTitle')"
      :message="pendingTicketsBatchAction === 'resolve'
        ? t('subsiteAdmin.batch.confirmResolveMessage', { count: ticketSelection.selectedCount.value })
        : t('subsiteAdmin.batch.confirmCloseMessage', { count: ticketSelection.selectedCount.value })"
      :danger="pendingTicketsBatchAction === 'close'"
      @confirm="confirmTicketsBatch"
      @cancel="pendingTicketsBatchAction = null"
    />

    <ConfirmDialog
      :show="batchRevokeRedeemConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmRevokeTitle')"
      :message="t('subsiteAdmin.batch.confirmRevokeMessage', { count: redeemCodeSelection.selectedCount.value })"
      :danger="true"
      @confirm="confirmBatchRevokeRedeemCodes"
      @cancel="batchRevokeRedeemConfirmOpen = false"
    />

    <SubsiteClawbackDialog
      :show="clawbackModalOpen"
      :user="clawbackTargetUser"
      :read-only="isSubsiteReadOnly"
      @close="closeClawbackModal"
      @completed="handleClawbackCompleted"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMediaQuery } from '@vueuse/core'
import AppLayout from '@/components/layout/AppLayout.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import { NAVBAR_ACTIONS_QUERY } from '@/components/layout/dashboardFrame'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteAffiliatePanel from '@/components/user/subsite/SubsiteAffiliatePanel.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import SubsiteBonusCodesPanel from '@/components/user/subsite/SubsiteBonusCodesPanel.vue'
import SubsiteClawbackDialog, { type SubsiteClawbackCompletedEvent } from '@/components/user/subsite/SubsiteClawbackDialog.vue'
import SubsiteDomainGuidePanel from '@/components/user/subsite/SubsiteDomainGuidePanel.vue'
import SubsiteDomainTroubleshootCard from '@/components/user/subsite/SubsiteDomainTroubleshootCard.vue'
import SubsiteOrdersPanel from '@/components/user/subsite/SubsiteOrdersPanel.vue'
import SubsiteSelfOperatedPanel from '@/components/user/subsite/SubsiteSelfOperatedPanel.vue'
import SubsiteUsagePanel from '@/components/user/subsite/SubsiteUsagePanel.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Skeleton from '@/components/common/Skeleton.vue'
import Icon from '@/components/icons/Icon.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import TicketMessageImage from '@/components/tickets/TicketMessageImage.vue'
import {
  TICKET_IMAGE_MAX_COUNT,
  clearPendingImages,
  createObjectURLSafe,
  extractClipboardImages,
  hasDraggedFiles,
  hasErroredImages,
  hasUploadingImages,
  isTicketAbortError,
  readyAttachmentIDs,
  revokeObjectURLSafe,
  validateTicketImageFile,
  type PendingTicketImage,
} from '@/components/tickets/ticketImages'
import type { TicketAttachment } from '@/api/tickets'
import type { Column } from '@/components/common/types'
import '@/styles/tickets.css'
import { useAppStore, useAuthStore } from '@/stores'
import { useClipboard } from '@/composables/useClipboard'
import { useDialogStack } from '@/composables/useDialogStack'
import { useTableSelection } from '@/composables/useTableSelection'
import { extractApiErrorCode } from '@/utils/apiError'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { marked } from 'marked'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'
import CloudflareEmailGuide from '@/components/common/CloudflareEmailGuide.vue'
import {
  subsiteAdminAPI,
  type BatchSubsiteGroupItem,
  type CreateSubsiteBalanceTransferRequest,
  type ResetSubsiteUserPasswordResponse,
  type SubsiteAnnouncement,
  type SubsiteAssignableGroup,
  type SubsiteAuditLogItem,
  type SubsiteBrandConfig,
  type SubsiteCaptchaProvider,
  type SubsiteCommissionLedgerItem,
  type SubsiteDomain,
  type SubsiteDomainCNAMECheckResult,
  type SubsiteDownstreamUser,
  type SubsiteDownstreamUserApiKey,
  type SubsiteGroupConfig,
  type SubsiteOAuthMode,
  type SubsiteOAuthProviderKey,
  type SubsiteOverview,
  type SubsiteRedeemCode,
  type SubsiteSMTPMode,
  type SubsiteSMTPProvider,
  type SubsiteSecurityConfigDTO,
  type SubsiteTicketDetail,
  type SubsiteTicketSummary,
  type UpdateSubsiteOAuthProviderItem,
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
  formatSubsiteUsd,
  isForbiddenSvgUrl,
  isSubsiteApexDomain,
  localizeSubsiteDomainError,
  normalizeAndValidateSubsiteDomain,
  sanitizeSubsiteContactUrl,
  sanitizeSubsiteLogoUrl,
  subsiteCertStatusColor,
  subsiteCommissionStatusColor,
  subsiteDomainStatusColor,
  subsiteLedgerAmountTone,
  subsiteStatusColor,
  suggestSubsiteSubdomain,
  summarizeAuditDetail,
  toGroupPlatform,
  type SubsiteDnsHostMode,
  type SubsiteDnsProvider,
  type UiBadgeColor,
} from '@/utils/subsiteFormat'

type MainTab = 'overview' | 'domains' | 'brand' | 'pricing' | 'selfOperated' | 'affiliate' | 'users' | 'usage' | 'tickets' | 'finance' | 'security'
type FinanceSubtab = 'codesAndTransfer' | 'bonusCodes' | 'ledger' | 'orders' | 'audit'
type PeriodKey = 'today' | 'd7' | 'd30'

const { t, te } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()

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

function ticketSenderRoleLabel(role: string | null | undefined): string {
  const raw = (role || '').trim()
  if (!raw) return '—'
  return translateOptional(`subsiteAdmin.tickets.senderRoles.${raw.toLowerCase()}`, raw)
}

// ==================== Top-level State ====================
const activeTab = ref<MainTab>('overview')
const financeSubtab = ref<FinanceSubtab>('codesAndTransfer')
const isDesktopViewport = useMediaQuery('(min-width: 768px)')
const isWideNavbar = useMediaQuery(NAVBAR_ACTIONS_QUERY)
const tabsScrollRef = ref<HTMLElement | null>(null)
const mobileNavOpen = ref(false)
const initialLoading = ref(true)
const refreshingCurrentTab = ref(false)
const notOwnerError = ref(false)
const loadError = ref('')
const overview = ref<SubsiteOverview | null>(null)
const isSubsiteReadOnly = computed(() => {
  const st = overview.value?.subsite?.status
  return st === 'suspended' || st === 'closed'
})
const selfOperatedPanelRef = ref<InstanceType<typeof SubsiteSelfOperatedPanel> | null>(null)
const affiliatePanelRef = ref<InstanceType<typeof SubsiteAffiliatePanel> | null>(null)
const bonusCodesPanelRef = ref<InstanceType<typeof SubsiteBonusCodesPanel> | null>(null)
const ordersPanelRef = ref<InstanceType<typeof SubsiteOrdersPanel> | null>(null)
const usagePanelRef = ref<InstanceType<typeof SubsiteUsagePanel> | null>(null)
const usageTabMounted = ref(false)
const selectedPeriod = ref<PeriodKey>('d7')

function selectMobileSection(tab: MainTab) {
  activeTab.value = tab
  mobileNavOpen.value = false
}

const tabItems = computed(() => [
  { label: t('subsiteAdmin.tabs.overview'), value: 'overview', icon: 'i-lucide-layout-dashboard' },
  { label: t('subsiteAdmin.tabs.domains'), value: 'domains', icon: 'i-lucide-globe' },
  { label: t('subsiteAdmin.tabs.brand'), value: 'brand', icon: 'i-lucide-palette' },
  { label: t('subsiteAdmin.tabs.pricing'), value: 'pricing', icon: 'i-lucide-percent' },
  { label: t('subsiteAdmin.tabs.selfOperated'), value: 'selfOperated', icon: 'i-lucide-server-cog' },
  { label: t('subsiteAdmin.tabs.affiliate'), value: 'affiliate', icon: 'i-lucide-user-plus' },
  { label: t('subsiteAdmin.tabs.users'), value: 'users', icon: 'i-lucide-users' },
  { label: t('subsiteAdmin.tabs.usage'), value: 'usage', icon: 'i-lucide-activity' },
  { label: t('subsiteAdmin.tabs.tickets'), value: 'tickets', icon: 'i-lucide-message-circle' },
  { label: t('subsiteAdmin.tabs.finance'), value: 'finance', icon: 'i-lucide-receipt-text' },
  { label: t('subsiteAdmin.tabs.security'), value: 'security', icon: 'i-lucide-shield-check' },
])

const periodOptions = computed(() => [
  { value: 'today' as const, label: t('subsiteAdmin.overview.periods.today') },
  { value: 'd7' as const, label: t('subsiteAdmin.overview.periods.d7') },
  { value: 'd30' as const, label: t('subsiteAdmin.overview.periods.d30') },
])

const financeSubtabs = computed(() => [
  { value: 'codesAndTransfer' as const, label: t('subsiteAdmin.finance.subtabs.codesAndTransfer') },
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

const announcementColumns = computed<Column[]>(() => [
  { key: 'title', label: t('subsiteAdmin.brand.announcementTitleLabel') },
  { key: 'status', label: t('subsiteAdmin.brand.announcementStatusLabel') },
  { key: 'notify_mode', label: t('subsiteAdmin.brand.announcementNotifyLabel') },
  { key: 'updated_at', label: t('subsiteAdmin.tickets.columns.updatedAt') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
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
  { key: 'user', label: t('subsiteAdmin.users.columns.user') },
  { key: 'status', label: t('subsiteAdmin.users.columns.status') },
  { key: 'balance', label: t('subsiteAdmin.users.columns.balance'), class: 'text-right' },
  { key: 'total_spent', label: t('subsiteAdmin.users.columns.spent'), class: 'text-right' },
  { key: 'groups', label: t('subsiteAdmin.users.columns.groups') },
  { key: 'created_at', label: t('subsiteAdmin.users.columns.joinedAt') },
  { key: 'actions', label: t('subsiteAdmin.users.columns.actions'), class: 'text-right' },
])

const userApiKeyColumns = computed<Column[]>(() => [
  { key: 'name', label: t('common.name') },
  { key: 'status', label: t('common.status') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

const ticketColumns = computed<Column[]>(() => [
  { key: 'id', label: t('subsiteAdmin.tickets.columns.id') },
  { key: 'subject', label: t('subsiteAdmin.tickets.columns.subject') },
  { key: 'user', label: t('subsiteAdmin.tickets.columns.user') },
  { key: 'status', label: t('subsiteAdmin.tickets.columns.status') },
  { key: 'updated_at', label: t('subsiteAdmin.tickets.columns.updatedAt') },
  { key: 'actions', label: t('subsiteAdmin.tickets.columns.actions'), class: 'text-right' },
])

const redeemColumns = computed<Column[]>(() => [
  { key: 'code', label: t('subsiteAdmin.finance.redeemCodeColumn') },
  { key: 'value', label: t('subsiteAdmin.finance.redeemValueLabel'), class: 'text-right' },
  { key: 'status', label: t('common.status') },
  { key: 'user', label: t('subsiteAdmin.users.columns.user') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

const ledgerColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('subsiteAdmin.finance.ledgerColumns.time') },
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

const activePeriodMetrics = computed(() => {
  const s = overview.value?.stats
  if (!s) return { requests: 0, billed: 0, spread: 0, recharge: 0 }
  if (selectedPeriod.value === 'today') {
    return { requests: s.today_requests, billed: s.today_billed, spread: s.today_spread, recharge: s.today_recharge }
  }
  if (selectedPeriod.value === 'd30') {
    return { requests: s.d30_requests, billed: s.d30_billed, spread: s.d30_spread, recharge: s.d30_recharge }
  }
  return { requests: s.d7_requests, billed: s.d7_billed, spread: s.d7_spread, recharge: s.d7_recharge }
})

const recentTrendPoints = computed(() => (overview.value?.daily_trend ?? []).slice(-7))
const maxTrendSpread = computed(() => {
  const values = recentTrendPoints.value.map((p) => Number(p.spread_amount || 0))
  return Math.max(...values, 0.0001)
})
function trendBarHeight(spread: number): number {
  const ratio = (Number(spread || 0) / maxTrendSpread.value) * 100
  return Math.max(8, Math.min(100, Math.round(ratio)))
}

// ==================== Commission Transfer ====================
const transferCommissionOpen = ref(false)
const transferCommissionAmount = ref<number>(0)
const transferringCommission = ref(false)

function openTransferCommissionModal() {
  transferCommissionAmount.value = Number((overview.value?.wallet.available_commission ?? 0).toFixed(4))
  transferCommissionOpen.value = true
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
  openCreateTicketDialog()
  createTicketForm.subject = t('subsiteAdmin.domains.troubleshoot.supportTicketSubject', {
    domain: dom.domain,
  })
  createTicketForm.content = t('subsiteAdmin.domains.troubleshoot.supportTicketTemplate', {
    domain: dom.domain,
    status: t(`subsiteAdmin.domains.domainStatus.${dom.status}`),
    certStatus: t(`subsiteAdmin.domains.certStatus.${dom.cert_status}`),
    error: errText,
    target: effectiveWizardCnameTarget(dom) || t('subsiteAdmin.domains.cnameTargetFallback'),
    provider: t(`subsiteAdmin.domains.providers.${wizardProvider.value}`),
    dnsCheck: dnsCheckText,
  })
}

const dnsProviderOptions = computed(() => [
  {
    value: 'cloudflare' as const,
    label: t('subsiteAdmin.domains.providers.cloudflare'),
    hint: t('subsiteAdmin.domains.providerHints.cloudflare'),
    icon: 'i-lucide-cloud',
  },
  {
    value: 'aliyun' as const,
    label: t('subsiteAdmin.domains.providers.aliyun'),
    hint: t('subsiteAdmin.domains.providerHints.aliyun'),
    icon: 'i-lucide-server',
  },
  {
    value: 'dnspod' as const,
    label: t('subsiteAdmin.domains.providers.dnspod'),
    hint: t('subsiteAdmin.domains.providerHints.dnspod'),
    icon: 'i-lucide-network',
  },
  {
    value: 'other' as const,
    label: t('subsiteAdmin.domains.providers.other'),
    hint: t('subsiteAdmin.domains.providerHints.other'),
    icon: 'i-lucide-globe',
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
const brandPlazaDescPreviewHtml = computed(() => {
  const md = (brandForm.model_plaza_description || '').trim()
  if (!md) return ''
  return sanitizeMarkdownHtml(marked.parse(md) as string, { forbidExternalImages: true })
})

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
  return sanitizeSubsiteContactUrl(raw) ? '' : t('subsiteAdmin.brand.invalidContactUrl')
})
const safeBrandLogoPreview = computed(() => sanitizeSubsiteLogoUrl(brandForm.logo_url))

watch(safeBrandLogoPreview, () => {
  brandLogoLoadFailed.value = false
})

const announcements = ref<SubsiteAnnouncement[]>([])
const announcementsLoading = ref(false)
const announcementDialogOpen = ref(false)
const editingAnnouncement = ref<SubsiteAnnouncement | null>(null)
const savingAnnouncement = ref(false)
const pendingDeleteAnnouncement = ref<SubsiteAnnouncement | null>(null)
const announcementForm = reactive({
  title: '',
  content: '',
  status: 'active' as 'draft' | 'active' | 'archived',
  notify_mode: 'silent' as 'silent' | 'popup',
})

const announcementStatusOptions = computed(() => [
  { value: 'draft', label: t('subsiteAdmin.brand.announcementStatus.draft') },
  { value: 'active', label: t('subsiteAdmin.brand.announcementStatus.active') },
  { value: 'archived', label: t('subsiteAdmin.brand.announcementStatus.archived') },
])
const announcementNotifyOptions = computed(() => [
  { value: 'silent', label: t('subsiteAdmin.brand.announcementNotify.silent') },
  { value: 'popup', label: t('subsiteAdmin.brand.announcementNotify.popup') },
])

async function loadAnnouncements() {
  announcementsLoading.value = true
  try {
    const annRes = await subsiteAdminAPI.listAnnouncements({ page: 1, page_size: 50 })
    announcements.value = annRes.items || []
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    announcementsLoading.value = false
  }
}

async function loadBrandAndAnnouncements() {
  announcementsLoading.value = true
  try {
    const [brand, annRes] = await Promise.all([
      subsiteAdminAPI.getBrand(),
      subsiteAdminAPI.listAnnouncements({ page: 1, page_size: 50 }),
    ])
    brandForm.site_name = brand.site_name || ''
    brandForm.site_subtitle = brand.site_subtitle || ''
    brandForm.logo_url = brand.logo_url || ''
    brandForm.contact_url = brand.contact_url || ''
    brandForm.footer_text = brand.footer_text || ''
    brandForm.model_plaza_description = brand.model_plaza_description || ''
    brandForm.show_main_announcements = brand.show_main_announcements !== false
    brandLogoLoadFailed.value = false
    announcements.value = annRes.items || []
    brandLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    announcementsLoading.value = false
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

function openAnnouncementDialog(item: SubsiteAnnouncement | null) {
  editingAnnouncement.value = item
  announcementForm.title = item?.title || ''
  announcementForm.content = item?.content || ''
  announcementForm.status = item?.status || 'active'
  announcementForm.notify_mode = item?.notify_mode || 'silent'
  announcementDialogOpen.value = true
}

async function handleSaveAnnouncement() {
  savingAnnouncement.value = true
  try {
    if (editingAnnouncement.value) {
      await subsiteAdminAPI.updateAnnouncement(editingAnnouncement.value.id, { ...announcementForm })
    } else {
      await subsiteAdminAPI.createAnnouncement({ ...announcementForm })
    }
    announcementDialogOpen.value = false
    appStore.showSuccess(t('subsiteAdmin.brand.announcementSaved'))
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingAnnouncement.value = false
  }
}

async function confirmDeleteAnnouncement() {
  const target = pendingDeleteAnnouncement.value
  if (!target) return
  pendingDeleteAnnouncement.value = null
  try {
    await subsiteAdminAPI.deleteAnnouncement(target.id)
    appStore.showSuccess(t('subsiteAdmin.brand.announcementDeleted'))
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

// ==================== Group Pricing ====================
type OwnerPricingStatusFilter = 'all' | 'visible' | 'hidden' | 'unconfigured'
type OwnerPricingSortMode = 'visible_first' | 'unconfigured_first' | 'rate_desc' | 'spread_desc' | 'default'

const groups = ref<SubsiteGroupConfig[]>([])
const groupsLoading = ref(false)
const groupsLoaded = ref(false)
const editingGroup = ref<SubsiteGroupConfig | null>(null)
const savingGroup = ref(false)
const togglingGroupId = ref<number | null>(null)
const inlineRenameGroupId = ref<number | null>(null)
const inlineRenameValue = ref('')
const savingInlineRename = ref(false)
const ownerPricingStatusFilter = ref<OwnerPricingStatusFilter>('all')
const ownerPricingSearch = ref('')
const ownerPricingPlatformFilter = ref('')
const ownerPricingSort = ref<OwnerPricingSortMode>('visible_first')
const groupForm = reactive({
  enabled: true,
  display_name: '',
  description: '',
  rate_multiplier: 1,
  sort_order: 0,
})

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
  const q = ownerPricingSearch.value.trim().toLowerCase()
  const platform = ownerPricingPlatformFilter.value
  const status = ownerPricingStatusFilter.value

  const list = groups.value.filter((g) => {
    if (status === 'visible' && !g.enabled) return false
    if (status === 'hidden' && g.enabled) return false
    if (status === 'unconfigured' && (g.enabled || isGroupConfigured(g))) return false
    if (platform && (g.platform || '') !== platform) return false
    if (q) {
      const hay = `${g.group_name} ${g.display_name || ''} ${g.group_id} ${g.platform || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })

  if (ownerPricingSort.value === 'default') return list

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
  ownerPricingStatusFilter.value = 'all'
  ownerPricingSearch.value = ''
  ownerPricingPlatformFilter.value = ''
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
  if (batchSavingGroups.value || savingGroup.value || savingInlineRename.value) return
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

const groupRateError = computed(() => {
  const g = editingGroup.value
  if (!g) return ''
  const val = Number(groupForm.rate_multiplier)
  if (!Number.isFinite(val) || val <= 0 || val < g.floor_rate_multiplier) {
    return t('subsiteAdmin.pricing.rateOutOfBounds', {
      floor: g.floor_rate_multiplier,
    })
  }
  return ''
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
    rate_multiplier: g.rate_multiplier,
    enabled: g.enabled,
    is_self_operated: false,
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

async function loadAssignableGroups(force = false) {
  if (assignableGroupsLoaded.value && !force) return
  if (typeof subsiteAdminAPI.listAssignableGroups !== 'function') {
    if (!groupsLoaded.value) {
      await loadGroups()
    }
    return
  }
  const requestSeq = ++assignableGroupsRequestSeq
  try {
    const res = await subsiteAdminAPI.listAssignableGroups()
    if (requestSeq !== assignableGroupsRequestSeq) return
    assignableGroups.value = res.items
    assignableGroupsLoaded.value = true
  } catch (error) {
    if (requestSeq !== assignableGroupsRequestSeq) return
    // Fallback to already-loaded distributable groups when assignable-groups endpoint fails transiently
    if (!groupsLoaded.value) {
      await loadGroups()
    } else {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  }
}

async function loadGroups() {
  groupsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listGroups()
    groups.value = res.items
    groupsLoaded.value = true
    syncOverviewActiveGroupsCount()
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    groupsLoading.value = false
  }
}

function openGroupEditModal(group: SubsiteGroupConfig, options?: { presetEnabled?: boolean }) {
  if (batchSavingGroups.value || savingInlineRename.value || togglingGroupId.value !== null) return
  cancelInlineGroupRename()
  editingGroup.value = group
  groupForm.enabled = options?.presetEnabled ?? group.enabled
  groupForm.display_name = group.display_name || group.group_name
  groupForm.description = group.description || ''
  groupForm.rate_multiplier = group.rate_multiplier
  groupForm.sort_order = group.sort_order ?? 0
}

async function handleQuickToggleGroupVisibility(group: SubsiteGroupConfig) {
  if (batchSavingGroups.value || savingGroup.value || savingInlineRename.value || togglingGroupId.value !== null) return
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
  if (!target.length || batchSavingGroups.value || savingGroup.value || savingInlineRename.value || togglingGroupId.value !== null) return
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

  // Close any open single-group or inline name editor before bulk update so stale pre-batch
  // values cannot overwrite newly committed bulk pricing.
  editingGroup.value = null
  cancelInlineGroupRename()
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

async function handleSaveGroup() {
  const g = editingGroup.value
  if (!g || groupRateError.value || batchSavingGroups.value) return
  const displayName = groupForm.display_name.trim()
  if (!displayName) {
    appStore.showError(t('subsiteAdmin.pricing.displayNameRequired'))
    return
  }
  savingGroup.value = true
  try {
    await subsiteAdminAPI.updateGroup(g.group_id, {
      enabled: groupForm.enabled,
      display_name: displayName,
      description: groupForm.description,
      rate_multiplier: Number(groupForm.rate_multiplier),
      sort_order: groupForm.sort_order,
    })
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
const users = ref<SubsiteDownstreamUser[]>([])
const usersTotal = ref(0)
const usersLoading = ref(false)
const usersLoaded = ref(false)
const usersQuery = reactive({ page: 1, page_size: 20, search: '', status: '' })

const userStatusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.users.statusFilterAll') },
  { value: 'active', label: t('subsiteAdmin.users.statusActive') },
  { value: 'disabled', label: t('subsiteAdmin.users.statusDisabled') },
])

const managingUser = ref<SubsiteDownstreamUser | null>(null)
const managingRestrictGroups = ref(false)
const managingAllowedGroups = ref<number[]>([])
const managingUserKeys = ref<SubsiteDownstreamUserApiKey[]>([])
const managingUserKeysLoading = ref(false)
let manageUserRequestSeq = 0
const updatingUserStatus = ref(false)
const confirmDisableUserOpen = ref(false)
const savingAllowedGroups = ref(false)
const newUserRateGroupId = ref<number | null>(null)
const newUserRateValue = ref<number>(1)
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
  newUserRateValue.value = defaultUserRateForGroup(gid, managingUser.value?.group_rates)
})

async function loadUsers() {
  usersLoading.value = true
  try {
    const search = usersQuery.search.trim()
    const res = await subsiteAdminAPI.listUsers({
      page: usersQuery.page,
      page_size: usersQuery.page_size,
      ...(search ? { search } : {}),
      ...(usersQuery.status ? { status: usersQuery.status } : {}),
    })
    users.value = res.items || []
    usersTotal.value = res.total ?? users.value.length
    usersLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    usersLoading.value = false
  }
}

const clawbackModalOpen = ref(false)
const clawbackTargetUser = ref<SubsiteDownstreamUser | null>(null)

function openClawbackModal(user: SubsiteDownstreamUser | null) {
  clawbackTargetUser.value = user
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
  managingUser.value = { ...user, group_rates: { ...(user.group_rates || {}) } }
  managingRestrictGroups.value = Array.isArray(user.allowed_groups)
  managingAllowedGroups.value = Array.isArray(user.allowed_groups) ? [...user.allowed_groups] : []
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
      ? defaultUserRateForGroup(initialRateGroupId, user.group_rates)
      : 1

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
    managingUser.value = { ...detail, group_rates: { ...(detail.group_rates || {}) } }
    managingRestrictGroups.value = Array.isArray(detail.allowed_groups)
    managingAllowedGroups.value = Array.isArray(detail.allowed_groups) ? [...detail.allowed_groups] : []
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
          newUserRateValue.value = defaultUserRateForGroup(firstGroup.group_id, detail.group_rates)
        }
      } else {
        const refreshedGroup = effectiveAssignableGroups.value.find(
          (g) => g.group_id === newUserRateGroupId.value,
        )
        if (refreshedGroup) {
          newUserRateValue.value = defaultUserRateForGroup(refreshedGroup.group_id, detail.group_rates)
        } else if (effectiveAssignableGroups.value.length > 0) {
          const firstGroup = effectiveAssignableGroups.value[0]
          newUserRateGroupId.value = firstGroup.group_id
          newUserRateValue.value = defaultUserRateForGroup(firstGroup.group_id, detail.group_rates)
        } else {
          newUserRateGroupId.value = null
          newUserRateValue.value = 1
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
  managingUserKeys.value = []
  managingUserKeysLoading.value = false
  userApiKeySelection.clear()
  resetPasswordReceipt.value = null
}

function requestToggleUserStatus() {
  if (!managingUser.value) return
  if (managingUser.value.status === 'active') {
    confirmDisableUserOpen.value = true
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

async function handleSetUserGroupRate() {
  if (!managingUser.value || !newUserRateGroupId.value) return
  const targetUserId = managingUser.value.id
  const targetGroupId = newUserRateGroupId.value
  const targetRateValue = Number(newUserRateValue.value)
  const group = effectiveAssignableGroups.value.find((g) => g.group_id === targetGroupId)
  if (group) {
    if (group.is_self_operated) {
      if (!Number.isFinite(targetRateValue) || targetRateValue <= 0 || targetRateValue > 999999) {
        appStore.showError(t('subsiteAdmin.users.exclusiveRateSelfOperatedInvalid'))
        return
      }
    } else if (
      !Number.isFinite(targetRateValue) ||
      targetRateValue <= 0 ||
      targetRateValue < group.floor_rate_multiplier
    ) {
      appStore.showError(
        t('subsiteAdmin.pricing.rateOutOfBounds', {
          floor: group.floor_rate_multiplier,
        }),
      )
      return
    }
  }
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

async function confirmDisableUserApiKey() {
  const key = pendingDisableKey.value
  const user = managingUser.value
  pendingDisableKey.value = null
  if (!key || !user) return
  try {
    await subsiteAdminAPI.disableUserApiKey(user.id, key.id)
    key.status = 'disabled'
    appStore.showSuccess(t('subsiteAdmin.users.disableKeySuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

// ==================== Tickets ====================
const tickets = ref<SubsiteTicketSummary[]>([])
const ticketsTotal = ref(0)
const ticketsLoading = ref(false)
const ticketsLoaded = ref(false)
const ticketsQuery = reactive({ page: 1, page_size: 20, search: '', status: '' })
const ticketDetailOpen = ref(false)
const ticketDetailLoading = ref(false)
let ticketDetailRequestSeq = 0
const activeTicket = ref<SubsiteTicketDetail | null>(null)
const ticketReplyText = ref('')
const sendingTicketReply = ref(false)
const updatingTicketStatus = ref(false)
const createTicketOpen = ref(false)
const creatingTicket = ref(false)
const createTicketForm = reactive({ subject: '', content: '' })
const replyTicketImages = ref<PendingTicketImage[]>([])
const createTicketImages = ref<PendingTicketImage[]>([])
const replyUploadControllers = new Map<string, AbortController>()
const createUploadControllers = new Map<string, AbortController>()
const replyDragging = ref(false)
const createTicketDragging = ref(false)
let replyDragDepth = 0
let createDragDepth = 0
let ticketImageSeq = 0
let createTicketDialogSeq = 0
const ticketLightbox = ref<{ url: string; attachment: TicketAttachment } | null>(null)
const ticketLightboxDownloadRef = ref<HTMLAnchorElement | null>(null)
const ticketLightboxCloseRef = ref<HTMLButtonElement | null>(null)
let ticketLightboxPreviousFocus: HTMLElement | null = null
const {
  zIndex: ticketLightboxZIndex,
  open: openTicketLightboxLayer,
  close: closeTicketLightboxLayer,
} = useDialogStack(() => 70)

const canSubmitTicketReply = computed(() => {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return false
  if (hasUploadingImages(replyTicketImages.value) || hasErroredImages(replyTicketImages.value)) return false
  return ticketReplyText.value.trim().length > 0 || readyAttachmentIDs(replyTicketImages.value).length > 0
})

const canSubmitCreateTicket = computed(() => {
  if (creatingTicket.value || !createTicketForm.subject.trim()) return false
  if (hasUploadingImages(createTicketImages.value) || hasErroredImages(createTicketImages.value)) return false
  return createTicketForm.content.trim().length > 0 || readyAttachmentIDs(createTicketImages.value).length > 0
})

function onTicketLightboxKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    event.stopImmediatePropagation()
    closeTicketLightbox()
    return
  }
  if (event.key === 'Tab') {
    const focusables = [ticketLightboxDownloadRef.value, ticketLightboxCloseRef.value].filter(
      (el): el is HTMLAnchorElement | HTMLButtonElement => Boolean(el && el.isConnected),
    )
    if (!focusables.length) return
    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    const active = document.activeElement
    if (!focusables.includes(active as HTMLAnchorElement | HTMLButtonElement)) {
      event.preventDefault()
      ;(event.shiftKey ? last : first).focus()
      return
    }
    if (event.shiftKey && active === first) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && active === last) {
      event.preventDefault()
      first.focus()
    }
  }
}

function openTicketLightbox(payload: { url: string; attachment: TicketAttachment }) {
  ticketLightboxPreviousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  openTicketLightboxLayer()
  ticketLightbox.value = payload
  // Capture phase so Escape closes only the lightbox before BaseDialog's document listener runs.
  window.addEventListener('keydown', onTicketLightboxKeydown, true)
  void nextTick(() => {
    ticketLightboxCloseRef.value?.focus()
  })
}

function closeTicketLightbox() {
  const wasOpen = ticketLightbox.value !== null
  ticketLightbox.value = null
  window.removeEventListener('keydown', onTicketLightboxKeydown, true)
  closeTicketLightboxLayer()
  if (wasOpen && ticketLightboxPreviousFocus?.isConnected) {
    ticketLightboxPreviousFocus.focus()
  }
  ticketLightboxPreviousFocus = null
}

async function uploadSubsiteTicketImages(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  files: File[],
) {
  for (const file of files) {
    if (targetList.length >= TICKET_IMAGE_MAX_COUNT) {
      appStore.showError(t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
      break
    }
    const invalid = validateTicketImageFile(file)
    if (invalid === 'type') {
      appStore.showError(t('tickets.imageUnsupportedType'))
      continue
    }
    if (invalid === 'size') {
      appStore.showError(t('tickets.imageTooLarge'))
      continue
    }
    const localID = `subsite-ticket-img-${++ticketImageSeq}`
    const entry: PendingTicketImage = {
      localID,
      fileName: file.name || 'image.png',
      previewURL: createObjectURLSafe(file),
      status: 'uploading',
    }
    targetList.push(entry)
    const controller = new AbortController()
    controllers.set(localID, controller)
    void (async () => {
      try {
        const attachment = await subsiteAdminAPI.uploadTicketAttachment(file, controller.signal)
        if (controller.signal.aborted) {
          void subsiteAdminAPI.deletePendingTicketAttachment(attachment.id).catch(() => {})
          return
        }
        const live = targetList.find((item) => item.localID === localID)
        if (!live) {
          void subsiteAdminAPI.deletePendingTicketAttachment(attachment.id).catch(() => {})
          return
        }
        live.status = 'ready'
        live.attachment = attachment
      } catch (error) {
        if (controller.signal.aborted || isTicketAbortError(error)) return
        const live = targetList.find((item) => item.localID === localID)
        if (live) {
          live.status = 'error'
          live.error = extractSubsiteErrorMessage(error, t('tickets.imageUploadFailed'), t)
        }
      } finally {
        controllers.delete(localID)
      }
    })()
  }
}

function removeSubsiteTicketImage(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  localID: string,
) {
  controllers.get(localID)?.abort()
  controllers.delete(localID)
  const idx = targetList.findIndex((item) => item.localID === localID)
  if (idx === -1) return
  const [removed] = targetList.splice(idx, 1)
  revokeObjectURLSafe(removed.previewURL)
  if (removed.attachment?.id) {
    void subsiteAdminAPI.deletePendingTicketAttachment(removed.attachment.id).catch(() => {})
  }
}

function discardSubsitePendingImages(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  deleteRemote: boolean,
) {
  for (const controller of controllers.values()) controller.abort()
  controllers.clear()
  if (deleteRemote) {
    for (const item of targetList) {
      if (item.attachment?.id) {
        void subsiteAdminAPI.deletePendingTicketAttachment(item.attachment.id).catch(() => {})
      }
    }
  }
  clearPendingImages(targetList)
}

function onReplyPaste(event: ClipboardEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return
  const files = extractClipboardImages(event)
  if (files.length) {
    event.preventDefault()
    void uploadSubsiteTicketImages(replyTicketImages.value, replyUploadControllers, files)
  }
}

function onCreateTicketPaste(event: ClipboardEvent) {
  if (creatingTicket.value) return
  const files = extractClipboardImages(event)
  if (files.length) {
    event.preventDefault()
    void uploadSubsiteTicketImages(createTicketImages.value, createUploadControllers, files)
  }
}

function onReplyDragEnter(event: DragEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value || !hasDraggedFiles(event)) return
  event.preventDefault()
  replyDragDepth += 1
  replyDragging.value = true
}

function onReplyDragOver(event: DragEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value || !hasDraggedFiles(event)) return
  event.preventDefault()
}

function onReplyDragLeave(event: DragEvent) {
  if (!hasDraggedFiles(event)) return
  replyDragDepth = Math.max(0, replyDragDepth - 1)
  if (replyDragDepth === 0) replyDragging.value = false
}

function onReplyDrop(event: DragEvent) {
  replyDragDepth = 0
  replyDragging.value = false
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return
  const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
  if (!files.length) return
  event.preventDefault()
  void uploadSubsiteTicketImages(replyTicketImages.value, replyUploadControllers, files)
}

function onCreateTicketDragEnter(event: DragEvent) {
  if (creatingTicket.value || !hasDraggedFiles(event)) return
  event.preventDefault()
  createDragDepth += 1
  createTicketDragging.value = true
}

function onCreateTicketDragOver(event: DragEvent) {
  if (creatingTicket.value || !hasDraggedFiles(event)) return
  event.preventDefault()
}

function onCreateTicketDragLeave(event: DragEvent) {
  if (!hasDraggedFiles(event)) return
  createDragDepth = Math.max(0, createDragDepth - 1)
  if (createDragDepth === 0) createTicketDragging.value = false
}

function onCreateTicketDrop(event: DragEvent) {
  createDragDepth = 0
  createTicketDragging.value = false
  if (creatingTicket.value) return
  const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
  if (!files.length) return
  event.preventDefault()
  void uploadSubsiteTicketImages(createTicketImages.value, createUploadControllers, files)
}

const ticketStatusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.tickets.statusAll') },
  { value: 'open', label: t('subsiteAdmin.tickets.statusOpen') },
  { value: 'pending', label: t('subsiteAdmin.tickets.statusPending') },
  { value: 'resolved', label: t('subsiteAdmin.tickets.statusResolved') },
  { value: 'closed', label: t('subsiteAdmin.tickets.statusClosed') },
])
const ticketMutableStatusOptions = computed(() => ticketStatusFilterOptions.value.slice(1))

function ticketStatusLabel(status: string): string {
  switch (status) {
    case 'open':
      return t('subsiteAdmin.tickets.statusOpen')
    case 'pending':
      return t('subsiteAdmin.tickets.statusPending')
    case 'resolved':
      return t('subsiteAdmin.tickets.statusResolved')
    case 'closed':
      return t('subsiteAdmin.tickets.statusClosed')
    default:
      return status
  }
}

function openCreateTicketDialog() {
  createTicketDialogSeq += 1
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
  createDragDepth = 0
  createTicketDragging.value = false
  createTicketForm.subject = ''
  createTicketForm.content = ''
  createTicketOpen.value = true
}

function closeCreateTicketDialog() {
  createTicketDialogSeq += 1
  createTicketOpen.value = false
  createDragDepth = 0
  createTicketDragging.value = false
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
}

async function handleCreateTicket() {
  const subject = createTicketForm.subject.trim()
  const content = createTicketForm.content.trim()
  const attachmentIDs = readyAttachmentIDs(createTicketImages.value)
  if (!subject || (!content && attachmentIDs.length === 0)) return
  if (hasUploadingImages(createTicketImages.value) || hasErroredImages(createTicketImages.value)) return
  const dialogSeq = createTicketDialogSeq
  creatingTicket.value = true
  try {
    await subsiteAdminAPI.createTicket({
      subject,
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (createTicketDialogSeq === dialogSeq) {
      discardSubsitePendingImages(createTicketImages.value, createUploadControllers, false)
      createTicketOpen.value = false
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.createSuccess'))
    ticketsQuery.page = 1
    await Promise.all([loadTickets(), loadOverview()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creatingTicket.value = false
  }
}

async function loadTickets() {
  ticketsLoading.value = true
  try {
    const search = ticketsQuery.search.trim()
    const res = await subsiteAdminAPI.listTickets({
      page: ticketsQuery.page,
      page_size: ticketsQuery.page_size,
      ...(search ? { search } : {}),
      ...(ticketsQuery.status ? { status: ticketsQuery.status } : {}),
    })
    tickets.value = res.items || []
    ticketsTotal.value = res.total ?? tickets.value.length
    ticketsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    ticketsLoading.value = false
  }
}

function handleTicketsSearch() {
  ticketsQuery.page = 1
  void loadTickets()
}

function handleTicketsPageChange(page: number) {
  ticketsQuery.page = page
  void loadTickets()
}

function handleTicketsPageSizeChange(pageSize: number) {
  ticketsQuery.page_size = pageSize
  ticketsQuery.page = 1
  void loadTickets()
}

async function openTicketDetail(ticketId: number) {
  const reqSeq = ++ticketDetailRequestSeq
  closeTicketLightbox()
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  replyDragDepth = 0
  replyDragging.value = false
  ticketDetailOpen.value = true
  ticketDetailLoading.value = true
  activeTicket.value = null
  ticketReplyText.value = ''
  try {
    const detail = await subsiteAdminAPI.getTicket(ticketId)
    if (reqSeq !== ticketDetailRequestSeq) return
    activeTicket.value = detail
  } catch (error) {
    if (reqSeq !== ticketDetailRequestSeq) return
    ticketDetailOpen.value = false
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (reqSeq === ticketDetailRequestSeq) {
      ticketDetailLoading.value = false
    }
  }
}

function closeTicketDetail() {
  ticketDetailRequestSeq += 1
  closeTicketLightbox()
  replyDragDepth = 0
  replyDragging.value = false
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  ticketDetailOpen.value = false
  ticketDetailLoading.value = false
  activeTicket.value = null
}

async function handleReplyTicket() {
  if (!activeTicket.value || activeTicket.value.status === 'closed') return
  const content = ticketReplyText.value.trim()
  const attachmentIDs = readyAttachmentIDs(replyTicketImages.value)
  if (!content && attachmentIDs.length === 0) return
  if (hasUploadingImages(replyTicketImages.value) || hasErroredImages(replyTicketImages.value)) return
  const targetTicketId = activeTicket.value.id
  sendingTicketReply.value = true
  try {
    const msg = await subsiteAdminAPI.replyTicket(targetTicketId, {
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (activeTicket.value?.id === targetTicketId) {
      discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, false)
      activeTicket.value.messages = [...(activeTicket.value.messages || []), msg]
      ticketReplyText.value = ''
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.replySent'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    sendingTicketReply.value = false
  }
}

async function handleUpdateTicketStatus(nextStatus: unknown) {
  if (!activeTicket.value || typeof nextStatus !== 'string' || updatingTicketStatus.value) return
  const targetTicketId = activeTicket.value.id
  updatingTicketStatus.value = true
  try {
    const updated = await subsiteAdminAPI.updateTicketStatus(targetTicketId, nextStatus)
    if (activeTicket.value?.id === targetTicketId) {
      activeTicket.value.status = updated.status
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.statusUpdated'))
    await loadTickets()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingTicketStatus.value = false
  }
}

// ==================== Finance: Redeem Codes, Transfer, Ledger, Orders, Audit ====================
const fundingSourceOptions = computed(() => [
  { value: 'balance', label: t('subsiteAdmin.finance.fundingSources.balance') },
  { value: 'commission', label: t('subsiteAdmin.finance.fundingSources.commission') },
])
const ledgerStatusOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.ledgerStatusAll') },
  { value: 'frozen', label: t('subsiteAdmin.finance.ledgerStatus.frozen') },
  { value: 'thawed', label: t('subsiteAdmin.finance.ledgerStatus.thawed') },
  { value: 'settled', label: t('subsiteAdmin.finance.ledgerStatus.settled') },
  { value: 'reversed', label: t('subsiteAdmin.finance.ledgerStatus.reversed') },
])

const redeemCodes = ref<SubsiteRedeemCode[]>([])
const redeemTotal = ref(0)
const redeemLoading = ref(false)
const redeemQuery = reactive({ page: 1, page_size: 20 })
const createRedeemOpen = ref(false)
const creatingRedeem = ref(false)
const lastGeneratedCodes = ref<SubsiteRedeemCode[]>([])
const pendingRevokeRedeem = ref<SubsiteRedeemCode | null>(null)
const redeemForm = reactive({
  value: 10,
  count: 5,
  funding_source: 'balance' as 'balance' | 'commission',
  expires_in_days: 30 as number | undefined,
  notes: '',
})

const transferringBalance = ref(false)
const pendingBalanceTransfer = ref<CreateSubsiteBalanceTransferRequest | null>(null)
const pendingBalanceTransferMessage = ref('')
const balanceTransferForm = reactive({
  user_id: undefined as number | undefined,
  amount: 10,
  funding_source: 'balance' as 'balance' | 'commission',
  notes: '',
})

const ledgerItems = ref<SubsiteCommissionLedgerItem[]>([])
const ledgerTotal = ref(0)
const ledgerLoading = ref(false)
const ledgerQuery = reactive({ page: 1, page_size: 20, status: '', search: '' })

const auditLogs = ref<SubsiteAuditLogItem[]>([])
const auditTotal = ref(0)
const auditLoading = ref(false)
const auditQuery = reactive({ page: 1, page_size: 20 })

async function loadRedeemCodes() {
  redeemLoading.value = true
  try {
    const res = await subsiteAdminAPI.listRedeemCodes({
      page: redeemQuery.page,
      page_size: redeemQuery.page_size,
    })
    redeemCodes.value = res.items || []
    redeemTotal.value = res.total ?? redeemCodes.value.length
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    redeemLoading.value = false
  }
}

function handleRedeemPageChange(page: number) {
  redeemQuery.page = page
  void loadRedeemCodes()
}

function handleRedeemPageSizeChange(pageSize: number) {
  redeemQuery.page_size = pageSize
  redeemQuery.page = 1
  void loadRedeemCodes()
}

async function handleCreateRedeemCodes() {
  const value = Number(redeemForm.value)
  const count = Number(redeemForm.count)
  const rawExpires = redeemForm.expires_in_days
  const hasExpires = rawExpires !== undefined && rawExpires !== null && String(rawExpires).trim() !== ''
  const expiresDays = hasExpires ? Number(rawExpires) : undefined
  if (
    !Number.isFinite(value) ||
    value <= 0 ||
    !Number.isInteger(count) ||
    count < 1 ||
    count > 100 ||
    (expiresDays !== undefined && (!Number.isInteger(expiresDays) || expiresDays < 1 || expiresDays > 365))
  ) {
    appStore.showError(t('subsiteAdmin.finance.invalidRedeemInput'))
    return
  }
  const requiredTotal = Number((value * count).toFixed(6))
  if (overview.value) {
    const available =
      redeemForm.funding_source === 'commission'
        ? overview.value.wallet.available_commission
        : overview.value.wallet.owner_balance
    if (requiredTotal > available + 1e-6) {
      appStore.showError(
        t('subsiteAdmin.finance.insufficientFunds', {
          required: formatSubsiteUsd(requiredTotal),
          available: formatSubsiteUsd(available),
        }),
      )
      return
    }
  }
  creatingRedeem.value = true
  try {
    const res = await subsiteAdminAPI.createRedeemCodes({
      value,
      count,
      funding_source: redeemForm.funding_source,
      ...(expiresDays !== undefined ? { expires_in_days: expiresDays } : {}),
      ...(redeemForm.notes.trim() ? { notes: redeemForm.notes.trim() } : {}),
    })
    lastGeneratedCodes.value = res.codes || []
    createRedeemOpen.value = false
    appStore.showSuccess(
      t('subsiteAdmin.finance.createRedeemSuccess', {
        count: res.codes?.length ?? count,
        total: formatSubsiteUsd(res.total_deducted),
      }),
    )
    redeemQuery.page = 1
    await Promise.all([loadRedeemCodes(), loadOverview()])
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creatingRedeem.value = false
  }
}

async function confirmRevokeRedeemCode() {
  const target = pendingRevokeRedeem.value
  pendingRevokeRedeem.value = null
  if (!target) return
  try {
    await subsiteAdminAPI.revokeRedeemCode(target.id)
    appStore.showSuccess(t('subsiteAdmin.finance.revokeCodeSuccess'))
    await Promise.all([loadRedeemCodes(), loadOverview()])
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function handleBalanceTransfer() {
  const userId = Number(balanceTransferForm.user_id)
  const amount = Number(balanceTransferForm.amount)
  if (!Number.isSafeInteger(userId) || userId <= 0 || !Number.isFinite(amount) || amount <= 0) {
    appStore.showError(t('subsiteAdmin.finance.invalidTransferInput'))
    return
  }
  if (overview.value) {
    const available =
      balanceTransferForm.funding_source === 'commission'
        ? overview.value.wallet.available_commission
        : overview.value.wallet.owner_balance
    if (amount > available + 1e-6) {
      appStore.showError(
        t('subsiteAdmin.finance.insufficientFunds', {
          required: formatSubsiteUsd(amount),
          available: formatSubsiteUsd(available),
        }),
      )
      return
    }
  }
  const sourceLabel = t(`subsiteAdmin.finance.fundingSources.${balanceTransferForm.funding_source}`)
  pendingBalanceTransferMessage.value = t('subsiteAdmin.finance.transferConfirmMessage', {
    source: sourceLabel,
    userId,
    amount: formatSubsiteUsd(amount),
  })
  pendingBalanceTransfer.value = {
    user_id: userId,
    amount,
    funding_source: balanceTransferForm.funding_source,
    ...(balanceTransferForm.notes.trim() ? { notes: balanceTransferForm.notes.trim() } : {}),
  }
}

async function confirmBalanceTransfer() {
  const payload = pendingBalanceTransfer.value
  pendingBalanceTransfer.value = null
  if (!payload) return

  transferringBalance.value = true
  try {
    await subsiteAdminAPI.createBalanceTransfer(payload)
    appStore.showSuccess(
      t('subsiteAdmin.finance.transferSuccess', {
        userId: payload.user_id,
        amount: formatSubsiteUsd(payload.amount),
      }),
    )
    balanceTransferForm.user_id = undefined
    balanceTransferForm.amount = 10
    balanceTransferForm.notes = ''
    usersLoaded.value = false
    await loadOverview()
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    transferringBalance.value = false
  }
}

async function loadLedger() {
  ledgerLoading.value = true
  try {
    const search = ledgerQuery.search.trim()
    const res = await subsiteAdminAPI.listCommissionLedger({
      page: ledgerQuery.page,
      page_size: ledgerQuery.page_size,
      ...(ledgerQuery.status ? { status: ledgerQuery.status } : {}),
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
  financeSubtab.value = next
  if (next === 'codesAndTransfer') await loadRedeemCodes()
  else if (next === 'bonusCodes') await bonusCodesPanelRef.value?.ensureLoaded()
  else if (next === 'ledger') await loadLedger()
  else if (next === 'orders') await ordersPanelRef.value?.ensureLoaded()
  else if (next === 'audit') await loadAuditLogs()
}

// ==================== Tab 8: Security Isolation ====================
const SUBSITE_OAUTH_PROVIDER_KEYS: SubsiteOAuthProviderKey[] = [
  'github',
  'google',
  'linuxdo',
  'oidc',
  'wechat',
  'dingtalk',
]

const securityConfig = ref<SubsiteSecurityConfigDTO | null>(null)
const securityLoading = ref(false)
const securityLoaded = ref(false)
const savingSecurityCaptcha = ref(false)
const savingSecurityOAuth = ref(false)
const savingSecuritySMTP = ref(false)
const testingSecuritySMTP = ref(false)

const captchaProviderOptions = computed(() => [
  { value: 'disabled', label: t('subsiteAdmin.security.captcha.providers.disabled') },
  { value: 'turnstile', label: t('subsiteAdmin.security.captcha.providers.turnstile') },
  { value: 'tencent', label: t('subsiteAdmin.security.captcha.providers.tencent') },
  { value: 'aliyun', label: t('subsiteAdmin.security.captcha.providers.aliyun') },
])

const tencentRegionOptions = computed(() => [
  { value: 'cn', label: t('subsiteAdmin.security.captcha.tencentRegions.cn') },
  { value: 'intl', label: t('subsiteAdmin.security.captcha.tencentRegions.intl') },
])

const aliyunRegionOptions = computed(() => [
  { value: 'cn', label: t('subsiteAdmin.security.captcha.aliyunRegions.cn') },
  { value: 'sgp', label: t('subsiteAdmin.security.captcha.aliyunRegions.sgp') },
])

const oauthModeOptions = computed(() => [
  { value: 'disabled', label: t('subsiteAdmin.security.oauth.modes.disabled') },
  { value: 'inherit_platform', label: t('subsiteAdmin.security.oauth.modes.inherit_platform') },
  { value: 'custom', label: t('subsiteAdmin.security.oauth.modes.custom') },
])

const linuxdoTokenAuthOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.default') },
  { value: 'none', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.none') },
])

const oidcTokenAuthOptions = computed(() => [
  { value: 'client_secret_post', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.client_secret_post') },
  { value: 'client_secret_basic', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.client_secret_basic') },
  { value: 'none', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.none') },
])

const dingtalkCorpPolicyOptions = computed(() => [
  { value: 'none', label: t('subsiteAdmin.security.oauth.dingtalkPolicies.none') },
  { value: 'internal_only', label: t('subsiteAdmin.security.oauth.dingtalkPolicies.internal_only') },
])

const smtpModeOptions = computed(() => [
  { value: 'inherit_platform', label: t('subsiteAdmin.security.smtp.modes.inherit_platform') },
  { value: 'custom', label: t('subsiteAdmin.security.smtp.modes.custom') },
  { value: 'disabled', label: t('subsiteAdmin.security.smtp.modes.disabled') },
])

const smtpProviderOptions = computed(() => [
  { value: 'smtp', label: t('subsiteAdmin.security.smtp.providers.smtp') },
  { value: 'cloudflare', label: t('subsiteAdmin.security.smtp.providers.cloudflare') },
])

const captchaForm = reactive({
  captcha_provider: 'disabled' as SubsiteCaptchaProvider,
  turnstile_site_key: '',
  turnstile_secret_key: '',
  tencent_app_id: '',
  tencent_region: 'cn',
  tencent_app_secret_key: '',
  tencent_cloud_secret_id: '',
  tencent_cloud_secret_key: '',
  aliyun_scene_id: '',
  aliyun_prefix: '',
  aliyun_region: 'cn',
  aliyun_access_key_id: '',
  aliyun_access_key_secret: '',
})

interface SubsiteOAuthFormState {
  mode: SubsiteOAuthMode
  client_id: string
  client_secret: string
  scopes: string
  provider_name: string
  issuer_url: string
  discovery_url: string
  authorize_url: string
  token_url: string
  userinfo_url: string
  jwks_url: string
  token_auth_method: string
  use_pkce: boolean
  validate_id_token: boolean
  allowed_signing_algs: string
  clock_skew_seconds: number
  require_email_verified: boolean
  userinfo_email_path: string
  userinfo_id_path: string
  userinfo_username_path: string
  open_enabled: boolean
  open_app_id: string
  open_app_secret: string
  mp_enabled: boolean
  mp_app_id: string
  mp_app_secret: string
  corp_restriction_policy: string
  internal_corp_id: string
}

function defaultOAuthFormState(provider: SubsiteOAuthProviderKey): SubsiteOAuthFormState {
  return {
    mode: 'disabled',
    client_id: '',
    client_secret: '',
    scopes: provider === 'oidc' ? 'openid profile email' : '',
    provider_name: provider === 'oidc' ? 'OIDC' : '',
    issuer_url: '',
    discovery_url: '',
    authorize_url: '',
    token_url: '',
    userinfo_url: '',
    jwks_url: '',
    token_auth_method: provider === 'oidc' ? 'client_secret_post' : '',
    use_pkce: true,
    validate_id_token: true,
    allowed_signing_algs: '',
    clock_skew_seconds: 60,
    require_email_verified: false,
    userinfo_email_path: '',
    userinfo_id_path: '',
    userinfo_username_path: '',
    open_enabled: true,
    open_app_id: '',
    open_app_secret: '',
    mp_enabled: false,
    mp_app_id: '',
    mp_app_secret: '',
    corp_restriction_policy: 'none',
    internal_corp_id: '',
  }
}

const oauthForms = reactive<Record<SubsiteOAuthProviderKey, SubsiteOAuthFormState>>({
  github: defaultOAuthFormState('github'),
  google: defaultOAuthFormState('google'),
  linuxdo: defaultOAuthFormState('linuxdo'),
  oidc: defaultOAuthFormState('oidc'),
  wechat: defaultOAuthFormState('wechat'),
  dingtalk: defaultOAuthFormState('dingtalk'),
})

const smtpForm = reactive({
  smtp_mode: 'inherit_platform' as SubsiteSMTPMode,
  smtp_provider: 'smtp' as SubsiteSMTPProvider,
  smtp_cloudflare_account_id: '',
  smtp_host: '',
  smtp_port: 587,
  smtp_username: '',
  smtp_from_email: '',
  smtp_from_name: '',
  smtp_use_tls: true,
  smtp_password: '',
  cloudflare_api_token: '',
  test_email: '',
})

const canTestSecuritySMTP = computed(() => {
  if (smtpForm.smtp_provider === 'cloudflare') {
    return smtpForm.smtp_cloudflare_account_id.trim().length > 0
  }
  return smtpForm.smtp_host.trim().length > 0
})

function hydrateSecurityForm(dto: SubsiteSecurityConfigDTO) {
  securityConfig.value = dto
  captchaForm.captcha_provider = dto.captcha_provider || 'disabled'
  captchaForm.turnstile_site_key = dto.turnstile_site_key || ''
  captchaForm.turnstile_secret_key = ''
  captchaForm.tencent_app_id = dto.tencent_app_id || ''
  captchaForm.tencent_region = dto.tencent_region || 'cn'
  captchaForm.tencent_app_secret_key = ''
  captchaForm.tencent_cloud_secret_id = ''
  captchaForm.tencent_cloud_secret_key = ''
  captchaForm.aliyun_scene_id = dto.aliyun_scene_id || ''
  captchaForm.aliyun_prefix = dto.aliyun_prefix || ''
  captchaForm.aliyun_region = dto.aliyun_region || 'cn'
  captchaForm.aliyun_access_key_id = ''
  captchaForm.aliyun_access_key_secret = ''

  for (const key of SUBSITE_OAUTH_PROVIDER_KEYS) {
    const src = dto.oauth_providers?.[key]
    const target = oauthForms[key]
    const base = defaultOAuthFormState(key)
    target.mode = src?.mode || base.mode
    target.client_id = src?.client_id || ''
    target.client_secret = ''
    target.scopes = src?.scopes || base.scopes
    target.provider_name = src?.provider_name || base.provider_name
    target.issuer_url = src?.issuer_url || ''
    target.discovery_url = src?.discovery_url || ''
    target.authorize_url = src?.authorize_url || ''
    target.token_url = src?.token_url || ''
    target.userinfo_url = src?.userinfo_url || ''
    target.jwks_url = src?.jwks_url || ''
    target.token_auth_method = src?.token_auth_method ?? base.token_auth_method
    target.use_pkce = src?.use_pkce ?? true
    target.validate_id_token = src?.validate_id_token ?? true
    target.allowed_signing_algs = src?.allowed_signing_algs || ''
    target.clock_skew_seconds = typeof src?.clock_skew_seconds === 'number' && src.clock_skew_seconds >= 0 ? src.clock_skew_seconds : 60
    target.require_email_verified = Boolean(src?.require_email_verified)
    target.userinfo_email_path = src?.userinfo_email_path || ''
    target.userinfo_id_path = src?.userinfo_id_path || ''
    target.userinfo_username_path = src?.userinfo_username_path || ''
    target.open_enabled = src?.open_enabled ?? (key === 'wechat' ? true : false)
    target.open_app_id = src?.open_app_id || ''
    target.open_app_secret = ''
    target.mp_enabled = Boolean(src?.mp_enabled)
    target.mp_app_id = src?.mp_app_id || ''
    target.mp_app_secret = ''
    target.corp_restriction_policy = src?.corp_restriction_policy || 'none'
    target.internal_corp_id = src?.internal_corp_id || ''
  }

  smtpForm.smtp_mode = dto.smtp_mode || 'inherit_platform'
  smtpForm.smtp_provider = dto.smtp_provider === 'cloudflare' ? 'cloudflare' : 'smtp'
  smtpForm.smtp_cloudflare_account_id = dto.smtp_cloudflare_account_id || ''
  smtpForm.smtp_host = dto.smtp_host || ''
  smtpForm.smtp_port = dto.smtp_port > 0 ? dto.smtp_port : 587
  smtpForm.smtp_username = dto.smtp_username || ''
  smtpForm.smtp_from_email = dto.smtp_from_email || ''
  smtpForm.smtp_from_name = dto.smtp_from_name || ''
  smtpForm.smtp_use_tls = dto.smtp_use_tls ?? true
  smtpForm.smtp_password = ''
  smtpForm.cloudflare_api_token = ''
}

async function loadSecurityConfig() {
  securityLoading.value = true
  try {
    const dto = await subsiteAdminAPI.getSecurityConfig()
    hydrateSecurityForm(dto)
    securityLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('subsiteAdmin.security.loadFailed'), t))
  } finally {
    securityLoading.value = false
  }
}

async function handleSaveSecurityCaptcha() {
  savingSecurityCaptcha.value = true
  try {
    const updated = await subsiteAdminAPI.updateSecurityCaptcha({
      captcha_provider: captchaForm.captcha_provider,
      turnstile_site_key: captchaForm.turnstile_site_key,
      ...(captchaForm.turnstile_secret_key ? { turnstile_secret_key: captchaForm.turnstile_secret_key } : {}),
      tencent_app_id: captchaForm.tencent_app_id,
      tencent_region: captchaForm.tencent_region,
      ...(captchaForm.tencent_app_secret_key ? { tencent_app_secret_key: captchaForm.tencent_app_secret_key } : {}),
      ...(captchaForm.tencent_cloud_secret_id ? { tencent_cloud_secret_id: captchaForm.tencent_cloud_secret_id } : {}),
      ...(captchaForm.tencent_cloud_secret_key ? { tencent_cloud_secret_key: captchaForm.tencent_cloud_secret_key } : {}),
      aliyun_scene_id: captchaForm.aliyun_scene_id,
      aliyun_prefix: captchaForm.aliyun_prefix,
      aliyun_region: captchaForm.aliyun_region,
      ...(captchaForm.aliyun_access_key_id ? { aliyun_access_key_id: captchaForm.aliyun_access_key_id } : {}),
      ...(captchaForm.aliyun_access_key_secret ? { aliyun_access_key_secret: captchaForm.aliyun_access_key_secret } : {}),
    })
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.captcha.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecurityCaptcha.value = false
  }
}

async function handleSaveSecurityOAuth() {
  savingSecurityOAuth.value = true
  try {
    const oauthProviders: Record<string, UpdateSubsiteOAuthProviderItem> = {}
    for (const key of SUBSITE_OAUTH_PROVIDER_KEYS) {
      const f = oauthForms[key]
      if (f.mode !== 'custom') {
        oauthProviders[key] = { mode: f.mode }
        continue
      }
      if (key === 'wechat') {
        oauthProviders[key] = {
          mode: 'custom',
          open_enabled: f.open_enabled,
          open_app_id: f.open_app_id,
          ...(f.open_app_secret ? { open_app_secret: f.open_app_secret } : {}),
          mp_enabled: f.mp_enabled,
          mp_app_id: f.mp_app_id,
          ...(f.mp_app_secret ? { mp_app_secret: f.mp_app_secret } : {}),
          scopes: f.scopes,
        }
      } else if (key === 'oidc') {
        oauthProviders[key] = {
          mode: 'custom',
          client_id: f.client_id,
          ...(f.client_secret ? { client_secret: f.client_secret } : {}),
          scopes: f.scopes,
          provider_name: f.provider_name,
          issuer_url: f.issuer_url,
          discovery_url: f.discovery_url,
          authorize_url: f.authorize_url,
          token_url: f.token_url,
          userinfo_url: f.userinfo_url,
          jwks_url: f.jwks_url,
          token_auth_method: f.token_auth_method,
          use_pkce: f.use_pkce,
          validate_id_token: f.validate_id_token,
          allowed_signing_algs: f.allowed_signing_algs,
          clock_skew_seconds: Number(f.clock_skew_seconds || 0),
          require_email_verified: f.require_email_verified,
          userinfo_email_path: f.userinfo_email_path,
          userinfo_id_path: f.userinfo_id_path,
          userinfo_username_path: f.userinfo_username_path,
        }
      } else {
        oauthProviders[key] = {
          mode: 'custom',
          client_id: f.client_id,
          ...(f.client_secret ? { client_secret: f.client_secret } : {}),
          scopes: f.scopes,
          ...(key === 'linuxdo' && f.token_auth_method ? { token_auth_method: f.token_auth_method } : {}),
          ...(key === 'dingtalk'
            ? {
                corp_restriction_policy: f.corp_restriction_policy,
                internal_corp_id: f.internal_corp_id,
              }
            : {}),
        }
      }
    }

    const updated = await subsiteAdminAPI.updateSecurityOAuth({
      oauth_providers: oauthProviders,
    })
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.oauth.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecurityOAuth.value = false
  }
}

async function handleSaveSecuritySMTP() {
  savingSecuritySMTP.value = true
  try {
    const isCloudflare = smtpForm.smtp_provider === 'cloudflare'
    const updated = await subsiteAdminAPI.updateSecuritySMTP(
      isCloudflare
        ? {
            smtp_mode: smtpForm.smtp_mode,
            smtp_provider: 'cloudflare',
            smtp_cloudflare_account_id: smtpForm.smtp_cloudflare_account_id,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            ...(smtpForm.cloudflare_api_token ? { smtp_password: smtpForm.cloudflare_api_token } : {}),
          }
        : {
            smtp_mode: smtpForm.smtp_mode,
            smtp_provider: 'smtp',
            smtp_host: smtpForm.smtp_host,
            smtp_port: Number(smtpForm.smtp_port || 587),
            smtp_username: smtpForm.smtp_username,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            smtp_use_tls: smtpForm.smtp_use_tls,
            ...(smtpForm.smtp_password ? { smtp_password: smtpForm.smtp_password } : {}),
          },
    )
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.smtp.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecuritySMTP.value = false
  }
}

async function handleTestSecuritySMTP() {
  testingSecuritySMTP.value = true
  try {
    const isCloudflare = smtpForm.smtp_provider === 'cloudflare'
    await subsiteAdminAPI.testSecuritySMTP(
      isCloudflare
        ? {
            smtp_provider: 'cloudflare',
            smtp_cloudflare_account_id: smtpForm.smtp_cloudflare_account_id,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            ...(smtpForm.cloudflare_api_token ? { smtp_password: smtpForm.cloudflare_api_token } : {}),
            ...(smtpForm.test_email ? { to_email: smtpForm.test_email } : {}),
          }
        : {
            smtp_provider: 'smtp',
            smtp_host: smtpForm.smtp_host,
            smtp_port: Number(smtpForm.smtp_port || 587),
            smtp_username: smtpForm.smtp_username,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            smtp_use_tls: smtpForm.smtp_use_tls,
            ...(smtpForm.smtp_password ? { smtp_password: smtpForm.smtp_password } : {}),
            ...(smtpForm.test_email ? { to_email: smtpForm.test_email } : {}),
          },
    )
    appStore.showSuccess(t('subsiteAdmin.security.smtp.testSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    testingSecuritySMTP.value = false
  }
}

function copyOAuthCallbackUrl(url: string) {
  if (!url) return
  void copyToClipboard(url, t('subsiteAdmin.security.oauth.copyCallbackSuccess'))
}

// ==================== Batch Selections & Usage Drilldown ====================
const announcementSelection = useTableSelection({
  rows: announcements,
  getId: (row) => row.id,
})
const batchRunningAnnouncements = ref(false)
const pendingAnnouncementBatchAction = ref<'enable' | 'disable' | 'delete' | null>(null)

const announcementBatchConfirmTitle = computed(() => {
  if (pendingAnnouncementBatchAction.value === 'enable') return t('subsiteAdmin.batch.confirmEnableTitle')
  if (pendingAnnouncementBatchAction.value === 'disable') return t('subsiteAdmin.batch.confirmDisableTitle')
  return t('subsiteAdmin.batch.confirmDeleteTitle')
})
const announcementBatchConfirmMessage = computed(() => {
  const count = announcementSelection.selectedCount.value
  if (pendingAnnouncementBatchAction.value === 'enable') return t('subsiteAdmin.batch.confirmEnableMessage', { count })
  if (pendingAnnouncementBatchAction.value === 'disable') return t('subsiteAdmin.batch.confirmDisableMessage', { count })
  return t('subsiteAdmin.batch.confirmDeleteMessage', { count })
})

function requestAnnouncementBatch(action: 'enable' | 'disable' | 'delete') {
  if (isSubsiteReadOnly.value || announcementSelection.selectedCount.value === 0) return
  pendingAnnouncementBatchAction.value = action
}

async function confirmAnnouncementBatch() {
  const action = pendingAnnouncementBatchAction.value
  pendingAnnouncementBatchAction.value = null
  if (!action || isSubsiteReadOnly.value || announcementSelection.selectedCount.value === 0) return
  batchRunningAnnouncements.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAnnouncements({
      ids: announcementSelection.selectedIds.value,
      action,
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) announcementSelection.removeMany(res.success_ids)
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningAnnouncements.value = false
  }
}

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
  usersBatchDisableReason.value = ''
  usersBatchDisableDialogOpen.value = true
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

async function openUsersBatchGroupsDialog() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  await Promise.all([
    !groupsLoaded.value ? loadGroups() : Promise.resolve(),
    loadAssignableGroups(true),
  ])
  usersBatchAllowedGroups.value = []
  usersBatchGroupsDialogOpen.value = true
}

async function confirmUsersBatchAllowedGroups() {
  if (isSubsiteReadOnly.value || userSelection.selectedCount.value === 0) return
  batchRunningUsers.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateUsers({
      ids: userSelection.selectedIds.value,
      action: 'set_allowed_groups',
      allowed_groups: [...usersBatchAllowedGroups.value],
    })
    usersBatchGroupsDialogOpen.value = false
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
    settled.forEach((outcome, idx) => {
      const keyId = targetIds[idx]
      if (outcome.status === 'fulfilled') {
        successIds.push(keyId)
        const keyRow = managingUserKeys.value.find((k) => k.id === keyId)
        if (keyRow) keyRow.status = 'disabled'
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
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningUserKeys.value = false
  }
}

const ticketSelection = useTableSelection({
  rows: tickets,
  getId: (row) => row.id,
})
const batchRunningTickets = ref(false)
const pendingTicketsBatchAction = ref<'resolve' | 'close' | null>(null)

function requestTicketsBatch(action: 'resolve' | 'close') {
  if (isSubsiteReadOnly.value || ticketSelection.selectedCount.value === 0) return
  pendingTicketsBatchAction.value = action
}

async function confirmTicketsBatch() {
  const action = pendingTicketsBatchAction.value
  pendingTicketsBatchAction.value = null
  if (!action || isSubsiteReadOnly.value || ticketSelection.selectedCount.value === 0) return
  batchRunningTickets.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateTickets({
      ids: ticketSelection.selectedIds.value,
      action,
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) ticketSelection.removeMany(res.success_ids)
    await Promise.all([loadTickets(), loadOverview()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningTickets.value = false
  }
}

const redeemCodeSelection = useTableSelection({
  rows: redeemCodes,
  getId: (row) => row.id,
})
const batchRunningRedeemCodes = ref(false)
const batchRevokeRedeemConfirmOpen = ref(false)

async function confirmBatchRevokeRedeemCodes() {
  batchRevokeRedeemConfirmOpen.value = false
  if (isSubsiteReadOnly.value || redeemCodeSelection.selectedCount.value === 0) return
  batchRunningRedeemCodes.value = true
  try {
    const res = await subsiteAdminAPI.batchRevokeRedeemCodes(redeemCodeSelection.selectedIds.value)
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) redeemCodeSelection.removeMany(res.success_ids)
    await Promise.all([loadRedeemCodes(), loadOverview()])
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningRedeemCodes.value = false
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
async function loadOverview() {
  loadError.value = ''
  notOwnerError.value = false
  try {
    const data = await subsiteAdminAPI.getOverview()
    overview.value = data
    erroredCountSource.value = 'overview'
    if (data.cname_target) domainCnameTarget.value = data.cname_target
    if (data.subsite?.id) hydrateOnboardingFlags(data.subsite.id)
  } catch (error) {
    const code = extractApiErrorCode(error)
    if (code === 'SUBSITE_NOT_OWNER') {
      notOwnerError.value = true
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
    if (activeTab.value === 'overview') await loadOverview()
    else if (activeTab.value === 'domains') await loadDomains()
    else if (activeTab.value === 'brand') await loadBrandAndAnnouncements()
    else if (activeTab.value === 'pricing') await loadGroups()
    else if (activeTab.value === 'selfOperated') await selfOperatedPanelRef.value?.refresh()
    else if (activeTab.value === 'affiliate') await affiliatePanelRef.value?.refresh()
    else if (activeTab.value === 'users') await loadUsers()
    else if (activeTab.value === 'usage') await usagePanelRef.value?.reload()
    else if (activeTab.value === 'tickets') await loadTickets()
    else if (activeTab.value === 'finance') {
      if (financeSubtab.value === 'bonusCodes') await bonusCodesPanelRef.value?.refresh()
      else if (financeSubtab.value === 'orders') await ordersPanelRef.value?.refresh()
      else await switchFinanceSubtab(financeSubtab.value)
    }
    else if (activeTab.value === 'security') await loadSecurityConfig()
  } finally {
    refreshingCurrentTab.value = false
  }
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

watch(activeTab, (tab) => {
  void nextTick(() => {
    const activeEl = tabsScrollRef.value?.querySelector?.<HTMLElement>('[role="tab"][aria-selected="true"]')
    activeEl?.scrollIntoView?.({ behavior: 'smooth', inline: 'center', block: 'nearest' })
  })
  if (!overview.value) return
  if (tab === 'domains' && !domainsLoaded.value && !domainsLoading.value) void loadDomains()
  else if (tab === 'brand' && !brandLoaded.value) void loadBrandAndAnnouncements()
  else if (tab === 'pricing' && !groupsLoaded.value) void loadGroups()
  else if (tab === 'selfOperated') void selfOperatedPanelRef.value?.ensureLoaded()
  else if (tab === 'affiliate') void affiliatePanelRef.value?.ensureLoaded()
  else if (tab === 'users' && !usersLoaded.value) void loadUsers()
  else if (tab === 'usage') {
    if (!usageTabMounted.value) usageTabMounted.value = true
  }
  else if (tab === 'tickets' && !ticketsLoaded.value) void loadTickets()
  else if (tab === 'finance') void switchFinanceSubtab(financeSubtab.value)
  else if (tab === 'security' && !securityLoaded.value) void loadSecurityConfig()
})

onMounted(() => {
  void loadOverview()
})

onUnmounted(() => {
  closeTicketLightbox()
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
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
</style>

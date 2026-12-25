<template>
  <AppLayout>
    <div class="mx-auto w-full max-w-[1440px] min-w-0 space-y-5">
      <AdminPageHeader
        :title="t('nav.upstreamMonitor')"
        :description="text(
          '查看上游余额、估算消费、探测健康、告警与站点管理。',
          'Upstream balances, estimated spend, probe health, alerts, and sites.'
        )"
      >
        <template #actions>
          <span
            v-if="overview?.last_sample_at"
            class="mr-auto inline-flex items-center gap-1.5 whitespace-nowrap text-xs tabular-nums text-muted sm:mr-0"
            :title="formatUpstreamTime(overview.last_sample_at)"
          >
            <UIcon name="i-kubai-clock" class="size-3.5 shrink-0 text-dimmed" aria-hidden="true" />
            <span>{{ tr('admin.upstreamMonitor.lastSamplePrefix', '最后采样', 'Last sample') }} {{ formatUpstreamRelativeTime(overview.last_sample_at, isZh) }}</span>
          </span>
          <UButton
            icon="i-kubai-rotate-cw"
            color="neutral"
            variant="outline"
            :label="text('刷新', 'Refresh')"
            :loading="refreshing"
            class="max-sm:min-h-11 pointer-coarse:min-h-11"
            @click="() => handleGlobalRefresh()"
          />
          <UDropdownMenu :items="headerMoreItems" :content="{ align: 'end' }">
            <UButton
              icon="i-kubai-more-horizontal"
              color="neutral"
              variant="outline"
              square
              :loading="exporting || sampling"
              :aria-label="tr('admin.upstreamMonitor.moreActions', '更多操作', 'More actions')"
              :title="tr('admin.upstreamMonitor.moreActions', '更多操作', 'More actions')"
              class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
              data-test="header-more-menu"
            />
          </UDropdownMenu>
        </template>
      </AdminPageHeader>

      <!-- Single-layer underline workspace tabs (visually lighter than OperationsAreaNav pills above) -->
      <div class="border-b border-default">
        <nav
          class="-mb-px flex w-fit max-w-full items-center gap-1 overflow-x-auto overflow-y-hidden scrollbar-hide"
          :aria-label="t('nav.upstreamMonitor')"
          role="tablist"
        >
          <button
            v-for="option in tabOptions"
            :key="option.value"
            type="button"
            role="tab"
            :aria-selected="activeTab === option.value"
            :data-test="`workspace-tab-${option.value}`"
            class="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-primary max-sm:min-h-11 pointer-coarse:min-h-11"
            :class="activeTab === option.value
              ? 'border-primary text-highlighted'
              : 'border-transparent text-muted hover:border-accented hover:text-highlighted'"
            @click="() => setActiveTab(option.value)"
          >
            <span>{{ option.label }}</span>
            <span
              v-if="option.count !== null && option.count !== undefined"
              class="inline-flex min-w-5 items-center justify-center rounded-full px-1.5 py-0.5 text-[11px] font-medium leading-none tabular-nums"
              :class="activeTab === option.value
                ? 'bg-primary/12 text-primary'
                : 'bg-elevated text-muted'"
            >
              {{ option.count }}
            </span>
          </button>
        </nav>
      </div>

      <UAlert
        v-if="error"
        role="alert"
        color="error"
        variant="subtle"
        icon="i-kubai-circle-alert"
        :title="error"
        close
        @update:open="error = $event ? error : ''"
      />
      <UAlert
        v-if="notice"
        role="status"
        color="success"
        variant="subtle"
        icon="i-kubai-circle-check"
        :title="notice"
        close
        @update:open="notice = $event ? notice : ''"
      />

      <!-- TAB 1: Overview Cockpit -->
      <div v-show="activeTab === 'overview'" class="space-y-5">
        <!-- Row 1: 4 Uniform-Height Clickable KPI Cards -->
        <section
          class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4"
          :aria-label="text('上游概览', 'Upstream overview')"
          :aria-busy="showOverviewSkeleton"
        >
          <!-- KPI 1: Effective balance -->
          <div
            role="button"
            tabindex="0"
            data-test="kpi-balance"
            class="group flex min-h-[124px] cursor-pointer flex-col justify-between rounded-xl border border-default bg-default p-4 text-left transition-colors duration-150 hover:border-primary/45 hover:bg-muted/35 active:scale-[0.99] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
            @click="() => openAccountsWithFilter({ hasBalance: true })"
            @keydown.enter="() => openAccountsWithFilter({ hasBalance: true })"
            @keydown.space.prevent="() => openAccountsWithFilter({ hasBalance: true })"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 items-center gap-1">
                <span class="truncate text-xs font-medium text-muted">{{ tr('admin.upstreamMonitor.kpi.effectiveBalance', '上游有效总余额', 'Effective upstream balance') }}</span>
                <span @click.stop>
                  <HelpTooltip
                    trigger="auto"
                    :content="balanceTooltipText"
                    :aria-label="tr('admin.upstreamMonitor.kpi.effectiveBalance', '上游有效总余额', 'Effective upstream balance')"
                  />
                </span>
              </div>
              <div
                class="inline-flex shrink-0 items-center gap-0.5 rounded-md border border-default bg-muted/70 p-0.5 dark:bg-elevated/50"
                role="group"
                :aria-label="tr('admin.upstreamMonitor.dedupModeLabel', '余额汇总口径', 'Balance aggregation mode')"
                @click.stop
                @keydown.stop
              >
                <button
                  v-for="opt in dedupModeOptions"
                  :key="opt.value"
                  type="button"
                  :data-test="`dedup-mode-${opt.value}`"
                  :aria-pressed="dedupMode === opt.value"
                  class="rounded px-1.5 py-0.5 text-[11px] font-medium leading-tight transition-colors focus-visible:outline-2 focus-visible:outline-primary"
                  :class="dedupMode === opt.value
                    ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default dark:bg-elevated'
                    : 'text-muted hover:text-highlighted'"
                  @click.stop="() => changeDedupMode(opt.value)"
                >
                  {{ opt.label }}
                </button>
              </div>
            </div>
            <div class="my-2 min-w-0 space-y-0.5">
              <template v-if="showOverviewSkeleton">
                <USkeleton class="h-7 w-28 rounded-md" />
              </template>
              <template v-else-if="overview?.currencies?.length">
                <p
                  v-for="currency in overview.currencies.slice(0, 2)"
                  :key="currency.unit"
                  class="break-words text-xl font-semibold leading-tight tracking-[-0.02em] tabular-nums text-highlighted sm:text-2xl"
                >
                  {{ formatUpstreamMoney(currency.total, currency.unit) }}
                </p>
              </template>
              <p v-else class="text-2xl font-semibold tabular-nums text-muted">—</p>
            </div>
            <p class="truncate text-xs tabular-nums text-muted">
              {{ walletShortSummary }}
            </p>
          </div>

          <!-- KPI 2: Spend today (with 7d / 30d secondary) -->
          <div
            role="button"
            tabindex="0"
            data-test="kpi-spend"
            class="group flex min-h-[124px] cursor-pointer flex-col justify-between rounded-xl border border-default bg-default p-4 text-left transition-colors duration-150 hover:border-primary/45 hover:bg-muted/35 active:scale-[0.99] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
            @click="() => scrollToSection(trendSectionRef)"
            @keydown.enter="() => scrollToSection(trendSectionRef)"
            @keydown.space.prevent="() => scrollToSection(trendSectionRef)"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="truncate text-xs font-medium text-muted">{{ tr('admin.upstreamMonitor.kpi.spendToday', '今日估算消费', 'Estimated spend today') }}</span>
              <span class="inline-flex size-7 shrink-0 items-center justify-center rounded-lg bg-warning/10 text-warning">
                <UIcon name="i-kubai-currency-dollar" class="size-4" aria-hidden="true" />
              </span>
            </div>
            <div class="my-2 min-w-0 space-y-0.5">
              <template v-if="showOverviewSkeleton">
                <USkeleton class="h-7 w-24 rounded-md" />
              </template>
              <template v-else-if="primarySpend">
                <p class="break-words text-xl font-semibold leading-tight tracking-[-0.02em] tabular-nums text-highlighted sm:text-2xl">
                  {{ formatUpstreamMoney(primarySpend.today, primarySpend.unit) }}
                </p>
              </template>
              <p v-else class="text-2xl font-semibold tabular-nums text-muted">—</p>
            </div>
            <p class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs tabular-nums text-muted">
              <template v-if="primarySpend">
                <span>{{ tr('admin.upstreamMonitor.kpi.spend7d', '7d', '7d') }} {{ formatUpstreamMoney(primarySpend.last_7_days, primarySpend.unit) }}</span>
                <span class="text-dimmed">·</span>
                <span>{{ tr('admin.upstreamMonitor.kpi.spend30d', '30d', '30d') }} {{ formatUpstreamMoney(primarySpend.last_30_days, primarySpend.unit) }}</span>
              </template>
              <span v-else>{{ tr('admin.upstreamMonitor.kpi.spendExcluded', '按余额下降推算，不含充值', 'Derived from balance drops, top-ups excluded') }}</span>
            </p>
          </div>

          <!-- KPI 3: Probe health (unsupported excluded from fault rate denominator) -->
          <div
            data-test="kpi-health"
            class="flex min-h-[124px] flex-col justify-between rounded-xl border border-default bg-default p-4 text-left transition-colors duration-150 hover:border-accented dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 items-center gap-1">
                <span class="truncate text-xs font-medium text-muted">{{ tr('admin.upstreamMonitor.kpi.probeHealth', '探测健康度', 'Probe health') }}</span>
                <HelpTooltip
                  trigger="auto"
                  :content="tr('admin.upstreamMonitor.kpi.testableHint', '分母仅含可探测账号，不支持探测的 {count} 个账号不计入故障率', 'Denominator covers probeable accounts only; {count} unsupported accounts are excluded from fault rate', { count: overview?.unsupported ?? 0 })"
                  :aria-label="tr('admin.upstreamMonitor.kpi.probeHealth', '探测健康度', 'Probe health')"
                />
              </div>
              <span class="inline-flex size-7 shrink-0 items-center justify-center rounded-lg" :class="healthBadgeBgClass">
                <UIcon name="i-kubai-activity" class="size-4" aria-hidden="true" />
              </span>
            </div>
            <div class="my-2 flex flex-wrap items-baseline gap-2">
              <template v-if="showOverviewSkeleton">
                <USkeleton class="h-7 w-20 rounded-md" />
              </template>
              <template v-else>
                <p class="text-xl font-semibold leading-tight tracking-[-0.02em] tabular-nums sm:text-2xl" :class="healthValueClass">
                  {{ healthStats.rateLabel }}
                </p>
                <span class="text-xs tabular-nums text-muted">
                  {{ healthStats.healthy }} / {{ healthStats.testable }}
                </span>
              </template>
            </div>
            <div class="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs tabular-nums text-muted">
              <button
                type="button"
                class="rounded px-1 -mx-1 transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
                :class="healthStats.failed > 0 ? 'font-medium text-error' : 'text-muted'"
                @click="() => openAccountsWithFilter({ status: 'failed' })"
              >
                {{ tr('admin.upstreamMonitor.failedShort', '失败', 'Failed') }} {{ healthStats.failed }}
              </button>
              <span class="text-dimmed">·</span>
              <button
                type="button"
                class="rounded px-1 -mx-1 transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
                :class="healthStats.stale > 0 ? 'font-medium text-warning' : 'text-muted'"
                @click="() => openAccountsWithFilter({ status: 'stale' })"
              >
                {{ tr('admin.upstreamMonitor.staleShort', '过期', 'Stale') }} {{ healthStats.stale }}
              </button>
              <span class="text-dimmed">·</span>
              <button
                type="button"
                class="rounded px-1 -mx-1 transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
                @click="() => openAccountsWithFilter({ status: healthStats.pending > 0 ? 'pending' : 'unknown' })"
              >
                {{ tr('admin.upstreamMonitor.pendingShort', '待探测', 'Pending') }} {{ healthStats.pending + healthStats.unknown }}
              </button>
              <span class="text-dimmed">·</span>
              <button
                type="button"
                class="rounded px-1 -mx-1 text-dimmed transition-colors hover:bg-muted hover:text-default focus-visible:outline-2 focus-visible:outline-primary"
                @click="() => openAccountsWithFilter({ status: 'unsupported' })"
              >
                {{ tr('admin.upstreamMonitor.unsupportedShort', '不支持', 'Unsupported') }} {{ healthStats.unsupported }}
              </button>
            </div>
          </div>

          <!-- KPI 4: Open alerts (unified 90d window) -->
          <div
            role="button"
            tabindex="0"
            data-test="kpi-alerts"
            class="group flex min-h-[124px] cursor-pointer flex-col justify-between rounded-xl border border-default bg-default p-4 text-left transition-colors duration-150 hover:border-primary/45 hover:bg-muted/35 active:scale-[0.99] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
            @click="() => scrollToSection(alertsSectionRef)"
            @keydown.enter="() => scrollToSection(alertsSectionRef)"
            @keydown.space.prevent="() => scrollToSection(alertsSectionRef)"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="truncate text-xs font-medium text-muted">{{ tr('admin.upstreamMonitor.kpi.openAlerts', '待处理告警', 'Open alerts') }}</span>
              <span
                class="inline-flex size-7 shrink-0 items-center justify-center rounded-lg"
                :class="openAlertsCount > 0 ? 'bg-warning/12 text-warning' : 'bg-success/10 text-success'"
              >
                <UIcon name="i-kubai-bell-ring" class="size-4" aria-hidden="true" />
              </span>
            </div>
            <div class="my-2 flex flex-wrap items-baseline gap-2">
              <template v-if="showOverviewSkeleton">
                <USkeleton class="h-7 w-16 rounded-md" />
              </template>
              <template v-else>
                <p
                  class="text-xl font-semibold leading-tight tracking-[-0.02em] tabular-nums sm:text-2xl"
                  :class="openAlertsCount > 0 ? 'text-warning' : 'text-highlighted'"
                >
                  {{ openAlertsCount }}
                </p>
                <span class="text-xs text-muted">{{ tr('admin.upstreamMonitor.kpi.alertsWindowHint', '近 {days} 天未处理', 'Open in last {days} days', { days: ALERT_WINDOW_DAYS }) }}</span>
              </template>
            </div>
            <p class="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs tabular-nums text-muted">
              <span>{{ tr('admin.upstreamMonitor.kpi.alertBalanceGroup', '低余额·归零', 'Low/depleted') }} {{ alertBreakdown.balance }}</span>
              <span class="text-dimmed">·</span>
              <span>{{ tr('admin.upstreamMonitor.kpi.alertQuotaGroup', '额度·到期', 'Quota/expiry') }} {{ alertBreakdown.quota }}</span>
              <span class="text-dimmed">·</span>
              <span>{{ tr('admin.upstreamMonitor.kpi.alertRateGroup', '倍率跳变', 'Rate jumps') }} {{ alertBreakdown.rate }}</span>
            </p>
          </div>
        </section>

        <!-- Row 2: Full-width Interactive Dual-Axis Trend Chart -->
        <section
          ref="trendSectionRef"
          class="rounded-xl border border-default bg-default p-4 sm:p-5 dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
        >
          <div class="mb-4 flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0">
              <h2 class="text-sm font-semibold text-highlighted">{{ text('余额与消费趋势', 'Balance and spend trend') }}</h2>
              <p class="mt-0.5 text-xs text-muted">
                {{ text('左轴为每日余额收盘折线，右轴为当日估算消费柱状图（按北京时间汇总）。', 'Left axis shows daily closing balance; right axis shows estimated daily spend (Beijing calendar).') }}
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <div
                v-if="trendUnits.length > 1"
                class="inline-flex items-center gap-0.5 rounded-lg border border-default bg-muted/70 p-0.5 dark:bg-elevated/50"
                role="group"
                :aria-label="text('币种', 'Currency')"
              >
                <button
                  v-for="unit in trendUnits"
                  :key="unit"
                  type="button"
                  class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors max-sm:min-h-10 pointer-coarse:min-h-10"
                  :class="trendUnit === unit
                    ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default dark:bg-elevated'
                    : 'text-muted hover:text-highlighted'"
                  @click="trendUnit = unit"
                >
                  {{ unit || 'USD' }}
                </button>
              </div>
              <div
                class="inline-flex items-center gap-0.5 rounded-lg border border-default bg-muted/70 p-0.5 dark:bg-elevated/50"
                role="group"
                :aria-label="text('周期', 'Period')"
              >
                <button
                  v-for="option in trendDayOptions"
                  :key="option"
                  type="button"
                  class="rounded-md px-2.5 py-1 text-xs font-medium tabular-nums transition-colors max-sm:min-h-10 pointer-coarse:min-h-10"
                  :class="trendDays === option
                    ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default dark:bg-elevated'
                    : 'text-muted hover:text-highlighted'"
                  @click="() => changeTrendDays(option)"
                >
                  {{ option }}d
                </button>
              </div>
            </div>
          </div>

          <UpstreamTrendChart
            mode="trend"
            :trend-points="trendPoints"
            :unit="trendUnit || 'USD'"
            :is-zh="isZh"
            :empty-text="text('暂无汇总趋势数据，后台每 5 分钟会自动采样累积。', 'No trend rollup yet. Background sampling runs every 5 minutes.')"
            :aria-label="text('余额与消费趋势图', 'Balance and spend trend chart')"
          />
        </section>

        <!-- Row 3: Actionable 2-Column Workbench -->
        <div class="grid grid-cols-1 gap-4 xl:grid-cols-12">
          <!-- Left (5 cols): Actionable Unhealthy Accounts (strictly NO unsupported) -->
          <section
            class="flex flex-col rounded-xl border border-default bg-default xl:col-span-5 dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
            data-test="attention-workbench"
          >
            <div class="flex flex-wrap items-start justify-between gap-2 border-b border-default px-4 py-3.5">
              <div class="min-w-0">
                <h2 class="text-sm font-semibold text-highlighted">{{ tr('admin.upstreamMonitor.attention.title', '异常账号优先处理', 'Actionable accounts') }}</h2>
                <p class="mt-0.5 text-xs text-muted">{{ tr('admin.upstreamMonitor.attention.subtitle', '仅列需人工处理的失败、过期与待探测账号（不含不支持）', 'Only failed, stale, and pending accounts (unsupported excluded)') }}</p>
              </div>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-kubai-rotate-cw"
                :loading="batchProbing"
                :disabled="!actionableAccounts.length"
                :label="tr('admin.upstreamMonitor.attention.probeAll', '一键复测', 'Re-probe all')"
                class="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
                data-test="probe-unhealthy-btn"
                @click="() => probeAllUnhealthy()"
              />
            </div>

            <div class="flex items-center gap-1 overflow-x-auto overflow-y-hidden scrollbar-hide border-b border-default/70 px-3 py-2">
              <button
                v-for="filterOpt in attentionTabOptions"
                :key="filterOpt.value"
                type="button"
                class="inline-flex shrink-0 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors max-sm:min-h-9"
                :class="attentionFilter === filterOpt.value
                  ? 'bg-elevated text-highlighted'
                  : 'text-muted hover:bg-muted/60 hover:text-highlighted'"
                @click="() => { attentionFilter = filterOpt.value; attentionExpanded = false }"
              >
                <span>{{ filterOpt.label }}</span>
                <span class="tabular-nums text-dimmed">{{ filterOpt.count }}</span>
              </button>
            </div>

            <div v-if="visibleAttentionAccounts.length" class="divide-y divide-default">
              <div
                v-for="item in visibleAttentionAccounts"
                :key="item.account_id"
                class="flex items-center justify-between gap-3 px-4 py-2.5 transition-colors hover:bg-muted/35"
              >
                <button
                  type="button"
                  class="min-w-0 flex-1 text-left focus-visible:outline-2 focus-visible:outline-primary"
                  @click="() => openDetail(item)"
                >
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="truncate text-sm font-medium text-highlighted">{{ item.name }}</span>
                    <UBadge :color="statusColor(item.balance_status)" variant="subtle" size="xs">
                      {{ statusLabel(item.balance_status) }}
                    </UBadge>
                    <UBadge v-if="item.upstream_kind" :color="kindColor(item.upstream_kind)" variant="outline" size="xs">
                      {{ kindLabel(item.upstream_kind) }}
                    </UBadge>
                  </div>
                  <p
                    v-if="item.balance_error"
                    class="mt-0.5 truncate text-xs text-error"
                    :title="item.balance_error"
                  >
                    {{ item.balance_error }}
                  </p>
                  <p class="mt-0.5 text-xs tabular-nums text-muted">
                    <span v-if="item.balance_status === 'failed' && item.balance !== null">
                      {{ tr('admin.upstreamMonitor.attention.previousSnapshot', '上次快照', 'Last snapshot') }} {{ formatUpstreamMoney(item.balance, item.unit) }} ·
                    </span>
                    <span v-else-if="item.balance !== null">
                      {{ formatUpstreamMoney(item.balance, item.unit) }} ·
                    </span>
                    <span>{{ formatUpstreamRelativeTime(item.balance_read_at || item.last_sampled_at, isZh) }}</span>
                  </p>
                </button>
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-scan-search"
                  :loading="probingIds.has(item.account_id)"
                  :label="tr('admin.upstreamMonitor.attention.probeOne', '复测', 'Re-probe')"
                  class="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
                  @click="() => probeAccount(item)"
                />
              </div>
            </div>
            <div v-else class="flex flex-1 flex-col items-center justify-center gap-1.5 px-4 py-8 text-center">
              <span class="inline-flex size-8 items-center justify-center rounded-lg bg-success/10 text-success">
                <UIcon name="i-kubai-circle-check" class="size-4" aria-hidden="true" />
              </span>
              <p class="text-sm text-muted">{{ tr('admin.upstreamMonitor.attention.empty', '所有可探测账号状态正常', 'All probeable accounts look healthy') }}</p>
            </div>

            <div v-if="filteredAttentionAccounts.length > 6" class="border-t border-default px-4 py-2 text-center">
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                :label="attentionExpanded
                  ? tr('admin.upstreamMonitor.attention.showLess', '收起', 'Show less')
                  : tr('admin.upstreamMonitor.attention.showMore', '展开全部（{count}）', 'Show all ({count})', { count: filteredAttentionAccounts.length })"
                @click="attentionExpanded = !attentionExpanded"
              />
            </div>
          </section>

          <!-- Right (7 cols): Alerts Workbench (unified 90d + kind filter + batch ack) -->
          <section
            ref="alertsSectionRef"
            class="flex flex-col rounded-xl border border-default bg-default xl:col-span-7 dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]"
            data-test="alerts-workbench"
          >
            <div class="flex flex-wrap items-start justify-between gap-2 border-b border-default px-4 py-3.5">
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <h2 class="text-sm font-semibold text-highlighted">{{ tr('admin.upstreamMonitor.alerts.title', '告警工作台', 'Alerts workbench') }}</h2>
                  <UBadge :color="alertTotal > 0 && alertStatus === 'open' ? 'warning' : 'neutral'" variant="subtle" size="xs" class="tabular-nums">
                    {{ alertTotal }}
                  </UBadge>
                </div>
                <p class="mt-0.5 text-xs text-muted">{{ tr('admin.upstreamMonitor.alerts.subtitle', '近 90 天口径与顶部指标一致；同账号同类型 6 小时内合并一条', 'Matches the 90-day open KPI above; deduplicated per account & kind every 6h') }}</p>
              </div>
              <div class="flex flex-wrap items-center gap-1.5">
                <UButton
                  v-if="alertStatus === 'open' && alertBreakdown.rate > 0"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-sparkles"
                  :loading="batchAcking"
                  :label="tr('admin.upstreamMonitor.alerts.clearRateJumps', '清理倍率跳变', 'Clear rate jumps')"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  data-test="clear-rate-jumps-btn"
                  @click="() => openBatchAckConfirm('rate_jump')"
                />
                <UButton
                  v-if="alertStatus === 'open' && alertTotal > 0"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-kubai-check-check"
                  :loading="batchAcking"
                  :label="tr('admin.upstreamMonitor.alerts.ackAllVisible', '批量已读', 'Mark all read')"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  data-test="ack-batch-btn"
                  @click="() => openBatchAckConfirm('current')"
                />
              </div>
            </div>

            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default/70 px-3 py-2">
              <div class="flex flex-wrap items-center gap-1" role="group" :aria-label="text('告警类型', 'Alert kind')">
                <button
                  v-for="opt in alertKindOptions"
                  :key="opt.value"
                  type="button"
                  class="rounded-md px-2 py-1 text-xs font-medium transition-colors max-sm:min-h-9"
                  :class="alertKindFilter === opt.value
                    ? 'bg-elevated text-highlighted'
                    : 'text-muted hover:bg-muted/60 hover:text-highlighted'"
                  @click="() => { alertKindFilter = opt.value; alertPage = 1; void loadAlerts(1) }"
                >
                  {{ opt.label }}
                </button>
              </div>
              <Select
                v-model="alertStatus"
                :options="alertStatusOptions"
                :searchable="false"
                size="sm"
                class="min-w-28"
                :aria-label="text('告警状态', 'Alert status')"
              />
            </div>

            <div v-if="alerts.length" class="divide-y divide-default">
              <div
                v-for="alert in alerts"
                :key="alert.id"
                class="flex flex-wrap items-start justify-between gap-2.5 px-4 py-2.5 transition-opacity duration-150 hover:bg-muted/35"
                :class="ackingIds.has(alert.id) ? 'opacity-45' : 'opacity-100'"
              >
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-1.5 text-sm">
                    <UBadge :color="alert.level === 'critical' ? 'error' : 'warning'" variant="subtle" size="xs">
                      {{ alertKindLabel(alert.kind) }}
                    </UBadge>
                    <span class="truncate font-medium text-highlighted">{{ alert.name || `#${alert.account_id}` }}</span>
                    <span class="text-xs tabular-nums text-dimmed">{{ formatUpstreamRelativeTime(alert.created_at, isZh) }}</span>
                  </div>
                  <p class="mt-0.5 break-words text-xs leading-5 text-muted">{{ alert.message }}</p>
                </div>
                <div class="flex shrink-0 items-center gap-1.5">
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    icon="i-kubai-crosshair"
                    :label="tr('admin.upstreamMonitor.alerts.locateAccount', '定位账号', 'Locate')"
                    class="max-sm:min-h-11 pointer-coarse:min-h-11"
                    data-test="locate-alert-account"
                    @click="() => openAlertAccount(alert)"
                  />
                  <UBadge v-if="alert.acked_at" color="neutral" variant="subtle" size="xs">
                    {{ tr('admin.upstreamMonitor.alerts.acked', '已读', 'Read') }}
                  </UBadge>
                  <UButton
                    v-else
                    size="xs"
                    color="neutral"
                    variant="outline"
                    icon="i-kubai-check"
                    :loading="ackingIds.has(alert.id)"
                    :label="tr('admin.upstreamMonitor.alerts.dismiss', '忽略', 'Dismiss')"
                    class="max-sm:min-h-11 pointer-coarse:min-h-11"
                    data-test="dismiss-alert-btn"
                    @click="() => acknowledge(alert)"
                  />
                </div>
              </div>
            </div>
            <div v-else class="flex flex-1 items-center justify-center px-4 py-8 text-center text-sm text-muted">
              {{ tr('admin.upstreamMonitor.alerts.empty', '当前筛选下没有告警', 'No alerts match this filter') }}
            </div>

            <div v-if="alertPages > 1" class="flex items-center justify-end gap-2 border-t border-default px-4 py-2 text-xs text-muted">
              <UButton icon="i-kubai-chevron-left" color="neutral" variant="ghost" size="xs" class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11" :disabled="alertPage <= 1" :aria-label="text('上一页', 'Previous page')" @click="() => loadAlerts(alertPage - 1)" />
              <span class="tabular-nums">{{ alertPage }} / {{ alertPages }}</span>
              <UButton icon="i-kubai-chevron-right" color="neutral" variant="ghost" size="xs" class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11" :disabled="alertPage >= alertPages" :aria-label="text('下一页', 'Next page')" @click="() => loadAlerts(alertPage + 1)" />
            </div>
          </section>
        </div>
      </div>

      <!-- TAB 2: Account Details Table (inline toolbar right above table!) -->
      <div v-show="activeTab === 'accounts'" class="space-y-4">
        <div class="flex flex-col gap-3 rounded-xl border border-default bg-default p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2.5">
            <div class="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-1 sm:flex-row sm:flex-wrap sm:items-center">
              <UInput
                v-model="search"
                icon="i-kubai-search"
                class="w-full sm:w-64"
                :placeholder="text('搜索账号名称、备注或 ID', 'Search name, note, or ID')"
                :aria-label="text('搜索账号', 'Search accounts')"
              />
              <div class="grid w-full grid-cols-2 gap-2 sm:contents">
                <Select
                  v-model="platformFilter"
                  :options="platformOptions"
                  :searchable="false"
                  size="sm"
                  class="w-full min-w-0 sm:w-auto sm:min-w-32"
                  :aria-label="text('平台', 'Platform')"
                />
                <Select
                  v-model="sort"
                  :options="sortOptions"
                  :searchable="false"
                  size="sm"
                  class="w-full min-w-0 sm:w-auto sm:min-w-36"
                  :aria-label="text('排序', 'Sort')"
                />
              </div>
            </div>
            <div class="flex w-full flex-wrap items-center justify-end gap-2 sm:w-auto">
              <UButton
                icon="i-kubai-history"
                color="neutral"
                :variant="rateOpen ? 'soft' : 'outline'"
                size="sm"
                :label="text('倍率变动记录', 'Rate history')"
                class="max-sm:min-h-11 pointer-coarse:min-h-11"
                @click="rateOpen = !rateOpen"
              />
              <UButton
                icon="i-kubai-download"
                color="neutral"
                variant="outline"
                size="sm"
                :loading="exporting"
                :label="tr('admin.upstreamMonitor.exportCsv', '导出 CSV', 'Export CSV')"
                class="max-sm:min-h-11 pointer-coarse:min-h-11"
                @click="() => exportCsv()"
              />
            </div>
          </div>
          <!-- Quick status pills -->
          <div class="flex items-center gap-1 overflow-x-auto overflow-y-hidden scrollbar-hide border-t border-default/60 pt-2.5" role="group" :aria-label="text('余额状态', 'Balance status')">
            <button
              v-for="pill in quickStatusPills"
              :key="pill.value"
              type="button"
              class="inline-flex shrink-0 items-center gap-1 rounded-full border px-2.5 py-1 text-xs font-medium transition-colors max-sm:min-h-9"
              :class="isStatusPillActive(pill)
                ? 'border-primary/40 bg-primary/10 text-primary'
                : 'border-default bg-transparent text-muted hover:bg-muted/60 hover:text-highlighted'"
              @click="() => applyQuickStatusPill(pill)"
            >
              <span>{{ pill.label }}</span>
            </button>
          </div>
        </div>

        <!-- Lazy-loaded Rate Change History Panel -->
        <section v-if="rateOpen" class="rounded-xl border border-default bg-default p-4">
          <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 class="text-sm font-semibold text-highlighted">{{ text('倍率变动记录（近 7 天）', 'Rate change history (7d)') }}</h3>
              <p class="text-xs tabular-nums text-muted">{{ text(`共 ${rateTotal} 条`, `${rateTotal} entries`) }}</p>
            </div>
            <div class="flex items-center gap-2">
              <Select
                v-model="rateMinPct"
                :options="rateMinPctOptions"
                :searchable="false"
                size="sm"
                class="min-w-32"
                :aria-label="text('最小变动幅度', 'Minimum move')"
              />
              <UButton icon="i-kubai-x" color="neutral" variant="ghost" size="xs" :aria-label="text('收起', 'Close')" @click="rateOpen = false" />
            </div>
          </div>
          <div class="overflow-x-auto">
            <table class="w-full min-w-[640px] text-sm">
              <thead class="text-left text-xs text-muted">
                <tr class="border-b border-default">
                  <th class="py-2 pr-4 font-medium">{{ text('账号', 'Account') }}</th>
                  <th class="py-2 pr-4 font-medium">{{ text('原倍率', 'Previous') }}</th>
                  <th class="py-2 pr-4 font-medium">{{ text('新倍率', 'New') }}</th>
                  <th class="py-2 pr-4 font-medium">{{ text('幅度', 'Move') }}</th>
                  <th class="py-2 font-medium">{{ text('时间', 'When') }}</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-default">
                <tr v-for="change in rateChanges" :key="change.id">
                  <td class="py-2 pr-4 font-medium text-highlighted">{{ change.name || `#${change.account_id}` }} <span class="text-xs tabular-nums text-muted">#{{ change.account_id }}</span></td>
                  <td class="py-2 pr-4 tabular-nums">× {{ change.old_rate.toFixed(4) }}</td>
                  <td class="py-2 pr-4 tabular-nums" :class="change.new_rate > change.old_rate ? 'text-warning' : 'text-success'">× {{ change.new_rate.toFixed(4) }}</td>
                  <td class="py-2 pr-4 tabular-nums" :class="change.change_pct > 0 ? 'text-warning' : 'text-success'">{{ formatPct(change.change_pct) }}</td>
                  <td class="py-2 text-xs tabular-nums text-muted">{{ formatUpstreamTime(change.changed_at) }}</td>
                </tr>
                <tr v-if="!rateChanges.length">
                  <td colspan="5" class="py-5 text-center text-muted">{{ text('没有符合条件的倍率变动', 'No rate changes match this filter') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-if="ratePages > 1" class="mt-3 flex items-center justify-end gap-2 text-xs text-muted">
            <UButton icon="i-kubai-chevron-left" color="neutral" variant="ghost" size="xs" :disabled="ratePage <= 1" @click="() => loadRateChanges(ratePage - 1)" />
            <span class="tabular-nums">{{ ratePage }} / {{ ratePages }}</span>
            <UButton icon="i-kubai-chevron-right" color="neutral" variant="ghost" size="xs" :disabled="ratePage >= ratePages" @click="() => loadRateChanges(ratePage + 1)" />
          </div>
        </section>

        <!-- Accounts Table (Desktop) + Mobile Card View (390px) -->
        <div class="overflow-hidden rounded-xl border border-default bg-default">
          <!-- Mobile cards (<md) -->
          <div class="divide-y divide-default md:hidden" :aria-busy="showTableSkeleton">
            <template v-if="showTableSkeleton">
              <div v-for="i in 4" :key="`mskel-${i}`" class="space-y-2 p-4">
                <USkeleton class="h-4 w-40 rounded" />
                <USkeleton class="h-6 w-28 rounded" />
                <USkeleton class="h-3 w-52 rounded" />
              </div>
            </template>
            <article v-for="row in rows" :key="`m-${row.account_id}`" class="space-y-2.5 p-4 text-sm">
              <div class="flex items-start justify-between gap-2">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="break-words font-medium text-highlighted">{{ row.name }}</span>
                    <UBadge v-if="row.upstream_kind" :color="kindColor(row.upstream_kind)" variant="subtle" size="xs" data-testid="upstream-monitor-kind-badge">
                      {{ kindLabel(row.upstream_kind) }}
                    </UBadge>
                    <UIcon v-if="row.alert_enabled" name="i-kubai-bell-ring" class="size-3.5 shrink-0 text-warning" />
                  </div>
                  <p class="mt-0.5 text-xs tabular-nums text-muted">#{{ row.account_id }} · {{ row.platform }} · {{ row.type }}</p>
                </div>
                <UBadge :color="statusColor(row.balance_status)" variant="subtle" size="xs" class="shrink-0">
                  {{ statusLabel(row.balance_status) }}
                </UBadge>
              </div>
              <div class="grid grid-cols-2 gap-2 text-xs">
                <div>
                  <p class="text-muted">{{ text('余额', 'Balance') }}</p>
                  <p class="mt-0.5 break-words text-sm font-semibold tabular-nums text-highlighted">
                    {{ primaryBalanceDisplay(row) }}
                  </p>
                  <p v-if="row.upstream_kind === 'newapi' && row.wallet_balance != null && row.balance !== null" class="break-words text-muted tabular-nums">
                    {{ tr('admin.upstreamMonitor.wallet.accountWallet', '账户余额', 'Account balance') }} {{ formatUpstreamMoney(row.wallet_balance, row.unit) }}
                  </p>
                  <p v-else-if="row.wallet_status === 'forbidden'" class="text-warning">
                    {{ tr('admin.upstreamMonitor.wallet.unauthorized', '账户余额未授权', 'Wallet unauthorized') }}
                  </p>
                </div>
                <div>
                  <p class="text-muted">{{ text('倍率', 'Rate') }}</p>
                  <p class="mt-0.5 font-medium tabular-nums text-highlighted">{{ row.rate === null ? '—' : `× ${row.rate.toFixed(4)}` }}</p>
                  <p class="text-muted">{{ formatUpstreamRelativeTime(row.balance_read_at || row.last_sampled_at, isZh) }}</p>
                </div>
              </div>
              <div v-if="row.usage" class="rounded-lg bg-muted/45 px-2.5 py-1.5 text-xs">
                <p class="font-medium text-highlighted">{{ row.usage.plan_name || usageModeLabel(row.usage) }}</p>
                <p v-if="usageTightestLabel(row.usage)" class="tabular-nums" :class="usagePctClass(usageTightest(row.usage)?.remaining_pct ?? 100)">
                  {{ usageTightestLabel(row.usage) }}
                </p>
              </div>
              <p v-if="row.balance_error" class="break-words text-xs text-error">{{ row.balance_error }}</p>
              <div class="flex flex-wrap gap-1.5 border-t border-default/60 pt-2">
                <UButton size="xs" color="neutral" variant="outline" icon="i-kubai-bell" class="min-h-11" :label="text('告警', 'Alerts')" @click="() => openDetail(row, 'rules')" />
                <UButton size="xs" color="neutral" variant="outline" icon="i-kubai-chart-line" class="min-h-11" :label="text('详情', 'Details')" @click="() => openDetail(row, 'overview')" />
                <UButton size="xs" color="neutral" variant="outline" icon="i-kubai-scan-search" class="min-h-11" :loading="probingIds.has(row.account_id)" :label="tr('admin.upstreamMonitor.attention.probeOne', '复测', 'Re-probe')" @click="() => probeAccount(row)" />
              </div>
            </article>
            <div v-if="!rows.length && !showTableSkeleton" class="p-8 text-center text-sm text-muted">
              <p class="font-medium text-highlighted">{{ text('没有匹配的上游账号', 'No matching upstream accounts') }}</p>
              <p class="mt-1 text-xs">{{ text('先在账号管理里为 API Key 账号开启上游余额探测。', 'Enable the upstream balance probe for API-key accounts first.') }}</p>
            </div>
          </div>

          <!-- Desktop 6-column table (fits 1440px without horizontal scroll) -->
          <div class="hidden overflow-x-auto md:block">
            <UTable :data="rows" :columns="columns" :loading="showTableSkeleton" :ui="tableUi">
              <template #account-cell="{ row }">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-1.5 font-medium text-highlighted">
                    <button
                      type="button"
                      class="min-w-0 truncate text-left hover:text-primary focus-visible:outline-2 focus-visible:outline-primary"
                      @click="() => openDetail(row.original, 'overview')"
                    >
                      {{ row.original.name }}
                    </button>
                    <UBadge
                      v-if="row.original.upstream_kind"
                      :color="kindColor(row.original.upstream_kind)"
                      variant="subtle"
                      size="xs"
                      class="shrink-0"
                      data-testid="upstream-monitor-kind-badge"
                    >
                      {{ kindLabel(row.original.upstream_kind) }}
                    </UBadge>
                    <UIcon
                      v-if="row.original.alert_enabled"
                      name="i-kubai-bell-ring"
                      class="size-3.5 shrink-0 text-warning"
                      :title="text('已设置余额告警', 'Balance alert enabled')"
                    />
                  </div>
                  <p class="mt-0.5 truncate text-xs tabular-nums text-muted">
                    <template v-if="row.original.notes">{{ row.original.notes }} · </template>#{{ row.original.account_id }} · {{ row.original.platform }}
                  </p>
                </div>
              </template>

              <template #balance-cell="{ row }">
                <div class="space-y-0.5">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span
                      class="font-medium tabular-nums"
                      :class="row.original.balance_status === 'failed' || row.original.balance_status === 'stale' ? 'text-muted' : 'text-highlighted'"
                    >
                      {{ primaryBalanceDisplay(row.original) }}
                    </span>
                    <UBadge
                      v-if="row.original.upstream_kind === 'newapi' && row.original.balance === null && row.original.wallet_balance != null"
                      color="info"
                      variant="subtle"
                      size="xs"
                    >
                      {{ tr('admin.upstreamMonitor.wallet.badge', '账户钱包', 'Wallet') }}
                    </UBadge>
                    <HelpTooltip
                      v-if="row.original.unit_assumed"
                      trigger="auto"
                      :content="tr('admin.upstreamMonitor.wallet.unitAssumedNote', '按 New API 默认比例（500,000 点 = $1）换算；若上游修改比例或币种，金额仅供参考。', 'Converted at New API default ratio (500,000 points = $1); if the upstream changed its ratio or display currency, amounts are approximate.')"
                      :aria-label="tr('admin.upstreamMonitor.wallet.unitAssumedShort', '默认换算', 'Default ratio')"
                    >
                      <template #trigger>
                        <UBadge color="warning" variant="subtle" size="xs" class="cursor-help">
                          {{ tr('admin.upstreamMonitor.wallet.unitAssumedShort', '默认换算', 'Default ratio') }}
                        </UBadge>
                      </template>
                    </HelpTooltip>
                  </div>
                  <p
                    v-if="row.original.upstream_kind === 'newapi' && row.original.balance !== null && row.original.wallet_balance != null"
                    class="text-xs tabular-nums text-muted"
                  >
                    {{ tr('admin.upstreamMonitor.wallet.accountWallet', '账户余额', 'Account balance') }} {{ formatUpstreamMoney(row.original.wallet_balance, row.original.unit) }}
                  </p>
                  <p
                    v-else-if="row.original.upstream_kind === 'newapi' && row.original.balance === null && row.original.wallet_balance != null && row.original.unlimited"
                    class="text-xs text-muted"
                  >
                    {{ tr('admin.upstreamMonitor.wallet.keyUnlimited', 'Key 不限额', 'Key unlimited') }}
                  </p>
                  <p v-else-if="row.original.wallet_status === 'forbidden'" class="text-xs text-warning">
                    {{ tr('admin.upstreamMonitor.wallet.unauthorized', '账户余额未授权', 'Wallet unauthorized') }}
                  </p>
                  <p class="text-[11px] tabular-nums text-dimmed" :title="formatUpstreamTime(row.original.balance_read_at || row.original.last_sampled_at)">
                    {{ formatUpstreamRelativeTime(row.original.balance_read_at || row.original.last_sampled_at, isZh) }}
                  </p>
                </div>
              </template>

              <template #status-cell="{ row }">
                <UBadge :color="statusColor(row.original.balance_status)" variant="subtle" size="sm">
                  {{ statusLabel(row.original.balance_status) }}
                </UBadge>
                <p v-if="row.original.alert_threshold != null" class="mt-1 text-xs tabular-nums text-muted">
                  {{ text('阈值', 'Threshold') }} {{ formatUpstreamMoney(row.original.alert_threshold, row.original.unit) }}
                </p>
                <p
                  v-if="row.original.balance_error"
                  class="mt-1 max-w-[210px] truncate text-xs text-error"
                  :title="row.original.balance_error"
                >
                  {{ row.original.balance_error }}
                </p>
              </template>

              <template #plan-cell="{ row }">
                <div v-if="row.original.usage" class="space-y-1">
                  <p class="truncate text-xs font-medium text-highlighted">{{ row.original.usage.plan_name || usageModeLabel(row.original.usage) }}</p>
                  <template v-if="usageTightest(row.original.usage)">
                    <div class="h-1.5 w-24 overflow-hidden rounded-full bg-elevated">
                      <div
                        class="h-full rounded-full"
                        :class="usageBarClass(usageTightest(row.original.usage)!.remaining_pct)"
                        :style="{ width: `${Math.max(0, Math.min(100, usageTightest(row.original.usage)!.remaining_pct))}%` }"
                      />
                    </div>
                    <p class="text-[11px] tabular-nums" :class="usagePctClass(usageTightest(row.original.usage)!.remaining_pct)">
                      {{ usageTightestLabel(row.original.usage) }}
                    </p>
                  </template>
                  <p v-if="row.original.usage.expires_at" class="text-[11px] tabular-nums text-muted">{{ expiryLabel(row.original.usage.expires_at) }}</p>
                </div>
                <span v-else class="text-muted">—</span>
              </template>

              <template #rate-cell="{ row }">
                <p class="font-medium tabular-nums text-highlighted">{{ row.original.rate === null ? '—' : `× ${row.original.rate.toFixed(4)}` }}</p>
                <p class="text-[11px] tabular-nums text-muted">
                  {{ row.original.rate_sync_enabled ? text('同步已开', 'Sync on') : text('仅观察', 'Observe') }}
                  <span v-if="row.original.rate_synced != null"> · {{ text('写回', 'Applied') }} ×{{ row.original.rate_synced.toFixed(4) }}</span>
                </p>
              </template>

              <template #actions-cell="{ row }">
                <div class="flex items-center justify-end gap-1">
                  <UButton
                    icon="i-kubai-bell"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    square
                    class="pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                    :aria-label="text('告警设置', 'Alert settings')"
                    :title="text('告警设置', 'Alert settings')"
                    @click="() => openDetail(row.original, 'rules')"
                  />
                  <UButton
                    icon="i-kubai-chart-line"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    square
                    class="pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                    :aria-label="text('详情', 'Details')"
                    :title="text('详情', 'Details')"
                    @click="() => openDetail(row.original, 'overview')"
                  />
                  <UButton
                    icon="i-kubai-scan-search"
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    square
                    class="pointer-coarse:min-h-11 pointer-coarse:min-w-11"
                    :aria-label="text('立即读取', 'Read now')"
                    :title="text('立即读取', 'Read now')"
                    :loading="probingIds.has(row.original.account_id)"
                    @click="() => probeAccount(row.original)"
                  />
                </div>
              </template>

              <template #empty>
                <div v-if="!showTableSkeleton" class="space-y-1 py-6">
                  <p class="font-medium text-highlighted">{{ text('没有匹配的上游账号', 'No matching upstream accounts') }}</p>
                  <p class="text-sm text-muted">{{ text('先在账号管理里为 API Key 账号开启上游余额探测；这里只读取已采集的结果。', 'Enable the upstream balance probe for API-key accounts first; this page only reads stored results.') }}</p>
                </div>
              </template>
            </UTable>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default px-4 py-3 text-xs text-muted">
            <span class="tabular-nums">{{ text(`共 ${total} 个账号`, `${total} accounts`) }}</span>
            <div class="flex items-center gap-2">
              <UButton icon="i-kubai-chevron-left" color="neutral" variant="ghost" size="xs" class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11" :disabled="refreshing || page <= 1" :aria-label="text('上一页', 'Previous page')" @click="() => goPage(page - 1)" />
              <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
              <UButton icon="i-kubai-chevron-right" color="neutral" variant="ghost" size="xs" class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11" :disabled="refreshing || page >= pages" :aria-label="text('下一页', 'Next page')" @click="() => goPage(page + 1)" />
            </div>
          </div>
        </div>
      </div>

      <!-- TAB 3–6: Managed Upstream Site Subpanels (shared workspace context via provide/inject) -->
      <ChannelsPanel v-if="activeTab === 'channels'" />
      <AnnouncementsPanel v-else-if="activeTab === 'announcements'" />
      <ApiKeysPanel v-else-if="activeTab === 'keys'" />
      <BillingPanel v-else-if="activeTab === 'billing'" />
    </div>

    <!-- Batch Ack Confirmation Dialog -->
    <ConfirmDialog
      :show="batchAckConfirmOpen"
      :title="tr('admin.upstreamMonitor.alerts.ackConfirmTitle', '确认批量已读', 'Confirm batch acknowledge')"
      :message="batchAckConfirmMode === 'rate_jump'
        ? tr('admin.upstreamMonitor.alerts.ackRateConfirmMessage', '将当前近 90 天内所有未处理的「倍率跳变」告警标记为已读？', 'Mark all open rate-jump alerts from the last 90 days as read?')
        : tr('admin.upstreamMonitor.alerts.ackBatchConfirmMessage', '将当前筛选条件下的未处理告警全部标记为已读？', 'Mark all open alerts under the current filter as read?')"
      @cancel="batchAckConfirmOpen = false"
      @confirm="() => executeBatchAck()"
    />

    <!-- Right-side Detail Drawer (USlideover) with 3 focused Tabs -->
    <USlideover
      :open="detailOpen"
      side="right"
      :title="selected ? `${selected.name}` : ''"
      :description="selected ? `#${selected.account_id} · ${selected.platform} · ${selected.type}` : ''"
      :ui="{ content: 'max-w-xl w-full' }"
      @update:open="onDetailOpenChange"
    >
      <template #body>
        <div v-if="selected" class="space-y-4" data-test="detail-drawer">
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-muted/35 px-3 py-2.5">
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge :color="statusColor(selected.balance_status)" variant="subtle" size="sm">{{ statusLabel(selected.balance_status) }}</UBadge>
              <UBadge v-if="selected.upstream_kind" :color="kindColor(selected.upstream_kind)" variant="outline" size="xs">{{ kindLabel(selected.upstream_kind) }}</UBadge>
              <UBadge v-if="selected.alert_enabled" color="warning" variant="subtle" size="xs">{{ text('已设告警', 'Alert on') }}</UBadge>
            </div>
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              icon="i-kubai-scan-search"
              :loading="probingIds.has(selected.account_id)"
              :label="tr('admin.upstreamMonitor.drawer.probeNow', '立即复测', 'Re-probe now')"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
              @click="() => selected && probeAccount(selected)"
            />
          </div>

          <UAlert v-if="drawerError" role="alert" color="error" variant="subtle" icon="i-kubai-circle-alert" :title="drawerError" />

          <!-- Drawer Inner Tabs -->
          <div class="flex items-center gap-1 border-b border-default" role="tablist">
            <button
              v-for="tab in drawerTabOptions"
              :key="tab.value"
              type="button"
              role="tab"
              :aria-selected="detailTab === tab.value"
              :data-test="`drawer-tab-${tab.value}`"
              class="-mb-px border-b-2 px-3 py-2 text-xs font-medium transition-colors"
              :class="detailTab === tab.value
                ? 'border-primary text-highlighted'
                : 'border-transparent text-muted hover:text-highlighted'"
              @click="detailTab = tab.value"
            >
              {{ tab.label }}
            </button>
          </div>

          <!-- Drawer Tab 1: Overview & Trend -->
          <div v-show="detailTab === 'overview'" class="space-y-4">
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="rounded-xl border border-default p-3.5">
                <div class="flex items-center gap-1">
                  <p class="text-xs text-muted">{{ selected.upstream_kind === 'newapi' && selected.balance === null && selected.wallet_balance != null ? tr('admin.upstreamMonitor.wallet.accountWallet', '账户余额', 'Account balance') : text('当前余额', 'Current balance') }}</p>
                  <HelpTooltip
                    v-if="selected.unit_assumed"
                    :content="tr('admin.upstreamMonitor.wallet.unitAssumedNote', '按 New API 默认比例（500,000 点 = $1）换算；若上游修改比例或币种，金额仅供参考。', 'Converted at New API default ratio (500,000 points = $1); if the upstream changed its ratio or display currency, amounts are approximate.')"
                    width-class="w-72"
                  />
                </div>
                <p class="mt-1 break-words text-xl font-semibold tabular-nums text-highlighted">
                  {{ primaryBalanceDisplay(selected) }}
                </p>
                <p v-if="selected.upstream_kind === 'newapi'" class="mt-1 text-xs tabular-nums text-muted">
                  <template v-if="selected.balance !== null && selected.wallet_balance != null">
                    {{ tr('admin.upstreamMonitor.wallet.accountWallet', '账户余额', 'Account balance') }}：{{ formatUpstreamMoney(selected.wallet_balance, selected.unit) }}
                  </template>
                  <template v-else>
                    {{ tr('admin.upstreamMonitor.wallet.keyQuota', 'Key 额度', 'Key quota') }}：{{ selected.unlimited ? tr('admin.upstreamMonitor.wallet.unlimited', '不限', 'Unlimited') : selected.balance === null ? '—' : formatUpstreamMoney(selected.balance, selected.unit) }}
                  </template>
                  <template v-if="selected.wallet_balance == null && selected.wallet_status === 'forbidden'"> · {{ tr('admin.upstreamMonitor.wallet.unauthorized', '账户余额未授权', 'Wallet unauthorized') }}</template>
                </p>
              </div>
              <div class="rounded-xl border border-default p-3.5">
                <p class="text-xs text-muted">{{ text('上游倍率', 'Upstream rate') }}</p>
                <p class="mt-1 text-xl font-semibold tabular-nums text-highlighted">{{ selected.rate === null ? '—' : `× ${selected.rate.toFixed(4)}` }}</p>
                <p class="mt-1 text-xs text-muted">{{ selected.rate_sync_enabled ? text('已开启倍率同步', 'Rate sync enabled') : text('仅观察，不写回', 'Observe only') }}</p>
              </div>
            </div>

            <UAlert
              v-if="selected.balance_error"
              role="alert"
              color="warning"
              variant="subtle"
              icon="i-kubai-triangle-alert"
              :title="selected.balance_error"
            />

            <section v-if="selected.usage" class="rounded-xl border border-default p-3.5">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <h4 class="text-sm font-semibold text-highlighted">{{ text('套餐与额度', 'Plan and quota') }}</h4>
                <UBadge v-if="selected.usage.key_status" color="neutral" variant="subtle" size="xs">{{ selected.usage.key_status }}</UBadge>
              </div>
              <dl class="mt-2 grid grid-cols-2 gap-2 text-xs">
                <div>
                  <dt class="text-muted">{{ text('套餐', 'Plan') }}</dt>
                  <dd class="mt-0.5 font-medium text-highlighted">{{ selected.usage.plan_name || usageModeLabel(selected.usage) }}</dd>
                </div>
                <div>
                  <dt class="text-muted">{{ text('到期时间', 'Expires') }}</dt>
                  <dd class="mt-0.5 tabular-nums text-highlighted">{{ selected.usage.expires_at ? formatUpstreamTime(selected.usage.expires_at) : '—' }}</dd>
                </div>
              </dl>
              <div v-if="selected.usage.windows?.length" class="mt-3 space-y-2">
                <div v-for="window in selected.usage.windows" :key="window.window">
                  <div class="flex flex-wrap items-center justify-between gap-1 text-xs">
                    <span class="text-muted">{{ usageWindowLabel(window.window) }}</span>
                    <span class="tabular-nums text-highlighted">{{ formatUpstreamMoney(window.used, selected.usage.unit) }} / {{ formatUpstreamMoney(window.limit, selected.usage.unit) }} · {{ window.remaining_pct.toFixed(1) }}%</span>
                  </div>
                  <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-elevated">
                    <div class="h-full rounded-full" :class="usageBarClass(window.remaining_pct)" :style="{ width: `${Math.max(0, Math.min(100, window.remaining_pct))}%` }" />
                  </div>
                  <p v-if="window.reset_at" class="mt-0.5 text-[11px] tabular-nums text-muted">{{ text('下次重置', 'Resets') }} {{ formatUpstreamTime(window.reset_at) }}</p>
                </div>
              </div>
              <p v-else-if="selected.usage.limit != null" class="mt-2 text-xs tabular-nums text-highlighted">
                {{ text('密钥额度', 'Key quota') }}：{{ formatUpstreamMoney(selected.usage.used ?? 0, selected.usage.unit) }} / {{ formatUpstreamMoney(selected.usage.limit, selected.usage.unit) }}
                <span v-if="selected.usage.min_remaining_pct != null" class="text-muted"> · {{ text('剩余', 'Remaining') }} {{ selected.usage.min_remaining_pct.toFixed(1) }}%</span>
              </p>
            </section>

            <section class="rounded-xl border border-default p-3.5">
              <div class="mb-2 flex items-center justify-between gap-2">
                <p class="text-sm font-semibold text-highlighted">{{ text('余额历史', 'Balance history') }}</p>
                <div class="inline-flex items-center gap-0.5 rounded-lg border border-default bg-muted/60 p-0.5">
                  <button
                    v-for="days in [7, 14, 30]"
                    :key="`h-${days}`"
                    type="button"
                    class="rounded-md px-2 py-0.5 text-xs font-medium tabular-nums transition-colors max-sm:min-h-9"
                    :class="historyDays === days ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default' : 'text-muted hover:text-highlighted'"
                    @click="() => loadHistory(days)"
                  >
                    {{ days }}d
                  </button>
                </div>
              </div>
              <UpstreamTrendChart
                mode="history"
                :history-points="history"
                :unit="selected.unit || 'USD'"
                :is-zh="isZh"
                height-class="h-44"
                :empty-text="tr('admin.upstreamMonitor.drawer.noHistory', '该账号还没有足够的采样历史点', 'Not enough history points for this account yet')"
                :aria-label="text('余额历史曲线', 'Balance history chart')"
              />
            </section>
          </div>

          <!-- Drawer Tab 2: Alert Rules -->
          <div v-show="detailTab === 'rules'" class="space-y-4">
            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField :label="text('余额阈值', 'Balance threshold')">
                <UInput ref="ruleThresholdInputRef" v-model.number="ruleForm.threshold" type="number" min="0" step="0.01" class="w-full" />
              </UFormField>
              <UFormField :label="text('币种', 'Currency')">
                <UInput v-model="ruleForm.unit" class="w-full" :placeholder="selected.unit || 'USD'" />
              </UFormField>
              <UFormField :label="text('倍率提醒幅度 %', 'Rate alert move %')">
                <UInput v-model.number="ruleForm.rate_min_pct" type="number" min="0" max="100" step="1" class="w-full" />
              </UFormField>
              <UFormField :label="text('额度剩余提醒 %', 'Quota remaining %')">
                <UInput v-model.number="ruleForm.usage_min_pct" type="number" min="0" max="100" step="1" class="w-full" />
              </UFormField>
              <UFormField :label="text('到期提前提醒（天）', 'Expiry lead (days)')" class="sm:col-span-2">
                <UInput v-model.number="ruleForm.expire_days" type="number" min="0" max="365" step="1" class="w-full" />
              </UFormField>
            </div>
            <div class="flex items-center gap-1">
              <USwitch v-model="ruleForm.enabled" :label="text('启用告警', 'Enable alerts')" />
              <HelpTooltip
                :content="text('阈值为 0 且启用时只提醒余额归零；留空币种表示不限制币种。额度与到期提醒读取上游已返回的套餐窗口，填 0 沿用默认（额度 20%、到期提前 7 天）。', 'With a zero threshold only a depleted balance alerts; blank currency matches any unit. Quota and expiry alerts read upstream plan windows; 0 uses defaults (20% quota, 7 days lead).')"
                width-class="w-72"
              />
            </div>
            <div class="flex flex-wrap items-center justify-end gap-2 border-t border-default pt-3">
              <UButton
                v-if="rulesByAccount[selected.account_id]"
                size="sm"
                color="error"
                variant="ghost"
                :label="text('删除规则', 'Delete rule')"
                :loading="savingRule"
                @click="() => removeRule()"
              />
              <UButton
                size="sm"
                :loading="savingRule"
                :label="text('保存规则', 'Save rule')"
                @click="() => saveRule()"
              />
            </div>
          </div>

          <!-- Drawer Tab 3: Rate History -->
          <div v-show="detailTab === 'rates'" class="space-y-2">
            <p class="text-xs text-muted">{{ tr('admin.upstreamMonitor.drawer.rateChangesTitle', '近 30 天倍率变动', 'Rate changes (30d)') }}</p>
            <div class="overflow-hidden rounded-xl border border-default">
              <table class="w-full text-sm">
                <tbody class="divide-y divide-default">
                  <tr v-for="change in detailRateChanges" :key="change.id">
                    <td class="p-2.5 tabular-nums text-muted">× {{ change.old_rate.toFixed(4) }}</td>
                    <td class="p-2.5 tabular-nums text-highlighted">→ × {{ change.new_rate.toFixed(4) }}</td>
                    <td class="p-2.5 tabular-nums" :class="change.change_pct > 0 ? 'text-warning' : 'text-success'">{{ formatPct(change.change_pct) }}</td>
                    <td class="p-2.5 text-right text-xs tabular-nums text-muted">{{ formatUpstreamTime(change.changed_at) }}</td>
                  </tr>
                  <tr v-if="!detailRateChanges.length">
                    <td class="p-6 text-center text-sm text-muted">{{ text('暂无记录', 'No records') }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </template>
      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="text('关闭', 'Close')" @click="closeDetail" />
        </div>
      </template>
    </USlideover>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import UpstreamTrendChart from '@/components/admin/upstream/UpstreamTrendChart.vue'
import ChannelsPanel from './upstream/ChannelsPanel.vue'
import AnnouncementsPanel from './upstream/AnnouncementsPanel.vue'
import ApiKeysPanel from './upstream/ApiKeysPanel.vue'
import BillingPanel from './upstream/BillingPanel.vue'
import { probeUpstreamBilling, probeUpstreamBillingBatch } from '@/api/admin/accounts'
import {
  ackAlert,
  ackAlertsBatch,
  deleteAlertRule,
  exportMonitorCsv,
  getHistory,
  getOverview,
  getTrend,
  listAccounts,
  listAlertRules,
  listAlerts,
  listRateChanges,
  probeUnhealthyAccounts,
  sampleNow,
  saveAlertRule,
  type UpstreamAlert,
  type UpstreamAlertRule,
  type UpstreamBalanceDedupMode,
  type UpstreamMonitorAccount,
  type UpstreamMonitorOverview,
  type UpstreamMonitorPoint,
  type UpstreamRateChange,
  type UpstreamTrendPoint,
  type UpstreamUsageSummary,
  type UpstreamUsageWindow,
} from '@/api/admin/upstreamMonitor'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import {
  createUpstreamChannelsWorkspace,
  extractUpstreamError,
  formatUpstreamMoney,
  formatUpstreamRelativeTime,
  formatUpstreamTime,
  provideUpstreamChannelsWorkspace,
  type UpstreamWorkspaceTab,
} from '@/composables/useUpstreamChannelsWorkspace'
import { getViewCache, getViewCacheGeneration, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'

const ALERT_WINDOW_DAYS = 90
const CACHE_KEY = 'admin:upstream-monitor:overview-v2'
const DEDUP_MODE_STORAGE_KEY = 'sub2api:upstream-monitor:dedup-mode'
const VALID_TABS: UpstreamWorkspaceTab[] = ['overview', 'accounts', 'channels', 'announcements', 'keys', 'billing']
const VALID_DEDUP_MODES: UpstreamBalanceDedupMode[] = ['site', 'wallet', 'account']

interface UpstreamMonitorCache {
  dedupMode?: UpstreamBalanceDedupMode
  overview: UpstreamMonitorOverview | null
  trend: UpstreamTrendPoint[]
  alerts: UpstreamAlert[]
  alertTotal: number
  alertPages: number
  rows: UpstreamMonitorAccount[]
  total: number
  pages: number
}

const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const isZh = computed(() => String(locale.value || '').startsWith('zh'))
const text = (zh: string, en: string) => (isZh.value ? zh : en)
const tr = (key: string, zh: string, en: string, params?: Record<string, string | number>) => {
  const translated = params ? t(key, params) : t(key)
  if (translated && translated !== key) return translated
  let fallback = text(zh, en)
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      fallback = fallback.split(`{${k}}`).join(String(v))
    }
  }
  return fallback
}

function parseTabQuery(raw: unknown): UpstreamWorkspaceTab {
  const val = typeof raw === 'string' ? raw : ''
  return (VALID_TABS as string[]).includes(val) ? (val as UpstreamWorkspaceTab) : 'overview'
}

function parseChannelIdQuery(raw: unknown): number | null {
  if (typeof raw !== 'string' || !raw.trim()) return null
  const num = Number(raw)
  return Number.isInteger(num) && num > 0 ? num : null
}

const activeTab = ref<UpstreamWorkspaceTab>(parseTabQuery(route?.query?.tab))

function syncQuery(tab: UpstreamWorkspaceTab, channelId: number | null) {
  if (!router || typeof router.replace !== 'function') return
  const nextQuery: Record<string, string> = {}
  if (tab !== 'overview') nextQuery.tab = tab
  if (channelId && (tab === 'announcements' || tab === 'keys' || tab === 'billing' || tab === 'channels')) {
    nextQuery.channel_id = String(channelId)
  }
  const curTab = typeof route?.query?.tab === 'string' ? route.query.tab : ''
  const curCh = typeof route?.query?.channel_id === 'string' ? route.query.channel_id : ''
  if (curTab === (nextQuery.tab || '') && curCh === (nextQuery.channel_id || '')) return
  void router.replace({ query: nextQuery }).catch(() => {})
}

const workspace = provideUpstreamChannelsWorkspace(
  createUpstreamChannelsWorkspace({
    initialChannelId: parseChannelIdQuery(route?.query?.channel_id),
    onChannelChange: (id) => syncQuery(activeTab.value, id),
    onNavigate: (_id, targetTab) => setActiveTab(targetTab),
  })
)

function setActiveTab(tab: UpstreamWorkspaceTab) {
  activeTab.value = tab
  syncQuery(tab, workspace.selectedChannelId.value)
}

watch(
  () => [route?.query?.tab, route?.query?.channel_id] as const,
  ([rawTab, rawChannelId]) => {
    const nextTab = parseTabQuery(rawTab)
    if (nextTab !== activeTab.value) activeTab.value = nextTab
    const nextCh = parseChannelIdQuery(rawChannelId)
    if (nextCh !== null && nextCh !== workspace.selectedChannelId.value) {
      workspace.selectChannel(nextCh)
    }
  }
)

function readStoredDedupMode(): UpstreamBalanceDedupMode {
  try {
    const raw = typeof localStorage !== 'undefined' ? localStorage.getItem(DEDUP_MODE_STORAGE_KEY) : null
    if (raw && (VALID_DEDUP_MODES as string[]).includes(raw)) {
      return raw as UpstreamBalanceDedupMode
    }
  } catch {
    // Ignore restricted storage environments.
  }
  return 'site'
}

const cached = getViewCache<UpstreamMonitorCache>(CACHE_KEY)

const dedupMode = ref<UpstreamBalanceDedupMode>(cached?.dedupMode ?? readStoredDedupMode())
const overview = ref<UpstreamMonitorOverview | null>(cached?.overview ?? null)
const rows = ref<UpstreamMonitorAccount[]>(cached?.rows ?? [])
const total = ref(cached?.total ?? 0)
const page = ref(1)
const pages = ref(cached?.pages ?? 1)
const pageSize = 20
const search = ref('')
const statusFilter = ref('all')
const hasBalanceOnly = ref(false)
const platformFilter = ref('all')
const sort = ref('name')

const refreshing = ref(false)
const sampling = ref(false)
const exporting = ref(false)
const error = ref('')
const notice = ref('')
const probingIds = ref(new Set<number>())
const batchProbing = ref(false)

const trend = ref<UpstreamTrendPoint[]>(cached?.trend ?? [])
const trendDays = ref(7)
const trendUnit = ref('')
const trendDayOptions = [7, 14, 30]

const alerts = ref<UpstreamAlert[]>(cached?.alerts ?? [])
const alertTotal = ref(cached?.alertTotal ?? 0)
const alertPage = ref(1)
const alertPages = ref(cached?.alertPages ?? 1)
const alertStatus = ref('open')
const alertKindFilter = ref<'all' | 'balance_low' | 'balance_depleted' | 'quota_low' | 'subscription_expiring' | 'rate_jump'>('all')
const ackingIds = ref(new Set<number>())
const batchAcking = ref(false)
const batchAckConfirmOpen = ref(false)
const batchAckConfirmMode = ref<'rate_jump' | 'current'>('current')

const attentionFilter = ref<'all' | 'failed' | 'stale' | 'pending'>('all')
const attentionExpanded = ref(false)

const rulesByAccount = ref<Record<number, UpstreamAlertRule>>({})
const ruleForm = reactive({ account_id: 0, threshold: 0, unit: '', rate_min_pct: 10, usage_min_pct: 20, expire_days: 7, enabled: false })
const savingRule = ref(false)

const rateChanges = ref<UpstreamRateChange[]>([])
const rateTotal = ref(0)
const ratePage = ref(1)
const ratePages = ref(1)
const rateOpen = ref(false)
const rateMinPct = ref(0)

const detailOpen = ref(false)
const detailTab = ref<'overview' | 'rules' | 'rates'>('overview')
const selected = ref<UpstreamMonitorAccount | null>(null)
const drawerError = ref('')
const history = ref<UpstreamMonitorPoint[]>([])
const historyDays = ref(7)
const detailRateChanges = ref<UpstreamRateChange[]>([])

const trendSectionRef = ref<HTMLElement | null>(null)
const alertsSectionRef = ref<HTMLElement | null>(null)
const ruleThresholdInputRef = ref<{ $el?: HTMLElement } | null>(null)

const showOverviewSkeleton = useDelayedLoading(refreshing, {
  delayMs: 180,
  hasData: () => Boolean(overview.value),
})
const showTableSkeleton = useDelayedLoading(refreshing, {
  delayMs: 180,
  hasData: () => rows.value.length > 0,
})

let accountsAbort: AbortController | null = null
let alertsAbort: AbortController | null = null
let overviewSeq = 0
let refreshSeq = 0
let alertsSeq = 0
let trendSeq = 0
let detailSeq = 0
let searchTimer: ReturnType<typeof setTimeout> | undefined
let alive = true

const tabOptions = computed(() => [
  { label: tr('admin.upstreamMonitor.tabs.overview', '概览', 'Overview'), value: 'overview' as const, count: null },
  { label: tr('admin.upstreamMonitor.tabs.accounts', '账号明细', 'Accounts'), value: 'accounts' as const, count: overview.value?.total_accounts ?? (total.value || null) },
  { label: tr('admin.upstreamMonitor.tabs.channels', '渠道与凭据', 'Channels'), value: 'channels' as const, count: workspace.channelsLoaded.value ? workspace.channels.value.length : null },
  { label: tr('admin.upstreamMonitor.tabs.announcements', '公告', 'Announcements'), value: 'announcements' as const, count: null },
  { label: tr('admin.upstreamMonitor.tabs.keys', 'API Key', 'API keys'), value: 'keys' as const, count: null },
  { label: tr('admin.upstreamMonitor.tabs.billing', '充值 / 兑换 / 订阅', 'Billing'), value: 'billing' as const, count: null },
])

const headerMoreItems = computed<DropdownMenuItem[][]>(() => [
  [
    {
      label: tr('admin.upstreamMonitor.exportCsv', '导出 CSV', 'Export CSV'),
      icon: 'i-kubai-download',
      disabled: exporting.value,
      onSelect: () => { void exportCsv() },
    },
    {
      label: tr('admin.upstreamMonitor.syncSnapshot', '手动同步快照', 'Sync snapshot now'),
      icon: 'i-kubai-scan-line',
      disabled: sampling.value,
      onSelect: () => { void pullSamples() },
    },
  ],
])

const balanceTooltipText = computed(() => {
  const base = tr(
    'admin.upstreamMonitor.balanceNote',
    '仅统计有效余额快照（已排除读取失败/待重试/无限额/异常负值账号）；New API 优先取 Key 剩余额度（Key 不限额时取账户钱包余额）。',
    'Counts valid balance snapshots only (excludes failed, pending, unlimited, and invalid negative reads). New API uses key remaining quota first and falls back to the wallet when unlimited.'
  )
  return walletDedupLabel.value ? `${base} ${walletDedupLabel.value}` : base
})

const dedupModeOptions = computed<Array<{ value: UpstreamBalanceDedupMode; label: string }>>(() => [
  { value: 'site', label: tr('admin.upstreamMonitor.dedupModes.site', '按上游', 'By upstream') },
  { value: 'wallet', label: tr('admin.upstreamMonitor.dedupModes.wallet', '按钱包', 'By wallet') },
  { value: 'account', label: tr('admin.upstreamMonitor.dedupModes.account', '按账号', 'Per account') },
])

const walletShortSummary = computed(() => {
  const ov = overview.value
  if (!ov) return ''
  const wallets = ov.unique_wallets ?? ov.currencies?.[0]?.unique_wallets
  const collapsed = wallets != null && wallets > 0 && ov.with_balance > wallets
    ? ov.with_balance - wallets
    : 0
  if (dedupMode.value === 'account') {
    return tr(
      'admin.upstreamMonitor.kpi.accountsRawSummary',
      '{count} / {total} 账号（未去重）',
      '{count} / {total} accounts (raw sum)',
      { count: ov.with_balance, total: ov.total_accounts }
    )
  }
  if (wallets != null && wallets > 0) {
    if (collapsed > 0) {
      return dedupMode.value === 'site'
        ? tr(
            'admin.upstreamMonitor.kpi.upstreamsCollapsedSummary',
            '{wallets} 个上游 · 合并 {collapsed} 个同源账号（{count}/{total}）',
            '{wallets} upstreams · {collapsed} merged ({count}/{total})',
            { wallets, collapsed, count: ov.with_balance, total: ov.total_accounts }
          )
        : tr(
            'admin.upstreamMonitor.kpi.walletsCollapsedSummary',
            '{wallets} 个钱包 · 合并 {collapsed} 个同源账号（{count}/{total}）',
            '{wallets} wallets · {collapsed} merged ({count}/{total})',
            { wallets, collapsed, count: ov.with_balance, total: ov.total_accounts }
          )
    }
    return dedupMode.value === 'site'
      ? tr(
          'admin.upstreamMonitor.kpi.upstreamsSummary',
          '{wallets} 个上游 · {count} / {total} 账号',
          '{wallets} upstreams · {count} / {total} accounts',
          { wallets, count: ov.with_balance, total: ov.total_accounts }
        )
      : text(
          `${wallets} 个独立钱包 · ${ov.with_balance} / ${ov.total_accounts} 账号`,
          `${wallets} wallets · ${ov.with_balance} / ${ov.total_accounts} accounts`
        )
  }
  return tr('admin.upstreamMonitor.kpi.accountsWithBalance', '{count} / {total} 个账号有余额', '{count} / {total} accounts with balance', { count: ov.with_balance, total: ov.total_accounts })
})

const walletDedupLabel = computed(() => {
  const ov = overview.value
  if (!ov) return ''
  const wallets = ov.unique_wallets ?? ov.currencies?.[0]?.unique_wallets
  const currencyMode = ov.currencies?.[0]?.dedup_mode ?? ov.dedup_mode
  const accountsCount = ov.with_balance
  if (!currencyMode || wallets == null) return ''
  if (currencyMode === 'exact') {
    return tr('admin.upstreamMonitor.dedupExact', '已按上游钱包去重（{wallets} 个独立钱包 / {accounts} 个账号）', 'Deduplicated by upstream wallet ({wallets} wallets / {accounts} accounts)', { wallets, accounts: accountsCount })
  }
  if (currencyMode === 'site') {
    return tr('admin.upstreamMonitor.dedupSite', '已按上游站点去重（{wallets} 个上游 / {accounts} 个账号，不同上游 user_id 独立计入）', 'Deduplicated by upstream site ({wallets} upstreams / {accounts} accounts; distinct user IDs remain separate)', { wallets, accounts: accountsCount })
  }
  if (currencyMode === 'partial') {
    return tr('admin.upstreamMonitor.dedupPartial', '部分钱包已去重（{wallets} 个独立钱包 / {accounts} 个账号）', 'Partially deduplicated ({wallets} wallets / {accounts} accounts)', { wallets, accounts: accountsCount })
  }
  return tr('admin.upstreamMonitor.dedupAccount', '按账号分别统计（{accounts} 个账号）', 'Counted per account ({accounts} accounts)', { accounts: accountsCount })
})

const primarySpend = computed(() => {
  const list = overview.value?.spend ?? []
  if (!list.length) return null
  if (trendUnit.value) {
    const matched = list.find(item => item.unit === trendUnit.value)
    if (matched) return matched
  }
  return list[0]
})

const healthStats = computed(() => {
  const ov = overview.value
  const healthy = ov?.healthy ?? 0
  const failed = ov?.failed ?? 0
  const stale = ov?.stale ?? 0
  const pending = ov?.pending ?? 0
  const unsupported = ov?.unsupported ?? 0
  const totalAccounts = ov?.total_accounts ?? 0
  const unknown = ov?.unknown ?? Math.max(0, totalAccounts - healthy - failed - stale - pending - unsupported)
  const testable = healthy + failed + stale + pending + unknown
  const rate = testable > 0 ? Math.round((healthy / testable) * 100) : null
  return {
    healthy,
    failed,
    stale,
    pending,
    unknown,
    unsupported,
    testable,
    rate,
    rateLabel: rate === null ? '—' : `${rate}%`,
  }
})

const healthValueClass = computed(() => {
  const rate = healthStats.value.rate
  if (rate === null) return 'text-muted'
  if (rate < 70) return 'text-error'
  if (rate < 90) return 'text-warning'
  return 'text-success'
})

const healthBadgeBgClass = computed(() => {
  const rate = healthStats.value.rate
  if (rate === null) return 'bg-elevated text-muted'
  if (rate < 70) return 'bg-error/10 text-error'
  if (rate < 90) return 'bg-warning/10 text-warning'
  return 'bg-success/10 text-success'
})

const openAlertsCount = computed(() => overview.value?.open_alerts ?? alertTotal.value)

const alertBreakdown = computed(() => {
  const counts = overview.value?.open_alerts_by_kind ?? overview.value?.alert_counts
  if (counts) {
    return {
      balance: (counts.balance_low ?? 0) + (counts.balance_depleted ?? 0),
      quota: (counts.quota_low ?? 0) + (counts.subscription_expiring ?? 0),
      rate: counts.rate_jump ?? 0,
    }
  }
  let balance = 0
  let quota = 0
  let rate = 0
  for (const a of alerts.value) {
    if (a.acked_at) continue
    if (a.kind === 'balance_low' || a.kind === 'balance_depleted') balance += 1
    else if (a.kind === 'quota_low' || a.kind === 'subscription_expiring') quota += 1
    else if (a.kind === 'rate_jump') rate += 1
  }
  return { balance, quota, rate }
})

// Strictly exclude 'unsupported' from actionable unhealthy accounts
const actionableAccounts = computed(() => {
  const seen = new Set<number>()
  const result: UpstreamMonitorAccount[] = []
  for (const item of overview.value?.attention ?? []) {
    if (item.balance_status === 'unsupported' || item.balance_status === 'ok') continue
    if (seen.has(item.account_id)) continue
    seen.add(item.account_id)
    result.push(item)
  }
  const order: Record<string, number> = { failed: 0, stale: 1, pending: 2, unknown: 3 }
  return result.sort((a, b) => (order[a.balance_status] ?? 9) - (order[b.balance_status] ?? 9))
})

const attentionTabOptions = computed(() => {
  const items = actionableAccounts.value
  return [
    { label: tr('admin.upstreamMonitor.attention.tabAll', '全部', 'All'), value: 'all' as const, count: items.length },
    { label: tr('admin.upstreamMonitor.attention.tabFailed', '读取失败', 'Failed'), value: 'failed' as const, count: items.filter(a => a.balance_status === 'failed').length },
    { label: tr('admin.upstreamMonitor.attention.tabStale', '数据过期', 'Stale'), value: 'stale' as const, count: items.filter(a => a.balance_status === 'stale').length },
    { label: tr('admin.upstreamMonitor.attention.tabPending', '待探测', 'Pending'), value: 'pending' as const, count: items.filter(a => a.balance_status === 'pending' || a.balance_status === 'unknown').length },
  ]
})

const filteredAttentionAccounts = computed(() => {
  if (attentionFilter.value === 'all') return actionableAccounts.value
  if (attentionFilter.value === 'pending') {
    return actionableAccounts.value.filter(a => a.balance_status === 'pending' || a.balance_status === 'unknown')
  }
  return actionableAccounts.value.filter(a => a.balance_status === attentionFilter.value)
})

const visibleAttentionAccounts = computed(() =>
  attentionExpanded.value ? filteredAttentionAccounts.value : filteredAttentionAccounts.value.slice(0, 6)
)

const alertKindOptions = computed(() => [
  { label: tr('admin.upstreamMonitor.alerts.allKinds', '全部', 'All'), value: 'all' as const },
  { label: alertKindLabel('balance_low'), value: 'balance_low' as const },
  { label: alertKindLabel('balance_depleted'), value: 'balance_depleted' as const },
  { label: alertKindLabel('quota_low'), value: 'quota_low' as const },
  { label: alertKindLabel('subscription_expiring'), value: 'subscription_expiring' as const },
  { label: alertKindLabel('rate_jump'), value: 'rate_jump' as const },
])

const alertStatusOptions = computed(() => [
  { label: text('未处理', 'Open'), value: 'open' },
  { label: text('已处理', 'Acked'), value: 'acked' },
  { label: text('全部', 'All'), value: 'all' },
])

const drawerTabOptions = computed(() => [
  { label: tr('admin.upstreamMonitor.drawer.tabOverview', '概览与趋势', 'Overview & trend'), value: 'overview' as const },
  { label: tr('admin.upstreamMonitor.drawer.tabRules', '告警规则', 'Alert rules'), value: 'rules' as const },
  { label: tr('admin.upstreamMonitor.drawer.tabRates', '倍率历史', 'Rate history'), value: 'rates' as const },
])

interface StatusPill {
  label: string
  value: string
  hasBalance?: boolean
}

const quickStatusPills = computed<StatusPill[]>(() => [
  { label: text('全部', 'All'), value: 'all' },
  { label: text('有余额', 'With balance'), value: 'has_balance', hasBalance: true },
  { label: tr('admin.upstreamMonitor.status.ok', '正常', 'OK'), value: 'ok' },
  { label: tr('admin.upstreamMonitor.status.failed', '读取失败', 'Failed'), value: 'failed' },
  { label: tr('admin.upstreamMonitor.status.stale', '数据过期', 'Stale'), value: 'stale' },
  { label: tr('admin.upstreamMonitor.status.pending', '读取中', 'Reading'), value: 'pending' },
  { label: tr('admin.upstreamMonitor.status.unsupported', '不支持', 'Unsupported'), value: 'unsupported' },
  { label: tr('admin.upstreamMonitor.status.unknown', '未采集', 'Not sampled'), value: 'unknown' },
])

function isStatusPillActive(pill: StatusPill): boolean {
  if (pill.hasBalance) return hasBalanceOnly.value
  return !hasBalanceOnly.value && statusFilter.value === pill.value
}

function applyQuickStatusPill(pill: StatusPill) {
  if (pill.hasBalance) {
    hasBalanceOnly.value = true
    statusFilter.value = 'all'
  } else {
    hasBalanceOnly.value = false
    statusFilter.value = pill.value
  }
  page.value = 1
  void refreshAccounts()
}

const platformOptions = computed(() => [
  { label: text('全部平台', 'All platforms'), value: 'all' },
  ...CONCRETE_PLATFORM_OPTIONS.map(option => ({ label: option.label, value: option.value })),
])

const sortOptions = computed(() => [
  { label: text('按名称', 'By name'), value: 'name' },
  { label: text('余额从低到高', 'Balance low to high'), value: 'balance_asc' },
  { label: text('余额从高到低', 'Balance high to low'), value: 'balance_desc' },
])

const rateMinPctOptions = computed(() => [
  { label: text('全部幅度', 'Any move'), value: 0 },
  { label: text('≥ 5%', '≥ 5%'), value: 5 },
  { label: text('≥ 10%', '≥ 10%'), value: 10 },
  { label: text('≥ 20%', '≥ 20%'), value: 20 },
])

const trendUnits = computed(() => {
  const units = new Set<string>()
  for (const point of trend.value) units.add(point.unit || 'USD')
  for (const item of overview.value?.currencies ?? []) units.add(item.unit || 'USD')
  return Array.from(units)
})

const trendPoints = computed(() =>
  trend.value.filter(point => !trendUnit.value || (point.unit || 'USD') === trendUnit.value)
)

const columns = computed<TableColumn<UpstreamMonitorAccount>[]>(() => [
  { id: 'account', header: text('账号', 'Account'), meta: { class: { th: 'w-[28%]', td: 'w-[28%]' } } },
  { id: 'balance', header: text('余额', 'Balance'), meta: { class: { th: 'w-[20%]', td: 'w-[20%]' } } },
  { id: 'status', header: text('状态', 'Status'), meta: { class: { th: 'w-[17%]', td: 'w-[17%]' } } },
  { id: 'plan', header: text('套餐 / 额度', 'Plan / quota'), meta: { class: { th: 'w-[15%]', td: 'w-[15%]' } } },
  { id: 'rate', header: text('倍率', 'Rate'), meta: { class: { th: 'w-[11%]', td: 'w-[11%]' } } },
  { id: 'actions', header: () => text('操作', 'Actions'), meta: { class: { th: 'w-[9%] text-right', td: 'w-[9%]' } } },
])

const tableUi = {
  base: 'w-full table-fixed border-separate border-spacing-0',
  thead: '[&>tr]:bg-elevated/55 [&>tr]:after:content-none',
  tbody: '[&>tr]:last:[&>td]:border-b-0',
  th: 'py-2.5 text-xs font-medium text-muted border-b border-default',
  td: 'py-3 align-top border-b border-default',
  separator: 'h-0',
}

function primaryBalanceDisplay(row: UpstreamMonitorAccount): string {
  if (row.upstream_kind === 'newapi' && row.balance === null && row.wallet_balance != null) {
    return formatUpstreamMoney(row.wallet_balance, row.unit)
  }
  if (row.unlimited) return text('不限', 'Unlimited')
  if (row.balance === null) return '—'
  return formatUpstreamMoney(row.balance, row.unit)
}

function formatPct(value: number): string {
  if (!Number.isFinite(value)) return '—'
  return `${value > 0 ? '+' : ''}${value.toFixed(1)}%`
}

function kindLabel(kind?: string): string {
  switch (kind) {
    case 'sub2api': return tr('admin.upstreamMonitor.siteKind.sub2api', 'Sub2API', 'Sub2API')
    case 'newapi': return tr('admin.upstreamMonitor.siteKind.newapi', 'New API', 'New API')
    case 'openai_compatible': return tr('admin.upstreamMonitor.siteKind.openai_compatible', 'OpenAI 账单', 'OpenAI billing')
    case 'official': return tr('admin.upstreamMonitor.siteKind.official', '官方', 'Official')
    case 'custom': return tr('admin.upstreamMonitor.siteKind.custom', '自定义', 'Custom')
    default: return kind || ''
  }
}

function kindColor(kind?: string) {
  if (kind === 'sub2api') return 'primary' as const
  if (kind === 'newapi') return 'info' as const
  if (kind === 'openai_compatible') return 'warning' as const
  if (kind === 'official') return 'success' as const
  return 'neutral' as const
}

function statusLabel(status: string): string {
  const labels: Record<string, [string, string, string]> = {
    ok: ['admin.upstreamMonitor.status.ok', '正常', 'OK'],
    pending: ['admin.upstreamMonitor.status.pending', '读取中', 'Reading'],
    stale: ['admin.upstreamMonitor.status.stale', '数据过期', 'Stale'],
    failed: ['admin.upstreamMonitor.status.failed', '读取失败', 'Failed'],
    unsupported: ['admin.upstreamMonitor.status.unsupported', '不支持', 'Unsupported'],
    unknown: ['admin.upstreamMonitor.status.unknown', '未采集', 'Not sampled'],
  }
  const label = labels[status]
  return label ? tr(label[0], label[1], label[2]) : status
}

function statusColor(status: string) {
  if (status === 'ok') return 'success' as const
  if (status === 'pending') return 'info' as const
  if (status === 'failed') return 'error' as const
  if (status === 'stale') return 'warning' as const
  return 'neutral' as const
}

function alertKindLabel(kind: string): string {
  const labels: Record<string, [string, string]> = {
    balance_low: ['余额偏低', 'Low balance'],
    balance_depleted: ['余额归零', 'Depleted'],
    rate_jump: ['倍率跳变', 'Rate jump'],
    quota_low: ['额度不足', 'Low quota'],
    subscription_expiring: ['即将到期', 'Expiring'],
  }
  const label = labels[kind]
  return label ? text(label[0], label[1]) : kind
}

function usageModeLabel(usage: UpstreamUsageSummary): string {
  if (usage.plan_name) return usage.plan_name
  switch (usage.mode) {
    case 'quota_limited': return text('密钥额度', 'Key quota')
    case 'unrestricted': return usage.unlimited ? text('不限额度', 'Unlimited') : text('余额模式', 'Wallet')
    default: return text('未返回套餐', 'No plan reported')
  }
}

function usageWindowLabel(window: string): string {
  const labels: Record<string, [string, string]> = {
    daily: ['日额度', 'Daily'],
    weekly: ['周额度', 'Weekly'],
    monthly: ['月额度', 'Monthly'],
    '5h': ['5 小时额度', '5h'],
    '1d': ['1 天额度', '1d'],
    '7d': ['7 天额度', '7d'],
  }
  const label = labels[window.toLowerCase()]
  return label ? text(label[0], label[1]) : window
}

function usageTightest(usage?: UpstreamUsageSummary | null): UpstreamUsageWindow | null {
  const windows = usage?.windows ?? []
  if (!windows.length) return null
  return windows.reduce((tightest, item) => (item.remaining_pct < tightest.remaining_pct ? item : tightest), windows[0]!)
}

function usageTightestLabel(usage?: UpstreamUsageSummary | null): string {
  const window = usageTightest(usage)
  if (!window) return ''
  return `${usageWindowLabel(window.window)} ${window.remaining_pct.toFixed(1)}%`
}

function usagePctClass(pct: number): string {
  if (pct <= 5) return 'text-error'
  if (pct <= 20) return 'text-warning'
  return 'text-muted'
}

function usageBarClass(pct: number): string {
  if (pct <= 5) return 'bg-error'
  if (pct <= 20) return 'bg-warning'
  return 'bg-success'
}

function expiryLabel(value: string): string {
  const target = new Date(value).getTime()
  if (!Number.isFinite(target)) return value
  const days = Math.ceil((target - Date.now()) / 86400000)
  if (days < 0) return text(`已过期 ${Math.abs(days)} 天`, `Expired ${Math.abs(days)}d ago`)
  if (days === 0) return text('今天到期', 'Expires today')
  return text(`${days} 天后到期`, `Expires in ${days}d`)
}

function isAbortError(err: unknown): boolean {
  const e = err as { name?: string; code?: string }
  return e?.name === 'AbortError' || e?.name === 'CanceledError' || e?.code === 'ERR_CANCELED'
}

function isMissingEndpointError(err: unknown): boolean {
  const status = (err as { response?: { status?: number }; status?: number })?.response?.status ?? (err as { status?: number })?.status
  return status === 404 || status === 405 || status === 501
}

function persistCache(gen: number) {
  if (!isViewCacheGenerationCurrent(gen)) return
  setViewCache<UpstreamMonitorCache>(CACHE_KEY, {
    dedupMode: dedupMode.value,
    overview: overview.value,
    trend: trend.value,
    alerts: alerts.value,
    alertTotal: alertTotal.value,
    alertPages: alertPages.value,
    rows: rows.value,
    total: total.value,
    pages: pages.value,
  }, { generation: gen })
}

function openAccountsWithFilter(opts: { status?: string; hasBalance?: boolean }) {
  hasBalanceOnly.value = Boolean(opts.hasBalance)
  statusFilter.value = opts.status ?? 'all'
  page.value = 1
  setActiveTab('accounts')
  void refreshAccounts()
}

function scrollToSection(el: HTMLElement | null) {
  el?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
}

async function refreshAccounts() {
  accountsAbort?.abort()
  const controller = new AbortController()
  accountsAbort = controller
  const seq = ++refreshSeq
  const gen = getViewCacheGeneration()
  refreshing.value = true
  try {
    const nextPage = await listAccounts({
      page: page.value,
      pageSize,
      search: search.value.trim(),
      balanceStatus: statusFilter.value === 'all' ? '' : statusFilter.value,
      platform: platformFilter.value === 'all' ? '' : platformFilter.value,
      sort: sort.value,
      hasBalance: hasBalanceOnly.value || undefined,
    }, { signal: controller.signal })
    if (!alive || seq !== refreshSeq || !isViewCacheGenerationCurrent(gen)) return
    rows.value = nextPage.items ?? []
    total.value = nextPage.total ?? 0
    pages.value = nextPage.pages || 1
    if (page.value > pages.value && pages.value >= 1) {
      page.value = pages.value
      await refreshAccounts()
      return
    }
    persistCache(gen)
  } catch (cause) {
    if (!isAbortError(cause) && alive && seq === refreshSeq) {
      error.value = extractUpstreamError(cause, text('加载账号列表失败', 'Failed to load accounts'))
    }
  } finally {
    if (alive && seq === refreshSeq) {
      refreshing.value = false
    }
  }
}

async function refreshOverview() {
  const seq = ++overviewSeq
  const gen = getViewCacheGeneration()
  try {
    const nextOverview = await getOverview(dedupMode.value)
    if (!alive || seq !== overviewSeq || !isViewCacheGenerationCurrent(gen)) return
    overview.value = nextOverview
    if (!trendUnit.value && nextOverview.currencies?.length) {
      trendUnit.value = nextOverview.currencies[0].unit || 'USD'
    }
    persistCache(gen)
  } catch (cause) {
    if (alive && seq === overviewSeq) {
      error.value = extractUpstreamError(cause, text('加载概览失败', 'Failed to load overview'))
    }
  }
}

function changeDedupMode(mode: UpstreamBalanceDedupMode) {
  if (dedupMode.value === mode) return
  dedupMode.value = mode
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(DEDUP_MODE_STORAGE_KEY, mode)
    }
  } catch {
    // Ignore storage errors.
  }
  void Promise.all([refreshOverview(), loadTrend()])
}

async function handleGlobalRefresh() {
  error.value = ''
  notice.value = ''
  refreshing.value = true
  try {
    await Promise.all([
      refreshOverview(),
      refreshAccounts(),
      loadTrend(),
      loadAlerts(alertPage.value),
      loadRules(),
    ])
  } finally {
    if (alive) refreshing.value = false
  }
}

async function loadTrend() {
  const seq = ++trendSeq
  const gen = getViewCacheGeneration()
  try {
    const result = await getTrend(trendDays.value, dedupMode.value)
    if (!alive || seq !== trendSeq || !isViewCacheGenerationCurrent(gen)) return
    trend.value = result.points ?? []
    if (!trendUnit.value || !trend.value.some(point => (point.unit || 'USD') === trendUnit.value)) {
      const withBalance = trend.value.find(point => point.balance_close != null)
      trendUnit.value = withBalance?.unit || trend.value[0]?.unit || overview.value?.currencies?.[0]?.unit || 'USD'
    }
    persistCache(gen)
  } catch {
    if (alive && seq === trendSeq) trend.value = []
  }
}

function alertKindParam(): string | undefined {
  return alertKindFilter.value === 'all' ? undefined : alertKindFilter.value
}

async function loadAlerts(target = 1) {
  alertsAbort?.abort()
  const controller = new AbortController()
  alertsAbort = controller
  const seq = ++alertsSeq
  const gen = getViewCacheGeneration()
  try {
    const result = await listAlerts({
      page: target,
      pageSize: 10,
      days: ALERT_WINDOW_DAYS,
      status: alertStatus.value,
      kind: alertKindParam(),
    }, { signal: controller.signal })
    if (!alive || seq !== alertsSeq || !isViewCacheGenerationCurrent(gen)) return
    alerts.value = result.items ?? []
    alertTotal.value = result.total ?? 0
    alertPage.value = result.page ?? target
    alertPages.value = result.pages || 1
    persistCache(gen)
  } catch (cause) {
    if (!isAbortError(cause) && alive && seq === alertsSeq) {
      alerts.value = []
      alertTotal.value = 0
      alertPages.value = 1
    }
  }
}

async function loadRules() {
  try {
    const result = await listAlertRules()
    if (!alive) return
    const map: Record<number, UpstreamAlertRule> = {}
    for (const rule of result.items ?? []) map[rule.account_id] = rule
    rulesByAccount.value = map
  } catch {
    if (alive) rulesByAccount.value = {}
  }
}

async function loadRateChanges(target = 1) {
  try {
    const result = await listRateChanges({ page: target, pageSize: 10, days: 7, minPct: rateMinPct.value })
    if (!alive) return
    rateChanges.value = result.items ?? []
    rateTotal.value = result.total ?? 0
    ratePage.value = result.page ?? target
    ratePages.value = result.pages || 1
  } catch {
    if (alive) rateChanges.value = []
  }
}

function goPage(target: number) {
  if (target < 1 || target > pages.value) return
  page.value = target
  void refreshAccounts()
}

async function pullSamples() {
  sampling.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await sampleNow()
    notice.value = text(
      `已同步快照：扫描 ${res.scanned}，记录 ${res.sampled}，新增告警 ${res.alerts}`,
      `Snapshot synced: scanned ${res.scanned}, sampled ${res.sampled}, alerts ${res.alerts}`
    )
    await Promise.all([refreshOverview(), refreshAccounts(), loadTrend(), loadAlerts(alertPage.value)])
    if (rateOpen.value) await loadRateChanges(ratePage.value)
  } catch (cause) {
    error.value = extractUpstreamError(cause, text('同步快照失败', 'Snapshot sync failed'))
  } finally {
    sampling.value = false
  }
}

async function exportCsv() {
  exporting.value = true
  error.value = ''
  try {
    const blob = await exportMonitorCsv({
      search: search.value.trim(),
      balanceStatus: statusFilter.value === 'all' ? '' : statusFilter.value,
      platform: platformFilter.value === 'all' ? '' : platformFilter.value,
      sort: sort.value,
    })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `upstream-monitor-${new Date().toISOString().slice(0, 10)}.csv`
    link.click()
    URL.revokeObjectURL(url)
  } catch (cause) {
    error.value = extractUpstreamError(cause, text('导出失败', 'Export failed'))
  } finally {
    exporting.value = false
  }
}

async function probeAccount(row: UpstreamMonitorAccount) {
  const next = new Set(probingIds.value)
  next.add(row.account_id)
  probingIds.value = next
  error.value = ''
  drawerError.value = ''
  try {
    await probeUpstreamBilling(row.account_id)
    await Promise.all([refreshOverview(), refreshAccounts(), loadAlerts(alertPage.value)])
    if (selected.value?.account_id === row.account_id) {
      const updated = await findAccountById(row.account_id, row.name)
      if (selected.value?.account_id === row.account_id) {
        if (updated) selected.value = updated
        await loadDetail(row.account_id)
      }
    }
    notice.value = text(`已复测「${row.name}」`, `Re-probed "${row.name}"`)
  } catch (cause) {
    const msg = extractUpstreamError(cause, text('复测失败', 'Re-probe failed'))
    if (detailOpen.value && selected.value?.account_id === row.account_id) {
      drawerError.value = msg
    } else {
      error.value = msg
    }
  } finally {
    const after = new Set(probingIds.value)
    after.delete(row.account_id)
    probingIds.value = after
  }
}

async function probeAllUnhealthy() {
  const ids = overview.value?.retryable_ids?.length
    ? overview.value.retryable_ids
    : actionableAccounts.value.map(a => a.account_id)
  if (!ids.length) {
    notice.value = tr('admin.upstreamMonitor.attention.probeBatchEmpty', '没有需要复测的异常账号', 'No unhealthy accounts need re-probing')
    return
  }
  batchProbing.value = true
  error.value = ''
  notice.value = ''
  try {
    let succeeded = 0
    let failed = 0
    try {
      const res = await probeUnhealthyAccounts({ statuses: ['failed', 'stale', 'unknown'], limit: 20 })
      succeeded = res.succeeded ?? (res.results ? res.results.filter(r => r.ok !== false).length : ids.length)
      failed = res.failed ?? (res.results ? res.results.filter(r => r.ok === false).length : 0)
    } catch (cause) {
      if (!isMissingEndpointError(cause)) throw cause
      const chunk = ids.slice(0, 20)
      const results = await probeUpstreamBillingBatch(chunk)
      for (const r of results) {
        if ((r as { error?: string })?.error) failed += 1
        else succeeded += 1
      }
    }
    notice.value = tr(
      'admin.upstreamMonitor.attention.probeBatchResult',
      '复测完成：成功 {succeeded}，失败 {failed}',
      'Re-probe finished: {succeeded} succeeded, {failed} failed',
      { succeeded, failed }
    )
    await Promise.all([refreshOverview(), refreshAccounts(), loadAlerts(alertPage.value), loadTrend()])
  } catch (cause) {
    error.value = extractUpstreamError(cause, tr('admin.upstreamMonitor.attention.probeBatchFailed', '批量复测失败', 'Batch re-probe failed'))
  } finally {
    batchProbing.value = false
  }
}

async function loadDetail(accountId: number) {
  const seq = ++detailSeq
  const [points, changes] = await Promise.all([
    getHistory(accountId, historyDays.value),
    listRateChanges({ page: 1, pageSize: 20, days: 30, accountId }),
  ])
  if (!alive || seq !== detailSeq) return
  history.value = points.points ?? []
  detailRateChanges.value = changes.items ?? []
}

async function openDetail(row: UpstreamMonitorAccount, targetTab: 'overview' | 'rules' | 'rates' = 'overview') {
  selected.value = row
  detailTab.value = targetTab
  drawerError.value = ''
  detailOpen.value = true
  history.value = []
  detailRateChanges.value = []
  const rule = rulesByAccount.value[row.account_id]
  ruleForm.account_id = row.account_id
  const baseBalance = row.balance ?? row.wallet_balance ?? 0
  ruleForm.threshold = rule?.threshold ?? Number((baseBalance * 0.2).toFixed(2))
  ruleForm.unit = rule?.unit ?? (row.unit || '')
  ruleForm.rate_min_pct = rule?.rate_min_pct ?? 10
  ruleForm.usage_min_pct = rule?.usage_min_pct ?? 20
  ruleForm.expire_days = rule?.expire_days ?? 7
  ruleForm.enabled = rule?.enabled ?? false
  try {
    await loadDetail(row.account_id)
  } catch {
    // History is optional; summary stays visible.
  }
  if (targetTab === 'rules') {
    if (!rule) void loadRules()
    await nextTick()
    ruleThresholdInputRef.value?.$el?.querySelector<HTMLInputElement>('input')?.focus?.()
  }
}

async function loadHistory(days: number) {
  if (!selected.value) return
  historyDays.value = days
  const seq = ++detailSeq
  try {
    const points = await getHistory(selected.value.account_id, days)
    if (alive && seq === detailSeq) history.value = points.points ?? []
  } catch {
    if (alive && seq === detailSeq) history.value = []
  }
}

async function saveRule() {
  if (!selected.value) return
  savingRule.value = true
  drawerError.value = ''
  try {
    const saved = await saveAlertRule({
      account_id: ruleForm.account_id,
      threshold: Number(ruleForm.threshold) || 0,
      unit: ruleForm.unit.trim(),
      rate_min_pct: Number(ruleForm.rate_min_pct) || 0,
      usage_min_pct: Number(ruleForm.usage_min_pct) || 0,
      expire_days: Number(ruleForm.expire_days) || 0,
      enabled: ruleForm.enabled,
    })
    rulesByAccount.value = { ...rulesByAccount.value, [saved.account_id]: saved }
    selected.value = { ...selected.value, alert_enabled: saved.enabled, alert_threshold: saved.threshold }
    notice.value = text('告警规则已保存', 'Alert rule saved')
    await Promise.all([refreshOverview(), refreshAccounts(), loadAlerts(alertPage.value)])
  } catch (cause) {
    drawerError.value = extractUpstreamError(cause, text('保存失败', 'Save failed'))
  } finally {
    savingRule.value = false
  }
}

async function removeRule() {
  if (!selected.value) return
  const accountId = selected.value.account_id
  savingRule.value = true
  drawerError.value = ''
  try {
    await deleteAlertRule(accountId)
    const next = { ...rulesByAccount.value }
    delete next[accountId]
    rulesByAccount.value = next
    selected.value = { ...selected.value, alert_enabled: false, alert_threshold: null }
    ruleForm.enabled = false
    ruleForm.threshold = 0
    ruleForm.usage_min_pct = 20
    ruleForm.expire_days = 7
    notice.value = text('告警规则已删除', 'Alert rule deleted')
    await Promise.all([refreshOverview(), refreshAccounts()])
  } catch (cause) {
    drawerError.value = extractUpstreamError(cause, text('删除失败', 'Delete failed'))
  } finally {
    savingRule.value = false
  }
}

async function acknowledge(alert: UpstreamAlert) {
  const next = new Set(ackingIds.value)
  next.add(alert.id)
  ackingIds.value = next
  error.value = ''
  try {
    await ackAlert(alert.id)
    if (alertStatus.value === 'open') {
      alerts.value = alerts.value.filter(item => item.id !== alert.id)
      alertTotal.value = Math.max(0, alertTotal.value - 1)
    }
    await Promise.all([refreshOverview(), loadAlerts(alertPage.value)])
  } catch (cause) {
    error.value = extractUpstreamError(cause, text('操作失败', 'Failed'))
  } finally {
    const after = new Set(ackingIds.value)
    after.delete(alert.id)
    ackingIds.value = after
  }
}

function openBatchAckConfirm(mode: 'rate_jump' | 'current') {
  batchAckConfirmMode.value = mode
  batchAckConfirmOpen.value = true
}

async function executeBatchAck() {
  batchAckConfirmOpen.value = false
  batchAcking.value = true
  error.value = ''
  notice.value = ''
  const isRateOnly = batchAckConfirmMode.value === 'rate_jump'
  try {
    let ackedCount = 0
    try {
      const res = await ackAlertsBatch(
        isRateOnly
          ? { kind: 'rate_jump' }
          : alertKindFilter.value === 'all'
            ? { all_open: true }
            : { kind: alertKindParam() }
      )
      ackedCount = res.acked_count ?? 0
    } catch (cause) {
      if (!isMissingEndpointError(cause)) throw cause
      const targets = alerts.value.filter(a => !a.acked_at && (!isRateOnly || a.kind === 'rate_jump'))
      for (const target of targets) {
        await ackAlert(target.id)
        ackedCount += 1
      }
    }
    notice.value = tr('admin.upstreamMonitor.alerts.ackBatchResult', '已标记 {count} 条告警为已读', 'Marked {count} alerts as read', { count: ackedCount })
    alertPage.value = 1
    await Promise.all([refreshOverview(), loadAlerts(1)])
  } catch (cause) {
    error.value = extractUpstreamError(cause, text('批量标记失败', 'Batch acknowledge failed'))
  } finally {
    batchAcking.value = false
  }
}

async function findAccountById(accountId: number, hintName?: string): Promise<UpstreamMonitorAccount | null> {
  const local = rows.value.find(item => item.account_id === accountId)
    ?? overview.value?.attention?.find(item => item.account_id === accountId)
  if (local) return local
  try {
    const exact = await listAccounts({ page: 1, pageSize: 5, accountId })
    const foundExact = (exact.items ?? []).find(item => item.account_id === accountId)
    if (foundExact) return foundExact
  } catch {
    // Fall through to search fallback for older backends without account_id filter.
  }
  try {
    const searchKey = hintName || String(accountId)
    const fallback = await listAccounts({ page: 1, pageSize: 20, search: searchKey })
    return (fallback.items ?? []).find(item => item.account_id === accountId) ?? null
  } catch {
    return null
  }
}

async function openAlertAccount(alert: UpstreamAlert) {
  error.value = ''
  const target = await findAccountById(alert.account_id, alert.name)
  if (!target) {
    error.value = tr('admin.upstreamMonitor.alerts.accountNotFound', '未找到对应账号（#{id}），可能已删除或停用', 'Account #{id} was not found (it may be deleted or disabled)', { id: alert.account_id })
    return
  }
  const focusTab = alert.kind === 'rate_jump' ? 'rates' : 'rules'
  await openDetail(target, focusTab)
}

function changeTrendDays(days: number) {
  trendDays.value = days
  void loadTrend()
}

function onDetailOpenChange(open: boolean) {
  if (!open) closeDetail()
}

function closeDetail() {
  detailOpen.value = false
  selected.value = null
  drawerError.value = ''
  history.value = []
  detailRateChanges.value = []
}

watch([statusFilter, platformFilter, sort], () => {
  if (hasBalanceOnly.value && statusFilter.value !== 'all') hasBalanceOnly.value = false
  page.value = 1
  void refreshAccounts()
})
watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    page.value = 1
    void refreshAccounts()
  }, 300)
})
watch(alertStatus, () => {
  alertPage.value = 1
  void loadAlerts(1)
})
watch(rateMinPct, () => {
  ratePage.value = 1
  if (rateOpen.value) void loadRateChanges(1)
})
watch(rateOpen, open => {
  if (open && !rateChanges.value.length) void loadRateChanges(1)
})

onMounted(() => {
  void handleGlobalRefresh()
})
onBeforeUnmount(() => {
  alive = false
  if (searchTimer) clearTimeout(searchTimer)
  accountsAbort?.abort()
  alertsAbort?.abort()
})
</script>

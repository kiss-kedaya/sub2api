<template>
  <AppLayout>
    <div class="signal-account-page signal-affiliate space-y-6">
      <UserPageHeader flush :title="t('affiliate.title')" :description="t('affiliate.description')" />
      <div
        v-if="showSkeleton"
        class="space-y-6"
        role="status"
        aria-busy="true"
        :aria-label="t('common.loading')"
        data-testid="affiliate-skeleton"
      >
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div v-for="i in 4" :key="i" class="h-28 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
        </div>
        <div class="h-48 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
        <div class="h-56 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
      </div>

      <template v-else-if="detail">
        <UAlert
          v-if="affiliateDisabled"
          color="warning"
          variant="subtle"
          icon="i-kubai-circle-pause"
          :title="t('affiliate.disabledNoticeTitle')"
          :description="t('affiliate.disabledNoticeDescription')"
          data-testid="affiliate-disabled-banner"
        />
        <!-- Role 2: Unified Wallet Banner (async-loaded, never in tenant-isolated bundle) -->
        <UnifiedWalletBanner
          v-if="isUnifiedWalletMode"
          :summary="detail.unified_wallet_summary ?? null"
        />

        <!-- Compact legacy pending withdrawals toggle for Role 2 only when legacy_pending_withdrawal_count > 0 -->
        <div
          v-if="isUnifiedWalletMode && legacyPendingCount > 0"
          class="space-y-3"
          data-testid="affiliate-legacy-withdrawals-box"
        >
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-default px-4 py-2.5">
            <div class="flex items-center gap-1.5 text-xs font-medium text-highlighted">
              <span>{{ t('affiliate.legacyWithdrawals.toggleShow', { count: legacyPendingCount }) }}</span>
              <HelpTooltip :content="t('affiliate.legacyWithdrawals.hint')" width-class="w-72" />
            </div>
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              :icon="showLegacyWithdrawals ? 'i-kubai-chevron-up' : 'i-kubai-history'"
              :label="
                showLegacyWithdrawals
                  ? t('affiliate.legacyWithdrawals.toggleHide')
                  : t('affiliate.legacyWithdrawals.toggleShow', { count: legacyPendingCount })
              "
              data-testid="affiliate-legacy-withdrawals-toggle"
              @click="showLegacyWithdrawals = !showLegacyWithdrawals"
            />
          </div>
          <AffiliateWithdrawalsTab
            v-if="showLegacyWithdrawals"
            :show-header-summary="false"
            :read-only="true"
            :allow-cancel-when-read-only="true"
            :hide-payout-config="true"
            :debt-balance="debtBalance"
            :initial-summary="affiliateInitialWithdrawalSummary"
            @overview-changed="handleWithdrawalOverviewChanged"
          />
        </div>

        <!-- Role 1 (Withdrawal Mode): Compact 4-Card Wallet KPI Strip -->
        <div
          v-if="!isUnifiedWalletMode && showWithdrawalsTab"
          class="grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4"
          data-testid="affiliate-wallet-kpi-bar"
        >
          <div
            class="surface-card flex min-w-0 flex-col border-success/25 bg-success/[0.03] p-4 dark:bg-success/[0.06] sm:p-5"
            data-testid="affiliate-kpi-available"
          >
            <p class="flex items-center gap-1.5 text-xs font-medium text-muted sm:text-sm">
              <UIcon name="i-kubai-wallet" class="size-4 shrink-0 text-success" aria-hidden="true" />
              <span class="min-w-0 break-words">{{ t('affiliate.stats.availableQuota') }}</span>
            </p>
            <p class="mt-2 whitespace-normal break-words text-xl font-semibold tabular-nums text-success sm:text-2xl">
              {{ formatCurrency(detail.aff_quota) }}
            </p>
            <p v-if="withdrawalEnabled" class="mt-auto pt-1.5 text-xs tabular-nums text-muted">
              {{ t('affiliate.stats.minWithdrawalHint', { amount: formatCurrency(detail.min_withdrawal_amount ?? 10) }) }}
            </p>
          </div>
          <div class="surface-card flex min-w-0 flex-col p-4 sm:p-5" data-testid="affiliate-kpi-frozen">
            <p class="flex items-center gap-1.5 text-xs font-medium text-muted sm:text-sm">
              <UIcon name="i-kubai-snowflake" class="size-4 shrink-0 text-muted" aria-hidden="true" />
              <span class="min-w-0 break-words">{{ t('affiliate.stats.frozenQuota') }}</span>
              <HelpTooltip :content="t('affiliate.stats.frozenQuotaHint')" width-class="w-60" />
            </p>
            <p class="mt-2 whitespace-normal break-words text-xl font-semibold tabular-nums text-highlighted sm:text-2xl">
              {{ formatCurrency(detail.aff_frozen_quota) }}
            </p>
          </div>
          <div class="surface-card flex min-w-0 flex-col p-4 sm:p-5" data-testid="affiliate-kpi-pending">
            <p class="flex items-center gap-1.5 text-xs font-medium text-muted sm:text-sm">
              <UIcon name="i-kubai-clock" class="size-4 shrink-0 text-warning" aria-hidden="true" />
              <span class="min-w-0 break-words">{{ t('affiliate.stats.pendingWithdrawal') }}</span>
            </p>
            <p class="mt-2 whitespace-normal break-words text-xl font-semibold tabular-nums text-warning sm:text-2xl">
              {{ formatCurrency(detail.aff_pending_withdrawal ?? 0) }}
            </p>
          </div>
          <div class="surface-card flex min-w-0 flex-col p-4 sm:p-5" data-testid="affiliate-kpi-total">
            <p class="flex items-center gap-1.5 text-xs font-medium text-muted sm:text-sm">
              <UIcon name="i-kubai-badge-verified" class="size-4 shrink-0 text-primary" aria-hidden="true" />
              <span class="min-w-0 break-words">{{ t('affiliate.stats.totalQuota') }}</span>
            </p>
            <p class="mt-2 whitespace-normal break-words text-xl font-semibold tabular-nums text-highlighted sm:text-2xl">
              {{ formatCurrency(detail.aff_history_quota) }}
            </p>
            <div class="mt-auto space-y-1.5 pt-1.5">
              <p class="text-xs tabular-nums text-muted">
                {{ t('affiliate.stats.totalWithdrawnHint', { amount: formatCurrency(effectiveAffiliatePaidWithdrawn) }) }}
              </p>
              <p
                v-if="effectiveAffiliateClawbackDeducted > 0"
                class="inline-flex max-w-full items-start gap-1 rounded-md bg-elevated px-2 py-1 text-[11px] leading-snug text-muted ring-1 ring-inset ring-default/80 tabular-nums whitespace-normal break-words"
                data-testid="affiliate-kpi-clawback-deducted-note"
              >
                <UIcon name="i-kubai-info" class="mt-0.5 size-3 shrink-0 text-muted" aria-hidden="true" />
                <span class="min-w-0 break-words">
                  {{
                    t('affiliate.stats.clawbackDeductedHint', {
                      amount: formatCurrency(effectiveAffiliateClawbackDeducted),
                    })
                  }}
                </span>
              </p>
            </div>
          </div>
        </div>

        <!-- Role 1 (Pure Transfer) & Role 3 (Tenant Isolated): Classic 4-Card Metrics -->
        <div
          v-else-if="!isUnifiedWalletMode"
          class="signal-affiliate-metrics affiliate-metrics grid rounded-lg sm:grid-cols-2 lg:grid-cols-4"
        >
          <div class="surface-card p-5">
            <p class="flex items-center gap-1.5 text-sm text-muted">
              <UIcon name="i-kubai-currency-dollar" class="size-4 text-primary" />
              <span>{{ t('affiliate.stats.rebateRate') }}</span>
              <HelpTooltip
                :content="
                  !affiliateDisabled && Number(detail.effective_rebate_rate_percent ?? 0) <= 0
                    ? `${t('affiliate.stats.rebateRateHint')} ${t('affiliate.zeroRateNoticeDescription')}`
                    : t('affiliate.stats.rebateRateHint')
                "
                width-class="w-72"
              />
            </p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-primary">
              {{ formattedRebateRate }}<span class="ml-0.5 text-base font-medium">%</span>
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.invitedUsers') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-highlighted">
              {{ formatCount(detail.aff_count) }}
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.availableQuota') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-success">
              {{ formatCurrency(detail.aff_quota) }}
            </p>
          </div>
          <div class="surface-card p-5">
            <p class="text-sm text-muted">{{ t('affiliate.stats.totalQuota') }}</p>
            <p class="mt-2 text-2xl font-semibold tabular-nums text-highlighted">
              {{ formatCurrency(detail.aff_history_quota) }}
            </p>
            <p v-if="detail.aff_frozen_quota > 0" class="mt-1 text-xs tabular-nums text-warning">
              {{ t('affiliate.stats.frozenQuota') }}: {{ formatCurrency(detail.aff_frozen_quota) }}
            </p>
          </div>
        </div>

        <section class="affiliate-section rounded-lg">
          <div
            v-if="showWithdrawalsTab || isUnifiedWalletMode"
            class="mb-4 flex flex-wrap items-center gap-2"
            data-testid="affiliate-hero-pills"
          >
            <UBadge color="primary" variant="subtle" size="sm" icon="i-kubai-currency-dollar" class="tabular-nums">
              {{ t('affiliate.stats.ratePill', { rate: formattedRebateRate }) }}
            </UBadge>
            <HelpTooltip
              v-if="!affiliateDisabled && Number(detail.effective_rebate_rate_percent ?? 0) <= 0"
              :content="t('affiliate.zeroRateNoticeDescription')"
              width-class="w-72"
              :aria-label="t('affiliate.zeroRateNoticeTitle')"
            />
            <UBadge color="neutral" variant="subtle" size="sm" icon="i-kubai-users" class="tabular-nums">
              {{ t('affiliate.stats.invitedPill', { count: formatCount(detail.aff_count) }) }}
            </UBadge>
          </div>

          <div class="grid gap-4 md:grid-cols-2">
            <div class="flex min-w-0 flex-col gap-2">
              <div class="flex min-h-5 items-center justify-between gap-2">
                <div class="flex items-center gap-1.5">
                  <p class="text-sm font-medium text-default">{{ t('affiliate.yourCode') }}</p>
                  <HelpTooltip width-class="w-80" :aria-label="t('affiliate.tips.title')">
                    <div class="space-y-1.5">
                      <p class="font-medium text-highlighted">{{ t('affiliate.tips.title') }}</p>
                      <ul class="space-y-1">
                        <li>1. {{ t('affiliate.tips.line1') }}</li>
                        <li>2. {{ t('affiliate.tips.line2', { rate: `${formattedRebateRate}%` }) }}</li>
                        <li>3. {{ t('affiliate.tips.line3') }}</li>
                        <li v-if="detail.aff_frozen_quota > 0">4. {{ t('affiliate.tips.line4') }}</li>
                        <li>{{ detail.aff_frozen_quota > 0 ? '5.' : '4.' }} {{ t('affiliate.tips.line5') }}</li>
                      </ul>
                    </div>
                  </HelpTooltip>
                </div>
              </div>
              <div class="mt-auto flex flex-col items-stretch gap-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-row sm:items-center">
                <code class="min-w-0 wrap-anywhere text-sm font-semibold text-highlighted sm:flex-1 sm:truncate">{{ detail.aff_code }}</code>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-kubai-copy"
                  class="min-h-11 w-full justify-center sm:min-h-0 sm:w-auto sm:shrink-0"
                  @click="copyCode"
                >
                  {{ t('affiliate.copyCode') }}
                </UButton>
              </div>
            </div>

            <div class="flex min-w-0 flex-col gap-2">
              <div class="flex min-h-5 flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
                <p class="text-sm font-medium text-default">{{ t('affiliate.inviteLink') }}</p>
                <p class="text-xs tabular-nums text-muted">
                  {{ t('affiliate.customCodes.stats', { count: detail.aff_code_invite_count ?? 0, amount: formatCurrency(detail.aff_code_rebate_amount ?? 0) }) }}
                </p>
              </div>
              <div class="mt-auto flex flex-col items-stretch gap-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-row sm:items-center">
                <code class="min-w-0 wrap-anywhere text-sm text-default sm:flex-1 sm:truncate">{{ inviteLink }}</code>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-kubai-copy"
                  class="min-h-11 w-full justify-center sm:min-h-0 sm:w-auto sm:shrink-0"
                  @click="copyInviteLink"
                >
                  {{ t('affiliate.copyLink') }}
                </UButton>
              </div>
            </div>
          </div>
        </section>

        <section class="affiliate-section rounded-lg">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="flex items-center gap-1.5">
              <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.customCodes.title') }}</h2>
              <HelpTooltip :content="t('affiliate.customCodes.description', { max: customCodeQuota.max })" width-class="w-72" />
            </div>
            <UBadge color="neutral" variant="subtle" class="shrink-0 self-start tabular-nums sm:self-auto">
              {{ t('affiliate.customCodes.quota', { used: customCodeQuota.used, max: customCodeQuota.max }) }}
            </UBadge>
          </div>

          <!-- 默认码：只读，锁死不可改 -->
          <div class="mt-4 flex flex-wrap items-center gap-x-2 gap-y-2 rounded-xl border border-default bg-muted px-3 py-2 sm:flex-nowrap">
            <div class="flex min-w-0 flex-1 items-center gap-2">
              <UBadge color="neutral" variant="subtle" class="shrink-0">{{ t('affiliate.customCodes.defaultBadge') }}</UBadge>
              <code class="min-w-0 flex-1 wrap-anywhere text-sm font-semibold text-highlighted">{{ detail.aff_code }}</code>
            </div>
            <div class="flex w-full items-center justify-between gap-2 sm:w-auto sm:justify-end">
              <span class="text-xs tabular-nums text-muted">
                {{ t('affiliate.customCodes.stats', { count: detail.aff_code_invite_count ?? 0, amount: formatCurrency(detail.aff_code_rebate_amount ?? 0) }) }}
              </span>
              <UButton
                :color="copiedCodeKey === 'default' ? 'success' : 'neutral'"
                :variant="copiedCodeKey === 'default' ? 'soft' : 'outline'"
                size="sm"
                square
                :icon="copiedCodeKey === 'default' ? 'i-kubai-check' : 'i-kubai-copy'"
                class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                :aria-label="copiedCodeKey === 'default' ? t('common.copied') : t('affiliate.customCodes.copy')"
                @click="copyAny(detail.aff_code, 'default')"
              />
            </div>
          </div>

          <div v-if="customCodes.length === 0" class="mt-3 rounded-xl border border-dashed border-accented p-5 text-center text-sm text-muted">
            {{ t('affiliate.customCodes.empty') }}
          </div>
          <ul v-else class="mt-3 space-y-2">
            <li
              v-for="item in customCodes"
              :key="item.code"
              class="flex flex-wrap items-center gap-x-2 gap-y-2 rounded-xl border border-default px-3 py-2 sm:flex-nowrap"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <UBadge color="neutral" variant="subtle" class="shrink-0">{{ item.created_by_admin ? t('affiliate.customCodes.adminBadge') : t('affiliate.customCodes.customBadge') }}</UBadge>
                <code class="min-w-0 flex-1 wrap-anywhere text-sm font-semibold text-highlighted">{{ item.code }}</code>
              </div>
              <div class="flex w-full flex-wrap items-center justify-between gap-2 sm:w-auto sm:flex-nowrap sm:justify-end">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="text-xs tabular-nums text-muted">
                    {{ t('affiliate.customCodes.stats', { count: item.invite_count ?? 0, amount: formatCurrency(item.rebate_amount ?? 0) }) }}
                  </span>
                  <UBadge v-if="item.retired" color="neutral" variant="subtle" class="shrink-0">{{ t('affiliate.customCodes.retiredBadge') }}</UBadge>
                </div>
                <div class="flex items-center gap-2">
                  <UButton
                    :color="copiedCodeKey === item.code ? 'success' : 'neutral'"
                    :variant="copiedCodeKey === item.code ? 'soft' : 'outline'"
                    size="sm"
                    square
                    :icon="copiedCodeKey === item.code ? 'i-kubai-check' : 'i-kubai-copy'"
                    class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                    :aria-label="copiedCodeKey === item.code ? t('common.copied') : t('affiliate.customCodes.copy')"
                    @click="copyAny(item.code, item.code)"
                  />
                  <UButton
                    v-if="!item.retired"
                    color="error"
                    variant="outline"
                    size="sm"
                    square
                    icon="i-kubai-trash"
                    class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                    :loading="deletingId === item.id"
                    :disabled="deletingId === item.id"
                    :aria-label="t('affiliate.customCodes.remove')"
                    @click="removeCode(item)"
                  />
                </div>
              </div>
            </li>
          </ul>

          <div v-if="customCodeQuota.limit > 0 && !affiliateDisabled" class="mt-4 flex flex-col gap-2 sm:flex-row sm:items-center">
            <UInput
              v-model="newCode"
              type="text"
              maxlength="32"
              class="flex-1"
              :placeholder="t('affiliate.customCodes.addPlaceholder')"
              data-testid="affiliate-custom-code-input"
              @keyup.enter="addCode"
            />
            <UButton
              icon="i-kubai-plus"
              class="min-h-11 shrink-0 justify-center sm:min-h-0"
              :loading="adding"
              :disabled="adding || !newCode.trim()"
              @click="addCode"
            >
              {{ adding ? t('affiliate.customCodes.adding') : t('affiliate.customCodes.addButton') }}
            </UButton>
          </div>
        </section>

        <section
          v-if="!isUnifiedWalletMode && showWithdrawalsTab"
          class="affiliate-section space-y-4 rounded-lg"
          data-testid="affiliate-wallet-actions"
        >
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="flex min-w-0 items-center gap-1.5">
              <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.wallet.title') }}</h2>
              <HelpTooltip :content="t('affiliate.wallet.description')" width-class="w-72" />
            </div>
            <div
              :class="
                withdrawalEnabled
                  ? 'grid grid-cols-2 gap-2.5 sm:flex sm:shrink-0 sm:items-center sm:justify-end'
                  : 'flex sm:shrink-0 sm:justify-end'
              "
            >
              <UButton
                v-if="withdrawalEnabled"
                color="primary"
                icon="i-kubai-banknote"
                class="min-h-11 justify-center sm:min-h-0"
                :disabled="debtBalance > 0"
                data-testid="affiliate-open-withdraw-btn"
                @click="handleQuickApplyWithdrawal"
              >
                {{ t('affiliate.wallet.applyWithdrawal') }}
              </UButton>
              <UButton
                :color="withdrawalEnabled ? 'neutral' : 'primary'"
                :variant="withdrawalEnabled ? 'outline' : 'solid'"
                icon="i-kubai-currency-dollar"
                class="min-h-11 justify-center sm:min-h-0"
                :loading="transferring"
                :disabled="transferring || detail.aff_quota <= 0"
                data-testid="affiliate-transfer-btn"
                @click="transferQuota"
              >
                {{ transferring ? t('affiliate.transfer.transferring') : t('affiliate.wallet.transferToBalance') }}
              </UButton>
            </div>
          </div>

          <UAlert
            v-if="withdrawalEnabled && debtBalance > 0"
            role="alert"
            color="error"
            variant="subtle"
            icon="i-kubai-octagon-alert"
            :title="t('affiliate.wallet.debtAlertTitle', { amount: formatCurrency(debtBalance) })"
            :description="t('affiliate.wallet.debtAlertDescription')"
            data-testid="affiliate-debt-alert"
          />

          <p v-if="detail.aff_quota <= 0 && !withdrawalEnabled" class="text-sm text-warning">
            {{ t('affiliate.transfer.empty') }}
          </p>
        </section>

        <section v-else-if="!isUnifiedWalletMode" class="affiliate-section rounded-lg">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="flex items-center gap-1.5">
              <h2 class="text-base font-semibold text-highlighted">{{ t('affiliate.transfer.title') }}</h2>
              <HelpTooltip :content="t('affiliate.transfer.description')" width-class="w-72" />
            </div>
            <UButton
              icon="i-kubai-currency-dollar"
              class="min-h-11 shrink-0 justify-center sm:min-h-0"
              :loading="transferring"
              :disabled="transferring || detail.aff_quota <= 0"
              data-testid="affiliate-transfer-btn"
              @click="transferQuota"
            >
              {{ transferring ? t('affiliate.transfer.transferring') : t('affiliate.transfer.button') }}
            </UButton>
          </div>
          <p v-if="detail.aff_quota <= 0" class="mt-3 text-sm text-warning">
            {{ t('affiliate.transfer.empty') }}
          </p>
        </section>

        <section class="affiliate-section rounded-2xl" data-testid="affiliate-records-section">
          <div class="flex flex-col gap-3 border-b border-default pb-4 sm:flex-row sm:items-center sm:justify-between">
            <div
              class="inline-flex w-full items-center gap-1 rounded-xl border border-default bg-elevated/70 p-1 sm:w-auto dark:bg-white/[0.04]"
              role="tablist"
              :aria-label="t('affiliate.records.title')"
            >
              <UButton
                type="button"
                role="tab"
                color="neutral"
                variant="ghost"
                size="sm"
                icon="i-kubai-receipt"
                :aria-selected="activeTab === 'records' ? 'true' : 'false'"
                class="min-h-9 flex-1 justify-center rounded-lg px-3.5 py-1.5 font-medium transition-colors duration-150 sm:flex-initial"
                :class="activeTab === 'records'
                  ? 'bg-default text-highlighted shadow-xs ring-1 ring-black/5 hover:bg-default dark:bg-white/12 dark:text-white dark:ring-white/15 dark:hover:bg-white/12'
                  : 'text-muted hover:bg-transparent hover:text-highlighted'"
                data-testid="affiliate-tab-records"
                @click="switchTab('records')"
              >
                <span>{{ t('affiliate.tabs.records') }}</span>
                <span
                  v-if="recordsLoaded"
                  class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-muted dark:bg-white/10"
                >
                  {{ formatCount(recordsTotal) }}
                </span>
              </UButton>
              <UButton
                type="button"
                role="tab"
                color="neutral"
                variant="ghost"
                size="sm"
                icon="i-kubai-users"
                :aria-selected="activeTab === 'invitees' ? 'true' : 'false'"
                class="min-h-9 flex-1 justify-center rounded-lg px-3.5 py-1.5 font-medium transition-colors duration-150 sm:flex-initial"
                :class="activeTab === 'invitees'
                  ? 'bg-default text-highlighted shadow-xs ring-1 ring-black/5 hover:bg-default dark:bg-white/12 dark:text-white dark:ring-white/15 dark:hover:bg-white/12'
                  : 'text-muted hover:bg-transparent hover:text-highlighted'"
                data-testid="affiliate-tab-invitees"
                @click="switchTab('invitees')"
              >
                <span>{{ t('affiliate.tabs.invitees') }}</span>
                <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-muted dark:bg-white/10">
                  {{ formatCount(detail.invitees.length) }}
                </span>
              </UButton>
              <UButton
                v-if="showWithdrawalsTab"
                type="button"
                role="tab"
                color="neutral"
                variant="ghost"
                size="sm"
                icon="i-kubai-banknote"
                :aria-selected="activeTab === 'withdrawals' ? 'true' : 'false'"
                class="min-h-9 flex-1 justify-center rounded-lg px-3.5 py-1.5 font-medium transition-colors duration-150 sm:flex-initial"
                :class="activeTab === 'withdrawals'
                  ? 'bg-default text-highlighted shadow-xs ring-1 ring-black/5 hover:bg-default dark:bg-white/12 dark:text-white dark:ring-white/15 dark:hover:bg-white/12'
                  : 'text-muted hover:bg-transparent hover:text-highlighted'"
                data-testid="affiliate-tab-withdrawals"
                @click="switchTab('withdrawals')"
              >
                <span>{{ t('affiliate.tabs.withdrawals') }}</span>
              </UButton>
            </div>

            <div v-if="activeTab === 'records'" class="flex items-center justify-end gap-2">
              <UButton
                color="neutral"
                variant="outline"
                size="sm"
                icon="i-kubai-rotate-cw"
                square
                class="min-h-10 min-w-10 shrink-0 justify-center sm:min-h-0 sm:min-w-0"
                :disabled="recordsLoading"
                :ui="{ leadingIcon: recordsLoading ? 'animate-spin motion-reduce:animate-none' : '' }"
                :title="t('common.refresh')"
                :aria-label="t('common.refresh')"
                data-testid="affiliate-records-refresh"
                @click="() => loadRebateRecords()"
              />
            </div>
          </div>

          <!-- Tab 1: 返利明细 -->
          <div v-if="activeTab === 'records'" class="mt-4 space-y-4" data-testid="affiliate-records-panel">
            <!-- Action segmented chips -->
            <div class="flex flex-wrap items-center justify-between gap-2.5">
              <div
                class="inline-flex max-w-full flex-wrap items-center gap-1 rounded-xl border border-default bg-elevated/60 p-1 dark:bg-white/[0.03]"
                role="group"
                :aria-label="t('affiliate.records.columns.typeSource')"
              >
                <UButton
                  v-for="opt in actionFilterOptions"
                  :key="opt.value || 'all'"
                  type="button"
                  size="xs"
                  :color="recordsFilters.action === opt.value ? 'primary' : 'neutral'"
                  :variant="recordsFilters.action === opt.value ? 'solid' : 'ghost'"
                  class="rounded-lg px-2.5 py-1.5 font-medium transition-colors duration-150"
                  :class="recordsFilters.action === opt.value ? 'shadow-xs' : 'text-muted hover:text-highlighted'"
                  :aria-pressed="recordsFilters.action === opt.value ? 'true' : 'false'"
                  :data-testid="`affiliate-action-chip-${opt.value || 'all'}`"
                  @click="selectRecordAction(opt.value)"
                >
                  {{ opt.label }}
                </UButton>
              </div>
              <UButton
                v-if="hasActiveRecordsFilter"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-kubai-rotate-ccw"
                :label="t('affiliate.records.filters.resetFilters')"
                data-testid="affiliate-records-reset"
                @click="resetRecordsFilters"
              />
            </div>

            <!-- Secondary filters: search, status, date range -->
            <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center">
              <SearchInput
                v-model="recordsFilters.search"
                class="min-w-0 flex-1 sm:max-w-xs"
                :placeholder="t('affiliate.records.filters.searchPlaceholder')"
                data-testid="affiliate-records-search"
                @update:model-value="handleRecordsSearchInput"
              />
              <div class="w-full sm:w-36">
                <Select
                  v-model="recordsFilters.status"
                  :options="statusFilterOptions"
                  :searchable="false"
                  :aria-label="t('affiliate.records.filters.statusAriaLabel')"
                  data-testid="affiliate-records-status-select"
                  @change="handleRecordsFilterChange"
                />
              </div>
              <div class="flex min-w-0 items-center gap-1.5 sm:w-auto">
                <DateRangePicker
                  v-model:start-date="recordsFilters.start_at"
                  v-model:end-date="recordsFilters.end_at"
                  class="min-w-0 flex-1 sm:w-56 sm:flex-initial"
                  trigger-class="h-10 rounded-xl max-sm:justify-start max-sm:text-sm max-sm:[&>span]:flex-1 max-sm:[&>span]:text-left"
                  @change="handleRecordsDateChange"
                />
                <UButton
                  v-if="recordsFilters.start_at || recordsFilters.end_at"
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  square
                  icon="i-kubai-x"
                  :title="t('affiliate.records.filters.clearDateRange')"
                  :aria-label="t('affiliate.records.filters.clearDateRange')"
                  data-testid="affiliate-records-clear-date"
                  @click="clearRecordsDateRange"
                />
              </div>
            </div>

            <!-- Active invitee drill-down filter chip -->
            <div
              v-if="selectedInvitee"
              class="flex flex-wrap items-center gap-2 rounded-xl border border-primary/25 bg-primary/8 px-3 py-2 text-xs text-primary dark:border-primary/30 dark:bg-primary/15"
              data-testid="affiliate-invitee-filter-chip"
            >
              <UIcon name="i-kubai-user-check" class="size-3.5 shrink-0" />
              <span class="min-w-0 flex-1 font-medium wrap-anywhere">
                {{ t('affiliate.records.filters.filteredByInvitee', { target: selectedInviteeLabel }) }}
              </span>
              <UButton
                color="primary"
                variant="ghost"
                size="xs"
                icon="i-kubai-x"
                :label="t('affiliate.records.filters.clearInviteeFilter')"
                data-testid="affiliate-clear-invitee-filter"
                @click="clearInviteeFilter"
              />
            </div>

            <!-- Persistent inline error alert (both empty-body failure & same-query refresh failure) -->
            <UAlert
              v-if="recordsError && !showRecordsSkeleton && !(recordsLoading && rebateRecords.length === 0)"
              role="alert"
              color="error"
              variant="subtle"
              orientation="horizontal"
              icon="i-kubai-circle-alert"
              :title="t('affiliate.records.loadFailed')"
              data-testid="affiliate-records-error"
            >
              <template #actions>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-kubai-rotate-cw"
                  @click="() => loadRebateRecords()"
                >
                  {{ t('common.refresh') }}
                </UButton>
              </template>
            </UAlert>

            <!-- Cold skeleton -->
            <div
              v-if="showRecordsSkeleton"
              class="space-y-2.5"
              role="status"
              aria-busy="true"
              :aria-label="t('common.loading')"
              data-testid="affiliate-records-skeleton"
            >
              <div
                v-for="i in 4"
                :key="i"
                class="h-14 animate-pulse motion-reduce:animate-none rounded-xl bg-elevated/60 ring ring-default"
              ></div>
            </div>

            <!-- Quiet cold-load spacer (<180ms) to avoid flashing empty state before delayed skeleton -->
            <div
              v-else-if="recordsLoading && rebateRecords.length === 0"
              class="min-h-48"
              aria-hidden="true"
              data-testid="affiliate-records-pending"
            ></div>

            <!-- Empty state (only when no blocking empty error) -->
            <div
              v-else-if="!recordsError && !recordsLoading && rebateRecords.length === 0"
              class="flex flex-col items-center justify-center gap-2.5 rounded-xl border border-dashed border-accented px-4 py-10 text-center"
              data-testid="affiliate-records-empty"
            >
              <UIcon name="i-kubai-receipt" class="size-8 text-dimmed" />
              <p class="text-sm text-muted">
                {{ hasActiveRecordsFilter ? t('affiliate.records.emptyFiltered') : t('affiliate.records.empty') }}
              </p>
              <UButton
                v-if="hasActiveRecordsFilter"
                color="neutral"
                variant="outline"
                size="sm"
                icon="i-kubai-rotate-ccw"
                :label="t('affiliate.records.filters.resetFilters')"
                @click="resetRecordsFilters"
              />
            </div>

            <!-- Records table + custom mobile cards -->
            <div
              v-else-if="rebateRecords.length > 0"
              class="space-y-3"
              :class="recordsLoading ? 'opacity-70 transition-opacity duration-150' : ''"
              data-testid="affiliate-records-table"
            >
              <DataTable
                :columns="rebateColumns"
                :data="rebateRecords"
                :sticky-first-column="false"
                :sticky-actions-column="false"
                row-key="id"
              >
                <template #cell-typeSource="{ row }">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <UBadge :color="recordActionBadgeColor(row.action)" variant="subtle" size="sm">
                      {{ recordActionLabel(row.action) }}
                    </UBadge>
                    <UBadge
                      v-if="row.action !== 'transfer' && row.source_type"
                      color="neutral"
                      variant="outline"
                      size="xs"
                    >
                      {{ recordSourceLabel(row.source_type) }}
                    </UBadge>
                  </div>
                </template>

                <template #cell-invitee="{ row }">
                  <div v-if="row.action === 'transfer'" class="inline-flex items-center gap-1.5 text-sm text-muted">
                    <UIcon name="i-kubai-wallet" class="size-3.5 shrink-0 text-primary" />
                    <span>{{ t('affiliate.records.selfTransferLabel') }}</span>
                  </div>
                  <div v-else class="min-w-0 space-y-0.5">
                    <div class="max-w-56 truncate font-medium text-highlighted wrap-anywhere">
                      {{ row.invitee_email || '-' }}
                    </div>
                    <div v-if="row.invitee_username" class="max-w-56 truncate text-xs text-muted wrap-anywhere">
                      {{ row.invitee_username }}
                    </div>
                  </div>
                </template>

                <template #cell-principal="{ row }">
                  <div v-if="row.action === 'transfer'" class="space-y-0.5 text-xs tabular-nums">
                    <template v-if="row.snapshot_available && (row.balance_after != null || row.available_quota_after != null)">
                      <div v-if="row.balance_after != null" class="text-highlighted">
                        <span class="text-muted">{{ t('affiliate.records.balanceAfter') }}:</span>
                        {{ formatCurrency(row.balance_after) }}
                      </div>
                      <div v-if="row.available_quota_after != null" class="text-muted">
                        <span>{{ t('affiliate.records.availableAfter') }}:</span>
                        {{ formatCurrency(row.available_quota_after) }}
                      </div>
                    </template>
                    <span v-else class="text-dimmed">—</span>
                  </div>
                  <div v-else-if="row.order_amount != null && Number(row.order_amount) > 0" class="space-y-0.5 tabular-nums">
                    <div class="font-medium text-highlighted">{{ formatCurrency(row.order_amount) }}</div>
                    <div class="text-[11px] text-muted">{{ t('affiliate.records.principalLabel') }}</div>
                  </div>
                  <span v-else class="text-dimmed">—</span>
                </template>

                <template #cell-amount="{ row }">
                  <span
                    class="font-semibold tabular-nums"
                    :class="recordAmountClass(row)"
                    :data-testid="`affiliate-record-amount-${row.id}`"
                  >
                    {{ formatSignedRecordAmount(row) }}
                  </span>
                </template>

                <template #cell-status="{ row }">
                  <div class="space-y-1">
                    <div class="inline-flex items-center gap-1">
                      <UBadge :color="recordStatusBadgeColor(row.status)" variant="subtle" size="sm">
                        {{ recordStatusLabel(row.status) }}
                      </UBadge>
                      <HelpTooltip
                        v-if="row.status === 'frozen' && row.frozen_until"
                        trigger="auto"
                        :content="t('affiliate.records.frozenTooltip', { time: formatDateTime(row.frozen_until) })"
                        :aria-label="t('affiliate.records.frozenUntilShort', { time: formatDateTime(row.frozen_until) })"
                      />
                    </div>
                    <p
                      v-if="row.status === 'frozen' && row.frozen_until"
                      class="text-[11px] tabular-nums text-warning"
                    >
                      {{ t('affiliate.records.frozenUntilShort', { time: formatDateTime(row.frozen_until) }) }}
                    </p>
                  </div>
                </template>

                <template #cell-created_at="{ row }">
                  <span class="tabular-nums text-xs text-muted sm:text-sm">
                    {{ formatDateTime(row.created_at) || '-' }}
                  </span>
                </template>

                <template #mobile-card="{ row }">
                  <div class="space-y-2.5" :data-testid="`affiliate-record-card-${row.id}`">
                    <div class="flex items-start justify-between gap-2">
                      <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                        <UBadge :color="recordActionBadgeColor(row.action)" variant="subtle" size="sm">
                          {{ recordActionLabel(row.action) }}
                        </UBadge>
                        <UBadge
                          v-if="row.action !== 'transfer' && row.source_type"
                          color="neutral"
                          variant="outline"
                          size="xs"
                        >
                          {{ recordSourceLabel(row.source_type) }}
                        </UBadge>
                      </div>
                      <span
                        class="shrink-0 text-base font-semibold tabular-nums"
                        :class="recordAmountClass(row)"
                      >
                        {{ formatSignedRecordAmount(row) }}
                      </span>
                    </div>

                    <div class="space-y-1.5 rounded-lg bg-elevated/45 px-3 py-2 text-xs">
                      <div class="flex items-start justify-between gap-3">
                        <span class="shrink-0 text-muted">{{ t('affiliate.records.columns.invitee') }}</span>
                        <div v-if="row.action === 'transfer'" class="min-w-0 text-right text-default">
                          {{ t('affiliate.records.selfTransferLabel') }}
                        </div>
                        <div v-else class="min-w-0 text-right wrap-anywhere">
                          <div class="font-medium text-highlighted">{{ row.invitee_email || '-' }}</div>
                          <div v-if="row.invitee_username" class="text-[11px] text-muted">{{ row.invitee_username }}</div>
                        </div>
                      </div>

                      <div class="flex items-start justify-between gap-3">
                        <span class="shrink-0 text-muted">{{ t('affiliate.records.columns.principal') }}</span>
                        <div v-if="row.action === 'transfer'" class="min-w-0 text-right tabular-nums">
                          <template v-if="row.snapshot_available && (row.balance_after != null || row.available_quota_after != null)">
                            <div v-if="row.balance_after != null" class="text-highlighted">
                              {{ t('affiliate.records.balanceAfter') }}: {{ formatCurrency(row.balance_after) }}
                            </div>
                            <div v-if="row.available_quota_after != null" class="text-[11px] text-muted">
                              {{ t('affiliate.records.availableAfter') }}: {{ formatCurrency(row.available_quota_after) }}
                            </div>
                          </template>
                          <span v-else class="text-dimmed">—</span>
                        </div>
                        <span
                          v-else-if="row.order_amount != null && Number(row.order_amount) > 0"
                          class="font-medium tabular-nums text-highlighted"
                        >
                          {{ formatCurrency(row.order_amount) }}
                        </span>
                        <span v-else class="text-dimmed">—</span>
                      </div>
                    </div>

                    <div class="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                      <div class="flex flex-wrap items-center gap-1.5">
                        <UBadge :color="recordStatusBadgeColor(row.status)" variant="subtle" size="xs">
                          {{ recordStatusLabel(row.status) }}
                        </UBadge>
                        <span
                          v-if="row.status === 'frozen' && row.frozen_until"
                          class="text-[11px] tabular-nums text-warning"
                        >
                          {{ t('affiliate.records.frozenUntilShort', { time: formatDateTime(row.frozen_until) }) }}
                        </span>
                      </div>
                      <span class="text-[11px] tabular-nums text-muted">
                        {{ formatDateTime(row.created_at) || '-' }}
                      </span>
                    </div>
                  </div>
                </template>
              </DataTable>
            </div>

            <Pagination
              v-if="recordsTotal > 0 && !showRecordsSkeleton && !(recordsLoading && rebateRecords.length === 0) && !(recordsError && rebateRecords.length === 0)"
              :page="recordsPagination.page"
              :total="recordsTotal"
              :page-size="recordsPagination.page_size"
              @update:page="handleRecordsPageChange"
              @update:pageSize="handleRecordsPageSizeChange"
            />
          </div>

          <!-- Tab 2: 邀请记录 -->
          <div v-else-if="activeTab === 'invitees'" class="mt-4" data-testid="affiliate-invitees-panel">
            <div v-if="detail.invitees.length === 0" class="rounded-xl border border-dashed border-accented p-6 text-center text-sm text-muted">
              {{ t('affiliate.invitees.empty') }}
            </div>
            <div v-else>
              <DataTable
                :columns="inviteeColumns"
                :data="detail.invitees"
                :sticky-first-column="false"
                :sticky-actions-column="false"
                row-key="user_id"
              >
                <template #cell-email="{ value }">
                  <span class="text-highlighted wrap-anywhere">{{ value || '-' }}</span>
                </template>
                <template #cell-username="{ value }">
                  <span class="text-default wrap-anywhere">{{ value || '-' }}</span>
                </template>
                <template #cell-total_rebate="{ value }">
                  <span class="font-medium tabular-nums text-success">{{ formatCurrency(value) }}</span>
                </template>
                <template #cell-created_at="{ value }">
                  <span class="tabular-nums text-default">{{ formatDateTime(value) || '-' }}</span>
                </template>
                <template #cell-actions="{ row }">
                  <div class="flex justify-end">
                    <UButton
                      color="primary"
                      variant="ghost"
                      size="xs"
                      trailing-icon="i-kubai-arrow-right"
                      :label="t('affiliate.records.viewInviteeRecords')"
                      :data-testid="`invitee-view-rebates-${row.user_id}`"
                      @click="drillDownInvitee(row)"
                    />
                  </div>
                </template>
              </DataTable>
            </div>
          </div>

          <!-- Tab 3: 提现与收款 (async-loaded strictly for eligible main-origin users) -->
          <div v-else-if="activeTab === 'withdrawals' && showWithdrawalsTab" class="mt-4" data-testid="affiliate-withdrawals-panel-slot">
            <AffiliateWithdrawalsTab
              ref="withdrawalsTabRef"
              :show-header-summary="false"
              :read-only="!withdrawalEnabled"
              :allow-cancel-when-read-only="true"
              :debt-balance="debtBalance"
              :initial-summary="affiliateInitialWithdrawalSummary"
              @overview-changed="handleWithdrawalOverviewChanged"
            />
          </div>
        </section>
      </template>

      <UAlert
        v-else-if="loadError"
        role="alert"
        color="error"
        variant="subtle"
        orientation="horizontal"
        icon="i-kubai-circle-alert"
        :title="t('affiliate.loadFailed')"
        data-testid="affiliate-error"
      >
        <template #actions>
          <UButton color="neutral" variant="outline" size="sm" icon="i-kubai-rotate-cw" @click="() => loadAffiliateDetail()">
            {{ t('common.refresh') }}
          </UButton>
        </template>
      </UAlert>
    </div>
    <ConfirmDialog
      :show="pendingDelete !== null"
      :title="t('affiliate.customCodes.remove')"
      :message="pendingDelete ? t('affiliate.customCodes.removeConfirm', { code: pendingDelete.code }) : ''"
      danger
      @confirm="confirmRemoveCode"
      @cancel="pendingDelete = null"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import DataTable from '@/components/common/DataTable.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Column } from '@/components/common/types'
import type AffiliateWithdrawalsTabType from '@/components/user/affiliate/AffiliateWithdrawalsTab.vue'
import userAPI from '@/api/user'
import type { WithdrawalSummary } from '@/types/payout'
import type {
  AffiliateInvitee,
  AffiliateRecordAction,
  AffiliateRecordSourceType,
  AffiliateRecordStatus,
  UserAffiliateCode,
  UserAffiliateDetail,
  UserAffiliateRecord,
  UserAffiliateRecordsResponse,
} from '@/types'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useClipboard } from '@/composables/useClipboard'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { formatCurrency, formatDateTime } from '@/utils/format'
import { extractApiErrorMessage } from '@/utils/apiError'
import { isTenantIsolatedUser } from '@/utils/tenantProfile'
import { ensureLocaleScopes } from '@/i18n/scopes'

const UnifiedWalletBanner = defineAsyncComponent(() =>
  import('@/components/user/affiliate/unifiedWalletBannerLoader').then((m) => m.loadUnifiedWalletBanner()),
)
const AffiliateWithdrawalsTab = defineAsyncComponent(async () => {
  await ensureLocaleScopes(['payout'])
  return import('@/components/user/affiliate/AffiliateWithdrawalsTab.vue')
})

type AffiliateTab = 'records' | 'invitees' | 'withdrawals'
type BadgeColor = 'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()

const AFFILIATE_CACHE_KEY = 'user:affiliate:detail'
const AFFILIATE_RECORDS_CACHE_KEY = 'user:affiliate:records:default'
const cachedDetail = getViewCache<UserAffiliateDetail>(AFFILIATE_CACHE_KEY)
const cachedRecords = getViewCache<UserAffiliateRecordsResponse>(AFFILIATE_RECORDS_CACHE_KEY)

const loading = ref(!cachedDetail)
const loadError = ref(false)
const transferring = ref(false)
const detail = ref<UserAffiliateDetail | null>(cachedDetail ?? null)
const showSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => detail.value !== null,
})
const newCode = ref('')
const adding = ref(false)
const deletingId = ref<number | null>(null)
const copiedCodeKey = ref<string | null>(null)
let copiedCodeTimer: ReturnType<typeof setTimeout> | null = null
const pendingDelete = ref<UserAffiliateCode | null>(null)

const activeTab = ref<AffiliateTab>('records')
const withdrawalsTabRef = ref<InstanceType<typeof AffiliateWithdrawalsTabType> | null>(null)
const pendingOpenApplyModal = ref(false)
const showLegacyWithdrawals = ref(false)
const rebateRecords = ref<UserAffiliateRecord[]>(cachedRecords?.items ?? [])
const recordsTotal = ref(cachedRecords?.total ?? 0)
const recordsLoaded = ref(Boolean(cachedRecords))
const recordsLoading = ref(!cachedRecords)
const recordsError = ref(false)
const showRecordsSkeleton = useDelayedLoading(recordsLoading, {
  delayMs: 180,
  hasData: () => rebateRecords.value.length > 0,
})
const recordsPagination = reactive({
  page: cachedRecords?.page ?? 1,
  page_size: cachedRecords?.page_size ?? 20,
})
const recordsFilters = reactive<{
  action: AffiliateRecordAction | ''
  status: AffiliateRecordStatus | ''
  search: string
  start_at: string
  end_at: string
  source_user_id: number | null
}>({
  action: '',
  status: '',
  search: '',
  start_at: '',
  end_at: '',
  source_user_id: null,
})
const selectedInvitee = ref<AffiliateInvitee | null>(null)
let recordsLoadSeq = 0
let recordsSearchTimer: ReturnType<typeof setTimeout> | null = null

function buildRecordsQueryKey(): string {
  return JSON.stringify({
    page: recordsPagination.page,
    page_size: recordsPagination.page_size,
    action: recordsFilters.action,
    status: recordsFilters.status,
    search: recordsFilters.search.trim(),
    start_at: recordsFilters.start_at,
    end_at: recordsFilters.end_at,
    source_user_id: recordsFilters.source_user_id,
  })
}

let lastLoadedRecordsQueryKey = cachedRecords ? buildRecordsQueryKey() : ''

const inviteeColumns = computed<Column[]>(() => [
  { key: 'email', label: t('affiliate.invitees.columns.email') },
  { key: 'username', label: t('affiliate.invitees.columns.username') },
  { key: 'total_rebate', label: t('affiliate.invitees.columns.rebate') },
  { key: 'created_at', label: t('affiliate.invitees.columns.joinedAt') },
  { key: 'actions', label: t('affiliate.invitees.columns.actions'), class: 'text-right' },
])

const rebateColumns = computed<Column[]>(() => [
  { key: 'typeSource', label: t('affiliate.records.columns.typeSource') },
  { key: 'invitee', label: t('affiliate.records.columns.invitee') },
  { key: 'principal', label: t('affiliate.records.columns.principal') },
  { key: 'amount', label: t('affiliate.records.columns.amount') },
  { key: 'status', label: t('affiliate.records.columns.status') },
  { key: 'created_at', label: t('affiliate.records.columns.createdAt') },
])

const actionFilterOptions = computed<Array<{ value: AffiliateRecordAction | ''; label: string }>>(() => [
  { value: '', label: t('affiliate.records.actions.all') },
  { value: 'accrue', label: t('affiliate.records.actions.accrue') },
  { value: 'transfer', label: t('affiliate.records.actions.transfer') },
  { value: 'refund_reversal', label: t('affiliate.records.actions.refund_reversal') },
])

const statusFilterOptions = computed<Array<{ value: AffiliateRecordStatus | ''; label: string }>>(() => [
  { value: '', label: t('affiliate.records.statuses.all') },
  { value: 'available', label: t('affiliate.records.statuses.available') },
  { value: 'frozen', label: t('affiliate.records.statuses.frozen') },
  { value: 'transferred', label: t('affiliate.records.statuses.transferred') },
  { value: 'reversed', label: t('affiliate.records.statuses.reversed') },
])

const hasActiveRecordsFilter = computed(() =>
  Boolean(
    recordsFilters.action ||
    recordsFilters.status ||
    recordsFilters.search.trim() ||
    recordsFilters.start_at ||
    recordsFilters.end_at ||
    recordsFilters.source_user_id,
  ),
)

const selectedInviteeLabel = computed(() => {
  if (!selectedInvitee.value) return ''
  return (
    selectedInvitee.value.email ||
    selectedInvitee.value.username ||
    `#${selectedInvitee.value.user_id}`
  )
})

const customCodes = computed<UserAffiliateCode[]>(() => detail.value?.custom_codes ?? [])
const customCodeQuota = computed(() => detail.value?.custom_code_quota ?? { max: 9, used: 0, limit: 9 })
const isTenantIsolatedContext = computed(() =>
  Boolean(
    appStore.isTenantIsolated ||
      appStore.cachedPublicSettings?.tenant_isolated ||
      isTenantIsolatedUser(authStore.user),
  ),
)
const isUnifiedWalletMode = computed(
  () =>
    !isTenantIsolatedContext.value &&
    Boolean(detail.value?.wallet_mode && detail.value.wallet_mode !== 'affiliate'),
)
const withdrawalEnabled = computed(
  () =>
    !isTenantIsolatedContext.value &&
    !isUnifiedWalletMode.value &&
    Boolean(detail.value?.withdrawal_enabled),
)
const hasWithdrawalHistory = computed(
  () =>
    !isTenantIsolatedContext.value &&
    !isUnifiedWalletMode.value &&
    Boolean(detail.value?.has_withdrawal_history),
)
const showWithdrawalsTab = computed(() => withdrawalEnabled.value || hasWithdrawalHistory.value)
const debtBalance = computed(() => Math.max(0, Number(detail.value?.debt_balance ?? 0)))
const legacyPendingCount = computed(() =>
  Math.max(0, Math.trunc(Number(detail.value?.legacy_pending_withdrawal_count ?? 0))),
)
const effectiveAffiliatePaidWithdrawn = computed(() => {
  const paid = detail.value?.paid_withdrawn
  if (paid != null && Number.isFinite(Number(paid))) {
    return Math.max(0, Number(paid))
  }
  return Math.max(0, Number(detail.value?.aff_total_withdrawn ?? 0))
})
const effectiveAffiliateClawbackDeducted = computed(() => {
  const clawback = detail.value?.clawback_deducted
  if (clawback != null && Number.isFinite(Number(clawback))) {
    return Math.max(0, Number(clawback))
  }
  return 0
})
const affiliateInitialWithdrawalSummary = computed<Partial<WithdrawalSummary> | null>(() => {
  if (!detail.value) return null
  return {
    available_commission: Number(detail.value.aff_quota ?? 0),
    frozen_commission: Number(detail.value.aff_frozen_quota ?? 0),
    pending_withdrawal: Number(detail.value.aff_pending_withdrawal ?? 0),
    total_withdrawn: Number(detail.value.aff_total_withdrawn ?? 0),
    ...(detail.value.paid_withdrawn != null ? { paid_withdrawn: Number(detail.value.paid_withdrawn) } : {}),
    ...(detail.value.clawback_deducted != null
      ? { clawback_deducted: Number(detail.value.clawback_deducted) }
      : {}),
    debt_balance: debtBalance.value,
    min_withdrawal_amount: Number(detail.value.min_withdrawal_amount ?? 10),
    pending_count: 0,
  }
})
const affiliateDisabled = computed(() => {
  if (!appStore.isTenantIsolated && isTenantIsolatedUser(authStore.user)) {
    return authStore.user?.tenant_profile?.affiliate_enabled !== true
  }
  if (appStore.cachedPublicSettings == null) return false
  if (typeof appStore.effectiveAffiliateEnabled === 'boolean') {
    return !appStore.effectiveAffiliateEnabled
  }
  return appStore.cachedPublicSettings?.affiliate_enabled === false
})

const inviteLink = computed(() => {
  if (!detail.value) return ''
  if (typeof window === 'undefined') return `/register?aff=${encodeURIComponent(detail.value.aff_code)}`
  return `${window.location.origin}/register?aff=${encodeURIComponent(detail.value.aff_code)}`
})

// Rebate rate is a percentage in the range [0, 100]; backend already clamps it.
// We trim trailing zeros (e.g. 20.00 → "20", 12.50 → "12.5") for a cleaner UI.
const formattedRebateRate = computed(() => {
  const v = detail.value?.effective_rebate_rate_percent ?? 0
  const rounded = Math.round(v * 100) / 100
  return Number.isInteger(rounded) ? String(rounded) : rounded.toString()
})

function formatCount(value: number): string {
  return value.toLocaleString()
}

function userTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

function isDefaultRecordsQuery(): boolean {
  return (
    recordsPagination.page === 1 &&
    recordsPagination.page_size === 20 &&
    !hasActiveRecordsFilter.value
  )
}

function recordActionLabel(action: AffiliateRecordAction): string {
  return t(`affiliate.records.actions.${action}`)
}

function recordActionBadgeColor(action: AffiliateRecordAction): BadgeColor {
  if (action === 'accrue') return 'success'
  if (action === 'transfer') return 'primary'
  return 'error'
}

function recordSourceLabel(sourceType: AffiliateRecordSourceType): string {
  return t(`affiliate.records.sources.${sourceType}`)
}

function recordStatusLabel(status: AffiliateRecordStatus): string {
  return t(`affiliate.records.statuses.${status}`)
}

function recordStatusBadgeColor(status: AffiliateRecordStatus): BadgeColor {
  if (status === 'available') return 'success'
  if (status === 'frozen') return 'warning'
  if (status === 'reversed') return 'error'
  return 'neutral'
}

function recordAmountClass(row: UserAffiliateRecord): string {
  if (row.action === 'accrue' && Number(row.amount) >= 0) return 'text-success'
  if (row.action === 'transfer') return 'text-primary'
  return 'text-error'
}

function formatSignedRecordAmount(row: UserAffiliateRecord): string {
  const numeric = Number(row.amount || 0)
  const absFormatted = formatCurrency(Math.abs(numeric))
  if (row.action === 'accrue' && numeric >= 0) return `+${absFormatted}`
  return `-${absFormatted}`
}

function switchTab(tab: AffiliateTab): void {
  if (tab === 'withdrawals' && !showWithdrawalsTab.value) return
  activeTab.value = tab
}

async function handleQuickApplyWithdrawal(): Promise<void> {
  if (!withdrawalEnabled.value || debtBalance.value > 0) return
  activeTab.value = 'withdrawals'
  pendingOpenApplyModal.value = true
  await nextTick()
  if (withdrawalsTabRef.value) {
    pendingOpenApplyModal.value = false
    await withdrawalsTabRef.value.ensureLoaded()
    withdrawalsTabRef.value.openApplyModal()
  }
}

watch(withdrawalsTabRef, async (panel) => {
  if (!panel || !pendingOpenApplyModal.value) return
  pendingOpenApplyModal.value = false
  await panel.ensureLoaded()
  panel.openApplyModal()
})

watch(showWithdrawalsTab, (visible) => {
  if (!visible && activeTab.value === 'withdrawals') {
    activeTab.value = 'records'
  }
})

async function handleWithdrawalOverviewChanged(): Promise<void> {
  invalidateViewCache('user:affiliate')
  await Promise.all([loadAffiliateDetail(true), loadRebateRecords(true)])
}

async function loadRebateRecords(silent = false): Promise<void> {
  if (typeof userAPI.getAffiliateRecords !== 'function') {
    recordsLoading.value = false
    recordsLoaded.value = true
    return
  }
  const isSilent = silent === true
  const seq = ++recordsLoadSeq
  const cacheGen = getViewCacheGeneration()
  const cacheable = isDefaultRecordsQuery()
  const queryKey = buildRecordsQueryKey()
  if (!isSilent) {
    recordsLoading.value = true
  }
  recordsError.value = false
  try {
    const next = await userAPI.getAffiliateRecords({
      page: recordsPagination.page,
      page_size: recordsPagination.page_size,
      action: recordsFilters.action || undefined,
      status: recordsFilters.status || undefined,
      source_user_id: recordsFilters.source_user_id ?? undefined,
      search: recordsFilters.search.trim() || undefined,
      start_at: recordsFilters.start_at || undefined,
      end_at: recordsFilters.end_at || undefined,
      timezone: recordsFilters.start_at || recordsFilters.end_at ? userTimezone() : undefined,
    })
    if (seq !== recordsLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    const items = next.items ?? []
    const total = next.total ?? 0
    const effectivePageSize = next.page_size > 0 ? next.page_size : recordsPagination.page_size
    const maxPage = total > 0 ? Math.max(1, next.pages > 0 ? next.pages : Math.ceil(total / effectivePageSize)) : 1
    if (total > 0 && recordsPagination.page > maxPage && items.length === 0) {
      recordsPagination.page = maxPage
      void loadRebateRecords(isSilent)
      return
    }
    rebateRecords.value = items
    recordsTotal.value = total
    recordsLoaded.value = true
    recordsError.value = false
    lastLoadedRecordsQueryKey = queryKey
    if (cacheable) {
      setViewCache(AFFILIATE_RECORDS_CACHE_KEY, next, { generation: cacheGen })
    }
  } catch (error) {
    if (seq !== recordsLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    const isQueryChange = lastLoadedRecordsQueryKey !== '' && queryKey !== lastLoadedRecordsQueryKey
    if (isQueryChange) {
      rebateRecords.value = []
      recordsTotal.value = 0
      lastLoadedRecordsQueryKey = ''
    }
    recordsError.value = true
    if (!isSilent || rebateRecords.value.length === 0 || isQueryChange) {
      appStore.showError(extractApiErrorMessage(error, t('affiliate.records.loadFailed')))
    }
  } finally {
    if (seq === recordsLoadSeq) {
      recordsLoading.value = false
    }
  }
}

function selectRecordAction(action: AffiliateRecordAction | ''): void {
  if (recordsFilters.action === action) return
  recordsFilters.action = action
  recordsPagination.page = 1
  void loadRebateRecords()
}

function handleRecordsFilterChange(): void {
  recordsPagination.page = 1
  void loadRebateRecords()
}

function handleRecordsSearchInput(): void {
  if (recordsSearchTimer) clearTimeout(recordsSearchTimer)
  recordsSearchTimer = setTimeout(() => {
    recordsPagination.page = 1
    void loadRebateRecords()
  }, 250)
}

function handleRecordsDateChange(): void {
  recordsPagination.page = 1
  void loadRebateRecords()
}

function clearRecordsDateRange(): void {
  recordsFilters.start_at = ''
  recordsFilters.end_at = ''
  recordsPagination.page = 1
  void loadRebateRecords()
}

function drillDownInvitee(invitee: AffiliateInvitee): void {
  if (recordsSearchTimer) {
    clearTimeout(recordsSearchTimer)
    recordsSearchTimer = null
  }
  selectedInvitee.value = invitee
  recordsFilters.source_user_id = invitee.user_id
  recordsFilters.action = ''
  recordsFilters.status = ''
  recordsFilters.search = ''
  recordsPagination.page = 1
  activeTab.value = 'records'
  void loadRebateRecords()
}

function clearInviteeFilter(): void {
  selectedInvitee.value = null
  recordsFilters.source_user_id = null
  recordsPagination.page = 1
  void loadRebateRecords()
}

function resetRecordsFilters(): void {
  if (recordsSearchTimer) {
    clearTimeout(recordsSearchTimer)
    recordsSearchTimer = null
  }
  recordsFilters.action = ''
  recordsFilters.status = ''
  recordsFilters.search = ''
  recordsFilters.start_at = ''
  recordsFilters.end_at = ''
  recordsFilters.source_user_id = null
  selectedInvitee.value = null
  recordsPagination.page = 1
  void loadRebateRecords()
}

function handleRecordsPageChange(page: number): void {
  recordsPagination.page = page
  void loadRebateRecords()
}

function handleRecordsPageSizeChange(size: number): void {
  recordsPagination.page_size = size
  recordsPagination.page = 1
  void loadRebateRecords()
}

async function loadAffiliateDetail(silent = false): Promise<void> {
  const isSilent = silent === true
  const cacheGen = getViewCacheGeneration()
  if (!isSilent) {
    loading.value = true
  }
  loadError.value = false
  try {
    const next = await userAPI.getAffiliateDetail()
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    detail.value = next
    setViewCache(AFFILIATE_CACHE_KEY, next, { generation: cacheGen })
  } catch (error) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    if (!detail.value) {
      loadError.value = true
    }
    if (!isSilent || !detail.value) {
      appStore.showError(extractApiErrorMessage(error, t('affiliate.loadFailed')))
    }
  } finally {
    if (!isSilent) {
      loading.value = false
    }
  }
}

async function copyCode(): Promise<void> {
  if (!detail.value?.aff_code) return
  await copyToClipboard(detail.value.aff_code, t('affiliate.codeCopied'))
}

async function copyInviteLink(): Promise<void> {
  if (!inviteLink.value) return
  await copyToClipboard(inviteLink.value, t('affiliate.linkCopied'))
}

async function copyAny(code: string, key: string): Promise<void> {
  const ok = await copyToClipboard(code, t('affiliate.customCodes.copied'))
  if (!ok) return
  copiedCodeKey.value = key
  if (copiedCodeTimer) clearTimeout(copiedCodeTimer)
  copiedCodeTimer = setTimeout(() => {
    if (copiedCodeKey.value === key) copiedCodeKey.value = null
    copiedCodeTimer = null
  }, 1800)
}

async function addCode(): Promise<void> {
  const code = newCode.value.trim().toUpperCase()
  if (!code || adding.value) return
  if (!/^[A-Z0-9_-]{4,32}$/.test(code)) {
    appStore.showError(t('affiliate.customCodes.invalidFormat'))
    return
  }
  adding.value = true
  try {
    await userAPI.createUserAffiliateCode(code)
    invalidateViewCache('user:affiliate')
    newCode.value = ''
    appStore.showSuccess(t('affiliate.customCodes.createSuccess'))
    await loadAffiliateDetail(true)
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.customCodes.createFailed')))
  } finally {
    adding.value = false
  }
}

function removeCode(item: UserAffiliateCode): void {
  pendingDelete.value = item
}

async function confirmRemoveCode(): Promise<void> {
  const item = pendingDelete.value
  if (!item || deletingId.value !== null) return
  deletingId.value = item.id
  try {
    await userAPI.deleteUserAffiliateCode(item.id)
    invalidateViewCache('user:affiliate')
    pendingDelete.value = null
    appStore.showSuccess(t('affiliate.customCodes.deleteSuccess'))
    await loadAffiliateDetail(true)
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.customCodes.deleteFailed')))
  } finally {
    deletingId.value = null
  }
}

async function transferQuota(): Promise<void> {
  if (!detail.value || detail.value.aff_quota <= 0 || transferring.value) return
  transferring.value = true
  try {
    const resp = await userAPI.transferAffiliateQuota()
    invalidateViewCache('user:affiliate')
    invalidateViewCache('user:billing')
    invalidateViewCache('user:dashboard')
    appStore.showSuccess(t('affiliate.transfer.success', { amount: formatCurrency(resp.transferred_quota) }))
    await Promise.all([
      loadAffiliateDetail(true),
      loadRebateRecords(true),
      authStore.refreshUser({ force: true }).catch(() => undefined),
    ])
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('affiliate.transferFailed')))
  } finally {
    transferring.value = false
  }
}

onMounted(() => {
  void loadAffiliateDetail(Boolean(cachedDetail))
  void loadRebateRecords(Boolean(cachedRecords))
})

onUnmounted(() => {
  if (recordsSearchTimer) {
    clearTimeout(recordsSearchTimer)
    recordsSearchTimer = null
  }
  if (copiedCodeTimer) {
    clearTimeout(copiedCodeTimer)
    copiedCodeTimer = null
  }
})
</script>

<style scoped>
/* Sections as cards; the four figures as one joined strip. */
.affiliate-section { padding: 20px; border-radius: 16px; background: var(--ui-bg); box-shadow: var(--app-shadow-card); }
.affiliate-metrics { overflow: hidden; border-radius: 16px; box-shadow: var(--app-shadow-card); }
.console-signal .affiliate-metrics.signal-affiliate-metrics { border-block: 0; }
.console-signal .affiliate-metrics > .card { box-shadow: none; }
@media (min-width: 640px) { .affiliate-section { padding: 24px; } }
</style>

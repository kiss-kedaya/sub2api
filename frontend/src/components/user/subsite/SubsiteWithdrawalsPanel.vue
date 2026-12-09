<template>
  <div class="space-y-4 sm:space-y-5" data-testid="subsite-panel-withdrawals">
    <!-- Section 1: Header & 4-Metric Wallet Summary -->
    <div class="surface-card space-y-4 p-4 sm:p-5">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div class="flex min-w-0 items-start gap-3">
          <div class="icon-orb-primary mt-0.5 flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
            <UIcon name="i-lucide-banknote-arrow-up" class="size-5" />
          </div>
          <div class="min-w-0 space-y-1">
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.finance.withdrawals.title') }}
            </h2>
            <p class="text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.description') }}
            </p>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2 sm:shrink-0">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-settings-2"
            class="flex-1 justify-center sm:flex-initial"
            :label="t('subsiteAdmin.finance.withdrawals.configShortcutButton')"
            data-testid="scroll-payout-config-btn"
            @click="scrollToPayoutConfig"
          />
          <UButton
            color="primary"
            icon="i-lucide-banknote-arrow-up"
            class="flex-1 justify-center sm:flex-initial"
            :disabled="readOnly || effectiveSummary.debt_balance > 0"
            :label="t('subsiteAdmin.finance.withdrawals.applyButton')"
            data-testid="open-withdrawal-apply-btn"
            @click="() => openApplyModal()"
          />
        </div>
      </div>

      <!-- Debt Blocker Alert (rendered directly without empty wrapper to prevent space-y double gap) -->
      <UAlert
        v-if="effectiveSummary.debt_balance > 0"
        color="error"
        variant="subtle"
        role="alert"
        icon="i-lucide-alert-octagon"
        :title="t('subsiteAdmin.finance.withdrawals.debtAlertTitle', { amount: formatSubsiteUsd(effectiveSummary.debt_balance, 2) })"
        :description="t('subsiteAdmin.finance.withdrawals.debtAlertDescription')"
        data-testid="withdrawal-debt-alert"
      />

      <!-- 4-Metric KPI Strip: 2x2 mobile / 4-col desktop, break-words never truncate on balances -->
      <div class="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4" data-testid="withdrawal-kpi-strip">
        <div
          class="flex min-w-0 flex-col rounded-xl border border-success/25 bg-success/[0.04] p-3.5 sm:p-4 dark:bg-success/[0.07]"
          data-testid="kpi-available-commission"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-lucide-wallet" class="size-3.5 shrink-0 text-success sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('subsiteAdmin.finance.withdrawals.kpi.availableCommission') }}</span>
          </p>
          <p class="amount amount-positive mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums sm:text-2xl">
            {{ formatSubsiteUsd(effectiveSummary.available_commission, 2) }}
          </p>
          <p class="mt-auto pt-1.5 text-[11px] tabular-nums text-muted sm:text-xs">
            {{ t('subsiteAdmin.finance.withdrawals.kpi.minHint', { amount: formatSubsiteUsd(effectiveSummary.min_withdrawal_amount, 2) }) }}
          </p>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-pending-withdrawal"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-lucide-clock-3" class="size-3.5 shrink-0 text-warning sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('subsiteAdmin.finance.withdrawals.kpi.pendingWithdrawal') }}</span>
          </p>
          <p class="amount amount-pending mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums sm:text-2xl">
            {{ formatSubsiteUsd(effectiveSummary.pending_withdrawal, 2) }}
          </p>
          <div class="mt-auto pt-1.5">
            <UBadge
              v-if="effectiveSummary.pending_count > 0"
              color="warning"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="kpi-pending-count-badge"
            >
              {{ t('subsiteAdmin.finance.withdrawals.kpi.pendingCount', { count: effectiveSummary.pending_count }) }}
            </UBadge>
            <span v-else class="text-[11px] text-muted sm:text-xs">
              {{ t('subsiteAdmin.finance.withdrawals.kpi.noPending') }}
            </span>
          </div>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-frozen-commission"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-lucide-snowflake" class="size-3.5 shrink-0 text-muted sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('subsiteAdmin.finance.withdrawals.kpi.frozenCommission') }}</span>
          </p>
          <p class="mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums text-default sm:text-2xl">
            {{ formatSubsiteUsd(effectiveSummary.frozen_commission, 2) }}
          </p>
          <p class="mt-auto pt-1.5 text-[11px] text-muted sm:text-xs">
            {{ t('subsiteAdmin.finance.withdrawals.kpi.frozenHint') }}
          </p>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-total-withdrawn"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-lucide-badge-check" class="size-3.5 shrink-0 text-primary sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('subsiteAdmin.finance.withdrawals.kpi.totalWithdrawn') }}</span>
          </p>
          <p class="mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums text-primary sm:text-2xl">
            {{ formatSubsiteUsd(effectiveSummary.total_withdrawn, 2) }}
          </p>
          <p class="mt-auto pt-1.5 text-[11px] text-muted sm:text-xs">
            {{ t('subsiteAdmin.finance.withdrawals.kpi.totalWithdrawnHint') }}
          </p>
        </div>
      </div>
    </div>

    <!-- Top-level Unresolved Attempt Recovery Strip (stays accessible even if debt blocks new requests) -->
    <div
      v-for="attempt in visibleUnresolvedAttempts"
      :key="`top-${attempt.key}`"
      class="flex flex-col gap-2 rounded-xl border border-warning/35 bg-warning/10 p-3.5 text-xs sm:flex-row sm:items-center sm:justify-between"
      data-testid="panel-unresolved-attempt-banner"
    >
      <div class="min-w-0 space-y-0.5">
        <p class="font-semibold text-highlighted">
          {{
            t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryTitle', {
              amount: formatSubsiteExactUsd(attempt.amount),
              method:
                attempt.payout_method === 'usdt'
                  ? t('subsiteAdmin.finance.withdrawals.applyModal.usdtOptionTitle')
                  : t('subsiteAdmin.finance.withdrawals.applyModal.alipayOptionTitle'),
            })
          }}
        </p>
        <p class="text-[11px] leading-relaxed text-muted">
          {{ t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryDesc') }}
        </p>
      </div>
      <div class="flex shrink-0 items-center gap-1.5">
        <UButton
          type="button"
          size="xs"
          color="warning"
          variant="solid"
          :loading="submittingWithdrawal"
          :disabled="submittingWithdrawal"
          :label="t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryButton')"
          :data-testid="`panel-retry-unresolved-attempt-${attempt.idempotencyKey}`"
          @click="() => handleRetryUnresolvedAttempt(attempt)"
        />
        <UButton
          type="button"
          size="xs"
          color="neutral"
          variant="ghost"
          :disabled="submittingWithdrawal"
          :label="t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedDismissButton')"
          @click="dismissUnresolvedAttempt(attempt.key)"
        />
      </div>
    </div>

    <!-- Section 2: Dual Payout Method Cards -->
    <div
      ref="payoutSectionRef"
      :class="[
        'space-y-3 scroll-mt-4 rounded-2xl transition-shadow duration-300',
        payoutSectionHighlighted ? 'ring-2 ring-primary/50 ring-offset-2 ring-offset-transparent' : '',
      ]"
    >
      <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 px-1">
        <h3 class="text-sm font-semibold text-highlighted">
          {{ t('subsiteAdmin.finance.withdrawals.payoutSection.title') }}
        </h3>
        <span class="inline-flex items-center gap-1.5 text-xs text-muted">
          <UIcon name="i-lucide-shield-check" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
          {{ t('subsiteAdmin.finance.withdrawals.payoutSection.securityBadge') }}
        </span>
      </div>

      <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <!-- Card A: USDT Payout Card -->
        <div class="surface-card flex min-w-0 flex-col justify-between gap-4 p-4 sm:p-5" data-testid="payout-card-usdt">
          <div class="space-y-3.5">
            <div class="flex flex-col gap-2.5 sm:flex-row sm:items-start sm:justify-between sm:gap-3">
              <div class="flex min-w-0 items-center gap-3">
                <div class="icon-orb-positive flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
                  <UIcon name="i-lucide-coins" class="size-5" />
                </div>
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="text-sm font-semibold text-highlighted">
                      {{ t('subsiteAdmin.finance.withdrawals.payoutSection.usdtTitle') }}
                    </h4>
                    <UBadge
                      :color="payoutAccount?.usdt_configured ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="usdt-status-badge"
                    >
                      {{
                        payoutAccount?.usdt_configured
                          ? t('subsiteAdmin.finance.withdrawals.payoutSection.configured')
                          : t('subsiteAdmin.finance.withdrawals.payoutSection.notConfigured')
                      }}
                    </UBadge>
                  </div>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t('subsiteAdmin.finance.withdrawals.payoutSection.usdtSubtitle') }}
                  </p>
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 sm:pt-0.5">
                <UButton
                  size="xs"
                  :color="payoutAccount?.usdt_configured ? 'neutral' : 'primary'"
                  :variant="payoutAccount?.usdt_configured ? 'outline' : 'soft'"
                  :icon="payoutAccount?.usdt_configured ? 'i-lucide-pencil' : 'i-lucide-plus'"
                  :disabled="readOnly"
                  :label="
                    payoutAccount?.usdt_configured
                      ? t('subsiteAdmin.finance.withdrawals.payoutSection.editBtn')
                      : t('subsiteAdmin.finance.withdrawals.payoutSection.configureBtn')
                  "
                  data-testid="edit-usdt-btn"
                  @click="openUsdtModal"
                />
                <UButton
                  v-if="payoutAccount?.usdt_configured && !readOnly"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  :label="t('subsiteAdmin.finance.withdrawals.payoutSection.clearBtn')"
                  data-testid="clear-usdt-btn"
                  @click="openClearModal('usdt')"
                />
              </div>
            </div>

            <div
              v-if="payoutAccount?.usdt_configured"
              class="space-y-2.5 rounded-xl border border-default bg-elevated/50 p-3.5"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-2">
                  <UBadge
                    color="info"
                    variant="subtle"
                    size="xs"
                    class="font-mono font-semibold uppercase ring-1 ring-inset ring-sky-500/25 dark:bg-sky-400/18 dark:text-sky-200 dark:ring-sky-400/35"
                    data-testid="usdt-network-badge"
                  >
                    {{ networkLabel(payoutAccount.usdt_network) }}
                  </UBadge>
                  <span v-if="payoutAccount.usdt_label" class="text-xs font-medium text-default">
                    {{ payoutAccount.usdt_label }}
                  </span>
                </div>
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  :icon="copiedKey === 'payout-usdt' ? 'i-lucide-check' : 'i-lucide-copy'"
                  :ui="{ leadingIcon: copiedKey === 'payout-usdt' ? 'text-success' : '' }"
                  :label="
                    copiedKey === 'payout-usdt'
                      ? t('subsiteAdmin.finance.withdrawals.payoutSection.copied')
                      : t('subsiteAdmin.finance.withdrawals.payoutSection.copyAddress')
                  "
                  data-testid="copy-usdt-address-btn"
                  @click="copyWithFeedback('payout-usdt', payoutAccount.usdt_address)"
                />
              </div>
              <p class="break-all font-mono text-xs leading-relaxed text-highlighted sm:text-sm" data-testid="usdt-address-display">
                {{ payoutAccount.usdt_address }}
              </p>
            </div>

            <div
              v-else
              class="flex flex-col items-start justify-between gap-3 rounded-xl border border-dashed border-default bg-elevated/30 p-4 sm:flex-row sm:items-center"
            >
              <p class="text-xs leading-5 text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.payoutSection.usdtEmptyHint') }}
              </p>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-lucide-plus"
                class="shrink-0"
                :disabled="readOnly"
                :label="t('subsiteAdmin.finance.withdrawals.payoutSection.configureBtn')"
                @click="openUsdtModal"
              />
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 border-t border-default/70 pt-3 text-[11px] text-muted">
            <span class="inline-flex items-center gap-1">
              <UIcon name="i-lucide-lock" class="size-3 shrink-0" aria-hidden="true" />
              {{ t('subsiteAdmin.finance.withdrawals.payoutSection.securityBadge') }}
            </span>
            <span v-if="payoutAccount?.last_verified_at" class="tabular-nums">
              {{ t('subsiteAdmin.finance.withdrawals.payoutSection.lastVerifiedAt', { time: formatSubsiteDateTime(payoutAccount.last_verified_at) }) }}
            </span>
          </div>
        </div>

        <!-- Card B: Alipay QR Card -->
        <div class="surface-card flex min-w-0 flex-col justify-between gap-4 p-4 sm:p-5" data-testid="payout-card-alipay">
          <div class="space-y-3.5">
            <div class="flex flex-col gap-2.5 sm:flex-row sm:items-start sm:justify-between sm:gap-3">
              <div class="flex min-w-0 items-center gap-3">
                <div class="icon-orb-primary flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
                  <UIcon name="i-lucide-qr-code" class="size-5" />
                </div>
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="text-sm font-semibold text-highlighted">
                      {{ t('subsiteAdmin.finance.withdrawals.payoutSection.alipayTitle') }}
                    </h4>
                    <UBadge
                      :color="payoutAccount?.alipay_configured ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="alipay-status-badge"
                    >
                      {{
                        payoutAccount?.alipay_configured
                          ? t('subsiteAdmin.finance.withdrawals.payoutSection.uploaded')
                          : t('subsiteAdmin.finance.withdrawals.payoutSection.notUploaded')
                      }}
                    </UBadge>
                  </div>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t('subsiteAdmin.finance.withdrawals.payoutSection.alipaySubtitle') }}
                  </p>
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 sm:pt-0.5">
                <UButton
                  size="xs"
                  :color="payoutAccount?.alipay_configured ? 'neutral' : 'primary'"
                  :variant="payoutAccount?.alipay_configured ? 'outline' : 'soft'"
                  icon="i-lucide-upload"
                  :disabled="readOnly"
                  :label="
                    payoutAccount?.alipay_configured
                      ? t('subsiteAdmin.finance.withdrawals.payoutSection.replaceBtn')
                      : t('subsiteAdmin.finance.withdrawals.payoutSection.uploadBtn')
                  "
                  data-testid="upload-alipay-qr-btn"
                  @click="openAlipayModal"
                />
                <UButton
                  v-if="payoutAccount?.alipay_configured && !readOnly"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  :label="t('subsiteAdmin.finance.withdrawals.payoutSection.deleteBtn')"
                  data-testid="clear-alipay-qr-btn"
                  @click="openClearModal('alipay')"
                />
              </div>
            </div>

            <div
              v-if="payoutAccount?.alipay_configured"
              class="flex flex-col gap-3.5 rounded-xl border border-default bg-elevated/50 p-3.5 sm:flex-row sm:items-center"
            >
              <!-- Pure white quiet-zone wrapper so QR codes remain crisp & scannable in Dark Mode -->
              <div class="shrink-0">
                <div
                  v-if="payoutQrLoading"
                  class="flex size-24 items-center justify-center rounded-xl border border-default bg-default text-muted"
                  role="status"
                  :aria-label="t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoading')"
                >
                  <UIcon name="i-lucide-loader-circle" class="size-5 animate-spin motion-reduce:animate-none" />
                </div>
                <div
                  v-else-if="payoutQrLoadError || !payoutQrObjectUrl"
                  class="flex size-24 flex-col items-center justify-center gap-1 rounded-xl border border-dashed border-default bg-default p-2 text-center text-[11px] text-muted"
                >
                  <UIcon name="i-lucide-image-off" class="size-4 text-muted" />
                  <span>{{ t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoadFailed') }}</span>
                  <button
                    type="button"
                    class="cursor-pointer font-medium text-primary hover:underline"
                    @click="() => loadPayoutQrBlob()"
                  >
                    {{ t('subsiteAdmin.finance.withdrawals.payoutSection.retryLoadQr') }}
                  </button>
                </div>
                <button
                  v-else
                  type="button"
                  class="group relative inline-flex cursor-zoom-in items-center justify-center rounded-xl bg-white p-2 shadow-xs ring-1 ring-black/10 transition hover:ring-primary/60 focus-visible:outline-2 focus-visible:outline-primary"
                  :title="t('subsiteAdmin.finance.withdrawals.payoutSection.clickToEnlarge')"
                  :aria-label="t('subsiteAdmin.finance.withdrawals.payoutSection.clickToEnlarge')"
                  data-testid="preview-payout-alipay-qr-btn"
                  @click="openPayoutQrLightbox"
                >
                  <img
                    :src="payoutQrObjectUrl"
                    :alt="t('subsiteAdmin.finance.withdrawals.payoutSection.alipayTitle')"
                    class="size-20 rounded-md object-contain"
                    data-testid="payout-alipay-qr-img"
                  />
                  <span
                    class="pointer-events-none absolute inset-0 flex items-center justify-center rounded-xl bg-black/0 opacity-0 transition group-hover:bg-black/30 group-hover:opacity-100"
                    aria-hidden="true"
                  >
                    <UIcon name="i-lucide-zoom-in" class="size-5 text-white drop-shadow" />
                  </span>
                </button>
              </div>

              <div class="min-w-0 flex-1 space-y-1.5">
                <div class="text-xs text-muted">
                  {{ t('subsiteAdmin.finance.withdrawals.payoutSection.recipientLabel') }}
                </div>
                <p class="break-words text-sm font-medium text-highlighted" data-testid="alipay-account-name-display">
                  {{ payoutAccount.alipay_account_name || t('subsiteAdmin.finance.withdrawals.payoutSection.recipientEmpty') }}
                </p>
                <div class="flex flex-wrap items-center gap-2 text-[11px] tabular-nums text-muted">
                  <span v-if="payoutAccount.alipay_qr_width && payoutAccount.alipay_qr_height">
                    {{ payoutAccount.alipay_qr_width }}×{{ payoutAccount.alipay_qr_height }}
                  </span>
                  <span v-if="payoutAccount.alipay_qr_updated_at">
                    {{ t('subsiteAdmin.finance.withdrawals.payoutSection.updatedAt', { time: formatSubsiteDateTime(payoutAccount.alipay_qr_updated_at) }) }}
                  </span>
                </div>
                <button
                  v-if="payoutQrObjectUrl"
                  type="button"
                  class="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-primary hover:underline"
                  @click="openPayoutQrLightbox"
                >
                  <UIcon name="i-lucide-zoom-in" class="size-3.5" aria-hidden="true" />
                  {{ t('subsiteAdmin.finance.withdrawals.payoutSection.clickToEnlarge') }}
                </button>
              </div>
            </div>

            <div
              v-else
              class="flex flex-col items-start justify-between gap-3 rounded-xl border border-dashed border-default bg-elevated/30 p-4 sm:flex-row sm:items-center"
            >
              <p class="text-xs leading-5 text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.payoutSection.alipayEmptyHint') }}
              </p>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-lucide-upload"
                class="shrink-0"
                :disabled="readOnly"
                :label="t('subsiteAdmin.finance.withdrawals.payoutSection.uploadBtn')"
                @click="openAlipayModal"
              />
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 border-t border-default/70 pt-3 text-[11px] text-muted">
            <span class="inline-flex items-center gap-1">
              <UIcon name="i-lucide-lock" class="size-3 shrink-0" aria-hidden="true" />
              {{ t('subsiteAdmin.finance.withdrawals.payoutSection.securityBadge') }}
            </span>
            <span v-if="payoutAccount?.alipay_qr_sha256" class="font-mono text-[10px] opacity-80">
              SHA-256: {{ payoutAccount.alipay_qr_sha256.slice(0, 12) }}…
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- Section 4: Withdrawal History Table & Filters -->
    <div class="surface-card overflow-hidden">
      <div class="space-y-3 border-b border-default p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-sm font-semibold text-highlighted">
            {{ t('subsiteAdmin.finance.withdrawals.history.title') }}
          </h3>
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            square
            class="justify-center"
            :disabled="listLoading || payoutLoading"
            :ui="{ leadingIcon: listLoading || payoutLoading ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="refresh-withdrawals-btn"
            @click="() => refresh()"
          />
        </div>

        <!-- Status Filter Pills -->
        <div
          class="-mx-1 flex flex-nowrap gap-1.5 overflow-x-auto px-1 pb-0.5 max-md:pe-6 max-md:[mask-image:linear-gradient(to_right,black_calc(100%-24px),transparent)] max-md:[scrollbar-width:none] max-md:[&::-webkit-scrollbar]:hidden md:mx-0 md:flex-wrap md:overflow-visible md:px-0"
        >
          <UButton
            v-for="pill in statusFilterPills"
            :key="pill.value || 'all'"
            size="xs"
            class="shrink-0 whitespace-nowrap"
            :color="query.status === pill.value ? 'primary' : 'neutral'"
            :variant="query.status === pill.value ? 'solid' : 'outline'"
            :label="pill.label"
            :data-testid="`withdrawal-status-filter-${pill.value || 'all'}`"
            @click="selectStatusFilter(pill.value)"
          />
        </div>

        <!-- Method Select & Search -->
        <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
          <div class="w-full sm:w-44">
            <Select
              :model-value="query.payout_method"
              size="sm"
              :options="methodFilterOptions"
              :searchable="false"
              data-testid="withdrawal-method-filter"
              @update:model-value="handleMethodFilterChange"
            />
          </div>
          <SearchInput
            v-model="query.search"
            class="min-w-0 flex-1 sm:max-w-sm"
            :placeholder="t('subsiteAdmin.finance.withdrawals.history.searchPlaceholder')"
            data-testid="withdrawal-search-input"
            @search="handleSearchSubmit"
          />
        </div>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="withdrawalColumns"
          :data="withdrawals"
          :loading="listLoading"
          row-key="id"
        >
          <template #cell-request="{ row }">
            <div class="space-y-0.5">
              <div class="flex items-center gap-1 max-md:justify-end">
                <span class="font-mono text-xs font-medium text-highlighted wrap-anywhere">
                  {{ row.request_no }}
                </span>
                <button
                  type="button"
                  class="inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.finance.withdrawals.history.copyRequestNo')"
                  :aria-label="t('subsiteAdmin.finance.withdrawals.history.copyRequestNo')"
                  :data-testid="`copy-request-no-${row.id}`"
                  @click.stop="copyWithFeedback(`req-${row.id}`, row.request_no)"
                >
                  <UIcon
                    :name="copiedKey === `req-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                    :class="['size-3.5', copiedKey === `req-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
              <p class="text-[11px] tabular-nums text-muted">
                {{ formatSubsiteDateTime(row.created_at) }}
              </p>
            </div>
          </template>

          <template #cell-amount="{ row }">
            <span class="font-semibold tabular-nums text-highlighted">
              {{ formatSubsiteExactUsd(row.amount) }}
            </span>
          </template>

          <template #cell-payout="{ row }">
            <div v-if="row.payout_method === 'usdt'" class="space-y-1">
              <div class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                <UBadge
                  color="info"
                  variant="subtle"
                  size="xs"
                  class="font-mono font-semibold uppercase ring-1 ring-inset ring-sky-500/25 dark:bg-sky-400/18 dark:text-sky-200 dark:ring-sky-400/35"
                >
                  USDT · {{ networkLabel(row.snapshot_usdt_network) }}
                </UBadge>
                <span v-if="row.snapshot_usdt_label" class="text-[11px] text-muted">
                  {{ row.snapshot_usdt_label }}
                </span>
              </div>
              <div v-if="row.snapshot_usdt_address" class="flex items-center gap-1 max-md:justify-end">
                <span
                  class="font-mono text-xs text-default"
                  :title="row.snapshot_usdt_address"
                >
                  {{ shortenAddress(row.snapshot_usdt_address) }}
                </span>
                <button
                  type="button"
                  class="inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.finance.withdrawals.payoutSection.copyAddress')"
                  :aria-label="t('subsiteAdmin.finance.withdrawals.payoutSection.copyAddress')"
                  :data-testid="`copy-snapshot-addr-${row.id}`"
                  @click.stop="copyWithFeedback(`addr-${row.id}`, row.snapshot_usdt_address)"
                >
                  <UIcon
                    :name="copiedKey === `addr-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                    :class="['size-3.5', copiedKey === `addr-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
            </div>
            <div v-else class="space-y-1">
              <div class="flex flex-wrap items-center gap-1.5 max-md:justify-end">
                <UBadge color="info" variant="subtle" size="xs">
                  {{ t('subsiteAdmin.finance.withdrawals.history.methodAlipay') }}
                </UBadge>
                <span v-if="row.snapshot_alipay_account_name" class="text-xs text-default">
                  {{ row.snapshot_alipay_account_name }}
                </span>
              </div>
              <div v-if="row.has_snapshot_alipay_qr" class="flex max-md:justify-end">
                <UButton
                  size="xs"
                  color="primary"
                  variant="soft"
                  icon="i-lucide-qr-code"
                  :label="t('subsiteAdmin.finance.withdrawals.history.viewQrSnapshot')"
                  :data-testid="`view-withdrawal-qr-${row.id}`"
                  @click="() => openWithdrawalQrLightbox(row)"
                />
              </div>
            </div>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="withdrawalStatusColor(row.status)" variant="subtle" size="xs">
              {{ t(`subsiteAdmin.finance.withdrawals.history.status.${row.status}`) }}
            </UBadge>
          </template>

          <template #cell-receipt="{ row }">
            <div class="space-y-1 text-xs">
              <div v-if="row.payout_reference" class="flex items-center gap-1 max-md:justify-end">
                <span class="shrink-0 font-medium text-success">
                  {{ t('subsiteAdmin.finance.withdrawals.history.payoutRefLabel') }}:
                </span>
                <span class="font-mono text-default" :title="row.payout_reference">
                  {{ shortenAddress(row.payout_reference, 10, 8) }}
                </span>
                <button
                  type="button"
                  class="inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.finance.withdrawals.history.copyPayoutRef')"
                  :aria-label="t('subsiteAdmin.finance.withdrawals.history.copyPayoutRef')"
                  :data-testid="`copy-payout-ref-${row.id}`"
                  @click.stop="copyWithFeedback(`ref-${row.id}`, row.payout_reference)"
                >
                  <UIcon
                    :name="copiedKey === `ref-${row.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                    :class="['size-3.5', copiedKey === `ref-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
              <p v-if="row.paid_at" class="text-[11px] tabular-nums text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.history.paidAt', { time: formatSubsiteDateTime(row.paid_at) }) }}
              </p>
              <p
                v-if="row.reject_reason"
                class="rounded-lg border border-error/25 bg-error/5 px-2 py-1 text-error wrap-anywhere"
                :data-testid="`withdrawal-reject-reason-${row.id}`"
              >
                {{ t('subsiteAdmin.finance.withdrawals.history.rejectReasonPrefix') }}{{ row.reject_reason }}
              </p>
              <p v-if="row.owner_note" class="text-muted wrap-anywhere">
                {{ t('subsiteAdmin.finance.withdrawals.history.ownerNotePrefix') }}{{ row.owner_note }}
              </p>
              <span
                v-if="!row.payout_reference && !row.paid_at && !row.reject_reason && !row.owner_note"
                class="text-muted"
              >
                —
              </span>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                v-if="row.status === 'pending' && !readOnly"
                size="xs"
                color="error"
                variant="ghost"
                icon="i-lucide-x-circle"
                :label="t('subsiteAdmin.finance.withdrawals.history.cancelButton')"
                :data-testid="`cancel-withdrawal-${row.id}`"
                @click="pendingCancelItem = row"
              />
              <span v-else class="text-xs text-muted">—</span>
            </div>
          </template>

          <template #empty>
            <EmptyState
              icon="i-lucide-banknote-arrow-up"
              :title="
                hasActiveFilters
                  ? t('subsiteAdmin.finance.withdrawals.history.emptyFiltered')
                  : t('subsiteAdmin.finance.withdrawals.history.empty')
              "
              :action-text="!hasActiveFilters && !readOnly && effectiveSummary.debt_balance <= 0 ? t('subsiteAdmin.finance.withdrawals.applyButton') : undefined"
              @action="() => openApplyModal()"
            />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="total > 0"
        :page="query.page"
        :total="total"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Modal 1: Edit USDT Payout Address -->
    <BaseDialog
      :show="usdtModalOpen"
      width="normal"
      :title="
        payoutAccount?.usdt_configured
          ? t('subsiteAdmin.finance.withdrawals.usdtModal.editTitle')
          : t('subsiteAdmin.finance.withdrawals.usdtModal.title')
      "
      @close="closeUsdtModal"
    >
      <form id="subsite-usdt-payout-form" class="space-y-4" data-testid="usdt-edit-modal" @submit.prevent="handleSaveUsdt">
        <!-- Network Selector Pills -->
        <div class="space-y-2">
          <label class="block text-xs font-medium text-highlighted">
            {{ t('subsiteAdmin.finance.withdrawals.usdtModal.networkLabel') }}
            <span class="text-error">*</span>
          </label>
          <div class="grid grid-cols-2 gap-2 sm:grid-cols-3">
            <button
              v-for="net in USDT_NETWORKS"
              :key="net.value"
              type="button"
              :class="[
                'flex cursor-pointer items-center justify-between gap-1.5 rounded-xl border px-3 py-2 text-left text-xs font-semibold transition-[color,background-color,border-color,box-shadow]',
                usdtForm.network === net.value
                  ? 'border-primary bg-primary/10 text-primary ring-1 ring-primary/35 dark:bg-primary/15'
                  : 'border-default bg-default text-default hover:border-accented hover:bg-elevated/60',
              ]"
              :data-testid="`usdt-network-${net.value}`"
              @click="selectUsdtNetwork(net.value)"
            >
              <span>{{ t(`subsiteAdmin.finance.withdrawals.networks.${net.value}`) }}</span>
              <UBadge v-if="net.recommended" color="success" variant="subtle" size="xs">
                {{ t('subsiteAdmin.finance.withdrawals.networks.recommended') }}
              </UBadge>
            </button>
          </div>
          <p class="text-[11px] text-muted" data-testid="usdt-network-hint">
            {{ t(`subsiteAdmin.finance.withdrawals.networks.hints.${usdtForm.network}`) }}
          </p>
        </div>

        <UFormField
          :label="t('subsiteAdmin.finance.withdrawals.usdtModal.addressLabel')"
          required
        >
          <UInput
            v-model="usdtForm.address"
            class="w-full"
            :color="usdtAddressTouched && usdtAddressValidationError ? 'error' : 'neutral'"
            :highlight="usdtAddressTouched && Boolean(usdtAddressValidationError)"
            :ui="{ base: 'font-mono text-xs sm:text-sm' }"
            maxlength="128"
            autocomplete="off"
            spellcheck="false"
            :placeholder="t('subsiteAdmin.finance.withdrawals.usdtModal.addressPlaceholder')"
            data-testid="usdt-address-input"
            @update:model-value="usdtAddressTouched = true"
            @blur="usdtAddressTouched = true"
          />
          <p
            v-if="usdtAddressTouched && usdtAddressValidationError"
            class="mt-1 text-xs text-error"
            role="alert"
            data-testid="usdt-address-error"
          >
            {{ usdtAddressValidationError }}
          </p>
        </UFormField>

        <UFormField :label="t('subsiteAdmin.finance.withdrawals.usdtModal.labelField')">
          <UInput
            v-model="usdtForm.label"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.finance.withdrawals.usdtModal.labelPlaceholder')"
            data-testid="usdt-label-input"
          />
        </UFormField>

        <!-- Inline Security Verification Card -->
        <div class="space-y-3 rounded-xl border border-default bg-elevated/45 p-3.5" data-testid="payout-verify-card">
          <div class="flex items-start gap-2">
            <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
            <div class="min-w-0 space-y-0.5">
              <p class="text-xs font-semibold text-highlighted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.title') }}
              </p>
              <p class="text-[11px] text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.description') }}
              </p>
            </div>
          </div>

          <div
            v-if="availableVerifyMethods.length > 1"
            :class="[
              'grid gap-1.5 rounded-xl bg-default p-1 ring-1 ring-inset ring-default',
              availableVerifyMethods.length === 3 ? 'grid-cols-3' : 'grid-cols-2',
            ]"
          >
            <button
              v-if="totpAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'totp'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              data-testid="verify-method-totp"
              @click="switchVerifyMethod('totp')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.totpTab') }}
            </button>
            <button
              v-if="passkeyAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'passkey'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              data-testid="verify-method-passkey"
              @click="switchVerifyMethod('passkey')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyTab') }}
            </button>
            <button
              v-if="emailAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'email_code'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              data-testid="verify-method-email"
              @click="switchVerifyMethod('email_code')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTab') }}
            </button>
          </div>
          <p v-else-if="totpAvailable || passkeyAvailable" class="text-[11px] leading-4 text-muted" data-testid="verify-2fa-required-tip">
            {{ t('subsiteAdmin.finance.withdrawals.verify.twoFactorRequiredTip') }}
          </p>
          <p v-else class="text-[11px] leading-4 text-muted" data-testid="verify-no-totp-tip">
            {{ t('subsiteAdmin.finance.withdrawals.verify.noTotpTip') }}
          </p>

          <UAlert
            v-if="verifyMethod === 'email_code' && !emailAvailable"
            color="warning"
            variant="subtle"
            icon="i-lucide-mail-warning"
            :title="t('subsiteAdmin.finance.withdrawals.verify.emailUnavailable')"
          />

          <div v-else-if="verifyMethod === 'passkey'" class="space-y-2" data-testid="payout-verify-passkey-box">
            <p class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyHint') }}
            </p>
            <div class="flex flex-wrap items-center gap-2">
              <UButton
                type="button"
                :color="passkeyVerified ? 'success' : 'primary'"
                :variant="passkeyVerified ? 'soft' : 'outline'"
                :icon="passkeyVerified ? 'i-lucide-badge-check' : 'i-lucide-fingerprint'"
                :loading="verifyingPasskey"
                :disabled="verifyingPasskey || passkeyVerified"
                :label="
                  verifyingPasskey
                    ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifying')
                    : passkeyVerified
                      ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerified')
                      : t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifyBtn')
                "
                data-testid="verify-passkey-btn"
                @click="handleVerifyPasskey"
              />
            </div>
            <p v-if="verifyError" class="text-xs text-error" data-testid="payout-verify-error">
              {{ verifyError }}
            </p>
          </div>

          <div v-else class="space-y-2">
            <p v-if="verifyMethod === 'email_code' && effectiveMaskedEmail" class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTarget', { email: effectiveMaskedEmail }) }}
            </p>
            <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
              <UInput
                v-model="verifyCode"
                class="min-w-0 flex-1"
                :ui="{ base: 'font-mono tracking-[0.2em] placeholder:font-sans placeholder:tracking-normal' }"
                inputmode="numeric"
                autocomplete="one-time-code"
                maxlength="6"
                :placeholder="
                  verifyMethod === 'totp'
                    ? t('subsiteAdmin.finance.withdrawals.verify.totpPlaceholder')
                    : t('subsiteAdmin.finance.withdrawals.verify.emailPlaceholder')
                "
                data-testid="payout-verify-code-input"
                @update:model-value="verifyError = ''"
              />
              <UButton
                v-if="verifyMethod === 'email_code'"
                type="button"
                color="neutral"
                variant="outline"
                class="shrink-0 justify-center tabular-nums"
                :loading="sendingVerifyCode"
                :disabled="sendingVerifyCode || verifyCooldown > 0 || !emailAvailable"
                :label="
                  verifyCooldown > 0
                    ? t('subsiteAdmin.finance.withdrawals.verify.resendCountdown', { seconds: verifyCooldown })
                    : t('subsiteAdmin.finance.withdrawals.verify.sendCode')
                "
                data-testid="send-payout-verify-code-btn"
                @click="handleSendVerifyCode"
              />
            </div>
            <p v-if="verifyError" class="text-xs text-error" data-testid="payout-verify-error">
              {{ verifyError }}
            </p>
          </div>
        </div>
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeUsdtModal" />
          <UButton
            type="submit"
            form="subsite-usdt-payout-form"
            color="primary"
            :loading="savingUsdt"
            :disabled="savingUsdt || Boolean(usdtAddressValidationError) || !isVerifyCodeReady"
            :label="t('subsiteAdmin.finance.withdrawals.usdtModal.saveButton')"
            data-testid="usdt-save-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 2: Upload / Replace Alipay QR Code -->
    <BaseDialog
      :show="alipayModalOpen"
      width="normal"
      :title="
        payoutAccount?.alipay_configured
          ? t('subsiteAdmin.finance.withdrawals.alipayModal.replaceTitle')
          : t('subsiteAdmin.finance.withdrawals.alipayModal.title')
      "
      @close="closeAlipayModal"
    >
      <form id="subsite-alipay-qr-form" class="space-y-4" data-testid="alipay-upload-modal" @submit.prevent="handleUploadAlipayQr">
        <!-- Dropzone & Local Preview -->
        <div class="space-y-2">
          <input
            ref="alipayFileInputRef"
            type="file"
            class="sr-only"
            accept="image/png,image/jpeg,image/webp,image/gif"
            data-testid="alipay-qr-file-input"
            @change="handleAlipayFileInputChange"
          />

          <div
            v-if="!alipaySelectedFile"
            role="button"
            tabindex="0"
            :class="[
              'flex cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed px-4 py-7 text-center transition-colors',
              alipayDragging
                ? 'border-primary bg-primary/10'
                : 'border-default bg-elevated/35 hover:border-primary/60 hover:bg-elevated/60',
            ]"
            data-testid="alipay-qr-dropzone"
            @click="triggerAlipayFilePick"
            @keydown.enter.prevent="triggerAlipayFilePick"
            @keydown.space.prevent="triggerAlipayFilePick"
            @dragenter.prevent="alipayDragging = true"
            @dragover.prevent="alipayDragging = true"
            @dragleave.prevent="alipayDragging = false"
            @drop.prevent="handleAlipayDrop"
          >
            <div class="icon-orb-primary flex size-11 items-center justify-center" aria-hidden="true">
              <UIcon name="i-lucide-image-up" class="size-5" />
            </div>
            <p class="text-sm font-medium text-highlighted">
              {{ t('subsiteAdmin.finance.withdrawals.alipayModal.dropzoneTitle') }}
            </p>
            <p class="text-xs text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.alipayModal.dropzoneHint') }}
            </p>
          </div>

          <div
            v-else
            class="flex flex-col items-center gap-3.5 rounded-xl border border-default bg-elevated/45 p-4 sm:flex-row"
            data-testid="alipay-selected-preview"
          >
            <div class="shrink-0 rounded-xl bg-white p-2 shadow-xs ring-1 ring-black/10">
              <img
                v-if="alipayLocalPreviewUrl"
                :src="alipayLocalPreviewUrl"
                :alt="alipaySelectedFile.name"
                class="size-24 rounded-md object-contain"
              />
            </div>
            <div class="min-w-0 flex-1 space-y-2 text-center sm:text-left">
              <p class="truncate text-sm font-medium text-highlighted">{{ alipaySelectedFile.name }}</p>
              <p class="text-xs tabular-nums text-muted">{{ formatFileSize(alipaySelectedFile.size) }}</p>
              <div class="flex flex-wrap justify-center gap-2 sm:justify-start">
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-refresh-cw"
                  :label="t('subsiteAdmin.finance.withdrawals.alipayModal.repickButton')"
                  @click="triggerAlipayFilePick"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-x"
                  :label="t('subsiteAdmin.finance.withdrawals.alipayModal.removeFileButton')"
                  data-testid="alipay-remove-file-btn"
                  @click="clearSelectedAlipayFile"
                />
              </div>
            </div>
          </div>

          <p v-if="alipayFileError" class="text-xs text-error" role="alert" data-testid="alipay-file-error">
            {{ alipayFileError }}
          </p>
        </div>

        <UFormField :label="t('subsiteAdmin.finance.withdrawals.alipayModal.recipientLabel')">
          <UInput
            v-model="alipayAccountName"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.finance.withdrawals.alipayModal.recipientPlaceholder')"
            data-testid="alipay-account-name-input"
          />
        </UFormField>

        <!-- Inline Security Verification Card -->
        <div class="space-y-3 rounded-xl border border-default bg-elevated/45 p-3.5" data-testid="alipay-verify-card">
          <div class="flex items-start gap-2">
            <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
            <div class="min-w-0 space-y-0.5">
              <p class="text-xs font-semibold text-highlighted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.title') }}
              </p>
              <p class="text-[11px] text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.description') }}
              </p>
            </div>
          </div>

          <div
            v-if="availableVerifyMethods.length > 1"
            :class="[
              'grid gap-1.5 rounded-xl bg-default p-1 ring-1 ring-inset ring-default',
              availableVerifyMethods.length === 3 ? 'grid-cols-3' : 'grid-cols-2',
            ]"
          >
            <button
              v-if="totpAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'totp'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('totp')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.totpTab') }}
            </button>
            <button
              v-if="passkeyAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'passkey'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('passkey')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyTab') }}
            </button>
            <button
              v-if="emailAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'email_code'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('email_code')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTab') }}
            </button>
          </div>
          <p v-else-if="totpAvailable || passkeyAvailable" class="text-[11px] leading-4 text-muted">
            {{ t('subsiteAdmin.finance.withdrawals.verify.twoFactorRequiredTip') }}
          </p>
          <p v-else class="text-[11px] leading-4 text-muted">
            {{ t('subsiteAdmin.finance.withdrawals.verify.noTotpTip') }}
          </p>

          <UAlert
            v-if="verifyMethod === 'email_code' && !emailAvailable"
            color="warning"
            variant="subtle"
            icon="i-lucide-mail-warning"
            :title="t('subsiteAdmin.finance.withdrawals.verify.emailUnavailable')"
          />

          <div v-else-if="verifyMethod === 'passkey'" class="space-y-2">
            <p class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyHint') }}
            </p>
            <UButton
              type="button"
              :color="passkeyVerified ? 'success' : 'primary'"
              :variant="passkeyVerified ? 'soft' : 'outline'"
              :icon="passkeyVerified ? 'i-lucide-badge-check' : 'i-lucide-fingerprint'"
              :loading="verifyingPasskey"
              :disabled="verifyingPasskey || passkeyVerified"
              :label="
                verifyingPasskey
                  ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifying')
                  : passkeyVerified
                    ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerified')
                    : t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifyBtn')
              "
              data-testid="alipay-verify-passkey-btn"
              @click="handleVerifyPasskey"
            />
            <p v-if="verifyError" class="text-xs text-error">
              {{ verifyError }}
            </p>
          </div>

          <div v-else class="space-y-2">
            <p v-if="verifyMethod === 'email_code' && effectiveMaskedEmail" class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTarget', { email: effectiveMaskedEmail }) }}
            </p>
            <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
              <UInput
                v-model="verifyCode"
                class="min-w-0 flex-1"
                :ui="{ base: 'font-mono tracking-[0.2em] placeholder:font-sans placeholder:tracking-normal' }"
                inputmode="numeric"
                autocomplete="one-time-code"
                maxlength="6"
                :placeholder="
                  verifyMethod === 'totp'
                    ? t('subsiteAdmin.finance.withdrawals.verify.totpPlaceholder')
                    : t('subsiteAdmin.finance.withdrawals.verify.emailPlaceholder')
                "
                data-testid="alipay-verify-code-input"
                @update:model-value="verifyError = ''"
              />
              <UButton
                v-if="verifyMethod === 'email_code'"
                type="button"
                color="neutral"
                variant="outline"
                class="shrink-0 justify-center tabular-nums"
                :loading="sendingVerifyCode"
                :disabled="sendingVerifyCode || verifyCooldown > 0 || !emailAvailable"
                :label="
                  verifyCooldown > 0
                    ? t('subsiteAdmin.finance.withdrawals.verify.resendCountdown', { seconds: verifyCooldown })
                    : t('subsiteAdmin.finance.withdrawals.verify.sendCode')
                "
                data-testid="alipay-send-verify-code-btn"
                @click="handleSendVerifyCode"
              />
            </div>
            <p v-if="verifyError" class="text-xs text-error">
              {{ verifyError }}
            </p>
          </div>
        </div>
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeAlipayModal" />
          <UButton
            type="submit"
            form="subsite-alipay-qr-form"
            color="primary"
            :loading="uploadingAlipay"
            :disabled="uploadingAlipay || !alipaySelectedFile || !isVerifyCodeReady"
            :label="t('subsiteAdmin.finance.withdrawals.alipayModal.uploadButton')"
            data-testid="alipay-upload-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 3: Clear / Delete Payout Method Confirmation (with Security Verification) -->
    <BaseDialog
      :show="Boolean(clearTarget)"
      width="normal"
      :title="
        clearTarget === 'usdt'
          ? t('subsiteAdmin.finance.withdrawals.clearModal.usdtTitle')
          : t('subsiteAdmin.finance.withdrawals.clearModal.alipayTitle')
      "
      @close="closeClearModal"
    >
      <form id="subsite-clear-payout-form" class="space-y-4" data-testid="payout-clear-modal" @submit.prevent="handleConfirmClearPayout">
        <UAlert
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :title="t('subsiteAdmin.finance.withdrawals.clearModal.warning')"
        />

        <!-- Inline Security Verification Card -->
        <div class="space-y-3 rounded-xl border border-default bg-elevated/45 p-3.5">
          <div class="flex items-start gap-2">
            <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
            <div class="min-w-0 space-y-0.5">
              <p class="text-xs font-semibold text-highlighted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.title') }}
              </p>
              <p class="text-[11px] text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.verify.description') }}
              </p>
            </div>
          </div>

          <div
            v-if="availableVerifyMethods.length > 1"
            :class="[
              'grid gap-1.5 rounded-xl bg-default p-1 ring-1 ring-inset ring-default',
              availableVerifyMethods.length === 3 ? 'grid-cols-3' : 'grid-cols-2',
            ]"
          >
            <button
              v-if="totpAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'totp'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('totp')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.totpTab') }}
            </button>
            <button
              v-if="passkeyAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'passkey'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('passkey')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyTab') }}
            </button>
            <button
              v-if="emailAvailable"
              type="button"
              :class="[
                'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
                verifyMethod === 'email_code'
                  ? 'bg-primary text-inverted shadow-xs'
                  : 'text-muted hover:text-highlighted',
              ]"
              @click="switchVerifyMethod('email_code')"
            >
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTab') }}
            </button>
          </div>
          <p v-else-if="totpAvailable || passkeyAvailable" class="text-[11px] leading-4 text-muted">
            {{ t('subsiteAdmin.finance.withdrawals.verify.twoFactorRequiredTip') }}
          </p>
          <p v-else class="text-[11px] leading-4 text-muted">
            {{ t('subsiteAdmin.finance.withdrawals.verify.noTotpTip') }}
          </p>

          <UAlert
            v-if="verifyMethod === 'email_code' && !emailAvailable"
            color="warning"
            variant="subtle"
            icon="i-lucide-mail-warning"
            :title="t('subsiteAdmin.finance.withdrawals.verify.emailUnavailable')"
          />

          <div v-else-if="verifyMethod === 'passkey'" class="space-y-2">
            <p class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyHint') }}
            </p>
            <UButton
              type="button"
              :color="passkeyVerified ? 'success' : 'primary'"
              :variant="passkeyVerified ? 'soft' : 'outline'"
              :icon="passkeyVerified ? 'i-lucide-badge-check' : 'i-lucide-fingerprint'"
              :loading="verifyingPasskey"
              :disabled="verifyingPasskey || passkeyVerified"
              :label="
                verifyingPasskey
                  ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifying')
                  : passkeyVerified
                    ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerified')
                    : t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifyBtn')
              "
              data-testid="clear-verify-passkey-btn"
              @click="handleVerifyPasskey"
            />
            <p v-if="verifyError" class="text-xs text-error">
              {{ verifyError }}
            </p>
          </div>

          <div v-else class="space-y-2">
            <p v-if="verifyMethod === 'email_code' && effectiveMaskedEmail" class="text-[11px] text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.verify.emailTarget', { email: effectiveMaskedEmail }) }}
            </p>
            <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
              <UInput
                v-model="verifyCode"
                class="min-w-0 flex-1"
                :ui="{ base: 'font-mono tracking-[0.2em] placeholder:font-sans placeholder:tracking-normal' }"
                inputmode="numeric"
                autocomplete="one-time-code"
                maxlength="6"
                :placeholder="
                  verifyMethod === 'totp'
                    ? t('subsiteAdmin.finance.withdrawals.verify.totpPlaceholder')
                    : t('subsiteAdmin.finance.withdrawals.verify.emailPlaceholder')
                "
                data-testid="clear-verify-code-input"
                @update:model-value="verifyError = ''"
              />
              <UButton
                v-if="verifyMethod === 'email_code'"
                type="button"
                color="neutral"
                variant="outline"
                class="shrink-0 justify-center tabular-nums"
                :loading="sendingVerifyCode"
                :disabled="sendingVerifyCode || verifyCooldown > 0 || !emailAvailable"
                :label="
                  verifyCooldown > 0
                    ? t('subsiteAdmin.finance.withdrawals.verify.resendCountdown', { seconds: verifyCooldown })
                    : t('subsiteAdmin.finance.withdrawals.verify.sendCode')
                "
                @click="handleSendVerifyCode"
              />
            </div>
            <p v-if="verifyError" class="text-xs text-error">
              {{ verifyError }}
            </p>
          </div>
        </div>
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeClearModal" />
          <UButton
            type="submit"
            form="subsite-clear-payout-form"
            color="error"
            :loading="clearingPayout"
            :disabled="clearingPayout || !isVerifyCodeReady"
            :label="
              clearTarget === 'usdt'
                ? t('subsiteAdmin.finance.withdrawals.clearModal.confirmUsdt')
                : t('subsiteAdmin.finance.withdrawals.clearModal.confirmAlipay')
            "
            data-testid="payout-clear-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 4: Apply Commission Withdrawal -->
    <BaseDialog
      :show="applyModalOpen"
      width="normal"
      :title="t('subsiteAdmin.finance.withdrawals.applyModal.title')"
      @close="closeApplyModal"
    >
      <form
        id="subsite-withdrawal-apply-form"
        class="space-y-4"
        data-testid="withdrawal-apply-modal"
        @submit.prevent="handleSubmitWithdrawal"
      >
        <UAlert
          v-if="effectiveSummary.debt_balance > 0"
          color="error"
          variant="subtle"
          role="alert"
          icon="i-lucide-alert-octagon"
          :title="t('subsiteAdmin.finance.withdrawals.applyModal.errors.debtBlocked')"
        />

        <!-- Unresolved Ambiguous-Outcome Recovery Strip (survives subtab unmount & balance drops) -->
        <div
          v-for="attempt in visibleUnresolvedAttempts"
          :key="attempt.key"
          class="flex flex-col gap-2 rounded-xl border border-warning/35 bg-warning/10 p-3 text-xs sm:flex-row sm:items-center sm:justify-between"
          data-testid="apply-unresolved-attempt-banner"
        >
          <div class="min-w-0 space-y-0.5">
            <p class="font-semibold text-highlighted">
              {{
                t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryTitle', {
                  amount: formatSubsiteExactUsd(attempt.amount),
                  method:
                    attempt.payout_method === 'usdt'
                      ? t('subsiteAdmin.finance.withdrawals.applyModal.usdtOptionTitle')
                      : t('subsiteAdmin.finance.withdrawals.applyModal.alipayOptionTitle'),
                })
              }}
            </p>
            <p class="text-[11px] leading-relaxed text-muted">
              {{ t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryDesc') }}
            </p>
          </div>
          <div class="flex shrink-0 items-center gap-1.5">
            <UButton
              type="button"
              size="xs"
              color="warning"
              variant="solid"
              :loading="submittingWithdrawal"
              :disabled="submittingWithdrawal"
              :label="t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedRetryButton')"
              :data-testid="`retry-unresolved-attempt-${attempt.idempotencyKey}`"
              @click="() => handleRetryUnresolvedAttempt(attempt)"
            />
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              :disabled="submittingWithdrawal"
              :label="t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedDismissButton')"
              @click="dismissUnresolvedAttempt(attempt.key)"
            />
          </div>
        </div>

        <!-- Method Selector Cards -->
        <div class="space-y-2">
          <label class="block text-xs font-medium text-highlighted">
            {{ t('subsiteAdmin.finance.withdrawals.applyModal.methodLabel') }}
            <span class="text-error">*</span>
          </label>
          <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <!-- USDT Method Card -->
            <div
              :class="[
                'flex flex-col justify-between gap-2 rounded-xl border p-3 transition-[color,background-color,border-color,box-shadow]',
                payoutAccount?.usdt_configured
                  ? applyForm.payout_method === 'usdt'
                    ? 'cursor-pointer border-primary bg-primary/10 ring-1 ring-primary/35 dark:bg-primary/15'
                    : 'cursor-pointer border-default bg-default hover:border-accented hover:bg-elevated/60'
                  : 'border-dashed border-default bg-elevated/35 opacity-80',
              ]"
              :role="payoutAccount?.usdt_configured ? 'button' : undefined"
              :tabindex="payoutAccount?.usdt_configured ? 0 : undefined"
              data-testid="apply-method-usdt"
              @click="selectApplyMethod('usdt')"
              @keydown.enter.prevent="selectApplyMethod('usdt')"
              @keydown.space.prevent="selectApplyMethod('usdt')"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                  <UIcon name="i-lucide-coins" class="size-4 text-success" aria-hidden="true" />
                  {{ t('subsiteAdmin.finance.withdrawals.applyModal.usdtOptionTitle') }}
                </span>
                <UBadge
                  :color="payoutAccount?.usdt_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{
                    payoutAccount?.usdt_configured
                      ? networkLabel(payoutAccount.usdt_network)
                      : t('subsiteAdmin.finance.withdrawals.payoutSection.notConfigured')
                  }}
                </UBadge>
              </div>
              <div class="flex items-center justify-between gap-2">
                <span v-if="payoutAccount?.usdt_configured" class="truncate font-mono text-[11px] text-muted">
                  {{ shortenAddress(payoutAccount.usdt_address) }}
                </span>
                <UButton
                  v-else
                  type="button"
                  size="xs"
                  color="primary"
                  variant="link"
                  class="px-0"
                  :label="t('subsiteAdmin.finance.withdrawals.applyModal.goConfig')"
                  data-testid="apply-goto-config-usdt"
                  @click.stop="jumpFromApplyToConfig('usdt')"
                />
              </div>
            </div>

            <!-- Alipay Method Card -->
            <div
              :class="[
                'flex flex-col justify-between gap-2 rounded-xl border p-3 transition-[color,background-color,border-color,box-shadow]',
                payoutAccount?.alipay_configured
                  ? applyForm.payout_method === 'alipay'
                    ? 'cursor-pointer border-primary bg-primary/10 ring-1 ring-primary/35 dark:bg-primary/15'
                    : 'cursor-pointer border-default bg-default hover:border-accented hover:bg-elevated/60'
                  : 'border-dashed border-default bg-elevated/35 opacity-80',
              ]"
              :role="payoutAccount?.alipay_configured ? 'button' : undefined"
              :tabindex="payoutAccount?.alipay_configured ? 0 : undefined"
              data-testid="apply-method-alipay"
              @click="selectApplyMethod('alipay')"
              @keydown.enter.prevent="selectApplyMethod('alipay')"
              @keydown.space.prevent="selectApplyMethod('alipay')"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                  <UIcon name="i-lucide-qr-code" class="size-4 text-primary" aria-hidden="true" />
                  {{ t('subsiteAdmin.finance.withdrawals.applyModal.alipayOptionTitle') }}
                </span>
                <UBadge
                  :color="payoutAccount?.alipay_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{
                    payoutAccount?.alipay_configured
                      ? t('subsiteAdmin.finance.withdrawals.payoutSection.uploaded')
                      : t('subsiteAdmin.finance.withdrawals.payoutSection.notUploaded')
                  }}
                </UBadge>
              </div>
              <div class="flex items-center justify-between gap-2">
                <span v-if="payoutAccount?.alipay_configured" class="truncate text-[11px] text-muted">
                  {{ payoutAccount.alipay_account_name || t('subsiteAdmin.finance.withdrawals.payoutSection.alipayTitle') }}
                </span>
                <UButton
                  v-else
                  type="button"
                  size="xs"
                  color="primary"
                  variant="link"
                  class="px-0"
                  :label="t('subsiteAdmin.finance.withdrawals.applyModal.goConfig')"
                  data-testid="apply-goto-config-alipay"
                  @click.stop="jumpFromApplyToConfig('alipay')"
                />
              </div>
            </div>
          </div>

          <UAlert
            v-if="!hasAnyConfiguredPayoutMethod"
            color="warning"
            variant="subtle"
            icon="i-lucide-info"
            :title="t('subsiteAdmin.finance.withdrawals.applyModal.noMethodWarning')"
          />
        </div>

        <!-- Locked Payout Snapshot Preview Box -->
        <div
          v-if="applyForm.payout_method === 'usdt' && payoutAccount?.usdt_configured"
          class="space-y-2 rounded-xl border border-primary/25 bg-primary/[0.04] p-3.5 dark:bg-primary/[0.08]"
          data-testid="apply-snapshot-preview"
        >
          <div class="flex items-center gap-1.5 text-xs font-semibold text-primary">
            <UIcon name="i-lucide-lock" class="size-3.5 shrink-0" aria-hidden="true" />
            {{ t('subsiteAdmin.finance.withdrawals.applyModal.snapshotTitle') }}
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UBadge color="primary" variant="subtle" size="xs" class="font-mono uppercase">
              {{ networkLabel(payoutAccount.usdt_network) }}
            </UBadge>
            <span v-if="payoutAccount.usdt_label" class="text-xs text-muted">{{ payoutAccount.usdt_label }}</span>
          </div>
          <p class="break-all font-mono text-xs text-highlighted">
            {{ payoutAccount.usdt_address }}
          </p>
          <p class="text-[11px] leading-4 text-muted">
            {{ t('subsiteAdmin.finance.withdrawals.applyModal.snapshotNotice') }}
          </p>
        </div>

        <div
          v-else-if="applyForm.payout_method === 'alipay' && payoutAccount?.alipay_configured"
          class="space-y-2 rounded-xl border border-primary/25 bg-primary/[0.04] p-3.5 dark:bg-primary/[0.08]"
          data-testid="apply-snapshot-preview"
        >
          <div class="flex items-center gap-1.5 text-xs font-semibold text-primary">
            <UIcon name="i-lucide-lock" class="size-3.5 shrink-0" aria-hidden="true" />
            {{ t('subsiteAdmin.finance.withdrawals.applyModal.snapshotTitle') }}
          </div>
          <div class="flex items-center gap-3">
            <div v-if="payoutQrObjectUrl" class="shrink-0 rounded-lg bg-white p-1.5 ring-1 ring-black/10">
              <img
                :src="payoutQrObjectUrl"
                :alt="t('subsiteAdmin.finance.withdrawals.payoutSection.alipayTitle')"
                class="size-14 rounded object-contain"
              />
            </div>
            <div v-else class="icon-orb-primary flex size-12 shrink-0 items-center justify-center" aria-hidden="true">
              <UIcon name="i-lucide-qr-code" class="size-5" />
            </div>
            <div class="min-w-0 space-y-0.5">
              <p class="text-xs font-medium text-highlighted">
                {{ payoutAccount.alipay_account_name || t('subsiteAdmin.finance.withdrawals.payoutSection.alipayTitle') }}
              </p>
              <p class="text-[11px] leading-4 text-muted">
                {{ t('subsiteAdmin.finance.withdrawals.applyModal.snapshotNotice') }}
              </p>
            </div>
          </div>
        </div>

        <!-- Amount Field & Quick Pills -->
        <UFormField :label="t('subsiteAdmin.finance.withdrawals.applyModal.amountLabel')" required>
          <div class="space-y-2">
            <UInput
              :model-value="applyForm.amountText"
              type="number"
              inputmode="decimal"
              min="0"
              step="0.01"
              class="w-full"
              :color="applyAmountError ? 'error' : 'neutral'"
              :highlight="Boolean(applyAmountError)"
              :ui="{ base: 'tabular-nums' }"
              :placeholder="t('subsiteAdmin.finance.withdrawals.applyModal.amountPlaceholder')"
              data-testid="apply-amount-input"
              @update:model-value="onApplyAmountInput"
            >
              <template #leading>
                <span class="text-sm font-semibold text-muted">$</span>
              </template>
            </UInput>

            <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div class="flex flex-wrap items-center gap-x-3 gap-y-0.5 tabular-nums text-muted">
                <span>
                  {{ t('subsiteAdmin.finance.withdrawals.applyModal.availableHint', { amount: formatSubsiteUsd(effectiveSummary.available_commission, 2) }) }}
                </span>
                <span>
                  {{ t('subsiteAdmin.finance.withdrawals.kpi.minHint', { amount: formatSubsiteUsd(effectiveSummary.min_withdrawal_amount, 2) }) }}
                </span>
              </div>
              <div class="flex items-center gap-1.5">
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="soft"
                  :disabled="effectiveSummary.available_commission <= 0"
                  label="25%"
                  data-testid="apply-quick-25"
                  @click="fillQuickAmount(0.25)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="soft"
                  :disabled="effectiveSummary.available_commission <= 0"
                  label="50%"
                  data-testid="apply-quick-50"
                  @click="fillQuickAmount(0.5)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="primary"
                  variant="soft"
                  :disabled="effectiveSummary.available_commission <= 0"
                  :label="t('subsiteAdmin.finance.withdrawals.applyModal.quickAll')"
                  data-testid="apply-quick-all"
                  @click="fillQuickAmount(1)"
                />
              </div>
            </div>

            <p v-if="applyAmountError" class="text-xs text-error" data-testid="apply-amount-error">
              {{ applyAmountError }}
            </p>
          </div>
        </UFormField>

        <!-- Owner Note -->
        <UFormField :label="t('subsiteAdmin.finance.withdrawals.applyModal.noteLabel')">
          <UTextarea
            v-model="applyForm.owner_note"
            :rows="2"
            class="w-full"
            maxlength="300"
            :placeholder="t('subsiteAdmin.finance.withdrawals.applyModal.notePlaceholder')"
            data-testid="apply-owner-note-input"
            @update:model-value="onApplyNoteInput"
          />
          <div class="mt-1 text-right text-[11px] tabular-nums text-muted">
            {{ applyForm.owner_note.length }} / 300
          </div>
        </UFormField>
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeApplyModal" />
          <UButton
            type="submit"
            form="subsite-withdrawal-apply-form"
            color="primary"
            :loading="submittingWithdrawal"
            :disabled="!canSubmitWithdrawal"
            :label="t('subsiteAdmin.finance.withdrawals.applyModal.submitButton')"
            data-testid="withdrawal-apply-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 5: Cancel Pending Withdrawal Confirmation -->
    <ConfirmDialog
      :show="Boolean(pendingCancelItem)"
      :title="t('subsiteAdmin.finance.withdrawals.history.cancelConfirmTitle')"
      :message="
        pendingCancelItem
          ? t('subsiteAdmin.finance.withdrawals.history.cancelConfirmMessage', {
              requestNo: pendingCancelItem.request_no,
              amount: formatSubsiteUsd(pendingCancelItem.amount, 2),
            })
          : ''
      "
      danger
      @confirm="handleConfirmCancelWithdrawal"
      @cancel="pendingCancelItem = null"
    />

    <!-- Modal 6: QR Snapshot Lightbox (Always pure-white quiet-zone padding for Dark Mode scannability!) -->
    <BaseDialog
      :show="lightboxOpen"
      width="narrow"
      :title="lightboxTitle"
      @close="closeLightbox"
    >
      <div class="flex flex-col items-center gap-4 text-center" data-testid="withdrawal-qr-lightbox">
        <div
          v-if="lightboxLoading"
          class="flex h-64 w-64 items-center justify-center rounded-2xl border border-default bg-elevated/40 text-muted"
        >
          <UIcon name="i-lucide-loader-circle" class="size-7 animate-spin motion-reduce:animate-none" />
        </div>
        <div
          v-else-if="lightboxError || !lightboxUrl"
          class="flex h-52 w-full flex-col items-center justify-center gap-2 rounded-2xl border border-dashed border-default bg-elevated/35 p-4 text-sm text-muted"
        >
          <UIcon name="i-lucide-image-off" class="size-7 text-muted" />
          <p>{{ lightboxError || t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoadFailed') }}</p>
        </div>
        <div
          v-else
          class="inline-flex items-center justify-center rounded-2xl bg-white p-4 shadow-sm ring-1 ring-black/10"
          data-testid="qr-lightbox-white-frame"
        >
          <img
            :src="lightboxUrl"
            :alt="lightboxTitle"
            class="max-h-72 w-auto max-w-full rounded-lg object-contain"
            data-testid="qr-lightbox-img"
          />
        </div>

        <div class="w-full space-y-1 text-xs text-muted">
          <p v-if="lightboxRecipient" class="font-medium text-highlighted">
            {{ lightboxRecipient }}
          </p>
          <p v-if="lightboxSha256" class="font-mono text-[11px] opacity-85">
            {{ t('subsiteAdmin.finance.withdrawals.lightbox.shaPrefix') }}: {{ lightboxSha256.slice(0, 16) }}…
          </p>
          <p class="text-[11px]">
            {{ t('subsiteAdmin.finance.withdrawals.lightbox.scanHint') }}
          </p>
        </div>
      </div>

      <template #footer>
        <div class="flex justify-end">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="closeLightbox" />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script lang="ts">
interface UnresolvedWithdrawalAttempt {
  key: string
  scopeKey: string
  payout_method: 'usdt' | 'alipay'
  amount: number
  amountText: string
  owner_note: string
  expected_payout_version: string
  idempotencyKey: string
  dismissed?: boolean
}

const UNRESOLVED_WITHDRAWAL_STORAGE_KEY = 'subsite_unresolved_withdrawals_v1'

// Module-scoped + sessionStorage-backed so unresolved ambiguous-outcome withdrawal
// retries survive finance subtab unmounts, remounts, and full page reloads while
// keeping distinct withdrawal intents isolated.
const unresolvedWithdrawalStore = new Map<string, UnresolvedWithdrawalAttempt>()

function hydrateUnresolvedWithdrawalStore() {
  if (typeof window === 'undefined') return
  try {
    const raw = window.sessionStorage?.getItem(UNRESOLVED_WITHDRAWAL_STORAGE_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return
    for (const item of parsed) {
      if (
        item &&
        typeof item === 'object' &&
        typeof item.key === 'string' &&
        typeof item.scopeKey === 'string' &&
        typeof item.idempotencyKey === 'string' &&
        (item.payout_method === 'usdt' || item.payout_method === 'alipay') &&
        typeof item.amount === 'number' &&
        Number.isFinite(item.amount) &&
        item.amount > 0
      ) {
        unresolvedWithdrawalStore.set(item.key, {
          key: item.key,
          scopeKey: item.scopeKey,
          payout_method: item.payout_method,
          amount: item.amount,
          amountText: typeof item.amountText === 'string' ? item.amountText : item.amount.toFixed(2),
          owner_note: typeof item.owner_note === 'string' ? item.owner_note : '',
          expected_payout_version:
            typeof item.expected_payout_version === 'string' ? item.expected_payout_version : '',
          idempotencyKey: item.idempotencyKey,
          dismissed: Boolean(item.dismissed),
        })
      }
    }
  } catch {
    // Ignore storage read/parse errors in restricted contexts.
  }
}

function persistUnresolvedWithdrawalStore() {
  if (typeof window === 'undefined') return
  try {
    if (unresolvedWithdrawalStore.size === 0) {
      window.sessionStorage?.removeItem(UNRESOLVED_WITHDRAWAL_STORAGE_KEY)
    } else {
      window.sessionStorage?.setItem(
        UNRESOLVED_WITHDRAWAL_STORAGE_KEY,
        JSON.stringify(Array.from(unresolvedWithdrawalStore.values())),
      )
    }
  } catch {
    // Ignore storage quota/access errors.
  }
}

hydrateUnresolvedWithdrawalStore()

export function __resetUnresolvedWithdrawalStoreForTest() {
  unresolvedWithdrawalStore.clear()
  persistUnresolvedWithdrawalStore()
}
</script>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import { createObjectURLSafe, revokeObjectURLSafe } from '@/components/tickets/ticketImages'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteDateTime, formatSubsiteExactUsd, formatSubsiteUsd, type UiBadgeColor } from '@/utils/subsiteFormat'
import { passkeyAPI } from '@/api/passkey'
import { newClientID } from '@/api/tickets'
import {
  subsiteAdminAPI,
  type SubsitePayoutAccount,
  type SubsitePayoutMethod,
  type SubsitePayoutVerifyMethod,
  type SubsiteUsdtNetwork,
  type SubsiteWallet,
  type SubsiteWithdrawalItem,
  type SubsiteWithdrawalStatus,
  type SubsiteWithdrawalSummary,
} from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
    wallet?: SubsiteWallet | null
  }>(),
  {
    readOnly: false,
    wallet: null,
  },
)

const emit = defineEmits<{
  (e: 'overview-changed'): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = typeof useAuthStore === 'function' ? useAuthStore() : null
const { copyToClipboard } = useClipboard()

const MAX_ALIPAY_QR_BYTES = 2 * 1024 * 1024
const ALLOWED_QR_MIMES = new Set(['image/png', 'image/jpeg', 'image/jpg', 'image/webp', 'image/gif'])
const ALLOWED_QR_EXT_RE = /\.(png|jpe?g|webp|gif)$/i
const TRC20_RE = /^T[1-9A-HJ-NP-Za-km-z]{33}$/
const EVM_RE = /^0x[0-9a-fA-F]{40}$/
const EVM_ZERO_RE = /^0x0{40}$/i
const SOLANA_RE = /^[1-9A-HJ-NP-Za-km-z]{32,44}$/

const USDT_NETWORKS: ReadonlyArray<{ value: SubsiteUsdtNetwork; recommended?: boolean }> = [
  { value: 'trc20', recommended: true },
  { value: 'erc20' },
  { value: 'bep20' },
  { value: 'polygon' },
  { value: 'solana' },
]

// ==================== Core State ====================
let isUnmounted = false
const loaded = ref(false)
let initialLoadPromise: Promise<void> | null = null

const payoutAccount = ref<SubsitePayoutAccount | null>(null)
const payoutLoading = ref(false)
const payoutQrObjectUrl = ref('')
const payoutQrLoading = ref(false)
const payoutQrLoadError = ref(false)
let payoutQrController: AbortController | null = null
let payoutQrFetchSeq = 0
let payoutQrLoadedKey = ''
let listRequestSeq = 0

const withdrawals = ref<SubsiteWithdrawalItem[]>([])
const total = ref(0)
const listLoading = ref(false)
const summary = ref<SubsiteWithdrawalSummary | null>(null)

const query = reactive<{
  page: number
  page_size: number
  status: SubsiteWithdrawalStatus | ''
  payout_method: SubsitePayoutMethod | ''
  search: string
}>({
  page: 1,
  page_size: 20,
  status: '',
  payout_method: '',
  search: '',
})

const payoutSectionRef = ref<HTMLElement | null>(null)
const payoutSectionHighlighted = ref(false)
let payoutHighlightTimer: ReturnType<typeof setTimeout> | null = null

const copiedKey = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | null = null

const effectiveSummary = computed<SubsiteWithdrawalSummary>(() => {
  if (summary.value) return summary.value
  return {
    available_commission: Number(props.wallet?.available_commission ?? 0),
    frozen_commission: Number(props.wallet?.frozen_commission ?? 0),
    pending_withdrawal: Number(props.wallet?.pending_withdrawal ?? 0),
    total_withdrawn: Number(props.wallet?.total_withdrawn ?? 0),
    debt_balance: Number(props.wallet?.debt_balance ?? 0),
    min_withdrawal_amount: 10,
    pending_count: 0,
  }
})

const hasAnyConfiguredPayoutMethod = computed(
  () => Boolean(payoutAccount.value?.usdt_configured || payoutAccount.value?.alipay_configured),
)

const hasActiveFilters = computed(
  () => Boolean(query.status || query.payout_method || query.search.trim()),
)

// ==================== Table & Filter Options ====================
const statusFilterPills = computed<Array<{ value: SubsiteWithdrawalStatus | ''; label: string }>>(() => [
  { value: '', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.all') },
  { value: 'pending', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.pending') },
  { value: 'approved', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.approved') },
  { value: 'paid', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.paid') },
  { value: 'rejected', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.rejected') },
  { value: 'cancelled', label: t('subsiteAdmin.finance.withdrawals.history.statusFilter.cancelled') },
])

const methodFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.withdrawals.history.methodAll') },
  { value: 'usdt', label: t('subsiteAdmin.finance.withdrawals.history.methodUsdt') },
  { value: 'alipay', label: t('subsiteAdmin.finance.withdrawals.history.methodAlipay') },
])

const withdrawalColumns = computed<Column[]>(() => [
  { key: 'request', label: t('subsiteAdmin.finance.withdrawals.history.columns.request') },
  { key: 'amount', label: t('subsiteAdmin.finance.withdrawals.history.columns.amount'), class: 'text-right' },
  { key: 'payout', label: t('subsiteAdmin.finance.withdrawals.history.columns.payout') },
  { key: 'status', label: t('subsiteAdmin.finance.withdrawals.history.columns.status') },
  { key: 'receipt', label: t('subsiteAdmin.finance.withdrawals.history.columns.receipt') },
  { key: 'actions', label: t('subsiteAdmin.finance.withdrawals.history.columns.actions'), class: 'text-right' },
])

// ==================== Formatters & Helpers ====================
function networkLabel(net: string | null | undefined): string {
  const key = (net || '').trim().toLowerCase()
  if (!key) return '—'
  if (key === 'trc20' || key === 'erc20' || key === 'bep20' || key === 'polygon' || key === 'solana') {
    return t(`subsiteAdmin.finance.withdrawals.networks.${key}`)
  }
  return key.toUpperCase()
}

function withdrawalStatusColor(status: SubsiteWithdrawalStatus | string): UiBadgeColor {
  switch (status) {
    case 'pending':
      return 'warning'
    case 'approved':
      return 'info'
    case 'paid':
      return 'success'
    case 'rejected':
      return 'error'
    case 'cancelled':
    default:
      return 'neutral'
  }
}

function shortenAddress(raw: string, head = 8, tail = 6): string {
  const text = (raw || '').trim()
  if (text.length <= head + tail + 3) return text
  return `${text.slice(0, head)}…${text.slice(-tail)}`
}

function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

function copyWithFeedback(key: string, value: string) {
  if (!value) return
  void copyToClipboard(value)
  copiedKey.value = key
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedKey.value = ''
    copiedTimer = null
  }, 1800)
}

function scrollToPayoutConfig() {
  payoutSectionRef.value?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
  payoutSectionHighlighted.value = true
  if (payoutHighlightTimer) clearTimeout(payoutHighlightTimer)
  payoutHighlightTimer = setTimeout(() => {
    payoutSectionHighlighted.value = false
    payoutHighlightTimer = null
  }, 1600)
}

// ==================== Payout QR Blob Lifecycle ====================
function getPayoutQrIdentity(acc: SubsitePayoutAccount | null | undefined): string {
  if (!acc?.alipay_configured) return ''
  return `${acc.alipay_qr_sha256 || ''}|${acc.alipay_qr_updated_at || ''}`
}

function clearPayoutQrObjectUrl() {
  if (payoutQrObjectUrl.value) {
    revokeObjectURLSafe(payoutQrObjectUrl.value)
    payoutQrObjectUrl.value = ''
  }
  payoutQrLoadedKey = ''
}

function isSupportedImageBlob(blob: unknown): blob is Blob {
  if (!(blob instanceof Blob) || blob.size <= 0) return false
  const mime = (blob.type || '').trim().toLowerCase()
  if (!mime) return true
  if (mime === 'image/svg+xml') return false
  return ALLOWED_QR_MIMES.has(mime)
}

async function loadPayoutQrBlob(expectedIdentity?: string) {
  payoutQrController?.abort()
  if (!payoutAccount.value?.alipay_configured) {
    clearPayoutQrObjectUrl()
    payoutQrLoading.value = false
    payoutQrLoadError.value = false
    return
  }
  const identity = expectedIdentity ?? getPayoutQrIdentity(payoutAccount.value)
  // If QR identity changed (replacement upload / remote edit), immediately invalidate
  // the previous object URL so a failed fetch never leaves a stale QR next to the new recipient.
  if (payoutQrObjectUrl.value && payoutQrLoadedKey !== identity) {
    clearPayoutQrObjectUrl()
  }
  const seq = ++payoutQrFetchSeq
  const controller = new AbortController()
  payoutQrController = controller
  payoutQrLoading.value = true
  payoutQrLoadError.value = false
  const expectedSha256 = (payoutAccount.value?.alipay_qr_sha256 || '').trim()
  try {
    const blob = expectedSha256
      ? await subsiteAdminAPI.fetchSubsitePayoutAlipayQRBlob(controller.signal, expectedSha256)
      : await subsiteAdminAPI.fetchSubsitePayoutAlipayQRBlob(controller.signal)
    if (isUnmounted || seq !== payoutQrFetchSeq || controller.signal.aborted) return
    if (getPayoutQrIdentity(payoutAccount.value) !== identity) {
      clearPayoutQrObjectUrl()
      void loadPayoutAccount()
      return
    }
    if (!isSupportedImageBlob(blob)) {
      clearPayoutQrObjectUrl()
      payoutQrLoadError.value = true
      return
    }
    const nextUrl = createObjectURLSafe(blob)
    if (!nextUrl) {
      clearPayoutQrObjectUrl()
      payoutQrLoadError.value = true
      return
    }
    clearPayoutQrObjectUrl()
    payoutQrObjectUrl.value = nextUrl
    payoutQrLoadedKey = identity
  } catch (error) {
    if (!isUnmounted && seq === payoutQrFetchSeq && !controller.signal.aborted) {
      if (extractErrorCode(error) === 'SUBSITE_PAYOUT_ACCOUNT_CHANGED' || extractHttpStatus(error) === 409) {
        clearPayoutQrObjectUrl()
        void loadPayoutAccount()
        return
      }
      if (payoutQrLoadedKey !== identity) {
        clearPayoutQrObjectUrl()
      }
      payoutQrLoadError.value = true
    }
  } finally {
    if (!isUnmounted && seq === payoutQrFetchSeq && !controller.signal.aborted) {
      payoutQrLoading.value = false
    }
  }
}

// ==================== Data Loading ====================
async function loadPayoutAccount() {
  payoutLoading.value = true
  try {
    const prevIdentity = getPayoutQrIdentity(payoutAccount.value)
    const wasConfigured = Boolean(payoutAccount.value?.alipay_configured)
    const data = await subsiteAdminAPI.getSubsitePayoutAccount()
    if (isUnmounted) return
    payoutAccount.value = data
    const nextIdentity = getPayoutQrIdentity(data)
    if (!data.alipay_configured) {
      payoutQrController?.abort()
      clearPayoutQrObjectUrl()
      payoutQrLoadError.value = false
      payoutQrLoading.value = false
    } else if (!wasConfigured || !payoutQrObjectUrl.value || nextIdentity !== prevIdentity) {
      if (nextIdentity !== prevIdentity) {
        clearPayoutQrObjectUrl()
      }
      void loadPayoutQrBlob(nextIdentity)
    }
  } catch (error) {
    if (!isUnmounted && !isStepUpCancelled(error)) {
      appStore.showError(extractSubsiteErrorMessage(error, t('subsiteAdmin.states.loadFailed'), t))
    }
  } finally {
    if (!isUnmounted) payoutLoading.value = false
  }
}

async function loadWithdrawals() {
  const seq = ++listRequestSeq
  listLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSubsiteWithdrawals({
      page: query.page,
      page_size: query.page_size,
      ...(query.status ? { status: query.status } : {}),
      ...(query.payout_method ? { payout_method: query.payout_method } : {}),
      ...(query.search.trim() ? { search: query.search.trim() } : {}),
    })
    if (isUnmounted || seq !== listRequestSeq) return
    withdrawals.value = Array.isArray(res.items) ? res.items : []
    total.value = Number(res.total ?? withdrawals.value.length)
    if (typeof res.page === 'number' && Number.isFinite(res.page) && res.page > 0) {
      query.page = res.page
    }
    if (typeof res.page_size === 'number' && Number.isFinite(res.page_size) && res.page_size > 0) {
      query.page_size = res.page_size
    }
    if (res.summary) {
      summary.value = res.summary
    }
  } catch (error) {
    if (!isUnmounted && seq === listRequestSeq && !isStepUpCancelled(error)) {
      appStore.showError(extractSubsiteErrorMessage(error, t('subsiteAdmin.states.loadFailed'), t))
    }
  } finally {
    if (!isUnmounted && seq === listRequestSeq) listLoading.value = false
  }
}

async function refresh(): Promise<void> {
  loaded.value = true
  await Promise.all([loadPayoutAccount(), loadWithdrawals()])
}

async function ensureLoaded(): Promise<void> {
  if (loaded.value) return
  if (initialLoadPromise) return initialLoadPromise
  initialLoadPromise = refresh().finally(() => {
    initialLoadPromise = null
  })
  return initialLoadPromise
}

// ==================== Filter & Pagination Handlers ====================
function selectStatusFilter(next: SubsiteWithdrawalStatus | '') {
  if (query.status === next) return
  query.status = next
  query.page = 1
  void loadWithdrawals()
}

function handleMethodFilterChange(val: unknown) {
  const next = val === 'usdt' || val === 'alipay' ? val : ''
  query.payout_method = next
  query.page = 1
  void loadWithdrawals()
}

function handleSearchSubmit() {
  query.page = 1
  void loadWithdrawals()
}

function handlePageChange(page: number) {
  query.page = page
  void loadWithdrawals()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadWithdrawals()
}

// ==================== Unified Security Verification State ====================
const verifyMethod = ref<SubsitePayoutVerifyMethod>('email_code')
const verifyCode = ref('')
const verifyError = ref('')
const sendingVerifyCode = ref(false)
const verifyCooldown = ref(0)
const sentMaskedEmail = ref('')
const verifyingPasskey = ref(false)
const passkeyVerified = ref(false)
let passkeyGrantExpiresAt = 0
let passkeyExpiryTimer: ReturnType<typeof setTimeout> | null = null
let verifyTimer: ReturnType<typeof setInterval> | null = null

function clearPasskeyVerification() {
  passkeyVerified.value = false
  passkeyGrantExpiresAt = 0
  if (passkeyExpiryTimer) {
    clearTimeout(passkeyExpiryTimer)
    passkeyExpiryTimer = null
  }
}

function isPasskeyGrantValid(): boolean {
  if (!passkeyVerified.value) return false
  if (passkeyGrantExpiresAt > 0 && Date.now() >= passkeyGrantExpiresAt) {
    clearPasskeyVerification()
    return false
  }
  return true
}

const totpAvailable = computed(() => Boolean(payoutAccount.value?.verification?.totp_enabled))
const passkeyAvailable = computed(() => Boolean(payoutAccount.value?.verification?.passkey_enabled))
const emailAvailable = computed(() => {
  if (!payoutAccount.value?.verification) return true
  return Boolean(payoutAccount.value.verification.email_available)
})
const availableVerifyMethods = computed<SubsitePayoutVerifyMethod[]>(() => {
  const list: SubsitePayoutVerifyMethod[] = []
  if (totpAvailable.value) list.push('totp')
  if (passkeyAvailable.value) list.push('passkey')
  if (emailAvailable.value) list.push('email_code')
  return list
})
const effectiveMaskedEmail = computed(
  () => sentMaskedEmail.value || payoutAccount.value?.verification?.owner_email_masked || '',
)
const normalizedVerifyCode = computed(() => String(verifyCode.value ?? '').replace(/\s+/g, ''))
const isVerifyCodeReady = computed(() => {
  if (verifyMethod.value === 'passkey') return passkeyAvailable.value && passkeyVerified.value
  if (verifyMethod.value === 'email_code' && !emailAvailable.value) return false
  return /^\d{6}$/.test(normalizedVerifyCode.value)
})

function resetVerifyForm() {
  if (totpAvailable.value) {
    verifyMethod.value = 'totp'
  } else if (passkeyAvailable.value) {
    verifyMethod.value = 'passkey'
  } else {
    verifyMethod.value = 'email_code'
  }
  verifyCode.value = ''
  verifyError.value = ''
  clearPasskeyVerification()
}

function switchVerifyMethod(next: SubsitePayoutVerifyMethod) {
  if (next === 'email_code' && !emailAvailable.value) return
  if (next === 'totp' && !totpAvailable.value) return
  if (next === 'passkey' && !passkeyAvailable.value) return
  verifyMethod.value = next
  verifyCode.value = ''
  verifyError.value = ''
  clearPasskeyVerification()
}

async function handleVerifyPasskey() {
  if (verifyingPasskey.value || !passkeyAvailable.value) return
  if (typeof passkeyAPI.isSupported === 'function' && !passkeyAPI.isSupported()) {
    verifyError.value = t('subsiteAdmin.finance.withdrawals.verify.passkeyUnsupported')
    return
  }
  verifyingPasskey.value = true
  verifyError.value = ''
  try {
    const grant = await passkeyAPI.stepUp()
    if (isUnmounted) return
    clearPasskeyVerification()
    passkeyVerified.value = true
    const expiresAtMs =
      grant && typeof grant.expires_at === 'number' && grant.expires_at > 0
        ? grant.expires_at > 1e12
          ? grant.expires_at
          : grant.expires_at * 1000
        : grant && typeof grant.expires_in === 'number' && grant.expires_in > 0
          ? Date.now() + grant.expires_in * 1000
          : 0
    if (expiresAtMs > Date.now()) {
      passkeyGrantExpiresAt = expiresAtMs
      const delayMs = Math.max(250, expiresAtMs - Date.now())
      passkeyExpiryTimer = setTimeout(() => {
        if (!isUnmounted) {
          clearPasskeyVerification()
        }
      }, delayMs)
    }
  } catch (error) {
    if (!isUnmounted && !isStepUpCancelled(error)) {
      verifyError.value = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
    }
  } finally {
    if (!isUnmounted) verifyingPasskey.value = false
  }
}

function handlePayoutMutationError(error: unknown) {
  if (isUnmounted || isStepUpCancelled(error)) return
  if (verifyMethod.value === 'passkey' && extractErrorCode(error) === 'PAYOUT_PASSKEY_STEP_UP_REQUIRED') {
    clearPasskeyVerification()
    verifyError.value = t('subsiteAdmin.finance.withdrawals.applyModal.passkeyExpired')
    appStore.showError(verifyError.value)
    return
  }
  appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
}

function startVerifyCooldown(seconds: number) {
  verifyCooldown.value = Math.max(1, Math.trunc(seconds))
  if (verifyTimer) clearInterval(verifyTimer)
  verifyTimer = setInterval(() => {
    if (verifyCooldown.value <= 1) {
      verifyCooldown.value = 0
      if (verifyTimer) {
        clearInterval(verifyTimer)
        verifyTimer = null
      }
      return
    }
    verifyCooldown.value -= 1
  }, 1000)
}

async function handleSendVerifyCode() {
  if (sendingVerifyCode.value || verifyCooldown.value > 0 || !emailAvailable.value) return
  sendingVerifyCode.value = true
  verifyError.value = ''
  try {
    const res = await subsiteAdminAPI.sendSubsitePayoutVerifyCode()
    if (isUnmounted) return
    if (res.masked_email) sentMaskedEmail.value = res.masked_email
    startVerifyCooldown(res.cooldown_seconds || 60)
    appStore.showSuccess(
      t('subsiteAdmin.finance.withdrawals.verify.codeSent', {
        email: res.masked_email || effectiveMaskedEmail.value,
      }),
    )
  } catch (error) {
    if (!isUnmounted && !isStepUpCancelled(error)) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  } finally {
    if (!isUnmounted) sendingVerifyCode.value = false
  }
}

function validateVerifyCodeBeforeSubmit(): boolean {
  if (verifyMethod.value === 'passkey') {
    if (!isPasskeyGrantValid()) {
      verifyError.value = t('subsiteAdmin.finance.withdrawals.verify.passkeyRequired')
      return false
    }
    verifyError.value = ''
    return true
  }
  if (!isVerifyCodeReady.value) {
    verifyError.value = t('subsiteAdmin.finance.withdrawals.verify.codeRequired')
    return false
  }
  verifyError.value = ''
  return true
}

// ==================== Modal 1: Edit USDT ====================
const usdtModalOpen = ref(false)
const savingUsdt = ref(false)
const usdtAddressTouched = ref(false)
const usdtForm = reactive<{
  network: SubsiteUsdtNetwork
  address: string
  label: string
}>({
  network: 'trc20',
  address: '',
  label: '',
})

function validateUsdtAddress(network: SubsiteUsdtNetwork, raw: string): string {
  const addr = raw.trim()
  if (!addr) return t('subsiteAdmin.finance.withdrawals.usdtModal.errors.required')
  if (network === 'trc20') {
    return TRC20_RE.test(addr) ? '' : t('subsiteAdmin.finance.withdrawals.usdtModal.errors.trc20')
  }
  if (network === 'solana') {
    return SOLANA_RE.test(addr) && !/^1+$/.test(addr)
      ? ''
      : t('subsiteAdmin.finance.withdrawals.usdtModal.errors.solana')
  }
  return EVM_RE.test(addr) && !EVM_ZERO_RE.test(addr)
    ? ''
    : t('subsiteAdmin.finance.withdrawals.usdtModal.errors.evm')
}

const usdtAddressValidationError = computed(() => validateUsdtAddress(usdtForm.network, usdtForm.address))

function openUsdtModal() {
  if (props.readOnly) return
  const existingNet = payoutAccount.value?.usdt_network
  usdtForm.network =
    existingNet === 'trc20' ||
    existingNet === 'erc20' ||
    existingNet === 'bep20' ||
    existingNet === 'polygon' ||
    existingNet === 'solana'
      ? existingNet
      : 'trc20'
  usdtForm.address = payoutAccount.value?.usdt_address || ''
  usdtForm.label = payoutAccount.value?.usdt_label || ''
  usdtAddressTouched.value = false
  resetVerifyForm()
  usdtModalOpen.value = true
}

function closeUsdtModal() {
  usdtModalOpen.value = false
}

function selectUsdtNetwork(next: SubsiteUsdtNetwork) {
  usdtForm.network = next
  if (usdtForm.address.trim()) usdtAddressTouched.value = true
}

async function handleSaveUsdt() {
  usdtAddressTouched.value = true
  if (usdtAddressValidationError.value || !validateVerifyCodeBeforeSubmit()) return
  savingUsdt.value = true
  try {
    const updated = await subsiteAdminAPI.updateSubsitePayoutAccount({
      usdt_network: usdtForm.network,
      usdt_address: usdtForm.address.trim(),
      usdt_label: usdtForm.label.trim(),
      verify_method: verifyMethod.value,
      ...(verifyMethod.value !== 'passkey' ? { verify_code: normalizedVerifyCode.value } : {}),
    })
    if (isUnmounted) return
    payoutAccount.value = updated
    usdtModalOpen.value = false
    appStore.showSuccess(t('subsiteAdmin.finance.withdrawals.usdtModal.saveSuccess'))
  } catch (error) {
    handlePayoutMutationError(error)
  } finally {
    if (!isUnmounted) savingUsdt.value = false
  }
}

// ==================== Modal 2: Upload Alipay QR ====================
const alipayModalOpen = ref(false)
const uploadingAlipay = ref(false)
const alipayDragging = ref(false)
const alipayFileInputRef = ref<HTMLInputElement | null>(null)
const alipaySelectedFile = ref<File | null>(null)
const alipayLocalPreviewUrl = ref('')
const alipayFileError = ref('')
const alipayAccountName = ref('')

function revokeAlipayLocalPreview() {
  if (alipayLocalPreviewUrl.value) {
    revokeObjectURLSafe(alipayLocalPreviewUrl.value)
    alipayLocalPreviewUrl.value = ''
  }
}

function clearSelectedAlipayFile() {
  revokeAlipayLocalPreview()
  alipaySelectedFile.value = null
  alipayFileError.value = ''
  if (alipayFileInputRef.value) {
    alipayFileInputRef.value.value = ''
  }
}

function openAlipayModal() {
  if (props.readOnly) return
  clearSelectedAlipayFile()
  alipayAccountName.value = payoutAccount.value?.alipay_account_name || ''
  alipayDragging.value = false
  resetVerifyForm()
  alipayModalOpen.value = true
}

function closeAlipayModal() {
  alipayModalOpen.value = false
  alipayDragging.value = false
  clearSelectedAlipayFile()
}

function triggerAlipayFilePick() {
  alipayFileInputRef.value?.click()
}

function acceptAlipayFile(file: File | null | undefined) {
  if (!file) return
  const mime = (file.type || '').trim().toLowerCase()
  const name = (file.name || '').trim()

  if (mime === 'image/svg+xml' || /\.svg$/i.test(name)) {
    const msg = t('subsiteAdmin.finance.withdrawals.alipayModal.errors.svgForbidden')
    alipayFileError.value = msg
    appStore.showError(msg)
    return
  }

  const validType = mime ? ALLOWED_QR_MIMES.has(mime) : ALLOWED_QR_EXT_RE.test(name)
  if (!validType) {
    const msg = t('subsiteAdmin.finance.withdrawals.alipayModal.errors.invalidType')
    alipayFileError.value = msg
    appStore.showError(msg)
    return
  }

  if (file.size <= 0 || file.size > MAX_ALIPAY_QR_BYTES) {
    const msg = t('subsiteAdmin.finance.withdrawals.alipayModal.errors.tooLarge')
    alipayFileError.value = msg
    appStore.showError(msg)
    return
  }

  revokeAlipayLocalPreview()
  alipayFileError.value = ''
  alipaySelectedFile.value = file
  alipayLocalPreviewUrl.value = createObjectURLSafe(file)
}

function handleAlipayFileInputChange(event: Event) {
  const input = event.target as HTMLInputElement | null
  const file = input?.files?.[0]
  if (input) input.value = ''
  acceptAlipayFile(file)
}

function handleAlipayDrop(event: DragEvent) {
  alipayDragging.value = false
  const file = event.dataTransfer?.files?.[0]
  acceptAlipayFile(file)
}

async function handleUploadAlipayQr() {
  if (!alipaySelectedFile.value) {
    alipayFileError.value = t('subsiteAdmin.finance.withdrawals.alipayModal.errors.fileRequired')
    return
  }
  if (!validateVerifyCodeBeforeSubmit()) return
  uploadingAlipay.value = true
  try {
    const updated = await subsiteAdminAPI.uploadSubsitePayoutAlipayQR({
      file: alipaySelectedFile.value,
      alipay_account_name: alipayAccountName.value.trim(),
      verify_method: verifyMethod.value,
      ...(verifyMethod.value !== 'passkey' ? { verify_code: normalizedVerifyCode.value } : {}),
    })
    if (isUnmounted) return
    const prevIdentity = getPayoutQrIdentity(payoutAccount.value)
    payoutAccount.value = updated
    const nextIdentity = getPayoutQrIdentity(updated)
    if (nextIdentity !== prevIdentity) {
      clearPayoutQrObjectUrl()
    }
    closeAlipayModal()
    appStore.showSuccess(t('subsiteAdmin.finance.withdrawals.alipayModal.uploadSuccess'))
    void loadPayoutQrBlob(nextIdentity)
  } catch (error) {
    handlePayoutMutationError(error)
  } finally {
    if (!isUnmounted) uploadingAlipay.value = false
  }
}

// ==================== Modal 3: Clear Payout Method ====================
const clearTarget = ref<SubsitePayoutMethod | null>(null)
const clearingPayout = ref(false)

function openClearModal(target: SubsitePayoutMethod) {
  if (props.readOnly) return
  resetVerifyForm()
  clearTarget.value = target
}

function closeClearModal() {
  clearTarget.value = null
}

async function handleConfirmClearPayout() {
  const target = clearTarget.value
  if (!target || !validateVerifyCodeBeforeSubmit()) return
  clearingPayout.value = true
  try {
    const updated = await subsiteAdminAPI.updateSubsitePayoutAccount({
      ...(target === 'usdt' ? { clear_usdt: true } : { clear_alipay_qr: true }),
      verify_method: verifyMethod.value,
      ...(verifyMethod.value !== 'passkey' ? { verify_code: normalizedVerifyCode.value } : {}),
    })
    if (isUnmounted) return
    payoutAccount.value = updated
    clearTarget.value = null
    if (target === 'alipay') {
      payoutQrController?.abort()
      clearPayoutQrObjectUrl()
    }
    appStore.showSuccess(
      target === 'usdt'
        ? t('subsiteAdmin.finance.withdrawals.clearModal.usdtCleared')
        : t('subsiteAdmin.finance.withdrawals.clearModal.alipayCleared'),
    )
  } catch (error) {
    handlePayoutMutationError(error)
  } finally {
    if (!isUnmounted) clearingPayout.value = false
  }
}

// ==================== Modal 4: Apply Commission Withdrawal ====================
const CENT_AMOUNT_RE = /^\d+(?:\.\d{1,2})?$/
const applyModalOpen = ref(false)
const submittingWithdrawal = ref(false)
const applyIdempotencyKey = ref('')
let applyIdempotencyIntentKey = ''
const unresolvedAttemptsVersion = ref(0)
const applyAmountTouched = ref(false)

function getWithdrawalScopeKey(): string {
  const userId = Number(authStore?.user?.id ?? 0)
  const host = typeof window !== 'undefined' ? window.location.host : ''
  return `${userId}:${host}`
}

const scopedUnresolvedAttempts = computed<UnresolvedWithdrawalAttempt[]>(() => {
  void unresolvedAttemptsVersion.value
  const scope = getWithdrawalScopeKey()
  const list: UnresolvedWithdrawalAttempt[] = []
  for (const item of unresolvedWithdrawalStore.values()) {
    if (item.scopeKey === scope) list.push(item)
  }
  return list
})

const visibleUnresolvedAttempts = computed<UnresolvedWithdrawalAttempt[]>(() =>
  scopedUnresolvedAttempts.value.filter((item) => !item.dismissed),
)

function dismissUnresolvedAttempt(key: string) {
  const existing = unresolvedWithdrawalStore.get(key)
  if (!existing) return
  existing.dismissed = true
  persistUnresolvedWithdrawalStore()
  unresolvedAttemptsVersion.value += 1
}
const applyForm = reactive<{
  payout_method: SubsitePayoutMethod | ''
  amountText: string
  owner_note: string
}>({
  payout_method: '',
  amountText: '',
  owner_note: '',
})

const parsedApplyAmount = computed(() => {
  const raw = String(applyForm.amountText ?? '').trim()
  if (!raw) return Number.NaN
  const num = Number(raw)
  return Number.isFinite(num) ? num : Number.NaN
})

const hasValidCentPrecision = computed(() => {
  const raw = String(applyForm.amountText ?? '').trim()
  if (!raw) return false
  return CENT_AMOUNT_RE.test(raw)
})

const applyAmountError = computed(() => {
  if (!applyAmountTouched.value && !String(applyForm.amountText ?? '').trim()) return ''
  const amount = parsedApplyAmount.value
  if (!Number.isFinite(amount) || amount <= 0) {
    return t('subsiteAdmin.finance.withdrawals.applyModal.errors.invalidAmount')
  }
  if (!hasValidCentPrecision.value) {
    return t('subsiteAdmin.finance.withdrawals.applyModal.errors.invalidPrecision')
  }
  const minAmount = effectiveSummary.value.min_withdrawal_amount
  if (amount + 1e-8 < minAmount) {
    return t('subsiteAdmin.finance.withdrawals.applyModal.errors.belowMin', {
      min: formatSubsiteUsd(minAmount, 2),
    })
  }
  const available = effectiveSummary.value.available_commission
  if (amount > available + 1e-8) {
    return t('subsiteAdmin.finance.withdrawals.applyModal.errors.exceedsAvailable', {
      available: formatSubsiteUsd(available, 2),
    })
  }
  return ''
})

const canSubmitWithdrawal = computed(() => {
  if (props.readOnly || submittingWithdrawal.value) return false
  if (effectiveSummary.value.debt_balance > 0) return false
  if (!applyForm.payout_method) return false
  if (applyForm.payout_method === 'usdt' && !payoutAccount.value?.usdt_configured) return false
  if (applyForm.payout_method === 'alipay' && !payoutAccount.value?.alipay_configured) return false
  const amount = parsedApplyAmount.value
  if (!Number.isFinite(amount) || amount <= 0 || !hasValidCentPrecision.value) return false
  if (amount + 1e-8 < effectiveSummary.value.min_withdrawal_amount) return false
  if (amount > effectiveSummary.value.available_commission + 1e-8) return false
  return true
})

function currentExpectedPayoutVersion(method: SubsitePayoutMethod | ''): string {
  if (method === 'usdt') return (payoutAccount.value?.usdt_version || '').trim()
  if (method === 'alipay') return (payoutAccount.value?.alipay_version || '').trim()
  return ''
}

function buildNormalizedApplyIntentKey(): string {
  const amt = parsedApplyAmount.value
  const amtNorm = Number.isFinite(amt) && amt > 0 ? amt.toFixed(2) : ''
  const payoutVer = currentExpectedPayoutVersion(applyForm.payout_method)
  return `${getWithdrawalScopeKey()}|${applyForm.payout_method}|${amtNorm}|${applyForm.owner_note.trim()}|${payoutVer}`
}

function syncApplyIdempotencyKey() {
  const nextIntent = buildNormalizedApplyIntentKey()
  const existingUnresolved = unresolvedWithdrawalStore.get(nextIntent)
  if (existingUnresolved) {
    applyIdempotencyKey.value = existingUnresolved.idempotencyKey
    applyIdempotencyIntentKey = nextIntent
    return
  }
  if (nextIntent !== applyIdempotencyIntentKey || !applyIdempotencyKey.value) {
    applyIdempotencyKey.value = newClientID()
    applyIdempotencyIntentKey = nextIntent
  }
}

function openApplyModal() {
  if (props.readOnly) return
  if (payoutAccount.value?.usdt_configured) {
    applyForm.payout_method = 'usdt'
  } else if (payoutAccount.value?.alipay_configured) {
    applyForm.payout_method = 'alipay'
  } else {
    applyForm.payout_method = ''
  }
  applyForm.amountText = ''
  applyForm.owner_note = ''
  applyAmountTouched.value = false
  applyIdempotencyIntentKey = ''
  applyIdempotencyKey.value = newClientID()
  applyModalOpen.value = true
}

function closeApplyModal() {
  applyModalOpen.value = false
}

function onApplyAmountInput(val: string | number | null | undefined) {
  applyForm.amountText = val == null ? '' : String(val)
  applyAmountTouched.value = true
  syncApplyIdempotencyKey()
}

function onApplyNoteInput() {
  syncApplyIdempotencyKey()
}

function selectApplyMethod(method: SubsitePayoutMethod) {
  if (method === 'usdt' && !payoutAccount.value?.usdt_configured) return
  if (method === 'alipay' && !payoutAccount.value?.alipay_configured) return
  if (applyForm.payout_method === method) return
  applyForm.payout_method = method
  syncApplyIdempotencyKey()
}

function jumpFromApplyToConfig(method: SubsitePayoutMethod) {
  applyModalOpen.value = false
  if (method === 'usdt') openUsdtModal()
  else openAlipayModal()
}

function fillQuickAmount(ratio: number) {
  const available = Math.max(0, effectiveSummary.value.available_commission)
  const raw = ratio >= 1 ? Math.floor(available * 100 + 1e-9) / 100 : Math.floor(available * ratio * 100 + 1e-9) / 100
  applyForm.amountText = raw > 0 ? raw.toFixed(2) : ''
  applyAmountTouched.value = true
  syncApplyIdempotencyKey()
}

function extractErrorCode(error: unknown): string {
  const err = error as {
    code?: string
    reason?: string
    response?: { status?: number; data?: { code?: string; reason?: string; error?: { code?: string; reason?: string } } }
  } | null
  return String(
    err?.response?.data?.reason ||
      err?.response?.data?.error?.reason ||
      err?.response?.data?.code ||
      err?.reason ||
      err?.code ||
      '',
  )
}

function extractHttpStatus(error: unknown): number {
  const err = error as { status?: number; response?: { status?: number } } | null
  return Number(err?.response?.status ?? err?.status ?? 0)
}

async function executeWithdrawalSubmission(payload: {
  intentKey: string
  scopeKey: string
  payout_method: SubsitePayoutMethod
  amount: number
  amountText: string
  owner_note: string
  expected_payout_version: string
  idempotencyKey: string
  isUnresolvedRetry?: boolean
}) {
  // Reserve the attempt in module-scoped store BEFORE sending the POST so even if
  // the owner switches finance subtabs while the request is in-flight, the remounted
  // panel still knows the exact idempotency key and payout snapshot.
  unresolvedWithdrawalStore.set(payload.intentKey, {
    key: payload.intentKey,
    scopeKey: payload.scopeKey,
    payout_method: payload.payout_method,
    amount: payload.amount,
    amountText: payload.amountText,
    owner_note: payload.owner_note,
    expected_payout_version: payload.expected_payout_version,
    idempotencyKey: payload.idempotencyKey,
    dismissed: false,
  })
  persistUnresolvedWithdrawalStore()
  unresolvedAttemptsVersion.value += 1
  submittingWithdrawal.value = true
  try {
    const res = await subsiteAdminAPI.createSubsiteWithdrawal({
      amount: payload.amount,
      payout_method: payload.payout_method,
      ...(payload.owner_note ? { owner_note: payload.owner_note } : {}),
      ...(payload.expected_payout_version ? { expected_payout_version: payload.expected_payout_version } : {}),
      idempotency_key: payload.idempotencyKey,
    })
    // Settle shared retry state unconditionally even if the component unmounted mid-flight,
    // but only when the stored attempt still matches this completing idempotency key.
    if (unresolvedWithdrawalStore.get(payload.intentKey)?.idempotencyKey === payload.idempotencyKey) {
      unresolvedWithdrawalStore.delete(payload.intentKey)
      persistUnresolvedWithdrawalStore()
      unresolvedAttemptsVersion.value += 1
    }
    if (isUnmounted) return
    if (applyIdempotencyIntentKey === payload.intentKey && applyIdempotencyKey.value === payload.idempotencyKey) {
      applyIdempotencyKey.value = ''
      applyIdempotencyIntentKey = ''
    }
    applyModalOpen.value = false
    const resolvedMethod =
      res.withdrawal.payout_method === 'usdt'
        ? t('subsiteAdmin.finance.withdrawals.applyModal.usdtOptionTitle')
        : t('subsiteAdmin.finance.withdrawals.applyModal.alipayOptionTitle')
    appStore.showSuccess(
      payload.isUnresolvedRetry
        ? t('subsiteAdmin.finance.withdrawals.applyModal.unresolvedResolvedNotice', {
            requestNo: res.withdrawal.request_no,
            method: resolvedMethod,
          })
        : t('subsiteAdmin.finance.withdrawals.applyModal.submitSuccess', {
            requestNo: res.withdrawal.request_no,
          }),
    )
    emit('overview-changed')
    await loadWithdrawals()
  } catch (error) {
    const code = extractErrorCode(error)
    const status = extractHttpStatus(error)
    const stepUpCancelled = isStepUpCancelled(error)
    // Only discard the reserved retry key when the server definitively rejected this intent
    // (never discard on timeout/5xx/429 rate-limit/408/401/403/423/425 or cancelled step-up).
    const isDefinitiveClientReject =
      !stepUpCancelled &&
      status >= 400 &&
      status < 500 &&
      status !== 401 &&
      status !== 403 &&
      status !== 408 &&
      status !== 423 &&
      status !== 425 &&
      status !== 429
    const existing = unresolvedWithdrawalStore.get(payload.intentKey)
    if (existing && existing.idempotencyKey === payload.idempotencyKey) {
      if (code === 'SUBSITE_PAYOUT_ACCOUNT_CHANGED' || isDefinitiveClientReject) {
        unresolvedWithdrawalStore.delete(payload.intentKey)
        persistUnresolvedWithdrawalStore()
        unresolvedAttemptsVersion.value += 1
      } else {
        existing.dismissed = false
        persistUnresolvedWithdrawalStore()
        unresolvedAttemptsVersion.value += 1
      }
    }
    if (!isUnmounted && !stepUpCancelled) {
      if (code === 'SUBSITE_PAYOUT_ACCOUNT_CHANGED') {
        applyIdempotencyKey.value = newClientID()
        applyIdempotencyIntentKey = ''
        appStore.showError(t('subsiteAdmin.finance.withdrawals.applyModal.errors.payoutChanged'))
        void loadPayoutAccount()
      } else {
        appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
      }
    }
  } finally {
    if (!isUnmounted) submittingWithdrawal.value = false
  }
}

async function handleRetryUnresolvedAttempt(attempt: UnresolvedWithdrawalAttempt) {
  if (submittingWithdrawal.value) return
  await executeWithdrawalSubmission({
    intentKey: attempt.key,
    scopeKey: attempt.scopeKey,
    payout_method: attempt.payout_method,
    amount: attempt.amount,
    amountText: attempt.amountText,
    owner_note: attempt.owner_note,
    expected_payout_version: attempt.expected_payout_version,
    idempotencyKey: attempt.idempotencyKey,
    isUnresolvedRetry: true,
  })
}

async function handleSubmitWithdrawal() {
  applyAmountTouched.value = true
  if (effectiveSummary.value.debt_balance > 0) {
    appStore.showError(t('subsiteAdmin.finance.withdrawals.applyModal.errors.debtBlocked'))
    return
  }
  if (!applyForm.payout_method) {
    appStore.showError(t('subsiteAdmin.finance.withdrawals.applyModal.errors.methodRequired'))
    return
  }
  if (!canSubmitWithdrawal.value) return
  syncApplyIdempotencyKey()
  const intentKey = buildNormalizedApplyIntentKey()
  const idemKey = applyIdempotencyKey.value || newClientID()
  applyIdempotencyKey.value = idemKey
  applyIdempotencyIntentKey = intentKey
  const expectedPayoutVersion = currentExpectedPayoutVersion(applyForm.payout_method)

  await executeWithdrawalSubmission({
    intentKey,
    scopeKey: getWithdrawalScopeKey(),
    payout_method: applyForm.payout_method,
    amount: parsedApplyAmount.value,
    amountText: String(applyForm.amountText ?? '').trim(),
    owner_note: applyForm.owner_note.trim(),
    expected_payout_version: expectedPayoutVersion,
    idempotencyKey: idemKey,
  })
}

// ==================== Modal 5: Cancel Pending Withdrawal ====================
const pendingCancelItem = ref<SubsiteWithdrawalItem | null>(null)
const cancellingWithdrawal = ref(false)

async function handleConfirmCancelWithdrawal() {
  const target = pendingCancelItem.value
  pendingCancelItem.value = null
  if (!target || cancellingWithdrawal.value) return
  cancellingWithdrawal.value = true
  try {
    await subsiteAdminAPI.cancelSubsiteWithdrawal(target.id)
    if (isUnmounted) return
    appStore.showSuccess(t('subsiteAdmin.finance.withdrawals.history.cancelSuccess'))
    emit('overview-changed')
    await loadWithdrawals()
  } catch (error) {
    if (!isUnmounted && !isStepUpCancelled(error)) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  } finally {
    if (!isUnmounted) cancellingWithdrawal.value = false
  }
}

// ==================== Modal 6: QR Snapshot Lightbox ====================
const lightboxOpen = ref(false)
const lightboxTitle = ref('')
const lightboxRecipient = ref('')
const lightboxSha256 = ref('')
const lightboxUrl = ref('')
const lightboxOwnsUrl = ref(false)
const lightboxLoading = ref(false)
const lightboxError = ref('')
let lightboxController: AbortController | null = null
let lightboxSeq = 0

function releaseLightboxUrl() {
  if (lightboxOwnsUrl.value && lightboxUrl.value) {
    revokeObjectURLSafe(lightboxUrl.value)
  }
  lightboxUrl.value = ''
  lightboxOwnsUrl.value = false
}

function closeLightbox() {
  lightboxController?.abort()
  lightboxOpen.value = false
  lightboxLoading.value = false
  lightboxError.value = ''
  releaseLightboxUrl()
}

function openPayoutQrLightbox() {
  if (!payoutQrObjectUrl.value) return
  lightboxController?.abort()
  releaseLightboxUrl()
  lightboxTitle.value = t('subsiteAdmin.finance.withdrawals.lightbox.payoutQrTitle')
  lightboxRecipient.value = payoutAccount.value?.alipay_account_name || ''
  lightboxSha256.value = payoutAccount.value?.alipay_qr_sha256 || ''
  lightboxUrl.value = payoutQrObjectUrl.value
  lightboxOwnsUrl.value = false
  lightboxLoading.value = false
  lightboxError.value = ''
  lightboxOpen.value = true
}

async function openWithdrawalQrLightbox(item: SubsiteWithdrawalItem) {
  lightboxController?.abort()
  releaseLightboxUrl()
  const seq = ++lightboxSeq
  const controller = new AbortController()
  lightboxController = controller
  lightboxTitle.value = t('subsiteAdmin.finance.withdrawals.lightbox.snapshotQrTitle', {
    requestNo: item.request_no,
  })
  lightboxRecipient.value = item.snapshot_alipay_account_name || ''
  lightboxSha256.value = item.snapshot_alipay_qr_sha256 || ''
  lightboxLoading.value = true
  lightboxError.value = ''
  lightboxOpen.value = true
  try {
    const blob = await subsiteAdminAPI.fetchSubsiteWithdrawalAlipayQRBlob(item.id, controller.signal)
    if (isUnmounted || seq !== lightboxSeq || controller.signal.aborted) return
    if (!isSupportedImageBlob(blob)) {
      lightboxError.value = t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoadFailed')
      return
    }
    const nextUrl = createObjectURLSafe(blob)
    if (!nextUrl) {
      lightboxError.value = t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoadFailed')
      return
    }
    lightboxUrl.value = nextUrl
    lightboxOwnsUrl.value = true
  } catch (error) {
    if (!isUnmounted && seq === lightboxSeq && !controller.signal.aborted) {
      lightboxError.value = extractSubsiteErrorMessage(
        error,
        t('subsiteAdmin.finance.withdrawals.payoutSection.qrLoadFailed'),
        t,
      )
    }
  } finally {
    if (!isUnmounted && seq === lightboxSeq && !controller.signal.aborted) {
      lightboxLoading.value = false
    }
  }
}

// ==================== Lifecycle ====================
onMounted(() => {
  void ensureLoaded()
})

onUnmounted(() => {
  isUnmounted = true
  payoutQrController?.abort()
  lightboxController?.abort()
  clearPayoutQrObjectUrl()
  revokeAlipayLocalPreview()
  releaseLightboxUrl()
  clearPasskeyVerification()
  if (verifyTimer) {
    clearInterval(verifyTimer)
    verifyTimer = null
  }
  if (copiedTimer) {
    clearTimeout(copiedTimer)
    copiedTimer = null
  }
  if (payoutHighlightTimer) {
    clearTimeout(payoutHighlightTimer)
    payoutHighlightTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
  openApplyModal,
})
</script>

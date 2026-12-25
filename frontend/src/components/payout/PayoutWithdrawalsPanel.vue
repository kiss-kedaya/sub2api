<template>
  <div class="space-y-4 sm:space-y-5" :data-testid="panelTestId">
    <!-- Section 1: Header & Optional 4-Metric Wallet Summary -->
    <div v-if="showHeaderSummary" class="surface-card space-y-4 p-4 sm:p-5">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div class="flex min-w-0 items-start gap-3">
          <div class="icon-orb-primary mt-0.5 flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
            <UIcon name="i-kubai-banknote" class="size-5" />
          </div>
          <div class="flex min-w-0 items-center gap-1.5">
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('payoutWithdrawals.title') }}
            </h2>
            <HelpTooltip :content="t('payoutWithdrawals.description')" width-class="w-72" />
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2 sm:shrink-0">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-settings"
            class="flex-1 justify-center sm:flex-initial"
            :label="t('payoutWithdrawals.configShortcutButton')"
            data-testid="scroll-payout-config-btn"
            @click="scrollToPayoutConfig"
          />
          <UButton
            color="primary"
            icon="i-kubai-banknote"
            class="flex-1 justify-center sm:flex-initial"
            :disabled="readOnly || effectiveDebtBalance > 0"
            :label="t('payoutWithdrawals.applyButton')"
            data-testid="open-withdrawal-apply-btn"
            @click="() => openApplyModal()"
          />
        </div>
      </div>

      <!-- Debt Blocker Alert (rendered directly without empty wrapper to prevent space-y double gap) -->
      <UAlert
        v-if="effectiveDebtBalance > 0"
        color="error"
        variant="subtle"
        role="alert"
        icon="i-kubai-octagon-alert"
        :title="t('payoutWithdrawals.debtAlertTitle', { amount: formatUsd(effectiveDebtBalance, 2) })"
        :description="t('payoutWithdrawals.debtAlertDescription')"
        data-testid="withdrawal-debt-alert"
      />

      <!-- 4-Metric KPI Strip: 2x2 mobile / 4-col desktop, break-words never truncate on balances -->
      <div class="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-cols-4" data-testid="withdrawal-kpi-strip">
        <div
          class="flex min-w-0 flex-col rounded-xl border border-success/25 bg-success/[0.04] p-3.5 sm:p-4 dark:bg-success/[0.07]"
          data-testid="kpi-available-commission"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-kubai-wallet" class="size-3.5 shrink-0 text-success sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('payoutWithdrawals.kpi.availableCommission') }}</span>
          </p>
          <p class="amount amount-positive mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums sm:text-2xl">
            {{ formatUsd(effectiveSummary.available_commission, 2) }}
          </p>
          <p
            v-if="effectiveMinWithdrawalAmount !== null"
            class="mt-auto pt-1.5 text-[11px] tabular-nums text-muted sm:text-xs"
            data-testid="kpi-min-withdrawal-hint"
          >
            {{ t('payoutWithdrawals.kpi.minHint', { amount: formatUsd(effectiveMinWithdrawalAmount, 2) }) }}
          </p>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-pending-withdrawal"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-kubai-clock" class="size-3.5 shrink-0 text-warning sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('payoutWithdrawals.kpi.pendingWithdrawal') }}</span>
          </p>
          <p class="amount amount-pending mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums sm:text-2xl">
            {{ formatUsd(effectiveSummary.pending_withdrawal, 2) }}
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
              {{ t('payoutWithdrawals.kpi.pendingCount', { count: effectiveSummary.pending_count }) }}
            </UBadge>
            <span v-else class="text-[11px] text-muted sm:text-xs">
              {{ t('payoutWithdrawals.kpi.noPending') }}
            </span>
          </div>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-frozen-commission"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-kubai-snowflake" class="size-3.5 shrink-0 text-muted sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('payoutWithdrawals.kpi.frozenCommission') }}</span>
            <HelpTooltip :content="t('payoutWithdrawals.kpi.frozenHint')" width-class="w-56" />
          </p>
          <p class="mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums text-default sm:text-2xl">
            {{ formatUsd(effectiveSummary.frozen_commission, 2) }}
          </p>
        </div>

        <div
          class="flex min-w-0 flex-col rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4"
          data-testid="kpi-total-withdrawn"
        >
          <p class="flex items-center gap-1.5 text-[11px] font-medium text-muted sm:text-xs">
            <UIcon name="i-kubai-badge-verified" class="size-3.5 shrink-0 text-primary sm:size-4" aria-hidden="true" />
            <span class="min-w-0 break-words">{{ t('payoutWithdrawals.kpi.totalWithdrawn') }}</span>
            <HelpTooltip :content="t('payoutWithdrawals.kpi.totalWithdrawnHint')" width-class="w-56" />
          </p>
          <p class="mt-2 whitespace-normal break-words text-lg font-semibold tabular-nums text-primary sm:text-2xl">
            {{ formatUsd(effectivePaidWithdrawn, 2) }}
          </p>
          <div v-if="effectiveClawbackDeducted > 0" class="mt-auto pt-1.5">
            <p
              class="inline-flex max-w-full items-start gap-1 rounded-md bg-default/75 px-2 py-1 text-[11px] leading-snug text-muted ring-1 ring-inset ring-default/80 tabular-nums whitespace-normal break-words"
              data-testid="kpi-clawback-deducted-note"
            >
              <UIcon name="i-kubai-info" class="mt-0.5 size-3 shrink-0 text-muted" aria-hidden="true" />
              <span class="min-w-0 break-words">
                {{ t('payoutWithdrawals.kpi.clawbackDeductedNote', { amount: formatUsd(effectiveClawbackDeducted, 2) }) }}
              </span>
            </p>
          </div>
        </div>
      </div>
    </div>

    <!-- Compact Alerts when embedded without duplicate 4-card KPI bar -->
    <UAlert
      v-if="!showHeaderSummary && effectiveDebtBalance > 0"
      color="error"
      variant="subtle"
      role="alert"
      icon="i-kubai-octagon-alert"
      :title="t('payoutWithdrawals.debtAlertTitle', { amount: formatUsd(effectiveDebtBalance, 2) })"
      :description="t('payoutWithdrawals.debtAlertDescription')"
      data-testid="withdrawal-debt-alert"
    />

    <UAlert
      v-if="readOnly && allowCancelWhenReadOnly"
      color="neutral"
      variant="subtle"
      icon="i-kubai-info"
      :title="t('payoutWithdrawals.readOnlyHint')"
      data-testid="withdrawal-readonly-alert"
    />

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
            t('payoutWithdrawals.applyModal.unresolvedRetryTitle', {
              amount: formatExactUsd(attempt.amount),
              method:
                attempt.payout_method === 'usdt'
                  ? t('payoutWithdrawals.applyModal.usdtOptionTitle')
                  : t('payoutWithdrawals.applyModal.alipayOptionTitle'),
            })
          }}
        </p>
        <p class="text-[11px] leading-relaxed text-muted">
          {{ t('payoutWithdrawals.applyModal.unresolvedRetryDesc') }}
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
          :label="t('payoutWithdrawals.applyModal.unresolvedRetryButton')"
          :data-testid="`panel-retry-unresolved-attempt-${attempt.idempotencyKey}`"
          @click="() => handleRetryUnresolvedAttempt(attempt)"
        />
        <UButton
          type="button"
          size="xs"
          color="neutral"
          variant="ghost"
          :disabled="submittingWithdrawal"
          :label="t('payoutWithdrawals.applyModal.unresolvedDismissButton')"
          @click="dismissUnresolvedAttempt(attempt.key)"
        />
      </div>
    </div>

    <!-- Section 2: Dual Payout Method Cards -->
    <div
      v-if="!hidePayoutConfig"
      ref="payoutSectionRef"
      :class="[
        'space-y-3 scroll-mt-4 rounded-2xl transition-shadow duration-300',
        payoutSectionHighlighted ? 'ring-2 ring-primary/50 ring-offset-2 ring-offset-transparent' : '',
      ]"
    >
      <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 px-1">
        <h3 class="text-sm font-semibold text-highlighted">
          {{ t('payoutWithdrawals.payoutSection.title') }}
        </h3>
        <span class="inline-flex items-center gap-1.5 text-xs text-muted">
          <UIcon name="i-kubai-shield-check" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
          {{ t('payoutWithdrawals.payoutSection.securityBadge') }}
        </span>
      </div>

      <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <!-- Card A: USDT Payout Card -->
        <div class="surface-card flex min-w-0 flex-col justify-between gap-4 p-4 sm:p-5" data-testid="payout-card-usdt">
          <div class="space-y-3.5">
            <div class="flex flex-col gap-2.5 sm:flex-row sm:items-start sm:justify-between sm:gap-3">
              <div class="flex min-w-0 items-center gap-3">
                <div class="icon-orb-positive flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
                  <UIcon name="i-kubai-coins" class="size-5" />
                </div>
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="text-sm font-semibold text-highlighted">
                      {{ t('payoutWithdrawals.payoutSection.usdtTitle') }}
                    </h4>
                    <UBadge
                      :color="payoutAccount?.usdt_configured ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="usdt-status-badge"
                    >
                      {{
                        payoutAccount?.usdt_configured
                          ? t('payoutWithdrawals.payoutSection.configured')
                          : t('payoutWithdrawals.payoutSection.notConfigured')
                      }}
                    </UBadge>
                  </div>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t('payoutWithdrawals.payoutSection.usdtSubtitle') }}
                  </p>
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 sm:pt-0.5">
                <UButton
                  size="xs"
                  :color="payoutAccount?.usdt_configured ? 'neutral' : 'primary'"
                  :variant="payoutAccount?.usdt_configured ? 'outline' : 'soft'"
                  :icon="payoutAccount?.usdt_configured ? 'i-kubai-pencil' : 'i-kubai-plus'"
                  :disabled="readOnly"
                  :label="
                    payoutAccount?.usdt_configured
                      ? t('payoutWithdrawals.payoutSection.editBtn')
                      : t('payoutWithdrawals.payoutSection.configureBtn')
                  "
                  data-testid="edit-usdt-btn"
                  @click="openUsdtModal"
                />
                <UButton
                  v-if="payoutAccount?.usdt_configured && !readOnly"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-kubai-trash"
                  :label="t('payoutWithdrawals.payoutSection.clearBtn')"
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
                  :icon="copiedKey === 'payout-usdt' ? 'i-kubai-check' : 'i-kubai-copy'"
                  :ui="{ leadingIcon: copiedKey === 'payout-usdt' ? 'text-success' : '' }"
                  :label="
                    copiedKey === 'payout-usdt'
                      ? t('payoutWithdrawals.payoutSection.copied')
                      : t('payoutWithdrawals.payoutSection.copyAddress')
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
                {{ t('payoutWithdrawals.payoutSection.usdtEmptyHint') }}
              </p>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-kubai-plus"
                class="shrink-0"
                :disabled="readOnly"
                :label="t('payoutWithdrawals.payoutSection.configureBtn')"
                @click="openUsdtModal"
              />
            </div>
          </div>

          <div
            v-if="payoutAccount?.last_verified_at"
            class="flex flex-wrap items-center justify-end gap-2 border-t border-default/70 pt-3 text-[11px] text-muted"
          >
            <span class="tabular-nums">
              {{ t('payoutWithdrawals.payoutSection.lastVerifiedAt', { time: formatPayoutDateTime(payoutAccount.last_verified_at) }) }}
            </span>
          </div>
        </div>

        <!-- Card B: Alipay QR Card -->
        <div class="surface-card flex min-w-0 flex-col justify-between gap-4 p-4 sm:p-5" data-testid="payout-card-alipay">
          <div class="space-y-3.5">
            <div class="flex flex-col gap-2.5 sm:flex-row sm:items-start sm:justify-between sm:gap-3">
              <div class="flex min-w-0 items-center gap-3">
                <div class="icon-orb-primary flex size-10 shrink-0 items-center justify-center" aria-hidden="true">
                  <UIcon name="i-kubai-qr-code" class="size-5" />
                </div>
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="text-sm font-semibold text-highlighted">
                      {{ t('payoutWithdrawals.payoutSection.alipayTitle') }}
                    </h4>
                    <UBadge
                      :color="payoutAccount?.alipay_configured ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="alipay-status-badge"
                    >
                      {{
                        payoutAccount?.alipay_configured
                          ? t('payoutWithdrawals.payoutSection.uploaded')
                          : t('payoutWithdrawals.payoutSection.notUploaded')
                      }}
                    </UBadge>
                  </div>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t('payoutWithdrawals.payoutSection.alipaySubtitle') }}
                  </p>
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 sm:pt-0.5">
                <UButton
                  size="xs"
                  :color="payoutAccount?.alipay_configured ? 'neutral' : 'primary'"
                  :variant="payoutAccount?.alipay_configured ? 'outline' : 'soft'"
                  icon="i-kubai-upload"
                  :disabled="readOnly"
                  :label="
                    payoutAccount?.alipay_configured
                      ? t('payoutWithdrawals.payoutSection.replaceBtn')
                      : t('payoutWithdrawals.payoutSection.uploadBtn')
                  "
                  data-testid="upload-alipay-qr-btn"
                  @click="openAlipayModal"
                />
                <UButton
                  v-if="payoutAccount?.alipay_configured && !readOnly"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-kubai-trash"
                  :label="t('payoutWithdrawals.payoutSection.deleteBtn')"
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
                  :aria-label="t('payoutWithdrawals.payoutSection.qrLoading')"
                >
                  <UIcon name="i-kubai-loader-circle" class="size-5 animate-spin motion-reduce:animate-none" />
                </div>
                <div
                  v-else-if="payoutQrLoadError || !payoutQrObjectUrl"
                  class="flex size-24 flex-col items-center justify-center gap-1 rounded-xl border border-dashed border-default bg-default p-2 text-center text-[11px] text-muted"
                >
                  <UIcon name="i-kubai-image-off" class="size-4 text-muted" />
                  <span>{{ t('payoutWithdrawals.payoutSection.qrLoadFailed') }}</span>
                  <button
                    type="button"
                    class="cursor-pointer font-medium text-primary hover:underline"
                    @click="() => loadPayoutQrBlob()"
                  >
                    {{ t('payoutWithdrawals.payoutSection.retryLoadQr') }}
                  </button>
                </div>
                <button
                  v-else
                  type="button"
                  class="group relative inline-flex cursor-zoom-in items-center justify-center rounded-xl bg-white p-2 shadow-xs ring-1 ring-black/10 transition hover:ring-primary/60 focus-visible:outline-2 focus-visible:outline-primary"
                  :title="t('payoutWithdrawals.payoutSection.clickToEnlarge')"
                  :aria-label="t('payoutWithdrawals.payoutSection.clickToEnlarge')"
                  data-testid="preview-payout-alipay-qr-btn"
                  @click="openPayoutQrLightbox"
                >
                  <img
                    :src="payoutQrObjectUrl"
                    :alt="t('payoutWithdrawals.payoutSection.alipayTitle')"
                    class="size-20 rounded-md object-contain"
                    data-testid="payout-alipay-qr-img"
                  />
                  <span
                    class="pointer-events-none absolute inset-0 flex items-center justify-center rounded-xl bg-black/0 opacity-0 transition group-hover:bg-black/30 group-hover:opacity-100"
                    aria-hidden="true"
                  >
                    <UIcon name="i-kubai-zoom-in" class="size-5 text-white drop-shadow" />
                  </span>
                </button>
              </div>

              <div class="min-w-0 flex-1 space-y-1.5">
                <div class="text-xs text-muted">
                  {{ t('payoutWithdrawals.payoutSection.recipientLabel') }}
                </div>
                <p class="break-words text-sm font-medium text-highlighted" data-testid="alipay-account-name-display">
                  {{ payoutAccount.alipay_account_name || t('payoutWithdrawals.payoutSection.recipientEmpty') }}
                </p>
                <div class="flex flex-wrap items-center gap-2 text-[11px] tabular-nums text-muted">
                  <span v-if="payoutAccount.alipay_qr_width && payoutAccount.alipay_qr_height">
                    {{ payoutAccount.alipay_qr_width }}×{{ payoutAccount.alipay_qr_height }}
                  </span>
                  <span v-if="payoutAccount.alipay_qr_updated_at">
                    {{ t('payoutWithdrawals.payoutSection.updatedAt', { time: formatPayoutDateTime(payoutAccount.alipay_qr_updated_at) }) }}
                  </span>
                </div>
                <button
                  v-if="payoutQrObjectUrl"
                  type="button"
                  class="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-primary hover:underline"
                  @click="openPayoutQrLightbox"
                >
                  <UIcon name="i-kubai-zoom-in" class="size-3.5" aria-hidden="true" />
                  {{ t('payoutWithdrawals.payoutSection.clickToEnlarge') }}
                </button>
              </div>
            </div>

            <div
              v-else
              class="flex flex-col items-start justify-between gap-3 rounded-xl border border-dashed border-default bg-elevated/30 p-4 sm:flex-row sm:items-center"
            >
              <p class="text-xs leading-5 text-muted">
                {{ t('payoutWithdrawals.payoutSection.alipayEmptyHint') }}
              </p>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-kubai-upload"
                class="shrink-0"
                :disabled="readOnly"
                :label="t('payoutWithdrawals.payoutSection.uploadBtn')"
                @click="openAlipayModal"
              />
            </div>
          </div>

          <div
            v-if="payoutAccount?.alipay_qr_sha256"
            class="flex flex-wrap items-center justify-end gap-2 border-t border-default/70 pt-3 text-[11px] text-muted"
          >
            <span class="font-mono text-[10px] opacity-80">
              SHA-256: {{ payoutAccount.alipay_qr_sha256.slice(0, 12) }}…
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- Section 3: Withdrawal History Table & Filters -->
    <div class="surface-card overflow-hidden">
      <div class="space-y-3 border-b border-default p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-sm font-semibold text-highlighted">
            {{ t('payoutWithdrawals.history.title') }}
          </h3>
          <div class="flex items-center gap-2">
            <UButton
              v-if="!showHeaderSummary && !readOnly"
              size="xs"
              color="primary"
              icon="i-kubai-banknote"
              :disabled="effectiveDebtBalance > 0"
              :label="t('payoutWithdrawals.applyButton')"
              data-testid="open-withdrawal-apply-btn"
              @click="() => openApplyModal()"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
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
        </div>

        <!-- Status Filter Pills -->
        <div
          ref="statusFilterStripRef"
          v-bind="statusFilterFadeAttrs"
          :style="statusFilterFadeMaskStyle"
          class="-mx-1 flex flex-nowrap gap-1.5 overflow-x-auto overflow-y-hidden px-1 pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden md:mx-0 md:flex-wrap md:overflow-visible md:px-0"
        >
          <UButton
            v-for="pill in statusFilterPills"
            :key="pill.value || 'all'"
            size="xs"
            class="shrink-0 whitespace-nowrap"
            :color="query.status === pill.value ? 'primary' : 'neutral'"
            :variant="query.status === pill.value ? 'solid' : 'outline'"
            :aria-pressed="query.status === pill.value"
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
            :placeholder="t('payoutWithdrawals.history.searchPlaceholder')"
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
                  :title="t('payoutWithdrawals.history.copyRequestNo')"
                  :aria-label="t('payoutWithdrawals.history.copyRequestNo')"
                  :data-testid="`copy-request-no-${row.id}`"
                  @click.stop="copyWithFeedback(`req-${row.id}`, row.request_no)"
                >
                  <UIcon
                    :name="copiedKey === `req-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :class="['size-3.5', copiedKey === `req-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
              <p class="text-[11px] tabular-nums text-muted">
                {{ formatPayoutDateTime(row.created_at) }}
              </p>
            </div>
          </template>

          <template #cell-amount="{ row }">
            <div class="inline-flex flex-col items-end">
              <span class="font-semibold tabular-nums text-highlighted">
                {{ formatExactUsd(row.amount) }}
              </span>
              <span
                v-if="row.payout_method === 'usdt' && formatRowUsdtAmount(row.amount)"
                class="whitespace-nowrap text-[11px] font-medium tabular-nums text-emerald-600 dark:text-emerald-400"
                :data-testid="`history-usdt-amount-${row.id}`"
              >
                ≈ {{ formatRowUsdtAmount(row.amount) }} USDT
              </span>
            </div>
          </template>

          <template #cell-payout="{ row }">
            <PayoutMethodCell
              scope="user"
              :row="row"
              :copied-key="copiedKey"
              @copy-address="(addr, key) => copyWithFeedback(key, addr)"
              @view-qr="() => openWithdrawalQrLightbox(row)"
            />
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="withdrawalStatusColor(row.status)" variant="subtle" size="xs">
              {{ t(`payoutWithdrawals.history.status.${row.status}`) }}
            </UBadge>
          </template>

          <template #cell-receipt="{ row }">
            <div class="space-y-1 text-xs">
              <div v-if="row.payout_reference" class="flex items-center gap-1 max-md:justify-end">
                <span class="shrink-0 font-medium text-success">
                  {{ t('payoutWithdrawals.history.payoutRefLabel') }}:
                </span>
                <span class="font-mono text-default" :title="row.payout_reference">
                  {{ shortenAddress(row.payout_reference, 10, 8) }}
                </span>
                <button
                  type="button"
                  class="inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('payoutWithdrawals.history.copyPayoutRef')"
                  :aria-label="t('payoutWithdrawals.history.copyPayoutRef')"
                  :data-testid="`copy-payout-ref-${row.id}`"
                  @click.stop="copyWithFeedback(`ref-${row.id}`, row.payout_reference)"
                >
                  <UIcon
                    :name="copiedKey === `ref-${row.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :class="['size-3.5', copiedKey === `ref-${row.id}` ? 'text-success' : '']"
                  />
                </button>
              </div>
              <p v-if="row.paid_at" class="text-[11px] tabular-nums text-muted">
                {{ t('payoutWithdrawals.history.paidAt', { time: formatPayoutDateTime(row.paid_at) }) }}
              </p>
              <p
                v-if="row.reject_reason"
                class="rounded-lg border border-error/25 bg-error/5 px-2 py-1 text-error wrap-anywhere"
                :data-testid="`withdrawal-reject-reason-${row.id}`"
              >
                {{ t('payoutWithdrawals.history.rejectReasonPrefix') }}{{ row.reject_reason }}
              </p>
              <p v-if="row.owner_note" class="text-muted wrap-anywhere">
                {{ t('payoutWithdrawals.history.ownerNotePrefix') }}{{ row.owner_note }}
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
                v-if="row.status === 'pending' && (!readOnly || allowCancelWhenReadOnly)"
                size="xs"
                color="error"
                variant="ghost"
                icon="i-kubai-circle-x"
                :label="t('payoutWithdrawals.history.cancelButton')"
                :data-testid="`cancel-withdrawal-${row.id}`"
                @click="pendingCancelItem = row"
              />
              <span v-else class="text-xs text-muted">—</span>
            </div>
          </template>

          <template #empty>
            <EmptyState
              icon="i-kubai-banknote"
              :title="
                hasActiveFilters
                  ? t('payoutWithdrawals.history.emptyFiltered')
                  : t('payoutWithdrawals.history.empty')
              "
              :action-text="!hasActiveFilters && !readOnly && effectiveDebtBalance <= 0 ? t('payoutWithdrawals.applyButton') : undefined"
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
          ? t('payoutWithdrawals.usdtModal.editTitle')
          : t('payoutWithdrawals.usdtModal.title')
      "
      @close="closeUsdtModal"
    >
      <form :id="`${formIdPrefix}-usdt-payout-form`" class="space-y-3" data-testid="usdt-edit-modal" @submit.prevent="handleSaveUsdt">
        <!-- Network Selector Pills -->
        <div class="space-y-2">
          <div class="flex items-center gap-1.5">
            <label class="text-xs font-medium text-highlighted">
              {{ t('payoutWithdrawals.usdtModal.networkLabel') }}
              <span class="text-error">*</span>
            </label>
            <span class="inline-flex" data-testid="usdt-network-hint">
              <HelpTooltip :content="t(`payoutWithdrawals.networks.hints.${usdtForm.network}`)" width-class="w-64" />
            </span>
          </div>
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
              <span>{{ t(`payoutWithdrawals.networks.${net.value}`) }}</span>
              <UBadge v-if="net.recommended" color="success" variant="subtle" size="xs">
                {{ t('payoutWithdrawals.networks.recommended') }}
              </UBadge>
            </button>
          </div>
        </div>

        <UFormField
          :label="t('payoutWithdrawals.usdtModal.addressLabel')"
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
            :placeholder="t('payoutWithdrawals.usdtModal.addressPlaceholder')"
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

        <UFormField :label="t('payoutWithdrawals.usdtModal.labelField')">
          <UInput
            v-model="usdtForm.label"
            class="w-full"
            maxlength="80"
            :placeholder="t('payoutWithdrawals.usdtModal.labelPlaceholder')"
            data-testid="usdt-label-input"
          />
        </UFormField>

        <!-- Inline Security Verification Card -->
        <PayoutVerifyCard
          v-model:code="verifyCode"
          :method="verifyMethod"
          :available-methods="availableVerifyMethods"
          :totp-available="totpAvailable"
          :passkey-available="passkeyAvailable"
          :email-available="emailAvailable"
          :masked-email="effectiveMaskedEmail"
          :error="verifyError"
          :sending-code="sendingVerifyCode"
          :cooldown="verifyCooldown"
          :verifying-passkey="verifyingPasskey"
          :passkey-verified="passkeyVerified"
          card-test-id="payout-verify-card"
          :show-method-test-ids="true"
          passkey-box-test-id="payout-verify-passkey-box"
          passkey-btn-test-id="verify-passkey-btn"
          code-input-test-id="payout-verify-code-input"
          send-code-btn-test-id="send-payout-verify-code-btn"
          :show-error-test-id="true"
          @switch-method="switchVerifyMethod"
          @verify-passkey="handleVerifyPasskey"
          @send-code="() => handleSendVerifyCode('payout_account')"
          @clear-error="verifyError = ''"
        />
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeUsdtModal" />
          <UButton
            type="submit"
            :form="`${formIdPrefix}-usdt-payout-form`"
            color="primary"
            :loading="savingUsdt"
            :disabled="savingUsdt || Boolean(usdtAddressValidationError) || !isVerifyCodeReady"
            :label="t('payoutWithdrawals.usdtModal.saveButton')"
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
          ? t('payoutWithdrawals.alipayModal.replaceTitle')
          : t('payoutWithdrawals.alipayModal.title')
      "
      @close="closeAlipayModal"
    >
      <form :id="`${formIdPrefix}-alipay-qr-form`" class="space-y-3" data-testid="alipay-upload-modal" @submit.prevent="handleUploadAlipayQr">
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
              'flex cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed px-4 py-5 text-center transition-colors',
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
              <UIcon name="i-kubai-image-up" class="size-5" />
            </div>
            <p class="text-sm font-medium text-highlighted">
              {{ t('payoutWithdrawals.alipayModal.dropzoneTitle') }}
            </p>
            <p class="text-xs text-muted">
              {{ t('payoutWithdrawals.alipayModal.dropzoneHint') }}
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
                  icon="i-kubai-rotate-cw"
                  :label="t('payoutWithdrawals.alipayModal.repickButton')"
                  @click="triggerAlipayFilePick"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-kubai-x"
                  :label="t('payoutWithdrawals.alipayModal.removeFileButton')"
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

        <UFormField :label="t('payoutWithdrawals.alipayModal.recipientLabel')">
          <UInput
            v-model="alipayAccountName"
            class="w-full"
            maxlength="80"
            :placeholder="t('payoutWithdrawals.alipayModal.recipientPlaceholder')"
            data-testid="alipay-account-name-input"
          />
        </UFormField>

        <!-- Inline Security Verification Card -->
        <PayoutVerifyCard
          v-model:code="verifyCode"
          :method="verifyMethod"
          :available-methods="availableVerifyMethods"
          :totp-available="totpAvailable"
          :passkey-available="passkeyAvailable"
          :email-available="emailAvailable"
          :masked-email="effectiveMaskedEmail"
          :error="verifyError"
          :sending-code="sendingVerifyCode"
          :cooldown="verifyCooldown"
          :verifying-passkey="verifyingPasskey"
          :passkey-verified="passkeyVerified"
          card-test-id="alipay-verify-card"
          passkey-btn-test-id="alipay-verify-passkey-btn"
          code-input-test-id="alipay-verify-code-input"
          send-code-btn-test-id="alipay-send-verify-code-btn"
          @switch-method="switchVerifyMethod"
          @verify-passkey="handleVerifyPasskey"
          @send-code="() => handleSendVerifyCode('payout_account')"
          @clear-error="verifyError = ''"
        />
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeAlipayModal" />
          <UButton
            type="submit"
            :form="`${formIdPrefix}-alipay-qr-form`"
            color="primary"
            :loading="uploadingAlipay"
            :disabled="uploadingAlipay || !alipaySelectedFile || !isVerifyCodeReady"
            :label="t('payoutWithdrawals.alipayModal.uploadButton')"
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
          ? t('payoutWithdrawals.clearModal.usdtTitle')
          : t('payoutWithdrawals.clearModal.alipayTitle')
      "
      @close="closeClearModal"
    >
      <form :id="`${formIdPrefix}-clear-payout-form`" class="space-y-3" data-testid="payout-clear-modal" @submit.prevent="handleConfirmClearPayout">
        <UAlert
          color="warning"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :title="t('payoutWithdrawals.clearModal.warning')"
        />

        <!-- Inline Security Verification Card -->
        <PayoutVerifyCard
          v-model:code="verifyCode"
          :method="verifyMethod"
          :available-methods="availableVerifyMethods"
          :totp-available="totpAvailable"
          :passkey-available="passkeyAvailable"
          :email-available="emailAvailable"
          :masked-email="effectiveMaskedEmail"
          :error="verifyError"
          :sending-code="sendingVerifyCode"
          :cooldown="verifyCooldown"
          :verifying-passkey="verifyingPasskey"
          :passkey-verified="passkeyVerified"
          passkey-btn-test-id="clear-verify-passkey-btn"
          code-input-test-id="clear-verify-code-input"
          @switch-method="switchVerifyMethod"
          @verify-passkey="handleVerifyPasskey"
          @send-code="() => handleSendVerifyCode('payout_account')"
          @clear-error="verifyError = ''"
        />
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeClearModal" />
          <UButton
            type="submit"
            :form="`${formIdPrefix}-clear-payout-form`"
            color="error"
            :loading="clearingPayout"
            :disabled="clearingPayout || !isVerifyCodeReady"
            :label="
              clearTarget === 'usdt'
                ? t('payoutWithdrawals.clearModal.confirmUsdt')
                : t('payoutWithdrawals.clearModal.confirmAlipay')
            "
            data-testid="payout-clear-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 4: Apply Withdrawal -->
    <BaseDialog
      :show="applyModalOpen"
      width="normal"
      :title="t('payoutWithdrawals.applyModal.title')"
      @close="closeApplyModal"
    >
      <template
        v-if="!needsWithdrawEmailVerify && adapter.requireEmailCodeOnWithdrawWithout2FA && (totpAvailable || passkeyAvailable)"
        #title-extra
      >
        <span class="inline-flex" data-testid="apply-withdraw-2fa-hint">
          <HelpTooltip :content="t('payoutWithdrawals.applyModal.verify.twoFactorNotice')" width-class="w-64" />
        </span>
      </template>

      <form
        :id="`${formIdPrefix}-withdrawal-apply-form`"
        class="space-y-3"
        data-testid="withdrawal-apply-modal"
        @submit.prevent="handleSubmitWithdrawal"
      >
        <UAlert
          v-if="effectiveDebtBalance > 0"
          color="error"
          variant="subtle"
          role="alert"
          icon="i-kubai-octagon-alert"
          :title="t('payoutWithdrawals.applyModal.errors.debtBlocked')"
        />

        <!-- Unresolved Ambiguous-Outcome Recovery Strip (survives tab unmount & balance drops) -->
        <div
          v-for="attempt in visibleUnresolvedAttempts"
          :key="attempt.key"
          class="flex flex-col gap-2 rounded-xl border border-warning/35 bg-warning/10 p-3 text-xs sm:flex-row sm:items-center sm:justify-between"
          data-testid="apply-unresolved-attempt-banner"
        >
          <div class="min-w-0 space-y-0.5">
            <p class="font-semibold text-highlighted">
              {{
                t('payoutWithdrawals.applyModal.unresolvedRetryTitle', {
                  amount: formatExactUsd(attempt.amount),
                  method:
                    attempt.payout_method === 'usdt'
                      ? t('payoutWithdrawals.applyModal.usdtOptionTitle')
                      : t('payoutWithdrawals.applyModal.alipayOptionTitle'),
                })
              }}
            </p>
            <p class="text-[11px] leading-relaxed text-muted">
              {{ t('payoutWithdrawals.applyModal.unresolvedRetryDesc') }}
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
              :label="t('payoutWithdrawals.applyModal.unresolvedRetryButton')"
              :data-testid="`retry-unresolved-attempt-${attempt.idempotencyKey}`"
              @click="() => handleRetryUnresolvedAttempt(attempt)"
            />
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              :disabled="submittingWithdrawal"
              :label="t('payoutWithdrawals.applyModal.unresolvedDismissButton')"
              @click="dismissUnresolvedAttempt(attempt.key)"
            />
          </div>
        </div>

        <!-- Method Selector Cards -->
        <div class="space-y-2">
          <label class="block text-xs font-medium text-highlighted">
            {{ t('payoutWithdrawals.applyModal.methodLabel') }}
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
                  <UIcon name="i-kubai-coins" class="size-4 text-success" aria-hidden="true" />
                  {{ t('payoutWithdrawals.applyModal.usdtOptionTitle') }}
                </span>
                <UBadge
                  :color="payoutAccount?.usdt_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{
                    payoutAccount?.usdt_configured
                      ? networkLabel(payoutAccount.usdt_network)
                      : t('payoutWithdrawals.payoutSection.notConfigured')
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
                  :label="t('payoutWithdrawals.applyModal.goConfig')"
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
                  <UIcon name="i-kubai-qr-code" class="size-4 text-primary" aria-hidden="true" />
                  {{ t('payoutWithdrawals.applyModal.alipayOptionTitle') }}
                </span>
                <UBadge
                  :color="payoutAccount?.alipay_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{
                    payoutAccount?.alipay_configured
                      ? t('payoutWithdrawals.payoutSection.uploaded')
                      : t('payoutWithdrawals.payoutSection.notUploaded')
                  }}
                </UBadge>
              </div>
              <div class="flex items-center justify-between gap-2">
                <span v-if="payoutAccount?.alipay_configured" class="truncate text-[11px] text-muted">
                  {{ payoutAccount.alipay_account_name || t('payoutWithdrawals.payoutSection.alipayTitle') }}
                </span>
                <UButton
                  v-else
                  type="button"
                  size="xs"
                  color="primary"
                  variant="link"
                  class="px-0"
                  :label="t('payoutWithdrawals.applyModal.goConfig')"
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
            icon="i-kubai-info"
            :title="t('payoutWithdrawals.applyModal.noMethodWarning')"
          />
        </div>

        <!-- Locked Payout Snapshot Preview Box -->
        <div
          v-if="applyForm.payout_method === 'usdt' && payoutAccount?.usdt_configured"
          class="space-y-2 rounded-xl border border-primary/25 bg-primary/[0.04] p-3 dark:bg-primary/[0.08]"
          data-testid="apply-snapshot-preview"
        >
          <div class="flex items-center gap-1.5 text-xs font-semibold text-primary">
            <UIcon name="i-kubai-lock" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ t('payoutWithdrawals.applyModal.snapshotTitle') }}</span>
            <HelpTooltip :content="t('payoutWithdrawals.applyModal.snapshotNotice')" width-class="w-64" />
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
        </div>

        <div
          v-else-if="applyForm.payout_method === 'alipay' && payoutAccount?.alipay_configured"
          class="space-y-2 rounded-xl border border-primary/25 bg-primary/[0.04] p-3 dark:bg-primary/[0.08]"
          data-testid="apply-snapshot-preview"
        >
          <div class="flex items-center gap-1.5 text-xs font-semibold text-primary">
            <UIcon name="i-kubai-lock" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ t('payoutWithdrawals.applyModal.snapshotTitle') }}</span>
            <HelpTooltip :content="t('payoutWithdrawals.applyModal.snapshotNotice')" width-class="w-64" />
          </div>
          <div class="flex items-center gap-3">
            <div v-if="payoutQrObjectUrl" class="shrink-0 rounded-lg bg-white p-1.5 ring-1 ring-black/10">
              <img
                :src="payoutQrObjectUrl"
                :alt="t('payoutWithdrawals.payoutSection.alipayTitle')"
                class="size-14 rounded object-contain"
              />
            </div>
            <div v-else class="icon-orb-primary flex size-12 shrink-0 items-center justify-center" aria-hidden="true">
              <UIcon name="i-kubai-qr-code" class="size-5" />
            </div>
            <div class="min-w-0">
              <p class="text-xs font-medium text-highlighted">
                {{ payoutAccount.alipay_account_name || t('payoutWithdrawals.payoutSection.alipayTitle') }}
              </p>
            </div>
          </div>
        </div>

        <!-- Amount Field & Quick Pills -->
        <UFormField :label="t('payoutWithdrawals.applyModal.amountLabel')" required>
          <div class="space-y-2">
            <UInput
              :model-value="applyForm.amountText"
              type="number"
              inputmode="numeric"
              min="1"
              step="1"
              class="w-full"
              :color="applyAmountError ? 'error' : 'neutral'"
              :highlight="Boolean(applyAmountError)"
              :ui="{ base: 'tabular-nums' }"
              :placeholder="t('payoutWithdrawals.applyModal.amountPlaceholder')"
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
                  {{ t('payoutWithdrawals.applyModal.availableHint', { amount: formatUsd(effectiveSummary.available_commission, 2) }) }}
                </span>
                <span
                  v-if="hasFractionalAvailable"
                  class="font-medium text-highlighted"
                  data-testid="apply-integer-available-hint"
                >
                  {{ t('payoutWithdrawals.applyModal.maxIntegerHint', { amount: formatCompactUsd(maxWithdrawableInteger) }) }}
                </span>
                <span v-if="effectiveMinWithdrawalAmount !== null" data-testid="apply-min-withdrawal-hint">
                  {{ t('payoutWithdrawals.kpi.minHint', { amount: formatUsd(effectiveMinWithdrawalAmount, 2) }) }}
                </span>
                <span class="text-[11px] text-dimmed" data-testid="apply-integer-only-hint">
                  {{ t('payoutWithdrawals.applyModal.integerOnlyHint') }}
                </span>
              </div>
              <div class="flex items-center gap-1.5">
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="soft"
                  :disabled="quickAmount25 < 1"
                  label="25%"
                  data-testid="apply-quick-25"
                  @click="fillQuickAmount(0.25)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="soft"
                  :disabled="quickAmount50 < 1"
                  label="50%"
                  data-testid="apply-quick-50"
                  @click="fillQuickAmount(0.5)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="primary"
                  variant="soft"
                  :disabled="quickAmountAll < 1"
                  :label="t('payoutWithdrawals.applyModal.quickAll')"
                  data-testid="apply-quick-all"
                  @click="fillQuickAmount(1)"
                />
              </div>
            </div>

            <p v-if="applyAmountError" class="text-xs text-error" data-testid="apply-amount-error">
              {{ applyAmountError }}
            </p>

            <!-- Live USDT Payout Preview Card -->
            <div
              v-if="applyUsdtEstimateAmount && effectiveUsdtRate !== null"
              class="space-y-1 rounded-xl border border-emerald-500/25 bg-emerald-500/[0.06] px-3.5 py-2.5 dark:border-emerald-400/25 dark:bg-emerald-400/[0.08]"
              data-testid="apply-usdt-estimate-card"
            >
              <div class="flex flex-wrap items-center gap-1.5 text-xs font-semibold tabular-nums text-emerald-700 dark:text-emerald-300">
                <UIcon name="i-kubai-coins" class="size-4 shrink-0" aria-hidden="true" />
                <span data-testid="apply-usdt-estimate-value">
                  {{ t('payoutWithdrawals.applyModal.usdtEstimateTitle', { usdt: applyUsdtEstimateAmount }) }}
                </span>
              </div>
              <p class="text-[11px] leading-relaxed tabular-nums text-muted wrap-anywhere" data-testid="apply-usdt-estimate-formula">
                {{ t('payoutWithdrawals.applyModal.usdtEstimateFormula', { rate: formatUsdtRate(effectiveUsdtRate) }) }}
              </p>
            </div>
          </div>
        </UFormField>

        <!-- Note -->
        <UFormField :label="t('payoutWithdrawals.applyModal.noteLabel')">
          <UTextarea
            v-model="applyForm.owner_note"
            :rows="2"
            class="w-full"
            maxlength="300"
            :placeholder="t('payoutWithdrawals.applyModal.notePlaceholder')"
            data-testid="apply-owner-note-input"
            @update:model-value="onApplyNoteInput"
          />
          <div class="mt-1 text-right text-[11px] tabular-nums text-muted">
            {{ applyForm.owner_note.length }} / 300
          </div>
        </UFormField>

        <!-- Withdrawal Security Verification: non-2FA email code (purpose='payout_withdraw') OR 2FA Step-Up hint -->
        <PayoutVerifyCard
          v-if="needsWithdrawEmailVerify"
          v-model:code="withdrawVerify.verifyCode.value"
          method="email_code"
          :available-methods="withdrawVerify.emailAvailable.value ? ['email_code'] : []"
          :totp-available="false"
          :passkey-available="false"
          :email-available="withdrawVerify.emailAvailable.value"
          :masked-email="withdrawVerify.effectiveMaskedEmail.value"
          :error="withdrawVerify.verifyError.value"
          :sending-code="withdrawVerify.sendingVerifyCode.value"
          :cooldown="withdrawVerify.verifyCooldown.value"
          :verifying-passkey="false"
          :passkey-verified="false"
          :email-only="true"
          :title="t('payoutWithdrawals.applyModal.verify.title')"
          :description="t('payoutWithdrawals.applyModal.verify.description')"
          card-test-id="apply-withdraw-verify-card"
          code-input-test-id="apply-withdraw-verify-code-input"
          send-code-btn-test-id="apply-withdraw-send-code-btn"
          :show-error-test-id="true"
          @send-code="() => withdrawVerify.handleSendVerifyCode('payout_withdraw')"
          @clear-error="withdrawVerify.verifyError.value = ''"
        />
      </form>

      <template #footer>
        <div class="flex flex-wrap justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeApplyModal" />
          <UButton
            type="submit"
            :form="`${formIdPrefix}-withdrawal-apply-form`"
            color="primary"
            :loading="submittingWithdrawal"
            :disabled="!canSubmitWithdrawal"
            :label="t('payoutWithdrawals.applyModal.submitButton')"
            data-testid="withdrawal-apply-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Modal 5: Cancel Pending Withdrawal Confirmation -->
    <ConfirmDialog
      :show="Boolean(pendingCancelItem)"
      :title="t('payoutWithdrawals.history.cancelConfirmTitle')"
      :message="
        pendingCancelItem
          ? t('payoutWithdrawals.history.cancelConfirmMessage', {
              requestNo: pendingCancelItem.request_no,
              amount: formatUsd(pendingCancelItem.amount, 2),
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
          <UIcon name="i-kubai-loader-circle" class="size-7 animate-spin motion-reduce:animate-none" />
        </div>
        <div
          v-else-if="lightboxError || !lightboxUrl"
          class="flex h-52 w-full flex-col items-center justify-center gap-2 rounded-2xl border border-dashed border-default bg-elevated/35 p-4 text-sm text-muted"
        >
          <UIcon name="i-kubai-image-off" class="size-7 text-muted" />
          <p>{{ lightboxError || t('payoutWithdrawals.payoutSection.qrLoadFailed') }}</p>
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

        <div v-if="lightboxRecipient || lightboxSha256" class="w-full space-y-1 text-xs text-muted">
          <p v-if="lightboxRecipient" class="font-medium text-highlighted">
            {{ lightboxRecipient }}
          </p>
          <p v-if="lightboxSha256" class="font-mono text-[11px] opacity-85">
            {{ t('payoutWithdrawals.lightbox.shaPrefix') }}: {{ lightboxSha256.slice(0, 16) }}…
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

export const UNRESOLVED_WITHDRAWAL_STORAGE_KEY = 'payout_unresolved_withdrawals_v1'

// Module-scoped + sessionStorage-backed so unresolved ambiguous-outcome withdrawal
// retries survive tab unmounts, remounts, and full page reloads while keeping
// distinct withdrawal intents and storage scopes isolated.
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
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import PayoutMethodCell from '@/components/payout/PayoutMethodCell.vue'
import PayoutVerifyCard from '@/components/payout/PayoutVerifyCard.vue'
import type { Column } from '@/components/common/types'
import { createObjectURLSafe, revokeObjectURLSafe } from '@/components/tickets/ticketImages'
import { useClipboard } from '@/composables/useClipboard'
import { usePayoutVerification } from '@/composables/usePayoutVerification'
import { useScrollFadeMask } from '@/composables/useScrollFadeMask'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import {
  extractPayoutErrorCode,
  extractPayoutErrorMessage,
  formatCompactUsd,
  formatExactUsd,
  formatPayoutDateTime,
  formatUsd,
  formatUsdtPayoutAmount,
  formatUsdtRate,
  normalizePayoutErrorCode,
  resolveEffectiveUsdtRate,
} from '@/utils/payoutFormat'
import { getCryptoCreditRate, type PublicCryptoCreditRate } from '@/api/crypto'
import {
  ALLOWED_QR_MIMES,
  formatPayoutFileSize as formatFileSize,
  isSupportedImageBlob,
  shortenPayoutAddress as shortenAddress,
  withdrawalNetworkLabel,
  withdrawalStatusColor,
} from '@/utils/withdrawalFormat'
import { newClientID } from '@/api/tickets'
import type {
  PayoutAccount,
  PayoutMethod,
  PayoutWithdrawalAdapter,
  UsdtNetwork,
  WithdrawalItem,
  WithdrawalSourceType,
  WithdrawalStatus,
  WithdrawalSummary,
} from '@/types/payout'

const props = withDefaults(
  defineProps<{
    adapter: PayoutWithdrawalAdapter
    storageScope: WithdrawalSourceType
    showHeaderSummary?: boolean
    readOnly?: boolean
    allowCancelWhenReadOnly?: boolean
    hidePayoutConfig?: boolean
    debtBalance?: number
    initialSummary?: Partial<WithdrawalSummary> | null
    panelTestId?: string
    formIdPrefix?: string
  }>(),
  {
    showHeaderSummary: true,
    readOnly: false,
    allowCancelWhenReadOnly: false,
    hidePayoutConfig: false,
    debtBalance: 0,
    initialSummary: null,
    panelTestId: 'payout-withdrawals-panel',
    formIdPrefix: 'payout',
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
const ALLOWED_QR_EXT_RE = /\.(png|jpe?g|webp|gif)$/i
const TRC20_RE = /^T[1-9A-HJ-NP-Za-km-z]{33}$/
const EVM_RE = /^0x[0-9a-fA-F]{40}$/
const EVM_ZERO_RE = /^0x0{40}$/i
const SOLANA_RE = /^[1-9A-HJ-NP-Za-km-z]{32,44}$/

const USDT_NETWORKS: ReadonlyArray<{ value: UsdtNetwork; recommended?: boolean }> = [
  { value: 'trc20', recommended: true },
  { value: 'erc20' },
  { value: 'bep20' },
  { value: 'polygon' },
  { value: 'solana' },
]

function formatAdapterError(error: unknown, fallback: string): string {
  const translate = (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key))
  if (props.adapter.formatError) {
    return props.adapter.formatError(error, fallback, translate)
  }
  return extractPayoutErrorMessage(error, fallback, translate)
}

function isPayoutAccountChangedCode(code: string): boolean {
  const normalized = code.trim().toUpperCase()
  return normalized === 'PAYOUT_ACCOUNT_CHANGED' || normalized.endsWith('_PAYOUT_ACCOUNT_CHANGED')
}

// ==================== Core State ====================
let isUnmounted = false
const loaded = ref(false)
let initialLoadPromise: Promise<void> | null = null

const payoutAccount = ref<PayoutAccount | null>(null)
const payoutLoading = ref(false)
const payoutQrObjectUrl = ref('')
const payoutQrLoading = ref(false)
const payoutQrLoadError = ref(false)
let payoutQrController: AbortController | null = null
let payoutQrFetchSeq = 0
let payoutQrLoadedKey = ''
let listRequestSeq = 0

const withdrawals = ref<WithdrawalItem[]>([])
const total = ref(0)
const listLoading = ref(false)
const summary = ref<WithdrawalSummary | null>(null)
const creditRate = ref<PublicCryptoCreditRate | null>(null)
const creditRateLoading = ref(false)
let creditRateFetchSeq = 0
let creditRateController: AbortController | null = null

const query = reactive<{
  page: number
  page_size: number
  status: WithdrawalStatus | ''
  payout_method: PayoutMethod | ''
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

const effectiveSummary = computed<WithdrawalSummary>(() => {
  if (summary.value) return summary.value
  return {
    available_commission: Number(props.initialSummary?.available_commission ?? 0),
    frozen_commission: Number(props.initialSummary?.frozen_commission ?? 0),
    pending_withdrawal: Number(props.initialSummary?.pending_withdrawal ?? 0),
    total_withdrawn: Number(props.initialSummary?.total_withdrawn ?? 0),
    ...(props.initialSummary?.paid_withdrawn != null
      ? { paid_withdrawn: Number(props.initialSummary.paid_withdrawn) }
      : {}),
    ...(props.initialSummary?.clawback_deducted != null
      ? { clawback_deducted: Number(props.initialSummary.clawback_deducted) }
      : {}),
    debt_balance: Number(props.initialSummary?.debt_balance ?? props.debtBalance ?? 0),
    min_withdrawal_amount: Number(props.initialSummary?.min_withdrawal_amount ?? 0),
    pending_count: Number(props.initialSummary?.pending_count ?? 0),
  }
})

const effectivePaidWithdrawn = computed(() => {
  const paid = effectiveSummary.value.paid_withdrawn
  if (paid != null && Number.isFinite(Number(paid))) {
    return Math.max(0, Number(paid))
  }
  return Math.max(0, Number(effectiveSummary.value.total_withdrawn ?? 0))
})

const effectiveClawbackDeducted = computed(() => {
  const clawback = effectiveSummary.value.clawback_deducted
  if (clawback != null && Number.isFinite(Number(clawback))) {
    return Math.max(0, Number(clawback))
  }
  return 0
})

const effectiveMinWithdrawalAmount = computed<number | null>(() => {
  if (!summary.value) return null
  const value = Number(summary.value.min_withdrawal_amount)
  if (!Number.isFinite(value) || value <= 0) return null
  return Math.max(1, Math.ceil(value - 1e-9))
})

const effectiveUsdtRate = computed<number | null>(() => {
  if (creditRate.value?.enabled === false) return null
  return resolveEffectiveUsdtRate(creditRate.value)
})

function formatRowUsdtAmount(usdAmount: number | null | undefined): string | null {
  return formatUsdtPayoutAmount(usdAmount, effectiveUsdtRate.value)
}

async function loadCreditRate() {
  creditRateController?.abort()
  const seq = ++creditRateFetchSeq
  const controller = new AbortController()
  creditRateController = controller
  creditRateLoading.value = true
  try {
    const res = await getCryptoCreditRate(controller.signal)
    if (isUnmounted || seq !== creditRateFetchSeq || controller.signal.aborted) return
    creditRate.value = res ?? null
  } catch {
    // Clear stale rate when crypto rate service becomes disabled or unreachable.
    if (!isUnmounted && seq === creditRateFetchSeq && !controller.signal.aborted) {
      creditRate.value = null
    }
  } finally {
    if (!isUnmounted && seq === creditRateFetchSeq) {
      creditRateLoading.value = false
    }
  }
}

const effectiveDebtBalance = computed(() =>
  Math.max(Number(effectiveSummary.value.debt_balance ?? 0), Number(props.debtBalance ?? 0)),
)

const hasAnyConfiguredPayoutMethod = computed(
  () => Boolean(payoutAccount.value?.usdt_configured || payoutAccount.value?.alipay_configured),
)

const hasActiveFilters = computed(
  () => Boolean(query.status || query.payout_method || query.search.trim()),
)

// ==================== Table & Filter Options ====================
const statusFilterPills = computed<Array<{ value: WithdrawalStatus | ''; label: string }>>(() => [
  { value: '', label: t('payoutWithdrawals.history.statusFilter.all') },
  { value: 'pending', label: t('payoutWithdrawals.history.statusFilter.pending') },
  { value: 'approved', label: t('payoutWithdrawals.history.statusFilter.approved') },
  { value: 'paid', label: t('payoutWithdrawals.history.statusFilter.paid') },
  { value: 'rejected', label: t('payoutWithdrawals.history.statusFilter.rejected') },
  { value: 'cancelled', label: t('payoutWithdrawals.history.statusFilter.cancelled') },
])

const methodFilterOptions = computed(() => [
  { value: '', label: t('payoutWithdrawals.history.methodAll') },
  { value: 'usdt', label: t('payoutWithdrawals.history.methodUsdt') },
  { value: 'alipay', label: t('payoutWithdrawals.history.methodAlipay') },
])

const withdrawalColumns = computed<Column[]>(() => [
  { key: 'request', label: t('payoutWithdrawals.history.columns.request') },
  { key: 'amount', label: t('payoutWithdrawals.history.columns.amount'), class: 'text-right' },
  { key: 'payout', label: t('payoutWithdrawals.history.columns.payout') },
  { key: 'status', label: t('payoutWithdrawals.history.columns.status') },
  { key: 'receipt', label: t('payoutWithdrawals.history.columns.receipt') },
  { key: 'actions', label: t('payoutWithdrawals.history.columns.actions'), class: 'text-right' },
])

// ==================== Formatters & Helpers ====================
function networkLabel(net: string | null | undefined): string {
  return withdrawalNetworkLabel(t, 'payoutWithdrawals.networks', net, '—')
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
function getPayoutQrIdentity(acc: PayoutAccount | null | undefined): string {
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

async function loadPayoutQrBlob(expectedIdentity?: string) {
  payoutQrController?.abort()
  if (!payoutAccount.value?.alipay_configured) {
    clearPayoutQrObjectUrl()
    payoutQrLoading.value = false
    payoutQrLoadError.value = false
    return
  }
  const identity = expectedIdentity ?? getPayoutQrIdentity(payoutAccount.value)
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
      ? await props.adapter.fetchPayoutAlipayQRBlob(controller.signal, expectedSha256)
      : await props.adapter.fetchPayoutAlipayQRBlob(controller.signal)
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
      if (isPayoutAccountChangedCode(extractPayoutErrorCode(error)) || extractHttpStatus(error) === 409) {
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
  if (props.hidePayoutConfig) return
  payoutLoading.value = true
  try {
    const prevIdentity = getPayoutQrIdentity(payoutAccount.value)
    const wasConfigured = Boolean(payoutAccount.value?.alipay_configured)
    const data = await props.adapter.getPayoutAccount()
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
      appStore.showError(formatAdapterError(error, t('payoutWithdrawals.loadFailed')))
    }
  } finally {
    if (!isUnmounted) payoutLoading.value = false
  }
}

async function loadWithdrawals() {
  const seq = ++listRequestSeq
  listLoading.value = true
  try {
    const res = await props.adapter.listWithdrawals({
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
      appStore.showError(formatAdapterError(error, t('payoutWithdrawals.loadFailed')))
    }
  } finally {
    if (!isUnmounted && seq === listRequestSeq) listLoading.value = false
  }
}

async function refresh(): Promise<void> {
  loaded.value = true
  void loadCreditRate()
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
const statusFilterStripRef = ref<HTMLElement | null>(null)
const {
  fadeAttrs: statusFilterFadeAttrs,
  fadeMaskStyle: statusFilterFadeMaskStyle,
  scrollActiveIntoView: scrollStatusFilterIntoView,
} = useScrollFadeMask(statusFilterStripRef)

watch(
  () => query.status,
  () => {
    void scrollStatusFilterIntoView('[aria-pressed="true"]')
  },
  { immediate: true, flush: 'post' },
)

function selectStatusFilter(next: WithdrawalStatus | '') {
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
const {
  verifyMethod,
  verifyCode,
  verifyError,
  sendingVerifyCode,
  verifyCooldown,
  verifyingPasskey,
  passkeyVerified,
  totpAvailable,
  passkeyAvailable,
  emailAvailable,
  availableVerifyMethods,
  effectiveMaskedEmail,
  normalizedVerifyCode,
  isVerifyCodeReady,
  resetVerifyForm,
  switchVerifyMethod,
  handleVerifyPasskey,
  handlePayoutMutationError,
  handleSendVerifyCode,
  validateVerifyCodeBeforeSubmit,
} = usePayoutVerification({
  payoutAccount,
  t: (key, params) => (params ? t(key, params) : t(key)),
  onSuccess: (msg) => appStore.showSuccess(msg),
  onError: (msg) => appStore.showError(msg),
  extractErrorCode: extractPayoutErrorCode,
  sendVerifyCode: (purpose) => props.adapter.sendVerifyCode(purpose),
  formatError: formatAdapterError,
  i18nPrefix: 'payoutWithdrawals.verify',
  defaultPurpose: 'payout_account',
})

const withdrawVerify = usePayoutVerification({
  payoutAccount,
  t: (key, params) => (params ? t(key, params) : t(key)),
  onSuccess: (msg) => appStore.showSuccess(msg),
  onError: (msg) => appStore.showError(msg),
  extractErrorCode: extractPayoutErrorCode,
  sendVerifyCode: (purpose) => props.adapter.sendVerifyCode(purpose ?? 'payout_withdraw'),
  formatError: formatAdapterError,
  i18nPrefix: 'payoutWithdrawals.verify',
  defaultPurpose: 'payout_withdraw',
})

const needsWithdrawEmailVerify = computed(() =>
  Boolean(
    props.adapter.requireEmailCodeOnWithdrawWithout2FA &&
      payoutAccount.value?.verification &&
      !totpAvailable.value &&
      !passkeyAvailable.value,
  ),
)

// ==================== Modal 1: Edit USDT ====================
const usdtModalOpen = ref(false)
const savingUsdt = ref(false)
const usdtAddressTouched = ref(false)
const usdtForm = reactive<{
  network: UsdtNetwork
  address: string
  label: string
}>({
  network: 'trc20',
  address: '',
  label: '',
})

function validateUsdtAddress(network: UsdtNetwork, raw: string): string {
  const addr = raw.trim()
  if (!addr) return t('payoutWithdrawals.usdtModal.errors.required')
  if (network === 'trc20') {
    return TRC20_RE.test(addr) ? '' : t('payoutWithdrawals.usdtModal.errors.trc20')
  }
  if (network === 'solana') {
    return SOLANA_RE.test(addr) && !/^1+$/.test(addr)
      ? ''
      : t('payoutWithdrawals.usdtModal.errors.solana')
  }
  return EVM_RE.test(addr) && !EVM_ZERO_RE.test(addr)
    ? ''
    : t('payoutWithdrawals.usdtModal.errors.evm')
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

function selectUsdtNetwork(next: UsdtNetwork) {
  usdtForm.network = next
  if (usdtForm.address.trim()) usdtAddressTouched.value = true
}

async function handleSaveUsdt() {
  usdtAddressTouched.value = true
  if (usdtAddressValidationError.value || !validateVerifyCodeBeforeSubmit()) return
  savingUsdt.value = true
  try {
    const updated = await props.adapter.updatePayoutAccount({
      usdt_network: usdtForm.network,
      usdt_address: usdtForm.address.trim(),
      usdt_label: usdtForm.label.trim(),
      verify_method: verifyMethod.value,
      ...(verifyMethod.value !== 'passkey' ? { verify_code: normalizedVerifyCode.value } : {}),
    })
    if (isUnmounted) return
    payoutAccount.value = updated
    usdtModalOpen.value = false
    appStore.showSuccess(t('payoutWithdrawals.usdtModal.saveSuccess'))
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
    const msg = t('payoutWithdrawals.alipayModal.errors.svgForbidden')
    alipayFileError.value = msg
    appStore.showError(msg)
    return
  }

  const validType = mime ? ALLOWED_QR_MIMES.has(mime) : ALLOWED_QR_EXT_RE.test(name)
  if (!validType) {
    const msg = t('payoutWithdrawals.alipayModal.errors.invalidType')
    alipayFileError.value = msg
    appStore.showError(msg)
    return
  }

  if (file.size <= 0 || file.size > MAX_ALIPAY_QR_BYTES) {
    const msg = t('payoutWithdrawals.alipayModal.errors.tooLarge')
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
    alipayFileError.value = t('payoutWithdrawals.alipayModal.errors.fileRequired')
    return
  }
  if (!validateVerifyCodeBeforeSubmit()) return
  uploadingAlipay.value = true
  try {
    const updated = await props.adapter.uploadAlipayQR({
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
    appStore.showSuccess(t('payoutWithdrawals.alipayModal.uploadSuccess'))
    void loadPayoutQrBlob(nextIdentity)
  } catch (error) {
    handlePayoutMutationError(error)
  } finally {
    if (!isUnmounted) uploadingAlipay.value = false
  }
}

// ==================== Modal 3: Clear Payout Method ====================
const clearTarget = ref<PayoutMethod | null>(null)
const clearingPayout = ref(false)

function openClearModal(target: PayoutMethod) {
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
    const updated = await props.adapter.updatePayoutAccount({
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
        ? t('payoutWithdrawals.clearModal.usdtCleared')
        : t('payoutWithdrawals.clearModal.alipayCleared'),
    )
  } catch (error) {
    handlePayoutMutationError(error)
  } finally {
    if (!isUnmounted) clearingPayout.value = false
  }
}

// ==================== Modal 4: Apply Withdrawal ====================
const INTEGER_AMOUNT_RE = /^[1-9]\d*$/
const applyModalOpen = ref(false)
const submittingWithdrawal = ref(false)
const applyIdempotencyKey = ref('')
let applyIdempotencyIntentKey = ''
const unresolvedAttemptsVersion = ref(0)
const applyAmountTouched = ref(false)

function getWithdrawalScopeKey(): string {
  const userId = Number(authStore?.user?.id ?? 0)
  const host = typeof window !== 'undefined' ? window.location.host : ''
  return `${props.storageScope}:${userId}:${host}`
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
  payout_method: PayoutMethod | ''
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

const hasValidIntegerAmount = computed(() => {
  const raw = String(applyForm.amountText ?? '').trim()
  if (!raw) return false
  return INTEGER_AMOUNT_RE.test(raw)
})

const maxWithdrawableInteger = computed(() =>
  Math.floor(Math.max(0, effectiveSummary.value.available_commission) + 1e-9),
)

const hasFractionalAvailable = computed(() => {
  const avail = Math.max(0, effectiveSummary.value.available_commission)
  return avail > 0 && Math.abs(avail - Math.floor(avail + 1e-9)) > 1e-6
})

function computeQuickIntegerAmount(ratio: number): number {
  const available = Math.max(0, effectiveSummary.value.available_commission)
  return Math.floor(available * ratio + 1e-9)
}

const quickAmount25 = computed(() => computeQuickIntegerAmount(0.25))
const quickAmount50 = computed(() => computeQuickIntegerAmount(0.5))
const quickAmountAll = computed(() => computeQuickIntegerAmount(1))

const applyUsdtEstimateAmount = computed<string | null>(() => {
  if (applyForm.payout_method !== 'usdt') return null
  if (!hasValidIntegerAmount.value) return null
  return formatUsdtPayoutAmount(parsedApplyAmount.value, effectiveUsdtRate.value)
})

const applyAmountError = computed(() => {
  if (!applyAmountTouched.value && !String(applyForm.amountText ?? '').trim()) return ''
  const amount = parsedApplyAmount.value
  if (!Number.isFinite(amount) || amount <= 0) {
    return t('payoutWithdrawals.applyModal.errors.invalidAmount')
  }
  if (!hasValidIntegerAmount.value) {
    return t('payoutWithdrawals.applyModal.errors.invalidPrecision')
  }
  if (!summary.value) return ''
  const minAmount = effectiveMinWithdrawalAmount.value
  if (minAmount !== null && amount + 1e-8 < minAmount) {
    return t('payoutWithdrawals.applyModal.errors.belowMin', {
      min: formatUsd(minAmount, 2),
    })
  }
  const available = effectiveSummary.value.available_commission
  if (amount > available + 1e-8) {
    return t('payoutWithdrawals.applyModal.errors.exceedsAvailable', {
      available: formatUsd(available, 2),
    })
  }
  return ''
})

const canSubmitWithdrawal = computed(() => {
  if (props.readOnly || submittingWithdrawal.value) return false
  if (effectiveDebtBalance.value > 0) return false
  if (!applyForm.payout_method) return false
  if (applyForm.payout_method === 'usdt' && !payoutAccount.value?.usdt_configured) return false
  if (applyForm.payout_method === 'alipay' && !payoutAccount.value?.alipay_configured) return false
  const amount = parsedApplyAmount.value
  if (!Number.isFinite(amount) || amount <= 0 || !hasValidIntegerAmount.value) return false
  if (summary.value === null || effectiveMinWithdrawalAmount.value === null) return false
  if (amount + 1e-8 < effectiveMinWithdrawalAmount.value) return false
  if (amount > effectiveSummary.value.available_commission + 1e-8) return false
  if (needsWithdrawEmailVerify.value && !withdrawVerify.isVerifyCodeReady.value) return false
  return true
})

function currentExpectedPayoutVersion(method: PayoutMethod | ''): string {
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
  withdrawVerify.resetVerifyForm(true)
  applyModalOpen.value = true
  if (effectiveUsdtRate.value === null && !creditRateLoading.value) {
    void loadCreditRate()
  }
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

function selectApplyMethod(method: PayoutMethod) {
  if (method === 'usdt' && !payoutAccount.value?.usdt_configured) return
  if (method === 'alipay' && !payoutAccount.value?.alipay_configured) return
  if (applyForm.payout_method === method) return
  applyForm.payout_method = method
  syncApplyIdempotencyKey()
}

function jumpFromApplyToConfig(method: PayoutMethod) {
  applyModalOpen.value = false
  if (method === 'usdt') openUsdtModal()
  else openAlipayModal()
}

function fillQuickAmount(ratio: number) {
  const raw = computeQuickIntegerAmount(ratio)
  applyForm.amountText = raw >= 1 ? String(raw) : ''
  applyAmountTouched.value = true
  syncApplyIdempotencyKey()
}

function extractHttpStatus(error: unknown): number {
  const err = error as { status?: number; response?: { status?: number } } | null
  return Number(err?.response?.status ?? err?.status ?? 0)
}

async function executeWithdrawalSubmission(payload: {
  intentKey: string
  scopeKey: string
  payout_method: PayoutMethod
  amount: number
  amountText: string
  owner_note: string
  expected_payout_version: string
  idempotencyKey: string
  email_code?: string
  isUnresolvedRetry?: boolean
}) {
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
    const res = await props.adapter.createWithdrawal({
      amount: payload.amount,
      payout_method: payload.payout_method,
      ...(payload.owner_note ? { owner_note: payload.owner_note } : {}),
      ...(payload.expected_payout_version ? { expected_payout_version: payload.expected_payout_version } : {}),
      ...(payload.email_code
        ? { email_code: payload.email_code, verify_method: 'email_code' }
        : {}),
      idempotency_key: payload.idempotencyKey,
    })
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
        ? t('payoutWithdrawals.applyModal.usdtOptionTitle')
        : t('payoutWithdrawals.applyModal.alipayOptionTitle')
    appStore.showSuccess(
      payload.isUnresolvedRetry
        ? t('payoutWithdrawals.applyModal.unresolvedResolvedNotice', {
            requestNo: res.withdrawal.request_no,
            method: resolvedMethod,
          })
        : t('payoutWithdrawals.applyModal.submitSuccess', {
            requestNo: res.withdrawal.request_no,
          }),
    )
    emit('overview-changed')
    await loadWithdrawals()
  } catch (error) {
    const code = extractPayoutErrorCode(error)
    const normalizedCode = normalizePayoutErrorCode(code)
    const status = extractHttpStatus(error)
    const stepUpCancelled = isStepUpCancelled(error)
    const isDeterministic403 =
      status === 403 &&
      (normalizedCode === 'AFFILIATE_WITHDRAWAL_DISABLED' ||
        normalizedCode === 'PAYOUT_EMAIL_FORBIDDEN_WITH_2FA' ||
        normalizedCode === 'PAYOUT_PASSKEY_STEP_UP_REQUIRED')
    const isDefinitiveClientReject =
      (stepUpCancelled && !payload.isUnresolvedRetry) ||
      isDeterministic403 ||
      (status >= 400 &&
        status < 500 &&
        status !== 401 &&
        status !== 403 &&
        status !== 408 &&
        status !== 423 &&
        status !== 425 &&
        status !== 429)
    const existing = unresolvedWithdrawalStore.get(payload.intentKey)
    if (existing && existing.idempotencyKey === payload.idempotencyKey) {
      if (isPayoutAccountChangedCode(code) || isDefinitiveClientReject) {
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
      if (isPayoutAccountChangedCode(code)) {
        applyIdempotencyKey.value = newClientID()
        applyIdempotencyIntentKey = ''
        appStore.showError(t('payoutWithdrawals.applyModal.errors.payoutChanged'))
        void loadPayoutAccount()
      } else if (normalizedCode.includes('WALLET_UNIFIED')) {
        applyModalOpen.value = false
        appStore.showError(formatAdapterError(error, t('common.unknownError')))
        emit('overview-changed')
      } else {
        appStore.showError(formatAdapterError(error, t('common.unknownError')))
      }
    }
  } finally {
    if (!isUnmounted) submittingWithdrawal.value = false
  }
}

async function handleRetryUnresolvedAttempt(attempt: UnresolvedWithdrawalAttempt) {
  if (submittingWithdrawal.value) return
  if (needsWithdrawEmailVerify.value && !withdrawVerify.isVerifyCodeReady.value) {
    if (!applyModalOpen.value) openApplyModal()
    appStore.showError(t('payoutWithdrawals.applyModal.verify.emailRequired'))
    return
  }
  const optionalCode =
    needsWithdrawEmailVerify.value && withdrawVerify.isVerifyCodeReady.value
      ? withdrawVerify.normalizedVerifyCode.value
      : undefined
  await executeWithdrawalSubmission({
    intentKey: attempt.key,
    scopeKey: attempt.scopeKey,
    payout_method: attempt.payout_method,
    amount: attempt.amount,
    amountText: attempt.amountText,
    owner_note: attempt.owner_note,
    expected_payout_version: attempt.expected_payout_version,
    idempotencyKey: attempt.idempotencyKey,
    ...(optionalCode ? { email_code: optionalCode } : {}),
    isUnresolvedRetry: true,
  })
}

async function handleSubmitWithdrawal() {
  applyAmountTouched.value = true
  if (effectiveDebtBalance.value > 0) {
    appStore.showError(t('payoutWithdrawals.applyModal.errors.debtBlocked'))
    return
  }
  if (!applyForm.payout_method) {
    appStore.showError(t('payoutWithdrawals.applyModal.errors.methodRequired'))
    return
  }
  if (needsWithdrawEmailVerify.value && !withdrawVerify.validateVerifyCodeBeforeSubmit()) {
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
    ...(needsWithdrawEmailVerify.value ? { email_code: withdrawVerify.normalizedVerifyCode.value } : {}),
  })
}

// ==================== Modal 5: Cancel Pending Withdrawal ====================
const pendingCancelItem = ref<WithdrawalItem | null>(null)
const cancellingWithdrawal = ref(false)

async function handleConfirmCancelWithdrawal() {
  const target = pendingCancelItem.value
  pendingCancelItem.value = null
  if (!target || cancellingWithdrawal.value) return
  cancellingWithdrawal.value = true
  try {
    await props.adapter.cancelWithdrawal(target.id)
    if (isUnmounted) return
    appStore.showSuccess(t('payoutWithdrawals.history.cancelSuccess'))
    emit('overview-changed')
    await loadWithdrawals()
  } catch (error) {
    if (!isUnmounted && !isStepUpCancelled(error)) {
      appStore.showError(formatAdapterError(error, t('common.unknownError')))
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
  lightboxTitle.value = t('payoutWithdrawals.lightbox.payoutQrTitle')
  lightboxRecipient.value = payoutAccount.value?.alipay_account_name || ''
  lightboxSha256.value = payoutAccount.value?.alipay_qr_sha256 || ''
  lightboxUrl.value = payoutQrObjectUrl.value
  lightboxOwnsUrl.value = false
  lightboxLoading.value = false
  lightboxError.value = ''
  lightboxOpen.value = true
}

async function openWithdrawalQrLightbox(item: WithdrawalItem) {
  lightboxController?.abort()
  releaseLightboxUrl()
  const seq = ++lightboxSeq
  const controller = new AbortController()
  lightboxController = controller
  lightboxTitle.value = t('payoutWithdrawals.lightbox.snapshotQrTitle', {
    requestNo: item.request_no,
  })
  lightboxRecipient.value = item.snapshot_alipay_account_name || ''
  lightboxSha256.value = item.snapshot_alipay_qr_sha256 || ''
  lightboxLoading.value = true
  lightboxError.value = ''
  lightboxOpen.value = true
  try {
    const blob = await props.adapter.fetchWithdrawalAlipayQRBlob(item.id, controller.signal)
    if (isUnmounted || seq !== lightboxSeq || controller.signal.aborted) return
    if (!isSupportedImageBlob(blob)) {
      lightboxError.value = t('payoutWithdrawals.payoutSection.qrLoadFailed')
      return
    }
    const nextUrl = createObjectURLSafe(blob)
    if (!nextUrl) {
      lightboxError.value = t('payoutWithdrawals.payoutSection.qrLoadFailed')
      return
    }
    lightboxUrl.value = nextUrl
    lightboxOwnsUrl.value = true
  } catch (error) {
    if (!isUnmounted && seq === lightboxSeq && !controller.signal.aborted) {
      lightboxError.value = formatAdapterError(error, t('payoutWithdrawals.payoutSection.qrLoadFailed'))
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
  creditRateController?.abort()
  lightboxController?.abort()
  clearPayoutQrObjectUrl()
  revokeAlipayLocalPreview()
  releaseLightboxUrl()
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

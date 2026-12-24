<template>
  <section
    v-if="status || loadError || (loading && autoLoad)"
    class="crypto-forwarder min-w-0 max-w-full"
    aria-labelledby="crypto-forwarder-title"
    data-testid="crypto-forwarder-panel"
  >
    <UPageCard variant="subtle" :ui="{ container: 'gap-y-4' }" class="rounded-xl">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <h2 id="crypto-forwarder-title" class="text-base font-semibold text-highlighted">
              {{ t('admin.crypto.forwarder.title') }}
            </h2>
            <UBadge
              v-if="status"
              :color="status.mode === 'create2_forwarder' ? 'primary' : 'neutral'"
              variant="subtle"
              :icon="status.mode === 'create2_forwarder' ? 'i-kubai-zap' : 'i-kubai-key-round'"
              data-testid="forwarder-mode-badge"
            >
              {{ t(status.mode === 'create2_forwarder' ? 'admin.crypto.forwarder.modeCreate2' : 'admin.crypto.forwarder.modeHdEoa') }}
            </UBadge>
            <UBadge
              v-if="isEnvPinned"
              color="primary"
              variant="subtle"
              icon="i-kubai-lock"
              data-testid="forwarder-env-pinned-badge"
            >
              {{ t('admin.crypto.forwarder.envPinnedBadge') }}
            </UBadge>
            <UBadge
              v-if="retiredHubsCount > 0"
              color="neutral"
              variant="subtle"
              icon="i-kubai-archive"
              data-testid="forwarder-retired-hubs-badge"
            >
              {{ t('admin.crypto.forwarder.retiredHubsBadge', { count: retiredHubsCount }) }}
            </UBadge>
          </div>
          <p class="mt-1 text-sm leading-relaxed text-muted">
            {{ t('admin.crypto.forwarder.description') }}
          </p>
        </div>

        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-kubai-rotate-cw"
          class="shrink-0"
          :loading="loading"
          :disabled="loading"
          data-testid="forwarder-refresh"
          @click="refresh"
        >
          {{ t('admin.crypto.forwarder.refreshAction') }}
        </UButton>
      </div>

      <p v-if="!status && loading" role="status" class="text-sm text-muted">
        {{ t('common.loading') }}
      </p>

      <UAlert
        v-if="loadError"
        role="alert"
        color="error"
        variant="subtle"
        icon="i-kubai-circle-alert"
        :title="loadError"
        data-testid="forwarder-load-error"
      />

      <template v-if="status">
        <UAlert
          v-if="hasAnyTimelockPending"
          role="alert"
          :color="isTimelockCritical ? 'error' : 'warning'"
          variant="subtle"
          icon="i-kubai-triangle-alert"
          :title="timelockAlertBannerTitle"
          data-testid="forwarder-timelock-alert"
        >
          <template #description>
            <div class="mt-1 space-y-2 text-xs leading-relaxed">
              <p data-testid="forwarder-timelock-alert-desc">
                {{ t('admin.crypto.forwarder.timelockAlertDesc') }}
              </p>
              <ul class="space-y-1.5" data-testid="forwarder-timelock-alert-list">
                <li
                  v-for="entry in timelockAlertEntries"
                  :key="entry.key"
                  class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 rounded-lg border border-default/70 bg-default/85 px-2.5 py-1.5"
                  :data-testid="`forwarder-timelock-entry-${entry.chain}-${entry.kind}`"
                >
                  <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                    <UBadge color="neutral" variant="subtle" size="xs">
                      {{ sharedChainLabel(entry.chain) }}
                    </UBadge>
                    <span class="font-medium text-highlighted">
                      {{ timelockEntryTitle(entry) }}
                    </span>
                    <template v-if="entry.kind === 'treasury' || entry.kind === 'upgrade' || entry.kind === 'ownership'">
                      <code
                        class="select-all font-mono text-[11px] text-default"
                        :title="entry.target"
                      >{{ shortEvmAddress(entry.target) }}</code>
                      <UButton
                        color="neutral"
                        variant="ghost"
                        size="xs"
                        class="shrink-0"
                        :icon="copiedKey === `alert-${entry.key}` ? 'i-kubai-check' : 'i-kubai-copy'"
                        :aria-label="t('admin.crypto.forwarder.copyAddress')"
                        :data-testid="`forwarder-copy-pending-${entry.chain}-${entry.kind}`"
                        @click="copy(`alert-${entry.key}`, entry.target)"
                      />
                    </template>
                    <template v-else-if="entry.kind === 'governance_delay'">
                      <UBadge
                        v-if="entry.criticalZeroDelay"
                        color="error"
                        variant="subtle"
                        size="xs"
                        :data-testid="`forwarder-timelock-delay-target-${entry.chain}`"
                      >
                        {{ t('admin.crypto.forwarder.governanceDelayZero') }}
                      </UBadge>
                      <code
                        v-else
                        class="font-mono text-[11px] font-medium text-highlighted"
                        :data-testid="`forwarder-timelock-delay-target-${entry.chain}`"
                      >{{ formatGovernanceDelay(entry.targetDelaySeconds) }}</code>
                    </template>
                    <span
                      v-else-if="entry.kind === 'warning'"
                      class="break-words font-mono text-[11px] text-default"
                      :data-testid="`forwarder-timelock-warning-text-${entry.chain}`"
                    >{{ entry.warningText }}</span>
                  </div>
                  <div
                    v-if="entry.kind !== 'warning'"
                    class="flex min-w-0 flex-wrap items-center gap-1.5 tabular-nums"
                  >
                    <span v-if="entry.timestamp" class="text-[11px] text-muted">
                      {{ t('admin.crypto.forwarder.timelockEffectiveAt', { utc: entry.timestamp.utc }) }}
                      <template v-if="!entry.timestamp.sameWallClock">
                        · {{ t('admin.crypto.forwarder.timelockEffectiveLocal', { local: entry.timestamp.local }) }}
                      </template>
                    </span>
                    <UBadge
                      v-if="entry.countdown"
                      :color="entry.countdown.ready || (entry.kind === 'governance_delay' && entry.criticalZeroDelay) ? 'error' : 'warning'"
                      variant="subtle"
                      size="xs"
                    >
                      {{ entry.countdown.ready
                        ? t('admin.crypto.forwarder.timelockCountdownReady')
                        : t('admin.crypto.forwarder.timelockCountdownRemaining', { remaining: entry.countdown.text }) }}
                    </UBadge>
                  </div>
                </li>
              </ul>
            </div>
          </template>
        </UAlert>

        <UAlert
          v-if="isEnvPinned"
          color="info"
          variant="subtle"
          icon="i-kubai-shield-check"
          :title="t('admin.crypto.forwarder.envPinnedBannerTitle')"
          :description="t('admin.crypto.forwarder.envPinnedBannerDesc')"
          data-testid="forwarder-env-pinned-banner"
        />

        <div
          v-if="retiredHubsCount > 0"
          class="flex min-w-0 items-start gap-2.5 rounded-xl border border-default bg-elevated/50 px-3.5 py-2.5 text-xs"
          data-testid="forwarder-retired-hubs-summary"
        >
          <UIcon name="i-kubai-archive" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
          <p class="min-w-0 flex-1 leading-relaxed text-muted">
            {{ t('admin.crypto.forwarder.retiredHubsSummary', { count: retiredHubsCount }) }}
          </p>
        </div>

        <div class="grid min-w-0 gap-3 md:grid-cols-2">
          <!-- Immutable Treasury (cold/multisig wallet) -->
          <div
            class="min-w-0 rounded-xl border border-default bg-default/90 p-3.5 shadow-xs"
            data-testid="forwarder-treasury-card"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                <UIcon name="i-kubai-vault" class="size-4 shrink-0 text-primary" aria-hidden="true" />
                {{ t(hasV2Hub ? 'admin.crypto.forwarder.treasuryLabelV2' : 'admin.crypto.forwarder.treasuryLabel') }}
              </span>
              <UBadge
                :color="treasuryBadge.color"
                variant="subtle"
                size="xs"
                :icon="treasuryBadge.icon"
                data-testid="forwarder-treasury-badge"
              >
                {{ t(treasuryBadge.labelKey) }}
              </UBadge>
            </div>

            <div class="mt-2 flex min-w-0 items-start justify-between gap-2">
              <code
                v-if="status.treasury"
                class="min-w-0 flex-1 select-all break-all font-mono text-xs leading-relaxed text-highlighted"
                data-testid="forwarder-treasury-address"
              >{{ status.treasury }}</code>
              <span v-else class="text-xs text-muted" data-testid="forwarder-treasury-address">
                {{ t('admin.crypto.forwarder.treasuryNotConfigured') }}
              </span>

              <UButton
                v-if="status.treasury"
                color="neutral"
                variant="outline"
                size="xs"
                class="shrink-0"
                :icon="copiedKey === 'treasury' ? 'i-kubai-check' : 'i-kubai-copy'"
                data-testid="forwarder-copy-treasury"
                @click="copy('treasury', status.treasury)"
              >
                {{ t(copiedKey === 'treasury' ? 'admin.crypto.forwarder.copied' : 'admin.crypto.forwarder.copyAddress') }}
              </UButton>
            </div>

            <div v-if="status.init_code_hash" class="mt-2.5 border-t border-default/70 pt-2">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="text-[11px] font-medium text-muted">
                  {{ t('admin.crypto.forwarder.initCodeHashLabel') }}
                </span>
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  :icon="copiedKey === 'init_code_hash' ? 'i-kubai-check' : 'i-kubai-copy'"
                  data-testid="forwarder-copy-init-code-hash"
                  @click="copy('init_code_hash', status.init_code_hash)"
                >
                  {{ t(copiedKey === 'init_code_hash' ? 'admin.crypto.forwarder.copied' : 'admin.crypto.forwarder.copyAddress') }}
                </UButton>
              </div>
              <code
                class="mt-1 block select-all break-all font-mono text-[11px] leading-relaxed text-default"
                data-testid="forwarder-init-code-hash"
              >{{ status.init_code_hash }}</code>
            </div>
          </div>

          <!-- Dedicated Operator (gas-only hot relayer, public address only) -->
          <div
            class="min-w-0 rounded-xl border border-default bg-default/90 p-3.5 shadow-xs"
            data-testid="forwarder-operator-card"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted">
                <UIcon name="i-kubai-fuel" class="size-4 shrink-0 text-primary" aria-hidden="true" />
                {{ t('admin.crypto.forwarder.operatorLabel') }}
              </span>
              <UBadge
                :color="operatorBadge.color"
                variant="subtle"
                size="xs"
                :icon="operatorBadge.icon"
                data-testid="forwarder-operator-badge"
              >
                {{ t(operatorBadge.labelKey) }}
              </UBadge>
            </div>

            <div class="mt-2 flex min-w-0 items-start justify-between gap-2">
              <code
                v-if="status.operator_address"
                class="min-w-0 flex-1 select-all break-all font-mono text-xs leading-relaxed text-highlighted"
                data-testid="forwarder-operator-address"
              >{{ status.operator_address }}</code>
              <div
                v-else-if="isNonWorkerWithoutOperator"
                class="flex min-w-0 flex-1 items-start gap-2 rounded-xl border border-default bg-elevated/50 px-3 py-2 text-xs leading-relaxed text-default"
                data-testid="forwarder-operator-non-worker-note"
              >
                <UIcon name="i-kubai-info" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
                <span class="min-w-0 flex-1">{{ t('admin.crypto.forwarder.operatorNonWorkerNote') }}</span>
              </div>
              <span v-else class="text-xs text-muted" data-testid="forwarder-operator-address">
                {{ t('admin.crypto.forwarder.operatorNotConfiguredValue') }}
              </span>

              <UButton
                v-if="status.operator_address"
                color="neutral"
                variant="outline"
                size="xs"
                class="shrink-0"
                :icon="copiedKey === 'operator' ? 'i-kubai-check' : 'i-kubai-copy'"
                data-testid="forwarder-copy-operator"
                @click="copy('operator', status.operator_address)"
              >
                {{ t(copiedKey === 'operator' ? 'admin.crypto.forwarder.copied' : 'admin.crypto.forwarder.copyAddress') }}
              </UButton>
            </div>

            <p class="mt-2.5 text-xs leading-relaxed text-muted" data-testid="forwarder-operator-hint">
              {{ t('admin.crypto.forwarder.operatorHint') }}
            </p>
          </div>
        </div>

        <!-- Per-Chain Hub Status List (7 EVM chains only) -->
        <div class="min-w-0 space-y-2.5" data-testid="forwarder-chains-list">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <div class="min-w-0">
              <h3 class="text-sm font-semibold text-highlighted">
                {{ t('admin.crypto.forwarder.chainsTitle') }}
              </h3>
              <p class="text-xs text-muted">
                {{ t('admin.crypto.forwarder.chainsSubtitle') }}
              </p>
            </div>
            <span
              class="text-xs tabular-nums text-muted"
              data-testid="forwarder-address-counts"
            >
              {{ t('admin.crypto.forwarder.addressCounts', { legacy: status.legacy_hd_eoa_count, forwarder: status.forwarder_count }) }}
            </span>
          </div>

          <div class="grid min-w-0 gap-2">
            <div
              v-for="item in chainRows"
              :key="item.chain"
              class="min-w-0 rounded-xl border border-default bg-default/80 px-3.5 py-2.5 transition-colors"
              :data-testid="`forwarder-chain-${item.chain}`"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex min-w-0 flex-wrap items-center gap-2">
                  <span class="text-sm font-medium text-highlighted">{{ sharedChainLabel(item.chain) }}</span>
                  <UBadge
                    :color="chainStatusMeta(item.status).color"
                    variant="subtle"
                    size="xs"
                    :icon="chainStatusMeta(item.status).icon"
                    :data-testid="`forwarder-chain-status-${item.chain}`"
                  >
                    {{ t(chainStatusMeta(item.status).labelKey) }}
                  </UBadge>
                  <UBadge
                    v-if="item.status !== 'unconfigured'"
                    :color="chainOperatorMeta(item).color"
                    variant="subtle"
                    size="xs"
                    :icon="chainOperatorMeta(item).icon"
                    :data-testid="`forwarder-chain-operator-${item.chain}`"
                  >
                    {{ t(chainOperatorMeta(item).labelKey) }}
                  </UBadge>
                  <UBadge
                    v-if="chainVersionMeta(item)"
                    :color="chainVersionMeta(item)!.color"
                    variant="subtle"
                    size="xs"
                    :icon="chainVersionMeta(item)!.icon"
                    :data-testid="`forwarder-chain-version-${item.chain}`"
                  >
                    {{ chainVersionMeta(item)!.label }}
                  </UBadge>
                  <UBadge
                    v-if="hasPendingTimelock(item)"
                    :color="isChainTimelockCritical(item) ? 'error' : 'warning'"
                    variant="subtle"
                    size="xs"
                    icon="i-kubai-clock-alert"
                    :data-testid="`forwarder-chain-timelock-badge-${item.chain}`"
                  >
                    {{ chainTimelockBadgeLabel(item) }}
                  </UBadge>
                </div>

                <UButton
                  v-if="item.hub_address"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  class="shrink-0"
                  :icon="copiedKey === `hub-${item.chain}` ? 'i-kubai-check' : 'i-kubai-copy'"
                  :data-testid="`forwarder-copy-hub-${item.chain}`"
                  @click="copy(`hub-${item.chain}`, item.hub_address)"
                >
                  {{ t(copiedKey === `hub-${item.chain}` ? 'admin.crypto.forwarder.copied' : 'admin.crypto.forwarder.copyAddress') }}
                </UButton>
              </div>

              <code
                v-if="item.hub_address"
                class="mt-1.5 block select-all break-all font-mono text-xs leading-relaxed text-default"
                :data-testid="`forwarder-chain-hub-${item.chain}`"
              >{{ item.hub_address }}</code>
              <p v-else class="mt-1 text-xs text-muted">
                {{ t('admin.crypto.forwarder.hubNotConfigured') }}
              </p>

              <!-- Mode 3 v2 UUPS implementation & governance delay metadata -->
              <div
                v-if="(effectiveHubVersion(item) ?? 0) >= 2"
                class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-default/70 bg-elevated/45 px-2.5 py-1.5 text-xs"
                :data-testid="`forwarder-chain-v2-meta-${item.chain}`"
              >
                <div v-if="item.implementation" class="flex min-w-0 items-center gap-1.5">
                  <UIcon name="i-kubai-code" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
                  <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.implementationLabel') }}</span>
                  <code
                    class="select-all font-mono text-xs text-highlighted"
                    :title="item.implementation"
                    :data-testid="`forwarder-chain-impl-${item.chain}`"
                  >{{ shortEvmAddress(item.implementation) }}</code>
                  <UButton
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    class="shrink-0"
                    :icon="copiedKey === `impl-${item.chain}` ? 'i-kubai-check' : 'i-kubai-copy'"
                    :aria-label="t('admin.crypto.forwarder.copyAddress')"
                    :data-testid="`forwarder-copy-impl-${item.chain}`"
                    @click="copy(`impl-${item.chain}`, item.implementation)"
                  />
                </div>

                <div
                  class="flex min-w-0 items-center gap-1.5 tabular-nums"
                  :data-testid="`forwarder-chain-delay-${item.chain}`"
                >
                  <UIcon
                    name="i-kubai-clock"
                    class="size-3.5 shrink-0"
                    :class="(item.governance_delay_seconds ?? 0) === 0 ? 'text-warning' : 'text-primary'"
                    aria-hidden="true"
                  />
                  <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.governanceDelayLabel') }}</span>
                  <span
                    class="font-medium"
                    :class="(item.governance_delay_seconds ?? 0) === 0 ? 'text-warning' : 'text-highlighted'"
                  >
                    {{ (item.governance_delay_seconds ?? 0) === 0
                      ? t('admin.crypto.forwarder.governanceDelayZero')
                      : formatGovernanceDelay(item.governance_delay_seconds ?? 0) }}
                  </span>
                </div>
              </div>

              <!-- High-visibility per-chain timelock pending callout (all 4 queues + fallback warning) -->
              <div
                v-if="hasPendingTimelock(item)"
                role="alert"
                class="mt-2 space-y-2 rounded-lg border px-3 py-2 text-xs leading-relaxed"
                :class="isChainTimelockCritical(item) ? 'border-error/40 bg-error/10' : 'border-warning/40 bg-warning/10'"
                :data-testid="`forwarder-chain-timelock-${item.chain}`"
              >
                <div
                  v-if="item.pending_treasury"
                  class="space-y-1 border-t border-default/60 pt-2 first:border-t-0 first:pt-0"
                  :data-testid="`forwarder-chain-pending-treasury-${item.chain}`"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 font-semibold text-highlighted">
                      <UIcon
                        name="i-kubai-triangle-alert"
                        class="size-3.5 shrink-0"
                        :class="isTimestampExecutable(item.treasury_effective_at) ? 'text-error' : 'text-warning'"
                        aria-hidden="true"
                      />
                      {{ t('admin.crypto.forwarder.pendingTreasuryTitle') }}
                    </span>
                    <UBadge
                      v-if="timelockCountdown(item.treasury_effective_at)"
                      :color="timelockCountdown(item.treasury_effective_at)!.ready ? 'error' : 'warning'"
                      variant="subtle"
                      size="xs"
                      class="tabular-nums"
                      :data-testid="`forwarder-chain-treasury-countdown-${item.chain}`"
                    >
                      {{ timelockCountdown(item.treasury_effective_at)!.ready
                        ? t('admin.crypto.forwarder.timelockCountdownReady')
                        : t('admin.crypto.forwarder.timelockCountdownRemaining', { remaining: timelockCountdown(item.treasury_effective_at)!.text }) }}
                    </UBadge>
                  </div>
                  <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                    <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.timelockTargetLabel') }}:</span>
                    <code
                      class="min-w-0 select-all break-all font-mono text-[11px] text-highlighted"
                      :title="item.pending_treasury"
                    >{{ item.pending_treasury }}</code>
                    <UButton
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      class="shrink-0"
                      :icon="copiedKey === `pending-treasury-${item.chain}` ? 'i-kubai-check' : 'i-kubai-copy'"
                      :aria-label="t('admin.crypto.forwarder.copyAddress')"
                      :data-testid="`forwarder-copy-chain-pending-treasury-${item.chain}`"
                      @click="copy(`pending-treasury-${item.chain}`, item.pending_treasury)"
                    />
                  </div>
                  <p
                    v-if="formatTimelockTimestamp(item.treasury_effective_at)"
                    class="tabular-nums text-[11px] text-default"
                    :data-testid="`forwarder-chain-treasury-eta-${item.chain}`"
                  >
                    {{ t('admin.crypto.forwarder.timelockEffectiveAt', { utc: formatTimelockTimestamp(item.treasury_effective_at)!.utc }) }}
                    <template v-if="!formatTimelockTimestamp(item.treasury_effective_at)!.sameWallClock">
                      · {{ t('admin.crypto.forwarder.timelockEffectiveLocal', { local: formatTimelockTimestamp(item.treasury_effective_at)!.local }) }}
                    </template>
                  </p>
                  <p class="text-[11px] text-toned">
                    {{ t('admin.crypto.forwarder.pendingTreasuryCancelHint') }}
                  </p>
                </div>

                <div
                  v-if="item.pending_implementation"
                  class="space-y-1 border-t border-default/60 pt-2 first:border-t-0 first:pt-0"
                  :data-testid="`forwarder-chain-pending-impl-${item.chain}`"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 font-semibold text-highlighted">
                      <UIcon
                        name="i-kubai-triangle-alert"
                        class="size-3.5 shrink-0"
                        :class="isTimestampExecutable(item.upgrade_effective_at) ? 'text-error' : 'text-warning'"
                        aria-hidden="true"
                      />
                      {{ t('admin.crypto.forwarder.pendingUpgradeTitle') }}
                    </span>
                    <UBadge
                      v-if="timelockCountdown(item.upgrade_effective_at)"
                      :color="timelockCountdown(item.upgrade_effective_at)!.ready ? 'error' : 'warning'"
                      variant="subtle"
                      size="xs"
                      class="tabular-nums"
                      :data-testid="`forwarder-chain-upgrade-countdown-${item.chain}`"
                    >
                      {{ timelockCountdown(item.upgrade_effective_at)!.ready
                        ? t('admin.crypto.forwarder.timelockCountdownReady')
                        : t('admin.crypto.forwarder.timelockCountdownRemaining', { remaining: timelockCountdown(item.upgrade_effective_at)!.text }) }}
                    </UBadge>
                  </div>
                  <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                    <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.timelockTargetLabel') }}:</span>
                    <code
                      class="min-w-0 select-all break-all font-mono text-[11px] text-highlighted"
                      :title="item.pending_implementation"
                    >{{ item.pending_implementation }}</code>
                    <UButton
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      class="shrink-0"
                      :icon="copiedKey === `pending-impl-${item.chain}` ? 'i-kubai-check' : 'i-kubai-copy'"
                      :aria-label="t('admin.crypto.forwarder.copyAddress')"
                      :data-testid="`forwarder-copy-chain-pending-impl-${item.chain}`"
                      @click="copy(`pending-impl-${item.chain}`, item.pending_implementation)"
                    />
                  </div>
                  <p
                    v-if="formatTimelockTimestamp(item.upgrade_effective_at)"
                    class="tabular-nums text-[11px] text-default"
                    :data-testid="`forwarder-chain-upgrade-eta-${item.chain}`"
                  >
                    {{ t('admin.crypto.forwarder.timelockEffectiveAt', { utc: formatTimelockTimestamp(item.upgrade_effective_at)!.utc }) }}
                    <template v-if="!formatTimelockTimestamp(item.upgrade_effective_at)!.sameWallClock">
                      · {{ t('admin.crypto.forwarder.timelockEffectiveLocal', { local: formatTimelockTimestamp(item.upgrade_effective_at)!.local }) }}
                    </template>
                  </p>
                  <p class="text-[11px] text-toned">
                    {{ t('admin.crypto.forwarder.pendingUpgradeCancelHint') }}
                  </p>
                </div>

                <div
                  v-if="item.governance_delay_pending"
                  class="space-y-1 border-t border-default/60 pt-2 first:border-t-0 first:pt-0"
                  :data-testid="`forwarder-chain-pending-delay-${item.chain}`"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 font-semibold text-highlighted">
                      <UIcon
                        name="i-kubai-triangle-alert"
                        class="size-3.5 shrink-0"
                        :class="isPendingGovernanceDelayZero(item) || isTimestampExecutable(item.governance_delay_effective_at) ? 'text-error' : 'text-warning'"
                        aria-hidden="true"
                      />
                      {{ t(isPendingGovernanceDelayZero(item) ? 'admin.crypto.forwarder.pendingGovernanceDelayZeroTitle' : 'admin.crypto.forwarder.pendingGovernanceDelayTitle') }}
                    </span>
                    <UBadge
                      v-if="timelockCountdown(item.governance_delay_effective_at)"
                      :color="timelockCountdown(item.governance_delay_effective_at)!.ready || isPendingGovernanceDelayZero(item) ? 'error' : 'warning'"
                      variant="subtle"
                      size="xs"
                      class="tabular-nums"
                      :data-testid="`forwarder-chain-delay-countdown-${item.chain}`"
                    >
                      {{ timelockCountdown(item.governance_delay_effective_at)!.ready
                        ? t('admin.crypto.forwarder.timelockCountdownReady')
                        : t('admin.crypto.forwarder.timelockCountdownRemaining', { remaining: timelockCountdown(item.governance_delay_effective_at)!.text }) }}
                    </UBadge>
                  </div>
                  <div
                    class="flex min-w-0 flex-wrap items-center gap-1.5 tabular-nums"
                    :data-testid="`forwarder-chain-delay-target-${item.chain}`"
                  >
                    <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.timelockTargetDelayLabel') }}:</span>
                    <UBadge
                      v-if="isPendingGovernanceDelayZero(item)"
                      color="error"
                      variant="subtle"
                      size="xs"
                    >
                      {{ t('admin.crypto.forwarder.governanceDelayZero') }}
                    </UBadge>
                    <code
                      v-else
                      class="font-mono text-[11px] font-semibold text-highlighted"
                    >{{ formatGovernanceDelay(item.pending_governance_delay_seconds ?? 0) }}</code>
                  </div>
                  <p
                    v-if="isPendingGovernanceDelayZero(item)"
                    class="text-[11px] font-medium text-error"
                    :data-testid="`forwarder-chain-delay-zero-warning-${item.chain}`"
                  >
                    {{ t('admin.crypto.forwarder.pendingGovernanceDelayZeroWarning') }}
                  </p>
                  <p
                    v-if="formatTimelockTimestamp(item.governance_delay_effective_at)"
                    class="tabular-nums text-[11px] text-default"
                    :data-testid="`forwarder-chain-delay-eta-${item.chain}`"
                  >
                    {{ t('admin.crypto.forwarder.timelockEffectiveAt', { utc: formatTimelockTimestamp(item.governance_delay_effective_at)!.utc }) }}
                    <template v-if="!formatTimelockTimestamp(item.governance_delay_effective_at)!.sameWallClock">
                      · {{ t('admin.crypto.forwarder.timelockEffectiveLocal', { local: formatTimelockTimestamp(item.governance_delay_effective_at)!.local }) }}
                    </template>
                  </p>
                  <p class="text-[11px] text-toned">
                    {{ t('admin.crypto.forwarder.pendingGovernanceDelayCancelHint') }}
                  </p>
                </div>

                <div
                  v-if="item.pending_owner"
                  class="space-y-1 border-t border-default/60 pt-2 first:border-t-0 first:pt-0"
                  :data-testid="`forwarder-chain-pending-owner-${item.chain}`"
                >
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <span class="inline-flex items-center gap-1.5 font-semibold text-highlighted">
                      <UIcon
                        name="i-kubai-triangle-alert"
                        class="size-3.5 shrink-0"
                        :class="isTimestampExecutable(item.ownership_effective_at) ? 'text-error' : 'text-warning'"
                        aria-hidden="true"
                      />
                      {{ t('admin.crypto.forwarder.pendingOwnershipTitle') }}
                    </span>
                    <UBadge
                      v-if="timelockCountdown(item.ownership_effective_at)"
                      :color="timelockCountdown(item.ownership_effective_at)!.ready ? 'error' : 'warning'"
                      variant="subtle"
                      size="xs"
                      class="tabular-nums"
                      :data-testid="`forwarder-chain-owner-countdown-${item.chain}`"
                    >
                      {{ timelockCountdown(item.ownership_effective_at)!.ready
                        ? t('admin.crypto.forwarder.timelockCountdownReady')
                        : t('admin.crypto.forwarder.timelockCountdownRemaining', { remaining: timelockCountdown(item.ownership_effective_at)!.text }) }}
                    </UBadge>
                  </div>
                  <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                    <span class="shrink-0 text-muted">{{ t('admin.crypto.forwarder.timelockTargetLabel') }}:</span>
                    <code
                      class="min-w-0 select-all break-all font-mono text-[11px] text-highlighted"
                      :title="item.pending_owner"
                    >{{ item.pending_owner }}</code>
                    <UButton
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      class="shrink-0"
                      :icon="copiedKey === `pending-owner-${item.chain}` ? 'i-kubai-check' : 'i-kubai-copy'"
                      :aria-label="t('admin.crypto.forwarder.copyAddress')"
                      :data-testid="`forwarder-copy-chain-pending-owner-${item.chain}`"
                      @click="copy(`pending-owner-${item.chain}`, item.pending_owner)"
                    />
                  </div>
                  <p
                    v-if="formatTimelockTimestamp(item.ownership_effective_at)"
                    class="tabular-nums text-[11px] text-default"
                    :data-testid="`forwarder-chain-owner-eta-${item.chain}`"
                  >
                    {{ t('admin.crypto.forwarder.timelockEffectiveAt', { utc: formatTimelockTimestamp(item.ownership_effective_at)!.utc }) }}
                    <template v-if="!formatTimelockTimestamp(item.ownership_effective_at)!.sameWallClock">
                      · {{ t('admin.crypto.forwarder.timelockEffectiveLocal', { local: formatTimelockTimestamp(item.ownership_effective_at)!.local }) }}
                    </template>
                  </p>
                  <p class="text-[11px] text-toned">
                    {{ t('admin.crypto.forwarder.pendingOwnershipCancelHint') }}
                  </p>
                </div>

                <div
                  v-if="!hasStructuredPendingTimelock(item) && item.timelock_warning"
                  class="space-y-1 border-t border-default/60 pt-2 first:border-t-0 first:pt-0"
                  :data-testid="`forwarder-chain-timelock-warning-${item.chain}`"
                >
                  <span class="inline-flex items-center gap-1.5 font-semibold text-highlighted">
                    <UIcon
                      name="i-kubai-triangle-alert"
                      class="size-3.5 shrink-0 text-warning"
                      aria-hidden="true"
                    />
                    {{ t('admin.crypto.forwarder.pendingGenericWarningTitle') }}
                  </span>
                  <p class="break-words font-mono text-[11px] text-highlighted">
                    {{ item.timelock_warning }}
                  </p>
                  <p class="text-[11px] text-toned">
                    {{ t('admin.crypto.forwarder.timelockAlertDesc') }}
                  </p>
                </div>
              </div>

              <div
                v-if="item.error || (item.status === 'mismatch' && (item.on_chain_treasury || item.on_chain_init_code_hash))"
                class="mt-1.5 space-y-0.5 text-xs break-all"
                :class="item.status === 'mismatch' ? 'text-error' : 'text-warning'"
                :data-testid="`forwarder-chain-detail-${item.chain}`"
              >
                <p v-if="item.error">{{ item.error }}</p>
                <p v-if="item.status === 'mismatch' && item.on_chain_treasury" class="font-mono">
                  {{ t('admin.crypto.forwarder.onChainTreasuryMismatch', { address: item.on_chain_treasury }) }}
                </p>
                <p v-if="item.status === 'mismatch' && item.on_chain_init_code_hash" class="font-mono">
                  {{ t('admin.crypto.forwarder.onChainInitCodeHashMismatch', { hash: item.on_chain_init_code_hash }) }}
                </p>
              </div>
            </div>
          </div>
        </div>

        <!-- Legacy HD EOA Compatibility Notice -->
        <UAlert
          color="info"
          variant="subtle"
          icon="i-kubai-info"
          :title="t('admin.crypto.forwarder.legacyNoticeTitle')"
          :description="t('admin.crypto.forwarder.legacyNoticeDesc')"
          data-testid="forwarder-legacy-notice"
        />

        <!-- Optional Configuration Editor (public addresses/hash ONLY, ZERO private keys) -->
        <USeparator />

        <div class="min-w-0">
          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            :icon="configOpen ? 'i-kubai-chevron-up' : 'i-kubai-sliders'"
            :aria-expanded="configOpen"
            data-testid="forwarder-config-toggle"
            @click="toggleConfigEditor"
          >
            {{ t(configOpen ? 'admin.crypto.forwarder.configToggleClose' : 'admin.crypto.forwarder.configToggleOpen') }}
          </UButton>

          <UCollapsible v-model:open="configOpen" :unmount-on-hide="false">
            <template #content>
              <form
                class="mt-3 min-w-0 space-y-4 rounded-xl border border-default bg-default/90 p-4 shadow-xs"
                autocomplete="off"
                data-testid="forwarder-config-form"
                @submit.prevent="requestSaveConfig"
              >
                <div>
                  <h3 class="text-sm font-semibold text-highlighted">
                    {{ t('admin.crypto.forwarder.configSectionTitle') }}
                  </h3>
                  <p class="mt-0.5 text-xs leading-relaxed text-muted">
                    {{ t('admin.crypto.forwarder.configSectionHint') }}
                  </p>
                </div>

                <UAlert
                  v-if="isEnvPinned"
                  color="info"
                  variant="subtle"
                  icon="i-kubai-lock"
                  :description="t('admin.crypto.forwarder.configEnvPinnedNote')"
                  data-testid="forwarder-config-env-pinned-note"
                />

                <UAlert
                  v-else-if="persistedDestinationLocked"
                  color="warning"
                  variant="subtle"
                  icon="i-kubai-shield-check"
                  :description="t('admin.crypto.forwarder.configDestinationLockedNote')"
                  data-testid="forwarder-config-destination-locked-note"
                />

                <p
                  v-if="configLoading && !configLoaded"
                  role="status"
                  class="text-xs text-muted"
                  data-testid="forwarder-config-loading-draft"
                >
                  {{ t('admin.crypto.forwarder.configLoadingDraft') }}
                </p>

                <UFormField
                  :label="t('admin.crypto.forwarder.configEnabledLabel')"
                  :description="t('admin.crypto.forwarder.configEnabledHint')"
                  class="flex items-center justify-between gap-4"
                >
                  <USwitch
                    :model-value="draft.enabled"
                    :disabled="formInputsDisabled"
                    data-testid="forwarder-config-enabled"
                    :aria-label="t('admin.crypto.forwarder.configEnabledLabel')"
                    :ui="{ base: 'cursor-pointer' }"
                    @update:model-value="onToggleEnabled"
                  />
                </UFormField>

                <div class="grid min-w-0 gap-4">
                  <UFormField
                    :label="t('admin.crypto.forwarder.configTreasuryLabel')"
                    :description="t('admin.crypto.forwarder.configTreasuryHint')"
                    :error="treasuryError || false"
                  >
                    <UInput
                      :model-value="draft.treasury"
                      :disabled="formInputsDisabled"
                      :readonly="isEnvPinned"
                      :aria-readonly="isEnvPinned ? 'true' : undefined"
                      placeholder="0x..."
                      autocomplete="off"
                      spellcheck="false"
                      class="mt-1 w-full"
                      :ui="{ base: isEnvPinned ? 'font-mono text-xs bg-elevated/60 text-muted' : 'font-mono text-xs' }"
                      data-testid="forwarder-config-treasury"
                      @update:model-value="(val: string | number) => setTreasury(String(val))"
                    />
                  </UFormField>

                  <UFormField
                    :label="t('admin.crypto.forwarder.configInitCodeHashLabel')"
                    :description="t('admin.crypto.forwarder.configInitCodeHashHint')"
                    :error="initCodeHashError || false"
                  >
                    <UInput
                      :model-value="draft.init_code_hash"
                      :disabled="formInputsDisabled"
                      :readonly="isEnvPinned"
                      :aria-readonly="isEnvPinned ? 'true' : undefined"
                      placeholder="0x..."
                      autocomplete="off"
                      spellcheck="false"
                      class="mt-1 w-full"
                      :ui="{ base: isEnvPinned ? 'font-mono text-xs bg-elevated/60 text-muted' : 'font-mono text-xs' }"
                      data-testid="forwarder-config-init-code-hash"
                      @update:model-value="(val: string | number) => setInitCodeHash(String(val))"
                    />
                  </UFormField>
                </div>

                <div class="space-y-2.5">
                  <div>
                    <p class="text-sm font-medium text-highlighted">
                      {{ t('admin.crypto.forwarder.configHubsLabel') }}
                    </p>
                    <p class="text-xs leading-relaxed text-muted">
                      {{ t('admin.crypto.forwarder.configHubsHint') }}
                    </p>
                  </div>

                  <div
                    v-if="hubsGroupErrors.length > 0"
                    class="space-y-1 rounded-xl border border-error/30 bg-error/5 px-3 py-2 text-xs text-error"
                    role="alert"
                    data-testid="forwarder-config-hubs-error"
                  >
                    <p v-for="(msg, idx) in hubsGroupErrors" :key="idx">{{ msg }}</p>
                  </div>

                  <div class="grid min-w-0 gap-3 sm:grid-cols-2">
                    <UFormField
                      v-for="chain in EVM_FORWARDER_CHAINS"
                      :key="chain"
                      :label="sharedChainLabel(chain)"
                      :hint="enabledEvmChainSet.has(chain) ? t('admin.crypto.forwarder.chainEnabledTag') : undefined"
                      :error="hubAddressError(chain) || false"
                    >
                      <UInput
                        :model-value="draft.hub_addresses[chain]"
                        :disabled="formInputsDisabled"
                        :readonly="isEnvPinned"
                        :aria-readonly="isEnvPinned ? 'true' : undefined"
                        placeholder="0x..."
                        autocomplete="off"
                        spellcheck="false"
                        class="mt-1 w-full"
                        :ui="{ base: isEnvPinned ? 'font-mono text-xs bg-elevated/60 text-muted' : 'font-mono text-xs' }"
                        :data-testid="`forwarder-config-hub-${chain}`"
                        @update:model-value="(val: string | number) => setHubAddress(chain, String(val))"
                      />
                    </UFormField>
                  </div>
                </div>

                <!-- Per-chain allowed ERC-20 tokens editor (always editable even when env_pinned) -->
                <div class="space-y-2.5" data-testid="forwarder-allowed-tokens-section">
                  <div>
                    <p class="text-sm font-medium text-highlighted">
                      {{ t('admin.crypto.forwarder.configAllowedTokensLabel') }}
                    </p>
                    <p class="text-xs leading-relaxed text-muted">
                      {{ t('admin.crypto.forwarder.configAllowedTokensHint') }}
                    </p>
                  </div>

                  <div class="grid min-w-0 gap-3">
                    <div
                      v-for="chain in allowedTokenChains"
                      :key="`tokens-${chain}`"
                      class="min-w-0 space-y-2 rounded-xl border border-default bg-elevated/30 p-3"
                      :data-testid="`forwarder-allowed-tokens-${chain}`"
                    >
                      <div class="flex flex-wrap items-center justify-between gap-2">
                        <span class="text-xs font-semibold text-highlighted">
                          {{ sharedChainLabel(chain) }}
                        </span>
                        <UBadge
                          color="neutral"
                          variant="subtle"
                          size="xs"
                          class="tabular-nums"
                          :data-testid="`forwarder-allowed-tokens-count-${chain}`"
                        >
                          {{
                            draft.allowed_tokens[chain].length > 0
                              ? t('admin.crypto.forwarder.configAllowedTokensCount', { count: draft.allowed_tokens[chain].length })
                              : t('admin.crypto.forwarder.configAllowedTokensDefault')
                          }}
                        </UBadge>
                      </div>

                      <div
                        v-if="draft.allowed_tokens[chain].length > 0"
                        class="flex flex-wrap gap-1.5"
                        :data-testid="`forwarder-allowed-tokens-list-${chain}`"
                      >
                        <div
                          v-for="(token, idx) in draft.allowed_tokens[chain]"
                          :key="`${chain}-${token.toLowerCase()}`"
                          class="inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-lg border border-default bg-default px-2 py-1 text-xs"
                          :data-testid="`forwarder-allowed-token-item-${chain}-${idx}`"
                        >
                          <code class="min-w-0 break-all font-mono text-[11px] text-default">{{ token }}</code>
                          <UButton
                            color="neutral"
                            variant="ghost"
                            size="xs"
                            icon="i-kubai-x"
                            class="shrink-0"
                            :disabled="formInputsDisabled"
                            :aria-label="t('admin.crypto.forwarder.configAllowedTokensRemoveAria', { address: token })"
                            :data-testid="`forwarder-allowed-token-remove-${chain}-${idx}`"
                            @click="removeAllowedToken(chain, idx)"
                          />
                        </div>
                      </div>

                      <div class="flex min-w-0 flex-col gap-2 sm:flex-row sm:items-start">
                        <UInput
                          :model-value="tokenInputs[chain]"
                          :disabled="formInputsDisabled"
                          :placeholder="t('admin.crypto.forwarder.configAllowedTokensPlaceholder')"
                          autocomplete="off"
                          spellcheck="false"
                          class="min-w-0 flex-1"
                          :ui="{ base: 'font-mono text-xs' }"
                          :data-testid="`forwarder-allowed-token-input-${chain}`"
                          @update:model-value="(val: string | number) => onTokenInputChange(chain, String(val))"
                          @keydown.enter.prevent="addAllowedTokens(chain)"
                        />
                        <UButton
                          color="neutral"
                          variant="outline"
                          size="sm"
                          icon="i-kubai-plus"
                          class="shrink-0 self-start sm:self-auto"
                          :disabled="formInputsDisabled || !tokenInputs[chain].trim()"
                          :data-testid="`forwarder-allowed-token-add-${chain}`"
                          @click="addAllowedTokens(chain)"
                        >
                          {{ t('admin.crypto.forwarder.configAllowedTokensAdd') }}
                        </UButton>
                      </div>

                      <p
                        v-if="allowedTokenChainError(chain)"
                        class="text-xs text-error"
                        role="alert"
                        :data-testid="`forwarder-allowed-token-error-${chain}`"
                      >
                        {{ allowedTokenChainError(chain) }}
                      </p>
                    </div>
                  </div>
                </div>

                <UAlert
                  v-if="configLoadError"
                  role="alert"
                  color="error"
                  variant="subtle"
                  icon="i-kubai-circle-alert"
                  :title="configLoadError"
                  data-testid="forwarder-config-load-error"
                />

                <UAlert
                  v-if="saveError"
                  role="alert"
                  color="error"
                  variant="subtle"
                  icon="i-kubai-circle-alert"
                  :title="saveError"
                  data-testid="forwarder-config-save-error"
                />

                <div class="flex flex-wrap items-center justify-end gap-2 pt-1">
                  <UButton
                    v-if="configLoadError && !configLoaded"
                    color="neutral"
                    variant="outline"
                    size="sm"
                    :loading="configLoading"
                    :disabled="configLoading"
                    data-testid="forwarder-config-retry-load"
                    @click="loadPersistedConfig"
                  >
                    {{ t('admin.crypto.forwarder.refreshAction') }}
                  </UButton>
                  <UButton
                    color="neutral"
                    variant="subtle"
                    size="sm"
                    :disabled="saving"
                    data-testid="forwarder-config-cancel"
                    @click="resetDraft"
                  >
                    {{ t('common.cancel') }}
                  </UButton>
                  <UButton
                    type="submit"
                    color="primary"
                    size="sm"
                    :loading="saving || configLoading"
                    :disabled="saving || configLoading || !configLoaded || !isFormValid"
                    data-testid="forwarder-config-save"
                  >
                    {{ saving ? t('common.saving') : t('admin.crypto.forwarder.configSaveAction') }}
                  </UButton>
                </div>
              </form>
            </template>
          </UCollapsible>
        </div>
      </template>
    </UPageCard>

    <CryptoSecurityDialog ref="securityDialog" />

    <BaseDialog
      :show="sweepLockDialogOpen"
      :title="t('admin.crypto.forwarder.sweepLockDialogTitle')"
      :close-on-escape="!sweepLockSubmitting"
      :show-close-button="!sweepLockSubmitting"
      @close="closeSweepLockDialog"
    >
      <form
        id="forwarder-sweep-lock-form"
        class="space-y-4 text-sm"
        autocomplete="off"
        data-testid="forwarder-sweep-lock-form"
        @submit.prevent="submitSweepLockSave"
      >
        <p class="text-xs leading-relaxed text-muted">
          {{ t('admin.crypto.forwarder.sweepLockDialogDesc') }}
        </p>

        <p v-if="sweepLockNoticeLoading" role="status" class="text-xs text-muted">
          {{ t('common.loading') }}
        </p>

        <template v-else-if="sweepLockExpectedPhrase">
          <div class="space-y-2 rounded-xl border border-warning/30 bg-warning/5 p-3">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-highlighted">
                {{ t('admin.crypto.forwarder.sweepLockPhraseHint') }}
              </span>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                :icon="copiedKey === 'sweep-lock-phrase' ? 'i-kubai-check' : 'i-kubai-copy'"
                @click="copy('sweep-lock-phrase', sweepLockExpectedPhrase)"
              >
                {{ t(copiedKey === 'sweep-lock-phrase' ? 'admin.crypto.forwarder.copied' : 'admin.crypto.forwarder.copyAddress') }}
              </UButton>
            </div>
            <p
              class="select-all rounded-lg bg-default px-2.5 py-2 font-mono text-xs text-highlighted"
              data-testid="forwarder-sweep-lock-expected-phrase"
            >
              {{ sweepLockExpectedPhrase }}
            </p>
          </div>

          <UFormField :label="t('admin.crypto.forwarder.sweepLockPhraseLabel')">
            <UInput
              v-model="sweepLockRiskPhrase"
              :disabled="sweepLockSubmitting"
              :placeholder="t('admin.crypto.forwarder.sweepLockPhrasePlaceholder')"
              autocomplete="off"
              spellcheck="false"
              class="w-full"
              data-testid="forwarder-sweep-lock-phrase-input"
            />
          </UFormField>

          <UCheckbox
            v-model="sweepLockAcknowledge"
            :disabled="sweepLockSubmitting"
            :label="t('admin.crypto.forwarder.sweepLockAcknowledge')"
            data-testid="forwarder-sweep-lock-ack"
          />

          <div class="space-y-2">
            <label for="forwarder-sweep-lock-totp" class="block text-sm font-medium text-default">
              {{ t('admin.crypto.forwarder.sweepLockCodeLabel') }}
            </label>
            <TotpCodeInput
              id="forwarder-sweep-lock-totp"
              v-model="sweepLockTotpCode"
              :label="t('admin.crypto.forwarder.sweepLockCodeLabel')"
              :invalid="!!sweepLockError"
              :disabled="sweepLockSubmitting"
              :autofocus="false"
              required
            />
          </div>
        </template>

        <UAlert
          v-if="sweepLockError"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-kubai-circle-alert"
          :title="sweepLockError"
          data-testid="forwarder-sweep-lock-error"
        />
      </form>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton
            color="neutral"
            variant="subtle"
            :disabled="sweepLockSubmitting"
            data-testid="forwarder-sweep-lock-cancel"
            @click="closeSweepLockDialog"
          >
            {{ t('common.cancel') }}
          </UButton>
          <UButton
            form="forwarder-sweep-lock-form"
            type="submit"
            color="error"
            :loading="sweepLockSubmitting"
            :disabled="!canSubmitSweepLock"
            data-testid="forwarder-sweep-lock-submit"
          >
            {{ t('admin.crypto.forwarder.sweepLockSubmit') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import TotpCodeInput from '@/components/common/TotpCodeInput.vue'
import CryptoSecurityDialog from '@/components/crypto/CryptoSecurityDialog.vue'
import {
  EVM_FORWARDER_CHAINS,
  getCryptoConfig,
  getEVMForwarderStatus,
  reportWalletOperationIntent,
  updateCryptoConfig,
  type EVMForwarderChain,
  type EVMForwarderChainStatus,
  type EVMForwarderChainStatusState,
  type EVMForwarderConfig,
  type EVMForwarderRetiredHub,
  type EVMForwarderStatus
} from '@/api/admin/crypto'
import { getSignerRiskNotice, updateSweepDestination } from '@/api/admin/cryptoSigner'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import {
  activeTimelockTimestamps,
  effectiveHubVersion,
  formatGovernanceDelay,
  formatTimelockCountdown,
  formatTimelockTimestamp,
  hasPendingTimelock,
  hasStructuredPendingTimelock,
  isPendingGovernanceDelayZero,
  resolveTimelockTickIntervalMs,
  shortEvmAddress,
  type FormattedTimelockTimestamp,
  type TimelockCountdown
} from '@/utils/cryptoForwarder'
import { isValidEvmAddress, isValidEvmTxHash } from '@/utils/cryptoValidation'

const props = withDefaults(
  defineProps<{
    autoLoad?: boolean
    enabledChains?: string[]
  }>(),
  { autoLoad: true }
)

const EVM_CHAIN_SET = new Set<string>(EVM_FORWARDER_CHAINS)

function normalizeEnabledEvmChains(chains: readonly string[] | undefined): EVMForwarderChain[] {
  if (!Array.isArray(chains)) return []
  const seen = new Set<EVMForwarderChain>()
  for (const raw of chains) {
    const normalized = String(raw ?? '').trim().toLowerCase()
    if (EVM_CHAIN_SET.has(normalized)) {
      seen.add(normalized as EVMForwarderChain)
    }
  }
  return EVM_FORWARDER_CHAINS.filter((chain) => seen.has(chain))
}

const emit = defineEmits<{
  (event: 'change', value: EVMForwarderStatus): void
  (event: 'updated'): void
}>()

const EVM_CHAIN_LABELS: Record<EVMForwarderChain, string> = {
  bsc: 'BSC (BEP20)',
  ethereum: 'Ethereum (ERC20)',
  polygon: 'Polygon (PoS)',
  plasma: 'Plasma',
  arbitrum: 'Arbitrum One',
  base: 'Base',
  xlayer: 'X Layer'
}

function sharedChainLabel(chain: string): string {
  return EVM_CHAIN_LABELS[chain as EVMForwarderChain] ?? chain
}

const { t, locale } = useI18n()
const appStore = useAppStore()
const copiedKey = ref('')
let copyTimer: ReturnType<typeof setTimeout> | null = null

async function copy(key: string, value: string): Promise<boolean> {
  if (!value) return false
  let ok = false
  if (typeof navigator !== 'undefined' && typeof navigator.clipboard?.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(value)
      ok = true
    } catch {
      ok = false
    }
  }
  if (!ok && typeof document !== 'undefined' && typeof document.execCommand === 'function') {
    const textarea = document.createElement('textarea')
    textarea.value = value
    textarea.setAttribute('aria-hidden', 'true')
    textarea.style.cssText = 'position:fixed;left:-9999px;top:0;width:1px;height:1px;opacity:0'
    document.body.appendChild(textarea)
    textarea.select()
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    } finally {
      document.body.removeChild(textarea)
    }
  }
  if (ok) {
    copiedKey.value = key
    appStore.showSuccess(t('common.copiedToClipboard'))
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 1600)
  } else {
    appStore.showError?.(t('common.copyFailed'))
  }
  return ok
}

const status = ref<EVMForwarderStatus | null>(null)
const loading = ref(false)
const loadError = ref('')
const configOpen = ref(false)
const configLoading = ref(false)
const configLoaded = ref(false)
const configLoadError = ref('')
const saving = ref(false)
const saveError = ref('')
const dirty = ref(false)
const persistedEnabledChains = ref<EVMForwarderChain[] | null>(null)
const persistedDestinationLocked = ref(false)
const persistedForwarder = ref<EVMForwarderConfig | null>(null)
const preservedRetiredHubs = ref<EVMForwarderRetiredHub[] | undefined>(undefined)
const preservedRetiredTreasuries = ref<string[] | undefined>(undefined)
const securityDialog = ref<InstanceType<typeof CryptoSecurityDialog> | null>(null)

const sweepLockDialogOpen = ref(false)
const sweepLockNoticeLoading = ref(false)
const sweepLockSubmitting = ref(false)
const sweepLockExpectedPhrase = ref('')
const sweepLockRiskPhrase = ref('')
const sweepLockAcknowledge = ref(false)
const sweepLockTotpCode = ref('')
const sweepLockError = ref('')
let pendingSweepLockPayload: EVMForwarderConfig | null = null

const formInputsDisabled = computed(() => saving.value || configLoading.value || !configLoaded.value)

function normalizePhraseForMatch(raw: string): string {
  return raw.trim().replace(/\s+/g, ' ')
}

const canSubmitSweepLock = computed(
  () =>
    !sweepLockSubmitting.value &&
    !sweepLockNoticeLoading.value &&
    Boolean(sweepLockExpectedPhrase.value) &&
    sweepLockAcknowledge.value &&
    normalizePhraseForMatch(sweepLockRiskPhrase.value) === normalizePhraseForMatch(sweepLockExpectedPhrase.value) &&
    /^[0-9]{6}$/.test(sweepLockTotpCode.value)
)

function createEmptyHubMap(): Record<EVMForwarderChain, string> {
  return {
    bsc: '',
    ethereum: '',
    polygon: '',
    plasma: '',
    arbitrum: '',
    base: '',
    xlayer: ''
  }
}

function createEmptyTokenMap(): Record<EVMForwarderChain, string[]> {
  return {
    bsc: [],
    ethereum: [],
    polygon: [],
    plasma: [],
    arbitrum: [],
    base: [],
    xlayer: []
  }
}

const draft = reactive<{
  enabled: boolean
  treasury: string
  init_code_hash: string
  hub_addresses: Record<EVMForwarderChain, string>
  allowed_tokens: Record<EVMForwarderChain, string[]>
}>({
  enabled: false,
  treasury: '',
  init_code_hash: '',
  hub_addresses: createEmptyHubMap(),
  allowed_tokens: createEmptyTokenMap()
})

const tokenInputs = reactive<Record<EVMForwarderChain, string>>(createEmptyHubMap())
const tokenInputErrors = reactive<Record<EVMForwarderChain, string>>(createEmptyHubMap())

let disposed = false
let abortController: AbortController | null = null
const nowEpochSec = ref(Math.floor(Date.now() / 1000))
let timelockTickTimer: ReturnType<typeof setInterval> | null = null

const isEnvPinned = computed(() => status.value?.env_pinned === true)

const retiredHubsCount = computed(() => {
  const count = status.value?.retired_hubs_count
  return typeof count === 'number' && Number.isFinite(count) && count > 0 ? Math.trunc(count) : 0
})

const isNonWorkerWithoutOperator = computed(
  () => status.value?.is_crypto_worker === false && status.value?.operator_configured === false
)

const operatorBadge = computed<{
  color: 'success' | 'info' | 'warning'
  icon: string
  labelKey: string
}>(() => {
  if (status.value?.operator_configured) {
    return {
      color: 'success',
      icon: 'i-kubai-circle-check',
      labelKey: 'admin.crypto.forwarder.operatorConfigured'
    }
  }
  if (isNonWorkerWithoutOperator.value) {
    return {
      color: 'info',
      icon: 'i-kubai-server',
      labelKey: 'admin.crypto.forwarder.operatorIsolatedToWorkerBadge'
    }
  }
  return {
    color: 'warning',
    icon: 'i-kubai-circle-alert',
    labelKey: 'admin.crypto.forwarder.operatorNotConfigured'
  }
})

function chainOperatorMeta(item: EVMForwarderChainStatus): {
  color: 'success' | 'neutral' | 'warning'
  icon: string
  labelKey: string
} {
  if (item.operator_authorized) {
    return {
      color: 'success',
      icon: 'i-kubai-user-check',
      labelKey: 'admin.crypto.forwarder.operatorAuthorized'
    }
  }
  if (isNonWorkerWithoutOperator.value) {
    return {
      color: 'neutral',
      icon: 'i-kubai-server',
      labelKey: 'admin.crypto.forwarder.operatorCheckedOnWorker'
    }
  }
  return {
    color: 'warning',
    icon: 'i-kubai-user-x',
    labelKey: 'admin.crypto.forwarder.operatorUnauthorized'
  }
}

const enabledEvmChains = computed<EVMForwarderChain[]>(() => {
  if (persistedEnabledChains.value !== null) {
    return persistedEnabledChains.value
  }
  if (props.enabledChains !== undefined) {
    return normalizeEnabledEvmChains(props.enabledChains)
  }
  return []
})

const enabledEvmChainSet = computed(() => new Set<EVMForwarderChain>(enabledEvmChains.value))

const allowedTokenChains = computed<EVMForwarderChain[]>(() => {
  if (enabledEvmChains.value.length === 0) {
    return [...EVM_FORWARDER_CHAINS]
  }
  return EVM_FORWARDER_CHAINS.filter(
    (chain) =>
      enabledEvmChainSet.value.has(chain) ||
      draft.allowed_tokens[chain].length > 0 ||
      draft.hub_addresses[chain].trim().length > 0
  )
})

const chainRows = computed<EVMForwarderChainStatus[]>(() => {
  const byChain = new Map<string, EVMForwarderChainStatus>()
  for (const item of status.value?.chains ?? []) {
    byChain.set(item.chain.toLowerCase(), item)
  }
  return EVM_FORWARDER_CHAINS.map((chain) => {
    const existing = byChain.get(chain)
    if (existing) return existing
    return {
      chain,
      hub_address: '',
      status: 'unconfigured',
      verified: false,
      paused: false,
      operator_authorized: false
    }
  })
})

const hasV2Hub = computed(() => chainRows.value.some((item) => (effectiveHubVersion(item) ?? 0) >= 2))

const timelockPendingChains = computed(() => chainRows.value.filter(hasPendingTimelock))

const hasAnyTimelockPending = computed(() => timelockPendingChains.value.length > 0)

function timelockCountdown(effectiveAt?: number): TimelockCountdown | null {
  return formatTimelockCountdown(effectiveAt, nowEpochSec.value)
}

function isTimestampExecutable(effectiveAt?: number): boolean {
  return timelockCountdown(effectiveAt)?.ready === true
}

function isChainTimelockExecutable(item: EVMForwarderChainStatus): boolean {
  return activeTimelockTimestamps(item).some((effectiveAt) => isTimestampExecutable(effectiveAt))
}

function isChainTimelockCritical(item: EVMForwarderChainStatus): boolean {
  return isChainTimelockExecutable(item) || isPendingGovernanceDelayZero(item)
}

function chainTimelockBadgeLabel(item: EVMForwarderChainStatus): string {
  if (isChainTimelockExecutable(item)) {
    return t('admin.crypto.forwarder.timelockExecutableBadge')
  }
  if (isPendingGovernanceDelayZero(item)) {
    return t('admin.crypto.forwarder.timelockZeroDelayBadge')
  }
  return t('admin.crypto.forwarder.timelockPendingBadge')
}

const hasExecutableTimelock = computed(() =>
  timelockPendingChains.value.some((item) => isChainTimelockExecutable(item))
)

const hasZeroDelayReduction = computed(() =>
  timelockPendingChains.value.some((item) => isPendingGovernanceDelayZero(item))
)

const isTimelockCritical = computed(
  () => hasExecutableTimelock.value || hasZeroDelayReduction.value
)

const timelockAlertBannerTitle = computed(() => {
  const count = timelockPendingChains.value.length
  if (hasExecutableTimelock.value) {
    return t('admin.crypto.forwarder.timelockAlertExecutableTitle', { count })
  }
  if (hasZeroDelayReduction.value) {
    return t('admin.crypto.forwarder.timelockAlertZeroDelayTitle', { count })
  }
  return t('admin.crypto.forwarder.timelockAlertTitle', { count })
})

type TimelockAlertEntry =
  | {
      key: string
      chain: string
      kind: 'treasury' | 'upgrade' | 'ownership'
      target: string
      timestamp: FormattedTimelockTimestamp | null
      countdown: TimelockCountdown | null
    }
  | {
      key: string
      chain: string
      kind: 'governance_delay'
      targetDelaySeconds: number
      criticalZeroDelay: boolean
      timestamp: FormattedTimelockTimestamp | null
      countdown: TimelockCountdown | null
    }
  | {
      key: string
      chain: string
      kind: 'warning'
      warningText: string
    }

function timelockEntryTitle(entry: TimelockAlertEntry): string {
  switch (entry.kind) {
    case 'treasury':
      return t('admin.crypto.forwarder.pendingTreasuryTitle')
    case 'upgrade':
      return t('admin.crypto.forwarder.pendingUpgradeTitle')
    case 'governance_delay':
      return t(
        entry.criticalZeroDelay
          ? 'admin.crypto.forwarder.pendingGovernanceDelayZeroTitle'
          : 'admin.crypto.forwarder.pendingGovernanceDelayTitle'
      )
    case 'ownership':
      return t('admin.crypto.forwarder.pendingOwnershipTitle')
    case 'warning':
    default:
      return t('admin.crypto.forwarder.pendingGenericWarningTitle')
  }
}

const timelockAlertEntries = computed<TimelockAlertEntry[]>(() => {
  const entries: TimelockAlertEntry[] = []
  for (const item of timelockPendingChains.value) {
    if (item.pending_treasury) {
      entries.push({
        key: `${item.chain}-treasury`,
        chain: item.chain,
        kind: 'treasury',
        target: item.pending_treasury,
        timestamp: formatTimelockTimestamp(item.treasury_effective_at),
        countdown: timelockCountdown(item.treasury_effective_at)
      })
    }
    if (item.pending_implementation) {
      entries.push({
        key: `${item.chain}-upgrade`,
        chain: item.chain,
        kind: 'upgrade',
        target: item.pending_implementation,
        timestamp: formatTimelockTimestamp(item.upgrade_effective_at),
        countdown: timelockCountdown(item.upgrade_effective_at)
      })
    }
    if (item.governance_delay_pending) {
      const targetDelaySeconds = item.pending_governance_delay_seconds ?? 0
      entries.push({
        key: `${item.chain}-governance_delay`,
        chain: item.chain,
        kind: 'governance_delay',
        targetDelaySeconds,
        criticalZeroDelay: isPendingGovernanceDelayZero(item),
        timestamp: formatTimelockTimestamp(item.governance_delay_effective_at),
        countdown: timelockCountdown(item.governance_delay_effective_at)
      })
    }
    if (item.pending_owner) {
      entries.push({
        key: `${item.chain}-ownership`,
        chain: item.chain,
        kind: 'ownership',
        target: item.pending_owner,
        timestamp: formatTimelockTimestamp(item.ownership_effective_at),
        countdown: timelockCountdown(item.ownership_effective_at)
      })
    }
    if (!hasStructuredPendingTimelock(item) && item.timelock_warning) {
      entries.push({
        key: `${item.chain}-warning`,
        chain: item.chain,
        kind: 'warning',
        warningText: item.timelock_warning
      })
    }
  }
  return entries
})

function chainVersionMeta(item: EVMForwarderChainStatus): {
  color: 'primary' | 'neutral'
  icon: string
  label: string
} | null {
  const version = effectiveHubVersion(item)
  if (version === null) return null
  if (version >= 2) {
    return {
      color: 'primary',
      icon: 'i-kubai-layers',
      label: t('admin.crypto.forwarder.hubVersionV2', { version })
    }
  }
  return {
    color: 'neutral',
    icon: 'i-kubai-lock',
    label: t('admin.crypto.forwarder.hubVersionV1')
  }
}

const timelockTickIntervalMs = computed<number | null>(() =>
  resolveTimelockTickIntervalMs(chainRows.value, nowEpochSec.value)
)

watch(
  timelockTickIntervalMs,
  (intervalMs) => {
    if (timelockTickTimer) {
      clearInterval(timelockTickTimer)
      timelockTickTimer = null
    }
    if (intervalMs !== null) {
      nowEpochSec.value = Math.floor(Date.now() / 1000)
      timelockTickTimer = setInterval(() => {
        nowEpochSec.value = Math.floor(Date.now() / 1000)
      }, intervalMs)
    }
  },
  { immediate: true }
)

const treasuryBadge = computed<{
  color: 'success' | 'error' | 'warning' | 'neutral'
  icon: string
  labelKey: string
}>(() => {
  const current = status.value
  if (!current || !current.treasury) {
    return {
      color: 'neutral',
      icon: 'i-kubai-shield',
      labelKey: 'admin.crypto.forwarder.treasuryNotConfigured'
    }
  }
  if (chainRows.value.some((item) => item.status === 'mismatch')) {
    return {
      color: 'error',
      icon: 'i-kubai-shield-alert',
      labelKey: 'admin.crypto.forwarder.treasuryMismatch'
    }
  }
  if (chainRows.value.some((item) => item.status === 'verified' && item.verified)) {
    return {
      color: 'success',
      icon: 'i-kubai-shield-check',
      labelKey: 'admin.crypto.forwarder.treasuryVerified'
    }
  }
  return {
    color: 'warning',
    icon: 'i-kubai-shield',
    labelKey: 'admin.crypto.forwarder.treasuryUnverified'
  }
})

function chainStatusMeta(state: EVMForwarderChainStatusState): {
  color: 'success' | 'error' | 'warning' | 'neutral'
  icon: string
  labelKey: string
} {
  switch (state) {
    case 'verified':
      return {
        color: 'success',
        icon: 'i-kubai-circle-check',
        labelKey: 'admin.crypto.forwarder.statusVerified'
      }
    case 'mismatch':
      return {
        color: 'error',
        icon: 'i-kubai-shield-alert',
        labelKey: 'admin.crypto.forwarder.statusMismatch'
      }
    case 'paused':
      return {
        color: 'warning',
        icon: 'i-kubai-circle-pause',
        labelKey: 'admin.crypto.forwarder.statusPaused'
      }
    case 'rpc_error':
      return {
        color: 'warning',
        icon: 'i-kubai-wifi-off',
        labelKey: 'admin.crypto.forwarder.statusRpcError'
      }
    case 'unconfigured':
    default:
      return {
        color: 'neutral',
        icon: 'i-kubai-circle-dashed',
        labelKey: 'admin.crypto.forwarder.statusUnconfigured'
      }
  }
}

function resetTokenInputs() {
  for (const chain of EVM_FORWARDER_CHAINS) {
    tokenInputs[chain] = ''
    tokenInputErrors[chain] = ''
  }
}

function dedupeTokenAddresses(rawList: readonly string[] | undefined): string[] {
  if (!Array.isArray(rawList)) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of rawList) {
    if (typeof item !== 'string') continue
    const trimmed = item.trim()
    if (!trimmed) continue
    const lower = trimmed.toLowerCase()
    if (seen.has(lower)) continue
    seen.add(lower)
    out.push(trimmed)
  }
  return out
}

function parseTokenCandidates(raw: string): string[] {
  return raw
    .split(/[\s,;]+/)
    .map((entry) => entry.trim())
    .filter(Boolean)
}

function syncDraftFromStatus(source: EVMForwarderStatus) {
  draft.enabled = source.enabled
  draft.treasury = source.treasury
  draft.init_code_hash = source.init_code_hash
  const nextHubs = createEmptyHubMap()
  for (const item of source.chains) {
    const key = item.chain.toLowerCase() as EVMForwarderChain
    if (key in nextHubs) {
      nextHubs[key] = item.hub_address
    }
  }
  for (const chain of EVM_FORWARDER_CHAINS) {
    draft.hub_addresses[chain] = nextHubs[chain]
    draft.allowed_tokens[chain] = []
  }
  preservedRetiredHubs.value = undefined
  preservedRetiredTreasuries.value = undefined
  resetTokenInputs()
  dirty.value = false
  saveError.value = ''
}

function syncDraftFromConfig(cfg: EVMForwarderConfig) {
  const pinnedStatus = status.value?.env_pinned === true ? status.value : null
  const pinnedHubs = createEmptyHubMap()
  if (pinnedStatus) {
    for (const item of pinnedStatus.chains) {
      const key = item.chain.toLowerCase() as EVMForwarderChain
      if (key in pinnedHubs) {
        pinnedHubs[key] = item.hub_address.trim()
      }
    }
  }

  draft.enabled = cfg.enabled === true
  const cfgTreasury = typeof cfg.treasury === 'string' ? cfg.treasury.trim() : ''
  const cfgInitCodeHash = typeof cfg.init_code_hash === 'string' ? cfg.init_code_hash.trim() : ''
  draft.treasury = pinnedStatus?.treasury || cfgTreasury
  draft.init_code_hash = pinnedStatus?.init_code_hash || cfgInitCodeHash

  const rawHubs = cfg.hub_addresses ?? {}
  const rawAllowed = cfg.allowed_tokens ?? {}
  for (const chain of EVM_FORWARDER_CHAINS) {
    const val = rawHubs[chain]
    const cfgHub = typeof val === 'string' ? val.trim() : ''
    draft.hub_addresses[chain] = pinnedHubs[chain] || cfgHub
    draft.allowed_tokens[chain] = dedupeTokenAddresses(rawAllowed[chain])
  }
  preservedRetiredHubs.value =
    Array.isArray(cfg.retired_hubs) && cfg.retired_hubs.length > 0 ? cfg.retired_hubs : undefined
  preservedRetiredTreasuries.value =
    Array.isArray(cfg.retired_treasuries) && cfg.retired_treasuries.length > 0
      ? cfg.retired_treasuries
      : undefined
  resetTokenInputs()
  dirty.value = false
  saveError.value = ''
}

function onToggleEnabled(val: boolean) {
  if (formInputsDisabled.value) return
  draft.enabled = val === true
  dirty.value = true
  saveError.value = ''
}

function setTreasury(val: string) {
  if (formInputsDisabled.value || isEnvPinned.value) return
  draft.treasury = val
  dirty.value = true
  saveError.value = ''
}

function setInitCodeHash(val: string) {
  if (formInputsDisabled.value || isEnvPinned.value) return
  draft.init_code_hash = val
  dirty.value = true
  saveError.value = ''
}

function setHubAddress(chain: EVMForwarderChain, val: string) {
  if (formInputsDisabled.value || isEnvPinned.value) return
  draft.hub_addresses[chain] = val
  dirty.value = true
  saveError.value = ''
}

function onTokenInputChange(chain: EVMForwarderChain, val: string) {
  if (formInputsDisabled.value) return
  tokenInputs[chain] = val
  saveError.value = ''
  const candidates = parseTokenCandidates(val)
  if (candidates.length === 0) {
    tokenInputErrors[chain] = ''
  } else if (tokenInputErrors[chain] && candidates.every((addr) => isValidEvmAddress(addr))) {
    tokenInputErrors[chain] = ''
  }
}

function addAllowedTokens(chain: EVMForwarderChain): boolean {
  if (formInputsDisabled.value) return false
  const candidates = parseTokenCandidates(tokenInputs[chain])
  if (candidates.length === 0) {
    tokenInputErrors[chain] = ''
    return true
  }
  if (candidates.some((addr) => !isValidEvmAddress(addr))) {
    tokenInputErrors[chain] = t('admin.crypto.forwarder.validationAllowedTokenInvalid')
    return false
  }
  const existingLower = new Set(draft.allowed_tokens[chain].map((addr) => addr.toLowerCase()))
  let changed = false
  for (const addr of candidates) {
    const lower = addr.toLowerCase()
    if (!existingLower.has(lower)) {
      existingLower.add(lower)
      draft.allowed_tokens[chain].push(addr)
      changed = true
    }
  }
  tokenInputs[chain] = ''
  tokenInputErrors[chain] = ''
  if (changed) {
    dirty.value = true
  }
  saveError.value = ''
  return true
}

function removeAllowedToken(chain: EVMForwarderChain, idx: number) {
  if (formInputsDisabled.value) return
  if (idx < 0 || idx >= draft.allowed_tokens[chain].length) return
  draft.allowed_tokens[chain].splice(idx, 1)
  dirty.value = true
  saveError.value = ''
}

function allowedTokenChainError(chain: EVMForwarderChain): string {
  if (tokenInputErrors[chain]) return tokenInputErrors[chain]
  if (draft.allowed_tokens[chain].some((addr) => !isValidEvmAddress(addr))) {
    return t('admin.crypto.forwarder.validationAllowedTokenInvalid')
  }
  return ''
}

const treasuryError = computed(() => {
  const trimmed = draft.treasury.trim()
  if (!trimmed) {
    return draft.enabled ? t('admin.crypto.forwarder.validationTreasuryRequired') : ''
  }
  return isValidEvmAddress(trimmed) ? '' : t('admin.crypto.forwarder.validationAddressInvalid')
})

const validTreasuryLower = computed(() => {
  const trimmed = draft.treasury.trim()
  return isValidEvmAddress(trimmed) ? trimmed.toLowerCase() : ''
})

const initCodeHashError = computed(() => {
  const trimmed = draft.init_code_hash.trim()
  if (!trimmed) {
    return draft.enabled ? t('admin.crypto.forwarder.validationInitCodeHashRequired') : ''
  }
  return isValidEvmTxHash(trimmed) ? '' : t('admin.crypto.forwarder.validationInitCodeHashInvalid')
})

function hubAddressError(chain: EVMForwarderChain): string {
  const trimmed = draft.hub_addresses[chain].trim()
  if (!trimmed) {
    if (draft.enabled && enabledEvmChainSet.value.has(chain)) {
      return t('admin.crypto.forwarder.validationHubRequiredForEnabledChain', {
        chain: sharedChainLabel(chain)
      })
    }
    return ''
  }
  if (!isValidEvmAddress(trimmed)) {
    return t('admin.crypto.forwarder.validationAddressInvalid')
  }
  if (validTreasuryLower.value && trimmed.toLowerCase() === validTreasuryLower.value) {
    return t('admin.crypto.forwarder.validationHubEqualsTreasury')
  }
  return ''
}

const configuredValidHubAddresses = computed(() =>
  EVM_FORWARDER_CHAINS.map((chain) => draft.hub_addresses[chain].trim()).filter(
    (addr) => addr.length > 0 && isValidEvmAddress(addr)
  )
)

const hasCrossChainHubMismatch = computed(() => {
  const uniqueLower = new Set(configuredValidHubAddresses.value.map((addr) => addr.toLowerCase()))
  return uniqueLower.size > 1
})

const missingEnabledHubChains = computed<EVMForwarderChain[]>(() => {
  if (!draft.enabled) return []
  return enabledEvmChains.value.filter((chain) => {
    const trimmed = draft.hub_addresses[chain].trim()
    return !trimmed || !isValidEvmAddress(trimmed)
  })
})

const hubsGroupErrors = computed<string[]>(() => {
  if (!draft.enabled) return []
  const errors: string[] = []
  if (missingEnabledHubChains.value.length > 0) {
    errors.push(
      t('admin.crypto.forwarder.validationEnabledChainsMissingHub', {
        chains: missingEnabledHubChains.value.map(sharedChainLabel).join(' / ')
      })
    )
  } else if (enabledEvmChains.value.length === 0 && configuredValidHubAddresses.value.length === 0) {
    errors.push(t('admin.crypto.forwarder.validationAtLeastOneHub'))
  }
  if (hasCrossChainHubMismatch.value) {
    errors.push(t('admin.crypto.forwarder.validationCrossChainHubMismatch'))
  }
  return errors
})

const isFormValid = computed(
  () =>
    !treasuryError.value &&
    !initCodeHashError.value &&
    hubsGroupErrors.value.length === 0 &&
    EVM_FORWARDER_CHAINS.every((chain) => !hubAddressError(chain) && !allowedTokenChainError(chain))
)

function isNotFoundError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  const candidate = err as { status?: unknown; response?: { status?: unknown } }
  return candidate.status === 404 || candidate.response?.status === 404
}

async function refresh() {
  if (loading.value || saving.value) return
  loading.value = true
  abortController?.abort()
  const controller = new AbortController()
  abortController = controller
  try {
    const next = await getEVMForwarderStatus(controller.signal)
    if (disposed || controller.signal.aborted) return
    if (!next) {
      status.value = null
      loadError.value = ''
      return
    }
    nowEpochSec.value = Math.floor(Date.now() / 1000)
    status.value = next
    loadError.value = ''
    emit('change', next)
  } catch (err) {
    if (disposed || controller.signal.aborted) return
    if (isNotFoundError(err)) {
      status.value = null
      loadError.value = ''
      return
    }
    loadError.value = extractApiErrorMessage(err, t('admin.crypto.forwarder.loadFailed'))
  } finally {
    if (abortController === controller) {
      abortController = null
    }
    loading.value = false
  }
}

async function loadPersistedConfig() {
  if (configLoading.value) return
  configLoading.value = true
  configLoaded.value = false
  configLoadError.value = ''
  try {
    const cfg = await getCryptoConfig()
    if (disposed) return
    if (Array.isArray(cfg?.chains)) {
      persistedEnabledChains.value = normalizeEnabledEvmChains(cfg.chains)
    }
    persistedDestinationLocked.value = Boolean(cfg?.sweep_destination_lock)
    persistedForwarder.value = cfg?.evm_forwarder ?? null
    if (cfg?.evm_forwarder) {
      syncDraftFromConfig(cfg.evm_forwarder)
    } else if (status.value) {
      syncDraftFromStatus(status.value)
    }
    configLoaded.value = true
  } catch (err) {
    if (disposed) return
    configLoaded.value = false
    configLoadError.value = extractApiErrorMessage(err, t('admin.crypto.forwarder.loadFailed'))
  } finally {
    configLoading.value = false
  }
}

function protectedForwarderFieldsChanged(next: EVMForwarderConfig): boolean {
  const prev = persistedForwarder.value
  const prevEnabled = prev?.enabled === true
  const prevTreasury = (prev?.treasury ?? '').trim().toLowerCase()
  const prevInitHash = (prev?.init_code_hash ?? '').trim().toLowerCase()
  if (
    prevEnabled !== (next.enabled === true) ||
    prevTreasury !== next.treasury.trim().toLowerCase() ||
    prevInitHash !== next.init_code_hash.trim().toLowerCase()
  ) {
    return true
  }
  const prevHubs = prev?.hub_addresses ?? {}
  const nextHubs = next.hub_addresses ?? {}
  for (const chain of EVM_FORWARDER_CHAINS) {
    const a = (prevHubs[chain] ?? '').trim().toLowerCase()
    const b = (nextHubs[chain] ?? '').trim().toLowerCase()
    if (a !== b) return true
  }
  return false
}

function isSweepDestinationLockedError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  const candidate = err as {
    reason?: unknown
    code?: unknown
    message?: unknown
    response?: { status?: unknown; data?: { reason?: unknown; code?: unknown; message?: unknown } }
  }
  const reason = String(candidate.reason ?? candidate.response?.data?.reason ?? '')
  const code = String(candidate.code ?? candidate.response?.data?.code ?? '')
  const msg = String(candidate.message ?? candidate.response?.data?.message ?? '')
  return (
    reason === 'SWEEP_DESTINATION_LOCKED' ||
    code === 'SWEEP_DESTINATION_LOCKED' ||
    msg.includes('SWEEP_DESTINATION_LOCKED')
  )
}

function closeSweepLockDialog() {
  if (sweepLockSubmitting.value) return
  sweepLockDialogOpen.value = false
  sweepLockRiskPhrase.value = ''
  sweepLockAcknowledge.value = false
  sweepLockTotpCode.value = ''
  sweepLockError.value = ''
  pendingSweepLockPayload = null
}

async function openSweepLockDialog(payload: EVMForwarderConfig) {
  pendingSweepLockPayload = payload
  sweepLockRiskPhrase.value = ''
  sweepLockAcknowledge.value = false
  sweepLockTotpCode.value = ''
  sweepLockError.value = ''
  sweepLockExpectedPhrase.value = ''
  sweepLockDialogOpen.value = true
  sweepLockNoticeLoading.value = true
  try {
    const notice = await getSignerRiskNotice()
    if (disposed || !sweepLockDialogOpen.value) return
    const useEn = String(locale?.value ?? '').toLowerCase().startsWith('en')
    sweepLockExpectedPhrase.value = useEn
      ? notice.phrases?.en || notice.phrases?.zh || ''
      : notice.phrases?.zh || notice.phrases?.en || ''
    if (!sweepLockExpectedPhrase.value) {
      sweepLockError.value = t('admin.crypto.forwarder.sweepLockNoticeLoadFailed')
    }
  } catch (err) {
    if (!disposed) {
      sweepLockError.value = extractApiErrorMessage(
        err,
        t('admin.crypto.forwarder.sweepLockNoticeLoadFailed')
      )
    }
  } finally {
    if (!disposed) {
      sweepLockNoticeLoading.value = false
    }
  }
}

async function submitSweepLockSave() {
  if (!canSubmitSweepLock.value || !pendingSweepLockPayload) return
  sweepLockSubmitting.value = true
  sweepLockError.value = ''
  let code = sweepLockTotpCode.value
  sweepLockTotpCode.value = ''
  let shouldRefresh = false
  try {
    await reportWalletOperationIntent('forwarder_config_change')
    const result = await updateSweepDestination({
      evm_forwarder: pendingSweepLockPayload,
      totp_code: code,
      risk_phrase: sweepLockRiskPhrase.value.trim(),
      acknowledge_risk: sweepLockAcknowledge.value
    })
    if (!disposed) {
      sweepLockDialogOpen.value = false
      pendingSweepLockPayload = null
      sweepLockRiskPhrase.value = ''
      sweepLockAcknowledge.value = false
      dirty.value = false
      configLoaded.value = false
      configOpen.value = false
      appStore.showSuccess(
        t(result.applied ? 'admin.crypto.forwarder.configSaved' : 'admin.crypto.forwarder.configSavedPending')
      )
      emit('updated')
      shouldRefresh = true
    }
  } catch (err) {
    if (!disposed) {
      sweepLockError.value = extractApiErrorMessage(err, t('admin.crypto.forwarder.configSaveFailed'))
    }
  } finally {
    code = ''
    sweepLockTotpCode.value = ''
    if (!disposed) {
      sweepLockSubmitting.value = false
    }
  }
  if (shouldRefresh && !disposed) {
    await refresh()
  }
}

async function toggleConfigEditor() {
  configOpen.value = !configOpen.value
  if (!configOpen.value) return
  await loadPersistedConfig()
}

function resetDraft() {
  dirty.value = false
  saveError.value = ''
  configLoadError.value = ''
  configLoaded.value = false
  resetTokenInputs()
  configOpen.value = false
}

function buildConfigPayload(): EVMForwarderConfig {
  const hubAddresses: Record<string, string> = {}
  const allowedTokens: Record<string, string[]> = {}
  for (const chain of EVM_FORWARDER_CHAINS) {
    const trimmed = draft.hub_addresses[chain].trim()
    if (trimmed) {
      hubAddresses[chain] = trimmed
    }
    const tokens = dedupeTokenAddresses(draft.allowed_tokens[chain])
    if (tokens.length > 0) {
      allowedTokens[chain] = tokens
    }
  }
  const payload: EVMForwarderConfig = {
    enabled: draft.enabled,
    treasury: draft.treasury.trim(),
    init_code_hash: draft.init_code_hash.trim(),
    hub_addresses: hubAddresses
  }
  if (Object.keys(allowedTokens).length > 0) {
    payload.allowed_tokens = allowedTokens
  }
  if (preservedRetiredHubs.value && preservedRetiredHubs.value.length > 0) {
    payload.retired_hubs = preservedRetiredHubs.value
  }
  if (preservedRetiredTreasuries.value && preservedRetiredTreasuries.value.length > 0) {
    payload.retired_treasuries = preservedRetiredTreasuries.value
  }
  return payload
}

async function requestSaveConfig() {
  if (saving.value || configLoading.value || !configLoaded.value) return
  for (const chain of EVM_FORWARDER_CHAINS) {
    if (tokenInputs[chain].trim() && !addAllowedTokens(chain)) {
      return
    }
  }
  if (!isFormValid.value) return
  saveError.value = ''
  const payload = buildConfigPayload()
  if (!isEnvPinned.value && persistedDestinationLocked.value && protectedForwarderFieldsChanged(payload)) {
    await openSweepLockDialog(payload)
    return
  }
  saving.value = true
  let shouldRefresh = false
  let redirectedToLockDialog = false
  try {
    await reportWalletOperationIntent('forwarder_config_change')
    let applied = true
    const completed = await securityDialog.value?.verify(
      t('admin.crypto.forwarder.configVerifyPrompt'),
      async (verification) => {
        try {
          const result = await updateCryptoConfig({ evm_forwarder: payload }, verification)
          applied = result.applied
        } catch (err) {
          if (isSweepDestinationLockedError(err)) {
            redirectedToLockDialog = true
            persistedDestinationLocked.value = true
            return
          }
          throw err
        }
      }
    )
    if (redirectedToLockDialog && !disposed) {
      saving.value = false
      await openSweepLockDialog(payload)
      return
    }
    if (completed && !disposed) {
      dirty.value = false
      configLoaded.value = false
      configOpen.value = false
      appStore.showSuccess(
        t(applied ? 'admin.crypto.forwarder.configSaved' : 'admin.crypto.forwarder.configSavedPending')
      )
      emit('updated')
      shouldRefresh = true
    }
  } catch (err) {
    if (!disposed) {
      saveError.value = extractApiErrorMessage(err, t('admin.crypto.forwarder.configSaveFailed'))
    }
  } finally {
    saving.value = false
  }
  if (shouldRefresh && !disposed) {
    await refresh()
  }
}

onMounted(() => {
  if (props.autoLoad) {
    void refresh()
  }
})

onUnmounted(() => {
  disposed = true
  if (copyTimer) {
    clearTimeout(copyTimer)
    copyTimer = null
  }
  if (timelockTickTimer) {
    clearInterval(timelockTickTimer)
    timelockTickTimer = null
  }
  abortController?.abort()
  abortController = null
  pendingSweepLockPayload = null
  sweepLockTotpCode.value = ''
  securityDialog.value?.forceClose()
})

defineExpose({ refresh })
</script>

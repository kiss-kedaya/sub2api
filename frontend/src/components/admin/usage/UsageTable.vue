<template>
  <div class="usage-table" :class="flat ? '' : 'card overflow-hidden'">
    <div class="overflow-auto">
      <DataTable
        :columns="layoutColumns"
        :data="data"
        :loading="loading"
        :server-side-sort="serverSideSort"
        :default-sort-key="defaultSortKey"
        :default-sort-order="defaultSortOrder"
        @sort="(key, order) => $emit('sort', key, order)"
      >
        <template #cell-user="{ row }">
          <div class="text-sm">
            <button
              v-if="displayUser(row)?.email && !observer"
              class="font-medium text-primary-600 underline decoration-dashed underline-offset-2 transition-colors [@media(hover:hover)]:hover:text-primary-700 dark:text-primary-400 dark:[@media(hover:hover)]:hover:text-primary-300"
              @click="$emit('userClick', row.user_id, displayUser(row)?.email)"
              :title="t('admin.usage.clickToViewBalance')"
            >
              {{ displayUser(row)?.email }}
            </button>
            <span v-else class="font-medium text-highlighted">{{ displayUser(row)?.email || '-' }}</span>
            <span v-if="displayUser(row)?.deleted_at" class="ml-1 inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30">
              {{ t('admin.usage.userDeletedBadge') }}
            </span>
            <span class="ml-1 tabular-nums text-muted">#{{ row.user_id }}</span>
          </div>
        </template>

        <template #cell-note="{ row }">
          <span
            data-testid="usage-user-note"
            class="block max-w-[220px] whitespace-normal break-words text-xs text-toned"
            :title="row.user_note?.trim() || undefined"
          >
            {{ row.user_note?.trim() || '-' }}
          </span>
        </template>

        <template #cell-user_balance="{ row }">
          <div
            v-if="!observer && hasDisplayUserBalance(row)"
            data-testid="usage-user-balance"
            class="space-y-0.5 tabular-nums"
            :title="t('admin.usage.userBalanceTooltip')"
          >
            <div
              class="text-sm font-medium"
              :class="(displayUserBalance(row) ?? 0) < 0 ? 'text-rose-600 dark:text-rose-400' : 'text-highlighted'"
            >
              {{ formatUserBalance(displayUserBalance(row)!) }}
            </div>
            <div
              v-if="displayUserBonusBalance(row) > 0"
              data-testid="usage-user-bonus-balance"
              class="text-[11px] text-emerald-600 dark:text-emerald-400"
            >
              {{ t('admin.usage.bonusBalanceShort', { amount: formatUserBalance(displayUserBonusBalance(row)) }) }}
            </div>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-api_key="{ row }">
          <span class="text-sm text-highlighted">{{ displayApiKey(row)?.name || '-' }}</span>
        </template>

        <template #cell-account="{ row }">
          <div v-if="displayAccount(row)?.name || row.account_id" class="min-w-0 space-y-0.5">
            <div
              class="truncate text-sm font-medium text-highlighted"
              :title="displayAccount(row)?.name || `#${row.account_id}`"
            >
              {{ displayAccount(row)?.name || `#${row.account_id}` }}
            </div>
            <div
              v-if="!observer && displayAccount(row)?.upstream_host"
              data-testid="usage-upstream-host"
              class="truncate font-mono text-[11px] text-muted"
              :title="`${t('admin.usage.upstreamHostLabel')}: ${displayAccount(row)!.upstream_host}`"
            >
              {{ displayAccount(row)!.upstream_host }}
            </div>
          </div>
          <span
            v-else-if="row.is_self_operated === false && distributedUpstreamLabel"
            data-testid="usage-distributed-upstream"
            class="inline-flex items-center rounded-sm bg-elevated px-1.5 py-0.5 text-xs font-medium text-muted ring-1 ring-inset ring-default"
          >
            {{ distributedUpstreamLabel }}
          </span>
          <span v-else class="text-sm text-dimmed">{{ row.inflight ? t('usage.inflightScheduling') : '-' }}</span>
        </template>

        <template #cell-model="{ row }">
          <div class="space-y-0.5 text-xs">
            <div v-if="row.model_mapping_chain && row.model_mapping_chain.includes('→')" class="space-y-0.5">
              <div v-for="(step, i) in row.model_mapping_chain.split('→')" :key="i"
                   class="wrap-anywhere"
                   :class="i === 0 ? 'font-medium text-highlighted' : 'text-muted'"
                   :style="i > 0 ? `padding-left: ${i * 0.75}rem` : ''">
                <span v-if="i > 0" class="mr-0.5">↳</span>{{ step }}
              </div>
            </div>
            <div v-else-if="row.upstream_model && row.upstream_model !== row.model" class="space-y-0.5">
              <div class="wrap-anywhere font-medium text-highlighted">
                {{ row.model }}
              </div>
              <div class="wrap-anywhere text-muted">
                <span class="mr-0.5">↳</span>{{ row.upstream_model }}
              </div>
            </div>
            <div v-else-if="row.response_model && row.response_model !== row.model" class="space-y-0.5">
              <div class="wrap-anywhere font-medium text-highlighted">
                {{ row.model }}
              </div>
              <div class="wrap-anywhere text-muted" :title="t('usage.responseModel')">
                <span class="mr-0.5">↳</span>{{ row.response_model }}
              </div>
            </div>
            <span v-else-if="row.model?.trim()" class="font-medium text-highlighted">{{ row.model }}</span>
            <span v-else class="text-xs text-dimmed" data-testid="usage-model-fallback">{{ row.inflight ? t('usage.inflightReceiving') : '-' }}</span>
            <div
              v-if="row.upstream_model_mismatch === true && row.upstream_response_model"
              class="wrap-anywhere pl-3 text-[11px]"
              :class="isLikelyModelVariant(row) ? 'text-amber-600 dark:text-amber-400' : 'text-orange-600 dark:text-orange-400'"
              :title="modelAuditTitle(row)"
            >
              <span class="mr-1">↳ {{ t('usage.upstreamResponseModel') }}:</span>{{ row.upstream_response_model }}
              <span
                class="ml-1 inline-flex rounded-sm px-1 py-px text-[10px] font-medium ring-1 ring-inset"
                :class="isLikelyModelVariant(row)
                  ? 'bg-amber-50 text-amber-700 ring-amber-200 dark:bg-amber-500/10 dark:text-amber-300 dark:ring-amber-500/30'
                  : 'bg-orange-50 text-orange-700 ring-orange-200 dark:bg-orange-500/10 dark:text-orange-300 dark:ring-orange-500/30'"
              >
                {{ isLikelyModelVariant(row) ? t('usage.modelVariant') : t('usage.modelMismatch') }}
              </span>
            </div>
          </div>
        </template>

        <template #cell-reasoning_effort="{ row }">
          <div v-if="hasReasoningEffortMapping(row)" data-testid="reasoning-effort-cell" class="space-y-0.5 text-xs">
            <div class="font-medium text-highlighted">
              {{ formatReasoningEffort(row.reasoning_effort) }}
            </div>
            <div class="text-muted">
              <span class="mr-0.5">↳</span>{{ formatReasoningEffort(row.upstream_reasoning_effort) }}
            </div>
          </div>
          <span v-else data-testid="reasoning-effort-cell" class="text-sm text-highlighted">
            {{ formatReasoningEffort(row.reasoning_effort) }}
          </span>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="max-w-[320px] space-y-1 text-xs">
            <div class="flex items-center gap-1 whitespace-nowrap text-toned">
              <span class="shrink-0 whitespace-nowrap font-medium text-muted">{{ t('usage.inbound') }}:</span>
              <span class="max-w-[200px] truncate whitespace-nowrap" :title="row.inbound_endpoint?.trim() || undefined">{{ row.inbound_endpoint?.trim() || '-' }}</span>
            </div>
            <div v-if="showUpstreamEndpoint" class="flex items-center gap-1 whitespace-nowrap text-toned">
              <span class="shrink-0 whitespace-nowrap font-medium text-muted">{{ t('usage.upstream') }}:</span>
              <span class="max-w-[200px] truncate whitespace-nowrap" :title="row.upstream_endpoint?.trim() || undefined">{{ row.upstream_endpoint?.trim() || '-' }}</span>
            </div>
          </div>
        </template>

        <template #cell-group="{ row }">
          <span
            v-if="displayGroup(row)?.name || row.group_id"
            class="inline-flex max-w-[160px] items-center whitespace-nowrap rounded-sm px-2 py-0.5 text-xs font-medium bg-indigo-100 text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200"
            :title="displayGroup(row)?.name || `#${row.group_id}`"
          >
            <span class="truncate whitespace-nowrap">{{ displayGroup(row)?.name || `#${row.group_id}` }}</span>
          </span>
          <span v-else class="text-sm text-dimmed">{{ row.inflight ? t('usage.inflightGroupPending') : '-' }}</span>
        </template>

        <template #cell-stream="{ row }">
          <div class="flex flex-wrap items-center gap-1">
            <span data-testid="request-type-badge" class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium" :class="getRequestTypeBadgeClass(row)">
              {{ getRequestTypeLabel(row) }}
            </span>
            <span
              v-if="row.native_compaction_v2"
              data-testid="native-compaction-badge"
              class="inline-flex items-center rounded-sm bg-teal-100 px-2 py-0.5 text-xs font-medium text-teal-800 dark:bg-teal-900 dark:text-teal-200"
            >
              {{ t('usage.nativeCompactionV2') }}
            </span>
            <span
              v-for="flag in getInlineDiagFlags(row)"
              :key="flag.key"
              data-testid="usage-diag-flag-pill"
              :data-diag-flag="flag.key"
              class="inline-flex items-center rounded-sm px-1.5 py-0.5 text-[10px] font-medium leading-tight"
              :class="diagFlagToneClass(flag.tone)"
            >
              {{ t(flag.i18nKey) }}
            </span>
            <span
              v-if="getOverflowDiagCount(row) > 0"
              data-testid="usage-diag-flag-overflow"
              :title="getOverflowDiagTooltip(row)"
              class="inline-flex cursor-help items-center rounded-sm bg-elevated px-1.5 py-0.5 text-[10px] font-medium leading-tight text-muted ring-1 ring-inset ring-default"
            >
              {{ t('admin.usage.diagFlags.moreFlags', { count: getOverflowDiagCount(row) }) }}
            </span>
            <span
              v-if="hasNotableUpstreamStatus(row)"
              data-testid="usage-upstream-status-pill"
              :title="`${t('admin.usage.diagFlags.upstreamStatus')}: HTTP ${row.upstream_status_code}`"
              class="inline-flex items-center rounded-sm px-1.5 py-0.5 font-mono text-[10px] font-medium leading-tight tabular-nums"
              :class="upstreamStatusBadgeClass(row.upstream_status_code!)"
            >
              HTTP {{ row.upstream_status_code }}
            </span>
            <span
              v-if="hasNotableFailover(row)"
              data-testid="usage-failover-attempts-pill"
              :title="`${t('admin.usage.diagFlags.failoverAttempts')}: ${row.failover_attempts}`"
              class="inline-flex items-center rounded-sm bg-amber-50 px-1.5 py-0.5 font-mono text-[10px] font-medium leading-tight tabular-nums text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30"
            >
              {{ t('admin.usage.diagFlags.failoverBadge', { count: row.failover_attempts }) }}
            </span>
            <span
              v-if="hasNotableStopReason(row)"
              data-testid="usage-stop-reason-pill"
              :title="`${t('admin.usage.diagFlags.stopReason')}: ${row.stop_reason}`"
              class="inline-flex max-w-[120px] items-center truncate rounded-sm bg-elevated px-1.5 py-0.5 font-mono text-[10px] font-medium leading-tight text-toned ring-1 ring-inset ring-default"
            >
              {{ row.stop_reason }}
            </span>
          </div>
        </template>

        <template #cell-billing_mode="{ row }">
          <span class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium" :class="getBillingModeBadgeClass(getDisplayBillingMode(row))">
            {{ getBillingModeLabel(getDisplayBillingMode(row), t) }}
          </span>
        </template>

        <template #cell-tokens="{ row }">
          <!-- 图片生成请求（仅按次计费时显示图片格式） -->
          <div v-if="isImageUsage(row)" class="flex items-center gap-1.5 tabular-nums">
            <svg class="h-4 w-4 text-indigo-500" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z" />
            </svg>
            <span class="font-medium text-highlighted">{{ row.image_count }}{{ t('usage.imageUnit') }}</span>
            <span class="text-dimmed">({{ formatImageBillingSize(row, t) }})</span>
          </div>
          <!-- Token 请求 -->
          <div v-else class="flex items-center gap-1.5 tabular-nums">
            <div class="space-y-1 text-sm">
              <div class="usage-token-values flex flex-wrap items-center gap-2">
                <div class="inline-flex items-center gap-1">
                  <Icon name="arrowDown" size="sm" class="h-3.5 w-3.5 text-emerald-500" />
                  <span class="font-medium text-highlighted">{{ row.input_tokens?.toLocaleString() || 0 }}</span>
                </div>
                <div class="inline-flex items-center gap-1">
                  <Icon name="arrowUp" size="sm" class="h-3.5 w-3.5 text-violet-500" />
                  <span class="font-medium text-highlighted">{{ row.output_tokens?.toLocaleString() || 0 }}</span>
                  <button
                    v-if="canInspectZeroOutput(row)"
                    type="button"
                    data-testid="usage-zero-output-inspect"
                    class="ml-0.5 inline-flex h-4 w-4 items-center justify-center rounded bg-amber-100 text-amber-700 ring-1 ring-inset ring-amber-300/80 transition-colors hover:bg-amber-200 dark:bg-amber-500/20 dark:text-amber-300 dark:ring-amber-500/40 dark:hover:bg-amber-500/30"
                    :title="t('admin.usage.zeroOutputDiag.inspectTooltip')"
                    :aria-label="t('admin.usage.zeroOutputDiag.inspectTooltip')"
                    @click.stop="() => handleInspectZeroOutput(row)"
                  >
                    <svg class="h-3 w-3" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                      <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M21 21l-4.35-4.35m0 0A7.5 7.5 0 104.5 4.5a7.5 7.5 0 0012.15 12.15z" />
                    </svg>
                  </button>
                </div>
              </div>
              <div v-if="row.cache_read_tokens > 0 || row.cache_creation_tokens > 0" class="usage-token-values flex flex-wrap items-center gap-x-2 gap-y-1">
                <div v-if="row.cache_read_tokens > 0" class="inline-flex items-center gap-1.5 whitespace-nowrap">
                  <span class="inline-flex items-center gap-1">
                    <svg class="h-3.5 w-3.5 shrink-0 text-sky-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4" /></svg>
                    <span class="font-medium text-sky-600 dark:text-sky-400">{{ formatCacheTokens(row.cache_read_tokens) }}</span>
                  </span>
                  <span
                    v-if="formatCacheHitRateValue(row)"
                    data-testid="usage-cache-hit-rate-badge"
                    :title="t('usage.cacheHitRate')"
                    class="inline-flex items-center whitespace-nowrap rounded-sm px-1.5 py-px text-[11px] font-medium leading-tight tabular-nums bg-purple-100/80 text-purple-700 ring-1 ring-inset ring-purple-200/80 dark:bg-purple-500/15 dark:text-purple-300 dark:ring-purple-500/30"
                  >{{ t('usage.cacheHitRateBadge', { rate: formatCacheHitRateValue(row) }) }}</span>
                </div>
                <div v-if="row.cache_creation_tokens > 0" class="inline-flex items-center gap-1">
                  <svg class="h-3.5 w-3.5 shrink-0 text-amber-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z" /></svg>
                  <span class="font-medium text-amber-600 dark:text-amber-400">{{ formatCacheTokens(row.cache_creation_tokens) }}</span>
                  <span v-if="row.cache_creation_1h_tokens > 0" class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-orange-100 text-orange-600 ring-1 ring-inset ring-orange-200 dark:bg-orange-500/20 dark:text-orange-400 dark:ring-orange-500/30">1h</span>
                  <span v-if="row.cache_ttl_overridden" :title="t('usage.cacheTtlOverriddenHint')" class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30 cursor-help">R</span>
                </div>
              </div>
              <div v-if="hasImageInputCost(row) && hasImageInputTokens(row)" class="flex items-center gap-2">
                <div class="inline-flex items-center gap-1">
                  <svg class="h-3.5 w-3.5 text-fuchsia-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z" /></svg>
                  <span class="font-medium text-fuchsia-600 dark:text-fuchsia-400">{{ row.image_input_tokens.toLocaleString() }}</span>
                </div>
              </div>
              <div v-if="hasImageOutputTokens(row)" class="flex items-center gap-2">
                <div class="inline-flex items-center gap-1">
                  <svg class="h-3.5 w-3.5 text-pink-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z" /></svg>
                  <span class="font-medium text-pink-600 dark:text-pink-400">{{ row.image_output_tokens.toLocaleString() }}</span>
                </div>
              </div>
            </div>
            <!-- Token Detail Popover (UPopover with sticky-header collision padding + 200ms leave buffer + touch click) -->
            <UPopover
              :open="tokenTooltipVisible && isSameTooltipRow(tokenTooltipData, row)"
              :content="USAGE_POPOVER_CONTENT"
              :ui="TOKEN_POPOVER_UI"
              arrow
              @update:open="(next: boolean) => onTokenPopoverOpenChange(row, next)"
            >
              <div
                class="group relative shrink-0"
                tabindex="0"
                role="button"
                :aria-label="t('usage.tokenDetails')"
                :aria-expanded="tokenTooltipVisible && isSameTooltipRow(tokenTooltipData, row)"
                @mouseenter="scheduleTokenTooltipOpen(row)"
                @mouseleave="scheduleTokenTooltipClose(row)"
                @click.stop
                @keydown.enter.prevent="toggleTokenTooltip(row)"
                @keydown.space.prevent="toggleTokenTooltip(row)"
                @keydown.esc.stop="hideTokenTooltip"
              >
                <div class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-elevated transition-colors group-hover:bg-blue-100 dark:group-hover:bg-blue-900/50">
                  <Icon name="infoCircle" size="xs" class="text-dimmed group-hover:text-blue-500 dark:group-hover:text-blue-400" />
                </div>
              </div>
              <template #content>
                <div
                  v-if="tokenTooltipData"
                  class="usage-token-tooltip max-h-[calc(100dvh-96px)] overflow-y-auto overscroll-contain whitespace-nowrap rounded-lg bg-elevated px-3 py-2.5 text-xs tabular-nums text-default"
                  @mouseenter="cancelTokenTooltipClose"
                  @mouseleave="scheduleTokenTooltipClose(row)"
                >
                  <div class="space-y-1.5">
                    <div>
                      <div class="text-xs font-semibold text-highlighted mb-1">{{ t('usage.tokenDetails') }}</div>
                      <div v-if="tokenTooltipData.input_tokens > 0 && !(hasImageInputCost(tokenTooltipData) && hasImageInputTokens(tokenTooltipData))" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('admin.usage.inputTokens') }}</span>
                        <span class="font-medium text-highlighted">{{ tokenTooltipData.input_tokens.toLocaleString() }}</span>
                      </div>
                      <div v-if="hasImageInputCost(tokenTooltipData) && hasImageInputTokens(tokenTooltipData) && textInputTokens(tokenTooltipData) > 0" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('admin.usage.inputTokens') }}</span>
                        <span class="font-medium text-highlighted">{{ textInputTokens(tokenTooltipData).toLocaleString() }}</span>
                      </div>
                      <div v-if="hasImageInputCost(tokenTooltipData) && hasImageInputTokens(tokenTooltipData)" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('usage.imageInputTokens') }}</span>
                        <span class="font-medium text-fuchsia-600 dark:text-fuchsia-300">{{ tokenTooltipData.image_input_tokens.toLocaleString() }}</span>
                      </div>
                      <div v-if="tokenTooltipData.output_tokens > 0 && !hasImageOutputTokens(tokenTooltipData)" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('admin.usage.outputTokens') }}</span>
                        <span class="font-medium text-highlighted">{{ tokenTooltipData.output_tokens.toLocaleString() }}</span>
                      </div>
                      <div v-if="hasImageOutputTokens(tokenTooltipData) && textOutputTokens(tokenTooltipData) > 0" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('admin.usage.outputTokens') }}</span>
                        <span class="font-medium text-highlighted">{{ textOutputTokens(tokenTooltipData).toLocaleString() }}</span>
                      </div>
                      <div v-if="hasImageOutputTokens(tokenTooltipData)" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('usage.imageOutputTokens') }}</span>
                        <span class="font-medium text-pink-600 dark:text-pink-300">{{ tokenTooltipData.image_output_tokens.toLocaleString() }}</span>
                      </div>
                      <div v-if="tokenTooltipData.cache_creation_tokens > 0">
                        <template v-if="tokenTooltipData.cache_creation_5m_tokens > 0 || tokenTooltipData.cache_creation_1h_tokens > 0">
                          <div v-if="tokenTooltipData.cache_creation_5m_tokens > 0" class="flex items-center justify-between gap-4">
                            <span class="text-muted flex items-center gap-1.5">
                              {{ t('admin.usage.cacheCreation5mTokens') }}
                              <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-amber-500/20 text-amber-600 dark:text-amber-400 ring-1 ring-inset ring-amber-500/30">5m</span>
                            </span>
                            <span class="font-medium text-highlighted">{{ tokenTooltipData.cache_creation_5m_tokens.toLocaleString() }}</span>
                          </div>
                          <div v-if="tokenTooltipData.cache_creation_1h_tokens > 0" class="flex items-center justify-between gap-4">
                            <span class="text-muted flex items-center gap-1.5">
                              {{ t('admin.usage.cacheCreation1hTokens') }}
                              <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-orange-500/20 text-orange-600 dark:text-orange-400 ring-1 ring-inset ring-orange-500/30">1h</span>
                            </span>
                            <span class="font-medium text-highlighted">{{ tokenTooltipData.cache_creation_1h_tokens.toLocaleString() }}</span>
                          </div>
                        </template>
                        <div v-else class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.cacheCreationTokens') }}</span>
                          <span class="font-medium text-highlighted">{{ tokenTooltipData.cache_creation_tokens.toLocaleString() }}</span>
                        </div>
                      </div>
                      <div v-if="tokenTooltipData.cache_ttl_overridden" class="flex items-center justify-between gap-4">
                        <span class="text-muted flex items-center gap-1.5">
                          {{ t('usage.cacheTtlOverriddenLabel') }}
                          <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-500/20 text-rose-600 dark:text-rose-400 ring-1 ring-inset ring-rose-500/30">R-{{ tokenTooltipData.cache_creation_1h_tokens > 0 ? '5m' : '1H' }}</span>
                        </span>
                        <span class="font-medium text-rose-600 dark:text-rose-400">{{ tokenTooltipData.cache_creation_1h_tokens > 0 ? t('usage.cacheTtlOverridden1h') : t('usage.cacheTtlOverridden5m') }}</span>
                      </div>
                      <div v-if="tokenTooltipData.cache_read_tokens > 0" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('admin.usage.cacheReadTokens') }}</span>
                        <span class="font-medium text-highlighted">{{ tokenTooltipData.cache_read_tokens.toLocaleString() }}</span>
                      </div>
                      <div v-if="formatCacheHitRateValue(tokenTooltipData)" data-testid="usage-tooltip-cache-hit-rate" class="flex items-center justify-between gap-4">
                        <span class="text-muted">{{ t('usage.cacheHitRate') }}</span>
                        <span class="font-medium text-purple-600 dark:text-purple-300">{{ formatCacheHitRateValue(tokenTooltipData) }}%</span>
                      </div>
                    </div>
                    <div class="flex items-center justify-between gap-6 border-t border-default pt-1.5">
                      <span class="text-muted">{{ t('usage.totalTokens') }}</span>
                      <span class="font-semibold text-primary">{{ ((tokenTooltipData.input_tokens || 0) + (tokenTooltipData.output_tokens || 0) + (tokenTooltipData.cache_creation_tokens || 0) + (tokenTooltipData.cache_read_tokens || 0)).toLocaleString() }}</span>
                    </div>
                  </div>
                </div>
              </template>
            </UPopover>
          </div>
        </template>

        <template #cell-cost="{ row }">
          <div class="text-sm tabular-nums">
            <div v-if="shouldShowInlineServiceTier(row) || row.long_context_billing_applied || !row.inflight" class="mb-0.5 flex items-center gap-1">
              <span
                v-if="shouldShowInlineServiceTier(row)"
                data-testid="usage-service-tier-badge"
                class="inline-flex items-center gap-1 rounded px-1.5 py-px text-[10px] leading-tight font-medium whitespace-nowrap"
                :class="serviceTierBadgeClass(row.service_tier)"
                :title="t('usage.serviceTier')"
              >{{ getUsageServiceTierLabel(row.service_tier, t) }}</span>
              <span
                v-if="row.long_context_billing_applied"
                data-testid="long-context-billing-marker"
                class="inline-flex items-center rounded px-1 py-px text-[10px] font-semibold leading-tight bg-amber-100 text-amber-700 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/20 dark:text-amber-300 dark:ring-amber-500/30"
              >x2</span>
              <!-- Cost Detail Popover (UPopover with sticky-header collision padding + 200ms leave buffer + touch click) -->
              <UPopover
                v-if="!row.inflight"
                :open="tooltipVisible && isSameTooltipRow(tooltipData, row)"
                :content="USAGE_POPOVER_CONTENT"
                :ui="COST_POPOVER_UI"
                arrow
                @update:open="(next: boolean) => onCostPopoverOpenChange(row, next)"
              >
                <div
                  class="group relative shrink-0"
                  tabindex="0"
                  role="button"
                  :aria-label="t('usage.costDetails')"
                  :aria-expanded="tooltipVisible && isSameTooltipRow(tooltipData, row)"
                  @mouseenter="scheduleTooltipOpen(row)"
                  @mouseleave="scheduleTooltipClose(row)"
                  @click.stop
                  @keydown.enter.prevent="toggleTooltip(row)"
                  @keydown.space.prevent="toggleTooltip(row)"
                  @keydown.esc.stop="hideTooltip"
                >
                  <div class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-elevated transition-colors group-hover:bg-blue-100 dark:group-hover:bg-blue-900/50">
                    <Icon name="infoCircle" size="xs" class="text-dimmed group-hover:text-blue-500 dark:group-hover:text-blue-400" />
                  </div>
                </div>
                <template #content>
                  <div
                    v-if="tooltipData"
                    class="usage-cost-tooltip max-h-[calc(100dvh-96px)] overflow-y-auto overscroll-contain whitespace-nowrap rounded-lg bg-elevated px-3 py-2.5 text-xs tabular-nums text-default"
                    @mouseenter="cancelTooltipClose"
                    @mouseleave="scheduleTooltipClose(row)"
                  >
                    <div class="space-y-1.5">
                      <!-- Cost Breakdown -->
                      <div class="mb-2 border-b border-default pb-1.5">
                        <div data-testid="usage-cost-details-title" class="text-xs font-semibold text-highlighted mb-1">{{ tooltipStandardCosts ? t('usage.costDetailsStandard') : t('usage.costDetails') }}</div>
                        <div v-if="tooltipCosts.input_cost > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.inputCost') }}</span>
                          <span class="font-medium text-highlighted">${{ tooltipCosts.input_cost.toFixed(8) }}</span>
                        </div>
                        <div v-if="hasImageInputCost(tooltipData)" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('usage.imageInputCost') }}</span>
                          <span class="font-medium text-fuchsia-600 dark:text-fuchsia-300">${{ tooltipData.image_input_cost.toFixed(8) }}</span>
                        </div>
                        <div v-if="tooltipCosts.output_cost > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.outputCost') }}</span>
                          <span class="font-medium text-highlighted">${{ tooltipCosts.output_cost.toFixed(8) }}</span>
                        </div>
                        <div v-if="hasImageOutputCost(tooltipData)" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('usage.imageOutputCost') }}</span>
                          <span class="font-medium text-pink-600 dark:text-pink-300">${{ tooltipData.image_output_cost.toFixed(8) }}</span>
                        </div>
                        <template v-if="!isImageUsage(tooltipData) && (!tooltipData.billing_mode || tooltipData.billing_mode === BILLING_MODE_TOKEN)">
                          <div v-if="textInputTokens(tooltipData) > 0" class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.inputTokenPrice') }}</span>
                            <span class="font-medium text-sky-600 dark:text-sky-300">{{ formatTokenPricePerMillion(tooltipCosts.input_cost, textInputTokens(tooltipData)) }} {{ t('usage.perMillionTokens') }}</span>
                          </div>
                          <div v-if="hasImageInputCost(tooltipData) && hasImageInputTokens(tooltipData)" class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageInputTokenPrice') }}</span>
                            <span class="font-medium text-fuchsia-600 dark:text-fuchsia-300">{{ formatTokenPricePerMillion(tooltipData.image_input_cost ?? 0, Math.min(tooltipData.image_input_tokens, tooltipData.input_tokens || tooltipData.image_input_tokens)) }} {{ t('usage.perMillionTokens') }}</span>
                          </div>
                          <div v-if="tooltipCosts.output_cost > 0 && textOutputTokens(tooltipData) > 0" class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.outputTokenPrice') }}</span>
                            <span class="font-medium text-violet-600 dark:text-violet-300">{{ formatTokenPricePerMillion(tooltipCosts.output_cost, textOutputTokens(tooltipData)) }} {{ t('usage.perMillionTokens') }}</span>
                          </div>
                          <div v-if="hasImageOutputTokens(tooltipData)" class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageOutputTokenPrice') }}</span>
                            <span class="font-medium text-pink-600 dark:text-pink-300">{{ formatTokenPricePerMillion(tooltipData.image_output_cost ?? 0, tooltipData.image_output_tokens) }} {{ t('usage.perMillionTokens') }}</span>
                          </div>
                        </template>
                        <template v-else-if="isImageUsage(tooltipData)">
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageCount') }}</span>
                            <span class="font-medium text-highlighted">{{ tooltipData.image_count }}{{ t('usage.imageUnit') }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageBillingSize') }}</span>
                            <span class="font-medium text-highlighted">{{ formatImageBillingSize(tooltipData, t) }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageSizeSource') }}</span>
                            <span class="font-medium text-highlighted">{{ formatImageSizeSource(tooltipData, t) }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageInputSize') }}</span>
                            <span class="font-medium text-highlighted">{{ formatImageInputSize(tooltipData, t) }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageOutputSize') }}</span>
                            <span class="font-medium text-highlighted">{{ formatImageOutputSize(tooltipData, t) }}</span>
                          </div>
                          <div v-if="formatImageSizeBreakdown(tooltipData)" class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageSizeBreakdown') }}</span>
                            <span class="font-medium text-highlighted">{{ formatImageSizeBreakdown(tooltipData) }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageUnitPrice') }}</span>
                            <span class="font-medium text-sky-600 dark:text-sky-300">${{ imageUnitPrice(tooltipData).toFixed(8) }}</span>
                          </div>
                          <div class="flex items-center justify-between gap-4">
                            <span class="text-muted">{{ t('usage.imageTotalPrice') }}</span>
                            <span class="font-medium text-highlighted">${{ tooltipData.total_cost?.toFixed(8) || '0.00000000' }}</span>
                          </div>
                        </template>
                        <div v-else class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('usage.unitPrice') }}</span>
                          <span class="font-medium text-sky-600 dark:text-sky-300">${{ tooltipData.total_cost?.toFixed(8) || '0.00000000' }}</span>
                        </div>
                        <div v-if="tooltipCosts.cache_creation_cost > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.cacheCreationCost') }}</span>
                          <span class="font-medium text-highlighted">${{ tooltipCosts.cache_creation_cost.toFixed(8) }}</span>
                        </div>
                        <div v-if="tooltipCosts.cache_read_cost > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.cacheReadCost') }}</span>
                          <span class="font-medium text-highlighted">${{ tooltipCosts.cache_read_cost.toFixed(8) }}</span>
                        </div>
                      </div>
                      <!-- Rate and Summary -->
                      <div class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.serviceTier') }}</span>
                        <span class="font-semibold text-cyan-700 dark:text-cyan-300">{{ getUsageServiceTierLabel(tooltipData.service_tier, t) }}</span>
                      </div>
                      <div v-if="tooltipTierPricing" data-testid="usage-tier-multiplier" class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.serviceTierMultiplier') }}</span>
                        <span class="font-semibold text-cyan-700 dark:text-cyan-300">{{ tierX(tooltipTierPricing.tierMultiplier) }}</span>
                      </div>
                      <div v-if="isIndependentToolUsage(tooltipData)" data-testid="fixed-tool-billing" class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.toolBilling') }}</span>
                        <span class="font-semibold text-primary">{{ t('usage.fixedPerCall') }}</span>
                      </div>
                      <div v-else-if="tooltipTierPricing" class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.groupRate') }}</span>
                        <span class="font-semibold text-primary">{{ tierX(tooltipTierPricing.groupRate) }}</span>
                      </div>
                      <div v-else class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.rate') }}</span>
                        <span class="font-semibold text-primary">{{ formatMultiplier(tooltipData.rate_multiplier || 1) }}x</span>
                      </div>
                      <div v-if="tooltipTierPricing" data-testid="usage-combined-multiplier" class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.combinedRate') }}</span>
                        <span class="font-semibold text-primary">{{ tierX(tooltipTierPricing.combinedRate) }}</span>
                      </div>
                      <div v-if="tooltipTierPricing" data-testid="usage-standard-price" class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.originalStandard') }}</span>
                        <span class="font-medium text-highlighted">${{ tooltipTierPricing.standardPrice.toFixed(8) }}</span>
                      </div>
                      <div v-else class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.original') }}</span>
                        <span class="font-medium text-highlighted">${{ tooltipData.total_cost?.toFixed(8) || '0.00000000' }}</span>
                      </div>
                      <div class="flex items-center justify-between gap-6">
                        <span class="text-muted">{{ t('usage.userBilled') }}</span>
                        <span class="font-semibold text-emerald-600 dark:text-green-400">${{ tooltipData.actual_cost?.toFixed(8) || '0.00000000' }}</span>
                      </div>
                      <div
                        v-if="ownerCostLabel && typeof tooltipData.owner_cost === 'number'"
                        class="border-t border-default pt-1.5"
                        data-testid="usage-tooltip-owner-cost"
                      >
                        <div class="flex items-center justify-between gap-6">
                          <span class="text-muted">{{ ownerCostLabel }}</span>
                          <span class="font-semibold text-orange-500 dark:text-orange-400">${{ tooltipData.owner_cost.toFixed(8) }}</span>
                        </div>
                        <div
                          v-if="hasSelfOperatedOwnerCostMismatch(tooltipData)"
                          data-testid="usage-tooltip-owner-cost-hint"
                          class="mt-0.5 text-[10px] leading-tight text-dimmed"
                        >
                          {{ t('usage.ownerCostStatsPricingHint') }}
                        </div>
                      </div>
                      <template v-if="showAccountBilling">
                        <div v-if="tooltipTierPricing" data-testid="usage-upstream-cost" class="border-t border-default pt-1.5">
                          <div class="flex items-center justify-between gap-6">
                            <span class="text-muted">{{ t('usage.upstreamCost') }}</span>
                            <span class="font-medium text-highlighted">${{ tooltipData.total_cost?.toFixed(8) || '0.00000000' }}</span>
                          </div>
                          <div class="mt-0.5 text-[10px] leading-tight text-dimmed">{{ t('usage.upstreamCostHint') }}</div>
                        </div>
                        <div
                          v-if="hasDistinctAccountStatsBase(tooltipData)"
                          data-testid="usage-account-stats-base"
                          :class="tooltipTierPricing ? '' : 'border-t border-default pt-1.5'"
                        >
                          <div class="flex items-center justify-between gap-6">
                            <span class="text-muted">{{ t('usage.accountStatsBase') }}</span>
                            <span class="font-medium text-highlighted">${{ tooltipData.account_stats_cost!.toFixed(8) }}</span>
                          </div>
                          <div class="mt-0.5 text-[10px] leading-tight text-dimmed">{{ t('usage.accountStatsBaseHint') }}</div>
                        </div>
                        <div class="flex items-center justify-between gap-6" :class="tooltipTierPricing || hasDistinctAccountStatsBase(tooltipData) ? '' : 'border-t border-default pt-1.5'">
                          <span class="text-muted">{{ t('usage.accountMultiplier') }}</span>
                          <span class="font-semibold text-primary">{{ formatMultiplier(tooltipData.account_rate_multiplier ?? 1) }}x</span>
                        </div>
                        <div class="flex items-center justify-between gap-6">
                          <span class="text-muted">{{ t('usage.accountBilled') }}</span>
                          <span class="font-semibold text-emerald-600 dark:text-green-400">
                            ${{ accountBilled({
                              total_cost: tooltipData.total_cost,
                              account_stats_cost: tooltipData.account_stats_cost,
                              account_rate_multiplier: tooltipData.account_rate_multiplier,
                            }).toFixed(8) }}
                          </span>
                        </div>
                      </template>
                      <div
                        v-if="hasDiagnosticMetadata(tooltipData)"
                        data-testid="usage-tooltip-diag-metadata"
                        class="space-y-1 border-t border-default pt-1.5"
                      >
                        <div class="text-xs font-semibold text-highlighted">{{ t('admin.usage.diagFlags.sectionTitle') }}</div>
                        <div v-if="tooltipData.upstream_status_code != null && tooltipData.upstream_status_code > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.diagFlags.upstreamStatus') }}</span>
                          <span class="font-mono font-medium text-highlighted">HTTP {{ tooltipData.upstream_status_code }}</span>
                        </div>
                        <div v-if="tooltipData.stop_reason" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.diagFlags.stopReason') }}</span>
                          <span class="font-mono font-medium text-highlighted">{{ tooltipData.stop_reason }}</span>
                        </div>
                        <div v-if="tooltipData.failover_attempts != null && tooltipData.failover_attempts > 0" class="flex items-center justify-between gap-4">
                          <span class="text-muted">{{ t('admin.usage.diagFlags.failoverAttempts') }}</span>
                          <span class="font-mono font-medium text-highlighted">{{ tooltipData.failover_attempts }}</span>
                        </div>
                        <div v-if="getUsageDiagFlags(tooltipData).length > 0" class="flex flex-wrap gap-1 pt-0.5">
                          <span
                            v-for="flag in getUsageDiagFlags(tooltipData)"
                            :key="flag.key"
                            class="inline-flex items-center rounded-sm px-1.5 py-0.5 text-[10px] font-medium leading-tight"
                            :class="diagFlagToneClass(flag.tone)"
                          >
                            {{ t(flag.i18nKey) }}
                          </span>
                        </div>
                      </div>
                    </div>
                  </div>
                </template>
              </UPopover>
            </div>
            <div class="flex items-center gap-1.5">
              <span
                v-if="row.inflight"
                class="inline-flex items-center rounded-sm px-1.5 py-px text-[11px] font-semibold leading-tight bg-amber-100 text-amber-700 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/20 dark:text-amber-300 dark:ring-amber-500/30"
                :title="(row.actual_cost ?? 0) > 0 ? t('usage.inflightReservedHint') : t('usage.inflightRunningHint')"
              >{{ t('usage.inflightRunning') }}</span>
              <span v-if="!row.inflight || (row.actual_cost ?? 0) > 0" class="inline-flex items-baseline gap-1 whitespace-nowrap">
                <span class="text-[11px] text-dimmed">{{ t('usage.actualCost') }}</span>
                <span class="font-semibold text-emerald-600 dark:text-emerald-400">${{ row.actual_cost?.toFixed(8) || '0.00000000' }}</span>
              </span>
              <div
                v-if="row.inflight"
                class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-amber-100 dark:bg-amber-500/20"
                :title="t('usage.inflightReservedHint')"
                :aria-label="t('usage.inflightReservedHint')"
              >
                <Icon name="infoCircle" size="xs" class="text-amber-600 dark:text-amber-300" />
              </div>
            </div>
            <div
              v-if="showOriginalCostSubline(row)"
              data-testid="usage-inline-original-cost"
              class="mt-0.5 flex items-baseline gap-1 whitespace-nowrap text-[11px] text-dimmed"
            >
              <span>{{ t('usage.standardCost') }}</span>
              <span>${{ getInlineOriginalCost(row)!.toFixed(8) }}</span>
            </div>
            <div v-if="showAccountBilling && row.account_rate_multiplier != null" class="mt-0.5 text-[11px] text-orange-500 dark:text-orange-400">
              A ${{ accountBilled(row).toFixed(8) }}
            </div>
            <div
              v-if="ownerCostLabel && typeof row.owner_cost === 'number'"
              class="mt-0.5 text-[11px] text-orange-500 dark:text-orange-400"
              data-testid="usage-owner-cost"
            >
              {{ ownerCostLabel }} ${{ row.owner_cost.toFixed(8) }}
            </div>
          </div>
        </template>

        <!-- 合并首字/总耗时的健康度列：左侧色条上端随首字档、下端随总耗时档，中段(40%-60%)短渐变过渡，便于纵向扫视整体健康状况 -->
        <template #cell-latency="{ row }">
          <div class="flex items-stretch gap-2">
            <span
              class="w-1 shrink-0 rounded-full"
              :class="row.first_token_ms != null
                ? ['bg-linear-to-b/srgb from-40% to-60%', LATENCY_BAR_FROM_CLASSES[firstTokenSeverity(row.first_token_ms)], LATENCY_BAR_TO_CLASSES[durationSeverity(displayDuration(row) ?? 0)]]
                : LATENCY_BAR_CLASSES[durationSeverity(displayDuration(row) ?? 0)]"
              aria-hidden="true"
            ></span>
            <div class="grid grid-cols-[max-content_max-content] items-baseline gap-x-2 gap-y-0.5 text-xs">
              <span class="text-muted">{{ t('usage.latencyFirstToken') }}</span>
              <span v-if="row.first_token_ms != null" class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[firstTokenSeverity(row.first_token_ms)]">{{ formatDuration(row.first_token_ms) }}</span>
              <span v-else class="text-muted">-</span>
              <span class="text-muted">{{ row.inflight ? t('usage.inflightElapsed') : t('usage.latencyDuration') }}</span>
              <span class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[durationSeverity(displayDuration(row) ?? 0)]">{{ formatDuration(displayDuration(row)) }}</span>
              <span class="text-muted">{{ t('usage.outputRate') }}</span>
              <span
                class="font-medium tabular-nums text-violet-600 dark:text-violet-400"
                :title="t('usage.outputRateHint')"
              >
                {{ formatOutputRate(row.output_tokens, row.first_token_ms, displayDuration(row)) }}
              </span>
            </div>
          </div>
        </template>

        <template #cell-created_at="{ value }">
          <span class="text-sm tabular-nums text-muted">{{ formatDateTime(value) }}</span>
        </template>

        <template #cell-request_id="{ row }">
          <div v-if="requestIdEntries(row).length > 0" class="flex max-w-[200px] flex-col gap-0.5">
            <div v-for="entry in requestIdEntries(row)" :key="entry.key" class="flex items-center gap-1">
              <span
                v-if="entry.badge"
                class="shrink-0 rounded-sm bg-elevated px-1 py-px font-mono text-[10px] font-medium leading-tight text-muted"
                :title="entry.headerName"
              >{{ entry.badge }}</span>
              <button
                type="button"
                class="min-w-0 truncate font-mono text-xs text-muted hover:underline"
                :data-testid="entry.testId"
                :title="`${entry.headerName}: ${entry.value} (${t('common.search')})`"
                @click="emit('requestIdClick', entry.value)"
              >
                {{ entry.value }}
              </button>
              <button
                type="button"
                class="shrink-0 rounded-sm p-0.5 max-sm:p-2.5 text-dimmed transition-colors [@media(hover:hover)]:hover:bg-elevated [@media(hover:hover)]:hover:text-default"
                :class="copiedRequestId === entry.value ? 'text-green-500 hover:text-green-500' : ''"
                :title="copiedRequestId === entry.value ? t('keys.copied') : t('keys.copyToClipboard')"
                @click="copyRequestId(entry.value)"
              >
                <Icon :name="copiedRequestId === entry.value ? 'check' : 'copy'" size="sm" class="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-response_msg_id="{ row }">
          <div v-if="row.response_msg_id" class="flex max-w-[180px] items-center gap-1.5">
            <button
              type="button"
              data-testid="usage-response-msg-id"
              class="truncate font-mono text-xs text-muted hover:underline"
              :title="t('common.search') + ': ' + row.response_msg_id"
              @click="emit('requestIdClick', row.response_msg_id)"
            >
              {{ row.response_msg_id }}
            </button>
            <button
              type="button"
              class="shrink-0 rounded-sm p-0.5 max-sm:p-2.5 text-dimmed transition-colors [@media(hover:hover)]:hover:bg-elevated [@media(hover:hover)]:hover:text-default"
              :class="copiedRequestId === row.response_msg_id ? 'text-green-500 hover:text-green-500' : ''"
              :title="copiedRequestId === row.response_msg_id ? t('keys.copied') : t('keys.copyToClipboard')"
              @click="copyResponseMsgId(row.response_msg_id)"
            >
              <Icon :name="copiedRequestId === row.response_msg_id ? 'check' : 'copy'" size="sm" class="h-3.5 w-3.5" />
            </button>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-upstream_request_id="{ row }">
          <div v-if="row.upstream_request_id" class="flex max-w-[160px] items-center gap-1.5">
            <button type="button" class="truncate font-mono text-xs text-muted hover:underline" :title="t('common.search') + ': ' + row.upstream_request_id" @click="emit('requestIdClick', row.upstream_request_id)">
              {{ row.upstream_request_id }}
            </button>
            <button
              type="button"
              class="shrink-0 rounded-sm p-0.5 max-sm:p-2.5 text-dimmed transition-colors [@media(hover:hover)]:hover:bg-elevated [@media(hover:hover)]:hover:text-default"
              :class="copiedRequestId === row.upstream_request_id ? 'text-green-500 hover:text-green-500' : ''"
              :title="copiedRequestId === row.upstream_request_id ? t('keys.copied') : t('keys.copyToClipboard')"
              @click="copyUpstreamRequestId(row.upstream_request_id)"
            >
              <Icon :name="copiedRequestId === row.upstream_request_id ? 'check' : 'copy'" size="sm" class="h-3.5 w-3.5" />
            </button>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-user_agent="{ row }">
          <span v-if="row.user_agent" class="text-sm text-muted block max-w-[320px] truncate" :title="row.user_agent">{{ formatUserAgent(row.user_agent) }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-ip_address="{ row }">
          <div v-if="row.ip_address">
            <span class="text-sm font-mono tabular-nums text-muted">{{ row.ip_address }}</span>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #empty><EmptyState :message="t('usage.noRecords')" /></template>
      </DataTable>
    </div>
  </div>

</template>

<script lang="ts">
const TOKEN_POPOVER_UI = { content: 'z-50 p-0 max-w-[min(24rem,calc(100vw-32px))]' } as const
const COST_POPOVER_UI = { content: 'z-50 p-0 max-w-[min(26rem,calc(100vw-32px))]' } as const

let fineHoverMediaQuery: MediaQueryList | undefined

const isFineHoverDevice = (): boolean => {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return true
  if (fineHoverMediaQuery === undefined) {
    fineHoverMediaQuery = window.matchMedia('(hover: hover) and (pointer: fine)')
  }
  return fineHoverMediaQuery.matches
}
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AdminUsageLog } from '@/types'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { formatDateTime, formatReasoningEffort, reasoningEffortValuesEqual } from '@/utils/format'
import { formatCacheHitRateValue, formatCacheTokens, formatMultiplier, formatMultiplierCompact } from '@/utils/formatters'
import { formatTokenPricePerMillion } from '@/utils/usagePricing'
import {
  getUsageServiceTierLabel,
  getUsageStandardCostParts,
  getUsageTierPricing,
  normalizeUsageServiceTier,
  type UsageCostParts,
} from '@/utils/usageServiceTier'
import { resolveUsageRequestType } from '@/utils/usageRequestType'
import {
  DIAG_FLAG,
  decodeUsageDiagFlags,
  diagFlagToneClass,
  type UsageDiagFlagMeta,
} from '@/utils/zeroOutputBilling'
import {
  LATENCY_BAR_CLASSES,
  LATENCY_BAR_FROM_CLASSES,
  LATENCY_BAR_TO_CLASSES,
  LATENCY_TEXT_CLASSES,
  durationSeverity,
  firstTokenSeverity,
} from '@/utils/latencyHealth'
import {
  BILLING_MODE_TOKEN,
  getBillingModeLabel,
  getBillingModeBadgeClass,
  isImageUsage,
  getDisplayBillingMode,
  imageUnitPrice,
} from '@/utils/billingMode'
import {
  formatImageBillingSize,
  formatImageInputSize,
  formatImageOutputSize,
  formatImageSizeBreakdown,
  formatImageSizeSource,
  hasImageOutputTokens,
  textOutputTokens,
  hasImageOutputCost,
  hasImageInputTokens,
  textInputTokens,
  hasImageInputCost,
} from '@/utils/imageUsage'

/** Compute the account-billed cost for display: (account_stats_cost ?? total_cost) * rate_multiplier */
function accountBilled(row: { total_cost?: number | null; account_stats_cost?: number | null; account_rate_multiplier?: number | null }): number {
  const base = row.account_stats_cost != null ? row.account_stats_cost : (row.total_cost ?? 0)
  const result = base * (row.account_rate_multiplier ?? 1)
  return Number.isNaN(result) ? 0 : result
}

function isZeroOutputWaivedRow(row: AdminUsageLog | null): boolean {
  if (!row) return false
  return ((row.diag_flags ?? 0) & DIAG_FLAG.ZERO_OUTPUT_WAIVED) !== 0
}

function hasDistinctAccountStatsBase(row: AdminUsageLog | null): boolean {
  if (!row || row.account_stats_cost == null) return false
  if ((row.total_cost ?? 0) <= 0 || isZeroOutputWaivedRow(row) || isIndependentToolUsage(row)) {
    return false
  }
  return Math.abs(row.account_stats_cost - (row.total_cost ?? 0)) > 1e-12
}

function hasSelfOperatedOwnerCostMismatch(row: AdminUsageLog | null): boolean {
  if (!row || !row.is_self_operated || typeof row.owner_cost !== 'number' || row.account_rate_multiplier == null) {
    return false
  }
  if ((row.total_cost ?? 0) <= 0 || isZeroOutputWaivedRow(row) || isIndependentToolUsage(row)) {
    return false
  }
  const expectedFromTotal = (row.total_cost ?? 0) * row.account_rate_multiplier
  return Math.abs(row.owner_cost - expectedFromTotal) > 1e-7
}

function isIndependentToolUsage(row: AdminUsageLog | null): boolean {
  if (!row) return false
  const endpoint = row.inbound_endpoint?.trim() || row.upstream_endpoint?.trim()
  return (endpoint === '/v1/tools/search' || endpoint === '/v1/tools/fetch') &&
    row.rate_multiplier === 1 &&
    row.input_tokens === 0 && row.output_tokens === 0 &&
    row.cache_creation_tokens === 0 && row.cache_read_tokens === 0
}

function shouldShowInlineServiceTier(row: AdminUsageLog): boolean {
  if (isIndependentToolUsage(row)) return false
  if (row.inflight && !normalizeUsageServiceTier(row.service_tier)) return false
  if (isImageUsage(row) && !normalizeUsageServiceTier(row.service_tier)) return false
  return true
}

function serviceTierBadgeClass(serviceTier?: string | null): string {
  const tier = normalizeUsageServiceTier(serviceTier)
  if (tier === 'priority') {
    return 'bg-sky-50 text-sky-700 ring-1 ring-inset ring-sky-200/80 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30'
  }
  if (tier === 'ultrafast') {
    return 'bg-violet-50 text-violet-700 ring-1 ring-inset ring-violet-200/80 dark:bg-violet-500/15 dark:text-violet-300 dark:ring-violet-500/30'
  }
  if (tier === 'flex') {
    return 'bg-emerald-50 text-emerald-700 ring-1 ring-inset ring-emerald-200/80 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30'
  }
  return 'bg-elevated text-toned ring-1 ring-inset ring-default'
}

// Fast / UltraFast rows use standardPrice so user views never leak upstream tier prices.
function getInlineOriginalCost(row: AdminUsageLog): number | null {
  if (row.inflight || isIndependentToolUsage(row)) return null
  const tierPricing = getUsageTierPricing(row)
  if (tierPricing) return tierPricing.standardPrice
  if (typeof row.total_cost === 'number' && Number.isFinite(row.total_cost)) {
    return row.total_cost
  }
  return null
}

function showOriginalCostSubline(row: AdminUsageLog): boolean {
  const original = getInlineOriginalCost(row)
  if (original === null) return false
  const actual = typeof row.actual_cost === 'number' && Number.isFinite(row.actual_cost) ? row.actual_cost : 0
  return Math.abs(original - actual) >= 1e-8
}

function isExcludedZeroOutputRow(row: AdminUsageLog): boolean {
  const model = (row.model ?? '').trim().toLowerCase()
  if (
    model.startsWith('deepseek-tools-') ||
    model.includes('embedding') ||
    model.includes('rerank') ||
    model.startsWith('whisper') ||
    model.startsWith('tts-') ||
    model.includes('-tts') ||
    model.includes('-asr') ||
    model.includes('-ocr') ||
    model.startsWith('gpt-image') ||
    model.startsWith('dall-e') ||
    model.startsWith('imagen') ||
    model.startsWith('sora') ||
    model.startsWith('veo') ||
    model.startsWith('kling') ||
    model.startsWith('cogvideo')
  ) {
    return true
  }
  const endpoints = [row.inbound_endpoint, row.upstream_endpoint]
  for (const raw of endpoints) {
    const lower = (raw ?? '').trim().toLowerCase()
    if (
      lower.includes('/embeddings') ||
      lower.includes(':counttokens') ||
      lower.includes(':embedcontent') ||
      lower.includes(':batchembedcontents') ||
      lower.includes('/count_tokens')
    ) {
      return true
    }
  }
  return false
}

const ZERO_OUTPUT_DIAG_INSPECT_MASK =
  DIAG_FLAG.ZERO_OUTPUT_WAIVED |
  DIAG_FLAG.CLIENT_DISCONNECT |
  DIAG_FLAG.STREAM_TRUNCATED |
  DIAG_FLAG.POLICY_REFUSAL |
  DIAG_FLAG.CANCEL_GUARD_TRIGGERED

const getUsageDiagFlags = (row: AdminUsageLog): UsageDiagFlagMeta[] =>
  decodeUsageDiagFlags(row.diag_flags)

const getInlineDiagFlags = (row: AdminUsageLog): UsageDiagFlagMeta[] =>
  getUsageDiagFlags(row).slice(0, 3)

const getOverflowDiagCount = (row: AdminUsageLog): number =>
  Math.max(0, getUsageDiagFlags(row).length - 3)

const getOverflowDiagTooltip = (row: AdminUsageLog): string =>
  getUsageDiagFlags(row).map((flag) => t(flag.i18nKey)).join(' · ')

const hasNotableUpstreamStatus = (row: AdminUsageLog): boolean =>
  typeof row.upstream_status_code === 'number' &&
  row.upstream_status_code > 0 &&
  row.upstream_status_code !== 200

const upstreamStatusBadgeClass = (code: number): string => {
  if (code >= 500) {
    return 'bg-rose-50 text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30'
  }
  if (code >= 400) {
    return 'bg-amber-50 text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30'
  }
  return 'bg-elevated text-toned ring-1 ring-inset ring-default'
}

const hasNotableFailover = (row: AdminUsageLog): boolean =>
  typeof row.failover_attempts === 'number' && row.failover_attempts > 0

const hasNotableStopReason = (row: AdminUsageLog): boolean =>
  typeof row.stop_reason === 'string' && row.stop_reason.trim().length > 0

const hasDiagnosticMetadata = (row: AdminUsageLog): boolean =>
  getUsageDiagFlags(row).length > 0 ||
  (typeof row.upstream_status_code === 'number' && row.upstream_status_code > 0) ||
  hasNotableFailover(row) ||
  hasNotableStopReason(row)

const canInspectZeroOutput = (row: AdminUsageLog): boolean => {
  if (!props.allowZeroOutputDiagnostic || props.observer) return false
  if (row.inflight || !(row.id > 0)) return false
  if ((row.output_tokens ?? 0) !== 0) return false
  const hasDiagnosticSignal =
    (row.actual_cost ?? 0) > 0 ||
    ((row.diag_flags ?? 0) & ZERO_OUTPUT_DIAG_INSPECT_MASK) !== 0 ||
    row.request_type === 'upstream_zero_output'
  if (!hasDiagnosticSignal) return false
  if (isImageUsage(row) || isIndependentToolUsage(row)) return false
  if (getDisplayBillingMode(row) !== BILLING_MODE_TOKEN) return false
  if ((row.image_count ?? 0) > 0 || (row.image_output_tokens ?? 0) > 0) return false
  return !isExcludedZeroOutputRow(row)
}

const handleInspectZeroOutput = (row: AdminUsageLog) => {
  emit('inspectZeroOutput', row)
}

interface Props {
  data: AdminUsageLog[]
  loading?: boolean
  columns: Column[]
  serverSideSort?: boolean
  defaultSortKey?: string
  defaultSortOrder?: 'asc' | 'desc'
  showAccountBilling?: boolean
  showUpstreamEndpoint?: boolean
  /** 嵌入统一卡片内使用：去掉自身卡片外观 */
  flat?: boolean
  observer?: boolean
  /** 分站后台：行内 owner_cost 的标签（空=不显示），由调用方传入，共享表格不带分站文案 */
  ownerCostLabel?: string
  /** 分站后台：分销通道（非自营）上游列中性占位标签，不泄漏主站上游信息 */
  distributedUpstreamLabel?: string
  /** 仅主站超管用量页开启：允许点击查看 0 输出计费请求的上游原始响应诊断 */
  allowZeroOutputDiagnostic?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  loading: false,
  serverSideSort: false,
  defaultSortKey: '',
  defaultSortOrder: 'asc',
  showAccountBilling: true,
  showUpstreamEndpoint: true,
  flat: false,
  observer: false,
  ownerCostLabel: '',
  distributedUpstreamLabel: '',
  allowZeroOutputDiagnostic: false
})
const emit = defineEmits<{
  requestIdClick: [requestID: string]
  userClick: [userID: number, email?: string]
  sort: [key: string, order: 'asc' | 'desc']
  inspectZeroOutput: [row: AdminUsageLog]
}>()
const { t } = useI18n()
const displayUser = (row: AdminUsageLog) => row.user ?? row.user_summary
const displayApiKey = (row: AdminUsageLog) => row.api_key ?? row.api_key_summary
const displayGroup = (row: AdminUsageLog) => row.group ?? row.group_summary
const displayAccount = (row: AdminUsageLog) => row.account ?? row.account_summary
const displayUserBalance = (row: AdminUsageLog): number | null => {
  const val = displayUser(row)?.balance
  return typeof val === 'number' && Number.isFinite(val) ? val : null
}
const hasDisplayUserBalance = (row: AdminUsageLog): boolean => displayUserBalance(row) !== null
const displayUserBonusBalance = (row: AdminUsageLog): number => {
  const val = row.user_summary?.bonus_balance
  return typeof val === 'number' && Number.isFinite(val) && val > 0 ? val : 0
}
const formatUserBalance = (value: number): string => {
  const abs = Math.abs(value)
  const sign = value < 0 ? '-' : ''
  if (abs === 0 || abs >= 0.01) return `${sign}$${abs.toFixed(2)}`
  return `${sign}$${abs.toFixed(4)}`
}
const displayDuration = (row: { duration_ms?: number | null }) => row.duration_ms
const copiedRequestId = ref<string | null>(null)
const showAccountBilling = props.showAccountBilling
const showUpstreamEndpoint = props.showUpstreamEndpoint

const wrappingColumns = new Set(['user', 'note', 'api_key', 'account', 'model', 'endpoint', 'group'])
const layoutColumns = computed(() => props.columns.map(column => ({
  ...column,
  class: [column.class, wrappingColumns.has(column.key) ? 'usage-text-column' : '', column.key === 'created_at' ? 'usage-date-column' : ''].filter(Boolean).join(' '),
})))

const hasReasoningEffortMapping = (row: AdminUsageLog): boolean => {
  const requested = row.reasoning_effort?.trim() || ''
  const forwarded = row.upstream_reasoning_effort?.trim() || ''
  return requested !== '' && forwarded !== '' && !reasoningEffortValuesEqual(requested, forwarded)
}

const sentUpstreamModel = (row: AdminUsageLog): string => row.upstream_model?.trim() || row.model?.trim() || ''

const normalizeModelVariant = (model: string): string => model
  .trim()
  .toLowerCase()
  .replace(/-latest$/, '')
  .replace(/-\d{4}-\d{2}-\d{2}$/, '')
  .replace(/-\d{8}$/, '')

const isLikelyModelVariant = (row: AdminUsageLog): boolean => {
  const sent = sentUpstreamModel(row)
  const response = row.upstream_response_model?.trim() || ''
  return sent !== '' && response !== '' && normalizeModelVariant(sent) === normalizeModelVariant(response)
}

const modelAuditTitle = (row: AdminUsageLog): string => [
  `${t('usage.requestedModel')}: ${row.model || '-'}`,
  `${t('usage.sentUpstreamModel')}: ${sentUpstreamModel(row) || '-'}`,
  `${t('usage.upstreamResponseModel')}: ${row.upstream_response_model || '-'}`,
].join('\n')

const { copyToClipboard } = useClipboard()

const copyIdentifier = async (value: string, copiedMessage: string) => {
  // 复用 useClipboard：navigator.clipboard 在非安全上下文（HTTP/IP 直连）下为
  // undefined，裸调用会静默失败，这里走 textarea + execCommand 降级。
  const ok = await copyToClipboard(value, copiedMessage)
  if (!ok) return
  copiedRequestId.value = value
  window.setTimeout(() => {
    if (copiedRequestId.value === value) copiedRequestId.value = null
  }, 2000)
}

const copyRequestId = (requestId: string) => copyIdentifier(requestId, t('admin.usage.requestIdCopied'))
const copyResponseMsgId = (msgId: string) => copyIdentifier(msgId, t('admin.usage.responseMsgIdCopied'))
const copyUpstreamRequestId = (upstreamRequestId: string) =>
  copyIdentifier(upstreamRequestId, t('admin.usage.upstreamRequestIdCopied'))

type RequestIdEntry = { key: string; badge: string; headerName: string; value: string; testId: string }

const requestIdEntries = (row: AdminUsageLog): RequestIdEntry[] => {
  const entries: RequestIdEntry[] = []
  const respId = row.response_request_id?.trim() || ''
  const clientId = row.client_request_id?.trim() || ''
  if (respId) {
    entries.push({ key: 'resp', badge: 'REQ', headerName: 'X-Request-Id', value: respId, testId: 'usage-response-request-id' })
  }
  if (clientId && clientId !== respId) {
    entries.push({ key: 'client', badge: 'CLI', headerName: 'X-Client-Request-Id', value: clientId, testId: 'usage-client-request-id' })
  }
  if (entries.length === 0) {
    const fallback = row.request_id?.trim() || ''
    if (fallback) {
      entries.push({ key: 'fallback', badge: '', headerName: t('admin.usage.requestId'), value: fallback, testId: 'usage-fallback-request-id' })
    }
  }
  return entries
}

// Tooltip state - cost & token (UPopover with collisionPadding + 250ms hover open + 200ms leave buffer)
const USAGE_POPOVER_CONTENT = {
  side: 'right' as const,
  align: 'center' as const,
  sideOffset: 8,
  collisionPadding: { top: 76, right: 16, bottom: 16, left: 16 },
}
const USAGE_HOVER_OPEN_DELAY_MS = 250
const USAGE_HOVER_CLOSE_DELAY_MS = 200

const tooltipVisible = ref(false)
const tooltipData = ref<AdminUsageLog | null>(null)
// Fast / UltraFast 且后端有档位倍率记录、分组倍率×档位倍率 > 0 时才有值（算法和口径见 getUsageTierPricing）；
// 固定计费的工具调用没有服务档位。null = 老数据，整个气泡保持老样子。
const tooltipTierPricing = computed(() =>
  tooltipData.value && !isIndependentToolUsage(tooltipData.value)
    ? getUsageTierPricing(tooltipData.value)
    : null,
)
// 档位倍率 / 分组倍率 / 综合倍率用紧凑写法（1×、0.145×、2.5×），其余既有行不动
const tierX = (value: number) => `${formatMultiplierCompact(value)}×`
// 「费用明细」首块（输入 / 输出 / 缓存费用和输入 / 输出单价）：Fast / UltraFast 行后端存的是上游按档位实际收的价
// （UltraFast 官方是标准价的 6 倍），这里换成标准价口径，和下面的档位倍率、原始（标准价）、用户扣费对得上。
// null = 不换（老数据、有固定加价 / 图片分项等，守卫见 getUsageStandardCostParts），照旧显示后端存的金额。
const tooltipStandardCosts = computed(() =>
  tooltipData.value && tooltipTierPricing.value ? getUsageStandardCostParts(tooltipData.value) : null,
)
const NO_COSTS: UsageCostParts = { input_cost: 0, output_cost: 0, cache_creation_cost: 0, cache_read_cost: 0 }
const tooltipCosts = computed<UsageCostParts>(() => tooltipStandardCosts.value ?? tooltipData.value ?? NO_COSTS)

// Tooltip state - token
const tokenTooltipVisible = ref(false)
const tokenTooltipData = ref<AdminUsageLog | null>(null)

const getRequestTypeLabel = (row: AdminUsageLog): string => {
  const requestType = resolveUsageRequestType(row)
  if (requestType === 'cyber') return t('usage.cyber')
  if (requestType === 'claude_refusal') return t('usage.claudeRefusal')
  if (requestType === 'upstream_zero_output') return t('usage.upstreamZeroOutput')
  if (requestType === 'live') return t('usage.live')
  if (requestType === 'ws_v2') return t('usage.ws')
  if (requestType === 'stream') return t('usage.stream')
  if (requestType === 'sync') return t('usage.sync')
  return t('usage.unknown')
}

const getRequestTypeBadgeClass = (row: AdminUsageLog): string => {
  const requestType = resolveUsageRequestType(row)
  if (requestType === 'cyber') return 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200'
  if (requestType === 'claude_refusal') return 'bg-orange-100 text-orange-800 dark:bg-orange-900 dark:text-orange-200'
  if (requestType === 'upstream_zero_output') return 'bg-amber-100 text-amber-900 ring-1 ring-inset ring-amber-400/50 dark:bg-amber-900/80 dark:text-amber-200 dark:ring-amber-500/40'
  if (requestType === 'live') return 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900 dark:text-emerald-200'
  if (requestType === 'ws_v2') return 'bg-violet-100 text-violet-800 dark:bg-violet-900 dark:text-violet-200'
  if (requestType === 'stream') return 'bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200'
  if (requestType === 'sync') return 'bg-elevated text-toned'
  return 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200'
}



const formatUserAgent = (ua: string): string => {
  return ua
}

// 超过 1 分钟简化为 "Xm Ys"，免去人工换算（超过 1 小时再进位为 "Xh Ym"）
const formatDuration = (ms: number | null | undefined): string => {
  if (ms == null) return '-'
  if (ms < 1000) return `${ms}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(2)}s`
  const totalSec = Math.round(ms / 1000)
  if (totalSec < 3600) return `${Math.floor(totalSec / 60)}m ${totalSec % 60}s`
  return `${Math.floor(totalSec / 3600)}h ${Math.floor((totalSec % 3600) / 60)}m`
}

/** Average generated-token throughput after the first token, in output tokens/sec. */
const MIN_OUTPUT_TOKENS_FOR_RATE = 20
const MIN_GENERATION_WINDOW_MS_FOR_RATE = 500

const formatOutputRate = (
  outputTokens: number | null | undefined,
  firstTokenMs: number | null | undefined,
  durationMs: number | null | undefined,
): string => {
  if (outputTokens == null || firstTokenMs == null || durationMs == null) return '-'
  const tokens = Number(outputTokens)
  const firstToken = Number(firstTokenMs)
  const duration = Number(durationMs)
  const generationDuration = duration - firstToken
  const durationsRoundToSameDisplay = formatDuration(firstTokenMs) === formatDuration(durationMs)
  if (
    !Number.isFinite(tokens) || tokens < MIN_OUTPUT_TOKENS_FOR_RATE
    || !Number.isFinite(firstToken) || firstToken < 0
    || !Number.isFinite(duration) || duration <= 0
    || generationDuration < MIN_GENERATION_WINDOW_MS_FOR_RATE
    || durationsRoundToSameDisplay
  ) return '-'
  const outputRate = tokens * 1000 / generationDuration
  if (outputRate > tokens) return '-'
  return `${outputRate.toFixed(1)} t/s`
}

let costOpenTimer: ReturnType<typeof setTimeout> | null = null
let costCloseTimer: ReturnType<typeof setTimeout> | null = null
let tokenOpenTimer: ReturnType<typeof setTimeout> | null = null
let tokenCloseTimer: ReturnType<typeof setTimeout> | null = null

const isSameTooltipRow = (active: AdminUsageLog | null, candidate: AdminUsageLog): boolean => {
  if (!active) return false
  if (active === candidate) return true
  if (active.id != null && candidate.id != null) return active.id === candidate.id
  if (active.request_id && candidate.request_id) return active.request_id === candidate.request_id
  return false
}

const clearCostTimers = () => {
  if (costOpenTimer) { clearTimeout(costOpenTimer); costOpenTimer = null }
  if (costCloseTimer) { clearTimeout(costCloseTimer); costCloseTimer = null }
}

const clearTokenTimers = () => {
  if (tokenOpenTimer) { clearTimeout(tokenOpenTimer); tokenOpenTimer = null }
  if (tokenCloseTimer) { clearTimeout(tokenCloseTimer); tokenCloseTimer = null }
}

const cancelTooltipClose = () => {
  if (costCloseTimer) { clearTimeout(costCloseTimer); costCloseTimer = null }
}

const cancelTokenTooltipClose = () => {
  if (tokenCloseTimer) { clearTimeout(tokenCloseTimer); tokenCloseTimer = null }
}

const showTooltip = (row: AdminUsageLog) => {
  clearCostTimers()
  hideTokenTooltip()
  tooltipData.value = row
  tooltipVisible.value = true
}

const hideTooltip = () => {
  clearCostTimers()
  tooltipVisible.value = false
  tooltipData.value = null
}

const scheduleTooltipOpen = (row: AdminUsageLog) => {
  if (!isFineHoverDevice()) return
  cancelTooltipClose()
  if (tooltipVisible.value && isSameTooltipRow(tooltipData.value, row)) return
  if (costOpenTimer) clearTimeout(costOpenTimer)
  const delay = tooltipVisible.value ? 0 : USAGE_HOVER_OPEN_DELAY_MS
  if (delay === 0) {
    showTooltip(row)
    return
  }
  costOpenTimer = setTimeout(() => {
    costOpenTimer = null
    showTooltip(row)
  }, delay)
}

const scheduleTooltipClose = (row: AdminUsageLog) => {
  if (costOpenTimer) { clearTimeout(costOpenTimer); costOpenTimer = null }
  if (!tooltipVisible.value || !isSameTooltipRow(tooltipData.value, row)) return
  cancelTooltipClose()
  costCloseTimer = setTimeout(() => {
    costCloseTimer = null
    if (isSameTooltipRow(tooltipData.value, row)) {
      tooltipVisible.value = false
      tooltipData.value = null
    }
  }, USAGE_HOVER_CLOSE_DELAY_MS)
}

const toggleTooltip = (row: AdminUsageLog) => {
  if (tooltipVisible.value && isSameTooltipRow(tooltipData.value, row)) {
    hideTooltip()
  } else {
    showTooltip(row)
  }
}

const onCostPopoverOpenChange = (row: AdminUsageLog, nextOpen: boolean) => {
  if (nextOpen) {
    showTooltip(row)
  } else if (isSameTooltipRow(tooltipData.value, row)) {
    hideTooltip()
  }
}

const showTokenTooltip = (row: AdminUsageLog) => {
  clearTokenTimers()
  hideTooltip()
  tokenTooltipData.value = row
  tokenTooltipVisible.value = true
}

const hideTokenTooltip = () => {
  clearTokenTimers()
  tokenTooltipVisible.value = false
  tokenTooltipData.value = null
}

const scheduleTokenTooltipOpen = (row: AdminUsageLog) => {
  if (!isFineHoverDevice()) return
  cancelTokenTooltipClose()
  if (tokenTooltipVisible.value && isSameTooltipRow(tokenTooltipData.value, row)) return
  if (tokenOpenTimer) clearTimeout(tokenOpenTimer)
  const delay = tokenTooltipVisible.value ? 0 : USAGE_HOVER_OPEN_DELAY_MS
  if (delay === 0) {
    showTokenTooltip(row)
    return
  }
  tokenOpenTimer = setTimeout(() => {
    tokenOpenTimer = null
    showTokenTooltip(row)
  }, delay)
}

const scheduleTokenTooltipClose = (row: AdminUsageLog) => {
  if (tokenOpenTimer) { clearTimeout(tokenOpenTimer); tokenOpenTimer = null }
  if (!tokenTooltipVisible.value || !isSameTooltipRow(tokenTooltipData.value, row)) return
  cancelTokenTooltipClose()
  tokenCloseTimer = setTimeout(() => {
    tokenCloseTimer = null
    if (isSameTooltipRow(tokenTooltipData.value, row)) {
      tokenTooltipVisible.value = false
      tokenTooltipData.value = null
    }
  }, USAGE_HOVER_CLOSE_DELAY_MS)
}

const toggleTokenTooltip = (row: AdminUsageLog) => {
  if (tokenTooltipVisible.value && isSameTooltipRow(tokenTooltipData.value, row)) {
    hideTokenTooltip()
  } else {
    showTokenTooltip(row)
  }
}

const onTokenPopoverOpenChange = (row: AdminUsageLog, nextOpen: boolean) => {
  if (nextOpen) {
    showTokenTooltip(row)
  } else if (isSameTooltipRow(tokenTooltipData.value, row)) {
    hideTokenTooltip()
  }
}

onBeforeUnmount(() => {
  clearCostTimers()
  clearTokenTimers()
})
</script>

<style scoped>
.usage-table {
  min-width: 0;
  width: 100%;
}

.usage-table :deep(table) {
  min-width: 100%;
}

.usage-table :deep(td.usage-text-column) {
  min-width: 5rem;
  max-width: 14rem;
  white-space: normal;
  overflow-wrap: anywhere;
}

.usage-table :deep(td.usage-date-column) {
  min-width: 6.5rem;
  white-space: normal;
}

.usage-cost-tooltip > div,
.usage-token-tooltip > div {
  max-height: calc(100dvh - 16px);
  overflow-y: auto;
}

.usage-tooltip-close {
  display: none;
}

@media (max-width: 640px) {
  .usage-cost-tooltip,
  .usage-token-tooltip {
    left: 8px !important;
    right: 8px !important;
    top: auto !important;
    bottom: 8px !important;
    transform: none !important;
    translate: none !important;
    max-height: 70dvh;
    overflow-y: auto;
    pointer-events: auto;
  }

  .usage-cost-tooltip > div,
  .usage-token-tooltip > div {
    max-width: none;
    white-space: normal;
  }

  .usage-tooltip-close {
    display: block;
    width: 100%;
    margin-top: 0.5rem;
    border-top: 1px solid var(--ui-border);
    padding-top: 0.5rem;
    font-size: 0.75rem;
    color: var(--ui-text-muted);
  }
}
</style>

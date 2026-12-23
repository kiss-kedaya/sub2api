<template>
  <div class="space-y-4">
    <UpstreamChannelContextBar
      :model-value="channelId"
      :options="channelOptions"
      :channel="selectedChannel"
      :balance="selectedChannel ? workspace.balanceByChannel.value[selectedChannel.id] : null"
      :balancing="selectedChannel ? workspace.balancingChannelId.value === selectedChannel.id : false"
      :show-balance="Boolean(selectedChannel)"
      @update:model-value="id => workspace.selectChannel(id)"
      @refresh-balance="() => selectedChannel && refreshSelectedBalance()"
    >
      <template #actions>
        <UButton
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          size="sm"
          :label="t('upstreamChannels.common.refresh')"
          :loading="loading"
          :disabled="!channelId"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="() => load(1)"
        />
        <UButton
          icon="i-lucide-plus"
          size="sm"
          :disabled="!channelId"
          :label="t('upstreamChannels.apiKeys.newKey')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="openCreate"
        />
      </template>
    </UpstreamChannelContextBar>

    <div class="flex flex-wrap items-center gap-2 rounded-xl border border-default bg-default px-3.5 py-2.5">
      <UInput
        v-model="search"
        icon="i-lucide-search"
        size="sm"
        class="w-full sm:w-64"
        :placeholder="t('upstreamChannels.apiKeys.searchPlaceholder')"
        :aria-label="t('upstreamChannels.apiKeys.searchPlaceholder')"
      />
      <div class="grid w-full grid-cols-2 gap-2 sm:contents">
        <Select
          v-model="statusFilter"
          :options="statusFilterOptions"
          :searchable="false"
          size="sm"
          class="w-full min-w-0 sm:w-auto sm:min-w-28"
          :aria-label="t('upstreamChannels.common.status')"
        />
        <Select
          v-if="groupFilterOptions.length > 1"
          v-model="groupFilter"
          :options="groupFilterOptions"
          :searchable="false"
          size="sm"
          class="w-full min-w-0 sm:w-auto sm:min-w-36"
          :aria-label="t('upstreamChannels.apiKeys.colGroup')"
        />
      </div>
    </div>

    <UAlert
      v-if="!channelId"
      color="neutral"
      variant="subtle"
      icon="i-lucide-info"
      :title="t('upstreamChannels.apiKeys.noChannelHint')"
    />
    <UAlert
      v-if="error"
      role="alert"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :title="error"
      close
      @update:open="error = $event ? error : ''"
    />
    <div
      v-if="notice"
      role="status"
      class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success/30 bg-success/10 px-4 py-2.5 text-sm text-success"
    >
      <div class="flex min-w-0 items-center gap-2">
        <UIcon name="i-lucide-check-circle-2" class="size-4 shrink-0" aria-hidden="true" />
        <span class="break-words font-medium">{{ notice }}</span>
      </div>
      <div class="flex shrink-0 items-center gap-2">
        <RouterLink
          v-if="lastImportedAccountId"
          to="/admin/accounts"
          class="inline-flex items-center gap-1 whitespace-nowrap rounded-md border border-success/35 bg-default px-2.5 py-1 text-xs font-medium text-success hover:bg-success/10"
        >
          {{ t('upstreamChannels.apiKeys.importSuccessLink') }}
          <UIcon name="i-lucide-arrow-up-right" class="size-3.5" aria-hidden="true" />
        </RouterLink>
        <UButton
          icon="i-lucide-x"
          color="neutral"
          variant="ghost"
          size="xs"
          :aria-label="t('upstreamChannels.common.close')"
          @click="notice = ''"
        />
      </div>
    </div>

    <!-- Single-line truncated reveal strip with copy + auto-hide countdown (mobile-ux §7) -->
    <div
      v-if="revealed"
      role="status"
      data-test="revealed-key-bar"
      class="rounded-xl border border-warning/35 bg-warning/10 px-4 py-3 text-sm"
    >
      <div class="flex items-center gap-2 font-medium text-warning">
        <UIcon name="i-lucide-key-round" class="size-4 shrink-0" aria-hidden="true" />
        <span>{{ t('upstreamChannels.apiKeys.revealedTitle', { seconds: revealSecondsLeft }) }}</span>
      </div>
      <div class="mt-2 flex min-w-0 items-center gap-2">
        <code class="min-w-0 flex-1 truncate rounded-md border border-default bg-default px-2.5 py-1.5 font-mono text-xs text-highlighted" :title="revealed">
          {{ revealed }}
        </code>
        <UButton
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-copy"
          class="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="t('upstreamChannels.common.copy')"
          data-test="copy-revealed-key-btn"
          @click="() => copyText(revealed)"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          class="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="t('upstreamChannels.common.hide')"
          @click="clearRevealed"
        />
      </div>
    </div>

    <UPageCard variant="outline" :ui="{ container: 'p-0 sm:p-0 gap-y-0', body: 'p-0' }">
      <!-- Mobile cards (<md) -->
      <div class="divide-y divide-default md:hidden" :aria-busy="loading">
        <template v-if="showSkeleton">
          <div v-for="i in 3" :key="`ks-${i}`" class="space-y-2 p-4">
            <USkeleton class="h-4 w-40 rounded" />
            <USkeleton class="h-3 w-56 rounded" />
            <USkeleton class="h-8 w-full rounded" />
          </div>
        </template>
        <article v-for="key in rows" :key="`mobile-${key.id}`" class="space-y-2.5 p-4 text-sm">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5">
                <p class="font-medium tabular-nums text-highlighted">{{ key.name || `#${key.id}` }}</p>
                <UBadge v-if="isLowQuota(key)" color="warning" variant="subtle" size="xs">{{ t('upstreamChannels.apiKeys.lowQuotaBadge') }}</UBadge>
                <UBadge v-if="isExpiringSoon(key)" color="error" variant="subtle" size="xs">{{ t('upstreamChannels.apiKeys.expiringSoonBadge') }}</UBadge>
              </div>
              <p v-if="key.key_masked" class="mt-0.5 truncate font-mono text-xs text-muted">{{ key.key_masked }}</p>
            </div>
            <UBadge :color="statusBadgeColor(key.status)" size="xs" variant="subtle" class="shrink-0">
              {{ statusBadgeLabel(key.status) }}
            </UBadge>
          </div>
          <div class="space-y-1 text-xs tabular-nums">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-muted">
                {{ t('upstreamChannels.apiKeys.colGroup') }}:
                <span class="text-highlighted">{{ key.group_name || (key.group_id ? `#${key.group_id}` : '—') }}</span>
                <span v-if="key.group_ratio"> × {{ key.group_ratio }}</span>
              </span>
              <span class="text-muted">
                {{ t('upstreamChannels.apiKeys.expires') }}:
                {{ key.expires_at ? formatUpstreamTime(key.expires_at) : t('upstreamChannels.common.never') }}
              </span>
            </div>
            <div class="space-y-1 text-highlighted">
              <p>{{ quotaSummaryText(key) }}</p>
              <div v-if="quotaPercent(key) !== null" class="h-1.5 w-full overflow-hidden rounded-full bg-elevated">
                <div class="h-full rounded-full" :class="quotaBarClass(quotaPercent(key)!)" :style="{ width: `${quotaPercent(key)!}%` }" />
              </div>
            </div>
            <p v-if="hasNonZeroLimits(key)" class="text-muted">
              5h ${{ formatMoney(key.rate_limit_5h) }} · 1d ${{ formatMoney(key.rate_limit_1d) }} · 7d ${{ formatMoney(key.rate_limit_7d) }}
            </p>
            <p v-if="key.ip_whitelist?.length" class="text-muted">{{ t('upstreamChannels.apiKeys.allowIps') }}: {{ key.ip_whitelist.join(', ') }}</p>
            <p v-if="key.ip_blacklist?.length" class="text-muted">{{ t('upstreamChannels.apiKeys.denyIps') }}: {{ key.ip_blacklist.join(', ') }}</p>
          </div>
          <div class="flex flex-wrap gap-1.5 border-t border-default/60 pt-2.5">
            <UButton size="xs" color="neutral" variant="soft" icon="i-lucide-copy" class="min-h-11" :label="t('upstreamChannels.apiKeys.copyKey')" @click="() => revealAndCopy(key)" />
            <UButton
              v-if="key.status === 'active' || key.status === 'disabled'"
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-11"
              :loading="togglingId === key.id"
              :label="key.status === 'active' ? t('upstreamChannels.apiKeys.disable') : t('upstreamChannels.apiKeys.enable')"
              @click="() => toggleStatus(key)"
            />
            <UButton size="xs" color="primary" variant="soft" class="min-h-11" :label="t('upstreamChannels.apiKeys.importPool')" @click="() => openImport(key)" />
            <UButton size="xs" color="neutral" variant="outline" class="min-h-11" :label="t('upstreamChannels.apiKeys.reveal')" @click="() => reveal(key)" />
            <UButton size="xs" color="neutral" variant="outline" class="min-h-11" :label="t('upstreamChannels.common.edit')" @click="() => openEdit(key)" />
            <UButton size="xs" color="error" variant="outline" class="min-h-11" :label="t('upstreamChannels.common.delete')" @click="() => askDelete(key)" />
          </div>
        </article>
        <p v-if="!rows.length && !loading" class="p-8 text-center text-sm text-muted">
          {{ channelId ? t('upstreamChannels.apiKeys.empty') : t('upstreamChannels.apiKeys.pickChannelFirst') }}
        </p>
      </div>

      <!-- Desktop table -->
      <div class="hidden overflow-x-auto md:block" :aria-busy="loading">
        <table class="w-full min-w-[900px] text-sm">
          <thead>
            <tr class="border-b border-default bg-elevated/50 text-left text-xs text-muted">
              <th class="px-4 py-2.5 font-medium">{{ t('upstreamChannels.apiKeys.colName') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.apiKeys.colGroup') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.apiKeys.colQuota') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.apiKeys.colLimits') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.apiKeys.colStatus') }}</th>
              <th class="px-4 py-2.5 text-right font-medium">{{ t('upstreamChannels.apiKeys.colActions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-default">
            <tr v-for="key in rows" :key="key.id" class="align-top transition-colors hover:bg-muted/30">
              <td class="px-4 py-3">
                <div class="flex flex-wrap items-center gap-1.5">
                  <p class="font-medium tabular-nums text-highlighted">{{ key.name || `#${key.id}` }}</p>
                  <UBadge v-if="isLowQuota(key)" color="warning" variant="subtle" size="xs">{{ t('upstreamChannels.apiKeys.lowQuotaBadge') }}</UBadge>
                  <UBadge v-if="isExpiringSoon(key)" color="error" variant="subtle" size="xs">{{ t('upstreamChannels.apiKeys.expiringSoonBadge') }}</UBadge>
                </div>
                <p v-if="key.key_masked" class="mt-0.5 font-mono text-xs text-muted">{{ key.key_masked }}</p>
                <p class="mt-0.5 text-xs tabular-nums text-muted">
                  {{ t('upstreamChannels.apiKeys.expires') }}:
                  {{ key.expires_at ? formatUpstreamTime(key.expires_at) : t('upstreamChannels.common.never') }}
                  <span v-if="key.last_used_at"> · {{ t('upstreamChannels.apiKeys.lastUsed') }} {{ formatUpstreamTime(key.last_used_at) }}</span>
                </p>
              </td>
              <td class="whitespace-nowrap px-3 py-3 text-xs">
                <span class="text-highlighted">{{ key.group_name || (key.group_id ? `#${key.group_id}` : '—') }}</span>
                <span v-if="key.group_ratio" class="text-muted"> × {{ key.group_ratio }}</span>
              </td>
              <td class="px-3 py-3 text-xs tabular-nums">
                <p class="text-highlighted">{{ quotaSummaryText(key) }}</p>
                <div v-if="quotaPercent(key) !== null" class="mt-1.5 h-1.5 w-28 overflow-hidden rounded-full bg-elevated">
                  <div class="h-full rounded-full" :class="quotaBarClass(quotaPercent(key)!)" :style="{ width: `${quotaPercent(key)!}%` }" />
                </div>
              </td>
              <td class="px-3 py-3 text-xs tabular-nums text-muted">
                <template v-if="hasNonZeroLimits(key)">
                  <p>5h ${{ formatMoney(key.rate_limit_5h) }} · 1d ${{ formatMoney(key.rate_limit_1d) }} · 7d ${{ formatMoney(key.rate_limit_7d) }}</p>
                  <p>{{ t('upstreamChannels.apiKeys.used') }} ${{ formatMoney(key.usage_5h) }} / ${{ formatMoney(key.usage_1d) }} / ${{ formatMoney(key.usage_7d) }}</p>
                </template>
                <p v-if="key.ip_whitelist?.length">{{ t('upstreamChannels.apiKeys.allowIps') }}: {{ key.ip_whitelist.join(', ') }}</p>
                <p v-if="key.ip_blacklist?.length">{{ t('upstreamChannels.apiKeys.denyIps') }}: {{ key.ip_blacklist.join(', ') }}</p>
                <span v-if="!hasNonZeroLimits(key) && !key.ip_whitelist?.length && !key.ip_blacklist?.length">{{ t('upstreamChannels.apiKeys.noRateLimit') }}</span>
              </td>
              <td class="whitespace-nowrap px-3 py-3">
                <UBadge :color="statusBadgeColor(key.status)" size="xs" variant="subtle" class="whitespace-nowrap">
                  {{ statusBadgeLabel(key.status) }}
                </UBadge>
              </td>
              <td class="px-4 py-3">
                <div class="flex flex-col items-end gap-1">
                  <div class="flex flex-nowrap items-center gap-1">
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="ghost"
                      icon="i-lucide-copy"
                      :aria-label="t('upstreamChannels.apiKeys.copyKey')"
                      :title="t('upstreamChannels.apiKeys.copyKey')"
                      @click="() => revealAndCopy(key)"
                    />
                    <UButton
                      v-if="key.status === 'active' || key.status === 'disabled'"
                      size="xs"
                      color="neutral"
                      variant="ghost"
                      class="whitespace-nowrap"
                      :loading="togglingId === key.id"
                      :label="key.status === 'active' ? t('upstreamChannels.apiKeys.disable') : t('upstreamChannels.apiKeys.enable')"
                      data-test="toggle-key-status"
                      @click="() => toggleStatus(key)"
                    />
                    <UButton
                      size="xs"
                      color="primary"
                      variant="ghost"
                      class="whitespace-nowrap"
                      :label="t('upstreamChannels.apiKeys.importPool')"
                      data-test="import-key-btn"
                      @click="() => openImport(key)"
                    />
                  </div>
                  <div class="flex flex-nowrap items-center gap-1">
                    <UButton size="xs" color="neutral" variant="ghost" class="whitespace-nowrap" :label="t('upstreamChannels.apiKeys.reveal')" @click="() => reveal(key)" />
                    <UButton size="xs" color="neutral" variant="ghost" class="whitespace-nowrap" :label="t('upstreamChannels.common.edit')" @click="() => openEdit(key)" />
                    <UButton size="xs" color="error" variant="ghost" class="whitespace-nowrap" :label="t('upstreamChannels.common.delete')" @click="() => askDelete(key)" />
                  </div>
                </div>
              </td>
            </tr>
            <tr v-if="!rows.length && !loading">
              <td colspan="6" class="p-8 text-center text-muted">
                {{ channelId ? t('upstreamChannels.apiKeys.empty') : t('upstreamChannels.apiKeys.pickChannelFirst') }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default px-4 py-3 text-xs text-muted">
        <span class="tabular-nums">{{ t('upstreamChannels.apiKeys.countSummary', { total }) }}</span>
        <div class="flex items-center gap-2">
          <UButton
            icon="i-lucide-chevron-left"
            color="neutral"
            variant="ghost"
            size="xs"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page <= 1"
            :aria-label="t('upstreamChannels.common.prevPage')"
            @click="() => load(page - 1)"
          />
          <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
          <UButton
            icon="i-lucide-chevron-right"
            color="neutral"
            variant="ghost"
            size="xs"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page >= pages"
            :aria-label="t('upstreamChannels.common.nextPage')"
            @click="() => load(page + 1)"
          />
        </div>
      </div>
    </UPageCard>

    <!-- Create / Edit Key Dialog -->
    <BaseDialog
      :show="dialogOpen"
      :title="editingKey ? t('upstreamChannels.apiKeys.dialogEditTitle') : t('upstreamChannels.apiKeys.dialogCreateTitle')"
      @close="dialogOpen = false"
    >
      <div class="space-y-4">
        <UAlert v-if="dialogError" role="alert" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="dialogError" />
        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.apiKeys.fieldName')">
            <UInput v-model="form.name" class="w-full" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.fieldGroup')">
            <Select
              v-if="isNewAPI"
              v-model="form.group_name"
              :options="newAPIGroupOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.apiKeys.fieldGroup')"
            />
            <Select
              v-else
              v-model="form.group_id"
              :options="sub2APIGroupOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.apiKeys.fieldGroup')"
            />
          </UFormField>

          <UFormField v-if="!editingKey && !isNewAPI" :label="t('upstreamChannels.apiKeys.fieldCustomKey')">
            <UInput v-model="form.custom_key" class="w-full" autocomplete="off" />
          </UFormField>

          <UFormField v-if="editingKey" :label="t('upstreamChannels.common.status')">
            <Select
              v-model="form.status"
              :options="keyStatusOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.common.status')"
            />
          </UFormField>

          <div v-if="isNewAPI" class="flex items-end pb-2">
            <USwitch v-model="form.unlimited_quota" :label="t('upstreamChannels.apiKeys.fieldUnlimitedQuota')" />
          </div>

          <UFormField v-if="!isNewAPI || !form.unlimited_quota" :label="isNewAPI ? t('upstreamChannels.apiKeys.fieldNewAPIQuota') : t('upstreamChannels.apiKeys.fieldQuota')">
            <UInput v-model.number="form.quota" type="number" min="0" step="0.01" class="w-full" />
          </UFormField>

          <UFormField v-if="!editingKey" :label="t('upstreamChannels.apiKeys.fieldExpiresDays')">
            <UInput v-model.number="form.expires_in_days" type="number" min="0" step="1" class="w-full" />
          </UFormField>
          <UFormField v-else :label="t('upstreamChannels.apiKeys.fieldExpiresAt')">
            <UInput v-model="form.expires_at" type="datetime-local" class="w-full" data-test="api-key-expires-input" />
          </UFormField>
        </div>

        <div v-if="!isNewAPI" class="grid gap-3 sm:grid-cols-3">
          <UFormField :label="t('upstreamChannels.apiKeys.limit5h')">
            <UInput v-model.number="form.rate_limit_5h" type="number" min="0" step="0.01" class="w-full" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.limit1d')">
            <UInput v-model.number="form.rate_limit_1d" type="number" min="0" step="0.01" class="w-full" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.limit7d')">
            <UInput v-model.number="form.rate_limit_7d" type="number" min="0" step="0.01" class="w-full" />
          </UFormField>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.apiKeys.ipWhitelist')" :class="isNewAPI ? 'sm:col-span-2' : ''">
            <UInput v-model="form.ip_whitelist" class="w-full" />
          </UFormField>
          <UFormField v-if="!isNewAPI" :label="t('upstreamChannels.apiKeys.ipBlacklist')">
            <UInput v-model="form.ip_blacklist" class="w-full" />
          </UFormField>
        </div>

        <div v-if="editingKey && !isNewAPI" class="flex flex-wrap gap-4 text-sm">
          <USwitch v-model="form.reset_quota" :label="t('upstreamChannels.apiKeys.resetQuota')" />
          <USwitch v-model="form.reset_rate_limit_usage" :label="t('upstreamChannels.apiKeys.resetRateLimit')" />
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="t('upstreamChannels.common.cancel')" @click="dialogOpen = false" />
          <UButton :loading="saving" :label="editingKey ? t('upstreamChannels.common.save') : t('upstreamChannels.common.create')" @click="save" />
        </div>
      </template>
    </BaseDialog>

    <!-- One-click Import to Account Pool Dialog -->
    <BaseDialog
      :show="importTarget !== null"
      :title="t('upstreamChannels.apiKeys.importTitle')"
      @close="closeImport"
    >
      <div class="space-y-4">
        <UAlert v-if="importError" role="alert" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="importError" />
        <div v-if="importTarget" class="rounded-lg border border-default bg-muted/40 px-3 py-2 text-xs text-muted">
          <span class="font-medium text-highlighted">{{ t('upstreamChannels.apiKeys.importSourceSummary') }}:</span>
          {{ selectedChannel?.name }} · {{ importTarget.name || `#${importTarget.id}` }}
          <span v-if="importTarget.group_name"> · {{ importTarget.group_name }}</span>
        </div>
        <p class="text-xs leading-5 text-muted">{{ t('upstreamChannels.apiKeys.importDescription') }}</p>
        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.apiKeys.importAccountName')">
            <UInput v-model="importForm.name" class="w-full" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.importPlatform')">
            <Select
              v-model="importForm.platform"
              :options="importPlatformOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.apiKeys.importPlatform')"
            />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.importBaseUrl')" class="sm:col-span-2">
            <UInput v-model="importForm.base_url" class="w-full" placeholder="https://api.example.com" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.importConcurrency')">
            <UInput v-model.number="importForm.concurrency" type="number" min="1" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.apiKeys.importPriority')">
            <UInput v-model.number="importForm.priority" type="number" min="0" step="1" class="w-full" />
          </UFormField>
        </div>
        <div class="space-y-2.5 rounded-xl border border-default bg-muted/30 p-3">
          <label class="flex items-center justify-between gap-3 text-sm">
            <span>{{ t('upstreamChannels.apiKeys.importPoolModeToggle') }}</span>
            <USwitch v-model="importForm.pool_mode" data-test="import-pool-mode-switch" />
          </label>
          <label class="flex items-center justify-between gap-3 text-sm">
            <span>{{ t('upstreamChannels.apiKeys.importProbeToggle') }}</span>
            <USwitch
              :model-value="importForm.upstream_billing_probe_enabled"
              data-test="import-probe-switch"
              @update:model-value="handleImportProbeChange(Boolean($event))"
            />
          </label>
          <label class="flex items-center justify-between gap-3 text-sm">
            <span>{{ t('upstreamChannels.apiKeys.importRateSyncToggle') }}</span>
            <USwitch
              :model-value="importForm.upstream_billing_rate_sync_enabled"
              data-test="import-rate-sync-switch"
              @update:model-value="handleImportRateSyncChange(Boolean($event))"
            />
          </label>
          <div class="space-y-2">
            <label class="flex items-center justify-between gap-3 text-sm">
              <span>{{ t('upstreamChannels.apiKeys.importBalanceAlertToggle') }}</span>
              <USwitch
                :model-value="importForm.balance_alert_enabled"
                data-test="import-balance-alert-switch"
                @update:model-value="handleImportBalanceAlertChange(Boolean($event))"
              />
            </label>
            <UFormField v-if="importForm.balance_alert_enabled" :label="t('upstreamChannels.apiKeys.importBalanceAlertThreshold')">
              <UInput
                v-model="importForm.balance_alert_threshold"
                type="number"
                min="0"
                max="10000000"
                step="any"
                class="w-full"
                data-test="import-balance-alert-threshold"
              />
            </UFormField>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="t('upstreamChannels.common.cancel')" @click="closeImport" />
          <UButton
            icon="i-lucide-upload"
            :loading="importing"
            :disabled="!importForm.name.trim() || !importForm.base_url.trim()"
            :label="t('upstreamChannels.apiKeys.importSubmit')"
            data-test="confirm-import-key"
            @click="confirmImport"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Delete Key Dialog -->
    <BaseDialog
      :show="deleteTarget !== null"
      :title="t('upstreamChannels.apiKeys.deleteTitle')"
      @close="deleteTarget = null"
    >
      <p class="text-sm">{{ t('upstreamChannels.apiKeys.deleteConfirm', { name: deleteTarget?.name ?? '' }) }}</p>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="t('upstreamChannels.common.cancel')" @click="deleteTarget = null" />
          <UButton color="error" :loading="deleting" :label="t('upstreamChannels.common.confirmDelete')" @click="confirmDelete" />
        </div>
      </template>
    </BaseDialog>

    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import UpstreamChannelContextBar from '@/components/admin/upstream/UpstreamChannelContextBar.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { writeClipboardText } from '@/composables/useClipboard'
import {
  extractUpstreamError,
  formatUpstreamTime,
  fromLocalDateTimeInput,
  toLocalDateTimeInput,
  useChannelStepUp,
  useUpstreamChannelsWorkspace,
} from '@/composables/useUpstreamChannelsWorkspace'
import accountsAPI from '@/api/admin/accounts'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import {
  DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD,
  balanceAlertConfigFromCreateDefaults,
  buildValidatedUpstreamBalanceAlertPayload,
  defaultAPIKeyAccountCreateDefaults,
} from '@/components/account/upstreamBillingDefaults'
import type { APIKeyAccountCreateDefaults, AccountPlatform } from '@/types'
import {
  createUpstreamAPIKey,
  deleteUpstreamAPIKey,
  listUpstreamAPIKeyGroups,
  listUpstreamAPIKeys,
  revealUpstreamAPIKey,
  updateUpstreamAPIKey,
  type UpstreamAPIKey,
  type UpstreamAPIKeyGroup,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const workspace = useUpstreamChannelsWorkspace()
const channels = workspace.channels
const channelId = workspace.selectedChannelId
const selectedChannel = workspace.selectedChannel

const rows = ref<UpstreamAPIKey[]>([])
const groups = ref<UpstreamAPIKeyGroup[]>([])
const groupsLoadFailed = ref(false)
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const pageSize = 20
const search = ref('')
const statusFilter = ref('all')
const groupFilter = ref('all')
const loading = ref(false)
const error = ref('')
const notice = ref('')
const dialogError = ref('')
const importError = ref('')
const lastImportedAccountId = ref<number | null>(null)
const showSkeleton = useDelayedLoading(loading, { delayMs: 180, hasData: () => rows.value.length > 0 })

const revealed = ref('')
const revealSecondsLeft = ref(30)
let revealTimer: ReturnType<typeof setInterval> | null = null

const dialogOpen = ref(false)
const editingKey = ref<UpstreamAPIKey | null>(null)
const saving = ref(false)
const togglingId = ref<number | null>(null)
const deleteTarget = ref<UpstreamAPIKey | null>(null)
const deleting = ref(false)

const importTarget = ref<UpstreamAPIKey | null>(null)
const importing = ref(false)
const importForm = reactive({
  name: '',
  platform: 'openai' as AccountPlatform,
  base_url: '',
  concurrency: 5,
  priority: 50,
  pool_mode: true,
  upstream_billing_probe_enabled: true,
  upstream_billing_rate_sync_enabled: true,
  balance_alert_enabled: true,
  balance_alert_threshold: String(DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD),
})

const { stepUp, runWithStepUp } = useChannelStepUp({
  onError: msg => {
    if (importTarget.value) importError.value = msg
    else if (dialogOpen.value) dialogError.value = msg
    else error.value = msg
  },
  onCancel: msg => {
    notice.value = msg
  },
})

function setRevealed(value: string) {
  clearRevealed()
  revealed.value = value
  revealSecondsLeft.value = 30
  revealTimer = setInterval(() => {
    revealSecondsLeft.value -= 1
    if (revealSecondsLeft.value <= 0) clearRevealed()
  }, 1000)
}

function clearRevealed() {
  revealed.value = ''
  if (revealTimer) {
    clearInterval(revealTimer)
    revealTimer = null
  }
}

async function copyText(text: string) {
  const ok = await writeClipboardText(text)
  if (ok) notice.value = t('upstreamChannels.apiKeys.keyCopied')
  else error.value = t('upstreamChannels.common.copyFailed')
}

function handleImportProbeChange(enabled: boolean) {
  importForm.upstream_billing_probe_enabled = enabled
  if (!enabled) importForm.upstream_billing_rate_sync_enabled = false
}

function handleImportRateSyncChange(enabled: boolean) {
  importForm.upstream_billing_rate_sync_enabled = enabled
  if (enabled) importForm.upstream_billing_probe_enabled = true
}

function handleImportBalanceAlertChange(enabled: boolean) {
  importForm.balance_alert_enabled = enabled
  if (enabled) {
    importForm.upstream_billing_probe_enabled = true
    if (!String(importForm.balance_alert_threshold ?? '').trim()) {
      importForm.balance_alert_threshold = String(DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD)
    }
  }
}

const isNewAPI = computed(() => selectedChannel.value?.site_kind === 'newapi')

const channelOptions = computed(() =>
  channels.value.map(channel => ({
    label: `${channel.name} (${channel.site_kind === 'newapi' ? 'New API' : 'Sub2API'})`,
    value: channel.id,
  }))
)

const statusFilterOptions = computed(() => [
  { label: t('upstreamChannels.common.allStatus'), value: 'all' },
  { label: t('upstreamChannels.common.active'), value: 'active' },
  { label: t('upstreamChannels.common.disabled'), value: 'disabled' },
])
const keyStatusOptions = computed(() => statusFilterOptions.value.slice(1))

const groupFilterOptions = computed(() => [
  { label: t('upstreamChannels.apiKeys.allGroups'), value: 'all' },
  ...groups.value.map(g => ({ label: g.name, value: String(g.id) })),
])

const sub2APIGroupOptions = computed(() => [
  {
    label: groupsLoadFailed.value ? t('upstreamChannels.apiKeys.groupsUnavailable') : t('upstreamChannels.apiKeys.noGroup'),
    value: null as number | null,
  },
  ...groups.value.map(group => ({ label: `${group.name} × ${group.ratio}`, value: group.id })),
])

const newAPIGroupOptions = computed(() => {
  const base = [
    {
      label: groupsLoadFailed.value ? t('upstreamChannels.apiKeys.groupsUnavailable') : t('upstreamChannels.apiKeys.noGroup'),
      value: '',
    },
  ]
  const seen = new Set<string>([''])
  for (const group of groups.value) {
    if (seen.has(group.name)) continue
    seen.add(group.name)
    const ratioSuffix = group.ratio ? ` × ${group.ratio}` : ''
    base.push({ label: `${group.name}${ratioSuffix}`, value: group.name })
  }
  if (form.group_name && !seen.has(form.group_name)) {
    base.push({ label: form.group_name, value: form.group_name })
  }
  return base
})

const importPlatformOptions = computed(() =>
  CONCRETE_PLATFORM_OPTIONS.map(opt => ({ label: opt.label, value: opt.value as AccountPlatform }))
)

const form = reactive({
  name: '',
  group_id: null as number | null,
  group_name: '',
  custom_key: '',
  status: 'active',
  quota: 0,
  unlimited_quota: true,
  expires_in_days: null as number | null,
  expires_at: '',
  rate_limit_5h: 0,
  rate_limit_1d: 0,
  rate_limit_7d: 0,
  ip_whitelist: '',
  ip_blacklist: '',
  reset_quota: false,
  reset_rate_limit_usage: false,
})

function statusBadgeColor(status?: string): 'success' | 'neutral' | 'warning' | 'error' {
  switch (status) {
    case 'active': return 'success'
    case 'expired': return 'warning'
    case 'quota_exhausted': return 'error'
    default: return 'neutral'
  }
}

function statusBadgeLabel(status?: string): string {
  switch (status) {
    case 'active': return t('upstreamChannels.common.active')
    case 'disabled': return t('upstreamChannels.common.disabled')
    case 'expired': return t('upstreamChannels.common.expired')
    case 'quota_exhausted': return t('upstreamChannels.common.quotaExhausted')
    default: return status || '—'
  }
}

function formatMoney(value?: number | null): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return value.toFixed(2)
}

function quotaSummaryText(key: UpstreamAPIKey): string {
  if (isNewAPI.value) {
    if (key.unlimited_quota) {
      return `${t('upstreamChannels.common.unlimited')} · ${t('upstreamChannels.apiKeys.used')} $${formatMoney(key.quota_used)}`
    }
    const remain = key.remain_quota ?? Math.max(0, key.quota - key.quota_used)
    return `$${formatMoney(key.quota_used)} / $${formatMoney(key.quota)} · ${t('upstreamChannels.apiKeys.remain')} $${formatMoney(remain)}`
  }
  if (key.quota > 0) {
    return `$${formatMoney(key.quota_used)} / $${formatMoney(key.quota)}`
  }
  return `$${formatMoney(key.quota_used)} / ${t('upstreamChannels.common.unlimited')}`
}

function quotaPercent(key: UpstreamAPIKey): number | null {
  if (key.unlimited_quota || key.quota <= 0) return null
  const pct = (key.quota_used / key.quota) * 100
  return Math.max(0, Math.min(100, pct))
}

function quotaBarClass(usedPct: number): string {
  if (usedPct >= 90) return 'bg-error'
  if (usedPct >= 75) return 'bg-warning'
  return 'bg-primary'
}

function isLowQuota(key: UpstreamAPIKey): boolean {
  const pct = quotaPercent(key)
  return pct !== null && pct >= 85
}

function isExpiringSoon(key: UpstreamAPIKey): boolean {
  if (!key.expires_at) return false
  const ms = new Date(key.expires_at).getTime() - Date.now()
  return Number.isFinite(ms) && ms > 0 && ms <= 7 * 86_400_000
}

function hasNonZeroLimits(key: UpstreamAPIKey): boolean {
  if (isNewAPI.value) return false
  return Boolean(key.rate_limit_5h || key.rate_limit_1d || key.rate_limit_7d || key.usage_5h || key.usage_1d || key.usage_7d)
}

function splitList(value: string): string[] {
  return value.split(/[,\n]/).map(item => item.trim()).filter(Boolean)
}

async function refreshSelectedBalance() {
  if (!selectedChannel.value) return
  try {
    await workspace.refreshChannelBalance(selectedChannel.value)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.channels.balanceFailed'))
  }
}

let groupsSeq = 0
async function loadGroups() {
  const cid = channelId.value
  if (!cid) return
  const seq = ++groupsSeq
  groupsLoadFailed.value = false
  try {
    const result = await listUpstreamAPIKeyGroups(cid)
    if (seq !== groupsSeq) return
    groups.value = result.items ?? []
  } catch {
    if (seq === groupsSeq) {
      groups.value = []
      groupsLoadFailed.value = true
    }
  }
}

let loadSeq = 0
async function load(pageValue = page.value) {
  const cid = channelId.value
  if (!cid) return
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await listUpstreamAPIKeys(cid, {
      page: pageValue,
      pageSize,
      search: search.value,
      status: statusFilter.value === 'all' ? '' : statusFilter.value,
      groupId: groupFilter.value === 'all' ? '' : groupFilter.value,
    })
    if (seq !== loadSeq) return
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
  } catch (err) {
    if (seq === loadSeq) error.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function openCreate() {
  editingKey.value = null
  Object.assign(form, {
    name: '',
    group_id: null,
    group_name: '',
    custom_key: '',
    status: 'active',
    quota: 0,
    unlimited_quota: true,
    expires_in_days: null,
    expires_at: '',
    rate_limit_5h: 0,
    rate_limit_1d: 0,
    rate_limit_7d: 0,
    ip_whitelist: '',
    ip_blacklist: '',
    reset_quota: false,
    reset_rate_limit_usage: false,
  })
  dialogError.value = ''
  dialogOpen.value = true
}

const initialEditQuota = ref(0)
const initialEditUnlimited = ref(true)
let importOpSeq = 0

function openEdit(key: UpstreamAPIKey) {
  editingKey.value = key
  const initialUnlimited = isNewAPI.value ? Boolean(key.unlimited_quota) : Boolean(key.unlimited_quota || key.quota <= 0)
  const initialQuota = isNewAPI.value ? (key.remain_quota ?? key.quota) : key.quota
  initialEditUnlimited.value = initialUnlimited
  initialEditQuota.value = initialQuota
  Object.assign(form, {
    name: key.name,
    group_id: key.group_id,
    group_name: key.group_name ?? '',
    custom_key: '',
    status: key.status || 'active',
    quota: initialQuota,
    unlimited_quota: initialUnlimited,
    expires_in_days: null,
    expires_at: toLocalDateTimeInput(key.expires_at),
    rate_limit_5h: key.rate_limit_5h,
    rate_limit_1d: key.rate_limit_1d,
    rate_limit_7d: key.rate_limit_7d,
    ip_whitelist: (key.ip_whitelist ?? []).join(', '),
    ip_blacklist: (key.ip_blacklist ?? []).join(', '),
    reset_quota: false,
    reset_rate_limit_usage: false,
  })
  dialogError.value = ''
  dialogOpen.value = true
}

async function save() {
  if (!channelId.value) return
  saving.value = true
  dialogError.value = ''
  try {
    if (editingKey.value) {
      let updatePayload: Record<string, unknown>
      if (isNewAPI.value) {
        const key = editingKey.value
        const quotaChanged =
          form.unlimited_quota !== initialEditUnlimited.value ||
          (!form.unlimited_quota && Number(form.quota) !== Number(initialEditQuota.value))
        const initialExpires = toLocalDateTimeInput(key.expires_at)
        const initialAllowIPs = (key.ip_whitelist ?? []).join(', ')
        const metaChanged =
          form.name !== key.name ||
          form.group_name !== (key.group_name ?? '') ||
          form.expires_at !== initialExpires ||
          form.ip_whitelist !== initialAllowIPs
        const statusChanged = form.status !== (key.status || 'active')

        if (!metaChanged && !quotaChanged && statusChanged) {
          updatePayload = { status: form.status }
        } else {
          updatePayload = {
            name: form.name,
            group_name: form.group_name,
            expires_at: fromLocalDateTimeInput(form.expires_at),
            ip_whitelist: splitList(form.ip_whitelist),
          }
          if (statusChanged) updatePayload.status = form.status
          if (quotaChanged) {
            updatePayload.unlimited_quota = form.unlimited_quota
            if (!form.unlimited_quota) updatePayload.remain_quota = form.quota
          }
        }
      } else {
        updatePayload = {
          name: form.name,
          group_id: form.group_id,
          status: form.status,
          quota: form.quota,
          expires_at: form.expires_at ? fromLocalDateTimeInput(form.expires_at) : null,
          ip_whitelist: splitList(form.ip_whitelist),
          ip_blacklist: splitList(form.ip_blacklist),
          reset_quota: form.reset_quota,
          reset_rate_limit_usage: form.reset_rate_limit_usage,
          rate_limit_5h: form.rate_limit_5h,
          rate_limit_1d: form.rate_limit_1d,
          rate_limit_7d: form.rate_limit_7d,
        }
      }
      const updated = await runWithStepUp(() => updateUpstreamAPIKey(channelId.value!, editingKey.value!.id, updatePayload))
      if (!updated) return
      notice.value = t('upstreamChannels.apiKeys.updated')
    } else {
      const createPayload = isNewAPI.value
        ? {
            name: form.name,
            group_name: form.group_name,
            unlimited_quota: form.unlimited_quota,
            quota: form.unlimited_quota ? 0 : form.quota,
            expires_in_days: form.expires_in_days ?? undefined,
            ip_whitelist: splitList(form.ip_whitelist),
          }
        : {
            name: form.name,
            group_id: form.group_id,
            custom_key: form.custom_key.trim() || undefined,
            quota: form.quota,
            expires_in_days: form.expires_in_days ?? undefined,
            rate_limit_5h: form.rate_limit_5h,
            rate_limit_1d: form.rate_limit_1d,
            rate_limit_7d: form.rate_limit_7d,
            ip_whitelist: splitList(form.ip_whitelist),
            ip_blacklist: splitList(form.ip_blacklist),
          }
      const created = await runWithStepUp(() => createUpstreamAPIKey(channelId.value!, createPayload))
      if (!created) return
      notice.value = t('upstreamChannels.apiKeys.created')
    }
    dialogOpen.value = false
    lastImportedAccountId.value = null
    await load()
  } catch (err) {
    dialogError.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.saveFailed'))
  } finally {
    saving.value = false
  }
}

async function toggleStatus(key: UpstreamAPIKey) {
  if (!channelId.value) return
  const nextStatus = key.status === 'active' ? 'disabled' : 'active'
  togglingId.value = key.id
  error.value = ''
  notice.value = ''
  lastImportedAccountId.value = null
  try {
    const updated = await runWithStepUp(() => updateUpstreamAPIKey(channelId.value!, key.id, { status: nextStatus }))
    if (!updated) return
    notice.value = t('upstreamChannels.apiKeys.statusToggled', { status: statusBadgeLabel(nextStatus) })
    await load()
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.saveFailed'))
  } finally {
    togglingId.value = null
  }
}

async function reveal(key: UpstreamAPIKey) {
  if (!channelId.value) return
  error.value = ''
  try {
    const result = await runWithStepUp(() => revealUpstreamAPIKey(channelId.value!, key.id))
    if (!result) return
    setRevealed(result.key)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.revealFailed'))
  }
}

async function revealAndCopy(key: UpstreamAPIKey) {
  if (!channelId.value) return
  error.value = ''
  try {
    const result = await runWithStepUp(() => revealUpstreamAPIKey(channelId.value!, key.id))
    if (!result) return
    await copyText(result.key)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.revealFailed'))
  }
}

const cachedCreateDefaults = ref<APIKeyAccountCreateDefaults>(defaultAPIKeyAccountCreateDefaults())

function applyCreateDefaultsToImportForm(defaults: APIKeyAccountCreateDefaults) {
  importForm.pool_mode = defaults.pool_mode_enabled
  importForm.upstream_billing_probe_enabled = defaults.upstream_billing_probe_enabled
  importForm.upstream_billing_rate_sync_enabled =
    defaults.upstream_billing_probe_enabled && defaults.upstream_billing_rate_sync_enabled
  importForm.balance_alert_enabled = defaults.upstream_balance_alert_enabled
  importForm.balance_alert_threshold = String(defaults.upstream_balance_alert_threshold)
}

function openImport(key: UpstreamAPIKey) {
  const openSeq = ++importOpSeq
  importing.value = false
  const ch = selectedChannel.value
  importTarget.value = key
  importForm.name = ch ? `${ch.name} - ${key.name || `#${key.id}`}` : key.name || `#${key.id}`
  importForm.platform = isNewAPI.value ? 'openai' : 'anthropic'
  importForm.base_url = (ch?.site_url || '').replace(/\/+$/, '')
  importForm.concurrency = 5
  importForm.priority = 50
  applyCreateDefaultsToImportForm(cachedCreateDefaults.value)
  importError.value = ''
  if (typeof accountsAPI.getAPIKeyAccountCreateDefaults === 'function') {
    void Promise.resolve(accountsAPI.getAPIKeyAccountCreateDefaults()).then((loaded) => {
      if (!loaded) return
      const merged = { ...defaultAPIKeyAccountCreateDefaults(), ...loaded }
      cachedCreateDefaults.value = merged
      if (openSeq === importOpSeq && importTarget.value?.id === key.id) {
        applyCreateDefaultsToImportForm(merged)
      }
    }).catch(() => {
      // Keep built-in defaults when optional create-defaults endpoint is unavailable.
    })
  }
}

function closeImport() {
  importOpSeq++
  importing.value = false
  importTarget.value = null
  importError.value = ''
}

async function confirmImport() {
  if (!channelId.value || !importTarget.value) return
  const opId = ++importOpSeq
  const cid = channelId.value
  const target = importTarget.value
  const parsedPriority = String(importForm.priority ?? '').trim() === '' ? NaN : Number(importForm.priority)
  const rawThreshold = String(importForm.balance_alert_threshold ?? '').trim()
  const parsedThreshold = rawThreshold === '' ? null : Number(rawThreshold)
  const baseAlertDefaults = balanceAlertConfigFromCreateDefaults(cachedCreateDefaults.value)
  const alertValidation = buildValidatedUpstreamBalanceAlertPayload(
    {
      ...baseAlertDefaults,
      enabled: importForm.balance_alert_enabled,
      threshold: parsedThreshold != null && Number.isFinite(parsedThreshold) ? parsedThreshold : null,
    },
    (msg) => { importError.value = msg },
    t
  )
  if (!alertValidation.ok) return
  const probeEnabled = importForm.upstream_billing_probe_enabled
  const rateSyncEnabled = probeEnabled && importForm.upstream_billing_rate_sync_enabled
  const snapshot = {
    name: importForm.name.trim(),
    platform: importForm.platform,
    base_url: importForm.base_url.trim().replace(/\/+$/, ''),
    concurrency: Math.max(1, Number(importForm.concurrency) || 5),
    priority: Number.isFinite(parsedPriority) ? Math.max(0, parsedPriority) : 50,
    pool_mode: importForm.pool_mode,
    pool_mode_retry_count: cachedCreateDefaults.value.pool_mode_retry_count,
    upstream_billing_probe_enabled: probeEnabled,
    upstream_billing_rate_sync_enabled: rateSyncEnabled,
    upstream_balance_alert: alertValidation.payload,
    upstream_rate_guard: cachedCreateDefaults.value.upstream_rate_guard_enabled
      ? {
          enabled: true,
          mode: cachedCreateDefaults.value.upstream_rate_guard_mode,
          auto_resume: cachedCreateDefaults.value.upstream_rate_guard_auto_resume,
          ...(cachedCreateDefaults.value.upstream_rate_guard_max_rate_multiplier != null
            ? { max_rate_multiplier: cachedCreateDefaults.value.upstream_rate_guard_max_rate_multiplier }
            : {}),
        }
      : undefined,
  }
  importing.value = true
  importError.value = ''
  try {
    const created = await runWithStepUp(async () => {
      const revealedKey = await revealUpstreamAPIKey(cid, target.id)
      if (opId !== importOpSeq || !revealedKey?.key) return null
      return accountsAPI.create({
        name: snapshot.name,
        platform: snapshot.platform,
        type: 'apikey',
        credentials: {
          api_key: revealedKey.key,
          base_url: snapshot.base_url,
          pool_mode: snapshot.pool_mode,
          ...(snapshot.pool_mode ? { pool_mode_retry_count: snapshot.pool_mode_retry_count } : {}),
        },
        extra: {
          upstream_balance_alert: snapshot.upstream_balance_alert,
          ...(snapshot.upstream_rate_guard ? { upstream_rate_guard: snapshot.upstream_rate_guard } : {}),
        },
        concurrency: snapshot.concurrency,
        priority: snapshot.priority,
        upstream_billing_probe_enabled: snapshot.upstream_billing_probe_enabled,
        upstream_billing_rate_sync_enabled: snapshot.upstream_billing_rate_sync_enabled,
      })
    })
    if (opId !== importOpSeq || !created) return
    lastImportedAccountId.value = created.id
    notice.value = t('upstreamChannels.apiKeys.importSuccess', { name: created.name, id: created.id })
    importTarget.value = null
  } catch (err) {
    if (opId !== importOpSeq) return
    importError.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.importFailed'))
  } finally {
    if (opId === importOpSeq) importing.value = false
  }
}

function askDelete(key: UpstreamAPIKey) {
  deleteTarget.value = key
}

async function confirmDelete() {
  if (!channelId.value || !deleteTarget.value) return
  const target = deleteTarget.value
  deleting.value = true
  error.value = ''
  notice.value = ''
  lastImportedAccountId.value = null
  try {
    const deleted = await runWithStepUp(() => deleteUpstreamAPIKey(channelId.value!, target.id))
    if (!deleted) return
    notice.value = t('upstreamChannels.apiKeys.deleted')
    deleteTarget.value = null
    await load()
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.apiKeys.deleteFailed'))
  } finally {
    deleting.value = false
  }
}

let searchTimer: ReturnType<typeof setTimeout> | undefined
let resettingGroupForChannel = false
watch(channelId, (nextId, prevId) => {
  if (nextId === prevId) return
  page.value = 1
  if (groupFilter.value !== 'all') {
    resettingGroupForChannel = true
    groupFilter.value = 'all'
    queueMicrotask(() => { resettingGroupForChannel = false })
  }
  clearRevealed()
  void loadGroups()
  void load(1)
})
watch([statusFilter, groupFilter], () => {
  if (resettingGroupForChannel) return
  page.value = 1
  void load(1)
})
watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    page.value = 1
    void load(1)
  }, 300)
})

onMounted(async () => {
  const list = await workspace.ensureChannels()
  if (!channelId.value && list.length) {
    workspace.selectChannel(list[0].id)
  } else if (channelId.value) {
    void loadGroups()
    void load(1)
  }
})
onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
  clearRevealed()
})
</script>

<template>
  <div class="flex flex-col gap-4">
    <PageToolbar>
      <template #left>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Select
            v-model="channelId"
            :options="channelOptions"
            :searchable="false"
            size="sm"
            class="min-w-48"
            :aria-label="t('upstreamChannels.common.upstream')"
          />
          <UBadge
            v-if="selectedChannel"
            :color="isNewAPI ? 'primary' : 'neutral'"
            :variant="isNewAPI ? 'soft' : 'subtle'"
            size="sm"
          >
            {{ isNewAPI ? t('upstreamChannels.siteKind.newapi') : t('upstreamChannels.siteKind.sub2api') }}
          </UBadge>
          <UInput
            v-model="search"
            icon="i-lucide-search"
            class="w-full sm:w-56"
            :placeholder="t('upstreamChannels.apiKeys.searchPlaceholder')"
          />
        </div>
      </template>
      <template #right>
        <div class="flex w-full flex-wrap items-center justify-start gap-2 sm:w-auto sm:justify-end">
          <Select
            v-model="statusFilter"
            :options="statusFilterOptions"
            :searchable="false"
            size="sm"
            class="min-w-28"
            :aria-label="t('upstreamChannels.common.status')"
          />
          <UButton
            icon="i-lucide-refresh-cw"
            color="neutral"
            variant="outline"
            :label="t('upstreamChannels.common.refresh')"
            :loading="loading"
            :disabled="!channelId"
            @click="load(1)"
          />
          <UButton
            icon="i-lucide-plus"
            class="rounded-xl"
            :disabled="!channelId"
            :label="t('upstreamChannels.apiKeys.newKey')"
            @click="openCreate"
          />
        </div>
      </template>
    </PageToolbar>

    <UAlert
      v-if="!channelId"
      color="neutral"
      variant="subtle"
      icon="i-lucide-info"
      :title="t('upstreamChannels.apiKeys.noChannelHint')"
    />
    <UAlert v-if="error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="error" />
    <UAlert v-if="notice" color="success" variant="subtle" icon="i-lucide-check-circle-2" :title="notice" />
    <UAlert
      v-if="revealed"
      color="warning"
      variant="subtle"
      icon="i-lucide-key-round"
      :title="t('upstreamChannels.apiKeys.revealedTitle')"
    >
      <div class="mt-1 flex flex-wrap items-center gap-2">
        <code class="wrap-anywhere rounded bg-elevated px-2 py-1 text-xs">{{ revealed }}</code>
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="t('upstreamChannels.common.hide')"
          @click="revealed = ''"
        />
      </div>
    </UAlert>

    <div class="card overflow-hidden rounded-xl">
      <div class="divide-y divide-default md:hidden">
        <article v-for="key in rows" :key="`mobile-${key.id}`" class="space-y-2.5 p-3.5 text-sm">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <p class="font-medium tabular-nums text-highlighted">{{ key.name || `#${key.id}` }}</p>
              <p v-if="key.key_masked" class="mt-0.5 break-all font-mono text-xs text-muted">{{ key.key_masked }}</p>
            </div>
            <UBadge :color="statusBadgeColor(key.status)" size="sm" variant="subtle" class="shrink-0">
              {{ statusBadgeLabel(key.status) }}
            </UBadge>
          </div>
          <div class="space-y-1 text-xs tabular-nums">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="whitespace-nowrap text-muted">
                {{ t('upstreamChannels.apiKeys.colGroup') }}:
                <span class="text-highlighted">{{ key.group_name || (key.group_id ? `#${key.group_id}` : '—') }}</span>
                <span v-if="key.group_ratio"> × {{ key.group_ratio }}</span>
              </span>
              <span class="text-muted">
                {{ t('upstreamChannels.apiKeys.expires') }}:
                {{ key.expires_at ? formatTime(key.expires_at) : t('upstreamChannels.common.never') }}
              </span>
            </div>
            <div class="text-highlighted">
              <template v-if="isNewAPI">
                <p v-if="key.unlimited_quota">
                  {{ t('upstreamChannels.common.unlimited') }}
                  <span class="text-muted"> · {{ t('upstreamChannels.apiKeys.used') }} ${{ formatMoney(key.quota_used) }}</span>
                </p>
                <p v-else>
                  ${{ formatMoney(key.quota_used) }} / ${{ formatMoney(key.quota) }}
                  <span class="text-muted"> · {{ t('upstreamChannels.apiKeys.remain') }} ${{ formatMoney(key.remain_quota ?? Math.max(0, key.quota - key.quota_used)) }}</span>
                </p>
              </template>
              <p v-else>
                {{ formatMoney(key.quota_used) }} / {{ key.quota > 0 ? formatMoney(key.quota) : t('upstreamChannels.common.unlimited') }}
              </p>
            </div>
            <p v-if="!isNewAPI" class="text-muted">
              5h {{ formatMoney(key.rate_limit_5h) }} · 1d {{ formatMoney(key.rate_limit_1d) }} · 7d {{ formatMoney(key.rate_limit_7d) }}
            </p>
            <p v-if="key.ip_whitelist?.length" class="text-muted">{{ t('upstreamChannels.apiKeys.allowIps') }}: {{ key.ip_whitelist.join(', ') }}</p>
            <p v-if="key.ip_blacklist?.length" class="text-muted">{{ t('upstreamChannels.apiKeys.denyIps') }}: {{ key.ip_blacklist.join(', ') }}</p>
          </div>
          <div class="flex flex-wrap gap-1.5 border-t border-default/60 pt-2">
            <UButton
              v-if="key.status === 'active' || key.status === 'disabled'"
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :loading="togglingId === key.id"
              :label="key.status === 'active' ? t('upstreamChannels.apiKeys.disable') : t('upstreamChannels.apiKeys.enable')"
              @click="toggleStatus(key)"
            />
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              class="min-h-9"
              :label="t('upstreamChannels.apiKeys.importPool')"
              @click="openImport(key)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :label="t('upstreamChannels.apiKeys.reveal')"
              @click="reveal(key)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :label="t('upstreamChannels.common.edit')"
              @click="openEdit(key)"
            />
            <UButton
              size="xs"
              color="error"
              variant="outline"
              class="min-h-9"
              :label="t('upstreamChannels.common.delete')"
              @click="askDelete(key)"
            />
          </div>
        </article>
        <p v-if="!rows.length && !loading" class="p-8 text-center text-sm text-muted">
          {{ channelId ? t('upstreamChannels.apiKeys.empty') : t('upstreamChannels.apiKeys.pickChannelFirst') }}
        </p>
      </div>

      <div class="hidden overflow-x-auto md:block">
      <table class="w-full min-w-[920px] text-sm">
        <thead>
          <tr class="border-b border-default text-left text-xs text-muted">
            <th class="p-3 font-medium">{{ t('upstreamChannels.apiKeys.colName') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.apiKeys.colGroup') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.apiKeys.colQuota') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.apiKeys.colLimits') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.apiKeys.colStatus') }}</th>
            <th class="p-3 text-right font-medium">{{ t('upstreamChannels.apiKeys.colActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="key in rows" :key="key.id" class="border-b border-default last:border-b-0 align-top">
            <td class="p-3">
              <p class="font-medium tabular-nums text-highlighted">{{ key.name || `#${key.id}` }}</p>
              <p v-if="key.key_masked" class="mt-0.5 font-mono text-xs text-muted">{{ key.key_masked }}</p>
              <p class="mt-0.5 text-xs tabular-nums text-muted">
                {{ t('upstreamChannels.apiKeys.expires') }}:
                {{ key.expires_at ? formatTime(key.expires_at) : t('upstreamChannels.common.never') }}
                <span v-if="key.last_used_at">
                  · {{ t('upstreamChannels.apiKeys.lastUsed') }} {{ formatTime(key.last_used_at) }}
                </span>
              </p>
            </td>
            <td class="whitespace-nowrap p-3 text-xs">
              {{ key.group_name || (key.group_id ? `#${key.group_id}` : '—') }}
              <span v-if="key.group_ratio" class="text-muted"> × {{ key.group_ratio }}</span>
            </td>
            <td class="p-3 text-xs tabular-nums">
              <template v-if="isNewAPI">
                <p v-if="key.unlimited_quota">
                  {{ t('upstreamChannels.common.unlimited') }}
                  <span class="text-muted"> · {{ t('upstreamChannels.apiKeys.used') }} ${{ formatMoney(key.quota_used) }}</span>
                </p>
                <p v-else>
                  ${{ formatMoney(key.quota_used) }} / ${{ formatMoney(key.quota) }}
                  <span class="text-muted"> · {{ t('upstreamChannels.apiKeys.remain') }} ${{ formatMoney(key.remain_quota ?? Math.max(0, key.quota - key.quota_used)) }}</span>
                </p>
              </template>
              <p v-else>
                {{ formatMoney(key.quota_used) }} / {{ key.quota > 0 ? formatMoney(key.quota) : t('upstreamChannels.common.unlimited') }}
              </p>
            </td>
            <td class="p-3 text-xs tabular-nums text-muted">
              <template v-if="!isNewAPI">
                <p>5h {{ formatMoney(key.rate_limit_5h) }} · 1d {{ formatMoney(key.rate_limit_1d) }} · 7d {{ formatMoney(key.rate_limit_7d) }}</p>
                <p>{{ t('upstreamChannels.apiKeys.used') }} {{ formatMoney(key.usage_5h) }} / {{ formatMoney(key.usage_1d) }} / {{ formatMoney(key.usage_7d) }}</p>
              </template>
              <p v-if="key.ip_whitelist?.length">{{ t('upstreamChannels.apiKeys.allowIps') }}: {{ key.ip_whitelist.join(', ') }}</p>
              <p v-if="key.ip_blacklist?.length">{{ t('upstreamChannels.apiKeys.denyIps') }}: {{ key.ip_blacklist.join(', ') }}</p>
              <span v-if="isNewAPI && !key.ip_whitelist?.length && !key.ip_blacklist?.length">—</span>
            </td>
            <td class="p-3">
              <UBadge :color="statusBadgeColor(key.status)" size="sm" variant="subtle">
                {{ statusBadgeLabel(key.status) }}
              </UBadge>
            </td>
            <td class="p-3">
              <div class="flex flex-wrap justify-end gap-1">
                <UButton
                  v-if="key.status === 'active' || key.status === 'disabled'"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :loading="togglingId === key.id"
                  :label="key.status === 'active' ? t('upstreamChannels.apiKeys.disable') : t('upstreamChannels.apiKeys.enable')"
                  data-test="toggle-key-status"
                  @click="toggleStatus(key)"
                />
                <UButton
                  size="xs"
                  color="primary"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.apiKeys.importPool')"
                  data-test="import-key-btn"
                  @click="openImport(key)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.apiKeys.reveal')"
                  @click="reveal(key)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.common.edit')"
                  @click="openEdit(key)"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.common.delete')"
                  @click="askDelete(key)"
                />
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
      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default p-3 text-sm text-muted">
        <span class="tabular-nums">{{ t('upstreamChannels.apiKeys.countSummary', { total }) }}</span>
        <div class="flex items-center gap-2">
          <UButton
            icon="i-lucide-chevron-left"
            color="neutral"
            variant="ghost"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page <= 1"
            :aria-label="t('upstreamChannels.common.prevPage')"
            @click="load(page - 1)"
          />
          <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
          <UButton
            icon="i-lucide-chevron-right"
            color="neutral"
            variant="ghost"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page >= pages"
            :aria-label="t('upstreamChannels.common.nextPage')"
            @click="load(page + 1)"
          />
        </div>
      </div>
    </div>

    <!-- Create / Edit Key Dialog -->
    <BaseDialog
      :show="dialogOpen"
      :title="editingKey ? t('upstreamChannels.apiKeys.dialogEditTitle') : t('upstreamChannels.apiKeys.dialogCreateTitle')"
      @close="dialogOpen = false"
    >
      <div class="space-y-4">
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.fieldName') }}
            <UInput v-model="form.name" class="mt-1 w-full" />
          </label>
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.apiKeys.fieldGroup') }}</span>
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
          </div>

          <label v-if="!editingKey && !isNewAPI" class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.fieldCustomKey') }}
            <UInput v-model="form.custom_key" class="mt-1 w-full" autocomplete="off" />
          </label>

          <div v-if="editingKey" class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.common.status') }}</span>
            <Select
              v-model="form.status"
              :options="keyStatusOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.common.status')"
            />
          </div>

          <label v-if="isNewAPI" class="inline-flex items-center gap-2 self-end pb-2 text-sm">
            <USwitch v-model="form.unlimited_quota" />
            <span>{{ t('upstreamChannels.apiKeys.fieldUnlimitedQuota') }}</span>
          </label>

          <label v-if="!isNewAPI || !form.unlimited_quota" class="text-xs text-muted">
            {{ isNewAPI ? t('upstreamChannels.apiKeys.fieldNewAPIQuota') : t('upstreamChannels.apiKeys.fieldQuota') }}
            <UInput v-model.number="form.quota" type="number" min="0" step="0.01" class="mt-1 w-full" />
          </label>

          <label v-if="!editingKey" class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.fieldExpiresDays') }}
            <UInput v-model.number="form.expires_in_days" type="number" min="0" step="1" class="mt-1 w-full" />
          </label>
          <label v-else class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.fieldExpiresAt') }}
            <UInput v-model="form.expires_at" type="datetime-local" class="mt-1 w-full" />
          </label>
        </div>

        <div v-if="!isNewAPI" class="grid gap-3 sm:grid-cols-3">
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.limit5h') }}
            <UInput v-model.number="form.rate_limit_5h" type="number" min="0" step="0.01" class="mt-1 w-full" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.limit1d') }}
            <UInput v-model.number="form.rate_limit_1d" type="number" min="0" step="0.01" class="mt-1 w-full" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.limit7d') }}
            <UInput v-model.number="form.rate_limit_7d" type="number" min="0" step="0.01" class="mt-1 w-full" />
          </label>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <label class="text-xs text-muted" :class="isNewAPI ? 'sm:col-span-2' : ''">
            {{ t('upstreamChannels.apiKeys.ipWhitelist') }}
            <UInput v-model="form.ip_whitelist" class="mt-1 w-full" />
          </label>
          <label v-if="!isNewAPI" class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.ipBlacklist') }}
            <UInput v-model="form.ip_blacklist" class="mt-1 w-full" />
          </label>
        </div>

        <div v-if="editingKey && !isNewAPI" class="flex flex-wrap gap-4 text-sm">
          <label class="inline-flex items-center gap-2">
            <USwitch v-model="form.reset_quota" />
            <span>{{ t('upstreamChannels.apiKeys.resetQuota') }}</span>
          </label>
          <label class="inline-flex items-center gap-2">
            <USwitch v-model="form.reset_rate_limit_usage" />
            <span>{{ t('upstreamChannels.apiKeys.resetRateLimit') }}</span>
          </label>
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
        <p class="text-xs leading-5 text-muted">{{ t('upstreamChannels.apiKeys.importDescription') }}</p>
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.importAccountName') }}
            <UInput v-model="importForm.name" class="mt-1 w-full" />
          </label>
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.apiKeys.importPlatform') }}</span>
            <Select
              v-model="importForm.platform"
              :options="importPlatformOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.apiKeys.importPlatform')"
            />
          </div>
          <label class="text-xs text-muted sm:col-span-2">
            {{ t('upstreamChannels.apiKeys.importBaseUrl') }}
            <UInput v-model="importForm.base_url" class="mt-1 w-full" placeholder="https://api.example.com" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.importConcurrency') }}
            <UInput v-model.number="importForm.concurrency" type="number" min="1" step="1" class="mt-1 w-full" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.apiKeys.importPriority') }}
            <UInput v-model.number="importForm.priority" type="number" min="0" step="1" class="mt-1 w-full" />
          </label>
        </div>
        <div class="space-y-2.5 rounded-xl border border-default bg-default/40 p-3">
          <label class="flex items-center justify-between gap-3 text-sm">
            <span>{{ t('upstreamChannels.apiKeys.importPoolModeToggle') }}</span>
            <USwitch
              v-model="importForm.pool_mode"
              data-test="import-pool-mode-switch"
            />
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
            <label v-if="importForm.balance_alert_enabled" class="block text-xs text-muted">
              {{ t('upstreamChannels.apiKeys.importBalanceAlertThreshold') }}
              <UInput
                v-model="importForm.balance_alert_threshold"
                type="number"
                min="0"
                max="10000000"
                step="any"
                class="mt-1 w-full"
                data-test="import-balance-alert-threshold"
              />
            </label>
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

    <!-- 上游子密钥的创建/修改/删除/明文回读/导入走 step-up 2FA 弹窗 -->
    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import accountsAPI from '@/api/admin/accounts'
import {
  DEFAULT_POOL_MODE_RETRY_COUNT,
  DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD,
  buildValidatedUpstreamBalanceAlertPayload,
  defaultCreateUpstreamBalanceAlertConfig,
} from '@/components/account/upstreamBillingDefaults'
import type { AccountPlatform } from '@/types'
import {
  createUpstreamAPIKey,
  deleteUpstreamAPIKey,
  listChannels,
  listUpstreamAPIKeyGroups,
  listUpstreamAPIKeys,
  revealUpstreamAPIKey,
  updateUpstreamAPIKey,
  type UpstreamAPIKey,
  type UpstreamAPIKeyGroup,
  type UpstreamChannel,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const stepUp = useStepUp()

const channels = ref<UpstreamChannel[]>([])
const channelId = ref<number | null>(null)
const rows = ref<UpstreamAPIKey[]>([])
const groups = ref<UpstreamAPIKeyGroup[]>([])
const groupsLoadFailed = ref(false)
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const pageSize = 20
const search = ref('')
const statusFilter = ref('all')
const loading = ref(false)
const error = ref('')
const notice = ref('')
const revealed = ref('')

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

function handleImportProbeChange(enabled: boolean) {
  importForm.upstream_billing_probe_enabled = enabled
  if (!enabled) {
    importForm.upstream_billing_rate_sync_enabled = false
  }
}

function handleImportRateSyncChange(enabled: boolean) {
  importForm.upstream_billing_rate_sync_enabled = enabled
  if (enabled) {
    importForm.upstream_billing_probe_enabled = true
  }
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

const selectedChannel = computed(() => channels.value.find(c => c.id === channelId.value) ?? null)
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

const importPlatformOptions: { label: string; value: AccountPlatform }[] = [
  { label: 'OpenAI', value: 'openai' },
  { label: 'Anthropic', value: 'anthropic' },
  { label: 'Gemini', value: 'gemini' },
  { label: 'DeepSeek', value: 'deepseek' },
  { label: 'Kimi', value: 'kimi' },
  { label: 'Zhipu', value: 'zhipu' },
  { label: 'MiniMax', value: 'minimax' },
  { label: 'Grok', value: 'grok' },
]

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

async function withStepUp<T>(action: () => Promise<T>): Promise<T | undefined> {
  try {
    return await stepUp.run(action)
  } catch (err) {
    if (isStepUpCancelled(err)) {
      notice.value = t('upstreamChannels.stepUp.cancelled')
      return undefined
    }
    if (isStepUpBlocked(err)) {
      error.value =
        stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('upstreamChannels.stepUp.adminApiKeyForbidden')
          : t('upstreamChannels.stepUp.totpRequired')
      return undefined
    }
    throw err
  }
}

function statusBadgeColor(status?: string): 'success' | 'neutral' | 'warning' | 'error' {
  switch (status) {
    case 'active':
      return 'success'
    case 'expired':
      return 'warning'
    case 'quota_exhausted':
      return 'error'
    default:
      return 'neutral'
  }
}

function statusBadgeLabel(status?: string): string {
  switch (status) {
    case 'active':
      return t('upstreamChannels.common.active')
    case 'disabled':
      return t('upstreamChannels.common.disabled')
    case 'expired':
      return t('upstreamChannels.common.expired')
    case 'quota_exhausted':
      return t('upstreamChannels.common.quotaExhausted')
    default:
      return status || '—'
  }
}

function formatTime(value?: string | null): string {
  return value ? new Date(value).toLocaleString() : '—'
}
function formatMoney(value?: number | null): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—'
  return value.toFixed(2)
}
function reason(err: unknown, fallback: string): string {
  const candidate = err as { message?: string }
  return candidate?.message || fallback
}
function splitList(value: string): string[] {
  return value
    .split(/[,\n]/)
    .map(item => item.trim())
    .filter(Boolean)
}

async function loadChannels() {
  try {
    const result = await withStepUp(() => listChannels({ page: 1, pageSize: 100 }))
    if (!result) return
    channels.value = result.items ?? []
    if (!channelId.value && channels.value.length) channelId.value = channels.value[0].id
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.loadFailed'))
  }
}

async function loadGroups() {
  const currentChannelId = channelId.value
  if (!currentChannelId) return
  groupsLoadFailed.value = false
  try {
    const result = await withStepUp(() => listUpstreamAPIKeyGroups(currentChannelId))
    if (!result) return
    groups.value = result.items ?? []
  } catch {
    groups.value = []
    groupsLoadFailed.value = true
  }
}

async function load(pageValue = page.value) {
  if (!channelId.value) return
  loading.value = true
  error.value = ''
  try {
    const result = await withStepUp(() =>
      listUpstreamAPIKeys(channelId.value!, {
        page: pageValue,
        pageSize,
        search: search.value,
        status: statusFilter.value === 'all' ? '' : statusFilter.value,
      })
    )
    if (!result) return
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.apiKeys.loadFailed'))
  } finally {
    loading.value = false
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
  error.value = ''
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
    expires_at: key.expires_at ? new Date(key.expires_at).toISOString().slice(0, 16) : '',
    rate_limit_5h: key.rate_limit_5h,
    rate_limit_1d: key.rate_limit_1d,
    rate_limit_7d: key.rate_limit_7d,
    ip_whitelist: (key.ip_whitelist ?? []).join(', '),
    ip_blacklist: (key.ip_blacklist ?? []).join(', '),
    reset_quota: false,
    reset_rate_limit_usage: false,
  })
  error.value = ''
  dialogOpen.value = true
}

async function save() {
  if (!channelId.value) return
  saving.value = true
  error.value = ''
  try {
    if (editingKey.value) {
      let updatePayload: Record<string, unknown>
      if (isNewAPI.value) {
        const key = editingKey.value
        const quotaChanged =
          form.unlimited_quota !== initialEditUnlimited.value ||
          (!form.unlimited_quota && Number(form.quota) !== Number(initialEditQuota.value))
        const initialExpires = key.expires_at ? new Date(key.expires_at).toISOString().slice(0, 16) : ''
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
            expires_at: form.expires_at ? new Date(form.expires_at).toISOString() : '',
            ip_whitelist: splitList(form.ip_whitelist),
          }
          if (statusChanged) {
            updatePayload.status = form.status
          }
          if (quotaChanged) {
            updatePayload.unlimited_quota = form.unlimited_quota
            if (!form.unlimited_quota) {
              updatePayload.remain_quota = form.quota
            }
          }
        }
      } else {
        updatePayload = {
          name: form.name,
          group_id: form.group_id,
          status: form.status,
          quota: form.quota,
          expires_at: form.expires_at ? new Date(form.expires_at).toISOString() : null,
          ip_whitelist: splitList(form.ip_whitelist),
          ip_blacklist: splitList(form.ip_blacklist),
          reset_quota: form.reset_quota,
          reset_rate_limit_usage: form.reset_rate_limit_usage,
          rate_limit_5h: form.rate_limit_5h,
          rate_limit_1d: form.rate_limit_1d,
          rate_limit_7d: form.rate_limit_7d,
        }
      }
      const updated = await withStepUp(() => updateUpstreamAPIKey(channelId.value!, editingKey.value!.id, updatePayload))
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
      const created = await withStepUp(() => createUpstreamAPIKey(channelId.value!, createPayload))
      if (!created) return
      notice.value = t('upstreamChannels.apiKeys.created')
    }
    dialogOpen.value = false
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.apiKeys.saveFailed'))
  } finally {
    saving.value = false
  }
}

async function toggleStatus(key: UpstreamAPIKey) {
  if (!channelId.value) return
  const nextStatus = key.status === 'active' ? 'disabled' : 'active'
  togglingId.value = key.id
  error.value = ''
  try {
    const updated = await withStepUp(() => updateUpstreamAPIKey(channelId.value!, key.id, { status: nextStatus }))
    if (!updated) return
    notice.value = t('upstreamChannels.apiKeys.statusToggled', {
      status: statusBadgeLabel(nextStatus),
    })
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.apiKeys.saveFailed'))
  } finally {
    togglingId.value = null
  }
}

async function reveal(key: UpstreamAPIKey) {
  if (!channelId.value) return
  try {
    const result = await withStepUp(() => revealUpstreamAPIKey(channelId.value!, key.id))
    if (!result) return
    revealed.value = result.key
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.apiKeys.revealFailed'))
  }
}

function openImport(key: UpstreamAPIKey) {
  importOpSeq++
  importing.value = false
  const ch = selectedChannel.value
  importTarget.value = key
  importForm.name = ch ? `${ch.name} - ${key.name || `#${key.id}`}` : key.name || `#${key.id}`
  importForm.platform = isNewAPI.value ? 'openai' : 'anthropic'
  importForm.base_url = (ch?.site_url || '').replace(/\/+$/, '')
  importForm.concurrency = 5
  importForm.priority = 50
  importForm.pool_mode = true
  importForm.upstream_billing_probe_enabled = true
  importForm.upstream_billing_rate_sync_enabled = true
  importForm.balance_alert_enabled = true
  importForm.balance_alert_threshold = String(DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD)
  error.value = ''
}

function closeImport() {
  importOpSeq++
  importing.value = false
  importTarget.value = null
}

async function confirmImport() {
  if (!channelId.value || !importTarget.value) return
  const opId = ++importOpSeq
  const cid = channelId.value
  const target = importTarget.value
  const parsedPriority = String(importForm.priority ?? '').trim() === '' ? NaN : Number(importForm.priority)
  const rawThreshold = String(importForm.balance_alert_threshold ?? '').trim()
  const parsedThreshold = rawThreshold === '' ? null : Number(rawThreshold)
  const alertValidation = buildValidatedUpstreamBalanceAlertPayload(
    {
      ...defaultCreateUpstreamBalanceAlertConfig(),
      enabled: importForm.balance_alert_enabled,
      threshold: parsedThreshold != null && Number.isFinite(parsedThreshold) ? parsedThreshold : null,
      auto_pause_enabled: false,
      auto_pause_threshold: null,
      auto_resume_enabled: false,
    },
    (msg) => {
      error.value = msg
    },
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
    upstream_billing_probe_enabled: probeEnabled,
    upstream_billing_rate_sync_enabled: rateSyncEnabled,
    upstream_balance_alert: alertValidation.payload,
  }
  importing.value = true
  error.value = ''
  try {
    const revealedKey = await withStepUp(() => revealUpstreamAPIKey(cid, target.id))
    if (opId !== importOpSeq || !revealedKey?.key) return
    const created = await withStepUp(() =>
      accountsAPI.create({
        name: snapshot.name,
        platform: snapshot.platform,
        type: 'apikey',
        credentials: {
          api_key: revealedKey.key,
          base_url: snapshot.base_url,
          pool_mode: snapshot.pool_mode,
          ...(snapshot.pool_mode ? { pool_mode_retry_count: DEFAULT_POOL_MODE_RETRY_COUNT } : {}),
        },
        extra: {
          upstream_balance_alert: snapshot.upstream_balance_alert,
        },
        concurrency: snapshot.concurrency,
        priority: snapshot.priority,
        upstream_billing_probe_enabled: snapshot.upstream_billing_probe_enabled,
        upstream_billing_rate_sync_enabled: snapshot.upstream_billing_rate_sync_enabled,
      })
    )
    if (opId !== importOpSeq || !created) return
    notice.value = t('upstreamChannels.apiKeys.importSuccess', { name: created.name, id: created.id })
    importTarget.value = null
  } catch (err) {
    if (opId !== importOpSeq) return
    error.value = reason(err, t('upstreamChannels.apiKeys.importFailed'))
  } finally {
    if (opId === importOpSeq) {
      importing.value = false
    }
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
  try {
    const deleted = await withStepUp(() => deleteUpstreamAPIKey(channelId.value!, target.id))
    if (!deleted) return
    notice.value = t('upstreamChannels.apiKeys.deleted')
    deleteTarget.value = null
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.apiKeys.deleteFailed'))
  } finally {
    deleting.value = false
  }
}

let searchTimer: ReturnType<typeof setTimeout> | undefined
watch(channelId, () => {
  page.value = 1
  revealed.value = ''
  void loadGroups()
  void load(1)
})
watch(statusFilter, () => {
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
  await loadChannels()
  await loadGroups()
  await load(1)
})
</script>

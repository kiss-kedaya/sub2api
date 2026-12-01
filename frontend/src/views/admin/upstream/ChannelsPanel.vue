<template>
  <div class="flex flex-col gap-4">
    <PageToolbar>
      <template #left>
        <UInput
          v-model="search"
          icon="i-lucide-search"
          class="w-full sm:w-64"
          :placeholder="t('upstreamChannels.channels.searchPlaceholder')"
          :aria-label="t('upstreamChannels.channels.searchAria')"
        />
      </template>
      <template #right>
        <div class="flex w-full flex-wrap items-center justify-start gap-2 sm:w-auto sm:justify-end">
          <Select
            v-model="siteKindFilter"
            :options="siteKindFilterOptions"
            :searchable="false"
            size="sm"
            class="min-w-32"
            :aria-label="t('upstreamChannels.siteKind.label')"
          />
          <Select
            v-model="statusFilter"
            :options="statusFilterOptions"
            :searchable="false"
            size="sm"
            class="min-w-28"
            :aria-label="t('upstreamChannels.common.status')"
          />
          <UButton
            icon="i-lucide-plus"
            class="rounded-xl"
            :label="t('upstreamChannels.channels.addButton')"
            @click="openCreate"
          />
        </div>
      </template>
    </PageToolbar>

    <UAlert v-if="error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="error" />
    <UAlert v-if="notice" color="success" variant="subtle" icon="i-lucide-check-circle-2" :title="notice" />

    <div class="card overflow-hidden rounded-xl">
      <div class="divide-y divide-default md:hidden">
        <article v-for="channel in rows" :key="`mobile-${channel.id}`" class="space-y-2.5 p-3.5 text-sm">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5">
                <p class="font-medium text-highlighted">{{ channel.name }}</p>
                <UBadge
                  :color="channel.site_kind === 'newapi' ? 'primary' : 'neutral'"
                  :variant="channel.site_kind === 'newapi' ? 'soft' : 'subtle'"
                  size="sm"
                >
                  {{ siteKindLabel(channel.site_kind) }}
                </UBadge>
              </div>
              <p class="mt-0.5 break-all text-xs text-muted">{{ channel.site_url }}</p>
            </div>
            <UBadge :color="channel.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="sm" class="shrink-0">
              {{ channel.status === 'active' ? t('upstreamChannels.common.active') : t('upstreamChannels.common.disabled') }}
            </UBadge>
          </div>
          <p v-if="channel.tags?.length" class="flex flex-wrap gap-1">
            <UBadge v-for="tag in channel.tags" :key="tag" size="sm" variant="subtle" color="neutral">{{ tag }}</UBadge>
          </p>
          <div class="space-y-1 text-xs text-muted">
            <p class="text-highlighted">
              <span v-if="channel.site_kind === 'newapi' && channel.auth_user_id" class="font-mono">
                UID #{{ channel.auth_user_id }}
              </span>
              <span
                v-if="displayUsername(channel)"
                :class="channel.site_kind === 'newapi' && channel.auth_user_id ? 'ml-1.5 text-muted' : ''"
              >
                {{ displayUsername(channel) }}
              </span>
              <span v-if="!displayUsername(channel) && !(channel.site_kind === 'newapi' && channel.auth_user_id)">—</span>
            </p>
            <p>
              <template v-if="channel.site_kind === 'newapi'">
                <span v-if="channel.has_access_token">{{ t('upstreamChannels.channels.tokenStored') }}</span>
                <span v-else-if="channel.has_password">{{ t('upstreamChannels.channels.passwordStored') }}</span>
                <span v-else>{{ t('upstreamChannels.channels.noCredential') }}</span>
              </template>
              <template v-else>
                {{ channel.has_password ? t('upstreamChannels.channels.passwordStored') : t('upstreamChannels.channels.noCredential') }}
              </template>
              <span v-if="channel.turnstile_enabled">
                · {{ t('upstreamChannels.channels.captchaLabel') }} {{ channel.captcha_provider || '—' }}
              </span>
            </p>
            <p class="tabular-nums">
              {{ t('upstreamChannels.channels.sessionLabel') }}:
              <span :class="channel.has_session ? 'text-emerald-600 dark:text-emerald-400' : ''">
                {{ channel.has_session ? t('upstreamChannels.channels.signedIn') : t('upstreamChannels.channels.signedOut') }}
              </span>
              <span v-if="channel.last_login_at"> · {{ t('upstreamChannels.channels.lastLogin') }} {{ formatTime(channel.last_login_at) }}</span>
            </p>
            <p class="tabular-nums">
              {{ t('upstreamChannels.channels.announcementSync') }}:
              {{ channel.sync_announcements ? t('upstreamChannels.common.on') : t('upstreamChannels.common.off') }}
              <span v-if="channel.last_sync_at"> · {{ formatTime(channel.last_sync_at) }}</span>
            </p>
            <p v-if="channel.session_error" class="text-red-500">{{ channel.session_error }}</p>
            <p v-if="channel.last_login_error" class="text-red-500">{{ channel.last_login_error }}</p>
            <p v-if="channel.last_sync_error" class="text-red-500">{{ channel.last_sync_error }}</p>
          </div>
          <div class="flex flex-wrap gap-1.5 border-t border-default/60 pt-2">
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :loading="busyId === channel.id && busyAction === 'login'"
              :label="channel.site_kind === 'newapi' ? t('upstreamChannels.channels.testConnection') : t('upstreamChannels.channels.signIn')"
              @click="signIn(channel)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :loading="busyId === channel.id && busyAction === 'balance'"
              :label="t('upstreamChannels.channels.syncBalance')"
              @click="readBalance(channel)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-9"
              :label="t('upstreamChannels.common.edit')"
              @click="openEdit(channel)"
            />
            <UButton
              size="xs"
              color="error"
              variant="outline"
              class="min-h-9"
              :label="t('upstreamChannels.common.delete')"
              @click="askDelete(channel)"
            />
          </div>
        </article>
        <p v-if="!rows.length && !loading" class="p-8 text-center text-sm text-muted">
          {{ t('upstreamChannels.channels.empty') }}
        </p>
      </div>

      <div class="hidden overflow-x-auto md:block">
      <table class="w-full min-w-[920px] text-sm">
        <thead>
          <tr class="border-b border-default text-left text-xs text-muted">
            <th class="p-3 font-medium">{{ t('upstreamChannels.channels.colUpstream') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.channels.colAccount') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.channels.colStatus') }}</th>
            <th class="p-3 font-medium">{{ t('upstreamChannels.channels.colSessionSync') }}</th>
            <th class="p-3 text-right font-medium">{{ t('upstreamChannels.channels.colActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="channel in rows" :key="channel.id" class="border-b border-default last:border-b-0 align-top">
            <td class="p-3">
              <div class="flex flex-wrap items-center gap-2">
                <p class="font-medium text-highlighted">{{ channel.name }}</p>
                <UBadge
                  :color="channel.site_kind === 'newapi' ? 'primary' : 'neutral'"
                  :variant="channel.site_kind === 'newapi' ? 'soft' : 'subtle'"
                  size="sm"
                  data-test="site-kind-badge"
                >
                  {{ siteKindLabel(channel.site_kind) }}
                </UBadge>
              </div>
              <p class="mt-0.5 truncate text-xs text-muted">{{ channel.site_url }}</p>
              <p v-if="channel.tags?.length" class="mt-1.5 flex flex-wrap gap-1">
                <UBadge v-for="tag in channel.tags" :key="tag" size="sm" variant="subtle" color="neutral">{{ tag }}</UBadge>
              </p>
            </td>
            <td class="p-3">
              <p class="text-highlighted">
                <span v-if="channel.site_kind === 'newapi' && channel.auth_user_id" class="font-mono text-xs">
                  UID #{{ channel.auth_user_id }}
                </span>
                <span
                  v-if="displayUsername(channel)"
                  :class="channel.site_kind === 'newapi' && channel.auth_user_id ? 'ml-1.5 text-muted' : ''"
                >
                  {{ displayUsername(channel) }}
                </span>
                <span v-if="!displayUsername(channel) && !(channel.site_kind === 'newapi' && channel.auth_user_id)">—</span>
              </p>
              <p class="mt-0.5 text-xs text-muted">
                <template v-if="channel.site_kind === 'newapi'">
                  <span v-if="channel.has_access_token">{{ t('upstreamChannels.channels.tokenStored') }}</span>
                  <span v-else-if="channel.has_password">{{ t('upstreamChannels.channels.passwordStored') }}</span>
                  <span v-else>{{ t('upstreamChannels.channels.noCredential') }}</span>
                </template>
                <template v-else>
                  {{ channel.has_password ? t('upstreamChannels.channels.passwordStored') : t('upstreamChannels.channels.noCredential') }}
                </template>
                <span v-if="channel.turnstile_enabled">
                  · {{ t('upstreamChannels.channels.captchaLabel') }} {{ channel.captcha_provider || '—' }}
                </span>
              </p>
            </td>
            <td class="p-3">
              <UBadge :color="channel.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="sm">
                {{ channel.status === 'active' ? t('upstreamChannels.common.active') : t('upstreamChannels.common.disabled') }}
              </UBadge>
              <p v-if="channel.session_error" class="mt-1 text-xs text-red-500">{{ channel.session_error }}</p>
            </td>
            <td class="p-3 text-xs tabular-nums text-muted">
              <p>
                {{ t('upstreamChannels.channels.sessionLabel') }}:
                <span :class="channel.has_session ? 'text-emerald-600 dark:text-emerald-400' : ''">
                  {{ channel.has_session ? t('upstreamChannels.channels.signedIn') : t('upstreamChannels.channels.signedOut') }}
                </span>
                <span v-if="channel.session_expires_at"> · {{ formatTime(channel.session_expires_at) }}</span>
              </p>
              <p>{{ t('upstreamChannels.channels.lastLogin') }}: {{ channel.last_login_at ? formatTime(channel.last_login_at) : '—' }}</p>
              <p v-if="channel.last_login_error" class="text-red-500">{{ channel.last_login_error }}</p>
              <p>
                {{ t('upstreamChannels.channels.announcementSync') }}:
                {{ channel.sync_announcements ? t('upstreamChannels.common.on') : t('upstreamChannels.common.off') }}
                <span v-if="channel.last_sync_at"> · {{ formatTime(channel.last_sync_at) }}</span>
              </p>
              <p v-if="channel.last_sync_error" class="text-red-500">{{ channel.last_sync_error }}</p>
            </td>
            <td class="p-3">
              <div class="flex flex-wrap justify-end gap-1">
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :loading="busyId === channel.id && busyAction === 'login'"
                  :label="channel.site_kind === 'newapi' ? t('upstreamChannels.channels.testConnection') : t('upstreamChannels.channels.signIn')"
                  @click="signIn(channel)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :loading="busyId === channel.id && busyAction === 'balance'"
                  :label="t('upstreamChannels.channels.syncBalance')"
                  @click="readBalance(channel)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.common.edit')"
                  @click="openEdit(channel)"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  class="max-sm:min-h-11 pointer-coarse:min-h-11"
                  :label="t('upstreamChannels.common.delete')"
                  @click="askDelete(channel)"
                />
              </div>
            </td>
          </tr>
          <tr v-if="!rows.length && !loading">
            <td colspan="5" class="p-8 text-center text-muted">
              {{ t('upstreamChannels.channels.empty') }}
            </td>
          </tr>
        </tbody>
      </table>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default p-3 text-sm text-muted">
        <span class="tabular-nums">{{ t('upstreamChannels.channels.countSummary', { total }) }}</span>
        <div class="flex items-center gap-2">
          <UButton
            icon="i-lucide-chevron-left"
            color="neutral"
            variant="ghost"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page <= 1"
            :aria-label="t('upstreamChannels.common.prevPage')"
            @click="goPage(page - 1)"
          />
          <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
          <UButton
            icon="i-lucide-chevron-right"
            color="neutral"
            variant="ghost"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page >= pages"
            :aria-label="t('upstreamChannels.common.nextPage')"
            @click="goPage(page + 1)"
          />
        </div>
      </div>
    </div>

    <BaseDialog
      :show="dialogOpen"
      :title="editing ? t('upstreamChannels.channels.dialogEditTitle') : t('upstreamChannels.channels.dialogCreateTitle')"
      @close="closeDialog"
    >
      <div class="space-y-4">
        <UAlert
          v-if="originChangedOnEdit"
          color="warning"
          variant="subtle"
          icon="i-lucide-shield-alert"
          :title="t('upstreamChannels.channels.originChangeWarning')"
        />

        <div class="grid gap-3 sm:grid-cols-2">
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.siteKind.label') }}</span>
            <Select
              v-model="form.site_kind"
              :options="siteKindOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.siteKind.label')"
              data-test="site-kind-select"
            />
          </div>

          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldName') }}
            <UInput
              v-model="form.name"
              class="mt-1 w-full"
              :placeholder="t('upstreamChannels.channels.fieldNamePlaceholder')"
            />
          </label>

          <label class="text-xs text-muted sm:col-span-2">
            {{ t('upstreamChannels.channels.fieldSiteUrl') }}
            <UInput
              v-model="form.site_url"
              class="mt-1 w-full"
              :placeholder="t('upstreamChannels.channels.fieldSiteUrlPlaceholder')"
            />
          </label>
        </div>

        <!-- New API credential fields -->
        <div v-if="isNewAPIForm" class="space-y-3 rounded-xl border border-default bg-elevated/40 p-3.5">
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.authMode.label') }}</span>
            <Select
              v-model="form.newapi_auth_mode"
              :options="newAPIAuthModeOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.authMode.label')"
              data-test="newapi-auth-mode-select"
            />
          </div>

          <div v-if="form.newapi_auth_mode === 'token'" class="grid gap-3 sm:grid-cols-2">
            <label class="text-xs text-muted">
              {{ t('upstreamChannels.channels.fieldUserId') }}
              <UInput
                v-model="form.auth_user_id"
                type="number"
                min="1"
                step="1"
                class="mt-1 w-full"
                :placeholder="t('upstreamChannels.channels.fieldUserIdPlaceholder')"
              />
              <span class="mt-1 block text-[11px] leading-4 text-muted">
                {{ t('upstreamChannels.channels.fieldUserIdHint') }}
              </span>
            </label>
            <label class="text-xs text-muted">
              {{ t('upstreamChannels.channels.fieldAccessToken') }}
              <UInput
                v-model="form.access_token"
                type="password"
                class="mt-1 w-full"
                autocomplete="new-password"
                :placeholder="editing && editing.has_access_token && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
              />
              <span class="mt-1 block text-[11px] leading-4 text-muted">
                {{ t('upstreamChannels.channels.fieldAccessTokenHint') }}
              </span>
            </label>
            <label class="text-xs text-muted sm:col-span-2">
              {{ t('upstreamChannels.channels.fieldUsernameOptional') }}
              <UInput v-model="form.username" class="mt-1 w-full" autocomplete="off" />
            </label>
          </div>

          <div v-else class="grid gap-3 sm:grid-cols-2">
            <label class="text-xs text-muted">
              {{ t('upstreamChannels.channels.fieldUsername') }}
              <UInput v-model="form.username" class="mt-1 w-full" autocomplete="off" />
            </label>
            <label class="text-xs text-muted">
              {{ t('upstreamChannels.channels.fieldPassword') }}
              <UInput
                v-model="form.password"
                type="password"
                class="mt-1 w-full"
                autocomplete="new-password"
                :placeholder="editing && editing.has_password && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
              />
            </label>
            <label class="text-xs text-muted sm:col-span-2">
              {{ t('upstreamChannels.channels.fieldUserIdOptional') }}
              <UInput
                v-model="form.auth_user_id"
                type="number"
                min="1"
                step="1"
                class="mt-1 w-full"
                :placeholder="t('upstreamChannels.channels.fieldUserIdPlaceholder')"
              />
            </label>
          </div>
        </div>

        <!-- Sub2API credential fields -->
        <div v-else class="grid gap-3 sm:grid-cols-2">
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldUsername') }}
            <UInput v-model="form.username" class="mt-1 w-full" autocomplete="off" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldPassword') }}
            <UInput
              v-model="form.password"
              type="password"
              class="mt-1 w-full"
              autocomplete="new-password"
              :placeholder="editing && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
            />
          </label>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <div class="space-y-1">
            <span class="block text-xs text-muted">{{ t('upstreamChannels.common.status') }}</span>
            <Select
              v-model="form.status"
              :options="formStatusOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.common.status')"
            />
          </div>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldProxyUrl') }}
            <UInput v-model="form.proxy_url" class="mt-1 w-full" placeholder="http://127.0.0.1:7890" />
          </label>
        </div>

        <div class="rounded-xl border border-default p-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <label v-if="!isNewAPIForm || form.newapi_auth_mode === 'password'" class="inline-flex items-center gap-2 text-sm">
              <USwitch v-model="form.turnstile_enabled" />
              <span>{{ t('upstreamChannels.channels.turnstileToggle') }}</span>
            </label>
            <label class="inline-flex items-center gap-2 text-sm">
              <USwitch v-model="form.sync_announcements" />
              <span>{{ t('upstreamChannels.channels.autoSyncToggle') }}</span>
            </label>
          </div>
          <div
            v-if="form.turnstile_enabled && (!isNewAPIForm || form.newapi_auth_mode === 'password')"
            class="mt-3 grid gap-3 sm:grid-cols-2"
          >
            <div class="space-y-1">
              <span class="block text-xs text-muted">{{ t('upstreamChannels.channels.captchaProvider') }}</span>
              <Select
                v-model="form.captcha_provider"
                :options="captchaOptions"
                :searchable="false"
                :aria-label="t('upstreamChannels.channels.captchaProvider')"
              />
            </div>
            <label class="text-xs text-muted">
              {{ t('upstreamChannels.channels.captchaApiKey') }}
              <UInput
                v-model="form.captcha_api_key"
                type="password"
                class="mt-1 w-full"
                autocomplete="new-password"
                :placeholder="editing && channelHasCaptchaKey ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
              />
            </label>
            <label class="text-xs text-muted sm:col-span-2">
              {{ t('upstreamChannels.channels.captchaEndpoint') }}
              <UInput v-model="form.captcha_endpoint" class="mt-1 w-full" placeholder="https://api.capsolver.com" />
            </label>
          </div>
          <p class="mt-2 text-xs leading-5 text-muted">
            {{ t('upstreamChannels.channels.secretEncryptedNote') }}
          </p>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldTags') }}
            <UInput v-model="form.tags" class="mt-1 w-full" :placeholder="t('upstreamChannels.channels.fieldTagsPlaceholder')" />
          </label>
          <label class="text-xs text-muted">
            {{ t('upstreamChannels.channels.fieldNotes') }}
            <UInput v-model="form.notes" class="mt-1 w-full" />
          </label>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="t('upstreamChannels.common.cancel')" @click="closeDialog" />
          <UButton
            :loading="saving"
            :label="editing ? t('upstreamChannels.common.save') : t('upstreamChannels.common.create')"
            @click="save"
          />
        </div>
      </template>
    </BaseDialog>

    <BaseDialog
      :show="deleteTarget !== null"
      :title="t('upstreamChannels.channels.deleteTitle')"
      @close="deleteTarget = null"
    >
      <p class="text-sm">
        {{ t('upstreamChannels.channels.deleteConfirm', { name: deleteTarget?.name ?? '' }) }}
      </p>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="outline" :label="t('upstreamChannels.common.cancel')" @click="deleteTarget = null" />
          <UButton color="error" :loading="deleting" :label="t('upstreamChannels.common.confirmDelete')" @click="confirmDelete" />
        </div>
      </template>
    </BaseDialog>

    <!-- 上游渠道凭据的创建/修改/删除走 step-up 2FA 弹窗 -->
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
import {
  channelBalance,
  createChannel,
  deleteChannel,
  listChannels,
  loginChannel,
  updateChannel,
  type UpstreamChannel,
  type UpstreamChannelInput,
  type UpstreamChannelSiteKind,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const stepUp = useStepUp()

const rows = ref<UpstreamChannel[]>([])
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const pageSize = 20
const search = ref('')
const statusFilter = ref('all')
const siteKindFilter = ref('all')
const loading = ref(false)
const error = ref('')
const notice = ref('')

// 渠道配置与上游子密钥是可用的上游访问凭据，后端写操作要求 step-up 2FA。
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

const dialogOpen = ref(false)
const editing = ref<UpstreamChannel | null>(null)
const channelHasCaptchaKey = ref(false)
const saving = ref(false)
const deleteTarget = ref<UpstreamChannel | null>(null)
const deleting = ref(false)
const busyId = ref<number | null>(null)
const busyAction = ref<'login' | 'balance' | ''>('')

const form = reactive({
  name: '',
  site_kind: 'sub2api' as UpstreamChannelSiteKind,
  newapi_auth_mode: 'token' as 'token' | 'password',
  site_url: '',
  username: '',
  auth_user_id: '',
  password: '',
  access_token: '',
  status: 'active',
  proxy_url: '',
  turnstile_enabled: false,
  sync_announcements: true,
  captcha_provider: '',
  captcha_api_key: '',
  captcha_endpoint: '',
  tags: '',
  notes: '',
})

const isNewAPIForm = computed(() => form.site_kind === 'newapi')

const siteKindOptions = computed(() => [
  { label: t('upstreamChannels.siteKind.sub2api'), value: 'sub2api' },
  { label: t('upstreamChannels.siteKind.newapi'), value: 'newapi' },
])
const siteKindFilterOptions = computed(() => [
  { label: t('upstreamChannels.siteKind.all'), value: 'all' },
  ...siteKindOptions.value,
])
const newAPIAuthModeOptions = computed(() => [
  { label: t('upstreamChannels.authMode.token'), value: 'token' },
  { label: t('upstreamChannels.authMode.password'), value: 'password' },
])
const statusFilterOptions = computed(() => [
  { label: t('upstreamChannels.common.allStatus'), value: 'all' },
  { label: t('upstreamChannels.common.active'), value: 'active' },
  { label: t('upstreamChannels.common.disabled'), value: 'disabled' },
])
const formStatusOptions = computed(() => statusFilterOptions.value.slice(1))
const captchaOptions = computed(() => [
  { label: t('upstreamChannels.channels.captchaNone'), value: '' },
  { label: 'CapSolver', value: 'capsolver' },
  { label: '2Captcha', value: '2captcha' },
  { label: 'AntiCaptcha', value: 'anticaptcha' },
  { label: 'YesCaptcha', value: 'yescaptcha' },
])

function originOf(raw: string): string {
  try {
    return new URL(raw.trim()).origin.toLowerCase()
  } catch {
    return ''
  }
}

const originChangedOnEdit = computed(() => {
  if (!editing.value) return false
  const prev = originOf(editing.value.site_url)
  const next = originOf(form.site_url)
  return Boolean(prev && next && prev !== next)
})

function siteKindLabel(kind?: string): string {
  return kind === 'newapi' ? t('upstreamChannels.siteKind.newapi') : t('upstreamChannels.siteKind.sub2api')
}

function displayUsername(channel: UpstreamChannel): string {
  const username = (channel.username || '').trim()
  if (!username) return ''
  if (channel.site_kind === 'newapi' && channel.auth_user_id && username === `uid:${channel.auth_user_id}`) {
    return ''
  }
  return username
}

function formatTime(value?: string | null): string {
  return value ? new Date(value).toLocaleString() : '—'
}

function reason(err: unknown, fallback: string): string {
  const candidate = err as { message?: string }
  return candidate?.message || fallback
}

async function load(pageValue = page.value) {
  loading.value = true
  error.value = ''
  try {
    const result = await withStepUp(() =>
      listChannels({
        page: pageValue,
        pageSize,
        search: search.value,
        status: statusFilter.value === 'all' ? '' : statusFilter.value,
        siteKind: siteKindFilter.value === 'all' ? '' : siteKindFilter.value,
      })
    )
    if (!result) {
      return
    }
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.loadFailed'))
  } finally {
    loading.value = false
  }
}

function goPage(next: number) {
  if (next < 1 || (pages.value && next > pages.value)) return
  void load(next)
}

function resetForm() {
  Object.assign(form, {
    name: '',
    site_kind: 'sub2api' as UpstreamChannelSiteKind,
    newapi_auth_mode: 'token' as 'token' | 'password',
    site_url: '',
    username: '',
    auth_user_id: '',
    password: '',
    access_token: '',
    status: 'active',
    proxy_url: '',
    turnstile_enabled: false,
    sync_announcements: true,
    captcha_provider: '',
    captcha_api_key: '',
    captcha_endpoint: '',
    tags: '',
    notes: '',
  })
}

function openCreate() {
  editing.value = null
  channelHasCaptchaKey.value = false
  resetForm()
  error.value = ''
  dialogOpen.value = true
}

function openEdit(channel: UpstreamChannel) {
  editing.value = channel
  channelHasCaptchaKey.value = channel.has_captcha_key
  const kind: UpstreamChannelSiteKind = channel.site_kind === 'newapi' ? 'newapi' : 'sub2api'
  const authMode: 'token' | 'password' =
    kind === 'newapi' && !channel.has_access_token && channel.has_password ? 'password' : 'token'
  Object.assign(form, {
    name: channel.name,
    site_kind: kind,
    newapi_auth_mode: authMode,
    site_url: channel.site_url,
    username: displayUsername(channel),
    auth_user_id: channel.auth_user_id ? String(channel.auth_user_id) : '',
    password: '',
    access_token: '',
    status: channel.status === 'disabled' ? 'disabled' : 'active',
    proxy_url: channel.proxy_url ?? '',
    turnstile_enabled: channel.turnstile_enabled,
    sync_announcements: channel.sync_announcements,
    captcha_provider: channel.captcha_provider ?? '',
    captcha_api_key: '',
    captcha_endpoint: channel.captcha_endpoint ?? '',
    tags: (channel.tags ?? []).join(', '),
    notes: channel.notes ?? '',
  })
  error.value = ''
  dialogOpen.value = true
}

function closeDialog() {
  dialogOpen.value = false
  saving.value = false
}

function parseOptionalPositiveInt(raw: string): number | undefined {
  const trimmed = String(raw ?? '').trim()
  if (!trimmed) return undefined
  const num = Number(trimmed)
  if (!Number.isInteger(num) || num <= 0) return undefined
  return num
}

async function save() {
  if (!form.name.trim() || !form.site_url.trim()) {
    error.value = t('upstreamChannels.channels.validationNameUrl')
    return
  }

  const parsedUserId = parseOptionalPositiveInt(form.auth_user_id)
  if (isNewAPIForm.value) {
    if (form.newapi_auth_mode === 'token') {
      const hasExistingToken = Boolean(editing.value?.has_access_token && !originChangedOnEdit.value && editing.value?.site_kind === 'newapi')
      if (!parsedUserId || (!form.access_token.trim() && !hasExistingToken)) {
        error.value = originChangedOnEdit.value
          ? t('upstreamChannels.channels.validationOriginCredential')
          : t('upstreamChannels.channels.validationNewAPIToken')
        return
      }
    } else {
      const hasExistingPass = Boolean(editing.value?.has_password && !originChangedOnEdit.value)
      if (!form.username.trim() || (!form.password.trim() && !hasExistingPass)) {
        error.value = originChangedOnEdit.value
          ? t('upstreamChannels.channels.validationOriginCredential')
          : t('upstreamChannels.channels.validationNewAPIPassword')
        return
      }
    }
  } else if (originChangedOnEdit.value && !form.password.trim()) {
    error.value = t('upstreamChannels.channels.validationOriginCredential')
    return
  }

  saving.value = true
  error.value = ''

  const payload: UpstreamChannelInput = {
    name: form.name.trim(),
    site_kind: form.site_kind,
    site_url: form.site_url.trim(),
    username: form.username.trim(),
    turnstile_enabled: isNewAPIForm.value && form.newapi_auth_mode === 'token' ? false : form.turnstile_enabled,
    captcha_provider:
      form.turnstile_enabled && (!isNewAPIForm.value || form.newapi_auth_mode === 'password')
        ? form.captcha_provider
        : '',
    captcha_api_key: form.captcha_api_key || undefined,
    captcha_endpoint: form.captcha_endpoint.trim(),
    proxy_url: form.proxy_url.trim(),
    sync_announcements: form.sync_announcements,
    status: form.status,
    tags: form.tags
      .split(',')
      .map(tag => tag.trim())
      .filter(Boolean),
    notes: form.notes.trim(),
  }

  if (isNewAPIForm.value) {
    if (parsedUserId) {
      payload.auth_user_id = parsedUserId
    } else if (editing.value?.auth_user_id && form.newapi_auth_mode === 'password') {
      payload.clear_auth_user_id = true
    }
    if (form.newapi_auth_mode === 'token') {
      if (form.access_token.trim()) {
        payload.access_token = form.access_token.trim()
      }
      if (editing.value?.has_password) {
        payload.clear_password = true
      }
    } else {
      if (form.password) {
        payload.password = form.password
      }
      if (editing.value?.has_access_token) {
        payload.clear_access_token = true
      }
    }
  } else {
    payload.password = form.password || undefined
  }

  try {
    if (editing.value) {
      const updated = await withStepUp(() => updateChannel(editing.value!.id, payload))
      if (!updated) return
      notice.value = t('upstreamChannels.channels.updated')
    } else {
      const created = await withStepUp(() => createChannel(payload))
      if (!created) return
      notice.value = t('upstreamChannels.channels.created')
    }
    dialogOpen.value = false
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.saveFailed'))
  } finally {
    saving.value = false
  }
}

function askDelete(channel: UpstreamChannel) {
  deleteTarget.value = channel
}

async function confirmDelete() {
  if (!deleteTarget.value) return
  const target = deleteTarget.value
  deleting.value = true
  error.value = ''
  try {
    const deleted = await withStepUp(() => deleteChannel(target.id))
    if (!deleted) return
    notice.value = t('upstreamChannels.channels.deleted')
    deleteTarget.value = null
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.deleteFailed'))
  } finally {
    deleting.value = false
  }
}

async function signIn(channel: UpstreamChannel) {
  busyId.value = channel.id
  busyAction.value = 'login'
  error.value = ''
  try {
    await loginChannel(channel.id)
    notice.value = t('upstreamChannels.channels.signInSuccess', { name: channel.name })
    await load()
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.signInFailed'))
  } finally {
    busyId.value = null
    busyAction.value = ''
  }
}

async function readBalance(channel: UpstreamChannel) {
  busyId.value = channel.id
  busyAction.value = 'balance'
  error.value = ''
  try {
    const result = await channelBalance(channel.id)
    if (channel.site_kind === 'newapi' || result.site_kind === 'newapi') {
      notice.value = t('upstreamChannels.channels.balanceNewAPIResult', {
        name: channel.name,
        balance: Number(result.balance ?? 0).toFixed(4),
        used: Number(result.used_balance ?? 0).toFixed(4),
        group: result.group || 'default',
        requests: result.request_count ?? 0,
      })
    } else {
      notice.value = t('upstreamChannels.channels.balanceResult', {
        name: channel.name,
        balance: result.balance,
      })
    }
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.channels.balanceFailed'))
  } finally {
    busyId.value = null
    busyAction.value = ''
  }
}

let searchTimer: ReturnType<typeof setTimeout> | undefined
watch([statusFilter, siteKindFilter], () => {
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

onMounted(() => {
  void load()
})
</script>

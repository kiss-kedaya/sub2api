<template>
  <div class="space-y-4">
    <!-- Inline toolbar (no PageToolbar teleport) -->
    <div class="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-default bg-default p-3.5">
      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
        <UInput
          v-model="search"
          icon="i-kubai-search"
          class="w-full sm:w-64"
          :placeholder="t('upstreamChannels.channels.searchPlaceholder')"
          :aria-label="t('upstreamChannels.channels.searchAria')"
        />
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
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          icon="i-kubai-rotate-cw"
          color="neutral"
          variant="outline"
          size="sm"
          :loading="loading"
          :label="t('upstreamChannels.common.refresh')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="() => load(page)"
        />
        <UButton
          icon="i-kubai-plus"
          size="sm"
          :label="t('upstreamChannels.channels.addButton')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="openCreate"
        />
      </div>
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

    <UPageCard variant="outline" :ui="{ container: 'p-0 sm:p-0 gap-y-0', body: 'p-0' }">
      <!-- Mobile cards (<md) with 44px touch targets -->
      <div class="divide-y divide-default md:hidden" :aria-busy="loading">
        <template v-if="showSkeleton">
          <div v-for="i in 3" :key="`ms-${i}`" class="space-y-2 p-4">
            <USkeleton class="h-4 w-36 rounded" />
            <USkeleton class="h-3 w-52 rounded" />
            <USkeleton class="h-8 w-full rounded" />
          </div>
        </template>
        <article v-for="channel in rows" :key="`mobile-${channel.id}`" class="space-y-2.5 p-4 text-sm">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5">
                <p class="break-words font-medium text-highlighted">{{ channel.name }}</p>
                <UBadge
                  :color="channel.site_kind === 'newapi' ? 'info' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ siteKindLabel(channel.site_kind) }}
                </UBadge>
              </div>
              <p class="mt-0.5 break-all text-xs text-muted">{{ channel.site_url }}</p>
            </div>
            <UBadge :color="channel.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="xs" class="shrink-0">
              {{ channel.status === 'active' ? t('upstreamChannels.common.active') : t('upstreamChannels.common.disabled') }}
            </UBadge>
          </div>
          <p v-if="channel.tags?.length" class="flex flex-wrap gap-1">
            <UBadge v-for="tag in channel.tags" :key="tag" size="xs" variant="outline" color="neutral">{{ tag }}</UBadge>
          </p>
          <div class="space-y-1 text-xs text-muted">
            <p class="text-highlighted">
              <span v-if="channel.site_kind === 'newapi' && channel.auth_user_id" class="font-mono">UID #{{ channel.auth_user_id }}</span>
              <span v-if="displayUsername(channel)" :class="channel.site_kind === 'newapi' && channel.auth_user_id ? 'ml-1.5 text-muted' : ''">
                {{ displayUsername(channel) }}
              </span>
              <span v-if="!displayUsername(channel) && !(channel.site_kind === 'newapi' && channel.auth_user_id)">—</span>
              <span class="mx-1.5 text-dimmed">·</span>
              <span>{{ credentialSummary(channel) }}</span>
            </p>
            <div class="flex flex-wrap items-center gap-2 tabular-nums">
              <UBadge :color="channel.has_session ? 'success' : 'warning'" variant="subtle" size="xs">
                {{ channel.has_session ? t('upstreamChannels.channels.signedIn') : t('upstreamChannels.channels.signedOut') }}
              </UBadge>
              <span v-if="workspace.balanceByChannel.value[channel.id]" class="font-semibold text-highlighted">
                {{ t('upstreamChannels.channels.cachedBalancePrefix') }} {{ formatUpstreamMoney(workspace.balanceByChannel.value[channel.id].balance, workspace.balanceByChannel.value[channel.id].unit || 'USD') }}
              </span>
            </div>
            <p v-if="mergedError(channel)" class="break-words text-error">{{ mergedError(channel) }}</p>
          </div>
          <div class="flex flex-wrap gap-1.5 border-t border-default/60 pt-2.5">
            <UButton size="xs" color="neutral" variant="soft" class="min-h-11" :label="t('upstreamChannels.channels.quickAnnouncements')" @click="() => workspace.navigateToChannelTab(channel.id, 'announcements')" />
            <UButton size="xs" color="neutral" variant="soft" class="min-h-11" :label="t('upstreamChannels.channels.quickKeys')" @click="() => workspace.navigateToChannelTab(channel.id, 'keys')" />
            <UButton size="xs" color="neutral" variant="soft" class="min-h-11" :label="t('upstreamChannels.channels.quickBilling')" @click="() => workspace.navigateToChannelTab(channel.id, 'billing')" />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-11"
              :loading="busyId === channel.id && busyAction === 'login'"
              :label="channel.site_kind === 'newapi' ? t('upstreamChannels.channels.testConnection') : t('upstreamChannels.channels.signIn')"
              @click="() => signIn(channel)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              class="min-h-11"
              :loading="busyId === channel.id && busyAction === 'balance'"
              :label="t('upstreamChannels.channels.syncBalance')"
              @click="() => readBalance(channel)"
            />
            <UButton size="xs" color="neutral" variant="outline" class="min-h-11" :label="t('upstreamChannels.common.edit')" @click="() => openEdit(channel)" />
            <UButton size="xs" color="error" variant="outline" class="min-h-11" :label="t('upstreamChannels.common.delete')" @click="() => askDelete(channel)" />
          </div>
        </article>
        <p v-if="!rows.length && !loading" class="p-8 text-center text-sm text-muted">
          {{ t('upstreamChannels.channels.empty') }}
        </p>
      </div>

      <!-- Desktop table -->
      <div class="hidden overflow-x-auto md:block" :aria-busy="loading">
        <table class="w-full min-w-[880px] text-sm">
          <thead>
            <tr class="border-b border-default bg-elevated/50 text-left text-xs text-muted">
              <th class="px-4 py-2.5 font-medium">{{ t('upstreamChannels.channels.colUpstream') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.channels.colAccount') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.channels.colStatus') }}</th>
              <th class="px-3 py-2.5 font-medium">{{ t('upstreamChannels.channels.colSessionSync') }}</th>
              <th class="px-4 py-2.5 text-right font-medium">{{ t('upstreamChannels.channels.colActions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-default">
            <tr v-for="channel in rows" :key="channel.id" class="align-top transition-colors hover:bg-muted/30">
              <td class="max-w-[260px] px-4 py-3">
                <div class="flex flex-wrap items-center gap-1.5">
                  <p class="truncate font-medium text-highlighted">{{ channel.name }}</p>
                  <UBadge
                    :color="channel.site_kind === 'newapi' ? 'info' : 'neutral'"
                    variant="subtle"
                    size="xs"
                    data-test="site-kind-badge"
                  >
                    {{ siteKindLabel(channel.site_kind) }}
                  </UBadge>
                </div>
                <p class="mt-0.5 max-w-[240px] truncate text-xs text-muted" :title="channel.site_url">{{ channel.site_url }}</p>
                <p v-if="channel.tags?.length" class="mt-1.5 flex flex-wrap gap-1">
                  <UBadge v-for="tag in channel.tags" :key="tag" size="xs" variant="outline" color="neutral">{{ tag }}</UBadge>
                </p>
              </td>
              <td class="px-3 py-3">
                <p class="text-highlighted">
                  <span v-if="channel.site_kind === 'newapi' && channel.auth_user_id" class="font-mono text-xs">UID #{{ channel.auth_user_id }}</span>
                  <span v-if="displayUsername(channel)" :class="channel.site_kind === 'newapi' && channel.auth_user_id ? 'ml-1.5 text-muted' : ''">
                    {{ displayUsername(channel) }}
                  </span>
                  <span v-if="!displayUsername(channel) && !(channel.site_kind === 'newapi' && channel.auth_user_id)">—</span>
                </p>
                <p class="mt-0.5 text-xs text-muted">
                  {{ credentialSummary(channel) }}
                  <span v-if="channel.turnstile_enabled"> · {{ t('upstreamChannels.channels.captchaLabel') }} {{ channel.captcha_provider || '—' }}</span>
                </p>
                <p v-if="workspace.balanceByChannel.value[channel.id]" class="mt-1 text-xs font-semibold tabular-nums text-highlighted" data-test="channel-row-balance">
                  {{ formatUpstreamMoney(workspace.balanceByChannel.value[channel.id].balance, workspace.balanceByChannel.value[channel.id].unit || 'USD') }}
                </p>
              </td>
              <td class="px-3 py-3">
                <div class="flex flex-wrap items-center gap-1.5">
                  <UBadge :color="channel.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="xs">
                    {{ channel.status === 'active' ? t('upstreamChannels.common.active') : t('upstreamChannels.common.disabled') }}
                  </UBadge>
                  <UBadge :color="channel.has_session ? 'success' : 'warning'" variant="subtle" size="xs">
                    {{ channel.has_session ? t('upstreamChannels.channels.signedIn') : t('upstreamChannels.channels.signedOut') }}
                  </UBadge>
                </div>
                <p v-if="mergedError(channel)" class="mt-1 max-w-[220px] truncate text-xs text-error" :title="mergedError(channel)">
                  {{ mergedError(channel) }}
                </p>
              </td>
              <td class="px-3 py-3 text-xs tabular-nums text-muted">
                <p class="whitespace-nowrap">{{ t('upstreamChannels.channels.lastLogin') }}: {{ channel.last_login_at ? formatUpstreamRelativeTime(channel.last_login_at, isZh) : '—' }}</p>
                <p class="mt-0.5 whitespace-nowrap">
                  {{ t('upstreamChannels.channels.announcementSync') }}:
                  {{ channel.sync_announcements ? t('upstreamChannels.common.on') : t('upstreamChannels.common.off') }}
                  <span v-if="channel.last_sync_at"> · {{ formatUpstreamRelativeTime(channel.last_sync_at, isZh) }}</span>
                </p>
              </td>
              <td class="px-4 py-3">
                <div class="flex flex-col items-end gap-1">
                  <div class="flex flex-nowrap items-center gap-1">
                    <UButton size="xs" color="neutral" variant="soft" class="whitespace-nowrap" :label="t('upstreamChannels.channels.quickAnnouncements')" @click="() => workspace.navigateToChannelTab(channel.id, 'announcements')" />
                    <UButton size="xs" color="neutral" variant="soft" class="whitespace-nowrap" :label="t('upstreamChannels.channels.quickKeys')" @click="() => workspace.navigateToChannelTab(channel.id, 'keys')" />
                    <UButton size="xs" color="neutral" variant="soft" class="whitespace-nowrap" :label="t('upstreamChannels.channels.quickBilling')" @click="() => workspace.navigateToChannelTab(channel.id, 'billing')" />
                  </div>
                  <div class="flex flex-nowrap items-center gap-1">
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="ghost"
                      class="whitespace-nowrap"
                      :loading="busyId === channel.id && busyAction === 'login'"
                      :label="channel.site_kind === 'newapi' ? t('upstreamChannels.channels.testConnection') : t('upstreamChannels.channels.signIn')"
                      @click="() => signIn(channel)"
                    />
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="ghost"
                      class="whitespace-nowrap"
                      :loading="busyId === channel.id && busyAction === 'balance'"
                      :label="t('upstreamChannels.channels.syncBalance')"
                      @click="() => readBalance(channel)"
                    />
                    <UButton size="xs" color="neutral" variant="ghost" class="whitespace-nowrap" :label="t('upstreamChannels.common.edit')" @click="() => openEdit(channel)" />
                    <UButton size="xs" color="error" variant="ghost" class="whitespace-nowrap" :label="t('upstreamChannels.common.delete')" @click="() => askDelete(channel)" />
                  </div>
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

      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default px-4 py-3 text-xs text-muted">
        <span class="tabular-nums">{{ t('upstreamChannels.channels.countSummary', { total }) }}</span>
        <div class="flex items-center gap-2">
          <UButton
            icon="i-kubai-chevron-left"
            color="neutral"
            variant="ghost"
            size="xs"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page <= 1"
            :aria-label="t('upstreamChannels.common.prevPage')"
            @click="() => goPage(page - 1)"
          />
          <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
          <UButton
            icon="i-kubai-chevron-right"
            color="neutral"
            variant="ghost"
            size="xs"
            class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
            :disabled="loading || page >= pages"
            :aria-label="t('upstreamChannels.common.nextPage')"
            @click="() => goPage(page + 1)"
          />
        </div>
      </div>
    </UPageCard>

    <BaseDialog
      :show="dialogOpen"
      :title="editing ? t('upstreamChannels.channels.dialogEditTitle') : t('upstreamChannels.channels.dialogCreateTitle')"
      @close="closeDialog"
    >
      <div class="space-y-4">
        <UAlert
          v-if="dialogError"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-kubai-circle-alert"
          :title="dialogError"
          data-test="channel-dialog-error"
        />
        <UAlert
          v-if="originChangedOnEdit"
          role="alert"
          color="warning"
          variant="subtle"
          icon="i-kubai-shield-alert"
          :title="t('upstreamChannels.channels.originChangeWarning')"
        />

        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.siteKind.label')">
            <Select
              v-model="form.site_kind"
              :options="siteKindOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.siteKind.label')"
              data-test="site-kind-select"
            />
          </UFormField>

          <UFormField :label="t('upstreamChannels.channels.fieldName')">
            <UInput
              v-model="form.name"
              class="w-full"
              :placeholder="t('upstreamChannels.channels.fieldNamePlaceholder')"
            />
          </UFormField>

          <UFormField :label="t('upstreamChannels.channels.fieldSiteUrl')" class="sm:col-span-2">
            <UInput
              v-model="form.site_url"
              class="w-full"
              :placeholder="t('upstreamChannels.channels.fieldSiteUrlPlaceholder')"
            />
          </UFormField>
        </div>

        <!-- New API credential fields -->
        <div v-if="isNewAPIForm" class="space-y-3 rounded-xl border border-default bg-muted/40 p-3.5">
          <UFormField :label="t('upstreamChannels.authMode.label')">
            <Select
              v-model="form.newapi_auth_mode"
              :options="newAPIAuthModeOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.authMode.label')"
              data-test="newapi-auth-mode-select"
            />
          </UFormField>

          <p v-if="authModeSwitchedOnEdit" class="rounded-lg bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
            {{ t('upstreamChannels.channels.authModeSwitchNotice') }}
          </p>

          <div v-if="form.newapi_auth_mode === 'token'" class="grid gap-3 sm:grid-cols-2">
            <HintFormField :label="t('upstreamChannels.channels.fieldUserId')" :hint="t('upstreamChannels.channels.fieldUserIdHint')">
              <UInput
                v-model="form.auth_user_id"
                type="number"
                min="1"
                step="1"
                class="w-full"
                :placeholder="t('upstreamChannels.channels.fieldUserIdPlaceholder')"
              />
            </HintFormField>
            <HintFormField :label="t('upstreamChannels.channels.fieldAccessToken')" :hint="t('upstreamChannels.channels.fieldAccessTokenHint')">
              <div class="relative flex items-center gap-1">
                <UInput
                  v-model="form.access_token"
                  :type="showAccessToken ? 'text' : 'password'"
                  class="w-full"
                  autocomplete="new-password"
                  :placeholder="editing && editing.has_access_token && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  :icon="showAccessToken ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                  :aria-label="showAccessToken ? t('upstreamChannels.common.hideSecret') : t('upstreamChannels.common.showSecret')"
                  @click="showAccessToken = !showAccessToken"
                />
              </div>
            </HintFormField>
            <UFormField :label="t('upstreamChannels.channels.fieldUsernameOptional')" class="sm:col-span-2">
              <UInput v-model="form.username" class="w-full" autocomplete="off" />
            </UFormField>
          </div>

          <div v-else class="grid gap-3 sm:grid-cols-2">
            <UFormField :label="t('upstreamChannels.channels.fieldUsername')">
              <UInput v-model="form.username" class="w-full" autocomplete="off" />
            </UFormField>
            <UFormField :label="t('upstreamChannels.channels.fieldPassword')">
              <div class="relative flex items-center gap-1">
                <UInput
                  v-model="form.password"
                  :type="showPassword ? 'text' : 'password'"
                  class="w-full"
                  autocomplete="new-password"
                  :placeholder="editing && editing.has_password && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  :icon="showPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                  :aria-label="showPassword ? t('upstreamChannels.common.hideSecret') : t('upstreamChannels.common.showSecret')"
                  @click="showPassword = !showPassword"
                />
              </div>
            </UFormField>
            <UFormField :label="t('upstreamChannels.channels.fieldUserIdOptional')" class="sm:col-span-2">
              <UInput
                v-model="form.auth_user_id"
                type="number"
                min="1"
                step="1"
                class="w-full"
                :placeholder="t('upstreamChannels.channels.fieldUserIdPlaceholder')"
              />
            </UFormField>
          </div>
        </div>

        <!-- Sub2API credential fields -->
        <div v-else class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.channels.fieldUsername')">
            <UInput v-model="form.username" class="w-full" autocomplete="off" />
          </UFormField>
          <UFormField :label="t('upstreamChannels.channels.fieldPassword')">
            <div class="relative flex items-center gap-1">
              <UInput
                v-model="form.password"
                :type="showPassword ? 'text' : 'password'"
                class="w-full"
                autocomplete="new-password"
                :placeholder="editing && !originChangedOnEdit ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
              />
              <UButton
                type="button"
                size="xs"
                color="neutral"
                variant="ghost"
                :icon="showPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-label="showPassword ? t('upstreamChannels.common.hideSecret') : t('upstreamChannels.common.showSecret')"
                @click="showPassword = !showPassword"
              />
            </div>
          </UFormField>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <UFormField :label="t('upstreamChannels.common.status')">
            <Select
              v-model="form.status"
              :options="formStatusOptions"
              :searchable="false"
              :aria-label="t('upstreamChannels.common.status')"
            />
          </UFormField>
          <div class="flex items-end pb-1">
            <USwitch v-model="form.sync_announcements" :label="t('upstreamChannels.channels.autoSyncToggle')" />
          </div>
        </div>

        <!-- Explicit credential & optional metadata clearing options when editing -->
        <div
          v-if="editing && (editing.has_password || editing.has_access_token || editing.auth_user_id || editing.proxy_url || editing.notes || editing.has_captcha_key)"
          class="flex flex-wrap gap-x-4 gap-y-2 rounded-lg border border-default/70 px-3 py-2 text-xs"
        >
          <UCheckbox v-if="editing.has_password" v-model="form.clear_password" :label="t('upstreamChannels.channels.clearPassword')" />
          <UCheckbox v-if="editing.has_access_token" v-model="form.clear_access_token" :label="t('upstreamChannels.channels.clearAccessToken')" />
          <UCheckbox v-if="editing.auth_user_id" v-model="form.clear_auth_user_id" :label="t('upstreamChannels.channels.clearAuthUserId')" />
          <UCheckbox v-if="editing.proxy_url" v-model="form.clear_proxy_url" :label="t('upstreamChannels.channels.clearProxyUrl')" />
          <UCheckbox v-if="editing.notes" v-model="form.clear_notes" :label="t('upstreamChannels.channels.clearNotes')" />
          <UCheckbox v-if="editing.has_captcha_key" v-model="form.clear_captcha_api_key" :label="t('upstreamChannels.channels.clearCaptchaApiKey')" />
        </div>

        <!-- Collapsible Advanced Section (proxy / captcha / tags / notes) -->
        <UCollapsible v-model:open="advancedOpen" class="rounded-xl border border-default p-3">
          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            size="sm"
            class="-mx-1 w-full justify-between"
            :label="t('upstreamChannels.common.advancedOptions')"
            :trailing-icon="advancedOpen ? 'i-kubai-chevron-up' : 'i-kubai-chevron-down'"
          />
          <template #content>
            <div class="mt-3 space-y-3 border-t border-default/60 pt-3">
              <div class="grid gap-3 sm:grid-cols-2">
                <UFormField :label="t('upstreamChannels.channels.fieldProxyUrl')">
                  <UInput v-model="form.proxy_url" class="w-full" placeholder="http://127.0.0.1:7890" />
                </UFormField>
                <UFormField :label="t('upstreamChannels.channels.fieldTags')">
                  <UInput v-model="form.tags" class="w-full" :placeholder="t('upstreamChannels.channels.fieldTagsPlaceholder')" />
                </UFormField>
                <UFormField :label="t('upstreamChannels.channels.fieldNotes')" class="sm:col-span-2">
                  <UInput v-model="form.notes" class="w-full" />
                </UFormField>
              </div>
              <div v-if="!isNewAPIForm || form.newapi_auth_mode === 'password'" class="space-y-3">
                <USwitch v-model="form.turnstile_enabled" :label="t('upstreamChannels.channels.turnstileToggle')" />
                <div v-if="form.turnstile_enabled" class="grid gap-3 sm:grid-cols-2">
                  <UFormField :label="t('upstreamChannels.channels.captchaProvider')">
                    <Select
                      v-model="form.captcha_provider"
                      :options="captchaOptions"
                      :searchable="false"
                      :aria-label="t('upstreamChannels.channels.captchaProvider')"
                    />
                  </UFormField>
                  <UFormField :label="t('upstreamChannels.channels.captchaApiKey')">
                    <div class="relative flex items-center gap-1">
                      <UInput
                        v-model="form.captcha_api_key"
                        :type="showCaptchaKey ? 'text' : 'password'"
                        class="w-full"
                        autocomplete="new-password"
                        :placeholder="editing && channelHasCaptchaKey ? t('upstreamChannels.channels.keepBlankPlaceholder') : ''"
                      />
                      <UButton
                        type="button"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        :icon="showCaptchaKey ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                        :aria-label="showCaptchaKey ? t('upstreamChannels.common.hideSecret') : t('upstreamChannels.common.showSecret')"
                        @click="showCaptchaKey = !showCaptchaKey"
                      />
                    </div>
                  </UFormField>
                  <UFormField :label="t('upstreamChannels.channels.captchaEndpoint')" class="sm:col-span-2">
                    <UInput v-model="form.captcha_endpoint" class="w-full" placeholder="https://api.capsolver.com" />
                  </UFormField>
                </div>
              </div>
              <p class="text-xs leading-5 text-muted">
                {{ t('upstreamChannels.channels.secretEncryptedNote') }}
              </p>
            </div>
          </template>
        </UCollapsible>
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

    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  extractUpstreamError,
  formatUpstreamMoney,
  formatUpstreamRelativeTime,
  useChannelStepUp,
  useUpstreamChannelsWorkspace,
} from '@/composables/useUpstreamChannelsWorkspace'
import {
  createChannel,
  deleteChannel,
  listChannels,
  loginChannel,
  updateChannel,
  type UpstreamChannel,
  type UpstreamChannelInput,
  type UpstreamChannelSiteKind,
} from '@/api/admin/upstreamChannel'

const { t, locale } = useI18n()
const isZh = computed(() => String(locale.value || '').startsWith('zh'))
const workspace = useUpstreamChannelsWorkspace()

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
const dialogError = ref('')
const showSkeleton = useDelayedLoading(loading, { delayMs: 180, hasData: () => rows.value.length > 0 })

const { stepUp, runWithStepUp } = useChannelStepUp({
  onError: msg => {
    if (dialogOpen.value) dialogError.value = msg
    else error.value = msg
  },
  onCancel: msg => {
    notice.value = msg
  },
})

const dialogOpen = ref(false)
const advancedOpen = ref(false)
const editing = ref<UpstreamChannel | null>(null)
const initialAuthMode = ref<'token' | 'password'>('token')
const channelHasCaptchaKey = ref(false)
const saving = ref(false)
const deleteTarget = ref<UpstreamChannel | null>(null)
const deleting = ref(false)
const busyId = ref<number | null>(null)
const busyAction = ref<'login' | 'balance' | ''>('')
const showPassword = ref(false)
const showAccessToken = ref(false)
const showCaptchaKey = ref(false)

const form = reactive({
  name: '',
  site_kind: 'sub2api' as UpstreamChannelSiteKind,
  newapi_auth_mode: 'token' as 'token' | 'password',
  site_url: '',
  username: '',
  auth_user_id: '',
  password: '',
  access_token: '',
  clear_password: false,
  clear_access_token: false,
  clear_auth_user_id: false,
  clear_proxy_url: false,
  clear_notes: false,
  clear_captcha_api_key: false,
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
const authModeSwitchedOnEdit = computed(
  () => Boolean(editing.value && isNewAPIForm.value && editing.value.site_kind === 'newapi' && form.newapi_auth_mode !== initialAuthMode.value)
)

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

function credentialSummary(channel: UpstreamChannel): string {
  if (channel.site_kind === 'newapi') {
    if (channel.has_access_token) return t('upstreamChannels.channels.tokenStored')
    if (channel.has_password) return t('upstreamChannels.channels.passwordStored')
    return t('upstreamChannels.channels.noCredential')
  }
  return channel.has_password ? t('upstreamChannels.channels.passwordStored') : t('upstreamChannels.channels.noCredential')
}

function mergedError(channel: UpstreamChannel): string {
  return channel.session_error || channel.last_login_error || channel.last_sync_error || ''
}

let loadSeq = 0
async function load(pageValue = page.value) {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await listChannels({
      page: pageValue,
      pageSize,
      search: search.value,
      status: statusFilter.value === 'all' ? '' : statusFilter.value,
      siteKind: siteKindFilter.value === 'all' ? '' : siteKindFilter.value,
    })
    if (seq !== loadSeq) return
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
    if (!search.value.trim() && statusFilter.value === 'all' && siteKindFilter.value === 'all' && pageValue === 1 && (result.pages ?? 1) <= 1) {
      workspace.setChannelsSnapshot(rows.value)
    }
  } catch (err) {
    if (seq === loadSeq) error.value = extractUpstreamError(err, t('upstreamChannels.channels.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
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
    clear_password: false,
    clear_access_token: false,
    clear_auth_user_id: false,
    clear_proxy_url: false,
    clear_notes: false,
    clear_captcha_api_key: false,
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
  showPassword.value = false
  showAccessToken.value = false
  showCaptchaKey.value = false
  advancedOpen.value = false
}

function openCreate() {
  editing.value = null
  channelHasCaptchaKey.value = false
  resetForm()
  dialogError.value = ''
  dialogOpen.value = true
}

function openEdit(channel: UpstreamChannel) {
  editing.value = channel
  channelHasCaptchaKey.value = channel.has_captcha_key
  const kind: UpstreamChannelSiteKind = channel.site_kind === 'newapi' ? 'newapi' : 'sub2api'
  const authMode: 'token' | 'password' =
    kind === 'newapi' && !channel.has_access_token && channel.has_password ? 'password' : 'token'
  initialAuthMode.value = authMode
  Object.assign(form, {
    name: channel.name,
    site_kind: kind,
    newapi_auth_mode: authMode,
    site_url: channel.site_url,
    username: displayUsername(channel),
    auth_user_id: channel.auth_user_id ? String(channel.auth_user_id) : '',
    password: '',
    access_token: '',
    clear_password: false,
    clear_access_token: false,
    clear_auth_user_id: false,
    clear_proxy_url: false,
    clear_notes: false,
    clear_captcha_api_key: false,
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
  showPassword.value = false
  showAccessToken.value = false
  showCaptchaKey.value = false
  advancedOpen.value = Boolean(channel.proxy_url || channel.turnstile_enabled || channel.notes || channel.tags?.length)
  dialogError.value = ''
  dialogOpen.value = true
}

function closeDialog() {
  dialogOpen.value = false
  dialogError.value = ''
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
  dialogError.value = ''
  if (!form.name.trim() || !form.site_url.trim()) {
    dialogError.value = t('upstreamChannels.channels.validationNameUrl')
    return
  }

  const parsedUserId = parseOptionalPositiveInt(form.auth_user_id)
  if (isNewAPIForm.value) {
    if (form.newapi_auth_mode === 'token') {
      const hasExistingToken = Boolean(editing.value?.has_access_token && !form.clear_access_token && !originChangedOnEdit.value && editing.value?.site_kind === 'newapi')
      if (!parsedUserId || (!form.access_token.trim() && !hasExistingToken)) {
        dialogError.value = originChangedOnEdit.value
          ? t('upstreamChannels.channels.validationOriginCredential')
          : t('upstreamChannels.channels.validationNewAPIToken')
        return
      }
    } else {
      const hasExistingPass = Boolean(editing.value?.has_password && !form.clear_password && !originChangedOnEdit.value)
      if (!form.username.trim() || (!form.password.trim() && !hasExistingPass)) {
        dialogError.value = originChangedOnEdit.value
          ? t('upstreamChannels.channels.validationOriginCredential')
          : t('upstreamChannels.channels.validationNewAPIPassword')
        return
      }
    }
  } else if (originChangedOnEdit.value && !form.password.trim()) {
    dialogError.value = t('upstreamChannels.channels.validationOriginCredential')
    return
  }

  saving.value = true
  notice.value = ''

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
    captcha_api_key: form.clear_captcha_api_key ? undefined : (form.captcha_api_key || undefined),
    ...(form.clear_captcha_api_key ? { clear_captcha_api_key: true } : {}),
    captcha_endpoint: form.captcha_endpoint.trim(),
    proxy_url: form.clear_proxy_url ? '' : form.proxy_url.trim(),
    ...(form.clear_proxy_url ? { clear_proxy_url: true } : {}),
    sync_announcements: form.sync_announcements,
    status: form.status,
    tags: form.tags
      .split(',')
      .map(tag => tag.trim())
      .filter(Boolean),
    notes: form.clear_notes ? '' : form.notes.trim(),
    ...(form.clear_notes ? { clear_notes: true } : {}),
  }

  if (isNewAPIForm.value) {
    if (parsedUserId && !form.clear_auth_user_id) {
      payload.auth_user_id = parsedUserId
    } else if (form.clear_auth_user_id || (editing.value?.auth_user_id && form.newapi_auth_mode === 'password')) {
      payload.clear_auth_user_id = true
    }
    if (form.newapi_auth_mode === 'token') {
      if (form.access_token.trim()) payload.access_token = form.access_token.trim()
      if (form.clear_access_token) payload.clear_access_token = true
      if (editing.value?.has_password) payload.clear_password = true
    } else {
      if (form.password) payload.password = form.password
      if (form.clear_password) payload.clear_password = true
      if (editing.value?.has_access_token) payload.clear_access_token = true
    }
  } else {
    if (form.password) payload.password = form.password
    if (form.clear_password) payload.clear_password = true
  }

  try {
    if (editing.value) {
      const updated = await runWithStepUp(() => updateChannel(editing.value!.id, payload))
      if (!updated) return
      notice.value = t('upstreamChannels.channels.updated')
    } else {
      const created = await runWithStepUp(() => createChannel(payload))
      if (!created) return
      notice.value = t('upstreamChannels.channels.created')
    }
    dialogOpen.value = false
    await load()
    void workspace.ensureChannels(true)
  } catch (err) {
    dialogError.value = extractUpstreamError(err, t('upstreamChannels.channels.saveFailed'))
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
  notice.value = ''
  try {
    const deleted = await runWithStepUp(() => deleteChannel(target.id))
    if (!deleted) return
    notice.value = t('upstreamChannels.channels.deleted')
    deleteTarget.value = null
    await load()
    void workspace.ensureChannels(true)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.channels.deleteFailed'))
  } finally {
    deleting.value = false
  }
}

async function signIn(channel: UpstreamChannel) {
  busyId.value = channel.id
  busyAction.value = 'login'
  error.value = ''
  notice.value = ''
  try {
    const res = await runWithStepUp(() => loginChannel(channel.id))
    if (!res) return
    notice.value = t('upstreamChannels.channels.signInSuccess', { name: channel.name })
    await load()
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.channels.signInFailed'))
  } finally {
    busyId.value = null
    busyAction.value = ''
  }
}

async function readBalance(channel: UpstreamChannel) {
  busyId.value = channel.id
  busyAction.value = 'balance'
  error.value = ''
  notice.value = ''
  try {
    const result = await workspace.refreshChannelBalance(channel)
    if (!result) return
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
    error.value = extractUpstreamError(err, t('upstreamChannels.channels.balanceFailed'))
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
onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
})
</script>

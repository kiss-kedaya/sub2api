<template>
  <div
    class="rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none"
    data-test="personal-api-key-card"
  >
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-default px-5 py-3.5 sm:px-6">
      <div class="min-w-0 flex-1">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('profile.personalApiKey.title') }}
          </h2>
          <UBadge
            v-if="!loading && status"
            :color="status.exists ? 'success' : 'neutral'"
            variant="soft"
            size="sm"
            data-test="personal-api-key-badge"
          >
            {{ status.exists ? t('profile.personalApiKey.badgeActive') : t('profile.personalApiKey.badgeInactive') }}
          </UBadge>
          <UBadge
            v-if="!loading && status && status.exists"
            :color="status.allow_api_key_write ? 'warning' : 'info'"
            variant="soft"
            size="sm"
            data-test="personal-api-key-scope-badge"
          >
            {{
              status.allow_api_key_write
                ? t('profile.personalApiKey.scopeBadgeReadWrite')
                : t('profile.personalApiKey.scopeBadgeReadOnly')
            }}
          </UBadge>
        </div>
        <p class="mt-1 text-xs leading-5 text-muted sm:text-sm">
          {{ t('profile.personalApiKey.description') }}
        </p>
      </div>
    </div>

    <!-- Body -->
    <div class="space-y-3.5 p-5 sm:px-6 sm:py-5">
      <div
        v-if="loading"
        class="flex items-center justify-center py-5"
        data-test="personal-api-key-loading"
      >
        <div class="h-6 w-6 animate-spin rounded-full border-b-2 border-primary-500"></div>
      </div>

      <div
        v-else-if="loadError"
        role="alert"
        class="space-y-2 text-sm text-red-600 dark:text-red-400"
        data-test="personal-api-key-load-error"
      >
        <p>{{ loadError }}</p>
        <UButton
          type="button"
          color="neutral"
          variant="outline"
          size="sm"
          data-test="personal-api-key-refresh"
          @click="() => load()"
        >
          {{ t('common.refresh') }}
        </UButton>
      </div>

      <!-- Empty state: AI-era minimalist layout -->
      <div
        v-else-if="status && !status.exists"
        class="space-y-3.5"
        data-test="personal-api-key-empty"
      >
        <div class="flex flex-wrap items-center gap-2">
          <span class="inline-flex items-center gap-1.5 rounded-full bg-elevated/80 px-3 py-1 text-xs font-medium text-toned ring ring-inset ring-default">
            <UIcon name="i-lucide-eye-off" class="size-3.5 shrink-0 text-primary-500" aria-hidden="true" />
            <span>{{ t('profile.personalApiKey.chipOnce') }}</span>
          </span>
          <span class="inline-flex items-center gap-1.5 rounded-full bg-elevated/80 px-3 py-1 text-xs font-medium text-toned ring ring-inset ring-default">
            <UIcon name="i-lucide-shield-check" class="size-3.5 shrink-0 text-primary-500" aria-hidden="true" />
            <span>{{ t('profile.personalApiKey.chipScope') }}</span>
          </span>
          <span class="inline-flex items-center gap-1.5 rounded-full bg-elevated/80 px-3 py-1 text-xs font-medium tabular-nums text-toned ring ring-inset ring-default">
            <UIcon name="i-lucide-gauge" class="size-3.5 shrink-0 text-primary-500" aria-hidden="true" />
            <span>{{ t('profile.personalApiKey.chipRateLimit', { read: status.rate_limit_rpm }) }}</span>
          </span>
        </div>

        <div class="flex flex-wrap items-center gap-2.5">
          <UButton
            type="button"
            color="primary"
            icon="i-lucide-plus"
            :loading="submitting"
            :disabled="submitting"
            data-test="personal-api-key-create"
            @pointerenter="prefetchFactors"
            @focus="prefetchFactors"
            @click="startCreateOrRegenerate(false)"
          >
            {{ t('profile.personalApiKey.createAction') }}
          </UButton>
          <AgentSetupPillButton
            :label="t('profile.personalApiKey.agentPillLabel')"
            :copied-label="t('profile.personalApiKey.agentPillCopied')"
            :tooltip="t('profile.personalApiKey.agentPillTooltip')"
            tooltip-align="start"
            data-test="personal-api-key-agent-pill"
          />
        </div>
      </div>

      <!-- Active state: compact identity bar + inline metadata + clean actions -->
      <div
        v-else-if="status && status.exists"
        class="space-y-3.5"
        data-test="personal-api-key-active"
      >
        <div class="rounded-xl bg-elevated/55 px-4 py-3.5 ring ring-inset ring-default">
          <div class="flex flex-wrap items-center justify-between gap-2.5">
            <div class="flex min-w-0 flex-wrap items-center gap-2.5">
              <div class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary-500/10 text-primary-600 dark:text-primary-400">
                <UIcon name="i-lucide-key-round" class="size-4" aria-hidden="true" />
              </div>
              <div class="min-w-0 space-y-0.5">
                <code
                  class="inline-block max-w-full wrap-anywhere rounded-md bg-default px-2 py-0.5 font-mono text-xs font-semibold text-highlighted ring ring-inset ring-default"
                  data-test="personal-api-key-prefix"
                >{{ status.key_prefix }}</code>
                <p class="text-xs text-muted">
                  {{
                    status.allow_api_key_write
                      ? t('profile.personalApiKey.scopeReadWriteDesc')
                      : t('profile.personalApiKey.scopeReadOnlyDesc')
                  }}
                </p>
              </div>
            </div>

            <UButton
              type="button"
              :color="status.allow_api_key_write ? 'neutral' : 'primary'"
              :variant="status.allow_api_key_write ? 'outline' : 'soft'"
              size="xs"
              :icon="status.allow_api_key_write ? 'i-lucide-shield-minus' : 'i-lucide-shield-plus'"
              class="shrink-0 max-sm:min-h-11 max-sm:px-3"
              :disabled="submitting || deleting"
              data-test="personal-api-key-toggle-write"
              @pointerenter="prefetchFactors"
              @focus="prefetchFactors"
              @click="startToggleWritePermission(!status.allow_api_key_write)"
            >
              {{
                status.allow_api_key_write
                  ? t('profile.personalApiKey.disableWriteAction')
                  : t('profile.personalApiKey.enableWriteAction')
              }}
            </UButton>
          </div>

          <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-default/60 pt-2.5 text-xs text-muted">
            <span class="inline-flex items-center gap-1.5">
              <span>{{ t('profile.personalApiKey.createdAtLabel') }}</span>
              <span class="font-medium tabular-nums text-highlighted" data-test="personal-api-key-created-at">
                {{ formatTimestamp(status.created_at) }}
              </span>
            </span>
            <span class="inline-flex items-center gap-1.5">
              <span>{{ t('profile.personalApiKey.lastUsedLabel') }}</span>
              <span class="font-medium tabular-nums text-highlighted" data-test="personal-api-key-last-used">
                {{ lastUsedDisplay }}
              </span>
            </span>
            <span class="inline-flex items-center gap-1.5">
              <span>{{ t('profile.personalApiKey.rateLimitLabel') }}</span>
              <span class="font-medium tabular-nums text-highlighted" data-test="personal-api-key-rate-limit">
                {{
                  status.allow_api_key_write
                    ? t('profile.personalApiKey.rateLimitValue', {
                        read: status.rate_limit_rpm,
                        write: status.write_rate_limit_rpm,
                      })
                    : t('profile.personalApiKey.rateLimitReadOnlyValue', {
                        read: status.rate_limit_rpm,
                      })
                }}
              </span>
            </span>
          </div>
        </div>

        <p class="flex items-center gap-1.5 text-xs text-muted">
          <UIcon name="i-lucide-shield-alert" class="size-3.5 shrink-0 text-amber-500" aria-hidden="true" />
          <span>{{ t('profile.personalApiKey.securityNote') }}</span>
        </p>

        <div class="flex flex-wrap items-center justify-between gap-2.5">
          <div class="flex flex-wrap items-center gap-2">
            <AgentSetupPillButton
              variant="compact"
              :label="t('profile.personalApiKey.agentPillLabel')"
              :copied-label="t('profile.personalApiKey.agentPillCopied')"
              :tooltip="t('profile.personalApiKey.agentPillTooltip')"
              tooltip-align="start"
              data-test="personal-api-key-agent-pill"
            />
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-refresh-cw"
              :loading="submitting"
              :disabled="submitting || deleting"
              data-test="personal-api-key-regenerate"
              @pointerenter="prefetchFactors"
              @focus="prefetchFactors"
              @click="startCreateOrRegenerate(true)"
            >
              {{ t('profile.personalApiKey.regenerateAction') }}
            </UButton>
            <UButton
              type="button"
              color="error"
              variant="soft"
              size="sm"
              icon="i-lucide-trash-2"
              :loading="deleting"
              :disabled="submitting || deleting"
              data-test="personal-api-key-delete"
              @click="showDeleteConfirm = true"
            >
              {{ t('profile.personalApiKey.deleteAction') }}
            </UButton>
          </div>

          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            size="sm"
            :icon="showExamples ? 'i-lucide-chevron-up' : 'i-lucide-code-2'"
            data-test="personal-api-key-toggle-examples"
            @click="showExamples = !showExamples"
          >
            {{
              showExamples
                ? t('profile.personalApiKey.examplesToggleHide')
                : t('profile.personalApiKey.examplesToggleShow')
            }}
          </UButton>
        </div>

        <!-- Collapsible integration examples -->
        <div
          v-if="showExamples"
          class="space-y-3 rounded-lg border border-default bg-elevated/40 p-4"
          data-test="personal-api-key-examples"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div class="text-xs font-medium text-highlighted">
                {{ t('profile.personalApiKey.examplesTitle') }}
              </div>
              <p class="mt-0.5 text-xs text-muted">
                {{ t('profile.personalApiKey.examplesHint') }}
              </p>
            </div>
            <div class="inline-flex rounded-md bg-default p-0.5 ring ring-inset ring-default">
              <button
                type="button"
                class="rounded px-2.5 py-1 text-xs font-medium transition-colors"
                :class="
                  headerMode === 'bearer'
                    ? 'bg-primary-500/15 text-primary-600 dark:text-primary-400'
                    : 'text-muted hover:text-highlighted'
                "
                data-test="personal-api-key-mode-bearer"
                @click="headerMode = 'bearer'"
              >
                {{ t('profile.personalApiKey.headerModeBearer') }}
              </button>
              <button
                type="button"
                class="rounded px-2.5 py-1 text-xs font-medium transition-colors"
                :class="
                  headerMode === 'apikey'
                    ? 'bg-primary-500/15 text-primary-600 dark:text-primary-400'
                    : 'text-muted hover:text-highlighted'
                "
                data-test="personal-api-key-mode-apikey"
                @click="headerMode = 'apikey'"
              >
                {{ t('profile.personalApiKey.headerModeApiKey') }}
              </button>
            </div>
          </div>

          <div class="space-y-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-muted">
                {{ t('profile.personalApiKey.exampleProfileLabel') }}
              </span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-copy"
                @click="copySnippet(profileCurlExample('uak_YOUR_PERSONAL_KEY'))"
              >
                {{ t('profile.personalApiKey.copyExample') }}
              </UButton>
            </div>
            <pre class="overflow-x-auto rounded-md bg-default p-3 font-mono text-xs leading-5 text-highlighted ring ring-inset ring-default">{{ profileCurlExample('uak_YOUR_PERSONAL_KEY') }}</pre>
          </div>

          <div class="space-y-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-muted">
                {{ t('profile.personalApiKey.exampleListKeysLabel') }}
              </span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-copy"
                @click="copySnippet(listKeysCurlExample('uak_YOUR_PERSONAL_KEY'))"
              >
                {{ t('profile.personalApiKey.copyExample') }}
              </UButton>
            </div>
            <pre class="overflow-x-auto rounded-md bg-default p-3 font-mono text-xs leading-5 text-highlighted ring ring-inset ring-default">{{ listKeysCurlExample('uak_YOUR_PERSONAL_KEY') }}</pre>
          </div>

          <div v-if="status.allow_api_key_write" class="space-y-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-muted">
                {{ t('profile.personalApiKey.exampleCreateKeyLabel') }}
              </span>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-copy"
                @click="copySnippet(createKeyCurlExample('uak_YOUR_PERSONAL_KEY'))"
              >
                {{ t('profile.personalApiKey.copyExample') }}
              </UButton>
            </div>
            <pre class="overflow-x-auto rounded-md bg-default p-3 font-mono text-xs leading-5 text-highlighted ring ring-inset ring-default">{{ createKeyCurlExample('uak_YOUR_PERSONAL_KEY') }}</pre>
          </div>

          <div
            v-else
            class="flex flex-col gap-2.5 rounded-lg border border-default bg-default/80 p-3 text-xs leading-5 text-muted sm:flex-row sm:items-center sm:justify-between"
            data-test="personal-api-key-readonly-examples-hint"
          >
            <div class="flex items-start gap-2">
              <UIcon name="i-lucide-info" class="mt-0.5 size-3.5 shrink-0 text-primary-500" aria-hidden="true" />
              <span>{{ t('profile.personalApiKey.readOnlyExamplesNotice') }}</span>
            </div>
            <UButton
              type="button"
              color="primary"
              variant="soft"
              size="xs"
              icon="i-lucide-shield-plus"
              class="shrink-0 self-start sm:self-center"
              :disabled="submitting || deleting"
              @click="startToggleWritePermission(true)"
            >
              {{ t('profile.personalApiKey.enableWriteAction') }}
            </UButton>
          </div>
        </div>
      </div>
    </div>

    <!-- Step 1: Identity verification / Scope & confirmation dialog -->
    <BaseDialog
      :show="showVerifyDialog"
      :title="verifyDialogTitle"
      @close="closeVerifyDialog"
    >
      <div class="space-y-3" data-test="personal-api-key-verify-dialog">
        <p class="text-sm text-muted">
          {{ verifyDialogHint }}
        </p>

        <!-- Scope selection during create / regenerate -->
        <div v-if="dialogMode === 'create' || dialogMode === 'regenerate'" class="space-y-2.5">
          <label
            class="flex cursor-pointer items-start gap-3 rounded-xl border px-3.5 py-3 transition-colors"
            :class="
              draftAllowWrite
                ? 'border-amber-500/60 bg-amber-50/70 dark:border-amber-400/50 dark:bg-amber-950/30'
                : 'border-default bg-elevated/50 hover:border-primary-500/40 dark:bg-elevated/40'
            "
          >
            <input
              v-model="draftAllowWrite"
              type="checkbox"
              :disabled="submitting"
              class="mt-0.5 size-4 shrink-0 rounded border-gray-300 bg-white accent-primary-600 focus:ring-2 focus:ring-primary-500/40 dark:border-gray-600 dark:bg-gray-900"
              data-test="personal-api-key-write-checkbox"
            />
            <span class="min-w-0 flex-1 space-y-1">
              <span class="block text-sm font-medium text-highlighted">
                {{ t('profile.personalApiKey.writeOptionLabel') }}
              </span>
              <span class="block text-xs leading-5 text-muted">
                {{ t('profile.personalApiKey.writeOptionHint') }}
              </span>
            </span>
          </label>

          <div
            v-if="draftAllowWrite"
            class="flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50/90 px-3.5 py-2.5 text-xs leading-5 text-amber-900 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-200"
            data-test="personal-api-key-write-risk-notice"
          >
            <UIcon name="i-lucide-triangle-alert" class="mt-0.5 size-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
            <span>{{ t('profile.personalApiKey.writeRiskNotice') }}</span>
          </div>
        </div>

        <!-- Risk notice when upgrading an existing key in place -->
        <div
          v-else-if="dialogMode === 'enableWrite'"
          class="flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50/90 px-3.5 py-2.5 text-xs leading-5 text-amber-900 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-200"
          data-test="personal-api-key-write-risk-notice"
        >
          <UIcon name="i-lucide-triangle-alert" class="mt-0.5 size-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          <span>{{ t('profile.personalApiKey.writeRiskNotice') }}</span>
        </div>

        <div
          v-if="dialogNeedsFactorsFetch && factorsLoading"
          class="flex items-center gap-2 rounded-xl border border-default bg-elevated/50 px-3.5 py-3 text-xs text-muted"
          data-test="personal-api-key-factors-loading"
        >
          <div class="size-4 animate-spin rounded-full border-2 border-primary-500/30 border-t-primary-500"></div>
          <span>{{ t('profile.personalApiKey.factorsLoading') }}</span>
        </div>
        <div
          v-else-if="dialogNeedsFactorsFetch && factorsLoadError"
          role="alert"
          class="flex items-center justify-between gap-2 rounded-xl border border-red-200 bg-red-50/70 px-3.5 py-2.5 text-xs text-red-600 dark:border-red-900/60 dark:bg-red-950/30 dark:text-red-400"
          data-test="personal-api-key-factors-error"
        >
          <span>{{ factorsLoadError }}</span>
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            size="xs"
            data-test="personal-api-key-factors-retry"
            @click="() => loadFactorsForDialog()"
          >
            {{ t('profile.personalApiKey.factorsRetry') }}
          </UButton>
        </div>
        <KeyFactorVerification
          v-else-if="dialogNeedsVerification && factors"
          ref="verificationRef"
          :factors="factors"
          mode="create"
          hide-description
          :disabled="submitting"
        />
        <p
          v-if="verifyError"
          role="alert"
          class="text-xs text-red-600 dark:text-red-400"
          data-test="personal-api-key-verify-error"
        >
          {{ verifyError }}
        </p>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            :disabled="submitting"
            data-test="personal-api-key-verify-cancel"
            @click="closeVerifyDialog"
          >
            {{ t('common.cancel') }}
          </UButton>
          <UButton
            type="button"
            :color="verifyConfirmColor"
            :loading="submitting"
            :disabled="submitting || (dialogNeedsFactorsFetch && (factorsLoading || Boolean(factorsLoadError) || !factors))"
            data-test="personal-api-key-verify-confirm"
            @click="confirmDialogAction"
          >
            {{ verifyConfirmLabel }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Step 2: One-time plaintext secret reveal dialog -->
    <BaseDialog
      :show="showRevealDialog"
      :title="t('profile.personalApiKey.revealTitle')"
      width="normal"
      :close-on-click-outside="canCloseReveal"
      :close-on-escape="canCloseReveal"
      :close-button-disabled="!canCloseReveal"
      @close="closeRevealDialog"
    >
      <template #description>
        <span class="inline-flex items-center gap-1.5 text-amber-600 dark:text-amber-400" data-test="personal-api-key-reveal-warning">
          <UIcon name="i-lucide-triangle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
          {{ t('profile.personalApiKey.revealWarning') }}
        </span>
      </template>

      <div class="space-y-4" data-test="personal-api-key-reveal-dialog">
        <div class="overflow-hidden rounded-xl border border-default bg-elevated/70 shadow-xs">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-default/70 bg-muted/50 px-3.5 py-2">
            <div class="flex items-center gap-2">
              <span class="font-mono text-[11px] font-semibold uppercase tracking-wider text-muted">
                {{ t('profile.personalApiKey.title') }}
              </span>
              <UBadge
                :color="status?.allow_api_key_write ? 'warning' : 'info'"
                variant="soft"
                size="xs"
              >
                {{
                  status?.allow_api_key_write
                    ? t('profile.personalApiKey.scopeBadgeReadWrite')
                    : t('profile.personalApiKey.scopeBadgeReadOnly')
                }}
              </UBadge>
            </div>
            <UButton
              type="button"
              :color="copiedSecret ? 'success' : 'primary'"
              variant="soft"
              size="xs"
              :icon="copiedSecret ? 'i-lucide-check' : 'i-lucide-copy'"
              :label="copiedSecret ? t('profile.personalApiKey.copiedKey') : t('profile.personalApiKey.copyKey')"
              class="shrink-0 transition-transform duration-150 active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100"
              data-test="personal-api-key-reveal-copy"
              @click="copyRevealedSecret"
            />
          </div>
          <div class="min-w-0 px-3.5 py-2.5">
            <code
              class="block w-full truncate select-all font-mono text-[13px] leading-6 tracking-[0.01em] text-highlighted"
              data-test="personal-api-key-reveal-value"
            >{{ revealedSecret }}</code>
          </div>
        </div>

        <!-- Ready-to-paste server command (strictly matched to the key's actual permission scope) -->
        <div class="space-y-2">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-medium text-muted">
              {{ revealExampleLabel }}
            </span>
            <div class="flex items-center gap-2">
              <div class="inline-flex rounded-md bg-default p-0.5 ring ring-inset ring-default">
                <button
                  type="button"
                  class="rounded px-2 py-0.5 text-[11px] font-medium transition-colors"
                  :class="
                    headerMode === 'bearer'
                      ? 'bg-primary-500/15 text-primary-600 dark:text-primary-400'
                      : 'text-muted hover:text-highlighted'
                  "
                  @click="headerMode = 'bearer'"
                >
                  Bearer
                </button>
                <button
                  type="button"
                  class="rounded px-2 py-0.5 text-[11px] font-medium transition-colors"
                  :class="
                    headerMode === 'apikey'
                      ? 'bg-primary-500/15 text-primary-600 dark:text-primary-400'
                      : 'text-muted hover:text-highlighted'
                  "
                  @click="headerMode = 'apikey'"
                >
                  X-API-Key
                </button>
              </div>
              <UButton
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-copy"
                @click="copySnippet(revealCurlExample(revealedSecret))"
              >
                {{ t('profile.personalApiKey.copyExample') }}
              </UButton>
            </div>
          </div>
          <pre class="overflow-x-auto whitespace-pre-wrap wrap-anywhere rounded-md bg-elevated/60 p-3 font-mono text-xs leading-5 text-highlighted ring ring-inset ring-default">{{ revealCurlExample(revealedSecret) }}</pre>
        </div>

        <p v-if="!canCloseReveal" class="sr-only" role="status">
          {{ t('profile.personalApiKey.revealWaitHint') }}
        </p>
      </div>

      <template #footer>
        <div class="flex justify-end">
          <UButton
            type="button"
            color="primary"
            icon="i-lucide-check"
            :disabled="!canCloseReveal"
            data-test="personal-api-key-reveal-done"
            @click="closeRevealDialog"
          >
            {{ t('profile.personalApiKey.revealDone') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Step 3: Delete confirmation dialog -->
    <BaseDialog
      :show="showDeleteConfirm"
      :title="t('profile.personalApiKey.deleteTitle')"
      @close="showDeleteConfirm = false"
    >
      <p class="text-sm text-muted" data-test="personal-api-key-delete-dialog">
        {{ t('profile.personalApiKey.deleteConfirm') }}
      </p>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            :disabled="deleting"
            data-test="personal-api-key-delete-cancel"
            @click="showDeleteConfirm = false"
          >
            {{ t('common.cancel') }}
          </UButton>
          <UButton
            type="button"
            color="error"
            :loading="deleting"
            :disabled="deleting"
            data-test="personal-api-key-delete-confirm"
            @click="confirmDelete"
          >
            {{ t('profile.personalApiKey.confirmDeleteAction') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { keysAPI, userAPI } from '@/api'
import AgentSetupPillButton from '@/components/common/AgentSetupPillButton.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import KeyFactorVerification from '@/components/keys/KeyFactorVerification.vue'
import { useAppStore } from '@/stores/app'
import type {
  ApiKeyVerificationFactors,
  ApiKeyVerificationPayload,
  UserPersonalApiKeyStatus,
} from '@/types'
import { extractApiErrorCode, extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const loadError = ref('')
const status = ref<UserPersonalApiKeyStatus | null>(null)
const factors = ref<ApiKeyVerificationFactors | null>(null)
const factorsLoading = ref(false)
const factorsLoadError = ref('')
let factorsInFlight: Promise<ApiKeyVerificationFactors | null> | null = null

type DialogMode = 'create' | 'regenerate' | 'enableWrite' | 'disableWrite'

const submitting = ref(false)
const deleting = ref(false)
const showVerifyDialog = ref(false)
const dialogMode = ref<DialogMode>('create')
const draftAllowWrite = ref(false)
const verifyError = ref('')
const verificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)

const showRevealDialog = ref(false)
const revealedSecret = ref('')
const copiedSecret = ref(false)
const canCloseReveal = ref(false)
let revealUnlockTimer: ReturnType<typeof setTimeout> | null = null

const showDeleteConfirm = ref(false)
const showExamples = ref(false)
const headerMode = ref<'bearer' | 'apikey'>('bearer')
let disposed = false

const dialogNeedsFactorsFetch = computed(() => dialogMode.value !== 'disableWrite')

const requiresFactorVerification = computed(() =>
  Boolean(factors.value && Array.isArray(factors.value.available_methods) && factors.value.available_methods.length > 0),
)

const dialogNeedsVerification = computed(() =>
  dialogNeedsFactorsFetch.value && requiresFactorVerification.value,
)

const apiOrigin = computed(() => {
  if (typeof window !== 'undefined' && window.location?.origin) {
    return window.location.origin
  }
  return 'https://your-site.example.com'
})

const lastUsedDisplay = computed(() => {
  const s = status.value
  if (!s?.last_used_at) {
    return t('profile.personalApiKey.lastUsedNever')
  }
  const timeText = formatTimestamp(s.last_used_at)
  if (s.last_used_ip) {
    return t('profile.personalApiKey.lastUsedWithIp', { time: timeText, ip: s.last_used_ip })
  }
  return timeText
})

const verifyDialogTitle = computed(() => {
  switch (dialogMode.value) {
    case 'enableWrite':
      return t('profile.personalApiKey.enableWriteTitle')
    case 'disableWrite':
      return t('profile.personalApiKey.disableWriteTitle')
    case 'regenerate':
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.verifyRegenerateTitle')
        : t('profile.personalApiKey.confirmRegenerateTitle')
    default:
      return t('profile.personalApiKey.verifyCreateTitle')
  }
})

const verifyDialogHint = computed(() => {
  switch (dialogMode.value) {
    case 'enableWrite':
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.enableWriteHint')
        : t('profile.personalApiKey.enableWritePlainHint')
    case 'disableWrite':
      return t('profile.personalApiKey.disableWriteHint')
    case 'regenerate':
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.verifyRegenerateHint')
        : t('profile.personalApiKey.confirmRegenerateHint')
    default:
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.verifyCreateHint')
        : t('profile.personalApiKey.verifyCreatePlainHint')
  }
})

const verifyConfirmLabel = computed(() => {
  switch (dialogMode.value) {
    case 'enableWrite':
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.confirmEnableWriteAction')
        : t('profile.personalApiKey.confirmEnableWritePlainAction')
    case 'disableWrite':
      return t('profile.personalApiKey.confirmDisableWriteAction')
    case 'regenerate':
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.confirmRegenerateAction')
        : t('profile.personalApiKey.confirmRegeneratePlainAction')
    default:
      return requiresFactorVerification.value
        ? t('profile.personalApiKey.confirmCreateAction')
        : t('profile.personalApiKey.confirmCreatePlainAction')
  }
})

const verifyConfirmColor = computed(() => {
  if (dialogMode.value === 'regenerate' || dialogMode.value === 'enableWrite') {
    return 'warning'
  }
  if (dialogMode.value === 'disableWrite') {
    return 'neutral'
  }
  return 'primary'
})

const revealExampleLabel = computed(() =>
  status.value?.allow_api_key_write
    ? t('profile.personalApiKey.exampleCreateKeyLabel')
    : t('profile.personalApiKey.exampleProfileLabel'),
)

function formatTimestamp(iso?: string | null): string {
  if (!iso) return '—'
  return formatDateTime(iso)
}

function authHeaderFlag(token: string): string {
  if (headerMode.value === 'apikey') {
    return `-H "X-API-Key: ${token}"`
  }
  return `-H "Authorization: Bearer ${token}"`
}

function profileCurlExample(token: string): string {
  return `curl -s ${apiOrigin.value}/api/v1/auth/me \\\n  ${authHeaderFlag(token)}`
}

function listKeysCurlExample(token: string): string {
  return `curl -s "${apiOrigin.value}/api/v1/keys?page=1&page_size=20" \\\n  ${authHeaderFlag(token)}`
}

function createKeyCurlExample(token: string): string {
  return `curl -s -X POST ${apiOrigin.value}/api/v1/keys \\\n  ${authHeaderFlag(token)} \\\n  -H "Content-Type: application/json" \\\n  -d '{"name":"channel-auto-key","group_id":1}'`
}

function revealCurlExample(token: string): string {
  return status.value?.allow_api_key_write ? createKeyCurlExample(token) : profileCurlExample(token)
}

function prefetchFactors(): Promise<ApiKeyVerificationFactors | null> {
  if (factors.value) return Promise.resolve(factors.value)
  if (factorsInFlight) return factorsInFlight
  factorsInFlight = keysAPI
    .getVerificationFactors()
    .then((result) => {
      if (!disposed) {
        factors.value = result
        factorsLoadError.value = ''
      }
      return result
    })
    .catch(() => null)
    .finally(() => {
      factorsInFlight = null
    })
  return factorsInFlight
}

async function loadFactorsForDialog(): Promise<void> {
  if (factors.value) {
    factorsLoading.value = false
    factorsLoadError.value = ''
    return
  }
  factorsLoading.value = true
  factorsLoadError.value = ''
  const loaded = await prefetchFactors()
  if (disposed) return
  factorsLoading.value = false
  if (!loaded && !factors.value) {
    factorsLoadError.value = t('profile.personalApiKey.factorsLoadFailed')
  }
}

async function load() {
  loading.value = true
  loadError.value = ''
  // Prefetch verification factors in background without delaying card paint.
  void prefetchFactors()
  try {
    const keyStatus = await userAPI.getPersonalApiKey()
    if (disposed) return
    status.value = keyStatus
  } catch {
    if (disposed) return
    status.value = null
    loadError.value = t('profile.personalApiKey.loadFailed')
  } finally {
    if (!disposed) {
      loading.value = false
    }
  }
}

onMounted(load)
onUnmounted(() => {
  disposed = true
  if (revealUnlockTimer) {
    clearTimeout(revealUnlockTimer)
    revealUnlockTimer = null
  }
  revealedSecret.value = ''
})

function startCreateOrRegenerate(isRegenerate: boolean) {
  if (submitting.value) return
  dialogMode.value = isRegenerate ? 'regenerate' : 'create'
  draftAllowWrite.value = isRegenerate ? Boolean(status.value?.allow_api_key_write) : false
  verifyError.value = ''
  factorsLoadError.value = ''

  // Open dialog immediately with zero click-to-modal network stall; factors load inline if not yet cached.
  showVerifyDialog.value = true
  if (!factors.value) {
    void loadFactorsForDialog()
  }
}

function startToggleWritePermission(enableWrite: boolean) {
  if (submitting.value || deleting.value) return
  dialogMode.value = enableWrite ? 'enableWrite' : 'disableWrite'
  verifyError.value = ''
  factorsLoadError.value = ''

  showVerifyDialog.value = true
  if (enableWrite && !factors.value) {
    void loadFactorsForDialog()
  }
}

function closeVerifyDialog() {
  if (submitting.value) return
  showVerifyDialog.value = false
  verifyError.value = ''
  factorsLoadError.value = ''
  verificationRef.value?.reset()
}

async function confirmDialogAction() {
  if (submitting.value) return
  let payload: ApiKeyVerificationPayload | undefined
  if (dialogNeedsVerification.value) {
    const built = verificationRef.value?.buildVerification() ?? null
    if (!built) return
    payload = built
  }
  if (dialogMode.value === 'create' || dialogMode.value === 'regenerate') {
    await submitCreateOrRegenerate(payload, draftAllowWrite.value)
    return
  }
  await submitUpdateScope(dialogMode.value === 'enableWrite', payload)
}

function verificationErrorText(reason: string): string {
  switch (reason) {
    case 'VERIFY_PASSWORD_INVALID':
      return t('keys.factor.passwordInvalid')
    case 'VERIFY_PASSWORD_RATE_LIMITED':
      return t('keys.factor.passwordRateLimited')
    case 'VERIFY_TOTP_INVALID':
      return t('keys.factor.totpInvalid')
    case 'VERIFY_PASSKEY_FAILED':
      return t('keys.factor.passkeyFailed')
    case 'VERIFY_FACTOR_UNAVAILABLE':
      return t('keys.factor.factorUnavailable')
    case 'VERIFY_REQUIRED':
      return t('keys.factor.requiredAll')
    default:
      return ''
  }
}

function openRevealDialog(secret: string) {
  revealedSecret.value = secret
  copiedSecret.value = false
  canCloseReveal.value = false
  showRevealDialog.value = true
  if (revealUnlockTimer) {
    clearTimeout(revealUnlockTimer)
  }
  revealUnlockTimer = setTimeout(() => {
    canCloseReveal.value = true
    revealUnlockTimer = null
  }, 800)
}

function closeRevealDialog() {
  if (!canCloseReveal.value) return
  if (revealUnlockTimer) {
    clearTimeout(revealUnlockTimer)
    revealUnlockTimer = null
  }
  showRevealDialog.value = false
  revealedSecret.value = ''
  copiedSecret.value = false
}

async function submitCreateOrRegenerate(
  verification: ApiKeyVerificationPayload | undefined,
  allowAPIKeyWrite: boolean,
) {
  submitting.value = true
  verifyError.value = ''
  try {
    const res = await userAPI.createOrRegeneratePersonalApiKey({
      verification,
      allow_api_key_write: allowAPIKeyWrite,
    })
    if (disposed) return
    status.value = res.status
    showVerifyDialog.value = false
    verificationRef.value?.reset()
    openRevealDialog(res.key)
    appStore.showSuccess(
      t(res.regenerated ? 'profile.personalApiKey.regeneratedSuccess' : 'profile.personalApiKey.createdSuccess'),
    )
  } catch (err: unknown) {
    const reason = extractApiErrorCode(err) ?? ''
    const mapped = verificationErrorText(reason)
    const message = mapped || extractApiErrorMessage(err) || t('profile.personalApiKey.createFailed')
    if (showVerifyDialog.value) {
      verifyError.value = message
      verificationRef.value?.reset()
    } else if (!disposed) {
      appStore.showError(message)
    }
  } finally {
    if (!disposed) {
      submitting.value = false
    }
  }
}

async function submitUpdateScope(
  allowAPIKeyWrite: boolean,
  verification?: ApiKeyVerificationPayload,
) {
  submitting.value = true
  verifyError.value = ''
  try {
    const updated = await userAPI.updatePersonalApiKeyPermissions(
      verification
        ? { allow_api_key_write: allowAPIKeyWrite, verification }
        : { allow_api_key_write: allowAPIKeyWrite },
    )
    if (disposed) return
    status.value = updated
    showVerifyDialog.value = false
    verificationRef.value?.reset()
    appStore.showSuccess(
      t(
        allowAPIKeyWrite
          ? 'profile.personalApiKey.writeEnabledSuccess'
          : 'profile.personalApiKey.writeDisabledSuccess',
      ),
    )
  } catch (err: unknown) {
    const reason = extractApiErrorCode(err) ?? ''
    const mapped = verificationErrorText(reason)
    const message = mapped || extractApiErrorMessage(err) || t('profile.personalApiKey.updateScopeFailed')
    if (showVerifyDialog.value) {
      verifyError.value = message
      verificationRef.value?.reset()
    } else if (!disposed) {
      appStore.showError(message)
    }
  } finally {
    if (!disposed) {
      submitting.value = false
    }
  }
}

async function confirmDelete() {
  if (deleting.value) return
  deleting.value = true
  try {
    await userAPI.deletePersonalApiKey()
    if (disposed) return
    showDeleteConfirm.value = false
    showExamples.value = false
    status.value = {
      exists: false,
      allow_api_key_write: false,
      rate_limit_rpm: status.value?.rate_limit_rpm ?? 120,
      write_rate_limit_rpm: status.value?.write_rate_limit_rpm ?? 30,
    }
    appStore.showSuccess(t('profile.personalApiKey.deletedSuccess'))
  } catch (err: unknown) {
    if (!disposed) {
      appStore.showError(extractApiErrorMessage(err) || t('profile.personalApiKey.deleteFailed'))
    }
  } finally {
    if (!disposed) {
      deleting.value = false
    }
  }
}

async function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // fall through to execCommand fallback
    }
  }
  if (typeof document !== 'undefined') {
    const textarea = document.createElement('textarea')
    textarea.value = text
    textarea.setAttribute('readonly', '')
    textarea.style.position = 'fixed'
    textarea.style.opacity = '0'
    textarea.style.pointerEvents = 'none'
    document.body.appendChild(textarea)
    try {
      textarea.select()
      return document.execCommand('copy')
    } catch {
      return false
    } finally {
      document.body.removeChild(textarea)
    }
  }
  return false
}

async function copyRevealedSecret() {
  if (!revealedSecret.value) return
  const ok = await copyText(revealedSecret.value)
  if (ok) {
    copiedSecret.value = true
    canCloseReveal.value = true
    appStore.showSuccess(t('profile.personalApiKey.copiedKey'))
  } else {
    appStore.showError(t('profile.personalApiKey.copyFailed'))
  }
}

async function copySnippet(snippet: string) {
  const ok = await copyText(snippet)
  if (ok) {
    appStore.showSuccess(t('profile.personalApiKey.copiedExample'))
  } else {
    appStore.showError(t('profile.personalApiKey.copyFailed'))
  }
}
</script>

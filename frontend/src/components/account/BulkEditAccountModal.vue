<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.bulkEdit.title')"
    :description="t('admin.accounts.bulkEdit.selectionInfo', { count: targetMode === 'filtered' ? targetPreviewCount : accountIds.length })"
    width="wide"
    @close="handleClose"
  >
    <form id="bulk-edit-account-form" class="space-y-5" @submit.prevent="() => handleSubmit()">
      <!-- Mixed platform note -->
      <p v-if="isMixedPlatform" class="flex items-start gap-1.5 text-xs text-muted">
        <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-3.5 shrink-0 text-warning" aria-hidden="true" />
        <span>{{ t('admin.accounts.bulkEdit.mixedPlatformWarning', { platforms: targetSelectedPlatforms.join(', ') }) }}</span>
      </p>

      <SettingPanel summary-count-key="common.settingsSummary.willChange" summary-empty-key="common.settingsSummary.noneSelected">
      <SettingGroup :title="t('admin.accounts.formSections.network')">
      <!-- Base URL (API Key only) -->
      <SettingRow
        :label="t('admin.accounts.baseUrl')"
        :hint="t('admin.accounts.bulkEdit.baseUrlNotice')"
        :summary="baseUrl || undefined"
        :on="enableBaseUrl"
        test-id="bulk-edit-row-base-url"
      >
        <template #leading>
          <UCheckbox v-model="enableBaseUrl" id="bulk-edit-base-url-enabled" aria-controls="bulk-edit-base-url" aria-labelledby="bulk-edit-base-url-label" />
        </template>
        <template #title><span id="bulk-edit-base-url-label" class="setting-row__label-text">{{ t('admin.accounts.baseUrl') }}</span></template>
        <template #fields>
        <UInput v-model="baseUrl" id="bulk-edit-base-url" type="text" :disabled="!enableBaseUrl" :placeholder="t('admin.accounts.bulkEdit.baseUrlPlaceholder')" aria-labelledby="bulk-edit-base-url-label" class="w-full" />
        <GrokBaseUrlPresets
          v-if="allTargetsGrok"
          @select="baseUrl = $event; enableBaseUrl = true"
        />
        </template>
      </SettingRow>

      <!-- Proxy -->
      <SettingRow
        :label="t('admin.accounts.proxy')"
        :summary="proxyId == null ? t('admin.accounts.noProxy') : (proxies.find((p) => p.id === proxyId)?.name ?? `#${proxyId}`)"
        :on="enableProxy"
        test-id="bulk-edit-row-proxy"
      >
        <template #leading>
          <UCheckbox v-model="enableProxy" id="bulk-edit-proxy-enabled" aria-controls="bulk-edit-proxy-body" aria-labelledby="bulk-edit-proxy-label" />
        </template>
        <template #title><span id="bulk-edit-proxy-label" class="setting-row__label-text">{{ t('admin.accounts.proxy') }}</span></template>
        <template #fields>
        <div id="bulk-edit-proxy-body" :class="!enableProxy && 'pointer-events-none opacity-50'">
          <ProxySelector
            v-model="proxyId"
            :proxies="proxies"
            aria-labelledby="bulk-edit-proxy-label"
          />
        </div>
        </template>
      </SettingRow>

      </SettingGroup>

      <SettingGroup :title="t('admin.accounts.formSections.models')">
      <!-- Model restriction -->
      <SettingRow
        :label="t('admin.accounts.modelRestriction')"
        :hint="modelRestrictionMode === 'whitelist' ? t('admin.accounts.selectAllowedModels') : t('admin.accounts.mapRequestModels')"
        :summary="modelRestrictionMode === 'whitelist' ? t('admin.accounts.selectedModels', { count: allowedModels.length }) : t('admin.accounts.modelMapping')"
        :on="enableModelRestriction"
        test-id="bulk-edit-row-model-restriction"
      >
        <template #leading>
          <UCheckbox v-model="enableModelRestriction" id="bulk-edit-model-restriction-enabled" aria-controls="bulk-edit-model-restriction-body" aria-labelledby="bulk-edit-model-restriction-label" />
        </template>
        <template #title><span id="bulk-edit-model-restriction-label" class="setting-row__label-text">{{ t('admin.accounts.modelRestriction') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-model-restriction-body"
          :class="!enableModelRestriction && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-model-restriction-label"
        >
          <p v-if="isOpenAIModelRestrictionDisabled" class="text-xs text-muted">
            {{ t('admin.accounts.openai.modelRestrictionDisabledByPassthrough') }}
          </p>

          <template v-else>
            <!-- Mode Toggle -->
            <div class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
              <UButton
                :color="modelRestrictionMode === 'whitelist' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'whitelist' ? 'solid' : 'ghost'"
                size="sm"
                icon="i-kubai-circle-check"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'whitelist'"
              >{{ t('admin.accounts.modelWhitelist') }}</UButton>
              <UButton
                :color="modelRestrictionMode === 'mapping' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'mapping' ? 'solid' : 'ghost'"
                size="sm"
                icon="i-kubai-arrow-left-right"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'mapping'"
              >{{ t('admin.accounts.modelMapping') }}</UButton>
            </div>

            <!-- Whitelist Mode -->
            <div v-if="modelRestrictionMode === 'whitelist'">
              <ModelWhitelistSelector
                v-model="allowedModels"
                :platforms="targetSelectedPlatforms"
              />

              <p class="text-xs text-muted">
                {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                <span v-if="allowedModels.length === 0">{{
                  t('admin.accounts.supportsAllModels')
                }}</span>
              </p>
            </div>

            <!-- Mapping Mode -->
            <div v-else>
              <!-- Model Mapping List -->
              <div v-if="modelMappings.length > 0" class="mb-3 space-y-2">
                <div
                  v-for="(mapping, index) in modelMappings"
                  :key="index"
                  class="flex items-center gap-2"
                >
                  <UInput
                    v-model="mapping.from"
                    type="text"
                    :placeholder="t('admin.accounts.requestModel')"
                    class="flex-1"
                  />
                  <UIcon name="i-kubai-arrow-right" class="size-4 flex-shrink-0 text-muted" />
                  <UInput
                    v-model="mapping.to"
                    type="text"
                    :placeholder="t('admin.accounts.actualModel')"
                    class="flex-1"
                  />
                  <UButton
                    color="error"
                    variant="ghost"
                    square
                    size="sm"
                    icon="i-kubai-trash"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="removeModelMapping(index)"
                  />
                </div>
              </div>

              <UButton color="neutral" variant="soft" block icon="i-kubai-plus" class="mb-3" type="button" @click="addModelMapping">{{ t('admin.accounts.addMapping') }}</UButton>

              <!-- Quick Add Buttons -->
              <div class="flex flex-wrap gap-2">
                <UButton
                  color="neutral"
                  variant="soft"
                  size="xs"
                  v-for="preset in filteredPresets"
                  :key="preset.label"
                  type="button"
                  @click="addPresetMapping(preset.from, preset.to)"
                >
                  + {{ preset.label }}
                </UButton>
              </div>
            </div>
          </template>
        </div>
        </template>
      </SettingRow>

      <!-- Upstream model auto-sync -->
      <SettingRow
        :label="t('admin.accounts.bulkEdit.autoSyncTitle')"
        :hint="t('admin.accounts.bulkEdit.autoSyncHint')"
        :summary="modelAutoSyncEnabled ? autoSyncIntervalOptions.find((o) => o.value === modelAutoSyncInterval)?.label : undefined"
        :on="enableModelAutoSync"
        test-id="bulk-edit-row-auto-sync"
      >
        <template #leading>
          <UCheckbox v-model="enableModelAutoSync" id="bulk-edit-auto-sync-enabled" aria-controls="bulk-edit-auto-sync-body" aria-labelledby="bulk-edit-auto-sync-label" />
        </template>
        <template #title><span id="bulk-edit-auto-sync-label" class="setting-row__label-text">{{ t('admin.accounts.bulkEdit.autoSyncTitle') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-auto-sync-body"
          :class="!enableModelAutoSync && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-auto-sync-label"
        >
          <p v-if="targetMode === 'filtered'" class="mb-3 text-xs text-muted">{{ t('admin.accounts.bulkEdit.autoSyncSelectOnly') }}</p>

          <div class="mb-3 flex items-center justify-between gap-3 rounded-lg border border-default px-3 py-2">
            <span class="text-sm text-default">{{ t('admin.accounts.bulkEdit.autoSyncEnabledLabel') }}</span>
            <Toggle v-model="modelAutoSyncEnabled" data-testid="bulk-edit-auto-sync-switch" />
          </div>

          <div class="mb-3 flex flex-wrap items-center gap-2">
            <span class="text-xs font-medium text-muted">{{ t('admin.accounts.bulkEdit.autoSyncIntervalLabel') }}</span>
            <Select
              v-model="modelAutoSyncInterval"
              id="bulk-edit-auto-sync-interval"
              class="w-48"
              :options="autoSyncIntervalOptions"
            />
            <div v-if="modelAutoSyncInterval === 'custom'" class="flex items-center gap-1">
              <UInput
                v-model="modelAutoSyncCustomIntervalInput"
                type="number"
                min="1"
                max="720"
                step="1"
                size="sm"
                class="w-24"
                :placeholder="t('admin.accounts.bulkEdit.autoSyncIntervalCustomPlaceholder')"
                data-testid="bulk-edit-auto-sync-custom-interval"
              />
              <span class="text-xs text-muted">{{ t('admin.accounts.modelAutoSync.intervalUnitHours') }}</span>
            </div>
          </div>

          <div class="rounded-lg border border-default p-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="text-xs text-muted">{{ t('admin.accounts.bulkEdit.autoSyncRunHint') }}</span>
              <UButton
                data-testid="bulk-edit-auto-sync-run"
                type="button"
                size="sm"
                color="neutral"
                variant="outline"
                icon="i-kubai-rotate-cw"
                :loading="modelSyncState.running"
                :disabled="modelSyncState.running || targetMode === 'filtered' || accountIds.length === 0"
                @click="runSerialModelSync"
              >{{ t('admin.accounts.bulkEdit.autoSyncRunNow') }}</UButton>
            </div>
            
            <div v-if="modelSyncState.total > 0" class="mt-3 space-y-2">
              <UProgress :model-value="modelSyncPercent" size="sm" />
              <!-- Live progress of the running sync, not a field hint: it stays on the page. -->
              <p data-testid="bulk-edit-auto-sync-progress" class="text-xs text-muted tabular-nums">{{ t('admin.accounts.bulkEdit.autoSyncProgress', { done: modelSyncState.completed, total: modelSyncState.total }) }}</p>
              <p v-if="modelSyncState.failedIds.length" class="text-xs text-error">{{ t('admin.accounts.bulkEdit.autoSyncFailedIds', { ids: modelSyncState.failedIds.join(', ') }) }}</p>
            </div>
          </div>
        </div>
        </template>
      </SettingRow>
      </SettingGroup>

      <SettingGroup :title="t('admin.accounts.formSections.scheduling')">
      <!-- Concurrency & Priority -->
      <SettingRow :label="t('admin.accounts.concurrency')" :on="enableConcurrency" test-id="bulk-edit-row-concurrency">
        <template #leading>
          <UCheckbox v-model="enableConcurrency" id="bulk-edit-concurrency-enabled" aria-controls="bulk-edit-concurrency" aria-labelledby="bulk-edit-concurrency-label" />
        </template>
        <template #title><span id="bulk-edit-concurrency-label" class="setting-row__label-text">{{ t('admin.accounts.concurrency') }}</span></template>
        <template #control>
          <UInput
            ref="concurrencyInputEl"
            v-model.number="concurrency"
            id="bulk-edit-concurrency"
            data-testid="account-concurrency-input"
            type="number"
            min="1"
            :required="enableConcurrency"
            :disabled="!enableConcurrency"
            aria-labelledby="bulk-edit-concurrency-label"
            class="w-28"
          />
        </template>
      </SettingRow>
      <SettingRow :label="t('admin.accounts.loadFactor')" :hint="t('admin.accounts.loadFactorHint')" :on="enableLoadFactor" test-id="bulk-edit-row-load-factor">
        <template #leading>
          <UCheckbox v-model="enableLoadFactor" id="bulk-edit-load-factor-enabled" aria-controls="bulk-edit-load-factor" aria-labelledby="bulk-edit-load-factor-label" />
        </template>
        <template #title><span id="bulk-edit-load-factor-label" class="setting-row__label-text">{{ t('admin.accounts.loadFactor') }}</span></template>
        <template #control>
          <UInput
            ref="loadFactorInputEl"
            :model-value="loadFactor"
            id="bulk-edit-load-factor"
            type="number"
            min="1"
            :disabled="!enableLoadFactor"
            aria-labelledby="bulk-edit-load-factor-label"
            class="w-28"
            @update:model-value="handleLoadFactorUpdate"
          />
        </template>
      </SettingRow>
      <SettingRow :label="t('admin.accounts.priority')" :on="enablePriority" test-id="bulk-edit-row-priority">
        <template #leading>
          <UCheckbox v-model="enablePriority" id="bulk-edit-priority-enabled" aria-controls="bulk-edit-priority" aria-labelledby="bulk-edit-priority-label" />
        </template>
        <template #title><span id="bulk-edit-priority-label" class="setting-row__label-text">{{ t('admin.accounts.priority') }}</span></template>
        <template #control>
          <UInput v-model.number="priority" id="bulk-edit-priority" type="number" min="0" step="1" :disabled="!enablePriority" aria-labelledby="bulk-edit-priority-label" class="w-28" />
        </template>
      </SettingRow>
      <SettingRow :label="t('admin.accounts.billingRateMultiplier')" :hint="t('admin.accounts.billingRateMultiplierHint')" :on="enableRateMultiplier" test-id="bulk-edit-row-rate-multiplier">
        <template #leading>
          <UCheckbox v-model="enableRateMultiplier" id="bulk-edit-rate-multiplier-enabled" aria-controls="bulk-edit-rate-multiplier" aria-labelledby="bulk-edit-rate-multiplier-label" />
        </template>
        <template #title><span id="bulk-edit-rate-multiplier-label" class="setting-row__label-text">{{ t('admin.accounts.billingRateMultiplier') }}</span></template>
        <template #control>
          <UInput v-model.number="rateMultiplier" id="bulk-edit-rate-multiplier" type="number" min="0" step="0.0001" :disabled="!enableRateMultiplier" aria-labelledby="bulk-edit-rate-multiplier-label" class="w-28" />
        </template>
        <template #status>
          <p
            v-if="enableRateMultiplier"
            class="mb-2 flex items-start gap-1 text-xs text-warning"
            data-testid="bulk-rate-sync-warning"
          >
            <Icon name="exclamationTriangle" size="xs" class="mt-0.5 flex-shrink-0" />
            <span>{{ t('admin.accounts.bulkEdit.rateSyncWarning') }}</span>
          </p>
        </template>
      </SettingRow>

      <!-- Status -->
      <SettingRow
        :label="t('common.status')"
        :summary="statusOptions.find((o) => o.value === status)?.label"
        :on="enableStatus"
        test-id="bulk-edit-row-status"
      >
        <template #leading>
          <UCheckbox v-model="enableStatus" id="bulk-edit-status-enabled" aria-controls="bulk-edit-status" aria-labelledby="bulk-edit-status-label" />
        </template>
        <template #title><span id="bulk-edit-status-label" class="setting-row__label-text">{{ t('common.status') }}</span></template>
        <template #fields>
        <div id="bulk-edit-status" :class="!enableStatus && 'pointer-events-none opacity-50'">
          <Select
            v-model="status"
            :options="statusOptions"
            aria-labelledby="bulk-edit-status-label"
          />
        </div>
        </template>
      </SettingRow>
      </SettingGroup>

      <UCollapsible>
        <UButton type="button" color="neutral" variant="ghost" :label="t('admin.accounts.advancedOptions')" trailing-icon="i-kubai-chevron-down" class="group -ms-2.5 font-semibold text-highlighted" :ui="{ trailingIcon: 'transition-transform duration-200 group-data-[state=open]:rotate-180' }" data-testid="bulk-edit-advanced-options-toggle" />
        <template #content>
          <div class="space-y-6 pt-4">
      <SettingGroup :title="t('admin.accounts.formSections.forwarding')">
      <SettingRow
        v-if="allOpenAIPassthroughCapable"
        :label="t('admin.accounts.openai.oauthPassthrough')"
        :hint="t('admin.accounts.openai.oauthPassthroughDesc')"
        :on="enableOpenAIPassthrough"
        test-id="bulk-edit-row-openai-passthrough"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIPassthrough" id="bulk-edit-openai-passthrough-enabled" aria-controls="bulk-edit-openai-passthrough-body" aria-labelledby="bulk-edit-openai-passthrough-label" />
        </template>
        <template #title><span id="bulk-edit-openai-passthrough-label" class="setting-row__label-text">{{ t('admin.accounts.openai.oauthPassthrough') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-passthrough-body"
          :class="!enableOpenAIPassthrough && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-passthrough-label"
        >
          <Toggle v-model="openaiPassthroughEnabled" id="bulk-edit-openai-passthrough-toggle" />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI Codex namespace 工具摊平（兼容开关，仅 OAuth） -->
      <SettingRow
        v-if="allOpenAIOAuthOnly"
        :label="t('admin.accounts.openai.flattenNamespaces')"
        :hint="t('admin.accounts.openai.flattenNamespacesDesc')"
        :on="enableOpenAIFlattenNamespaces"
        test-id="bulk-edit-row-openai-flatten-namespaces"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIFlattenNamespaces" id="bulk-edit-openai-flatten-namespaces-enabled" aria-controls="bulk-edit-openai-flatten-namespaces-body" aria-labelledby="bulk-edit-openai-flatten-namespaces-label" />
        </template>
        <template #title><span id="bulk-edit-openai-flatten-namespaces-label" class="setting-row__label-text">{{ t('admin.accounts.openai.flattenNamespaces') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-flatten-namespaces-body"
          :class="!enableOpenAIFlattenNamespaces && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-flatten-namespaces-label"
        >
          <Toggle v-model="openaiFlattenNamespacesEnabled" id="bulk-edit-openai-flatten-namespaces-toggle" />
        </div>
        </template>
      </SettingRow>
      <!-- Intercept warmup requests (Anthropic only) -->
      <SettingRow
        :label="t('admin.accounts.interceptWarmupRequests')"
        :hint="t('admin.accounts.interceptWarmupRequestsDesc')"
        :on="enableInterceptWarmup"
        test-id="bulk-edit-row-intercept-warmup"
      >
        <template #leading>
          <UCheckbox v-model="enableInterceptWarmup" id="bulk-edit-intercept-warmup-enabled" aria-controls="bulk-edit-intercept-warmup-body" aria-labelledby="bulk-edit-intercept-warmup-label" />
        </template>
        <template #title><span id="bulk-edit-intercept-warmup-label" class="setting-row__label-text">{{ t('admin.accounts.interceptWarmupRequests') }}</span></template>
        <template #control>
        <div v-if="enableInterceptWarmup" id="bulk-edit-intercept-warmup-body" class="inline-flex">
          <Toggle v-model="interceptWarmupRequests" />
        </div>
        </template>
      </SettingRow>

      <!-- Header Override (eligible API-key platforms + grok OAuth) -->
      <SettingRow
        v-if="allHeaderOverrideCapable"
        :label="t('admin.accounts.headerOverride.title')"
        :hint="[t('admin.accounts.headerOverride.hint'), t('admin.accounts.headerOverride.info')]"
        :on="enableHeaderOverride"
        test-id="bulk-edit-row-header-override"
      >
        <template #leading>
          <UCheckbox v-model="enableHeaderOverride" id="bulk-edit-header-override-enabled" aria-controls="bulk-edit-header-override-body" aria-labelledby="bulk-edit-header-override-label" />
        </template>
        <template #title><span id="bulk-edit-header-override-label" class="setting-row__label-text">{{ t('admin.accounts.headerOverride.title') }}</span></template>
        <template #control>
          <Toggle v-if="enableHeaderOverride" v-model="headerOverrideEnabled" />
        </template>
        <template #fields>
        <div v-if="enableHeaderOverride" id="bulk-edit-header-override-body" class="space-y-3">
          <div v-if="headerOverrideEnabled" class="space-y-3">
            <p class="text-xs text-warning">
              {{ t('admin.accounts.headerOverride.bulkReplaceHint') }}
            </p>

            <HeaderOverrideEditor
              :rows="headerOverrideRows"
              :allow-variables="headerOverrideAllowVariables"
              @update:rows="headerOverrideRows = $event"
            />
          </div>
          <p v-else class="text-xs text-muted">
            {{ t('admin.accounts.headerOverride.bulkDisableHint') }}
          </p>
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI OAuth WS mode -->
      <SettingRow
        v-if="allOpenAIOAuth"
        :label="t('admin.accounts.openai.wsMode')"
        :hint="[t('admin.accounts.openai.wsModeDesc'), t(openAIWSModeConcurrencyHintKey)]"
        :summary="openAIWSModeOptions.find((o) => o.value === openaiOAuthResponsesWebSocketV2Mode)?.label"
        :on="enableOpenAIWSMode"
        test-id="bulk-edit-row-openai-ws-mode"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIWSMode" id="bulk-edit-openai-ws-mode-enabled" aria-controls="bulk-edit-openai-ws-mode" aria-labelledby="bulk-edit-openai-ws-mode-label" />
        </template>
        <template #title><span id="bulk-edit-openai-ws-mode-label" class="setting-row__label-text">{{ t('admin.accounts.openai.wsMode') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-ws-mode"
          :class="!enableOpenAIWSMode && 'pointer-events-none opacity-50'"
        >
          <Select
            v-model="openaiOAuthResponsesWebSocketV2Mode"
            data-testid="bulk-edit-openai-ws-mode-select"
            :options="openAIWSModeOptions"
            aria-labelledby="bulk-edit-openai-ws-mode-label"
          />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI OAuth Codex CLI only -->
      <SettingRow
        v-if="allOpenAIOAuth"
        :label="t('admin.accounts.openai.codexCLIOnly')"
        :hint="t('admin.accounts.openai.codexCLIOnlyDesc')"
        :on="enableCodexCLIOnly"
        test-id="bulk-edit-row-openai-codex-cli-only"
      >
        <template #leading>
          <UCheckbox v-model="enableCodexCLIOnly" id="bulk-edit-openai-codex-cli-only-enabled" aria-controls="bulk-edit-openai-codex-cli-only" aria-labelledby="bulk-edit-openai-codex-cli-only-label" />
        </template>
        <template #title><span id="bulk-edit-openai-codex-cli-only-label" class="setting-row__label-text">{{ t('admin.accounts.openai.codexCLIOnly') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-codex-cli-only"
          :class="!enableCodexCLIOnly && 'pointer-events-none opacity-50'"
        >
          <Toggle v-model="codexCLIOnlyEnabled" id="bulk-edit-openai-codex-cli-only-toggle" />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI OAuth: Codex app-server -->
      <SettingRow
        v-if="allOpenAIOAuth"
        :label="t('admin.accounts.openai.codexCLIOnlyAppServer')"
        :hint="t('admin.accounts.openai.codexCLIOnlyAppServerDesc')"
        :on="enableCodexCLIOnlyAppServer"
        test-id="bulk-edit-row-openai-codex-app-server"
      >
        <template #leading>
          <UCheckbox v-model="enableCodexCLIOnlyAppServer" id="bulk-edit-openai-codex-app-server-enabled" aria-controls="bulk-edit-openai-codex-app-server" aria-labelledby="bulk-edit-openai-codex-app-server-label" />
        </template>
        <template #title><span id="bulk-edit-openai-codex-app-server-label" class="setting-row__label-text">{{ t('admin.accounts.openai.codexCLIOnlyAppServer') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-codex-app-server"
          :class="!enableCodexCLIOnlyAppServer && 'pointer-events-none opacity-50'"
        >
          <Toggle v-model="codexCLIOnlyAppServerEnabled" id="bulk-edit-openai-codex-app-server-toggle" />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI OAuth / Setup Token: Codex request zstd compression -->
      <SettingRow
        v-if="allOpenAIOAuth"
        :label="t('admin.accounts.openai.codexRequestCompression')"
        :hint="t('admin.accounts.openai.codexRequestCompressionDesc')"
        :on="enableCodexRequestCompression"
        test-id="bulk-edit-row-openai-codex-request-compression"
      >
        <template #leading>
          <UCheckbox v-model="enableCodexRequestCompression" id="bulk-edit-openai-codex-request-compression-enabled" aria-controls="bulk-edit-openai-codex-request-compression" aria-labelledby="bulk-edit-openai-codex-request-compression-label" />
        </template>
        <template #title><span id="bulk-edit-openai-codex-request-compression-label" class="setting-row__label-text">{{ t('admin.accounts.openai.codexRequestCompression') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-codex-request-compression"
          :class="!enableCodexRequestCompression && 'pointer-events-none opacity-50'"
        >
          <Toggle v-model="codexRequestCompressionEnabled" id="bulk-edit-openai-codex-request-compression-toggle" />
        </div>
        </template>
      </SettingRow>

      <!-- Codex 指纹收敛模式（仅 OpenAI OAuth） -->
      <SettingRow
        v-if="allOpenAIOAuth"
        :label="t('admin.accounts.openai.codexFingerprintMode')"
        :hint="t('admin.accounts.openai.codexFingerprintModeDesc')"
        :summary="codexFingerprintModeOptions.find((o) => o.value === codexFingerprintMode)?.label"
        :on="enableCodexFingerprintMode"
        test-id="bulk-edit-row-openai-codex-fingerprint-mode"
      >
        <template #leading>
          <UCheckbox id="bulk-edit-openai-codex-fingerprint-mode-enabled" v-model="enableCodexFingerprintMode" aria-labelledby="bulk-edit-openai-codex-fingerprint-mode-label" />
        </template>
        <template #title><span id="bulk-edit-openai-codex-fingerprint-mode-label" class="setting-row__label-text">{{ t('admin.accounts.openai.codexFingerprintMode') }}</span></template>
        <template #fields>
        <div :class="!enableCodexFingerprintMode && 'pointer-events-none opacity-50'">
          <Select v-model="codexFingerprintMode" data-testid="bulk-codex-fingerprint-mode-select" :options="codexFingerprintModeOptions" aria-labelledby="bulk-edit-openai-codex-fingerprint-mode-label" />
        </div>
        </template>
      </SettingRow>

      <!-- Upstream rate guard auto-stop (#877) -->
      <SettingRow
        :label="t('admin.accounts.upstreamRateGuard.title')"
        :hint="t('admin.accounts.upstreamRateGuard.hint')"
        :summary="enableUpstreamRateGuard ? (upstreamRateGuardEnabled ? upstreamRateGuardModeOptions.find((o) => o.value === upstreamRateGuardMode)?.label : t('common.disabled')) : undefined"
        :on="enableUpstreamRateGuard"
        test-id="bulk-edit-row-upstream-rate-guard"
      >
        <template #leading>
          <UCheckbox v-model="enableUpstreamRateGuard" id="bulk-edit-upstream-rate-guard-enabled" aria-controls="bulk-edit-upstream-rate-guard-body" aria-labelledby="bulk-edit-upstream-rate-guard-label" />
        </template>
        <template #title><span id="bulk-edit-upstream-rate-guard-label" class="setting-row__label-text">{{ t('admin.accounts.upstreamRateGuard.title') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-upstream-rate-guard-body"
          :class="!enableUpstreamRateGuard && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-upstream-rate-guard-label"
          class="space-y-3"
        >
          <div class="flex items-center justify-between gap-3 rounded-lg border border-default px-3 py-2">
            <span class="text-sm text-default">{{ t('admin.accounts.upstreamRateGuard.title') }}</span>
            <Toggle v-model="upstreamRateGuardEnabled" data-testid="bulk-edit-upstream-rate-guard-switch" />
          </div>
          <div v-if="upstreamRateGuardEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Select
              v-model="upstreamRateGuardMode"
              :options="upstreamRateGuardModeOptions"
              data-testid="bulk-edit-upstream-rate-guard-mode"
            />
            <UInput
              v-if="upstreamRateGuardMode === 'custom' || upstreamRateGuardMode === 'both'"
              v-model.number="upstreamRateGuardMaxRate"
              type="number"
              min="0"
              max="1000"
              step="0.0001"
              :placeholder="t('admin.accounts.upstreamRateGuard.maxRateLabel')"
              data-testid="bulk-edit-upstream-rate-guard-max-rate"
            />
          </div>
          <div v-if="upstreamRateGuardEnabled" class="flex items-center justify-between gap-3 rounded-lg border border-default px-3 py-2">
            <span class="text-xs text-muted">{{ t('admin.accounts.upstreamRateGuard.autoResumeLabel') }}</span>
            <Toggle v-model="upstreamRateGuardAutoResume" data-testid="bulk-edit-upstream-rate-guard-auto-resume" />
          </div>
        </div>
        </template>
      </SettingRow>

      <!-- Upstream billing auto probe (any API-key platform) -->
      <SettingRow
        v-if="allBillingProbeCapable"
        :label="t('admin.accounts.upstreamBilling.autoProbe')"
        :hint="t('admin.accounts.upstreamBilling.autoProbeHint')"
        :summary="upstreamBillingAutoProbeOptions.find((o) => o.value === upstreamBillingAutoProbeMode)?.label"
        :on="enableUpstreamBillingAutoProbe"
        test-id="bulk-edit-row-upstream-billing-auto-probe"
      >
        <template #leading>
          <UCheckbox v-model="enableUpstreamBillingAutoProbe" id="bulk-edit-upstream-billing-auto-probe-enabled" aria-controls="bulk-edit-upstream-billing-auto-probe" aria-labelledby="bulk-edit-upstream-billing-auto-probe-label" />
        </template>
        <template #title><span id="bulk-edit-upstream-billing-auto-probe-label" class="setting-row__label-text">{{ t('admin.accounts.upstreamBilling.autoProbe') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-upstream-billing-auto-probe"
          :class="!enableUpstreamBillingAutoProbe && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-upstream-billing-auto-probe-label"
        >
          <Select
            v-model="upstreamBillingAutoProbeMode"
            :disabled="!enableUpstreamBillingAutoProbe"
            data-testid="bulk-edit-upstream-billing-auto-probe-select"
            :options="upstreamBillingAutoProbeOptions"
            aria-labelledby="bulk-edit-upstream-billing-auto-probe-label"
          />
        </div>
        </template>
      </SettingRow>

      <!-- Upstream billing per-account probe interval (any API-key platform) -->
      <SettingRow
        v-if="allBillingProbeCapable"
        :label="t('admin.accounts.upstreamBilling.customIntervalSection')"
        :hint="t('admin.accounts.upstreamBilling.bulkIntervalHint')"
        :on="enableUpstreamBillingProbeIntervals"
        test-id="bulk-edit-row-upstream-billing-probe-intervals"
      >
        <template #leading>
          <UCheckbox
            v-model="enableUpstreamBillingProbeIntervals"
            id="bulk-edit-upstream-billing-probe-intervals-enabled"
            aria-controls="bulk-edit-upstream-billing-probe-intervals"
            aria-labelledby="bulk-edit-upstream-billing-probe-intervals-label"
          />
        </template>
        <template #title>
          <span id="bulk-edit-upstream-billing-probe-intervals-label" class="setting-row__label-text">
            {{ t('admin.accounts.upstreamBilling.customIntervalSection') }}
          </span>
        </template>
        <template #fields>
          <div
            id="bulk-edit-upstream-billing-probe-intervals"
            :class="!enableUpstreamBillingProbeIntervals && 'pointer-events-none opacity-50'"
            class="grid grid-cols-1 gap-3 sm:grid-cols-2"
            role="group"
            aria-labelledby="bulk-edit-upstream-billing-probe-intervals-label"
          >
            <UFormField :label="t('admin.accounts.upstreamBilling.customRateInterval')">
              <UInput
                v-model="bulkProbeIntervalInput"
                type="number"
                min="0"
                max="1440"
                step="1"
                :disabled="!enableUpstreamBillingProbeIntervals"
                :placeholder="t('admin.accounts.upstreamBilling.bulkIntervalPlaceholder')"
                data-testid="bulk-edit-probe-interval-input"
                class="w-full"
              />
            </UFormField>
            <UFormField :label="t('admin.accounts.upstreamBilling.customBalanceInterval')">
              <UInput
                v-model="bulkProbeBalanceIntervalInput"
                type="number"
                min="0"
                max="1440"
                step="1"
                :disabled="!enableUpstreamBillingProbeIntervals"
                :placeholder="t('admin.accounts.upstreamBilling.bulkIntervalPlaceholder')"
                data-testid="bulk-edit-probe-balance-interval-input"
                class="w-full"
              />
            </UFormField>
          </div>
        </template>
      </SettingRow>

      <!-- OpenAI API Key endpoint capabilities -->
      <SettingRow
        v-if="allOpenAIAPIKey"
        :label="t('admin.accounts.openai.endpointCapabilities')"
        :hint="t('admin.accounts.openai.endpointCapabilitiesDesc')"
        :summary="openAIEndpointCapabilityOptions.filter((o) => openAIEndpointCapabilities.includes(o.value)).map((o) => o.label).join(' · ') || undefined"
        :on="enableOpenAIEndpointCapabilities"
        test-id="bulk-edit-row-openai-endpoint-capabilities"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIEndpointCapabilities" id="bulk-edit-openai-endpoint-capabilities-enabled" aria-controls="bulk-edit-openai-endpoint-capabilities-body" aria-labelledby="bulk-edit-openai-endpoint-capabilities-label" />
        </template>
        <template #title><span id="bulk-edit-openai-endpoint-capabilities-label" class="setting-row__label-text">{{ t('admin.accounts.openai.endpointCapabilities') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-endpoint-capabilities-body"
          :class="!enableOpenAIEndpointCapabilities && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-endpoint-capabilities-label"
        >
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <UCheckbox
              v-for="option in openAIEndpointCapabilityOptions"
              :key="option.value"
              :disabled="!enableOpenAIEndpointCapabilities"
              :data-testid="`bulk-edit-openai-endpoint-capability-${option.value}`"
              :model-value="openAIEndpointCapabilities.includes(option.value)"
              @update:model-value="toggleOpenAIEndpointCapability(option.value)"
              :label="option.label"
            />
          </div>
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI API Key Responses route -->
      <SettingRow
        v-if="allOpenAIAPIKey"
        :label="t('admin.accounts.openai.responsesMode')"
        :hint="t('admin.accounts.openai.responsesModeDesc')"
        :summary="openAIResponsesModeOptions.find((o) => o.value === openAIResponsesMode)?.label"
        :on="enableOpenAIResponsesMode"
        test-id="bulk-edit-row-openai-responses-mode"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIResponsesMode" id="bulk-edit-openai-responses-mode-enabled" aria-controls="bulk-edit-openai-responses-mode-body" aria-labelledby="bulk-edit-openai-responses-mode-label" />
        </template>
        <template #title><span id="bulk-edit-openai-responses-mode-label" class="setting-row__label-text">{{ t('admin.accounts.openai.responsesMode') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-responses-mode-body"
          :class="!enableOpenAIResponsesMode && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-responses-mode-label"
        >
          <Select
            v-model="openAIResponsesMode"
            :disabled="!enableOpenAIResponsesMode || !openAIResponsesModeApplicable"
            data-testid="bulk-edit-openai-responses-mode-select"
            :options="openAIResponsesModeOptions"
            aria-labelledby="bulk-edit-openai-responses-mode-label"
          />
          <p
            v-if="enableOpenAIEndpointCapabilities && !openAITextGenerationCapabilityEnabled"
            class="mt-1.5 text-xs text-muted"
            data-testid="bulk-edit-openai-responses-mode-not-applicable"
          >
            {{ t('admin.accounts.openai.responsesModeTextDisabledHint') }}
          </p>
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI API Key WS mode -->
      <SettingRow
        v-if="allOpenAIAPIKey"
        :label="t('admin.accounts.openai.wsMode')"
        :hint="[t('admin.accounts.openai.wsModeDesc'), t(openAIAPIKeyWSModeConcurrencyHintKey)]"
        :summary="openAIWSModeOptions.find((o) => o.value === openaiAPIKeyResponsesWebSocketV2Mode)?.label"
        :on="enableOpenAIAPIKeyWSMode"
        test-id="bulk-edit-row-openai-apikey-ws-mode"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIAPIKeyWSMode" id="bulk-edit-openai-apikey-ws-mode-enabled" aria-controls="bulk-edit-openai-apikey-ws-mode" aria-labelledby="bulk-edit-openai-apikey-ws-mode-label" />
        </template>
        <template #title><span id="bulk-edit-openai-apikey-ws-mode-label" class="setting-row__label-text">{{ t('admin.accounts.openai.wsMode') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-apikey-ws-mode"
          :class="!enableOpenAIAPIKeyWSMode && 'pointer-events-none opacity-50'"
        >
          <Select
            v-model="openaiAPIKeyResponsesWebSocketV2Mode"
            data-testid="bulk-edit-openai-apikey-ws-mode-select"
            :options="openAIWSModeOptions"
            aria-labelledby="bulk-edit-openai-apikey-ws-mode-label"
          />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI Compact mode -->
      <SettingRow
        v-if="allOpenAIPassthroughCapable"
        :label="t('admin.accounts.openai.compactMode')"
        :hint="t('admin.accounts.openai.compactModeDesc')"
        :summary="openAICompactModeOptions.find((o) => o.value === openAICompactMode)?.label"
        :on="enableOpenAICompactMode"
        test-id="bulk-edit-row-openai-compact-mode"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAICompactMode" id="bulk-edit-openai-compact-mode-enabled" aria-controls="bulk-edit-openai-compact-mode" aria-labelledby="bulk-edit-openai-compact-mode-label" />
        </template>
        <template #title><span id="bulk-edit-openai-compact-mode-label" class="setting-row__label-text">{{ t('admin.accounts.openai.compactMode') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-compact-mode"
          :class="!enableOpenAICompactMode && 'pointer-events-none opacity-50'"
        >
          <Select
            v-model="openAICompactMode"
            data-testid="bulk-edit-openai-compact-mode-select"
            :options="openAICompactModeOptions"
            aria-labelledby="bulk-edit-openai-compact-mode-label"
          />
        </div>
        </template>
      </SettingRow>

      <!-- OpenAI Compact model mapping -->
      <SettingRow
        v-if="allOpenAIPassthroughCapable"
        :label="t('admin.accounts.openai.compactModelMapping')"
        :hint="t('admin.accounts.openai.compactModelMappingDesc')"
        :summary="t('common.settingsSummary.itemCount', { count: openAICompactModelMappings.length })"
        :on="enableOpenAICompactModelMapping"
        test-id="bulk-edit-row-openai-compact-model-mapping"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAICompactModelMapping" id="bulk-edit-openai-compact-model-mapping-enabled" aria-controls="bulk-edit-openai-compact-model-mapping" aria-labelledby="bulk-edit-openai-compact-model-mapping-label" />
        </template>
        <template #title><span id="bulk-edit-openai-compact-model-mapping-label" class="setting-row__label-text">{{ t('admin.accounts.openai.compactModelMapping') }}</span></template>
        <template #fields>
        <div
          id="bulk-edit-openai-compact-model-mapping"
          :class="!enableOpenAICompactModelMapping && 'pointer-events-none opacity-50'"
        >
          <div v-if="openAICompactModelMappings.length > 0" class="mb-3 space-y-2">
            <div
              v-for="(mapping, index) in openAICompactModelMappings"
              :key="index"
              class="flex items-center gap-2"
            >
              <UInput
                v-model="mapping.from"
                type="text"
                :placeholder="t('admin.accounts.fromModel')"
                data-testid="bulk-edit-openai-compact-model-mapping-input"
                class="flex-1"
              />
              <span class="text-muted">→</span>
              <UInput
                v-model="mapping.to"
                type="text"
                :placeholder="t('admin.accounts.toModel')"
                data-testid="bulk-edit-openai-compact-model-mapping-input"
                class="flex-1"
              />
              <UButton
                color="error"
                variant="ghost"
                square
                size="sm"
                icon="i-kubai-trash"
                :aria-label="t('admin.accounts.formActions.remove')"
                type="button"
                @click="removeOpenAICompactModelMapping(index)"
              />
            </div>
          </div>
          <UButton
            color="neutral"
            variant="soft"
            block
            icon="i-kubai-plus"
            class="mb-3"
            type="button"
            data-testid="bulk-edit-openai-compact-model-mapping-add"
            @click="addOpenAICompactModelMapping"
          >
            + {{ t('admin.accounts.addMapping') }}
          </UButton>
        </div>
        </template>
      </SettingRow>
      </SettingGroup>

      <SettingGroup v-if="allOpenAIPassthroughCapable" :title="t('admin.accounts.formSections.billing')">
      <!-- OpenAI API long-context billing -->
      <SettingRow
        v-if="allOpenAIPassthroughCapable"
        :label="t('admin.accounts.openai.longContextBilling')"
        :hint="t('admin.accounts.openai.longContextBillingDesc')"
        :on="enableOpenAILongContextBilling"
        test-id="bulk-edit-row-openai-long-context-billing"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAILongContextBilling" id="bulk-edit-openai-long-context-billing-enabled" aria-controls="bulk-edit-openai-long-context-billing-body" aria-labelledby="bulk-edit-openai-long-context-billing-label" />
        </template>
        <template #title><span id="bulk-edit-openai-long-context-billing-label" class="setting-row__label-text">{{ t('admin.accounts.openai.longContextBilling') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-long-context-billing-body"
          :class="!enableOpenAILongContextBilling && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-long-context-billing-label"
        >
          <Toggle v-model="openAILongContextBillingEnabled" data-testid="bulk-edit-openai-long-context-billing-toggle" :disabled="!enableOpenAILongContextBilling" />
        </div>
        </template>
        <template #fields>
        <p
          class="text-xs text-muted"
          data-testid="bulk-edit-openai-long-context-shadow-hint"
        >
          {{ t('admin.accounts.bulkEdit.longContextShadowHint') }}
        </p>
        </template>
      </SettingRow>

      <!-- OpenAI API Key ignore default service_tier downgrade -->
      <SettingRow
        v-if="allOpenAIAPIKey"
        :label="t('admin.accounts.openai.ignoreDefaultServiceTierDowngrade')"
        :hint="t('admin.accounts.openai.ignoreDefaultServiceTierDowngradeDesc')"
        :on="enableOpenAIIgnoreDefaultServiceTierDowngrade"
        test-id="bulk-edit-row-openai-ignore-default-service-tier-downgrade"
      >
        <template #leading>
          <UCheckbox
            v-model="enableOpenAIIgnoreDefaultServiceTierDowngrade"
            id="bulk-edit-openai-ignore-default-service-tier-downgrade-enabled"
            data-testid="bulk-edit-openai-ignore-default-service-tier-downgrade-enabled"
            aria-controls="bulk-edit-openai-ignore-default-service-tier-downgrade-body"
            aria-labelledby="bulk-edit-openai-ignore-default-service-tier-downgrade-label"
          />
        </template>
        <template #title>
          <span id="bulk-edit-openai-ignore-default-service-tier-downgrade-label" class="setting-row__label-text">
            {{ t('admin.accounts.openai.ignoreDefaultServiceTierDowngrade') }}
          </span>
        </template>
        <template #control>
          <div
            id="bulk-edit-openai-ignore-default-service-tier-downgrade-body"
            :class="!enableOpenAIIgnoreDefaultServiceTierDowngrade && 'pointer-events-none opacity-50'"
            role="group"
            aria-labelledby="bulk-edit-openai-ignore-default-service-tier-downgrade-label"
          >
            <Toggle
              v-model="openAIIgnoreDefaultServiceTierDowngradeEnabled"
              data-testid="bulk-edit-openai-ignore-default-service-tier-downgrade-toggle"
              :disabled="!enableOpenAIIgnoreDefaultServiceTierDowngrade"
            />
          </div>
        </template>
      </SettingRow>

      <!-- OpenAI images: size tier routing -->
      <SettingRow
        v-if="allOpenAIPassthroughCapable"
        :label="t('admin.accounts.openai.imageSizeTiers')"
        :hint="t('admin.accounts.openai.imageSizeTiersDesc')"
        :on="enableOpenAIImageSizeTiers"
        :summary="openAIImageSizeTiers.join(' / ')"
        :persistent-summary="true"
        test-id="bulk-edit-row-openai-image-size-tiers"
      >
        <template #leading>
          <UCheckbox v-model="enableOpenAIImageSizeTiers" id="bulk-edit-openai-image-size-tiers-enabled" aria-controls="bulk-edit-openai-image-size-tiers-body" aria-labelledby="bulk-edit-openai-image-size-tiers-label" />
        </template>
        <template #title><span id="bulk-edit-openai-image-size-tiers-label" class="setting-row__label-text">{{ t('admin.accounts.openai.imageSizeTiers') }}</span></template>
        <template #control>
        <div
          id="bulk-edit-openai-image-size-tiers-body"
          :class="!enableOpenAIImageSizeTiers && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-openai-image-size-tiers-label"
        >
          <OpenAIImageSizeTiersField
            v-model="openAIImageSizeTiers"
            :disabled="!enableOpenAIImageSizeTiers"
            hide-label
            test-id-prefix="bulk-edit-openai-image-size-tier"
          />
        </div>
        </template>
      </SettingRow>
      </SettingGroup>

      <SettingGroup :title="t('admin.accounts.formSections.errors')">
      <!-- Custom error codes -->
      <SettingRow
        :label="t('admin.accounts.customErrorCodes')"
        :hint="[t('admin.accounts.customErrorCodesHint'), t('admin.accounts.customErrorCodesWarning')]"
        :summary="selectedErrorCodes.length ? [...selectedErrorCodes].sort((a, b) => a - b).join(', ') : undefined"
        :on="enableCustomErrorCodes"
        test-id="bulk-edit-row-custom-error-codes"
      >
        <template #leading>
          <UCheckbox v-model="enableCustomErrorCodes" id="bulk-edit-custom-error-codes-enabled" aria-controls="bulk-edit-custom-error-codes-body" aria-labelledby="bulk-edit-custom-error-codes-label" />
        </template>
        <template #title><span id="bulk-edit-custom-error-codes-label" class="setting-row__label-text">{{ t('admin.accounts.customErrorCodes') }}</span></template>
        <template #fields>
        <div v-if="enableCustomErrorCodes" id="bulk-edit-custom-error-codes-body" class="space-y-3">
          <!-- Error Code Buttons -->
          <div class="flex flex-wrap gap-2">
            <UButton
              :color="selectedErrorCodes.includes(code.value) ? 'error' : 'neutral'"
              :variant="selectedErrorCodes.includes(code.value) ? 'soft' : 'outline'"
              size="sm"
              v-for="code in commonErrorCodes"
              :key="code.value"
              type="button"
              @click="toggleErrorCode(code.value)"
            >{{ code.value }} {{ code.label }}</UButton>
          </div>

          <!-- Manual input -->
          <div class="flex items-center gap-2">
            <UInput
              v-model="customErrorCodeInput"
              id="bulk-edit-custom-error-code-input"
              type="number"
              min="100"
              max="599"
              :placeholder="t('admin.accounts.enterErrorCode')"
              aria-labelledby="bulk-edit-custom-error-codes-label"
              @keyup.enter="addCustomErrorCode"
              class="flex-1"
            />
            <UButton color="neutral" variant="outline" type="button" @click="addCustomErrorCode" class="px-3">
              <UIcon name="i-kubai-plus" class="size-4" />
            </UButton>
          </div>

          <!-- Selected codes summary -->
          <div class="flex flex-wrap gap-1.5">
            <span
              v-for="code in [...selectedErrorCodes].sort((a, b) => a - b)"
              :key="code"
              class="inline-flex items-center gap-1 rounded-full bg-error/10 px-2.5 py-0.5 text-sm font-medium text-error"
            >
              {{ code }}
              <UButton
                color="neutral"
                variant="link"
                square
                size="xs"
                icon="i-kubai-x"
                :aria-label="t('admin.accounts.formActions.remove')"
                class="-me-1 p-0"
                type="button"
                @click="removeErrorCode(code)"
              />
            </span>
            <span v-if="selectedErrorCodes.length === 0" class="text-xs text-muted">
              {{ t('admin.accounts.noneSelectedUsesDefault') }}
            </span>
          </div>
        </div>
        </template>
      </SettingRow>
      </SettingGroup>

      <SettingGroup v-if="allAnthropicOAuthOrSetupToken" :title="t('admin.accounts.formSections.limits')">
      <!-- RPM Limit (仅全部为 Anthropic OAuth/SetupToken 时显示) -->
      <SettingRow
        :label="t('admin.accounts.quotaControl.rpmLimit.label')"
        :hint="t('admin.accounts.quotaControl.rpmLimit.hint')"
        :summary="rpmLimitEnabled && bulkBaseRpm ? `${bulkBaseRpm} RPM` : undefined"
        :on="enableRpmLimit"
        test-id="bulk-edit-row-rpm-limit"
      >
        <template #leading>
          <UCheckbox v-model="enableRpmLimit" id="bulk-edit-rpm-limit-enabled" aria-controls="bulk-edit-rpm-limit-body" aria-labelledby="bulk-edit-rpm-limit-label" />
        </template>
        <template #title><span id="bulk-edit-rpm-limit-label" class="setting-row__label-text">{{ t('admin.accounts.quotaControl.rpmLimit.label') }}</span></template>
        <template #control>
          <span :class="!enableRpmLimit && 'pointer-events-none opacity-50'" class="inline-flex">
            <Toggle v-model="rpmLimitEnabled" :aria-label="t('admin.accounts.quotaControl.rpmLimit.label')" />
          </span>
        </template>
        <template #fields>
        <div
          id="bulk-edit-rpm-limit-body"
          :class="!enableRpmLimit && 'pointer-events-none opacity-50'"
          role="group"
          aria-labelledby="bulk-edit-rpm-limit-label"
        >
          <div v-if="rpmLimitEnabled" class="space-y-3">
            <HintFormField :label="t('admin.accounts.quotaControl.rpmLimit.baseRpm')" :hint="t('admin.accounts.quotaControl.rpmLimit.baseRpmHint')">
              <UInput
                v-model.number="bulkBaseRpm"
                type="number"
                min="1"
                max="1000"
                step="1"
                :placeholder="t('admin.accounts.quotaControl.rpmLimit.baseRpmPlaceholder')"
                class="w-full"
              />
            </HintFormField>

            <div>
              <label class="mb-1.5 block text-sm font-medium text-default text-xs">{{ t('admin.accounts.quotaControl.rpmLimit.strategy') }}</label>
              <div class="inline-flex gap-0.5 rounded-full bg-accented p-0.5" role="group" :aria-label="t('admin.accounts.quotaControl.rpmLimit.strategy')">
                <UButton
                  :color="bulkRpmStrategy === 'tiered' ? 'primary' : 'neutral'"
                  :variant="bulkRpmStrategy === 'tiered' ? 'soft' : 'ghost'"
                  :aria-pressed="bulkRpmStrategy === 'tiered'"
                  size="xs"
                  class="rounded-full"
                  type="button"
                  @click="bulkRpmStrategy = 'tiered'"
                >{{ t('admin.accounts.quotaControl.rpmLimit.strategyTiered') }}</UButton>
                <UButton
                  :color="bulkRpmStrategy === 'sticky_exempt' ? 'primary' : 'neutral'"
                  :variant="bulkRpmStrategy === 'sticky_exempt' ? 'soft' : 'ghost'"
                  :aria-pressed="bulkRpmStrategy === 'sticky_exempt'"
                  size="xs"
                  class="rounded-full"
                  type="button"
                  @click="bulkRpmStrategy = 'sticky_exempt'"
                >{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExempt') }}</UButton>
              </div>
            </div>

            <HintFormField v-if="bulkRpmStrategy === 'tiered'" :label="t('admin.accounts.quotaControl.rpmLimit.stickyBuffer')" :hint="t('admin.accounts.quotaControl.rpmLimit.stickyBufferHint')">
              <UInput
                v-model.number="bulkRpmStickyBuffer"
                type="number"
                min="1"
                step="1"
                :placeholder="t('admin.accounts.quotaControl.rpmLimit.stickyBufferPlaceholder')"
                class="w-full"
              />
            </HintFormField>

            </div>
          </div>
        </template>
      </SettingRow>

        <!-- 用户消息限速模式（独立于 RPM 开关，始终可见） -->
      <SettingRow
        :label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')"
        :hint="t('admin.accounts.quotaControl.rpmLimit.userMsgQueueHint')"
        :summary="umqModeOptions.find((o) => o.value === userMsgQueueMode)?.label"
        :on="userMsgQueueMode != null"
        test-id="bulk-edit-row-user-msg-queue"
      >
        <!-- No "change this field" box: picking a mode is the change, picking it again clears it. The
             spacer keeps the name on the same axis as the ticked rows above. -->
        <template #leading><span class="inline-block size-4" aria-hidden="true" /></template>
        <template #control>
          <div class="inline-flex flex-wrap justify-end gap-0.5 rounded-2xl bg-accented p-0.5" role="group" :aria-label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')">
            <UButton
              :color="userMsgQueueMode === opt.value ? 'primary' : 'neutral'"
              :variant="userMsgQueueMode === opt.value ? 'soft' : 'ghost'"
              :aria-pressed="userMsgQueueMode === opt.value"
              class="rounded-full whitespace-nowrap"
              size="xs"
              type="button"
              v-for="opt in umqModeOptions"
              :key="opt.value"
              @click="userMsgQueueMode = userMsgQueueMode === opt.value ? null : opt.value"
            >{{ opt.label }}</UButton>
          </div>
        </template>
      </SettingRow>
      </SettingGroup>
          </div>
        </template>
      </UCollapsible>

      <SettingGroup :title="t('nav.groups')">
      <!-- Groups -->
      <SettingRow
        :label="t('nav.groups')"
        :summary="t('common.settingsSummary.itemCount', { count: groupIds.length })"
        :on="enableGroups"
        test-id="bulk-edit-row-groups"
      >
        <template #leading>
          <UCheckbox v-model="enableGroups" id="bulk-edit-groups-enabled" aria-controls="bulk-edit-groups" aria-labelledby="bulk-edit-groups-label" />
        </template>
        <template #title><span id="bulk-edit-groups-label" class="setting-row__label-text">{{ t('nav.groups') }}</span></template>
        <template #fields>
        <div id="bulk-edit-groups" :class="!enableGroups && 'pointer-events-none opacity-50'">
          <GroupSelector
            v-model="groupIds"
            :groups="groups"
            :platforms="targetSelectedPlatforms"
            :mixed-scheduling="targetMixedScheduling"
            aria-labelledby="bulk-edit-groups-label"
          />
          <p v-if="isMixedPlatform" class="mt-1.5 text-xs text-muted">
            {{ t('admin.accounts.bulkEdit.mixedPlatformGroupsHint') }}
          </p>
        </div>
        </template>
      </SettingRow>
      </SettingGroup>
      </SettingPanel>
    </form>

    <template #footer>
      <div class="flex justify-end gap-3">
        <UButton color="neutral" variant="outline" type="button" @click="handleClose">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          color="primary"
          variant="solid"
          type="submit"
          form="bulk-edit-account-form"
          :disabled="submitting" :loading="submitting"
        >
          {{
            submitting ? t('admin.accounts.bulkEdit.updating') : t('admin.accounts.bulkEdit.submit')
          }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <ConfirmDialog
    :show="showMixedChannelWarning"
    :title="t('admin.accounts.mixedChannelWarningTitle')"
    :message="mixedChannelWarningMessage"
    :confirm-text="t('common.confirm')"
    :cancel-text="t('common.cancel')"
    :danger="true"
    @confirm="handleMixedChannelConfirm"
    @cancel="handleMixedChannelCancel"
  />
</template>

<script setup lang="ts">
import '@/components/admin/page/admin-page.css'
import { ref, watch, computed } from 'vue'
import { ensureSubmittableAccountConcurrency, type ConcurrencyInputLike } from '@/components/account/accountConcurrency'
import { applyAccountLoadFactorInputUpdate } from '@/components/account/accountLoadFactor'
import { OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY } from '@/components/account/openaiServiceTierBilling'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import type {
  Proxy as ProxyConfig,
  AdminGroup,
  AccountPlatform,
  AccountType,
  OpenAICompactMode,
  OpenAIEndpointCapability,
  OpenAIResponsesMode
} from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import SettingPanel from '@/components/common/SettingPanel.vue'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import Icon from '@/components/icons/Icon.vue'
import {
  buildModelMappingObject as buildModelMappingPayload,
  getPresetMappingsByPlatform
} from '@/composables/useModelWhitelist'
import HeaderOverrideEditor from '@/components/account/HeaderOverrideEditor.vue'
import {
  buildHeaderOverridesObject,
  isHeaderOverrideCapable,
  validateHeaderOverrideRows,
  HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY,
  HEADER_OVERRIDES_CREDENTIAL_KEY,
  type HeaderOverrideRow
} from '@/components/account/credentialsBuilder'
import GrokBaseUrlPresets from '@/components/account/GrokBaseUrlPresets.vue'
import OpenAIImageSizeTiersField from '@/components/account/OpenAIImageSizeTiersField.vue'
import {
  OPENAI_IMAGE_SIZE_TIERS,
  OPENAI_IMAGE_SIZE_TIERS_EXTRA_KEY,
  openAIImageSizeTiersPayload,
  type OpenAIImageSizeTier
} from '@/components/account/openaiImageSizeTiers'
import {
  OPENAI_WS_MODE_CTX_POOL,
  OPENAI_WS_MODE_OFF,
  OPENAI_WS_MODE_PASSTHROUGH,
  OPENAI_WS_MODE_HTTP_BRIDGE,
  isOpenAIWSModeEnabled,
  resolveOpenAIWSModeConcurrencyHintKey
} from '@/utils/openaiWsMode'
import type { OpenAIWSMode } from '@/utils/openaiWsMode'
import Toggle from '@/components/common/Toggle.vue'
import { confirm } from '@/composables/useConfirmation'
import { useSerialModelWhitelistSync } from '@/composables/useSerialModelWhitelistSync'
interface Props {
  show: boolean
  accountIds: number[]
  selectedPlatforms: AccountPlatform[]
  selectedTypes: AccountType[]
  selectedMixedScheduling?: boolean
  target?: {
    mode: 'selected' | 'filtered'
    filters?: Record<string, unknown>
    previewCount?: number
    selectedPlatforms?: AccountPlatform[]
    selectedTypes?: AccountType[]
    mixedScheduling?: boolean
  }
  proxies: ProxyConfig[]
  groups: AdminGroup[]
}

const props = withDefaults(defineProps<Props>(), {
  selectedMixedScheduling: undefined
})
const emit = defineEmits<{
  close: []
  updated: []
}>()

const { t } = useI18n()
const appStore = useAppStore()

// Platform awareness
const targetMode = computed(() => props.target?.mode ?? 'selected')
const targetPreviewCount = computed(() => props.target?.previewCount ?? props.accountIds.length)
const targetSelectedPlatforms = computed(() => props.target?.selectedPlatforms ?? props.selectedPlatforms)
const targetSelectedTypes = computed(() => props.target?.selectedTypes ?? props.selectedTypes)
// Antigravity mixed-scheduling eligibility:
// - `true`: every Antigravity target enables `extra.mixed_scheduling`
// - `false`: at least one Antigravity target disables it -> hide Anthropic/Gemini groups
// - `undefined` (unknown, e.g. filtered mode beyond preview page or omitted metadata):
//   keep Anthropic/Gemini choices selectable and rely on backend pre-write validation.
const targetMixedScheduling = computed<boolean>(() => {
  const explicit =
    props.target && 'mixedScheduling' in props.target
      ? props.target.mixedScheduling
      : props.selectedMixedScheduling
  if (typeof explicit === 'boolean') return explicit
  return true
})
// Grok 快捷端点仅在所选账号全部为 grok 平台时展示（其他平台不显示）
const allTargetsGrok = computed(
  () =>
    targetSelectedPlatforms.value.length > 0 &&
    targetSelectedPlatforms.value.every((p) => p === 'grok')
)
const isMixedPlatform = computed(() => targetSelectedPlatforms.value.length > 1)

const allOpenAIPassthroughCapable = computed(() => {
  return (
    targetSelectedPlatforms.value.length === 1 &&
    targetSelectedPlatforms.value[0] === 'openai' &&
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every(t => t === 'oauth' || t === 'setup-token' || t === 'apikey')
  )
})

const allOpenAIOAuth = computed(() => {
  return (
    targetSelectedPlatforms.value.length === 1 &&
    targetSelectedPlatforms.value[0] === 'openai' &&
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every(t => t === 'oauth' || t === 'setup-token')
  )
})

// 严格 OAuth（不含 setup-token）：namespace 摊平兼容开关只对 OAuth 账号生效
const allOpenAIOAuthOnly = computed(() => {
  return (
    targetSelectedPlatforms.value.length === 1 &&
    targetSelectedPlatforms.value[0] === 'openai' &&
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every(t => t === 'oauth')
  )
})

const allOpenAIAPIKey = computed(() => {
  return (
    targetSelectedPlatforms.value.length === 1 &&
    targetSelectedPlatforms.value[0] === 'openai' &&
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every(t => t === 'apikey')
  )
})

// 上游倍率自动探测已放宽到全部 API-key 平台：只要求所选类型全为 apikey，
// 平台不限（sub2api 上游即可应答 /v1/sub2api/billing）。
const allBillingProbeCapable = computed(() => {
  return (
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every(t => t === 'apikey')
  )
})

// 是否全部为支持请求头覆写的平台/账号类型
// 所选平台 × 所选类型的全组合均需具备覆写资格（实际选中账号是该组合的子集，
// 按交叉积判定偏保守但绝不放行不合资格的账号）
const allHeaderOverrideCapable = computed(() => {
  return (
    targetSelectedPlatforms.value.length > 0 &&
    targetSelectedTypes.value.length > 0 &&
    targetSelectedPlatforms.value.every(p =>
      targetSelectedTypes.value.every(ty => isHeaderOverrideCapable(p, ty))
    )
  )
})

// 是否全部为 Anthropic OAuth/SetupToken（RPM 配置仅在此条件下显示）
const allAnthropicOAuthOrSetupToken = computed(() => {
  return (
    targetSelectedPlatforms.value.length === 1 &&
    targetSelectedPlatforms.value[0] === 'anthropic' &&
    targetSelectedTypes.value.every(t => t === 'oauth' || t === 'setup-token')
  )
})

const filteredPresets = computed(() => {
  if (targetSelectedPlatforms.value.length === 0) return []

  const dedupedPresets = new Map<string, ReturnType<typeof getPresetMappingsByPlatform>[number]>()
  for (const platform of targetSelectedPlatforms.value) {
    for (const preset of getPresetMappingsByPlatform(platform)) {
      const key = `${preset.from}=>${preset.to}`
      if (!dedupedPresets.has(key)) {
        dedupedPresets.set(key, preset)
      }
    }
  }

  return Array.from(dedupedPresets.values())
})

// Model mapping type
interface ModelMapping {
  from: string
  to: string
}

// State - field enable flags
const enableBaseUrl = ref(false)
const enableModelRestriction = ref(false)
const enableCustomErrorCodes = ref(false)
const enableInterceptWarmup = ref(false)
// 身份上报变量仅 api_key 账号可用：所选账号里只要混有其它类型就不开放
const headerOverrideAllowVariables = computed(
  () =>
    targetSelectedTypes.value.length > 0 &&
    targetSelectedTypes.value.every((type) => type === 'apikey')
)
const enableHeaderOverride = ref(false)
const enableProxy = ref(false)
const enableConcurrency = ref(false)
const enableLoadFactor = ref(false)
const enablePriority = ref(false)
const enableRateMultiplier = ref(false)
const enableStatus = ref(false)
const enableGroups = ref(false)
const enableOpenAIPassthrough = ref(false)
const enableOpenAIFlattenNamespaces = ref(false)
const enableOpenAILongContextBilling = ref(false)
const enableOpenAIIgnoreDefaultServiceTierDowngrade = ref(false)
const enableOpenAIImageSizeTiers = ref(false)
const enableOpenAIEndpointCapabilities = ref(false)
const enableOpenAIResponsesMode = ref(false)
const enableOpenAIWSMode = ref(false)
const enableOpenAIAPIKeyWSMode = ref(false)
const enableUpstreamBillingAutoProbe = ref(false)
const enableUpstreamBillingProbeIntervals = ref(false)
const bulkProbeIntervalInput = ref('')
const bulkProbeBalanceIntervalInput = ref('')
const enableUpstreamRateGuard = ref(false)
const upstreamRateGuardEnabled = ref(false)
const upstreamRateGuardMode = ref<'selling_price' | 'custom' | 'both'>('selling_price')
const upstreamRateGuardMaxRate = ref<number | null>(null)
const upstreamRateGuardAutoResume = ref(true)
const upstreamRateGuardModeOptions = computed(() => [
  { value: 'selling_price', label: t('admin.accounts.upstreamRateGuard.modes.sellingPrice') },
  { value: 'custom', label: t('admin.accounts.upstreamRateGuard.modes.custom') },
  { value: 'both', label: t('admin.accounts.upstreamRateGuard.modes.both') }
])
const enableCodexCLIOnly = ref(false)
const enableCodexCLIOnlyAppServer = ref(false)
const enableCodexRequestCompression = ref(false)
const enableOpenAICompactMode = ref(false)
const enableOpenAICompactModelMapping = ref(false)
const enableRpmLimit = ref(false)
const enableModelAutoSync = ref(false)

// State - field values
const submitting = ref(false)
const showMixedChannelWarning = ref(false)
const mixedChannelWarningMessage = ref('')
const pendingUpdatesForConfirm = ref<Record<string, unknown> | null>(null)
const baseUrl = ref('')
const modelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const allowedModels = ref<string[]>([])
const modelMappings = ref<ModelMapping[]>([])
const selectedErrorCodes = ref<number[]>([])
const customErrorCodeInput = ref<number | null>(null)
const interceptWarmupRequests = ref(false)
const headerOverrideEnabled = ref(false)
const headerOverrideRows = ref<HeaderOverrideRow[]>([])
const proxyId = ref<number | null>(null)
const concurrency = ref(1)
const concurrencyInputEl = ref<ConcurrencyInputLike>(null)
const loadFactor = ref<number | null>(null)
const loadFactorInputEl = ref<ConcurrencyInputLike>(null)
function handleLoadFactorUpdate(value: unknown) {
  loadFactor.value = applyAccountLoadFactorInputUpdate(value, loadFactorInputEl.value)
}
const priority = ref(1)
const rateMultiplier = ref(1)
const status = ref<'active' | 'inactive'>('active')
const groupIds = ref<number[]>([])
const openaiPassthroughEnabled = ref(false)
// Codex namespace 工具摊平兼容开关（仅 OAuth），缺省关闭即原样保留
const openaiFlattenNamespacesEnabled = ref(false)
const openAILongContextBillingEnabled = ref(false)
const openAIIgnoreDefaultServiceTierDowngradeEnabled = ref(false)
// 生图尺寸档位批量值：全选提交空列表表示不限。
const openAIImageSizeTiers = ref<OpenAIImageSizeTier[]>([...OPENAI_IMAGE_SIZE_TIERS])
const openAIEndpointCapabilities = ref<OpenAIEndpointCapability[]>([
  'chat_completions',
  'embeddings'
])
const openAIResponsesMode = ref<OpenAIResponsesMode>('auto')
const openaiOAuthResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_OFF)
const openaiAPIKeyResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_OFF)
const upstreamBillingAutoProbeMode = ref<'enabled' | 'disabled'>('enabled')
const codexCLIOnlyEnabled = ref(false)
const codexCLIOnlyAppServerEnabled = ref(false)
const codexRequestCompressionEnabled = ref(false)
type CodexFingerprintMode = 'off' | 'device' | 'session' | 'full'
const enableCodexFingerprintMode = ref(false)
const codexFingerprintMode = ref<CodexFingerprintMode>('off')
const codexFingerprintModeOptions = computed(() => [
  { value: 'off' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintOff') },
  { value: 'device' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintDevice') },
  { value: 'session' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintSession') },
  { value: 'full' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintFull') },
])
const openAICompactMode = ref<OpenAICompactMode>('auto')
const openAICompactModelMappings = ref<ModelMapping[]>([])
const rpmLimitEnabled = ref(false)
const modelAutoSyncEnabled = ref(true)
const modelAutoSyncInterval = ref('default')
const modelAutoSyncCustomIntervalInput = ref('')
const bulkGlobalAutoSyncDefaultEnabled = ref(true)
const bulkGlobalAutoSyncDefaultHours = ref(1)
const { state: modelSyncState, start: startSerialModelSync, reset: resetSerialModelSync } = useSerialModelWhitelistSync()
const autoSyncIntervalOptions = computed(() => [
  {
    value: 'default',
    label: t('admin.accounts.bulkEdit.autoSyncIntervalDefault', { hours: bulkGlobalAutoSyncDefaultHours.value }),
  },
  ...[1, 6, 12, 24, 72].map(hours => ({
    value: String(hours),
    label: t('admin.accounts.bulkEdit.autoSyncIntervalHours', { hours }),
  })),
  {
    value: 'custom',
    label: t('admin.accounts.bulkEdit.autoSyncIntervalCustom'),
  },
])

const hydrateBulkGlobalAutoSyncSettings = async () => {
  if (typeof adminAPI.accounts.getModelWhitelistAutoSyncSettings !== 'function') return
  try {
    const settings = await adminAPI.accounts.getModelWhitelistAutoSyncSettings()
    if (!settings) return
    bulkGlobalAutoSyncDefaultEnabled.value = settings.default_enabled !== false
    if (typeof settings.default_interval_hours === 'number' && settings.default_interval_hours >= 1) {
      bulkGlobalAutoSyncDefaultHours.value = settings.default_interval_hours
    }
  } catch {
    // Non-blocking global default hydration.
  }
}
const modelSyncPercent = computed(() => {
  const total = modelSyncState.value.total
  return total > 0 ? Math.round((modelSyncState.value.completed / total) * 100) : 0
})
const bulkBaseRpm = ref<number | null>(null)
const bulkRpmStrategy = ref<'tiered' | 'sticky_exempt'>('tiered')
const bulkRpmStickyBuffer = ref<number | null>(null)
const userMsgQueueMode = ref<string | null>(null)
const umqModeOptions = computed(() => [
  { value: '', label: t('admin.accounts.quotaControl.rpmLimit.umqModeOff') },
  { value: 'throttle', label: t('admin.accounts.quotaControl.rpmLimit.umqModeThrottle') },
  { value: 'serialize', label: t('admin.accounts.quotaControl.rpmLimit.umqModeSerialize') },
])

// Common HTTP error codes
const commonErrorCodes = [
  { value: 401, label: 'Unauthorized' },
  { value: 403, label: 'Forbidden' },
  { value: 429, label: 'Rate Limit' },
  { value: 500, label: 'Server Error' },
  { value: 502, label: 'Bad Gateway' },
  { value: 503, label: 'Unavailable' },
  { value: 529, label: 'Overloaded' }
]

const statusOptions = computed(() => [
  { value: 'active', label: t('common.active') },
  { value: 'inactive', label: t('common.inactive') }
])
const upstreamBillingAutoProbeOptions = computed(() => [
  { value: 'enabled', label: t('common.enabled') },
  { value: 'disabled', label: t('common.disabled') }
])
const isOpenAIModelRestrictionDisabled = computed(
  () =>
    allOpenAIPassthroughCapable.value &&
    enableOpenAIPassthrough.value &&
    openaiPassthroughEnabled.value
)

const openAIWSModeOptions = computed(() => [
  { value: OPENAI_WS_MODE_OFF, label: t('admin.accounts.openai.wsModeOff') },
  { value: OPENAI_WS_MODE_CTX_POOL, label: t('admin.accounts.openai.wsModeCtxPool') },
  { value: OPENAI_WS_MODE_PASSTHROUGH, label: t('admin.accounts.openai.wsModePassthrough') },
  { value: OPENAI_WS_MODE_HTTP_BRIDGE, label: t('admin.accounts.openai.wsModeHttpBridge') }
])
const openAICompactModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.compactModeAuto') },
  { value: 'force_on', label: t('admin.accounts.openai.compactModeForceOn') },
  { value: 'force_off', label: t('admin.accounts.openai.compactModeForceOff') }
])
const openAIResponsesModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.responsesModeAuto') },
  { value: 'force_responses', label: t('admin.accounts.openai.responsesModeForceResponses') },
  {
    value: 'force_chat_completions',
    label: t('admin.accounts.openai.responsesModeForceChatCompletions')
  }
])
const openAITextEndpointCapabilityLabel = computed(() => {
  if (openAIResponsesMode.value === 'force_responses') {
    return t('admin.accounts.openai.capabilityResponses')
  }
  if (openAIResponsesMode.value === 'force_chat_completions') {
    return t('admin.accounts.openai.capabilityChatCompletions')
  }
  return t('admin.accounts.openai.capabilityTextAuto')
})
const openAIEndpointCapabilityOptions = computed<
  Array<{ value: OpenAIEndpointCapability; label: string }>
>(() => [
  { value: 'chat_completions', label: openAITextEndpointCapabilityLabel.value },
  { value: 'embeddings', label: t('admin.accounts.openai.capabilityEmbeddings') },
  { value: 'seedance', label: 'Seedance / Ark video' }
])
const openAITextGenerationCapabilityEnabled = computed(() =>
  openAIEndpointCapabilities.value.includes('chat_completions')
)
const openAIResponsesModeApplicable = computed(
  () => !enableOpenAIEndpointCapabilities.value || openAITextGenerationCapabilityEnabled.value
)

const normalizeOpenAIEndpointCapabilities = (values: OpenAIEndpointCapability[]): OpenAIEndpointCapability[] => {
  const allowed: OpenAIEndpointCapability[] = ['chat_completions', 'embeddings', 'seedance']
  const selected = allowed.filter((value) => values.includes(value))
  return selected.length > 0 ? selected : ['chat_completions', 'embeddings']
}

const toggleOpenAIEndpointCapability = (
  capability: OpenAIEndpointCapability,
  event?: Event
) => {
  if (openAIEndpointCapabilities.value.includes(capability)) {
    if (openAIEndpointCapabilities.value.length <= 1) {
      const input = event?.target as HTMLInputElement | null
      if (input) input.checked = true
      return
    }
    openAIEndpointCapabilities.value = openAIEndpointCapabilities.value.filter(
      (value) => value !== capability
    )
    if (!openAITextGenerationCapabilityEnabled.value) {
      openAIResponsesMode.value = 'auto'
    }
    return
  }
  openAIEndpointCapabilities.value = normalizeOpenAIEndpointCapabilities([
    ...openAIEndpointCapabilities.value,
    capability
  ])
}
const openAIWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiOAuthResponsesWebSocketV2Mode.value)
)
const openAIAPIKeyWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiAPIKeyResponsesWebSocketV2Mode.value)
)

// Model mapping helpers
const addModelMapping = () => {
  modelMappings.value.push({ from: '', to: '' })
}

const removeModelMapping = (index: number) => {
  modelMappings.value.splice(index, 1)
}

const addOpenAICompactModelMapping = () => {
  openAICompactModelMappings.value.push({ from: '', to: '' })
}

const removeOpenAICompactModelMapping = (index: number) => {
  openAICompactModelMappings.value.splice(index, 1)
}

const addPresetMapping = (from: string, to: string) => {
  const exists = modelMappings.value.some((m) => m.from === from)
  if (exists) {
    appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
    return
  }
  modelMappings.value.push({ from, to })
}

// Error code helpers
const toggleErrorCode = async (code: number) => {
  const index = selectedErrorCodes.value.indexOf(code)
  if (index === -1) {
    // Adding code - check for 429/529 warning
    if (code === 429) {
      if (!(await confirm(t('admin.accounts.customErrorCodes429Warning')))) {
        return
      }
    } else if (code === 529) {
      if (!(await confirm(t('admin.accounts.customErrorCodes529Warning')))) {
        return
      }
    }
    selectedErrorCodes.value.push(code)
  } else {
    selectedErrorCodes.value.splice(index, 1)
  }
}

const addCustomErrorCode = async () => {
  const code = customErrorCodeInput.value
  if (code === null || code < 100 || code > 599) {
    appStore.showError(t('admin.accounts.invalidErrorCode'))
    return
  }
  if (selectedErrorCodes.value.includes(code)) {
    appStore.showInfo(t('admin.accounts.errorCodeExists'))
    return
  }
  // Check for 429/529 warning
  if (code === 429) {
    if (!(await confirm(t('admin.accounts.customErrorCodes429Warning')))) {
      return
    }
  } else if (code === 529) {
    if (!(await confirm(t('admin.accounts.customErrorCodes529Warning')))) {
      return
    }
  }
  selectedErrorCodes.value.push(code)
  customErrorCodeInput.value = null
}

const removeErrorCode = (code: number) => {
  const index = selectedErrorCodes.value.indexOf(code)
  if (index !== -1) {
    selectedErrorCodes.value.splice(index, 1)
  }
}

const buildModelMappingObject = (): Record<string, string> | null => {
  return buildModelMappingPayload(
    modelRestrictionMode.value,
    allowedModels.value,
    modelMappings.value
  )
}

const buildOpenAICompactModelMapping = (): Record<string, string> | null => {
  return buildModelMappingPayload('mapping', [], openAICompactModelMappings.value)
}

const buildUpdatePayload = (): Record<string, unknown> | null => {
  const updates: Record<string, unknown> = {}
  const credentials: Record<string, unknown> = {}
  let credentialsChanged = false
  const applyOpenAILongContextBilling =
    enableOpenAILongContextBilling.value && allOpenAIPassthroughCapable.value
  const applyOpenAIEndpointCapabilities =
    enableOpenAIEndpointCapabilities.value && allOpenAIAPIKey.value
  const applyOpenAIResponsesMode = enableOpenAIResponsesMode.value && allOpenAIAPIKey.value
  const ensureExtra = (): Record<string, unknown> => {
    if (!updates.extra) {
      updates.extra = {}
    }
    return updates.extra as Record<string, unknown>
  }

  if (enableProxy.value) {
    // 后端期望 proxy_id: 0 表示清除代理，而不是 null
    updates.proxy_id = proxyId.value === null ? 0 : proxyId.value
  }

  if (enableConcurrency.value) {
    updates.concurrency = concurrency.value
  }

  if (enableLoadFactor.value) {
    // 空值/NaN/0 时发送 0（后端约定 <= 0 表示清除）
    const lf = loadFactor.value
    updates.load_factor = (lf != null && !Number.isNaN(lf) && lf > 0) ? lf : 0
  }

  if (enablePriority.value) {
    updates.priority = priority.value
  }

  if (enableRateMultiplier.value) {
    updates.rate_multiplier = rateMultiplier.value
  }

  if (enableStatus.value) {
    updates.status = status.value
  }

  if (enableGroups.value) {
    updates.group_ids = groupIds.value
  }

  if (enableBaseUrl.value) {
    const baseUrlValue = baseUrl.value.trim()
    if (baseUrlValue) {
      credentials.base_url = baseUrlValue
      credentialsChanged = true
    }
  }

  if (enableOpenAIPassthrough.value) {
    const extra = ensureExtra()
    extra.openai_passthrough = openaiPassthroughEnabled.value
    if (!openaiPassthroughEnabled.value) {
      extra.openai_oauth_passthrough = false
    }
  }

  // 同时校验可见性：勾选后又改了目标筛选条件时，不应把该键写到非 OAuth 账号上
  if (enableOpenAIFlattenNamespaces.value && allOpenAIOAuthOnly.value) {
    const extra = ensureExtra()
    extra.openai_responses_flatten_namespaces = openaiFlattenNamespacesEnabled.value
  }

  if (applyOpenAILongContextBilling) {
    const extra = ensureExtra()
    extra.openai_long_context_billing_enabled = openAILongContextBillingEnabled.value
  }

  if (enableOpenAIIgnoreDefaultServiceTierDowngrade.value && allOpenAIAPIKey.value) {
    const extra = ensureExtra()
    extra[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY] =
      openAIIgnoreDefaultServiceTierDowngradeEnabled.value
  }

  // extra 按 JSONB 合并写入，不限档位用空列表覆盖旧值。
  if (enableOpenAIImageSizeTiers.value && allOpenAIPassthroughCapable.value) {
    ensureExtra()[OPENAI_IMAGE_SIZE_TIERS_EXTRA_KEY] = openAIImageSizeTiersPayload(openAIImageSizeTiers.value) ?? []
  }

  if (applyOpenAIEndpointCapabilities) {
    credentials.openai_capabilities =
      openAIEndpointCapabilities.value.length === 2
        ? null
        : [...openAIEndpointCapabilities.value]
    credentialsChanged = true
  }

  if (
    applyOpenAIResponsesMode ||
    (applyOpenAIEndpointCapabilities && !openAITextGenerationCapabilityEnabled.value)
  ) {
    const extra = ensureExtra()
    extra.openai_responses_mode =
      !openAIResponsesModeApplicable.value || openAIResponsesMode.value === 'auto'
        ? null
        : openAIResponsesMode.value
  }

  if (enableModelRestriction.value && !isOpenAIModelRestrictionDisabled.value) {
    // 统一使用 model_mapping 字段
    if (modelRestrictionMode.value === 'whitelist') {
      // 白名单模式：将模型转换为 model_mapping 格式（key=value）
      // 空白名单表示“支持所有模型”，需显式发送空对象以覆盖已有限制。
      const mapping: Record<string, string> = {}
      for (const m of allowedModels.value) {
        mapping[m] = m
      }
      credentials.model_mapping = mapping
      credentialsChanged = true
    } else {
      // 映射模式下空配置同样表示“支持所有模型”。
      const modelMapping = buildModelMappingObject()
      credentials.model_mapping = modelMapping ?? {}
      credentialsChanged = true
    }
  }

  if (enableModelAutoSync.value) {
    // Persisted as an account-level policy; the sync itself stays a serial read-then-write
    // job so an upstream outage can never wipe a working whitelist.
    const extra = ensureExtra()
    if (modelAutoSyncInterval.value === 'default') {
      if (modelAutoSyncEnabled.value === bulkGlobalAutoSyncDefaultEnabled.value) {
        // Matches global defaults: clear per-account override so accounts follow global defaults dynamically.
        extra.model_whitelist_auto_sync = null
      } else {
        extra.model_whitelist_auto_sync = {
          enabled: modelAutoSyncEnabled.value,
          use_global_default_interval: true,
          mode: 'whitelist',
        }
      }
    } else {
      const parsedHours =
        modelAutoSyncInterval.value === 'custom'
          ? Math.max(1, Math.min(720, Math.trunc(Number(modelAutoSyncCustomIntervalInput.value) || bulkGlobalAutoSyncDefaultHours.value)))
          : Number(modelAutoSyncInterval.value) || bulkGlobalAutoSyncDefaultHours.value
      extra.model_whitelist_auto_sync = {
        enabled: modelAutoSyncEnabled.value,
        interval_hours: parsedHours,
        mode: 'whitelist',
      }
    }
  }

  if (enableCustomErrorCodes.value) {
    credentials.custom_error_codes_enabled = true
    credentials.custom_error_codes = [...selectedErrorCodes.value]
    credentialsChanged = true
  }

  if (enableInterceptWarmup.value) {
    credentials.intercept_warmup_requests = interceptWarmupRequests.value
    credentialsChanged = true
  }

  if (enableHeaderOverride.value) {
    // 后端使用 JSONB || merge 语义：关闭时显式写入 false + 空对象以清除旧配置
    credentials[HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY] = headerOverrideEnabled.value
    credentials[HEADER_OVERRIDES_CREDENTIAL_KEY] = headerOverrideEnabled.value
      ? buildHeaderOverridesObject(headerOverrideRows.value)
      : {}
    credentialsChanged = true
  }

  if (enableOpenAIWSMode.value) {
    const extra = ensureExtra()
    extra.openai_oauth_responses_websockets_v2_mode = openaiOAuthResponsesWebSocketV2Mode.value
    extra.openai_oauth_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(
      openaiOAuthResponsesWebSocketV2Mode.value
    )
  }

  if (enableOpenAIAPIKeyWSMode.value) {
    const extra = ensureExtra()
    extra.openai_apikey_responses_websockets_v2_mode = openaiAPIKeyResponsesWebSocketV2Mode.value
    extra.openai_apikey_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(
      openaiAPIKeyResponsesWebSocketV2Mode.value
    )
  }

  if (enableUpstreamBillingAutoProbe.value) {
    updates.upstream_billing_probe_enabled = upstreamBillingAutoProbeMode.value === 'enabled'
  }

  if (enableUpstreamBillingProbeIntervals.value) {
    const parseBulkInterval = (raw: string | number | null | undefined): number | null => {
      const s = String(raw ?? '').trim()
      if (s === '') return null
      const n = Number(s)
      if (!Number.isFinite(n) || !Number.isInteger(n) || (n !== 0 && (n < 5 || n > 1440))) {
        return -1
      }
      return n
    }
    const rInt = parseBulkInterval(bulkProbeIntervalInput.value)
    const bInt = parseBulkInterval(bulkProbeBalanceIntervalInput.value)
    if (rInt !== null && rInt >= 0) {
      updates.upstream_billing_probe_interval_minutes = rInt
    }
    if (bInt !== null && bInt >= 0) {
      updates.upstream_billing_probe_balance_interval_minutes = bInt
    }
  }

  if (enableUpstreamRateGuard.value) {
    const extra = ensureExtra()
    const payloadGuard: Record<string, unknown> = {
      enabled: upstreamRateGuardEnabled.value,
      mode: upstreamRateGuardMode.value,
      auto_resume: upstreamRateGuardAutoResume.value,
    }
    if (
      upstreamRateGuardMaxRate.value != null &&
      Number.isFinite(upstreamRateGuardMaxRate.value) &&
      upstreamRateGuardMaxRate.value >= 0
    ) {
      payloadGuard.max_rate_multiplier = upstreamRateGuardMaxRate.value
    }
    extra.upstream_rate_guard = payloadGuard
  }

  if (enableCodexCLIOnly.value) {
    const extra = ensureExtra()
    extra.codex_cli_only = codexCLIOnlyEnabled.value
  }

  // 子开关从属于 codex_cli_only：仅当同一次批量编辑也把父开关设为开启时才写入，
  // 与 Create/Edit 语义对齐，避免在父开关关闭的账号上写入无意义的孤立字段。
  if (
    enableCodexCLIOnlyAppServer.value &&
    enableCodexCLIOnly.value &&
    codexCLIOnlyEnabled.value
  ) {
    const extra = ensureExtra()
    extra.codex_cli_only_allow_app_server = codexCLIOnlyAppServerEnabled.value
  }

  if (enableCodexRequestCompression.value) {
    const extra = ensureExtra()
    extra.codex_request_compression = codexRequestCompressionEnabled.value
  }

  if (enableCodexFingerprintMode.value) {
    const extra = ensureExtra()
    // off 必须显式落键，不能靠删本地键表达。批量更新走 JSONB 顶层合并
    // （extra = COALESCE(extra,'{}') || payload），删掉 payload 里的键只表示
    // "本次不更新该键"，清不掉账号上已有的 device/session/full；而且只删不写会让
    // 整个 payload 退化成 {extra:{}}，被后端 len(req.Extra) > 0 判为空更新直接 400
    // "No updates provided"（#6327）。
    //
    // Create/Edit 那两个表单可以删键，是因为它们提交完整 extra 对象、后端整体
    // SetExtra 覆盖；批量接口只合并增量键，两种持久化语义不能共用同一套写法。
    //
    // 显式 off 与不设置在读取侧完全等价：codexFingerprintModeFromExtra 对空值/
    // 非法值走 default 回落 off，对 "off" 命中同一分支，所以 #5610 定下的
    // "不显式 opt-in 就保持旧客户端身份" 不受影响；ShouldEnsureCodexFingerprintSeed-
    // ForExtraUpdates 同样只在 device/session/full 时要种子，off 不会触发。
    //
    // 与本函数里其它"关闭/清除"字段的写法一致：codex_cli_only 直接落 false，
    // load_factor 落 0，proxy_id 落 0 —— 批量路径一律用显式哨兵值，不用省略。
    extra.codex_fingerprint_mode = codexFingerprintMode.value
  }

  if (enableOpenAICompactMode.value) {
    const extra = ensureExtra()
    extra.openai_compact_mode = openAICompactMode.value
  }

  if (enableOpenAICompactModelMapping.value) {
    credentials.compact_model_mapping = buildOpenAICompactModelMapping() ?? {}
    credentialsChanged = true
  }

  // RPM limit settings (写入 extra 字段)
  if (enableRpmLimit.value) {
    const extra = ensureExtra()
    if (rpmLimitEnabled.value && bulkBaseRpm.value != null && bulkBaseRpm.value > 0) {
      extra.base_rpm = bulkBaseRpm.value
      extra.rpm_strategy = bulkRpmStrategy.value
      if (bulkRpmStickyBuffer.value != null && bulkRpmStickyBuffer.value > 0) {
        extra.rpm_sticky_buffer = bulkRpmStickyBuffer.value
      }
    } else {
      // 关闭 RPM 限制 - 设置 base_rpm 为 0，并用空值覆盖关联字段
      // 后端使用 JSONB || merge 语义，不会删除已有 key，
      // 所以必须显式发送空值来重置（后端读取时会 fallback 到默认值）
      extra.base_rpm = 0
      extra.rpm_strategy = ''
      extra.rpm_sticky_buffer = 0
    }
    updates.extra = extra
  }

  // UMQ mode（独立于 RPM 保存）
  if (userMsgQueueMode.value !== null) {
    const umqExtra = ensureExtra()
    umqExtra.user_msg_queue_mode = userMsgQueueMode.value  // '' = 清除账号级覆盖
    umqExtra.user_msg_queue_enabled = false  // 清理旧字段（JSONB merge）
  }

  if (credentialsChanged) {
    updates.credentials = credentials
  }

  return Object.keys(updates).length > 0 ? updates : null
}

const mixedChannelConfirmed = ref(false)

// 是否需要预检查：改了分组 + 全是单一的 antigravity 或 anthropic 平台
// 多平台混合的情况由 submitBulkUpdate 的 409 catch 兜底
const canPreCheck = () =>
  enableGroups.value &&
  groupIds.value.length > 0 &&
  targetSelectedPlatforms.value.length === 1 &&
  (targetSelectedPlatforms.value[0] === 'antigravity' || targetSelectedPlatforms.value[0] === 'anthropic')

const handleClose = () => {
  showMixedChannelWarning.value = false
  mixedChannelWarningMessage.value = ''
  pendingUpdatesForConfirm.value = null
  mixedChannelConfirmed.value = false
  emit('close')
}

// 预检查：提交前调接口检测，有风险就弹窗阻止，返回 false 表示需要用户确认
const preCheckMixedChannelRisk = async (built: Record<string, unknown>): Promise<boolean> => {
  if (!canPreCheck()) return true
  if (mixedChannelConfirmed.value) return true

  try {
    const result = await adminAPI.accounts.checkMixedChannelRisk({
      platform: targetSelectedPlatforms.value[0],
      group_ids: groupIds.value
    })
    if (!result.has_risk) return true

    pendingUpdatesForConfirm.value = built
    mixedChannelWarningMessage.value = result.message || t('admin.accounts.bulkEdit.failed')
    showMixedChannelWarning.value = true
    return false
  } catch (error: any) {
    appStore.showError(error.message || t('admin.accounts.bulkEdit.failed'))
    return false
  }
}

const handleSubmit = async () => {
  if (targetMode.value === 'selected' && props.accountIds.length === 0) {
    appStore.showError(t('admin.accounts.bulkEdit.noSelection'))
    return
  }

  const hasAnyFieldEnabled =
    enableBaseUrl.value ||
    enableOpenAIPassthrough.value ||
    enableOpenAIFlattenNamespaces.value ||
    (enableOpenAILongContextBilling.value && allOpenAIPassthroughCapable.value) ||
    (enableOpenAIIgnoreDefaultServiceTierDowngrade.value && allOpenAIAPIKey.value) ||
    (enableOpenAIImageSizeTiers.value && allOpenAIPassthroughCapable.value) ||
    (enableOpenAIEndpointCapabilities.value && allOpenAIAPIKey.value) ||
    (enableOpenAIResponsesMode.value && allOpenAIAPIKey.value) ||
    enableModelRestriction.value ||
    enableModelAutoSync.value ||
    enableCustomErrorCodes.value ||
    enableInterceptWarmup.value ||
    enableHeaderOverride.value ||
    enableProxy.value ||
    enableConcurrency.value ||
    enableLoadFactor.value ||
    enablePriority.value ||
    enableRateMultiplier.value ||
    enableStatus.value ||
    enableGroups.value ||
    enableOpenAIWSMode.value ||
    enableOpenAIAPIKeyWSMode.value ||
    enableUpstreamBillingAutoProbe.value ||
    enableUpstreamBillingProbeIntervals.value ||
    enableUpstreamRateGuard.value ||
    enableCodexCLIOnly.value ||
    enableCodexCLIOnlyAppServer.value ||
    enableCodexRequestCompression.value ||
    enableCodexFingerprintMode.value ||
    enableOpenAICompactMode.value ||
    enableOpenAICompactModelMapping.value ||
    enableRpmLimit.value ||
    userMsgQueueMode.value !== null

  if (!hasAnyFieldEnabled) {
    appStore.showError(t('admin.accounts.bulkEdit.noFieldsSelected'))
    return
  }

  if (enableUpstreamBillingProbeIntervals.value) {
    const validateBulkInterval = (raw: string | number | null | undefined): 'empty' | 'ok' | 'invalid' => {
      const s = String(raw ?? '').trim()
      if (s === '') return 'empty'
      const n = Number(s)
      if (!Number.isFinite(n) || !Number.isInteger(n) || (n !== 0 && (n < 5 || n > 1440))) {
        return 'invalid'
      }
      return 'ok'
    }
    const rStatus = validateBulkInterval(bulkProbeIntervalInput.value)
    const bStatus = validateBulkInterval(bulkProbeBalanceIntervalInput.value)
    if (rStatus === 'invalid' || bStatus === 'invalid' || (rStatus === 'empty' && bStatus === 'empty')) {
      appStore.showError(t('admin.accounts.upstreamBilling.bulkIntervalInvalid'))
      return
    }
  }

  // base_url 现在也会作用于 Grok OAuth 订阅账号的转发端点；坏值会让请求期
  // 校验失败、账号请求全挂，因此保存前强制格式校验（与单账号编辑一致）。
  if (enableBaseUrl.value) {
    const trimmedBaseUrl = baseUrl.value.trim()
    if (trimmedBaseUrl && !/^https?:\/\//i.test(trimmedBaseUrl)) {
      appStore.showError(t('admin.accounts.grokCustomBaseUrl.invalid'))
      return
    }
  }

  if (enableHeaderOverride.value && headerOverrideEnabled.value) {
    // 批量保存对 header_overrides 是整键替换：开启但没有任何有效行会把所选账号的
    // 既有覆写配置静默清空，必须显式拦截（清空请走关闭开关的路径，有专门提示）
    if (!headerOverrideRows.value.some((row) => row.name.trim())) {
      appStore.showError(t('admin.accounts.headerOverride.bulkEmptyRows'))
      return
    }
    const headerError = validateHeaderOverrideRows(headerOverrideRows.value, {
      allowVariables: headerOverrideAllowVariables.value
    })
    if (headerError) {
      appStore.showError(t(`admin.accounts.headerOverride.${headerError}`))
      return
    }
  }

  if (
    enableUpstreamRateGuard.value &&
    upstreamRateGuardEnabled.value &&
    (upstreamRateGuardMode.value === 'custom' || upstreamRateGuardMode.value === 'both') &&
    (upstreamRateGuardMaxRate.value == null || !Number.isFinite(upstreamRateGuardMaxRate.value) || upstreamRateGuardMaxRate.value < 0)
  ) {
    appStore.showError(t('admin.accounts.upstreamRateGuard.maxRateRequired'))
    return
  }

  if (
    enableConcurrency.value &&
    !ensureSubmittableAccountConcurrency(concurrency.value, concurrencyInputEl.value)
  ) {
    return
  }

  const built = buildUpdatePayload()
  if (!built) {
    appStore.showError(t('admin.accounts.bulkEdit.noFieldsSelected'))
    return
  }

  const canContinue = await preCheckMixedChannelRisk(built)
  if (!canContinue) return

  await submitBulkUpdate(built)
}

const submitBulkUpdate = async (baseUpdates: Record<string, unknown>) => {
  // 无论是预检查确认还是 409 兜底确认，只要 mixedChannelConfirmed 为 true 就带上 flag
  const updates = mixedChannelConfirmed.value
    ? { ...baseUpdates, confirm_mixed_channel_risk: true }
    : baseUpdates

  submitting.value = true

  try {
    const res = targetMode.value === 'filtered' && props.target?.filters
      ? await adminAPI.accounts.bulkUpdate({
        filters: props.target.filters,
        ...updates
      })
      : await adminAPI.accounts.bulkUpdate(props.accountIds, updates)
    const success = res.success || 0
    const failed = res.failed || 0
    const inherited = res.long_context_inherited_count || 0

    if (success > 0 && failed === 0) {
      if (inherited > 0) {
        appStore.showSuccess(t('admin.accounts.bulkEdit.successWithInherited', {
          count: success,
          inherited
        }))
      } else {
        appStore.showSuccess(t('admin.accounts.bulkEdit.success', { count: success }))
      }
    } else if (success > 0) {
      const key = inherited > 0
        ? 'admin.accounts.bulkEdit.partialSuccessWithInherited'
        : 'admin.accounts.bulkEdit.partialSuccess'
      appStore.showError(t(key, { success, failed, inherited }))
    } else {
      appStore.showError(t('admin.accounts.bulkEdit.failed'))
    }

    if (success > 0) {
      pendingUpdatesForConfirm.value = null
      emit('updated')
      handleClose()
    }
  } catch (error: any) {
    // 兜底：多平台混合场景下，预检查跳过，由后端 409 触发确认框
    if (error.status === 409 && error.error === 'mixed_channel_warning') {
      pendingUpdatesForConfirm.value = baseUpdates
      mixedChannelWarningMessage.value = error.message
      showMixedChannelWarning.value = true
    } else if (error.reason === 'UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT') {
      appStore.showError(t('admin.accounts.bulkEdit.rateSyncConflict', {
        count: error.metadata?.count ?? 1
      }))
    } else if (error.reason === 'OPENAI_LONG_CONTEXT_PARENT_REQUIRED') {
      appStore.showError(t('admin.accounts.bulkEdit.longContextParentRequired'))
    } else {
      appStore.showError(error.message || t('admin.accounts.bulkEdit.failed'))
      console.error('Error bulk updating accounts:', error)
    }
  } finally {
    submitting.value = false
  }
}

/** Serial pull-and-overwrite for the checked accounts; filtered targets must be selected explicitly. */
const runSerialModelSync = async () => {
  if (targetMode.value !== 'selected' || props.accountIds.length === 0) {
    appStore.showInfo(t('admin.accounts.bulkEdit.autoSyncSelectOnly'))
    return
  }
  const result = await startSerialModelSync([...props.accountIds])
  if (result.failed === 0) {
    appStore.showSuccess(t('admin.accounts.bulkEdit.autoSyncSuccess', { count: result.succeeded }))
  } else if (result.succeeded === 0) {
    appStore.showError(t('admin.accounts.bulkEdit.autoSyncFailed', { count: result.failed }))
  } else {
    appStore.showError(t('admin.accounts.bulkEdit.autoSyncPartial', { success: result.succeeded, failed: result.failed }))
  }
  if (result.succeeded > 0) emit('updated')
}
const handleMixedChannelConfirm = async () => {
  showMixedChannelWarning.value = false
  mixedChannelConfirmed.value = true
  if (pendingUpdatesForConfirm.value) {
    await submitBulkUpdate(pendingUpdatesForConfirm.value)
  }
}

const handleMixedChannelCancel = () => {
  showMixedChannelWarning.value = false
  pendingUpdatesForConfirm.value = null
}

// Reset form when modal closes
watch(
  () => props.show,
  (newShow) => {
    if (!newShow) {
      // Reset all enable flags
      enableBaseUrl.value = false
      enableModelRestriction.value = false
      enableCustomErrorCodes.value = false
      enableInterceptWarmup.value = false
      enableHeaderOverride.value = false
      enableProxy.value = false
      enableConcurrency.value = false
      enableLoadFactor.value = false
      enablePriority.value = false
      enableRateMultiplier.value = false
      enableStatus.value = false
      enableGroups.value = false
      enableOpenAIPassthrough.value = false
      enableOpenAIFlattenNamespaces.value = false
      enableOpenAILongContextBilling.value = false
      enableOpenAIIgnoreDefaultServiceTierDowngrade.value = false
      enableOpenAIImageSizeTiers.value = false
      enableOpenAIEndpointCapabilities.value = false
      enableOpenAIResponsesMode.value = false
      enableOpenAIWSMode.value = false
      enableOpenAIAPIKeyWSMode.value = false
      enableUpstreamBillingAutoProbe.value = false
      enableUpstreamBillingProbeIntervals.value = false
      bulkProbeIntervalInput.value = ''
      bulkProbeBalanceIntervalInput.value = ''
      enableUpstreamRateGuard.value = false
      upstreamRateGuardEnabled.value = false
      upstreamRateGuardMode.value = 'selling_price'
      upstreamRateGuardMaxRate.value = null
      upstreamRateGuardAutoResume.value = true
      enableCodexCLIOnly.value = false
      enableCodexCLIOnlyAppServer.value = false
      enableCodexRequestCompression.value = false
      enableCodexFingerprintMode.value = false
      codexFingerprintMode.value = 'off'
      enableOpenAICompactMode.value = false
      enableOpenAICompactModelMapping.value = false
      enableRpmLimit.value = false
      enableModelAutoSync.value = false
      modelAutoSyncEnabled.value = true
      modelAutoSyncInterval.value = 'default'
      modelAutoSyncCustomIntervalInput.value = ''
      resetSerialModelSync()
      void hydrateBulkGlobalAutoSyncSettings()

      // Reset all values
      baseUrl.value = ''
      openaiPassthroughEnabled.value = false
      openaiFlattenNamespacesEnabled.value = false
      openAILongContextBillingEnabled.value = false
      openAIIgnoreDefaultServiceTierDowngradeEnabled.value = false
      openAIImageSizeTiers.value = [...OPENAI_IMAGE_SIZE_TIERS]
      openAIEndpointCapabilities.value = ['chat_completions', 'embeddings']
      openAIResponsesMode.value = 'auto'
      modelRestrictionMode.value = 'whitelist'
      allowedModels.value = []
      modelMappings.value = []
      selectedErrorCodes.value = []
      customErrorCodeInput.value = null
      interceptWarmupRequests.value = false
      headerOverrideEnabled.value = false
      headerOverrideRows.value = []
      proxyId.value = null
      concurrency.value = 1
      loadFactor.value = null
      priority.value = 1
      rateMultiplier.value = 1
      status.value = 'active'
      groupIds.value = []
      openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
      openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
      upstreamBillingAutoProbeMode.value = 'enabled'
      codexCLIOnlyEnabled.value = false
      codexCLIOnlyAppServerEnabled.value = false
      codexRequestCompressionEnabled.value = false
      openAICompactMode.value = 'auto'
      openAICompactModelMappings.value = []
      rpmLimitEnabled.value = false
      bulkBaseRpm.value = null
      bulkRpmStrategy.value = 'tiered'
      bulkRpmStickyBuffer.value = null
      userMsgQueueMode.value = null

      // Reset mixed channel warning state
      showMixedChannelWarning.value = false
      mixedChannelWarningMessage.value = ''
      pendingUpdatesForConfirm.value = null
      mixedChannelConfirmed.value = false
    }
  }
)
</script>

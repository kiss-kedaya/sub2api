<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.editAccount')"
    width="wide"
    @close="handleClose"
  >
    <form
      v-if="account && !loading"
      id="edit-account-form"
      ref="editFormRef"
      @submit.prevent="handleSubmit"
      @invalid.capture="onEditInvalid"
      class="space-y-6"
    >
      <!-- Section nav: jump between the parts of the form instead of one long scroll -->
      <UTabs
        v-if="!editShowsAll"
        :model-value="editSection"
        :items="editSectionItems"
        :content="false"
        variant="link"
        size="sm"
        class="sticky -top-4 z-20 -mx-4 -mt-4 border-b border-default/60 bg-default px-4 pt-3 sm:-top-6 sm:-mx-6 sm:-mt-6 sm:px-6 sm:pt-4"
        data-testid="edit-section-nav"
        @update:model-value="onEditSectionSelect"
      />

      <div v-show="showEditSection('basic')" data-edit-section="basic" class="space-y-6">
        <UFormField :label="t('common.name')">
          <UInput v-model="form.name" type="text" required data-tour="edit-account-form-name" class="w-full" />
        </UFormField>

        <HintFormField :label="t('admin.accounts.notes')" :hint="t('admin.accounts.notesHint')">
          <UTextarea
            :rows="3"
            v-model="form.notes"
            :placeholder="t('admin.accounts.notesPlaceholder')"
            class="w-full"
          ></UTextarea>
        </HintFormField>

        <div class="pt-2">
          <UFormField :label="t('common.status')">
            <Select v-model="form.status" :options="statusOptions" />
          </UFormField>
  
          <!-- Mixed Scheduling (only for antigravity accounts, read-only in edit mode) -->
          <div v-if="account?.platform === 'antigravity' && formCaps.allowMixedScheduling" class="flex items-center gap-2">
            <UCheckbox v-model="mixedScheduling" disabled :label="t('admin.accounts.mixedScheduling')" />
            <div class="group relative">
              <span
                class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-accented text-xs text-muted hover:bg-elevated"
              >
                ?
              </span>
              <!-- Tooltip（向下显示避免被弹窗裁剪） -->
              <div
                class="pointer-events-none absolute left-0 top-full z-50 mt-1.5 w-72 rounded-sm bg-inverted px-3 py-2 text-xs text-inverted opacity-0 transition-opacity group-hover:opacity-100"
              >
                {{ t('admin.accounts.mixedSchedulingTooltip') }}
                <div
                  class="absolute bottom-full left-3 border-4 border-transparent border-b-(--ui-bg-inverted)"
                ></div>
              </div>
            </div>
          </div>
          <div v-if="account?.platform === 'antigravity'" class="mt-3 flex items-center gap-2">
            <UCheckbox v-model="allowOverages" :label="t('admin.accounts.allowOverages')" />
            <div class="group relative">
              <span
                class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-accented text-xs text-muted hover:bg-elevated"
              >
                ?
              </span>
              <div
                class="pointer-events-none absolute left-0 top-full z-50 mt-1.5 w-72 rounded-sm bg-inverted px-3 py-2 text-xs text-inverted opacity-0 transition-opacity group-hover:opacity-100"
              >
                {{ t('admin.accounts.allowOveragesTooltip') }}
                <div
                  class="absolute bottom-full left-3 border-4 border-transparent border-b-(--ui-bg-inverted)"
                ></div>
              </div>
            </div>
          </div>
        </div>

        <!-- Group Selection - 仅标准模式显示 -->
        <GroupSelector
          v-model="form.group_ids"
          :groups="selectableGroups"
          :platform="account?.platform"
          :mixed-scheduling="formCaps.allowMixedScheduling && mixedScheduling"
          :strict-platform-match="formCaps.strictGroupPlatformMatch"
          data-tour="account-form-groups"
        />
      </div>
      <div v-show="showEditSection('credentials')" data-edit-section="credentials" class="space-y-6">
        <!-- API Key fields (only for apikey type) -->
        <div v-if="account.type === 'apikey' || account.type === 'cloudflare'" class="space-y-4">
          <CopilotSDKFields v-if="account.platform === 'openai' && account.type === 'apikey'" v-model="copilotSDKEnabled" />
  
          <GeminiCacheAccountFields
            v-if="account.platform === 'gemini' && account.type === 'apikey' && !geminiUseCustomProtocol"
            v-model="geminiCacheSettings"
          />
  
          <div v-if="account.platform === 'gemini'">
            <UCheckbox v-model="geminiUseCustomProtocol" data-testid="gemini-custom-protocol" :label="t('admin.accounts.gemini.accountType.customProtocolTitle')" :description="t('admin.accounts.gemini.accountType.customProtocolDesc')" />
          </div>
  
          <HintFormField v-if="account.type === 'cloudflare'" :label="t('admin.accounts.openai.cloudflareAccountId')" :hint="t('admin.accounts.openai.cloudflareAccountIdHint')">
            <UInput
              v-model="editCloudflareAccountID"
              type="text"
              required
              :placeholder="t('admin.accounts.openai.cloudflareAccountIdPlaceholder')"
              class="w-full font-mono"
            />
          </HintFormField>
          <div v-else-if="!isAdaptiveProtocolAccount || editApiProtocol !== 'adaptive'">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.baseUrl') }}</label>
            <UInput
              v-model="editBaseUrl"
              type="text"
              :placeholder="
                account.platform === 'openai'
                  ? 'https://api.openai.com'
                  : account.platform === 'gemini'
                    ? 'https://generativelanguage.googleapis.com'
                    : account.platform === 'antigravity'
                      ? 'https://cloudcode-pa.googleapis.com'
                      : account.platform === 'grok'
                        ? 'https://api.x.ai/v1'
                        : 'https://api.anthropic.com'
              "
              class="w-full"
            />
            <p v-if="baseUrlHint" class="mt-1.5 text-xs text-muted">{{ baseUrlHint }}</p>
            <GrokBaseUrlPresets
              v-if="account.platform === 'grok'"
              class="mt-2"
              @select="editBaseUrl = $event"
            />
            <CnBaseUrlPresets
              v-if="isCNApiKeyAccount"
              class="mt-2"
              :platform="cnPresetPlatform"
              :mode="editAccountMode"
              :protocol="editApiProtocol"
              :current-url="editBaseUrl"
              @select="onCnPresetSelect"
            />
          </div>
          <div v-else>
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.apiProtocol.endpoints') }}</label>
            <div class="mt-2 space-y-3">
              <div v-for="item in editAdaptiveProtocolOptions" :key="item.value">
                <label class="mb-1 block text-xs font-medium text-toned">
                  {{ t(`admin.accounts.cnProviders.apiProtocol.${item.labelKey}`) }}
                <HelpTooltip trigger="auto" :aria-label="t(`admin.accounts.cnProviders.apiProtocol.${item.labelKey}`)"><span class="block">{{ t('admin.accounts.cnProviders.apiProtocol.responsesFallbackDesc') }}</span></HelpTooltip></label>
                <UInput v-model="editAdaptiveBaseUrls[item.value]" type="text" class="w-full" />
              </div>
            </div>
            
          </div>
  
          <!-- Account Mode Selection (CN providers) -->
          <div v-if="isCNApiKeyAccount">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.accountMode.title') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.cnProviders.accountMode.title')"><span class="block">{{ t(`admin.accounts.cnProviders.accountMode.${editAccountMode}Desc`) }}</span></HelpTooltip></label>
            <div class="mt-2 flex flex-wrap gap-2">
              <UButton
                :color="editAccountMode === opt.value ? 'primary' : 'neutral'"
                :variant="editAccountMode === opt.value ? 'solid' : 'outline'"
                size="sm"
                v-for="opt in cnAccountModeOptions"
                :key="opt.value"
                type="button"
                @click="editAccountMode = opt.value"
              >{{ t(`admin.accounts.cnProviders.accountMode.${opt.labelKey}`) }}</UButton>
            </div>
            
          </div>
  
          <!-- API Protocol Selection (CN providers) -->
          <div v-if="isAdaptiveProtocolAccount">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.apiProtocol.title') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.cnProviders.apiProtocol.title')"><span class="block">{{ t(`admin.accounts.cnProviders.apiProtocol.${cnProtocolDescKey}Desc`) }}</span></HelpTooltip></label>
            <div class="mt-2 flex flex-wrap gap-2">
              <UButton
                :color="editApiProtocol === opt.value ? 'primary' : 'neutral'"
                :variant="editApiProtocol === opt.value ? 'solid' : 'outline'"
                size="sm"
                v-for="opt in cnProtocolOptions"
                :key="opt.value"
                type="button"
                @click="editApiProtocol = opt.value"
              >{{ t(`admin.accounts.cnProviders.apiProtocol.${opt.labelKey}`) }}</UButton>
            </div>
            
          </div>
  
          <!-- Zhipu 团队版 Coding Plan：组织/项目 ID（可选，填写后用量查询走团队版端点） -->
          <div v-if="account.platform === 'zhipu' && editAccountMode === 'coding'">
            <div class="flex items-center">
              <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.zhipuTeam.title') }}</label>
              <HelpTooltip trigger="click" width-class="w-80">
                <p class="mb-1 font-medium">{{ t('admin.accounts.cnProviders.zhipuTeam.help.title') }}</p>
                <ol class="list-decimal space-y-1 pl-4">
                  <li>{{ t('admin.accounts.cnProviders.zhipuTeam.help.step1') }}</li>
                  <li>{{ t('admin.accounts.cnProviders.zhipuTeam.help.step2') }}</li>
                  <li>{{ t('admin.accounts.cnProviders.zhipuTeam.help.step3') }}</li>
                  <li>{{ t('admin.accounts.cnProviders.zhipuTeam.help.step4') }}</li>
                </ol>
                <p class="mt-2 wrap-anywhere rounded-sm bg-inverted p-1.5 font-mono text-[11px] leading-relaxed">
                  {{ t('admin.accounts.cnProviders.zhipuTeam.help.example') }}
                </p>
              </HelpTooltip>
            </div>
            <div class="mt-2 grid gap-4 sm:grid-cols-2">
              <UFormField :label="t('admin.accounts.cnProviders.zhipuTeam.organization')">
                <UInput v-model="editZhipuOrganization" type="text" :placeholder="t('admin.accounts.cnProviders.zhipuTeam.organizationPlaceholder')" class="w-full" />
              </UFormField>
              <UFormField :label="t('admin.accounts.cnProviders.zhipuTeam.project')">
                <UInput v-model="editZhipuProject" type="text" :placeholder="t('admin.accounts.cnProviders.zhipuTeam.projectPlaceholder')" class="w-full" />
              </UFormField>
            </div>
            <p class="mt-1.5 text-xs text-muted mt-2">{{ t('admin.accounts.cnProviders.zhipuTeam.hint') }}</p>
          </div>
  
          <UFormField :label="t('admin.accounts.apiKey')">
            <UInput
              v-model="editApiKey"
              :type="apiKeyVisible ? 'text' : 'password'"
              autocomplete="new-password"
              data-1p-ignore
              data-lpignore="true"
              data-bwignore="true"
              :placeholder="
                account.type === 'cloudflare'
                  ? 'API Token'
                  : account.platform === 'openai'
                  ? 'sk-proj-...'
                  : account.platform === 'gemini'
                    ? 'AIza...'
                    : account.platform === 'antigravity'
                      ? 'sk-...'
                      : account.platform === 'grok'
                        ? 'xai-...'
                        : 'sk-ant-...'
              "
              class="w-full font-mono"
            >
              <template v-if="formCaps.allowRevealApiKey" #trailing>
                <ApiKeyFieldActions
                  :visible="apiKeyVisible"
                  :revealing="revealingApiKey"
                  :copying="copyingApiKey"
                  :disabled="!canRevealApiKey"
                  @toggle="toggleApiKeyVisibility"
                  @copy="copyApiKey"
                />
              </template>
            </UInput>
            <UAlert
              v-if="formCaps.showOriginChangeSecretWarning && editSyncBlockedReason"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              data-testid="edit-account-origin-change-warning"
              :description="t('admin.accounts.originChangeSecretWarning')"
              class="mt-2"
            />
            <template #help><span class="block">{{ t('admin.accounts.leaveEmptyToKeep') }}</span><span v-if="formCaps.showOriginChangeSecretWarning" class="block text-warning">{{ t('admin.accounts.originChangeSecretWarning') }}</span><span v-if="account.type === 'cloudflare'" class="block">{{ t('admin.accounts.openai.cloudflareApiTokenHint') }}</span></template>
          </UFormField>
        </div>

        <!-- Upstream fields (only for upstream type) -->
        <div v-if="account.type === 'upstream'" class="space-y-4">
          <HintFormField :label="t('admin.accounts.upstream.baseUrl')" :hint="t('admin.accounts.upstream.baseUrlHint')">
            <UInput
              v-model="editBaseUrl"
              type="text"
              placeholder="https://cloudcode-pa.googleapis.com"
              class="w-full"
            />
          </HintFormField>
          <UFormField :label="t('admin.accounts.upstream.apiKey')" :help="t('admin.accounts.leaveEmptyToKeep')">
            <UInput
              v-model="editApiKey"
              :type="apiKeyVisible ? 'text' : 'password'"
              placeholder="sk-..."
              class="w-full font-mono"
            >
              <template v-if="formCaps.allowRevealApiKey" #trailing>
                <ApiKeyFieldActions
                  :visible="apiKeyVisible"
                  :revealing="revealingApiKey"
                  :copying="copyingApiKey"
                  :disabled="!canRevealApiKey"
                  @toggle="toggleApiKeyVisibility"
                  @copy="copyApiKey"
                />
              </template>
            </UInput>
            <UAlert
              v-if="formCaps.showOriginChangeSecretWarning && editSyncBlockedReason"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              data-testid="edit-account-origin-change-warning"
              :description="t('admin.accounts.originChangeSecretWarning')"
              class="mt-2"
            />
          </UFormField>
        </div>

        <!-- Vertex Service Account -->
        <div v-if="(account.platform === 'gemini' || account.platform === 'anthropic') && account.type === 'service_account'" class="space-y-4">
          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <HintFormField :label="'Project ID'" :hint="t('admin.accounts.vertexSaJsonEditHint')">
              <UInput
                v-model="editVertexProjectId"
                type="text"
                readonly
                :placeholder="t('admin.accounts.vertexProjectIdPlaceholder')"
                class="w-full font-mono"
              />
            </HintFormField>
            <HintFormField :label="'Location'" :hint="t('admin.accounts.vertexLocationHint')">
              <Select
                v-model="editVertexLocation"
                required
                :options="[
                  ...VERTEX_LOCATION_OPTIONS.flatMap((group) => [{ value: `__group:${group.label}`, label: group.label, kind: 'group', disabled: true }, ...group.options.map((option) => ({ value: option.value, label: option.label }))])
                ]"
              />
            </HintFormField>
          </div>
  
          <!-- Model Restriction Section for Service Account -->
          <div class="pt-2">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.modelRestriction') }}</label>
  
            <!-- Mode Toggle -->
            <div class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
              <UButton
                :color="modelRestrictionMode === 'whitelist' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'whitelist' ? 'solid' : 'ghost'"
                size="sm"
                icon="i-lucide-circle-check"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'whitelist'"
              >{{ t('admin.accounts.modelWhitelist') }}</UButton>
              <UButton
                :color="modelRestrictionMode === 'mapping' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'mapping' ? 'solid' : 'ghost'"
                size="sm"
                icon="i-lucide-arrow-left-right"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'mapping'"
              >{{ t('admin.accounts.modelMapping') }}</UButton>
            </div>
  
            <!-- Whitelist Mode -->
            <div v-if="modelRestrictionMode === 'whitelist'">
              <ModelWhitelistSelector v-model="allowedModels" :platform="account?.platform || 'anthropic'" :account-id="account?.id" :sync-credentials="editSyncCredentials" :sync-blocked-reason="editSyncBlockedReason" :sync-upstream-models-fn="activeAdapter.syncUpstreamModels" :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview" @upstream-models="importUpstreamModelsToMapping" />
              <p class="text-xs text-muted">
                {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                <span v-if="allowedModels.length === 0 && modelMappings.length === 0">{{
                  t('admin.accounts.supportsAllModels')
                }}</span>
              </p>
              <p v-if="modelMappings.length > 0" class="text-xs text-warning">
                {{ t('admin.accounts.hiddenMappingsHint', { count: modelMappings.length }) }}
              </p>
            </div>
  
            <!-- Mapping Mode -->
            <div v-else>
              <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.mapRequestModels')" class="mb-3" />
              <ModelWhitelistSelector
                sync-only
                :model-value="modelMappingFromKeys"
                :platform="account?.platform || 'anthropic'"
                :account-id="account?.id"
                :sync-credentials="editSyncCredentials"
                :sync-blocked-reason="editSyncBlockedReason"
                :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
                :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
                @upstream-models="importUpstreamModelsToMapping"
              />
  
              <!-- Model Mapping List -->
              <div v-if="modelMappings.length > 0" class="mb-3 space-y-2">
                <div
                  v-for="(mapping, index) in modelMappings"
                  :key="getModelMappingKey(mapping)"
                  class="flex items-center gap-2"
                >
                  <UInput
                    v-model="mapping.from"
                    type="text"
                    :placeholder="t('admin.accounts.requestModel')"
                    class="flex-1"
                  />
                  <UIcon name="i-lucide-arrow-right" class="size-4 flex-shrink-0 text-muted" />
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
                    icon="i-lucide-trash-2"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="removeModelMapping(index)"
                  />
                </div>
              </div>
  
              <UButton color="neutral" variant="soft" block icon="i-lucide-plus" class="mb-3" type="button" @click="addModelMapping">{{ t('admin.accounts.addMapping') }}</UButton>
  
              <!-- Quick Add Buttons -->
              <div class="flex flex-wrap gap-2">
                <UButton
                  color="neutral"
                  variant="soft"
                  size="xs"
                  v-for="preset in presetMappings"
                  :key="preset.label"
                  type="button"
                  @click="addPresetMapping(preset.from, preset.to)"
                >
                  + {{ preset.label }}
                </UButton>
              </div>
            </div>
          </div>
        </div>

        <!-- Bedrock fields (for bedrock type, both SigV4 and API Key modes) -->
        <div v-if="account.type === 'bedrock'" class="space-y-4">
          <!-- SigV4 fields -->
          <template v-if="!isBedrockAPIKeyMode">
            <UFormField :label="t('admin.accounts.bedrockAccessKeyId')">
              <UInput
                v-model="editBedrockAccessKeyId"
                type="text"
                placeholder="AKIA..."
                class="w-full font-mono"
              />
            </UFormField>
            <HintFormField :label="t('admin.accounts.bedrockSecretAccessKey')" :hint="t('admin.accounts.bedrockSecretKeyLeaveEmpty')">
              <UInput
                v-model="editBedrockSecretAccessKey"
                type="password"
                :placeholder="t('admin.accounts.bedrockSecretKeyLeaveEmpty')"
                class="w-full font-mono"
              />
            </HintFormField>
            <HintFormField :label="t('admin.accounts.bedrockSessionToken')" :hint="t('admin.accounts.bedrockSessionTokenHint')">
              <UInput
                v-model="editBedrockSessionToken"
                type="password"
                :placeholder="t('admin.accounts.bedrockSecretKeyLeaveEmpty')"
                class="w-full font-mono"
              />
            </HintFormField>
          </template>
  
          <!-- API Key field -->
          <HintFormField v-if="isBedrockAPIKeyMode" :label="t('admin.accounts.bedrockApiKeyInput')" :hint="t('admin.accounts.bedrockApiKeyLeaveEmpty')">
            <UInput
              v-model="editBedrockApiKeyValue"
              type="password"
              :placeholder="t('admin.accounts.bedrockApiKeyLeaveEmpty')"
              class="w-full font-mono"
            />
          </HintFormField>
  
          <!-- Shared: Region -->
          <HintFormField :label="t('admin.accounts.bedrockRegion')" :hint="t('admin.accounts.bedrockRegionHint')">
            <UInput
              v-model="editBedrockRegion"
              type="text"
              placeholder="us-east-1"
              class="w-full"
            />
          </HintFormField>
  
          <!-- Shared: Force Global -->
          <div>
            <UCheckbox v-model="editBedrockForceGlobal" :label="t('admin.accounts.bedrockForceGlobal')" />
            <p class="mt-1.5 text-xs text-muted mt-1">{{ t('admin.accounts.bedrockForceGlobalHint') }}</p>
          </div>
        </div>

        <HintFormField v-if="account.platform === 'antigravity' && account.type === 'oauth'" class="pt-2" :label="t('admin.accounts.antigravityProjectIdLabel')" :hint="t('admin.accounts.antigravityProjectIdHint')">
          <UInput
            v-model="antigravityProjectId"
            data-testid="antigravity-project-id-input"
            type="text"
            :placeholder="t('admin.accounts.antigravityProjectIdPlaceholder')"
            class="w-full font-mono"
          />
        </HintFormField>

        <!-- Grok OAuth Custom Upstream URL (仅改写转发端点，OAuth 授权/刷新不受影响) -->
        <div
          v-if="account.platform === 'grok' && account.type === 'oauth'"
          class="pt-2"
        >
          <HintFormField :label="t('admin.accounts.grokCustomBaseUrl.title')" :hint="t('admin.accounts.grokCustomBaseUrl.hint')" class="flex items-center justify-between gap-4 mb-3">
            <Toggle v-model="grokOAuthCustomBaseUrlEnabled" data-testid="grok-custom-base-url-toggle" />
          </HintFormField>
          <div v-if="grokOAuthCustomBaseUrlEnabled" class="space-y-2">
            <UInput
              v-model="grokOAuthBaseUrl"
              type="text"
              data-testid="grok-custom-base-url-input"
              :placeholder="t('admin.accounts.grokCustomBaseUrl.placeholder')"
              class="w-full"
            />
            <GrokBaseUrlPresets @select="grokOAuthBaseUrl = $event" />
          </div>
        </div>
      </div>
      <div v-show="showEditSection('models')" data-edit-section="models" class="space-y-6">
        <div v-if="account.type === 'apikey' || account.type === 'cloudflare'" class="space-y-4">
          <div v-if="account.platform !== 'antigravity'" class="pt-2">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.modelRestriction') }}</label>
  
            <UAlert v-if="isOpenAIModelRestrictionDisabled" color="warning" variant="subtle" icon="i-lucide-triangle-alert" :description="t('admin.accounts.openai.modelRestrictionDisabledByPassthrough')" class="mb-3" />
  
            <template v-else>
              <!-- Mode Toggle -->
              <div class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
                <UButton
                  :color="modelRestrictionMode === 'whitelist' ? 'primary' : 'neutral'"
                  :variant="modelRestrictionMode === 'whitelist' ? 'solid' : 'ghost'"
                  size="sm"
                  icon="i-lucide-circle-check"
                  block
                  class="flex-1"
                  type="button"
                  @click="modelRestrictionMode = 'whitelist'"
                >{{ t('admin.accounts.modelWhitelist') }}</UButton>
                <UButton
                  :color="modelRestrictionMode === 'mapping' ? 'primary' : 'neutral'"
                  :variant="modelRestrictionMode === 'mapping' ? 'solid' : 'ghost'"
                  size="sm"
                  icon="i-lucide-arrow-left-right"
                  block
                  class="flex-1"
                  type="button"
                  @click="modelRestrictionMode = 'mapping'"
                >{{ t('admin.accounts.modelMapping') }}</UButton>
              </div>
  
              <!-- Whitelist Mode -->
              <div v-if="modelRestrictionMode === 'whitelist'">
                <ModelWhitelistSelector v-model="allowedModels" :platform="account?.platform || 'anthropic'" :account-id="account?.id" :sync-credentials="editSyncCredentials" :sync-blocked-reason="editSyncBlockedReason" :sync-upstream-models-fn="activeAdapter.syncUpstreamModels" :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview" @upstream-models="importUpstreamModelsToMapping" />
              <ModelWhitelistAutoSyncPanel
                v-if="account?.type === 'apikey' && formCaps.allowModelWhitelistAutoSync"
                v-model:enabled="modelAutoSyncEnabled"
                v-model:interval-hours="modelAutoSyncIntervalHours"
                :account-id="account?.id"
                :account-type="account?.type"
                :state="modelAutoSyncState"
                :has-custom-mapping="modelMappings.length > 0"
                :persisted-enabled="persistedModelAutoSyncEnabled"
                @synced="handleModelAutoSyncCompleted"
              />
                <p class="text-xs text-muted">
                  {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                  <span v-if="allowedModels.length === 0 && modelMappings.length === 0">{{
                    t('admin.accounts.supportsAllModels')
                  }}</span>
                </p>
                <p v-if="modelMappings.length > 0" class="text-xs text-warning">
                  {{ t('admin.accounts.hiddenMappingsHint', { count: modelMappings.length }) }}
                </p>
              </div>
  
              <!-- Mapping Mode -->
              <div v-else>
                <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.mapRequestModels')" class="mb-3" />
                <ModelWhitelistSelector
                  sync-only
                  :model-value="modelMappingFromKeys"
                  :platform="account?.platform || 'anthropic'"
                  :account-id="account?.id"
                  :sync-credentials="editSyncCredentials"
                  :sync-blocked-reason="editSyncBlockedReason"
                  :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
                  :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
                  @upstream-models="importUpstreamModelsToMapping"
                />
  
              <!-- Model Mapping List -->
              <div v-if="modelMappings.length > 0" class="mb-3 space-y-2">
                <div
                  v-for="(mapping, index) in modelMappings"
                  :key="getModelMappingKey(mapping)"
                  class="flex items-center gap-2"
                >
                  <UInput
                    v-model="mapping.from"
                    type="text"
                    :placeholder="t('admin.accounts.requestModel')"
                    class="flex-1"
                  />
                  <UIcon name="i-lucide-arrow-right" class="size-4 flex-shrink-0 text-muted" />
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
                    icon="i-lucide-trash-2"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="removeModelMapping(index)"
                  />
                </div>
              </div>
  
              <UButton color="neutral" variant="soft" block icon="i-lucide-plus" class="mb-3" type="button" @click="addModelMapping">{{ t('admin.accounts.addMapping') }}</UButton>
  
                <!-- Quick Add Buttons -->
                <div class="flex flex-wrap gap-2">
                  <UButton
                    color="neutral"
                    variant="soft"
                    size="xs"
                    v-for="preset in presetMappings"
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
        </div>

        <div v-if="account.type === 'bedrock'" class="space-y-4">
          <div class="pt-2">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.modelRestriction') }}</label>
  
            <!-- Mode Toggle -->
            <div class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
              <UButton
                :color="modelRestrictionMode === 'whitelist' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'whitelist' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'whitelist'"
              >{{ t('admin.accounts.modelWhitelist') }}</UButton>
              <UButton
                :color="modelRestrictionMode === 'mapping' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'mapping' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'mapping'"
              >{{ t('admin.accounts.modelMapping') }}</UButton>
            </div>
  
            <!-- Whitelist Mode -->
            <div v-if="modelRestrictionMode === 'whitelist'">
              <ModelWhitelistSelector v-model="allowedModels" platform="anthropic" :account-id="account?.id" :sync-upstream-models-fn="activeAdapter.syncUpstreamModels" :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview" @upstream-models="importUpstreamModelsToMapping" />
              <p class="text-xs text-muted">
                {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                <span v-if="allowedModels.length === 0 && modelMappings.length === 0">{{ t('admin.accounts.supportsAllModels') }}</span>
              </p>
              <p v-if="modelMappings.length > 0" class="text-xs text-warning">
                {{ t('admin.accounts.hiddenMappingsHint', { count: modelMappings.length }) }}
              </p>
            </div>
  
            <!-- Mapping Mode -->
            <div v-else class="space-y-3">
              <ModelWhitelistSelector
                sync-only
                :model-value="modelMappingFromKeys"
                platform="anthropic"
                :account-id="account?.id"
                :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
                :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
                @upstream-models="importUpstreamModelsToMapping"
              />
              <div v-for="(mapping, index) in modelMappings" :key="getModelMappingKey(mapping)" class="flex items-center gap-2">
                <UInput v-model="mapping.from" type="text" :placeholder="t('admin.accounts.fromModel')" class="flex-1" />
                <span class="text-muted">→</span>
                <UInput v-model="mapping.to" type="text" :placeholder="t('admin.accounts.toModel')" class="flex-1" />
                <UButton
                  color="error"
                  variant="ghost"
                  square
                  size="sm"
                  icon="i-lucide-trash-2"
                  :aria-label="t('admin.accounts.formActions.remove')"
                  type="button"
                  @click="modelMappings.splice(index, 1)"
                />
              </div>
              <UButton color="neutral" variant="outline" type="button" @click="modelMappings.push({ from: '', to: '' })" class="text-sm">
                + {{ t('admin.accounts.addMapping') }}
              </UButton>
              <!-- Bedrock Preset Mappings -->
              <div class="flex flex-wrap gap-2">
                <UButton
                  color="neutral"
                  variant="soft"
                  size="xs"
                  v-for="preset in bedrockPresets"
                  :key="preset.from"
                  type="button"
                  @click="modelMappings.push({ from: preset.from, to: preset.to })"
                >
                  + {{ preset.label }}
                </UButton>
              </div>
            </div>
          </div>
        </div>

        <!-- OpenAI/Grok OAuth Model Mapping (OAuth 类型没有 apikey 容器，需要独立的模型映射区域) -->
        <div
          v-if="(account.platform === 'openai' || account.platform === 'grok') && account.type === 'oauth'"
          class="pt-2"
        >
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.modelRestriction') }}</label>
  
          <UAlert v-if="isOpenAIModelRestrictionDisabled" color="warning" variant="subtle" icon="i-lucide-triangle-alert" :description="t('admin.accounts.openai.modelRestrictionDisabledByPassthrough')" class="mb-3" />
  
          <template v-else>
            <!-- Mode Toggle -->
            <div class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
              <UButton
                :color="modelRestrictionMode === 'whitelist' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'whitelist' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'whitelist'"
              >{{ t('admin.accounts.modelWhitelist') }}</UButton>
              <UButton
                :color="modelRestrictionMode === 'mapping' ? 'primary' : 'neutral'"
                :variant="modelRestrictionMode === 'mapping' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="modelRestrictionMode = 'mapping'"
              >{{ t('admin.accounts.modelMapping') }}</UButton>
            </div>
  
            <!-- Whitelist Mode -->
            <div v-if="modelRestrictionMode === 'whitelist'">
              <ModelWhitelistSelector v-model="allowedModels" :platform="account?.platform || 'anthropic'" :account-id="account?.id" :sync-credentials="editSyncCredentials" :sync-blocked-reason="editSyncBlockedReason" :sync-upstream-models-fn="activeAdapter.syncUpstreamModels" :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview" @upstream-models="importUpstreamModelsToMapping" />
              <p class="text-xs text-muted">
                {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                <span v-if="allowedModels.length === 0 && modelMappings.length === 0">{{
                  t('admin.accounts.supportsAllModels')
                }}</span>
              </p>
              <p v-if="modelMappings.length > 0" class="text-xs text-warning">
                {{ t('admin.accounts.hiddenMappingsHint', { count: modelMappings.length }) }}
              </p>
            </div>
  
            <!-- Mapping Mode -->
            <div v-else>
              <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.mapRequestModels')" class="mb-3" />
              <ModelWhitelistSelector
                sync-only
                :model-value="modelMappingFromKeys"
                :platform="account?.platform || 'anthropic'"
                :account-id="account?.id"
                :sync-credentials="editSyncCredentials"
                :sync-blocked-reason="editSyncBlockedReason"
                :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
                :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
                @upstream-models="importUpstreamModelsToMapping"
              />
  
              <div v-if="modelMappings.length > 0" class="mb-3 space-y-2">
                <div
                  v-for="(mapping, index) in modelMappings"
                  :key="'oauth-' + getModelMappingKey(mapping)"
                  class="flex items-center gap-2"
                >
                  <UInput
                    v-model="mapping.from"
                    type="text"
                    :placeholder="t('admin.accounts.requestModel')"
                    class="flex-1"
                  />
                  <UIcon name="i-lucide-arrow-right" class="size-4 flex-shrink-0 text-muted" />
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
                    icon="i-lucide-trash-2"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="removeModelMapping(index)"
                  />
                </div>
              </div>
  
              <UButton color="neutral" variant="soft" block icon="i-lucide-plus" class="mb-3" type="button" @click="addModelMapping">
                + {{ t('admin.accounts.addMapping') }}
              </UButton>
  
              <!-- Quick Add Buttons -->
              <div class="flex flex-wrap gap-2">
                <UButton
                  color="neutral"
                  variant="soft"
                  size="xs"
                  v-for="preset in presetMappings"
                  :key="'oauth-' + preset.label"
                  type="button"
                  @click="addPresetMapping(preset.from, preset.to)"
                >
                  + {{ preset.label }}
                </UButton>
              </div>
            </div>
          </template>
        </div>

        <!-- Antigravity model restriction (applies to all antigravity types) -->
        <!-- Antigravity 只支持模型映射模式，不支持白名单模式 -->
        <div v-if="account.platform === 'antigravity'" class="pt-2">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.modelRestriction') }}</label>
  
          <!-- Mapping Mode Only (no toggle for Antigravity) -->
          <div>
            <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.mapRequestModels')" class="mb-3" />
  
            <ModelWhitelistSelector
              sync-only
              :model-value="antigravityMappingFromKeys"
              platform="antigravity"
              :account-id="account?.id"
              :sync-credentials="editSyncCredentials"
              :sync-blocked-reason="editSyncBlockedReason"
              :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
              :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
              @upstream-models="importUpstreamModelsToAntigravityMapping"
            />
  
            <div v-if="antigravityModelMappings.length > 0" class="mb-3 space-y-2">
              <div
                v-for="(mapping, index) in antigravityModelMappings"
                :key="getAntigravityModelMappingKey(mapping)"
                class="space-y-1"
              >
                <div class="flex items-center gap-2">
                  <UInput v-model="mapping.from" type="text" :placeholder="t('admin.accounts.requestModel')" :color="!isValidWildcardPattern(mapping.from) ? 'error' : undefined" :highlight="!isValidWildcardPattern(mapping.from)" class="flex-1" />
                  <UIcon name="i-lucide-arrow-right" class="size-4 flex-shrink-0 text-muted" />
                  <UInput v-model="mapping.to" type="text" :placeholder="t('admin.accounts.actualModel')" :color="mapping.to.includes('*') ? 'error' : undefined" :highlight="mapping.to.includes('*')" class="flex-1" />
                  <UButton
                    color="error"
                    variant="ghost"
                    square
                    size="sm"
                    icon="i-lucide-trash-2"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="removeAntigravityModelMapping(index)"
                  />
                </div>
                <!-- 校验错误提示 -->
                <p v-if="!isValidWildcardPattern(mapping.from)" class="text-xs text-error">
                  {{ t('admin.accounts.wildcardOnlyAtEnd') }}
                </p>
                <p v-if="mapping.to.includes('*')" class="text-xs text-error">
                  {{ t('admin.accounts.targetNoWildcard') }}
                </p>
              </div>
            </div>
  
            <UButton
              color="neutral"
              variant="soft"
              block
              icon="i-lucide-plus"
              class="mb-3"
              type="button"
              @click="addAntigravityModelMapping"
            >{{ t('admin.accounts.addMapping') }}</UButton>
  
            <div class="flex flex-wrap gap-2">
              <UButton
                color="neutral"
                variant="soft"
                size="xs"
                v-for="preset in antigravityPresetMappings"
                :key="preset.label"
                type="button"
                @click="addAntigravityPresetMapping(preset.from, preset.to)"
              >
                + {{ preset.label }}
              </UButton>
            </div>
          </div>
        </div>
      </div>
      <div v-show="showEditSection('network')" data-edit-section="network" class="space-y-6">
        <h4 class="pt-2 text-sm font-semibold text-highlighted">{{ t('admin.accounts.formSections.network') }}</h4>

        <div v-if="!isSparkShadow && formCaps.allowProxy">
          <div class="mb-1 flex items-center gap-2">
            <label class="block text-sm font-medium text-default">{{ t('admin.accounts.proxy') }}</label>
          </div>
          <ProxySelector v-model="form.proxy_id" :proxies="proxies" />
        </div>

        <UpstreamRequestIdHeaderField
          v-model="upstreamRequestIdHeader"
          :platform="account.platform"
          :type="account.type"
          :account-id="account.id"
          :detect-credentials="editSyncCredentials"
          :detect-blocked-reason="editSyncBlockedReason"
          :detect-fn="activeAdapter.detectUpstreamRequestIdHeader"
          :detect-preview-fn="activeAdapter.detectUpstreamRequestIdHeaderPreview"
        />

        <ZeroOutputBillingPolicySection
          v-model:policy="zeroOutputClientCancelPolicy"
          v-model:keepalive-events="relayKeepaliveEvents"
          v-model:vendor-fingerprint="upstreamVendorFingerprint"
          :account-id="account.id"
          :load-profile-fn="activeAdapter.getZeroOutputProfile"
        />

        <h4 class="pt-2 text-sm font-semibold text-highlighted">{{ t('admin.accounts.formSections.scheduling') }}</h4>

        <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
          <UFormField :label="t('admin.accounts.concurrency')">
            <UInput
              ref="concurrencyInputEl"
              v-model.number="form.concurrency"
              data-testid="account-concurrency-input"
              type="number"
              min="1"
              required
              class="w-full"
            />
          </UFormField>
          <HintFormField :label="t('admin.accounts.loadFactor')" :hint="t('admin.accounts.loadFactorHint')">
            <UInput
              v-model.number="form.load_factor"
              type="number"
              min="1"
              :placeholder="String(form.concurrency || 1)"
              @input="form.load_factor = (form.load_factor &amp;&amp; form.load_factor >= 1) ? form.load_factor : null"
              class="w-full"
            />
          </HintFormField>
          <HintFormField :label="t('admin.accounts.priority')" :hint="t('admin.accounts.priorityHint')">
            <UInput
              v-model.number="form.priority"
              type="number"
              min="0"
              step="1"
              data-tour="account-form-priority"
              class="w-full"
            />
          </HintFormField>
          <div>
            <label class="mb-1.5 inline-flex items-center text-sm font-medium text-default">
              {{ t('admin.accounts.billingRateMultiplier') }}
              <HelpTooltip
                trigger="auto"
                :aria-label="t('admin.accounts.billingRateMultiplier')"
                width-class="w-72"
              >
                <span class="block">{{ upstreamBillingRateSyncEnabled ? t('admin.accounts.upstreamBilling.syncRateManagedHint') : t('admin.accounts.billingRateMultiplierHint') }}</span>
                <span v-if="account?.type === 'apikey'" class="mt-1.5 block">{{ t('admin.accounts.upstreamBilling.syncRateHint') }}</span>
              </HelpTooltip>
            </label>
            <UInput
              v-model="rateMultiplierInput"
              type="text"
              inputmode="decimal"
              data-testid="account-rate-multiplier"
              :disabled="upstreamBillingRateSyncEnabled"
              class="w-full disabled:cursor-not-allowed disabled:opacity-60"
            />
            <p v-if="accountRateMultiplierError" class="mt-1 text-xs text-error" data-testid="account-rate-multiplier-error">
              {{ accountRateMultiplierError }}
            </p>
            <div
              v-if="account?.type === 'apikey'"
              class="mt-3 flex items-center justify-between gap-3"
            >
              <div class="min-w-0">
                <p class="text-xs font-medium text-toned">
                  {{ t('admin.accounts.upstreamBilling.syncRate') }}
                </p>
              </div>
              <Toggle
                :model-value="upstreamBillingRateSyncEnabled"
                data-testid="upstream-billing-rate-sync"
                :aria-label="t('admin.accounts.upstreamBilling.syncRate')"
                @update:model-value="handleUpstreamBillingRateSyncChange"
              />
            </div>
          </div>
        </div>

        <div class="pt-2">
          <label class="mb-1.5 inline-flex items-center text-sm font-medium text-default">
            {{ t('admin.accounts.expiresAt') }}
            <HelpTooltip trigger="auto" :aria-label="t('admin.accounts.expiresAt')" width-class="w-72">
              <span class="block">{{ t('admin.accounts.expiresAtHint') }}</span>
              <span class="mt-1 block">{{ t('admin.accounts.expiresAtTimezoneHint', { timezone: browserTimeZone }) }}</span>
            </HelpTooltip>
          </label>
          <UInput v-model="expiresAtInput" type="datetime-local" class="w-full" />
          <div class="mt-2 flex gap-2">
            <UButton color="neutral" variant="outline" size="sm" type="button" @click="form.expires_at = getAccountExpiryTimestamp(1)">
              {{ t('payment.oneMonth') }}
            </UButton>
            <UButton color="neutral" variant="outline" size="sm" type="button" @click="form.expires_at = getAccountExpiryTimestamp(12)">
              {{ t('payment.oneYear') }}
            </UButton>
          </div>
        </div>
      </div>
      <div v-show="showEditSection('forwarding')" data-edit-section="forwarding" class="space-y-6">
        <SettingPanel>
          <SettingGroup v-if="[(account.platform === 'grok' && account.type === 'oauth'), (isGrokOAuthAccount), (headerOverrideCapable)].some(Boolean)" :title="t('admin.accounts.formSections.forwarding')">
            <!-- Grok OAuth client-tool prompt cache opt-in -->
            <SettingRow
              v-if="account.platform === 'grok' && account.type === 'oauth'"
              :label="t('admin.accounts.grokClientToolCache.title')"
              :hint="t('admin.accounts.grokClientToolCache.hint')"
              :on="grokClientToolCacheEnabled"
            >
              <template #control>
                <Toggle
                  v-model="grokClientToolCacheEnabled"
                  data-testid="grok-client-tool-cache-toggle"
                  :aria-label="t('admin.accounts.grokClientToolCache.title')"
                />
              </template>
            </SettingRow>

            <!-- Grok OAuth media generation eligibility override -->
            <div v-if="isGrokOAuthAccount && formCaps.allowGrokMediaEligibility" data-testid="grok-media-eligibility-card">
              <SettingRow
                :label="t('admin.accounts.grokMediaEligibility.title')"
                :hint="t('admin.accounts.grokMediaEligibility.hint')"
                :on="grokMediaEligibilityMode !== 'auto'"
                :summary="grokMediaEligibilityMode === 'enabled' ? t('admin.accounts.grokMediaEligibility.enabled') : (grokMediaEligibilityMode === 'disabled' ? t('admin.accounts.grokMediaEligibility.disabled') : '')"
              >
                <template #control>
                  <Select
                    v-model="grokMediaEligibilityMode"
                    data-testid="grok-media-eligibility-mode"
                    :disabled="grokMediaEligibilityLoading"
                    :options="[
                      { value: 'auto', label: t('admin.accounts.grokMediaEligibility.auto') },
                      { value: 'enabled', label: t('admin.accounts.grokMediaEligibility.enabled') },
                      { value: 'disabled', label: t('admin.accounts.grokMediaEligibility.disabled') }
                    ]"
                    class="w-36"
                  />
                </template>
              </SettingRow>
              <div class="space-y-2 pb-2 ps-4">
                <p v-if="grokMediaEligibilityLoading" class="text-xs text-muted">
                  {{ t('admin.accounts.grokMediaEligibility.loading') }}
                </p>
                <p v-else-if="grokMediaEligibilityError" class="text-xs text-error">
                  {{ grokMediaEligibilityError }}
                </p>
                <div v-else-if="grokMediaEligibilityState" class="rounded-lg bg-elevated p-3 text-xs">
                  <span class="font-medium">{{ t('admin.accounts.grokMediaEligibility.current') }}</span>
                  <span class="ml-1" data-testid="grok-media-eligibility-status">
                    {{ grokMediaEligibilityState.eligible ? t('admin.accounts.grokMediaEligibility.eligible') : t('admin.accounts.grokMediaEligibility.ineligible') }}
                    · {{ t(`admin.accounts.grokMediaEligibility.reasons.${grokMediaEligibilityState.reason}`) }}
                  </span>
                </div>
                <UAlert v-if="grokMediaEligibilityMode === 'enabled'" color="warning" variant="subtle" icon="i-lucide-triangle-alert" :description="t('admin.accounts.grokMediaEligibility.forceEnableWarning')" />
                <p v-else-if="grokMediaEligibilityMode === 'auto'" class="text-xs text-muted">
                  {{ t('admin.accounts.grokMediaEligibility.autoHint') }}
                </p>
              </div>
            </div>

            <!-- Header Override Section (eligible API-key platforms + grok OAuth) -->
            <div v-if="headerOverrideCapable">
              <SettingRow
                :label="t('admin.accounts.headerOverride.title')"
                :hint="t('admin.accounts.headerOverride.hint')"
                :on="headerOverrideEnabled"
              >
                <template #control>
                  <Toggle v-model="headerOverrideEnabled" />
                </template>
              </SettingRow>

              <div v-if="headerOverrideEnabled" class="space-y-3 pb-3 ps-4">
                <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.headerOverride.info')" />

                <HeaderOverrideEditor
                  :rows="headerOverrideRows"
                  :allow-variables="headerOverrideAllowVariables"
                  @update:rows="headerOverrideRows = $event"
                />
              </div>
            </div>
          </SettingGroup>

          <div v-if="account.type === 'apikey' || account.type === 'cloudflare'" class="space-y-4">
            <SettingGroup :title="t('admin.accounts.formSections.errors')">
              <SettingRow
                :label="t('admin.accounts.poolMode')"
                :hint="t('admin.accounts.poolModeHint')"
                :on="poolModeEnabled"
                :summary="poolModeEnabled ? `${t('admin.accounts.poolModeRetryCount')} ${poolModeRetryCount}` : ''"
              >
                <template #control>
                  <Toggle v-model="poolModeEnabled" />
                </template>
                <template #fields>
                  <UAlert v-if="poolModeEnabled" color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.poolModeInfo')" />
                  <div v-show="poolModeEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <HintFormField v-if="poolModeEnabled" :label="t('admin.accounts.poolModeRetryCount')" :hint="t('admin.accounts.poolModeRetryCountHint', {
                      default: DEFAULT_POOL_MODE_RETRY_COUNT,
                      max: MAX_POOL_MODE_RETRY_COUNT
                    })">
                      <UInput
                        v-model.number="poolModeRetryCount"
                        type="number"
                        min="0"
                        :max="MAX_POOL_MODE_RETRY_COUNT"
                        step="1"
                        class="w-full"
                      />
                    </HintFormField>
                    <HintFormField v-if="poolModeEnabled" :label="t('admin.accounts.poolModeRetryStatusCodes')" :hint="t('admin.accounts.poolModeRetryStatusCodesHint', { default: DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ') })">
                      <UInput
                        v-model="poolModeRetryStatusCodesInput"
                        type="text"
                        :placeholder="DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ')"
                        class="w-full"
                      />
                    </HintFormField>
                  </div>
                </template>
              </SettingRow>

              <!-- Custom Error Codes Section -->
              <SettingRow
                :label="t('admin.accounts.customErrorCodes')"
                :hint="t('admin.accounts.customErrorCodesHint')"
                :on="customErrorCodesEnabled"
                :summary="customErrorCodesEnabled && selectedErrorCodes.length ? selectedErrorCodes.slice().sort((a, b) => a - b).join(', ') : ''"
              >
                <template #control>
                  <Toggle v-model="customErrorCodesEnabled" />
                </template>
              </SettingRow>

              <div v-if="customErrorCodesEnabled" class="space-y-3 pb-3 ps-4">
                <UAlert color="warning" variant="subtle" icon="i-lucide-triangle-alert" :description="t('admin.accounts.customErrorCodesWarning')" />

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
                    v-model.number="customErrorCodeInput"
                    type="number"
                    min="100"
                    max="599"
                    :placeholder="t('admin.accounts.enterErrorCode')"
                    @keyup.enter="addCustomErrorCode"
                    class="flex-1"
                  />
                  <UButton color="neutral" variant="outline" type="button" @click="addCustomErrorCode" class="px-3">
                    <UIcon name="i-lucide-plus" class="size-4" />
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
                      icon="i-lucide-x"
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
            </SettingGroup>
          </div>

          <div v-if="account.type === 'bedrock'" class="space-y-4">
            <SettingGroup :title="t('admin.accounts.formSections.errors')">
              <SettingRow
                :label="t('admin.accounts.poolMode')"
                :hint="t('admin.accounts.poolModeHint')"
                :on="poolModeEnabled"
                :summary="poolModeEnabled ? `${t('admin.accounts.poolModeRetryCount')} ${poolModeRetryCount}` : ''"
              >
                <template #control>
                  <Toggle v-model="poolModeEnabled" />
                </template>
                <template #fields>
                  <UAlert v-if="poolModeEnabled" color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.poolModeInfo')" />
                  <div v-show="poolModeEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <HintFormField v-if="poolModeEnabled" :label="t('admin.accounts.poolModeRetryCount')" :hint="t('admin.accounts.poolModeRetryCountHint', {
                      default: DEFAULT_POOL_MODE_RETRY_COUNT,
                      max: MAX_POOL_MODE_RETRY_COUNT
                    })">
                      <UInput
                        v-model.number="poolModeRetryCount"
                        type="number"
                        min="0"
                        :max="MAX_POOL_MODE_RETRY_COUNT"
                        step="1"
                        class="w-full"
                      />
                    </HintFormField>
                    <HintFormField v-if="poolModeEnabled" :label="t('admin.accounts.poolModeRetryStatusCodes')" :hint="t('admin.accounts.poolModeRetryStatusCodesHint', { default: DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ') })">
                      <UInput
                        v-model="poolModeRetryStatusCodesInput"
                        type="text"
                        :placeholder="DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ')"
                        class="w-full"
                      />
                    </HintFormField>
                  </div>
                </template>
              </SettingRow>
            </SettingGroup>
          </div>
        </SettingPanel>
      </div>
      <div v-show="showEditSection('advanced')" data-edit-section="advanced" class="space-y-6">
        <SettingPanel>
          <SettingGroup :title="t('admin.accounts.formSections.scheduling')">
            <SettingRow
              :label="t('admin.accounts.autoPauseOnExpired')"
              :hint="t('admin.accounts.autoPauseOnExpiredDesc')"
              :on="autoPauseOnExpired"
            >
              <template #control>
                <Toggle v-model="autoPauseOnExpired" />
              </template>
            </SettingRow>

            <div v-if="account?.platform === 'openai'">
              <SettingRow
                :label="t('admin.accounts.autoPause5hDisabled')"
                :hint="t('admin.accounts.autoPauseDisabledHint')"
                :on="autoPause5hDisabled"
              >
                <template #control>
                  <Toggle v-model="autoPause5hDisabled" data-testid="auto-pause-5h-disabled" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.accounts.autoPause5hThreshold')"
                :hint="t('admin.accounts.autoPauseThresholdHint')"
                :on="true"
                :in-summary="false"
                :summary="autoPause5hThreshold == null ? '' : `${autoPause5hThreshold}%`"
              >
                <template #fields>
                  <UInput
                    v-model.number="autoPause5hThreshold"
                    type="number"
                    min="0"
                    max="100"
                    step="0.1"
                    :disabled="autoPause5hDisabled"
                    data-testid="auto-pause-5h-threshold"
                    class="w-full"
                  />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.accounts.autoPause7dDisabled')"
                :hint="[t('admin.accounts.autoPauseDisabledHint'), t('admin.accounts.autoResetCredit.thresholdHint')]"
                :on="autoPause7dDisabled"
              >
                <template #control>
                  <Toggle v-model="autoPause7dDisabled" data-testid="auto-pause-7d-disabled" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.accounts.autoPause7dThreshold')"
                :hint="t('admin.accounts.autoPauseThresholdHint')"
                :on="true"
                :in-summary="false"
                :summary="autoPause7dThreshold == null ? '' : `${autoPause7dThreshold}%`"
              >
                <template #fields>
                  <UInput
                    v-model.number="autoPause7dThreshold"
                    type="number"
                    min="0"
                    max="100"
                    step="0.1"
                    :disabled="autoPause7dDisabled"
                    data-testid="auto-pause-7d-threshold"
                    class="w-full"
                  />
                </template>
              </SettingRow>
            </div>

            <div v-if="account?.platform === 'openai' && account?.type === 'oauth' && !isSparkShadow" data-testid="auto-reset-credit-settings">
              <SettingRow
                :label="t('admin.accounts.autoResetCredit.title')"
                :hint="t('admin.accounts.autoResetCredit.hint')"
                :on="autoResetCreditEnabled"
                :summary="autoResetCreditSummary"
              >
                <template #control>
                  <Toggle v-model="autoResetCreditEnabled" data-testid="auto-reset-credit-enabled" />
                </template>
                <template #fields>
                  <div class="space-y-3">
                    <div class="grid gap-3 sm:grid-cols-2">
                      <div class="space-y-1.5">
                        <UCheckbox
                          v-model="autoResetCredit5hEnabled"
                          :disabled="!autoResetCreditEnabled"
                          :label="t('admin.accounts.autoResetCredit.threshold5h')"
                          data-testid="auto-reset-credit-5h-enabled"
                        />
                        <UInput
                          id="auto-reset-credit-5h-threshold"
                          v-model.number="autoResetCredit5hThreshold"
                          type="number"
                          min="0.1"
                          max="100"
                          step="0.1"
                          :disabled="!autoResetCreditEnabled || !autoResetCredit5hEnabled"
                          data-testid="auto-reset-credit-5h-threshold"
                          class="w-full"
                        />
                      </div>
                      <div class="space-y-1.5">
                        <UCheckbox
                          v-model="autoResetCredit7dEnabled"
                          :disabled="!autoResetCreditEnabled"
                          :label="t('admin.accounts.autoResetCredit.threshold7d')"
                          data-testid="auto-reset-credit-7d-enabled"
                        />
                        <UInput
                          id="auto-reset-credit-7d-threshold"
                          v-model.number="autoResetCredit7dThreshold"
                          type="number"
                          min="0.1"
                          max="100"
                          step="0.1"
                          :disabled="!autoResetCreditEnabled || !autoResetCredit7dEnabled"
                          data-testid="auto-reset-credit-7d-threshold"
                          class="w-full"
                        />
                      </div>
                    </div>
                    <p class="text-xs text-muted">{{ t('admin.accounts.autoResetCredit.thresholdHint') }}</p>

                    <div class="space-y-2 border-t border-default pt-3">
                      <UCheckbox
                        v-model="autoResetCreditExpiryEnabled"
                        :disabled="!autoResetCreditEnabled"
                        :label="t('admin.accounts.autoResetCredit.enableExpiry')"
                        data-testid="auto-reset-credit-expiry-enabled"
                      />
                      <div class="grid grid-cols-2 gap-3">
                        <UFormField :label="t('admin.accounts.autoResetCredit.expiryLeadTime')">
                          <UInput
                            id="auto-reset-credit-expiry-value"
                            v-model.number="autoResetCreditExpiryValue"
                            type="number"
                            min="1"
                            :max="Math.floor(525600 / autoResetCreditExpiryUnit)"
                            step="1"
                            :disabled="!autoResetCreditEnabled || !autoResetCreditExpiryEnabled"
                            data-testid="auto-reset-credit-expiry-value"
                            class="w-full"
                          />
                        </UFormField>
                        <UFormField :label="t('admin.accounts.autoResetCredit.expiryUnit')">
                          <Select
                            id="auto-reset-credit-expiry-unit"
                            :model-value="autoResetCreditExpiryUnit"
                            :options="autoResetCreditExpiryUnitOptions"
                            :disabled="!autoResetCreditEnabled || !autoResetCreditExpiryEnabled"
                            data-testid="auto-reset-credit-expiry-unit"
                            @update:model-value="autoResetCreditExpiryUnit = Number($event)"
                          />
                        </UFormField>
                      </div>
                      <p class="text-xs text-muted">{{ t('admin.accounts.autoResetCredit.expiryHint') }}</p>
                      <div
                        v-if="autoResetCreditEnabled && autoResetCreditExpiryEnabled"
                        class="mt-2 space-y-1 rounded-lg bg-elevated/60 p-3 text-sm"
                        aria-live="polite"
                        data-testid="auto-reset-credit-expiry-preview"
                      >
                        <p v-if="!validAutoResetExpiry()" class="text-xs text-muted">
                          {{ t('admin.accounts.autoResetCredit.expiryInvalid') }}
                        </p>
                        <template v-else-if="autoResetCreditExpiryPreview">
                          <p
                            v-if="autoResetCreditExpiryPreview.triggerAt.getTime() <= autoResetCreditPreviewNow"
                            class="font-medium text-highlighted"
                          >
                            {{ t('admin.accounts.autoResetCredit.expiryPreviewDue') }}
                          </p>
                          <p v-else class="font-medium text-highlighted">
                            {{ t('admin.accounts.autoResetCredit.expiryPreviewAt') }}
                            <time
                              :datetime="autoResetCreditExpiryPreview.triggerAt.toISOString()"
                              data-testid="auto-reset-credit-trigger-at"
                            >{{ formatDateTimeToMinute(autoResetCreditExpiryPreview.triggerAt) }}</time>
                          </p>
                          <p class="text-xs text-muted">
                            {{ t('admin.accounts.autoResetCredit.expiryPreviewExpiresAt') }}
                            <time :datetime="autoResetCreditExpiryPreview.expiresAt.toISOString()">{{ formatDateTimeToMinute(autoResetCreditExpiryPreview.expiresAt) }}</time>
                          </p>
                          <p class="text-xs text-muted">
                            {{ t('admin.accounts.autoResetCredit.expiryPreviewHint', { timezone: getBrowserTimeZone() }) }}
                          </p>
                        </template>
                        <p v-else class="text-xs text-muted">
                          {{ t('admin.accounts.autoResetCredit.expiryPreviewUnavailable') }}
                        </p>
                      </div>
                    </div>
                  </div>
                </template>
              </SettingRow>
            </div>

            <div v-if="supportsAccountSchedulingThresholdOverride" data-testid="account-scheduling-threshold-section">
              <SettingRow
                :label="t('admin.accounts.accountSchedulingThresholdOverride')"
                :hint="t('admin.accounts.accountSchedulingThresholdOverrideHint')"
                :on="accountSchedulingThresholdOverrideEnabled"
                :summary="accountSchedulingThresholdOverrideEnabled ? `${accountSchedulingThresholdOverrideValue}%` : ''"
              >
                <template #control>
                  <Toggle v-model="accountSchedulingThresholdOverrideEnabled" data-testid="account-scheduling-threshold-override-enabled" />
                </template>
                <template #fields>
                  <HintFormField v-if="accountSchedulingThresholdOverrideEnabled" :label="t('admin.accounts.accountSchedulingThresholdOverrideValue')" :hint="t('admin.accounts.accountSchedulingThresholdOverrideDisabledHint')">
                    <UInput
                      v-model.number="accountSchedulingThresholdOverrideValue"
                      data-testid="account-scheduling-threshold-override-value"
                      type="number"
                      min="1"
                      max="100"
                      class="w-full"
                    />
                  </HintFormField>
                </template>
              </SettingRow>
            </div>

            <div>
              <SettingRow
                :label="t('admin.accounts.tempUnschedulable.title')"
                :hint="t('admin.accounts.tempUnschedulable.hint')"
                :on="tempUnschedEnabled"
                :summary="tempUnschedEnabled ? tempUnschedRules.map((rule) => rule.error_code).filter(Boolean).join(', ') : ''"
              >
                <template #control>
                  <Toggle v-model="tempUnschedEnabled" />
                </template>
              </SettingRow>

              <div v-if="tempUnschedEnabled" class="space-y-3 pb-3 ps-4">
                <UAlert color="neutral" variant="subtle" icon="i-lucide-info" :description="t('admin.accounts.tempUnschedulable.notice')" />

                <div class="flex flex-wrap gap-2">
                  <UButton
                    color="neutral"
                    variant="soft"
                    size="xs"
                    v-for="preset in tempUnschedPresets"
                    :key="preset.label"
                    type="button"
                    @click="addTempUnschedRule(preset.rule)"
                  >
                    + {{ preset.label }}
                  </UButton>
                </div>

                <div v-if="tempUnschedRules.length > 0" class="space-y-3">
                  <div
                    v-for="(rule, index) in tempUnschedRules"
                    :key="getTempUnschedRuleKey(rule)"
                    class="rounded-lg bg-elevated p-3"
                  >
                    <div class="mb-2 flex items-center justify-between">
                      <span class="text-xs font-medium text-muted">
                        {{ t('admin.accounts.tempUnschedulable.ruleIndex', { index: index + 1 }) }}
                      </span>
                      <div class="flex items-center gap-2">
                        <UButton
                          color="neutral"
                          variant="ghost"
                          square
                          size="xs"
                          icon="i-lucide-chevron-up"
                          type="button"
                          :disabled="index === 0"
                          @click="moveTempUnschedRule(index, -1)"
                        />
                        <UButton
                          color="neutral"
                          variant="ghost"
                          square
                          size="xs"
                          icon="i-lucide-chevron-down"
                          type="button"
                          :disabled="index === tempUnschedRules.length - 1"
                          @click="moveTempUnschedRule(index, 1)"
                        />
                        <UButton
                          color="error"
                          variant="ghost"
                          square
                          size="xs"
                          icon="i-lucide-x"
                          :aria-label="t('admin.accounts.formActions.remove')"
                          type="button"
                          @click="removeTempUnschedRule(index)"
                        />
                      </div>
                    </div>

                    <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <UFormField :label="t('admin.accounts.tempUnschedulable.errorCode')">
                        <UInput
                          v-model.number="rule.error_code"
                          type="number"
                          min="100"
                          max="599"
                          :placeholder="t('admin.accounts.tempUnschedulable.errorCodePlaceholder')"
                          class="w-full"
                        />
                      </UFormField>
                      <UFormField :label="t('admin.accounts.tempUnschedulable.durationMinutes')">
                        <UInput
                          v-model.number="rule.duration_minutes"
                          type="number"
                          min="1"
                          :placeholder="t('admin.accounts.tempUnschedulable.durationPlaceholder')"
                          class="w-full"
                        />
                      </UFormField>
                      <HintFormField class="sm:col-span-2" :label="t('admin.accounts.tempUnschedulable.keywords')" :hint="t('admin.accounts.tempUnschedulable.keywordsHint')">
                        <UInput
                          v-model="rule.keywords"
                          type="text"
                          :placeholder="t('admin.accounts.tempUnschedulable.keywordsPlaceholder')"
                          class="w-full"
                        />
                      </HintFormField>
                      <UFormField class="sm:col-span-2" :label="t('admin.accounts.tempUnschedulable.description')">
                        <UInput
                          v-model="rule.description"
                          type="text"
                          :placeholder="t('admin.accounts.tempUnschedulable.descriptionPlaceholder')"
                          class="w-full"
                        />
                      </UFormField>
                    </div>
                  </div>
                </div>

                <UButton color="neutral" variant="soft" block icon="i-lucide-plus" type="button" @click="addTempUnschedRule()">{{ t('admin.accounts.tempUnschedulable.addRule') }}</UButton>
              </div>
            </div>
          </SettingGroup>

            <SettingGroup v-if="[(account?.platform === 'anthropic' || account?.platform === 'antigravity'), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')), (account?.platform === 'openai' && account?.type === 'oauth'), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')), (account?.platform === 'openai' && account?.type === 'apikey'), (account?.platform === 'openai' && account?.type === 'apikey'), (account?.platform === 'anthropic' && account?.type === 'apikey'), (account?.platform === 'anthropic' && account?.type === 'apikey'), (account?.platform === 'anthropic' && account?.type === 'apikey' && webSearchGlobalEnabled), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token')), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token') && codexTurnTickets.length), (account?.platform === 'openai' && account?.type === 'oauth'), (account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey'))].some(Boolean)" :title="t('admin.accounts.formSections.forwarding')">
              <!-- Intercept Warmup Requests (Anthropic/Antigravity) -->
              <div v-if="account?.platform === 'anthropic' || account?.platform === 'antigravity'">
                <SettingRow
                  :label="t('admin.accounts.interceptWarmupRequests')"
                  :hint="t('admin.accounts.interceptWarmupRequestsDesc')"
                  :on="interceptWarmupRequests"
                >
                  <template #control>
                    <Toggle v-model="interceptWarmupRequests" />
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI 自动透传开关（OAuth/API Key） -->
              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')">
                <SettingRow
                  :label="t('admin.accounts.openai.oauthPassthrough')"
                  :hint="t('admin.accounts.openai.oauthPassthroughDesc')"
                  :on="openaiPassthroughEnabled"
                >
                  <template #control>
                    <Toggle v-model="openaiPassthroughEnabled" />
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI Codex namespace 工具摊平（兼容开关，仅 OAuth） -->
              <div v-if="account?.platform === 'openai' && account?.type === 'oauth'">
                <SettingRow
                  :label="t('admin.accounts.openai.flattenNamespaces')"
                  :hint="t('admin.accounts.openai.flattenNamespacesDesc')"
                  :on="openaiFlattenNamespacesEnabled"
                >
                  <template #control>
                    <Toggle v-model="openaiFlattenNamespacesEnabled" data-testid="edit-openai-flatten-namespaces-toggle" />
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI Codex hosted image_generation bridge policy -->
              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')">
                <SettingRow
                  :hint="t('admin.accounts.openai.codexImageToolDesc')"
                  :label="t('admin.accounts.openai.codexImageTool')"
                  :on="codexImageToolMode !== 'inherit'"
                  :summary="codexImageToolOptions.find((option) => option.value === codexImageToolMode)?.label ?? ''"
                >
                  <template #title>
                    <span class="inline-flex min-w-0 items-center gap-2">
                      <span class="truncate">{{ t('admin.accounts.openai.codexImageTool') }}</span>
                      <UBadge :color="codexImageToolBadgeColor" variant="subtle" size="sm" :label="codexImageToolBadgeLabel" class="flex-none" />
                    </span>
                  </template>
                  <template #fields>
                    <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <UPageCard
                        as="button"
                        type="button"
                        variant="outline"
                        :highlight="codexImageToolMode === option.value"
                        :aria-pressed="codexImageToolMode === option.value"
                        :title="option.label"
                        :description="option.description"
                        :ui="choiceCardUi"
                        v-for="option in codexImageToolOptions"
                        :key="option.value"
                        :data-testid="`codex-image-tool-${option.value}`"
                        @click="codexImageToolMode = option.value"
                      />
                    </div>
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI WS Mode 三态（off/ctx_pool/passthrough） -->
              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')">
                <SettingRow
                  :label="t('admin.accounts.openai.wsMode')"
                  :hint="[t('admin.accounts.openai.wsModeDesc'), t(openAIWSModeConcurrencyHintKey)]"
                  :on="openaiResponsesWebSocketV2Mode !== OPENAI_WS_MODE_OFF"
                  :summary="openAIWSModeOptions.find((option) => option.value === openaiResponsesWebSocketV2Mode)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-44">
                      <Select v-model="openaiResponsesWebSocketV2Mode" data-testid="edit-openai-ws-mode-select" :options="openAIWSModeOptions" />
                    </div>
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI APIKey Responses API support mode -->
              <div v-if="account?.platform === 'openai' && account?.type === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.openai.responsesMode')"
                  :hint="t('admin.accounts.openai.responsesModeDesc')"
                  :on="openAIResponsesMode !== 'auto'"
                  :summary="openAIResponsesModeOptions.find((option) => option.value === openAIResponsesMode)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-44">
                      <Select
                        v-model="openAIResponsesMode"
                        :options="openAIResponsesModeOptions"
                        :disabled="!openAITextGenerationCapabilityEnabled"
                        data-testid="openai-responses-mode-select"
                      />
                    </div>
                  </template>
                  <template #fields>
                    <div class="space-y-3">
                  <div
                    v-if="openAITextGenerationCapabilityEnabled"
                    class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned"
                  >
                    <span class="font-medium">{{ t(openAIResponsesStatusKey) }}</span>
                  </div>
                  <div
                    v-else
                    class="rounded-lg bg-warning/10 px-3 py-2 text-xs text-warning"
                    data-testid="openai-responses-mode-not-applicable"
                  >
                    {{ t('admin.accounts.openai.responsesModeTextDisabledHint') }}
                  </div>
                  <div>
                    <label class="mb-2 block text-sm font-medium text-default">{{ t('admin.accounts.openai.endpointCapabilities') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.openai.endpointCapabilities')"><span class="block">{{ t('admin.accounts.openai.endpointCapabilitiesDesc') }}</span></HelpTooltip></label>
                    <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      <UCheckbox
                        v-for="option in openAIEndpointCapabilityOptions"
                        :key="option.value"
                        :data-testid="`openai-endpoint-capability-${option.value}`"
                        :model-value="openAIEndpointCapabilities.includes(option.value)"
                        @update:model-value="toggleOpenAIEndpointCapability(option.value)"
                        :label="option.label"
                      />
                    </div>
                  </div>
                    </div>
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI APIKey images: backfill b64_json from url -->
              <div v-if="account?.platform === 'openai' && account?.type === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.openai.imagesUrlToB64Json')"
                  :hint="t('admin.accounts.openai.imagesUrlToB64JsonDesc')"
                  :on="openAIImagesUrlToB64JsonEnabled"
                >
                  <template #control>
                    <Toggle v-model="openAIImagesUrlToB64JsonEnabled" data-testid="openai-images-url-to-b64-json-toggle" />
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI images: size tier routing -->
              <div v-if="account?.platform === 'openai'">
                <SettingRow
                  :label="t('admin.accounts.openai.imageSizeTiers')"
                  :hint="t('admin.accounts.openai.imageSizeTiersDesc')"
                  :on="openAIImageSizeTiers.length < OPENAI_IMAGE_SIZE_TIERS.length"
                  :summary="openAIImageSizeTiers.join(' / ')"
                  :persistent-summary="true"
                  wide-control
                  test-id="edit-openai-image-size-tiers"
                >
                  <template #control>
                    <OpenAIImageSizeTiersField v-model="openAIImageSizeTiers" hide-label />
                  </template>
                </SettingRow>
              </div>

              <!-- Anthropic API Key 自动透传开关 -->
              <div v-if="account?.platform === 'anthropic' && account?.type === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.anthropic.apiKeyPassthrough')"
                  :hint="t('admin.accounts.anthropic.apiKeyPassthroughDesc')"
                  :on="anthropicPassthroughEnabled"
                >
                  <template #control>
                    <Toggle v-model="anthropicPassthroughEnabled" />
                  </template>
                </SettingRow>
              </div>

              <div v-if="account?.platform === 'anthropic' && account?.type === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.anthropic.apiKeyAuthScheme')"
                  :hint="t('admin.accounts.anthropic.apiKeyAuthSchemeDesc')"
                  :on="anthropicAPIKeyAuthScheme !== 'x_api_key'"
                  :summary="anthropicAPIKeyAuthScheme === 'authorization_bearer' ? t('admin.accounts.anthropic.apiKeyAuthSchemeBearer') : t('admin.accounts.anthropic.apiKeyAuthSchemeXApiKey')"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-44">
                      <Select
                        v-model="anthropicAPIKeyAuthScheme"
                        :options="[
                          { value: 'x_api_key', label: t('admin.accounts.anthropic.apiKeyAuthSchemeXApiKey') },
                          { value: 'authorization_bearer', label: t('admin.accounts.anthropic.apiKeyAuthSchemeBearer') }
                        ]"
                      />
                    </div>
                  </template>
                </SettingRow>
              </div>

              <!-- Anthropic API Key: Web Search Emulation (hidden when global disabled) -->
              <div v-if="account?.platform === 'anthropic' && account?.type === 'apikey' && formCaps.allowWebSearchEmulation && webSearchGlobalEnabled">
                <SettingRow
                  :label="t('admin.accounts.anthropic.webSearchEmulation')"
                  :hint="t('admin.accounts.anthropic.webSearchEmulationDesc')"
                  :on="webSearchEmulationMode !== 'default'"
                  :summary="webSearchEmulationMode === 'enabled' ? t('admin.accounts.anthropic.webSearchEnabled') : (webSearchEmulationMode === 'disabled' ? t('admin.accounts.anthropic.webSearchDisabled') : t('admin.accounts.anthropic.webSearchDefault'))"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-28">
                      <Select
                        v-model="webSearchEmulationMode"
                        :options="[
                          { value: 'default', label: t('admin.accounts.anthropic.webSearchDefault') },
                          { value: 'enabled', label: t('admin.accounts.anthropic.webSearchEnabled') },
                          { value: 'disabled', label: t('admin.accounts.anthropic.webSearchDisabled') }
                        ]"
                      />
                    </div>
                  </template>
                </SettingRow>
              </div>

              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token')">
                <SettingRow
                  :label="t('admin.accounts.openai.codexCLIOnly')"
                  :hint="t('admin.accounts.openai.codexCLIOnlyDesc')"
                  :on="codexCLIOnlyEnabled"
                  :summary="codexCLIOnlyEnabled ? (codexCLIOnlyAppServerEnabled ? t('admin.accounts.openai.codexCLIOnlyAppServer') : '') : ''"
                >
                  <template #control>
                    <Toggle v-model="codexCLIOnlyEnabled" />
                  </template>
                  <template #fields>
                    <HintFormField v-if="codexCLIOnlyEnabled" :label="t('admin.accounts.openai.codexCLIOnlyAppServer')" :hint="t('admin.accounts.openai.codexCLIOnlyAppServerDesc')" class="flex items-center justify-between gap-4">
                      <Toggle v-model="codexCLIOnlyAppServerEnabled" />
                    </HintFormField>
                  </template>
                </SettingRow>
              </div>

              <!-- Codex 292 门票状态（仅 OpenAI OAuth） -->
              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token') && codexTurnTickets.length" class="pb-3">
                <label class="block py-2 text-xs font-medium text-muted">{{ t('admin.accounts.openai.codexTurnTicket') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.openai.codexTurnTicket')"><span class="block">{{ t('admin.accounts.openai.codexTurnTicketDesc') }}</span></HelpTooltip></label>
                <div class="space-y-1.5">
                  <div v-for="ticket in codexTurnTickets" :key="ticket.model" class="flex items-center justify-between gap-3 text-sm">
                    <span class="min-w-0 truncate font-medium">{{ ticket.model }}</span>
                    <span v-if="ticket.ready" class="flex-none text-success">
                      {{ t('admin.accounts.openai.codexTurnTicketReady', { time: formatCodexTicketRemaining(ticket.remaining_seconds) }) }}
                    </span>
                    <span v-else-if="ticket.blocked" class="flex-none text-warning">
                      {{ t('admin.accounts.openai.codexTurnTicketPaused') }}
                    </span>
                    <span v-else class="flex-none text-muted">{{ t('admin.accounts.openai.codexTurnTicketMissing') }}</span>
                  </div>
                </div>
              </div>

              <!-- Codex 指纹收敛模式（仅 OpenAI OAuth） -->
              <div v-if="account?.platform === 'openai' && account?.type === 'oauth'">
                <SettingRow
                  :label="t('admin.accounts.openai.codexFingerprintMode')"
                  :hint="t('admin.accounts.openai.codexFingerprintModeDesc')"
                  :on="codexFingerprintMode !== 'off'"
                  :summary="codexFingerprintModeOptions.find((option) => option.value === codexFingerprintMode)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-44">
                      <Select v-model="codexFingerprintMode" data-testid="edit-codex-fingerprint-mode-select" :options="codexFingerprintModeOptions" />
                    </div>
                  </template>
                </SettingRow>
              </div>

              <div v-if="account?.platform === 'openai' && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')">
                <SettingRow
                  :label="t('admin.accounts.openai.compactMode')"
                  :hint="t('admin.accounts.openai.compactModeDesc')"
                  :on="openAICompactMode !== 'auto'"
                  :summary="openAICompactModeOptions.find((option) => option.value === openAICompactMode)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-40">
                      <Select v-model="openAICompactMode" :options="openAICompactModeOptions" />
                    </div>
                  </template>
                  <template #fields>
                    <div class="space-y-3">
                  <div class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned">
                    <span class="font-medium">{{ t(openAICompactStatusKey) }}</span>
                    <span
                      v-if="account?.extra?.openai_compact_checked_at"
                      class="ml-2 text-muted"
                    >
                      {{ t('admin.accounts.openai.compactLastChecked') }}:
                      {{ formatDateTime(new Date(String(account.extra.openai_compact_checked_at))) }}
                    </span>
                  </div>
                  <div>
                    <label class="mb-2 block text-sm font-medium text-default">{{ t('admin.accounts.openai.compactModelMapping') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.openai.compactModelMapping')"><span class="block">{{ t('admin.accounts.openai.compactModelMappingDesc') }}</span></HelpTooltip></label>
                    <div v-if="openAICompactModelMappings.length > 0" class="mb-3 space-y-2">
                      <div
                        v-for="(mapping, index) in openAICompactModelMappings"
                        :key="getOpenAICompactModelMappingKey(mapping)"
                        class="flex items-center gap-2"
                      >
                        <UInput
                          v-model="mapping.from"
                          type="text"
                          :placeholder="t('admin.accounts.fromModel')"
                          class="flex-1"
                        />
                        <span class="text-muted">→</span>
                        <UInput
                          v-model="mapping.to"
                          type="text"
                          :placeholder="t('admin.accounts.toModel')"
                          class="flex-1"
                        />
                        <UButton
                          color="error"
                          variant="ghost"
                          square
                          size="sm"
                          icon="i-lucide-trash-2"
                          :aria-label="t('admin.accounts.formActions.remove')"
                          type="button"
                          @click="removeOpenAICompactModelMapping(index)"
                        />
                      </div>
                    </div>
                    <UButton color="neutral" variant="outline" type="button" @click="addOpenAICompactModelMapping" class="text-sm">
                      + {{ t('admin.accounts.addMapping') }}
                    </UButton>
                  </div>
                    </div>
                  </template>
                </SettingRow>
              </div>
          </SettingGroup>

          <SettingGroup :title="t('admin.accounts.formSections.billing')">
            <div>
              <div v-if="account?.type === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.upstreamBilling.autoProbe')"
                  :hint="t('admin.accounts.upstreamBilling.autoProbeHint')"
                  :on="upstreamBillingAutoProbeEnabled"
                >
                  <template #control>
                    <Toggle
                      :model-value="upstreamBillingAutoProbeEnabled"
                      data-testid="upstream-billing-auto-probe"
                      :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"
                      @update:model-value="handleUpstreamBillingAutoProbeChange"
                    />
                  </template>
                </SettingRow>
              </div>

              <UpstreamRateGuardCard
                v-model:config="upstreamRateGuardConfig"
                :pause="upstreamRateGuardPause"
                :selling-rate-preview="upstreamRateGuardSellingPreview"
              />

              <UpstreamBalanceAlertCard
                v-if="account?.type === 'apikey'"
                v-model:config="upstreamBalanceAlertConfig"
                :state="upstreamBalanceAlertState"
                :pause="upstreamBalancePause"
                :unit="upstreamBalanceAlertUnit"
              />

              <OllamaCloudUsageSettings
                v-if="formCaps.allowOllamaCloudUsage && account?.ollama_cloud_usage?.eligible"
                :account="account"
                @updated="handleOllamaCloudUsageUpdated"
              />

              <!-- OpenAI API 长上下文计费开关 -->
              <div v-if="account?.platform === 'openai' && !isSparkShadow && !hideAccountLongContextBilling && (account?.type === 'oauth' || account?.type === 'setup-token' || account?.type === 'apikey')">
                <SettingRow
                  :label="t('admin.accounts.openai.longContextBilling')"
                  :hint="t('admin.accounts.openai.longContextBillingDesc')"
                  :on="openAILongContextBillingEnabled"
                >
                  <template #control>
                    <Toggle v-model="openAILongContextBillingEnabled" data-testid="openai-long-context-billing-toggle" />
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI API Key 忽略上游 default 档位降级 -->
              <div v-if="account?.platform === 'openai' && account?.type === 'apikey' && !isSparkShadow">
                <SettingRow
                  :label="t('admin.accounts.openai.ignoreDefaultServiceTierDowngrade')"
                  :hint="t('admin.accounts.openai.ignoreDefaultServiceTierDowngradeDesc')"
                  :on="ignoreDefaultTierDowngrade"
                >
                  <template #control>
                    <Toggle
                      :model-value="ignoreDefaultTierDowngrade"
                      :disabled="!isCustomOpenAIBaseUrl(editBaseUrl)"
                      data-testid="openai-ignore-default-service-tier-downgrade-toggle"
                      @update:model-value="openAIIgnoreDefaultServiceTierDowngradeEnabled = $event"
                    />
                  </template>
                  <template v-if="showOpenAIIgnoreDefaultServiceTierDowngradeHint" #status>
                    <p
                      class="rounded-lg bg-warning/10 px-3 py-2 text-xs text-warning"
                      data-testid="openai-ignore-default-service-tier-downgrade-hint"
                    >
                      {{ t('admin.accounts.openai.ignoreDefaultServiceTierDowngradeCustomBaseUrlHint') }}
                    </p>
                  </template>
                </SettingRow>
              </div>

              <!-- OpenAI 订阅档位手动覆盖（Plus/Pro/Free），仅 OAuth 非影子账号 -->
              <div v-if="formCaps.allowAdminOAuthQuotas && account?.platform === 'openai' && account?.type === 'oauth' && !isSparkShadow">
                <SettingRow
                  :label="t('admin.accounts.openai.planType')"
                  :hint="t('admin.accounts.openai.planTypeDesc')"
                  :on="Boolean(editPlanType)"
                  :summary="planTypeOptions.find((option) => option.value === editPlanType)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="w-40">
                      <Select v-model="editPlanType" :options="planTypeOptions" />
                    </div>
                  </template>
                </SettingRow>
              </div>
            </div>
          </SettingGroup>

          <SettingGroup
            :title="t('admin.accounts.formSections.limits')"
            :description="account?.platform === 'anthropic' && (account?.type === 'oauth' || account?.type === 'setup-token') ? t('admin.accounts.quotaControl.hint') : undefined"
          >
            <div v-if="[(account?.platform === 'anthropic' && (account?.type === 'apikey' || account?.type === 'bedrock')), (supportsAccountQuota(account?.type) || account?.type === 'cloudflare'), (account?.platform === 'anthropic' && (account?.type === 'oauth' || account?.type === 'setup-token'))].some(Boolean)">
              <!-- 配额控制 (Anthropic apikey/bedrock: 配额限制 + 亲和) -->
              <div v-if="account?.platform === 'anthropic' && (account?.type === 'apikey' || account?.type === 'bedrock')" class="pb-3">
                <QuotaLimitCard
                  :hint="t('admin.accounts.quotaControl.hint')"
                  :totalLimit="editQuotaLimit"
                  :dailyLimit="editQuotaDailyLimit"
                  :weeklyLimit="editQuotaWeeklyLimit"
                  :dailyResetMode="editDailyResetMode"
                  :dailyResetHour="editDailyResetHour"
                  :weeklyResetMode="editWeeklyResetMode"
                  :weeklyResetDay="editWeeklyResetDay"
                  :weeklyResetHour="editWeeklyResetHour"
                  :resetTimezone="editResetTimezone"
                  :quotaNotifyGlobalEnabled="formCaps.allowQuotaNotify && quotaNotifyGlobalEnabled"
                  :quotaNotifyDailyEnabled="quotaNotifyState.daily.enabled"
                  :quotaNotifyDailyThreshold="quotaNotifyState.daily.threshold"
                  :quotaNotifyDailyThresholdType="quotaNotifyState.daily.thresholdType"
                  :quotaNotifyWeeklyEnabled="quotaNotifyState.weekly.enabled"
                  :quotaNotifyWeeklyThreshold="quotaNotifyState.weekly.threshold"
                  :quotaNotifyWeeklyThresholdType="quotaNotifyState.weekly.thresholdType"
                  :quotaNotifyTotalEnabled="quotaNotifyState.total.enabled"
                  :quotaNotifyTotalThreshold="quotaNotifyState.total.threshold"
                  :quotaNotifyTotalThresholdType="quotaNotifyState.total.thresholdType"
                  @update:totalLimit="editQuotaLimit = $event"
                  @update:dailyLimit="editQuotaDailyLimit = $event"
                  @update:weeklyLimit="editQuotaWeeklyLimit = $event"
                  @update:dailyResetMode="editDailyResetMode = $event"
                  @update:dailyResetHour="editDailyResetHour = $event"
                  @update:weeklyResetMode="editWeeklyResetMode = $event"
                  @update:weeklyResetDay="editWeeklyResetDay = $event"
                  @update:weeklyResetHour="editWeeklyResetHour = $event"
                  @update:resetTimezone="editResetTimezone = $event"
                  @update:quotaNotifyDailyEnabled="quotaNotifyState.daily.enabled = $event"
                  @update:quotaNotifyDailyThreshold="quotaNotifyState.daily.threshold = $event"
                  @update:quotaNotifyDailyThresholdType="quotaNotifyState.daily.thresholdType = $event"
                  @update:quotaNotifyWeeklyEnabled="quotaNotifyState.weekly.enabled = $event"
                  @update:quotaNotifyWeeklyThreshold="quotaNotifyState.weekly.threshold = $event"
                  @update:quotaNotifyWeeklyThresholdType="quotaNotifyState.weekly.thresholdType = $event"
                  @update:quotaNotifyTotalEnabled="quotaNotifyState.total.enabled = $event"
                  @update:quotaNotifyTotalThreshold="quotaNotifyState.total.threshold = $event"
                  @update:quotaNotifyTotalThresholdType="quotaNotifyState.total.thresholdType = $event"
                />
              </div>
              <!-- 配额控制 (非 Anthropic apikey/bedrock，以及 Vertex service_account) -->
              <div v-else-if="supportsAccountQuota(account?.type) || account?.type === 'cloudflare'" class="pb-3">
                <QuotaLimitCard
                  :hint="t('admin.accounts.quotaLimitHint')"
                  :totalLimit="editQuotaLimit"
                  :dailyLimit="editQuotaDailyLimit"
                  :weeklyLimit="editQuotaWeeklyLimit"
                  :dailyResetMode="editDailyResetMode"
                  :dailyResetHour="editDailyResetHour"
                  :weeklyResetMode="editWeeklyResetMode"
                  :weeklyResetDay="editWeeklyResetDay"
                  :weeklyResetHour="editWeeklyResetHour"
                  :resetTimezone="editResetTimezone"
                  :quotaNotifyGlobalEnabled="formCaps.allowQuotaNotify && quotaNotifyGlobalEnabled"
                  :quotaNotifyDailyEnabled="quotaNotifyState.daily.enabled"
                  :quotaNotifyDailyThreshold="quotaNotifyState.daily.threshold"
                  :quotaNotifyDailyThresholdType="quotaNotifyState.daily.thresholdType"
                  :quotaNotifyWeeklyEnabled="quotaNotifyState.weekly.enabled"
                  :quotaNotifyWeeklyThreshold="quotaNotifyState.weekly.threshold"
                  :quotaNotifyWeeklyThresholdType="quotaNotifyState.weekly.thresholdType"
                  :quotaNotifyTotalEnabled="quotaNotifyState.total.enabled"
                  :quotaNotifyTotalThreshold="quotaNotifyState.total.threshold"
                  :quotaNotifyTotalThresholdType="quotaNotifyState.total.thresholdType"
                  @update:totalLimit="editQuotaLimit = $event"
                  @update:dailyLimit="editQuotaDailyLimit = $event"
                  @update:weeklyLimit="editQuotaWeeklyLimit = $event"
                  @update:dailyResetMode="editDailyResetMode = $event"
                  @update:dailyResetHour="editDailyResetHour = $event"
                  @update:weeklyResetMode="editWeeklyResetMode = $event"
                  @update:weeklyResetDay="editWeeklyResetDay = $event"
                  @update:weeklyResetHour="editWeeklyResetHour = $event"
                  @update:resetTimezone="editResetTimezone = $event"
                  @update:quotaNotifyDailyEnabled="quotaNotifyState.daily.enabled = $event"
                  @update:quotaNotifyDailyThreshold="quotaNotifyState.daily.threshold = $event"
                  @update:quotaNotifyDailyThresholdType="quotaNotifyState.daily.thresholdType = $event"
                  @update:quotaNotifyWeeklyEnabled="quotaNotifyState.weekly.enabled = $event"
                  @update:quotaNotifyWeeklyThreshold="quotaNotifyState.weekly.threshold = $event"
                  @update:quotaNotifyWeeklyThresholdType="quotaNotifyState.weekly.thresholdType = $event"
                  @update:quotaNotifyTotalEnabled="quotaNotifyState.total.enabled = $event"
                  @update:quotaNotifyTotalThreshold="quotaNotifyState.total.threshold = $event"
                  @update:quotaNotifyTotalThresholdType="quotaNotifyState.total.thresholdType = $event"
                />
              </div>

              <!-- 配额控制 (Anthropic OAuth/SetupToken: 亲和 + 窗口费用 + 会话 + RPM 等) -->
              <div v-if="formCaps.allowAdminOAuthQuotas && account?.platform === 'anthropic' && (account?.type === 'oauth' || account?.type === 'setup-token')">

                <!-- Window Cost Limit -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.windowCost.label')"
                  :hint="t('admin.accounts.quotaControl.windowCost.hint')"
                  :on="windowCostEnabled"
                  :summary="windowCostEnabled ? [windowCostLimit != null ? `${t('admin.accounts.quotaControl.windowCost.limit')} ${windowCostLimit}` : '', windowCostStickyReserve != null ? `${t('admin.accounts.quotaControl.windowCost.stickyReserve')} ${windowCostStickyReserve}` : ''].filter(Boolean).join(' · ') : ''"
                >
                  <template #control>
                    <Toggle v-model="windowCostEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="windowCostEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div>
                        <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.quotaControl.windowCost.limit') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.quotaControl.windowCost.limit')"><span class="block">{{ t('admin.accounts.quotaControl.windowCost.limitHint') }}</span></HelpTooltip></label>
                        <div class="relative">
                          <span class="absolute left-3 top-1/2 -translate-y-1/2 text-muted">$</span>
                          <UInput
                            v-model.number="windowCostLimit"
                            type="number"
                            min="0"
                            step="1"
                            :placeholder="t('admin.accounts.quotaControl.windowCost.limitPlaceholder')"
                            class="w-full"
                          />
                        </div>
                      </div>
                      <div>
                        <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.quotaControl.windowCost.stickyReserve') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.quotaControl.windowCost.stickyReserve')"><span class="block">{{ t('admin.accounts.quotaControl.windowCost.stickyReserveHint') }}</span></HelpTooltip></label>
                        <div class="relative">
                          <span class="absolute left-3 top-1/2 -translate-y-1/2 text-muted">$</span>
                          <UInput
                            v-model.number="windowCostStickyReserve"
                            type="number"
                            min="0"
                            step="1"
                            :placeholder="t('admin.accounts.quotaControl.windowCost.stickyReservePlaceholder')"
                            class="w-full"
                          />
                        </div>
                      </div>
                    </div>
                  </template>
                </SettingRow>

                <!-- Session Limit -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.sessionLimit.label')"
                  :hint="t('admin.accounts.quotaControl.sessionLimit.hint')"
                  :on="sessionLimitEnabled"
                  :summary="sessionLimitEnabled ? [maxSessions != null ? `${t('admin.accounts.quotaControl.sessionLimit.maxSessions')} ${maxSessions}` : '', sessionIdleTimeout != null ? `${t('admin.accounts.quotaControl.sessionLimit.idleTimeout')} ${sessionIdleTimeout} ${t('common.minutes')}` : ''].filter(Boolean).join(' · ') : ''"
                >
                  <template #control>
                    <Toggle v-model="sessionLimitEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="sessionLimitEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <HintFormField :label="t('admin.accounts.quotaControl.sessionLimit.maxSessions')" :hint="t('admin.accounts.quotaControl.sessionLimit.maxSessionsHint')">
                        <UInput
                          v-model.number="maxSessions"
                          type="number"
                          min="1"
                          step="1"
                          :placeholder="t('admin.accounts.quotaControl.sessionLimit.maxSessionsPlaceholder')"
                          class="w-full"
                        />
                      </HintFormField>
                      <div>
                        <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeout') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.quotaControl.sessionLimit.idleTimeout')"><span class="block">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeoutHint') }}</span></HelpTooltip></label>
                        <div class="relative">
                          <UInput
                            v-model.number="sessionIdleTimeout"
                            type="number"
                            min="1"
                            step="1"
                            :placeholder="t('admin.accounts.quotaControl.sessionLimit.idleTimeoutPlaceholder')"
                            class="w-full"
                          />
                          <span class="absolute right-3 top-1/2 -translate-y-1/2 text-muted">{{ t('common.minutes') }}</span>
                        </div>
                      </div>
                    </div>
                  </template>
                </SettingRow>

                <!-- RPM Limit -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.rpmLimit.label')"
                  :hint="t('admin.accounts.quotaControl.rpmLimit.hint')"
                  :on="rpmLimitEnabled"
                  :summary="rpmLimitEnabled && baseRpm != null ? `${t('admin.accounts.quotaControl.rpmLimit.baseRpm')} ${baseRpm}` : ''"
                >
                  <template #control>
                    <Toggle v-model="rpmLimitEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="rpmLimitEnabled" class="space-y-3">
                      <HintFormField :label="t('admin.accounts.quotaControl.rpmLimit.baseRpm')" :hint="t('admin.accounts.quotaControl.rpmLimit.baseRpmHint')">
                        <UInput
                          v-model.number="baseRpm"
                          type="number"
                          min="1"
                          max="1000"
                          step="1"
                          :placeholder="t('admin.accounts.quotaControl.rpmLimit.baseRpmPlaceholder')"
                          class="w-full"
                        />
                      </HintFormField>

                      <div>
                        <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.quotaControl.rpmLimit.strategy') }}</label>
                        <div class="flex gap-1 rounded-lg bg-elevated p-1">
                          <UButton
                            :color="rpmStrategy === 'tiered' ? 'primary' : 'neutral'"
                            :variant="rpmStrategy === 'tiered' ? 'solid' : 'ghost'"
                            size="sm"
                            block
                            class="flex-1"
                            type="button"
                            @click="rpmStrategy = 'tiered'"
                          >
                            <div class="text-center">
                              <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyTiered') }}</div>
                              <div class="mt-0.5 text-[10px] opacity-70">{{ t('admin.accounts.quotaControl.rpmLimit.strategyTieredHint') }}</div>
                            </div>
                          </UButton>
                          <UButton
                            :color="rpmStrategy === 'sticky_exempt' ? 'primary' : 'neutral'"
                            :variant="rpmStrategy === 'sticky_exempt' ? 'solid' : 'ghost'"
                            size="sm"
                            block
                            class="flex-1"
                            type="button"
                            @click="rpmStrategy = 'sticky_exempt'"
                          >
                            <div class="text-center">
                              <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExempt') }}</div>
                              <div class="mt-0.5 text-[10px] opacity-70">{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExemptHint') }}</div>
                            </div>
                          </UButton>
                        </div>
                      </div>

                      <HintFormField v-if="rpmStrategy === 'tiered'" :label="t('admin.accounts.quotaControl.rpmLimit.stickyBuffer')" :hint="t('admin.accounts.quotaControl.rpmLimit.stickyBufferHint')">
                        <UInput
                          v-model.number="rpmStickyBuffer"
                          type="number"
                          min="1"
                          step="1"
                          :placeholder="t('admin.accounts.quotaControl.rpmLimit.stickyBufferPlaceholder')"
                          class="w-full"
                        />
                      </HintFormField>
                    </div>
                  </template>
                </SettingRow>

                <!-- 用户消息限速模式（独立于 RPM 开关，始终可见） -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')"
                  :hint="t('admin.accounts.quotaControl.rpmLimit.userMsgQueueHint')"
                  :on="userMsgQueueMode !== ''"
                  :summary="umqModeOptions.find((option) => option.value === userMsgQueueMode)?.label ?? ''"
                  :persistent-summary="true"
                >
                  <template #control>
                    <div class="inline-flex flex-wrap justify-end gap-0.5 rounded-2xl bg-accented p-0.5" role="group" :aria-label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')">
                      <UButton
                        :color="userMsgQueueMode === opt.value ? 'primary' : 'neutral'"
                        :variant="userMsgQueueMode === opt.value ? 'soft' : 'ghost'"
                        :aria-pressed="userMsgQueueMode === opt.value"
                        class="rounded-full"
                        size="xs"
                        type="button"
                        v-for="opt in umqModeOptions"
                        :key="opt.value"
                        @click="userMsgQueueMode = opt.value"
                      >{{ opt.label }}</UButton>
                    </div>
                  </template>
                </SettingRow>

                <!-- TLS Fingerprint -->
                <SettingRow
                  v-if="formCaps.allowTLSFingerprint"
                  :label="t('admin.accounts.quotaControl.tlsFingerprint.label')"
                  :hint="t('admin.accounts.quotaControl.tlsFingerprint.hint')"
                  :on="tlsFingerprintEnabled"
                  :summary="tlsFingerprintEnabled ? (tlsFingerprintProfiles.find((profile) => profile.id === tlsFingerprintProfileId)?.name ?? t('admin.accounts.quotaControl.tlsFingerprint.defaultProfile')) : ''"
                >
                  <template #control>
                    <Toggle v-model="tlsFingerprintEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="tlsFingerprintEnabled">
                      <Select
                        v-model="tlsFingerprintProfileId"
                        :options="[
                          { value: null, label: t('admin.accounts.quotaControl.tlsFingerprint.defaultProfile') },
                          ...(tlsFingerprintProfiles.length > 0 ? [{ value: -1, label: t('admin.accounts.quotaControl.tlsFingerprint.randomProfile') }] : []),
                          ...tlsFingerprintProfiles.map((p) => ({ value: p.id, label: p.name }))
                        ]"
                      />
                    </div>
                  </template>
                </SettingRow>

                <!-- Session ID Masking -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.sessionIdMasking.label')"
                  :hint="t('admin.accounts.quotaControl.sessionIdMasking.hint')"
                  :on="sessionIdMaskingEnabled"
                >
                  <template #control>
                    <Toggle v-model="sessionIdMaskingEnabled" />
                  </template>
                </SettingRow>

                <!-- Cache TTL Override -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.cacheTTLOverride.label')"
                  :hint="t('admin.accounts.quotaControl.cacheTTLOverride.hint')"
                  :on="cacheTTLOverrideEnabled"
                  :summary="cacheTTLOverrideEnabled ? cacheTTLOverrideTarget : ''"
                >
                  <template #control>
                    <Toggle v-model="cacheTTLOverrideEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="cacheTTLOverrideEnabled">
                      <label class="mb-1.5 block text-xs font-medium text-default">{{ t('admin.accounts.quotaControl.cacheTTLOverride.target') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.quotaControl.cacheTTLOverride.target')"><span class="block">{{ t('admin.accounts.quotaControl.cacheTTLOverride.targetHint') }}</span></HelpTooltip><HelpTooltip trigger="auto" :aria-label="t('admin.accounts.quotaControl.cacheTTLOverride.target')"><span class="block">{{ t('admin.accounts.editLoading') }}</span></HelpTooltip></label>
                      <Select
                        v-model="cacheTTLOverrideTarget"
                        :options="[{ value: '5m', label: '5m' }, { value: '1h', label: '1h' }]"
                      />
                    </div>
                  </template>
                </SettingRow>

                <!-- Custom Base URL Relay -->
                <SettingRow
                  :label="t('admin.accounts.quotaControl.customBaseUrl.label')"
                  :hint="t('admin.accounts.quotaControl.customBaseUrl.hint')"
                  :on="customBaseUrlEnabled"
                  :summary="customBaseUrlEnabled ? customBaseUrl : ''"
                >
                  <template #control>
                    <Toggle v-model="customBaseUrlEnabled" />
                  </template>
                  <template #fields>
                    <div v-if="customBaseUrlEnabled">
                      <UInput
                        v-model="customBaseUrl"
                        type="text"
                        :placeholder="t('admin.accounts.quotaControl.customBaseUrl.urlHint')"
                        class="w-full"
                      />
                    </div>
                  </template>
                </SettingRow>
              </div>
            </div>
          </SettingGroup>
        </SettingPanel>
      </div>

    </form>

    <div v-else-if="loading" data-testid="edit-account-skeleton" class="space-y-6">
      <div class="flex items-center gap-3">
        <USkeleton class="size-9 rounded-full" />
        <div class="flex-1 space-y-2">
          <USkeleton class="h-4 w-40" />
          <USkeleton class="h-3 w-24" />
        </div>
      </div>
      <div class="space-y-3">
        <USkeleton class="h-3 w-20" />
        <USkeleton class="h-9 w-full rounded-md" />
        <USkeleton class="h-3 w-20" />
        <USkeleton class="h-20 w-full rounded-md" />
        <USkeleton class="h-3 w-28" />
        <USkeleton class="h-9 w-full rounded-md" />
      </div>
      
    </div>

    <template #footer>
      <div v-if="account && !loading" class="flex justify-end gap-3">
        <UButton color="neutral" variant="outline" @click="handleClose" type="button">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          color="primary"
          variant="solid"
          type="submit"
          form="edit-account-form"
          :disabled="submitting || Boolean(accountRateMultiplierError)"
          data-tour="account-form-submit" :loading="submitting"
        >
          {{ submitting ? t('admin.accounts.updating') : t('common.update') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <TotpStepUpDialog :controller="stepUp" />

  <!-- Mixed Channel Warning Dialog -->
  <ConfirmDialog
    :show="showMixedChannelWarning"
    :title="t('admin.accounts.mixedChannelWarningTitle')"
    :message="mixedChannelWarningMessageText"
    :confirm-text="t('common.confirm')"
    :cancel-text="t('common.cancel')"
    :danger="true"
    @confirm="handleMixedChannelConfirm"
    @cancel="handleMixedChannelCancel"
  />
</template>

<script setup lang="ts">
import '@/components/admin/page/admin-page.css'
import CopilotSDKFields from '@/components/account/CopilotSDKFields.vue'
import GeminiCacheAccountFields from '@/components/account/GeminiCacheAccountFields.vue'
import { readGeminiCacheSettings, applyGeminiCacheSettings } from '@/components/account/geminiCacheSettings'

import { ref, reactive, computed, watch, nextTick, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { useIntervalFn } from '@vueuse/core'
import { useAppStore } from '@/stores/app'

import {
  createAdminAccountFormAdapter,
  resolveAccountFormCapabilities,
  type AccountFormAdapter
} from '@/components/admin/account/accountAdapter'
import { SCHEDULING_THRESHOLD_PLATFORMS } from '@/api/admin/settings'
import { useQuotaNotifyState } from '@/composables/useQuotaNotifyState'
import type {
  Account,
  Proxy,
  AdminGroup,
  Group,
  CheckMixedChannelResponse,
  OpenAICompactMode,
  OpenAIResponsesMode,
  OpenAIEndpointCapability,
  OllamaCloudUsageState,
  GrokMediaEligibilityMode,
  GrokMediaEligibilityState,
  ModelWhitelistAutoSyncRunResult,
  ModelWhitelistAutoSyncState,
  UpstreamRateGuardConfig,
  UpstreamRateGuardPause,
  UpstreamBalanceAlertConfig,
  UpstreamBalanceAlertState,
  UpstreamBalancePause
} from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ApiKeyFieldActions from '@/components/account/ApiKeyFieldActions.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { useStepUp, isStepUpBlocked, isStepUpCancelled } from '@/composables/useStepUp'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import SettingPanel from '@/components/common/SettingPanel.vue'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import UpstreamRequestIdHeaderField from '@/components/account/UpstreamRequestIdHeaderField.vue'
import ZeroOutputBillingPolicySection from '@/components/account/ZeroOutputBillingPolicySection.vue'
import {
  normalizeRelayKeepaliveEvents,
  normalizeVendorFingerprint,
  normalizeZeroOutputClientCancelPolicy,
  stringArraysEqual,
} from '@/utils/zeroOutputBilling'
import type { ZeroOutputClientCancelPolicy } from '@/types'
import OpenAIImageSizeTiersField from '@/components/account/OpenAIImageSizeTiersField.vue'
import {
  OPENAI_IMAGE_SIZE_TIERS,
  applyOpenAIImageSizeTiersToExtra,
  readOpenAIImageSizeTiers,
  type OpenAIImageSizeTier
} from '@/components/account/openaiImageSizeTiers'
import Toggle from '@/components/common/Toggle.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import ModelWhitelistAutoSyncPanel from '@/components/account/ModelWhitelistAutoSyncPanel.vue'
import UpstreamRateGuardCard from '@/components/account/UpstreamRateGuardCard.vue'
import UpstreamBalanceAlertCard from '@/components/account/UpstreamBalanceAlertCard.vue'
import QuotaLimitCard from '@/components/account/QuotaLimitCard.vue'
import GrokBaseUrlPresets from '@/components/account/GrokBaseUrlPresets.vue'
import CnBaseUrlPresets from '@/components/account/CnBaseUrlPresets.vue'
import HeaderOverrideEditor from '@/components/account/HeaderOverrideEditor.vue'
import OllamaCloudUsageSettings from '@/components/account/OllamaCloudUsageSettings.vue'
import {
  applyAntigravityProjectID,
  applyHeaderOverride,
  applyInterceptWarmup,
  applyPlanType,
  buildPlanTypeOptions,
  readPlanType,
  isCustomGrokBaseUrl,
  isHeaderOverrideCapable,
  splitHeaderOverridesObject,
  validateHeaderOverrideRows,
  cnSupportsNativeResponses,
  defaultCNAdaptiveBaseUrls,
  defaultCNBaseUrl,
  isAdaptiveProtocolPlatform,
  isCNProviderPlatform,
  type AdaptiveProtocolPlatform,
  HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY,
  HEADER_OVERRIDES_CREDENTIAL_KEY,
  type CnAccountMode,
  type CnApiProtocol,
  type CnNativeApiProtocol,
  type CnProviderPlatform,
  type HeaderOverrideRow
} from '@/components/account/credentialsBuilder'
import {
  formatDateTime,
  formatDateTimeToMinute,
  formatDateTimeLocalInput,
  getBrowserTimeZone,
  parseDateTimeLocalInput
} from '@/utils/format'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import { supportsAccountQuota } from '@/utils/accountQuota'
import { getAccountExpiryTimestamp } from '@/components/account/accountExpiry'
import { allSelectedGroupsEnableLongContextPricing } from '@/components/account/longContextBilling'
import { ensureSubmittableAccountConcurrency, type ConcurrencyInputLike } from '@/components/account/accountConcurrency'
import {
  OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY,
  isCustomOpenAIBaseUrl
} from '@/components/account/openaiServiceTierBilling'
import { VERTEX_LOCATION_OPTIONS } from '@/constants/account'
import {
  OPENAI_WS_MODE_CTX_POOL,
  OPENAI_WS_MODE_OFF,
  OPENAI_WS_MODE_PASSTHROUGH,
  OPENAI_WS_MODE_HTTP_BRIDGE,
  isOpenAIWSModeEnabled,
  resolveOpenAIWSModeConcurrencyHintKey,
  type OpenAIWSMode,
  resolveOpenAIWSModeFromExtra
} from '@/utils/openaiWsMode'
import {
  getPresetMappingsByPlatform,
  commonErrorCodes,
  buildModelMappingObject,
  splitModelMappingObject,
  mergeUpstreamIdentityMappings,
  dropMappingsShadowedByWhitelist,
  isValidWildcardPattern
} from '@/composables/useModelWhitelist'
import { getActivePinia } from 'pinia'
import { useOnboardingStore } from '@/stores/onboarding'
import { confirm } from '@/composables/useConfirmation'

// Compact selectable UPageCard (platform / type pickers): selection shows as the primary ring.
const choiceCardUi = { root: 'cursor-pointer text-start hover:bg-elevated/50 focus-visible:outline-2 focus-visible:outline-primary', container: 'p-3 sm:p-3 gap-0 lg:flex', wrapper: 'flex-row items-center gap-3', leading: 'mb-0', leadingIcon: 'size-5 text-muted', title: 'text-sm font-medium', description: 'mt-0.5 text-xs text-muted' }

interface Props {
  show: boolean
  account: Account | null
  proxies?: Proxy[]
  groups: (AdminGroup | (Group & { account_count?: number }))[]
  /**
   * The account editor is mounted before GET /admin/accounts/:id resolves so
   * the dialog opens immediately. While loading, render a skeleton instead of
   * a half-filled form.
   */
  loading?: boolean
  adapter?: AccountFormAdapter
}

const props = withDefaults(defineProps<Props>(), {
  proxies: () => [],
})
const emit = defineEmits<{
  close: []
  updated: [account: Account]
}>()

const defaultAdminAdapter = createAdminAccountFormAdapter()
const activeAdapter = computed<AccountFormAdapter>(() => props.adapter ?? defaultAdminAdapter)
const formCaps = computed(() => resolveAccountFormCapabilities(activeAdapter.value))

const { t } = useI18n()
const appStore = useAppStore()
const browserTimeZone = getBrowserTimeZone()

const selectableGroups = computed(() => {
  const groups = new Map<number, Group>(props.groups.map(group => [group.id, group as Group]))
  const assignedIds = new Set(props.account?.group_ids ?? [])
  for (const group of props.account?.groups ?? []) {
    if (assignedIds.has(group.id) && !groups.has(group.id)) {
      groups.set(group.id, group)
    }
  }
  return Array.from(groups.values())
})

// Spark 影子账号(parent_account_id 非空):代理恒继承母账号,不可独立编辑(外审 B/P1),
// 故隐藏代理选择器。
const isSparkShadow = computed(() => props.account?.parent_account_id != null)

const codexTurnTickets = computed(() => props.account?.codex_turn_tickets ?? [])

function formatCodexTicketRemaining(seconds: number) {
  const total = Math.max(0, Math.floor(seconds || 0))
  const m = Math.floor(total / 60)
  const s = total % 60
  return `${m}m${String(s).padStart(2, '0')}s`
}

const hideAccountLongContextBilling = computed(() => {
  return allSelectedGroupsEnableLongContextPricing(form.group_ids, props.groups as AdminGroup[])
})

const handleOllamaCloudUsageUpdated = (state: OllamaCloudUsageState) => {
  if (props.account) emit('updated', { ...props.account, ollama_cloud_usage: state })
}

// Platform-specific hint for Base URL
const baseUrlHint = computed(() => {
  if (!props.account) return t('admin.accounts.baseUrlHint')
  if (props.account.platform === 'openai') return t('admin.accounts.openai.baseUrlHint')
  if (props.account.platform === 'gemini') return t('admin.accounts.gemini.baseUrlHint')
  if (props.account.platform === 'grok') return ''
  return t('admin.accounts.baseUrlHint')
})

const antigravityPresetMappings = computed(() => getPresetMappingsByPlatform('antigravity'))
const bedrockPresets = computed(() => getPresetMappingsByPlatform('bedrock'))

// Model mapping type
interface ModelMapping {
  from: string
  to: string
}

interface TempUnschedRuleForm {
  error_code: number | null
  keywords: string
  duration_minutes: number | null
  description: string
}

// State
const submitting = ref(false)
const editBaseUrl = ref('https://api.anthropic.com')
const editApiKey = ref('')
const editCloudflareAccountID = ref('')

// ── API Key 明文回读（眼睛 / 复制）──
// 明文只能由后端在 step-up 2FA 有效期内下发；这里不缓存到 store、不写日志。
const stepUp = useStepUp()
const apiKeyVisible = ref(false)
const revealedApiKey = ref('')
const revealingApiKey = ref(false)
const copyingApiKey = ref(false)
const API_KEY_VISIBLE_MS = 60_000
let apiKeyHideTimer: number | null = null

const clearApiKeyHideTimer = () => {
  if (apiKeyHideTimer !== null) {
    window.clearTimeout(apiKeyHideTimer)
    apiKeyHideTimer = null
  }
}

const clearRevealedApiKey = () => {
  const revealed = revealedApiKey.value
  if (revealed && editApiKey.value.trim() === revealed) {
    editApiKey.value = ''
  }
  revealedApiKey.value = ''
}

const resetApiKeyReveal = () => {
  clearApiKeyHideTimer()
  apiKeyVisible.value = false
  clearRevealedApiKey()
  editApiKey.value = ''
  revealingApiKey.value = false
  copyingApiKey.value = false
}

onBeforeUnmount(resetApiKeyReveal)

const canRevealApiKey = computed(() => {
  if (!formCaps.value.allowRevealApiKey || !activeAdapter.value.revealApiKey) return false
  const account = props.account
  if (!account) return false
  if (account.type !== 'apikey' && account.type !== 'cloudflare' && account.type !== 'upstream') return false
  const status = account.credentials_status
  if (status && Object.prototype.hasOwnProperty.call(status, 'has_api_key')) {
    return status.has_api_key === true
  }
  return true
})

const scheduleApiKeyAutoHide = () => {
  clearApiKeyHideTimer()
  apiKeyHideTimer = window.setTimeout(() => {
    apiKeyVisible.value = false
    apiKeyHideTimer = null
    clearRevealedApiKey()
  }, API_KEY_VISIBLE_MS)
}

const fetchRevealedApiKey = async (): Promise<string> => {
  const revealFn = activeAdapter.value.revealApiKey
  if (!props.account || revealingApiKey.value || !formCaps.value.allowRevealApiKey || !revealFn) return ''
  revealingApiKey.value = true
  try {
    const revealed = await stepUp.run(() => revealFn(props.account!.id))
    revealedApiKey.value = revealed.value
    scheduleApiKeyAutoHide()
    return revealed.value
  } catch (error: any) {
    if (isStepUpCancelled(error)) return ''
    appStore.showError(
      isStepUpBlocked(error)
        ? t('admin.accounts.apiKeyRevealBlocked')
        : error?.message || t('admin.accounts.apiKeyRevealFailed')
    )
    return ''
  } finally {
    revealingApiKey.value = false
  }
}

const toggleApiKeyVisibility = async () => {
  if (apiKeyVisible.value) {
    apiKeyVisible.value = false
    clearApiKeyHideTimer()
    clearRevealedApiKey()
    return
  }
  // A value the admin just typed is already in the input; no secret read needed.
  if (editApiKey.value.trim()) {
    apiKeyVisible.value = true
    scheduleApiKeyAutoHide()
    return
  }
  const value = revealedApiKey.value || (await fetchRevealedApiKey())
  if (!value) return
  editApiKey.value = value
  apiKeyVisible.value = true
  scheduleApiKeyAutoHide()
}

const copyApiKey = async () => {
  const typed = editApiKey.value.trim()
  const value = typed || revealedApiKey.value || (await fetchRevealedApiKey())
  if (!value) return
  copyingApiKey.value = true
  try {
    await navigator.clipboard.writeText(value)
    appStore.showSuccess(t('admin.accounts.apiKeyCopied'))
  } catch {
    appStore.showError(t('admin.accounts.apiKeyCopyFailed'))
  } finally {
    copyingApiKey.value = false
  }
}

// A revealed-but-untouched key must not be written back on save.
const hasPendingApiKeyEdit = computed(() => {
  const value = editApiKey.value.trim()
  return Boolean(value) && value !== revealedApiKey.value
})

// ── 国产供应商（Kimi / Zhipu / DeepSeek）account_mode / api_protocol 编辑 ──
// account_mode 决定额度/余额监控路径，api_protocol 决定转发端点与格式；
// 二者均可修正（早期创建的账号可能存错默认值），切换时重置 base_url 预置。
const isCNApiKeyAccount = computed(
  () => props.account?.type === 'apikey' && isCNProviderPlatform(props.account.platform)
)
const copilotSDKEnabled = ref(false)
const geminiUseCustomProtocol = ref(false)
const geminiCacheSettings = ref(readGeminiCacheSettings())
const isGeminiProtocolAccount = computed(
  () => props.account?.platform === 'gemini' && props.account?.type === 'apikey' && geminiUseCustomProtocol.value
)
const isAdaptiveProtocolAccount = computed(() => isCNApiKeyAccount.value || isGeminiProtocolAccount.value)
// CnBaseUrlPresets 的 platform prop 是平台字面量联合类型，模板里不能写
// `as` 断言（其中的 `|` 会被 eslint 误判为 Vue2 filter 语法），经此 computed 传递。
const cnPresetPlatform = computed<CnProviderPlatform>(() => {
  const platform = props.account?.platform
  if (isCNProviderPlatform(platform ?? '')) {
    return platform as CnProviderPlatform
  }
  return 'kimi'
})
const editApiProtocol = ref<CnApiProtocol>('adaptive')
const editAccountMode = ref<CnAccountMode>('payg')
// 智谱团队版 Coding Plan：组织/项目 ID，写入 credentials 供额度探测切换团队端点
const editZhipuOrganization = ref('')
const editZhipuProject = ref('')
const editAdaptiveBaseUrls = ref<Record<CnNativeApiProtocol, string>>({
  chat_completions: '',
  anthropic: '',
  responses: ''
})
// 回填窗口标志：syncFormFromAccount 会同步改写 editAccountMode / editApiProtocol，
// 而 watcher（pre-flush）在同步代码执行完之后才触发——若不抑制，会把刚恢复的
// 存储版 base_url（可能是用户自定义/中转地址）覆盖为官方预设并在下次保存时持久化。
// nextTick 后解除，此后用户主动切换模式/协议仍正常联动重置。
const syncingForm = ref(false)
const cnAccountModeOptions = computed<Array<{ value: CnAccountMode; labelKey: 'payg' | 'coding' }>>(
  () => {
    // DeepSeek 无 coding 套餐（与创建弹窗一致），仅保留按量付费。
    if (props.account?.platform === 'deepseek') {
      return [{ value: 'payg', labelKey: 'payg' }]
    }
    return [
      { value: 'payg', labelKey: 'payg' },
      { value: 'coding', labelKey: 'coding' }
    ]
  }
)
const cnProtocolOptions = computed<Array<{ value: CnApiProtocol; labelKey: string }>>(() => {
  const opts: Array<{ value: CnApiProtocol; labelKey: string }> = [
    { value: 'adaptive', labelKey: 'adaptive' },
    { value: 'chat_completions', labelKey: 'chatCompletions' },
    { value: 'anthropic', labelKey: 'anthropic' }
  ]
  if (cnSupportsNativeResponses(props.account?.platform ?? '')) {
    opts.push({ value: 'responses', labelKey: 'responses' })
  }
  return opts
})
const editAdaptiveProtocolOptions = computed<Array<{ value: CnNativeApiProtocol; labelKey: string }>>(() => {
  const opts: Array<{ value: CnNativeApiProtocol; labelKey: string }> = [
    { value: 'chat_completions', labelKey: 'chatCompletions' },
    { value: 'anthropic', labelKey: 'anthropic' }
  ]
  if (cnSupportsNativeResponses(props.account?.platform ?? '')) opts.push({ value: 'responses', labelKey: 'responses' })
  return opts
})
watch(geminiUseCustomProtocol, (enabled) => {
  if (!props.account || props.account.platform !== 'gemini' || props.account.type !== 'apikey' || syncingForm.value) return
  if (enabled) {
    editApiProtocol.value = 'adaptive'
    const defaults = defaultCNAdaptiveBaseUrls('gemini', 'payg')
    for (const item of editAdaptiveProtocolOptions.value) {
      if (!editAdaptiveBaseUrls.value[item.value]) editAdaptiveBaseUrls.value[item.value] = defaults[item.value]
    }
    editBaseUrl.value = editAdaptiveBaseUrls.value.chat_completions || editAdaptiveBaseUrls.value.responses || 'https://your-upstream/v1'
    return
  }
  editBaseUrl.value = 'https://generativelanguage.googleapis.com'
})
watch(editApiProtocol, (protocol, previousProtocol) => {
  if (!isAdaptiveProtocolAccount.value || syncingForm.value) return
  if (protocol === 'adaptive') {
    const defaults = defaultCNAdaptiveBaseUrls(cnPresetPlatform.value, editAccountMode.value)
    for (const item of editAdaptiveProtocolOptions.value) {
      if (!editAdaptiveBaseUrls.value[item.value]) editAdaptiveBaseUrls.value[item.value] = defaults[item.value]
    }
    if (previousProtocol !== 'adaptive' && editBaseUrl.value.trim()) {
      editAdaptiveBaseUrls.value[previousProtocol] = editBaseUrl.value.trim()
    }
    editBaseUrl.value = editAdaptiveBaseUrls.value.chat_completions
    return
  }
  if (previousProtocol === 'adaptive') {
    editBaseUrl.value = editAdaptiveBaseUrls.value[protocol] ||
      defaultCNBaseUrl(props.account!.platform, editAccountMode.value, protocol)
    return
  }
  editBaseUrl.value = defaultCNBaseUrl(props.account!.platform, editAccountMode.value, protocol)
})
watch(editAccountMode, (mode, previousMode) => {
  if (!isCNApiKeyAccount.value || syncingForm.value) return
  // deepseek 无 coding 套餐：防御性回退（UI 已隐藏该选项）。
  const effectiveMode = props.account!.platform === 'deepseek' && mode === 'coding' ? 'payg' : mode
  if (effectiveMode !== mode) {
    editAccountMode.value = effectiveMode
    return
  }
  if (editApiProtocol.value === 'adaptive') {
    const previousDefaults = defaultCNAdaptiveBaseUrls(cnPresetPlatform.value, previousMode)
    const nextDefaults = defaultCNAdaptiveBaseUrls(cnPresetPlatform.value, mode)
    for (const item of editAdaptiveProtocolOptions.value) {
      if (!editAdaptiveBaseUrls.value[item.value] || editAdaptiveBaseUrls.value[item.value] === previousDefaults[item.value]) {
        editAdaptiveBaseUrls.value[item.value] = nextDefaults[item.value]
      }
    }
    editBaseUrl.value = editAdaptiveBaseUrls.value.chat_completions
    return
  }
  editBaseUrl.value = defaultCNBaseUrl(props.account!.platform, mode, editApiProtocol.value)
})
const cnProtocolDescKey = computed(
  () => cnProtocolOptions.value.find(o => o.value === editApiProtocol.value)?.labelKey ?? 'chatCompletions'
)
// 点击预设端点：回填 base url 与对应模式/协议。
function onCnPresetSelect(preset: { mode: CnAccountMode; protocol: CnApiProtocol; url: string }) {
  editAccountMode.value = preset.mode
  editApiProtocol.value = preset.protocol
  editBaseUrl.value = preset.url
}
// Bedrock credentials
const editBedrockAccessKeyId = ref('')
const editBedrockSecretAccessKey = ref('')
const editBedrockSessionToken = ref('')
const editBedrockRegion = ref('')
const editBedrockForceGlobal = ref(false)
const editBedrockApiKeyValue = ref('')
const editVertexProjectId = ref('')
const editVertexClientEmail = ref('')
const editVertexLocation = ref('us-central1')
const isBedrockAPIKeyMode = computed(() =>
  props.account?.type === 'bedrock' &&
  (props.account?.credentials as Record<string, unknown>)?.auth_mode === 'apikey'
)
const modelMappings = ref<ModelMapping[]>([])
const openAICompactModelMappings = ref<ModelMapping[]>([])
const modelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const allowedModels = ref<string[]>([])
const modelAutoSyncEnabled = ref(true)
const modelAutoSyncIntervalHours = ref<number | null>(null)
const initialModelAutoSyncEnabled = ref(true)
const initialModelAutoSyncIntervalHours = ref<number | null>(null)
const persistedModelAutoSyncEnabled = ref(true)
const modelAutoSyncState = computed<ModelWhitelistAutoSyncState | null>(() => {
  const raw = (props.account?.extra as Record<string, unknown> | undefined)?.model_whitelist_auto_sync_state
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw as ModelWhitelistAutoSyncState) : null
})
const handleModelAutoSyncCompleted = (result: ModelWhitelistAutoSyncRunResult) => {
  if (props.account?.id !== result.account_id) return
  if (result.applied && Array.isArray(result.models) && result.models.length > 0) {
    allowedModels.value = [...result.models]
    modelRestrictionMode.value = 'whitelist'
  }
}

const defaultUpstreamRateGuardConfig = (): UpstreamRateGuardConfig => ({
  enabled: false,
  mode: 'selling_price',
  max_rate_multiplier: null,
  auto_resume: true
})
const upstreamRateGuardConfig = ref<UpstreamRateGuardConfig>(defaultUpstreamRateGuardConfig())
const initialHadUpstreamRateGuard = ref(false)
const upstreamRateGuardPause = computed<UpstreamRateGuardPause | null>(() => {
  if (props.account?.schedulable !== false) return null
  const raw = (props.account?.extra as Record<string, unknown> | undefined)?.upstream_rate_guard_pause
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw as UpstreamRateGuardPause) : null
})

const defaultUpstreamBalanceAlertConfig = (): UpstreamBalanceAlertConfig => ({
  enabled: false,
  threshold: null,
  cooldown_minutes: 60,
  notify_email: true,
  notify_bark: true,
  custom_emails: [],
  auto_pause_enabled: false,
  auto_pause_threshold: null,
  auto_pause_confirm_count: 2,
  auto_resume_enabled: false
})
const upstreamBalanceAlertConfig = ref<UpstreamBalanceAlertConfig>(defaultUpstreamBalanceAlertConfig())
const initialHadUpstreamBalanceAlert = ref(false)
const upstreamBalanceAlertState = computed<UpstreamBalanceAlertState | null>(() => {
  const raw = (props.account?.extra as Record<string, unknown> | undefined)?.upstream_balance_alert_state
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw as UpstreamBalanceAlertState) : null
})
const upstreamBalancePause = computed<UpstreamBalancePause | null>(() => {
  const raw = (props.account?.extra as Record<string, unknown> | undefined)?.upstream_balance_pause
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw as UpstreamBalancePause) : null
})
const upstreamBalanceAlertUnit = computed<string | undefined>(() => {
  const probe = (props.account?.extra as Record<string, unknown> | undefined)?.upstream_billing_probe as
    | { balance?: { data?: { unit?: unknown } } }
    | undefined
  const raw = probe?.balance?.data?.unit
  return typeof raw === 'string' && raw.trim() ? raw.trim() : undefined
})
const upstreamRateGuardSellingPreview = computed<{ minRate: number; groupName: string } | null>(() => {
  const selectedIds = new Set(form.group_ids)
  let best: { minRate: number; groupName: string } | null = null
  for (const group of selectableGroups.value) {
    if (!selectedIds.has(group.id) || group.status !== 'active') continue
    const rate = typeof group.rate_multiplier === 'number' && Number.isFinite(group.rate_multiplier) ? group.rate_multiplier : null
    if (rate === null || rate < 0) continue
    if (!best || rate < best.minRate) {
      best = { minRate: rate, groupName: group.name }
    }
  }
  return best
})
const DEFAULT_POOL_MODE_RETRY_COUNT = 3
const MAX_POOL_MODE_RETRY_COUNT = 10
const DEFAULT_POOL_MODE_RETRY_STATUS_CODES = [401, 403, 429]
const GROK_CLIENT_TOOL_CACHE_EXTRA_KEY = 'grok_client_tool_cache_enabled'
const poolModeEnabled = ref(false)
const poolModeRetryCount = ref(DEFAULT_POOL_MODE_RETRY_COUNT)
const poolModeRetryStatusCodesInput = ref('')

function parsePoolModeRetryStatusCodes(input: string): number[] {
  if (!input || !input.trim()) return []
  const seen = new Set<number>()
  const out: number[] = []
  for (const token of input.split(/[,\s]+/)) {
    const trimmed = token.trim()
    if (!trimmed) continue
    const n = Number(trimmed)
    if (!Number.isFinite(n) || !Number.isInteger(n)) continue
    if (n < 100 || n > 599) continue
    if (seen.has(n)) continue
    seen.add(n)
    out.push(n)
  }
  return out.sort((a, b) => a - b)
}

function formatPoolModeRetryStatusCodes(value: unknown): string {
  if (!Array.isArray(value)) return ''
  const out: number[] = []
  const seen = new Set<number>()
  for (const v of value) {
    const n = typeof v === 'string' ? Number(v.trim()) : Number(v)
    if (!Number.isFinite(n) || !Number.isInteger(n)) continue
    if (n < 100 || n > 599) continue
    if (seen.has(n)) continue
    seen.add(n)
    out.push(n)
  }
  return out.sort((a, b) => a - b).join(', ')
}
const customErrorCodesEnabled = ref(false)
const selectedErrorCodes = ref<number[]>([])
const customErrorCodeInput = ref<number | null>(null)
const headerOverrideEnabled = ref(false)
const headerOverrideRows = ref<HeaderOverrideRow[]>([])

// 身份上报变量仅 api_key 账号可用：OAuth 订阅上游不能收到网关用户身份
const headerOverrideAllowVariables = computed(() => props.account?.type === 'apikey')
const headerOverrideCapable = computed(
  () => !!props.account && isHeaderOverrideCapable(props.account.platform, props.account.type)
)

// Grok OAuth 自定义上游地址（仅转发端点；OAuth 授权/令牌刷新不受影响）
const grokOAuthCustomBaseUrlEnabled = ref(false)
const grokOAuthBaseUrl = ref('')
// Grok Free OAuth accounts use client-tool prompt caching by default. Keep an
// explicit false in the account extra as the opt-out signal.
const grokClientToolCacheEnabled = ref(true)
const isGrokOAuthAccount = computed(
  () => props.account?.platform === 'grok' && props.account?.type === 'oauth'
)
const grokMediaEligibilityMode = ref<GrokMediaEligibilityMode>('auto')
const grokMediaEligibilityInitialMode = ref<GrokMediaEligibilityMode>('auto')
const grokMediaEligibilityState = ref<GrokMediaEligibilityState | null>(null)
const grokMediaEligibilityLoading = ref(false)
const grokMediaEligibilityError = ref('')
let grokMediaEligibilityRequestVersion = 0

const modeFromGrokMediaExtra = (extra: Record<string, unknown> | undefined): GrokMediaEligibilityMode => {
  if (extra?.grok_media_eligible === true) return 'enabled'
  if (extra?.grok_media_eligible === false) return 'disabled'
  return 'auto'
}

const loadGrokMediaEligibility = async (accountID: number): Promise<GrokMediaEligibilityState | null> => {
  const fetcher = activeAdapter.value.getGrokMediaEligibility
  if (!formCaps.value.allowGrokMediaEligibility || !isGrokOAuthAccount.value || typeof fetcher !== 'function') {
    return null
  }
  const requestVersion = ++grokMediaEligibilityRequestVersion
  grokMediaEligibilityLoading.value = true
  grokMediaEligibilityError.value = ''
  try {
    const state = await fetcher(accountID)
    if (requestVersion !== grokMediaEligibilityRequestVersion) return null
    grokMediaEligibilityState.value = state
    grokMediaEligibilityMode.value = state.mode
    grokMediaEligibilityInitialMode.value = state.mode
    return state
  } catch (error: any) {
    if (requestVersion !== grokMediaEligibilityRequestVersion) return null
    grokMediaEligibilityError.value = error?.message || t('admin.accounts.grokMediaEligibility.loadFailed')
    return null
  } finally {
    if (requestVersion === grokMediaEligibilityRequestVersion) {
      grokMediaEligibilityLoading.value = false
    }
  }
}

const interceptWarmupRequests = ref(false)
const autoPauseOnExpired = ref(false)
const autoPause5hThreshold = ref<number | null>(null)
const autoPause7dThreshold = ref<number | null>(null)
const autoPause5hDisabled = ref(false)
const autoPause7dDisabled = ref(false)
const autoResetCreditEnabled = ref(false)
const autoResetCredit5hEnabled = ref(true)
const autoResetCredit7dEnabled = ref(true)
const autoResetCredit5hThreshold = ref(100)
const autoResetCredit7dThreshold = ref(100)
const autoResetCreditExpiryEnabled = ref(false)
const autoResetCreditExpiryValue = ref(1)
const autoResetCreditExpiryUnit = ref(60)
const autoResetCreditExpiryUnitOptions = computed(() => [
  { value: 1, label: t('admin.accounts.autoResetCredit.minutes') },
  { value: 60, label: t('admin.accounts.autoResetCredit.hours') },
  { value: 1440, label: t('admin.accounts.autoResetCredit.days') }
])
const autoResetCreditExpiryMinutes = computed(() => autoResetCreditExpiryValue.value * autoResetCreditExpiryUnit.value)
const validAutoResetThreshold = (value: number) => Number.isFinite(value) && value >= 0.1 && value <= 100
const validAutoResetExpiry = () =>
  Number.isInteger(autoResetCreditExpiryValue.value) &&
  [1, 60, 1440].includes(autoResetCreditExpiryUnit.value) &&
  autoResetCreditExpiryMinutes.value >= 1 &&
  autoResetCreditExpiryMinutes.value <= 525600
const autoResetCreditPreviewNow = ref(Date.now())
const { pause: pauseAutoResetPreview, resume: resumeAutoResetPreview } = useIntervalFn(
  () => {
    autoResetCreditPreviewNow.value = Date.now()
  },
  60_000,
  { immediate: false }
)
watch(
  () => props.show && autoResetCreditEnabled.value && autoResetCreditExpiryEnabled.value,
  (visible) => {
    autoResetCreditPreviewNow.value = Date.now()
    if (visible) resumeAutoResetPreview()
    else pauseAutoResetPreview()
  },
  { immediate: true }
)
const autoResetCreditExpiryPreview = computed(() => {
  if (!validAutoResetExpiry()) return null
  const snapshot = props.account?.extra?.codex_reset_credit_snapshot
  const available = snapshot?.available_count
  if (
    available == null ||
    !Number.isInteger(available) ||
    available <= 0 ||
    !Array.isArray(snapshot?.credits) ||
    snapshot.credits.length < available
  ) {
    return null
  }
  let earliest = Infinity
  for (const credit of snapshot.credits) {
    const raw = credit?.expires_at
    // Incomplete card details cannot predict the backend's safe consumption decision.
    if (
      typeof raw !== 'string' ||
      !/^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(raw)
    ) {
      return null
    }
    const expiresAt = Date.parse(raw)
    if (!Number.isFinite(expiresAt) || new Date(raw.slice(0, 10)).toISOString().slice(0, 10) !== raw.slice(0, 10)) {
      return null
    }
    if (expiresAt > autoResetCreditPreviewNow.value) earliest = Math.min(earliest, expiresAt)
  }
  if (!Number.isFinite(earliest)) return null
  return {
    expiresAt: new Date(earliest),
    triggerAt: new Date(earliest - autoResetCreditExpiryMinutes.value * 60_000)
  }
})
const autoResetCreditSummary = computed(() => {
  if (!autoResetCreditEnabled.value) return ''
  const parts: string[] = []
  if (autoResetCredit5hEnabled.value) {
    parts.push(`${t('admin.accounts.autoResetCredit.threshold5h')} ${autoResetCredit5hThreshold.value}%`)
  }
  if (autoResetCredit7dEnabled.value) {
    parts.push(`${t('admin.accounts.autoResetCredit.threshold7d')} ${autoResetCredit7dThreshold.value}%`)
  }
  if (autoResetCreditExpiryEnabled.value) {
    parts.push(t('admin.accounts.autoResetCredit.expiryTrigger'))
  }
  return parts.join(' · ')
})
const upstreamBillingAutoProbeEnabled = ref(false)
const upstreamBillingRateSyncEnabled = ref(false)
const mixedScheduling = ref(false) // For antigravity accounts: enable mixed scheduling
// 上游ID：直接上游声明请求标识的响应头名，留空不记录。
const upstreamRequestIdHeader = ref('')
const readUpstreamRequestIdHeader = (extra: unknown): string => {
  const value = (extra as Record<string, unknown> | undefined)?.upstream_request_id_header
  return typeof value === 'string' ? value : ''
}
const zeroOutputClientCancelPolicy = ref<ZeroOutputClientCancelPolicy>('')
const relayKeepaliveEvents = ref<string[]>([])
const upstreamVendorFingerprint = ref('')
const readZeroOutputClientCancelPolicy = (extra: unknown): ZeroOutputClientCancelPolicy =>
  normalizeZeroOutputClientCancelPolicy((extra as Record<string, unknown> | undefined)?.zero_output_client_cancel_policy)
const readRelayKeepaliveEvents = (extra: unknown): string[] =>
  normalizeRelayKeepaliveEvents((extra as Record<string, unknown> | undefined)?.relay_keepalive_events)
const readUpstreamVendorFingerprint = (extra: unknown): string =>
  normalizeVendorFingerprint((extra as Record<string, unknown> | undefined)?.upstream_vendor_fingerprint)
const allowOverages = ref(false) // For antigravity accounts: enable AI Credits overages
const antigravityProjectId = ref('')
const antigravityModelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const antigravityWhitelistModels = ref<string[]>([])
const antigravityModelMappings = ref<ModelMapping[]>([])
const modelMappingFromKeys = computed(() =>
  modelMappings.value.map((mapping) => mapping.from).filter(Boolean)
)
const antigravityMappingFromKeys = computed(() =>
  antigravityModelMappings.value.map((mapping) => mapping.from).filter(Boolean)
)
const tempUnschedEnabled = ref(false)
const accountSchedulingThresholdOverrideEnabled = ref(false)
const accountSchedulingThresholdOverrideValue = ref(100)
const ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY = 'account_scheduling_threshold'
const supportsAccountSchedulingThresholdOverride = computed(() =>
  supportsAccountSchedulingThresholdOverridePlatform(props.account?.platform)
)
const tempUnschedRules = ref<TempUnschedRuleForm[]>([])
const getModelMappingKey = createStableObjectKeyResolver<ModelMapping>('edit-model-mapping')
const getOpenAICompactModelMappingKey = createStableObjectKeyResolver<ModelMapping>('edit-openai-compact-model-mapping')
const getAntigravityModelMappingKey = createStableObjectKeyResolver<ModelMapping>('edit-antigravity-model-mapping')
const getTempUnschedRuleKey = createStableObjectKeyResolver<TempUnschedRuleForm>('edit-temp-unsched-rule')

const showMixedChannelWarning = ref(false)
const mixedChannelWarningDetails = ref<{ groupName: string; currentPlatform: string; otherPlatform: string } | null>(
  null
)
const mixedChannelWarningRawMessage = ref('')
const mixedChannelWarningAction = ref<(() => Promise<void>) | null>(null)
const antigravityMixedChannelConfirmed = ref(false)

// Quota control state (Anthropic OAuth/SetupToken only)
const windowCostEnabled = ref(false)
const windowCostLimit = ref<number | null>(null)
const windowCostStickyReserve = ref<number | null>(null)
const sessionLimitEnabled = ref(false)
const maxSessions = ref<number | null>(null)
const sessionIdleTimeout = ref<number | null>(null)
const rpmLimitEnabled = ref(false)
const baseRpm = ref<number | null>(null)
const rpmStrategy = ref<'tiered' | 'sticky_exempt'>('tiered')
const rpmStickyBuffer = ref<number | null>(null)
const userMsgQueueMode = ref('')
const umqModeOptions = computed(() => [
  { value: '', label: t('admin.accounts.quotaControl.rpmLimit.umqModeOff') },
  { value: 'throttle', label: t('admin.accounts.quotaControl.rpmLimit.umqModeThrottle') },
  { value: 'serialize', label: t('admin.accounts.quotaControl.rpmLimit.umqModeSerialize') },
])
const tlsFingerprintEnabled = ref(false)
const tlsFingerprintProfileId = ref<number | null>(null)
const tlsFingerprintProfiles = ref<{ id: number; name: string }[]>([])
const sessionIdMaskingEnabled = ref(false)
const cacheTTLOverrideEnabled = ref(false)
const cacheTTLOverrideTarget = ref<string>('5m')
const customBaseUrlEnabled = ref(false)
const customBaseUrl = ref('')

// OpenAI 自动透传开关（OAuth/API Key）
const openaiPassthroughEnabled = ref(false)
// OpenAI Codex namespace 工具摊平兼容开关（仅 OAuth），缺省关闭即原样保留
const openaiFlattenNamespacesEnabled = ref(false)
const openAILongContextBillingEnabled = ref(false)
const openAIIgnoreDefaultServiceTierDowngradeEnabled = ref(false)
watch(editBaseUrl, () => {
  openAIIgnoreDefaultServiceTierDowngradeEnabled.value = false
}, { flush: 'sync' })
const ignoreDefaultTierDowngrade = computed<boolean>(() =>
  isCustomOpenAIBaseUrl(editBaseUrl.value) && openAIIgnoreDefaultServiceTierDowngradeEnabled.value
)
const showOpenAIIgnoreDefaultServiceTierDowngradeHint = computed(
  () =>
    props.account?.platform === 'openai' &&
    props.account?.type === 'apikey' &&
    !ignoreDefaultTierDowngrade.value &&
    isCustomOpenAIBaseUrl(editBaseUrl.value)
)
const concurrencyInputEl = ref<ConcurrencyInputLike>(null)
// OpenAI 订阅档位（Plus / Pro 20x / Pro 5x / Business Standard / Business Premium / Free）手动覆盖值,
// 存于 credentials.plan_type;'' 表示清空/自动识别
const editPlanType = ref<string>('')
const openAICompactMode = ref<OpenAICompactMode>('auto')
const openAIResponsesMode = ref<OpenAIResponsesMode>('auto')
// Images 非流式响应缺 b64_json 时由网关下载 url 回填（仅 OpenAI API Key）。
const openAIImagesUrlToB64JsonEnabled = ref(false)
// 生图尺寸档位：限制本账号承接的 1K/2K/4K 请求，全选即不限。
const openAIImageSizeTiers = ref<OpenAIImageSizeTier[]>([...OPENAI_IMAGE_SIZE_TIERS])
const openAIEndpointCapabilities = ref<OpenAIEndpointCapability[]>(['chat_completions', 'embeddings'])
const openaiOAuthResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_OFF)
const openaiAPIKeyResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_OFF)
const codexCLIOnlyEnabled = ref(false)
const codexCLIOnlyAppServerEnabled = ref(false)
type CodexFingerprintMode = 'off' | 'device' | 'session' | 'full'
const codexFingerprintMode = ref<CodexFingerprintMode>('off')
type CodexImageToolMode = 'inherit' | 'enabled' | 'disabled' | 'block'
const codexImageToolMode = ref<CodexImageToolMode>('inherit')
type AnthropicAPIKeyAuthScheme = 'x_api_key' | 'authorization_bearer'
const anthropicPassthroughEnabled = ref(false)
const anthropicAPIKeyAuthScheme = ref<AnthropicAPIKeyAuthScheme>('x_api_key')
const webSearchEmulationMode = ref('default')
const webSearchGlobalEnabled = ref(false)
const {
  globalEnabled: quotaNotifyGlobalEnabled,
  state: quotaNotifyState,
  loadGlobalState: loadQuotaNotifyGlobal,
  loadFromExtra: loadQuotaNotifyFromExtra,
  writeToExtra: writeQuotaNotifyToExtra,
  reset: resetQuotaNotify,
} = useQuotaNotifyState()

// Load global feature states once (gated by adapter capabilities so subsite never calls /admin/settings/*)
if (formCaps.value.allowWebSearchEmulation && activeAdapter.value.getWebSearchEmulationEnabled) {
  activeAdapter.value
    .getWebSearchEmulationEnabled()
    .then(enabled => {
      webSearchGlobalEnabled.value = enabled === true
    })
    .catch(() => { webSearchGlobalEnabled.value = false })
}

if (formCaps.value.allowQuotaNotify && activeAdapter.value.getQuotaNotifyGlobalEnabled) {
  loadQuotaNotifyGlobal(activeAdapter.value.getQuotaNotifyGlobalEnabled)
}
const editQuotaLimit = ref<number | null>(null)
const editQuotaDailyLimit = ref<number | null>(null)
const editQuotaWeeklyLimit = ref<number | null>(null)
const editDailyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editDailyResetHour = ref<number | null>(null)
const editWeeklyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editWeeklyResetDay = ref<number | null>(null)
const editWeeklyResetHour = ref<number | null>(null)
const editResetTimezone = ref<string | null>(null)
const codexFingerprintModeOptions = computed(() => [
  { value: 'off' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintOff') },
  { value: 'device' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintDevice') },
  { value: 'session' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintSession') },
  { value: 'full' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintFull') },
])

const openAIWSModeOptions = computed(() => [
  { value: OPENAI_WS_MODE_OFF, label: t('admin.accounts.openai.wsModeOff') },
  { value: OPENAI_WS_MODE_CTX_POOL, label: t('admin.accounts.openai.wsModeCtxPool') },
  { value: OPENAI_WS_MODE_PASSTHROUGH, label: t('admin.accounts.openai.wsModePassthrough') },
  { value: OPENAI_WS_MODE_HTTP_BRIDGE, label: t('admin.accounts.openai.wsModeHttpBridge') }
])
const openaiResponsesWebSocketV2Mode = computed({
  get: () => {
    if (props.account?.type === 'apikey') {
      return openaiAPIKeyResponsesWebSocketV2Mode.value
    }
    return openaiOAuthResponsesWebSocketV2Mode.value
  },
  set: (mode: OpenAIWSMode) => {
    if (props.account?.type === 'apikey') {
      openaiAPIKeyResponsesWebSocketV2Mode.value = mode
      return
    }
    openaiOAuthResponsesWebSocketV2Mode.value = mode
  }
})
const openAIWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiResponsesWebSocketV2Mode.value)
)
const codexImageToolOptions = computed<Array<{
  value: CodexImageToolMode
  label: string
  description: string
}>>(() => [
  {
    value: 'inherit',
    label: t('admin.accounts.openai.codexImageToolInherit'),
    description: t('admin.accounts.openai.codexImageToolInheritDesc'),
  },
  {
    value: 'enabled',
    label: t('admin.accounts.openai.codexImageToolEnabled'),
    description: t('admin.accounts.openai.codexImageToolEnabledDesc'),
  },
  {
    value: 'disabled',
    label: t('admin.accounts.openai.codexImageToolDisabled'),
    description: t('admin.accounts.openai.codexImageToolDisabledDesc'),
  },
  {
    value: 'block',
    label: t('admin.accounts.openai.codexImageToolBlock'),
    description: t('admin.accounts.openai.codexImageToolBlockDesc'),
  }
])
const codexImageToolBadgeLabel = computed(() => {
  switch (codexImageToolMode.value) {
    case 'enabled':
      return t('admin.accounts.openai.codexImageToolBadgeEnabled')
    case 'disabled':
      return t('admin.accounts.openai.codexImageToolBadgeDisabled')
    case 'block':
      return t('admin.accounts.openai.codexImageToolBadgeBlock')
    default:
      return t('admin.accounts.openai.codexImageToolBadgeInherit')
  }
})
const codexImageToolBadgeColor = computed(() => {
  switch (codexImageToolMode.value) {
    case 'enabled':
      return 'success' as const
    case 'disabled':
      return 'warning' as const
    case 'block':
      return 'error' as const
    default:
      return 'neutral' as const
  }
})
const openAICompactModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.compactModeAuto') },
  { value: 'force_on', label: t('admin.accounts.openai.compactModeForceOn') },
  { value: 'force_off', label: t('admin.accounts.openai.compactModeForceOff') }
])
// OpenAI 订阅档位手动覆盖选项(清空 + Plus/Pro/Free;别名/自定义值友好显示且保留 canonical)
const planTypeOptions = computed(() =>
  buildPlanTypeOptions(editPlanType.value, t('admin.accounts.openai.planTypeClear'))
)
const openAIResponsesModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.responsesModeAuto') },
  { value: 'force_responses', label: t('admin.accounts.openai.responsesModeForceResponses') },
  { value: 'force_chat_completions', label: t('admin.accounts.openai.responsesModeForceChatCompletions') }
])
const openAITextEndpointCapabilityLabel = computed(() => {
  if (openAIResponsesMode.value === 'force_responses') {
    return t('admin.accounts.openai.capabilityResponses')
  }
  if (openAIResponsesMode.value === 'force_chat_completions') {
    return t('admin.accounts.openai.capabilityChatCompletions')
  }
  const extra = props.account?.extra as Record<string, unknown> | undefined
  if (extra?.openai_responses_supported === true) {
    return t('admin.accounts.openai.capabilityResponsesAuto')
  }
  if (extra?.openai_responses_supported === false) {
    return t('admin.accounts.openai.capabilityChatCompletionsAuto')
  }
  return t('admin.accounts.openai.capabilityTextAuto')
})
const openAIEndpointCapabilityOptions = computed<{ value: OpenAIEndpointCapability; label: string }[]>(() => [
  { value: 'chat_completions', label: openAITextEndpointCapabilityLabel.value },
  { value: 'embeddings', label: t('admin.accounts.openai.capabilityEmbeddings') },
  { value: 'seedance', label: 'Seedance / Ark video' }
])
const openAITextGenerationCapabilityEnabled = computed(() =>
  openAIEndpointCapabilities.value.includes('chat_completions')
)

const normalizeOpenAIEndpointCapabilities = (values: OpenAIEndpointCapability[]): OpenAIEndpointCapability[] => {
  const allowed: OpenAIEndpointCapability[] = ['chat_completions', 'embeddings', 'seedance']
  const selected = allowed.filter((value) => values.includes(value))
  return selected.length > 0 ? selected : ['chat_completions', 'embeddings']
}

const readOpenAIEndpointCapabilities = (credentials?: Record<string, unknown>): OpenAIEndpointCapability[] => {
  const raw = credentials?.openai_capabilities
  if (Array.isArray(raw)) {
    return normalizeOpenAIEndpointCapabilities(
      raw.filter((value): value is OpenAIEndpointCapability =>
        value === 'chat_completions' || value === 'embeddings'
      )
    )
  }
  if (raw !== null && typeof raw === 'object') {
    const capabilityMap = raw as Record<string, unknown>
    return normalizeOpenAIEndpointCapabilities(
      openAIEndpointCapabilityOptions.value
        .map((option) => option.value)
        .filter((value) => capabilityMap[value] === true)
    )
  }
  return ['chat_completions', 'embeddings']
}

const toggleOpenAIEndpointCapability = (capability: OpenAIEndpointCapability, event?: Event) => {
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

const applyOpenAIEndpointCapabilities = (credentials: Record<string, unknown>) => {
  const capabilities = normalizeOpenAIEndpointCapabilities(openAIEndpointCapabilities.value)
  if (capabilities.length === 2) {
    delete credentials.openai_capabilities
    return
  }
  credentials.openai_capabilities = capabilities
}
const normalizeOpenAIResponsesMode = (mode: unknown): OpenAIResponsesMode => {
  if (mode === 'force_responses' || mode === 'force_chat_completions') {
    return mode
  }
  return 'auto'
}
const isOpenAIModelRestrictionDisabled = computed(() =>
  props.account?.platform === 'openai' && openaiPassthroughEnabled.value
)
const openAIResponsesStatusKey = computed(() => {
  if (openAIResponsesMode.value === 'force_responses') {
    return 'admin.accounts.openai.responsesStatusForcedResponses'
  }
  if (openAIResponsesMode.value === 'force_chat_completions') {
    return 'admin.accounts.openai.responsesStatusForcedChatCompletions'
  }
  const extra = props.account?.extra as Record<string, unknown> | undefined
  if (extra?.openai_responses_supported === true) {
    return 'admin.accounts.openai.responsesStatusAutoSupported'
  }
  if (extra?.openai_responses_supported === false) {
    return 'admin.accounts.openai.responsesStatusAutoUnsupported'
  }
  return 'admin.accounts.openai.responsesStatusAutoUnknown'
})
const openAICompactStatusKey = computed(() => {
  const extra = props.account?.extra as Record<string, unknown> | undefined
  if (!props.account || props.account.platform !== 'openai') return ''
  const mode = typeof extra?.openai_compact_mode === 'string' ? extra.openai_compact_mode : 'auto'
  if (mode === 'force_on') return 'admin.accounts.openai.compactSupported'
  if (mode === 'force_off') return 'admin.accounts.openai.compactUnsupported'
  if (typeof extra?.openai_compact_supported === 'boolean') {
    return extra.openai_compact_supported
      ? 'admin.accounts.openai.compactSupported'
      : 'admin.accounts.openai.compactUnsupported'
  }
  return 'admin.accounts.openai.compactAuto'
})

// Computed: current preset mappings based on platform
const presetMappings = computed(() => getPresetMappingsByPlatform(props.account?.platform || 'anthropic'))
const tempUnschedPresets = computed(() => [
  {
    label: t('admin.accounts.tempUnschedulable.presets.overloadLabel'),
    rule: {
      error_code: 529,
      keywords: 'overloaded, too many',
      duration_minutes: 60,
      description: t('admin.accounts.tempUnschedulable.presets.overloadDesc')
    }
  },
  {
    label: t('admin.accounts.tempUnschedulable.presets.rateLimitLabel'),
    rule: {
      error_code: 429,
      keywords: 'rate limit, too many requests',
      duration_minutes: 10,
      description: t('admin.accounts.tempUnschedulable.presets.rateLimitDesc')
    }
  },
  {
    label: t('admin.accounts.tempUnschedulable.presets.unavailableLabel'),
    rule: {
      error_code: 503,
      keywords: 'unavailable, maintenance',
      duration_minutes: 30,
      description: t('admin.accounts.tempUnschedulable.presets.unavailableDesc')
    }
  }
])

// Computed: default base URL based on platform
const defaultBaseUrl = computed(() => {
  if (props.account?.platform === 'openai') return 'https://api.openai.com'
  if (props.account?.platform === 'gemini') return 'https://generativelanguage.googleapis.com'
  if (props.account?.platform === 'grok') return 'https://api.x.ai/v1'
  // CN 供应商：按当前模式/协议回落到官方预设（清空输入框提交时使用），
  // 不能落到 anthropic 默认值（会被当 CC base 拼出错误端点）。
  if (
    props.account?.platform === 'kimi' ||
    props.account?.platform === 'zhipu' ||
    props.account?.platform === 'deepseek'
  ) {
    return defaultCNBaseUrl(props.account.platform, editAccountMode.value, editApiProtocol.value)
  }
  return 'https://api.anthropic.com'
})

const resolveEditSyncEndpointConfig = (): {
  base_url?: string
  api_protocol?: string
  api_base_urls?: Record<string, string>
  account_mode?: string
} => {
  const acc = props.account
  if (!acc) return { base_url: undefined }
  if (isAdaptiveProtocolAccount.value && isAdaptiveProtocolPlatform(acc.platform)) {
    if (editApiProtocol.value === 'adaptive') {
      const defaults = defaultCNAdaptiveBaseUrls(acc.platform, editAccountMode.value)
      const protocolBaseUrls: Record<string, string> = {}
      for (const item of editAdaptiveProtocolOptions.value) {
        const val = (editAdaptiveBaseUrls.value[item.value] || defaults[item.value] || '').trim()
        if (val) protocolBaseUrls[item.value] = val
      }
      return {
        base_url: protocolBaseUrls.chat_completions || protocolBaseUrls.responses || editBaseUrl.value.trim() || undefined,
        api_protocol: editApiProtocol.value,
        api_base_urls: Object.keys(protocolBaseUrls).length > 0 ? protocolBaseUrls : undefined,
        ...(isCNApiKeyAccount.value ? { account_mode: editAccountMode.value } : {})
      }
    }
    return {
      base_url: editBaseUrl.value.trim() || undefined,
      api_protocol: editApiProtocol.value,
      ...(isCNApiKeyAccount.value ? { account_mode: editAccountMode.value } : {})
    }
  }
  return {
    base_url: editBaseUrl.value.trim() || undefined
  }
}

const editSyncCredentials = computed(() => {
  const acc = props.account
  if (!acc || (acc.type !== 'apikey' && acc.type !== 'upstream' && acc.type !== 'cloudflare')) {
    return undefined
  }
  // Only route edit-time sync to preview when the user entered a NEW unsaved key;
  // a revealed-but-untouched saved key must stay bound to saved-account sync.
  if (!hasPendingApiKeyEdit.value) return undefined
  const key = editApiKey.value.trim()
  const endpointCfg = resolveEditSyncEndpointConfig()
  const savedCloudflareAccountID =
    typeof acc.credentials?.account_id === 'string' ? acc.credentials.account_id.trim() : ''
  const cloudflareAccountID = editCloudflareAccountID.value.trim() || savedCloudflareAccountID
  return {
    platform: acc.platform,
    type: acc.type,
    api_key: key,
    ...(acc.type === 'cloudflare'
      ? (cloudflareAccountID ? { account_id: cloudflareAccountID } : {})
      : endpointCfg),
    ...(acc.platform === 'anthropic' && acc.type === 'apikey'
      ? { anthropic_apikey_auth_scheme: anthropicAPIKeyAuthScheme.value }
      : {}),
    ...(form.proxy_id ? { proxy_id: form.proxy_id } : {})
  }
})

const editSyncBlockedReason = computed(() => {
  const acc = props.account
  if (!acc || (acc.type !== 'apikey' && acc.type !== 'upstream' && acc.type !== 'cloudflare')) {
    return undefined
  }
  if (hasPendingApiKeyEdit.value) return undefined
  const storedBaseUrl = typeof acc.credentials?.base_url === 'string' ? acc.credentials.base_url.trim() : ''
  const endpointCfg = resolveEditSyncEndpointConfig()
  const nextBaseUrl = (endpointCfg.base_url ?? '').trim()
  if (storedBaseUrl && nextBaseUrl && nextBaseUrl !== storedBaseUrl) {
    return t('admin.accounts.syncUpstreamModelsReenterKeyForBaseUrl')
  }
  if (endpointCfg.api_base_urls) {
    const storedMap = (acc.credentials?.api_base_urls as Record<string, unknown> | undefined) ?? {}
    for (const [proto, nextVal] of Object.entries(endpointCfg.api_base_urls)) {
      const storedVal = typeof storedMap[proto] === 'string' ? storedMap[proto].trim() : ''
      if (storedVal && nextVal && nextVal !== storedVal) {
        return t('admin.accounts.syncUpstreamModelsReenterKeyForBaseUrl')
      }
    }
  }
  return undefined
})

const mixedChannelWarningMessageText = computed(() => {
  if (mixedChannelWarningDetails.value) {
    return t('admin.accounts.mixedChannelWarning', mixedChannelWarningDetails.value)
  }
  return mixedChannelWarningRawMessage.value
})

const form = reactive({
  name: '',
  notes: '',
  proxy_id: null as number | null,
  concurrency: 1,
  load_factor: null as number | null,
  priority: 1,
  rate_multiplier: 1,
  status: 'active' as 'active' | 'inactive' | 'disabled' | 'error',
  group_ids: [] as number[],
  expires_at: null as number | null
})

const rateMultiplierInput = ref('1')
const parsedAccountRateMultiplier = computed<number | null>(() => {
  const raw = String(rateMultiplierInput.value ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})
const accountRateMultiplierError = computed(() => {
  if (props.account?.type === 'apikey' && upstreamBillingRateSyncEnabled.value) return ''
  const val = parsedAccountRateMultiplier.value
  if (val === null || val < 0 || val > 999999) {
    return t('admin.accounts.billingRateMultiplierInvalid')
  }
  return ''
})
watch(parsedAccountRateMultiplier, (val) => {
  if (val !== null && val >= 0 && val <= 999999) {
    form.rate_multiplier = val
  }
})

const handleUpstreamBillingRateSyncChange = (enabled: boolean) => {
  upstreamBillingRateSyncEnabled.value = enabled
  if (enabled) {
    upstreamBillingAutoProbeEnabled.value = true
  }
}

const handleUpstreamBillingAutoProbeChange = (enabled: boolean) => {
  upstreamBillingAutoProbeEnabled.value = enabled
  if (!enabled) {
    upstreamBillingRateSyncEnabled.value = false
  }
}

const statusOptions = computed(() => {
  const options = [
    { value: 'active', label: t('common.active') },
    { value: formCaps.value.disabledStatusValue, label: t('common.inactive') }
  ]
  if (form.status === 'error') {
    options.push({ value: 'error', label: t('admin.accounts.status.error') })
  }
  return options
})

const expiresAtInput = computed({
  get: () => formatDateTimeLocal(form.expires_at),
  set: (value: string) => {
    form.expires_at = parseDateTimeLocal(value)
  }
})

// Watchers
const normalizePoolModeRetryCount = (value: number) => {
  if (!Number.isFinite(value)) {
    return DEFAULT_POOL_MODE_RETRY_COUNT
  }
  const normalized = Math.trunc(value)
  if (normalized < 0) {
    return 0
  }
  if (normalized > MAX_POOL_MODE_RETRY_COUNT) {
    return MAX_POOL_MODE_RETRY_COUNT
  }
  return normalized
}

const loadModelRestrictionFromMapping = (rawMapping?: Record<string, unknown>) => {
  const parsed = splitModelMappingObject(rawMapping)
  allowedModels.value = parsed.allowedModels
  modelMappings.value = parsed.modelMappings
  modelRestrictionMode.value =
    parsed.modelMappings.length > 0 && parsed.allowedModels.length === 0
      ? 'mapping'
      : 'whitelist'
}

const buildModelRestrictionMapping = () =>
  buildModelMappingObject(
    'combined',
    allowedModels.value,
    dropMappingsShadowedByWhitelist(allowedModels.value, modelMappings.value)
  )

const applyOpenAIModelMappingCredentials = (credentials: Record<string, unknown>) => {
  const shouldApplyModelMapping = !openaiPassthroughEnabled.value

  if (shouldApplyModelMapping) {
    const modelMapping = buildModelRestrictionMapping()
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    } else {
      delete credentials.model_mapping
    }
  } else if (!credentials.model_mapping) {
    delete credentials.model_mapping
  }

  const compactModelMapping = buildModelMappingObject('mapping', [], openAICompactModelMappings.value)
  if (compactModelMapping) {
    credentials.compact_model_mapping = compactModelMapping
  } else {
    delete credentials.compact_model_mapping
  }
}

const syncFormFromAccount = (newAccount: Account | null) => {
  if (!newAccount) {
    return
  }
  // 进入回填窗口：抑制 CN 模式/协议 watcher 联动重置 base_url（见 syncingForm 注释）。
  syncingForm.value = true
  void nextTick(() => {
    syncingForm.value = false
  })
  antigravityMixedChannelConfirmed.value = false
  showMixedChannelWarning.value = false
  mixedChannelWarningDetails.value = null
  mixedChannelWarningRawMessage.value = ''
  mixedChannelWarningAction.value = null
  form.name = newAccount.name
  form.notes = newAccount.notes || ''
  form.proxy_id = newAccount.proxy_id
  form.concurrency = newAccount.concurrency
  form.load_factor = newAccount.load_factor ?? null
  form.priority = newAccount.priority
  form.rate_multiplier = newAccount.rate_multiplier ?? 1
  rateMultiplierInput.value = String(newAccount.rate_multiplier ?? 1)
  form.status =
    newAccount.status === 'active' || newAccount.status === 'error'
      ? newAccount.status
      : (newAccount.status === 'inactive' || (newAccount.status as string) === 'disabled')
        ? formCaps.value.disabledStatusValue
        : 'active'
  form.group_ids = newAccount.group_ids || []
  form.expires_at = newAccount.expires_at ?? null

  // Load intercept warmup requests setting (applies to all account types)
  copilotSDKEnabled.value = newAccount.extra?.openai_copilot_sdk === true
  const credentials = newAccount.credentials as Record<string, unknown> | undefined
  geminiCacheSettings.value = readGeminiCacheSettings(credentials)
  interceptWarmupRequests.value = credentials?.intercept_warmup_requests === true
  autoPauseOnExpired.value = newAccount.auto_pause_on_expired === true
  editVertexProjectId.value = ''
  editVertexClientEmail.value = ''
  editVertexLocation.value = 'us-central1'
  antigravityProjectId.value =
    newAccount.platform === 'antigravity' &&
    newAccount.type === 'oauth' &&
    typeof credentials?.antigravity_project_id === 'string'
      ? credentials.antigravity_project_id.trim()
      : ''

  // Load mixed scheduling setting (only for antigravity accounts)
  mixedScheduling.value = false
  allowOverages.value = false
	const extra = newAccount.extra as Record<string, unknown> | undefined
	mixedScheduling.value = extra?.mixed_scheduling === true
	allowOverages.value = extra?.allow_overages === true
	upstreamRequestIdHeader.value = readUpstreamRequestIdHeader(extra)
	zeroOutputClientCancelPolicy.value = readZeroOutputClientCancelPolicy(extra)
	relayKeepaliveEvents.value = readRelayKeepaliveEvents(extra)
	upstreamVendorFingerprint.value = readUpstreamVendorFingerprint(extra)
	openAIImagesUrlToB64JsonEnabled.value = extra?.images_url_to_b64_json === true
	openAIImageSizeTiers.value = readOpenAIImageSizeTiers(extra)
	autoPause5hThreshold.value = typeof extra?.auto_pause_5h_threshold === 'number' ? extra.auto_pause_5h_threshold * 100 : null
	autoPause7dThreshold.value = typeof extra?.auto_pause_7d_threshold === 'number' ? extra.auto_pause_7d_threshold * 100 : null
	autoPause5hDisabled.value = extra?.auto_pause_5h_disabled === true
	autoPause7dDisabled.value = extra?.auto_pause_7d_disabled === true
	autoResetCreditEnabled.value = extra?.auto_reset_credit_enabled === true
	autoResetCredit5hEnabled.value = extra?.auto_reset_credit_5h_disabled !== true
	autoResetCredit7dEnabled.value = extra?.auto_reset_credit_7d_disabled !== true
	autoResetCreditExpiryEnabled.value = extra?.auto_reset_credit_expiry_enabled === true
	const expiryMinutes = typeof extra?.auto_reset_credit_expiry_minutes === 'number' ? extra.auto_reset_credit_expiry_minutes : 60
	autoResetCreditExpiryUnit.value = expiryMinutes > 0 && expiryMinutes % 1440 === 0 ? 1440 : expiryMinutes > 0 && expiryMinutes % 60 === 0 ? 60 : 1
	autoResetCreditExpiryValue.value = expiryMinutes / autoResetCreditExpiryUnit.value
	autoResetCredit5hThreshold.value =
		typeof extra?.auto_reset_credit_5h_threshold === 'number' ? extra.auto_reset_credit_5h_threshold * 100 : 100
	autoResetCredit7dThreshold.value =
		typeof extra?.auto_reset_credit_7d_threshold === 'number' ? extra.auto_reset_credit_7d_threshold * 100 : 100
	upstreamBillingAutoProbeEnabled.value = extra?.upstream_billing_probe_enabled === true
  upstreamBillingRateSyncEnabled.value =
    upstreamBillingAutoProbeEnabled.value && extra?.upstream_billing_rate_sync_enabled === true
  const rawRateGuard = extra?.upstream_rate_guard as Record<string, unknown> | undefined
  initialHadUpstreamRateGuard.value = Boolean(rawRateGuard && typeof rawRateGuard === 'object')
  if (rawRateGuard && typeof rawRateGuard === 'object') {
    const mode = rawRateGuard.mode
    upstreamRateGuardConfig.value = {
      enabled: rawRateGuard.enabled === true,
      mode: mode === 'custom' || mode === 'both' || mode === 'selling_price' ? mode : 'selling_price',
      max_rate_multiplier: typeof rawRateGuard.max_rate_multiplier === 'number' ? rawRateGuard.max_rate_multiplier : null,
      auto_resume: rawRateGuard.auto_resume !== false
    }
  } else {
    upstreamRateGuardConfig.value = defaultUpstreamRateGuardConfig()
  }

  const rawBalanceAlert = extra?.upstream_balance_alert as Record<string, unknown> | undefined
  initialHadUpstreamBalanceAlert.value = Boolean(rawBalanceAlert && typeof rawBalanceAlert === 'object')
  if (rawBalanceAlert && typeof rawBalanceAlert === 'object') {
    const rawConfirmCount =
      typeof rawBalanceAlert.auto_pause_confirm_count === 'number' &&
      Number.isFinite(rawBalanceAlert.auto_pause_confirm_count)
        ? Math.max(1, Math.min(10, Math.round(rawBalanceAlert.auto_pause_confirm_count)))
        : 2
    upstreamBalanceAlertConfig.value = {
      enabled: rawBalanceAlert.enabled === true,
      threshold: typeof rawBalanceAlert.threshold === 'number' && Number.isFinite(rawBalanceAlert.threshold) ? rawBalanceAlert.threshold : null,
      cooldown_minutes: typeof rawBalanceAlert.cooldown_minutes === 'number' && Number.isFinite(rawBalanceAlert.cooldown_minutes) ? rawBalanceAlert.cooldown_minutes : 60,
      notify_email: rawBalanceAlert.notify_email !== false,
      notify_bark: rawBalanceAlert.notify_bark !== false,
      custom_emails: Array.isArray(rawBalanceAlert.custom_emails)
        ? rawBalanceAlert.custom_emails.filter((item): item is string => typeof item === 'string' && item.trim() !== '')
        : [],
      auto_pause_enabled: rawBalanceAlert.auto_pause_enabled === true,
      auto_pause_threshold:
        typeof rawBalanceAlert.auto_pause_threshold === 'number' &&
        Number.isFinite(rawBalanceAlert.auto_pause_threshold) &&
        rawBalanceAlert.auto_pause_threshold >= 0
          ? rawBalanceAlert.auto_pause_threshold
          : null,
      auto_pause_confirm_count: rawConfirmCount,
      auto_resume_enabled: rawBalanceAlert.auto_resume_enabled === true
    }
  } else {
    upstreamBalanceAlertConfig.value = defaultUpstreamBalanceAlertConfig()
  }

  // Load OpenAI passthrough toggle (OpenAI OAuth/SetupToken/API Key)
  openaiPassthroughEnabled.value = false
  openaiFlattenNamespacesEnabled.value = false
  openAILongContextBillingEnabled.value = false
  openAIIgnoreDefaultServiceTierDowngradeEnabled.value = false
  editPlanType.value = ''
  openAICompactMode.value = 'auto'
  openAIResponsesMode.value = 'auto'
  openAIEndpointCapabilities.value = ['chat_completions', 'embeddings']
  openAICompactModelMappings.value = []
  openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
  openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
  codexCLIOnlyEnabled.value = false
  codexCLIOnlyAppServerEnabled.value = false
  codexFingerprintMode.value = 'off'
  codexImageToolMode.value = 'inherit'
  anthropicPassthroughEnabled.value = false
  anthropicAPIKeyAuthScheme.value = 'x_api_key'
  webSearchEmulationMode.value = 'default'
  if (newAccount.platform === 'openai' && (newAccount.type === 'oauth' || newAccount.type === 'setup-token' || newAccount.type === 'apikey')) {
    openaiPassthroughEnabled.value = extra?.openai_passthrough === true || extra?.openai_oauth_passthrough === true
    openaiFlattenNamespacesEnabled.value =
      newAccount.type === 'oauth' && extra?.openai_responses_flatten_namespaces === true
    const longContextBillingValue = extra?.openai_long_context_billing_enabled
    openAILongContextBillingEnabled.value = longContextBillingValue === true
    // plan_type 手动覆盖仅 OAuth 有实际调度语义(IsOpenAIChatGPTSubscription 要求 oauth),故只对 oauth 回填
    editPlanType.value = newAccount.type === 'oauth'
      ? readPlanType(newAccount.credentials as Record<string, unknown> | undefined)
      : ''
    openAICompactMode.value = (extra?.openai_compact_mode as OpenAICompactMode) || 'auto'
    if (newAccount.type === 'apikey') {
      openAIResponsesMode.value = normalizeOpenAIResponsesMode(extra?.openai_responses_mode)
      openAIEndpointCapabilities.value = readOpenAIEndpointCapabilities(
        newAccount.credentials as Record<string, unknown> | undefined
      )
      if (!openAITextGenerationCapabilityEnabled.value) {
        openAIResponsesMode.value = 'auto'
      }
    }
    const codexImageGenerationBridgeValue = typeof extra?.codex_image_generation_bridge === 'boolean'
      ? extra.codex_image_generation_bridge
      : extra?.codex_image_generation_bridge_enabled
    if (extra?.codex_image_generation_explicit_tool_policy === 'strip') {
      codexImageToolMode.value = 'block'
    } else if (codexImageGenerationBridgeValue === true) {
      codexImageToolMode.value = 'enabled'
    } else if (codexImageGenerationBridgeValue === false) {
      codexImageToolMode.value = 'disabled'
    }
    openaiOAuthResponsesWebSocketV2Mode.value = resolveOpenAIWSModeFromExtra(extra, {
      modeKey: 'openai_oauth_responses_websockets_v2_mode',
      enabledKey: 'openai_oauth_responses_websockets_v2_enabled',
      fallbackEnabledKeys: ['responses_websockets_v2_enabled', 'openai_ws_enabled'],
      defaultMode: OPENAI_WS_MODE_OFF
    })
    openaiAPIKeyResponsesWebSocketV2Mode.value = resolveOpenAIWSModeFromExtra(extra, {
      modeKey: 'openai_apikey_responses_websockets_v2_mode',
      enabledKey: 'openai_apikey_responses_websockets_v2_enabled',
      fallbackEnabledKeys: ['responses_websockets_v2_enabled', 'openai_ws_enabled'],
      defaultMode: OPENAI_WS_MODE_OFF
    })
    if (newAccount.type === 'oauth' || newAccount.type === 'setup-token') {
      codexCLIOnlyEnabled.value = extra?.codex_cli_only === true
      codexCLIOnlyAppServerEnabled.value =
        extra?.codex_cli_only_allow_app_server === true
    }
    if (newAccount.type === 'oauth') {
      const fpMode = extra?.codex_fingerprint_mode as string | undefined
      // 缺省/非法值按 off 呈现，与后端 GetCodexFingerprintMode 的 opt-in 语义一致（#5610）
      codexFingerprintMode.value = (['off', 'device', 'session', 'full'].includes(fpMode || '')
        ? fpMode as CodexFingerprintMode
        : 'off')
    }
    const credentials = newAccount.credentials as Record<string, unknown> | undefined
    const compactMappings = credentials?.compact_model_mapping as Record<string, string> | undefined
    if (compactMappings && typeof compactMappings === 'object') {
      openAICompactModelMappings.value = Object.entries(compactMappings).map(([from, to]) => ({ from, to }))
    }
  }
  if (newAccount.platform === 'anthropic' && newAccount.type === 'apikey') {
    anthropicPassthroughEnabled.value = extra?.anthropic_passthrough === true
    anthropicAPIKeyAuthScheme.value = extra?.anthropic_apikey_auth_scheme === 'authorization_bearer'
      ? 'authorization_bearer'
      : 'x_api_key'
    // 三态：string "default"/"enabled"/"disabled"，向后兼容旧 bool
    const wsVal = extra?.web_search_emulation
    if (wsVal === 'enabled' || wsVal === 'disabled') {
      webSearchEmulationMode.value = wsVal
    } else if (wsVal === true) {
      webSearchEmulationMode.value = 'enabled'
    } else {
      webSearchEmulationMode.value = 'default'
    }
  }

  // Load quota limit for apikey/bedrock/service_account accounts (bedrock quota is also loaded in its own branch above)
  if (supportsAccountQuota(newAccount.type)) {
    const quotaVal = extra?.quota_limit as number | undefined
    editQuotaLimit.value = (quotaVal && quotaVal > 0) ? quotaVal : null
    const dailyVal = extra?.quota_daily_limit as number | undefined
    editQuotaDailyLimit.value = (dailyVal && dailyVal > 0) ? dailyVal : null
    const weeklyVal = extra?.quota_weekly_limit as number | undefined
    editQuotaWeeklyLimit.value = (weeklyVal && weeklyVal > 0) ? weeklyVal : null
    // Load quota reset mode config
    editDailyResetMode.value = (extra?.quota_daily_reset_mode as 'rolling' | 'fixed') || null
    editDailyResetHour.value = (extra?.quota_daily_reset_hour as number) ?? null
    editWeeklyResetMode.value = (extra?.quota_weekly_reset_mode as 'rolling' | 'fixed') || null
    editWeeklyResetDay.value = (extra?.quota_weekly_reset_day as number) ?? null
    editWeeklyResetHour.value = (extra?.quota_weekly_reset_hour as number) ?? null
    editResetTimezone.value = (extra?.quota_reset_timezone as string) || null
    // Load quota notify config
    loadQuotaNotifyFromExtra(extra)
  } else {
    editQuotaLimit.value = null
    editQuotaDailyLimit.value = null
    editQuotaWeeklyLimit.value = null
    editDailyResetMode.value = null
    editDailyResetHour.value = null
    editWeeklyResetMode.value = null
    editWeeklyResetDay.value = null
    editWeeklyResetHour.value = null
    editResetTimezone.value = null
    resetQuotaNotify()
  }

  // Load antigravity model mapping (Antigravity 只支持映射模式)
  if (newAccount.platform === 'antigravity') {
    const credentials = newAccount.credentials as Record<string, unknown> | undefined

    // Antigravity 始终使用映射模式
    antigravityModelRestrictionMode.value = 'mapping'
    antigravityWhitelistModels.value = []

    // 从 model_mapping 读取映射配置
    const rawAgMapping = credentials?.model_mapping as Record<string, string> | undefined
    if (rawAgMapping && typeof rawAgMapping === 'object') {
      const entries = Object.entries(rawAgMapping)
      // 无论是白名单样式(key===value)还是真正的映射，都统一转换为映射列表
      antigravityModelMappings.value = entries.map(([from, to]) => ({ from, to }))
    } else {
      // 兼容旧数据：从 model_whitelist 读取，转换为映射格式
      const rawWhitelist = credentials?.model_whitelist
      if (Array.isArray(rawWhitelist) && rawWhitelist.length > 0) {
        antigravityModelMappings.value = rawWhitelist
          .map((v) => String(v).trim())
          .filter((v) => v.length > 0)
          .map((m) => ({ from: m, to: m }))
      } else {
        antigravityModelMappings.value = []
      }
    }
  } else {
    antigravityModelRestrictionMode.value = 'mapping'
    antigravityWhitelistModels.value = []
    antigravityModelMappings.value = []
  }

  // Load quota control settings (Anthropic OAuth/SetupToken only)
  loadQuotaControlSettings(newAccount)

  loadTempUnschedRules(credentials)
  loadAccountSchedulingThresholdOverride(newAccount.platform, credentials)

  // Load header override state for eligible account platforms/types
  headerOverrideEnabled.value = false
  headerOverrideRows.value = []
  if (newAccount.credentials && isHeaderOverrideCapable(newAccount.platform, newAccount.type)) {
    const overrideCreds = newAccount.credentials as Record<string, unknown>
    headerOverrideEnabled.value = overrideCreds[HEADER_OVERRIDE_ENABLED_CREDENTIAL_KEY] === true
    headerOverrideRows.value = splitHeaderOverridesObject(
      overrideCreds[HEADER_OVERRIDES_CREDENTIAL_KEY]
    )
  }

  // Load Grok OAuth custom upstream URL state（存储的官方地址视同未定制）
  grokOAuthCustomBaseUrlEnabled.value = false
  grokOAuthBaseUrl.value = ''
  const grokClientToolCacheSetting =
    newAccount.platform === 'grok' && newAccount.type === 'oauth'
      ? newAccount.extra?.[GROK_CLIENT_TOOL_CACHE_EXTRA_KEY]
      : undefined
  grokClientToolCacheEnabled.value =
    newAccount.platform === 'grok' &&
    newAccount.type === 'oauth' &&
    (grokClientToolCacheSetting === undefined || grokClientToolCacheSetting === true)
  grokMediaEligibilityMode.value = modeFromGrokMediaExtra(extra)
  grokMediaEligibilityInitialMode.value = grokMediaEligibilityMode.value
  grokMediaEligibilityState.value = null
  grokMediaEligibilityError.value = ''
  if (newAccount.platform === 'grok' && newAccount.type === 'oauth') {
    void loadGrokMediaEligibility(newAccount.id)
  } else {
    grokMediaEligibilityRequestVersion++
  }
  if (newAccount.platform === 'grok' && newAccount.type === 'oauth' && newAccount.credentials) {
    const grokCreds = newAccount.credentials as Record<string, unknown>
    if (isCustomGrokBaseUrl(grokCreds.base_url)) {
      grokOAuthCustomBaseUrlEnabled.value = true
      grokOAuthBaseUrl.value = (grokCreds.base_url as string).trim()
    }
  }

  // Initialize API Key fields for apikey type
  if ((newAccount.type === 'apikey' || newAccount.type === 'cloudflare') && newAccount.credentials) {
    const credentials = newAccount.credentials as Record<string, unknown>
    editCloudflareAccountID.value = typeof credentials.account_id === 'string' ? credentials.account_id : ''
    // 国产供应商：读取 account_mode 与 api_protocol 作为可编辑初始值
    // （编辑弹窗允许修正两者，用于修复早期存错默认值的账号）。
    geminiUseCustomProtocol.value = false
    if (isAdaptiveProtocolPlatform(newAccount.platform) && (newAccount.platform !== 'gemini' || typeof credentials.api_protocol === 'string')) {
      editAccountMode.value = credentials.account_mode === 'coding' ? 'coding' : 'payg'
      const storedProtocol = credentials.api_protocol
      editApiProtocol.value =
        storedProtocol === 'adaptive' ||
        storedProtocol === 'chat_completions' ||
        storedProtocol === 'anthropic' ||
        storedProtocol === 'responses'
          ? storedProtocol
          : 'chat_completions'
      if (newAccount.platform === 'gemini') {
        geminiUseCustomProtocol.value = typeof storedProtocol === 'string'
      }
      if (!cnSupportsNativeResponses(newAccount.platform) && editApiProtocol.value === 'responses') {
        editApiProtocol.value = 'chat_completions'
      }
      const adaptiveDefaults = defaultCNAdaptiveBaseUrls(newAccount.platform as AdaptiveProtocolPlatform, editAccountMode.value)
      const storedBaseUrls = (credentials.api_base_urls as Record<string, unknown> | undefined) || {}
      const legacyBaseUrl = typeof credentials.base_url === 'string' ? credentials.base_url.trim() : ''
      const storedChatBaseUrl = typeof storedBaseUrls.chat_completions === 'string'
        ? storedBaseUrls.chat_completions.trim()
        : ''
      const storedAnthropicBaseUrl = typeof storedBaseUrls.anthropic === 'string'
        ? storedBaseUrls.anthropic.trim()
        : ''
      const storedResponsesBaseUrl = typeof storedBaseUrls.responses === 'string'
        ? storedBaseUrls.responses.trim()
        : ''
      const nextAdaptiveBaseUrls: Record<CnNativeApiProtocol, string> = {
        chat_completions: storedChatBaseUrl || adaptiveDefaults.chat_completions,
        anthropic: storedAnthropicBaseUrl || adaptiveDefaults.anthropic,
        responses: storedResponsesBaseUrl || adaptiveDefaults.responses
      }
      const legacyProtocol: CnNativeApiProtocol = editApiProtocol.value === 'anthropic'
        ? 'anthropic'
        : editApiProtocol.value === 'responses'
          ? 'responses'
          : 'chat_completions'
      const storedLegacyBaseUrl = legacyProtocol === 'anthropic'
        ? storedAnthropicBaseUrl
        : legacyProtocol === 'responses'
          ? storedResponsesBaseUrl
          : storedChatBaseUrl
      if (legacyBaseUrl && !storedLegacyBaseUrl) {
        nextAdaptiveBaseUrls[legacyProtocol] = legacyBaseUrl
      }
      editAdaptiveBaseUrls.value = nextAdaptiveBaseUrls
      // 智谱团队版 Coding Plan：回填组织/项目 ID
      if (newAccount.platform === 'zhipu') {
        editZhipuOrganization.value = typeof credentials.zhipu_organization === 'string' ? credentials.zhipu_organization : ''
        editZhipuProject.value = typeof credentials.zhipu_project === 'string' ? credentials.zhipu_project : ''
      }
    }
    const platformDefaultUrl =
      newAccount.platform === 'openai'
        ? 'https://api.openai.com'
        : newAccount.platform === 'gemini'
          ? 'https://generativelanguage.googleapis.com'
          : newAccount.platform === 'grok'
            ? 'https://api.x.ai/v1'
            : newAccount.platform === 'kimi' ||
                newAccount.platform === 'zhipu' ||
                newAccount.platform === 'deepseek'
              ? defaultCNBaseUrl(newAccount.platform, editAccountMode.value, editApiProtocol.value)
              : 'https://api.anthropic.com'
    editBaseUrl.value = isCNApiKeyAccount.value && editApiProtocol.value === 'adaptive'
      ? editAdaptiveBaseUrls.value.chat_completions
      : (credentials.base_url as string) || platformDefaultUrl

    // Load model mappings and detect mode
    loadModelRestrictionFromMapping(credentials.model_mapping as Record<string, unknown> | undefined)
    const autoSyncConfig = (newAccount.extra as Record<string, unknown> | undefined)?.['model_whitelist_auto_sync'] as Record<string, unknown> | undefined
    modelAutoSyncEnabled.value = autoSyncConfig ? autoSyncConfig.enabled !== false : true
    persistedModelAutoSyncEnabled.value = modelAutoSyncEnabled.value
    const savedInterval = typeof autoSyncConfig?.interval_hours === 'number' && Number.isFinite(autoSyncConfig.interval_hours) && autoSyncConfig.interval_hours >= 1
      ? Math.max(1, Math.min(720, Math.trunc(autoSyncConfig.interval_hours)))
      : null
    modelAutoSyncIntervalHours.value = savedInterval
    initialModelAutoSyncEnabled.value = modelAutoSyncEnabled.value
    initialModelAutoSyncIntervalHours.value = savedInterval

    // Load pool mode
    poolModeEnabled.value = credentials.pool_mode === true
    poolModeRetryCount.value = normalizePoolModeRetryCount(
      Number(credentials.pool_mode_retry_count ?? DEFAULT_POOL_MODE_RETRY_COUNT)
    )
    poolModeRetryStatusCodesInput.value = formatPoolModeRetryStatusCodes(credentials.pool_mode_retry_status_codes)

    // Load custom error codes
    customErrorCodesEnabled.value = credentials.custom_error_codes_enabled === true
    const existingErrorCodes = credentials.custom_error_codes as number[] | undefined
    if (existingErrorCodes && Array.isArray(existingErrorCodes)) {
      selectedErrorCodes.value = [...existingErrorCodes]
    } else {
      selectedErrorCodes.value = []
    }

  } else if (newAccount.type === 'bedrock' && newAccount.credentials) {
    const bedrockCreds = newAccount.credentials as Record<string, unknown>
    const authMode = (bedrockCreds.auth_mode as string) || 'sigv4'
    editBedrockRegion.value = (bedrockCreds.aws_region as string) || ''
    editBedrockForceGlobal.value = (bedrockCreds.aws_force_global as string) === 'true'

    if (authMode === 'apikey') {
      editBedrockApiKeyValue.value = ''
    } else {
      editBedrockAccessKeyId.value = (bedrockCreds.aws_access_key_id as string) || ''
      editBedrockSecretAccessKey.value = ''
      editBedrockSessionToken.value = ''
    }

    // Load pool mode for bedrock
    poolModeEnabled.value = bedrockCreds.pool_mode === true
    const retryCount = bedrockCreds.pool_mode_retry_count
    poolModeRetryCount.value = (typeof retryCount === 'number' && retryCount >= 0) ? retryCount : DEFAULT_POOL_MODE_RETRY_COUNT
    poolModeRetryStatusCodesInput.value = formatPoolModeRetryStatusCodes(bedrockCreds.pool_mode_retry_status_codes)

    // Load quota limits for bedrock
    const bedrockExtra = (newAccount.extra as Record<string, unknown>) || {}
    editQuotaLimit.value = typeof bedrockExtra.quota_limit === 'number' ? bedrockExtra.quota_limit : null
    editQuotaDailyLimit.value = typeof bedrockExtra.quota_daily_limit === 'number' ? bedrockExtra.quota_daily_limit : null
    editQuotaWeeklyLimit.value = typeof bedrockExtra.quota_weekly_limit === 'number' ? bedrockExtra.quota_weekly_limit : null
    // Load quota notify for bedrock
    loadQuotaNotifyFromExtra(bedrockExtra)

    // Load model mappings for bedrock
    loadModelRestrictionFromMapping(bedrockCreds.model_mapping as Record<string, unknown> | undefined)
  } else if (newAccount.type === 'upstream' && newAccount.credentials) {
    const credentials = newAccount.credentials as Record<string, unknown>
    editBaseUrl.value = (credentials.base_url as string) || ''
  } else if ((newAccount.platform === 'gemini' || newAccount.platform === 'anthropic') && newAccount.type === 'service_account' && newAccount.credentials) {
    const credentials = newAccount.credentials as Record<string, unknown>
    editVertexProjectId.value = (credentials.project_id as string) || ''
    editVertexClientEmail.value = (credentials.client_email as string) || ''
    editVertexLocation.value = (credentials.location as string) || (credentials.vertex_location as string) || 'us-central1'

    // Load model mappings for service_account
    loadModelRestrictionFromMapping(credentials.model_mapping as Record<string, unknown> | undefined)
  } else {
    const platformDefaultUrl =
      newAccount.platform === 'openai'
        ? 'https://api.openai.com'
        : newAccount.platform === 'gemini'
          ? 'https://generativelanguage.googleapis.com'
          : newAccount.platform === 'grok'
            ? 'https://api.x.ai/v1'
            : 'https://api.anthropic.com'
    editBaseUrl.value = platformDefaultUrl

    // Load model mappings for OpenAI/Grok OAuth accounts
    if ((newAccount.platform === 'openai' || newAccount.platform === 'grok') && newAccount.credentials) {
      const oauthCredentials = newAccount.credentials as Record<string, unknown>
      loadModelRestrictionFromMapping(oauthCredentials.model_mapping as Record<string, unknown> | undefined)
    } else {
      modelRestrictionMode.value = 'whitelist'
      modelMappings.value = []
      allowedModels.value = []
    }
    poolModeEnabled.value = false
    poolModeRetryCount.value = DEFAULT_POOL_MODE_RETRY_COUNT
    poolModeRetryStatusCodesInput.value = ''
    customErrorCodesEnabled.value = false
    selectedErrorCodes.value = []
  }
  editApiKey.value = ''
  openAIIgnoreDefaultServiceTierDowngradeEnabled.value =
    newAccount.platform === 'openai' && newAccount.type === 'apikey' &&
    isCustomOpenAIBaseUrl(editBaseUrl.value) && extra?.[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY] === true
}

async function loadTLSProfiles() {
  const loader = activeAdapter.value.listTlsFingerprintProfiles
  if (!formCaps.value.allowTLSFingerprint || !loader) {
    tlsFingerprintProfiles.value = []
    return
  }
  try {
    const profiles = await loader()
    tlsFingerprintProfiles.value = profiles.map(p => ({ id: p.id, name: p.name }))
  } catch {
    tlsFingerprintProfiles.value = []
  }
}

watch(
  [() => props.show, () => props.account],
  ([show, newAccount], [wasShow, previousAccount]) => {
    if (!show || !newAccount) {
      if (!show) resetApiKeyReveal()
      return
    }
    if (!wasShow || newAccount !== previousAccount) {
      resetApiKeyReveal()
      syncFormFromAccount(newAccount)
      loadTLSProfiles()
    }
  },
  { immediate: true }
)

// Model mapping helpers
const addModelMapping = () => {
  modelMappings.value.push({ from: '', to: '' })
}

const removeModelMapping = (index: number) => {
  modelMappings.value.splice(index, 1)
}

const addPresetMapping = (from: string, to: string) => {
  const exists = modelMappings.value.some((m) => m.from === from)
  if (exists) {
    appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
    return
  }
  modelMappings.value.push({ from, to })
}

const importUpstreamModelsToMapping = (models: string[]) => {
  modelMappings.value = mergeUpstreamIdentityMappings(modelMappings.value, models).mappings
}

const importUpstreamModelsToAntigravityMapping = (models: string[]) => {
  antigravityModelMappings.value = mergeUpstreamIdentityMappings(antigravityModelMappings.value, models).mappings
}

const addAntigravityModelMapping = () => {
  antigravityModelMappings.value.push({ from: '', to: '' })
}

const addOpenAICompactModelMapping = () => {
  openAICompactModelMappings.value.push({ from: '', to: '' })
}

const removeOpenAICompactModelMapping = (index: number) => {
  openAICompactModelMappings.value.splice(index, 1)
}

const removeAntigravityModelMapping = (index: number) => {
  antigravityModelMappings.value.splice(index, 1)
}

const addAntigravityPresetMapping = (from: string, to: string) => {
  const exists = antigravityModelMappings.value.some((m) => m.from === from)
  if (exists) {
    appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
    return
  }
  antigravityModelMappings.value.push({ from, to })
}

// Error code toggle helper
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

// Add custom error code from input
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

// Remove error code
const removeErrorCode = (code: number) => {
  const index = selectedErrorCodes.value.indexOf(code)
  if (index !== -1) {
    selectedErrorCodes.value.splice(index, 1)
  }
}

const addTempUnschedRule = (preset?: TempUnschedRuleForm) => {
  if (preset) {
    tempUnschedRules.value.push({ ...preset })
    return
  }
  tempUnschedRules.value.push({
    error_code: null,
    keywords: '',
    duration_minutes: 30,
    description: ''
  })
}

const removeTempUnschedRule = (index: number) => {
  tempUnschedRules.value.splice(index, 1)
}

const moveTempUnschedRule = (index: number, direction: number) => {
  const target = index + direction
  if (target < 0 || target >= tempUnschedRules.value.length) return
  const rules = tempUnschedRules.value
  const current = rules[index]
  rules[index] = rules[target]
  rules[target] = current
}

const buildTempUnschedRules = (rules: TempUnschedRuleForm[]) => {
  const out: Array<{
    error_code: number
    keywords: string[]
    duration_minutes: number
    description: string
  }> = []

  for (const rule of rules) {
    const errorCode = Number(rule.error_code)
    const duration = Number(rule.duration_minutes)
    const keywords = splitTempUnschedKeywords(rule.keywords)
    if (!Number.isFinite(errorCode) || errorCode < 100 || errorCode > 599) {
      continue
    }
    if (!Number.isFinite(duration) || duration <= 0) {
      continue
    }
    if (keywords.length === 0) {
      continue
    }
    out.push({
      error_code: Math.trunc(errorCode),
      keywords,
      duration_minutes: Math.trunc(duration),
      description: rule.description.trim()
    })
  }

  return out
}

const applyTempUnschedConfig = (credentials: Record<string, unknown>) => {
  if (!tempUnschedEnabled.value) {
    delete credentials.temp_unschedulable_enabled
    delete credentials.temp_unschedulable_rules
    return true
  }

  const rules = buildTempUnschedRules(tempUnschedRules.value)
  if (rules.length === 0) {
    appStore.showError(t('admin.accounts.tempUnschedulable.rulesInvalid'))
    return false
  }

  credentials.temp_unschedulable_enabled = true
  credentials.temp_unschedulable_rules = rules
  return true
}


function supportsAccountSchedulingThresholdOverridePlatform(platform: Account['platform'] | undefined) {
  // 与后端 AllowedSchedulingThresholdPlatforms 共用同一清单（系统设置页也用这份），
  // 避免前端入口与后端白名单再次漂移。
  if (!platform) return false
  return (SCHEDULING_THRESHOLD_PLATFORMS as readonly string[]).includes(platform)
}

function normalizeAccountSchedulingThresholdOverride(value: unknown): number | null {
  if (value === null || value === undefined || value === '') {
    return null
  }
  const numeric = Number(value)
  if (!Number.isFinite(numeric)) {
    return null
  }
  const integer = Math.trunc(numeric)
  if (integer < 1 || integer > 100) {
    return null
  }
  return integer
}

function clampAccountSchedulingThresholdOverride(value: unknown): number {
  return Math.min(100, Math.max(1, Math.trunc(Number(value) || 100)))
}

function loadAccountSchedulingThresholdOverride(
  platform: Account['platform'] | undefined,
  credentials: Record<string, unknown> | undefined
) {
  if (!supportsAccountSchedulingThresholdOverridePlatform(platform)) {
    accountSchedulingThresholdOverrideEnabled.value = false
    accountSchedulingThresholdOverrideValue.value = 100
    return
  }
  const value = normalizeAccountSchedulingThresholdOverride(
    credentials?.[ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY]
  )
  accountSchedulingThresholdOverrideEnabled.value = value !== null
  accountSchedulingThresholdOverrideValue.value = value ?? 100
}

const applyAccountSchedulingThresholdOverridePatch = (
  credentials: Record<string, unknown>,
  currentCredentials: Record<string, unknown>,
  platform: Account['platform'] | undefined = props.account?.platform
) => {
  if (!supportsAccountSchedulingThresholdOverridePlatform(platform)) {
    return
  }
  const current = normalizeAccountSchedulingThresholdOverride(
    currentCredentials[ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY]
  )
  if (!accountSchedulingThresholdOverrideEnabled.value) {
    if (current !== null) {
      credentials[ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY] = null
    }
    return
  }
  const next = clampAccountSchedulingThresholdOverride(accountSchedulingThresholdOverrideValue.value)
  if (current !== next) {
    credentials[ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY] = next
  }
}

function loadTempUnschedRules(credentials?: Record<string, unknown>) {
  tempUnschedEnabled.value = credentials?.temp_unschedulable_enabled === true
  const rawRules = credentials?.temp_unschedulable_rules
  if (!Array.isArray(rawRules)) {
    tempUnschedRules.value = []
    return
  }

  tempUnschedRules.value = rawRules.map((rule) => {
    const entry = rule as Record<string, unknown>
    return {
      error_code: toPositiveNumber(entry.error_code),
      keywords: formatTempUnschedKeywords(entry.keywords),
      duration_minutes: toPositiveNumber(entry.duration_minutes),
      description: typeof entry.description === 'string' ? entry.description : ''
    }
  })
}

// Load quota control settings from account (Anthropic OAuth/SetupToken only)
function loadQuotaControlSettings(account: Account) {
  // Reset all quota control state first
  windowCostEnabled.value = false
  windowCostLimit.value = null
  windowCostStickyReserve.value = null
  sessionLimitEnabled.value = false
  maxSessions.value = null
  sessionIdleTimeout.value = null
  rpmLimitEnabled.value = false
  baseRpm.value = null
  rpmStrategy.value = 'tiered'
  rpmStickyBuffer.value = null
  userMsgQueueMode.value = ''
  tlsFingerprintEnabled.value = false
  tlsFingerprintProfileId.value = null
  sessionIdMaskingEnabled.value = false
  cacheTTLOverrideEnabled.value = false
  cacheTTLOverrideTarget.value = '5m'
  customBaseUrlEnabled.value = false
  customBaseUrl.value = ''

  // Remaining quota control settings only apply to Anthropic accounts
  if (account.platform !== 'anthropic') {
    return
  }

  // Window cost / session limit only apply to Anthropic OAuth/SetupToken accounts
  if (account.type !== 'oauth' && account.type !== 'setup-token') {
    return
  }

  // Load from extra field (via backend DTO fields)
  if (account.window_cost_limit != null && account.window_cost_limit > 0) {
    windowCostEnabled.value = true
    windowCostLimit.value = account.window_cost_limit
    windowCostStickyReserve.value = account.window_cost_sticky_reserve ?? 10
  }

  if (account.max_sessions != null && account.max_sessions > 0) {
    sessionLimitEnabled.value = true
    maxSessions.value = account.max_sessions
    sessionIdleTimeout.value = account.session_idle_timeout_minutes ?? 5
  }

  // RPM limit
  if (account.base_rpm != null && account.base_rpm > 0) {
    rpmLimitEnabled.value = true
    baseRpm.value = account.base_rpm
    rpmStrategy.value = (account.rpm_strategy as 'tiered' | 'sticky_exempt') || 'tiered'
    rpmStickyBuffer.value = account.rpm_sticky_buffer ?? null
  }

  // UMQ mode（独立于 RPM 加载，防止编辑无 RPM 账号时丢失已有配置）
  userMsgQueueMode.value = account.user_msg_queue_mode ?? ''

  // Load TLS fingerprint setting
  if (account.enable_tls_fingerprint === true) {
    tlsFingerprintEnabled.value = true
  }
  tlsFingerprintProfileId.value = account.tls_fingerprint_profile_id ?? null

  // Load session ID masking setting
  if (account.session_id_masking_enabled === true) {
    sessionIdMaskingEnabled.value = true
  }

  // Load cache TTL override setting
  if (account.cache_ttl_override_enabled === true) {
    cacheTTLOverrideEnabled.value = true
    cacheTTLOverrideTarget.value = account.cache_ttl_override_target || '5m'
  }

  // Load custom base URL setting
  if (account.custom_base_url_enabled === true) {
    customBaseUrlEnabled.value = true
    customBaseUrl.value = account.custom_base_url || ''
  }
}

function formatTempUnschedKeywords(value: unknown) {
  if (Array.isArray(value)) {
    return value
      .filter((item): item is string => typeof item === 'string')
      .map((item) => item.trim())
      .filter((item) => item.length > 0)
      .join(', ')
  }
  if (typeof value === 'string') {
    return value
  }
  return ''
}

const splitTempUnschedKeywords = (value: string) => {
  return value
    .split(/[,;]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

function toPositiveNumber(value: unknown) {
  const num = Number(value)
  if (!Number.isFinite(num) || num <= 0) {
    return null
  }
  return Math.trunc(num)
}

const needsMixedChannelCheck = () => props.account?.platform === 'antigravity' || props.account?.platform === 'anthropic'

const buildMixedChannelDetails = (resp?: CheckMixedChannelResponse) => {
  const details = resp?.details
  if (!details) {
    return null
  }
  return {
    groupName: details.group_name || 'Unknown',
    currentPlatform: details.current_platform || 'Unknown',
    otherPlatform: details.other_platform || 'Unknown'
  }
}

const clearMixedChannelDialog = () => {
  showMixedChannelWarning.value = false
  mixedChannelWarningDetails.value = null
  mixedChannelWarningRawMessage.value = ''
  mixedChannelWarningAction.value = null
}

const openMixedChannelDialog = (opts: {
  response?: CheckMixedChannelResponse
  message?: string
  onConfirm: () => Promise<void>
}) => {
  mixedChannelWarningDetails.value = buildMixedChannelDetails(opts.response)
  mixedChannelWarningRawMessage.value =
    opts.message || opts.response?.message || t('admin.accounts.failedToUpdate')
  mixedChannelWarningAction.value = opts.onConfirm
  showMixedChannelWarning.value = true
}

const withAntigravityConfirmFlag = (payload: Record<string, unknown>) => {
  if (needsMixedChannelCheck() && antigravityMixedChannelConfirmed.value) {
    return {
      ...payload,
      confirm_mixed_channel_risk: true
    }
  }
  const cloned = { ...payload }
  delete cloned.confirm_mixed_channel_risk
  return cloned
}

const ensureAntigravityMixedChannelConfirmed = async (onConfirm: () => Promise<void>): Promise<boolean> => {
  if (!formCaps.value.allowMixedScheduling || !activeAdapter.value.checkMixedChannelRisk) {
    return true
  }
  if (!needsMixedChannelCheck()) {
    return true
  }
  if (antigravityMixedChannelConfirmed.value) {
    return true
  }
  if (!props.account) {
    return false
  }

  try {
    const result = await activeAdapter.value.checkMixedChannelRisk({
      platform: props.account.platform,
      group_ids: form.group_ids,
      account_id: props.account.id
    })
    if (!result.has_risk) {
      return true
    }
    openMixedChannelDialog({
      response: result,
      onConfirm: async () => {
        antigravityMixedChannelConfirmed.value = true
        await onConfirm()
      }
    })
    return false
  } catch (error: any) {
    const msg = activeAdapter.value.extractError
      ? activeAdapter.value.extractError(error, t('admin.accounts.failedToUpdate'))
      : (error.message || t('admin.accounts.failedToUpdate'))
    appStore.showError(msg)
    return false
  }
}

const formatDateTimeLocal = formatDateTimeLocalInput
const parseDateTimeLocal = parseDateTimeLocalInput

// Methods
const handleClose = () => {
  antigravityMixedChannelConfirmed.value = false
  clearMixedChannelDialog()
  emit('close')
}

const persistGrokMediaEligibility = async (accountID: number, updatedAccount: Account): Promise<Account> => {
  const updater = activeAdapter.value.updateGrokMediaEligibility
  if (
    !formCaps.value.allowGrokMediaEligibility ||
    !isGrokOAuthAccount.value ||
    grokMediaEligibilityMode.value === grokMediaEligibilityInitialMode.value ||
    typeof updater !== 'function'
  ) {
    return updatedAccount
  }

  try {
    const state = await updater(accountID, grokMediaEligibilityMode.value)
    grokMediaEligibilityState.value = state
    grokMediaEligibilityInitialMode.value = state.mode
    const nextExtra = { ...((updatedAccount.extra as Record<string, unknown> | undefined) || {}) }
    if (state.mode === 'auto') {
      delete nextExtra.grok_media_eligible
    } else {
      nextExtra.grok_media_eligible = state.mode === 'enabled'
    }
    updatedAccount.extra = nextExtra
  } catch (error: any) {
    appStore.showError(t('admin.accounts.grokMediaEligibility.partialSave'))
    try {
      const state = await loadGrokMediaEligibility(accountID)
      if (state) {
        const nextExtra = { ...((updatedAccount.extra as Record<string, unknown> | undefined) || {}) }
        if (state.mode === 'auto') delete nextExtra.grok_media_eligible
        else nextExtra.grok_media_eligible = state.mode === 'enabled'
        updatedAccount.extra = nextExtra
      }
    } catch {
      // The original save result remains useful even when the refresh fails.
    }
  }
  return updatedAccount
}

const submitUpdateAccount = async (accountID: number, updatePayload: Record<string, unknown>) => {
  submitting.value = true
  try {
    const payloadToSend = formCaps.value.allowProxy ? updatePayload : (() => {
      const cloned = { ...updatePayload }
      delete cloned.proxy_id
      return cloned
    })()
    let updatedAccount = await activeAdapter.value.updateAccount(accountID, withAntigravityConfirmFlag(payloadToSend))
    updatedAccount = await persistGrokMediaEligibility(accountID, updatedAccount)
    appStore.showSuccess(t('admin.accounts.accountUpdated'))
    emit('updated', updatedAccount)
    handleClose()
  } catch (error: any) {
    if (formCaps.value.allowMixedScheduling && error.status === 409 && error.error === 'mixed_channel_warning' && needsMixedChannelCheck()) {
      openMixedChannelDialog({
        message: error.message,
        onConfirm: async () => {
          antigravityMixedChannelConfirmed.value = true
          await submitUpdateAccount(accountID, updatePayload)
        }
      })
      return
    }
    const msg = activeAdapter.value.extractError
      ? activeAdapter.value.extractError(error, t('admin.accounts.failedToUpdate'))
      : (error.message || t('admin.accounts.failedToUpdate'))
    appStore.showError(msg)
  } finally {
    submitting.value = false
  }
}

const handleSubmit = async () => {
  if (!props.account) return
  const accountID = props.account.id

  if (
    form.status !== 'active' &&
    form.status !== formCaps.value.disabledStatusValue &&
    form.status !== 'error'
  ) {
    appStore.showError(t('admin.accounts.pleaseSelectStatus'))
    return
  }
	if (autoResetCreditEnabled.value) {
		if (
			(autoResetCredit5hEnabled.value && !validAutoResetThreshold(autoResetCredit5hThreshold.value)) ||
			(autoResetCredit7dEnabled.value && !validAutoResetThreshold(autoResetCredit7dThreshold.value))
		) {
			appStore.showError(t('admin.accounts.autoResetCredit.thresholdInvalid'))
			return
		}
		if (autoResetCreditExpiryEnabled.value && !validAutoResetExpiry()) {
			appStore.showError(t('admin.accounts.autoResetCredit.expiryInvalid'))
			return
		}
	}

  if (!ensureSubmittableAccountConcurrency(form.concurrency, concurrencyInputEl.value)) return

  const updatePayload: Record<string, unknown> = { ...form }
  try {
    // 后端期望 proxy_id: 0 表示清除代理，而不是 null
    if (updatePayload.proxy_id === null) {
      updatePayload.proxy_id = 0
    }
    if (form.expires_at === null) {
      updatePayload.expires_at = 0
    }
    // load_factor: 空值/NaN/0/负数 时发送 0（后端约定 <= 0 = 清除）
    const lf = form.load_factor
    if (lf == null || Number.isNaN(lf) || lf <= 0) {
      updatePayload.load_factor = 0
    }
    updatePayload.auto_pause_on_expired = autoPauseOnExpired.value
    if (props.account.type === 'apikey') {
      updatePayload.upstream_billing_probe_enabled = upstreamBillingAutoProbeEnabled.value
      updatePayload.upstream_billing_rate_sync_enabled = upstreamBillingRateSyncEnabled.value
      if (upstreamBillingRateSyncEnabled.value) {
        delete updatePayload.rate_multiplier
      }
    }
    if (!(props.account.type === 'apikey' && upstreamBillingRateSyncEnabled.value)) {
      const parsedRate = parsedAccountRateMultiplier.value
      if (parsedRate === null || parsedRate < 0 || parsedRate > 999999) {
        appStore.showError(t('admin.accounts.billingRateMultiplierInvalid'))
        return
      }
      updatePayload.rate_multiplier = parsedRate
    }

    // For apikey type, handle credentials update
    if (props.account.type === 'apikey' || props.account.type === 'cloudflare') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newBaseUrl = editBaseUrl.value.trim() || defaultBaseUrl.value
      const shouldApplyModelMapping = !(props.account.platform === 'openai' && openaiPassthroughEnabled.value)

      // Always update credentials for apikey type to handle model mapping changes
      const newCredentials: Record<string, unknown> = {
        ...currentCredentials
      }
      if (props.account.type === 'cloudflare') {
        const accountID = editCloudflareAccountID.value.trim()
        if (!/^[A-Za-z0-9_-]{8,64}$/.test(accountID)) {
          appStore.showError(t('admin.accounts.openai.cloudflareAccountIdInvalid'))
          return
        }
        delete newCredentials.base_url
        newCredentials.account_id = accountID
      } else {
        newCredentials.base_url = newBaseUrl
      }

      // 国产供应商：模式与协议写入凭据（决定额度/余额探测与转发端点/格式）。
      if (props.account.platform === 'gemini' && !isGeminiProtocolAccount.value) {
        delete newCredentials.api_protocol
        delete newCredentials.api_base_urls
      }
      if (isAdaptiveProtocolAccount.value && isAdaptiveProtocolPlatform(props.account.platform)) {
        if (isCNApiKeyAccount.value) {
          newCredentials.account_mode = editAccountMode.value
        }
        newCredentials.api_protocol = editApiProtocol.value
        if (editApiProtocol.value === 'adaptive') {
          const defaults = defaultCNAdaptiveBaseUrls(props.account.platform, editAccountMode.value)
          const protocolBaseUrls: Record<string, string> = {}
          for (const item of editAdaptiveProtocolOptions.value) {
            protocolBaseUrls[item.value] = (editAdaptiveBaseUrls.value[item.value] || defaults[item.value]).trim()
          }
          newCredentials.api_base_urls = protocolBaseUrls
          newCredentials.base_url = protocolBaseUrls.chat_completions || protocolBaseUrls.responses
        } else {
          delete newCredentials.api_base_urls
        }
        // 智谱团队版 Coding Plan：组织/项目 ID 写入凭据（非空才写，清空即移除回落个人版路径）
        if (props.account.platform === 'zhipu') {
          const org = editZhipuOrganization.value.trim()
          const project = editZhipuProject.value.trim()
          if (org) {
            newCredentials.zhipu_organization = org
            if (project) newCredentials.zhipu_project = project
            else delete newCredentials.zhipu_project
          } else {
            delete newCredentials.zhipu_organization
            delete newCredentials.zhipu_project
          }
        }
      }

      // Handle API key
      // 后端响应已脱敏：currentCredentials 不会再包含 api_key 原文。
      // 用户填入新值则覆盖；留空时优先看 credentials_status.has_api_key；
      // 若后端尚未升级（无 credentials_status），回退读旧结构 currentCredentials.api_key。
      // 两者都无才报错。
      const hasExistingApiKey =
        props.account.credentials_status?.has_api_key ?? Boolean(currentCredentials.api_key)
      if (hasPendingApiKeyEdit.value) {
        newCredentials.api_key = editApiKey.value.trim()
      } else if (!hasExistingApiKey) {
        appStore.showError(t('admin.accounts.apiKeyIsRequired'))
        return
      }

      // Add model mapping if configured（OpenAI 开启自动透传时保留现有映射，不再编辑）
      if (shouldApplyModelMapping) {
        const modelMapping = buildModelRestrictionMapping()
        if (modelMapping) {
          newCredentials.model_mapping = modelMapping
        } else {
          delete newCredentials.model_mapping
        }
      } else if (currentCredentials.model_mapping) {
        newCredentials.model_mapping = currentCredentials.model_mapping
      }
      if (props.account.platform === 'openai') {
        applyOpenAIEndpointCapabilities(newCredentials)
        const compactModelMapping = buildModelMappingObject('mapping', [], openAICompactModelMappings.value)
        if (compactModelMapping) {
          newCredentials.compact_model_mapping = compactModelMapping
        } else {
          delete newCredentials.compact_model_mapping
        }
      }

      // Add pool mode if enabled
      if (poolModeEnabled.value) {
        newCredentials.pool_mode = true
        newCredentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
        const parsedRetryStatusCodes = parsePoolModeRetryStatusCodes(poolModeRetryStatusCodesInput.value)
        if (parsedRetryStatusCodes.length > 0) {
          newCredentials.pool_mode_retry_status_codes = parsedRetryStatusCodes
        } else {
          delete newCredentials.pool_mode_retry_status_codes
        }
      } else {
        delete newCredentials.pool_mode
        delete newCredentials.pool_mode_retry_count
        delete newCredentials.pool_mode_retry_status_codes
      }

      // Add custom error codes if enabled
      if (customErrorCodesEnabled.value) {
        newCredentials.custom_error_codes_enabled = true
        newCredentials.custom_error_codes = [...selectedErrorCodes.value]
      } else {
        delete newCredentials.custom_error_codes_enabled
        delete newCredentials.custom_error_codes
      }

      // Add header override if enabled for this API-key platform
      if (isHeaderOverrideCapable(props.account.platform, props.account.type)) {
        if (headerOverrideEnabled.value) {
          const headerError = validateHeaderOverrideRows(headerOverrideRows.value, {
            allowVariables: headerOverrideAllowVariables.value
          })
          if (headerError) {
            appStore.showError(t(`admin.accounts.headerOverride.${headerError}`))
            return
          }
        }
        applyHeaderOverride(newCredentials, headerOverrideEnabled.value, headerOverrideRows.value, 'edit')
      }

      // Add intercept warmup requests setting
      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      applyAccountSchedulingThresholdOverridePatch(newCredentials, currentCredentials)
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      applyGeminiCacheSettings(newCredentials, geminiCacheSettings.value, props.account.platform, !geminiUseCustomProtocol.value)
      updatePayload.credentials = newCredentials
    } else if (props.account.type === 'upstream') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      newCredentials.base_url = editBaseUrl.value.trim()

      if (hasPendingApiKeyEdit.value) {
        newCredentials.api_key = editApiKey.value.trim()
      }

      // Add intercept warmup requests setting
      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')

      applyAccountSchedulingThresholdOverridePatch(newCredentials, currentCredentials)
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else if ((props.account.platform === 'gemini' || props.account.platform === 'anthropic') && props.account.type === 'service_account') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      if (!editVertexProjectId.value.trim()) {
        appStore.showError(t('admin.accounts.vertexSaJsonMissingProjectId'))
        return
      }
      if (!editVertexClientEmail.value.trim()) {
        appStore.showError(t('admin.accounts.vertexSaJsonMissingClientEmail'))
        return
      }
      if (!editVertexLocation.value.trim()) {
        appStore.showError(t('admin.accounts.vertexLocationRequired'))
        return
      }

      // SA JSON 已脱敏不再随 credentials 返回，存在性优先读 credentials_status。
      // 若后端尚未升级（无 credentials_status），回退读旧结构 service_account_json / service_account。
      const credentialsStatus = props.account.credentials_status
      const hasExistingServiceAccountJson = credentialsStatus
        ? Boolean(
            credentialsStatus.has_service_account_json || credentialsStatus.has_service_account
          )
        : Boolean(currentCredentials.service_account_json || currentCredentials.service_account)
      if (!hasExistingServiceAccountJson) {
        appStore.showError(t('admin.accounts.vertexSaJsonRequired'))
        return
      }
      newCredentials.project_id = editVertexProjectId.value.trim()
      newCredentials.client_email = editVertexClientEmail.value.trim()
      newCredentials.location = editVertexLocation.value.trim()
      newCredentials.tier_id = 'vertex'

      // Add model mapping if configured
      const modelMapping = buildModelRestrictionMapping()
      if (modelMapping) {
        newCredentials.model_mapping = modelMapping
      } else {
        delete newCredentials.model_mapping
      }

      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      applyAccountSchedulingThresholdOverridePatch(newCredentials, currentCredentials)
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else if (props.account.type === 'bedrock') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      newCredentials.aws_region = editBedrockRegion.value.trim()
      if (editBedrockForceGlobal.value) {
        newCredentials.aws_force_global = 'true'
      } else {
        delete newCredentials.aws_force_global
      }

      if (isBedrockAPIKeyMode.value) {
        // API Key mode: only update api_key if user provided new value
        if (editBedrockApiKeyValue.value.trim()) {
          newCredentials.api_key = editBedrockApiKeyValue.value.trim()
        }
      } else {
        // SigV4 mode
        newCredentials.aws_access_key_id = editBedrockAccessKeyId.value.trim()
        if (editBedrockSecretAccessKey.value.trim()) {
          newCredentials.aws_secret_access_key = editBedrockSecretAccessKey.value.trim()
        }
        if (editBedrockSessionToken.value.trim()) {
          newCredentials.aws_session_token = editBedrockSessionToken.value.trim()
        }
      }

      // Pool mode
      if (poolModeEnabled.value) {
        newCredentials.pool_mode = true
        newCredentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
        const parsedRetryStatusCodes = parsePoolModeRetryStatusCodes(poolModeRetryStatusCodesInput.value)
        if (parsedRetryStatusCodes.length > 0) {
          newCredentials.pool_mode_retry_status_codes = parsedRetryStatusCodes
        } else {
          delete newCredentials.pool_mode_retry_status_codes
        }
      } else {
        delete newCredentials.pool_mode
        delete newCredentials.pool_mode_retry_count
        delete newCredentials.pool_mode_retry_status_codes
      }

      // Model mapping
      const modelMapping = buildModelRestrictionMapping()
      if (modelMapping) {
        newCredentials.model_mapping = modelMapping
      } else {
        delete newCredentials.model_mapping
      }

      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      applyAccountSchedulingThresholdOverridePatch(newCredentials, currentCredentials)
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else {
      // For oauth/setup-token types, only update intercept_warmup_requests if changed
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      applyAccountSchedulingThresholdOverridePatch(newCredentials, currentCredentials)
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    }

    // OpenAI/Grok OAuth: persist model mapping to credentials
    if ((props.account.platform === 'openai' || props.account.platform === 'grok') && props.account.type === 'oauth') {
      const currentCredentials = isSparkShadow.value
        ? {}
        : (updatePayload.credentials as Record<string, unknown>) ||
          ((props.account.credentials as Record<string, unknown>) || {})
      const newCredentials: Record<string, unknown> = { ...currentCredentials }
      if (props.account.platform === 'openai') {
        applyOpenAIModelMappingCredentials(newCredentials)
      } else {
        const modelMapping = buildModelRestrictionMapping()
        if (modelMapping) {
          newCredentials.model_mapping = modelMapping
        } else {
          delete newCredentials.model_mapping
        }
      }

      updatePayload.credentials = newCredentials
    }

    // Grok OAuth: 自定义上游地址 + 请求头覆写。base_url 仅改写转发端点，
    // OAuth 授权与令牌刷新链路不读取该值；关闭开关即恢复默认官方网关。
    if (props.account.platform === 'grok' && props.account.type === 'oauth') {
      const currentCredentials =
        (updatePayload.credentials as Record<string, unknown>) ||
        ((props.account.credentials as Record<string, unknown>) || {})
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      if (grokOAuthCustomBaseUrlEnabled.value) {
        const trimmedBaseUrl = grokOAuthBaseUrl.value.trim()
        if (!trimmedBaseUrl) {
          appStore.showError(t('admin.accounts.grokCustomBaseUrl.required'))
          return
        }
        if (!/^https?:\/\//i.test(trimmedBaseUrl)) {
          appStore.showError(t('admin.accounts.grokCustomBaseUrl.invalid'))
          return
        }
        newCredentials.base_url = trimmedBaseUrl
      } else {
        delete newCredentials.base_url
      }

      if (headerOverrideEnabled.value) {
        const headerError = validateHeaderOverrideRows(headerOverrideRows.value, {
          allowVariables: headerOverrideAllowVariables.value
        })
        if (headerError) {
          appStore.showError(t(`admin.accounts.headerOverride.${headerError}`))
          return
        }
      }
      applyHeaderOverride(newCredentials, headerOverrideEnabled.value, headerOverrideRows.value, 'edit')

      updatePayload.credentials = newCredentials

      const newExtra: Record<string, unknown> = {
        ...((props.account.extra as Record<string, unknown>) || {})
      }
      // Persist both states so a disabled account remains opted out when the
      // backend applies the default-enabled policy to missing values.
      newExtra[GROK_CLIENT_TOOL_CACHE_EXTRA_KEY] = grokClientToolCacheEnabled.value
      updatePayload.extra = newExtra
    }

    // OpenAI: 手动覆盖订阅档位 plan_type（Plus / Pro 20x / Pro 5x / Business Standard / Business Premium / Free）。
    // 仅 OAuth 非影子账号：
    // 影子账号凭据由母账号管理(且后端会 sanitize),setup-token 无订阅调度语义。
    if (props.account.platform === 'openai' && props.account.type === 'oauth' && !isSparkShadow.value) {
      const currentCredentials = (updatePayload.credentials as Record<string, unknown>) ||
        ((props.account.credentials as Record<string, unknown>) || {})
      updatePayload.credentials = applyPlanType({ ...currentCredentials }, editPlanType.value)
    }

    // Antigravity: persist model mapping to credentials (applies to all antigravity types)
    // Antigravity 只支持映射模式
    if (props.account.platform === 'antigravity') {
      const currentCredentials = (updatePayload.credentials as Record<string, unknown>) ||
        ((props.account.credentials as Record<string, unknown>) || {})
      const newCredentials: Record<string, unknown> = { ...currentCredentials }
      if (props.account.type === 'oauth') {
        applyAntigravityProjectID(newCredentials, antigravityProjectId.value, 'edit')
      }

      // 移除旧字段
      delete newCredentials.model_whitelist
      delete newCredentials.model_mapping

      // 只使用映射模式
      const antigravityModelMapping = buildModelMappingObject(
        'mapping',
        [],
        antigravityModelMappings.value
      )
      if (antigravityModelMapping) {
        newCredentials.model_mapping = antigravityModelMapping
      }

      updatePayload.credentials = newCredentials
    }

    // For antigravity accounts, handle mixed_scheduling and allow_overages in extra
    if (props.account.platform === 'antigravity') {
      const currentExtra = (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (mixedScheduling.value) {
        newExtra.mixed_scheduling = true
      } else {
        delete newExtra.mixed_scheduling
      }
      if (allowOverages.value) {
        newExtra.allow_overages = true
      } else {
        delete newExtra.allow_overages
      }
      updatePayload.extra = newExtra
    }

    // For Anthropic OAuth/SetupToken accounts, handle quota control settings in extra
    if (props.account.platform === 'anthropic' && (props.account.type === 'oauth' || props.account.type === 'setup-token')) {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }

      // Window cost limit settings
      if (windowCostEnabled.value && windowCostLimit.value != null && windowCostLimit.value > 0) {
        newExtra.window_cost_limit = windowCostLimit.value
        newExtra.window_cost_sticky_reserve = windowCostStickyReserve.value ?? 10
      } else {
        delete newExtra.window_cost_limit
        delete newExtra.window_cost_sticky_reserve
      }

      // Session limit settings
      if (sessionLimitEnabled.value && maxSessions.value != null && maxSessions.value > 0) {
        newExtra.max_sessions = maxSessions.value
        newExtra.session_idle_timeout_minutes = sessionIdleTimeout.value ?? 5
      } else {
        delete newExtra.max_sessions
        delete newExtra.session_idle_timeout_minutes
      }

      // RPM limit settings
      if (rpmLimitEnabled.value) {
        const DEFAULT_BASE_RPM = 15
        newExtra.base_rpm = (baseRpm.value != null && baseRpm.value > 0)
          ? baseRpm.value
          : DEFAULT_BASE_RPM
        newExtra.rpm_strategy = rpmStrategy.value
        if (rpmStickyBuffer.value != null && rpmStickyBuffer.value > 0) {
          newExtra.rpm_sticky_buffer = rpmStickyBuffer.value
        } else {
          delete newExtra.rpm_sticky_buffer
        }
      } else {
        delete newExtra.base_rpm
        delete newExtra.rpm_strategy
        delete newExtra.rpm_sticky_buffer
      }

      // UMQ mode（独立于 RPM 保存）
      if (userMsgQueueMode.value) {
        newExtra.user_msg_queue_mode = userMsgQueueMode.value
      } else {
        delete newExtra.user_msg_queue_mode
      }
      delete newExtra.user_msg_queue_enabled  // 清理旧字段

      // TLS fingerprint setting
      if (tlsFingerprintEnabled.value) {
        newExtra.enable_tls_fingerprint = true
        if (tlsFingerprintProfileId.value) {
          newExtra.tls_fingerprint_profile_id = tlsFingerprintProfileId.value
        } else {
          delete newExtra.tls_fingerprint_profile_id
        }
      } else {
        delete newExtra.enable_tls_fingerprint
        delete newExtra.tls_fingerprint_profile_id
      }

      // Session ID masking setting
      if (sessionIdMaskingEnabled.value) {
        newExtra.session_id_masking_enabled = true
      } else {
        delete newExtra.session_id_masking_enabled
      }

      // Cache TTL override setting
      if (cacheTTLOverrideEnabled.value) {
        newExtra.cache_ttl_override_enabled = true
        newExtra.cache_ttl_override_target = cacheTTLOverrideTarget.value
      } else {
        delete newExtra.cache_ttl_override_enabled
        delete newExtra.cache_ttl_override_target
      }

      // Custom base URL relay setting
      if (customBaseUrlEnabled.value && customBaseUrl.value.trim()) {
        newExtra.custom_base_url_enabled = true
        newExtra.custom_base_url = customBaseUrl.value.trim()
      } else {
        delete newExtra.custom_base_url_enabled
        delete newExtra.custom_base_url
      }

      updatePayload.extra = newExtra
    }

    // For Anthropic API Key accounts, handle passthrough mode + web search emulation in extra
    if (props.account.platform === 'anthropic' && props.account.type === 'apikey') {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (anthropicPassthroughEnabled.value) {
        newExtra.anthropic_passthrough = true
      } else {
        delete newExtra.anthropic_passthrough
      }
      if (anthropicAPIKeyAuthScheme.value === 'authorization_bearer') {
        newExtra.anthropic_apikey_auth_scheme = 'authorization_bearer'
      } else {
        delete newExtra.anthropic_apikey_auth_scheme
      }
      if (webSearchEmulationMode.value === 'default') {
        delete newExtra.web_search_emulation
      } else {
        newExtra.web_search_emulation = webSearchEmulationMode.value
      }
      updatePayload.extra = newExtra
    }

    // For OpenAI OAuth/SetupToken/API Key accounts, handle passthrough mode in extra
    if (props.account.platform === 'openai' && (props.account.type === 'oauth' || props.account.type === 'setup-token' || props.account.type === 'apikey')) {
      const currentExtra = (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      const hadCodexCLIOnlyEnabled = currentExtra.codex_cli_only === true
      if (props.account.type === 'oauth' || props.account.type === 'setup-token') {
        newExtra.openai_oauth_responses_websockets_v2_mode = openaiOAuthResponsesWebSocketV2Mode.value
        newExtra.openai_oauth_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiOAuthResponsesWebSocketV2Mode.value)
      } else if (props.account.type === 'apikey') {
        newExtra.openai_apikey_responses_websockets_v2_mode = openaiAPIKeyResponsesWebSocketV2Mode.value
        newExtra.openai_apikey_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiAPIKeyResponsesWebSocketV2Mode.value)
      }
      delete newExtra.responses_websockets_v2_enabled
      delete newExtra.openai_ws_enabled
      if (openaiPassthroughEnabled.value) {
        newExtra.openai_passthrough = true
      } else {
        delete newExtra.openai_passthrough
        delete newExtra.openai_oauth_passthrough
      }
      // 缺省即保留 namespace，不写空值，避免 extra 里堆积默认项
      if (props.account.type === 'oauth' && openaiFlattenNamespacesEnabled.value) {
        newExtra.openai_responses_flatten_namespaces = true
      } else {
        delete newExtra.openai_responses_flatten_namespaces
      }
      if (isSparkShadow.value) {
        delete newExtra.openai_long_context_billing_enabled
      } else {
        newExtra.openai_long_context_billing_enabled = openAILongContextBillingEnabled.value
      }
      if (openAICompactMode.value === 'auto') {
        delete newExtra.openai_compact_mode
      } else {
        newExtra.openai_compact_mode = openAICompactMode.value
      }
      applyOpenAIImageSizeTiersToExtra(newExtra, openAIImageSizeTiers.value)
		if (props.account.type === 'apikey') {
        if (!openAITextGenerationCapabilityEnabled.value || openAIResponsesMode.value === 'auto') {
          delete newExtra.openai_responses_mode
        } else {
          newExtra.openai_responses_mode = openAIResponsesMode.value
        }
        if (openAIImagesUrlToB64JsonEnabled.value) {
          newExtra.images_url_to_b64_json = true
        } else {
          delete newExtra.images_url_to_b64_json
        }
        if (ignoreDefaultTierDowngrade.value) {
          newExtra[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY] = true
        } else {
          delete newExtra[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY]
        }
		}
		if (autoPause5hThreshold.value != null && autoPause5hThreshold.value > 0) {
			newExtra.auto_pause_5h_threshold = autoPause5hThreshold.value / 100
		} else {
			delete newExtra.auto_pause_5h_threshold
		}
		if (autoPause7dThreshold.value != null && autoPause7dThreshold.value > 0) {
			newExtra.auto_pause_7d_threshold = autoPause7dThreshold.value / 100
		} else {
			delete newExtra.auto_pause_7d_threshold
		}
		if (autoPause5hDisabled.value) {
			newExtra.auto_pause_5h_disabled = true
		} else {
			delete newExtra.auto_pause_5h_disabled
		}
		if (autoPause7dDisabled.value) {
			newExtra.auto_pause_7d_disabled = true
		} else {
			delete newExtra.auto_pause_7d_disabled
		}
		if (props.account.type === 'oauth' && !isSparkShadow.value) {
			newExtra.auto_reset_credit_enabled = autoResetCreditEnabled.value
			newExtra.auto_reset_credit_5h_disabled = !autoResetCredit5hEnabled.value
			newExtra.auto_reset_credit_7d_disabled = !autoResetCredit7dEnabled.value
			newExtra.auto_reset_credit_5h_threshold = validAutoResetThreshold(autoResetCredit5hThreshold.value) ? autoResetCredit5hThreshold.value / 100 : 1
			newExtra.auto_reset_credit_7d_threshold = validAutoResetThreshold(autoResetCredit7dThreshold.value) ? autoResetCredit7dThreshold.value / 100 : 1
			newExtra.auto_reset_credit_expiry_enabled = autoResetCreditExpiryEnabled.value
			newExtra.auto_reset_credit_expiry_minutes = validAutoResetExpiry() ? autoResetCreditExpiryMinutes.value : 60
		}
		// 运行态只允许后端服务更新，账号编辑不得回写旧状态。
		delete newExtra.codex_auto_reset_credit_state

		delete newExtra.codex_image_generation_bridge_enabled
      switch (codexImageToolMode.value) {
        case 'enabled':
        case 'disabled':
          newExtra.codex_image_generation_bridge = codexImageToolMode.value === 'enabled'
          delete newExtra.codex_image_generation_explicit_tool_policy
          break
        case 'block':
          newExtra.codex_image_generation_explicit_tool_policy = 'strip'
          delete newExtra.codex_image_generation_bridge
          break
        default:
          delete newExtra.codex_image_generation_bridge
          delete newExtra.codex_image_generation_explicit_tool_policy
      }

      if (props.account.type === 'oauth' || props.account.type === 'setup-token') {
        if (codexCLIOnlyEnabled.value) {
          newExtra.codex_cli_only = true
        } else if (hadCodexCLIOnlyEnabled) {
          // 关闭时显式写 false，避免 extra 为空被后端忽略导致旧值无法清除
          newExtra.codex_cli_only = false
        } else {
          delete newExtra.codex_cli_only
        }
        // Claude Code 插件放行已迁移到全局 codex_cli_only_whitelist，编辑时清理废弃账号级快捷字段。
        delete newExtra.codex_cli_only_allowed_clients
        if (codexCLIOnlyEnabled.value && codexCLIOnlyAppServerEnabled.value) {
          newExtra.codex_cli_only_allow_app_server = true
        } else {
          delete newExtra.codex_cli_only_allow_app_server
        }
      }

      // 指纹收敛模式：默认 off（不写入）；device/session/full 是显式 opt-in，
      // 必须落键，否则管理员的选择会被后端当作"未设置"而回落到 off（#5610）。
      if (props.account.type === 'oauth') {
        if (codexFingerprintMode.value !== 'off') {
          newExtra.codex_fingerprint_mode = codexFingerprintMode.value
        } else {
          delete newExtra.codex_fingerprint_mode
        }
      }

      updatePayload.extra = newExtra
    }

    // For apikey/bedrock/service_account accounts, handle quota_limit in extra
    if (supportsAccountQuota(props.account.type) || props.account.type === 'cloudflare') {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) ||
        (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (props.account.type === 'apikey') {
        delete newExtra.upstream_billing_probe_enabled
        delete newExtra.upstream_billing_rate_sync_enabled
      }
      // Total quota
      if (editQuotaLimit.value != null && editQuotaLimit.value > 0) {
        newExtra.quota_limit = editQuotaLimit.value
      } else {
        delete newExtra.quota_limit
      }
      // Daily quota
      if (editQuotaDailyLimit.value != null && editQuotaDailyLimit.value > 0) {
        newExtra.quota_daily_limit = editQuotaDailyLimit.value
      } else {
        delete newExtra.quota_daily_limit
        delete newExtra.quota_daily_used
        delete newExtra.quota_daily_start
      }
      // Weekly quota
      if (editQuotaWeeklyLimit.value != null && editQuotaWeeklyLimit.value > 0) {
        newExtra.quota_weekly_limit = editQuotaWeeklyLimit.value
      } else {
        delete newExtra.quota_weekly_limit
        delete newExtra.quota_weekly_used
        delete newExtra.quota_weekly_start
      }
      // Quota reset mode config
      if (editDailyResetMode.value === 'fixed') {
        newExtra.quota_daily_reset_mode = 'fixed'
        newExtra.quota_daily_reset_hour = editDailyResetHour.value ?? 0
      } else {
        delete newExtra.quota_daily_reset_mode
        delete newExtra.quota_daily_reset_hour
      }
      if (editWeeklyResetMode.value === 'fixed') {
        newExtra.quota_weekly_reset_mode = 'fixed'
        newExtra.quota_weekly_reset_day = editWeeklyResetDay.value ?? 1
        newExtra.quota_weekly_reset_hour = editWeeklyResetHour.value ?? 0
      } else {
        delete newExtra.quota_weekly_reset_mode
        delete newExtra.quota_weekly_reset_day
        delete newExtra.quota_weekly_reset_hour
      }
      if (editDailyResetMode.value === 'fixed' || editWeeklyResetMode.value === 'fixed') {
        newExtra.quota_reset_timezone = editResetTimezone.value || 'UTC'
      } else {
        delete newExtra.quota_reset_timezone
      }
      // Quota notify config
      if (formCaps.value.allowQuotaNotify) {
        writeQuotaNotifyToExtra(newExtra, 'update')
      }
      updatePayload.extra = newExtra
    }

    if (props.account.platform === 'openai' && props.account.type === 'apikey') {
      const extra = { ...((updatePayload.extra ?? props.account.extra ?? {}) as Record<string, unknown>) }
      if (copilotSDKEnabled.value) extra.openai_copilot_sdk = true
      else delete extra.openai_copilot_sdk
      updatePayload.extra = extra
    }

    // 上游ID头名与 0 输出识别/策略字段只在改动时写回 extra，避免用弹窗打开时的快照覆盖运行态键。
    const nextUpstreamRequestIdHeader = upstreamRequestIdHeader.value.trim()
    const nextZeroOutputPolicy = normalizeZeroOutputClientCancelPolicy(zeroOutputClientCancelPolicy.value)
    const nextRelayKeepaliveEvents = normalizeRelayKeepaliveEvents(relayKeepaliveEvents.value)
    const nextVendorFingerprint = normalizeVendorFingerprint(upstreamVendorFingerprint.value)
    const upstreamHeaderDirty = nextUpstreamRequestIdHeader !== readUpstreamRequestIdHeader(props.account.extra)
    const zeroOutputPolicyDirty = nextZeroOutputPolicy !== readZeroOutputClientCancelPolicy(props.account.extra)
    const relayKeepaliveDirty = !stringArraysEqual(nextRelayKeepaliveEvents, readRelayKeepaliveEvents(props.account.extra))
    const vendorFingerprintDirty = nextVendorFingerprint !== readUpstreamVendorFingerprint(props.account.extra)
    if (upstreamHeaderDirty || zeroOutputPolicyDirty || relayKeepaliveDirty || vendorFingerprintDirty) {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (upstreamHeaderDirty) {
        if (nextUpstreamRequestIdHeader) newExtra.upstream_request_id_header = nextUpstreamRequestIdHeader
        else delete newExtra.upstream_request_id_header
      }
      if (zeroOutputPolicyDirty) {
        if (nextZeroOutputPolicy) newExtra.zero_output_client_cancel_policy = nextZeroOutputPolicy
        else delete newExtra.zero_output_client_cancel_policy
      }
      if (relayKeepaliveDirty) {
        if (nextRelayKeepaliveEvents.length > 0) newExtra.relay_keepalive_events = nextRelayKeepaliveEvents
        else delete newExtra.relay_keepalive_events
      }
      if (vendorFingerprintDirty) {
        if (nextVendorFingerprint) newExtra.upstream_vendor_fingerprint = nextVendorFingerprint
        else delete newExtra.upstream_vendor_fingerprint
      }
      updatePayload.extra = newExtra
    }

    if (props.account.type === 'apikey' && formCaps.value.allowModelWhitelistAutoSync) {
      const autoSyncDirty =
        modelAutoSyncEnabled.value !== initialModelAutoSyncEnabled.value ||
        modelAutoSyncIntervalHours.value !== initialModelAutoSyncIntervalHours.value
      if (autoSyncDirty) {
        const currentExtra = (updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}
        if (modelAutoSyncEnabled.value && modelAutoSyncIntervalHours.value === null) {
          // Follow global default: clear any explicit per-account override so global default_interval_hours applies.
          updatePayload.extra = {
            ...currentExtra,
            model_whitelist_auto_sync: null,
          }
        } else {
          updatePayload.extra = {
            ...currentExtra,
            model_whitelist_auto_sync: {
              enabled: modelAutoSyncEnabled.value,
              ...(modelAutoSyncIntervalHours.value !== null
                ? { interval_hours: Math.max(1, Math.min(720, Math.trunc(modelAutoSyncIntervalHours.value))) }
                : {}),
              mode: 'whitelist',
            },
          }
        }
      }
    }

    if (upstreamRateGuardConfig.value.enabled || initialHadUpstreamRateGuard.value) {
      const guard = upstreamRateGuardConfig.value
      const needsCustom = guard.mode === 'custom' || guard.mode === 'both'
      if (guard.enabled && needsCustom && (guard.max_rate_multiplier == null || !Number.isFinite(guard.max_rate_multiplier) || guard.max_rate_multiplier < 0)) {
        appStore.showError(t('admin.accounts.upstreamRateGuard.maxRateRequired'))
        return
      }
      const currentExtra = (updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}
      const payloadGuard: Record<string, unknown> = {
        enabled: guard.enabled,
        mode: guard.mode,
        auto_resume: guard.auto_resume !== false,
      }
      if (guard.max_rate_multiplier != null && Number.isFinite(guard.max_rate_multiplier) && guard.max_rate_multiplier >= 0) {
        payloadGuard.max_rate_multiplier = guard.max_rate_multiplier
      }
      updatePayload.extra = {
        ...currentExtra,
        upstream_rate_guard: payloadGuard,
      }
    }

    if (props.account?.type === 'apikey' && (upstreamBalanceAlertConfig.value.enabled || initialHadUpstreamBalanceAlert.value)) {
      const alertCfg = upstreamBalanceAlertConfig.value
      const notifyEmail = alertCfg.notify_email !== false
      const notifyBark = alertCfg.notify_bark !== false
      const autoPauseEnabled = alertCfg.enabled && alertCfg.auto_pause_enabled === true
      if (alertCfg.enabled) {
        if (alertCfg.threshold == null || !Number.isFinite(alertCfg.threshold) || alertCfg.threshold < 0 || alertCfg.threshold > 10000000) {
          appStore.showError(t('admin.accounts.upstreamBalanceAlert.thresholdRequired'))
          return
        }
        if (!notifyEmail && !notifyBark) {
          appStore.showError(t('admin.accounts.upstreamBalanceAlert.channelRequired'))
          return
        }
        if (
          autoPauseEnabled &&
          (alertCfg.auto_pause_threshold == null ||
            !Number.isFinite(alertCfg.auto_pause_threshold) ||
            alertCfg.auto_pause_threshold < 0 ||
            alertCfg.auto_pause_threshold > 10000000)
        ) {
          appStore.showError(t('admin.accounts.upstreamBalanceAlert.autoPauseThresholdRequired'))
          return
        }
      }
      const currentExtra = { ...((updatePayload.extra as Record<string, unknown>) || (props.account.extra as Record<string, unknown>) || {}) }
      delete currentExtra.upstream_balance_alert_state
      delete currentExtra.upstream_balance_pause
      const autoPauseConfirmCount =
        typeof alertCfg.auto_pause_confirm_count === 'number' && Number.isFinite(alertCfg.auto_pause_confirm_count)
          ? Math.max(1, Math.min(10, Math.round(alertCfg.auto_pause_confirm_count)))
          : 2
      const payloadAlert: Record<string, unknown> = {
        enabled: alertCfg.enabled,
        cooldown_minutes: typeof alertCfg.cooldown_minutes === 'number' && Number.isFinite(alertCfg.cooldown_minutes)
          ? Math.max(5, Math.min(10080, Math.round(alertCfg.cooldown_minutes)))
          : 60,
        notify_email: notifyEmail,
        notify_bark: notifyBark,
        auto_pause_enabled: autoPauseEnabled,
        auto_pause_confirm_count: autoPauseConfirmCount,
        auto_resume_enabled: alertCfg.auto_resume_enabled === true
      }
      if (alertCfg.threshold != null && Number.isFinite(alertCfg.threshold) && alertCfg.threshold >= 0) {
        payloadAlert.threshold = alertCfg.threshold
      }
      if (
        alertCfg.auto_pause_threshold != null &&
        Number.isFinite(alertCfg.auto_pause_threshold) &&
        alertCfg.auto_pause_threshold >= 0
      ) {
        payloadAlert.auto_pause_threshold = alertCfg.auto_pause_threshold
      }
      if (Array.isArray(alertCfg.custom_emails) && alertCfg.custom_emails.length > 0) {
        payloadAlert.custom_emails = alertCfg.custom_emails
      }
      updatePayload.extra = {
        ...currentExtra,
        upstream_balance_alert: payloadAlert,
      }
    }

    const canContinue = await ensureAntigravityMixedChannelConfirmed(async () => {
      await submitUpdateAccount(accountID, updatePayload)
    })
    if (!canContinue) {
      return
    }

    await submitUpdateAccount(accountID, updatePayload)
  } catch (error: any) {
    appStore.showError(error.message || t('admin.accounts.failedToUpdate'))
  }
}

// Handle mixed channel warning confirmation
const handleMixedChannelConfirm = async () => {
  const action = mixedChannelWarningAction.value
  if (!action) {
    clearMixedChannelDialog()
    return
  }
  clearMixedChannelDialog()
  submitting.value = true
  try {
    await action()
  } finally {
    submitting.value = false
  }
}

const handleMixedChannelCancel = () => {
  clearMixedChannelDialog()
}
// ── Section nav: one section at a time instead of one long scroll ──
// All sections stay mounted (v-show), so fields and the update payload are unchanged. A native
// submit that hits an invalid field in a hidden section switches to that section.
const EDIT_SECTION_KEYS = ['basic', 'credentials', 'models', 'network', 'forwarding', 'advanced'] as const
type EditSectionKey = (typeof EDIT_SECTION_KEYS)[number]
const editSection = ref<EditSectionKey>('basic')
const editSectionAvailable = ref<Record<EditSectionKey, boolean>>({ basic: true, credentials: true, models: true, network: true, forwarding: true, advanced: true })
const editShowsAll = ref(false)
const editFormRef = ref<HTMLFormElement | null>(null)
let editInvalidJumpPending = false

function editTourActive(): boolean {
  if (!getActivePinia()) return false
  try {
    return useOnboardingStore().isDriverActive()
  } catch {
    return false
  }
}
const showEditSection = (key: EditSectionKey) => editShowsAll.value || editSection.value === key
const editSectionTitles = computed<Record<EditSectionKey, string>>(() => ({
  basic: t('admin.accounts.formSections.basic'),
  credentials: t('admin.accounts.formSections.credentials'),
  models: t('admin.accounts.formSections.models'),
  network: t('admin.accounts.editSections.network'),
  forwarding: t('admin.accounts.editSections.forwarding'),
  advanced: t('admin.accounts.advancedOptions')
}))
const editSectionItems = computed(() =>
  EDIT_SECTION_KEYS.filter((key) => editSectionAvailable.value[key]).map((key) => ({ label: editSectionTitles.value[key], value: key }))
)
function refreshEditSections() {
  editShowsAll.value = editTourActive()
  const next = { ...editSectionAvailable.value }
  for (const key of EDIT_SECTION_KEYS) {
    const el = editFormRef.value?.querySelector<HTMLElement>(`[data-edit-section="${key}"]`)
    // A section is worth a tab only when it holds something besides headings. The dense sections
    // wrap their groups in a SettingPanel that is always rendered, so look inside it: a panel whose
    // groups were all hidden by their own conditions is an empty section too. A group counts as
    // soon as it rendered, whether it holds rows or another block (a quota card, a usage panel).
    next[key] = !el || Array.from(el.children).some((child) =>
      child.classList.contains('setting-panel') ? child.querySelector('.setting-group') !== null : child.tagName !== 'H4'
    )
  }
  editSectionAvailable.value = next
  if (!next[editSection.value]) editSection.value = 'basic'
}
function onEditSectionSelect(value: string | number | undefined) {
  if (!EDIT_SECTION_KEYS.includes(value as EditSectionKey)) return
  editSection.value = value as EditSectionKey
  nextTick(() => {
    let node = editFormRef.value?.parentElement ?? null
    while (node) {
      const overflow = getComputedStyle(node).overflowY
      if (overflow === 'auto' || overflow === 'scroll') { node.scrollTop = 0; return }
      node = node.parentElement
    }
  })
}
function onEditInvalid(event: Event) {
  if (editShowsAll.value || editInvalidJumpPending) return
  const key = (event.target as HTMLElement | null)?.closest<HTMLElement>('[data-edit-section]')?.dataset.editSection as EditSectionKey | undefined
  if (!key || key === editSection.value) return
  editInvalidJumpPending = true
  editSection.value = key
  nextTick(() => {
    const input = event.target as HTMLInputElement
    input.reportValidity?.()
    editInvalidJumpPending = false
  })
}
watch(editFormRef, (el) => { if (el) nextTick(refreshEditSections) })
watch(
  () => props.account?.id,
  () => {
    editSection.value = 'basic'
    nextTick(refreshEditSections)
  }
)
</script>

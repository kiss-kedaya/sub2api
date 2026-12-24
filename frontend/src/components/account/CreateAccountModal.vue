<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.createAccount')"
    width="wide"
    @close="handleClose"
  >
    <!-- Step indicator: platform/type → credentials → models/schedule → limits/network → confirm (→ OAuth) -->
    <UStepper
      :items="wizardStepperItems"
      :model-value="wizardStepperValue"
      :linear="false"
      size="sm"
      class="mb-6"
      @update:model-value="onWizardStepperSelect"
    />

    <!-- Step 1: Basic Info -->
    <form
      v-if="step === 1"
      id="create-account-form"
      ref="createFormRef"
      @submit.prevent="handleSubmit"
      @invalid.capture="onWizardInvalid"
      class="space-y-6"
    >

      <div v-show="showWizardStep(0)" data-wizard-step="0" class="space-y-6">
        <!-- Platform Selection - Segmented Control Style -->
        <div>
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.platform') }}</label>
          <div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-5" data-tour="account-form-platform">
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'anthropic'"
              :aria-pressed="form.platform === 'anthropic'"
              title="Anthropic"
              :ui="choiceCardUi"
              @click="form.platform = 'anthropic'"
            >
              <template #leading><PlatformIcon platform="anthropic" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'openai'"
              :aria-pressed="form.platform === 'openai'"
              title="OpenAI"
              :ui="choiceCardUi"
              @click="form.platform = 'openai'"
            >
              <template #leading><PlatformIcon platform="openai" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'gemini'"
              :aria-pressed="form.platform === 'gemini'"
              title="Gemini"
              :ui="choiceCardUi"
              @click="form.platform = 'gemini'"
            >
              <template #leading><PlatformIcon platform="gemini" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'antigravity'"
              :aria-pressed="form.platform === 'antigravity'"
              title="Antigravity"
              :ui="choiceCardUi"
              @click="form.platform = 'antigravity'"
            >
              <template #leading><PlatformIcon platform="antigravity" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'grok'"
              :aria-pressed="form.platform === 'grok'"
              title="Grok"
              :ui="choiceCardUi"
              @click="form.platform = 'grok'"
            >
              <template #leading><PlatformIcon platform="grok" size="lg" /></template>
            </UPageCard>
          </div>
          <!-- CN providers row: Kimi / Zhipu GLM / DeepSeek -->
          <div class="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-5">
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'kimi'"
              :aria-pressed="form.platform === 'kimi'"
              title="Kimi"
              :ui="choiceCardUi"
              @click="selectCNPlatform('kimi')"
            >
              <template #leading><PlatformIcon platform="kimi" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'zhipu'"
              :aria-pressed="form.platform === 'zhipu'"
              title="Zhipu GLM"
              :ui="choiceCardUi"
              @click="selectCNPlatform('zhipu')"
            >
              <template #leading><PlatformIcon platform="zhipu" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'deepseek'"
              :aria-pressed="form.platform === 'deepseek'"
              title="DeepSeek"
              :ui="choiceCardUi"
              @click="selectCNPlatform('deepseek')"
            >
              <template #leading><PlatformIcon platform="deepseek" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'minimax'"
              :aria-pressed="form.platform === 'minimax'"
              title="MiniMax"
              :ui="choiceCardUi"
              @click="selectCNPlatform('minimax')"
            >
              <template #leading><PlatformIcon platform="minimax" size="lg" /></template>
            </UPageCard>
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="form.platform === 'typesafe'"
              :aria-pressed="form.platform === 'typesafe'"
              icon="i-kubai-shield-check"
              title="TypeSafe / Jev"
              :ui="choiceCardUi"
              @click="selectTypeSafePlatform()"
            />
          </div>
        </div>

        <!-- Account Type Selection (Anthropic) -->
        <div v-if="form.platform === 'anthropic'">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.accountType') }}</label>
          <div class="mt-2 grid grid-cols-2 gap-3 sm:grid-cols-4" data-tour="account-form-type">
            <UPageCard
              v-if="formCaps.allowInteractiveOAuth"
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'oauth-based'"
              :aria-pressed="accountCategory === 'oauth-based'"
              icon="i-kubai-sparkles"
              :title="t('admin.accounts.claudeCode')"
              :description="t('admin.accounts.oauthSetupToken')"
              :ui="choiceCardUi"
              @click="accountCategory = 'oauth-based'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'apikey'"
              :aria-pressed="accountCategory === 'apikey'"
              icon="i-kubai-key"
              :title="t('admin.accounts.claudeConsole')"
              :description="t('admin.accounts.apiKey')"
              :ui="choiceCardUi"
              @click="accountCategory = 'apikey'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'bedrock'"
              :aria-pressed="accountCategory === 'bedrock'"
              icon="i-kubai-cloud"
              :title="t('admin.accounts.bedrockLabel')"
              :description="t('admin.accounts.bedrockDesc')"
              :ui="choiceCardUi"
              @click="accountCategory = 'bedrock'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'service_account'"
              :aria-pressed="accountCategory === 'service_account'"
              icon="i-kubai-cloud"
              :title="'Vertex'"
              :description="'Service Account'"
              :ui="choiceCardUi"
              @click="accountCategory = 'service_account'"
            />
  
          </div>
  
          <UAlert v-if="accountCategory === 'service_account'" color="neutral" variant="subtle" icon="i-kubai-info" :description="t('admin.accounts.vertexAnthropicHint')" class="mt-3" />
        </div>

        <!-- Account Type Selection (OpenAI) -->
        <div v-if="form.platform === 'openai'">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.accountType') }}</label>
          <div class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-3" data-tour="account-form-type">
            <UPageCard
              v-if="formCaps.allowInteractiveOAuth"
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'oauth-based'"
              :aria-pressed="accountCategory === 'oauth-based'"
              icon="i-kubai-key"
              :title="'OAuth'"
              :description="t('admin.accounts.types.chatgptOauth')"
              :ui="choiceCardUi"
              @click="accountCategory = 'oauth-based'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'apikey'"
              :aria-pressed="accountCategory === 'apikey'"
              icon="i-kubai-key"
              :title="'API Key'"
              :description="t('admin.accounts.types.responsesApi')"
              :ui="choiceCardUi"
              @click="accountCategory = 'apikey'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'cloudflare'"
              :aria-pressed="accountCategory === 'cloudflare'"
              icon="i-kubai-cloud"
              :title="'Cloudflare'"
              :description="t('admin.accounts.types.cloudflareWorkers')"
              :ui="choiceCardUi"
              @click="accountCategory = 'cloudflare'"
            />
  
          </div>
        </div>

        <!-- Account Type Selection (Grok) -->
        <div v-if="form.platform === 'grok'">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.accountType') }}</label>
          <div class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-2" data-tour="account-form-type">
            <UPageCard
              v-if="formCaps.allowInteractiveOAuth"
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'oauth-based'"
              :aria-pressed="accountCategory === 'oauth-based'"
              :title="'OAuth'"
              :description="t('admin.accounts.types.grokOauth')"
              :ui="choiceCardUi"
              @click="accountCategory = 'oauth-based'"
            >
              <template #leading><PlatformIcon platform="grok" size="lg" /></template>
            </UPageCard>
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'apikey'"
              :aria-pressed="accountCategory === 'apikey'"
              icon="i-kubai-key"
              :title="'API Key'"
              :description="t('admin.accounts.types.responsesApi')"
              :ui="choiceCardUi"
              data-testid="grok-account-type-api-key"
              @click="accountCategory = 'apikey'"
            />
          </div>
        </div>

        <!-- Account Mode Selection (Kimi / Zhipu / DeepSeek) -->
        <div v-if="isCNPlatform">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.accountMode.title') }}</label>
          <div class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-2" data-tour="account-form-mode">
            <!-- Pay-as-you-go (token balance) -->
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountMode === 'payg'"
              :aria-pressed="accountMode === 'payg'"
              icon="i-kubai-credit-card"
              :title="t('admin.accounts.cnProviders.accountMode.payg')"
              :description="t('admin.accounts.cnProviders.accountMode.paygDesc')"
              :ui="choiceCardUi"
              @click="accountMode = 'payg'"
            />
            <!-- Coding Plan (kimi / zhipu only — DeepSeek has no coding plan) -->
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountMode === 'coding'"
              :aria-pressed="accountMode === 'coding'"
              icon="i-kubai-zap"
              :title="t('admin.accounts.cnProviders.accountMode.coding')"
              :description="t('admin.accounts.cnProviders.accountMode.codingDesc')"
              :ui="choiceCardUi"
              v-if="form.platform !== 'deepseek'"
              @click="accountMode = 'coding'"
            />
          </div>
        </div>

        <!-- API Protocol Selection (Kimi / Zhipu / DeepSeek) -->
        <div v-if="isAdaptiveProtocolAccount" class="mt-4">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.apiProtocol.title') }}</label>
          <div class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-3">
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="apiProtocol === opt.value"
              :aria-pressed="apiProtocol === opt.value"
              :title="t(`admin.accounts.cnProviders.apiProtocol.${opt.labelKey}`)"
              :description="t(`admin.accounts.cnProviders.apiProtocol.${opt.labelKey}Desc`)"
              :ui="choiceCardUi"
              v-for="opt in cnProtocolOptions"
              :key="opt.value"
              @click="apiProtocol = opt.value"
            >
              <template #leading><Icon :name="opt.value === 'adaptive' ? 'swap' : opt.value === 'anthropic' ? 'sparkles' : opt.value === 'responses' ? 'terminal' : 'chat'" size="sm" /></template>
            </UPageCard>
          </div>
        </div>

        <!-- Account Type Selection (Gemini) -->
        <div v-if="form.platform === 'gemini'">
          <div class="flex items-center justify-between">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.accountType') }}</label>
            <UButton
              color="primary"
              variant="link"
              size="xs"
              icon="i-kubai-circle-help"
              type="button"
              @click="showGeminiHelpDialog = true"
            >{{ t('admin.accounts.gemini.helpButton') }}</UButton>
          </div>
          <div class="mt-2 grid grid-cols-2 gap-3 lg:grid-cols-3" data-tour="account-form-type">
            <UPageCard
              v-if="formCaps.allowInteractiveOAuth"
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'oauth-based'"
              :aria-pressed="accountCategory === 'oauth-based'"
              icon="i-kubai-key"
              :title="t('admin.accounts.gemini.accountType.oauthTitle')"
              :description="t('admin.accounts.gemini.accountType.oauthDesc')"
              :ui="choiceCardUi"
              @click="accountCategory = 'oauth-based'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'apikey'"
              :aria-pressed="accountCategory === 'apikey'"
              icon="i-kubai-key-round"
              :title="t('admin.accounts.gemini.accountType.apiKeyTitle')"
              :description="t('admin.accounts.gemini.accountType.apiKeyDesc')"
              :ui="choiceCardUi"
              @click="accountCategory = 'apikey'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="accountCategory === 'service_account'"
              :aria-pressed="accountCategory === 'service_account'"
              icon="i-kubai-cloud"
              :title="'Vertex'"
              :description="'Service Account'"
              :ui="choiceCardUi"
              @click="accountCategory = 'service_account'"
            />
          </div>
  
          <div
            v-if="accountCategory === 'apikey'"
            class="mt-3 text-xs text-muted"
          >
            <p>{{ t('admin.accounts.gemini.accountType.apiKeyNote') }}</p>
            <div class="mt-2 flex flex-wrap gap-2">
              <a
                :href="geminiHelpLinks.apiKey"
                class="font-medium text-primary hover:underline"
                target="_blank"
                rel="noreferrer"
              >
                {{ t('admin.accounts.gemini.accountType.apiKeyLink') }}
              </a>
            </div>
          </div>
  
          <UAlert v-if="accountCategory === 'service_account'" color="neutral" variant="subtle" icon="i-kubai-info" :description="t('admin.accounts.vertexGeminiHint')" class="mt-3" />
  
          <!-- OAuth Type Selection (only show when oauth-based is selected) -->
          <div v-if="accountCategory === 'oauth-based'" class="mt-4">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.oauth.gemini.oauthTypeLabel') }}</label>
            <div class="mt-2 grid grid-cols-2 gap-3">
              <!-- Google One OAuth -->
              <UPageCard
                as="button"
                type="button"
                variant="outline"
                :highlight="geminiOAuthType === 'google_one'"
                :aria-pressed="geminiOAuthType === 'google_one'"
                icon="i-kubai-user"
                :title="'Google One'"
                :description="t('admin.accounts.gemini.oauthType.googleOneDesc')"
                :ui="choiceCardUi"
                @click="handleSelectGeminiOAuthType('google_one')"
              >
                <template #default><div class="ms-8 mt-2"><div class="mt-2 flex flex-wrap gap-1">
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.individuals') }}
                    </UBadge>
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.noGcp') }}
                    </UBadge>
                  </div></div></template>
              </UPageCard>
  
              <!-- GCP Code Assist OAuth -->
              <UPageCard
                as="button"
                type="button"
                variant="outline"
                :highlight="geminiOAuthType === 'code_assist'"
                :aria-pressed="geminiOAuthType === 'code_assist'"
                icon="i-kubai-cloud"
                :title="'GCP Code Assist'"
                :description="t('admin.accounts.gemini.oauthType.codeAssistDesc')"
                :ui="choiceCardUi"
                @click="handleSelectGeminiOAuthType('code_assist')"
              >
                <template #default><div class="ms-8 mt-2"><div class="mt-1 text-xs text-muted">
                    {{ t('admin.accounts.gemini.oauthType.codeAssistRequirement') }}
                    <a
                      :href="geminiHelpLinks.gcpProject"
                      class="ml-1 text-primary hover:underline"
                      target="_blank"
                      rel="noreferrer"
                    >
                      {{ t('admin.accounts.gemini.oauthType.gcpProjectLink') }}
                    </a>
                  </div>
  <div class="mt-2 flex flex-wrap gap-1">
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.enterprise') }}
                    </UBadge>
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.highConcurrency') }}
                    </UBadge>
                  </div></div></template>
              </UPageCard>
            </div>
  
            <!-- Advanced Options Toggle -->
            <div class="mt-3">
              <UButton
                color="neutral"
                variant="link"
                size="sm"
                class="px-0"
                type="button"
                @click="showAdvancedOAuth = !showAdvancedOAuth"
              >
                <UIcon name="i-kubai-chevron-right" :class="['size-4 transition-transform', showAdvancedOAuth ? 'rotate-90' : '']" />
                <span>
                  {{
                    showAdvancedOAuth
                      ? t('admin.accounts.gemini.oauthType.hideAdvanced')
                      : t('admin.accounts.gemini.oauthType.showAdvanced')
                  }}
                </span>
              </UButton>
            </div>
  
            <!-- Custom OAuth Client (Advanced) -->
            <div v-if="showAdvancedOAuth" class="mt-3 group relative">
              <UPageCard
                as="button"
                type="button"
                variant="outline"
                :highlight="geminiOAuthType === 'ai_studio'"
                :aria-pressed="geminiOAuthType === 'ai_studio'"
                icon="i-kubai-sparkles"
                :title="t('admin.accounts.gemini.oauthType.customTitle')"
                :description="t('admin.accounts.gemini.oauthType.customDesc')"
                :ui="choiceCardUi"
                class="disabled:cursor-not-allowed disabled:opacity-60"
                :disabled="!geminiAIStudioOAuthEnabled"
                @click="handleSelectGeminiOAuthType('ai_studio')"
              >
                <template #default><div class="ms-8 mt-2"><div class="mt-1 text-xs text-muted">
                    {{ t('admin.accounts.gemini.oauthType.customRequirement') }}
                  </div>
  <div class="mt-2 flex flex-wrap gap-1">
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.orgManaged') }}
                    </UBadge>
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t('admin.accounts.gemini.oauthType.badges.adminRequired') }}
                    </UBadge>
                  </div>
  <span
                  v-if="!geminiAIStudioOAuthEnabled"
                  class="ml-auto shrink-0 rounded-sm bg-warning/10 px-2 py-0.5 text-xs text-warning"
                >
                  {{ t('admin.accounts.oauth.gemini.aiStudioNotConfiguredShort') }}
                </span></div></template>
              </UPageCard>
  
              <div
                v-if="!geminiAIStudioOAuthEnabled"
                class="pointer-events-none absolute right-0 top-full z-50 mt-2 w-80 max-w-[calc(100vw-2rem)] rounded-lg border border-warning/40 bg-default px-3 py-2 text-xs text-warning opacity-0 shadow-lg transition-opacity group-hover:opacity-100"
              >
                {{ t('admin.accounts.oauth.gemini.aiStudioNotConfiguredTip') }}
              </div>
            </div>
          </div>
  
          <!-- Tier selection (used as fallback when auto-detection is unavailable/fails) -->
          <div v-if="accountCategory !== 'service_account'" class="mt-4">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.gemini.tier.label') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.gemini.tier.label')"><span class="block">{{ t('admin.accounts.gemini.tier.hint') }}</span></HelpTooltip></label>
            <div class="mt-2">
              <Select
                v-if="geminiOAuthType === 'google_one'"
                v-model="geminiTierGoogleOne"
                :options="[
                  { value: 'google_one_free', label: t('admin.accounts.gemini.tier.googleOne.free') },
                  { value: 'google_ai_pro', label: t('admin.accounts.gemini.tier.googleOne.pro') },
                  { value: 'google_ai_ultra', label: t('admin.accounts.gemini.tier.googleOne.ultra') }
                ]"
              />
  
              <Select
                v-else-if="geminiOAuthType === 'code_assist'"
                v-model="geminiTierGcp"
                :options="[
                  { value: 'gcp_standard', label: t('admin.accounts.gemini.tier.gcp.standard') },
                  { value: 'gcp_enterprise', label: t('admin.accounts.gemini.tier.gcp.enterprise') }
                ]"
              />
  
              <Select
                v-else
                v-model="geminiTierAIStudio"
                :options="[
                  { value: 'aistudio_free', label: t('admin.accounts.gemini.tier.aiStudio.free') },
                  { value: 'aistudio_paid', label: t('admin.accounts.gemini.tier.aiStudio.paid') }
                ]"
              />
            </div>
            
          </div>
        </div>

        <!-- Account Type Selection (Antigravity - OAuth or Upstream) -->
        <div v-if="form.platform === 'antigravity'">
          <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.accountType') }}</label>
          <div class="mt-2 grid grid-cols-2 gap-3">
            <UPageCard
              v-if="formCaps.allowInteractiveOAuth"
              as="button"
              type="button"
              variant="outline"
              :highlight="antigravityAccountType === 'oauth'"
              :aria-pressed="antigravityAccountType === 'oauth'"
              icon="i-kubai-key"
              :title="'OAuth'"
              :description="t('admin.accounts.types.antigravityOauth')"
              :ui="choiceCardUi"
              @click="antigravityAccountType = 'oauth'"
            />
  
            <UPageCard
              as="button"
              type="button"
              variant="outline"
              :highlight="antigravityAccountType === 'upstream'"
              :aria-pressed="antigravityAccountType === 'upstream'"
              icon="i-kubai-cloud"
              :title="'API Key'"
              :description="t('admin.accounts.types.antigravityApikey')"
              :ui="choiceCardUi"
              @click="antigravityAccountType = 'upstream'"
            />
          </div>
        </div>

        <!-- Add Method (only for Anthropic OAuth-based type) -->
        <UFormField v-if="form.platform === 'anthropic' && isOAuthFlow" :label="t('admin.accounts.addMethod')">
          <URadioGroup
            v-model="addMethod"
            :items="[
              { label: t('admin.accounts.types.oauth'), value: 'oauth' },
              { label: t('admin.accounts.setupTokenLongLived'), value: 'setup-token' }
            ]"
            orientation="horizontal"
            :ui="{ fieldset: 'flex-wrap gap-x-4 gap-y-2' }"
            class="mt-2"
          />
        </UFormField>

        <h4 class="text-sm font-semibold text-highlighted">{{ t('admin.accounts.formSections.basic') }}</h4>

        <UFormField :label="t('admin.accounts.accountName')">
          <UInput
            v-model="form.name"
            type="text"
            :required="!isGrokSSOInputMethod"
            :placeholder="t('admin.accounts.enterAccountName')"
            data-tour="account-form-name"
            class="w-full"
          />
        </UFormField>

        <HintFormField :label="t('admin.accounts.notes')" :hint="t('admin.accounts.notesHint')">
          <UTextarea
            :rows="3"
            v-model="form.notes"
            :placeholder="t('admin.accounts.notesPlaceholder')"
            class="w-full"
          ></UTextarea>
        </HintFormField>
      </div>
      <div v-if="shouldMountWizardStep(1)" v-show="showWizardStep(1)" data-wizard-step="1" class="space-y-6">
        <HintFormField v-if="form.platform === 'antigravity' && antigravityAccountType === 'oauth'" :label="t('admin.accounts.antigravityProjectIdLabel')" :hint="t('admin.accounts.antigravityProjectIdHint')">
          <UInput
            v-model="antigravityProjectId"
            data-testid="antigravity-project-id-input"
            type="text"
            :placeholder="t('admin.accounts.antigravityProjectIdPlaceholder')"
            class="w-full font-mono"
          />
        </HintFormField>

        <!-- Zhipu 团队版 Coding Plan：组织/项目 ID（可选，填写后额度探测走团队版端点） -->
        <div v-if="form.platform === 'zhipu' && accountMode === 'coding'" class="mt-4">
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
              <UInput v-model="zhipuOrganization" type="text" :placeholder="t('admin.accounts.cnProviders.zhipuTeam.organizationPlaceholder')" class="w-full" />
            </UFormField>
            <UFormField :label="t('admin.accounts.cnProviders.zhipuTeam.project')">
              <UInput v-model="zhipuProject" type="text" :placeholder="t('admin.accounts.cnProviders.zhipuTeam.projectPlaceholder')" class="w-full" />
            </UFormField>
          </div>
          <p class="mt-1.5 text-xs text-muted mt-2">{{ t('admin.accounts.cnProviders.zhipuTeam.hint') }}</p>
        </div>

        <!-- Upstream config (only for Antigravity upstream type) -->
        <div v-if="form.platform === 'antigravity' && antigravityAccountType === 'upstream'" class="space-y-4">
          <HintFormField :label="t('admin.accounts.upstream.baseUrl')" :hint="t('admin.accounts.upstream.baseUrlHint')">
            <UInput
              v-model="upstreamBaseUrl"
              type="text"
              required
              placeholder="https://cloudcode-pa.googleapis.com"
              class="w-full"
            />
          </HintFormField>
          <HintFormField :label="t('admin.accounts.upstream.apiKey')" :hint="t('admin.accounts.upstream.apiKeyHint')">
            <UInput
              v-model="upstreamApiKey"
              type="password"
              required
              placeholder="sk-..."
              class="w-full font-mono"
            />
          </HintFormField>
          <!-- 上游倍率自动探测：antigravity upstream 也是 API-key 账号 -->
          <div class="space-y-2 pt-2">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="block text-sm font-medium text-default">{{ t('admin.accounts.upstreamBilling.autoProbe') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"><span class="block">{{ t('admin.accounts.upstreamBilling.autoProbeHint') }}</span></HelpTooltip></label>
              </div>
              <Toggle
                :model-value="upstreamBillingAutoProbeEnabled"
                data-testid="upstream-billing-auto-probe-antigravity"
                :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"
                @update:model-value="handleUpstreamBillingAutoProbeChange"
              />
            </div>
            <div
              v-if="upstreamBillingAutoProbeEnabled"
              class="grid grid-cols-1 gap-3 border-s border-default ps-3 sm:grid-cols-2"
            >
              <UFormField
                :label="t('admin.accounts.upstreamBilling.customRateInterval')"
                :help="t('admin.accounts.upstreamBilling.customIntervalHint')"
              >
                <UInput
                  v-model="upstreamBillingProbeIntervalInput"
                  type="number"
                  min="5"
                  max="1440"
                  step="1"
                  :placeholder="probeRateIntervalPlaceholder"
                  class="w-full"
                />
              </UFormField>
              <UFormField
                :label="t('admin.accounts.upstreamBilling.customBalanceInterval')"
                :help="t('admin.accounts.upstreamBilling.customBalanceIntervalHint')"
              >
                <UInput
                  v-model="upstreamBillingProbeBalanceIntervalInput"
                  type="number"
                  min="5"
                  max="1440"
                  step="1"
                  :placeholder="probeBalanceIntervalPlaceholder"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
        </div>

        <!-- Vertex Service Account -->
        <div v-if="(form.platform === 'gemini' || form.platform === 'anthropic') && accountCategory === 'service_account'" class="space-y-4">
          <div>
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.vertexSaJsonLabel') }}</label>
            <input
              ref="vertexServiceAccountFileInput"
              type="file"
              accept="application/json,.json"
              class="hidden"
              @change="handleVertexServiceAccountFile"
            />
            <div
              :class="[
                'rounded-lg border-2 border-dashed px-4 py-5 transition-colors',
                vertexServiceAccountDragActive
                  ? 'border-primary bg-elevated'
                  : 'border-accented bg-elevated'
              ]"
              @dragenter.prevent="vertexServiceAccountDragActive = true"
              @dragover.prevent="vertexServiceAccountDragActive = true"
              @dragleave.prevent="vertexServiceAccountDragActive = false"
              @drop.prevent="handleVertexServiceAccountDrop"
            >
              <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <div class="min-w-0">
                  <div class="flex items-center gap-2 text-sm font-medium text-highlighted">
                    <Icon name="upload" size="sm" />
                    <span>{{ vertexClientEmail ? t('admin.accounts.vertexSaJsonLoaded') : t('admin.accounts.vertexSaJsonDrop') }}</span>
                  </div>
                  <p class="mt-1 text-xs text-muted">
                    {{ vertexClientEmail ? t('admin.accounts.vertexSaJsonKeyHidden') : t('admin.accounts.vertexSaJsonDropHint') }}
                  </p>
                </div>
                <UButton
                  color="neutral"
                  variant="outline"
                  type="button"
                  @click="vertexServiceAccountFileInput?.click()"
                  class="shrink-0"
                >
                  <Icon name="upload" size="sm" />
                  {{ t('admin.accounts.vertexSaJsonSelectBtn') }}
                </UButton>
              </div>
              <div
                v-if="vertexClientEmail"
                class="mt-3 rounded-md border border-default bg-default px-3 py-2 text-xs text-highlighted"
              >
                <div class="truncate">{{ t('admin.accounts.vertexProjectIdLabel') }}: <span class="font-mono">{{ vertexProjectId }}</span></div>
                <div class="truncate">{{ t('admin.accounts.vertexClientEmailLabel') }}: <span class="font-mono">{{ vertexClientEmail }}</span></div>
              </div>
            </div>
            <p class="mt-1.5 text-xs text-muted">{{ t('admin.accounts.vertexSaJsonUploadHint') }}</p>
          </div>
  
          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <UFormField :label="'Project ID'">
              <UInput
                v-model="vertexProjectId"
                type="text"
                readonly
                :placeholder="t('admin.accounts.vertexProjectIdPlaceholder')"
                class="w-full font-mono"
              />
            </UFormField>
            <HintFormField :label="'Location'" :hint="t('admin.accounts.vertexLocationHint')">
              <Select
                v-model="vertexLocation"
                required
                :options="[
                  ...VERTEX_LOCATION_OPTIONS.flatMap((group) => [{ value: `__group:${group.label}`, label: group.label, kind: 'group', disabled: true }, ...group.options.map((option) => ({ value: option.value, label: option.label }))])
                ]"
              />
            </HintFormField>
          </div>
        </div>

        <!-- API Key input (only for apikey type, excluding Antigravity which has its own fields) -->
        <div v-if="(form.type === 'apikey' || form.type === 'cloudflare') && form.platform !== 'antigravity'" class="space-y-4">
          <HintFormField v-if="form.type === 'cloudflare'" :label="t('admin.accounts.openai.cloudflareAccountId')" :hint="t('admin.accounts.openai.cloudflareAccountIdHint')">
            <UInput
              v-model="cloudflareAccountID"
              type="text"
              required
              :placeholder="t('admin.accounts.openai.cloudflareAccountIdPlaceholder')"
              class="w-full font-mono"
            />
          </HintFormField>
          <div v-else-if="!isAdaptiveProtocolAccount || apiProtocol !== 'adaptive'">
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.baseUrl') }}</label>
            <UInput
              v-model="apiKeyBaseUrl"
              type="text"
              :placeholder="apiKeyBaseUrlPlaceholder"
              class="w-full"
            />
            <p v-if="baseUrlHint" class="mt-1.5 text-xs text-muted">{{ baseUrlHint }}</p>
            <GrokBaseUrlPresets
              v-if="form.platform === 'grok'"
              class="mt-2"
              @select="apiKeyBaseUrl = $event"
            />
            <CnBaseUrlPresets
              v-if="isCNPlatform"
              class="mt-2"
              :platform="cnPresetPlatform"
              :mode="accountMode"
              :protocol="apiProtocol"
              :current-url="apiKeyBaseUrl"
              @select="onCnPresetSelect"
            />
          </div>
          <div v-else>
            <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.cnProviders.apiProtocol.endpoints') }}</label>
            <div class="mt-2 space-y-3">
              <div v-for="item in adaptiveProtocolEndpointOptions" :key="item.value">
                <label class="mb-1 block text-xs font-medium text-toned">
                  {{ t(`admin.accounts.cnProviders.apiProtocol.${item.labelKey}`) }}
                <HelpTooltip trigger="auto" :aria-label="t(`admin.accounts.cnProviders.apiProtocol.${item.labelKey}`)"><span class="block">{{ t('admin.accounts.cnProviders.apiProtocol.responsesFallbackDesc') }}</span></HelpTooltip></label>
                <UInput
                  v-model="adaptiveBaseUrls[item.value]"
                  type="text"
                  :data-testid="`cn-adaptive-base-url-${item.value}`"
                  class="w-full"
                />
              </div>
            </div>
            
          </div>
  
          <UFormField :label="t('admin.accounts.apiKeyRequired')">
            <UInput
              v-model="apiKeyValue"
              type="password"
              required
              :placeholder="apiKeyValuePlaceholder"
              class="w-full font-mono"
            />
            <template #help><span v-if="apiKeyHint" class="block">{{ apiKeyHint }}</span><span v-if="form.type === 'cloudflare'" class="block">{{ t('admin.accounts.openai.cloudflareApiTokenHint') }}</span></template>
          </UFormField>
  
          <!-- 上游倍率自动探测：仅对支持的 API Key 平台开放（不含 Cloudflare / TypeSafe） -->
          <div
            v-if="isUpstreamBillingProbeSupported"
            class="space-y-2 pt-2"
          >
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="block text-sm font-medium text-default">{{ t('admin.accounts.upstreamBilling.autoProbe') }}<HelpTooltip trigger="auto" :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"><span class="block">{{ t('admin.accounts.upstreamBilling.autoProbeHint') }}</span></HelpTooltip><HelpTooltip trigger="auto" :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"><span class="block">{{ t('admin.accounts.bedrockForceGlobalHint') }}</span></HelpTooltip></label>
              </div>
              <Toggle
                :model-value="upstreamBillingAutoProbeEnabled"
                data-testid="upstream-billing-auto-probe"
                :aria-label="t('admin.accounts.upstreamBilling.autoProbe')"
                @update:model-value="handleUpstreamBillingAutoProbeChange"
              />
            </div>
            <div
              v-if="upstreamBillingAutoProbeEnabled"
              class="grid grid-cols-1 gap-3 border-s border-default ps-3 sm:grid-cols-2"
              data-testid="create-upstream-billing-probe-intervals"
            >
              <UFormField
                :label="t('admin.accounts.upstreamBilling.customRateInterval')"
                :help="t('admin.accounts.upstreamBilling.customIntervalHint')"
              >
                <UInput
                  v-model="upstreamBillingProbeIntervalInput"
                  type="number"
                  min="5"
                  max="1440"
                  step="1"
                  :placeholder="probeRateIntervalPlaceholder"
                  data-testid="create-upstream-billing-probe-interval-input"
                  class="w-full"
                />
              </UFormField>
              <UFormField
                :label="t('admin.accounts.upstreamBilling.customBalanceInterval')"
                :help="t('admin.accounts.upstreamBilling.customBalanceIntervalHint')"
              >
                <UInput
                  v-model="upstreamBillingProbeBalanceIntervalInput"
                  type="number"
                  min="5"
                  max="1440"
                  step="1"
                  :placeholder="probeBalanceIntervalPlaceholder"
                  data-testid="create-upstream-billing-probe-balance-interval-input"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
  
          <div v-if="form.platform === 'gemini' && accountCategory === 'apikey'">
            <UCheckbox v-model="geminiUseCustomProtocol" data-testid="gemini-custom-protocol" :label="t('admin.accounts.gemini.accountType.customProtocolTitle')" :description="t('admin.accounts.gemini.accountType.customProtocolDesc')" />
          </div>
  
          <CopilotSDKFields v-if="form.platform === 'openai' && accountCategory === 'apikey'" v-model="copilotSDKEnabled" />
  
          <GeminiCacheAccountFields
            v-if="form.platform === 'gemini' && accountCategory === 'apikey' && !geminiUseCustomProtocol"
            v-model="geminiCacheSettings"
          />
  
          <!-- Gemini API Key tier selection -->
          <HintFormField v-if="form.platform === 'gemini' && accountCategory === 'apikey' && !geminiUseCustomProtocol" :label="t('admin.accounts.gemini.tier.label')" :hint="t('admin.accounts.gemini.tier.aiStudioHint')">
            <Select
              v-model="geminiTierAIStudio"
              :options="[
                { value: 'aistudio_free', label: t('admin.accounts.gemini.tier.aiStudio.free') },
                { value: 'aistudio_paid', label: t('admin.accounts.gemini.tier.aiStudio.paid') }
              ]"
            />
          </HintFormField>
        </div>

        <!-- Bedrock credentials (only for Anthropic Bedrock type) -->
        <div v-if="form.platform === 'anthropic' && accountCategory === 'bedrock'" class="space-y-4">
          <!-- Auth Mode Radio -->
          <UFormField :label="t('admin.accounts.bedrockAuthMode')">
            <URadioGroup
              v-model="bedrockAuthMode"
              :items="[
                { label: t('admin.accounts.bedrockAuthModeSigv4'), value: 'sigv4' },
                { label: t('admin.accounts.bedrockAuthModeApikey'), value: 'apikey' }
              ]"
              orientation="horizontal"
              :ui="{ fieldset: 'flex-wrap gap-x-4 gap-y-2' }"
              class="mt-2"
            />
          </UFormField>
  
          <!-- SigV4 fields -->
          <template v-if="bedrockAuthMode === 'sigv4'">
            <UFormField :label="t('admin.accounts.bedrockAccessKeyId')">
              <UInput
                v-model="bedrockAccessKeyId"
                type="text"
                required
                placeholder="AKIA..."
                class="w-full font-mono"
              />
            </UFormField>
            <UFormField :label="t('admin.accounts.bedrockSecretAccessKey')">
              <UInput
                v-model="bedrockSecretAccessKey"
                type="password"
                required
                class="w-full font-mono"
              />
            </UFormField>
            <HintFormField :label="t('admin.accounts.bedrockSessionToken')" :hint="t('admin.accounts.bedrockSessionTokenHint')">
              <UInput
                v-model="bedrockSessionToken"
                type="password"
                class="w-full font-mono"
              />
            </HintFormField>
          </template>
  
          <!-- API Key field -->
          <UFormField v-if="bedrockAuthMode === 'apikey'" :label="t('admin.accounts.bedrockApiKeyInput')">
            <UInput
              v-model="bedrockApiKeyValue"
              type="password"
              required
              class="w-full font-mono"
            />
          </UFormField>
  
          <!-- Shared: Region -->
          <HintFormField :label="t('admin.accounts.bedrockRegion')" :hint="t('admin.accounts.bedrockRegionHint')">
            <Select
              v-model="bedrockRegion"
              :options="[
                { value: `__group:${'US'}`, label: 'US', kind: 'group', disabled: true },
                { value: 'us-east-1', label: 'us-east-1 (N. Virginia)' },
                { value: 'us-east-2', label: 'us-east-2 (Ohio)' },
                { value: 'us-west-1', label: 'us-west-1 (N. California)' },
                { value: 'us-west-2', label: 'us-west-2 (Oregon)' },
                { value: 'us-gov-east-1', label: 'us-gov-east-1 (GovCloud US-East)' },
                { value: 'us-gov-west-1', label: 'us-gov-west-1 (GovCloud US-West)' },
                { value: `__group:${'Europe'}`, label: 'Europe', kind: 'group', disabled: true },
                { value: 'eu-west-1', label: 'eu-west-1 (Ireland)' },
                { value: 'eu-west-2', label: 'eu-west-2 (London)' },
                { value: 'eu-west-3', label: 'eu-west-3 (Paris)' },
                { value: 'eu-central-1', label: 'eu-central-1 (Frankfurt)' },
                { value: 'eu-central-2', label: 'eu-central-2 (Zurich)' },
                { value: 'eu-south-1', label: 'eu-south-1 (Milan)' },
                { value: 'eu-south-2', label: 'eu-south-2 (Spain)' },
                { value: 'eu-north-1', label: 'eu-north-1 (Stockholm)' },
                { value: `__group:${'Asia Pacific'}`, label: 'Asia Pacific', kind: 'group', disabled: true },
                { value: 'ap-northeast-1', label: 'ap-northeast-1 (Tokyo)' },
                { value: 'ap-northeast-2', label: 'ap-northeast-2 (Seoul)' },
                { value: 'ap-northeast-3', label: 'ap-northeast-3 (Osaka)' },
                { value: 'ap-south-1', label: 'ap-south-1 (Mumbai)' },
                { value: 'ap-south-2', label: 'ap-south-2 (Hyderabad)' },
                { value: 'ap-southeast-1', label: 'ap-southeast-1 (Singapore)' },
                { value: 'ap-southeast-2', label: 'ap-southeast-2 (Sydney)' },
                { value: `__group:${'Canada'}`, label: 'Canada', kind: 'group', disabled: true },
                { value: 'ca-central-1', label: 'ca-central-1 (Canada)' },
                { value: `__group:${'South America'}`, label: 'South America', kind: 'group', disabled: true },
                { value: 'sa-east-1', label: 'sa-east-1 (São Paulo)' }
              ]"
            />
          </HintFormField>
  
          <!-- Shared: Force Global -->
          <div>
            <UCheckbox v-model="bedrockForceGlobal" :label="t('admin.accounts.bedrockForceGlobal')" />
            
          </div>
        </div>

        <!-- Grok OAuth Custom Upstream URL (仅改写转发端点，OAuth 授权/刷新不受影响) -->
        <div
          v-if="form.platform === 'grok' && isOAuthFlow"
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
      <div v-if="shouldMountWizardStep(2)" v-show="showWizardStep(2)" data-wizard-step="2" class="space-y-6">

        <!-- Antigravity model restriction (applies to OAuth + Upstream, mapping mode only) -->
        <AccountModelRestrictionSection
          v-if="form.platform === 'antigravity'"
          platform="antigravity"
          mapping-only
          validate-wildcards
          :mappings="antigravityModelMappings"
          :mapping-from-keys="antigravityMappingFromKeys"
          :presets="antigravityPresetMappings"
          :get-mapping-key="(m) => getAntigravityModelMappingKey(m)"
          :sync-credentials="syncPreviewCredentials"
          :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
          :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
          @upstream-models="importUpstreamModelsToAntigravityMapping"
          @add-mapping="addAntigravityModelMapping"
          @remove-mapping="removeAntigravityModelMapping"
          @add-preset-mapping="addAntigravityPresetMapping"
        />

        <!-- OpenAI/Grok OAuth Model Mapping -->
        <AccountModelRestrictionSection
          v-if="(form.platform === 'openai' || form.platform === 'grok') && isOAuthFlow"
          :platform="form.platform"
          key-prefix="oauth-"
          :disabled-by-passthrough="isOpenAIModelRestrictionDisabled"
          v-model:mode="modelRestrictionMode"
          v-model:allowed-models="allowedModels"
          :mappings="modelMappings"
          :mapping-from-keys="modelMappingFromKeys"
          :presets="presetMappings"
          :get-mapping-key="(m) => getModelMappingKey(m)"
          :sync-credentials="syncPreviewCredentials"
          :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
          :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
          @upstream-models="importUpstreamModelsToMapping"
          @upstream-synced="upstreamModelsPreviewed = true"
          @add-mapping="addModelMapping"
          @remove-mapping="removeModelMapping"
          @add-preset-mapping="addPresetMapping"
        />

        <div v-if="(form.type === 'apikey' || form.type === 'cloudflare') && form.platform !== 'antigravity'" class="space-y-4">
          <AccountModelRestrictionSection
            :platform="form.platform"
            show-mode-icons
            :disabled-by-passthrough="isOpenAIModelRestrictionDisabled"
            v-model:mode="modelRestrictionMode"
            v-model:allowed-models="allowedModels"
            :mappings="modelMappings"
            :mapping-from-keys="modelMappingFromKeys"
            :presets="presetMappings"
            :get-mapping-key="(m) => getModelMappingKey(m)"
            :sync-credentials="syncPreviewCredentials"
            :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
            :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
            @upstream-models="importUpstreamModelsToMapping"
            @upstream-synced="upstreamModelsPreviewed = true"
            @add-mapping="addModelMapping"
            @remove-mapping="removeModelMapping"
            @add-preset-mapping="addPresetMapping"
          >
            <template #whitelist-after>
              <ModelWhitelistAutoSyncPanel
                v-if="form.type === 'apikey' && formCaps.allowModelWhitelistAutoSync"
                :enabled="modelAutoSyncEnabled"
                :interval-hours="modelAutoSyncIntervalHours"
                account-type="apikey"
                :global-settings="globalModelAutoSyncSettings"
                :has-custom-mapping="modelMappings.length > 0"
                :persisted-enabled="false"
                @update:enabled="handleCreateModelAutoSyncEnabledChange"
                @update:interval-hours="handleCreateModelAutoSyncIntervalChange"
              />
            </template>
          </AccountModelRestrictionSection>
        </div>

        <div v-if="form.platform === 'anthropic' && accountCategory === 'bedrock'" class="space-y-4">
          <AccountModelRestrictionSection
            platform="anthropic"
            compact-variant
            v-model:mode="modelRestrictionMode"
            v-model:allowed-models="allowedModels"
            :mappings="modelMappings"
            :mapping-from-keys="modelMappingFromKeys"
            :presets="bedrockPresets"
            :get-mapping-key="(_m, idx) => idx"
            :sync-credentials="syncPreviewCredentials"
            :sync-upstream-models-fn="activeAdapter.syncUpstreamModels"
            :sync-upstream-preview-fn="activeAdapter.syncUpstreamModelsPreview"
            @upstream-models="importUpstreamModelsToMapping"
            @upstream-synced="upstreamModelsPreviewed = true"
            @add-mapping="addModelMapping"
            @remove-mapping="removeModelMapping"
            @add-preset-mapping="addPresetMapping"
          />
        </div>

        <AccountSchedulingFields
          ref="schedulingFieldsRef"
          mode="create"
          :show-rate-sync="isUpstreamBillingProbeSupported"
          :rate-multiplier-disabled="isUpstreamBillingProbeSupported && upstreamBillingRateSyncEnabled"
          :rate-multiplier-error="createAccountRateMultiplierError"
          :upstream-billing-rate-sync-enabled="upstreamBillingRateSyncEnabled"
          :browser-time-zone="browserTimeZone"
          v-model:concurrency="form.concurrency"
          v-model:load-factor="form.load_factor"
          v-model:priority="form.priority"
          v-model:rate-multiplier-input="rateMultiplierInput"
          v-model:expires-at-input="expiresAtInput"
          @update:upstream-billing-rate-sync-enabled="handleUpstreamBillingRateSyncChange"
          @set-expiry="form.expires_at = $event"
        />

        <div class="pt-2">
          <!-- Mixed Scheduling (only for antigravity accounts) -->
          <div v-if="form.platform === 'antigravity' && formCaps.allowMixedScheduling" class="flex items-center gap-2">
            <UCheckbox v-model="mixedScheduling" :label="t('admin.accounts.mixedScheduling')" />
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
          <div v-if="form.platform === 'antigravity'" class="mt-3 flex items-center gap-2">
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
  
          <!-- Group Selection - 仅标准模式显示 -->
          <GroupSelector
            v-model="form.group_ids"
            :groups="groups"
            :platform="form.platform"
            :mixed-scheduling="formCaps.allowMixedScheduling && mixedScheduling"
            :strict-platform-match="formCaps.strictGroupPlatformMatch"
            data-tour="account-form-groups"
          />
        </div>
      </div>
      <div v-if="shouldMountWizardStep(3)" v-show="showWizardStep(3)" data-wizard-step="3" class="space-y-6">
        <SettingPanel>
        <SettingGroup v-if="[(form.platform === 'anthropic' && (form.type === 'apikey' || form.type === 'bedrock')), supportsAccountQuota(form.type), form.type === 'cloudflare'].some(Boolean)" :title="t('admin.accounts.formSections.limits')">

        <AccountQuotaControlSection
          :show-quota-card="(form.platform === 'anthropic' && (form.type === 'apikey' || form.type === 'bedrock')) || supportsAccountQuota(form.type) || form.type === 'cloudflare'"
          :quota-card-hint="form.platform === 'anthropic' && (form.type === 'apikey' || form.type === 'bedrock') ? t('admin.accounts.quotaControl.hint') : t('admin.accounts.quotaLimitHint')"
          :quota-limits="quotaLimits"
          :quota-notify-global-enabled="formCaps.allowQuotaNotify && quotaNotifyGlobalEnabled"
          :quota-notify-state="quotaNotifyState"
        />
        </SettingGroup>

        <div v-if="form.type === 'apikey' || form.type === 'cloudflare'" class="grid min-w-0 gap-[18px]">
          <AccountErrorPolicySection
            :show-custom-error-codes="form.platform !== 'antigravity'"
            v-model:pool-mode-enabled="poolModeEnabled"
            v-model:pool-mode-retry-count="poolModeRetryCount"
            v-model:pool-mode-retry-status-codes-input="poolModeRetryStatusCodesInput"
            v-model:custom-error-codes-enabled="customErrorCodesEnabled"
            v-model:custom-error-code-input="customErrorCodeInput"
            :selected-error-codes="selectedErrorCodes"
            @toggle-error-code="toggleErrorCode"
            @add-custom-error-code="addCustomErrorCode"
            @remove-error-code="removeErrorCode"
          />
  
          <!-- 账号级自动停调阈值覆盖（可选）：留空/100 表示跟随系统平台阈值 -->
          <SettingGroup v-if="supportsCreateSchedulingThresholdOverride" :title="t('admin.accounts.accountSchedulingThresholdOverride')">
            <div data-testid="create-account-scheduling-threshold">
              <SettingRow
                :label="t('admin.accounts.accountSchedulingThresholdOverride')"
                :hint="t('admin.accounts.cnProviders.schedulingThresholdCreateHint')"
                :on="createSchedulingThresholdOverrideEnabled"
                :summary="createSchedulingThresholdOverrideEnabled ? `${createSchedulingThresholdOverrideValue}%` : ''"
              >
                <template #control>
                  <Toggle v-model="createSchedulingThresholdOverrideEnabled" data-testid="create-account-scheduling-threshold-enabled" />
                </template>
                <template #fields>
                  <HintFormField
                    v-if="createSchedulingThresholdOverrideEnabled"
                    :label="t('admin.accounts.accountSchedulingThresholdOverrideValue')"
                    :hint="t('admin.accounts.accountSchedulingThresholdOverrideDisabledHint')"
                  >
                    <UInput
                      v-model.number="createSchedulingThresholdOverrideValue"
                      data-testid="create-account-scheduling-threshold-value"
                      type="number"
                      min="1"
                      max="100"
                      class="w-full"
                    />
                  </HintFormField>
                </template>
              </SettingRow>
            </div>
          </SettingGroup>

          <!-- Header Override Section (eligible API-key platforms) -->
          <SettingGroup v-if="(isHeaderOverrideCapable(form.platform, 'apikey'))" :title="t('admin.accounts.formSections.forwarding')">
          <div
            v-if="isHeaderOverrideCapable(form.platform, 'apikey')"
          >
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
              <UAlert color="neutral" variant="subtle" icon="i-kubai-info" :description="t('admin.accounts.headerOverride.info')" />
  
              <HeaderOverrideEditor
                :rows="headerOverrideRows"
                @update:rows="headerOverrideRows = $event"
              />
            </div>
          </div>
          </SettingGroup>
        </div>

        <div v-if="form.platform === 'anthropic' && accountCategory === 'bedrock'" class="grid min-w-0 gap-[18px]">
          <AccountErrorPolicySection
            :show-custom-error-codes="false"
            v-model:pool-mode-enabled="poolModeEnabled"
            v-model:pool-mode-retry-count="poolModeRetryCount"
            v-model:pool-mode-retry-status-codes-input="poolModeRetryStatusCodesInput"
          />
        </div>

        <!-- Grok OAuth Header Override (OAuth 类型没有 apikey 容器，需要独立区域) -->
        <SettingGroup v-if="(form.platform === 'grok' && isOAuthFlow)" :title="t('admin.accounts.formSections.forwarding')">
        <div
          v-if="form.platform === 'grok' && isOAuthFlow"
        >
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
            <UAlert color="neutral" variant="subtle" icon="i-kubai-info" :description="t('admin.accounts.headerOverride.info')" />
  
            <HeaderOverrideEditor
              :rows="headerOverrideRows"
              :allow-variables="false"
              @update:rows="headerOverrideRows = $event"
            />
          </div>
        </div>
        </SettingGroup>

        <h4 class="pt-2 text-sm font-semibold text-highlighted">{{ t('admin.accounts.formSections.network') }}</h4>

        <div v-if="formCaps.allowProxy">
          <div class="mb-1 flex items-center gap-2">
            <label class="block text-sm font-medium text-default">{{ t('admin.accounts.proxy') }}</label>
          </div>
          <ProxySelector v-model="form.proxy_id" :proxies="proxies" :test-proxy-fn="activeAdapter.testProxy" />
        </div>

        <UpstreamRequestIdHeaderField
          v-model="upstreamRequestIdHeader"
          :platform="form.platform"
          :type="form.platform === 'antigravity' && antigravityAccountType === 'upstream' ? 'apikey' : form.type"
          :detect-credentials="detectUpstreamRequestIdCredentials"
          :detect-preview-fn="activeAdapter.detectUpstreamRequestIdHeaderPreview"
        />

        <ZeroOutputBillingPolicySection
          v-model:policy="zeroOutputClientCancelPolicy"
          v-model:keepalive-events="relayKeepaliveEvents"
          v-model:vendor-fingerprint="upstreamVendorFingerprint"
        />

        <UCollapsible>
          <UButton type="button" color="neutral" variant="ghost" data-testid="create-advanced-options-toggle" :label="t('admin.accounts.advancedOptions')" trailing-icon="i-kubai-chevron-down" class="group -ms-2.5 font-semibold text-highlighted" :ui="{ trailingIcon: 'transition-transform duration-200 group-data-[state=open]:rotate-180' }" />
          <template #content>
            <div class="grid min-w-0 gap-[18px] pt-4">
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
  
          <SettingRow
            :label="t('admin.accounts.circuitBreakerEnabled')"
            :hint="t('admin.accounts.circuitBreakerEnabledDesc')"
            :on="circuitBreakerEnabled"
          >
            <template #control>
              <Toggle v-model="circuitBreakerEnabled" data-testid="create-account-circuit-breaker-enabled" />
            </template>
          </SettingRow>

              <AccountTempUnschedSection
                v-model:enabled="tempUnschedEnabled"
                :rules="tempUnschedRules"
                :presets="tempUnschedPresets"
                :get-rule-key="getTempUnschedRuleKey"
                rule-card-class=""
                @add-rule="addTempUnschedRule"
                @move-rule="moveTempUnschedRule"
                @remove-rule="removeTempUnschedRule"
              />
              </SettingGroup>

              <AccountForwardingSection
                mode="create"
                :show-intercept-warmup="form.platform === 'anthropic' || form.platform === 'antigravity'"
                :show-open-a-i-passthrough="form.platform === 'openai'"
                :show-open-a-i-flatten-namespaces="form.platform === 'openai' && form.type === 'oauth'"
                :show-open-a-i-w-s-mode="form.platform === 'openai' && (accountCategory === 'oauth-based' || accountCategory === 'apikey')"
                :show-open-a-i-responses-mode="form.platform === 'openai' && accountCategory === 'apikey'"
                :show-open-a-i-images-url-to-b64-json="form.platform === 'openai' && accountCategory === 'apikey'"
                :show-open-a-i-image-size-tiers="form.platform === 'openai'"
                :show-anthropic-a-p-i-key-settings="form.platform === 'anthropic' && accountCategory === 'apikey'"
                :show-web-search-emulation="form.platform === 'anthropic' && accountCategory === 'apikey' && formCaps.allowWebSearchEmulation && webSearchGlobalEnabled"
                :show-codex-c-l-i-only="form.platform === 'openai' && accountCategory === 'oauth-based'"
                :show-codex-request-compression="form.platform === 'openai' && accountCategory === 'oauth-based'"
                :show-codex-fingerprint-mode="form.platform === 'openai' && accountCategory === 'oauth-based'"
                :show-codex-video-read-bridge="form.platform === 'openai' && (form.type === 'oauth' || accountCategory === 'apikey')"
                :show-open-a-i-compact="form.platform === 'openai' && (accountCategory === 'oauth-based' || accountCategory === 'apikey')"
                :show-open-a-i-multimodal="form.platform === 'openai' && (accountCategory === 'oauth-based' || accountCategory === 'apikey')"
                :open-a-i-endpoint-capabilities="openAIEndpointCapabilities"
                :open-a-i-endpoint-capability-options="openAIEndpointCapabilityOptions"
                :open-a-i-text-generation-capability-enabled="openAITextGenerationCapabilityEnabled"
                :open-a-i-compact-model-mappings="openAICompactModelMappings"
                :get-open-a-i-compact-model-mapping-key="getOpenAICompactModelMappingKey"
                v-model:intercept-warmup-requests="interceptWarmupRequests"
                v-model:openai-passthrough-enabled="openaiPassthroughEnabled"
                v-model:openai-flatten-namespaces-enabled="openaiFlattenNamespacesEnabled"
                v-model:openai-responses-web-socket-v2-mode="openaiResponsesWebSocketV2Mode"
                v-model:open-a-i-responses-mode="openAIResponsesMode"
                v-model:open-a-i-images-url-to-b64-json-enabled="openAIImagesUrlToB64JsonEnabled"
                v-model:open-a-i-image-size-tiers="openAIImageSizeTiers"
                v-model:anthropic-passthrough-enabled="anthropicPassthroughEnabled"
                v-model:anthropic-a-p-i-key-auth-scheme="anthropicAPIKeyAuthScheme"
                v-model:anthropic-count-tokens-fallback-mode="anthropicCountTokensFallbackMode"
                v-model:web-search-emulation-mode="webSearchEmulationMode"
                v-model:codex-c-l-i-only-enabled="codexCLIOnlyEnabled"
                v-model:codex-c-l-i-only-app-server-enabled="codexCLIOnlyAppServerEnabled"
                v-model:codex-request-compression-enabled="codexRequestCompressionEnabled"
                v-model:codex-fingerprint-mode="codexFingerprintMode"
                v-model:codex-video-read-bridge-mode="codexVideoReadBridgeMode"
                v-model:open-a-i-compact-mode="openAICompactMode"
                v-model:open-a-i-multimodal-mode="openAIMultimodalMode"
                v-model:open-a-i-multimodal-auto-probe-enabled="openAIMultimodalAutoProbeEnabled"
                @toggle-openai-endpoint-capability="toggleOpenAIEndpointCapability"
                @add-openai-compact-mapping="addOpenAICompactModelMapping"
                @remove-openai-compact-mapping="removeOpenAICompactModelMapping"
              />

              <SettingGroup
                v-if="
                  isUpstreamBillingProbeSupported ||
                  (form.platform === 'openai' && !hideAccountLongContextBilling && (accountCategory === 'oauth-based' || accountCategory === 'apikey'))
                "
                :title="t('admin.accounts.formSections.billing')"
              >
              <UpstreamBalanceAlertCard
                v-if="isUpstreamBillingProbeSupported"
                :config="upstreamBalanceAlertConfig"
                @update:config="handleUpstreamBalanceAlertConfigChange"
              />
              <!-- OpenAI API 长上下文计费开关 -->
              <div v-if="form.platform === 'openai' && !hideAccountLongContextBilling && (accountCategory === 'oauth-based' || accountCategory === 'apikey')">
                <SettingRow
                  :label="t('admin.accounts.openai.longContextBilling')"
                  :hint="t('admin.accounts.openai.longContextBillingDesc')"
                  :on="openAILongContextBillingEnabled"
                >
                  <template #control>
                    <Toggle :model-value="openAILongContextBillingEnabled" @update:model-value="toggleOpenAILongContextBilling()" data-testid="openai-long-context-billing-toggle" />
                  </template>
                </SettingRow>
              </div>
              <!-- OpenAI API Key 忽略上游 default 档位降级 -->
              <div v-if="form.platform === 'openai' && accountCategory === 'apikey'">
                <SettingRow
                  :label="t('admin.accounts.openai.ignoreDefaultServiceTierDowngrade')"
                  :hint="t('admin.accounts.openai.ignoreDefaultServiceTierDowngradeDesc')"
                  :on="ignoreDefaultTierDowngrade"
                >
                  <template #control>
                    <Toggle
                      :model-value="ignoreDefaultTierDowngrade"
                      :disabled="!isCustomOpenAIBaseUrl(apiKeyBaseUrl)"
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
              </SettingGroup>

              <!-- 配额控制 (Anthropic OAuth/SetupToken: 亲和 + 窗口费用 + 会话 + RPM 等) -->
              <SettingGroup
                v-if="(form.platform === 'anthropic' && accountCategory === 'oauth-based')"
                :title="t('admin.accounts.formSections.limits')"
                :description="t('admin.accounts.quotaControl.hint')"
              >
              <AccountQuotaControlSection
                :show-o-auth-quota-control="form.platform === 'anthropic' && accountCategory === 'oauth-based'"
                :oauth-quota="oauthQuota"
                :allow-t-l-s-fingerprint="formCaps.allowTLSFingerprint"
                :tls-fingerprint-profiles="tlsFingerprintProfiles"
              />
              </SettingGroup>
            </div>
          </template>
        </UCollapsible>
        </SettingPanel>
      </div>
      <div v-if="shouldMountWizardStep(4)" v-show="showWizardStep(4)" data-wizard-step="4" class="space-y-4">
        <p class="text-sm text-muted">{{ t('admin.accounts.wizard.confirmHint') }}</p>
        <dl class="divide-y divide-default rounded-md border border-default">
          <div v-for="row in wizardSummary" :key="row.label" class="flex items-start justify-between gap-4 px-3 py-2 text-sm">
            <dt class="text-muted">{{ row.label }}</dt>
            <dd class="text-end text-highlighted">{{ row.value }}</dd>
          </div>
        </dl>
      </div>

    </form>

    <!-- Step 2: OAuth Authorization -->
    <div v-else class="space-y-5">
      <OAuthAuthorizationFlow
        ref="oauthFlowRef"
        :add-method="form.platform === 'anthropic' ? addMethod : 'oauth'"
        :auth-url="currentAuthUrl"
        :session-id="currentSessionId"
        :loading="currentOAuthLoading"
        :error="currentOAuthError"
        :show-help="form.platform === 'anthropic'"
        :show-proxy-warning="form.platform !== 'openai' && form.platform !== 'grok' && !!form.proxy_id"
        :allow-multiple="form.platform === 'anthropic'"
        :show-cookie-option="form.platform === 'anthropic'"
        :show-refresh-token-option="form.platform === 'openai' || form.platform === 'antigravity' || form.platform === 'grok'"
        :show-mobile-refresh-token-option="form.platform === 'openai'"
        :show-session-token-option="false"
        :show-access-token-option="false"
        :show-codex-session-import-option="form.platform === 'openai'"
        :show-agent-identity-option="form.platform === 'openai'"
        :show-codex-pat-option="form.platform === 'openai'"
        :show-sso-option="form.platform === 'grok'"
        :show-email-password-option="false"
        :show-manual-option="true"
        :initial-input-method="'manual'"
        :platform="form.platform"
        :show-project-id="geminiOAuthType === 'code_assist'"
        @generate-url="handleGenerateUrl"
        @cookie-auth="handleCookieAuth"
        @validate-refresh-token="handleValidateRefreshToken"
        @validate-mobile-refresh-token="handleOpenAIValidateMobileRT"
        @validate-session-token="handleValidateSessionToken"
        @import-codex-session="handleOpenAIImportCodexSession"
        @import-codex-pat="handleOpenAIImportCodexPAT"
        @import-sso="handleGrokImportSSO"
        @authorize-password="handleGrokAuthorizePassword"
      />

    </div>

    <template #footer>
      <div v-if="step === 1" class="flex justify-end gap-2">
        <UButton
          v-if="wizardStep === wizardSteps[0]?.index || wizardShowsAll"
          color="neutral"
          variant="subtle"
          type="button"
          data-testid="wizard-cancel"
          @click="handleClose"
        >
          {{ t('common.cancel') }}
        </UButton>
        <UButton v-else color="neutral" variant="subtle" type="button" data-testid="wizard-back" @click="wizardBack">
          {{ t('common.back') }}
        </UButton>
        <UButton
          v-if="!wizardOnLastStep && !wizardShowsAll"
          color="primary"
          type="button"
          trailing-icon="i-kubai-arrow-right"
          data-testid="wizard-next"
          @click="wizardNext"
        >
          {{ t('common.next') }}
        </UButton>
        <UButton
          v-if="formCaps.allowSaveAndTest && !isOAuthFlow"
          v-show="wizardOnLastStep || wizardShowsAll"
          color="primary"
          variant="soft"
          icon="i-kubai-play"
          type="button"
          :disabled="submitting || Boolean(createAccountRateMultiplierError)"
          :loading="submitting && pendingSaveAndTest"
          data-testid="create-account-save-and-test"
          @click="handleSaveAndTestClick"
        >
          {{ t('admin.accounts.saveAndTest') }}
        </UButton>
        <UButton
          v-show="wizardOnLastStep || wizardShowsAll"
          color="primary"
          variant="solid"
          type="submit"
          form="create-account-form"
          :disabled="submitting || Boolean(createAccountRateMultiplierError)"
          data-tour="account-form-submit" :loading="submitting && !pendingSaveAndTest"
        >
          {{
            isOAuthFlow
              ? t('common.next')
              : submitting
                ? t('admin.accounts.creating')
                : t('common.create')
          }}
        </UButton>
      </div>
      <div v-else class="flex justify-between gap-3">
        <UButton color="neutral" variant="outline" type="button" @click="goBackToBasicInfo">
          {{ t('common.back') }}
        </UButton>
        <UButton
          color="primary"
          variant="solid"
          v-if="isManualInputMethod"
          type="button"
          :disabled="!canExchangeCode"
          @click="handleExchangeCode" :loading="currentOAuthLoading"
        >
          {{
            currentOAuthLoading
              ? t('admin.accounts.oauth.verifying')
              : t('admin.accounts.oauth.completeAuth')
          }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <!-- Gemini Help Dialog -->
  <BaseDialog
    :show="showGeminiHelpDialog"
    :title="t('admin.accounts.gemini.helpDialog.title')"
    width="wide"
    @close="showGeminiHelpDialog = false"
  >
    <div class="space-y-6">
      <!-- Setup Guide Section -->
      <div>
        <h3 class="mb-3 text-sm font-semibold text-highlighted">
          {{ t('admin.accounts.gemini.setupGuide.title') }}
        </h3>
        <div class="space-y-4">
          <div>
            <p class="mb-2 text-sm font-medium text-toned">
              {{ t('admin.accounts.gemini.setupGuide.checklistTitle') }}
            </p>
            <ul class="list-inside list-disc space-y-1 text-sm text-toned">
              <li>{{ t('admin.accounts.gemini.setupGuide.checklistItems.usIp') }}</li>
              <li>{{ t('admin.accounts.gemini.setupGuide.checklistItems.age') }}</li>
            </ul>
          </div>
          <div>
            <p class="mb-2 text-sm font-medium text-toned">
              {{ t('admin.accounts.gemini.setupGuide.activationTitle') }}
            </p>
            <ul class="list-inside list-disc space-y-1 text-sm text-toned">
              <li>{{ t('admin.accounts.gemini.setupGuide.activationItems.geminiWeb') }}</li>
              <li>{{ t('admin.accounts.gemini.setupGuide.activationItems.gcpProject') }}</li>
            </ul>
            <div class="mt-2 flex flex-wrap gap-2">
              <a
                href="https://policies.google.com/terms"
                target="_blank"
                rel="noreferrer"
                class="text-sm text-primary hover:underline"
              >
                {{ t('admin.accounts.gemini.setupGuide.links.countryCheck') }}
              </a>
              <span class="text-muted">·</span>
              <a
                href="https://policies.google.com/country-association-form"
                target="_blank"
                rel="noreferrer"
                class="text-sm text-primary hover:underline"
              >
                {{ t('admin.accounts.gemini.setupGuide.links.countryChange') }}
              </a>
              <span class="text-muted">·</span>
              <a
                href="https://gemini.google.com/gems/create?hl=en-US&pli=1"
                target="_blank"
                rel="noreferrer"
                class="text-sm text-primary hover:underline"
              >
                {{ t('admin.accounts.gemini.setupGuide.links.geminiWebActivation') }}
              </a>
              <span class="text-muted">·</span>
              <a
                href="https://console.cloud.google.com"
                target="_blank"
                rel="noreferrer"
                class="text-sm text-primary hover:underline"
              >
                {{ t('admin.accounts.gemini.setupGuide.links.gcpProject') }}
              </a>
            </div>
          </div>
        </div>
      </div>

      <!-- Quota Policy Section -->
      <div class="border-t border-default pt-6">
        <h3 class="mb-3 text-sm font-semibold text-highlighted">
          {{ t('admin.accounts.gemini.quotaPolicy.title') }}
        </h3>
        <p class="mb-4 text-xs text-warning">
          {{ t('admin.accounts.gemini.quotaPolicy.note') }}
        </p>
        <div class="overflow-x-auto rounded-lg border border-default">
          <table class="w-full border-collapse text-left text-xs">
            <thead class="border-b border-default bg-elevated/60">
              <tr>
                <th
                  v-for="col in geminiQuotaPolicyColumns"
                  :key="col.accessorKey"
                  class="px-3 py-2 font-medium text-toned"
                >
                  {{ col.header }}
                </th>
              </tr>
            </thead>
            <tbody class="divide-y divide-default">
              <tr v-for="(row, rowIdx) in geminiQuotaPolicyRows" :key="rowIdx">
                <td class="px-3 py-2 font-medium text-highlighted whitespace-normal">{{ row.channel }}</td>
                <td class="px-3 py-2 text-toned whitespace-normal">{{ row.account }}</td>
                <td class="px-3 py-2 text-toned whitespace-normal">{{ row.limits }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="mt-4 flex flex-wrap gap-3">
          <a
            :href="geminiQuotaDocs.codeAssist"
            target="_blank"
            rel="noreferrer"
            class="text-sm text-primary hover:underline"
          >
            {{ t('admin.accounts.gemini.quotaPolicy.docs.codeAssist') }}
          </a>
          <a
            :href="geminiQuotaDocs.aiStudio"
            target="_blank"
            rel="noreferrer"
            class="text-sm text-primary hover:underline"
          >
            {{ t('admin.accounts.gemini.quotaPolicy.docs.aiStudio') }}
          </a>
          <a
            :href="geminiQuotaDocs.vertex"
            target="_blank"
            rel="noreferrer"
            class="text-sm text-primary hover:underline"
          >
            {{ t('admin.accounts.gemini.quotaPolicy.docs.vertex') }}
          </a>
        </div>
      </div>

      <!-- API Key Links Section -->
      <div class="border-t border-default pt-6">
        <h3 class="mb-3 text-sm font-semibold text-highlighted">
          {{ t('admin.accounts.gemini.helpDialog.apiKeySection') }}
        </h3>
        <div class="flex flex-wrap gap-3">
          <a
            :href="geminiHelpLinks.apiKey"
            target="_blank"
            rel="noreferrer"
            class="text-sm text-primary hover:underline"
          >
            {{ t('admin.accounts.gemini.accountType.apiKeyLink') }}
          </a>
          <a
            :href="geminiHelpLinks.aiStudioPricing"
            target="_blank"
            rel="noreferrer"
            class="text-sm text-primary hover:underline"
          >
            {{ t('admin.accounts.gemini.accountType.quotaLink') }}
          </a>
        </div>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="primary" variant="solid" @click="showGeminiHelpDialog = false" type="button">
          {{ t('common.close') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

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

import { ref, reactive, computed, watch, nextTick, defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'

import {
  claudeModels,
  getPresetMappingsByPlatform,
  getModelsByPlatform,
  buildModelMappingObject
} from '@/composables/useModelWhitelist'
import AccountErrorPolicySection from '@/components/account/sections/AccountErrorPolicySection.vue'
import AccountForwardingSection from '@/components/account/sections/AccountForwardingSection.vue'
import AccountModelRestrictionSection from '@/components/account/sections/AccountModelRestrictionSection.vue'
import AccountQuotaControlSection from '@/components/account/sections/AccountQuotaControlSection.vue'
import AccountSchedulingFields from '@/components/account/sections/AccountSchedulingFields.vue'
import AccountTempUnschedSection from '@/components/account/sections/AccountTempUnschedSection.vue'
import ModelWhitelistAutoSyncPanel from '@/components/account/ModelWhitelistAutoSyncPanel.vue'
import {
  balanceAlertConfigFromCreateDefaults,
  defaultAPIKeyAccountCreateDefaults,
  rateGuardConfigFromCreateDefaults
} from '@/components/account/upstreamBillingDefaults'
import {
  DEFAULT_POOL_MODE_RETRY_COUNT,
  applyAccountQuotaLimitsExtra,
  applyAnthropicOAuthQuotaExtra,
  buildTempUnschedRules,
  buildValidatedUpstreamBalanceAlertPayload,
  createAccountQuotaLimitsState,
  createAnthropicOAuthQuotaState,
  defaultCreateUpstreamBalanceAlertConfig,
  needsMixedChannelCheck,
  normalizePoolModeRetryCount,
  parsePoolModeRetryStatusCodes,
  resetAccountQuotaLimitsState,
  resetAnthropicOAuthQuotaState,
  supportsUpstreamBillingProbe,
  useCustomErrorCodesForm,
  useMixedChannelCheck,
  useModelMappingHelpers,
  useOpenAIEndpointCapabilities,
  useTempUnschedForm,
  type AnthropicAPIKeyAuthScheme,
  type AnthropicCountTokensFallbackMode,
  type CodexFingerprintMode
} from '@/components/account/sections/useAccountFormPayload'
import { adminAPI } from '@/api/admin'
import {
  createAdminAccountFormAdapter,
  resolveAccountFormCapabilities,
  type AccountFormAdapter
} from '@/components/admin/account/accountAdapter'
import { SCHEDULING_THRESHOLD_PLATFORMS } from '@/api/admin/settings'
import { useQuotaNotifyState } from '@/composables/useQuotaNotifyState'
import {
  useAccountOAuth,
  type AddMethod,
  type AuthInputMethod
} from '@/composables/useAccountOAuth'
import { useOpenAIOAuth } from '@/composables/useOpenAIOAuth'
import { useGeminiOAuth } from '@/composables/useGeminiOAuth'
import { useAntigravityOAuth } from '@/composables/useAntigravityOAuth'
import { useGrokOAuth } from '@/composables/useGrokOAuth'
import type {
  APIKeyAccountCreateDefaults,
  Account,
  ModelWhitelistAutoSyncSettings,
  Proxy,
  UpstreamBillingProbeSettings,
  UpstreamRateGuardConfig,
  AdminGroup,
  Group,
  AccountPlatform,
  AccountType,
  CreateAccountRequest,
  CodexSessionImportMessage,
  OpenAICompactMode,
  OpenAIMultimodalMode,
  OpenAIVideoReadBridgeMode,
  OpenAIResponsesMode,
  OpenAIEndpointCapability,
  UpstreamBalanceAlertConfig
} from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import SettingPanel from '@/components/common/SettingPanel.vue'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import UpstreamRequestIdHeaderField from '@/components/account/UpstreamRequestIdHeaderField.vue'
import UpstreamBalanceAlertCard from '@/components/account/UpstreamBalanceAlertCard.vue'
import ZeroOutputBillingPolicySection from '@/components/account/ZeroOutputBillingPolicySection.vue'
import {
  normalizeRelayKeepaliveEvents,
  normalizeVendorFingerprint,
  normalizeZeroOutputClientCancelPolicy,
} from '@/utils/zeroOutputBilling'
import type { ZeroOutputClientCancelPolicy } from '@/types'
import {
  OPENAI_IMAGE_SIZE_TIERS,
  applyOpenAIImageSizeTiersToExtra,
  type OpenAIImageSizeTier
} from '@/components/account/openaiImageSizeTiers'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import Toggle from '@/components/common/Toggle.vue'
import GrokBaseUrlPresets from '@/components/account/GrokBaseUrlPresets.vue'
import CnBaseUrlPresets from '@/components/account/CnBaseUrlPresets.vue'
import HeaderOverrideEditor from '@/components/account/HeaderOverrideEditor.vue'
import { allSelectedGroupsEnableLongContextPricing } from '@/components/account/longContextBilling'
import { ensureSubmittableAccountConcurrency } from '@/components/account/accountConcurrency'
import {
  OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY,
  isCustomOpenAIBaseUrl
} from '@/components/account/openaiServiceTierBilling'
import {
  applyAntigravityProjectID,
  applyHeaderOverride,
  applyInterceptWarmup,
  cnSupportsNativeResponses,
  defaultCNAdaptiveBaseUrls,
  defaultCNBaseUrl,
  isAdaptiveProtocolPlatform,
  isCNProviderPlatform,
  isHeaderOverrideCapable,
  validateHeaderOverrideRows,
  type AdaptiveProtocolPlatform,
  type CnAccountMode,
  type CnApiProtocol,
  type CnNativeApiProtocol,
  type CnProviderPlatform,
  type HeaderOverrideRow
} from '@/components/account/credentialsBuilder'
import {
  formatDateTimeLocalInput,
  getBrowserTimeZone,
  parseDateTimeLocalInput
} from '@/utils/format'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import { supportsAccountQuota } from '@/utils/accountQuota'
import { VERTEX_LOCATION_OPTIONS } from '@/constants/account'
import {
  OPENAI_WS_MODE_OFF,
  isOpenAIWSModeEnabled,
  type OpenAIWSMode
} from '@/utils/openaiWsMode'
const loadOAuthAuthorizationFlow = () => import('./OAuthAuthorizationFlow.vue')
const OAuthAuthorizationFlow = defineAsyncComponent(loadOAuthAuthorizationFlow)
import { getActivePinia } from 'pinia'
import { useOnboardingStore } from '@/stores/onboarding'

// Compact selectable UPageCard (platform / type pickers): selection shows as the primary ring.
const choiceCardUi = { root: 'cursor-pointer text-start hover:bg-elevated/50 focus-visible:outline-2 focus-visible:outline-primary', container: 'p-3 sm:p-3 gap-0 lg:flex', wrapper: 'flex-row items-center gap-3', leading: 'mb-0', leadingIcon: 'size-5 text-muted', title: 'text-sm font-medium', description: 'mt-0.5 text-xs text-muted' }
// Gemini help dialog: quota policy per channel (channel shown on the first row of each group).
const geminiQuotaPolicyColumns = computed(() => [
  { accessorKey: 'channel', header: t('admin.accounts.gemini.quotaPolicy.columns.channel'), meta: { class: { td: 'font-medium text-highlighted' } } },
  { accessorKey: 'account', header: t('admin.accounts.gemini.quotaPolicy.columns.account') },
  { accessorKey: 'limits', header: t('admin.accounts.gemini.quotaPolicy.columns.limits') }
])
const geminiQuotaPolicyRows = computed(() => [
  { channel: t('admin.accounts.gemini.quotaPolicy.rows.googleOne.channel'), account: 'Free', limits: t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsFree') },
  { channel: '', account: 'Pro', limits: t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsPro') },
  { channel: '', account: 'Ultra', limits: t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsUltra') },
  { channel: t('admin.accounts.gemini.quotaPolicy.rows.gcp.channel'), account: 'Standard', limits: t('admin.accounts.gemini.quotaPolicy.rows.gcp.limitsStandard') },
  { channel: '', account: 'Enterprise', limits: t('admin.accounts.gemini.quotaPolicy.rows.gcp.limitsEnterprise') },
  { channel: t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.channel'), account: 'Free', limits: t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.limitsFree') },
  { channel: '', account: 'Paid', limits: t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.limitsPaid') }
])

// Type for exposed OAuthAuthorizationFlow component
// Note: defineExpose automatically unwraps refs, so we use the unwrapped types
interface OAuthFlowExposed {
  authCode: string
  oauthState: string
  projectId: string
  sessionKey: string
  refreshToken: string
  sessionToken: string
  codexSession: string
  codexPAT: string
  ssoCookie: string
  inputMethod: AuthInputMethod
  reset: () => void
}

const { t } = useI18n()
const browserTimeZone = getBrowserTimeZone()

const oauthStepTitle = computed(() => {
  if (form.platform === 'openai') return t('admin.accounts.oauth.openai.title')
  if (form.platform === 'gemini') return t('admin.accounts.oauth.gemini.title')
  if (form.platform === 'antigravity') return t('admin.accounts.oauth.antigravity.title')
  if (form.platform === 'grok') return t('admin.accounts.oauth.grok.title')
  return t('admin.accounts.oauth.title')
})

// Platform-specific hints for API Key type
// 上游ID：直接上游声明请求标识的响应头名，留空不记录。
const upstreamRequestIdHeader = ref('')
const circuitBreakerEnabled = ref(true)
const zeroOutputClientCancelPolicy = ref<ZeroOutputClientCancelPolicy>('')
const relayKeepaliveEvents = ref<string[]>([])
const upstreamVendorFingerprint = ref('')
const withUpstreamRequestIdHeader = <T extends Record<string, unknown> | undefined>(extra: T): T | Record<string, unknown> => {
  const name = upstreamRequestIdHeader.value.trim()
  const policy = normalizeZeroOutputClientCancelPolicy(zeroOutputClientCancelPolicy.value)
  const keepalive = normalizeRelayKeepaliveEvents(relayKeepaliveEvents.value)
  const vendor = normalizeVendorFingerprint(upstreamVendorFingerprint.value)
  const circuitBreakerDisabled = !circuitBreakerEnabled.value
  if (!name && !policy && keepalive.length === 0 && !vendor && !circuitBreakerDisabled) return extra
  const next: Record<string, unknown> = { ...(extra || {}) }
  if (name) next.upstream_request_id_header = name
  if (policy) next.zero_output_client_cancel_policy = policy
  if (keepalive.length > 0) next.relay_keepalive_events = keepalive
  if (vendor) next.upstream_vendor_fingerprint = vendor
  if (circuitBreakerDisabled) next.circuit_breaker_enabled = false
  return next
}

const baseUrlHint = computed(() => {
  if (isGeminiProtocolAccount.value) return t('admin.accounts.gemini.accountType.customProtocolHint')
  if (form.platform === 'openai') return t('admin.accounts.openai.baseUrlHint')
  if (form.platform === 'gemini') return t('admin.accounts.gemini.baseUrlHint')
  if (form.platform === 'grok') return ''
  return t('admin.accounts.baseUrlHint')
})

const apiKeyHint = computed(() => {
  if (form.type === 'cloudflare') return ''
  if (isGeminiProtocolAccount.value) return t('admin.accounts.openai.apiKeyHint')
  if (form.platform === 'openai') return t('admin.accounts.openai.apiKeyHint')
  if (form.platform === 'gemini') return t('admin.accounts.gemini.apiKeyHint')
  if (form.platform === 'grok') return ''
  return t('admin.accounts.apiKeyHint')
})

// Base URL / API Key 占位符：国产供应商随账号类型变化。
const apiKeyBaseUrlPlaceholder = computed(() => {
  if (isAdaptiveProtocolAccount.value) {
    return defaultCNBaseUrl(form.platform, accountMode.value, apiProtocol.value) || 'https://your-upstream/v1'
  }
  switch (form.platform) {
    case 'openai':
      return 'https://api.openai.com'
    case 'gemini':
      return 'https://generativelanguage.googleapis.com'
    case 'grok':
      return 'https://api.x.ai/v1'
    case 'typesafe':
      return 'https://api.typesafe.ai'
    default:
      return 'https://api.anthropic.com'
  }
})

const apiKeyValuePlaceholder = computed(() => {
  switch (form.platform) {
    case 'openai':
      return 'sk-proj-...'
    case 'gemini':
      return 'AIza...'
    case 'grok':
      return 'xai-...'
    case 'kimi':
      return 'sk-...'
    case 'zhipu':
      return '<api-key>.<secret>'
    case 'deepseek':
      return 'sk-...'
    case 'minimax':
      return 'sk-...'
    case 'typesafe':
      return 'ts-...'
    default:
      return 'sk-ant-...'
  }
})

interface Props {
  show: boolean
  proxies?: Proxy[]
  groups: (AdminGroup | (Group & { account_count?: number }))[]
  adapter?: AccountFormAdapter
}

const props = withDefaults(defineProps<Props>(), {
  proxies: () => [],
})
const emit = defineEmits<{
  close: []
  created: [account?: Account]
  'created-and-test': [account: Account]
}>()

const defaultAdminAdapter = createAdminAccountFormAdapter()
const activeAdapter = computed<AccountFormAdapter>(() => props.adapter ?? defaultAdminAdapter)
const formCaps = computed(() => resolveAccountFormCapabilities(activeAdapter.value))
const pendingSaveAndTest = ref(false)
const defaultAccountCategory = () => (formCaps.value.allowInteractiveOAuth ? 'oauth-based' : 'apikey')
const defaultAntigravityAccountType = (): 'oauth' | 'upstream' =>
  formCaps.value.allowInteractiveOAuth ? 'oauth' : 'upstream'

const appStore = useAppStore()

const hideAccountLongContextBilling = computed(() => {
  return allSelectedGroupsEnableLongContextPricing(form.group_ids, props.groups as AdminGroup[])
})

// OAuth composables
const oauth = useAccountOAuth() // For Anthropic OAuth
const openaiOAuth = useOpenAIOAuth() // For OpenAI OAuth
const geminiOAuth = useGeminiOAuth() // For Gemini OAuth
const antigravityOAuth = useAntigravityOAuth() // For Antigravity OAuth
const grokOAuth = useGrokOAuth() // For Grok OAuth

// Computed: current OAuth state for template binding
const currentAuthUrl = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.authUrl.value
  if (form.platform === 'gemini') return geminiOAuth.authUrl.value
  if (form.platform === 'antigravity') return antigravityOAuth.authUrl.value
  if (form.platform === 'grok') return grokOAuth.authUrl.value
  return oauth.authUrl.value
})

const currentSessionId = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.sessionId.value
  if (form.platform === 'gemini') return geminiOAuth.sessionId.value
  if (form.platform === 'antigravity') return antigravityOAuth.sessionId.value
  if (form.platform === 'grok') return grokOAuth.sessionId.value
  return oauth.sessionId.value
})

const currentOAuthLoading = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.loading.value
  if (form.platform === 'gemini') return geminiOAuth.loading.value
  if (form.platform === 'antigravity') return antigravityOAuth.loading.value
  if (form.platform === 'grok') return grokOAuth.loading.value
  return oauth.loading.value
})

const currentOAuthError = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.error.value
  if (form.platform === 'gemini') return geminiOAuth.error.value
  if (form.platform === 'antigravity') return antigravityOAuth.error.value
  if (form.platform === 'grok') return grokOAuth.error.value
  return oauth.error.value
})

// Refs
const oauthFlowRef = ref<OAuthFlowExposed | null>(null)

// Model mapping type
interface ModelMapping {
  from: string
  to: string
}

// State
const step = ref(1)
const wizardStep = ref(0)
const wizardVisitedSteps = reactive(new Set<number>([0]))
const submitting = ref(false)
const accountCategory = ref<'oauth-based' | 'apikey' | 'cloudflare' | 'bedrock' | 'service_account'>(defaultAccountCategory()) // UI selection for account category
const addMethod = ref<AddMethod>('oauth') // For oauth-based: 'oauth' or 'setup-token'
const apiKeyBaseUrl = ref('https://api.anthropic.com')
const apiKeyValue = ref('')
const cloudflareAccountID = ref('')
const globalCreateDefaults = ref<APIKeyAccountCreateDefaults>(defaultAPIKeyAccountCreateDefaults())
const globalProbeSettings = ref<UpstreamBillingProbeSettings | null>(null)
const globalModelAutoSyncSettings = ref<ModelWhitelistAutoSyncSettings | null>(null)
const createDefaultsTouched = reactive({
  pool: false,
  probe: false,
  rateSync: false,
  balanceAlert: false,
  modelAutoSync: false
})
const upstreamBillingAutoProbeEnabled = ref(true)
const upstreamBillingRateSyncEnabled = ref(true)
const upstreamBillingProbeIntervalInput = ref('')
const upstreamBillingProbeBalanceIntervalInput = ref('')
const modelAutoSyncEnabled = ref(true)
const modelAutoSyncIntervalHours = ref<number | null>(null)
const upstreamRateGuardConfig = ref<UpstreamRateGuardConfig>(rateGuardConfigFromCreateDefaults())

const probeRateIntervalPlaceholder = computed(() => {
  const mins = globalProbeSettings.value?.interval_minutes
  return typeof mins === 'number' && mins >= 5
    ? t('admin.accounts.upstreamBilling.followGlobalDefaultWithMinutes', { minutes: mins })
    : t('admin.accounts.upstreamBilling.followGlobalDefault')
})
const probeBalanceIntervalPlaceholder = computed(() => {
  const mins = globalProbeSettings.value?.balance_interval_minutes ?? globalProbeSettings.value?.interval_minutes
  return typeof mins === 'number' && mins >= 5
    ? t('admin.accounts.upstreamBilling.followGlobalDefaultWithMinutes', { minutes: mins })
    : t('admin.accounts.upstreamBilling.followGlobalDefault')
})

const handleCreateModelAutoSyncEnabledChange = (val: boolean) => {
  createDefaultsTouched.modelAutoSync = true
  modelAutoSyncEnabled.value = val
}
const handleCreateModelAutoSyncIntervalChange = (val: number | null) => {
  createDefaultsTouched.modelAutoSync = true
  modelAutoSyncIntervalHours.value = val
}

const applyLoadedCreateDefaults = (defaults: APIKeyAccountCreateDefaults) => {
  if (!createDefaultsTouched.pool) {
    if (form.type === 'apikey') {
      poolModeEnabled.value = defaults.pool_mode_enabled
    }
    poolModeRetryCount.value = defaults.pool_mode_retry_count
  }
  if (!createDefaultsTouched.probe) {
    upstreamBillingAutoProbeEnabled.value = defaults.upstream_billing_probe_enabled
  }
  if (!createDefaultsTouched.rateSync) {
    upstreamBillingRateSyncEnabled.value =
      upstreamBillingAutoProbeEnabled.value && defaults.upstream_billing_rate_sync_enabled
  }
  if (!createDefaultsTouched.balanceAlert) {
    upstreamBalanceAlertConfig.value = balanceAlertConfigFromCreateDefaults(defaults)
  }
  upstreamRateGuardConfig.value = rateGuardConfigFromCreateDefaults(defaults)
}

const hydrateGlobalCreateDefaults = async () => {
  if (!formCaps.value.allowModelWhitelistAutoSync) return
  if (typeof adminAPI.accounts.getAPIKeyAccountCreateDefaults === 'function') {
    void Promise.resolve(adminAPI.accounts.getAPIKeyAccountCreateDefaults()).then((loaded) => {
      if (!loaded) return
      const merged = { ...defaultAPIKeyAccountCreateDefaults(), ...loaded }
      globalCreateDefaults.value = merged
      applyLoadedCreateDefaults(merged)
    }).catch(() => {
      // Keep built-in defaults on error.
    })
  }
  if (typeof adminAPI.accounts.getUpstreamBillingProbeSettings === 'function') {
    void Promise.resolve(adminAPI.accounts.getUpstreamBillingProbeSettings()).then((loaded) => {
      if (loaded) globalProbeSettings.value = loaded
    }).catch(() => {})
  }
  if (typeof adminAPI.accounts.getModelWhitelistAutoSyncSettings === 'function') {
    void Promise.resolve(adminAPI.accounts.getModelWhitelistAutoSyncSettings()).then((loaded) => {
      if (!loaded) return
      globalModelAutoSyncSettings.value = loaded
      if (!createDefaultsTouched.modelAutoSync) {
        modelAutoSyncEnabled.value = loaded.default_enabled !== false
      }
    }).catch(() => {})
  }
}

const parseOptionalProbeIntervalMinutes = (raw: string | number | null | undefined): { valid: boolean; value: number | null } => {
  const s = String(raw ?? '').trim()
  if (s === '') return { valid: true, value: null }
  const n = Number(s)
  if (!Number.isFinite(n) || !Number.isInteger(n) || n < 5 || n > 1440) {
    return { valid: false, value: null }
  }
  return { valid: true, value: n }
}
const upstreamBalanceAlertConfig = ref<UpstreamBalanceAlertConfig>(defaultCreateUpstreamBalanceAlertConfig())
const schedulingFieldsRef = ref<InstanceType<typeof AccountSchedulingFields> | null>(null)

const handleUpstreamBillingRateSyncChange = (enabled: boolean) => {
  createDefaultsTouched.rateSync = true
  upstreamBillingRateSyncEnabled.value = enabled
  if (enabled) {
    createDefaultsTouched.probe = true
    upstreamBillingAutoProbeEnabled.value = true
  }
}

const handleUpstreamBillingAutoProbeChange = (enabled: boolean) => {
  createDefaultsTouched.probe = true
  upstreamBillingAutoProbeEnabled.value = enabled
  if (!enabled) {
    createDefaultsTouched.rateSync = true
    upstreamBillingRateSyncEnabled.value = false
  }
}

const handleUpstreamBalanceAlertConfigChange = (next: UpstreamBalanceAlertConfig) => {
  createDefaultsTouched.balanceAlert = true
  const turningOn =
    (!upstreamBalanceAlertConfig.value.enabled && next.enabled) ||
    (!upstreamBalanceAlertConfig.value.auto_pause_enabled && next.auto_pause_enabled)
  upstreamBalanceAlertConfig.value = next
  if (turningOn && !upstreamBillingAutoProbeEnabled.value) {
    createDefaultsTouched.probe = true
    upstreamBillingAutoProbeEnabled.value = true
  }
}

// ── 国产供应商（Kimi / Zhipu / DeepSeek）账号类型、API 协议与端点 ──
const accountMode = ref<CnAccountMode>('payg')
// API 协议决定转发端点与格式：cc=现有转换链，anthropic=原生直通（Claude Code），
// responses=deepseek / kimi 原生 Responses 端点（Codex）。与账号类型正交。
const apiProtocol = ref<CnApiProtocol>('adaptive')
// 智谱团队版 Coding Plan：组织/项目 ID，写入 credentials 供额度探测切换团队端点
const zhipuOrganization = ref('')
const zhipuProject = ref('')
const adaptiveBaseUrls = ref<Record<CnNativeApiProtocol, string>>({
  chat_completions: '',
  anthropic: '',
  responses: ''
})
const copilotSDKEnabled = ref(false)
const geminiUseCustomProtocol = ref(false)
const geminiCacheSettings = ref(readGeminiCacheSettings())
const isCNPlatform = computed(() => isCNProviderPlatform(form.platform))
const isGeminiProtocolAccount = computed(
  () => form.platform === 'gemini' && accountCategory.value === 'apikey' && geminiUseCustomProtocol.value
)
const isAdaptiveProtocolAccount = computed(
  () => isCNPlatform.value || isGeminiProtocolAccount.value
)
// 账号级自动停调阈值覆盖（创建时可选）：写入 credentials.account_scheduling_threshold。
// 仅对后端白名单平台显示；关闭/留空 = 跟随系统平台阈值。
const ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY = 'account_scheduling_threshold'
const createSchedulingThresholdOverrideEnabled = ref(false)
const createSchedulingThresholdOverrideValue = ref(100)
// handleSubmit 中走到通用 apikey 创建分支的条件：其余分支（OAuth 流程、Cloudflare、
// Bedrock、Antigravity upstream、service_account）都会先行返回，不会写入阈值。
const submitsViaGenericApiKeyPath = computed(
  () =>
    !isOAuthFlow.value &&
    !(form.platform === 'openai' && accountCategory.value === 'cloudflare') &&
    !(form.platform === 'anthropic' && accountCategory.value === 'bedrock') &&
    !(form.platform === 'antigravity' && antigravityAccountType.value === 'upstream') &&
    !(
      (form.platform === 'gemini' || form.platform === 'anthropic') &&
      accountCategory.value === 'service_account'
    )
)
const supportsCreateSchedulingThresholdOverride = computed(
  () =>
    (SCHEDULING_THRESHOLD_PLATFORMS as readonly string[]).includes(form.platform) &&
    submitsViaGenericApiKeyPath.value
)
// CnBaseUrlPresets 的 platform prop 是平台字面量联合类型，模板里不能写
// `as` 断言（其中的 `|` 会被 eslint 误判为 Vue2 filter 语法），经此 computed 传递。
const cnPresetPlatform = computed<CnProviderPlatform>(() => {
  if (isCNProviderPlatform(form.platform)) {
    return form.platform
  }
  return 'kimi'
})
// Protocol options: responses is DeepSeek / Kimi / MiniMax / Gemini custom upstream.
const cnProtocolOptions = computed<Array<{ value: CnApiProtocol; labelKey: string }>>(() => {
  const opts: Array<{ value: CnApiProtocol; labelKey: string }> = [
    { value: 'adaptive', labelKey: 'adaptive' },
    { value: 'chat_completions', labelKey: 'chatCompletions' },
    { value: 'anthropic', labelKey: 'anthropic' }
  ]
  if (cnSupportsNativeResponses(form.platform)) {
    opts.push({ value: 'responses', labelKey: 'responses' })
  }
  return opts
})
const adaptiveProtocolEndpointOptions = computed<Array<{ value: CnNativeApiProtocol; labelKey: string }>>(() => {
  const opts: Array<{ value: CnNativeApiProtocol; labelKey: string }> = [
    { value: 'chat_completions', labelKey: 'chatCompletions' },
    { value: 'anthropic', labelKey: 'anthropic' }
  ]
  if (cnSupportsNativeResponses(form.platform)) opts.push({ value: 'responses', labelKey: 'responses' })
  return opts
})

function resetAdaptiveBaseUrls(platform: AdaptiveProtocolPlatform, mode: CnAccountMode) {
  adaptiveBaseUrls.value = defaultCNAdaptiveBaseUrls(platform, mode)
}
// 切换国产供应商平台：强制 apikey 类型，deepseek 无 coding 套餐故锁定 payg，
// 协议回落 adaptive，并把 base url 重置为该平台默认端点。
function selectCNPlatform(platform: CnProviderPlatform) {
  form.platform = platform
  form.type = 'apikey'
  accountCategory.value = 'apikey'
  apiProtocol.value = 'adaptive'
  if (platform === 'deepseek') {
    accountMode.value = 'payg'
  }
  apiKeyBaseUrl.value = defaultCNBaseUrl(platform, accountMode.value, apiProtocol.value)
  resetAdaptiveBaseUrls(platform, accountMode.value)
}
// TypeSafe 仅支持 apikey + 原生 System One 协议，模型固定 jev-latest。
function selectTypeSafePlatform() {
  form.platform = 'typesafe'
  form.type = 'apikey'
  accountCategory.value = 'apikey'
  apiKeyBaseUrl.value = 'https://api.typesafe.ai'
  allowedModels.value = ['jev-latest']
}
// 账号类型 / 协议变更时同步默认 base url。
watch(accountMode, (mode, previousMode) => {
  if (!isAdaptiveProtocolAccount.value || !isAdaptiveProtocolPlatform(form.platform)) return
  if (apiProtocol.value === 'adaptive') {
    const previousDefaults = defaultCNAdaptiveBaseUrls(form.platform, previousMode)
    const nextDefaults = defaultCNAdaptiveBaseUrls(form.platform, mode)
    for (const item of adaptiveProtocolEndpointOptions.value) {
      if (!adaptiveBaseUrls.value[item.value] || adaptiveBaseUrls.value[item.value] === previousDefaults[item.value]) {
        adaptiveBaseUrls.value[item.value] = nextDefaults[item.value]
      }
    }
    apiKeyBaseUrl.value = adaptiveBaseUrls.value.chat_completions
    return
  }
  apiKeyBaseUrl.value = defaultCNBaseUrl(form.platform, mode, apiProtocol.value)
})
watch(apiProtocol, (protocol) => {
  if (!isAdaptiveProtocolAccount.value || !isAdaptiveProtocolPlatform(form.platform)) return
  if (protocol === 'adaptive') {
    const defaults = defaultCNAdaptiveBaseUrls(form.platform, accountMode.value)
    for (const item of adaptiveProtocolEndpointOptions.value) {
      if (!adaptiveBaseUrls.value[item.value]) adaptiveBaseUrls.value[item.value] = defaults[item.value]
    }
    apiKeyBaseUrl.value = adaptiveBaseUrls.value.chat_completions
    return
  }
  apiKeyBaseUrl.value = defaultCNBaseUrl(form.platform, accountMode.value, protocol)
})
watch(geminiUseCustomProtocol, (enabled) => {
  if (form.platform !== 'gemini' || accountCategory.value !== 'apikey') return
  if (enabled) {
    apiProtocol.value = 'adaptive'
    resetAdaptiveBaseUrls('gemini', 'payg')
    apiKeyBaseUrl.value = adaptiveBaseUrls.value.chat_completions || adaptiveBaseUrls.value.responses || 'https://your-upstream/v1'
    return
  }
  apiKeyBaseUrl.value = 'https://generativelanguage.googleapis.com'
})
// 点击预设端点：同时回填 base url、账号类型与协议。
function onCnPresetSelect(preset: { mode: CnAccountMode; protocol: CnApiProtocol; url: string }) {
  accountMode.value = preset.mode
  apiProtocol.value = preset.protocol
  apiKeyBaseUrl.value = preset.url
}

const syncPreviewCredentials = computed(() => {
  if (!apiKeyValue.value) return undefined
  const baseUrl = isAdaptiveProtocolAccount.value && apiProtocol.value === 'adaptive'
    ? adaptiveBaseUrls.value.chat_completions.trim() || apiKeyBaseUrl.value.trim()
    : apiKeyBaseUrl.value.trim()
  const modelMapping = buildModelMappingObject(
    modelRestrictionMode.value,
    allowedModels.value,
    modelMappings.value
  )
  const preview: {
    platform: string
    type: string
    base_url?: string
    account_id?: string
    api_key: string
    api_protocol?: string
    api_base_urls?: Record<string, string>
    model_mapping?: Record<string, string>
  } = {
    platform: form.platform,
    type: form.type,
    api_key: apiKeyValue.value,
    ...(modelMapping ? { model_mapping: modelMapping } : {})
  }
  if (form.type === 'cloudflare') {
    preview.account_id = cloudflareAccountID.value.trim()
  } else {
    preview.base_url = baseUrl || undefined
  }
  if (form.platform === 'gemini' && accountCategory.value === 'apikey') {
    const customBase = (baseUrl || '').toLowerCase()
    const isOfficialGoogle = customBase.includes('generativelanguage.googleapis.com')
    if (isGeminiProtocolAccount.value || (customBase && !isOfficialGoogle)) {
      preview.api_protocol = isGeminiProtocolAccount.value ? apiProtocol.value : 'chat_completions'
      if (isGeminiProtocolAccount.value && apiProtocol.value === 'adaptive') {
        preview.api_base_urls = {
          chat_completions: adaptiveBaseUrls.value.chat_completions.trim() || baseUrl,
          anthropic: adaptiveBaseUrls.value.anthropic.trim(),
          responses: adaptiveBaseUrls.value.responses.trim()
        }
      }
    }
  }
  return preview
})

const detectUpstreamRequestIdCredentials = computed(() => {
  if (form.type === 'bedrock') return undefined
  const isAntigravityUpstream =
    form.platform === 'antigravity' && antigravityAccountType.value === 'upstream'
  const effectiveType = isAntigravityUpstream ? 'apikey' : form.type
  const rawApiKey = isAntigravityUpstream ? upstreamApiKey.value.trim() : apiKeyValue.value.trim()
  const baseUrl = isAntigravityUpstream
    ? upstreamBaseUrl.value.trim()
    : isAdaptiveProtocolAccount.value && apiProtocol.value === 'adaptive'
      ? adaptiveBaseUrls.value.chat_completions.trim() || apiKeyBaseUrl.value.trim()
      : apiKeyBaseUrl.value.trim()
  const preview: {
    platform: string
    type: string
    base_url?: string
    account_id?: string
    api_key?: string
    api_protocol?: string
    api_base_urls?: Record<string, string>
    account_mode?: string
    anthropic_apikey_auth_scheme?: string
    proxy_id?: number | null
  } = {
    platform: form.platform,
    type: effectiveType,
    ...(rawApiKey ? { api_key: rawApiKey } : {}),
    ...(form.proxy_id ? { proxy_id: form.proxy_id } : {})
  }
  if (effectiveType === 'cloudflare') {
    preview.account_id = cloudflareAccountID.value.trim()
  } else if (effectiveType === 'apikey' || effectiveType === 'upstream') {
    preview.base_url = baseUrl || undefined
  }
  if (form.platform === 'anthropic' && form.type === 'apikey') {
    preview.anthropic_apikey_auth_scheme = anthropicAPIKeyAuthScheme.value
  }
  if (isAdaptiveProtocolAccount.value && form.type === 'apikey') {
    preview.api_protocol = apiProtocol.value
    preview.account_mode = accountMode.value
    if (apiProtocol.value === 'adaptive') {
      preview.api_base_urls = {
        chat_completions: adaptiveBaseUrls.value.chat_completions.trim() || baseUrl,
        anthropic: adaptiveBaseUrls.value.anthropic.trim(),
        responses: adaptiveBaseUrls.value.responses.trim()
      }
    }
  } else if (form.platform === 'gemini' && accountCategory.value === 'apikey') {
    const customBase = (baseUrl || '').toLowerCase()
    const isOfficialGoogle = customBase.includes('generativelanguage.googleapis.com')
    if (isGeminiProtocolAccount.value || (customBase && !isOfficialGoogle)) {
      preview.api_protocol = isGeminiProtocolAccount.value ? apiProtocol.value : 'chat_completions'
      if (isGeminiProtocolAccount.value && apiProtocol.value === 'adaptive') {
        preview.api_base_urls = {
          chat_completions: adaptiveBaseUrls.value.chat_completions.trim() || baseUrl,
          anthropic: adaptiveBaseUrls.value.anthropic.trim(),
          responses: adaptiveBaseUrls.value.responses.trim()
        }
      }
    }
  }
  return preview
})

const quotaLimits = reactive(createAccountQuotaLimitsState())
const modelMappings = ref<ModelMapping[]>([])
const modelMappingFromKeys = computed(() =>
  modelMappings.value.map((mapping) => mapping.from).filter(Boolean)
)
const openAICompactModelMappings = ref<ModelMapping[]>([])
const modelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const allowedModels = ref<string[]>([])
const upstreamModelsPreviewed = ref(false)
const poolModeEnabled = ref(!formCaps.value.allowInteractiveOAuth)
const poolModeRetryCount = ref(DEFAULT_POOL_MODE_RETRY_COUNT)
const poolModeRetryStatusCodesInput = ref('')
const {
  customErrorCodesEnabled,
  selectedErrorCodes,
  customErrorCodeInput,
  toggleErrorCode,
  addCustomErrorCode,
  removeErrorCode
} = useCustomErrorCodesForm()
const headerOverrideEnabled = ref(false)
const headerOverrideRows = ref<HeaderOverrideRow[]>([])

// Grok OAuth：自定义上游地址（base_url 仅改写转发端点，OAuth 授权/刷新不受影响）
const grokOAuthCustomBaseUrlEnabled = ref(false)
const grokOAuthBaseUrl = ref('')

// Grok OAuth 三条创建路径（授权码/RT 批量/SSO 批量）共用的前置校验。
// 授权码路径必须在兑换 code 之前调用，避免校验失败时白白消耗一次性授权码。
const validateGrokOAuthUpstreamConfig = (): boolean => {
  if (grokOAuthCustomBaseUrlEnabled.value) {
    const trimmed = grokOAuthBaseUrl.value.trim()
    if (!trimmed) {
      appStore.showError(t('admin.accounts.grokCustomBaseUrl.required'))
      return false
    }
    if (!/^https?:\/\//i.test(trimmed)) {
      appStore.showError(t('admin.accounts.grokCustomBaseUrl.invalid'))
      return false
    }
  }
  if (headerOverrideEnabled.value) {
    const headerError = validateHeaderOverrideRows(headerOverrideRows.value, {
      allowVariables: false
    })
    if (headerError) {
      appStore.showError(t(`admin.accounts.headerOverride.${headerError}`))
      return false
    }
  }
  return true
}

// 把已通过校验的自定义上游地址与请求头覆写写入 credentials
const applyGrokOAuthUpstreamConfig = (credentials: Record<string, unknown>) => {
  if (grokOAuthCustomBaseUrlEnabled.value) {
    credentials.base_url = grokOAuthBaseUrl.value.trim()
  }
  applyHeaderOverride(credentials, headerOverrideEnabled.value, headerOverrideRows.value, 'create')
}
const interceptWarmupRequests = ref(false)
const autoPauseOnExpired = ref(true)
const openaiPassthroughEnabled = ref(false)
// OpenAI Codex namespace 工具摊平兼容开关（仅 OAuth），缺省关闭即原样保留
const openaiFlattenNamespacesEnabled = ref(false)
const openAILongContextBillingEnabled = ref(false)
const openAILongContextBillingTouched = ref(false)
const openAIIgnoreDefaultServiceTierDowngradeEnabled = ref(false)
watch(apiKeyBaseUrl, () => {
  openAIIgnoreDefaultServiceTierDowngradeEnabled.value = false
}, { flush: 'sync' })
const ignoreDefaultTierDowngrade = computed<boolean>(() =>
  isCustomOpenAIBaseUrl(apiKeyBaseUrl.value) && openAIIgnoreDefaultServiceTierDowngradeEnabled.value
)
const showOpenAIIgnoreDefaultServiceTierDowngradeHint = computed(
  () =>
    form.platform === 'openai' &&
    accountCategory.value === 'apikey' &&
    !ignoreDefaultTierDowngrade.value &&
    isCustomOpenAIBaseUrl(apiKeyBaseUrl.value)
)
const openAICompactMode = ref<OpenAICompactMode>('auto')
const openAIMultimodalMode = ref<OpenAIMultimodalMode>('auto')
const openAIMultimodalAutoProbeEnabled = ref(true)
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
const codexRequestCompressionEnabled = ref(false)
const codexFingerprintMode = ref<CodexFingerprintMode>('off')
const codexVideoReadBridgeMode = ref<OpenAIVideoReadBridgeMode>('auto')
const anthropicPassthroughEnabled = ref(false)
const anthropicAPIKeyAuthScheme = ref<AnthropicAPIKeyAuthScheme>('x_api_key')
const anthropicCountTokensFallbackMode = ref<AnthropicCountTokensFallbackMode>('off')
const webSearchEmulationMode = ref('default')
const webSearchGlobalEnabled = ref(false)

const toggleOpenAILongContextBilling = () => {
  openAILongContextBillingEnabled.value = !openAILongContextBillingEnabled.value
  openAILongContextBillingTouched.value = true
}
const {
  globalEnabled: quotaNotifyGlobalEnabled,
  state: quotaNotifyState,
  loadGlobalState: loadQuotaNotifyGlobal,
  writeToExtra: writeQuotaNotifyToExtra,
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
const mixedScheduling = ref(false) // For antigravity accounts: enable mixed scheduling
const allowOverages = ref(false) // For antigravity accounts: enable AI Credits overages
const antigravityAccountType = ref<'oauth' | 'upstream'>(defaultAntigravityAccountType()) // For antigravity: oauth or upstream
const antigravityProjectId = ref('')
const upstreamBaseUrl = ref('') // For upstream type: base URL
const upstreamApiKey = ref('') // For upstream type: API key
const antigravityModelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const antigravityWhitelistModels = ref<string[]>([])
const antigravityModelMappings = ref<ModelMapping[]>([])
const antigravityMappingFromKeys = computed(() =>
  antigravityModelMappings.value.map((mapping) => mapping.from).filter(Boolean)
)
const antigravityPresetMappings = computed(() => getPresetMappingsByPlatform('antigravity'))
const bedrockPresets = computed(() => getPresetMappingsByPlatform('bedrock'))

// Bedrock credentials
const bedrockAuthMode = ref<'sigv4' | 'apikey'>('sigv4')
const bedrockAccessKeyId = ref('')
const bedrockSecretAccessKey = ref('')
const bedrockSessionToken = ref('')
const bedrockRegion = ref('us-east-1')
const bedrockForceGlobal = ref(false)
const bedrockApiKeyValue = ref('')
const vertexServiceAccountFileInput = ref<HTMLInputElement | null>(null)
const vertexServiceAccountJson = ref('')
const vertexProjectId = ref('')
const vertexClientEmail = ref('')
const vertexLocation = ref('global')
const vertexServiceAccountDragActive = ref(false)
const {
  tempUnschedEnabled,
  tempUnschedRules,
  tempUnschedPresets,
  getTempUnschedRuleKey,
  addTempUnschedRule,
  removeTempUnschedRule,
  moveTempUnschedRule,
  applyTempUnschedConfig
} = useTempUnschedForm('create-temp-unsched-rule')
const getModelMappingKey = createStableObjectKeyResolver<ModelMapping>('create-model-mapping')
const getOpenAICompactModelMappingKey = createStableObjectKeyResolver<ModelMapping>('create-openai-compact-model-mapping')
const getAntigravityModelMappingKey = createStableObjectKeyResolver<ModelMapping>('create-antigravity-model-mapping')
const geminiOAuthType = ref<'code_assist' | 'google_one' | 'ai_studio'>('google_one')
const geminiAIStudioOAuthEnabled = ref(false)
const {
  openAIEndpointCapabilityOptions,
  openAITextGenerationCapabilityEnabled,
  toggleOpenAIEndpointCapability,
  applyOpenAIEndpointCapabilities
} = useOpenAIEndpointCapabilities(openAIResponsesMode, openAIEndpointCapabilities)

function buildAntigravityExtra(): Record<string, unknown> | undefined {
  const extra: Record<string, unknown> = {}
  if (mixedScheduling.value) extra.mixed_scheduling = true
  if (allowOverages.value) extra.allow_overages = true
  return Object.keys(extra).length > 0 ? extra : undefined
}

const buildOpenAICompactModelMapping = () =>
  buildModelMappingObject('mapping', [], openAICompactModelMappings.value)

const {
  showMixedChannelWarning,
  antigravityMixedChannelConfirmed,
  mixedChannelWarningMessageText,
  clearMixedChannelDialog,
  openMixedChannelDialog,
  handleMixedChannelConfirm,
  handleMixedChannelCancel
} = useMixedChannelCheck('admin.accounts.failedToCreate', submitting)
const showAdvancedOAuth = ref(false)
const showGeminiHelpDialog = ref(false)

// Quota control state (Anthropic OAuth/SetupToken only)
const oauthQuota = reactive(createAnthropicOAuthQuotaState())
const tlsFingerprintProfiles = ref<{ id: number; name: string }[]>([])

// Gemini tier selection (used as fallback when auto-detection is unavailable/fails)
const geminiTierGoogleOne = ref<'google_one_free' | 'google_ai_pro' | 'google_ai_ultra'>('google_one_free')
const geminiTierGcp = ref<'gcp_standard' | 'gcp_enterprise'>('gcp_standard')
const geminiTierAIStudio = ref<'aistudio_free' | 'aistudio_paid'>('aistudio_free')

const geminiSelectedTier = computed(() => {
  if (form.platform !== 'gemini') return ''
  if (accountCategory.value === 'apikey') return geminiTierAIStudio.value
  switch (geminiOAuthType.value) {
    case 'google_one':
      return geminiTierGoogleOne.value
    case 'code_assist':
      return geminiTierGcp.value
    default:
      return geminiTierAIStudio.value
  }
})

const openaiResponsesWebSocketV2Mode = computed({
  get: () => {
    if (form.platform === 'openai' && accountCategory.value === 'apikey') {
      return openaiAPIKeyResponsesWebSocketV2Mode.value
    }
    return openaiOAuthResponsesWebSocketV2Mode.value
  },
  set: (mode: OpenAIWSMode) => {
    if (form.platform === 'openai' && accountCategory.value === 'apikey') {
      openaiAPIKeyResponsesWebSocketV2Mode.value = mode
      return
    }
    openaiOAuthResponsesWebSocketV2Mode.value = mode
  }
})

const isOpenAIModelRestrictionDisabled = computed(() =>
  form.platform === 'openai' && openaiPassthroughEnabled.value
)

const geminiQuotaDocs = {
  codeAssist: 'https://developers.google.com/gemini-code-assist/resources/quotas',
  aiStudio: 'https://ai.google.dev/pricing',
  vertex: 'https://cloud.google.com/vertex-ai/generative-ai/docs/quotas'
}

const geminiHelpLinks = {
  apiKey: 'https://aistudio.google.com/app/apikey',
  aiStudioPricing: 'https://ai.google.dev/pricing',
  gcpProject: 'https://console.cloud.google.com/welcome/new',
  geminiWebActivation: 'https://gemini.google.com/gems/create?hl=en-US&pli=1',
  countryCheck: 'https://policies.google.com/terms',
  countryChange: 'https://policies.google.com/country-association-form'
}

// Computed: current preset mappings based on platform
const presetMappings = computed(() => getPresetMappingsByPlatform(form.platform))

const form = reactive({
  name: '',
  notes: '',
  platform: 'anthropic' as AccountPlatform,
  type: (formCaps.value.allowInteractiveOAuth ? 'oauth' : 'apikey') as AccountType, // Will be 'oauth', 'setup-token', or 'apikey'
  credentials: {} as Record<string, unknown>,
  proxy_id: null as number | null,
  concurrency: 10,
  load_factor: null as number | null,
  priority: 1,
  rate_multiplier: 1,
  group_ids: [] as number[],
  expires_at: null as number | null
})

const isUpstreamBillingProbeSupported = computed(() =>
  supportsUpstreamBillingProbe(form.platform, form.type)
)

const rateMultiplierInput = ref('1')
const parsedCreateAccountRateMultiplier = computed<number | null>(() => {
  const raw = String(rateMultiplierInput.value ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})
const isValidAccountRateMultiplier = (val: number | null): val is number =>
  val !== null && val >= 0 && (val === 0 || val >= 0.0001) && val <= 999999

const createAccountRateMultiplierError = computed(() => {
  if (isUpstreamBillingProbeSupported.value && upstreamBillingRateSyncEnabled.value) {
    return ''
  }
  if (!isValidAccountRateMultiplier(parsedCreateAccountRateMultiplier.value)) {
    return t('admin.accounts.billingRateMultiplierInvalid')
  }
  return ''
})
watch(parsedCreateAccountRateMultiplier, (val) => {
  if (isValidAccountRateMultiplier(val)) {
    form.rate_multiplier = val
  }
})

// Helper to check if current type needs OAuth flow
const isOAuthFlow = computed(() => {
  if (!formCaps.value.allowInteractiveOAuth) {
    return false
  }
  // Antigravity upstream 类型不需要 OAuth 流程
  if (form.platform === 'antigravity' && antigravityAccountType.value === 'upstream') {
    return false
  }
  // Bedrock 类型不需要 OAuth 流程
  if (form.platform === 'anthropic' && accountCategory.value === 'bedrock') {
    return false
  }
  return accountCategory.value === 'oauth-based'
})

watch(
  [() => props.show, isOAuthFlow],
  ([open, oauthActive]) => {
    if (open && oauthActive && formCaps.value.allowInteractiveOAuth) {
      void loadOAuthAuthorizationFlow().catch(() => {})
    }
  },
)

const isGrokSSOInputMethod = computed(() => form.platform === 'grok' && oauthFlowRef.value?.inputMethod === 'sso_cookie')

const isManualInputMethod = computed(() => {
  return oauthFlowRef.value?.inputMethod === 'manual'
})

const expiresAtInput = computed({
  get: () => formatDateTimeLocal(form.expires_at),
  set: (value: string) => {
    form.expires_at = parseDateTimeLocal(value)
  }
})

const canExchangeCode = computed(() => {
  const authCode = oauthFlowRef.value?.authCode || ''
  if (form.platform === 'openai') {
    return authCode.trim() && openaiOAuth.sessionId.value && !openaiOAuth.loading.value
  }
  if (form.platform === 'gemini') {
    return authCode.trim() && geminiOAuth.sessionId.value && !geminiOAuth.loading.value
  }
  if (form.platform === 'antigravity') {
    return authCode.trim() && antigravityOAuth.sessionId.value && !antigravityOAuth.loading.value
  }
  if (form.platform === 'grok') {
    return authCode.trim() && grokOAuth.sessionId.value && !grokOAuth.loading.value
  }
  return authCode.trim() && oauth.sessionId.value && !oauth.loading.value
})

// Watchers
const loadAntigravityDefaultMappingsForForm = () => {
  const fetcher = activeAdapter.value.getAntigravityDefaultMappings
  if (!fetcher) {
    antigravityModelMappings.value = []
    return
  }
  fetcher()
    .then(mappings => {
      antigravityModelMappings.value = [...mappings]
    })
    .catch(() => {
      antigravityModelMappings.value = []
    })
}

watch(
  () => props.show,
  (newVal, oldVal) => {
    if (newVal) {
      pendingSaveAndTest.value = false
      // Load TLS fingerprint profiles only when permitted by adapter
      if (formCaps.value.allowTLSFingerprint && activeAdapter.value.listTlsFingerprintProfiles) {
        activeAdapter.value
          .listTlsFingerprintProfiles()
          .then(profiles => { tlsFingerprintProfiles.value = profiles.map(p => ({ id: p.id, name: p.name })) })
          .catch(() => { tlsFingerprintProfiles.value = [] })
      } else {
        tlsFingerprintProfiles.value = []
      }
      // Modal opened - fill related models
      allowedModels.value = [...getModelsByPlatform(form.platform)]
      // Antigravity: 默认使用映射模式并填充默认映射
      if (form.platform === 'antigravity') {
        antigravityModelRestrictionMode.value = 'mapping'
        loadAntigravityDefaultMappingsForForm()
        antigravityWhitelistModels.value = []
      } else {
        antigravityWhitelistModels.value = []
        antigravityModelMappings.value = []
        antigravityModelRestrictionMode.value = 'mapping'
      }
    } else if (oldVal) {
      resetForm()
    }
  },
  { immediate: true }
)

// Sync form.type based on accountCategory, addMethod, and platform-specific type
watch(
  [accountCategory, addMethod, antigravityAccountType, () => form.platform],
  ([category, method, agType]) => {
    // Antigravity upstream 类型（实际创建为 apikey）
    if (form.platform === 'antigravity' && agType === 'upstream') {
      form.type = 'apikey'
      return
    }
    // Bedrock 类型
    if (form.platform === 'anthropic' && category === 'bedrock') {
      form.type = 'bedrock' as AccountType
      return
    }
    if ((form.platform === 'gemini' || form.platform === 'anthropic') && category === 'service_account') {
      form.type = 'service_account' as AccountType
    } else if (form.platform === 'openai' && category === 'cloudflare') {
      form.type = 'cloudflare'
    } else if (category === 'oauth-based') {
      form.type = form.platform === 'anthropic' ? method as AccountType : 'oauth'
    } else {
      form.type = 'apikey'
    }
  },
  { immediate: true }
)

watch(
  () => form.type,
  (nextType, prevType) => {
    if (nextType === prevType) return
    poolModeEnabled.value = nextType === 'apikey' ? globalCreateDefaults.value.pool_mode_enabled : false
  },
  { immediate: true }
)

watch(
  isUpstreamBillingProbeSupported,
  (supported, prevSupported) => {
    if (supported && prevSupported === false) {
      const defaults = globalCreateDefaults.value
      upstreamBillingAutoProbeEnabled.value = defaults.upstream_billing_probe_enabled
      upstreamBillingRateSyncEnabled.value =
        defaults.upstream_billing_probe_enabled && defaults.upstream_billing_rate_sync_enabled
      upstreamBalanceAlertConfig.value = balanceAlertConfigFromCreateDefaults(defaults)
      upstreamRateGuardConfig.value = rateGuardConfigFromCreateDefaults(defaults)
    }
  }
)

watch(accountCategory, (category) => {
  if (form.platform !== 'gemini' || category !== 'apikey') {
    geminiUseCustomProtocol.value = false
  }
})

// Reset platform-specific settings when platform changes
watch(
  () => form.platform,
  (newPlatform) => {
    // Reset base URL based on platform
    if (isCNProviderPlatform(newPlatform)) {
      apiKeyBaseUrl.value = defaultCNBaseUrl(newPlatform, accountMode.value, apiProtocol.value)
    } else {
      apiKeyBaseUrl.value =
        (newPlatform === 'openai')
          ? 'https://api.openai.com'
          : newPlatform === 'gemini'
            ? 'https://generativelanguage.googleapis.com'
            : newPlatform === 'grok'
              ? 'https://api.x.ai/v1'
              : newPlatform === 'typesafe'
                ? 'https://api.typesafe.ai'
              : 'https://api.anthropic.com'
      geminiUseCustomProtocol.value = false
    }
    // Clear model-related settings
    allowedModels.value = []
    upstreamModelsPreviewed.value = false
    modelMappings.value = []
    if (formCaps.value.strictGroupPlatformMatch && form.group_ids.length > 0) {
      const validIds = new Set(
        props.groups
          .filter((g) => g.platform !== 'composite' && g.platform === newPlatform)
          .map((g) => g.id),
      )
      form.group_ids = form.group_ids.filter((id) => validIds.has(id))
    }
    if (newPlatform === 'typesafe') {
      accountCategory.value = 'apikey'
      allowedModels.value = ['jev-latest']
    }
    // Antigravity: 默认使用映射模式并填充默认映射
    if (newPlatform === 'antigravity') {
      antigravityModelRestrictionMode.value = 'mapping'
      loadAntigravityDefaultMappingsForForm()
      antigravityWhitelistModels.value = []
      accountCategory.value = defaultAccountCategory()
      antigravityAccountType.value = defaultAntigravityAccountType()
    } else {
      allowOverages.value = false
      antigravityProjectId.value = ''
      antigravityWhitelistModels.value = []
      antigravityModelMappings.value = []
      antigravityModelRestrictionMode.value = 'mapping'
    }
    if (newPlatform === 'grok') {
      accountCategory.value = defaultAccountCategory()
      addMethod.value = 'oauth'
      modelRestrictionMode.value = 'mapping'
      form.concurrency = 1
      form.load_factor = null
    }
    if (newPlatform !== 'gemini' && newPlatform !== 'anthropic' && accountCategory.value === 'service_account') {
      accountCategory.value = defaultAccountCategory()
    }
    if (newPlatform !== 'anthropic' && accountCategory.value === 'bedrock') {
      accountCategory.value = defaultAccountCategory()
    }
    if (newPlatform !== 'openai' && accountCategory.value === 'cloudflare') {
      accountCategory.value = 'apikey'
    }
    // Reset Bedrock fields when switching platforms
    bedrockAccessKeyId.value = ''
    bedrockSecretAccessKey.value = ''
    bedrockSessionToken.value = ''
    bedrockRegion.value = 'us-east-1'
    bedrockForceGlobal.value = false
    bedrockAuthMode.value = 'sigv4'
    bedrockApiKeyValue.value = ''
    vertexServiceAccountJson.value = ''
    vertexProjectId.value = ''
    vertexClientEmail.value = ''
    vertexLocation.value = 'global'
    // Reset Anthropic/Antigravity-specific settings when switching to other platforms
    if (newPlatform !== 'anthropic' && newPlatform !== 'antigravity') {
      interceptWarmupRequests.value = false
    }
    if (newPlatform !== 'openai') {
      openaiPassthroughEnabled.value = false
      openaiFlattenNamespacesEnabled.value = false
      openAIEndpointCapabilities.value = ['chat_completions', 'embeddings']
      openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
      openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
      codexCLIOnlyEnabled.value = false
      codexCLIOnlyAppServerEnabled.value = false
      codexRequestCompressionEnabled.value = false
    }
    if (newPlatform !== 'anthropic') {
      anthropicPassthroughEnabled.value = false
      anthropicAPIKeyAuthScheme.value = 'x_api_key'
      anthropicCountTokensFallbackMode.value = 'off'
      webSearchEmulationMode.value = 'default'
    }
    // 请求头覆写为平台相关配置（常用头集合不同），切换平台时清空，
    // 避免上一平台的配置行被提交到新平台账号
    headerOverrideEnabled.value = false
    headerOverrideRows.value = []
    openAIImagesUrlToB64JsonEnabled.value = false
    openAIImageSizeTiers.value = [...OPENAI_IMAGE_SIZE_TIERS]
    grokOAuthCustomBaseUrlEnabled.value = false
    grokOAuthBaseUrl.value = ''
    // Reset OAuth states
    oauth.resetState()
    openaiOAuth.resetState()

    geminiOAuth.resetState()
    antigravityOAuth.resetState()
    grokOAuth.resetState()
  }
)

// Gemini AI Studio OAuth availability (requires operator-configured OAuth client)
watch(
  [accountCategory, () => form.platform],
  ([category, platform]) => {
    if (platform === 'openai' && category !== 'oauth-based') {
      codexCLIOnlyEnabled.value = false
      codexCLIOnlyAppServerEnabled.value = false
      codexRequestCompressionEnabled.value = false
    }
    if (platform !== 'anthropic' || category !== 'apikey') {
      anthropicPassthroughEnabled.value = false
      anthropicAPIKeyAuthScheme.value = 'x_api_key'
      anthropicCountTokensFallbackMode.value = 'off'
      webSearchEmulationMode.value = 'default'
    }
  }
)

watch(
  [() => props.show, () => form.platform, accountCategory],
  async ([show, platform, category]) => {
    if (!show || !formCaps.value.allowInteractiveOAuth || platform !== 'gemini' || category !== 'oauth-based') {
      geminiAIStudioOAuthEnabled.value = false
      return
    }
    const caps = await geminiOAuth.getCapabilities()
    geminiAIStudioOAuthEnabled.value = !!caps?.ai_studio_oauth_enabled
    if (!geminiAIStudioOAuthEnabled.value && geminiOAuthType.value === 'ai_studio') {
      geminiOAuthType.value = 'code_assist'
    }
  },
  { immediate: true }
)

const handleSelectGeminiOAuthType = (oauthType: 'code_assist' | 'google_one' | 'ai_studio') => {
  if (oauthType === 'ai_studio' && !geminiAIStudioOAuthEnabled.value) {
    appStore.showError(t('admin.accounts.oauth.gemini.aiStudioNotConfigured'))
    return
  }
  geminiOAuthType.value = oauthType
}

// Auto-fill related models when switching to whitelist mode or changing platform
watch(
  [modelRestrictionMode, () => form.platform],
  ([newMode]) => {
    if (newMode === 'whitelist') {
      allowedModels.value = [...getModelsByPlatform(form.platform)]
    }
  }
)

watch(
  [antigravityModelRestrictionMode, () => form.platform],
  ([, platform]) => {
    if (platform !== 'antigravity') return
    // Antigravity 默认不做限制：白名单留空表示允许所有（包含未来新增模型）。
    // 如果需要快速填充常用模型，可在组件内点“填充相关模型”。
  }
)

const {
  addModelMapping,
  removeModelMapping,
  addPresetMapping,
  importUpstreamModelsToMapping,
  addOpenAICompactModelMapping,
  removeOpenAICompactModelMapping,
  addAntigravityModelMapping,
  removeAntigravityModelMapping,
  addAntigravityPresetMapping,
  importUpstreamModelsToAntigravityMapping
} = useModelMappingHelpers(modelMappings, openAICompactModelMappings, antigravityModelMappings)

const withAntigravityConfirmFlag = (payload: CreateAccountRequest): CreateAccountRequest => {
  if (needsMixedChannelCheck(payload.platform) && antigravityMixedChannelConfirmed.value) {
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
  if (!needsMixedChannelCheck(form.platform)) {
    return true
  }
  if (antigravityMixedChannelConfirmed.value) {
    return true
  }

  try {
    const result = await activeAdapter.value.checkMixedChannelRisk({
      platform: form.platform,
      group_ids: form.group_ids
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
      ? activeAdapter.value.extractError(error, t('admin.accounts.failedToCreate'))
      : (error.response?.data?.message || error.response?.data?.detail || t('admin.accounts.failedToCreate'))
    appStore.showError(msg)
    return false
  }
}

const handleSaveAndTestClick = () => {
  pendingSaveAndTest.value = true
  if (createFormRef.value) {
    createFormRef.value.requestSubmit?.()
    if (typeof createFormRef.value.requestSubmit !== 'function') {
      void handleSubmit()
    }
  } else {
    void handleSubmit()
  }
}

const submitCreateAccount = async (payload: CreateAccountRequest) => {
  submitting.value = true
  const shouldOpenTest = pendingSaveAndTest.value
  try {
    const requestPayload = formCaps.value.allowProxy ? payload : { ...payload, proxy_id: undefined }
    let account = await activeAdapter.value.createAccount(withAntigravityConfirmFlag(requestPayload))
    if (
      account &&
      supportsUpstreamBillingProbe(payload.platform, payload.type) &&
      payload.upstream_billing_probe_enabled === true &&
      upstreamBillingRateSyncEnabled.value &&
      (account.extra as Record<string, unknown> | undefined)?.upstream_billing_rate_sync_enabled !== true &&
      typeof activeAdapter.value.updateAccount === 'function'
    ) {
      try {
        const synced = await activeAdapter.value.updateAccount(account.id, {
          upstream_billing_probe_enabled: true,
          upstream_billing_rate_sync_enabled: true
        })
        if (synced && typeof synced === 'object') {
          account = synced
        }
      } catch {
        appStore.showWarning(t('admin.accounts.upstreamBilling.probeFailed'))
      }
    }
    const modelMapping = payload.credentials.model_mapping
    const hasConcreteMappedTarget = payload.type === 'apikey' &&
      typeof modelMapping === 'object' &&
      modelMapping !== null &&
      Object.values(modelMapping).some((target) =>
        typeof target === 'string' && target.trim() !== '' && !target.includes('*')
      )
    if ((upstreamModelsPreviewed.value || hasConcreteMappedTarget) && activeAdapter.value.syncUpstreamModels) {
      try {
        const result = await activeAdapter.value.syncUpstreamModels(account.id)
        const warnings = result.warnings ?? []
        if (warnings.some(warning => warning.code === 'upstream_model_metadata_incomplete')) {
          appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataIncomplete'))
        } else if (warnings.some(warning => warning.code === 'upstream_model_metadata_partial')) {
          appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataPartial'))
        }
      } catch {
        appStore.showWarning(t('admin.accounts.syncUpstreamModelsFailed'))
      }
    }
    if (
      supportsUpstreamBillingProbe(payload.platform, payload.type) &&
      payload.upstream_billing_probe_enabled === true &&
      activeAdapter.value.probeUpstreamBilling
    ) {
      try {
        const probeResult = await activeAdapter.value.probeUpstreamBilling(account.id)
        const snapshot = probeResult && typeof probeResult === 'object' ? probeResult.snapshot : undefined
        if (snapshot) {
          account = {
            ...account,
            ...(typeof snapshot.synced_rate_multiplier === 'number' && Number.isFinite(snapshot.synced_rate_multiplier)
              ? { rate_multiplier: snapshot.synced_rate_multiplier }
              : {}),
            extra: {
              ...(account.extra ?? {}),
              upstream_billing_probe: snapshot,
            },
          }
        }
      } catch {
        appStore.showWarning(t('admin.accounts.upstreamBilling.probeFailed'))
      }
    }
    appStore.showSuccess(t('admin.accounts.accountCreated'))
    if (shouldOpenTest && account) {
      emit('created-and-test', account)
    } else {
      emit('created', account)
    }
    handleClose()
  } catch (error: any) {
    if (
      formCaps.value.allowMixedScheduling &&
      error.response?.status === 409 &&
      error.response?.data?.error === 'mixed_channel_warning' &&
      needsMixedChannelCheck(form.platform)
    ) {
      openMixedChannelDialog({
        message: error.response?.data?.message,
        onConfirm: async () => {
          antigravityMixedChannelConfirmed.value = true
          await submitCreateAccount(payload)
        }
      })
      return
    }
    const msg = activeAdapter.value.extractError
      ? activeAdapter.value.extractError(error, t('admin.accounts.failedToCreate'))
      : (error.response?.data?.message || error.response?.data?.detail || t('admin.accounts.failedToCreate'))
    appStore.showError(msg)
  } finally {
    pendingSaveAndTest.value = false
    submitting.value = false
  }
}

// Methods
const resetForm = () => {
  step.value = 1
  pendingSaveAndTest.value = false
  wizardVisitedSteps.clear()
  wizardVisitedSteps.add(0)
  form.name = ''
  form.notes = ''
  form.platform = 'anthropic'
  form.type = formCaps.value.allowInteractiveOAuth ? 'oauth' : 'apikey'
  copilotSDKEnabled.value = false
  form.credentials = {}
  geminiCacheSettings.value = readGeminiCacheSettings()
  form.proxy_id = null
  form.concurrency = 10
  form.load_factor = null
  form.priority = 1
  form.rate_multiplier = 1
  rateMultiplierInput.value = '1'
  form.group_ids = []
  form.expires_at = null
  accountCategory.value = defaultAccountCategory()
  addMethod.value = 'oauth'
  geminiUseCustomProtocol.value = false
  accountMode.value = 'payg'
  apiProtocol.value = 'adaptive'
  adaptiveBaseUrls.value = { chat_completions: '', anthropic: '', responses: '' }
  apiKeyBaseUrl.value = 'https://api.anthropic.com'
  apiKeyValue.value = ''
  cloudflareAccountID.value = ''
  upstreamRequestIdHeader.value = ''
  zeroOutputClientCancelPolicy.value = ''
  relayKeepaliveEvents.value = []
  upstreamVendorFingerprint.value = ''
  createSchedulingThresholdOverrideEnabled.value = false
  createSchedulingThresholdOverrideValue.value = 100
  resetAccountQuotaLimitsState(quotaLimits)
  modelMappings.value = []
  openAICompactModelMappings.value = []
  modelRestrictionMode.value = 'whitelist'
  allowedModels.value = [...claudeModels] // Default fill related models

  antigravityModelRestrictionMode.value = 'mapping'
  antigravityWhitelistModels.value = []
  loadAntigravityDefaultMappingsForForm()
  const defaults = globalCreateDefaults.value
  createDefaultsTouched.pool = false
  createDefaultsTouched.probe = false
  createDefaultsTouched.rateSync = false
  createDefaultsTouched.balanceAlert = false
  createDefaultsTouched.modelAutoSync = false
  poolModeEnabled.value = !formCaps.value.allowInteractiveOAuth ? defaults.pool_mode_enabled : false
  poolModeRetryCount.value = defaults.pool_mode_retry_count
  poolModeRetryStatusCodesInput.value = ''
  customErrorCodesEnabled.value = false
  selectedErrorCodes.value = []
  customErrorCodeInput.value = null
  headerOverrideEnabled.value = false
  headerOverrideRows.value = []
  openAIImagesUrlToB64JsonEnabled.value = false
  openAIImageSizeTiers.value = [...OPENAI_IMAGE_SIZE_TIERS]
  grokOAuthCustomBaseUrlEnabled.value = false
  grokOAuthBaseUrl.value = ''
  interceptWarmupRequests.value = false
  autoPauseOnExpired.value = true
  circuitBreakerEnabled.value = true
  openaiPassthroughEnabled.value = false
  openaiFlattenNamespacesEnabled.value = false
  openAILongContextBillingEnabled.value = false
  openAILongContextBillingTouched.value = false
  openAIIgnoreDefaultServiceTierDowngradeEnabled.value = false
  upstreamBillingAutoProbeEnabled.value = defaults.upstream_billing_probe_enabled
  upstreamBillingRateSyncEnabled.value =
    defaults.upstream_billing_probe_enabled && defaults.upstream_billing_rate_sync_enabled
  upstreamBillingProbeIntervalInput.value = ''
  upstreamBillingProbeBalanceIntervalInput.value = ''
  upstreamBalanceAlertConfig.value = balanceAlertConfigFromCreateDefaults(defaults)
  upstreamRateGuardConfig.value = rateGuardConfigFromCreateDefaults(defaults)
  modelAutoSyncEnabled.value = globalModelAutoSyncSettings.value?.default_enabled !== false
  modelAutoSyncIntervalHours.value = null
  openAICompactMode.value = 'auto'
  openAIMultimodalMode.value = 'auto'
  openAIMultimodalAutoProbeEnabled.value = true
  openAIResponsesMode.value = 'auto'
  openAIEndpointCapabilities.value = ['chat_completions', 'embeddings']
  openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
  openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_OFF
  codexCLIOnlyEnabled.value = false
  codexCLIOnlyAppServerEnabled.value = false
  codexRequestCompressionEnabled.value = false
  codexFingerprintMode.value = 'off'
  codexVideoReadBridgeMode.value = 'auto'
  anthropicPassthroughEnabled.value = false
  anthropicAPIKeyAuthScheme.value = 'x_api_key'
  anthropicCountTokensFallbackMode.value = 'off'
  webSearchEmulationMode.value = 'default'
  // Reset quota control state
  resetAnthropicOAuthQuotaState(oauthQuota)
  allowOverages.value = false
  antigravityAccountType.value = defaultAntigravityAccountType()
  antigravityProjectId.value = ''
  upstreamBaseUrl.value = ''
  upstreamApiKey.value = ''
  vertexServiceAccountJson.value = ''
  vertexProjectId.value = ''
  vertexClientEmail.value = ''
  vertexLocation.value = 'global'
  tempUnschedEnabled.value = false
  tempUnschedRules.value = []
  geminiOAuthType.value = 'code_assist'
  geminiTierGoogleOne.value = 'google_one_free'
  geminiTierGcp.value = 'gcp_standard'
  geminiTierAIStudio.value = 'aistudio_free'
  oauth.resetState()
  openaiOAuth.resetState()
  geminiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
  antigravityMixedChannelConfirmed.value = false
  upstreamModelsPreviewed.value = false
  clearMixedChannelDialog()
}

const handleClose = () => {
  antigravityMixedChannelConfirmed.value = false
  clearMixedChannelDialog()
  emit('close')
}

const buildOpenAIExtra = (base?: Record<string, unknown>): Record<string, unknown> | undefined => {
  if (form.platform !== 'openai') {
    return base
  }

  const extra: Record<string, unknown> = { ...(base || {}) }
  if (accountCategory.value === 'apikey' && copilotSDKEnabled.value) extra.openai_copilot_sdk = true
  else delete extra.openai_copilot_sdk
  if (accountCategory.value === 'oauth-based') {
    extra.openai_oauth_responses_websockets_v2_mode = openaiOAuthResponsesWebSocketV2Mode.value
    extra.openai_oauth_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiOAuthResponsesWebSocketV2Mode.value)
  } else if (accountCategory.value === 'apikey') {
    extra.openai_apikey_responses_websockets_v2_mode = openaiAPIKeyResponsesWebSocketV2Mode.value
    extra.openai_apikey_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiAPIKeyResponsesWebSocketV2Mode.value)
  }
  // 清理兼容旧键，统一改用分类型开关。
  delete extra.responses_websockets_v2_enabled
  delete extra.openai_ws_enabled
  if (openaiPassthroughEnabled.value) {
    extra.openai_passthrough = true
  } else {
    delete extra.openai_passthrough
    delete extra.openai_oauth_passthrough
  }
  // 缺省即保留 namespace，不写空值，避免 extra 里堆积默认项
  if (form.type === 'oauth' && openaiFlattenNamespacesEnabled.value) {
    extra.openai_responses_flatten_namespaces = true
  } else {
    delete extra.openai_responses_flatten_namespaces
  }
  extra.openai_long_context_billing_enabled = openAILongContextBillingEnabled.value

  if (accountCategory.value === 'oauth-based' && codexCLIOnlyEnabled.value) {
    extra.codex_cli_only = true
  } else {
    delete extra.codex_cli_only
  }
  delete extra.codex_cli_only_allowed_clients
  if (
    accountCategory.value === 'oauth-based' &&
    codexCLIOnlyEnabled.value &&
    codexCLIOnlyAppServerEnabled.value
  ) {
    extra.codex_cli_only_allow_app_server = true
  } else {
    delete extra.codex_cli_only_allow_app_server
  }
  if (accountCategory.value === 'oauth-based' && codexRequestCompressionEnabled.value) {
    extra.codex_request_compression = true
  } else {
    delete extra.codex_request_compression
  }
  // 收敛是显式 opt-in：off 即默认值，不落键；device/session/full 必须显式写入，
  // 否则管理员的选择会被当成默认而丢失（#5610）。
  if (codexFingerprintMode.value !== 'off') {
    extra.codex_fingerprint_mode = codexFingerprintMode.value
  } else {
    delete extra.codex_fingerprint_mode
  }
  if (openAICompactMode.value !== 'auto') {
    extra.openai_compact_mode = openAICompactMode.value
  } else {
    delete extra.openai_compact_mode
  }
  if (openAIMultimodalMode.value !== 'auto') {
    extra.openai_multimodal_mode = openAIMultimodalMode.value
  } else {
    delete extra.openai_multimodal_mode
  }
  if (codexVideoReadBridgeMode.value !== 'auto') {
    extra.codex_video_read_bridge = codexVideoReadBridgeMode.value
  } else {
    delete extra.codex_video_read_bridge
  }
  if (openAIMultimodalMode.value === 'auto' && !openAIMultimodalAutoProbeEnabled.value) {
    extra.openai_multimodal_auto_probe = false
  } else {
    delete extra.openai_multimodal_auto_probe
  }

  if (
    accountCategory.value === 'apikey' &&
    openAITextGenerationCapabilityEnabled.value &&
    openAIResponsesMode.value !== 'auto'
  ) {
    extra.openai_responses_mode = openAIResponsesMode.value
  } else {
    delete extra.openai_responses_mode
  }
  if (accountCategory.value === 'apikey' && openAIImagesUrlToB64JsonEnabled.value) {
    extra.images_url_to_b64_json = true
  } else {
    delete extra.images_url_to_b64_json
  }
  if (accountCategory.value === 'apikey' && ignoreDefaultTierDowngrade.value) {
    extra[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY] = true
  } else {
    delete extra[OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_EXTRA_KEY]
  }
  // 三档全选即不限，不写该键；受限档位写 extra.openai_image_size_tiers。
  applyOpenAIImageSizeTiersToExtra(extra, openAIImageSizeTiers.value)

  return Object.keys(extra).length > 0 ? extra : undefined
}

const buildOpenAICodexImportExtra = (): Record<string, unknown> | undefined => {
  const extra = buildOpenAIExtra()
  if (!extra) {
    return undefined
  }
  if (!openAILongContextBillingTouched.value) {
    delete extra.openai_long_context_billing_enabled
  }
  return Object.keys(extra).length > 0 ? extra : undefined
}

const buildAnthropicExtra = (base?: Record<string, unknown>): Record<string, unknown> | undefined => {
  if (form.platform !== 'anthropic' || accountCategory.value !== 'apikey') {
    return base
  }

  const extra: Record<string, unknown> = { ...(base || {}) }
  if (anthropicPassthroughEnabled.value) {
    extra.anthropic_passthrough = true
  } else {
    delete extra.anthropic_passthrough
  }
  if (anthropicAPIKeyAuthScheme.value === 'authorization_bearer') {
    extra.anthropic_apikey_auth_scheme = 'authorization_bearer'
  } else {
    delete extra.anthropic_apikey_auth_scheme
  }
  if (anthropicCountTokensFallbackMode.value === 'off') {
    delete extra.count_tokens_rate_limit_fallback
  } else {
    extra.count_tokens_rate_limit_fallback = anthropicCountTokensFallbackMode.value
  }
  if (webSearchEmulationMode.value === 'default') {
    delete extra.web_search_emulation
  } else {
    extra.web_search_emulation = webSearchEmulationMode.value
  }

  return Object.keys(extra).length > 0 ? extra : undefined
}

// Helper function to create account with mixed channel warning handling
const doCreateAccount = async (payload: CreateAccountRequest) => {
  const parsedRate = parsedCreateAccountRateMultiplier.value
  if (!isValidAccountRateMultiplier(parsedRate)) {
    appStore.showError(t('admin.accounts.billingRateMultiplierInvalid'))
    return
  }
  const normalizedPayload: CreateAccountRequest = {
    ...payload,
    rate_multiplier: parsedRate,
  }
  const canContinue = await ensureAntigravityMixedChannelConfirmed(async () => {
    await submitCreateAccount(normalizedPayload)
  })
  if (!canContinue) {
    return
  }
  await submitCreateAccount(normalizedPayload)
}

const applyVertexServiceAccountJson = (value: string) => {
  const raw = value.trim()
  if (!raw) {
    vertexProjectId.value = ''
    vertexClientEmail.value = ''
    return false
  }
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>
    const projectId = typeof parsed.project_id === 'string' ? parsed.project_id.trim() : ''
    const clientEmail = typeof parsed.client_email === 'string' ? parsed.client_email.trim() : ''
    const privateKey = typeof parsed.private_key === 'string' ? parsed.private_key.trim() : ''
    if (!projectId || !clientEmail || !privateKey) {
      appStore.showError(t('admin.accounts.vertexSaJsonMissingFields'))
      return false
    }
    vertexProjectId.value = projectId
    vertexClientEmail.value = clientEmail
    vertexServiceAccountJson.value = JSON.stringify(parsed)
    return true
  } catch {
    appStore.showError(t('admin.accounts.vertexSaJsonInvalid'))
    return false
  }
}

const parseVertexServiceAccountJson = () => applyVertexServiceAccountJson(vertexServiceAccountJson.value)

const applyAPIKeyQuotaExtra = (extra: Record<string, unknown> | undefined, type: AccountType) => {
  if (!supportsAccountQuota(type) && type !== 'cloudflare') {
    return extra
  }
  const quotaExtra: Record<string, unknown> = { ...(extra || {}) }
  applyAccountQuotaLimitsExtra(quotaExtra, quotaLimits, 'create')
  if (formCaps.value.allowQuotaNotify) {
    writeQuotaNotifyToExtra(quotaExtra, 'create')
  }
  return Object.keys(quotaExtra).length > 0 ? quotaExtra : extra
}

const handleVertexServiceAccountFile = async (event: Event) => {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  try {
    applyVertexServiceAccountJson(await file.text())
  } finally {
    input.value = ''
  }
}

const handleVertexServiceAccountDrop = async (event: DragEvent) => {
  vertexServiceAccountDragActive.value = false
  const file = event.dataTransfer?.files?.[0]
  if (!file) return
  applyVertexServiceAccountJson(await file.text())
}

const applyOptionalUpstreamBillingExtra = (
  extra: Record<string, unknown> | undefined,
  platform: AccountPlatform,
  accountType: AccountType
): { ok: true; extra: Record<string, unknown> | undefined } | { ok: false } => {
  if (!supportsUpstreamBillingProbe(platform, accountType)) {
    return { ok: true, extra }
  }
  const nextExtra: Record<string, unknown> = extra ? { ...extra } : {}
  let mutated = false

  if (upstreamBillingAutoProbeEnabled.value && upstreamBillingRateSyncEnabled.value) {
    nextExtra.upstream_billing_rate_sync_enabled = true
    mutated = true
  }

  const validated = buildValidatedUpstreamBalanceAlertPayload(
    upstreamBalanceAlertConfig.value,
    appStore.showError,
    t
  )
  if (!validated.ok) return { ok: false }
  nextExtra.upstream_balance_alert = validated.payload
  mutated = true

  if (upstreamRateGuardConfig.value.enabled) {
    const guardPayload: Record<string, unknown> = {
      enabled: true,
      mode: upstreamRateGuardConfig.value.mode,
      auto_resume: upstreamRateGuardConfig.value.auto_resume !== false
    }
    if (
      upstreamRateGuardConfig.value.max_rate_multiplier != null &&
      Number.isFinite(upstreamRateGuardConfig.value.max_rate_multiplier) &&
      upstreamRateGuardConfig.value.max_rate_multiplier >= 0
    ) {
      guardPayload.max_rate_multiplier = upstreamRateGuardConfig.value.max_rate_multiplier
    }
    nextExtra.upstream_rate_guard = guardPayload
    mutated = true
  }

  return { ok: true, extra: mutated ? nextExtra : extra }
}

const applyOptionalModelAutoSyncExtra = (
  extra: Record<string, unknown> | undefined,
  accountType: AccountType
): Record<string, unknown> | undefined => {
  if (accountType !== 'apikey' || !formCaps.value.allowModelWhitelistAutoSync) {
    return extra
  }
  const defaultEnabled = globalModelAutoSyncSettings.value?.default_enabled !== false
  if (modelAutoSyncEnabled.value === defaultEnabled && modelAutoSyncIntervalHours.value === null) {
    return extra
  }
  const nextExtra: Record<string, unknown> = extra ? { ...extra } : {}
  if (modelAutoSyncIntervalHours.value === null) {
    nextExtra.model_whitelist_auto_sync = {
      enabled: modelAutoSyncEnabled.value,
      use_global_default_interval: true,
      mode: 'whitelist'
    }
  } else {
    nextExtra.model_whitelist_auto_sync = {
      enabled: modelAutoSyncEnabled.value,
      interval_hours: Math.max(1, Math.min(720, Math.trunc(modelAutoSyncIntervalHours.value))),
      mode: 'whitelist'
    }
  }
  return nextExtra
}

const handleSubmit = async () => {
  if (!ensureSubmittableAccountConcurrency(form.concurrency, schedulingFieldsRef.value?.getConcurrencyInputEl() ?? null)) return

  const skipRateMultiplierCheck =
    isUpstreamBillingProbeSupported.value && upstreamBillingRateSyncEnabled.value
  if (!skipRateMultiplierCheck) {
    const parsedRate = parsedCreateAccountRateMultiplier.value
    if (!isValidAccountRateMultiplier(parsedRate)) {
      appStore.showError(t('admin.accounts.billingRateMultiplierInvalid'))
      return
    }
    form.rate_multiplier = parsedRate
  }

  // For OAuth-based type, handle OAuth flow (goes to step 2)
  if (isOAuthFlow.value) {
    if (!isGrokSSOInputMethod.value && !form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }
    const canContinue = await ensureAntigravityMixedChannelConfirmed(async () => {
      step.value = 2
    })
    if (!canContinue) {
      return
    }
    step.value = 2
    return
  }

  // For Bedrock type, create directly
  if (form.platform === 'anthropic' && accountCategory.value === 'bedrock') {
    if (!form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }

    const credentials: Record<string, unknown> = {
      auth_mode: bedrockAuthMode.value,
      aws_region: bedrockRegion.value.trim() || 'us-east-1',
    }

    if (bedrockAuthMode.value === 'sigv4') {
      if (!bedrockAccessKeyId.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockAccessKeyIdRequired'))
        return
      }
      if (!bedrockSecretAccessKey.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockSecretAccessKeyRequired'))
        return
      }
      credentials.aws_access_key_id = bedrockAccessKeyId.value.trim()
      credentials.aws_secret_access_key = bedrockSecretAccessKey.value.trim()
      if (bedrockSessionToken.value.trim()) {
        credentials.aws_session_token = bedrockSessionToken.value.trim()
      }
    } else {
      if (!bedrockApiKeyValue.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockApiKeyRequired'))
        return
      }
      credentials.api_key = bedrockApiKeyValue.value.trim()
    }

    if (bedrockForceGlobal.value) {
      credentials.aws_force_global = 'true'
    }

    // Model mapping
    const modelMapping = buildModelMappingObject(
      modelRestrictionMode.value, allowedModels.value, modelMappings.value
    )
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    }

    // Pool mode
    if (poolModeEnabled.value) {
      credentials.pool_mode = true
      credentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
      const parsedRetryStatusCodes = parsePoolModeRetryStatusCodes(poolModeRetryStatusCodesInput.value)
      if (parsedRetryStatusCodes.length > 0) {
        credentials.pool_mode_retry_status_codes = parsedRetryStatusCodes
      }
    }

    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')

    await createAccountAndFinish('anthropic', 'bedrock' as AccountType, credentials)
    return
  }

  // For Antigravity upstream type, create directly
  if (form.platform === 'antigravity' && antigravityAccountType.value === 'upstream') {
    if (!form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }
    if (!upstreamBaseUrl.value.trim()) {
      appStore.showError(t('admin.accounts.upstream.pleaseEnterBaseUrl'))
      return
    }
    if (!upstreamApiKey.value.trim()) {
      appStore.showError(t('admin.accounts.upstream.pleaseEnterApiKey'))
      return
    }

    // Build upstream credentials (and optional model restriction)
    const credentials: Record<string, unknown> = {
      base_url: upstreamBaseUrl.value.trim(),
      api_key: upstreamApiKey.value.trim()
    }

    // Antigravity 只使用映射模式
    const antigravityModelMapping = buildModelMappingObject(
      'mapping',
      [],
      antigravityModelMappings.value
    )
    if (antigravityModelMapping) {
      credentials.model_mapping = antigravityModelMapping
    }

    if (poolModeEnabled.value) {
      credentials.pool_mode = true
      credentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
      const parsedRetryStatusCodes = parsePoolModeRetryStatusCodes(poolModeRetryStatusCodesInput.value)
      if (parsedRetryStatusCodes.length > 0) {
        credentials.pool_mode_retry_status_codes = parsedRetryStatusCodes
      }
    } else {
      credentials.pool_mode = false
    }

    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')

    const extra = buildAntigravityExtra()
    await createAccountAndFinish(form.platform, 'apikey', credentials, extra)
    return
  }

  if ((form.platform === 'gemini' || form.platform === 'anthropic') && accountCategory.value === 'service_account') {
    if (!form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }
    if (!parseVertexServiceAccountJson()) {
      return
    }
    if (!vertexLocation.value.trim()) {
      appStore.showError(t('admin.accounts.vertexLocationRequired'))
      return
    }
    const credentials: Record<string, unknown> = {
      service_account_json: vertexServiceAccountJson.value.trim(),
      project_id: vertexProjectId.value.trim(),
      client_email: vertexClientEmail.value.trim(),
      location: vertexLocation.value.trim(),
      tier_id: 'vertex'
    }
    await createAccountAndFinish(form.platform, 'service_account' as AccountType, credentials)
    return
  }

  // For apikey type, create directly
  if (!apiKeyValue.value.trim()) {
    appStore.showError(t('admin.accounts.pleaseEnterApiKey'))
    return
  }

  // Determine default base URL based on platform
  const defaultBaseUrl = form.platform === 'openai'
    ? 'https://api.openai.com'
    : form.platform === 'gemini'
      ? 'https://generativelanguage.googleapis.com'
      : form.platform === 'grok'
        ? 'https://api.x.ai/v1'
        : 'https://api.anthropic.com'

  // Build credentials with optional model mapping
  const credentials: Record<string, unknown> = {
    api_key: apiKeyValue.value.trim()
  }
  if (form.type === 'cloudflare') {
    const accountID = cloudflareAccountID.value.trim()
    if (!/^[A-Za-z0-9_-]{8,64}$/.test(accountID)) {
      appStore.showError(t('admin.accounts.openai.cloudflareAccountIdInvalid'))
      return
    }
    credentials.account_id = accountID
  } else {
    credentials.base_url = apiKeyBaseUrl.value.trim() || defaultBaseUrl
  }
  if (form.platform === 'gemini' && !isGeminiProtocolAccount.value) {
    credentials.tier_id = geminiTierAIStudio.value
  }

  // CN providers / Gemini custom upstream: write account mode + protocol + endpoints.
  if (isAdaptiveProtocolAccount.value && isAdaptiveProtocolPlatform(form.platform)) {
    if (isCNPlatform.value) {
      credentials.account_mode = accountMode.value
    }
    credentials.api_protocol = apiProtocol.value
    if (apiProtocol.value === 'adaptive') {
      const defaults = defaultCNAdaptiveBaseUrls(form.platform, accountMode.value)
      const protocolBaseUrls: Record<string, string> = {}
      for (const item of adaptiveProtocolEndpointOptions.value) {
        protocolBaseUrls[item.value] = (adaptiveBaseUrls.value[item.value] || defaults[item.value]).trim()
      }
      credentials.api_base_urls = protocolBaseUrls
      credentials.base_url = protocolBaseUrls.chat_completions || protocolBaseUrls.responses
    }
    const resolvedCNBase = (
      apiKeyBaseUrl.value.trim() || defaultCNBaseUrl(form.platform, accountMode.value, apiProtocol.value)
    ).trim()
    if (apiProtocol.value !== 'adaptive' && resolvedCNBase) {
      credentials.base_url = resolvedCNBase
    }
    // 智谱团队版 Coding Plan：组织/项目 ID 写入凭据（非空才写）
    if (form.platform === 'zhipu' && accountMode.value === 'coding') {
      if (zhipuOrganization.value.trim()) credentials.zhipu_organization = zhipuOrganization.value.trim()
      if (zhipuProject.value.trim()) credentials.zhipu_project = zhipuProject.value.trim()
    }
  }

  // 账号级自动停调阈值覆盖：仅白名单平台、开启且值在 1..100 时写入
  // （100 = 禁用当前账号自动停调，不写则跟随系统平台阈值）。
  if (
    supportsCreateSchedulingThresholdOverride.value &&
    createSchedulingThresholdOverrideEnabled.value
  ) {
    const numeric = Math.trunc(Number(createSchedulingThresholdOverrideValue.value) || 100)
    const clamped = Math.min(100, Math.max(1, numeric))
    credentials[ACCOUNT_SCHEDULING_THRESHOLD_CREDENTIAL_KEY] = clamped
  }

  // Add model mapping if configured（OpenAI 开启自动透传时不应用）
  if (!isOpenAIModelRestrictionDisabled.value) {
    const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    }
  }
  if (form.platform === 'openai' && form.type !== 'cloudflare') {
    applyOpenAIEndpointCapabilities(credentials)
    const compactModelMapping = buildOpenAICompactModelMapping()
    if (compactModelMapping) {
      credentials.compact_model_mapping = compactModelMapping
    }
  }

  // Add pool mode (explicit false when opted out on API-key accounts so backend defaults do not re-enable it)
  if (poolModeEnabled.value) {
    credentials.pool_mode = true
    credentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
    const parsedRetryStatusCodes = parsePoolModeRetryStatusCodes(poolModeRetryStatusCodesInput.value)
    if (parsedRetryStatusCodes.length > 0) {
      credentials.pool_mode_retry_status_codes = parsedRetryStatusCodes
    }
  } else if (form.type === 'apikey') {
    credentials.pool_mode = false
  }

  // Add custom error codes if enabled
  if (customErrorCodesEnabled.value) {
    credentials.custom_error_codes_enabled = true
    credentials.custom_error_codes = [...selectedErrorCodes.value]
  }

  // Add header override if enabled for this API-key platform
  if (isHeaderOverrideCapable(form.platform, 'apikey')) {
    if (headerOverrideEnabled.value) {
      const headerError = validateHeaderOverrideRows(headerOverrideRows.value)
      if (headerError) {
        appStore.showError(t(`admin.accounts.headerOverride.${headerError}`))
        return
      }
    }
    applyHeaderOverride(credentials, headerOverrideEnabled.value, headerOverrideRows.value, 'create')
  }

  applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
  if (!applyTempUnschedConfig(credentials)) {
    return
  }

  applyGeminiCacheSettings(credentials, geminiCacheSettings.value, form.platform, !geminiUseCustomProtocol.value)
  form.credentials = credentials
  const extra = buildAnthropicExtra(buildOpenAIExtra())
  const billingExtraResult = applyOptionalUpstreamBillingExtra(
    applyOptionalModelAutoSyncExtra(
      applyAPIKeyQuotaExtra(withUpstreamRequestIdHeader(extra), form.type),
      form.type
    ),
    form.platform,
    form.type
  )
  if (!billingExtraResult.ok) {
    return
  }

  const probeSupported = isUpstreamBillingProbeSupported.value
  const parsedRateInterval =
    probeSupported ? parseOptionalProbeIntervalMinutes(upstreamBillingProbeIntervalInput.value) : { valid: true, value: null }
  const parsedBalInterval =
    probeSupported ? parseOptionalProbeIntervalMinutes(upstreamBillingProbeBalanceIntervalInput.value) : { valid: true, value: null }
  if (!parsedRateInterval.valid || !parsedBalInterval.valid) {
    appStore.showError(t('admin.accounts.upstreamBilling.customIntervalInvalid'))
    return
  }

  await doCreateAccount({
    ...form,
    platform: form.platform,
    type: form.type,
    group_ids: form.group_ids,
    extra: billingExtraResult.extra,
    ...(probeSupported
      ? {
          upstream_billing_probe_enabled: upstreamBillingAutoProbeEnabled.value,
          upstream_billing_rate_sync_enabled: upstreamBillingAutoProbeEnabled.value
            ? upstreamBillingRateSyncEnabled.value
            : false,
          ...(parsedRateInterval.value != null
            ? { upstream_billing_probe_interval_minutes: parsedRateInterval.value }
            : {}),
          ...(parsedBalInterval.value != null
            ? { upstream_billing_probe_balance_interval_minutes: parsedBalInterval.value }
            : {}),
        }
      : {}),
    auto_pause_on_expired: autoPauseOnExpired.value
  })
}

const goBackToBasicInfo = () => {
  step.value = 1
  oauth.resetState()
  openaiOAuth.resetState()
  geminiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
}

const handleGenerateUrl = async () => {
  if (form.platform === 'openai') {
    await openaiOAuth.generateAuthUrl(form.proxy_id)
  } else if (form.platform === 'gemini') {
    await geminiOAuth.generateAuthUrl(
      form.proxy_id,
      oauthFlowRef.value?.projectId,
      geminiOAuthType.value,
      geminiSelectedTier.value
    )
  } else if (form.platform === 'antigravity') {
    await antigravityOAuth.generateAuthUrl(form.proxy_id)
  } else if (form.platform === 'grok') {
    await grokOAuth.generateAuthUrl(form.proxy_id)
  } else {
    await oauth.generateAuthUrl(addMethod.value, form.proxy_id)
  }
}

const handleValidateRefreshToken = (rt: string) => {
  if (form.platform === 'openai') {
    handleOpenAIValidateRT(rt)
  } else if (form.platform === 'antigravity') {
    handleAntigravityValidateRT(rt)
  } else if (form.platform === 'grok') {
    handleGrokValidateRT(rt)
  }
}

const handleValidateSessionToken = (_sessionToken: string) => {
  // Session token validation removed
}

const formatDateTimeLocal = formatDateTimeLocalInput
const parseDateTimeLocal = parseDateTimeLocalInput

// Create account and handle success/failure
const createAccountAndFinish = async (
  platform: AccountPlatform,
  type: AccountType,
  credentials: Record<string, unknown>,
  extra?: Record<string, unknown>
) => {
  if (!applyTempUnschedConfig(credentials)) {
    return
  }
  // Inject quota limits for apikey/bedrock accounts
  let finalExtra = withUpstreamRequestIdHeader(extra)
  finalExtra = applyAPIKeyQuotaExtra(finalExtra, type)
  finalExtra = applyOptionalModelAutoSyncExtra(finalExtra, type)
  const billingExtraResult = applyOptionalUpstreamBillingExtra(finalExtra, platform, type)
  if (!billingExtraResult.ok) {
    return
  }
  finalExtra = billingExtraResult.extra
  if (platform === 'openai') {
    if (type === 'apikey') {
      applyOpenAIEndpointCapabilities(credentials)
    }
    const compactModelMapping = buildOpenAICompactModelMapping()
    if (compactModelMapping) {
      credentials.compact_model_mapping = compactModelMapping
    } else {
      delete credentials.compact_model_mapping
    }
  }
  if (platform === 'grok') {
    if (!credentials.base_url) {
      credentials.base_url = apiKeyBaseUrl.value.trim() || 'https://api.x.ai/v1'
    }
    const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    } else {
      delete credentials.model_mapping
    }
  }
  const probeSupported = supportsUpstreamBillingProbe(platform, type)
  const parsedRateInterval =
    probeSupported ? parseOptionalProbeIntervalMinutes(upstreamBillingProbeIntervalInput.value) : { valid: true, value: null }
  const parsedBalInterval =
    probeSupported ? parseOptionalProbeIntervalMinutes(upstreamBillingProbeBalanceIntervalInput.value) : { valid: true, value: null }
  if (!parsedRateInterval.valid || !parsedBalInterval.valid) {
    appStore.showError(t('admin.accounts.upstreamBilling.customIntervalInvalid'))
    return
  }
  await doCreateAccount({
    name: form.name,
    notes: form.notes,
    platform,
    type,
    credentials,
    extra: finalExtra,
    proxy_id: form.proxy_id,
    concurrency: form.concurrency,
    load_factor: form.load_factor ?? undefined,
    priority: form.priority,
    rate_multiplier: form.rate_multiplier,
    group_ids: form.group_ids,
    expires_at: form.expires_at,
    // 上游倍率探测对支持的 API-key 平台开放（antigravity upstream 走本 helper）；
    // 非支持类型（bedrock/oauth/service_account/typesafe）不传，后端不动作。
    ...(probeSupported
      ? {
          upstream_billing_probe_enabled: upstreamBillingAutoProbeEnabled.value,
          upstream_billing_rate_sync_enabled: upstreamBillingAutoProbeEnabled.value
            ? upstreamBillingRateSyncEnabled.value
            : false,
          ...(parsedRateInterval.value != null
            ? { upstream_billing_probe_interval_minutes: parsedRateInterval.value }
            : {}),
          ...(parsedBalInterval.value != null
            ? { upstream_billing_probe_balance_interval_minutes: parsedBalInterval.value }
            : {}),
        }
      : {}),
    auto_pause_on_expired: autoPauseOnExpired.value
  })
}

// Grok 手动 RT 批量验证和创建
const handleGrokValidateRT = async (refreshTokenInput: string) => {
  if (!refreshTokenInput.trim()) return

  const refreshTokens = refreshTokenInput
    .split('\n')
    .map((rt) => rt.trim())
    .filter((rt) => rt)

  if (refreshTokens.length === 0) {
    grokOAuth.error.value = t('admin.accounts.oauth.grok.pleaseEnterRefreshToken')
    return
  }
  if (!validateGrokOAuthUpstreamConfig()) return

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''

  let successCount = 0
  let failedCount = 0
  const errors: string[] = []

  try {
    for (let i = 0; i < refreshTokens.length; i++) {
      try {
        const tokenInfo = await grokOAuth.validateRefreshToken(refreshTokens[i], form.proxy_id)
        if (!tokenInfo) {
          failedCount++
          errors.push(`#${i + 1}: ${grokOAuth.error.value || 'Validation failed'}`)
          grokOAuth.error.value = ''
          continue
        }

        const credentials = grokOAuth.buildCredentials(tokenInfo)
        applyGrokOAuthUpstreamConfig(credentials)
        const extra = grokOAuth.buildExtraInfo(tokenInfo)
        const accountName = refreshTokens.length > 1 ? `${form.name || tokenInfo.email || 'Grok OAuth Account'} #${i + 1}` : (form.name || tokenInfo.email || 'Grok OAuth Account')

        const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
        if (modelMapping) {
          credentials.model_mapping = modelMapping
        }
        if (!applyTempUnschedConfig(credentials)) {
          return
        }

        await adminAPI.accounts.create({
          name: accountName,
          notes: form.notes,
          platform: 'grok',
          type: 'oauth',
          credentials,
          extra: withUpstreamRequestIdHeader(extra),
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: form.group_ids,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        })
        successCount++
      } catch (error: any) {
        failedCount++
        const errMsg = error.response?.data?.detail || error.message || 'Unknown error'
        errors.push(`#${i + 1}: ${errMsg}`)
      }
    }

    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        refreshTokens.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      emit('created')
      handleClose()
    } else if (successCount > 0) {
      appStore.showWarning(t('admin.accounts.oauth.batchPartialSuccess', { success: successCount, failed: failedCount }))
      grokOAuth.error.value = errors.join('\n')
      emit('created')
    } else {
      grokOAuth.error.value = errors.join('\n')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } finally {
    grokOAuth.loading.value = false
  }
}

const handleGrokImportSSO = async (ssoInput: string) => {
  // Align with OpenAI/Grok RT batch import: one token per line, no client-side dedupe.
  const ssoTokens = ssoInput
    .split('\n')
    .map((token) => token.trim())
    .filter((token) => token)
  if (ssoTokens.length === 0) return
  if (!validateGrokOAuthUpstreamConfig()) return

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''

  const credentials: Record<string, unknown> = {}
  applyGrokOAuthUpstreamConfig(credentials)
  const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
  if (modelMapping) {
    credentials.model_mapping = modelMapping
  }
  if (!applyTempUnschedConfig(credentials)) {
    grokOAuth.loading.value = false
    return
  }

  try {
    const result = await adminAPI.grok.createFromSSO({
      sso_tokens: ssoTokens,
      name: form.name || undefined,
      notes: form.notes || undefined,
      proxy_id: form.proxy_id,
      group_ids: form.group_ids,
      credentials,
      concurrency: form.concurrency,
      load_factor: form.load_factor ?? undefined,
      priority: form.priority,
      rate_multiplier: form.rate_multiplier,
      expires_at: form.expires_at,
      auto_pause_on_expired: autoPauseOnExpired.value
    })

    const successCount = result.created?.length || 0
    const failedCount = result.failed?.length || 0
    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        ssoTokens.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      emit('created')
      handleClose()
    } else if (successCount > 0 && failedCount > 0) {
      // Same as OpenAI/Grok RT: keep input, show failures, refresh list.
      appStore.showWarning(
        t('admin.accounts.oauth.batchPartialSuccess', { success: successCount, failed: failedCount })
      )
      grokOAuth.error.value = (result.failed || [])
        .map((item) => `#${item.index}: ${item.error || 'Unknown error'}`)
        .join('\n')
      emit('created')
    } else {
      grokOAuth.error.value = (result.failed || [])
        .map((item) => `#${item.index}: ${item.error || 'Unknown error'}`)
        .join('\n') || t('admin.accounts.oauth.grok.failedToConvertSSO')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } catch (error: any) {
    grokOAuth.error.value = error.response?.data?.detail || error.message || t('admin.accounts.oauth.grok.failedToConvertSSO')
    appStore.showError(grokOAuth.error.value)
  } finally {
    grokOAuth.loading.value = false
  }
}

/**
 * Grok password login: each line is email----password.
 * Password is only used for the authorize API call; buildCredentials never stores it.
 */
const handleGrokAuthorizePassword = async (emailPasswordInput: string) => {
  if (!emailPasswordInput.trim()) return
  if (!validateGrokOAuthUpstreamConfig()) return

  const lines = emailPasswordInput
    .split('\n')
    // Keep the password portion byte-for-byte; trim is only for determining
    // whether this textarea line is blank.
    .filter((line) => line.trim() && line.includes('----'))

  if (lines.length === 0) {
    grokOAuth.error.value = t(
      'admin.accounts.oauth.grok.pleaseEnterPassword',
      'Please enter email----password (one per line)'
    )
    return
  }

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''

  let successCount = 0
  let failedCount = 0
  const errors: string[] = []

  try {
    for (let i = 0; i < lines.length; i++) {
      try {
        const tokenInfo = await grokOAuth.authorizePassword(lines[i], form.proxy_id)
        if (!tokenInfo) {
          failedCount++
          errors.push(`#${i + 1}: ${grokOAuth.error.value || 'Authorization failed'}`)
          grokOAuth.error.value = ''
          continue
        }

        const credentials = grokOAuth.buildCredentials(tokenInfo)
        applyGrokOAuthUpstreamConfig(credentials)
        const extra = grokOAuth.buildExtraInfo(tokenInfo)
        const accountName =
          lines.length > 1
            ? `${form.name || tokenInfo.email || 'Grok OAuth Account'} #${i + 1}`
            : form.name || tokenInfo.email || 'Grok OAuth Account'

        const modelMapping = buildModelMappingObject(
          modelRestrictionMode.value,
          allowedModels.value,
          modelMappings.value
        )
        if (modelMapping) {
          credentials.model_mapping = modelMapping
        }
        if (!applyTempUnschedConfig(credentials)) {
          return
        }

        await adminAPI.accounts.create({
          name: accountName,
          notes: form.notes,
          platform: 'grok',
          type: 'oauth',
          credentials,
          extra: withUpstreamRequestIdHeader(extra),
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: form.group_ids,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        })
        successCount++
      } catch (error: any) {
        failedCount++
        const errMsg = error.response?.data?.detail || error.message || 'Unknown error'
        errors.push(`#${i + 1}: ${errMsg}`)
      }
    }

    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        lines.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      emit('created')
      handleClose()
    } else if (successCount > 0) {
      appStore.showWarning(
        t('admin.accounts.oauth.batchPartialSuccess', {
          success: successCount,
          failed: failedCount
        })
      )
      grokOAuth.error.value = errors.join('\n')
      emit('created')
    } else {
      grokOAuth.error.value = errors.join('\n')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } finally {
    grokOAuth.loading.value = false
  }
}

// OpenAI OAuth 授权码兑换
const handleOpenAIExchange = async (authCode: string) => {
  const oauthClient = openaiOAuth
  if (!authCode.trim() || !oauthClient.sessionId.value) return

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  try {
    const stateToUse = (oauthFlowRef.value?.oauthState || oauthClient.oauthState.value || '').trim()
    if (!stateToUse) {
      oauthClient.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(oauthClient.error.value)
      return
    }

    const tokenInfo = await oauthClient.exchangeAuthCode(
      authCode.trim(),
      oauthClient.sessionId.value,
      stateToUse,
      form.proxy_id
    )
    if (!tokenInfo) return

    const credentials = oauthClient.buildCredentials(tokenInfo)
    const oauthExtra = oauthClient.buildExtraInfo(tokenInfo) as Record<string, unknown> | undefined
    const extra = buildOpenAIExtra(oauthExtra)
    const shouldCreateOpenAI = form.platform === 'openai'

    // Add model mapping for OpenAI OAuth accounts（透传模式下不应用）
    if (shouldCreateOpenAI && !isOpenAIModelRestrictionDisabled.value) {
      const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
      if (modelMapping) {
        credentials.model_mapping = modelMapping
      }
    }
    if (shouldCreateOpenAI) {
      const compactModelMapping = buildOpenAICompactModelMapping()
      if (compactModelMapping) {
        credentials.compact_model_mapping = compactModelMapping
      }
    }

    // 应用临时不可调度配置
    if (!applyTempUnschedConfig(credentials)) {
      return
    }

    if (shouldCreateOpenAI) {
      await adminAPI.accounts.create({
        name: form.name,
        notes: form.notes,
        platform: 'openai',
        type: 'oauth',
        credentials,
        extra: withUpstreamRequestIdHeader(extra),
        proxy_id: form.proxy_id,
        concurrency: form.concurrency,
        load_factor: form.load_factor ?? undefined,
        priority: form.priority,
        rate_multiplier: form.rate_multiplier,
        group_ids: form.group_ids,
        expires_at: form.expires_at,
        auto_pause_on_expired: autoPauseOnExpired.value
      })
      appStore.showSuccess(t('admin.accounts.accountCreated'))
    }

    emit('created')
    handleClose()
  } catch (error: any) {
    oauthClient.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(oauthClient.error.value)
  } finally {
    oauthClient.loading.value = false
  }
}

// OpenAI 手动 RT 批量验证和创建
// OpenAI Mobile RT client_id
const OPENAI_MOBILE_RT_CLIENT_ID = 'app_LlGpXReQgckcGGUo2JrYvtJK'

const buildOpenAICodexImportCredentialExtras = (): Record<string, unknown> | null => {
  const credentials: Record<string, unknown> = {}
  if (!isOpenAIModelRestrictionDisabled.value) {
    const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    }
  }

  const compactModelMapping = buildOpenAICompactModelMapping()
  if (compactModelMapping) {
    credentials.compact_model_mapping = compactModelMapping
  }

  if (!applyTempUnschedConfig(credentials)) {
    return null
  }
  return credentials
}

const formatCodexImportMessages = (messages?: CodexSessionImportMessage[]) => {
  return (messages || [])
    .map((item) => {
      const name = item.name ? ` ${item.name}` : ''
      return `#${item.index}${name}: ${item.message}`
    })
    .join('\n')
}

const isAgentIdentityImportContent = (content: string) => {
  const isAgentIdentityValue = (value: unknown): boolean => {
    if (Array.isArray(value)) return value.length > 0 && value.every(isAgentIdentityValue)
    if (!value || typeof value !== 'object') return false
    const record = value as Record<string, unknown>
    const authMode = record.auth_mode ?? record.authMode
    const agentIdentity = record.agent_identity ?? record.agentIdentity
    return (typeof authMode === 'string' && authMode.toLowerCase() === 'agentidentity')
      || (!!agentIdentity && typeof agentIdentity === 'object')
  }

  try {
    return isAgentIdentityValue(JSON.parse(content))
  } catch {
    const lines = content.split('\n').map((line) => line.trim()).filter(Boolean)
    if (lines.length === 0) return false
    try {
      return lines.every((line) => isAgentIdentityValue(JSON.parse(line)))
    } catch {
      return false
    }
  }
}

const handleOpenAIImportCodexSession = async (content: string) => {
  const oauthClient = openaiOAuth
  const trimmed = content.trim()
  if (!trimmed) {
    oauthClient.error.value = t('admin.accounts.oauth.openai.codexSessionEmpty')
    return
  }
  if (oauthFlowRef.value?.inputMethod === 'agent_identity' && !isAgentIdentityImportContent(trimmed)) {
    oauthClient.error.value = t('admin.accounts.oauth.openai.agentIdentityInvalid')
    return
  }

  const credentialExtras = buildOpenAICodexImportCredentialExtras()
  if (credentialExtras === null) {
    return
  }

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  try {
    const extra = buildOpenAICodexImportExtra()
    const result = await adminAPI.accounts.importCodexSession({
      content: trimmed,
      name: form.name,
      notes: form.notes || null,
      proxy_id: form.proxy_id,
      concurrency: form.concurrency,
      load_factor: form.load_factor ?? undefined,
      priority: form.priority,
      rate_multiplier: form.rate_multiplier,
      group_ids: form.group_ids,
      expires_at: form.expires_at,
      auto_pause_on_expired: autoPauseOnExpired.value,
      credential_extras: Object.keys(credentialExtras).length > 0 ? credentialExtras : undefined,
      extra: withUpstreamRequestIdHeader(extra),
      update_existing: true
    })

    const successCount = result.created + result.updated
    const params = {
      created: result.created,
      updated: result.updated,
      skipped: result.skipped,
      failed: result.failed
    }

    if (successCount > 0 && result.failed === 0) {
      appStore.showSuccess(t('admin.accounts.oauth.openai.codexSessionImportSuccess', params))
      emit('created')
      handleClose()
      return
    }

    const errorText = formatCodexImportMessages(result.errors)
    const warningText = formatCodexImportMessages(result.warnings)
    oauthClient.error.value = [errorText, warningText].filter(Boolean).join('\n')

    if (result.failed === 0) {
      appStore.showWarning(t('admin.accounts.oauth.openai.codexSessionImportSuccess', params))
      return
    }

    if (successCount > 0) {
      appStore.showWarning(t('admin.accounts.oauth.openai.codexSessionImportPartial', params))
      emit('created')
      return
    }

    appStore.showError(t('admin.accounts.oauth.openai.codexSessionImportFailed'))
  } catch (error: any) {
    oauthClient.error.value =
      error.response?.data?.detail ||
      error.response?.data?.message ||
      error.message ||
      t('admin.accounts.oauth.openai.codexSessionImportFailed')
    appStore.showError(oauthClient.error.value)
  } finally {
    oauthClient.loading.value = false
  }
}

const handleOpenAIImportCodexPAT = async (accessToken: string) => {
  const oauthClient = openaiOAuth
  const trimmed = accessToken.trim()
  if (!trimmed) {
    oauthClient.error.value = t('admin.accounts.oauth.openai.codexPatEmpty')
    return
  }

  const credentialExtras = buildOpenAICodexImportCredentialExtras()
  if (credentialExtras === null) {
    return
  }

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  try {
    const extra = buildOpenAICodexImportExtra()
    await adminAPI.accounts.createOpenAICodexPAT({
      access_token: trimmed,
      name: form.name,
      notes: form.notes || null,
      proxy_id: form.proxy_id,
      concurrency: form.concurrency,
      load_factor: form.load_factor ?? undefined,
      priority: form.priority,
      rate_multiplier: form.rate_multiplier,
      group_ids: form.group_ids,
      expires_at: form.expires_at,
      auto_pause_on_expired: autoPauseOnExpired.value,
      credential_extras: Object.keys(credentialExtras).length > 0 ? credentialExtras : undefined,
      extra: withUpstreamRequestIdHeader(extra)
    })

    appStore.showSuccess(t('admin.accounts.accountCreated'))
    emit('created')
    handleClose()
  } catch (error: any) {
    oauthClient.error.value =
      error.response?.data?.detail ||
      error.response?.data?.message ||
      error.message ||
      t('admin.accounts.oauth.openai.codexPatImportFailed')
    appStore.showError(oauthClient.error.value)
  } finally {
    oauthClient.loading.value = false
  }
}

// OpenAI RT 批量验证和创建（共享逻辑）
const handleOpenAIBatchRT = async (refreshTokenInput: string, clientId?: string) => {
  const oauthClient = openaiOAuth
  if (!refreshTokenInput.trim()) return

  const refreshTokens = refreshTokenInput
    .split('\n')
    .map((rt) => rt.trim())
    .filter((rt) => rt)

  if (refreshTokens.length === 0) {
    oauthClient.error.value = t('admin.accounts.oauth.openai.pleaseEnterRefreshToken')
    return
  }

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  let successCount = 0
  let failedCount = 0
  const errors: string[] = []
  const shouldCreateOpenAI = form.platform === 'openai'

  try {
    for (let i = 0; i < refreshTokens.length; i++) {
      try {
        const tokenInfo = await oauthClient.validateRefreshToken(
          refreshTokens[i],
          form.proxy_id,
          clientId
        )
        if (!tokenInfo) {
          failedCount++
          errors.push(`#${i + 1}: ${oauthClient.error.value || 'Validation failed'}`)
          oauthClient.error.value = ''
          continue
        }

        const credentials = oauthClient.buildCredentials(tokenInfo)
        if (clientId) {
          credentials.client_id = clientId
        }
        const oauthExtra = oauthClient.buildExtraInfo(tokenInfo) as Record<string, unknown> | undefined
        const extra = buildOpenAIExtra(oauthExtra)

        // Add model mapping for OpenAI OAuth accounts（透传模式下不应用）
        if (shouldCreateOpenAI && !isOpenAIModelRestrictionDisabled.value) {
          const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
          if (modelMapping) {
            credentials.model_mapping = modelMapping
          }
        }
        if (shouldCreateOpenAI) {
          const compactModelMapping = buildOpenAICompactModelMapping()
          if (compactModelMapping) {
            credentials.compact_model_mapping = compactModelMapping
          }
        }

        // Generate account name; fallback to email if name is empty (ent schema requires NotEmpty)
        const baseName = form.name || tokenInfo.email || 'OpenAI OAuth Account'
        const accountName = refreshTokens.length > 1 ? `${baseName} #${i + 1}` : baseName

        if (shouldCreateOpenAI) {
          await adminAPI.accounts.create({
            name: accountName,
            notes: form.notes,
            platform: 'openai',
            type: 'oauth',
            credentials,
            extra: withUpstreamRequestIdHeader(extra),
            proxy_id: form.proxy_id,
            concurrency: form.concurrency,
            load_factor: form.load_factor ?? undefined,
            priority: form.priority,
            rate_multiplier: form.rate_multiplier,
            group_ids: form.group_ids,
            expires_at: form.expires_at,
            auto_pause_on_expired: autoPauseOnExpired.value
          })
        }

        successCount++
      } catch (error: any) {
        failedCount++
        const errMsg = error.response?.data?.detail || error.message || 'Unknown error'
        errors.push(`#${i + 1}: ${errMsg}`)
      }
    }

    // Show results
    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        refreshTokens.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      emit('created')
      handleClose()
    } else if (successCount > 0 && failedCount > 0) {
      appStore.showWarning(
        t('admin.accounts.oauth.batchPartialSuccess', { success: successCount, failed: failedCount })
      )
      oauthClient.error.value = errors.join('\n')
      emit('created')
    } else {
      oauthClient.error.value = errors.join('\n')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } finally {
    oauthClient.loading.value = false
  }
}

// 手动输入 RT（Codex CLI client_id，默认）
const handleOpenAIValidateRT = (rt: string) => handleOpenAIBatchRT(rt)

// 手动输入 Mobile RT
const handleOpenAIValidateMobileRT = (rt: string) => handleOpenAIBatchRT(rt, OPENAI_MOBILE_RT_CLIENT_ID)

// Antigravity 手动 RT 批量验证和创建
const handleAntigravityValidateRT = async (refreshTokenInput: string) => {
  if (!refreshTokenInput.trim()) return

  // Parse multiple refresh tokens (one per line)
  const refreshTokens = refreshTokenInput
    .split('\n')
    .map((rt) => rt.trim())
    .filter((rt) => rt)

  if (refreshTokens.length === 0) {
    antigravityOAuth.error.value = t('admin.accounts.oauth.antigravity.pleaseEnterRefreshToken')
    return
  }

  antigravityOAuth.loading.value = true
  antigravityOAuth.error.value = ''

  let successCount = 0
  let failedCount = 0
  const errors: string[] = []

  try {
    for (let i = 0; i < refreshTokens.length; i++) {
      try {
        const tokenInfo = await antigravityOAuth.validateRefreshToken(
          refreshTokens[i],
          form.proxy_id
        )
        if (!tokenInfo) {
          failedCount++
          errors.push(`#${i + 1}: ${antigravityOAuth.error.value || 'Validation failed'}`)
          antigravityOAuth.error.value = ''
          continue
        }

        const credentials = antigravityOAuth.buildCredentials(tokenInfo, refreshTokens[i])
        applyAntigravityProjectID(credentials, antigravityProjectId.value, 'create')

        // Generate account name with index for batch
        const accountName = refreshTokens.length > 1 ? `${form.name} #${i + 1}` : form.name

        // Note: Antigravity doesn't have buildExtraInfo, so we pass empty extra or rely on credentials
        const createPayload = withAntigravityConfirmFlag({
          name: accountName,
          notes: form.notes,
          platform: 'antigravity',
          type: 'oauth',
          credentials,
          extra: withUpstreamRequestIdHeader({}),
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: form.group_ids,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        })
        await adminAPI.accounts.create(createPayload)
        successCount++
      } catch (error: any) {
        failedCount++
        const errMsg = error.response?.data?.detail || error.message || 'Unknown error'
        errors.push(`#${i + 1}: ${errMsg}`)
      }
    }

    // Show results
    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        refreshTokens.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      emit('created')
      handleClose()
    } else if (successCount > 0 && failedCount > 0) {
      appStore.showWarning(
        t('admin.accounts.oauth.batchPartialSuccess', { success: successCount, failed: failedCount })
      )
      antigravityOAuth.error.value = errors.join('\n')
      emit('created')
    } else {
      antigravityOAuth.error.value = errors.join('\n')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } finally {
    antigravityOAuth.loading.value = false
  }
}

// Gemini OAuth 授权码兑换
const handleGeminiExchange = async (authCode: string) => {
  if (!authCode.trim() || !geminiOAuth.sessionId.value) return

  geminiOAuth.loading.value = true
  geminiOAuth.error.value = ''

  try {
    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || geminiOAuth.state.value
    if (!stateToUse) {
      geminiOAuth.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(geminiOAuth.error.value)
      return
    }

    const tokenInfo = await geminiOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId: geminiOAuth.sessionId.value,
      state: stateToUse,
      proxyId: form.proxy_id,
      oauthType: geminiOAuthType.value,
      tierId: geminiSelectedTier.value
    })
    if (!tokenInfo) return

    const credentials = geminiOAuth.buildCredentials(tokenInfo)
    const extra = geminiOAuth.buildExtraInfo(tokenInfo)
    await createAccountAndFinish('gemini', 'oauth', credentials, extra)
  } catch (error: any) {
    geminiOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(geminiOAuth.error.value)
  } finally {
    geminiOAuth.loading.value = false
  }
}

// Antigravity OAuth 授权码兑换
const handleAntigravityExchange = async (authCode: string) => {
  if (!authCode.trim() || !antigravityOAuth.sessionId.value) return

  antigravityOAuth.loading.value = true
  antigravityOAuth.error.value = ''

  try {
    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || antigravityOAuth.state.value
    if (!stateToUse) {
      antigravityOAuth.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(antigravityOAuth.error.value)
      return
    }

    const tokenInfo = await antigravityOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId: antigravityOAuth.sessionId.value,
      state: stateToUse,
      proxyId: form.proxy_id
    })
		if (!tokenInfo) return

		const credentials = antigravityOAuth.buildCredentials(tokenInfo)
		applyAntigravityProjectID(credentials, antigravityProjectId.value, 'create')
		applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
		// Antigravity 只使用映射模式
		const antigravityModelMapping = buildModelMappingObject(
			'mapping',
			[],
			antigravityModelMappings.value
		)
		if (antigravityModelMapping) {
			credentials.model_mapping = antigravityModelMapping
		}
		const extra = buildAntigravityExtra()
		await createAccountAndFinish('antigravity', 'oauth', credentials, extra)
  } catch (error: any) {
    antigravityOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(antigravityOAuth.error.value)
  } finally {
    antigravityOAuth.loading.value = false
  }
}

// Grok OAuth 授权码兑换
const handleGrokExchange = async (authCode: string) => {
  if (!authCode.trim() || !grokOAuth.sessionId.value) return
  if (!validateGrokOAuthUpstreamConfig()) return

  grokOAuth.loading.value = true
  grokOAuth.error.value = ''

  try {
    const stateFromInput = oauthFlowRef.value?.oauthState || ''
    const stateToUse = stateFromInput || grokOAuth.state.value
    if (!stateToUse) {
      grokOAuth.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(grokOAuth.error.value)
      return
    }

    const tokenInfo = await grokOAuth.exchangeAuthCode({
      code: authCode.trim(),
      sessionId: grokOAuth.sessionId.value,
      state: stateToUse,
      proxyId: form.proxy_id
    })
    if (!tokenInfo) return

    const credentials = grokOAuth.buildCredentials(tokenInfo)
    applyGrokOAuthUpstreamConfig(credentials)
    const extra = grokOAuth.buildExtraInfo(tokenInfo)
    await createAccountAndFinish('grok', 'oauth', credentials, extra)
  } catch (error: any) {
    grokOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(grokOAuth.error.value)
  } finally {
    grokOAuth.loading.value = false
  }
}

// Anthropic OAuth 授权码兑换
const handleAnthropicExchange = async (authCode: string) => {
  if (!authCode.trim() || !oauth.sessionId.value) return

  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const proxyConfig = form.proxy_id ? { proxy_id: form.proxy_id } : {}
    const endpoint =
      addMethod.value === 'oauth'
        ? '/admin/accounts/exchange-code'
        : '/admin/accounts/exchange-setup-token-code'

    const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
      session_id: oauth.sessionId.value,
      code: authCode.trim(),
      ...proxyConfig
    })

    // Build extra with quota control settings
    const baseExtra = oauth.buildExtraInfo(tokenInfo) || {}
    const extra: Record<string, unknown> = { ...baseExtra }
    applyAnthropicOAuthQuotaExtra(extra, oauthQuota, 'create')

    const credentials: Record<string, unknown> = { ...tokenInfo }
    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
    await createAccountAndFinish(form.platform, addMethod.value as AccountType, credentials, extra)
  } catch (error: any) {
    oauth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(oauth.error.value)
  } finally {
    oauth.loading.value = false
  }
}

// 主入口：根据平台路由到对应处理函数
const handleExchangeCode = async () => {
  const authCode = oauthFlowRef.value?.authCode || ''

  switch (form.platform) {
    case 'openai':
      return handleOpenAIExchange(authCode)
    case 'gemini':
      return handleGeminiExchange(authCode)
    case 'antigravity':
      return handleAntigravityExchange(authCode)
    case 'grok':
      return handleGrokExchange(authCode)
    default:
      return handleAnthropicExchange(authCode)
  }
}

const handleCookieAuth = async (sessionKey: string) => {
  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const proxyConfig = form.proxy_id ? { proxy_id: form.proxy_id } : {}
    const keys = oauth.parseSessionKeys(sessionKey)

    if (keys.length === 0) {
      oauth.error.value = t('admin.accounts.oauth.pleaseEnterSessionKey')
      return
    }

    const tempUnschedPayload = tempUnschedEnabled.value
      ? buildTempUnschedRules(tempUnschedRules.value)
      : []
    if (tempUnschedEnabled.value && tempUnschedPayload.length === 0) {
      appStore.showError(t('admin.accounts.tempUnschedulable.rulesInvalid'))
      return
    }

    const endpoint =
      addMethod.value === 'oauth'
        ? '/admin/accounts/cookie-auth'
        : '/admin/accounts/setup-token-cookie-auth'

    let successCount = 0
    let failedCount = 0
    const errors: string[] = []

    for (let i = 0; i < keys.length; i++) {
      try {
        const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
          session_id: '',
          code: keys[i],
          ...proxyConfig
        })

        // Build extra with quota control settings
        const baseExtra = oauth.buildExtraInfo(tokenInfo) || {}
        const extra: Record<string, unknown> = { ...baseExtra }
        applyAnthropicOAuthQuotaExtra(extra, oauthQuota, 'create')

        const accountName = keys.length > 1 ? `${form.name} #${i + 1}` : form.name

        const credentials: Record<string, unknown> = { ...tokenInfo }
        applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
        if (tempUnschedEnabled.value) {
          credentials.temp_unschedulable_enabled = true
          credentials.temp_unschedulable_rules = tempUnschedPayload
        }

        await adminAPI.accounts.create({
          name: accountName,
          notes: form.notes,
          platform: form.platform,
          type: addMethod.value, // Use addMethod as type: 'oauth' or 'setup-token'
          credentials,
          extra: withUpstreamRequestIdHeader(extra),
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: form.group_ids,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        })

        successCount++
      } catch (error: any) {
        failedCount++
        errors.push(
          t('admin.accounts.oauth.keyAuthFailed', {
            index: i + 1,
            error: error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
          })
        )
      }
    }

    if (successCount > 0) {
      appStore.showSuccess(t('admin.accounts.oauth.successCreated', { count: successCount }))
      if (failedCount === 0) {
        emit('created')
        handleClose()
      } else {
        emit('created')
      }
    }

    if (failedCount > 0) {
      oauth.error.value = errors.join('\n')
    }
  } catch (error: any) {
    oauth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.cookieAuthFailed')
  } finally {
    oauth.loading.value = false
  }
}
// ── Step flow (platform/type → credentials → models/schedule → limits/network → confirm) ──
// Steps 1..4 defer DOM mount until first visit (or onboarding tour mode), so Step 0 paints
// instantaneously on modal open; visited steps stay mounted so form inputs persist when stepping back.
const WIZARD_STEP_KEYS = ['platform', 'credentials', 'modelsSchedule', 'limitsNetwork', 'confirm'] as const
const wizardAvailable = ref<boolean[]>([true, true, true, true, true])
const wizardShowsAll = ref(false)
const createFormRef = ref<HTMLFormElement | null>(null)
let wizardCheckingSteps = false
let wizardInvalidJumpPending = false

function onboardingTourActive(): boolean {
  if (!getActivePinia()) return false
  try {
    return useOnboardingStore().isDriverActive()
  } catch {
    return false
  }
}
const shouldMountWizardStep = (index: number) =>
  index === 0 || wizardShowsAll.value || wizardStep.value === index || wizardVisitedSteps.has(index)
const showWizardStep = (index: number) => wizardShowsAll.value || wizardStep.value === index
const wizardSteps = computed(() =>
  WIZARD_STEP_KEYS.map((key, index) => ({ key, index })).filter((s) => wizardAvailable.value[s.index])
)
const wizardOnLastStep = computed(() => wizardStep.value === WIZARD_STEP_KEYS.length - 1)
const wizardStepperItems = computed(() => [
  ...wizardSteps.value.map((s) => ({ title: t(`admin.accounts.wizard.${s.key}`), value: s.index })),
  ...(isOAuthFlow.value ? [{ title: oauthStepTitle.value, value: WIZARD_STEP_KEYS.length, disabled: true }] : [])
])
const wizardStepperValue = computed(() => (step.value === 2 ? WIZARD_STEP_KEYS.length : wizardStep.value))
const wizardSection = (index: number) =>
  createFormRef.value?.querySelector<HTMLElement>(`[data-wizard-step="${index}"]`) ?? null

// A step is offered only when it renders something besides its section headings.
function refreshWizardSteps() {
  wizardShowsAll.value = onboardingTourActive()
  wizardAvailable.value = WIZARD_STEP_KEYS.map((key, index) => {
    if (key === 'confirm') return true
    const el = wizardSection(index)
    if (!el) return true
    return Array.from(el.children).some((child) => child.tagName !== 'H4')
  })
  if (!wizardAvailable.value[wizardStep.value]) {
    const nextIdx = wizardSteps.value.find((s) => s.index > wizardStep.value)?.index ?? WIZARD_STEP_KEYS.length - 1
    wizardVisitedSteps.add(nextIdx)
    wizardStep.value = nextIdx
  }
}

function firstInvalidIn(index: number): HTMLElement | null {
  const el = wizardSection(index)
  if (!el) return null
  wizardCheckingSteps = true
  try {
    for (const control of Array.from(el.querySelectorAll<HTMLInputElement>('input, textarea, select'))) {
      if (!control.disabled && !control.checkValidity()) return control
    }
    return null
  } finally {
    wizardCheckingSteps = false
  }
}
function reportInvalid(control: HTMLElement | null) {
  if (!control) return
  wizardCheckingSteps = true
  try {
    const input = control as HTMLInputElement
    input.reportValidity?.()
  } finally {
    wizardCheckingSteps = false
  }
}
function scrollDialogBodyTop(from: HTMLElement | null) {
  let node = from?.parentElement ?? null
  while (node) {
    const overflow = getComputedStyle(node).overflowY
    if (overflow === 'auto' || overflow === 'scroll') { node.scrollTop = 0; return }
    node = node.parentElement
  }
}

function goToWizardStep(target: number) {
  if (step.value !== 1 || target === wizardStep.value) return
  refreshWizardSteps()
  if (!wizardAvailable.value[target]) return
  if (target > wizardStep.value) {
    for (const s of wizardSteps.value) {
      if (s.index < wizardStep.value || s.index >= target) continue
      const invalid = firstInvalidIn(s.index)
      if (invalid) {
        wizardVisitedSteps.add(s.index)
        wizardStep.value = s.index
        nextTick(() => reportInvalid(invalid))
        return
      }
    }
  }
  wizardVisitedSteps.add(target)
  wizardStep.value = target
  nextTick(() => {
    refreshWizardSteps()
    scrollDialogBodyTop(createFormRef.value)
  })
}
function wizardNext() {
  const next = wizardSteps.value.find((s) => s.index > wizardStep.value)
  if (next) goToWizardStep(next.index)
}
function wizardBack() {
  const prev = [...wizardSteps.value].reverse().find((s) => s.index < wizardStep.value)
  if (prev) goToWizardStep(prev.index)
}
function onWizardStepperSelect(value: string | number | undefined) {
  const target = Number(value)
  if (!Number.isInteger(target) || target >= WIZARD_STEP_KEYS.length) return
  if (step.value === 2) {
    goBackToBasicInfo()
    nextTick(() => {
      wizardVisitedSteps.add(target)
      wizardStep.value = target
      refreshWizardSteps()
    })
    return
  }
  goToWizardStep(target)
}
// Native constraint validation on submit: show the step that holds the first invalid field.
function onWizardInvalid(event: Event) {
  if (wizardCheckingSteps || wizardShowsAll.value || wizardInvalidJumpPending) return
  const section = (event.target as HTMLElement | null)?.closest<HTMLElement>('[data-wizard-step]')
  const index = section ? Number(section.dataset.wizardStep) : NaN
  if (!Number.isInteger(index) || index === wizardStep.value) return
  wizardInvalidJumpPending = true
  wizardVisitedSteps.add(index)
  wizardStep.value = index
  nextTick(() => {
    reportInvalid(event.target as HTMLElement)
    wizardInvalidJumpPending = false
  })
}

// Confirm step: a short read-only summary of what will be created.
const wizardSummary = computed(() => {
  if (wizardStep.value !== WIZARD_STEP_KEYS.length - 1 && !wizardShowsAll.value) return []
  const picked = (createFormRef.value
    ? Array.from(createFormRef.value.querySelectorAll<HTMLElement>('[data-wizard-step="0"] [aria-pressed="true"]'))
    : []
  ).map((el) => el.querySelector('[data-slot="title"]')?.textContent?.trim() || el.textContent?.trim() || '')
  const rows = [
    { label: t('admin.accounts.wizard.summaryPlatform'), value: picked.filter(Boolean).join(' · ') || form.platform },
    { label: t('admin.accounts.accountName'), value: form.name || '—' },
    { label: t('admin.accounts.concurrency'), value: String(form.concurrency) },
    { label: t('admin.accounts.priority'), value: String(form.priority) },
    { label: t('admin.accounts.wizard.summaryGroups'), value: String(form.group_ids.length) },
    { label: t('admin.accounts.expiresAt'), value: expiresAtInput.value || '—' }
  ]
  return rows
})

watch(
  [() => form.platform, () => form.type, accountCategory, addMethod, antigravityAccountType, accountMode],
  () => nextTick(refreshWizardSteps)
)
watch(createFormRef, (el) => { if (el) nextTick(refreshWizardSteps) })
watch(
  () => props.show,
  (open) => {
    if (open) {
      wizardStep.value = 0
      void hydrateGlobalCreateDefaults()
    }
  },
  { immediate: true }
)
</script>

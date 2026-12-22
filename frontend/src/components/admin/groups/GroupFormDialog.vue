<template>
  <BaseDialog
    :show="show"
    :title="mode === 'create' ? t('admin.groups.createGroup') : t('admin.groups.editGroup')"
    width="wide"
    @close="emit('close')"
  >
    <form
      v-if="mode === 'create' || Boolean(editingGroup)"
      :id="formId"
      @submit.prevent="emit('submit')"
      class="space-y-8"
    >
      <section class="space-y-5">
        <h3 class="text-base font-semibold text-highlighted">
          {{ t("admin.groups.formSections.basic") }}
        </h3>
        <UFormField :label="t('admin.groups.form.name')" required>
          <UInput
            v-model="formState.name"
            type="text"
            required
            :placeholder="mode === 'create' ? t('admin.groups.enterGroupName') : undefined"
            :data-tour="mode === 'create' ? 'group-form-name' : 'edit-group-form-name'"
            class="w-full"
          />
        </UFormField>
        <UFormField :label="t('admin.groups.form.description')">
          <UTextarea
            v-model="formState.description"
            :rows="3"
            :placeholder="mode === 'create' ? t('admin.groups.optionalDescription') : undefined"
            class="w-full"
          />
        </UFormField>
        <UFormField
          :label="t('admin.groups.form.platform')"
          :help="mode === 'create' ? t('admin.groups.platformHint') : t('admin.groups.platformNotEditable')"
        >
          <Select
            v-model="formState.platform"
            :options="platformOptions"
            :disabled="mode === 'edit'"
            data-tour="group-form-platform"
            @change="handlePlatformChange"
          />
        </UFormField>
        <template v-if="!isSimpleMode">
          <!-- 从分组复制账号（多选，账号自动去重） -->
          <UFormField
            v-if="copyAccountsGroupOptions.length > 0"
            :help="mode === 'create' ? t('admin.groups.copyAccounts.hint') : t('admin.groups.copyAccounts.hintEdit')"
          >
            <template #label>
              <span class="inline-flex items-center gap-1">
                {{ t("admin.groups.copyAccounts.title") }}
                <GroupFieldHelp
                  :label="t('admin.groups.copyAccounts.title')"
                  :text="mode === 'create' ? t('admin.groups.copyAccounts.tooltip') : t('admin.groups.copyAccounts.tooltipEdit')"
                />
              </span>
            </template>
            <USelectMenu
              v-model="formState.copy_accounts_from_group_ids"
              :items="copyAccountsGroupOptions"
              value-key="value"
              label-key="label"
              multiple
              :placeholder="t('admin.groups.copyAccounts.selectPlaceholder')"
              class="w-full"
            />
          </UFormField>
          <UFormField v-if="mode === 'edit'" :label="t('admin.groups.form.status')">
            <Select v-model="formState.status" :options="editStatusOptions ?? []" />
          </UFormField>
        </template>
      </section>
      <template v-if="!isSimpleMode">
        <section class="space-y-5">
          <h3 class="text-base font-semibold text-highlighted">
            {{ t("admin.groups.formSections.billing") }}
          </h3>
          <UFormField
            :label="t('admin.groups.form.rateMultiplier')"
            :help="mode === 'create' ? t('admin.groups.rateMultiplierHint') : undefined"
            required
          >
            <UInput
              v-model.number="formState.rate_multiplier"
              type="number"
              step="0.0001"
              min="0.001"
              required
              data-tour="group-form-multiplier"
              class="w-full"
            />
          </UFormField>
          <UFormField
            :label="t('admin.groups.form.rpmLimit')"
            :help="t('admin.groups.form.rpmLimitHint')"
          >
            <UInput
              v-model.number="formState.rpm_limit"
              type="number"
              min="0"
              step="1"
              :placeholder="t('admin.groups.form.rpmLimitPlaceholder')"
              class="w-full"
            />
          </UFormField>
          <div
            v-if="formState.subscription_type !== 'subscription'"
            :data-tour="mode === 'create' ? 'group-form-exclusive' : undefined"
          >
            <UFormField
              :description="formState.is_exclusive ? t('admin.groups.exclusive') : t('admin.groups.public')"
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <template #label>
                <span class="inline-flex items-center gap-1">
                  {{ t("admin.groups.form.exclusive") }}
                  <GroupFieldHelp
                    :label="t('admin.groups.form.exclusive')"
                    :title="t('admin.groups.exclusiveTooltip.title')"
                    :text="t('admin.groups.exclusiveTooltip.description')"
                  >
                    <p class="text-muted">
                      <span class="font-medium text-default">{{ t("admin.groups.exclusiveTooltip.example") }}</span>
                      {{ t("admin.groups.exclusiveTooltip.exampleContent") }}
                    </p>
                  </GroupFieldHelp>
                </span>
              </template>
              <Toggle v-model="formState.is_exclusive" />
            </UFormField>
          </div>
          <div
            v-if="
              (subsiteEnabled || Boolean(editingGroup?.subsite_only) || formState.subsite_only) &&
              formState.subscription_type !== 'subscription' &&
              (mode === 'create' || !editingGroup?.is_self_operated)
            "
          >
            <UFormField
              :description="
                formState.subsite_only
                  ? t('admin.groups.form.subsiteOnlyActive')
                  : t('admin.groups.form.subsiteOnlyInactive')
              "
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <template #label>
                <span class="inline-flex items-center gap-1">
                  {{ t("admin.groups.form.subsiteOnly") }}
                  <GroupFieldHelp
                    :label="t('admin.groups.form.subsiteOnly')"
                    :title="t('admin.groups.form.subsiteOnly')"
                    :text="t('admin.groups.form.subsiteOnlyHint')"
                  />
                </span>
              </template>
              <Toggle
                v-model="formState.subsite_only"
                :data-testid="`${mode}-subsite-only-toggle`"
              />
            </UFormField>
          </div>
          <!-- Subscription Configuration -->
          <div>
            <UFormField
              :label="t('admin.groups.subscription.type')"
              :help="
                mode === 'create'
                  ? t('admin.groups.subscription.typeHint')
                  : t('admin.groups.subscription.typeNotEditable')
              "
            >
              <Select
                v-model="formState.subscription_type"
                :options="subscriptionTypeOptions"
                :disabled="mode === 'edit'"
                :data-testid="mode === 'create' ? 'create-subscription-type' : undefined"
              />
            </UFormField>

            <!-- Subscription limits (only show when subscription type is selected) -->
            <div
              v-if="formState.subscription_type === 'subscription'"
              class="mt-4 space-y-4"
            >
              <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
                <UFormField :label="t('admin.groups.subscription.dailyLimit')">
                  <UInput
                    v-model.number="formState.daily_limit_usd"
                    type="number"
                    step="0.01"
                    min="0"
                    :placeholder="t('admin.groups.subscription.noLimit')"
                    class="w-full"
                  />
                </UFormField>
                <UFormField :label="t('admin.groups.subscription.weeklyLimit')">
                  <UInput
                    v-model.number="formState.weekly_limit_usd"
                    type="number"
                    step="0.01"
                    min="0"
                    :placeholder="t('admin.groups.subscription.noLimit')"
                    class="w-full"
                  />
                </UFormField>
                <UFormField :label="t('admin.groups.subscription.monthlyLimit')">
                  <UInput
                    v-model.number="formState.monthly_limit_usd"
                    type="number"
                    step="0.01"
                    min="0"
                    :placeholder="t('admin.groups.subscription.noLimit')"
                    class="w-full"
                  />
                </UFormField>
              </div>
              <UFormField
                :label="t('admin.groups.subscription.dailyResetMode')"
                :help="t('admin.groups.subscription.dailyResetModeHint')"
              >
                <Select
                  v-model="formState.daily_reset_mode"
                  :options="dailyResetModeOptions"
                  :data-testid="`${mode}-daily-reset-mode`"
                />
              </UFormField>
            </div>
          </div>
          <!-- 高峰时段倍率配置（仅订阅类型分组） -->
          <div v-if="formState.subscription_type === 'subscription'">
            <div class="mb-4 grid grid-cols-1 gap-3 md:grid-cols-2">
              <UCheckbox
                v-model="formState.peak_rate_enabled"
                :label="t('admin.groups.peakRate.enable')"
              />
            </div>
            <div
              v-if="formState.peak_rate_enabled"
              class="mb-4 grid grid-cols-1 gap-3 sm:grid-cols-3"
            >
              <UFormField :label="t('admin.groups.peakRate.peakStart')">
                <TimeWheelPicker v-model="formState.peak_start" />
              </UFormField>
              <UFormField :label="t('admin.groups.peakRate.peakEnd')">
                <TimeWheelPicker v-model="formState.peak_end" />
              </UFormField>
              <UFormField :label="t('admin.groups.peakRate.peakMultiplier')">
                <UInput
                  v-model.number="formState.peak_rate_multiplier"
                  type="number"
                  step="0.0001"
                  min="0"
                  placeholder="1"
                  :title="t('admin.groups.peakRate.multiplierHint')"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
          <!-- 分组利润控制（五个平台 token 请求） -->
          <div v-if="isProfitControlPlatform(formState.platform)">
            <UCheckbox
              v-model="formState.profit_control_enabled"
              :label="t('admin.groups.profitControl.enable')"
            />
            <p class="mb-3 mt-1.5 text-xs text-muted">
              {{
                formState.profit_control_enabled
                  ? t("admin.groups.profitControl.enabledHint")
                  : t("admin.groups.profitControl.disabledHint")
              }}
            </p>
            <div
              v-if="formState.profit_control_enabled"
              class="mb-3 grid grid-cols-1 gap-3 sm:grid-cols-2"
            >
              <UFormField :label="t('admin.groups.profitControl.minMargin')">
                <UInput
                  v-model.number="formState.profit_min_margin_percent"
                  type="number"
                  step="0.1"
                  min="0"
                  max="99.99"
                  placeholder="0"
                  :title="t('admin.groups.profitControl.minMarginHint')"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.profitControl.safetyBuffer')">
                <UInput
                  v-model.number="formState.profit_safety_buffer_percent"
                  type="number"
                  step="0.1"
                  min="0"
                  max="99.99"
                  placeholder="0"
                  :title="t('admin.groups.profitControl.safetyBufferHint')"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
        </section>
        <section class="space-y-5">
          <h3 class="text-base font-semibold text-highlighted">
            {{ t("admin.groups.formSections.models") }}
          </h3>
          <div>
            <UFormField
              :label="t('admin.groups.modelAllowlist.title')"
              :description="t('admin.groups.modelAllowlist.hint')"
              class="flex items-center justify-between gap-4 mb-3"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <Toggle v-model="allowlistState.enabled" />
            </UFormField>
            <div
              v-if="allowlistState.enabled"
              class="overflow-hidden rounded-lg border border-default"
            >
              <div
                v-if="!modelAllowlistLoading && allowlistState.items.length > 0"
                class="flex items-center justify-between gap-2 border-b border-default px-3 py-1.5 text-xs"
              >
                <span class="text-muted">
                  {{
                    t("admin.groups.modelAllowlist.selectedSummary", {
                      selected: modelAllowlistSelectedCount,
                      total: allowlistState.items.length,
                    })
                  }}
                </span>
                <div class="flex items-center gap-1.5">
                  <UButton
                    @click="selectAllModelAllowlistItems(allowlistState)"
                    color="primary"
                    variant="ghost"
                    size="sm"
                  >{{ t("admin.groups.modelAllowlist.selectAll") }}</UButton>
                  <UButton
                    @click="invertModelAllowlistSelection(allowlistState)"
                    color="neutral"
                    variant="ghost"
                    size="sm"
                  >{{ t("admin.groups.modelAllowlist.invertSelection") }}</UButton>
                </div>
              </div>
              <div class="max-h-64 space-y-2 overflow-y-auto p-2">
                <p v-if="modelAllowlistLoading" class="text-xs text-muted">
                  {{ t("admin.groups.modelAllowlist.loading") }}
                </p>
                <p
                  v-else-if="allowlistState.items.length === 0"
                  class="text-xs text-muted"
                >
                  {{ t("admin.groups.modelAllowlist.empty") }}
                </p>
                <div
                  v-for="(item, index) in allowlistState.items"
                  :key="item.id"
                  class="flex items-center gap-2 rounded-md px-2 py-1.5 hover:bg-elevated/50"
                >
                  <UCheckbox v-model="item.selected" />
                  <span class="min-w-0 flex-1 wrap-anywhere text-sm text-default">
                    {{ item.id }}
                    <span
                      v-if="item.id.endsWith('*')"
                      class="ml-1 rounded-sm bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium text-primary"
                    >
                      {{ t("admin.groups.modelAllowlist.wildcardTag") }}
                    </span>
                  </span>
                  <UButton
                    :disabled="index === 0"
                    @click="emit('move-allowlist-item', index, index - 1)"
                    icon="i-lucide-arrow-up"
                    color="neutral"
                    variant="ghost"
                    size="sm"
                    square
                  />
                  <UButton
                    :disabled="index === allowlistState.items.length - 1"
                    @click="emit('move-allowlist-item', index, index + 1)"
                    icon="i-lucide-arrow-down"
                    color="neutral"
                    variant="ghost"
                    size="sm"
                    square
                  />
                </div>
              </div>
              <div class="border-t border-default px-3 py-2">
                <div class="flex items-center gap-2">
                  <UInput
                    v-model="allowlistCustomEntryModel"
                    type="text"
                    :placeholder="t('admin.groups.modelAllowlist.customPlaceholder')"
                    @keydown.enter.prevent="emit('submit-allowlist-custom')"
                    size="sm"
                    class="min-w-0 flex-1"
                  />
                  <UButton
                    @click="emit('submit-allowlist-custom')"
                    color="primary"
                    variant="solid"
                    size="sm"
                  >{{ t("admin.groups.modelAllowlist.addCustom") }}</UButton>
                </div>
                <p
                  v-if="allowlistCustomErrorKey"
                  class="mt-1 text-xs text-error"
                >
                  {{ t(allowlistCustomErrorKey) }}
                </p>
              </div>
            </div>
          </div>
          <ReasoningEffortPolicyFields
            v-if="supportsReasoningEffortPolicyPlatform(formState.platform)"
            ref="reasoningEffortPolicyRef"
            :id-prefix="`${mode}-group-reasoning`"
            :platform="formState.platform"
            v-model:max-effort="formState.max_reasoning_effort"
            v-model:over-limit="formState.max_reasoning_effort_over_limit"
            v-model:mappings="formState.reasoning_effort_mappings"
          />
          <!-- 支持的模型系列（仅 antigravity 平台） -->
          <div v-if="formState.platform === 'antigravity'">
            <div class="mb-1.5 flex items-center gap-1">
              <label class="text-sm font-medium text-default">
                {{ t("admin.groups.supportedScopes.title") }}
              </label>
              <!-- Help Tooltip -->
              <GroupFieldHelp
                :label="t('admin.groups.supportedScopes.title')"
                :text="t('admin.groups.supportedScopes.tooltip')"
              />
            </div>
            <div class="space-y-2">
              <UCheckbox
                :model-value="formState.supported_model_scopes.includes('claude')"
                @update:model-value="emit('toggle-scope', 'claude')"
                :label="t('admin.groups.supportedScopes.claude')"
              />
              <UCheckbox
                :model-value="formState.supported_model_scopes.includes('gemini_text')"
                @update:model-value="emit('toggle-scope', 'gemini_text')"
                :label="t('admin.groups.supportedScopes.geminiText')"
              />
              <UCheckbox
                :model-value="formState.supported_model_scopes.includes('gemini_image')"
                @update:model-value="emit('toggle-scope', 'gemini_image')"
                :label="t('admin.groups.supportedScopes.geminiImage')"
              />
            </div>
            <p class="mt-2 text-xs text-muted">
              {{ t("admin.groups.supportedScopes.hint") }}
            </p>
          </div>
          <!-- 固定账号获取 Codex Model Manifest（仅 openai 平台，仅编辑对话框） -->
          <CodexManifestAccountsField
            v-if="mode === 'edit' && formState.platform === 'openai' && editingGroup && codexManifestConfig"
            ref="codexManifestRef"
            :group-id="editingGroup.id"
            :model-value="codexManifestConfig"
            @update:model-value="emit('update:codexManifestConfig', $event)"
            :account-names="codexManifestAccountNames"
          />
        </section>
        <section class="space-y-5">
          <h3 class="text-base font-semibold text-highlighted">
            {{ t("admin.groups.formSections.pricing") }}
          </h3>
          <div>
            <div class="flex flex-wrap items-start justify-between gap-3">
              <div class="min-w-0 flex-1">
                <h4 class="text-sm font-medium text-default">
                  {{ t("admin.groups.modelPricing.title") }}
                </h4>
                <p class="mt-1 text-xs text-muted">
                  {{ t("admin.groups.modelPricing.description") }}
                </p>
              </div>
              <UButton
                @click="addGroupPricing"
                icon="i-lucide-plus"
                color="neutral"
                variant="outline"
                class="shrink-0 whitespace-nowrap"
              >{{ t("admin.groups.modelPricing.add") }}</UButton>
            </div>
            <UCheckbox class="mt-3" v-model="formState.long_context_pricing_enabled">
              <template #label>
                <span>
                  <span class="block text-sm text-default">{{ t("admin.groups.modelPricing.longContext") }}</span>
                  <span class="block text-xs text-muted">{{ t("admin.groups.modelPricing.longContextHint") }}</span>
                </span>
              </template>
            </UCheckbox>
            <div class="mt-3 space-y-2">
              <PricingEntryCard
                v-for="(entry, index) in formState.model_pricing"
                :key="index"
                :entry="entry"
                :platform="formState.platform"
                hide-token-intervals
                @update="formState.model_pricing[index] = $event"
                @remove="formState.model_pricing.splice(index, 1)"
              />
            </div>
          </div>
          <!-- 图片生成计费配置 -->
          <div v-if="supportsImagePricingPlatform(formState.platform)">
            <label class="block mb-2 font-medium text-default">
              {{ t(imagePricingI18nKey(formState.platform, "title")) }}
            </label>
            <p class="text-xs text-muted mb-3">
              {{ t(imagePricingI18nKey(formState.platform, "description")) }}
            </p>
            <div class="mb-4 grid grid-cols-1 gap-3 md:grid-cols-2">
              <UCheckbox
                v-model="formState.allow_image_generation"
                :label="t(imagePricingI18nKey(formState.platform, 'allowImageGeneration'))"
              />
              <UCheckbox
                v-model="formState.image_rate_independent"
                :label="t(imagePricingI18nKey(formState.platform, 'independentMultiplier'))"
              />
            </div>
            <UFormField
              :label="t(imagePricingI18nKey(formState.platform, 'imageMultiplier'))"
              v-if="formState.image_rate_independent"
              class="mb-4"
            >
              <UInput
                v-model.number="formState.image_rate_multiplier"
                type="number"
                step="0.0001"
                min="0"
                placeholder="1"
                class="w-full"
              />
            </UFormField>
            <div class="grid grid-cols-3 gap-3">
              <UFormField label="1K ($)">
                <UInput
                  v-model.number="formState.image_price_1k"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getImagePricePlaceholder(formState.platform, 'image_price_1k')"
                  class="w-full"
                />
              </UFormField>
              <UFormField label="2K ($)">
                <UInput
                  v-model.number="formState.image_price_2k"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getImagePricePlaceholder(formState.platform, 'image_price_2k')"
                  class="w-full"
                />
              </UFormField>
              <UFormField label="4K ($)">
                <UInput
                  v-model.number="formState.image_price_4k"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getImagePricePlaceholder(formState.platform, 'image_price_4k')"
                  class="w-full"
                />
              </UFormField>
            </div>
            <p class="mt-3 text-xs text-muted">
              {{ t(imagePricingI18nKey(formState.platform, "modeHint")) }}
            </p>
            <div class="mt-2 rounded-lg bg-elevated/50 p-3 text-xs text-default">
              <div class="mb-1 font-medium">
                {{ t(imagePricingI18nKey(formState.platform, "finalPricePreview")) }}
              </div>
              <div class="grid grid-cols-3 gap-2">
                <div v-for="item in imageFinalPricePreview" :key="item.label">
                  {{ item.label }}: {{ item.value }}
                </div>
              </div>
            </div>
            <div
              v-if="formState.platform === 'gemini' && formState.allow_image_generation"
              class="mt-4"
            >
              <UCheckbox
                v-model="formState.allow_batch_image_generation"
                :label="t('admin.groups.imagePricing.allowBatchImageGeneration')"
              />
              <p class="mt-2 text-xs text-muted">
                {{ t("admin.groups.imagePricing.batchSectionHint") }}
              </p>
              <div
                v-if="formState.allow_batch_image_generation"
                class="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2"
              >
                <UFormField :label="t('admin.groups.imagePricing.batchDiscountMultiplier')">
                  <UInput
                    v-model.number="formState.batch_image_discount_multiplier"
                    type="number"
                    step="0.0001"
                    min="0"
                    placeholder="0.5"
                    class="w-full"
                  />
                </UFormField>
                <UFormField :label="t('admin.groups.imagePricing.batchHoldMultiplier')">
                  <UInput
                    v-model.number="formState.batch_image_hold_multiplier"
                    type="number"
                    step="0.0001"
                    min="0"
                    placeholder="0.6"
                    class="w-full"
                  />
                </UFormField>
              </div>
            </div>
            <p
              v-else-if="formState.platform !== 'gemini'"
              class="mt-4 text-xs text-muted"
            >
              {{ t("admin.groups.imagePricing.batchGeminiOnlyHint") }}
            </p>
          </div>
          <MiniMaxH3PricingFields
            v-if="formState.platform === 'minimax'"
            v-model="formState.video_model_prices"
          />
          <!-- 视频生成计费配置（仅 Grok 平台） -->
          <div v-if="supportsVideoPricingPlatform(formState.platform)">
            <label class="block mb-2 font-medium text-default">
              {{ t(videoPricingI18nKey("title")) }}
            </label>
            <p class="text-xs text-muted mb-3">
              {{ t(videoPricingI18nKey("description")) }}
            </p>
            <div class="mb-4">
              <UCheckbox
                v-model="formState.video_rate_independent"
                :label="t(videoPricingI18nKey('independentMultiplier'))"
              />
            </div>
            <UFormField
              :label="t(videoPricingI18nKey('videoMultiplier'))"
              v-if="formState.video_rate_independent"
              class="mb-4"
            >
              <UInput
                v-model.number="formState.video_rate_multiplier"
                type="number"
                step="0.0001"
                min="0"
                placeholder="1"
                class="w-full"
              />
            </UFormField>
            <div class="grid grid-cols-3 gap-3">
              <UFormField label="480p ($/s)">
                <UInput
                  v-model.number="formState.video_price_480p"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getVideoPricePlaceholder(formState.platform, 'video_price_480p')"
                  class="w-full"
                />
              </UFormField>
              <UFormField label="720p ($/s)">
                <UInput
                  v-model.number="formState.video_price_720p"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getVideoPricePlaceholder(formState.platform, 'video_price_720p')"
                  class="w-full"
                />
              </UFormField>
              <UFormField label="1080p ($/s)">
                <UInput
                  v-model.number="formState.video_price_1080p"
                  type="number"
                  step="0.001"
                  min="0"
                  :placeholder="getVideoPricePlaceholder(formState.platform, 'video_price_1080p')"
                  class="w-full"
                />
              </UFormField>
            </div>
            <div class="mt-4" :data-testid="`${mode}-grok-video-model-prices`">
              <p class="text-sm font-medium text-default">
                {{ t("admin.groups.videoPricing.modelOverridesTitle") }}
              </p>
              <p class="mt-1 text-xs text-muted">
                {{ t("admin.groups.videoPricing.modelOverridesDescription") }}
              </p>
              <div class="mt-3 space-y-3">
                <div
                  v-for="family in videoModelPriceFamilyRows(formState.video_model_prices)"
                  :key="family.key"
                  class="grid gap-2 sm:grid-cols-[minmax(0,1fr)_repeat(3,minmax(0,7rem))] sm:items-end"
                >
                  <div class="min-w-0 pb-1 font-mono text-xs text-default">
                    {{ family.label }}
                  </div>
                  <label
                    v-for="resolution in grokVideoPriceResolutions"
                    :key="resolution.key"
                    class="block"
                  >
                    <span class="mb-1 block text-xs text-muted">
                      {{ resolution.label }} ($/s)
                    </span>
                    <UInput
                      v-model.number.nullable="formState.video_model_prices[family.key][resolution.key]"
                      type="number"
                      step="0.001"
                      min="0"
                      :data-testid="`${mode}-grok-video-price-${family.key}-${resolution.key}`"
                      class="w-full"
                    />
                  </label>
                </div>
              </div>
            </div>
            <p class="mt-3 text-xs text-muted">
              {{ t(videoPricingI18nKey("modeHint")) }}
            </p>
            <div class="mt-2 rounded-lg bg-elevated/50 p-3 text-xs text-default">
              <div class="mb-1 font-medium">
                {{ t(videoPricingI18nKey("finalPricePreview")) }}
              </div>
              <div class="grid grid-cols-3 gap-2">
                <div v-for="item in videoFinalPricePreview" :key="item.label">
                  {{ item.label }}: {{ item.value }}
                </div>
              </div>
            </div>
          </div>
          <!-- Grok Voice 定价 -->
          <div v-if="formState.platform === 'grok'">
            <h4 class="text-sm font-medium text-default mb-1">
              {{ t("admin.groups.voicePricing.title") }}
            </h4>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-3">
              <UFormField :label="t('admin.groups.voicePricing.audioRealtimePerMin')">
                <UInput
                  v-model.number="formState.audio_realtime_price_per_min"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.voicePricing.pricePlaceholder')"
                  :data-testid="`${mode}-audio-realtime-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.voicePricing.audioTtsPerMillionChars')">
                <UInput
                  v-model.number="formState.audio_tts_price_per_million_chars"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.voicePricing.pricePlaceholder')"
                  :data-testid="`${mode}-audio-tts-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.voicePricing.audioSttPerHour')">
                <UInput
                  v-model.number="formState.audio_stt_price_per_hour"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.voicePricing.pricePlaceholder')"
                  :data-testid="`${mode}-audio-stt-price`"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
          <!-- Gemini grounding / Grok 搜索单价 -->
          <div v-if="['gemini', 'grok'].includes(formState.platform)">
            <h4 class="text-sm font-medium text-default mb-1">
              {{
                t(
                  formState.platform === "gemini"
                    ? "admin.groups.geminiGroundingPricing.title"
                    : "admin.groups.explicitPricing.title",
                )
              }}
            </h4>
            <p class="text-xs text-muted mb-3">
              {{
                t(
                  formState.platform === "gemini"
                    ? "admin.groups.geminiGroundingPricing.description"
                    : "admin.groups.explicitPricing.description",
                )
              }}
            </p>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-3">
              <UFormField
                :label="
                  t(
                    formState.platform === 'gemini'
                      ? 'admin.groups.geminiGroundingPricing.price'
                      : 'admin.groups.explicitPricing.searchPricePer1k',
                  )
                "
              >
                <UInput
                  v-model.number="formState.search_price_per_1k"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.pricePlaceholder')"
                  :data-testid="`${mode}-search-price`"
                  class="w-full"
                />
              </UFormField>
            </div>
          </div>
          <!-- DeepSeek 工具定价（Search / Fetch / OCR / TTS / ASR） -->
          <div v-if="formState.platform === 'deepseek'">
            <h4 class="text-sm font-medium text-default mb-1">
              {{ t("admin.groups.explicitPricing.deepseekToolsTitle") }}
            </h4>
            <p class="text-xs text-muted mb-3">
              {{ t("admin.groups.explicitPricing.deepseekToolsHint") }}
            </p>
            <div class="mb-4">
              <UCheckbox
                v-model="formState.tool_rate_independent"
                :label="t('admin.groups.explicitPricing.toolRateIndependent')"
                :data-testid="`${mode}-tool-rate-independent`"
              />
            </div>
            <UFormField
              v-if="formState.tool_rate_independent"
              :label="t('admin.groups.explicitPricing.toolRateMultiplier')"
              class="mb-4"
            >
              <UInput
                v-model.number="formState.tool_rate_multiplier"
                type="number"
                step="0.0001"
                min="0"
                placeholder="1"
                :data-testid="`${mode}-tool-rate-multiplier`"
                class="w-full"
              />
            </UFormField>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-3">
              <UFormField :label="t('admin.groups.explicitPricing.deepseekSearchPricePer1k')">
                <UInput
                  v-model.number="formState.search_price_per_1k"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.deepseekSearchPricePlaceholder')"
                  :data-testid="`${mode}-search-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.explicitPricing.deepseekFetchPricePer1k')">
                <UInput
                  v-model.number="formState.fetch_price_per_1k"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.deepseekFetchPricePlaceholder')"
                  :data-testid="`${mode}-fetch-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.explicitPricing.ocrPricePer1kPages')">
                <UInput
                  v-model.number="formState.ocr_price_per_1k_pages"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.ocrPricePlaceholder')"
                  :data-testid="`${mode}-ocr-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.explicitPricing.deepseekTtsPerMillionChars')">
                <UInput
                  v-model.number="formState.audio_tts_price_per_million_chars"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.deepseekTtsPlaceholder')"
                  :data-testid="`${mode}-deepseek-tts-price`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.explicitPricing.deepseekAsrPerHour')">
                <UInput
                  v-model.number="formState.audio_stt_price_per_hour"
                  type="number"
                  step="0.000001"
                  min="0"
                  :placeholder="t('admin.groups.explicitPricing.deepseekAsrPlaceholder')"
                  :data-testid="`${mode}-deepseek-asr-price`"
                  class="w-full"
                />
              </UFormField>
            </div>
            <div
              class="mt-3 rounded-lg bg-elevated/50 p-3 text-xs text-default"
              :data-testid="`${mode}-deepseek-tool-preview`"
            >
              <div class="mb-1.5 font-medium">
                {{
                  t("admin.groups.explicitPricing.deepseekToolPreviewTitle", {
                    multiplier: formatDeepSeekToolAmount(deepSeekToolPreview.multiplier),
                  })
                }}
              </div>
              <div class="grid grid-cols-1 gap-1.5 sm:grid-cols-2 md:grid-cols-3">
                <div
                  v-for="item in deepSeekToolPreview.items"
                  :key="item.model"
                  class="flex items-center justify-between gap-2 rounded border border-default/60 bg-default/40 px-2.5 py-1.5"
                  :data-testid="`${mode}-deepseek-preview-${item.model}`"
                >
                  <span class="font-medium text-default">
                    {{ deepSeekToolShortLabels[item.model] }}
                    <span
                      v-if="item.inheritedFromSearch"
                      class="ml-1 text-[11px] font-normal text-muted"
                    >
                      ({{ t("admin.groups.explicitPricing.deepseekToolPreviewInherited") }})
                    </span>
                    <span
                      v-else-if="item.isDefault"
                      class="ml-1 text-[11px] font-normal text-muted"
                    >
                      ({{ t("admin.groups.explicitPricing.deepseekToolPreviewDefault") }})
                    </span>
                  </span>
                  <span class="font-mono tabular-nums text-highlighted">
                    {{ formatDeepSeekToolPreviewValue(item) }}
                  </span>
                </div>
              </div>
            </div>
            <div class="mt-4 grid grid-cols-1 gap-3 md:grid-cols-2">
              <UFormField :label="t('admin.groups.explicitPricing.searchProviderBaseUrl')">
                <UInput
                  v-model="formState.search_provider_base_url"
                  type="text"
                  :placeholder="t('admin.groups.explicitPricing.searchProviderBaseUrlPlaceholder')"
                  :data-testid="`${mode}-search-provider-url`"
                  class="w-full"
                />
              </UFormField>
              <UFormField :label="t('admin.groups.explicitPricing.searchProviderApiKey')">
                <UInput
                  v-model="formState.search_provider_api_key"
                  type="password"
                  autocomplete="new-password"
                  :placeholder="t('admin.groups.explicitPricing.searchProviderApiKeyPlaceholder')"
                  :data-testid="`${mode}-search-provider-key`"
                  class="w-full"
                />
                <template v-if="mode === 'edit'">
                  <p
                    v-if="formState.searchProviderKeyConfigured && !formState.clearSearchProviderKey"
                    class="mt-1 text-xs text-success"
                    data-testid="edit-search-provider-key-configured"
                  >
                    {{ t("admin.groups.explicitPricing.searchProviderApiKeyConfigured") }}
                  </p>
                  <UCheckbox
                    class="mt-1"
                    v-model="formState.clearSearchProviderKey"
                    :label="t('admin.groups.explicitPricing.searchProviderApiKeyClear')"
                  />
                </template>
              </UFormField>
            </div>
          </div>
          <!-- Codex 网页搜索按次计费（仅 openai 平台） -->
          <div v-if="formState.platform === 'openai'">
            <h4 class="text-sm font-medium text-default mb-3">
              {{ t("admin.groups.webSearchPricing.title") }}
            </h4>
            <div class="space-y-2">
              <UFormField
                :label="t('admin.groups.webSearchPricing.pricePerCall')"
                :help="t('admin.groups.webSearchPricing.pricePerCallHint')"
              >
                <UInput
                  v-model.number="formState.web_search_price_per_call"
                  type="number"
                  step="0.001"
                  min="0"
                  placeholder="0.01"
                  class="w-full"
                />
              </UFormField>
              <div class="mt-2 rounded-lg bg-elevated/50 p-3 text-xs text-default">
                {{
                  t("admin.groups.webSearchPricing.finalPricePreview", {
                    price: webSearchFinalPricePreview,
                  })
                }}
              </div>
            </div>
          </div>
          <!-- Grok 安全拒绝单次扣费 -->
          <div v-if="formState.platform === 'grok'">
            <h4 class="mb-1 text-sm font-medium text-default">
              {{ t("admin.groups.moderationRefusalPricing.title") }}
            </h4>
            <p class="mb-3 text-xs text-muted">
              {{ t("admin.groups.moderationRefusalPricing.hint") }}
            </p>
            <div class="grid grid-cols-1 gap-3 md:grid-cols-3">
              <UFormField :label="t('admin.groups.moderationRefusalPricing.pricePerCall')">
                <UInput
                  v-model.number="formState.grok_moderation_refusal_price"
                  type="number"
                  step="0.00000001"
                  min="0"
                  :placeholder="t('admin.groups.moderationRefusalPricing.placeholder')"
                  :data-testid="`${mode}-grok-moderation-refusal-price`"
                  class="w-full"
                />
              </UFormField>
            </div>
            <div
              class="mt-2 rounded-lg bg-elevated/50 p-3 text-xs text-default"
              :data-testid="`${mode}-grok-moderation-refusal-effective`"
            >
              {{
                t("admin.groups.moderationRefusalPricing.effective", {
                  price: grokModerationRefusalPreview,
                })
              }}
            </div>
          </div>
        </section>
        <section class="space-y-5">
          <h3 class="text-base font-semibold text-highlighted">
            {{ t("admin.groups.formSections.dispatch") }}
          </h3>
          <!-- 跨协议转换开关：所有平台的分组都有（Anthropic 协议族 <-> OpenAI 协议族）。
               账号有原生端点时始终先走原生转发，开关只决定"没有原生端点时"能否转换兜底。 -->
          <div>
            <UFormField
              :label="t('admin.groups.openaiMessages.crossProtocolEnabled')"
              :description="t('admin.groups.openaiMessages.crossProtocolHint')"
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <Toggle v-model="formState.cross_protocol_conversion_enabled" />
            </UFormField>
          </div>
          <!-- OpenAI Messages 调度配置（OpenAI 与 Composite 平台） -->
          <div v-if="supportsMessagesDispatchPlatform(formState.platform)">
            <h4 class="text-sm font-medium text-default mb-3">
              {{ t("admin.groups.openaiMessages.title") }}
            </h4>

            <!-- 允许 Messages 调度开关 -->
            <UFormField
              :label="t('admin.groups.openaiMessages.allowDispatch')"
              :description="t('admin.groups.openaiMessages.allowDispatchHint')"
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <Toggle v-model="formState.allow_messages_dispatch" />
            </UFormField>

            <div
              v-if="formState.platform === 'openai' && formState.allow_messages_dispatch"
              class="mt-3"
            >
              <div class="space-y-3">
                <div>
                  <div class="flex items-center gap-2">
                    <label class="text-sm font-medium text-highlighted">{{
                      t("admin.groups.openaiMessages.familyMappingTitle")
                    }}</label>
                  </div>
                  <p class="mt-1 text-xs text-muted">
                    {{ t("admin.groups.openaiMessages.familyMappingHint") }}
                  </p>
                </div>
                <div>
                  <div class="grid gap-4 md:grid-cols-3">
                    <UFormField :label="t('admin.groups.openaiMessages.opusModel')">
                      <UInput
                        v-model="formState.opus_mapped_model"
                        type="text"
                        :placeholder="t('admin.groups.openaiMessages.opusModelPlaceholder')"
                        class="w-full"
                      />
                    </UFormField>
                    <UFormField :label="t('admin.groups.openaiMessages.sonnetModel')">
                      <UInput
                        v-model="formState.sonnet_mapped_model"
                        type="text"
                        :placeholder="t('admin.groups.openaiMessages.sonnetModelPlaceholder')"
                        class="w-full"
                      />
                    </UFormField>
                    <UFormField :label="t('admin.groups.openaiMessages.haikuModel')">
                      <UInput
                        v-model="formState.haiku_mapped_model"
                        type="text"
                        :placeholder="t('admin.groups.openaiMessages.haikuModelPlaceholder')"
                        class="w-full"
                      />
                    </UFormField>
                  </div>
                </div>
              </div>

              <div class="mt-6 space-y-3">
                <div>
                  <div class="flex items-start justify-between gap-3">
                    <div>
                      <div class="flex items-center gap-2">
                        <label class="text-sm font-medium text-highlighted">{{
                          t("admin.groups.openaiMessages.exactMappingTitle")
                        }}</label>
                      </div>
                      <p class="mt-1 text-xs text-muted">
                        {{ t("admin.groups.openaiMessages.exactMappingHint") }}
                      </p>
                    </div>
                  </div>
                </div>

                <div>
                  <div
                    v-if="formState.exact_model_mappings.length === 0"
                    class="flex items-center justify-between gap-3 rounded-lg bg-elevated/50 px-4 py-3 text-sm text-muted"
                  >
                    <span>{{ t("admin.groups.openaiMessages.noExactMappings") }}</span>
                    <UButton
                      @click="emit('add-messages-dispatch-mapping')"
                      icon="i-lucide-plus"
                      color="primary"
                      variant="ghost"
                      size="sm"
                    >{{ t("admin.groups.openaiMessages.addExactMapping") }}</UButton>
                  </div>

                  <div v-else class="space-y-3">
                    <div
                      v-for="row in formState.exact_model_mappings"
                      :key="getMessagesDispatchRowKey(row)"
                      class="group relative rounded-lg border border-default p-3"
                    >
                      <div class="flex items-center gap-4">
                        <div class="grid flex-1 gap-4 md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] md:items-start">
                          <UFormField :label="t('admin.groups.openaiMessages.claudeModel')">
                            <UInput
                              v-model="row.claude_model"
                              type="text"
                              :placeholder="t('admin.groups.openaiMessages.claudeModelPlaceholder')"
                              class="w-full"
                            />
                          </UFormField>
                          <div class="hidden md:flex md:justify-center md:pt-7 text-primary">
                            <Icon
                              name="arrowRight"
                              size="sm"
                              class="transition-transform group-hover:translate-x-1"
                            />
                          </div>
                          <UFormField :label="t('admin.groups.openaiMessages.targetModel')">
                            <UInput
                              v-model="row.target_model"
                              type="text"
                              :placeholder="t('admin.groups.openaiMessages.targetModelPlaceholder')"
                              class="w-full"
                            />
                          </UFormField>
                        </div>
                        <UButton
                          @click="emit('remove-messages-dispatch-mapping', row)"
                          :title="t('admin.groups.openaiMessages.removeExactMapping')"
                          icon="i-lucide-trash-2"
                          color="error"
                          variant="ghost"
                          size="sm"
                          square
                          class="mt-6"
                        />
                      </div>
                    </div>

                    <UButton
                      @click="emit('add-messages-dispatch-mapping')"
                      icon="i-lucide-plus"
                      color="neutral"
                      variant="outline"
                      size="sm"
                      block
                    >{{ t("admin.groups.openaiMessages.addExactMapping") }}</UButton>
                  </div>
                </div>
              </div>
            </div>
          </div>
          <!-- OpenAI Fast 开关（OpenAI 与 Composite 平台） -->
          <div v-if="supportsGroupOpenAIFast(formState.platform)">
            <h4 class="text-sm font-medium text-default mb-3">
              {{ t("admin.groups.openaiFast.title") }}
            </h4>
            <UFormField
              :label="t('admin.groups.openaiFast.force')"
              :description="t('admin.groups.openaiFast.hint')"
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <Toggle
                :data-testid="`${mode}-force-openai-fast`"
                :aria-label="t('admin.groups.openaiFast.force')"
                v-model="formState.force_openai_fast"
              />
            </UFormField>
            <UFormField
              :label="t('admin.groups.openaiFast.free')"
              :description="t('admin.groups.openaiFast.freeHint')"
              class="flex items-center justify-between gap-4 mt-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <Toggle
                :data-testid="`${mode}-free-openai-fast`"
                :aria-label="t('admin.groups.openaiFast.free')"
                v-model="formState.free_openai_fast"
              />
            </UFormField>
            <OpenAITierMultiplierFields
              :id-prefix="mode"
              class="mt-5"
              v-model:fast="formState.openai_fast_multiplier"
              v-model:ultrafast="formState.openai_ultrafast_multiplier"
              :group-rate="normalizePreviewNumber(formState.rate_multiplier, 1)"
              :free-fast="formState.free_openai_fast"
            />
          </div>
          <!-- Claude Code 客户端限制（仅 anthropic 平台） -->
          <div v-if="formState.platform === 'anthropic'">
            <UFormField
              :description="
                formState.claude_code_only
                  ? t('admin.groups.claudeCode.enabled')
                  : t('admin.groups.claudeCode.disabled')
              "
              class="flex items-center justify-between gap-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <template #label>
                <span class="inline-flex items-center gap-1">
                  {{ t("admin.groups.claudeCode.title") }}
                  <GroupFieldHelp
                    :label="t('admin.groups.claudeCode.title')"
                    :text="t('admin.groups.claudeCode.tooltip')"
                  />
                </span>
              </template>
              <Toggle v-model="formState.claude_code_only" />
            </UFormField>
            <!-- 降级分组选择（仅当启用 claude_code_only 时显示） -->
            <UFormField
              :label="t('admin.groups.claudeCode.fallbackGroup')"
              :help="t('admin.groups.claudeCode.fallbackHint')"
              v-if="formState.claude_code_only"
              class="mt-3"
            >
              <Select
                v-model="formState.fallback_group_id"
                :options="fallbackGroupOptions"
                :placeholder="t('admin.groups.claudeCode.noFallback')"
              />
            </UFormField>
            <UFormField
              :description="
                formState.save_response_msg_id
                  ? t('admin.groups.saveResponseMsgId.enabled')
                  : t('admin.groups.saveResponseMsgId.disabled')
              "
              class="flex items-center justify-between gap-4 mt-4"
              :ui="{ container: 'mt-0 shrink-0' }"
            >
              <template #label>
                <span class="inline-flex items-center gap-1">
                  {{ t("admin.groups.saveResponseMsgId.title") }}
                  <GroupFieldHelp
                    :label="t('admin.groups.saveResponseMsgId.title')"
                    :text="t('admin.groups.saveResponseMsgId.tooltip')"
                  />
                </span>
              </template>
              <Toggle
                :data-testid="`${mode}-save-response-msg-id`"
                :aria-label="t('admin.groups.saveResponseMsgId.title')"
                v-model="formState.save_response_msg_id"
              />
            </UFormField>
          </div>
        </section>
        <UCollapsible v-model:open="advancedOpenModel" :unmount-on-hide="false" class="space-y-5">
          <UButton
            color="neutral"
            variant="ghost"
            trailing-icon="i-lucide-chevron-down"
            :label="t('admin.groups.formSections.advanced')"
            class="-mx-2.5 text-base font-semibold text-highlighted"
            :ui="{ trailingIcon: 'transition-transform duration-200 group-data-[state=open]:rotate-180' }"
          />
          <template #content>
            <div class="space-y-5 pt-1">
              <div>
                <UFormField
                  :label="t('admin.groups.returnRequestedModel.label')"
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #description>
                    <span :id="`${mode}-return-requested-model-hint`">{{
                      t("admin.groups.returnRequestedModel.hint")
                    }}</span>
                  </template>
                  <Toggle
                    :data-testid="`${mode}-return-requested-model`"
                    :aria-label="t('admin.groups.returnRequestedModel.label')"
                    :aria-describedby="`${mode}-return-requested-model-hint`"
                    v-model="formState.return_requested_model"
                  />
                </UFormField>
              </div>
              <div class="space-y-2">
                <UFormField
                  :label="t('admin.groups.strictMessagesValidation.label')"
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #description>
                    <span :id="`${mode}-strict-messages-validation-hint`">{{
                      t("admin.groups.strictMessagesValidation.hint")
                    }}</span>
                  </template>
                  <Toggle
                    :data-testid="`${mode}-strict-messages-validation`"
                    :aria-label="t('admin.groups.strictMessagesValidation.label')"
                    :aria-describedby="`${mode}-strict-messages-validation-hint`"
                    v-model="formState.strict_messages_validation"
                  />
                </UFormField>
                <UAlert
                  v-if="formState.strict_messages_validation"
                  color="warning"
                  variant="subtle"
                  icon="i-lucide-triangle-alert"
                  :data-testid="`${mode}-strict-messages-validation-warning`"
                  :description="t('admin.groups.strictMessagesValidation.warning')"
                />
              </div>
              <div>
                <UFormField
                  :label="t('admin.groups.redactUpstreamErrors.label')"
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #description>
                    <span :id="`${mode}-redact-upstream-errors-hint`">{{
                      t("admin.groups.redactUpstreamErrors.hint")
                    }}</span>
                  </template>
                  <Toggle
                    :data-testid="`${mode}-redact-upstream-errors`"
                    :aria-label="t('admin.groups.redactUpstreamErrors.label')"
                    :aria-describedby="`${mode}-redact-upstream-errors-hint`"
                    :model-value="formState.redact_upstream_errors"
                    @update:model-value="emit('update-redact-upstream-errors', $event)"
                  />
                </UFormField>
              </div>
              <div v-if="formState.platform !== 'composite'" class="space-y-2">
                <UFormField
                  :label="t('admin.groups.autoPriorityByRate.label')"
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #description>
                    <span :id="`${mode}-auto-priority-by-rate-hint`">{{
                      t("admin.groups.autoPriorityByRate.hint")
                    }}</span>
                  </template>
                  <Toggle
                    :data-testid="`${mode}-auto-priority-by-rate`"
                    :aria-label="t('admin.groups.autoPriorityByRate.label')"
                    :aria-describedby="`${mode}-auto-priority-by-rate-hint`"
                    v-model="formState.auto_priority_by_rate_enabled"
                  />
                </UFormField>
                <UAlert
                  v-if="formState.auto_priority_by_rate_enabled"
                  color="warning"
                  variant="subtle"
                  icon="i-lucide-triangle-alert"
                  :data-testid="`${mode}-auto-priority-by-rate-warning`"
                  :description="t('admin.groups.autoPriorityByRate.sharedWarning')"
                />
              </div>
              <!-- Codex Live 开关（OpenAI 与 Composite 平台） -->
              <div v-if="supportsLivePlatform(formState.platform)">
                <h4 class="text-sm font-medium text-default mb-3">
                  {{ t("admin.groups.openaiLive.title") }}
                </h4>
                <UFormField
                  :label="t('admin.groups.openaiLive.allow')"
                  :description="t('admin.groups.openaiLive.hint')"
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <Toggle
                    :model-value="formState.allow_live"
                    @update:model-value="emit('toggle-live')"
                  />
                </UFormField>
              </div>
              <!-- 账号过滤控制 (OpenAI/Antigravity/Anthropic/Gemini) -->
              <div
                v-if="
                  ['openai', 'antigravity', 'anthropic', 'gemini'].includes(
                    formState.platform,
                  )
                "
              >
                <h4 class="text-sm font-medium text-default mb-3">
                  {{ t("admin.groups.accountFilters.title") }}
                </h4>

                <!-- require_oauth_only toggle -->
                <UFormField
                  :label="t('admin.groups.accountFilters.oauthOnly')"
                  :description="
                    formState.require_oauth_only
                      ? t('admin.groups.accountFilters.oauthOnlyEnabled')
                      : t('admin.groups.accountFilters.disabled')
                  "
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <Toggle v-model="formState.require_oauth_only" />
                </UFormField>

                <!-- require_privacy_set toggle -->
                <UFormField
                  :label="t('admin.groups.accountFilters.privacySetOnly')"
                  :description="
                    formState.require_privacy_set
                      ? t('admin.groups.accountFilters.privacySetOnlyEnabled')
                      : t('admin.groups.accountFilters.disabled')
                  "
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <Toggle v-model="formState.require_privacy_set" />
                </UFormField>
              </div>
              <!-- 无效请求兜底（仅 anthropic/antigravity 平台，且非订阅分组） -->
              <div
                v-if="
                  ['anthropic', 'antigravity'].includes(formState.platform) &&
                  formState.subscription_type !== 'subscription'
                "
              >
                <UFormField
                  :label="t('admin.groups.invalidRequestFallback.title')"
                  :help="t('admin.groups.invalidRequestFallback.hint')"
                >
                  <Select
                    v-model="formState.fallback_group_id_on_invalid_request"
                    :options="invalidRequestFallbackOptions"
                    :placeholder="t('admin.groups.invalidRequestFallback.noFallback')"
                  />
                </UFormField>
              </div>
              <!-- 模型路由配置（仅 anthropic 平台） -->
              <div v-if="formState.platform === 'anthropic'">
                <UFormField
                  :description="
                    formState.model_routing_enabled
                      ? t('admin.groups.modelRouting.enabled')
                      : t('admin.groups.modelRouting.disabled')
                  "
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #label>
                    <span class="inline-flex items-center gap-1">
                      {{ t("admin.groups.modelRouting.title") }}
                      <GroupFieldHelp
                        :label="t('admin.groups.modelRouting.title')"
                        :text="t('admin.groups.modelRouting.tooltip')"
                      />
                    </span>
                  </template>
                  <Toggle v-model="formState.model_routing_enabled" />
                </UFormField>
                <p
                  v-if="!formState.model_routing_enabled"
                  class="text-xs text-muted mb-3"
                >
                  {{ t("admin.groups.modelRouting.disabledHint") }}
                </p>
                <p v-else class="text-xs text-muted mb-3">
                  {{ t("admin.groups.modelRouting.noRulesHint") }}
                </p>
                <!-- 路由规则列表（仅在启用时显示） -->
                <div v-if="formState.model_routing_enabled" class="space-y-3">
                  <div
                    v-for="rule in modelRoutingRules"
                    :key="accountSearch.getRuleRenderKey(rule)"
                    class="rounded-lg border border-default p-3"
                  >
                    <div class="flex items-start gap-3">
                      <div class="flex-1 space-y-2">
                        <UFormField
                          :label="t('admin.groups.modelRouting.modelPattern')"
                          size="sm"
                        >
                          <UInput
                            v-model="rule.pattern"
                            type="text"
                            :placeholder="t('admin.groups.modelRouting.modelPatternPlaceholder')"
                            class="w-full"
                          />
                        </UFormField>
                        <div>
                          <label class="mb-1 block text-xs font-medium text-default">{{
                            t("admin.groups.modelRouting.accounts")
                          }}</label>
                          <!-- 已选账号标签 -->
                          <div
                            v-if="rule.accounts.length > 0"
                            class="flex flex-wrap gap-1.5 mb-2"
                          >
                            <span
                              v-for="account in rule.accounts"
                              :key="account.id"
                              class="inline-flex items-center gap-1 rounded-full bg-primary/10 px-2.5 py-1 text-xs font-medium text-primary"
                            >
                              {{ account.name }}
                              <UButton
                                @click="accountSearch.removeSelectedAccount(rule, account.id)"
                                icon="i-lucide-x"
                                color="primary"
                                variant="ghost"
                                size="sm"
                                square
                                class="ml-0.5"
                              />
                            </span>
                          </div>
                          <!-- 账号搜索输入框 -->
                          <div
                            :ref="(el) => accountSearch.setContainerRef(accountSearch.getRuleSearchKey(rule), el)"
                            class="relative account-search-container"
                          >
                            <UInput
                              v-model="searchKeywordMap[accountSearch.getRuleSearchKey(rule)]"
                              type="text"
                              :placeholder="t('admin.groups.modelRouting.searchAccountPlaceholder')"
                              @input="accountSearch.searchByRule(rule)"
                              @focus="accountSearch.onFocus(rule)"
                              class="w-full"
                            />
                            <!-- 搜索结果下拉框 -->
                            <Teleport
                              :to="accountSearch.teleportTargets[accountSearch.getRuleSearchKey(rule)] || 'body'"
                            >
                              <div
                                v-if="
                                  accountSearch.showDropdown[accountSearch.getRuleSearchKey(rule)] &&
                                  accountSearch.results[accountSearch.getRuleSearchKey(rule)]?.length > 0
                                "
                                :ref="(el) => accountSearch.setDropdownRef(accountSearch.getRuleSearchKey(rule), el)"
                                data-account-search-dropdown
                                class="fixed z-50 max-h-48 overflow-auto rounded-lg border border-default bg-default shadow-lg"
                                :style="accountSearch.dropdownStyles[accountSearch.getRuleSearchKey(rule)]"
                              >
                                <UButton
                                  v-for="account in accountSearch.results[accountSearch.getRuleSearchKey(rule)]"
                                  :key="account.id"
                                  @click="accountSearch.selectAccount(rule, account)"
                                  :class="{ 'opacity-50': rule.accounts.some((a) => a.id === account.id) }"
                                  :disabled="rule.accounts.some((a) => a.id === account.id)"
                                  color="neutral"
                                  variant="ghost"
                                  size="sm"
                                  block
                                  class="justify-start"
                                >
                                  <span>{{ account.name }}</span>
                                  <span class="ml-2 text-xs tabular-nums text-dimmed">#{{ account.id }}</span>
                                </UButton>
                              </div>
                            </Teleport>
                          </div>
                          <p class="text-xs text-dimmed mt-1">
                            {{ t("admin.groups.modelRouting.accountsHint") }}
                          </p>
                        </div>
                      </div>
                      <UButton
                        @click="emit('remove-routing-rule', rule)"
                        :title="t('admin.groups.modelRouting.removeRule')"
                        icon="i-lucide-trash-2"
                        color="error"
                        variant="ghost"
                        size="sm"
                        square
                        class="mt-5"
                      />
                    </div>
                  </div>
                </div>
                <!-- 添加规则按钮（仅在启用时显示） -->
                <UButton
                  v-if="formState.model_routing_enabled"
                  @click="emit('add-routing-rule')"
                  icon="i-lucide-plus"
                  color="primary"
                  variant="ghost"
                  size="sm"
                  class="mt-3"
                >{{ t("admin.groups.modelRouting.addRule") }}</UButton>
              </div>
              <!-- MCP XML 协议注入（仅 antigravity 平台） -->
              <div v-if="formState.platform === 'antigravity'">
                <UFormField
                  :description="
                    formState.mcp_xml_inject
                      ? t('admin.groups.mcpXml.enabled')
                      : t('admin.groups.mcpXml.disabled')
                  "
                  class="flex items-center justify-between gap-4"
                  :ui="{ container: 'mt-0 shrink-0' }"
                >
                  <template #label>
                    <span class="inline-flex items-center gap-1">
                      {{ t("admin.groups.mcpXml.title") }}
                      <GroupFieldHelp
                        :label="t('admin.groups.mcpXml.title')"
                        :text="t('admin.groups.mcpXml.tooltip')"
                      />
                    </span>
                  </template>
                  <Toggle v-model="formState.mcp_xml_inject" />
                </UFormField>
              </div>
            </div>
          </template>
        </UCollapsible>
      </template>
    </form>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton @click="emit('close')" color="neutral" variant="subtle">{{
          t("common.cancel")
        }}</UButton>
        <UButton
          type="submit"
          :form="formId"
          :disabled="submitting"
          :loading="submitting"
          data-tour="group-form-submit"
        >
          {{
            submitting
              ? mode === "create"
                ? t("admin.groups.creating")
                : t("admin.groups.updating")
              : mode === "create"
                ? t("common.create")
                : t("common.update")
          }}
        </UButton>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import BaseDialog from "@/components/common/BaseDialog.vue";
import Select from "@/components/common/Select.vue";
import Toggle from "@/components/common/Toggle.vue";
import TimeWheelPicker from "@/components/common/TimeWheelPicker.vue";
import Icon from "@/components/icons/Icon.vue";
import MiniMaxH3PricingFields from "@/components/group/MiniMaxH3PricingFields.vue";
import ReasoningEffortPolicyFields from "@/components/admin/group/ReasoningEffortPolicyFields.vue";
import CodexManifestAccountsField from "@/components/admin/group/CodexManifestAccountsField.vue";
import GroupFieldHelp from "@/components/admin/group/GroupFieldHelp.vue";
import OpenAITierMultiplierFields from "@/components/admin/group/OpenAITierMultiplierFields.vue";
import PricingEntryCard from "@/components/admin/channel/PricingEntryCard.vue";
import {
  createDefaultTimePricingForm,
  createDefaultVideoPricingForm,
  type PricingFormEntry,
} from "@/components/admin/channel/types";
import type { AdminGroup, CodexModelsManifestConfig } from "@/types";
import {
  invertModelAllowlistSelection,
  selectAllModelAllowlistItems,
  type ModelAllowlistState,
} from "@/views/admin/groupModelAllowlist";
import {
  getDefaultImagePreviewPrice,
  getDefaultVideoPreviewPrice,
  getImagePricePlaceholder,
  getVideoPricePlaceholder,
  imagePricingI18nKey,
  supportsImagePricingPlatform,
  supportsVideoPricingPlatform,
  videoPricingI18nKey,
} from "@/views/admin/groupsImagePricing";
import {
  supportsMessagesDispatchPlatform,
  type MessagesDispatchMappingRow,
} from "@/views/admin/groupsMessagesDispatch";
import { supportsGroupOpenAIFast } from "@/views/admin/groupsOpenAIFast";
import { isProfitControlPlatform } from "@/views/admin/groupsProfitControl";
import { supportsReasoningEffortPolicyPlatform } from "@/views/admin/groupsReasoningEffort";
import {
  grokVideoPriceResolutions,
  videoModelPriceFamilyRows,
} from "@/views/admin/groupsVideoModelPricing";
import {
  DEEPSEEK_TOOL_SPECS,
  computeDeepSeekToolPreviews,
  formatDeepSeekToolAmount,
  type DeepSeekToolPreviewItem,
} from "@/utils/deepseekTools";
import type {
  GroupAccountSearchBridge,
  GroupFormDialogExpose,
  GroupFormState,
  GroupModelRoutingRule,
} from "./types";

interface SelectOptionLike {
  value: any;
  label: string;
  [key: string]: any;
}

const props = defineProps<{
  mode: "create" | "edit";
  show: boolean;
  submitting: boolean;
  isSimpleMode: boolean;
  subsiteEnabled?: boolean;
  form: GroupFormState;
  editingGroup?: AdminGroup | null;
  platformOptions: SelectOptionLike[];
  editStatusOptions?: SelectOptionLike[];
  subscriptionTypeOptions: SelectOptionLike[];
  dailyResetModeOptions: SelectOptionLike[];
  copyAccountsGroupOptions: Array<{ value: number; label: string }>;
  fallbackGroupOptions: Array<{ value: number | null; label: string }>;
  invalidRequestFallbackOptions: Array<{ value: number | null; label: string }>;
  modelAllowlistState: ModelAllowlistState;
  modelAllowlistLoading: boolean;
  modelAllowlistSelectedCount: number;
  allowlistCustomErrorKey: string | null;
  modelRoutingRules: GroupModelRoutingRule[];
  accountSearch: GroupAccountSearchBridge;
  getMessagesDispatchRowKey: (row: MessagesDispatchMappingRow) => string;
  codexManifestConfig?: CodexModelsManifestConfig;
  codexManifestAccountNames?: Record<number, string>;
}>();

const advancedOpenModel = defineModel<boolean>("advancedOpen", { required: true });
const allowlistCustomEntryModel = defineModel<string>("allowlistCustomEntry", { required: true });

const emit = defineEmits<{
  close: [];
  submit: [];
  "move-allowlist-item": [fromIndex: number, toIndex: number];
  "submit-allowlist-custom": [];
  "toggle-scope": [scope: string];
  "add-messages-dispatch-mapping": [];
  "remove-messages-dispatch-mapping": [row: MessagesDispatchMappingRow];
  "update-redact-upstream-errors": [value: boolean];
  "toggle-live": [];
  "add-routing-rule": [];
  "remove-routing-rule": [rule: GroupModelRoutingRule];
  "update:codexManifestConfig": [value: CodexModelsManifestConfig];
}>();

const { t } = useI18n();

const formState = computed(() => props.form);
const allowlistState = computed(() => props.modelAllowlistState);
const searchKeywordMap = computed(() => props.accountSearch.keyword);
const formId = computed(() => (props.mode === "create" ? "create-group-form" : "edit-group-form"));

const handlePlatformChange = () => {
  if (props.mode === "create") {
    formState.value.copy_accounts_from_group_ids = [];
  }
};

type ValidatableFieldExpose = {
  validate: () => boolean;
  resetValidation?: () => void;
};

const reasoningEffortPolicyRef = ref<ValidatableFieldExpose | null>(null);
const codexManifestRef = ref<ValidatableFieldExpose | null>(null);

defineExpose<GroupFormDialogExpose>({
  validateReasoningEffortPolicy: () => reasoningEffortPolicyRef.value?.validate() ?? true,
  resetReasoningEffortPolicyValidation: () => {
    reasoningEffortPolicyRef.value?.resetValidation?.();
  },
  validateCodexManifest: () => codexManifestRef.value?.validate() ?? true,
  resetCodexManifestValidation: () => {
    codexManifestRef.value?.resetValidation?.();
  },
});

const supportsLivePlatform = (platform: string): boolean =>
  platform === "openai" || platform === "composite";

const emptyGroupPricing = (): PricingFormEntry => ({
  models: [],
  billing_mode: "token",
  pricing_currency: "USD",
  cny_exchange_rate: null,
  input_price: null,
  output_price: null,
  cache_write_price: null,
  cache_write_1h_price: null,
  cache_write_12h_price: null,
  cache_read_price: null,
  image_input_price: null,
  image_output_price: null,
  per_request_price: null,
  intervals: [],
  time_pricing: createDefaultTimePricingForm(),
  video_pricing: createDefaultVideoPricingForm(),
});

const addGroupPricing = () => {
  formState.value.model_pricing.push(emptyGroupPricing());
};

const imagePricingTiers = [
  { key: "image_price_1k", label: "1K" },
  { key: "image_price_2k", label: "2K" },
  { key: "image_price_4k", label: "4K" },
] as const;

const videoPricingTiers = [
  { key: "video_price_480p", label: "480p" },
  { key: "video_price_720p", label: "720p" },
  { key: "video_price_1080p", label: "1080p" },
] as const;

const normalizePreviewNumber = (value: number | string | null | undefined, fallback = 0) => {
  if (value === null || value === undefined || value === "") {
    return fallback;
  }
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : fallback;
};

const parsePreviewPrice = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === "") {
    return null;
  }
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : null;
};

const formatImagePricePreview = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === "") {
    return t("admin.groups.imagePricing.notConfigured");
  }
  const price = Number(value);
  if (!Number.isFinite(price) || price < 0) {
    return t("admin.groups.imagePricing.notConfigured");
  }
  return `$${price.toFixed(6).replace(/0+$/, "").replace(/\.$/, "")}`;
};

const formatVideoPricePreview = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === "") {
    return t("admin.groups.videoPricing.notConfigured");
  }
  const price = Number(value);
  if (!Number.isFinite(price) || price < 0) {
    return t("admin.groups.videoPricing.notConfigured");
  }
  return `$${price.toFixed(6).replace(/0+$/, "").replace(/\.$/, "")}`;
};

const imageFinalPricePreview = computed(() => {
  const form = formState.value;
  const multiplier = form.image_rate_independent
    ? normalizePreviewNumber(form.image_rate_multiplier, 1)
    : normalizePreviewNumber(form.rate_multiplier, 1);
  return imagePricingTiers.map((tier) => {
    const basePrice =
      parsePreviewPrice(form[tier.key]) ??
      getDefaultImagePreviewPrice(form.platform, tier.key);
    return {
      label: tier.label,
      value:
        basePrice !== null
          ? formatImagePricePreview(basePrice * multiplier)
          : t("admin.groups.imagePricing.notConfigured"),
    };
  });
});

const videoFinalPricePreview = computed(() => {
  const form = formState.value;
  const multiplier = form.video_rate_independent
    ? normalizePreviewNumber(form.video_rate_multiplier, 1)
    : normalizePreviewNumber(form.rate_multiplier, 1);
  return videoPricingTiers.map((tier) => {
    const basePrice =
      parsePreviewPrice(form[tier.key]) ??
      getDefaultVideoPreviewPrice(form.platform, tier.key);
    return {
      label: tier.label,
      value:
        basePrice !== null
          ? formatVideoPricePreview(basePrice * multiplier)
          : t("admin.groups.videoPricing.notConfigured"),
    };
  });
});

const deepSeekToolShortLabels: Record<DeepSeekToolPreviewItem["model"], string> = {
  "deepseek-tools-search": "Search",
  "deepseek-tools-fetch": "Fetch",
  "deepseek-tools-ocr": "OCR",
  "deepseek-tools-tts": "TTS",
  "deepseek-tools-asr": "ASR",
};

const deepSeekToolPreview = computed(() => computeDeepSeekToolPreviews(formState.value));

const formatDeepSeekToolPreviewValue = (item: DeepSeekToolPreviewItem) => {
  if (item.isFree) {
    return t("admin.groups.explicitPricing.deepseekToolPreviewFree");
  }
  const unit = t(`modelPlaza.table.${DEEPSEEK_TOOL_SPECS[item.model].unitKey}`);
  return `${formatDeepSeekToolAmount(item.effectiveUnitPrice)} ${unit}`;
};

const DEFAULT_WEB_SEARCH_PRICE_PER_CALL = 0.01;
const webSearchFinalPricePreview = computed(() => {
  const basePrice =
    parsePreviewPrice(formState.value.web_search_price_per_call) ??
    DEFAULT_WEB_SEARCH_PRICE_PER_CALL;
  const multiplier = normalizePreviewNumber(formState.value.rate_multiplier, 1);
  return formatImagePricePreview(basePrice * multiplier);
});

const DEFAULT_GROK_MODERATION_REFUSAL_PRICE = 0.1;
const grokModerationRefusalPreview = computed(() => {
  const raw = formState.value.grok_moderation_refusal_price;
  if (raw === null || raw === undefined || String(raw).trim() === "") {
    return formatImagePricePreview(DEFAULT_GROK_MODERATION_REFUSAL_PRICE);
  }
  const price = Number(raw);
  if (!Number.isFinite(price) || price <= 0) {
    return formatImagePricePreview(0);
  }
  return formatImagePricePreview(price);
});
</script>

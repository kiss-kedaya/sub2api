<template>
  <BaseDialog
    :show="show"
    :title="channel ? t('admin.channels.editChannel', 'Edit Channel') : t('admin.channels.createChannel', 'Create Channel')"
    width="extra-wide"
    @close="closeDialog"
  >
    <div class="channel-dialog-body">
      <!-- Tab bar: basic settings + one tab per enabled platform -->
      <UTabs
        :items="dialogTabs"
        :model-value="activeTab"
        :content="false"
        variant="link"
        size="sm"
        class="shrink-0"
        :ui="{ list: 'overflow-x-auto' }"
        @update:model-value="activeTab = String($event)"
      >
        <template #leading="{ item }">
          <PlatformIcon v-if="item.platform" :platform="item.platform" size="xs" />
        </template>
      </UTabs>

      <!-- Tab Content -->
      <UForm id="channel-form" class="flex-1 overflow-y-auto pt-5" novalidate @submit="handleSubmit">
        <!-- Basic Settings Tab -->
        <div v-show="activeTab === 'basic'" class="space-y-5">
          <UFormField :label="t('admin.channels.form.name', 'Name')" required>
            <UInput
              ref="nameInputRef"
              v-model="form.name"
              type="text"
              class="w-full"
              :placeholder="t('admin.channels.form.namePlaceholder', 'Enter channel name')"
            />
          </UFormField>

          <UFormField :label="t('admin.channels.form.description', 'Description')">
            <UTextarea
              v-model="form.description"
              :rows="2"
              autoresize
              class="w-full"
              :placeholder="t('admin.channels.form.descriptionPlaceholder', 'Optional description')"
            />
          </UFormField>

          <UFormField v-if="channel" :label="t('admin.channels.form.status', 'Status')">
            <Select v-model="form.status" :options="statusEditOptions" />
          </UFormField>

          <div class="space-y-2.5">
            <div class="flex items-center gap-1">
              <UCheckbox
                v-model="form.restrict_models"
                data-testid="channel-restrict-models-checkbox"
                :label="t('admin.channels.form.restrictModels', 'Restrict Models')"
              />
              <HelpTooltip
                trigger="auto"
                :content="t('admin.channels.form.restrictModelsHint', 'When enabled, only models in the pricing list are allowed. Others will be rejected.')"
                :aria-label="t('admin.channels.form.restrictModels', 'Restrict Models')"
              />
            </div>

            <div
              v-if="showRestrictModelsWarning"
              data-testid="channel-restrict-models-warning"
              class="flex flex-col gap-2 rounded-xl border border-warning/40 bg-warning/10 px-3.5 py-2.5 text-xs text-default sm:flex-row sm:items-center sm:justify-between"
            >
              <div class="flex min-w-0 items-start gap-2">
                <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" />
                <p class="leading-relaxed">
                  {{ restrictModelsWarningMessage }}
                </p>
              </div>
              <div class="flex shrink-0 flex-wrap items-center gap-1.5">
                <UButton
                  v-if="restrictEmptyBlockedSections.length > 0"
                  size="xs"
                  color="warning"
                  variant="subtle"
                  class="rounded-xl"
                  data-testid="channel-goto-empty-pricing-tab-btn"
                  :label="t('admin.channels.form.gotoPlatformPricingAction')"
                  @click="() => { activeTab = restrictEmptyBlockedSections[0].platform }"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  class="rounded-xl"
                  data-testid="channel-disable-restrict-models-btn"
                  :label="t('admin.channels.form.disableRestrictModelsAction')"
                  @click="() => { form.restrict_models = false }"
                />
              </div>
            </div>

            <div
              v-if="showRestrictModelsDomesticInfo"
              data-testid="channel-restrict-models-domestic-info"
              class="flex items-start gap-2 rounded-xl border border-primary/25 bg-primary/5 px-3.5 py-2.5 text-xs text-default"
            >
              <UIcon name="i-kubai-info" class="mt-0.5 size-4 shrink-0 text-primary" />
              <p class="leading-relaxed">
                {{ restrictModelsDomesticInfoMessage }}
              </p>
            </div>
          </div>

          <div v-if="allowPlatformFeatureToggles" class="flex items-center gap-1">
            <UCheckbox
              v-model="form.expose_response_model"
              data-testid="channel-expose-response-model"
              :label="t('admin.channels.form.exposeResponseModel', 'Show Actual Model to Users')"
            />
            <HelpTooltip
              trigger="auto"
              :content="t('admin.channels.form.exposeResponseModelHint')"
              :aria-label="t('admin.channels.form.exposeResponseModel', 'Show Actual Model to Users')"
            />
          </div>

          <HintFormField
            :label="t('admin.channels.form.billingModelSource', 'Billing Basis')"
            :hint="t('admin.channels.form.billingModelSourceHint', 'Controls which model name is used for pricing lookup')"
          >
            <Select v-model="form.billing_model_source" :options="billingModelSourceOptions" />
          </HintFormField>

          <UFormField :label="t('admin.channels.form.platformConfig')">
            <div class="flex flex-wrap gap-x-5 gap-y-2.5 pt-1">
              <UCheckbox
                v-for="p in platformOrder"
                :key="p"
                :model-value="activePlatforms.includes(p)"
                @update:model-value="togglePlatform(p)"
              >
                <template #label>
                  <span class="inline-flex items-center gap-1.5">
                    <PlatformIcon :platform="p" size="xs" />
                    {{ t('admin.groups.platforms.' + p, p) }}
                  </span>
                </template>
              </UCheckbox>
            </div>
          </UFormField>

          <!-- Domestic Model Default Pricing (opt-in CNY + official peak/valley) -->
          <div
            class="space-y-3 rounded-xl border border-default bg-elevated/40 p-4"
            data-testid="channel-domestic-defaults-card"
          >
            <h4 class="inline-flex items-center text-sm font-medium text-highlighted">
              <span>{{ t('admin.channels.form.domesticDefaultsTitle') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.channels.form.domesticDefaultsDesc')" :aria-label="t('admin.channels.form.domesticDefaultsTitle')" />
            </h4>

            <HintFormField
              :label="t('admin.channels.form.domesticDefaultPricingEnabled')"
              :hint="t('admin.channels.form.domesticDefaultPricingEnabledHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch
                v-model="form.domestic_default_pricing_enabled"
                data-testid="channel-domestic-default-pricing-toggle"
                @update:model-value="onDomesticDefaultPricingToggle"
              />
            </HintFormField>

            <HintFormField
              :label="t('admin.channels.form.domesticOfficialPeakEnabled')"
              :hint="t('admin.channels.form.domesticOfficialPeakEnabledHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch
                v-model="form.domestic_official_peak_enabled"
                data-testid="channel-domestic-official-peak-toggle"
                @update:model-value="onDomesticOfficialPeakToggle"
              />
            </HintFormField>

            <HintFormField
              v-if="showDomesticExchangeRateInput"
              :label="t('admin.channels.form.domesticCnyExchangeRate')"
              :hint="domesticCnyExchangeRateHint"
              class="max-w-sm"
            >
              <UInput
                v-model="form.domestic_cny_exchange_rate"
                type="number"
                step="any"
                min="0.0001"
                class="w-full"
                data-testid="channel-domestic-cny-rate-input"
                :placeholder="domesticCnyExchangeRatePlaceholder"
                @update:model-value="domesticRateTouched = true"
                @input="domesticRateTouched = true"
              />
            </HintFormField>
          </div>

          <!-- Auto-sync new models discovered in bound groups into channel pricing (opt-in) -->
          <div
            class="rounded-xl border border-default bg-elevated/40 p-4"
            data-testid="channel-auto-sync-pricing-card"
          >
            <HintFormField
              :label="t('admin.channels.form.autoSyncGroupModelsPricing')"
              :hint="t('admin.channels.form.autoSyncGroupModelsPricingHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch
                v-model="form.auto_sync_group_models_pricing"
                data-testid="channel-auto-sync-group-models-pricing-toggle"
              />
            </HintFormField>
          </div>

          <template v-if="allowAccountStatsRules">
            <USeparator />

            <!-- Apply Pricing to Account Stats (toggle only in basic settings) -->
            <HintFormField
              :label="t('admin.channels.form.applyPricingToAccountStats')"
              :hint="t('admin.channels.form.applyPricingToAccountStatsDesc')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch v-model="form.apply_pricing_to_account_stats" />
            </HintFormField>
          </template>
        </div>

        <!-- Platform Tab Content -->
        <div
          v-for="(section, sIdx) in form.platforms"
          :key="'tab-' + section.platform"
          v-show="section.enabled && activeTab === section.platform"
          class="space-y-4"
        >
          <!-- Groups -->
          <UFormField
            :label="t('admin.channels.form.groups', 'Associated Groups')"
            :hint="section.group_ids.length > 0 ? t('admin.channels.form.selectedCount', { count: section.group_ids.length }) : undefined"
            required
          >
            <div class="max-h-40 overflow-auto rounded-md bg-elevated/50 p-2.5 ring ring-inset ring-default">
              <p v-if="groupsLoading" class="py-1 text-center text-xs text-muted">
                {{ t('common.loading', 'Loading...') }}
              </p>
              <p v-else-if="getGroupsForPlatform(section.platform).length === 0" class="py-1 text-center text-xs text-muted">
                {{ t('admin.channels.form.noGroupsAvailable', 'No groups available') }}
              </p>
              <div v-else class="flex flex-wrap gap-x-4 gap-y-2">
                <UCheckbox
                  v-for="group in getGroupsForPlatform(section.platform)"
                  :key="group.id"
                  size="sm"
                  :model-value="section.group_ids.includes(group.id)"
                  :disabled="isGroupInOtherChannel(group.id, section.platform)"
                  @update:model-value="toggleGroupInSection(sIdx, group.id)"
                >
                  <template #label>
                    <span class="inline-flex items-center gap-1.5">
                      <span class="font-medium">{{ group.name }}</span>
                      <UBadge :label="`${group.rate_multiplier}x`" color="neutral" variant="subtle" size="sm" />
                      <span class="text-xs text-dimmed">{{ group.account_count || 0 }}</span>
                      <span
                        v-if="isGroupInOtherChannel(group.id, section.platform)"
                        class="text-xs text-dimmed"
                      >{{ getGroupInOtherChannelLabel(group.id) }}</span>
                    </span>
                  </template>
                </UCheckbox>
              </div>
            </div>
          </UFormField>

          <template v-if="allowPlatformFeatureToggles">
            <!-- Web Search Emulation (Anthropic only, hidden when global disabled) -->
            <HintFormField
              v-if="section.platform === 'anthropic' && webSearchGlobalEnabled"
              :label="t('admin.channels.form.webSearchEmulation')"
              :hint="t('admin.channels.form.webSearchEmulationHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch v-model="section.web_search_emulation" />
            </HintFormField>

            <!-- Codex Image Generation Bridge (OpenAI only) -->
            <HintFormField
              v-if="section.platform === 'openai'"
              :label="t('admin.channels.form.codexImageGenerationBridge')"
              :hint="t('admin.channels.form.codexImageGenerationBridgeHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch v-model="section.codex_image_generation_bridge" />
            </HintFormField>

            <!-- Bedrock CC Compatibility (Anthropic only) -->
            <HintFormField
              v-if="section.platform === 'anthropic'"
              :label="t('admin.channels.form.bedrockCCCompat')"
              :hint="t('admin.channels.form.bedrockCCCompatHint')"
              orientation="horizontal"
              :ui="toggleFieldUi"
            >
              <USwitch v-model="section.bedrock_cc_compat" />
            </HintFormField>
          </template>

          <USeparator />

          <!-- Model Mapping -->
          <section class="space-y-2">
            <div class="flex items-center justify-between">
              <h4 class="text-sm font-medium text-highlighted">{{ t('admin.channels.form.modelMapping', 'Model Mapping') }}</h4>
              <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('common.add', 'Add')" @click="addMappingEntry(sIdx)" />
            </div>
            <p v-if="Object.keys(section.model_mapping).length === 0" class="text-xs text-muted">
              {{ t('admin.channels.form.noMappingRules', 'No mapping rules. Click "Add" to create one.') }}
            </p>
            <div v-else class="space-y-2">
              <div
                v-for="(_, srcModel) in section.model_mapping"
                :key="srcModel"
                class="flex items-center gap-2"
              >
                <UInput
                  :model-value="srcModel"
                  type="text"
                  size="sm"
                  class="flex-1"
                  :placeholder="t('admin.channels.form.mappingSource', 'Source model')"
                  @change="renameMappingKey(sIdx, srcModel, ($event.target as HTMLInputElement).value)"
                />
                <UIcon name="i-kubai-arrow-right" class="size-4 shrink-0 text-dimmed" />
                <UInput
                  :model-value="section.model_mapping[srcModel]"
                  type="text"
                  size="sm"
                  class="flex-1"
                  :placeholder="t('admin.channels.form.mappingTarget', 'Target model')"
                  @input="section.model_mapping[srcModel] = ($event.target as HTMLInputElement).value"
                />
                <UButton
                  icon="i-kubai-trash"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  :aria-label="t('common.delete', 'Delete')"
                  :title="t('common.delete', 'Delete')"
                  @click="removeMappingEntry(sIdx, srcModel)"
                />
              </div>
            </div>
          </section>

          <!-- Model Pricing -->
          <section class="space-y-2">
            <div class="flex items-center justify-between gap-2">
              <h4 class="text-sm font-medium text-highlighted">{{ t('admin.channels.form.modelPricing', 'Model Pricing') }}</h4>
              <div class="flex flex-wrap items-center gap-1">
                <UButton
                  v-if="adapter.getDomesticPricingBatch"
                  icon="i-kubai-sparkles"
                  color="primary"
                  variant="soft"
                  size="xs"
                  class="rounded-xl"
                  data-testid="fill-domestic-cny-pricing-btn"
                  :loading="fillingDomesticPricingSectionUids.has(section._uid)"
                  :disabled="submitting || fillingDomesticPricingSectionUids.has(section._uid)"
                  :label="fillingDomesticPricingSectionUids.has(section._uid) ? t('admin.channels.form.fillingDomesticOfficialPricing') : t('admin.channels.form.fillDomesticOfficialPricing')"
                  @click="fillDomesticOfficialPricing(section._uid)"
                />
                <UButton
                  v-if="adapter.syncUpstreamTimePricing"
                  icon="i-kubai-clock"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  data-testid="sync-upstream-time-pricing-btn"
                  :loading="syncingTimePricingSectionUids.has(section._uid)"
                  :disabled="submitting || syncingTimePricingSectionUids.has(section._uid)"
                  :label="syncingTimePricingSectionUids.has(section._uid) ? t('admin.channels.form.syncingUpstreamTimePricing') : t('admin.channels.form.syncUpstreamTimePricing')"
                  @click="syncUpstreamTimePricing(section._uid)"
                />
                <UButton
                  icon="i-kubai-rotate-cw"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  :loading="syncingSectionUids.has(section._uid)"
                  :disabled="syncingSectionUids.has(section._uid)"
                  :label="syncingSectionUids.has(section._uid) ? t('admin.channels.form.syncingModels') : t('admin.channels.form.syncLatestModels')"
                  @click="syncLatestModels(section._uid)"
                />
                <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('common.add', 'Add')" @click="addPricingEntry(sIdx)" />
              </div>
            </div>
            <div
              v-if="section.model_pricing.length === 0"
              data-testid="channel-pricing-empty-card"
              class="space-y-2.5 rounded-xl border p-3.5 text-xs"
              :class="
                isSectionCoveredByDomesticDefault(section)
                  ? 'border-primary/25 bg-primary/5'
                  : form.restrict_models
                    ? 'border-warning/40 bg-warning/10'
                    : 'border-dashed border-default bg-elevated/30'
              "
            >
              <template v-if="isSectionCoveredByDomesticDefault(section)">
                <div class="flex items-start gap-2">
                  <UIcon name="i-kubai-sparkles" class="mt-0.5 size-4 shrink-0 text-primary" />
                  <div class="min-w-0 space-y-1">
                    <p class="font-medium text-highlighted">
                      {{ t('admin.channels.form.domesticDefaultPricingActiveTitle') }}
                    </p>
                    <p class="leading-relaxed text-muted">
                      {{ domesticDefaultPricingActiveDesc }}
                    </p>
                  </div>
                </div>
                <div class="flex flex-wrap items-center gap-2 pl-6">
                  <UButton
                    v-if="adapter.getDomesticPricingBatch"
                    icon="i-kubai-sparkles"
                    color="primary"
                    variant="soft"
                    size="xs"
                    class="rounded-xl"
                    data-testid="empty-fill-domestic-pricing-btn"
                    :loading="fillingDomesticPricingSectionUids.has(section._uid)"
                    :disabled="submitting || section.group_ids.length === 0 || fillingDomesticPricingSectionUids.has(section._uid)"
                    :label="fillingDomesticPricingSectionUids.has(section._uid) ? t('admin.channels.form.fillingDomesticOfficialPricing') : t('admin.channels.form.fillDomesticOfficialPricing')"
                    @click="() => fillDomesticOfficialPricing(section._uid)"
                  />
                  <UButton
                    icon="i-kubai-plus"
                    color="neutral"
                    variant="outline"
                    size="xs"
                    class="rounded-xl"
                    :label="t('admin.channels.form.addPricingRule')"
                    @click="() => addPricingEntry(sIdx)"
                  />
                  <span v-if="adapter.getDomesticPricingBatch && section.group_ids.length === 0" class="text-muted">
                    {{ t('admin.channels.form.selectGroupFirstHint') }}
                  </span>
                </div>
              </template>

              <template v-else-if="form.restrict_models">
                <div class="flex items-start gap-2">
                  <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" />
                  <div class="min-w-0 space-y-1">
                    <p class="font-medium text-highlighted">
                      {{ t('admin.channels.form.restrictEmptyPricingCardTitle') }}
                    </p>
                    <p class="leading-relaxed text-muted">
                      {{ t('admin.channels.form.restrictEmptyPricingCardDesc') }}
                    </p>
                  </div>
                </div>
                <div class="flex flex-wrap items-center gap-2 pl-6">
                  <UButton
                    v-if="adapter.getDomesticPricingBatch"
                    icon="i-kubai-sparkles"
                    color="primary"
                    variant="soft"
                    size="xs"
                    class="rounded-xl"
                    data-testid="empty-fill-domestic-pricing-btn"
                    :loading="fillingDomesticPricingSectionUids.has(section._uid)"
                    :disabled="submitting || section.group_ids.length === 0 || fillingDomesticPricingSectionUids.has(section._uid)"
                    :label="fillingDomesticPricingSectionUids.has(section._uid) ? t('admin.channels.form.fillingDomesticOfficialPricing') : t('admin.channels.form.fillDomesticOfficialPricing')"
                    @click="() => fillDomesticOfficialPricing(section._uid)"
                  />
                  <UButton
                    icon="i-kubai-plus"
                    color="neutral"
                    variant="outline"
                    size="xs"
                    class="rounded-xl"
                    :label="t('admin.channels.form.addPricingRule')"
                    @click="() => addPricingEntry(sIdx)"
                  />
                  <UButton
                    color="neutral"
                    variant="ghost"
                    size="xs"
                    class="rounded-xl"
                    data-testid="empty-disable-restrict-models-btn"
                    :label="t('admin.channels.form.disableRestrictModelsAction')"
                    @click="() => { form.restrict_models = false }"
                  />
                </div>
              </template>

              <template v-else>
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <p class="text-muted">
                    {{ t('admin.channels.form.noPricingRules', 'No pricing rules yet. Click "Add" to create one.') }}
                  </p>
                  <div class="flex flex-wrap items-center gap-1.5">
                    <UButton
                      v-if="adapter.getDomesticPricingBatch && section.group_ids.length > 0"
                      icon="i-kubai-sparkles"
                      color="primary"
                      variant="soft"
                      size="xs"
                      class="rounded-xl"
                      data-testid="empty-fill-domestic-pricing-btn"
                      :loading="fillingDomesticPricingSectionUids.has(section._uid)"
                      :disabled="submitting || fillingDomesticPricingSectionUids.has(section._uid)"
                      :label="fillingDomesticPricingSectionUids.has(section._uid) ? t('admin.channels.form.fillingDomesticOfficialPricing') : t('admin.channels.form.fillDomesticOfficialPricing')"
                      @click="() => fillDomesticOfficialPricing(section._uid)"
                    />
                    <UButton
                      icon="i-kubai-plus"
                      color="neutral"
                      variant="outline"
                      size="xs"
                      class="rounded-xl"
                      :label="t('admin.channels.form.addPricingRule')"
                      @click="() => addPricingEntry(sIdx)"
                    />
                  </div>
                </div>
              </template>
            </div>
            <div v-else class="space-y-2">
              <PricingEntryCard
                v-for="entry in section.model_pricing"
                :key="entry._uid"
                :entry="entry"
                :platform="section.platform"
                :channel-cny-exchange-rate="effectivePricingCardChannelRate"
                :fetch-model-default-pricing="adapter.getModelDefaultPricing"
                enable-time-pricing
                :enable-official-peak-auto-fill="form.domestic_official_peak_enabled"
                enable-tier-multipliers
                @update="updatePricingEntry(section._uid, entry._uid!, $event)"
                @remove="removePricingEntry(section._uid, entry._uid!)"
              />
            </div>
          </section>

          <template v-if="allowAccountStatsRules">
            <USeparator />

            <!-- Account Stats Pricing Rules (per-platform, always visible) -->
            <section class="space-y-3">
              <div class="flex items-center justify-between">
                <h4 class="text-sm font-medium text-highlighted">
                  {{ t('admin.channels.form.accountStatsPricingRules') }}
                </h4>
                <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('admin.channels.form.addRule')" @click="addAccountStatsRule(sIdx)" />
              </div>

              <!-- Filter rules for this platform's groups -->
              <p
                v-if="section.account_stats_pricing_rules.length === 0"
                data-testid="account-stats-no-rules-hint"
                class="text-xs text-muted"
              >
                {{
                  form.apply_pricing_to_account_stats
                    ? t('admin.channels.form.noRulesConfigured')
                    : t('admin.channels.form.noRulesConfiguredFallback')
                }}
              </p>

              <div
                v-for="rule in section.account_stats_pricing_rules"
                :key="rule._uid"
                class="space-y-4 rounded-lg p-4 ring ring-inset ring-default"
              >
                <div class="flex items-center justify-between gap-2">
                  <UInput
                    v-model="rule.name"
                    variant="none"
                    class="min-w-0 flex-1"
                    :ui="{ base: 'px-0 text-sm font-medium text-highlighted' }"
                    :placeholder="t('admin.channels.form.ruleName')"
                  />
                  <UButton
                    icon="i-kubai-trash"
                    color="error"
                    variant="ghost"
                    size="xs"
                    :label="t('common.delete')"
                    @click="removeAccountStatsRule(section._uid, rule._uid)"
                  />
                </div>

                <UFormField :label="t('admin.channels.form.ruleGroups')" size="sm" :ui="ruleFieldUi">
                  <div class="flex flex-wrap gap-x-4 gap-y-2 pt-0.5">
                    <UCheckbox
                      v-for="gid in section.group_ids"
                      :key="gid"
                      size="sm"
                      :label="getGroupNameById(gid)"
                      :model-value="rule.group_ids.includes(gid)"
                      @update:model-value="rule.group_ids.includes(gid) ? rule.group_ids.splice(rule.group_ids.indexOf(gid), 1) : rule.group_ids.push(gid)"
                    />
                  </div>
                  <p v-if="section.group_ids.length === 0" class="text-xs text-muted">
                    {{ t('admin.channels.form.noGroupsInChannel') }}
                  </p>
                </UFormField>

                <HintFormField
                  :label="t('admin.channels.form.ruleAccounts')"
                  :hint="t('admin.channels.form.ruleAccountsHint')"
                  size="sm"
                  :ui="ruleFieldUi"
                >
                  <!-- Selected account chips -->
                  <div v-if="rule.account_ids.length > 0" class="mb-1.5 flex flex-wrap gap-1">
                    <UBadge
                      v-for="accountId in rule.account_ids"
                      :key="accountId"
                      color="neutral"
                      variant="subtle"
                      class="gap-0.5 pe-0.5"
                    >
                      {{ getRuleAccountLabel(accountId) }}
                      <UButton
                        icon="i-kubai-x"
                        color="neutral"
                        variant="link"
                        size="xs"
                        class="p-0.5"
                        :ui="{ leadingIcon: 'size-3' }"
                        :aria-label="t('common.remove')"
                        @click="removeRuleAccount(rule, accountId)"
                      />
                    </UBadge>
                  </div>
                  <!-- Account search input -->
                  <div
                    :ref="(el) => setRuleAccountContainerRef(ruleAccountKey(section.platform, rule._uid), el)"
                    class="relative rule-account-search-container"
                  >
                    <UInput
                      :model-value="ruleAccountSearchKeyword[ruleAccountKey(section.platform, rule._uid)]"
                      icon="i-kubai-search"
                      type="text"
                      size="sm"
                      class="w-full"
                      :placeholder="t('admin.channels.form.searchAccountPlaceholder')"
                      @update:model-value="updateRuleAccountSearch(section.platform, rule._uid, $event)"
                      @focus="onRuleAccountSearchFocus(section.platform, rule._uid)"
                    />
                    <!-- Search results dropdown -->
                    <Teleport :to="ruleAccountTeleportTargets[ruleAccountKey(section.platform, rule._uid)] || 'body'">
                      <div
                        v-if="showRuleAccountDropdown[ruleAccountKey(section.platform, rule._uid)] && (ruleAccountSearchResults[ruleAccountKey(section.platform, rule._uid)]?.length ?? 0) > 0"
                        :ref="(el) => setRuleAccountDropdownRef(ruleAccountKey(section.platform, rule._uid), el)"
                        data-rule-account-dropdown
                        class="fixed z-50 max-h-48 overflow-auto rounded-md bg-default p-1 shadow-lg ring ring-default"
                        :style="ruleAccountDropdownStyles[ruleAccountKey(section.platform, rule._uid)]"
                      >
                        <UButton
                          v-for="account in ruleAccountSearchResults[ruleAccountKey(section.platform, rule._uid)]"
                          :key="account.id"
                          color="neutral"
                          variant="ghost"
                          size="sm"
                          block
                          class="justify-start"
                          :disabled="rule.account_ids.includes(account.id)"
                          @click="selectRuleAccount(rule, account, section.platform, rule._uid)"
                        >
                          <span>{{ account.name }}</span>
                          <span class="text-xs tabular-nums text-dimmed">#{{ account.id }}</span>
                        </UButton>
                      </div>
                    </Teleport>
                  </div>
                </HintFormField>

                <div class="space-y-2">
                  <div class="flex items-center justify-between">
                    <span class="text-xs font-medium text-muted">{{ t('admin.channels.form.ruleModelPricing') }}</span>
                    <UButton icon="i-kubai-plus" color="neutral" variant="ghost" size="xs" :label="t('common.add')" @click="addRulePricingEntry(section._uid, rule._uid)" />
                  </div>
                  <p v-if="rule.pricing.length === 0" class="text-xs text-muted">
                    {{ t('admin.channels.form.noPricingRules') }}
                  </p>
                  <div v-else class="space-y-2">
                    <!-- Account-stats override pricing does not persist time_pricing, CNY currency,
                         or video_pricing in DB (backend validateAccountStatsPricingRules rejects them);
                         keep all three explicitly disabled here. -->
                    <PricingEntryCard
                      v-for="entry in rule.pricing"
                      :key="entry._uid"
                      :entry="entry"
                      :platform="section.platform"
                      :enable-time-pricing="false"
                      :enable-currency-pricing="false"
                      :enable-video-pricing="false"
                      :fetch-model-default-pricing="adapter.getModelDefaultPricing"
                      @update="updateRulePricingEntry(section._uid, rule._uid, entry._uid!, $event)"
                      @remove="removeRulePricingEntry(section._uid, rule._uid, entry._uid!)"
                    />
                  </div>
                </div>
              </div>
            </section>
          </template>
        </div>
      </UForm>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton
          color="neutral"
          variant="subtle"
          :label="t('common.cancel', 'Cancel')"
          @click="closeDialog"
        />
        <UButton
          type="submit"
          form="channel-form"
          :disabled="submitting || readOnly || groupsLoading || !groupsReady"
          :loading="submitting || groupsLoading || !groupsReady"
          :label="submitting
            ? t('common.submitting', 'Submitting...')
            : channel
              ? t('common.update', 'Update')
              : t('common.create', 'Create')"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TabsItem } from '@nuxt/ui'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useKeyedDebouncedSearch } from '@/composables/useKeyedDebouncedSearch'
import type {
  AccountStatsPricingRule,
  Channel,
  ChannelModelPricing,
  ChannelTimePricing,
  CreateChannelRequest,
  PricingCurrency,
  UpdateChannelRequest,
} from '@/api/admin/channels'
import type { GroupPlatform } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import PricingEntryCard from '@/components/admin/channel/PricingEntryCard.vue'
import type { PricingFormEntry } from '@/components/admin/channel/types'
import {
  apiIntervalsToForm,
  apiTimePricingToForm,
  apiVideoPricingToForm,
  createDefaultTimePricingForm,
  createDefaultVideoPricingForm,
  DEFAULT_DOMESTIC_CNY_EXCHANGE_RATE,
  findModelConflict,
  formIntervalsToAPI,
  formTimePricingToAPI,
  formVideoPricingToAPI,
  isDomesticChannelPlatform,
  isValidPositiveMultiplier,
  mTokToPerToken,
  NEW_DOMESTIC_CHANNEL_CNY_EXCHANGE_RATE,
  perTokenToMTok,
  toNullableNumber,
  validateIntervals,
  validateTimePricing,
  validateVideoPricing,
} from '@/components/admin/channel/types'
import type {
  ChannelAccountOption,
  ChannelGroupOption,
  ChannelsAdapter,
} from '@/components/admin/channel/channelAdapter'

const props = withDefaults(defineProps<{
  show: boolean
  channel: Channel | null
  adapter: ChannelsAdapter
  groups: ChannelGroupOption[]
  groupsLoading?: boolean
  groupsReady?: boolean
  groupsVersion?: number
  allChannelsForConflict: Channel[]
  webSearchGlobalEnabled?: boolean
  readOnly?: boolean
}>(), {
  groupsLoading: false,
  groupsReady: true,
  groupsVersion: 0,
  webSearchGlobalEnabled: false,
  readOnly: false,
})

const emit = defineEmits<{
  close: []
  saved: []
}>()

const { t } = useI18n()
const appStore = useAppStore()

const allowCompositeGroups = computed(() => props.adapter.allowCompositeGroups !== false)
const allowPlatformFeatureToggles = computed(() => props.adapter.allowPlatformFeatureToggles !== false)
const allowAccountStatsRules = computed(() => props.adapter.allowAccountStatsRules !== false)

function formatAdapterError(error: unknown, fallback: string): string {
  if (props.adapter.extractError) {
    return props.adapter.extractError(error, fallback)
  }
  return extractApiErrorMessage(error, fallback)
}

interface FormPricingRule {
  _uid: string
  name: string
  group_ids: number[]
  account_ids: number[]
  pricing: PricingFormEntry[]
}

interface PlatformSection {
  _uid: string
  platform: GroupPlatform
  enabled: boolean
  collapsed: boolean
  group_ids: number[]
  model_mapping: Record<string, string>
  model_pricing: PricingFormEntry[]
  web_search_emulation: boolean
  codex_image_generation_bridge: boolean
  bedrock_cc_compat: boolean
  account_stats_pricing_rules: FormPricingRule[]
}

let nextDraftUid = 0
function createDraftUid(prefix: string): string {
  return `${prefix}-${++nextDraftUid}`
}

function ruleAccountKey(platform: string, ruleUid: string): string {
  return `${platform}-${ruleUid}`
}

const toggleFieldUi = { root: 'items-center gap-6', description: 'text-xs', container: 'shrink-0' }
const ruleFieldUi = { label: 'text-muted', help: 'mt-1.5 text-xs' }

const statusEditOptions = computed(() => [
  { value: 'active', label: t('admin.channels.statusActive', 'Active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.channels.statusDisabled', 'Disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' },
])

const billingModelSourceOptions = computed(() => [
  { value: 'channel_mapped', label: t('admin.channels.form.billingModelSourceChannelMapped', 'Bill by channel-mapped model'), icon: 'i-kubai-git-branch' },
  { value: 'requested', label: t('admin.channels.form.billingModelSourceRequested', 'Bill by requested model'), icon: 'i-kubai-arrow-up-right' },
  { value: 'upstream', label: t('admin.channels.form.billingModelSourceUpstream', 'Bill by final upstream model'), icon: 'i-kubai-server' },
  { value: 'response_model', label: t('admin.channels.form.billingModelSourceResponse', 'Bill by upstream response model'), icon: 'i-kubai-arrow-down-left' },
])

const platformOrder: GroupPlatform[] = ['anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'kimi', 'zhipu', 'deepseek', 'minimax']
const compositePlatforms: GroupPlatform[] = ['anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'kimi', 'zhipu', 'deepseek', 'minimax']

const dialogSessionToken = ref(0)
const submittingSessionToken = ref<number | null>(null)
const submitting = computed(
  () => submittingSessionToken.value !== null && submittingSessionToken.value === dialogSessionToken.value,
)
const nameInputRef = ref<{ input?: HTMLInputElement; $el?: HTMLElement } | null>(null)
const activeTab = ref<string>('basic')

const form = reactive({
  name: '',
  description: '',
  status: 'active',
  restrict_models: false,
  expose_response_model: false,
  billing_model_source: 'channel_mapped' as string,
  platforms: [] as PlatformSection[],
  apply_pricing_to_account_stats: false,
  domestic_default_pricing_enabled: false,
  domestic_cny_exchange_rate: '',
  domestic_official_peak_enabled: false,
  auto_sync_group_models_pricing: false,
})

const domesticDefaultsTouched = ref(false)
const domesticRateTouched = ref(false)

function applyNewChannelDefaultDomesticRate() {
  if (!props.channel && !domesticRateTouched.value && form.domestic_cny_exchange_rate === '') {
    form.domestic_cny_exchange_rate = String(NEW_DOMESTIC_CHANNEL_CNY_EXCHANGE_RATE)
  }
}

function onDomesticDefaultPricingToggle(enabled: boolean) {
  domesticDefaultsTouched.value = true
  if (enabled) {
    applyNewChannelDefaultDomesticRate()
  }
}

function onDomesticOfficialPeakToggle(enabled: boolean) {
  domesticDefaultsTouched.value = true
  if (enabled) {
    applyNewChannelDefaultDomesticRate()
  }
}

const showDomesticExchangeRateInput = computed(() =>
  form.domestic_default_pricing_enabled ||
  form.domestic_official_peak_enabled ||
  form.domestic_cny_exchange_rate !== '' ||
  form.platforms.some(section =>
    section.enabled && (
      isDomesticChannelPlatform(section.platform) ||
      section.model_pricing.some(entry => entry.pricing_currency === 'CNY')
    ),
  ),
)

const domesticCnyExchangeRateHint = computed(() =>
  props.channel
    ? t('admin.channels.form.domesticCnyExchangeRateHint')
    : t('admin.channels.form.domesticCnyExchangeRateHintNew'),
)

const domesticCnyExchangeRatePlaceholder = computed(() =>
  props.channel
    ? t('admin.channels.form.domesticCnyExchangeRatePlaceholder')
    : t('admin.channels.form.domesticCnyExchangeRatePlaceholderNew'),
)

const effectiveDomesticChannelRate = computed<number>(() => {
  if (form.domestic_cny_exchange_rate !== '' && form.domestic_cny_exchange_rate !== null) {
    const parsed = Number(form.domestic_cny_exchange_rate)
    if (Number.isFinite(parsed) && parsed > 0) return parsed
  }
  return props.channel ? DEFAULT_DOMESTIC_CNY_EXCHANGE_RATE : NEW_DOMESTIC_CHANNEL_CNY_EXCHANGE_RATE
})

const effectivePricingCardChannelRate = computed(() => {
  if (form.domestic_cny_exchange_rate !== '' && form.domestic_cny_exchange_rate !== null) {
    return form.domestic_cny_exchange_rate
  }
  return props.channel ? '' : String(NEW_DOMESTIC_CHANNEL_CNY_EXCHANGE_RATE)
})

const domesticDefaultPricingActiveDesc = computed(() =>
  Math.abs(effectiveDomesticChannelRate.value - 1) <= 1e-9
    ? t('admin.channels.form.domesticDefaultPricingActiveDescDirect')
    : t('admin.channels.form.domesticDefaultPricingActiveDesc', { rate: effectiveDomesticChannelRate.value }),
)

const activePlatforms = computed(() => form.platforms.filter(s => s.enabled).map(s => s.platform))
const enabledPlatformSections = computed(() => form.platforms.filter(s => s.enabled))

function isSectionCoveredByDomesticDefault(section: PlatformSection): boolean {
  return form.domestic_default_pricing_enabled && isDomesticChannelPlatform(section.platform)
}

const restrictEmptyBlockedSections = computed(() => {
  if (!form.restrict_models) return []
  return enabledPlatformSections.value.filter(
    section => section.model_pricing.length === 0 && !isSectionCoveredByDomesticDefault(section),
  )
})

const restrictEmptyDomesticFallbackSections = computed(() => {
  if (!form.restrict_models || !form.domestic_default_pricing_enabled) return []
  return enabledPlatformSections.value.filter(
    section => section.model_pricing.length === 0 && isDomesticChannelPlatform(section.platform),
  )
})

const hasAnyExplicitPricingRule = computed(() =>
  enabledPlatformSections.value.some(section => section.model_pricing.length > 0),
)

const showRestrictModelsWarning = computed(() => {
  if (!form.restrict_models) return false
  if (!form.domestic_default_pricing_enabled && !hasAnyExplicitPricingRule.value) return true
  return restrictEmptyBlockedSections.value.length > 0
})

const restrictModelsWarningMessage = computed(() => {
  if (!form.domestic_default_pricing_enabled && !hasAnyExplicitPricingRule.value) {
    return t('admin.channels.form.restrictModelsEmptyPricingWarning')
  }
  const platforms = restrictEmptyBlockedSections.value
    .map(s => t('admin.groups.platforms.' + s.platform, s.platform))
    .join(', ')
  return t('admin.channels.form.restrictModelsEmptyPlatformWarning', { platforms })
})

const showRestrictModelsDomesticInfo = computed(() =>
  form.restrict_models && restrictEmptyDomesticFallbackSections.value.length > 0,
)

const restrictModelsDomesticInfoMessage = computed(() => {
  const platforms = restrictEmptyDomesticFallbackSections.value
    .map(s => t('admin.groups.platforms.' + s.platform, s.platform))
    .join(', ')
  return t('admin.channels.form.restrictModelsDomesticFallbackHint', { platforms })
})

const dialogTabs = computed<(TabsItem & { platform?: GroupPlatform })[]>(() => [
  { label: t('admin.channels.form.basicSettings'), value: 'basic' },
  ...form.platforms
    .filter(s => s.enabled)
    .map(s => ({
      label: t('admin.groups.platforms.' + s.platform, s.platform),
      value: s.platform,
      platform: s.platform,
    })),
])

function addPlatformSection(platform: GroupPlatform) {
  form.platforms.push({
    _uid: createDraftUid('section'),
    platform,
    enabled: true,
    collapsed: false,
    group_ids: [],
    model_mapping: {},
    model_pricing: [],
    web_search_emulation: false,
    codex_image_generation_bridge: false,
    bedrock_cc_compat: false,
    account_stats_pricing_rules: [],
  })
}

function togglePlatform(platform: GroupPlatform) {
  const section = form.platforms.find(s => s.platform === platform)
  if (section) {
    section.enabled = !section.enabled
    if (!section.enabled && activeTab.value === platform) {
      activeTab.value = 'basic'
    }
  } else {
    addPlatformSection(platform)
  }
  // For brand-new channels only (never mutating existing channels), default domestic
  // CNY + official peak toggles ON and rate to 1 (1:1 RMB, no USD conversion) once the
  // operator picks a domestic provider.
  if (!props.channel && !domesticDefaultsTouched.value && isDomesticChannelPlatform(platform)) {
    const enabledSection = form.platforms.find(s => s.platform === platform && s.enabled)
    if (enabledSection) {
      form.domestic_default_pricing_enabled = true
      form.domestic_official_peak_enabled = true
      applyNewChannelDefaultDomesticRate()
    }
  }
}

function getGroupsForPlatform(platform: GroupPlatform): ChannelGroupOption[] {
  return props.groups.filter(
    g =>
      g.platform === platform ||
      (allowCompositeGroups.value && g.platform === 'composite' && compositePlatforms.includes(platform)),
  )
}

const groupToChannelMap = computed(() => {
  const map = new Map<number, Channel>()
  for (const ch of props.allChannelsForConflict) {
    if (props.channel && ch.id === props.channel.id) continue
    for (const gid of ch.group_ids || []) {
      map.set(gid, ch)
    }
  }
  return map
})

function isGroupInOtherChannel(groupId: number, _platform: string): boolean {
  return groupToChannelMap.value.has(groupId)
}

function getGroupInOtherChannelLabel(groupId: number): string {
  const name = groupToChannelMap.value.get(groupId)?.name || ''
  return t('admin.channels.form.inOtherChannel', { name }, `In "${name}"`)
}

function toggleGroupInSection(sectionIdx: number, groupId: number) {
  const section = form.platforms[sectionIdx]
  const idx = section.group_ids.indexOf(groupId)
  if (idx >= 0) {
    section.group_ids.splice(idx, 1)
  } else {
    section.group_ids.push(groupId)
  }
}

function addPricingEntry(sectionIdx: number) {
  const section = form.platforms[sectionIdx]
  const defaultCurrency =
    isDomesticChannelPlatform(section.platform) || form.domestic_default_pricing_enabled
      ? 'CNY'
      : 'USD'
  if (defaultCurrency === 'CNY') {
    applyNewChannelDefaultDomesticRate()
  }
  section.model_pricing.push({
    _uid: createDraftUid('pricing'),
    models: [],
    billing_mode: 'token',
    pricing_currency: defaultCurrency,
    cny_exchange_rate: null,
    input_price: null,
    output_price: null,
    cache_write_price: null,
    cache_write_1h_price: null,
    cache_write_12h_price: null,
    cache_read_price: null,
    fast_multiplier: null,
    flex_multiplier: null,
    ultrafast_multiplier: null,
    max_reasoning_effort_multiplier: null,
    image_input_price: null,
    image_output_price: null,
    per_request_price: null,
    intervals: [],
    time_pricing: createDefaultTimePricingForm(),
    video_pricing: createDefaultVideoPricingForm(),
  })
}

const syncingSectionUids = reactive(new Set<string>())
const syncingTimePricingSectionUids = reactive(new Set<string>())
const fillingDomesticPricingSectionUids = reactive(new Set<string>())

const UNICODE_DASH_RE = /[\u2010-\u2015\u2212\uFE58\uFE63\uFF0D]/g

function normalizeModelNameDashes(model: string): string {
  return model.trim().replace(UNICODE_DASH_RE, '-')
}

function normalizeTimePricingModelKey(model: string): string {
  const lower = normalizeModelNameDashes(model).toLowerCase()
  return lower.startsWith('claude-') ? lower.replace(/\./g, '-') : lower
}

function canonicalTimePricingSignature(tp: ChannelTimePricing): string {
  const sortedPeriods = [...(tp.periods || [])]
    .map(p => `${p.start_time}-${p.end_time}@${Number(p.multiplier).toFixed(2)}`)
    .sort()
  return `${tp.timezone}|${tp.weekdays_only ? '1' : '0'}|${sortedPeriods.join(',')}`
}

function clonePricingEntryWithModels(entry: PricingFormEntry, models: string[], tp?: ChannelTimePricing): PricingFormEntry {
  return {
    ...entry,
    _uid: createDraftUid('pricing'),
    models: [...models],
    intervals: (entry.intervals || []).map(iv => ({ ...iv })),
    time_pricing: tp
      ? apiTimePricingToForm(tp)
      : {
          timezone: entry.time_pricing.timezone,
          weekdays_only: entry.time_pricing.weekdays_only,
          periods: (entry.time_pricing.periods || []).map(p => ({ ...p })),
        },
    video_pricing: entry.video_pricing
      ? {
          ...entry.video_pricing,
          duration_tiers: (entry.video_pricing.duration_tiers || []).map(tier => ({ ...tier })),
          ...(entry.video_pricing.input_video_prices
            ? { input_video_prices: { ...entry.video_pricing.input_video_prices } }
            : {}),
        }
      : undefined,
  }
}

function resolveUpstreamTimePricingForModel(
  model: string,
  normalizedLookup: Map<string, ChannelTimePricing>,
  unscheduledSet: Set<string>,
  ambiguousSet: Set<string>,
  defaultTP: ChannelTimePricing | null,
): ChannelTimePricing | null {
  const norm = normalizeTimePricingModelKey(model)
  if (!norm) return null
  // Conflicting schedules across upstream groups must be left unchanged (never
  // silently overwritten by wildcard or group-default fallback).
  if (ambiguousSet.has(norm)) return null
  const exact = normalizedLookup.get(norm)
  if (exact) return exact
  // If upstream explicitly defines an exact unscheduled rule for this model,
  // do not override it with an upstream wildcard rule.
  if (unscheduledSet.has(norm)) {
    return defaultTP
  }
  if (norm.endsWith('*') && norm.length > 1) {
    const prefix = norm.slice(0, -1)
    // Treat ambiguity overlap in either direction (narrower model/wildcard under local prefix
    // OR broader ambiguous wildcard covering local prefix) as ambiguous.
    for (const amb of ambiguousSet) {
      if (amb.endsWith('*') && amb.length > 1) {
        const ambPrefix = amb.slice(0, -1)
        if (prefix.startsWith(ambPrefix) || ambPrefix.startsWith(prefix)) return null
      } else if (amb.startsWith(prefix)) {
        return null
      }
    }
    // Find longest covering upstream wildcard (never promote a single concrete upstream model).
    let bestPrefixLen = -1
    let bestWildcard: ChannelTimePricing | null = null
    for (const [k, tp] of normalizedLookup.entries()) {
      if (!k.endsWith('*') || k.length <= 1) continue
      const upstreamPrefix = k.slice(0, -1)
      if (prefix.startsWith(upstreamPrefix) && upstreamPrefix.length > bestPrefixLen) {
        bestPrefixLen = upstreamPrefix.length
        bestWildcard = tp
      }
    }
    const candidate = bestWildcard ?? defaultTP
    if (!candidate) return null
    const candidateSig = canonicalTimePricingSignature(candidate)
    // Do not let a broader wildcard or group default overwrite narrower upstream schedules
    // (or narrower explicitly-unscheduled models when applying a covering wildcard).
    for (const [k, tp] of normalizedLookup.entries()) {
      const kTarget = k.endsWith('*') && k.length > 1 ? k.slice(0, -1) : k
      const isNarrower = k.endsWith('*')
        ? kTarget.startsWith(prefix) && kTarget.length > prefix.length
        : kTarget.startsWith(prefix)
      if (isNarrower && canonicalTimePricingSignature(tp) !== candidateSig) {
        return null
      }
    }
    if (bestWildcard) {
      for (const unsched of unscheduledSet) {
        if (unsched.startsWith(prefix)) {
          if (!defaultTP || canonicalTimePricingSignature(defaultTP) !== candidateSig) {
            return null
          }
        }
      }
    }
    return candidate
  } else {
    // Concrete local model: compare longest matching resolved wildcard vs longest
    // matching ambiguous wildcard so an ambiguous wildcard blocks broader/default fallback.
    let bestPrefixLen = -1
    let bestWildcard: ChannelTimePricing | null = null
    for (const [k, tp] of normalizedLookup.entries()) {
      if (!k.endsWith('*') || k.length <= 1) continue
      const prefix = k.slice(0, -1)
      if (norm.startsWith(prefix) && prefix.length > bestPrefixLen) {
        bestPrefixLen = prefix.length
        bestWildcard = tp
      }
    }
    let bestAmbPrefixLen = -1
    for (const amb of ambiguousSet) {
      if (!amb.endsWith('*') || amb.length <= 1) continue
      const ambPrefix = amb.slice(0, -1)
      if (norm.startsWith(ambPrefix) && ambPrefix.length > bestAmbPrefixLen) {
        bestAmbPrefixLen = ambPrefix.length
      }
    }
    if (bestAmbPrefixLen >= 0 && bestAmbPrefixLen >= bestPrefixLen) {
      return null
    }
    if (bestWildcard) return bestWildcard
  }
  return defaultTP
}

function canonicalGroupSelectionKey(groupIds: number[]): string {
  return [...new Set(groupIds)].sort((a, b) => a - b).join(',')
}

function pricingRowsDraftFingerprint(entries: PricingFormEntry[]): string {
  return JSON.stringify(
    entries.map(e => ({
      uid: e._uid,
      models: e.models,
      tp: e.time_pricing,
    })),
  )
}

async function syncUpstreamTimePricing(sectionUid: string) {
  if (!props.adapter.syncUpstreamTimePricing || submitting.value) return
  const targetSection = form.platforms.find(s => s._uid === sectionUid)
  if (!targetSection || !targetSection.enabled || syncingTimePricingSectionUids.has(sectionUid)) return
  if (targetSection.group_ids.length === 0) {
    appStore.showError(t('admin.channels.form.syncUpstreamTimePricingNeedGroup'))
    return
  }

  const sessionToken = dialogSessionToken.value
  const platform = targetSection.platform
  const requestedGroupsKey = canonicalGroupSelectionKey(targetSection.group_ids)
  const requestedPricingFingerprint = pricingRowsDraftFingerprint(targetSection.model_pricing)
  const existingModels: string[] = []
  for (const entry of targetSection.model_pricing) {
    for (const m of entry.models) {
      const normalized = normalizeModelNameDashes(m)
      if (normalized) existingModels.push(normalized)
    }
  }

  syncingTimePricingSectionUids.add(sectionUid)
  try {
    const result = await props.adapter.syncUpstreamTimePricing({
      platform,
      group_ids: [...targetSection.group_ids],
      models: existingModels,
    })
    if (sessionToken !== dialogSessionToken.value || !props.show || submitting.value) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return
    // Discard stale sync result if selected groups or pricing rows changed while in flight.
    if (canonicalGroupSelectionKey(currentSection.group_ids) !== requestedGroupsKey) return
    if (pricingRowsDraftFingerprint(currentSection.model_pricing) !== requestedPricingFingerprint) return

    const matchedEntries = Object.entries(result.matched_models || {}).filter(
      ([, tp]) => tp && Array.isArray(tp.periods) && tp.periods.length > 0,
    )
    const defaultTP =
      result.default_time_pricing &&
      Array.isArray(result.default_time_pricing.periods) &&
      result.default_time_pricing.periods.length > 0
        ? result.default_time_pricing
        : null

    if (matchedEntries.length === 0 && !defaultTP) {
      if (result.scanned_accounts === 0) {
        appStore.showError(t('admin.channels.form.syncUpstreamTimePricingNoUpstream'))
      } else {
        appStore.showError(t('admin.channels.form.syncUpstreamTimePricingEmpty'))
      }
      return
    }

    if (currentSection.model_pricing.length === 0) {
      // Never synthesize blank token entries with null base/image prices (which
      // would override LiteLLM image prices to zero); ask user to add models first.
      appStore.showError(t('admin.channels.form.syncUpstreamTimePricingNeedModels'))
      return
    }

    const normalizedLookup = new Map<string, ChannelTimePricing>()
    const lookupSigs = new Map<string, string>()
    const unscheduledSet = new Set<string>(
      (result.unscheduled_models || []).map(m => normalizeTimePricingModelKey(m)).filter(Boolean),
    )
    const ambiguousSet = new Set<string>(
      (result.ambiguous_models || []).map(m => normalizeTimePricingModelKey(m)).filter(Boolean),
    )
    for (const [model, tp] of matchedEntries) {
      const key = normalizeTimePricingModelKey(model)
      if (!key || ambiguousSet.has(key)) continue
      const sig = canonicalTimePricingSignature(tp)
      const prevSig = lookupSigs.get(key)
      if (prevSig !== undefined) {
        if (prevSig !== sig) {
          ambiguousSet.add(key)
          normalizedLookup.delete(key)
          lookupSigs.delete(key)
        }
        continue
      }
      lookupSigs.set(key, sig)
      normalizedLookup.set(key, tp)
    }

    let updatedRuleCount = 0
    const nextEntries: PricingFormEntry[] = []
    for (const entry of currentSection.model_pricing) {
      if (entry.models.length === 0) {
        nextEntries.push(entry)
        continue
      }
      const matchedBuckets = new Map<string, { tp: ChannelTimePricing; models: string[] }>()
      const unmatchedModels: string[] = []
      for (const model of entry.models) {
        const tp = resolveUpstreamTimePricingForModel(
          model,
          normalizedLookup,
          unscheduledSet,
          ambiguousSet,
          defaultTP,
        )
        if (!tp) {
          unmatchedModels.push(model)
          continue
        }
        const sig = canonicalTimePricingSignature(tp)
        const bucket = matchedBuckets.get(sig)
        if (bucket) {
          bucket.models.push(model)
        } else {
          matchedBuckets.set(sig, { tp, models: [model] })
        }
      }
      if (matchedBuckets.size === 0) {
        nextEntries.push(entry)
        continue
      }
      if (matchedBuckets.size === 1 && unmatchedModels.length === 0) {
        const onlyBucket = [...matchedBuckets.values()][0]
        nextEntries.push({
          ...entry,
          time_pricing: apiTimePricingToForm(onlyBucket.tp),
        })
        updatedRuleCount++
        continue
      }
      if (unmatchedModels.length > 0) {
        nextEntries.push(clonePricingEntryWithModels(entry, unmatchedModels))
      }
      for (const bucket of matchedBuckets.values()) {
        nextEntries.push(clonePricingEntryWithModels(entry, bucket.models, bucket.tp))
        updatedRuleCount++
      }
    }
    currentSection.model_pricing = nextEntries

    if (updatedRuleCount === 0) {
      appStore.showError(t('admin.channels.form.syncUpstreamTimePricingNoModelMatch'))
      return
    }

    if (result.upstream_host) {
      appStore.showSuccess(
        t('admin.channels.form.syncUpstreamTimePricingSuccessWithHost', {
          count: updatedRuleCount,
          host: result.upstream_host,
        }),
      )
    } else {
      appStore.showSuccess(
        t('admin.channels.form.syncUpstreamTimePricingSuccess', {
          count: updatedRuleCount,
        }),
      )
    }
  } catch (error) {
    if (sessionToken !== dialogSessionToken.value || !props.show) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return
    appStore.showError(formatAdapterError(error, t('admin.channels.form.syncUpstreamTimePricingError')))
  } finally {
    if (sessionToken === dialogSessionToken.value) {
      syncingTimePricingSectionUids.delete(sectionUid)
    }
  }
}

function escapeWildcardRegex(segment: string): string {
  return segment.replace(/[.+?^${}()|[\]\\]/g, '\\$&')
}

function isModelCoveredByPatterns(model: string, patterns: readonly string[]): boolean {
  const normalizedModel = normalizeModelNameDashes(model).toLowerCase()
  if (!normalizedModel) return true
  for (const rawPattern of patterns) {
    const pattern = normalizeModelNameDashes(rawPattern).toLowerCase()
    if (!pattern) continue
    if (pattern === normalizedModel) return true
    if (pattern.includes('*')) {
      const regexBody = pattern.split('*').map(escapeWildcardRegex).join('.*')
      if (new RegExp(`^${regexBody}$`).test(normalizedModel)) {
        return true
      }
    }
  }
  return false
}

async function fillDomesticOfficialPricing(sectionUid: string) {
  if (!props.adapter.getDomesticPricingBatch) return
  const targetSection = form.platforms.find(s => s._uid === sectionUid)
  if (!targetSection || !targetSection.enabled || fillingDomesticPricingSectionUids.has(sectionUid)) return
  if (targetSection.group_ids.length === 0) {
    appStore.showError(t('admin.channels.form.fillDomesticPricingNeedGroup'))
    return
  }

  let customRate: number | undefined
  if (form.domestic_cny_exchange_rate !== '' && form.domestic_cny_exchange_rate !== null) {
    const parsedRate = Number(form.domestic_cny_exchange_rate)
    if (!Number.isFinite(parsedRate) || parsedRate <= 0 || parsedRate > 1000) {
      appStore.showError(t('admin.channels.form.invalidCnyExchangeRate'))
      return
    }
    customRate = parsedRate
  }

  const sessionToken = dialogSessionToken.value
  const platform = targetSection.platform
  const groupIds = Array.from(new Set(targetSection.group_ids))
  fillingDomesticPricingSectionUids.add(sectionUid)
  try {
    const result = await props.adapter.getDomesticPricingBatch({
      group_ids: groupIds,
      ...(customRate !== undefined ? { cny_exchange_rate: customRate } : {}),
    })
    if (sessionToken !== dialogSessionToken.value || !props.show) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return

    const existingPatterns: string[] = []
    for (const entry of currentSection.model_pricing) {
      for (const m of entry.models) {
        if (m.trim()) existingPatterns.push(m.trim())
      }
    }

    const addedNormalized = new Set<string>()
    let addedCount = 0
    let addedCnyEntry = false
    let skippedCount = 0
    const batchEntries = Array.isArray(result.entries) ? result.entries : []
    const currentPlatform = currentSection.platform.trim().toLowerCase()

    for (const entry of batchEntries) {
      const entryPlatform = typeof entry.platform === 'string' ? entry.platform.trim().toLowerCase() : ''
      if (entryPlatform && entryPlatform !== currentPlatform) {
        continue
      }
      const candidateModels =
        Array.isArray(entry.models) && entry.models.length > 0
          ? entry.models
          : entry.source_model
            ? [entry.source_model]
            : []
      const modelsToAdd: string[] = []
      for (const rawModel of candidateModels) {
        const modelName = String(rawModel || '').trim()
        if (!modelName) continue
        const normKey = normalizeModelNameDashes(modelName).toLowerCase()
        if (addedNormalized.has(normKey) || isModelCoveredByPatterns(modelName, existingPatterns)) {
          skippedCount++
          continue
        }
        addedNormalized.add(normKey)
        modelsToAdd.push(modelName)
      }
      if (modelsToAdd.length === 0) continue

      const entryCurrency: PricingCurrency = entry.pricing_currency === 'CNY' ? 'CNY' : 'USD'
      const rawEntryRate =
        entryCurrency === 'CNY' &&
        typeof entry.cny_exchange_rate === 'number' &&
        Number.isFinite(entry.cny_exchange_rate) &&
        entry.cny_exchange_rate > 0
          ? entry.cny_exchange_rate
          : null
      // Batch-imported drafts matching the channel-level rate inherit dynamically via null
      // so later editing channel-level domestic_cny_exchange_rate (e.g. 1 -> 7.14) does not
      // leave stale per-rule overrides behind.
      const entryRate =
        rawEntryRate !== null &&
        customRate !== undefined &&
        Math.abs(rawEntryRate - customRate) <= 1e-9
          ? null
          : rawEntryRate
      if (entryCurrency === 'CNY') {
        addedCnyEntry = true
      }

      currentSection.model_pricing.push({
        _uid: createDraftUid('pricing'),
        models: modelsToAdd,
        billing_mode: entry.billing_mode || 'token',
        pricing_currency: entryCurrency,
        cny_exchange_rate: entryRate,
        input_price: perTokenToMTok(entry.input_price),
        output_price: perTokenToMTok(entry.output_price),
        cache_write_price: perTokenToMTok(entry.cache_write_price),
        cache_write_1h_price: perTokenToMTok(entry.cache_write_1h_price),
        cache_write_12h_price: perTokenToMTok(entry.cache_write_12h_price),
        cache_read_price: perTokenToMTok(entry.cache_read_price),
        fast_multiplier: entry.fast_multiplier ?? null,
        flex_multiplier: entry.flex_multiplier ?? null,
        ultrafast_multiplier: entry.ultrafast_multiplier ?? null,
        max_reasoning_effort_multiplier: entry.max_reasoning_effort_multiplier ?? null,
        image_input_price: perTokenToMTok(entry.image_input_price),
        image_output_price: perTokenToMTok(entry.image_output_price),
        per_request_price: entry.per_request_price ?? null,
        intervals: apiIntervalsToForm(entry.intervals || []),
        time_pricing: apiTimePricingToForm(entry.time_pricing),
        video_pricing: apiVideoPricingToForm(entry.video_pricing),
      })
      addedCount += modelsToAdd.length
    }

    if (addedCnyEntry) {
      applyNewChannelDefaultDomesticRate()
    }

    const unmatchedCount = Array.isArray(result.unmatched_models) ? result.unmatched_models.length : 0
    if (addedCount === 0 && skippedCount === 0 && unmatchedCount === 0) {
      appStore.showError(t('admin.channels.form.fillDomesticPricingEmpty'))
      return
    }
    appStore.showSuccess(
      t('admin.channels.form.fillDomesticPricingSummary', {
        added: addedCount,
        skipped: skippedCount,
        unmatched: unmatchedCount,
      }),
    )
  } catch (error) {
    if (sessionToken !== dialogSessionToken.value || !props.show) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return
    appStore.showError(formatAdapterError(error, t('admin.channels.form.fillDomesticPricingError')))
  } finally {
    if (sessionToken === dialogSessionToken.value) {
      fillingDomesticPricingSectionUids.delete(sectionUid)
    }
  }
}

async function syncLatestModels(sectionUid: string) {
  const targetSection = form.platforms.find(s => s._uid === sectionUid)
  if (!targetSection || !targetSection.enabled || syncingSectionUids.has(sectionUid)) return
  const sessionToken = dialogSessionToken.value
  const platform = targetSection.platform
  syncingSectionUids.add(sectionUid)
  try {
    const result = await props.adapter.syncPricingModels(platform)
    if (sessionToken !== dialogSessionToken.value || !props.show) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return
    const existingModels = new Set<string>()
    for (const entry of currentSection.model_pricing) {
      for (const m of entry.models) existingModels.add(m)
    }
    const newModels = result.models.filter(m => !existingModels.has(m))
    if (newModels.length === 0) {
      appStore.showSuccess(t('admin.channels.form.syncModelsAlreadyUpToDate'))
      return
    }
    currentSection.model_pricing.push({
      _uid: createDraftUid('pricing'),
      models: newModels,
      billing_mode: 'token',
      pricing_currency: isDomesticChannelPlatform(currentSection.platform) || form.domestic_default_pricing_enabled ? 'CNY' : 'USD',
      cny_exchange_rate: null,
      input_price: null,
      output_price: null,
      cache_write_price: null,
      cache_write_1h_price: null,
      cache_write_12h_price: null,
      cache_read_price: null,
      fast_multiplier: null,
      flex_multiplier: null,
      ultrafast_multiplier: null,
      max_reasoning_effort_multiplier: null,
      image_input_price: null,
      image_output_price: null,
      per_request_price: null,
      intervals: [],
      time_pricing: createDefaultTimePricingForm(),
      video_pricing: createDefaultVideoPricingForm(),
    })
    appStore.showSuccess(t('admin.channels.form.syncModelsSuccess', { count: newModels.length }))
  } catch (error) {
    if (sessionToken !== dialogSessionToken.value || !props.show) return
    const currentSection = form.platforms.find(
      s => s._uid === sectionUid && s.platform === platform && s.enabled,
    )
    if (!currentSection) return
    appStore.showError(formatAdapterError(error, t('admin.channels.form.syncModelsError')))
  } finally {
    if (sessionToken === dialogSessionToken.value) {
      syncingSectionUids.delete(sectionUid)
    }
  }
}

function updatePricingEntry(sectionUid: string, entryUid: string, updated: PricingFormEntry) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  if (!section) return
  const idx = section.model_pricing.findIndex(entry => entry._uid === entryUid)
  if (idx === -1) return
  section.model_pricing.splice(idx, 1, { ...updated, _uid: entryUid })
}

function removePricingEntry(sectionUid: string, entryUid: string) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  if (!section) return
  const idx = section.model_pricing.findIndex(entry => entry._uid === entryUid)
  if (idx !== -1) {
    section.model_pricing.splice(idx, 1)
  }
}

function addMappingEntry(sectionIdx: number) {
  const mapping = form.platforms[sectionIdx].model_mapping
  let key = ''
  let i = 1
  while (key === '' || key in mapping) {
    key = `model-${i}`
    i++
  }
  mapping[key] = ''
}

function removeMappingEntry(sectionIdx: number, key: string) {
  delete form.platforms[sectionIdx].model_mapping[key]
}

function renameMappingKey(sectionIdx: number, oldKey: string, newKey: string) {
  newKey = newKey.trim()
  if (!newKey || newKey === oldKey) return
  const mapping = form.platforms[sectionIdx].model_mapping
  if (newKey in mapping) return
  const value = mapping[oldKey]
  delete mapping[oldKey]
  mapping[newKey] = value
}

function addAccountStatsRule(sectionIdx: number) {
  form.platforms[sectionIdx].account_stats_pricing_rules.push({
    _uid: createDraftUid('rule'),
    name: '',
    group_ids: [],
    account_ids: [],
    pricing: [],
  })
}

function addRulePricingEntry(sectionUid: string, ruleUid: string) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  const rule = section?.account_stats_pricing_rules.find(r => r._uid === ruleUid)
  if (!rule) return
  rule.pricing.push({
    _uid: createDraftUid('pricing'),
    models: [],
    billing_mode: 'token',
    pricing_currency: 'USD',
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
  })
}

function updateRulePricingEntry(
  sectionUid: string,
  ruleUid: string,
  entryUid: string,
  updated: PricingFormEntry,
) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  const rule = section?.account_stats_pricing_rules.find(r => r._uid === ruleUid)
  if (!rule) return
  const idx = rule.pricing.findIndex(entry => entry._uid === entryUid)
  if (idx === -1) return
  rule.pricing.splice(idx, 1, { ...updated, _uid: entryUid })
}

function removeAccountStatsRule(sectionUid: string, ruleUid: string) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  if (!section) return
  const ruleIndex = section.account_stats_pricing_rules.findIndex(r => r._uid === ruleUid)
  if (ruleIndex !== -1) {
    section.account_stats_pricing_rules.splice(ruleIndex, 1)
  }
  ruleAccountSearchRunner.clearAll()
  clearAllRuleAccountSearchState()
}

function removeRulePricingEntry(sectionUid: string, ruleUid: string, entryUid: string) {
  const section = form.platforms.find(s => s._uid === sectionUid)
  const rule = section?.account_stats_pricing_rules.find(r => r._uid === ruleUid)
  if (!rule) return
  const pricingIndex = rule.pricing.findIndex(entry => entry._uid === entryUid)
  if (pricingIndex !== -1) {
    rule.pricing.splice(pricingIndex, 1)
  }
}

function getGroupNameById(groupId: number): string {
  const group = props.groups.find(g => g.id === groupId)
  return group ? group.name : `#${groupId}`
}

const ruleAccountSearchKeyword = ref<Record<string, string>>({})
const ruleAccountSearchResults = ref<Record<string, ChannelAccountOption[]>>({})
const showRuleAccountDropdown = ref<Record<string, boolean>>({})
const ruleAccountNameCache = ref<Record<number, string>>({})
const ruleAccountContainerRefs = ref<Record<string, HTMLElement | null>>({})
const ruleAccountDropdownRefs = ref<Record<string, HTMLElement | null>>({})
const ruleAccountDropdownStyles = ref<Record<string, Record<string, string>>>({})
const ruleAccountTeleportTargets = ref<Record<string, string | HTMLElement>>({})
const MAX_RULE_ACCOUNT_DROPDOWN_HEIGHT = 192

function setRuleAccountContainerRef(key: string, el: unknown) {
  if (el instanceof HTMLElement) {
    ruleAccountContainerRefs.value[key] = el
  } else {
    delete ruleAccountContainerRefs.value[key]
  }
}

function setRuleAccountDropdownRef(key: string, el: unknown) {
  if (el instanceof HTMLElement) {
    ruleAccountDropdownRefs.value[key] = el
  } else {
    delete ruleAccountDropdownRefs.value[key]
  }
}

function resolveRuleAccountTeleportTarget(el: HTMLElement | null | undefined): string | HTMLElement {
  return el?.closest('.base-dialog')?.querySelector<HTMLElement>('[data-base-dialog-portal]') ?? 'body'
}

function updateRuleAccountDropdownPosition(key: string) {
  const container = ruleAccountContainerRefs.value[key]
  const rect = container?.getBoundingClientRect()
  if (!rect) return
  ruleAccountTeleportTargets.value[key] = resolveRuleAccountTeleportTarget(container)
  const padding = 8
  const gap = 4
  const width = Math.min(Math.max(rect.width, 200), window.innerWidth - padding * 2)
  const left = Math.min(
    Math.max(rect.left, padding),
    Math.max(padding, window.innerWidth - width - padding),
  )
  const measuredHeight = ruleAccountDropdownRefs.value[key]?.offsetHeight || MAX_RULE_ACCOUNT_DROPDOWN_HEIGHT
  const spaceBelow = window.innerHeight - padding - (rect.bottom + gap)
  const spaceAbove = rect.top - gap - padding
  const flipAbove = spaceBelow < measuredHeight && spaceAbove > spaceBelow
  if (flipAbove) {
    const maxHeight = Math.max(80, Math.min(MAX_RULE_ACCOUNT_DROPDOWN_HEIGHT, spaceAbove))
    ruleAccountDropdownStyles.value[key] = {
      top: 'auto',
      bottom: `${window.innerHeight - (rect.top - gap)}px`,
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      transformOrigin: 'bottom left',
    }
  } else {
    const maxHeight = Math.max(80, Math.min(MAX_RULE_ACCOUNT_DROPDOWN_HEIGHT, spaceBelow))
    ruleAccountDropdownStyles.value[key] = {
      top: `${Math.max(padding, rect.bottom + gap)}px`,
      bottom: 'auto',
      left: `${left}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      transformOrigin: 'top left',
    }
  }
}

function syncRuleAccountDropdown(key: string) {
  updateRuleAccountDropdownPosition(key)
  void nextTick(() => updateRuleAccountDropdownPosition(key))
}

function updateAllOpenRuleAccountDropdowns() {
  for (const key of Object.keys(showRuleAccountDropdown.value)) {
    if (showRuleAccountDropdown.value[key]) {
      updateRuleAccountDropdownPosition(key)
    }
  }
}

const ruleAccountSearchRunner = useKeyedDebouncedSearch<ChannelAccountOption[]>({
  delay: 300,
  search: async (keyword, { key, signal }) => {
    if (!props.adapter.searchAccounts) return []
    const platform = key.split('-')[0]
    return props.adapter.searchAccounts(platform, keyword, { signal })
  },
  onSuccess: (key, result) => {
    ruleAccountSearchResults.value[key] = result
    if (showRuleAccountDropdown.value[key]) {
      syncRuleAccountDropdown(key)
    }
  },
  onError: (key) => { ruleAccountSearchResults.value[key] = [] },
})

function updateRuleAccountSearch(platform: string, ruleUid: string, value: string | number | null | undefined) {
  ruleAccountSearchKeyword.value[ruleAccountKey(platform, ruleUid)] = String(value ?? '')
  onRuleAccountSearchInput(platform, ruleUid)
}

function onRuleAccountSearchInput(platform: string, ruleUid: string) {
  const key = ruleAccountKey(platform, ruleUid)
  showRuleAccountDropdown.value[key] = true
  syncRuleAccountDropdown(key)
  ruleAccountSearchRunner.trigger(key, ruleAccountSearchKeyword.value[key] || '')
}

function onRuleAccountSearchFocus(platform: string, ruleUid: string) {
  const key = ruleAccountKey(platform, ruleUid)
  showRuleAccountDropdown.value[key] = true
  syncRuleAccountDropdown(key)
  if (!ruleAccountSearchResults.value[key]?.length) {
    ruleAccountSearchRunner.trigger(key, ruleAccountSearchKeyword.value[key] || '')
  }
}

function selectRuleAccount(
  rule: { account_ids: number[] },
  account: ChannelAccountOption,
  platform: string,
  ruleUid: string,
) {
  if (!rule.account_ids.includes(account.id)) {
    rule.account_ids.push(account.id)
    ruleAccountNameCache.value[account.id] = account.name
  }
  const key = ruleAccountKey(platform, ruleUid)
  ruleAccountSearchKeyword.value[key] = ''
  showRuleAccountDropdown.value[key] = false
}

function removeRuleAccount(rule: { account_ids: number[] }, accountId: number) {
  const idx = rule.account_ids.indexOf(accountId)
  if (idx !== -1) rule.account_ids.splice(idx, 1)
}

function getRuleAccountLabel(accountId: number): string {
  const name = ruleAccountNameCache.value[accountId]
  return name ? `${name} #${accountId}` : `#${accountId}`
}

function handleRuleAccountClickOutside(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  if (!target?.closest) return
  if (!target.closest('.rule-account-search-container') && !target.closest('[data-rule-account-dropdown]')) {
    Object.keys(showRuleAccountDropdown.value).forEach(key => {
      showRuleAccountDropdown.value[key] = false
    })
  }
}

function clearAllRuleAccountSearchState() {
  ruleAccountSearchKeyword.value = {}
  ruleAccountSearchResults.value = {}
  showRuleAccountDropdown.value = {}
  ruleAccountDropdownStyles.value = {}
  ruleAccountTeleportTargets.value = {}
}

function accountStatsRulesToAPI(): AccountStatsPricingRule[] {
  const rules: AccountStatsPricingRule[] = []
  for (const section of form.platforms) {
    if (!section.enabled) continue
    for (const rule of section.account_stats_pricing_rules) {
      rules.push({
        name: rule.name,
        group_ids: rule.group_ids,
        account_ids: rule.account_ids,
        pricing: rule.pricing
          .filter(p => p.models.length > 0)
          .map(p => ({
            platform: section.platform,
            models: p.models,
            billing_mode: p.billing_mode,
            pricing_currency: 'USD' as const,
            cny_exchange_rate: null,
            input_price: mTokToPerToken(p.input_price),
            output_price: mTokToPerToken(p.output_price),
            cache_write_price: mTokToPerToken(p.cache_write_price),
            cache_write_1h_price: mTokToPerToken(p.cache_write_1h_price),
            cache_write_12h_price: mTokToPerToken(p.cache_write_12h_price),
            cache_read_price: mTokToPerToken(p.cache_read_price),
            image_input_price: mTokToPerToken(p.image_input_price),
            image_output_price: mTokToPerToken(p.image_output_price),
            per_request_price: p.per_request_price != null && p.per_request_price !== '' ? Number(p.per_request_price) : null,
            intervals: formIntervalsToAPI(p.intervals || []),
            time_pricing: null,
            video_pricing: null,
          })),
      })
    }
  }
  return rules
}

function formToAPI(): {
  group_ids: number[]
  model_pricing: ChannelModelPricing[]
  model_mapping: Record<string, Record<string, string>>
  features_config: Record<string, unknown>
} {
  const group_ids: number[] = []
  const model_pricing: ChannelModelPricing[] = []
  const model_mapping: Record<string, Record<string, string>> = {}
  const featuresConfig: Record<string, unknown> = props.channel?.features_config
    ? { ...props.channel.features_config }
    : {}

  for (const section of form.platforms) {
    if (!section.enabled) continue
    group_ids.push(...section.group_ids)

    if (Object.keys(section.model_mapping).length > 0) {
      model_mapping[section.platform] = { ...section.model_mapping }
    }

    for (const entry of section.model_pricing) {
      if (entry.models.length === 0) continue
      model_pricing.push({
        platform: section.platform,
        models: entry.models,
        billing_mode: entry.billing_mode,
        pricing_currency: entry.pricing_currency === 'CNY' ? 'CNY' : 'USD',
        cny_exchange_rate: entry.pricing_currency === 'CNY' ? toNullableNumber(entry.cny_exchange_rate) : null,
        input_price: mTokToPerToken(entry.input_price),
        output_price: mTokToPerToken(entry.output_price),
        cache_write_price: mTokToPerToken(entry.cache_write_price),
        cache_write_1h_price: mTokToPerToken(entry.cache_write_1h_price),
        cache_write_12h_price: mTokToPerToken(entry.cache_write_12h_price),
        cache_read_price: mTokToPerToken(entry.cache_read_price),
        fast_multiplier: entry.fast_multiplier != null && entry.fast_multiplier !== '' ? Number(entry.fast_multiplier) : null,
        flex_multiplier: entry.flex_multiplier != null && entry.flex_multiplier !== '' ? Number(entry.flex_multiplier) : null,
        ...(entry.ultrafast_multiplier != null && entry.ultrafast_multiplier !== ''
          ? { ultrafast_multiplier: Number(entry.ultrafast_multiplier) }
          : {}),
        max_reasoning_effort_multiplier: entry.max_reasoning_effort_multiplier != null && entry.max_reasoning_effort_multiplier !== '' ? Number(entry.max_reasoning_effort_multiplier) : null,
        image_input_price: mTokToPerToken(entry.image_input_price),
        image_output_price: mTokToPerToken(entry.image_output_price),
        per_request_price: entry.per_request_price != null && entry.per_request_price !== '' ? Number(entry.per_request_price) : null,
        intervals: formIntervalsToAPI(entry.intervals || []),
        time_pricing: formTimePricingToAPI(entry.time_pricing),
        video_pricing: formVideoPricingToAPI(entry.billing_mode, entry.video_pricing),
      })
    }
  }
  const uniqueGroupIds = Array.from(new Set(group_ids))

  if (allowPlatformFeatureToggles.value) {
    const wsEmulation: Record<string, boolean> = {}
    for (const section of form.platforms) {
      if (!section.enabled) continue
      if (section.platform === 'anthropic') {
        wsEmulation[section.platform] = !!section.web_search_emulation
      }
    }
    if (Object.keys(wsEmulation).length > 0) {
      featuresConfig.web_search_emulation = wsEmulation
    } else {
      delete featuresConfig.web_search_emulation
    }

    const codexImageGenerationBridge: Record<string, boolean> = {}
    for (const section of form.platforms) {
      if (!section.enabled) continue
      if (section.platform === 'openai') {
        codexImageGenerationBridge[section.platform] = !!section.codex_image_generation_bridge
      }
    }
    if (Object.keys(codexImageGenerationBridge).length > 0) {
      featuresConfig.codex_image_generation_bridge = codexImageGenerationBridge
    } else {
      delete featuresConfig.codex_image_generation_bridge
    }

    const bedrockCCCompat = form.platforms.some(
      section => section.enabled && section.platform === 'anthropic' && section.bedrock_cc_compat,
    )
    if (bedrockCCCompat) {
      featuresConfig.bedrock_cc_compat = true
    } else {
      delete featuresConfig.bedrock_cc_compat
    }

    featuresConfig.expose_response_model = !!form.expose_response_model
  } else {
    delete featuresConfig.expose_response_model
  }

  featuresConfig.auto_sync_group_models_pricing = !!form.auto_sync_group_models_pricing

  return { group_ids: uniqueGroupIds, model_pricing, model_mapping, features_config: featuresConfig }
}

function apiToForm(channel: Channel): PlatformSection[] {
  const groupPlatformMap = new Map<number, GroupPlatform>()
  for (const g of props.groups) {
    groupPlatformMap.set(g.id, g.platform)
  }

  const activePlatformsSet = new Set<GroupPlatform>()
  for (const gid of channel.group_ids || []) {
    const p = groupPlatformMap.get(gid)
    if (p === 'composite' && allowCompositeGroups.value) {
      compositePlatforms.forEach(platform => activePlatformsSet.add(platform))
    } else if (p && p !== 'composite') {
      activePlatformsSet.add(p)
    }
  }
  for (const p of channel.model_pricing || []) {
    if (p.platform) activePlatformsSet.add(p.platform as GroupPlatform)
  }
  for (const p of Object.keys(channel.model_mapping || {})) {
    if (platformOrder.includes(p as GroupPlatform)) activePlatformsSet.add(p as GroupPlatform)
  }

  const sections: PlatformSection[] = []
  for (const platform of platformOrder) {
    if (!activePlatformsSet.has(platform)) continue

    const groupIds = (channel.group_ids || []).filter(gid => {
      const groupPlatform = groupPlatformMap.get(gid)
      return groupPlatform === platform ||
        (allowCompositeGroups.value && groupPlatform === 'composite' && compositePlatforms.includes(platform))
    })
    const mapping = (channel.model_mapping || {})[platform] || {}
    const pricing = (channel.model_pricing || [])
      .filter(p => (p.platform || 'anthropic') === platform)
      .map(p => ({
        _uid: createDraftUid('pricing'),
        models: p.models || [],
        billing_mode: p.billing_mode,
        pricing_currency: p.pricing_currency === 'CNY' ? 'CNY' : 'USD',
        cny_exchange_rate: p.cny_exchange_rate ?? null,
        input_price: perTokenToMTok(p.input_price),
        output_price: perTokenToMTok(p.output_price),
        cache_write_price: perTokenToMTok(p.cache_write_price),
        cache_write_1h_price: perTokenToMTok(p.cache_write_1h_price),
        cache_write_12h_price: perTokenToMTok(p.cache_write_12h_price),
        cache_read_price: perTokenToMTok(p.cache_read_price),
        fast_multiplier: p.fast_multiplier,
        flex_multiplier: p.flex_multiplier,
        ultrafast_multiplier: p.ultrafast_multiplier,
        max_reasoning_effort_multiplier: p.max_reasoning_effort_multiplier,
        image_input_price: perTokenToMTok(p.image_input_price),
        image_output_price: perTokenToMTok(p.image_output_price),
        per_request_price: p.per_request_price,
        intervals: apiIntervalsToForm(p.intervals || []),
        time_pricing: apiTimePricingToForm(p.time_pricing),
        video_pricing: apiVideoPricingToForm(p.video_pricing),
      } as PricingFormEntry))

    const fc = channel.features_config
    const wsEmulation = fc?.web_search_emulation as Record<string, boolean> | undefined
    const webSearchEnabled = wsEmulation?.[platform] === true
    const codexImageGenerationBridge = fc?.codex_image_generation_bridge as Record<string, boolean> | undefined
    const codexImageGenerationBridgeEnabled = codexImageGenerationBridge?.[platform] === true
    const bedrockCCCompatEnabled = fc?.bedrock_cc_compat === true

    sections.push({
      _uid: createDraftUid('section'),
      platform,
      enabled: true,
      collapsed: false,
      group_ids: groupIds,
      model_mapping: { ...mapping },
      model_pricing: pricing,
      web_search_emulation: webSearchEnabled,
      codex_image_generation_bridge: codexImageGenerationBridgeEnabled,
      bedrock_cc_compat: platform === 'anthropic' && bedrockCCCompatEnabled,
      account_stats_pricing_rules: [],
    })
  }

  return sections
}

function distributeRulesToPlatforms(apiRules: AccountStatsPricingRule[]) {
  const groupPlatformMap = new Map<number, GroupPlatform>()
  for (const g of props.groups) {
    groupPlatformMap.set(g.id, g.platform)
  }

  for (const apiRule of apiRules) {
    const platforms = new Set<GroupPlatform>()
    for (const gid of apiRule.group_ids || []) {
      const p = groupPlatformMap.get(gid)
      if (p && p !== 'composite') platforms.add(p)
    }
    if (platforms.size === 0 && apiRule.pricing?.length > 0) {
      const p = apiRule.pricing[0].platform as GroupPlatform | undefined
      if (p) platforms.add(p)
    }
    const targetPlatform = platforms.size >= 1 ? [...platforms][0] : null
    if (!targetPlatform) continue

    const section = form.platforms.find(s => s.platform === targetPlatform)
    if (!section) continue

    // Preserve all valid positive group_ids (even if options lag or haven't hydrated yet)
    // and only strip invalid/non-positive or duplicate values; deleted bindings are filtered server-side.
    const ruleGroupIds = Array.from(
      new Set(
        (apiRule.group_ids || [])
          .map(Number)
          .filter((gid) => Number.isInteger(gid) && gid > 0),
      ),
    )

    const formRule: FormPricingRule = {
      _uid: createDraftUid('rule'),
      name: apiRule.name || '',
      group_ids: ruleGroupIds,
      account_ids: Array.from(
        new Set(
          (apiRule.account_ids || [])
            .map(Number)
            .filter((aid) => Number.isInteger(aid) && aid > 0),
        ),
      ),
      pricing: (apiRule.pricing || []).map(p => ({
        _uid: createDraftUid('pricing'),
        models: [...(p.models || [])],
        billing_mode: p.billing_mode,
        pricing_currency: 'USD',
        cny_exchange_rate: null,
        input_price: perTokenToMTok(p.input_price),
        output_price: perTokenToMTok(p.output_price),
        cache_write_price: perTokenToMTok(p.cache_write_price),
        cache_write_1h_price: perTokenToMTok(p.cache_write_1h_price),
        cache_write_12h_price: perTokenToMTok(p.cache_write_12h_price),
        cache_read_price: perTokenToMTok(p.cache_read_price),
        image_input_price: perTokenToMTok(p.image_input_price),
        image_output_price: perTokenToMTok(p.image_output_price),
        per_request_price: p.per_request_price,
        intervals: apiIntervalsToForm(p.intervals || []),
        time_pricing: createDefaultTimePricingForm(),
        video_pricing: createDefaultVideoPricingForm(),
      } as PricingFormEntry)),
    }
    section.account_stats_pricing_rules.push(formRule)
  }
}

async function populateRuleAccountNameCache(sessionToken: number) {
  if (!props.adapter.getAccountLabel) return
  const allAccountIds = new Set<number>()
  for (const section of form.platforms) {
    for (const rule of section.account_stats_pricing_rules) {
      for (const id of rule.account_ids) {
        allAccountIds.add(id)
      }
    }
  }
  if (allAccountIds.size === 0) return

  const ids = [...allAccountIds]
  const results = await Promise.allSettled(
    ids.map(id => props.adapter.getAccountLabel!(id)),
  )
  if (sessionToken !== dialogSessionToken.value) return
  for (let i = 0; i < ids.length; i++) {
    const result = results[i]
    if (result.status === 'fulfilled' && result.value) {
      ruleAccountNameCache.value[ids[i]] = result.value.name
    }
  }
}

function resetForm() {
  dialogSessionToken.value++
  syncingSectionUids.clear()
  syncingTimePricingSectionUids.clear()
  fillingDomesticPricingSectionUids.clear()
  form.name = ''
  form.description = ''
  form.status = 'active'
  form.restrict_models = false
  form.expose_response_model = false
  form.billing_model_source = 'channel_mapped'
  form.platforms = []
  form.apply_pricing_to_account_stats = false
  form.domestic_default_pricing_enabled = false
  form.domestic_cny_exchange_rate = ''
  form.domestic_official_peak_enabled = false
  form.auto_sync_group_models_pricing = false
  domesticDefaultsTouched.value = false
  domesticRateTouched.value = false
  activeTab.value = 'basic'
  ruleAccountSearchRunner.clearAll()
  clearAllRuleAccountSearchState()
  ruleAccountNameCache.value = {}
}

async function initFormFromChannel(channel: Channel | null) {
  resetForm()
  if (!channel) return
  const sessionToken = dialogSessionToken.value
  form.name = channel.name
  form.description = channel.description || ''
  form.status = channel.status
  form.restrict_models = channel.restrict_models || false
  form.expose_response_model = allowPlatformFeatureToggles.value && channel.features_config?.expose_response_model === true
  form.billing_model_source = channel.billing_model_source || 'channel_mapped'
  form.apply_pricing_to_account_stats = channel.apply_pricing_to_account_stats || false
  form.domestic_default_pricing_enabled = channel.domestic_default_pricing_enabled === true
  form.domestic_cny_exchange_rate = channel.domestic_cny_exchange_rate != null ? String(channel.domestic_cny_exchange_rate) : ''
  form.domestic_official_peak_enabled = channel.domestic_official_peak_enabled === true
  form.auto_sync_group_models_pricing = Boolean(channel.features_config?.auto_sync_group_models_pricing)
  domesticDefaultsTouched.value = true
  domesticRateTouched.value = true
  form.platforms = apiToForm(channel)
  if (allowAccountStatsRules.value) {
    distributeRulesToPlatforms(channel.account_stats_pricing_rules || [])
    await populateRuleAccountNameCache(sessionToken)
  }
}

let hydratedGroupsVersion: number | null = null
let globalListenersAttached = false

function attachGlobalListeners() {
  if (globalListenersAttached || typeof document === 'undefined' || typeof window === 'undefined') return
  globalListenersAttached = true
  document.addEventListener('click', handleRuleAccountClickOutside)
  window.addEventListener('resize', updateAllOpenRuleAccountDropdowns)
  window.addEventListener('scroll', updateAllOpenRuleAccountDropdowns, true)
}

function detachGlobalListeners() {
  if (!globalListenersAttached || typeof document === 'undefined' || typeof window === 'undefined') return
  globalListenersAttached = false
  document.removeEventListener('click', handleRuleAccountClickOutside)
  window.removeEventListener('resize', updateAllOpenRuleAccountDropdowns)
  window.removeEventListener('scroll', updateAllOpenRuleAccountDropdowns, true)
}

watch(
  [() => props.show, () => props.channel],
  ([show, channel]) => {
    if (show) {
      attachGlobalListeners()
      hydratedGroupsVersion = props.groupsReady ? props.groupsVersion : null
      void initFormFromChannel(channel)
    } else {
      detachGlobalListeners()
      hydratedGroupsVersion = null
      resetForm()
    }
  },
  { immediate: true },
)

watch(
  [() => props.groupsReady, () => props.groupsVersion, () => props.groups],
  ([ready, version]) => {
    if (!props.show || !props.channel || !ready) return
    if (hydratedGroupsVersion !== version) {
      hydratedGroupsVersion = version
      const sessionToken = dialogSessionToken.value
      form.platforms = apiToForm(props.channel)
      if (allowAccountStatsRules.value) {
        distributeRulesToPlatforms(props.channel.account_stats_pricing_rules || [])
        void populateRuleAccountNameCache(sessionToken)
      }
    }
  },
)

function closeDialog() {
  emit('close')
}

async function handleSubmit() {
  if (
    submitting.value ||
    props.readOnly ||
    props.groupsLoading ||
    !props.groupsReady ||
    syncingTimePricingSectionUids.size > 0 ||
    fillingDomesticPricingSectionUids.size > 0
  ) return
  if (!form.name.trim()) {
    activeTab.value = 'basic'
    appStore.showError(t('admin.channels.nameRequired', 'Please enter a channel name'))
    await nextTick()
    const nameInput = nameInputRef.value
    const el = nameInput?.input ?? (nameInput?.$el?.querySelector?.('input') as HTMLInputElement | null | undefined)
    el?.focus()
    el?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
    return
  }

  for (const section of form.platforms.filter(s => s.enabled)) {
    if (section.group_ids.length === 0) {
      const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
      appStore.showError(t('admin.channels.noGroupsSelected', { platform: platformLabel }))
      activeTab.value = section.platform
      return
    }
    for (const entry of section.model_pricing) {
      if (entry.models.length === 0) {
        const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
        appStore.showError(t('admin.channels.emptyModelsInPricing', { platform: platformLabel }))
        activeTab.value = section.platform
        return
      }
    }
  }

  if (
    form.restrict_models &&
    form.status !== 'disabled' &&
    !form.domestic_default_pricing_enabled &&
    !hasAnyExplicitPricingRule.value
  ) {
    appStore.showError(t('admin.channels.form.restrictModelsEmptyPricingError'))
    activeTab.value = enabledPlatformSections.value[0]?.platform ?? 'basic'
    return
  }

  for (const section of form.platforms.filter(s => s.enabled)) {
    const allModels: string[] = []
    for (const entry of section.model_pricing) {
      allModels.push(...entry.models)
    }
    const pricingConflict = findModelConflict(allModels)
    if (pricingConflict) {
      appStore.showError(
        t('admin.channels.modelConflict',
          { model1: pricingConflict[0], model2: pricingConflict[1] }),
      )
      activeTab.value = section.platform
      return
    }
    const mappingKeys = Object.keys(section.model_mapping)
    if (mappingKeys.length > 0) {
      const mappingConflict = findModelConflict(mappingKeys)
      if (mappingConflict) {
        appStore.showError(
          t('admin.channels.mappingConflict',
            { model1: mappingConflict[0], model2: mappingConflict[1] }),
        )
        activeTab.value = section.platform
        return
      }
    }
  }

  if (form.domestic_cny_exchange_rate !== '' && form.domestic_cny_exchange_rate !== null) {
    const rate = Number(form.domestic_cny_exchange_rate)
    if (!Number.isFinite(rate) || rate <= 0 || rate > 1000) {
      activeTab.value = 'basic'
      appStore.showError(t('admin.channels.form.invalidCnyExchangeRate'))
      return
    }
  }

  for (const section of form.platforms.filter(s => s.enabled)) {
    for (const entry of section.model_pricing) {
      if (entry.models.length === 0) continue
      if (entry.pricing_currency === 'CNY' && entry.cny_exchange_rate != null && entry.cny_exchange_rate !== '') {
        const rate = Number(entry.cny_exchange_rate)
        if (!Number.isFinite(rate) || rate <= 0 || rate > 1000) {
          appStore.showError(t('admin.channels.form.invalidCnyExchangeRate'))
          activeTab.value = section.platform
          return
        }
      }
      const hasCatchAllVideoTier =
        entry.billing_mode === 'video' &&
        (entry.video_pricing?.duration_tiers?.some(
          tier =>
            tier.resolution.trim() === '' &&
            (tier.duration_seconds == null || tier.duration_seconds === '' || Number(tier.duration_seconds) === 0) &&
            tier.with_audio === 'any' &&
            tier.price != null &&
            tier.price !== '',
        ) ?? false)
      const hasInputMediaVideoPricing =
        entry.billing_mode === 'video' &&
        ((entry.video_pricing?.input_image_price != null && entry.video_pricing.input_image_price !== '') ||
          Object.keys(entry.video_pricing?.input_video_prices ?? {}).length > 0)
      if ((entry.billing_mode === 'per_request' || entry.billing_mode === 'image' || entry.billing_mode === 'video') &&
          (entry.per_request_price == null || entry.per_request_price === '') &&
          (!entry.intervals || entry.intervals.length === 0) &&
          !hasCatchAllVideoTier &&
          !hasInputMediaVideoPricing) {
        appStore.showError(t('admin.channels.form.perRequestPriceRequired'))
        activeTab.value = section.platform
        return
      }
      const videoErr = validateVideoPricing(entry.billing_mode, entry.video_pricing, t)
      if (videoErr) {
        const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
        const modelLabel = entry.models.join(', ') || t('admin.channels.form.unnamed')
        appStore.showError(`${platformLabel} - ${modelLabel}: ${videoErr}`)
        activeTab.value = section.platform
        return
      }
    }
  }

  for (const section of form.platforms.filter(s => s.enabled)) {
    for (const entry of section.model_pricing) {
      if (!isValidPositiveMultiplier(entry.fast_multiplier) ||
          !isValidPositiveMultiplier(entry.flex_multiplier) ||
          !isValidPositiveMultiplier(entry.ultrafast_multiplier) ||
          !isValidPositiveMultiplier(entry.max_reasoning_effort_multiplier)) {
        const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
        const modelLabel = entry.models.join(', ') || t('admin.channels.form.unnamed')
        appStore.showError(`${platformLabel} - ${modelLabel}: ${t('admin.channels.form.multiplierPositive')}`)
        activeTab.value = section.platform
        return
      }
      if (!entry.intervals || entry.intervals.length === 0) continue
      const intervalErr = validateIntervals(entry.intervals, entry.billing_mode, t)
      if (intervalErr) {
        const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
        const modelLabel = entry.models.join(', ') || t('admin.channels.form.unnamed')
        appStore.showError(`${platformLabel} - ${modelLabel}: ${intervalErr}`)
        activeTab.value = section.platform
        return
      }
    }
  }

  for (const section of form.platforms.filter(s => s.enabled)) {
    for (const entry of section.model_pricing) {
      const timePricingError = validateTimePricing(entry.time_pricing, t)
      if (timePricingError) {
        const platformLabel = t('admin.groups.platforms.' + section.platform, section.platform)
        const modelLabel = entry.models.join(', ') || t('admin.channels.form.unnamed')
        appStore.showError(`${platformLabel} - ${modelLabel}: ${timePricingError}`)
        activeTab.value = section.platform
        return
      }
    }
  }

  const domesticRateValue = toNullableNumber(form.domestic_cny_exchange_rate)
  const { group_ids, model_pricing, model_mapping, features_config } = formToAPI()
  const saveSessionToken = dialogSessionToken.value
  const targetChannel = props.channel

  submittingSessionToken.value = saveSessionToken
  try {
    if (targetChannel) {
      const req: UpdateChannelRequest = {
        name: form.name.trim(),
        description: form.description.trim(),
        status: form.status,
        group_ids,
        model_pricing,
        model_mapping: Object.keys(model_mapping).length > 0 ? model_mapping : {},
        billing_model_source: form.billing_model_source,
        restrict_models: form.restrict_models,
        features_config,
        domestic_default_pricing_enabled: form.domestic_default_pricing_enabled,
        domestic_cny_exchange_rate: domesticRateValue,
        domestic_official_peak_enabled: form.domestic_official_peak_enabled,
        ...(allowAccountStatsRules.value
          ? {
              apply_pricing_to_account_stats: form.apply_pricing_to_account_stats,
              account_stats_pricing_rules: accountStatsRulesToAPI(),
            }
          : {}),
      }
      await props.adapter.updateChannel(targetChannel.id, req)
      appStore.showSuccess(t('admin.channels.updateSuccess', 'Channel updated'))
    } else {
      const req: CreateChannelRequest = {
        name: form.name.trim(),
        description: form.description.trim() || undefined,
        group_ids,
        model_pricing,
        model_mapping: Object.keys(model_mapping).length > 0 ? model_mapping : {},
        billing_model_source: form.billing_model_source,
        restrict_models: form.restrict_models,
        features_config,
        domestic_default_pricing_enabled: form.domestic_default_pricing_enabled,
        domestic_cny_exchange_rate: domesticRateValue,
        domestic_official_peak_enabled: form.domestic_official_peak_enabled,
        ...(allowAccountStatsRules.value
          ? {
              apply_pricing_to_account_stats: form.apply_pricing_to_account_stats,
              account_stats_pricing_rules: accountStatsRulesToAPI(),
            }
          : {}),
      }
      await props.adapter.createChannel(req)
      appStore.showSuccess(t('admin.channels.createSuccess', 'Channel created'))
    }
    emit('saved')
    if (saveSessionToken === dialogSessionToken.value && props.show) {
      emit('close')
    }
  } catch (error: unknown) {
    appStore.showError(formatAdapterError(
      error,
      targetChannel
        ? t('admin.channels.updateError', 'Failed to update channel')
        : t('admin.channels.createError', 'Failed to create channel'),
    ))
  } finally {
    if (submittingSessionToken.value === saveSessionToken) {
      submittingSessionToken.value = null
    }
  }
}

onMounted(() => {
  if (props.show) {
    attachGlobalListeners()
  }
})

onUnmounted(() => {
  dialogSessionToken.value++
  syncingSectionUids.clear()
  detachGlobalListeners()
  ruleAccountSearchRunner.clearAll()
  clearAllRuleAccountSearchState()
})
</script>

<style scoped>
@reference "../../../style.css";
.channel-dialog-body {
  display: flex;
  flex-direction: column;
  height: 70dvh;
  min-height: min(400px, 60dvh);
}
</style>

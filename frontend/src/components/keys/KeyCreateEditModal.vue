<template>
  <BaseDialog
    :show="showCreateModal || showEditModal"
    :title="showEditModal ? t('keys.editKey') : t('keys.createKey')"
    :description="createDialogDescription"
    width="normal"
    @close="emit('close')"
  >
    <form id="key-form" class="space-y-5" @submit.prevent="emit('submit')">
      <!-- 创建：开了 TOTP / Passkey 的账号分两步（填信息 → 身份校验），其余账号只有一步，直接创建；
           编辑保持原有单页流程。Quiet 步骤头（和注册页同一套）两步都显示；原来的文字面包屑放在第一步容器里，
           第二步就看不到了。步骤头只在确认需要校验之后才出现：绝大多数账号不需要，不能让它每次先闪一下再消失。 -->
      <QuietStepHead
        v-if="showCreateFlow && requiresCreateVerification"
        :current="createStep"
        :total="2"
        :label="t('auth.stepProgress', { current: createStep, total: 2 })"
        data-test="key-create-steps"
      />
      <div
        v-show="showEditModal || createStep === 1"
        :class="['space-y-5', showCreateFlow ? 'key-step-pane' : '']"
      >
        <UFormField
          :label="t('keys.nameLabel')"
          required
          size="lg"
          :error="nameError"
          :class="{ 'key-field-nudge': nudge && nameError }"
          data-test="key-field-name"
        >
          <UInput
            ref="nameInputRef"
            v-model="formData.name"
            type="text"
            name="api-key-name"
            autocomplete="off"
            data-lpignore="true"
            data-1p-ignore="true"
            required
            :color="nameError ? 'error' : undefined"
            :highlight="!!nameError"
            size="lg"
            :ui="{ base: 'py-[11px]' }"
            class="w-full"
            :placeholder="t('keys.namePlaceholder')"
            data-tour="key-form-name"
          />
        </UFormField>

        <fieldset>
          <legend class="mb-1.5 text-sm font-medium text-default">{{ t('keys.providerLabel') }}</legend>
          <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <label
              v-for="provider in keyProviders"
              :key="provider.value"
              class="relative min-w-0"
              :title="!availableKeyProviders.has(provider.value) ? t('keys.providerNoAvailableGroup') : undefined"
            >
              <input
                type="radio"
                name="key-provider"
                :value="provider.value"
                :checked="activeKeyProvider === provider.value"
                :disabled="!availableKeyProviders.has(provider.value)"
                class="peer sr-only"
                @change="emit('select-provider', provider.value)"
              />
              <span class="flex min-h-24 flex-col items-center justify-center gap-1.5 rounded-lg border border-accented bg-default px-2 py-3 text-sm font-semibold text-highlighted transition-colors peer-enabled:cursor-pointer [@media(hover:hover)_and_(pointer:fine)]:hover:peer-enabled:border-primary/60 peer-checked:border-primary peer-checked:bg-primary/10 peer-checked:ring-1 peer-checked:ring-primary peer-focus-visible:outline-solid peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-primary peer-disabled:cursor-not-allowed peer-disabled:opacity-55">
                <span class="flex h-8 items-center justify-center gap-1" aria-hidden="true">
                  <span
                    v-for="platform in provider.icons"
                    :key="platform"
                    :class="['flex h-8 w-8 items-center justify-center rounded-lg', platformBadgeLightClass(platform)]"
                  >
                    <PlatformIcon :platform="platform" size="lg" />
                  </span>
                </span>
                <span class="max-w-full wrap-break-word text-center">{{ provider.label }}</span>
                <span
                  v-if="!availableKeyProviders.has(provider.value)"
                  class="max-w-full text-center text-[11px] font-normal leading-tight text-muted"
                  data-test="key-provider-disabled-reason"
                >
                  {{ t('keys.providerNoAvailableGroup') }}
                </span>
              </span>
              <span
                v-if="activeKeyProvider === provider.value"
                class="pointer-events-none absolute right-1.5 top-1.5 flex h-4 w-4 items-center justify-center rounded-full bg-primary text-inverted"
                aria-hidden="true"
              >
                <UIcon name="i-kubai-check" class="size-3" />
              </span>
            </label>
          </div>
        </fieldset>

        <UFormField
          :label="t('keys.groupLabel')"
          :required="groupIsRequired"
          size="lg"
          :error="groupError"
          :class="{ 'key-field-nudge': nudge && groupError }"
          data-test="key-field-group"
        >
          <template #hint>
            <div class="inline-flex items-center gap-1">
              <USwitch
                v-model="formData.smart_routing"
                :label="t('keys.smartRouting')"
                size="sm"
                data-test="key-smart-routing"
              />
              <HelpTooltip
                trigger="auto"
                side="bottom"
                width-class="w-72"
                :content="t('keys.smartRoutingHint')"
                :aria-label="t('keys.smartRouting')"
              />
            </div>
          </template>
          <div v-if="formData.smart_routing" class="space-y-3" data-test="smart-routing-editor">
            <!-- 主路由始终可见，其余路由收进下面的 Disclosure，避免一开表单就铺满整屏。 -->
            <div
              v-if="formData.group_ids.length > 0"
              class="flex items-center gap-2 rounded-lg bg-elevated/40 px-3 py-2 ring ring-default"
              data-test="smart-route-primary"
            >
              <span class="shrink-0 text-xs font-medium text-muted">
                {{ t('keys.smartRoutingPrimaryRoute') }}
              </span>
              <div class="min-w-0 flex-1">
                <GroupBadge
                  v-if="smartRouteBadgeProps(formData.group_ids[0])"
                  v-bind="smartRouteBadgeProps(formData.group_ids[0])!"
                />
                <span v-else class="text-sm text-muted">#{{ formData.group_ids[0] }}</span>
              </div>
              <UButton
                icon="i-kubai-arrow-down"
                type="button"
                color="neutral"
                variant="ghost"
                size="xs"
                square
                :disabled="formData.group_ids.length < 2"
                :aria-label="t('keys.smartRoutingMoveDown')"
                data-test="smart-route-primary-down"
                @click="emit('move-smart-route', 0, 1)"
              />
              <UButton
                icon="i-kubai-x"
                type="button"
                color="error"
                variant="ghost"
                size="xs"
                square
                :aria-label="t('keys.smartRoutingRemove')"
                data-test="smart-route-primary-remove"
                @click="emit('remove-smart-route', 0)"
              />
            </div>

            <!-- 其余分组：默认折叠，展开后按顺序显示完整候选路由。 -->
            <UCollapsible
              v-if="formData.group_ids.length > 1"
              :open="smartRoutesOpen"
              data-test="smart-routes-collapsible"
              @update:open="emit('update:smartRoutesOpen', $event)"
            >
              <UButton
                type="button"
                color="neutral"
                variant="outline"
                block
                trailing-icon="i-kubai-chevron-down"
                :label="t('keys.smartRoutingOtherRoutes', { count: formData.group_ids.length - 1 })"
                :ui="{ trailingIcon: 'transition-transform duration-200 ease-out motion-reduce:transition-none group-data-[state=open]:rotate-180' }"
                data-test="smart-routes-toggle"
              />
              <template #content>
                <div class="mt-2 space-y-2" data-test="smart-routes-list">
                  <div
                    v-for="(groupId, offset) in formData.group_ids.slice(1)"
                    :key="`${groupId}-${offset + 1}`"
                    class="flex items-center gap-2 rounded-lg px-3 py-2 ring ring-default"
                    data-test="smart-route-item"
                  >
                    <span class="shrink-0 text-xs text-muted">{{ t('keys.smartRoutingRoute') }} {{ offset + 2 }}</span>
                    <div class="min-w-0 flex-1">
                      <GroupBadge
                        v-if="smartRouteBadgeProps(groupId)"
                        v-bind="smartRouteBadgeProps(groupId)!"
                      />
                      <span v-else class="text-sm text-muted">#{{ groupId }}</span>
                    </div>
                    <UButton
                      icon="i-kubai-arrow-up"
                      type="button"
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      square
                      :aria-label="t('keys.smartRoutingMoveUp')"
                      data-test="smart-route-up"
                      @click="emit('move-smart-route', offset + 1, -1)"
                    />
                    <UButton
                      icon="i-kubai-arrow-down"
                      type="button"
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      square
                      :aria-label="t('keys.smartRoutingMoveDown')"
                      data-test="smart-route-down"
                      @click="emit('move-smart-route', offset + 1, 1)"
                    />
                    <UButton
                      icon="i-kubai-x"
                      type="button"
                      color="error"
                      variant="ghost"
                      size="xs"
                      square
                      :aria-label="t('keys.smartRoutingRemove')"
                      data-test="smart-route-remove"
                      @click="emit('remove-smart-route', offset + 1)"
                    />
                  </div>
                </div>
              </template>
            </UCollapsible>

            <Select
              :model-value="null"
              :options="smartRoutingAddOptions"
              :placeholder="t('keys.smartRoutingAdd')"
              :error="!!groupError"
              :searchable="true"
              :search-placeholder="t('keys.searchGroup')"
              data-test="smart-route-add"
              @update:model-value="emit('add-smart-route', $event)"
            >
              <!-- 候选分组与普通分组下拉共用同一套富样式行：平台图标 + 分组名 + 倍率徽标 + 描述。 -->
              <template #option="{ option, selected }">
                <GroupOptionItem v-bind="groupOptionRowProps(option as unknown as GroupOption, selected)" />
              </template>
            </Select>
            <p v-if="formData.group_ids.length === 0" class="text-xs text-muted">{{ t('keys.smartRoutingEmpty') }}</p>
          </div>
          <Select
            v-else
            v-model="formData.group_id"
            :options="providerGroupOptions"
            :placeholder="t('keys.selectGroup')"
            :error="!!groupError"
            :searchable="true"
            :search-placeholder="t('keys.searchGroup')"
            data-tour="key-form-group"
          >
            <template #selected="{ option }">
              <div v-if="option" class="flex min-w-0 flex-wrap items-center gap-1.5">
                <GroupBadge
                  :name="(option as unknown as GroupOption).label"
                  :platform="(option as unknown as GroupOption).platform"
                  :subscription-type="(option as unknown as GroupOption).subscriptionType"
                  :rate-multiplier="(option as unknown as GroupOption).rate"
                  :user-rate-multiplier="(option as unknown as GroupOption).userRate"
                  :peak-rate-enabled="(option as unknown as GroupOption).peakRateEnabled"
                  :peak-start="(option as unknown as GroupOption).peakStart"
                  :peak-end="(option as unknown as GroupOption).peakEnd"
                  :peak-rate-multiplier="(option as unknown as GroupOption).peakRateMultiplier"
                />
                <UBadge
                  v-if="(option as unknown as GroupOption).selfOperatedFundingMode === 'bonus_only'"
                  color="success"
                  variant="subtle"
                  size="xs"
                >
                  {{ t('keys.fundingModeBonusOnly') }}
                </UBadge>
              </div>
              <span v-else class="text-dimmed">{{ t('keys.selectGroup') }}</span>
            </template>
            <template #option="{ option, selected }">
              <GroupOptionItem v-bind="groupOptionRowProps(option as unknown as GroupOption, selected)" />
            </template>
          </Select>
          <p
            v-if="!showEditModal && groupsLoaded && !hasAvailableGroups"
            class="mt-2 text-xs text-warning"
            data-test="key-no-available-groups-hint"
          >
            {{ t('keys.createWithoutGroupHint') }}
          </p>
        </UFormField>

        <!-- 创建时只露出名称 / 提供商 / 分组，其余低频高级设置收进「更多设置」折叠面板；
             编辑保持原样全部展开。内容用 v-show 保持挂载：字段状态、校验和现有选择器都不受折叠影响。 -->
        <button
          v-if="!showEditModal"
          type="button"
          class="key-more-toggle rounded-xl border border-default/80 bg-elevated/35 px-3 py-2.5"
          :aria-expanded="createAdvancedOpen"
          aria-controls="key-advanced-settings"
          data-test="key-advanced-toggle"
          @click="emit('update:createAdvancedOpen', !createAdvancedOpen)"
        >
          <UIcon
            name="i-kubai-chevron-down"
            class="key-more-chevron size-4 shrink-0"
            :class="createAdvancedOpen ? 'rotate-180' : ''"
          />
          <span class="shrink-0 whitespace-nowrap font-medium text-highlighted">{{ t('keys.createStep.moreSettings') }}</span>
          <span class="min-w-0 flex-1 truncate text-xs text-muted">{{ t('keys.createStep.moreSettingsHint') }}</span>
          <UBadge
            v-if="activeAdvancedCount > 0"
            color="primary"
            variant="subtle"
            size="xs"
            class="shrink-0 tabular-nums"
            data-test="key-advanced-active-count"
          >
            {{ activeAdvancedCount }}
          </UBadge>
        </button>
        <Transition
          :css="false"
          @enter="onAdvancedEnter"
          @leave="onAdvancedLeave"
          @enter-cancelled="cancelCollapseMotion"
          @leave-cancelled="cancelCollapseMotion"
        >
          <div
            id="key-advanced-settings"
            v-show="showEditModal || createAdvancedOpen"
            class="space-y-4 rounded-xl border border-default/70 bg-elevated/20 p-4 divide-y divide-default/60"
            data-test="key-advanced-settings"
          >
            <!-- Custom Key Section (only for create) -->
            <div v-if="!showEditModal" class="space-y-3 pt-4 first:pt-0">
              <div class="flex items-center justify-between gap-4">
                <div class="flex items-center gap-1">
                  <span id="key-custom-key-label" class="text-sm font-medium text-default">{{ t('keys.customKeyLabel') }}</span>
                  <HelpTooltip
                    trigger="auto"
                    side="bottom"
                    :content="t('keys.customKeyHint')"
                    :aria-label="t('keys.customKeyLabel')"
                  />
                </div>
                <Toggle v-model="formData.use_custom_key" aria-labelledby="key-custom-key-label" />
              </div>
              <UFormField
                v-if="formData.use_custom_key"
                size="lg"
                :error="customKeyError || undefined"
              >
                <UInput
                  v-model="formData.custom_key"
                  type="text"
                  size="lg"
                  class="w-full"
                  :ui="{ base: 'font-mono py-[11px]' }"
                  :placeholder="t('keys.customKeyPlaceholder')"
                />
              </UFormField>
            </div>

            <div v-if="showEditModal" class="pt-4 first:pt-0">
              <HintFormField
                :label="t('keys.statusLabel')"
                :hint="
                  selectedKey?.status === 'disabled'
                    ? (selectedKey.disable_reason?.trim()
                      ? t('keys.disabledReasonWithText', { reason: selectedKey.disable_reason.trim() })
                      : t('keys.disabledByAdminHint'))
                    : undefined
                "
                keep-hint-visible
                size="lg"
              >
                <Select
                  v-model="formData.status"
                  :options="statusOptions"
                  :disabled="selectedKey?.status === 'disabled'"
                  :placeholder="t('keys.selectStatus')"
                />
              </HintFormField>
            </div>

            <!-- IP Restriction Section -->
            <div class="space-y-3 pt-4 first:pt-0">
              <div class="flex items-center justify-between gap-4">
                <span id="key-ip-restriction-label" class="text-sm font-medium text-default">{{ t('keys.ipRestriction') }}</span>
                <Toggle v-model="formData.enable_ip_restriction" aria-labelledby="key-ip-restriction-label" />
              </div>

              <div v-if="formData.enable_ip_restriction" class="space-y-4 pt-1">
                <HintFormField :label="t('keys.ipWhitelist')" :hint="t('keys.ipWhitelistHint')" size="lg">
                  <UTextarea
                    v-model="formData.ip_whitelist"
                    :rows="3"
                    size="lg"
                    class="w-full"
                    :ui="{ base: 'font-mono text-sm' }"
                    :placeholder="t('keys.ipWhitelistPlaceholder')"
                  />
                  <IpWhitelistAssist v-model="formData.ip_whitelist" class="mt-2" />
                </HintFormField>
                <HintFormField :label="t('keys.ipBlacklist')" :hint="t('keys.ipBlacklistHint')" size="lg">
                  <UTextarea
                    v-model="formData.ip_blacklist"
                    :rows="3"
                    size="lg"
                    class="w-full"
                    :ui="{ base: 'font-mono text-sm' }"
                    :placeholder="t('keys.ipBlacklistPlaceholder')"
                  />
                  <div class="mt-3">
                    <div class="flex items-center justify-between gap-4">
                      <div class="flex items-center gap-1">
                        <span id="key-auto-block-datacenter-ips-label" class="text-sm font-medium text-default">
                          {{ t('keys.autoBlockDatacenterIPs') }}
                        </span>
                        <HelpTooltip
                          trigger="auto"
                          side="bottom"
                          :content="t('keys.autoBlockDatacenterIPsHint')"
                          :aria-label="t('keys.autoBlockDatacenterIPs')"
                        />
                      </div>
                      <USwitch
                        v-model="formData.auto_block_datacenter_ips"
                        aria-labelledby="key-auto-block-datacenter-ips-label"
                        data-test="key-auto-block-datacenter-ips"
                      />
                    </div>
                  </div>
                </HintFormField>
              </div>
            </div>

            <!-- Quota Limit Section -->
            <div class="space-y-4 pt-4 first:pt-0">
              <HintFormField :label="t('keys.quotaLimit')" :hint="t('keys.quotaAmountHint')" size="lg">
                <UInput
                  v-model.number="formData.quota"
                  type="number"
                  step="0.01"
                  min="0"
                  size="lg"
                  :ui="{ base: 'py-[11px]' }"
                  class="w-full"
                  :placeholder="t('keys.quotaAmountPlaceholder')"
                >
                  <template #leading><span class="text-sm text-muted">$</span></template>
                </UInput>
              </HintFormField>

              <!-- Quota used display (only in edit mode) -->
              <UFormField v-if="showEditModal && selectedKey && selectedKey.quota > 0" :label="t('keys.quotaUsed')" size="lg">
                <div class="flex items-center gap-2">
                  <div class="flex-1 rounded-md bg-elevated px-3 py-2 text-sm tabular-nums">
                    <span class="font-medium text-highlighted">
                      ${{ selectedKey.quota_used?.toFixed(4) || '0.0000' }}
                    </span>
                    <span class="mx-2 text-dimmed">/</span>
                    <span class="text-muted">
                      ${{ selectedKey.quota?.toFixed(2) || '0.00' }}
                    </span>
                  </div>
                  <UButton
                    color="neutral"
                    variant="outline"
                    size="lg"
                    :title="t('keys.resetQuotaUsed')"
                    @click="emit('confirm-reset-quota')"
                  >
                    {{ t('keys.reset') }}
                  </UButton>
                </div>
              </UFormField>
            </div>

            <!-- Rate Limit Section -->
            <div class="space-y-3 pt-4 first:pt-0">
              <div class="flex items-center justify-between gap-4">
                <div class="flex items-center gap-1">
                  <span id="key-rate-limit-label" class="text-sm font-medium text-default">{{ t('keys.rateLimitSection') }}</span>
                  <HelpTooltip
                    trigger="auto"
                    side="bottom"
                    :content="t('keys.rateLimitHint')"
                    :aria-label="t('keys.rateLimitSection')"
                  />
                </div>
                <Toggle v-model="formData.enable_rate_limit" aria-labelledby="key-rate-limit-label" />
              </div>

              <div v-if="formData.enable_rate_limit" class="space-y-4">
                <!-- 5-Hour Limit -->
                <UFormField :label="t('keys.rateLimit5h')" size="lg">
                  <UInput v-model.number="formData.rate_limit_5h" type="number" step="0.01" min="0" size="lg" :ui="{ base: 'py-[11px]' }" class="w-full" :placeholder="'0'">
                    <template #leading><span class="text-sm text-muted">$</span></template>
                  </UInput>
                  <!-- Usage info (edit mode only) -->
                  <div v-if="showEditModal && selectedKey && selectedKey.rate_limit_5h > 0" class="mt-2">
                    <div class="rounded-md bg-elevated px-3 py-2 text-sm tabular-nums">
                      <span
                        :class="[
                          'font-medium',
                          selectedKey.usage_5h >= selectedKey.rate_limit_5h ? 'text-error' :
                          selectedKey.usage_5h >= selectedKey.rate_limit_5h * 0.8 ? 'text-warning' :
                          'text-highlighted',
                        ]"
                      >
                        ${{ selectedKey.usage_5h?.toFixed(4) || '0.0000' }}
                      </span>
                      <span class="mx-2 text-dimmed">/</span>
                      <span class="text-muted">
                        ${{ selectedKey.rate_limit_5h?.toFixed(2) || '0.00' }}
                      </span>
                    </div>
                    <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          selectedKey.usage_5h >= selectedKey.rate_limit_5h ? 'bg-error' :
                          selectedKey.usage_5h >= selectedKey.rate_limit_5h * 0.8 ? 'bg-warning' :
                          'bg-success',
                        ]"
                        :style="{ transform: `scaleX(${Math.min(Math.max(selectedKey.usage_5h / selectedKey.rate_limit_5h, 0), 1)})` }"
                      />
                    </div>
                  </div>
                </UFormField>

                <!-- Daily Limit -->
                <UFormField :label="t('keys.rateLimit1d')" size="lg">
                  <UInput v-model.number="formData.rate_limit_1d" type="number" step="0.01" min="0" size="lg" :ui="{ base: 'py-[11px]' }" class="w-full" :placeholder="'0'">
                    <template #leading><span class="text-sm text-muted">$</span></template>
                  </UInput>
                  <!-- Usage info (edit mode only) -->
                  <div v-if="showEditModal && selectedKey && selectedKey.rate_limit_1d > 0" class="mt-2">
                    <div class="rounded-md bg-elevated px-3 py-2 text-sm tabular-nums">
                      <span
                        :class="[
                          'font-medium',
                          selectedKey.usage_1d >= selectedKey.rate_limit_1d ? 'text-error' :
                          selectedKey.usage_1d >= selectedKey.rate_limit_1d * 0.8 ? 'text-warning' :
                          'text-highlighted',
                        ]"
                      >
                        ${{ selectedKey.usage_1d?.toFixed(4) || '0.0000' }}
                      </span>
                      <span class="mx-2 text-dimmed">/</span>
                      <span class="text-muted">
                        ${{ selectedKey.rate_limit_1d?.toFixed(2) || '0.00' }}
                      </span>
                    </div>
                    <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          selectedKey.usage_1d >= selectedKey.rate_limit_1d ? 'bg-error' :
                          selectedKey.usage_1d >= selectedKey.rate_limit_1d * 0.8 ? 'bg-warning' :
                          'bg-success',
                        ]"
                        :style="{ transform: `scaleX(${Math.min(Math.max(selectedKey.usage_1d / selectedKey.rate_limit_1d, 0), 1)})` }"
                      />
                    </div>
                  </div>
                </UFormField>

                <!-- 7-Day Limit -->
                <UFormField :label="t('keys.rateLimit7d')" size="lg">
                  <UInput v-model.number="formData.rate_limit_7d" type="number" step="0.01" min="0" size="lg" :ui="{ base: 'py-[11px]' }" class="w-full" :placeholder="'0'">
                    <template #leading><span class="text-sm text-muted">$</span></template>
                  </UInput>
                  <!-- Usage info (edit mode only) -->
                  <div v-if="showEditModal && selectedKey && selectedKey.rate_limit_7d > 0" class="mt-2">
                    <div class="rounded-md bg-elevated px-3 py-2 text-sm tabular-nums">
                      <span
                        :class="[
                          'font-medium',
                          selectedKey.usage_7d >= selectedKey.rate_limit_7d ? 'text-error' :
                          selectedKey.usage_7d >= selectedKey.rate_limit_7d * 0.8 ? 'text-warning' :
                          'text-highlighted',
                        ]"
                      >
                        ${{ selectedKey.usage_7d?.toFixed(4) || '0.0000' }}
                      </span>
                      <span class="mx-2 text-dimmed">/</span>
                      <span class="text-muted">
                        ${{ selectedKey.rate_limit_7d?.toFixed(2) || '0.00' }}
                      </span>
                    </div>
                    <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-accented">
                      <div
                        :class="[
                          'h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none',
                          selectedKey.usage_7d >= selectedKey.rate_limit_7d ? 'bg-error' :
                          selectedKey.usage_7d >= selectedKey.rate_limit_7d * 0.8 ? 'bg-warning' :
                          'bg-success',
                        ]"
                        :style="{ transform: `scaleX(${Math.min(Math.max(selectedKey.usage_7d / selectedKey.rate_limit_7d, 0), 1)})` }"
                      />
                    </div>
                  </div>
                </UFormField>

                <!-- Reset Rate Limit button (edit mode only) -->
                <div v-if="showEditModal && selectedKey && (selectedKey.rate_limit_5h > 0 || selectedKey.rate_limit_1d > 0 || selectedKey.rate_limit_7d > 0)">
                  <UButton color="neutral" variant="outline" icon="i-kubai-rotate-ccw" @click="emit('confirm-reset-rate-limit')">
                    {{ t('keys.resetRateLimitUsage') }}
                  </UButton>
                </div>
              </div>
            </div>

            <div class="pt-4 first:pt-0">
              <HintFormField :label="t('keys.concurrencyLimit')" :hint="t('keys.concurrencyLimitHint')" size="lg">
                <UInput v-model.number="formData.concurrency_limit" type="number" min="0" max="100000" step="1" size="lg" :ui="{ base: 'py-[11px]' }" class="w-full" />
              </HintFormField>
            </div>

            <!-- DeepSeek automatic tools -->
            <div v-if="showDeepSeekToolInjection" class="pt-4 first:pt-0">
              <div class="flex items-center justify-between gap-4">
                <div class="flex items-center gap-1">
                  <span id="key-deepseek-tool-injection-label" class="text-sm font-medium text-default">
                    {{ t('keys.deepseekToolInjection') }}
                  </span>
                  <HelpTooltip
                    trigger="auto"
                    side="bottom"
                    width-class="w-72"
                    :content="t('keys.deepseekToolInjectionHint')"
                    :aria-label="t('keys.deepseekToolInjection')"
                  />
                </div>
                <Toggle
                  v-model="formData.deepseek_tool_injection_enabled"
                  aria-labelledby="key-deepseek-tool-injection-label"
                />
              </div>
            </div>

            <!-- Anthropic Cache TTL Override -->
            <div class="pt-4 first:pt-0">
              <HintFormField :label="t('keys.anthropicCacheTtlMode')" :hint="t('keys.anthropicCacheTtlModeHint')" hint-width-class="w-72" size="lg">
                <Select
                  v-model="formData.anthropic_cache_ttl_mode"
                  :options="[
                    { value: 'inherit', label: t('keys.anthropicCacheTtlInherit'), icon: 'i-kubai-sparkles' },
                    { value: 'off', label: t('keys.anthropicCacheTtlOff'), icon: 'i-kubai-circle-slash' },
                    { value: '1h', label: t('keys.anthropicCacheTtl1h'), icon: 'i-kubai-clock', iconClass: 'text-primary' },
                    { value: '5m', label: t('keys.anthropicCacheTtl5m'), icon: 'i-kubai-timer' },
                  ]"
                />
              </HintFormField>
            </div>

            <!-- Expiration Section -->
            <div class="space-y-3 pt-4 first:pt-0">
              <div class="flex items-center justify-between gap-4">
                <span id="key-expiration-label" class="text-sm font-medium text-default">{{ t('keys.expiration') }}</span>
                <Toggle v-model="formData.enable_expiration" aria-labelledby="key-expiration-label" />
              </div>

              <div v-if="formData.enable_expiration" class="space-y-4 pt-1">
                <!-- Quick select buttons (for both create and edit mode) -->
                <div class="flex flex-wrap gap-2">
                  <UButton
                    v-for="days in ['7', '30', '90']"
                    :key="days"
                    :color="formData.expiration_preset === days ? 'primary' : 'neutral'"
                    :variant="formData.expiration_preset === days ? 'soft' : 'outline'"
                    @click="emit('set-expiration-days', parseInt(days))"
                  >
                    {{ showEditModal ? t('keys.extendDays', { days }) : t('keys.expiresInDays', { days }) }}
                  </UButton>
                  <UButton
                    :color="formData.expiration_preset === 'custom' ? 'primary' : 'neutral'"
                    :variant="formData.expiration_preset === 'custom' ? 'soft' : 'outline'"
                    @click="formData.expiration_preset = 'custom'"
                  >
                    {{ t('keys.customDate') }}
                  </UButton>
                </div>

                <!-- Date picker (always show for precise adjustment) -->
                <UFormField :label="t('keys.expirationDate')" size="lg">
                  <UInput v-model="formData.expiration_date" type="datetime-local" size="lg" class="w-full" :ui="{ base: 'dark:[color-scheme:dark] py-[11px]' }" />
                </UFormField>

                <!-- Current expiration display (only in edit mode) -->
                <div v-if="showEditModal && selectedKey?.expires_at" class="text-sm">
                  <span class="text-muted">{{ t('keys.currentExpiration') }}: </span>
                  <span class="font-medium text-highlighted">
                    {{ formatDateTime(selectedKey.expires_at) }}
                  </span>
                </div>
              </div>
            </div>
          </div>
        </Transition>
      </div>

      <!-- 第二步：按服务端返回的可用因子渲染密码 / TOTP / Passkey，
           只显示该账号真实可用的选项；一个都没有时直接跳过本步。
           说明文字在对话框标题栏（createDialogDescription），这里不再重复一遍。 -->
      <div v-if="isCreateVerificationStep" class="key-step-pane space-y-3" data-test="key-create-verification">
        <div
          v-if="verificationFactorsLoading"
          class="rounded-lg bg-muted p-3 text-xs text-muted ring ring-inset ring-default"
          data-test="key-create-factors-loading"
        >
          {{ t('keys.reveal.factorsLoading') }}
        </div>
        <KeyFactorVerification
          v-else
          ref="createVerificationRef"
          :factors="verificationFactors"
          mode="create"
          hide-description
          :loading="submitting"
        />
      </div>
    </form>

    <template #footer>
      <!-- 创建：Quiet 页脚——左边是安静的文字按钮（第一步取消 / 第二步返回），右边是主按钮。 -->
      <div v-if="showCreateFlow" class="flex items-center justify-between gap-3" data-test="key-create-footer">
        <button
          v-if="isCreateVerificationStep"
          type="button"
          class="auth-step-back"
          :disabled="submitting"
          data-test="key-create-back"
          @click="emit('back-to-details')"
        >
          {{ t('keys.createStep.back') }}
        </button>
        <button
          v-else
          type="button"
          class="auth-step-back"
          data-test="key-create-cancel"
          @click="emit('close')"
        >
          {{ t('common.cancel') }}
        </button>

        <UButton
          v-if="createStep === 1 && requiresCreateVerification"
          type="button"
          size="lg"
          :ui="quietPrimaryUi"
          :disabled="submitting || verificationFactorsLoading"
          data-test="key-create-next"
          @click="emit('go-to-verification')"
        >
          {{ t('keys.createStep.next') }}
        </UButton>
        <UButton
          v-else
          form="key-form"
          type="submit"
          size="lg"
          :ui="quietPrimaryUi"
          :loading="submitting"
          :disabled="submitting || verificationFactorsLoading || (isCreateVerificationStep && !requiresCreateVerification)"
          data-tour="key-form-submit"
        >
          {{ submitting ? t('keys.saving') : t('common.create') }}
        </UButton>
      </div>
      <!-- 编辑：保持原有页脚 -->
      <div v-else class="flex justify-end gap-2">
        <UButton color="neutral" variant="outline" size="lg" @click="emit('close')">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          form="key-form"
          type="submit"
          size="lg"
          :loading="submitting"
          :disabled="submitting || verificationFactorsLoading"
          data-tour="key-form-submit"
        >
          {{ submitting ? t('keys.saving') : t('common.update') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import QuietStepHead from '@/components/common/QuietStepHead.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import IpWhitelistAssist from '@/components/keys/IpWhitelistAssist.vue'
import KeyFactorVerification from '@/components/keys/KeyFactorVerification.vue'
import { quietPrimaryUi } from '@/components/keys/quietUi'
import { cancelCollapseMotion, collapseHeight, expandHeight } from '@/utils/collapseMotion'
import { formatDateTime } from '@/utils/format'
import { platformBadgeLightClass } from '@/utils/platformColors'
import type { ApiKey, ApiKeyVerificationFactors, ApiKeyVerificationPayload } from '@/types'
import type {
  GroupOption,
  GroupOptionRowProps,
  KeyFormData,
  KeyProvider,
  KeyProviderOption,
  SmartRouteBadgeProps,
} from './types'

const formData = defineModel<KeyFormData>('formData', { required: true })

const props = defineProps<{
  showCreateModal: boolean
  showEditModal: boolean
  selectedKey: ApiKey | null
  createDialogDescription?: string
  showCreateFlow: boolean
  requiresCreateVerification: boolean
  createStep: 1 | 2
  isCreateVerificationStep: boolean
  verificationFactors: ApiKeyVerificationFactors | null
  verificationFactorsLoading: boolean
  submitting: boolean
  nameError?: string
  groupError?: string
  customKeyError: string
  nudge: boolean
  keyProviders: KeyProviderOption[]
  activeKeyProvider: KeyProvider
  availableKeyProviders: Set<KeyProvider>
  groupIsRequired: boolean
  smartRoutesOpen: boolean
  smartRoutingAddOptions: GroupOption[]
  providerGroupOptions: GroupOption[]
  groupsLoaded: boolean
  hasAvailableGroups: boolean
  createAdvancedOpen: boolean
  statusOptions: Array<{ value: string; label: string }>
  showDeepSeekToolInjection: boolean
  smartRouteBadgeProps: (groupId: number) => SmartRouteBadgeProps | null
  groupOptionRowProps: (option: GroupOption, selected: boolean) => GroupOptionRowProps
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'submit'): void
  (e: 'select-provider', provider: KeyProvider): void
  (e: 'move-smart-route', index: number, delta: -1 | 1): void
  (e: 'remove-smart-route', index: number): void
  (e: 'add-smart-route', value: string | number | boolean | null): void
  (e: 'update:smartRoutesOpen', open: boolean): void
  (e: 'update:createAdvancedOpen', open: boolean): void
  (e: 'confirm-reset-quota'): void
  (e: 'confirm-reset-rate-limit'): void
  (e: 'set-expiration-days', days: number): void
  (e: 'go-to-verification'): void
  (e: 'back-to-details'): void
}>()

const { t } = useI18n()

const nameInputRef = ref<{ inputRef?: HTMLInputElement | null } | null>(null)
const createVerificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)

const activeAdvancedCount = computed(() => {
  const f = formData.value
  let count = 0
  if (f.use_custom_key) count += 1
  if (f.enable_ip_restriction) count += 1
  if (f.quota !== null && f.quota > 0) count += 1
  if (f.enable_rate_limit) count += 1
  if (f.concurrency_limit > 0) count += 1
  if (f.anthropic_cache_ttl_mode !== 'inherit') count += 1
  if (f.enable_expiration) count += 1
  return count
})

const onAdvancedEnter = (el: Element, done: () => void) =>
  props.showEditModal || !props.showCreateModal ? done() : expandHeight(el, done)
const onAdvancedLeave = (el: Element, done: () => void) =>
  props.showEditModal || !props.showCreateModal ? done() : collapseHeight(el, done)

defineExpose({
  resetVerification: () => createVerificationRef.value?.reset(),
  buildVerification: (): ApiKeyVerificationPayload | null =>
    createVerificationRef.value?.buildVerification() ?? null,
})
</script>

<style scoped>
/* 创建弹窗的 Quiet 细节：数值和注册页一致（auth-quiet.css），按下/展开都只动 transform + opacity。 */
.key-more-toggle {
  display: flex;
  width: 100%;
  align-items: center;
  gap: 0.5rem;
  font-size: 14px;
  text-align: left;
  color: var(--ui-text-muted);
  transition:
    color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    border-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    background-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

@media (hover: hover) and (pointer: fine) {
  .key-more-toggle:hover {
    color: var(--ui-text-highlighted);
    border-color: var(--ui-border-accented);
    background-color: color-mix(in srgb, var(--ui-bg-elevated) 60%, transparent);
  }
}

.key-more-toggle:focus-visible {
  outline: 2px solid var(--ui-primary);
  outline-offset: 2px;
}

/* Tailwind v4 的 rotate-180 写的是独立的 rotate 属性，过渡要把它列出来。 */
.key-more-chevron {
  transition-property: transform, rotate;
  transition-duration: 200ms;
  transition-timing-function: var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

/* 步骤切换：新那一步淡入并上移 6px（关键帧来自 auth-quiet.css，display 从 none 变回来时会重放）。 */
.key-step-pane {
  animation: auth-step-in 200ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)) both;
}

/* 必填项被拦下：那一格横向轻轻抖一下（只动 transform，约 320ms），红边和提示文字由组件自己的 error 状态负责。
   类名在每次被拦下时先摘后挂，所以连续点两次也会再抖一次。 */
.key-field-nudge {
  animation: key-field-nudge 320ms cubic-bezier(0.36, 0.07, 0.19, 0.97) both;
}

@keyframes key-field-nudge {
  10%, 90% { transform: translateX(-1px); }
  20%, 80% { transform: translateX(2px); }
  30%, 50%, 70% { transform: translateX(-4px); }
  40%, 60% { transform: translateX(4px); }
}

@media (prefers-reduced-motion: reduce) {
  .key-step-pane,
  .key-field-nudge {
    animation: none;
  }

  .key-more-chevron,
  .key-more-toggle {
    transition: none;
  }
}
</style>

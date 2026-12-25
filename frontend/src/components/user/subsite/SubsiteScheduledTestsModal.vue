<template>
  <BaseDialog
    :show="show"
    :title="modalTitle"
    width="wide"
    @close="emit('close')"
  >
    <div class="space-y-4" data-testid="subsite-scheduled-tests-modal">
      <!-- Header Quota Bar & Add Action -->
      <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5">
        <div class="flex flex-wrap items-center gap-2">
          <UBadge
            :color="quotaAtLimit ? 'warning' : 'primary'"
            variant="subtle"
            size="sm"
            data-testid="subsite-scheduled-tests-quota-badge"
          >
            {{ t('subsiteAdmin.selfOperated.scheduledTests.quotaBadge', { used: quota.total_plans, max: quota.max_plans }) }}
          </UBadge>
          <UBadge
            :color="qualitySubsiteAtLimit ? 'warning' : 'neutral'"
            variant="subtle"
            size="sm"
            data-testid="subsite-scheduled-tests-quality-quota-badge"
          >
            {{ t('subsiteAdmin.selfOperated.scheduledTests.qualityQuotaBadge', { used: quota.enabled_quality_plans, max: quota.max_enabled_quality_plans }) }}
          </UBadge>
        </div>
        <UButton
          v-if="!readOnly"
          size="sm"
          icon="i-kubai-plus"
          :disabled="!accountEligible || quotaAtLimit"
          :label="t('subsiteAdmin.selfOperated.scheduledTests.addPlan')"
          data-testid="subsite-scheduled-tests-add-btn"
          @click="toggleAddForm"
        />
      </div>

      <p
        v-if="!accountEligible"
        class="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800/60 dark:bg-amber-900/20 dark:text-amber-300"
      >
        {{ t('subsiteAdmin.selfOperated.scheduledTests.accountIneligibleHint') }}
      </p>
      <p
        v-else-if="quotaAtLimit && !showAddForm"
        class="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-800/60 dark:bg-amber-900/20 dark:text-amber-300"
      >
        {{ t('subsiteAdmin.selfOperated.scheduledTests.quotaReachedHint', { max: quota.max_plans }) }}
      </p>

      <!-- Add Plan Form -->
      <div
        v-if="showAddForm && !readOnly"
        class="space-y-3 rounded-xl border border-primary/30 bg-primary/5 p-4"
        data-testid="subsite-scheduled-tests-create-form"
      >
        <div class="text-sm font-medium text-highlighted">
          {{ t('subsiteAdmin.selfOperated.scheduledTests.addPlan') }}
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label class="mb-1 block text-xs font-medium text-muted">
              {{ t('subsiteAdmin.selfOperated.scheduledTests.model') }}
            </label>
            <Select
              v-if="modelOptions.length > 0"
              v-model="newForm.model_id"
              :options="modelOptions"
              :placeholder="t('subsiteAdmin.selfOperated.scheduledTests.modelPlaceholder')"
              :searchable="modelOptions.length > 5"
            />
            <UInput
              v-else
              v-model="newForm.model_id"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.scheduledTests.modelPlaceholder')"
            />
          </div>
          <div>
            <div class="mb-1 flex items-center gap-1">
              <label class="block text-xs font-medium text-muted">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.interval') }}
              </label>
              <HelpTooltip
                v-if="isCustomIntervalSelected(newForm)"
                trigger="auto"
                width-class="w-72"
                :content="
                  t(
                    newForm.quality_check_enabled
                      ? 'subsiteAdmin.selfOperated.scheduledTests.customCronQualityHint'
                      : 'subsiteAdmin.selfOperated.scheduledTests.customCronHint',
                  )
                "
                :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.interval')"
              />
            </div>
            <Select
              :model-value="intervalSelectValue(newForm)"
              :options="intervalOptionsFor(newForm.quality_check_enabled)"
              :searchable="false"
              data-testid="subsite-scheduled-create-interval-select"
              @update:model-value="(val) => onIntervalSelectChange(newForm, String(val ?? ''))"
            />
            <div v-if="isCustomIntervalSelected(newForm)" class="mt-2">
              <UInput
                v-model="newForm.cron_expression"
                class="w-full font-mono text-xs"
                :placeholder="newForm.quality_check_enabled ? '0 */3 * * *' : '*/20 * * * *'"
                data-testid="subsite-scheduled-create-custom-cron-input"
              />
            </div>
          </div>
          <div v-if="policyGroupOptions.length > 1" class="sm:col-span-2">
            <div class="mb-1 flex items-center gap-1">
              <label class="block text-xs font-medium text-muted">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.policyGroup') }}
              </label>
              <HelpTooltip
                trigger="auto"
                :content="t('subsiteAdmin.selfOperated.scheduledTests.policyGroupHint')"
                :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.policyGroup')"
              />
            </div>
            <Select
              v-model="newForm.group_id"
              :options="policyGroupOptions"
              :placeholder="t('subsiteAdmin.selfOperated.scheduledTests.policyGroupAuto')"
              :searchable="policyGroupOptions.length > 6"
              data-testid="subsite-scheduled-create-policy-group"
            />
          </div>
          <div>
            <label class="mb-1 block text-xs font-medium text-muted">
              {{ t('subsiteAdmin.selfOperated.scheduledTests.maxResults') }}
            </label>
            <UInput
              v-model.number="newForm.max_results"
              type="number"
              min="1"
              max="50"
              class="w-full"
            />
          </div>
          <div class="flex flex-wrap items-end gap-4">
            <label class="flex items-center gap-2 text-sm text-toned">
              <Toggle v-model="newForm.enabled" />
              {{ t('subsiteAdmin.selfOperated.scheduledTests.enabled') }}
            </label>
          </div>

          <div class="sm:col-span-2 grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div class="flex items-center gap-1.5">
              <label class="flex items-center gap-2 text-sm text-toned">
                <Toggle
                  :model-value="newForm.quality_check_enabled"
                  :disabled="!newForm.quality_check_enabled && !canEnableQualityOnCreate"
                  @update:model-value="onToggleNewQuality"
                />
                {{ t('subsiteAdmin.selfOperated.scheduledTests.qualityCheck') }}
              </label>
              <HelpTooltip
                trigger="auto"
                width-class="w-72"
                :content="newQualityHint"
                :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.qualityCheck')"
              />
            </div>
            <div class="flex items-center gap-1.5">
              <label class="flex items-center gap-2 text-sm text-toned">
                <Toggle
                  :model-value="newForm.quality_check_enabled ? true : newForm.auto_recover"
                  :disabled="newForm.quality_check_enabled"
                  @update:model-value="newForm.auto_recover = $event"
                />
                {{ t('subsiteAdmin.selfOperated.scheduledTests.autoRecover') }}
              </label>
              <HelpTooltip
                trigger="auto"
                width-class="w-72"
                :content="t(newForm.quality_check_enabled ? 'subsiteAdmin.selfOperated.scheduledTests.auditPolicyHint' : 'subsiteAdmin.selfOperated.scheduledTests.autoRecoverHelp')"
                :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.autoRecover')"
              />
            </div>
          </div>

          <!-- White-Label Quality Config (NO base_url, NO prompt_text) -->
          <div v-if="newForm.quality_check_enabled" class="space-y-3 sm:col-span-2">
            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField :label="t('subsiteAdmin.selfOperated.scheduledTests.auditProtocol')">
                <Select
                  :model-value="newForm.quality_config.protocol"
                  :options="protocolOptions"
                  :searchable="false"
                  @update:model-value="(val) => setProtocol(newForm.quality_config, val)"
                />
              </UFormField>
              <UFormField :label="t('subsiteAdmin.selfOperated.scheduledTests.auditTimeout')">
                <UInput
                  type="number"
                  min="10"
                  max="300"
                  class="w-full"
                  :model-value="String(newForm.quality_config.timeout)"
                  @update:model-value="newForm.quality_config.timeout = clampTimeout(Number($event))"
                />
              </UFormField>
            </div>

            <div class="space-y-2 rounded-lg border border-default bg-default/70 p-3">
              <div class="flex items-center justify-between text-xs font-medium text-highlighted">
                <span class="inline-flex items-center gap-1">
                  <span>{{ t('subsiteAdmin.selfOperated.scheduledTests.auditSections') }}</span>
                  <HelpTooltip
                    trigger="auto"
                    width-class="w-72"
                    :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.auditSections')"
                  >
                    <span class="block">{{ t('subsiteAdmin.selfOperated.scheduledTests.auditSectionsLimitHint') }}</span>
                    <span class="mt-1 block">{{ t('subsiteAdmin.selfOperated.scheduledTests.auditLimits') }}</span>
                  </HelpTooltip>
                </span>
                <span class="tabular-nums text-muted">{{ newForm.quality_config.sections.length }} / 3</span>
              </div>
              <div class="grid gap-2 sm:grid-cols-3">
                <UCheckbox
                  v-for="section in SUBSITE_ALLOWED_SECTIONS"
                  :key="section"
                  :model-value="newForm.quality_config.sections.includes(section)"
                  :disabled="isSectionDisabled(newForm.quality_config.sections, section)"
                  :label="t(`subsiteAdmin.selfOperated.scheduledTests.sections.${section}`)"
                  @update:model-value="toggleSection(newForm.quality_config, section, $event === true)"
                />
              </div>
            </div>

            <ChanshuiStopConditions
              :model-value="newForm.quality_config.stop_condition"
              :model="newForm.model_id"
              i18n-prefix="subsiteAdmin.selfOperated.scheduledTests"
              test-id-prefix="quality"
              :allowed-sections="SUBSITE_STOP_SECTIONS"
              @update:model-value="newForm.quality_config.stop_condition = $event"
            />
            <p v-if="!isQualityConfigValid(newForm.quality_config, newForm.model_id)" class="text-xs text-red-600 dark:text-red-400" role="alert">
              {{ qualityValidationError(newForm.quality_config, newForm.model_id) }}
            </p>
          </div>
        </div>

        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" size="sm" :label="t('common.cancel')" @click="showAddForm = false; resetNewForm()" />
          <UButton
            size="sm"
            :loading="creating"
            :disabled="!canSubmitForm(newForm) || creating"
            :label="t('common.save')"
            data-testid="subsite-scheduled-tests-save-create-btn"
            @click="handleCreate"
          />
        </div>
      </div>

      <!-- Loading State -->
      <div v-if="loading" class="flex items-center justify-center py-8">
        <UIcon name="i-kubai-loader-circle" class="size-5 animate-spin text-muted" />
        <span class="ml-2 text-sm text-muted">{{ t('common.loading') }}...</span>
      </div>

      <!-- Empty State -->
      <div
        v-else-if="plans.length === 0"
        class="rounded-xl border border-dashed border-default py-10 text-center"
      >
        <UIcon name="i-kubai-calendar-clock" class="mx-auto mb-2 size-7 text-muted" />
        <p class="text-sm text-muted">{{ t('subsiteAdmin.selfOperated.scheduledTests.noPlans') }}</p>
      </div>

      <!-- Plans List -->
      <div v-else class="space-y-3">
        <div
          v-for="plan in plans"
          :key="plan.id"
          class="rounded-xl border border-default bg-default"
          :data-testid="`subsite-scheduled-plan-${plan.id}`"
        >
          <div class="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-2">
              <button
                type="button"
                class="flex min-w-0 flex-1 items-center gap-2 rounded-md text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/60"
                :aria-expanded="expandedPlanId === plan.id"
                :aria-controls="`subsite-scheduled-plan-results-${plan.id}`"
                :data-testid="`subsite-scheduled-plan-toggle-${plan.id}`"
                @click="toggleExpand(plan.id)"
              >
                <UIcon
                  name="i-kubai-chevron-down"
                  class="size-4 shrink-0 text-muted transition-transform duration-200"
                  :class="expandedPlanId === plan.id ? 'rotate-180' : ''"
                />
                <div class="min-w-0">
                  <div class="truncate text-sm font-medium text-highlighted">{{ plan.model_id }}</div>
                  <div class="mt-0.5 flex items-center gap-2 text-xs text-muted">
                    <span>{{ formatIntervalLabel(plan.cron_expression) }}</span>
                    <span class="font-mono text-[11px] opacity-75">{{ plan.cron_expression }}</span>
                  </div>
                </div>
              </button>

              <div class="flex items-center gap-1.5">
                <Toggle
                  :model-value="plan.enabled"
                  :disabled="readOnly || togglingPlanId === plan.id"
                  @update:model-value="(val: boolean) => handleToggleEnabled(plan, val)"
                />
                <span class="text-xs text-muted">
                  {{ plan.enabled ? t('subsiteAdmin.selfOperated.scheduledTests.enabled') : '' }}
                </span>
              </div>

              <UBadge v-if="plan.quality_check_enabled" color="warning" variant="subtle" size="xs">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.providerLabel') }}
              </UBadge>
              <UBadge v-else color="neutral" variant="subtle" size="xs">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.connectivityLabel') }}
              </UBadge>
              <UBadge v-if="plan.auto_recover || plan.quality_check_enabled" color="success" variant="subtle" size="xs">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.autoRecover') }}
              </UBadge>
              <UBadge
                v-if="plan.group_id"
                color="primary"
                variant="subtle"
                size="xs"
                data-testid="subsite-scheduled-policy-group-badge"
              >
                {{ policyGroupLabel(plan.group_id) }}
              </UBadge>
            </div>

            <div class="flex shrink-0 flex-wrap items-center gap-3">
              <span v-if="plan.active_audit" class="text-xs text-primary">
                {{ t('subsiteAdmin.selfOperated.scheduledTests.auditPending') }} · {{ plan.active_audit.status }}
              </span>
              <div v-if="plan.last_run_at" class="hidden text-right text-xs text-muted sm:block">
                <div>{{ t('subsiteAdmin.selfOperated.scheduledTests.lastRun') }}</div>
                <div>{{ formatDateTime(plan.last_run_at) }}</div>
              </div>
              <div v-if="plan.next_run_at" class="hidden text-right text-xs text-muted sm:block">
                <div>{{ t('subsiteAdmin.selfOperated.scheduledTests.nextRun') }}</div>
                <div>{{ formatDateTime(plan.next_run_at) }}</div>
              </div>

              <div v-if="!readOnly" class="flex items-center gap-1">
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-kubai-pencil"
                  square
                  :title="t('subsiteAdmin.selfOperated.scheduledTests.editPlan')"
                  :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.editPlan')"
                  @click="startEdit(plan)"
                />
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-kubai-trash"
                  square
                  :title="t('subsiteAdmin.selfOperated.scheduledTests.deletePlan')"
                  :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.deletePlan')"
                  @click="pendingDeletePlan = plan"
                />
              </div>
            </div>
          </div>

          <!-- Edit Form -->
          <div
            v-if="editingPlanId === plan.id && !readOnly"
            class="space-y-3 border-t border-primary/20 bg-primary/5 px-4 py-3"
            @click.stop
          >
            <div class="text-xs font-medium text-highlighted">
              {{ t('subsiteAdmin.selfOperated.scheduledTests.editPlan') }}
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label class="mb-1 block text-xs font-medium text-muted">
                  {{ t('subsiteAdmin.selfOperated.scheduledTests.model') }}
                </label>
                <Select
                  v-if="modelOptions.length > 0"
                  v-model="editForm.model_id"
                  :options="modelOptions"
                  :placeholder="t('subsiteAdmin.selfOperated.scheduledTests.modelPlaceholder')"
                  :searchable="modelOptions.length > 5"
                />
                <UInput v-else v-model="editForm.model_id" class="w-full" />
              </div>
              <div>
                <div class="mb-1 flex items-center gap-1">
                  <label class="block text-xs font-medium text-muted">
                    {{ t('subsiteAdmin.selfOperated.scheduledTests.interval') }}
                  </label>
                  <HelpTooltip
                    v-if="isCustomIntervalSelected(editForm)"
                    trigger="auto"
                    width-class="w-72"
                    :content="
                      t(
                        editForm.quality_check_enabled
                          ? 'subsiteAdmin.selfOperated.scheduledTests.customCronQualityHint'
                          : 'subsiteAdmin.selfOperated.scheduledTests.customCronHint',
                      )
                    "
                    :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.interval')"
                  />
                </div>
                <Select
                  :model-value="intervalSelectValue(editForm)"
                  :options="intervalOptionsFor(editForm.quality_check_enabled)"
                  :searchable="false"
                  data-testid="subsite-scheduled-edit-interval-select"
                  @update:model-value="(val) => onIntervalSelectChange(editForm, String(val ?? ''))"
                />
                <div v-if="isCustomIntervalSelected(editForm)" class="mt-2">
                  <UInput
                    v-model="editForm.cron_expression"
                    class="w-full font-mono text-xs"
                    :placeholder="editForm.quality_check_enabled ? '0 */3 * * *' : '*/20 * * * *'"
                    data-testid="subsite-scheduled-edit-custom-cron-input"
                  />
                </div>
              </div>
              <div v-if="policyGroupOptions.length > 1" class="sm:col-span-2">
                <div class="mb-1 flex items-center gap-1">
                  <label class="block text-xs font-medium text-muted">
                    {{ t('subsiteAdmin.selfOperated.scheduledTests.policyGroup') }}
                  </label>
                  <HelpTooltip
                    trigger="auto"
                    :content="t('subsiteAdmin.selfOperated.scheduledTests.policyGroupHint')"
                    :aria-label="t('subsiteAdmin.selfOperated.scheduledTests.policyGroup')"
                  />
                </div>
                <Select
                  v-model="editForm.group_id"
                  :options="policyGroupOptions"
                  :placeholder="t('subsiteAdmin.selfOperated.scheduledTests.policyGroupAuto')"
                  :searchable="policyGroupOptions.length > 6"
                  data-testid="subsite-scheduled-edit-policy-group"
                />
              </div>
              <div>
                <label class="mb-1 block text-xs font-medium text-muted">
                  {{ t('subsiteAdmin.selfOperated.scheduledTests.maxResults') }}
                </label>
                <UInput v-model.number="editForm.max_results" type="number" min="1" max="50" class="w-full" />
              </div>
              <div class="flex flex-wrap items-end gap-4">
                <label class="flex items-center gap-2 text-sm text-toned">
                  <Toggle v-model="editForm.enabled" />
                  {{ t('subsiteAdmin.selfOperated.scheduledTests.enabled') }}
                </label>
                <label class="flex items-center gap-2 text-sm text-toned">
                  <Toggle
                    :model-value="editForm.quality_check_enabled"
                    :disabled="!editForm.quality_check_enabled && !canEnableQualityOnEdit(plan)"
                    @update:model-value="onToggleEditQuality"
                  />
                  {{ t('subsiteAdmin.selfOperated.scheduledTests.qualityCheck') }}
                </label>
              </div>

              <div v-if="editForm.quality_check_enabled" class="space-y-3 sm:col-span-2">
                <div class="grid gap-3 sm:grid-cols-2">
                  <UFormField :label="t('subsiteAdmin.selfOperated.scheduledTests.auditProtocol')">
                    <Select
                      :model-value="editForm.quality_config.protocol"
                      :options="protocolOptions"
                      :searchable="false"
                      @update:model-value="(val) => setProtocol(editForm.quality_config, val)"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.selfOperated.scheduledTests.auditTimeout')">
                    <UInput
                      type="number"
                      min="10"
                      max="300"
                      class="w-full"
                      :model-value="String(editForm.quality_config.timeout)"
                      @update:model-value="editForm.quality_config.timeout = clampTimeout(Number($event))"
                    />
                  </UFormField>
                </div>

                <div class="space-y-2 rounded-lg border border-default bg-default/70 p-3">
                  <div class="flex items-center justify-between text-xs font-medium text-highlighted">
                    <span>{{ t('subsiteAdmin.selfOperated.scheduledTests.auditSections') }}</span>
                    <span class="tabular-nums text-muted">{{ editForm.quality_config.sections.length }} / 3</span>
                  </div>
                  <div class="grid gap-2 sm:grid-cols-3">
                    <UCheckbox
                      v-for="section in SUBSITE_ALLOWED_SECTIONS"
                      :key="section"
                      :model-value="editForm.quality_config.sections.includes(section)"
                      :disabled="isSectionDisabled(editForm.quality_config.sections, section)"
                      :label="t(`subsiteAdmin.selfOperated.scheduledTests.sections.${section}`)"
                      @update:model-value="toggleSection(editForm.quality_config, section, $event === true)"
                    />
                  </div>
                </div>

                <ChanshuiStopConditions
                  :model-value="editForm.quality_config.stop_condition"
                  :model="editForm.model_id"
                  i18n-prefix="subsiteAdmin.selfOperated.scheduledTests"
                  test-id-prefix="quality"
                  :allowed-sections="SUBSITE_STOP_SECTIONS"
                  @update:model-value="editForm.quality_config.stop_condition = $event"
                />
                <p v-if="!isQualityConfigValid(editForm.quality_config, editForm.model_id)" class="text-xs text-red-600 dark:text-red-400" role="alert">
                  {{ qualityValidationError(editForm.quality_config, editForm.model_id) }}
                </p>
              </div>
            </div>
            <div class="flex justify-end gap-2">
              <UButton color="neutral" variant="subtle" size="sm" :label="t('common.cancel')" @click="editingPlanId = null" />
              <UButton
                size="sm"
                :loading="updating"
                :disabled="!canSubmitForm(editForm) || updating"
                :label="t('common.save')"
                @click="handleUpdate"
              />
            </div>
          </div>

          <!-- Expanded Results -->
          <div
            v-if="expandedPlanId === plan.id"
            :id="`subsite-scheduled-plan-results-${plan.id}`"
            class="border-t border-default px-4 py-3"
          >
            <div class="mb-2 flex items-center justify-between text-xs font-medium text-muted">
              <span>{{ t('subsiteAdmin.selfOperated.scheduledTests.results') }}</span>
              <span v-if="plan.quality_check_enabled" class="text-[11px] font-normal">
                {{ auditProgressLabel(plan) }}
              </span>
            </div>

            <div v-if="loadingResults" class="flex items-center justify-center py-4">
              <UIcon name="i-kubai-loader-circle" class="size-4 animate-spin text-muted" />
              <span class="ml-2 text-xs text-muted">{{ t('common.loading') }}...</span>
            </div>

            <div v-else-if="results.length === 0" class="py-4 text-center text-xs text-muted">
              {{ t('subsiteAdmin.selfOperated.scheduledTests.noResults') }}
            </div>

            <div v-else class="grid min-h-72 grid-cols-1 gap-3 lg:grid-cols-[15rem_minmax(0,1fr)]">
              <div class="max-h-96 space-y-1.5 overflow-y-auto pr-1">
                <UButton
                  v-for="res in results"
                  :key="res.id"
                  color="neutral"
                  :variant="selectedResult?.id === res.id ? 'soft' : 'ghost'"
                  class="block w-full p-2.5 text-left"
                  @click="selectedResultId = res.id"
                >
                  <div class="flex items-center justify-between gap-2">
                    <span class="text-xs font-medium text-highlighted">{{ formatDateTime(res.started_at) }}</span>
                    <span :class="['shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium', statusBadgeClass(res.status)]">
                      {{ statusLabel(res.status) }}
                    </span>
                  </div>
                  <div class="mt-1 flex items-center gap-2 text-[11px] text-muted">
                    <span class="font-mono">#{{ res.id }}</span>
                    <span>{{ res.latency_ms > 0 ? `${res.latency_ms}ms` : '—' }}</span>
                  </div>
                </UButton>
              </div>

              <div v-if="selectedResult" class="space-y-3 rounded-lg border border-default bg-elevated/30 p-3.5 text-xs">
                <div
                  v-if="selectedResult.error_message && selectedResult.error_message !== selectedParsedAudit?.decision?.reason"
                  class="space-y-1"
                  data-testid="subsite-scheduled-result-error"
                >
                  <div class="font-medium text-muted">{{ t('subsiteAdmin.selfOperated.scheduledTests.errorMessage') }}</div>
                  <p class="whitespace-pre-wrap break-words rounded-lg bg-red-50 p-2.5 text-red-700 dark:bg-red-900/20 dark:text-red-300">
                    {{ selectedResult.error_message }}
                  </p>
                </div>
                <template v-if="selectedParsedAudit">
                  <div class="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-primary/10 px-3 py-2">
                    <div>
                      <div class="text-[11px] text-muted">{{ t('subsiteAdmin.selfOperated.scheduledTests.auditID') }}</div>
                      <div class="font-mono text-xs text-highlighted">{{ selectedParsedAudit.audit_id || '—' }}</div>
                    </div>
                    <div class="text-right">
                      <div class="text-[11px] text-muted">{{ t('subsiteAdmin.selfOperated.scheduledTests.auditTotal') }}</div>
                      <div class="text-lg font-semibold tabular-nums text-highlighted">{{ selectedAuditTotalScore }}</div>
                    </div>
                  </div>
                  <p v-if="selectedParsedAudit.decision?.reason" class="rounded-lg border border-default bg-default px-3 py-2 text-xs text-toned">
                    {{ selectedParsedAudit.decision.reason }}
                  </p>
                  <details
                    v-for="sec in selectedAuditSections"
                    :key="sec.name"
                    class="rounded-lg border border-default bg-default px-3 py-2"
                  >
                    <summary class="cursor-pointer font-medium text-highlighted">
                      {{ t(`subsiteAdmin.selfOperated.scheduledTests.sections.${sec.name}`) }}
                      <span v-if="sec.score !== null" class="ml-2 font-mono text-[11px] text-muted">{{ sec.score }}</span>
                    </summary>
                    <p class="mt-1.5 whitespace-pre-wrap text-toned">{{ sec.summary }}</p>
                  </details>
                </template>
                <template v-else>
                  <div v-if="selectedResult.response_text" class="space-y-1">
                    <div class="font-medium text-muted">{{ t('subsiteAdmin.selfOperated.scheduledTests.responseText') }}</div>
                    <pre class="max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-default p-2.5 font-mono text-[11px] text-toned">{{ selectedResult.response_text }}</pre>
                  </div>
                </template>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :show="Boolean(pendingDeletePlan)"
      :title="t('subsiteAdmin.selfOperated.scheduledTests.deletePlan')"
      :message="t('subsiteAdmin.selfOperated.scheduledTests.confirmDelete')"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeletePlan = null"
      @confirm="confirmDeletePlan"
    />
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ChanshuiStopConditions from '@/components/admin/account/ChanshuiStopConditions.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import {
  subsiteAdminAPI,
  type SubsiteScheduledTestPlan,
  type SubsiteScheduledTestQualityConfig,
  type SubsiteScheduledTestQuota,
  type SubsiteScheduledTestResult,
} from '@/api/subsiteAdmin'
import { useAppStore } from '@/stores'
import type { Account } from '@/types'
import { formatDateTime } from '@/utils/format'
import { defaultChanshuiStopCondition, auditRecord } from '@/utils/scheduledTestQuality'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'

const SUBSITE_ALLOWED_SECTIONS = ['fingerprint', 'injection', 'hidden', 'cache', 'tools', 'thinking'] as const
const SUBSITE_STOP_SECTIONS = ['tools', 'cache', 'hidden'] as const

const props = withDefaults(
  defineProps<{
    show: boolean
    account: Account | null
    groups?: Array<{ id: number; name: string; platform?: string }>
    readOnly?: boolean
  }>(),
  { readOnly: false },
)

const emit = defineEmits<{
  close: []
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const creating = ref(false)
const updating = ref(false)
const togglingPlanId = ref<number | null>(null)
const showAddForm = ref(false)
const editingPlanId = ref<number | null>(null)
const expandedPlanId = ref<number | null>(null)
const pendingDeletePlan = ref<SubsiteScheduledTestPlan | null>(null)

const plans = ref<SubsiteScheduledTestPlan[]>([])
const quota = ref<SubsiteScheduledTestQuota>({
  total_plans: 0,
  max_plans: 5,
  enabled_quality_plans: 0,
  max_enabled_quality_plans: 3,
  account_quality_plans: 0,
  max_account_quality_plans: 1,
})
const modelOptions = ref<Array<{ value: string; label: string }>>([])

const loadingResults = ref(false)
const results = ref<SubsiteScheduledTestResult[]>([])
const selectedResultId = ref<number | null>(null)
let pollTimer: ReturnType<typeof setInterval> | null = null
let resultsReqGen = 0
let pollReqGen = 0

interface PlanFormState {
  group_id: string
  model_id: string
  cron_expression: string
  enabled: boolean
  max_results: number
  auto_recover: boolean
  quality_check_enabled: boolean
  quality_config: SubsiteScheduledTestQualityConfig
}

function defaultQualityConfig(): SubsiteScheduledTestQualityConfig {
  return {
    protocol: 'auto',
    timeout: 180,
    sections: ['fingerprint'],
    stop_condition: defaultChanshuiStopCondition(),
  }
}

function defaultPlanForm(): PlanFormState {
  return {
    group_id: '',
    model_id: modelOptions.value[0]?.value || '',
    cron_expression: '*/30 * * * *',
    enabled: true,
    max_results: 20,
    auto_recover: false,
    quality_check_enabled: false,
    quality_config: defaultQualityConfig(),
  }
}

const policyGroupOptions = computed(() => {
  const sourceGroups = props.groups?.length ? props.groups : (props.account?.groups ?? [])
  const policyGroups = sourceGroups.filter(
    (g) => !g.platform || g.platform === 'openai' || g.platform === 'anthropic' || g.platform === 'composite',
  )
  if (policyGroups.length === 0) return []
  const boundSet = new Set(props.account?.group_ids ?? props.account?.groups?.map((g) => g.id) ?? [])
  const ordered = [
    ...policyGroups.filter((g) => boundSet.has(g.id)),
    ...policyGroups.filter((g) => !boundSet.has(g.id)),
  ]
  return [
    { value: '', label: t('subsiteAdmin.selfOperated.scheduledTests.policyGroupAuto') },
    ...ordered.map((g) => ({ value: String(g.id), label: g.name })),
  ]
})

function policyGroupLabel(groupId?: number | null): string {
  if (!groupId) return ''
  const match = policyGroupOptions.value.find((opt) => opt.value === String(groupId))
  return match ? match.label : `#${groupId}`
}

const newForm = reactive<PlanFormState>(defaultPlanForm())
const editForm = reactive<PlanFormState>(defaultPlanForm())

const modalTitle = computed(() =>
  props.account
    ? `${t('subsiteAdmin.selfOperated.scheduledTests.title')} · ${props.account.name}`
    : t('subsiteAdmin.selfOperated.scheduledTests.title'),
)

const accountEligible = computed(
  () =>
    Boolean(props.account) &&
    props.account?.status === 'active' &&
    props.account?.type === 'apikey' &&
    props.account?.parent_account_id == null,
)

const quotaAtLimit = computed(() => quota.value.total_plans >= quota.value.max_plans)
const qualitySubsiteAtLimit = computed(() => quota.value.enabled_quality_plans >= quota.value.max_enabled_quality_plans)
const qualityAccountAtLimit = computed(() => quota.value.account_quality_plans >= quota.value.max_account_quality_plans)
const canEnableQualityOnCreate = computed(() => !qualityAccountAtLimit.value && (!newForm.enabled || !qualitySubsiteAtLimit.value))

const newQualityHint = computed(() => {
  if (qualityAccountAtLimit.value) {
    return t('subsiteAdmin.selfOperated.scheduledTests.qualityAccountLimitHint')
  }
  if (qualitySubsiteAtLimit.value) {
    return t('subsiteAdmin.selfOperated.scheduledTests.qualitySubsiteLimitHint', { max: quota.value.max_enabled_quality_plans })
  }
  return t('subsiteAdmin.selfOperated.scheduledTests.qualityCheckHelp')
})

const protocolOptions = ['auto', 'chat', 'anthropic', 'openai'].map((value) => ({ value, label: value }))

const CUSTOM_INTERVAL_SENTINEL = '__custom__'

const qualityIntervalPresets = computed(() => [
  { value: '*/30 * * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every30m') },
  { value: '0 * * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every1h') },
  { value: '0 */2 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every2h') },
  { value: '0 */3 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every3h') },
  { value: '0 */4 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every4h') },
  { value: '0 */6 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every6h') },
  { value: '0 */8 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every8h') },
  { value: '0 */12 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every12h') },
  { value: '0 9 * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every24h') },
])

function presetOptionsFor(qualityEnabled: boolean) {
  if (qualityEnabled) return qualityIntervalPresets.value
  return [
    { value: '*/15 * * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every15m') },
    { value: '*/20 * * * *', label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.every20m') },
    ...qualityIntervalPresets.value,
  ]
}

function intervalOptionsFor(qualityEnabled: boolean) {
  return [
    ...presetOptionsFor(qualityEnabled),
    { value: CUSTOM_INTERVAL_SENTINEL, label: t('subsiteAdmin.selfOperated.scheduledTests.intervals.custom') },
  ]
}

const customCronForms = reactive<{ new: boolean; edit: boolean }>({ new: false, edit: false })

function isCustomIntervalSelected(form: PlanFormState): boolean {
  const flag = form === newForm ? customCronForms.new : customCronForms.edit
  if (flag) return true
  const presets = presetOptionsFor(form.quality_check_enabled)
  return !presets.some((opt) => opt.value === form.cron_expression)
}

function intervalSelectValue(form: PlanFormState): string {
  return isCustomIntervalSelected(form) ? CUSTOM_INTERVAL_SENTINEL : form.cron_expression
}

function onIntervalSelectChange(form: PlanFormState, value: string) {
  const key = form === newForm ? 'new' : 'edit'
  if (value === CUSTOM_INTERVAL_SENTINEL) {
    customCronForms[key] = true
    return
  }
  customCronForms[key] = false
  form.cron_expression = value
}

function isFiveFieldCron(expr: string): boolean {
  const parts = expr.trim().split(/\s+/).filter(Boolean)
  return parts.length === 5
}

function formatIntervalLabel(cronExpr: string): string {
  const match = presetOptionsFor(false).find((opt) => opt.value === cronExpr)
  return match ? match.label : cronExpr
}

function clampTimeout(val: number): number {
  if (!Number.isFinite(val)) return 180
  return Math.min(300, Math.max(10, Math.round(val)))
}

function setProtocol(cfg: SubsiteScheduledTestQualityConfig, value: unknown) {
  if (value === 'auto' || value === 'chat' || value === 'anthropic' || value === 'openai') {
    cfg.protocol = value
  }
}

function isSectionDisabled(sections: string[], section: string): boolean {
  if (sections.includes(section)) return sections.length <= 1
  return sections.length >= 3
}

function toggleSection(cfg: SubsiteScheduledTestQualityConfig, section: string, checked: boolean) {
  if (checked) {
    if (cfg.sections.length >= 3 || cfg.sections.includes(section)) return
    cfg.sections = [...cfg.sections, section]
  } else {
    if (cfg.sections.length <= 1) return
    cfg.sections = cfg.sections.filter((s) => s !== section)
  }
}

function isQualityConfigValid(cfg: SubsiteScheduledTestQualityConfig, modelId: string): boolean {
  if (cfg.sections.length < 1 || cfg.sections.length > 3) return false
  if (cfg.sections.length === 1 && cfg.sections[0] === 'thinking' && !modelId.trim().startsWith('claude-')) {
    return false
  }
  const policy = cfg.stop_condition || defaultChanshuiStopCondition()
  if (!['any', 'all'].includes(policy.match) || policy.rules.length < 1 || policy.rules.length > 10) return false
  return policy.rules.every((rule) => {
    if (rule.type === 'fingerprint_mismatch') return cfg.sections.includes('fingerprint')
    if (rule.type === 'total_score_below') {
      return typeof rule.threshold === 'number' && Number.isFinite(rule.threshold) && rule.threshold >= 0 && rule.threshold <= 100
    }
    return (
      rule.type === 'section_status' &&
      SUBSITE_STOP_SECTIONS.includes((rule.section || '') as (typeof SUBSITE_STOP_SECTIONS)[number]) &&
      cfg.sections.includes(rule.section || '') &&
      Boolean(rule.status?.trim()) &&
      (rule.status?.length || 0) <= 64
    )
  })
}

function qualityValidationError(cfg: SubsiteScheduledTestQualityConfig, modelId: string): string {
  if (cfg.sections.length === 1 && cfg.sections[0] === 'thinking' && !modelId.trim().startsWith('claude-')) {
    return t('subsiteAdmin.selfOperated.scheduledTests.thinkingOnlyClaude')
  }
  return t('subsiteAdmin.selfOperated.scheduledTests.invalidStopCondition')
}

function canSubmitForm(form: PlanFormState): boolean {
  if (!form.model_id.trim() || !isFiveFieldCron(form.cron_expression)) return false
  if (form.quality_check_enabled && !isQualityConfigValid(form.quality_config, form.model_id)) return false
  return true
}

function canEnableQualityOnEdit(plan: SubsiteScheduledTestPlan): boolean {
  if (plan.quality_check_enabled) return true
  if (qualityAccountAtLimit.value) return false
  if (editForm.enabled && qualitySubsiteAtLimit.value) return false
  return true
}

function onToggleNewQuality(val: boolean) {
  newForm.quality_check_enabled = val
  if (val && (newForm.cron_expression === '*/15 * * * *' || newForm.cron_expression === '*/20 * * * *')) {
    newForm.cron_expression = '*/30 * * * *'
    customCronForms.new = false
  }
}

function onToggleEditQuality(val: boolean) {
  editForm.quality_check_enabled = val
  if (val && (editForm.cron_expression === '*/15 * * * *' || editForm.cron_expression === '*/20 * * * *')) {
    editForm.cron_expression = '*/30 * * * *'
    customCronForms.edit = false
  }
}

function resetNewForm() {
  Object.assign(newForm, defaultPlanForm())
  customCronForms.new = false
}

function toggleAddForm() {
  showAddForm.value = !showAddForm.value
  if (showAddForm.value && !newForm.model_id && modelOptions.value.length > 0) {
    newForm.model_id = modelOptions.value[0].value
  }
}

async function loadPlansAndModels() {
  if (!props.account) return
  loading.value = true
  try {
    const [planResp, modelsResp] = await Promise.all([
      subsiteAdminAPI.listSelfOperatedScheduledTestPlans(props.account.id),
      subsiteAdminAPI.getSelfOperatedAccountModels(props.account.id).catch(() => []),
    ])
    plans.value = planResp?.plans ?? []
    if (planResp?.quota) {
      quota.value = planResp.quota
    }
    const list = Array.isArray(modelsResp) ? modelsResp : []
    modelOptions.value = list
      .map((item) => {
        const id = typeof item === 'string' ? item : item?.id
        return id ? { value: id, label: id } : null
      })
      .filter((x): x is { value: string; label: string } => x !== null)
    if (!newForm.model_id && modelOptions.value.length > 0) {
      newForm.model_id = modelOptions.value[0].value
    }
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    loading.value = false
  }
}

async function handleCreate() {
  if (!props.account || creating.value || !canSubmitForm(newForm)) return
  creating.value = true
  try {
    const parsedGroupId = Number(newForm.group_id)
    await subsiteAdminAPI.createSelfOperatedScheduledTestPlan({
      account_id: props.account.id,
      ...(Number.isInteger(parsedGroupId) && parsedGroupId > 0 ? { group_id: parsedGroupId } : {}),
      model_id: newForm.model_id.trim(),
      cron_expression: newForm.cron_expression,
      enabled: newForm.enabled,
      max_results: Math.min(50, Math.max(1, Number(newForm.max_results) || 20)),
      auto_recover: newForm.quality_check_enabled ? true : newForm.auto_recover,
      quality_check_enabled: newForm.quality_check_enabled,
      quality_provider: 'quality_audit',
      ...(newForm.quality_check_enabled ? { quality_config: newForm.quality_config } : {}),
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.scheduledTests.createSuccess'))
    showAddForm.value = false
    resetNewForm()
    await loadPlansAndModels()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creating.value = false
  }
}

function startEdit(plan: SubsiteScheduledTestPlan) {
  editingPlanId.value = plan.id
  customCronForms.edit = !presetOptionsFor(plan.quality_check_enabled).some((opt) => opt.value === plan.cron_expression)
  const cfg = plan.quality_config || defaultQualityConfig()
  const cond = cfg.stop_condition || defaultChanshuiStopCondition()
  Object.assign(editForm, {
    group_id: plan.group_id ? String(plan.group_id) : '',
    model_id: plan.model_id,
    cron_expression: plan.cron_expression,
    enabled: plan.enabled,
    max_results: plan.max_results || 20,
    auto_recover: plan.auto_recover,
    quality_check_enabled: plan.quality_check_enabled,
    quality_config: {
      protocol: cfg.protocol || 'auto',
      timeout: clampTimeout(cfg.timeout || 180),
      sections: cfg.sections?.length ? [...cfg.sections] : ['fingerprint'],
      stop_condition: {
        match: cond.match || 'any',
        expected_model: cond.expected_model || '',
        rules: cond.rules?.length ? cond.rules.map((r) => ({ ...r })) : [{ type: 'fingerprint_mismatch' }],
      },
    },
  })
}

async function handleUpdate() {
  if (!editingPlanId.value || updating.value || !canSubmitForm(editForm)) return
  updating.value = true
  try {
    const parsedGroupId = Number(editForm.group_id)
    await subsiteAdminAPI.updateSelfOperatedScheduledTestPlan(editingPlanId.value, {
      group_id: Number.isInteger(parsedGroupId) && parsedGroupId > 0 ? parsedGroupId : null,
      model_id: editForm.model_id.trim(),
      cron_expression: editForm.cron_expression,
      enabled: editForm.enabled,
      max_results: Math.min(50, Math.max(1, Number(editForm.max_results) || 20)),
      auto_recover: editForm.quality_check_enabled ? true : editForm.auto_recover,
      quality_check_enabled: editForm.quality_check_enabled,
      quality_provider: 'quality_audit',
      ...(editForm.quality_check_enabled ? { quality_config: editForm.quality_config } : {}),
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.scheduledTests.updateSuccess'))
    editingPlanId.value = null
    await loadPlansAndModels()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updating.value = false
  }
}

async function handleToggleEnabled(plan: SubsiteScheduledTestPlan, nextEnabled: boolean) {
  if (props.readOnly || togglingPlanId.value === plan.id) return
  togglingPlanId.value = plan.id
  try {
    await subsiteAdminAPI.updateSelfOperatedScheduledTestPlan(plan.id, { enabled: nextEnabled })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.scheduledTests.updateSuccess'))
    await loadPlansAndModels()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    togglingPlanId.value = null
  }
}

async function confirmDeletePlan() {
  if (!pendingDeletePlan.value) return
  const target = pendingDeletePlan.value
  pendingDeletePlan.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedScheduledTestPlan(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.scheduledTests.deleteSuccess'))
    if (expandedPlanId.value === target.id) {
      resultsReqGen++
      expandedPlanId.value = null
      results.value = []
      selectedResultId.value = null
      stopPolling()
    }
    await loadPlansAndModels()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function stopPolling() {
  pollReqGen++
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

async function loadPlanResults(planId: number, silent = false) {
  const reqGen = ++resultsReqGen
  if (!silent) loadingResults.value = true
  try {
    const afterId = silent && results.value.length > 0 ? results.value[0].id : undefined
    const fetched = await subsiteAdminAPI.listSelfOperatedScheduledTestResults(planId, {
      limit: 20,
      after_id: afterId,
    })
    if (reqGen !== resultsReqGen || expandedPlanId.value !== planId) {
      return
    }
    if (silent && afterId) {
      if (fetched.length > 0) {
        const merged = [...fetched, ...results.value]
        results.value = merged.slice(0, 50)
      }
    } else {
      results.value = fetched
      selectedResultId.value = fetched[0]?.id ?? null
    }
  } catch (error) {
    if (reqGen !== resultsReqGen || expandedPlanId.value !== planId) {
      return
    }
    if (!silent) {
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    }
  } finally {
    if (!silent && reqGen === resultsReqGen) {
      loadingResults.value = false
    }
  }
}

async function pollActiveAuditPlan(planId: number) {
  const accountId = props.account?.id
  if (!accountId || expandedPlanId.value !== planId) {
    stopPolling()
    return
  }
  const currentPollGen = pollReqGen
  try {
    const planResp = await subsiteAdminAPI.listSelfOperatedScheduledTestPlans(accountId)
    if (currentPollGen !== pollReqGen || props.account?.id !== accountId || expandedPlanId.value !== planId) {
      return
    }
    if (planResp?.plans) {
      plans.value = planResp.plans
    }
    if (planResp?.quota) {
      quota.value = planResp.quota
    }
    await loadPlanResults(planId, true)
    if (currentPollGen !== pollReqGen || expandedPlanId.value !== planId) {
      return
    }
    const refreshed = (planResp?.plans ?? []).find((p) => p.id === planId)
    if (!refreshed || !refreshed.active_audit) {
      stopPolling()
    }
  } catch {
    // Silent background poll; keep timer until next tick or collapse.
  }
}

function toggleExpand(planId: number) {
  stopPolling()
  resultsReqGen++
  results.value = []
  selectedResultId.value = null
  if (expandedPlanId.value === planId) {
    expandedPlanId.value = null
    loadingResults.value = false
    return
  }
  expandedPlanId.value = planId
  void loadPlanResults(planId, false)
  const target = plans.value.find((p) => p.id === planId)
  if (target?.active_audit) {
    pollTimer = setInterval(() => {
      if (expandedPlanId.value === planId) {
        void pollActiveAuditPlan(planId)
      } else {
        stopPolling()
      }
    }, 15000)
  }
}

const selectedResult = computed(() =>
  results.value.find((r) => r.id === selectedResultId.value) ?? results.value[0] ?? null,
)

interface ParsedSubsiteAuditReport {
  provider?: string
  audit_id?: string
  verdict?: Record<string, unknown>
  decision?: { status?: string; reason?: string }
}

const selectedParsedAudit = computed<ParsedSubsiteAuditReport | null>(() => {
  const raw = selectedResult.value?.response_text
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && parsed.provider === 'quality_audit') {
      return parsed as ParsedSubsiteAuditReport
    }
    return null
  } catch {
    return null
  }
})

const selectedAuditTotalScore = computed(() => {
  const total = auditRecord(selectedParsedAudit.value?.verdict?.total)
  const score = typeof total.score === 'number' ? total.score : '—'
  const max = typeof total.max === 'number' ? total.max : '—'
  return `${score} / ${max}`
})

const selectedAuditSections = computed(() => {
  const verdict = selectedParsedAudit.value?.verdict || {}
  return SUBSITE_ALLOWED_SECTIONS.filter((name) => Object.prototype.hasOwnProperty.call(verdict, name)).map((name) => {
    const val = auditRecord(verdict[name])
    let score: string | null = null
    if (typeof val.score === 'number') {
      const max = val.max_score ?? val.max
      score = typeof max === 'number' ? `${val.score} / ${max}` : String(val.score)
    }
    let summary = t('subsiteAdmin.selfOperated.scheduledTests.auditNoConclusion')
    if (name === 'fingerprint' && typeof val.top_model === 'string') {
      summary = `${t('subsiteAdmin.selfOperated.scheduledTests.auditFingerprintCandidate')}${val.top_model}`
    } else if (typeof val.reason === 'string' && val.reason) {
      summary = val.reason
    } else if (typeof val.note === 'string' && val.note) {
      summary = val.note
    } else if (typeof val.status === 'string' && val.status) {
      summary = val.status
    }
    return { name, score, summary }
  })
})

function auditProgressLabel(plan: SubsiteScheduledTestPlan): string {
  if (!plan.enabled) return t('subsiteAdmin.selfOperated.scheduledTests.auditPlanDisabled')
  const st = plan.active_audit?.status
  if (st === 'running') return t('subsiteAdmin.selfOperated.scheduledTests.auditRunning')
  if (st === 'queued') return t('subsiteAdmin.selfOperated.scheduledTests.auditQueued')
  if (st === 'submitting') return t('subsiteAdmin.selfOperated.scheduledTests.auditSubmitting')
  return t('subsiteAdmin.selfOperated.scheduledTests.auditWaiting')
}

function statusLabel(status: string): string {
  switch (status) {
    case 'success':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusSuccess')
    case 'audit_pass':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusAuditPass')
    case 'audit_fail':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusAuditFail')
    case 'degraded':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusDegraded')
    case 'completed':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusCompleted')
    case 'unknown':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusUnknown')
    case 'running':
      return t('subsiteAdmin.selfOperated.scheduledTests.statusRunning')
    default:
      return t('subsiteAdmin.selfOperated.scheduledTests.statusFailed')
  }
}

function statusBadgeClass(status: string): string {
  if (status === 'success' || status === 'audit_pass') {
    return 'bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-400'
  }
  if (status === 'degraded' || status === 'audit_fail') {
    return 'bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-400'
  }
  if (status === 'completed' || status === 'running') {
    return 'bg-blue-100 text-blue-700 dark:bg-blue-500/20 dark:text-blue-400'
  }
  if (status === 'unknown') {
    return 'bg-elevated text-toned'
  }
  return 'bg-red-100 text-red-700 dark:bg-red-500/20 dark:text-red-400'
}

watch(
  () => [props.show, props.account?.id] as const,
  ([visible, accountId]) => {
    stopPolling()
    resultsReqGen++
    loadingResults.value = false
    if (visible && accountId) {
      showAddForm.value = false
      editingPlanId.value = null
      expandedPlanId.value = null
      results.value = []
      selectedResultId.value = null
      void loadPlansAndModels()
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  stopPolling()
})
</script>

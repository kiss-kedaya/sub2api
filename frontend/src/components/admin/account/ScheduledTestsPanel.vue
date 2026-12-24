<template>
  <BaseDialog
    :show="show"
    :title="t('admin.scheduledTests.title')"
    width="wide"
    @close="emit('close')"
  >
    <div class="space-y-4">
      <!-- Add Plan Button -->
      <div class="flex items-center justify-between">
        <p class="text-sm text-muted">
          {{ t('admin.scheduledTests.title') }}
        </p>
        <UButton icon="i-kubai-plus" :label="t('admin.scheduledTests.addPlan')" @click="showAddForm = !showAddForm" />
      </div>

      <!-- Add Plan Form -->
      <div
        v-if="showAddForm"
        class="rounded-xl border border-primary-200 bg-primary-50/50 p-4 dark:border-primary-800 dark:bg-primary-900/20"
      >
        <div class="mb-3 text-sm font-medium text-toned">
          {{ t('admin.scheduledTests.addPlan') }}
        </div>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label class="mb-1 block text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.model') }}
            </label>
            <Select
              v-model="newPlan.model_id"
              :options="modelOptions"
              :placeholder="t('admin.scheduledTests.model')"
              :searchable="modelOptions.length > 5"
            />
          </div>
          <div>
            <label class="mb-1 flex items-center gap-1 text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.cronExpression') }}
              <HelpTooltip>
                <template #trigger>
                  <span class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full border border-default text-[10px] font-semibold text-muted transition-colors [@media(hover:hover)]:hover:border-primary-500 [@media(hover:hover)]:hover:text-primary-600 dark:[@media(hover:hover)]:hover:border-primary-400 dark:[@media(hover:hover)]:hover:text-primary-400">
                    ?
                  </span>
                </template>
                <div class="space-y-1.5">
                  <p class="font-medium">{{ t('admin.scheduledTests.cronTooltipTitle') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipMeaning') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipExampleEvery30Min') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipExampleHourly') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipExampleDaily') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipExampleWeekly') }}</p>
                  <p>{{ t('admin.scheduledTests.cronTooltipRange') }}</p>
                </div>
              </HelpTooltip>
            </label>
            <UFormField :help="t('admin.scheduledTests.cronHelp')">
              <UInput
                v-model="newPlan.cron_expression"
                class="w-full"
                :placeholder="'*/5 * * * *'"
              />
            </UFormField>
          </div>
          <div v-if="policyGroupSelectOptions.length > 1" class="sm:col-span-2">
            <label class="mb-1 block text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.policyGroup') }}
            </label>
            <Select
              v-model="newPlan.group_id"
              :options="policyGroupSelectOptions"
              :placeholder="t('admin.scheduledTests.policyGroupAuto')"
              :searchable="policyGroupSelectOptions.length > 6"
              data-testid="scheduled-test-create-policy-group"
            />
            <p class="mt-1 text-xs text-muted">
              {{ t('admin.scheduledTests.policyGroupHint') }}
            </p>
          </div>
          <ScheduledQualityConfig v-if="newPlan.quality_check_enabled" v-model:provider="newPlan.quality_provider" v-model:config="newPlan.quality_config" :model="newPlan.model_id" />
          <div v-if="!newPlan.quality_check_enabled" class="sm:col-span-2">
            <label class="mb-1 block text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.prompt') }}
            </label>
            <UTextarea v-model="newPlan.prompt_text" :rows="4" class="w-full" :placeholder="t('admin.scheduledTests.promptPlaceholder')" />
            <p class="mt-1 text-xs text-muted">
              {{ t('admin.scheduledTests.promptHelp') }}
            </p>
          </div>
          <div>
            <label class="mb-1 flex items-center gap-1 text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.maxResults') }}
              <HelpTooltip>
                <template #trigger>
                  <span class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full border border-default text-[10px] font-semibold text-muted transition-colors [@media(hover:hover)]:hover:border-primary-500 [@media(hover:hover)]:hover:text-primary-600 dark:[@media(hover:hover)]:hover:border-primary-400 dark:[@media(hover:hover)]:hover:text-primary-400">
                    ?
                  </span>
                </template>
                <div class="space-y-1.5">
                  <p class="font-medium">{{ t('admin.scheduledTests.maxResultsTooltipTitle') }}</p>
                  <p>{{ t('admin.scheduledTests.maxResultsTooltipMeaning') }}</p>
                  <p>{{ t('admin.scheduledTests.maxResultsTooltipBody') }}</p>
                  <p>{{ t('admin.scheduledTests.maxResultsTooltipExample') }}</p>
                  <p>{{ t('admin.scheduledTests.maxResultsTooltipRange') }}</p>
                </div>
              </HelpTooltip>
            </label>
            <UInput
              :model-value="newPlan.max_results"
              type="number"
              class="w-full"
              placeholder="100"
              @update:model-value="newPlan.max_results = String($event ?? '')"
            />
          </div>
          <div class="flex items-end">
            <label class="flex items-center gap-2 text-sm text-toned">
              <Toggle v-model="newPlan.enabled" />
              {{ t('admin.scheduledTests.enabled') }}
            </label>
          </div>
          <div class="flex items-end">
            <div>
              <label class="flex items-center gap-2 text-sm text-toned">
                <Toggle :model-value="isQualityMode(newPlan) ? true : newPlan.auto_recover" :disabled="isQualityMode(newPlan)" @update:model-value="newPlan.auto_recover = $event" />
                {{ t('admin.scheduledTests.autoRecover') }}
              </label>
              <p class="mt-0.5 text-xs text-muted">
                {{ t(qualityHintKey(newPlan)) }}
              </p>
            </div>
          </div>
          <div class="flex items-end">
            <div>
              <label class="flex items-center gap-2 text-sm text-toned">
                <Toggle v-model="newPlan.quality_check_enabled" />
                {{ t('admin.scheduledTests.qualityCheck') }}
              </label>
              <p class="mt-0.5 text-xs text-muted">
                {{ t('admin.scheduledTests.qualityCheckHelp') }}
              </p>
            </div>
          </div>
        </div>
        <div class="mt-3 flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" size="sm" :label="t('common.cancel')" @click="showAddForm = false; resetNewPlan()" />
          <UButton size="sm" :disabled="!newPlan.model_id || !newPlan.cron_expression || creating || !qualityConfigValid(newPlan)" @click="handleCreate">
            <UIcon v-if="creating" name="i-kubai-loader-circle" class="size-4 animate-spin" />
            {{ t('common.save') }}
          </UButton>
        </div>
      </div>

      <!-- Loading State -->
      <div v-if="loading" class="flex items-center justify-center py-8">
        <Icon name="refresh" size="md" class="animate-spin text-muted" :stroke-width="2" />
        <span class="ml-2 text-sm text-muted">{{ t('common.loading') }}...</span>
      </div>

      <!-- Empty State -->
      <div
        v-else-if="plans.length === 0"
        class="rounded-xl border border-dashed border-default py-10 text-center"
      >
        <Icon name="calendar" size="lg" class="mx-auto mb-2 text-muted" :stroke-width="1.5" />
        <p class="text-sm text-muted">
          {{ t('admin.scheduledTests.noPlans') }}
        </p>
      </div>

      <!-- Plans List -->
      <div v-else class="space-y-3">
        <div
          v-for="plan in plans"
          :key="plan.id"
          class="rounded-xl border border-default bg-default"
        >
          <!-- Plan Header -->
          <div
            class="flex cursor-pointer flex-wrap items-center justify-between gap-3 px-4 py-3"
            @click="toggleExpand(plan.id)"
          >
            <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-2">
              <!-- Model -->
              <div class="min-w-0 max-w-full">
                <div class="truncate text-sm font-medium text-highlighted">
                  {{ plan.model_id }}
                </div>
                <div class="mt-0.5 font-mono text-xs text-muted">
                  {{ plan.cron_expression }}
                </div>
              </div>

              <!-- Enabled Toggle -->
              <div class="flex items-center gap-1.5" @click.stop>
                <Toggle
                  :model-value="plan.enabled"
                  @update:model-value="(val: boolean) => handleToggleEnabled(plan, val)"
                />
                <span class="text-xs text-muted">
                  {{ plan.enabled ? t('admin.scheduledTests.enabled') : '' }}
                </span>
              </div>

              <!-- Auto Recover Badge -->
              <span
                v-if="plan.auto_recover || (plan.quality_check_enabled && isQualityCheckProvider(plan.quality_provider))"
                class="inline-flex items-center rounded-full bg-emerald-100 px-2 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-400"
              >
                {{ t('admin.scheduledTests.autoRecover') }}
              </span>

              <!-- Quality Check Badge -->
              <span
                v-if="plan.quality_check_enabled"
                class="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-700 dark:bg-amber-500/20 dark:text-amber-400"
              >
                {{ t('admin.scheduledTests.qualityCheck') }}
              </span>

              <!-- Policy Group Badge -->
              <span
                v-if="plan.group_id"
                class="inline-flex items-center rounded-full bg-primary-100 px-2 py-0.5 text-xs font-medium text-primary-700 dark:bg-primary-500/20 dark:text-primary-300"
                data-testid="scheduled-test-policy-group-badge"
              >
                {{ policyGroupLabel(plan.group_id) }}
              </span>
            </div>

            <div class="flex shrink-0 flex-wrap items-center gap-3">
              <span v-if="plan.active_audit" class="text-xs text-blue-600 dark:text-blue-400" :title="plan.active_audit.id">{{ t('admin.scheduledTests.auditPending') }} · {{ plan.active_audit.status }}</span>
              <!-- Last Run -->
              <div v-if="plan.last_run_at" class="hidden text-right text-xs text-muted sm:block">
                <div>{{ t('admin.scheduledTests.lastRun') }}</div>
                <div>{{ formatDateTime(plan.last_run_at) }}</div>
              </div>

              <!-- Next Run -->
              <div v-if="plan.next_run_at" class="hidden text-right text-xs text-muted sm:block">
                <div>{{ t('admin.scheduledTests.nextRun') }}</div>
                <div>{{ formatDateTime(plan.next_run_at) }}</div>
              </div>

              <!-- Actions -->
              <div class="flex items-center gap-1" @click.stop>
                <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-pencil" square :title="t('admin.scheduledTests.editPlan')" :aria-label="t('admin.scheduledTests.editPlan')" @click="startEdit(plan)" />
                <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-trash" square :title="t('admin.scheduledTests.deletePlan')" :aria-label="t('admin.scheduledTests.deletePlan')" @click="confirmDeletePlan(plan)" />
              </div>

              <!-- Expand indicator -->
              <Icon
                name="chevronDown"
                size="sm"
                :class="[
                  'text-muted transition-transform duration-200',
                  expandedPlanId === plan.id ? 'rotate-180' : ''
                ]"
              />
            </div>
          </div>

          <!-- Edit Form -->
          <div
            v-if="editingPlanId === plan.id"
            class="border-t border-blue-100 bg-blue-50/50 px-4 py-3 dark:border-blue-900 dark:bg-blue-900/10"
            @click.stop
          >
            <div class="mb-2 text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.editPlan') }}
            </div>
            <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label class="mb-1 block text-xs font-medium text-muted">
                  {{ t('admin.scheduledTests.model') }}
                </label>
                <Select
                  v-model="editForm.model_id"
                  :options="modelOptions"
                  :placeholder="t('admin.scheduledTests.model')"
                  :searchable="modelOptions.length > 5"
                />
              </div>
              <div>
                <label class="mb-1 flex items-center gap-1 text-xs font-medium text-muted">
                  {{ t('admin.scheduledTests.cronExpression') }}
                  <HelpTooltip>
                    <template #trigger>
                      <span class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full border border-default text-[10px] font-semibold text-muted transition-colors [@media(hover:hover)]:hover:border-primary-500 [@media(hover:hover)]:hover:text-primary-600 dark:[@media(hover:hover)]:hover:border-primary-400 dark:[@media(hover:hover)]:hover:text-primary-400">
                        ?
                      </span>
                    </template>
                    <div class="space-y-1.5">
                      <p class="font-medium">{{ t('admin.scheduledTests.cronTooltipTitle') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipMeaning') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipExampleEvery30Min') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipExampleHourly') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipExampleDaily') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipExampleWeekly') }}</p>
                      <p>{{ t('admin.scheduledTests.cronTooltipRange') }}</p>
                    </div>
                  </HelpTooltip>
                </label>
                <UFormField :help="t('admin.scheduledTests.cronHelp')">
                  <UInput
                    v-model="editForm.cron_expression"
                    class="w-full"
                    :placeholder="'*/5 * * * *'"
                  />
                </UFormField>
              </div>
              <div v-if="policyGroupSelectOptions.length > 1" class="sm:col-span-2">
                <label class="mb-1 block text-xs font-medium text-muted">
                  {{ t('admin.scheduledTests.policyGroup') }}
                </label>
                <Select
                  v-model="editForm.group_id"
                  :options="policyGroupSelectOptions"
                  :placeholder="t('admin.scheduledTests.policyGroupAuto')"
                  :searchable="policyGroupSelectOptions.length > 6"
                  data-testid="scheduled-test-edit-policy-group"
                />
                <p class="mt-1 text-xs text-muted">
                  {{ t('admin.scheduledTests.policyGroupHint') }}
                </p>
              </div>
              <ScheduledQualityConfig v-if="editForm.quality_check_enabled" v-model:provider="editForm.quality_provider" v-model:config="editForm.quality_config" :model="editForm.model_id" />
              <div v-if="!editForm.quality_check_enabled" class="sm:col-span-2">
                <label class="mb-1 block text-xs font-medium text-muted">
                  {{ t('admin.scheduledTests.prompt') }}
                </label>
                <UTextarea v-model="editForm.prompt_text" :rows="4" class="w-full" :placeholder="t('admin.scheduledTests.promptPlaceholder')" />
                <p class="mt-1 text-xs text-muted">
                  {{ t('admin.scheduledTests.promptHelp') }}
                </p>
              </div>
              <div>
                <label class="mb-1 flex items-center gap-1 text-xs font-medium text-muted">
                  {{ t('admin.scheduledTests.maxResults') }}
                  <HelpTooltip>
                    <template #trigger>
                      <span class="inline-flex h-4 w-4 cursor-help items-center justify-center rounded-full border border-default text-[10px] font-semibold text-muted transition-colors [@media(hover:hover)]:hover:border-primary-500 [@media(hover:hover)]:hover:text-primary-600 dark:[@media(hover:hover)]:hover:border-primary-400 dark:[@media(hover:hover)]:hover:text-primary-400">
                        ?
                      </span>
                    </template>
                    <div class="space-y-1.5">
                      <p class="font-medium">{{ t('admin.scheduledTests.maxResultsTooltipTitle') }}</p>
                      <p>{{ t('admin.scheduledTests.maxResultsTooltipMeaning') }}</p>
                      <p>{{ t('admin.scheduledTests.maxResultsTooltipBody') }}</p>
                      <p>{{ t('admin.scheduledTests.maxResultsTooltipExample') }}</p>
                      <p>{{ t('admin.scheduledTests.maxResultsTooltipRange') }}</p>
                    </div>
                  </HelpTooltip>
                </label>
                <UInput
                  :model-value="editForm.max_results"
                  type="number"
                  class="w-full"
                  placeholder="100"
                  @update:model-value="editForm.max_results = String($event ?? '')"
                />
              </div>
              <div class="flex items-end">
                <label class="flex items-center gap-2 text-sm text-toned">
                  <Toggle v-model="editForm.enabled" />
                  {{ t('admin.scheduledTests.enabled') }}
                </label>
              </div>
              <div class="flex items-end">
                <div>
                  <label class="flex items-center gap-2 text-sm text-toned">
                    <Toggle :model-value="isQualityMode(editForm) ? true : editForm.auto_recover" :disabled="isQualityMode(editForm)" @update:model-value="editForm.auto_recover = $event" />
                    {{ t('admin.scheduledTests.autoRecover') }}
                  </label>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t(qualityHintKey(editForm)) }}
                  </p>
                </div>
              </div>
              <div class="flex items-end">
                <div>
                  <label class="flex items-center gap-2 text-sm text-toned">
                    <Toggle v-model="editForm.quality_check_enabled" />
                    {{ t('admin.scheduledTests.qualityCheck') }}
                  </label>
                  <p class="mt-0.5 text-xs text-muted">
                    {{ t('admin.scheduledTests.qualityCheckHelp') }}
                  </p>
                </div>
              </div>
            </div>
            <div class="mt-3 flex justify-end gap-2">
              <UButton color="neutral" variant="subtle" size="sm" :label="t('common.cancel')" @click="cancelEdit" />
              <UButton size="sm" :disabled="!editForm.model_id || !editForm.cron_expression || updating || !qualityConfigValid(editForm)" @click="handleEdit">
                <UIcon v-if="updating" name="i-kubai-loader-circle" class="size-4 animate-spin" />
                {{ t('common.save') }}
              </UButton>
            </div>
          </div>

          <!-- Expanded Results Section -->
          <div
            v-if="expandedPlanId === plan.id"
            class="border-t border-muted px-4 py-3"
          >
            <div class="mb-2 text-xs font-medium text-muted">
              {{ t('admin.scheduledTests.results') }}
            </div>
            <div v-if="plan.quality_check_enabled && plan.quality_provider === 'chanshui'" class="mb-3 rounded-lg bg-blue-50 p-3 text-xs text-blue-800 dark:bg-blue-900/20 dark:text-blue-200" data-testid="audit-progress" role="status">
              <div class="font-medium">{{ t('admin.scheduledTests.chanshui') }} · {{ auditProgressLabel(plan) }}</div>
              <div v-if="plan.active_audit?.id" class="mt-1 font-mono">{{ plan.active_audit.id }}</div>
              <div v-if="plan.next_run_at" class="mt-1">{{ t('admin.scheduledTests.nextRun') }}: {{ formatDateTime(plan.next_run_at) }}</div>
              <p class="mt-1">{{ t('admin.scheduledTests.auditHistoryHint') }}</p>
            </div>

            <!-- Results Loading -->
            <div v-if="loadingResults" class="flex items-center justify-center py-4">
              <Icon name="refresh" size="sm" class="animate-spin text-muted" :stroke-width="2" />
              <span class="ml-2 text-xs text-muted">{{ t('common.loading') }}...</span>
            </div>

            <!-- No Results -->
            <div
              v-else-if="displayedResults.length === 0"
              class="py-4 text-center text-xs text-muted"
            >
              {{ t('admin.scheduledTests.noResults') }}
            </div>

            <!-- Results History -->
            <div v-else class="grid min-h-112 grid-cols-1 gap-3 lg:grid-cols-[15rem_minmax(0,1fr)]">
              <div class="max-h-128 space-y-2 overflow-y-auto pr-1">
                <UButton
                  v-for="result in displayedResults"
                  :key="result.id"
                  color="neutral"
                  :variant="selectedResult?.id === result.id ? 'soft' : 'ghost'"
                  class="block w-full p-3 text-left"
                  @click="selectResult(result.id)"
                >
                  <div class="flex items-start justify-between gap-2">
                    <span class="text-xs font-semibold text-highlighted">
                      {{ formatDateTime(result.started_at) }}
                    </span>
                    <span
                      :class="[
                        'shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium',
                        (result.status === 'success' || result.status === 'audit_pass')
                          ? 'bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-400'
                          : result.status === 'completed'
                            ? 'bg-blue-100 text-blue-700 dark:bg-blue-500/20 dark:text-blue-400'
                          : (result.status === 'degraded' || result.status === 'audit_fail')
                            ? 'bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-400'
                            : result.status === 'unknown'
                              ? 'bg-elevated text-toned'
                            : result.status === 'running'
                              ? 'bg-blue-100 text-blue-700 dark:bg-blue-500/20 dark:text-blue-400'
                              : 'bg-red-100 text-red-700 dark:bg-red-500/20 dark:text-red-400'
                      ]"
                    >
                      {{ resultStatusLabel(result.status) }}
                    </span>
                  </div>
                  <div class="mt-1 flex items-center gap-2 text-xs text-muted">
                    <span class="font-mono text-[10px] text-muted">#{{ result.id }}</span>
                    <span>{{ resultMethodLabel(auditReports.get(result.id)) }}</span>
                    <span>{{ result.latency_ms > 0 ? `${result.latency_ms}ms` : '—' }}</span>
                  </div>
                </UButton>
              </div>

              <div v-if="selectedResult" class="min-w-0 rounded-xl border border-default bg-default">
                <div class="flex flex-wrap items-center justify-between gap-3 border-b border-muted px-4 py-3">
                  <div>
                    <div class="flex items-center gap-2">
                      <span class="text-sm font-semibold text-highlighted">
                        {{ resultStatusLabel(selectedResult.status) }}
                      </span>
                      <span v-if="selectedResult.latency_ms > 0" class="text-xs text-muted">
                        {{ selectedResult.latency_ms }}ms
                      </span>
                    </div>
                    <div class="mt-1 text-xs text-muted">
                      <span class="font-mono text-amber-600 dark:text-amber-400">#{{ selectedResult.id }}</span>
                      · {{ formatDateTime(selectedResult.started_at) }}
                      <span v-if="selectedResult.finished_at"> · {{ formatDateTime(selectedResult.finished_at) }}</span>
                    </div>
                  </div>
                  <div v-if="!selectedReport" class="flex flex-wrap items-center justify-end gap-2">
                    <UButton
                      color="neutral"
                      variant="ghost"
                      size="xs"
                      :label="t('admin.scheduledTests.restoreOriginal')"
                      :disabled="!hasDraft"
                      data-testid="scheduled-test-restore-original"
                      @click="restoreOriginal"
                    />
                    <div class="flex items-center gap-1 rounded-lg bg-muted p-1">
                      <UButton color="neutral" :variant="previewMode === 'preview' ? 'outline' : 'ghost'" size="xs" :label="t('admin.scheduledTests.preview')" @click="previewMode = 'preview'" />
                      <UButton color="neutral" :variant="previewMode === 'source' ? 'outline' : 'ghost'" size="xs" :label="t('admin.scheduledTests.source')" @click="previewMode = 'source'" />
                    </div>
                  </div>
                </div>

                <div
                  v-if="selectedResult.error_message"
                  class="m-3 rounded-lg border p-3 text-xs"
                  :class="selectedResult.status === 'unknown' || selectedResult.status === 'completed' || selectedResult.status === 'audit_pass'
                    ? 'border-default bg-muted text-toned'
                    : 'border-red-200 bg-red-50 text-red-700 dark:border-red-900/60 dark:bg-red-900/20 dark:text-red-300'"
                >
                  <div class="mb-1 font-semibold">{{ t(selectedResult.status === 'audit_pass' ? 'admin.scheduledTests.auditPassed' : selectedResult.status === 'audit_fail' ? 'admin.scheduledTests.auditStopped' : selectedResult.status === 'completed' ? 'admin.scheduledTests.auditCompleted' : selectedResult.status === 'unknown' ? 'admin.scheduledTests.unknown' : 'admin.scheduledTests.errorMessage') }}</div>
                  <pre class="whitespace-pre-wrap break-words">{{ selectedResult.error_message }}</pre>
                </div>

                <ChanshuiAuditReport v-if="selectedChanshuiReport" :report="selectedChanshuiReport" />
                <ProbeAuditReport v-else-if="selectedProbeReport" :report="selectedProbeReport" />
                <div v-else-if="previewMode === 'preview'" class="overflow-hidden rounded-b-xl bg-muted">
                  <iframe
                    v-if="previewHtml"
                    :srcdoc="previewHtml"
                    class="h-104 w-full border-0 bg-white"
                    sandbox=""
                    referrerpolicy="no-referrer"
                    :title="t('admin.scheduledTests.preview')"
                  />
                  <div v-else class="flex min-h-64 flex-col items-center justify-center gap-3 p-6 text-center" data-testid="scheduled-test-preview-unavailable">
                    <p class="text-xs text-muted">{{ t('admin.scheduledTests.previewUnavailable') }}</p>
                    <UButton color="neutral" variant="subtle" size="xs" :label="t('admin.scheduledTests.editSource')" @click="previewMode = 'source'" />
                  </div>
                </div>
                <div v-else class="max-h-112 min-h-64 overflow-auto rounded-b-xl bg-neutral-950 p-4">
                  <textarea
                    v-model="sourceText"
                    class="min-h-56 w-full resize-y whitespace-pre-wrap break-words bg-transparent font-mono text-xs leading-5 text-neutral-200 outline-none"
                    :aria-label="t('admin.scheduledTests.source')"
                    :placeholder="t('admin.scheduledTests.noResponse')"
                    spellcheck="false"
                    data-testid="scheduled-test-source-editor"
                  />
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Delete Confirmation -->
    <ConfirmDialog
      :show="showDeleteConfirm"
      :title="t('admin.scheduledTests.deletePlan')"
      :message="t('admin.scheduledTests.confirmDelete')"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="handleDelete"
      @cancel="showDeleteConfirm = false"
    />
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import { Icon } from '@/components/icons'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import { formatDateTime } from '@/utils/format'
import { extractPreviewableHtml } from '@/utils/scheduledTestHtml'
import type { ChanshuiQualityConfig, ScheduledTestPlan, ScheduledTestResult } from '@/types'

import ScheduledQualityConfig from './ScheduledQualityConfig.vue'
import ChanshuiAuditReport from './ChanshuiAuditReport.vue'
import ProbeAuditReport from './ProbeAuditReport.vue'
import {
  completeChanshuiConfig, completeProbeConfig, defaultChanshuiConfig, isQualityCheckProvider, isQualityPolicyValid,
  parseChanshuiReport, parseProbeReport,
} from '@/utils/scheduledTestQuality'

const { t } = useI18n()
const appStore = useAppStore()
const defaultScheduledTestPrompt = '请生成可直接运行的单文件HTML，使用内联SVG绘制鹈鹕骑自行车的二维循环动画。画面以鹈鹕和自行车为主体，展示清晰的身体结构、踩踏动作和车轮转动，配合协调的背景、配色与层次。动画应流畅自然、衔接连续，并适配不同屏幕尺寸。禁止依赖外部资源，只输出完整HTML，不要代码围栏或解释文字。'

const props = defineProps<{
  show: boolean
  accountId: number | null
  modelOptions: SelectOption[]
  groupOptions?: SelectOption[]
}>()

const policyGroupSelectOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('admin.scheduledTests.policyGroupAuto') },
  ...(props.groupOptions ?? [])
])

const policyGroupLabel = (groupId?: number | null): string => {
  if (!groupId) return ''
  const match = (props.groupOptions ?? []).find((opt) => String(opt.value) === String(groupId))
  return match ? match.label : `#${groupId}`
}

const emit = defineEmits<{
  (e: 'close'): void
}>()

// State
const loading = ref(false)
const creating = ref(false)
const loadingResults = ref(false)
const plans = ref<ScheduledTestPlan[]>([])
const results = ref<ScheduledTestResult[]>([])
const expandedPlanId = ref<number | null>(null)
const selectedResultId = ref<number | null>(null)
const previewMode = ref<'preview' | 'source'>('preview')
// Frontend-only drafts keyed by result id; never written back to the backend.
const drafts = reactive(new Map<number, string>())
type QualityReport = NonNullable<ReturnType<typeof parseChanshuiReport>> | NonNullable<ReturnType<typeof parseProbeReport>>
// Cache parsed evidence by immutable result object, not repeatedly in render/filter.
const reportCache = new WeakMap<ScheduledTestResult, QualityReport | null>()
const auditReports = computed(() => new Map(results.value.map(result => {
  if (!reportCache.has(result)) reportCache.set(result, parseChanshuiReport(result.response_text) ?? parseProbeReport(result.response_text))
  return [result.id, reportCache.get(result) ?? null] as const
})))
const displayedResults = computed(() => {
  const plan = plans.value.find(plan => plan.id === expandedPlanId.value)
  const provider = plan?.quality_check_enabled ? plan.quality_provider : undefined
  return results.value.filter(result => {
    const report = auditReports.value.get(result.id)
    if (provider === 'probe') return report?.provider === 'probe'
    if (provider === 'chanshui') return report?.provider === 'chanshui'
    return !report
  })
})
const selectedResult = computed(() => displayedResults.value.find((result) => result.id === selectedResultId.value) || displayedResults.value[0] || null)
const selectedReport = computed<QualityReport | null>(() => selectedResult.value ? auditReports.value.get(selectedResult.value.id) ?? null : null)
const selectedChanshuiReport = computed(() => selectedReport.value?.provider === 'chanshui' ? selectedReport.value : null)
const selectedProbeReport = computed(() => selectedReport.value?.provider === 'probe' ? selectedReport.value : null)
const showAddForm = ref(false)
const showDeleteConfirm = ref(false)
const deletingPlan = ref<ScheduledTestPlan | null>(null)
const editingPlanId = ref<number | null>(null)
const updating = ref(false)
const editForm = reactive({
  group_id: '' as string,
  model_id: '' as string,
  prompt_text: '' as string,
  cron_expression: '' as string,
  max_results: '100' as string,
  enabled: true,
  auto_recover: false,
  quality_check_enabled: false,
  quality_provider: 'chanshui' as 'chanshui' | 'probe',
  quality_config: defaultChanshuiConfig()
})

const newPlan = reactive({
  group_id: '' as string,
  model_id: '' as string,
  prompt_text: defaultScheduledTestPrompt,
  cron_expression: '*/5 * * * *' as string,
  max_results: '100' as string,
  enabled: true,
  auto_recover: false,
  quality_check_enabled: false,
  quality_provider: 'chanshui' as 'chanshui' | 'probe',
  quality_config: defaultChanshuiConfig()
})

const resetNewPlan = () => {
  newPlan.group_id = ''
  newPlan.model_id = ''
  newPlan.prompt_text = defaultScheduledTestPrompt
  newPlan.cron_expression = '*/5 * * * *'
  newPlan.max_results = '100'
  newPlan.enabled = true
  newPlan.auto_recover = false
  newPlan.quality_check_enabled = false
  newPlan.quality_provider = 'chanshui'
  newPlan.quality_config = defaultChanshuiConfig()
}

let refreshTimer: ReturnType<typeof setInterval> | null = null
let refreshInFlight = false
let resultsRevision: string | null = null
const planRevision = (plan?: ScheduledTestPlan) => JSON.stringify([plan?.last_run_at, plan?.quality_provider, plan?.quality_check_enabled, plan?.max_results])
const resultLimit = (plan?: ScheduledTestPlan) => Math.min(Math.max(plan?.max_results || 50, 1), 200)
function stopRefresh() { if (refreshTimer) clearInterval(refreshTimer); refreshTimer = null }
onUnmounted(stopRefresh)
const refreshOpenPanel = async () => {
  const accountId = props.accountId
  if (
    !props.show ||
    !accountId ||
    creating.value ||
    updating.value ||
    loadingResults.value ||
    refreshInFlight ||
    (typeof document !== 'undefined' && (document.hidden || document.visibilityState === 'hidden'))
  ) return
  refreshInFlight = true
  try {
    const latest = await adminAPI.scheduledTests.listByAccount(accountId)
    if (!props.show || props.accountId !== accountId) return
    const existingById = new Map(plans.value.map(item => [item.id, item]))
    let plansChanged = plans.value.length !== latest.length
    const mergedPlans = latest.map((item, idx) => {
      const prev = existingById.get(item.id)
      if (prev && JSON.stringify(prev) === JSON.stringify(item)) {
        if (plans.value[idx]?.id !== item.id) plansChanged = true
        return prev
      }
      plansChanged = true
      return item
    })
    if (plansChanged) plans.value = mergedPlans
    const planId = expandedPlanId.value
    if (planId) {
      const plan = latest.find(item => item.id === planId)
      if (!plan) return
      const revision = planRevision(plan)
      if (revision === resultsRevision) return
      const afterId = results.value.reduce((id, result) => Math.max(id, result.id), 0)
      const latestResults = await adminAPI.scheduledTests.listResults(planId, resultLimit(plan), afterId)
      if (props.show && expandedPlanId.value === planId && props.accountId === accountId) {
        if (latestResults.length) {
          const known = new Set(results.value.map(result => result.id))
          results.value = [...latestResults.filter(result => !known.has(result.id)), ...results.value]
            .sort((a, b) => b.id - a.id).slice(0, resultLimit(plan))
        }
        resultsRevision = revision
        if (!results.value.some(item => item.id === selectedResultId.value)) selectedResultId.value = results.value[0]?.id ?? null
      }
    }
  } catch { /* Background refresh must not spam error toasts. */ }
  finally { refreshInFlight = false }
}

// Load before registering the immediate watcher below.
const loadPlans = async (isActive: () => boolean = () => true) => {
  const accountId = props.accountId
  if (!accountId) return
  const isCurrent = () => isActive() && props.show && props.accountId === accountId
  loading.value = true
  try {
    const data = await adminAPI.scheduledTests.listByAccount(accountId)
    if (isCurrent()) plans.value = data
  } catch (error: any) {
    if (isCurrent()) appStore.showError(error?.message || 'Failed to load plans')
  } finally {
    if (isCurrent()) loading.value = false
  }
}

watch(
  [() => props.show, () => props.accountId],
  async ([visible, accountId], [wasVisible, previousAccountId], onCleanup) => {
    let active = true
    onCleanup(() => { active = false; stopRefresh() })
    plans.value = []
    results.value = []
    expandedPlanId.value = null
    selectedResultId.value = null
    resultsRevision = null
    drafts.clear()
    if (visible && accountId && (!wasVisible || accountId !== previousAccountId)) {
      await loadPlans(() => active)
      if (!active) return
      stopRefresh()
      if (props.show) {
        refreshTimer = setInterval(() => {
          if (typeof document !== 'undefined' && (document.hidden || document.visibilityState === 'hidden')) return
          void refreshOpenPanel()
        }, 15000)
      }
    } else if (!visible || !accountId) {
      loading.value = false
      stopRefresh()
      plans.value = []
      results.value = []
      expandedPlanId.value = null
      selectedResultId.value = null
      previewMode.value = 'preview'
      showAddForm.value = false
      showDeleteConfirm.value = false
    }
  },
  { immediate: true }
)

const handleCreate = async () => {
  if (!props.accountId || !newPlan.model_id || !newPlan.cron_expression) return
  creating.value = true
  try {
    const maxResults = Number(newPlan.max_results) || 100
    const parsedGroupId = Number(newPlan.group_id)
    await adminAPI.scheduledTests.create({
      account_id: props.accountId,
      ...(Number.isInteger(parsedGroupId) && parsedGroupId > 0 ? { group_id: parsedGroupId } : {}),
      model_id: newPlan.model_id,
      prompt_text: newPlan.prompt_text,
      cron_expression: newPlan.cron_expression,
      enabled: newPlan.enabled,
      max_results: maxResults,
      auto_recover: newPlan.auto_recover,
      quality_check_enabled: newPlan.quality_check_enabled,
      quality_provider: newPlan.quality_provider,
      quality_config: newPlan.quality_config
    })
    appStore.showSuccess(t('admin.scheduledTests.createSuccess'))
    showAddForm.value = false
    resetNewPlan()
    await loadPlans()
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to create plan')
  } finally {
    creating.value = false
  }
}

const handleToggleEnabled = async (plan: ScheduledTestPlan, enabled: boolean) => {
  try {
    const updated = await adminAPI.scheduledTests.update(plan.id, { enabled })
    const index = plans.value.findIndex((p) => p.id === plan.id)
    if (index !== -1) {
      plans.value[index] = updated
    }
    appStore.showSuccess(t('admin.scheduledTests.updateSuccess'))
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to update plan')
  }
}

const startEdit = (plan: ScheduledTestPlan) => {
  editingPlanId.value = plan.id
  editForm.group_id = plan.group_id ? String(plan.group_id) : ''
  editForm.model_id = plan.model_id
  editForm.prompt_text = plan.prompt_text || defaultScheduledTestPrompt
  editForm.cron_expression = plan.cron_expression
  editForm.max_results = String(plan.max_results)
  editForm.enabled = plan.enabled
  editForm.auto_recover = plan.auto_recover
  editForm.quality_check_enabled = plan.quality_check_enabled
  // Legacy pelican plans are normalized server-side to chanshui-with-check-off;
  // only a stored probe provider keeps its own config.
  editForm.quality_provider = plan.quality_provider === 'probe' ? 'probe' : 'chanshui'
  editForm.quality_config = editForm.quality_provider === 'probe'
    ? completeProbeConfig(plan.quality_config)
    : completeChanshuiConfig(plan.quality_config)
}

const cancelEdit = () => {
  editingPlanId.value = null
}

const handleEdit = async () => {
  if (!editingPlanId.value || !editForm.model_id || !editForm.cron_expression) return
  updating.value = true
  try {
    const parsedGroupId = Number(editForm.group_id)
    const updated = await adminAPI.scheduledTests.update(editingPlanId.value, {
      group_id: Number.isInteger(parsedGroupId) && parsedGroupId > 0 ? parsedGroupId : null,
      model_id: editForm.model_id,
      prompt_text: editForm.prompt_text,
      cron_expression: editForm.cron_expression,
      max_results: Number(editForm.max_results) || 100,
      enabled: editForm.enabled,
      auto_recover: editForm.auto_recover,
      quality_check_enabled: editForm.quality_check_enabled,
      quality_provider: editForm.quality_provider,
      quality_config: editForm.quality_config
    })
    const index = plans.value.findIndex((p) => p.id === editingPlanId.value)
    if (index !== -1) {
      plans.value[index] = updated
    }
    appStore.showSuccess(t('admin.scheduledTests.updateSuccess'))
    editingPlanId.value = null
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to update plan')
  } finally {
    updating.value = false
  }
}

const confirmDeletePlan = (plan: ScheduledTestPlan) => {
  deletingPlan.value = plan
  showDeleteConfirm.value = true
}

const handleDelete = async () => {
  if (!deletingPlan.value) return
  try {
    await adminAPI.scheduledTests.delete(deletingPlan.value.id)
    appStore.showSuccess(t('admin.scheduledTests.deleteSuccess'))
    plans.value = plans.value.filter((p) => p.id !== deletingPlan.value!.id)
    if (expandedPlanId.value === deletingPlan.value.id) {
      expandedPlanId.value = null
      results.value = []
    }
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to delete plan')
  } finally {
    showDeleteConfirm.value = false
    deletingPlan.value = null
  }
}

const toggleExpand = async (planId: number) => {
  resultsRevision = null
  if (expandedPlanId.value === planId) {
    expandedPlanId.value = null
    results.value = []
    selectedResultId.value = null
    return
  }

  expandedPlanId.value = planId
  selectedResultId.value = null
  previewMode.value = 'preview'
  loadingResults.value = true
  try {
    const plan = plans.value.find(plan => plan.id === planId)
    const revision = planRevision(plan)
    const loaded = await adminAPI.scheduledTests.listResults(planId, resultLimit(plan))
    if (!props.show || expandedPlanId.value !== planId) return
    results.value = loaded
    resultsRevision = revision
    selectedResultId.value = results.value[0]?.id ?? null
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load results')
    results.value = []
  } finally {
    loadingResults.value = false
  }
}

const selectResult = (resultId: number) => {
  selectedResultId.value = resultId
  previewMode.value = 'preview'
}

function isQualityMode(form: { quality_check_enabled: boolean; quality_provider?: string }) {
  return form.quality_check_enabled && isQualityCheckProvider(form.quality_provider)
}
function qualityHintKey(form: { quality_check_enabled: boolean; quality_provider?: string }) {
  if (!isQualityMode(form)) return 'admin.scheduledTests.autoRecoverHelp'
  return form.quality_provider === 'probe' ? 'admin.scheduledTests.probePolicyHint' : 'admin.scheduledTests.auditPolicyHint'
}
function qualityConfigValid(form: { quality_check_enabled: boolean; quality_provider?: string; quality_config: ChanshuiQualityConfig }) {
  if (!isQualityMode(form)) return true
  return isQualityPolicyValid(form.quality_provider, form.quality_config)
}
function resultMethodLabel(report: QualityReport | null | undefined) {
  if (report?.provider === 'probe') return t('admin.scheduledTests.customProbe')
  if (report) return t('admin.scheduledTests.chanshui')
  return t('admin.scheduledTests.legacyResult')
}

function auditProgressLabel(plan: ScheduledTestPlan) {
  if (!plan.enabled) return t('admin.scheduledTests.auditPlanDisabled')
  const state = plan.active_audit?.status
  if (state === 'running') return t('admin.scheduledTests.auditRunning')
  if (state === 'queued') return t('admin.scheduledTests.auditQueued')
  if (state === 'submitting') return t('admin.scheduledTests.auditSubmitting')
  return t('admin.scheduledTests.auditWaiting')
}

const resultStatusLabel = (status: string) => {
  if (status === 'audit_pass') return t('admin.scheduledTests.auditPassed')
  if (status === 'audit_fail') return t('admin.scheduledTests.auditStopped')
  if (status === 'completed') return t('admin.scheduledTests.auditCompleted')
  if (status === 'success') return t('admin.scheduledTests.success')
  if (status === 'degraded') return t('admin.scheduledTests.degraded')
  if (status === 'unknown') return t('admin.scheduledTests.unknown')
  if (status === 'running') return t('admin.scheduledTests.running')
  return t('admin.scheduledTests.failed')
}

const hasDraft = computed(() => selectedResult.value ? drafts.has(selectedResult.value.id) : false)
const sourceText = computed<string>({
  get: () => {
    const result = selectedResult.value
    if (!result) return ''
    return drafts.has(result.id) ? drafts.get(result.id)! : (result.response_text ?? '')
  },
  set: (value: string) => {
    if (selectedResult.value) drafts.set(selectedResult.value.id, value)
  }
})
const previewHtml = computed(() => {
  const result = selectedResult.value
  if (!result) return null
  const raw = drafts.has(result.id) ? drafts.get(result.id)! : (result.response_text ?? '')
  return extractPreviewableHtml(raw)
})
const restoreOriginal = () => {
  if (selectedResult.value) drafts.delete(selectedResult.value.id)
}
</script>

<template>
  <div class="space-y-5" data-testid="subsite-panel-self-operated">
    <!-- Segmented Switcher -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap gap-2">
        <UButton
          size="sm"
          :color="activeSubtab === 'groups' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'groups' ? 'solid' : 'outline'"
          icon="i-lucide-layers"
          :label="t('subsiteAdmin.selfOperated.subtabs.groups')"
          data-testid="self-operated-subtab-groups"
          @click="switchSubtab('groups')"
        />
        <UButton
          size="sm"
          :color="activeSubtab === 'accounts' ? 'primary' : 'neutral'"
          :variant="activeSubtab === 'accounts' ? 'solid' : 'outline'"
          icon="i-lucide-server"
          :label="t('subsiteAdmin.selfOperated.subtabs.accounts')"
          data-testid="self-operated-subtab-accounts"
          @click="switchSubtab('accounts')"
        />
      </div>
    </div>

    <!-- ==================== SUBTAB A: SELF-OPERATED GROUPS ==================== -->
    <div v-if="activeSubtab === 'groups'" class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div>
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.selfOperated.groups.title') }}
            </h2>
            <p class="mt-1 text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.selfOperated.groups.description') }}
            </p>
          </div>
          <UButton
            color="primary"
            icon="i-lucide-plus"
            class="w-full shrink-0 justify-center sm:w-auto"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.groups.createButton')"
            data-testid="open-create-self-operated-group-btn"
            @click="openCreateGroupDialog"
          />
        </div>

        <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
          <SearchInput
            v-model="groupsQuery.search"
            class="min-w-0 flex-1"
            :placeholder="t('subsiteAdmin.selfOperated.groups.searchPlaceholder')"
            data-testid="self-operated-groups-search"
            @update:model-value="handleGroupsSearch"
          />
          <div class="grid grid-cols-2 gap-2 sm:contents">
            <div class="w-full sm:w-44">
              <Select
                v-model="groupsQuery.platform"
                :options="platformFilterOptions"
                :searchable="false"
                @update:model-value="handleGroupsFilter"
              />
            </div>
            <div class="w-full sm:w-40">
              <Select
                v-model="groupsQuery.status"
                :options="statusFilterOptions"
                :searchable="false"
                @update:model-value="handleGroupsFilter"
              />
            </div>
          </div>
        </div>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="groupColumns"
          :data="groups"
          :loading="groupsLoading"
          row-key="id"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1.5 font-medium text-highlighted">
                <span>{{ row.name }}</span>
                <UBadge v-if="row.is_exclusive" color="warning" variant="subtle" size="xs">
                  {{ t('availableChannels.exclusive') }}
                </UBadge>
              </div>
              <p v-if="row.description" class="mt-0.5 text-xs text-muted">{{ row.description }}</p>
            </div>
          </template>

          <template #cell-platform="{ row }">
            <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
          </template>

          <template #cell-funding_mode="{ row }">
            <div class="flex items-center gap-1.5">
              <UBadge
                :color="row.self_operated_funding_mode === 'bonus_only' ? 'success' : 'primary'"
                variant="subtle"
                size="sm"
                :data-testid="`self-operated-group-mode-${row.id}`"
              >
                {{ fundingModeLabel(row.self_operated_funding_mode) }}
              </UBadge>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-left-right"
                square
                :disabled="readOnly"
                :title="t('subsiteAdmin.selfOperated.groups.switchModeConfirmTitle')"
                :data-testid="`switch-self-operated-group-mode-${row.id}`"
                @click="requestSwitchFundingMode(row)"
              />
            </div>
          </template>

          <template #cell-rate_multiplier="{ row }">
            <span class="font-medium tabular-nums text-highlighted">
              {{ formatSubsiteRate(row.rate_multiplier) }}
            </span>
          </template>

          <template #cell-accounts="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-xs tabular-nums text-muted">
                {{ t('subsiteAdmin.selfOperated.groups.boundCountLabel', {
                  active: row.active_account_count ?? 0,
                  total: row.account_count ?? 0,
                }) }}
              </span>
              <UBadge
                v-if="row.status === 'active' && (row.active_account_count ?? 0) === 0"
                color="warning"
                variant="subtle"
                size="xs"
                :data-testid="`self-operated-group-zero-accounts-${row.id}`"
              >
                {{ t('subsiteAdmin.selfOperated.groups.zeroActiveAccountsBadge') }}
              </UBadge>
            </div>
          </template>

          <template #cell-status="{ row }">
            <div class="flex items-center gap-2">
              <USwitch
                :model-value="row.status === 'active'"
                size="sm"
                :disabled="readOnly"
                :data-testid="`toggle-self-operated-group-status-${row.id}`"
                @update:model-value="(val: boolean) => handleToggleGroupStatus(row, val)"
              />
              <span class="text-xs text-muted">
                {{ row.status === 'active' ? t('subsiteAdmin.selfOperated.groups.statusActive') : t('subsiteAdmin.selfOperated.groups.statusDisabled') }}
              </span>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                size="xs"
                color="primary"
                variant="subtle"
                icon="i-lucide-link"
                :disabled="readOnly"
                :label="t('subsiteAdmin.selfOperated.groups.bindAccountsButton')"
                :data-testid="`bind-self-operated-group-accounts-${row.id}`"
                @click="openBindAccountsDialog(row)"
              />
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                tone="primary"
                :disabled="readOnly"
                :data-testid="`edit-self-operated-group-${row.id}`"
                @click="openEditGroupDialog(row)"
              />
              <AdminRowAction
                :label="t('common.delete')"
                icon="trash"
                tone="danger"
                :disabled="readOnly"
                :data-testid="`delete-self-operated-group-${row.id}`"
                @click="pendingDeleteGroup = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-lucide-layers" :title="t('subsiteAdmin.selfOperated.groups.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="groupsTotal > 0"
        :page="groupsQuery.page"
        :total="groupsTotal"
        :page-size="groupsQuery.page_size"
        @update:page="handleGroupsPageChange"
        @update:pageSize="handleGroupsPageSizeChange"
      />
    </div>

    <!-- ==================== SUBTAB B: SELF-OPERATED UPSTREAM ACCOUNTS ==================== -->
    <div v-else class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div>
            <h2 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.selfOperated.accounts.title') }}
            </h2>
            <p class="mt-1 text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.description') }}
            </p>
          </div>
          <UButton
            color="primary"
            icon="i-lucide-plus"
            class="w-full shrink-0 justify-center sm:w-auto"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.accounts.createButton')"
            data-testid="open-create-self-operated-account-btn"
            @click="openCreateAccountDialog"
          />
        </div>

        <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
          <SearchInput
            v-model="accountsQuery.search"
            class="min-w-0 flex-1"
            :placeholder="t('subsiteAdmin.selfOperated.accounts.searchPlaceholder')"
            data-testid="self-operated-accounts-search"
            @update:model-value="handleAccountsSearch"
          />
          <div class="grid grid-cols-2 gap-2 sm:contents">
            <div class="w-full sm:w-40">
              <Select
                v-model="accountsQuery.platform"
                :options="platformFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
            <div class="w-full sm:w-40">
              <Select
                v-model="accountsQuery.type"
                :options="accountTypeFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
            <div class="col-span-2 w-full sm:col-span-1 sm:w-36">
              <Select
                v-model="accountsQuery.status"
                :options="statusFilterOptions"
                :searchable="false"
                @update:model-value="handleAccountsFilter"
              />
            </div>
          </div>
        </div>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="accountColumns"
          :data="accounts"
          :loading="accountsLoading"
          row-key="id"
        >
          <template #cell-name="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="font-medium text-highlighted wrap-anywhere">{{ row.name }}</div>
              <p v-if="row.notes" class="mt-0.5 text-xs text-muted">{{ row.notes }}</p>
              <p v-if="row.error_message" class="mt-0.5 text-xs text-error">{{ row.error_message }}</p>
            </div>
          </template>

          <template #cell-platform_type="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
              <UBadge color="neutral" variant="outline" size="xs">
                {{ accountTypeLabel(row.type) }}
              </UBadge>
            </div>
          </template>

          <template #cell-concurrency="{ row }">
            <span class="text-xs tabular-nums text-highlighted">
              {{ row.concurrency ?? 0 }} / P{{ row.priority ?? 0 }}
            </span>
          </template>

          <template #cell-groups="{ row }">
            <span class="text-xs tabular-nums text-muted">
              {{ Array.isArray(row.group_ids) ? row.group_ids.length : 0 }}
            </span>
          </template>

          <template #cell-status="{ row }">
            <div class="flex items-center gap-2">
              <USwitch
                :model-value="row.status === 'active'"
                size="sm"
                :disabled="readOnly"
                :data-testid="`toggle-self-operated-account-status-${row.id}`"
                @update:model-value="(val: boolean) => handleToggleAccountStatus(row, val)"
              />
              <span class="text-xs text-muted">
                {{ row.status === 'active' ? t('subsiteAdmin.selfOperated.accounts.statusActive') : t('subsiteAdmin.selfOperated.accounts.statusDisabled') }}
              </span>
            </div>
          </template>

          <template #cell-schedulable="{ row }">
            <div class="flex items-center gap-2">
              <USwitch
                :model-value="Boolean(row.schedulable)"
                size="sm"
                :disabled="readOnly"
                :data-testid="`toggle-self-operated-account-schedulable-${row.id}`"
                @update:model-value="(val: boolean) => handleToggleAccountSchedulable(row, val)"
              />
              <span class="text-xs text-muted">
                {{ row.schedulable ? t('subsiteAdmin.selfOperated.accounts.schedulableOn') : t('subsiteAdmin.selfOperated.accounts.schedulableOff') }}
              </span>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <AdminRowAction
                :label="t('common.edit')"
                icon="edit"
                tone="primary"
                :disabled="readOnly"
                :data-testid="`edit-self-operated-account-${row.id}`"
                @click="openEditAccountDialog(row)"
              />
              <AdminRowAction
                :label="t('common.delete')"
                icon="trash"
                tone="danger"
                :disabled="readOnly"
                :data-testid="`delete-self-operated-account-${row.id}`"
                @click="pendingDeleteAccount = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-lucide-server" :title="t('subsiteAdmin.selfOperated.accounts.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="accountsTotal > 0"
        :page="accountsQuery.page"
        :total="accountsTotal"
        :page-size="accountsQuery.page_size"
        @update:page="handleAccountsPageChange"
        @update:pageSize="handleAccountsPageSizeChange"
      />
    </div>

    <!-- ==================== DIALOG: CREATE / EDIT SELF-OPERATED GROUP ==================== -->
    <BaseDialog
      :show="groupDialogOpen"
      width="normal"
      :title="editingGroup ? t('subsiteAdmin.selfOperated.groups.editTitle') : t('subsiteAdmin.selfOperated.groups.createTitle')"
      @close="groupDialogOpen = false"
    >
      <form id="self-operated-group-form" class="space-y-4" @submit.prevent="handleSaveGroup">
        <UFormField :label="t('subsiteAdmin.selfOperated.groups.nameLabel')" required>
          <UInput
            v-model.trim="groupForm.name"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.selfOperated.groups.namePlaceholder')"
            data-testid="self-operated-group-name-input"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.platformLabel')" required>
            <Select
              v-model="groupForm.platform"
              :options="concretePlatformSelectOptions"
              :disabled="Boolean(editingGroup)"
              data-testid="self-operated-group-platform-select"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.rateLabel')" required>
            <UInput
              v-model.number="groupForm.rate_multiplier"
              type="number"
              min="0.01"
              step="any"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.groups.ratePlaceholder')"
              data-testid="self-operated-group-rate-input"
            />
          </UFormField>
        </div>

        <UFormField :label="t('subsiteAdmin.selfOperated.groups.fundingModeLabel')" required>
          <Select
            v-model="groupForm.self_operated_funding_mode"
            :options="fundingModeSelectOptions"
            :searchable="false"
            data-testid="self-operated-group-mode-select"
          />
          <p class="mt-1.5 text-xs text-muted">
            {{
              groupForm.self_operated_funding_mode === 'bonus_only'
                ? t('subsiteAdmin.selfOperated.groups.fundingModeHints.bonus_only')
                : t('subsiteAdmin.selfOperated.groups.fundingModeHints.balance_only')
            }}
          </p>
        </UFormField>

        <UFormField :label="t('subsiteAdmin.selfOperated.groups.descriptionLabel')">
          <UTextarea
            v-model.trim="groupForm.description"
            :rows="2"
            class="w-full"
            maxlength="300"
            :placeholder="t('subsiteAdmin.selfOperated.groups.descriptionPlaceholder')"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.dailyLimitLabel')">
            <UInput v-model="groupForm.daily_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.weeklyLimitLabel')">
            <UInput v-model="groupForm.weekly_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.groups.monthlyLimitLabel')">
            <UInput v-model="groupForm.monthly_limit_usd" type="number" min="0" step="any" class="w-full" placeholder="—" />
          </UFormField>
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="groupDialogOpen = false" />
          <UButton
            type="submit"
            form="self-operated-group-form"
            color="primary"
            :loading="savingGroup"
            :label="t('common.save')"
            data-testid="self-operated-group-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- ==================== DIALOG: BIND ACCOUNTS TO GROUP ==================== -->
    <BaseDialog
      :show="Boolean(bindingGroup)"
      width="normal"
      :title="bindingGroup ? t('subsiteAdmin.selfOperated.groups.bindAccountsTitle', { name: bindingGroup.name }) : ''"
      @close="bindingGroup = null"
    >
      <div v-if="bindingGroup" class="space-y-4">
        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :description="t('subsiteAdmin.selfOperated.groups.bindAccountsHint', { platform: bindingGroup.platform })"
        />
        <div v-if="bindingAccountsLoading" class="flex justify-center py-6">
          <LoadingSpinner />
        </div>
        <div v-else-if="bindableAccounts.length === 0" class="py-6 text-center text-sm text-muted">
          {{ t('subsiteAdmin.selfOperated.groups.bindAccountsEmpty') }}
        </div>
        <div v-else class="max-h-72 space-y-2 overflow-y-auto pr-1">
          <label
            v-for="acc in bindableAccounts"
            :key="acc.id"
            class="flex cursor-pointer items-center justify-between gap-3 rounded-xl border border-default px-3.5 py-2.5 transition hover:border-primary/50"
          >
            <div class="flex min-w-0 items-center gap-2.5">
              <UCheckbox
                :model-value="selectedBindAccountIds.includes(acc.id)"
                :data-testid="`bind-account-checkbox-${acc.id}`"
                @update:model-value="(checked: boolean | 'indeterminate') => toggleBindAccountSelection(acc.id, Boolean(checked))"
              />
              <div class="min-w-0">
                <p class="truncate text-sm font-medium text-highlighted">{{ acc.name }}</p>
                <p class="text-xs text-muted">{{ accountTypeLabel(acc.type) }} · #{{ acc.id }}</p>
              </div>
            </div>
            <UBadge :color="acc.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="xs">
              {{ acc.status === 'active' ? t('subsiteAdmin.selfOperated.accounts.statusActive') : t('subsiteAdmin.selfOperated.accounts.statusDisabled') }}
            </UBadge>
          </label>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="bindingGroup = null" />
          <UButton
            color="primary"
            :loading="savingBindings"
            :label="t('common.save')"
            data-testid="self-operated-bind-accounts-save-btn"
            @click="handleSaveAccountBindings"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- ==================== DIALOG: CREATE / EDIT UPSTREAM ACCOUNT ==================== -->
    <BaseDialog
      :show="accountDialogOpen"
      width="normal"
      :title="editingAccount ? t('subsiteAdmin.selfOperated.accounts.editTitle') : t('subsiteAdmin.selfOperated.accounts.createTitle')"
      @close="accountDialogOpen = false"
    >
      <form id="self-operated-account-form" class="space-y-4" @submit.prevent="handleSaveAccount">
        <UFormField :label="t('subsiteAdmin.selfOperated.accounts.nameLabel')" required>
          <UInput
            v-model.trim="accountForm.name"
            class="w-full"
            maxlength="80"
            :placeholder="t('subsiteAdmin.selfOperated.accounts.namePlaceholder')"
            data-testid="self-operated-account-name-input"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.platformLabel')" required>
            <Select
              v-model="accountForm.platform"
              :options="concretePlatformSelectOptions"
              :disabled="Boolean(editingAccount)"
              data-testid="self-operated-account-platform-select"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.typeLabel')" required>
            <Select
              v-model="accountForm.type"
              :options="accountTypeSelectOptions"
              :searchable="false"
              data-testid="self-operated-account-type-select"
            />
          </UFormField>
        </div>

        <div class="space-y-3 rounded-xl border border-default bg-muted/20 p-3.5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('subsiteAdmin.selfOperated.accounts.credentialsTitle') }}
            </h4>
          </div>
          <p v-if="editingAccount" class="text-xs text-muted">
            {{ t('subsiteAdmin.selfOperated.accounts.credentialsKeepHint') }}
          </p>
          <p v-if="editingAccount" class="text-xs text-warning">
            {{ t('subsiteAdmin.selfOperated.accounts.credentialsOriginWipeHint') }}
          </p>

          <UFormField
            v-if="accountForm.type === 'apikey' || accountForm.type === 'upstream'"
            :label="t('subsiteAdmin.selfOperated.accounts.apiKeyLabel')"
            :required="!editingAccount && accountForm.type === 'apikey'"
          >
            <UInput
              v-model="accountForm.apiKey"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :placeholder="editingAccount ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.selfOperated.accounts.apiKeyPlaceholder')"
              data-testid="self-operated-account-apikey-input"
            />
          </UFormField>

          <UFormField
            v-else
            :label="t('subsiteAdmin.selfOperated.accounts.tokenLabel')"
            :required="!editingAccount"
          >
            <UInput
              v-model="accountForm.token"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :placeholder="editingAccount ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.selfOperated.accounts.tokenPlaceholder')"
              data-testid="self-operated-account-token-input"
            />
          </UFormField>

          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.baseUrlLabel')">
            <UInput
              v-model.trim="accountForm.baseUrl"
              class="w-full"
              :placeholder="t('subsiteAdmin.selfOperated.accounts.baseUrlPlaceholder')"
              data-testid="self-operated-account-baseurl-input"
            />
          </UFormField>

          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.credentialsJsonLabel')">
            <UTextarea
              v-model.trim="accountForm.extraCredsJson"
              :rows="2"
              class="w-full font-mono text-xs"
              :placeholder="t('subsiteAdmin.selfOperated.accounts.credentialsJsonPlaceholder')"
            />
          </UFormField>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.concurrencyLabel')">
            <UInput v-model.number="accountForm.concurrency" type="number" min="1" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.priorityLabel')">
            <UInput v-model.number="accountForm.priority" type="number" step="1" class="w-full" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.accounts.rateLabel')">
            <UInput v-model.number="accountForm.rate_multiplier" type="number" min="0.01" step="any" class="w-full" />
          </UFormField>
        </div>

        <UFormField :label="t('subsiteAdmin.selfOperated.accounts.notesLabel')">
          <UInput v-model.trim="accountForm.notes" class="w-full" maxlength="300" />
        </UFormField>

        <UFormField
          v-if="editingAccount"
          :label="t('subsiteAdmin.selfOperated.accounts.schedulableLabel')"
          class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-3.5 py-2.5"
        >
          <USwitch v-model="accountForm.schedulable" />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="accountDialogOpen = false" />
          <UButton
            type="submit"
            form="self-operated-account-form"
            color="primary"
            :loading="savingAccount"
            :label="t('common.save')"
            data-testid="self-operated-account-save-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Confirmations -->
    <ConfirmDialog
      :show="Boolean(pendingModeSwitch)"
      :title="t('subsiteAdmin.selfOperated.groups.switchModeConfirmTitle')"
      :message="pendingModeSwitch ? t('subsiteAdmin.selfOperated.groups.switchModeConfirmMessage', {
        name: pendingModeSwitch.group.name,
        mode: fundingModeLabel(pendingModeSwitch.nextMode),
      }) : ''"
      :confirm-text="t('common.confirm')"
      :cancel-text="t('common.cancel')"
      @cancel="pendingModeSwitch = null"
      @confirm="confirmSwitchFundingMode"
    />

    <ConfirmDialog
      :show="Boolean(pendingDeleteGroup)"
      :title="t('common.delete')"
      :message="pendingDeleteGroup ? t('subsiteAdmin.selfOperated.groups.deleteConfirm', { name: pendingDeleteGroup.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteGroup = null"
      @confirm="confirmDeleteGroup"
    />

    <ConfirmDialog
      :show="Boolean(pendingDeleteAccount)"
      :title="t('common.delete')"
      :message="pendingDeleteAccount ? t('subsiteAdmin.selfOperated.accounts.deleteConfirm', { name: pendingDeleteAccount.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteAccount = null"
      @confirm="confirmDeleteAccount"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteRate, toGroupPlatform } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteSelfOperatedAccount,
  type SubsiteSelfOperatedAccountType,
  type SubsiteSelfOperatedFundingMode,
  type SubsiteSelfOperatedGroup,
} from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})

const { t } = useI18n()
const appStore = useAppStore()

const activeSubtab = ref<'groups' | 'accounts'>('groups')
const groupsLoaded = ref(false)
const accountsLoaded = ref(false)
const groupsLoading = ref(false)
const accountsLoading = ref(false)
const savingGroup = ref(false)
const savingAccount = ref(false)
const bindingAccountsLoading = ref(false)
const savingBindings = ref(false)

const groups = ref<SubsiteSelfOperatedGroup[]>([])
const groupsTotal = ref(0)
const accounts = ref<SubsiteSelfOperatedAccount[]>([])
const accountsTotal = ref(0)

const groupsQuery = reactive({
  page: 1,
  page_size: 20,
  platform: '',
  status: '',
  search: '',
})
const accountsQuery = reactive({
  page: 1,
  page_size: 20,
  platform: '',
  type: '',
  status: '',
  search: '',
})

let groupsSearchTimer: ReturnType<typeof setTimeout> | null = null
let accountsSearchTimer: ReturnType<typeof setTimeout> | null = null

const groupDialogOpen = ref(false)
const editingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const groupForm = reactive({
  name: '',
  description: '',
  platform: 'anthropic',
  rate_multiplier: 1,
  is_exclusive: false,
  self_operated_funding_mode: 'bonus_only' as SubsiteSelfOperatedFundingMode,
  daily_limit_usd: '',
  weekly_limit_usd: '',
  monthly_limit_usd: '',
})

const pendingModeSwitch = ref<{
  group: SubsiteSelfOperatedGroup
  nextMode: SubsiteSelfOperatedFundingMode
} | null>(null)
const pendingDeleteGroup = ref<SubsiteSelfOperatedGroup | null>(null)

const bindingGroup = ref<SubsiteSelfOperatedGroup | null>(null)
const bindableAccounts = ref<SubsiteSelfOperatedAccount[]>([])
const selectedBindAccountIds = ref<number[]>([])

const accountDialogOpen = ref(false)
const editingAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const pendingDeleteAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const accountForm = reactive({
  name: '',
  platform: 'anthropic',
  type: 'apikey' as SubsiteSelfOperatedAccountType | string,
  apiKey: '',
  token: '',
  baseUrl: '',
  extraCredsJson: '',
  concurrency: 10,
  priority: 50,
  rate_multiplier: 1,
  notes: '',
  schedulable: true,
})

const ACCOUNT_TYPES: SubsiteSelfOperatedAccountType[] = [
  'apikey',
  'upstream',
  'oauth',
  'setup-token',
  'cloudflare',
  'bedrock',
  'service_account',
]

const concretePlatformSelectOptions = computed(() =>
  CONCRETE_PLATFORM_OPTIONS.map((opt) => ({ value: opt.value, label: opt.label }))
)
const platformFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.groups.platformAll') },
  ...concretePlatformSelectOptions.value,
])
const statusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.groups.statusAll') },
  { value: 'active', label: t('subsiteAdmin.selfOperated.groups.statusActive') },
  { value: 'disabled', label: t('subsiteAdmin.selfOperated.groups.statusDisabled') },
])
const accountTypeSelectOptions = computed(() =>
  ACCOUNT_TYPES.map((typeKey) => ({
    value: typeKey,
    label: accountTypeLabel(typeKey),
  }))
)
const accountTypeFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.accounts.typeAll') },
  ...accountTypeSelectOptions.value,
])
const fundingModeSelectOptions = computed(() => [
  { value: 'bonus_only', label: t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only') },
  { value: 'balance_only', label: t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only') },
])

const groupColumns = computed<Column[]>(() => [
  { key: 'name', label: t('subsiteAdmin.selfOperated.groups.columns.name') },
  { key: 'platform', label: t('subsiteAdmin.selfOperated.groups.columns.platform') },
  { key: 'funding_mode', label: t('subsiteAdmin.selfOperated.groups.columns.fundingMode') },
  { key: 'rate_multiplier', label: t('subsiteAdmin.selfOperated.groups.columns.rate') },
  { key: 'accounts', label: t('subsiteAdmin.selfOperated.groups.columns.accounts') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.groups.columns.status') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.groups.columns.actions'), class: 'text-right' },
])

const accountColumns = computed<Column[]>(() => [
  { key: 'name', label: t('subsiteAdmin.selfOperated.accounts.columns.name') },
  { key: 'platform_type', label: t('subsiteAdmin.selfOperated.accounts.columns.platformType') },
  { key: 'concurrency', label: t('subsiteAdmin.selfOperated.accounts.columns.concurrencyPriority') },
  { key: 'groups', label: t('subsiteAdmin.selfOperated.accounts.columns.groups') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.accounts.columns.status') },
  { key: 'schedulable', label: t('subsiteAdmin.selfOperated.accounts.columns.schedulable') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.accounts.columns.actions'), class: 'text-right' },
])

function fundingModeLabel(mode: string): string {
  return mode === 'balance_only'
    ? t('subsiteAdmin.selfOperated.groups.fundingModes.balance_only')
    : t('subsiteAdmin.selfOperated.groups.fundingModes.bonus_only')
}

function accountTypeLabel(typeKey: string): string {
  const key = `subsiteAdmin.selfOperated.accounts.types.${typeKey}`
  const translated = t(key)
  return translated === key ? typeKey : translated
}

async function loadGroups() {
  groupsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedGroups({
      page: groupsQuery.page,
      page_size: groupsQuery.page_size,
      platform: groupsQuery.platform || undefined,
      status: groupsQuery.status || undefined,
      search: groupsQuery.search.trim() || undefined,
    })
    groups.value = res.items ?? []
    groupsTotal.value = res.total ?? 0
    groupsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    groupsLoading.value = false
  }
}

async function loadAccounts() {
  accountsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedAccounts({
      page: accountsQuery.page,
      page_size: accountsQuery.page_size,
      platform: accountsQuery.platform || undefined,
      type: accountsQuery.type || undefined,
      status: accountsQuery.status || undefined,
      search: accountsQuery.search.trim() || undefined,
    })
    accounts.value = res.items ?? []
    accountsTotal.value = res.total ?? 0
    accountsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    accountsLoading.value = false
  }
}

async function switchSubtab(next: 'groups' | 'accounts') {
  activeSubtab.value = next
  if (next === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (next === 'accounts' && !accountsLoaded.value) await loadAccounts()
}

async function ensureLoaded() {
  if (activeSubtab.value === 'groups' && !groupsLoaded.value) await loadGroups()
  else if (activeSubtab.value === 'accounts' && !accountsLoaded.value) await loadAccounts()
}

async function refresh() {
  if (activeSubtab.value === 'groups') await loadGroups()
  else await loadAccounts()
}

function handleGroupsFilter() {
  groupsQuery.page = 1
  void loadGroups()
}

function handleGroupsSearch() {
  if (groupsSearchTimer) clearTimeout(groupsSearchTimer)
  groupsSearchTimer = setTimeout(() => {
    groupsQuery.page = 1
    void loadGroups()
  }, 250)
}

function handleGroupsPageChange(page: number) {
  groupsQuery.page = page
  void loadGroups()
}

function handleGroupsPageSizeChange(pageSize: number) {
  groupsQuery.page_size = pageSize
  groupsQuery.page = 1
  void loadGroups()
}

function handleAccountsFilter() {
  accountsQuery.page = 1
  void loadAccounts()
}

function handleAccountsSearch() {
  if (accountsSearchTimer) clearTimeout(accountsSearchTimer)
  accountsSearchTimer = setTimeout(() => {
    accountsQuery.page = 1
    void loadAccounts()
  }, 250)
}

function handleAccountsPageChange(page: number) {
  accountsQuery.page = page
  void loadAccounts()
}

function handleAccountsPageSizeChange(pageSize: number) {
  accountsQuery.page_size = pageSize
  accountsQuery.page = 1
  void loadAccounts()
}

function parseOptionalLimit(val: string | number): number | null {
  if (val === '' || val === null || val === undefined) return null
  const num = Number(val)
  return Number.isFinite(num) && num > 0 ? num : null
}

function openCreateGroupDialog() {
  editingGroup.value = null
  groupForm.name = ''
  groupForm.description = ''
  groupForm.platform = 'anthropic'
  groupForm.rate_multiplier = 1
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = 'bonus_only'
  groupForm.daily_limit_usd = ''
  groupForm.weekly_limit_usd = ''
  groupForm.monthly_limit_usd = ''
  groupDialogOpen.value = true
}

function openEditGroupDialog(group: SubsiteSelfOperatedGroup) {
  editingGroup.value = group
  groupForm.name = group.name
  groupForm.description = group.description || ''
  groupForm.platform = group.platform
  groupForm.rate_multiplier = group.rate_multiplier
  groupForm.is_exclusive = false
  groupForm.self_operated_funding_mode = group.self_operated_funding_mode || 'bonus_only'
  groupForm.daily_limit_usd = group.daily_limit_usd != null ? String(group.daily_limit_usd) : ''
  groupForm.weekly_limit_usd = group.weekly_limit_usd != null ? String(group.weekly_limit_usd) : ''
  groupForm.monthly_limit_usd = group.monthly_limit_usd != null ? String(group.monthly_limit_usd) : ''
  groupDialogOpen.value = true
}

async function handleSaveGroup() {
  if (props.readOnly) return
  if (!groupForm.name.trim() || !groupForm.platform || !Number.isFinite(groupForm.rate_multiplier) || groupForm.rate_multiplier <= 0) {
    appStore.showError(t('subsiteAdmin.selfOperated.groups.invalidInput'))
    return
  }

  savingGroup.value = true
  try {
    if (editingGroup.value) {
      await subsiteAdminAPI.updateSelfOperatedGroup(editingGroup.value.id, {
        name: groupForm.name.trim(),
        description: groupForm.description.trim() || null,
        rate_multiplier: groupForm.rate_multiplier,
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.saveSuccess'))
    } else {
      await subsiteAdminAPI.createSelfOperatedGroup({
        name: groupForm.name.trim(),
        description: groupForm.description.trim() || null,
        platform: groupForm.platform,
        rate_multiplier: groupForm.rate_multiplier,
        is_exclusive: groupForm.is_exclusive,
        self_operated_funding_mode: groupForm.self_operated_funding_mode,
        daily_limit_usd: parseOptionalLimit(groupForm.daily_limit_usd),
        weekly_limit_usd: parseOptionalLimit(groupForm.weekly_limit_usd),
        monthly_limit_usd: parseOptionalLimit(groupForm.monthly_limit_usd),
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.createSuccess'))
    }
    groupDialogOpen.value = false
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingGroup.value = false
  }
}

async function handleToggleGroupStatus(group: SubsiteSelfOperatedGroup, nextActive: boolean) {
  if (props.readOnly) return
  const nextStatus = nextActive ? 'active' : 'disabled'
  try {
    await subsiteAdminAPI.toggleSelfOperatedGroupStatus(group.id, nextStatus)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.statusUpdated'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function requestSwitchFundingMode(group: SubsiteSelfOperatedGroup) {
  const nextMode: SubsiteSelfOperatedFundingMode =
    group.self_operated_funding_mode === 'bonus_only' ? 'balance_only' : 'bonus_only'
  pendingModeSwitch.value = { group, nextMode }
}

async function confirmSwitchFundingMode() {
  if (!pendingModeSwitch.value || props.readOnly) return
  const { group, nextMode } = pendingModeSwitch.value
  pendingModeSwitch.value = null
  try {
    await subsiteAdminAPI.switchSelfOperatedGroupFundingMode(group.id, nextMode)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.switchModeSuccess'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function confirmDeleteGroup() {
  if (!pendingDeleteGroup.value || props.readOnly) return
  const target = pendingDeleteGroup.value
  pendingDeleteGroup.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedGroup(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.deleteSuccess'))
    await loadGroups()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function openBindAccountsDialog(group: SubsiteSelfOperatedGroup) {
  bindingGroup.value = group
  bindableAccounts.value = []
  selectedBindAccountIds.value = []
  bindingAccountsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedAccounts({
      page: 1,
      page_size: 100,
      platform: group.platform,
    })
    const items = res.items ?? []
    bindableAccounts.value = items
    selectedBindAccountIds.value = items
      .filter((acc) => Array.isArray(acc.group_ids) && acc.group_ids.includes(group.id))
      .map((acc) => acc.id)
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    bindingAccountsLoading.value = false
  }
}

function toggleBindAccountSelection(accountId: number, checked: boolean) {
  const next = new Set(selectedBindAccountIds.value)
  if (checked) next.add(accountId)
  else next.delete(accountId)
  selectedBindAccountIds.value = [...next]
}

async function handleSaveAccountBindings() {
  if (!bindingGroup.value || props.readOnly) return
  savingBindings.value = true
  try {
    await subsiteAdminAPI.bindSelfOperatedGroupAccounts(bindingGroup.value.id, selectedBindAccountIds.value)
    bindingGroup.value = null
    appStore.showSuccess(t('subsiteAdmin.selfOperated.groups.bindAccountsSaved'))
    await Promise.all([loadGroups(), accountsLoaded.value ? loadAccounts() : Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingBindings.value = false
  }
}

function openCreateAccountDialog() {
  editingAccount.value = null
  accountForm.name = ''
  accountForm.platform = 'anthropic'
  accountForm.type = 'apikey'
  accountForm.apiKey = ''
  accountForm.token = ''
  accountForm.baseUrl = ''
  accountForm.extraCredsJson = ''
  accountForm.concurrency = 10
  accountForm.priority = 50
  accountForm.rate_multiplier = 1
  accountForm.notes = ''
  accountForm.schedulable = true
  accountDialogOpen.value = true
}

const initialEditBaseUrl = ref('')

function openEditAccountDialog(account: SubsiteSelfOperatedAccount) {
  editingAccount.value = account
  accountForm.name = account.name
  accountForm.platform = account.platform
  accountForm.type = account.type || 'apikey'
  accountForm.apiKey = ''
  accountForm.token = ''
  accountForm.baseUrl = typeof account.credentials?.base_url === 'string' ? account.credentials.base_url : ''
  initialEditBaseUrl.value = accountForm.baseUrl.trim()
  accountForm.extraCredsJson = ''
  accountForm.concurrency = account.concurrency ?? 10
  accountForm.priority = account.priority ?? 50
  accountForm.rate_multiplier = account.rate_multiplier ?? 1
  accountForm.notes = account.notes || ''
  accountForm.schedulable = Boolean(account.schedulable)
  accountDialogOpen.value = true
}

function buildCredentialsPayload(): Record<string, unknown> | null {
  const creds: Record<string, unknown> = {}
  const hasExtraJson = Boolean(accountForm.extraCredsJson.trim())
  const hasApiKey = Boolean(accountForm.apiKey.trim())
  const hasToken = Boolean(accountForm.token.trim())
  const trimmedBaseUrl = accountForm.baseUrl.trim()
  const baseUrlChanged = !editingAccount.value || trimmedBaseUrl !== initialEditBaseUrl.value

  if (hasExtraJson) {
    try {
      const parsed = JSON.parse(accountForm.extraCredsJson.trim()) as unknown
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidCredentialsJson'))
        return null
      }
      Object.assign(creds, parsed as Record<string, unknown>)
    } catch {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidCredentialsJson'))
      return null
    }
  }
  if (hasApiKey) creds.api_key = accountForm.apiKey.trim()
  if (hasToken) creds.access_token = accountForm.token.trim()
  // On metadata-only edits, omit unchanged base_url so accounts with extra origin keys (e.g. api_base_urls)
  // do not falsely trigger credential-origin-change validation.
  if (trimmedBaseUrl && (baseUrlChanged || hasExtraJson || hasApiKey || hasToken)) {
    creds.base_url = trimmedBaseUrl
  }
  return creds
}

async function handleSaveAccount() {
  if (props.readOnly) return
  if (!accountForm.name.trim() || !accountForm.platform || !accountForm.type) {
    appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidInput'))
    return
  }

  const creds = buildCredentialsPayload()
  if (creds === null) return

  if (!editingAccount.value && Object.keys(creds).length === 0) {
    appStore.showError(t('subsiteAdmin.selfOperated.accounts.invalidInput'))
    return
  }

  savingAccount.value = true
  try {
    if (editingAccount.value) {
      await subsiteAdminAPI.updateSelfOperatedAccount(editingAccount.value.id, {
        name: accountForm.name.trim(),
        type: accountForm.type,
        ...(Object.keys(creds).length > 0 ? { credentials: creds } : {}),
        concurrency: accountForm.concurrency,
        priority: accountForm.priority,
        rate_multiplier: accountForm.rate_multiplier,
        notes: accountForm.notes.trim() || null,
        schedulable: accountForm.schedulable,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.saveSuccess'))
    } else {
      await subsiteAdminAPI.createSelfOperatedAccount({
        name: accountForm.name.trim(),
        platform: accountForm.platform,
        type: accountForm.type,
        credentials: creds,
        concurrency: accountForm.concurrency,
        priority: accountForm.priority,
        rate_multiplier: accountForm.rate_multiplier,
        notes: accountForm.notes.trim() || null,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.createSuccess'))
    }
    accountDialogOpen.value = false
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingAccount.value = false
  }
}

async function handleToggleAccountStatus(account: SubsiteSelfOperatedAccount, nextActive: boolean) {
  if (props.readOnly) return
  try {
    await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      status: nextActive ? 'active' : 'disabled',
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function handleToggleAccountSchedulable(account: SubsiteSelfOperatedAccount, nextSchedulable: boolean) {
  if (props.readOnly) return
  try {
    await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      schedulable: nextSchedulable,
    })
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function confirmDeleteAccount() {
  if (!pendingDeleteAccount.value || props.readOnly) return
  const target = pendingDeleteAccount.value
  pendingDeleteAccount.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedAccount(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.deleteSuccess'))
    await Promise.all([loadAccounts(), groupsLoaded.value ? loadGroups() : Promise.resolve()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

onUnmounted(() => {
  if (groupsSearchTimer) {
    clearTimeout(groupsSearchTimer)
    groupsSearchTimer = null
  }
  if (accountsSearchTimer) {
    clearTimeout(accountsSearchTimer)
    accountsSearchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
})
</script>

<template>
  <div ref="rootEl" class="account-table-filters">
    <!-- In the console frame this row goes to the toolbar under the navbar (left: search and
         filters, right: actions); when embedded inside a sub-panel, render inline without teleporting. -->
    <div v-if="embedded" class="account-filter-toolbar">
      <div class="account-filter-search-row">
        <SearchInput
          :model-value="searchQuery"
          :placeholder="t('admin.accounts.searchAccounts')"
          class="account-filter-search"
          @update:model-value="$emit('update:searchQuery', $event)"
          @submit="$emit('search', $event)"
        />
        <div class="account-filter-inline">
          <Select
            :model-value="filters.platform"
            :options="pOpts"
            :aria-label="t('admin.accounts.columns.platform')"
            @update:model-value="updatePlatform"
            @change="$emit('change')"
          />
        </div>
        <div class="account-filter-inline">
          <Select
            :model-value="filters.status"
            :options="sOpts"
            :aria-label="t('admin.accounts.columns.status')"
            @update:model-value="updateStatus"
            @change="$emit('change')"
          />
        </div>
        <UButton
          color="neutral"
          :variant="filtersExpanded || hiddenFilterCount > 0 ? 'soft' : 'outline'"
          icon="i-lucide-list-filter"
          :trailing-icon="filtersExpanded ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          class="account-filter-toggle"
          :aria-expanded="filtersExpanded"
          aria-controls="account-advanced-filters"
          :aria-label="`${filtersExpanded ? t('common.collapse') : t('common.expand')} ${t('common.filter')}`"
          @click="filtersExpanded = !filtersExpanded"
        >
          <span class="hidden sm:inline">{{ t('common.filter') }}</span>
          <UBadge v-if="hiddenFilterCount" color="neutral" variant="outline" size="sm" class="tabular-nums">
            {{ hiddenFilterCount }}
          </UBadge>
        </UButton>
      </div>
      <div v-if="$slots.actions" class="account-filter-actions">
        <slot name="actions"></slot>
      </div>
    </div>
    <PageToolbar v-else>
      <template #left>
      <div class="account-filter-search-row">
        <SearchInput
          :model-value="searchQuery"
          :placeholder="t('admin.accounts.searchAccounts')"
          class="account-filter-search"
          @update:model-value="$emit('update:searchQuery', $event)"
          @submit="$emit('search', $event)"
        />
        <!-- The two most used filters stay in the toolbar row, like the template's status select. -->
        <div class="account-filter-inline">
          <Select
            :model-value="filters.platform"
            :options="pOpts"
            :aria-label="t('admin.accounts.columns.platform')"
            @update:model-value="updatePlatform"
            @change="$emit('change')"
          />
        </div>
        <div class="account-filter-inline">
          <Select
            :model-value="filters.status"
            :options="sOpts"
            :aria-label="t('admin.accounts.columns.status')"
            @update:model-value="updateStatus"
            @change="$emit('change')"
          />
        </div>
        <UButton
          color="neutral"
          :variant="filtersExpanded || hiddenFilterCount > 0 ? 'soft' : 'outline'"
          icon="i-lucide-list-filter"
          :trailing-icon="filtersExpanded ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          class="account-filter-toggle"
          :aria-expanded="filtersExpanded"
          aria-controls="account-advanced-filters"
          :aria-label="`${filtersExpanded ? t('common.collapse') : t('common.expand')} ${t('common.filter')}`"
          @click="filtersExpanded = !filtersExpanded"
        >
          <span class="hidden sm:inline">{{ t('common.filter') }}</span>
          <UBadge v-if="hiddenFilterCount" color="neutral" variant="outline" size="sm" class="tabular-nums">
            {{ hiddenFilterCount }}
          </UBadge>
        </UButton>
      </div>
      </template>
      <template v-if="$slots.actions" #right>
        <div class="account-filter-actions">
          <slot name="actions"></slot>
        </div>
      </template>
    </PageToolbar>

    <div
      v-show="filtersExpanded"
      id="account-advanced-filters"
      class="account-filter-panel"
      role="group"
      :aria-label="t('common.filter')"
    >
      <Select
        :model-value="filters.type"
        :options="tOpts"
        :aria-label="t('admin.accounts.columns.type')"
        @update:model-value="updateType"
        @change="$emit('change')"
      />
      <Select
        v-if="!hidePrivacyMode"
        :model-value="filters.privacy_mode"
        :options="privacyOpts"
        :aria-label="t('admin.accounts.setPrivacy')"
        @update:model-value="updatePrivacyMode"
        @change="$emit('change')"
      />
      <Select
        :model-value="filters.group"
        :options="gOpts"
        :aria-label="t('admin.accounts.columns.groups')"
        @update:model-value="updateGroup"
        @change="$emit('change')"
      />
      <UButton
        :color="Boolean(filters.has_upstream_balance) ? 'primary' : 'neutral'"
        :variant="Boolean(filters.has_upstream_balance) ? 'soft' : 'outline'"
        icon="i-lucide-wallet"
        class="justify-start"
        :title="t('admin.accounts.hasUpstreamBalanceOnlyHint')"
        :aria-pressed="Boolean(filters.has_upstream_balance)"
        data-test="account-has-upstream-balance-toggle"
        @click="toggleHasUpstreamBalance"
      >
        <span class="truncate">{{ t('admin.accounts.hasUpstreamBalanceOnly') }}</span>
      </UButton>
    </div>

    <div v-if="activeFilters.length" class="account-filter-summary" aria-live="polite">
      <div ref="filterTags" class="account-filter-tags">
        <UButton
          v-for="filter in activeFilters"
          :key="filter.key"
          color="neutral"
          variant="subtle"
          size="xs"
          trailing-icon="i-lucide-x"
          class="account-filter-tag"
          :data-filter-key="filter.key"
          :title="`${filter.label}: ${filter.valueLabel}`"
          :aria-label="`${t('common.remove')} ${filter.label}: ${filter.valueLabel}`"
          @click="clearFilter(filter.key)"
        >
          <span class="text-muted">{{ filter.label }}</span>
          <span class="account-filter-tag-value">{{ filter.valueLabel }}</span>
        </UButton>
      </div>
      <UButton
        color="neutral"
        variant="link"
        size="xs"
        class="account-filter-reset"
        data-test="reset-account-filters"
        :label="t('common.reset')"
        :aria-label="`${t('common.reset')} ${t('common.all')} ${t('common.filter')}`"
        @click="resetFilters"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import type { AdminGroup, Group } from '@/types'
import type { SelectOption } from '@/components/common/Select.vue'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'

import { UPSTREAM_DEFAULT_GROUP_KEY } from '@/utils/accountUpstreamGroup'

const MANAGED_FILTER_KEYS = ['platform', 'type', 'status', 'privacy_mode', 'group'] as const
const FILTER_KEYS = [...MANAGED_FILTER_KEYS, 'upstream_host', 'has_upstream_balance'] as const
type FilterKey = (typeof FILTER_KEYS)[number]
// Filters that live in the collapsible row (platform and status sit in the toolbar).
const PANEL_FILTER_KEYS: readonly FilterKey[] = ['type', 'privacy_mode', 'group', 'has_upstream_balance']

const props = withDefaults(defineProps<{
  searchQuery: string
  filters: Record<string, any>
  groups?: (AdminGroup | Pick<Group, 'id' | 'name' | 'platform'>)[]
  embedded?: boolean
  hidePrivacyMode?: boolean
  disabledStatusValue?: 'inactive' | 'disabled'
  accountTypeOptions?: SelectOption[]
  statusOptions?: SelectOption[]
}>(), {
  embedded: false,
  hidePrivacyMode: false,
  disabledStatusValue: 'inactive',
})

const emit = defineEmits(['update:searchQuery', 'update:filters', 'change', 'search'])
const { t } = useI18n()
const filtersExpanded = ref(false)
const rootEl = ref<HTMLElement | null>(null)
const filterTags = ref<HTMLElement | null>(null)

const pOpts = computed(() => [
  { value: '', label: t('admin.accounts.allPlatforms'), icon: 'i-lucide-layers' },
  ...CONCRETE_PLATFORM_OPTIONS
])
const tOpts = computed(() => props.accountTypeOptions ?? [
  { value: '', label: t('admin.accounts.allTypes'), icon: 'i-lucide-layers' },
  { value: 'oauth', label: t('admin.accounts.oauthType'), icon: 'i-lucide-shield-check' },
  { value: 'setup-token', label: t('admin.accounts.setupToken'), icon: 'i-lucide-ticket' },
  { value: 'apikey', label: t('admin.accounts.apiKey'), icon: 'i-lucide-key-round' },
  { value: 'bedrock', label: 'AWS Bedrock', icon: 'i-lucide-cloud' }
])
const sOpts = computed(() => props.statusOptions ?? [
  { value: '', label: t('admin.accounts.allStatus'), icon: 'i-lucide-layers' },
  { value: 'active', label: t('admin.accounts.status.active'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: props.disabledStatusValue, label: t('admin.accounts.status.inactive'), icon: 'i-lucide-circle-slash' },
  { value: 'error', label: t('admin.accounts.status.error'), icon: 'i-lucide-circle-alert', iconClass: 'text-error' },
  { value: 'rate_limited', label: t('admin.accounts.status.rateLimited'), icon: 'i-lucide-gauge', iconClass: 'text-amber-500' },
  { value: 'temp_unschedulable', label: t('admin.accounts.status.tempUnschedulable'), icon: 'i-lucide-circle-pause', iconClass: 'text-amber-500' },
  { value: 'unschedulable', label: t('admin.accounts.status.unschedulable'), icon: 'i-lucide-ban', iconClass: 'text-error' }
])
const privacyOpts = computed(() => [
  { value: '', label: t('admin.accounts.allPrivacyModes'), icon: 'i-lucide-layers' },
  { value: '__unset__', label: t('admin.accounts.privacyUnset'), icon: 'i-lucide-circle-dashed' },
  { value: 'training_off', label: 'Privacy', icon: 'i-lucide-lock', iconClass: 'text-emerald-500' },
  { value: 'training_set_cf_blocked', label: 'CF', icon: 'i-lucide-shield-alert', iconClass: 'text-amber-500' },
  { value: 'training_set_failed', label: 'Fail', icon: 'i-lucide-circle-x', iconClass: 'text-error' }
])
const gOpts = computed(() => [
  { value: '', label: t('admin.accounts.allGroups'), icon: 'i-lucide-layers' },
  { value: 'ungrouped', label: t('admin.accounts.ungroupedGroup'), icon: 'i-lucide-folder-x' },
  ...(props.groups || []).map((group) => ({ value: String(group.id), label: group.name, platformIcon: group.platform }))
])

const filterDefinitions = computed(() => ({
  platform: { label: t('admin.accounts.columns.platform'), options: pOpts.value },
  type: { label: t('admin.accounts.columns.type'), options: tOpts.value },
  status: { label: t('admin.accounts.columns.status'), options: sOpts.value },
  privacy_mode: { label: t('admin.accounts.setPrivacy'), options: privacyOpts.value },
  group: { label: t('admin.accounts.columns.groups'), options: gOpts.value },
  upstream_host: {
    label: t('admin.accounts.upstreamGrouping.filterLabel'),
    options: [
      { value: UPSTREAM_DEFAULT_GROUP_KEY, label: t('admin.accounts.upstreamGrouping.defaultHost') }
    ]
  },
  has_upstream_balance: {
    label: t('admin.accounts.hasUpstreamBalanceFilterLabel'),
    options: [
      { value: true, label: t('admin.accounts.hasUpstreamBalanceFilterValue') }
    ]
  }
}))

const activeFilters = computed<Array<{ key: FilterKey; label: string; valueLabel: string }>>(() =>
  FILTER_KEYS.flatMap((key): Array<{ key: FilterKey; label: string; valueLabel: string }> => {
    if (props.hidePrivacyMode && key === 'privacy_mode') return []
    const value = props.filters[key]
    if (key === 'has_upstream_balance') {
      if (!value) return []
      const definition = filterDefinitions.value[key]
      return [{ key, label: definition.label, valueLabel: t('admin.accounts.hasUpstreamBalanceFilterValue') }]
    }
    if (value === '' || value === null || value === undefined) return []
    const definition = filterDefinitions.value[key]
    const option = definition.options.find((item) => item.value === value)
    return [{ key, label: definition.label, valueLabel: option?.label ?? String(value) }]
  })
)

// The toggle counts the conditions hidden in its row; the toolbar selects show their own value.
const hiddenFilterCount = computed(() => activeFilters.value.filter(filter => PANEL_FILTER_KEYS.includes(filter.key)).length)

const updateFilter = (key: FilterKey, value: string | number | boolean | null) => {
  emit('update:filters', { ...props.filters, [key]: value })
}

const updatePlatform = (value: string | number | boolean | null) => updateFilter('platform', value)
const updateType = (value: string | number | boolean | null) => updateFilter('type', value)
const updateStatus = (value: string | number | boolean | null) => updateFilter('status', value)
const updatePrivacyMode = (value: string | number | boolean | null) => updateFilter('privacy_mode', value)
const updateGroup = (value: string | number | boolean | null) => updateFilter('group', value)
const toggleHasUpstreamBalance = () => {
  updateFilter('has_upstream_balance', !props.filters.has_upstream_balance)
  emit('change')
}

// The toggle is a UButton; focus the button element it renders. In the console frame the
// toolbar row is teleported out of this component, so look it up in the document.
const focusToggle = () =>
  (rootEl.value?.querySelector<HTMLElement>('.account-filter-toggle') ??
    document.querySelector<HTMLElement>('.account-filter-toggle'))?.focus()

const clearFilter = (key: FilterKey) => {
  const index = activeFilters.value.findIndex(filter => filter.key === key)
  updateFilter(key, key === 'has_upstream_balance' ? false : '')
  emit('change')
  nextTick(() => {
    const buttons = filterTags.value?.querySelectorAll<HTMLButtonElement>('button')
    const next = buttons?.[Math.min(index, buttons.length - 1)]
    if (next) next.focus()
    else focusToggle()
  })
}

const resetFilters = () => {
  const nextFilters: Record<string, any> = {
    ...props.filters,
    ...Object.fromEntries(MANAGED_FILTER_KEYS.map((key) => [key, '']))
  }
  if ('upstream_host' in props.filters) {
    nextFilters.upstream_host = ''
  }
  if ('has_upstream_balance' in props.filters) {
    nextFilters.has_upstream_balance = false
  }
  emit('update:filters', nextFilters)
  emit('change')
  nextTick(focusToggle)
}
</script>

<style scoped>
.account-table-filters {
  min-width: 0;
}

.account-filter-toolbar {
  display: flex;
  min-width: 0;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.account-filter-search-row {
  display: flex;
  min-width: 0;
  flex: 1 1 520px;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.account-filter-search {
  width: 260px;
  min-width: 0;
  flex: 0 1 260px;
}

.account-filter-inline {
  width: 148px;
  flex: 0 0 auto;
}

.account-filter-actions {
  display: flex;
  min-width: 0;
  flex: 0 1 auto;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
}

.account-filter-panel {
  display: grid;
  grid-template-columns: repeat(3, minmax(140px, 200px));
  gap: 6px;
  margin-top: 8px;
}

.account-filter-panel > * {
  min-width: 0;
  width: 100%;
}

.account-filter-summary {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
  margin-top: 8px;
}

.account-filter-tags {
  display: flex;
  min-width: 0;
  flex: 0 1 auto;
  flex-wrap: wrap;
  gap: 6px;
}

.account-filter-tag-value {
  max-width: 160px;
  overflow: hidden;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (max-width: 767px) {
  .account-filter-search-row {
    flex-basis: 100%;
  }

  .account-filter-search {
    width: 100%;
    flex-basis: 100%;
  }

  .account-filter-inline {
    width: auto;
    min-width: 0;
    flex: 1 1 110px;
  }

  .account-filter-toggle {
    min-height: 38px;
    min-width: 38px;
  }

  .account-filter-actions {
    width: 100%;
    justify-content: flex-end;
  }

  .account-filter-panel {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .account-filter-summary {
    align-items: flex-start;
    flex-wrap: wrap;
  }
}

@media (max-width: 359px) {
  .account-filter-panel {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>

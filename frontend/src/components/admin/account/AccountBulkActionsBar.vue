<template>
  <!-- Footer: selection summary and selection helpers, like the template's "n of m selected" line. -->
  <div v-if="placement === 'footer'" class="account-selection-footer">
    <span class="text-sm text-muted tabular-nums">
      {{
        allResultsSelected
          ? t('admin.accounts.bulkActions.selectedAll', { count: selectedIds.length })
          : t('admin.accounts.bulkActions.selected', { count: selectedIds.length })
      }}
    </span>
    <UButton
      v-if="selectedIds.length > 0"
      color="neutral"
      variant="link"
      size="xs"
      :label="t('admin.accounts.bulkActions.selectCurrentPage')"
      @click="$emit('select-page')"
    />
    <UButton
      v-if="!allResultsSelected && totalResults > selectedIds.length"
      color="neutral"
      variant="link"
      size="xs"
      :loading="selectingAll"
      :disabled="selectingAll"
      :label="selectingAll
        ? t('admin.accounts.bulkActions.selectingAll')
        : t('admin.accounts.bulkActions.selectAllResults', { count: totalResults })"
      @click="$emit('select-all-results')"
    />
    <UButton
      v-if="selectedIds.length > 0"
      color="neutral"
      variant="link"
      size="xs"
      :label="t('admin.accounts.bulkActions.clear')"
      @click="$emit('clear')"
    />
  </div>

  <!-- Toolbar: bulk actions with the selected count, like the template's "Delete [n]" button. -->
  <div v-else class="account-bulk-bar">
    <template v-if="selectedIds.length > 0">
      <UButton color="neutral" variant="outline" icon="i-lucide-pencil" :disabled="loading" @click="$emit('edit-selected')">
        {{ t('admin.accounts.bulkActions.edit') }}
        <template #trailing>
          <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">{{ selectedIds.length }}</UBadge>
        </template>
      </UButton>
      <UButton
        color="error"
        variant="subtle"
        icon="i-lucide-trash-2"
        :disabled="loading"
        :label="t('admin.accounts.bulkActions.delete')"
        @click="$emit('delete')"
      />
      <UDropdownMenu :items="moreItems" :content="{ align: 'end' }" :ui="{ content: 'w-56' }">
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-ellipsis"
          square
          :loading="loading"
          data-test="bulk-more"
          :title="t('common.more')"
          :aria-label="t('common.more')"
        />
      </UDropdownMenu>
    </template>
    <UButton
      v-else-if="caps.allowBulkEditFiltered"
      color="neutral"
      variant="outline"
      icon="i-lucide-list-checks"
      :label="t('admin.accounts.bulkEdit.submit')"
      @click="$emit('edit-filtered')"
    />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'
import {
  resolveAccountTableCapabilities,
  type AccountMode,
  type AccountTableCapabilities,
} from './accountCapabilities'

const props = withDefaults(defineProps<{
  selectedIds: number[]
  totalResults: number
  selectingAll: boolean
  allResultsSelected: boolean
  /** toolbar: bulk action buttons; footer: selected count and selection helpers. */
  placement?: 'toolbar' | 'footer'
  mode?: AccountMode
  capabilities?: Partial<AccountTableCapabilities>
  loading?: boolean
}>(), {
  placement: 'toolbar',
  mode: 'admin',
  loading: false,
})

const emit = defineEmits([
  'delete',
  'edit-selected',
  'edit-filtered',
  'clear',
  'select-page',
  'select-all-results',
  'toggle-schedulable',
  'reset-status',
  'refresh-token',
  'probe-upstream-billing',
  'test-models',
  'enable',
  'disable',
])

const { t } = useI18n()
const caps = computed(() => resolveAccountTableCapabilities(props.capabilities, props.mode))

// Less frequent bulk actions; edit and delete stay visible next to the selected count.
const moreItems = computed<DropdownMenuItem[][]>(() => {
  const probeAndTest: DropdownMenuItem[] = [
    { label: t('admin.accounts.bulkActions.testModels'), icon: 'i-lucide-flask-conical', onSelect: () => emit('test-models') },
    { label: t('admin.accounts.bulkActions.probeUpstreamBilling'), icon: 'i-lucide-radar', onSelect: () => emit('probe-upstream-billing') }
  ]

  const stateGroup: DropdownMenuItem[] = []
  if (caps.value.allowBulkEnableDisable) {
    stateGroup.push(
      { label: t('admin.accounts.bulkActions.enableAccount'), icon: 'i-lucide-check-circle-2', onSelect: () => emit('enable') },
      { label: t('admin.accounts.bulkActions.disableAccount'), icon: 'i-lucide-pause-circle', onSelect: () => emit('disable') }
    )
  }
  stateGroup.push(
    { label: t('admin.accounts.bulkActions.enableScheduling'), icon: 'i-lucide-play', onSelect: () => emit('toggle-schedulable', true) },
    { label: t('admin.accounts.bulkActions.disableScheduling'), icon: 'i-lucide-pause', onSelect: () => emit('toggle-schedulable', false) },
    { label: t('admin.accounts.bulkActions.resetStatus'), icon: 'i-lucide-rotate-ccw', onSelect: () => emit('reset-status') }
  )
  if (caps.value.allowBulkRefreshToken) {
    stateGroup.push(
      { label: t('admin.accounts.bulkActions.refreshToken'), icon: 'i-lucide-key-round', onSelect: () => emit('refresh-token') }
    )
  }

  const groups: DropdownMenuItem[][] = [probeAndTest, stateGroup]
  if (caps.value.allowBulkEditFiltered) {
    groups.push([
      { label: t('admin.accounts.bulkEdit.submit'), icon: 'i-lucide-list-checks', onSelect: () => emit('edit-filtered') }
    ])
  }
  return groups
})
</script>

<style scoped>
.account-bulk-bar,
.account-selection-footer {
  display: flex;
  min-width: 0;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.account-selection-footer {
  gap: 4px 10px;
}
</style>

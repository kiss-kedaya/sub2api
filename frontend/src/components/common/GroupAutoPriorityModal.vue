<template>
  <BaseDialog
    :show="show"
    width="wide"
    :title="modalTitle"
    @close="handleClose"
  >
    <div class="space-y-4" data-testid="group-auto-priority-modal">
      <UAlert
        color="info"
        variant="subtle"
        icon="i-lucide-list-ordered"
        :description="t('admin.accounts.groupAutoPriority.description')"
      />

      <div
        v-if="updateAutoSyncFn"
        class="space-y-2.5 rounded-xl border border-default bg-elevated/40 px-3.5 py-3"
        data-testid="auto-priority-auto-sync-card"
      >
        <div class="flex items-start justify-between gap-4">
          <div class="min-w-0 flex-1 space-y-1">
            <p class="text-sm font-medium text-highlighted">
              {{ t('admin.accounts.groupAutoPriority.autoSyncLabel') }}
            </p>
            <p class="text-xs leading-relaxed text-muted">
              {{ t('admin.accounts.groupAutoPriority.autoSyncHint') }}
            </p>
          </div>
          <USwitch
            :model-value="autoSyncState"
            :loading="savingAutoSync"
            :disabled="loading || applying || savingAutoSync"
            class="mt-0.5 shrink-0"
            data-testid="auto-priority-auto-sync-switch"
            @update:model-value="(val: boolean) => handleToggleAutoSync(val)"
          />
        </div>
        <p
          v-if="autoSyncState || sharedAccountCount > 0"
          class="flex items-start gap-1.5 text-xs leading-relaxed text-warning"
          data-testid="auto-priority-auto-sync-shared-note"
        >
          <UIcon name="i-lucide-triangle-alert" class="mt-0.5 size-3.5 shrink-0" />
          <span>
            {{
              sharedAccountCount > 0
                ? t('admin.accounts.groupAutoPriority.autoSyncSharedWarning', { count: sharedAccountCount })
                : t('admin.accounts.groupAutoPriority.autoSyncSharedGenericWarning')
            }}
          </span>
        </p>
      </div>

      <div v-if="loading" class="flex items-center justify-center gap-2 py-10 text-sm text-muted">
        <UIcon name="i-lucide-loader-circle" class="size-5 animate-spin text-primary" />
        <span>{{ t('common.loading') }}</span>
      </div>

      <UAlert
        v-else-if="loadError"
        color="error"
        variant="subtle"
        icon="i-lucide-circle-alert"
        :description="loadError"
      />

      <template v-else-if="plan">
        <div
          v-if="plan.total_accounts === 0"
          class="rounded-xl border border-default bg-elevated/40 px-4 py-8 text-center text-sm text-muted"
          data-testid="auto-priority-empty"
        >
          {{ t('admin.accounts.groupAutoPriority.empty') }}
        </div>

        <template v-else>
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5 text-xs">
            <span class="font-medium text-highlighted tabular-nums" data-testid="auto-priority-summary">
              {{
                plan.changed_count > 0
                  ? t('admin.accounts.groupAutoPriority.summaryWillChange', {
                      total: plan.total_accounts,
                      changed: plan.changed_count,
                    })
                  : t('admin.accounts.groupAutoPriority.summaryUpToDate', {
                      total: plan.total_accounts,
                    })
              }}
            </span>
            <UBadge
              :color="plan.changed_count > 0 ? 'primary' : 'success'"
              variant="subtle"
              size="xs"
            >
              {{
                plan.changed_count > 0
                  ? t('admin.accounts.groupAutoPriority.badgePending', { count: plan.changed_count })
                  : t('admin.accounts.groupAutoPriority.badgeOptimal')
              }}
            </UBadge>
          </div>

          <UAlert
            v-if="sharedAccountCount > 0"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            data-testid="auto-priority-shared-warning"
            :description="t('admin.accounts.groupAutoPriority.sharedGroupWarning', { count: sharedAccountCount })"
          />

          <div class="max-h-80 overflow-x-auto overflow-y-auto rounded-xl border border-default">
            <table class="min-w-full divide-y divide-default text-xs">
              <thead class="sticky top-0 z-10 bg-elevated/95 text-left text-[11px] font-medium uppercase tracking-wide text-muted backdrop-blur-sm">
                <tr>
                  <th class="px-3 py-2">{{ t('admin.accounts.groupAutoPriority.columns.order') }}</th>
                  <th class="px-3 py-2">{{ t('admin.accounts.groupAutoPriority.columns.account') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('admin.accounts.groupAutoPriority.columns.rate') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('admin.accounts.groupAutoPriority.columns.priorityChange') }}</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-default bg-default">
                <tr
                  v-for="item in plan.items"
                  :key="item.account_id"
                  :class="item.changed ? 'bg-primary/[0.03]' : ''"
                  :data-testid="`auto-priority-row-${item.account_id}`"
                >
                  <td class="whitespace-nowrap px-3 py-2 font-mono font-semibold tabular-nums text-highlighted">
                    #{{ item.new_priority }}
                  </td>
                  <td class="min-w-[160px] px-3 py-2">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="max-w-[220px] truncate font-medium text-highlighted" :title="item.account_name">
                        {{ item.account_name }}
                      </span>
                      <span class="font-mono text-[11px] text-muted tabular-nums">#{{ item.account_id }}</span>
                      <UBadge
                        v-if="item.shared_group_count > 1"
                        color="warning"
                        variant="subtle"
                        size="xs"
                      >
                        {{ t('admin.accounts.groupAutoPriority.sharedGroupsBadge', { count: item.shared_group_count }) }}
                      </UBadge>
                      <UBadge
                        v-if="item.status !== 'active' || !item.schedulable"
                        color="neutral"
                        variant="subtle"
                        size="xs"
                      >
                        {{ formatAccountStatus(item.status, item.schedulable) }}
                      </UBadge>
                    </div>
                  </td>
                  <td class="whitespace-nowrap px-3 py-2 text-right font-mono font-medium tabular-nums text-highlighted">
                    {{ formatMultiplier(item.rate_multiplier) }}x
                  </td>
                  <td class="whitespace-nowrap px-3 py-2 text-right font-mono tabular-nums">
                    <span v-if="item.changed" class="inline-flex items-center gap-1.5">
                      <span class="text-muted line-through">{{ item.old_priority }}</span>
                      <UIcon name="i-lucide-arrow-right" class="size-3 text-primary" />
                      <span class="font-semibold text-primary">{{ item.new_priority }}</span>
                    </span>
                    <span v-else class="text-muted">
                      {{ item.new_priority }} ({{ t('admin.accounts.groupAutoPriority.unchanged') }})
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </template>
    </div>

    <template #footer>
      <div class="flex w-full items-center justify-end gap-2">
        <UButton
          color="neutral"
          variant="subtle"
          :disabled="applying"
          :label="t('common.cancel')"
          @click="handleClose"
        />
        <UButton
          color="primary"
          icon="i-lucide-list-ordered"
          :loading="applying"
          :disabled="loading || applying || !plan || plan.total_accounts === 0 || plan.changed_count === 0"
          :label="t('admin.accounts.groupAutoPriority.applyButton')"
          data-testid="auto-priority-confirm-btn"
          @click="handleApply"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { GroupAutoPriorityResult } from '@/api/admin/groups'
import { useAppStore } from '@/stores'
import { formatMultiplier } from '@/utils/formatters'
import { isStepUpCancelled } from '@/utils/stepUpErrors'

const props = defineProps<{
  show: boolean
  groupId: number | null
  groupName?: string
  autoSyncEnabled?: boolean
  previewFn: (groupId: number) => Promise<GroupAutoPriorityResult>
  applyFn: (groupId: number) => Promise<GroupAutoPriorityResult>
  updateAutoSyncFn?: (groupId: number, enabled: boolean) => Promise<boolean | void>
  extractError?: (error: unknown, fallback: string) => string
}>()

const emit = defineEmits<{
  close: []
  applied: [result: GroupAutoPriorityResult]
  'auto-sync-changed': [enabled: boolean]
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const applying = ref(false)
const savingAutoSync = ref(false)
const autoSyncState = ref(Boolean(props.autoSyncEnabled))
const loadError = ref<string | null>(null)
const plan = ref<GroupAutoPriorityResult | null>(null)
let previewToken = 0

const modalTitle = computed(() =>
  t('admin.accounts.groupAutoPriority.modalTitle', {
    name: plan.value?.group_name || props.groupName || (props.groupId ? `#${props.groupId}` : ''),
  }),
)

const ACCOUNT_STATUS_I18N_MAP: Record<string, string> = {
  active: 'admin.accounts.status.active',
  inactive: 'admin.accounts.status.inactive',
  disabled: 'admin.accounts.status.inactive',
  error: 'admin.accounts.status.error',
  expired: 'admin.accounts.status.expired',
  cooldown: 'admin.accounts.status.cooldown',
  paused: 'admin.accounts.status.paused',
  limited: 'admin.accounts.status.limited',
  rate_limited: 'admin.accounts.status.rateLimited',
  overloaded: 'admin.accounts.status.overloaded',
  temp_unschedulable: 'admin.accounts.status.tempUnschedulable',
  unschedulable: 'admin.accounts.status.unschedulable',
}

function formatAccountStatus(status: string, schedulable: boolean): string {
  const normalized = (status || '').trim().toLowerCase()
  if (normalized && normalized !== 'active') {
    const key = ACCOUNT_STATUS_I18N_MAP[normalized]
    return key ? t(key) : status
  }
  return !schedulable ? t('admin.accounts.status.unschedulable') : t('admin.accounts.status.active')
}

const sharedAccountCount = computed(() =>
  (plan.value?.items ?? []).filter((item) => item.shared_group_count > 1).length,
)

function formatError(error: unknown, fallback: string): string {
  if (props.extractError) return props.extractError(error, fallback)
  const msg = (error as { response?: { data?: { message?: string } }; message?: string })?.response?.data?.message
    || (error as { message?: string })?.message
  return msg || fallback
}

async function loadPreview() {
  if (!props.show || !props.groupId) return
  const token = ++previewToken
  loading.value = true
  loadError.value = null
  plan.value = null
  try {
    const res = await props.previewFn(props.groupId)
    if (token !== previewToken) return
    plan.value = res
    if (typeof res.auto_priority_by_rate_enabled === 'boolean') {
      autoSyncState.value = res.auto_priority_by_rate_enabled
    } else {
      autoSyncState.value = Boolean(props.autoSyncEnabled)
    }
  } catch (error) {
    if (token !== previewToken) return
    loadError.value = formatError(error, t('admin.accounts.groupAutoPriority.previewFailed'))
  } finally {
    if (token === previewToken) {
      loading.value = false
    }
  }
}

watch(
  () => props.autoSyncEnabled,
  (next) => {
    if (!savingAutoSync.value) {
      autoSyncState.value = Boolean(next)
    }
  },
)

watch(
  [() => props.show, () => props.groupId],
  ([show, groupId]) => {
    if (show && groupId) {
      autoSyncState.value = Boolean(props.autoSyncEnabled)
      void loadPreview()
    } else if (!show) {
      previewToken++
      plan.value = null
      loadError.value = null
      loading.value = false
      applying.value = false
      savingAutoSync.value = false
    }
  },
  { immediate: true },
)

function handleClose() {
  if (applying.value || savingAutoSync.value) return
  emit('close')
}

async function handleToggleAutoSync(nextValue: boolean) {
  if (!props.groupId || !props.updateAutoSyncFn || savingAutoSync.value) return
  const prev = autoSyncState.value
  autoSyncState.value = nextValue
  savingAutoSync.value = true
  try {
    const resolved = await props.updateAutoSyncFn(props.groupId, nextValue)
    const finalValue = typeof resolved === 'boolean' ? resolved : nextValue
    autoSyncState.value = finalValue
    if (plan.value) {
      plan.value = { ...plan.value, auto_priority_by_rate_enabled: finalValue }
    }
    emit('auto-sync-changed', finalValue)
    appStore.showSuccess(
      finalValue
        ? t('admin.accounts.groupAutoPriority.autoSyncEnabledSuccess')
        : t('admin.accounts.groupAutoPriority.autoSyncDisabledSuccess'),
    )
  } catch (error) {
    autoSyncState.value = prev
    if (isStepUpCancelled(error)) return
    appStore.showError(formatError(error, t('admin.accounts.groupAutoPriority.autoSyncUpdateFailed')))
  } finally {
    savingAutoSync.value = false
  }
}

async function handleApply() {
  if (!props.groupId || applying.value) return
  applying.value = true
  try {
    const res = await props.applyFn(props.groupId)
    appStore.showSuccess(
      t('admin.accounts.groupAutoPriority.applySuccess', {
        updated: res.updated_count,
        total: res.total_accounts,
      }),
    )
    emit('applied', res)
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(formatError(error, t('admin.accounts.groupAutoPriority.applyFailed')))
  } finally {
    applying.value = false
  }
}
</script>

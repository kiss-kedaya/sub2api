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
        :description="t('admin.groups.autoPriority.description')"
      />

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
          {{ t('admin.groups.autoPriority.empty') }}
        </div>

        <template v-else>
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5 text-xs">
            <span class="font-medium text-highlighted tabular-nums" data-testid="auto-priority-summary">
              {{
                plan.changed_count > 0
                  ? t('admin.groups.autoPriority.summaryWillChange', {
                      total: plan.total_accounts,
                      changed: plan.changed_count,
                    })
                  : t('admin.groups.autoPriority.summaryUpToDate', {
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
                  ? t('admin.groups.autoPriority.badgePending', { count: plan.changed_count })
                  : t('admin.groups.autoPriority.badgeOptimal')
              }}
            </UBadge>
          </div>

          <UAlert
            v-if="sharedAccountCount > 0"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            data-testid="auto-priority-shared-warning"
            :description="t('admin.groups.autoPriority.sharedGroupWarning', { count: sharedAccountCount })"
          />

          <div class="max-h-80 overflow-x-auto overflow-y-auto rounded-xl border border-default">
            <table class="min-w-full divide-y divide-default text-xs">
              <thead class="sticky top-0 z-10 bg-elevated/95 text-left text-[11px] font-medium uppercase tracking-wide text-muted backdrop-blur-sm">
                <tr>
                  <th class="px-3 py-2">{{ t('admin.groups.autoPriority.columns.order') }}</th>
                  <th class="px-3 py-2">{{ t('admin.groups.autoPriority.columns.account') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('admin.groups.autoPriority.columns.rate') }}</th>
                  <th class="px-3 py-2 text-right">{{ t('admin.groups.autoPriority.columns.priorityChange') }}</th>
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
                        {{ t('admin.groups.autoPriority.sharedGroupsBadge', { count: item.shared_group_count }) }}
                      </UBadge>
                      <UBadge
                        v-if="item.status !== 'active' || !item.schedulable"
                        color="neutral"
                        variant="subtle"
                        size="xs"
                      >
                        {{ item.status !== 'active' ? item.status : t('admin.accounts.status.unschedulable') }}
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
                      {{ item.new_priority }} ({{ t('admin.groups.autoPriority.unchanged') }})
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
          :label="t('admin.groups.autoPriority.applyButton')"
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
  previewFn: (groupId: number) => Promise<GroupAutoPriorityResult>
  applyFn: (groupId: number) => Promise<GroupAutoPriorityResult>
  extractError?: (error: unknown, fallback: string) => string
}>()

const emit = defineEmits<{
  close: []
  applied: [result: GroupAutoPriorityResult]
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const applying = ref(false)
const loadError = ref<string | null>(null)
const plan = ref<GroupAutoPriorityResult | null>(null)
let previewToken = 0

const modalTitle = computed(() =>
  t('admin.groups.autoPriority.modalTitle', {
    name: plan.value?.group_name || props.groupName || (props.groupId ? `#${props.groupId}` : ''),
  }),
)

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
  } catch (error) {
    if (token !== previewToken) return
    loadError.value = formatError(error, t('admin.groups.autoPriority.previewFailed'))
  } finally {
    if (token === previewToken) {
      loading.value = false
    }
  }
}

watch(
  () => [props.show, props.groupId] as const,
  ([show, groupId]) => {
    if (show && groupId) {
      void loadPreview()
    } else if (!show) {
      previewToken++
      plan.value = null
      loadError.value = null
      loading.value = false
      applying.value = false
    }
  },
  { immediate: true },
)

function handleClose() {
  if (applying.value) return
  emit('close')
}

async function handleApply() {
  if (!props.groupId || applying.value) return
  applying.value = true
  try {
    const res = await props.applyFn(props.groupId)
    appStore.showSuccess(
      t('admin.groups.autoPriority.applySuccess', {
        updated: res.updated_count,
        total: res.total_accounts,
      }),
    )
    emit('applied', res)
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(formatError(error, t('admin.groups.autoPriority.applyFailed')))
  } finally {
    applying.value = false
  }
}
</script>

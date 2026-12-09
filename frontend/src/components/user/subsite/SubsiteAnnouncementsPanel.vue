<template>
  <div class="surface-card overflow-hidden">
    <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center sm:justify-between sm:p-5">
      <div>
        <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.brand.announcementsTitle') }}</h2>
        <p class="mt-1 text-sm text-muted">{{ t('subsiteAdmin.brand.announcementsDescription') }}</p>
      </div>
      <UButton
        color="primary"
        icon="i-lucide-plus"
        class="w-full justify-center sm:w-auto"
        :label="t('subsiteAdmin.brand.newAnnouncement')"
        data-testid="new-announcement-btn"
        @click="openAnnouncementDialog(null)"
      />
    </div>

    <div class="px-4 pt-3 sm:px-5">
      <SubsiteBatchBar
        v-if="!readOnly"
        :count="announcementSelection.selectedCount.value"
        @clear="announcementSelection.clear"
      >
        <UButton
          size="xs"
          color="success"
          variant="subtle"
          icon="i-lucide-check-circle-2"
          :loading="batchRunningAnnouncements"
          :label="t('subsiteAdmin.batch.enable')"
          data-testid="announcements-batch-enable"
          @click="requestAnnouncementBatch('enable')"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="subtle"
          icon="i-lucide-pause-circle"
          :loading="batchRunningAnnouncements"
          :label="t('subsiteAdmin.batch.disable')"
          data-testid="announcements-batch-disable"
          @click="requestAnnouncementBatch('disable')"
        />
        <UButton
          size="xs"
          color="error"
          variant="subtle"
          icon="i-lucide-trash-2"
          :loading="batchRunningAnnouncements"
          :label="t('subsiteAdmin.batch.delete')"
          data-testid="announcements-batch-delete"
          @click="requestAnnouncementBatch('delete')"
        />
      </SubsiteBatchBar>
    </div>

    <div class="max-md:bg-elevated/35 max-md:p-3">
      <DataTable
        :columns="announcementColumns"
        :data="announcements"
        :loading="announcementsLoading"
        :selectable="!readOnly"
        :selected-keys="announcementSelection.selectedIds.value"
        row-key="id"
        @update:selected-keys="(keys) => announcementSelection.setSelectedIds(keys.map(Number))"
      >
        <template #cell-title="{ row }">
          <div class="min-w-0 max-w-md space-y-0.5 whitespace-normal break-words">
            <div class="flex items-center gap-1">
              <p class="font-semibold text-highlighted wrap-anywhere">{{ row.title }}</p>
              <button
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.name')"
                :data-testid="`copy-announcement-title-${row.id}`"
                @click.stop="copyValue(row.title)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
            <p class="line-clamp-2 whitespace-pre-wrap text-xs text-muted wrap-anywhere">{{ row.content }}</p>
          </div>
        </template>

        <template #cell-status="{ row }">
          <UBadge
            :color="row.status === 'active' ? 'success' : row.status === 'draft' ? 'warning' : 'neutral'"
            variant="subtle"
            size="xs"
          >
            {{ t(`subsiteAdmin.brand.announcementStatus.${row.status}`) }}
          </UBadge>
        </template>

        <template #cell-notify_mode="{ row }">
          <UBadge color="neutral" variant="outline" size="xs">
            {{ t(`subsiteAdmin.brand.announcementNotify.${row.notify_mode}`) }}
          </UBadge>
        </template>

        <template #cell-updated_at="{ row }">
          <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.updated_at) }}</span>
        </template>

        <template #cell-actions="{ row }">
          <div class="flex items-center justify-end gap-0.5">
            <AdminRowAction
              :label="t('common.edit')"
              icon="edit"
              @click="openAnnouncementDialog(row)"
            />
            <AdminRowAction
              :label="t('common.delete')"
              icon="trash"
              tone="danger"
              @click="pendingDeleteAnnouncement = row"
            />
          </div>
        </template>

        <template #empty>
          <EmptyState
            icon="i-lucide-megaphone"
            :title="t('subsiteAdmin.brand.announcementsEmpty')"
            :action-text="t('subsiteAdmin.brand.newAnnouncement')"
            @action="openAnnouncementDialog(null)"
          />
        </template>
      </DataTable>
    </div>
  </div>

  <!-- Announcement Create / Edit Dialog -->
  <BaseDialog
    :show="announcementDialogOpen"
    width="normal"
    :title="editingAnnouncement ? t('subsiteAdmin.brand.editAnnouncement') : t('subsiteAdmin.brand.newAnnouncement')"
    @close="announcementDialogOpen = false"
  >
    <form id="subsite-announcement-form" class="space-y-4" @submit.prevent="handleSaveAnnouncement">
      <UFormField :label="t('subsiteAdmin.brand.announcementTitleLabel')" required>
        <UInput
          v-model="announcementForm.title"
          class="w-full"
          maxlength="120"
          required
          data-testid="announcement-title-input"
        />
      </UFormField>
      <UFormField :label="t('subsiteAdmin.brand.announcementContentLabel')" required>
        <UTextarea
          v-model="announcementForm.content"
          :rows="4"
          class="w-full"
          maxlength="2000"
          required
          data-testid="announcement-content-input"
        />
      </UFormField>
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <UFormField :label="t('subsiteAdmin.brand.announcementStatusLabel')">
          <Select v-model="announcementForm.status" :options="announcementStatusOptions" :searchable="false" />
        </UFormField>
        <UFormField :label="t('subsiteAdmin.brand.announcementNotifyLabel')">
          <Select v-model="announcementForm.notify_mode" :options="announcementNotifyOptions" :searchable="false" />
        </UFormField>
      </div>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="announcementDialogOpen = false" />
        <UButton
          type="submit"
          form="subsite-announcement-form"
          color="primary"
          :loading="savingAnnouncement"
          :disabled="!announcementForm.title.trim() || !announcementForm.content.trim()"
          :label="t('common.save')"
          data-testid="announcement-save-btn"
        />
      </div>
    </template>
  </BaseDialog>

  <ConfirmDialog
    :show="Boolean(pendingDeleteAnnouncement)"
    :title="t('common.delete')"
    :message="pendingDeleteAnnouncement ? t('subsiteAdmin.brand.announcementDeleteConfirm', { title: pendingDeleteAnnouncement.title }) : ''"
    :danger="true"
    @confirm="confirmDeleteAnnouncement"
    @cancel="pendingDeleteAnnouncement = null"
  />

  <ConfirmDialog
    :show="Boolean(pendingAnnouncementBatchAction)"
    :title="announcementBatchConfirmTitle"
    :message="announcementBatchConfirmMessage"
    :danger="pendingAnnouncementBatchAction === 'delete'"
    @confirm="confirmAnnouncementBatch"
    @cancel="pendingAnnouncementBatchAction = null"
  />
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime } from '@/utils/subsiteFormat'
import { subsiteAdminAPI, type SubsiteAnnouncement } from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
  }>(),
  {
    readOnly: false,
  },
)

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

const announcementColumns = computed<Column[]>(() => [
  { key: 'title', label: t('subsiteAdmin.brand.announcementTitleLabel') },
  { key: 'status', label: t('subsiteAdmin.brand.announcementStatusLabel') },
  { key: 'notify_mode', label: t('subsiteAdmin.brand.announcementNotifyLabel') },
  { key: 'updated_at', label: t('subsiteAdmin.tickets.columns.updatedAt') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

const announcements = ref<SubsiteAnnouncement[]>([])
const announcementsLoading = ref(false)
const announcementsLoaded = ref(false)
let announcementsLoadSeq = 0
const announcementDialogOpen = ref(false)
const editingAnnouncement = ref<SubsiteAnnouncement | null>(null)
const savingAnnouncement = ref(false)
const pendingDeleteAnnouncement = ref<SubsiteAnnouncement | null>(null)
const announcementForm = reactive({
  title: '',
  content: '',
  status: 'active' as 'draft' | 'active' | 'archived',
  notify_mode: 'silent' as 'silent' | 'popup',
})

const announcementStatusOptions = computed(() => [
  { value: 'draft', label: t('subsiteAdmin.brand.announcementStatus.draft') },
  { value: 'active', label: t('subsiteAdmin.brand.announcementStatus.active') },
  { value: 'archived', label: t('subsiteAdmin.brand.announcementStatus.archived') },
])
const announcementNotifyOptions = computed(() => [
  { value: 'silent', label: t('subsiteAdmin.brand.announcementNotify.silent') },
  { value: 'popup', label: t('subsiteAdmin.brand.announcementNotify.popup') },
])

async function loadAnnouncements(): Promise<boolean> {
  const seq = ++announcementsLoadSeq
  announcementsLoading.value = true
  try {
    const annRes = await subsiteAdminAPI.listAnnouncements({ page: 1, page_size: 50 })
    if (seq !== announcementsLoadSeq) return announcementsLoaded.value
    announcements.value = annRes.items || []
    announcementsLoaded.value = true
    return true
  } catch (error) {
    if (seq !== announcementsLoadSeq) return announcementsLoaded.value
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    return false
  } finally {
    if (seq === announcementsLoadSeq) {
      announcementsLoading.value = false
    }
  }
}

async function ensureLoaded(): Promise<boolean> {
  if (announcementsLoaded.value) return true
  return loadAnnouncements()
}

function openAnnouncementDialog(item: SubsiteAnnouncement | null) {
  editingAnnouncement.value = item
  announcementForm.title = item?.title || ''
  announcementForm.content = item?.content || ''
  announcementForm.status = item?.status || 'active'
  announcementForm.notify_mode = item?.notify_mode || 'silent'
  announcementDialogOpen.value = true
}

async function handleSaveAnnouncement() {
  const title = announcementForm.title.trim()
  const content = announcementForm.content.trim()
  if (!title || !content) return
  const payload = {
    ...announcementForm,
    title,
    content,
  }
  savingAnnouncement.value = true
  try {
    if (editingAnnouncement.value) {
      await subsiteAdminAPI.updateAnnouncement(editingAnnouncement.value.id, payload)
    } else {
      await subsiteAdminAPI.createAnnouncement(payload)
    }
    announcementDialogOpen.value = false
    appStore.showSuccess(t('subsiteAdmin.brand.announcementSaved'))
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingAnnouncement.value = false
  }
}

async function confirmDeleteAnnouncement() {
  const target = pendingDeleteAnnouncement.value
  if (!target) return
  pendingDeleteAnnouncement.value = null
  try {
    await subsiteAdminAPI.deleteAnnouncement(target.id)
    appStore.showSuccess(t('subsiteAdmin.brand.announcementDeleted'))
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

const announcementSelection = useTableSelection({
  rows: announcements,
  getId: (row) => row.id,
})
const batchRunningAnnouncements = ref(false)
const pendingAnnouncementBatchAction = ref<'enable' | 'disable' | 'delete' | null>(null)

const announcementBatchConfirmTitle = computed(() => {
  if (pendingAnnouncementBatchAction.value === 'enable') return t('subsiteAdmin.batch.confirmEnableTitle')
  if (pendingAnnouncementBatchAction.value === 'disable') return t('subsiteAdmin.batch.confirmDisableTitle')
  return t('subsiteAdmin.batch.confirmDeleteTitle')
})
const announcementBatchConfirmMessage = computed(() => {
  const count = announcementSelection.selectedCount.value
  if (pendingAnnouncementBatchAction.value === 'enable') return t('subsiteAdmin.batch.confirmEnableMessage', { count })
  if (pendingAnnouncementBatchAction.value === 'disable') return t('subsiteAdmin.batch.confirmDisableMessage', { count })
  return t('subsiteAdmin.batch.confirmDeleteMessage', { count })
})

function requestAnnouncementBatch(action: 'enable' | 'disable' | 'delete') {
  if (props.readOnly || announcementSelection.selectedCount.value === 0) return
  pendingAnnouncementBatchAction.value = action
}

async function confirmAnnouncementBatch() {
  const action = pendingAnnouncementBatchAction.value
  pendingAnnouncementBatchAction.value = null
  if (!action || props.readOnly || announcementSelection.selectedCount.value === 0) return
  batchRunningAnnouncements.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAnnouncements({
      ids: announcementSelection.selectedIds.value,
      action,
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) announcementSelection.removeMany(res.success_ids)
    await loadAnnouncements()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningAnnouncements.value = false
  }
}

onUnmounted(() => {
  announcementsLoadSeq += 1
})

defineExpose({
  ensureLoaded,
  reload: loadAnnouncements,
})
</script>

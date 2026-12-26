<template>
  <section v-show="visible" class="space-y-4" data-testid="subsite-panel-tickets">
    <div class="surface-card overflow-hidden">
      <!-- Subsite Ticket Policy Bar (#1231) -->
      <div
        class="border-b border-default bg-elevated/30 px-4 py-2.5"
        data-testid="subsite-ticket-settings-bar"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted">
            <span class="font-medium text-highlighted">{{ t('subsiteAdmin.tickets.settings.title') }}</span>
            <span class="tabular-nums" data-testid="subsite-ticket-settings-summary">
              {{ ticketSettingsSummary }}
            </span>
          </div>
          <UButton
            v-if="!readOnly"
            size="xs"
            color="neutral"
            variant="outline"
            :icon="ticketSettingsOpen ? 'i-kubai-chevron-up' : 'i-kubai-sliders'"
            :label="t(ticketSettingsOpen ? 'subsiteAdmin.tickets.settings.collapse' : 'subsiteAdmin.tickets.settings.configure')"
            data-testid="subsite-ticket-settings-toggle"
            @click="() => toggleTicketSettings()"
          />
        </div>

        <form
          v-if="ticketSettingsOpen && !readOnly"
          class="mt-3 space-y-3 border-t border-default pt-3"
          data-testid="subsite-ticket-settings-form"
          @submit.prevent="saveTicketSettings"
        >
          <div
            v-if="ticketSettingsLoadError && !ticketSettingsLoaded"
            class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300"
            data-testid="subsite-ticket-settings-error"
          >
            <span>{{ t('subsiteAdmin.tickets.settings.loadFailed') }}</span>
            <UButton
              type="button"
              size="xs"
              color="warning"
              variant="soft"
              :loading="ticketSettingsLoading"
              :label="t('subsiteAdmin.tickets.settings.retry')"
              data-testid="subsite-ticket-settings-retry"
              @click="() => loadTicketSettings()"
            />
          </div>
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <HintFormField
              :label="t('subsiteAdmin.tickets.settings.minBalanceLabel')"
              :hint="t('subsiteAdmin.tickets.settings.minBalanceHint', { defaultVal: ticketSettingsGlobalMinDisplay })"
              hint-width-class="w-72"
            >
              <UInput
                v-model="ticketSettingsForm.min_balance"
                type="number"
                step="0.01"
                min="0"
                max="100000"
                class="w-full"
                :disabled="savingTicketSettings || ticketSettingsLoading || !ticketSettingsLoaded"
                :placeholder="t('subsiteAdmin.tickets.settings.inheritPlaceholder', { value: ticketSettingsGlobalMinDisplay })"
                data-testid="subsite-ticket-min-balance-input"
                @update:model-value="() => { ticketSettingsDirty = true }"
              />
            </HintFormField>
            <HintFormField
              :label="t('subsiteAdmin.tickets.settings.dailyLimitLabel')"
              :hint="t('subsiteAdmin.tickets.settings.dailyLimitHint', { defaultVal: ticketSettingsGlobalDailyDisplay })"
              hint-width-class="w-72"
            >
              <UInput
                v-model="ticketSettingsForm.daily_limit"
                type="number"
                step="1"
                min="0"
                max="100"
                class="w-full"
                :disabled="savingTicketSettings || ticketSettingsLoading || !ticketSettingsLoaded"
                :placeholder="t('subsiteAdmin.tickets.settings.inheritPlaceholder', { value: ticketSettingsGlobalDailyDisplay })"
                data-testid="subsite-ticket-daily-limit-input"
                @update:model-value="() => { ticketSettingsDirty = true }"
              />
            </HintFormField>
          </div>
          <div class="flex flex-wrap items-center justify-end gap-2">
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              :disabled="savingTicketSettings || ticketSettingsLoading || !ticketSettingsLoaded"
              :label="t('subsiteAdmin.tickets.settings.resetDefault')"
              data-testid="subsite-ticket-settings-reset"
              @click="() => resetTicketSettingsForm()"
            />
            <UButton
              type="submit"
              size="xs"
              color="primary"
              :disabled="savingTicketSettings || ticketSettingsLoading || !ticketSettingsLoaded"
              :loading="savingTicketSettings"
              :label="t('common.save')"
              data-testid="subsite-ticket-settings-save"
            />
          </div>
        </form>
      </div>

      <div class="flex flex-col gap-2.5 border-b border-default p-4 sm:flex-row sm:items-center">
        <SearchInput
          v-model="ticketsQuery.search"
          class="min-w-0 flex-1"
          :placeholder="t('subsiteAdmin.tickets.searchPlaceholder')"
          @search="handleTicketsSearch"
        />
        <div class="flex items-center gap-2 sm:contents">
          <div class="min-w-0 flex-1 sm:w-44 sm:flex-initial">
            <Select
              v-model="ticketsQuery.status"
              size="sm"
              :options="ticketStatusFilterOptions"
              :searchable="false"
              @update:model-value="handleTicketsSearch"
            />
          </div>
          <UButton
            color="neutral"
            variant="outline"
            class="shrink-0 justify-center"
            :label="t('common.search')"
            @click="handleTicketsSearch"
          />
        </div>
        <UButton
          color="primary"
          icon="i-kubai-plus"
          class="w-full shrink-0 justify-center sm:w-auto"
          :label="t('subsiteAdmin.tickets.newTicket')"
          data-testid="open-create-ticket-btn"
          @click="openCreateTicketDialog()"
        />
      </div>

      <div v-if="!readOnly && ticketSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          :count="ticketSelection.selectedCount.value"
          @clear="ticketSelection.clear"
        >
          <UButton
            size="xs"
            color="success"
            variant="subtle"
            icon="i-kubai-circle-check"
            :loading="batchRunningTickets"
            :label="t('subsiteAdmin.batch.resolve')"
            data-testid="tickets-batch-resolve"
            @click="requestTicketsBatch('resolve')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="subtle"
            icon="i-kubai-lock"
            :loading="batchRunningTickets"
            :label="t('subsiteAdmin.batch.close')"
            data-testid="tickets-batch-close"
            @click="requestTicketsBatch('close')"
          />
        </SubsiteBatchBar>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="ticketColumns"
          :data="tickets"
          :loading="ticketsLoading"
          :selectable="!readOnly"
          :selected-keys="ticketSelection.selectedIds.value"
          row-key="id"
          @update:selected-keys="(keys) => ticketSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-id="{ row }">
            <button
              type="button"
              class="rounded bg-elevated px-1.5 py-0.5 font-mono text-xs tabular-nums text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.ticketNo')"
              :data-testid="`copy-ticket-id-${row.id}`"
              @click.stop="copyValue(String(row.id))"
            >
              #{{ row.id }}
            </button>
          </template>

          <template #cell-subject="{ row }">
            <span class="block max-w-md whitespace-normal break-words font-medium text-highlighted wrap-anywhere">{{ row.subject }}</span>
          </template>

          <template #cell-user="{ row }">
            <div class="flex items-center gap-1 whitespace-normal break-words text-default wrap-anywhere">
              <span>{{ row.user_email || `#${row.user_id}` }}</span>
              <button
                v-if="row.user_email"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.email')"
                :data-testid="`copy-ticket-email-${row.id}`"
                @click.stop="copyValue(row.user_email)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
          </template>

          <template #cell-status="{ row }">
            <UBadge
              :color="row.status === 'open' ? 'warning' : row.status === 'resolved' ? 'success' : 'neutral'"
              variant="subtle"
              size="sm"
            >
              {{ ticketStatusLabel(row.status) }}
            </UBadge>
          </template>

          <template #cell-updated_at="{ row }">
            <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.updated_at) }}</span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-0.5">
              <AdminRowAction
                :label="t('subsiteAdmin.tickets.viewButton')"
                icon="eye"
                tone="primary"
                :data-testid="`open-ticket-${row.id}`"
                @click="openTicketDetail(row.id)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState
              icon="i-kubai-message-circle"
              :title="t('subsiteAdmin.tickets.empty')"
              :action-text="t('subsiteAdmin.tickets.newTicket')"
              @action="openCreateTicketDialog()"
            />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="ticketsTotal > 0"
        :page="ticketsQuery.page"
        :total="ticketsTotal"
        :page-size="ticketsQuery.page_size"
        @update:page="handleTicketsPageChange"
        @update:pageSize="handleTicketsPageSizeChange"
      />
    </div>
  </section>

  <!-- Ticket Detail & Reply Dialog -->
  <BaseDialog
    :show="ticketDetailOpen"
    width="wide"
    :close-on-escape="!ticketLightbox"
    :title="activeTicket ? t('subsiteAdmin.tickets.detailTitle', { id: activeTicket.id, subject: activeTicket.subject }) : t('subsiteAdmin.tickets.viewButton')"
    @close="closeTicketDetail"
  >
    <div v-if="ticketDetailLoading" class="flex justify-center py-10">
      <LoadingSpinner />
    </div>
    <div v-else-if="activeTicket" class="space-y-4">
      <div class="flex flex-col gap-2.5 rounded-lg border border-default bg-muted/30 p-3 sm:flex-row sm:items-center sm:justify-between">
        <div class="min-w-0 break-all text-sm text-default">{{ activeTicket.user_email || `#${activeTicket.user_id}` }}</div>
        <div class="flex items-center justify-between gap-2 sm:justify-end">
          <span class="shrink-0 text-xs text-muted">{{ t('subsiteAdmin.tickets.statusLabel') }}</span>
          <div class="w-36 shrink-0">
            <Select
              :model-value="activeTicket.status"
              :options="ticketMutableStatusOptions"
              :searchable="false"
              :disabled="updatingTicketStatus"
              size="sm"
              data-testid="ticket-status-select"
              @update:model-value="handleUpdateTicketStatus"
            />
          </div>
        </div>
      </div>

      <div class="max-h-[52dvh] min-h-48 space-y-3 overflow-y-auto overscroll-contain pr-1">
        <EmptyState
          v-if="!activeTicket.messages?.length"
          icon="i-kubai-messages-square"
          :title="t('subsiteAdmin.tickets.noMessages')"
        />
        <div
          v-for="msg in activeTicket.messages"
          :key="msg.id"
          class="rounded-lg border border-default p-3.5"
          :class="msg.sender_role === 'user' ? 'bg-muted/30' : 'border-primary/25 bg-primary/5'"
        >
          <div class="flex items-center justify-between gap-2 text-xs text-muted">
            <span class="font-semibold text-highlighted">{{ msg.sender_name || ticketSenderRoleLabel(msg.sender_role) }}</span>
            <div class="flex items-center gap-1.5">
              <button
                v-if="msg.content"
                type="button"
                class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.message')"
                :data-testid="`copy-ticket-message-${msg.id}`"
                @click.stop="copyValue(msg.content)"
              >
                <Icon name="copy" size="xs" />
              </button>
              <span class="tabular-nums">{{ formatSubsiteDateTime(msg.created_at) }}</span>
            </div>
          </div>
          <!-- eslint-disable-next-line vue/no-v-html -- sanitized via renderTicketMarkdown (escaped HTML + DOMPurify) -->
          <div
            v-if="msg.content && !(msg.attachments?.length && msg.image_only)"
            class="ticket-markdown mt-1.5"
            v-html="renderTicketMarkdown(msg.content)"
          />
          <div
            v-if="msg.attachments?.length"
            class="mt-2 flex flex-wrap gap-2"
            data-testid="subsite-ticket-message-attachments"
          >
            <TicketMessageImage
              v-for="att in msg.attachments"
              :key="att.id"
              :ticket-id="activeTicket.id"
              :attachment="att"
              :fetch-blob="subsiteAdminAPI.fetchTicketAttachmentBlob"
              @preview="openTicketLightbox"
            />
          </div>
        </div>
      </div>

      <p
        v-if="activeTicket.status === 'closed'"
        class="flex items-center gap-1.5 text-xs text-muted"
        data-testid="ticket-closed-reply-hint"
      >
        <UIcon name="i-kubai-lock" class="size-3.5 shrink-0" aria-hidden="true" />
        <span>{{ t('subsiteAdmin.tickets.closedReplyHint') }}</span>
      </p>

      <form
        class="space-y-3 rounded-lg transition-colors"
        :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': replyUpload.dragging.value }"
        data-testid="ticket-reply-form"
        @submit.prevent="handleReplyTicket"
        @dragenter="replyUpload.onDragEnter"
        @dragover="replyUpload.onDragOver"
        @dragleave="replyUpload.onDragLeave"
        @drop="replyUpload.onDrop"
      >
        <div v-if="replyUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
        <UTextarea
          v-model="ticketReplyText"
          :rows="3"
          class="w-full"
          maxlength="4000"
          :disabled="activeTicket.status === 'closed' || sendingTicketReply"
          :placeholder="t('subsiteAdmin.tickets.replyPlaceholder')"
          data-testid="ticket-reply-input"
          @paste="replyUpload.onPaste"
        />
        <TicketImagePicker
          :items="replyUpload.images"
          :disabled="activeTicket.status === 'closed' || sendingTicketReply"
          data-testid="ticket-reply-image-picker"
          @select="replyUpload.uploadFiles"
          @remove="replyUpload.removeImage"
        />
        <div class="flex justify-end">
          <UButton
            type="submit"
            color="primary"
            :loading="sendingTicketReply"
            :disabled="!canSubmitTicketReply"
            :label="t('subsiteAdmin.tickets.sendReply')"
            data-testid="ticket-reply-submit"
          />
        </div>
      </form>
    </div>
  </BaseDialog>

  <TicketImageLightbox
    :item="ticketLightbox"
    :use-dialog-layer="true"
    test-id-prefix="subsite-ticket-lightbox"
    @close="closeTicketLightbox"
  />

  <!-- Create Support Ticket Dialog -->
  <BaseDialog
    :show="createTicketOpen"
    width="normal"
    :title="t('subsiteAdmin.tickets.createTitle')"
    @close="closeCreateTicketDialog"
  >
    <form
      id="create-subsite-ticket-form"
      class="space-y-4 rounded-lg transition-colors"
      :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': createUpload.dragging.value }"
      @submit.prevent="handleCreateTicket"
      @dragenter="createUpload.onDragEnter"
      @dragover="createUpload.onDragOver"
      @dragleave="createUpload.onDragLeave"
      @drop="createUpload.onDrop"
    >
      <div v-if="createUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
      <UFormField :label="t('subsiteAdmin.tickets.subjectLabel')" required>
        <UInput
          v-model="createTicketForm.subject"
          class="w-full"
          maxlength="160"
          required
          :placeholder="t('subsiteAdmin.tickets.subjectPlaceholder')"
          data-testid="create-ticket-subject-input"
        />
      </UFormField>
      <UFormField :label="t('subsiteAdmin.tickets.contentLabel')" :required="createUpload.images.length === 0">
        <UTextarea
          v-model="createTicketForm.content"
          :rows="4"
          class="w-full"
          maxlength="4000"
          :required="createUpload.images.length === 0"
          :placeholder="t('subsiteAdmin.tickets.contentPlaceholder')"
          data-testid="create-ticket-content-input"
          @paste="createUpload.onPaste"
        />
      </UFormField>
      <UFormField :label="t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT })">
        <TicketImagePicker
          :items="createUpload.images"
          :disabled="creatingTicket"
          data-testid="create-ticket-image-picker"
          @select="createUpload.uploadFiles"
          @remove="createUpload.removeImage"
        />
      </UFormField>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeCreateTicketDialog" />
        <UButton
          type="submit"
          form="create-subsite-ticket-form"
          color="primary"
          :loading="creatingTicket"
          :disabled="!canSubmitCreateTicket"
          :label="t('common.submit')"
          data-testid="create-ticket-submit"
        />
      </div>
    </template>
  </BaseDialog>

  <ConfirmDialog
    :show="Boolean(pendingTicketsBatchAction)"
    :title="pendingTicketsBatchAction === 'resolve' ? t('subsiteAdmin.batch.confirmResolveTitle') : t('subsiteAdmin.batch.confirmCloseTitle')"
    :message="pendingTicketsBatchAction === 'resolve'
      ? t('subsiteAdmin.batch.confirmResolveMessage', { count: ticketSelection.selectedCount.value })
      : t('subsiteAdmin.batch.confirmCloseMessage', { count: ticketSelection.selectedCount.value })"
    :danger="pendingTicketsBatchAction === 'close'"
    @confirm="confirmTicketsBatch"
    @cancel="pendingTicketsBatchAction = null"
  />
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import TicketImageLightbox from '@/components/tickets/TicketImageLightbox.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import TicketMessageImage from '@/components/tickets/TicketMessageImage.vue'
import { TICKET_IMAGE_MAX_COUNT } from '@/components/tickets/ticketImages'
import type { TicketAttachment } from '@/api/tickets'
import type { Column } from '@/components/common/types'
import '@/styles/tickets.css'
import { renderTicketMarkdown } from '@/utils/ticketMarkdown'
import { useAppStore } from '@/stores'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useTicketImageUpload } from '@/composables/useTicketImageUpload'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteTicketDetail,
  type SubsiteTicketSettings,
  type SubsiteTicketSummary,
} from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    visible?: boolean
    readOnly?: boolean
  }>(),
  {
    visible: true,
    readOnly: false,
  },
)

const emit = defineEmits<{
  (e: 'overview-changed'): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

function translateOptional(key: string, fallback: string): string {
  if (typeof te === 'function' && !te(key)) {
    return fallback
  }
  const translated = t(key)
  return translated === key ? fallback : translated
}

function ticketSenderRoleLabel(role: string | null | undefined): string {
  const raw = (role || '').trim()
  if (!raw) return '—'
  return translateOptional(`subsiteAdmin.tickets.senderRoles.${raw.toLowerCase()}`, raw)
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

const ticketColumns = computed<Column[]>(() => [
  { key: 'id', label: t('subsiteAdmin.tickets.columns.id') },
  { key: 'subject', label: t('subsiteAdmin.tickets.columns.subject') },
  { key: 'user', label: t('subsiteAdmin.tickets.columns.user') },
  { key: 'status', label: t('subsiteAdmin.tickets.columns.status') },
  { key: 'updated_at', label: t('subsiteAdmin.tickets.columns.updatedAt') },
  { key: 'actions', label: t('subsiteAdmin.tickets.columns.actions'), class: 'text-right' },
])

const tickets = ref<SubsiteTicketSummary[]>([])
const ticketsTotal = ref(0)
const ticketsLoading = ref(false)
const ticketsLoaded = ref(false)
const ticketSettings = ref<SubsiteTicketSettings | null>(null)
const ticketSettingsLoaded = ref(false)
const ticketSettingsLoading = ref(false)
const ticketSettingsLoadError = ref(false)
const ticketSettingsDirty = ref(false)
let ticketSettingsRequestSeq = 0
const ticketSettingsOpen = ref(false)
const savingTicketSettings = ref(false)
const ticketSettingsForm = reactive<{ min_balance: string; daily_limit: string }>({
  min_balance: '',
  daily_limit: '',
})
const ticketsQuery = reactive({ page: 1, page_size: 20, search: '', status: '' })
const ticketDetailOpen = ref(false)
const ticketDetailLoading = ref(false)
let ticketDetailRequestSeq = 0
const activeTicket = ref<SubsiteTicketDetail | null>(null)
const ticketReplyText = ref('')
const sendingTicketReply = ref(false)
const updatingTicketStatus = ref(false)
const createTicketOpen = ref(false)
const creatingTicket = ref(false)
const createTicketForm = reactive({ subject: '', content: '' })
let createTicketDialogSeq = 0
const ticketLightbox = ref<{ url: string; attachment: TicketAttachment } | null>(null)

const subsiteUploadBase = {
  upload: (file: File, signal: AbortSignal) => subsiteAdminAPI.uploadTicketAttachment(file, signal),
  deletePending: (id: number) => subsiteAdminAPI.deletePendingTicketAttachment(id),
  t: (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
  onError: (msg: string) => appStore.showError(msg),
  formatError: (error: unknown, fallback: string) => extractSubsiteErrorMessage(error, fallback, t),
  deleteOnUnmount: true,
  idPrefix: 'subsite-ticket-img',
}

const replyUpload = useTicketImageUpload({
  ...subsiteUploadBase,
  isDisabled: () => !activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value,
})

const createUpload = useTicketImageUpload({
  ...subsiteUploadBase,
  isDisabled: () => creatingTicket.value,
})

const canSubmitTicketReply = computed(() => {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return false
  if (replyUpload.hasUploading.value || replyUpload.hasErrored.value) return false
  return ticketReplyText.value.trim().length > 0 || replyUpload.readyIds.value.length > 0
})

const canSubmitCreateTicket = computed(() => {
  if (creatingTicket.value || !createTicketForm.subject.trim()) return false
  if (createUpload.hasUploading.value || createUpload.hasErrored.value) return false
  return createTicketForm.content.trim().length > 0 || createUpload.readyIds.value.length > 0
})

function openTicketLightbox(payload: { url: string; attachment: TicketAttachment }) {
  ticketLightbox.value = payload
}

function closeTicketLightbox() {
  ticketLightbox.value = null
}

const ticketStatusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.tickets.statusAll') },
  { value: 'open', label: t('subsiteAdmin.tickets.statusOpen') },
  { value: 'pending', label: t('subsiteAdmin.tickets.statusPending') },
  { value: 'resolved', label: t('subsiteAdmin.tickets.statusResolved') },
  { value: 'closed', label: t('subsiteAdmin.tickets.statusClosed') },
])
const ticketMutableStatusOptions = computed(() => ticketStatusFilterOptions.value.slice(1))

function ticketStatusLabel(status: string): string {
  switch (status) {
    case 'open':
      return t('subsiteAdmin.tickets.statusOpen')
    case 'pending':
      return t('subsiteAdmin.tickets.statusPending')
    case 'resolved':
      return t('subsiteAdmin.tickets.statusResolved')
    case 'closed':
      return t('subsiteAdmin.tickets.statusClosed')
    default:
      return status
  }
}

function openCreateTicketDialog(prefill?: { subject?: string; content?: string }) {
  createTicketDialogSeq += 1
  createUpload.discardAll(true)
  createUpload.resetDrag()
  createTicketForm.subject = prefill?.subject ?? ''
  createTicketForm.content = prefill?.content ?? ''
  createTicketOpen.value = true
}

function closeCreateTicketDialog() {
  createTicketDialogSeq += 1
  createTicketOpen.value = false
  createUpload.resetDrag()
  createUpload.discardAll(true)
}

async function handleCreateTicket() {
  const subject = createTicketForm.subject.trim()
  const content = createTicketForm.content.trim()
  const attachmentIDs = createUpload.readyIds.value
  if (!subject || (!content && attachmentIDs.length === 0)) return
  if (createUpload.hasUploading.value || createUpload.hasErrored.value) return
  const dialogSeq = createTicketDialogSeq
  creatingTicket.value = true
  try {
    await subsiteAdminAPI.createTicket({
      subject,
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (createTicketDialogSeq === dialogSeq) {
      createUpload.discardAll(false)
      createTicketOpen.value = false
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.createSuccess'))
    ticketsQuery.page = 1
    emit('overview-changed')
    await loadTickets()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creatingTicket.value = false
  }
}

async function loadTickets() {
  ticketsLoading.value = true
  try {
    const search = ticketsQuery.search.trim()
    const res = await subsiteAdminAPI.listTickets({
      page: ticketsQuery.page,
      page_size: ticketsQuery.page_size,
      ...(search ? { search } : {}),
      ...(ticketsQuery.status ? { status: ticketsQuery.status } : {}),
    })
    tickets.value = res.items || []
    ticketsTotal.value = res.total ?? tickets.value.length
    ticketsLoaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    ticketsLoading.value = false
  }
}

const ticketSettingsGlobalMinDisplay = computed(() => {
  const v = ticketSettings.value?.global_min_balance ?? 20
  return v <= 0 ? t('subsiteAdmin.tickets.settings.unlimited') : `¥${v}`
})

const ticketSettingsGlobalDailyDisplay = computed(() => {
  const v = ticketSettings.value?.global_daily_limit ?? 1
  return v <= 0
    ? t('subsiteAdmin.tickets.settings.unlimited')
    : t('subsiteAdmin.tickets.settings.perDayCount', { count: v })
})

const ticketSettingsSummary = computed(() => {
  const effMin = ticketSettings.value?.effective_min_balance ?? 20
  const effDaily = ticketSettings.value?.effective_daily_limit ?? 1
  const minText =
    effMin <= 0
      ? t('subsiteAdmin.tickets.settings.summaryNoBalance')
      : t('subsiteAdmin.tickets.settings.summaryMinBalance', { amount: effMin })
  const dailyText =
    effDaily <= 0
      ? t('subsiteAdmin.tickets.settings.summaryNoDailyLimit')
      : t('subsiteAdmin.tickets.settings.summaryDailyLimit', { limit: effDaily })
  return `${minText} · ${dailyText}`
})

function syncTicketSettingsForm(cfg: SubsiteTicketSettings | null) {
  ticketSettingsForm.min_balance = cfg?.min_balance != null ? String(cfg.min_balance) : ''
  ticketSettingsForm.daily_limit = cfg?.daily_limit != null ? String(cfg.daily_limit) : ''
}

async function loadTicketSettings() {
  if (typeof subsiteAdminAPI.getTicketSettings !== 'function') return
  const reqSeq = ++ticketSettingsRequestSeq
  ticketSettingsLoading.value = true
  ticketSettingsLoadError.value = false
  try {
    const cfg = await subsiteAdminAPI.getTicketSettings()
    if (reqSeq !== ticketSettingsRequestSeq) return
    ticketSettings.value = cfg
    ticketSettingsLoaded.value = true
    ticketSettingsLoadError.value = false
    if (!ticketSettingsDirty.value) {
      syncTicketSettingsForm(cfg)
    }
  } catch {
    if (reqSeq !== ticketSettingsRequestSeq) return
    if (!ticketSettingsLoaded.value) {
      ticketSettingsLoadError.value = true
    }
  } finally {
    if (reqSeq === ticketSettingsRequestSeq) {
      ticketSettingsLoading.value = false
    }
  }
}

function toggleTicketSettings() {
  ticketSettingsOpen.value = !ticketSettingsOpen.value
  if (ticketSettingsOpen.value && !ticketSettingsLoaded.value && !ticketSettingsLoading.value) {
    void loadTicketSettings()
  }
}

function resetTicketSettingsForm() {
  ticketSettingsForm.min_balance = ''
  ticketSettingsForm.daily_limit = ''
  ticketSettingsDirty.value = true
}

async function saveTicketSettings() {
  if (props.readOnly || savingTicketSettings.value || !ticketSettingsLoaded.value) return
  const rawMin = String(ticketSettingsForm.min_balance ?? '').trim()
  const rawDaily = String(ticketSettingsForm.daily_limit ?? '').trim()

  let minBalance: number | null = null
  if (rawMin !== '') {
    const parsed = Number(rawMin)
    if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100000) {
      appStore.showError(t('subsiteAdmin.tickets.settings.minBalanceInvalid'))
      return
    }
    minBalance = parsed
  }

  let dailyLimit: number | null = null
  if (rawDaily !== '') {
    const parsed = Number(rawDaily)
    if (!Number.isFinite(parsed) || !Number.isInteger(parsed) || parsed < 0 || parsed > 100) {
      appStore.showError(t('subsiteAdmin.tickets.settings.dailyLimitInvalid'))
      return
    }
    dailyLimit = parsed
  }

  savingTicketSettings.value = true
  try {
    const saved = await subsiteAdminAPI.updateTicketSettings({
      min_balance: minBalance,
      daily_limit: dailyLimit,
    })
    ++ticketSettingsRequestSeq
    ticketSettings.value = saved
    ticketSettingsLoaded.value = true
    ticketSettingsLoadError.value = false
    ticketSettingsDirty.value = false
    syncTicketSettingsForm(saved)
    appStore.showSuccess(t('subsiteAdmin.tickets.settings.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingTicketSettings.value = false
  }
}

async function ensureLoaded() {
  if (!ticketSettingsLoaded.value && !ticketSettingsLoading.value) {
    void loadTicketSettings()
  }
  if (ticketsLoaded.value || ticketsLoading.value) return
  await loadTickets()
}

function handleTicketsSearch() {
  ticketsQuery.page = 1
  void loadTickets()
}

function handleTicketsPageChange(page: number) {
  ticketsQuery.page = page
  void loadTickets()
}

function handleTicketsPageSizeChange(pageSize: number) {
  ticketsQuery.page_size = pageSize
  ticketsQuery.page = 1
  void loadTickets()
}

async function openTicketDetail(ticketId: number) {
  const reqSeq = ++ticketDetailRequestSeq
  closeTicketLightbox()
  replyUpload.discardAll(true)
  replyUpload.resetDrag()
  ticketDetailOpen.value = true
  ticketDetailLoading.value = true
  activeTicket.value = null
  ticketReplyText.value = ''
  try {
    const detail = await subsiteAdminAPI.getTicket(ticketId)
    if (reqSeq !== ticketDetailRequestSeq) return
    activeTicket.value = detail
  } catch (error) {
    if (reqSeq !== ticketDetailRequestSeq) return
    ticketDetailOpen.value = false
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (reqSeq === ticketDetailRequestSeq) {
      ticketDetailLoading.value = false
    }
  }
}

function closeTicketDetail() {
  ticketDetailRequestSeq += 1
  closeTicketLightbox()
  replyUpload.resetDrag()
  replyUpload.discardAll(true)
  ticketDetailOpen.value = false
  ticketDetailLoading.value = false
  activeTicket.value = null
}

async function handleReplyTicket() {
  if (!activeTicket.value || activeTicket.value.status === 'closed') return
  const content = ticketReplyText.value.trim()
  const attachmentIDs = replyUpload.readyIds.value
  if (!content && attachmentIDs.length === 0) return
  if (replyUpload.hasUploading.value || replyUpload.hasErrored.value) return
  const targetTicketId = activeTicket.value.id
  sendingTicketReply.value = true
  try {
    const msg = await subsiteAdminAPI.replyTicket(targetTicketId, {
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (activeTicket.value?.id === targetTicketId) {
      replyUpload.discardAll(false)
      activeTicket.value.messages = [...(activeTicket.value.messages || []), msg]
      ticketReplyText.value = ''
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.replySent'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    sendingTicketReply.value = false
  }
}

async function handleUpdateTicketStatus(nextStatus: unknown) {
  if (!activeTicket.value || typeof nextStatus !== 'string' || updatingTicketStatus.value) return
  const targetTicketId = activeTicket.value.id
  updatingTicketStatus.value = true
  try {
    const updated = await subsiteAdminAPI.updateTicketStatus(targetTicketId, nextStatus)
    if (activeTicket.value?.id === targetTicketId) {
      activeTicket.value.status = updated.status
    }
    appStore.showSuccess(t('subsiteAdmin.tickets.statusUpdated'))
    emit('overview-changed')
    await loadTickets()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingTicketStatus.value = false
  }
}

const ticketSelection = useTableSelection({
  rows: tickets,
  getId: (row) => row.id,
})
const batchRunningTickets = ref(false)
const pendingTicketsBatchAction = ref<'resolve' | 'close' | null>(null)

function requestTicketsBatch(action: 'resolve' | 'close') {
  if (props.readOnly || ticketSelection.selectedCount.value === 0) return
  pendingTicketsBatchAction.value = action
}

async function confirmTicketsBatch() {
  const action = pendingTicketsBatchAction.value
  pendingTicketsBatchAction.value = null
  if (!action || props.readOnly || ticketSelection.selectedCount.value === 0) return
  batchRunningTickets.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateTickets({
      ids: ticketSelection.selectedIds.value,
      action,
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) ticketSelection.removeMany(res.success_ids)
    emit('overview-changed')
    await loadTickets()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningTickets.value = false
  }
}

defineExpose({
  ensureLoaded,
  reload: loadTickets,
  openCreateDialog: openCreateTicketDialog,
})
</script>

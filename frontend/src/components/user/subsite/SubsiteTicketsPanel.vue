<template>
  <section v-show="visible" class="space-y-4" data-testid="subsite-panel-tickets">
    <div class="surface-card overflow-hidden">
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
          icon="i-lucide-plus"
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
            icon="i-lucide-check-circle-2"
            :loading="batchRunningTickets"
            :label="t('subsiteAdmin.batch.resolve')"
            data-testid="tickets-batch-resolve"
            @click="requestTicketsBatch('resolve')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="subtle"
            icon="i-lucide-lock"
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
              icon="i-lucide-message-circle"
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
          icon="i-lucide-messages-square"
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

      <UAlert
        v-if="activeTicket.status === 'closed'"
        color="neutral"
        variant="subtle"
        icon="i-lucide-lock"
        :title="t('subsiteAdmin.tickets.closedReplyHint')"
        data-testid="ticket-closed-reply-hint"
      />

      <form
        class="space-y-3 rounded-lg transition-colors"
        :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': replyDragging }"
        data-testid="ticket-reply-form"
        @submit.prevent="handleReplyTicket"
        @dragenter="onReplyDragEnter"
        @dragover="onReplyDragOver"
        @dragleave="onReplyDragLeave"
        @drop="onReplyDrop"
      >
        <div v-if="replyDragging" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
        <UTextarea
          v-model="ticketReplyText"
          :rows="3"
          class="w-full"
          maxlength="4000"
          :disabled="activeTicket.status === 'closed' || sendingTicketReply"
          :placeholder="t('subsiteAdmin.tickets.replyPlaceholder')"
          data-testid="ticket-reply-input"
          @paste="onReplyPaste"
        />
        <TicketImagePicker
          :items="replyTicketImages"
          :disabled="activeTicket.status === 'closed' || sendingTicketReply"
          data-testid="ticket-reply-image-picker"
          @select="files => uploadSubsiteTicketImages(replyTicketImages, replyUploadControllers, files)"
          @remove="id => removeSubsiteTicketImage(replyTicketImages, replyUploadControllers, id)"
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

  <Teleport to="body">
    <div
      v-if="ticketLightbox"
      class="ticket-lightbox"
      :style="{ zIndex: ticketLightboxZIndex }"
      role="dialog"
      aria-modal="true"
      :aria-label="ticketLightbox.attachment.file_name || t('tickets.imagePreview')"
      data-testid="subsite-ticket-lightbox"
      @click.self="closeTicketLightbox"
    >
      <div class="ticket-lightbox-inner">
        <div class="ticket-lightbox-bar">
          <span class="ticket-lightbox-caption">
            {{ ticketLightbox.attachment.file_name }}
            <small v-if="ticketLightbox.attachment.width && ticketLightbox.attachment.height">
              {{ ticketLightbox.attachment.width }}×{{ ticketLightbox.attachment.height }}
            </small>
          </span>
          <div class="ticket-lightbox-actions">
            <a
              ref="ticketLightboxDownloadRef"
              class="ticket-lightbox-btn"
              :href="ticketLightbox.url"
              :download="ticketLightbox.attachment.file_name || 'image'"
              :title="t('tickets.imageDownload')"
              :aria-label="t('tickets.imageDownload')"
              data-testid="subsite-ticket-lightbox-download"
            >
              <Icon name="download" size="sm" />
            </a>
            <button
              ref="ticketLightboxCloseRef"
              type="button"
              class="ticket-lightbox-btn"
              :title="t('tickets.imageClosePreview')"
              :aria-label="t('tickets.imageClosePreview')"
              data-testid="subsite-ticket-lightbox-close"
              @click="closeTicketLightbox"
            >
              <Icon name="x" size="sm" />
            </button>
          </div>
        </div>
        <img
          :src="ticketLightbox.url"
          :alt="ticketLightbox.attachment.file_name || t('tickets.imagePreview')"
        />
      </div>
    </div>
  </Teleport>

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
      :class="{ 'bg-primary/5 ring-1 ring-primary/40 p-2': createTicketDragging }"
      @submit.prevent="handleCreateTicket"
      @dragenter="onCreateTicketDragEnter"
      @dragover="onCreateTicketDragOver"
      @dragleave="onCreateTicketDragLeave"
      @drop="onCreateTicketDrop"
    >
      <div v-if="createTicketDragging" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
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
      <UFormField :label="t('subsiteAdmin.tickets.contentLabel')" :required="createTicketImages.length === 0">
        <UTextarea
          v-model="createTicketForm.content"
          :rows="4"
          class="w-full"
          maxlength="4000"
          :required="createTicketImages.length === 0"
          :placeholder="t('subsiteAdmin.tickets.contentPlaceholder')"
          data-testid="create-ticket-content-input"
          @paste="onCreateTicketPaste"
        />
      </UFormField>
      <UFormField :label="t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT })">
        <TicketImagePicker
          :items="createTicketImages"
          :disabled="creatingTicket"
          data-testid="create-ticket-image-picker"
          @select="files => uploadSubsiteTicketImages(createTicketImages, createUploadControllers, files)"
          @remove="id => removeSubsiteTicketImage(createTicketImages, createUploadControllers, id)"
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
import { computed, nextTick, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import TicketMessageImage from '@/components/tickets/TicketMessageImage.vue'
import {
  TICKET_IMAGE_MAX_COUNT,
  clearPendingImages,
  createObjectURLSafe,
  extractClipboardImages,
  hasDraggedFiles,
  hasErroredImages,
  hasUploadingImages,
  isTicketAbortError,
  readyAttachmentIDs,
  revokeObjectURLSafe,
  validateTicketImageFile,
  type PendingTicketImage,
} from '@/components/tickets/ticketImages'
import type { TicketAttachment } from '@/api/tickets'
import type { Column } from '@/components/common/types'
import '@/styles/tickets.css'
import { renderTicketMarkdown } from '@/utils/ticketMarkdown'
import { useAppStore } from '@/stores'
import { useClipboard } from '@/composables/useClipboard'
import { useDialogStack } from '@/composables/useDialogStack'
import { useTableSelection } from '@/composables/useTableSelection'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteTicketDetail,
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
const replyTicketImages = ref<PendingTicketImage[]>([])
const createTicketImages = ref<PendingTicketImage[]>([])
const replyUploadControllers = new Map<string, AbortController>()
const createUploadControllers = new Map<string, AbortController>()
const replyDragging = ref(false)
const createTicketDragging = ref(false)
let replyDragDepth = 0
let createDragDepth = 0
let ticketImageSeq = 0
let createTicketDialogSeq = 0
const ticketLightbox = ref<{ url: string; attachment: TicketAttachment } | null>(null)
const ticketLightboxDownloadRef = ref<HTMLAnchorElement | null>(null)
const ticketLightboxCloseRef = ref<HTMLButtonElement | null>(null)
let ticketLightboxPreviousFocus: HTMLElement | null = null
const {
  zIndex: ticketLightboxZIndex,
  open: openTicketLightboxLayer,
  close: closeTicketLightboxLayer,
} = useDialogStack(() => 70)

const canSubmitTicketReply = computed(() => {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return false
  if (hasUploadingImages(replyTicketImages.value) || hasErroredImages(replyTicketImages.value)) return false
  return ticketReplyText.value.trim().length > 0 || readyAttachmentIDs(replyTicketImages.value).length > 0
})

const canSubmitCreateTicket = computed(() => {
  if (creatingTicket.value || !createTicketForm.subject.trim()) return false
  if (hasUploadingImages(createTicketImages.value) || hasErroredImages(createTicketImages.value)) return false
  return createTicketForm.content.trim().length > 0 || readyAttachmentIDs(createTicketImages.value).length > 0
})

function onTicketLightboxKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    event.stopImmediatePropagation()
    closeTicketLightbox()
    return
  }
  if (event.key === 'Tab') {
    const focusables = [ticketLightboxDownloadRef.value, ticketLightboxCloseRef.value].filter(
      (el): el is HTMLAnchorElement | HTMLButtonElement => Boolean(el && el.isConnected),
    )
    if (!focusables.length) return
    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    const active = document.activeElement
    if (!focusables.includes(active as HTMLAnchorElement | HTMLButtonElement)) {
      event.preventDefault()
      ;(event.shiftKey ? last : first).focus()
      return
    }
    if (event.shiftKey && active === first) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && active === last) {
      event.preventDefault()
      first.focus()
    }
  }
}

function openTicketLightbox(payload: { url: string; attachment: TicketAttachment }) {
  ticketLightboxPreviousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  openTicketLightboxLayer()
  ticketLightbox.value = payload
  window.addEventListener('keydown', onTicketLightboxKeydown, true)
  void nextTick(() => {
    ticketLightboxCloseRef.value?.focus()
  })
}

function closeTicketLightbox() {
  const wasOpen = ticketLightbox.value !== null
  ticketLightbox.value = null
  window.removeEventListener('keydown', onTicketLightboxKeydown, true)
  closeTicketLightboxLayer()
  if (wasOpen && ticketLightboxPreviousFocus?.isConnected) {
    ticketLightboxPreviousFocus.focus()
  }
  ticketLightboxPreviousFocus = null
}

async function uploadSubsiteTicketImages(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  files: File[],
) {
  for (const file of files) {
    if (targetList.length >= TICKET_IMAGE_MAX_COUNT) {
      appStore.showError(t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
      break
    }
    const invalid = validateTicketImageFile(file)
    if (invalid === 'type') {
      appStore.showError(t('tickets.imageUnsupportedType'))
      continue
    }
    if (invalid === 'size') {
      appStore.showError(t('tickets.imageTooLarge'))
      continue
    }
    const localID = `subsite-ticket-img-${++ticketImageSeq}`
    const entry: PendingTicketImage = {
      localID,
      fileName: file.name || 'image.png',
      previewURL: createObjectURLSafe(file),
      status: 'uploading',
    }
    targetList.push(entry)
    const controller = new AbortController()
    controllers.set(localID, controller)
    void (async () => {
      try {
        const attachment = await subsiteAdminAPI.uploadTicketAttachment(file, controller.signal)
        if (controller.signal.aborted) {
          void subsiteAdminAPI.deletePendingTicketAttachment(attachment.id).catch(() => {})
          return
        }
        const live = targetList.find((item) => item.localID === localID)
        if (!live) {
          void subsiteAdminAPI.deletePendingTicketAttachment(attachment.id).catch(() => {})
          return
        }
        live.status = 'ready'
        live.attachment = attachment
      } catch (error) {
        if (controller.signal.aborted || isTicketAbortError(error)) return
        const live = targetList.find((item) => item.localID === localID)
        if (live) {
          live.status = 'error'
          live.error = extractSubsiteErrorMessage(error, t('tickets.imageUploadFailed'), t)
        }
      } finally {
        controllers.delete(localID)
      }
    })()
  }
}

function removeSubsiteTicketImage(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  localID: string,
) {
  controllers.get(localID)?.abort()
  controllers.delete(localID)
  const idx = targetList.findIndex((item) => item.localID === localID)
  if (idx === -1) return
  const [removed] = targetList.splice(idx, 1)
  revokeObjectURLSafe(removed.previewURL)
  if (removed.attachment?.id) {
    void subsiteAdminAPI.deletePendingTicketAttachment(removed.attachment.id).catch(() => {})
  }
}

function discardSubsitePendingImages(
  targetList: PendingTicketImage[],
  controllers: Map<string, AbortController>,
  deleteRemote: boolean,
) {
  for (const controller of controllers.values()) controller.abort()
  controllers.clear()
  if (deleteRemote) {
    for (const item of targetList) {
      if (item.attachment?.id) {
        void subsiteAdminAPI.deletePendingTicketAttachment(item.attachment.id).catch(() => {})
      }
    }
  }
  clearPendingImages(targetList)
}

function onReplyPaste(event: ClipboardEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return
  const files = extractClipboardImages(event)
  if (files.length) {
    event.preventDefault()
    void uploadSubsiteTicketImages(replyTicketImages.value, replyUploadControllers, files)
  }
}

function onCreateTicketPaste(event: ClipboardEvent) {
  if (creatingTicket.value) return
  const files = extractClipboardImages(event)
  if (files.length) {
    event.preventDefault()
    void uploadSubsiteTicketImages(createTicketImages.value, createUploadControllers, files)
  }
}

function onReplyDragEnter(event: DragEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value || !hasDraggedFiles(event)) return
  event.preventDefault()
  replyDragDepth += 1
  replyDragging.value = true
}

function onReplyDragOver(event: DragEvent) {
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value || !hasDraggedFiles(event)) return
  event.preventDefault()
}

function onReplyDragLeave(event: DragEvent) {
  if (!hasDraggedFiles(event)) return
  replyDragDepth = Math.max(0, replyDragDepth - 1)
  if (replyDragDepth === 0) replyDragging.value = false
}

function onReplyDrop(event: DragEvent) {
  replyDragDepth = 0
  replyDragging.value = false
  if (!activeTicket.value || activeTicket.value.status === 'closed' || sendingTicketReply.value) return
  const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
  if (!files.length) return
  event.preventDefault()
  void uploadSubsiteTicketImages(replyTicketImages.value, replyUploadControllers, files)
}

function onCreateTicketDragEnter(event: DragEvent) {
  if (creatingTicket.value || !hasDraggedFiles(event)) return
  event.preventDefault()
  createDragDepth += 1
  createTicketDragging.value = true
}

function onCreateTicketDragOver(event: DragEvent) {
  if (creatingTicket.value || !hasDraggedFiles(event)) return
  event.preventDefault()
}

function onCreateTicketDragLeave(event: DragEvent) {
  if (!hasDraggedFiles(event)) return
  createDragDepth = Math.max(0, createDragDepth - 1)
  if (createDragDepth === 0) createTicketDragging.value = false
}

function onCreateTicketDrop(event: DragEvent) {
  createDragDepth = 0
  createTicketDragging.value = false
  if (creatingTicket.value) return
  const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
  if (!files.length) return
  event.preventDefault()
  void uploadSubsiteTicketImages(createTicketImages.value, createUploadControllers, files)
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
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
  createDragDepth = 0
  createTicketDragging.value = false
  createTicketForm.subject = prefill?.subject ?? ''
  createTicketForm.content = prefill?.content ?? ''
  createTicketOpen.value = true
}

function closeCreateTicketDialog() {
  createTicketDialogSeq += 1
  createTicketOpen.value = false
  createDragDepth = 0
  createTicketDragging.value = false
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
}

async function handleCreateTicket() {
  const subject = createTicketForm.subject.trim()
  const content = createTicketForm.content.trim()
  const attachmentIDs = readyAttachmentIDs(createTicketImages.value)
  if (!subject || (!content && attachmentIDs.length === 0)) return
  if (hasUploadingImages(createTicketImages.value) || hasErroredImages(createTicketImages.value)) return
  const dialogSeq = createTicketDialogSeq
  creatingTicket.value = true
  try {
    await subsiteAdminAPI.createTicket({
      subject,
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (createTicketDialogSeq === dialogSeq) {
      discardSubsitePendingImages(createTicketImages.value, createUploadControllers, false)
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

async function ensureLoaded() {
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
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  replyDragDepth = 0
  replyDragging.value = false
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
  replyDragDepth = 0
  replyDragging.value = false
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  ticketDetailOpen.value = false
  ticketDetailLoading.value = false
  activeTicket.value = null
}

async function handleReplyTicket() {
  if (!activeTicket.value || activeTicket.value.status === 'closed') return
  const content = ticketReplyText.value.trim()
  const attachmentIDs = readyAttachmentIDs(replyTicketImages.value)
  if (!content && attachmentIDs.length === 0) return
  if (hasUploadingImages(replyTicketImages.value) || hasErroredImages(replyTicketImages.value)) return
  const targetTicketId = activeTicket.value.id
  sendingTicketReply.value = true
  try {
    const msg = await subsiteAdminAPI.replyTicket(targetTicketId, {
      content,
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    if (activeTicket.value?.id === targetTicketId) {
      discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, false)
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

onUnmounted(() => {
  closeTicketLightbox()
  discardSubsitePendingImages(replyTicketImages.value, replyUploadControllers, true)
  discardSubsitePendingImages(createTicketImages.value, createUploadControllers, true)
})

defineExpose({
  ensureLoaded,
  reload: loadTickets,
  openCreateDialog: openCreateTicketDialog,
})
</script>

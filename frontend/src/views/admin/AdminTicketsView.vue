<template>
  <TicketsView
    ref="workspaceRef"
    :admin="true"
    :workspace-options="workspaceOptions"
    :allow-recall="!isSubsiteTicket"
    :mutations-locked="isSubsiteActionLocked"
    :composer-guarded="isSubsiteTicket && !isSubsiteActionLocked"
    :has-extra-filters="activeScope === 'subsite' && Boolean(selectedSubsiteID)"
    :empty-message-key-override="activeScope === 'subsite' ? 'admin.tickets.emptySubsite' : ''"
    @ticket-selected="onTicketSelected"
    @detail-change="onDetailChange"
    @reset-extra-filters="onResetExtraFilters"
    @ticket-mutated="lockSubsiteActions"
  >
    <template #header-actions>
      <button class="ticket-button ticket-button-primary" type="button" @click="openProactive">
        <Icon name="plus" size="sm" />{{ t('tickets.proactiveNew') }}
      </button>
    </template>

    <template #after-heading>
      <div v-if="subsiteEnabled" class="tickets-scope-bar" data-testid="tickets-scope-bar">
        <div
          role="tablist"
          :aria-label="t('tickets.adminTitle')"
          class="inline-flex w-fit items-center gap-1 rounded-xl bg-elevated/80 p-1 ring-1 ring-inset ring-default"
        >
          <button
            type="button"
            role="tab"
            :aria-selected="activeScope === 'main'"
            data-testid="tickets-scope-main"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors"
            :class="activeScope === 'main'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default/70'
              : 'text-muted hover:text-highlighted'"
            @click="setAdminScope('main')"
          >
            <Icon name="home" size="xs" :class="activeScope === 'main' ? 'text-primary' : 'text-muted'" />
            <span>{{ t('admin.tickets.scopeTabs.main') }}</span>
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="activeScope === 'subsite'"
            data-testid="tickets-scope-subsite"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors"
            :class="activeScope === 'subsite'
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default/70'
              : 'text-muted hover:text-highlighted'"
            @click="setAdminScope('subsite')"
          >
            <Icon name="globe" size="xs" :class="activeScope === 'subsite' ? 'text-amber-500' : 'text-muted'" />
            <span>{{ t('admin.tickets.scopeTabs.subsite') }}</span>
          </button>
        </div>
        <div class="tickets-scope-hint">
          <Icon
            :name="activeScope === 'main' ? 'shield' : 'exclamationTriangle'"
            size="xs"
            :class="activeScope === 'main' ? 'text-emerald-500' : 'text-amber-500'"
          />
          <span>{{ activeScope === 'main' ? t('admin.tickets.scopeHintMain') : t('admin.tickets.scopeHintSubsite') }}</span>
        </div>
      </div>
    </template>

    <template #list-filters>
      <Select
        v-if="activeScope === 'subsite'"
        v-model="selectedSubsiteID"
        :options="subsiteFilterOptions"
        searchable
        :search-placeholder="t('admin.tickets.searchSubsitePlaceholder')"
        :aria-label="t('admin.tickets.subsiteOwnerLabel')"
        size="sm"
        class="min-w-36 flex-1 max-sm:[&_button]:min-h-[42px]"
        data-testid="tickets-subsite-filter"
      />
    </template>

    <template #item-badge="{ item }">
      <span
        v-if="item.subsite_id && item.subsite_id > 0"
        class="ticket-subsite-pill"
        data-testid="ticket-list-subsite-badge"
        :title="formatTicketSubsiteLabel(item)"
      >
        <span>{{ t('admin.tickets.subsiteBadgePrefix') }} · {{ formatTicketSubsiteShort(item) }}</span>
      </span>
    </template>

    <template #detail-badge="{ ticket }">
      <span
        v-if="ticket.subsite_id && ticket.subsite_id > 0"
        class="ticket-subsite-pill ticket-subsite-pill-detail"
        data-testid="ticket-detail-subsite-badge"
        :title="formatTicketSubsiteLabel(ticket)"
      >
        <Icon name="globe" size="xs" />
        <span>{{ t('admin.tickets.subsiteBadgePrefix') }} · {{ formatTicketSubsiteLabel(ticket) }}</span>
      </span>
    </template>

    <template #requester-extra="{ ticket }">
      <div v-if="ticket.subsite_id && ticket.subsite_id > 0" class="ticket-requester-subsite">
        <dt>{{ t('admin.tickets.subsiteOwnerLabel') }}</dt>
        <dd>{{ formatTicketSubsiteLabel(ticket) }}</dd>
      </div>
    </template>

    <template #detail-banner="{ ticket }">
      <div
        v-if="ticket.subsite_id && ticket.subsite_id > 0"
        class="ticket-subsite-banner"
        data-testid="ticket-subsite-warning"
        role="alert"
      >
        <Icon name="exclamationTriangle" size="sm" />
        <div class="ticket-subsite-banner-body">
          <strong>{{ t('admin.tickets.subsiteBannerTitle', { name: formatTicketSubsiteLabel(ticket) }) }}</strong>
          <p>{{ t('admin.tickets.subsiteBannerDesc') }}</p>
        </div>
      </div>
    </template>

    <template #locked-footer>
      <footer class="ticket-subsite-lock-bar" data-testid="ticket-subsite-reply-lock">
        <div class="ticket-subsite-lock-copy">
          <Icon name="lock" size="sm" />
          <div class="min-w-0">
            <strong>{{ t('admin.tickets.subsiteReplyLockedTitle') }}</strong>
            <p>{{ t('admin.tickets.subsiteReplyLockedDesc') }}</p>
          </div>
        </div>
        <button
          type="button"
          class="ticket-button ticket-subsite-unlock-button"
          data-testid="ticket-subsite-unlock-btn"
          @click="unlockSubsiteActions"
        >
          <Icon name="exclamationTriangle" size="sm" />
          <span>{{ t('admin.tickets.subsiteReplyUnlock') }}</span>
        </button>
      </footer>
    </template>

    <template #composer-top="{ ticket }">
      <div
        v-if="ticket.subsite_id && ticket.subsite_id > 0"
        class="ticket-subsite-unlocked-bar"
        data-testid="ticket-subsite-unlocked-bar"
      >
        <span class="ticket-subsite-unlocked-text">
          <Icon name="exclamationTriangle" size="xs" />
          <span>{{ t('admin.tickets.subsiteReplyUnlockedNotice', { name: formatTicketSubsiteLabel(ticket) }) }}</span>
        </span>
        <button
          type="button"
          class="ticket-text-button ticket-subsite-relock-button"
          data-testid="ticket-subsite-relock-btn"
          @click="lockSubsiteActions"
        >
          {{ t('admin.tickets.subsiteReplyRelock') }}
        </button>
      </div>
    </template>

    <template #dialogs>
      <BaseDialog
        :show="proactiveOpen"
        :title="t('tickets.proactiveTitle')"
        width="normal"
        :close-on-escape="!proactiveSending"
        :show-close-button="!proactiveSending"
        @close="closeProactive"
      >
        <form
          id="proactive-ticket-form"
          class="ticket-create-form"
          :class="{ 'drag-over': proactiveUpload.dragging.value }"
          @submit.prevent="submitProactiveTicket"
          @dragenter="proactiveUpload.onDragEnter"
          @dragover="proactiveUpload.onDragOver"
          @dragleave="proactiveUpload.onDragLeave"
          @drop="proactiveUpload.onDrop"
        >
          <div v-if="proactiveUpload.dragging.value" class="ticket-composer-drop-hint">{{ t('tickets.imageDropHint') }}</div>
          <div class="ticket-create-note"><Icon name="infoCircle" size="sm" />{{ t('tickets.proactiveHint') }}</div>
          <label for="proactive-user">
            {{ t('tickets.proactiveUser') }}
            <input
              id="proactive-user"
              v-model="proactiveUserSearch"
              class="input"
              maxlength="120"
              :placeholder="t('tickets.proactiveUserPlaceholder')"
              :disabled="proactiveSending"
              autocomplete="off"
              @input="onProactiveSearchInput"
            />
          </label>
          <div v-if="proactiveSearching" class="px-3 py-2 text-sm text-muted">{{ t('tickets.proactiveSearching') }}</div>
          <div
            v-else-if="proactiveUsers.length"
            class="max-h-56 overflow-y-auto overscroll-contain rounded-lg border border-default bg-default divide-y divide-default shadow-(--app-shadow-popover)"
          >
            <button
              v-for="candidate in proactiveUsers"
              :key="candidate.id"
              type="button"
              class="flex min-h-11 w-full items-center justify-between gap-3 px-3 py-2 text-left text-sm transition-colors hover:bg-elevated active:bg-elevated focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-primary"
              @click="pickProactiveUser(candidate)"
            >
              <span class="min-w-0 flex-1">
                <strong class="block truncate text-highlighted">{{ candidate.username || '#' + candidate.id }}</strong>
                <span class="block truncate text-xs text-muted">{{ candidate.email }}</span>
              </span>
              <span class="flex shrink-0 items-center gap-1.5">
                <span v-if="candidate.subsite_id && candidate.subsite_id > 0" class="ticket-subsite-pill" data-testid="proactive-candidate-subsite-badge">
                  <span>{{ t('admin.tickets.proactiveSubsiteBadge', { id: candidate.subsite_id }) }}</span>
                </span>
                <span class="text-xs tabular-nums text-dimmed">#{{ candidate.id }}</span>
              </span>
            </button>
          </div>
          <p v-else-if="proactiveSearched && proactiveUserSearch.trim()" class="px-3 text-sm text-muted">{{ t('tickets.proactiveNoUsers') }}</p>
          <p v-if="proactiveUser" class="text-sm text-success">{{ t('tickets.proactiveSelected', { user: proactiveUser.username || '#' + proactiveUser.id, email: proactiveUser.email }) }}</p>
          <div
            v-if="proactiveUser && proactiveUser.subsite_id && proactiveUser.subsite_id > 0"
            class="ticket-create-note ticket-create-note-warning"
            data-testid="proactive-subsite-warning"
            role="alert"
          >
            <Icon name="exclamationTriangle" size="sm" />
            <span>{{ t('admin.tickets.proactiveSubsiteWarning', { id: proactiveUser.subsite_id }) }}</span>
          </div>
          <label for="proactive-subject">
            {{ t('tickets.proactiveSubject') }}
            <input
              id="proactive-subject"
              v-model="proactiveSubject"
              class="input"
              maxlength="160"
              :placeholder="t('tickets.proactiveSubjectPlaceholder')"
              :disabled="proactiveSending"
            />
          </label>
          <label for="proactive-content">
            {{ t('tickets.proactiveContent') }}
            <textarea
              id="proactive-content"
              v-model="proactiveContent"
              class="input"
              rows="6"
              maxlength="10000"
              :required="proactiveUpload.images.length === 0"
              :placeholder="t('tickets.proactiveContentPlaceholder')"
              :disabled="proactiveSending"
              @paste="proactiveUpload.onPaste"
            ></textarea>
          </label>
          <div class="ticket-modal-attachments">
            <span class="ticket-modal-attachments-label">{{ t('tickets.imagesLabel', { max: TICKET_IMAGE_MAX_COUNT }) }}</span>
            <TicketImagePicker
              :items="proactiveUpload.images"
              :disabled="proactiveSending"
              @select="proactiveUpload.uploadFiles"
              @remove="proactiveUpload.removeImage"
            />
          </div>
          <span class="ticket-character-count">{{ proactiveContent.length }} / 10000</span>
        </form>
        <template #footer>
          <button class="btn btn-secondary" type="button" :disabled="proactiveSending" @click="closeProactive">{{ t('tickets.cancel') }}</button>
          <button class="btn btn-primary" type="submit" form="proactive-ticket-form" :disabled="proactiveSending || !canSubmitProactive">
            <Icon :name="proactiveSending ? 'refresh' : 'arrowUp'" size="sm" :class="{ 'animate-spin motion-reduce:animate-none': proactiveSending }" />{{ t('tickets.proactiveSend') }}
          </button>
        </template>
      </BaseDialog>
    </template>
  </TicketsView>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import TicketsView from '@/views/TicketsView.vue'
import Icon from '@/components/icons/Icon.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import TicketImagePicker from '@/components/tickets/TicketImagePicker.vue'
import { TICKET_IMAGE_MAX_COUNT } from '@/components/tickets/ticketImages'
import { useTicketImageUpload } from '@/composables/useTicketImageUpload'
import type { TicketWorkspaceOptions } from '@/composables/useTicketWorkspace'
import { ticketsAPI, type Ticket, type TicketDetail } from '@/api/tickets'
import { listSubsites, type AdminSubsiteItem } from '@/api/admin/subsites'
import { usersAPI } from '@/api/admin/users'
import type { AdminUser } from '@/types'
import { extractI18nErrorMessage } from '@/utils/apiError'
import '@/styles/admin-tickets.css'

const { t } = useI18n()
const app = useAppStore()
const subsiteEnabled = computed(() => app.subsiteEnabled === true)
const workspaceRef = ref<InstanceType<typeof TicketsView> | null>(null)

const activeScope = ref<'main' | 'subsite'>('main')
const selectedSubsiteID = ref('')
const adminSubsites = ref<AdminSubsiteItem[]>([])
const adminSubsitesLoaded = ref(false)
let inflightSubsitesPromise: Promise<void> | null = null

const currentDetail = ref<TicketDetail | null>(null)
const subsiteActionsUnlocked = ref(false)

const parsedSubsiteID = computed<number | undefined>(() => {
  if (activeScope.value !== 'subsite' || !selectedSubsiteID.value) return undefined
  const n = Number(selectedSubsiteID.value)
  return Number.isInteger(n) && n > 0 ? n : undefined
})

const workspaceOptions: TicketWorkspaceOptions = {
  getExtraListParams: () => ({
    scope: activeScope.value,
    ...(parsedSubsiteID.value ? { subsite_id: parsedSubsiteID.value } : {}),
  }),
  getExtraStatsParams: () => ({
    scope: activeScope.value,
    ...(parsedSubsiteID.value ? { subsite_id: parsedSubsiteID.value } : {}),
  }),
  matchesActiveScope: (ticket: Ticket) => {
    const sid = Number(ticket.subsite_id || 0)
    if (activeScope.value === 'subsite') {
      return sid > 0 && (!parsedSubsiteID.value || sid === parsedSubsiteID.value)
    }
    return sid <= 0
  },
  isReadOnly: () => isSubsiteActionLocked.value,
}

const subsiteFilterOptions = computed(() => [
  { value: '', label: t('admin.tickets.allSubsites') },
  ...adminSubsites.value.map((sub) => {
    const primaryDomain =
      sub.domains?.find((d) => d.status === 'active' && d.is_primary)?.domain ||
      sub.domains?.find((d) => d.status === 'active')?.domain ||
      sub.domains?.[0]?.domain ||
      ''
    const displayName = sub.site_name?.trim() || primaryDomain || `#${sub.id}`
    return {
      value: String(sub.id),
      label: primaryDomain && sub.site_name?.trim() ? `#${sub.id} ${displayName} · ${primaryDomain}` : `#${sub.id} ${displayName}`,
    }
  }),
])

function ensureAdminSubsitesLoaded(): Promise<void> {
  if (!subsiteEnabled.value) return Promise.resolve()
  if (adminSubsitesLoaded.value) return Promise.resolve()
  if (inflightSubsitesPromise) return inflightSubsitesPromise
  inflightSubsitesPromise = (async () => {
    try {
      const collected: AdminSubsiteItem[] = []
      const pageSize = 100
      for (let page = 1; page <= 5; page += 1) {
        const res = await listSubsites({ page, page_size: pageSize })
        const pageItems = res.items || []
        collected.push(...pageItems)
        if (pageItems.length < pageSize || (res.pages && page >= res.pages)) break
      }
      adminSubsites.value = collected
      adminSubsitesLoaded.value = true
    } catch (error) {
      console.error('Failed to load subsites for ticket scope filter:', error)
    } finally {
      inflightSubsitesPromise = null
    }
  })()
  return inflightSubsitesPromise
}

function formatTicketSubsiteLabel(ticket: Pick<Ticket, 'subsite_id' | 'subsite_name' | 'subsite_domain'>): string {
  const sid = Number(ticket.subsite_id || 0)
  if (sid <= 0) return ''
  const name = (ticket.subsite_name || '').trim()
  const domain = (ticket.subsite_domain || '').trim()
  if (name && domain) return `#${sid} ${name} (${domain})`
  if (name) return `#${sid} ${name}`
  if (domain) return `#${sid} ${domain}`
  return `#${sid}`
}

function formatTicketSubsiteShort(ticket: Pick<Ticket, 'subsite_id' | 'subsite_name' | 'subsite_domain'>): string {
  const sid = Number(ticket.subsite_id || 0)
  if (sid <= 0) return ''
  const name = (ticket.subsite_name || '').trim()
  const domain = (ticket.subsite_domain || '').trim()
  if (name) return `#${sid} ${name}`
  if (domain) return `#${sid} ${domain}`
  return `#${sid}`
}

const isSubsiteTicket = computed(() => Number(currentDetail.value?.ticket.subsite_id || 0) > 0)
const isSubsiteActionLocked = computed(() => isSubsiteTicket.value && !subsiteActionsUnlocked.value)

function unlockSubsiteActions() {
  subsiteActionsUnlocked.value = true
  void nextTick(() => workspaceRef.value?.focusReplyInput())
}

function lockSubsiteActions() {
  subsiteActionsUnlocked.value = false
}

function onTicketSelected() {
  subsiteActionsUnlocked.value = false
}

function onDetailChange(next: TicketDetail | null) {
  currentDetail.value = next
}

function onResetExtraFilters() {
  if (selectedSubsiteID.value) {
    selectedSubsiteID.value = ''
  }
}

function setAdminScope(scope: 'main' | 'subsite') {
  if (scope === 'subsite' && !subsiteEnabled.value) return
  if (activeScope.value === scope) return
  subsiteActionsUnlocked.value = false
  activeScope.value = scope
  if (scope === 'main') {
    selectedSubsiteID.value = ''
  } else {
    void ensureAdminSubsitesLoaded()
  }
  // Only close the detail pane if it has already loaded and belongs to the opposite scope.
  if (currentDetail.value) {
    const currentIsSubsite = Number(currentDetail.value.ticket.subsite_id || 0) > 0
    if ((scope === 'main' && currentIsSubsite) || (scope === 'subsite' && !currentIsSubsite)) {
      void workspaceRef.value?.back()
    }
  }
}

let suppressSubsiteDetailDismiss = false

watch(
  selectedSubsiteID,
  () => {
    if (suppressSubsiteDetailDismiss || activeScope.value !== 'subsite') return
    const targetSubsiteID = parsedSubsiteID.value
    if (!targetSubsiteID || !currentDetail.value) return
    const detailSubsiteID = Number(currentDetail.value.ticket.subsite_id || 0)
    if (detailSubsiteID !== targetSubsiteID) {
      subsiteActionsUnlocked.value = false
      void workspaceRef.value?.back()
    }
  },
  { flush: 'sync' },
)

watch([activeScope, selectedSubsiteID], () => {
  void workspaceRef.value?.reloadList()
})

watch(subsiteEnabled, (enabled) => {
  if (!enabled && activeScope.value !== 'main') {
    setAdminScope('main')
  }
})

// ===== Proactive Contact Dialog =====
const adminTicketsAPI = ticketsAPI(true)
const proactiveOpen = ref(false)
const proactiveUserSearch = ref('')
const proactiveUsers = ref<AdminUser[]>([])
const proactiveSearched = ref(false)
const proactiveSearching = ref(false)
const proactiveUser = ref<AdminUser | null>(null)
const proactiveSubject = ref('')
const proactiveContent = ref('')
const proactiveSending = ref(false)
let proactiveSearchTimer: number | undefined
let proactiveSearchSeq = 0

const proactiveUpload = useTicketImageUpload({
  upload: (file: File, signal: AbortSignal) => adminTicketsAPI.uploadAttachment(file, signal),
  deletePending: (id: number) => adminTicketsAPI.deletePendingAttachment?.(id) ?? Promise.resolve(),
  t: (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
  onError: (message: string) => app.showError(message),
  formatError: (error: unknown, fallback: string) => extractI18nErrorMessage(error, t, 'tickets.errors', fallback),
  isDisabled: () => proactiveSending.value,
})

const canSubmitProactive = computed(() =>
  !proactiveUpload.hasUploading.value &&
  !proactiveUpload.hasErrored.value &&
  Boolean(proactiveUser.value) &&
  (Boolean(proactiveContent.value.trim()) || proactiveUpload.readyIds.value.length > 0),
)

function openProactive() {
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveOpen.value = true
  proactiveUsers.value = []
  proactiveSearched.value = false
  proactiveSearching.value = false
}

function closeProactive() {
  if (!proactiveSending.value) {
    window.clearTimeout(proactiveSearchTimer)
    proactiveSearchSeq += 1
    proactiveOpen.value = false
    proactiveSearching.value = false
    proactiveUpload.resetDrag()
  }
}

function onProactiveSearchInput() {
  proactiveUser.value = null
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveSearching.value = false
  proactiveSearchTimer = window.setTimeout(() => void searchProactiveUsers(), 300)
}

async function searchProactiveUsers() {
  const seq = ++proactiveSearchSeq
  const query = proactiveUserSearch.value.trim()
  proactiveSearched.value = false
  if (!query) {
    proactiveUsers.value = []
    proactiveSearching.value = false
    return
  }
  proactiveSearching.value = true
  try {
    const result = await usersAPI.list(1, 10, { search: query })
    if (seq !== proactiveSearchSeq || !proactiveOpen.value) return
    proactiveUsers.value = result.items || []
    proactiveSearched.value = true
  } catch {
    if (seq !== proactiveSearchSeq || !proactiveOpen.value) return
    proactiveUsers.value = []
  } finally {
    if (seq === proactiveSearchSeq) {
      proactiveSearching.value = false
    }
  }
}

function pickProactiveUser(user: AdminUser) {
  window.clearTimeout(proactiveSearchTimer)
  proactiveSearchSeq += 1
  proactiveUser.value = user
  proactiveUserSearch.value = `${user.username || '#' + user.id}${user.email ? ' · ' + user.email : ''}`
  proactiveUsers.value = []
  proactiveSearched.value = false
  proactiveSearching.value = false
}

async function submitProactiveTicket() {
  if (!proactiveUser.value) {
    app.showError(t('tickets.proactiveSelectUser'))
    return
  }
  if (proactiveUpload.hasUploading.value) {
    app.showError(t('tickets.imageUploadingWait'))
    return
  }
  if (proactiveUpload.hasErrored.value) {
    app.showError(t('tickets.imageRemoveFailedFirst'))
    return
  }
  const attachmentIDs = proactiveUpload.readyIds.value
  if (!proactiveContent.value.trim() && attachmentIDs.length === 0) {
    app.showError(t('tickets.proactiveContentRequired'))
    return
  }
  proactiveSending.value = true
  try {
    const created = await adminTicketsAPI.proactiveCreate({
      user_id: proactiveUser.value.id,
      subject: proactiveSubject.value.trim(),
      content: proactiveContent.value.trim(),
      ...(attachmentIDs.length ? { attachment_ids: attachmentIDs } : {}),
    })
    proactiveOpen.value = false
    proactiveUser.value = null
    proactiveUserSearch.value = ''
    proactiveUsers.value = []
    proactiveSubject.value = ''
    proactiveContent.value = ''
    proactiveUpload.discardAll(false)

    const targetSubsiteID = Number(created?.ticket?.subsite_id || 0)
    const nextScope: 'main' | 'subsite' = subsiteEnabled.value && targetSubsiteID > 0 ? 'subsite' : 'main'
    const nextSubsiteFilter =
      nextScope === 'subsite' && selectedSubsiteID.value && Number(selectedSubsiteID.value) !== targetSubsiteID
        ? String(targetSubsiteID)
        : nextScope === 'main'
          ? ''
          : selectedSubsiteID.value
    const scopeChanged = activeScope.value !== nextScope || selectedSubsiteID.value !== nextSubsiteFilter
    if (nextScope === 'subsite') {
      void ensureAdminSubsitesLoaded()
    }
    if (scopeChanged) {
      suppressSubsiteDetailDismiss = true
      try {
        activeScope.value = nextScope
        selectedSubsiteID.value = nextSubsiteFilter
      } finally {
        suppressSubsiteDetailDismiss = false
      }
    } else {
      await workspaceRef.value?.refresh(true)
    }
    if (created?.ticket?.id) {
      await workspaceRef.value?.select(created.ticket.id)
    }
    app.showSuccess(t('tickets.proactiveCreated'))
  } catch (error) {
    app.showError(extractI18nErrorMessage(error, t, 'tickets.errors', t('tickets.failed')))
  } finally {
    proactiveSending.value = false
  }
}

onBeforeUnmount(() => {
  proactiveSearchSeq += 1
  window.clearTimeout(proactiveSearchTimer)
})
</script>

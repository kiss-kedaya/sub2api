<template>
  <div>
    <!-- 铃铛按钮 -->
    <UButton
      color="neutral"
      variant="ghost"
      square
      class="max-md:min-h-11 max-md:min-w-11"
      :aria-label="t('announcements.title')"
      @click="() => openModal()"
    >
      <UChip color="error" :show="totalUnreadCount > 0" inset>
        <UIcon name="i-lucide-bell" class="size-5 shrink-0" />
      </UChip>
    </UButton>

    <!-- 公告与分组订阅通知抽屉 -->
    <USlideover
      v-model:open="isModalOpen"
      :title="t('announcements.title')"
      :description="activeUnreadCount > 0 ? `${activeUnreadCount} ${t('announcements.unread')}` : undefined"
      :ui="{ content: 'max-w-[min(28rem,100vw)]', header: 'pe-14 sm:pe-14', wrapper: 'min-w-0 flex-1', body: 'pb-[max(1.5rem,env(safe-area-inset-bottom))]' }"
    >
      <template #actions>
        <UButton
          v-if="activeUnreadCount > 0"
          color="neutral"
          variant="subtle"
          size="sm"
          icon="i-lucide-check-check"
          :label="t('announcements.markAllRead')"
          :disabled="activeTab === 'announcements' ? loading : groupWatchLoading"
          @click="() => markActiveAllRead()"
        />
      </template>

      <template #body>
        <!-- 分区切换：站点公告 / 分组订阅 -->
        <UTabs
          v-model="activeTab"
          :items="bellTabItems"
          color="neutral"
          variant="pill"
          size="sm"
          class="w-full"
          :ui="{
            list: 'mb-4 grid w-full grid-cols-2 rounded-xl bg-elevated p-1',
            indicator: 'rounded-lg bg-default shadow-xs ring-1 ring-default',
            trigger: 'justify-center gap-1.5 text-xs data-[state=active]:text-highlighted data-[state=inactive]:text-muted hover:data-[state=inactive]:not-disabled:text-highlighted',
          }"
          data-test="bell-tabs"
          @update:model-value="onTabChange"
        >
          <template #announcements>
            <!-- Loading -->
            <div
              v-if="loading && announcements.length === 0"
              class="space-y-3 py-2"
              data-test="announcements-skeleton"
              aria-busy="true"
            >
              <div v-for="n in 3" :key="n" class="flex items-start gap-3 px-1 py-2">
                <USkeleton class="size-9 shrink-0 rounded-full" />
                <div class="min-w-0 flex-1 space-y-2">
                  <div class="flex items-center justify-between gap-3">
                    <USkeleton class="h-4 w-3/5" />
                    <USkeleton class="h-3 w-12" />
                  </div>
                  <USkeleton class="h-3.5 w-4/5" />
                </div>
              </div>
            </div>

            <!-- Failure: keep it visible instead of falling back to an empty timeline -->
            <UAlert
              v-else-if="listError"
              color="error"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :title="t('announcements.loadFailed')"
              data-test="announcements-error"
            >
              <template #actions>
                <UButton
                  color="neutral"
                  variant="subtle"
                  size="xs"
                  icon="i-lucide-refresh-cw"
                  :label="t('common.tryAgain')"
                  @click="() => retryList()"
                />
              </template>
            </UAlert>

            <!-- Announcements List -->
            <div v-else-if="announcements.length > 0" class="-mx-3 -my-3 space-y-0.5">
              <UButton
                v-for="item in announcements"
                :key="item.id"
                color="neutral"
                variant="ghost"
                block
                class="justify-start gap-3 px-3 py-2.5 text-left font-normal hover:bg-elevated/50"
                data-test="announcement-row"
                @click="() => openDetail(item)"
              >
                <UChip color="error" :show="!item.read_at" inset>
                  <UAvatar
                    :icon="item.read_at ? 'i-lucide-megaphone' : 'i-lucide-bell-ring'"
                    size="md"
                    :ui="{ root: item.read_at ? 'bg-elevated' : 'bg-primary/10', icon: item.read_at ? 'text-dimmed' : 'text-primary' }"
                  />
                </UChip>
                <div class="min-w-0 flex-1 text-sm">
                  <p class="flex items-center justify-between gap-3">
                    <span class="truncate font-medium text-highlighted">{{ item.title }}</span>
                    <time class="shrink-0 text-xs text-muted tabular-nums">{{ formatRelativeTime(item.created_at) }}</time>
                  </p>
                  <p class="truncate text-dimmed">{{ rowExcerpt(item) }}</p>
                </div>
              </UButton>
            </div>

            <!-- Empty State -->
            <EmptyState
              v-else
              :title="t('announcements.empty')"
              :description="t('announcements.emptyDescription')"
            />
          </template>

          <template #group_watch>
            <div
              v-if="groupWatchLoading && groupWatchNotifications.length === 0"
              class="space-y-3 py-2"
              data-test="group-watch-skeleton"
              aria-busy="true"
            >
              <div v-for="n in 3" :key="n" class="flex items-start gap-3 px-1 py-2">
                <USkeleton class="size-9 shrink-0 rounded-xl" />
                <div class="min-w-0 flex-1 space-y-2">
                  <div class="flex items-center justify-between gap-3">
                    <USkeleton class="h-4 w-3/5" />
                    <USkeleton class="h-3 w-12" />
                  </div>
                  <USkeleton class="h-3.5 w-4/5" />
                </div>
              </div>
            </div>

            <UAlert
              v-else-if="groupWatchError"
              color="error"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :title="t('announcements.groupWatchLoadFailed')"
              data-test="group-watch-error"
            >
              <template #actions>
                <UButton
                  color="neutral"
                  variant="subtle"
                  size="xs"
                  icon="i-lucide-refresh-cw"
                  :label="t('common.tryAgain')"
                  @click="() => retryGroupWatchList()"
                />
              </template>
            </UAlert>

            <div v-else-if="groupWatchNotifications.length > 0" class="-mx-2 space-y-1.5">
              <UButton
                v-for="item in groupWatchNotifications"
                :key="item.id"
                color="neutral"
                variant="ghost"
                block
                class="items-start justify-start gap-3 rounded-xl px-3 py-2.5 text-left font-normal hover:bg-elevated/60"
                :class="!item.read_at ? 'bg-primary/[0.04]' : ''"
                data-test="group-watch-row"
                @click="() => openGroupWatchItem(item)"
              >
                <UChip color="error" :show="!item.read_at" inset>
                  <span
                    class="grid size-9 shrink-0 place-items-center rounded-xl"
                    :class="groupWatchEventIconClass(item.event_type)"
                  >
                    <UIcon :name="groupWatchEventIcon(item.event_type)" class="size-4" />
                  </span>
                </UChip>
                <div class="min-w-0 flex-1 text-sm">
                  <p class="flex items-center justify-between gap-2">
                    <span class="truncate font-medium text-highlighted">{{ item.title }}</span>
                    <time class="shrink-0 text-xs text-muted tabular-nums">{{ formatRelativeTime(item.created_at) }}</time>
                  </p>
                  <p class="mt-0.5 whitespace-pre-line break-words text-xs leading-relaxed text-muted">{{ item.content }}</p>
                </div>
              </UButton>

              <div class="pt-2 text-center">
                <UButton
                  color="neutral"
                  variant="subtle"
                  size="xs"
                  icon="i-lucide-activity"
                  :label="t('announcements.goToChannelStatus')"
                  @click="() => goToChannelStatus()"
                />
              </div>
            </div>

            <EmptyState
              v-else
              :title="t('announcements.groupWatchEmpty')"
              :description="t('announcements.groupWatchEmptyDescription')"
            >
              <template #action>
                <UButton
                  color="primary"
                  variant="soft"
                  size="sm"
                  icon="i-lucide-activity"
                  :label="t('announcements.goToChannelStatus')"
                  @click="() => goToChannelStatus()"
                />
              </template>
            </EmptyState>
          </template>
        </UTabs>
      </template>
    </USlideover>

    <!-- 公告详情：点开才拉正文 -->
    <UModal
      v-model:open="detailModalOpen"
      :title="selectedAnnouncement?.title"
      :ui="{ content: 'max-w-[calc(100vw-2rem)] sm:max-w-3xl', header: 'pe-14 sm:pe-14', wrapper: 'min-w-0 flex-1', body: 'max-h-[60dvh] overflow-y-auto', footer: 'flex-wrap justify-between gap-3 max-sm:pb-[max(0.875rem,env(safe-area-inset-bottom))]' }"
      @after:leave="onDetailClosed"
    >
      <template #description>
        <span v-if="selectedAnnouncement" class="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted">
          <span class="inline-flex items-center gap-1.5">
            <UIcon name="i-lucide-clock" class="size-4" />
            <time class="tabular-nums">{{ formatRelativeWithDateTime(selectedAnnouncement.created_at) }}</time>
          </span>
          <UBadge
            :color="selectedRead ? 'neutral' : 'primary'"
            variant="subtle"
            size="sm"
            :label="selectedRead ? t('announcements.read') : t('announcements.unread')"
          />
        </span>
      </template>

      <template #body>
        <div v-if="detailLoading" class="space-y-3 py-4" data-test="announcement-detail-skeleton" aria-busy="true">
          <USkeleton class="h-4 w-3/4" />
          <USkeleton class="h-4 w-full" />
          <USkeleton class="h-4 w-5/6" />
          <USkeleton class="h-4 w-2/3" />
        </div>
        <UAlert
          v-else-if="detailError"
          color="error"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :title="t('announcements.loadFailed')"
          data-test="announcement-detail-error"
        >
          <template #actions>
            <UButton
              color="neutral"
              variant="subtle"
              size="xs"
              icon="i-lucide-refresh-cw"
              :label="t('common.tryAgain')"
              @click="() => retryDetail()"
            />
          </template>
        </UAlert>
        <AnnouncementMarkdownBody
          v-else-if="detailContent"
          :content="detailContent"
          :forbid-external-images="isSelectedSubsiteScoped"
        />
        <p v-else class="py-8 text-center text-sm text-muted">{{ t('announcements.empty') }}</p>
      </template>

      <template #footer>
        <span class="text-xs text-muted">
          {{ selectedRead ? t('announcements.readStatus') : t('announcements.markReadHint') }}
        </span>
        <div class="flex items-center gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="() => closeDetail()" />
          <UButton
            v-if="selectedAnnouncement && !selectedRead"
            color="primary"
            icon="i-lucide-check"
            :label="t('announcements.markRead')"
            @click="() => markAsReadAndClose(selectedAnnouncement!.id)"
          />
        </div>
      </template>
    </UModal>
  </div>
</template>
<script setup lang="ts">
import { ref, computed, defineAsyncComponent } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useAnnouncementStore } from '@/stores/announcements'
import { formatRelativeTime, formatRelativeWithDateTime } from '@/utils/format'
import type { AnnouncementListItem } from '@/api/announcements'
import type { GroupWatchEventType, GroupWatchNotification } from '@/api/groupWatch'
import EmptyState from './EmptyState.vue'

// Keep marked + DOMPurify + announcement markdown CSS out of the initial console shell chunk;
// they only load once the user actually opens the announcements bell/detail.
let announcementMarkdownModulePromise: Promise<typeof import('./AnnouncementMarkdownBody.vue')> | null = null

function loadAnnouncementMarkdownBody() {
  if (!announcementMarkdownModulePromise) {
    announcementMarkdownModulePromise = import('./AnnouncementMarkdownBody.vue').catch((err) => {
      announcementMarkdownModulePromise = null
      throw err
    })
  }
  return announcementMarkdownModulePromise
}

const AnnouncementMarkdownBody = defineAsyncComponent(loadAnnouncementMarkdownBody)

const { t } = useI18n()
const router = useRouter()
const appStore = useAppStore()
const authStore = useAuthStore()
const announcementStore = useAnnouncementStore()

// Badge counts come from the summary endpoint; the timeline is fetched on open.
const {
  announcements,
  loading,
  listError,
  unreadCount,
  groupWatchUnreadCount,
  groupWatchNotifications,
  groupWatchLoading,
  groupWatchError,
  totalUnreadCount,
} = storeToRefs(announcementStore)

// Local overlay state (the slideover / modal handle Escape, outside click and body scroll lock)
const isModalOpen = ref(false)
const activeTab = ref<'announcements' | 'group_watch'>('announcements')
const detailModalOpen = ref(false)
const selectedAnnouncement = ref<AnnouncementListItem | null>(null)
const detailId = ref<number | null>(null)

const bellTabItems = computed(() => [
  {
    value: 'announcements',
    slot: 'announcements' as const,
    label: t('announcements.tabAnnouncements'),
    badge: unreadCount.value > 0
      ? { label: unreadCount.value, color: 'error' as const, variant: 'subtle' as const, size: 'xs' as const, class: 'tabular-nums' }
      : undefined,
  },
  {
    value: 'group_watch',
    slot: 'group_watch' as const,
    label: t('announcements.tabGroupWatch'),
    badge: groupWatchUnreadCount.value > 0
      ? { label: groupWatchUnreadCount.value, color: 'error' as const, variant: 'subtle' as const, size: 'xs' as const, class: 'tabular-nums' }
      : undefined,
  },
])

const activeUnreadCount = computed(() => (
  activeTab.value === 'announcements' ? unreadCount.value : groupWatchUnreadCount.value
))

const selectedRead = computed(() => {
  const selected = selectedAnnouncement.value
  if (!selected) return false
  const current = announcements.value.find((item) => item.id === selected.id)
  return !!(current ?? selected).read_at
})

const detailLoading = computed(() => announcementStore.isDetailLoading(detailId.value ?? 0))
const detailError = computed(() => announcementStore.detailErrorFor(detailId.value))

const detailContent = computed(() => {
  const id = detailId.value
  if (!id) return ''
  const cached = announcementStore.detailFor(id)
  return cached?.content || selectedAnnouncement.value?.content || ''
})

const isSelectedSubsiteScoped = computed(() =>
  Boolean(selectedAnnouncement.value?.subsite_id && selectedAnnouncement.value.subsite_id > 0) ||
  appStore.isSubsite ||
  authStore.isSubsiteUser,
)

// One line of plain text under each title, like the template's notification rows.
// The list endpoint already ships an excerpt; older payloads fall back to a lightweight
// plain-text stripper (rendered as text interpolation, never v-html) so marked/DOMPurify
// are not pulled into the console shell boot bundle.
function rowExcerpt(item: AnnouncementListItem): string {
  if (item.excerpt) return item.excerpt
  return stripMarkdownToPlainText(item.content || '')
}

function stripMarkdownToPlainText(content: string): string {
  if (!content) return ''
  return content
    .replace(/<(script|style)\b[^>]*>[\s\S]*?<\/\1>/gi, ' ')
    .replace(/<[^>]+>/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/```[^\n]*\n?([\s\S]*?)```/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^\s{0,3}(?:#{1,6}\s+|>\s?|[-*+]\s+|\d+\.\s+)/gm, '')
    .replace(/(\*\*|__)(.*?)\1/g, '$2')
    .replace(/~~(.*?)~~/g, '$1')
    .replace(/(^|[\s(])([*_])(?=\S)(.*?)(?<=\S)\2(?=$|[\s).,!?;:])/g, '$1$3')
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 140)
}

function openModal() {
  isModalOpen.value = true
  // If only group-watch alerts have unread items, land directly on that tab.
  if (unreadCount.value === 0 && groupWatchUnreadCount.value > 0) {
    activeTab.value = 'group_watch'
  }
  // Preload markdown chunk in parallel with timeline fetch (never loaded during console boot).
  void loadAnnouncementMarkdownBody().catch(() => undefined)
  // Lazy: the timelines are only fetched when the panel is actually opened.
  void announcementStore.ensureList()
  void announcementStore.ensureGroupWatchList()
}

function switchTab(tab: 'announcements' | 'group_watch') {
  activeTab.value = tab
  if (tab === 'group_watch') {
    void announcementStore.ensureGroupWatchList()
  } else {
    void announcementStore.ensureList()
  }
}

function onTabChange(value: string | number) {
  if (value === 'announcements' || value === 'group_watch') {
    switchTab(value)
  }
}

function retryList() {
  void announcementStore.ensureList(true)
}

function retryGroupWatchList() {
  void announcementStore.ensureGroupWatchList(true)
}

function groupWatchEventIcon(eventType: GroupWatchEventType): string {
  switch (eventType) {
    case 'price_changed':
      return 'i-lucide-trending-up'
    case 'status_black':
      return 'i-lucide-alert-octagon'
    case 'status_green':
      return 'i-lucide-check-circle-2'
    default:
      return 'i-lucide-bell-ring'
  }
}

function groupWatchEventIconClass(eventType: GroupWatchEventType): string {
  switch (eventType) {
    case 'price_changed':
      return 'bg-amber-500/12 text-amber-600 dark:bg-amber-500/15 dark:text-amber-400'
    case 'status_black':
      return 'bg-inverted text-inverted ring-1 ring-default'
    case 'status_green':
      return 'bg-emerald-500/12 text-emerald-600 dark:bg-emerald-500/15 dark:text-emerald-400'
    default:
      return 'bg-primary/10 text-primary'
  }
}

async function openGroupWatchItem(item: GroupWatchNotification) {
  if (!item.read_at) {
    try {
      await announcementStore.markGroupWatchRead(item.id)
    } catch (err: any) {
      appStore.showError(err?.message || t('common.unknownError'))
    }
  }
}

function goToChannelStatus() {
  isModalOpen.value = false
  if (router?.push) void router.push('/monitor')
}

async function markActiveAllRead() {
  if (activeTab.value === 'group_watch') {
    try {
      await announcementStore.markAllGroupWatchRead()
      appStore.showSuccess(t('announcements.groupWatchAllMarkedRead'))
    } catch (err: any) {
      appStore.showError(err?.message || t('common.unknownError'))
    }
    return
  }
  await markAllAsRead()
}

function openDetail(announcement: AnnouncementListItem) {
  selectedAnnouncement.value = announcement
  detailId.value = announcement.id
  detailModalOpen.value = true
  // The row has no body: load it now, and keep the failure visible if it fails.
  if (!announcement.content && !announcementStore.detailFor(announcement.id)) {
    void announcementStore.fetchDetail(announcement.id)
  }
  if (!announcement.read_at) {
    markAsRead(announcement.id)
  }
}

function retryDetail() {
  if (detailId.value) void announcementStore.fetchDetail(detailId.value, true)
}

function closeDetail() {
  detailModalOpen.value = false
}

function onDetailClosed() {
  selectedAnnouncement.value = null
  detailId.value = null
}

async function markAsRead(id: number) {
  try {
    await announcementStore.markAsRead(id)
  } catch (err: any) {
    appStore.showError(err?.message || t('common.unknownError'))
  }
}

async function markAsReadAndClose(id: number) {
  await markAsRead(id)
  appStore.showSuccess(t('announcements.markedAsRead'))
  closeDetail()
}

async function markAllAsRead() {
  try {
    await announcementStore.markAllAsRead()
    appStore.showSuccess(t('announcements.allMarkedAsRead'))
  } catch (err: any) {
    appStore.showError(err?.message || t('common.unknownError'))
  }
}
</script>

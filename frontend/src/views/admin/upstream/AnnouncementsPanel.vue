<template>
  <div class="space-y-4">
    <UpstreamChannelContextBar
      :model-value="channelId"
      :options="channelOptions"
      :channel="selectedChannel"
      @update:model-value="id => workspace.selectChannel(id)"
    >
      <template #filters>
        <UInput
          v-model="search"
          icon="i-kubai-search"
          size="sm"
          class="w-full sm:w-52"
          :placeholder="t('upstreamChannels.announcements.searchPlaceholder')"
          :aria-label="t('upstreamChannels.announcements.searchPlaceholder')"
        />
        <Select
          v-model="pushFilter"
          :options="pushFilterOptions"
          :searchable="false"
          size="sm"
          class="min-w-28"
          :aria-label="t('upstreamChannels.announcements.pushStatusAll')"
        />
      </template>
      <template #actions>
        <UBadge v-if="lastUnread > 0" color="warning" variant="subtle" size="sm" class="tabular-nums">
          {{ t('upstreamChannels.announcements.unreadCount', { count: lastUnread }) }}
        </UBadge>
        <UButton
          icon="i-kubai-rotate-cw"
          color="neutral"
          variant="outline"
          size="sm"
          :label="t('upstreamChannels.common.refresh')"
          :loading="loading"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          @click="() => refreshAll()"
        />
        <UButton
          icon="i-kubai-cloud-download"
          size="sm"
          :loading="syncing"
          :disabled="!channelId && !channels.length"
          :label="channelId ? t('upstreamChannels.announcements.syncNow') : t('upstreamChannels.announcements.syncAll')"
          class="max-sm:min-h-11 pointer-coarse:min-h-11"
          data-test="sync-announcements-btn"
          @click="() => sync()"
        />
        <HelpTooltip
          :content="selectedChannel?.site_kind === 'newapi' ? t('upstreamChannels.announcements.hintNewAPI') : t('upstreamChannels.announcements.hint')"
          width-class="w-72"
        />
      </template>
    </UpstreamChannelContextBar>

    <UAlert
      v-if="error"
      role="alert"
      color="error"
      variant="subtle"
      icon="i-kubai-circle-alert"
      :title="error"
      close
      @update:open="error = $event ? error : ''"
    />
    <UAlert
      v-if="notice"
      role="status"
      color="success"
      variant="subtle"
      icon="i-kubai-circle-check"
      :title="notice"
      close
      @update:open="notice = $event ? notice : ''"
    />

    <div class="space-y-2.5" :aria-busy="loading">
      <template v-if="showSkeleton">
        <div v-for="i in 3" :key="`as-${i}`" class="space-y-2 rounded-xl border border-default bg-default p-4">
          <USkeleton class="h-4 w-56 rounded" />
          <USkeleton class="h-3 w-40 rounded" />
          <USkeleton class="h-12 w-full rounded" />
        </div>
      </template>

      <article
        v-for="item in filteredRows"
        :key="item.id"
        class="rounded-xl border border-default bg-default p-4 transition-colors hover:border-accented"
      >
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="min-w-0 flex-1">
            <p class="break-words font-medium text-highlighted">{{ item.title || t('upstreamChannels.announcements.noTitle') }}</p>
            <p class="mt-1 text-xs tabular-nums text-muted">
              <span class="font-medium text-default">{{ item.channel_name || `#${item.channel_id}` }}</span>
              <span v-if="item.published_at"> · {{ t('upstreamChannels.announcements.published') }} {{ formatUpstreamTime(item.published_at) }}</span>
              <span> · {{ t('upstreamChannels.announcements.firstSeen') }} {{ formatUpstreamTime(item.first_seen_at) }}</span>
            </p>
          </div>
          <div class="flex shrink-0 items-center gap-1.5">
            <UBadge v-if="item.notify_mode" size="xs" variant="outline" color="neutral">
              {{ notifyModeLabel(item.notify_mode) }}
            </UBadge>
            <UBadge :color="item.pushed_at ? 'success' : 'neutral'" size="xs" variant="subtle">
              {{ item.pushed_at ? t('upstreamChannels.announcements.pushed') : t('upstreamChannels.announcements.pending') }}
            </UBadge>
          </div>
        </div>
        <p class="mt-2 whitespace-pre-line break-words text-sm leading-6 text-default" :class="expanded.has(item.id) ? '' : 'line-clamp-3'">
          {{ item.content }}
        </p>
        <UButton
          v-if="isExpandable(item.content)"
          size="xs"
          color="neutral"
          variant="link"
          class="mt-1 px-0 max-sm:min-h-11 pointer-coarse:min-h-11"
          :aria-expanded="expanded.has(item.id)"
          :label="expanded.has(item.id) ? t('upstreamChannels.announcements.showLess') : t('upstreamChannels.announcements.showMore')"
          @click="() => toggle(item.id)"
        />
      </article>

      <div v-if="!filteredRows.length && !loading" class="rounded-xl border border-dashed border-default bg-default p-8 text-center text-sm text-muted">
        {{ t('upstreamChannels.announcements.empty') }}
      </div>
    </div>

    <div class="flex flex-wrap items-center justify-between gap-3 text-xs text-muted">
      <span class="tabular-nums">{{ t('upstreamChannels.announcements.countSummary', { total }) }}</span>
      <div class="flex items-center gap-2">
        <UButton
          icon="i-kubai-chevron-left"
          color="neutral"
          variant="ghost"
          size="xs"
          class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
          :disabled="loading || page <= 1"
          :aria-label="t('upstreamChannels.common.prevPage')"
          @click="() => load(page - 1)"
        />
        <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
        <UButton
          icon="i-kubai-chevron-right"
          color="neutral"
          variant="ghost"
          size="xs"
          class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
          :disabled="loading || page >= pages"
          :aria-label="t('upstreamChannels.common.nextPage')"
          @click="() => load(page + 1)"
        />
      </div>
    </div>

    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import UpstreamChannelContextBar from '@/components/admin/upstream/UpstreamChannelContextBar.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  extractUpstreamError,
  formatUpstreamTime,
  useChannelStepUp,
  useUpstreamChannelsWorkspace,
} from '@/composables/useUpstreamChannelsWorkspace'
import {
  listChannelAnnouncements,
  syncChannelAnnouncements,
  type UpstreamAnnouncement,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()
const workspace = useUpstreamChannelsWorkspace()
const channels = workspace.channels
const channelId = workspace.selectedChannelId
const selectedChannel = workspace.selectedChannel

const rows = ref<UpstreamAnnouncement[]>([])
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const pageSize = 20
const search = ref('')
const pushFilter = ref<'all' | 'pushed' | 'pending'>('all')
const lastUnread = ref(0)
const loading = ref(false)
const syncing = ref(false)
const error = ref('')
const notice = ref('')
const expanded = ref(new Set<number>())
const showSkeleton = useDelayedLoading(loading, { delayMs: 180, hasData: () => rows.value.length > 0 })

const { stepUp, runWithStepUp } = useChannelStepUp({
  onError: msg => { error.value = msg },
  onCancel: msg => { notice.value = msg },
})

const channelOptions = computed(() => [
  { label: t('upstreamChannels.common.allUpstreams'), value: null as number | null },
  ...channels.value.map(channel => ({
    label: `${channel.name} (${channel.site_kind === 'newapi' ? 'New API' : 'Sub2API'})`,
    value: channel.id,
  })),
])

const pushFilterOptions = computed(() => [
  { label: t('upstreamChannels.announcements.pushStatusAll'), value: 'all' },
  { label: t('upstreamChannels.announcements.pushed'), value: 'pushed' },
  { label: t('upstreamChannels.announcements.pending'), value: 'pending' },
])

const filteredRows = computed(() => {
  const q = search.value.trim().toLowerCase()
  return rows.value.filter(item => {
    if (pushFilter.value === 'pushed' && !item.pushed_at) return false
    if (pushFilter.value === 'pending' && item.pushed_at) return false
    if (q) {
      const hay = `${item.title || ''} ${item.content || ''} ${item.channel_name || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

function notifyModeLabel(mode: string): string {
  switch (mode.toLowerCase()) {
    case 'banner': return t('upstreamChannels.announcements.notifyModeBanner')
    case 'popup': return t('upstreamChannels.announcements.notifyModePopup')
    case 'notice': return t('upstreamChannels.announcements.notifyModeNotice')
    case 'silent': return t('upstreamChannels.announcements.notifyModeSilent')
    default: return mode
  }
}

function isExpandable(content?: string): boolean {
  if (!content) return false
  return content.length > 120 || content.split(/\r?\n/).length > 2
}

function toggle(id: number) {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

let loadSeq = 0
async function load(pageValue = page.value) {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  try {
    const result = await listChannelAnnouncements(channelId.value ?? 0, { page: pageValue, pageSize })
    if (seq !== loadSeq) return
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
  } catch (err) {
    if (seq === loadSeq) error.value = extractUpstreamError(err, t('upstreamChannels.announcements.loadFailed'))
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function refreshAll() {
  notice.value = ''
  await Promise.all([workspace.ensureChannels(true), load(1)])
}

async function sync() {
  syncing.value = true
  error.value = ''
  notice.value = ''
  try {
    if (channelId.value) {
      const result = await runWithStepUp(() => syncChannelAnnouncements(channelId.value!))
      if (!result) return
      lastUnread.value = result.unread ?? 0
      notice.value = t('upstreamChannels.announcements.syncResult', {
        fetched: result.fetched,
        added: result.added,
        updated: result.updated,
        seeded: result.seeded,
        pushed: result.pushed,
        unread: result.unread ?? 0,
      })
    } else {
      const targets = channels.value.filter(c => c.status === 'active')
      const acc = { sites: 0, fetched: 0, added: 0, updated: 0, pushed: 0, unread: 0 }
      for (let i = 0; i < targets.length; i += 2) {
        const chunk = targets.slice(i, i + 2)
        const results = await Promise.allSettled(
          chunk.map(c => runWithStepUp(() => syncChannelAnnouncements(c.id)))
        )
        for (const item of results) {
          if (item.status === 'fulfilled' && item.value) {
            acc.sites += 1
            acc.fetched += item.value.fetched ?? 0
            acc.added += item.value.added ?? 0
            acc.updated += item.value.updated ?? 0
            acc.pushed += item.value.pushed ?? 0
            acc.unread += item.value.unread ?? 0
          }
        }
      }
      lastUnread.value = acc.unread
      notice.value = t('upstreamChannels.announcements.syncAllResult', acc)
    }
    await load(1)
  } catch (err) {
    error.value = extractUpstreamError(err, t('upstreamChannels.announcements.syncFailed'))
  } finally {
    syncing.value = false
  }
}

watch(channelId, () => {
  page.value = 1
  expanded.value = new Set()
  void load(1)
})

onMounted(() => {
  void workspace.ensureChannels()
  void load(1)
})
</script>

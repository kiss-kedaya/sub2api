<template>
  <div class="flex flex-col gap-4">
    <PageToolbar>
      <template #left>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Select
            v-model="channelId"
            :options="channelOptions"
            :searchable="false"
            size="sm"
            class="min-w-48"
            :aria-label="t('upstreamChannels.common.upstream')"
          />
          <UBadge
            v-if="selectedChannel"
            :color="selectedChannel.site_kind === 'newapi' ? 'primary' : 'neutral'"
            :variant="selectedChannel.site_kind === 'newapi' ? 'soft' : 'subtle'"
            size="sm"
          >
            {{ selectedChannel.site_kind === 'newapi' ? t('upstreamChannels.siteKind.newapi') : t('upstreamChannels.siteKind.sub2api') }}
          </UBadge>
        </div>
      </template>
      <template #right>
        <UButton
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          :label="t('upstreamChannels.common.refresh')"
          :loading="loading"
          @click="load(1)"
        />
        <UButton
          icon="i-lucide-cloud-download"
          :loading="syncing"
          :disabled="!channelId"
          :label="t('upstreamChannels.announcements.syncNow')"
          @click="sync"
        />
      </template>
    </PageToolbar>

    <UAlert v-if="error" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="error" />
    <UAlert v-if="notice" color="success" variant="subtle" icon="i-lucide-check-circle-2" :title="notice" />

    <p class="text-xs leading-5 text-muted">
      {{ selectedChannel?.site_kind === 'newapi' ? t('upstreamChannels.announcements.hintNewAPI') : t('upstreamChannels.announcements.hint') }}
    </p>

    <div class="space-y-2">
      <article v-for="item in rows" :key="item.id" class="card rounded-xl p-4">
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="min-w-0">
            <p class="font-medium text-highlighted">{{ item.title || t('upstreamChannels.announcements.noTitle') }}</p>
            <p class="mt-1 text-xs tabular-nums text-muted">
              {{ item.channel_name || `#${item.channel_id}` }}
              <span v-if="item.published_at"> · {{ t('upstreamChannels.announcements.published') }} {{ formatTime(item.published_at) }}</span>
              <span> · {{ t('upstreamChannels.announcements.firstSeen') }} {{ formatTime(item.first_seen_at) }}</span>
            </p>
          </div>
          <div class="flex items-center gap-1">
            <UBadge v-if="item.notify_mode" size="sm" variant="subtle" color="neutral">{{ item.notify_mode }}</UBadge>
            <UBadge :color="item.pushed_at ? 'success' : 'neutral'" size="sm" variant="subtle">
              {{ item.pushed_at ? t('upstreamChannels.announcements.pushed') : t('upstreamChannels.announcements.pending') }}
            </UBadge>
          </div>
        </div>
        <p class="mt-2 whitespace-pre-line text-sm" :class="expanded.has(item.id) ? '' : 'line-clamp-3'">{{ item.content }}</p>
        <UButton
          v-if="item.content && item.content.length > 160"
          size="xs"
          color="neutral"
          variant="link"
          class="mt-1 px-0 max-sm:min-h-11 pointer-coarse:min-h-11"
          :label="expanded.has(item.id) ? t('upstreamChannels.announcements.showLess') : t('upstreamChannels.announcements.showMore')"
          @click="toggle(item.id)"
        />
      </article>
      <p v-if="!rows.length && !loading" class="card rounded-xl p-8 text-center text-sm text-muted">
        {{ t('upstreamChannels.announcements.empty') }}
      </p>
    </div>

    <div class="flex flex-wrap items-center justify-between gap-3 text-sm text-muted">
      <span class="tabular-nums">{{ t('upstreamChannels.announcements.countSummary', { total }) }}</span>
      <div class="flex items-center gap-2">
        <UButton
          icon="i-lucide-chevron-left"
          color="neutral"
          variant="ghost"
          class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
          :disabled="loading || page <= 1"
          :aria-label="t('upstreamChannels.common.prevPage')"
          @click="load(page - 1)"
        />
        <span class="tabular-nums">{{ page }} / {{ pages || 1 }}</span>
        <UButton
          icon="i-lucide-chevron-right"
          color="neutral"
          variant="ghost"
          class="max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11"
          :disabled="loading || page >= pages"
          :aria-label="t('upstreamChannels.common.nextPage')"
          @click="load(page + 1)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import {
  listChannelAnnouncements,
  listChannels,
  syncChannelAnnouncements,
  type UpstreamAnnouncement,
  type UpstreamChannel,
} from '@/api/admin/upstreamChannel'

const { t } = useI18n()

const channels = ref<UpstreamChannel[]>([])
const channelId = ref<number | null>(null)
const rows = ref<UpstreamAnnouncement[]>([])
const total = ref(0)
const page = ref(1)
const pages = ref(1)
const pageSize = 20
const loading = ref(false)
const syncing = ref(false)
const error = ref('')
const notice = ref('')
const expanded = ref(new Set<number>())

const selectedChannel = computed(() => channels.value.find(c => c.id === channelId.value) ?? null)

const channelOptions = computed(() => [
  { label: t('upstreamChannels.common.allUpstreams'), value: null as number | null },
  ...channels.value.map(channel => ({
    label: `${channel.name} (${channel.site_kind === 'newapi' ? 'New API' : 'Sub2API'})`,
    value: channel.id,
  })),
])

function formatTime(value?: string | null): string {
  return value ? new Date(value).toLocaleString() : '—'
}
function reason(err: unknown, fallback: string): string {
  const candidate = err as { message?: string }
  return candidate?.message || fallback
}
function toggle(id: number) {
  const next = new Set(expanded.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expanded.value = next
}

async function load(pageValue = page.value) {
  loading.value = true
  error.value = ''
  try {
    const result = await listChannelAnnouncements(channelId.value ?? 0, { page: pageValue, pageSize })
    rows.value = result.items ?? []
    total.value = result.total ?? 0
    pages.value = result.pages ?? 1
    page.value = result.page ?? pageValue
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.announcements.loadFailed'))
  } finally {
    loading.value = false
  }
}

async function loadChannels() {
  try {
    const result = await listChannels({ page: 1, pageSize: 100 })
    channels.value = result.items ?? []
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.announcements.loadChannelsFailed'))
  }
}

async function sync() {
  if (!channelId.value) return
  syncing.value = true
  error.value = ''
  try {
    const result = await syncChannelAnnouncements(channelId.value)
    notice.value = t('upstreamChannels.announcements.syncResult', {
      fetched: result.fetched,
      added: result.added,
      updated: result.updated,
      seeded: result.seeded,
      pushed: result.pushed,
    })
    await load(1)
  } catch (err) {
    error.value = reason(err, t('upstreamChannels.announcements.syncFailed'))
  } finally {
    syncing.value = false
  }
}

watch(channelId, () => {
  page.value = 1
  void load(1)
})

onMounted(() => {
  void loadChannels()
  void load(1)
})
</script>

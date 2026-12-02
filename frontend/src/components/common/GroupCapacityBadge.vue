<template>
  <div class="flex min-w-0 flex-col items-start gap-1">
    <!-- 并发槽位（带分组 ID 时悬停展示该分组前 5 高并发用户，与用户页同款弹层） -->
    <UPopover
      v-if="hasGroupPopover"
      v-model:open="open"
      mode="hover"
      :content="{ side: 'bottom', align: 'start' }"
    >
      <span class="inline-flex cursor-help">
        <CapacityMeterBadge
          :label="t('admin.groups.capacityLabels.concurrency')"
          :hint="meterHint('concurrency')"
          :used="runtimeKnown ? concurrencyUsed : null"
          :max="concurrencyMax"
          icon="i-lucide-layout-grid"
          suppress-native-tooltip
        />
      </span>
      <template #content>
        <div class="w-72 space-y-2 px-3 py-3 text-xs" data-test="group-live-load">
          <div class="flex items-center justify-between gap-3">
            <span class="font-medium text-highlighted">{{ t('admin.groups.capacityLabels.concurrency') }}</span>
            <span class="font-mono tabular-nums text-default">{{ concurrencyHeaderText }}</span>
          </div>

          <div v-if="loading" class="py-1 text-muted" data-test="group-live-load-loading">
            {{ t('admin.groups.liveLoad.loading') }}
          </div>
          <div v-else-if="error" class="py-1 text-error" data-test="group-live-load-error">
            {{ t('admin.groups.liveLoad.failed') }}
          </div>
          <div v-else-if="topUsers.length > 0" class="space-y-1.5">
            <div
              v-for="user in topUsers"
              :key="user.user_id"
              class="rounded-md border border-default/60 px-2 py-1.5"
              :data-test="`group-live-load-user-${user.user_id}`"
            >
              <div class="flex items-center justify-between gap-2">
                <span
                  class="truncate font-medium text-default"
                  :title="user.email || `#${user.user_id}`"
                >
                  {{ user.email || `#${user.user_id}` }}
                </span>
                <span class="shrink-0 font-mono tabular-nums text-highlighted">{{ user.inflight }}</span>
              </div>
              <div
                v-if="formatUserSubline(user)"
                class="mt-0.5 truncate text-[10px] text-dimmed"
                :title="formatUserSubline(user)"
              >
                {{ formatUserSubline(user) }}
              </div>
            </div>
          </div>
          <div v-else class="py-1 text-muted" data-test="group-live-load-empty">
            {{ t('admin.groups.liveLoad.empty') }}
          </div>

          <p class="border-t border-default/60 pt-2 text-[10px] leading-4 text-dimmed">
            {{ footerHint }}
          </p>
        </div>
      </template>
    </UPopover>
    <CapacityMeterBadge
      v-else
      :label="t('admin.groups.capacityLabels.concurrency')"
      :hint="meterHint('concurrency')"
      :used="runtimeKnown ? concurrencyUsed : null"
      :max="concurrencyMax"
      icon="i-lucide-layout-grid"
    />

    <!-- 活跃用户：最近窗口内真正发过请求的独立用户数。
         会话数只对配置了 max_sessions 的账号存在，因此这里单独一行，
         不再把“没有会话数据”误读成“0 个用户”。 -->
    <CapacityMeterBadge
      :label="t('admin.groups.capacityLabels.activeUsers')"
      :hint="activeUsersHint"
      :used="activeUsersKnown ? activeUsers : null"
      :show-max="false"
      icon="i-lucide-users"
    />

    <!-- 使用人数（活跃会话） -->
    <CapacityMeterBadge
      v-if="showSessions"
      :label="t('admin.groups.capacityLabels.sessions')"
      :hint="meterHint('sessions')"
      :used="runtimeKnown ? sessionsUsed : null"
      :max="sessionsMax"
      icon="i-lucide-user-check"
    />

    <!-- RPM -->
    <CapacityMeterBadge
      v-if="showRpm"
      :label="t('admin.groups.capacityLabels.rpm')"
      :hint="meterHint('rpm')"
      :used="runtimeKnown ? rpmUsed : null"
      :max="rpmMax"
      icon="i-lucide-clock"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import CapacityMeterBadge from '@/components/common/CapacityMeterBadge.vue'
import { groupsAPI, type GroupLoadResponse, type GroupTopUserLoad } from '@/api/admin/groups'

const { t } = useI18n()
interface Props {
  groupId?: number
  concurrencyUsed: number
  concurrencyMax: number
  sessionsUsed: number
  sessionsMax: number
  sessionsTracked?: boolean
  rpmUsed: number
  rpmMax: number
  activeUsers?: number
  activeUsersKnown?: boolean
  activeUsersWindowSeconds?: number
  runtimeKnown?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  groupId: 0,
  concurrencyUsed: 0,
  concurrencyMax: 0,
  sessionsUsed: 0,
  sessionsMax: 0,
  sessionsTracked: undefined,
  rpmUsed: 0,
  rpmMax: 0,
  activeUsers: 0,
  activeUsersKnown: false,
  activeUsersWindowSeconds: 300,
  runtimeKnown: true
})

const hasGroupPopover = computed(() => props.groupId > 0)
const open = ref(false)
const loading = ref(false)
const error = ref(false)
const load = ref<GroupLoadResponse | null>(null)
const topUsers = computed<GroupTopUserLoad[]>(() => load.value?.top_users ?? [])

const concurrencyHeaderText = computed(() => {
  const used = props.runtimeKnown ? String(props.concurrencyUsed) : '—'
  const max = props.concurrencyMax > 0 ? String(props.concurrencyMax) : '∞'
  return `${used} / ${max}`
})

const footerHint = computed(() => {
  if (load.value && load.value.active_user_count > topUsers.value.length && topUsers.value.length > 0) {
    return t('admin.groups.liveLoad.hintWithTotal', {
      count: topUsers.value.length,
      users: load.value.active_user_count,
      inflight: load.value.total_inflight
    })
  }
  return t('admin.groups.liveLoad.hint')
})

function formatUserSubline(user: GroupTopUserLoad): string {
  const parts: string[] = []
  if (user.email) {
    parts.push(`#${user.user_id}`)
  }
  if (user.models?.length) {
    parts.push(...user.models)
  }
  return parts.join(' · ')
}

// Hover is a read-only side channel. Cache for 15s so moving the pointer across
// neighbouring group rows does not burst identical requests, and drop stale
// results when the row points at another group.
const CACHE_TTL_MS = 15_000
const cache = new Map<number, { at: number; value: GroupLoadResponse }>()
let requestSeq = 0

async function ensureLoaded(force = false) {
  if (!open.value || props.groupId <= 0) return
  const cached = cache.get(props.groupId)
  if (!force && cached && Date.now() - cached.at < CACHE_TTL_MS) {
    load.value = cached.value
    error.value = false
    return
  }
  const seq = ++requestSeq
  loading.value = true
  error.value = false
  try {
    const value = await groupsAPI.getLoad(props.groupId)
    if (seq !== requestSeq) return
    cache.set(props.groupId, { at: Date.now(), value })
    load.value = value
  } catch {
    if (seq !== requestSeq) return
    error.value = true
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

watch(open, (value) => {
  if (value) {
    void ensureLoaded()
  }
})

watch(() => props.groupId, () => {
  load.value = null
  error.value = false
})

// A meter row only exists when the group actually configures that limit; otherwise the
// column would carry permanent "0 / 0" lines. sessions_tracked from the backend is
// authoritative; older payloads fall back to the previous max/used heuristic.
const showSessions = computed(() => props.sessionsTracked ?? (props.sessionsMax > 0 || props.sessionsUsed > 0))
const showRpm = computed(() => props.rpmMax > 0 || props.rpmUsed > 0)

const activeUsersHint = computed(() => t('admin.groups.capacityHints.activeUsers', {
  minutes: Math.max(1, Math.round((props.activeUsersWindowSeconds || 300) / 60)),
}))

const meterHint = (meter: 'concurrency' | 'sessions' | 'rpm') => {
  const hint = t(`admin.groups.capacityHints.${meter}`)
  return props.runtimeKnown ? hint : `${hint} ${t('admin.groups.capacityHints.unknown')}`
}

// Exposed for lazy-load regression tests; not part of the public UI API.
defineExpose({ open, load, ensureLoaded })
</script>

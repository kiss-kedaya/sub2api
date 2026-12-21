import { computed, inject, provide, ref, type InjectionKey, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  channelBalance,
  listChannels,
  type UpstreamChannel,
  type UpstreamChannelBalanceDetail,
} from '@/api/admin/upstreamChannel'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'

export type UpstreamWorkspaceTab = 'overview' | 'accounts' | 'channels' | 'announcements' | 'keys' | 'billing'

export interface UpstreamChannelsWorkspace {
  channels: Ref<UpstreamChannel[]>
  channelsLoading: Ref<boolean>
  channelsLoaded: Ref<boolean>
  channelsError: Ref<string>
  selectedChannelId: Ref<number | null>
  selectedChannel: Readonly<Ref<UpstreamChannel | null>>
  balanceByChannel: Ref<Record<number, UpstreamChannelBalanceDetail>>
  balancingChannelId: Ref<number | null>
  ensureChannels: (force?: boolean) => Promise<UpstreamChannel[]>
  setChannelsSnapshot: (items: UpstreamChannel[]) => void
  selectChannel: (id: number | null) => void
  refreshChannelBalance: (channel: UpstreamChannel) => Promise<UpstreamChannelBalanceDetail | null>
  navigateToChannelTab: (channelId: number, tab: Exclude<UpstreamWorkspaceTab, 'overview' | 'accounts' | 'channels'>) => void
}

export const UPSTREAM_CHANNELS_WORKSPACE_KEY: InjectionKey<UpstreamChannelsWorkspace> = Symbol('upstream-channels-workspace')

export function extractUpstreamError(err: unknown, fallback: string): string {
  const candidate = err as { response?: { data?: { message?: string; error?: string } }; message?: string }
  return candidate?.response?.data?.message || candidate?.response?.data?.error || candidate?.message || fallback
}

const MONEY_SYMBOLS: Record<string, string> = { USD: '$', CNY: '¥', EUR: '€', GBP: '£' }

export function formatUpstreamMoney(value: number | null | undefined, unit?: string): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '—'
  const raw = String(unit || '').trim().toUpperCase()
  const normalized = raw === 'RMB' ? 'CNY' : raw
  const amount = Math.abs(value) >= 1000
    ? value.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    : value.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 4 })
  return MONEY_SYMBOLS[normalized] ? `${MONEY_SYMBOLS[normalized]}${amount}` : `${amount} ${normalized}`.trim()
}

export function formatUpstreamTime(value?: string | null): string {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isFinite(date.getTime()) ? date.toLocaleString() : value
}

export function formatUpstreamRelativeTime(value?: string | null, isZh = true): string {
  if (!value) return isZh ? '尚未采样' : 'Not sampled yet'
  const ts = new Date(value).getTime()
  if (!Number.isFinite(ts)) return value
  const diffSec = Math.round((Date.now() - ts) / 1000)
  if (diffSec < 0) return new Date(ts).toLocaleString()
  if (diffSec < 45) return isZh ? '刚刚' : 'Just now'
  const diffMin = Math.round(diffSec / 60)
  if (diffMin < 60) return isZh ? `${diffMin} 分钟前` : `${diffMin}m ago`
  const diffHr = Math.round(diffMin / 60)
  if (diffHr < 24) return isZh ? `${diffHr} 小时前` : `${diffHr}h ago`
  const diffDay = Math.round(diffHr / 24)
  if (diffDay < 30) return isZh ? `${diffDay} 天前` : `${diffDay}d ago`
  return new Date(ts).toLocaleDateString()
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

/**
 * Formats an ISO timestamp into a `YYYY-MM-DDTHH:mm` value in the browser's local timezone
 * for `<input type="datetime-local">`, preventing UTC+8 8-hour drift on round-trip edits.
 */
export function toLocalDateTimeInput(iso?: string | null): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (!Number.isFinite(date.getTime())) return ''
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}T${pad2(date.getHours())}:${pad2(date.getMinutes())}`
}

/**
 * Converts a local `YYYY-MM-DDTHH:mm` string from `<input type="datetime-local">` back into an ISO UTC string.
 */
export function fromLocalDateTimeInput(localValue?: string | null): string {
  const trimmed = String(localValue ?? '').trim()
  if (!trimmed) return ''
  const date = new Date(trimmed)
  if (!Number.isFinite(date.getTime())) return ''
  return date.toISOString()
}

export function createUpstreamChannelsWorkspace(options?: {
  initialChannelId?: number | null
  onNavigate?: (channelId: number, tab: Exclude<UpstreamWorkspaceTab, 'overview' | 'accounts' | 'channels'>) => void
  onChannelChange?: (channelId: number | null) => void
}): UpstreamChannelsWorkspace {
  const channels = ref<UpstreamChannel[]>([])
  const channelsLoading = ref(false)
  const channelsLoaded = ref(false)
  const channelsError = ref('')
  const selectedChannelId = ref<number | null>(options?.initialChannelId ?? null)
  const balanceByChannel = ref<Record<number, UpstreamChannelBalanceDetail>>({})
  const balancingChannelId = ref<number | null>(null)
  let inflight: Promise<UpstreamChannel[]> | null = null
  let fetchSeq = 0

  const selectedChannel = computed(
    () => channels.value.find(item => item.id === selectedChannelId.value) ?? null
  )

  function selectChannel(id: number | null) {
    if (selectedChannelId.value === id) return
    selectedChannelId.value = id
    options?.onChannelChange?.(id)
  }

  function setChannelsSnapshot(items: UpstreamChannel[]) {
    channels.value = items
    channelsLoaded.value = true
    if (selectedChannelId.value && !items.some(item => item.id === selectedChannelId.value)) {
      selectChannel(items[0]?.id ?? null)
    }
  }

  async function ensureChannels(force = false): Promise<UpstreamChannel[]> {
    if (channelsLoaded.value && !force) return channels.value
    if (inflight && !force) return inflight
    const current = ++fetchSeq
    channelsLoading.value = true
    channelsError.value = ''
    const run = (async () => {
      try {
        const collected: UpstreamChannel[] = []
        const pageSize = 100
        let page = 1
        let totalPages = 1
        while (page <= totalPages && page <= 5) {
          const result = await listChannels({ page, pageSize })
          const items = result.items ?? []
          collected.push(...items)
          totalPages = Math.max(1, result.pages ?? 1)
          if (items.length < pageSize) break
          page += 1
        }
        if (current !== fetchSeq) return channels.value
        channels.value = collected
        channelsLoaded.value = true
        if (selectedChannelId.value && !collected.some(item => item.id === selectedChannelId.value)) {
          selectChannel(null)
        }
        return collected
      } catch (err) {
        if (current === fetchSeq) {
          channelsError.value = extractUpstreamError(err, 'Failed to load upstreams')
        }
        return channels.value
      } finally {
        if (current === fetchSeq) {
          channelsLoading.value = false
          inflight = null
        }
      }
    })()
    inflight = run
    return run
  }

  async function refreshChannelBalance(channel: UpstreamChannel): Promise<UpstreamChannelBalanceDetail | null> {
    balancingChannelId.value = channel.id
    try {
      const detail = await channelBalance(channel.id)
      balanceByChannel.value = { ...balanceByChannel.value, [channel.id]: detail }
      return detail
    } finally {
      if (balancingChannelId.value === channel.id) {
        balancingChannelId.value = null
      }
    }
  }

  function navigateToChannelTab(
    channelId: number,
    tab: Exclude<UpstreamWorkspaceTab, 'overview' | 'accounts' | 'channels'>
  ) {
    selectChannel(channelId)
    options?.onNavigate?.(channelId, tab)
  }

  return {
    channels,
    channelsLoading,
    channelsLoaded,
    channelsError,
    selectedChannelId,
    selectedChannel,
    balanceByChannel,
    balancingChannelId,
    ensureChannels,
    setChannelsSnapshot,
    selectChannel,
    refreshChannelBalance,
    navigateToChannelTab,
  }
}

export function provideUpstreamChannelsWorkspace(workspace: UpstreamChannelsWorkspace): UpstreamChannelsWorkspace {
  provide(UPSTREAM_CHANNELS_WORKSPACE_KEY, workspace)
  return workspace
}

export function useUpstreamChannelsWorkspace(): UpstreamChannelsWorkspace {
  return inject(UPSTREAM_CHANNELS_WORKSPACE_KEY, null) ?? createUpstreamChannelsWorkspace()
}

/**
 * Shared step-up 2FA wrapper for mutating / reveal upstream channel operations.
 * Read endpoints must NOT use this helper so silent degradation remains intact.
 */
export function useChannelStepUp(callbacks?: {
  onError?: (msg: string) => void
  onCancel?: (msg: string) => void
}) {
  const { t } = useI18n()
  const stepUp = useStepUp()

  async function runWithStepUp<T>(action: () => Promise<T>): Promise<T | undefined> {
    try {
      return await stepUp.run(action)
    } catch (err) {
      if (isStepUpCancelled(err)) {
        callbacks?.onCancel?.(t('upstreamChannels.stepUp.cancelled'))
        return undefined
      }
      if (isStepUpBlocked(err)) {
        const message =
          stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
            ? t('upstreamChannels.stepUp.adminApiKeyForbidden')
            : t('upstreamChannels.stepUp.totpRequired')
        callbacks?.onError?.(message)
        return undefined
      }
      throw err
    }
  }

  return { stepUp, runWithStepUp }
}

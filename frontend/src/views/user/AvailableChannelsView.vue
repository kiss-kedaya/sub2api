<template>
  <AppLayout>
    <div class="signal-channel-page signal-available-page">
      <TablePageLayout>
        <template #actions>
          <UserPageHeader flush :title="t('availableChannels.title')" :description="t('availableChannels.description')">
            <template #badge>
              <UBadge color="neutral" variant="subtle" class="tabular-nums" aria-live="polite">{{ filteredChannels.length }}</UBadge>
            </template>
          </UserPageHeader>
        </template>

        <template #filters>
          <div class="signal-channel-filterbar flex items-center justify-between gap-3 lg:items-start">
            <div class="flex min-w-0 flex-1 flex-wrap items-center gap-3">
              <UInput
                v-model="searchQuery"
                type="text"
                icon="i-lucide-search"
                autocapitalize="none"
                enterkeyhint="search"
                :placeholder="t('availableChannels.searchPlaceholder')"
                class="w-full sm:w-80"
              />
            </div>

            <div class="flex shrink-0 items-center justify-end gap-3">
              <UButton
                color="neutral"
                variant="outline"
                icon="i-lucide-refresh-cw"
                square
                class="min-h-11 min-w-11 justify-center sm:min-h-0 sm:min-w-0"
                :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
                :disabled="loading"
                :title="t('common.refresh', 'Refresh')"
                :aria-label="t('common.refresh', 'Refresh')"
                @click="() => loadChannels()"
              />
            </div>
          </div>
        </template>

        <template #table>
          <AvailableChannelsTable
            class="signal-channel-table"
            :columns="columnLabels"
            :rows="filteredChannels"
            :loading="showTableLoading"
            :user-group-rates="userGroupRates"
            pricing-key-prefix="availableChannels.pricing"
            :no-pricing-label="t('availableChannels.noPricing')"
            :no-models-label="t('availableChannels.noModels')"
            :empty-label="t('availableChannels.empty')"
          />
        </template>
      </TablePageLayout>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import './channel-signal.css'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import AvailableChannelsTable from '@/components/channels/AvailableChannelsTable.vue'
import userChannelsAPI, { type UserAvailableChannel } from '@/api/channels'
import userGroupsAPI from '@/api/groups'
import { useAppStore } from '@/stores/app'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()

const AVAILABLE_CHANNELS_CACHE_KEY = 'user:available-channels:list'
const GROUPS_RATES_CACHE_KEY = 'user:groups:rates'
const cachedChannels = getViewCache<UserAvailableChannel[]>(AVAILABLE_CHANNELS_CACHE_KEY)
const cachedRates = getViewCache<Record<number, number>>(GROUPS_RATES_CACHE_KEY)

const channels = ref<UserAvailableChannel[]>(cachedChannels ?? [])
const userGroupRates = ref<Record<number, number>>(cachedRates ?? {})
const hasLoadedOnce = ref(Boolean(cachedChannels))
const loading = ref(false)
const showTableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value,
})
const searchQuery = ref('')

const columnLabels = computed(() => ({
  name: t('availableChannels.columns.name'),
  description: t('availableChannels.columns.description'),
  platform: t('availableChannels.columns.platform'),
  groups: t('availableChannels.columns.groups'),
  supportedModels: t('availableChannels.columns.supportedModels'),
}))

/**
 * 搜索过滤：
 * - 命中渠道名/描述 → 整个渠道（所有 platforms）都保留
 * - 否则按 platform/group/model 维度在 sections 里过滤，保留有匹配的 section
 * - 所有 sections 都不匹配时，渠道本身被过滤掉
 */
const filteredChannels = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return channels.value
  return channels.value
    .map((ch) => {
      const nameHit = ch.name.toLowerCase().includes(q)
      const descHit = (ch.description || '').toLowerCase().includes(q)
      if (nameHit || descHit) return ch
      const matchingSections = ch.platforms.filter(
        (p) =>
          p.platform.toLowerCase().includes(q) ||
          p.groups.some((g) => g.name.toLowerCase().includes(q)) ||
          p.supported_models.some((m) => m.name.toLowerCase().includes(q)),
      )
      if (matchingSections.length === 0) return null
      return { ...ch, platforms: matchingSections }
    })
    .filter((ch): ch is UserAvailableChannel => ch !== null)
})

async function loadChannels(silent = false) {
  const isSilent = silent === true
  const cacheGen = getViewCacheGeneration()
  if (!isSilent) {
    loading.value = true
  }
  try {
    // 渠道列表和用户专属倍率并发拉取。专属倍率失败不阻塞渠道展示——
    // 失败时只是无法渲染专属倍率角标，降级为仅显示默认倍率。
    const [list, rates] = await Promise.all([
      userChannelsAPI.getAvailable(),
      userGroupsAPI.getUserGroupRates().catch((err: unknown) => {
        console.error('Failed to load user group rates:', err)
        return {} as Record<number, number>
      }),
    ])
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    channels.value = list
    userGroupRates.value = rates
    hasLoadedOnce.value = true
    setViewCache(AVAILABLE_CHANNELS_CACHE_KEY, list, { generation: cacheGen })
    setViewCache(GROUPS_RATES_CACHE_KEY, rates, { generation: cacheGen })
  } catch (err: unknown) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    if (!isSilent || !hasLoadedOnce.value) {
      appStore.showError(extractApiErrorMessage(err, t('common.error')))
    }
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void loadChannels(Boolean(cachedChannels))
})
</script>

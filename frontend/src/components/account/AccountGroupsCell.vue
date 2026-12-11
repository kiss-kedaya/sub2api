<template>
  <div
    v-if="groups && groups.length > 0"
    :class="isExpandedList ? 'max-w-full' : 'min-w-[124px] max-w-[180px]'"
    data-testid="account-groups-cell"
  >
    <!-- Never clip chips vertically with max-h + overflow-hidden; bound count explicitly instead. -->
    <div class="flex flex-wrap items-center gap-1">
      <GroupBadge
        v-for="group in displayGroups"
        :key="group.id"
        :name="group.name"
        :platform="group.platform"
        :subscription-type="group.subscription_type"
        :rate-multiplier="group.rate_multiplier ?? undefined"
        :show-rate="false"
        :title="formatGroupTooltip(group)"
        :aria-label="formatGroupTooltip(group)"
        :class="isExpandedList ? 'max-w-full' : 'max-w-[138px]'"
        class="h-[22px] text-[11px] leading-4 ring-1 ring-inset ring-default/70"
      />
      <!-- 更多数量：点开查看完整列表 -->
      <UPopover v-if="hiddenCount > 0" :content="{ side: 'bottom', align: 'start' }">
        <button
          type="button"
          class="inline-flex h-[22px] shrink-0 cursor-pointer items-center justify-center rounded-md bg-elevated/90 px-1.5 font-mono text-[11px] font-semibold tabular-nums text-muted ring-1 ring-inset ring-default transition-[transform,background-color,color,border-color] duration-150 ease-out hover:bg-accented/70 hover:text-highlighted active:scale-95 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary motion-reduce:transition-none"
          :aria-label="t('admin.accounts.groupCountTotal', { count: groups.length })"
          :title="t('admin.accounts.groupCountTotal', { count: groups.length })"
          data-testid="account-groups-more"
        >
          +{{ hiddenCount }}
        </button>
        <template #content="{ close }">
          <div class="w-max min-w-52 max-w-96 p-3">
            <div class="mb-2.5 flex items-center justify-between gap-2 border-b border-default pb-2">
              <span class="text-xs font-semibold text-highlighted">
                {{ t('admin.accounts.groupCountTotal', { count: groups.length }) }}
              </span>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-x"
                square
                :aria-label="t('common.close')"
                @click="close"
              />
            </div>
            <div class="flex max-h-64 flex-wrap gap-1.5 overflow-y-auto">
              <GroupBadge
                v-for="group in groups"
                :key="group.id"
                :name="group.name"
                :platform="group.platform"
                :subscription-type="group.subscription_type"
                :rate-multiplier="group.rate_multiplier ?? undefined"
                :show-rate="false"
                :title="formatGroupTooltip(group)"
                :aria-label="formatGroupTooltip(group)"
                class="h-[22px] text-[11px] leading-4 ring-1 ring-inset ring-default/70"
              />
            </div>
          </div>
        </template>
      </UPopover>
    </div>
  </div>
  <span v-else class="text-sm text-dimmed">-</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import GroupBadge from '@/components/common/GroupBadge.vue'
import type { Group } from '@/types'

export type AccountGroupCellItem = Pick<
  Group,
  'id' | 'name' | 'platform' | 'subscription_type'
> & {
  rate_multiplier?: number | null
}

interface Props {
  groups: AccountGroupCellItem[] | null | undefined
  maxDisplay?: number
}

const props = withDefaults(defineProps<Props>(), {
  maxDisplay: 3
})

const { t } = useI18n()

const isExpandedList = computed(() => props.maxDisplay > 4)

// 显示的分组（最多显示 maxDisplay 个；超出时留 1 个位置给 +N 按钮）
const displayGroups = computed(() => {
  if (!props.groups) return []
  const limit = Math.max(1, props.maxDisplay)
  if (props.groups.length <= limit) {
    return props.groups
  }
  return props.groups.slice(0, Math.max(1, limit - 1))
})

// 隐藏的数量
const hiddenCount = computed(() => {
  if (!props.groups) return 0
  return Math.max(0, props.groups.length - displayGroups.value.length)
})

function formatGroupTooltip(group: AccountGroupCellItem): string {
  const rate = group.rate_multiplier
  if (typeof rate === 'number' && Number.isFinite(rate)) {
    const formattedRate = Number(rate.toFixed(6)).toString()
    return t('admin.accounts.groupRateTooltip', {
      name: group.name,
      rate: formattedRate
    })
  }
  return group.name
}
</script>

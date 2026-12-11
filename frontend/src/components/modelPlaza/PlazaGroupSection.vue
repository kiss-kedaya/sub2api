<template>
  <section class="plaza-group rounded-xl">
    <!-- 分组头部:名称/平台/倍率徽章/专属/订阅徽章 + 描述 -->
    <header class="plaza-group-header px-4 py-4 sm:px-5">
      <div class="flex flex-wrap items-center gap-2">
        <GroupBadge
          :name="group.name"
          :platform="group.platform as GroupPlatform"
          :subscription-type="(group.subscription_type || 'standard') as SubscriptionType"
          :rate-multiplier="group.rate_multiplier"
          :user-rate-multiplier="group.user_rate_multiplier ?? null"
          :peak-rate-enabled="group.peak_rate_enabled"
          :peak-start="group.peak_start"
          :peak-end="group.peak_end"
          :peak-rate-multiplier="group.peak_rate_multiplier"
          always-show-rate
        />
        <span v-if="group.is_exclusive" class="plaza-chip rounded-md">
          <Icon name="shield" size="xs" class="h-3 w-3" />
          {{ t('modelPlaza.badges.exclusive') }}
        </span>
        <span v-if="group.subscription_type === 'subscription'" class="plaza-chip rounded-md">
          {{ t('modelPlaza.badges.subscription') }}
        </span>
        <span
          v-if="group.quality_status"
          class="plaza-chip rounded-md"
          :class="group.quality_status === 'suspect' ? 'plaza-chip-warn' : 'plaza-chip-ok'"
        >
          <Icon :name="group.quality_status === 'suspect' ? 'exclamationTriangle' : 'checkCircle'" size="xs" class="h-3 w-3" />
          {{ t(`modelPlaza.badges.quality.${group.quality_status}`) }}
        </span>
      </div>
      <p v-if="group.description" class="plaza-group-copy">
        {{ group.description }}
      </p>
      <p
        v-if="peakNote"
        class="mt-1.5 inline-flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400"
      >
        <Icon name="clock" size="xs" class="h-3 w-3" />
        {{ peakNote }}
      </p>
      <p
        v-if="independentMediaRateNote"
        class="mt-1.5 flex items-center gap-1 text-xs text-amber-700 dark:text-amber-400"
      >
        <Icon name="infoCircle" size="xs" class="h-3 w-3 shrink-0" />
        <span>{{ independentMediaRateNote }}</span>
      </p>
      <p
        v-if="longContextNote"
        class="mt-1.5 flex items-center gap-1 text-xs text-muted"
      >
        <Icon name="infoCircle" size="xs" class="h-3 w-3" />
        {{ longContextNote }}
      </p>
    </header>

    <!-- 模型价格表:整行(含 hover 底色/分区底色)顶到卡片边缘,左右留白由表格首列/末列的 padding 提供 -->
    <div>
      <PlazaModelPricingTable
        v-if="group.models.length > 0"
        :models="group.models"
        :platform="group.platform"
        :rate-multiplier="group.rate_multiplier"
        :user-rate-multiplier="group.user_rate_multiplier ?? null"
        :image-rate-independent="group.image_rate_independent"
        :image-rate-multiplier="group.image_rate_multiplier"
        :video-rate-independent="group.video_rate_independent"
        :video-rate-multiplier="group.video_rate_multiplier"
        :tool-rate-independent="group.tool_rate_independent"
        :tool-rate-multiplier="group.tool_rate_multiplier"
        :peak-window="peakWindow"
        :peak-rate-multiplier="group.peak_rate_multiplier"
      />
      <p v-else class="px-5 py-4 text-center text-sm text-dimmed">
        {{ t('modelPlaza.detail.noModels') }}
      </p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import PlazaModelPricingTable from './PlazaModelPricingTable.vue'
import type { ModelPlazaGroup } from '@/api/modelPlaza'
import type { GroupPlatform, SubscriptionType } from '@/types'
import { hasPeakRate, formatPeakRateWindow, serverTimezoneLabel } from '@/utils/peak-rate'
import { useAppStore } from '@/stores/app'

const props = defineProps<{
  group: ModelPlazaGroup
}>()

const { t } = useI18n()
const appStore = useAppStore()

/** 高峰窗口描述(含倍率与服务器时区标注);分组未启用高峰为空串。 */
const peakWindow = computed(() => {
  if (!hasPeakRate(props.group)) return ''
  return formatPeakRateWindow(
    props.group,
    serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset)
  )
})

const peakNote = computed(() => {
  if (!peakWindow.value) return ''
  return t('modelPlaza.detail.peakNote', {
    window: peakWindow.value,
    multiplier: props.group.peak_rate_multiplier
  })
})

/**
 * 分组启用了生图/视频/DeepSeek工具独立倍率时，在组头明确说明这些计费按独立固定倍率计算，
 * 不随分组或个人专属倍率变动，避免与顶部倍率徽章产生误解。
 */
const independentMediaRateNote = computed(() => {
  const items: string[] = []
  if (props.group.image_rate_independent === true) {
    items.push(
      t('modelPlaza.detail.independentRateItemImage', {
        multiplier: props.group.image_rate_multiplier ?? 1
      })
    )
  }
  if (props.group.video_rate_independent === true) {
    items.push(
      t('modelPlaza.detail.independentRateItemVideo', {
        multiplier: props.group.video_rate_multiplier ?? 1
      })
    )
  }
  if (props.group.platform === 'deepseek' && props.group.tool_rate_independent === true) {
    items.push(
      t('modelPlaza.detail.independentRateItemTool', {
        multiplier: props.group.tool_rate_multiplier ?? 1
      })
    )
  }
  if (items.length === 0) return ''
  return t('modelPlaza.detail.independentRateNote', { items: items.join(' · ') })
})

/**
 * 分组关闭了长上下文阶梯、但组内有模型官方带阶梯时提示:实付列只展示基础档,
 * 官方阶梯仅供参考。字段缺失(旧后端)不提示。
 */
const longContextNote = computed(() => {
  if (props.group.long_context_pricing_enabled !== false) return ''
  const hasOfficialLadder = props.group.models.some(
    (m) => (m.official_pricing?.intervals?.length ?? 0) > 1
  )
  return hasOfficialLadder ? t('modelPlaza.detail.longContextDisabledNote') : ''
})
</script>

<style scoped>
.plaza-group {
  min-width: 0;
  overflow: hidden;
  border: 1px solid var(--signal-line, #dedee4);
  background: var(--signal-surface, #ffffff);
  box-shadow: var(--signal-shadow);
}

.plaza-group-header {
  border-bottom: 1px solid var(--signal-line);
}

/* One hairline card: no heavy top rule on the header; small shadow in light mode only. */
.console-signal .plaza-group .plaza-group-header { border-top: 0; }

.plaza-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 22px;
  padding: 0 8px;
  background: var(--signal-raised, #f5f5f8);
  color: var(--signal-muted, #63636c);
  font-size: 12px;
  font-weight: 500;
}

.plaza-chip-ok {
  background: rgba(16, 185, 129, 0.12);
  color: #059669;
}

.plaza-chip-warn {
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
}

.plaza-group-copy {
  margin-top: 8px;
  color: var(--signal-muted, #63636c);
  font-size: 13px;
}

.plaza-group :deep(thead) {
  background: var(--signal-raised);
}

.plaza-group :deep(th) {
  letter-spacing: 0;
}
</style>

<style>
html:not(.dark) .console-signal .plaza-group {
  box-shadow: 0 1px 2px rgba(10, 10, 10, 0.05);
}

html.dark .plaza-group .plaza-chip-ok {
  background: rgba(110, 231, 183, 0.14);
  color: #6ee7b7;
}

html.dark .plaza-group .plaza-chip-warn {
  background: rgba(251, 207, 104, 0.15);
  color: #fbcf68;
}
</style>

<template>
  <span v-if="props.quotas === undefined" class="text-xs text-dimmed">…</span>
  <span
    v-else-if="configured.length === 0"
    class="text-xs text-dimmed"
    :title="t('admin.users.platformQuota.cellNotConfigured')"
    :aria-label="t('admin.users.platformQuota.cellNotConfigured')"
  >—</span>
  <div v-else class="space-y-1 text-xs">
    <div
      v-for="row in configured"
      :key="row.platform"
      class="flex items-center gap-1.5 whitespace-nowrap leading-4"
    >
      <span class="w-16 shrink-0 truncate font-mono text-[11px] font-medium text-default" :title="row.platform">{{ row.platform }}</span>
      <span
        class="h-1.5 w-8 shrink-0 overflow-hidden rounded-full bg-accented"
        aria-hidden="true"
      >
        <span
          :class="['block h-full w-full origin-left rounded-full transition-[transform,background-color] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none', peakBarClass(row)]"
          :style="{ transform: `scaleX(${peakRatio(row)})` }"
        />
      </span>
      <span class="text-[11px] text-muted">
        {{ t('admin.users.platformQuota.windowDaily') }}
        <span :class="['tabular-nums', windowValueClass(row.daily_usage_usd, row.daily_limit_usd)]">{{ fmtUsd(row.daily_usage_usd) }}/{{ fmtLimit(row.daily_limit_usd) }}</span>
      </span>
      <span class="text-[11px] text-muted">
        {{ t('admin.users.platformQuota.windowWeekly') }}
        <span :class="['tabular-nums', windowValueClass(row.weekly_usage_usd, row.weekly_limit_usd)]">{{ fmtUsd(row.weekly_usage_usd) }}/{{ fmtLimit(row.weekly_limit_usd) }}</span>
      </span>
      <span class="text-[11px] text-muted">
        {{ t('admin.users.platformQuota.windowMonthly') }}
        <span :class="['tabular-nums', windowValueClass(row.monthly_usage_usd, row.monthly_limit_usd)]">{{ fmtUsd(row.monthly_usage_usd) }}/{{ fmtLimit(row.monthly_limit_usd) }}</span>
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PlatformQuotaItem, PlatformQuotaPlatform } from '@/api/admin/users'

const props = defineProps<{ quotas?: PlatformQuotaItem[] }>()
const { t } = useI18n()

const PLATFORM_ORDER: PlatformQuotaPlatform[] = ['anthropic', 'openai', 'gemini', 'antigravity', 'grok']

// 仅展示「至少一档限额非空」的平台（配额列，非用量列）
const configured = computed(() => {
  if (!props.quotas) return []
  return props.quotas
    .filter(
      (q) =>
        q.daily_limit_usd != null ||
        q.weekly_limit_usd != null ||
        q.monthly_limit_usd != null
    )
    .slice()
    .sort((a, b) => PLATFORM_ORDER.indexOf(a.platform) - PLATFORM_ORDER.indexOf(b.platform))
})

function ratioOf(used: number, limit: number | null): number {
  if (limit == null || limit <= 0) return 0
  return Math.max(0, (used || 0) / limit)
}

function peakRatio(row: PlatformQuotaItem): number {
  const max = Math.max(
    ratioOf(row.daily_usage_usd, row.daily_limit_usd),
    ratioOf(row.weekly_usage_usd, row.weekly_limit_usd),
    ratioOf(row.monthly_usage_usd, row.monthly_limit_usd),
  )
  return Math.min(max, 1)
}

function peakBarClass(row: PlatformQuotaItem): string {
  const max = Math.max(
    ratioOf(row.daily_usage_usd, row.daily_limit_usd),
    ratioOf(row.weekly_usage_usd, row.weekly_limit_usd),
    ratioOf(row.monthly_usage_usd, row.monthly_limit_usd),
  )
  if (max >= 1) return 'bg-error'
  if (max >= 0.8) return 'bg-warning'
  return 'bg-primary'
}

function windowValueClass(used: number, limit: number | null): string {
  if (limit == null) return 'text-dimmed'
  if (limit > 0 && used >= limit) return 'font-semibold text-error'
  if (limit > 0 && used >= limit * 0.8) return 'font-medium text-warning'
  return 'font-medium text-highlighted'
}

// 去尾零、最多 2 位小数：100→"100"，90.5→"90.5"，0.42→"0.42"
function fmtUsd(n: number): string {
  if (n == null || Number.isNaN(n)) return '0'
  return String(Math.round(n * 100) / 100)
}
function fmtLimit(n: number | null): string {
  return n == null ? '—' : fmtUsd(n)
}
</script>

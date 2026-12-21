<template>
  <div class="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-default bg-default px-3.5 py-2.5">
    <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
      <Select
        :model-value="modelValue"
        :options="options"
        :searchable="options.length > 5"
        size="sm"
        class="w-full min-w-44 sm:w-auto sm:min-w-56"
        :aria-label="t('upstreamChannels.common.upstream')"
        @update:model-value="onSelect"
      />
      <template v-if="channel">
        <UBadge
          :color="channel.site_kind === 'newapi' ? 'info' : 'neutral'"
          variant="subtle"
          size="sm"
          class="shrink-0"
        >
          {{ channel.site_kind === 'newapi' ? t('upstreamChannels.siteKind.newapi') : t('upstreamChannels.siteKind.sub2api') }}
        </UBadge>
        <UBadge
          :color="channel.has_session ? 'success' : 'warning'"
          variant="subtle"
          size="sm"
          class="shrink-0"
        >
          {{ channel.has_session ? t('upstreamChannels.channels.signedIn') : t('upstreamChannels.channels.signedOut') }}
        </UBadge>
        <div
          v-if="showBalance"
          class="inline-flex items-center gap-1 rounded-lg border border-default bg-muted/50 px-2.5 py-1 text-xs tabular-nums"
          data-test="context-bar-balance"
        >
          <span class="text-muted">{{ t('upstreamChannels.common.balanceLabel') }}</span>
          <span class="font-semibold text-highlighted">
            {{ balance ? formatUpstreamMoney(balance.balance, balance.unit || 'USD') : '—' }}
          </span>
          <UButton
            icon="i-lucide-refresh-cw"
            color="neutral"
            variant="ghost"
            size="xs"
            class="-my-1 -mr-1.5 size-6 max-sm:min-h-9 max-sm:min-w-9"
            :loading="balancing"
            :aria-label="t('upstreamChannels.channels.syncBalance')"
            :title="t('upstreamChannels.channels.syncBalance')"
            @click="emit('refresh-balance')"
          />
        </div>
      </template>
      <slot name="filters" />
    </div>
    <div v-if="$slots.actions" class="flex flex-wrap items-center gap-2">
      <slot name="actions" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import { formatUpstreamMoney } from '@/composables/useUpstreamChannelsWorkspace'
import type { UpstreamChannel, UpstreamChannelBalanceDetail } from '@/api/admin/upstreamChannel'

defineProps<{
  modelValue: number | null
  options: Array<{ label: string; value: number | null }>
  channel: UpstreamChannel | null
  balance?: UpstreamChannelBalanceDetail | null
  balancing?: boolean
  showBalance?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [value: number | null]
  'refresh-balance': []
}>()

const { t } = useI18n()

function onSelect(value: unknown) {
  if (value === null || value === undefined || value === '') {
    emit('update:modelValue', null)
    return
  }
  const num = Number(value)
  emit('update:modelValue', Number.isFinite(num) && num > 0 ? num : null)
}
</script>

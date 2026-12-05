<template>
  <PageToolbar>
    <template #left>
      <UInput
        v-model="search"
        type="search"
        name="channel-monitor-search"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck="false"
        data-lpignore="true"
        data-1p-ignore="true"
        data-bwignore="true"
        data-form-type="other"
        icon="i-lucide-search"
        :ui="searchInputUi"
        class="w-64 max-w-full"
        :placeholder="t('admin.channelMonitor.searchPlaceholder')"
        :aria-label="t('admin.channelMonitor.searchPlaceholder')"
        @input="emit('search-input')"
      >
        <template v-if="search" #trailing>
          <button
            type="button"
            data-testid="monitor-filter-search-clear"
            class="inline-flex size-6 items-center justify-center rounded-md text-dimmed transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted active:scale-95 focus:outline-none focus-visible:outline-2 focus-visible:outline-primary"
            :aria-label="t('common.clear')"
            :title="t('common.clear')"
            @mousedown.prevent
            @click="clearSearch"
          >
            <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
          </button>
        </template>
      </UInput>
      <Select v-model="provider" :options="providerFilterOptions" :placeholder="t('admin.channelMonitor.allProviders')" class="w-44" @change="$emit('reload')" />
      <Select v-model="enabled" :options="enabledFilterOptions" :placeholder="t('admin.channelMonitor.enabledFilter')" class="w-40" @change="$emit('reload')" />
    </template>
    <template #right>
      <UButton icon="i-lucide-refresh-cw" color="neutral" variant="outline" :disabled="loading" :aria-label="t('common.refresh')" @click="$emit('reload')" />
      <UButton icon="i-lucide-settings-2" color="neutral" variant="outline" :label="t('admin.channelMonitor.template.manageButton')" @click="$emit('manage-templates')" />
      <UButton icon="i-lucide-plus" :label="t('admin.channelMonitor.createButton')" @click="$emit('create')" />
    </template>
  </PageToolbar>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Provider } from '@/api/admin/channelMonitor'
import Select from '@/components/common/Select.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import {
  PROVIDER_OPENAI,
  PROVIDER_ANTHROPIC,
  PROVIDER_GEMINI,
  PROVIDER_GROK,
  PROVIDER_ANTIGRAVITY,
  PROVIDER_KIMI,
  PROVIDER_ZHIPU,
  PROVIDER_DEEPSEEK,
  PROVIDER_MINIMAX,
} from '@/constants/channelMonitor'

defineProps<{ loading: boolean }>()
const emit = defineEmits<{
  (e: 'reload'): void
  (e: 'create'): void
  (e: 'manage-templates'): void
  (e: 'search-input'): void
}>()
const search = defineModel<string>('search', { required: true })
const provider = defineModel<Provider | ''>('provider', { required: true })
const enabled = defineModel<'' | 'true' | 'false'>('enabled', { required: true })
const { t } = useI18n()
const searchInputUi = computed(() => ({
  base: [
    'h-10 rounded-xl focus:outline-none focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-primary/20 focus-visible:ring-primary',
    search.value ? 'pe-10' : ''
  ]
    .filter(Boolean)
    .join(' '),
  trailing: 'pe-2'
}))
function clearSearch() {
  search.value = ''
  emit('search-input')
}
const providerFilterOptions = computed(() => [
  { value: '', label: t('admin.channelMonitor.allProviders') },
  { value: PROVIDER_OPENAI, label: t('monitorCommon.providers.openai') },
  { value: PROVIDER_ANTHROPIC, label: t('monitorCommon.providers.anthropic') },
  { value: PROVIDER_GEMINI, label: t('monitorCommon.providers.gemini') },
  { value: PROVIDER_GROK, label: t('monitorCommon.providers.grok') },
  { value: PROVIDER_ANTIGRAVITY, label: t('monitorCommon.providers.antigravity') },
  { value: PROVIDER_KIMI, label: t('monitorCommon.providers.kimi') },
  { value: PROVIDER_ZHIPU, label: t('monitorCommon.providers.zhipu') },
  { value: PROVIDER_DEEPSEEK, label: t('monitorCommon.providers.deepseek') },
  { value: PROVIDER_MINIMAX, label: t('monitorCommon.providers.minimax') },
])
const enabledFilterOptions = computed(() => [
  { value: '', label: t('admin.channelMonitor.allStatus') },
  { value: 'true', label: t('admin.channelMonitor.onlyEnabled') },
  { value: 'false', label: t('admin.channelMonitor.onlyDisabled') },
])
</script>

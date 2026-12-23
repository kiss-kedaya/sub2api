<template>
  <DashboardQuickLinks :items="items" :label="t('dashboard.quickActions')" />
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { getActivePinia } from 'pinia'
import { useI18n } from 'vue-i18n'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
import { useAuthStore } from '@/stores/auth'
import { isRestrictedInSimpleMode } from '@/router/simpleMode'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import DashboardQuickLinks from '@/components/dashboard/DashboardQuickLinks.vue'
import type { DashboardQuickLink } from '@/components/dashboard/dashboardUi'

const { t } = useI18n()
const authStore = useAuthStore()
const { canUseBatchImage, refreshBatchImageAccess } = useBatchImageAccess()
const aiToolsEnabled = computed(() => (getActivePinia() ? isFeatureFlagEnabled(FeatureFlags.aiTools) : true))

const items = computed<DashboardQuickLink[]>(() => {
  const all: DashboardQuickLink[] = [
    { label: t('dashboard.createApiKey'), to: '/keys?create=1', icon: 'i-kubai-key-round' },
    { label: t('connectHub.title'), to: '/connect/magpie', icon: 'i-kubai-feather', primary: true },
    ...(aiToolsEnabled.value ? [{ label: t('dashboard.infiniteCanvas'), to: '/infinite-canvas', icon: 'i-kubai-layout-grid' }] : []),
    { label: t('dashboard.viewUsage'), to: '/usage', icon: 'i-kubai-chart-column-increasing' },
    ...(aiToolsEnabled.value && canUseBatchImage.value ? [{ label: t('dashboard.batchImageAgent'), to: '/batch-image', icon: 'i-kubai-sparkles' }] : []),
    { label: t('dashboard.redeemCode'), to: '/redeem', icon: 'i-kubai-gift' },
  ]
  // Simple mode redirects these routes back to the dashboard, so offering the
  // card reads as a dead click; the sidebar hides the same entries (#400).
  return authStore.isSimpleMode ? all.filter((item) => !isRestrictedInSimpleMode(item.to)) : all
})

onMounted(() => {
  if (aiToolsEnabled.value) {
    void refreshBatchImageAccess()
  }
})
</script>

<template>
  <AppLayout>
    <MonitorDashboardPanel
      :scope="isAdmin ? 'admin' : 'user'"
      :show-throughput="showThroughput"
      :show-user-ranking="showUserRanking"
      :show-error-details="isAdmin"
      :sync-route-query="true"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import MonitorDashboardPanel from '@/features/channel-monitor-v2/MonitorDashboardPanel.vue'
import { useAuthStore } from '@/stores/auth'
import {
  isChannelMonitorThroughputHidden,
  isChannelMonitorUserRankingHidden,
} from '@/utils/featureFlags'

const authStore = useAuthStore()
const isAdmin = computed(() => authStore.isAdmin)
/** Admins always see RPM/TPM; users honor the hide-throughput system setting. */
const showThroughput = computed(() => isAdmin.value || !isChannelMonitorThroughputHidden())
/** Admins always see ranking; users honor the hide-user-ranking system setting. */
const showUserRanking = computed(() => isAdmin.value || !isChannelMonitorUserRankingHidden())
</script>

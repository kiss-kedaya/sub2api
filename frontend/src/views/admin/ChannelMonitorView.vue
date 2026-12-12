<template>
  <AppLayout>
    <div class="w-full min-w-0 space-y-6 pb-8">
      <AdminPageHeader :title="t('admin.channelMonitor.title')" :description="t('channelMonitorV2.admin.descriptionV2')" />
      <MonitorSettingsPanel />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import '@/components/admin/page/admin-page.css'
import MonitorSettingsPanel from '@/features/channel-monitor-v2/MonitorSettingsPanel.vue'

const { t } = useI18n()
</script>

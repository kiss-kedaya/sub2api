<template>
  <AppLayout>
    <ChannelManagementPanel :adapter="adminChannelsAdapter" />
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import ChannelManagementPanel from '@/components/admin/channel/ChannelManagementPanel.vue'
import { createAdminChannelsAdapter } from '@/components/admin/channel/channelAdapter'

const adminChannelsAdapter = createAdminChannelsAdapter()
</script>

<template>
  <AppLayout>
    <div class="space-y-5">
      <AdminWithdrawalsPanel default-source-type="affiliate" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminWithdrawalsPanel from '@/components/admin/withdrawals/AdminWithdrawalsPanel.vue'
</script>

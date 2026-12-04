<template>
  <UBadge :color="badgeColor" variant="subtle" size="sm" class="rounded-full px-2.5 font-medium whitespace-nowrap">
    {{ label }}
  </UBadge>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { InvoiceRedFlushStatus, InvoiceStatus } from '@/types/invoice'

const props = defineProps<{
  status: InvoiceStatus | string
  redFlushStatus?: InvoiceRedFlushStatus
}>()

const { t } = useI18n()

const effectiveKey = computed(() => {
  if (props.redFlushStatus === 'COMPLETED') {
    return 'redFlushed'
  }
  switch (props.status) {
    case 'PENDING_REVIEW':
      return 'pendingReview'
    case 'SUBMITTING':
      return 'submitting'
    case 'QUEUED':
      return 'queued'
    case 'UNKNOWN':
      return 'unknown'
    case 'PENDING':
      return 'pending'
    case 'COMPLETED':
      return 'completed'
    case 'REJECTED':
      return 'rejected'
    case 'CANCELLED':
      return 'cancelled'
    default:
      return 'unknown'
  }
})

const label = computed(() => t(`invoice.status.${effectiveKey.value}`))

const badgeColor = computed<'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'>(() => {
  switch (effectiveKey.value) {
    case 'pendingReview':
      return 'warning'
    case 'submitting':
    case 'queued':
    case 'pending':
      return 'info'
    case 'completed':
      return 'success'
    case 'rejected':
    case 'redFlushed':
      return 'error'
    case 'cancelled':
      return 'neutral'
    default:
      return 'warning'
  }
})
</script>

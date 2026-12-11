<template>
  <BaseDialog
    :show="show"
    :title="t('usage.exportTasks.title')"
    width="wide"
    @close="$emit('close')"
  >
    <div class="space-y-4">
      <div class="flex flex-col gap-2 rounded-xl border border-default bg-elevated/60 px-3.5 py-2.5 text-xs text-muted sm:flex-row sm:items-center sm:justify-between">
        <div class="flex items-start gap-2 sm:items-center">
          <UIcon name="i-lucide-cloud-download" class="mt-0.5 size-4 shrink-0 text-primary sm:mt-0" />
          <span>{{ t('usage.exportTasks.asyncNotice') }}</span>
        </div>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-refresh-cw"
          class="self-end sm:self-auto"
          :loading="loading"
          :label="t('common.refresh')"
          data-testid="usage-export-tasks-refresh"
          @click="$emit('refresh')"
        />
      </div>

      <div v-if="loading && jobs.length === 0" class="flex justify-center py-10">
        <UIcon name="i-lucide-loader-circle" class="size-7 animate-spin text-dimmed" />
      </div>

      <div
        v-else-if="jobs.length === 0"
        class="flex flex-col items-center justify-center rounded-xl border border-dashed border-default px-4 py-10 text-center"
        data-testid="usage-export-tasks-empty"
      >
        <UIcon name="i-lucide-file-spreadsheet" class="mb-2.5 size-9 text-dimmed" />
        <p class="text-sm font-medium text-default">{{ t('usage.exportTasks.emptyTitle') }}</p>
        <p class="mt-1 text-xs text-muted">{{ t('usage.exportTasks.emptyHint') }}</p>
      </div>

      <ul v-else class="divide-y divide-default rounded-xl border border-default bg-default" data-testid="usage-export-tasks-list">
        <li
          v-for="job in jobs"
          :key="job.id"
          class="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between"
          :data-testid="`usage-export-task-${job.id}`"
        >
          <div class="min-w-0 flex-1 space-y-1.5">
            <div class="flex flex-wrap items-center gap-2">
              <UBadge
                :color="job.format === 'xlsx' ? 'primary' : 'neutral'"
                variant="subtle"
                size="sm"
                :label="job.format === 'xlsx' ? 'Excel' : 'CSV'"
              />
              <span class="min-w-0 truncate text-sm font-medium text-highlighted" :title="job.file_name">
                {{ job.file_name || `usage_export_${job.id}.${job.format}` }}
              </span>
              <UBadge
                :color="statusColor(job.status)"
                variant="soft"
                size="sm"
                :data-testid="`usage-export-task-status-${job.id}`"
              >
                <span class="inline-flex items-center gap-1">
                  <UIcon
                    v-if="job.status === 'pending' || job.status === 'running'"
                    name="i-lucide-loader-circle"
                    class="size-3 animate-spin"
                  />
                  {{ statusLabel(job.status) }}
                </span>
              </UBadge>
              <UBadge
                v-if="job.truncated"
                color="warning"
                variant="subtle"
                size="sm"
                :label="t('usage.exportTasks.truncatedBadge')"
              />
            </div>

            <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
              <span class="tabular-nums">
                {{ t('usage.exportTasks.rowsLabel', { count: job.processed_rows.toLocaleString() }) }}
              </span>
              <span v-if="job.file_size_bytes > 0" class="tabular-nums">
                {{ formatBytes(job.file_size_bytes) }}
              </span>
              <span class="tabular-nums">
                {{ formatDateTime(job.created_at) }}
              </span>
              <span v-if="job.status === 'completed' && job.expires_at" class="tabular-nums text-dimmed">
                {{ t('usage.exportTasks.expiresAt', { time: formatDateTime(job.expires_at) }) }}
              </span>
            </div>

            <p v-if="job.status === 'failed' && job.error_message" class="text-xs text-error">
              {{ job.error_message }}
            </p>
          </div>

          <div class="flex shrink-0 items-center justify-end gap-2">
            <UButton
              v-if="job.status === 'completed'"
              color="primary"
              size="sm"
              icon="i-lucide-download"
              class="min-h-10 sm:min-h-0"
              :loading="isDownloading(job.id)"
              :label="t('usage.exportTasks.download')"
              :data-testid="`usage-export-task-download-${job.id}`"
              @click="$emit('download', job)"
            />
            <UButton
              v-if="job.status === 'pending' || job.status === 'running'"
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-x"
              class="min-h-10 sm:min-h-0"
              :loading="cancelingId === job.id"
              :label="t('usage.cancelExport')"
              :data-testid="`usage-export-task-cancel-${job.id}`"
              @click="$emit('cancel', job)"
            />
          </div>
        </li>
      </ul>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="$emit('close')" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { UsageExportJob, UsageExportStatus } from '@/api/usage'

const props = defineProps<{
  show: boolean
  jobs: UsageExportJob[]
  loading: boolean
  downloadingId?: number | null
  downloadingIds?: number[]
  cancelingId?: number | null
}>()

defineEmits<{
  close: []
  refresh: []
  download: [job: UsageExportJob]
  cancel: [job: UsageExportJob]
}>()

const { t } = useI18n()

const isDownloading = (jobId: number): boolean => {
  if (props.downloadingIds?.includes(jobId)) return true
  return props.downloadingId === jobId
}

const statusColor = (status: UsageExportStatus): 'neutral' | 'primary' | 'success' | 'error' | 'warning' => {
  switch (status) {
    case 'running':
      return 'primary'
    case 'completed':
      return 'success'
    case 'failed':
      return 'error'
    case 'expired':
      return 'warning'
    default:
      return 'neutral'
  }
}

const statusLabel = (status: UsageExportStatus): string => {
  return t(`usage.exportTasks.status.${status}`)
}

const formatBytes = (bytes: number): string => {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

const formatDateTime = (iso: string): string => {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString()
}
</script>

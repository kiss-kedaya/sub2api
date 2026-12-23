<template>
  <BaseDialog :show="!!currentJob" :title="t('batchImage.detail.title')" width="extra-wide" @close="emit('close')">
    <div v-if="currentJob" class="space-y-4">
      <div class="rounded-lg border border-default bg-muted/60 px-4 py-3">
        <div class="grid gap-x-6 gap-y-3 sm:grid-cols-2 lg:grid-cols-4">
          <div class="min-w-0 text-center">
            <p class="text-xs text-muted">{{ t('common.status') }}</p>
            <div class="mt-1 flex justify-center">
              <UBadge :color="statusBadgeColor(currentDisplayJob || currentJob)" variant="subtle" class="whitespace-nowrap">
                {{ statusLabel(t, currentDisplayJob || currentJob) }}
              </UBadge>
            </div>
          </div>
          <div class="min-w-0 text-center">
            <p class="text-xs text-muted">{{ hasChildJobs ? t('batchImage.detail.aggregatedResult') : t('batchImage.detail.result') }}</p>
            <p class="mt-1 flex items-center justify-center gap-2 font-medium tabular-nums">
              <span class="text-success">{{ (currentDisplayJob || currentJob).success_count }}</span>
              <span class="text-dimmed">/</span>
              <span :class="(currentDisplayJob || currentJob).fail_count > 0 ? 'text-error' : 'text-dimmed'">{{ (currentDisplayJob || currentJob).fail_count }}</span>
            </p>
          </div>
          <div class="min-w-0 text-center">
            <p class="text-xs text-muted">{{ t('batchImage.detail.cost') }}</p>
            <p class="mt-1 font-medium tabular-nums text-highlighted">{{ costLabel(t, currentDisplayJob || currentJob) }}</p>
          </div>
          <div class="min-w-0 text-center">
            <p class="text-xs text-muted">{{ t('batchImage.detail.downloadStatus') }}</p>
            <p class="mt-1 font-medium tabular-nums text-highlighted">
              {{ currentJob.downloaded_at ? formatDate(currentJob.downloaded_at) : t('batchImage.list.notDownloaded') }}
            </p>
          </div>
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <h3 class="text-sm font-semibold text-highlighted">{{ t('batchImage.detail.items') }}</h3>
        <UButton color="neutral" variant="outline" size="sm" icon="i-lucide-refresh-cw" :loading="refreshing || loadingItems" :disabled="refreshing || loadingItems" @click="emit('refresh')">
          {{ t('common.refresh') }}
        </UButton>
      </div>

      <div v-if="items.length" class="overflow-x-auto rounded-lg border border-default bg-default">
        <table class="w-full min-w-[860px] table-fixed divide-y divide-default text-sm">
          <colgroup>
            <col class="w-[18%]" />
            <col class="w-[34%]" />
            <col class="w-[12%]" />
            <col class="w-[10%]" />
            <col class="w-[26%]" />
          </colgroup>
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-3 text-center text-sm font-medium text-muted">{{ t('batchImage.detail.customId') }}</th>
              <th class="px-3 py-3 text-left text-sm font-medium text-muted">{{ t('batchImage.detail.prompt') }}</th>
              <th class="px-3 py-3 text-center text-sm font-medium text-muted">{{ t('common.status') }}</th>
              <th class="px-3 py-3 text-center text-sm font-medium text-muted">{{ t('batchImage.detail.preview') }}</th>
              <th class="px-3 py-3 text-center text-sm font-medium text-muted">{{ t('batchImage.detail.result') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-muted">
            <tr
              v-for="item in items"
              :key="itemKey(item)"
              class="align-middle"
              :class="detailItemRowClass(item)"
            >
              <td class="px-3 py-2.5 text-center">
                <span
                  class="block min-w-0 truncate font-mono text-sm"
                  :class="isRecoveredOriginalFailure(item) ? 'text-dimmed' : 'text-highlighted'"
                  :title="item.custom_id"
                >
                  {{ item.custom_id }}
                </span>
              </td>
              <td class="px-3 py-2.5 text-left" :class="isRecoveredOriginalFailure(item) ? 'text-dimmed' : 'text-default'">
                <div
                  class="batch-prompt-trigger cursor-default truncate rounded-sm px-1 text-sm leading-6"
                  tabindex="0"
                  @pointerenter="emit('prompt-popover-open-schedule', $event, item.prompt_preview || '-')"
                  @pointerleave="emit('prompt-popover-close-schedule')"
                  @mouseenter="emit('prompt-popover-open-schedule', $event, item.prompt_preview || '-')"
                  @mouseleave="emit('prompt-popover-close-schedule')"
                  @click="emit('prompt-popover-show', $event, item.prompt_preview || '-')"
                  @focus="emit('prompt-popover-show', $event, item.prompt_preview || '-')"
                  @focusin="emit('prompt-popover-show', $event, item.prompt_preview || '-')"
                  @blur="emit('prompt-popover-close-schedule')"
                >
                  {{ item.prompt_preview || '-' }}
                </div>
              </td>
              <td class="px-3 py-2.5 text-center">
                <UBadge :color="itemDisplayStatusBadgeColor(item)" variant="subtle" class="max-w-full truncate whitespace-nowrap" :title="itemDisplayStatusLabel(item)">
                  {{ itemDisplayStatusLabel(item) }}
                </UBadge>
              </td>
              <td class="px-3 py-2.5 text-center">
                <div class="mx-auto h-12 w-12 overflow-hidden rounded-md border border-default bg-muted">
                  <UButton
                    v-if="itemPreviewUrls[itemKey(item)] && !previewErrorIds.has(itemKey(item))"
                    color="neutral"
                    variant="ghost"
                    class="block h-full w-full overflow-hidden rounded-none p-0"
                    :title="t('batchImage.detail.previewZoom', { id: item.custom_id })"
                    @click="emit('open-preview', item)"
                  >
                    <img
                      :src="itemPreviewUrls[itemKey(item)]"
                      class="h-full w-full object-cover"
                      alt=""
                      @error="emit('preview-error', itemKey(item))"
                    />
                  </UButton>
                  <UButton
                    v-else-if="canLoadItemPreview(item)"
                    color="neutral"
                    variant="ghost"
                    square
                    :icon="previewLoadingIds.has(itemKey(item)) ? 'i-lucide-refresh-cw' : 'i-lucide-eye'"
                    class="flex h-full w-full items-center justify-center rounded-none text-muted disabled:cursor-wait disabled:opacity-70"
                    :ui="{ leadingIcon: previewLoadingIds.has(itemKey(item)) ? 'animate-spin motion-reduce:animate-none' : '' }"
                    :disabled="previewLoadingIds.has(itemKey(item))"
                    :title="previewErrorIds.has(itemKey(item)) ? t('batchImage.detail.previewReload') : t('batchImage.detail.previewLoad')"
                    @click="emit('load-preview', item)"
                  />
                  <div v-else class="flex h-full w-full items-center justify-center text-dimmed" :title="item.image_count > 0 ? t('batchImage.detail.previewUnavailable') : t('batchImage.detail.noImage')">
                    <Icon name="document" size="sm" />
                  </div>
                </div>
              </td>
              <td class="px-3 py-2.5 text-center">
                <span
                  class="inline-flex max-w-full items-center justify-center truncate rounded-md px-2.5 py-1 text-xs font-medium leading-5 ring-1 ring-inset"
                  :class="itemResultClass(item)"
                  :title="itemResultLabel(item)"
                >
                  {{ itemResultLabel(item) }}
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="rounded-lg border border-dashed border-default py-10 text-center">
        <Icon name="refresh" size="lg" class="mx-auto mb-3 text-dimmed" :class="loadingItems ? 'animate-spin motion-reduce:animate-none' : ''" />
        <p class="text-sm font-medium text-default">
          {{ loadingItems ? t('batchImage.detail.loadingItems') : t('batchImage.detail.noItems') }}
        </p>
        <p v-if="!loadingItems" class="mt-1 text-sm text-muted">
          {{ t('batchImage.detail.noItemsHint') }}
        </p>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end gap-3">
        <UButton color="neutral" variant="outline" :loading="cancelling" :disabled="!currentJob || !canCancel || cancelling" @click="emit('cancel')">
          {{ t('batchImage.actions.cancelJob') }}
        </UButton>
        <UButton
          v-if="currentJob && currentDisplayJob && canRetry"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          class="min-w-[116px] justify-center"
          :loading="retryingBatchId === currentJob.id"
          :disabled="retryingBatchId === currentJob.id"
          @click="emit('retry')"
        >
          {{ t('batchImage.actions.retryFailedItems') }}
        </UButton>
        <UButton
          icon="i-lucide-download"
          class="min-w-[112px] justify-center"
          :loading="Boolean(currentJob && downloading && downloadingBatchId === currentJob.id)"
          :disabled="!currentJob || !canDownload || downloading"
          @click="emit('download')"
        >
          {{ t('batchImage.actions.downloadZip') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <BaseDialog :show="!!previewImageItem" :title="previewImageItem?.custom_id || t('batchImage.imagePreview.title')" width="extra-wide" :z-index="60" @close="emit('close-preview')">
    <div class="space-y-3">
      <div class="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
        {{ t('batchImage.imagePreview.notice') }}
      </div>
      <div class="flex min-h-[260px] items-center justify-center rounded-lg bg-muted p-4 sm:min-h-[420px]">
        <img
          v-if="previewImageUrl"
          :src="previewImageUrl"
          class="max-h-[70dvh] max-w-full rounded-md object-contain"
          :alt="previewImageItem?.custom_id || ''"
        />
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import type { BatchImageItem, BatchImageJob } from '@/api/batchImage'
import {
  canLoadItemPreview,
  costLabel,
  formatDate,
  previewCacheKey,
  statusBadgeColor,
  statusLabel,
  type BatchImageDetailItem,
} from './types'

const props = defineProps<{
  currentJob: BatchImageJob | null
  currentDisplayJob: BatchImageJob | null
  hasChildJobs: boolean
  items: BatchImageDetailItem[]
  loadingItems: boolean
  refreshing: boolean
  cancelling: boolean
  downloading: boolean
  downloadingBatchId: string
  retryingBatchId: string
  itemPreviewUrls: Record<string, string>
  previewLoadingIds: Set<string>
  previewErrorIds: Set<string>
  previewImageItem: BatchImageItem | null
  previewImageUrl: string
  recoveredOriginalCustomIds: Set<string>
  detailRootBatchId: string
  selectedBatchId: string
  canCancel: boolean
  canRetry: boolean
  canDownload: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'refresh'): void
  (e: 'cancel'): void
  (e: 'retry'): void
  (e: 'download'): void
  (e: 'load-preview', item: BatchImageItem): void
  (e: 'open-preview', item: BatchImageItem): void
  (e: 'close-preview'): void
  (e: 'preview-error', previewKey: string): void
  (e: 'prompt-popover-open-schedule', event: MouseEvent | PointerEvent, text: string): void
  (e: 'prompt-popover-close-schedule'): void
  (e: 'prompt-popover-show', event: MouseEvent | FocusEvent, text: string): void
}>()

const { t } = useI18n()

function itemKey(item: Pick<BatchImageItem, 'batch_id' | 'custom_id'>): string {
  return previewCacheKey(item.batch_id || props.selectedBatchId || props.currentJob?.id || '', item.custom_id, 0)
}

function isRecoveredOriginalFailure(item: BatchImageDetailItem): boolean {
  const rootBatchId = props.detailRootBatchId
  return Boolean(
    rootBatchId &&
      item.batch_id === rootBatchId &&
      item.status === 'failed' &&
      props.recoveredOriginalCustomIds.has(item.custom_id),
  )
}

function detailItemRowClass(item: BatchImageDetailItem): string {
  if (isRecoveredOriginalFailure(item)) {
    return 'bg-muted/60 text-dimmed [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated/60'
  }
  return '[@media(hover:hover)_and_(pointer:fine)]:hover:bg-muted/60'
}

function itemStatusLabel(status: string): string {
  const statusKeys: Record<string, string> = {
    pending: 'pending',
    succeeded: 'succeeded',
    success: 'succeeded',
    failed: 'failed',
    cancelled: 'cancelled',
  }
  const key = statusKeys[status]
  return key ? t(`batchImage.itemStatus.${key}`) : status
}

function itemDisplayStatusLabel(item: BatchImageDetailItem): string {
  if (isRecoveredOriginalFailure(item)) return t('batchImage.itemStatus.recovered')
  return itemStatusLabel(item.status)
}

function itemStatusBadgeColor(status: string): 'primary' | 'success' | 'error' {
  if (status === 'succeeded' || status === 'success') return 'success'
  if (status === 'failed' || status === 'cancelled') return 'error'
  return 'primary'
}

function itemDisplayStatusBadgeColor(item: BatchImageDetailItem): 'primary' | 'success' | 'error' | 'neutral' {
  if (isRecoveredOriginalFailure(item)) return 'neutral'
  return itemStatusBadgeColor(item.status)
}

function friendlyItemError(error: BatchImageItem['error']): string {
  if (!error) return '-'
  if (error.code === 'EMPTY_IMAGE_OUTPUT') return t('batchImage.itemResult.emptyImageOutput')
  if (error.code === 'PROVIDER_ITEM_FAILED') return t('batchImage.itemResult.providerItemFailed')
  return error.message || error.code || '-'
}

function itemResultLabel(item: BatchImageDetailItem): string {
  if (isRecoveredOriginalFailure(item)) return t('batchImage.itemResult.recoveredByRetry')
  if (item.error) return friendlyItemError(item.error)
  if (item.status === 'succeeded' || item.status === 'success') {
    return props.itemPreviewUrls[itemKey(item)]
      ? t('batchImage.itemResult.readyPreview')
      : t('batchImage.itemResult.readyDownload')
  }
  if (item.status === 'failed') return t('batchImage.itemResult.noUsableImage')
  if (item.status === 'cancelled') return t('batchImage.itemResult.cancelled')
  return t('batchImage.itemResult.waiting')
}

function itemResultClass(item: BatchImageDetailItem): string {
  if (isRecoveredOriginalFailure(item)) return 'bg-elevated text-muted ring-default'
  if (item.error || item.status === 'failed' || item.status === 'cancelled') return 'bg-error/10 text-error ring-error/25'
  if (item.status === 'succeeded' || item.status === 'success') return 'bg-success/10 text-success ring-success/25'
  return 'bg-muted text-muted ring-default'
}
</script>

<style scoped>
.batch-prompt-trigger:focus-visible {
  outline: 2px solid var(--ui-primary);
  outline-offset: 2px;
}
</style>

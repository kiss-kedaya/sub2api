<template>
  <AppLayout>
    <TablePageLayout>
      <template #actions>
        <UserPageHeader flush :title="t('batchImageGuide.title')" :description="t('batchImageGuide.description')">
          <template #actions>
            <UButton color="neutral" variant="outline" icon="i-kubai-book-open" @click="showGuideModal = true">{{ t('batchImage.actions.usageGuide') }}</UButton>
            <UButton icon="i-kubai-plus" @click="openCreateModal">{{ t('batchImage.actions.createJob') }}</UButton>
          </template>
        </UserPageHeader>
      </template>
      <template #filters>
        <div class="flex flex-col gap-3">
          <!-- 服务端不再回读明文 key：本页直接调网关，需要用户手动粘贴一把 key，
               仅保存在页面内存里，刷新即消失，不落 localStorage。 -->
          <div class="flex flex-col gap-2 rounded-lg border border-default bg-elevated/50 px-3 py-2 sm:flex-row sm:items-center">
            <div class="flex items-center gap-1.5 text-xs font-medium text-default">
              <span>API Key</span>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                width-class="w-72"
                :content="t('batchImage.keyPanel.hint')"
                aria-label="API Key"
              />
            </div>
            <UInput
              v-model="manualApiKey"
              type="text"
              name="batch-image-api-key"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              data-lpignore="true"
              data-1p-ignore="true"
              data-bwignore="true"
              data-form-type="other"
              class="sm:ml-auto sm:w-96"
              :ui="{ base: 'secret-mask-input h-10 rounded-xl' }"
              :placeholder="t('batchImage.keyPanel.placeholder')"
              :aria-label="t('batchImage.keyPanel.placeholder')"
            />
          </div>
          <div class="flex flex-col gap-2.5 xl:flex-row xl:items-center xl:justify-between">
            <div class="grid w-full grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-[minmax(200px,240px)_156px_136px_164px] xl:w-auto">
              <div class="min-w-0">
                <SearchInput
                  v-model="filters.taskName"
                  control-size="lg"
                  :placeholder="t('batchImage.filters.searchTaskName')"
                  class="w-full"
                  @search="applyFilters"
                />
              </div>
              <Select v-model="filters.apiKeyId" :options="apiKeyFilterOptions" class="w-full" @change="applyFilters" />
              <Select v-model="filters.status" :options="statusFilterOptions" class="w-full" @change="applyFilters" />
              <Select v-model="filters.downloaded" :options="downloadFilterOptions" class="w-full" @change="applyFilters" />
            </div>
            <div class="flex flex-wrap items-center justify-start gap-2 sm:justify-end xl:shrink-0">
              <UButton color="neutral" variant="outline" icon="i-kubai-list-x" class="min-h-11 rounded-xl sm:h-10 sm:min-h-10 [@media(pointer:coarse)]:min-h-11" :disabled="loadingJobs" @click="resetFilters">
                {{ t('common.reset') }}
              </UButton>
              <UButton color="neutral" variant="outline" icon="i-kubai-rotate-cw" class="min-h-11 min-w-11 justify-center rounded-xl sm:size-10 sm:min-h-10 sm:min-w-10 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11" :ui="{ leadingIcon: loadingKeys || loadingJobs ? 'animate-spin motion-reduce:animate-none' : '' }" :disabled="loadingKeys || loadingJobs" :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="refreshPage" />
            </div>
          </div>

          <div
            v-if="selectedJobIds.size"
            class="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-default px-3 py-2 shadow-xs ring ring-default dark:shadow-none"
          >
            <i18n-t
              keypath="batchImage.list.selectedJobs"
              tag="span"
              scope="global"
              :plural="selectedJobIds.size"
              class="text-sm text-toned"
            >
              <template #count>
                <span class="font-medium tabular-nums text-highlighted">{{ selectedJobIds.size }}</span>
              </template>
            </i18n-t>
            <div class="flex flex-wrap items-center gap-2">
              <UButton
                color="neutral"
                variant="outline"
                size="sm"
                icon="i-kubai-download"
                :loading="bulkDownloading"
                :disabled="bulkDownloading || selectedDownloadableRows.length === 0"
                @click="downloadSelectedJobs"
              >
                {{ t('batchImage.actions.downloadSelected') }}
              </UButton>
              <UButton
                color="error"
                variant="outline"
                size="sm"
                icon="i-kubai-trash"
                :loading="bulkDeleting"
                :disabled="bulkDeleting"
                @click="deleteSelectedJobs"
              >
                {{ t('batchImage.actions.deleteRecords') }}
              </UButton>
            </div>
          </div>
        </div>
      </template>

      <template #table>
        <DataTable
          :columns="columns"
          :data="visibleBatchJobs"
          :loading="loadingKeys || loadingJobs"
          :expandable-actions="false"
          row-key="id"
        >
          <template #header-select>
            <div class="flex justify-center">
              <UCheckbox
                :model-value="allVisibleSelected ? true : (someVisibleSelected ? 'indeterminate' : false)"
                :aria-label="t('common.selectAll')"
                @update:model-value="toggleAllVisible(Boolean($event))"
              />
            </div>
          </template>

          <template #cell-select="{ row }">
            <div class="flex justify-center">
              <UCheckbox
                :model-value="selectedJobIds.has(row.id)"
                :aria-label="row.task_name || defaultTaskName(row.created_at)"
                @update:model-value="toggleJobSelection(row.id, Boolean($event))"
                @click.stop
              />
            </div>
          </template>

          <template #cell-id="{ row }">
            <div class="flex w-[220px] items-start gap-1" :class="row.is_child ? 'pl-6' : ''">
              <UButton
                v-if="row.child_count > 0 && !row.is_child"
                color="neutral"
                variant="ghost"
                size="xs"
                square
                :icon="expandedParentIds.has(row.id) ? 'i-kubai-chevron-down' : 'i-kubai-chevron-right'"
                class="mt-1 flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                :title="expandedParentIds.has(row.id) ? t('batchImage.list.collapseChildren') : t('batchImage.list.expandChildren', { n: row.child_count }, row.child_count)"
                :aria-label="expandedParentIds.has(row.id) ? t('batchImage.list.collapseChildren') : t('batchImage.list.expandChildren', { n: row.child_count }, row.child_count)"
                @click.stop="toggleChildRows(row.id)"
              />
              <span v-else class="w-6 shrink-0" />
              <UButton color="neutral" variant="ghost" class="min-w-0 flex-1 justify-start rounded-lg px-1 py-1 text-left font-normal [@media(pointer:coarse)]:min-h-11" @click="selectJob(row.id)">
                <span class="min-w-0 flex-1 text-left">
                  <span
                    class="flex min-w-0 items-center gap-2 text-sm font-medium"
                    :class="row.task_name ? 'text-highlighted' : 'text-muted'"
                  >
                    <span class="min-w-0 truncate">{{ row.task_name || defaultTaskName(row.created_at) }}</span>
                    <span v-if="row.child_count > 0 && !row.is_child" class="shrink-0 rounded-full bg-elevated px-2 py-0.5 text-xs font-normal tabular-nums text-toned">
                      {{ t('batchImage.list.childCount', { n: row.child_count }, row.child_count) }}
                    </span>
                    <span v-if="row.is_child" class="shrink-0 rounded-full bg-warning/10 px-2 py-0.5 text-xs font-normal text-warning">
                      {{ t('batchImage.list.childBadge') }}
                    </span>
                  </span>
                  <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs tabular-nums text-muted">
                    <span>{{ formatDate(row.created_at) }}</span>
                  </span>
                </span>
              </UButton>
            </div>
          </template>

          <template #cell-model="{ row }">
            <div class="mx-auto max-w-[180px] text-center">
              <p class="truncate text-sm text-default" :title="row.model">{{ row.model }}</p>
            </div>
          </template>

          <template #cell-api_key_name="{ value }">
            <span class="block truncate text-center text-sm text-default">
              {{ value || t('batchImage.list.keyNotRecorded') }}
            </span>
          </template>

          <template #cell-status="{ row }">
            <div class="flex justify-center">
              <UBadge :color="statusBadgeColor(displayJob(row))" variant="subtle">
                {{ statusLabel(t, displayJob(row)) }}
              </UBadge>
            </div>
          </template>

          <template #cell-counts="{ row }">
            <div class="flex items-center justify-center gap-2 text-sm tabular-nums">
              <span class="text-success">{{ displayJob(row).success_count }}</span>
              <span class="text-dimmed">/</span>
              <span :class="displayJob(row).fail_count > 0 ? 'text-error' : 'text-dimmed'">{{ displayJob(row).fail_count }}</span>
              <span class="text-xs text-dimmed">{{ t('batchImage.list.totalCount', { n: displayJob(row).item_count }) }}</span>
            </div>
          </template>

          <template #cell-cost="{ row }">
            <span class="block text-center text-sm tabular-nums text-default">
              {{ costLabel(t, displayJob(row)) }}
            </span>
          </template>

          <template #cell-downloaded="{ row }">
            <span class="block text-center text-sm tabular-nums" :class="row.downloaded_at ? 'text-success' : 'text-muted'">
              {{ row.downloaded_at ? formatDate(row.downloaded_at) : t('batchImage.list.notDownloaded') }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-center gap-1">
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-kubai-eye"
                class="batch-row-action rounded-lg p-1.5 text-muted [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                :title="t('batchImage.actions.viewDetail')"
                @click="selectJob(row.id)"
              >
                <span class="text-xs">{{ t('common.view') }}</span>
              </UButton>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                :icon="isDownloadingJob(row.id) ? 'i-kubai-rotate-cw' : 'i-kubai-download'"
                class="batch-row-action rounded-lg p-1.5 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                :class="canDownload(row) ? 'text-muted' : 'text-dimmed opacity-50'"
                :ui="{ leadingIcon: isDownloadingJob(row.id) ? 'animate-spin motion-reduce:animate-none' : '' }"
                :disabled="!canDownload(row) || downloading"
                :title="t('batchImage.actions.downloadZip')"
                @click="downloadJob(row)"
              >
                <span class="text-xs">{{ t('batchImage.actions.download') }}</span>
              </UButton>
              <div v-if="canRetry(row) || canDeleteRecord(row)">
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-kubai-more-horizontal"
                  class="batch-row-action rounded-lg p-1.5 text-muted [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                  :class="{ 'bg-elevated text-highlighted': openMoreJobId === row.id }"
                  :title="t('batchImage.actions.moreActions')"
                  @click.stop="toggleMoreMenu(row, $event)"
                >
                  <span class="text-xs">{{ t('common.more') }}</span>
                </UButton>
              </div>
            </div>
          </template>

          <template #empty>
            <div class="flex min-h-[260px] flex-col items-center justify-center py-6 md:min-h-[300px]">
              <Icon name="sparkles" size="xl" class="mb-4 h-12 w-12 text-dimmed" />
              <p class="text-lg font-medium text-highlighted">{{ t('batchImage.list.empty') }}</p>
              <p class="mt-1 text-sm text-muted">
                {{ t('batchImage.list.emptyHint') }}
              </p>
            </div>
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <div
          v-if="visibleBatchJobs.length > 0 || pagination.page > 1"
          class="flex flex-col gap-3 border-t border-default bg-default px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:px-6"
        >
          <div class="flex flex-wrap items-center gap-3 text-sm text-default">
            <i18n-t keypath="batchImage.pagination.pageNumber" tag="span" scope="global">
              <template #page>
                <span class="font-medium tabular-nums">{{ pagination.page }}</span>
              </template>
            </i18n-t>
            <i18n-t keypath="batchImage.pagination.pageItems" tag="span" scope="global">
              <template #count>
                <span class="font-medium tabular-nums">{{ visibleBatchJobs.length }}</span>
              </template>
            </i18n-t>
            <div class="flex items-center gap-2">
              <span>{{ t('pagination.perPage') }}</span>
              <Select
                v-model="pagination.page_size"
                :options="batchPageSizeOptions"
                class="w-24"
                @change="handlePageSizeChange"
              />
            </div>
          </div>
          <div class="flex items-center justify-end gap-2">
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-kubai-chevron-left"
              class="min-h-11 sm:min-h-9"
              :disabled="pagination.page <= 1 || loadingJobs"
              @click="handlePageChange(pagination.page - 1)"
            >
              {{ t('pagination.previous') }}
            </UButton>
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              trailing-icon="i-kubai-chevron-right"
              class="min-h-11 sm:min-h-9"
              :disabled="!pagination.has_more || loadingJobs"
              @click="handlePageChange(pagination.page + 1)"
            >
              {{ t('pagination.next') }}
            </UButton>
          </div>
        </div>
      </template>
    </TablePageLayout>

    <Teleport to="body">
      <div
        v-if="openMoreJobId"
        ref="moreMenuRef"
        class="fixed z-50 w-44 max-w-[calc(100vw-16px)] max-h-[calc(100dvh-16px)] origin-(--transform-origin) overflow-y-auto rounded-xl bg-default py-1 text-sm shadow-(--app-shadow-popover) ring ring-default"
        :style="moreMenuStyle"
        @click.stop
      >
        <template v-for="job in batchJobs" :key="job.id">
          <template v-if="job.id === openMoreJobId">
            <UButton
              v-if="canRetry(job)"
              color="neutral"
              variant="ghost"
              icon="i-kubai-rotate-cw"
              class="min-h-11 w-full justify-start rounded-none px-3 py-2 text-left sm:min-h-0"
              :loading="retryingBatchId === job.id"
              :disabled="retryingBatchId === job.id"
              @click="retryFailedJob(job)"
            >
              {{ t('batchImage.actions.retryFailedItems') }}
            </UButton>
            <UButton
              v-if="canDeleteRecord(job)"
              color="error"
              variant="ghost"
              icon="i-kubai-trash"
              class="min-h-11 w-full justify-start rounded-none px-3 py-2 text-left sm:min-h-0"
              :loading="deletingBatchId === job.id"
              :disabled="deletingBatchId === job.id"
              @click="deleteJob(job)"
            >
              {{ t('batchImage.actions.deleteRecords') }}
            </UButton>
          </template>
        </template>
      </div>
    </Teleport>

    <Teleport to="body">
      <div
        v-if="promptPopover.visible"
        ref="promptPopoverRef"
        class="batch-prompt-popover fixed z-50 flex max-h-[calc(100dvh-32px)] origin-(--transform-origin) flex-col rounded-lg border border-default bg-default p-3 text-sm text-highlighted shadow-(--app-shadow-popover) ring ring-default"
        :style="promptPopover.style"
        @mouseenter="cancelPromptPopoverClose"
        @mouseleave="schedulePromptPopoverClose"
      >
        <div class="mb-2 flex shrink-0 items-center justify-between gap-3">
          <span class="text-xs font-medium text-muted">{{ t('batchImage.promptPopover.title') }}</span>
          <UButton
            color="primary"
            variant="ghost"
            size="xs"
            class="[@media(pointer:coarse)]:min-h-11"
            @click="copyPromptPopover"
          >
            {{ t('common.copy') }}
          </UButton>
        </div>
        <p class="min-h-0 max-h-48 flex-1 overflow-y-auto whitespace-pre-wrap wrap-anywhere leading-6 selection:bg-primary/20 selection:text-highlighted">
          {{ promptPopover.text }}
        </p>
      </div>
    </Teleport>

    <BatchImageDetailDialog
      :current-job="currentJob"
      :current-display-job="currentDisplayJob"
      :has-child-jobs="Boolean(currentJob && hasChildJobs(currentJob.id))"
      :items="items"
      :loading-items="loadingItems"
      :refreshing="refreshing"
      :cancelling="cancelling"
      :downloading="downloading"
      :downloading-batch-id="downloadingBatchId"
      :retrying-batch-id="retryingBatchId"
      :item-preview-urls="itemPreviewUrls"
      :preview-loading-ids="previewLoadingIds"
      :preview-error-ids="previewErrorIds"
      :preview-image-item="previewImageItem"
      :preview-image-url="previewImageUrl"
      :recovered-original-custom-ids="recoveredOriginalCustomIds"
      :detail-root-batch-id="detailRootBatchId()"
      :selected-batch-id="selectedBatchId"
      :can-cancel="Boolean(currentJob && canCancel(currentJob))"
      :can-retry="Boolean(currentDisplayJob && canRetry(currentDisplayJob))"
      :can-download="Boolean(currentJob && canDownload(currentJob))"
      @close="closeDetail"
      @refresh="refreshDetail"
      @cancel="cancelSelected"
      @retry="retrySelected"
      @download="downloadSelected"
      @load-preview="loadItemPreview"
      @open-preview="openImagePreview"
      @close-preview="closeImagePreview"
      @preview-error="handlePreviewError"
      @prompt-popover-open-schedule="schedulePromptPopoverOpen"
      @prompt-popover-close-schedule="schedulePromptPopoverClose"
      @prompt-popover-show="showPromptPopover"
    />

    <BatchImageCreateDialog
      ref="createDialogRef"
      :show="showCreateModal"
      v-model:task-name="form.taskName"
      v-model:api-key-id="form.apiKeyId"
      v-model:model="form.model"
      v-model:response-mime-type="form.responseMimeType"
      :manual-api-key="manualApiKey"
      :prompt-rows="promptRows"
      :loading-keys="loadingKeys"
      :loading-models="loadingModels"
      :submitting="submitting"
      :gemini-api-keys="geminiApiKeys"
      :selected-api-key="selectedApiKey"
      :available-batch-image-models="availableBatchImageModels"
      :model-load-error="modelLoadError"
      :selected-model-reference-limit="selectedModelReferenceLimit"
      :estimated-output-count="estimatedOutputCount"
      :parsed-items-count="parsedItems.length"
      @update:manual-api-key="manualApiKey = $event"
      @update:prompt-rows="promptRows = $event"
      @close="closeCreateModal"
      @submit="submitJob"
    />

    <BaseDialog :show="showGuideModal" :title="t('batchImage.guide.title')" width="wide" @close="showGuideModal = false">
      <div class="space-y-5">
        <section class="space-y-3">
          <h3 class="text-sm font-semibold text-highlighted">{{ t('batchImage.guide.uiTitle') }}</h3>
          <div class="rounded-lg border border-default bg-muted p-3 text-sm leading-6 text-default">
            <p>{{ t('batchImage.guide.step1') }}</p>
            <p>{{ t('batchImage.guide.step2') }}</p>
            <p>{{ t('batchImage.guide.step3') }}</p>
            <p>{{ t('batchImage.guide.step4') }}</p>
          </div>
        </section>
        <section class="space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <h3 class="text-sm font-semibold text-highlighted">{{ t('batchImage.guide.skillTitle') }}</h3>
            <p class="text-xs text-muted">{{ t('batchImage.guide.skillDesc') }}</p>
          </div>
          <UTextarea
            :model-value="agentInstruction"
            readonly
            :rows="16"
            class="w-full font-mono"
            :ui="{ base: 'min-h-[420px] bg-muted p-4 text-sm leading-6' }"
          />
        </section>
      </div>
      <template #footer>
        <div class="flex justify-end gap-3">
          <UButton color="neutral" variant="outline" @click="showGuideModal = false">{{ t('common.close') }}</UButton>
          <UButton icon="i-kubai-copy" @click="copyInstruction">
            {{ t('batchImage.actions.copyInstruction') }}
          </UButton>
        </div>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Icon from '@/components/icons/Icon.vue'
import BatchImageCreateDialog from '@/components/user/batchImage/BatchImageCreateDialog.vue'
import BatchImageDetailDialog from '@/components/user/batchImage/BatchImageDetailDialog.vue'
import {
  BATCH_IMAGE_MAX_OUTPUTS_PER_JOB,
  TERMINAL_STATUSES,
  costLabel,
  defaultTaskName,
  formatBatchImageErrorMessage,
  formatDate,
  normalizeOutputCount,
  referenceImageLimitForModel as getReferenceImageLimitForModel,
  statusBadgeColor,
  statusLabel,
  uniqueCustomID,
  type BatchImageCreateForm,
  type BatchImageDetailItem,
  type BatchImageJobRow,
  type BatchImageTextKey,
  type PromptRow,
} from '@/components/user/batchImage/types'
import { useBatchImagePreviewCache } from '@/composables/useBatchImagePreviewCache'
import { useClipboard } from '@/composables/useClipboard'
import { getPersistedPageSize, setPersistedPageSize } from '@/composables/usePersistedPageSize'
import { getActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { isTenantIsolatedUser } from '@/utils/tenantProfile'
import { keysAPI } from '@/api'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import {
  cancelBatchImageJob,
  deleteBatchImageJobRecord,
  downloadBatchImageZip,
  getBatchImageJob,
  listBatchImageJobs,
  listBatchImageItems,
  listBatchImageModels,
  saveBlob,
  submitBatchImageJob,
  type BatchImageItem,
  type BatchImageJob,
  type BatchImageJobsListOptions,
  type BatchImageSubmitItem,
} from '@/api/batchImage'
import type { ApiKey, User } from '@/types'
import type { Column } from '@/components/common/types'
import { confirm } from '@/composables/useConfirmation'
import {
  resolveEffectiveApiBaseUrl,
  resolveSiteDisplayName,
  resolveSiteProviderSlug,
} from '@/utils/siteBrand'

const batchPageSizeOptions: SelectOption[] = [20, 50, 100].map(size => ({ value: size, label: String(size) }))

const appStore = useAppStore()
const { copyToClipboard } = useClipboard()
const { t, locale } = useI18n()

const columns = computed<Column[]>(() => [
  { key: 'select', label: '', sortable: false, class: 'w-12 text-center' },
  { key: 'id', label: t('batchImage.columns.taskName'), sortable: false, class: 'w-[240px] max-w-[240px]' },
  { key: 'model', label: t('batchImage.columns.model'), sortable: false, class: 'w-[180px] max-w-[180px] text-center' },
  { key: 'api_key_name', label: t('batchImage.columns.apiKey'), sortable: false, class: 'w-40 max-w-40 text-center' },
  { key: 'status', label: t('common.status'), sortable: false, class: 'w-28 text-center' },
  { key: 'counts', label: t('batchImage.columns.result'), sortable: false, class: 'w-32 text-center' },
  { key: 'cost', label: t('batchImage.columns.cost'), sortable: false, class: 'w-36 text-center' },
  { key: 'downloaded', label: t('batchImage.columns.downloadStatus'), sortable: false, class: 'w-40 text-center' },
  { key: 'actions', label: t('common.actions'), sortable: false, class: 'w-40 text-center' },
])

const statusFilterOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('batchImage.filters.allStatuses'), icon: 'i-kubai-layers' },
  { value: 'queued', label: t('batchImage.status.queued'), icon: 'i-kubai-clock', iconClass: 'text-amber-500' },
  { value: 'running', label: t('batchImage.status.running'), icon: 'i-kubai-loader-circle', iconClass: 'text-sky-500' },
  { value: 'processing_results', label: t('batchImage.status.processingResults'), icon: 'i-kubai-settings', iconClass: 'text-sky-500' },
  { value: 'settling', label: t('batchImage.status.settling'), icon: 'i-kubai-calculator', iconClass: 'text-primary' },
  { value: 'completed', label: t('batchImage.status.completed'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'failed', label: t('batchImage.status.failed'), icon: 'i-kubai-circle-x', iconClass: 'text-error' },
  { value: 'cancelled', label: t('batchImage.status.cancelled'), icon: 'i-kubai-circle-slash' },
  { value: 'output_deleted', label: t('batchImage.status.outputDeleted'), icon: 'i-kubai-trash' },
])

const downloadFilterOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('batchImage.filters.allDownloadStates'), icon: 'i-kubai-layers' },
  { value: 'true', label: t('batchImage.filters.downloaded'), icon: 'i-kubai-download', iconClass: 'text-emerald-500' },
  { value: 'false', label: t('batchImage.filters.notDownloaded'), icon: 'i-kubai-cloud-download' },
])

const form = reactive<BatchImageCreateForm>({
  apiKeyId: 0,
  taskName: '',
  model: '',
  responseMimeType: 'image/png',
})

const filters = reactive({
  taskName: '',
  apiKeyId: '',
  status: '',
  downloaded: '',
})

const pagination = reactive({
  page: 1,
  page_size: Math.min(getPersistedPageSize(20), 100),
  has_more: false,
})

const apiKeys = ref<ApiKey[]>([])
// 手动粘贴的明文 key：只存在页面内存，刷新即清空，不落 localStorage。
const manualApiKey = ref('')
const activeApiKey = computed(() => manualApiKey.value.trim())
const loadingKeys = ref(false)
const loadingJobs = ref(false)
const submitting = ref(false)
const refreshing = ref(false)
const cancelling = ref(false)
const downloading = ref(false)
const downloadingBatchId = ref('')
const retryingBatchId = ref('')
const bulkDownloading = ref(false)
const bulkDeleting = ref(false)
const deletingBatchId = ref('')
const loadingItems = ref(false)
const loadingModels = ref(false)
const showCreateModal = ref(false)
const showGuideModal = ref(false)
const currentJob = ref<BatchImageJob | null>(null)
const selectedBatchId = ref('')
const selectedBatchApiKeyId = ref(0)
const items = ref<BatchImageDetailItem[]>([])
const batchJobs = ref<BatchImageJobRow[]>([])
const selectedJobIds = ref(new Set<string>())
const expandedParentIds = ref(new Set<string>())
const promptRows = ref<PromptRow[]>([])
const availableBatchImageModels = ref<Array<{ value: string; label: string }>>([])
const modelLoadError = ref('')
const openMoreJobId = ref('')
const moreMenuRef = ref<HTMLElement | null>(null)
const moreMenuStyle = ref<Record<string, string>>({})
const promptPopoverRef = ref<HTMLElement | null>(null)
const createDialogRef = ref<InstanceType<typeof BatchImageCreateDialog> | null>(null)
const promptPopover = reactive({
  visible: false,
  text: '',
  style: {} as Record<string, string>,
})

let modelRequestSeq = 0
let batchJobsRequestSeq = 0
let detailJobRequestSeq = 0
let itemsRequestSeq = 0
let activeApiKeyDebounceTimer: ReturnType<typeof setTimeout> | null = null
let pollTimer: ReturnType<typeof setInterval> | null = null
let promptPopoverCloseTimer: ReturnType<typeof setTimeout> | null = null
let promptPopoverOpenTimer: ReturnType<typeof setTimeout> | null = null
let activePromptPopoverTarget: HTMLElement | null = null

const {
  itemPreviewUrls,
  previewLoadingIds,
  previewErrorIds,
  previewImageItem,
  previewImageUrl,
  hydrateCachedItemPreviews,
  loadItemPreview,
  openImagePreview,
  closeImagePreview,
  handlePreviewError,
  clearItemPreviews,
} = useBatchImagePreviewCache({
  getSelectedBatchId: () => selectedBatchId.value,
  getCurrentJobId: () => currentJob.value?.id || '',
  getItemsRequestSeq: () => itemsRequestSeq,
  resolveApiKey: () => keyForSelectedBatch() || requireApiKey(),
  onLoadPreviewError: (error) => {
    appStore.showError(batchImageErrorMessage(error, batchImageText('loadPreviewFailed')))
  },
  onBeforeClear: () => closePromptPopover(),
})

const geminiApiKeys = computed(() =>
  apiKeys.value.filter(
    (key) =>
      key.status === 'active' &&
      key.group?.platform === 'gemini' &&
      key.group?.allow_batch_image_generation === true,
  ),
)

const selectedApiKey = computed(() =>
  geminiApiKeys.value.find(key => key.id === Number(form.apiKeyId)) || null,
)

const filteredApiKeys = computed(() => {
  const selectedFilterID = Number(filters.apiKeyId || 0)
  if (!selectedFilterID) return geminiApiKeys.value
  return geminiApiKeys.value.filter(key => key.id === selectedFilterID)
})

const apiKeyFilterOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('batchImage.filters.allApiKeys') },
  ...geminiApiKeys.value.map(key => ({
    value: String(key.id),
    label: key.name || `API Key #${key.id}`,
  })),
])

const selectedRows = computed(() =>
  batchJobs.value.filter(job => selectedJobIds.value.has(job.id)),
)

const childrenByParent = computed(() => {
  const groups = new Map<string, BatchImageJobRow[]>()
  for (const job of batchJobs.value) {
    if (!job.parent_batch_id) continue
    const rows = groups.get(job.parent_batch_id) || []
    rows.push(job)
    groups.set(job.parent_batch_id, rows)
  }
  for (const rows of groups.values()) {
    rows.sort((a, b) => a.created_at - b.created_at)
  }
  return groups
})

const visibleBatchJobs = computed(() => {
  const rows: BatchImageJobRow[] = []
  for (const job of batchJobs.value.filter(item => !item.parent_batch_id)) {
    rows.push(job)
    if (expandedParentIds.value.has(job.id)) {
      rows.push(...(childrenByParent.value.get(job.id) || []).map(child => ({ ...child, is_child: true })))
    }
  }
  return rows
})

const selectedDownloadableRows = computed(() =>
  selectedRows.value.filter(job => canDownload(job)),
)

const allVisibleSelected = computed(() =>
  visibleBatchJobs.value.length > 0 && visibleBatchJobs.value.every(job => selectedJobIds.value.has(job.id)),
)

const someVisibleSelected = computed(() =>
  visibleBatchJobs.value.some(job => selectedJobIds.value.has(job.id)) && !allVisibleSelected.value,
)

const recoveredOriginalCustomIds = computed(() => {
  const rootBatchId = detailRootBatchId()
  if (!rootBatchId) return new Set<string>()
  const ids = new Set<string>()
  for (const item of items.value) {
    if (!isChildDetailItem(item) || !isSuccessfulImageItem(item)) continue
    const sourceCustomID = retrySourceCustomID(item.custom_id)
    if (sourceCustomID) ids.add(sourceCustomID)
  }
  return ids
})

const currentDisplayJob = computed(() => {
  if (!currentJob.value) return null
  return displayJob(currentJob.value)
})

const isHostSubsite = computed(() => appStore.isSubsite)
const activeAuthUser = computed<User | null>(() => {
  const pinia = getActivePinia()
  const authState = pinia?.state.value?.auth as { user?: User | null } | undefined
  return authState?.user ?? null
})
const isTenantUser = computed(() => isTenantIsolatedUser(activeAuthUser.value))
const isTenantBranded = computed(() => isHostSubsite.value || isTenantUser.value)

const endpointBase = computed(() => {
  const configured = resolveEffectiveApiBaseUrl(appStore.apiBaseUrl, {
    isHostSubsite: isHostSubsite.value,
    subsiteDomain: appStore.subsiteDomain,
  })
  if (configured) return configured.replace(/\/+$/, '')
  if (typeof window !== 'undefined') return window.location.origin.replace(/\/+$/, '')
  return '<你的 API 端点>'
})

const batchImageSkillName = computed(() => {
  const rawName =
    !isHostSubsite.value && isTenantUser.value
      ? activeAuthUser.value?.tenant_profile?.site_name || appStore.effectiveSiteName || ''
      : appStore.effectiveSiteName || appStore.cachedPublicSettings?.site_name || appStore.siteName
  const siteDisplayName = resolveSiteDisplayName(rawName, {
    isSubsite: isTenantBranded.value,
    subsiteDomain: isHostSubsite.value ? appStore.subsiteDomain : '',
    fallbackOrigin: endpointBase.value,
  })
  const slug = resolveSiteProviderSlug(siteDisplayName, {
    isSubsite: isTenantBranded.value,
    fallbackOrigin: endpointBase.value,
  })
  return `${slug}-batch-image`
})

function referenceImageLimitForModel(model: string): number {
  return getReferenceImageLimitForModel(model)
}

const selectedModelReferenceLimit = computed(() => referenceImageLimitForModel(form.model))

const estimatedOutputCount = computed(() =>
  promptRows.value.reduce((sum, row) => sum + normalizeOutputCount(row.output_count), 0),
)

function buildParsedItems(rows: PromptRow[]): BatchImageSubmitItem[] {
  const used = new Set<string>()
  return rows
    .map((row, index) => {
      const customID = uniqueCustomID(row.custom_id || `img_${String(index + 1).padStart(3, '0')}`, used, index)
      const item: BatchImageSubmitItem = { custom_id: customID, prompt: row.prompt.trim() }
      const outputCount = normalizeOutputCount(row.output_count)
      if (outputCount > 1) {
        item.output_count = outputCount
      }
      if (row.reference_images.length) {
        item.reference_images = row.reference_images
      }
      return item
    })
    .filter(item => item.prompt)
}

const parsedItems = computed<BatchImageSubmitItem[]>(() => buildParsedItems(promptRows.value))

const agentInstruction = computed(() => `---
name: ${batchImageSkillName.value}
description: 当用户希望用 Gemini/Vertex 批量生成图片、批量跑提示词、下载批量生图结果、重试失败图片时使用。
---

你是 Codex 中的批量生图执行 Agent。用户不需要手动填写页面表单；你应从当前聊天、用户给的文件、目录或上下文中整理任务名称、prompt 列表和输出目录，只有缺少关键决策时才向用户提问。

默认端点：
${endpointBase.value}

你需要自己完成：
1. 从用户聊天或附件中提取 prompt。每条 prompt 保留完整文本，按顺序生成稳定 custom_id，例如 img_001、img_002。
2. 从用户要求或上下文推断任务名称；没有明确名称时用当前时间生成任务名。
3. 从用户要求或上下文推断输出目录；如果用户没有说保存到哪里，才询问用户。
4. 提交前必须先计算 expected_output_count = 所有 item 的 output_count 之和。单个批量任务硬性最多 200 张输出图；超过 200 张必须拆成多组任务，不能提交一个超大任务，也不能把参考图附件上限当成生成张数上限。
5. 如果用户提供参考图，把参考图按用途绑定到具体 item。参考图只是输入附件，不是输出图数量。模型单条限制必须按模型执行：Gemini 2.5 Flash Image 每条最多 3 张参考图；Gemini 3 Pro Image 每条最多 14 张参考图。不要把后端附件风控理解成 Pro 单条能力：按 output_count 展开后，所有 item 的参考图附件总数还有内部保护阈值 1000 个，inline base64 参考图解码后总量最多 128MB。这个 1000 只是服务器拒绝异常请求的保护阈值，不是推荐规模；参考图很多或总请求体较大时应主动拆分任务。
6. 参考图会按 output_count 重复消耗输入 token；大量任务、重复复用同一张参考图或参考图总体积较大时，优先使用 gs:// file_uri 或拆分成多组任务。
7. 选择 API Key 和模型：先获取当前可用的批量生图 Key/模型；如果用户指定模型且该 Key 支持，则使用用户指定模型；否则使用该 Key 可用模型中的默认/第一个。不要展示或询问内部 provider 名称。
8. 调用批量生图 API 提交、轮询、下载，不要求用户去页面里手填。

API 调用规范：
- 模型：GET ${joinEndpointPath(endpointBase.value, '/v1/images/batches/models')}
- 提交：POST ${joinEndpointPath(endpointBase.value, '/v1/images/batches')}
- 查询：GET ${joinEndpointPath(endpointBase.value, '/v1/images/batches/{id}')}
- 明细：GET ${joinEndpointPath(endpointBase.value, '/v1/images/batches/{id}/items')}
- 下载：GET ${joinEndpointPath(endpointBase.value, '/v1/images/batches/{id}/download')}
- 取消：POST ${joinEndpointPath(endpointBase.value, '/v1/images/batches/{id}/cancel')}

提交请求体：
{
  "model": "<按所选 Key 可用模型填写>",
  "task_name": "<从聊天推断；为空则用当前时间>",
  "image_size": "1K",
  "response_mime_type": "image/png",
  "items": [
    {
      "custom_id": "img_001",
      "prompt": "<第一条完整 prompt>",
      "output_count": 1,
      "reference_images": [
        {
          "id": "face",
          "type": "subject",
          "mime_type": "image/png",
          "data": "<base64，不含 data:image/png;base64, 前缀>"
        }
      ]
    }
  ]
}

必须遵守：
- 不要把 API Key 写入仓库、日志、提交记录或最终回复。
- 不要把参考图 base64 写入最终回复、日志或公开文件。恢复记录中只保存参考图文件名、用途、数量和请求 JSON 文件路径；若请求 JSON 文件包含 base64，应保存在用户指定输出目录且不要提交到仓库。
- output_count 表示同一 prompt 和参考图重复生成几张，默认 1，每条最多 4；这不是依赖 Gemini 单次请求返回多图，而是系统展开成多个真实任务项。提交前必须确认预计输出图总数不超过 200，超过就拆分成多组任务。绝不能因为参考图附件有更高的内部保护阈值，就提交会生成超过 200 张图的任务。
- 当前对用户的批量生图计费仍按成功输出图片数量结算，不单独对参考图加价。可以向用户说明：参考图会产生少量上游输入 token 和临时存储成本，且会随 output_count 重复计算；页面显示的冻结/结算金额按输出图片数量计算。
- 提交成功后，必须立刻在输出目录写入本地恢复记录，例如 batch-image-resume.json。不要在恢复记录里保存 API Key。
- 恢复记录至少包含：endpoint、task_name、batch_id、model、output_dir、request_file、submitted_at、last_status、status_url、items_url、download_url、prompt_count、expected_output_count，以及可用于失败重试的 custom_id 到 prompt 映射或请求 JSON 文件路径。
- 每次查询状态后更新恢复记录，写入 last_checked_at、last_status、成功数、失败数、实际扣费和失败摘要。会话中断或暂停后，下次必须能凭该文件继续查询、下载或重试。
- 不要高频轮询。首次查询等待约 20 到 30 秒；queued 状态每 60 到 120 秒查询一次；如果连续 3 次仍是 queued，就先停止主动查询，告诉用户任务仍在排队，并保留恢复记录，之后可继续其他任务或等待用户稍后让你恢复。
- running 状态每约 60 秒查询一次，服务器压力大或大批量任务时可以更久；processing_results 等接近完成的状态可每 20 到 45 秒查询一次。
- 任务完成后报告任务名、任务 id、成功数、失败数、实际扣费和保存路径。
- 只下载成功图片。部分失败时，先展示失败 custom_id、错误码、错误来源和简要原因。
- 重试只能重试失败项，不能重复提交已成功项。若历史任务没有保存失败项 prompt，必须告诉用户无法自动重试，并询问用户是否提供原 prompt。
- 取消任务前必须提醒：已被系统索引为成功的图片仍会按成功项结算扣费，其余冻结金额会释放。
- 图片预览按需加载；不要为了查看列表自动批量加载图片内容。`)

function joinEndpointPath(base: string, path: string): string {
  return `${base.replace(/\/+$/, '')}/${path.replace(/^\/+/, '')}`
}

async function loadApiKeys() {
  loadingKeys.value = true
  try {
    apiKeys.value = await fetchPaginatedItems(
      (page, size) => keysAPI.list(page, size, { status: 'active', sort_by: 'created_at', sort_order: 'desc' }),
      100,
      100,
    )
    if (!selectedApiKey.value && geminiApiKeys.value.length > 0) {
      form.apiKeyId = geminiApiKeys.value[0].id
    }
    if (filters.apiKeyId && !geminiApiKeys.value.some(key => String(key.id) === filters.apiKeyId)) {
      filters.apiKeyId = ''
    }
    if (!selectedApiKey.value) {
      availableBatchImageModels.value = []
      form.model = ''
    }
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('loadKeysFailed')))
  } finally {
    loadingKeys.value = false
  }
}

async function loadAvailableModels() {
  const requestID = ++modelRequestSeq
  modelLoadError.value = ''
  availableBatchImageModels.value = []
  form.model = ''
  if (!selectedApiKey.value) return
  const key = withPlaintext(selectedApiKey.value, { silent: true })
  if (!key) {
    // 没有明文或明文与当前选择的 Key 不匹配时只提示，不发无效请求。
    modelLoadError.value = batchImageText('pasteKeyRequired')
    return
  }

  loadingModels.value = true
  try {
    const result = await listBatchImageModels(key.key)
    if (requestID !== modelRequestSeq) return
    const seen = new Set<string>()
    availableBatchImageModels.value = (result.data || [])
      .map(model => String(model.id || '').trim())
      .filter((model) => {
        if (!model || seen.has(model)) return false
        seen.add(model)
        return true
      })
      .map(model => ({ value: model, label: model }))
    form.model = availableBatchImageModels.value[0]?.value || ''
  } catch (error: any) {
    if (requestID !== modelRequestSeq) return
    modelLoadError.value = batchImageErrorMessage(error, batchImageText('loadModelsFailed'))
  } finally {
    if (requestID === modelRequestSeq) {
      loadingModels.value = false
    }
  }
}

async function refreshPage() {
  await loadApiKeys()
  await loadBatchJobs()
}

function applyFilters() {
  pagination.page = 1
  selectedJobIds.value = new Set()
  void loadBatchJobs()
}

function resetFilters() {
  filters.taskName = ''
  filters.apiKeyId = ''
  filters.status = ''
  filters.downloaded = ''
  applyFilters()
}

function listOptions(): BatchImageJobsListOptions {
  const options: BatchImageJobsListOptions = {
    limit: pagination.page_size,
    cursor: String((pagination.page - 1) * pagination.page_size),
  }
  if (filters.taskName.trim()) options.taskName = filters.taskName.trim()
  if (filters.status) options.status = filters.status
  if (filters.downloaded) options.downloaded = filters.downloaded
  return options
}

function toJobRow(job: BatchImageJob, key = selectedApiKey.value): BatchImageJobRow {
  return {
    id: job.id,
    task_name: job.task_name || defaultTaskName(job.created_at),
    parent_batch_id: job.parent_batch_id || null,
    status: job.status,
    model: job.model,
    provider: job.provider,
    item_count: job.item_count,
    success_count: job.success_count,
    fail_count: job.fail_count,
    estimated_cost: job.estimated_cost,
    hold_amount: job.hold_amount,
    actual_cost: job.actual_cost,
    created_at: job.created_at,
    downloaded_at: job.downloaded_at,
    api_key_id: key?.id || 0,
    api_key_name: key?.name || '',
    child_count: 0,
  }
}

function applyChildCounts(rows: BatchImageJobRow[]) {
  const counts = new Map<string, number>()
  for (const row of rows) {
    if (!row.parent_batch_id) continue
    counts.set(row.parent_batch_id, (counts.get(row.parent_batch_id) || 0) + 1)
  }
  return rows.map(row => ({ ...row, child_count: counts.get(row.id) || 0 }))
}

function displayJob<
  T extends Pick<
    BatchImageJob,
    'id' | 'parent_batch_id' | 'status' | 'item_count' | 'success_count' | 'fail_count' | 'estimated_cost' | 'hold_amount' | 'actual_cost'
  >,
>(job: T): T {
  if (job.parent_batch_id) return job
  const children = childrenByParent.value.get(job.id) || []
  if (!children.length) return job

  const childSuccess = children.reduce((sum, child) => sum + child.success_count, 0)
  const childEstimated = children.reduce((sum, child) => sum + child.estimated_cost, 0)
  const childHold = children.reduce((sum, child) => sum + child.hold_amount, 0)
  const childActual = children.reduce((sum, child) => sum + (child.actual_cost || 0), 0)
  const childActualReady = children.every(child => child.actual_cost !== null)
  const successCount = Math.min(job.item_count, job.success_count + childSuccess)
  const failCount = Math.max(0, job.item_count - successCount)
  const actualCost = job.actual_cost === null
    ? (childActualReady ? childActual : null)
    : job.actual_cost + childActual

  return {
    ...job,
    success_count: successCount,
    fail_count: failCount,
    status: failCount === 0 && TERMINAL_STATUSES.has(job.status) ? 'completed' : job.status,
    estimated_cost: job.estimated_cost + childEstimated,
    hold_amount: job.hold_amount + childHold,
    actual_cost: actualCost,
  }
}

function hasChildJobs(batchId: string) {
  return (childrenByParent.value.get(batchId) || []).length > 0
}

function toggleChildRows(batchId: string) {
  const next = new Set(expandedParentIds.value)
  if (next.has(batchId)) next.delete(batchId)
  else next.add(batchId)
  expandedParentIds.value = next
}

function closeMoreMenu() {
  openMoreJobId.value = ''
}

function positionMoreMenu(trigger: HTMLElement, job: BatchImageJobRow, measuredHeight?: number) {
  const rect = trigger.getBoundingClientRect()
  if (!rect) return
  const vw = window.innerWidth || 1280
  const vh = window.innerHeight || 720
  const margin = 8
  const gap = 8
  const menuWidth = Math.min(176, vw - margin * 2)
  const left = Math.max(margin, Math.min(rect.right - menuWidth, vw - menuWidth - margin))
  const actionCount = Math.max(1, (canRetry(job) ? 1 : 0) + (canDeleteRecord(job) ? 1 : 0))
  const menuHeight = measuredHeight && measuredHeight > 0 ? measuredHeight : actionCount * 56 + 8
  const spaceBelow = vh - rect.bottom - gap - margin
  const spaceAbove = rect.top - gap - margin
  const placeAbove = spaceBelow < menuHeight && spaceAbove > spaceBelow
  const viewportCap = Math.max(48, vh - margin * 2)

  if (placeAbove) {
    const maxHeight = Math.min(viewportCap, Math.max(48, spaceAbove))
    const effectiveHeight = Math.min(menuHeight, maxHeight)
    const bottom = Math.max(margin, Math.min(vh - rect.top + gap, vh - margin - effectiveHeight))
    moreMenuStyle.value = {
      left: `${left}px`,
      bottom: `${bottom}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'bottom right',
    }
  } else {
    const maxHeight = spaceBelow >= 48 ? Math.min(viewportCap, spaceBelow) : viewportCap
    const effectiveHeight = Math.min(menuHeight, maxHeight)
    const top = Math.max(margin, Math.min(rect.bottom + gap, vh - margin - effectiveHeight))
    moreMenuStyle.value = {
      left: `${left}px`,
      top: `${top}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'top right',
    }
  }
}

function toggleMoreMenu(job: BatchImageJobRow, event: MouseEvent) {
  if (openMoreJobId.value === job.id) {
    closeMoreMenu()
    return
  }
  const trigger = event.currentTarget as HTMLElement | null
  if (!trigger) return
  positionMoreMenu(trigger, job)
  openMoreJobId.value = job.id
  void nextTick(() => {
    if (openMoreJobId.value !== job.id || !moreMenuRef.value) return
    const measuredHeight = moreMenuRef.value.getBoundingClientRect().height
    if (measuredHeight > 0) {
      positionMoreMenu(trigger, job, measuredHeight)
    }
  })
}

function cancelPromptPopoverClose() {
  if (!promptPopoverCloseTimer) return
  clearTimeout(promptPopoverCloseTimer)
  promptPopoverCloseTimer = null
}

function cancelPromptPopoverOpen() {
  if (!promptPopoverOpenTimer) return
  clearTimeout(promptPopoverOpenTimer)
  promptPopoverOpenTimer = null
}

function closePromptPopover() {
  cancelPromptPopoverOpen()
  cancelPromptPopoverClose()
  promptPopover.visible = false
  promptPopover.text = ''
  promptPopover.style = {}
  activePromptPopoverTarget = null
}

function schedulePromptPopoverClose() {
  cancelPromptPopoverOpen()
  cancelPromptPopoverClose()
  promptPopoverCloseTimer = setTimeout(() => {
    closePromptPopover()
  }, 180)
}

function schedulePromptPopoverOpen(event: MouseEvent | PointerEvent, text: string) {
  if (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    !window.matchMedia('(hover: hover) and (pointer: fine)').matches
  ) {
    return
  }
  const target = event.currentTarget as HTMLElement | null
  if (!target) return
  const value = String(text || '').trim()
  if (!value || value === '-') return
  activePromptPopoverTarget = target
  cancelPromptPopoverOpen()
  cancelPromptPopoverClose()
  promptPopoverOpenTimer = setTimeout(() => {
    if (activePromptPopoverTarget !== target || !document.body.contains(target)) return
    openPromptPopover(target, value)
  }, 520)
}

function showPromptPopover(event: MouseEvent | FocusEvent, text: string) {
  const value = String(text || '').trim()
  if (!value || value === '-') return
  const target = event.currentTarget as HTMLElement | null
  cancelPromptPopoverClose()
  cancelPromptPopoverOpen()
  if (!target) return
  activePromptPopoverTarget = target
  openPromptPopover(target, value)
}

function positionPromptPopover(target: HTMLElement, measuredHeight?: number) {
  const rect = target.getBoundingClientRect()
  if (!rect) return
  const viewportWidth = window.innerWidth || 1280
  const viewportHeight = window.innerHeight || 720
  const margin = 16
  const gap = 8
  const width = Math.min(440, Math.max(240, viewportWidth - margin * 2))
  const left = Math.max(margin, Math.min(rect.left, viewportWidth - width - margin))
  const popoverHeight = measuredHeight && measuredHeight > 0 ? measuredHeight : 250
  const spaceBelow = viewportHeight - rect.bottom - gap - margin
  const spaceAbove = rect.top - gap - margin
  const placeAbove = spaceBelow < popoverHeight && spaceAbove > spaceBelow
  const viewportCap = Math.max(96, viewportHeight - margin * 2)

  if (placeAbove) {
    const maxHeight = Math.min(viewportCap, Math.max(96, spaceAbove))
    const effectiveHeight = Math.min(popoverHeight, maxHeight)
    const bottom = Math.max(margin, Math.min(viewportHeight - rect.top + gap, viewportHeight - margin - effectiveHeight))
    promptPopover.style = {
      left: `${left}px`,
      bottom: `${bottom}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'bottom left',
    }
  } else {
    const maxHeight = spaceBelow >= 96 ? Math.min(viewportCap, spaceBelow) : viewportCap
    const effectiveHeight = Math.min(popoverHeight, maxHeight)
    const top = Math.max(margin, Math.min(rect.bottom + gap, viewportHeight - margin - effectiveHeight))
    promptPopover.style = {
      left: `${left}px`,
      top: `${top}px`,
      width: `${width}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'top left',
    }
  }
}

function openPromptPopover(target: HTMLElement, value: string) {
  promptPopover.text = value
  positionPromptPopover(target)
  promptPopover.visible = true
  void nextTick(() => {
    if (!promptPopover.visible || activePromptPopoverTarget !== target || !promptPopoverRef.value) return
    const measuredHeight = promptPopoverRef.value.getBoundingClientRect().height
    if (measuredHeight > 0) {
      positionPromptPopover(target, measuredHeight)
    }
  })
}

function copyPromptPopover() {
  if (!promptPopover.text) return
  void copyToClipboard(promptPopover.text, t('batchImage.promptPopover.copied'))
}

async function loadBatchJobs() {
  const requestID = ++batchJobsRequestSeq
  const candidateKey = filters.apiKeyId
    ? filteredApiKeys.value[0]
    : (matchedManualApiKey.value || filteredApiKeys.value[0] || selectedApiKey.value)
  const key = withPlaintext(candidateKey, { silent: true })
  if (!key) {
    // 没粘贴明文或所选 Key 与当前明文不匹配时不发请求，页头提示已经说明原因。
    batchJobs.value = []
    pagination.has_more = false
    loadingJobs.value = false
    return
  }
  loadingJobs.value = true
  closeMoreMenu()
  try {
    const options = listOptions()
    const result = await listBatchImageJobs(key.key, options)
    if (requestID !== batchJobsRequestSeq) return
    batchJobs.value = applyChildCounts(
      (result.data || [])
        .map(job => toJobRow(job, key))
        .sort((a, b) => b.created_at - a.created_at)
        .slice(0, pagination.page_size),
    )
    pagination.has_more = Boolean(result.has_more)
    selectedJobIds.value = new Set([...selectedJobIds.value].filter(id => visibleBatchJobs.value.some(job => job.id === id)))
  } catch (error: any) {
    if (requestID !== batchJobsRequestSeq) return
    appStore.showError(batchImageErrorMessage(error, batchImageText('loadJobsFailed')))
  } finally {
    if (requestID === batchJobsRequestSeq) {
      loadingJobs.value = false
    }
  }
}

function upsertJob(job: BatchImageJob) {
  const next = toJobRow(job)
  const index = batchJobs.value.findIndex(item => item.id === job.id)
  if (index >= 0) {
    const rows = [...batchJobs.value]
    rows[index] = { ...next, is_child: rows[index].is_child }
    batchJobs.value = applyChildCounts(rows)
    return
  }
  batchJobs.value = applyChildCounts([next, ...batchJobs.value].slice(0, pagination.page_size))
}

function handlePageChange(page: number) {
  if (page < 1 || page === pagination.page) return
  pagination.page = page
  selectedJobIds.value = new Set()
  void loadBatchJobs()
}

function handlePageSizeChange(value: string | number | boolean | null) {
  if (value === null || typeof value === 'boolean') return
  const nextSize = Math.min(Math.max(Number(value) || 20, 1), 100)
  pagination.page_size = nextSize
  pagination.page = 1
  setPersistedPageSize(nextSize)
  selectedJobIds.value = new Set()
  void loadBatchJobs()
}

function openCreateModal() {
  showCreateModal.value = true
  if (!apiKeys.value.length) {
    void loadApiKeys()
  }
}

function closeCreateModal() {
  if (submitting.value) return
  showCreateModal.value = false
  resetCreateDraft()
}

function resetCreateDraft() {
  form.taskName = ''
  form.responseMimeType = 'image/png'
  promptRows.value = []
  createDialogRef.value?.resetDraft()
}

function closeDetail() {
  stopPolling()
  detailJobRequestSeq += 1
  itemsRequestSeq += 1
  closePromptPopover()
  currentJob.value = null
  selectedBatchId.value = ''
  selectedBatchApiKeyId.value = 0
  items.value = []
  loadingItems.value = false
  refreshing.value = false
  clearItemPreviews()
}

// 本页直接带 Bearer 调网关，必须拿到明文；列表接口只回 key_masked，
// 所以明文由用户手动粘贴，只存在页面内存（manualApiKey）里。
type ApiKeyWithPlaintext = ApiKey & { key: string }

function hasKeyFingerprint(key: ApiKey | null | undefined): boolean {
  if (!key) return false
  return Boolean((key.key_prefix || '').trim() || (key.key_masked || '').trim())
}

function matchesPlaintextApiKey(key: ApiKey, secret: string): boolean {
  const trimmed = secret.trim()
  if (!trimmed) return false
  const prefix = (key.key_prefix || '').trim()
  if (prefix && !trimmed.startsWith(prefix)) return false
  const masked = (key.key_masked || '').trim()
  if (masked) {
    const starMatch = masked.match(/^([^*]*)\*+([^*]*)$/)
    if (starMatch) {
      const [, maskPrefix, maskSuffix] = starMatch
      if (maskPrefix && !trimmed.startsWith(maskPrefix)) return false
      if (maskSuffix && !trimmed.endsWith(maskSuffix)) return false
    }
  }
  return true
}

const matchedManualApiKey = computed<ApiKey | null>(() => {
  const secret = activeApiKey.value
  if (!secret) return null
  const fingerprinted = geminiApiKeys.value.filter(hasKeyFingerprint)
  if (!fingerprinted.length) return null
  return fingerprinted.find(key => matchesPlaintextApiKey(key, secret)) || null
})

const withPlaintext = (
  key: ApiKey | null | undefined,
  options: { silent?: boolean } = {},
): ApiKeyWithPlaintext | null => {
  if (!key) return null
  const secret = activeApiKey.value
  if (!secret) {
    if (!options.silent) {
      appStore.showError(batchImageText('pasteKeyRequired'))
    }
    return null
  }
  if (hasKeyFingerprint(key) && !matchesPlaintextApiKey(key, secret)) {
    if (!options.silent) {
      appStore.showError(batchImageText('pasteKeyRequired'))
    }
    return null
  }
  if (matchedManualApiKey.value && matchedManualApiKey.value.id !== key.id) {
    if (!options.silent) {
      appStore.showError(batchImageText('pasteKeyRequired'))
    }
    return null
  }
  return { ...key, key: secret }
}

function keyForSelectedBatch(silent = false): ApiKeyWithPlaintext | null {
  if (selectedBatchApiKeyId.value) {
    const key = geminiApiKeys.value.find(item => item.id === selectedBatchApiKeyId.value)
    if (key) return withPlaintext(key, { silent })
  }
  return withPlaintext(selectedApiKey.value, { silent })
}

function requireApiKey(): ApiKeyWithPlaintext | null {
  if (!selectedApiKey.value) {
    appStore.showError(batchImageText('selectApiKey'))
    return null
  }
  return withPlaintext(selectedApiKey.value)
}

function validateForm(rows: PromptRow[], itemsToSubmit: BatchImageSubmitItem[]): boolean {
  if (!requireApiKey()) return false
  if (!form.model) {
    appStore.showError(availableBatchImageModels.value.length === 0 ? batchImageText('noModelsForKey') : batchImageText('selectModel'))
    return false
  }
  if (itemsToSubmit.length === 0) {
    appStore.showError(batchImageText('promptRequired'))
    return false
  }
  const outputTotal = rows.reduce((sum, row) => sum + normalizeOutputCount(row.output_count), 0)
  if (outputTotal > BATCH_IMAGE_MAX_OUTPUTS_PER_JOB) {
    appStore.showError(batchImageText('tooManyOutputImages'))
    return false
  }
  const refLimit = selectedModelReferenceLimit.value
  if (rows.some(row => row.reference_images.length > refLimit)) {
    appStore.showError(batchImageText('tooManyReferenceImages'))
    return false
  }
  return true
}

async function submitJob(submittedRows?: PromptRow[]) {
  if (submitting.value) return
  const rows = submittedRows ?? promptRows.value
  const itemsToSubmit = buildParsedItems(rows)
  if (!validateForm(rows, itemsToSubmit)) return
  const key = requireApiKey()
  if (!key) return
  submitting.value = true
  try {
    const job = await submitBatchImageJob(
      key.key,
      {
        model: form.model,
        task_name: form.taskName.trim() || defaultTaskName(),
        image_size: '1K',
        response_mime_type: form.responseMimeType,
        items: itemsToSubmit,
      },
      `app-ui-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`,
    )
    currentJob.value = job
    selectedBatchId.value = job.id
    selectedBatchApiKeyId.value = key.id
    items.value = []
    upsertJob(job)
    showCreateModal.value = false
    resetCreateDraft()
    appStore.showSuccess(batchImageText('submitted'))
    void loadItems()
    startPolling()
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('submitFailed')))
  } finally {
    submitting.value = false
  }
}

async function refreshSelected(silent = false) {
  const batchId = selectedBatchId.value
  if (!batchId) return
  const key = keyForSelectedBatch(silent) || (silent ? null : requireApiKey())
  if (!key) return
  const requestSeq = ++detailJobRequestSeq
  if (!silent) refreshing.value = true
  try {
    const job = await getBatchImageJob(key.key, batchId)
    if (requestSeq !== detailJobRequestSeq || selectedBatchId.value !== batchId) return
    currentJob.value = job
    upsertJob(job)
    if (TERMINAL_STATUSES.has(job.status)) stopPolling()
  } catch (error: any) {
    if (requestSeq !== detailJobRequestSeq || selectedBatchId.value !== batchId) return
    if (!silent) {
      appStore.showError(batchImageErrorMessage(error, batchImageText('refreshFailed')))
    }
  } finally {
    if (!silent && requestSeq === detailJobRequestSeq) refreshing.value = false
  }
}

async function refreshDetail() {
  await Promise.all([
    refreshSelected(),
    loadItems(),
  ])
}

function selectJob(batchId: string) {
  stopPolling()
  detailJobRequestSeq += 1
  itemsRequestSeq += 1
  clearItemPreviews()
  const row = batchJobs.value.find(job => job.id === batchId)
  if (row?.api_key_id && geminiApiKeys.value.some(key => key.id === row.api_key_id)) {
    form.apiKeyId = row.api_key_id
    selectedBatchApiKeyId.value = row.api_key_id
  } else {
    selectedBatchApiKeyId.value = 0
  }
  selectedBatchId.value = batchId
  currentJob.value = null
  items.value = []
  void refreshSelected()
  void loadItems()
}

function startPolling() {
  stopPolling()
  pollTimer = setInterval(() => {
    if (!currentJob.value || TERMINAL_STATUSES.has(currentJob.value.status)) {
      stopPolling()
      return
    }
    void refreshSelected(true)
  }, 8000)
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function canCancel(job: Pick<BatchImageJob, 'status'>) {
  return !TERMINAL_STATUSES.has(job.status)
}

function canDownload(job: Pick<BatchImageJob, 'status' | 'success_count'>) {
  return job.status === 'completed' && job.success_count > 0
}

function canRetry(job: Pick<BatchImageJob, 'status' | 'fail_count'>) {
  const display = 'id' in job ? displayJob(job as BatchImageJob) : job
  return TERMINAL_STATUSES.has(display.status) && display.fail_count > 0
}

function isDownloadingJob(batchId: string) {
  return downloading.value && downloadingBatchId.value === batchId
}

function applyJobApiKey(job: BatchImageJobRow | Pick<BatchImageJob, 'id'>) {
  if ('api_key_id' in job && job.api_key_id && geminiApiKeys.value.some(key => key.id === job.api_key_id)) {
    form.apiKeyId = job.api_key_id
  }
}

function apiKeyForJob(job: BatchImageJobRow | Pick<BatchImageJob, 'id'>): ApiKeyWithPlaintext | null {
  if ('api_key_id' in job && job.api_key_id) {
    return withPlaintext(geminiApiKeys.value.find(key => key.id === job.api_key_id) || null)
  }
  return withPlaintext(selectedApiKey.value)
}

function toggleJobSelection(batchId: string, checked: boolean) {
  const next = new Set(selectedJobIds.value)
  if (checked) next.add(batchId)
  else next.delete(batchId)
  selectedJobIds.value = next
}

function toggleAllVisible(checked: boolean) {
  const next = new Set(selectedJobIds.value)
  for (const job of visibleBatchJobs.value) {
    if (checked) next.add(job.id)
    else next.delete(job.id)
  }
  selectedJobIds.value = next
}

function canDeleteRecord(job: Pick<BatchImageJob, 'status'>) {
  return TERMINAL_STATUSES.has(job.status)
}

async function cancelSelected() {
  if (!currentJob.value) return
  const key = keyForSelectedBatch() || requireApiKey()
  if (!key) return
  if (!(await confirm(batchImageText('cancelConfirm')))) return
  cancelling.value = true
  try {
    const job = await cancelBatchImageJob(key.key, currentJob.value.id)
    currentJob.value = job
    upsertJob(job)
    appStore.showSuccess(batchImageText('cancelled'))
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('cancelFailed')))
  } finally {
    cancelling.value = false
  }
}

async function downloadSelected() {
  if (!currentJob.value) return
  await downloadJob(currentJob.value)
}

async function retrySelected() {
  if (!currentJob.value) return
  await retryFailedJob(currentJob.value)
}

async function retryFailedJob(job: BatchImageJobRow | BatchImageJob) {
  if (!canRetry(job) || retryingBatchId.value) return
  closeMoreMenu()
  const key = apiKeyForJob(job) || keyForSelectedBatch() || requireApiKey()
  if (!key) return
  retryingBatchId.value = job.id
  try {
    const sourceItems = await ensureItemsForRetry(key.key, job.id)
    const failedItems = sourceItems
      .filter(item => item.status === 'failed')
      .map(item => ({ custom_id: retryCustomID(item.custom_id), prompt: String(item.prompt_preview || '').trim() }))
      .filter(item => item.prompt)
    if (failedItems.length === 0) {
      appStore.showError(batchImageText('retryMissingPrompts'))
      return
    }
    const retryJob = await submitBatchImageJob(
      key.key,
      {
        model: job.model,
        task_name: `${job.task_name || defaultTaskName()} ${t('batchImage.messages.retryTaskNameSuffix')}`,
        parent_batch_id: rootBatchIdForRetry(job),
        provider: job.provider,
        image_size: '1K',
        response_mime_type: form.responseMimeType,
        items: failedItems,
      },
      `app-ui-retry-${job.id}-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`,
    )
    currentJob.value = retryJob
    selectedBatchId.value = retryJob.id
    selectedBatchApiKeyId.value = key.id
    items.value = []
    upsertJob(retryJob)
    if (retryJob.parent_batch_id) {
      expandedParentIds.value = new Set([...expandedParentIds.value, retryJob.parent_batch_id])
    }
    appStore.showSuccess(batchImageText('retrySubmitted'))
    void loadItems()
    startPolling()
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('retryFailed')))
  } finally {
    retryingBatchId.value = ''
  }
}

async function ensureItemsForRetry(apiKey: string, batchId: string) {
  if (selectedBatchId.value === batchId && items.value.length > 0) {
    return items.value
  }
  const result = await listBatchImageItems(apiKey, batchId)
  return result.data || []
}

function retryCustomID(customID: string) {
  const base = String(customID || 'item').replace(/[^\w.-]+/g, '_').replace(/^_+|_+$/g, '') || 'item'
  return `${base}_retry_${Date.now().toString(36)}`
}

function rootBatchIdForRetry(job: BatchImageJobRow | BatchImageJob) {
  return job.parent_batch_id || job.id
}

async function downloadJob(job: BatchImageJobRow | Pick<BatchImageJob, 'id'>) {
  if (downloading.value) return
  closeMoreMenu()
  applyJobApiKey(job)
  const key = apiKeyForJob(job) || requireApiKey()
  if (!key) return
  downloading.value = true
  downloadingBatchId.value = job.id
  try {
    const blob = await downloadBatchImageZip(key.key, job.id)
    saveBlob(blob, `${job.id}.zip`)
    markJobDownloaded(job.id)
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('downloadFailed')))
  } finally {
    downloading.value = false
    downloadingBatchId.value = ''
  }
}

async function downloadSelectedJobs() {
  if (bulkDownloading.value || selectedDownloadableRows.value.length === 0) return
  bulkDownloading.value = true
  try {
    for (const row of selectedDownloadableRows.value) {
      const key = apiKeyForJob(row)
      if (!key) continue
      downloading.value = true
      downloadingBatchId.value = row.id
      const blob = await downloadBatchImageZip(key.key, row.id)
      saveBlob(blob, `${row.id}.zip`)
      markJobDownloaded(row.id)
    }
    appStore.showSuccess(batchImageText('batchDownloadStarted'))
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('downloadFailed')))
  } finally {
    bulkDownloading.value = false
    downloading.value = false
    downloadingBatchId.value = ''
  }
}

async function deleteJob(job: BatchImageJobRow) {
  if (!canDeleteRecord(job) || deletingBatchId.value) return
  closeMoreMenu()
  const key = apiKeyForJob(job)
  if (!key) return
  if (!(await confirm(batchImageText('deleteConfirm')))) return
  deletingBatchId.value = job.id
  try {
    await deleteBatchImageJobRecord(key.key, job.id)
    removeJobFromList(job.id)
    appStore.showSuccess(batchImageText('deleted'))
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('deleteFailed')))
  } finally {
    deletingBatchId.value = ''
  }
}

async function deleteSelectedJobs() {
  const rows = selectedRows.value.filter(job => canDeleteRecord(job))
  if (bulkDeleting.value || rows.length === 0) return
  if (!(await confirm(batchImageText('deleteSelectedConfirm')))) return
  bulkDeleting.value = true
  try {
    for (const row of rows) {
      const key = apiKeyForJob(row)
      if (!key) continue
      deletingBatchId.value = row.id
      await deleteBatchImageJobRecord(key.key, row.id)
      removeJobFromList(row.id)
    }
    appStore.showSuccess(batchImageText('deleted'))
  } catch (error: any) {
    appStore.showError(batchImageErrorMessage(error, batchImageText('deleteFailed')))
  } finally {
    bulkDeleting.value = false
    deletingBatchId.value = ''
  }
}

function markJobDownloaded(batchId: string) {
  const downloadedAt = Math.floor(Date.now() / 1000)
  batchJobs.value = batchJobs.value.map(job => (job.id === batchId ? { ...job, downloaded_at: job.downloaded_at || downloadedAt } : job))
  if (currentJob.value?.id === batchId && !currentJob.value.downloaded_at) {
    currentJob.value = { ...currentJob.value, downloaded_at: downloadedAt }
  }
}

function removeJobFromList(batchId: string) {
  batchJobs.value = batchJobs.value.filter(job => job.id !== batchId)
  toggleJobSelection(batchId, false)
  if (currentJob.value?.id === batchId) closeDetail()
}

function isSuccessfulImageItem(item: Pick<BatchImageItem, 'status' | 'image_count'>) {
  return (item.status === 'succeeded' || item.status === 'success') && item.image_count > 0
}

function detailRootBatchId() {
  return currentJob.value?.parent_batch_id || selectedBatchId.value || currentJob.value?.id || ''
}

function isChildDetailItem(item: Pick<BatchImageDetailItem, 'batch_id'>) {
  const rootBatchId = detailRootBatchId()
  return Boolean(rootBatchId && item.batch_id && item.batch_id !== rootBatchId)
}

function retrySourceCustomID(customID: string) {
  return String(customID || '').replace(/(?:_retry_[a-z0-9]+)+$/i, '')
}

async function loadItems() {
  const batchId = selectedBatchId.value || currentJob.value?.id || ''
  if (!batchId) return
  const key = keyForSelectedBatch() || requireApiKey()
  if (!key) return
  const requestSeq = ++itemsRequestSeq
  loadingItems.value = true
  try {
    clearItemPreviews()
    const jobs = detailJobsForBatch(batchId)
    const results = await Promise.all(
      jobs.map(async (job) => {
        const result = await listBatchImageItems(key.key, job.id)
        return (result.data || []).map(item => ({
          ...item,
          batch_id: job.id,
          source_task_name: detailSourceName(job, batchId),
        }))
      }),
    )
    if (requestSeq !== itemsRequestSeq || (selectedBatchId.value && selectedBatchId.value !== batchId)) {
      return
    }
    const detailItems = results.flat()
    items.value = detailItems
    void hydrateCachedItemPreviews(detailItems, batchId, requestSeq)
  } catch (error: any) {
    if (requestSeq !== itemsRequestSeq) return
    appStore.showError(batchImageErrorMessage(error, batchImageText('loadItemsFailed')))
  } finally {
    if (requestSeq === itemsRequestSeq) {
      loadingItems.value = false
    }
  }
}

function detailJobsForBatch(batchId: string): BatchImageJobRow[] {
  const row = batchJobs.value.find(job => job.id === batchId)
  const base = row || (currentJob.value && currentJob.value.id === batchId ? toJobRow(currentJob.value, keyForSelectedBatch() || selectedApiKey.value) : null)
  if (!base) return []
  if (base.parent_batch_id) return [base]
  return [base, ...(childrenByParent.value.get(base.id) || [])]
}

function detailSourceName(job: Pick<BatchImageJobRow, 'id' | 'task_name' | 'parent_batch_id'>, rootBatchId: string) {
  const name = job.task_name || job.id
  if (job.id === rootBatchId) return t('batchImage.detail.mainTask', { name })
  return t('batchImage.detail.childTask', { name })
}

function copyInstruction() {
  void copyToClipboard(agentInstruction.value, batchImageText('copiedInstruction'))
}

function isZhLocale() {
  return String(locale.value || '').toLowerCase().startsWith('zh')
}

function batchImageText(key: BatchImageTextKey) {
  return t(`batchImage.messages.${key}`)
}

function batchImageErrorMessage(error: any, fallback: string) {
  return formatBatchImageErrorMessage(error, fallback, t, isZhLocale())
}

onMounted(() => {
  void appStore.fetchPublicSettings()
  void refreshPage()
  document.addEventListener('click', closeMoreMenu)
  window.addEventListener('resize', closeMoreMenu)
  window.addEventListener('scroll', closeMoreMenu, true)
  window.addEventListener('resize', closePromptPopover)
  window.addEventListener('scroll', closePromptPopover, true)
})

watch(
  () => form.apiKeyId,
  () => {
    void loadAvailableModels()
  },
)

// 粘贴/清空临时明文后防抖刷新依赖网关的列表，避免逐字输入触发双请求风暴。
watch(activeApiKey, (value) => {
  if (activeApiKeyDebounceTimer) {
    clearTimeout(activeApiKeyDebounceTimer)
    activeApiKeyDebounceTimer = null
  }
  if (!value) {
    batchJobsRequestSeq += 1
    modelRequestSeq += 1
    availableBatchImageModels.value = []
    batchJobs.value = []
    pagination.has_more = false
    return
  }
  activeApiKeyDebounceTimer = setTimeout(() => {
    activeApiKeyDebounceTimer = null
    if (!activeApiKey.value) return
    void loadAvailableModels()
    void loadBatchJobs()
  }, 350)
})

onBeforeUnmount(() => {
  stopPolling()
  detailJobRequestSeq += 1
  itemsRequestSeq += 1
  batchJobsRequestSeq += 1
  modelRequestSeq += 1
  if (activeApiKeyDebounceTimer) {
    clearTimeout(activeApiKeyDebounceTimer)
    activeApiKeyDebounceTimer = null
  }
  clearItemPreviews()
  document.removeEventListener('click', closeMoreMenu)
  window.removeEventListener('resize', closeMoreMenu)
  window.removeEventListener('scroll', closeMoreMenu, true)
  window.removeEventListener('resize', closePromptPopover)
  window.removeEventListener('scroll', closePromptPopover, true)
})
</script>

<style scoped>
.batch-row-action {
  display: flex !important;
  flex-direction: column !important;
  align-items: center !important;
  justify-content: center !important;
  min-width: 42px;
  line-height: 1;
}

.batch-row-action :deep(svg) {
  margin-right: 0 !important;
}

.batch-row-action:focus-visible {
  outline: 2px solid var(--ui-primary);
  outline-offset: 2px;
}

.batch-prompt-popover {
  user-select: text;
}

.batch-prompt-popover p {
  scrollbar-width: thin;
}
</style>

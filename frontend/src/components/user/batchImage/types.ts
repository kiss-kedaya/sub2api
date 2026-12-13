import type {
  BatchImageItem,
  BatchImageJob,
  BatchImageReferenceImage,
  BatchImageStatus,
} from '@/api/batchImage'

export type BatchImageJobRow = Pick<
  BatchImageJob,
  | 'id'
  | 'task_name'
  | 'parent_batch_id'
  | 'status'
  | 'model'
  | 'provider'
  | 'item_count'
  | 'success_count'
  | 'fail_count'
  | 'estimated_cost'
  | 'hold_amount'
  | 'actual_cost'
  | 'created_at'
  | 'downloaded_at'
> & {
  api_key_id: number
  api_key_name: string
  child_count: number
  is_child?: boolean
}

export type BatchImageDetailItem = BatchImageItem & {
  batch_id: string
  source_task_name: string
}

export type PromptRow = {
  localId: string
  custom_id: string
  prompt: string
  output_count: number
  reference_images: BatchImageReferenceImage[]
}

export type ReferenceImageDraft = BatchImageReferenceImage & {
  name: string
  size: number
}

export type BatchImageCreateForm = {
  apiKeyId: number
  taskName: string
  model: string
  responseMimeType: string
}

export type BatchImageTextKey =
  | 'loadKeysFailed'
  | 'loadModelsFailed'
  | 'loadJobsFailed'
  | 'selectApiKey'
  | 'noModelsForKey'
  | 'pasteKeyRequired'
  | 'selectModel'
  | 'promptRequired'
  | 'submitted'
  | 'submitFailed'
  | 'refreshFailed'
  | 'cancelConfirm'
  | 'cancelled'
  | 'cancelFailed'
  | 'batchDownloadStarted'
  | 'downloadFailed'
  | 'retrySubmitted'
  | 'retryFailed'
  | 'retryMissingPrompts'
  | 'deleteConfirm'
  | 'deleteSelectedConfirm'
  | 'deleted'
  | 'deleteFailed'
  | 'loadItemsFailed'
  | 'loadPreviewFailed'
  | 'copiedInstruction'
  | 'loadingModels'
  | 'noModels'
  | 'noModelsHint'
  | 'noCompatibleAccount'
  | 'unsupportedProvider'
  | 'providerSubmitFailed'
  | 'vertexGcsBucketMissing'
  | 'queueFailed'
  | 'billingHoldFailed'
  | 'groupDisabled'
  | 'pricingMissing'
  | 'insufficientBalance'
  | 'invalidModel'
  | 'invalidItems'
  | 'duplicateCustomId'
  | 'promptTooLong'
  | 'invalidReferenceImage'
  | 'tooManyReferenceImages'
  | 'referenceImagesTooLarge'
  | 'tooManyOutputImages'
  | 'idempotencyConflict'
  | 'notReady'
  | 'outputDeleted'
  | 'resultMissing'
  | 'itemFailed'
  | 'itemImageIndexOutOfRange'
  | 'downloadLimited'
  | 'downloadTooLarge'
  | 'deleteNotReady'
  | 'disabled'
  | 'authRequired'
  | 'adminReference'
  | 'errorReference'

export const TERMINAL_STATUSES = new Set(['completed', 'failed', 'cancelled', 'output_deleted'])
export const BATCH_IMAGE_MAX_OUTPUTS_PER_ITEM = 4
export const BATCH_IMAGE_MAX_OUTPUTS_PER_JOB = 200

export function referenceImageLimitForModel(model: string): number {
  const normalized = String(model || '').trim().toLowerCase()
  if (!normalized) return 0
  if (normalized.includes('pro-image')) return 14
  if (normalized.includes('flash-image')) return 3
  if (normalized.includes('gemini-4') && normalized.includes('image')) return 14
  if (normalized.includes('imagen')) return 4
  return 0
}

export function uniqueCustomID(raw: string, used: Set<string>, index: number): string {
  const base = raw.replace(/[^\w.-]+/g, '_').replace(/^_+|_+$/g, '') || `img_${String(index + 1).padStart(3, '0')}`
  let candidate = base
  let suffix = 2
  while (used.has(candidate)) {
    candidate = `${base}_${suffix}`
    suffix += 1
  }
  used.add(candidate)
  return candidate
}

export function normalizeOutputCount(value: unknown): number {
  const parsed = Math.floor(Number(value || 1))
  if (!Number.isFinite(parsed)) return 1
  return Math.min(BATCH_IMAGE_MAX_OUTPUTS_PER_ITEM, Math.max(1, parsed))
}

export function canLoadItemPreview(item: BatchImageItem): boolean {
  return (item.status === 'succeeded' || item.status === 'success') && item.image_count > 0
}

export function previewCacheKey(batchId: string, customID: string, imageIndex = 0): string {
  return [batchId, customID, imageIndex].map(part => encodeURIComponent(String(part))).join(':')
}

export function formatMoney(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(Number(value))) return '$0.00'
  return `$${Number(value).toFixed(2)}`
}

export function terminalZeroCost(job: Pick<BatchImageJob, 'status' | 'actual_cost'>): boolean {
  return job.actual_cost === null && (job.status === 'failed' || job.status === 'cancelled')
}

export function formatDate(timestamp: number): string {
  if (!timestamp) return ''
  return new Date(timestamp * 1000).toLocaleString()
}

export function defaultTaskName(timestamp?: number): string {
  const date = timestamp ? new Date(timestamp * 1000) : new Date()
  return date.toLocaleString()
}

type TranslateFn = (key: string, params?: Record<string, unknown>) => string

export function statusLabel(
  t: TranslateFn,
  jobOrStatus: BatchImageStatus | Pick<BatchImageJob, 'status' | 'success_count' | 'fail_count'>,
): string {
  const status = typeof jobOrStatus === 'string' ? jobOrStatus : jobOrStatus.status
  if (typeof jobOrStatus !== 'string' && status === 'completed' && jobOrStatus.fail_count > 0) {
    if (jobOrStatus.success_count > 0) return t('batchImage.status.partialSuccess')
    return t('batchImage.status.allFailed')
  }
  const statusKeys: Record<string, string> = {
    queued: 'queued',
    running: 'running',
    indexing: 'processingResults',
    processing_results: 'processingResults',
    settling: 'settling',
    completed: 'completed',
    failed: 'failed',
    cancelled: 'cancelled',
    output_deleted: 'outputDeleted',
  }
  const key = statusKeys[status]
  return key ? t(`batchImage.status.${key}`) : status
}

export function statusBadgeColor(
  jobOrStatus: BatchImageStatus | Pick<BatchImageJob, 'status' | 'success_count' | 'fail_count'>,
): 'primary' | 'success' | 'warning' | 'error' | 'neutral' {
  const status = typeof jobOrStatus === 'string' ? jobOrStatus : jobOrStatus.status
  if (typeof jobOrStatus !== 'string' && status === 'completed' && jobOrStatus.fail_count > 0) {
    if (jobOrStatus.success_count > 0) return 'warning'
    return 'error'
  }
  if (status === 'completed') return 'success'
  if (status === 'failed' || status === 'cancelled') return 'error'
  if (status === 'output_deleted') return 'neutral'
  return 'primary'
}

export function costLabel(
  t: TranslateFn,
  job: Pick<BatchImageJob, 'status' | 'hold_amount' | 'actual_cost'>,
): string {
  if (job.actual_cost !== null) return formatMoney(job.actual_cost)
  if (terminalZeroCost(job)) return formatMoney(0)
  return t('batchImage.detail.holdCost', { amount: formatMoney(job.hold_amount) })
}

export function formatBatchImageErrorMessage(
  error: any,
  fallback: string,
  t: TranslateFn,
  isZh: boolean,
): string {
  const batchImageText = (key: BatchImageTextKey) => t(`batchImage.messages.${key}`)
  const errorRef = () => {
    const parts: string[] = []
    const code = String(error?.code || '').trim()
    const requestId = String(error?.requestId || '').trim()
    const status = String(error?.status || '').trim()
    if (code) parts.push(t('batchImage.messages.errorCodeRef', { code }))
    if (requestId) parts.push(t('batchImage.messages.requestIdRef', { id: requestId }))
    if (!code && status) parts.push(t('batchImage.messages.httpStatusRef', { status }))
    return parts.length ? `（${parts.join(isZh ? '，' : ', ')}）` : ''
  }
  const adminError = (base: string) => {
    const reference = errorRef()
    return `${base}${reference ? ` ${reference}` : ''} ${batchImageText('adminReference')}`
  }

  const code = String(error?.code || '').trim()
  const message = String(error?.message || '').trim()
  if (code === 'API_KEY_REQUIRED' || code === '401') return batchImageText('authRequired')
  if (code === 'BATCH_IMAGE_NO_ACCOUNT_AVAILABLE' || /no compatible batch image account/i.test(message)) {
    return adminError(batchImageText('noCompatibleAccount'))
  }
  if (code === 'BATCH_IMAGE_UNSUPPORTED_PROVIDER' || /unsupported batch image provider/i.test(message)) {
    return adminError(batchImageText('unsupportedProvider'))
  }
  if (code === 'BATCH_IMAGE_VERTEX_GCS_BUCKET_MISSING' || code === 'VERTEX_MANAGED_GCS_BUCKET_MISSING') {
    return adminError(batchImageText('vertexGcsBucketMissing'))
  }
  if (
    code === 'BATCH_IMAGE_PROVIDER_SUBMIT_FAILED' ||
    code === 'BATCH_IMAGE_PROVIDER_MISSING_API_KEY' ||
    code === 'BATCH_IMAGE_PROVIDER_MISSING_SERVICE_ACCOUNT' ||
    code === 'BATCH_IMAGE_PROVIDER_UNSUPPORTED_ACCOUNT'
  ) {
    return adminError(batchImageText('providerSubmitFailed'))
  }
  if (code === 'BATCH_IMAGE_QUEUE_FAILED' || code === 'BATCH_IMAGE_QUEUE_NOT_CONFIGURED') {
    return adminError(batchImageText('queueFailed'))
  }
  if (code === 'BATCH_IMAGE_BILLING_HOLD_FAILED') return adminError(batchImageText('billingHoldFailed'))
  if (code === 'BATCH_IMAGE_GROUP_DISABLED') return batchImageText('groupDisabled')
  if (code === 'BATCH_IMAGE_SETTLEMENT_PRICING_MISSING') return adminError(batchImageText('pricingMissing'))
  if (code === 'BATCH_IMAGE_INSUFFICIENT_BALANCE') return batchImageText('insufficientBalance')
  if (code === 'BATCH_IMAGE_INVALID_MODEL') return batchImageText('invalidModel')
  if (code === 'BATCH_IMAGE_INVALID_ITEMS') return batchImageText('invalidItems')
  if (code === 'BATCH_IMAGE_DUPLICATE_CUSTOM_ID') return batchImageText('duplicateCustomId')
  if (code === 'BATCH_IMAGE_PROMPT_TOO_LONG') return batchImageText('promptTooLong')
  if (code === 'BATCH_IMAGE_INVALID_REFERENCE_IMAGE') return batchImageText('invalidReferenceImage')
  if (code === 'BATCH_IMAGE_TOO_MANY_REFERENCE_IMAGES') return batchImageText('tooManyReferenceImages')
  if (code === 'BATCH_IMAGE_REFERENCE_IMAGES_TOO_LARGE') return batchImageText('referenceImagesTooLarge')
  if (code === 'BATCH_IMAGE_TOO_MANY_OUTPUT_IMAGES') return batchImageText('tooManyOutputImages')
  if (code === 'BATCH_IMAGE_IDEMPOTENCY_CONFLICT') return batchImageText('idempotencyConflict')
  if (code === 'BATCH_IMAGE_NOT_READY') return batchImageText('notReady')
  if (code === 'BATCH_IMAGE_OUTPUT_DELETED') return batchImageText('outputDeleted')
  if (code === 'BATCH_IMAGE_RESULT_MISSING') return adminError(batchImageText('resultMissing'))
  if (code === 'BATCH_IMAGE_ITEM_FAILED') return batchImageText('itemFailed')
  if (code === 'BATCH_IMAGE_ITEM_IMAGE_INDEX_OUT_OF_RANGE') return batchImageText('itemImageIndexOutOfRange')
  if (code === 'BATCH_IMAGE_DOWNLOAD_LIMITED') return batchImageText('downloadLimited')
  if (code === 'BATCH_IMAGE_DOWNLOAD_TOO_LARGE') return batchImageText('downloadTooLarge')
  if (code === 'BATCH_IMAGE_RECORD_DELETE_NOT_READY') return batchImageText('deleteNotReady')
  if (code === 'BATCH_IMAGE_DISABLED') return adminError(batchImageText('disabled'))
  if (code === 'INTERNAL_ERROR' || code === '500') return adminError(fallback)
  if (isZh) {
    const detail = message ? `${batchImageText('errorReference')}：${message}` : batchImageText('adminReference')
    return `${fallback}。${detail} ${errorRef()}`
  }
  return message || fallback
}

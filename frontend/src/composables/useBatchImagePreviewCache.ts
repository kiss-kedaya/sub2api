import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { getBatchImageItemContent, type BatchImageItem } from '@/api/batchImage'
import {
  canLoadItemPreview,
  previewCacheKey,
  type BatchImageDetailItem,
} from '@/components/user/batchImage/types'

type PreviewCacheRecord = {
  key: string
  blob: Blob
  size: number
  createdAt: number
  lastAccessedAt: number
}

type PreviewImageSource = ImageBitmap | HTMLImageElement

const PREVIEW_CACHE_DB_NAME = 'app-batch-image-preview-cache'
const PREVIEW_CACHE_STORE_NAME = 'thumbnails'
const PREVIEW_THUMBNAIL_MAX_EDGE = 360
const PREVIEW_THUMBNAIL_QUALITY = 0.72
const PREVIEW_CACHE_MAX_AGE_MS = 3 * 24 * 60 * 60 * 1000
const PREVIEW_CACHE_MAX_ENTRIES = 120
const PREVIEW_CACHE_MAX_BYTES = 48 * 1024 * 1024

export interface UseBatchImagePreviewCacheOptions {
  getSelectedBatchId: () => string
  getCurrentJobId: () => string
  getItemsRequestSeq: () => number
  resolveApiKey: () => { key: string } | null
  onLoadPreviewError: (error: unknown) => void
  onBeforeClear?: () => void
}

function previewCacheSupported(): boolean {
  return typeof window !== 'undefined' && 'indexedDB' in window
}

function idbRequest<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

async function loadPreviewImageSource(
  blob: Blob,
): Promise<{ image: PreviewImageSource; width: number; height: number; close: () => void }> {
  if ('createImageBitmap' in window) {
    const bitmap = await window.createImageBitmap(blob)
    return {
      image: bitmap,
      width: bitmap.width,
      height: bitmap.height,
      close: () => bitmap.close(),
    }
  }

  const url = URL.createObjectURL(blob)
  try {
    const image = await new Promise<HTMLImageElement>((resolve, reject) => {
      const img = new Image()
      img.onload = () => resolve(img)
      img.onerror = () => reject(new Error('image unavailable'))
      img.src = url
    })
    return {
      image,
      width: image.naturalWidth || image.width,
      height: image.naturalHeight || image.height,
      close: () => URL.revokeObjectURL(url),
    }
  } catch (error) {
    URL.revokeObjectURL(url)
    throw error
  }
}

async function createThumbnailBlob(blob: Blob): Promise<Blob> {
  const source = await loadPreviewImageSource(blob)
  const width = source.width
  const height = source.height
  const scale = Math.min(1, PREVIEW_THUMBNAIL_MAX_EDGE / Math.max(width, height))
  const targetWidth = Math.max(1, Math.round(width * scale))
  const targetHeight = Math.max(1, Math.round(height * scale))
  const canvas = document.createElement('canvas')
  canvas.width = targetWidth
  canvas.height = targetHeight
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('canvas unavailable')
  ctx.drawImage(source.image, 0, 0, targetWidth, targetHeight)
  source.close()
  return await new Promise<Blob>((resolve, reject) => {
    canvas.toBlob(
      (thumbnail) => {
        if (thumbnail) resolve(thumbnail)
        else reject(new Error('thumbnail unavailable'))
      },
      'image/webp',
      PREVIEW_THUMBNAIL_QUALITY,
    )
  })
}

export function useBatchImagePreviewCache(options: UseBatchImagePreviewCacheOptions) {
  const itemPreviewUrls = reactive<Record<string, string>>({})
  const previewLoadingIds = ref(new Set<string>())
  const previewErrorIds = ref(new Set<string>())
  const previewImageItem = ref<BatchImageItem | null>(null)

  let previewHydrateSeq = 0
  let previewCacheDBPromise: Promise<IDBDatabase | null> | null = null
  let previewCacheCleanupTimer: ReturnType<typeof setInterval> | null = null

  function itemPreviewKey(item: Pick<BatchImageItem, 'batch_id' | 'custom_id'>): string {
    return previewCacheKey(
      item.batch_id || options.getSelectedBatchId() || options.getCurrentJobId() || '',
      item.custom_id,
      0,
    )
  }

  const previewImageUrl = computed(() => {
    const item = previewImageItem.value
    if (!item) return ''
    return itemPreviewUrls[itemPreviewKey(item)] || ''
  })

  function openPreviewCacheDB(): Promise<IDBDatabase | null> {
    if (!previewCacheSupported()) return Promise.resolve(null)
    if (previewCacheDBPromise) return previewCacheDBPromise

    previewCacheDBPromise = new Promise((resolve) => {
      const request = window.indexedDB.open(PREVIEW_CACHE_DB_NAME, 1)
      request.onupgradeneeded = () => {
        const db = request.result
        if (!db.objectStoreNames.contains(PREVIEW_CACHE_STORE_NAME)) {
          const store = db.createObjectStore(PREVIEW_CACHE_STORE_NAME, { keyPath: 'key' })
          store.createIndex('lastAccessedAt', 'lastAccessedAt', { unique: false })
        }
      }
      request.onsuccess = () => resolve(request.result)
      request.onerror = () => resolve(null)
      request.onblocked = () => resolve(null)
    })
    return previewCacheDBPromise
  }

  async function deleteCachedPreview(cacheKey: string) {
    const db = await openPreviewCacheDB()
    if (!db) return
    await idbRequest(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readwrite').objectStore(PREVIEW_CACHE_STORE_NAME).delete(cacheKey),
    ).catch(() => null)
  }

  async function touchCachedPreview(cacheKey: string, lastAccessedAt: number) {
    const db = await openPreviewCacheDB()
    if (!db) return
    const record = await idbRequest<PreviewCacheRecord | undefined>(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readonly').objectStore(PREVIEW_CACHE_STORE_NAME).get(cacheKey),
    ).catch(() => undefined)
    if (!record) return
    record.lastAccessedAt = lastAccessedAt
    await idbRequest(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readwrite').objectStore(PREVIEW_CACHE_STORE_NAME).put(record),
    ).catch(() => null)
  }

  async function getCachedPreviewBlob(cacheKey: string): Promise<Blob | null> {
    const db = await openPreviewCacheDB()
    if (!db) return null
    const record = await idbRequest<PreviewCacheRecord | undefined>(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readonly').objectStore(PREVIEW_CACHE_STORE_NAME).get(cacheKey),
    ).catch(() => undefined)
    if (!record?.blob) return null

    const now = Date.now()
    if (now - record.createdAt > PREVIEW_CACHE_MAX_AGE_MS) {
      void deleteCachedPreview(cacheKey)
      return null
    }
    void touchCachedPreview(cacheKey, now)
    return record.blob
  }

  async function cleanupPreviewCache() {
    const db = await openPreviewCacheDB()
    if (!db) return
    const records = await idbRequest<PreviewCacheRecord[]>(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readonly').objectStore(PREVIEW_CACHE_STORE_NAME).getAll(),
    ).catch(() => [])
    if (!records.length) return

    const now = Date.now()
    const sorted = [...records].sort((a, b) => a.lastAccessedAt - b.lastAccessedAt)
    const deleteKeys = new Set<string>()
    let totalBytes = 0
    let keptCount = 0

    for (const record of sorted) {
      if (now - record.createdAt > PREVIEW_CACHE_MAX_AGE_MS) {
        deleteKeys.add(record.key)
        continue
      }
      totalBytes += record.size || record.blob?.size || 0
      keptCount += 1
    }

    for (const record of sorted) {
      if (deleteKeys.has(record.key)) continue
      if (keptCount <= PREVIEW_CACHE_MAX_ENTRIES && totalBytes <= PREVIEW_CACHE_MAX_BYTES) break
      deleteKeys.add(record.key)
      totalBytes -= record.size || record.blob?.size || 0
      keptCount -= 1
    }

    if (!deleteKeys.size) return
    const store = db.transaction(PREVIEW_CACHE_STORE_NAME, 'readwrite').objectStore(PREVIEW_CACHE_STORE_NAME)
    for (const key of deleteKeys) {
      store.delete(key)
    }
  }

  async function putCachedPreviewBlob(cacheKey: string, blob: Blob) {
    const db = await openPreviewCacheDB()
    if (!db) return
    const now = Date.now()
    const record: PreviewCacheRecord = {
      key: cacheKey,
      blob,
      size: blob.size,
      createdAt: now,
      lastAccessedAt: now,
    }
    await idbRequest(
      db.transaction(PREVIEW_CACHE_STORE_NAME, 'readwrite').objectStore(PREVIEW_CACHE_STORE_NAME).put(record),
    ).catch(() => null)
    void cleanupPreviewCache()
  }

  async function hydrateCachedItemPreviews(
    detailItems: BatchImageDetailItem[],
    expectedBatchId?: string,
    expectedItemsSeq?: number,
  ) {
    const previewableItems = detailItems.filter(item => canLoadItemPreview(item))
    if (!previewableItems.length || !previewCacheSupported()) return
    const hydrateSeq = ++previewHydrateSeq
    const targetBatchId = expectedBatchId ?? (options.getSelectedBatchId() || options.getCurrentJobId() || '')

    await Promise.all(
      previewableItems.map(async (item) => {
        const batchId = item.batch_id || targetBatchId
        const previewKey = itemPreviewKey(item)
        if (!batchId || itemPreviewUrls[previewKey] || previewErrorIds.value.has(previewKey)) return
        const cached = await getCachedPreviewBlob(previewCacheKey(batchId, item.custom_id, 0)).catch(() => null)
        if (!cached) return
        const isStale =
          hydrateSeq !== previewHydrateSeq ||
          (expectedItemsSeq !== undefined && expectedItemsSeq !== options.getItemsRequestSeq()) ||
          (targetBatchId !== '' &&
            options.getSelectedBatchId() !== targetBatchId &&
            options.getCurrentJobId() !== targetBatchId)
        if (isStale || itemPreviewUrls[previewKey]) return
        const url = URL.createObjectURL(cached)
        if (hydrateSeq !== previewHydrateSeq || itemPreviewUrls[previewKey]) {
          URL.revokeObjectURL(url)
          return
        }
        itemPreviewUrls[previewKey] = url
      }),
    )
  }

  async function loadItemPreview(item: BatchImageItem) {
    const batchId = item.batch_id || options.getSelectedBatchId() || options.getCurrentJobId() || ''
    const previewKey = itemPreviewKey(item)
    if (!batchId || !canLoadItemPreview(item) || (itemPreviewUrls[previewKey] && !previewErrorIds.value.has(previewKey))) {
      return
    }
    const key = options.resolveApiKey()
    if (!key) return
    const hydrateSeq = previewHydrateSeq
    const targetBatchId = options.getSelectedBatchId() || options.getCurrentJobId() || ''
    const cacheKey = previewCacheKey(batchId, item.custom_id, 0)
    previewLoadingIds.value = new Set([...previewLoadingIds.value, previewKey])
    try {
      previewErrorIds.value = new Set([...previewErrorIds.value].filter(id => id !== previewKey))
      if (itemPreviewUrls[previewKey]) {
        URL.revokeObjectURL(itemPreviewUrls[previewKey])
        delete itemPreviewUrls[previewKey]
      }
      const isStale = () =>
        hydrateSeq !== previewHydrateSeq ||
        (targetBatchId !== '' &&
          options.getSelectedBatchId() !== targetBatchId &&
          options.getCurrentJobId() !== targetBatchId)
      const cached = await getCachedPreviewBlob(cacheKey)
      if (isStale()) return
      if (cached) {
        const url = URL.createObjectURL(cached)
        if (isStale()) {
          URL.revokeObjectURL(url)
          return
        }
        if (itemPreviewUrls[previewKey]) URL.revokeObjectURL(itemPreviewUrls[previewKey])
        itemPreviewUrls[previewKey] = url
        return
      }
      const blob = await getBatchImageItemContent(key.key, batchId, item.custom_id, 0)
      if (isStale()) return
      const thumbnail = await createThumbnailBlob(blob).catch(() => blob)
      if (isStale()) return
      const url = URL.createObjectURL(thumbnail)
      if (isStale()) {
        URL.revokeObjectURL(url)
        return
      }
      if (itemPreviewUrls[previewKey]) URL.revokeObjectURL(itemPreviewUrls[previewKey])
      itemPreviewUrls[previewKey] = url
      if (thumbnail !== blob || thumbnail.size <= 1024 * 1024) {
        void putCachedPreviewBlob(cacheKey, thumbnail)
      }
    } catch (error: unknown) {
      if (hydrateSeq !== previewHydrateSeq) return
      previewErrorIds.value = new Set([...previewErrorIds.value, previewKey])
      options.onLoadPreviewError(error)
    } finally {
      const next = new Set(previewLoadingIds.value)
      next.delete(previewKey)
      previewLoadingIds.value = next
    }
  }

  function openImagePreview(item: BatchImageItem) {
    const previewKey = itemPreviewKey(item)
    if (!itemPreviewUrls[previewKey] || previewErrorIds.value.has(previewKey)) return
    previewImageItem.value = item
  }

  function closeImagePreview() {
    previewImageItem.value = null
  }

  function handlePreviewError(customID: string) {
    if (itemPreviewUrls[customID]) {
      URL.revokeObjectURL(itemPreviewUrls[customID])
      delete itemPreviewUrls[customID]
    }
    previewErrorIds.value = new Set([...previewErrorIds.value, customID])
  }

  function clearItemPreviews() {
    previewHydrateSeq += 1
    options.onBeforeClear?.()
    for (const url of Object.values(itemPreviewUrls)) {
      if (url) URL.revokeObjectURL(url)
    }
    for (const key of Object.keys(itemPreviewUrls)) {
      delete itemPreviewUrls[key]
    }
    previewLoadingIds.value = new Set()
    previewErrorIds.value = new Set()
    previewImageItem.value = null
  }

  onMounted(() => {
    void cleanupPreviewCache()
    previewCacheCleanupTimer = setInterval(() => {
      void cleanupPreviewCache()
    }, 60 * 60 * 1000)
  })

  onBeforeUnmount(() => {
    if (previewCacheCleanupTimer) {
      clearInterval(previewCacheCleanupTimer)
      previewCacheCleanupTimer = null
    }
    clearItemPreviews()
  })

  return {
    itemPreviewUrls,
    previewLoadingIds,
    previewErrorIds,
    previewImageItem,
    previewImageUrl,
    itemPreviewKey,
    hydrateCachedItemPreviews,
    loadItemPreview,
    openImagePreview,
    closeImagePreview,
    handlePreviewError,
    clearItemPreviews,
    cleanupPreviewCache,
  }
}

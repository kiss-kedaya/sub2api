<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.pricing.sortOrder.modalTitle')"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-3.5" data-testid="subsite-group-sort-modal">
      <p class="text-xs leading-5 text-muted">
        {{ t('subsiteAdmin.pricing.sortOrder.modalHint') }}
      </p>

      <!-- Platform Filter Pills -->
      <div
        v-if="!loading && platformOptions.length > 2"
        class="flex flex-wrap items-center gap-1.5"
        role="group"
        :aria-label="t('subsiteAdmin.pricing.filters.platformAll')"
        data-testid="subsite-group-sort-platform-filters"
      >
        <button
          v-for="opt in platformOptions"
          :key="opt.value"
          type="button"
          class="inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-colors"
          :class="
            activePlatform === opt.value
              ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
              : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted'
          "
          :aria-pressed="activePlatform === opt.value"
          :data-testid="`subsite-group-sort-platform-${opt.value || 'all'}`"
          @click="activePlatform = opt.value"
        >
          <PlatformIcon v-if="opt.value" :platform="toGroupPlatform(opt.value)" size="xs" />
          <span>{{ opt.label }}</span>
          <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] font-semibold tabular-nums text-default">
            {{ opt.count }}
          </span>
        </button>
      </div>

      <!-- Loading State -->
      <div
        v-if="loading"
        class="flex min-h-[180px] items-center justify-center rounded-xl border border-default bg-elevated/30"
        data-testid="subsite-group-sort-loading"
      >
        <LoadingSpinner />
      </div>

      <!-- Error State -->
      <div
        v-else-if="loadError"
        class="space-y-3 rounded-xl border border-error/30 bg-error/5 px-4 py-6 text-center"
        data-testid="subsite-group-sort-error"
      >
        <p class="text-sm text-error">{{ loadError }}</p>
        <UButton
          type="button"
          size="sm"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          :label="t('common.refresh')"
          @click="() => loadSortableGroups()"
        />
      </div>

      <!-- Empty State -->
      <EmptyState
        v-else-if="displayedItems.length === 0"
        :title="t('subsiteAdmin.pricing.sortOrder.emptyTitle')"
        :description="t('subsiteAdmin.pricing.sortOrder.emptyDescription')"
        data-testid="subsite-group-sort-empty"
      />

      <!-- Draggable Group List -->
      <div v-else class="space-y-2">
        <div
          class="max-h-[52vh] overflow-y-auto rounded-xl border border-default bg-default"
          data-testid="subsite-group-sort-list"
        >
          <VueDraggable
            v-model="displayedItems"
            :animation="180"
            handle=".subsite-sort-drag-handle"
            ghost-class="opacity-50"
            class="divide-y divide-default"
          >
            <div
              v-for="(item, idx) in displayedItems"
              :key="item.group_id"
              class="flex items-center gap-2.5 bg-default px-3 py-2.5 transition-colors hover:bg-elevated/50"
              :data-testid="`subsite-sort-row-${item.group_id}`"
            >
              <button
                type="button"
                class="subsite-sort-drag-handle inline-flex h-7 w-7 shrink-0 cursor-grab items-center justify-center rounded-lg text-dimmed hover:bg-elevated hover:text-highlighted active:cursor-grabbing"
                :aria-label="t('subsiteAdmin.pricing.sortOrder.dragAria', { name: item.display_name })"
              >
                <UIcon name="i-lucide-grip-vertical" class="size-4" />
              </button>

              <span
                class="w-6 shrink-0 text-center font-mono text-xs font-semibold tabular-nums text-muted"
                :data-testid="`subsite-sort-rank-${item.group_id}`"
              >
                {{ idx + 1 }}
              </span>

              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="truncate text-sm font-medium text-highlighted">
                    {{ item.display_name }}
                  </span>
                  <UBadge
                    v-if="item.is_self_operated"
                    color="primary"
                    variant="subtle"
                    size="xs"
                  >
                    {{ t('subsiteAdmin.pricing.sortOrder.selfOperatedBadge') }}
                  </UBadge>
                  <UBadge
                    v-if="!item.enabled"
                    color="neutral"
                    variant="subtle"
                    size="xs"
                  >
                    {{ t('subsiteAdmin.pricing.hidden') }}
                  </UBadge>
                </div>
                <div class="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-muted">
                  <span class="inline-flex items-center gap-1">
                    <PlatformIcon :platform="toGroupPlatform(item.platform)" size="xs" />
                    <span>{{ platformLabel(item.platform) }}</span>
                  </span>
                  <span class="font-mono tabular-nums text-dimmed">#{{ item.group_id }}</span>
                  <span class="font-mono tabular-nums">{{ formatSubsiteRate(item.rate_multiplier) }}</span>
                </div>
              </div>

              <div class="flex shrink-0 items-center gap-1">
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-chevron-up"
                  square
                  class="inline-flex items-center justify-center text-default disabled:opacity-30"
                  :disabled="idx === 0 || saving"
                  :aria-label="t('subsiteAdmin.pricing.sortOrder.moveUpAria', { name: item.display_name })"
                  :data-testid="`subsite-sort-up-${item.group_id}`"
                  @click="moveDisplayedItem(idx, idx - 1)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-chevron-down"
                  square
                  class="inline-flex items-center justify-center text-default disabled:opacity-30"
                  :disabled="idx === displayedItems.length - 1 || saving"
                  :aria-label="t('subsiteAdmin.pricing.sortOrder.moveDownAria', { name: item.display_name })"
                  :data-testid="`subsite-sort-down-${item.group_id}`"
                  @click="moveDisplayedItem(idx, idx + 1)"
                />
              </div>
            </div>
          </VueDraggable>
        </div>

        <p v-if="activePlatform" class="text-[11px] text-muted">
          {{ t('subsiteAdmin.pricing.sortOrder.platformFilteredHint') }}
        </p>
      </div>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="text-xs tabular-nums text-muted">
          {{ t('subsiteAdmin.pricing.sortOrder.totalCount', { count: orderedItems.length }) }}
        </span>
        <div class="flex items-center gap-2">
          <UButton
            type="button"
            color="neutral"
            variant="subtle"
            :disabled="saving"
            :label="t('common.cancel')"
            data-testid="subsite-group-sort-cancel-btn"
            @click="handleClose"
          />
          <UButton
            type="button"
            color="primary"
            :loading="saving"
            :disabled="loading || saving || orderedItems.length === 0"
            :label="saving ? t('common.saving') : t('common.save')"
            data-testid="subsite-group-sort-save-btn"
            @click="handleSave"
          />
        </div>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueDraggable } from 'vue-draggable-plus'
import BaseDialog from '@/components/common/BaseDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { subsiteAdminAPI, type SubsiteGroupConfig, type SubsiteSelfOperatedGroup } from '@/api/subsiteAdmin'
import { useAppStore } from '@/stores'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteRate, toGroupPlatform } from '@/utils/subsiteFormat'

export interface SortableSubsiteGroupItem {
  group_id: number
  display_name: string
  platform: string
  rate_multiplier: number
  enabled: boolean
  is_self_operated: boolean
  sort_order: number
}

const props = withDefaults(
  defineProps<{
    show: boolean
    initialPlatform?: string
  }>(),
  {
    initialPlatform: '',
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved'): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const activePlatform = ref('')
const orderedItems = ref<SortableSubsiteGroupItem[]>([])
let loadSeq = 0

function platformLabel(platform: string): string {
  const key = `admin.groups.platforms.${platform}`
  return te(key) ? t(key) : platform || '-'
}

const platformOptions = computed(() => {
  const counts = new Map<string, number>()
  for (const item of orderedItems.value) {
    const p = item.platform || ''
    if (!p) continue
    counts.set(p, (counts.get(p) ?? 0) + 1)
  }
  const platforms = Array.from(counts.entries()).sort((a, b) => a[0].localeCompare(b[0]))
  return [
    { value: '', label: t('subsiteAdmin.pricing.filters.platformAll'), count: orderedItems.value.length },
    ...platforms.map(([value, count]) => ({
      value,
      label: platformLabel(value),
      count,
    })),
  ]
})

/**
 * When a platform filter pill is active, dragging or moving items inside the filtered
 * view updates ONLY those items' slots inside `orderedItems`, preserving other platforms'
 * positions without scrambling unrelated groups.
 */
const displayedItems = computed<SortableSubsiteGroupItem[]>({
  get() {
    if (!activePlatform.value) return orderedItems.value
    return orderedItems.value.filter((item) => item.platform === activePlatform.value)
  },
  set(nextDisplayed) {
    if (!activePlatform.value) {
      orderedItems.value = nextDisplayed
      return
    }
    const targetPlatform = activePlatform.value
    let cursor = 0
    orderedItems.value = orderedItems.value.map((item) => {
      if (item.platform !== targetPlatform) return item
      const replacement = nextDisplayed[cursor]
      cursor += 1
      return replacement ?? item
    })
  },
})

function moveDisplayedItem(fromIdx: number, toIdx: number) {
  const current = [...displayedItems.value]
  if (fromIdx < 0 || toIdx < 0 || fromIdx >= current.length || toIdx >= current.length || fromIdx === toIdx) {
    return
  }
  const [moved] = current.splice(fromIdx, 1)
  current.splice(toIdx, 0, moved)
  displayedItems.value = current
}

function buildSortableItems(
  hostedGroups: SubsiteGroupConfig[],
  selfOperatedGroups: SubsiteSelfOperatedGroup[],
): SortableSubsiteGroupItem[] {
  const seen = new Set<number>()
  const merged: SortableSubsiteGroupItem[] = []

  for (const g of hostedGroups) {
    const configured = g.configured !== undefined ? Boolean(g.configured) : Boolean(g.updated_at || g.enabled)
    if (!configured && !g.enabled && !(g.sort_order > 0)) {
      continue
    }
    if (seen.has(g.group_id)) continue
    seen.add(g.group_id)
    merged.push({
      group_id: g.group_id,
      display_name: (g.display_name || g.group_name || `#${g.group_id}`).trim(),
      platform: g.platform || '',
      rate_multiplier: g.rate_multiplier,
      enabled: Boolean(g.enabled),
      is_self_operated: false,
      sort_order: Number.isFinite(Number(g.sort_order)) ? Number(g.sort_order) : 0,
    })
  }

  for (const sg of selfOperatedGroups) {
    if (seen.has(sg.id)) continue
    seen.add(sg.id)
    merged.push({
      group_id: sg.id,
      display_name: (sg.name || `#${sg.id}`).trim(),
      platform: sg.platform || '',
      rate_multiplier: sg.rate_multiplier,
      enabled: sg.status === 'active',
      is_self_operated: true,
      sort_order: Number.isFinite(Number(sg.sort_order)) ? Number(sg.sort_order) : 0,
    })
  }

  merged.sort((a, b) => {
    if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order
    return a.group_id - b.group_id
  })
  return merged
}

async function loadSortableGroups() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const [hostedRes, selfOpGroups] = await Promise.all([
      subsiteAdminAPI.listGroups(),
      fetchPaginatedItems<SubsiteSelfOperatedGroup>(
        (page, pageSize) => subsiteAdminAPI.listSelfOperatedGroups({ page, page_size: pageSize }),
        100,
        500,
      ).catch(() => [] as SubsiteSelfOperatedGroup[]),
    ])
    if (seq !== loadSeq) return
    orderedItems.value = buildSortableItems(hostedRes.items ?? [], selfOpGroups ?? [])
    const requestedPlatform = (props.initialPlatform || '').trim()
    if (requestedPlatform && orderedItems.value.some((item) => item.platform === requestedPlatform)) {
      activePlatform.value = requestedPlatform
    } else {
      activePlatform.value = ''
    }
  } catch (error) {
    if (seq !== loadSeq) return
    loadError.value = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

function handleClose() {
  if (saving.value) return
  emit('close')
}

async function handleSave() {
  if (saving.value || loading.value || orderedItems.value.length === 0) return
  saving.value = true
  try {
    const updates = orderedItems.value.map((item, idx) => ({
      group_id: item.group_id,
      sort_order: idx * 10,
    }))
    await subsiteAdminAPI.updateGroupSortOrders(updates)
    appStore.showSuccess(t('subsiteAdmin.pricing.sortOrder.saveSuccess'))
    emit('saved')
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    saving.value = false
  }
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      void loadSortableGroups()
    } else {
      loadSeq += 1
      loadError.value = ''
    }
  },
  { immediate: true },
)
</script>

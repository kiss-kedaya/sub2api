<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useAppUpdate } from '@/composables/useAppUpdate'
import { useReleaseChangelog } from '@/composables/useReleaseChangelog'
import type {
  ReleaseChangelogCategory,
  ReleaseChangelogEntry,
  ReleaseChangelogItem,
} from '@/api/releaseChangelog'

const { t, locale } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { updateAvailable, latestVersion, reloadNow } = useAppUpdate()
const { modalOpen, loading, error, changelog, loadChangelog, closeChangelog } = useReleaseChangelog()

const isTenantIsolated = computed(() => appStore.isSubsite || authStore.isSubsiteUser)
const isZhLocale = computed(() => String(locale.value || '').toLowerCase().startsWith('zh'))

const displayReleases = computed<ReleaseChangelogEntry[]>(() => {
  const data = changelog.value
  if (!data) return []
  if (Array.isArray(data.releases) && data.releases.length > 0) {
    return data.releases
  }
  const hasTopLevel = Boolean(
    data.version ||
      data.published_at ||
      data.summary_zh ||
      data.summary_en ||
      (data.items && data.items.length > 0),
  )
  if (!hasTopLevel) return []
  return [
    {
      version: data.version,
      published_at: data.published_at,
      summary_zh: data.summary_zh,
      summary_en: data.summary_en,
      items: data.items ?? [],
    },
  ]
})

const hasMultipleReleases = computed(() => displayReleases.value.length > 1)

// Always expand the latest release (index 0) by default; historical releases expand on click.
const expandedIndexes = ref<number[]>([0])

watch(
  [modalOpen, () => displayReleases.value.length],
  ([open]) => {
    if (open) {
      expandedIndexes.value = [0]
    }
  },
)

const allExpanded = computed(
  () =>
    displayReleases.value.length > 1 &&
    displayReleases.value.every((_, idx) => expandedIndexes.value.includes(idx)),
)

function isExpanded(idx: number): boolean {
  if (!hasMultipleReleases.value) return true
  return expandedIndexes.value.includes(idx)
}

function toggleEntry(idx: number): void {
  if (!hasMultipleReleases.value) return
  if (expandedIndexes.value.includes(idx)) {
    expandedIndexes.value = expandedIndexes.value.filter((i) => i !== idx)
  } else {
    expandedIndexes.value = [...expandedIndexes.value, idx]
  }
}

function toggleExpandAll(): void {
  if (!hasMultipleReleases.value) return
  if (allExpanded.value) {
    expandedIndexes.value = [0]
  } else {
    expandedIndexes.value = displayReleases.value.map((_, idx) => idx)
  }
}

function formatVersionPill(raw?: string): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''
  return trimmed.startsWith('v') ? trimmed : /^\d/.test(trimmed) ? `v${trimmed}` : trimmed
}

function entryVersion(entry: ReleaseChangelogEntry, idx: number): string {
  if (isTenantIsolated.value) return ''
  const raw = (entry.version || (idx === 0 ? changelog.value?.version || latestVersion.value : '') || '').trim()
  return formatVersionPill(raw)
}

function entryDate(entry: ReleaseChangelogEntry): string {
  return (entry.published_at || '').trim()
}

function entrySummary(entry: ReleaseChangelogEntry): string {
  return isZhLocale.value
    ? entry.summary_zh || entry.summary_en || ''
    : entry.summary_en || entry.summary_zh || ''
}

function entryPreview(entry: ReleaseChangelogEntry): string {
  const summary = entrySummary(entry)
  if (summary) return summary
  const firstItem = entry.items?.[0]
  if (firstItem) return itemTitle(firstItem)
  const firstLine = (entry.body || '').split('\n').map((line) => line.trim()).find(Boolean)
  return firstLine || ''
}

function itemTitle(item: ReleaseChangelogItem): string {
  return isZhLocale.value
    ? item.title_zh || item.title_en || ''
    : item.title_en || item.title_zh || ''
}

function itemDetail(item: ReleaseChangelogItem): string {
  return isZhLocale.value
    ? item.detail_zh || item.detail_en || ''
    : item.detail_en || item.detail_zh || ''
}

function categoryBadgeColor(category: ReleaseChangelogCategory): 'primary' | 'info' | 'success' | 'warning' {
  switch (category) {
    case 'feature':
      return 'primary'
    case 'fix':
      return 'success'
    case 'security':
      return 'warning'
    default:
      return 'info'
  }
}

function categoryIcon(category: ReleaseChangelogCategory): string {
  switch (category) {
    case 'feature':
      return 'i-lucide-sparkles'
    case 'fix':
      return 'i-lucide-wrench'
    case 'security':
      return 'i-lucide-shield-check'
    default:
      return 'i-lucide-zap'
  }
}

function handleRetry(): void {
  void loadChangelog(true)
}
</script>

<template>
  <BaseDialog
    :show="modalOpen"
    :title="t('appUpdate.changelogTitle')"
    :description="t('appUpdate.changelogDescription')"
    width="wide"
    :close-on-click-outside="true"
    :z-index="80"
    @close="closeChangelog"
  >
    <div class="space-y-4" data-testid="release-changelog-modal">
      <!-- Loading Skeleton -->
      <div v-if="loading && !changelog" class="space-y-3" data-testid="release-changelog-loading">
        <USkeleton class="h-14 w-full rounded-xl" />
        <USkeleton class="h-16 w-full rounded-xl" />
        <USkeleton class="h-16 w-full rounded-xl" />
      </div>

      <!-- Error State -->
      <div v-else-if="error && !changelog" class="space-y-3" data-testid="release-changelog-error">
        <UAlert
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :title="t('appUpdate.changelogLoadError')"
        />
        <div class="flex justify-end">
          <UButton
            size="sm"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            :label="t('appUpdate.changelogRetry')"
            data-testid="release-changelog-retry"
            @click="() => handleRetry()"
          />
        </div>
      </div>

      <!-- Empty State -->
      <div
        v-else-if="displayReleases.length === 0"
        class="rounded-xl border border-dashed border-default bg-elevated/25 px-4 py-6 text-center text-sm text-muted"
        data-testid="release-changelog-empty"
      >
        {{ t('appUpdate.changelogEmpty') }}
      </div>

      <!-- Historical Releases Timeline -->
      <template v-else>
        <div
          v-if="error"
          class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning/30 bg-warning/[0.08] px-3.5 py-2.5 text-xs text-default"
          role="alert"
          data-testid="release-changelog-refresh-error"
        >
          <span class="inline-flex min-w-0 items-center gap-1.5 text-pretty">
            <UIcon name="i-lucide-triangle-alert" class="size-4 shrink-0 text-warning" aria-hidden="true" />
            <span>{{ t('appUpdate.changelogLoadError') }}</span>
          </span>
          <UButton
            type="button"
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            :label="t('appUpdate.changelogRetry')"
            data-testid="release-changelog-retry"
            @click="() => handleRetry()"
          />
        </div>

        <div
          v-if="hasMultipleReleases"
          class="flex flex-wrap items-center justify-between gap-2 border-b border-default pb-3"
        >
          <span
            class="inline-flex items-center gap-1.5 text-xs font-medium tabular-nums text-muted"
            data-testid="release-changelog-history-count"
          >
            <UIcon name="i-lucide-history" class="size-3.5 shrink-0 text-primary" aria-hidden="true" />
            {{ t('appUpdate.changelogHistoryCount', { count: displayReleases.length }) }}
          </span>
          <div class="flex items-center gap-1.5">
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              :icon="allExpanded ? 'i-lucide-chevrons-down-up' : 'i-lucide-chevrons-up-down'"
              :label="allExpanded ? t('appUpdate.changelogCollapseHistory') : t('appUpdate.changelogExpandAll')"
              data-testid="release-changelog-toggle-all"
              @click="() => toggleExpandAll()"
            />
            <UButton
              type="button"
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-refresh-cw"
              :loading="loading"
              :disabled="loading"
              :title="t('appUpdate.changelogRefreshList')"
              :aria-label="t('appUpdate.changelogRefreshList')"
              data-testid="release-changelog-reload"
              @click="() => handleRetry()"
            />
          </div>
        </div>

        <UChangelogVersions
          :indicator="true"
          :indicator-motion="false"
          :ui="{
            root: 'relative',
            indicator: 'absolute top-3 bottom-3 left-2.5 start-auto ms-0 h-auto block w-px bg-border',
            container: 'flex flex-col gap-y-4 sm:gap-y-4 lg:gap-y-4',
          }"
        >
          <UChangelogVersion
            v-for="(entry, idx) in displayReleases"
            :key="`${entry.version || 'rel'}-${entry.published_at || idx}-${idx}`"
            :indicator="true"
            data-testid="release-changelog-entry"
            :data-release-index="idx"
            :ui="{
              root: 'relative pl-7 lg:grid-cols-1',
              indicator: 'absolute left-0 start-0 top-2.5 flex lg:flex w-5 items-center justify-center gap-0',
              dot: 'flex size-5 items-center justify-center rounded-full bg-elevated ring-1 ring-default',
              dotInner: idx === 0 || isExpanded(idx) ? 'size-2 rounded-full bg-primary' : 'size-2 rounded-full bg-accented',
              container: 'mx-0 max-w-none flex flex-col gap-2.5',
              header: 'space-y-2',
              meta: 'flex w-full flex-wrap items-center gap-2',
              description: 'mt-0',
            }"
          >
            <template #badge>
              <button
                v-if="hasMultipleReleases"
                type="button"
                class="group w-full min-w-0 cursor-pointer rounded-xl border px-3.5 py-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                :class="
                  isExpanded(idx)
                    ? 'border-accented bg-elevated/60'
                    : 'border-default bg-elevated/30 hover:border-accented hover:bg-elevated/55'
                "
                :aria-expanded="isExpanded(idx)"
                data-testid="release-changelog-entry-toggle"
                @click="() => toggleEntry(idx)"
              >
                <div class="flex min-w-0 items-center justify-between gap-2">
                  <div
                    class="flex min-w-0 flex-wrap items-center gap-2"
                    :data-testid="idx === 0 ? 'release-changelog-meta' : undefined"
                  >
                    <UBadge
                      v-if="entryVersion(entry, idx)"
                      :color="idx === 0 ? 'primary' : 'neutral'"
                      variant="subtle"
                      size="sm"
                      class="font-mono tabular-nums"
                      :data-testid="idx === 0 ? 'release-changelog-version' : 'release-changelog-entry-version'"
                    >
                      {{ entryVersion(entry, idx) }}
                    </UBadge>
                    <UBadge
                      v-if="idx === 0"
                      color="success"
                      variant="soft"
                      size="xs"
                      data-testid="release-changelog-latest-badge"
                    >
                      {{ t('appUpdate.changelogLatest') }}
                    </UBadge>
                    <span
                      v-if="entryDate(entry)"
                      class="text-xs tabular-nums text-muted"
                      :data-testid="idx === 0 ? 'release-changelog-date' : undefined"
                    >
                      {{ entryDate(entry) }}
                    </span>
                    <span
                      v-if="entry.title"
                      class="min-w-0 truncate text-sm font-medium text-highlighted"
                    >
                      {{ entry.title }}
                    </span>
                    <span
                      v-else-if="!entryVersion(entry, idx) && !entryDate(entry)"
                      class="text-sm font-medium text-highlighted"
                    >
                      {{ t('appUpdate.changelogVersionEntry') }}
                    </span>
                  </div>

                  <div class="flex shrink-0 items-center gap-2 text-xs text-muted">
                    <span v-if="entry.items.length > 0" class="hidden tabular-nums sm:inline">
                      {{ t('appUpdate.changelogItemCount', { count: entry.items.length }) }}
                    </span>
                    <UIcon
                      name="i-lucide-chevron-down"
                      class="size-4 shrink-0 text-dimmed transition-transform duration-150 group-hover:text-default"
                      :class="isExpanded(idx) ? 'rotate-180' : ''"
                      aria-hidden="true"
                    />
                  </div>
                </div>

                <p
                  v-if="!isExpanded(idx) && entryPreview(entry)"
                  class="mt-1.5 truncate text-xs text-muted"
                >
                  {{ entryPreview(entry) }}
                </p>
              </button>

              <div
                v-else-if="entryVersion(entry, idx) || entryDate(entry) || entry.title"
                class="flex flex-wrap items-center gap-2"
                data-testid="release-changelog-meta"
              >
                <UBadge
                  v-if="entryVersion(entry, idx)"
                  color="primary"
                  variant="subtle"
                  size="sm"
                  class="font-mono tabular-nums"
                  data-testid="release-changelog-version"
                >
                  {{ entryVersion(entry, idx) }}
                </UBadge>
                <span
                  v-if="entryDate(entry)"
                  class="text-xs tabular-nums text-muted"
                  data-testid="release-changelog-date"
                >
                  {{ entryDate(entry) }}
                </span>
                <span v-if="entry.title" class="text-sm font-medium text-highlighted">
                  {{ entry.title }}
                </span>
              </div>
            </template>

            <template v-if="isExpanded(idx) && entrySummary(entry)" #description>
              <div
                class="rounded-xl border px-3.5 py-2.5 text-sm leading-relaxed text-default text-pretty wrap-anywhere"
                :class="
                  idx === 0
                    ? 'border-primary/20 bg-primary/[0.06] dark:bg-primary/[0.1]'
                    : 'border-default bg-elevated/45'
                "
                :data-testid="idx === 0 ? 'release-changelog-summary' : 'release-changelog-entry-summary'"
              >
                {{ entrySummary(entry) }}
              </div>
            </template>

            <template #body>
              <template v-if="isExpanded(idx)">
                <ul
                  v-if="entry.items.length > 0"
                  class="space-y-2.5"
                  :data-testid="idx === 0 ? 'release-changelog-items' : 'release-changelog-entry-items'"
                >
                  <li
                    v-for="(item, itemIdx) in entry.items"
                    :key="`${idx}-${item.category}-${itemIdx}`"
                    class="rounded-xl border border-default bg-elevated/40 p-3.5 transition-colors hover:border-accented"
                    data-testid="release-changelog-item"
                  >
                    <div class="flex items-start gap-2.5">
                      <UBadge
                        :color="categoryBadgeColor(item.category)"
                        variant="subtle"
                        size="xs"
                        :icon="categoryIcon(item.category)"
                        class="mt-0.5 shrink-0"
                      >
                        {{ t(`appUpdate.categories.${item.category}`) }}
                      </UBadge>
                      <div class="min-w-0 flex-1 space-y-1">
                        <p class="text-sm font-medium leading-snug text-highlighted text-pretty wrap-anywhere">
                          {{ itemTitle(item) }}
                        </p>
                        <p
                          v-if="itemDetail(item)"
                          class="text-xs leading-relaxed text-muted text-pretty wrap-anywhere"
                        >
                          {{ itemDetail(item) }}
                        </p>
                      </div>
                    </div>
                  </li>
                </ul>

                <div
                  v-else-if="entry.body"
                  class="rounded-xl border border-default bg-elevated/35 px-3.5 py-3 text-sm leading-relaxed whitespace-pre-line text-default wrap-anywhere"
                  data-testid="release-changelog-entry-body"
                >
                  {{ entry.body }}
                </div>

                <div
                  v-else-if="!entrySummary(entry)"
                  class="rounded-xl border border-dashed border-default bg-elevated/25 px-4 py-6 text-center text-sm text-muted"
                  data-testid="release-changelog-empty"
                >
                  {{ t('appUpdate.changelogEmpty') }}
                </div>
              </template>
            </template>
          </UChangelogVersion>
        </UChangelogVersions>
      </template>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <UButton
          type="button"
          color="neutral"
          variant="outline"
          :label="updateAvailable ? t('appUpdate.changelogClose') : t('appUpdate.changelogGotIt')"
          data-testid="release-changelog-close"
          @click="() => closeChangelog()"
        />
        <UButton
          v-if="updateAvailable"
          type="button"
          color="primary"
          icon="i-lucide-refresh-cw"
          :label="t('appUpdate.changelogRefreshToApply')"
          data-testid="release-changelog-refresh"
          @click="() => reloadNow()"
        />
      </div>
    </template>
  </BaseDialog>
</template>

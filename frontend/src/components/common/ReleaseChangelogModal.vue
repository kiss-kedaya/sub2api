<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useAppStore, useAuthStore } from '@/stores'
import { useAppUpdate } from '@/composables/useAppUpdate'
import { useReleaseChangelog } from '@/composables/useReleaseChangelog'
import type { ReleaseChangelogCategory, ReleaseChangelogItem } from '@/api/releaseChangelog'

const { t, locale } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { updateAvailable, latestVersion, reloadNow } = useAppUpdate()
const { modalOpen, loading, error, changelog, loadChangelog, closeChangelog } = useReleaseChangelog()

const isTenantIsolated = computed(() => appStore.isSubsite || authStore.isSubsiteUser)
const isZhLocale = computed(() => String(locale.value || '').toLowerCase().startsWith('zh'))

const displayVersion = computed(() => {
  if (isTenantIsolated.value) return ''
  const raw = (changelog.value?.version || latestVersion.value || '').trim()
  if (!raw) return ''
  return raw.startsWith('v') ? raw : /^\d/.test(raw) ? `v${raw}` : raw
})

const displayDate = computed(() => (changelog.value?.published_at || '').trim())

const displaySummary = computed(() => {
  const entry = changelog.value
  if (!entry) return ''
  return isZhLocale.value
    ? entry.summary_zh || entry.summary_en || ''
    : entry.summary_en || entry.summary_zh || ''
})

const displayItems = computed(() => changelog.value?.items ?? [])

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

function handleRetry() {
  void loadChangelog(true)
}
</script>

<template>
  <BaseDialog
    :show="modalOpen"
    :title="t('appUpdate.changelogTitle')"
    :description="t('appUpdate.changelogDescription')"
    width="normal"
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
            @click="handleRetry"
          />
        </div>
      </div>

      <!-- Timeline Content -->
      <UChangelogVersions
        v-else
        :indicator="true"
        :indicator-motion="false"
        :ui="{
          root: 'relative',
          indicator: 'absolute top-2.5 bottom-2.5 left-2.5 block w-px bg-border',
          container: 'flex flex-col gap-y-4',
        }"
      >
        <UChangelogVersion
          :indicator="true"
          :ui="{
            root: 'relative pl-7 lg:grid-cols-1',
            indicator: 'absolute left-0 top-1 flex items-center justify-center',
            dot: 'flex size-5 items-center justify-center rounded-full bg-elevated ring-1 ring-default',
            dotInner: 'size-2 rounded-full bg-primary',
            container: 'mx-0 max-w-none flex flex-col gap-3',
            header: 'space-y-2.5',
            meta: 'flex flex-wrap items-center gap-2',
            description: 'mt-0',
          }"
        >
          <template #badge>
            <div
              v-if="displayVersion || displayDate"
              class="flex flex-wrap items-center gap-2"
              data-testid="release-changelog-meta"
            >
              <UBadge
                v-if="displayVersion"
                color="primary"
                variant="subtle"
                size="sm"
                class="font-mono tabular-nums"
                data-testid="release-changelog-version"
              >
                {{ displayVersion }}
              </UBadge>
              <span
                v-if="displayDate"
                class="text-xs tabular-nums text-muted"
                data-testid="release-changelog-date"
              >
                {{ displayDate }}
              </span>
            </div>
          </template>

          <template v-if="displaySummary" #description>
            <div
              class="rounded-xl border border-primary/20 bg-primary/[0.06] px-3.5 py-2.5 text-sm leading-relaxed text-default text-pretty dark:bg-primary/[0.1]"
              data-testid="release-changelog-summary"
            >
              {{ displaySummary }}
            </div>
          </template>

          <template #body>
            <ul v-if="displayItems.length > 0" class="space-y-2.5" data-testid="release-changelog-items">
              <li
                v-for="(item, idx) in displayItems"
                :key="`${item.category}-${idx}`"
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
                    <p v-if="itemDetail(item)" class="text-xs leading-relaxed text-muted text-pretty wrap-anywhere">
                      {{ itemDetail(item) }}
                    </p>
                  </div>
                </div>
              </li>
            </ul>

            <div
              v-else
              class="rounded-xl border border-dashed border-default bg-elevated/25 px-4 py-6 text-center text-sm text-muted"
              data-testid="release-changelog-empty"
            >
              {{ t('appUpdate.changelogEmpty') }}
            </div>
          </template>
        </UChangelogVersion>
      </UChangelogVersions>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <UButton
          type="button"
          color="neutral"
          variant="outline"
          :label="updateAvailable ? t('appUpdate.changelogClose') : t('appUpdate.changelogGotIt')"
          data-testid="release-changelog-close"
          @click="closeChangelog"
        />
        <UButton
          v-if="updateAvailable"
          type="button"
          color="primary"
          icon="i-lucide-refresh-cw"
          :label="t('appUpdate.changelogRefreshToApply')"
          data-testid="release-changelog-refresh"
          @click="reloadNow"
        />
      </div>
    </template>
  </BaseDialog>
</template>

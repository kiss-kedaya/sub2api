<template>
  <BaseDialog
    :show="open"
    :title="t('vendorStatus.drawerTitle')"
    :help="t('vendorStatus.drawerDescription')"
    help-width-class="w-72"
    width="wide"
    :close-on-click-outside="true"
    @close="emit('close')"
  >
    <div class="space-y-4" data-testid="vendor-status-drawer">
      <!-- Health summary + filter & refresh bar -->
      <div class="space-y-2.5 rounded-xl border border-default bg-muted/45 p-3">
        <!-- Compact status overview -->
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-center gap-1.5 text-xs">
            <span
              v-if="summaryCounts.incidents > 0"
              class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-semibold tabular-nums"
              :class="
                summaryCounts.outages > 0
                  ? 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:border-rose-400/25 dark:bg-rose-500/14 dark:text-rose-200'
                  : 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:border-amber-400/25 dark:bg-amber-400/12 dark:text-amber-200'
              "
            >
              <span
                class="size-1.5 shrink-0 rounded-full"
                :class="summaryCounts.outages > 0 ? 'bg-rose-500' : 'bg-amber-500'"
                aria-hidden="true"
              />
              <span>{{ t('vendorStatus.summary.activeIncidents', { count: summaryCounts.incidents }) }}</span>
            </span>
            <span
              v-else-if="summaryCounts.operational > 0 && summaryCounts.maintenance === 0"
              class="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-2.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:border-emerald-400/25 dark:bg-emerald-500/12 dark:text-emerald-300"
            >
              <span class="size-1.5 shrink-0 rounded-full bg-emerald-500" aria-hidden="true" />
              <span>{{ t('vendorStatus.summary.allOperational') }}</span>
            </span>

            <span
              v-if="summaryCounts.operational > 0"
              class="inline-flex items-center gap-1 rounded-full border border-default bg-default px-2 py-0.5 text-[11px] font-medium tabular-nums text-muted"
            >
              <span class="size-1.5 shrink-0 rounded-full bg-emerald-500" aria-hidden="true" />
              <span>{{ t('vendorStatus.summary.operationalCount', { count: summaryCounts.operational }) }}</span>
            </span>

            <span
              v-if="summaryCounts.directory > 0"
              class="inline-flex items-center gap-1 rounded-full border border-default bg-default px-2 py-0.5 text-[11px] font-medium tabular-nums text-dimmed"
            >
              <span>{{ t('vendorStatus.summary.directoryOnlyCount', { count: summaryCounts.directory }) }}</span>
            </span>
          </div>

          <div class="flex flex-wrap items-center gap-2 text-xs text-muted">
            <span class="tabular-nums">{{ updatedLabel }}</span>
            <UButton
              color="neutral"
              variant="outline"
              size="xs"
              icon="i-kubai-rotate-cw"
              data-testid="vendor-status-refresh-btn"
              :label="refreshing ? t('vendorStatus.refreshing') : t('vendorStatus.refresh')"
              :ui="{ leadingIcon: refreshing ? 'animate-spin motion-reduce:animate-none' : '' }"
              :disabled="refreshing"
              @click="refresh()"
            />
          </div>
        </div>

        <!-- Category segmented tabs -->
        <div
          class="flex flex-wrap items-center gap-1.5 border-t border-default/70 pt-2.5"
          role="group"
          :aria-label="t('vendorStatus.categories.all')"
        >
          <button
            v-for="tab in categoryTabs"
            :key="tab.value"
            type="button"
            :data-testid="`vendor-category-tab-${tab.value}`"
            :aria-pressed="activeCategory === tab.value"
            class="inline-flex min-h-8 items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
            :class="
              activeCategory === tab.value
                ? 'bg-default text-highlighted shadow-(--app-shadow-card) ring-1 ring-default'
                : 'text-muted hover:bg-default/70 hover:text-highlighted'
            "
            @click="activeCategory = tab.value"
          >
            <span>{{ tab.label }}</span>
            <span
              class="rounded-md px-1.5 py-0.5 text-[10px] font-semibold tabular-nums"
              :class="
                activeCategory === tab.value
                  ? 'bg-primary/12 text-primary'
                  : 'bg-elevated text-dimmed'
              "
            >
              {{ tab.count }}
            </span>
          </button>
        </div>
      </div>

      <!-- Quiet offline / fallback note -->
      <div
        v-if="loadFailed"
        class="flex items-center gap-2 rounded-xl border border-default bg-elevated/60 px-3 py-2 text-xs text-muted"
        role="status"
        data-testid="vendor-status-fallback-hint"
      >
        <UIcon name="i-kubai-info" class="size-3.5 shrink-0 text-dimmed" />
        <span>{{ t('vendorStatus.liveUnavailableHint') }}</span>
      </div>

      <!-- Grouped vendor cards -->
      <div class="space-y-5">
        <section
          v-for="group in visibleGroups"
          :key="group.category"
          class="space-y-2.5"
          :data-testid="`vendor-status-group-${group.category}`"
        >
          <header class="flex items-center gap-2 px-0.5">
            <h3 class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ group.label }}
            </h3>
            <span class="rounded-md bg-elevated px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-dimmed">
              {{ group.items.length }}
            </span>
          </header>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <article
              v-for="item in group.items"
              :key="item.id"
              :data-testid="`vendor-card-${item.id}`"
              class="relative flex min-w-0 flex-col justify-between gap-3 overflow-hidden rounded-xl border bg-default p-3.5 shadow-(--app-shadow-card) transition-colors hover:border-accented"
              :class="cardSurfaceClass(item.status)"
            >
              <!-- Crisp 3px accent strip on active incident cards -->
              <span
                v-if="item.status === 'outage' || item.status === 'degraded'"
                class="pointer-events-none absolute inset-y-0 left-0 w-[3px]"
                :class="item.status === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
                aria-hidden="true"
              />

              <div class="space-y-2.5">
                <div class="flex items-start justify-between gap-2.5">
                  <div class="flex min-w-0 items-center gap-2.5">
                    <span
                      class="flex size-8 shrink-0 items-center justify-center rounded-lg border border-default bg-muted/60"
                      aria-hidden="true"
                    >
                      <PlatformIcon
                        v-if="brandVisual(item.id).platform"
                        :platform="brandVisual(item.id).platform"
                        size="sm"
                      />
                      <UIcon
                        v-else
                        :name="brandVisual(item.id).icon || 'i-kubai-globe'"
                        class="size-4 shrink-0"
                        :class="brandVisual(item.id).accentClass"
                      />
                    </span>

                    <div class="min-w-0">
                      <span class="block truncate text-sm font-semibold text-highlighted">
                        {{ localizedName(item) }}
                      </span>
                      <span class="block truncate font-mono text-[11px] text-dimmed">
                        {{ displayHost(item.url) }}
                      </span>
                    </div>
                  </div>

                  <span
                    class="inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4"
                    :class="statusPillClass(item.status)"
                  >
                    <span
                      v-if="item.status === 'outage' || item.status === 'degraded'"
                      class="relative flex size-1.5 shrink-0"
                      aria-hidden="true"
                    >
                      <span
                        class="absolute inline-flex size-full animate-ping rounded-full opacity-60 motion-reduce:animate-none"
                        :class="statusDotClass(item.status)"
                      />
                      <span
                        class="relative inline-flex size-1.5 rounded-full"
                        :class="statusDotClass(item.status)"
                      />
                    </span>
                    <span
                      v-else
                      class="size-1.5 shrink-0 rounded-full"
                      :class="statusDotClass(item.status)"
                      aria-hidden="true"
                    />
                    <span>{{ statusLabel(item.status) }}</span>
                  </span>
                </div>

                <p class="line-clamp-1 text-xs leading-relaxed text-muted" :title="localizedDescription(item)">
                  {{ localizedDescription(item) }}
                </p>

                <!-- Active incident callout -->
                <div
                  v-if="item.incident_title && (item.status === 'degraded' || item.status === 'outage' || item.status === 'maintenance')"
                  class="rounded-lg border px-3 py-2.5 text-xs leading-snug"
                  :class="incidentBoxClass(item.status)"
                  :data-testid="`vendor-incident-${item.id}`"
                >
                  <div class="font-medium text-highlighted break-words">
                    {{ item.incident_title }}
                  </div>
                  <a
                    v-if="incidentHref(item)"
                    :href="incidentHref(item)"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="mt-2 inline-flex items-center gap-1 rounded-md border border-default bg-default px-2 py-1 text-[11px] font-medium text-highlighted transition-colors hover:border-primary/45 hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                  >
                    <span>{{ t('vendorStatus.viewIncident') }}</span>
                    <UIcon name="i-kubai-arrow-up-right" class="size-3 shrink-0 opacity-75" />
                  </a>
                </div>
              </div>

              <div class="flex items-center justify-between gap-2 border-t border-default/70 pt-2.5">
                <span v-if="item.stale" class="text-[11px] text-dimmed">
                  {{ t('vendorStatus.staleTag') }}
                </span>
                <span v-else class="text-[11px] text-dimmed">
                  {{ item.status_description || '' }}
                </span>

                <a
                  v-if="officialHref(item)"
                  :href="officialHref(item)"
                  target="_blank"
                  rel="noopener noreferrer"
                  :data-testid="`vendor-link-${item.id}`"
                  class="inline-flex shrink-0 items-center gap-1 rounded-lg border border-default bg-muted/40 px-2.5 py-1 text-xs font-medium text-primary transition-colors hover:border-primary/40 hover:bg-primary/10 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                >
                  <span>{{ t('vendorStatus.openOfficialPage') }}</span>
                  <UIcon name="i-kubai-external-link" class="size-3.5 shrink-0" />
                </a>
              </div>
            </article>
          </div>
        </section>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import {
  isSafeExternalStatusUrl,
  type VendorHealthStatus,
  type VendorStatusCategory,
  type VendorStatusItem,
} from '@/api/vendorStatus'
import { useVendorStatus } from '@/composables/useVendorStatus'
import { resolveVendorBrandVisual, type VendorBrandVisual } from './vendorIcon'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
}>()

const { t, locale } = useI18n()
const { snapshot, vendors, refreshing, loadFailed, load, refresh } = useVendorStatus()

const activeCategory = ref<'all' | VendorStatusCategory>('all')

watch(
  () => props.open,
  (isOpen) => {
    if (isOpen) {
      void load(false)
    }
  },
  { immediate: true },
)

const isZh = computed(() => (locale.value || 'zh').toLowerCase().startsWith('zh'))

function brandVisual(id: string): VendorBrandVisual {
  return resolveVendorBrandVisual(id)
}

function localizedName(item: VendorStatusItem): string {
  return isZh.value ? item.name_zh : item.name_en
}

function localizedDescription(item: VendorStatusItem): string {
  return isZh.value ? item.description_zh : item.description_en
}

const categoryOrder: VendorStatusCategory[] = ['overseas', 'domestic', 'gateway']

const STATUS_SORT_WEIGHT: Record<VendorHealthStatus, number> = {
  outage: 0,
  degraded: 1,
  maintenance: 2,
  operational: 3,
  unknown: 4,
}

const summaryCounts = computed(() => {
  let outages = 0
  let degraded = 0
  let maintenance = 0
  let operational = 0
  let directory = 0
  for (const v of vendors.value) {
    if (v.status === 'outage') outages += 1
    else if (v.status === 'degraded') degraded += 1
    else if (v.status === 'maintenance') maintenance += 1
    else if (v.status === 'operational') operational += 1
    else if (v.status === 'unknown') directory += 1
  }
  return {
    outages,
    incidents: outages + degraded,
    maintenance,
    operational,
    directory,
  }
})

const categoryTabs = computed(() => {
  const counts: Record<VendorStatusCategory, number> = {
    overseas: 0,
    domestic: 0,
    gateway: 0,
  }
  for (const v of vendors.value) {
    if (v.category in counts) {
      counts[v.category] += 1
    }
  }
  return [
    { value: 'all' as const, label: t('vendorStatus.categoryTabs.all'), count: vendors.value.length },
    { value: 'overseas' as const, label: t('vendorStatus.categoryTabs.overseas'), count: counts.overseas },
    { value: 'domestic' as const, label: t('vendorStatus.categoryTabs.domestic'), count: counts.domestic },
    { value: 'gateway' as const, label: t('vendorStatus.categoryTabs.gateway'), count: counts.gateway },
  ]
})

const visibleGroups = computed(() => {
  const targets = activeCategory.value === 'all' ? categoryOrder : [activeCategory.value]
  return targets
    .map((category) => ({
      category,
      label: t(`vendorStatus.categories.${category}`),
      items: vendors.value
        .filter((item) => item.category === category)
        .sort((a, b) => STATUS_SORT_WEIGHT[a.status] - STATUS_SORT_WEIGHT[b.status]),
    }))
    .filter((group) => group.items.length > 0)
})

const updatedLabel = computed(() => {
  const raw = snapshot.value.updated_at
  if (!raw) return t('vendorStatus.notUpdatedYet')
  const parsed = Date.parse(raw)
  if (!Number.isFinite(parsed)) return t('vendorStatus.notUpdatedYet')
  const formatted = new Intl.DateTimeFormat(locale.value || undefined, {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  }).format(new Date(parsed))
  return t('vendorStatus.updatedAt', { time: formatted })
})

function statusLabel(status: VendorHealthStatus): string {
  return t(`vendorStatus.status.${status}`)
}

function statusDotClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'operational':
      return 'bg-emerald-500'
    case 'degraded':
      return 'bg-amber-500'
    case 'outage':
      return 'bg-rose-500'
    case 'maintenance':
      return 'bg-sky-500'
    default:
      return 'bg-zinc-400 dark:bg-zinc-500'
  }
}

function statusPillClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'operational':
      return 'border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:border-emerald-400/25 dark:bg-emerald-500/12 dark:text-emerald-300'
    case 'degraded':
      return 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:border-amber-400/25 dark:bg-amber-400/10 dark:text-amber-200'
    case 'outage':
      return 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:border-rose-400/25 dark:bg-rose-500/12 dark:text-rose-200'
    case 'maintenance':
      return 'border-sky-500/30 bg-sky-500/10 text-sky-700 dark:border-sky-400/25 dark:bg-sky-500/12 dark:text-sky-200'
    default:
      return 'border-default bg-muted/60 text-muted'
  }
}

function cardSurfaceClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'outage':
      return 'border-rose-500/35 dark:border-rose-400/30'
    case 'degraded':
      return 'border-amber-500/35 dark:border-amber-400/25'
    default:
      return 'border-default'
  }
}

function incidentBoxClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'outage':
      return 'border-default border-l-2 border-l-rose-500 bg-muted/55 dark:bg-muted/75'
    case 'degraded':
      return 'border-default border-l-2 border-l-amber-500 bg-muted/55 dark:bg-muted/75'
    default:
      return 'border-default border-l-2 border-l-sky-500 bg-muted/55 dark:bg-muted/75'
  }
}

function officialHref(item: VendorStatusItem): string {
  return isSafeExternalStatusUrl(item.url) ? item.url : ''
}

function incidentHref(item: VendorStatusItem): string {
  if (isSafeExternalStatusUrl(item.incident_url)) return item.incident_url!
  return officialHref(item)
}

function displayHost(raw: string): string {
  try {
    return new URL(raw).host
  } catch {
    return raw
  }
}
</script>

<template>
  <BaseDialog
    :show="open"
    :title="t('vendorStatus.drawerTitle')"
    :description="t('vendorStatus.drawerDescription')"
    width="wide"
    :close-on-click-outside="true"
    @close="emit('close')"
  >
    <div class="space-y-4" data-testid="vendor-status-drawer">
      <!-- Top filter pills & refresh bar -->
      <div class="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-default bg-muted/40 p-2.5">
        <div
          class="flex flex-wrap items-center gap-1.5"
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

        <div class="flex flex-wrap items-center gap-2 text-xs text-muted">
          <span class="tabular-nums">{{ updatedLabel }}</span>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            data-testid="vendor-status-refresh-btn"
            :label="refreshing ? t('vendorStatus.refreshing') : t('vendorStatus.refresh')"
            :ui="{ leadingIcon: refreshing ? 'animate-spin motion-reduce:animate-none' : '' }"
            :disabled="refreshing"
            @click="refresh()"
          />
        </div>
      </div>

      <!-- Quiet offline / fallback note -->
      <div
        v-if="loadFailed"
        class="flex items-center gap-2 rounded-xl border border-default bg-elevated/60 px-3 py-2 text-xs text-muted"
        role="status"
        data-testid="vendor-status-fallback-hint"
      >
        <UIcon name="i-lucide-info" class="size-3.5 shrink-0 text-dimmed" />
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
              class="flex min-w-0 flex-col justify-between gap-2.5 rounded-xl border p-3.5 transition-colors"
              :class="cardSurfaceClass(item.status)"
            >
              <div class="space-y-2">
                <div class="flex items-start justify-between gap-2">
                  <div class="flex min-w-0 items-center gap-2">
                    <span
                      class="size-2.5 shrink-0 rounded-full"
                      :class="statusDotClass(item.status)"
                      aria-hidden="true"
                    />
                    <span class="truncate text-sm font-semibold text-highlighted">
                      {{ localizedName(item) }}
                    </span>
                  </div>

                  <span
                    class="inline-flex shrink-0 items-center gap-1 rounded-md px-2 py-0.5 text-[11px] font-medium"
                    :class="statusPillClass(item.status)"
                  >
                    {{ statusLabel(item.status) }}
                  </span>
                </div>

                <p class="text-xs leading-relaxed text-muted">
                  {{ localizedDescription(item) }}
                </p>

                <!-- Active incident callout -->
                <div
                  v-if="item.incident_title && (item.status === 'degraded' || item.status === 'outage' || item.status === 'maintenance')"
                  class="rounded-lg border px-2.5 py-2 text-xs leading-snug"
                  :class="incidentBoxClass(item.status)"
                  :data-testid="`vendor-incident-${item.id}`"
                >
                  <div class="font-medium break-words">
                    {{ item.incident_title }}
                  </div>
                  <a
                    v-if="incidentHref(item)"
                    :href="incidentHref(item)"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="mt-1 inline-flex items-center gap-1 text-[11px] font-semibold underline decoration-current/50 underline-offset-2 hover:decoration-current"
                  >
                    <span>{{ t('vendorStatus.viewIncident') }}</span>
                    <UIcon name="i-lucide-arrow-up-right" class="size-3 shrink-0" />
                  </a>
                </div>
              </div>

              <div class="flex items-center justify-between gap-2 border-t border-default/70 pt-2">
                <span v-if="item.stale" class="text-[11px] text-dimmed">
                  {{ t('vendorStatus.staleTag') }}
                </span>
                <span v-else class="truncate font-mono text-[11px] text-dimmed">
                  {{ displayHost(item.url) }}
                </span>

                <a
                  v-if="officialHref(item)"
                  :href="officialHref(item)"
                  target="_blank"
                  rel="noopener noreferrer"
                  :data-testid="`vendor-link-${item.id}`"
                  class="inline-flex shrink-0 items-center gap-1 rounded-lg px-2 py-1 text-xs font-medium text-primary transition-colors hover:bg-primary/10 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                >
                  <span>{{ t('vendorStatus.openOfficialPage') }}</span>
                  <UIcon name="i-lucide-external-link" class="size-3.5 shrink-0" />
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
import {
  isSafeExternalStatusUrl,
  type VendorHealthStatus,
  type VendorStatusCategory,
  type VendorStatusItem,
} from '@/api/vendorStatus'
import { useVendorStatus } from '@/composables/useVendorStatus'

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

function localizedName(item: VendorStatusItem): string {
  return isZh.value ? item.name_zh : item.name_en
}

function localizedDescription(item: VendorStatusItem): string {
  return isZh.value ? item.description_zh : item.description_en
}

const categoryOrder: VendorStatusCategory[] = ['overseas', 'domestic', 'gateway']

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
      items: vendors.value.filter((item) => item.category === category),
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
      return 'bg-emerald-500/12 text-emerald-700 dark:bg-emerald-500/18 dark:text-emerald-300'
    case 'degraded':
      return 'bg-amber-500/15 text-amber-800 dark:bg-amber-400/18 dark:text-amber-200'
    case 'outage':
      return 'bg-rose-500/15 text-rose-700 dark:bg-rose-500/20 dark:text-rose-200'
    case 'maintenance':
      return 'bg-sky-500/15 text-sky-700 dark:bg-sky-400/18 dark:text-sky-200'
    default:
      return 'bg-elevated text-muted'
  }
}

function cardSurfaceClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'outage':
      return 'border-rose-500/35 bg-rose-500/[0.04] dark:border-rose-400/35 dark:bg-rose-500/[0.07]'
    case 'degraded':
      return 'border-amber-500/35 bg-amber-500/[0.04] dark:border-amber-400/35 dark:bg-amber-400/[0.07]'
    default:
      return 'border-default bg-default'
  }
}

function incidentBoxClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'outage':
      return 'border-rose-500/30 bg-rose-500/10 text-rose-800 dark:border-rose-400/30 dark:bg-rose-500/15 dark:text-rose-100'
    case 'degraded':
      return 'border-amber-500/30 bg-amber-500/10 text-amber-900 dark:border-amber-400/30 dark:bg-amber-400/12 dark:text-amber-100'
    default:
      return 'border-sky-500/30 bg-sky-500/10 text-sky-800 dark:border-sky-400/30 dark:bg-sky-500/15 dark:text-sky-100'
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

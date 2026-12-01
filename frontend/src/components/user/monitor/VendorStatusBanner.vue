<template>
  <section
    v-if="activeIncidents.length > 0"
    role="status"
    data-testid="vendor-status-banner"
    class="relative overflow-hidden rounded-xl border bg-default shadow-(--app-shadow-card)"
    :class="bannerSurfaceClass"
  >
    <!-- Crisp semantic accent rail & whisper leading-edge wash -->
    <span
      class="pointer-events-none absolute inset-y-0 left-0 w-[3px]"
      :class="isOutage ? 'bg-rose-500' : 'bg-amber-500'"
      aria-hidden="true"
    />
    <span
      class="pointer-events-none absolute inset-0"
      :class="ambientWashClass"
      aria-hidden="true"
    />

    <div class="relative px-4 py-3.5 sm:px-4.5">
      <!-- Header row -->
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div class="flex min-w-0 flex-1 items-start gap-3">
          <div
            class="mt-0.5 flex size-9 shrink-0 items-center justify-center rounded-xl ring-1"
            :class="iconOrbClass"
            aria-hidden="true"
          >
            <UIcon
              :name="isOutage ? 'i-lucide-circle-alert' : 'i-lucide-triangle-alert'"
              class="size-4.5 shrink-0"
            />
          </div>

          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2">
              <strong class="text-sm font-semibold tracking-[-0.01em] text-highlighted">
                {{ isOutage ? t('vendorStatus.banner.outageTitle') : t('vendorStatus.banner.degradedTitle') }}
              </strong>
              <span
                class="inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4 tabular-nums"
                :class="countPillClass"
              >
                <span class="relative flex size-1.5 shrink-0" aria-hidden="true">
                  <span
                    class="absolute inline-flex size-full animate-ping rounded-full opacity-60 motion-reduce:animate-none"
                    :class="isOutage ? 'bg-rose-500' : 'bg-amber-500'"
                  />
                  <span
                    class="relative inline-flex size-1.5 rounded-full"
                    :class="isOutage ? 'bg-rose-500' : 'bg-amber-500'"
                  />
                </span>
                <span>{{ t('vendorStatus.banner.affectedCount', { count: activeIncidents.length }) }}</span>
              </span>
            </div>

            <p class="mt-0.5 text-xs leading-relaxed text-muted">
              {{ t('vendorStatus.banner.subtitle') }}
            </p>
          </div>
        </div>

        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          icon="i-lucide-activity"
          data-testid="vendor-status-banner-open-all"
          class="w-full justify-center rounded-lg sm:w-auto sm:shrink-0"
          :label="t('vendorStatus.viewAll')"
          @click="emit('open-drawer')"
        />
      </div>

      <!-- Structured active incident rows -->
      <ul class="mt-3 space-y-2">
        <li
          v-for="item in activeIncidents"
          :key="item.id"
          class="flex flex-col gap-2.5 rounded-xl border border-default/85 bg-muted/55 px-3 py-2.5 transition-colors hover:border-accented sm:flex-row sm:items-center sm:justify-between dark:bg-muted/70"
        >
          <div class="flex min-w-0 flex-1 items-start gap-2.5 sm:items-center">
            <span
              class="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg border border-default bg-default sm:mt-0"
              aria-hidden="true"
            >
              <PlatformIcon
                v-if="brandVisual(item.id).platform"
                :platform="brandVisual(item.id).platform"
                size="sm"
              />
              <UIcon
                v-else
                :name="brandVisual(item.id).icon || 'i-lucide-globe'"
                class="size-3.5 shrink-0"
                :class="brandVisual(item.id).accentClass"
              />
            </span>

            <div class="min-w-0 flex-1">
              <div class="flex flex-wrap items-center gap-2">
                <span class="text-xs font-semibold text-highlighted">
                  {{ localizedName(item) }}
                </span>
                <span
                  class="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-semibold leading-none"
                  :class="itemStatusPillClass(item.status)"
                >
                  <span
                    class="size-1.5 shrink-0 rounded-full"
                    :class="item.status === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
                    aria-hidden="true"
                  />
                  <span>{{ t(`vendorStatus.status.${item.status}`) }}</span>
                </span>
              </div>
              <p
                v-if="item.incident_title"
                class="mt-0.5 text-xs leading-relaxed text-toned break-words"
              >
                {{ item.incident_title }}
              </p>
            </div>
          </div>

          <a
            v-if="incidentHref(item)"
            :href="incidentHref(item)"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex min-h-8 w-full shrink-0 items-center justify-center gap-1 rounded-lg border border-default bg-default px-2.5 py-1 text-xs font-medium text-highlighted transition-colors hover:border-primary/45 hover:bg-primary/[0.06] hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary sm:min-h-7 sm:w-auto"
          >
            <span>{{ t('vendorStatus.openOfficialPage') }}</span>
            <UIcon name="i-lucide-arrow-up-right" class="size-3.5 shrink-0 opacity-75" />
          </a>
        </li>
      </ul>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import {
  isSafeExternalStatusUrl,
  type VendorHealthStatus,
  type VendorStatusItem,
} from '@/api/vendorStatus'
import { useVendorStatus } from '@/composables/useVendorStatus'
import { resolveVendorBrandVisual, type VendorBrandVisual } from './vendorIcon'

const emit = defineEmits<{
  'open-drawer': []
}>()

const { t, locale } = useI18n()
const { activeIncidents, worstIncidentSeverity } = useVendorStatus()

const isZh = computed(() => (locale.value || 'zh').toLowerCase().startsWith('zh'))
const isOutage = computed(() => worstIncidentSeverity.value === 'outage')

const bannerSurfaceClass = computed(() =>
  isOutage.value
    ? 'border-rose-500/35 dark:border-rose-400/30'
    : 'border-amber-500/35 dark:border-amber-400/25',
)

const ambientWashClass = computed(() =>
  isOutage.value
    ? 'bg-gradient-to-r from-rose-500/[0.06] via-rose-500/[0.015] to-transparent dark:from-rose-500/[0.08] dark:via-transparent dark:to-transparent'
    : 'bg-gradient-to-r from-amber-500/[0.06] via-amber-500/[0.015] to-transparent dark:from-amber-400/[0.07] dark:via-transparent dark:to-transparent',
)

const iconOrbClass = computed(() =>
  isOutage.value
    ? 'bg-rose-500/10 text-rose-600 ring-rose-500/25 dark:bg-rose-500/14 dark:text-rose-300 dark:ring-rose-400/25'
    : 'bg-amber-500/10 text-amber-600 ring-amber-500/25 dark:bg-amber-400/12 dark:text-amber-300 dark:ring-amber-400/25',
)

const countPillClass = computed(() =>
  isOutage.value
    ? 'border-rose-500/30 bg-rose-500/[0.08] text-rose-700 dark:border-rose-400/25 dark:bg-rose-500/12 dark:text-rose-200'
    : 'border-amber-500/30 bg-amber-500/[0.08] text-amber-800 dark:border-amber-400/25 dark:bg-amber-400/10 dark:text-amber-200',
)

function itemStatusPillClass(status: VendorHealthStatus): string {
  return status === 'outage'
    ? 'border-rose-500/30 bg-rose-500/10 text-rose-700 dark:border-rose-400/25 dark:bg-rose-500/12 dark:text-rose-200'
    : 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:border-amber-400/25 dark:bg-amber-400/10 dark:text-amber-200'
}

function brandVisual(id: string): VendorBrandVisual {
  return resolveVendorBrandVisual(id)
}

function localizedName(item: VendorStatusItem): string {
  return isZh.value ? item.name_zh : item.name_en
}

function incidentHref(item: VendorStatusItem): string {
  if (isSafeExternalStatusUrl(item.incident_url)) return item.incident_url!
  return isSafeExternalStatusUrl(item.url) ? item.url : ''
}
</script>

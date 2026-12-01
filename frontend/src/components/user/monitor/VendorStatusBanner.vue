<template>
  <section
    v-if="activeIncidents.length > 0"
    role="status"
    data-testid="vendor-status-banner"
    class="rounded-xl border px-3.5 py-3 shadow-(--app-shadow-card) sm:px-4"
    :class="bannerSurfaceClass"
  >
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div class="flex min-w-0 flex-1 items-start gap-2.5">
        <span
          class="mt-1 size-2.5 shrink-0 rounded-full"
          :class="isOutage ? 'bg-rose-500' : 'bg-amber-500'"
          aria-hidden="true"
        />
        <div class="min-w-0 flex-1 space-y-1">
          <div class="flex flex-wrap items-center gap-2">
            <strong class="text-sm font-semibold">
              {{ isOutage ? t('vendorStatus.banner.outageTitle') : t('vendorStatus.banner.degradedTitle') }}
            </strong>
            <span
              class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold tabular-nums"
              :class="badgeClass"
            >
              {{ t('vendorStatus.banner.affectedCount', { count: activeIncidents.length }) }}
            </span>
          </div>

          <ul class="space-y-1 text-xs">
            <li
              v-for="item in activeIncidents"
              :key="item.id"
              class="flex flex-wrap items-center gap-x-2 gap-y-0.5"
            >
              <span class="font-semibold">{{ localizedName(item) }}</span>
              <span
                class="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                :class="item.status === 'outage' ? 'bg-rose-500/18 text-rose-800 dark:text-rose-100' : 'bg-amber-500/18 text-amber-900 dark:text-amber-100'"
              >
                {{ t(`vendorStatus.status.${item.status}`) }}
              </span>
              <span v-if="item.incident_title" class="min-w-0 break-words opacity-90">
                {{ item.incident_title }}
              </span>
              <a
                v-if="incidentHref(item)"
                :href="incidentHref(item)"
                target="_blank"
                rel="noopener noreferrer"
                class="inline-flex shrink-0 items-center gap-0.5 font-semibold underline decoration-current/50 underline-offset-2 hover:decoration-current"
              >
                <span>{{ t('vendorStatus.openOfficialPage') }}</span>
                <UIcon name="i-lucide-arrow-up-right" class="size-3 shrink-0" />
              </a>
            </li>
          </ul>
        </div>
      </div>

      <UButton
        color="neutral"
        variant="outline"
        size="xs"
        icon="i-lucide-activity"
        data-testid="vendor-status-banner-open-all"
        class="shrink-0"
        :label="t('vendorStatus.viewAll')"
        @click="emit('open-drawer')"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { isSafeExternalStatusUrl, type VendorStatusItem } from '@/api/vendorStatus'
import { useVendorStatus } from '@/composables/useVendorStatus'

const emit = defineEmits<{
  'open-drawer': []
}>()

const { t, locale } = useI18n()
const { activeIncidents, worstIncidentSeverity } = useVendorStatus()

const isZh = computed(() => (locale.value || 'zh').toLowerCase().startsWith('zh'))
const isOutage = computed(() => worstIncidentSeverity.value === 'outage')

const bannerSurfaceClass = computed(() =>
  isOutage.value
    ? 'border-rose-500/35 bg-rose-500/[0.08] text-rose-900 dark:border-rose-400/35 dark:bg-rose-500/14 dark:text-rose-100'
    : 'border-amber-500/35 bg-amber-500/[0.08] text-amber-950 dark:border-amber-400/35 dark:bg-amber-400/12 dark:text-amber-100',
)

const badgeClass = computed(() =>
  isOutage.value
    ? 'bg-rose-500/15 text-rose-800 dark:bg-rose-400/20 dark:text-rose-100'
    : 'bg-amber-500/15 text-amber-900 dark:bg-amber-400/20 dark:text-amber-100',
)

function localizedName(item: VendorStatusItem): string {
  return isZh.value ? item.name_zh : item.name_en
}

function incidentHref(item: VendorStatusItem): string {
  if (isSafeExternalStatusUrl(item.incident_url)) return item.incident_url!
  return isSafeExternalStatusUrl(item.url) ? item.url : ''
}
</script>

<template>
  <div class="space-y-4" data-testid="mobile-protocol-matrix">
    <!-- Mobile (< md): stacked cards with zero horizontal overflow and full break-all URLs -->
    <div class="space-y-3 md:hidden">
      <div
        v-for="row in rows"
        :key="row.appId"
        :data-testid="`mobile-matrix-card-${row.appId}`"
        class="rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs dark:border-dark-700 dark:bg-dark-900/75"
      >
        <div class="flex items-center justify-between gap-2 border-b border-slate-100 pb-3 dark:border-dark-800">
          <router-link
            :to="appLocation(row.appId)"
            class="inline-flex min-w-0 items-center gap-2.5 text-[15px] font-semibold text-blue-600 hover:underline dark:text-blue-400"
          >
            <AgentBrandIcon :icon-key="iconKeyOf(row.appId)" size="sm" />
            <span class="truncate">{{ row.appName }}</span>
          </router-link>
          <span class="shrink-0 rounded-md bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-600 dark:bg-dark-800 dark:text-slate-300">
            {{ row.platformsLabel }}
          </span>
        </div>

        <div class="mt-3 space-y-2.5">
          <div
            v-for="entry in protocolEntries(row)"
            :key="entry.key"
            class="rounded-xl border px-3 py-2.5"
            :class="entry.highlightBare
              ? 'border-amber-200/90 bg-amber-50/70 dark:border-amber-500/30 dark:bg-amber-500/10'
              : 'border-slate-200/80 bg-slate-50/75 dark:border-dark-700/80 dark:bg-dark-950/75'"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                <span class="text-xs font-semibold text-slate-700 dark:text-slate-200">{{ entry.label }}</span>
                <span
                  v-if="entry.highlightBare"
                  class="rounded-md bg-amber-100 px-1.5 py-0.5 text-[10.5px] font-medium text-amber-800 dark:bg-amber-500/20 dark:text-amber-200"
                >
                  {{ t('docs.agentSetup.mobileMatrixBareOriginTag') }}
                </span>
              </div>
              <button
                type="button"
                :data-testid="`mobile-matrix-copy-card-${row.appId}-${entry.key}`"
                class="inline-flex min-h-10 shrink-0 items-center gap-1 rounded-lg border border-slate-200 bg-white px-3 text-xs font-medium text-slate-700 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-200"
                @click="emit('copy', `matrix-${row.appId}-${entry.key}`, entry.url)"
              >
                <Icon :name="copiedId === `matrix-${row.appId}-${entry.key}` ? 'check' : 'copy'" size="xs" />
                <span>{{ copiedId === `matrix-${row.appId}-${entry.key}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}</span>
              </button>
            </div>
            <code class="mt-1.5 block break-all font-mono text-[13px] font-medium text-slate-900 dark:text-slate-100">{{ entry.url }}</code>
            <p v-if="entry.note" class="mt-1 text-[11.5px] leading-5 text-amber-800 dark:text-amber-200/90">
              {{ entry.note }}
            </p>
          </div>
        </div>
      </div>
    </div>

    <!-- Tablet / Desktop (>= md): clean 4x3 comparison matrix -->
    <div class="hidden overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs dark:border-dark-700 dark:bg-dark-900/75 md:block">
      <table class="w-full min-w-[760px] table-fixed border-collapse text-left text-[13.5px]">
        <thead class="bg-slate-50 text-xs text-slate-500 dark:bg-dark-900 dark:text-slate-400">
          <tr>
            <th class="w-[15%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColApp') }}</th>
            <th class="w-[26%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColOpenai') }}</th>
            <th class="w-[26%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColClaude') }}</th>
            <th class="w-[33%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColGemini') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="row in rows"
            :key="row.appId"
            :data-testid="`mobile-matrix-row-${row.appId}`"
            class="border-t border-slate-200/80 align-top transition hover:bg-slate-50/60 dark:border-dark-700/80 dark:hover:bg-dark-900/50"
          >
            <td class="px-3.5 py-4">
              <router-link
                :to="appLocation(row.appId)"
                class="inline-flex items-center gap-2 font-semibold text-blue-600 hover:underline dark:text-blue-400"
              >
                <AgentBrandIcon :icon-key="iconKeyOf(row.appId)" size="sm" />
                <span>{{ row.appName }}</span>
              </router-link>
              <div class="mt-1 text-xs text-slate-500 dark:text-slate-400">{{ row.platformsLabel }}</div>
            </td>

            <td class="px-3.5 py-4">
              <div class="flex items-center justify-between gap-1.5">
                <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-slate-900 dark:text-slate-100">{{ row.openaiBaseUrl }}</code>
                <button
                  type="button"
                  :data-testid="`mobile-matrix-copy-${row.appId}-openai`"
                  class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-slate-200 bg-slate-50 text-slate-600 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-300"
                  :aria-label="t('docs.agentSetup.copyValue')"
                  @click="emit('copy', `matrix-${row.appId}-openai`, row.openaiBaseUrl)"
                >
                  <Icon :name="copiedId === `matrix-${row.appId}-openai` ? 'check' : 'copy'" size="xs" />
                </button>
              </div>
            </td>

            <td class="px-3.5 py-4">
              <div class="flex items-center justify-between gap-1.5">
                <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-slate-900 dark:text-slate-100">{{ row.claudeBaseUrl }}</code>
                <button
                  type="button"
                  :data-testid="`mobile-matrix-copy-${row.appId}-claude`"
                  class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-slate-200 bg-slate-50 text-slate-600 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-300"
                  :aria-label="t('docs.agentSetup.copyValue')"
                  @click="emit('copy', `matrix-${row.appId}-claude`, row.claudeBaseUrl)"
                >
                  <Icon :name="copiedId === `matrix-${row.appId}-claude` ? 'check' : 'copy'" size="xs" />
                </button>
              </div>
            </td>

            <td class="px-3.5 py-4">
              <div class="space-y-1">
                <div class="flex items-center justify-between gap-1.5">
                  <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-slate-900 dark:text-slate-100">{{ row.geminiBaseUrl }}</code>
                  <button
                    type="button"
                    :data-testid="`mobile-matrix-copy-${row.appId}-gemini`"
                    class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-slate-200 bg-slate-50 text-slate-600 transition hover:border-primary/40 hover:bg-primary/10 hover:text-primary dark:border-dark-600 dark:bg-dark-800 dark:text-slate-300"
                    :aria-label="t('docs.agentSetup.copyValue')"
                    @click="emit('copy', `matrix-${row.appId}-gemini`, row.geminiBaseUrl)"
                  >
                    <Icon :name="copiedId === `matrix-${row.appId}-gemini` ? 'check' : 'copy'" size="xs" />
                  </button>
                </div>
                <span
                  v-if="row.geminiBareOrigin"
                  class="inline-block rounded-md bg-amber-100 px-2 py-0.5 text-[11px] font-medium text-amber-800 dark:bg-amber-500/20 dark:text-amber-200"
                >
                  {{ t('docs.agentSetup.mobileMatrixBareOriginTag') }}
                </span>
                <p class="text-xs leading-5 text-slate-500 dark:text-slate-400">
                  {{ row.geminiRuleNote }}
                </p>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- High-contrast pitfall callout -->
    <div class="rounded-2xl border border-amber-200/90 bg-amber-50/75 p-4.5 dark:border-amber-500/30 dark:bg-amber-500/10 sm:p-5">
      <div class="flex items-start gap-3">
        <Icon name="exclamationTriangle" size="sm" class="mt-0.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <div class="min-w-0 space-y-1.5 text-[13.5px] leading-6 text-amber-950 dark:text-amber-100">
          <p class="font-semibold">{{ t('docs.agentSetup.mobileMatrixPitfallTitle') }}</p>
          <p class="text-amber-900/90 dark:text-amber-200/90">{{ t('docs.agentSetup.mobileMatrixPitfallGemini') }}</p>
          <p class="text-amber-900/90 dark:text-amber-200/90">{{ t('docs.agentSetup.mobileMatrixPitfallGroup') }}</p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { RouteLocationRaw } from 'vue-router'
import Icon from '@/components/icons/Icon.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import type { MobileProtocolMatrixRow } from '@/data/agentSetupGuides'

defineProps<{
  rows: MobileProtocolMatrixRow[]
  copiedId: string
  appLocation: (appId: string) => RouteLocationRaw
}>()

const emit = defineEmits<{
  copy: [id: string, text: string]
}>()

const { t } = useI18n()

function iconKeyOf(appId: string): string {
  if (appId === 'cherry-studio-mobile') return 'cherry-studio'
  return appId
}

function protocolEntries(row: MobileProtocolMatrixRow) {
  return [
    {
      key: 'openai',
      label: t('docs.agentSetup.mobileColOpenai'),
      url: row.openaiBaseUrl,
      highlightBare: false,
      note: '',
    },
    {
      key: 'claude',
      label: t('docs.agentSetup.mobileColClaude'),
      url: row.claudeBaseUrl,
      highlightBare: false,
      note: '',
    },
    {
      key: 'gemini',
      label: t('docs.agentSetup.mobileColGemini'),
      url: row.geminiBaseUrl,
      highlightBare: Boolean(row.geminiBareOrigin),
      note: row.geminiRuleNote,
    },
  ]
}
</script>

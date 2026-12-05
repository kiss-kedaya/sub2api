<template>
  <div
    class="overflow-hidden rounded-xl border border-gray-200/90 bg-gray-50/75 transition-colors dark:border-dark-700/90 dark:bg-dark-900/50"
    data-testid="cloudflare-email-guide"
  >
    <button
      type="button"
      class="flex w-full items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-gray-100/70 dark:hover:bg-dark-800/60"
      :aria-expanded="expanded"
      data-testid="cloudflare-email-guide-toggle"
      @click="expanded = !expanded"
    >
      <div class="flex min-w-0 items-center gap-2.5">
        <span
          class="flex size-7 shrink-0 items-center justify-center rounded-lg bg-primary-500/12 text-primary-600 dark:bg-primary-400/15 dark:text-primary-400"
        >
          <UIcon name="i-lucide-book-open" class="size-4" />
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-xs font-semibold text-gray-900 dark:text-gray-100 sm:text-sm">
              {{ t("cloudflareEmailGuide.title") }}
            </span>
            <UBadge color="primary" variant="subtle" size="xs">
              {{ t("cloudflareEmailGuide.badge") }}
            </UBadge>
          </div>
          <p class="mt-0.5 text-xs leading-snug text-gray-500 dark:text-gray-400">
            {{ t("cloudflareEmailGuide.subtitle") }}
          </p>
        </div>
      </div>
      <div class="flex shrink-0 items-center gap-1.5 text-xs font-medium text-primary-600 dark:text-primary-400">
        <span class="hidden sm:inline">
          {{ expanded ? t("cloudflareEmailGuide.collapse") : t("cloudflareEmailGuide.expand") }}
        </span>
        <UIcon
          name="i-lucide-chevron-down"
          class="size-4 transition-transform duration-200"
          :class="expanded ? 'rotate-180' : ''"
        />
      </div>
    </button>

    <div
      v-if="expanded"
      class="space-y-3 border-t border-gray-200/80 px-4 py-3.5 dark:border-dark-800"
      data-testid="cloudflare-email-guide-body"
    >
      <ol class="space-y-2.5">
        <li class="flex items-start gap-2.5">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary-500/15 text-[11px] font-semibold text-primary-700 dark:bg-primary-400/20 dark:text-primary-300"
          >
            1
          </span>
          <div class="min-w-0 flex-1 text-xs leading-relaxed text-gray-600 dark:text-gray-300">
            <span class="font-semibold text-gray-900 dark:text-gray-100">
              {{ t("cloudflareEmailGuide.step1Title") }}
            </span>
            <span class="ml-1">{{ t("cloudflareEmailGuide.step1Desc") }}</span>
          </div>
        </li>

        <li class="flex items-start gap-2.5">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary-500/15 text-[11px] font-semibold text-primary-700 dark:bg-primary-400/20 dark:text-primary-300"
          >
            2
          </span>
          <div class="min-w-0 flex-1 space-y-1 text-xs leading-relaxed text-gray-600 dark:text-gray-300">
            <div>
              <span class="font-semibold text-gray-900 dark:text-gray-100">
                {{ t("cloudflareEmailGuide.step2Title") }}
              </span>
              <span class="ml-1">{{ t("cloudflareEmailGuide.step2Desc") }}</span>
            </div>
            <code
              class="inline-block max-w-full overflow-x-auto rounded-md border border-gray-200/90 bg-white px-2 py-0.5 font-mono text-[11px] text-gray-700 dark:border-dark-700 dark:bg-dark-950 dark:text-gray-200"
            >
              dash.cloudflare.com/&lt;Account_ID&gt;/email-service/sending
            </code>
          </div>
        </li>

        <li class="flex items-start gap-2.5">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary-500/15 text-[11px] font-semibold text-primary-700 dark:bg-primary-400/20 dark:text-primary-300"
          >
            3
          </span>
          <div class="min-w-0 flex-1 space-y-1 text-xs leading-relaxed text-gray-600 dark:text-gray-300">
            <div>
              <span class="font-semibold text-gray-900 dark:text-gray-100">
                {{ t("cloudflareEmailGuide.step3Title") }}
              </span>
              <span class="ml-1">{{ t("cloudflareEmailGuide.step3Desc") }}</span>
            </div>
            <code
              class="inline-block max-w-full overflow-x-auto rounded-md border border-gray-200/90 bg-white px-2 py-0.5 font-mono text-[11px] text-gray-700 dark:border-dark-700 dark:bg-dark-950 dark:text-gray-200"
            >
              Account → Email Sending → Edit
            </code>
          </div>
        </li>

        <li class="flex items-start gap-2.5">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary-500/15 text-[11px] font-semibold text-primary-700 dark:bg-primary-400/20 dark:text-primary-300"
          >
            4
          </span>
          <div class="min-w-0 flex-1 text-xs leading-relaxed text-gray-600 dark:text-gray-300">
            <span class="font-semibold text-gray-900 dark:text-gray-100">
              {{ t("cloudflareEmailGuide.step4Title") }}
            </span>
            <span class="ml-1">{{ t("cloudflareEmailGuide.step4Desc") }}</span>
          </div>
        </li>
      </ol>

      <div
        class="flex items-start gap-2 rounded-lg border border-amber-200/90 bg-amber-50/75 px-3 py-2.5 text-xs leading-relaxed text-amber-900 dark:border-amber-500/30 dark:bg-amber-950/35 dark:text-amber-200"
      >
        <UIcon
          name="i-lucide-alert-triangle"
          class="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400"
        />
        <div class="min-w-0">
          <span class="font-semibold">{{ t("cloudflareEmailGuide.planNoteTitle") }}</span>
          <span class="ml-1">{{ t("cloudflareEmailGuide.planNoteDesc") }}</span>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-3 pt-0.5 text-xs">
        <a
          href="https://dash.cloudflare.com/"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 font-medium text-primary-600 hover:underline dark:text-primary-400"
        >
          <UIcon name="i-lucide-external-link" class="size-3.5" />
          {{ t("cloudflareEmailGuide.openDashboard") }}
        </a>
        <a
          href="https://developers.cloudflare.com/email-service/api/send-emails/rest-api/"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 font-medium text-gray-600 hover:text-gray-900 hover:underline dark:text-gray-300 dark:hover:text-gray-100"
        >
          <UIcon name="i-lucide-file-text" class="size-3.5" />
          {{ t("cloudflareEmailGuide.openDocs") }}
        </a>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from "vue";
import { useI18n } from "vue-i18n";

const props = withDefaults(
  defineProps<{
    defaultOpen?: boolean;
    openTrigger?: number;
  }>(),
  {
    defaultOpen: false,
    openTrigger: 0,
  },
);

const { t } = useI18n();
const expanded = ref(props.defaultOpen);

watch(
  () => props.defaultOpen,
  (next) => {
    if (next) {
      expanded.value = true;
    }
  },
);

watch(
  () => props.openTrigger,
  (next) => {
    if (next > 0) {
      expanded.value = true;
    }
  },
);
</script>

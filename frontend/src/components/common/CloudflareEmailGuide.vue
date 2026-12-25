<template>
  <div
    class="overflow-hidden rounded-xl border border-default bg-muted/70 transition-colors"
    data-testid="cloudflare-email-guide"
  >
    <button
      type="button"
      class="flex w-full items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-elevated/70"
      :aria-expanded="expanded"
      data-testid="cloudflare-email-guide-toggle"
      @click="expanded = !expanded"
    >
      <div class="flex min-w-0 items-center gap-3">
        <span
          class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/12 text-primary"
        >
          <UIcon name="i-kubai-book-open" class="size-4" />
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-xs font-semibold text-highlighted sm:text-sm">
              {{ t("cloudflareEmailGuide.title") }}
            </span>
            <UBadge color="primary" variant="subtle" size="xs">
              {{ t("cloudflareEmailGuide.badge") }}
            </UBadge>
          </div>
          <p class="mt-0.5 hidden text-xs leading-snug text-muted sm:block">
            {{ t("cloudflareEmailGuide.subtitle") }}
          </p>
        </div>
      </div>
      <div class="flex shrink-0 items-center gap-1.5 text-xs font-medium text-primary">
        <span class="hidden sm:inline">
          {{ expanded ? t("cloudflareEmailGuide.collapse") : t("cloudflareEmailGuide.expand") }}
        </span>
        <UIcon
          name="i-kubai-chevron-down"
          class="size-4 transition-transform duration-200"
          :class="expanded ? 'rotate-180' : ''"
        />
      </div>
    </button>

    <div
      v-if="expanded"
      class="space-y-3 border-t border-default px-4 py-4"
      data-testid="cloudflare-email-guide-body"
    >
      <ol class="space-y-3">
        <li class="flex items-start gap-3">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary"
          >
            1
          </span>
          <div class="min-w-0 flex-1 text-xs leading-relaxed text-toned">
            <span class="font-semibold text-highlighted">
              {{ t("cloudflareEmailGuide.step1Title") }}
            </span>
            <span class="ml-1">{{ t("cloudflareEmailGuide.step1Desc") }}</span>
          </div>
        </li>

        <li class="flex items-start gap-3">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary"
          >
            2
          </span>
          <div class="min-w-0 flex-1 space-y-1 text-xs leading-relaxed text-toned">
            <div>
              <span class="font-semibold text-highlighted">
                {{ t("cloudflareEmailGuide.step2Title") }}
              </span>
              <span class="ml-1">{{ t("cloudflareEmailGuide.step2Desc") }}</span>
            </div>
            <code
              class="inline-block max-w-full overflow-x-auto rounded-md border border-default bg-default px-2 py-0.5 font-mono text-[11px] text-default"
            >
              dash.cloudflare.com/&lt;Account_ID&gt;/email-service/sending
            </code>
          </div>
        </li>

        <li class="flex items-start gap-3">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary"
          >
            3
          </span>
          <div class="min-w-0 flex-1 space-y-1 text-xs leading-relaxed text-toned">
            <div>
              <span class="font-semibold text-highlighted">
                {{ t("cloudflareEmailGuide.step3Title") }}
              </span>
              <span class="ml-1">{{ t("cloudflareEmailGuide.step3Desc") }}</span>
            </div>
            <code
              class="inline-block max-w-full overflow-x-auto rounded-md border border-default bg-default px-2 py-0.5 font-mono text-[11px] text-default"
            >
              Account → Email Sending → Edit
            </code>
          </div>
        </li>

        <li class="flex items-start gap-3">
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary"
          >
            4
          </span>
          <div class="min-w-0 flex-1 text-xs leading-relaxed text-toned">
            <span class="font-semibold text-highlighted">
              {{ t("cloudflareEmailGuide.step4Title") }}
            </span>
            <span class="ml-1">{{ t("cloudflareEmailGuide.step4Desc") }}</span>
          </div>
        </li>
      </ol>

      <div
        class="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-3 text-xs leading-relaxed text-default"
      >
        <UIcon
          name="i-kubai-triangle-alert"
          class="mt-0.5 size-4 shrink-0 text-warning"
        />
        <div class="min-w-0">
          <span class="font-semibold text-highlighted">{{ t("cloudflareEmailGuide.planNoteTitle") }}</span>
          <span class="ml-1">{{ t("cloudflareEmailGuide.planNoteDesc") }}</span>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-3 pt-1 text-xs">
        <a
          href="https://dash.cloudflare.com/"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 font-medium text-primary hover:underline"
        >
          <UIcon name="i-kubai-external-link" class="size-3.5" />
          {{ t("cloudflareEmailGuide.openDashboard") }}
        </a>
        <a
          href="https://developers.cloudflare.com/email-service/api/send-emails/rest-api/"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 font-medium text-muted hover:text-highlighted hover:underline"
        >
          <UIcon name="i-kubai-file-text" class="size-3.5" />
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

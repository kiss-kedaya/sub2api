<template>
  <div
    class="relative min-h-dvh overflow-hidden bg-(--app-page-bg) px-4 text-default"
  >
    <!-- Ambient Background Glow -->
    <div class="pointer-events-none absolute inset-0 overflow-hidden" aria-hidden="true">
      <div
        class="absolute -right-40 -top-40 h-80 w-80 rounded-full bg-primary/10 blur-3xl"
      />
      <div
        class="absolute -bottom-40 -left-40 h-80 w-80 rounded-full bg-primary/10 blur-3xl"
      />
    </div>

    <UError
      :error="notFoundError"
      :clear="false"
      class="relative z-10 min-h-dvh"
      :ui="{
        root: 'min-h-dvh py-12',
        statusCode: 'text-sm font-semibold tracking-wider tabular-nums text-primary',
        statusMessage: 'mt-2 text-2xl font-bold tracking-tight text-highlighted text-balance sm:text-4xl',
        message: 'mt-3 max-w-md text-sm text-muted text-pretty sm:text-base',
        links: 'mt-8 flex w-full max-w-xs flex-col items-stretch justify-center gap-3 sm:max-w-none sm:flex-row sm:items-center',
      }"
    >
      <template #leading>
        <div
          class="mb-4 inline-flex size-16 items-center justify-center rounded-2xl bg-primary/10 text-primary ring-1 ring-inset ring-primary/20 shadow-(--app-shadow-card)"
        >
          <UIcon name="i-lucide-triangle-alert" class="size-8" aria-hidden="true" />
        </div>
      </template>

      <template #links>
        <UButton
          type="button"
          color="neutral"
          variant="outline"
          size="lg"
          icon="i-lucide-arrow-left"
          class="min-h-11 justify-center sm:min-h-0"
          @click="goBack"
        >
          {{ t('common.back') }}
        </UButton>
        <UButton
          to="/dashboard"
          color="primary"
          variant="solid"
          size="lg"
          icon="i-lucide-house"
          class="min-h-11 justify-center sm:min-h-0"
        >
          {{ t('errors.goToDashboard') }}
        </UButton>
      </template>
    </UError>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

const { t } = useI18n()
const router = useRouter()

const notFoundError = computed(() => ({
  statusCode: 404,
  statusMessage: t('errors.pageNotFound'),
  message: t('errors.pageNotFoundDescription'),
}))

function goBack(): void {
  router.back()
}
</script>

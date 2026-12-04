<template>
  <div
    v-if="visible"
    data-testid="connect-low-balance-banner"
    class="flex flex-col items-start justify-between gap-3 overflow-hidden rounded-2xl border border-warning/30 bg-warning/8 px-4 py-3 text-[13.5px] leading-6 text-highlighted sm:flex-row sm:items-center"
    role="status"
  >
    <div class="flex w-full min-w-0 items-start gap-2.5 sm:w-auto sm:flex-1 sm:items-center">
      <UIcon name="i-lucide-triangle-alert" class="mt-1 size-4 shrink-0 text-warning sm:mt-0" aria-hidden="true" />
      <p class="min-w-0 flex-1 break-words text-toned">
        <span class="font-medium text-warning">{{ t('connectHub.lowBalance.prefix', { balance: formattedBalance }) }}</span>
        <span>{{ t('connectHub.lowBalance.suffix', { target }) }}</span>
      </p>
    </div>
    <UButton
      v-if="rechargePath"
      :to="rechargePath"
      size="sm"
      color="neutral"
      variant="outline"
      class="shrink-0 self-end rounded-xl px-4 font-medium sm:self-auto"
      data-testid="connect-low-balance-recharge"
    >
      {{ t('connectHub.lowBalance.recharge') }}
    </UButton>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'

defineProps<{
  target: string
}>()

const { t } = useI18n()
const authStore = useAuthStore()

const availableBalance = computed(() => Number(authStore.user?.balance ?? 0))
const formattedBalance = computed(() =>
  Number.isFinite(availableBalance.value) ? `$${availableBalance.value.toFixed(2)}` : '$0.00',
)

const rechargePath = computed(() => {
  if (authStore.isSimpleMode) return ''
  if (isFeatureFlagEnabled(FeatureFlags.payment)) return '/purchase'
  if (isFeatureFlagEnabled(FeatureFlags.crypto)) return '/deposit'
  return '/redeem'
})

const visible = computed(
  () => Boolean(authStore.user) && !authStore.isSimpleMode && availableBalance.value <= 0,
)
</script>

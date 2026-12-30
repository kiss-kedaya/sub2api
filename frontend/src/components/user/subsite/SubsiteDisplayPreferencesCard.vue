<template>
  <section
    class="surface-card space-y-5 p-4 sm:p-5"
    data-testid="subsite-display-preferences-card"
  >
    <!-- Header -->
    <div class="flex flex-wrap items-start justify-between gap-2">
      <div class="flex min-w-0 items-center gap-1.5">
        <h2 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.displayPreferences.title') }}
        </h2>
        <HelpTooltip
          trigger="auto"
          side="bottom"
          :content="t('subsiteAdmin.displayPreferences.description')"
          :aria-label="t('subsiteAdmin.displayPreferences.title')"
          width-class="w-72"
        />
      </div>
      <UBadge
        v-if="isDirty"
        color="warning"
        variant="subtle"
        size="xs"
        data-testid="display-preferences-dirty-badge"
      >
        {{ t('subsiteAdmin.pricing.autoSync.unsavedBadge') }}
      </UBadge>
    </div>

    <!-- Loading Skeleton -->
    <div v-if="loading && !loaded" class="space-y-3" data-testid="display-preferences-loading">
      <USkeleton class="h-24 w-full rounded-xl" />
      <USkeleton class="h-14 w-full rounded-xl" />
      <USkeleton class="h-14 w-full rounded-xl" />
    </div>

    <!-- Error State -->
    <div
      v-else-if="loadError"
      class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-error/30 bg-error/5 px-4 py-3 text-sm text-error"
      data-testid="display-preferences-error"
    >
      <span>{{ loadError }}</span>
      <UButton
        type="button"
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-kubai-rotate-cw"
        :label="t('common.refresh')"
        @click="() => loadPreferences()"
      />
    </div>

    <div v-else class="space-y-5">
      <!-- 1. Create API Key Platform Tab Order -->
      <div class="space-y-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-1.5">
            <h3 class="text-sm font-semibold text-highlighted">
              {{ t('subsiteAdmin.displayPreferences.platformOrder.title') }}
            </h3>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.displayPreferences.platformOrder.hint')"
              :aria-label="t('subsiteAdmin.displayPreferences.platformOrder.title')"
              width-class="w-72"
            />
          </div>
          <UButton
            v-if="!isDefaultOrder"
            type="button"
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-ccw"
            :disabled="readOnly || saving"
            :label="t('subsiteAdmin.displayPreferences.platformOrder.resetDefault')"
            data-testid="platform-order-reset-btn"
            @click="resetPlatformOrder"
          />
        </div>

        <div
          class="overflow-hidden rounded-xl border border-default bg-default"
          data-testid="platform-order-list"
        >
          <VueDraggable
            v-model="platformOrder"
            :animation="180"
            :disabled="readOnly || saving"
            handle=".platform-order-drag-handle"
            ghost-class="opacity-50"
            class="divide-y divide-default"
          >
            <div
              v-for="(providerKey, idx) in platformOrder"
              :key="providerKey"
              class="flex items-center gap-2.5 bg-default px-3 py-2.5 transition-colors hover:bg-elevated/45"
              :data-testid="`platform-order-row-${providerKey}`"
            >
              <button
                type="button"
                class="platform-order-drag-handle inline-flex h-7 w-7 shrink-0 cursor-grab items-center justify-center rounded-lg text-dimmed hover:bg-elevated hover:text-highlighted active:cursor-grabbing disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="readOnly || saving"
                :aria-label="t('subsiteAdmin.pricing.sortOrder.dragAria', { name: providerLabel(providerKey) })"
              >
                <UIcon name="i-kubai-grip-vertical" class="size-4" />
              </button>

              <span
                class="w-5 shrink-0 text-center font-mono text-xs font-semibold tabular-nums text-muted"
                :data-testid="`platform-order-rank-${providerKey}`"
              >
                {{ idx + 1 }}
              </span>

              <span class="flex shrink-0 items-center gap-1" aria-hidden="true">
                <span
                  v-for="iconPlatform in providerIcons(providerKey)"
                  :key="iconPlatform"
                  :class="['flex h-6 w-6 items-center justify-center rounded-md', platformBadgeLightClass(iconPlatform)]"
                >
                  <PlatformIcon :platform="iconPlatform" size="xs" />
                </span>
              </span>

              <div class="min-w-0 flex-1">
                <p class="truncate text-sm font-medium text-highlighted">
                  {{ providerLabel(providerKey) }}
                </p>
                <p class="truncate text-[11px] text-muted">
                  {{ providerDesc(providerKey) }}
                </p>
              </div>

              <div class="flex shrink-0 items-center gap-0.5">
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-kubai-chevron-up"
                  square
                  class="inline-flex items-center justify-center text-default disabled:opacity-30"
                  :disabled="idx === 0 || readOnly || saving"
                  :aria-label="t('subsiteAdmin.pricing.sortOrder.moveUpAria', { name: providerLabel(providerKey) })"
                  :data-testid="`platform-order-up-${providerKey}`"
                  @click="movePlatform(idx, idx - 1)"
                />
                <UButton
                  type="button"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-kubai-chevron-down"
                  square
                  class="inline-flex items-center justify-center text-default disabled:opacity-30"
                  :disabled="idx === platformOrder.length - 1 || readOnly || saving"
                  :aria-label="t('subsiteAdmin.pricing.sortOrder.moveDownAria', { name: providerLabel(providerKey) })"
                  :data-testid="`platform-order-down-${providerKey}`"
                  @click="movePlatform(idx, idx + 1)"
                />
              </div>
            </div>
          </VueDraggable>
        </div>

        <!-- Compact Live Preview -->
        <div
          class="flex flex-wrap items-center gap-1.5 rounded-xl bg-elevated/45 px-3 py-2 text-xs text-muted"
          data-testid="platform-order-preview"
        >
          <span class="shrink-0 font-medium text-default">
            {{ t('subsiteAdmin.displayPreferences.platformOrder.previewLabel') }}
          </span>
          <template v-for="(providerKey, idx) in platformOrder" :key="`preview-${providerKey}`">
            <span class="inline-flex items-center gap-1 rounded-md bg-default px-2 py-0.5 font-medium text-highlighted ring-1 ring-inset ring-default">
              <span class="font-mono text-[10px] text-dimmed">{{ idx + 1 }}</span>
              <span>{{ providerLabel(providerKey) }}</span>
            </span>
            <UIcon
              v-if="idx < platformOrder.length - 1"
              name="i-kubai-chevron-right"
              class="size-3 shrink-0 text-dimmed"
              aria-hidden="true"
            />
          </template>
        </div>
      </div>

      <!-- 2. Onboarding & Quick-Create Default Smart Routing Toggle -->
      <div
        class="flex flex-col gap-3 rounded-xl border border-default bg-elevated/35 p-3.5 sm:flex-row sm:items-center sm:justify-between"
        data-testid="default-smart-routing-setting"
      >
        <div class="min-w-0 space-y-1">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-sm font-semibold text-highlighted">
              {{ t('subsiteAdmin.displayPreferences.smartRouting.label') }}
            </span>
            <UBadge
              :color="defaultSmartRoutingEnabled ? 'primary' : 'neutral'"
              variant="subtle"
              size="xs"
            >
              {{
                defaultSmartRoutingEnabled
                  ? t('subsiteAdmin.displayPreferences.smartRouting.stateOn')
                  : t('subsiteAdmin.displayPreferences.smartRouting.stateOff')
              }}
            </UBadge>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.displayPreferences.smartRouting.hint')"
              :aria-label="t('subsiteAdmin.displayPreferences.smartRouting.label')"
              width-class="w-72"
            />
          </div>
          <p class="text-xs text-muted">
            {{ t('subsiteAdmin.displayPreferences.smartRouting.shortDesc') }}
          </p>
        </div>

        <USwitch
          v-model="defaultSmartRoutingEnabled"
          class="shrink-0"
          :disabled="readOnly || saving"
          :aria-label="t('subsiteAdmin.displayPreferences.smartRouting.label')"
          data-testid="default-smart-routing-switch"
        />
      </div>

      <!-- 3. Channel Status Page Group Order Shortcut -->
      <div
        class="flex flex-col gap-3 rounded-xl border border-default bg-elevated/35 p-3.5 sm:flex-row sm:items-center sm:justify-between"
        data-testid="channel-status-order-setting"
      >
        <div class="min-w-0 space-y-1">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-sm font-semibold text-highlighted">
              {{ t('subsiteAdmin.displayPreferences.channelStatusOrder.label') }}
            </span>
            <UBadge
              :color="channelStatusGroupOrder.length > 0 ? 'primary' : 'neutral'"
              variant="subtle"
              size="xs"
              data-testid="channel-status-order-status-badge"
            >
              {{
                channelStatusGroupOrder.length > 0
                  ? t('subsiteAdmin.channelStatusSort.customOrderBadge', { count: channelStatusGroupOrder.length })
                  : t('subsiteAdmin.channelStatusSort.followGroupDefaultBadge')
              }}
            </UBadge>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.displayPreferences.channelStatusOrder.hint')"
              :aria-label="t('subsiteAdmin.displayPreferences.channelStatusOrder.label')"
              width-class="w-72"
            />
          </div>
          <p class="text-xs text-muted">
            {{ t('subsiteAdmin.displayPreferences.channelStatusOrder.shortDesc') }}
          </p>
        </div>

        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <UButton
            v-if="channelStatusGroupOrder.length > 0"
            type="button"
            size="sm"
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-ccw"
            :disabled="readOnly || resettingChannelOrder"
            :loading="resettingChannelOrder"
            :label="t('subsiteAdmin.displayPreferences.channelStatusOrder.resetBtn')"
            data-testid="channel-status-order-quick-reset-btn"
            @click="handleResetChannelStatusOrder"
          />
          <UButton
            type="button"
            size="sm"
            color="neutral"
            variant="outline"
            icon="i-kubai-list-ordered"
            :disabled="readOnly"
            :label="t('subsiteAdmin.displayPreferences.channelStatusOrder.configureBtn')"
            data-testid="open-channel-status-sort-from-settings-btn"
            @click="emit('open-channel-status-sort')"
          />
        </div>
      </div>

      <!-- Footer Save Button -->
      <div class="flex flex-col gap-2 pt-1 sm:flex-row sm:items-center sm:justify-end">
        <UButton
          type="button"
          color="primary"
          class="w-full justify-center sm:w-auto"
          :loading="saving"
          :disabled="readOnly || saving || !isDirty"
          :label="saving ? t('common.saving') : t('subsiteAdmin.displayPreferences.saveButton')"
          data-testid="display-preferences-save-btn"
          @click="handleSave"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueDraggable } from 'vue-draggable-plus'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { subsiteAdminAPI, type SubsiteDisplayPreferences } from '@/api/subsiteAdmin'
import { useAppStore } from '@/stores'
import type { GroupPlatform } from '@/types'
import {
  DEFAULT_KEY_PROVIDER_ORDER,
  isDefaultKeyProviderOrder,
  normalizeKeyProviderOrder,
  type KeyProvider,
} from '@/utils/apiKeyProviders'
import { platformBadgeLightClass } from '@/utils/platformColors'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
  }>(),
  {
    readOnly: false,
  },
)

const emit = defineEmits<{
  (e: 'open-channel-status-sort'): void
  (e: 'saved', prefs: SubsiteDisplayPreferences): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const loaded = ref(false)
const saving = ref(false)
const resettingChannelOrder = ref(false)
const loadError = ref('')

const platformOrder = ref<KeyProvider[]>([...DEFAULT_KEY_PROVIDER_ORDER])
const defaultSmartRoutingEnabled = ref(false)
const channelStatusGroupOrder = ref<number[]>([])

// Saved baseline for dirty detection
const baselinePlatformOrder = ref<KeyProvider[]>([...DEFAULT_KEY_PROVIDER_ORDER])
const baselineSmartRouting = ref(false)

let loadSeq = 0

function providerIcons(key: KeyProvider): GroupPlatform[] {
  switch (key) {
    case 'anthropic':
      return ['anthropic']
    case 'openai':
      return ['openai']
    case 'cn':
      return ['deepseek', 'kimi']
    default:
      return ['gemini', 'grok']
  }
}

function providerLabel(key: KeyProvider): string {
  switch (key) {
    case 'anthropic':
      return 'Anthropic'
    case 'openai':
      return 'OpenAI'
    case 'cn':
      return t('keys.providerCN')
    default:
      return t('keys.providerOther')
  }
}

function providerDesc(key: KeyProvider): string {
  return t(`subsiteAdmin.displayPreferences.platformOrder.desc.${key}`)
}

const isDefaultOrder = computed(() => isDefaultKeyProviderOrder(platformOrder.value))

const isDirty = computed(() => {
  if (defaultSmartRoutingEnabled.value !== baselineSmartRouting.value) return true
  return platformOrder.value.some((key, idx) => key !== baselinePlatformOrder.value[idx])
})

function movePlatform(fromIdx: number, toIdx: number) {
  if (fromIdx < 0 || toIdx < 0 || fromIdx >= platformOrder.value.length || toIdx >= platformOrder.value.length) {
    return
  }
  const next = [...platformOrder.value]
  const [moved] = next.splice(fromIdx, 1)
  next.splice(toIdx, 0, moved)
  platformOrder.value = next
}

function resetPlatformOrder() {
  platformOrder.value = [...DEFAULT_KEY_PROVIDER_ORDER]
}

function applyPreferencesSnapshot(prefs: SubsiteDisplayPreferences | null | undefined) {
  const normalizedOrder = normalizeKeyProviderOrder(prefs?.api_key_platform_order)
  platformOrder.value = [...normalizedOrder]
  baselinePlatformOrder.value = [...normalizedOrder]

  const smartRouting = prefs?.default_smart_routing_enabled === true
  defaultSmartRoutingEnabled.value = smartRouting
  baselineSmartRouting.value = smartRouting

  channelStatusGroupOrder.value = Array.isArray(prefs?.channel_status_group_order)
    ? [...prefs.channel_status_group_order]
    : []
}

async function loadPreferences() {
  if (typeof subsiteAdminAPI.getDisplayPreferences !== 'function') {
    loaded.value = true
    return
  }
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const prefs = await subsiteAdminAPI.getDisplayPreferences()
    if (seq !== loadSeq) return
    applyPreferencesSnapshot(prefs)
    loaded.value = true
  } catch (error) {
    if (seq !== loadSeq) return
    if (isStepUpCancelled(error)) return
    loadError.value = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

async function handleSave() {
  if (props.readOnly || saving.value || !isDirty.value) return
  saving.value = true
  try {
    const payloadOrder = isDefaultKeyProviderOrder(platformOrder.value) ? [] : [...platformOrder.value]
    const updated = await subsiteAdminAPI.updateDisplayPreferences({
      api_key_platform_order: payloadOrder,
      default_smart_routing_enabled: defaultSmartRoutingEnabled.value,
    })
    applyPreferencesSnapshot(updated)
    appStore.showSuccess(t('subsiteAdmin.displayPreferences.saveSuccess'))
    void appStore.fetchPublicSettings?.(true)
    emit('saved', updated)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    saving.value = false
  }
}

async function handleResetChannelStatusOrder() {
  if (props.readOnly || resettingChannelOrder.value) return
  resettingChannelOrder.value = true
  try {
    const updated = await subsiteAdminAPI.updateDisplayPreferences({
      channel_status_group_order: [],
    })
    channelStatusGroupOrder.value = []
    appStore.showSuccess(t('subsiteAdmin.channelStatusSort.resetSuccess'))
    emit('saved', updated)
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    resettingChannelOrder.value = false
  }
}

function syncChannelStatusOrder(order: number[]) {
  channelStatusGroupOrder.value = Array.isArray(order) ? [...order] : []
}

onMounted(() => {
  void loadPreferences()
})

defineExpose({
  refresh: loadPreferences,
  syncChannelStatusOrder,
})
</script>

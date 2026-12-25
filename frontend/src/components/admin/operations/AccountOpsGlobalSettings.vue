<template>
  <form id="account-ops-global-form" class="rounded-xl border border-default bg-elevated/40 p-4" @submit.prevent="save">
    <fieldset :disabled="busy || disabled" class="space-y-4">
      <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0 flex-1 space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <h4 class="text-xs font-semibold tracking-wide text-highlighted">{{ t('accountOps.globalSettings') }}</h4>
              <HelpTooltip :content="t('accountOps.globalFailuresHint')" />
            </div>
            <UBadge v-if="wasClamped" color="warning" variant="subtle" size="xs" data-testid="global-cooldown-clamped">
              {{ t('accountOps.cooldownClampedHint') }}
            </UBadge>
          </div>
          <div class="flex flex-wrap items-center gap-x-5 gap-y-3">
            <div class="flex flex-wrap items-center gap-2 text-sm">
              <span class="font-medium text-default">{{ t('accountOps.cooldown') }}</span>
              <UInput
                v-model.number="draft.cooldown_minutes"
                type="number"
                min="30"
                max="1440"
                step="1"
                required
                size="sm"
                class="w-24 tabular-nums"
                data-testid="global-cooldown"
                :aria-label="t('accountOps.cooldown')"
                @update:model-value="dirty = true"
              />
              <span class="text-muted">{{ t('accountOps.minutes') }}</span>
              <div class="flex flex-wrap items-center gap-1" role="group" :aria-label="t('accountOps.cooldown')">
                <button
                  v-for="preset in cooldownPresets"
                  :key="preset"
                  type="button"
                  class="min-h-8 rounded-full border px-2.5 text-xs font-medium tabular-nums transition-colors"
                  :class="draft.cooldown_minutes === preset
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-default bg-default text-muted hover:text-highlighted'"
                  :data-testid="`global-cooldown-chip-${preset}`"
                  @click="selectCooldown(preset)"
                >
                  {{ preset }}m
                </button>
              </div>
            </div>
            <div class="flex items-center gap-1">
              <USwitch
                v-model="draft.eta_enabled"
                size="sm"
                data-testid="global-eta-enabled"
                :label="t('accountOps.etaGlobalToggle')"
                @update:model-value="dirty = true; etaDirty = true"
              />
              <HelpTooltip :content="t('accountOps.etaGlobalHint')" />
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-x-6 gap-y-2 border-t border-default/70 pt-3">
            <UCheckbox v-model="draft.balance_low" :label="t('accountOps.balance_low')" data-testid="global-balance-low" @update:model-value="dirty = true" />
            <UCheckbox v-model="draft.weekly_quota" :label="t('accountOps.weekly_quota')" data-testid="global-weekly-quota" @update:model-value="dirty = true" />
          </div>
        </div>
        <UButton
          type="submit"
          color="primary"
          variant="soft"
          class="shrink-0"
          :disabled="!dirty"
          :label="t(busy ? 'common.loading' : 'accountOps.saveGlobalSettings')"
        />
      </div>
    </fieldset>
  </form>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { accountOpsMessages } from './accountOpsMessages'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { saveAccountOpsNotificationSettings } from '@/api/admin/accountOps'
import type { AccountOpsConfig, AccountOpsNotificationSettings } from '@/api/admin/accountOps'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = defineProps<{ config: AccountOpsConfig; disabled?: boolean }>()
const emit = defineEmits<{ (event: 'saved', config: AccountOpsConfig): void; (event: 'error', message: string): void; (event: 'saving', value: boolean): void }>()
const { t } = useI18n({ useScope: 'local', messages: accountOpsMessages })
const cooldownPresets = [30, 60, 120]
const draft = reactive({ balance_low: true, weekly_quota: true, cooldown_minutes: 30, eta_enabled: true })
const dirty = ref(false), etaDirty = ref(false), busy = ref(false)
const wasClamped = computed(() => props.config.cooldown_clamped === true)
let alive = true
watch([() => props.config.balance_low, () => props.config.weekly_quota, () => props.config.cooldown_minutes, () => props.config.eta_enabled], () => {
  if (!dirty.value && !busy.value) reset(props.config)
}, { immediate: true })
function reset(config: AccountOpsConfig) {
  Object.assign(draft, {
    balance_low: config.balance_low,
    weekly_quota: config.weekly_quota,
    cooldown_minutes: Math.max(30, config.cooldown_minutes || 30),
    eta_enabled: config.eta_enabled ?? true
  })
  dirty.value = false
  etaDirty.value = false
}
function selectCooldown(minutes: number) {
  draft.cooldown_minutes = minutes
  dirty.value = true
}
onBeforeUnmount(() => { alive = false; emit('saving', false) })
async function save() {
  if (busy.value || props.disabled || !dirty.value) return
  if (!Number.isInteger(draft.cooldown_minutes) || draft.cooldown_minutes < 30 || draft.cooldown_minutes > 1440) {
    emit('error', t('accountOps.cooldownInvalid'))
    return
  }
  const payload: AccountOpsNotificationSettings = {
    balance_low: draft.balance_low,
    weekly_quota: draft.weekly_quota,
    cooldown_minutes: draft.cooldown_minutes
  }
  if (etaDirty.value) {
    payload.eta_enabled = draft.eta_enabled
  }
  busy.value = true
  emit('saving', true)
  try {
    const config = await saveAccountOpsNotificationSettings(payload)
    if (alive) { reset(config); emit('saved', config) }
  } catch (e) {
    if (alive) emit('error', extractApiErrorMessage(e, t('accountOps.saveFailed')))
  } finally {
    if (alive) { busy.value = false; emit('saving', false) }
  }
}
</script>

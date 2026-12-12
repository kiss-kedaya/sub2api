<template>
  <div>
    <SettingRow
      :label="t('admin.accounts.tempUnschedulable.title')"
      :hint="t('admin.accounts.tempUnschedulable.hint')"
      :on="enabled"
      :summary="enabled ? rules.map((rule) => rule.error_code).filter(Boolean).join(', ') : ''"
    >
      <template #control>
        <Toggle v-model="enabled" />
      </template>
    </SettingRow>

    <div v-if="enabled" class="space-y-3 pb-3 ps-4">
      <UAlert
        color="neutral"
        variant="subtle"
        icon="i-lucide-info"
        :description="t('admin.accounts.tempUnschedulable.notice')"
      />

      <div class="flex flex-wrap gap-2">
        <UButton
          v-for="preset in presets"
          :key="preset.label"
          color="neutral"
          variant="soft"
          size="xs"
          type="button"
          @click="emit('add-rule', preset.rule)"
        >
          + {{ preset.label }}
        </UButton>
      </div>

      <div v-if="rules.length > 0" class="space-y-3">
        <div
          v-for="(rule, index) in rules"
          :key="getRuleKey(rule)"
          :class="ruleCardClass"
        >
          <div class="mb-2 flex items-center justify-between">
            <span class="text-xs font-medium text-muted">
              {{ t('admin.accounts.tempUnschedulable.ruleIndex', { index: index + 1 }) }}
            </span>
            <div class="flex items-center gap-2">
              <UButton
                color="neutral"
                variant="ghost"
                square
                size="xs"
                icon="i-lucide-chevron-up"
                type="button"
                :disabled="index === 0"
                @click="emit('move-rule', index, -1)"
              />
              <UButton
                color="neutral"
                variant="ghost"
                square
                size="xs"
                icon="i-lucide-chevron-down"
                type="button"
                :disabled="index === rules.length - 1"
                @click="emit('move-rule', index, 1)"
              />
              <UButton
                color="error"
                variant="ghost"
                square
                size="xs"
                icon="i-lucide-x"
                :aria-label="t('admin.accounts.formActions.remove')"
                type="button"
                @click="emit('remove-rule', index)"
              />
            </div>
          </div>

          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <UFormField :label="t('admin.accounts.tempUnschedulable.errorCode')">
              <UInput
                v-model.number="rule.error_code"
                type="number"
                min="100"
                max="599"
                :placeholder="t('admin.accounts.tempUnschedulable.errorCodePlaceholder')"
                class="w-full"
              />
            </UFormField>
            <UFormField :label="t('admin.accounts.tempUnschedulable.durationMinutes')">
              <UInput
                v-model.number="rule.duration_minutes"
                type="number"
                min="1"
                :placeholder="t('admin.accounts.tempUnschedulable.durationPlaceholder')"
                class="w-full"
              />
            </UFormField>
            <HintFormField
              class="sm:col-span-2"
              :label="t('admin.accounts.tempUnschedulable.keywords')"
              :hint="t('admin.accounts.tempUnschedulable.keywordsHint')"
            >
              <UInput
                v-model="rule.keywords"
                type="text"
                :placeholder="t('admin.accounts.tempUnschedulable.keywordsPlaceholder')"
                class="w-full"
              />
            </HintFormField>
            <UFormField
              class="sm:col-span-2"
              :label="t('admin.accounts.tempUnschedulable.description')"
            >
              <UInput
                v-model="rule.description"
                type="text"
                :placeholder="t('admin.accounts.tempUnschedulable.descriptionPlaceholder')"
                class="w-full"
              />
            </UFormField>
          </div>
        </div>
      </div>

      <UButton
        color="neutral"
        variant="soft"
        block
        icon="i-lucide-plus"
        type="button"
        @click="emit('add-rule')"
      >{{ t('admin.accounts.tempUnschedulable.addRule') }}</UButton>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import type { TempUnschedRuleForm } from './useAccountFormPayload'

withDefaults(
  defineProps<{
    rules: TempUnschedRuleForm[]
    presets: Array<{ label: string; rule: TempUnschedRuleForm }>
    getRuleKey: (rule: TempUnschedRuleForm) => string
    ruleCardClass?: string
  }>(),
  {
    ruleCardClass: 'rounded-lg bg-elevated p-3'
  }
)

const enabled = defineModel<boolean>('enabled', { required: true })

const emit = defineEmits<{
  'add-rule': [preset?: TempUnschedRuleForm]
  'move-rule': [index: number, direction: number]
  'remove-rule': [index: number]
}>()

const { t } = useI18n()
</script>

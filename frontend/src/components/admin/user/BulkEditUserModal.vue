<template>
  <BaseDialog
    :show="show"
    :title="t('admin.users.bulkLimits.title')"
    width="normal"
    @close="emit('close')"
  >
    <UForm id="bulk-edit-user-limits-form" :state="{}" class="space-y-4" @submit="handleSubmit">
      <p class="text-sm text-muted">
        {{ t('admin.users.bulkLimits.selectedCount', { count: selectedIds.length }) }}
      </p>

      <div class="space-y-2">
        <div class="flex items-center justify-between gap-4">
          <label for="bulk-concurrency" class="text-sm font-medium text-default">{{ t('admin.users.columns.concurrency') }}</label>
          <Toggle v-model="enableConcurrency" :aria-label="t('admin.users.bulkLimits.enableConcurrency')" data-test="enable-concurrency" />
        </div>
        <UInput
          v-if="enableConcurrency"
          id="bulk-concurrency"
          :model-value="String(concurrencyValue)"
          @update:model-value="(value: string | number | undefined) => (concurrencyValue = String(value ?? ''))"
          type="number"
          min="0"
          step="1"
          class="w-full"
          data-test="concurrency-input"
        />
      </div>

      <USeparator />

      <div class="space-y-2">
        <div class="flex items-center justify-between gap-4">
          <label for="bulk-rpm-limit" class="text-sm font-medium text-default">{{ t('admin.users.form.rpmLimit') }}</label>
          <Toggle v-model="enableRPMLimit" :aria-label="t('admin.users.bulkLimits.enableRPMLimit')" data-test="enable-rpm-limit" />
        </div>
        <template v-if="enableRPMLimit">
          <UInput
            id="bulk-rpm-limit"
            :model-value="String(rpmLimitValue)"
            @update:model-value="(value: string | number | undefined) => (rpmLimitValue = String(value ?? ''))"
            type="number"
            min="0"
            step="1"
            class="w-full"
            data-test="rpm-limit-input"
          />
          <p v-if="parsedRPMLimit === 0" class="text-xs text-muted">{{ t('admin.users.bulkLimits.unlimited') }}</p>
        </template>
      </div>

      <p v-if="hasInvalidValue" class="text-sm text-error">{{ t('admin.users.bulkLimits.nonNegativeInteger') }}</p>
      <p v-if="selectionTooLarge" class="text-sm text-error">{{ t('admin.users.bulkLimits.selectionLimit', { max: MAX_BATCH_USER_IDS }) }}</p>
    </UForm>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="emit('close')" />
        <UButton
          type="submit"
          form="bulk-edit-user-limits-form"
          :disabled="!canSubmit"
          data-test="submit"
          :label="submitting ? t('admin.users.bulkLimits.applying') : t('admin.users.bulkLimits.apply')"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { BatchUpdateUserLimitsRequest } from '@/api/admin/users'
import { useAppStore } from '@/stores/app'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Toggle from '@/components/common/Toggle.vue'
import { confirm } from '@/composables/useConfirmation'

const props = defineProps<{
  show: boolean
  selectedIds: number[]
}>()

const emit = defineEmits<{
  close: []
  success: [affected: number]
}>()

const { t } = useI18n()
const appStore = useAppStore()
const enableConcurrency = ref(false)
const enableRPMLimit = ref(false)
const concurrencyValue = ref<string | number>('')
const rpmLimitValue = ref<string | number>('')
const submitting = ref(false)
const MAX_BATCH_USER_IDS = 500

const parseLimit = (value: string | number): number | null | undefined => {
  const trimmed = String(value).trim()
  if (!trimmed) return undefined
  const parsed = Number(trimmed)
  if (!Number.isInteger(parsed) || parsed < 0) return null
  return parsed
}

const parsedConcurrency = computed(() =>
  enableConcurrency.value ? parseLimit(concurrencyValue.value) : undefined
)
const parsedRPMLimit = computed(() =>
  enableRPMLimit.value ? parseLimit(rpmLimitValue.value) : undefined
)
const hasInvalidValue = computed(() =>
  parsedConcurrency.value === null || parsedRPMLimit.value === null
)
const hasUpdate = computed(() =>
  (parsedConcurrency.value !== undefined && parsedConcurrency.value !== null)
  || (parsedRPMLimit.value !== undefined && parsedRPMLimit.value !== null)
)
const selectionTooLarge = computed(() => props.selectedIds.length > MAX_BATCH_USER_IDS)
const canSubmit = computed(() =>
  props.selectedIds.length > 0
  && !selectionTooLarge.value
  && hasUpdate.value
  && !hasInvalidValue.value
  && !submitting.value
)

const reset = () => {
  enableConcurrency.value = false
  enableRPMLimit.value = false
  concurrencyValue.value = ''
  rpmLimitValue.value = ''
  submitting.value = false
}

watch(
  () => props.show,
  (show) => {
    if (show) reset()
  },
  { immediate: true }
)

const handleSubmit = async () => {
  if (!canSubmit.value) return

  const request: BatchUpdateUserLimitsRequest = {
    user_ids: [...props.selectedIds],
    all: false
  }
  const fields: string[] = []
  if (parsedConcurrency.value !== undefined && parsedConcurrency.value !== null) {
    request.concurrency = parsedConcurrency.value
    fields.push(
      t('admin.users.bulkLimits.concurrencyValue', { value: parsedConcurrency.value })
    )
  }
  if (parsedRPMLimit.value !== undefined && parsedRPMLimit.value !== null) {
    request.rpm_limit = parsedRPMLimit.value
    fields.push(
      parsedRPMLimit.value === 0
        ? t('admin.users.bulkLimits.rpmUnlimitedValue')
        : t('admin.users.bulkLimits.rpmValue', { value: parsedRPMLimit.value })
    )
  }

  const confirmed = await confirm(
    t('admin.users.bulkLimits.confirm', {
      count: props.selectedIds.length,
      fields: fields.join(', ')
    })
  )
  if (!confirmed) return

  submitting.value = true
  try {
    const result = await adminAPI.users.batchUpdateLimits(request)
    appStore.showSuccess(
      t('admin.users.bulkLimits.success', { count: result.affected })
    )
    emit('success', result.affected)
    emit('close')
  } catch (error: any) {
    appStore.showError(
      error.response?.data?.message
      || error.response?.data?.detail
      || t('admin.users.bulkLimits.failed')
    )
  } finally {
    submitting.value = false
  }
}
</script>

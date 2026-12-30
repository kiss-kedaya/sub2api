<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.users.disableKeyButton')"
    width="normal"
    @close="handleCancel"
  >
    <div v-if="apiKey" class="space-y-4" data-testid="subsite-disable-key-dialog">
      <div class="rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5 text-sm">
        <p class="font-medium text-highlighted">{{ apiKey.name }}</p>
        <code class="mt-0.5 block truncate font-mono text-xs text-muted">
          {{ apiKey.key_masked || apiKey.key_prefix }}
        </code>
      </div>

      <p class="text-sm text-default">
        {{ t('subsiteAdmin.users.disableKeyConfirm', { masked: apiKey.key_masked || apiKey.key_prefix }) }}
      </p>

      <UFormField
        :label="t('subsiteAdmin.users.disableKeyReasonLabel')"
        :help="t('subsiteAdmin.users.disableKeyReasonHint')"
      >
        <UTextarea
          v-model="reason"
          :rows="3"
          maxlength="200"
          class="w-full"
          :placeholder="t('subsiteAdmin.users.disableKeyReasonPlaceholder')"
          data-testid="disable-key-reason-input"
        />
        <div class="mt-1 flex justify-end text-[11px] tabular-nums text-muted">
          {{ reasonCharCount }} / 200
        </div>
      </UFormField>
    </div>

    <template #footer>
      <div class="flex items-center justify-end gap-2">
        <UButton
          type="button"
          color="neutral"
          variant="subtle"
          :disabled="submitting"
          :label="t('common.cancel')"
          data-testid="confirm-no"
          @click="handleCancel"
        />
        <UButton
          type="button"
          color="error"
          :loading="submitting"
          :disabled="submitting || reasonCharCount > 200"
          :label="t('subsiteAdmin.users.disableKeyButton')"
          data-testid="confirm-yes"
          @click="handleConfirm"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { SubsiteDownstreamUserApiKey } from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    show: boolean
    apiKey: SubsiteDownstreamUserApiKey | null
    submitting?: boolean
  }>(),
  {
    submitting: false,
  },
)

const emit = defineEmits<{
  (e: 'cancel'): void
  (e: 'confirm', reason: string): void
}>()

const { t } = useI18n()
const reason = ref('')

const reasonCharCount = computed(() => Array.from(reason.value.trim()).length)

watch(
  [() => props.show, () => props.apiKey?.id ?? null],
  ([open]) => {
    if (open) {
      reason.value = ''
    }
  },
)

function handleCancel() {
  if (props.submitting) return
  emit('cancel')
}

function handleConfirm() {
  if (props.submitting || reasonCharCount.value > 200) return
  emit('confirm', reason.value.trim())
}
</script>

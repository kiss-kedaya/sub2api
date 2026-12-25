<template>
  <!-- Bulk Rotate 身份校验：批量轮换会下发每把 Key 的新明文，与创建同级，
       必须先完成三选一校验；一个可用因子都没有时直接跳过本步。 -->
  <BaseDialog
    :show="showBatchRotateVerifyDialog"
    :title="t('keys.batchRotate.verifyTitle')"
    :description="t('keys.batchRotate.verifyHint', { count: selectedKeyCount })"
    @close="emit('cancel-batch-verify')"
  >
    <div class="space-y-3" data-test="batch-rotate-verification">
      <div
        v-if="batchRotateFactorsLoading"
        class="rounded-lg bg-muted p-3 text-xs text-muted ring ring-inset ring-default"
        data-test="batch-rotate-factors-loading"
      >
        {{ t('keys.reveal.factorsLoading') }}
      </div>
      <KeyFactorVerification
        v-else
        ref="batchRotateVerificationRef"
        :factors="batchRotateFactors"
        mode="create"
        hide-description
        :loading="batchRotateRunning"
      />
    </div>
    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton
          color="neutral"
          variant="outline"
          size="lg"
          :disabled="batchRotateRunning"
          data-test="batch-rotate-verify-cancel"
          @click="emit('cancel-batch-verify')"
        >
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          color="primary"
          size="lg"
          :loading="batchRotateRunning"
          :disabled="batchRotateRunning || batchRotateFactorsLoading"
          data-test="batch-rotate-verify-submit"
          @click="emit('confirm-batch-verify')"
        >
          {{ t('keys.batchRotate.confirmAction') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <!-- 单条轮换身份校验：轮换会下发新明文，与创建同级必须先完成三选一校验。 -->
  <BaseDialog
    :show="showRotateVerifyDialog"
    :title="t('keys.rotateVerify.title')"
    :description="t('keys.rotateVerify.hint', { name: rotateVerifyTarget?.name ?? '' })"
    @close="emit('cancel-rotate-verify')"
  >
    <div class="space-y-3" data-test="rotate-verification">
      <div
        v-if="rotateVerifyLoading"
        class="rounded-lg bg-muted p-3 text-xs text-muted ring ring-inset ring-default"
        data-test="rotate-factors-loading"
      >
        {{ t('keys.reveal.factorsLoading') }}
      </div>
      <KeyFactorVerification
        v-else
        ref="rotateVerificationRef"
        :factors="verificationFactors"
        mode="create"
        hide-description
      />
    </div>
    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="outline" size="lg" @click="emit('cancel-rotate-verify')">
          {{ t('common.cancel') }}
        </UButton>
        <UButton
          color="primary"
          size="lg"
          :disabled="rotateVerifyLoading"
          data-test="rotate-verify-submit"
          @click="emit('confirm-rotate-verify')"
        >
          {{ t('keys.rotateVerify.confirm') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>

  <!-- Bulk Rotate result: 逐条状态 + 一键全部复制 + 逐条重新封存。 -->
  <BaseDialog
    :show="showBatchRotateResult"
    :title="t('keys.batchRotate.resultTitle')"
    width="wide"
    @close="emit('close-batch-result')"
  >
    <div v-if="batchRotateResult" class="space-y-4" data-test="batch-rotate-result">
      <div class="flex flex-wrap items-center gap-2 text-sm">
        <span class="font-medium">{{ t('keys.batchRotate.summary', {
          succeeded: batchRotateResult.succeeded_count,
          failed: batchRotateResult.failed_count,
        }) }}</span>
        <UButton
          v-if="batchRotateOkItems.length > 0"
          color="primary"
          size="xs"
          :icon="batchRotateCopiedAll ? 'i-kubai-check' : 'i-kubai-copy'"
          :label="batchRotateCopiedAll ? t('common.copied') : t('keys.batchRotate.copyAll')"
          data-test="batch-rotate-copy-all"
          @click="emit('copy-all-rotated')"
        />
      </div>

      <div class="max-h-72 space-y-2 overflow-y-auto">
        <div
          v-for="item in batchRotateResult.results"
          :key="item.id"
          class="rounded-lg border border-default p-2.5 text-sm"
          :data-test="`batch-rotate-result-${item.id}`"
        >
          <div class="flex items-center justify-between gap-2">
            <span class="font-medium">{{ batchRotateNames[item.id] ?? `#${item.id}` }}</span>
            <span
              :class="['text-xs font-semibold', item.status === 'ok' ? 'text-success' : 'text-error']"
            >
              {{ item.status === 'ok' ? t('keys.batchRotate.itemOk') : t('keys.batchRotate.itemFailed') }}
            </span>
          </div>
          <code
            v-if="item.status === 'ok' && item.key"
            class="mt-1 block w-full truncate select-all rounded bg-elevated px-2 py-1 font-mono text-xs text-highlighted"
            data-test="batch-rotate-plaintext"
          >{{ item.key }}</code>
          <p v-else class="mt-1 text-xs text-muted">{{ item.error_code || t('keys.batchRotate.failed') }}</p>
          <p
            v-if="batchRotateSealStatus[item.id]"
            class="mt-1 text-xs"
            :class="batchRotateSealStatus[item.id] === 'sealed' ? 'text-success' : 'text-error'"
            data-test="batch-rotate-seal-status"
          >
            {{ batchRotateSealStatus[item.id] === 'sealed' ? t('keys.batchRotate.itemSealed') : t('keys.batchRotate.itemSealFailed') }}
          </p>
        </div>
      </div>

      <!-- 轮换删除了旧密文：原本用登录密码封存过的 Key 可以在这里逐条重新封存。 -->
      <div
        v-if="canSealKeys && batchRotateSealTargets.length > 0 && batchRotateOkItems.length > 0"
        class="space-y-2 rounded-lg border border-default p-3"
        data-test="batch-rotate-seal"
      >
        <div class="flex items-center gap-1">
          <UCheckbox
            :model-value="batchRotateSealEnabled"
            :disabled="batchRotateSealing"
            :label="t('keys.batchRotate.sealOptIn')"
            data-test="batch-rotate-seal-checkbox"
            @update:model-value="emit('update:batchRotateSealEnabled', Boolean($event))"
          />
          <HelpTooltip
            trigger="auto"
            side="bottom"
            :content="t('keys.batchRotate.sealHint')"
            :aria-label="t('keys.batchRotate.sealOptIn')"
          />
        </div>
        <form
          v-if="batchRotateSealEnabled"
          autocomplete="off"
          class="space-y-1.5 pl-6"
          data-test="batch-rotate-seal-form"
          @submit.prevent="emit('reseal-rotated')"
        >
          <input
            type="text"
            name="username"
            autocomplete="username"
            :value="userEmail"
            readonly
            tabindex="-1"
            aria-hidden="true"
            class="sr-only"
            data-test="batch-rotate-seal-username"
          />
          <label for="batch-rotate-seal-password" class="block text-xs font-medium text-default">
            {{ t('keys.seal.passwordLabel') }}
          </label>
          <UInput
            id="batch-rotate-seal-password"
            :model-value="batchRotateSealPassword"
            type="password"
            name="batch-rotate-seal-passphrase"
            autocomplete="current-password"
            data-lpignore="true"
            data-1p-ignore="true"
            data-bwignore="true"
            :disabled="batchRotateSealing"
            class="w-full"
            data-test="batch-rotate-seal-password"
            @update:model-value="emit('update:batchRotateSealPassword', String($event ?? ''))"
          />
          <div class="flex flex-wrap items-center gap-2">
            <UButton
              type="button"
              color="neutral"
              variant="soft"
              size="xs"
              :loading="batchRotateSealing"
              :disabled="batchRotateSealing"
              :label="t('keys.batchRotate.sealAction', { count: batchRotateSealableIds.length })"
              data-test="batch-rotate-seal-submit"
              @click="emit('reseal-rotated')"
            />
            <span
              v-if="batchRotateSealStatus && Object.keys(batchRotateSealStatus).length > 0"
              class="text-xs text-muted"
              data-test="batch-rotate-seal-summary"
            >
              {{ t('keys.batchRotate.sealSummary', {
                sealed: batchRotateSealSummary.sealed,
                failed: batchRotateSealSummary.failed,
              }) }}
            </span>
          </div>
        </form>
        <p v-if="batchRotateSealError" class="text-xs text-error" role="alert" data-test="batch-rotate-seal-error">
          {{ batchRotateSealError }}
        </p>
      </div>

      <div class="flex justify-end">
        <UButton color="primary" :label="t('keys.secretDialog.done')" data-test="batch-rotate-done" @click="emit('close-batch-result')" />
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import KeyFactorVerification from '@/components/keys/KeyFactorVerification.vue'
import type { BatchRotateKeyItem, BatchRotateKeysResult } from '@/api/keys'
import type { ApiKey, ApiKeyVerificationFactors, ApiKeyVerificationPayload } from '@/types'

defineProps<{
  selectedKeyCount: number
  showBatchRotateVerifyDialog: boolean
  batchRotateFactorsLoading: boolean
  batchRotateFactors: ApiKeyVerificationFactors | null
  batchRotateRunning: boolean
  showRotateVerifyDialog: boolean
  rotateVerifyTarget: ApiKey | null
  rotateVerifyLoading: boolean
  verificationFactors: ApiKeyVerificationFactors | null
  showBatchRotateResult: boolean
  batchRotateResult: BatchRotateKeysResult | null
  batchRotateOkItems: BatchRotateKeyItem[]
  batchRotateCopiedAll: boolean
  batchRotateNames: Record<number, string>
  batchRotateSealStatus: Record<number, 'sealed' | 'failed' | 'skipped'>
  canSealKeys: boolean
  batchRotateSealTargets: number[]
  batchRotateSealEnabled: boolean
  batchRotateSealing: boolean
  batchRotateSealPassword: string
  batchRotateSealableIds: number[]
  batchRotateSealSummary: { sealed: number; failed: number }
  batchRotateSealError: string
  userEmail: string
}>()

const emit = defineEmits<{
  (e: 'cancel-batch-verify'): void
  (e: 'confirm-batch-verify'): void
  (e: 'cancel-rotate-verify'): void
  (e: 'confirm-rotate-verify'): void
  (e: 'close-batch-result'): void
  (e: 'copy-all-rotated'): void
  (e: 'update:batchRotateSealEnabled', value: boolean): void
  (e: 'update:batchRotateSealPassword', value: string): void
  (e: 'reseal-rotated'): void
}>()

const { t } = useI18n()

const batchRotateVerificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)
const rotateVerificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)

defineExpose({
  buildBatchRotateVerification: (): ApiKeyVerificationPayload | null =>
    batchRotateVerificationRef.value?.buildVerification() ?? null,
  buildRotateVerification: (): ApiKeyVerificationPayload | null =>
    rotateVerificationRef.value?.buildVerification() ?? null,
})
</script>

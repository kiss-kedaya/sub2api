<template>
  <BaseDialog
    :show="show"
    :title="
      plaintext
        ? t('keys.reveal.revealedTitle')
        : pendingOldPasswordSeal
          ? t('keys.reveal.oldPasswordTitle')
          : t('keys.reveal.title')
    "
    :description="
      plaintext
        ? t('keys.reveal.revealedDescription')
        : pendingOldPasswordSeal
          ? t('keys.reveal.oldPasswordDescription')
          : t('keys.reveal.description')
    "
    width="normal"
    @close="close"
  >
    <form
      id="api-key-reveal-form"
      class="space-y-4"
      data-test="api-key-reveal-dialog"
      @submit.prevent="submit"
    >
      <div
        class="flex min-w-0 items-center justify-between gap-2.5 rounded-xl bg-muted/50 px-3 py-2 ring-1 ring-inset ring-default/70"
        data-test="api-key-reveal-identity"
      >
        <div class="flex min-w-0 items-center gap-2 text-sm">
          <UIcon name="i-lucide-key-round" class="size-4 shrink-0 text-dimmed" aria-hidden="true" />
          <span class="truncate font-medium text-highlighted">{{ apiKey?.name || '-' }}</span>
        </div>
        <UBadge
          v-if="plaintext"
          color="success"
          variant="subtle"
          size="xs"
          icon="i-lucide-lock-open"
          class="shrink-0"
          data-test="api-key-reveal-unlocked-badge"
        >
          {{ t('keys.reveal.unlockedBadge') }}
        </UBadge>
        <span
          v-else-if="apiKey?.key_masked"
          class="shrink-0 rounded-md bg-default px-2 py-0.5 font-mono text-[11px] text-muted ring-1 ring-inset ring-default/70"
        >
          {{ apiKey.key_masked }}
        </span>
      </div>

      <Transition name="reveal-pane" mode="out-in">
        <!-- 身份校验与创建时同一套组件：只渲染账号实际可用的因子，
             并用密文元数据里的 seal_auth_factor 预选创建时使用的方式。 -->
        <div v-if="!plaintext && !pendingOldPasswordSeal" key="verify" class="space-y-3">
          <div
            v-if="factorsLoading"
            class="rounded-xl bg-muted/60 p-3 text-xs text-muted ring-1 ring-inset ring-default"
            data-test="api-key-reveal-factors-loading"
          >
            {{ t('keys.reveal.factorsLoading') }}
          </div>
          <template v-else>
            <KeyFactorVerification
              ref="verificationRef"
              :factors="factors"
              mode="reveal"
              :preferred-factor="preferredFactor"
              :loading="loading"
            />
            <p
              v-if="factorUnavailable"
              class="rounded-xl border border-warning/30 bg-warning/10 p-3 text-xs leading-5 text-warning"
              data-test="api-key-reveal-factor-unavailable"
            >
              {{ t('keys.reveal.factorUnavailable', { factor: factorLabel(apiKey?.seal_auth_factor || '') }) }}
            </p>
          </template>

          <p
            v-if="error"
            class="flex items-start gap-1.5 text-xs leading-5 text-error"
            role="alert"
            data-test="api-key-reveal-error"
          >
            <UIcon name="i-lucide-circle-alert" class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ error }}</span>
          </p>
        </div>

        <div
          v-else-if="!plaintext && pendingOldPasswordSeal"
          key="old-password"
          class="space-y-3"
          data-test="api-key-reveal-old-password-panel"
        >
          <UAlert
            color="warning"
            variant="subtle"
            icon="i-lucide-key-round"
            :description="t('keys.reveal.oldPasswordNotice')"
          />

          <div class="space-y-1.5">
            <label for="api-key-reveal-old-password" class="block text-sm font-medium text-default">
              {{ t('keys.reveal.oldPasswordLabel') }}
            </label>
            <UInput
              id="api-key-reveal-old-password"
              v-model="oldPasswordInput"
              type="password"
              name="old-password"
              autocomplete="off"
              size="lg"
              :ui="{ base: 'py-[11px]' }"
              :disabled="oldPasswordDecrypting"
              class="w-full"
              :placeholder="t('keys.reveal.oldPasswordPlaceholder')"
              data-test="api-key-reveal-old-password-input"
            />
            <p class="text-xs text-muted">{{ t('keys.reveal.oldPasswordHint') }}</p>
          </div>

          <p
            v-if="oldPasswordError"
            class="flex items-start gap-1.5 text-xs leading-5 text-error"
            role="alert"
            data-test="api-key-reveal-old-password-error"
          >
            <UIcon name="i-lucide-circle-alert" class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ oldPasswordError }}</span>
          </p>
        </div>

        <div v-else key="revealed" class="space-y-3">
          <div
            class="overflow-hidden rounded-xl border border-default bg-elevated/70 shadow-xs"
            data-test="api-key-reveal-card"
          >
            <div class="flex items-center justify-between gap-2 border-b border-default/70 bg-muted/50 px-3.5 py-2">
              <div class="flex min-w-0 items-center gap-2">
                <span class="font-mono text-[11px] font-semibold uppercase tracking-wider text-muted">
                  {{ t('keys.reveal.secretLabel') }}
                </span>
                <span
                  v-if="copied"
                  class="inline-flex items-center gap-1 truncate text-[11px] font-medium text-success"
                >
                  <UIcon name="i-lucide-check" class="size-3 shrink-0" aria-hidden="true" />
                  {{ t('keys.reveal.autoCopiedHint') }}
                </span>
              </div>
              <UButton
                type="button"
                :color="copied ? 'success' : 'neutral'"
                variant="soft"
                size="xs"
                :icon="copied ? 'i-lucide-check' : 'i-lucide-copy'"
                :label="copied ? t('keys.reveal.copied') : t('keys.reveal.copy')"
                class="shrink-0 transition-transform duration-150 active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100"
                data-test="api-key-reveal-copy"
                @click="copyRevealed"
              />
            </div>
            <div class="min-w-0 px-3.5 py-2.5">
              <code
                class="block w-full truncate select-all font-mono text-[13px] leading-6 tracking-[0.01em] text-highlighted"
                data-test="api-key-reveal-value"
              >{{ plaintext }}</code>
            </div>
          </div>

          <p
            class="flex items-start gap-2 rounded-xl bg-muted/50 px-3 py-2 text-xs leading-5 text-muted ring-1 ring-inset ring-default/70"
            data-test="api-key-reveal-only-this-time"
          >
            <UIcon name="i-lucide-shield-check" class="mt-0.5 size-3.5 shrink-0 text-primary" aria-hidden="true" />
            <span>{{ t('keys.reveal.onlyThisTime') }}</span>
          </p>

          <p
            v-if="resealState !== 'idle'"
            class="flex items-start gap-2 rounded-xl px-3 py-2 text-xs leading-5 ring-1 ring-inset"
            :class="
              resealState === 'saved'
                ? 'bg-success/10 text-success ring-success/25'
                : resealState === 'failed'
                  ? 'bg-warning/10 text-warning ring-warning/25'
                  : 'bg-muted/50 text-muted ring-default/70'
            "
            role="status"
            data-test="api-key-reveal-reseal-status"
          >
            <UIcon
              :name="
                resealState === 'saved'
                  ? 'i-lucide-circle-check'
                  : resealState === 'failed'
                    ? 'i-lucide-triangle-alert'
                    : 'i-lucide-loader-circle'
              "
              class="mt-0.5 size-3.5 shrink-0"
              :class="resealState === 'saving' ? 'animate-spin' : ''"
              aria-hidden="true"
            />
            <span>
              {{
                resealState === 'saved'
                  ? t('keys.reveal.resealSaved')
                  : resealState === 'failed'
                    ? t('keys.reveal.resealFailed')
                    : t('keys.reveal.resealSaving')
              }}
            </span>
          </p>
        </div>
      </Transition>
    </form>

    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div v-if="plaintext" class="flex flex-wrap items-center gap-1" data-test="api-key-reveal-actions">
          <UButton
            v-if="!hideCcsImport"
            type="button"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-lucide-upload"
            :label="t('keys.secretDialog.importCcs')"
            class="transition-transform duration-150 active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100"
            data-test="api-key-reveal-import-ccs"
            @click="emit('import-ccs', plaintext)"
          />
          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-lucide-square-terminal"
            :label="t('keys.secretDialog.use')"
            class="transition-transform duration-150 active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100"
            data-test="api-key-reveal-use"
            @click="emit('use', plaintext)"
          />
        </div>
        <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
          <UButton
            v-if="!plaintext"
            type="button"
            color="neutral"
            variant="soft"
            :label="t('keys.reveal.cancel')"
            data-test="api-key-reveal-cancel"
            @click="close"
          />
          <UButton
            v-if="notFound"
            type="button"
            color="primary"
            :ui="quietPrimaryUi"
            icon="i-lucide-refresh-cw"
            :label="t('keys.reveal.rotate')"
            data-test="api-key-reveal-rotate"
            @click="emit('rotate')"
          />
          <UButton
            v-else-if="!plaintext && pendingOldPasswordSeal"
            type="submit"
            form="api-key-reveal-form"
            color="primary"
            :ui="quietPrimaryUi"
            :loading="oldPasswordDecrypting"
            :disabled="oldPasswordDecrypting || !oldPasswordInput"
            :label="t('keys.reveal.oldPasswordSubmit')"
            data-test="api-key-reveal-old-password-submit"
          />
          <UButton
            v-else-if="!plaintext"
            type="submit"
            form="api-key-reveal-form"
            color="primary"
            :ui="quietPrimaryUi"
            :loading="loading"
            :disabled="loading || factorsLoading || !hasAvailableFactor"
            :label="t('keys.reveal.submit')"
            data-test="api-key-reveal-submit"
          />
          <UButton
            v-else
            type="button"
            color="primary"
            :ui="quietPrimaryUi"
            icon="i-lucide-check"
            :label="t('keys.reveal.done')"
            data-test="api-key-reveal-done"
            @click="close"
          />
        </div>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiKey, ApiKeySecretSeal, ApiKeyVerificationFactors, ApiKeyVerificationMethod } from '@/types'
import BaseDialog from '@/components/common/BaseDialog.vue'
import KeyFactorVerification from './KeyFactorVerification.vue'
import { quietPrimaryUi } from './quietUi'
import { useClipboard } from '@/composables/useClipboard'
import { keysAPI } from '@/api'
import {
  ApiKeySealDecryptError,
  ApiKeySealFormatError,
  ApiKeySealUnsupportedError,
  openApiKeySeal,
  sealApiKey,
} from '@/utils/apikeySeal'
import { extractApiErrorMessage } from '@/utils/apiError'

const COPIED_RESET_MS = 2000

const props = withDefaults(
  defineProps<{
    show: boolean
    apiKey?: ApiKey | null
    hideCcsImport?: boolean
  }>(),
  { apiKey: null, hideCcsImport: false },
)

const emit = defineEmits<{
  close: []
  rotate: []
  revealed: [secret: string]
  use: [secret: string]
  'import-ccs': [secret: string]
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const verificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)
const factors = ref<ApiKeyVerificationFactors | null>(null)
const factorsLoading = ref(false)
const plaintext = ref('')
const loading = ref(false)
const error = ref('')
const notFound = ref(false)
const copied = ref(false)
const pendingOldPasswordSeal = ref<ApiKeySecretSeal | null>(null)
const oldPasswordInput = ref('')
const oldPasswordError = ref('')
const oldPasswordDecrypting = ref(false)
const resealState = ref<'idle' | 'saving' | 'saved' | 'failed'>('idle')
let verifiedCurrentPassword = ''
let pendingSealKeyId: number | null = null
let pendingSealAuthFactor = ''
let copiedTimer: ReturnType<typeof setTimeout> | null = null
let revealGeneration = 0

const clearPendingOldPasswordState = () => {
  pendingOldPasswordSeal.value = null
  oldPasswordInput.value = ''
  oldPasswordError.value = ''
  oldPasswordDecrypting.value = false
  verifiedCurrentPassword = ''
  pendingSealKeyId = null
  pendingSealAuthFactor = ''
}

const clearCopiedTimer = () => {
  if (copiedTimer) {
    clearTimeout(copiedTimer)
    copiedTimer = null
  }
}

const markCopiedBriefly = () => {
  copied.value = true
  clearCopiedTimer()
  copiedTimer = setTimeout(() => {
    copied.value = false
    copiedTimer = null
  }, COPIED_RESET_MS)
}

const METHOD_LABEL_KEYS: Record<ApiKeyVerificationMethod, string> = {
  password: 'keys.factor.methodPassword',
  totp: 'keys.factor.methodTotp',
  passkey: 'keys.factor.methodPasskey',
}

const factorLabel = (method: string): string => {
  const key = METHOD_LABEL_KEYS[method as ApiKeyVerificationMethod]
  return key ? t(key) : method || '-'
}

/** 创建时授权因子优先；旧密文（无记录）用推荐因子。 */
const preferredFactor = computed(() => props.apiKey?.seal_auth_factor || factors.value?.preferred || '')

const hasAvailableFactor = computed(() => (factors.value?.available_methods.length ?? 0) > 0)

/**
 * 创建时用的因子现在不可用（例如 Passkey 被解绑）：提示具体原因，
 * 不允许换别的因子绕过——服务端也会按同一因子拒绝。
 */
const factorUnavailable = computed(() => {
  const sealed = props.apiKey?.seal_auth_factor
  if (!sealed || !factors.value) return false
  return !factors.value.available_methods.includes(sealed as ApiKeyVerificationMethod)
})

const reset = () => {
  revealGeneration += 1
  clearCopiedTimer()
  clearPendingOldPasswordState()
  resealState.value = 'idle'
  factors.value = null
  factorsLoading.value = false
  plaintext.value = ''
  loading.value = false
  error.value = ''
  notFound.value = false
  copied.value = false
}

const loadFactors = async () => {
  const loadGen = revealGeneration
  factorsLoading.value = true
  try {
    const res = await keysAPI.getVerificationFactors()
    if (!props.show || loadGen !== revealGeneration) return
    factors.value = res
  } catch (err) {
    if (!props.show || loadGen !== revealGeneration) return
    error.value = extractApiErrorMessage(err, t('keys.reveal.failed'))
  } finally {
    if (loadGen === revealGeneration) {
      factorsLoading.value = false
    }
  }
}

const open = () => {
  reset()
  void loadFactors()
}

watch(
  () => props.show,
  (show) => {
    if (show) open()
    else reset()
  },
  { immediate: true },
)

watch(
  () => props.apiKey?.id,
  (nextId, prevId) => {
    if (nextId !== prevId && props.show) {
      open()
    }
  },
)

onUnmounted(() => {
  revealGeneration += 1
  clearCopiedTimer()
  clearPendingOldPasswordState()
})

const close = () => {
  reset()
  emit('close')
}

const reasonOf = (error: unknown): string =>
  error && typeof error === 'object'
    ? String((error as Record<string, unknown>).reason ?? '')
    : ''

const resealWithCurrentPassword = async (
  keyId: number,
  secret: string,
  currentPassword: string,
  authFactor: string,
  resealGen: number,
) => {
  const isStale = () =>
    !props.show || props.apiKey?.id !== keyId || resealGen !== revealGeneration
  if (isStale()) return
  resealState.value = 'saving'
  try {
    const resealed = await sealApiKey(secret, currentPassword)
    if (isStale()) return
    await keysAPI.putSecretSeal(keyId, resealed, {
      password: currentPassword,
      authFactor: authFactor || 'password',
    })
    if (isStale()) return
    resealState.value = 'saved'
  } catch {
    if (isStale()) return
    resealState.value = 'failed'
  }
}

const submitOldPassword = async () => {
  const seal = pendingOldPasswordSeal.value
  if (!seal || oldPasswordDecrypting.value) return
  if (!oldPasswordInput.value) {
    oldPasswordError.value = t('keys.reveal.oldPasswordRequired')
    return
  }

  const targetKeyId = pendingSealKeyId
  const currentPassword = verifiedCurrentPassword
  const authFactor = pendingSealAuthFactor
  const oldPassword = oldPasswordInput.value
  const submitGen = revealGeneration
  const isStale = () =>
    !props.show || props.apiKey?.id !== targetKeyId || submitGen !== revealGeneration

  oldPasswordError.value = ''
  oldPasswordDecrypting.value = true
  try {
    const revealed = await openApiKeySeal(seal, oldPassword)
    if (isStale()) return
    clearPendingOldPasswordState()
    plaintext.value = revealed
    emit('revealed', revealed)
    const ok = await copyToClipboard(revealed, t('keys.reveal.copied'))
    if (ok && !isStale()) {
      markCopiedBriefly()
    }
    if (currentPassword && targetKeyId != null && !isStale()) {
      void resealWithCurrentPassword(targetKeyId, revealed, currentPassword, authFactor, submitGen)
    }
  } catch (err) {
    if (isStale()) return
    if (err instanceof ApiKeySealDecryptError) {
      oldPasswordError.value = t('keys.reveal.oldPasswordWrong')
    } else if (err instanceof ApiKeySealUnsupportedError) {
      oldPasswordError.value = t('keys.reveal.unsupported')
    } else if (err instanceof ApiKeySealFormatError) {
      oldPasswordError.value = t('keys.reveal.broken')
    } else {
      oldPasswordError.value = t('keys.reveal.failed')
    }
  } finally {
    if (submitGen === revealGeneration) {
      oldPasswordDecrypting.value = false
    }
  }
}

const submit = async () => {
  if (pendingOldPasswordSeal.value) {
    await submitOldPassword()
    return
  }
  if (!props.apiKey || loading.value) return
  const targetKey = props.apiKey
  const targetKeyId = targetKey.id
  const submitGen = revealGeneration
  error.value = ''
  notFound.value = false

  const verification = verificationRef.value?.buildVerification() ?? null
  if (!verification) return
  const decryptPassword = verificationRef.value?.getDecryptPassword() ?? ''
  if (!decryptPassword) {
    error.value = t('keys.factor.decryptPasswordHint')
    return
  }

  const isStale = () =>
    !props.show || props.apiKey?.id !== targetKeyId || submitGen !== revealGeneration

  let fetchedSeal: ApiKeySecretSeal | null = null
  loading.value = true
  try {
    // 1) 用同一因子完成服务端身份校验，换取 5 分钟一次性 reveal grant；
    // 2) 带 grant 取密文；
    // 3) 只在浏览器本地用登录密码解密。
    const grant = await keysAPI.authorizeReveal(targetKeyId, verification)
    if (isStale()) return
    const seal = await keysAPI.getSecretSeal(targetKeyId, grant.grant)
    if (isStale()) return
    fetchedSeal = seal
    const revealed = await openApiKeySeal(seal, decryptPassword)
    if (isStale()) return
    plaintext.value = revealed
    emit('revealed', revealed)
    const ok = await copyToClipboard(revealed, t('keys.reveal.copied'))
    if (ok && !isStale()) {
      markCopiedBriefly()
    }
  } catch (err) {
    if (isStale()) return
    const reason = reasonOf(err)
    if (
      err instanceof ApiKeySealDecryptError &&
      verification.method === 'password' &&
      fetchedSeal
    ) {
      // 登录密码已通过服务端校验，但本地密文解不开：多为改密前封存的旧 Key。
      // 把密文与已验证的新密码暂留在当前弹窗内存中，允许用户直接用旧密码本地解密。
      verificationRef.value?.reset()
      pendingOldPasswordSeal.value = fetchedSeal
      pendingSealKeyId = targetKeyId
      pendingSealAuthFactor = targetKey.seal_auth_factor || 'password'
      verifiedCurrentPassword = decryptPassword
      oldPasswordInput.value = ''
      oldPasswordError.value = ''
      error.value = ''
      return
    }
    if (err instanceof ApiKeySealDecryptError) {
      error.value = t('keys.reveal.wrongPassword')
    } else if (err instanceof ApiKeySealUnsupportedError) {
      error.value = t('keys.reveal.unsupported')
    } else if (err instanceof ApiKeySealFormatError) {
      error.value = t('keys.reveal.broken')
    } else if (reason === 'API_KEY_SECRET_NOT_FOUND' || reason === 'API_KEY_NOT_FOUND') {
      notFound.value = true
      error.value = t('keys.reveal.notFound')
    } else if (reason === 'VERIFY_PASSWORD_INVALID') {
      error.value = t('keys.reveal.wrongPassword')
    } else if (reason === 'VERIFY_PASSWORD_RATE_LIMITED') {
      error.value = t('keys.factor.passwordRateLimited')
    } else if (reason === 'VERIFY_TOTP_INVALID') {
      error.value = t('keys.reveal.wrongTotp')
    } else if (reason === 'VERIFY_PASSKEY_FAILED') {
      error.value = t('keys.reveal.passkeyFailed')
    } else if (reason === 'VERIFY_FACTOR_MISMATCH') {
      error.value = t('keys.reveal.factorMismatch', {
        factor: factorLabel(targetKey.seal_auth_factor || ''),
      })
    } else if (reason === 'VERIFY_FACTOR_UNAVAILABLE') {
      error.value = t('keys.reveal.factorUnavailable', {
        factor: factorLabel(targetKey.seal_auth_factor || ''),
      })
    } else if (reason === 'REVEAL_GRANT_REQUIRED' || reason === 'REVEAL_GRANT_INVALID') {
      error.value = t('keys.reveal.reverify')
    } else {
      error.value = extractApiErrorMessage(err, t('keys.reveal.failed'))
    }
    // 校验材料一次性：失败后清掉已用过的 Passkey 票据与动态码，避免重放。
    verificationRef.value?.reset()
  } finally {
    if (submitGen === revealGeneration) {
      loading.value = false
    }
  }
}

const copyRevealed = async () => {
  if (!plaintext.value) return
  const ok = await copyToClipboard(plaintext.value, t('keys.reveal.copied'))
  if (ok) {
    markCopiedBriefly()
  }
}
</script>

<style scoped>
.reveal-pane-enter-active {
  transition:
    opacity 200ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    transform 200ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.reveal-pane-leave-active {
  transition:
    opacity 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    transform 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.reveal-pane-enter-from {
  opacity: 0;
  transform: translateY(6px) scale(0.985);
}

.reveal-pane-leave-to {
  opacity: 0;
  transform: translateY(-4px) scale(0.99);
}

@media (prefers-reduced-motion: reduce) {
  .reveal-pane-enter-active,
  .reveal-pane-leave-active {
    transition: opacity 120ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
  }

  .reveal-pane-enter-from,
  .reveal-pane-leave-to {
    transform: none;
  }
}
</style>

<template>
  <AppLayout>
    <div class="canvas-page-layout">
      <div class="card flex-1 min-h-0 overflow-hidden">
        <div v-if="loading" class="flex h-full flex-col items-center justify-center gap-3 py-12">
          <div class="h-8 w-8 animate-spin motion-reduce:animate-none rounded-full border-2 border-primary border-t-transparent"></div>
          <p class="text-sm text-muted">{{ t('infiniteCanvas.preparing') }}</p>
        </div>

        <!--
          创建 / 轮换都要用户明确点击确认：
          - 轮换会让旧密钥立即失效，所以进入页面、刷新页面都不会自动轮换（只有点按钮才发请求）；
          - 两者都会下发新明文，账号有可用因子时服务端要求三选一身份校验，这里接入同一个校验组件。
        -->
        <div
          v-else-if="pendingAction"
          class="flex h-full items-center justify-center overflow-auto p-6"
          data-testid="canvas-confirm"
        >
          <div class="w-full max-w-md">
            <div class="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-elevated">
              <Icon
                :name="pendingAction === 'rotate' ? 'exclamationTriangle' : 'plus'"
                size="lg"
                :class="pendingAction === 'rotate' ? 'text-warning' : 'text-primary'"
              />
            </div>

            <template v-if="pendingAction === 'rotate'">
              <div class="flex items-center justify-center gap-1.5">
                <h3 class="text-center text-lg font-semibold text-highlighted" data-testid="canvas-rotate-title">
                  {{ t('infiniteCanvas.rotateTitle') }}
                </h3>
                <HelpTooltip
                  trigger="auto"
                  side="bottom"
                  width-class="w-72"
                  :content="t('infiniteCanvas.rotateBody')"
                  :aria-label="t('infiniteCanvas.rotateTitle')"
                />
              </div>
              <p v-if="rotationTarget" class="mt-2 wrap-anywhere text-center text-sm text-toned">
                {{ t('infiniteCanvas.rotateTarget', { key: rotationTarget.keyMasked, count: rotationTarget.groupCount }) }}
              </p>
            </template>
            <h3 v-else class="text-center text-lg font-semibold text-highlighted">
              {{ t('infiniteCanvas.notConfigured') }}
            </h3>

            <div
              v-if="factorsLoading"
              class="mt-5 text-center text-sm text-muted"
              data-testid="canvas-factors-loading"
            >
              {{ t('infiniteCanvas.verifyLoading') }}
            </div>
            <div v-else-if="needsVerification" class="mt-5 text-left" data-testid="canvas-verification">
              <KeyFactorVerification ref="verificationRef" :factors="factors" mode="create" hide-description />
            </div>

            <p
              v-if="verifyError"
              class="mt-3 text-center text-sm text-error"
              role="alert"
              data-testid="canvas-verify-error"
            >
              {{ verifyError }}
            </p>

            <div class="mt-6 flex flex-wrap items-center justify-center gap-3">
              <RouterLink v-if="pendingAction === 'rotate'" to="/dashboard" class="btn btn-secondary min-h-11 lg:min-h-0" data-testid="canvas-rotate-cancel">
                {{ t('infiniteCanvas.rotateCancel') }}
              </RouterLink>
              <button
                type="button"
                class="btn btn-primary min-h-11 lg:min-h-0"
                :disabled="factorsLoading"
                data-testid="canvas-confirm-submit"
                @click="submitPending"
              >
                <Icon v-if="pendingAction === 'create'" name="plus" size="sm" class="mr-2" />
                {{ pendingAction === 'rotate' ? t('infiniteCanvas.rotateConfirm') : t('infiniteCanvas.createAndEnter') }}
              </button>
            </div>
          </div>
        </div>

        <div
          v-else-if="errorCode === 'not-installed'"
          class="flex h-full items-center justify-center overflow-auto p-6 text-center sm:p-10"
          data-testid="canvas-not-installed"
        >
          <div class="w-full max-w-lg">
            <div class="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-elevated">
              <Icon name="exclamationTriangle" size="lg" class="text-warning" />
            </div>
            <h3 class="text-lg font-semibold text-highlighted">{{ t('infiniteCanvas.notInstalledTitle') }}</h3>
            <p class="mt-2 text-sm text-muted">{{ t('infiniteCanvas.notInstalledDesc') }}</p>
            <div
              v-if="isAdmin"
              class="mt-4 rounded-lg bg-elevated/60 p-3.5 text-left text-xs leading-relaxed text-toned ring-1 ring-inset ring-default"
              data-testid="canvas-not-installed-admin-hint"
            >
              <p class="font-medium text-highlighted">{{ t('infiniteCanvas.notInstalledAdminTitle') }}</p>
              <p class="mt-1.5 break-words text-muted">{{ t('infiniteCanvas.notInstalledAdminHint') }}</p>
            </div>
            <div class="mt-6 flex flex-wrap items-center justify-center gap-3">
              <RouterLink to="/dashboard" class="btn btn-secondary min-h-11 lg:min-h-0" data-testid="canvas-not-installed-back">
                {{ t('infiniteCanvas.backToDashboard') }}
              </RouterLink>
              <button type="button" class="btn btn-primary min-h-11 lg:min-h-0" data-testid="canvas-not-installed-retry" @click="prepareSession()">
                {{ t('infiniteCanvas.retry') }}
              </button>
            </div>
          </div>
        </div>

        <div v-else-if="errorMessage" class="flex h-full items-center justify-center p-10 text-center">
          <div class="max-w-md">
            <div class="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-elevated">
              <Icon name="exclamationTriangle" size="lg" class="text-warning" />
            </div>
            <h3 class="text-lg font-semibold text-highlighted">{{ t('infiniteCanvas.errorTitle') }}</h3>
            <p class="mt-2 text-sm text-muted">{{ errorMessage }}</p>
            <RouterLink v-if="errorCode === 'key-unavailable'" to="/keys" class="btn btn-primary mt-6 min-h-11 lg:min-h-0">
              {{ t('infiniteCanvas.manageKeys') }}
            </RouterLink>
            <button v-else type="button" class="btn btn-primary mt-6 min-h-11 lg:min-h-0" @click="prepareSession()">
              {{ t('infiniteCanvas.retry') }}
            </button>
          </div>
        </div>

        <div v-else class="canvas-embed-shell">
          <iframe
            v-if="embedUrl"
            :src="embedUrl"
            class="canvas-embed-frame"
            allow="clipboard-read; clipboard-write; fullscreen"
            :title="t('infiniteCanvas.title')"
          ></iframe>
        </div>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import KeyFactorVerification from '@/components/keys/KeyFactorVerification.vue'
import { needsKeyVerification } from '@/utils/apiKeyVerification'
import { keysAPI } from '@/api'
import { useAppStore, useAuthStore } from '@/stores'
import type { ApiKeyVerificationFactors, ApiKeyVerificationPayload } from '@/types'
import { detectTheme } from '@/utils/embedded-url'
import {
  buildInfiniteCanvasImportUrl,
  probeInfiniteCanvasAvailability,
  resolveHttpBaseUrl,
  resolveInfiniteCanvasBaseUrl,
} from '@/utils/infiniteCanvas'
import {
  InfiniteCanvasSetupError,
  ensureInfiniteCanvasApiKey,
  type CanvasRotationTarget,
} from '@/utils/infiniteCanvasSession'

type PendingAction = 'create' | 'rotate'
type CanvasViewErrorCode = InfiniteCanvasSetupError['code'] | 'not-installed'

const { t, locale } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const isAdmin = computed(() => Boolean(authStore.isAdmin))

const loading = ref(true)
const errorCode = ref<CanvasViewErrorCode | null>(null)
const pendingAction = ref<PendingAction | null>(null)
const rotationTarget = ref<CanvasRotationTarget | null>(null)
const factors = ref<ApiKeyVerificationFactors | null>(null)
const factorsLoading = ref(false)
const verifyError = ref('')
const verificationRef = ref<InstanceType<typeof KeyFactorVerification> | null>(null)
const embedUrl = ref('')
let disposed = false

// 账号没有任何可用因子时服务端显式放行，这里不展示校验步骤。
const needsVerification = computed(() => needsKeyVerification(factors.value))

const errorMessage = computed(() => {
  if (errorCode.value === 'no-groups') return t('infiniteCanvas.noGroups')
  if (errorCode.value === 'key-unavailable') return t('infiniteCanvas.keyUnavailable')
  if (errorCode.value === 'missing-key') return t('infiniteCanvas.missingKey')
  if (errorCode.value === 'request-failed') return t('infiniteCanvas.requestFailed')
  return ''
})

function canvasLang(value: string): string {
  return value.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en'
}

function verificationErrorText(reason?: string): string {
  switch (reason) {
    case 'VERIFY_PASSWORD_INVALID': return t('keys.factor.passwordInvalid')
    case 'VERIFY_PASSWORD_RATE_LIMITED': return t('keys.factor.passwordRateLimited')
    case 'VERIFY_TOTP_INVALID': return t('keys.factor.totpInvalid')
    case 'VERIFY_PASSKEY_FAILED': return t('keys.factor.passkeyFailed')
    case 'VERIFY_FACTOR_UNAVAILABLE': return t('keys.factor.unavailable')
    case 'VERIFY_REQUIRED': return t('keys.factor.requiredAll')
    default: return t('infiniteCanvas.requestFailed')
  }
}

async function loadFactors(): Promise<boolean> {
  factorsLoading.value = true
  try {
    factors.value = await keysAPI.getVerificationFactors()
    return true
  } catch {
    factors.value = null
    return false
  } finally {
    factorsLoading.value = false
  }
}

// allowRotate 只会在用户点了「轮换并进入画布」时为 true；进入页面/刷新页面永远是 false。
// verification 只在本次调用里使用，不保存、不写日志。
async function prepareSession(createIfMissing = false, allowRotate = false, verification?: ApiKeyVerificationPayload) {
  const retryAction: PendingAction | null = allowRotate ? 'rotate' : createIfMissing ? 'create' : null
  loading.value = true
  errorCode.value = null
  pendingAction.value = null
  embedUrl.value = ''
  try {
    if (!appStore.publicSettingsLoaded) {
      await appStore.fetchPublicSettings()
    }
    if (disposed) return
    const pageOrigin = window.location.origin
    const canvasBaseUrl = resolveInfiniteCanvasBaseUrl(pageOrigin)
    // Only probe on initial entry / retry; confirmed create/rotate actions already
    // passed the availability check on mount and should proceed immediately.
    if (!createIfMissing && !allowRotate) {
      const availability = await probeInfiniteCanvasAvailability(canvasBaseUrl)
      if (disposed) return
      if (availability === 'not-installed') {
        errorCode.value = 'not-installed'
        return
      }
    }
    const session = await ensureInfiniteCanvasApiKey(undefined, {
      createIfMissing,
      allowRotate,
      ...(verification ? { verification } : {}),
    })
    if (disposed) return
    const openaiBaseUrl = resolveHttpBaseUrl(pageOrigin)
    embedUrl.value = buildInfiniteCanvasImportUrl({
      canvasBaseUrl,
      apiKey: session.apiKey,
      openaiBaseUrl,
      pageOrigin,
      theme: detectTheme(),
      lang: canvasLang(String(locale.value || '')),
    })
    rotationTarget.value = null
    verifyError.value = ''
    if (session.created) {
      appStore.showSuccess(t('infiniteCanvas.keyCreated'))
    }
    if (session.rotated) {
      appStore.showSuccess(t('infiniteCanvas.keyRotated'))
    }
    if (session.truncated) {
      appStore.showWarning(t('infiniteCanvas.groupsTruncated'))
    }
  } catch (error) {
    if (disposed) return
    if (error instanceof InfiniteCanvasSetupError) {
      if (error.code === 'rotation-required' || error.code === 'not-configured') {
        // 需要用户确认：展示确认卡（含身份校验），不发任何轮换/创建请求。
        rotationTarget.value = error.code === 'rotation-required' ? (error.rotationTarget ?? null) : null
        pendingAction.value = error.code === 'rotation-required' ? 'rotate' : 'create'
        verifyError.value = ''
        if (!(await loadFactors())) {
          pendingAction.value = null
          errorCode.value = 'request-failed'
        }
      } else if (error.code === 'verification-failed' && retryAction) {
        // 身份校验没通过：留在确认卡上让用户重试，并给出具体原因。
        pendingAction.value = retryAction
        verifyError.value = verificationErrorText(error.reason)
        if (error.reason === 'VERIFY_REQUIRED' || error.reason === 'VERIFY_FACTOR_UNAVAILABLE') {
          await loadFactors()
        }
      } else {
        errorCode.value = error.code === 'verification-failed' ? 'request-failed' : error.code
      }
    } else {
      errorCode.value = 'request-failed'
    }
  } finally {
    loading.value = false
  }
}

async function submitPending() {
  const action = pendingAction.value
  if (!action || factorsLoading.value) return
  let verification: ApiKeyVerificationPayload | undefined
  if (needsVerification.value) {
    const built = verificationRef.value?.buildVerification() ?? null
    // 校验材料不完整：组件内已经展示了具体提示，这里不发请求。
    if (!built) return
    verification = built
  }
  verifyError.value = ''
  await prepareSession(action === 'create', action === 'rotate', verification)
}

onMounted(() => {
  void prepareSession()
})

onUnmounted(() => { disposed = true })
</script>

<style scoped>
@reference "../../style.css";
.canvas-page-layout {
  @apply flex flex-col;
  height: calc(100dvh - 64px - 4rem);
}

.canvas-embed-shell {
  @apply relative h-full min-h-0 overflow-hidden bg-muted;
}

.canvas-embed-frame {
  @apply h-full w-full border-0 bg-default;
}
</style>

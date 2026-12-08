<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import {
  accountsAPI,
  type DetectUpstreamRequestIdHeaderPreviewParams,
  type DetectUpstreamRequestIdHeaderResult,
  type UpstreamRequestIdHeaderCandidate,
} from '@/api/admin/accounts'

const props = defineProps<{
  platform?: string
  type?: string
  accountId?: number
  detectCredentials?: DetectUpstreamRequestIdHeaderPreviewParams
  detectBlockedReason?: string
  detectFn?: (accountId: number) => Promise<DetectUpstreamRequestIdHeaderResult>
  detectPreviewFn?: (params: DetectUpstreamRequestIdHeaderPreviewParams) => Promise<DetectUpstreamRequestIdHeaderResult>
}>()

const model = defineModel<string>({ default: '' })
const { t } = useI18n()

interface HeaderExample {
  label: string
  header: string
  note?: string
}

// 各平台官方 API 在响应头中声明请求标识的头名。
const OFFICIAL_REQUEST_ID_HEADERS: Record<string, { platform: string; header: string }> = {
  openai: { platform: 'OpenAI', header: 'x-request-id' },
  anthropic: { platform: 'Anthropic', header: 'request-id' },
  gemini: { platform: 'Gemini', header: 'x-goog-request-id' },
  antigravity: { platform: 'Antigravity', header: 'x-goog-request-id' },
  grok: { platform: 'Grok', header: 'xai-request-id' }
}

// 只有 API Key 接入可能指向第三方中继；OAuth / Bedrock / Service Account 都直连官方。
const examples = computed<HeaderExample[]>(() => {
  const items: HeaderExample[] = []
  if (props.type === 'apikey') {
    items.push({
      label: 'sub2api',
      header: 'X-Client-Request-ID',
      note: t('admin.accounts.upstreamRequestIdHeaderHelp.sub2apiNote')
    })
    items.push({ label: 'new-api / one-api', header: 'X-Oneapi-Request-Id' })
  }
  const official = props.platform ? OFFICIAL_REQUEST_ID_HEADERS[props.platform] : undefined
  if (official) {
    items.push({
      label: t('admin.accounts.upstreamRequestIdHeaderHelp.official', { platform: official.platform }),
      header: official.header
    })
  }
  return items
})

const detecting = ref(false)
const detectStatus = ref<'idle' | 'found' | 'not_found' | 'error'>('idle')
const detectStatusCode = ref<number | null>(null)
const detectMatchedHeader = ref('')
const detectErrorMessage = ref('')
const detectedCandidates = ref<UpstreamRequestIdHeaderCandidate[]>([])
let detectRequestSeq = 0

const showDetectButton = computed(() => {
  return Boolean(props.accountId || props.detectCredentials || props.detectFn || props.detectPreviewFn)
})

const canDetect = computed(() => {
  if (!showDetectButton.value || detecting.value) return false
  if (props.detectBlockedReason) return false
  if (props.detectCredentials) {
    if (props.detectCredentials.type === 'cloudflare') {
      return Boolean(props.detectCredentials.account_id?.trim())
    }
    return Boolean(props.detectCredentials.platform?.trim())
  }
  return Boolean(props.accountId && props.accountId > 0)
})

const hasPreviewApiKey = computed(() => Boolean(props.detectCredentials?.api_key?.trim()))

function resetDetectFeedback() {
  detectRequestSeq += 1
  detecting.value = false
  detectStatus.value = 'idle'
  detectStatusCode.value = null
  detectMatchedHeader.value = ''
  detectErrorMessage.value = ''
  detectedCandidates.value = []
}

const detectContextSignature = computed(() => {
  const creds = props.detectCredentials
  const apiBaseUrls = creds?.api_base_urls
  return JSON.stringify([
    props.accountId ?? null,
    props.platform ?? '',
    props.type ?? '',
    props.detectBlockedReason ?? '',
    creds
      ? {
          platform: creds.platform ?? '',
          type: creds.type ?? '',
          base_url: creds.base_url ?? '',
          account_id: creds.account_id ?? '',
          api_key: creds.api_key ?? '',
          api_protocol: creds.api_protocol ?? '',
          account_mode: creds.account_mode ?? '',
          anthropic_apikey_auth_scheme: creds.anthropic_apikey_auth_scheme ?? '',
          proxy_id: creds.proxy_id ?? null,
          api_base_urls: apiBaseUrls
            ? {
                chat_completions: apiBaseUrls.chat_completions ?? '',
                anthropic: apiBaseUrls.anthropic ?? '',
                responses: apiBaseUrls.responses ?? '',
              }
            : null,
        }
      : null,
  ])
})

watch(detectContextSignature, () => {
  resetDetectFeedback()
})

function extractDetectError(err: unknown): string {
  if (err && typeof err === 'object') {
    const record = err as {
      response?: { data?: { message?: unknown; detail?: unknown } }
      message?: unknown
    }
    const respMsg = record.response?.data?.message ?? record.response?.data?.detail
    if (typeof respMsg === 'string' && respMsg.trim()) return respMsg.trim()
    if (typeof record.message === 'string' && record.message.trim()) return record.message.trim()
  }
  return t('admin.accounts.upstreamRequestIdHeaderDetect.failed')
}

function selectHeader(header: string) {
  model.value = header
}

function isHeaderSelected(header: string): boolean {
  return model.value.trim().toLowerCase() === header.trim().toLowerCase()
}

async function handleAutoDetect() {
  if (!canDetect.value) return
  const seq = ++detectRequestSeq
  detecting.value = true
  detectStatus.value = 'idle'
  detectStatusCode.value = null
  detectMatchedHeader.value = ''
  detectErrorMessage.value = ''
  detectedCandidates.value = []

  try {
    let result: DetectUpstreamRequestIdHeaderResult
    if (props.detectCredentials) {
      result = props.detectPreviewFn
        ? await props.detectPreviewFn(props.detectCredentials)
        : await accountsAPI.detectUpstreamRequestIdHeaderPreview(props.detectCredentials)
    } else if (props.accountId && props.accountId > 0) {
      result = props.detectFn
        ? await props.detectFn(props.accountId)
        : await accountsAPI.detectUpstreamRequestIdHeader(props.accountId)
    } else {
      return
    }

    if (seq !== detectRequestSeq) return

    detectStatusCode.value = typeof result?.status_code === 'number' ? result.status_code : null
    detectedCandidates.value = Array.isArray(result?.candidates) ? result.candidates : []
    const detected = (result?.detected_header || '').trim()
    if (result?.found && detected) {
      model.value = detected
      detectMatchedHeader.value = detected
      detectStatus.value = 'found'
    } else {
      detectStatus.value = 'not_found'
    }
  } catch (err) {
    if (seq !== detectRequestSeq) return
    detectStatus.value = 'error'
    detectErrorMessage.value = extractDetectError(err)
  } finally {
    if (seq === detectRequestSeq) {
      detecting.value = false
    }
  }
}
</script>

<template>
  <div class="space-y-1.5">
    <div class="flex items-center">
      <label class="input-label">{{ t('admin.accounts.upstreamRequestIdHeader') }}</label>
      <HelpTooltip trigger="auto" width-class="w-80" :aria-label="t('admin.accounts.upstreamRequestIdHeader')">
        <p>{{ t('admin.accounts.upstreamRequestIdHeaderHelp.intro') }}</p>
        <template v-if="examples.length">
          <p class="mt-3 font-medium text-highlighted">{{ t('admin.accounts.upstreamRequestIdHeaderHelp.examplesTitle') }}</p>
          <!-- The bubble follows the site theme (light or dark), so colours come from theme tokens. -->
          <ul class="mt-1.5 space-y-2">
            <li v-for="item in examples" :key="item.label" data-test="header-example">
              <div class="flex items-center justify-between gap-3">
                <span class="text-toned">{{ item.label }}</span>
                <button
                  type="button"
                  class="cursor-pointer rounded-sm transition-opacity hover:opacity-85"
                  :title="t('admin.accounts.upstreamRequestIdHeaderDetect.clickToFill')"
                  @click="selectHeader(item.header)"
                >
                  <code class="rounded-sm bg-elevated px-1.5 py-0.5 font-mono text-[11px] text-highlighted ring ring-default">{{ item.header }}</code>
                </button>
              </div>
              <p v-if="item.note" class="mt-0.5 text-muted">{{ item.note }}</p>
            </li>
          </ul>
        </template>
      </HelpTooltip>
    </div>

    <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
      <UInput
        v-model="model"
        data-testid="upstream-request-id-header"
        class="min-w-0 flex-1"
        :placeholder="t('admin.accounts.upstreamRequestIdHeaderPlaceholder')"
      />
      <UButton
        v-if="showDetectButton"
        type="button"
        color="neutral"
        variant="outline"
        icon="i-lucide-radar"
        class="shrink-0 justify-center"
        :loading="detecting"
        :disabled="!canDetect"
        :title="detectBlockedReason || undefined"
        :label="detecting
          ? t('admin.accounts.upstreamRequestIdHeaderDetect.detecting')
          : t('admin.accounts.upstreamRequestIdHeaderDetect.button')"
        data-testid="detect-upstream-request-id-header-btn"
        @click="() => handleAutoDetect()"
      />
    </div>

    <p
      v-if="detectBlockedReason"
      class="text-xs text-muted"
      data-testid="detect-upstream-request-id-blocked"
    >
      {{ detectBlockedReason }}
    </p>

    <div
      v-else-if="detectStatus === 'found'"
      class="flex flex-wrap items-center gap-1.5 rounded-lg border border-emerald-500/25 bg-emerald-500/8 px-2.5 py-1.5 text-xs text-emerald-700 dark:border-emerald-400/30 dark:bg-emerald-400/10 dark:text-emerald-300"
      data-testid="detect-upstream-request-id-found"
    >
      <UIcon name="i-lucide-check-circle-2" class="size-3.5 shrink-0" />
      <span>
        {{
          t('admin.accounts.upstreamRequestIdHeaderDetect.found', {
            header: detectMatchedHeader,
            status: detectStatusCode ?? 200
          })
        }}
      </span>
      <template v-if="detectedCandidates.length > 1">
        <span class="hidden text-muted sm:inline">·</span>
        <span class="text-muted">{{ t('admin.accounts.upstreamRequestIdHeaderDetect.candidatesLabel') }}</span>
        <button
          v-for="cand in detectedCandidates"
          :key="cand.header"
          type="button"
          :class="[
            'cursor-pointer rounded-md px-1.5 py-0.5 font-mono text-[11px] transition-colors',
            isHeaderSelected(cand.header)
              ? 'bg-primary text-inverted font-semibold'
              : 'bg-default text-highlighted ring-1 ring-inset ring-default hover:bg-elevated'
          ]"
          :data-testid="`detect-candidate-${cand.header}`"
          @click="selectHeader(cand.header)"
        >
          {{ cand.header }}
        </button>
      </template>
    </div>

    <div
      v-else-if="detectStatus === 'not_found'"
      class="flex items-start gap-1.5 rounded-lg border border-amber-500/25 bg-amber-500/8 px-2.5 py-1.5 text-xs text-amber-700 dark:border-amber-400/30 dark:bg-amber-400/10 dark:text-amber-300"
      data-testid="detect-upstream-request-id-not-found"
    >
      <UIcon name="i-lucide-info" class="mt-0.5 size-3.5 shrink-0" />
      <span>
        {{
          !hasPreviewApiKey && detectCredentials
            ? t('admin.accounts.upstreamRequestIdHeaderDetect.notFoundNeedKey', {
                status: detectStatusCode ?? '-'
              })
            : t('admin.accounts.upstreamRequestIdHeaderDetect.notFound', {
                status: detectStatusCode ?? '-'
              })
        }}
      </span>
    </div>

    <div
      v-else-if="detectStatus === 'error'"
      class="flex items-start gap-1.5 rounded-lg border border-error/25 bg-error/8 px-2.5 py-1.5 text-xs text-error"
      role="alert"
      data-testid="detect-upstream-request-id-error"
    >
      <UIcon name="i-lucide-alert-circle" class="mt-0.5 size-3.5 shrink-0" />
      <span>{{ detectErrorMessage }}</span>
    </div>
  </div>
</template>

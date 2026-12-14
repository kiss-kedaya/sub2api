<template>
  <div v-if="shouldShowQuota">
    <!-- First line: Platform + Tier Badge -->
    <div class="mb-1 flex items-center gap-1">
      <UBadge :color="tierBadgeColor" variant="subtle" size="sm">
        {{ tierLabel }}
      </UBadge>
    </div>

    <!-- Usage status: unlimited flow or rate limit -->
    <div class="text-xs text-dimmed">
      <span v-if="!isRateLimited">
        {{ t('admin.accounts.gemini.rateLimit.unlimited') }}
      </span>
      <span
        v-else
        :class="[
          'font-medium',
          isUrgent
            ? 'text-error animate-pulse'
            : 'text-warning'
        ]"
      >
        {{ t('admin.accounts.gemini.rateLimit.limited', { time: resetCountdown }) }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account, GeminiCredentials } from '@/types'
import { syncSharedSecondClockNow, useSharedSecondClock } from '@/composables/useSharedSecondClock'
import { isGeminiOpenAIProtocolAccount } from './credentialsBuilder'

const props = defineProps<{
  account: Account
}>()

const { t } = useI18n()

const clockEnabled = ref(false)
const { now } = useSharedSecondClock(clockEnabled)

// 是否为 Code Assist OAuth
// 判断逻辑与后端保持一致：project_id 存在即为 Code Assist
const isCodeAssist = computed(() => {
  const creds = props.account.credentials as GeminiCredentials | undefined
  // 显式为 code_assist，或 legacy 情况（oauth_type 为空但 project_id 存在）
  return creds?.oauth_type === 'code_assist' || (!creds?.oauth_type && !!creds?.project_id)
})

// 是否为 Google One OAuth
const isGoogleOne = computed(() => {
  const creds = props.account.credentials as GeminiCredentials | undefined
  return creds?.oauth_type === 'google_one'
})

// 是否应该显示配额信息
const shouldShowQuota = computed(() => {
  return props.account.platform === 'gemini' && !isGeminiOpenAIProtocolAccount(props.account)
})

// Tier 标签文本
const tierLabel = computed(() => {
  const creds = props.account.credentials as GeminiCredentials | undefined

  if (isCodeAssist.value) {
    const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
    if (tier === 'gcp_enterprise') return 'GCP Enterprise'
    if (tier === 'gcp_standard') return 'GCP Standard'
    // Backward compatibility
    const upper = (creds?.tier_id || '').toString().trim().toUpperCase()
    if (upper.includes('ULTRA') || upper.includes('ENTERPRISE')) return 'GCP Enterprise'
    if (upper) return `GCP ${upper}`
    return 'GCP'
  }

  if (isGoogleOne.value) {
    const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
    if (tier === 'google_ai_ultra') return 'Google AI Ultra'
    if (tier === 'google_ai_pro') return 'Google AI Pro'
    if (tier === 'google_one_free') return 'Google One Free'
    // Backward compatibility
    const upper = (creds?.tier_id || '').toString().trim().toUpperCase()
    if (upper === 'AI_PREMIUM') return 'Google AI Pro'
    if (upper === 'GOOGLE_ONE_UNLIMITED') return 'Google AI Ultra'
    if (upper) return `Google One ${upper}`
    return 'Google One'
  }

  // API Key: 显示 AI Studio
  const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
  if (tier === 'aistudio_paid') return 'AI Studio Pay-as-you-go'
  if (tier === 'aistudio_free') return 'AI Studio Free Tier'
  return 'AI Studio'
})

// Tier badge colour (UBadge subtle): top tiers primary, paid info, free neutral.
const tierBadgeColor = computed<'primary' | 'info' | 'neutral'>(() => {
  const creds = props.account.credentials as GeminiCredentials | undefined

  if (isCodeAssist.value) {
    const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
    if (tier === 'gcp_enterprise') return 'primary'
    if (tier === 'gcp_standard') return 'info'
    // Backward compatibility
    const upper = (creds?.tier_id || '').toString().trim().toUpperCase()
    if (upper.includes('ULTRA') || upper.includes('ENTERPRISE')) return 'primary'
    return 'info'
  }

  if (isGoogleOne.value) {
    const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
    if (tier === 'google_ai_ultra') return 'primary'
    if (tier === 'google_ai_pro') return 'info'
    if (tier === 'google_one_free') return 'neutral'
    // Backward compatibility
    const upper = (creds?.tier_id || '').toString().trim().toUpperCase()
    if (upper === 'GOOGLE_ONE_UNLIMITED') return 'primary'
    if (upper === 'AI_PREMIUM') return 'info'
    return 'neutral'
  }

  // AI Studio 默认：info
  const tier = (creds?.tier_id || '').toString().trim().toLowerCase()
  if (tier === 'aistudio_paid') return 'info'
  if (tier === 'aistudio_free') return 'neutral'
  return 'info'
})

// 缓存限流截止时间戳，避免每秒对同一字符串重复 Date.parse
const resetTimestamp = computed<number | null>(() => {
  if (!props.account.rate_limit_reset_at) return null
  const parsed = Date.parse(props.account.rate_limit_reset_at)
  return Number.isNaN(parsed) ? null : parsed
})

watch(resetTimestamp, (ts) => {
  if (ts !== null) {
    syncSharedSecondClockNow()
  }
})

// 是否限流
const isRateLimited = computed(() => {
  const resetTime = resetTimestamp.value
  // 防护：如果日期解析失败（NaN），则认为未限流
  if (resetTime === null) return false
  return resetTime > now.value
})

// 倒计时文本
const resetCountdown = computed(() => {
  if (!props.account.rate_limit_reset_at) return ''
  const resetTime = resetTimestamp.value
  // 防护：如果日期解析失败，显示 "-"
  if (resetTime === null) return '-'

  const diffMs = resetTime - now.value
  if (diffMs <= 0) return t('admin.accounts.gemini.rateLimit.now')

  const diffSeconds = Math.floor(diffMs / 1000)
  const diffMinutes = Math.floor(diffSeconds / 60)
  const diffHours = Math.floor(diffMinutes / 60)

  if (diffMinutes < 1) return `${diffSeconds}s`
  if (diffHours < 1) {
    const secs = diffSeconds % 60
    return `${diffMinutes}m ${secs}s`
  }
  const mins = diffMinutes % 60
  return `${diffHours}h ${mins}m`
})

// 是否紧急（< 1分钟）
const isUrgent = computed(() => {
  const resetTime = resetTimestamp.value
  // 防护：如果日期解析失败，返回 false
  if (resetTime === null) return false

  const diffMs = resetTime - now.value
  return diffMs > 0 && diffMs < 60000
})

// 仅在可见且限流时订阅全局共享秒钟，避免每行各自起 setInterval
watch(
  () => shouldShowQuota.value && isRateLimited.value,
  (active) => {
    clockEnabled.value = active
  },
  { immediate: true }
)
</script>

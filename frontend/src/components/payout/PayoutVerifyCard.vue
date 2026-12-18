<template>
  <div
    class="space-y-3 rounded-xl border border-default bg-elevated/45 p-3.5"
    :data-testid="cardTestId || undefined"
  >
    <div class="flex items-start gap-2">
      <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
      <div class="min-w-0 space-y-0.5">
        <p class="text-xs font-semibold text-highlighted">
          {{ title || t(`${i18nPrefix}.title`) }}
        </p>
        <p class="text-[11px] text-muted">
          {{ description || t(`${i18nPrefix}.description`) }}
        </p>
      </div>
    </div>

    <div
      v-if="!emailOnly && availableMethods.length > 1"
      :class="[
        'grid gap-1.5 rounded-xl bg-default p-1 ring-1 ring-inset ring-default',
        availableMethods.length === 3 ? 'grid-cols-3' : 'grid-cols-2',
      ]"
    >
      <button
        v-if="totpAvailable"
        type="button"
        :class="[
          'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
          method === 'totp'
            ? 'bg-primary text-inverted shadow-xs'
            : 'text-muted hover:text-highlighted',
        ]"
        :data-testid="showMethodTestIds ? 'verify-method-totp' : undefined"
        @click="emit('switch-method', 'totp')"
      >
        {{ t(`${i18nPrefix}.totpTab`) }}
      </button>
      <button
        v-if="passkeyAvailable"
        type="button"
        :class="[
          'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
          method === 'passkey'
            ? 'bg-primary text-inverted shadow-xs'
            : 'text-muted hover:text-highlighted',
        ]"
        :data-testid="showMethodTestIds ? 'verify-method-passkey' : undefined"
        @click="emit('switch-method', 'passkey')"
      >
        {{ t(`${i18nPrefix}.passkeyTab`) }}
      </button>
      <button
        v-if="emailAvailable"
        type="button"
        :class="[
          'cursor-pointer rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors',
          method === 'email_code'
            ? 'bg-primary text-inverted shadow-xs'
            : 'text-muted hover:text-highlighted',
        ]"
        :data-testid="showMethodTestIds ? 'verify-method-email' : undefined"
        @click="emit('switch-method', 'email_code')"
      >
        {{ t(`${i18nPrefix}.emailTab`) }}
      </button>
    </div>
    <p
      v-else-if="!emailOnly && (totpAvailable || passkeyAvailable)"
      class="text-[11px] leading-4 text-muted"
      :data-testid="showMethodTestIds ? 'verify-2fa-required-tip' : undefined"
    >
      {{ t(`${i18nPrefix}.twoFactorRequiredTip`) }}
    </p>
    <p
      v-else-if="!emailOnly"
      class="text-[11px] leading-4 text-muted"
      :data-testid="showMethodTestIds ? 'verify-no-totp-tip' : undefined"
    >
      {{ t(`${i18nPrefix}.noTotpTip`) }}
    </p>

    <UAlert
      v-if="(emailOnly || method === 'email_code') && !emailAvailable"
      color="warning"
      variant="subtle"
      icon="i-lucide-mail-warning"
      :title="t(`${i18nPrefix}.emailUnavailable`)"
    />

    <div
      v-else-if="!emailOnly && method === 'passkey'"
      class="space-y-2"
      :data-testid="passkeyBoxTestId || undefined"
    >
      <p class="text-[11px] text-muted">
        {{ t(`${i18nPrefix}.passkeyHint`) }}
      </p>
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          type="button"
          :color="passkeyVerified ? 'success' : 'primary'"
          :variant="passkeyVerified ? 'soft' : 'outline'"
          :icon="passkeyVerified ? 'i-lucide-badge-check' : 'i-lucide-fingerprint'"
          :loading="verifyingPasskey"
          :disabled="verifyingPasskey || passkeyVerified"
          :label="
            verifyingPasskey
              ? t(`${i18nPrefix}.passkeyVerifying`)
              : passkeyVerified
                ? t(`${i18nPrefix}.passkeyVerified`)
                : t(`${i18nPrefix}.passkeyVerifyBtn`)
          "
          :data-testid="passkeyBtnTestId || undefined"
          @click="emit('verify-passkey')"
        />
      </div>
      <p
        v-if="error"
        class="text-xs text-error"
        :data-testid="showErrorTestId ? 'payout-verify-error' : undefined"
      >
        {{ error }}
      </p>
    </div>

    <div v-else class="space-y-2">
      <p v-if="(emailOnly || method === 'email_code') && maskedEmail" class="text-[11px] text-muted">
        {{ t(`${i18nPrefix}.emailTarget`, { email: maskedEmail }) }}
      </p>
      <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
        <UInput
          v-model="codeModel"
          class="min-w-0 flex-1"
          :ui="{ base: 'font-mono tracking-[0.2em] placeholder:font-sans placeholder:tracking-normal' }"
          inputmode="numeric"
          autocomplete="one-time-code"
          maxlength="6"
          :placeholder="
            !emailOnly && method === 'totp'
              ? t(`${i18nPrefix}.totpPlaceholder`)
              : t(`${i18nPrefix}.emailPlaceholder`)
          "
          :data-testid="codeInputTestId || undefined"
          @update:model-value="emit('clear-error')"
        />
        <UButton
          v-if="emailOnly || method === 'email_code'"
          type="button"
          color="neutral"
          variant="outline"
          class="shrink-0 justify-center tabular-nums"
          :loading="sendingCode"
          :disabled="sendingCode || cooldown > 0 || !emailAvailable"
          :label="
            cooldown > 0
              ? t(`${i18nPrefix}.resendCountdown`, { seconds: cooldown })
              : t(`${i18nPrefix}.sendCode`)
          "
          :data-testid="sendCodeBtnTestId || undefined"
          @click="emit('send-code')"
        />
      </div>
      <p
        v-if="error"
        class="text-xs text-error"
        :data-testid="showErrorTestId ? 'payout-verify-error' : undefined"
      >
        {{ error }}
      </p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { PayoutVerifyMethod } from '@/types/payout'

const codeModel = defineModel<string>('code', { default: '' })

withDefaults(
  defineProps<{
    method: PayoutVerifyMethod
    availableMethods: PayoutVerifyMethod[]
    totpAvailable: boolean
    passkeyAvailable: boolean
    emailAvailable: boolean
    maskedEmail: string
    error: string
    sendingCode: boolean
    cooldown: number
    verifyingPasskey: boolean
    passkeyVerified: boolean
    i18nPrefix?: string
    title?: string
    description?: string
    emailOnly?: boolean
    cardTestId?: string
    showMethodTestIds?: boolean
    passkeyBoxTestId?: string
    passkeyBtnTestId?: string
    codeInputTestId?: string
    sendCodeBtnTestId?: string
    showErrorTestId?: boolean
  }>(),
  {
    i18nPrefix: 'payoutWithdrawals.verify',
    title: '',
    description: '',
    emailOnly: false,
    cardTestId: '',
    showMethodTestIds: false,
    passkeyBoxTestId: '',
    passkeyBtnTestId: '',
    codeInputTestId: '',
    sendCodeBtnTestId: '',
    showErrorTestId: false,
  },
)

const emit = defineEmits<{
  (e: 'switch-method', next: PayoutVerifyMethod): void
  (e: 'verify-passkey'): void
  (e: 'send-code'): void
  (e: 'clear-error'): void
}>()

const { t } = useI18n()
</script>

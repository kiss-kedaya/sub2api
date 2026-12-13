<template>
  <div
    class="space-y-3 rounded-xl border border-default bg-elevated/45 p-3.5"
    :data-testid="cardTestId || undefined"
  >
    <div class="flex items-start gap-2">
      <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-primary" aria-hidden="true" />
      <div class="min-w-0 space-y-0.5">
        <p class="text-xs font-semibold text-highlighted">
          {{ t('subsiteAdmin.finance.withdrawals.verify.title') }}
        </p>
        <p class="text-[11px] text-muted">
          {{ t('subsiteAdmin.finance.withdrawals.verify.description') }}
        </p>
      </div>
    </div>

    <div
      v-if="availableMethods.length > 1"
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
        {{ t('subsiteAdmin.finance.withdrawals.verify.totpTab') }}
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
        {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyTab') }}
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
        {{ t('subsiteAdmin.finance.withdrawals.verify.emailTab') }}
      </button>
    </div>
    <p
      v-else-if="totpAvailable || passkeyAvailable"
      class="text-[11px] leading-4 text-muted"
      :data-testid="showMethodTestIds ? 'verify-2fa-required-tip' : undefined"
    >
      {{ t('subsiteAdmin.finance.withdrawals.verify.twoFactorRequiredTip') }}
    </p>
    <p
      v-else
      class="text-[11px] leading-4 text-muted"
      :data-testid="showMethodTestIds ? 'verify-no-totp-tip' : undefined"
    >
      {{ t('subsiteAdmin.finance.withdrawals.verify.noTotpTip') }}
    </p>

    <UAlert
      v-if="method === 'email_code' && !emailAvailable"
      color="warning"
      variant="subtle"
      icon="i-lucide-mail-warning"
      :title="t('subsiteAdmin.finance.withdrawals.verify.emailUnavailable')"
    />

    <div
      v-else-if="method === 'passkey'"
      class="space-y-2"
      :data-testid="passkeyBoxTestId || undefined"
    >
      <p class="text-[11px] text-muted">
        {{ t('subsiteAdmin.finance.withdrawals.verify.passkeyHint') }}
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
              ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifying')
              : passkeyVerified
                ? t('subsiteAdmin.finance.withdrawals.verify.passkeyVerified')
                : t('subsiteAdmin.finance.withdrawals.verify.passkeyVerifyBtn')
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
      <p v-if="method === 'email_code' && maskedEmail" class="text-[11px] text-muted">
        {{ t('subsiteAdmin.finance.withdrawals.verify.emailTarget', { email: maskedEmail }) }}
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
            method === 'totp'
              ? t('subsiteAdmin.finance.withdrawals.verify.totpPlaceholder')
              : t('subsiteAdmin.finance.withdrawals.verify.emailPlaceholder')
          "
          :data-testid="codeInputTestId || undefined"
          @update:model-value="emit('clear-error')"
        />
        <UButton
          v-if="method === 'email_code'"
          type="button"
          color="neutral"
          variant="outline"
          class="shrink-0 justify-center tabular-nums"
          :loading="sendingCode"
          :disabled="sendingCode || cooldown > 0 || !emailAvailable"
          :label="
            cooldown > 0
              ? t('subsiteAdmin.finance.withdrawals.verify.resendCountdown', { seconds: cooldown })
              : t('subsiteAdmin.finance.withdrawals.verify.sendCode')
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
import type { SubsitePayoutVerifyMethod } from '@/api/subsiteAdmin'

const codeModel = defineModel<string>('code', { default: '' })

withDefaults(
  defineProps<{
    method: SubsitePayoutVerifyMethod
    availableMethods: SubsitePayoutVerifyMethod[]
    totpAvailable: boolean
    passkeyAvailable: boolean
    emailAvailable: boolean
    maskedEmail: string
    error: string
    sendingCode: boolean
    cooldown: number
    verifyingPasskey: boolean
    passkeyVerified: boolean
    cardTestId?: string
    showMethodTestIds?: boolean
    passkeyBoxTestId?: string
    passkeyBtnTestId?: string
    codeInputTestId?: string
    sendCodeBtnTestId?: string
    showErrorTestId?: boolean
  }>(),
  {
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
  (e: 'switch-method', next: SubsitePayoutVerifyMethod): void
  (e: 'verify-passkey'): void
  (e: 'send-code'): void
  (e: 'clear-error'): void
}>()

const { t } = useI18n()
</script>

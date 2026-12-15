<template>
  <!-- 登录第二步（Passkey）：卡片内的一格。标题、步骤头和「上一步」由登录页给。 -->
  <div class="space-y-4" data-testid="login-passkey-pane">
    <p v-if="userEmailMasked" class="text-[13px] text-muted" data-testid="login-factor-account">
      {{ userEmailMasked }}
    </p>

    <div
      v-if="!supported"
      class="rounded-xl border border-warning/25 bg-warning/10 p-3 text-sm text-warning"
      data-testid="passkey-login-unsupported"
    >
      {{ t('auth.passkeyUnsupported') }}
    </div>

    <UButton
      type="button"
      color="primary"
      variant="solid"
      size="lg"
      block
      class="justify-center"
      data-testid="passkey-login-verify"
      :loading="verifying"
      :disabled="verifying || !supported"
      @click="$emit('verify')"
    >
      {{ verifying ? t('auth.passkeyVerifying') : t('auth.passkeyVerify') }}
    </UButton>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

defineProps<{
  supported: boolean
  verifying: boolean
  userEmailMasked?: string
}>()

defineEmits<{
  verify: []
}>()

const { t } = useI18n()
</script>

<template>
  <!-- Generic OIDC sign-in: provider name decides the label, OpenID mark the icon. -->
  <SocialLoginButtons
    :providers="providers"
    :disabled="disabled"
    :divider="showDivider"
    :divider-label="t('auth.oauthOrContinue')"
    @select="startLogin"
  >
    <template #icon-oidc>
      <OidcMark class="size-5 text-sky-600 dark:text-sky-400" />
    </template>
  </SocialLoginButtons>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import OidcMark from './OidcMark.vue'
import SocialLoginButtons from '@/components/common/SocialLoginButtons.vue'
import type { SocialLoginProvider } from '@/components/common/socialLogin'
import type { OAuthLoginStart } from '@/api/auth'
import { resolveAffiliateReferralCode, storeOAuthAffiliateCode } from '@/utils/oauthAffiliate'
import { sanitizeInternalRedirectPath } from '@/utils/url'

const props = withDefaults(defineProps<{
  disabled?: boolean
  affCode?: string
  providerName?: string
  showDivider?: boolean
}>(), {
  providerName: 'OIDC',
  showDivider: true
})
const emit = defineEmits<{
  start: [request: OAuthLoginStart]
}>()

const route = useRoute()
const { t } = useI18n()

const normalizedProviderName = computed(() => {
  const name = props.providerName?.trim()
  return name || 'OIDC'
})

const providers = computed<SocialLoginProvider[]>(() => [{
  id: 'oidc',
  label: t('auth.oidc.signIn', { providerName: normalizedProviderName.value }),
  ariaLabel: t('auth.oidc.signIn', { providerName: normalizedProviderName.value })
}])

function startLogin(): void {
  const redirectTo = sanitizeInternalRedirectPath(route.query.redirect, '/dashboard')
  const affiliateCode = resolveAffiliateReferralCode(props.affCode, route.query.aff, route.query.aff_code)
  storeOAuthAffiliateCode(affiliateCode)
  const params: Record<string, string> = { redirect: redirectTo }
  if (affiliateCode) {
    params.aff_code = affiliateCode
  }
  emit('start', { provider: 'oidc', params })
}
</script>

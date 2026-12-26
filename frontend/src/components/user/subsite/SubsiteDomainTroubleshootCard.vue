<template>
  <div
    :class="[
      'rounded-2xl border p-3.5 sm:p-4 space-y-3.5 transition-colors',
      mode === 'https_error'
        ? 'border-error/30 bg-error/[0.04] dark:bg-error/[0.08]'
        : 'border-warning/35 bg-warning/[0.05] dark:bg-warning/[0.08]',
    ]"
    :data-testid="mode === 'https_error' ? 'wizard-step3-troubleshoot-card' : 'wizard-step2-troubleshoot-card'"
  >
    <!-- 1. Error Diagnosis Header -->
    <div
      class="flex items-start gap-3"
      :data-testid="mode === 'https_error' ? 'wizard-step3-status-alert' : 'wizard-step2-error-header'"
    >
      <div
        :class="[
          'mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-xl',
          mode === 'https_error'
            ? 'bg-error/12 text-error dark:bg-error/20'
            : 'bg-warning/15 text-warning dark:bg-warning/20',
        ]"
        aria-hidden="true"
      >
        <UIcon
          :name="mode === 'https_error' ? 'i-kubai-shield-alert' : 'i-kubai-triangle-alert'"
          class="size-4"
        />
      </div>
      <div class="min-w-0 flex-1 space-y-1">
        <div class="flex flex-wrap items-center gap-1.5">
          <p
            :class="[
              'text-sm font-semibold leading-snug',
              mode === 'https_error' ? 'text-error' : 'text-highlighted',
            ]"
          >
            {{
              mode === 'https_error'
                ? t('subsiteAdmin.domains.certStatus.error')
                : t('subsiteAdmin.domains.troubleshoot.verifyFailedTitle')
            }}
          </p>
          <UBadge
            v-if="mode === 'https_error'"
            color="error"
            variant="subtle"
            size="xs"
            class="max-w-full whitespace-normal text-left"
          >
            {{ t(`subsiteAdmin.domains.troubleshoot.causes.${resolvedCauseKey}.title`) }}
          </UBadge>
        </div>
        <p class="text-xs leading-relaxed text-default wrap-anywhere">
          {{ errorMessage || t('subsiteAdmin.domains.troubleshoot.verifyFailedDesc') }}
        </p>
      </div>
    </div>

    <!-- 2. Smart Apex / Root Domain Tip (e.g. example.bond) -->
    <div
      v-if="isApexDomain"
      class="flex flex-col gap-2 rounded-xl border border-default bg-default/90 px-3 py-2.5 text-xs sm:flex-row sm:items-center sm:justify-between"
      data-testid="troubleshoot-apex-warning"
    >
      <div class="flex items-center gap-1.5">
        <UIcon name="i-kubai-lightbulb" class="size-4 shrink-0 text-warning" aria-hidden="true" />
        <span class="font-semibold text-highlighted">
          {{ t('subsiteAdmin.domains.troubleshoot.apexWarningTitle') }}
        </span>
        <HelpTooltip
          trigger="auto"
          side="bottom"
          width-class="w-72"
          :content="
            t('subsiteAdmin.domains.troubleshoot.apexWarningDesc', {
              suggested: suggestedSubdomain,
            })
          "
          :aria-label="t('subsiteAdmin.domains.troubleshoot.apexWarningTitle')"
        />
      </div>
      <UButton
        v-if="suggestedSubdomain"
        size="xs"
        color="primary"
        variant="soft"
        icon="i-kubai-sparkles"
        class="w-full shrink-0 justify-center sm:w-auto"
        :label="t('subsiteAdmin.domains.troubleshoot.switchToSubdomain', { suggested: suggestedSubdomain })"
        data-testid="troubleshoot-switch-subdomain-btn"
        @click="emit('switch-subdomain', suggestedSubdomain)"
      />
    </div>

    <!-- 3. Ordered 1-2-3 Fix Checklist -->
    <div
      class="rounded-xl border border-default bg-default/90 p-3 sm:p-3.5 space-y-2.5"
      data-testid="troubleshoot-fix-steps"
    >
      <p class="flex items-center gap-1.5 text-xs font-semibold text-highlighted">
        <UIcon name="i-kubai-list-checks" class="size-3.5 text-primary" aria-hidden="true" />
        {{ t('subsiteAdmin.domains.troubleshoot.howToFixTitle') }}
      </p>
      <ol class="space-y-2">
        <li
          v-for="(stepText, idx) in fixSteps"
          :key="idx"
          class="flex items-start gap-2.5 text-xs leading-relaxed text-default"
        >
          <span
            class="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/12 text-[11px] font-semibold tabular-nums text-primary"
            aria-hidden="true"
          >
            {{ idx + 1 }}
          </span>
          <span class="min-w-0 flex-1 wrap-anywhere">{{ stepText }}</span>
        </li>
      </ol>
    </div>

    <!-- 4. Inline Quick DNS Record Verification & Live Probe (HTTPS error mode) -->
    <div
      v-if="mode === 'https_error'"
      class="rounded-xl border border-default bg-default/90 p-3 sm:p-3.5 space-y-3"
      data-testid="troubleshoot-inline-dns"
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <p class="flex items-center gap-1.5 text-xs font-semibold text-highlighted">
          <UIcon name="i-kubai-network" class="size-3.5 text-primary" aria-hidden="true" />
          {{ t('subsiteAdmin.domains.troubleshoot.verifyRecordTitle') }}
        </p>
        <UBadge color="warning" variant="subtle" size="xs">
          {{ t('subsiteAdmin.domains.proxyOffBadge') }}
        </UBadge>
      </div>

      <!-- Compact Provider Pills so user immediately sees exact host format -->
      <div class="grid grid-cols-2 gap-1.5 sm:flex sm:flex-wrap sm:items-center" role="group" :aria-label="t('subsiteAdmin.domains.providerLabel')">
        <button
          v-for="item in providerChips"
          :key="item.value"
          type="button"
          :class="[
            'inline-flex h-8 cursor-pointer items-center justify-center gap-1 rounded-lg border px-2.5 text-[11px] font-medium transition-colors sm:h-7',
            provider === item.value
              ? 'border-primary/50 bg-primary/10 text-primary dark:bg-primary/15'
              : 'border-default bg-elevated/50 text-muted hover:border-accented hover:text-highlighted',
          ]"
          :aria-pressed="provider === item.value"
          :data-testid="`troubleshoot-provider-${item.value}`"
          @click="emit('select-provider', item.value)"
        >
          <span class="truncate">{{ item.label }}</span>
        </button>
      </div>

      <!-- Copyable Host & Target Tiles -->
      <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
        <div class="rounded-lg border border-default bg-elevated/50 p-2.5 space-y-1">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.name') }}</span>
            <UBadge color="primary" variant="subtle" size="xs">CNAME</UBadge>
          </div>
          <div class="flex items-center justify-between gap-2">
            <code class="min-w-0 flex-1 font-mono text-xs font-semibold text-highlighted wrap-anywhere" data-testid="troubleshoot-dns-host">
              {{ formattedHost }}
            </code>
            <UButton
              size="xs"
              color="neutral"
              variant="soft"
              class="shrink-0"
              :icon="copiedFieldKey === `ts-host-${domain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
              :label="copiedFieldKey === `ts-host-${domain.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
              data-testid="troubleshoot-copy-host-btn"
              @click="emit('copy', `ts-host-${domain.id}`, formattedHost)"
            />
          </div>
        </div>

        <div class="rounded-lg border border-default bg-elevated/50 p-2.5 space-y-1">
          <span class="block text-[11px] font-medium text-muted">{{ t('subsiteAdmin.domains.tableHeaders.value') }}</span>
          <div class="flex items-center justify-between gap-2">
            <code class="min-w-0 flex-1 font-mono text-xs font-semibold text-highlighted wrap-anywhere" data-testid="troubleshoot-dns-target">
              {{ cnameTarget || t('subsiteAdmin.domains.cnamePending') }}
            </code>
            <UButton
              v-if="cnameTarget"
              size="xs"
              color="neutral"
              variant="soft"
              class="shrink-0"
              :icon="copiedFieldKey === `ts-target-${domain.id}` ? 'i-kubai-check' : 'i-kubai-copy'"
              :label="copiedFieldKey === `ts-target-${domain.id}` ? t('subsiteAdmin.domains.copied') : t('common.copy')"
              data-testid="troubleshoot-copy-target-btn"
              @click="emit('copy', `ts-target-${domain.id}`, cnameTarget)"
            />
          </div>
        </div>
      </div>

      <!-- Inline Live DNS Check Action + Result -->
      <div class="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <UButton
          size="sm"
          color="neutral"
          variant="outline"
          icon="i-kubai-radar"
          class="w-full justify-center sm:w-auto"
          :loading="checkingCname"
          :disabled="!cnameTarget"
          :label="t('subsiteAdmin.domains.troubleshoot.checkDnsFirst')"
          data-testid="troubleshoot-check-dns-btn"
          @click="emit('check-cname')"
        />
        <span
          v-if="cnameCheckSummary"
          :class="[
            'inline-flex items-center gap-1.5 text-xs font-medium wrap-anywhere',
            cnameCheckResult?.matched ? 'text-success' : 'text-warning',
          ]"
          data-testid="troubleshoot-dns-check-result"
        >
          <UIcon
            :name="cnameCheckResult?.matched ? 'i-kubai-circle-check' : 'i-kubai-circle-alert'"
            class="size-3.5 shrink-0"
          />
          <span>{{ cnameCheckSummary }}</span>
        </span>
      </div>
    </div>

    <!-- 4B. Compact Inline Live DNS Probe (Step 2 verify-failed mode so step 3's button exists right here) -->
    <div
      v-else
      class="flex flex-col gap-2 rounded-xl border border-default bg-default/90 p-3 sm:flex-row sm:items-center sm:justify-between"
      data-testid="troubleshoot-step2-inline-probe"
    >
      <UButton
        size="sm"
        color="neutral"
        variant="outline"
        icon="i-kubai-radar"
        class="w-full justify-center sm:w-auto"
        :loading="checkingCname"
        :disabled="!cnameTarget"
        :label="t('subsiteAdmin.domains.troubleshoot.checkDnsFirst')"
        data-testid="troubleshoot-check-dns-btn"
        @click="emit('check-cname')"
      />
      <span
        v-if="cnameCheckSummary"
        :class="[
          'inline-flex items-center gap-1.5 text-xs font-medium wrap-anywhere',
          cnameCheckResult?.matched ? 'text-success' : 'text-warning',
        ]"
        data-testid="troubleshoot-dns-check-result"
      >
        <UIcon
          :name="cnameCheckResult?.matched ? 'i-kubai-circle-check' : 'i-kubai-circle-alert'"
          class="size-3.5 shrink-0"
        />
        <span>{{ cnameCheckSummary }}</span>
      </span>
    </div>

    <!-- 5. Support Ticket Escape Hatch -->
    <div
      class="flex flex-col gap-2 border-t border-default/70 pt-2.5 sm:flex-row sm:items-center sm:justify-between"
      data-testid="troubleshoot-support-bar"
    >
      <span class="text-xs text-muted">
        {{ t('subsiteAdmin.domains.troubleshoot.stillStuckHint') }}
      </span>
      <UButton
        size="xs"
        color="neutral"
        variant="soft"
        icon="i-kubai-lifebuoy"
        class="w-full justify-center sm:w-auto"
        :label="t('subsiteAdmin.domains.troubleshoot.openSupportTicket')"
        data-testid="troubleshoot-support-ticket-btn"
        @click="emit('open-support-ticket')"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type {
  SubsiteDomain,
  SubsiteDomainCNAMECheckResult,
  SubsiteDomainErrorCode,
} from '@/api/subsiteAdmin'
import {
  extractSubsiteDnsHostPrefix,
  formatSubsiteDnsHost,
  isSubsiteApexDomain,
  resolveSubsiteDomainErrorCode,
  suggestSubsiteSubdomain,
  type SubsiteDnsHostMode,
  type SubsiteDnsProvider,
} from '@/utils/subsiteFormat'

const props = defineProps<{
  domain: SubsiteDomain
  cnameTarget: string
  provider: SubsiteDnsProvider
  hostMode: SubsiteDnsHostMode
  mode: 'https_error' | 'dns_verify_failed'
  errorMessage: string
  cnameCheckResult?: SubsiteDomainCNAMECheckResult | null
  cnameCheckSummary?: string
  checkingCname?: boolean
  copiedFieldKey?: string | null
}>()

const emit = defineEmits<{
  'select-provider': [provider: SubsiteDnsProvider]
  copy: [key: string, value: string]
  'check-cname': []
  'open-support-ticket': []
  'switch-subdomain': [suggestedDomain: string]
}>()

const { t } = useI18n()

const formattedHost = computed(() => formatSubsiteDnsHost(props.domain.domain, props.hostMode))
const prefixHost = computed(() => extractSubsiteDnsHostPrefix(props.domain.domain))
const displayTarget = computed(() => props.cnameTarget?.trim() || t('subsiteAdmin.domains.cnameTargetFallback'))
const isApexDomain = computed(() => isSubsiteApexDomain(props.domain.domain))
const suggestedSubdomain = computed(() => suggestSubsiteSubdomain(props.domain.domain, 'api'))

const resolvedCauseKey = computed<SubsiteDomainErrorCode>(() => {
  return resolveSubsiteDomainErrorCode(props.domain) || 'probe_failed'
})

const providerChips = computed(() => [
  { value: 'cloudflare' as const, label: t('subsiteAdmin.domains.providers.cloudflare') },
  { value: 'aliyun' as const, label: t('subsiteAdmin.domains.providers.aliyun') },
  { value: 'dnspod' as const, label: t('subsiteAdmin.domains.providers.dnspod') },
  { value: 'other' as const, label: t('subsiteAdmin.domains.providers.other') },
])

const currentProviderLabel = computed(() => t(`subsiteAdmin.domains.providers.${props.provider}`))

const fixSteps = computed(() => {
  const params = {
    host: formattedHost.value,
    prefixHost: prefixHost.value,
    target: displayTarget.value,
    provider: currentProviderLabel.value,
  }
  if (props.mode === 'dns_verify_failed') {
    return [
      t('subsiteAdmin.domains.troubleshoot.verifySteps.step1', params),
      t('subsiteAdmin.domains.troubleshoot.verifySteps.step2', params),
      t('subsiteAdmin.domains.troubleshoot.verifySteps.step3', params),
    ]
  }
  const cause = resolvedCauseKey.value
  return [
    t(`subsiteAdmin.domains.troubleshoot.causes.${cause}.step1`, params),
    t(`subsiteAdmin.domains.troubleshoot.causes.${cause}.step2`, params),
    t(`subsiteAdmin.domains.troubleshoot.causes.${cause}.step3`, params),
  ]
})
</script>

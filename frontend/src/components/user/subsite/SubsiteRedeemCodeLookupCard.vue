<template>
  <section class="surface-card space-y-4 p-4 sm:p-5" data-testid="subsite-redeem-lookup-card">
    <div class="flex items-center gap-3">
      <div
        class="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-primary/20 bg-primary/10 text-primary"
      >
        <UIcon name="i-kubai-search-check" class="h-4.5 w-4.5" />
      </div>
      <div class="flex min-w-0 flex-1 items-center gap-1.5">
        <h3 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.finance.redeemLookup.title') }}
        </h3>
        <HelpTooltip
          trigger="auto"
          side="bottom"
          :content="t('subsiteAdmin.finance.redeemLookup.description')"
          width-class="w-72"
        />
      </div>
    </div>

    <form class="space-y-2" @submit.prevent="handleLookup">
      <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
        <UInput
          v-model="codeInput"
          icon="i-kubai-key-round"
          autocomplete="off"
          spellcheck="false"
          maxlength="128"
          class="min-w-0 flex-1"
          :ui="{ base: 'h-10 rounded-xl font-mono text-sm' }"
          :placeholder="t('subsiteAdmin.finance.redeemLookup.placeholder')"
          data-testid="redeem-lookup-input"
          @update:model-value="handleInputChange"
        />
        <div class="flex shrink-0 items-center gap-2">
          <UButton
            type="submit"
            color="primary"
            icon="i-kubai-search"
            class="h-10 flex-1 justify-center rounded-xl px-4 sm:flex-none"
            :loading="lookingUp"
            :label="t('subsiteAdmin.finance.redeemLookup.submit')"
            data-testid="redeem-lookup-submit"
          />
          <UButton
            v-if="hasQueryOrResult"
            type="button"
            color="neutral"
            variant="outline"
            icon="i-kubai-x"
            class="h-10 justify-center rounded-xl px-3.5"
            :disabled="lookingUp"
            :label="t('subsiteAdmin.finance.redeemLookup.clear')"
            data-testid="redeem-lookup-clear"
            @click="handleClear"
          />
        </div>
      </div>

      <p
        v-if="validationHint"
        class="text-xs text-amber-600 dark:text-amber-400"
        data-testid="redeem-lookup-hint"
      >
        {{ validationHint }}
      </p>
    </form>

    <!-- Found Result Card -->
    <div
      v-if="lookupState === 'found' && lookupResult"
      class="space-y-3.5 rounded-xl border border-default bg-elevated/45 p-4"
      data-testid="redeem-lookup-result-found"
    >
      <div
        class="flex flex-col gap-3 border-b border-default/80 pb-3.5 sm:flex-row sm:items-center sm:justify-between"
      >
        <div class="flex min-w-0 flex-wrap items-center gap-2">
          <code
            class="rounded-lg border border-default bg-default px-2.5 py-1 font-mono text-xs font-semibold text-highlighted"
            data-testid="redeem-lookup-code"
          >
            {{ lookupResult.code }}
          </code>
          <UBadge
            :color="statusColor(lookupResult.status)"
            variant="subtle"
            size="sm"
            data-testid="redeem-lookup-status"
          >
            {{ statusLabel(lookupResult.status) }}
          </UBadge>
          <UBadge
            :color="typeColor(lookupResult.type)"
            variant="subtle"
            size="sm"
            data-testid="redeem-lookup-type"
          >
            {{ typeLabel(lookupResult.type) }}
          </UBadge>
          <span class="text-xs tabular-nums text-muted">
            {{ t('subsiteAdmin.finance.redeemLookup.codeIdLabel') }} #{{ lookupResult.id }}
          </span>
        </div>

        <div class="flex items-baseline gap-1.5 sm:text-right">
          <span class="text-xs text-muted">{{ t('subsiteAdmin.finance.redeemLookup.valueLabel') }}</span>
          <span
            class="amount amount-positive text-base font-bold tabular-nums"
            data-testid="redeem-lookup-value"
          >
            {{ formatSubsiteUsd(lookupResult.value) }}
          </span>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <!-- Redeemed User Info -->
        <div
          class="space-y-1.5 rounded-xl border border-default bg-default/85 p-3 sm:col-span-2"
          data-testid="redeem-lookup-user-card"
        >
          <div class="text-[11px] font-medium text-muted">
            {{ t('subsiteAdmin.finance.redeemLookup.usedByLabel') }}
          </div>
          <template v-if="hasRedeemer">
            <div class="flex flex-wrap items-center gap-1.5 text-sm font-medium text-highlighted">
              <span v-if="lookupResult.used_by_username" class="break-words">
                {{ lookupResult.used_by_username }}
              </span>
              <UBadge
                v-if="lookupResult.used_by"
                color="neutral"
                variant="subtle"
                size="xs"
                class="font-mono tabular-nums"
              >
                #{{ lookupResult.used_by }}
              </UBadge>
            </div>
            <div
              v-if="lookupResult.used_by_email"
              class="flex items-center gap-1.5 text-xs text-muted"
            >
              <span class="min-w-0 break-all">{{ lookupResult.used_by_email }}</span>
              <button
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted transition hover:text-primary"
                :title="t('subsiteAdmin.copy.email')"
                data-testid="redeem-lookup-copy-email"
                @click="copyValue(lookupResult.used_by_email)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
            <div
              v-if="lookupResult.used_at"
              class="text-xs tabular-nums text-muted"
              data-testid="redeem-lookup-used-at"
            >
              {{ t('subsiteAdmin.finance.redeemLookup.usedAtLabel') }}：{{
                formatSubsiteDateTime(lookupResult.used_at)
              }}
            </div>
          </template>
          <div v-else class="text-xs text-muted">
            {{ t('subsiteAdmin.finance.redeemLookup.notRedeemedYet') }}
          </div>
        </div>

        <!-- Created At -->
        <div class="space-y-1.5 rounded-xl border border-default bg-default/85 p-3">
          <div class="text-[11px] font-medium text-muted">
            {{ t('subsiteAdmin.finance.redeemLookup.createdAtLabel') }}
          </div>
          <div class="text-xs font-medium tabular-nums text-highlighted" data-testid="redeem-lookup-created-at">
            {{ formatSubsiteDateTime(lookupResult.created_at) }}
          </div>
        </div>

        <!-- Expires At -->
        <div class="space-y-1.5 rounded-xl border border-default bg-default/85 p-3">
          <div class="text-[11px] font-medium text-muted">
            {{ t('subsiteAdmin.finance.redeemLookup.expiresAtLabel') }}
          </div>
          <div class="text-xs font-medium tabular-nums text-highlighted" data-testid="redeem-lookup-expires-at">
            {{
              lookupResult.expires_at
                ? formatSubsiteDateTime(lookupResult.expires_at)
                : t('subsiteAdmin.finance.redeemLookup.neverExpires')
            }}
          </div>
        </div>
      </div>

      <div
        v-if="lookupResult.notes"
        class="rounded-xl border border-default/70 bg-default/70 px-3 py-2 text-xs leading-5 text-muted break-words"
        data-testid="redeem-lookup-notes"
      >
        <span class="font-medium text-highlighted">{{ t('subsiteAdmin.finance.redeemLookup.notesLabel') }}：</span>
        {{ lookupResult.notes }}
      </div>
    </div>

    <!-- Neutral Not-Found Empty State -->
    <div
      v-else-if="lookupState === 'not_found'"
      class="flex items-start gap-3 rounded-xl border border-default bg-elevated/45 p-4"
      data-testid="redeem-lookup-result-not-found"
    >
      <div
        class="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-default bg-default text-muted"
      >
        <UIcon name="i-kubai-search-x" class="h-4.5 w-4.5" />
      </div>
      <div class="min-w-0 space-y-0.5">
        <div class="text-sm font-medium text-highlighted">
          {{ t('subsiteAdmin.finance.redeemLookup.notFoundTitle') }}
        </div>
        <p class="text-xs leading-5 text-muted">
          {{ t('subsiteAdmin.finance.redeemLookup.notFoundDescription') }}
        </p>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteUsd,
  type UiBadgeColor,
} from '@/utils/subsiteFormat'
import { subsiteAdminAPI, type SubsiteRedeemCodeLookupItem } from '@/api/subsiteAdmin'

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const codeInput = ref('')
const lookingUp = ref(false)
const validationHint = ref('')
const lookupState = ref<'idle' | 'found' | 'not_found'>('idle')
const lookupResult = ref<SubsiteRedeemCodeLookupItem | null>(null)

const hasQueryOrResult = computed(() => codeInput.value.length > 0 || lookupState.value !== 'idle')
const hasRedeemer = computed(() => {
  const r = lookupResult.value
  if (!r) return false
  return Boolean(r.used_by || r.used_by_email || r.used_by_username || r.used_at)
})

function copyValue(value?: string | null) {
  if (!value) return
  void copyToClipboard(value)
}

function statusColor(status: string): UiBadgeColor {
  switch (status) {
    case 'unused':
      return 'primary'
    case 'used':
      return 'success'
    case 'expired':
      return 'warning'
    default:
      return 'neutral'
  }
}

function statusLabel(status: string): string {
  const known = ['unused', 'used', 'revoked', 'expired']
  if (known.includes(status)) {
    return t(`subsiteAdmin.finance.redeemStatus.${status}`)
  }
  return status
}

function typeColor(type: string): UiBadgeColor {
  switch (type) {
    case 'subsite_bonus':
      return 'success'
    case 'balance':
      return 'info'
    default:
      return 'neutral'
  }
}

function typeLabel(type: string): string {
  const known = ['balance', 'subsite_bonus', 'concurrency', 'subscription', 'invitation']
  if (known.includes(type)) {
    return t(`subsiteAdmin.finance.redeemLookup.types.${type}`)
  }
  return t('subsiteAdmin.finance.redeemLookup.types.other')
}

let lookupRequestSeq = 0

function handleInputChange() {
  if (validationHint.value) {
    validationHint.value = ''
  }
  if (lookupState.value !== 'idle' || lookupResult.value !== null || lookingUp.value) {
    lookupRequestSeq += 1
    lookingUp.value = false
    lookupState.value = 'idle'
    lookupResult.value = null
  }
}

function handleClear() {
  lookupRequestSeq += 1
  lookingUp.value = false
  codeInput.value = ''
  validationHint.value = ''
  lookupState.value = 'idle'
  lookupResult.value = null
}

async function handleLookup() {
  const trimmed = codeInput.value.trim()
  if (!trimmed) {
    validationHint.value = t('subsiteAdmin.finance.redeemLookup.emptyInputHint')
    return
  }
  const reqSeq = ++lookupRequestSeq
  validationHint.value = ''
  lookupState.value = 'idle'
  lookupResult.value = null
  lookingUp.value = true
  try {
    const res = await subsiteAdminAPI.lookupRedeemCode(trimmed)
    if (reqSeq !== lookupRequestSeq) return
    if (res.found && res.redeem_code) {
      lookupResult.value = res.redeem_code
      lookupState.value = 'found'
    } else {
      lookupResult.value = null
      lookupState.value = 'not_found'
    }
  } catch (error) {
    if (reqSeq !== lookupRequestSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (reqSeq === lookupRequestSeq) {
      lookingUp.value = false
    }
  }
}
</script>

<template>
  <div class="crypto-shared-config space-y-5 min-w-0 max-w-full" data-testid="crypto-shared-address-card">
    <UFormField
      :label="t('admin.crypto.sharedAddress.enabled')"
      :description="t('admin.crypto.sharedAddress.enabledHint')"
      class="flex items-center justify-between gap-4"
    >
      <USwitch
        :model-value="modelValue.enabled"
        data-testid="shared-address-enabled"
        :aria-label="t('admin.crypto.sharedAddress.enabled')"
        :ui="{ base: 'cursor-pointer' }"
        @update:model-value="onToggleEnabled"
      />
    </UFormField>

    <UAlert
      color="warning"
      variant="subtle"
      icon="i-lucide-shield-alert"
      :title="t('admin.crypto.sharedAddress.securityWarningTitle')"
      :description="t('admin.crypto.sharedAddress.securityWarningDesc')"
      data-testid="shared-address-security-warning"
    />

    <UAlert
      v-if="missingRpcChains.length > 0"
      color="warning"
      variant="soft"
      icon="i-lucide-radio-tower"
      :title="t('admin.crypto.sharedAddress.missingRpcTitle')"
      :description="t('admin.crypto.sharedAddress.missingRpcDesc', { chains: missingRpcChains.map(sharedChainLabel).join(' / ') })"
      :actions="[{ label: t('admin.crypto.sharedAddress.openRpcAction'), color: 'neutral', variant: 'outline', onClick: () => emit('open-rpc') }]"
      data-testid="shared-address-missing-rpc"
    />

    <USeparator />

    <div class="space-y-3">
      <div class="flex flex-wrap items-baseline justify-between gap-2">
        <div>
          <p class="text-sm font-semibold text-highlighted">{{ t('admin.crypto.sharedAddress.chainsTitle') }}</p>
          <p class="text-xs text-muted">{{ t('admin.crypto.sharedAddress.chainsDesc') }}</p>
        </div>
        <UBadge :color="enabledCount > 0 ? 'primary' : 'neutral'" variant="subtle" size="xs" class="tabular-nums">
          {{ t('admin.crypto.sharedAddress.chainsEnabledCount', { count: enabledCount }) }}
        </UBadge>
      </div>

      <div class="grid gap-3">
        <div
          v-for="chain in SHARED_SUPPORTED_CHAINS"
          :key="chain.id"
          class="rounded-xl border p-3.5 transition-colors sm:p-4"
          :class="chainState(chain.id).enabled ? 'border-primary/40 bg-primary/[0.03]' : 'border-default bg-elevated/25'"
          :data-testid="`shared-chain-row-${chain.id}`"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex min-w-0 flex-wrap items-center gap-2">
              <USwitch
                :model-value="chainState(chain.id).enabled"
                :data-testid="`shared-chain-toggle-${chain.id}`"
                :aria-label="`${chain.label} ${t('admin.crypto.sharedAddress.chainToggle')}`"
                :ui="{ base: 'cursor-pointer' }"
                @update:model-value="(val: boolean) => setChainEnabled(chain.id, val)"
              />
              <span class="text-sm font-semibold text-highlighted">{{ chain.label }}</span>
              <UBadge
                v-if="chainState(chain.id).enabled"
                :color="hasRpc(chain.id) ? 'success' : 'warning'"
                variant="subtle"
                size="xs"
              >
                {{ t(hasRpc(chain.id) ? 'admin.crypto.sharedAddress.rpcReady' : 'admin.crypto.sharedAddress.rpcMissing') }}
              </UBadge>
            </div>
            <div class="flex flex-wrap items-center gap-3">
              <UCheckbox
                v-for="token in chain.tokens"
                :key="`${chain.id}-${token}`"
                :model-value="chainState(chain.id).tokens.includes(token)"
                :label="token"
                :data-testid="`shared-chain-token-${chain.id}-${token}`"
                :disabled="!chainState(chain.id).enabled"
                @update:model-value="(checked: boolean | 'indeterminate') => toggleChainToken(chain.id, token, checked === true)"
              />
            </div>
          </div>

          <div class="mt-3">
            <UFormField
              :label="t('admin.crypto.sharedAddress.receiveAddressLabel')"
              :error="chainAddressError(chain.id) || false"
            >
              <UInput
                :model-value="chainState(chain.id).receive_address"
                :data-testid="`shared-chain-address-${chain.id}`"
                placeholder="0x..."
                autocomplete="off"
                spellcheck="false"
                class="mt-1 w-full"
                :ui="{ base: 'font-mono text-xs' }"
                @update:model-value="(val: string | number) => setChainAddress(chain.id, String(val))"
              />
            </UFormField>
            <p
              v-if="isSameAsHotWallet(chainState(chain.id).receive_address)"
              class="mt-1 text-xs text-warning"
              :data-testid="`shared-chain-hot-warning-${chain.id}`"
            >
              {{ t('admin.crypto.sharedAddress.sameAsHotWalletWarning') }}
            </p>
            <p
              v-if="chainState(chain.id).enabled && chainState(chain.id).tokens.length === 0"
              class="mt-1 text-xs text-error"
            >
              {{ t('admin.crypto.sharedAddress.tokensRequiredInline') }}
            </p>
          </div>
        </div>
      </div>
    </div>

    <USeparator />

    <div class="space-y-3">
      <div>
        <p class="text-sm font-semibold text-highlighted">{{ t('admin.crypto.sharedAddress.policyTitle') }}</p>
        <p class="text-xs text-muted">{{ t('admin.crypto.sharedAddress.policyDesc') }}</p>
      </div>

      <div class="grid gap-4 sm:grid-cols-2">
        <UFormField
          :label="t('admin.crypto.sharedAddress.minAmount')"
          :description="t('admin.crypto.sharedAddress.minAmountHint')"
          :error="minAmountError || false"
        >
          <UInput
            :model-value="modelValue.min_amount"
            data-testid="shared-min-amount"
            type="number"
            min="0.1"
            max="100000"
            step="0.1"
            class="mt-1 w-full"
            @update:model-value="(val: string | number) => patchField('min_amount', Number(val))"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.maxAmount')"
          :description="t('admin.crypto.sharedAddress.maxAmountHint')"
          :error="maxAmountError || false"
        >
          <UInput
            :model-value="modelValue.max_amount"
            data-testid="shared-max-amount"
            type="number"
            min="0.1"
            max="1000000"
            step="1"
            class="mt-1 w-full"
            @update:model-value="(val: string | number) => patchField('max_amount', Number(val))"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.orderTtlMinutes')"
          :description="t('admin.crypto.sharedAddress.orderTtlMinutesHint')"
        >
          <UInput
            :model-value="modelValue.order_ttl_minutes"
            data-testid="shared-order-ttl"
            type="number"
            min="5"
            max="120"
            step="1"
            class="mt-1 w-full"
            @update:model-value="(val: string | number) => patchField('order_ttl_minutes', Number(val))"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.amountStep')"
          :description="t('admin.crypto.sharedAddress.amountStepHint')"
        >
          <Select
            data-testid="shared-amount-step"
            class="mt-1 w-full"
            :model-value="modelValue.amount_step"
            :options="amountStepOptions"
            :searchable="false"
            :aria-label="t('admin.crypto.sharedAddress.amountStep')"
            @update:model-value="onAmountStepChange"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.maxActiveOrdersPerUser')"
          :description="t('admin.crypto.sharedAddress.maxActiveOrdersPerUserHint')"
        >
          <UInput
            :model-value="modelValue.max_active_orders_per_user"
            data-testid="shared-max-active-orders"
            type="number"
            min="1"
            max="5"
            step="1"
            class="mt-1 w-full"
            @update:model-value="(val: string | number) => patchField('max_active_orders_per_user', Number(val))"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.userCooldownSeconds')"
          :description="t('admin.crypto.sharedAddress.userCooldownSecondsHint')"
        >
          <UInput
            :model-value="modelValue.user_cooldown_seconds"
            data-testid="shared-user-cooldown"
            type="number"
            min="0"
            max="3600"
            step="1"
            class="mt-1 w-full"
            @update:model-value="(val: string | number) => patchField('user_cooldown_seconds', Number(val))"
          />
        </UFormField>

        <UFormField
          :label="t('admin.crypto.sharedAddress.slotReuseCooldownMinutes')"
          :description="t('admin.crypto.sharedAddress.slotReuseCooldownMinutesHint')"
          class="sm:col-span-2"
        >
          <UInput
            :model-value="modelValue.slot_reuse_cooldown_minutes"
            data-testid="shared-slot-cooldown"
            type="number"
            min="5"
            max="120"
            step="1"
            class="mt-1 w-full sm:max-w-xs"
            @update:model-value="(val: string | number) => patchField('slot_reuse_cooldown_minutes', Number(val))"
          />
        </UFormField>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import type {
  CryptoSharedAddressConfig,
  CryptoSharedAmountStep,
  CryptoSharedChainConfig
} from '@/api/admin/crypto'
import {
  SHARED_AMOUNT_STEPS,
  SHARED_SUPPORTED_CHAINS,
  allowedTokensForSharedChain,
  enabledSharedChains,
  isValidNonZeroEvmAddress,
  sharedChainLabel
} from '@/utils/cryptoSharedConfig'

const props = withDefaults(
  defineProps<{
    modelValue: CryptoSharedAddressConfig
    configuredRpcChains?: string[]
    hotWalletEvm?: string
  }>(),
  {
    configuredRpcChains: () => [],
    hotWalletEvm: ''
  }
)

const emit = defineEmits<{
  'update:modelValue': [value: CryptoSharedAddressConfig]
  'open-rpc': []
}>()

const { t } = useI18n()

const amountStepOptions = computed<SelectOption[]>(() =>
  SHARED_AMOUNT_STEPS.map(step => ({
    value: step,
    label: step === '0.01'
      ? `0.01 (${t('admin.crypto.sharedAddress.stepTwoDecimals')})`
      : step === '0.001'
        ? `0.001 (${t('admin.crypto.sharedAddress.stepThreeDecimals')})`
        : `0.0001 (${t('admin.crypto.sharedAddress.stepFourDecimals')})`
  }))
)

const enabledCount = computed(() => enabledSharedChains(props.modelValue).length)

const missingRpcChains = computed(() => {
  if (!props.modelValue.enabled) return []
  const configured = new Set(props.configuredRpcChains)
  return enabledSharedChains(props.modelValue).filter(chain => !configured.has(chain))
})

const minAmountError = computed(() => {
  const n = Number(props.modelValue.min_amount)
  if (!Number.isFinite(n) || n < 0.1 || n > 100000) {
    return t('admin.crypto.sharedAddress.validationMinAmount')
  }
  return ''
})

const maxAmountError = computed(() => {
  const min = Number(props.modelValue.min_amount)
  const max = Number(props.modelValue.max_amount)
  if (!Number.isFinite(max) || max < min || max > 1000000) {
    return t('admin.crypto.sharedAddress.validationMaxAmount')
  }
  return ''
})

function hasRpc(chain: string): boolean {
  return props.configuredRpcChains.includes(chain)
}

function chainState(chain: string): CryptoSharedChainConfig {
  return props.modelValue.chains?.[chain] ?? {
    enabled: false,
    receive_address: '',
    tokens: []
  }
}

function chainAddressError(chain: string): string {
  const entry = chainState(chain)
  const addr = entry.receive_address.trim()
  if (!addr) {
    return entry.enabled ? t('admin.crypto.sharedAddress.addressRequiredInline') : ''
  }
  if (!isValidNonZeroEvmAddress(addr)) {
    return t('admin.crypto.sharedAddress.addressInvalidInline')
  }
  return ''
}

function isSameAsHotWallet(address: string): boolean {
  const hot = props.hotWalletEvm.trim().toLowerCase()
  const addr = address.trim().toLowerCase()
  return Boolean(hot && addr && isValidNonZeroEvmAddress(addr) && hot === addr)
}

function cloneConfig(): CryptoSharedAddressConfig {
  const nextChains: Record<string, CryptoSharedChainConfig> = {}
  for (const [k, v] of Object.entries(props.modelValue.chains ?? {})) {
    nextChains[k] = {
      enabled: v.enabled === true,
      receive_address: v.receive_address ?? '',
      tokens: [...(v.tokens ?? [])]
    }
  }
  return {
    ...props.modelValue,
    chains: nextChains
  }
}

function onToggleEnabled(enabled: boolean) {
  const next = cloneConfig()
  next.enabled = enabled === true
  emit('update:modelValue', next)
}

function setChainEnabled(chain: string, enabled: boolean) {
  const next = cloneConfig()
  const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
  const allowed = allowedTokensForSharedChain(chain)
  const defaultTokens = allowed.filter(tk => tk === 'USDT' || tk === 'USDC')
  next.chains[chain] = {
    enabled: enabled === true,
    receive_address: prev.receive_address,
    tokens: enabled && prev.tokens.length === 0 ? (defaultTokens.length ? [...defaultTokens] : [allowed[0]]) : [...prev.tokens]
  }
  emit('update:modelValue', next)
}

function setChainAddress(chain: string, address: string) {
  const next = cloneConfig()
  const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
  next.chains[chain] = {
    ...prev,
    receive_address: address
  }
  emit('update:modelValue', next)
}

function toggleChainToken(chain: string, token: string, checked: boolean) {
  const next = cloneConfig()
  const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
  const allowed = allowedTokensForSharedChain(chain)
  const set = new Set(prev.tokens)
  if (checked) set.add(token)
  else set.delete(token)
  next.chains[chain] = {
    ...prev,
    tokens: allowed.filter(tk => set.has(tk))
  }
  emit('update:modelValue', next)
}

function patchField<K extends keyof CryptoSharedAddressConfig>(
  key: K,
  value: CryptoSharedAddressConfig[K]
) {
  const next = cloneConfig()
  next[key] = value
  emit('update:modelValue', next)
}

function onAmountStepChange(value: unknown) {
  const step: CryptoSharedAmountStep =
    value === '0.001' || value === '0.0001' ? value : '0.01'
  patchField('amount_step', step)
}
</script>

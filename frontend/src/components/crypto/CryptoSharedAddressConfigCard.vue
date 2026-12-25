<template>
  <div class="crypto-shared-config space-y-4 min-w-0 max-w-full" data-testid="crypto-shared-address-card">
    <HintFormField
      :label="t('admin.crypto.sharedAddress.enabled')"
      :hint="t('admin.crypto.sharedAddress.enabledHint')"
      class="flex items-center justify-between gap-4"
    >
      <USwitch
        :model-value="modelValue.enabled"
        data-testid="shared-address-enabled"
        :aria-label="t('admin.crypto.sharedAddress.enabled')"
        :ui="{ base: 'cursor-pointer' }"
        @update:model-value="(val: boolean) => update(next => { next.enabled = val === true })"
      />
    </HintFormField>

    <UAlert
      color="warning"
      variant="subtle"
      icon="i-kubai-shield-alert"
      :title="t('admin.crypto.sharedAddress.securityWarningTitle')"
      :description="t('admin.crypto.sharedAddress.securityWarningDesc')"
      data-testid="shared-address-security-warning"
    />

    <UAlert
      v-if="missingRpcChains.length > 0"
      color="warning"
      variant="soft"
      icon="i-kubai-radio-tower"
      :title="t('admin.crypto.sharedAddress.missingRpcTitle')"
      :description="t('admin.crypto.sharedAddress.missingRpcDesc', { chains: missingRpcChains.map(sharedChainLabel).join(' / ') })"
      :actions="[{ label: t('admin.crypto.sharedAddress.openRpcAction'), color: 'neutral', variant: 'outline', onClick: () => emit('open-rpc') }]"
      data-testid="shared-address-missing-rpc"
    />

    <!-- Compact prompt when mode is off and no chains are configured yet (unmount-on-hide=false preserves DOM) -->
    <div
      v-if="!modelValue.enabled && enabledCount === 0"
      class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-dashed border-default bg-elevated/30 px-3.5 py-2.5"
    >
      <span class="text-xs text-muted">{{ t('admin.crypto.sharedAddress.collapsedPrompt') }}</span>
      <UButton
        color="neutral"
        variant="ghost"
        size="xs"
        :trailing-icon="detailsOpen ? 'i-kubai-chevron-up' : 'i-kubai-chevron-down'"
        :aria-expanded="detailsOpen"
        data-testid="shared-config-details-toggle"
        @click="detailsOpen = !detailsOpen"
      >
        {{ detailsOpen ? t('admin.crypto.sharedAddress.collapseDetails') : t('admin.crypto.sharedAddress.expandDetails') }}
      </UButton>
    </div>

    <UCollapsible v-model:open="detailsOpen" :unmount-on-hide="false">
      <template #content>
        <div class="space-y-5 pt-1">
          <USeparator />

          <div class="space-y-3">
            <div class="flex flex-wrap items-baseline justify-between gap-2">
              <p class="inline-flex items-center text-sm font-semibold text-highlighted">
                <span>{{ t('admin.crypto.sharedAddress.chainsTitle') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.crypto.sharedAddress.chainsDesc')" :aria-label="t('admin.crypto.sharedAddress.chainsTitle')" />
              </p>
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
                      :color="configuredRpcChains.includes(chain.id) ? 'success' : 'warning'"
                      variant="subtle"
                      size="xs"
                    >
                      {{ t(configuredRpcChains.includes(chain.id) ? 'admin.crypto.sharedAddress.rpcReady' : 'admin.crypto.sharedAddress.rpcMissing') }}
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
                  <UFormField :label="t('admin.crypto.sharedAddress.receiveAddressLabel')" :error="chainAddressError(chain.id) || false">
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
            <p class="inline-flex items-center text-sm font-semibold text-highlighted">
              <span>{{ t('admin.crypto.sharedAddress.policyTitle') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.crypto.sharedAddress.policyDesc')" :aria-label="t('admin.crypto.sharedAddress.policyTitle')" />
            </p>

            <div class="grid gap-4 sm:grid-cols-2">
              <template v-for="field in POLICY_FIELDS" :key="field.key">
                <HintFormField
                  :label="t(field.label)"
                  :hint="t(field.hint)"
                  :error="policyError(field.key) || false"
                  :class="field.wide ? 'sm:col-span-2' : ''"
                >
                  <UInput
                    :model-value="modelValue[field.key]"
                    :data-testid="field.testId"
                    type="number"
                    :min="field.min"
                    :max="field.max"
                    :step="field.step"
                    :class="field.wide ? 'mt-1 w-full sm:max-w-xs' : 'mt-1 w-full'"
                    @update:model-value="(val: string | number) => update(next => { next[field.key] = Number(val) })"
                  />
                </HintFormField>
                <HintFormField
                  v-if="field.key === 'order_ttl_minutes'"
                  :label="t('admin.crypto.sharedAddress.amountStep')"
                  :hint="t('admin.crypto.sharedAddress.amountStepHint')"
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
                </HintFormField>
              </template>
            </div>
          </div>
        </div>
      </template>
    </UCollapsible>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import type { CryptoSharedAddressConfig, CryptoSharedAmountStep, CryptoSharedChainConfig } from '@/api/admin/crypto'
import {
  SHARED_AMOUNT_STEPS,
  SHARED_SUPPORTED_CHAINS,
  allowedTokensForSharedChain,
  enabledSharedChains,
  isValidNonZeroEvmAddress,
  sharedChainLabel
} from '@/utils/cryptoSharedConfig'

type NumericPolicyKey =
  | 'min_amount'
  | 'max_amount'
  | 'order_ttl_minutes'
  | 'max_active_orders_per_user'
  | 'user_cooldown_seconds'
  | 'slot_reuse_cooldown_minutes'

const POLICY_FIELDS: Array<{
  key: NumericPolicyKey
  testId: string
  label: string
  hint: string
  min: number
  max: number
  step: number
  wide?: boolean
}> = [
  { key: 'min_amount', testId: 'shared-min-amount', label: 'admin.crypto.sharedAddress.minAmount', hint: 'admin.crypto.sharedAddress.minAmountHint', min: 0.1, max: 100000, step: 0.1 },
  { key: 'max_amount', testId: 'shared-max-amount', label: 'admin.crypto.sharedAddress.maxAmount', hint: 'admin.crypto.sharedAddress.maxAmountHint', min: 0.1, max: 1000000, step: 1 },
  { key: 'order_ttl_minutes', testId: 'shared-order-ttl', label: 'admin.crypto.sharedAddress.orderTtlMinutes', hint: 'admin.crypto.sharedAddress.orderTtlMinutesHint', min: 5, max: 120, step: 1 },
  { key: 'max_active_orders_per_user', testId: 'shared-max-active-orders', label: 'admin.crypto.sharedAddress.maxActiveOrdersPerUser', hint: 'admin.crypto.sharedAddress.maxActiveOrdersPerUserHint', min: 1, max: 5, step: 1 },
  { key: 'user_cooldown_seconds', testId: 'shared-user-cooldown', label: 'admin.crypto.sharedAddress.userCooldownSeconds', hint: 'admin.crypto.sharedAddress.userCooldownSecondsHint', min: 0, max: 3600, step: 1 },
  { key: 'slot_reuse_cooldown_minutes', testId: 'shared-slot-cooldown', label: 'admin.crypto.sharedAddress.slotReuseCooldownMinutes', hint: 'admin.crypto.sharedAddress.slotReuseCooldownMinutesHint', min: 5, max: 120, step: 1, wide: true }
]

const props = withDefaults(
  defineProps<{
    modelValue: CryptoSharedAddressConfig
    configuredRpcChains?: string[]
    hotWalletEvm?: string
  }>(),
  { configuredRpcChains: () => [], hotWalletEvm: '' }
)

const emit = defineEmits<{
  'update:modelValue': [value: CryptoSharedAddressConfig]
  'open-rpc': []
}>()

const { t } = useI18n()

const enabledCount = computed(() => enabledSharedChains(props.modelValue).length)
const detailsOpen = ref(props.modelValue.enabled || enabledCount.value > 0)
watch([() => props.modelValue.enabled, enabledCount], ([en, count]) => {
  if (en || count > 0) detailsOpen.value = true
})

const STEP_LABELS: Record<CryptoSharedAmountStep, string> = {
  '0.01': 'admin.crypto.sharedAddress.stepTwoDecimals',
  '0.001': 'admin.crypto.sharedAddress.stepThreeDecimals',
  '0.0001': 'admin.crypto.sharedAddress.stepFourDecimals'
}

const amountStepOptions = computed<SelectOption[]>(() =>
  SHARED_AMOUNT_STEPS.map(step => ({ value: step, label: `${step} (${t(STEP_LABELS[step])})` }))
)

const missingRpcChains = computed(() => {
  if (!props.modelValue.enabled) return []
  const configured = new Set(props.configuredRpcChains)
  return enabledSharedChains(props.modelValue).filter(chain => !configured.has(chain))
})

function policyError(key: NumericPolicyKey): string {
  const min = Number(props.modelValue.min_amount)
  if (key === 'min_amount') {
    return !Number.isFinite(min) || min < 0.1 || min > 100000 ? t('admin.crypto.sharedAddress.validationMinAmount') : ''
  }
  if (key === 'max_amount') {
    const max = Number(props.modelValue.max_amount)
    return !Number.isFinite(max) || max < min || max > 1000000 ? t('admin.crypto.sharedAddress.validationMaxAmount') : ''
  }
  if (key === 'order_ttl_minutes') {
    const ttl = Number(props.modelValue.order_ttl_minutes)
    return !Number.isFinite(ttl) || ttl < 5 || ttl > 120 ? t('admin.crypto.sharedAddress.validationTtl') : ''
  }
  if (key === 'max_active_orders_per_user') {
    const maxActive = Number(props.modelValue.max_active_orders_per_user)
    return !Number.isFinite(maxActive) || maxActive < 1 || maxActive > 5 ? t('admin.crypto.sharedAddress.validationMaxActive') : ''
  }
  if (key === 'user_cooldown_seconds') {
    const cooldown = Number(props.modelValue.user_cooldown_seconds)
    return !Number.isFinite(cooldown) || cooldown < 0 || cooldown > 3600 ? t('admin.crypto.sharedAddress.validationUserCooldown') : ''
  }
  if (key === 'slot_reuse_cooldown_minutes') {
    const slotCooldown = Number(props.modelValue.slot_reuse_cooldown_minutes)
    return !Number.isFinite(slotCooldown) || slotCooldown < 5 || slotCooldown > 120 ? t('admin.crypto.sharedAddress.validationSlotCooldown') : ''
  }
  return ''
}

function chainState(chain: string): CryptoSharedChainConfig {
  return props.modelValue.chains?.[chain] ?? { enabled: false, receive_address: '', tokens: [] }
}

function chainAddressError(chain: string): string {
  const entry = chainState(chain)
  const addr = entry.receive_address.trim()
  if (!addr) return entry.enabled ? t('admin.crypto.sharedAddress.addressRequiredInline') : ''
  return isValidNonZeroEvmAddress(addr) ? '' : t('admin.crypto.sharedAddress.addressInvalidInline')
}

function isSameAsHotWallet(address: string): boolean {
  const hot = props.hotWalletEvm.trim().toLowerCase()
  const addr = address.trim().toLowerCase()
  return Boolean(hot && addr && isValidNonZeroEvmAddress(addr) && hot === addr)
}

function update(mutator: (next: CryptoSharedAddressConfig) => void) {
  const chains: Record<string, CryptoSharedChainConfig> = {}
  for (const [k, v] of Object.entries(props.modelValue.chains ?? {})) {
    chains[k] = { enabled: v.enabled === true, receive_address: v.receive_address ?? '', tokens: [...(v.tokens ?? [])] }
  }
  const next: CryptoSharedAddressConfig = { ...props.modelValue, chains }
  mutator(next)
  emit('update:modelValue', next)
}

function setChainEnabled(chain: string, enabled: boolean) {
  update(next => {
    const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
    const allowed = allowedTokensForSharedChain(chain)
    const defaults = allowed.filter(tk => tk === 'USDT' || tk === 'USDC')
    next.chains[chain] = {
      enabled: enabled === true,
      receive_address: prev.receive_address,
      tokens: enabled && prev.tokens.length === 0 ? (defaults.length ? [...defaults] : [allowed[0]]) : [...prev.tokens]
    }
  })
}

function setChainAddress(chain: string, address: string) {
  update(next => {
    const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
    next.chains[chain] = { ...prev, receive_address: address }
  })
}

function toggleChainToken(chain: string, token: string, checked: boolean) {
  update(next => {
    const prev = next.chains[chain] ?? { enabled: false, receive_address: '', tokens: [] }
    const set = new Set(prev.tokens)
    if (checked) set.add(token)
    else set.delete(token)
    next.chains[chain] = { ...prev, tokens: allowedTokensForSharedChain(chain).filter(tk => set.has(tk)) }
  })
}

function onAmountStepChange(value: unknown) {
  const step: CryptoSharedAmountStep = value === '0.001' || value === '0.0001' ? value : '0.01'
  update(next => { next.amount_step = step })
}
</script>

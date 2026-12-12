<template>
  <!-- API Key / Bedrock / Cloudflare / Vertex QuotaLimitCard -->
  <div v-if="showQuotaCard && quotaLimitsState" class="pb-3">
    <QuotaLimitCard
      :hint="quotaCardHint"
      :totalLimit="quotaLimitsState.quotaLimit"
      :dailyLimit="quotaLimitsState.quotaDailyLimit"
      :weeklyLimit="quotaLimitsState.quotaWeeklyLimit"
      :dailyResetMode="quotaLimitsState.dailyResetMode"
      :dailyResetHour="quotaLimitsState.dailyResetHour"
      :weeklyResetMode="quotaLimitsState.weeklyResetMode"
      :weeklyResetDay="quotaLimitsState.weeklyResetDay"
      :weeklyResetHour="quotaLimitsState.weeklyResetHour"
      :resetTimezone="quotaLimitsState.resetTimezone"
      :quotaNotifyGlobalEnabled="quotaNotifyGlobalEnabled"
      :quotaNotifyDailyEnabled="notifyState.daily.enabled"
      :quotaNotifyDailyThreshold="notifyState.daily.threshold"
      :quotaNotifyDailyThresholdType="notifyState.daily.thresholdType"
      :quotaNotifyWeeklyEnabled="notifyState.weekly.enabled"
      :quotaNotifyWeeklyThreshold="notifyState.weekly.threshold"
      :quotaNotifyWeeklyThresholdType="notifyState.weekly.thresholdType"
      :quotaNotifyTotalEnabled="notifyState.total.enabled"
      :quotaNotifyTotalThreshold="notifyState.total.threshold"
      :quotaNotifyTotalThresholdType="notifyState.total.thresholdType"
      @update:totalLimit="quotaLimitsState.quotaLimit = $event"
      @update:dailyLimit="quotaLimitsState.quotaDailyLimit = $event"
      @update:weeklyLimit="quotaLimitsState.quotaWeeklyLimit = $event"
      @update:dailyResetMode="quotaLimitsState.dailyResetMode = $event"
      @update:dailyResetHour="quotaLimitsState.dailyResetHour = $event"
      @update:weeklyResetMode="quotaLimitsState.weeklyResetMode = $event"
      @update:weeklyResetDay="quotaLimitsState.weeklyResetDay = $event"
      @update:weeklyResetHour="quotaLimitsState.weeklyResetHour = $event"
      @update:resetTimezone="quotaLimitsState.resetTimezone = $event"
      @update:quotaNotifyDailyEnabled="notifyState.daily.enabled = $event"
      @update:quotaNotifyDailyThreshold="notifyState.daily.threshold = $event"
      @update:quotaNotifyDailyThresholdType="notifyState.daily.thresholdType = $event"
      @update:quotaNotifyWeeklyEnabled="notifyState.weekly.enabled = $event"
      @update:quotaNotifyWeeklyThreshold="notifyState.weekly.threshold = $event"
      @update:quotaNotifyWeeklyThresholdType="notifyState.weekly.thresholdType = $event"
      @update:quotaNotifyTotalEnabled="notifyState.total.enabled = $event"
      @update:quotaNotifyTotalThreshold="notifyState.total.threshold = $event"
      @update:quotaNotifyTotalThresholdType="notifyState.total.thresholdType = $event"
    />
  </div>

  <!-- Anthropic OAuth / SetupToken Quota Control -->
  <div v-if="showOAuthQuotaControl && oauthQuotaState">
    <!-- Window Cost Limit -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.windowCost.label')"
      :hint="t('admin.accounts.quotaControl.windowCost.hint')"
      :on="oauthQuotaState.windowCostEnabled"
      :summary="
        oauthQuotaState.windowCostEnabled
          ? [
              oauthQuotaState.windowCostLimit != null
                ? `${t('admin.accounts.quotaControl.windowCost.limit')} ${oauthQuotaState.windowCostLimit}`
                : '',
              oauthQuotaState.windowCostStickyReserve != null
                ? `${t('admin.accounts.quotaControl.windowCost.stickyReserve')} ${oauthQuotaState.windowCostStickyReserve}`
                : ''
            ]
              .filter(Boolean)
              .join(' · ')
          : ''
      "
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.windowCostEnabled" />
      </template>
      <template #fields>
        <div v-if="oauthQuotaState.windowCostEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <HintFormField
            :label="t('admin.accounts.quotaControl.windowCost.limit')"
            :hint="t('admin.accounts.quotaControl.windowCost.limitHint')"
          >
            <div class="relative">
              <span class="absolute left-3 top-1/2 -translate-y-1/2 text-muted">$</span>
              <UInput
                v-model.number="oauthQuotaState.windowCostLimit"
                type="number"
                min="0"
                step="1"
                :placeholder="t('admin.accounts.quotaControl.windowCost.limitPlaceholder')"
                class="w-full"
              />
            </div>
          </HintFormField>
          <HintFormField
            :label="t('admin.accounts.quotaControl.windowCost.stickyReserve')"
            :hint="t('admin.accounts.quotaControl.windowCost.stickyReserveHint')"
          >
            <div class="relative">
              <span class="absolute left-3 top-1/2 -translate-y-1/2 text-muted">$</span>
              <UInput
                v-model.number="oauthQuotaState.windowCostStickyReserve"
                type="number"
                min="0"
                step="1"
                :placeholder="t('admin.accounts.quotaControl.windowCost.stickyReservePlaceholder')"
                class="w-full"
              />
            </div>
          </HintFormField>
        </div>
      </template>
    </SettingRow>

    <!-- Session Limit -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.sessionLimit.label')"
      :hint="t('admin.accounts.quotaControl.sessionLimit.hint')"
      :on="oauthQuotaState.sessionLimitEnabled"
      :summary="
        oauthQuotaState.sessionLimitEnabled
          ? [
              oauthQuotaState.maxSessions != null
                ? `${t('admin.accounts.quotaControl.sessionLimit.maxSessions')} ${oauthQuotaState.maxSessions}`
                : '',
              oauthQuotaState.sessionIdleTimeout != null
                ? `${t('admin.accounts.quotaControl.sessionLimit.idleTimeout')} ${oauthQuotaState.sessionIdleTimeout} ${t('common.minutes')}`
                : ''
            ]
              .filter(Boolean)
              .join(' · ')
          : ''
      "
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.sessionLimitEnabled" />
      </template>
      <template #fields>
        <div
          v-if="oauthQuotaState.sessionLimitEnabled"
          class="grid grid-cols-1 gap-3 sm:grid-cols-2"
        >
          <HintFormField
            :label="t('admin.accounts.quotaControl.sessionLimit.maxSessions')"
            :hint="t('admin.accounts.quotaControl.sessionLimit.maxSessionsHint')"
          >
            <UInput
              v-model.number="oauthQuotaState.maxSessions"
              type="number"
              min="1"
              step="1"
              :placeholder="t('admin.accounts.quotaControl.sessionLimit.maxSessionsPlaceholder')"
              class="w-full"
            />
          </HintFormField>
          <HintFormField
            :label="t('admin.accounts.quotaControl.sessionLimit.idleTimeout')"
            :hint="t('admin.accounts.quotaControl.sessionLimit.idleTimeoutHint')"
          >
            <div class="relative">
              <UInput
                v-model.number="oauthQuotaState.sessionIdleTimeout"
                type="number"
                min="1"
                step="1"
                :placeholder="t('admin.accounts.quotaControl.sessionLimit.idleTimeoutPlaceholder')"
                class="w-full"
              />
              <span class="absolute right-3 top-1/2 -translate-y-1/2 text-muted">{{
                t('common.minutes')
              }}</span>
            </div>
          </HintFormField>
        </div>
      </template>
    </SettingRow>

    <!-- RPM Limit -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.rpmLimit.label')"
      :hint="t('admin.accounts.quotaControl.rpmLimit.hint')"
      :on="oauthQuotaState.rpmLimitEnabled"
      :summary="
        oauthQuotaState.rpmLimitEnabled && oauthQuotaState.baseRpm != null
          ? `${t('admin.accounts.quotaControl.rpmLimit.baseRpm')} ${oauthQuotaState.baseRpm}`
          : ''
      "
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.rpmLimitEnabled" />
      </template>
      <template #fields>
        <div v-if="oauthQuotaState.rpmLimitEnabled" class="space-y-3">
          <HintFormField
            :label="t('admin.accounts.quotaControl.rpmLimit.baseRpm')"
            :hint="t('admin.accounts.quotaControl.rpmLimit.baseRpmHint')"
          >
            <UInput
              v-model.number="oauthQuotaState.baseRpm"
              type="number"
              min="1"
              max="1000"
              step="1"
              :placeholder="t('admin.accounts.quotaControl.rpmLimit.baseRpmPlaceholder')"
              class="w-full"
            />
          </HintFormField>

          <div>
            <label class="mb-1.5 block text-sm font-medium text-default">{{
              t('admin.accounts.quotaControl.rpmLimit.strategy')
            }}</label>
            <div class="flex gap-1 rounded-lg bg-elevated p-1">
              <UButton
                :color="oauthQuotaState.rpmStrategy === 'tiered' ? 'primary' : 'neutral'"
                :variant="oauthQuotaState.rpmStrategy === 'tiered' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="oauthQuotaState.rpmStrategy = 'tiered'"
              >
                <div class="text-center">
                  <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyTiered') }}</div>
                  <div class="mt-0.5 text-[10px] opacity-70">
                    {{ t('admin.accounts.quotaControl.rpmLimit.strategyTieredHint') }}
                  </div>
                </div>
              </UButton>
              <UButton
                :color="oauthQuotaState.rpmStrategy === 'sticky_exempt' ? 'primary' : 'neutral'"
                :variant="oauthQuotaState.rpmStrategy === 'sticky_exempt' ? 'solid' : 'ghost'"
                size="sm"
                block
                class="flex-1"
                type="button"
                @click="oauthQuotaState.rpmStrategy = 'sticky_exempt'"
              >
                <div class="text-center">
                  <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExempt') }}</div>
                  <div class="mt-0.5 text-[10px] opacity-70">
                    {{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExemptHint') }}
                  </div>
                </div>
              </UButton>
            </div>
          </div>

          <HintFormField
            v-if="oauthQuotaState.rpmStrategy === 'tiered'"
            :label="t('admin.accounts.quotaControl.rpmLimit.stickyBuffer')"
            :hint="t('admin.accounts.quotaControl.rpmLimit.stickyBufferHint')"
          >
            <UInput
              v-model.number="oauthQuotaState.rpmStickyBuffer"
              type="number"
              min="1"
              step="1"
              :placeholder="t('admin.accounts.quotaControl.rpmLimit.stickyBufferPlaceholder')"
              class="w-full"
            />
          </HintFormField>
        </div>
      </template>
    </SettingRow>

    <!-- User Message Queue Mode -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')"
      :hint="t('admin.accounts.quotaControl.rpmLimit.userMsgQueueHint')"
      :on="oauthQuotaState.userMsgQueueMode !== ''"
      :summary="
        umqModeOptions.find((option) => option.value === oauthQuotaState?.userMsgQueueMode)?.label ??
        ''
      "
      :persistent-summary="true"
    >
      <template #control>
        <div
          class="inline-flex flex-wrap justify-end gap-0.5 rounded-2xl bg-accented p-0.5"
          role="group"
          :aria-label="t('admin.accounts.quotaControl.rpmLimit.userMsgQueue')"
        >
          <UButton
            v-for="opt in umqModeOptions"
            :key="opt.value"
            :color="oauthQuotaState.userMsgQueueMode === opt.value ? 'primary' : 'neutral'"
            :variant="oauthQuotaState.userMsgQueueMode === opt.value ? 'soft' : 'ghost'"
            :aria-pressed="oauthQuotaState.userMsgQueueMode === opt.value"
            class="rounded-full whitespace-nowrap"
            size="xs"
            type="button"
            @click="oauthQuotaState.userMsgQueueMode = opt.value"
          >{{ opt.label }}</UButton>
        </div>
      </template>
    </SettingRow>

    <!-- TLS Fingerprint -->
    <SettingRow
      v-if="allowTLSFingerprint"
      :label="t('admin.accounts.quotaControl.tlsFingerprint.label')"
      :hint="t('admin.accounts.quotaControl.tlsFingerprint.hint')"
      :on="oauthQuotaState.tlsFingerprintEnabled"
      :summary="
        oauthQuotaState.tlsFingerprintEnabled
          ? tlsFingerprintProfiles.find(
              (profile) => profile.id === oauthQuotaState?.tlsFingerprintProfileId
            )?.name ?? t('admin.accounts.quotaControl.tlsFingerprint.defaultProfile')
          : ''
      "
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.tlsFingerprintEnabled" />
      </template>
      <template #fields>
        <div v-if="oauthQuotaState.tlsFingerprintEnabled">
          <Select
            v-model="oauthQuotaState.tlsFingerprintProfileId"
            :options="[
              { value: null, label: t('admin.accounts.quotaControl.tlsFingerprint.defaultProfile') },
              ...(tlsFingerprintProfiles.length > 0
                ? [{ value: -1, label: t('admin.accounts.quotaControl.tlsFingerprint.randomProfile') }]
                : []),
              ...tlsFingerprintProfiles.map((p) => ({ value: p.id, label: p.name }))
            ]"
          />
        </div>
      </template>
    </SettingRow>

    <!-- Session ID Masking -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.sessionIdMasking.label')"
      :hint="t('admin.accounts.quotaControl.sessionIdMasking.hint')"
      :on="oauthQuotaState.sessionIdMaskingEnabled"
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.sessionIdMaskingEnabled" />
      </template>
    </SettingRow>

    <!-- Cache TTL Override -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.cacheTTLOverride.label')"
      :hint="t('admin.accounts.quotaControl.cacheTTLOverride.hint')"
      :on="oauthQuotaState.cacheTTLOverrideEnabled"
      :summary="
        oauthQuotaState.cacheTTLOverrideEnabled ? oauthQuotaState.cacheTTLOverrideTarget : ''
      "
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.cacheTTLOverrideEnabled" />
      </template>
      <template #fields>
        <div v-if="oauthQuotaState.cacheTTLOverrideEnabled">
          <label class="mb-1.5 block text-xs font-medium text-default">
            {{ t('admin.accounts.quotaControl.cacheTTLOverride.target') }}
            <HelpTooltip
              trigger="auto"
              :aria-label="t('admin.accounts.quotaControl.cacheTTLOverride.target')"
            >
              <span class="block">{{
                t('admin.accounts.quotaControl.cacheTTLOverride.targetHint')
              }}</span>
            </HelpTooltip>
          </label>
          <Select
            v-model="oauthQuotaState.cacheTTLOverrideTarget"
            :options="[
              { value: '5m', label: '5m' },
              { value: '1h', label: '1h' }
            ]"
          />
        </div>
      </template>
    </SettingRow>

    <!-- Custom Base URL Relay -->
    <SettingRow
      :label="t('admin.accounts.quotaControl.customBaseUrl.label')"
      :hint="t('admin.accounts.quotaControl.customBaseUrl.hint')"
      :on="oauthQuotaState.customBaseUrlEnabled"
      :summary="oauthQuotaState.customBaseUrlEnabled ? oauthQuotaState.customBaseUrl : ''"
    >
      <template #control>
        <Toggle v-model="oauthQuotaState.customBaseUrlEnabled" />
      </template>
      <template #fields>
        <div v-if="oauthQuotaState.customBaseUrlEnabled">
          <UInput
            v-model="oauthQuotaState.customBaseUrl"
            type="text"
            :placeholder="t('admin.accounts.quotaControl.customBaseUrl.urlHint')"
            class="w-full"
          />
        </div>
      </template>
    </SettingRow>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import QuotaLimitCard from '@/components/account/QuotaLimitCard.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import type { useQuotaNotifyState } from '@/composables/useQuotaNotifyState'
import type {
  AccountQuotaLimitsState,
  AnthropicOAuthQuotaState
} from './useAccountFormPayload'

type QuotaNotifyStateMap = ReturnType<typeof useQuotaNotifyState>['state']

const props = withDefaults(
  defineProps<{
    showQuotaCard?: boolean
    quotaCardHint?: string
    quotaLimits?: AccountQuotaLimitsState
    quotaNotifyGlobalEnabled?: boolean
    quotaNotifyState?: QuotaNotifyStateMap
    showOAuthQuotaControl?: boolean
    oauthQuota?: AnthropicOAuthQuotaState
    allowTLSFingerprint?: boolean
    tlsFingerprintProfiles?: Array<{ id: number; name: string }>
  }>(),
  {
    showQuotaCard: false,
    quotaCardHint: '',
    quotaNotifyGlobalEnabled: false,
    showOAuthQuotaControl: false,
    allowTLSFingerprint: false,
    tlsFingerprintProfiles: () => []
  }
)

const { t } = useI18n()

const quotaLimitsState = computed(() => props.quotaLimits)
const oauthQuotaState = computed(() => props.oauthQuota)

const fallbackNotifyState: QuotaNotifyStateMap = {
  daily: { enabled: null, threshold: null, thresholdType: null },
  weekly: { enabled: null, threshold: null, thresholdType: null },
  total: { enabled: null, threshold: null, thresholdType: null }
}
const notifyState = computed(() => props.quotaNotifyState ?? fallbackNotifyState)

const umqModeOptions = computed(() => [
  { value: '', label: t('admin.accounts.quotaControl.rpmLimit.umqModeOff') },
  { value: 'throttle', label: t('admin.accounts.quotaControl.rpmLimit.umqModeThrottle') },
  { value: 'serialize', label: t('admin.accounts.quotaControl.rpmLimit.umqModeSerialize') }
])
</script>

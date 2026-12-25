<template>
  <AppLayout>
    <div class="account-ops mx-auto w-full max-w-[1440px] min-w-0 space-y-6">
      <AdminPageHeader :title="t('accountOps.title')" :description="t('accountOps.description')">
        <template v-if="remote" #actions>
          <UBadge :color="enabledDraft ? 'success' : 'neutral'" variant="subtle">{{ enabledDraft ? t('accountOps.observing') : t('accountOps.disabled') }}</UBadge>
        </template>
      </AdminPageHeader>
      <!-- Sub-pages (overview / channels / rules / records) as child routes; the global switch and refresh stay on every sub-page. -->
      <PageToolbar>
        <template #left>
          <div class="ops-subnav -mx-1 min-w-0 flex-1 max-sm:mx-0">
            <UNavigationMenu :items="navItems" highlight :aria-label="t('accountOps.pageSections')" data-testid="account-ops-subnav" />
          </div>
        </template>
        <template #right>
          <div class="flex items-center gap-2 text-sm font-medium text-default"><span id="account-ops-enabled-label">{{ t('accountOps.enabled') }}</span>
            <Toggle :model-value="enabledDraft" aria-labelledby="account-ops-enabled-label"
              :disabled="!remote || loading || mutating || globalSaving" class="disabled:cursor-wait disabled:opacity-50"
              data-testid="notifications-enabled" @update:model-value="toggleNotifications" />
          </div>
          <UButton color="neutral" variant="outline" icon="i-kubai-rotate-cw" :loading="loading" :disabled="loading || thresholdLoading || mutating || globalSaving" :label="t('qualityOps.refresh')" @click="() => refresh()" />
        </template>
      </PageToolbar>
      <UAlert v-if="loadError" role="alert" color="warning" variant="subtle" icon="i-kubai-triangle-alert" :description="`${t('accountOps.previousData')} ${loadError}`" />

      <!-- Overview: 4 KPI cards + Burn-Rate Radar Top 5 + pending attention alerts. -->
      <section v-if="activeTab === 'overview' && remote" class="space-y-6" data-testid="account-ops-overview">
        <UPageGrid class="gap-4 sm:grid-cols-2 lg:grid-cols-4 lg:gap-px" data-testid="account-ops-summary">
          <UPageCard variant="subtle" :to="sectionRoutes.channels" :ui="{ container: 'gap-y-1.5', title: 'text-xs font-normal text-muted' }" :title="t('accountOps.enabledChannels')">
            <span class="text-2xl font-semibold tabular-nums text-highlighted">{{ enabledChannelCount }}</span>
          </UPageCard>
          <UPageCard variant="subtle" :to="sectionRoutes.rules" :ui="{ container: 'gap-y-1.5', title: 'text-xs font-normal text-muted' }" :title="t('accountOps.enabledRules')">
            <span class="text-2xl font-semibold tabular-nums text-highlighted">{{ enabledRuleCount }}</span>
          </UPageCard>
          <UPageCard variant="subtle" :to="sectionRoutes.records" :ui="{ container: 'gap-y-1.5', title: 'text-xs font-normal text-muted' }" :title="t('accountOps.loadedPending')">
            <span class="text-2xl font-semibold tabular-nums" :class="pendingEventCount ? 'text-warning' : 'text-highlighted'">{{ pendingEventCount }}</span>
          </UPageCard>
          <UPageCard
            variant="subtle"
            :to="{ path: sectionRoutes.rules, query: { filter: 'eta_1h' } }"
            :ui="{ container: 'gap-y-1.5', title: 'text-xs font-normal text-muted' }"
            :title="t('accountOps.etaExhaustingCard')"
            data-testid="account-ops-eta-kpi"
          >
            <div class="flex items-center gap-2">
              <span class="text-2xl font-semibold tabular-nums" :class="exhausting1hCount ? 'text-error' : 'text-highlighted'">{{ exhausting1hCount }}</span>
              <span v-if="exhausting1hCount" class="relative flex size-2.5">
                <span class="absolute inline-flex size-full animate-ping rounded-full bg-error opacity-60" />
                <span class="relative inline-flex size-2.5 rounded-full bg-error" />
              </span>
            </div>
          </UPageCard>
        </UPageGrid>

        <!-- Burn-Rate Radar Top 5 -->
        <div class="space-y-3" data-testid="account-ops-radar">
          <div class="flex items-center justify-between gap-3">
            <h2 class="text-base font-semibold text-highlighted">{{ t('accountOps.etaRadarTitle') }}</h2>
            <UButton color="neutral" variant="link" size="sm" trailing-icon="i-kubai-arrow-right" :to="{ path: sectionRoutes.rules, query: { filter: 'eta_1h' } }" :label="t('accountOps.viewAll')" />
          </div>
          <UPageCard variant="subtle" :ui="{ container: 'p-0 sm:p-0 gap-y-0' }">
            <ul class="divide-y divide-default">
              <li
                v-for="item in radarAccounts"
                :key="item.account_id"
                class="flex flex-wrap items-center justify-between gap-3 px-4 py-3 transition-colors hover:bg-elevated/40"
                data-testid="account-ops-radar-item"
              >
                <div class="min-w-0 flex-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <p class="truncate text-sm font-medium text-highlighted">{{ item.group_name || item.account_name }}</p>
                    <UBadge v-if="item.lowest_tier_notified" color="error" variant="soft" size="xs" class="tabular-nums">
                      {{ t('accountOps.etaTierBadge', { tier: item.lowest_tier_notified }) }}
                    </UBadge>
                  </div>
                  <p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs tabular-nums text-muted">
                    <span>{{ formatRadarBalance(item) }}</span>
                    <span v-if="item.burn_rate_per_min && item.burn_rate_per_min > 0">· {{ formatRadarRate(item) }}</span>
                    <span v-if="item.eta_confidence">· {{ t(`accountOps.etaConfidenceLabels.${item.eta_confidence}`) }}</span>
                  </p>
                </div>
                <div class="flex items-center gap-2.5">
                  <UBadge
                    v-if="item.eta_minutes != null"
                    :color="item.eta_minutes <= 10 ? 'error' : item.eta_minutes <= 30 ? 'warning' : 'neutral'"
                    variant="subtle"
                    size="sm"
                    class="tabular-nums"
                  >
                    {{ item.eta_minutes < 1 ? t('accountOps.etaCriticalNow') : t('accountOps.etaMinutesLeft', { minutes: Math.round(item.eta_minutes) }) }}
                  </UBadge>
                  <UButton
                    color="neutral"
                    variant="outline"
                    size="xs"
                    :label="t('accountOps.etaRadarEdit')"
                    @click="() => openRadarRule(item)"
                  />
                </div>
              </li>
              <li v-if="!radarAccounts.length" class="px-4 py-6 text-center text-sm text-muted">
                {{ t('accountOps.etaRadarEmpty') }}
              </li>
            </ul>
          </UPageCard>
        </div>

        <div class="space-y-3" data-testid="account-ops-attention">
          <div class="flex items-center justify-between gap-3">
            <h2 class="text-base font-semibold text-highlighted">{{ t('accountOps.attention') }}</h2>
            <UButton color="neutral" variant="link" size="sm" trailing-icon="i-kubai-arrow-right" :to="sectionRoutes.records" data-testid="account-ops-view-all-records" :label="t('accountOps.viewAll')" />
          </div>
          <UPageCard variant="subtle" :ui="{ container: 'p-0 sm:p-0 gap-y-0' }">
            <ul class="divide-y divide-default">
              <li v-for="event in attentionEvents" :key="eventKey(event)" class="flex flex-wrap items-center justify-between gap-3 px-4 py-3" data-testid="account-ops-attention-item">
                <div class="min-w-0">
                  <p class="truncate text-sm font-medium text-highlighted">{{ event.group_name || event.account_name }}</p>
                  <p class="mt-0.5 text-xs text-muted">#{{ event.account_id }} · {{ t(`accountOps.${event.kind}`) }} · {{ date(event.first_seen) }}</p>
                </div>
                <UBadge :color="event.state === 'failed' ? 'error' : 'warning'" variant="subtle" size="sm">{{ t(`accountOps.states.${event.state}`) }}</UBadge>
              </li>
              <li v-if="!attentionEvents.length" class="px-4 py-6 text-center text-sm text-muted">{{ t('accountOps.noAttention') }}</li>
            </ul>
          </UPageCard>
        </div>
      </section>

      <section v-if="activeTab === 'records'" id="ops-panel-records" class="space-y-4" data-testid="account-ops-records">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex flex-wrap items-center gap-1.5">
            <UInput v-model="query" icon="i-kubai-search" class="w-56" :placeholder="t('accountOps.search')" :aria-label="t('accountOps.search')" />
            <USelect v-model="kind" :items="kindItems" class="min-w-36" :aria-label="t('accountOps.alertTypes')" />
            <USelect v-model="phase" :items="phaseItems" class="min-w-28" :aria-label="t('accountOps.eventPhase')" />
          </div>
          <HelpTooltip :content="t('accountOps.recordsOnceHint')" />
        </div>
        <UAlert v-if="remote?.dropped_signals || remote?.storage_failures" role="alert" color="warning" variant="subtle" :description="t('accountOps.captureIssue')" />
        <div class="overflow-x-auto" data-testid="account-events-scroll" :aria-busy="loading">
          <UTable v-if="filteredEvents.length" :data="filteredEvents" :columns="eventColumns" class="min-w-[760px]" :ui="tableUi">
            <template #account-cell="{ row }">
              <div data-testid="notification-record">
                <p class="font-medium text-highlighted">{{ row.original.group_name || row.original.account_name }}</p>
                <p class="mt-1 text-xs text-muted">#{{ row.original.account_id }} · {{ t(`accountOps.${row.original.kind}`) }}</p>
              </div>
            </template>
            <template #phase-cell="{ row }">
              <UBadge
                :color="row.original.phase === 'recovery' ? 'success' : row.original.kind === 'balance_eta' ? ((row.original.details?.tier ?? 60) <= 10 ? 'error' : 'warning') : row.original.phase === 'remind' ? 'info' : 'warning'"
                variant="subtle"
                size="sm"
              >
                {{ row.original.kind === 'balance_eta' && row.original.details?.tier
                  ? t('accountOps.etaTierBadge', { tier: row.original.details.tier })
                  : t(row.original.phase ? `accountOps.phases.${row.original.phase}` : 'accountOps.failureSignal') }}
              </UBadge>
            </template>
            <template #value-cell="{ row }">
              <div class="text-xs tabular-nums text-default">
                <template v-if="row.original.kind === 'balance_eta'">
                  {{ row.original.details?.balance }} {{ row.original.details?.unit }}
                  <span v-if="row.original.details?.eta_minutes != null" class="mt-1 block text-muted">
                    {{ t('accountOps.etaMinutesLeft', { minutes: Math.round(row.original.details.eta_minutes) }) }}
                    <template v-if="row.original.details?.burn_rate_per_min"> · {{ row.original.details.burn_rate_per_min }} {{ row.original.details.unit }}/m</template>
                  </span>
                  <span v-if="row.original.details?.skipped_tiers?.length" class="mt-0.5 block text-warning">
                    {{ t('accountOps.etaSkippedTiers', { tiers: row.original.details.skipped_tiers.join('/') }) }}
                  </span>
                </template>
                <template v-else-if="row.original.kind === 'balance_threshold'">{{ row.original.details?.balance }} {{ row.original.details?.unit }}<span class="mt-1 block text-muted">{{ t('accountOps.thresholdValue') }} {{ row.original.details?.threshold }} {{ row.original.details?.unit }}</span></template>
                <template v-else-if="row.original.kind === 'quota_threshold'">{{ row.original.details?.used_percent }}% · {{ row.original.details?.window }}<span class="mt-1 block text-muted">{{ t('accountOps.thresholdValue') }} {{ row.original.details?.threshold_percent }}%</span></template>
                <template v-else>HTTP {{ row.original.http_status }}<span class="mt-1 block text-muted">{{ t(`accountOps.signals.${row.original.signal}`) }}</span></template>
              </div>
            </template>
            <template #occurredAt-cell="{ row }">
              <span class="whitespace-nowrap text-xs tabular-nums text-muted">{{ date(row.original.first_seen) }}</span>
            </template>
            <template #mailStatus-cell="{ row }">
              <p class="whitespace-nowrap text-xs" :class="row.original.state === 'failed' ? 'text-error' : row.original.state === 'sent' ? 'text-success' : 'text-muted'">
                {{ t(row.original.notification_enabled === false ? 'accountOps.policyRecord' : `accountOps.states.${row.original.state}`) }}
              </p>
              <p v-if="row.original.state === 'failed'" class="mt-1 text-xs text-muted">
                {{ t(row.original.attempts < 3 ? 'accountOps.retryAt' : 'accountOps.retryStopped', { time: date(row.original.next_send_at) }) }}
              </p>
            </template>
            <template #deliveryDetails-cell="{ row }">
              <AccountOpsDeliveryDetails :deliveries="row.original.deliveries" />
            </template>
          </UTable>
        </div>
        <div v-if="!filteredEvents.length" class="flex min-h-64 flex-col items-center justify-center gap-2 p-8 text-center">
          <UIcon name="i-kubai-bell" class="size-8 text-dimmed" />
          <p class="text-sm text-highlighted">{{ t(loading ? 'common.loading' : events.length ? 'accountOps.noMatchingRecords' : 'accountOps.empty') }}</p>
          <p class="max-w-lg text-xs leading-5 text-muted">{{ t('accountOps.recordsEmptyHint') }}</p>
          <div class="mt-1 flex flex-wrap justify-center gap-2">
            <UButton color="neutral" variant="outline" :to="sectionRoutes.channels" :label="t('accountOps.notificationChannels')" />
            <UButton color="neutral" variant="outline" :to="sectionRoutes.rules" :label="t('accountOps.accountRules')" />
          </div>
        </div>
        <div class="flex items-center justify-between gap-3 border-t border-default pt-3 text-xs text-muted">
          <span>{{ t('accountOps.noRawErrors') }}</span>
          <UButton v-if="hasMore" variant="link" size="xs" :disabled="loadingMore" :label="t(loadingMore ? 'common.loading' : 'qualityOps.loadMore')" @click="() => more()" />
        </div>
      </section>

      <!-- Channels sub-page -->
      <section v-if="activeTab === 'channels' && remote" id="ops-panel-channels" class="space-y-8">
        <AccountOpsAdminChannels :config="remote.config" :status="remote.admin_defaults" :smtp-configured="remote.smtp_configured"
          :busy="loading || mutating || globalSaving" :testing-id="testingId" @toggle="toggleAdminChannel" @test="testAdminChannel" />
        <div class="space-y-3" data-testid="account-ops-channels">
          <div class="flex flex-wrap items-end justify-between gap-3">
            <div class="flex items-center gap-1.5">
              <h2 class="text-base font-semibold text-highlighted">{{ t('accountOps.customChannels') }}</h2>
              <HelpTooltip :content="t('accountOps.channelSummaryHint')" />
            </div>
            <UButton color="neutral" variant="outline" icon="i-kubai-plus" :disabled="!canAddChannel" data-testid="account-ops-add-channel" :label="t('accountOps.addChannel')" @click="showAddChannel = true" />
          </div>
          <UPageCard variant="subtle" :ui="{ container: 'p-0 sm:p-0 gap-y-0' }">
            <ul class="divide-y divide-default">
              <li v-if="remote.config.recipient" class="flex flex-wrap items-center justify-between gap-3 px-4 py-3" data-testid="account-ops-email-channel">
                <div class="min-w-0">
                  <p class="truncate text-sm font-medium text-highlighted" :title="remote.config.email_name || t('accountOps.providers.email')">{{ remote.config.email_name || t('accountOps.providers.email') }}</p>
                  <p class="mt-0.5 truncate text-xs text-muted">{{ remote.config.email_name ? `${t('accountOps.providers.email')} · ` : '' }}{{ remote.config.recipient }}</p>
                </div>
                <div class="flex items-center gap-2">
                  <UBadge color="neutral" variant="subtle" size="sm">{{ t(remote.config.recipient ? 'accountOps.channelConfigured' : 'accountOps.channelUnconfigured') }}</UBadge>
                  <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-pencil" data-testid="edit-email-channel" :label="t('common.edit')" @click="showEmail = true" />
                  <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-trash" :disabled="mutating" data-testid="delete-email-channel" :aria-label="t('common.delete')" :title="t('common.delete')" @click="() => removeEmail()" />
                </div>
              </li>
              <li v-for="(hook, index) in remote.config.webhooks" :key="hook.id" class="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div class="min-w-0">
                  <p class="truncate text-sm font-medium text-highlighted" :title="hook.name || `${t(`accountOps.providers.${hook.provider}`)} ${index + 1}`">{{ hook.name || `${t(`accountOps.providers.${hook.provider}`)} ${index + 1}` }}</p>
                  <p class="mt-0.5 text-xs text-muted">{{ hook.name ? `${t(`accountOps.providers.${hook.provider}`)} · ` : '' }}{{ t(hook.url_configured ? 'accountOps.credentialSaved' : 'accountOps.channelUnconfigured') }}</p>
                </div>
                <div class="flex items-center gap-2">
                  <UBadge :color="hook.enabled ? 'success' : 'neutral'" variant="subtle" size="sm">{{ t(hook.enabled ? 'accountOps.channelEnabled' : 'accountOps.channelDisabled') }}</UBadge>
                  <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-send" :disabled="!hook.url_configured || !!testingId" :data-testid="`account-ops-webhook-test-${hook.id}`" :label="t(testingId === hook.id ? 'common.loading' : 'accountOps.testRobot')" @click="() => testWebhook(hook.id)" />
                  <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-pencil" :data-testid="`edit-webhook-${hook.id}`" :label="t('common.edit')" @click="() => editWebhook(hook)" />
                  <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-trash" :aria-label="t('common.delete')" :title="t('common.delete')" @click="() => removeWebhook(hook.id)" />
                </div>
              </li>
              <li v-if="!remote.config.recipient && !(remote.config.webhooks?.length)" class="px-4 py-6 text-center text-sm text-muted">
                {{ t('accountOps.channelUnconfigured') }}
              </li>
            </ul>
          </UPageCard>
        </div>
      </section>

      <!-- Rules sub-page: global repeat/ETA controls visible above the fold (no longer hidden in collapse) -->
      <section v-if="activeTab === 'rules' && remote" id="ops-panel-rules" class="space-y-5 sm:space-y-8">
        <div class="flex flex-wrap items-center justify-between gap-3 max-sm:flex-nowrap max-sm:items-start" data-testid="account-ops-groups">
          <div class="min-w-0">
            <h2 class="text-base font-semibold text-highlighted">{{ t('accountOps.accountGroups') }}</h2>
            <p class="mt-1 text-sm text-muted max-sm:text-xs/5">{{ t('accountOps.accountGroupsSummary', { count: accountGroups.length }) }}</p>
          </div>
          <UButton color="neutral" variant="outline" icon="i-kubai-pencil" class="shrink-0 max-sm:min-h-10" :disabled="thresholdLoading || mutating" data-testid="edit-account-groups" :label="t('common.edit')" @click="showGroupDialog = true" />
        </div>

        <AccountOpsRuleList
          ref="ruleList"
          :accounts="thresholdAccounts"
          :groups="accountGroups"
          :config="remote.config"
          :loading="thresholdLoading"
          :ready="thresholdReady"
          :error="thresholdError"
          :busy="mutating"
          :initial-filter="initialRuleFilter"
          @batch-edit="batchAccounts = $event"
          @edit-group="showGroupDialog = true"
          @toggle="toggleGroup"
        >
          <template #global-settings>
            <AccountOpsGlobalSettings
              :config="remote.config"
              :disabled="mutating"
              @saving="globalSaving = $event"
              @saved="acceptConfig"
              @error="app.showError"
            />
          </template>
        </AccountOpsRuleList>
      </section>
      <template v-if="remote && auth.user">
        <AccountOpsBatchRuleDialog :show="batchAccounts.length > 0" :accounts="batchAccounts" :config="remote.config" @close="batchAccounts = []"
          @saved="acceptBatchConfig" @error="app.showError" />
        <AccountOpsAddChannelDialog :show="showAddChannel" :email-configured="!!remote.config.recipient"
          :webhook-count="robotCount" :encryption-configured="remote.encryption_key_configured === true"
          @close="showAddChannel = false" @select="addChannel" />
        <AccountOpsWebhookDialog :show="showWebhook" :hook="editingHook" :initial-provider="editingProvider" :encryption-configured="remote.encryption_key_configured === true"
          :testing-id="testingId" @close="showWebhook = false" @saved="acceptConfig" @error="app.showError" @test="testWebhook" />
        <AccountOpsEmailDialog :show="showEmail" :config="remote.config" :smtp-configured="remote.smtp_configured"
          @close="showEmail = false" @saved="acceptConfig" @error="app.showError" />
        <AccountOpsGroupDialog :show="showGroupDialog" :groups="accountGroups" :accounts="thresholdAccounts"
          @close="showGroupDialog = false" @saved="acceptGroupConfig" @error="app.showError" />
      </template>
    </div>
    <TotpStepUpDialog :controller="stepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import type { NavigationMenuItem, TableColumn } from '@nuxt/ui'
import { useI18n } from 'vue-i18n'
import { storeToRefs } from 'pinia'
import { useAccountOpsStore } from '@/stores/accountOps'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import { accountOpsMessages } from '@/components/admin/operations/accountOpsMessages'
import Toggle from '@/components/common/Toggle.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import AccountOpsRuleList from '@/components/admin/operations/AccountOpsRuleList.vue'
import AccountOpsBatchRuleDialog from '@/components/admin/operations/AccountOpsBatchRuleDialog.vue'
import AccountOpsDeliveryDetails from '@/components/admin/operations/AccountOpsDeliveryDetails.vue'
import AccountOpsWebhookDialog from '@/components/admin/operations/AccountOpsWebhookDialog.vue'
import AccountOpsEmailDialog from '@/components/admin/operations/AccountOpsEmailDialog.vue'
import AccountOpsAdminChannels from '@/components/admin/operations/AccountOpsAdminChannels.vue'
import AccountOpsAddChannelDialog from '@/components/admin/operations/AccountOpsAddChannelDialog.vue'
import AccountOpsGlobalSettings from '@/components/admin/operations/AccountOpsGlobalSettings.vue'
import AccountOpsGroupDialog from '@/components/admin/operations/AccountOpsGroupDialog.vue'
import { getAccountOpsSettings, saveAccountOpsNotificationSettings, getAccountOpsEvents, getAccountOpsThresholdAccounts, getAccountOpsThresholdGroups, testAccountOpsWebhook, testAccountOpsAdminChannel, saveAccountOpsRuleGroups, deleteAccountOpsWebhook } from '@/api/admin/accountOps'
import type { AccountOpsConfig, AccountOpsEvent, AccountOpsThresholdAccount, AccountOpsWebhook, AccountOpsWebhookProvider, AccountOpsGroup, AccountOpsRuleBatchGroup } from '@/api/admin/accountOps'
import { extractApiErrorMessage } from '@/utils/apiError'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
type AccountOpsSection = 'overview' | 'channels' | 'rules' | 'records'
// The router passes the sub-page (/admin/account-ops, /channels, /rules, /records); all four share this instance and its data.
const props = withDefaults(defineProps<{ section?: AccountOpsSection }>(), { section: 'overview' })
const route = useRoute()
const { t } = useI18n({ useScope: 'local', messages: accountOpsMessages }), auth = useAuthStore(), app = useAppStore()
// Channel credential writes (recipient / webhook / test / delete) are step-up guarded by the backend.
const stepUp = useStepUp()
const { remote, events, hasMore } = storeToRefs(useAccountOpsStore())
const activeTab = computed<AccountOpsSection>(() => props.section)
const sectionRoutes: Record<AccountOpsSection, string> = { overview: '/admin/account-ops', channels: '/admin/account-ops/channels', rules: '/admin/account-ops/rules', records: '/admin/account-ops/records' }
const initialRuleFilter = computed<'all' | 'eta_1h' | 'warning' | 'unknown' | 'unconfigured'>(() => {
  const f = typeof route?.query?.filter === 'string' ? route.query.filter : 'all'
  return (['all', 'eta_1h', 'warning', 'unknown', 'unconfigured'].includes(f) ? f : 'all') as 'all' | 'eta_1h' | 'warning' | 'unknown' | 'unconfigured'
})
const navItems = computed<NavigationMenuItem[]>(() => [
  { label: t('accountOps.overviewTab'), icon: 'i-kubai-layout-dashboard', to: sectionRoutes.overview, exact: true, active: activeTab.value === 'overview' },
  { label: t('accountOps.notificationChannels'), icon: 'i-kubai-send', to: sectionRoutes.channels, active: activeTab.value === 'channels' },
  { label: t('accountOps.accountRules'), icon: 'i-kubai-list-checks', to: sectionRoutes.rules, active: activeTab.value === 'rules' },
  { label: t('accountOps.recordsTab'), icon: 'i-kubai-bell', to: sectionRoutes.records, active: activeTab.value === 'records' }
])
const loading = ref(false), loadingMore = ref(false), mutating = ref(false)
const thresholdAccounts = ref<AccountOpsThresholdAccount[]>([]), thresholdLoading = ref(false), thresholdReady = ref(false), thresholdError = ref('')
const accountGroups = ref<AccountOpsGroup[]>([]), showGroupDialog = ref(false)
const enabledDraft = ref(false), globalSaving = ref(false), showAddChannel = ref(false)
const robotCount = computed(() => (remote.value?.config.webhooks?.length ?? 0) + (remote.value?.config.use_admin_bark ? 1 : 0))
const canAddChannel = computed(() => !!remote.value && (!remote.value.config.recipient || (robotCount.value < 5 && remote.value.encryption_key_configured === true)))
const loadError = ref('')
const enabledChannelCount = computed(() => (remote.value?.config.use_admin_email || remote.value?.config.recipient ? 1 : 0) + (remote.value?.config.use_admin_bark ? 1 : 0) + (remote.value?.config.webhooks ?? []).filter(h => h.enabled).length)
const enabledRuleCount = computed(() => [...(remote.value?.config.balance_thresholds ?? []), ...(remote.value?.config.quota_thresholds ?? [])].filter(r => r.enabled).length)
const pendingEventCount = computed(() => events.value.filter(e => ['pending', 'sending', 'failed'].includes(e.state)).length)
const exhausting1hCount = computed(() => thresholdAccounts.value.filter(a => a.type === 'apikey' && a.eta_minutes != null && Number.isFinite(a.eta_minutes) && a.eta_minutes <= 60).length)
const isBelowThreshold = (item: AccountOpsThresholdAccount): boolean => {
  if (item.type !== 'apikey' || item.balance_status !== 'ok' || item.balance == null) return false
  const rule = (remote.value?.config.balance_thresholds ?? []).find(r => r.enabled && r.account_id === item.account_id && r.unit === item.unit)
  return !!rule && item.balance <= rule.threshold
}
const radarAccounts = computed(() => {
  return [...thresholdAccounts.value]
    .filter(a => a.type === 'apikey' && ((a.eta_minutes != null && a.eta_minutes <= 60) || isBelowThreshold(a) || (a.lowest_tier_notified ?? 0) > 0))
    .sort((a, b) => {
      const aLow = isBelowThreshold(a) ? 0 : 1
      const bLow = isBelowThreshold(b) ? 0 : 1
      if (aLow !== bLow) return aLow - bLow
      return (a.eta_minutes ?? 999999) - (b.eta_minutes ?? 999999)
    })
    .slice(0, 5)
})
const formatRadarBalance = (item: AccountOpsThresholdAccount) => {
  const val = item.estimated_balance ?? item.balance
  if (val == null || !Number.isFinite(val)) return '—'
  return item.unit.toUpperCase() === 'USD' ? `$${val.toFixed(2)}` : `${val.toFixed(2)} ${item.unit}`
}
const formatRadarRate = (item: AccountOpsThresholdAccount) => {
  const r = item.burn_rate_per_min ?? 0
  return item.unit.toUpperCase() === 'USD' ? `$${r.toFixed(2)}/m` : `${r.toFixed(2)} ${item.unit}/m`
}
function openRadarRule(item: AccountOpsThresholdAccount) {
  const peers = item.group_id
    ? thresholdAccounts.value.filter(a => a.group_id === item.group_id)
    : [item]
  // Open the rule dialog in place on Overview so selection is preserved without route-change reset.
  batchAccounts.value = peers.length ? peers : [item]
}
// Overview list: the first few alerts still waiting or failed; the records sub-page has the rest.
const attentionEvents = computed(() => events.value.filter(e => ['pending', 'sending', 'failed'].includes(e.state)).slice(0, 5))
watch(() => remote.value?.config.enabled, enabled => { enabledDraft.value = enabled ?? false }, { immediate: true })
const ruleList = ref<InstanceType<typeof AccountOpsRuleList> | null>(null)
const batchAccounts = ref<AccountOpsThresholdAccount[]>([])
watch(thresholdAccounts, accounts => {
  if (!batchAccounts.value.length) return
  const selected = new Set(batchAccounts.value.map(account => account.account_id))
  batchAccounts.value = accounts.filter(account => selected.has(account.account_id))
})
const query = ref(''), kind = ref('all'), phase = ref('all'), alertKinds = ['balance_eta', 'balance_threshold', 'quota_threshold', 'balance_low', 'weekly_quota']
const kindItems = computed(() => [{ value: 'all', label: t('accountOps.allTypes') }, ...alertKinds.map(value => ({ value, label: t(`accountOps.${value}`) }))])
const phaseItems = computed(() => [
  { value: 'all', label: t('accountOps.allPhases') },
  { value: 'alert', label: t('accountOps.phases.alert') },
  { value: 'remind', label: t('accountOps.phases.remind') },
  { value: 'recovery', label: t('accountOps.phases.recovery') }
])
// Records list in the template table style: elevated header row, hairline row borders.
const eventColumns = computed<TableColumn<AccountOpsEvent>[]>(() => [
  { id: 'account', header: t('qualityOps.accounts') },
  { id: 'phase', header: t('accountOps.eventPhase') },
  { id: 'value', header: t('accountOps.eventValue') },
  { id: 'occurredAt', header: t('accountOps.occurredAt') },
  { id: 'mailStatus', header: t('accountOps.mailStatus') },
  { id: 'deliveryDetails', header: t('accountOps.deliveryDetails') }
])
const tableUi = {
  base: 'border-separate border-spacing-0',
  thead: '[&>tr]:bg-elevated [&>tr]:after:content-none',
  tbody: '[&>tr]:last:[&>td]:border-b-0',
  th: 'py-2 text-xs font-medium text-muted first:rounded-l-lg last:rounded-r-lg border-y border-default first:border-l last:border-r',
  td: 'py-3 align-top border-b border-default',
  separator: 'h-0'
}
const editingHook = ref<AccountOpsWebhook|null>(null), editingProvider = ref<AccountOpsWebhookProvider>('custom'), showWebhook = ref(false), showEmail = ref(false), testingId = ref<string|null>(null)
let version = 0, accountsVersion = 0, testSequence = 0, mutationSequence = 0, paginationSequence = 0, eventsPaginated = false, alive = true, pollingOverview = false, pollingAccounts = false, timer: ReturnType<typeof setInterval>|null = null
let remoteSig = '', eventsSig = '', accountsSig = '', groupsSig = ''

function signatureOfAccounts(items: AccountOpsThresholdAccount[]): string {
  return items.map(a => [
    a.account_id, a.account_name, a.group_id ?? '', a.group_name ?? '', a.group_mode ?? '',
    a.platform, a.type, a.unit, a.balance_status, a.balance ?? '', a.key_balance ?? '',
    a.key_unlimited ? 1 : 0, a.wallet_balance ?? '', a.wallet_status ?? '', a.wallet_identity ?? '',
    a.upstream_kind ?? '', a.balance_reason ?? '', a.estimated_balance ?? '', a.burn_rate_per_min ?? '',
    a.burn_rate_5m ?? '', a.burn_rate_15m ?? '', a.burn_rate_probe ?? '', a.eta_minutes ?? '',
    a.eta_confidence ?? '', a.eta_unit_factor ?? '', a.lowest_tier_notified ?? '', a.received_at ?? '',
    a.rate_updated_at ?? '', a.next_alert_at ?? '', a.repeat_count ?? '', a.upstream_alert_enabled ? 1 : 0,
    a.usage_windows.map(w => `${w.window}:${w.status}:${w.used_percent ?? ''}:${w.observed_at ?? ''}:${w.resets_at ?? ''}`).join(',')
  ].join(':')).join('|')
}
function signatureOfGroups(items: AccountOpsGroup[]): string {
  return items.map(g => `${g.id}:${g.name}:${g.provider}:${g.site}:${(g.account_ids ?? []).join(',')}`).join('|')
}
function signatureOfEvents(items: AccountOpsEvent[]): string {
  return items.map(e => `${eventKey(e)}:${e.state}:${e.attempts}:${e.occurrences}:${e.last_seen}:${e.last_sent_at ?? ''}:${Object.keys(e.deliveries ?? {}).map(k => `${k}=${e.deliveries?.[k]?.status}:${e.deliveries?.[k]?.attempts}`).join(',')}`).join('|')
}
function signatureOfRemote(r: NonNullable<typeof remote.value>): string {
  const c = r.config
  return [
    c.enabled ? 1 : 0, c.recipient, c.email_name ?? '', c.use_admin_email ? 1 : 0, c.use_admin_bark ? 1 : 0,
    c.balance_low ? 1 : 0, c.weekly_quota ? 1 : 0, c.cooldown_minutes, c.cooldown_clamped ? 1 : 0, c.eta_enabled === false ? 0 : 1, (c.eta_tiers ?? []).join(','),
    (c.webhooks ?? []).map(h => `${h.id}:${h.provider}:${h.enabled ? 1 : 0}:${h.url_configured ? 1 : 0}:${h.secret_configured ? 1 : 0}:${h.name ?? ''}:${h.message_template ?? ''}`).join(';'),
    (c.balance_thresholds ?? []).map(b => `${b.account_id}:${b.enabled ? 1 : 0}:${b.threshold}:${b.unit}:${b.notify_alert === false ? 0 : 1}:${b.notify_recovery === false ? 0 : 1}:${b.repeat_minutes ?? 30}:${b.eta_enabled === false ? 0 : 1}:${(b.eta_tiers ?? []).join('/')}`).join(';'),
    (c.quota_thresholds ?? []).map(q => `${q.account_id}:${q.enabled ? 1 : 0}:${q.threshold_percent}:${q.window}:${q.notify_alert === false ? 0 : 1}:${q.notify_recovery === false ? 0 : 1}`).join(';'),
    r.smtp_configured ? 1 : 0, r.dropped_signals, r.storage_failures, r.encryption_key_configured ? 1 : 0,
    r.admin_defaults?.email_available ? 1 : 0, r.admin_defaults?.email_masked ?? '', r.admin_defaults?.email_unavailable_reason ?? '',
    r.admin_defaults?.bark_available ? 1 : 0, r.admin_defaults?.bark_configured ? 1 : 0, r.admin_defaults?.bark_enabled ? 1 : 0, r.admin_defaults?.bark_unavailable_reason ?? '',
  ].join('#')
}

const normalize = (c: AccountOpsConfig): AccountOpsConfig => ({
  enabled: c.enabled,
  recipient: c.recipient,
  email_name: c.email_name ?? '',
  use_admin_email: c.use_admin_email ?? false,
  use_admin_bark: c.use_admin_bark ?? false,
  balance_low: c.balance_low,
  weekly_quota: c.weekly_quota,
  cooldown_minutes: c.cooldown_minutes,
  ...(c.cooldown_clamped ? { cooldown_clamped: true } : {}),
  eta_enabled: c.eta_enabled ?? true,
  eta_tiers: c.eta_tiers ? [...c.eta_tiers] : undefined,
  webhooks: (c.webhooks ?? []).map(h => ({ id: h.id, name: h.name, provider: h.provider, enabled: h.enabled, url_configured: h.url_configured === true, secret_configured: h.secret_configured === true, message_template: h.message_template })),
  groups: (c.groups ?? []).map(g => ({ id: g.id, name: g.name, provider: g.provider, site: g.site, account_ids: g.account_ids ? [...g.account_ids] : [] })),
  balance_thresholds: (c.balance_thresholds ?? []).map(r => ({ ...r, notify_alert: r.notify_alert ?? true, notify_recovery: r.notify_recovery ?? true })),
  quota_thresholds: (c.quota_thresholds ?? []).map(r => ({ ...r, notify_alert: r.notify_alert ?? true, notify_recovery: r.notify_recovery ?? true })),
})
const eventKey = (e: AccountOpsEvent) => e.id ?? `${e.account_id}:${e.kind}:${e.phase??'legacy'}:${e.first_seen}`
const filteredEvents = computed(()=>events.value.filter(e=>(kind.value==='all'||kind.value===e.kind)&&(phase.value==='all'||phase.value===(e.phase??'alert'))&&`${e.account_name} ${e.group_name ?? ''} ${e.account_id}`.toLowerCase().includes(query.value.toLowerCase().trim())))
const date = (value: string) => { const d=new Date(value);return Number.isFinite(d.getTime())?d.toLocaleString():'-' }
const message = (e: unknown) => extractApiErrorMessage(e,t('accountOps.saveFailed'))
// Blocked step-up (TOTP disabled / admin API key) cannot be resolved by retrying the request.
const stepUpMessage = (e: unknown) => stepUpBlockReason(e) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN' ? t('stepUp.adminApiKeyForbidden') : t('stepUp.notEnabled')
const actionMessage = (e: unknown) => isStepUpBlocked(e) ? stepUpMessage(e) : message(e)
async function load(silent = false) {
  if (!auth.user || mutating.value || globalSaving.value || (silent && (loading.value || pollingOverview))) return
  const current = ++version
  const startPaginationSequence = paginationSequence
  if (silent) pollingOverview = true; else loading.value = true
  try {
    const [settings, page] = await Promise.allSettled([getAccountOpsSettings(), getAccountOpsEvents()])
    if (!alive || current !== version) return
    const failures: string[] = []
    if (settings.status === 'fulfilled') {
      const nextRemote = { ...settings.value, config: normalize(settings.value.config) }
      const nextSig = signatureOfRemote(nextRemote)
      if (!remote.value || nextSig !== remoteSig) {
        remoteSig = nextSig
        remote.value = nextRemote
      }
    } else failures.push(message(settings.reason))
    if (page.status === 'fulfilled') {
      if (!silent || (!eventsPaginated && paginationSequence === startPaginationSequence)) {
        if (!silent) eventsPaginated = false
        const nextEvSig = signatureOfEvents(page.value.items)
        if (nextEvSig !== eventsSig) {
          eventsSig = nextEvSig
          events.value = page.value.items
        }
        if (hasMore.value !== page.value.has_more) hasMore.value = page.value.has_more
      }
    } else failures.push(message(page.reason))
    const nextError = [...new Set(failures)].join(' · ')
    if (loadError.value !== nextError) loadError.value = nextError
    if (loadError.value && !silent) app.showError(loadError.value)
  } finally {
    if (silent) pollingOverview = false
    else if (alive && current === version) loading.value = false
  }
}
async function refresh() {
  if (mutating.value || globalSaving.value) return
  await Promise.all([load(false), ...(activeTab.value === 'rules' || activeTab.value === 'overview' ? [loadAccounts(false)] : [])])
}
async function loadAccounts(silent = false) {
  if (!auth.user || (silent && (thresholdLoading.value || pollingAccounts))) return
  const current = ++accountsVersion
  if (silent) pollingAccounts = true; else thresholdLoading.value = true
  try {
    const [a, g] = await Promise.all([getAccountOpsThresholdAccounts(), getAccountOpsThresholdGroups()])
    if (alive && current === accountsVersion) {
      const nextASig = signatureOfAccounts(a)
      if (nextASig !== accountsSig) {
        accountsSig = nextASig
        thresholdAccounts.value = a
      }
      const nextGSig = signatureOfGroups(g)
      if (nextGSig !== groupsSig) {
        groupsSig = nextGSig
        accountGroups.value = g
      }
      if (!thresholdReady.value) thresholdReady.value = true
      if (thresholdError.value !== '') thresholdError.value = ''
    }
  } catch (e) {
    if (alive && current === accountsVersion) {
      const nextError = message(e)
      if (thresholdError.value !== nextError) thresholdError.value = nextError
      if (!silent) app.showError(thresholdError.value)
    }
  } finally {
    if (silent) pollingAccounts = false
    else if (alive && current === accountsVersion) thresholdLoading.value = false
  }
}
// Entering the rules sub-page loads the accounts once if the first load has not finished or was reset.
watch(activeTab, tab => { if (tab === 'rules' && !thresholdReady.value && !thresholdLoading.value) void loadAccounts() })
function acceptConfig(config: AccountOpsConfig){
  if(!alive||!auth.user||!remote.value)return
  version++;loading.value=false
  const nextRemote={...remote.value,config:normalize(config)}
  remoteSig=signatureOfRemote(nextRemote)
  remote.value=nextRemote
  app.showSuccess(t('accountOps.settingsSaved'))
}
function acceptGroupConfig(config: AccountOpsConfig){showGroupDialog.value=false;acceptConfig(config);void loadGroups()}
async function loadGroups(){try{const groups=await getAccountOpsThresholdGroups();if(alive){groupsSig=signatureOfGroups(groups);accountGroups.value=groups}}catch(e){if(alive)app.showError(message(e))}}
function acceptBatchConfig(config: AccountOpsConfig){acceptConfig(config);ruleList.value?.clearSelection()}
function editWebhook(hook:AccountOpsWebhook|null, provider: AccountOpsWebhookProvider = 'custom'){editingHook.value=hook;editingProvider.value=provider;showWebhook.value=true}
function addChannel(provider: 'email'|'webhook'|'bark') {
  if (!remote.value) return
  if (provider === 'email') {
    if (remote.value.config.recipient) return
    showEmail.value = true
  } else {
    if (remote.value.encryption_key_configured !== true || robotCount.value >= 5) return
    editWebhook(null, provider === 'bark' ? 'bark' : 'custom')
  }
  showAddChannel.value = false
}
async function removeEmail(){await mutate(()=>stepUp.run(()=>saveAccountOpsNotificationSettings({recipient:'',email_name:''})))}
async function mutate(action:()=>Promise<AccountOpsConfig>){
  if(mutating.value)return
  const current=++mutationSequence
  mutating.value=true
  try{
    const c=await action()
    if(alive&&current===mutationSequence)acceptConfig(c)
  }catch(e){
    if(!alive||current!==mutationSequence)return
    if(isStepUpCancelled(e))return
    app.showError(actionMessage(e))
  }finally{
    if(alive&&current===mutationSequence)mutating.value=false
  }
}
async function toggleNotifications(enabled: boolean) {
  enabledDraft.value = enabled
  await mutate(() => saveAccountOpsNotificationSettings({ enabled: enabledDraft.value }))
  enabledDraft.value = remote.value?.config.enabled ?? false
}
async function toggleGroup(_group:AccountOpsGroup, accounts:AccountOpsThresholdAccount[], enabled:boolean){
  if (!remote.value) return
  const groups: AccountOpsRuleBatchGroup[] = []
  const apiKeys = accounts.filter(account => account.type === 'apikey')
  const oauth = accounts.filter(account => account.type === 'oauth')
  if (apiKeys.length) groups.push({ account_ids: apiKeys.map(account => account.account_id), rule: { metric: 'balance' as const, enabled, enabled_only: true } })
  if (oauth.length) groups.push({ account_ids: oauth.map(account => account.account_id), rule: { metric: 'quota' as const, enabled, enabled_only: true } })
  if (groups.length) await mutate(() => saveAccountOpsRuleGroups(groups))
}
async function removeWebhook(id:string){await mutate(()=>stepUp.run(()=>deleteAccountOpsWebhook(id)))}
async function toggleAdminChannel(channel: 'email' | 'bark', enabled: boolean) {
  await mutate(() => stepUp.run(() => saveAccountOpsNotificationSettings(channel === 'email' ? { use_admin_email: enabled } : { use_admin_bark: enabled })))
}
async function testAdminChannel(channel: 'email' | 'bark') {
  await testChannel(`admin-${channel}`, () => testAccountOpsAdminChannel(channel))
}
async function testWebhook(id: string) {
  await testChannel(id, () => testAccountOpsWebhook(id))
}
async function testChannel(id: string, action: () => Promise<unknown>){
  if(testingId.value)return
  const current=++testSequence
  testingId.value=id
  try{
    await stepUp.run(action)
    if(alive&&current===testSequence)app.showSuccess(t('accountOps.testSuccess'))
  }catch(e){
    if(!alive||current!==testSequence)return
    if(isStepUpCancelled(e))return
    app.showError(actionMessage(e))
  }finally{
    if(alive&&current===testSequence)testingId.value=null
  }
}
async function more(){if(loadingMore.value||loading.value)return;const current=version, sequence=++paginationSequence;loadingMore.value=true;try{const p=await getAccountOpsEvents(events.value.length);if(alive&&current===version){const merged=new Map([...events.value,...p.items].map(e=>[eventKey(e),e]));events.value=[...merged.values()];eventsSig=signatureOfEvents(events.value);hasMore.value=p.has_more;eventsPaginated=true}}catch(e){if(alive&&current===version)app.showError(message(e))}finally{if(alive&&sequence===paginationSequence)loadingMore.value=false}}
watch(()=>auth.user?`${auth.user.id}:${auth.user.role}`:'',()=>{version++;accountsVersion++;testSequence++;mutationSequence++;paginationSequence++;eventsPaginated=false;remoteSig=eventsSig=accountsSig=groupsSig='';loading.value=loadingMore.value=mutating.value=thresholdLoading.value=false;pollingOverview=pollingAccounts=false;thresholdAccounts.value=[];accountGroups.value=[];thresholdReady.value=false;showWebhook.value=showEmail.value=showAddChannel.value=showGroupDialog.value=false;testingId.value=null;enabledDraft.value=globalSaving.value=false;batchAccounts.value=[];loadError.value=''},{flush:'sync'})
onMounted(()=>{void load(false);void loadAccounts(false);timer=setInterval(()=>{if(document.visibilityState==='visible'&&!loadingMore.value&&!mutating.value&&!globalSaving.value){void load(true);if(activeTab.value==='rules'||activeTab.value==='overview')void loadAccounts(true)}},30000)})
onBeforeUnmount(()=>{alive=false;pollingOverview=pollingAccounts=false;version++;accountsVersion++;testSequence++;mutationSequence++;paginationSequence++;stepUp.onCancel();if(timer)clearInterval(timer)})
</script>

<style scoped>
/* The subnav is teleported into the toolbar. Keep all four routes visible. */
@media (max-width: 639px) {
  .ops-subnav :deep(nav > div) { width: 100%; }
  .ops-subnav :deep([data-slot='list']) {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    align-items: stretch;
  }
  .ops-subnav :deep([data-slot='item']) { padding-block: 0; }
  .ops-subnav :deep([data-slot='link']) {
    justify-content: center;
    height: 100%;
    min-height: 44px;
    padding-inline: 0.25rem;
    font-size: 0.8125rem;
  }
  .ops-subnav :deep([data-slot='link']::after) { bottom: 0; }
  .ops-subnav :deep([data-slot='linkLeadingIcon']) { display: none; }
  .ops-subnav :deep([data-slot='linkLabel']) { white-space: normal; text-align: center; }
  .ops-subnav:lang(en) :deep([data-slot='list']) { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>

<template>
  <!-- UDashboardSearch: opened by the sidebar's UDashboardSearchButton or Ctrl/⌘ K
       (its own shortcut, also while typing). Pages the visitor may open, then the theme. -->
  <UDashboardSearch
    v-model:open="open"
    v-model:search-term="query"
    :groups="groups"
    :color-mode="false"
    :preserve-group-order="true"
    :fuse="{ resultLimit: 100 }"
    :title="t('common.search')"
    :content="{ onCloseAutoFocus: restorePageSearch }"
    :placeholder="t('commandPalette.placeholder')"
    :ui="{
      modal: 'console-palette rounded-2xl max-sm:top-4 max-sm:translate-y-0 max-sm:max-h-[calc(100dvh-2rem)] max-sm:w-[calc(100vw-2rem)] sm:max-w-2xl sm:h-[32rem]',
      root: 'flex-1',
      input: '[&>input]:max-sm:pe-28',
      content: 'flex-1 pb-[max(0.5rem,env(safe-area-inset-bottom))]',
      group: 'p-2',
      label: 'px-2 py-2 text-muted font-medium',
      item: 'min-h-11 sm:min-h-10 items-center gap-3 px-2.5 before:rounded-lg',
      itemLabelSuffix: 'text-xs text-primary',
      itemTrailingHighlightedIcon: 'text-primary',
      empty: 'my-auto',
    }"
  >
    <template #close>
      <div ref="searchControls" class="flex items-center gap-1">
        <UButton
          v-if="query"
          color="neutral"
          variant="ghost"
          icon="i-kubai-circle-x"
          class="size-11 sm:size-9 justify-center rounded-lg"
          :aria-label="t('commandPalette.clearSearch')"
          data-test="palette-clear-input"
          @click="clearQuery"
        />
        <UButton
          color="neutral"
          variant="ghost"
          icon="i-kubai-x"
          class="size-11 sm:size-9 justify-center rounded-lg"
          :aria-label="t('common.close')"
          data-test="palette-close"
          @click="open = false"
        />
      </div>
    </template>
    <template #item-leading="{ item, ui }">
      <AgentBrandIcon
        v-if="item.brandIcon"
        :icon-key="String(item.brandIcon)"
        size="inherit"
        inherit-color
        data-slot="itemLeadingIcon"
        :class="ui.itemLeadingIcon({ active: item.active })"
      />
      <UIcon
        v-else-if="item.icon"
        :name="item.icon"
        data-slot="itemLeadingIcon"
        :class="ui.itemLeadingIcon({ active: item.active })"
      />
    </template>
    <template #empty>
      <div class="flex flex-col items-center gap-2 px-4 py-8 text-center" data-testid="command-palette-empty">
        <UIcon name="i-kubai-search-x" class="size-6 text-dimmed" aria-hidden="true" />
        <p class="max-w-full text-sm font-medium text-default [overflow-wrap:anywhere]">
          {{ uiT('commandPalette.noMatch', { searchTerm: query }) }}
        </p>
        <p class="text-xs text-muted text-pretty">
          {{ t('commandPalette.emptyHint') }}
        </p>
        <UButton
          v-if="query"
          type="button"
          color="neutral"
          variant="outline"
          class="mt-1 h-10 rounded-xl px-4"
          data-testid="command-palette-clear"
          @click="clearQuery"
        >
          {{ t('commandPalette.clearSearch') }}
        </UButton>
      </div>
    </template>
    <template #footer>
      <div
        class="hidden flex-wrap items-center justify-between gap-x-3 gap-y-2 bg-muted/50 px-4 py-3 text-xs text-muted sm:flex"
        data-testid="command-palette-footer"
      >
        <div class="flex flex-wrap items-center gap-3">
          <span class="inline-flex items-center gap-1">
            <UKbd value="↑" size="sm" />
            <UKbd value="↓" size="sm" />
            <span>{{ t('commandPalette.shortcuts.navigate') }}</span>
          </span>
          <span class="inline-flex items-center gap-1">
            <UKbd value="enter" size="sm" />
            <span>{{ t('commandPalette.shortcuts.select') }}</span>
          </span>
          <span class="inline-flex items-center gap-1">
            <UKbd value="escape" size="sm" />
            <span>{{ t('commandPalette.shortcuts.close') }}</span>
          </span>
        </div>
        <div class="hidden flex-wrap items-center gap-3 sm:flex">
          <span class="inline-flex items-center gap-1">
            <UKbd value="meta" size="sm" />
            <UKbd value="K" size="sm" />
            <span>{{ t('commandPalette.shortcuts.palette') }}</span>
          </span>
          <span class="inline-flex items-center gap-1">
            <UKbd value="D" size="sm" />
            <span>{{ t('commandPalette.shortcuts.theme') }}</span>
          </span>
          <span v-if="hasPageSearchInput" class="inline-flex items-center gap-1">
            <UKbd value="/" size="sm" />
            <span>{{ t('commandPalette.shortcuts.pageSearch') }}</span>
          </span>
        </div>
      </div>
    </template>
  </UDashboardSearch>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { CommandPaletteGroup, CommandPaletteItem } from '@nuxt/ui'
import { useLocale } from '@nuxt/ui/composables/useLocale'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
import { useSubsiteOwnerAccess } from '@/composables/useSubsiteOwnerAccess'
import { useSubsiteApplicationAccess } from '@/composables/useSubsiteApplicationAccess'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import { getOperationsPages, useOperationsNavigation } from '@/components/admin/operations/opsNavigation'
import { THEME_MODE_OPTIONS, useSiteColorMode, type ThemeMode } from '@/composables/useSiteTheme'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'

const { t } = useI18n()
const { t: uiT } = useLocale()
const router = useRouter()
const auth = useAuthStore()
const app = useAppStore()
const adminSettings = useAdminSettingsStore()
const { canUseBatchImage } = useBatchImageAccess()
const { ownsSubsite } = useSubsiteOwnerAccess()
const { subsiteAppOwns, subsiteAppPending } = useSubsiteApplicationAccess()
const operationsNavigation = useOperationsNavigation()
const colorMode = useSiteColorMode()
const open = ref(false)
const query = ref('')
const searchControls = ref<HTMLElement | null>(null)

function clearQuery() {
  query.value = ''
  searchControls.value?.closest('[data-slot="input"]')?.querySelector('input')?.focus()
}

const hasPageSearchInput = ref(false)

type PartnerSearchModule = typeof import('./consolePartnerSearchEntries')
const partnerSearchModule = shallowRef<PartnerSearchModule | null>(null)
let partnerSearchLoadPromise: Promise<PartnerSearchModule> | null = null

const canLoadPartnerSearchEntries = computed(() => {
  const isSubsite = Boolean(app.isSubsite || (app.subsiteId ?? 0) > 0)
  return !isSubsite && !auth.isSubsiteUser && isFeatureFlagEnabled(FeatureFlags.subsite)
})

watch(
  canLoadPartnerSearchEntries,
  (allowed) => {
    if (!allowed || partnerSearchModule.value || partnerSearchLoadPromise) return
    partnerSearchLoadPromise = import('./consolePartnerSearchEntries')
      .then((mod) => {
        partnerSearchModule.value = mod
        return mod
      })
      .finally(() => {
        partnerSearchLoadPromise = null
      })
  },
  { immediate: true },
)

interface Destination {
  path: string
  label: string
  icon?: string
  brandIcon?: string
  group: 'admin' | 'personal' | 'settings'
  /** Extra search terms (brand names, aliases) that are not part of the label. */
  keywords?: string[]
}

// The same permission and feature-flag rules as AppSidebar; only the presentation changed.
const destinations = computed((): Destination[] => {
  const isSubsite = Boolean(app.isSubsite || (app.subsiteId ?? 0) > 0)
  const isTenantIsolated = isSubsite || auth.isSubsiteUser
  const isMainSiteUser = !isTenantIsolated
  const affiliateEnabledForUser =
    !isSubsite && auth.isSubsiteUser
      ? auth.user?.tenant_profile?.affiliate_enabled === true
      : isFeatureFlagEnabled(FeatureFlags.affiliate)
  const availableChannelsEnabledForUser =
    !isTenantIsolated && isFeatureFlagEnabled(FeatureFlags.availableChannels)
  const invoiceEnabledForUser = isFeatureFlagEnabled(FeatureFlags.invoice)
  const subsiteFeatureEnabled = isFeatureFlagEnabled(FeatureFlags.subsite)
  const ownsSubsiteResolved = subsiteFeatureEnabled && isMainSiteUser && (ownsSubsite.value || subsiteAppOwns.value)
  const showSubsiteApply =
    subsiteFeatureEnabled &&
    !auth.isSimpleMode &&
    !auth.isAdminObserver &&
    isMainSiteUser &&
    !ownsSubsiteResolved &&
    (isFeatureFlagEnabled(FeatureFlags.subsiteSelfApply) || subsiteAppPending.value)

  const personal: Destination[] = [
    { path: '/dashboard', label: t('nav.dashboard'), icon: 'i-kubai-layout-dashboard', group: 'personal' },
    { path: '/keys', label: t('nav.apiKeys'), icon: 'i-kubai-key-round', group: 'personal', keywords: ['api key', 'apikey', '密钥', '令牌'] },
    ...(app.cachedPublicSettings?.hide_ccs_import_button !== true
      ? [{ path: '/connect/cc-switch', label: t('nav.connectCcSwitch'), brandIcon: 'ccswitch', group: 'personal' as const, keywords: ['cc switch', 'ccswitch', 'ccs', '接入', '一键导入'] }]
      : []),
    { path: '/connect/magpie', label: t('nav.connectMagpie'), brandIcon: 'magpie', group: 'personal', keywords: ['magpie', 'usemagpie', '接入', '一键导入'] },
    { path: '/connect/claude-code', label: t('nav.connectClaudeCode'), brandIcon: 'claude-code', group: 'personal', keywords: ['claude', 'claude code', 'claude desktop', 'anthropic', '接入'] },
    { path: '/connect/codex', label: t('nav.connectCodex'), brandIcon: 'codex', group: 'personal', keywords: ['codex', 'openai', 'responses', '接入'] },
    { path: '/connect/deepseek-harness', label: t('nav.connectDeepSeekHarness'), brandIcon: 'deepseek-harness', group: 'personal', keywords: ['deepseek', 'dsh', 'harness', '接入'] },
    { path: '/connect/pi', label: t('nav.connectPi'), brandIcon: 'pi', group: 'personal', keywords: ['pi', 'coding agent', '接入'] },
    ...(isFeatureFlagEnabled(FeatureFlags.aiTools)
      ? [{ path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-kubai-frame', group: 'personal' as const, keywords: ['canvas', '无限画布', '画布'] }]
      : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.aiTools) && canUseBatchImage.value ? [{ path: '/batch-image', label: t('nav.batchImage'), icon: 'i-kubai-images', group: 'personal' as const, keywords: ['batch', 'image', '批量生图', '图片'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing', group: 'personal' as const, keywords: ['用量', '使用记录', '消耗', 'tokens'] }] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.teams) ? [{ path: '/teams', label: t('nav.teams'), icon: 'i-kubai-users-round', group: 'personal' as const, keywords: ['team', 'teams', 'workspace', 'members', '团队', '协作', '钱包'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/traffic', label: t('traffic.title'), icon: 'i-kubai-arrow-left-right', group: 'personal' as const, keywords: ['traffic', '流量', '请求'] }] : []),
    ...(!auth.isSimpleMode && availableChannelsEnabledForUser ? [{ path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-kubai-layers', group: 'personal' as const, keywords: ['channels', '可用渠道'] }] : []),
    ...(isFeatureFlagEnabled(FeatureFlags.channelMonitor) ? [{ path: '/monitor', label: t('nav.channelStatus'), icon: 'i-kubai-activity', group: 'personal' as const, keywords: ['monitor', '渠道状态'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/billing', label: t('nav.billing'), icon: 'i-kubai-receipt', group: 'personal' as const, keywords: ['billing', 'orders', '账单', '我的订单', '流水', '充值记录', ...(invoiceEnabledForUser ? ['invoice', '发票', '开票'] : [])] }] : []),
    ...(isFeatureFlagEnabled(FeatureFlags.crypto) ? [{ path: '/deposit', label: t('nav.cryptoDeposit'), icon: 'i-kubai-wallet', group: 'personal' as const, keywords: ['usdt', 'crypto', 'deposit', '链上充值'] }] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.payment) ? [
      { path: '/purchase', label: t('nav.buySubscription'), icon: 'i-kubai-currency-dollar', group: 'personal' as const, keywords: ['recharge', 'payment', '充值中心'] },
    ] : []),
    ...(!auth.isSimpleMode && !isTenantIsolated ? [{ path: '/subscriptions', label: t('nav.mySubscriptions'), icon: 'i-kubai-credit-card', group: 'personal' as const, keywords: ['subscriptions', '我的订阅'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/redeem', label: t('nav.redeem'), icon: 'i-kubai-gift', group: 'personal' as const }] : []),
    ...(!auth.isSimpleMode && affiliateEnabledForUser ? [{ path: '/affiliate', label: t('nav.affiliate'), icon: 'i-kubai-user-plus', group: 'personal' as const, keywords: ['affiliate', 'invite', 'rebate', '邀请返利'] }] : []),
    ...(partnerSearchModule.value
      ? partnerSearchModule.value.buildPersonalPartnerSearchEntries({
          t,
          showOwnerEntry: !auth.isSimpleMode && !auth.isAdminObserver && ownsSubsiteResolved,
          showApplyEntry: showSubsiteApply,
        })
      : []),
    { path: '/tickets', label: t('tickets.title'), icon: 'i-kubai-message-circle', group: 'personal', keywords: ['ticket', 'support', '工单'] },
    { path: '/profile', label: t('nav.profile'), icon: 'i-kubai-user', group: 'personal' },
    { path: '/security', label: t('nav.securityRecords'), icon: 'i-kubai-shield-check', group: 'personal', keywords: ['security', 'login', '安全记录'] },
    ...(isFeatureFlagEnabled(FeatureFlags.modelPlaza) ? [{ path: '/model-plaza?embedded=1', label: t('nav.modelPlaza'), icon: 'i-kubai-layout-grid', group: 'personal' as const, keywords: ['model', 'plaza', '模型广场'] }] : []),
  ]
  if (auth.user?.role !== 'admin') return app.backendModeEnabled ? [] : personal
  if (auth.isAdminObserver) {
    const observerAdmin: Destination[] = [{ path: '/admin/usage', label: t('admin.usage.title'), icon: 'i-kubai-chart-column-increasing', group: 'admin' }]
    return auth.isSimpleMode ? observerAdmin : [...observerAdmin, ...personal]
  }
  const admin: Destination[] = [
    ...operationsNavigation.value.flatMap(area => getOperationsPages([area]).map(item => ({
      path: item.path,
      label: item.path === '/admin/ops-center' ? t('opsCenter.title') : t(item.labelKey),
      icon: area.icon,
      group: 'admin' as const,
      keywords: [
        t('opsCenter.title'),
        t(area.labelKey),
        ...(item.path === '/admin/ops-center' ? [t(item.labelKey), 'ops', 'operations', '运营中心'] : []),
      ],
    }))),
    { path: '/admin/dashboard', label: t('admin.dashboard.title'), icon: 'i-kubai-layout-dashboard', group: 'admin', keywords: ['dashboard', 'admin', '仪表盘', '控制台'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/users', label: t('admin.users.title'), icon: 'i-kubai-users', group: 'admin' as const, keywords: ['users', '用户管理', '用户'] }] : []),
    { path: '/admin/groups', label: t('admin.groups.title'), icon: 'i-kubai-folder', group: 'admin', keywords: ['groups', '分组管理', '分组'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/subscriptions', label: t('nav.subscriptions'), icon: 'i-kubai-credit-card', group: 'admin' as const, keywords: ['subscriptions', '订阅管理'] }] : []),
    { path: '/admin/accounts', label: t('admin.accounts.title'), icon: 'i-kubai-server', group: 'admin', keywords: ['accounts', '账号管理', '账号'] },
    { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-kubai-megaphone', group: 'admin', keywords: ['announcements', '公告', '公告管理'] },
    { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-kubai-message-circle', group: 'admin', keywords: ['tickets', '工单管理', '工单'] },
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-kubai-server', group: 'admin', keywords: ['proxies', 'ip管理', '代理管理'] },
    ...(isFeatureFlagEnabled(FeatureFlags.riskControl) ? [
      { path: '/admin/risk-control', label: t('nav.contentModeration'), icon: 'i-kubai-shield', group: 'admin' as const, keywords: ['risk', 'moderation', '风控', '内容审计', '内容审核'] },
      { path: '/admin/ip-risk', label: t('nav.ipRisk'), icon: 'i-kubai-shield', group: 'admin' as const, keywords: ['ip', 'risk', 'ip风控', 'ip风险'] },
      { path: '/admin/ip-audit', label: t('nav.ipAudit'), icon: 'i-kubai-shield', group: 'admin' as const, keywords: ['ip', 'audit', 'ip审计'] },
      { path: '/admin/prompt-audit', label: t('nav.promptAudit'), icon: 'i-kubai-shield', group: 'admin' as const, keywords: ['prompt', 'audit', '提示词审计'] },
      { path: '/admin/security-penalties', label: t('nav.securityPenalties'), icon: 'i-kubai-shield', group: 'admin' as const, keywords: ['security', 'penalties', '分层安全限制', '安全处罚'] },
    ] : []),
    ...(!auth.isSimpleMode ? [
      { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: 'i-kubai-ticket', group: 'admin' as const, keywords: ['redeem', '兑换码'] },
      { path: '/admin/crypto', label: t('nav.cryptoDeposits'), icon: 'i-kubai-wallet', group: 'admin' as const, keywords: ['crypto', 'usdt', '链上直充', '链上充值'] },
      { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: 'i-kubai-badge-percent', group: 'admin' as const, keywords: ['promo', '优惠码'] },
    ] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.affiliate) ? [
      { path: '/admin/affiliates/invites', label: t('nav.affiliateInviteRecords'), icon: 'i-kubai-user-plus', group: 'admin' as const, keywords: ['affiliate', 'invites', '邀请记录'] },
      { path: '/admin/affiliates/rebates', label: t('nav.affiliateRebateRecords'), icon: 'i-kubai-user-plus', group: 'admin' as const, keywords: ['affiliate', 'rebates', '返利记录'] },
      { path: '/admin/affiliates/transfers', label: t('nav.affiliateTransferRecords'), icon: 'i-kubai-user-plus', group: 'admin' as const, keywords: ['affiliate', 'transfers', '提取记录', '划转记录'] },
    ] : []),
    ...(partnerSearchModule.value
      ? partnerSearchModule.value.buildAdminPartnerSearchEntries({
          t,
          enabled: !auth.isSimpleMode && subsiteFeatureEnabled,
        })
      : []),
    ...(!auth.isSimpleMode ? [{ path: '/admin/teams', label: t('nav.teamManagement'), icon: 'i-kubai-users-round', group: 'admin' as const, keywords: ['team', 'teams', '团队', '团队管理', '钱包'] }] : []),
    ...(!auth.isSimpleMode && adminSettings.paymentEnabled ? [
      { path: '/admin/orders/dashboard', label: t('nav.paymentDashboard'), icon: 'i-kubai-clipboard-list', group: 'admin' as const, keywords: ['payment', 'dashboard', '支付概览', '支付看板'] },
      { path: '/admin/orders', label: t('nav.orderManagement'), icon: 'i-kubai-clipboard-list', group: 'admin' as const, keywords: ['orders', '订单管理'] },
      { path: '/admin/orders/plans', label: t('nav.paymentPlans'), icon: 'i-kubai-clipboard-list', group: 'admin' as const, keywords: ['plans', '订阅套餐', '支付套餐'] },
      ...(!isTenantIsolated && isFeatureFlagEnabled(FeatureFlags.invoice) ? [
        { path: '/admin/orders/invoices', label: t('nav.invoiceManagement'), icon: 'i-kubai-file-text', group: 'admin' as const, keywords: ['invoice', 'invoices', '发票', '发票管理', '开票审核'] },
      ] : []),
    ] : []),
    { path: '/admin/usage', label: t('admin.usage.title'), icon: 'i-kubai-chart-column-increasing', group: 'admin', keywords: ['usage', '使用统计', '使用记录'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/audit-logs', label: t('nav.auditLogs'), icon: 'i-kubai-scroll', group: 'admin' as const, keywords: ['audit', 'logs', '操作日志', '审计日志'] }] : []),
    { path: '/admin/settings', label: t('admin.settings.title'), icon: 'i-kubai-settings', group: 'admin', keywords: ['settings', '系统设置', '设置'] },
    ...adminSettings.customMenuItems
      .filter(item => item.visibility === 'admin')
      .sort((a, b) => a.sort_order - b.sort_order)
      .map(item => ({
        path: `/custom/${item.id}`,
        label: item.label,
        icon: 'i-kubai-file-text',
        group: 'admin' as const,
      })),
  ]
  return auth.isSimpleMode
    ? [...admin, { path: '/keys', label: t('nav.apiKeys'), icon: 'i-kubai-key-round', group: 'admin' }]
    : [...admin, ...personal]
})

// Settings sub-sections (brand logins, captcha, payment, ...). Only the full
// administrators can open /admin/settings, and every entry deep-links to its tab.
const settingsDestinations = computed((): Destination[] => {
  if (auth.user?.role !== 'admin' || auth.isAdminObserver) return []
  const link = (tab: string, section: string) => `/admin/settings?tab=${tab}&section=${section}`
  return [
    { path: link('security', 'settings-admin-api-key'), label: t('admin.settings.adminApiKey.title'), icon: 'i-kubai-key-round', group: 'settings', keywords: ['api key', 'admin key', '管理员密钥'] },
    { path: link('security', 'settings-registration'), label: t('admin.settings.registration.title'), icon: 'i-kubai-user-plus', group: 'settings', keywords: ['register', 'signup', '注册'] },
    { path: link('security', 'settings-captcha'), label: t('admin.settings.captcha.title'), icon: 'i-kubai-shield-check', group: 'settings', keywords: ['captcha', 'turnstile', 'tencent', 'aliyun', '人机验证', '天御', '阿里云', '腾讯'] },
    { path: link('security', 'settings-linuxdo'), label: t('admin.settings.linuxdo.title'), icon: 'i-kubai-globe', group: 'settings', keywords: ['linuxdo', 'linux do', 'oauth', '第三方登录'] },
    { path: link('security', 'settings-email-oauth'), label: t('admin.settings.search.emailOAuth'), icon: 'i-kubai-mail', group: 'settings', keywords: ['github', 'google', 'oauth', 'email', '邮箱快捷登录', '谷歌'] },
    { path: link('security', 'settings-wechat'), label: t('admin.settings.wechatConnect.title'), icon: 'i-kubai-message-circle', group: 'settings', keywords: ['wechat', 'weixin', '微信', '公众号', '小程序'] },
    { path: link('security', 'settings-dingtalk'), label: t('admin.settings.dingtalk.title'), icon: 'i-kubai-message-square', group: 'settings', keywords: ['dingtalk', 'ding', '钉钉'] },
    { path: link('security', 'settings-oidc'), label: t('admin.settings.oidc.title'), icon: 'i-kubai-fingerprint', group: 'settings', keywords: ['oidc', 'openid', 'sso', '单点登录', '统一认证'] },
    { path: link('users', 'settings-defaults'), label: t('admin.settings.defaults.title'), icon: 'i-kubai-users', group: 'settings', keywords: ['defaults', '默认', '订阅默认值'] },
    { path: link('gateway', 'settings-gateway-forwarding'), label: t('admin.settings.gatewayForwarding.title'), icon: 'i-kubai-arrow-left-right', group: 'settings', keywords: ['cache', 'ttl', 'cache_control', 'antigravity', 'claude oauth', '转发'] },
    { path: link('payment', 'settings-invoice'), label: t('admin.settings.invoice.title'), icon: 'i-kubai-file-text', group: 'settings', keywords: ['invoice', '发票', '开票', '税费'] },
    { path: link('general', 'settings-site'), label: t('admin.settings.site.title'), icon: 'i-kubai-home', group: 'settings', keywords: ['site', '站点', '名称', 'logo'] },
    { path: link('general', 'settings-custom-menu'), label: t('admin.settings.customMenu.title'), icon: 'i-kubai-list', group: 'settings', keywords: ['menu', '自定义菜单', '导航'] },
    { path: link('features', 'settings-features-channel-monitor'), label: t('admin.settings.features.channelMonitor.title'), icon: 'i-kubai-activity', group: 'settings', keywords: ['monitor', '监控', '渠道状态'] },
    { path: link('payment', 'settings-payment'), label: t('admin.settings.payment.title'), icon: 'i-kubai-credit-card', group: 'settings', keywords: ['payment', '充值', '支付', '支付宝', '微信支付'] },
    { path: link('email', 'settings-smtp'), label: t('admin.settings.smtp.title'), icon: 'i-kubai-mail', group: 'settings', keywords: ['smtp', 'mail', '邮件', '邮箱'] },
    { path: link('backup', 'settings-backup'), label: t('admin.settings.tabs.backup'), icon: 'i-kubai-database', group: 'settings', keywords: ['backup', '备份', '恢复'] },
    { path: link('agreement', 'settings-agreement'), label: t('admin.settings.tabs.agreement'), icon: 'i-kubai-file-text', group: 'settings', keywords: ['agreement', 'terms', '条款', '协议'] },
  ]
})

// Only keep paths in this mounted shell. Never retain search terms, query
// parameters, or labels; resolve recent pages against the live permissions.
const recentPaths = ref<string[]>([])
const currentPath = computed(() => router.currentRoute.value.path)
const destinationByPath = computed(() => new Map(
  destinations.value.map(item => [item.path.split('?')[0], item] as const)
))
watch(currentPath, (path) => {
  if (!destinationByPath.value.has(path)) return
  recentPaths.value = [path, ...recentPaths.value.filter(p => p !== path)].slice(0, 4)
}, { immediate: true })
watch([
  () => auth.accountDataEpoch,
  () => app.subsiteId,
], () => {
  recentPaths.value = []
  query.value = ''
  open.value = false
}, { flush: 'sync' })

const searchIndex = computed(() => [...destinations.value, ...settingsDestinations.value].map(item => ({
  item,
  text: [item.label, item.path, ...(item.keywords ?? [])].join(' ').toLocaleLowerCase()
})))

const results = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  if (!term) return searchIndex.value.map(entry => entry.item)
  const terms = term.split(/\s+/)
  return searchIndex.value
    .filter(entry => terms.every(word => entry.text.includes(word)))
    .map(entry => entry.item)
})

const MODE_ICONS: Record<ThemeMode, string> = {
  system: 'i-kubai-monitor',
  light: 'i-kubai-sun',
  dark: 'i-kubai-moon'
}

const groups = computed((): CommandPaletteGroup<CommandPaletteItem>[] => {
  const toItem = (item: Destination): CommandPaletteItem => ({
    label: item.label,
    icon: item.brandIcon ? undefined : item.icon,
    brandIcon: item.brandIcon,
    suffix: destinationByPath.value.get(currentPath.value) === item ? t('commandPalette.currentPage') : undefined,
    class: 'console-search-result',
    onSelect: () => navigate(item.path)
  })
  const recent = query.value.trim() ? [] : recentPaths.value
    .filter(path => path !== currentPath.value)
    .map(path => destinationByPath.value.get(path))
    .filter((item): item is Destination => Boolean(item))
    .slice(0, 3)
  const hasAdminGroup = results.value.some(item => item.group === 'admin')
  const navigation = (['admin', 'personal', 'settings'] as const).flatMap((group) => {
    const items = results.value.filter(item => item.group === group && !recent.includes(item)).map(toItem)
    if (!items.length) return []
    return [{
      id: `nav-${group}`,
      highlightedIcon: 'i-kubai-corner-down-left',
      label: group === 'admin'
        ? t('commandPalette.groups.admin')
        : group === 'personal'
          ? (hasAdminGroup ? t('nav.myAccount') : t('commandPalette.groups.navigation'))
          : t('admin.settings.title'),
      // Already filtered above; Fuse must not drop or reorder these.
      ignoreFilter: true,
      items
    }]
  })
  if (recent.length) {
    navigation.unshift({
      id: 'nav-recent',
      label: t('commandPalette.groups.recent'),
      highlightedIcon: 'i-kubai-corner-down-left',
      ignoreFilter: true,
      items: recent.map(toItem),
    })
  }
  const quickActionItems: CommandPaletteItem[] = [
    {
      label: t('commandPalette.actions.toggleTheme'),
      description: t('commandPalette.actions.toggleThemeDesc'),
      icon: colorMode.isDark.value ? 'i-kubai-sun' : 'i-kubai-moon',
      kbds: ['D'],
      onSelect: () => {
        open.value = false
        void nextTick(() => colorMode.toggle())
      }
    },
    ...(hasPageSearchInput.value
      ? [{
          label: t('commandPalette.actions.focusSearch'),
          description: t('commandPalette.actions.focusSearchDesc'),
          icon: 'i-kubai-search',
          kbds: ['/'],
          onSelect: () => {
            focusAfterClose = true
            open.value = false
          }
        }]
      : [])
  ]
  const quickActions: CommandPaletteGroup<CommandPaletteItem> = {
    id: 'quick-actions',
    label: t('commandPalette.groups.quickActions'),
    items: quickActionItems
  }
  // Our own theme group: Nuxt UI's colorMode is off, the site keeps its own light / dark state.
  // Close the palette before flipping the theme so modal exit animations do not clash with VT.
  const theme: CommandPaletteGroup<CommandPaletteItem> = {
    id: 'theme',
    label: uiT('dashboardSearch.theme'),
    items: THEME_MODE_OPTIONS.map((mode) => ({
      label: t(`admin.settings.siteTheme.modes.${mode}`),
      icon: MODE_ICONS[mode],
      active: colorMode.preference.value === mode,
      onSelect: () => {
        open.value = false
        void nextTick(() => colorMode.setPreference(mode))
      }
    }))
  }
  return [...navigation, quickActions, theme]
})

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  if (
    target instanceof HTMLInputElement ||
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement
  ) {
    return true
  }
  if (target instanceof HTMLElement) {
    if (target.isContentEditable) return true
    const contentEditable = target.getAttribute('contenteditable')
    if (contentEditable === '' || contentEditable === 'true' || contentEditable === 'plaintext-only') {
      return true
    }
  }
  return Boolean(
    target.closest('[contenteditable="true"], [contenteditable="plaintext-only"], [role="textbox"], [role="combobox"]'),
  )
}

function hasOpenModalDialog(): boolean {
  if (typeof document === 'undefined') return false
  return Boolean(
    document.querySelector(
      '[role="dialog"][aria-modal="true"]:not([aria-hidden="true"]), [role="alertdialog"][aria-modal="true"]:not([aria-hidden="true"]), [data-slot="modal"][data-state="open"], [data-test="palette"]',
    ),
  )
}

function isEligiblePageSearchInput(el: HTMLInputElement): boolean {
  // Shared SearchInput stays readonly until focus to avoid autofill.
  if (el.disabled || el.hidden || (el.readOnly && !el.hasAttribute('data-page-search'))) return false
  if (el.type && !['text', 'search', 'email', 'url', 'tel'].includes(el.type.toLowerCase())) return false
  if (el.closest('[hidden], [aria-hidden="true"], [inert], [role="dialog"], [role="alertdialog"], [data-test="palette"]')) {
    return false
  }
  if (typeof el.checkVisibility === 'function' && !el.checkVisibility()) return false
  const style = window.getComputedStyle(el)
  if (style.display === 'none' || style.visibility === 'hidden') return false
  return true
}

function findPageSearchInput(): HTMLInputElement | null {
  if (typeof document === 'undefined') return null
  const root: Document | Element = document.querySelector('main, [role="main"]') ?? document
  const explicitSelectors = [
    'input[data-page-search]',
    'input[data-search-input]',
    'input[type="search"]',
    'input[role="searchbox"]',
  ].join(', ')
  for (const candidate of root.querySelectorAll<HTMLInputElement>(explicitSelectors)) {
    if (isEligiblePageSearchInput(candidate)) return candidate
  }
  for (const candidate of root.querySelectorAll<HTMLInputElement>('input')) {
    if (!isEligiblePageSearchInput(candidate)) continue
    const slotRoot = candidate.closest('[data-slot="root"]')
    if (slotRoot?.querySelector('[class*="lucide:search"], [class*="i-kubai-search"]')) {
      return candidate
    }
    const hint = `${candidate.getAttribute('aria-label') || ''} ${candidate.placeholder || ''}`.toLowerCase()
    if (/\b(?:search|filter)\b|搜索|筛选|查找/.test(hint)) {
      return candidate
    }
  }
  return null
}

function focusPageSearchInput(): boolean {
  const input = findPageSearchInput()
  if (!input) return false
  input.focus()
  if (document.activeElement !== input) return false
  input.select?.()
  return true
}

// The dialog traps focus until it has actually closed, even after nextTick.
let focusAfterClose = false
function restorePageSearch(event: Event) {
  if (!focusAfterClose) return
  focusAfterClose = false
  if (!open.value && focusPageSearchInput()) event.preventDefault()
}

function handleGlobalShortcut(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing) return
  if (event.ctrlKey || event.metaKey || event.altKey) return
  if (open.value || hasOpenModalDialog()) return
  if (isEditableElement(event.target) || isEditableElement(document.activeElement)) return

  if (event.key === '/' || (event.code === 'Slash' && !event.shiftKey)) {
    if (focusPageSearchInput()) {
      event.preventDefault()
    }
    return
  }

  if (!event.shiftKey && event.key.toLowerCase() === 'd') {
    event.preventDefault()
    colorMode.toggle()
  }
}

watch(open, (value) => {
  if (value) {
    query.value = ''
    hasPageSearchInput.value = findPageSearchInput() !== null
  }
})

onMounted(() => {
  document.addEventListener('keydown', handleGlobalShortcut)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', handleGlobalShortcut)
})

function navigate(path?: string) {
  if (!path) return
  open.value = false
  void router.push(path)
}
</script>

<style>
/* Teleported to body. Keep the result highlight visible with both themes. */
.console-palette [data-slot="input"] > input {
  height: 3.5rem;
  padding-inline: 2.75rem 5.75rem;
}

.console-palette [data-slot="input"] > [data-slot="leading"] {
  padding-inline-start: 1rem;
  color: var(--ui-primary);
}

.console-palette [data-slot="item"][data-highlighted]::before {
  background-color: color-mix(in oklab, var(--ui-primary) 11%, var(--ui-bg));
}

.console-palette [data-slot="item"][data-highlighted] [data-slot="itemLeadingIcon"] {
  color: var(--ui-primary);
}

@media (max-width: 639px) {
  .console-palette [data-slot="footer"] {
    display: none;
  }
}
</style>

<template>
  <!-- UDashboardSearch: opened by the sidebar's UDashboardSearchButton or Ctrl/⌘ K
       (its own shortcut, also while typing). Pages the visitor may open, then the theme. -->
  <UDashboardSearch
    v-model:open="open"
    v-model:search-term="query"
    :groups="groups"
    :color-mode="false"
    :fuse="{ resultLimit: 100 }"
    :title="t('common.search')"
    :placeholder="uiT('dashboardSearchButton.label')"
  >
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
      <p class="py-6 text-center text-sm text-muted">{{ uiT('commandPalette.noMatch', { searchTerm: query }) }}</p>
    </template>
  </UDashboardSearch>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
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
  const invoiceEnabledForUser =
    !isTenantIsolated && isFeatureFlagEnabled(FeatureFlags.invoice)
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
    { path: '/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard', group: 'personal' },
    { path: '/keys', label: t('nav.apiKeys'), icon: 'i-lucide-key-round', group: 'personal' },
    ...(app.cachedPublicSettings?.hide_ccs_import_button !== true
      ? [{ path: '/connect/cc-switch', label: t('nav.connectCcSwitch'), brandIcon: 'ccswitch', group: 'personal' as const, keywords: ['cc switch', 'ccswitch', 'ccs', '接入', '一键导入'] }]
      : []),
    { path: '/connect/magpie', label: t('nav.connectMagpie'), brandIcon: 'magpie', group: 'personal', keywords: ['magpie', 'usemagpie', '接入', '一键导入'] },
    { path: '/connect/claude-code', label: t('nav.connectClaudeCode'), brandIcon: 'claude-code', group: 'personal', keywords: ['claude', 'claude code', 'claude desktop', 'anthropic', '接入'] },
    { path: '/connect/codex', label: t('nav.connectCodex'), brandIcon: 'codex', group: 'personal', keywords: ['codex', 'openai', 'responses', '接入'] },
    { path: '/connect/deepseek-harness', label: t('nav.connectDeepSeekHarness'), brandIcon: 'deepseek-harness', group: 'personal', keywords: ['deepseek', 'dsh', 'harness', '接入'] },
    { path: '/connect/pi', label: t('nav.connectPi'), brandIcon: 'pi', group: 'personal', keywords: ['pi', 'coding agent', '接入'] },
    ...(isFeatureFlagEnabled(FeatureFlags.aiTools)
      ? [{ path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-lucide-frame', group: 'personal' as const, keywords: ['canvas', '无限画布', '画布'] }]
      : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.aiTools) && canUseBatchImage.value ? [{ path: '/batch-image', label: t('nav.batchImage'), icon: 'i-lucide-images', group: 'personal' as const, keywords: ['batch', 'image', '批量生图', '图片'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column', group: 'personal' as const }] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.teams) ? [{ path: '/teams', label: t('nav.teams'), icon: 'i-lucide-users-round', group: 'personal' as const, keywords: ['team', 'teams', 'workspace', 'members', '团队', '协作', '钱包'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/traffic', label: t('traffic.title'), icon: 'i-lucide-arrow-left-right', group: 'personal' as const, keywords: ['traffic', '流量', '请求'] }] : []),
    ...(!auth.isSimpleMode && availableChannelsEnabledForUser ? [{ path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-lucide-layers', group: 'personal' as const, keywords: ['channels', '可用渠道'] }] : []),
    ...(isFeatureFlagEnabled(FeatureFlags.channelMonitor) ? [{ path: '/monitor', label: t('nav.channelStatus'), icon: 'i-lucide-activity', group: 'personal' as const, keywords: ['monitor', '渠道状态'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/billing', label: t('nav.billing'), icon: 'i-lucide-receipt', group: 'personal' as const, keywords: ['billing', 'orders', '账单', '我的订单', '流水', '充值记录', ...(invoiceEnabledForUser ? ['invoice', '发票', '开票'] : [])] }] : []),
    ...(isFeatureFlagEnabled(FeatureFlags.crypto) ? [{ path: '/deposit', label: t('nav.cryptoDeposit'), icon: 'i-lucide-wallet', group: 'personal' as const, keywords: ['usdt', 'crypto', 'deposit', '链上充值'] }] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.payment) ? [
      { path: '/purchase', label: t('nav.buySubscription'), icon: 'i-lucide-circle-dollar-sign', group: 'personal' as const, keywords: ['recharge', 'payment', '充值中心'] },
    ] : []),
    ...(!auth.isSimpleMode && !isTenantIsolated ? [{ path: '/subscriptions', label: t('nav.mySubscriptions'), icon: 'i-lucide-credit-card', group: 'personal' as const, keywords: ['subscriptions', '我的订阅'] }] : []),
    ...(!auth.isSimpleMode ? [{ path: '/redeem', label: t('nav.redeem'), icon: 'i-lucide-gift', group: 'personal' as const }] : []),
    ...(!auth.isSimpleMode && affiliateEnabledForUser ? [{ path: '/affiliate', label: t('nav.affiliate'), icon: 'i-lucide-user-plus', group: 'personal' as const, keywords: ['affiliate', 'invite', 'rebate', '邀请返利'] }] : []),
    ...(partnerSearchModule.value
      ? partnerSearchModule.value.buildPersonalPartnerSearchEntries({
          t,
          showOwnerEntry: !auth.isSimpleMode && !auth.isAdminObserver && ownsSubsiteResolved,
          showApplyEntry: showSubsiteApply,
        })
      : []),
    { path: '/tickets', label: t('tickets.title'), icon: 'i-lucide-message-circle', group: 'personal', keywords: ['ticket', 'support', '工单'] },
    { path: '/profile', label: t('nav.profile'), icon: 'i-lucide-user', group: 'personal' },
    { path: '/security', label: t('nav.securityRecords'), icon: 'i-lucide-shield-check', group: 'personal', keywords: ['security', 'login', '安全记录'] },
    ...(isFeatureFlagEnabled(FeatureFlags.modelPlaza) ? [{ path: '/model-plaza?embedded=1', label: t('nav.modelPlaza'), icon: 'i-lucide-layout-grid', group: 'personal' as const, keywords: ['model', 'plaza', '模型广场'] }] : []),
  ]
  if (auth.user?.role !== 'admin') return app.backendModeEnabled ? [] : personal
  if (auth.isAdminObserver) {
    const observerAdmin: Destination[] = [{ path: '/admin/usage', label: t('admin.usage.title'), icon: 'i-lucide-chart-column', group: 'admin' }]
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
    { path: '/admin/dashboard', label: t('admin.dashboard.title'), icon: 'i-lucide-layout-dashboard', group: 'admin', keywords: ['dashboard', 'admin', '仪表盘', '控制台'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/users', label: t('admin.users.title'), icon: 'i-lucide-users', group: 'admin' as const, keywords: ['users', '用户管理', '用户'] }] : []),
    { path: '/admin/groups', label: t('admin.groups.title'), icon: 'i-lucide-folder', group: 'admin', keywords: ['groups', '分组管理', '分组'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/subscriptions', label: t('nav.subscriptions'), icon: 'i-lucide-credit-card', group: 'admin' as const, keywords: ['subscriptions', '订阅管理'] }] : []),
    { path: '/admin/accounts', label: t('admin.accounts.title'), icon: 'i-lucide-server', group: 'admin', keywords: ['accounts', '账号管理', '账号'] },
    ...(isFeatureFlagEnabled(FeatureFlags.pluginManagement) ? [{ path: '/admin/plugins', label: t('nav.plugins'), icon: 'i-lucide-box', group: 'admin' as const, keywords: ['plugins', '插件管理'] }] : []),
    { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-lucide-megaphone', group: 'admin', keywords: ['announcements', '公告', '公告管理'] },
    { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-lucide-message-circle', group: 'admin', keywords: ['tickets', '工单管理', '工单'] },
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-lucide-server', group: 'admin', keywords: ['proxies', 'ip管理', '代理管理'] },
    ...(isFeatureFlagEnabled(FeatureFlags.riskControl) ? [
      { path: '/admin/risk-control', label: t('nav.contentModeration'), icon: 'i-lucide-shield', group: 'admin' as const, keywords: ['risk', 'moderation', '风控', '内容审计', '内容审核'] },
      { path: '/admin/ip-risk', label: t('nav.ipRisk'), icon: 'i-lucide-shield', group: 'admin' as const, keywords: ['ip', 'risk', 'ip风控', 'ip风险'] },
      { path: '/admin/ip-audit', label: t('nav.ipAudit'), icon: 'i-lucide-shield', group: 'admin' as const, keywords: ['ip', 'audit', 'ip审计'] },
      { path: '/admin/prompt-audit', label: t('nav.promptAudit'), icon: 'i-lucide-shield', group: 'admin' as const, keywords: ['prompt', 'audit', '提示词审计'] },
      { path: '/admin/security-penalties', label: t('nav.securityPenalties'), icon: 'i-lucide-shield', group: 'admin' as const, keywords: ['security', 'penalties', '分层安全限制', '安全处罚'] },
    ] : []),
    ...(!auth.isSimpleMode ? [
      { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: 'i-lucide-ticket', group: 'admin' as const, keywords: ['redeem', '兑换码'] },
      { path: '/admin/crypto', label: t('nav.cryptoDeposits'), icon: 'i-lucide-wallet', group: 'admin' as const, keywords: ['crypto', 'usdt', '链上直充', '链上充值'] },
      { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: 'i-lucide-badge-percent', group: 'admin' as const, keywords: ['promo', '优惠码'] },
    ] : []),
    ...(!auth.isSimpleMode && isFeatureFlagEnabled(FeatureFlags.affiliate) ? [
      { path: '/admin/affiliates/invites', label: t('nav.affiliateInviteRecords'), icon: 'i-lucide-user-plus', group: 'admin' as const, keywords: ['affiliate', 'invites', '邀请记录'] },
      { path: '/admin/affiliates/rebates', label: t('nav.affiliateRebateRecords'), icon: 'i-lucide-user-plus', group: 'admin' as const, keywords: ['affiliate', 'rebates', '返利记录'] },
      { path: '/admin/affiliates/transfers', label: t('nav.affiliateTransferRecords'), icon: 'i-lucide-user-plus', group: 'admin' as const, keywords: ['affiliate', 'transfers', '提取记录', '划转记录'] },
    ] : []),
    ...(partnerSearchModule.value
      ? partnerSearchModule.value.buildAdminPartnerSearchEntries({
          t,
          enabled: !auth.isSimpleMode && subsiteFeatureEnabled,
        })
      : []),
    ...(!auth.isSimpleMode ? [{ path: '/admin/teams', label: t('nav.teamManagement'), icon: 'i-lucide-users-round', group: 'admin' as const, keywords: ['team', 'teams', '团队', '团队管理', '钱包'] }] : []),
    ...(!auth.isSimpleMode && adminSettings.paymentEnabled ? [
      { path: '/admin/orders/dashboard', label: t('nav.paymentDashboard'), icon: 'i-lucide-clipboard-list', group: 'admin' as const, keywords: ['payment', 'dashboard', '支付概览', '支付看板'] },
      { path: '/admin/orders', label: t('nav.orderManagement'), icon: 'i-lucide-clipboard-list', group: 'admin' as const, keywords: ['orders', '订单管理'] },
      { path: '/admin/orders/plans', label: t('nav.paymentPlans'), icon: 'i-lucide-clipboard-list', group: 'admin' as const, keywords: ['plans', '订阅套餐', '支付套餐'] },
      ...(isFeatureFlagEnabled(FeatureFlags.invoice) ? [
        { path: '/admin/orders/invoices', label: t('nav.invoiceManagement'), icon: 'i-lucide-file-text', group: 'admin' as const, keywords: ['invoice', 'invoices', '发票', '发票管理', '开票审核'] },
      ] : []),
    ] : []),
    { path: '/admin/usage', label: t('admin.usage.title'), icon: 'i-lucide-chart-column', group: 'admin', keywords: ['usage', '使用统计', '使用记录'] },
    ...(!auth.isSimpleMode ? [{ path: '/admin/audit-logs', label: t('nav.auditLogs'), icon: 'i-lucide-scroll-text', group: 'admin' as const, keywords: ['audit', 'logs', '操作日志', '审计日志'] }] : []),
    { path: '/admin/settings', label: t('admin.settings.title'), icon: 'i-lucide-settings', group: 'admin', keywords: ['settings', '系统设置', '设置'] },
    ...adminSettings.customMenuItems
      .filter(item => item.visibility === 'admin')
      .sort((a, b) => a.sort_order - b.sort_order)
      .map(item => ({
        path: `/custom/${item.id}`,
        label: item.label,
        icon: 'i-lucide-file-text',
        group: 'admin' as const,
      })),
  ]
  return auth.isSimpleMode
    ? [...admin, { path: '/keys', label: t('nav.apiKeys'), icon: 'i-lucide-key-round', group: 'admin' }]
    : [...admin, ...personal]
})

// Settings sub-sections (brand logins, captcha, payment, ...). Only the full
// administrators can open /admin/settings, and every entry deep-links to its tab.
const settingsDestinations = computed((): Destination[] => {
  if (auth.user?.role !== 'admin' || auth.isAdminObserver) return []
  const link = (tab: string, section: string) => `/admin/settings?tab=${tab}&section=${section}`
  return [
    { path: link('security', 'settings-admin-api-key'), label: t('admin.settings.adminApiKey.title'), icon: 'i-lucide-key-round', group: 'settings', keywords: ['api key', 'admin key', '管理员密钥'] },
    { path: link('security', 'settings-registration'), label: t('admin.settings.registration.title'), icon: 'i-lucide-user-plus', group: 'settings', keywords: ['register', 'signup', '注册'] },
    { path: link('security', 'settings-captcha'), label: t('admin.settings.captcha.title'), icon: 'i-lucide-shield-check', group: 'settings', keywords: ['captcha', 'turnstile', 'tencent', 'aliyun', '人机验证', '天御', '阿里云', '腾讯'] },
    { path: link('security', 'settings-linuxdo'), label: t('admin.settings.linuxdo.title'), icon: 'i-lucide-globe', group: 'settings', keywords: ['linuxdo', 'linux do', 'oauth', '第三方登录'] },
    { path: link('security', 'settings-email-oauth'), label: t('admin.settings.search.emailOAuth'), icon: 'i-lucide-mail', group: 'settings', keywords: ['github', 'google', 'oauth', 'email', '邮箱快捷登录', '谷歌'] },
    { path: link('security', 'settings-wechat'), label: t('admin.settings.wechatConnect.title'), icon: 'i-lucide-message-circle', group: 'settings', keywords: ['wechat', 'weixin', '微信', '公众号', '小程序'] },
    { path: link('security', 'settings-dingtalk'), label: t('admin.settings.dingtalk.title'), icon: 'i-lucide-message-square', group: 'settings', keywords: ['dingtalk', 'ding', '钉钉'] },
    { path: link('security', 'settings-oidc'), label: t('admin.settings.oidc.title'), icon: 'i-lucide-fingerprint', group: 'settings', keywords: ['oidc', 'openid', 'sso', '单点登录', '统一认证'] },
    { path: link('users', 'settings-defaults'), label: t('admin.settings.defaults.title'), icon: 'i-lucide-users', group: 'settings', keywords: ['defaults', '默认', '订阅默认值'] },
    { path: link('gateway', 'settings-gateway-forwarding'), label: t('admin.settings.gatewayForwarding.title'), icon: 'i-lucide-arrow-left-right', group: 'settings', keywords: ['cache', 'ttl', 'cache_control', 'antigravity', 'claude oauth', '转发'] },
    { path: link('payment', 'settings-invoice'), label: t('admin.settings.invoice.title'), icon: 'i-lucide-file-text', group: 'settings', keywords: ['invoice', '发票', '开票', '税费'] },
    { path: link('general', 'settings-site'), label: t('admin.settings.site.title'), icon: 'i-lucide-house', group: 'settings', keywords: ['site', '站点', '名称', 'logo'] },
    { path: link('general', 'settings-custom-menu'), label: t('admin.settings.customMenu.title'), icon: 'i-lucide-list', group: 'settings', keywords: ['menu', '自定义菜单', '导航'] },
    { path: link('features', 'settings-features-channel-monitor'), label: t('admin.settings.features.channelMonitor.title'), icon: 'i-lucide-activity', group: 'settings', keywords: ['monitor', '监控', '渠道状态'] },
    { path: link('payment', 'settings-payment'), label: t('admin.settings.payment.title'), icon: 'i-lucide-credit-card', group: 'settings', keywords: ['payment', '充值', '支付', '支付宝', '微信支付'] },
    { path: link('email', 'settings-smtp'), label: t('admin.settings.smtp.title'), icon: 'i-lucide-mail', group: 'settings', keywords: ['smtp', 'mail', '邮件', '邮箱'] },
    { path: link('backup', 'settings-backup'), label: t('admin.settings.tabs.backup'), icon: 'i-lucide-database', group: 'settings', keywords: ['backup', '备份', '恢复'] },
    { path: link('agreement', 'settings-agreement'), label: t('admin.settings.tabs.agreement'), icon: 'i-lucide-file-text', group: 'settings', keywords: ['agreement', 'terms', '条款', '协议'] },
  ]
})

// Plain substring match on label, path and keywords (a path such as /admin/accounts works too).
const results = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  const all = [...destinations.value, ...settingsDestinations.value]
  if (!term) return all
  return all.filter(item =>
    (item.label + ' ' + item.path + ' ' + (item.keywords?.join(' ') ?? '')).toLocaleLowerCase().includes(term)
  )
})

const MODE_ICONS: Record<ThemeMode, string> = {
  system: 'i-lucide-monitor',
  light: 'i-lucide-sun',
  dark: 'i-lucide-moon'
}

const groups = computed((): CommandPaletteGroup<CommandPaletteItem>[] => {
  const toItem = (item: Destination): CommandPaletteItem => ({
    label: item.label,
    icon: item.brandIcon ? undefined : item.icon,
    brandIcon: item.brandIcon,
    class: 'console-search-result',
    onSelect: () => navigate(item.path)
  })
  const navigation = (['admin', 'personal', 'settings'] as const).flatMap((group) => {
    const items = results.value.filter(item => item.group === group).map(toItem)
    if (!items.length) return []
    return [{
      id: `nav-${group}`,
      label: group === 'personal' && results.value.some(item => item.group === 'admin')
        ? t('nav.myAccount')
        : group === 'settings'
          ? t('admin.settings.title')
          : undefined,
      // Already filtered above; Fuse must not drop or reorder these.
      ignoreFilter: true,
      items
    }]
  })
  // Our own theme group: Nuxt UI's colorMode is off, the site keeps its own light / dark state.
  const theme = {
    id: 'theme',
    label: uiT('dashboardSearch.theme'),
    items: THEME_MODE_OPTIONS.map((mode) => ({
      label: t(`admin.settings.siteTheme.modes.${mode}`),
      icon: MODE_ICONS[mode],
      active: colorMode.preference.value === mode,
      onSelect: () => colorMode.setPreference(mode)
    }))
  }
  return [...navigation, theme]
})

watch(open, (value) => {
  if (value) query.value = ''
})

function navigate(path?: string) {
  if (!path) return
  open.value = false
  void router.push(path)
}
</script>

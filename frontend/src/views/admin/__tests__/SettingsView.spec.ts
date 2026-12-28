import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h } from "vue";
import { flushPromises, mount } from "@vue/test-utils";
import { createMemoryHistory, createRouter } from "vue-router";

import enCommon from "@/i18n/locales/en/common";
import enSettings from "@/i18n/locales/en/admin/settings";
import zhCommon from "@/i18n/locales/zh/common";
import zhSettings from "@/i18n/locales/zh/admin/settings";
import SettingsView from "../SettingsView.vue";
import ThemeCustomizer from "@/components/admin/theme/ThemeCustomizer.vue";
import TotpStepUpDialog from "@/components/auth/TotpStepUpDialog.vue";

vi.mock('@/views/admin/settings/GatewayIPNoticeSettings.vue', () => ({ default: { template: '<div />' } }));
vi.mock('@/views/admin/settings/KeyRotationRiskAckSettings.vue', () => ({ default: { template: '<div />' } }));

const {
  getSettings,
  updateSettings,
  testSmtpConnection,
  sendTestEmail,
  getWebSearchEmulationConfig,
  updateWebSearchEmulationConfig,
  getAdminApiKey,
  getOverloadCooldownSettings,
  getRateLimit429CooldownSettings,
  updateRateLimit429CooldownSettings,
  getPanelRateLimitSettings,
  updatePanelRateLimitSettings,
  getStreamTimeoutSettings,
  getRectifierSettings,
  updateRectifierSettings,
  getBetaPolicySettings,
  getUpstreamBillingProbeSettings,
  updateUpstreamBillingProbeSettings,
  applyUpstreamBillingProbeDefaults,
  getModelWhitelistAutoSyncSettings,
  updateModelWhitelistAutoSyncSettings,
  applyModelWhitelistAutoSyncDefaults,
  getAPIKeyAccountCreateDefaults,
  updateAPIKeyAccountCreateDefaults,
  confirmMock,
  getOllamaCloudUsageSettings,
  updateOllamaCloudUsageSettings,
  getGroups,
  listProxies,
  getProviders,
  updateProvider,
  createProvider,
  deleteProvider,
  fetchPublicSettings,
  adminSettingsFetch,
  showError,
  showSuccess,
  showInfo,
  verifyStepUp,
} = vi.hoisted(() => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  testSmtpConnection: vi.fn(),
  sendTestEmail: vi.fn(),
  getWebSearchEmulationConfig: vi.fn(),
  updateWebSearchEmulationConfig: vi.fn(),
  getAdminApiKey: vi.fn(),
  getOverloadCooldownSettings: vi.fn(),
  getRateLimit429CooldownSettings: vi.fn(),
  updateRateLimit429CooldownSettings: vi.fn(),
  getPanelRateLimitSettings: vi.fn().mockResolvedValue({
    enabled: true,
    user_rpm: 240,
    heavy_rpm: 60,
    exempt_admin: true,
    public_ip_rpm: 300,
  }),
  updatePanelRateLimitSettings: vi.fn().mockImplementation(async (payload) => payload),
  getStreamTimeoutSettings: vi.fn(),
  getRectifierSettings: vi.fn(),
  updateRectifierSettings: vi.fn(),
  getBetaPolicySettings: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn().mockResolvedValue({
    enabled: true,
    interval_minutes: 30,
  }),
  updateUpstreamBillingProbeSettings: vi.fn().mockImplementation(async (payload) => payload),
  applyUpstreamBillingProbeDefaults: vi.fn().mockResolvedValue({ affected: 5 }),
  getModelWhitelistAutoSyncSettings: vi.fn().mockResolvedValue({
    enabled: true,
    default_enabled: true,
    default_interval_hours: 1,
  }),
  updateModelWhitelistAutoSyncSettings: vi.fn().mockImplementation(async (payload) => payload),
  applyModelWhitelistAutoSyncDefaults: vi.fn().mockResolvedValue({ affected: 4 }),
  getAPIKeyAccountCreateDefaults: vi.fn().mockResolvedValue({
    pool_mode_enabled: true,
    pool_mode_retry_count: 3,
    upstream_billing_probe_enabled: true,
    upstream_billing_rate_sync_enabled: true,
    upstream_balance_alert_enabled: true,
    upstream_balance_alert_threshold: 10,
    upstream_balance_alert_cooldown_minutes: 60,
    upstream_balance_alert_notify_email: true,
    upstream_balance_alert_notify_bark: true,
    upstream_balance_auto_pause_enabled: false,
    upstream_balance_auto_pause_threshold: null,
    upstream_balance_auto_pause_confirm_count: 2,
    upstream_balance_auto_resume_enabled: false,
    upstream_rate_guard_enabled: false,
    upstream_rate_guard_mode: "selling_price",
    upstream_rate_guard_max_rate_multiplier: null,
    upstream_rate_guard_auto_resume: true,
  }),
  updateAPIKeyAccountCreateDefaults: vi.fn().mockImplementation(async (payload) => payload),
  confirmMock: vi.fn().mockResolvedValue(true),
  getOllamaCloudUsageSettings: vi.fn().mockResolvedValue({
    enabled: false,
    interval_minutes: 60,
    debounce_minutes: 1,
  }),
  updateOllamaCloudUsageSettings: vi.fn().mockImplementation(async (payload) => payload),
  getGroups: vi.fn(),
  listProxies: vi.fn(),
  getProviders: vi.fn(),
  updateProvider: vi.fn(),
  createProvider: vi.fn(),
  deleteProvider: vi.fn(),
  fetchPublicSettings: vi.fn(),
  adminSettingsFetch: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
  verifyStepUp: vi.fn(),
}));

const localeRef = vi.hoisted(() => ({ value: "zh-CN" }));

vi.mock("@/api", () => ({
  totpAPI: { stepUp: verifyStepUp },
}));

vi.mock("@/api/admin", () => ({
  adminAPI: {
    settings: {
      getSettings,
      updateSettings,
      testSmtpConnection,
      sendTestEmail,
      getWebSearchEmulationConfig,
      updateWebSearchEmulationConfig,
      getAdminApiKey,
      getOverloadCooldownSettings,
      getRateLimit429CooldownSettings,
      updateRateLimit429CooldownSettings,
      getPanelRateLimitSettings,
      updatePanelRateLimitSettings,
      getStreamTimeoutSettings,
      getRectifierSettings,
      updateRectifierSettings,
      getBetaPolicySettings,
      getEmailTemplates: vi.fn().mockResolvedValue({ events: [], locales: [], placeholders: [] }),
      getRegistrationEmailBlacklist: vi.fn().mockResolvedValue({ emails: [], max: 20000 }),
    },
    accounts: {
      getAPIKeyAccountCreateDefaults,
      updateAPIKeyAccountCreateDefaults,
      getUpstreamBillingProbeSettings,
      updateUpstreamBillingProbeSettings,
      applyUpstreamBillingProbeDefaults,
      getModelWhitelistAutoSyncSettings,
      updateModelWhitelistAutoSyncSettings,
      applyModelWhitelistAutoSyncDefaults,
      getOllamaCloudUsageSettings,
      updateOllamaCloudUsageSettings,
    },
    groups: {
      getAll: getGroups,
    },
    proxies: {
      list: listProxies,
    },
    payment: {
      getProviders,
      updateProvider,
      createProvider,
      deleteProvider,
    },
  },
}));

const { patchPublicSettings, patchFromSettings, appStorePublicState } = vi.hoisted(() => ({
  patchPublicSettings: vi.fn(),
  patchFromSettings: vi.fn(),
  appStorePublicState: { cachedPublicSettings: null as Record<string, unknown> | null },
}));

vi.mock("@/stores", () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showWarning: vi.fn(),
    showInfo,
    fetchPublicSettings,
    get cachedPublicSettings() {
      return appStorePublicState.cachedPublicSettings;
    },
    patchPublicSettings,
  }),
}));

vi.mock("@/stores/adminSettings", () => ({
  useAdminSettingsStore: () => ({
    fetch: adminSettingsFetch,
    patchFromSettings,
  }),
}));

vi.mock("@/composables/useClipboard", () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn(),
  }),
}));

vi.mock("@/composables/useConfirmation", () => ({
  confirm: (...args: unknown[]) => confirmMock(...args),
}));

vi.mock("@/utils/apiError", () => ({
  extractApiErrorMessage: () => "error",
  extractI18nErrorMessage: () => "error",
  localizeStepUpErrorCode: () => null,
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  const translations: Record<string, string> = {
    "admin.settings.wechatConnect.title": "微信登录",
    "admin.settings.wechatConnect.description": "用于微信开放平台或公众号/小程序的第三方登录配置。",
    "admin.settings.wechatConnect.enabledLabel": "启用微信登录",
    "admin.settings.wechatConnect.enabledHint": "开启后可使用微信第三方登录回调与授权配置。",
    "admin.settings.wechatConnect.appIdLabel": "AppID",
    "admin.settings.wechatConnect.appIdPlaceholder": "微信开放平台 AppID",
    "admin.settings.wechatConnect.appSecretLabel": "AppSecret",
    "admin.settings.wechatConnect.appSecretConfiguredPlaceholder": "密钥已配置，留空以保留当前值。",
    "admin.settings.wechatConnect.appSecretPlaceholder": "微信开放平台 AppSecret",
    "admin.settings.wechatConnect.appSecretConfiguredHint": "密钥已配置，留空以保留当前值。",
    "admin.settings.wechatConnect.appSecretHint": "填写后会覆盖当前微信密钥。",
    "admin.settings.wechatConnect.modeLabel": "模式",
    "admin.settings.wechatConnect.openModeLabel": "非微信环境使用开放平台",
    "admin.settings.wechatConnect.openModeHint": "浏览器不在微信内时，自动走开放平台扫码授权。",
    "admin.settings.wechatConnect.mpModeLabel": "微信环境使用公众号",
    "admin.settings.wechatConnect.mpModeHint": "浏览器在微信内时，自动走公众号授权。",
    "admin.settings.wechatConnect.redirectUrlLabel": "回调地址",
    "admin.settings.wechatConnect.redirectUrlPlaceholder": "https://your-site.com/api/v1/auth/oauth/wechat/callback",
    "admin.settings.wechatConnect.generateAndCopy": "使用当前站点生成并复制",
    "admin.settings.wechatConnect.redirectUrlSetAndCopied": "已使用当前站点生成回调地址并复制到剪贴板",
    "admin.settings.wechatConnect.frontendRedirectUrlLabel": "前端回调地址",
    "admin.settings.wechatConnect.frontendRedirectUrlPlaceholder": "/auth/wechat/callback",
    "admin.settings.wechatConnect.frontendRedirectUrlHint": "通常用于前端路由回调地址，需与后端配置保持一致。",
    "admin.settings.authSourceDefaults.title": "认证来源默认值",
    "admin.settings.authSourceDefaults.description": "按注册来源配置新用户默认余额、并发、订阅与授权策略。",
    "admin.settings.authSourceDefaults.requireEmailLabel": "第三方注册强制补充邮箱",
    "admin.settings.authSourceDefaults.requireEmailHint": "启用后，Linux DO、OIDC、微信注册缺少邮箱时必须先补充邮箱地址。",
    "admin.settings.authSourceDefaults.enabledHint": "以下默认值会在该来源注册新用户时发放；首次绑定时授权仅作用于已有账号绑定该来源。",
    "admin.settings.authSourceDefaults.sources.email.title": "邮箱注册",
    "admin.settings.authSourceDefaults.sources.email.description": "适用于邮箱密码注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.linuxdo.title": "Linux DO 登录",
    "admin.settings.authSourceDefaults.sources.linuxdo.description": "适用于 Linux DO 第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.oidc.title": "OIDC 登录",
    "admin.settings.authSourceDefaults.sources.oidc.description": "适用于 OIDC 第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.sources.wechat.title": "微信登录",
    "admin.settings.authSourceDefaults.sources.wechat.description": "适用于微信第三方注册的新用户默认配额。",
    "admin.settings.authSourceDefaults.grantOnFirstBindLabel": "首次绑定时授权",
    "admin.settings.authSourceDefaults.grantOnFirstBindHint": "已有账号首次绑定该来源时发放默认权益。",
    "admin.settings.authSourceDefaults.defaultSubscriptionsLabel": "默认订阅",
    "admin.settings.authSourceDefaults.defaultSubscriptionsHint": "仅对当前认证来源生效，未配置时不追加来源专属订阅。",
    "admin.settings.authSourceDefaults.noSourceSubscriptions": "当前来源未配置专属默认订阅。",
    "admin.settings.paymentVisibleMethods.methodLabel": "{title} 可见方式",
    "admin.settings.paymentVisibleMethods.methodHint": "控制前台结算页是否展示该方式，以及展示时使用的来源键。",
    "admin.settings.paymentVisibleMethods.sourceLabel": "支付来源",
    "admin.settings.paymentVisibleMethods.sourceHint": "启用后必须明确选择一个来源；未配置状态不会对外展示该支付方式。",
    "admin.settings.paymentVisibleMethods.sourceRequiredError": "{title} 已启用，请先选择支付来源。",
    "admin.settings.payment.configGuide": "查看支付配置说明",
    "admin.settings.payment.findProvider": "查看支持的支付方式",
    "admin.settings.openaiExperimentalScheduler.title": "OpenAI 实验调度策略",
    "admin.settings.openaiExperimentalScheduler.description": "默认关闭。开启后仅影响本网关在 OpenAI 账号间的实验性调度选择逻辑，不代表上游 OpenAI 官方能力。",
    "admin.settings.openaiExperimentalScheduler.lowRatePriorityTitle": "低倍率优先",
    "admin.settings.openaiExperimentalScheduler.lowRatePriorityDescription": "开启后优先选择计费倍率较低的账号；倍率相同时，再比较账号优先级和当前负载等。启用实验调度策略后，此开关不生效。",
    "admin.settings.openaiExperimentalScheduler.capabilityAutoDetectTitle": "上游能力自动探测与分流",
    "admin.settings.openaiExperimentalScheduler.capabilityAutoDetectDescription": "默认开启。当上游返回 Codex/订阅共享能力不支持错误时自动缓存受限能力，后续匹配请求自动跳过该上游并切换用户会话粘性。",
    "admin.settings.openaiExperimentalScheduler.oauthRateTitle": "OAuth 调度参考倍率",
    "admin.settings.openaiExperimentalScheduler.oauthRatePriorityDescription": "同一分组同时包含 API Key 和 OAuth 账号时，OAuth 账号按此倍率与已探测的 API Key 计费倍率一起排序。",
    "admin.settings.openaiExperimentalScheduler.oauthRateWeightedDescription": "同一分组同时包含 API Key 和 OAuth 账号时，计算“计费倍率”得分时，OAuth 账号按此倍率参与计算。",
    "admin.settings.openaiExperimentalScheduler.stickyWeightedTitle": "粘性加权",
    "admin.settings.openaiExperimentalScheduler.stickyWeightedDescription": "开启后 previous_response_id 和 session_hash 粘性进入高级调度打分；关闭时仍按旧逻辑硬命中粘性账号。",
    "admin.settings.openaiExperimentalScheduler.subscriptionPriorityTitle": "订阅优先",
    "admin.settings.openaiExperimentalScheduler.subscriptionPriorityDescription": "开启后先在 ChatGPT 订阅账号池中按权值选取；订阅池拿不到席位时再回退到非订阅账号池。",
    "admin.settings.openaiExperimentalScheduler.weightsTitle": "调度权值覆盖",
    "admin.settings.openaiExperimentalScheduler.weightsDescription": "留空时使用配置/环境变量值；配置未设置时使用内置默认值。页面非空设置优先。",
    "admin.settings.openaiExperimentalScheduler.defaultPlaceholder": "配置/默认：{value}",
    "admin.settings.openaiExperimentalScheduler.topKLabel": "TopK",
    "admin.settings.openaiExperimentalScheduler.priorityWeight": "优先级",
    "admin.settings.openaiExperimentalScheduler.loadWeight": "负载",
    "admin.settings.openaiExperimentalScheduler.queueWeight": "排队",
    "admin.settings.openaiExperimentalScheduler.errorRateWeight": "错误率",
    "admin.settings.openaiExperimentalScheduler.ttftWeight": "首包延迟",
    "admin.settings.openaiExperimentalScheduler.resetWeight": "重置窗口",
    "admin.settings.openaiExperimentalScheduler.quotaHeadroomWeight": "额度余量",
    "admin.settings.openaiExperimentalScheduler.upstreamCostWeight": "计费倍率",
    "admin.settings.openaiExperimentalScheduler.previousResponseWeight": "previous_response 粘性",
    "admin.settings.openaiExperimentalScheduler.sessionStickyWeight": "session_hash 粘性",
    "admin.settings.upstreamBillingProbe.title": "上游倍率与余额自动探测",
    "admin.settings.upstreamBillingProbe.description": "定期获取 API Key 账号所连接上游站点的计费倍率与余额。",
    "admin.settings.upstreamBillingProbe.enabled": "启用全局自动探测",
    "admin.settings.upstreamBillingProbe.enabledHint": "开启后，对已启用或未关闭自动检测的 API Key 账号执行定时探测。",
    "admin.settings.upstreamBillingProbe.intervalMinutes": "倍率探测间隔（分钟）",
    "admin.settings.upstreamBillingProbe.intervalHint": "范围 5–1440 分钟。",
    "admin.settings.upstreamBillingProbe.balanceIntervalMinutes": "余额读取间隔（分钟）",
    "admin.settings.upstreamBillingProbe.balanceIntervalHint": "范围 5–1440 分钟。",
    "admin.settings.apiKeyAccountCreateDefaults.title": "自定义上游账号全局默认配置",
    "admin.settings.apiKeyAccountCreateDefaults.saved": "自定义上游账号全局默认配置已保存",
    "admin.settings.apiKeyAccountCreateDefaults.saveFailed": "保存自定义上游账号全局默认配置失败",
    "admin.settings.upstreamBillingProbe.applyToAll": "应用到已有账号",
    "admin.settings.upstreamBillingProbe.applyToAllConfirm": "确认应用全局探测间隔",
    "admin.settings.upstreamBillingProbe.applyToAllSuccess": "已将全局探测间隔应用到 {count} 个已有账号",
    "admin.settings.upstreamBillingProbe.saved": "上游倍率与余额自动探测设置已保存",
    "admin.settings.upstreamBillingProbe.saveFailed": "保存上游倍率与余额自动探测设置失败",
    "admin.settings.modelWhitelistAutoSync.title": "上游模型自动同步",
    "admin.settings.modelWhitelistAutoSync.description": "按全局开关与默认周期定时拉取并更新已开启账号的上游模型白名单。",
    "admin.settings.modelWhitelistAutoSync.enabled": "启用全局自动同步",
    "admin.settings.modelWhitelistAutoSync.enabledHint": "关闭后后台定时任务将暂停自动同步；单账号仍可手动点击“立即同步”。",
    "admin.settings.modelWhitelistAutoSync.defaultEnabled": "新账号与未覆写账号默认开启",
    "admin.settings.modelWhitelistAutoSync.defaultIntervalHours": "默认同步周期（小时）",
    "admin.settings.modelWhitelistAutoSync.defaultIntervalHint": "范围 1–720 小时，作用于未单独指定周期的账号。",
    "admin.settings.modelWhitelistAutoSync.applyToAll": "应用到已有账号",
    "admin.settings.modelWhitelistAutoSync.applyToAllConfirm": "确认应用全局模型自动同步默认配置",
    "admin.settings.modelWhitelistAutoSync.applyToAllSuccess": "已将全局模型自动同步默认配置应用到 {count} 个已有账号",
    "admin.settings.modelWhitelistAutoSync.saved": "上游模型自动同步设置已保存",
    "admin.settings.modelWhitelistAutoSync.saveFailed": "保存上游模型自动同步设置失败",
    "admin.settings.openaiFastPolicy.summaryTargetModels": "目标模型",
    "admin.settings.openaiFastPolicy.summaryAllModels": "全部模型",
    "admin.settings.openaiFastPolicy.summaryOtherModels": "其他模型",
    "admin.settings.openaiFastPolicy.summaryAction.filter": "过滤",
    "admin.settings.openaiFastPolicy.summaryAction.pass": "透传",
    "admin.settings.security.passkeyDeploymentHint":
      "请由服务器运维在部署配置中将 webauthn.enabled 设为 true，填写 webauthn.rp_id（仅域名）与 webauthn.rp_origins（完整 HTTPS 来源），然后重启服务。",
    "admin.settings.site.uploadImage": "上传图片",
    "admin.settings.site.remove": "移除",
    "admin.settings.platformQuota.platform": "平台",
    "admin.settings.platformQuota.daily": "日限额 (USD)",
    "admin.settings.platformQuota.weekly": "周限额 (USD)",
    "admin.settings.platformQuota.monthly": "月限额 (USD, 30天滚动)",
    "admin.settings.platformQuota.placeholder": "不限",
    "admin.settings.defaults.defaultPlatformQuotas": "默认平台限额（注册时分配）",
    "admin.settings.defaults.defaultPlatformQuotasHint": "新用户注册时自动写入平台限额记录；已有用户不受影响。留空 = 该平台该窗口不限制。",
    "admin.settings.defaults.platformQuotaNotice": "月限额为 30 天滚动窗口，非自然月",
    "admin.settings.authSourceDefaults.platformQuotasOverride": "平台限额覆盖",
    "admin.settings.authSourceDefaults.platformQuotasOverrideHint": "留空的字段继承「系统默认平台限额」；填 0 表示禁止该窗口使用。",
    "admin.settings.unsavedChangesCount": "有 {count} 项未保存修改",
  };
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) =>
        (translations[key] ?? key).replace(/\{(\w+)\}/g, (_, token) => params?.[token] ?? `{${token}}`),
      locale: localeRef,
    }),
  };
});

const AppLayoutStub = { template: "<div><slot /></div>" };
const ToggleStub = defineComponent({
  props: {
    modelValue: {
      type: Boolean,
      default: false,
    },
  },
  emits: ["update:modelValue"],
  inheritAttrs: false,
  setup(props, { attrs, emit }) {
    return () =>
      h("input", {
        ...attrs,
        class: "toggle-stub",
        type: "checkbox",
        checked: props.modelValue,
        onChange: (event: Event) => {
          emit("update:modelValue", (event.target as HTMLInputElement).checked);
        },
      });
  },
});

const SelectStub = defineComponent({
  props: {
    modelValue: {
      type: [String, Number, Boolean, null],
      default: "",
    },
    options: {
      type: Array,
      default: () => [],
    },
    placeholder: {
      type: String,
      default: "",
    },
  },
  emits: ["update:modelValue", "change"],
  setup(props, { emit }) {
    const onChange = (event: Event) => {
      const target = event.target as HTMLSelectElement;
      emit("update:modelValue", target.value);
      const option =
        (props.options as Array<Record<string, unknown>>).find(
          (item) => String(item.value ?? "") === target.value,
        ) ?? null;
      emit("change", target.value, option);
    };

    return () =>
      h(
        "select",
        {
          class: "select-stub",
          value: props.modelValue ?? "",
          "data-placeholder": props.placeholder,
          onChange,
        },
        (props.options as Array<Record<string, unknown>>).map((option) =>
          h(
            "option",
            {
              key: `${String(option.value ?? "")}:${String(option.label ?? "")}`,
              value: option.value as string,
            },
            String(option.label ?? ""),
          ),
        ),
      );
  },
});

const ImageUploadStub = defineComponent({
  props: {
    modelValue: {
      type: String,
      default: "",
    },
    uploadLabel: {
      type: String,
      default: "",
    },
    removeLabel: {
      type: String,
      default: "",
    },
    placeholder: {
      type: String,
      default: "",
    },
  },
  setup(props) {
    return () =>
      h("div", {
        class: "image-upload-stub",
        "data-model-value": props.modelValue,
        "data-upload-label": props.uploadLabel,
        "data-remove-label": props.removeLabel,
        "data-placeholder": props.placeholder,
      });
  },
});

const baseSettingsResponse = {
  registration_enabled: true,
  email_verify_enabled: false,
  registration_email_suffix_whitelist: [],
  registration_email_domain_quota_enabled: false,
  registration_email_alias_block_enabled: false,
  registration_ip_limit_enabled: false,
  registration_ip_limit_count: 3,
  registration_ip_limit_window_hours: 24,
  promo_code_enabled: true,
  invitation_code_enabled: false,
  password_reset_enabled: false,
  totp_enabled: false,
  totp_encryption_key_configured: false,
  passkey_enabled: true,
  passkey_configured: true,
  passkey_rp_id: "sso.example.com",
  passkey_rp_origins: ["https://sso.example.com"],
  default_balance: 0,
  default_concurrency: 1,
  default_subscriptions: [],
  site_name: "Sub2API",
  site_logo: "",
  site_subtitle: "",
  api_base_url: "",
  contact_info: "",
  doc_url: "",
  home_content: "",
  compact_home_enabled: false,
  hide_ccs_import_button: false,
  table_default_page_size: 20,
  table_page_size_options: [10, 20, 50, 100],
  backend_mode_enabled: false,
  custom_menu_items: [],
  custom_endpoints: [],
  frontend_url: "",
  smtp_host: "",
  smtp_port: 587,
  smtp_username: "",
  smtp_password_configured: false,
  smtp_from_email: "",
  smtp_from_name: "",
  smtp_use_tls: true,
  turnstile_enabled: false,
  turnstile_site_key: "",
  turnstile_secret_key_configured: false,
  tencent_captcha_enabled: false,
  tencent_captcha_app_id: "",
  tencent_captcha_app_secret_key_configured: false,
  tencent_captcha_cloud_secret_id_configured: false,
  tencent_captcha_cloud_secret_key_configured: false,
  api_key_acl_trust_forwarded_ip: true,
  forwarded_client_ip_headers: [],
  linuxdo_connect_enabled: false,
  linuxdo_connect_client_id: "",
  linuxdo_connect_client_secret_configured: false,
  linuxdo_connect_redirect_url: "",
  wechat_connect_enabled: true,
  wechat_connect_app_id: "wx-app-id-123",
  wechat_connect_app_secret_configured: true,
  wechat_connect_open_enabled: false,
  wechat_connect_mp_enabled: true,
  wechat_connect_mode: "mp",
  wechat_connect_scopes: "",
  wechat_connect_redirect_url:
    "https://admin.example.com/api/v1/auth/oauth/wechat/callback",
  wechat_connect_frontend_redirect_url: "/auth/wechat/callback",
  oidc_connect_enabled: false,
  oidc_connect_provider_name: "OIDC",
  oidc_connect_client_id: "",
  oidc_connect_client_secret_configured: false,
  oidc_connect_issuer_url: "",
  oidc_connect_discovery_url: "",
  oidc_connect_authorize_url: "",
  oidc_connect_token_url: "",
  oidc_connect_userinfo_url: "",
  oidc_connect_jwks_url: "",
  oidc_connect_scopes: "openid email profile",
  oidc_connect_redirect_url: "",
  oidc_connect_frontend_redirect_url: "/auth/oidc/callback",
  oidc_connect_token_auth_method: "client_secret_post",
  oidc_connect_use_pkce: true,
  oidc_connect_validate_id_token: true,
  oidc_connect_allowed_signing_algs: "RS256,ES256,PS256",
  oidc_connect_clock_skew_seconds: 120,
  oidc_connect_require_email_verified: false,
  oidc_connect_userinfo_email_path: "",
  oidc_connect_userinfo_id_path: "",
  oidc_connect_userinfo_username_path: "",
  enable_model_fallback: false,
  fallback_model_anthropic: "",
  fallback_model_openai: "",
  fallback_model_gemini: "",
  fallback_model_antigravity: "",
  grok_default_text_model: "grok-4.5",
  grok_cross_client_model_map_enabled: false,
  enable_identity_patch: false,
  identity_patch_prompt: "",
  ops_monitoring_enabled: false,
  ops_realtime_monitoring_enabled: false,
  ops_query_mode_default: "auto",
  ops_metrics_interval_seconds: 60,
  min_claude_code_version: "",
  max_claude_code_version: "",
  allow_ungrouped_key_scheduling: false,
  openai_ttft_mode: "semantic",
  enable_fingerprint_unification: true,
  enable_metadata_passthrough: false,
  enable_cch_signing: false,
  enable_claude_oauth_system_prompt_injection: true,
  claude_oauth_system_prompt: "",
  claude_oauth_system_prompt_blocks: "",
  enable_anthropic_cache_ttl_1h_injection: false,
  rewrite_message_cache_control: false,
  enable_client_dateline_normalization: true,
  antigravity_user_agent_version: "",
  openai_codex_user_agent: "",
  payment_enabled: true,
  payment_min_amount: 1,
  payment_max_amount: 10000,
  payment_daily_limit: 50000,
  payment_order_timeout_minutes: 30,
  payment_max_pending_orders: 3,
  payment_enabled_types: [],
  payment_balance_disabled: false,
  payment_balance_recharge_multiplier: 1,
  payment_subscription_usd_to_cny_rate: 0,
  payment_recharge_fee_rate: 0,
  payment_load_balance_strategy: "round-robin",
  payment_product_name_prefix: "",
  payment_product_name_suffix: "",
  payment_help_image_url: "",
  payment_help_text: "",
  payment_cancel_rate_limit_enabled: false,
  payment_cancel_rate_limit_max: 10,
  payment_cancel_rate_limit_window: 1,
  payment_cancel_rate_limit_unit: "day",
  payment_cancel_rate_limit_window_mode: "rolling",
  payment_auto_refund_enabled: false,
  payment_auto_refund_max_amount: 0,
  payment_visible_method_alipay_source: "alipay_direct",
  payment_visible_method_wxpay_source: "invalid-source",
  payment_visible_method_alipay_enabled: true,
  payment_visible_method_wxpay_enabled: true,
  openai_low_upstream_rate_priority_enabled: false,
  openai_oauth_scheduling_rate_multiplier: 1,
  openai_advanced_scheduler_enabled: false,
  openai_advanced_scheduler_sticky_weighted_enabled: false,
  openai_advanced_scheduler_subscription_priority_enabled: false,
  openai_capability_auto_detect_enabled: true,
  openai_advanced_scheduler_lb_top_k: "",
  openai_advanced_scheduler_weight_priority: "",
  openai_advanced_scheduler_weight_load: "",
  openai_advanced_scheduler_weight_queue: "",
  openai_advanced_scheduler_weight_error_rate: "",
  openai_advanced_scheduler_weight_ttft: "",
  openai_advanced_scheduler_weight_reset: "",
  openai_advanced_scheduler_weight_quota_headroom: "",
  openai_advanced_scheduler_weight_upstream_cost: "",
  openai_advanced_scheduler_weight_previous_response: "",
  openai_advanced_scheduler_weight_session_sticky: "",
  openai_advanced_scheduler_effective_lb_top_k: "7",
  openai_advanced_scheduler_effective_weight_priority: "1",
  openai_advanced_scheduler_effective_weight_load: "1",
  openai_advanced_scheduler_effective_weight_queue: "0.7",
  openai_advanced_scheduler_effective_weight_error_rate: "0.8",
  openai_advanced_scheduler_effective_weight_ttft: "0.5",
  openai_advanced_scheduler_effective_weight_reset: "0",
  openai_advanced_scheduler_effective_weight_quota_headroom: "0",
  openai_advanced_scheduler_effective_weight_upstream_cost: "0",
  openai_advanced_scheduler_effective_weight_previous_response: "5",
  openai_advanced_scheduler_effective_weight_session_sticky: "3",
  balance_low_notify_enabled: false,
  balance_low_notify_threshold: 0,
  balance_low_notify_recharge_url: "",
  subscription_expiry_notify_enabled: true,
  account_quota_notify_enabled: false,
  account_quota_notify_emails: [],
  teams_enabled: true,
  subsite_enabled: true,
  ai_tools_enabled: true,
  personal_api_key_enabled: true,
  api_key_create_verification_enabled: true,
  bark_notify_enabled: true,
  feishu_notify_enabled: true,
  wecom_notify_enabled: true,
  // 平台限额嵌套字段（新后端契约）
  default_platform_quotas: {
    anthropic:   { daily: null, weekly: null, monthly: null },
    openai:      { daily: null, weekly: 12.5, monthly: null },
    gemini:      { daily: null, weekly: null, monthly: 200 },
    antigravity: { daily: null, weekly: null, monthly: null },
  },
};

/**
 * SettingsView is a router page: Nuxt UI's ULink/UButton read the route injection.
 * Mounting it without a router makes Vue print the component tree AND the whole
 * settings form (legal documents included) on every render - 183 MB of warnings for
 * this file alone - which floods the vitest worker RPC channel until the run dies
 * with "Timeout calling onTaskUpdate".
 */
function specRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [{ path: "/:pathMatch(.*)*", component: { template: "<div />" } }],
  });
}

/** Deep-link tests mount their own router; do not install a second one. */
function isRouterPlugin(value: unknown): boolean {
  return (
    typeof value === "object" &&
    value !== null &&
    "install" in value &&
    "push" in value &&
    "currentRoute" in value
  );
}

function mountView(extra: { plugins?: unknown[]; attachTo?: HTMLElement } = {}) {
  const plugins = extra.plugins ?? [];
  return mount(SettingsView, {
    attachTo: extra.attachTo,
    global: {
      plugins: (plugins.some(isRouterPlugin) ? plugins : [specRouter(), ...plugins]) as never[],
      stubs: {
        teleport: true,
        ThemeCustomizer: true,
        AppLayout: AppLayoutStub,
        Select: SelectStub,
        Toggle: ToggleStub,
        Icon: true,
        ConfirmDialog: true,
        PaymentProviderList: true,
        PaymentProviderDialog: true,
        GroupBadge: true,
        GroupOptionItem: true,
        ProxySelector: true,
        ImageUpload: ImageUploadStub,
        BackupSettings: true,
        GatewayIPNoticeSettings: true,
      },
    },
  });
}

function formOf(wrapper: ReturnType<typeof mountView>): Record<string, any> {
  return (wrapper.vm as unknown as { form: Record<string, any> }).form;
}

function settingsPayload(): Record<string, any> {
  const call = updateSettings.mock.calls.at(-1);
  expect(call, "updateSettings was not called").toBeDefined();
  return call![0] as Record<string, any>;
}


/** Mount SettingsView with custom payment provider list/dialog stubs. */
function mountProviderView(
  paymentProviderList: unknown,
  paymentProviderDialog: unknown = true,
) {
  return mount(SettingsView, {
    global: {
      plugins: [specRouter()],
      stubs: {
        teleport: true,
        ThemeCustomizer: true,
        AppLayout: AppLayoutStub,
        Select: SelectStub,
        Toggle: ToggleStub,
        Icon: true,
        ConfirmDialog: true,
        PaymentProviderList: paymentProviderList,
        PaymentProviderDialog: paymentProviderDialog,
        GroupBadge: true,
        GroupOptionItem: true,
        ProxySelector: true,
        ImageUpload: ImageUploadStub,
        BackupSettings: true,
        GatewayIPNoticeSettings: true,
      },
    },
  });
}

async function openPaymentTab(wrapper: ReturnType<typeof mountView>) {
  const paymentTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.payment"));

  expect(paymentTabButton).toBeDefined();
  await paymentTabButton?.trigger("mousedown");
  await flushPromises();
}

async function openSecurityTab(wrapper: ReturnType<typeof mountView>) {
  const securityTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.security"));

  expect(securityTabButton).toBeDefined();
  await securityTabButton?.trigger("mousedown");
  await flushPromises();
}

async function openGatewayTab(wrapper: ReturnType<typeof mountView>) {
  const gatewayTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.gateway"));

  expect(gatewayTabButton).toBeDefined();
  await gatewayTabButton?.trigger("mousedown");
  await flushPromises();
}

async function openUsersTab(wrapper: ReturnType<typeof mountView>) {
  const usersTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.users"));

  expect(usersTabButton).toBeDefined();
  await usersTabButton?.trigger("mousedown");
  await flushPromises();
}

async function openEmailTab(wrapper: ReturnType<typeof mountView>) {
  const emailTabButton = wrapper
    .findAll("button")
    .find((node) => node.text().includes("admin.settings.tabs.email"));

  expect(emailTabButton).toBeDefined();
  await emailTabButton?.trigger("mousedown");
  await flushPromises();
}

/**
 * SettingsView renders its own TotpStepUpDialog, but the security tab's AdminAccessKeysSettings
 * mounts a second one (that tab uses v-show, so it is always in the tree). Tree order puts the
 * nested dialog first, so `getComponent(TotpStepUpDialog)` returns that always-closed instance.
 * Select by state instead: only the dialog backing an open prompt renders the one-time-code input.
 */
function openTotpStepUpDialogs(wrapper: ReturnType<typeof mountView>) {
  return wrapper
    .findAllComponents(TotpStepUpDialog)
    .filter((dialog) => dialog.find('input[autocomplete="one-time-code"]').exists());
}

function openTotpStepUpDialog(wrapper: ReturnType<typeof mountView>) {
  const [dialog, ...rest] = openTotpStepUpDialogs(wrapper);
  expect(dialog, "the settings step-up dialog should be open").toBeDefined();
  expect(rest, "only one step-up dialog should be open").toHaveLength(0);
  return dialog!;
}

describe("admin SettingsView email domain quota copy", () => {
  it("documents the email domain quota and empty-whitelist behavior in both locales", () => {
    expect(zhCommon.auth.emailDomainRegistrationLimit).toContain("主流邮箱");
    expect(zhCommon.auth.emailDomainRegistrationLimit).toContain("联系客服");
    expect(enCommon.auth.emailDomainRegistrationLimit).toContain("mainstream email");
    expect(enCommon.auth.emailDomainRegistrationLimit).toContain("contact support");

    // 白名单 hint 描述严格默认语义（含关闭邮箱验证也严格生效）；额度语义移入独立开关的 hint。
    const zhWhitelistHint = zhSettings.settings.registration.emailSuffixWhitelistHint;
    const enWhitelistHint = enSettings.settings.registration.emailSuffixWhitelistHint;
    expect(zhWhitelistHint).toContain("留空则不限制");
    expect(zhWhitelistHint).toContain("关闭邮箱验证");
    expect(enWhitelistHint).toContain("leave empty for no restriction");
    expect(enWhitelistHint).toContain("email verification is disabled");

    const zhQuotaHint = zhSettings.settings.registration.emailDomainQuotaHint;
    const enQuotaHint = enSettings.settings.registration.emailDomainQuotaHint;
    expect(zhQuotaHint).toContain("其他可注册主域名各限注册一个账户");
    expect(zhQuotaHint).toContain("关闭时非白名单域名直接拒绝");
    expect(zhQuotaHint).toContain("关闭邮箱验证");
    expect(enQuotaHint).toContain("one account");
    expect(enQuotaHint).toContain("When disabled");
    expect(enQuotaHint).toContain("email verification is off");
  });
});

describe("admin SettingsView payment visible method controls", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getUpstreamBillingProbeSettings.mockReset();
    updateUpstreamBillingProbeSettings.mockReset();
    getModelWhitelistAutoSyncSettings.mockReset();
    updateModelWhitelistAutoSyncSettings.mockReset();
    getOllamaCloudUsageSettings.mockReset();
    updateOllamaCloudUsageSettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    showInfo.mockReset();
    verifyStepUp.mockReset();
    verifyStepUp.mockResolvedValue({ verified: true, expires_in: 900 });
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getRateLimit429CooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_seconds: 5,
    });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
    });
    getBetaPolicySettings.mockResolvedValue({
      rules: [],
    });
    getUpstreamBillingProbeSettings.mockResolvedValue({
      enabled: true,
      interval_minutes: 30,
    });
    updateUpstreamBillingProbeSettings.mockImplementation(async (payload) => payload);
    getModelWhitelistAutoSyncSettings.mockResolvedValue({
      enabled: true,
      default_interval_hours: 1,
    });
    updateModelWhitelistAutoSyncSettings.mockImplementation(async (payload) => payload);
    getOllamaCloudUsageSettings.mockResolvedValue({
      enabled: false,
      interval_minutes: 60,
      debounce_minutes: 1,
    });
    updateOllamaCloudUsageSettings.mockImplementation(async (payload) => payload);
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({
      items: [],
    });
    getProviders.mockResolvedValue({
      data: [],
    });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it.each(["totp_enabled", "step_up_enabled", "login_shape_disguise_enabled"])("saves enabled %s without requesting a code", async (field) => {
    const wrapper = mountView();
    await flushPromises();
    (wrapper.vm as unknown as { form: Record<string, unknown> }).form[field] = true;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(updateSettings.mock.calls[0]?.[0][field]).toBe(true);
    expect(verifyStepUp).not.toHaveBeenCalled();
    expect(openTotpStepUpDialogs(wrapper)).toHaveLength(0);
    wrapper.unmount();
  });

  it.each(["totp_enabled", "step_up_enabled"])("retries disabling %s only after the current authenticator code is verified", async (field) => {
    getSettings.mockResolvedValueOnce({ ...baseSettingsResponse, [field]: true });
    updateSettings.mockRejectedValueOnce({ status: 403, reason: "STEP_UP_REQUIRED", message: "Current TOTP required" });
    const wrapper = mountView();
    await flushPromises();
    (wrapper.vm as unknown as { form: Record<string, unknown> }).form[field] = false;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    const original = updateSettings.mock.calls[0]?.[0];
    const dialog = openTotpStepUpDialog(wrapper);
    expect(dialog.findAll('.totp-code-input span[aria-hidden="true"]')).toHaveLength(6);
    await dialog.get('input[autocomplete="one-time-code"]').setValue("123456");
    await flushPromises();
    expect(verifyStepUp).toHaveBeenCalledWith("123456");
    expect(updateSettings).toHaveBeenCalledTimes(2);
    expect(updateSettings).toHaveBeenNthCalledWith(2, original);
    expect(original[field]).toBe(false);
    expect(original).not.toHaveProperty("security_server_code");
    expect(showSuccess).toHaveBeenCalled();
    wrapper.unmount();
  });

  it("does not save or retry when fresh TOTP verification is cancelled", async () => {
    updateSettings.mockRejectedValueOnce({ status: 403, reason: "STEP_UP_REQUIRED" });
    const wrapper = mountView();
    await flushPromises();
    showError.mockClear();
    // The incremental save only fires when something changed.
    formOf(wrapper).site_name = "Step Up Site";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    await openTotpStepUpDialog(wrapper).get('[data-testid="stepup-cancel"]').trigger("click");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(verifyStepUp).not.toHaveBeenCalled();
    expect(showError).not.toHaveBeenCalled();
    expect(showSuccess).not.toHaveBeenCalled();
    expect(updateWebSearchEmulationConfig).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("keeps the verification dialog open after an invalid authenticator code", async () => {
    updateSettings.mockRejectedValueOnce({ status: 403, code: "STEP_UP_REQUIRED" });
    verifyStepUp.mockRejectedValueOnce({ status: 400, message: "Authenticator code expired" });
    const wrapper = mountView();
    await flushPromises();
    showError.mockClear();
    formOf(wrapper).site_name = "Step Up Site";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    const dialog = openTotpStepUpDialog(wrapper);
    await dialog.get('input[autocomplete="one-time-code"]').setValue("111111");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(showError).toHaveBeenCalledWith("Authenticator code expired");
    expect(showSuccess).not.toHaveBeenCalled();
    expect(dialog.get('input[autocomplete="one-time-code"]').element).toHaveProperty("value", "");
    await dialog.get('button').trigger("click");
    await flushPromises();
    wrapper.unmount();
  });

  it("submits the Codex ticket harvest toggle", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_codex_ticket_enabled: false,
    });
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);
    const toggle = wrapper.get("#codex-ticket-enabled");
    await toggle.setValue(true);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings.mock.calls[0]?.[0].openai_codex_ticket_enabled).toBe(true);
    wrapper.unmount();
  });

  it("loads the masked Codex harvest proxy and submits a replacement URL", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_codex_ticket_harvest_proxy_url: "http://user:***@old.example.com:8080",
      openai_codex_ticket_harvest_proxy_configured: true,
    });
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);
    const input = wrapper.get<HTMLInputElement>("#codex-ticket-harvest-proxy");
    expect(input.element.value).toBe("http://user:***@old.example.com:8080");
    await input.setValue("socks5h://user:new-secret@new.example.com:1080");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings.mock.calls[0]?.[0].openai_codex_ticket_harvest_proxy_url)
      .toBe("socks5h://user:new-secret@new.example.com:1080");
    expect(updateSettings.mock.calls[0]?.[0]).not.toHaveProperty("openai_codex_ticket_harvest_proxy_configured");
    wrapper.unmount();
  });

  it("loads and saves the open button visibility for each custom menu", async () => {
    const menuItems = [
      { id: "docs", label: "Docs", url: "https://example.com/docs", icon_svg: "", visibility: "user", sort_order: 0 },
      { id: "help", label: "Help", url: "https://example.com/help", icon_svg: "", visibility: "user", sort_order: 1, hide_open_button: true },
    ];
    getSettings.mockResolvedValue({ ...baseSettingsResponse, custom_menu_items: menuItems });
    const wrapper = mountView();
    await flushPromises();

    const toggles = wrapper.findAll<HTMLInputElement>('[data-testid="custom-menu-hide-open-button"]');
    expect(toggles.map(toggle => toggle.element.checked)).toEqual([false, true]);
    await toggles[0].setValue(true);
    await toggles[1].setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(expect.objectContaining({
      custom_menu_items: [
        { ...menuItems[0], hide_open_button: true },
        { ...menuItems[1], hide_open_button: false },
      ],
    }));
    wrapper.unmount();
  });

  it("submits the compact home page toggle", async () => {
    const wrapper = mountView();
    await flushPromises();

    const toggle = wrapper.get('[data-testid="compact-home-toggle"]');
    expect((toggle.element as HTMLInputElement).checked).toBe(false);

    await toggle.setValue(true);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({ compact_home_enabled: true }),
    );
  });

  it("shows the site theme panel on the appearance tab without the settings save button", async () => {
    const wrapper = mountView();
    await flushPromises();
    expect(wrapper.findComponent(ThemeCustomizer).exists()).toBe(false);

    const tab = wrapper
      .findAll("button")
      .find((node) => node.text().includes("admin.settings.tabs.appearance"));
    expect(tab).toBeDefined();
    await tab!.trigger("mousedown");
    await flushPromises();

    expect(wrapper.findComponent(ThemeCustomizer).exists()).toBe(true);
    const save = wrapper
      .findAll('button[type="submit"]')
      .find((node) => node.text().includes("admin.settings.saveSettings"));
    expect(save?.isVisible()).toBe(false);
    wrapper.unmount();
  });

  it("keeps backup and appearance panels mounted across tab switches with settings-tab-hidden so unsaved drafts and preview survive", async () => {
    let backupMounts = 0;
    let appearanceMounts = 0;
    const BackupSpy = defineComponent({
      name: "BackupSettings",
      mounted() {
        backupMounts += 1;
      },
      template: '<div data-testid="backup-spy">backup</div>',
    });
    const AppearanceSpy = defineComponent({
      name: "ThemeCustomizer",
      mounted() {
        appearanceMounts += 1;
      },
      template: '<div data-testid="appearance-spy">appearance</div>',
    });

    const wrapper = mount(SettingsView, {
      attachTo: document.body,
      global: {
        plugins: [specRouter()],
        stubs: {
          teleport: true,
          ThemeCustomizer: AppearanceSpy,
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Toggle: ToggleStub,
          Icon: true,
          ConfirmDialog: true,
          PaymentProviderList: true,
          PaymentProviderDialog: true,
          GroupBadge: true,
          GroupOptionItem: true,
          ProxySelector: true,
          ImageUpload: ImageUploadStub,
          BackupSettings: BackupSpy,
          GatewayIPNoticeSettings: true,
        },
      },
    });
    await flushPromises();

    // Neither tab mounts eagerly before first visit
    expect(backupMounts).toBe(0);
    expect(appearanceMounts).toBe(0);

    const clickTab = async (tabKey: string) => {
      const btn = wrapper
        .findAll("button")
        .find((node) => node.text().includes(`admin.settings.tabs.${tabKey}`));
      expect(btn, `tab ${tabKey}`).toBeDefined();
      await btn!.trigger("mousedown");
      await flushPromises();
    };

    // Visit backup -> mounts once
    await clickTab("backup");
    expect(backupMounts).toBe(1);
    expect(wrapper.get("#settings-backup").classes()).not.toContain("settings-tab-hidden");
    expect(wrapper.get("#settings-backup").isVisible()).toBe(true);

    // Visit appearance -> mounts once; backup stays mounted but hidden
    await clickTab("appearance");
    expect(appearanceMounts).toBe(1);
    expect(backupMounts).toBe(1);
    expect(wrapper.get("#settings-backup").classes()).toContain("settings-tab-hidden");
    expect(wrapper.get("#settings-backup").isVisible()).toBe(false);
    expect(wrapper.get('[data-testid="settings-appearance"]').classes()).not.toContain("settings-tab-hidden");
    expect(wrapper.get('[data-testid="settings-appearance"]').isVisible()).toBe(true);

    // Switch back to general, then back to backup and appearance -> zero remounts
    await clickTab("general");
    expect(wrapper.get('[data-testid="settings-appearance"]').classes()).toContain("settings-tab-hidden");
    expect(wrapper.get('[data-testid="settings-appearance"]').isVisible()).toBe(false);

    await clickTab("backup");
    expect(backupMounts).toBe(1);
    expect(wrapper.get("#settings-backup").classes()).not.toContain("settings-tab-hidden");
    expect(wrapper.get("#settings-backup").isVisible()).toBe(true);

    await clickTab("appearance");
    expect(appearanceMounts).toBe(1);
    expect(wrapper.get('[data-testid="settings-appearance"]').classes()).not.toContain("settings-tab-hidden");
    expect(wrapper.get('[data-testid="settings-appearance"]').isVisible()).toBe(true);

    wrapper.unmount();
  });

  it("renders panel rate limit card and saves settings", async () => {
    getPanelRateLimitSettings.mockClear();
    updatePanelRateLimitSettings.mockClear();
    getPanelRateLimitSettings.mockResolvedValue({
      enabled: true,
      user_rpm: 240,
      heavy_rpm: 60,
      exempt_admin: true,
      public_ip_rpm: 300,
    });
    updatePanelRateLimitSettings.mockImplementation(async (payload) => payload);

    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    expect(getPanelRateLimitSettings).toHaveBeenCalled();
    expect(wrapper.text()).toContain("admin.settings.panelRateLimit.title");
    await wrapper.get('[data-hint-trigger][aria-label="admin.settings.panelRateLimit.title"]').trigger("click");
    await flushPromises();
    expect(document.body.querySelector('[role="tooltip"]')?.textContent ?? wrapper.text()).toContain("admin.settings.panelRateLimit.proxySafeNote");

    const userRpmInput = wrapper.find('[data-testid="panel-rate-limit-user-rpm"]');
    expect(userRpmInput.exists()).toBe(true);
    await userRpmInput.setValue("120");

    const saveButton = wrapper.find('[data-testid="panel-rate-limit-save"]');
    expect(saveButton.exists()).toBe(true);
    await saveButton.trigger("click");
    await flushPromises();

    expect(updatePanelRateLimitSettings).toHaveBeenCalledWith({
      enabled: true,
      user_rpm: 120,
      heavy_rpm: 60,
      exempt_admin: true,
      public_ip_rpm: 300,
    });
    expect(showSuccess).toHaveBeenCalled();
  });

  it("does not render legacy visible payment method controls", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    expect(wrapper.text()).not.toContain("可见方式");
    expect(wrapper.text()).not.toContain("支付来源");
  });

  it("shows valid passkey RP configuration and persists the sign-in toggle", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const settings = wrapper.get('[data-testid="passkey-settings"]');
    const toggle = settings.get('[data-testid="passkey-toggle"]');
    expect(toggle.attributes("disabled")).toBeUndefined();
    expect(settings.text()).toContain("sso.example.com");
    expect(settings.text()).toContain("https://sso.example.com");
    expect(settings.text()).not.toContain("webauthn.enabled");

    await toggle.setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({ passkey_enabled: false }),
    );
  });

  it("人机验证切换到腾讯天御并保存四项配置", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    await masterToggle.setValue(true);
    // 默认选中 Turnstile
    expect(wrapper.text()).toContain("admin.settings.turnstile.siteKey");

    await wrapper.get('[data-testid="captcha-provider-tencent"]').trigger("click");
    await flushPromises();

    const card = wrapper
      .findAll(".settings-section")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.text()).not.toContain("admin.settings.turnstile.siteKey");
    expect(card!.get('a[href="https://console.cloud.tencent.com/captcha"]').exists()).toBe(true);
    expect(card!.get('a[href="https://console.cloud.tencent.com/cam/capi"]').exists()).toBe(true);
    expect(
      card!.get('a[href="https://cloud.tencent.com/document/product/1110/36841"]').exists(),
    ).toBe(true);
    const inputs = card!.findAll("input").filter((input) => input.attributes("type") !== "checkbox");
    await inputs[0]!.setValue("123456789");
    await inputs[1]!.setValue("app-secret-value");
    await inputs[2]!.setValue("cloud-secret-id-value");
    await inputs[3]!.setValue("cloud-secret-key-value");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    expect(payload).toMatchObject({
      tencent_captcha_enabled: true,
      tencent_captcha_app_id: "123456789",
      tencent_captcha_app_secret_key: "app-secret-value",
      tencent_captcha_cloud_secret_id: "cloud-secret-id-value",
      tencent_captcha_cloud_secret_key: "cloud-secret-key-value",
    });
    // Both other providers were already off, so the incremental payload keeps them out.
    expect(payload).not.toHaveProperty("turnstile_enabled");
    expect(payload).not.toHaveProperty("aliyun_captcha_enabled");
  });

  it("腾讯天御切换到国际站后保存站点并更新控制台入口", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    await wrapper.get('[data-testid="captcha-enabled-toggle"]').setValue(true);
    await wrapper.get('[data-testid="captcha-provider-tencent"]').trigger("click");
    await wrapper.get('[data-testid="tencent-captcha-region-intl"]').trigger("click");

    const card = wrapper
      .findAll(".settings-section")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.get('a[href="https://console.tencentcloud.com/captcha/graphical"]').exists()).toBe(
      true,
    );
    expect(card!.get('a[href="https://console.tencentcloud.com/cam/capi"]').exists()).toBe(true);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        tencent_captcha_enabled: true,
        tencent_captcha_region: "intl",
      }),
    );
  });

  it("人机验证切换到阿里云并保存配置", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    await masterToggle.setValue(true);

    await wrapper.get('[data-testid="captcha-provider-aliyun"]').trigger("click");
    await flushPromises();

    const card = wrapper
      .findAll(".settings-section")
      .find((node) => node.text().includes("admin.settings.captcha.title"));
    expect(card).toBeDefined();
    expect(card!.text()).toContain("admin.settings.aliyunCaptcha.region");
    expect(card!.text()).not.toContain("admin.settings.turnstile.siteKey");
    const inputs = card!.findAll("input").filter((input) => input.attributes("type") !== "checkbox");
    await inputs[0]!.setValue("prefix-1");
    await inputs[1]!.setValue("scene-1");
    await inputs[2]!.setValue("ak-id");
    await inputs[3]!.setValue("ak-secret-value");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    expect(payload).toMatchObject({
      aliyun_captcha_enabled: true,
      aliyun_captcha_prefix: "prefix-1",
      aliyun_captcha_scene_id: "scene-1",
      aliyun_captcha_access_key_id: "ak-id",
      aliyun_captcha_access_key_secret: "ak-secret-value",
    });
    expect(payload).not.toHaveProperty("turnstile_enabled");
    expect(payload).not.toHaveProperty("tencent_captcha_enabled");
  });

  it("关闭人机验证总开关会同时关闭所有服务商", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      tencent_captcha_enabled: true,
      tencent_captcha_app_id: "123456789",
      tencent_captcha_app_secret_key_configured: true,
      tencent_captcha_cloud_secret_id_configured: true,
      tencent_captcha_cloud_secret_key_configured: true,
    });
    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const masterToggle = wrapper.get('[data-testid="captcha-enabled-toggle"]');
    expect((masterToggle.element as HTMLInputElement).checked).toBe(true);
    // 加载后选中项跟随已启用的服务商
    expect(wrapper.text()).toContain("admin.settings.tencentCaptcha.appId");

    await masterToggle.setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    expect(payload).toMatchObject({ tencent_captcha_enabled: false });
    // turnstile/aliyun were already off before the toggle; nothing to resend.
    expect(payload).not.toHaveProperty("turnstile_enabled");
    expect(payload).not.toHaveProperty("aliyun_captcha_enabled");
  });

  it("disables passkey sign-in when the RP configuration is unavailable", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      passkey_enabled: false,
      passkey_configured: false,
      passkey_rp_id: "",
      passkey_rp_origins: [],
    });
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const settings = wrapper.get('[data-testid="passkey-settings"]');
    expect(settings.get('[data-testid="passkey-toggle"]').attributes("disabled")).toBeDefined();
    const status = settings.get('[data-testid="passkey-config-status"]');
    expect(status.text()).toContain(
      "admin.settings.security.passkeyNotConfigured",
    );
    expect(status.text()).toContain("webauthn.enabled");
    expect(status.text()).toContain("webauthn.rp_id");
    expect(status.text()).toContain("webauthn.rp_origins");
    expect(status.text()).toContain("然后重启服务");
  });

  it("loads, edits, validates, and saves forwarded client-IP headers", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      api_key_acl_trust_forwarded_ip: false,
      forwarded_client_ip_headers: ["cf-connecting-ip", "X-Real-IP"],
    });
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const card = wrapper
      .findAll(".settings-section")
      .find((node) => node.text().includes("admin.settings.apiKeyAcl.title"));
    expect(card).toBeDefined();
    const toggle = card!.get('input[type="checkbox"]');
    expect((toggle.element as HTMLInputElement).checked).toBe(false);
    expect(card!.find('[data-testid="forwarded-client-ip-headers-input"]').exists()).toBe(false);

    await toggle.setValue(true);
    expect(card!.findAll('[data-testid="forwarded-client-ip-header-tag"]')).toHaveLength(2);
    expect(card!.text()).toContain("Cf-Connecting-Ip");
    expect(card!.text()).toContain("X-Real-Ip");
    showError.mockClear();

    const input = card!.get('[data-testid="forwarded-client-ip-headers-input"]');
    await input.setValue("x-client-ip");
    await input.trigger("keydown", { key: "Enter" });
    await input.setValue("X-CLIENT-IP");
    await input.trigger("keydown", { key: "Enter" });
    await input.setValue("invalid header");
    await input.trigger("keydown", { key: "Enter" });
    expect(showError).toHaveBeenCalledTimes(1);
    expect(card!.findAll('[data-testid="forwarded-client-ip-header-tag"]')).toHaveLength(3);

    const realIpTag = card!
      .findAll('[data-testid="forwarded-client-ip-header-tag"]')
      .find((tag) => tag.text().includes("X-Real-Ip"));
    expect(realIpTag).toBeDefined();
    await realIpTag!.get("button").trigger("click");
    expect(card!.text()).not.toContain("X-Real-Ip");

    await toggle.setValue(false);
    expect(card!.find('[data-testid="forwarded-client-ip-headers-input"]').exists()).toBe(false);
    await toggle.setValue(true);
    expect(card!.text()).toContain("X-Client-Ip");

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        api_key_acl_trust_forwarded_ip: true,
        forwarded_client_ip_headers: ["Cf-Connecting-Ip", "X-Client-Ip"],
      }),
    );
  });

  it("links payment guidance to README sections instead of removed payment docs", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    const paymentLinks = wrapper
      .findAll("a")
      .filter((node) =>
        ["查看支付配置说明", "查看支持的支付方式"].includes(node.text()),
      );

    expect(paymentLinks).toHaveLength(2);
    expect(paymentLinks[0]?.attributes("href")).toBe(
      "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md",
    );
    expect(paymentLinks[1]?.attributes("href")).toBe(
      "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md#支持的支付方式",
    );
    for (const link of paymentLinks) {
      expect(link.attributes("href")).toContain("docs/PAYMENT");
    }
  });

  it("does not submit legacy visible payment method settings", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);
    formOf(wrapper).payment_product_name_prefix = "Legacy check";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    const payload = updateSettings.mock.calls[0]?.[0];
    expect(payload).not.toHaveProperty("payment_visible_method_alipay_source");
    expect(payload).not.toHaveProperty("payment_visible_method_wxpay_source");
    expect(payload).not.toHaveProperty("payment_visible_method_alipay_enabled");
    expect(payload).not.toHaveProperty("payment_visible_method_wxpay_enabled");
  });

  it("submits the admin recharge affiliate rebate setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      affiliate_enabled: true,
      affiliate_admin_recharge_enabled: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    // The loaded value already matches the server: an untouched form must not resend settings.
    expect(updateSettings).not.toHaveBeenCalled();
    expect(formOf(wrapper).affiliate_admin_recharge_enabled).toBe(true);

    // A real edit is still sent, and only that field.
    formOf(wrapper).affiliate_admin_recharge_enabled = false;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    const payload = settingsPayload();
    expect(payload).toMatchObject({ affiliate_admin_recharge_enabled: false });
    expect(payload).not.toHaveProperty("affiliate_enabled");
  });

  it("submits Anthropic cache TTL injection gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      enable_anthropic_cache_ttl_1h_injection: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect(formOf(wrapper).enable_anthropic_cache_ttl_1h_injection).toBe(true);

    formOf(wrapper).enable_anthropic_cache_ttl_1h_injection = false;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(settingsPayload()).toMatchObject({
      enable_anthropic_cache_ttl_1h_injection: false,
    });
  });

  it("submits message cache_control rewrite gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      rewrite_message_cache_control: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect(formOf(wrapper).rewrite_message_cache_control).toBe(true);

    formOf(wrapper).rewrite_message_cache_control = false;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(settingsPayload()).toMatchObject({ rewrite_message_cache_control: false });
  });

  it("submits Claude OAuth system prompt injection gateway settings", async () => {
    const blocks = `[{"type":"text","text":"custom block","cache_control":true}]`;
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      enable_claude_oauth_system_prompt_injection: false,
      claude_oauth_system_prompt_blocks: blocks,
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    // Nothing is dirty: the saved values stay untouched and no request goes out.
    expect(updateSettings).not.toHaveBeenCalled();

    // A real edit to the prompt blocks is normalised before it is sent.
    const editorBlocks = (wrapper.vm as unknown as {
      claudeOAuthSystemPromptBlocks: Array<{ text: string }>;
    }).claudeOAuthSystemPromptBlocks;
    editorBlocks[0]!.text = "custom block v2";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    expect(JSON.parse(payload.claude_oauth_system_prompt_blocks)).toEqual([
      {
        enabled: true,
        type: "text",
        text: "custom block v2",
        cache_control: {
          type: "ephemeral",
          ttl: "5m",
        },
      },
    ]);
    // The flag itself was not edited, so the server keeps its loaded value.
    expect(payload).not.toHaveProperty("enable_claude_oauth_system_prompt_injection");
  });

  it("submits Antigravity user agent version gateway setting", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      antigravity_user_agent_version: "1.23.2",
    });

    const wrapper = mountView();

    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect(formOf(wrapper).antigravity_user_agent_version).toBe("1.23.2");

    formOf(wrapper).antigravity_user_agent_version = "1.24.0";
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(settingsPayload()).toMatchObject({ antigravity_user_agent_version: "1.24.0" });
  });

  it("updates provider enablement immediately and reloads providers", async () => {
    const provider = {
      id: 7,
      provider_key: "alipay",
      name: "Official Alipay",
      config: {},
      supported_types: ["alipay"],
      enabled: false,
      payment_mode: "",
      refund_enabled: false,
      allow_user_refund: false,
      limits: "",
      sort_order: 0,
    };
    getProviders.mockReset();
    getProviders
      .mockResolvedValueOnce({ data: [provider] })
      .mockResolvedValueOnce({ data: [{ ...provider, enabled: true }] });
    updateProvider.mockResolvedValue({ data: { ...provider, enabled: true } });

    const PaymentProviderListStub = defineComponent({
      emits: ["toggleField"],
      setup(_, { emit }) {
        return () =>
          h(
            "button",
            {
              class: "provider-toggle-stub",
              onClick: () => emit("toggleField", provider, "enabled"),
            },
            "toggle provider",
          );
      },
    });

    const wrapper = mount(SettingsView, {
      global: {
        plugins: [specRouter()],
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Toggle: ToggleStub,
          Icon: true,
          ConfirmDialog: true,
          PaymentProviderList: PaymentProviderListStub,
          PaymentProviderDialog: true,
          GroupBadge: true,
          GroupOptionItem: true,
          ProxySelector: true,
          ImageUpload: ImageUploadStub,
          BackupSettings: true,
          GatewayIPNoticeSettings: true,
        },
      },
    });

    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.get(".provider-toggle-stub").trigger("click");
    await flushPromises();

    expect(updateProvider).toHaveBeenCalledWith(7, { enabled: true });
    expect(getProviders).toHaveBeenCalledTimes(2);
  });

  const providerFixture = {
    id: 7,
    provider_key: "alipay",
    name: "Official Alipay",
    config: {},
    supported_types: ["alipay"],
    enabled: false,
    payment_mode: "",
    refund_enabled: false,
    allow_user_refund: false,
    limits: "",
    sort_order: 0,
  }

  function providerListStub(provider: Record<string, unknown>, events?: { reorder?: () => void }) {
    return defineComponent({
      emits: ["edit", "reorder"],
      setup(_, { emit }) {
        return () =>
          h("div", [
            h(
              "button",
              { class: "provider-edit-stub", onClick: () => emit("edit", provider) },
              "edit provider",
            ),
            h(
              "button",
              {
                class: "provider-reorder-stub",
                onClick: () => {
                  if (events?.reorder) events.reorder()
                  emit("reorder", [
                    { id: 1, sort_order: 2 },
                    { id: 2, sort_order: 1 },
                  ])
                },
              },
              "reorder providers",
            ),
          ]);
      },
    });
  }

  function providerDialogStub(payload: Record<string, unknown>) {
    return defineComponent({
      emits: ["save"],
      setup(_, { emit, expose }) {
        expose({ reset: vi.fn(), loadProvider: vi.fn() });
        return () =>
          h(
            "button",
            { class: "provider-save-stub", onClick: () => emit("save", payload) },
            "save provider",
          );
      },
    });
  }

  it("saves an edited payment provider after TOTP step-up verification", async () => {
    getProviders.mockReset();
    getProviders
      .mockResolvedValueOnce({ data: [providerFixture] })
      .mockResolvedValue({ data: [{ ...providerFixture, name: "Edited Provider" }] });
    updateProvider
      .mockRejectedValueOnce({
        status: 403,
        reason: "STEP_UP_REQUIRED",
        message: "This operation requires recent two-factor verification",
      })
      .mockResolvedValue({ data: { ...providerFixture, name: "Edited Provider" } });

    const wrapper = mountProviderView(
      providerListStub(providerFixture),
      providerDialogStub({ name: "Edited Provider" }),
    );
    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.get(".provider-edit-stub").trigger("click");
    await wrapper.get(".provider-save-stub").trigger("click");
    await flushPromises();

    // First save was rejected by the backend's step-up gate; no English toast.
    expect(updateProvider).toHaveBeenCalledTimes(1);
    const dialog = openTotpStepUpDialog(wrapper);
    expect(dialog.findAll('.totp-code-input span[aria-hidden="true"]')).toHaveLength(6);

    await dialog.get('input[autocomplete="one-time-code"]').setValue("123456");
    await flushPromises();

    expect(verifyStepUp).toHaveBeenCalledWith("123456");
    expect(updateProvider).toHaveBeenCalledTimes(2);
    expect(updateProvider).toHaveBeenNthCalledWith(2, 7, { name: "Edited Provider" });
    expect(showError).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("does not save and reports the operation was not executed when TOTP verification is cancelled", async () => {
    getProviders.mockReset();
    getProviders.mockResolvedValue({ data: [providerFixture] });
    updateProvider.mockReset();
    updateProvider.mockRejectedValue({
      status: 403,
      reason: "STEP_UP_REQUIRED",
      message: "This operation requires recent two-factor verification",
    });

    const wrapper = mountProviderView(
      providerListStub(providerFixture),
      providerDialogStub({ name: "Edited Provider" }),
    );
    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.get(".provider-edit-stub").trigger("click");
    await wrapper.get(".provider-save-stub").trigger("click");
    await flushPromises();

    await openTotpStepUpDialog(wrapper).get('[data-testid="stepup-cancel"]').trigger("click");
    await flushPromises();

    expect(updateProvider).toHaveBeenCalledTimes(1);
    expect(verifyStepUp).not.toHaveBeenCalled();
    expect(showInfo).toHaveBeenCalledWith("stepUp.cancelled");
    expect(showError).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("retries a provider reorder batch after a single shared TOTP verification", async () => {
    getProviders.mockReset();
    getProviders.mockResolvedValue({ data: [providerFixture] });
    updateProvider.mockReset();
    updateProvider
      .mockRejectedValueOnce({
        status: 403,
        reason: "STEP_UP_REQUIRED",
        message: "This operation requires recent two-factor verification",
      })
      .mockRejectedValueOnce({
        status: 403,
        reason: "STEP_UP_REQUIRED",
        message: "This operation requires recent two-factor verification",
      })
      .mockResolvedValue({ data: providerFixture });

    const wrapper = mountProviderView(providerListStub(providerFixture));
    await flushPromises();
    await openPaymentTab(wrapper);
    await wrapper.get(".provider-reorder-stub").trigger("click");
    await flushPromises();

    const dialogs = openTotpStepUpDialogs(wrapper);
    expect(dialogs).toHaveLength(1);
    await dialogs[0].get('input[autocomplete="one-time-code"]').setValue("654321");
    await flushPromises();

    expect(verifyStepUp).toHaveBeenCalledTimes(1);
    expect(updateProvider).toHaveBeenCalledTimes(4);
    expect(updateProvider).toHaveBeenNthCalledWith(3, 1, { sort_order: 2 });
    expect(updateProvider).toHaveBeenNthCalledWith(4, 2, { sort_order: 1 });
    expect(showError).not.toHaveBeenCalled();
    wrapper.unmount();
  });

  it("renders advanced scheduler copy as local experimental gateway policy", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    expect(wrapper.text()).toContain("OpenAI 实验调度策略");
    expect(wrapper.text()).toContain(
      "默认关闭。开启后仅影响本网关在 OpenAI 账号间的实验性调度选择逻辑",
    );
    expect(wrapper.text()).not.toContain("OpenAI 高级调度器");
  });

  it("summarizes target and other-model actions, then switches to all models", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_fast_policy_settings: {
        rules: [
          {
            service_tier: "all",
            action: "filter",
            scope: "all",
            model_whitelist: ["gpt-5.6-sol"],
            fallback_action: "pass",
          },
        ],
      },
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const summary = wrapper.get('[data-testid="openai-fast-policy-summary-0"]');
    expect(summary.text()).toContain("目标模型");
    expect(summary.text()).toContain("过滤");
    expect(summary.text()).toContain("其他模型");
    expect(summary.text()).toContain("透传");

    await wrapper
      .get(
        '[role="group"][aria-labelledby="openai-fast-policy-models-label-0"] input[type="text"]',
      )
      .setValue("");
    expect(summary.text()).toContain("全部模型");
    expect(summary.text()).toContain("过滤");
    expect(summary.text()).not.toContain("其他模型");
    expect(summary.text()).not.toContain("透传");
  });

  it("loads and saves upstream billing probe settings from the gateway tab", async () => {
    getUpstreamBillingProbeSettings.mockResolvedValueOnce({
      enabled: false,
      interval_minutes: 45,
      balance_interval_minutes: 15,
    });

    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="upstream-billing-probe-settings"]');
    expect(card.isVisible()).toBe(true);
    expect(card.text()).toContain("上游倍率与余额自动探测");
    expect(
      (card.get('[data-testid="upstream-billing-probe-enabled"]').element as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(card.find('[data-testid="upstream-billing-probe-interval"]').exists()).toBe(false);
    expect(card.find('[data-testid="upstream-billing-probe-balance-interval"]').exists()).toBe(false);

    await card.get('[data-testid="upstream-billing-probe-enabled"]').setValue(true);
    await card.get('[data-testid="upstream-billing-probe-interval"]').setValue(60);
    await card.get('[data-testid="upstream-billing-probe-balance-interval"]').setValue(20);
    await card.get('[data-testid="upstream-billing-probe-save"]').trigger("click");
    await flushPromises();

    expect(updateUpstreamBillingProbeSettings).toHaveBeenCalledWith({
      enabled: true,
      interval_minutes: 60,
      balance_interval_minutes: 20,
    });
    expect(showSuccess).toHaveBeenCalledWith("上游倍率与余额自动探测设置已保存");
  });

  it("loads and saves model whitelist auto-sync settings from the gateway tab", async () => {
    getModelWhitelistAutoSyncSettings.mockResolvedValueOnce({
      enabled: false,
      default_interval_hours: 6,
    });

    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="model-whitelist-auto-sync-settings"]');
    expect(card.isVisible()).toBe(true);
    expect(card.text()).toContain("上游模型自动同步");
    expect(
      (card.get('[data-testid="model-whitelist-auto-sync-enabled"]').element as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(card.find('[data-testid="model-whitelist-auto-sync-interval"]').exists()).toBe(false);

    await card.get('[data-testid="model-whitelist-auto-sync-enabled"]').setValue(true);
    await card.get('[data-testid="model-whitelist-auto-sync-default-enabled"]').setValue(false);
    await card.get('[data-testid="model-whitelist-auto-sync-interval"]').setValue(12);
    await card.get('[data-testid="model-whitelist-auto-sync-save"]').trigger("click");
    await flushPromises();

    expect(updateModelWhitelistAutoSyncSettings).toHaveBeenCalledWith({
      enabled: true,
      default_enabled: false,
      default_interval_hours: 12,
    });
    expect(showSuccess).toHaveBeenCalledWith("上游模型自动同步设置已保存");

    // One-click apply global model auto-sync defaults to existing accounts.
    confirmMock.mockResolvedValueOnce(true);
    await card.get('[data-testid="model-whitelist-auto-sync-apply-defaults"]').trigger("click");
    await flushPromises();
    expect(applyModelWhitelistAutoSyncDefaults).toHaveBeenCalledWith({ reset_overrides: true });
  });

  it("loads and saves custom API-key account global create defaults and applies probe defaults (#1256)", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const createDefaultsCard = wrapper.get('[data-testid="apikey-account-create-defaults-settings"]');
    expect(createDefaultsCard.isVisible()).toBe(true);
    expect(createDefaultsCard.text()).toContain("自定义上游账号全局默认配置");

    await createDefaultsCard.get('[data-testid="apikey-create-default-pool-mode"]').setValue(false);
    await createDefaultsCard.get('[data-testid="apikey-create-default-balance-threshold"]').setValue(25);
    await createDefaultsCard.get('[data-testid="apikey-account-create-defaults-save"]').trigger("click");
    await flushPromises();

    expect(updateAPIKeyAccountCreateDefaults).toHaveBeenCalledWith(
      expect.objectContaining({
        pool_mode_enabled: false,
        upstream_balance_alert_threshold: 25,
      }),
    );
    expect(showSuccess).toHaveBeenCalledWith("自定义上游账号全局默认配置已保存");

    const probeCard = wrapper.get('[data-testid="upstream-billing-probe-settings"]');
    confirmMock.mockResolvedValueOnce(true);
    await probeCard.get('[data-testid="upstream-billing-probe-apply-defaults"]').trigger("click");
    await flushPromises();
    expect(applyUpstreamBillingProbeDefaults).toHaveBeenCalledWith({ reset_overrides: true });
  });

  it("edits and clears nullable API-key account creation numeric defaults", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="apikey-account-create-defaults-settings"]');
    await card.get('[data-testid="apikey-create-default-balance-auto-pause"]').setValue(true);
    await card.get('[data-testid="apikey-create-default-rate-guard"]').setValue(true);
    await flushPromises();
    await card.get('[data-testid="apikey-create-default-rate-guard-mode"]').setValue("custom");
    await flushPromises();

    const autoPauseThreshold = card.get('[data-testid="apikey-create-default-balance-auto-pause-threshold"]');
    const maxRateMultiplier = card.get('[data-testid="apikey-create-default-rate-guard-max"]');
    await autoPauseThreshold.setValue("25.5");
    await maxRateMultiplier.setValue("1.25");
    await card.get('[data-testid="apikey-account-create-defaults-save"]').trigger("click");
    await flushPromises();
    expect(updateAPIKeyAccountCreateDefaults).toHaveBeenLastCalledWith(
      expect.objectContaining({
        upstream_balance_auto_pause_enabled: true,
        upstream_balance_auto_pause_threshold: 25.5,
        upstream_rate_guard_enabled: true,
        upstream_rate_guard_mode: "custom",
        upstream_rate_guard_max_rate_multiplier: 1.25,
      }),
    );

    await autoPauseThreshold.setValue("0");
    await maxRateMultiplier.setValue("0");
    await card.get('[data-testid="apikey-account-create-defaults-save"]').trigger("click");
    await flushPromises();
    expect(updateAPIKeyAccountCreateDefaults).toHaveBeenLastCalledWith(
      expect.objectContaining({
        upstream_balance_auto_pause_threshold: 0,
        upstream_rate_guard_max_rate_multiplier: 0,
      }),
    );

    await autoPauseThreshold.setValue("");
    await maxRateMultiplier.setValue("");
    await card.get('[data-testid="apikey-account-create-defaults-save"]').trigger("click");
    await flushPromises();
    expect(updateAPIKeyAccountCreateDefaults).toHaveBeenLastCalledWith(
      expect.objectContaining({
        upstream_balance_auto_pause_threshold: null,
        upstream_rate_guard_max_rate_multiplier: null,
      }),
    );
  });

  it("loads and saves configurable Grok cross-client model mapping", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      grok_default_text_model: "grok-4.1-fast",
      grok_cross_client_model_map_enabled: true,
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const modelInput = wrapper.get('[data-testid="grok-default-text-model"]');
    const mappingToggle = wrapper.get(
      '[data-testid="grok-cross-client-model-map-toggle"]',
    );
    expect((modelInput.element as HTMLInputElement).value).toBe("grok-4.1-fast");
    expect((mappingToggle.element as HTMLInputElement).checked).toBe(true);

    await modelInput.setValue("grok-custom-text");
    await mappingToggle.setValue(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(payload.grok_default_text_model).toBe("grok-custom-text");
    expect(payload.grok_cross_client_model_map_enabled).toBe(false);
  });

  it("loads and saves the OpenAI Responses first-token metric mode", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      openai_ttft_mode: "visible",
    });
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const modeSelect = wrapper.get('[data-testid="openai-ttft-mode"]');
    expect((modeSelect.element as HTMLSelectElement).value).toBe("visible");

    await modeSelect.setValue("semantic");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(payload.openai_ttft_mode).toBe("semantic");
  });

  it("loads fail-safe-off Ollama Cloud usage refresh settings and saves an explicit opt-in", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);

    const card = wrapper.get('[data-testid="ollama-cloud-usage-global-settings"]');
    expect(card.isVisible()).toBe(true);
    expect(
      (card.get('[data-testid="ollama-cloud-usage-global-enabled"]').element as HTMLInputElement)
        .checked,
    ).toBe(false);
    expect(card.find('[data-testid="ollama-cloud-usage-global-interval"]').exists()).toBe(false);

    await card.get('[data-testid="ollama-cloud-usage-global-enabled"]').setValue(true);
    await card.get('[data-testid="ollama-cloud-usage-global-debounce"]').setValue(3);
    await card.get('[data-testid="ollama-cloud-usage-global-interval"]').setValue(90);
    await card.get('[data-testid="ollama-cloud-usage-global-save"]').trigger("click");
    await flushPromises();

    expect(updateOllamaCloudUsageSettings).toHaveBeenCalledWith({
      enabled: true,
      interval_minutes: 90,
      debounce_minutes: 3,
    });
  });

  it("places and explains rate controls for both scheduling modes", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openGatewayTab(wrapper);
    expect(
      wrapper.find('[data-testid="openai-oauth-scheduling-rate-multiplier"]').exists(),
    ).toBe(false);

    const lowRateToggle = wrapper.get('[data-testid="openai-low-rate-priority-toggle"]');
    await lowRateToggle.setValue(true);
    const priorityModeText = wrapper.text();
    expect(priorityModeText).toContain(
      "同一分组同时包含 API Key 和 OAuth 账号时，OAuth 账号按此倍率与已探测的 API Key 计费倍率一起排序。",
    );
    expect(priorityModeText.indexOf("低倍率优先")).toBeLessThan(
      priorityModeText.indexOf("OAuth 调度参考倍率"),
    );
    expect(priorityModeText.indexOf("OAuth 调度参考倍率")).toBeLessThan(
      priorityModeText.indexOf("OpenAI 实验调度策略"),
    );

    const oauthRateInput = wrapper.get(
      '[data-testid="openai-oauth-scheduling-rate-multiplier"]',
    );
    await oauthRateInput.setValue("0.05");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        openai_low_upstream_rate_priority_enabled: true,
        openai_oauth_scheduling_rate_multiplier: 0.05,
      }),
    );

    await wrapper
      .get('[data-testid="openai-advanced-scheduler-toggle"]')
      .setValue(true);
    expect(
      wrapper.find('[data-testid="openai-low-rate-priority-toggle"]').exists(),
    ).toBe(false);
    expect(
      wrapper.find('[data-testid="openai-oauth-scheduling-rate-multiplier"]').exists(),
    ).toBe(true);
    const weightedModeText = wrapper.text();
    expect(weightedModeText).toContain(
      "同一分组同时包含 API Key 和 OAuth 账号时，计算“计费倍率”得分时，OAuth 账号按此倍率参与计算。",
    );
    expect(weightedModeText).not.toContain(
      "OAuth 账号按此倍率与已探测的 API Key 计费倍率一起排序。",
    );
    expect(weightedModeText.indexOf("订阅优先")).toBeLessThan(
      weightedModeText.indexOf("OAuth 调度参考倍率"),
    );
    expect(weightedModeText.indexOf("OAuth 调度参考倍率")).toBeLessThan(
      weightedModeText.indexOf("调度权值覆盖"),
    );
    expect(weightedModeText).toContain("计费倍率");
  });

  it("passes translated upload and remove labels to the payment help image uploader", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openPaymentTab(wrapper);

    const imageUploads = wrapper.findAll(".image-upload-stub");
    expect(imageUploads.length).toBeGreaterThan(0);

    const paymentHelpImageUpload = imageUploads.find(
      (node) => node.attributes("data-placeholder") === "admin.settings.payment.helpImagePlaceholder",
    );

    expect(paymentHelpImageUpload).toBeDefined();
    expect(paymentHelpImageUpload?.attributes("data-upload-label")).toBe("上传图片");
    expect(paymentHelpImageUpload?.attributes("data-remove-label")).toBe("移除");
  });

  it("normalizes null supported_types from API so provider card stays visible", async () => {
    // Backend returns null for supported_types when the list is empty
    // (Go nil slice → JSON null). Without normalization, ProviderCard's
    // isSelected() throws TypeError on null.includes(), causing the card
    // to vanish from the list.
    const providerWithNullTypes = {
      id: 42,
      provider_key: "easypay",
      name: "EasyPay",
      config: {},
      supported_types: null as unknown as string[],
      enabled: true,
      payment_mode: "",
      refund_enabled: false,
      allow_user_refund: false,
      limits: "",
      sort_order: 0,
    };
    getProviders.mockReset();
    getProviders.mockResolvedValue({ data: [providerWithNullTypes] });

    let receivedProviders: Array<Record<string, unknown>> = [];
    const PaymentProviderListCapture = defineComponent({
      props: {
        providers: {
          type: Array,
          default: () => [],
        },
      },
      setup(props) {
        receivedProviders = props.providers as Array<Record<string, unknown>>;
        return () => h("div", { class: "provider-list-capture" });
      },
    });

    const wrapper = mount(SettingsView, {
      global: {
        plugins: [specRouter()],
        stubs: {
          AppLayout: AppLayoutStub,
          Select: SelectStub,
          Toggle: ToggleStub,
          Icon: true,
          ConfirmDialog: true,
          PaymentProviderList: PaymentProviderListCapture,
          PaymentProviderDialog: true,
          GroupBadge: true,
          GroupOptionItem: true,
          ProxySelector: true,
          ImageUpload: ImageUploadStub,
          BackupSettings: true,
          GatewayIPNoticeSettings: true,
        },
      },
    });

    await flushPromises();
    await openPaymentTab(wrapper);

    // The provider should still be in the list
    expect(receivedProviders.length).toBe(1);
    // supported_types should be normalized to an empty array, not null
    expect(Array.isArray(receivedProviders[0].supported_types)).toBe(true);
    expect(receivedProviders[0].supported_types).toEqual([]);
  });
});

describe("admin SettingsView wechat connect controls", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      payment_visible_method_wxpay_source: "official_wxpay",
    });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      payment_visible_method_wxpay_source: "official_wxpay",
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getRateLimit429CooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_seconds: 5,
    });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
    });
    getBetaPolicySettings.mockResolvedValue({
      rules: [],
    });
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({
      items: [],
    });
    getProviders.mockResolvedValue({
      data: [],
    });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it("loads and echoes WeChat Connect fields from the backend payload", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-app-id"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("wx-app-id-123");
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-open-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(false);
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(true);
    expect(wrapper.find('[data-testid="wechat-connect-scopes"]').exists()).toBe(
      false,
    );
    expect(
      wrapper
        .get('[data-testid="wechat-connect-mp-app-secret"]')
        .attributes("placeholder"),
    ).toContain("密钥已配置");
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-frontend-redirect-url"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("/auth/wechat/callback");
  });

  it("links GitHub OAuth Apps guide to GitHub developer settings", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      github_oauth_enabled: true,
    });

    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    const link = wrapper.get('[data-testid="github-oauth-apps-guide-link"]');
    expect(link.text()).toContain("OAuth Apps");
    expect(link.attributes("href")).toBe("https://github.com/settings/developers");
    expect(link.attributes("target")).toBe("_blank");
    expect(link.attributes("rel")).toContain("noopener");
  });

  it("saves WeChat Connect fields using the backend contract and clears the secret after save", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);

    await wrapper
      .get('[data-testid="wechat-connect-mp-app-id"]')
      .setValue("wx-app-id-updated");
    await wrapper
      .get('[data-testid="wechat-connect-mp-app-secret"]')
      .setValue("new-secret");
    await wrapper
      .get('[data-testid="wechat-connect-open-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="wechat-connect-mp-enabled"]')
      .setValue(true);
    await wrapper
      .get('[data-testid="wechat-connect-redirect-url"]')
      .setValue("https://admin.example.com/api/v1/auth/oauth/wechat/callback");
    await wrapper
      .get('[data-testid="wechat-connect-frontend-redirect-url"]')
      .setValue("/auth/wechat/callback");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    const payload = settingsPayload();
    expect(payload).toMatchObject({
      wechat_connect_app_id: "wx-app-id-updated",
      wechat_connect_open_enabled: true,
      wechat_connect_mp_app_id: "wx-app-id-updated",
      wechat_connect_mp_app_secret: "new-secret",
    });
    // Untouched WeChat fields are retained on the server, not resent.
    expect(payload).not.toHaveProperty("wechat_connect_enabled");
    expect(payload).not.toHaveProperty("wechat_connect_mp_enabled");
    expect(payload).not.toHaveProperty("wechat_connect_redirect_url");
    expect(payload).not.toHaveProperty("wechat_connect_frontend_redirect_url");
    expect(
      (
        wrapper.get('[data-testid="wechat-connect-mp-app-secret"]')
          .element as HTMLInputElement
      ).value,
    ).toBe("");
    expect(
      wrapper
        .get('[data-testid="wechat-connect-mp-app-secret"]')
        .attributes("placeholder"),
    ).toContain("密钥已配置");
  });

  it("collapses auth source defaults until the source is enabled", async () => {
    const wrapper = mountView();

    await flushPromises();
    await openUsersTab(wrapper);

    expect(
      (
        wrapper.get('[data-testid="auth-source-email-enabled"]')
          .element as HTMLInputElement
      ).checked,
    ).toBe(false);
    expect(
      wrapper.find('[data-testid="auth-source-email-panel"]').exists(),
    ).toBe(false);
    expect(wrapper.text()).not.toContain("注册即授权");

    await wrapper
      .get('[data-testid="auth-source-email-enabled"]')
      .setValue(true);

    expect(
      wrapper.find('[data-testid="auth-source-email-panel"]').exists(),
    ).toBe(true);
    expect(wrapper.text()).toContain("首次绑定时授权");
  });

  it("preserves optional OIDC compatibility flags instead of forcing them on save", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      oidc_connect_enabled: true,
      oidc_connect_use_pkce: false,
      oidc_connect_validate_id_token: false,
    });

    const wrapper = mountView();

    await flushPromises();
    await openSecurityTab(wrapper);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    // Both flags already match the server; the no-op save must not force them back on.
    expect(updateSettings).not.toHaveBeenCalled();
    expect(formOf(wrapper).oidc_connect_use_pkce).toBe(false);
    expect(formOf(wrapper).oidc_connect_validate_id_token).toBe(false);

    formOf(wrapper).oidc_connect_use_pkce = true;
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    const payload = settingsPayload();
    expect(payload).toMatchObject({ oidc_connect_use_pkce: true });
    expect(payload).not.toHaveProperty("oidc_connect_validate_id_token");
  });
});

describe("admin SettingsView command-palette deep links", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({ ...baseSettingsResponse, ...payload }));
    getWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    updateWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    getAdminApiKey.mockResolvedValue({ exists: false, masked_key: "" });
    getOverloadCooldownSettings.mockResolvedValue({ enabled: true, cooldown_minutes: 10 });
    getRateLimit429CooldownSettings.mockResolvedValue({ enabled: true, cooldown_seconds: 5 });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({});
    getRectifierSettings.mockResolvedValue({});
    getBetaPolicySettings.mockResolvedValue({ rules: [] });
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  function makeRouter() {
    return createRouter({
      history: createMemoryHistory(),
      routes: [{ path: "/admin/settings", component: { template: "<div />" } }],
    });
  }

  it("opens the tab and highlights the section named in the deep link", async () => {
    const router = makeRouter();
    await router.push("/admin/settings?tab=security&section=settings-linuxdo");

    const wrapper = mountView({ plugins: [router], attachTo: document.body });
    await flushPromises();

    expect((wrapper.vm as unknown as { activeTab: string }).activeTab).toBe("security");
    const section = wrapper.get("#settings-linuxdo");
    expect(wrapper.get('[data-testid="security-advanced-engineering-toggle"]').attributes("aria-expanded")).toBe("true");
    expect(wrapper.get('[data-testid="security-advanced-engineering-content"]').isVisible()).toBe(true);
    expect(section.classes()).toContain("settings-section-highlight");
    expect(section.text()).toContain("admin.settings.linuxdo.title");
    wrapper.unmount();
  });

  it("follows a later deep link while the page is already open", async () => {
    const router = makeRouter();
    await router.push("/admin/settings");

    const wrapper = mountView({ plugins: [router], attachTo: document.body });
    await flushPromises();
    expect((wrapper.vm as unknown as { activeTab: string }).activeTab).toBe("general");

    await router.push("/admin/settings?tab=security&section=settings-wechat");
    await flushPromises();

    expect((wrapper.vm as unknown as { activeTab: string }).activeTab).toBe("security");
    expect(wrapper.get("#settings-wechat").classes()).toContain("settings-section-highlight");
    wrapper.unmount();
  });

  it("mounts without the route-injection warning flood", async () => {
    // Without a router every Nuxt UI Link/Button dumps the whole settings form as a
    // Vue warning; that is what starved the vitest worker RPC in CI.
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const wrapper = mountView();
    await flushPromises();
    const warnings = warn.mock.calls.map((call) => String(call[0])).join("\n");
    wrapper.unmount();
    warn.mockRestore();

    expect(warnings).not.toContain('injection "Symbol(route location)" not found');
  });

  it("mounts tabs lazily on first visit, merges security/gateway containers, and preserves visited tab instances and unsaved form edits across tab switches", async () => {
    const wrapper = mountView();
    await flushPromises();

    // Default tab is general: unvisited security/gateway tabs must not be mounted yet.
    expect(wrapper.find("#settings-site").exists()).toBe(true);
    expect(wrapper.get("#settings-site").isVisible()).toBe(true);
    expect(wrapper.find("#settings-admin-api-key").exists()).toBe(false);
    expect(wrapper.find("#settings-registration").exists()).toBe(false);
    expect(wrapper.find("#codex-ticket-enabled").exists()).toBe(false);

    // Edit an unsaved field on general tab.
    const compactToggle = wrapper.get<HTMLInputElement>('[data-testid="compact-home-toggle"]');
    await compactToggle.setValue(true);

    // Switch to security: both previously-split sections mount inside one shared container;
    // previously visited general tab stays mounted (hidden via v-show) to preserve child state.
    await openSecurityTab(wrapper);
    expect(wrapper.find("#settings-site").exists()).toBe(true);
    expect(wrapper.get("#settings-site").isVisible()).toBe(false);
    const apiKeySection = wrapper.get("#settings-admin-api-key");
    const regSection = wrapper.get("#settings-registration");
    expect(apiKeySection.isVisible()).toBe(true);
    expect(regSection.isVisible()).toBe(true);
    expect(apiKeySection.element.parentElement).toBe(regSection.element.parentElement);
    // Unvisited gateway tab is still not mounted.
    expect(wrapper.find("#codex-ticket-enabled").exists()).toBe(false);

    // Switch to gateway: both previously-split halves mount inside one shared container,
    // while visited security tab stays mounted (hidden) to keep child drafts intact.
    await openGatewayTab(wrapper);
    expect(wrapper.find("#settings-admin-api-key").exists()).toBe(true);
    expect(wrapper.get("#settings-admin-api-key").isVisible()).toBe(false);
    expect(wrapper.get("#codex-ticket-enabled").isVisible()).toBe(true);
    expect(wrapper.get('[data-testid="openai-low-rate-priority-toggle"]').isVisible()).toBe(true);

    // Switch back to general: general is visible again and unsaved reactive form state is preserved.
    const generalTabButton = wrapper
      .findAll("button")
      .find((node) => node.text().includes("admin.settings.tabs.general"));
    expect(generalTabButton).toBeDefined();
    await generalTabButton!.trigger("mousedown");
    await flushPromises();
    expect(wrapper.get("#settings-site").isVisible()).toBe(true);
    expect(wrapper.get<HTMLInputElement>('[data-testid="compact-home-toggle"]').element.checked).toBe(true);

    wrapper.unmount();
  });
});

describe("admin SettingsView platform quota matrix", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    updateWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    getAdminApiKey.mockResolvedValue({ exists: false, masked_key: "" });
    getOverloadCooldownSettings.mockResolvedValue({});
    getRateLimit429CooldownSettings.mockResolvedValue({});
    updateRateLimit429CooldownSettings.mockResolvedValue({});
    getStreamTimeoutSettings.mockResolvedValue({});
    getRectifierSettings.mockResolvedValue({});
    getBetaPolicySettings.mockResolvedValue({});
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
  });

  it("从 baseSettings 加载默认平台配额数据并在 Users tab 渲染 5 平台行", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    expect(getSettings).toHaveBeenCalled();

    const html = wrapper.html();
    // 表格行的平台字段：font-mono 渲染纯英文 platform key
    expect(html).toContain("anthropic");
    expect(html).toContain("openai");
    expect(html).toContain("gemini");
    expect(html).toContain("antigravity");
  });

  it("保存时 updateSettings payload 应包含嵌套 default_platform_quotas 对象（含全 5 平台）", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    // 增量保存要求真实改动：先改一个配额再提交。
    const anthropicDaily = wrapper.findAll('input[type="number"]').find((input) =>
      input.element.closest("tr")?.textContent?.includes("anthropic"),
    );
    expect(anthropicDaily).toBeTruthy();
    await anthropicDaily!.setValue("5");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    // 应携带嵌套对象，而非扁平字段
    expect(payload).toHaveProperty("default_platform_quotas");
    const quotas = payload["default_platform_quotas"] as Record<string, Record<string, unknown>>;
    const platforms = ["anthropic", "openai", "gemini", "antigravity", "grok"];
    for (const p of platforms) {
      expect(quotas).toHaveProperty(p);
      expect(quotas[p]).toHaveProperty("daily");
      expect(quotas[p]).toHaveProperty("weekly");
      expect(quotas[p]).toHaveProperty("monthly");
    }
    expect(quotas.anthropic?.daily).toBe(5);
    // 其它平台沿用已加载值，不能被清空。
    expect(quotas.openai?.weekly).toBe(12.5);
    expect(quotas.gemini?.monthly).toBe(200);

    // 不应存在旧扁平字段
    expect(payload).not.toHaveProperty("default_platform_quota_anthropic_daily");
    expect(payload).not.toHaveProperty("default_platform_quota_openai_weekly");
  });

  it("加载后 form.default_platform_quotas 含全 5 平台，从嵌套 JSON 正确读取数值", async () => {
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      default_platform_quotas: {
        anthropic: { daily: 5, weekly: null, monthly: null },
        openai:    { daily: null, weekly: 12.5, monthly: null },
        // gemini / antigravity 缺失 → 应被归一化为全 null
      },
    });

    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    // 加载值先落到表单里，缺失平台补全为 null。
    const formQuotas = formOf(wrapper).default_platform_quotas as Record<string, Record<string, unknown>>;
    expect(formQuotas.anthropic?.daily).toBe(5);
    expect(formQuotas.openai?.weekly).toBe(12.5);
    expect(formQuotas.gemini).toEqual({ daily: null, weekly: null, monthly: null });
    expect(formQuotas.antigravity).toEqual({ daily: null, weekly: null, monthly: null });

    // 真实改动提交时，嵌套映射带着这些保留值一起发出去。
    const anthropicDaily = wrapper.findAll('input[type="number"]').find((input) =>
      input.element.closest("tr")?.textContent?.includes("anthropic"),
    );
    expect(anthropicDaily).toBeTruthy();
    await anthropicDaily!.setValue("9");
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = settingsPayload();
    const quotas = payload["default_platform_quotas"] as Record<string, Record<string, unknown>>;
    expect(quotas["anthropic"]?.["daily"]).toBe(9);
    expect(quotas["openai"]?.["weekly"]).toBe(12.5);
    expect(quotas["gemini"]).toEqual({ daily: null, weekly: null, monthly: null });
    expect(quotas["antigravity"]).toEqual({ daily: null, weekly: null, monthly: null });
  });

  it("空输入（v-model.number 产出 \"\"）在提交时清洗为 null 而非空字符串", async () => {
    // 模拟后端返回带有 anthropic daily 值的配额
    getSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      default_platform_quotas: {
        anthropic: { daily: 10, weekly: null, monthly: null },
        openai:    { daily: null, weekly: null, monthly: null },
        gemini:    { daily: null, weekly: null, monthly: null },
        antigravity: { daily: null, weekly: null, monthly: null },
      },
    });

    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    // 找到 anthropic daily 输入框并清空（模拟用户删除值）
    const inputs = wrapper.findAll('input[type="number"]');
    const anthropicDailyInput = inputs.find((i) => {
      const parent = i.element.closest("tr");
      return parent?.textContent?.includes("anthropic");
    });

    if (anthropicDailyInput) {
      // 设置为空字符串，模拟 v-model.number 在清空时产出 ""
      await anthropicDailyInput.setValue("");
    }

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    const payload = updateSettings.mock.calls.at(-1)![0] as Record<string, unknown>;
    const quotas = payload["default_platform_quotas"] as Record<string, Record<string, unknown>>;
    // 不管输入是什么，提交值应为 null（而非 "" 或 NaN）
    expect(quotas["anthropic"]?.["daily"]).toBe(null);
  });
});

describe("admin SettingsView incremental settings save", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getUpstreamBillingProbeSettings.mockReset();
    updateUpstreamBillingProbeSettings.mockReset();
    getModelWhitelistAutoSyncSettings.mockReset();
    updateModelWhitelistAutoSyncSettings.mockReset();
    getOllamaCloudUsageSettings.mockReset();
    updateOllamaCloudUsageSettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    patchPublicSettings.mockReset();
    patchFromSettings.mockReset();
    appStorePublicState.cachedPublicSettings = null;
    showError.mockReset();
    showSuccess.mockReset();
    verifyStepUp.mockReset();
    verifyStepUp.mockResolvedValue({ verified: true, expires_in: 900 });
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    updateWebSearchEmulationConfig.mockResolvedValue({ enabled: false, providers: [] });
    getAdminApiKey.mockResolvedValue({ exists: false, masked_key: "" });
    getOverloadCooldownSettings.mockResolvedValue({ enabled: true, cooldown_minutes: 10 });
    getRateLimit429CooldownSettings.mockResolvedValue({ enabled: true, cooldown_seconds: 5 });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({});
    getRectifierSettings.mockResolvedValue({});
    getBetaPolicySettings.mockResolvedValue({ rules: [] });
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: true, interval_minutes: 30 });
    updateUpstreamBillingProbeSettings.mockImplementation(async (payload) => payload);
    getModelWhitelistAutoSyncSettings.mockResolvedValue({ enabled: true, default_interval_hours: 1 });
    updateModelWhitelistAutoSyncSettings.mockImplementation(async (payload) => payload);
    getOllamaCloudUsageSettings.mockResolvedValue({ enabled: false, interval_minutes: 60, debounce_minutes: 1 });
    updateOllamaCloudUsageSettings.mockImplementation(async (payload) => payload);
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  afterEach(() => {
    appStorePublicState.cachedPublicSettings = null;
  });

  it("sends nothing and stays quiet when the form was not edited", async () => {
    const wrapper = mountView();
    await flushPromises();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect(updateWebSearchEmulationConfig).not.toHaveBeenCalled();
    expect(showSuccess).not.toHaveBeenCalled();
    expect(showError).not.toHaveBeenCalled();
    expect(patchPublicSettings).not.toHaveBeenCalled();
    expect(patchFromSettings).not.toHaveBeenCalled();
  });

  it("ignores a second submit while the first save is still in flight", async () => {
    let resolveUpdate!: (value: unknown) => void;
    updateSettings.mockImplementationOnce(
      () => new Promise((resolve) => { resolveUpdate = resolve; }),
    );
    const wrapper = mountView();
    await flushPromises();
    formOf(wrapper).site_name = "Incremental Site";

    const form = wrapper.get("form");
    void form.trigger("submit.prevent");
    await flushPromises();
    void form.trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(settingsPayload()).toMatchObject({ site_name: "Incremental Site" });

    resolveUpdate({ ...baseSettingsResponse, site_name: "Incremental Site" });
    await flushPromises();
    expect(showSuccess).toHaveBeenCalledTimes(1);
  });

  it("keeps the pending diff when a save fails so a retry sends the same payload", async () => {
    updateSettings.mockRejectedValueOnce({ status: 500, message: "boom" });
    const wrapper = mountView();
    await flushPromises();
    formOf(wrapper).site_name = "Retry Site";

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    const firstPayload = settingsPayload();
    expect(firstPayload).toMatchObject({ site_name: "Retry Site" });
    expect(showError).toHaveBeenCalled();
    // Nothing was confirmed, so the caches must not be patched.
    expect(patchPublicSettings).not.toHaveBeenCalled();
    expect(patchFromSettings).not.toHaveBeenCalled();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(2);
    expect(updateSettings.mock.calls[1]?.[0]).toEqual(firstPayload);
  });

  it("does not refetch settings after a successful save", async () => {
    const wrapper = mountView();
    await flushPromises();
    formOf(wrapper).site_name = "No Refetch";

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(getSettings).toHaveBeenCalledTimes(1);
    expect(fetchPublicSettings).not.toHaveBeenCalled();
    expect(adminSettingsFetch).not.toHaveBeenCalled();
  });

  it("patches only cached public keys and never copies secrets", async () => {
    appStorePublicState.cachedPublicSettings = {
      site_name: "Sub2API",
      site_subtitle: "",
      custom_menu_items: [],
      theme_primary: "sakura",
    };
    updateSettings.mockResolvedValueOnce({
      ...baseSettingsResponse,
      site_name: "Public Rename",
      smtp_password: "should-not-leak",
      tencent_captcha_app_secret_key: "should-not-leak",
      custom_menu_items: [
        { id: 1, title: "admin-only", visibility: "admin" },
        { id: 2, title: "public", visibility: "user" },
      ],
    });
    const wrapper = mountView();
    await flushPromises();
    formOf(wrapper).site_name = "Public Rename";

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(patchPublicSettings).toHaveBeenCalledTimes(1);
    const patch = patchPublicSettings.mock.calls[0]![0] as Record<string, unknown>;
    expect(patch.site_name).toBe("Public Rename");
    expect(patch.custom_menu_items).toEqual([
      { id: 2, title: "public", visibility: "user" },
    ]);
    expect(patch).not.toHaveProperty("smtp_password");
    expect(patch).not.toHaveProperty("tencent_captcha_app_secret_key");
    expect(patchFromSettings).toHaveBeenCalledTimes(1);
  });
});

describe("admin SettingsView Anthropic thinking rewrite toggle", () => {
  beforeEach(() => {
    getSettings.mockReset();
    updateSettings.mockReset();
    getWebSearchEmulationConfig.mockReset();
    updateWebSearchEmulationConfig.mockReset();
    getAdminApiKey.mockReset();
    getOverloadCooldownSettings.mockReset();
    getRateLimit429CooldownSettings.mockReset();
    updateRateLimit429CooldownSettings.mockReset();
    getStreamTimeoutSettings.mockReset();
    getRectifierSettings.mockReset();
    updateRectifierSettings.mockReset();
    getBetaPolicySettings.mockReset();
    getUpstreamBillingProbeSettings.mockReset();
    updateUpstreamBillingProbeSettings.mockReset();
    getModelWhitelistAutoSyncSettings.mockReset();
    updateModelWhitelistAutoSyncSettings.mockReset();
    getOllamaCloudUsageSettings.mockReset();
    updateOllamaCloudUsageSettings.mockReset();
    getGroups.mockReset();
    listProxies.mockReset();
    getProviders.mockReset();
    updateProvider.mockReset();
    createProvider.mockReset();
    deleteProvider.mockReset();
    fetchPublicSettings.mockReset();
    adminSettingsFetch.mockReset();
    showError.mockReset();
    showSuccess.mockReset();
    verifyStepUp.mockReset();
    verifyStepUp.mockResolvedValue({ verified: true, expires_in: 900 });
    localeRef.value = "zh-CN";

    getSettings.mockResolvedValue({ ...baseSettingsResponse });
    updateSettings.mockImplementation(async (payload) => ({
      ...baseSettingsResponse,
      ...payload,
    }));
    getWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    updateWebSearchEmulationConfig.mockResolvedValue({
      enabled: false,
      providers: [],
    });
    getAdminApiKey.mockResolvedValue({
      exists: false,
      masked_key: "",
    });
    getOverloadCooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_minutes: 10,
    });
    getRateLimit429CooldownSettings.mockResolvedValue({
      enabled: true,
      cooldown_seconds: 5,
    });
    updateRateLimit429CooldownSettings.mockImplementation(async (payload) => payload);
    getPanelRateLimitSettings.mockResolvedValue({
      enabled: true,
      user_rpm: 240,
      heavy_rpm: 60,
      exempt_admin: true,
      public_ip_rpm: 300,
    });
    updatePanelRateLimitSettings.mockImplementation(async (payload) => payload);
    getStreamTimeoutSettings.mockResolvedValue({
      enabled: true,
      action: "temp_unsched",
      temp_unsched_minutes: 5,
      threshold_count: 3,
      threshold_window_minutes: 10,
    });
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
      anthropic_thinking_rewrite_enabled: false,
    });
    updateRectifierSettings.mockImplementation(async (payload) => payload);
    getBetaPolicySettings.mockResolvedValue({ rules: [] });
    getUpstreamBillingProbeSettings.mockResolvedValue({
      enabled: true,
      interval_minutes: 30,
    });
    updateUpstreamBillingProbeSettings.mockImplementation(async (payload) => payload);
    getModelWhitelistAutoSyncSettings.mockResolvedValue({
      enabled: true,
      default_interval_hours: 1,
    });
    updateModelWhitelistAutoSyncSettings.mockImplementation(async (payload) => payload);
    getOllamaCloudUsageSettings.mockResolvedValue({
      enabled: false,
      interval_minutes: 60,
      debounce_minutes: 1,
    });
    updateOllamaCloudUsageSettings.mockImplementation(async (payload) => payload);
    getGroups.mockResolvedValue([]);
    listProxies.mockResolvedValue({ items: [] });
    getProviders.mockResolvedValue({ data: [] });
    fetchPublicSettings.mockResolvedValue(undefined);
    adminSettingsFetch.mockResolvedValue(undefined);
  });

  it("renders the Anthropic thinking rewrite toggle off by default and submits it", async () => {
    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);

    const toggle = wrapper.get(
      '[data-testid="rectifier-anthropic-thinking-rewrite"]',
    );
    expect((toggle.element as HTMLInputElement).checked).toBe(false);

    await toggle.setValue(true);
    await flushPromises();
    expect((toggle.element as HTMLInputElement).checked).toBe(true);

    await (
      wrapper.vm as unknown as { saveRectifierSettings: () => Promise<void> }
    ).saveRectifierSettings();
    await flushPromises();

    expect(updateRectifierSettings).toHaveBeenCalledTimes(1);
    const payload = updateRectifierSettings.mock.calls[0]![0] as Record<
      string,
      unknown
    >;
    expect(payload.anthropic_thinking_rewrite_enabled).toBe(true);
    expect(payload.enabled).toBe(true);
    wrapper.unmount();
  });

  it("reflects the persisted switch value loaded from the backend", async () => {
    getRectifierSettings.mockResolvedValue({
      enabled: true,
      thinking_signature_enabled: true,
      thinking_budget_enabled: true,
      apikey_signature_enabled: false,
      apikey_signature_patterns: [],
      anthropic_thinking_rewrite_enabled: true,
    });

    const wrapper = mountView();
    await flushPromises();
    await openGatewayTab(wrapper);

    const toggle = wrapper.get(
      '[data-testid="rectifier-anthropic-thinking-rewrite"]',
    );
    expect((toggle.element as HTMLInputElement).checked).toBe(true);
    wrapper.unmount();
  });

  it("renders and saves SMTP settings and supports test actions when email_verify_enabled is false", async () => {
    testSmtpConnection.mockReset();
    sendTestEmail.mockReset();
    testSmtpConnection.mockResolvedValue({ message: "SMTP connection successful" });
    sendTestEmail.mockResolvedValue({ message: "Test email sent successfully" });

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      email_verify_enabled: false,
      smtp_host: "",
      smtp_port: 587,
      smtp_use_tls: true,
    });

    const wrapper = mountView();
    await flushPromises();
    await openEmailTab(wrapper);

    expect(wrapper.text()).not.toContain("admin.settings.emailTabDisabledTitle");
    expect(wrapper.text()).not.toContain("admin.settings.emailTabDisabledHint");
    const smtpSection = wrapper.find("#settings-smtp");
    const testEmailSection = wrapper.find("#settings-test-email");
    expect(smtpSection.exists()).toBe(true);
    expect(testEmailSection.exists()).toBe(true);

    formOf(wrapper).smtp_host = "smtp.example.com";
    formOf(wrapper).smtp_port = 465;
    formOf(wrapper).smtp_username = "alerts@example.com";
    formOf(wrapper).smtp_from_email = "noreply@example.com";
    formOf(wrapper).ticket_admin_email = "support@example.com";
    formOf(wrapper).balance_low_notify_enabled = true;
    await flushPromises();

    const testConnBtn = smtpSection
      .findAll("button")
      .find((b) => b.text().includes("admin.settings.smtp.testConnection"));
    expect(testConnBtn).toBeDefined();
    await testConnBtn!.trigger("click");
    await flushPromises();
    expect(testSmtpConnection).toHaveBeenCalledWith(
      expect.objectContaining({
        smtp_host: "smtp.example.com",
        smtp_port: 465,
        smtp_username: "alerts@example.com",
        smtp_use_tls: true,
      }),
    );

    const testEmailInput = testEmailSection.get('input[type="email"]');
    await testEmailInput.setValue("owner@example.com");
    await flushPromises();
    const sendTestBtn = testEmailSection
      .findAll("button")
      .find((b) => b.text().includes("admin.settings.testEmail.sendTestEmail"));
    expect(sendTestBtn).toBeDefined();
    await sendTestBtn!.trigger("click");
    await flushPromises();
    expect(sendTestEmail).toHaveBeenCalledWith(
      expect.objectContaining({
        email: "owner@example.com",
        smtp_host: "smtp.example.com",
        smtp_port: 465,
        smtp_from_email: "noreply@example.com",
      }),
    );

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        smtp_host: "smtp.example.com",
        smtp_port: 465,
        smtp_username: "alerts@example.com",
        smtp_from_email: "noreply@example.com",
        ticket_admin_email: "support@example.com",
        balance_low_notify_enabled: true,
      }),
    );
    expect(updateSettings.mock.calls[0]?.[0]).not.toHaveProperty("email_verify_enabled");
    wrapper.unmount();
  });

  it("renders multi-SMTP relay pool panel, tests backup relay with relay_id, and saves strategy/relays", async () => {
    testSmtpConnection.mockReset();
    updateSettings.mockReset();
    testSmtpConnection.mockResolvedValue({ message: "SMTP connection successful" });
    updateSettings.mockResolvedValue({
      ...baseSettingsResponse,
      smtp_dispatch_strategy: "weighted_round_robin",
      smtp_relays: [
        {
          id: "relay-1",
          name: "Backup SES",
          enabled: true,
          priority: 10,
          weight: 5,
          host: "relay1.example.test",
          port: 587,
          username: "ses-user",
          password_configured: true,
          from: "alerts@example.com",
          from_name: "Alerts",
          use_tls: true,
          max_per_minute: 30,
          max_per_hour: 300,
        },
      ],
      smtp_relay_statuses: [],
    });

    getSettings.mockResolvedValue({
      ...baseSettingsResponse,
      smtp_host: "primary.example.test",
      smtp_port: 587,
      smtp_use_tls: true,
      smtp_dispatch_strategy: "failover",
      smtp_relays: [
        {
          id: "relay-1",
          name: "Backup SES",
          enabled: true,
          priority: 10,
          weight: 2,
          host: "relay1.example.test",
          port: 587,
          username: "ses-user",
          password_configured: true,
          from: "alerts@example.com",
          from_name: "Alerts",
          use_tls: true,
          max_per_minute: 30,
          max_per_hour: 300,
        },
      ],
      smtp_relay_statuses: [
        {
          id: "primary",
          name: "Primary SMTP",
          host: "primary.example.test",
          port: 587,
          priority: 0,
          weight: 1,
          enabled: true,
          healthy: true,
          consecutive_failures: 0,
          sent_last_minute: 0,
          sent_last_hour: 12,
          failed_last_hour: 0,
        },
        {
          id: "relay-1",
          name: "Backup SES",
          host: "relay1.example.test",
          port: 587,
          priority: 10,
          weight: 2,
          enabled: true,
          healthy: false,
          consecutive_failures: 2,
          cooldown_until: "2026-11-30T12:30:00Z",
          last_error_class: "rate_or_policy",
          sent_last_minute: 0,
          sent_last_hour: 4,
          failed_last_hour: 2,
        },
      ],
    });

    const wrapper = mountView();
    await flushPromises();
    await openEmailTab(wrapper);

    const relaysSection = wrapper.find("#settings-smtp-relays");
    expect(relaysSection.exists()).toBe(true);
    expect(relaysSection.text()).toContain("Backup SES");
    expect(relaysSection.text()).toContain("admin.settings.smtp.relays.statusHealthy");
    expect(relaysSection.text()).toContain("admin.settings.smtp.relays.statusCooldown");

    const testRelayBtn = relaysSection
      .findAll("button")
      .find((b) => b.text().includes("admin.settings.smtp.relays.testRelay"));
    expect(testRelayBtn).toBeDefined();
    await testRelayBtn!.trigger("click");
    await flushPromises();
    expect(testSmtpConnection).toHaveBeenCalledWith(
      expect.objectContaining({
        relay_id: "relay-1",
        smtp_host: "relay1.example.test",
        smtp_port: 587,
        smtp_username: "ses-user",
        smtp_password: "",
        smtp_use_tls: true,
      }),
    );

    formOf(wrapper).smtp_dispatch_strategy = "weighted_round_robin";
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        smtp_dispatch_strategy: "weighted_round_robin",
      }),
    );
    wrapper.unmount();
  });

  it("renders the Subsite System feature toggle and submits subsite_enabled changes", async () => {
    const wrapper = mountView();
    await flushPromises();

    const featuresTabButton = wrapper
      .findAll("button")
      .find((node) => node.text().includes("admin.settings.tabs.features"));
    expect(featuresTabButton).toBeDefined();
    await featuresTabButton!.trigger("mousedown");
    await flushPromises();

    expect(wrapper.find('[data-testid="subsite-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.text()).toContain("admin.settings.features.subsite.title");
    expect(wrapper.find('a[href="/admin/subsites"]').exists()).toBe(true);
    expect(formOf(wrapper).subsite_enabled).toBe(true);

    formOf(wrapper).subsite_enabled = false;
    await flushPromises();
    expect(wrapper.find('a[href="/admin/subsites"]').exists()).toBe(false);
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        subsite_enabled: false,
      }),
    );
    wrapper.unmount();
  });

  it("renders Issue #953 AI tools and personal settings feature toggles and submits changes", async () => {
    const wrapper = mountView();
    await flushPromises();

    const featuresTabButton = wrapper
      .findAll("button")
      .find((node) => node.text().includes("admin.settings.tabs.features"));
    expect(featuresTabButton).toBeDefined();
    await featuresTabButton!.trigger("mousedown");
    await flushPromises();

    expect(wrapper.find('[data-testid="ai-tools-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="personal-api-key-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="api-key-create-verification-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="bark-notify-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="feishu-notify-enabled-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="wecom-notify-enabled-toggle"]').exists()).toBe(true);

    expect(formOf(wrapper).ai_tools_enabled).toBe(true);
    expect(formOf(wrapper).personal_api_key_enabled).toBe(true);
    expect(formOf(wrapper).api_key_create_verification_enabled).toBe(true);
    expect(formOf(wrapper).bark_notify_enabled).toBe(true);
    expect(formOf(wrapper).feishu_notify_enabled).toBe(true);
    expect(formOf(wrapper).wecom_notify_enabled).toBe(true);

    formOf(wrapper).ai_tools_enabled = false;
    formOf(wrapper).personal_api_key_enabled = false;
    formOf(wrapper).api_key_create_verification_enabled = false;
    formOf(wrapper).bark_notify_enabled = false;
    formOf(wrapper).feishu_notify_enabled = false;
    formOf(wrapper).wecom_notify_enabled = false;
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        ai_tools_enabled: false,
        personal_api_key_enabled: false,
        api_key_create_verification_enabled: false,
        bark_notify_enabled: false,
        feishu_notify_enabled: false,
        wecom_notify_enabled: false,
      }),
    );
    wrapper.unmount();
  });

  it("collapses unused 4 OAuth providers on security tab and high-risk engineering knobs on gateway tab by default without affecting save payload", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      site_name: "Sub2API",
      billing_balance_preauthorization_enabled: true,
      enable_fingerprint_unification: true,
      enable_cch_signing: true,
      wechat_connect_enabled: true,
      oidc_connect_enabled: true,
      openai_advanced_scheduler_enabled: true,
    };
    getSettings.mockResolvedValueOnce(initialSettings);
    updateSettings.mockImplementationOnce(async (payload) => ({
      ...initialSettings,
      ...payload,
    }));

    const wrapper = mountView({ attachTo: document.body });
    await flushPromises();

    // 1. Security tab: GitHub/Google OAuth visible at top; 4 unused OAuth folded by default
    await openSecurityTab(wrapper);
    expect(wrapper.get("#settings-email-oauth").isVisible()).toBe(true);
    const secToggle = wrapper.get('[data-testid="security-advanced-engineering-toggle"]');
    const secContent = wrapper.get('[data-testid="security-advanced-engineering-content"]');
    expect(secToggle.attributes("aria-expanded")).toBe("false");
    expect(secContent.isVisible()).toBe(false);
    // All 4 unused OAuth sections stay mounted in DOM for bindings & deep links
    expect(wrapper.find("#settings-linuxdo").exists()).toBe(true);
    expect(wrapper.find("#settings-wechat").exists()).toBe(true);
    expect(wrapper.find("#settings-dingtalk").exists()).toBe(true);
    expect(wrapper.find("#settings-oidc").exists()).toBe(true);

    // Expanding reveals them without duplicating an inner warning banner
    await secToggle.trigger("click");
    await flushPromises();
    expect(secToggle.attributes("aria-expanded")).toBe("true");
    expect(secContent.isVisible()).toBe(true);
    expect(secContent.text()).not.toContain("admin.settings.advancedEngineering.warning");
    // Collapse back before save check
    await secToggle.trigger("click");
    await flushPromises();
    expect(secContent.isVisible()).toBe(false);

    // 2. Gateway tab: daily controls visible; high-risk engineering panel collapsed by default
    await openGatewayTab(wrapper);
    expect(wrapper.get("#settings-gateway-forwarding").isVisible()).toBe(true);
    const gwToggle = wrapper.get('[data-testid="gateway-advanced-engineering-toggle"]');
    const gwContent = wrapper.get('[data-testid="gateway-advanced-engineering-content"]');
    expect(gwToggle.attributes("aria-expanded")).toBe("false");
    expect(gwContent.isVisible()).toBe(false);
    // High-risk sections remain mounted inside v-show
    expect(wrapper.find("#settings-gateway-redline-billing").exists()).toBe(true);
    expect(wrapper.find("#settings-gateway-experimental-scheduler").exists()).toBe(true);
    expect(wrapper.find("#settings-gateway-protocol-fingerprint").exists()).toBe(true);
    expect(wrapper.find("#settings-gateway-rectifier").exists()).toBe(true);
    expect(wrapper.find("#settings-gateway-beta-policy").exists()).toBe(true);

    // Expanding reveals them
    await gwToggle.trigger("click");
    await flushPromises();
    expect(gwToggle.attributes("aria-expanded")).toBe("true");
    expect(gwContent.isVisible()).toBe(true);
    await gwToggle.trigger("click");
    await flushPromises();
    expect(gwContent.isVisible()).toBe(false);

    // 3. Editing an unrelated field while both panels are collapsed preserves all folded values
    formOf(wrapper).site_name = "Sub2API Updated";
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    const payload = settingsPayload();
    expect(payload).toMatchObject({ site_name: "Sub2API Updated" });
    expect(payload).not.toHaveProperty("billing_balance_preauthorization_enabled");
    expect(payload).not.toHaveProperty("enable_fingerprint_unification");
    expect(payload).not.toHaveProperty("enable_cch_signing");
    expect(payload).not.toHaveProperty("wechat_connect_enabled");
    expect(payload).not.toHaveProperty("oidc_connect_enabled");
    expect(payload).not.toHaveProperty("openai_advanced_scheduler_enabled");
    expect(formOf(wrapper).billing_balance_preauthorization_enabled).toBe(true);
    expect(formOf(wrapper).enable_fingerprint_unification).toBe(true);
    expect(formOf(wrapper).enable_cch_signing).toBe(true);
    expect(formOf(wrapper).wechat_connect_enabled).toBe(true);
    expect(formOf(wrapper).oidc_connect_enabled).toBe(true);
    expect(formOf(wrapper).openai_advanced_scheduler_enabled).toBe(true);
    wrapper.unmount();
  });

  it("auto-commits uncommitted email suffix whitelist draft on save, renders blacklist editor as sibling, and saves same-IP registration limit settings", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      email_verify_enabled: false,
      registration_email_suffix_whitelist: [],
      registration_ip_limit_enabled: false,
      registration_ip_limit_count: 3,
      registration_ip_limit_window_hours: 24,
    };
    getSettings.mockResolvedValueOnce(initialSettings);
    updateSettings.mockImplementationOnce(async (payload) => ({
      ...initialSettings,
      ...payload,
    }));

    const wrapper = mountView({ attachTo: document.body });
    await flushPromises();
    await openSecurityTab(wrapper);

    // RegistrationEmailBlacklistEditor must NOT be nested inside any SettingRow hint.
    const blacklistEditor = wrapper.find('[data-testid="email-blacklist-editor"]');
    expect(blacklistEditor.exists()).toBe(true);
    expect(blacklistEditor.element.closest(".setting-row__hint")).toBeNull();

    // Same-IP limit numeric inputs are hidden while disabled, then appear when enabled.
    expect(wrapper.find('[data-testid="registration-ip-limit-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="registration-ip-limit-count-input"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="registration-ip-limit-window-hours-input"]').exists()).toBe(false);

    formOf(wrapper).registration_ip_limit_enabled = true;
    formOf(wrapper).registration_ip_limit_count = 5;
    formOf(wrapper).registration_ip_limit_window_hours = 0;

    // Type "@qq.com" into whitelist draft input WITHOUT pressing Enter or blur, then immediately save.
    const draftInput = wrapper.get(
      'input[placeholder="admin.settings.registration.emailSuffixWhitelistPlaceholder"]',
    );
    await draftInput.setValue("@qq.com");
    await flushPromises();

    expect(wrapper.find('[data-testid="registration-ip-limit-count-input"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="registration-ip-limit-window-hours-input"]').exists()).toBe(true);

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(settingsPayload()).toMatchObject({
      registration_email_suffix_whitelist: ["@qq.com"],
      registration_ip_limit_enabled: true,
      registration_ip_limit_count: 5,
      registration_ip_limit_window_hours: 0,
    });
    wrapper.unmount();
  });

  it("rejects empty IP limit numeric strings and invalid email whitelist drafts without wiping invalid input", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      registration_email_suffix_whitelist: [],
      registration_ip_limit_enabled: true,
      registration_ip_limit_count: 3,
      registration_ip_limit_window_hours: 24,
    };
    getSettings.mockResolvedValueOnce(initialSettings);

    const wrapper = mountView({ attachTo: document.body });
    await flushPromises();
    await openSecurityTab(wrapper);

    // Clearing window_hours to empty string must be rejected instead of passing Number("") === 0.
    (formOf(wrapper) as unknown as Record<string, unknown>).registration_ip_limit_window_hours = "";
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).not.toHaveBeenCalled();

    // Restore valid window_hours, enter an invalid whitelist draft "qq", and submit.
    formOf(wrapper).registration_ip_limit_window_hours = 24;
    const draftInput = wrapper.get(
      'input[placeholder="admin.settings.registration.emailSuffixWhitelistPlaceholder"]',
    );
    await draftInput.setValue("qq");
    await flushPromises();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect((draftInput.element as HTMLInputElement).value).toBe("qq");
    wrapper.unmount();
  });

  it("renders auto-refund switch with conditional risk warning when enabled, toggles optional max amount, and saves payload", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      payment_enabled: true,
      payment_auto_refund_enabled: false,
      payment_auto_refund_max_amount: 0,
    };
    getSettings.mockResolvedValueOnce(initialSettings);
    updateSettings.mockImplementationOnce(async (payload) => ({
      ...initialSettings,
      ...payload,
    }));

    const wrapper = mountView({ attachTo: document.body });
    await flushPromises();
    await openPaymentTab(wrapper);

    // Toggle defaults to false; max amount row stays hidden while off, and risk warning is folded into row hint.
    const toggle = wrapper.get('[data-testid="payment-auto-refund-toggle"]');
    expect((toggle.element as HTMLInputElement).checked).toBe(false);
    expect(wrapper.find('[data-testid="payment-auto-refund-warning"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="payment-auto-refund-max-amount-row"]').exists()).toBe(false);

    // Enable auto-refund: optional per-order cap appears without an inline warning banner.
    await toggle.setValue(true);
    await flushPromises();

    expect(wrapper.find('[data-testid="payment-auto-refund-warning"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="payment-auto-refund-row"]').text()).toContain("admin.settings.payment.autoRefundWarningDesc");
    expect(wrapper.find('[data-testid="payment-auto-refund-max-amount-row"]').exists()).toBe(true);
    formOf(wrapper).payment_auto_refund_max_amount = 120.5;
    await flushPromises();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(settingsPayload()).toMatchObject({
      payment_auto_refund_enabled: true,
      payment_auto_refund_max_amount: 120.5,
    });
    wrapper.unmount();
  });

  it("rejects negative auto-refund max amount before saving", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      payment_enabled: true,
      payment_auto_refund_enabled: true,
      payment_auto_refund_max_amount: 50,
    };
    getSettings.mockResolvedValueOnce(initialSettings);

    const wrapper = mountView({ attachTo: document.body });
    await flushPromises();
    await openPaymentTab(wrapper);

    formOf(wrapper).payment_auto_refund_max_amount = -10;
    await flushPromises();

    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();

    expect(updateSettings).not.toHaveBeenCalled();
    expect(showError).toHaveBeenCalledWith("payment.errors.INVALID_AUTO_REFUND_MAX_AMOUNT");
    wrapper.unmount();
  });

  it("gates panel rate limit save until loaded, exposes retry on load error, and preserves hydrated state on refresh error", async () => {
    getPanelRateLimitSettings.mockReset();
    updatePanelRateLimitSettings.mockReset();
    getPanelRateLimitSettings.mockRejectedValueOnce(new Error("boom"));
    updatePanelRateLimitSettings.mockImplementation(async (payload) => payload);

    const wrapper = mountView();
    await flushPromises();
    await openSecurityTab(wrapper);

    const saveButton = wrapper.find('[data-testid="panel-rate-limit-save"]');
    expect(saveButton.exists()).toBe(true);
    expect(saveButton.attributes("disabled")).toBeDefined();
    expect(wrapper.find('[data-testid="panel-rate-limit-load-error"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="panel-rate-limit-user-rpm"]').exists()).toBe(false);

    await saveButton.trigger("click");
    await flushPromises();
    expect(updatePanelRateLimitSettings).not.toHaveBeenCalled();

    getPanelRateLimitSettings.mockResolvedValueOnce({
      enabled: true,
      user_rpm: 180,
      heavy_rpm: 45,
      exempt_admin: false,
      public_ip_rpm: 200,
    });
    await wrapper.find('[data-testid="panel-rate-limit-retry"]').trigger("click");
    await flushPromises();

    expect(wrapper.find('[data-testid="panel-rate-limit-load-error"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="panel-rate-limit-user-rpm"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="panel-rate-limit-save"]').attributes("disabled")).toBeUndefined();

    // Subsequent refresh failure keeps hydrated form visible and saveable while surfacing the alert.
    getPanelRateLimitSettings.mockRejectedValueOnce(new Error("refresh failed"));
    const vm = wrapper.findComponent({ name: "SecurityTab" }).vm as unknown as {
      loadPanelRateLimitSettings: () => Promise<void>;
    };
    await vm.loadPanelRateLimitSettings();
    await flushPromises();

    expect(wrapper.find('[data-testid="panel-rate-limit-load-error"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="panel-rate-limit-user-rpm"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="panel-rate-limit-save"]').attributes("disabled")).toBeUndefined();
    wrapper.unmount();
  });

  it("does not report false unsaved changes on load when smtp_relays and openai_fast_policy_settings contain undefined optional fields, and resets on discard", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      site_name: "Sub2API",
      smtp_dispatch_strategy: "weighted_round_robin" as const,
      smtp_relays: [
        {
          id: "relay-configured-pw",
          name: "Primary Relay",
          provider: "smtp" as const,
          enabled: true,
          priority: 10,
          weight: 3,
          host: "smtp.example.test",
          port: 587,
          username: "mailer",
          password_configured: true,
          from: "noreply@example.test",
          from_name: "Sub2API",
          use_tls: true,
          max_per_minute: 60,
          max_per_hour: 600,
        },
      ],
      openai_fast_policy_settings: {
        rules: [
          {
            service_tier: "priority" as const,
            action: "pass" as const,
            scope: "all" as const,
            user_ids: [],
            model_whitelist: [],
          },
          {
            service_tier: "ultrafast" as const,
            action: "filter" as const,
            scope: "all" as const,
            model_whitelist: ["gpt-5.6-sol"],
            fallback_action: "pass" as const,
          },
        ],
      },
    };
    getSettings.mockResolvedValueOnce(initialSettings);
    updateSettings.mockImplementationOnce(async (payload) => ({
      ...initialSettings,
      ...payload,
    }));

    const wrapper = mountView();
    await flushPromises();

    const setupState = (wrapper.vm as unknown as { $?: { setupState?: { unsavedChangesCount?: number } } }).$?.setupState;
    expect(setupState?.unsavedChangesCount).toBe(0);
    expect(wrapper.find('[data-testid="settings-unsaved-bar"]').exists()).toBe(false);

    // Editing a single unrelated field reports exactly 1 unsaved change.
    formOf(wrapper).site_name = "Sub2API Edited";
    await flushPromises();
    expect(setupState?.unsavedChangesCount).toBe(1);
    const bar = wrapper.get('[data-testid="settings-unsaved-bar"]');
    expect(bar.text()).toContain("有 1 项未保存修改");

    // Clicking Discard resets the form and hides the unsaved banner completely.
    await wrapper.get('[data-testid="settings-discard-btn"]').trigger("click");
    await flushPromises();
    expect(formOf(wrapper).site_name).toBe("Sub2API");
    expect(setupState?.unsavedChangesCount).toBe(0);
    expect(wrapper.find('[data-testid="settings-unsaved-bar"]').exists()).toBe(false);

    // Saving a single real change must not spuriously include smtp_relays or openai_fast_policy_settings.
    formOf(wrapper).site_name = "Sub2API Saved";
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(settingsPayload()).toEqual({ site_name: "Sub2API Saved" });
    expect(setupState?.unsavedChangesCount).toBe(0);
    expect(wrapper.find('[data-testid="settings-unsaved-bar"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it("allows saving default_concurrency=0 as unlimited and rejects negative values", async () => {
    const initialSettings = {
      ...baseSettingsResponse,
      default_concurrency: 5,
    };
    getSettings.mockResolvedValueOnce(initialSettings);
    updateSettings.mockImplementationOnce(async (payload) => ({
      ...initialSettings,
      ...payload,
    }));

    const wrapper = mountView();
    await flushPromises();
    await openUsersTab(wrapper);

    // Verify input accepts 0 as minimum on the mounted Users tab.
    const input = wrapper.find('[data-testid="settings-default-concurrency"]');
    expect(input.exists()).toBe(true);
    expect(input.attributes("min")).toBe("0");
    expect(input.attributes("placeholder")).toBe("0");

    // Negative values are rejected client-side without issuing PUT.
    formOf(wrapper).default_concurrency = -1;
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).not.toHaveBeenCalled();

    // Explicit 0 is accepted, sent as { default_concurrency: 0 }, and preserved in form state.
    formOf(wrapper).default_concurrency = 0;
    await flushPromises();
    await wrapper.find("form").trigger("submit.prevent");
    await flushPromises();
    expect(updateSettings).toHaveBeenCalledTimes(1);
    expect(settingsPayload()).toEqual({ default_concurrency: 0 });
    expect(formOf(wrapper).default_concurrency).toBe(0);
    wrapper.unmount();
  });
});

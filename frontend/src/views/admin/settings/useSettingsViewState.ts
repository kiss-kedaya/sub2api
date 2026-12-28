import { ref, reactive, computed, getCurrentInstance, nextTick, onMounted, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { TableColumn, TabsItem } from "@nuxt/ui";
import { adminAPI } from "@/api/admin";
import {
  appendAuthSourceDefaultsToUpdateRequest,
  buildAuthSourceDefaultsState,
  normalizeAccountSchedulingThresholdsMap,
  normalizePlatformQuotasMap,
  sanitizeAccountSchedulingThresholdsMap,
  sanitizePlatformQuotasMap,
  SCHEDULING_THRESHOLD_PLATFORMS,
  defaultWeChatConnectScopesForMode,
  deriveWeChatConnectStoredMode,
  normalizeDefaultSubscriptionSettings,
  resolveWeChatConnectModeCapabilities,
} from "@/api/admin/settings";
import type {
  AuthSourceDefaultsState,
  AuthSourceType,
  SystemSettings,
  UpdateSettingsRequest,
  DefaultSubscriptionSetting,
  DefaultPlatformQuotasMap,
  OpenAIFastPolicyRule,
  WeChatConnectMode,
  WebSearchEmulationConfig,
  WebSearchProviderConfig,
  WebSearchTestResult,
} from "@/api/admin/settings";
import type {
  AdminGroup,
  LoginAgreementDocument,
  NotifyEmailEntry,
  Proxy,
} from "@/types";
import type { ProviderInstance } from "@/types/payment";
import { normalizeZeroOutputEffectivePolicy } from "@/utils/zeroOutputBilling";
import type { ZeroOutputEffectivePolicy } from "@/types";
import type { InvoiceSettingsFormModel } from "@/components/admin/settings/InvoiceSettingsSection.vue";

import type { SmtpRelayFormItem } from "@/views/admin/settings/SmtpRelaysPanel.vue";
import { useClipboard } from "@/composables/useClipboard";
import { confirm } from "@/composables/useConfirmation";
import {
  useStepUp,
  isStepUpCancelled,
  isStepUpBlocked,
  isStepUpUnavailable,
  stepUpBlockReason,
} from "@/composables/useStepUp";
import { affiliatesAPI, type AffiliateAdminEntry, type SimpleUser as AffiliateSimpleUser } from "@/api/admin/affiliates";
import type {
  AdminUserAffiliateCode,
  AdminUserAffiliateCodeQuota,
} from "@/api/admin/affiliates";
import { extractApiErrorMessage, extractI18nErrorMessage } from "@/utils/apiError";
import { defaultAPIKeyAccountCreateDefaults } from "@/components/account/upstreamBillingDefaults";
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from "@/utils/viewCache";
import { useDelayedLoading } from "@/composables/useDelayedLoading";
import { parseTableDefaultPageSizeInput, parseTablePageSizeOptionsInput } from "@/utils/tablePreferences";
import { useAppStore } from "@/stores";
import { useAdminSettingsStore } from "@/stores/adminSettings";
import { normalizeVisibleMethod } from "@/components/payment/paymentFlow";
import {
  bundledLegalDocuments,
  resolveLegalDocumentId,
} from "@/legal/catalog";
import {
  isRegistrationEmailSuffixDomainValid,
  normalizeRegistrationEmailSuffixDomain,
  normalizeRegistrationEmailSuffixDomains,
  parseRegistrationEmailSuffixWhitelistInput,
} from "@/utils/registrationEmailPolicy";
import {
  parseFingerprintSignalsToRows,
  serializeFingerprintRowsToJSON,
  defaultFingerprintSignalRows,
  type FingerprintSignalRow,
} from "../codexFingerprintSignals";

export type SettingsTab =
  | "general"
  | "appearance"
  | "agreement"
  | "features"
  | "security"
  | "users"
  | "gateway"
  | "payment"
  | "email"
  | "backup";

export interface DefaultSubscriptionGroupOption {
  value: number;
  label: string;
  description: string | null;
  platform: AdminGroup["platform"];
  subscriptionType: AdminGroup["subscription_type"];
  rate: number;
  [key: string]: unknown;
}

export function useSettingsViewState() {
  const { t, locale } = useI18n();
  const appStore = useAppStore();
  // 关闭 step-up 开关是敏感操作：后端返回 STEP_UP_REQUIRED 时弹 TOTP 码重试
  const settingsStepUp = useStepUp();
  const adminSettingsStore = useAdminSettingsStore();
  const isZhLocale = computed(() => locale.value.startsWith("zh"));

  function localText(zh: string, en: string): string {
    return isZhLocale.value ? zh : en;
  }

  const paymentGuideHref = computed(() =>
    locale.value.startsWith("zh")
      ? "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md"
      : "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT.md",
  );

  const paymentMethodsHref = computed(() =>
    locale.value.startsWith("zh")
      ? "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT_CN.md#支持的支付方式"
      : "https://github.com/Wei-Shaw/sub2api/blob/main/docs/PAYMENT.md#supported-payment-methods",
  );


  const activeTab = ref<SettingsTab>("general");
  const securityAdvancedEngineeringOpen = ref(false);
  const gatewayAdvancedEngineeringOpen = ref(false);
  const SECURITY_ADVANCED_SECTION_IDS = new Set([
    "settings-security-advanced-engineering",
    "settings-linuxdo",
    "settings-wechat",
    "settings-dingtalk",
    "settings-oidc",
  ]);
  const GATEWAY_ADVANCED_SECTION_IDS = new Set([
    "settings-gateway-advanced-engineering",
    "settings-gateway-redline-billing",
    "settings-gateway-experimental-scheduler",
    "settings-gateway-protocol-fingerprint",
    "settings-gateway-rectifier",
    "settings-gateway-beta-policy",
  ]);
  const visitedTabs = reactive(new Set<SettingsTab>([activeTab.value]));
  watch(
    activeTab,
    (tab) => {
      visitedTabs.add(tab);
    },
    { immediate: true, flush: "sync" },
  );
  const settingsTabs = [
    { key: "general" as SettingsTab, icon: "i-kubai-home" },
    { key: "appearance" as SettingsTab, icon: "i-kubai-palette" },
    { key: "agreement" as SettingsTab, icon: "i-kubai-file-text" },
    { key: "features" as SettingsTab, icon: "i-kubai-zap" },
    { key: "security" as SettingsTab, icon: "i-kubai-shield" },
    { key: "users" as SettingsTab, icon: "i-kubai-user" },
    { key: "gateway" as SettingsTab, icon: "i-kubai-server" },
    { key: "payment" as SettingsTab, icon: "i-kubai-credit-card" },
    { key: "email" as SettingsTab, icon: "i-kubai-mail" },
    { key: "backup" as SettingsTab, icon: "i-kubai-database" },
  ];

  // UTabs (reka Tabs) owns arrow / Home / End keys and activates on mousedown and focus.
  const settingsTabItems = computed<TabsItem[]>(() =>
    settingsTabs.map((tab) => ({
      label: t(`admin.settings.tabs.${tab.key}`),
      icon: tab.icon,
      value: tab.key,
    })),
  );

  function selectSettingsTab(tab: SettingsTab): void {
    activeTab.value = tab;
  }

  // ── Command-palette deep links: /admin/settings?tab=security&section=settings-linuxdo ──
  // The palette passes the tab and the section id; the section is scrolled into view
  // and briefly outlined. Without a router (unit tests, embedded preview) this is a no-op.
  const settingsInstance = getCurrentInstance();
  const knownSettingsTabs = new Set<SettingsTab>(settingsTabs.map((tab) => tab.key));

  function currentSettingsRoute():
    | { query?: Record<string, unknown>; fullPath?: string }
    | undefined {
    return settingsInstance?.appContext.config.globalProperties.$route as
      | { query?: Record<string, unknown>; fullPath?: string }
      | undefined;
  }

  function applySettingsDeepLink(): void {
    const route = currentSettingsRoute();
    if (!route) return;
    const query = route.query ?? {};
    const tab = typeof query.tab === "string" ? query.tab : "";
    const section = typeof query.section === "string" ? query.section : "";
    if (knownSettingsTabs.has(tab as SettingsTab)) {
      activeTab.value = tab as SettingsTab;
    }
    if (!section) return;
    if (SECURITY_ADVANCED_SECTION_IDS.has(section)) {
      securityAdvancedEngineeringOpen.value = true;
    }
    if (GATEWAY_ADVANCED_SECTION_IDS.has(section)) {
      gatewayAdvancedEngineeringOpen.value = true;
    }
    void nextTick(() => {
      const target = document.getElementById(section);
      if (!target) return;
      target.classList.add("settings-section-highlight");
      try {
        target.scrollIntoView?.({ block: "start", behavior: "smooth" });
      } catch {
        // jsdom and other layouts without scrolling still get the highlight.
      }
      window.setTimeout(() => target.classList.remove("settings-section-highlight"), 1600);
    });
  }

  onMounted(applySettingsDeepLink);
  watch(
    () => currentSettingsRoute()?.fullPath,
    () => applySettingsDeepLink(),
  );
  // Platform quota matrices (users tab: system defaults and per auth source).
  const platformQuotaRows = (["anthropic", "openai", "gemini", "antigravity", "grok"] as const).map((platform) => ({ platform }));
  const platformQuotaColumns = computed<TableColumn<(typeof platformQuotaRows)[number]>[]>(() => [
    { accessorKey: "platform", header: t("admin.settings.platformQuota.platform") },
    { id: "daily", header: t("admin.settings.platformQuota.daily") },
    { id: "weekly", header: t("admin.settings.platformQuota.weekly") },
    { id: "monthly", header: t("admin.settings.platformQuota.monthly") },
  ]);

  const { copyToClipboard } = useClipboard();

  const SETTINGS_CACHE_KEY = "admin:settings:init";
  const loading = ref(true);
  const loadFailed = ref(false);
  const hasHydratedSettings = ref(false);
  const showInitialLoading = useDelayedLoading(loading, {
    delayMs: 180,
    hasData: () => hasHydratedSettings.value,
  });

  // The section DOM is behind the initial settings request. Retry once the form
  // becomes visible so a Ctrl+K deep link never loses its highlight on first load.
  watch(loading, (ready) => {
    if (!ready) applySettingsDeepLink();
  });
  const saving = ref(false);
  const loadedSettingsSnapshot = ref<Record<string, unknown>>({});
  const loadedSettingsPayload = ref<Record<string, unknown>>({});
  const loadedFieldSignatures = ref<Record<string, string>>(Object.create(null) as Record<string, string>);
  const testingSmtp = ref(false);
  const smtpRelayItems = ref<SmtpRelayFormItem[]>([]);
  const smtpRelayStatuses = ref<import("@/api/admin/settings").SmtpRelayStatus[]>([]);

  function mapSmtpRelaysToFormItems(
    relays: import("@/api/admin/settings").SmtpRelayConfig[] | undefined,
  ): SmtpRelayFormItem[] {
    if (!Array.isArray(relays)) return [];
    return relays.map((r) => {
      const provider = r.provider === "cloudflare" ? "cloudflare" : "smtp";
      return {
        id: r.id,
        name: r.name || "",
        provider,
        account_id: r.account_id || "",
        enabled: Boolean(r.enabled),
        priority: typeof r.priority === "number" ? r.priority : 10,
        weight: typeof r.weight === "number" && r.weight > 0 ? r.weight : 1,
        host: r.host || "",
        port: typeof r.port === "number" && r.port > 0 ? r.port : 587,
        username: r.username || "",
        password: "",
        password_configured: Boolean(r.password_configured),
        password_dirty: false,
        saved_provider: provider,
        saved_account_id: r.account_id || "",
        saved_host: r.host || "",
        saved_port: typeof r.port === "number" && r.port > 0 ? r.port : 587,
        from: r.from || "",
        from_name: r.from_name || "",
        use_tls: Boolean(r.use_tls),
        max_per_minute: typeof r.max_per_minute === "number" ? r.max_per_minute : 0,
        max_per_hour: typeof r.max_per_hour === "number" ? r.max_per_hour : 0,
      };
    });
  }

  function serializeSmtpRelaysForSave(): import("@/api/admin/settings").SmtpRelayInput[] {
    return smtpRelayItems.value.map((r) => ({
      id: r.id,
      name: r.name.trim(),
      provider: r.provider === "cloudflare" ? "cloudflare" : "smtp",
      account_id: r.provider === "cloudflare" ? r.account_id.trim() : "",
      enabled: Boolean(r.enabled),
      priority: Number.isFinite(r.priority) ? r.priority : 10,
      weight: Number.isFinite(r.weight) && r.weight > 0 ? r.weight : 1,
      host: r.provider === "cloudflare" ? "" : r.host.trim(),
      port: Number.isFinite(r.port) && r.port > 0 ? r.port : 587,
      username: r.provider === "cloudflare" ? "" : r.username.trim(),
      password: r.password_dirty && r.password ? r.password : undefined,
      from: r.from.trim(),
      from_name: r.from_name.trim(),
      use_tls: Boolean(r.use_tls),
      max_per_minute: Number.isFinite(r.max_per_minute) && r.max_per_minute >= 0 ? r.max_per_minute : 0,
      max_per_hour: Number.isFinite(r.max_per_hour) && r.max_per_hour >= 0 ? r.max_per_hour : 0,
    }));
  }
  const sendingTestEmail = ref(false);
  const smtpPasswordManuallyEdited = ref(false);
  const testEmailAddress = ref("");
  const testEmailChannel = ref("primary");

  const testEmailChannelOptions = computed(() => {
    const primaryLabel = form.smtp_host.trim()
      ? `${t("admin.settings.testEmail.primarySmtpOption")} (${form.smtp_host.trim()})`
      : t("admin.settings.testEmail.primarySmtpOption");
    const options = [{ value: "primary", label: primaryLabel }];
    for (let i = 0; i < smtpRelayItems.value.length; i += 1) {
      const relay = smtpRelayItems.value[i];
      const badge =
        relay.provider === "cloudflare"
          ? t("admin.settings.smtp.relays.providerBadgeCloudflare")
          : t("admin.settings.smtp.relays.providerBadgeSmtp");
      const name =
        relay.name.trim() ||
        t(
          relay.provider === "cloudflare"
            ? "admin.settings.smtp.relays.defaultCloudflareName"
            : "admin.settings.smtp.relays.defaultName",
          { index: i + 1 },
        );
      options.push({
        value: relay.id,
        label: `[${badge}] ${name}`,
      });
    }
    return options;
  });

  watch(
    smtpRelayItems,
    (items) => {
      if (
        testEmailChannel.value !== "primary" &&
        !items.some((r) => r.id === testEmailChannel.value)
      ) {
        testEmailChannel.value = "primary";
      }
    },
    { deep: false },
  );
  const registrationEmailSuffixWhitelistTags = ref<string[]>([]);
  const registrationEmailSuffixWhitelistDraft = ref("");
  const forwardedClientIpHeaderDraft = ref("");
  const tablePageSizeOptionsInput = ref("10, 20, 50, 100");
  const loadedTablePageSizeOptionsInput = ref("10, 20, 50, 100");

  // Admin API Key 状态
  const adminApiKeyLoading = ref(true);
  const adminApiKeyExists = ref(false);
  const adminApiKeyMasked = ref("");
  const adminApiKeyOperating = ref(false);
  const newAdminApiKey = ref("");
  const subscriptionGroups = ref<AdminGroup[]>([]);

  // Custom / API-key account creation global defaults (#1256)
  const apiKeyAccountCreateDefaultsLoading = ref(true);
  const apiKeyAccountCreateDefaultsSaving = ref(false);
  const apiKeyAccountCreateDefaultsForm = reactive(defaultAPIKeyAccountCreateDefaults());
  // UInput coerces numeric fields to number, but clearing the native input emits ''.
  // Expose an optional numeric model while keeping null as the API's explicit empty value.
  const normalizeNullableFiniteNumber = (value: unknown): number | null => {
    if (value === null || value === undefined || value === "") return null;
    const num = typeof value === "number" ? value : Number(value);
    return Number.isFinite(num) ? num : null;
  };
  const apiKeyAutoPauseThresholdInput = computed<number | undefined>({
    get: () => apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_threshold ?? undefined,
    set: (value) => {
      apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_threshold =
        normalizeNullableFiniteNumber(value);
    },
  });
  const apiKeyRateGuardMaxMultiplierInput = computed<number | undefined>({
    get: () => apiKeyAccountCreateDefaultsForm.upstream_rate_guard_max_rate_multiplier ?? undefined,
    set: (value) => {
      apiKeyAccountCreateDefaultsForm.upstream_rate_guard_max_rate_multiplier =
        normalizeNullableFiniteNumber(value);
    },
  });

  // Upstream billing probe state
  const upstreamBillingProbeLoading = ref(true);
  const upstreamBillingProbeSaving = ref(false);
  const upstreamBillingProbeApplying = ref(false);
  const upstreamBillingProbeForm = reactive({
    enabled: true,
    interval_minutes: 30,
    balance_interval_minutes: 30,
  });

  // Model whitelist auto-sync global settings (#872, #1256)
  const modelWhitelistAutoSyncLoading = ref(true);
  const modelWhitelistAutoSyncSaving = ref(false);
  const modelWhitelistAutoSyncApplying = ref(false);
  const modelWhitelistAutoSyncForm = reactive({
    enabled: true,
    default_enabled: true,
    default_interval_hours: 1,
  });

  const ollamaCloudUsageLoading = ref(true);
  const ollamaCloudUsageSaving = ref(false);
  const ollamaCloudUsageForm = reactive({
    enabled: false,
    interval_minutes: 60,
    debounce_minutes: 1,
  });

  // Overload Cooldown (529) 状态
  const overloadCooldownLoading = ref(true);
  const overloadCooldownSaving = ref(false);
  const overloadCooldownForm = reactive({
    enabled: true,
    cooldown_minutes: 10,
  });

  // Rate Limit Cooldown (429) 状态
  const rateLimit429CooldownLoading = ref(true);
  const rateLimit429CooldownSaving = ref(false);
  const rateLimit429CooldownForm = reactive({
    enabled: true,
    cooldown_seconds: 5,
  });

  // Panel API Rate Limit 状态
  const panelRateLimitLoading = ref(true);
  const panelRateLimitLoaded = ref(false);
  const panelRateLimitLoadError = ref(false);
  const panelRateLimitSaving = ref(false);
  const panelRateLimitForm = reactive({
    enabled: true,
    user_rpm: 240,
    heavy_rpm: 60,
    exempt_admin: true,
    public_ip_rpm: 300,
  });

  // Admin 401/403 探测告警 状态
  const adminAuthProbeLoading = ref(true);
  const adminAuthProbeSaving = ref(false);
  const adminAuthProbeForm = reactive({
    enabled: true,
    threshold: 30,
    distinct_paths: 10,
    window_minutes: 5,
    cooldown_minutes: 5,
  });

  // Stream Timeout 状态
  const streamTimeoutLoading = ref(true);
  const streamTimeoutSaving = ref(false);
  const streamTimeoutForm = reactive({
    enabled: true,
    action: "temp_unsched" as "temp_unsched" | "error" | "none",
    temp_unsched_minutes: 5,
    threshold_count: 3,
    threshold_window_minutes: 10,
  });

  // Rectifier 状态
  const rectifierLoading = ref(true);
  const rectifierSaving = ref(false);
  const rectifierForm = reactive({
    enabled: true,
    thinking_signature_enabled: true,
    thinking_budget_enabled: true,
    apikey_signature_enabled: false,
    apikey_signature_patterns: [] as string[],
    // 默认关闭：thinking 参数原样透传，与上游直连一致
    anthropic_thinking_rewrite_enabled: false,
  });

  // Beta Policy 状态
  const betaPolicyLoading = ref(true);
  const betaPolicySaving = ref(false);
  const betaPolicyForm = reactive({
    rules: [] as Array<{
      beta_token: string;
      action: "pass" | "filter" | "block";
      scope: "all" | "oauth" | "apikey" | "bedrock";
      error_message?: string;
      model_whitelist?: string[];
      fallback_action?: "pass" | "filter" | "block";
      fallback_error_message?: string;
    }>,
  });

  // OpenAI Fast/Flex Policy 状态
  const openaiFastPolicyForm = reactive({
    rules: [] as OpenAIFastPolicyRule[],
  });
  // 标记 openai_fast_policy_settings 是否已成功从后端加载，
  // 避免后端 GET 出错或字段缺失时，保存把默认规则覆盖成空数组。
  const openaiFastPolicyLoaded = ref(false);

  const tablePageSizeMin = 5;
  const tablePageSizeMax = 1000;
  const tablePageSizeDefault = 20;

  function defaultLoginAgreementDocuments(): LoginAgreementDocument[] {
    const locale = isZhLocale.value ? "zh" : "en";
    return bundledLegalDocuments(locale).map((doc) => ({
      id: doc.id,
      title: doc.title,
      content_md: "",
    }));
  }

  function normalizeLoginAgreementDocumentId(raw: string): string {
    return raw
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9_-]+/g, "-")
      .replace(/[-_]{2,}/g, "-")
      .replace(/^[-_]+|[-_]+$/g, "");
  }

  function loginAgreementRoutePath(
    doc: LoginAgreementDocument,
    index: number,
  ): string {
    const id =
      normalizeLoginAgreementDocumentId(doc.id || doc.title) || `doc-${index + 1}`;
    return `/legal/${id}`;
  }

  type ClaudeOAuthSystemPromptPreset =
    | "billing"
    | "system"
    | "expansion"
    | "custom";

  interface ClaudeOAuthSystemPromptBlock {
    id: string;
    enabled: boolean;
    expanded: boolean;
    type: "text";
    preset: ClaudeOAuthSystemPromptPreset;
    text: string;
    cacheControlEnabled: boolean;
    cacheControlTTL: string;
  }

  interface ClaudeOAuthSystemPromptRawBlock {
    enabled?: boolean;
    type?: string;
    text?: string;
    cache_control?: unknown;
  }

  const defaultClaudeCodeSystemPrompt =
    "You are Claude Code, Anthropic's official CLI for Claude.";

  const defaultClaudeCodeExpansionPrompt = `You are an interactive agent that helps users with software engineering tasks. Use the instructions below and the tools available to you to assist the user.

  IMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: pentesting engagements, CTF competitions, security research, or defensive use cases.
  IMPORTANT: You must NEVER generate or guess URLs for the user unless you are confident that the URLs are for helping the user with programming. You may use URLs provided by the user in their messages or local files.

  # Tone and style
   - Only use emojis if the user explicitly requests it. Avoid using emojis in all communication unless asked.
   - Your responses should be short and concise.
   - When referencing specific functions or pieces of code include the pattern file_path:line_number to allow the user to easily navigate to the source code location.
   - When referencing GitHub issues or pull requests, use the owner/repo#123 format (e.g. anthropics/claude-code#100) so they render as clickable links.
   - Do not use a colon before tool calls. Your tool calls may not be shown directly in the output, so text like "Let me read the file:" followed by a read tool call should just be "Let me read the file." with a period.`;

  let claudeOAuthSystemPromptBlockID = 0;

  function nextClaudeOAuthSystemPromptBlockID(): string {
    claudeOAuthSystemPromptBlockID += 1;
    return `claude-oauth-system-prompt-block-${claudeOAuthSystemPromptBlockID}`;
  }

  function normalizeClaudeOAuthSystemPromptCacheTTL(value: unknown): string {
    return typeof value === "string" && value.trim() ? value.trim() : "5m";
  }

  function detectClaudeOAuthSystemPromptPreset(
    text: string,
  ): ClaudeOAuthSystemPromptPreset {
    const trimmed = text.trim();
    if (trimmed === "{billing_header}") {
      return "billing";
    }
    if (
      trimmed === "{claude_code_system_prompt}" ||
      trimmed === defaultClaudeCodeSystemPrompt
    ) {
      return "system";
    }
    if (
      trimmed === "{claude_code_expansion_prompt}" ||
      trimmed === defaultClaudeCodeExpansionPrompt
    ) {
      return "expansion";
    }
    return "custom";
  }

  function normalizeClaudeOAuthSystemPromptBlockText(
    text: string,
    expansionPrompt = "",
  ): string {
    const trimmed = text.trim();
    if (trimmed === "{claude_code_system_prompt}") {
      return defaultClaudeCodeSystemPrompt;
    }
    if (trimmed === "{claude_code_expansion_prompt}") {
      return expansionPrompt.trim() || defaultClaudeCodeExpansionPrompt;
    }
    return text;
  }

  function createClaudeOAuthSystemPromptBlock(
    overrides: Partial<ClaudeOAuthSystemPromptBlock> = {},
  ): ClaudeOAuthSystemPromptBlock {
    const text = overrides.text ?? "";
    return {
      id: nextClaudeOAuthSystemPromptBlockID(),
      enabled: overrides.enabled ?? true,
      expanded: overrides.expanded ?? true,
      type: "text",
      preset: overrides.preset ?? detectClaudeOAuthSystemPromptPreset(text),
      text,
      cacheControlEnabled: overrides.cacheControlEnabled ?? false,
      cacheControlTTL: overrides.cacheControlTTL ?? "5m",
    };
  }

  function createDefaultClaudeOAuthSystemPromptBlocks(
    expansionPrompt = "",
  ): ClaudeOAuthSystemPromptBlock[] {
    const normalizedExpansionPrompt = expansionPrompt.trim();
    const expansionText =
      normalizedExpansionPrompt || defaultClaudeCodeExpansionPrompt;

    return [
      createClaudeOAuthSystemPromptBlock({
        preset: "billing",
        text: "{billing_header}",
      }),
      createClaudeOAuthSystemPromptBlock({
        preset: "system",
        text: defaultClaudeCodeSystemPrompt,
      }),
      createClaudeOAuthSystemPromptBlock({
        preset:
          expansionText === defaultClaudeCodeExpansionPrompt
            ? "expansion"
            : "custom",
        text: expansionText,
        cacheControlEnabled: true,
        cacheControlTTL: "5m",
      }),
    ];
  }

  function parseClaudeOAuthSystemPromptCacheControl(cacheControl: unknown): {
    enabled: boolean;
    ttl: string;
  } {
    if (cacheControl === true) {
      return { enabled: true, ttl: "5m" };
    }
    if (
      cacheControl &&
      typeof cacheControl === "object" &&
      !Array.isArray(cacheControl)
    ) {
      return {
        enabled: true,
        ttl: normalizeClaudeOAuthSystemPromptCacheTTL(
          (cacheControl as Record<string, unknown>).ttl,
        ),
      };
    }
    return { enabled: false, ttl: "5m" };
  }

  function parseClaudeOAuthSystemPromptBlocks(
    raw: string,
    expansionPrompt = "",
  ): ClaudeOAuthSystemPromptBlock[] {
    const trimmed = raw.trim();
    if (!trimmed) {
      return createDefaultClaudeOAuthSystemPromptBlocks(expansionPrompt);
    }

    try {
      const parsed = JSON.parse(trimmed) as
        | ClaudeOAuthSystemPromptRawBlock[]
        | { blocks?: ClaudeOAuthSystemPromptRawBlock[] };
      const rawBlocks = Array.isArray(parsed)
        ? parsed
        : Array.isArray(parsed.blocks)
          ? parsed.blocks
          : [];

      if (rawBlocks.length === 0) {
        return createDefaultClaudeOAuthSystemPromptBlocks(expansionPrompt);
      }

      return rawBlocks.map((block) => {
        const cacheControl = parseClaudeOAuthSystemPromptCacheControl(
          block.cache_control,
        );
        const text = normalizeClaudeOAuthSystemPromptBlockText(
          typeof block.text === "string" ? block.text : "",
          expansionPrompt,
        );
        return createClaudeOAuthSystemPromptBlock({
          enabled: block.enabled !== false,
          type: "text",
          text,
          preset: detectClaudeOAuthSystemPromptPreset(text),
          cacheControlEnabled: cacheControl.enabled,
          cacheControlTTL: cacheControl.ttl,
        });
      });
    } catch (_error) {
      return createDefaultClaudeOAuthSystemPromptBlocks(expansionPrompt);
    }
  }

  function serializeClaudeOAuthSystemPromptBlocksToJSON(
    blocks: ClaudeOAuthSystemPromptBlock[],
  ): string {
    const source =
      blocks.length > 0
        ? blocks
        : [
            createClaudeOAuthSystemPromptBlock({
              enabled: false,
              preset: "custom",
              text: "",
            }),
          ];

    const rawBlocks = source.map((block) => {
      const raw: ClaudeOAuthSystemPromptRawBlock = {
        enabled: block.enabled,
        type: block.type || "text",
        text: block.text,
      };
      if (block.cacheControlEnabled) {
        raw.cache_control = {
          type: "ephemeral",
          ttl: normalizeClaudeOAuthSystemPromptCacheTTL(block.cacheControlTTL),
        };
      }
      return raw;
    });

    return JSON.stringify(rawBlocks, null, 2);
  }

  const defaultClaudeOAuthSystemPromptBlocks =
    serializeClaudeOAuthSystemPromptBlocksToJSON(
      createDefaultClaudeOAuthSystemPromptBlocks(),
    );

  const claudeOAuthSystemPromptBlocks = ref<ClaudeOAuthSystemPromptBlock[]>(
    createDefaultClaudeOAuthSystemPromptBlocks(),
  );

  const claudeOAuthSystemPromptPresetOptions = computed(() => [
    {
      value: "billing",
      label: t("admin.settings.gatewayForwarding.systemBlockPresetBilling"),
    },
    {
      value: "system",
      label: t("admin.settings.gatewayForwarding.systemBlockPresetIdentity"),
    },
    {
      value: "expansion",
      label: t("admin.settings.gatewayForwarding.systemBlockPresetExpansion"),
    },
    {
      value: "custom",
      label: t("admin.settings.gatewayForwarding.systemBlockPresetCustom"),
    },
  ]);

  const claudeOAuthSystemPromptBlockTypeOptions = computed(() => [
    {
      value: "text",
      label: t("admin.settings.gatewayForwarding.systemBlockTypeText"),
    },
  ]);

  const claudeOAuthSystemPromptCacheTTLOptions = computed(() => [
    { value: "5m", label: t("admin.settings.gatewayForwarding.cacheTTL5m") },
    { value: "1h", label: t("admin.settings.gatewayForwarding.cacheTTL1h") },
  ]);

  function getClaudeOAuthPresetLabel(
    preset: ClaudeOAuthSystemPromptPreset,
  ): string {
    return (
      claudeOAuthSystemPromptPresetOptions.value.find(
        (option) => option.value === preset,
      )?.label || t("admin.settings.gatewayForwarding.systemBlockPresetCustom")
    );
  }

  // The block's type is a one-value list today, but it is still a field the admin can see and change.
  function getClaudeOAuthBlockTypeLabel(type: string): string {
    return (
      claudeOAuthSystemPromptBlockTypeOptions.value.find(
        (option) => String(option.value) === String(type),
      )?.label || String(type)
    );
  }

  function syncClaudeOAuthSystemPromptBlocksFormField(): void {
    form.claude_oauth_system_prompt_blocks =
      serializeClaudeOAuthSystemPromptBlocksToJSON(
        claudeOAuthSystemPromptBlocks.value,
      );
  }

  function addClaudeOAuthSystemPromptBlock(): void {
    claudeOAuthSystemPromptBlocks.value.push(
      createClaudeOAuthSystemPromptBlock({
        expanded: true,
        preset: "custom",
        text: "",
      }),
    );
    syncClaudeOAuthSystemPromptBlocksFormField();
  }

  function toggleClaudeOAuthSystemPromptBlock(index: number): void {
    const block = claudeOAuthSystemPromptBlocks.value[index];
    if (!block) {
      return;
    }
    block.expanded = !block.expanded;
  }

  function removeClaudeOAuthSystemPromptBlock(index: number): void {
    claudeOAuthSystemPromptBlocks.value.splice(index, 1);
    syncClaudeOAuthSystemPromptBlocksFormField();
  }

  function moveClaudeOAuthSystemPromptBlock(
    index: number,
    direction: -1 | 1,
  ): void {
    const targetIndex = index + direction;
    if (
      targetIndex < 0 ||
      targetIndex >= claudeOAuthSystemPromptBlocks.value.length
    ) {
      return;
    }
    const blocks = claudeOAuthSystemPromptBlocks.value;
    const current = blocks[index];
    blocks[index] = blocks[targetIndex];
    blocks[targetIndex] = current;
    syncClaudeOAuthSystemPromptBlocksFormField();
  }

  function applyClaudeOAuthSystemPromptPreset(
    index: number,
    value: string | number | boolean | null,
  ): void {
    const block = claudeOAuthSystemPromptBlocks.value[index];
    if (!block) {
      return;
    }
    const preset = String(value || "custom") as ClaudeOAuthSystemPromptPreset;
    block.preset = preset;
    block.type = "text";
    if (preset === "billing") {
      block.text = "{billing_header}";
      block.cacheControlEnabled = false;
      block.cacheControlTTL = "5m";
    } else if (preset === "system") {
      block.text = defaultClaudeCodeSystemPrompt;
      block.cacheControlEnabled = false;
      block.cacheControlTTL = "5m";
    } else if (preset === "expansion") {
      block.text =
        form.claude_oauth_system_prompt.trim() ||
        defaultClaudeCodeExpansionPrompt;
      block.cacheControlEnabled = true;
      block.cacheControlTTL = "5m";
    }
    syncClaudeOAuthSystemPromptBlocksFormField();
  }

  function markClaudeOAuthSystemPromptBlockCustom(
    block: ClaudeOAuthSystemPromptBlock,
  ): void {
    block.preset = detectClaudeOAuthSystemPromptPreset(block.text);
    syncClaudeOAuthSystemPromptBlocksFormField();
  }

  function resetClaudeOAuthSystemPromptBlocks(): void {
    claudeOAuthSystemPromptBlocks.value = createDefaultClaudeOAuthSystemPromptBlocks(
      form.claude_oauth_system_prompt,
    );
    syncClaudeOAuthSystemPromptBlocksFormField();
  }


  type SettingsForm = Omit<
    SystemSettings,
    | "wechat_connect_open_enabled"
    | "wechat_connect_mp_enabled"
    | "wechat_connect_mobile_enabled"
  > & {
    /** Form always binds a concrete boolean (SystemSettings marks this optional). */
    channel_monitor_hide_throughput: boolean;
    channel_monitor_hide_user_ranking: boolean;
    payment_recharge_center_enabled: boolean;
    invoice_enabled: boolean;
    invoice_api_base_url: string;
    invoice_api_key: string;
    invoice_clear_api_key: boolean;
    invoice_api_key_configured: boolean;
    invoice_fee_surcharge_percent: number;
    invoice_cny_to_balance_rate: number;
    invoice_default_item: string;
    invoice_min_amount_cny: number;
    invoice_auto_approve_enabled: boolean;
    invoice_auto_approve_max_amount_cny: number;
    invoice_webhook_url: string;
    invoice_webhook_secret_configured: boolean;
    smtp_password: string;
    turnstile_secret_key: string;
    tencent_captcha_app_secret_key: string;
    tencent_captcha_cloud_secret_id: string;
    tencent_captcha_cloud_secret_key: string;
    aliyun_captcha_access_key_secret: string;
    linuxdo_connect_client_secret: string;
    dingtalk_connect_client_secret: string;
    wechat_connect_app_secret: string;
    wechat_connect_open_app_secret: string;
    wechat_connect_mp_app_secret: string;
    wechat_connect_mobile_app_secret: string;
    wechat_connect_open_enabled: boolean;
    wechat_connect_mp_enabled: boolean;
    wechat_connect_mobile_enabled: boolean;
    oidc_connect_client_secret: string;
    github_oauth_client_secret: string;
    google_oauth_client_secret: string;
    force_email_on_third_party_signup: boolean;
    openai_low_upstream_rate_priority_enabled: boolean;
    openai_oauth_scheduling_rate_multiplier: number;
    codex_quota_overdraft_enabled: boolean;
    codex_quota_overdraft_business_injection_enabled: boolean;
    openai_advanced_scheduler_enabled: boolean;
    openai_advanced_scheduler_sticky_weighted_enabled: boolean;
    openai_advanced_scheduler_subscription_priority_enabled: boolean;
    openai_capability_auto_detect_enabled: boolean;
    openai_advanced_scheduler_lb_top_k: string;
    openai_advanced_scheduler_weight_priority: string;
    openai_advanced_scheduler_weight_load: string;
    openai_advanced_scheduler_weight_queue: string;
    openai_advanced_scheduler_weight_error_rate: string;
    openai_advanced_scheduler_weight_ttft: string;
    openai_advanced_scheduler_weight_reset: string;
    openai_advanced_scheduler_weight_quota_headroom: string;
    openai_advanced_scheduler_weight_upstream_cost: string;
    openai_advanced_scheduler_weight_previous_response: string;
    openai_advanced_scheduler_weight_session_sticky: string;
    teams_enabled: boolean;
    subsite_enabled: boolean;
    ai_tools_enabled: boolean;
    personal_api_key_enabled: boolean;
    api_key_create_verification_enabled: boolean;
    bark_notify_enabled: boolean;
    feishu_notify_enabled: boolean;
    wecom_notify_enabled: boolean;
    smtp_dispatch_strategy: "failover" | "weighted_round_robin";
    // 系统全局平台限额 map；form 内始终归一化为全 4 平台对象（模板非空绑定依赖此不变量）
    default_platform_quotas: DefaultPlatformQuotasMap;
    account_scheduling_thresholds: ReturnType<typeof normalizeAccountSchedulingThresholdsMap>;
    zero_output_client_cancel_default_policy: ZeroOutputEffectivePolicy;
    zero_output_cancel_guard_enabled: boolean;
    zero_output_cancel_guard_hourly_threshold: number;
    zero_output_cancel_guard_ratio_threshold: number;
    max_output_tokens_cap_enabled: boolean;
    max_output_tokens_global_cap: number;
    billing_pricing_guard_settings: {
      mode: 'legacy' | 'allow_warn' | 'reject';
      fallback_policy: 'default' | 'strict' | 'mapping_chain';
      free_models: string[];
      group_overrides: Record<string, { mode?: 'legacy' | 'allow_warn' | 'reject' | ''; fallback_policy?: 'default' | 'strict' | 'mapping_chain' | '' }>;
    };
  };

  const schedulingThresholdPlatforms = SCHEDULING_THRESHOLD_PLATFORMS;

  const form = reactive<SettingsForm>({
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
    passkey_enabled: false,
    passkey_configured: false,
    passkey_rp_id: "",
    passkey_rp_origins: [],
    session_binding_enabled: false,
    step_up_enabled: false,
    login_shape_disguise_enabled: false,
    audit_log_retention_days: 180,
    login_agreement_enabled: false,
    login_agreement_mode: "modal",
    login_agreement_updated_at: "2026-03-31",
    login_agreement_documents: defaultLoginAgreementDocuments(),
    default_balance: 0,
    default_platform_quotas: normalizePlatformQuotasMap() as DefaultPlatformQuotasMap,
    account_scheduling_thresholds: normalizeAccountSchedulingThresholdsMap(),
    affiliate_rebate_rate: 20,
    affiliate_rebate_freeze_hours: 0,
    affiliate_rebate_duration_days: 0,
    affiliate_rebate_per_invitee_cap: 0,
    affiliate_admin_recharge_enabled: true,
    affiliate_withdrawal_enabled: false,
    affiliate_withdrawal_auto_approve: false,
    affiliate_min_withdrawal_amount: 10,
    default_concurrency: 1,
    default_subscriptions: [],
    force_email_on_third_party_signup: false,
    default_user_rpm_limit: 0,
    ticket_min_balance: 20,
    ticket_daily_limit: 1,
    site_name: "Sub2API",
    site_logo: "",
    site_subtitle: "Subscription to API Conversion Platform",
    api_base_url: "",
    contact_info: "",
    doc_url: "",
    home_content: "",
    compact_home_enabled: false,
    backend_mode_enabled: false,
    hide_ccs_import_button: false,
    payment_enabled: false,
    payment_recharge_center_enabled: false,
    risk_control_enabled: false,
    cyber_session_block_enabled: false,
    cyber_session_block_ttl_seconds: 3600,
    payment_min_amount: 1,
    payment_max_amount: 10000,
    payment_daily_limit: 50000,
    payment_max_pending_orders: 3,
    payment_order_timeout_minutes: 30,
    payment_balance_disabled: false,
    payment_balance_recharge_multiplier: 1,
    payment_subscription_usd_to_cny_rate: 0,
    payment_recharge_fee_rate: 0,
    payment_enabled_types: [],
    payment_help_image_url: "",
    payment_help_text: "",
    payment_product_name_prefix: "",
    payment_product_name_suffix: "",
    payment_load_balance_strategy: "round-robin",
    payment_cancel_rate_limit_enabled: false,
    payment_cancel_rate_limit_max: 10,
    payment_cancel_rate_limit_window: 1,
    payment_cancel_rate_limit_unit: "day",
    payment_cancel_rate_limit_window_mode: "rolling",
    payment_alipay_force_qrcode: false,
    payment_alipay_mobile_precreate_deep_link: false,
    payment_auto_refund_enabled: false,
    payment_auto_refund_max_amount: 0,
    invoice_enabled: false,
    invoice_api_base_url: "",
    invoice_api_key: "",
    invoice_clear_api_key: false,
    invoice_api_key_configured: false,
    invoice_fee_surcharge_percent: 1,
    invoice_cny_to_balance_rate: 0,
    invoice_default_item: t("admin.settings.invoice.defaultItemDefault"),
    invoice_min_amount_cny: 0.01,
    invoice_auto_approve_enabled: false,
    invoice_auto_approve_max_amount_cny: 0,
    invoice_webhook_url: "",
    invoice_webhook_secret_configured: false,
    table_default_page_size: tablePageSizeDefault,
    table_page_size_options: [10, 20, 50, 100],
    custom_menu_items: [] as Array<{
      id: string;
      label: string;
      icon_svg: string;
      url: string;
      visibility: "user" | "admin";
      sort_order: number;
      hide_open_button?: boolean;
    }>,
    custom_endpoints: [] as Array<{
      name: string;
      endpoint: string;
      description: string;
      min_recharge: number;
    }>,
    frontend_url: "",
    ticket_admin_email: "",
    smtp_host: "",
    smtp_port: 587,
    smtp_username: "",
    smtp_password: "",
    smtp_password_configured: false,
    smtp_from_email: "",
    smtp_from_name: "",
    smtp_use_tls: true,
    smtp_dispatch_strategy: "failover" as "failover" | "weighted_round_robin",
    // Cloudflare Turnstile
    turnstile_enabled: false,
    turnstile_site_key: "",
    turnstile_secret_key: "",
    turnstile_secret_key_configured: false,
    tencent_captcha_enabled: false,
    tencent_captcha_app_id: "",
    tencent_captcha_app_secret_key: "",
    tencent_captcha_app_secret_key_configured: false,
    tencent_captcha_cloud_secret_id: "",
    tencent_captcha_cloud_secret_id_configured: false,
    tencent_captcha_cloud_secret_key: "",
    tencent_captcha_cloud_secret_key_configured: false,
    tencent_captcha_region: "cn",
    aliyun_captcha_enabled: false,
    aliyun_captcha_access_key_id: "",
    aliyun_captcha_access_key_secret: "",
    aliyun_captcha_access_key_secret_configured: false,
    aliyun_captcha_scene_id: "",
    aliyun_captcha_prefix: "",
    aliyun_captcha_region: "cn",
    api_key_acl_trust_forwarded_ip: true,
    forwarded_client_ip_headers: [],
    // LinuxDo Connect OAuth 登录
    linuxdo_connect_enabled: false,
    linuxdo_connect_client_id: "",
    linuxdo_connect_client_secret: "",
    linuxdo_connect_client_secret_configured: false,
    linuxdo_connect_redirect_url: "",
    // DingTalk Connect OAuth 登录
    dingtalk_connect_enabled: false,
    dingtalk_connect_client_id: "",
    dingtalk_connect_client_secret: "",
    dingtalk_connect_client_secret_configured: false,
    dingtalk_connect_redirect_url: "",
    dingtalk_connect_corp_restriction_policy: "none",
    dingtalk_connect_internal_corp_id: "",
    dingtalk_connect_bypass_registration: false,
    dingtalk_connect_sync_corp_email: false,
    dingtalk_connect_sync_display_name: false,
    dingtalk_connect_sync_dept: false,
    dingtalk_connect_sync_corp_email_attr_key: "dingtalk_email",
    dingtalk_connect_sync_display_name_attr_key: "dingtalk_name",
    dingtalk_connect_sync_dept_attr_key: "dingtalk_department",
    dingtalk_connect_sync_corp_email_attr_name: localText("钉钉企业邮箱", "DingTalk Corporate Email"),
    dingtalk_connect_sync_display_name_attr_name: localText("钉钉姓名", "DingTalk Name"),
    dingtalk_connect_sync_dept_attr_name: localText("钉钉部门", "DingTalk Department"),
    wechat_connect_enabled: false,
    wechat_connect_app_id: "",
    wechat_connect_app_secret: "",
    wechat_connect_app_secret_configured: false,
    wechat_connect_open_app_id: "",
    wechat_connect_open_app_secret: "",
    wechat_connect_open_app_secret_configured: false,
    wechat_connect_mp_app_id: "",
    wechat_connect_mp_app_secret: "",
    wechat_connect_mp_app_secret_configured: false,
    wechat_connect_mobile_app_id: "",
    wechat_connect_mobile_app_secret: "",
    wechat_connect_mobile_app_secret_configured: false,
    wechat_connect_open_enabled: false,
    wechat_connect_mp_enabled: false,
    wechat_connect_mobile_enabled: false,
    wechat_connect_mode: "open",
    wechat_connect_scopes: "snsapi_login",
    wechat_connect_redirect_url: "",
    wechat_connect_frontend_redirect_url: "/auth/wechat/callback",
    // Generic OIDC OAuth 登录
    oidc_connect_enabled: false,
    oidc_connect_provider_name: "OIDC",
    oidc_connect_client_id: "",
    oidc_connect_client_secret: "",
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
    oidc_connect_use_pkce: false,
    oidc_connect_validate_id_token: false,
    oidc_connect_allowed_signing_algs: "RS256,ES256,PS256",
    oidc_connect_clock_skew_seconds: 120,
    oidc_connect_require_email_verified: false,
    oidc_connect_userinfo_email_path: "",
    oidc_connect_userinfo_id_path: "",
    oidc_connect_userinfo_username_path: "",
    // GitHub / Google 邮箱快捷登录
    github_oauth_enabled: false,
    github_oauth_client_id: "",
    github_oauth_client_secret: "",
    github_oauth_client_secret_configured: false,
    github_oauth_redirect_url: "",
    github_oauth_frontend_redirect_url: "/auth/oauth/callback",
    google_oauth_enabled: false,
    google_oauth_client_id: "",
    google_oauth_client_secret: "",
    google_oauth_client_secret_configured: false,
    google_oauth_redirect_url: "",
    google_oauth_frontend_redirect_url: "/auth/oauth/callback",
    // Model fallback
    enable_model_fallback: false,
    fallback_model_anthropic: "claude-3-5-sonnet-20241022",
    fallback_model_openai: "gpt-4o",
    fallback_model_gemini: "gemini-2.5-pro",
    fallback_model_antigravity: "gemini-2.5-pro",
    grok_default_text_model: "grok-4.5",
    grok_cross_client_model_map_enabled: false,
    grok_default_base_url_mode: "cli",
    // Identity patch (Claude -> Gemini)
    enable_identity_patch: true,
    identity_patch_prompt: "",
    // Ops monitoring (vNext)
    ops_monitoring_enabled: true,
    ops_realtime_monitoring_enabled: true,
    ops_query_mode_default: "auto",
    ops_metrics_interval_seconds: 60,
    // Claude Code version check
    min_claude_code_version: "",
    max_claude_code_version: "",
    // 分组隔离
    allow_ungrouped_key_scheduling: false,
    openai_low_upstream_rate_priority_enabled: false,
    openai_oauth_scheduling_rate_multiplier: 1,
    // Codex 5h/7d detector stays on for compatibility; real-request injection
    // is opt-in because upstream may count the synthetic tool pair.
    codex_quota_overdraft_enabled: true,
    codex_quota_overdraft_business_injection_enabled: false,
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
    // Gateway forwarding behavior
    openai_ttft_mode: "semantic",
    enable_fingerprint_unification: true,
    enable_metadata_passthrough: false,
    enable_cch_signing: false,
    enable_claude_oauth_system_prompt_injection: true,
    claude_oauth_system_prompt: "",
    claude_oauth_system_prompt_blocks: defaultClaudeOAuthSystemPromptBlocks,
    enable_anthropic_cache_ttl_1h_injection: false,
    // 两套预扣费系统运行时开关，默认都关
    billing_balance_preauthorization_enabled: false,
    billing_inflight_reservation_enabled: false,
    billing_pricing_guard_settings: {
      mode: "legacy",
      fallback_policy: "default",
      free_models: [],
      group_overrides: {},
    },
    // 0 输出客户端撤单全局默认策略与防刷守卫
    zero_output_client_cancel_default_policy: "bill_after_accepted" as ZeroOutputEffectivePolicy,
    zero_output_cancel_guard_enabled: true,
    zero_output_cancel_guard_hourly_threshold: 100,
    zero_output_cancel_guard_ratio_threshold: 0.6,
    // 出站 max_output_tokens 自动钳制保护（默认开启，兜底上限 1.1M）
    max_output_tokens_cap_enabled: true,
    max_output_tokens_global_cap: 1100000,
    rewrite_message_cache_control: false,
    enable_client_dateline_normalization: true,
    antigravity_user_agent_version: "",
    openai_codex_user_agent: "",
    openai_codex_client_version: "",
    // 只读展示：自动同步任务写入的官方最新稳定版，不参与提交（提交载荷按字段显式构造）
    openai_codex_client_version_synced: "",
    openai_codex_version_auto_sync_enabled: true,
    openai_codex_ticket_enabled: false,
    openai_codex_ticket_harvest_proxy_url: "",
    openai_codex_ticket_harvest_proxy_configured: false,
    // codex_cli_only 加固
    min_codex_version: "",
    max_codex_version: "",
    codex_cli_only_blacklist: "",
    codex_cli_only_whitelist: "",
    codex_cli_only_allow_app_server_clients: false,
    codex_cli_only_engine_fingerprint_signals: "",
    // 余额、订阅到期与账号限额通知
    balance_low_notify_enabled: false,
    balance_low_notify_threshold: 0,
    balance_low_notify_recharge_url: "",
    balance_low_notify_cooldown_minutes: 30,
    balance_low_notify_runway_enabled: true,
    balance_low_notify_runway_tiers: "60,30,20,10,5",
    subscription_expiry_notify_enabled: true,
    account_quota_notify_enabled: false,
    account_quota_notify_emails: [] as NotifyEmailEntry[],
    // Channel Monitor feature switch
    channel_monitor_enabled: true,
    channel_monitor_hide_throughput: false,
    channel_monitor_hide_user_ranking: false,
    // Available Channels feature switch
    available_channels_enabled: false,
    // Model Plaza feature switches + description
    model_plaza_enabled: false,
    model_plaza_require_auth: false,
    model_plaza_description: '',
    // Affiliate (邀请返利) feature switch
    affiliate_enabled: false,
    // Teams collaboration feature switch
    teams_enabled: true,
    // Subsite feature switch (opt-in, default false)
    subsite_enabled: false,
    // AI tools & user profile feature switches
    ai_tools_enabled: true,
    personal_api_key_enabled: true,
    api_key_create_verification_enabled: true,
    bark_notify_enabled: true,
    feishu_notify_enabled: true,
    wecom_notify_enabled: true,
    // Allow user view error requests
    allow_user_view_error_requests: false,
    // Allow user view masked usage ranking
    usage_user_ranking_enabled: false,
  });

  const zeroOutputDefaultPolicyOptions = computed(() => [
    {
      value: "bill_after_accepted",
      label: t("admin.accounts.zeroOutputBilling.policyOptions.bill_after_accepted"),
    },
    {
      value: "waive_always",
      label: t("admin.accounts.zeroOutputBilling.policyOptions.waive_always"),
    },
    {
      value: "bill_always",
      label: t("admin.accounts.zeroOutputBilling.policyOptions.bill_always"),
    },
  ]);

  // 人机验证 UI 状态：单卡片「总开关 + 服务商单选」，落库仍是三个独立
  // enabled 键（与上游一致），由下面的映射保证同一时间至多一家启用。
  type CaptchaProviderSelection = "turnstile" | "tencent" | "aliyun";

  const captchaProviderSelection = ref<CaptchaProviderSelection>("turnstile");

  function applyCaptchaSelection(provider: CaptchaProviderSelection | null): void {
    form.turnstile_enabled = provider === "turnstile";
    form.tencent_captcha_enabled = provider === "tencent";
    form.aliyun_captcha_enabled = provider === "aliyun";
  }

  const captchaMasterEnabled = computed({
    get: () =>
      form.turnstile_enabled ||
      form.tencent_captcha_enabled ||
      form.aliyun_captcha_enabled,
    set: (enabled: boolean) =>
      applyCaptchaSelection(enabled ? captchaProviderSelection.value : null),
  });

  function selectCaptchaProvider(provider: CaptchaProviderSelection): void {
    captchaProviderSelection.value = provider;
    applyCaptchaSelection(provider);
  }

  // 天御中国站与国际站是两套独立账号体系，控制台与文档入口不通用，
  // 按当前选择的站点给出对应链接，避免管理员在错误的控制台里找不到 CaptchaAppId。
  const tencentCaptchaLinks = computed(() =>
    form.tencent_captcha_region === "intl"
      ? {
          console: "https://console.tencentcloud.com/captcha/graphical",
          cloudKeys: "https://console.tencentcloud.com/cam/capi",
          webDocs: "https://www.tencentcloud.com/document/product/1159/49680",
        }
      : {
          console: "https://console.cloud.tencent.com/captcha",
          cloudKeys: "https://console.cloud.tencent.com/cam/capi",
          webDocs: "https://cloud.tencent.com/document/product/1110/36841",
        },
  );

  function syncCaptchaProviderSelection(): void {
    if (form.tencent_captcha_enabled) {
      captchaProviderSelection.value = "tencent";
    } else if (form.aliyun_captcha_enabled) {
      captchaProviderSelection.value = "aliyun";
    } else if (form.turnstile_enabled) {
      captchaProviderSelection.value = "turnstile";
    }
  }

  type OpenAIAdvancedSchedulerOverrideKey =
    | "openai_advanced_scheduler_lb_top_k"
    | "openai_advanced_scheduler_weight_priority"
    | "openai_advanced_scheduler_weight_load"
    | "openai_advanced_scheduler_weight_queue"
    | "openai_advanced_scheduler_weight_error_rate"
    | "openai_advanced_scheduler_weight_ttft"
    | "openai_advanced_scheduler_weight_reset"
    | "openai_advanced_scheduler_weight_quota_headroom"
    | "openai_advanced_scheduler_weight_upstream_cost"
    | "openai_advanced_scheduler_weight_previous_response"
    | "openai_advanced_scheduler_weight_session_sticky";

  type OpenAIAdvancedSchedulerEffectiveKey =
    | "openai_advanced_scheduler_effective_lb_top_k"
    | "openai_advanced_scheduler_effective_weight_priority"
    | "openai_advanced_scheduler_effective_weight_load"
    | "openai_advanced_scheduler_effective_weight_queue"
    | "openai_advanced_scheduler_effective_weight_error_rate"
    | "openai_advanced_scheduler_effective_weight_ttft"
    | "openai_advanced_scheduler_effective_weight_reset"
    | "openai_advanced_scheduler_effective_weight_quota_headroom"
    | "openai_advanced_scheduler_effective_weight_upstream_cost"
    | "openai_advanced_scheduler_effective_weight_previous_response"
    | "openai_advanced_scheduler_effective_weight_session_sticky";

  const openAIAdvancedSchedulerWeightFields = computed<
    Array<{
      key: OpenAIAdvancedSchedulerOverrideKey;
      label: string;
      placeholder: string;
    }>
  >(() => {
    const placeholder = (
      effectiveKey: OpenAIAdvancedSchedulerEffectiveKey,
      fallbackValue: string,
    ) => {
      const effectiveValue = String(
        (form as Record<string, unknown>)[effectiveKey] ?? "",
      ).trim();
      return t("admin.settings.openaiExperimentalScheduler.defaultPlaceholder", {
        value: effectiveValue || fallbackValue,
      });
    };

    return [
      {
        key: "openai_advanced_scheduler_lb_top_k",
        label: t("admin.settings.openaiExperimentalScheduler.topKLabel"),
        placeholder: placeholder("openai_advanced_scheduler_effective_lb_top_k", "7"),
      },
      {
        key: "openai_advanced_scheduler_weight_priority",
        label: t("admin.settings.openaiExperimentalScheduler.priorityWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_priority", "1"),
      },
      {
        key: "openai_advanced_scheduler_weight_load",
        label: t("admin.settings.openaiExperimentalScheduler.loadWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_load", "1"),
      },
      {
        key: "openai_advanced_scheduler_weight_queue",
        label: t("admin.settings.openaiExperimentalScheduler.queueWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_queue", "0.7"),
      },
      {
        key: "openai_advanced_scheduler_weight_error_rate",
        label: t("admin.settings.openaiExperimentalScheduler.errorRateWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_error_rate", "0.8"),
      },
      {
        key: "openai_advanced_scheduler_weight_ttft",
        label: t("admin.settings.openaiExperimentalScheduler.ttftWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_ttft", "0.5"),
      },
      {
        key: "openai_advanced_scheduler_weight_reset",
        label: t("admin.settings.openaiExperimentalScheduler.resetWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_reset", "0"),
      },
      {
        key: "openai_advanced_scheduler_weight_quota_headroom",
        label: t("admin.settings.openaiExperimentalScheduler.quotaHeadroomWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_quota_headroom", "0"),
      },
      {
        key: "openai_advanced_scheduler_weight_upstream_cost",
        label: t("admin.settings.openaiExperimentalScheduler.upstreamCostWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_upstream_cost", "0"),
      },
      {
        key: "openai_advanced_scheduler_weight_previous_response",
        label: t("admin.settings.openaiExperimentalScheduler.previousResponseWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_previous_response", "5"),
      },
      {
        key: "openai_advanced_scheduler_weight_session_sticky",
        label: t("admin.settings.openaiExperimentalScheduler.sessionStickyWeight"),
        placeholder: placeholder("openai_advanced_scheduler_effective_weight_session_sticky", "3"),
      },
    ];
  });

  const authSourceDefaults = reactive<AuthSourceDefaultsState>(
    buildAuthSourceDefaultsState({}),
  );

  const authSourceDefaultsMeta = computed(() => [
    {
      source: "email" as AuthSourceType,
      title: t("admin.settings.authSourceDefaults.sources.email.title"),
      description: t("admin.settings.authSourceDefaults.sources.email.description"),
    },
    {
      source: "linuxdo" as AuthSourceType,
      title: t("admin.settings.authSourceDefaults.sources.linuxdo.title"),
      description: t("admin.settings.authSourceDefaults.sources.linuxdo.description"),
    },
    {
      source: "oidc" as AuthSourceType,
      title: t("admin.settings.authSourceDefaults.sources.oidc.title"),
      description: t("admin.settings.authSourceDefaults.sources.oidc.description"),
    },
    {
      source: "wechat" as AuthSourceType,
      title: t("admin.settings.authSourceDefaults.sources.wechat.title"),
      description: t("admin.settings.authSourceDefaults.sources.wechat.description"),
    },
    {
      source: "github" as AuthSourceType,
      title: "GitHub",
      description: localText(
        "通过 GitHub 已验证邮箱首次注册或首次绑定时应用。",
        "Applied on first signup or first bind through a verified GitHub email.",
      ),
    },
    {
      source: "google" as AuthSourceType,
      title: "Google",
      description: localText(
        "通过 Google 已验证邮箱首次注册或首次绑定时应用。",
        "Applied on first signup or first bind through a verified Google email.",
      ),
    },
    {
      source: "dingtalk" as AuthSourceType,
      title: t("auth.dingtalkProviderName"),
      description: localText(
        "通过钉钉首次注册或首次绑定时应用。",
        "Applied on first signup or first bind through DingTalk.",
      ),
    },
  ]);

  // Proxies for web search emulation ProxySelector
  const webSearchProxies = ref<Proxy[]>([]);

  // Web Search Emulation config (loaded/saved separately)
  const DEFAULT_WEB_SEARCH_QUOTA_LIMIT = 1000;

  const webSearchConfig = reactive<WebSearchEmulationConfig>({
    enabled: false,
    providers: [],
  });
  const loadedWebSearchSnapshot = ref('');
  const webSearchHydrated = ref(false);

  function stableSettingsValue(value: unknown): string {
    if (Array.isArray(value)) {
      return `[${value
        .map((item) =>
          item === undefined || typeof item === "function" || typeof item === "symbol"
            ? "null"
            : stableSettingsValue(item),
        )
        .join(",")}]`;
    }
    if (value !== null && typeof value === "object") {
      const object = value as Record<string, unknown>;
      return `{${Object.keys(object)
        .filter((key) => {
          const prop = object[key];
          return prop !== undefined && typeof prop !== "function" && typeof prop !== "symbol";
        })
        .sort()
        .map((key) => `${JSON.stringify(key)}:${stableSettingsValue(object[key])}`)
        .join(",")}}`;
    }
    return JSON.stringify(value) ?? "undefined";
  }

  const expandedProviders = reactive<Record<number, boolean>>({});
  const apiKeyVisible = reactive<Record<number, boolean>>({});
  const wsTestQuery = ref("");
  const wsTestLoading = ref(false);
  const wsTestResult = ref<WebSearchTestResult | null>(null);
  const wsTestDialogOpen = ref(false);

  function openTestDialog() {
    wsTestResult.value = null;
    wsTestDialogOpen.value = true;
  }

  function toggleProviderExpand(idx: number) {
    expandedProviders[idx] = !expandedProviders[idx];
  }

  function removeWebSearchProvider(idx: number) {
    webSearchConfig.providers.splice(idx, 1);
    // Re-index expandedProviders and apiKeyVisible after removal
    const newExpanded: Record<number, boolean> = {};
    const newVisible: Record<number, boolean> = {};
    for (let i = 0; i < webSearchConfig.providers.length; i++) {
      const oldIdx = i >= idx ? i + 1 : i;
      newExpanded[i] = expandedProviders[oldIdx] ?? false;
      newVisible[i] = apiKeyVisible[oldIdx] ?? false;
    }
    Object.keys(expandedProviders).forEach(
      (k) => delete expandedProviders[Number(k)],
    );
    Object.keys(apiKeyVisible).forEach((k) => delete apiKeyVisible[Number(k)]);
    Object.assign(expandedProviders, newExpanded);
    Object.assign(apiKeyVisible, newVisible);
  }

  function addWebSearchProvider() {
    const idx = webSearchConfig.providers.length;
    webSearchConfig.providers.push({
      type: "brave",
      api_key: "",
      api_key_configured: false,
      quota_limit: DEFAULT_WEB_SEARCH_QUOTA_LIMIT,
      subscribed_at: null,
      proxy_id: null,
      expires_at: null,
    } as WebSearchProviderConfig);
    expandedProviders[idx] = true;
  }

  function formatSubscribedAt(ts: number | null): string {
    if (!ts) return "";
    // Use UTC to avoid timezone drift on repeated edits
    const d = new Date(ts * 1000);
    const y = d.getUTCFullYear();
    const m = String(d.getUTCMonth() + 1).padStart(2, "0");
    const day = String(d.getUTCDate()).padStart(2, "0");
    return `${y}-${m}-${day}`;
  }

  function parseSubscribedAt(dateStr: string): number | null {
    if (!dateStr) return null;
    // Parse as UTC to match formatSubscribedAt
    return Math.floor(new Date(dateStr + "T00:00:00Z").getTime() / 1000);
  }

  function quotaPercentage(provider: WebSearchProviderConfig): number {
    if (!provider.quota_limit || provider.quota_limit <= 0) return 0;
    return ((provider.quota_used ?? 0) / provider.quota_limit) * 100;
  }

  // "used / limit" for the row's inline summary; an unset limit reads as unlimited, not as "0".
  function webSearchQuotaSummary(provider: WebSearchProviderConfig): string {
    const limit =
      provider.quota_limit != null && provider.quota_limit > 0
        ? String(provider.quota_limit)
        : "∞";
    return `${provider.quota_used ?? 0} / ${limit}`;
  }

  async function resetWebSearchUsage(idx: number) {
    const provider = webSearchConfig.providers[idx];
    if (!provider) return;
    if (!(await confirm(t("admin.settings.webSearchEmulation.resetUsageConfirm"))))
      return;
    try {
      await adminAPI.settings.resetWebSearchUsage({
        provider_type: provider.type,
      });
      provider.quota_used = 0;
      appStore.showSuccess(
        t("admin.settings.webSearchEmulation.resetUsageSuccess"),
      );
    } catch (err: unknown) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    }
  }

  async function copyApiKey(idx: number) {
    const key = webSearchConfig.providers[idx]?.api_key;
    if (!key) {
      appStore.showError(
        t("admin.settings.webSearchEmulation.apiKeyPlaceholder"),
      );
      return;
    }
    try {
      await navigator.clipboard.writeText(key);
      appStore.showSuccess(t("admin.settings.webSearchEmulation.copied"));
    } catch {
      appStore.showError(t("common.error"));
    }
  }

  async function testWebSearchProvider() {
    wsTestLoading.value = true;
    wsTestResult.value = null;
    try {
      const query =
        wsTestQuery.value.trim() ||
        t("admin.settings.webSearchEmulation.testDefaultQuery");
      wsTestResult.value = await adminAPI.settings.testWebSearchEmulation(query);
    } catch (err: unknown) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    } finally {
      wsTestLoading.value = false;
    }
  }

  async function loadWebSearchConfig(cacheGen = getViewCacheGeneration()) {
    try {
      const [resp, proxiesResp] = await Promise.all([
        adminAPI.settings.getWebSearchEmulationConfig(),
        adminAPI.proxies.list().catch(() => ({ items: [] as Proxy[] })),
      ]);
      if (!isViewCacheGenerationCurrent(cacheGen)) return;
      if (resp) {
        webSearchConfig.enabled = resp.enabled || false;
        webSearchConfig.providers = resp.providers || [];
      } else {
        webSearchConfig.enabled = false;
        webSearchConfig.providers = [];
      }
      loadedWebSearchSnapshot.value = JSON.stringify({
        enabled: webSearchConfig.enabled,
        providers: webSearchConfig.providers,
      });
      webSearchHydrated.value = true;
      webSearchProxies.value = proxiesResp.items || [];
    } catch (err: unknown) {
      if (!isViewCacheGenerationCurrent(cacheGen)) return;
      // 404 is expected when config hasn't been created yet; show error for other failures
      const status = (err as { status?: number })?.status;
      if (status === 404) {
        loadedWebSearchSnapshot.value = JSON.stringify({ enabled: false, providers: [] });
        webSearchHydrated.value = true;
      } else if (status !== undefined) {
        appStore.showError(extractApiErrorMessage(err, t("common.error")));
      }
    }
  }

  async function saveWebSearchConfig(): Promise<"saved" | "unchanged" | "failed"> {
    if (!webSearchHydrated.value) return "unchanged";
    try {
      for (const p of webSearchConfig.providers) {
        const raw = p.quota_limit;
        if (raw != null && Number(raw) !== 0 && Number(raw) < 1) {
          appStore.showError(
            t("admin.settings.webSearchEmulation.quotaLimitMustBePositive"),
          );
          return "failed";
        }
      }
      const providers = webSearchConfig.providers.map(
        (p: WebSearchProviderConfig) => ({
          ...p,
          quota_limit: Number(p.quota_limit) > 0 ? Number(p.quota_limit) : null,
        }),
      );
      const nextSnapshot = JSON.stringify({ enabled: webSearchConfig.enabled, providers });
      if (nextSnapshot === loadedWebSearchSnapshot.value) return "unchanged";
      await adminAPI.settings.updateWebSearchEmulationConfig({
        enabled: webSearchConfig.enabled,
        providers,
      });
      invalidateViewCache("admin:settings");
      loadedWebSearchSnapshot.value = nextSnapshot;
      return "saved";
    } catch (err: unknown) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
      return "failed";
    }
  }

  const defaultSubscriptionGroupOptions = computed<
    DefaultSubscriptionGroupOption[]
  >(() =>
    subscriptionGroups.value.map((group) => ({
      value: group.id,
      label: group.name,
      description: group.description,
      platform: group.platform,
      subscriptionType: group.subscription_type,
      rate: group.rate_multiplier,
    })),
  );

  const registrationEmailSuffixWhitelistSeparatorKeys = new Set([
    " ",
    ",",
    "，",
    "Enter",
    "Tab",
  ]);

  function removeRegistrationEmailSuffixWhitelistTag(suffix: string) {
    registrationEmailSuffixWhitelistTags.value =
      registrationEmailSuffixWhitelistTags.value.filter(
        (item) => item !== suffix,
      );
  }

  function addRegistrationEmailSuffixWhitelistTag(raw: string) {
    const suffix = normalizeRegistrationEmailSuffixDomain(raw);
    if (
      !isRegistrationEmailSuffixDomainValid(suffix) ||
      registrationEmailSuffixWhitelistTags.value.includes(suffix)
    ) {
      return;
    }
    registrationEmailSuffixWhitelistTags.value = [
      ...registrationEmailSuffixWhitelistTags.value,
      suffix,
    ];
  }

  function getEffectiveRegistrationEmailSuffixWhitelistTags(): string[] {
    const merged = [...registrationEmailSuffixWhitelistTags.value];
    const draft = registrationEmailSuffixWhitelistDraft.value;
    if (!draft) {
      return merged;
    }
    const tokens = parseRegistrationEmailSuffixWhitelistInput(draft);
    const candidates =
      tokens.length > 0
        ? tokens
        : [normalizeRegistrationEmailSuffixDomain(draft)];
    for (const suffix of candidates) {
      if (isRegistrationEmailSuffixDomainValid(suffix) && !merged.includes(suffix)) {
        merged.push(suffix);
      }
    }
    return merged;
  }

  function commitRegistrationEmailSuffixWhitelistDraft(): boolean {
    const rawDraft = registrationEmailSuffixWhitelistDraft.value.trim();
    if (!rawDraft) {
      registrationEmailSuffixWhitelistDraft.value = "";
      return true;
    }
    const parts = rawDraft.split(/[\s,，]+/).filter(Boolean);
    const invalidTokens: string[] = [];
    for (const part of parts) {
      const parsed = parseRegistrationEmailSuffixWhitelistInput(part);
      if (parsed.length === 1) {
        addRegistrationEmailSuffixWhitelistTag(parsed[0]);
      } else {
        invalidTokens.push(part);
      }
    }
    if (invalidTokens.length > 0) {
      registrationEmailSuffixWhitelistDraft.value = invalidTokens.join(", ");
      return false;
    }
    registrationEmailSuffixWhitelistDraft.value = "";
    return true;
  }

  function handleRegistrationEmailSuffixWhitelistDraftInput() {
    registrationEmailSuffixWhitelistDraft.value =
      normalizeRegistrationEmailSuffixDomain(
        registrationEmailSuffixWhitelistDraft.value,
      );
  }

  function handleRegistrationEmailSuffixWhitelistDraftKeydown(
    event: KeyboardEvent,
  ) {
    if (event.isComposing) {
      return;
    }

    if (registrationEmailSuffixWhitelistSeparatorKeys.has(event.key)) {
      event.preventDefault();
      commitRegistrationEmailSuffixWhitelistDraft();
      return;
    }

    if (
      event.key === "Backspace" &&
      !registrationEmailSuffixWhitelistDraft.value &&
      registrationEmailSuffixWhitelistTags.value.length > 0
    ) {
      registrationEmailSuffixWhitelistTags.value.pop();
    }
  }

  function handleRegistrationEmailSuffixWhitelistPaste(event: ClipboardEvent) {
    const text = event.clipboardData?.getData("text") || "";
    if (!text.trim()) {
      return;
    }
    event.preventDefault();
    const tokens = parseRegistrationEmailSuffixWhitelistInput(text);
    for (const token of tokens) {
      addRegistrationEmailSuffixWhitelistTag(token);
    }
  }

  const forwardedClientIpHeaderSeparatorKeys = new Set([
    " ",
    ",",
    "，",
    "Enter",
    "Tab",
  ]);
  const forwardedClientIpHeaderTokenPattern = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
  const maxForwardedClientIpHeaders = 16;

  type ForwardedClientIpHeaderResult = "added" | "duplicate" | "invalid" | "full";

  function normalizeForwardedClientIpHeader(raw: string): string {
    const header = raw.trim();
    if (!forwardedClientIpHeaderTokenPattern.test(header)) {
      return "";
    }

    return header
      .toLowerCase()
      .split("-")
      .map((part) => `${part.charAt(0).toUpperCase()}${part.slice(1)}`)
      .join("-");
  }

  function normalizeForwardedClientIpHeaders(value: unknown): string[] {
    if (!Array.isArray(value)) {
      return [];
    }

    const headers: string[] = [];
    const seen = new Set<string>();
    for (const raw of value) {
      if (typeof raw !== "string") {
        continue;
      }
      const header = normalizeForwardedClientIpHeader(raw);
      const key = header.toLowerCase();
      if (!header || seen.has(key) || headers.length >= maxForwardedClientIpHeaders) {
        continue;
      }
      seen.add(key);
      headers.push(header);
    }
    return headers;
  }

  function removeForwardedClientIpHeader(header: string) {
    form.forwarded_client_ip_headers = form.forwarded_client_ip_headers.filter(
      (item) => item !== header,
    );
  }

  function addForwardedClientIpHeader(raw: string): ForwardedClientIpHeaderResult {
    const header = normalizeForwardedClientIpHeader(raw);
    if (!header) {
      return "invalid";
    }
    if (
      form.forwarded_client_ip_headers.some(
        (item) => item.toLowerCase() === header.toLowerCase(),
      )
    ) {
      return "duplicate";
    }
    if (form.forwarded_client_ip_headers.length >= maxForwardedClientIpHeaders) {
      return "full";
    }
    form.forwarded_client_ip_headers = [
      ...form.forwarded_client_ip_headers,
      header,
    ];
    return "added";
  }

  function showForwardedClientIpHeaderError(result: ForwardedClientIpHeaderResult) {
    if (result === "invalid") {
      appStore.showError(t("admin.settings.apiKeyAcl.forwardedClientIpHeaderInvalid"));
    } else if (result === "full") {
      appStore.showError(
        t("admin.settings.apiKeyAcl.forwardedClientIpHeadersLimit", {
          max: maxForwardedClientIpHeaders,
        }),
      );
    }
  }

  function commitForwardedClientIpHeaderDraft() {
    const draft = forwardedClientIpHeaderDraft.value;
    if (!draft) {
      return;
    }
    const result = addForwardedClientIpHeader(draft);
    showForwardedClientIpHeaderError(result);
    forwardedClientIpHeaderDraft.value = "";
  }

  function handleForwardedClientIpHeaderKeydown(event: KeyboardEvent) {
    if (event.isComposing) {
      return;
    }
    if (forwardedClientIpHeaderSeparatorKeys.has(event.key)) {
      event.preventDefault();
      commitForwardedClientIpHeaderDraft();
      return;
    }
    if (
      event.key === "Backspace" &&
      !forwardedClientIpHeaderDraft.value &&
      form.forwarded_client_ip_headers.length > 0
    ) {
      form.forwarded_client_ip_headers.pop();
    }
  }

  function handleForwardedClientIpHeaderPaste(event: ClipboardEvent) {
    const text = event.clipboardData?.getData("text") || "";
    if (!text.trim()) {
      return;
    }
    event.preventDefault();

    let error: ForwardedClientIpHeaderResult | undefined;
    for (const token of text.split(/[,，;\r\n]+/)) {
      if (!token.trim()) {
        continue;
      }
      const result = addForwardedClientIpHeader(token);
      if (result === "invalid" || result === "full") {
        error = result;
      }
    }
    if (error) {
      showForwardedClientIpHeaderError(error);
    }
  }

  // Quota notify email helpers
  const addQuotaNotifyEmail = () => {
    if (!form.account_quota_notify_emails) {
      form.account_quota_notify_emails = [];
    }
    form.account_quota_notify_emails.push({
      email: "",
      disabled: false,
      verified: true,
    });
  };

  const currentOrigin =
    typeof window !== "undefined" ? window.location.origin : "";

  function buildApiCallbackUrl(path: string): string {
    const base = (form.api_base_url || currentOrigin).replace(/\/+$/, "");
    const apiRoot = base.endsWith("/api/v1") ? base : `${base}/api/v1`;
    return `${apiRoot}${path.startsWith("/") ? path : `/${path}`}`;
  }

  // LinuxDo OAuth redirect URL suggestion
  const linuxdoRedirectUrlSuggestion = computed(() => {
    return buildApiCallbackUrl("/auth/oauth/linuxdo/callback");
  });

  async function setAndCopyLinuxdoRedirectUrl() {
    const url = linuxdoRedirectUrlSuggestion.value;
    if (!url) return;

    form.linuxdo_connect_redirect_url = url;
    await copyToClipboard(
      url,
      t("admin.settings.linuxdo.redirectUrlSetAndCopied"),
    );
  }

  type EmailOAuthProvider = "github" | "google";

  const githubOAuthRedirectUrlSuggestion = computed(() => {
    return buildApiCallbackUrl("/auth/oauth/github/callback");
  });

  const googleOAuthRedirectUrlSuggestion = computed(() => {
    return buildApiCallbackUrl("/auth/oauth/google/callback");
  });

  async function setAndCopyEmailOAuthRedirectUrl(provider: EmailOAuthProvider) {
    const url =
      provider === "github"
        ? githubOAuthRedirectUrlSuggestion.value
        : googleOAuthRedirectUrlSuggestion.value;
    if (!url) return;

    if (provider === "github") {
      form.github_oauth_redirect_url = url;
    } else {
      form.google_oauth_redirect_url = url;
    }
    await copyToClipboard(
      url,
      localText("回调地址已写入并复制。", "Callback URL set and copied."),
    );
  }

  const wechatRedirectUrlSuggestion = computed(() => {
    return buildApiCallbackUrl("/auth/oauth/wechat/callback");
  });

  function syncWeChatConnectMode(preferredMode?: WeChatConnectMode) {
    if (form.wechat_connect_mp_enabled && form.wechat_connect_mobile_enabled) {
      if (preferredMode === "mobile") {
        form.wechat_connect_mp_enabled = false;
      } else {
        form.wechat_connect_mobile_enabled = false;
      }
    }

    const capabilities = resolveWeChatConnectModeCapabilities(
      form.wechat_connect_open_enabled,
      form.wechat_connect_mp_enabled,
      form.wechat_connect_mobile_enabled,
      form.wechat_connect_mode,
    );
    form.wechat_connect_open_enabled = capabilities.openEnabled;
    form.wechat_connect_mp_enabled = capabilities.mpEnabled;
    form.wechat_connect_mobile_enabled = capabilities.mobileEnabled;
    form.wechat_connect_mode = deriveWeChatConnectStoredMode(
      capabilities.openEnabled,
      capabilities.mpEnabled,
      capabilities.mobileEnabled,
      form.wechat_connect_mode,
    );
    form.wechat_connect_scopes = defaultWeChatConnectScopesForMode(
      form.wechat_connect_mode,
    );
  }

  function handleWeChatOpenEnabledChange(value: boolean) {
    form.wechat_connect_open_enabled = value;
    syncWeChatConnectMode(value ? "open" : undefined);
  }

  function handleWeChatMPEnabledChange(value: boolean) {
    form.wechat_connect_mp_enabled = value;
    if (value) {
      form.wechat_connect_mobile_enabled = false;
    }
    syncWeChatConnectMode(value ? "mp" : undefined);
  }

  function handleWeChatMobileEnabledChange(value: boolean) {
    form.wechat_connect_mobile_enabled = value;
    if (value) {
      form.wechat_connect_mp_enabled = false;
    }
    syncWeChatConnectMode(value ? "mobile" : undefined);
  }

  async function setAndCopyWeChatRedirectUrl() {
    const url = wechatRedirectUrlSuggestion.value;
    if (!url) return;

    form.wechat_connect_redirect_url = url;
    await copyToClipboard(
      url,
      t("admin.settings.wechatConnect.redirectUrlSetAndCopied"),
    );
  }

  const oidcRedirectUrlSuggestion = computed(() => {
    return buildApiCallbackUrl("/auth/oauth/oidc/callback");
  });

  async function setAndCopyOIDCRedirectUrl() {
    const url = oidcRedirectUrlSuggestion.value;
    if (!url) return;

    form.oidc_connect_redirect_url = url;
    await copyToClipboard(url, t("admin.settings.oidc.redirectUrlSetAndCopied"));
  }

  // Custom menu item management
  function addMenuItem() {
    form.custom_menu_items.push({
      id: "",
      label: "",
      icon_svg: "",
      url: "",
      visibility: "user",
      sort_order: form.custom_menu_items.length,
    });
  }

  function removeMenuItem(index: number) {
    form.custom_menu_items.splice(index, 1);
    // Re-index sort_order
    form.custom_menu_items.forEach((item, i) => {
      item.sort_order = i;
    });
  }

  function moveMenuItem(index: number, direction: -1 | 1) {
    const targetIndex = index + direction;
    if (targetIndex < 0 || targetIndex >= form.custom_menu_items.length) return;
    const items = form.custom_menu_items;
    const temp = items[index];
    items[index] = items[targetIndex];
    items[targetIndex] = temp;
    // Re-index sort_order
    items.forEach((item, i) => {
      item.sort_order = i;
    });
  }

  // Custom endpoint management
  function normalizeEndpointThreshold(ep: { min_recharge?: number | null }) {
    const value = Number(ep.min_recharge);
    ep.min_recharge = Number.isFinite(value) && value > 0 ? value : 1000;
  }

  function addEndpoint() {
    form.custom_endpoints.push({
      name: "",
      endpoint: "",
      description: "",
      min_recharge: 1000,
    });
  }

  function removeEndpoint(index: number) {
    form.custom_endpoints.splice(index, 1);
  }

  function addLoginAgreementDocument() {
    form.login_agreement_documents.push({
      id: `custom-${Date.now().toString(36)}`,
      title: "",
      content_md: "",
    });
  }

  function fillBundledLoginAgreementDocuments() {
    const locale = isZhLocale.value ? "zh" : "en";
    const existing = new Map<string, LoginAgreementDocument>();
    for (const doc of form.login_agreement_documents) {
      const canonical =
        resolveLegalDocumentId(doc.id) ||
        normalizeLoginAgreementDocumentId(doc.id);
      if (canonical) {
        existing.set(canonical, doc);
      }
    }
    for (const bundled of bundledLegalDocuments(locale)) {
      const found = existing.get(bundled.id);
      if (found) {
        if (!found.title.trim()) {
          found.title = bundled.title;
        }
        found.content_md = bundled.content_md;
        continue;
      }
      form.login_agreement_documents.push({
        id: bundled.id,
        title: bundled.title,
        content_md: bundled.content_md,
      });
    }
  }

  function ensureBundledLoginAgreementDocuments(
    documents: LoginAgreementDocument[],
  ): LoginAgreementDocument[] {
    const locale = isZhLocale.value ? "zh" : "en";
    const next = documents.map((doc) => ({ ...doc }));
    const seen = new Set<string>();
    for (const doc of next) {
      const canonical =
        resolveLegalDocumentId(doc.id) ||
        normalizeLoginAgreementDocumentId(doc.id);
      if (!canonical) {
        continue;
      }
      seen.add(canonical);
      if (!doc.title.trim()) {
        const bundled = bundledLegalDocuments(locale).find((item) => item.id === canonical);
        if (bundled) {
          doc.title = bundled.title;
        }
      }
      if (!doc.content_md.trim()) {
        const bundled = bundledLegalDocuments(locale).find((item) => item.id === canonical);
        if (bundled) {
          doc.content_md = bundled.content_md;
        }
      }
    }
    for (const bundled of bundledLegalDocuments(locale)) {
      if (!seen.has(bundled.id)) {
        next.push({
          id: bundled.id,
          title: bundled.title,
          content_md: bundled.content_md,
        });
      }
    }
    return next;
  }

  function removeLoginAgreementDocument(index: number) {
    form.login_agreement_documents.splice(index, 1);
  }

  function normalizeLoginAgreementDocumentsForSave(): LoginAgreementDocument[] {
    return form.login_agreement_documents
      .map((doc, index) => ({
        id:
          normalizeLoginAgreementDocumentId(doc.id || doc.title) ||
          `doc-${index + 1}`,
        title: doc.title.trim(),
        content_md: doc.content_md.trim(),
      }))
      .filter((doc) => doc.title || doc.content_md);
  }

  function findDuplicateLoginAgreementDocumentId(
    documents: LoginAgreementDocument[],
  ): string | null {
    const seen = new Set<string>();
    for (const doc of documents) {
      if (seen.has(doc.id)) {
        return doc.id;
      }
      seen.add(doc.id);
    }
    return null;
  }

  function formatTablePageSizeOptions(options: number[]): string {
    return options.join(", ");
  }

  // ── codex_cli_only 黑/白名单结构化编辑（行 ↔ JSON）──
  interface CodexClientRow {
    originator: string;
    uaContains: string; // 逗号分隔，序列化时拆成 ua_contains 数组
    skipEngineFingerprint?: boolean; // 仅白名单：命中即跳过引擎指纹门
  }
  const codexBlacklistRows = ref<CodexClientRow[]>([]);
  const codexWhitelistRows = ref<CodexClientRow[]>([]);
  const codexFingerprintRows = ref<FingerprintSignalRow[]>([]);
  const codexFingerprintNoRequired = computed(
    () => !codexFingerprintRows.value.some((r) => r.required),
  );
  function addCodexFingerprintRow(): void {
    codexFingerprintRows.value.push({ type: "header_exact", match: "", required: false });
  }
  function removeCodexFingerprintRow(i: number): void {
    codexFingerprintRows.value.splice(i, 1);
  }

  function parseCodexEntriesToRows(raw: string): CodexClientRow[] {
    if (!raw || !raw.trim()) return [];
    try {
      const arr = JSON.parse(raw);
      if (!Array.isArray(arr)) return [];
      return arr.map((e) => ({
        originator: typeof e?.originator === "string" ? e.originator : "",
        uaContains: Array.isArray(e?.ua_contains)
          ? e.ua_contains
              .filter((x: unknown) => typeof x === "string")
              .join(", ")
          : "",
        skipEngineFingerprint: e?.skip_engine_fingerprint === true,
      }));
    } catch {
      return [];
    }
  }

  function serializeCodexRowsToJSON(rows: CodexClientRow[]): string {
    const entries = rows
      .map((r) => {
        const entry: {
          originator: string;
          ua_contains: string[];
          skip_engine_fingerprint?: boolean;
        } = {
          originator: r.originator.trim(),
          ua_contains: r.uaContains
            .split(",")
            .map((s) => s.trim())
            .filter((s) => s.length > 0),
        };
        if (r.skipEngineFingerprint) entry.skip_engine_fingerprint = true;
        return entry;
      })
      .filter((e) => e.originator !== "" || e.ua_contains.length > 0);
    return entries.length > 0 ? JSON.stringify(entries) : "";
  }

  function addCodexBlacklistRow(): void {
    codexBlacklistRows.value.push({ originator: "", uaContains: "" });
  }
  function removeCodexBlacklistRow(i: number): void {
    codexBlacklistRows.value.splice(i, 1);
  }
  function addCodexWhitelistRow(): void {
    codexWhitelistRows.value.push({
      originator: "",
      uaContains: "",
      skipEngineFingerprint: false,
    });
  }
  function removeCodexWhitelistRow(i: number): void {
    codexWhitelistRows.value.splice(i, 1);
  }

  const codexSyncedVersionLabel = computed(() => {
    const synced = form.openai_codex_client_version_synced?.trim();
    if (!synced) return "";
    return t("admin.settings.gatewayForwarding.openaiCodexVersionSyncedValue", {
      version: synced,
    });
  });

  function applySettingsToForm(rawSettings: SystemSettings) {
    const settings = JSON.parse(JSON.stringify(rawSettings)) as SystemSettings;
    loadedSettingsSnapshot.value = JSON.parse(JSON.stringify(settings)) as Record<string, unknown>;
    settings.payment_load_balance_strategy =
      settings.payment_load_balance_strategy || "round-robin";
    // Only assign non-null values from backend (null means unconfigured, keep defaults)
    for (const [key, value] of Object.entries(settings)) {
      if (value !== null && value !== undefined) {
        (form as Record<string, unknown>)[key] = value;
      }
    }
    form.custom_endpoints = (form.custom_endpoints || []).map((ep) => ({
      name: ep.name || "",
      endpoint: ep.endpoint || "",
      description: ep.description || "",
      min_recharge:
        typeof ep.min_recharge === "number" ? ep.min_recharge : 1000,
    }));
    syncCaptchaProviderSelection();
    if (!form.claude_oauth_system_prompt_blocks?.trim()) {
      form.claude_oauth_system_prompt_blocks =
        defaultClaudeOAuthSystemPromptBlocks;
    }
    claudeOAuthSystemPromptBlocks.value = parseClaudeOAuthSystemPromptBlocks(
      form.claude_oauth_system_prompt_blocks,
      form.claude_oauth_system_prompt,
    );
    syncClaudeOAuthSystemPromptBlocksFormField();
    codexBlacklistRows.value = parseCodexEntriesToRows(
      form.codex_cli_only_blacklist,
    );
    codexWhitelistRows.value = parseCodexEntriesToRows(
      form.codex_cli_only_whitelist,
    );
    codexFingerprintRows.value = form.codex_cli_only_engine_fingerprint_signals
      ? parseFingerprintSignalsToRows(form.codex_cli_only_engine_fingerprint_signals)
      : defaultFingerprintSignalRows();
    form.login_agreement_mode =
      settings.login_agreement_mode === "checkbox" ? "checkbox" : "modal";
    form.channel_monitor_hide_throughput = Boolean(
      settings.channel_monitor_hide_throughput
    );
    form.channel_monitor_hide_user_ranking = Boolean(
      settings.channel_monitor_hide_user_ranking
    );
    form.login_agreement_updated_at =
      settings.login_agreement_updated_at || "2026-03-31";
    form.login_agreement_documents = ensureBundledLoginAgreementDocuments(
      Array.isArray(settings.login_agreement_documents) &&
        settings.login_agreement_documents.length > 0
        ? settings.login_agreement_documents.map((doc) => ({
            id: doc.id || "",
            title: doc.title || "",
            content_md: doc.content_md || "",
          }))
        : defaultLoginAgreementDocuments(),
    );
    Object.assign(authSourceDefaults, buildAuthSourceDefaultsState(settings));
    form.default_platform_quotas = normalizePlatformQuotasMap(settings.default_platform_quotas);
    form.account_scheduling_thresholds = normalizeAccountSchedulingThresholdsMap(
      settings.account_scheduling_thresholds,
    );
    form.backend_mode_enabled = settings.backend_mode_enabled;
    form.payment_auto_refund_enabled =
      settings.payment_auto_refund_enabled === true;
    form.payment_auto_refund_max_amount =
      typeof settings.payment_auto_refund_max_amount === "number" &&
      Number.isFinite(settings.payment_auto_refund_max_amount) &&
      settings.payment_auto_refund_max_amount >= 0
        ? settings.payment_auto_refund_max_amount
        : 0;
    form.invoice_auto_approve_enabled =
      settings.invoice_auto_approve_enabled === true;
    form.invoice_auto_approve_max_amount_cny =
      typeof settings.invoice_auto_approve_max_amount_cny === "number" &&
      Number.isFinite(settings.invoice_auto_approve_max_amount_cny) &&
      settings.invoice_auto_approve_max_amount_cny >= 0
        ? settings.invoice_auto_approve_max_amount_cny
        : 0;
    form.zero_output_client_cancel_default_policy = normalizeZeroOutputEffectivePolicy(
      settings.zero_output_client_cancel_default_policy,
      "bill_after_accepted",
    );
    form.zero_output_cancel_guard_enabled =
      settings.zero_output_cancel_guard_enabled !== false;
    form.zero_output_cancel_guard_hourly_threshold =
      typeof settings.zero_output_cancel_guard_hourly_threshold === "number" &&
      Number.isFinite(settings.zero_output_cancel_guard_hourly_threshold) &&
      settings.zero_output_cancel_guard_hourly_threshold >= 1
        ? Math.trunc(settings.zero_output_cancel_guard_hourly_threshold)
        : 100;
    form.zero_output_cancel_guard_ratio_threshold =
      typeof settings.zero_output_cancel_guard_ratio_threshold === "number" &&
      Number.isFinite(settings.zero_output_cancel_guard_ratio_threshold)
        ? Math.min(1, Math.max(0, settings.zero_output_cancel_guard_ratio_threshold))
        : 0.6;
    form.max_output_tokens_cap_enabled =
      settings.max_output_tokens_cap_enabled !== false;
    form.affiliate_withdrawal_enabled = Boolean(settings.affiliate_withdrawal_enabled);
    form.affiliate_withdrawal_auto_approve = Boolean(settings.affiliate_withdrawal_auto_approve);
    form.affiliate_min_withdrawal_amount =
      typeof settings.affiliate_min_withdrawal_amount === "number" &&
      Number.isFinite(settings.affiliate_min_withdrawal_amount) &&
      settings.affiliate_min_withdrawal_amount >= 1
        ? Math.min(100000, settings.affiliate_min_withdrawal_amount)
        : 10;
    const rawPricingGuard = settings.billing_pricing_guard_settings;
    form.billing_pricing_guard_settings = {
      mode:
        rawPricingGuard?.mode === "allow_warn" || rawPricingGuard?.mode === "reject"
          ? rawPricingGuard.mode
          : "legacy",
      fallback_policy:
        rawPricingGuard?.fallback_policy === "strict" || rawPricingGuard?.fallback_policy === "mapping_chain"
          ? rawPricingGuard.fallback_policy
          : "default",
      free_models: Array.isArray(rawPricingGuard?.free_models)
        ? rawPricingGuard.free_models.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
        : [],
      group_overrides:
        rawPricingGuard?.group_overrides && typeof rawPricingGuard.group_overrides === "object"
          ? { ...rawPricingGuard.group_overrides }
          : {},
    };
    form.max_output_tokens_global_cap =
      typeof settings.max_output_tokens_global_cap === "number" &&
      Number.isFinite(settings.max_output_tokens_global_cap) &&
      settings.max_output_tokens_global_cap >= 1024
        ? Math.min(10000000, Math.trunc(settings.max_output_tokens_global_cap))
        : 1100000;
    form.default_subscriptions = normalizeDefaultSubscriptionSettings(
      settings.default_subscriptions,
    );
    registrationEmailSuffixWhitelistTags.value =
      normalizeRegistrationEmailSuffixDomains(
        settings.registration_email_suffix_whitelist,
      );
    form.registration_ip_limit_enabled =
      settings.registration_ip_limit_enabled === true;
    form.registration_ip_limit_count =
      typeof settings.registration_ip_limit_count === "number" &&
      Number.isFinite(settings.registration_ip_limit_count) &&
      settings.registration_ip_limit_count >= 1
        ? Math.min(1000, Math.trunc(settings.registration_ip_limit_count))
        : 3;
    form.registration_ip_limit_window_hours =
      typeof settings.registration_ip_limit_window_hours === "number" &&
      Number.isFinite(settings.registration_ip_limit_window_hours) &&
      settings.registration_ip_limit_window_hours >= 0
        ? Math.min(8760, Math.trunc(settings.registration_ip_limit_window_hours))
        : 24;
    form.forwarded_client_ip_headers = normalizeForwardedClientIpHeaders(
      settings.forwarded_client_ip_headers,
    );
    forwardedClientIpHeaderDraft.value = "";
    tablePageSizeOptionsInput.value = formatTablePageSizeOptions(
      Array.isArray(settings.table_page_size_options)
        ? settings.table_page_size_options
        : [10, 20, 50, 100],
    );
    loadedTablePageSizeOptionsInput.value = tablePageSizeOptionsInput.value;
    registrationEmailSuffixWhitelistDraft.value = "";
    form.smtp_password = "";
    smtpPasswordManuallyEdited.value = false;
    form.smtp_dispatch_strategy =
      settings.smtp_dispatch_strategy === "weighted_round_robin"
        ? "weighted_round_robin"
        : "failover";
    smtpRelayItems.value = mapSmtpRelaysToFormItems(settings.smtp_relays);
    smtpRelayStatuses.value = Array.isArray(settings.smtp_relay_statuses)
      ? settings.smtp_relay_statuses
      : [];
    if (!form.smtp_host.trim() && smtpRelayItems.value.length > 0) {
      const preferred =
        smtpRelayItems.value.find((r) => r.enabled) || smtpRelayItems.value[0];
      testEmailChannel.value = preferred.id;
    } else {
      testEmailChannel.value = "primary";
    }
    form.turnstile_secret_key = "";
    form.tencent_captcha_app_secret_key = "";
    form.tencent_captcha_cloud_secret_id = "";
    form.tencent_captcha_cloud_secret_key = "";
    form.aliyun_captcha_access_key_secret = "";
    form.linuxdo_connect_client_secret = "";
    form.dingtalk_connect_client_secret = "";
    form.github_oauth_client_secret = "";
    form.google_oauth_client_secret = "";
    form.wechat_connect_app_secret = "";
    form.wechat_connect_open_app_secret = "";
    form.wechat_connect_mp_app_secret = "";
    form.wechat_connect_mobile_app_secret = "";
    const wechatCapabilities = resolveWeChatConnectModeCapabilities(
      settings.wechat_connect_open_enabled,
      settings.wechat_connect_mp_enabled,
      settings.wechat_connect_mobile_enabled,
      settings.wechat_connect_mode,
    );
    form.wechat_connect_open_enabled = wechatCapabilities.openEnabled;
    form.wechat_connect_mp_enabled = wechatCapabilities.mpEnabled;
    form.wechat_connect_mobile_enabled = wechatCapabilities.mobileEnabled;
    form.wechat_connect_mode = deriveWeChatConnectStoredMode(
      wechatCapabilities.openEnabled,
      wechatCapabilities.mpEnabled,
      wechatCapabilities.mobileEnabled,
      settings.wechat_connect_mode,
    );
    const legacyWeChatAppID = String(settings.wechat_connect_app_id || "").trim();
    const legacyWeChatSecretConfigured = Boolean(
      settings.wechat_connect_app_secret_configured,
    );
    if (!form.wechat_connect_open_app_id && wechatCapabilities.openEnabled) {
      form.wechat_connect_open_app_id = legacyWeChatAppID;
    }
    if (!form.wechat_connect_mp_app_id && wechatCapabilities.mpEnabled) {
      form.wechat_connect_mp_app_id = legacyWeChatAppID;
    }
    if (!form.wechat_connect_mobile_app_id && wechatCapabilities.mobileEnabled) {
      form.wechat_connect_mobile_app_id = legacyWeChatAppID;
    }
    if (
      !form.wechat_connect_open_app_secret_configured &&
      wechatCapabilities.openEnabled
    ) {
      form.wechat_connect_open_app_secret_configured =
        legacyWeChatSecretConfigured;
    }
    if (
      !form.wechat_connect_mp_app_secret_configured &&
      wechatCapabilities.mpEnabled
    ) {
      form.wechat_connect_mp_app_secret_configured = legacyWeChatSecretConfigured;
    }
    if (
      !form.wechat_connect_mobile_app_secret_configured &&
      wechatCapabilities.mobileEnabled
    ) {
      form.wechat_connect_mobile_app_secret_configured =
        legacyWeChatSecretConfigured;
    }
    form.wechat_connect_scopes = defaultWeChatConnectScopesForMode(
      form.wechat_connect_mode,
    );
    form.oidc_connect_client_secret = "";
    form.invoice_api_key = "";
    form.invoice_clear_api_key = false;

    // Load OpenAI fast/flex policy rules from bulk settings.
    // 仅当 payload 真的包含该字段时填充并标记为已加载；否则保持表单空值，
    // 让 saveSettings 在未加载时跳过该字段，防止覆盖后端默认规则。
    if (
      settings.openai_fast_policy_settings &&
      Array.isArray(settings.openai_fast_policy_settings.rules)
    ) {
      openaiFastPolicyForm.rules =
        settings.openai_fast_policy_settings.rules.map((rule) => ({
          ...rule,
          user_ids: rule.user_ids ? [...rule.user_ids] : [],
          model_whitelist: rule.model_whitelist
            ? [...rule.model_whitelist]
            : [],
        }));
      openaiFastPolicyLoaded.value = true;
    }
  }

  function countUnsavedSettingsEdits(): number {
    if (!hasHydratedSettings.value || loadFailed.value) {
      return 0;
    }
    let count = 0;
    if (tablePageSizeOptionsInput.value !== loadedTablePageSizeOptionsInput.value) {
      count += 1;
    }
    if (registrationEmailSuffixWhitelistDraft.value.trim() !== "") {
      count += 1;
    }
    const currentPayload = buildSettingsPayload();
    const baselineSignatures = loadedFieldSignatures.value;
    for (const [key, value] of Object.entries(currentPayload)) {
      if (
        stableSettingsValue(value) !==
        (baselineSignatures[key] ?? "undefined")
      ) {
        count += 1;
      }
    }
    return count;
  }

  function syncLoadedSettingsBaseline(payload: UpdateSettingsRequest): void {
    const baseline = JSON.parse(JSON.stringify(payload)) as Record<string, unknown>;
    loadedSettingsPayload.value = baseline;
    const signatures = Object.create(null) as Record<string, string>;
    for (const [key, value] of Object.entries(baseline)) {
      signatures[key] = stableSettingsValue(value);
    }
    loadedFieldSignatures.value = signatures;
  }

  function hasUnsavedSettingsEdits(): boolean {
    return countUnsavedSettingsEdits() > 0;
  }

  const unsavedChangesCount = computed(() => countUnsavedSettingsEdits());
  const hasUnsavedChanges = computed(() => unsavedChangesCount.value > 0);

  function discardSettingsEdits(): void {
    if (Object.keys(loadedSettingsSnapshot.value).length > 0) {
      applySettingsToForm(loadedSettingsSnapshot.value as unknown as SystemSettings);
    }
    tablePageSizeOptionsInput.value = loadedTablePageSizeOptionsInput.value;
    registrationEmailSuffixWhitelistDraft.value = "";
    form.login_agreement_documents = normalizeLoginAgreementDocumentsForSave();
    syncLoadedSettingsBaseline(buildSettingsPayload());
  }

  async function loadSettings(silent = false) {
    const isSilent = silent === true && hasHydratedSettings.value;
    const cacheGen = getViewCacheGeneration();
    if (!isSilent) {
      loading.value = true;
    }
    loadFailed.value = false;
    try {
      const settings = await adminAPI.settings.getSettings();
      if (!isViewCacheGenerationCurrent(cacheGen)) return;
      setViewCache(
        SETTINGS_CACHE_KEY,
        JSON.parse(JSON.stringify(settings)) as SystemSettings,
        { generation: cacheGen },
      );
      if (isSilent && hasUnsavedSettingsEdits()) {
        await loadWebSearchConfig(cacheGen);
        return;
      }
      applySettingsToForm(settings);
      // Build the incremental baseline synchronously right after applying settings
      // (before awaiting loadWebSearchConfig), so edits made while loadWebSearchConfig
      // is pending are never absorbed into loadedSettingsPayload or dropped on save.
      form.login_agreement_documents = normalizeLoginAgreementDocumentsForSave();
      syncLoadedSettingsBaseline(buildSettingsPayload());
      hasHydratedSettings.value = true;

      // Load web search emulation config separately
      await loadWebSearchConfig(cacheGen);
    } catch (error: unknown) {
      if (!isViewCacheGenerationCurrent(cacheGen)) return;
      if (!isSilent) {
        loadFailed.value = true;
        appStore.showError(
          extractApiErrorMessage(error, t("admin.settings.failedToLoad")),
        );
      }
    } finally {
      if (!isSilent) {
        loading.value = false;
      }
    }
  }

  async function loadSubscriptionGroups() {
    try {
      const groups = await adminAPI.groups.getAll();
      subscriptionGroups.value = groups.filter(
        (group) =>
          group.subscription_type === "subscription" && group.status === "active",
      );
    } catch (_error: unknown) {
      subscriptionGroups.value = [];
    }
  }

  function findNextAvailableSubscriptionGroup(
    existingGroupIDs: number[],
  ): AdminGroup | undefined {
    const existing = new Set(existingGroupIDs);
    return subscriptionGroups.value.find((group) => !existing.has(group.id));
  }

  function addDefaultSubscription() {
    if (subscriptionGroups.value.length === 0) return;
    const candidate = findNextAvailableSubscriptionGroup(
      form.default_subscriptions.map((item) => item.group_id),
    );
    if (!candidate) return;
    form.default_subscriptions.push({
      group_id: candidate.id,
      validity_days: 30,
    });
  }

  function removeDefaultSubscription(index: number) {
    form.default_subscriptions.splice(index, 1);
  }

  function addAuthSourceDefaultSubscription(source: AuthSourceType) {
    if (subscriptionGroups.value.length === 0) return;
    const candidate = findNextAvailableSubscriptionGroup(
      authSourceDefaults[source].subscriptions.map((item) => item.group_id),
    );
    if (!candidate) return;
    authSourceDefaults[source].subscriptions.push({
      group_id: candidate.id,
      validity_days: 30,
    });
  }

  function removeAuthSourceDefaultSubscription(
    source: AuthSourceType,
    index: number,
  ) {
    authSourceDefaults[source].subscriptions.splice(index, 1);
  }

  function findDuplicateDefaultSubscription(
    subscriptions: DefaultSubscriptionSetting[],
  ): DefaultSubscriptionSetting | undefined {
    const seenGroupIDs = new Set<number>();

    return subscriptions.find((item) => {
      if (seenGroupIDs.has(item.group_id)) {
        return true;
      }
      seenGroupIDs.add(item.group_id);
      return false;
    });
  }

  function buildSettingsPayload(): UpdateSettingsRequest {
    const normalizedDefaultSubscriptions = normalizeDefaultSubscriptionSettings(form.default_subscriptions);
    const wechatStoredMode = deriveWeChatConnectStoredMode(form.wechat_connect_open_enabled, form.wechat_connect_mp_enabled, form.wechat_connect_mobile_enabled, form.wechat_connect_mode);
    const claudeOAuthSystemPromptBlocksJSON = serializeClaudeOAuthSystemPromptBlocksToJSON(claudeOAuthSystemPromptBlocks.value);
      const payload: UpdateSettingsRequest = {
        registration_enabled: form.registration_enabled,
        email_verify_enabled: form.email_verify_enabled,
        registration_email_suffix_whitelist:
          getEffectiveRegistrationEmailSuffixWhitelistTags().map((suffix) =>
            suffix.startsWith("*.") ? suffix : `@${suffix}`,
          ),
        registration_email_domain_quota_enabled:
          form.registration_email_domain_quota_enabled,
        registration_email_alias_block_enabled: form.registration_email_alias_block_enabled,
        registration_ip_limit_enabled: form.registration_ip_limit_enabled,
        registration_ip_limit_count:
          typeof form.registration_ip_limit_count === "number" &&
          Number.isFinite(form.registration_ip_limit_count)
            ? Math.min(1000, Math.max(1, Math.trunc(form.registration_ip_limit_count)))
            : 3,
        registration_ip_limit_window_hours:
          typeof form.registration_ip_limit_window_hours === "number" &&
          Number.isFinite(form.registration_ip_limit_window_hours)
            ? Math.min(8760, Math.max(0, Math.trunc(form.registration_ip_limit_window_hours)))
            : 24,
        promo_code_enabled: form.promo_code_enabled,
        invitation_code_enabled: form.invitation_code_enabled,
        password_reset_enabled: form.password_reset_enabled,
        totp_enabled: form.totp_enabled,
        passkey_enabled: form.passkey_enabled,
        session_binding_enabled: form.session_binding_enabled,
        step_up_enabled: form.step_up_enabled,
        login_shape_disguise_enabled: form.login_shape_disguise_enabled,
        // 清空数字框时 v-model.number 会得到空串，后端 int 字段解析空串会 400 拒绝整次保存；
        // 空/非法值回退默认 180（与后端 parseAuditLogRetentionDays("") 语义一致，0 仍表示永久保留）。
        audit_log_retention_days: Number.isFinite(form.audit_log_retention_days)
          ? form.audit_log_retention_days
          : 180,
        login_agreement_enabled: form.login_agreement_enabled,
        login_agreement_mode: form.login_agreement_mode,
        login_agreement_updated_at: form.login_agreement_updated_at,
        login_agreement_documents: form.login_agreement_documents,
        default_balance: form.default_balance,
        affiliate_rebate_rate: Math.min(
          100,
          Math.max(0, Number(form.affiliate_rebate_rate) || 0),
        ),
        affiliate_rebate_freeze_hours: Math.max(0, Math.min(720, Number(form.affiliate_rebate_freeze_hours) || 0)),
        affiliate_rebate_duration_days: Math.max(0, Math.min(3650, Math.floor(Number(form.affiliate_rebate_duration_days) || 0))),
        affiliate_rebate_per_invitee_cap: Math.max(0, Number(form.affiliate_rebate_per_invitee_cap) || 0),
        affiliate_admin_recharge_enabled: form.affiliate_admin_recharge_enabled,
        affiliate_withdrawal_enabled: Boolean(form.affiliate_withdrawal_enabled),
        affiliate_withdrawal_auto_approve: Boolean(form.affiliate_withdrawal_auto_approve),
        affiliate_min_withdrawal_amount: Math.min(
          100000,
          Math.max(1, Number(form.affiliate_min_withdrawal_amount) || 10),
        ),
        default_concurrency: form.default_concurrency,
        default_subscriptions: normalizedDefaultSubscriptions,
        force_email_on_third_party_signup: form.force_email_on_third_party_signup,
        default_user_rpm_limit: form.default_user_rpm_limit,
        ticket_min_balance:
          typeof form.ticket_min_balance === "number" &&
          Number.isFinite(form.ticket_min_balance)
            ? Math.min(100000, Math.max(0, form.ticket_min_balance))
            : 20,
        ticket_daily_limit:
          typeof form.ticket_daily_limit === "number" &&
          Number.isFinite(form.ticket_daily_limit)
            ? Math.min(100, Math.max(0, Math.trunc(form.ticket_daily_limit)))
            : 1,
        site_name: form.site_name,
        site_logo: form.site_logo,
        site_subtitle: form.site_subtitle,
        api_base_url: form.api_base_url,
        contact_info: form.contact_info,
        doc_url: form.doc_url,
        home_content: form.home_content,
        compact_home_enabled: form.compact_home_enabled,
        backend_mode_enabled: form.backend_mode_enabled,
        hide_ccs_import_button: form.hide_ccs_import_button,
        table_default_page_size: form.table_default_page_size,
        table_page_size_options: form.table_page_size_options,
        custom_menu_items: form.custom_menu_items,
        custom_endpoints: form.custom_endpoints.map((ep) => ({
          name: ep.name,
          endpoint: ep.endpoint,
          description: ep.description,
          min_recharge:
            typeof ep.min_recharge === "number" &&
            Number.isFinite(ep.min_recharge)
              ? ep.min_recharge
              : 1000,
        })),
        ticket_admin_email: form.ticket_admin_email,
        frontend_url: form.frontend_url,
        smtp_host: form.smtp_host,
        smtp_port: form.smtp_port,
        smtp_username: form.smtp_username,
        smtp_password: form.smtp_password || undefined,
        smtp_from_email: form.smtp_from_email,
        smtp_from_name: form.smtp_from_name,
        smtp_use_tls: form.smtp_use_tls,
        smtp_dispatch_strategy: form.smtp_dispatch_strategy,
        smtp_relays: serializeSmtpRelaysForSave(),
        turnstile_enabled: form.turnstile_enabled,
        turnstile_site_key: form.turnstile_site_key,
        turnstile_secret_key: form.turnstile_secret_key || undefined,
        tencent_captcha_enabled: form.tencent_captcha_enabled,
        tencent_captcha_app_id: form.tencent_captcha_app_id,
        tencent_captcha_app_secret_key:
          form.tencent_captcha_app_secret_key || undefined,
        tencent_captcha_cloud_secret_id:
          form.tencent_captcha_cloud_secret_id || undefined,
        tencent_captcha_cloud_secret_key:
          form.tencent_captcha_cloud_secret_key || undefined,
        tencent_captcha_region: form.tencent_captcha_region,
        aliyun_captcha_enabled: form.aliyun_captcha_enabled,
        aliyun_captcha_access_key_id: form.aliyun_captcha_access_key_id,
        aliyun_captcha_access_key_secret:
          form.aliyun_captcha_access_key_secret || undefined,
        aliyun_captcha_scene_id: form.aliyun_captcha_scene_id,
        aliyun_captcha_prefix: form.aliyun_captcha_prefix,
        aliyun_captcha_region: form.aliyun_captcha_region,
        api_key_acl_trust_forwarded_ip: form.api_key_acl_trust_forwarded_ip,
        forwarded_client_ip_headers: form.forwarded_client_ip_headers,
        linuxdo_connect_enabled: form.linuxdo_connect_enabled,
        linuxdo_connect_client_id: form.linuxdo_connect_client_id,
        linuxdo_connect_client_secret:
          form.linuxdo_connect_client_secret || undefined,
        linuxdo_connect_redirect_url: form.linuxdo_connect_redirect_url,
        dingtalk_connect_enabled: form.dingtalk_connect_enabled,
        dingtalk_connect_client_id: form.dingtalk_connect_client_id,
        dingtalk_connect_client_secret:
          form.dingtalk_connect_client_secret || undefined,
        dingtalk_connect_redirect_url: form.dingtalk_connect_redirect_url,
        dingtalk_connect_corp_restriction_policy:
          form.dingtalk_connect_corp_restriction_policy,
        dingtalk_connect_internal_corp_id: form.dingtalk_connect_internal_corp_id,
        dingtalk_connect_bypass_registration: form.dingtalk_connect_bypass_registration,
        dingtalk_connect_sync_corp_email: form.dingtalk_connect_sync_corp_email,
        dingtalk_connect_sync_display_name: form.dingtalk_connect_sync_display_name,
        dingtalk_connect_sync_dept: form.dingtalk_connect_sync_dept,
        dingtalk_connect_sync_corp_email_attr_key: form.dingtalk_connect_sync_corp_email_attr_key,
        dingtalk_connect_sync_display_name_attr_key: form.dingtalk_connect_sync_display_name_attr_key,
        dingtalk_connect_sync_dept_attr_key: form.dingtalk_connect_sync_dept_attr_key,
        dingtalk_connect_sync_corp_email_attr_name: form.dingtalk_connect_sync_corp_email_attr_name,
        dingtalk_connect_sync_display_name_attr_name: form.dingtalk_connect_sync_display_name_attr_name,
        dingtalk_connect_sync_dept_attr_name: form.dingtalk_connect_sync_dept_attr_name,
        wechat_connect_enabled: form.wechat_connect_enabled,
        wechat_connect_app_id:
          form.wechat_connect_open_app_id ||
          form.wechat_connect_mp_app_id ||
          form.wechat_connect_mobile_app_id ||
          form.wechat_connect_app_id,
        wechat_connect_app_secret: form.wechat_connect_app_secret || undefined,
        wechat_connect_open_app_id: form.wechat_connect_open_app_id,
        wechat_connect_open_app_secret:
          form.wechat_connect_open_app_secret || undefined,
        wechat_connect_mp_app_id: form.wechat_connect_mp_app_id,
        wechat_connect_mp_app_secret:
          form.wechat_connect_mp_app_secret || undefined,
        wechat_connect_mobile_app_id: form.wechat_connect_mobile_app_id,
        wechat_connect_mobile_app_secret:
          form.wechat_connect_mobile_app_secret || undefined,
        wechat_connect_open_enabled: form.wechat_connect_open_enabled,
        wechat_connect_mp_enabled: form.wechat_connect_mp_enabled,
        wechat_connect_mobile_enabled: form.wechat_connect_mobile_enabled,
        wechat_connect_mode: wechatStoredMode,
        wechat_connect_scopes:
          defaultWeChatConnectScopesForMode(wechatStoredMode),
        wechat_connect_redirect_url: form.wechat_connect_redirect_url,
        wechat_connect_frontend_redirect_url:
          form.wechat_connect_frontend_redirect_url,
        oidc_connect_enabled: form.oidc_connect_enabled,
        oidc_connect_provider_name: form.oidc_connect_provider_name,
        oidc_connect_client_id: form.oidc_connect_client_id,
        oidc_connect_client_secret: form.oidc_connect_client_secret || undefined,
        oidc_connect_issuer_url: form.oidc_connect_issuer_url,
        oidc_connect_discovery_url: form.oidc_connect_discovery_url,
        oidc_connect_authorize_url: form.oidc_connect_authorize_url,
        oidc_connect_token_url: form.oidc_connect_token_url,
        oidc_connect_userinfo_url: form.oidc_connect_userinfo_url,
        oidc_connect_jwks_url: form.oidc_connect_jwks_url,
        oidc_connect_scopes: form.oidc_connect_scopes,
        oidc_connect_redirect_url: form.oidc_connect_redirect_url,
        oidc_connect_frontend_redirect_url:
          form.oidc_connect_frontend_redirect_url,
        oidc_connect_token_auth_method: form.oidc_connect_token_auth_method,
        oidc_connect_use_pkce: form.oidc_connect_use_pkce,
        oidc_connect_validate_id_token: form.oidc_connect_validate_id_token,
        oidc_connect_allowed_signing_algs: form.oidc_connect_allowed_signing_algs,
        oidc_connect_clock_skew_seconds: form.oidc_connect_clock_skew_seconds,
        oidc_connect_require_email_verified:
          form.oidc_connect_require_email_verified,
        oidc_connect_userinfo_email_path: form.oidc_connect_userinfo_email_path,
        oidc_connect_userinfo_id_path: form.oidc_connect_userinfo_id_path,
        oidc_connect_userinfo_username_path:
          form.oidc_connect_userinfo_username_path,
        github_oauth_enabled: form.github_oauth_enabled,
        github_oauth_client_id: form.github_oauth_client_id,
        github_oauth_client_secret:
          form.github_oauth_client_secret || undefined,
        github_oauth_redirect_url: form.github_oauth_redirect_url,
        github_oauth_frontend_redirect_url:
          form.github_oauth_frontend_redirect_url,
        google_oauth_enabled: form.google_oauth_enabled,
        google_oauth_client_id: form.google_oauth_client_id,
        google_oauth_client_secret:
          form.google_oauth_client_secret || undefined,
        google_oauth_redirect_url: form.google_oauth_redirect_url,
        google_oauth_frontend_redirect_url:
          form.google_oauth_frontend_redirect_url,
        enable_model_fallback: form.enable_model_fallback,
        fallback_model_anthropic: form.fallback_model_anthropic,
        fallback_model_openai: form.fallback_model_openai,
        fallback_model_gemini: form.fallback_model_gemini,
        fallback_model_antigravity: form.fallback_model_antigravity,
        grok_default_text_model:
          form.grok_default_text_model.trim() || "grok-4.5",
        grok_cross_client_model_map_enabled:
          form.grok_cross_client_model_map_enabled,
        grok_default_base_url_mode: form.grok_default_base_url_mode,
        enable_identity_patch: form.enable_identity_patch,
        identity_patch_prompt: form.identity_patch_prompt,
        min_claude_code_version: form.min_claude_code_version,
        max_claude_code_version: form.max_claude_code_version,
        allow_ungrouped_key_scheduling: form.allow_ungrouped_key_scheduling,
        openai_ttft_mode:
          form.openai_ttft_mode === "visible" ? "visible" : "semantic",
        enable_fingerprint_unification: form.enable_fingerprint_unification,
        enable_metadata_passthrough: form.enable_metadata_passthrough,
        enable_cch_signing: form.enable_cch_signing,
        enable_claude_oauth_system_prompt_injection:
          form.enable_claude_oauth_system_prompt_injection,
        claude_oauth_system_prompt: form.claude_oauth_system_prompt?.trim()
          ? form.claude_oauth_system_prompt
          : "",
        claude_oauth_system_prompt_blocks: claudeOAuthSystemPromptBlocksJSON,
        enable_anthropic_cache_ttl_1h_injection:
          form.enable_anthropic_cache_ttl_1h_injection,
        billing_balance_preauthorization_enabled:
          form.billing_balance_preauthorization_enabled,
        billing_inflight_reservation_enabled:
          form.billing_inflight_reservation_enabled,
        billing_pricing_guard_settings: {
          mode: form.billing_pricing_guard_settings.mode,
          fallback_policy: form.billing_pricing_guard_settings.fallback_policy,
          free_models: [...form.billing_pricing_guard_settings.free_models],
          group_overrides: { ...form.billing_pricing_guard_settings.group_overrides },
        },
        zero_output_client_cancel_default_policy: normalizeZeroOutputEffectivePolicy(
          form.zero_output_client_cancel_default_policy,
          "bill_after_accepted",
        ),
        zero_output_cancel_guard_enabled: Boolean(
          form.zero_output_cancel_guard_enabled,
        ),
        zero_output_cancel_guard_hourly_threshold: Math.max(
          1,
          Math.trunc(Number(form.zero_output_cancel_guard_hourly_threshold) || 100),
        ),
        zero_output_cancel_guard_ratio_threshold: Math.min(
          1,
          Math.max(0.05, Number.isFinite(Number(form.zero_output_cancel_guard_ratio_threshold))
            ? Number(form.zero_output_cancel_guard_ratio_threshold)
            : 0.6),
        ),
        max_output_tokens_cap_enabled: Boolean(
          form.max_output_tokens_cap_enabled,
        ),
        max_output_tokens_global_cap: Math.min(
          10000000,
          Math.max(
            1024,
            Math.trunc(Number(form.max_output_tokens_global_cap) || 1100000),
          ),
        ),
        rewrite_message_cache_control: form.rewrite_message_cache_control,
        enable_client_dateline_normalization:
          form.enable_client_dateline_normalization,
        antigravity_user_agent_version:
          form.antigravity_user_agent_version?.trim() || "",
        openai_codex_user_agent:
          form.openai_codex_user_agent?.trim() || "",
        openai_codex_client_version:
          form.openai_codex_client_version?.trim() || "",
        openai_codex_version_auto_sync_enabled:
          form.openai_codex_version_auto_sync_enabled,
        openai_codex_ticket_enabled: form.openai_codex_ticket_enabled,
        openai_codex_ticket_harvest_proxy_url:
          form.openai_codex_ticket_harvest_proxy_url?.trim() || "",
        min_codex_version: form.min_codex_version?.trim() || "",
        max_codex_version: form.max_codex_version?.trim() || "",
        codex_cli_only_allow_app_server_clients:
          form.codex_cli_only_allow_app_server_clients,
        codex_cli_only_engine_fingerprint_signals: serializeFingerprintRowsToJSON(
          codexFingerprintRows.value,
        ),
        codex_cli_only_blacklist: serializeCodexRowsToJSON(
          codexBlacklistRows.value,
        ),
        codex_cli_only_whitelist: serializeCodexRowsToJSON(
          codexWhitelistRows.value,
        ),
        // Payment configuration
        payment_enabled: form.payment_enabled,
        payment_recharge_center_enabled: form.payment_recharge_center_enabled,
        risk_control_enabled: form.risk_control_enabled,
        cyber_session_block_enabled: form.cyber_session_block_enabled,
        cyber_session_block_ttl_seconds:
          Number(form.cyber_session_block_ttl_seconds) || 3600,
        payment_min_amount: Number(form.payment_min_amount) || 0,
        payment_max_amount: Number(form.payment_max_amount) || 0,
        payment_daily_limit: Number(form.payment_daily_limit) || 0,
        payment_max_pending_orders: Number(form.payment_max_pending_orders) || 0,
        payment_order_timeout_minutes:
          Number(form.payment_order_timeout_minutes) || 0,
        payment_balance_disabled: form.payment_balance_disabled,
        payment_balance_recharge_multiplier:
          Number(form.payment_balance_recharge_multiplier) || 1,
        payment_subscription_usd_to_cny_rate:
          Number(form.payment_subscription_usd_to_cny_rate) || 0,
        payment_recharge_fee_rate: Number(form.payment_recharge_fee_rate) || 0,
        payment_enabled_types: form.payment_enabled_types,
        payment_load_balance_strategy: form.payment_load_balance_strategy,
        payment_product_name_prefix: form.payment_product_name_prefix,
        payment_product_name_suffix: form.payment_product_name_suffix,
        payment_help_image_url: form.payment_help_image_url,
        payment_help_text: form.payment_help_text,
        payment_cancel_rate_limit_enabled: form.payment_cancel_rate_limit_enabled,
        payment_cancel_rate_limit_max:
          Number(form.payment_cancel_rate_limit_max) || 10,
        payment_cancel_rate_limit_window:
          Number(form.payment_cancel_rate_limit_window) || 1,
        payment_cancel_rate_limit_unit: form.payment_cancel_rate_limit_unit,
        payment_cancel_rate_limit_window_mode:
          form.payment_cancel_rate_limit_window_mode,
        payment_alipay_force_qrcode: form.payment_alipay_force_qrcode,
        payment_alipay_mobile_precreate_deep_link:
          form.payment_alipay_mobile_precreate_deep_link,
        payment_auto_refund_enabled: Boolean(form.payment_auto_refund_enabled),
        payment_auto_refund_max_amount:
          Number.isFinite(Number(form.payment_auto_refund_max_amount)) &&
          Number(form.payment_auto_refund_max_amount) >= 0
            ? Number(form.payment_auto_refund_max_amount)
            : 0,
        // Invoice integration configuration
        invoice_enabled: form.invoice_enabled,
        invoice_api_base_url: form.invoice_api_base_url.trim(),
        ...(form.invoice_api_key.trim()
          ? { invoice_api_key: form.invoice_api_key.trim() }
          : form.invoice_clear_api_key
            ? { invoice_clear_api_key: true }
            : {}),
        invoice_fee_surcharge_percent:
          Number(form.invoice_fee_surcharge_percent) || 0,
        invoice_cny_to_balance_rate:
          Number(form.invoice_cny_to_balance_rate) || 0,
        invoice_default_item: form.invoice_default_item.trim() || t("admin.settings.invoice.defaultItemDefault"),
        invoice_min_amount_cny: Math.max(
          0.01,
          Number(form.invoice_min_amount_cny) || 0.01,
        ),
        invoice_auto_approve_enabled: Boolean(form.invoice_auto_approve_enabled),
        invoice_auto_approve_max_amount_cny: Number.isFinite(
          Number(form.invoice_auto_approve_max_amount_cny),
        )
          ? Number(form.invoice_auto_approve_max_amount_cny)
          : -1,
        openai_low_upstream_rate_priority_enabled:
          form.openai_low_upstream_rate_priority_enabled,
        openai_oauth_scheduling_rate_multiplier:
          form.openai_oauth_scheduling_rate_multiplier,
        codex_quota_overdraft_enabled: form.codex_quota_overdraft_enabled,
        // Keep the subordinate preference when the master switch is temporarily
        // off; runtime still requires master=true before any injection occurs.
        codex_quota_overdraft_business_injection_enabled:
          form.codex_quota_overdraft_business_injection_enabled,
        openai_advanced_scheduler_enabled: form.openai_advanced_scheduler_enabled,
        openai_advanced_scheduler_sticky_weighted_enabled:
          form.openai_advanced_scheduler_sticky_weighted_enabled,
        openai_advanced_scheduler_subscription_priority_enabled:
          form.openai_advanced_scheduler_subscription_priority_enabled,
        openai_capability_auto_detect_enabled:
          form.openai_capability_auto_detect_enabled,
        openai_advanced_scheduler_lb_top_k:
          form.openai_advanced_scheduler_lb_top_k.trim(),
        openai_advanced_scheduler_weight_priority:
          form.openai_advanced_scheduler_weight_priority.trim(),
        openai_advanced_scheduler_weight_load:
          form.openai_advanced_scheduler_weight_load.trim(),
        openai_advanced_scheduler_weight_queue:
          form.openai_advanced_scheduler_weight_queue.trim(),
        openai_advanced_scheduler_weight_error_rate:
          form.openai_advanced_scheduler_weight_error_rate.trim(),
        openai_advanced_scheduler_weight_ttft:
          form.openai_advanced_scheduler_weight_ttft.trim(),
        openai_advanced_scheduler_weight_reset:
          form.openai_advanced_scheduler_weight_reset.trim(),
        openai_advanced_scheduler_weight_quota_headroom:
          form.openai_advanced_scheduler_weight_quota_headroom.trim(),
        openai_advanced_scheduler_weight_upstream_cost:
          form.openai_advanced_scheduler_weight_upstream_cost.trim(),
        openai_advanced_scheduler_weight_previous_response:
          form.openai_advanced_scheduler_weight_previous_response.trim(),
        openai_advanced_scheduler_weight_session_sticky:
          form.openai_advanced_scheduler_weight_session_sticky.trim(),
        // 余额、订阅到期与账号限额通知
        balance_low_notify_enabled: form.balance_low_notify_enabled,
        balance_low_notify_threshold: Math.max(0, Number(form.balance_low_notify_threshold) || 0),
        balance_low_notify_recharge_url:
          (form.balance_low_notify_recharge_url || "").trim() || currentOrigin,
        balance_low_notify_cooldown_minutes: Math.min(
          1440,
          Math.max(30, Math.round(Number(form.balance_low_notify_cooldown_minutes) || 30)),
        ),
        balance_low_notify_runway_enabled: form.balance_low_notify_runway_enabled !== false,
        balance_low_notify_runway_tiers:
          (form.balance_low_notify_runway_tiers || "").trim() || "60,30,20,10,5",
        subscription_expiry_notify_enabled:
          form.subscription_expiry_notify_enabled,
        account_quota_notify_enabled: form.account_quota_notify_enabled,
        account_quota_notify_emails: (
          form.account_quota_notify_emails || []
        ).filter((e) => e.email.trim() !== ""),
        // Channel Monitor feature switch
        channel_monitor_enabled: form.channel_monitor_enabled,
        channel_monitor_hide_throughput: Boolean(form.channel_monitor_hide_throughput),
        channel_monitor_hide_user_ranking: Boolean(form.channel_monitor_hide_user_ranking),
        // Available Channels feature switch
        available_channels_enabled: form.available_channels_enabled,
        // Model Plaza feature switches + description
        model_plaza_enabled: form.model_plaza_enabled,
        model_plaza_require_auth: form.model_plaza_require_auth,
        model_plaza_description: form.model_plaza_description,
        // Affiliate (邀请返利) feature switch
        affiliate_enabled: form.affiliate_enabled,
        teams_enabled: form.teams_enabled,
        subsite_enabled: form.subsite_enabled,
        ai_tools_enabled: form.ai_tools_enabled,
        personal_api_key_enabled: form.personal_api_key_enabled,
        api_key_create_verification_enabled: form.api_key_create_verification_enabled,
        bark_notify_enabled: form.bark_notify_enabled,
        feishu_notify_enabled: form.feishu_notify_enabled,
        wecom_notify_enabled: form.wecom_notify_enabled,
        allow_user_view_error_requests: form.allow_user_view_error_requests,
        usage_user_ranking_enabled: form.usage_user_ranking_enabled,
      };

      // 仅当 openai_fast_policy_settings 已成功从后端加载时才回写，
      // 否则省略整个字段，让后端保留既有规则（含默认值）。
      if (openaiFastPolicyLoaded.value) {
        payload.openai_fast_policy_settings = {
          rules: openaiFastPolicyForm.rules.map((rule) => {
            const whitelist = (rule.model_whitelist || [])
              .map((p) => p.trim())
              .filter((p) => p !== "");
            const hasWhitelist = whitelist.length > 0;
            return {
              service_tier: rule.service_tier,
              action: rule.action,
              scope: rule.scope,
              user_ids:
                rule.user_ids && rule.user_ids.length > 0
                  ? [...rule.user_ids]
                  : undefined,
              error_message:
                rule.action === "block" ? rule.error_message : undefined,
              model_whitelist: hasWhitelist ? whitelist : undefined,
              fallback_action: hasWhitelist
                ? rule.fallback_action || "pass"
                : undefined,
              fallback_error_message:
                hasWhitelist && rule.fallback_action === "block"
                  ? rule.fallback_error_message
                  : undefined,
            };
          }),
        };
      }

      payload.default_platform_quotas = sanitizePlatformQuotasMap(form.default_platform_quotas);
      payload.account_scheduling_thresholds = sanitizeAccountSchedulingThresholdsMap(
        form.account_scheduling_thresholds,
      );
      appendAuthSourceDefaultsToUpdateRequest(payload, authSourceDefaults);

    return payload;
  }

  async function saveSettings() {
    if (saving.value || loading.value || loadFailed.value) return;
    saving.value = true;
    try {
      const normalizedTableDefaultPageSize = parseTableDefaultPageSizeInput(form.table_default_page_size);
      if (normalizedTableDefaultPageSize === null) {
        appStore.showError(
          t("admin.settings.site.tableDefaultPageSizeRangeError", {
            min: tablePageSizeMin,
            max: tablePageSizeMax,
          }),
        );
        return;
      }

      const normalizedTablePageSizeOptions = parseTablePageSizeOptionsInput(
        tablePageSizeOptionsInput.value,
      );
      if (!normalizedTablePageSizeOptions) {
        appStore.showError(
          t("admin.settings.site.tablePageSizeOptionsFormatError", {
            min: tablePageSizeMin,
            max: tablePageSizeMax,
          }),
        );
        return;
      }

      form.table_default_page_size = normalizedTableDefaultPageSize;
      form.table_page_size_options = normalizedTablePageSizeOptions;

      const normalizedLoginAgreementDocuments =
        normalizeLoginAgreementDocumentsForSave();
      if (form.login_agreement_enabled && normalizedLoginAgreementDocuments.length === 0) {
        appStore.showError(
          localText(
            "启用登录条款确认时，至少需要保留一份文档。",
            "At least one document is required when login agreement is enabled.",
          ),
        );
        return;
      }
      const emptyTitleDocument = normalizedLoginAgreementDocuments.find(
        (doc) => !doc.title,
      );
      if (emptyTitleDocument) {
        appStore.showError(
          localText(
            "登录条款文档名称不能为空。",
            "Login agreement document title cannot be empty.",
          ),
        );
        return;
      }
      const duplicateLoginAgreementDocumentId =
        findDuplicateLoginAgreementDocumentId(normalizedLoginAgreementDocuments);
      if (duplicateLoginAgreementDocumentId) {
        appStore.showError(
          localText(
            `登录条款文档路由不能重复：/legal/${duplicateLoginAgreementDocumentId}`,
            `Login agreement document routes cannot be duplicated: /legal/${duplicateLoginAgreementDocumentId}`,
          ),
        );
        return;
      }
      form.login_agreement_mode =
        form.login_agreement_mode === "checkbox" ? "checkbox" : "modal";
      form.login_agreement_documents = normalizedLoginAgreementDocuments;
      form.forwarded_client_ip_headers = normalizeForwardedClientIpHeaders(
        form.forwarded_client_ip_headers,
      );

      const normalizedDefaultSubscriptions = normalizeDefaultSubscriptionSettings(
        form.default_subscriptions,
      );
      const duplicateDefaultSubscription = findDuplicateDefaultSubscription(
        normalizedDefaultSubscriptions,
      );
      if (duplicateDefaultSubscription) {
        appStore.showError(
          t("admin.settings.defaults.defaultSubscriptionsDuplicate", {
            groupId: duplicateDefaultSubscription.group_id,
          }),
        );
        return;
      }

      for (const authSource of authSourceDefaultsMeta.value) {
        authSourceDefaults[authSource.source].subscriptions =
          normalizeDefaultSubscriptionSettings(
            authSourceDefaults[authSource.source].subscriptions,
          );
        const duplicate = findDuplicateDefaultSubscription(
          authSourceDefaults[authSource.source].subscriptions,
        );
        if (duplicate) {
          appStore.showError(
            `${authSource.title}: ${t(
              "admin.settings.defaults.defaultSubscriptionsDuplicate",
              {
                groupId: duplicate.group_id,
              },
            )}`,
          );
          return;
        }
      }

      if (form.wechat_connect_mp_enabled && form.wechat_connect_mobile_enabled) {
        appStore.showError(
          localText(
            "公众号和移动应用不能同时启用。",
            "Official Account and Mobile App cannot be enabled at the same time.",
          ),
        );
        return;
      }
      // Validate URL fields — novalidate disables browser-native checks, so we validate here
      const isValidHttpUrl = (url: string): boolean => {
        if (!url) return true;
        try {
          const u = new URL(url);
          return u.protocol === "http:" || u.protocol === "https:";
        } catch {
          return false;
        }
      };
      // Optional URL fields: auto-clear invalid values so they don't cause backend 400 errors
      if (!isValidHttpUrl(form.frontend_url)) form.frontend_url = "";
      if (!isValidHttpUrl(form.doc_url)) form.doc_url = "";
      syncWeChatConnectMode();
      const claudeOAuthSystemPromptBlocksJSON =
        serializeClaudeOAuthSystemPromptBlocksToJSON(
          claudeOAuthSystemPromptBlocks.value,
        );
      form.claude_oauth_system_prompt_blocks =
        claudeOAuthSystemPromptBlocksJSON;

      if (form.registration_ip_limit_enabled) {
        const countVal: unknown = form.registration_ip_limit_count;
        const countEmpty =
          countVal === null ||
          countVal === undefined ||
          (typeof countVal === "string" && countVal.trim() === "");
        const rawCount = countEmpty ? Number.NaN : Number(countVal);
        if (!Number.isFinite(rawCount) || !Number.isInteger(rawCount) || rawCount < 1 || rawCount > 1000) {
          appStore.showError(t("admin.settings.registration.ipLimitCountRangeError"));
          return;
        }
        form.registration_ip_limit_count = rawCount;

        const windowVal: unknown = form.registration_ip_limit_window_hours;
        const windowEmpty =
          windowVal === null ||
          windowVal === undefined ||
          (typeof windowVal === "string" && windowVal.trim() === "");
        const rawWindowHours = windowEmpty ? Number.NaN : Number(windowVal);
        if (!Number.isFinite(rawWindowHours) || !Number.isInteger(rawWindowHours) || rawWindowHours < 0 || rawWindowHours > 8760) {
          appStore.showError(t("admin.settings.registration.ipLimitWindowRangeError"));
          return;
        }
        form.registration_ip_limit_window_hours = rawWindowHours;
      }
      // Auto-commit any uncommitted domain whitelist draft after IP-limit validation
      // so typing a domain and immediately clicking Save never silently drops it,
      // while invalid tokens remain in the input with an explicit validation error.
      if (!commitRegistrationEmailSuffixWhitelistDraft()) {
        appStore.showError(t("admin.settings.registration.emailSuffixWhitelistInvalidError"));
        return;
      }
      const rawAutoRefundMaxAmount: unknown = form.payment_auto_refund_max_amount;
      const autoRefundMaxAmountEmpty =
        rawAutoRefundMaxAmount === null ||
        rawAutoRefundMaxAmount === undefined ||
        (typeof rawAutoRefundMaxAmount === "string" && rawAutoRefundMaxAmount.trim() === "");
      const normalizedAutoRefundMaxAmount = autoRefundMaxAmountEmpty
        ? 0
        : Number(rawAutoRefundMaxAmount);
      if (
        !Number.isFinite(normalizedAutoRefundMaxAmount) ||
        normalizedAutoRefundMaxAmount < 0
      ) {
        appStore.showError(t("payment.errors.INVALID_AUTO_REFUND_MAX_AMOUNT"));
        return;
      }
      form.payment_auto_refund_max_amount = normalizedAutoRefundMaxAmount;
      const rawDefaultConcurrency: unknown = form.default_concurrency;
      const defaultConcurrencyEmpty =
        rawDefaultConcurrency === null ||
        rawDefaultConcurrency === undefined ||
        (typeof rawDefaultConcurrency === "string" && rawDefaultConcurrency.trim() === "");
      const parsedDefaultConcurrency = defaultConcurrencyEmpty
        ? Number.NaN
        : Number(rawDefaultConcurrency);
      if (
        !Number.isFinite(parsedDefaultConcurrency) ||
        !Number.isInteger(parsedDefaultConcurrency) ||
        parsedDefaultConcurrency < 0
      ) {
        appStore.showError(t("admin.settings.defaults.defaultConcurrencyInvalidError"));
        return;
      }
      form.default_concurrency = parsedDefaultConcurrency;
      const payload = buildSettingsPayload();
      const baselineSignatures = loadedFieldSignatures.value;

      const changedPayload = Object.fromEntries(
        Object.entries(payload).filter(([key, value]) =>
          stableSettingsValue(value) !== (baselineSignatures[key] ?? "undefined"),
        ),
      ) as UpdateSettingsRequest;
      const hasSettingsChanges = Object.keys(changedPayload).length > 0;
      // No-op: skip the PUT entirely and keep the previous baseline so the next
      // real edit still diffs against what the server last confirmed.
      const updated = hasSettingsChanges
        ? await settingsStepUp.run(() => adminAPI.settings.updateSettings(changedPayload))
        : (loadedSettingsSnapshot.value as unknown as SystemSettings);
      for (const [key, value] of Object.entries(updated)) {
        if (key === "openai_fast_policy_settings") continue;
        if (value !== null && value !== undefined) {
          (form as Record<string, unknown>)[key] = value;
        }
      }
      Object.assign(authSourceDefaults, buildAuthSourceDefaultsState(updated));
      form.default_platform_quotas = normalizePlatformQuotasMap(updated.default_platform_quotas);
      form.account_scheduling_thresholds = normalizeAccountSchedulingThresholdsMap(
        updated.account_scheduling_thresholds,
      );
      registrationEmailSuffixWhitelistTags.value =
        normalizeRegistrationEmailSuffixDomains(
          updated.registration_email_suffix_whitelist,
        );
      form.forwarded_client_ip_headers = normalizeForwardedClientIpHeaders(
        updated.forwarded_client_ip_headers,
      );
      forwardedClientIpHeaderDraft.value = "";
      tablePageSizeOptionsInput.value = formatTablePageSizeOptions(
        Array.isArray(updated.table_page_size_options)
          ? updated.table_page_size_options
          : [10, 20, 50, 100],
      );
      loadedTablePageSizeOptionsInput.value = tablePageSizeOptionsInput.value;
      registrationEmailSuffixWhitelistDraft.value = "";
      form.smtp_password = "";
      smtpPasswordManuallyEdited.value = false;
      form.smtp_dispatch_strategy =
        updated.smtp_dispatch_strategy === "weighted_round_robin"
          ? "weighted_round_robin"
          : "failover";
      if (Array.isArray(updated.smtp_relays)) {
        smtpRelayItems.value = mapSmtpRelaysToFormItems(updated.smtp_relays);
      }
      if (Array.isArray(updated.smtp_relay_statuses)) {
        smtpRelayStatuses.value = updated.smtp_relay_statuses;
      }
      form.turnstile_secret_key = "";
      form.aliyun_captcha_access_key_secret = "";
      form.linuxdo_connect_client_secret = "";
      form.dingtalk_connect_client_secret = "";
      form.github_oauth_client_secret = "";
      form.google_oauth_client_secret = "";
      form.wechat_connect_app_secret = "";
      form.wechat_connect_open_app_secret = "";
      form.wechat_connect_mp_app_secret = "";
      form.wechat_connect_mobile_app_secret = "";
      const updatedWechatCapabilities = resolveWeChatConnectModeCapabilities(
        updated.wechat_connect_open_enabled,
        updated.wechat_connect_mp_enabled,
        updated.wechat_connect_mobile_enabled,
        updated.wechat_connect_mode,
      );
      form.wechat_connect_open_enabled = updatedWechatCapabilities.openEnabled;
      form.wechat_connect_mp_enabled = updatedWechatCapabilities.mpEnabled;
      form.wechat_connect_mobile_enabled =
        updatedWechatCapabilities.mobileEnabled;
      form.wechat_connect_mode = deriveWeChatConnectStoredMode(
        updatedWechatCapabilities.openEnabled,
        updatedWechatCapabilities.mpEnabled,
        updatedWechatCapabilities.mobileEnabled,
        updated.wechat_connect_mode,
      );
      form.wechat_connect_scopes = defaultWeChatConnectScopesForMode(
        form.wechat_connect_mode,
      );
      form.oidc_connect_client_secret = "";
      form.invoice_api_key = "";
      form.invoice_clear_api_key = false;
      form.invoice_api_key_configured = Boolean(updated.invoice_api_key_configured);
      // Refresh OpenAI fast/flex policy from server response
      if (
        updated.openai_fast_policy_settings &&
        Array.isArray(updated.openai_fast_policy_settings.rules)
      ) {
        openaiFastPolicyForm.rules =
          updated.openai_fast_policy_settings.rules.map((rule) => ({
            ...rule,
            user_ids: rule.user_ids ? [...rule.user_ids] : [],
            model_whitelist: rule.model_whitelist
              ? [...rule.model_whitelist]
              : [],
          }));
        openaiFastPolicyLoaded.value = true;
      }
      // The baseline only moves once the response has been applied to the form, so a
      // failed save can be retried with the same diff instead of sending nothing.
      if (hasSettingsChanges) {
        loadedSettingsSnapshot.value = { ...loadedSettingsSnapshot.value, ...updated };
        syncLoadedSettingsBaseline(buildSettingsPayload());
        invalidateViewCache("admin:settings");
      }

      // Save web search emulation config separately (errors handled internally)
      const wsResult = await saveWebSearchConfig();
      if (hasSettingsChanges) {
        // Merge the returned values locally; avoid two extra full-page settings requests.
        // Only keys already cached as public are accepted, so no secret can leak in.
        const publicPatch: Record<string, unknown> = {};
        const cached = appStore.cachedPublicSettings;
        if (cached) {
          for (const key of Object.keys(cached)) {
            if (!Object.prototype.hasOwnProperty.call(updated, key)) continue;
            const value = (updated as unknown as Record<string, unknown>)[key];
            if (value !== undefined) publicPatch[key] = value;
          }
          if (Array.isArray(updated.custom_menu_items)) {
            publicPatch.custom_menu_items = updated.custom_menu_items.filter((item) => item.visibility === "user");
          }
        }
        appStore.patchPublicSettings(publicPatch);
        adminSettingsStore.patchFromSettings(updated);
      }
      if (hasSettingsChanges || wsResult === "saved") {
        appStore.showSuccess(t("admin.settings.settingsSaved"));
      }
    } catch (error: unknown) {
      // 用户取消 step-up 验证：静默返回，不弹错误
      if (isStepUpCancelled(error)) {
        return;
      }
      if (isStepUpBlocked(error)) {
        appStore.showError(
          stepUpBlockReason(error) === "STEP_UP_ADMIN_API_KEY_FORBIDDEN"
            ? t("stepUp.adminApiKeyForbidden")
            : t("stepUp.notEnabled"),
        );
        return;
      }
      // 开启 step-up 开关但本人未启用 2FA：给出可操作的专用提示
      if (
        (error as { reason?: string })?.reason === "STEP_UP_ENABLE_REQUIRES_TOTP"
      ) {
        appStore.showError(t("admin.settings.security.stepUpEnableRequiresTotp"));
        return;
      }
      if (
        (error as { reason?: string })?.reason === "INVALID_AUTO_REFUND_MAX_AMOUNT"
      ) {
        appStore.showError(t("payment.errors.INVALID_AUTO_REFUND_MAX_AMOUNT"));
        return;
      }
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.failedToSave")),
      );
    } finally {
      saving.value = false;
    }
  }

  async function testSmtpConnection() {
    testingSmtp.value = true;
    try {
      const smtpPasswordForTest = smtpPasswordManuallyEdited.value
        ? form.smtp_password
        : "";
      const result = await adminAPI.settings.testSmtpConnection({
        smtp_host: form.smtp_host,
        smtp_port: form.smtp_port,
        smtp_username: form.smtp_username,
        smtp_password: smtpPasswordForTest,
        smtp_use_tls: form.smtp_use_tls,
      });
      // API returns { message: "..." } on success, errors are thrown as exceptions
      appStore.showSuccess(
        result.message || t("admin.settings.smtpConnectionSuccess"),
      );
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.failedToTestSmtp")),
      );
    } finally {
      testingSmtp.value = false;
    }
  }

  async function sendTestEmail() {
    if (!testEmailAddress.value) {
      appStore.showError(t("admin.settings.testEmail.enterRecipientHint"));
      return;
    }

    sendingTestEmail.value = true;
    try {
      const selectedRelay =
        testEmailChannel.value !== "primary"
          ? smtpRelayItems.value.find((r) => r.id === testEmailChannel.value)
          : undefined;
      let result: { message: string };
      if (selectedRelay) {
        if (selectedRelay.provider === "cloudflare") {
          result = await adminAPI.settings.sendTestEmail({
            email: testEmailAddress.value,
            relay_id: selectedRelay.id,
            provider: "cloudflare",
            cloudflare_account_id: selectedRelay.account_id.trim(),
            smtp_password: selectedRelay.password_dirty
              ? selectedRelay.password
              : "",
            smtp_from_email: selectedRelay.from.trim(),
            smtp_from_name: selectedRelay.from_name.trim(),
          });
        } else {
          result = await adminAPI.settings.sendTestEmail({
            email: testEmailAddress.value,
            relay_id: selectedRelay.id,
            provider: "smtp",
            smtp_host: selectedRelay.host.trim(),
            smtp_port: selectedRelay.port || 587,
            smtp_username: selectedRelay.username.trim(),
            smtp_password: selectedRelay.password_dirty
              ? selectedRelay.password
              : "",
            smtp_from_email:
              selectedRelay.from.trim() || form.smtp_from_email.trim(),
            smtp_from_name:
              selectedRelay.from_name.trim() || form.smtp_from_name.trim(),
            smtp_use_tls: selectedRelay.use_tls,
          });
        }
      } else {
        const smtpPasswordForSend = smtpPasswordManuallyEdited.value
          ? form.smtp_password
          : "";
        result = await adminAPI.settings.sendTestEmail({
          email: testEmailAddress.value,
          smtp_host: form.smtp_host,
          smtp_port: form.smtp_port,
          smtp_username: form.smtp_username,
          smtp_password: smtpPasswordForSend,
          smtp_from_email: form.smtp_from_email,
          smtp_from_name: form.smtp_from_name,
          smtp_use_tls: form.smtp_use_tls,
        });
      }
      // API returns { message: "..." } on success, errors are thrown as exceptions
      appStore.showSuccess(result.message || t("admin.settings.testEmailSent"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.failedToSendTestEmail")),
      );
    } finally {
      sendingTestEmail.value = false;
    }
  }

  // Admin API Key 方法
  async function loadAdminApiKey() {
    adminApiKeyLoading.value = true;
    try {
      const status = await adminAPI.settings.getAdminApiKey();
      adminApiKeyExists.value = status.exists;
      adminApiKeyMasked.value = status.masked_key;
    } catch (_error: unknown) {
      // Silent fail - admin API key status is non-critical
    } finally {
      adminApiKeyLoading.value = false;
    }
  }

  async function deleteAdminApiKey() {
    if (!(await confirm(t("admin.settings.adminApiKey.deleteConfirm")))) return;
    adminApiKeyOperating.value = true;
    try {
      await settingsStepUp.run(() => adminAPI.settings.deleteAdminApiKey());
      invalidateViewCache("admin:settings");
      adminApiKeyExists.value = false;
      adminApiKeyMasked.value = "";
      newAdminApiKey.value = "";
      appStore.showSuccess(t("admin.settings.adminApiKey.keyDeleted"));
    } catch (error: unknown) {
      if (isStepUpCancelled(error)) return;
      appStore.showError(extractApiErrorMessage(error, t("common.error")));
    } finally {
      adminApiKeyOperating.value = false;
    }
  }

  function copyNewKey() {
    navigator.clipboard
      .writeText(newAdminApiKey.value)
      .then(() => {
        appStore.showSuccess(t("admin.settings.adminApiKey.keyCopied"));
      })
      .catch(() => {
        appStore.showError(t("common.copyFailed"));
      });
  }

  async function loadAPIKeyAccountCreateDefaults() {
    apiKeyAccountCreateDefaultsLoading.value = true;
    try {
      if (typeof adminAPI.accounts.getAPIKeyAccountCreateDefaults === "function") {
        const loaded = await adminAPI.accounts.getAPIKeyAccountCreateDefaults();
        Object.assign(apiKeyAccountCreateDefaultsForm, {
          ...defaultAPIKeyAccountCreateDefaults(),
          ...loaded,
        });
      }
    } catch (_error: unknown) {
      // Keep built-in defaults when optional setting fails to load.
    } finally {
      apiKeyAccountCreateDefaultsLoading.value = false;
    }
  }

  async function saveAPIKeyAccountCreateDefaults() {
    apiKeyAccountCreateDefaultsSaving.value = true;
    try {
      const payload = {
        ...apiKeyAccountCreateDefaultsForm,
        upstream_billing_rate_sync_enabled:
          apiKeyAccountCreateDefaultsForm.upstream_billing_probe_enabled &&
          apiKeyAccountCreateDefaultsForm.upstream_billing_rate_sync_enabled,
        upstream_balance_auto_pause_enabled:
          apiKeyAccountCreateDefaultsForm.upstream_balance_alert_enabled &&
          apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_enabled,
        upstream_balance_auto_pause_threshold: normalizeNullableFiniteNumber(
          apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_threshold,
        ),
        upstream_rate_guard_max_rate_multiplier: normalizeNullableFiniteNumber(
          apiKeyAccountCreateDefaultsForm.upstream_rate_guard_max_rate_multiplier,
        ),
      };
      const updated = await adminAPI.accounts.updateAPIKeyAccountCreateDefaults(payload);
      Object.assign(apiKeyAccountCreateDefaultsForm, {
        ...defaultAPIKeyAccountCreateDefaults(),
        ...updated,
      });
      appStore.showSuccess(t("admin.settings.apiKeyAccountCreateDefaults.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.apiKeyAccountCreateDefaults.saveFailed"),
        ),
      );
    } finally {
      apiKeyAccountCreateDefaultsSaving.value = false;
    }
  }

  async function loadUpstreamBillingProbeSettings() {
    upstreamBillingProbeLoading.value = true;
    try {
      const loaded = await adminAPI.accounts.getUpstreamBillingProbeSettings();
      Object.assign(upstreamBillingProbeForm, {
        ...loaded,
        balance_interval_minutes:
          loaded.balance_interval_minutes ?? loaded.interval_minutes ?? 30,
      });
    } catch (_error: unknown) {
      // Keep defaults when this optional setting cannot be loaded.
    } finally {
      upstreamBillingProbeLoading.value = false;
    }
  }

  async function saveUpstreamBillingProbeSettings() {
    upstreamBillingProbeSaving.value = true;
    try {
      const updated = await adminAPI.accounts.updateUpstreamBillingProbeSettings({
        ...upstreamBillingProbeForm,
      });
      Object.assign(upstreamBillingProbeForm, {
        ...updated,
        balance_interval_minutes:
          updated.balance_interval_minutes ?? updated.interval_minutes ?? 30,
      });
      appStore.showSuccess(t("admin.settings.upstreamBillingProbe.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.upstreamBillingProbe.saveFailed"),
        ),
      );
    } finally {
      upstreamBillingProbeSaving.value = false;
    }
  }

  async function applyUpstreamBillingProbeDefaultsToExisting() {
    if (upstreamBillingProbeApplying.value) return;
    if (!(await confirm(t("admin.settings.upstreamBillingProbe.applyToAllConfirm")))) return;
    upstreamBillingProbeApplying.value = true;
    try {
      const res = await adminAPI.accounts.applyUpstreamBillingProbeDefaults({
        reset_overrides: true,
      });
      appStore.showSuccess(
        t("admin.settings.upstreamBillingProbe.applyToAllSuccess", {
          count: res?.affected ?? 0,
        }),
      );
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.upstreamBillingProbe.applyToAllFailed"),
        ),
      );
    } finally {
      upstreamBillingProbeApplying.value = false;
    }
  }

  async function loadModelWhitelistAutoSyncSettings() {
    modelWhitelistAutoSyncLoading.value = true;
    try {
      if (typeof adminAPI.accounts.getModelWhitelistAutoSyncSettings === "function") {
        const loaded = await adminAPI.accounts.getModelWhitelistAutoSyncSettings();
        Object.assign(modelWhitelistAutoSyncForm, {
          enabled: loaded.enabled,
          default_enabled: loaded.default_enabled !== false,
          default_interval_hours: loaded.default_interval_hours,
        });
      }
    } catch (_error: unknown) {
      // Keep defaults when this optional setting cannot be loaded.
    } finally {
      modelWhitelistAutoSyncLoading.value = false;
    }
  }

  async function saveModelWhitelistAutoSyncSettings() {
    modelWhitelistAutoSyncSaving.value = true;
    try {
      const updated = await adminAPI.accounts.updateModelWhitelistAutoSyncSettings({
        ...modelWhitelistAutoSyncForm,
      });
      Object.assign(modelWhitelistAutoSyncForm, {
        enabled: updated.enabled,
        default_enabled: updated.default_enabled !== false,
        default_interval_hours: updated.default_interval_hours,
      });
      appStore.showSuccess(t("admin.settings.modelWhitelistAutoSync.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.modelWhitelistAutoSync.saveFailed"),
        ),
      );
    } finally {
      modelWhitelistAutoSyncSaving.value = false;
    }
  }

  async function applyModelWhitelistAutoSyncDefaultsToExisting() {
    if (modelWhitelistAutoSyncApplying.value) return;
    if (!(await confirm(t("admin.settings.modelWhitelistAutoSync.applyToAllConfirm")))) return;
    modelWhitelistAutoSyncApplying.value = true;
    try {
      const res = await adminAPI.accounts.applyModelWhitelistAutoSyncDefaults({
        reset_overrides: true,
      });
      appStore.showSuccess(
        t("admin.settings.modelWhitelistAutoSync.applyToAllSuccess", {
          count: res?.affected ?? 0,
        }),
      );
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.modelWhitelistAutoSync.applyToAllFailed"),
        ),
      );
    } finally {
      modelWhitelistAutoSyncApplying.value = false;
    }
  }

  async function loadOllamaCloudUsageSettings() {
    ollamaCloudUsageLoading.value = true;
    try {
      Object.assign(
        ollamaCloudUsageForm,
        await adminAPI.accounts.getOllamaCloudUsageSettings(),
      );
    } catch (_error: unknown) {
      // Keep the fail-safe disabled defaults when this optional setting cannot be loaded.
    } finally {
      ollamaCloudUsageLoading.value = false;
    }
  }

  async function saveOllamaCloudUsageSettings() {
    ollamaCloudUsageSaving.value = true;
    try {
      const updated = await adminAPI.accounts.updateOllamaCloudUsageSettings({
        ...ollamaCloudUsageForm,
      });
      Object.assign(ollamaCloudUsageForm, updated);
      appStore.showSuccess(t("admin.settings.ollamaCloudUsage.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.ollamaCloudUsage.saveFailed")),
      );
    } finally {
      ollamaCloudUsageSaving.value = false;
    }
  }

  // Overload Cooldown 方法
  async function loadOverloadCooldownSettings() {
    overloadCooldownLoading.value = true;
    try {
      const settings = await adminAPI.settings.getOverloadCooldownSettings();
      Object.assign(overloadCooldownForm, settings);
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      overloadCooldownLoading.value = false;
    }
  }

  async function saveOverloadCooldownSettings() {
    overloadCooldownSaving.value = true;
    try {
      const updated = await adminAPI.settings.updateOverloadCooldownSettings({
        enabled: overloadCooldownForm.enabled,
        cooldown_minutes: overloadCooldownForm.cooldown_minutes,
      });
      Object.assign(overloadCooldownForm, updated);
      appStore.showSuccess(t("admin.settings.overloadCooldown.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.overloadCooldown.saveFailed"),
        ),
      );
    } finally {
      overloadCooldownSaving.value = false;
    }
  }

  // Panel API Rate Limit 方法
  async function loadPanelRateLimitSettings() {
    panelRateLimitLoading.value = true;
    panelRateLimitLoadError.value = false;
    try {
      const settings = await adminAPI.settings.getPanelRateLimitSettings();
      Object.assign(panelRateLimitForm, settings);
      panelRateLimitLoaded.value = true;
    } catch (_error: unknown) {
      panelRateLimitLoadError.value = true;
    } finally {
      panelRateLimitLoading.value = false;
    }
  }

  async function savePanelRateLimitSettings() {
    if (!panelRateLimitLoaded.value || panelRateLimitLoading.value) return;
    panelRateLimitSaving.value = true;
    try {
      const updated = await adminAPI.settings.updatePanelRateLimitSettings({
        enabled: panelRateLimitForm.enabled,
        user_rpm: panelRateLimitForm.user_rpm,
        heavy_rpm: panelRateLimitForm.heavy_rpm,
        exempt_admin: panelRateLimitForm.exempt_admin,
        public_ip_rpm: panelRateLimitForm.public_ip_rpm,
      });
      Object.assign(panelRateLimitForm, updated);
      appStore.showSuccess(t("admin.settings.panelRateLimit.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.panelRateLimit.saveFailed"),
        ),
      );
    } finally {
      panelRateLimitSaving.value = false;
    }
  }

  // Admin 401/403 探测告警方法
  async function loadAdminAuthProbeSettings() {
    adminAuthProbeLoading.value = true;
    try {
      const settings = await adminAPI.settings.getAdminAuthProbeSettings();
      Object.assign(adminAuthProbeForm, settings);
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      adminAuthProbeLoading.value = false;
    }
  }

  async function saveAdminAuthProbeSettings() {
    adminAuthProbeSaving.value = true;
    try {
      const updated = await adminAPI.settings.updateAdminAuthProbeSettings({
        enabled: adminAuthProbeForm.enabled,
        threshold: adminAuthProbeForm.threshold,
        distinct_paths: adminAuthProbeForm.distinct_paths,
        window_minutes: adminAuthProbeForm.window_minutes,
        cooldown_minutes: adminAuthProbeForm.cooldown_minutes,
      });
      Object.assign(adminAuthProbeForm, updated);
      appStore.showSuccess(t("admin.settings.adminAuthProbe.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.adminAuthProbe.saveFailed"),
        ),
      );
    } finally {
      adminAuthProbeSaving.value = false;
    }
  }

  // Rate Limit Cooldown (429) 方法
  async function loadRateLimit429CooldownSettings() {
    rateLimit429CooldownLoading.value = true;
    try {
      const settings = await adminAPI.settings.getRateLimit429CooldownSettings();
      Object.assign(rateLimit429CooldownForm, settings);
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      rateLimit429CooldownLoading.value = false;
    }
  }

  async function saveRateLimit429CooldownSettings() {
    rateLimit429CooldownSaving.value = true;
    try {
      const updated = await adminAPI.settings.updateRateLimit429CooldownSettings({
        enabled: rateLimit429CooldownForm.enabled,
        cooldown_seconds: rateLimit429CooldownForm.cooldown_seconds,
      });
      Object.assign(rateLimit429CooldownForm, updated);
      appStore.showSuccess(t("admin.settings.rateLimit429Cooldown.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.rateLimit429Cooldown.saveFailed"),
        ),
      );
    } finally {
      rateLimit429CooldownSaving.value = false;
    }
  }

  // Stream Timeout 方法
  async function loadStreamTimeoutSettings() {
    streamTimeoutLoading.value = true;
    try {
      const settings = await adminAPI.settings.getStreamTimeoutSettings();
      Object.assign(streamTimeoutForm, settings);
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      streamTimeoutLoading.value = false;
    }
  }

  async function saveStreamTimeoutSettings() {
    streamTimeoutSaving.value = true;
    try {
      const updated = await adminAPI.settings.updateStreamTimeoutSettings({
        enabled: streamTimeoutForm.enabled,
        action: streamTimeoutForm.action,
        temp_unsched_minutes: streamTimeoutForm.temp_unsched_minutes,
        threshold_count: streamTimeoutForm.threshold_count,
        threshold_window_minutes: streamTimeoutForm.threshold_window_minutes,
      });
      Object.assign(streamTimeoutForm, updated);
      appStore.showSuccess(t("admin.settings.streamTimeout.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(
          error,
          t("admin.settings.streamTimeout.saveFailed"),
        ),
      );
    } finally {
      streamTimeoutSaving.value = false;
    }
  }

  // Rectifier 方法
  async function loadRectifierSettings() {
    rectifierLoading.value = true;
    try {
      const settings = await adminAPI.settings.getRectifierSettings();
      Object.assign(rectifierForm, settings);
      // 确保 patterns 是数组（旧数据可能为 null）
      if (!Array.isArray(rectifierForm.apikey_signature_patterns)) {
        rectifierForm.apikey_signature_patterns = [];
      }
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      rectifierLoading.value = false;
    }
  }

  async function saveRectifierSettings() {
    rectifierSaving.value = true;
    try {
      const updated = await adminAPI.settings.updateRectifierSettings({
        enabled: rectifierForm.enabled,
        thinking_signature_enabled: rectifierForm.thinking_signature_enabled,
        thinking_budget_enabled: rectifierForm.thinking_budget_enabled,
        apikey_signature_enabled: rectifierForm.apikey_signature_enabled,
        apikey_signature_patterns: rectifierForm.apikey_signature_patterns.filter(
          (p) => p.trim() !== "",
        ),
        anthropic_thinking_rewrite_enabled:
          rectifierForm.anthropic_thinking_rewrite_enabled,
      });
      Object.assign(rectifierForm, updated);
      if (!Array.isArray(rectifierForm.apikey_signature_patterns)) {
        rectifierForm.apikey_signature_patterns = [];
      }
      appStore.showSuccess(t("admin.settings.rectifier.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.rectifier.saveFailed")),
      );
    } finally {
      rectifierSaving.value = false;
    }
  }

  const betaPolicyActionOptions = computed(() => [
    { value: "pass", label: t("admin.settings.betaPolicy.actionPass") },
    { value: "filter", label: t("admin.settings.betaPolicy.actionFilter") },
    { value: "block", label: t("admin.settings.betaPolicy.actionBlock") },
  ]);

  const betaPolicyScopeOptions = computed(() => [
    { value: "all", label: t("admin.settings.betaPolicy.scopeAll") },
    { value: "oauth", label: t("admin.settings.betaPolicy.scopeOAuth") },
    { value: "apikey", label: t("admin.settings.betaPolicy.scopeAPIKey") },
    { value: "bedrock", label: t("admin.settings.betaPolicy.scopeBedrock") },
  ]);

  // Beta Policy 方法
  const betaDisplayNames: Record<string, string> = {
    "fast-mode-2026-02-01": "Fast Mode",
    "context-1m-2025-08-07": "Context 1M",
  };

  // 快捷预设：按 beta_token 定义预设方案
  const betaPresets: Record<
    string,
    Array<{
      label: string;
      description: string;
      action: "pass" | "filter" | "block";
      model_whitelist: string[];
      fallback_action: "pass" | "filter" | "block";
    }>
  > = {
    "context-1m-2025-08-07": [
      {
        label: t("admin.settings.betaPolicy.presetOpusOnly"),
        description: t("admin.settings.betaPolicy.presetOpusOnlyDesc"),
        action: "pass",
        model_whitelist: ["claude-opus-4-6"],
        fallback_action: "filter",
      },
    ],
  };

  // 常用模型模式（具体 ID + 通配符示例）
  const commonModelPatterns = [
    "claude-opus-4-6",
    "claude-sonnet-4-6",
    "claude-opus-*",
    "claude-sonnet-*",
  ];

  function getBetaDisplayName(token: string): string {
    return betaDisplayNames[token] || token;
  }

  function applyBetaPreset(
    rule: (typeof betaPolicyForm.rules)[number],
    preset: {
      action: "pass" | "filter" | "block";
      model_whitelist: string[];
      fallback_action: "pass" | "filter" | "block";
    },
  ) {
    rule.action = preset.action;
    rule.model_whitelist = [...preset.model_whitelist];
    rule.fallback_action = preset.fallback_action;
  }

  function addQuickPattern(
    rule: (typeof betaPolicyForm.rules)[number],
    pattern: string,
  ) {
    if (!rule.model_whitelist) rule.model_whitelist = [];
    if (!rule.model_whitelist.includes(pattern)) {
      rule.model_whitelist.push(pattern);
    }
  }

  async function loadBetaPolicySettings() {
    betaPolicyLoading.value = true;
    try {
      const settings = await adminAPI.settings.getBetaPolicySettings();
      betaPolicyForm.rules = settings.rules;
    } catch (_error: unknown) {
      // Silent fail - settings will use defaults
    } finally {
      betaPolicyLoading.value = false;
    }
  }

  // ==================== OpenAI Fast/Flex Policy ====================

  const openaiFastPolicyTierOptions = computed(() => [
    { value: "all", label: t("admin.settings.openaiFastPolicy.tierAll") },
    {
      value: "priority",
      label: t("admin.settings.openaiFastPolicy.tierPriority"),
    },
    {
      value: "ultrafast",
      label: t("admin.settings.openaiFastPolicy.tierUltrafast"),
    },
    { value: "flex", label: t("admin.settings.openaiFastPolicy.tierFlex") },
    { value: "missing", label: t("admin.settings.openaiFastPolicy.tierMissing") },
  ]);

  const openaiFastPolicyActionOptions = computed(() => [
    { value: "pass", label: t("admin.settings.openaiFastPolicy.actionPass") },
    { value: "filter", label: t("admin.settings.openaiFastPolicy.actionFilter") },
    {
      value: "force_priority",
      label: t("admin.settings.openaiFastPolicy.actionForcePriority"),
    },
    { value: "block", label: t("admin.settings.openaiFastPolicy.actionBlock") },
  ]);

  function openaiFastPolicyActionSummary(
    action: OpenAIFastPolicyRule["action"],
  ) {
    return t(`admin.settings.openaiFastPolicy.summaryAction.${action}`);
  }

  function hasOpenAIFastPolicyTargetModels(rule: OpenAIFastPolicyRule) {
    return Boolean(rule.model_whitelist?.some((pattern) => pattern.trim() !== ""));
  }

  const openaiFastPolicyScopeOptions = computed(() => [
    { value: "all", label: t("admin.settings.openaiFastPolicy.scopeAll") },
    { value: "oauth", label: t("admin.settings.openaiFastPolicy.scopeOAuth") },
    { value: "apikey", label: t("admin.settings.openaiFastPolicy.scopeAPIKey") },
    {
      value: "bedrock",
      label: t("admin.settings.openaiFastPolicy.scopeBedrock"),
    },
  ]);

  function addOpenAIFastPolicyRule() {
    openaiFastPolicyForm.rules.push({
      service_tier: "priority",
      action: "filter",
      scope: "all",
      user_ids: [],
      error_message: "",
      model_whitelist: [],
      fallback_action: "pass",
      fallback_error_message: "",
    });
  }

  function removeOpenAIFastPolicyRule(index: number) {
    openaiFastPolicyForm.rules.splice(index, 1);
  }

  function addOpenAIFastPolicyModelPattern(rule: OpenAIFastPolicyRule) {
    if (!rule.model_whitelist) rule.model_whitelist = [];
    rule.model_whitelist.push("");
  }

  function removeOpenAIFastPolicyModelPattern(
    rule: OpenAIFastPolicyRule,
    idx: number,
  ) {
    rule.model_whitelist?.splice(idx, 1);
  }

  async function saveBetaPolicySettings() {
    betaPolicySaving.value = true;
    try {
      // Clean up empty patterns before saving
      const cleanedRules = betaPolicyForm.rules.map((rule) => {
        const whitelist = rule.model_whitelist?.filter((p) => p.trim() !== "");
        const hasWhitelist = whitelist && whitelist.length > 0;
        return {
          beta_token: rule.beta_token,
          action: rule.action,
          scope: rule.scope,
          error_message: rule.error_message,
          model_whitelist: hasWhitelist ? whitelist : undefined,
          fallback_action: hasWhitelist
            ? rule.fallback_action || "pass"
            : undefined,
          fallback_error_message:
            hasWhitelist && rule.fallback_action === "block"
              ? rule.fallback_error_message
              : undefined,
        };
      });
      const updated = await adminAPI.settings.updateBetaPolicySettings({
        rules: cleanedRules,
      });
      betaPolicyForm.rules = updated.rules;
      appStore.showSuccess(t("admin.settings.betaPolicy.saved"));
    } catch (error: unknown) {
      appStore.showError(
        extractApiErrorMessage(error, t("admin.settings.betaPolicy.saveFailed")),
      );
    } finally {
      betaPolicySaving.value = false;
    }
  }

  // ==================== Provider Management ====================

  const allPaymentTypes = computed(() => [
    { value: "easypay", label: t("payment.methods.easypay") },
    { value: "alipay", label: t("payment.methods.alipay") },
    { value: "wxpay", label: t("payment.methods.wxpay") },
    { value: "stripe", label: t("payment.methods.stripe") },
    { value: "airwallex", label: t("payment.methods.airwallex") },
    { value: "epusdt", label: t("payment.methods.epusdt") },
  ]);

  function isPaymentTypeEnabled(type: string): boolean {
    return form.payment_enabled_types.includes(type);
  }

  const invoiceFormModel = computed<InvoiceSettingsFormModel>({
    get: () => ({
      invoice_enabled: Boolean(form.invoice_enabled),
      invoice_api_base_url: String(form.invoice_api_base_url || ""),
      invoice_api_key: String(form.invoice_api_key || ""),
      invoice_clear_api_key: Boolean(form.invoice_clear_api_key),
      invoice_fee_surcharge_percent: Number(form.invoice_fee_surcharge_percent ?? 1),
      invoice_cny_to_balance_rate: Number(form.invoice_cny_to_balance_rate ?? 0),
      invoice_default_item: String(form.invoice_default_item || t("admin.settings.invoice.defaultItemDefault")),
      invoice_min_amount_cny: Number(form.invoice_min_amount_cny ?? 0.01),
      invoice_auto_approve_enabled: Boolean(form.invoice_auto_approve_enabled),
      invoice_auto_approve_max_amount_cny: Number(
        form.invoice_auto_approve_max_amount_cny ?? 0,
      ),
    }),
    set: (next) => {
      form.invoice_enabled = next.invoice_enabled;
      form.invoice_api_base_url = next.invoice_api_base_url;
      form.invoice_api_key = next.invoice_api_key;
      form.invoice_clear_api_key = next.invoice_clear_api_key;
      form.invoice_fee_surcharge_percent = next.invoice_fee_surcharge_percent;
      form.invoice_cny_to_balance_rate = next.invoice_cny_to_balance_rate;
      form.invoice_default_item = next.invoice_default_item;
      form.invoice_min_amount_cny = next.invoice_min_amount_cny;
      form.invoice_auto_approve_enabled = next.invoice_auto_approve_enabled;
      form.invoice_auto_approve_max_amount_cny =
        next.invoice_auto_approve_max_amount_cny;
    },
  });

  function handleInvoiceWebhookSynced(url: string) {
    form.invoice_webhook_url = url;
    form.invoice_webhook_secret_configured = true;
  }

  const hasAnyPaymentTypeEnabled = computed(
    () => form.payment_enabled_types.length > 0,
  );

  function togglePaymentType(type: string) {
    if (form.payment_enabled_types.includes(type)) {
      form.payment_enabled_types = form.payment_enabled_types.filter(
        (t) => t !== type,
      );
      // Disable all provider instances matching this type
      disableProvidersByType(type);
    } else {
      form.payment_enabled_types = [...form.payment_enabled_types, type];
    }
  }

  async function disableProvidersByType(type: string) {
    const matching = providers.value.filter(
      (p) => p.provider_key === type && p.enabled,
    );
    if (matching.length === 0) return;
    try {
      // 批量停用共享同一次 step-up 授权：弹一次码，验证通过后整批重试。
      await settingsStepUp.run(async () => {
        for (const p of matching) {
          await adminAPI.payment.updateProvider(p.id, { enabled: false });
          p.enabled = false;
        }
      });
    } catch (err: unknown) {
      reportProviderActionError(err, t("common.error"));
    }
  }

  /**
   * 支付服务商写操作的统一失败处理。
   *
   * 服务商实例包含支付渠道密钥与生效范围，后端对创建/修改/删除/启停统一要求
   * step-up 二次验证（机器凭据直接 403）。这里集中处理取消/受限/不可用文案，
   * 避免每个按钮各写一套，也避免把后端英文原文直接 toast 给管理员。
   */
  function reportProviderActionError(
    error: unknown,
    fallback: string = t("common.error"),
  ): void {
    if (isStepUpCancelled(error)) {
      appStore.showInfo(t("stepUp.cancelled"));
      return;
    }
    if (isStepUpBlocked(error) || isStepUpUnavailable(error)) {
      const reason = stepUpBlockReason(error);
      appStore.showError(
        reason === "STEP_UP_ADMIN_API_KEY_FORBIDDEN"
          ? t("stepUp.adminApiKeyForbidden")
          : reason === "STEP_UP_UNAVAILABLE"
            ? t("stepUp.unavailable")
            : t("stepUp.notEnabled"),
      );
      return;
    }
    appStore.showError(
      extractI18nErrorMessage(error, t, "payment.errors", fallback),
    );
  }

  const providersLoading = ref(false);
  const providerSaving = ref(false);
  const providers = ref<ProviderInstance[]>([]);
  const showProviderDialog = ref(false);
  const showDeleteProviderDialog = ref(false);
  const editingProvider = ref<ProviderInstance | null>(null);
  const deletingProviderId = ref<number | null>(null);
  interface PaymentProviderDialogInstance {
    reset: (defaultKey: string) => void;
    loadProvider: (provider: ProviderInstance) => void;
  }
  const providerDialogRef = ref<PaymentProviderDialogInstance | null>(null);

  const providerKeyOptions = computed(() => [
    { value: "easypay", label: t("admin.settings.payment.providerEasypay") },
    { value: "alipay", label: t("admin.settings.payment.providerAlipay") },
    { value: "wxpay", label: t("admin.settings.payment.providerWxpay") },
    { value: "stripe", label: t("admin.settings.payment.providerStripe") },
    { value: "airwallex", label: t("admin.settings.payment.providerAirwallex") },
    { value: "epusdt", label: t("admin.settings.payment.providerEpusdt") },
  ]);

  const enabledProviderKeyOptions = computed(() => {
    const enabled = form.payment_enabled_types;
    return providerKeyOptions.value.filter((opt) => enabled.includes(opt.value));
  });

  const loadBalanceOptions = computed(() => [
    {
      value: "round-robin",
      label: t("admin.settings.payment.strategyRoundRobin"),
    },
    {
      value: "least-amount",
      label: t("admin.settings.payment.strategyLeastAmount"),
    },
  ]);

  const cancelRateLimitUnitOptions = computed(() => [
    {
      value: "minute",
      label: t("admin.settings.payment.cancelRateLimitUnitMinute"),
    },
    { value: "hour", label: t("admin.settings.payment.cancelRateLimitUnitHour") },
    { value: "day", label: t("admin.settings.payment.cancelRateLimitUnitDay") },
  ]);

  const cancelRateLimitModeOptions = computed(() => [
    {
      value: "rolling",
      label: t("admin.settings.payment.cancelRateLimitWindowModeRolling"),
    },
    {
      value: "fixed",
      label: t("admin.settings.payment.cancelRateLimitWindowModeFixed"),
    },
  ]);

  type ProviderEnablementCandidate = Pick<
    ProviderInstance,
    "id" | "provider_key" | "supported_types" | "enabled" | "name"
  >;

  function getProviderVisibleMethods(
    provider: ProviderEnablementCandidate,
  ): Array<"alipay" | "wxpay"> {
    if (!provider.enabled) {
      return [];
    }

    const supportedTypes = Array.isArray(provider.supported_types)
      ? provider.supported_types
      : [];
    const methods = new Set<"alipay" | "wxpay">();
    const addMethod = (type: string) => {
      const method = normalizeVisibleMethod(type);
      if (method === "alipay" || method === "wxpay") {
        methods.add(method);
      }
    };

    if (provider.provider_key === "alipay") {
      if (supportedTypes.length === 0) {
        methods.add("alipay");
      } else {
        supportedTypes.forEach((type) => {
          if (normalizeVisibleMethod(type) === "alipay") {
            methods.add("alipay");
          }
        });
      }
    } else if (provider.provider_key === "wxpay") {
      if (supportedTypes.length === 0) {
        methods.add("wxpay");
      } else {
        supportedTypes.forEach((type) => {
          if (normalizeVisibleMethod(type) === "wxpay") {
            methods.add("wxpay");
          }
        });
      }
    } else if (provider.provider_key === "easypay") {
      supportedTypes.forEach(addMethod);
    }

    return Array.from(methods);
  }

  function findProviderEnablementConflict(
    candidate: ProviderEnablementCandidate,
  ): { method: "alipay" | "wxpay"; conflicting: ProviderInstance } | null {
    const claimedMethods = getProviderVisibleMethods(candidate);
    if (claimedMethods.length === 0) {
      return null;
    }

    for (const other of providers.value) {
      if (other.id === candidate.id || !other.enabled) {
        continue;
      }

      const otherMethods = getProviderVisibleMethods(other);
      const matchedMethod = claimedMethods.find((method) =>
        otherMethods.includes(method),
      );
      if (matchedMethod) {
        return {
          method: matchedMethod,
          conflicting: other,
        };
      }
    }

    return null;
  }

  function showProviderEnablementConflict(
    conflict: { method: "alipay" | "wxpay"; conflicting: ProviderInstance },
  ) {
    appStore.showError(
      t("admin.settings.payment.enableConflict", {
        method: t(`payment.methods.${conflict.method}`),
        provider: conflict.conflicting.name,
      }),
    );
  }

  async function loadProviders() {
    providersLoading.value = true;
    try {
      const res = await adminAPI.payment.getProviders();
      // Normalize supported_types: backend returns null when the list is empty
      // (Go nil slice → JSON null). Without this, ProviderCard's isSelected()
      // throws TypeError on null.includes(), causing the card to vanish.
      providers.value = (res.data || []).map((p) => ({
        ...p,
        supported_types: Array.isArray(p.supported_types)
          ? p.supported_types
          : [],
      }));
    } catch (err: unknown) {
      appStore.showError(extractI18nErrorMessage(err, t, "payment.errors", t("common.error")));
    } finally {
      providersLoading.value = false;
    }
  }

  function openCreateProvider() {
    editingProvider.value = null;
    providerDialogRef.value?.reset?.(
      enabledProviderKeyOptions.value[0]?.value || "easypay",
    );
    showProviderDialog.value = true;
  }

  function openEditProvider(provider: ProviderInstance) {
    editingProvider.value = provider;
    providerDialogRef.value?.loadProvider?.(provider);
    showProviderDialog.value = true;
  }

  async function handleSaveProvider(payload: Partial<ProviderInstance>) {
    providerSaving.value = true;
    try {
      const candidate: ProviderEnablementCandidate = {
        id: editingProvider.value?.id ?? 0,
        provider_key:
          payload.provider_key ?? editingProvider.value?.provider_key ?? "",
        supported_types:
          payload.supported_types ?? editingProvider.value?.supported_types ?? [],
        enabled: payload.enabled ?? editingProvider.value?.enabled ?? false,
        name: payload.name ?? editingProvider.value?.name ?? "",
      };
      const conflict = findProviderEnablementConflict(candidate);
      if (conflict) {
        showProviderEnablementConflict(conflict);
        return;
      }

      if (editingProvider.value) {
        await settingsStepUp.run(() =>
          adminAPI.payment.updateProvider(editingProvider.value!.id, payload),
        );
      } else {
        await settingsStepUp.run(() => adminAPI.payment.createProvider(payload));
      }
      showProviderDialog.value = false;
      // Reload full list (API returns decrypted/formatted data with correct sort order)
      await loadProviders();
      // Auto-save settings so provider changes take effect immediately
      await saveSettings();
    } catch (err: unknown) {
      reportProviderActionError(err);
    } finally {
      providerSaving.value = false;
    }
  }

  async function handleToggleField(
    provider: ProviderInstance,
    field: "enabled" | "refund_enabled" | "allow_user_refund",
  ) {
    let newValue: boolean;
    if (field === "enabled") newValue = !provider.enabled;
    else if (field === "refund_enabled") newValue = !provider.refund_enabled;
    else newValue = !provider.allow_user_refund;

    if (field === "enabled" && newValue) {
      const conflict = findProviderEnablementConflict({
        id: provider.id,
        provider_key: provider.provider_key,
        supported_types: provider.supported_types,
        enabled: true,
        name: provider.name,
      });
      if (conflict) {
        showProviderEnablementConflict(conflict);
        return;
      }
    }

    const payload: Record<string, boolean> = { [field]: newValue };
    // Cascade: turning off refund_enabled also turns off allow_user_refund
    if (field === "refund_enabled" && !newValue) {
      payload.allow_user_refund = false;
    }
    try {
      await settingsStepUp.run(() =>
        adminAPI.payment.updateProvider(provider.id, payload),
      );
      await loadProviders();
    } catch (err: unknown) {
      reportProviderActionError(err);
    }
  }

  async function handleToggleType(provider: ProviderInstance, type: string) {
    const currentTypes = Array.isArray(provider.supported_types)
      ? provider.supported_types
      : [];
    const updated = currentTypes.includes(type)
      ? currentTypes.filter((t) => t !== type)
      : [...currentTypes, type];
    const conflict = findProviderEnablementConflict({
      id: provider.id,
      provider_key: provider.provider_key,
      supported_types: updated,
      enabled: provider.enabled,
      name: provider.name,
    });
    if (conflict) {
      showProviderEnablementConflict(conflict);
      return;
    }
    try {
      await settingsStepUp.run(() =>
        adminAPI.payment.updateProvider(provider.id, {
          supported_types: updated,
        } as any),
      );
      await loadProviders();
    } catch (err: unknown) {
      reportProviderActionError(err);
    }
  }

  function confirmDeleteProvider(provider: ProviderInstance) {
    deletingProviderId.value = provider.id;
    showDeleteProviderDialog.value = true;
  }

  async function handleReorderProviders(
    updates: { id: number; sort_order: number }[],
  ) {
    try {
      // 同一批排序共享一次 step-up 授权：并发 403 合并成一个 TOTP 弹窗，
      // 验证通过后整批重试一次。
      await settingsStepUp.run(() =>
        Promise.all(
          updates.map((u) =>
            adminAPI.payment.updateProvider(u.id, {
              sort_order: u.sort_order,
            } as Partial<ProviderInstance>),
          ),
        ),
      );
      await loadProviders();
    } catch (err: unknown) {
      reportProviderActionError(err);
      loadProviders();
    }
  }

  async function handleDeleteProvider() {
    if (!deletingProviderId.value) return;
    try {
      await settingsStepUp.run(() =>
        adminAPI.payment.deleteProvider(deletingProviderId.value!),
      );
      appStore.showSuccess(t("common.deleted"));
      showDeleteProviderDialog.value = false;
      loadProviders();
    } catch (err: unknown) {
      reportProviderActionError(err);
    }
  }

  const cachedInitialSettings = getViewCache<SystemSettings>(SETTINGS_CACHE_KEY);
  if (cachedInitialSettings) {
    applySettingsToForm(cachedInitialSettings);
    form.login_agreement_documents = normalizeLoginAgreementDocumentsForSave();
    syncLoadedSettingsBaseline(buildSettingsPayload());
    hasHydratedSettings.value = true;
    loading.value = false;
  }

  onMounted(() => {
    loadSettings(hasHydratedSettings.value);
    if (hasHydratedSettings.value && form.affiliate_enabled) {
      void loadAffiliateUsers();
    }
    loadSubscriptionGroups();
    loadAdminApiKey();
    loadAPIKeyAccountCreateDefaults();
    loadUpstreamBillingProbeSettings();
    loadModelWhitelistAutoSyncSettings();
    loadOllamaCloudUsageSettings();
    loadOverloadCooldownSettings();
    loadRateLimit429CooldownSettings();
    loadPanelRateLimitSettings();
    loadAdminAuthProbeSettings();
    loadStreamTimeoutSettings();
    loadRectifierSettings();
    loadBetaPolicySettings();
    loadProviders();
  });

  // =========================
  // Affiliate (邀请返利) 专属用户管理
  // =========================

  interface AffiliateState {
    loading: boolean;
    entries: AffiliateAdminEntry[];
    total: number;
    page: number;
    pageSize: number;
    search: string;
    selected: number[];
    searchTimer: number | null;
  }

  const affiliateState = reactive<AffiliateState>({
    loading: false,
    entries: [],
    total: 0,
    page: 1,
    pageSize: 20,
    search: "",
    selected: [],
    searchTimer: null,
  });

  // `rate` is typed as string|number because a number UInput makes Vue's
  // v-model auto-cast the bound value to a Number on every keystroke. We keep
  // both shapes and normalize at read time.
  interface AffiliateModalState {
    open: boolean;
    mode: "add" | "edit";
    saving: boolean;
    userQuery: string;
    userResults: AffiliateSimpleUser[];
    selectedUser: AffiliateSimpleUser | null;
    editingEntry: AffiliateAdminEntry | null;
    code: string;
    rate: string | number;
    searchTimer: number | null;
    // 额外邀请码（默认码之外的）
    codes: AdminUserAffiliateCode[];
    codesQuota: AdminUserAffiliateCodeQuota;
    defaultInviteCount: number;
    defaultRebateAmount: number;
    codesLoading: boolean;
    codesSaving: boolean;
    newCode: string;
  }

  const affiliateModal = reactive<AffiliateModalState>({
    open: false,
    mode: "add",
    saving: false,
    userQuery: "",
    userResults: [],
    selectedUser: null,
    editingEntry: null,
    code: "",
    rate: "",
    searchTimer: null,
    codes: [],
    codesQuota: { max: 9, used: 0, limit: 9 },
    defaultInviteCount: 0,
    defaultRebateAmount: 0,
    codesLoading: false,
    codesSaving: false,
    newCode: "",
  });

  const affiliateBatchModal = reactive<{
    open: boolean;
    saving: boolean;
    rate: string | number;
  }>({
    open: false,
    saving: false,
    rate: "",
  });

  // affiliateConfirmDialog drives the project-standard <ConfirmDialog>. We can't
  // `await` the user's response from the dialog component, so the confirm action
  // runs from the @confirm callback once the user clicks the dialog's confirm
  // button.
  const affiliateConfirmDialog = reactive<{
    show: boolean;
    title: string;
    message: string;
    confirmText: string;
    pending: (() => Promise<unknown>) | null;
  }>({
    show: false,
    title: "",
    message: "",
    confirmText: "",
    pending: null,
  });

  function openAffiliateConfirm(
    title: string,
    message: string,
    confirmText: string,
    fn: () => Promise<unknown>,
  ) {
    affiliateConfirmDialog.title = title;
    affiliateConfirmDialog.message = message;
    affiliateConfirmDialog.confirmText = confirmText;
    affiliateConfirmDialog.pending = fn;
    affiliateConfirmDialog.show = true;
  }

  async function handleAffiliateConfirm() {
    const fn = affiliateConfirmDialog.pending;
    affiliateConfirmDialog.show = false;
    affiliateConfirmDialog.pending = null;
    if (!fn) return;
    try {
      await fn();
      appStore.showSuccess(t("common.saved"));
      await loadAffiliateUsers();
    } catch (err) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    }
  }

  function cancelAffiliateConfirm() {
    affiliateConfirmDialog.show = false;
    affiliateConfirmDialog.pending = null;
  }

  // debounceTimer wires a single timer slot to a callback with a delay,
  // canceling any pending invocation. Used for type-as-you-go search inputs.
  function debounceTimer(slot: { searchTimer: number | null }, delayMs: number, run: () => void) {
    if (slot.searchTimer != null) window.clearTimeout(slot.searchTimer);
    slot.searchTimer = window.setTimeout(run, delayMs);
  }

  // parseRebateRate validates 0-100 numeric input. Returns the parsed number on
  // success, null when the field is empty (caller decides empty semantics), or
  // undefined on invalid input (after surfacing a toast).
  //
  // Accepts unknown because a number UInput makes Vue's v-model coerce
  // the value to Number on each keystroke (e.g. typing "30" lands a `30: number`
  // in state, not a `"30": string`). String("") and (30).trim() would crash, so
  // we normalize here instead of forcing every caller to remember.
  function parseRebateRate(raw: unknown): number | null | undefined {
    const s = String(raw ?? "").trim();
    if (s === "") return null;
    const parsed = Number(s);
    if (Number.isNaN(parsed) || parsed < 0 || parsed > 100) {
      appStore.showError(t("admin.settings.features.affiliate.modal.errorBadRate"));
      return undefined;
    }
    return parsed;
  }

  async function loadAffiliateUsers() {
    affiliateState.loading = true;
    try {
      const res = await affiliatesAPI.listUsers({
        page: affiliateState.page,
        page_size: affiliateState.pageSize,
        search: affiliateState.search,
      });
      affiliateState.entries = res.items ?? [];
      affiliateState.total = res.total ?? 0;
      if (res.page > 0) affiliateState.page = res.page;
      if (res.page_size > 0) affiliateState.pageSize = res.page_size;
      // Drop selections that are no longer visible.
      const visibleIds = new Set(affiliateState.entries.map((e) => e.user_id));
      affiliateState.selected = affiliateState.selected.filter((id) => visibleIds.has(id));
    } catch (err) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    } finally {
      affiliateState.loading = false;
    }
  }

  function onAffiliateSearchInput() {
    debounceTimer(affiliateState, 300, () => {
      affiliateState.page = 1;
      loadAffiliateUsers();
    });
  }

  function changeAffiliatePage(page: number) {
    if (page < 1) return;
    affiliateState.page = page;
    loadAffiliateUsers();
  }

  const affiliateTableColumns = computed<TableColumn<AffiliateAdminEntry>[]>(() => [
    { id: "select" },
    { accessorKey: "email", header: t("admin.settings.features.affiliate.customUsers.col.email") },
    { accessorKey: "username", header: t("admin.settings.features.affiliate.customUsers.col.username") },
    { accessorKey: "aff_code", header: t("admin.settings.features.affiliate.customUsers.col.code") },
    { id: "rate", header: t("admin.settings.features.affiliate.customUsers.col.rate") },
    { id: "actions", header: t("admin.settings.features.affiliate.customUsers.col.actions") },
  ]);

  // UCheckbox emits the new value (true / false / "indeterminate"), not an Event.
  function toggleAffiliateSelectAll(checked: boolean | "indeterminate") {
    affiliateState.selected = checked === true ? affiliateState.entries.map((entry) => entry.user_id) : [];
  }

  function toggleAffiliateSelect(userId: number) {
    const idx = affiliateState.selected.indexOf(userId);
    if (idx >= 0) affiliateState.selected.splice(idx, 1);
    else affiliateState.selected.push(userId);
  }

  // openAffiliateModal opens the add/edit modal, prefilling fields from the
  // edited entry when present and resetting them otherwise.
  function openAffiliateModal(entry: AffiliateAdminEntry | null) {
    affiliateModal.open = true;
    affiliateModal.mode = entry ? "edit" : "add";
    affiliateModal.userQuery = "";
    affiliateModal.userResults = [];
    affiliateModal.selectedUser = null;
    affiliateModal.editingEntry = entry;
    affiliateModal.code = entry?.aff_code_custom ? entry.aff_code : "";
    affiliateModal.rate =
      entry?.aff_rebate_rate_percent != null ? String(entry.aff_rebate_rate_percent) : "";
    affiliateModal.codes = [];
    affiliateModal.codesQuota = { max: 9, used: 0, limit: 9 };
    affiliateModal.defaultInviteCount = 0;
    affiliateModal.defaultRebateAmount = 0;
    affiliateModal.codesLoading = false;
    affiliateModal.codesSaving = false;
    affiliateModal.newCode = "";
    if (entry) {
      void loadAffiliateCodes(entry.user_id);
    }
  }

  async function loadAffiliateCodes(userId: number) {
    affiliateModal.codesLoading = true;
    try {
      const overview = await affiliatesAPI.getUserOverview(userId);
      affiliateModal.codes = overview.custom_codes ?? [];
      affiliateModal.codesQuota = overview.custom_code_quota ?? { max: 9, used: 0, limit: 9 };
      affiliateModal.defaultInviteCount = overview.aff_code_invite_count ?? 0;
      affiliateModal.defaultRebateAmount = overview.aff_code_rebate_amount ?? 0;
    } catch (err) {
      appStore.showError(
        extractApiErrorMessage(err, t("admin.settings.features.affiliate.codes.loadFailed")),
      );
    } finally {
      affiliateModal.codesLoading = false;
    }
  }

  async function addAffiliateCode() {
    const entry = affiliateModal.editingEntry;
    const code = affiliateModal.newCode.trim().toUpperCase();
    if (!entry || !code || affiliateModal.codesSaving) return;
    if (!/^[A-Z0-9_-]{4,32}$/.test(code)) {
      appStore.showError(t("admin.settings.features.affiliate.codes.invalidFormat"));
      return;
    }
    affiliateModal.codesSaving = true;
    try {
      await affiliatesAPI.createUserAffiliateCode(entry.user_id, code);
      affiliateModal.newCode = "";
      appStore.showSuccess(t("admin.settings.features.affiliate.codes.createSuccess"));
      await loadAffiliateCodes(entry.user_id);
    } catch (err) {
      appStore.showError(
        extractApiErrorMessage(err, t("admin.settings.features.affiliate.codes.createFailed")),
      );
    } finally {
      affiliateModal.codesSaving = false;
    }
  }

  function removeAffiliateCode(code: string) {
    const entry = affiliateModal.editingEntry;
    if (!entry || affiliateModal.codesSaving) return;
    openAffiliateConfirm(
      t("admin.settings.features.affiliate.codes.remove"),
      t("admin.settings.features.affiliate.codes.removeConfirm", { code }),
      t("admin.settings.features.affiliate.codes.remove"),
      async () => {
        affiliateModal.codesSaving = true;
        try {
          await affiliatesAPI.deleteUserAffiliateCode(entry.user_id, code);
          appStore.showSuccess(t("admin.settings.features.affiliate.codes.deleteSuccess"));
          await loadAffiliateCodes(entry.user_id);
        } catch (err) {
          appStore.showError(
            extractApiErrorMessage(err, t("admin.settings.features.affiliate.codes.deleteFailed")),
          );
        } finally {
          affiliateModal.codesSaving = false;
        }
      },
    );
  }

  function closeAffiliateModal() {
    affiliateModal.open = false;
    if (affiliateModal.searchTimer != null) {
      window.clearTimeout(affiliateModal.searchTimer);
      affiliateModal.searchTimer = null;
    }
  }

  function onAffiliateUserSearchInput() {
    const q = affiliateModal.userQuery.trim();
    if (!q) {
      affiliateModal.userResults = [];
      return;
    }
    debounceTimer(affiliateModal, 300, async () => {
      try {
        affiliateModal.userResults = await affiliatesAPI.lookupUsers(q);
      } catch (err) {
        appStore.showError(extractApiErrorMessage(err, t("common.error")));
      }
    });
  }

  // selectAffiliateUser picks a user from the dropdown and collapses the search
  // UI. Clearing the result list also clears the visual dropdown.
  function selectAffiliateUser(user: AffiliateSimpleUser) {
    affiliateModal.selectedUser = user;
    affiliateModal.userQuery = "";
    affiliateModal.userResults = [];
  }

  function clearSelectedAffiliateUser() {
    affiliateModal.selectedUser = null;
  }

  // affiliateModalCanSubmit guards the Save button: must have a user picked AND
  // produce at least one field change. Without this the admin could "save" an
  // empty payload that silently does nothing — the user reported exactly that
  // confusion.
  const affiliateModalCanSubmit = computed(() => {
    if (affiliateModal.mode === "add") {
      if (!affiliateModal.selectedUser) return false;
    } else if (!affiliateModal.editingEntry) {
      return false;
    }
    const codeFilled = affiliateModal.code.trim() !== "";
    const rateFilled = String(affiliateModal.rate ?? "").trim() !== "";
    if (codeFilled || rateFilled) return true;
    // Edit mode + empty rate input is a meaningful "clear" only if the user
    // currently has an exclusive rate to clear.
    return (
      affiliateModal.mode === "edit" &&
      affiliateModal.editingEntry?.aff_rebate_rate_percent != null
    );
  });

  async function submitAffiliateModal() {
    if (!affiliateModalCanSubmit.value) {
      // Should be unreachable because the button is disabled, but keep a guard.
      appStore.showError(t("admin.settings.features.affiliate.modal.errorEmpty"));
      return;
    }

    let userId: number;
    if (affiliateModal.mode === "add") {
      userId = affiliateModal.selectedUser!.id;
    } else {
      userId = affiliateModal.editingEntry!.user_id;
    }

    const payload: Parameters<typeof affiliatesAPI.updateUserSettings>[1] = {};
    const codeRaw = affiliateModal.code.trim();
    if (codeRaw) payload.aff_code = codeRaw.toUpperCase();

    const rateInput = parseRebateRate(affiliateModal.rate);
    if (rateInput === undefined) return; // toast already shown
    if (rateInput === null) {
      if (affiliateModal.mode === "edit" && affiliateModal.editingEntry?.aff_rebate_rate_percent != null) {
        payload.clear_rebate_rate = true;
      }
    } else {
      payload.aff_rebate_rate_percent = rateInput;
    }

    affiliateModal.saving = true;
    try {
      await affiliatesAPI.updateUserSettings(userId, payload);
      appStore.showSuccess(t("common.saved"));
      closeAffiliateModal();
      affiliateState.page = 1;
      await loadAffiliateUsers();
    } catch (err) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    } finally {
      affiliateModal.saving = false;
    }
  }

  // askResetAffiliateUser prompts via the project ConfirmDialog, then on confirm
  // calls the backend "reset all" endpoint that clears both the exclusive rate
  // AND regenerates the invite code as a system random one.
  function askResetAffiliateUser(entry: AffiliateAdminEntry) {
    openAffiliateConfirm(
      t("admin.settings.features.affiliate.customUsers.resetTitle"),
      t("admin.settings.features.affiliate.customUsers.resetMessage", {
        email: entry.email || `#${entry.user_id}`,
      }),
      t("common.delete"),
      () => affiliatesAPI.clearUserSettings(entry.user_id),
    );
  }

  function openAffiliateBatchModal() {
    if (affiliateState.selected.length === 0) return;
    affiliateBatchModal.open = true;
    affiliateBatchModal.rate = "";
  }

  async function submitAffiliateBatchModal() {
    const rateInput = parseRebateRate(affiliateBatchModal.rate);
    if (rateInput === undefined) return;
    const userIDs = [...affiliateState.selected];
    const payload: Parameters<typeof affiliatesAPI.batchSetRate>[0] =
      rateInput === null
        ? { user_ids: userIDs, clear: true }
        : { user_ids: userIDs, aff_rebate_rate_percent: rateInput };

    affiliateBatchModal.saving = true;
    try {
      await affiliatesAPI.batchSetRate(payload);
      appStore.showSuccess(t("common.saved"));
      affiliateBatchModal.open = false;
      affiliateState.selected = [];
      await loadAffiliateUsers();
    } catch (err) {
      appStore.showError(extractApiErrorMessage(err, t("common.error")));
    } finally {
      affiliateBatchModal.saving = false;
    }
  }

  // Load the per-user table the first time the affiliate switch is observed
  // as enabled. The form starts disabled and is updated to the server's value
  // after the settings load — so this fires either when the saved value is
  // truthy on first paint, or when the admin manually toggles it on.
  watch(
    () => form.affiliate_enabled,
    (enabled, prev) => {
      if (enabled && !prev) {
        loadAffiliateUsers();
      }
    },
  );

  // bypass_registration 与身份同步三开关仅在 internal_only 模式下生效。切换 policy 到其它值时，
  // 立即把相关字段重置为 false，避免保存请求里残留旧值。后端 admin handler 与
  // 配置加载层都有 coerce 兜底，这里是 UX 层的同步而非安全防线。
  watch(
    () => form.dingtalk_connect_corp_restriction_policy,
    (policy) => {
      if (policy !== "internal_only") {
        if (form.dingtalk_connect_bypass_registration) form.dingtalk_connect_bypass_registration = false;
        if (form.dingtalk_connect_sync_corp_email) form.dingtalk_connect_sync_corp_email = false;
        if (form.dingtalk_connect_sync_display_name) form.dingtalk_connect_sync_display_name = false;
        if (form.dingtalk_connect_sync_dept) form.dingtalk_connect_sync_dept = false;
      }
    },
  );

  return {
    activeTab,
    addAffiliateCode,
    addAuthSourceDefaultSubscription,
    addClaudeOAuthSystemPromptBlock,
    addCodexBlacklistRow,
    addCodexFingerprintRow,
    addCodexWhitelistRow,
    addDefaultSubscription,
    addEndpoint,
    addLoginAgreementDocument,
    addMenuItem,
    addOpenAIFastPolicyModelPattern,
    addOpenAIFastPolicyRule,
    addQuickPattern,
    addQuotaNotifyEmail,
    addWebSearchProvider,
    adminApiKeyExists,
    adminApiKeyLoading,
    adminApiKeyMasked,
    adminApiKeyOperating,
    adminAuthProbeForm,
    adminAuthProbeLoading,
    adminAuthProbeSaving,
    affiliateBatchModal,
    affiliateConfirmDialog,
    affiliateModal,
    affiliateModalCanSubmit,
    affiliateState,
    affiliateTableColumns,
    allPaymentTypes,
    apiKeyVisible,
    applyBetaPreset,
    applyClaudeOAuthSystemPromptPreset,
    askResetAffiliateUser,
    authSourceDefaults,
    authSourceDefaultsMeta,
    betaPolicyActionOptions,
    betaPolicyForm,
    betaPolicyLoading,
    betaPolicySaving,
    betaPolicyScopeOptions,
    betaPresets,
    cancelAffiliateConfirm,
    cancelRateLimitModeOptions,
    cancelRateLimitUnitOptions,
    captchaMasterEnabled,
    captchaProviderSelection,
    changeAffiliatePage,
    claudeOAuthSystemPromptBlockTypeOptions,
    claudeOAuthSystemPromptBlocks,
    claudeOAuthSystemPromptCacheTTLOptions,
    claudeOAuthSystemPromptPresetOptions,
    clearSelectedAffiliateUser,
    closeAffiliateModal,
    codexBlacklistRows,
    codexFingerprintNoRequired,
    codexFingerprintRows,
    codexSyncedVersionLabel,
    codexWhitelistRows,
    commitForwardedClientIpHeaderDraft,
    commitRegistrationEmailSuffixWhitelistDraft,
    commonModelPatterns,
    confirmDeleteProvider,
    copyApiKey,
    copyNewKey,
    currentOrigin,
    defaultSubscriptionGroupOptions,
    deleteAdminApiKey,
    editingProvider,
    enabledProviderKeyOptions,
    expandedProviders,
    fillBundledLoginAgreementDocuments,
    form,
    formatSubscribedAt,
    forwardedClientIpHeaderDraft,
    gatewayAdvancedEngineeringOpen,
    getBetaDisplayName,
    getClaudeOAuthBlockTypeLabel,
    getClaudeOAuthPresetLabel,
    githubOAuthRedirectUrlSuggestion,
    googleOAuthRedirectUrlSuggestion,
    handleAffiliateConfirm,
    handleDeleteProvider,
    handleForwardedClientIpHeaderKeydown,
    handleForwardedClientIpHeaderPaste,
    handleInvoiceWebhookSynced,
    handleRegistrationEmailSuffixWhitelistDraftInput,
    handleRegistrationEmailSuffixWhitelistDraftKeydown,
    handleRegistrationEmailSuffixWhitelistPaste,
    handleReorderProviders,
    handleSaveProvider,
    handleToggleField,
    handleToggleType,
    handleWeChatMPEnabledChange,
    handleWeChatMobileEnabledChange,
    handleWeChatOpenEnabledChange,
    hasAnyPaymentTypeEnabled,
    hasOpenAIFastPolicyTargetModels,
    hasUnsavedChanges,
    unsavedChangesCount,
    discardSettingsEdits,
    invoiceFormModel,
    isPaymentTypeEnabled,
    isZhLocale,
    linuxdoRedirectUrlSuggestion,
    loadBalanceOptions,
    loadFailed,
    loadPanelRateLimitSettings,
    loadProviders,
    loading,
    localText,
    loginAgreementRoutePath,
    apiKeyAccountCreateDefaultsForm,
    apiKeyAccountCreateDefaultsLoading,
    apiKeyAccountCreateDefaultsSaving,
    apiKeyAutoPauseThresholdInput,
    apiKeyRateGuardMaxMultiplierInput,
    applyModelWhitelistAutoSyncDefaultsToExisting,
    applyUpstreamBillingProbeDefaultsToExisting,
    markClaudeOAuthSystemPromptBlockCustom,
    modelWhitelistAutoSyncApplying,
    modelWhitelistAutoSyncForm,
    modelWhitelistAutoSyncLoading,
    modelWhitelistAutoSyncSaving,
    moveClaudeOAuthSystemPromptBlock,
    moveMenuItem,
    newAdminApiKey,
    normalizeEndpointThreshold,
    oidcRedirectUrlSuggestion,
    ollamaCloudUsageForm,
    ollamaCloudUsageLoading,
    ollamaCloudUsageSaving,
    onAffiliateSearchInput,
    onAffiliateUserSearchInput,
    openAIAdvancedSchedulerWeightFields,
    openAffiliateBatchModal,
    openAffiliateModal,
    openCreateProvider,
    openEditProvider,
    openTestDialog,
    openaiFastPolicyActionOptions,
    openaiFastPolicyActionSummary,
    openaiFastPolicyForm,
    openaiFastPolicyScopeOptions,
    openaiFastPolicyTierOptions,
    overloadCooldownForm,
    overloadCooldownLoading,
    overloadCooldownSaving,
    panelRateLimitForm,
    panelRateLimitLoadError,
    panelRateLimitLoaded,
    panelRateLimitLoading,
    panelRateLimitSaving,
    parseSubscribedAt,
    paymentGuideHref,
    paymentMethodsHref,
    platformQuotaColumns,
    platformQuotaRows,
    providerDialogRef,
    providerKeyOptions,
    providerSaving,
    providers,
    providersLoading,
    quotaPercentage,
    rateLimit429CooldownForm,
    rateLimit429CooldownLoading,
    rateLimit429CooldownSaving,
    rectifierForm,
    rectifierLoading,
    rectifierSaving,
    registrationEmailSuffixWhitelistDraft,
    registrationEmailSuffixWhitelistTags,
    removeAffiliateCode,
    removeAuthSourceDefaultSubscription,
    removeClaudeOAuthSystemPromptBlock,
    removeCodexBlacklistRow,
    removeCodexFingerprintRow,
    removeCodexWhitelistRow,
    removeDefaultSubscription,
    removeEndpoint,
    removeForwardedClientIpHeader,
    removeLoginAgreementDocument,
    removeMenuItem,
    removeOpenAIFastPolicyModelPattern,
    removeOpenAIFastPolicyRule,
    removeRegistrationEmailSuffixWhitelistTag,
    removeWebSearchProvider,
    resetClaudeOAuthSystemPromptBlocks,
    resetWebSearchUsage,
    saveAPIKeyAccountCreateDefaults,
    saveAdminAuthProbeSettings,
    saveBetaPolicySettings,
    saveModelWhitelistAutoSyncSettings,
    saveOllamaCloudUsageSettings,
    saveOverloadCooldownSettings,
    savePanelRateLimitSettings,
    saveRateLimit429CooldownSettings,
    saveRectifierSettings,
    saveSettings,
    saveStreamTimeoutSettings,
    saveUpstreamBillingProbeSettings,
    saving,
    schedulingThresholdPlatforms,
    securityAdvancedEngineeringOpen,
    selectAffiliateUser,
    selectCaptchaProvider,
    selectSettingsTab,
    sendTestEmail,
    sendingTestEmail,
    setAndCopyEmailOAuthRedirectUrl,
    setAndCopyLinuxdoRedirectUrl,
    setAndCopyOIDCRedirectUrl,
    setAndCopyWeChatRedirectUrl,
    settingsStepUp,
    settingsTabItems,
    showDeleteProviderDialog,
    showInitialLoading,
    showProviderDialog,
    smtpPasswordManuallyEdited,
    smtpRelayItems,
    smtpRelayStatuses,
    streamTimeoutForm,
    streamTimeoutLoading,
    streamTimeoutSaving,
    submitAffiliateBatchModal,
    submitAffiliateModal,
    subscriptionGroups,
    tablePageSizeOptionsInput,
    tencentCaptchaLinks,
    testEmailAddress,
    testEmailChannel,
    testEmailChannelOptions,
    testSmtpConnection,
    testWebSearchProvider,
    testingSmtp,
    toggleAffiliateSelect,
    toggleAffiliateSelectAll,
    toggleClaudeOAuthSystemPromptBlock,
    togglePaymentType,
    toggleProviderExpand,
    upstreamBillingProbeApplying,
    upstreamBillingProbeForm,
    upstreamBillingProbeLoading,
    upstreamBillingProbeSaving,
    visitedTabs,
    webSearchConfig,
    webSearchProxies,
    webSearchQuotaSummary,
    wechatRedirectUrlSuggestion,
    wsTestDialogOpen,
    wsTestLoading,
    wsTestQuery,
    wsTestResult,
    zeroOutputDefaultPolicyOptions,
  };
}

export type SettingsViewState = ReturnType<typeof useSettingsViewState>;

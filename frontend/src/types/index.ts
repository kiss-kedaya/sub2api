/**
 * Core Type Definitions for Sub2API Frontend
 */

// 类型专用导入（编译后被擦除，不产生运行时循环依赖）。
import type { PlatformQuotaItem } from '@/api/admin/users'

// ==================== Common Types ====================

export interface SelectOption {
  value: string | number | boolean | null
  label: string
  [key: string]: any // Support extra properties for custom templates
}

export interface BasePaginationResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface FetchOptions {
  signal?: AbortSignal
}

// ==================== Notification Types ====================

/** Notification email entry with enable/disable and verification state. */
export type BalanceNotifyRunwayTierStatus = 'pending' | 'sent' | 'superseded'

export type BalanceNotifyStatusState =
  | 'idle'
  | 'warming_up'
  | 'tracking'
  | 'critical'
  | 'below_threshold'
  | 'exhausted'

export interface BalanceNotifyChannelReady {
  global_enabled: boolean
  configured: boolean
  enabled: boolean
  ready: boolean
}

export interface BalanceNotifyChannelsSummary {
  email: BalanceNotifyChannelReady
  bark: BalanceNotifyChannelReady
  feishu: BalanceNotifyChannelReady
  wecom: BalanceNotifyChannelReady
}

export interface BalanceNotifyTierView {
  tier_minutes: number
  status: BalanceNotifyRunwayTierStatus
  sent_at?: string | null
}

export interface BalanceNotifyStatus {
  enabled: boolean
  global_enabled: boolean
  balance: number
  total_recharged: number
  threshold_type: 'fixed' | 'percentage'
  custom_threshold: number | null
  system_default_threshold: number
  effective_threshold: number
  cooldown_minutes: number
  cooldown_until?: string | null
  cooldown_remaining_seconds: number
  runway_enabled: boolean
  runway_tiers: number[]
  burn_rate_per_hour: number
  spend_10m: number
  spend_60m: number
  active_buckets_60m: number
  eta_minutes?: number | null
  status: BalanceNotifyStatusState
  active_tiers: BalanceNotifyTierView[]
  channels: BalanceNotifyChannelsSummary
  updated_at: string
}

export interface NotifyEmailEntry {
  email: string
  disabled: boolean
  verified: boolean
  primary?: boolean
}

// ==================== User & Auth Types ====================

export type UserAuthProvider = 'email' | 'linuxdo' | 'oidc' | 'wechat' | 'github' | 'google' | 'dingtalk'

export interface UserAuthBindingStatus {
  bound?: boolean
  bound_count?: number
  provider?: UserAuthProvider | string
  provider_key?: string | null
  // provider_subject 已哈希化，接口只返回掩码提示（subject_hint）；
  // 不再下发完整 subject，也不再有 provider_subject 字段。
  issuer?: string | null
  label?: string | null
  provider_label?: string | null
  display_name?: string | null
  subject_hint?: string | null
  verified_at?: string | null
  bind_start_path?: string | null
  can_bind?: boolean
  can_unbind?: boolean
  note_key?: string | null
  note?: string | null
  metadata?: Record<string, unknown>
}

export interface UserProfileSourceContext {
  provider?: UserAuthProvider | string
  source?: string | null
  label?: string | null
  provider_label?: string | null
}

export interface CurrentUserTenantProfile {
  site_name: string
  site_subtitle: string
  site_logo: string
  contact_url: string
  footer_text: string
  affiliate_enabled: boolean
  usage_user_ranking_enabled: boolean
  tenant_active: boolean
  model_plaza_description?: string
  profile_revision?: string
  api_key_platform_order?: string[]
  default_smart_routing_enabled?: boolean
}

export interface User {
  id: number
  username: string
  email: string
  avatar_url?: string | null
  avatar_source?: string | UserProfileSourceContext | null
  username_source?: string | UserProfileSourceContext | null
  display_name_source?: string | UserProfileSourceContext | null
  nickname_source?: string | UserProfileSourceContext | null
  profile_sources?: {
    avatar?: string | UserProfileSourceContext | null
    username?: string | UserProfileSourceContext | null
    display_name?: string | UserProfileSourceContext | null
    nickname?: string | UserProfileSourceContext | null
  }
  auth_bindings?: Partial<Record<UserAuthProvider, boolean | UserAuthBindingStatus>>
  identity_bindings?: Partial<Record<UserAuthProvider, boolean | UserAuthBindingStatus>>
  email_bound?: boolean
  linuxdo_bound?: boolean
  oidc_bound?: boolean
  wechat_bound?: boolean
  email_password_reset_eligible?: boolean
  role: 'admin' | 'user' // User role for authorization
  balance: number // User balance for API usage
  frozen_balance?: number // Balance currently held by async batch jobs
  total_recharged?: number // Cumulative recharge net of settled balance refunds
  refunded_amount?: number // Settled cumulative balance-order refund total
  concurrency: number // Allowed concurrent requests
  rpm_limit?: number // User-level RPM cap (0 = unlimited); effective as fallback when group has no rpm_limit
  status: 'active' | 'disabled' // Account status
  balance_disabled?: boolean // True when balance spending is independently frozen
  allowed_groups: number[] | null // Allowed group IDs (null = all non-exclusive groups)
  balance_notify_enabled: boolean
  balance_notify_threshold: number | null
  balance_notify_threshold_type?: 'fixed' | 'percentage'
  balance_notify_extra_emails: NotifyEmailEntry[]
  subscriptions?: UserSubscription[] // User's active subscriptions
  tenant_isolated?: boolean
  tenant_profile?: CurrentUserTenantProfile | null
  bonus_balance?: number
  subsite_id?: number | null
  is_subsite_user?: boolean
  owns_subsite?: boolean
  owned_subsite_id?: number | null
  subsite_bonus_balance?: number
  last_active_at?: string | null
  created_at: string
  updated_at: string
  deleted_at?: string | null
}

export interface AdminUser extends User {
  // 管理员备注（普通用户接口不返回）
  notes: string
  last_used_at?: string | null
  // 用户专属分组倍率配置 (group_id -> rate_multiplier)
  group_rates?: Record<number, number>
  // 为 true 时该用户仅可使用 allowed_groups 中列出的公开分组。
  // 管理侧权限开关，普通用户接口不返回。
  restrict_public_groups?: boolean
  // 列表接口按需内联返回的平台配额（include_platform_quotas=true）。
  // 没有配额记录的用户不会带这个字段（omitempty）。
  platform_quotas?: PlatformQuotaItem[]
  // 当前并发数（仅管理员列表接口返回）
  current_concurrency?: number
}

export interface LoginRequest {
  email: string
  password: string
  turnstile_token?: string
  tencent_captcha_ticket?: string
  tencent_captcha_randstr?: string
}

export interface TencentCaptchaRequestProof {
  tencent_captcha_ticket: string
  tencent_captcha_randstr: string
}

// 动作触发式验证码（OAuth 启动、passkey 等入口）的请求凭据：
// 腾讯填 tencent_captcha_*，阿里云的 captchaVerifyParam 复用 turnstile_token 字段
export interface ActionCaptchaRequestProof extends Partial<TencentCaptchaRequestProof> {
  turnstile_token?: string
}

export interface RegisterRequest {
  email: string
  password: string
  verify_code?: string
  turnstile_token?: string
  tencent_captcha_ticket?: string
  tencent_captcha_randstr?: string
  promo_code?: string
  invitation_code?: string
  aff_code?: string
}

export interface AffiliateInvitee {
  user_id: number
  email: string
  username: string
  created_at?: string
  total_rebate: number
}

export interface UserAffiliateUnifiedWalletSummary {
  available_commission: number
  frozen_commission: number
  pending_withdrawal: number
  total_withdrawn?: number
  paid_withdrawn?: number
  clawback_deducted?: number
  debt_balance: number
}

export interface UserAffiliateDetail {
  user_id: number
  aff_code: string
  inviter_id?: number | null
  aff_count: number
  aff_quota: number
  aff_frozen_quota: number
  aff_history_quota: number
  aff_pending_withdrawal?: number
  aff_total_withdrawn?: number
  paid_withdrawn?: number
  clawback_deducted?: number
  wallet_mode?: 'affiliate' | 'subsite'
  unified_subsite_id?: number
  withdrawal_enabled?: boolean
  min_withdrawal_amount?: number
  has_withdrawal_history?: boolean
  debt_balance?: number
  legacy_pending_withdrawal_count?: number
  unified_wallet_summary?: UserAffiliateUnifiedWalletSummary
  /** 当前用户作为邀请人时实际生效的返利比例（专属覆盖全局）。0-100。 */
  effective_rebate_rate_percent: number
  invitees: AffiliateInvitee[]
  /** 默认邀请码带来的人数和返利。 */
  aff_code_invite_count?: number
  aff_code_rebate_amount?: number
  /** 默认码之外的额外邀请码（用户自建或管理员代建）。 */
  custom_codes?: UserAffiliateCode[]
  custom_code_quota?: UserAffiliateCodeQuota
}

export interface UserAffiliateCode {
  id: number
  user_id: number
  code: string
  is_custom: boolean
  created_by_admin: boolean
  created_at: string
  updated_at: string
  invite_count?: number
  rebate_amount?: number
  retired?: boolean
}

export interface UserAffiliateCodeQuota {
  max: number
  used: number
  limit: number
}

export interface AffiliateTransferResponse {
  transferred_quota: number
  balance: number
}

export type AffiliateRecordAction = 'accrue' | 'transfer' | 'refund_reversal'
export type AffiliateRecordSourceType =
  | 'payment_order'
  | 'redeem_code'
  | 'sub_user_transfer'
  | 'adjustment'
  | 'transfer'
export type AffiliateRecordStatus = 'frozen' | 'available' | 'reversed' | 'transferred'

export interface UserAffiliateRecord {
  id: number
  action: AffiliateRecordAction
  source_type: AffiliateRecordSourceType
  status: AffiliateRecordStatus
  /** Signed delta: accrue > 0, transfer < 0, refund_reversal < 0 */
  amount: number
  /** Principal / credit amount (NEVER gateway pay_amount) */
  order_amount?: number | null
  source_user_id?: number | null
  invitee_email: string
  invitee_username: string
  /** Non-null RFC3339 only when status === 'frozen' */
  frozen_until?: string | null
  balance_after?: number | null
  available_quota_after?: number | null
  frozen_quota_after?: number | null
  history_quota_after?: number | null
  snapshot_available: boolean
  created_at: string
}

export interface UserAffiliateRecordSummary {
  total_accrued: number
  total_transferred: number
  total_reversed: number
  frozen_amount: number
  available_amount: number
}

export interface UserAffiliateRecordsResponse extends PaginatedResponse<UserAffiliateRecord> {
  summary?: UserAffiliateRecordSummary
}

export interface ListUserAffiliateRecordsParams {
  page?: number
  page_size?: number
  action?: AffiliateRecordAction | ''
  source_type?: AffiliateRecordSourceType | ''
  status?: AffiliateRecordStatus | ''
  source_user_id?: number
  search?: string
  start_at?: string
  end_at?: string
  timezone?: string
  sort_by?: 'created_at' | 'amount' | 'order_amount' | 'frozen_until'
  sort_order?: 'asc' | 'desc'
}

export interface SendVerifyCodeRequest {
  email: string
  turnstile_token?: string
  tencent_captcha_ticket?: string
  tencent_captcha_randstr?: string
  pending_auth_token?: string
  pending_oauth_token?: string
}

export interface SendVerifyCodeResponse {
  message: string
  countdown: number
}

export interface CustomMenuItem {
  id: string
  label: string
  icon_svg: string
  url: string
  page_slug?: string
  hide_open_button?: boolean
  visibility: 'user' | 'admin'
  sort_order: number
}

export interface CustomEndpoint {
  name: string
  endpoint: string
  description: string
  min_recharge?: number | null
}

export interface LoginAgreementDocument {
  id: string
  title: string
  content_md: string
}

export interface PublicSettings {
  registration_enabled: boolean
  email_verify_enabled: boolean
  force_email_on_third_party_signup: boolean
  registration_email_suffix_whitelist: string[]
  registration_email_domain_quota_enabled?: boolean
  registration_email_alias_block_enabled?: boolean
  promo_code_enabled: boolean
  password_reset_enabled: boolean
  invitation_code_enabled: boolean
  totp_enabled?: boolean
  login_agreement_enabled?: boolean
  login_agreement_mode?: 'modal' | 'checkbox' | string
  login_agreement_updated_at?: string
  login_agreement_revision?: string
  login_agreement_documents?: LoginAgreementDocument[]
  turnstile_enabled: boolean
  tencent_captcha_enabled?: boolean
  tencent_captcha_app_id?: string
  tencent_captcha_region?: string
  passkey_enabled?: boolean
  turnstile_site_key: string
  aliyun_captcha_enabled?: boolean
  aliyun_captcha_scene_id?: string
  aliyun_captcha_prefix?: string
  aliyun_captcha_region?: string
  site_name: string
  site_logo: string
  site_subtitle: string
  api_base_url: string
  contact_info: string
  doc_url: string
  home_content: string
  compact_home_enabled: boolean
  hide_ccs_import_button: boolean
  purchase_subscription_enabled?: boolean
  purchase_subscription_url?: string
  payment_enabled: boolean
  invoice_enabled?: boolean
  crypto_enabled: boolean
  risk_control_enabled: boolean
  table_default_page_size: number
  table_page_size_options: number[]
  custom_menu_items: CustomMenuItem[]
  custom_endpoints: CustomEndpoint[]
  linuxdo_oauth_enabled: boolean
  dingtalk_oauth_enabled?: boolean
  wechat_oauth_enabled: boolean
  wechat_oauth_open_enabled?: boolean
  wechat_oauth_mp_enabled?: boolean
  wechat_oauth_mobile_enabled?: boolean
  oidc_oauth_enabled: boolean
  oidc_oauth_provider_name: string
  github_oauth_enabled: boolean
  google_oauth_enabled: boolean
  backend_mode_enabled: boolean
  version: string
  codex_client_version?: string
  // 服务器全局时区（IANA 名称与当前 UTC 偏移），高峰时段等服务端本地时间窗口的展示标注用；
  // 可选：注入的 __APP_CONFIG__ 旧缓存可能缺失
  server_timezone?: string
  server_utc_offset?: string
  balance_low_notify_enabled: boolean
  account_quota_notify_enabled: boolean
  balance_low_notify_threshold: number
  balance_low_notify_recharge_url?: string
  balance_low_notify_cooldown_minutes?: number
  balance_low_notify_runway_enabled?: boolean
  balance_low_notify_runway_tiers?: string
  channel_monitor_enabled: boolean
  /** When true, user monitor hides RPM/TPM so scale cannot be reverse-estimated. */
  channel_monitor_hide_throughput?: boolean
  /** When true, user monitor hides the user ranking tab and /users payload. */
  channel_monitor_hide_user_ranking?: boolean
  available_channels_enabled: boolean
  model_plaza_enabled: boolean
  model_plaza_require_auth: boolean
  /** Removed from the public API; retained only for old injected configs. */
  service_quota_enabled?: boolean
  affiliate_enabled: boolean
  affiliate_withdrawal_enabled?: boolean
  allow_user_view_error_requests?: boolean
  usage_user_ranking_enabled?: boolean
  theme_primary?: string
  theme_neutral?: string
  theme_radius?: number
  theme_font?: string
  theme_default_mode?: 'system' | 'light' | 'dark' | string
  tenant_isolated?: boolean
  site_footer_text?: string
  site_contact_url?: string
  oauth_providers?: string[]
  subsite_id?: number
  subsite_domain?: string
  oauth_broker_origin?: string
  oauth_custom_providers?: string[]
  subsite_footer_text?: string
  subsite_contact_url?: string
  subsite_enabled?: boolean
  subsite_self_apply_enabled?: boolean
  teams_enabled?: boolean
  ai_tools_enabled?: boolean
  personal_api_key_enabled?: boolean
  api_key_create_verification_enabled?: boolean
  bark_notify_enabled?: boolean
  feishu_notify_enabled?: boolean
  wecom_notify_enabled?: boolean
  api_key_platform_order?: string[]
  default_smart_routing_enabled?: boolean
}

export interface AuthResponse {
  access_token: string
  refresh_token?: string  // New: Refresh Token for token renewal
  expires_in?: number     // New: Access Token expiry time in seconds
  token_type: string
  user: User & { run_mode?: 'standard' | 'simple' }
  subsite_handoff_url?: string
  subsite_callback_url?: string
  subsite_domain?: string
  subsite_ticket?: string
}

export interface CurrentUserResponse extends User {
  run_mode?: 'standard' | 'simple'
}

// ==================== Subscription Types ====================

export interface Subscription {
  id: number
  user_id: number
  name: string
  url: string
  type: 'clash' | 'v2ray' | 'surge' | 'quantumult' | 'shadowrocket'
  update_interval: number // in hours
  last_updated: string | null
  node_count: number
  is_active: boolean
  created_at: string
  updated_at: string
}

export interface CreateSubscriptionRequest {
  name: string
  url: string
  type: Subscription['type']
  update_interval?: number
}

export interface UpdateSubscriptionRequest {
  name?: string
  url?: string
  type?: Subscription['type']
  update_interval?: number
  is_active?: boolean
}

// ==================== Announcement Types ====================

export type AnnouncementStatus = 'draft' | 'active' | 'archived'
export type AnnouncementNotifyMode = 'silent' | 'popup'

export type AnnouncementConditionType = 'subscription' | 'balance'

export type AnnouncementOperator = 'in' | 'gt' | 'gte' | 'lt' | 'lte' | 'eq'

export interface AnnouncementCondition {
  type: AnnouncementConditionType
  operator: AnnouncementOperator
  group_ids?: number[]
  value?: number
}

export interface AnnouncementConditionGroup {
  all_of?: AnnouncementCondition[]
}

export interface AnnouncementTargeting {
  any_of?: AnnouncementConditionGroup[]
}

export interface Announcement {
  id: number
  title: string
  content: string
  status: AnnouncementStatus
  notify_mode: AnnouncementNotifyMode
  show_on_subsites?: boolean
  subsite_id?: number | null
  subsite_name?: string
  subsite_domain?: string
  targeting: AnnouncementTargeting
  starts_at?: string
  ends_at?: string
  created_by?: number
  updated_by?: number
  created_at: string
  updated_at: string
}

export interface UserAnnouncement {
  id: number
  subsite_id?: number | null
  title: string
  content: string
  notify_mode: AnnouncementNotifyMode
  starts_at?: string
  ends_at?: string
  read_at?: string
  created_at: string
  updated_at: string
}

export interface CreateAnnouncementRequest {
  title: string
  content: string
  status?: AnnouncementStatus
  notify_mode?: AnnouncementNotifyMode
  targeting: AnnouncementTargeting
  starts_at?: number
  ends_at?: number
}

export interface UpdateAnnouncementRequest {
  title?: string
  content?: string
  status?: AnnouncementStatus
  notify_mode?: AnnouncementNotifyMode
  targeting?: AnnouncementTargeting
  starts_at?: number
  ends_at?: number
}

export interface AnnouncementUserReadStatus {
  user_id: number
  email: string
  username: string
  balance: number
  eligible: boolean
  read_at?: string
}

// ==================== Proxy Node Types ====================

export interface ProxyNode {
  id: number
  subscription_id: number
  name: string
  type: 'ss' | 'ssr' | 'vmess' | 'vless' | 'trojan' | 'hysteria' | 'hysteria2'
  server: string
  port: number
  config: Record<string, unknown> // JSON configuration specific to proxy type
  latency: number | null // in milliseconds
  last_checked: string | null
  is_available: boolean
  created_at: string
  updated_at: string
}

// ==================== Conversion Types ====================

export interface ConversionRequest {
  subscription_ids: number[]
  target_type: 'clash' | 'v2ray' | 'surge' | 'quantumult' | 'shadowrocket'
  filter?: {
    name_pattern?: string
    types?: ProxyNode['type'][]
    min_latency?: number
    max_latency?: number
    available_only?: boolean
  }
  sort?: {
    by: 'name' | 'latency' | 'type'
    order: 'asc' | 'desc'
  }
}

export interface ConversionResult {
  url: string // URL to download the converted subscription
  expires_at: string
  node_count: number
}

// ==================== Statistics Types ====================

export interface SubscriptionStats {
  subscription_id: number
  total_nodes: number
  available_nodes: number
  avg_latency: number | null
  by_type: Record<ProxyNode['type'], number>
  last_update: string
}

export interface UserStats {
  total_subscriptions: number
  total_nodes: number
  active_subscriptions: number
  total_conversions: number
  last_conversion: string | null
}

// ==================== API Response Types ====================

export interface ApiResponse<T = unknown> {
  code: number
  message: string
  data: T
}

export interface ApiError {
  detail: string
  code?: string
  field?: string
}

export interface PaginatedResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

// ==================== UI State Types ====================

export type ToastType = 'success' | 'error' | 'info' | 'warning'

export interface Toast {
  id: string
  type: ToastType
  message: string
  title?: string
  duration?: number // in milliseconds, undefined means no auto-dismiss
  startTime?: number // timestamp when toast was created, for progress bar
}

export interface AppState {
  sidebarCollapsed: boolean
  loading: boolean
  toasts: Toast[]
}

// ==================== Validation Types ====================

export interface ValidationError {
  field: string
  message: string
}

// ==================== Table/List Types ====================

export interface SortConfig {
  key: string
  order: 'asc' | 'desc'
}

export interface FilterConfig {
  [key: string]: string | number | boolean | null | undefined
}

export interface PaginationConfig {
  page: number
  page_size: number
}

// ==================== API Key & Group Types ====================

export type GroupPlatform = 'anthropic' | 'openai' | 'gemini' | 'antigravity' | 'grok' | 'kimi' | 'zhipu' | 'deepseek' | 'minimax' | 'cline' | 'command_code' | 'typesafe' | 'composite'

export type VideoModelPrices = Record<string, Record<string, number>>

export type SubscriptionType = 'standard' | 'subscription'

export interface OpenAIMessagesDispatchModelConfig {
  opus_mapped_model?: string
  sonnet_mapped_model?: string
  haiku_mapped_model?: string
  exact_model_mappings?: Record<string, string>
}

export type ReasoningEffortMatchType = 'exact' | 'prefix' | 'suffix'

export interface ReasoningEffortMapping {
  from: string
  to: string
  match_type?: ReasoningEffortMatchType
  model?: string
}

export type DailyResetMode = 'calendar' | 'anchored_24h'

export interface Group {
  id: number
  name: string
  description: string | null
  platform: GroupPlatform
  rate_multiplier: number
  rpm_limit?: number // Group-level RPM cap (0 = unlimited); overrides user-level rpm_limit when set
  max_reasoning_effort?: string // Anthropic/OpenAI reasoning ceiling; empty means unlimited
  max_reasoning_effort_over_limit?: string // downgrade (default) or deny when over the ceiling
  ccs_preferred_model?: string // Optional preset default model ID for Import to CCS
  reasoning_effort_mappings?: ReasoningEffortMapping[]
  is_exclusive: boolean
  status: 'active' | 'inactive'
  subscription_type: SubscriptionType
  daily_reset_mode?: DailyResetMode
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
  long_context_pricing_enabled: boolean
  // 图片生成计费配置
  allow_image_generation: boolean
  allow_batch_image_generation: boolean
  image_rate_independent: boolean
  image_rate_multiplier: number
  batch_image_discount_multiplier: number
  batch_image_hold_multiplier: number
  image_price_1k: number | null
  image_price_2k: number | null
  image_price_4k: number | null
  video_rate_independent: boolean
  video_rate_multiplier: number
  video_price_480p: number | null
  video_price_720p: number | null
  video_price_1080p: number | null
  // Optional model-family x resolution overrides for Grok video pricing.
  video_model_prices?: VideoModelPrices
  // Codex 网页搜索单次价格（USD/次）；null 表示使用默认价 0.01
  web_search_price_per_call: number | null
  // DeepSeek 工具独立倍率配置（Search/Fetch/OCR/TTS/ASR）
  tool_rate_independent?: boolean
  tool_rate_multiplier?: number
  // 搜索每千次基准价（Grok/DeepSeek）；null = 默认价，0 = 免费
  search_price_per_1k: number | null
  // DeepSeek Fetch 每千次基准价；null = 继承搜索价（再回落默认 5），0 = 免费
  fetch_price_per_1k?: number | null
  // DeepSeek OCR 每千页基准价；null = 默认 1.5，0 = 免费
  ocr_price_per_1k_pages?: number | null
  // Grok 安全拒绝单次扣费（USD/次）；null = 默认 0.1，0 = 不扣费
  grok_moderation_refusal_price: number | null
  search_provider_base_url?: string | null
  search_provider_api_key?: string | null
  // Read-only: true when a key is stored server-side. The key value itself is
  // never returned, mirroring the global Web Search emulation config.
  search_provider_api_key_set?: boolean
  audio_realtime_price_per_min: number | null
  audio_tts_price_per_million_chars: number | null
  audio_stt_price_per_hour: number | null
  // 高峰时段倍率配置
  peak_rate_enabled: boolean
  peak_start: string
  peak_end: string
  peak_rate_multiplier: number
  // Claude Code 客户端限制
  claude_code_only: boolean
  fallback_group_id: number | null
  fallback_group_id_on_invalid_request: number | null
  // OpenAI Messages 调度开关（用户侧需要此字段判断是否展示 Claude Code 教程）
  allow_messages_dispatch?: boolean
  // 分组级跨协议转换开关（Anthropic 协议族 <-> OpenAI 协议族），默认关闭
  cross_protocol_conversion_enabled?: boolean
  // Return the requested model name in response model fields; default false.
  return_requested_model?: boolean
  // OpenAI Live 接口开关
  allow_live: boolean
  default_mapped_model?: string
  messages_dispatch_model_config?: OpenAIMessagesDispatchModelConfig
  require_oauth_only: boolean
  require_privacy_set: boolean
  created_at: string
  updated_at: string
  // 展示提示（仅 GET /groups/available 返回，不影响计费）。
  // recent_rate_change：最近 48 小时内分组基础倍率的最近一次调整；
  // 当前用户有专属倍率时后端不返回（专属倍率不跟随基础倍率）。
  // is_new / launched_at / launch_rate：创建不足 24 小时的新分组。
  recent_rate_change?: GroupRecentRateChange | null
  is_new?: boolean
  launched_at?: string | null
  launch_rate?: number | null
  wallet_mode?: 'bonus_only' | null
  is_self_operated?: boolean
  self_operated_funding_mode?: 'bonus_only' | 'balance_only' | null
}

export interface GroupRecentRateChange {
  direction: 'up' | 'down'
  // 调整幅度的绝对值；方向由 direction 表示。
  delta: number
  previous_rate: number
  changed_at: string
}

export interface AdminGroup extends Group {
  // 仅限分站对接使用（主站用户/匿名/主站 API Key 均不可见/不可用，仅管理端可见）
  subsite_only?: boolean
  force_openai_fast: boolean
  free_openai_fast: boolean
  // 叠在分组倍率上的服务档位倍率（OpenAI / Composite 分组）；null / 缺省 = 官方默认。
  // 例：分组倍率 0.16、Fast 档位倍率 2 → Fast 请求按 0.32 倍计费；填 1 = 不加价。
  openai_fast_multiplier?: number | null
  openai_ultrafast_multiplier?: number | null
  model_pricing: import('@/api/admin/channels').ChannelModelPricing[]
  // 分组利润控制（openai/anthropic/gemini/grok/antigravity 分组可启用；margin/buffer 为小数存储）。
  // 仅管理员可见：与 rate_multiplier 相乘即可反推上游成本上限，不得下放到 Group。
  profit_control_enabled: boolean
  profit_min_margin: number
  profit_safety_buffer: number

  // 模型路由配置（仅管理员可见，内部信息）
  model_routing: Record<string, number[]> | null
  model_routing_enabled: boolean

  // Claude 分组保存响应消息 ID（仅 anthropic 平台使用）
  save_response_msg_id?: boolean

  // 上游错误脱敏打码开关（仅 OpenAI 分组默认开启）
  redact_upstream_errors?: boolean

  // 上游倍率变动自动重排优先级开关（默认关闭）
  auto_priority_by_rate_enabled?: boolean

  // /v1/messages 严格参数校验（含拒绝未知顶层字段，默认关闭）
  strict_messages_validation?: boolean

  // MCP XML 协议注入（仅 antigravity 平台使用）
  mcp_xml_inject: boolean

  // 支持的模型系列（仅 antigravity 平台使用）
  supported_model_scopes?: string[]

  // 分组下账号数量（仅管理员可见）
  account_count?: number
  active_account_count?: number
  rate_limited_account_count?: number

  // OpenAI Messages 调度配置（仅 openai 平台使用）
  default_mapped_model?: string
  messages_dispatch_model_config?: OpenAIMessagesDispatchModelConfig
  model_allowlist?: ModelAllowlist
  codex_models_manifest_config?: CodexModelsManifestConfig

  // 分组排序
  sort_order: number
}

export interface ModelAllowlist {
  enabled: boolean
  models: string[]
}

// 固定账号获取 Codex Model Manifest 配置（仅 openai 分组）
export interface CodexModelsManifestConfig {
  enabled: boolean
  account_ids: number[]
  fallback_to_scheduler: boolean
}

export type CompositeRouteMatchType = 'exact' | 'prefix'

export type CompositeRouteEndpoint =
  | 'any'
  | 'messages'
  | 'count_tokens'
  | 'responses'
  | 'chat_completions'
  | 'embeddings'
  | 'images'
  | 'gemini'

export type CompositeRouteSource = 'route' | 'detector' | string

export interface CompositeModelRoute {
  id: number
  group_id: number
  public_model: string
  match_type: CompositeRouteMatchType
  target_platform: Exclude<GroupPlatform, 'composite'>
  upstream_model: string
  endpoint: CompositeRouteEndpoint
  priority: number
  enabled: boolean
  notes: string
  created_at?: string
  updated_at?: string
}

export interface CompositeModelRouteInput {
  public_model: string
  match_type: CompositeRouteMatchType
  target_platform: Exclude<GroupPlatform, 'composite'>
  upstream_model?: string
  endpoint: CompositeRouteEndpoint
  priority?: number
  enabled?: boolean
  notes?: string
}

export interface CompositeRoutePreviewRequest {
  model: string
  endpoint: CompositeRouteEndpoint
}

export interface CompositeRouteDecision {
  matched: boolean
  source: CompositeRouteSource
  group_id: number
  public_model: string
  target_platform: Exclude<GroupPlatform, 'composite'> | ''
  upstream_model: string
  endpoint: CompositeRouteEndpoint
  route?: CompositeModelRoute
  reason?: string
}

export interface ApiKey {
  concurrency_limit?: number // 0 keeps user-level admission only
  id: number
  user_id: number
  // 后端只回脱敏视图：前 8 位前缀 + 掩码（前 8 + **** + 后 4）。
  // 明文 key 只在创建/轮换的当次响应里出现（见 ApiKeySecret），列表永不回读。
  key_prefix: string
  key_masked: string
  // RFC3339 UTC；未轮换或旧服务可省略或为 null。
  key_rotated_at?: string | null
  name: string
  group_id: number | null
  group_ids?: number[]
  // 管理端列表用的分组路由模式（后端按 CandidateGroupIDs 计算）：none / single / smart。
  // 旧服务不返回这三个字段时，前端回退到 group_ids 自行判定，不能白屏。
  route_mode?: 'none' | 'single' | 'smart'
  route_group_count?: number
  is_smart_routing?: boolean
  status: 'active' | 'inactive' | 'disabled' | 'quota_exhausted' | 'expired'
  disable_reason?: string
  ip_whitelist: string[]
  ip_blacklist: string[]
  last_used_at: string | null
  last_used_ip: string | null
  quota: number // Quota limit in USD (0 = unlimited)
  quota_used: number // Used quota amount in USD
  expires_at: string | null // Expiration time (null = never expires)
  created_at: string
  updated_at: string
  current_concurrency: number
  group?: Group
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  usage_5h: number
  usage_1d: number
  usage_7d: number
  window_5h_start: string | null
  window_1d_start: string | null
  window_7d_start: string | null
  reset_5h_at: string | null
  reset_1d_at: string | null
  reset_7d_at: string | null
  // Anthropic cache_control TTL 覆盖：inherit/off/1h/5m
  anthropic_cache_ttl_mode?: 'inherit' | 'off' | '1h' | '5m'
  // Omitted by older servers: DeepSeek tool injection defaults to enabled.
  deepseek_tool_injection_enabled?: boolean
  // 开启后由后台定时任务把最近使用的机房/代理 IP 追加进 IP 黑名单。
  auto_block_datacenter_ips?: boolean
  // 被网关风控自动停用（多个账号共用一个机房/代理出口）：用户端据此在
  // key 上展示「此 key 有被盗用风险」与轮换按钮。
  risk_disabled?: boolean
  risk_hit_ip?: string | null
  risk_hit_at?: string | null
  // 与充值/兑换门禁同源的待整改标记：启用中、创建/轮换时间早于门槛且没有
  // IP 白名单的 Key 为 true；旧服务不返回该字段时按 false 处理。
  needs_rotation?: boolean
  // 待整改原因分类：created_before_cutoff / no_ip_allowlist。
  rotation_reasons?: string[]
  // 是否已在服务端存有「用登录密码加密」的密文。旧服务不返回该字段时按 false 处理。
  has_sealed_secret?: boolean
  // 封存时授权的因子（password/totp/passkey）；空/缺省表示旧密文，查看时不限制因子。
  seal_auth_factor?: ApiKeyVerificationMethod | ''
}

/**
 * API Key 三选一身份校验因子：登录密码 / TOTP / Passkey。
 *
 * - 创建 Key 前必须完成一次（账号存在可用因子时）；
 * - 「以后还能查看」的密文会记录当时用的因子，再次查看必须用同一因子；
 * - 可用性以服务端 `GET /user/security/verification-factors` 为准，前端只渲染可用项。
 */
export type ApiKeyVerificationMethod = 'password' | 'totp' | 'passkey'

/**
 * 用户在「创建 API Key 时需要验证身份」开关上的设置：
 * auto（没设置过，沿用默认规则）/ on（有可用因子就必须校验）/ off（不要求校验，即使开了 2FA）。
 */
export type ApiKeyCreateVerificationMode = 'auto' | 'on' | 'off'

export interface ApiKeyVerificationFactors {
  password_available: boolean
  totp_enabled: boolean
  passkey_count: number
  /** 推荐因子：passkey > totp > password；一个都不可用时为空串。 */
  preferred: ApiKeyVerificationMethod | ''
  /** 可用因子（顺序即展示顺序）。 */
  available_methods: ApiKeyVerificationMethod[]
  /** 是否支持「以后还能查看」：本地解密必须用登录密码派生密钥。 */
  seal_available: boolean
  /**
   * 创建 / 轮换 Key 前是否必须先过一次身份校验（服务端判定的**有效值**）：默认只有开了 TOTP 或绑了 Passkey 的账号才强制，
   * 只有登录密码的账号（含用 Google / GitHub 登录的用户）不强制；用户可以在个人资料里自己改成必须 / 不要
   * （见 create_verification_mode），账号一个可用因子都没有时恒为 false。旧服务端没有这个字段：
   * 前端按「有任何可用因子就强制」处理（见 utils/apiKeyVerification.ts）。
   */
  create_verification_required?: boolean
  /** 用户在开关上的设置（auto / on / off）。旧服务端没有这个字段。 */
  create_verification_mode?: ApiKeyCreateVerificationMode
  /** 账号至少有一个可用因子时才为 true；为 false 时开关没有意义（无处可验），界面置灰。旧服务端没有这个字段。 */
  create_verification_configurable?: boolean
  /**
   * 默认规则（auto）下这个账号创建 Key 是否必须校验：开了 TOTP 或绑了 Passkey 才为 true，与用户设置无关。
   * 界面据此决定把开关拨回「不需要」时写 off 还是 auto：默认本来就不要求的账号写 auto（恢复默认），
   * 不留下显式的 off——否则它以后开了 2FA，这个旧 off 会让创建 Key 悄悄不受保护。旧服务端没有这个字段（按 auto 处理）。
   */
  create_verification_default_required?: boolean
}

/** 创建 Key / 二次查看时的身份校验载荷。 */
export interface ApiKeyVerificationPayload {
  method: ApiKeyVerificationMethod
  password?: string
  totp_code?: string
  /** Passkey 校验成功后的 5 分钟一次性票据（通过 verify/finish 获取）。 */
  passkey_session_token?: string
}

export interface ApiKeyPasskeyVerificationBegin {
  session_token: string
  options: { publicKey: Record<string, unknown> }
}

export interface ApiKeyPasskeyVerificationTicket {
  passkey_session_token: string
  factor: ApiKeyVerificationMethod
  expires_in: number
}

export interface UserPersonalApiKeyStatus {
  exists: boolean
  key_prefix?: string
  allow_api_key_write: boolean
  created_at?: string | null
  updated_at?: string | null
  last_used_at?: string | null
  last_used_ip?: string
  rate_limit_rpm: number
  write_rate_limit_rpm: number
}

export interface CreateUserPersonalApiKeyRequest {
  verification?: ApiKeyVerificationPayload
  allow_api_key_write?: boolean
}

export interface UpdateUserPersonalApiKeyPermissionsRequest {
  allow_api_key_write: boolean
  verification?: ApiKeyVerificationPayload
}

export interface CreateUserPersonalApiKeyResponse {
  key: string
  regenerated: boolean
  status: UserPersonalApiKeyStatus
}

/** 二次查看授权回执：grant 只回一次，5 分钟一次性，随 GET secret-seal 头发送。 */
export interface ApiKeyRevealGrant {
  grant: string
  factor: ApiKeyVerificationMethod
  expires_in: number
}

/** KDF 参数由浏览器生成，服务端原样保存，解密时下发给同一浏览器。 */
export interface ApiKeySecretSealKdf {
  algo: 'PBKDF2-SHA256'
  iterations: number
  /** base64(16-byte random salt) */
  salt: string
}

/**
 * 「以后用登录密码查看」的密文信封（服务端只存这一坨，看不到明文和密码）：
 * sealed = base64(iv(12) || AES-256-GCM ciphertext || 16-byte tag)，明文是 sk-... key。
 */
export interface ApiKeySecretSeal {
  version: 1
  kdf: ApiKeySecretSealKdf
  sealed: string
}

/**
 * 创建 / 轮换密钥的当次响应：这是后端唯一一次返回明文 key。
 * 拿到后必须立刻展示给用户保存，不要写进持久化存储，也不要拼进列表行。
 */
export interface ApiKeySecret extends ApiKey {
  key: string
}

/** 更新接口：只有 regenerate_key=true 时才会带明文 key。 */
export type ApiKeyUpdateResult = ApiKey & { key?: string }

export interface CreateApiKeyRequest {
  concurrency_limit?: number // 0 keeps user-level admission only
  name: string
  group_id?: number | null
  group_ids?: number[]
  custom_key?: string // Optional custom API Key
  ip_whitelist?: string[]
  ip_blacklist?: string[]
  quota?: number // Quota limit in USD (0 = unlimited)
  expires_in_days?: number // Days until expiry (null = never expires)
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  anthropic_cache_ttl_mode?: 'inherit' | 'off' | '1h' | '5m'
  deepseek_tool_injection_enabled?: boolean
  auto_block_datacenter_ips?: boolean
  /** 创建前的三选一身份校验；账号存在可用因子时必填。 */
  verification?: ApiKeyVerificationPayload
}

export interface UpdateApiKeyRequest {
  concurrency_limit?: number // 0 keeps user-level admission only
  name?: string
  group_id?: number | null
  group_ids?: number[]
  status?: 'active' | 'inactive'
  ip_whitelist?: string[]
  ip_blacklist?: string[]
  quota?: number // Quota limit in USD (null = no change, 0 = unlimited)
  expires_at?: string | null // Expiration time (null = no change)
  reset_quota?: boolean // Reset quota_used to 0
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  reset_rate_limit_usage?: boolean
  anthropic_cache_ttl_mode?: 'inherit' | 'off' | '1h' | '5m'
  deepseek_tool_injection_enabled?: boolean
  auto_block_datacenter_ips?: boolean
  // 轮换密钥：重新生成 key 值，旧值立即失效；被风控停用的 key 恢复可用。
  regenerate_key?: boolean
  // 本次编辑会下发明文（regenerate_key=true）时的三选一身份校验载荷。
  verification?: ApiKeyVerificationPayload
}

export interface CreateGroupRequest {
  name: string
  description?: string | null
  platform?: GroupPlatform
  rate_multiplier?: number
  is_exclusive?: boolean
  subsite_only?: boolean
  subscription_type?: SubscriptionType
  daily_reset_mode?: DailyResetMode
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  long_context_pricing_enabled?: boolean
  force_openai_fast?: boolean
  free_openai_fast?: boolean
  // 档位倍率：省略 = 不改（更新）/ 默认（创建）；>0 设置（≤100、最多 4 位小数）；0 = 清除回官方默认。
  openai_fast_multiplier?: number
  openai_ultrafast_multiplier?: number
  model_pricing?: import('@/api/admin/channels').ChannelModelPricing[]
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: number
  batch_image_discount_multiplier?: number
  batch_image_hold_multiplier?: number
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  video_rate_independent?: boolean
  video_rate_multiplier?: number
  video_price_480p?: number | null
  video_price_720p?: number | null
  video_price_1080p?: number | null
  video_model_prices?: VideoModelPrices
  web_search_price_per_call?: number | null
  tool_rate_independent?: boolean
  tool_rate_multiplier?: number
  search_price_per_1k?: number | null
  fetch_price_per_1k?: number | null
  ocr_price_per_1k_pages?: number | null
  // Grok 安全拒绝单次扣费（USD/次）；null = 默认 0.1，0 = 不扣费
  grok_moderation_refusal_price?: number | null
  search_provider_base_url?: string | null
  search_provider_api_key?: string | null
  search_provider_api_key_set?: boolean
  audio_realtime_price_per_min?: number | null
  audio_tts_price_per_million_chars?: number | null
  audio_stt_price_per_hour?: number | null
  peak_rate_enabled?: boolean
  peak_start?: string
  peak_end?: string
  peak_rate_multiplier?: number
  // 分组利润控制（五个 token 平台；margin/buffer 为小数）
  profit_control_enabled?: boolean
  profit_min_margin?: number
  profit_safety_buffer?: number
  claude_code_only?: boolean
  save_response_msg_id?: boolean
  redact_upstream_errors?: boolean
  auto_priority_by_rate_enabled?: boolean
  strict_messages_validation?: boolean
  ccs_preferred_model?: string
  fallback_group_id?: number | null
  fallback_group_id_on_invalid_request?: number | null
  mcp_xml_inject?: boolean
  supported_model_scopes?: string[]
  model_allowlist?: ModelAllowlist
  codex_models_manifest_config?: CodexModelsManifestConfig
  allow_messages_dispatch?: boolean
  cross_protocol_conversion_enabled?: boolean
  return_requested_model?: boolean
  allow_live?: boolean
  default_mapped_model?: string
  messages_dispatch_model_config?: OpenAIMessagesDispatchModelConfig
  model_routing?: Record<string, number[]> | null
  model_routing_enabled?: boolean
  rpm_limit?: number
  max_reasoning_effort?: string
  max_reasoning_effort_over_limit?: string
  reasoning_effort_mappings?: ReasoningEffortMapping[]
  require_oauth_only?: boolean
  require_privacy_set?: boolean
  // 从指定分组复制账号
  copy_accounts_from_group_ids?: number[]
}

export interface UpdateGroupRequest {
  name?: string
  description?: string | null
  platform?: GroupPlatform
  rate_multiplier?: number
  is_exclusive?: boolean
  subsite_only?: boolean
  status?: 'active' | 'inactive'
  subscription_type?: SubscriptionType
  daily_reset_mode?: DailyResetMode
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  long_context_pricing_enabled?: boolean
  force_openai_fast?: boolean
  free_openai_fast?: boolean
  // 档位倍率：省略 = 不改（更新）/ 默认（创建）；>0 设置（≤100、最多 4 位小数）；0 = 清除回官方默认。
  openai_fast_multiplier?: number
  openai_ultrafast_multiplier?: number
  model_pricing?: import('@/api/admin/channels').ChannelModelPricing[]
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: number
  batch_image_discount_multiplier?: number
  batch_image_hold_multiplier?: number
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  video_rate_independent?: boolean
  video_rate_multiplier?: number
  video_price_480p?: number | null
  video_price_720p?: number | null
  video_price_1080p?: number | null
  video_model_prices?: VideoModelPrices
  web_search_price_per_call?: number | null
  tool_rate_independent?: boolean
  tool_rate_multiplier?: number
  search_price_per_1k?: number | null
  fetch_price_per_1k?: number | null
  ocr_price_per_1k_pages?: number | null
  // Grok 安全拒绝单次扣费（USD/次）；null = 默认 0.1，0 = 不扣费
  grok_moderation_refusal_price?: number | null
  search_provider_base_url?: string | null
  search_provider_api_key?: string | null
  search_provider_api_key_set?: boolean
  audio_realtime_price_per_min?: number | null
  audio_tts_price_per_million_chars?: number | null
  audio_stt_price_per_hour?: number | null
  peak_rate_enabled?: boolean
  peak_start?: string
  peak_end?: string
  peak_rate_multiplier?: number
  // 分组利润控制（五个 token 平台；margin/buffer 为小数）
  profit_control_enabled?: boolean
  profit_min_margin?: number
  profit_safety_buffer?: number
  claude_code_only?: boolean
  save_response_msg_id?: boolean
  redact_upstream_errors?: boolean
  auto_priority_by_rate_enabled?: boolean
  strict_messages_validation?: boolean
  ccs_preferred_model?: string
  fallback_group_id?: number | null
  fallback_group_id_on_invalid_request?: number | null
  mcp_xml_inject?: boolean
  supported_model_scopes?: string[]
  model_allowlist?: ModelAllowlist
  codex_models_manifest_config?: CodexModelsManifestConfig
  allow_messages_dispatch?: boolean
  cross_protocol_conversion_enabled?: boolean
  return_requested_model?: boolean
  allow_live?: boolean
  default_mapped_model?: string
  messages_dispatch_model_config?: OpenAIMessagesDispatchModelConfig
  model_routing?: Record<string, number[]> | null
  model_routing_enabled?: boolean
  rpm_limit?: number
  max_reasoning_effort?: string
  max_reasoning_effort_over_limit?: string
  reasoning_effort_mappings?: ReasoningEffortMapping[]
  require_oauth_only?: boolean
  require_privacy_set?: boolean
  copy_accounts_from_group_ids?: number[]
}

// ==================== Account & Proxy Types ====================

export type AccountPlatform = 'anthropic' | 'openai' | 'gemini' | 'antigravity' | 'grok' | 'kimi' | 'zhipu' | 'deepseek' | 'minimax' | 'cline' | 'command_code' | 'typesafe'
export type AccountType = 'oauth' | 'setup-token' | 'apikey' | 'cloudflare' | 'upstream' | 'bedrock' | 'service_account'
export type OAuthAddMethod = 'oauth' | 'setup-token'
export type ProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'

// Claude Model type (returned by /v1/models and account models API)
export interface ClaudeModel {
  id: string
  type: string
  display_name: string
  created_at: string
}

export interface Proxy {
  id: number
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username: string | null
  password?: string | null
  status: 'active' | 'inactive' | 'expired'
  account_count?: number // Number of accounts using this proxy
  latency_ms?: number
  latency_status?: 'success' | 'failed'
  latency_message?: string
  ip_address?: string
  country?: string
  country_code?: string
  region?: string
  city?: string
  quality_status?: 'healthy' | 'warn' | 'challenge' | 'failed'
  quality_score?: number
  quality_grade?: string
  quality_summary?: string
  quality_checked?: number
  latency_checked_at?: string
  expires_at: string | null
  fallback_mode: 'none' | 'proxy' | 'direct'
  backup_proxy_id?: number | null
  expiry_warn_days: number
  created_at: string
  updated_at: string
}

export interface ProxyAccountSummary {
  id: number
  name: string
  platform: AccountPlatform
  type: AccountType
  notes?: string | null
}

export interface ProxyQualityCheckItem {
  target: string
  status: 'pass' | 'warn' | 'fail' | 'challenge'
  http_status?: number
  latency_ms?: number
  message?: string
  cf_ray?: string
}

export interface ProxyQualityCheckResult {
  proxy_id: number
  score: number
  grade: string
  summary: string
  exit_ip?: string
  country?: string
  country_code?: string
  region?: string
  city?: string
  base_latency_ms?: number
  passed_count: number
  warn_count: number
  failed_count: number
  challenge_count: number
  checked_at: number
  items: ProxyQualityCheckItem[]
}

// Gemini credentials structure for OAuth and API Key authentication
export interface GeminiCredentials {
  // API Key authentication
  api_key?: string

  // OAuth authentication
  access_token?: string
  refresh_token?: string
  oauth_type?: 'code_assist' | 'google_one' | 'ai_studio' | string
  tier_id?:
    | 'google_one_free'
    | 'google_ai_pro'
    | 'google_ai_ultra'
    | 'gcp_standard'
    | 'gcp_enterprise'
    | 'aistudio_free'
    | 'aistudio_paid'
    | 'LEGACY'
    | 'PRO'
    | 'ULTRA'
    | string
  project_id?: string
  token_type?: string
  scope?: string
  expires_at?: string
  model_mapping?: Record<string, string>
}

export interface TempUnschedulableRule {
  error_code: number
  keywords: string[]
  duration_minutes: number
  description: string
}

export interface TempUnschedulableState {
  until_unix: number
  triggered_at_unix: number
  status_code: number
  matched_keyword: string
  rule_index: number
  error_message: string
  trigger_count?: number
  trigger_threshold?: number
  trigger_window_minutes?: number
}

export interface TempUnschedulableStatus {
  active: boolean
  state?: TempUnschedulableState
}

export interface UpstreamBillingData {
  object?: 'sub2api.key_billing' | string
  schema_version: 1
  billing_scope: 'token'
  group_rate_multiplier: number
  user_rate_multiplier?: number
  resolved_rate_multiplier: number
  peak_rate_enabled: boolean
  peak_start?: string
  peak_end?: string
  peak_rate_multiplier?: number
  applied_peak_multiplier?: number
  effective_rate_multiplier: number
  timezone?: string
  observed_at: string
}

export type UpstreamBillingProbeStatus = 'ok' | 'unsupported' | 'failed' | 'pending'

export interface UpstreamBillingProbeSnapshot {
  status: UpstreamBillingProbeStatus
  data?: UpstreamBillingData
  received_at?: string
  fresh_until?: string
  last_attempt_at: string
  next_probe_at: string
  failure_count?: number
  http_status?: number
  last_error?: string
  // Value this probe wrote into the account rate multiplier; absent when the
  // probe did not sync a rate.
  synced_rate_multiplier?: number
  // Set when rate sync refused an anomalous upstream multiplier instead of
  // overwriting the account's rate_multiplier.
  rate_sync_rejected_reason?: string
  rate_sync_rejected_value?: number
  rate_sync_rejected_at?: string
  // What the probe recognised the upstream as. Absent until the upstream answered one of the known
  // endpoints; kept across failed probes (backend/internal/service/upstream_kind_probe.go).
  upstream_kind?: UpstreamKind
  balance?: UpstreamBalanceSnapshot
}

export type UpstreamKind = 'sub2api' | 'standard_relay' | 'newapi' | 'openai_compatible' | 'official' | 'custom'

// Which upstream endpoint produced the balance (UpstreamBalanceSource* in upstream_kind_probe.go).
export type UpstreamBalanceSource = 'sub2api_usage' | 'standard_usage' | 'newapi_token_usage' | 'openai_billing_subscription' | 'custom_usage'

export interface UpstreamBalanceWindow {
  window: string
  limit: number
  used?: number
  reset_at?: string
}

// Normalised balance fields written by parseUpstreamBalanceResponse,
// parseUpstreamNewAPIUsageResponse and the legacy billing parser. Every field is optional.
export interface UpstreamBalanceData {
  is_valid?: boolean
  mode?: string
  key_status?: string
  plan_name?: string
  unit?: string
  // The configured New API quota ratio is cached from /api/status.
  quota_per_unit?: number
  wallet_status?: 'available' | 'forbidden' | 'unlimited'
  unit_assumed?: boolean
  // Headroom left on this API key. Absent when unlimited.
  remaining?: number
  quota_limit?: number
  quota_used?: number
  // The upstream answered but only with spend; no usable balance was returned.
  balance_unavailable?: boolean
  unlimited?: boolean
  // Account-level wallet balance, a different number from the key's remaining quota.
  wallet_balance?: number
  wallet_used?: number
  wallet_unit?: string
  windows?: UpstreamBalanceWindow[]
  expires_at?: string
}

export interface UpstreamBalanceSnapshot {
  status: UpstreamBillingProbeStatus
  // On failure this keeps the last successful data, with received_at / fresh_until of that read.
  data?: UpstreamBalanceData
  received_at?: string
  fresh_until?: string
  last_attempt_at?: string
  http_status?: number
  last_error?: string
  source?: UpstreamBalanceSource | string
}

export interface UpstreamBillingProbeSettings {
  enabled: boolean
  interval_minutes: number
  balance_interval_minutes?: number
}

export interface UpstreamBillingProbeApplyDefaultsResponse {
  affected: number
  settings?: UpstreamBillingProbeSettings | null
}

export interface APIKeyAccountCreateDefaults {
  pool_mode_enabled: boolean
  pool_mode_retry_count: number
  upstream_billing_probe_enabled: boolean
  upstream_billing_rate_sync_enabled: boolean
  upstream_balance_alert_enabled: boolean
  upstream_balance_alert_threshold: number
  upstream_balance_alert_cooldown_minutes: number
  upstream_balance_alert_notify_email: boolean
  upstream_balance_alert_notify_bark: boolean
  upstream_balance_auto_pause_enabled: boolean
  upstream_balance_auto_pause_threshold?: number | null
  upstream_balance_auto_pause_confirm_count: number
  upstream_balance_auto_resume_enabled: boolean
  upstream_rate_guard_enabled: boolean
  upstream_rate_guard_mode: UpstreamRateGuardMode
  upstream_rate_guard_max_rate_multiplier?: number | null
  upstream_rate_guard_auto_resume: boolean
}

export interface UpstreamBillingProbeResult {
  account_id: number
  snapshot?: UpstreamBillingProbeSnapshot
  error?: string
}

export interface UpstreamBillingRateSnapshotItem {
  account_id: number
  snapshot?: UpstreamBillingProbeSnapshot | null
  balance_alert_state?: UpstreamBalanceAlertState | null
}

export interface UpstreamBillingRatesResponse {
  items: UpstreamBillingRateSnapshotItem[]
  total: number
  page: number
  page_size: number
}

export interface AccountUpstreamHostSummary {
  key: string
  host: string
  is_default: boolean
  account_count: number
}

export interface AccountUpstreamHostsResponse {
  items: AccountUpstreamHostSummary[]
  total: number
}

export type OllamaCloudUsageStatus = 'ok' | 'unauthorized' | 'failed'

export interface OllamaCloudUsageWindow {
  used_percent: number
  reset_at?: string
  reset_text?: string
}

export interface OllamaCloudUsageModel {
  model: string
  window: 'five_hour' | 'seven_day'
  requests: number
}

export interface OllamaCloudUsageData {
  plan?: string
  five_hour?: OllamaCloudUsageWindow
  seven_day?: OllamaCloudUsageWindow
  balance?: string
  models?: OllamaCloudUsageModel[]
}

export interface OllamaCloudUsageSnapshot {
  status: OllamaCloudUsageStatus
  data?: OllamaCloudUsageData
  fetched_at?: string
  last_attempt_at: string
  next_refresh_at: string
  failure_count?: number
  http_status?: number
  last_error?: string
}

export interface OllamaCloudUsageState {
  account_id: number
  eligible: boolean
  configured: boolean
  auto_refresh_enabled: boolean
  encryption_key_configured: boolean
  snapshot?: OllamaCloudUsageSnapshot
}

export interface OllamaCloudUsageSettings {
  enabled: boolean
  /** Max wait while model requests keep arriving (minutes). */
  interval_minutes: number
  /** Trailing quiet period after the latest model request (minutes). */
  debounce_minutes: number
}

export type UpstreamRateGuardMode = 'selling_price' | 'custom' | 'both'

export interface UpstreamRateGuardConfig {
  enabled: boolean
  mode: UpstreamRateGuardMode
  max_rate_multiplier?: number | null
  auto_resume?: boolean
}

export interface UpstreamRateGuardPause {
  at?: string
  reason: 'exceeded_selling_price' | 'exceeded_custom_threshold' | string
  upstream_rate: number
  rate_source?: 'upstream_probe' | 'account_rate_multiplier' | string
  threshold: number
  group_id?: number | null
  group_name?: string
}

export interface UpstreamBalanceAlertConfig {
  enabled: boolean
  threshold?: number | null
  cooldown_minutes?: number
  notify_email?: boolean
  notify_bark?: boolean
  custom_emails?: string[]
  auto_pause_enabled?: boolean
  auto_pause_threshold?: number | null
  auto_pause_confirm_count?: number
  auto_resume_enabled?: boolean
}

export interface UpstreamBalanceAlertState {
  alerting: boolean
  recovery_pending?: boolean
  last_notified_at?: string
  last_balance?: number | null
  unit?: string
  observed_at?: string
  last_recovered_at?: string
  last_error?: string
  consecutive_low_count?: number
  last_low_observed_at?: string
  auto_paused_at?: string
}

export interface UpstreamBalancePause {
  at?: string
  reason?: string
  balance?: number | null
  unit?: string
  threshold?: number | null
  consecutive_low_count?: number
  observed_at?: string
}

export interface ModelWhitelistAutoSyncSettings {
  enabled: boolean
  default_enabled?: boolean
  default_interval_hours: number
}

export interface ModelWhitelistAutoSyncApplyDefaultsResponse {
  affected: number
  settings?: ModelWhitelistAutoSyncSettings | null
}

export interface ModelWhitelistAutoSyncConfig {
  enabled: boolean
  interval_hours: number
  use_global_default_interval?: boolean
  mode: 'whitelist'
}

export interface ModelWhitelistAutoSyncState {
  last_run_at?: string
  last_success_at?: string
  next_run_at?: string
  last_error?: string
  last_error_at?: string
  last_skipped_reason?: string
  consecutive_failures?: number
  last_applied_models?: number
}

export interface ModelWhitelistAutoSyncStatusResponse {
  account_id: number
  supported: boolean
  reason?: string
  config: ModelWhitelistAutoSyncConfig
  has_config: boolean
  state?: ModelWhitelistAutoSyncState | null
  runner_available: boolean
  global_settings?: ModelWhitelistAutoSyncSettings | null
}

export interface ModelWhitelistAutoSyncRunResult {
  account_id: number
  applied: boolean
  skipped_reason?: string
  models?: string[]
  model_count: number
  error?: string
  state?: ModelWhitelistAutoSyncState | null
}

export type ZeroOutputClientCancelPolicy = '' | 'waive_always' | 'bill_after_accepted' | 'bill_always'
export type ZeroOutputEffectivePolicy = 'waive_always' | 'bill_after_accepted' | 'bill_always'
export type ZeroOutputUpstreamProgress = 'none' | 'accepted' | 'delivered'

export interface AccountZeroOutputProfileBucket {
  progress: ZeroOutputUpstreamProgress | string
  phase: string
  count: number
  total_pre_waive_cost: number
  sample_upstream_request_ids: string[]
}

export interface AccountZeroOutputProfile {
  account_id: number
  effective_policy: ZeroOutputEffectivePolicy
  configured_policy: ZeroOutputClientCancelPolicy
  default_policy: ZeroOutputEffectivePolicy
  vendor_fingerprint: string
  relay_keepalive_events: string[]
  buckets: AccountZeroOutputProfileBucket[]
  recommendation: string
  recommendation_reason: string
  recommendation_reason_code?: string
}

export interface Account {
  id: number
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  // 后端响应里 credentials 已脱敏：access_token / refresh_token / id_token /
  // api_key / session_key / cookie / aws_secret_access_key / aws_session_token /
  // service_account_json / service_account / private_key 不会出现，
  // 改为通过 credentials_status.has_<key> 暴露存在性。
  credentials?: Record<string, unknown>
  credentials_status?: Record<string, boolean>
  ollama_cloud_usage?: OllamaCloudUsageState
  codex_turn_tickets?: Array<{
    model: string
    length?: number
    ready: boolean
    remaining_seconds: number
    blocked: boolean
    expires_at?: string
  }>
  // Extra fields including Codex usage, OpenAI compact capability, and model-level rate limits.
  extra?: (CodexUsageSnapshot & OpenAICompactState & {
    model_rate_limits?: Record<string, { rate_limited_at: string; rate_limit_reset_at: string }>
    antigravity_credits_overages?: Record<string, { activated_at: string; active_until: string }>
    upstream_billing_probe_enabled?: boolean
    upstream_billing_rate_sync_enabled?: boolean
    upstream_billing_probe_interval_minutes?: number | null
    upstream_billing_probe_balance_interval_minutes?: number | null
    upstream_billing_probe?: UpstreamBillingProbeSnapshot
    upstream_rate_guard?: UpstreamRateGuardConfig
    upstream_rate_guard_pause?: UpstreamRateGuardPause
    upstream_balance_alert?: UpstreamBalanceAlertConfig
    upstream_balance_alert_state?: UpstreamBalanceAlertState
    upstream_balance_pause?: UpstreamBalancePause
    model_whitelist_auto_sync?: ModelWhitelistAutoSyncConfig
    model_whitelist_auto_sync_state?: ModelWhitelistAutoSyncState
    zero_output_client_cancel_policy?: ZeroOutputClientCancelPolicy
    relay_keepalive_events?: string[]
    upstream_vendor_fingerprint?: string
    schedulable_manual_off?: { at?: string; by?: number | null; source?: string }
    codex_reset_credit_snapshot?: {
      available_count?: number
      credits?: { expires_at?: string }[]
    }
    auto_reset_credit_enabled?: boolean
    auto_reset_credit_5h_disabled?: boolean
    auto_reset_credit_7d_disabled?: boolean
    auto_reset_credit_expiry_enabled?: boolean
    auto_reset_credit_expiry_minutes?: number
    auto_reset_credit_5h_threshold?: number
    auto_reset_credit_7d_threshold?: number
    codex_auto_reset_credit_state?: {
      status?: 'checking' | 'available' | 'resetting' | 'success' | 'no_credit' | 'failed'
      trigger_window?: string
      available_count?: number
      checked_at?: string
      last_result_at?: string
      error_code?: string
    }
  } & Record<string, unknown>)
  proxy_id: number | null
  proxy_fallback_origin_id?: number | null
  proxy_fallback_origin_name?: string | null
  concurrency: number
  load_factor?: number | null
  current_concurrency?: number // Real-time concurrency count from Redis
  scheduler_score?: {
    base_score: number
    sticky_score?: number
    sticky_score_infinity?: boolean
    sticky_weighted_enabled: boolean
  } | null
  scheduler_scores?: AccountSchedulerGroupScore[] | null
  priority: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  status: 'active' | 'inactive' | 'error'
  error_message: string | null
  last_used_at: string | null
  expires_at: number | null
  auto_pause_on_expired: boolean
  created_at: string
  updated_at: string
  proxy?: Proxy
  group_ids?: number[] // Groups this account belongs to
  groups?: Group[] // Preloaded group objects

  // Rate limit & scheduling fields
  schedulable: boolean
  rate_limited_at: string | null
  rate_limit_reset_at: string | null
  overload_until: string | null
  temp_unschedulable_until: string | null
  temp_unschedulable_reason: string | null

  // Session window fields (5-hour window)
  session_window_start: string | null
  session_window_end: string | null
  session_window_status: 'allowed' | 'allowed_warning' | 'rejected' | null

  // 5h窗口费用控制（仅 Anthropic OAuth/SetupToken 账号有效）
  window_cost_limit?: number | null
  window_cost_sticky_reserve?: number | null

  // 会话数量控制（仅 Anthropic OAuth/SetupToken 账号有效）
  max_sessions?: number | null
  session_idle_timeout_minutes?: number | null

  // RPM 限制（仅 Anthropic OAuth/SetupToken 账号有效）
  base_rpm?: number | null
  rpm_strategy?: string | null
  rpm_sticky_buffer?: number | null
  user_msg_queue_mode?: string | null  // "serialize" | "throttle" | null

  // TLS指纹伪装（仅 Anthropic OAuth/SetupToken 账号有效）
  enable_tls_fingerprint?: boolean | null
  tls_fingerprint_profile_id?: number | null

  // 会话ID伪装（仅 Anthropic OAuth/SetupToken 账号有效）
  // 启用后将在15分钟内固定 metadata.user_id 中的 session ID
  session_id_masking_enabled?: boolean | null

  // 缓存 TTL 强制替换（仅 Anthropic OAuth/SetupToken 账号有效）
  cache_ttl_override_enabled?: boolean | null
  cache_ttl_override_target?: string | null

  // 自定义 Base URL 中继转发（仅 Anthropic OAuth/SetupToken 账号有效）
  custom_base_url_enabled?: boolean | null
  custom_base_url?: string | null

  // API Key 账号配额限制
  quota_limit?: number | null
  quota_used?: number | null
  quota_daily_limit?: number | null
  quota_daily_used?: number | null
  quota_weekly_limit?: number | null
  quota_weekly_used?: number | null

  // 配额固定时间重置配置
  quota_daily_reset_mode?: 'rolling' | 'fixed' | null
  quota_daily_reset_hour?: number | null
  quota_weekly_reset_mode?: 'rolling' | 'fixed' | null
  quota_weekly_reset_day?: number | null
  quota_weekly_reset_hour?: number | null
  quota_reset_timezone?: string | null
  quota_daily_reset_at?: string | null
  quota_weekly_reset_at?: string | null

  // 运行时状态（仅当启用对应限制时返回）
  current_window_cost?: number | null // 当前窗口费用
  active_sessions?: number | null // 当前活跃会话数
  current_rpm?: number | null // 当前分钟 RPM 计数

  // 影子账号关系（spark 维度影子）
  parent_account_id?: number | null
  quota_dimension?: string
  // 影子账号回填的母账号信息（仅影子非空）
  parent_email?: string
  parent_plan_type?: string
  parent_privacy_mode?: string
  parent_subscription_expires_at?: string
  parent_chatgpt_account_id?: string
}

// The admin account list may return this compact shape when lite=1. Detail
// operations still use Account from /admin/accounts/:id.
export type AccountListItem = Omit<Account, 'groups'>

export interface AccountSchedulerGroupScore {
  group_id?: number | null
  group_name?: string
  group_priority?: number | null
  base_score: number
  sticky_score?: number
  sticky_score_infinity?: boolean
  sticky_weighted_enabled: boolean
}

// Account Usage types
export interface WindowStats {
  requests: number
  tokens: number
  cost: number // Account cost (account multiplier)
  standard_cost?: number
  user_cost?: number
}

export type AccountCacheWindowMinutes = 5 | 15 | 60

export interface AccountCacheStats {
  requests: number
  cache_hit_requests: number
  input_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  /** Canonical token-weighted ratio in [0, 1], null when input denominator is 0. */
  cache_rate: number | null
  /** Fraction of requests with cache_read_tokens > 0 in [0, 1], null when requests is 0. */
  request_hit_rate: number | null
}

export interface GroupCacheSummaryAccount extends AccountCacheStats {
  account_id: number
  name: string
  platform: string
  type: string
  status: string
  schedulable: boolean
  priority: number
  low_cache: boolean
}

export interface GroupCacheSummaryAggregate extends AccountCacheStats {
  total_accounts: number
  active_accounts: number
  low_cache_accounts: number
  idle_accounts: number
}

export interface GroupCacheSummaryResponse {
  window_minutes: AccountCacheWindowMinutes
  group: {
    id: number
    name: string
    platform: string
  }
  summary: GroupCacheSummaryAggregate
  accounts: GroupCacheSummaryAccount[]
  computed_at: string
}

export interface UsageProgress {
  utilization: number // Percentage (0-100+, 100 = 100%)
  utilization_unknown?: boolean
  resets_at: string | null
  remaining_seconds: number
  window_stats?: WindowStats | null // 窗口期统计（从窗口开始到当前的使用量）
  used_requests?: number
  limit_requests?: number
}

// Antigravity 单个模型的配额信息
export interface AntigravityModelQuota {
  utilization: number // 使用率 0-100
  reset_time: string  // 重置时间 ISO8601
}

export interface GrokQuotaWindow {
  limit?: number | null
  remaining?: number | null
  reset_unix?: number | null
  reset_at?: string | null
}

export interface GrokBillingProductUsage {
  product: string
  usage_percent?: number | null
}

export interface GrokBillingSummary {
  period_type?: string
  usage_percent?: number | null
  period_start?: string
  period_end?: string
  product_usage?: GrokBillingProductUsage[]
  monthly_limit_cents?: number | null
  used_cents?: number | null
  included_used_cents?: number | null
  billing_period_start?: string
  billing_period_end?: string
  used_percent?: number | null
  /** Absolute USD money from billing probes */
  prepaid_balance?: number | null
  monthly_limit?: number | null
  monthly_used?: number | null
  on_demand_cap?: number | null
  on_demand_used?: number | null
  top_up_method?: string
  is_unified_billing_user?: boolean
  plan?: string
  status_code?: number
  source?: string
  fetched_at?: string
  updated_at?: string
  weekly_updated_at?: string
  monthly_updated_at?: string
  partial?: boolean
  failed_windows?: string[]
}

export interface AccountUsageInfo {
  source?: 'passive' | 'active'
  updated_at: string | null
  five_hour: UsageProgress | null
  seven_day: UsageProgress | null
  seven_day_sonnet: UsageProgress | null
  seven_day_fable?: UsageProgress | null
  thirty_day?: UsageProgress | null
  gemini_shared_daily?: UsageProgress | null
  gemini_pro_daily?: UsageProgress | null
  gemini_flash_daily?: UsageProgress | null
  gemini_shared_minute?: UsageProgress | null
  gemini_pro_minute?: UsageProgress | null
  gemini_flash_minute?: UsageProgress | null
  antigravity_quota?: Record<string, AntigravityModelQuota> | null
  grok_request_quota?: GrokQuotaWindow | null
  grok_token_quota?: GrokQuotaWindow | null
  grok_retry_after_seconds?: number | null
  grok_entitlement_status?: string
  grok_quota_snapshot_state?: string
  grok_last_quota_probe_at?: string
  grok_last_headers_seen_at?: string
  grok_last_status_code?: number
  grok_free_token_limit?: number
  grok_local_usage?: WindowStats | null
  grok_local_usage_24h?: WindowStats | null
  grok_local_usage_7d?: WindowStats | null
  grok_local_usage_monthly?: WindowStats | null
  grok_billing?: GrokBillingSummary | null
  subscription_tier?: string
  subscription_tier_raw?: string
  ai_credits?: Array<{
    credit_type?: string
    amount?: number
    minimum_balance?: number
  }> | null
  // Antigravity 403 forbidden 状态
  is_forbidden?: boolean
  forbidden_reason?: string
  forbidden_type?: string   // "validation" | "violation" | "forbidden"
  validation_url?: string   // 验证/申诉链接

  // 状态标记（后端自动推导）
  needs_verify?: boolean    // 需要人工验证（forbidden_type=validation）
  is_banned?: boolean       // 账号被封（forbidden_type=violation）
  needs_reauth?: boolean    // 已确认需要重新授权

  // 机器可读错误码：forbidden / unauthenticated / access_token_expired / rate_limited / network_error / quota_refresh_failed
  error_code?: string

  error?: string            // usage 获取失败时的错误信息
}

// OpenAI Codex usage snapshot (from response headers)
export interface CodexUsageSnapshot {
  // Legacy fields (kept for backwards compatibility)
  // NOTE: The naming is ambiguous - actual window type is determined by window_minutes value
  codex_primary_used_percent?: number // Usage percentage (check window_minutes for actual window type)
  codex_primary_reset_after_seconds?: number // Seconds until reset
  codex_primary_window_minutes?: number // Window in minutes
  codex_secondary_used_percent?: number // Usage percentage (check window_minutes for actual window type)
  codex_secondary_reset_after_seconds?: number // Seconds until reset
  codex_secondary_window_minutes?: number // Window in minutes
  codex_primary_over_secondary_percent?: number // Overflow ratio

  // Canonical fields (normalized by backend, use these preferentially)
  codex_5h_used_percent?: number // 5-hour window usage percentage
  codex_5h_reset_after_seconds?: number // Seconds until 5h window reset
  codex_5h_reset_at?: string // 5-hour window absolute reset time (RFC3339)
  codex_5h_window_minutes?: number // 5h window in minutes (should be ~300)
  codex_7d_used_percent?: number // 7-day window usage percentage
  codex_7d_reset_after_seconds?: number // Seconds until 7d window reset
  codex_7d_reset_at?: string // 7-day window absolute reset time (RFC3339)
  codex_7d_window_minutes?: number // 7d window in minutes (should be ~10080)

  codex_usage_updated_at?: string // Last update timestamp
}

export type OpenAICompactMode = 'auto' | 'force_on' | 'force_off'
export type OpenAIMultimodalMode = 'auto' | 'force_on' | 'force_off'
export type OpenAIVideoReadBridgeMode = 'auto' | 'force_on' | 'force_off'
export type OpenAIResponsesMode = 'auto' | 'force_responses' | 'force_chat_completions'
export type OpenAIEndpointCapability = 'chat_completions' | 'embeddings' | 'seedance'

export interface OpenAIMultimodalProbeResult {
  account_id: number
  supported?: boolean
  status: 'supported' | 'unsupported' | 'inconclusive'
  http_status?: number
  checked_at?: string
  next_probe_at?: string
  last_error?: string
  mode: OpenAIMultimodalMode
  auto_probe_enabled: boolean
}

export interface OpenAICompactState {
  openai_compact_mode?: OpenAICompactMode
  openai_compact_supported?: boolean
  openai_compact_checked_at?: string
  openai_compact_last_status?: number
  openai_compact_last_error?: string
}

export interface OpenAIResponsesState {
  openai_responses_mode?: OpenAIResponsesMode
  openai_responses_supported?: boolean
}

export interface CreateAccountRequest {
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  credentials: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_id?: number | null
  concurrency?: number
  load_factor?: number | null
  priority?: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  upstream_billing_probe_enabled?: boolean
  upstream_billing_rate_sync_enabled?: boolean
  upstream_billing_probe_interval_minutes?: number
  upstream_billing_probe_balance_interval_minutes?: number
  confirm_mixed_channel_risk?: boolean
}

export interface UpdateAccountRequest {
  name?: string
  notes?: string | null
  type?: AccountType
  credentials?: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_id?: number | null
  concurrency?: number
  load_factor?: number | null
  priority?: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  schedulable?: boolean
  status?: 'active' | 'inactive' | 'error'
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  upstream_billing_probe_enabled?: boolean
  upstream_billing_rate_sync_enabled?: boolean
  upstream_billing_probe_interval_minutes?: number
  upstream_billing_probe_balance_interval_minutes?: number
  skip_auto_probe?: boolean
  confirm_mixed_channel_risk?: boolean
}

export type GrokMediaEligibilityMode = 'auto' | 'enabled' | 'disabled'

export interface GrokMediaEligibilityState {
  account_id: number
  mode: GrokMediaEligibilityMode
  eligible: boolean
  reason: string
}

export interface CheckMixedChannelRequest {
  platform: AccountPlatform
  group_ids: number[]
  account_id?: number
}

export interface MixedChannelWarningDetails {
  group_id: number
  group_name: string
  current_platform: string
  other_platform: string
}

export interface CheckMixedChannelResponse {
  has_risk: boolean
  error?: string
  message?: string
  details?: MixedChannelWarningDetails
}

export interface CreateProxyRequest {
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username?: string | null
  password?: string | null
  expires_at?: number | null   // unix 秒；null/0 = 永不过期
  fallback_mode?: 'none' | 'proxy' | 'direct'
  backup_proxy_id?: number | null
  expiry_warn_days?: number
}

export interface UpdateProxyRequest {
  name?: string
  protocol?: ProxyProtocol
  host?: string
  port?: number
  username?: string | null
  password?: string | null
  status?: 'active' | 'inactive'
  expires_at?: number | null   // unix 秒；null/0 = 永不过期
  fallback_mode?: 'none' | 'proxy' | 'direct'
  backup_proxy_id?: number | null
  expiry_warn_days?: number
}

export interface AdminDataPayload {
  type?: string
  version?: number
  exported_at: string
  proxies: AdminDataProxy[]
  accounts: AdminDataAccount[]
  // 导出时被排除的 spark 影子账号数量(影子不持凭据、其调度配置不在备份范围)。
  skipped_shadows?: number
}

export interface AdminDataProxy {
  proxy_key: string
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username?: string | null
  password?: string | null
  status: 'active' | 'inactive'
}

export interface AdminDataAccount {
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  credentials: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_key?: string | null
  concurrency: number
  priority: number
  rate_multiplier?: number | null
  expires_at?: number | null
  auto_pause_on_expired?: boolean
}

export interface AdminDataImportError {
  kind: 'proxy' | 'account'
  name?: string
  proxy_key?: string
  message: string
}

export interface AdminDataImportResult {
  proxy_created: number
  proxy_reused: number
  proxy_failed: number
  account_created: number
  account_failed: number
  errors?: AdminDataImportError[]
}

export interface CodexSessionImportRequest {
  content?: string
  contents?: string[]
  name?: string
  notes?: string | null
  group_ids?: number[]
  proxy_id?: number | null
  concurrency?: number
  priority?: number
  rate_multiplier?: number
  load_factor?: number | null
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  credential_extras?: Record<string, unknown>
  extra?: Record<string, unknown>
  update_existing?: boolean
  skip_default_group_bind?: boolean
  confirm_mixed_channel_risk?: boolean
}

export interface OpenAICodexPATCreateRequest {
  access_token: string
  name?: string
  notes?: string | null
  group_ids?: number[]
  proxy_id?: number | null
  concurrency?: number
  priority?: number
  rate_multiplier?: number
  load_factor?: number | null
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  credential_extras?: Record<string, unknown>
  extra?: Record<string, unknown>
  skip_default_group_bind?: boolean
  confirm_mixed_channel_risk?: boolean
}

export interface CodexSessionImportMessage {
  index: number
  name?: string
  message: string
}

export interface CodexSessionImportItem {
  index: number
  name?: string
  action: 'created' | 'updated' | 'skipped' | 'failed'
  account_id?: number
  message?: string
}

export interface CodexSessionImportResult {
  total: number
  created: number
  updated: number
  skipped: number
  failed: number
  items?: CodexSessionImportItem[]
  warnings?: CodexSessionImportMessage[]
  errors?: CodexSessionImportMessage[]
}

// ==================== Usage & Redeem Types ====================

export type RedeemCodeType = 'balance' | 'concurrency' | 'subscription' | 'invitation' | 'bonus' | 'subsite_bonus'
export type UsageRequestType = 'unknown' | 'sync' | 'stream' | 'ws_v2' | 'cyber' | 'live' | 'claude_refusal' | 'upstream_zero_output'
export type ImageSizeSource = 'output' | 'input' | 'default' | 'legacy'
export type ImageSizeBreakdown = Record<string, number>

export interface UsageLog {
  id: number
  user_id: number
  api_key_id: number
  account_id: number | null
  request_id: string
  response_request_id?: string | null
  client_request_id?: string | null
  response_msg_id?: string | null
  model: string
  /** Final response model; only present for user rows when the channel enables expose_response_model. */
  response_model?: string | null
  service_tier?: string | null
  /** 该请求服务档位（Fast / UltraFast）实际叠加的档位倍率；null / 缺省 = 没有记录（老数据）。 */
  service_tier_multiplier?: number | null
  reasoning_effort?: string | null
  inbound_endpoint?: string | null
  upstream_endpoint?: string | null

  group_id: number | null
  subscription_id: number | null

  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  cache_creation_5m_tokens: number
  cache_creation_1h_tokens: number

  input_cost: number
  output_cost: number
  cache_creation_cost: number
  cache_read_cost: number
  total_cost: number
  actual_cost: number
  rate_multiplier: number
  long_context_billing_applied: boolean
  billing_type: number

  request_type?: UsageRequestType
  stream: boolean
  openai_ws_mode?: boolean
  native_compaction_v2: boolean
  duration_ms: number | null
  first_token_ms: number | null

  // 图片生成字段
  image_count: number
  image_size: string | null
  image_input_size: string | null
  image_output_size: string | null
  image_size_source: ImageSizeSource | null
  image_size_breakdown: ImageSizeBreakdown | null
  image_input_tokens: number
  image_input_cost: number
  image_output_tokens: number
  image_output_cost: number

  // User-Agent
  user_agent: string | null
  ip_address?: string | null

  // Cache TTL Override
  cache_ttl_overridden: boolean

  // 计费模式
  billing_mode?: string | null

  created_at: string
  /** 请求还没结束。actual_cost 是预留余额，不是最终价格。 */
  inflight?: boolean

  user?: User
  api_key?: ApiKey
  group?: Group
  subscription?: UserSubscription
}

export interface UsageLogAccountSummary {
  id: number
  name: string
  upstream_host?: string
}

export interface UsageUserSummary {
  id: number
  email: string
  username?: string
  balance?: number | null
  bonus_balance?: number | null
  deleted_at?: string | null
}

export interface UsageAPIKeySummary { id: number; name: string }
export interface UsageGroupSummary { id: number; name: string }
export interface UsageSubscriptionSummary { id: number; user_id: number; group_id: number; status: string }

export interface AdminUsageLog extends UsageLog {
  user_summary?: UsageUserSummary
  api_key_summary?: UsageAPIKeySummary
  group_summary?: UsageGroupSummary
  subscription_summary?: UsageSubscriptionSummary
  upstream_model?: string | null
  upstream_reasoning_effort?: string | null
  upstream_response_model?: string | null
  upstream_model_mismatch?: boolean | null
  model_mapping_chain?: string | null
  upstream_request_id?: string | null
  diag_flags?: number
  upstream_status_code?: number | null
  failover_attempts?: number | null
  stop_reason?: string | null

  // 账号计费倍率（仅管理员可见）
  account_rate_multiplier?: number | null
  // 自定义定价规则计算的账号统计费用（nil 时使用 total_cost * multiplier）
  account_stats_cost?: number | null

  // 渠道 ID 和计费等级（仅管理员可见）
  channel_id?: number | null
  billing_tier?: string | null

  // 最小账号信息（仅管理员接口返回）
  account?: UsageLogAccountSummary
  account_summary?: UsageLogAccountSummary

  // 分站后台：是否为分站自营流量（true=自营，false=分销）；仅分站用量接口返回
  is_self_operated?: boolean

  // 分站后台：分站自身成本（自营=自有上游成本，分销=批发价）；仅分站用量接口返回
  owner_cost?: number | null

  // 分站后台：站主为该用户设置的备注；仅分站用量接口返回
  user_note?: string | null
}

export interface UsageCleanupFilters {
  start_time: string
  end_time: string
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string | null
  request_type?: UsageRequestType | null
  stream?: boolean | null
  billing_type?: number | null
}

export interface UsageCleanupTask {
  id: number
  status: string
  filters: UsageCleanupFilters
  created_by: number
  deleted_rows: number
  error_message?: string | null
  canceled_by?: number | null
  canceled_at?: string | null
  started_at?: string | null
  finished_at?: string | null
  created_at: string
  updated_at: string
}

export interface RedeemCode {
  id: number
  // code 永远只是掩码（前 4 位 + ****）。完整卡密只在「生成」接口的当次响应里
  // 出现一次，后台列表 / 详情 / 历史 / 导出都不会返回明文。
  code: string
  // code_prefix 是落库的展示前缀（前 8 位），不是凭据。
  code_prefix?: string
  type: RedeemCodeType
  value: number
  status: 'active' | 'used' | 'expired' | 'unused' | 'disabled'
  used_by: number | null
  used_at: string | null
  created_at: string
  expires_at?: string | null
  updated_at?: string
  notes?: string
  group_id?: number | null // 订阅类型专用
  validity_days?: number // 订阅类型专用
  new_balance?: number // 余额兑换后后端权威账户余额
  new_concurrency?: number // 并发兑换后后端权威账户并发
  new_bonus_balance?: number // 赠金兑换后后端权威赠金余额
  new_subsite_bonus_balance?: number // 兼容字段：赠金兑换后后端权威赠金余额
  subsite_id?: number
  user?: User
  group?: Group // 关联的分组
}

export interface GenerateRedeemCodesRequest {
  count: number
  type: RedeemCodeType
  value: number
  group_id?: number | null // 订阅类型专用
  validity_days?: number // 订阅类型专用
  expires_at?: string | null
  expires_in_days?: number
}

export interface BatchUpdateRedeemCodeFields {
  status?: 'unused' | 'disabled'
  expires_at?: string | null
  notes?: string
  group_id?: number | null
}

export interface BatchUpdateRedeemCodesRequest {
  ids: number[]
  fields: BatchUpdateRedeemCodeFields
}

export interface RedeemCodeRequest {
  code: string
}

// ==================== Dashboard & Statistics ====================

export interface DashboardStats {
  // 用户统计
  total_users: number
  today_new_users: number // 今日新增用户数
  active_users: number // 今日有请求的用户数
  hourly_active_users: number // 当前小时活跃用户数（UTC）
  users_with_balance: number // 有余额的用户数
  users_with_balance_total: number // 有余额用户的余额合计
  stats_updated_at: string // 统计更新时间（UTC RFC3339）
  stats_stale: boolean // 统计是否过期

  // API Key 统计
  total_api_keys: number
  active_api_keys: number // 状态为 active 的 API Key 数

  // 账户统计
  total_accounts: number
  normal_accounts: number // 正常账户数
  error_accounts: number // 异常账户数
  ratelimit_accounts: number // 限流账户数
  overload_accounts: number // 过载账户数

  // 累计 Token 使用统计
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number // 累计标准计费
  total_actual_cost: number // 累计实际扣除
  total_account_cost: number // 累计账号成本

  // 今日 Token 使用统计
  today_requests: number
  today_input_tokens: number
  today_output_tokens: number
  today_cache_creation_tokens: number
  today_cache_read_tokens: number
  today_tokens: number
  today_cost: number // 今日标准计费
  today_actual_cost: number // 今日实际扣除
  today_account_cost: number // 今日账号成本

  // 系统运行统计
  average_duration_ms: number // 平均响应时间
  uptime: number // 系统运行时间(秒)

  // 性能指标
  rpm: number // 近5分钟平均每分钟请求数
  tpm: number // 近5分钟平均每分钟Token数
}

export interface UsageStatsResponse {
  period?: string
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_tokens: number
  total_cache_read_tokens: number
  total_cache_creation_tokens: number
  total_tokens: number
  total_cost: number // 标准计费
  total_actual_cost: number // 实际扣除
  average_duration_ms: number
  models?: Record<string, number>
  endpoints?: EndpointStat[]
  upstream_endpoints?: EndpointStat[]
  endpoint_paths?: EndpointStat[]
}

// ==================== Trend & Chart Types ====================

export interface TrendDataPoint {
  date: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

export interface ModelStat {
  model: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
  account_cost?: number // 账号成本（仅管理员接口返回）
  // 分组已被删除，但历史用量必须继续显示，否则总量对不上账。
  deleted?: boolean
}

export interface EndpointStat {
  endpoint: string
  requests: number
  total_tokens: number
  cost: number
  actual_cost: number
  account_cost?: number
}

export interface GroupStat {
  group_id: number
  group_name: string
  requests: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
  account_cost?: number // 账号成本（仅管理员接口返回）
  // 分组已被删除，但历史用量必须继续显示，否则总量对不上账。
  deleted?: boolean
}

export interface UserBreakdownItem {
  user_id: number
  email: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
  account_cost: number
}

export interface UserUsageTrendPoint {
  date: string
  user_id: number
  email: string
  username: string
  requests: number
  tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

export interface UserSpendingRankingItem {
  user_id: number
  email: string
  username: string
  actual_cost: number
  requests: number
  tokens: number
}

export interface UserSpendingRankingResponse {
  ranking: UserSpendingRankingItem[]
  total_actual_cost: number
  total_requests: number
  total_tokens: number
  start_date: string
  end_date: string
}

export interface ApiKeyUsageTrendPoint {
  date: string
  api_key_id: number
  key_name: string
  requests: number
  tokens: number
}

// ==================== Admin User Management ====================

export interface UpdateUserRequest {
  email?: string
  password?: string
  username?: string
  notes?: string
  role?: 'admin' | 'user'
  balance?: number
  concurrency?: number
  rpm_limit?: number
  status?: 'active' | 'disabled'
  allowed_groups?: number[] | null
  restrict_public_groups?: boolean
  // 用户专属分组倍率配置 (group_id -> rate_multiplier | null)
  // null 表示删除该分组的专属倍率
  group_rates?: Record<number, number | null>
}

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

// ==================== User Subscription Types ====================

export interface UserSubscription {
  id: number
  user_id: number
  group_id: number
  status: 'active' | 'expired' | 'revoked' | 'suspended'
  starts_at: string
  daily_usage_usd: number
  weekly_usage_usd: number
  monthly_usage_usd: number
  daily_window_start: string | null
  next_daily_reset_at?: string | null
  weekly_window_start: string | null
  monthly_window_start: string | null
  created_at: string
  updated_at: string
  revoked_at?: string | null
  expires_at: string | null
  user?: User
  group?: Group
}

export interface SubscriptionProgress {
  id: number
  group_name: string
  expires_at: string
  expires_in_days: number
  daily: SubscriptionUsageWindow | null
  weekly: SubscriptionUsageWindow | null
  monthly: SubscriptionUsageWindow | null
}

export interface SubscriptionUsageWindow {
  limit_usd: number
  used_usd: number
  remaining_usd: number
  percentage: number
  window_start: string
  resets_at: string
  resets_in_seconds: number
}

export interface SubscriptionProgressInfo {
  subscription: UserSubscription
  progress: SubscriptionProgress | null
}

export interface AssignSubscriptionRequest {
  user_id: number
  group_id: number
  validity_days?: number
}

export interface BulkAssignSubscriptionRequest {
  user_ids: number[]
  group_id: number
  validity_days?: number
}

export interface ExtendSubscriptionRequest {
  days: number
}

// ==================== Query Parameters ====================

export interface UserErrorRequest {
  id: number
  created_at: string
  model: string
  inbound_endpoint: string
  status_code: number
  category: string
  platform: string
  message: string
  key_name: string
  key_deleted: boolean
  client_ip?: string
  group_name?: string
  request_type?: number
  stream?: boolean
  user_agent?: string
  request_id?: string
  duration_ms?: number | null
  attempt_index?: number
  attempt_total?: number
  row_key?: string
}

export interface UserErrorRequestDetail extends UserErrorRequest {
  error_body: string
  upstream_status_code?: number
}

export interface UserErrorListParams {
  page?: number
  page_size?: number
  start_date?: string
  end_date?: string
  timezone?: string
  model?: string
  status_code?: number
  category?: string
  api_key_id?: number
  // 服务端排序,列白名单见后端 opsErrorLogsOrderBy(created_at/model/status_code)
  sort_by?: string
  sort_order?: 'asc' | 'desc'
  request_id?: string
}

export interface UsageQueryParams {
  period?: 'today' | 'week' | 'month'
  page?: number
  page_size?: number
  api_key_id?: number
  user_id?: number
  team_id?: number | null
  account_id?: number
  group_id?: number
  model?: string
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean | null
  billing_type?: number | null
  billing_mode?: string | null
  start_date?: string
  end_date?: string
  timezone?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
  include_inflight?: boolean
  inflight_only?: boolean
  request_id?: string
  cursor_mode?: boolean
  cursor?: string
}

// ==================== Account Usage Statistics ====================

export interface AccountUsageHistory {
  date: string
  label: string
  requests: number
  tokens: number
  cost: number
  actual_cost: number // Account cost (account multiplier)
  user_cost: number // User/API key billed cost (group multiplier)
}

export interface AccountUsageSummary {
  days: number
  actual_days_used: number
  total_cost: number // Account cost (account multiplier)
  total_user_cost: number
  total_standard_cost: number
  total_requests: number
  total_tokens: number
  avg_daily_cost: number // Account cost
  avg_daily_user_cost: number
  avg_daily_requests: number
  avg_daily_tokens: number
  avg_duration_ms: number
  today: {
    date: string
    cost: number
    user_cost: number
    requests: number
    tokens: number
  } | null
  highest_cost_day: {
    date: string
    label: string
    cost: number
    user_cost: number
    requests: number
  } | null
  highest_request_day: {
    date: string
    label: string
    requests: number
    cost: number
    user_cost: number
  } | null
}

export interface AccountUsageStatsResponse {
  history: AccountUsageHistory[]
  summary: AccountUsageSummary
  models: ModelStat[]
  endpoints: EndpointStat[]
  upstream_endpoints: EndpointStat[]
}

// ==================== User Attribute Types ====================

export type UserAttributeType = 'text' | 'textarea' | 'number' | 'email' | 'url' | 'date' | 'select' | 'multi_select'

export interface UserAttributeOption {
  value: string
  label: string
  [key: string]: unknown
}

export interface UserAttributeValidation {
  min_length?: number
  max_length?: number
  min?: number
  max?: number
  pattern?: string
  message?: string
}

export interface UserAttributeDefinition {
  id: number
  key: string
  name: string
  description: string
  type: UserAttributeType
  options: UserAttributeOption[]
  required: boolean
  validation: UserAttributeValidation
  placeholder: string
  display_order: number
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface UserAttributeValue {
  id: number
  user_id: number
  attribute_id: number
  value: string
  created_at: string
  updated_at: string
}

export interface CreateUserAttributeRequest {
  key: string
  name: string
  description?: string
  type: UserAttributeType
  options?: UserAttributeOption[]
  required?: boolean
  validation?: UserAttributeValidation
  placeholder?: string
  display_order?: number
  enabled?: boolean
}

export interface UpdateUserAttributeRequest {
  key?: string
  name?: string
  description?: string
  type?: UserAttributeType
  options?: UserAttributeOption[]
  required?: boolean
  validation?: UserAttributeValidation
  placeholder?: string
  display_order?: number
  enabled?: boolean
}

export interface UserAttributeValuesMap {
  [attributeId: number]: string
}

// ==================== Promo Code Types ====================

export interface PromoCode {
  id: number
  code: string
  bonus_amount: number
  max_uses: number
  used_count: number
  status: 'active' | 'disabled'
  expires_at: string | null
  notes: string | null
  created_at: string
  updated_at: string
}

export interface PromoCodeUsage {
  id: number
  promo_code_id: number
  user_id: number
  bonus_amount: number
  used_at: string
  user?: User
}

export interface CreatePromoCodeRequest {
  code?: string
  bonus_amount: number
  max_uses?: number
  expires_at?: number | null
  notes?: string
}

export interface UpdatePromoCodeRequest {
  code?: string
  bonus_amount?: number
  max_uses?: number
  status?: 'active' | 'disabled'
  expires_at?: number | null
  notes?: string
}

// ==================== TOTP (2FA) Types ====================

export interface TotpStatus {
  enabled: boolean
  enabled_at: number | null  // Unix timestamp in seconds
  feature_enabled: boolean
}

export interface TotpSetupRequest {
  email_code?: string
  password?: string
}

export interface TotpSetupResponse {
  secret: string
  qr_code_url: string
  setup_token: string
  countdown: number
}

export interface TotpEnableRequest {
  totp_code: string
  setup_token: string
}

export interface TotpEnableResponse {
  success: boolean
}

export interface TotpDisableRequest {
  totp_code?: string
  server_authorization_code?: string
}

export interface TotpVerificationMethod {
  method: 'email' | 'password' | 'totp'
}

export interface TotpLoginResponse {
  requires_2fa: boolean
  temp_token?: string
  user_email_masked?: string
  /** 本次登录必须全部完成的因子（顺序：totp,passkey）。 */
  required_factors?: string[]
  /** 已经完成的因子（5 分钟凭证跳过或前一步已通过）。 */
  passed_factors?: string[]
  /** 下一步要验证的因子。 */
  next_factor?: string
  /** next_factor=passkey 时下发：WebAuthn assertion 会话与选项。 */
  passkey_session_token?: string
  passkey_options?: { publicKey: Record<string, unknown> }
}

export interface TotpLogin2FAPasskeyFinishRequest {
  temp_token: string
  session_token: string
  credential: Record<string, unknown>
}

export interface TwoFactorPolicy {
  /** 已绑定的因子（顺序：totp,passkey）。登录要求全部完成；step-up 按 step_up_mode 满足。 */
  required_factors: string[]
  totp_enabled: boolean
  passkey_bound: boolean
  /** 当前请求环境/域名下 Passkey 是否可用（未禁用且在 WebAuthn RP 允许范围内）。 */
  passkey_enabled?: boolean
  step_up_enabled: boolean
  /** step-up 的满足规则：any = 已绑定因子任选其一即可（目前唯一取值；缺省表示后端较旧、没有声明）。 */
  step_up_mode?: 'any'
}

export interface TotpLogin2FARequest {
  temp_token: string
  totp_code: string
  // 统一登录协议（两步验证）：第二步同时回传邮箱+密码，服务端重新校验凭据。
  // 老版本后端只读 temp_token/totp_code，多传字段不影响兼容。
  email?: string
  password?: string
}

// ==================== Scheduled Test Types ====================

export type ProbeReasoningEffort = 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max'

export interface TextProbe {
  id?: string
  prompt: string
  expect: string
  pattern?: string
  match: 'equals' | 'contains' | 'regex' | 'not_contains'
  case_sensitive?: boolean
  max_output_tokens?: number
  reasoning_effort?: ProbeReasoningEffort | ''
  weight?: number
  critical?: boolean
}

export interface ChanshuiQualityConfig {
  base_url: string
  protocol: 'auto' | 'chat' | 'anthropic' | 'openai'
  timeout: number
  sections: string[]
  probes?: TextProbe[]
  stop_condition?: ChanshuiStopCondition
}

export interface ChanshuiStopRule {
  type: 'fingerprint_mismatch' | 'total_score_below' | 'section_status' | 'probe_failed'
  threshold?: number | null
  section?: string
  status?: string
  min_failed?: number | null
}
export interface ChanshuiStopCondition {
  match: 'any' | 'all'
  expected_model: string
  rules: ChanshuiStopRule[]
}

export interface ScheduledTestPlan {
  id: number
  account_id: number
  group_id?: number | null
  model_id: string
  prompt_text: string
  cron_expression: string
  enabled: boolean
  max_results: number
  auto_recover: boolean
  quality_check_enabled: boolean
  quality_provider?: 'pelican' | 'chanshui' | 'probe'
  quality_config?: ChanshuiQualityConfig
  active_audit?: { id: string; status: string; started_at: string; expires_at: number }
  last_run_at: string | null
  next_run_at: string | null
  created_at: string
  updated_at: string
}

export interface ScheduledTestResult {
  id: number
  plan_id: number
  status: string
  response_text: string
  error_message: string
  latency_ms: number
  started_at: string
  finished_at: string
  created_at: string
}

export interface CreateScheduledTestPlanRequest {
  account_id: number
  group_id?: number | null
  model_id: string
  prompt_text?: string
  cron_expression: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
  quality_check_enabled?: boolean
  quality_provider?: 'pelican' | 'chanshui' | 'probe'
  quality_config?: ChanshuiQualityConfig
}

export interface UpdateScheduledTestPlanRequest {
  group_id?: number | null
  model_id?: string
  prompt_text?: string
  cron_expression?: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
  quality_check_enabled?: boolean
  quality_provider?: 'pelican' | 'chanshui' | 'probe'
  quality_config?: ChanshuiQualityConfig
}

// Payment types
export type { SubscriptionPlan, PaymentOrder, CheckoutInfoResponse } from './payment'

export type {
  PlatformQuotaItem,
  PlatformQuotaUpdateItem,
  PlatformQuotaPlatform,
  PlatformQuotaWindow,
  PlatformQuotasResponse,
} from '@/api/admin/users'


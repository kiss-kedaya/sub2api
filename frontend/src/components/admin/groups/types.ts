import type {
  DailyResetMode,
  GroupPlatform,
  SubscriptionType,
} from "@/types";
import type { PricingFormEntry } from "@/components/admin/channel/types";
import {
  createDefaultMessagesDispatchFormState,
  type MessagesDispatchMappingRow,
} from "@/views/admin/groupsMessagesDispatch";
import {
  reasoningEffortOverLimitDowngrade,
  type ReasoningEffortMappingRow,
} from "@/views/admin/groupsReasoningEffort";
import {
  createVideoModelPricesForm,
  type VideoModelPricesForm,
} from "@/views/admin/groupsVideoModelPricing";

export interface GroupSimpleAccount {
  id: number;
  name: string;
}

export interface GroupModelRoutingRule {
  pattern: string;
  accounts: GroupSimpleAccount[];
}

export interface GroupFormState {
  name: string;
  description: string;
  platform: GroupPlatform;
  rate_multiplier: number;
  is_exclusive: boolean;
  subsite_only: boolean;
  status?: "active" | "inactive";
  subscription_type: SubscriptionType;
  daily_reset_mode: DailyResetMode;
  daily_limit_usd: number | null;
  weekly_limit_usd: number | null;
  monthly_limit_usd: number | null;
  long_context_pricing_enabled: boolean;
  force_openai_fast: boolean;
  free_openai_fast: boolean;
  openai_fast_multiplier: string | number;
  openai_ultrafast_multiplier: string | number;
  model_pricing: PricingFormEntry[];
  allow_image_generation: boolean;
  allow_batch_image_generation: boolean;
  image_rate_independent: boolean;
  image_rate_multiplier: number;
  batch_image_discount_multiplier: number;
  batch_image_hold_multiplier: number;
  image_price_1k: number | null;
  image_price_2k: number | null;
  image_price_4k: number | null;
  video_rate_independent: boolean;
  video_rate_multiplier: number;
  video_price_480p: number | null;
  video_price_720p: number | null;
  video_price_1080p: number | null;
  video_model_prices: VideoModelPricesForm;
  grok_moderation_refusal_price: number | null;
  web_search_price_per_call: number | null;
  tool_rate_independent: boolean;
  tool_rate_multiplier: number;
  search_price_per_1k: number | null;
  fetch_price_per_1k: number | null;
  ocr_price_per_1k_pages: number | null;
  search_provider_base_url: string;
  search_provider_api_key: string;
  clearSearchProviderKey: boolean;
  searchProviderKeyConfigured: boolean;
  audio_realtime_price_per_min: number | null;
  audio_tts_price_per_million_chars: number | null;
  audio_stt_price_per_hour: number | null;
  peak_rate_enabled: boolean;
  peak_start: string;
  peak_end: string;
  peak_rate_multiplier: number;
  profit_control_enabled: boolean;
  profit_min_margin_percent: number;
  profit_safety_buffer_percent: number;
  claude_code_only: boolean;
  save_response_msg_id: boolean;
  fallback_group_id: number | null;
  fallback_group_id_on_invalid_request: number | null;
  allow_messages_dispatch: boolean;
  cross_protocol_conversion_enabled: boolean;
  return_requested_model: boolean;
  redact_upstream_errors: boolean;
  auto_priority_by_rate_enabled: boolean;
  strict_messages_validation: boolean;
  allow_live: boolean;
  default_mapped_model?: string;
  opus_mapped_model: string;
  sonnet_mapped_model: string;
  haiku_mapped_model: string;
  exact_model_mappings: MessagesDispatchMappingRow[];
  require_oauth_only: boolean;
  require_privacy_set: boolean;
  model_routing_enabled: boolean;
  supported_model_scopes: string[];
  mcp_xml_inject: boolean;
  copy_accounts_from_group_ids: number[];
  rpm_limit: number;
  max_reasoning_effort: string;
  max_reasoning_effort_over_limit: string;
  reasoning_effort_mappings: ReasoningEffortMappingRow[];
}

export interface GroupAccountSearchBridge {
  keyword: Record<string, string>;
  results: Record<string, GroupSimpleAccount[]>;
  showDropdown: Record<string, boolean>;
  dropdownStyles: Record<string, Record<string, string>>;
  teleportTargets: Record<string, string | HTMLElement>;
  setContainerRef: (key: string, el: unknown) => void;
  setDropdownRef: (key: string, el: unknown) => void;
  searchByRule: (rule: GroupModelRoutingRule) => void;
  onFocus: (rule: GroupModelRoutingRule) => void;
  selectAccount: (rule: GroupModelRoutingRule, account: GroupSimpleAccount) => void;
  removeSelectedAccount: (rule: GroupModelRoutingRule, accountId: number) => void;
  getRuleRenderKey: (rule: GroupModelRoutingRule) => string;
  getRuleSearchKey: (rule: GroupModelRoutingRule) => string;
}

export interface GroupFormDialogExpose {
  validateReasoningEffortPolicy: () => boolean;
  resetReasoningEffortPolicyValidation: () => void;
  validateCodexManifest: () => boolean;
  resetCodexManifestValidation: () => void;
}

export function createDefaultGroupForm(
  overrides: Partial<GroupFormState> = {},
): GroupFormState {
  const dispatchDefaults = createDefaultMessagesDispatchFormState();
  return {
    name: "",
    description: "",
    platform: "anthropic",
    rate_multiplier: 1.0,
    is_exclusive: false,
    subsite_only: false,
    subscription_type: "standard",
    daily_reset_mode: "calendar",
    daily_limit_usd: null,
    weekly_limit_usd: null,
    monthly_limit_usd: null,
    long_context_pricing_enabled: true,
    force_openai_fast: false,
    free_openai_fast: false,
    openai_fast_multiplier: "",
    openai_ultrafast_multiplier: "",
    model_pricing: [],
    allow_image_generation: false,
    allow_batch_image_generation: false,
    image_rate_independent: false,
    image_rate_multiplier: 1,
    batch_image_discount_multiplier: 0.5,
    batch_image_hold_multiplier: 0.6,
    image_price_1k: null,
    image_price_2k: null,
    image_price_4k: null,
    video_rate_independent: false,
    video_rate_multiplier: 1,
    video_price_480p: null,
    video_price_720p: null,
    video_price_1080p: null,
    video_model_prices: createVideoModelPricesForm(),
    grok_moderation_refusal_price: null,
    web_search_price_per_call: null,
    tool_rate_independent: false,
    tool_rate_multiplier: 1,
    search_price_per_1k: null,
    fetch_price_per_1k: null,
    ocr_price_per_1k_pages: null,
    search_provider_base_url: "",
    search_provider_api_key: "",
    clearSearchProviderKey: false,
    searchProviderKeyConfigured: false,
    audio_realtime_price_per_min: null,
    audio_tts_price_per_million_chars: null,
    audio_stt_price_per_hour: null,
    peak_rate_enabled: false,
    peak_start: "",
    peak_end: "",
    peak_rate_multiplier: 1.0,
    profit_control_enabled: false,
    profit_min_margin_percent: 0,
    profit_safety_buffer_percent: 0,
    claude_code_only: false,
    save_response_msg_id: false,
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    allow_messages_dispatch: false,
    cross_protocol_conversion_enabled: false,
    return_requested_model: false,
    redact_upstream_errors: false,
    auto_priority_by_rate_enabled: false,
    strict_messages_validation: false,
    allow_live: false,
    opus_mapped_model: dispatchDefaults.opus_mapped_model,
    sonnet_mapped_model: dispatchDefaults.sonnet_mapped_model,
    haiku_mapped_model: dispatchDefaults.haiku_mapped_model,
    exact_model_mappings: [],
    require_oauth_only: false,
    require_privacy_set: false,
    model_routing_enabled: false,
    supported_model_scopes: ["claude", "gemini_text", "gemini_image"],
    mcp_xml_inject: true,
    copy_accounts_from_group_ids: [],
    rpm_limit: 0,
    max_reasoning_effort: "",
    max_reasoning_effort_over_limit: reasoningEffortOverLimitDowngrade,
    reasoning_effort_mappings: [],
    ...overrides,
  };
}
